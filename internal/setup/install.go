package setup

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// timerUnits are the two systemd --user timers Install enables/starts and
// Update restarts.
var timerUnits = []string{"go-tmux-saver.timer", "go-tmux-saver-watch.timer"}

// shutdownUnit saves the tmux state at stop time. It is enabled/started like
// the timers, but deliberately NOT in timerUnits: Update restarts timerUnits,
// and restarting this unit would run its ExecStop — an unwanted save on every
// `setup update`. Its ExecStop changes take effect after daemon-reload
// without a restart anyway.
const shutdownUnit = "go-tmux-saver-shutdown.service"

// enabledUnits are the units Install `enable --now`s and Validate checks are
// enabled+active: the timers plus the shutdown unit.
var enabledUnits = append(append([]string{}, timerUnits...), shutdownUnit)

// retiredRelUnits are managed unit files that earlier versions installed but
// this version no longer produces. Update deletes them so upgrading an
// existing install doesn't leave a stale unit behind. The alert@ unit backed
// the removed email path (go-tmux-saver no longer notifies out-of-band);
// nothing references it any more.
var retiredRelUnits = []string{"systemd/user/go-tmux-saver-alert@.service"}

// WriteFiles atomically writes each of files under dir (ConfigHome-relative
// Rel paths), creating parent directories as needed (RULING R32: the
// go-tmux-saver/ directory — which holds the 0600 config.json — is created
// 0700; systemd/user/ and the tmux-server.service.d/ drop-in directory stay
// 0755). It performs no systemd/tmux side effects — Install uses it and
// then does those; the `setup generate --dir` CLI subcommand uses it
// directly to materialize files into an arbitrary directory without
// touching the user's real systemd state.
//
// RULING R50: an EXISTING config.json is never overwritten — the same
// protection Update has always had, applied one level down so Install and
// `setup generate --dir` over a live config home inherit it too. config.json
// is user-editable and generated only as a starting point; re-running
// `setup install` used to silently reset it to the defaults.
func WriteFiles(dir string, files []Managed) error {
	for _, f := range files {
		full := filepath.Join(dir, f.Rel)
		if f.Rel == RelConfigJSON {
			if _, err := os.Stat(full); err == nil {
				continue
			}
		}
		if err := ensureManagedDir(filepath.Dir(full), dirModeFor(f.Rel)); err != nil {
			return fmt.Errorf("setup: mkdir for %s: %w", f.Rel, err)
		}
		if err := writeManaged(full, f.Content, f.Mode); err != nil {
			return fmt.Errorf("setup: write %s: %w", f.Rel, err)
		}
	}
	return nil
}

// dirModeFor returns the mode WriteFiles creates rel's parent directory
// with (RULING R32): go-tmux-saver/ is 0700, everything else (systemd/user/
// and its tmux-server.service.d/ drop-in subdirectory) is 0755.
func dirModeFor(rel string) os.FileMode {
	if strings.HasPrefix(rel, "go-tmux-saver/") {
		return 0o700
	}
	return 0o755
}

// ensureManagedDir creates dir (and any missing parents) so dir itself ends
// up at exactly mode. Plain os.MkdirAll(dir, mode) can't guarantee this: it
// applies mode to every directory it creates along the way — wrong here,
// since dir's parents (e.g. ConfigHome, systemd/user/) must stay at the
// default 0755 regardless of dir's own mode — and mode itself is subject to
// umask. So parents are created at 0755 first (a no-op if they already
// exist), then dir is created (or left alone if it exists) and explicitly
// chmod'd to mode.
func ensureManagedDir(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dir, mode); err != nil && !os.IsExist(err) {
		return err
	}
	return os.Chmod(dir, mode)
}

// writeManaged atomically writes content to path with the given mode: write
// to path+".part", chmod it explicitly (os.WriteFile's mode is subject to
// umask), then rename over path. It assumes path's parent directory already
// exists (see ensureManagedDir).
func writeManaged(path string, content []byte, mode os.FileMode) (err error) {
	part := path + ".part"
	defer func() {
		if err != nil {
			os.Remove(part)
		}
	}()
	if err = os.WriteFile(part, content, mode); err != nil {
		return err
	}
	if err = os.Chmod(part, mode); err != nil {
		return err
	}
	return os.Rename(part, path)
}

// readManagedFile reads the file that should hold f's content at
// env.ConfigHome/f.Rel, returning its bytes and mode. Validate and Update
// share this as their "what's actually on disk" read; they differ only in
// how they interpret the result (Validate reports missing/differs/mode
// Drifts and parses+Validates config.json instead of byte-comparing it;
// Update treats an up-to-date file as nothing-to-do and never even calls
// this for an existing config.json).
func readManagedFile(env Env, f Managed) (data []byte, mode os.FileMode, err error) {
	full := filepath.Join(env.ConfigHome, f.Rel)
	data, err = os.ReadFile(full)
	if err != nil {
		return nil, 0, err
	}
	if info, statErr := os.Stat(full); statErr == nil {
		mode = info.Mode().Perm()
	}
	return data, mode, nil
}

