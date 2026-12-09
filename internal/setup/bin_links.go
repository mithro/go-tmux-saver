package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// knownClaudeResumeSHA256 lists the content checksums of PREVIOUS
// claude-resume implementations that setup may replace with the symlink to
// this binary. Anything else sitting at the claude-resume path — an unknown
// script, a foreign binary, a symlink to some other tool — is the user's
// and is never touched.
var knownClaudeResumeSHA256 = map[string]bool{
	// rcfiles bin/claude-resume: the stdlib-python placeholder script this
	// binary's `claude-resume` subcommand is a port of (as deployed
	// 2026-06 → 2026-08).
	"7bfc1cbdd1e6c0df044a9838ea50c4d692201d0bf3920243eead1fe59055ce06": true,
}

// managedLink is one name setup keeps as a symlink to this binary, which
// dispatches on argv[0] (busybox-style, see cli.RunMultiCall).
type managedLink struct {
	// name is the command name; it prefixes every note and names the
	// Drift kind ("<name>-link").
	name string
	// path returns where env wants the link ("" = not managed).
	path func(env Env) string
	// knownSHA256 holds the content checksums of predecessor scripts that
	// may be replaced. nil = no known predecessor script.
	knownSHA256 map[string]bool
}

// claudeResumeLink manages env.ClaudeResumeLink (normally
// ~/bin/claude-resume).
var claudeResumeLink = managedLink{
	name:        "claude-resume",
	path:        func(env Env) string { return env.ClaudeResumeLink },
	knownSHA256: knownClaudeResumeSHA256,
}

// claudeSuspendLink manages env.ClaudeSuspendLink (normally
// ~/bin/claude-suspend). There is no known predecessor script, so only an
// absent path, a broken symlink or a symlink to an old go-tmux-saver
// binary is replaced.
var claudeSuspendLink = managedLink{
	name: "claude-suspend",
	path: func(env Env) string { return env.ClaudeSuspendLink },
}

// managedLinks is every link setup install/update/validate manage, in the
// order they are reported.
var managedLinks = []managedLink{claudeResumeLink, claudeSuspendLink}

// linkAction is what ensure decided about a managed link's path.
type linkAction int

const (
	linkOK      linkAction = iota // already the wanted symlink
	linkCreate                    // nothing there → create the symlink
	linkReplace                   // a replaceable predecessor → re-point it
	linkForeign                   // unknown item → leave it alone
)

// classify inspects path and decides whether setup owns it. Replaceable
// predecessors are exactly: a broken symlink; a symlink whose target is a
// go-tmux-saver binary (an old install location); and a script/file —
// plain or reached through the symlink — whose content checksum is in
// l.knownSHA256. binary is the wanted target.
func (l managedLink) classify(path, binary string) (linkAction, string) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return linkCreate, "absent"
		}
		return linkForeign, "unreadable: " + err.Error()
	}

	if fi.Mode()&os.ModeSymlink != 0 {
		dest, err := os.Readlink(path)
		if err != nil {
			return linkForeign, "unreadable symlink: " + err.Error()
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(path), dest)
		}
		if dest == binary {
			return linkOK, ""
		}
		if _, err := os.Stat(path); err != nil {
			return linkReplace, "broken symlink -> " + dest
		}
		if filepath.Base(dest) == "go-tmux-saver" {
			return linkReplace, "symlink to old go-tmux-saver binary " + dest
		}
		if l.isKnownScript(path) {
			return linkReplace, "symlink to known " + l.name + " script " + dest
		}
		return linkForeign, "symlink to a different tool: " + dest
	}

	if fi.Mode().IsRegular() {
		if l.isKnownScript(path) {
			return linkReplace, "known " + l.name + " script"
		}
		return linkForeign, "unknown file (not a known " + l.name + " script)"
	}
	return linkForeign, "not a file or symlink"
}

