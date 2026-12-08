package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mithro/go-tmux-saver/internal/snapshot"
)

// hermetic points HOME at an empty directory and leaves CLAUDE_CONFIG_DIR
// unset, so a claude-resume test never reads the real ~/.claude*.
func hermetic(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "") // restored on cleanup ...
	os.Unsetenv("CLAUDE_CONFIG_DIR")  // ... and really unset now
	return home
}

// noProfileLookPath finds every program but claude-profile.
func noProfileLookPath(name string) (string, error) {
	if name == "claude-profile" {
		return "", errors.New("not found")
	}
	return "/stub/" + name, nil
}

// TestClaudeResumeCLIExecsClaude drives the subcommand with a swapped exec:
// non-tty stdin/stdout (as in a send-keys restore) must resolve straight to
// exec'ing `claude --resume <sid>` without blocking for a keypress.
func TestClaudeResumeCLIExecsClaude(t *testing.T) {
	hermetic(t)
	var got []string
	execveFn = func(path string, argv []string, env []string) error {
		got = argv
		return nil
	}
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil }) // no test may exec for real

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	var out, errb bytes.Buffer
	code := Run([]string{"claude-resume", sid}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if len(got) != 3 || got[0] != "claude" || got[1] != "--resume" || got[2] != sid {
		t.Fatalf("exec argv = %q", got)
	}
	if !strings.Contains(out.String(), "will still try to resume") {
		t.Fatalf("banner = %q", out.String())
	}
}

