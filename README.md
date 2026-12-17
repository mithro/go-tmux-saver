# go-tmux-saver

`go-tmux-saver` snapshots and restores tmux sessions — windows, panes, layouts,
working directories, running commands, and (optionally) pane scrollback — over
a single tmux control-mode connection, rather than shelling out to `tmux` once
per pane the way tmux-resurrect does. It is a from-scratch replacement for the
tmux-resurrect + tmux-continuum stack, built after that stack failed silently
on ten64 in several independent ways (see the design doc). Snapshots are
written atomically to a per-host data directory, with a guard against
degenerate saves, retention/pruning, and drift-checked systemd `--user` units
for periodic saving, on-start restore, and staleness watching. It surfaces
problems in-band — the systemd journal, a `failed` unit, and an in-tmux
status-line indicator — and never notifies out-of-band.

## Install

From the signed apt repository at <https://mith.ro/go-tmux-saver/>, on Debian
or Raspberry Pi OS. There is one per suite: `trixie`, `forky` and `sid` for
amd64, i386, arm64, armhf and riscv64, and `raspbian-trixie` and
`raspbian-forky` for 32-bit Raspberry Pi OS (ARMv6). Put your suite's name in
place of `trixie` below:

```sh
sudo install -d -m0755 /etc/apt/keyrings
curl -fsSL https://mith.ro/go-tmux-saver/go-tmux-saver.gpg | sudo tee /etc/apt/keyrings/go-tmux-saver.gpg > /dev/null
echo "deb [signed-by=/etc/apt/keyrings/go-tmux-saver.gpg] https://mith.ro/go-tmux-saver/trixie/ ./" \
  | sudo tee /etc/apt/sources.list.d/go-tmux-saver.list
sudo apt update
sudo apt install go-tmux-saver
```

The repository's signing key is
`79A4 32B9 7182 E54E E82B  D171 F97A 944B 18E5 7BEF`
(`gpg --show-keys /etc/apt/keyrings/go-tmux-saver.gpg` shows it).

The package installs only `/usr/bin/go-tmux-saver`; per-user units,
keybindings and `config.json` are created by `go-tmux-saver setup install`.
`go-tmux-saver --version` prints the package's version without its suite
suffix: `0.17.post3` is `0.17` and 3 commits.

