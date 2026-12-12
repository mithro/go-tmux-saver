package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mithro/go-tmux-saver/internal/procs"
	"github.com/mithro/go-tmux-saver/internal/tmuxctl"
)

const suspendSID = "11111111-2222-3333-4444-555555555555" // registry fixture 101.json

// suspendFixture builds SuspendDeps around the procs testdata (pane pid 100
// → claude pid 101) plus an "after" /proc dir where claude has exited.
// scanFlip decides which table each Scan call returns.
func suspendFixture(t *testing.T, f *tmuxctl.Fake, claudeExits bool) (SuspendDeps, *strings.Builder) {
	t.Helper()
	after := t.TempDir()
	for pid, comm, ppid := 100, "bash", 1; pid != 0; pid = 0 {
		d := filepath.Join(after, "100")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		stat := "100 (" + comm + ") S " + "1" + " 100 100 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 5000 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n"
		_ = ppid
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "cmdline"), []byte("bash\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	var out strings.Builder
	d := SuspendDeps{
		T:   f,
		Reg: procs.ClaudeRegistry{Home: "../procs/testdata/home"},
		Scan: func() (*procs.Table, error) {
			calls++
			if claudeExits && calls > 1 {
				return procs.Scan(after)
			}
			return procs.Scan("../procs/testdata/proc")
		},
		Allowlist:   procs.DefaultAllowlist,
		Exe:         "/usr/bin/go-tmux-saver",
		SavedDir:    filepath.Join(t.TempDir(), "suspend"),
		Out:         &out,
		Sleep:       func(time.Duration) {},
		ExitTimeout: 2 * time.Second,
	}
	return d, &out
}

func suspendFake() *tmuxctl.Fake {
	return &tmuxctl.Fake{
		Replies: map[string][]string{
			"list-panes -t \"=default:=1\" -F \"#{pane_id}\t#{pane_pid}\"":        {"%5\t100"},
			"list-windows -t \"=default\" -F \"#{window_index}\t#{window_name}\"": {"0\th", "1\trcfiles"},
			"capture-pane -epJ -S - -t \"%5\"":                                    {"old console line 1", "old console line 2"},
			"capture-pane -p -t \"%5\"":                                           screenEmptyPrompt,
		},
		Default: []string{},
	}
}

// Visible-screen fixtures, shaped like real Claude Code 2.1.283 panes.
var (
	// Idle at an empty input box (the only state safe to type /exit into).
	screenEmptyPrompt = []string{
		"● Filed it: https://github.com/example/repo/issues/4",
		"",
		"────────────────────────────────────────────── go-tmux-restore ─",
		"❯ ",
		"──────────────────────────────────────────────────────────────────",
		"  ⏵⏵ auto mode on (shift+tab to cycle)                115426 tokens",
	}
	// An unsent draft in the input box (issue #42).
	screenDraft = []string{
		"────────────────────────────────────────────── go-tmux-restore ─",
		"❯ What is the current state of things?",
		"──────────────────────────────────────────────────────────────────",
		"  ⏵⏵ auto mode on (shift+tab to cycle)",
	}
	// A multi-line draft: the rule doesn't follow the ❯ line.
	screenDraftMultiline = []string{
		"──────────────────────────────────────────────────────────────────",
		"❯ first line of a draft",
		"  second line of a draft",
		"──────────────────────────────────────────────────────────────────",
	}
	// An open AskUserQuestion dialog: Enter would pick the highlighted option.
	screenDialog = []string{
		"──────────────────────────────────────────────────────────────────",
		" ☐ Preserve first",
		"",
		"How should I preserve the uncommitted work?",
		"",
		"  1. Commit to a WIP branch",
		"❯ 3. Show me the diff first",
		"",
		"──────────────────────────────────────────────────────────────────",
		"❯ Chat about this",
		"",
		"Enter to select · ↑/↓ to navigate · n to add notes · Esc to cancel",
	}
	// Mid-turn: a queued /exit would run after the turn or merge into input.
	screenBusy = []string{
		"✻ Crunching… (12s · esc to interrupt)",
		"",
		"──────────────────────────────────────────────────────────────────",
		"❯ ",
		"──────────────────────────────────────────────────────────────────",
	}
)

// TestRunSuspendByIndex: the full happy path — capture, /exit + Enter,
// exit confirmed on the second Scan, placeholder typed with the capture
// file, all in that order.
func TestRunSuspendByIndex(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	joined := strings.Join(f.Calls, "\n")
	iExit := strings.Index(joined, `send-keys -t "%5" "/exit"`)
	iEnter := strings.Index(joined, `send-keys -t "%5" Enter`)
	iPlaceholder := strings.Index(joined, "claude-resume")
	if iExit < 0 || iEnter < 0 || iPlaceholder < 0 || !(iExit < iEnter && iEnter < iPlaceholder) {
		t.Fatalf("call order wrong (exit=%d enter=%d placeholder=%d):\n%s", iExit, iEnter, iPlaceholder, joined)
	}
	if !strings.Contains(joined, "'"+suspendSID+"' '--saved-output'") {
		t.Fatalf("placeholder must carry sid then --saved-output:\n%s", joined)
	}
	files, _ := filepath.Glob(filepath.Join(d.SavedDir, "*.txt"))
	if len(files) != 1 {
		t.Fatalf("capture files = %v, want 1", files)
	}
	if data, _ := os.ReadFile(files[0]); !strings.Contains(string(data), "old console line 2") {
		t.Fatalf("capture content = %q", data)
	}
	if !strings.Contains(out.String(), "suspended default:1 %5") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestRunSuspendByName resolves the window name via list-windows.
func TestRunSuspendByName(t *testing.T) {
	f := suspendFake()
	d, _ := suspendFixture(t, f, true)
	done, failed, err := RunSuspend(context.Background(), d, "default", "rcfiles", false)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
}

// TestRunSuspendConfirmFailure: Claude never exits → bounded failure, NO
// placeholder typed into the still-running session.
func TestRunSuspendConfirmFailure(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, false)
	d.ExitTimeout = 1 * time.Millisecond
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 0 || failed != 1 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
	if strings.Contains(strings.Join(f.Calls, "\n"), "claude-resume") {
		t.Fatal("placeholder must not be typed while claude still runs")
	}
	if !strings.Contains(out.String(), "still running") {
		t.Fatalf("output = %q, want the still-running error", out.String())
	}
}

// TestPromptBlocker: only an empty input box with Claude idle is safe.
func TestPromptBlocker(t *testing.T) {
	cases := []struct {
		name   string
		screen []string
		want   string // substring of the blocker; "" = safe
	}{
		{"empty prompt", screenEmptyPrompt, ""},
		{"draft", screenDraft, "input box not empty"},
		{"multi-line draft", screenDraftMultiline, "input box not empty or a dialog is open"},
		{"dialog", screenDialog, "input box not empty or a dialog is open"},
		{"mid-turn", screenBusy, "mid-turn"},
		{"no input box", []string{"$ ls", "foo bar"}, "no Claude input box"},
		{"blank screen", nil, "no Claude input box"},
	}
	for _, c := range cases {
		got := promptBlocker(c.screen)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: promptBlocker = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestRunSuspendRefusesUnsafeScreen: a draft, dialog or running turn means
// no key reaches the pane, no capture is written, and the pane counts as
// failed with the reason (issue #42).
func TestRunSuspendRefusesUnsafeScreen(t *testing.T) {
	for name, screen := range map[string][]string{"draft": screenDraft, "dialog": screenDialog, "busy": screenBusy} {
		f := suspendFake()
		f.Replies["capture-pane -p -t \"%5\""] = screen
		d, out := suspendFixture(t, f, true)
		done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
		if err != nil || done != 0 || failed != 1 {
			t.Fatalf("%s: done=%d failed=%d err=%v\n%s", name, done, failed, err, out.String())
		}
		joined := strings.Join(f.Calls, "\n")
		if strings.Contains(joined, "send-keys") || strings.Contains(joined, "capture-pane -epJ") {
			t.Fatalf("%s: pane must not be touched:\n%s", name, joined)
		}
		if !strings.Contains(out.String(), "not suspended") {
			t.Fatalf("%s: output = %q", name, out.String())
		}
	}
}

// idleNow is the fixed clock for the --idle-for tests.
var idleNow = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

// writeTranscript puts a <projects>/<slug>/<suspendSID>.jsonl holding the
// given JSONL lines and returns the projects dir.
func writeTranscript(t *testing.T, lines ...string) []string {
	t.Helper()
	cfg := t.TempDir()
	dir := filepath.Join(cfg, "projects", "-home-u-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, suspendSID+".jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{cfg}
}

// turn renders one transcript entry of the given type at now-ago.
func turn(typ string, ago time.Duration) string {
	return `{"type":"` + typ + `","cwd":"/home/u/proj","timestamp":"` + idleNow.Add(-ago).Format(time.RFC3339Nano) + `"}`
}

// TestRunSuspendIdleSkipsActive: last turn 1h ago, --idle-for 48h → left
// alone, nothing typed, and the reason is reported.
func TestRunSuspendIdleSkipsActive(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	d.ConfigDirs = writeTranscript(t, turn("user", 50*time.Hour), turn("assistant", time.Hour))
	d.Now = func() time.Time { return idleNow }
	d.IdleFor = 48 * time.Hour
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 0 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	if strings.Contains(strings.Join(f.Calls, "\n"), "send-keys") {
		t.Fatalf("active session must not be touched:\n%s", strings.Join(f.Calls, "\n"))
	}
	if !strings.Contains(out.String(), "skip default:1 %5") || !strings.Contains(out.String(), "active 1h0m0s ago") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestRunSuspendIdleSuspendsIdle: last turn 72h ago → suspended. A later
// non-turn entry (remote-control/system bookkeeping) must not count as use.
func TestRunSuspendIdleSuspendsIdle(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	d.ConfigDirs = writeTranscript(t, turn("user", 73*time.Hour), turn("assistant", 72*time.Hour), turn("system", time.Minute))
	d.Now = func() time.Time { return idleNow }
	d.IdleFor = 48 * time.Hour
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	if !strings.Contains(strings.Join(f.Calls, "\n"), "claude-resume") {
		t.Fatalf("idle session should get the placeholder:\n%s", strings.Join(f.Calls, "\n"))
	}
}

// TestRunSuspendIdleNoTranscript: a never-messaged session has no
// transcript; parking it would leave an unresumable placeholder → skip.
func TestRunSuspendIdleNoTranscript(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	d.ConfigDirs = []string{t.TempDir()}
	d.Now = func() time.Time { return idleNow }
	d.IdleFor = 48 * time.Hour
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 0 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	if !strings.Contains(out.String(), "no transcript") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestRunSuspendDryRun: candidates are listed with their idle age; only the
// read-only visible-screen check runs — no scrollback capture, no keys.
func TestRunSuspendDryRun(t *testing.T) {
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	d.ConfigDirs = writeTranscript(t, turn("assistant", 72*time.Hour))
	d.Now = func() time.Time { return idleNow }
	d.IdleFor = 48 * time.Hour
	d.DryRun = true
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	joined := strings.Join(f.Calls, "\n")
	if strings.Contains(joined, "send-keys") || strings.Contains(joined, "capture-pane -epJ") {
		t.Fatalf("dry run must not touch the pane:\n%s", joined)
	}
	if files, _ := filepath.Glob(filepath.Join(d.SavedDir, "*")); len(files) != 0 {
		t.Fatalf("dry run wrote %v", files)
	}
	if !strings.Contains(out.String(), "would suspend default:1 %5") || !strings.Contains(out.String(), "idle 72h0m0s") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestRunSuspendDryRunReportsUnsafeScreen: an idle pane parked on a dialog
// shows up in the dry run as a failure, exactly as a real run would treat it.
func TestRunSuspendDryRunReportsUnsafeScreen(t *testing.T) {
	f := suspendFake()
	f.Replies["capture-pane -p -t \"%5\""] = screenDialog
	d, out := suspendFixture(t, f, true)
	d.ConfigDirs = writeTranscript(t, turn("assistant", 72*time.Hour))
	d.Now = func() time.Time { return idleNow }
	d.IdleFor = 48 * time.Hour
	d.DryRun = true
	done, failed, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 0 || failed != 1 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	if !strings.Contains(out.String(), "dialog is open") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestRunSuspendAll sweeps every canonical window; non-claude panes are
// silently skipped.
func TestRunSuspendAll(t *testing.T) {
	f := suspendFake()
	f.Replies[`list-windows -a -F "#{session_name}\t#{window_index}\t#{window_name}\t#{session_grouped}\t#{session_group}"`] = []string{
		"default\t0\th\t0\t",
		"default\t1\trcfiles\t0\t",
	}
	f.Replies["list-panes -t \"=default:=0\" -F \"#{pane_id}\t#{pane_pid}\""] = []string{"%1\t300"} // ssh pane: skipped
	f.Replies[`list-clients -F "#{client_name}"`] = []string{}
	d, _ := suspendFixture(t, f, true)
	done, failed, err := RunSuspend(context.Background(), d, "", "", true)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
}

// TestRunSuspendLinkedWindowOnce: a window linked into two sessions, or twice
// into one, is one pane to suspend: a second /exit and Enter would go to the
// placeholder and start its Claude again.
func TestRunSuspendLinkedWindowOnce(t *testing.T) {
	const panes = "\" -F \"#{pane_id}\t#{pane_pid}\""
	for name, c := range map[string]struct {
		sess, win string
		all       bool
	}{"two sessions": {all: true}, "twice in one": {sess: "default", win: "rcfiles"}} {
		f := suspendFake()
		f.Replies[`list-windows -a -F "#{session_name}\t#{window_index}\t#{window_name}\t#{session_grouped}\t#{session_group}"`] = []string{
			"default\t1\trcfiles\t0\t",
			"other\t4\trcfiles\t0\t",
		}
		f.Replies["list-windows -t \"=default\" -F \"#{window_index}\t#{window_name}\""] = []string{"1\trcfiles", "4\trcfiles"}
		f.Replies["list-panes -t \"=other:=4"+panes] = []string{"%5\t100"}
		f.Replies["list-panes -t \"=default:=4"+panes] = []string{"%5\t100"}
		d, out := suspendFixture(t, f, true)
		done, failed, err := RunSuspend(context.Background(), d, c.sess, c.win, c.all)
		if err != nil || done != 1 || failed != 0 {
			t.Errorf("%s: done=%d failed=%d err=%v; %s", name, done, failed, err, out)
		}
		if n := strings.Count(strings.Join(f.Calls, "\n"), "\"/exit\""); n != 1 {
			t.Errorf("%s: /exit typed %d times", name, n)
		}
	}
}

// copyTree copies a small directory tree (the /proc fixtures).
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if info.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// withCmdline makes the fixture's "before" process table show pid's command
// line as argv (NUL-separated, as /proc does).
func withCmdline(t *testing.T, d *SuspendDeps, pid string, argv ...string) {
	t.Helper()
	before := t.TempDir()
	copyTree(t, "../procs/testdata/proc", before)
	data := strings.Join(argv, "\x00") + "\x00"
	if err := os.WriteFile(filepath.Join(before, pid, "cmdline"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := d.Scan
	n := 0
	d.Scan = func() (*procs.Table, error) {
		n++
		tb, err := orig() // keep the original's call counting (before/after flip)
		if n == 1 {
			return procs.Scan(before)
		}
		return tb, err
	}
}

// typedPlaceholder returns the argv of the last send-keys that types the
// claude-resume placeholder, split like a POSIX shell would split the
// single-quoted words (minimal splitter: only '...' and '\” are used).
func typedPlaceholder(t *testing.T, f *tmuxctl.Fake) []string {
	t.Helper()
	var line string
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "send-keys") && strings.Contains(c, "claude-resume") {
			line = c
		}
	}
	if line == "" {
		t.Fatalf("no placeholder typed:\n%s", strings.Join(f.Calls, "\n"))
	}
	// send-keys -t "%5" " 'a' 'b' " Enter  ->  the text between the quotes
	i := strings.Index(line, `" "`)
	j := strings.LastIndex(line, `" Enter`)
	if i < 0 || j < 0 {
		t.Fatalf("unexpected send-keys shape: %s", line)
	}
	// Undo tmux double-quote escaping: \", \\ and \n.
	var tb strings.Builder
	raw := line[i+3 : j]
	for k := 0; k < len(raw); k++ {
		if raw[k] == '\\' && k+1 < len(raw) {
			k++
			if raw[k] == 'n' {
				tb.WriteByte('\n')
				continue
			}
		}
		tb.WriteByte(raw[k])
	}
	text := tb.String()
	var argv []string
	var cur strings.Builder
	in := false
	started := false
	for k := 0; k < len(text); k++ {
		c := text[k]
		switch {
		case in && c == '\'':
			in = false
		case in:
			cur.WriteByte(c)
		case c == '\'':
			in, started = true, true
		case c == '\\' && k+1 < len(text):
			k++
			cur.WriteByte(text[k])
			started = true
		case c == ' ':
			if started {
				argv = append(argv, cur.String())
				cur.Reset()
				started = false
			}
		default:
			t.Fatalf("unexpected %q outside quotes in %q", c, text)
		}
	}
	if started {
		argv = append(argv, cur.String())
	}
	return argv
}

func TestSuspendTypesTheFlags(t *testing.T) {
	f := suspendFake()
	d, _ := suspendFixture(t, f, true)
	withCmdline(t, &d, "101", "claude", "--model", "opus", "hello")
	if done, failed, err := RunSuspend(context.Background(), d, "default", "1", false); err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
	got := typedPlaceholder(t, f)
	want := []string{"/usr/bin/go-tmux-saver", "claude-resume", suspendSID, "--saved-output", got[4], "--", "--model", "opus"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("typed %q, want %q", got, want)
	}
	if strings.Contains(strings.Join(f.Calls, "\n"), "hello") {
		t.Fatal("the old prompt must not be typed")
	}
}

func TestSuspendQuotesAwkwardFlags(t *testing.T) {
	f := suspendFake()
	d, _ := suspendFixture(t, f, true)
	awkward := "it's \"q\"\nline two"
	withCmdline(t, &d, "101", "claude", "--append-system-prompt", awkward)
	if done, _, err := RunSuspend(context.Background(), d, "default", "1", false); err != nil || done != 1 {
		t.Fatalf("done=%d err=%v", done, err)
	}
	got := typedPlaceholder(t, f)
	if len(got) < 8 || got[5] != "--" || got[6] != "--append-system-prompt" || got[7] != awkward {
		t.Fatalf("typed %q", got)
	}
}

func TestSuspendEmptyFlagsStillWritesDashDash(t *testing.T) {
	f := suspendFake()
	d, _ := suspendFixture(t, f, true)
	if done, _, err := RunSuspend(context.Background(), d, "default", "1", false); err != nil || done != 1 {
		t.Fatalf("done=%d err=%v", done, err)
	}
	got := typedPlaceholder(t, f)
	if got[len(got)-1] != "--" {
		t.Fatalf("typed %q, want a trailing --", got)
	}
}

func TestSuspendRestartAddsNow(t *testing.T) {
	f := suspendFake()
	d, _ := suspendFixture(t, f, true)
	d.Restart = true
	withCmdline(t, &d, "101", "claude", "--model", "opus")
	if done, _, err := RunSuspend(context.Background(), d, "default", "1", false); err != nil || done != 1 {
		t.Fatalf("done=%d err=%v", done, err)
	}
	got := typedPlaceholder(t, f)
	want := []string{"--now", "--", "--model", "opus"}
	if strings.Join(got[5:], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("typed %q, want ... %q", got, want)
	}
}

// onePaneFake is a window with two Claude panes: %5 (pid 100) and %6 (600).
func onePaneFake() *tmuxctl.Fake {
	f := suspendFake()
	f.Replies["list-panes -t \"=default:=1\" -F \"#{pane_id}\t#{pane_pid}\""] = []string{"%5\t100", "%6\t600"}
	f.Replies["capture-pane -p -t \"%6\""] = screenEmptyPrompt
	f.Replies["capture-pane -epJ -S - -t \"%6\""] = []string{"six"}
	f.Replies["display-message -p -t \"%6\" \"#{session_name}\t#{window_index}\t#{pane_pid}\""] = []string{"default\t1\t600"}
	f.Replies["display-message -p -t \"%3\" \"#{session_name}\t#{window_index}\t#{pane_pid}\""] = []string{"default\t1\t300"}
	f.Replies["display-message -p -t \"%5\" \"#{session_name}\t#{window_index}\t#{pane_pid}\""] = []string{"default\t1\t100"}
	f.Replies["display-message -p -t \"%7\" \"#{session_name}\t#{window_index}\t#{pane_pid}\""] = []string{"default\t1\t700"}
	return f
}

func TestSuspendOnePane(t *testing.T) {
	f := onePaneFake()
	d, out := suspendFixture(t, f, true)
	done, failed, err := RunSuspendPane(context.Background(), d, "%6")
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v\n%s", done, failed, err, out.String())
	}
	joined := strings.Join(f.Calls, "\n")
	if !strings.Contains(joined, `send-keys -t "%6" "/exit"`) {
		t.Fatalf("%%6 got no /exit:\n%s", joined)
	}
	if strings.Contains(joined, `"%5"`) {
		t.Fatalf("%%5 must not be touched:\n%s", joined)
	}
}

type jsonResult struct {
	Pane      string `json:"pane"`
	Target    string `json:"target"`
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
	Reason    string `json:"reason"`
}

func decodeResults(t *testing.T, out string) []jsonResult {
	t.Helper()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("JSON must end in a newline: %q", out)
	}
	var rs []jsonResult
	if err := json.Unmarshal([]byte(out), &rs); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return rs
}

func TestSuspendPaneJSON(t *testing.T) {
	ctx := context.Background()
	// (a) a shell pane
	f := onePaneFake()
	d, out := suspendFixture(t, f, true)
	d.JSON = true
	done, failed, err := RunSuspendPane(ctx, d, "%3")
	if err != nil || done != 0 || failed != 0 {
		t.Fatalf("a: done=%d failed=%d err=%v", done, failed, err)
	}
	rs := decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Pane != "%3" || rs[0].SessionID != "" || rs[0].Result != "skipped" || rs[0].Reason != "no Claude in the pane" {
		t.Fatalf("a: %+v", rs)
	}
	if !strings.Contains(out.String(), `"session_id":""`) {
		t.Fatalf("a: session_id must be present when empty: %s", out.String())
	}
	// (b) a draft
	f = onePaneFake()
	f.Replies["capture-pane -p -t \"%5\""] = screenDraft
	d, out = suspendFixture(t, f, true)
	d.JSON = true
	done, failed, err = RunSuspendPane(ctx, d, "%5")
	if err != nil || done != 0 || failed != 1 {
		t.Fatalf("b: done=%d failed=%d err=%v", done, failed, err)
	}
	rs = decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Result != "failed" || !strings.Contains(rs[0].Reason, "input box not empty") || rs[0].SessionID != suspendSID || rs[0].Target != "default:1 %5" {
		t.Fatalf("b: %+v", rs)
	}
	// (c) a good pane
	f = onePaneFake()
	d, out = suspendFixture(t, f, true)
	d.JSON = true
	if done, failed, err = RunSuspendPane(ctx, d, "%5"); err != nil || done != 1 || failed != 0 {
		t.Fatalf("c: done=%d failed=%d err=%v", done, failed, err)
	}
	rs = decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Result != "suspended" || rs[0].SessionID != suspendSID {
		t.Fatalf("c: %+v", rs)
	}
	if strings.Contains(out.String(), "suspended 1") {
		t.Fatalf("no text lines in JSON mode: %s", out.String())
	}
}

func TestSuspendPaneAlreadySuspended(t *testing.T) {
	f := onePaneFake()
	d, out := suspendFixture(t, f, true)
	d.JSON = true
	if _, failed, err := RunSuspendPane(context.Background(), d, "%7"); err != nil || failed != 0 {
		t.Fatalf("failed=%d err=%v", failed, err)
	}
	rs := decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Result != "skipped" || rs[0].Reason != "already suspended" || rs[0].SessionID != "cccccccc-dddd-eeee-ffff-000000000000" {
		t.Fatalf("%+v", rs)
	}
}

func TestSuspendJSONDryRunAndWindow(t *testing.T) {
	f := onePaneFake()
	d, out := suspendFixture(t, f, true)
	d.JSON, d.DryRun = true, true
	done, _, err := RunSuspend(context.Background(), d, "default", "1", false)
	if err != nil || done != 2 {
		t.Fatalf("done=%d err=%v", done, err)
	}
	rs := decodeResults(t, out.String())
	if len(rs) != 2 || rs[0].Result != "would suspend" || rs[1].Result != "would suspend" {
		t.Fatalf("%+v", rs)
	}
}

func TestSuspendJSONEmptyIsArray(t *testing.T) {
	f := suspendFake()
	f.Replies["list-panes -t \"=default:=1\" -F \"#{pane_id}\t#{pane_pid}\""] = []string{"%1\t300"}
	d, out := suspendFixture(t, f, true)
	d.JSON = true
	if _, _, err := RunSuspend(context.Background(), d, "default", "1", false); err != nil {
		t.Fatal(err)
	}
	if out.String() != "[]\n" {
		t.Fatalf("got %q", out.String())
	}
}

func TestSuspendJSONEarlyFailure(t *testing.T) {
	ctx := context.Background()
	// --pane: the pane is gone (the fake has no reply for it, so it errors).
	f := suspendFake()
	d, out := suspendFixture(t, f, true)
	d.JSON = true
	done, failed, err := RunSuspendPane(ctx, d, "%9")
	if err != nil || done != 0 || failed != 1 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
	rs := decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Pane != "%9" || rs[0].Result != "failed" || rs[0].Reason == "" || !strings.Contains(out.String(), `"target":""`) {
		t.Fatalf("%s", out.String())
	}
	// Window form: the window name does not resolve.
	f = suspendFake()
	f.Replies[`list-windows -t "=default" -F "#{window_index}\t#{window_name}"`] = []string{"0\th"}
	d, out = suspendFixture(t, f, true)
	d.JSON = true
	done, failed, err = RunSuspend(ctx, d, "default", "nope", false)
	if err != nil || done != 0 || failed != 1 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
	rs = decodeResults(t, out.String())
	if len(rs) != 1 || rs[0].Pane != "" || rs[0].Target != "default:nope" || rs[0].Result != "failed" {
		t.Fatalf("%s", out.String())
	}
	// Scan failure.
	d, out = suspendFixture(t, suspendFake(), true)
	d.JSON = true
	d.Scan = func() (*procs.Table, error) { return nil, os.ErrPermission }
	if _, failed, err = RunSuspend(ctx, d, "", "", true); err != nil || failed != 1 {
		t.Fatalf("failed=%d err=%v", failed, err)
	}
	if rs = decodeResults(t, out.String()); len(rs) != 1 || rs[0].Result != "failed" {
		t.Fatalf("%s", out.String())
	}
}

func TestSuspendPaneNoLines(t *testing.T) {
	f := suspendFake()
	f.Replies["display-message -p -t \"%5\" \"#{session_name}\t#{window_index}\t#{pane_pid}\""] = []string{}
	d, _ := suspendFixture(t, f, true)
	_, _, err := RunSuspendPane(context.Background(), d, "%5")
	if err == nil || err.Error() != "pane %5: not found" {
		t.Fatalf("err = %v", err)
	}
}

// TestSuspendCommandUsage: the flag wiring refuses --pane with a window
// argument or with --all before touching tmux.
func TestSuspendCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{"claude-suspend", "--pane", "%5", "3"},
		{"claude-suspend", "--pane", "%5", "--all"},
		{"claude-suspend", "--pane", "5"},
	} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage: claude-suspend") {
			t.Errorf("%q: exit %d, stderr %q", args, code, errb.String())
		}
	}
}
