package procs

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fakeProc(t *testing.T, root, pid, comm, environ string) {
	t.Helper()
	d := filepath.Join(root, pid)
	writeFile(t, filepath.Join(d, "stat"), pid+" ("+comm+") S 1 1 1 0 0 0 0 0 0 0 0 0 0 0 20 0 1 0 5000 0 0\n")
	writeFile(t, filepath.Join(d, "cmdline"), comm+"\x00")
	writeFile(t, filepath.Join(d, "environ"), environ)
}

func TestScanReadsClaudeConfigDir(t *testing.T) {
	root := t.TempDir()
	env := "A=b\x00CLAUDE_CONFIG_DIR=/h/.claude-work\x00"
	fakeProc(t, root, "10", "claude", env)
	fakeProc(t, root, "11", "bash", env)
	fakeProc(t, root, "12", "claude", "CLAUDE_CONFIG_DIR=\x00")
	fakeProc(t, root, "13", "claude", "A=b\x00")
	tb, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	for pid, want := range map[int]string{10: "/h/.claude-work", 11: "", 12: "", 13: ""} {
		if p, _ := tb.Get(pid); p.ConfigDir != want {
			t.Errorf("pid %d ConfigDir = %q, want %q", pid, p.ConfigDir, want)
		}
	}
}

func TestScanUnreadableEnvironLeavesConfigDirEmpty(t *testing.T) {
	root := t.TempDir()
	fakeProc(t, root, "10", "claude", "")
	if err := os.Remove(filepath.Join(root, "10", "environ")); err != nil {
		t.Fatal(err)
	}
	tb, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := tb.Get(10); !ok || p.ConfigDir != "" {
		t.Fatalf("proc = %+v ok=%v", p, ok)
	}
}

func TestRegistryFollowsConfigDir(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude-work", "sessions", "77.json"),
		`{"sessionId":"abc-work","procStart":"5000"}`)
	reg := ClaudeRegistry{Home: home}
	p := Proc{PID: 77, Comm: "claude", StartTime: "5000", ConfigDir: filepath.Join(home, ".claude-work")}
	if id, ok := reg.SessionFor(p); !ok || id != "abc-work" {
		t.Fatalf("with ConfigDir: %q %v", id, ok)
	}
	p.ConfigDir = ""
	if id, ok := reg.SessionFor(p); ok {
		t.Fatalf("without ConfigDir resolved %q from ~/.claude", id)
	}
}

func TestConfigDirs(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".claude", ".claude-b", ".claude-a", ".other"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(home, ".claude.json"), "{}")
	got := ConfigDirs(home)
	want := []string{filepath.Join(home, ".claude"), filepath.Join(home, ".claude-a"), filepath.Join(home, ".claude-b")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ConfigDirs = %v, want %v", got, want)
	}
}