// Install writes every file in files under env.ConfigHome, then makes
// systemd aware of them: `daemon-reload` (so it picks up the new/changed
// units and the tmux-server.service drop-in) followed by
// `enable --now` on both timers.
func Install(env Env, files []Managed) error {
	if err := WriteFiles(env.ConfigHome, files); err != nil {
		return err
	}
	if _, err := env.Systemctl("--user", "daemon-reload"); err != nil {
		return fmt.Errorf("setup: daemon-reload: %w", err)
	}
	args := append([]string{"--user", "enable", "--now"}, enabledUnits...)
	if _, err := env.Systemctl(args...); err != nil {
		return fmt.Errorf("setup: enable units: %w", err)
	}
	return ensureLinkAndReport(env, false)
}

// ensureLinkAndReport ensures every managedLinks entry and prints each
// note when something happened (or was deliberately refused) — a silent
// "already ok" stays silent, so Update's write path calling Install doesn't
// double-log.
func ensureLinkAndReport(env Env, dryRun bool) error {
	for _, l := range managedLinks {
		changed, note, err := l.ensure(env, dryRun)
		if err != nil {
			return err
		}
		if env.Stdout != nil && (changed || strings.Contains(note, "left unchanged")) {
			fmt.Fprintln(env.Stdout, note)
		}
	}
	return nil
}

// Update rewrites the managed files that have drifted from files (missing,
// content-differs, or wrong mode), restarts the timers so any changed
// unit/timer content takes effect, and reports which Rel paths changed.
//
// config.json is special-cased: once it exists on disk it is never
// rewritten by Update (it is user-editable, generated fresh only by `setup
// generate`/`install` or when altogether missing) — this mirrors Validate,
// which likewise never content-diffs config.json.
//
// With dryRun, Update computes and prints the same changed list — each
// preceded by a "would update: <rel>" line and followed by the same
// diffLines output Validate's "differs" Drift carries — but writes nothing
// and issues no systemctl calls.
func Update(env Env, files []Managed, dryRun bool) (changed []string, err error) {
	var toWrite []Managed
	diffs := make(map[string]string)
	for _, f := range files {
		full := filepath.Join(env.ConfigHome, f.Rel)

		if f.Rel == RelConfigJSON {
			if _, statErr := os.Stat(full); statErr == nil {
				// Never overwrite an existing config.json. WriteFiles
				// enforces this too (RULING R50); this check additionally
				// keeps config.json out of the reported "changed" list and
				// out of the dry-run diff.
				continue
			}
		}

		data, mode, readErr := readManagedFile(env, f)
		upToDate := readErr == nil && bytes.Equal(data, f.Content) && mode == f.Mode.Perm()
		if upToDate {
			continue
		}
		changed = append(changed, f.Rel)
		toWrite = append(toWrite, f)
		diffs[f.Rel] = diffLines(string(f.Content), string(data))
	}

	// Delete unit files this version no longer manages (e.g. the removed
	// alert@ unit), reported alongside the written changes.
	removed, err := pruneRetired(env, dryRun)
	if err != nil {
		return append(changed, removed...), err
	}

	// The managed links are checked on every Update, including when no
	// managed file changed — a broken/stale link is drift too.
	if err := ensureLinkAndReport(env, dryRun); err != nil {
		return append(changed, removed...), err
	}

	if len(changed) == 0 && len(removed) == 0 {
		return nil, nil
	}

	if dryRun {
		for _, rel := range changed {
			fmt.Fprintf(env.Stdout, "would update: %s\n", rel)
			fmt.Fprint(env.Stdout, diffs[rel])
		}
		return append(changed, removed...), nil
	}

	for _, rel := range changed {
		fmt.Fprintf(env.Stdout, "updating: %s\n", rel)
	}
	if len(toWrite) > 0 {
		if err := Install(env, toWrite); err != nil {
			return append(changed, removed...), err
		}
		args := append([]string{"--user", "restart"}, timerUnits...)
		if _, err := env.Systemctl(args...); err != nil {
			return append(changed, removed...), fmt.Errorf("setup: restart timers: %w", err)
		}
	} else if len(removed) > 0 {
		// Only retired files were removed — Install (with its daemon-reload)
		// never ran, but systemd must still forget the deleted unit.
		if _, err := env.Systemctl("--user", "daemon-reload"); err != nil {
			return append(changed, removed...), fmt.Errorf("setup: daemon-reload: %w", err)
		}
	}
	return append(changed, removed...), nil
}

// pruneRetired deletes each retiredRelUnits file present under
// env.ConfigHome. It is best-effort about the systemd side: it disables any
// lingering instances and clears failed state (ignoring errors — a template
// unit with no instances has nothing to disable), then removes the file. The
// caller triggers the daemon-reload that makes systemd forget it. With dryRun
// it only reports what it would remove.
func pruneRetired(env Env, dryRun bool) (removed []string, err error) {
	for _, rel := range retiredRelUnits {
		full := filepath.Join(env.ConfigHome, rel)
		if _, statErr := os.Stat(full); statErr != nil {
			continue // already gone (the common case on a clean install)
		}
		removed = append(removed, rel)
		if dryRun {
			fmt.Fprintf(env.Stdout, "would remove: %s\n", rel)
			continue
		}
		fmt.Fprintf(env.Stdout, "removing: %s\n", rel)
		unit := filepath.Base(rel)
		env.Systemctl("--user", "disable", "--now", unit)
		env.Systemctl("--user", "reset-failed", unit)
		if rmErr := os.Remove(full); rmErr != nil && !os.IsNotExist(rmErr) {
			return removed, fmt.Errorf("setup: remove retired %s: %w", rel, rmErr)
		}
	}
	return removed, nil
}
