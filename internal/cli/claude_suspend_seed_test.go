package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mithro/go-tmux-saver/internal/config"
	"github.com/mithro/go-tmux-saver/internal/tmuxctl"
)

// TestClaudeSuspendWithoutSeedSession: claude-suspend only needs a session to
// send its commands through, so a server that has none of the configured
// seed_session's name is served too (claude-profile points it at any tmux -L
// server with --socket), and a pane that does not exist is still reported as
// one, in the JSON.
func TestClaudeSuspendWithoutSeedSession(t *testing.T) {
	sock := tmuxctl.StartTestServer(t) // creates "default"/"h", not "nonexistent-seed"
	cfgFile := writeConfigWithSeed(t, sock, "nonexistent-seed")
	for _, c := range []struct{ pane, reason string }{
		{"%0", "no Claude in the pane"},
		{"%999", "%999"},
	} {
		var out, errb bytes.Buffer
		Run([]string{"claude-suspend", "--pane", c.pane, "--json", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir()}, &out, &errb)
		var got []struct{ Pane, Result, Reason string }
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("pane %s: %v; stdout=%q stderr=%q", c.pane, err, out.String(), errb.String())
		}
		if len(got) != 1 || !strings.Contains(got[0].Reason, c.reason) {
			t.Errorf("pane %s: %+v", c.pane, got)
		}
	}
}

// TestClaudeSuspendNamedWithoutSeedSession: --all and a session with a window
// name their target too, so they are served by a server without the seed
// session as well.
func TestClaudeSuspendNamedWithoutSeedSession(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	cfgFile := writeConfigWithSeed(t, sock, "nonexistent-seed")
	for _, target := range [][]string{{"--all"}, {"default", "0"}} {
		var out, errb bytes.Buffer
		args := append([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir()}, target...)
		if code := Run(args, &out, &errb); code != 0 || !strings.Contains(out.String(), "would suspend 0, failed 0") {
			t.Errorf("%q: exit %d; stdout=%q stderr=%q", target, code, out.String(), errb.String())
		}
	}
}

// TestClaudeSuspendEmptyOrRelativeTarget: tmux reads an empty session as the
// one our client is attached to, whichever that is, and a negative index as
// relative to the current window: neither names a session to exit Claude in.
func TestClaudeSuspendEmptyOrRelativeTarget(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	t.Setenv("TMUX", tmuxctl.SocketPath(sock)+",1,0")
	t.Setenv("TMUX_PANE", "%0")
	for _, seed := range []string{"default", "nonexistent-seed"} {
		cfgFile := writeConfigWithSeed(t, sock, seed)
		for _, target := range [][]string{{"", "0"}, {"default", ""}, {""}, {"", ""}, {"default", "-1"}, {"--", "-1"}} {
			var out, errb bytes.Buffer
			args := append([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir()}, target...)
			if code := Run(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage:") {
				t.Errorf("seed %s, %q: exit %d; stdout=%q stderr=%q", seed, target, code, out.String(), errb.String())
			}
		}
	}
}

// TestClaudeSuspendWindowNumberThatIsNotThere: tmux takes a number that is no
// window's index for the start of a window's name, so a window that has closed
// must be an error, never the one window whose name starts with its number.
func TestClaudeSuspendWindowNumberThatIsNotThere(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	for _, name := range []string{"2.1.140", "3"} {
		if out, err := exec.Command("tmux", "-L", sock, "new-window", "-d", "-t", "=default:", "-n", name, "tail -f /dev/null").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	} // windows 0, 1 (2.1.140) and 2 (3)
	if out, err := exec.Command("tmux", "-L", sock, "move-window", "-s", "=default:2", "-t", "=default:7").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("TMUX", tmuxctl.SocketPath(sock)+",1,0")
	t.Setenv("TMUX_PANE", "%0")
	cfgFile := writeConfigWithSeed(t, sock, "default")
	for _, c := range []struct {
		target []string
		code   int
	}{
		{[]string{"default", "2"}, 1}, {[]string{"2"}, 1}, // the start of 2.1.140
		{[]string{"default", "3"}, 1}, // all of a name
		{[]string{"default", "1"}, 0}, {[]string{"7"}, 0},
		{[]string{"default", "2.1.140"}, 0},
	} {
		var out, errb bytes.Buffer
		args := append([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir()}, c.target...)
		code := Run(args, &out, &errb)
		if code != c.code || code != 0 && !strings.Contains(errb.String(), "no window "+c.target[len(c.target)-1]+" in session") {
			t.Errorf("%q: exit %d, want %d; stdout=%q stderr=%q", c.target, code, c.code, out.String(), errb.String())
		}
	}
	// The window going between the two questions is not answered by another.
	tr, err := tmuxctl.Dial(context.Background(), sock, "default")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if panes, err := windowPanes(context.Background(), tr, "default", 2); err == nil {
		t.Errorf("panes of a window that is not there: %v", panes)
	}
}

