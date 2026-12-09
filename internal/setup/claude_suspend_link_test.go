package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// suspendLinkEnv builds an Env managing <tmp>/bin/claude-suspend with a
// fake installed binary at <tmp>/usr/go-tmux-saver, returning env and both
// paths.
func suspendLinkEnv(t *testing.T) (Env, string, string) {
	t.Helper()
	_, resume, binary := linkEnv(t)
	link := filepath.Join(filepath.Dir(resume), "claude-suspend")
	return Env{ClaudeSuspendLink: link, Binary: binary}, link, binary
}

func mustEnsureSuspend(t *testing.T, env Env) (bool, string) {
	t.Helper()
	changed, note, err := EnsureClaudeSuspendLink(env, false)
	if err != nil {
		t.Fatal(err)
	}
	return changed, note
}

func TestClaudeSuspendLinkCreatedWhenAbsent(t *testing.T) {
	env, link, binary := suspendLinkEnv(t)
	if d, ok := ClaudeSuspendDrift(env); !ok || d.Kind != "claude-suspend-link" || d.Diff != "absent" {
		t.Fatalf("drift = %+v ok=%v, want absent claude-suspend-link drift", d, ok)
	}
	changed, note := mustEnsureSuspend(t, env)
	if !changed || !strings.HasPrefix(note, "claude-suspend: ") || !strings.Contains(note, "created") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	assertPointsAt(t, link, binary)
	if _, ok := ClaudeSuspendDrift(env); ok {
		t.Fatal("no drift expected once the link is correct")
	}
}

func TestClaudeSuspendLinkOKWhenCorrect(t *testing.T) {
	env, link, binary := suspendLinkEnv(t)
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}
	changed, note := mustEnsureSuspend(t, env)
	if changed || note != "claude-suspend: "+link+" ok" {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	assertPointsAt(t, link, binary)
	if _, ok := ClaudeSuspendDrift(env); ok {
		t.Fatal("no drift expected for a correct link")
	}
}

func TestClaudeSuspendLinkReplacesBrokenSymlink(t *testing.T) {
	env, link, binary := suspendLinkEnv(t)
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), link); err != nil {
		t.Fatal(err)
	}
	if d, ok := ClaudeSuspendDrift(env); !ok || !strings.Contains(d.Diff, "broken") {
		t.Fatalf("drift = %+v ok=%v, want broken-symlink drift", d, ok)
	}
	changed, note := mustEnsureSuspend(t, env)
	if !changed || !strings.Contains(note, "replaced") || !strings.Contains(note, "broken symlink") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	assertPointsAt(t, link, binary)
}

func TestClaudeSuspendLinkReplacesOldBinarySymlink(t *testing.T) {
	env, link, binary := suspendLinkEnv(t)
	old := filepath.Join(t.TempDir(), "go-tmux-saver")
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}
	changed, note := mustEnsureSuspend(t, env)
	if !changed || !strings.Contains(note, "old go-tmux-saver") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	assertPointsAt(t, link, binary)
}

