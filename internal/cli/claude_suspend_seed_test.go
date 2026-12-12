package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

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