// TestClaudeSuspendEmptyFlagsAndMixedTargets: an empty flag is a failed $(…),
// not one left out, and --all takes no window: each would choose other
// sessions than were meant.
func TestClaudeSuspendEmptyFlagsAndMixedTargets(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	t.Setenv("TMUX", tmuxctl.SocketPath(sock)+",1,0")
	t.Setenv("TMUX_PANE", "%0")
	cfgFile := writeConfigWithSeed(t, sock, "default")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--socket", "", "--all"}, "--socket is empty"},
		{[]string{"--pane", "", "0"}, "--pane is empty"},
		{[]string{"--pane=", "--all"}, "--pane is empty"},
		{[]string{"--data-dir", "", "--all"}, "--data-dir is empty"},
		{[]string{"--config", "", "--all"}, "--config is empty"},
		{[]string{"--all", "0"}, "usage:"},
		{[]string{"--all", "default", "0"}, "usage:"},
	} {
		var out, errb bytes.Buffer
		args := append([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir()}, c.args...)
		if code := Run(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%q: exit %d; stdout=%q stderr=%q", c.args, code, out.String(), errb.String())
		}
	}
}

// TestSameFile: a server's socket is the same one through a linked directory,
// and by name when its file has been removed.
func TestSameFile(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two"} {
		if err := os.WriteFile(filepath.Join(real, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{filepath.Join(real, "one"), filepath.Join(link, "one"), true},
		{filepath.Join(real, "one"), filepath.Join(link, "two"), false},
		{filepath.Join(real, "gone"), real + "//gone", true},
		{filepath.Join(real, "gone"), filepath.Join(real, "gone2"), false},
		{"", "", false},
	} {
		if got := sameFile(c.a, c.b); got != c.want {
			t.Errorf("sameFile(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// TestClaudeSuspendNoServer: with no server at all it says so, as before.
func TestClaudeSuspendNoServer(t *testing.T) {
	cfgFile := writeConfigWithSeed(t, "no-such-server-for-claude-suspend", "nonexistent-seed")
	var out, errb bytes.Buffer
	if code := Run([]string{"claude-suspend", "--pane", "%0", "--json", "--config", cfgFile, "--data-dir", t.TempDir()}, &out, &errb); code != 1 || !strings.Contains(errb.String(), ErrNoServer.Error()) {
		t.Errorf("exit %d; stdout=%q stderr=%q", code, out.String(), errb.String())
	}
}

// TestClaudeSuspendNoSessionOnAnotherServer: the session-less form means the
// session this process's pane is in, and pane IDs are only unique within one
// server: on another server $TMUX_PANE is some unrelated pane, or none, and
// neither may choose a session to exit Claude in.
func TestClaudeSuspendNoSessionOnAnotherServer(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	for _, seed := range []string{"default", "nonexistent-seed"} {
		cfgFile := writeConfigWithSeed(t, sock, seed)
		for _, pane := range []string{"%0", "%999"} { // one that is there too, one that is not
			t.Setenv("TMUX", "/elsewhere/tmux-1000/main,2479,2")
			t.Setenv("TMUX_PANE", pane)
			var out, errb bytes.Buffer
			code := Run([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir(), "0"}, &out, &errb)
			if code != 2 || !strings.Contains(errb.String(), "another tmux server") {
				t.Errorf("seed %s, pane %s: exit %d; stdout=%q stderr=%q", seed, pane, code, out.String(), errb.String())
			}
		}
		// On its own server it is the pane's session, and a pane that has
		// gone is an error, never the session attached to.
		t.Setenv("TMUX", tmuxctl.SocketPath(sock)+",1,0")
		// Without the seed session that form is refused, as it always was.
		wants := map[string]int{"%0": 0, "%999": 2}
		if seed != "default" {
			wants = map[string]int{"%0": 1, "%999": 1}
		}
		for pane, want := range wants {
			t.Setenv("TMUX_PANE", pane)
			var out, errb bytes.Buffer
			if code := Run([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir(), "0"}, &out, &errb); code != want {
				t.Errorf("seed %s, own server, pane %s: exit %d, want %d; stdout=%q stderr=%q", seed, pane, code, want, out.String(), errb.String())
			}
		}
		for _, unset := range []string{"TMUX", "TMUX_PANE"} {
			t.Setenv("TMUX", tmuxctl.SocketPath(sock)+",1,0")
			t.Setenv("TMUX_PANE", "%0")
			os.Unsetenv(unset)
			var out, errb bytes.Buffer
			if code := Run([]string{"claude-suspend", "--dry-run", "--config", cfgFile, "--data-dir", t.TempDir(), "0"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "$"+unset+" unset") {
				t.Errorf("seed %s, %s unset: exit %d; stderr=%q", seed, unset, code, errb.String())
			}
		}
	}
}

// TestOpenAnyTransportPrefersTheSeedSession: another session is attached to
// only when there is no seed session, however the two sort.
func TestOpenAnyTransportPrefersTheSeedSession(t *testing.T) {
	sock := tmuxctl.StartTestServer(t)
	if out, err := exec.Command("tmux", "-L", sock, "new-session", "-d", "-s", "aaa", "tail -f /dev/null").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for seed, want := range map[string]string{"default": "default", "nonexistent-seed": "aaa"} {
		tr, err := openAnyTransport(context.Background(), config.Config{Socket: sock, SeedSession: seed})
		if err != nil {
			t.Fatal(err)
		}
		lines, err := tr.Run(context.Background(), `list-clients -F "#{client_session}"`)
		tr.Close()
		if err != nil || len(lines) != 1 || lines[0] != want {
			t.Errorf("seed %s: attached to %q (%v), want %s", seed, lines, err, want)
		}
	}
}