func TestClaudeSuspendLinkLeavesForeignAlone(t *testing.T) {
	// Unknown plain file.
	env, link, _ := suspendLinkEnv(t)
	os.MkdirAll(filepath.Dir(link), 0o755)
	content := []byte("#!/bin/sh\nmy own tool\n")
	if err := os.WriteFile(link, content, 0o755); err != nil {
		t.Fatal(err)
	}
	changed, note := mustEnsureSuspend(t, env)
	if changed || !strings.Contains(note, "left unchanged") || !strings.Contains(note, "not a known claude-suspend script") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	if got, err := os.ReadFile(link); err != nil || string(got) != string(content) {
		t.Fatalf("foreign file changed: %q %v", got, err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("foreign file must remain a plain file")
	}
	if _, ok := ClaudeSuspendDrift(env); ok {
		t.Fatal("foreign item must NOT be drift (validate would fail forever)")
	}

	// Symlink to a different, working tool.
	env2, link2, _ := suspendLinkEnv(t)
	other := filepath.Join(t.TempDir(), "sometool")
	if err := os.WriteFile(other, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(link2), 0o755)
	if err := os.Symlink(other, link2); err != nil {
		t.Fatal(err)
	}
	changed, note = mustEnsureSuspend(t, env2)
	if changed || !strings.Contains(note, "different tool") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	if dest, _ := os.Readlink(link2); dest != other {
		t.Fatalf("foreign symlink re-pointed to %q", dest)
	}
	if _, ok := ClaudeSuspendDrift(env2); ok {
		t.Fatal("foreign symlink must NOT be drift")
	}
}

// TestClaudeSuspendLinkIgnoresClaudeResumeChecksums: the known-script list
// belongs to claude-resume; a file at the claude-suspend path with one of
// those checksums is still foreign.
func TestClaudeSuspendLinkIgnoresClaudeResumeChecksums(t *testing.T) {
	script := []byte("#!/usr/bin/env python3\n# synthetic claude-resume\n")
	sum := sha256.Sum256(script)
	key := hex.EncodeToString(sum[:])
	knownClaudeResumeSHA256[key] = true
	t.Cleanup(func() { delete(knownClaudeResumeSHA256, key) })

	env, link, _ := suspendLinkEnv(t)
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.WriteFile(link, script, 0o755); err != nil {
		t.Fatal(err)
	}
	changed, note := mustEnsureSuspend(t, env)
	if changed || !strings.Contains(note, "left unchanged") {
		t.Fatalf("changed=%v note=%q", changed, note)
	}
	if _, ok := ClaudeSuspendDrift(env); ok {
		t.Fatal("a claude-resume checksum must not make claude-suspend drift")
	}
}

func TestClaudeSuspendLinkDryRun(t *testing.T) {
	env, link, _ := suspendLinkEnv(t)
	changed, note, err := EnsureClaudeSuspendLink(env, true)
	if err != nil || !changed || !strings.Contains(note, "claude-suspend: would have created") {
		t.Fatalf("changed=%v note=%q err=%v", changed, note, err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("dry run must not create the link")
	}

	// A broken symlink is reported as a would-be replacement and kept.
	gone := filepath.Join(t.TempDir(), "gone")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(gone, link); err != nil {
		t.Fatal(err)
	}
	changed, note, err = EnsureClaudeSuspendLink(env, true)
	if err != nil || !changed || !strings.Contains(note, "would have replaced") {
		t.Fatalf("changed=%v note=%q err=%v", changed, note, err)
	}
	if dest, _ := os.Readlink(link); dest != gone {
		t.Fatalf("dry run re-pointed the link to %q", dest)
	}
}

func TestClaudeSuspendLinkUnconfiguredIsNoop(t *testing.T) {
	changed, _, err := EnsureClaudeSuspendLink(Env{}, false)
	if err != nil || changed {
		t.Fatalf("unconfigured env: changed=%v err=%v", changed, err)
	}
	if _, ok := ClaudeSuspendDrift(Env{}); ok {
		t.Fatal("unconfigured env must not drift")
	}
}

// TestInstallUpdateValidateManageBothLinks: Install creates both links,
// Validate reports a broken claude-suspend link as drift, Update (dry run)
// reports without changing it, and Update repairs it.
func TestInstallUpdateValidateManageBothLinks(t *testing.T) {
	env, resume, binary := linkEnv(t)
	suspend := filepath.Join(filepath.Dir(resume), "claude-suspend")
	env.ClaudeSuspendLink = suspend
	env.ConfigHome = t.TempDir()
	env.Systemctl = func(args ...string) (string, error) { return "", nil }
	env.TmuxBindings = func() (string, error) { return "", nil }
	var out strings.Builder
	env.Stdout = &out

	files, err := Render(Params{Version: "vtest", Binary: binary, Socket: "s", SeedSession: "default", SeedWindow: "h", IntervalMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(env, files); err != nil {
		t.Fatal(err)
	}
	assertPointsAt(t, resume, binary)
	assertPointsAt(t, suspend, binary)
	if !strings.Contains(out.String(), "claude-resume: ") || !strings.Contains(out.String(), "claude-suspend: ") {
		t.Fatalf("install output = %q, want notes for both links", out.String())
	}

	// Break the claude-suspend link.
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Remove(suspend); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gone, suspend); err != nil {
		t.Fatal(err)
	}
	var linkDrift []Drift
	for _, d := range Validate(env, files) {
		if strings.HasSuffix(d.Kind, "-link") {
			linkDrift = append(linkDrift, d)
		}
	}
	if len(linkDrift) != 1 || linkDrift[0].Kind != "claude-suspend-link" || linkDrift[0].Path != suspend {
		t.Fatalf("link drift = %+v, want one claude-suspend-link drift", linkDrift)
	}

	out.Reset()
	if _, err := Update(env, files, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "claude-suspend: would have replaced") {
		t.Fatalf("dry-run update output = %q", out.String())
	}
	if dest, _ := os.Readlink(suspend); dest != gone {
		t.Fatalf("dry-run update re-pointed the link to %q", dest)
	}

	out.Reset()
	if _, err := Update(env, files, false); err != nil {
		t.Fatal(err)
	}
	assertPointsAt(t, suspend, binary)
	if !strings.Contains(out.String(), "claude-suspend: replaced") {
		t.Fatalf("update output = %q, want the replaced note", out.String())
	}
	if strings.Contains(out.String(), "claude-resume") {
		t.Fatalf("update output = %q, the correct claude-resume link must stay silent", out.String())
	}
}