Every push to `main` is a build: the [Debian packages workflow](.github/workflows/deb.yml)
publishes the packages to the apt repository and to a
[GitHub Release](https://github.com/mithro/go-tmux-saver/releases) tagged
`build-<version>`, with the static binaries. `vX.Y` tags are made by hand, when
the version should change.

### Build

```sh
CGO_ENABLED=0 go build -ldflags "-s -w -X github.com/mithro/go-tmux-saver/internal/cli.Version=$(git describe --tags --match 'v[0-9]*')" -o go-tmux-saver ./cmd/go-tmux-saver
```

Requires Go 1.26+. The binary is self-contained (`CGO_ENABLED=0`); copy it
anywhere on `$PATH`.

## Usage

Every subcommand accepts `--config <path>` (default: the XDG config path),
plus `--socket`/`--data-dir` overrides where applicable. Run
`go-tmux-saver <command> -h` for the full flag list.

Set `GTS_TRACE=1` to print per-phase timings (dial, `/proc` scan, each
collection command, the `capture-pane` loop, staging) to stderr — a save's
wall time is dominated by tmux's own `capture-pane` cost, and this shows the
split. Off by default; normal output is unchanged.

- **`save`** — snapshot the running tmux server.
  ```sh
  go-tmux-saver save --auto --no-display
  ```
  `--auto` makes "no tmux server" a clean `skipped` exit (for timer units);
  `--no-display` suppresses the in-tmux `display-message` summary. Prints
  `kept panes=N …` (new snapshot written) or `unchanged panes=N …` (nothing
  changed since the last save). Only one save runs against a data directory
  at a time: if another already holds the lock this one prints
  `skipped: save in progress` and exits 0.

- **`restore`** — graft a saved snapshot onto the running server.
  ```sh
  go-tmux-saver restore --on-start   # only if the server is seed-only; else "skipped: server not seed-only"
  go-tmux-saver restore --merge      # default: restore additively into whatever is live now
  ```

  **Previewing and test restores.** Two ways to see what a restore would do
  without risking the real server:
  ```sh
  # Print the exact planned tmux commands, replays and skips — nothing runs:
  go-tmux-saver restore --dry-run

  # Full test restore into a DISPOSABLE tmux server on a separate socket
  # (started automatically with -f /dev/null, so none of your tmux config,
  # plugins or hooks run there; the configured socket is never touched):
  go-tmux-saver restore --sandbox try1
  tmux -L try1 attach        # inspect the restored layout, scrollback, panes
  tmux -L try1 kill-server   # discard the sandbox when done
  ```
  Both accept `--snapshot <dir>` to test a specific snapshot instead of
  `last`, and `--no-contents` to skip scrollback replay. Note a sandbox
  restore is a REAL restore into that server: allowlisted commands (ssh,
  editors, …) are relaunched in its panes and Claude panes get their
  claude-resume placeholder — kill the sandbox server to end them.

  **Dead panes.** A pane whose process has exited but which tmux keeps
  (`remain-on-exit`) is saved like any other — layout, output — plus its
  exit status or signal, and restored *dead*: it shows its saved output
  and tmux's "Pane is dead (status N …)" line, exactly as it was. It is
  not relaunched and gets no shell; `respawn-pane` brings it back to life
  as usual. (Only that pane gets `remain-on-exit`; your window/global
  setting is untouched.) The replayed output includes the original "Pane
  is dead" line with the original time, followed by a fresh one.

- **Claude Code integration** — panes running [Claude
  Code](https://claude.com/claude-code) are saved as *which conversation
  they held* (detected via `/proc` + Claude's own session registry, id
  only — never transcript content). A restore types a confirm-first
  **`claude-resume`** placeholder into each such pane (project, branch and
  a one-line summary above an Enter-to-resume prompt — no stampede of N
  relaunched Claudes), and **`claude-suspend`** parks a *running* session
  behind that same placeholder on demand (`/exit`, confirm, re-type, keeping
  the session's flags) — or, with `--all --idle-for 48h`, every session idle
  that long. `claude-suspend --pane %5 [--json] [--restart]` handles one pane
  and reports in JSON for other tools.
  `setup` manages `~/bin/claude-resume` and `~/bin/claude-suspend` as
  symlinks to the binary, so both names work as commands with no external
  script. Full details, target forms, the symlinks' strict
  replace-only-known rules, worktree behaviour and screenshots: **[docs/claude-integration.md](docs/claude-integration.md)**.

- **`status`** — last save time, recent events, timer state, data dir.
  ```sh
  go-tmux-saver status
  go-tmux-saver status --check-fresh   # exit 1 if the last good save is stale
  go-tmux-saver status --json          # machine-readable (same data, no exit-code change)
  ```
  `--check-fresh` is what the watch unit runs, in text mode: stale ⇒ a
  `STALE: …` line and exit 1, which puts `go-tmux-saver-watch.service` into
  `failed` and records it in the journal; fresh ⇒ exit 0. That failed unit is
  the whole signal — go-tmux-saver sends no mail; attach your own systemd
  `OnFailure=` drop-in to the watch unit if you want one. `--json` only
  changes the output format — it can be combined with `--check-fresh`.

- **`prune`** — remove snapshots outside the configured retention policy.
  ```sh
  go-tmux-saver prune --dry-run
  ```

- **`setup`** — manage the systemd `--user` units and tmux.conf snippet.
  ```sh
  go-tmux-saver setup generate               # print the managed files to stdout (=== <path> === separators)
  go-tmux-saver setup generate --dir ./out   # ...or render them into a directory, still touching nothing else
  go-tmux-saver setup install                # install units + tmux.conf snippet, enable timers
  go-tmux-saver setup validate               # report drift between installed files and what generate would produce
  go-tmux-saver setup validate --json        # same, as {"ok":bool,"drifts":[{"path","kind","diff"}]}
  go-tmux-saver setup update                 # re-render and apply drift, restarting affected units
  ```
  An existing `config.json` is never overwritten by `install`, `generate
  --dir` or `update` — it is yours to edit; delete it to get a fresh
  default. `validate`/`update` exit 1 when drift was found.

- **`import-resurrect`** — one-time conversion of an existing tmux-resurrect save into a go-tmux-saver snapshot.
  ```sh
  go-tmux-saver import-resurrect ~/.tmux/resurrect/tmux_resurrect_*.txt --contents ~/.tmux/resurrect/pane_contents.tar.gz
  ```

- **`version`** — print the build version.

## Data directory layout

Everything lives under `$XDG_DATA_HOME/go-tmux-saver` (default
`~/.local/share/go-tmux-saver`, mode `0700`), overridable per-command with
`--data-dir`:

| Path | What it is |
|------|------------|
| `snap-<UTC timestamp>/layout.json` | one snapshot: sessions, windows, panes, layouts, cwds, restore commands |
| `snap-<UTC timestamp>/panes/<session>_<win>_<pane>.txt.gz` | that snapshot's pane scrollback, one file per pane (hardlinked to the previous snapshot when unchanged) |
| `snap-<UTC timestamp>.tmp/` | a save still staging; swept by the next save that holds the lock |
| `last` | symlink to the newest good snapshot — what `restore` reads |
| `rejected/snap-<…>/` | snapshots the degenerate-save guard refused, kept for inspection |
| `events.log` | append-only, tab-separated: time, outcome, counts, duration, file, detail |
| `fresh` | empty marker; its mtime is the last good save, and `status --check-fresh` compares against it |
| `replay/<run-id>/<pane>.txt` | scrollback a restore `cat`s back into panes; swept by the next restore |
| `.lock` | flock held for the duration of a save, so two saves never race |

## config.json keys

`$XDG_CONFIG_HOME/go-tmux-saver/config.json` (mode `0600`). Every key is
optional — anything absent falls back to the built-in default that `setup
generate` prints.

| Key | Default | Meaning |
|-----|---------|---------|
| `socket` | `main` | tmux socket name (`tmux -L <socket>`) |
| `seed_session` / `seed_window` | `default` / `h` | the always-present shell; `restore --on-start` only acts on a server holding nothing but this, and it is never touched by a restore |
| `interval_minutes` | `10` | the save timer's period (rendered into the timer unit) |
| `watch_stale_factor` | `3` | staleness limit = `interval_minutes × this`; past it `status --check-fresh` fails `go-tmux-saver-watch.service` and the in-tmux indicator turns red |
| `warn_stale_factor` | `2` | the in-tmux indicator turns yellow past `interval_minutes × this` (before the red `watch_stale_factor` limit) |
| `status_indicator` | `true` | show the in-tmux stale-save indicator in the status line (see below) |
| `allowlist` | see `procs.DefaultAllowlist` | process names a pane's command may be relaunched from; anything else restores as a plain shell |
| `guard.min_panes` | `5` | below this pane count the degenerate-save guard doesn't engage |
| `guard.divisor` | `3` | reject a save with fewer than `last ÷ divisor` panes |
| `contents.enabled` | `true` | capture and replay pane scrollback |
| `contents.codec` | `gzip` | compression for pane content files |
| `retention.keep` | `50` | recent snapshots always kept |
| `retention.daily_days` | `30` | days over which one snapshot per day is kept beyond `keep` |
| `retention.rejected` | `20` | rejected snapshots kept |
| `claude_resume_path` | `""` (built-in) | command typed into restored Claude panes. Empty = the binary's own `claude-resume` subcommand (no extra script needed); set a path to use an external helper instead |

The data directory is derived, not configurable in the file — use
`--data-dir` or `$XDG_DATA_HOME`.

### Stale-save indicator

`setup` appends a segment to tmux's `status-right` that stays invisible while
saves are current and shows a coloured warning once the last good save ages
past the thresholds — yellow at `warn_stale_factor × interval_minutes`, red at
`watch_stale_factor × interval_minutes` (or `⚠ no save` when there is none).
It is a plain status-line command, `go-tmux-saver freshness --tmux`, re-run
each `status-interval`; it only stats the last-save marker (no tmux
connection). This catches a stalled autosave that whoever is at the terminal
can see, complementing the watch unit's journal signal. Set `status_indicator` to `false`
to turn it off (no `setup update` needed). Run `go-tmux-saver freshness` (no
`--tmux`) for a one-line `fresh`/`warn`/`stale`/`no save` health check.

## How it works

See the design spec at
[`docs/superpowers/specs/2026-08-22-go-tmux-saver-design.md`](docs/superpowers/specs/2026-08-22-go-tmux-saver-design.md)
for the full architecture (save engine, restore/merge rules, systemd unit
topology, failure handling) and
[`docs/superpowers/plans/2026-08-22-go-tmux-saver-core.md`](docs/superpowers/plans/2026-08-22-go-tmux-saver-core.md)
for the task-by-task implementation plan this repo was built from.

## Running the tests

```sh
make test            # plain `go test ./...`
make test-sandboxed  # for hosts that also run a production tmux server
```

Parts of the suite start real, throwaway tmux servers. Two safeguards keep
those from ever touching a production tmux server on the same machine (a
workstation, or a host like a router where go-tmux-saver runs for real):

- **Socket isolation is always on.** Each test package's `TestMain` calls
  `internal/tmuxtest.Isolate`, which points `TMUX_TMPDIR` at a private,
  throwaway directory (and unsets `TMUX`) before any server starts. Every
  test socket then lives under that directory instead of `/tmp/tmux-$UID/`,
  so a test can neither see, reuse, nor clobber the real server — even a plain
  `go test ./...` is safe. An already-set `TMUX_TMPDIR` is respected, so an
  outer sandbox composes with it.
- **`make test-sandboxed` adds resource limits.** It runs the suite under a
  transient `systemd-run --user --scope` cgroup capping memory, CPU and task
  count (defaults `2G` / `300%` / `4096`, overridable via `GTS_TEST_MEM`,
  `GTS_TEST_CPU`, `GTS_TEST_TASKS`), so the tests cannot swamp a live host. It
  also scrubs the environment and cleans up afterwards. Use it on any machine
  running a tmux server you care about. See
  [`scripts/sandboxed-test.py`](scripts/sandboxed-test.py).

## Status

This is Plan 1 (core tool) — save/restore/status/prune/setup/import are
all implemented and tested. Packaging and fleet rollout (a signed apt repo,
the Ansible role that deploys and enables it, and retiring the old
tmux-resurrect/tmux-continuum rcfiles config) is **Plan 2**, not yet started.
