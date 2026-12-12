package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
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