// TestClaudeResumeCLIJunkSidPicker: junk id → plain `claude` picker.
func TestClaudeResumeCLIJunkSidPicker(t *testing.T) {
	hermetic(t)
	var got []string
	execveFn = func(path string, argv []string, env []string) error {
		got = argv
		return nil
	}
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	var out, errb bytes.Buffer
	if code := Run([]string{"claude-resume", "junk"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(got) != 1 || got[0] != "claude" {
		t.Fatalf("exec argv = %q", got)
	}
}

// TestRunMultiCallClaudeResume: invoked via a `claude-resume` symlink
// (argv0 basename), the binary IS the placeholder — args pass through as
// the subcommand's own.
func TestRunMultiCallClaudeResume(t *testing.T) {
	hermetic(t)
	var got []string
	execveFn = func(path string, argv []string, env []string) error {
		got = argv
		return nil
	}
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	var out, errb bytes.Buffer
	code := RunMultiCall("/home/tim/bin/claude-resume", []string{sid}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if len(got) != 3 || got[0] != "claude" || got[2] != sid {
		t.Fatalf("exec argv = %q", got)
	}
	// The ordinary name still dispatches subcommands normally.
	out.Reset()
	if code := RunMultiCall("/usr/bin/go-tmux-saver", []string{"version"}, &out, &errb); code != 0 || !strings.HasPrefix(out.String(), "go-tmux-saver ") {
		t.Fatalf("normal dispatch broken: %d %q", code, out.String())
	}
}

// TestClaudeResumeSavedOutputFile covers issue #15: --saved-output prints
// the file's content ABOVE the banner (the pane's pre-suspend console
// state), and flags are accepted after the positional session id too — the
// generated command lines keep the id directly after `claude-resume` so
// /proc re-detection still matches.
func TestClaudeResumeSavedOutputFile(t *testing.T) {
	hermetic(t)
	execveFn = func(path string, argv []string, env []string) error { return nil }
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	saved := filepath.Join(t.TempDir(), "saved.txt")
	if err := os.WriteFile(saved, []byte("previous console output\nlast line before suspend\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	for _, args := range [][]string{
		{"claude-resume", "--saved-output", saved, sid},
		{"claude-resume", sid, "--saved-output", saved}, // positional-first (generated form)
	} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 0 {
			t.Fatalf("%v: exit %d; stderr=%q", args, code, errb.String())
		}
		s := out.String()
		iOut, iBanner := strings.Index(s, "last line before suspend"), strings.Index(s, "Resume Claude session")
		if iOut < 0 || iBanner < 0 || iOut > iBanner {
			t.Fatalf("%v: saved output must precede the banner:\n%s", args, s)
		}
	}
}

// TestClaudeResumeSavedOutputFromStore: without --saved-output, the
// placeholder looks the pane up in the store's last snapshot by session id
// and prints (the tail of) its saved scrollback; --no-saved suppresses it.
func TestClaudeResumeSavedOutputFromStore(t *testing.T) {
	hermetic(t)
	execveFn = func(path string, argv []string, env []string) error { return nil }
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	dataDir := t.TempDir()
	gz, _ := snapshot.LookupCodec("gzip")
	store := &snapshot.Store{Dir: dataDir, Codec: gz}
	if err := store.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	snap := &snapshot.Snapshot{Schema: snapshot.SchemaVersion, TakenAt: time.Date(2026, 8, 27, 1, 0, 0, 0, time.UTC),
		Sessions: []snapshot.Session{{Name: "s", Windows: []snapshot.Window{{Index: 0, Name: "w",
			Panes: []snapshot.Pane{{Index: 0, Restore: snapshot.Restore{Kind: "claude", ClaudeSession: sid}}}}}}}}
	stg, err := store.Stage(snap, map[string][]byte{"s_0_0": []byte("store line one\nstore line two\n")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stg.Promote(); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeConfig(t, "{}")

	var out, errb bytes.Buffer
	code := Run([]string{"claude-resume", "--config", cfgPath, "--data-dir", dataDir, sid}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "store line two") {
		t.Fatalf("saved store output missing:\n%s", out.String())
	}
	if i, j := strings.Index(out.String(), "store line two"), strings.Index(out.String(), "Resume Claude session"); i > j {
		t.Fatalf("saved output must precede the banner:\n%s", out.String())
	}

	out.Reset()
	if code := Run([]string{"claude-resume", "--config", cfgPath, "--data-dir", dataDir, "--no-saved", sid}, &out, &errb); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(out.String(), "store line") {
		t.Fatalf("--no-saved must suppress the saved output:\n%s", out.String())
	}
}

// TestClaudeResumeAcceptsNow: claude-suspend --restart types
// `claude-resume <sid> --saved-output f --now -- <flags>`; the placeholder
// must accept --now and pass the flags after `--` on to Claude.
func TestClaudeResumeAcceptsNow(t *testing.T) {
	hermetic(t)
	var got []string
	execveFn = func(path string, argv []string, env []string) error {
		got = argv
		return nil
	}
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	var out, errb bytes.Buffer
	if code := Run([]string{"claude-resume", sid, "--now", "--", "--model", "x"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if strings.Contains(errb.String(), "flag provided but not defined") {
		t.Fatalf("stderr = %q", errb.String())
	}
	if want := []string{"claude", "--resume", sid, "--model", "x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("exec argv = %q, want %q", got, want)
	}
}

// TestClaudeResumeParsesFlagsAfterDashes: the whole typed line, through
// claude-profile when it is installed.
func TestClaudeResumeParsesFlagsAfterDashes(t *testing.T) {
	hermetic(t)
	var gotPath string
	var got, gotEnv []string
	execveFn = func(path string, argv []string, env []string) error {
		gotPath, got, gotEnv = path, argv, env
		return nil
	}
	lookPathFn = func(name string) (string, error) { return "/stub/" + name, nil }
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	saved := filepath.Join(t.TempDir(), "saved")
	if err := os.WriteFile(saved, []byte("old output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	args := []string{"claude-resume", sid, "--saved-output", saved, "--now", "--", "--model", "opus"}
	if code := Run(args, &out, &errb); code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if want := []string{"claude-profile", "run", "--", "--resume", sid, "--model", "opus"}; !reflect.DeepEqual(got, want) || gotPath != "/stub/claude-profile" {
		t.Fatalf("exec %q argv = %q, want %q", gotPath, got, want)
	}
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
			t.Fatalf("claude-profile must set the variable itself, env has %q", kv)
		}
	}
	if !strings.Contains(out.String(), "old output") || !strings.Contains(out.String(), "↳ resuming") {
		t.Fatalf("out = %q", out.String())
	}
}

// TestClaudeResumeFlagsFirstExtra: flags may precede the session id.
func TestClaudeResumeFlagsFirstExtra(t *testing.T) {
	hermetic(t)
	var got []string
	execveFn = func(path string, argv []string, env []string) error { got = argv; return nil }
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	var out, errb bytes.Buffer
	if code := Run([]string{"claude-resume", "--now", sid, "--", "--model", "opus"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d; stderr=%q", code, errb.String())
	}
	if want := []string{"claude", "--resume", sid, "--model", "opus"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("exec argv = %q, want %q", got, want)
	}
}

// TestClaudeResumeFlagsFirstSameAsSidFirst: the flags-first form behaves
// like the generated one: flags after the id are claude-resume's own, and
// the session's flags follow `--`.
func TestClaudeResumeFlagsFirstSameAsSidFirst(t *testing.T) {
	hermetic(t)
	lookPathFn = noProfileLookPath
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })

	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	var runs [][]string
	var outs []string
	for _, args := range [][]string{
		{"claude-resume", sid, "--no-saved", "--now", "--", "--model", "opus"},
		{"claude-resume", "--no-saved", sid, "--now", "--", "--model", "opus"},
	} {
		var got []string
		execveFn = func(path string, argv []string, env []string) error { got = argv; return nil }
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 0 {
			t.Fatalf("%v: exit %d; stderr=%q", args, code, errb.String())
		}
		runs = append(runs, got)
		outs = append(outs, out.String())
	}
	if want := []string{"claude", "--resume", sid, "--model", "opus"}; !reflect.DeepEqual(runs[0], want) || !reflect.DeepEqual(runs[1], want) {
		t.Fatalf("argv = %q and %q, want both %q", runs[0], runs[1], want)
	}
	if outs[0] != outs[1] {
		t.Fatalf("output differs:\n%q\n%q", outs[0], outs[1])
	}
}

// TestClaudeResumeNotFoundNamesProgram: the message names the program that
// was looked up (claude-profile when it is installed), not always claude.
func TestClaudeResumeNotFoundNamesProgram(t *testing.T) {
	hermetic(t)
	execveFn = func(path string, argv []string, env []string) error { t.Fatal("exec"); return nil }
	calls := 0
	lookPathFn = func(name string) (string, error) {
		calls++
		if calls == 1 { // claude-profile is on PATH when asked about ...
			return "/stub/" + name, nil
		}
		return "", errors.New("gone") // ... and gone when it is run
	}
	t.Cleanup(func() { execveFn, lookPathFn = nil, nil })
	var out, errb bytes.Buffer
	code := Run([]string{"claude-resume", "--no-saved", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}, &out, &errb)
	if code != 127 || !strings.Contains(errb.String(), "`claude-profile` not found on PATH") {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
}

func TestEnvWithReplacesExisting(t *testing.T) {
	got := envWith([]string{"A=1", "CLAUDE_CONFIG_DIR=/old", "B=2"}, map[string]string{"CLAUDE_CONFIG_DIR": "/new"}, nil)
	if want := []string{"A=1", "B=2", "CLAUDE_CONFIG_DIR=/new"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
	if got := envWith([]string{"A=1"}, nil, nil); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("env = %q", got)
	}
}

func TestEnvWithUnset(t *testing.T) {
	got := envWith([]string{"A=1", "CLAUDE_CONFIG_DIR=/old"}, nil, []string{"CLAUDE_CONFIG_DIR"})
	if want := []string{"A=1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
}

// TestClaudeResumeInheritedConfigDir: without claude-profile, a session in
// ~/.claude is resumed with no CLAUDE_CONFIG_DIR even when the shell
// inherited one, and a ~/.claude-work session gets that directory.
func TestClaudeResumeInheritedConfigDir(t *testing.T) {
	sid := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	for _, tc := range []struct{ dir, want string }{
		{".claude", ""},
		{".claude-work", "CLAUDE_CONFIG_DIR="},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", "/elsewhere")
			tdir := filepath.Join(home, tc.dir, "projects", "-x")
			if err := os.MkdirAll(tdir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var gotEnv []string
			execveFn = func(path string, argv []string, env []string) error { gotEnv = env; return nil }
			lookPathFn = noProfileLookPath
			t.Cleanup(func() { execveFn, lookPathFn = nil, nil })
			var out, errb bytes.Buffer
			if code := Run([]string{"claude-resume", "--no-saved", sid}, &out, &errb); code != 0 {
				t.Fatalf("exit %d; stderr=%q", code, errb.String())
			}
			var vals []string
			for _, kv := range gotEnv {
				if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
					vals = append(vals, kv)
				}
			}
			if tc.want == "" && len(vals) != 0 {
				t.Fatalf("~/.claude session kept %q", vals)
			}
			if tc.want != "" && !reflect.DeepEqual(vals, []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(home, tc.dir)}) {
				t.Fatalf("env = %q", vals)
			}
		})
	}
}
