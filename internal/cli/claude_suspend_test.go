package cli

import (
	"context"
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
			"list-panes -t \"=default:1\" -F \"#{pane_id}\t#{pane_pid}\"":         {"%5\t100"},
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
func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	projects := t.TempDir()
	dir := filepath.Join(projects, "-home-u-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, suspendSID+".jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return projects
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
	d.ProjectsDir = writeTranscript(t, turn("user", 50*time.Hour), turn("assistant", time.Hour))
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
	d.ProjectsDir = writeTranscript(t, turn("user", 73*time.Hour), turn("assistant", 72*time.Hour), turn("system", time.Minute))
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
	d.ProjectsDir = t.TempDir()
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
	d.ProjectsDir = writeTranscript(t, turn("assistant", 72*time.Hour))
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
	d.ProjectsDir = writeTranscript(t, turn("assistant", 72*time.Hour))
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
	f.Replies["list-panes -t \"=default:0\" -F \"#{pane_id}\t#{pane_pid}\""] = []string{"%1\t300"} // ssh pane: skipped
	f.Replies[`list-clients -F "#{client_name}"`] = []string{}
	d, _ := suspendFixture(t, f, true)
	done, failed, err := RunSuspend(context.Background(), d, "", "", true)
	if err != nil || done != 1 || failed != 0 {
		t.Fatalf("done=%d failed=%d err=%v", done, failed, err)
	}
}