// isKnownScript reports whether path's content (following symlinks) is a
// known predecessor script.
func (l managedLink) isKnownScript(path string) bool {
	if len(l.knownSHA256) == 0 {
		return false
	}
	sum, ok := fileSHA256(path)
	return ok && l.knownSHA256[sum]
}

// fileSHA256 hashes path's content (following symlinks).
func fileSHA256(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), true
}

// ensure makes the link a symlink to env.Binary when its path is absent or
// holds a replaceable predecessor (see classify), and leaves anything
// unknown strictly alone. Returns whether it changed the filesystem and a
// human note describing the outcome. A dryRun classifies and reports
// without touching anything. No-op (with a note) when Env lacks the link
// path or binary.
func (l managedLink) ensure(env Env, dryRun bool) (changed bool, note string, err error) {
	link := l.path(env)
	if link == "" || env.Binary == "" {
		return false, l.name + ": not managed (no link path/binary configured)", nil
	}
	action, reason := l.classify(link, env.Binary)
	switch action {
	case linkOK:
		return false, fmt.Sprintf("%s: %s ok", l.name, link), nil
	case linkForeign:
		return false, fmt.Sprintf("%s: %s left unchanged (%s)", l.name, link, reason), nil
	}
	verb := map[linkAction]string{linkCreate: "created", linkReplace: "replaced"}[action]
	if dryRun {
		return true, fmt.Sprintf("%s: would have %s %s -> %s (%s)", l.name, verb, link, env.Binary, reason), nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return false, "", fmt.Errorf("%s link: %w", l.name, err)
	}
	// Symlink-then-rename so the path never transits a missing state.
	tmp := link + ".gts-tmp"
	os.Remove(tmp)
	if err := os.Symlink(env.Binary, tmp); err != nil {
		return false, "", fmt.Errorf("%s link: %w", l.name, err)
	}
	if err := os.Rename(tmp, link); err != nil {
		os.Remove(tmp)
		return false, "", fmt.Errorf("%s link: %w", l.name, err)
	}
	return true, fmt.Sprintf("%s: %s %s -> %s (%s)", l.name, verb, link, env.Binary, reason), nil
}

// drift reports the link as a Drift when ensure would change it (absent /
// broken / old binary / known script). A foreign item is deliberately NOT
// drift: setup will never touch it, so validate must not fail forever over
// it.
func (l managedLink) drift(env Env) (Drift, bool) {
	link := l.path(env)
	if link == "" || env.Binary == "" {
		return Drift{}, false
	}
	action, reason := l.classify(link, env.Binary)
	if action == linkCreate || action == linkReplace {
		return Drift{Path: link, Kind: l.name + "-link", Diff: reason}, true
	}
	return Drift{}, false
}

// EnsureClaudeResumeLink makes env.ClaudeResumeLink a symlink to env.Binary
// when the path is absent or holds a replaceable predecessor, and leaves
// anything unknown strictly alone (see managedLink.ensure).
func EnsureClaudeResumeLink(env Env, dryRun bool) (changed bool, note string, err error) {
	return claudeResumeLink.ensure(env, dryRun)
}

// ClaudeResumeDrift reports env.ClaudeResumeLink as a Drift when
// EnsureClaudeResumeLink would change it (see managedLink.drift).
func ClaudeResumeDrift(env Env) (Drift, bool) {
	return claudeResumeLink.drift(env)
}

// EnsureClaudeSuspendLink makes env.ClaudeSuspendLink a symlink to
// env.Binary when the path is absent or holds a replaceable predecessor,
// and leaves anything unknown strictly alone (see managedLink.ensure).
func EnsureClaudeSuspendLink(env Env, dryRun bool) (changed bool, note string, err error) {
	return claudeSuspendLink.ensure(env, dryRun)
}

// ClaudeSuspendDrift reports env.ClaudeSuspendLink as a Drift when
// EnsureClaudeSuspendLink would change it (see managedLink.drift).
func ClaudeSuspendDrift(env Env) (Drift, bool) {
	return claudeSuspendLink.drift(env)
}
