# Claude Code integration

go-tmux-saver treats [Claude Code](https://claude.com/claude-code) sessions
as first-class pane state: a pane running Claude is saved as *which
conversation it held*, restored as a confirm-first placeholder (never a
stampede of relaunched Claudes), and can be parked and picked back up on
demand. This document describes the whole integration; the
[README](../README.md) has the one-paragraph summary.

All screenshots below are generated from **synthetic** sessions — a
fabricated transcript, a stub `claude`, a scratch tmux server — by
[`docs/screenshots/generate.py`](screenshots/generate.py); no real session
data appears anywhere in this repository.

## How a Claude pane is detected at save time

For every pane, the collector walks the pane's `/proc` process subtree and
classifies it (`internal/procs.Resolve`):

1. **Registry match** — a process with comm `claude` whose pid has an entry
   in `<CLAUDE_CONFIG_DIR or ~/.claude>/sessions/<pid>.json` (written by
   Claude Code itself) gives the session id directly. The variable is read
   from `/proc/<pid>/environ` of `claude` processes only. The entry's
   `procStart` is validated against
   the live process start time, so a recycled pid or stale file never
   attaches the wrong conversation.
2. **Command-line fallback** — any process in the subtree whose cmdline
   matches `claude-resume <uuid>` or `--resume <uuid>`. This is what makes
   the integration self-describing: a pane still sitting at the
   *placeholder* (below) resolves back to the same session, so
   save → restore → save round-trips losslessly.

The snapshot records `{"kind": "claude", "claude_session": "<uuid>"}` for
the pane — never the conversation content itself.

![the suspended pane saves back as the same Claude session](images/claude-roundtrip.svg)

## The claude-resume placeholder

On restore, each Claude pane gets ` claude-resume <session-id> …` typed
into its shell instead of a blind `claude --resume`: restoring N panes must
not stampede N Claude processes (and their MCP servers) onto a box at once.
The placeholder is **built into the binary** (`go-tmux-saver
claude-resume`, also invoked via the `~/bin/claude-resume` symlink that
`setup install` manages — see below). It shows *which* conversation the
pane held and waits:

![restored Claude pane — go-tmux-saver claude-resume](images/claude-resume-banner.svg)

- The banner is read from the session's transcript, found in the `projects/`
  directory of `~/.claude` or of any `~/.claude-*` config directory (each
  Claude profile has its own): project directory (`~`-shortened), git branch, a
  one-line label (title > rolling summary > first user prompt), worktree
  and last-active time when present.
- Above the banner it reprints the pane's **saved console output** — an
  explicit `--saved-output <file>` (whole file; claude-suspend passes one),
  else the pane's scrollback looked up in the store's last snapshot by
  session id (`--saved-lines` tail, default 100). On a full restore the
  scrollback replay already did this, so the planner passes `--no-saved`.
- **Enter** resumes (or nothing to press with `--now`, which claude-suspend
  `--restart` types: the banner and the "resuming" line still print, only
  the wait is skipped): the placeholder `exec`s `claude --resume <id>` *from
  the session's original launch directory*. `claude --resume` is
  project-scoped by the current directory's munged name, so the chdir is
  what makes resume work regardless of where the pane was recreated — and
  it is worktree-aware (tested for inner `.worktrees/`, global
  worktree directories, side-by-side worktrees, and munge near-collisions;
  the transcript's own launch cwd always wins). A deleted launch directory
  skips the chdir and still attempts the resume.
- **Which Claude starts.** With `claude-profile` on `PATH` the placeholder
  runs `claude-profile run -- --resume <id> …`: claude-profile finds the
  profile that owns the session and starts it in that profile's own systemd
  scope. Without it, `claude --resume <id> …` runs directly, with
  `CLAUDE_CONFIG_DIR` set to the config directory that holds the transcript
  unless that is `~/.claude`.
- **The session's flags.** Arguments after `--`
  (`claude-resume <id> --saved-output f --now -- --model opus`) are the
  flags the session was started with, which claude-suspend replays; they
  follow `--resume <id>` when Claude starts.
- **Ctrl-C** leaves a plain shell in the pane.
- A missing or unrecognised session id falls back to plain `claude` (the
  resume picker); a non-tty stdin announces and resumes without blocking.

## claude-suspend: parking a live session

`claude-suspend` is the reverse door: it turns a *running* Claude pane into
the placeholder, on demand.

![claude-suspend — /exit, confirm, park behind the placeholder](images/claude-suspend.svg)

For each Claude pane in the target window it:

1. **checks the pane is safe to type into**: the visible screen must end in
   Claude's input box — a rule, an *empty* `❯` line, a rule — with no turn
   running (`esc to interrupt`). An unsent draft would otherwise be
   submitted with `/exit` appended, and in an open dialog Enter would pick
   the highlighted option. Anything else is reported (`input box not empty
   or a dialog is open — not suspended`), counted as failed, and left
   untouched,
2. captures the pane's scrollback to `<data-dir>/suspend/` (the future
   placeholder's `--saved-output`),
3. types `/exit` — text first, Enter after a beat, so Claude's
   slash-command palette has settled,
4. **confirms Claude actually exited** by polling `/proc` for the process,
   bounded by `--exit-timeout` (default 30 s). On timeout the pane is
   reported and left running — never force-killed, and the placeholder is
   never typed into a live session,
5. types ` claude-resume <session-id> --saved-output <capture> -- <flags>`
   into the now-shell pane. The `--` is always written, so an empty flag
   list is visible; with `--restart` a `--now` comes before it.

### The session's flags are kept

The Claude process's command line is read from `/proc` and the flags it was
started with (`--model`, `--add-dir`, `--dangerously-skip-permissions`, ...)
follow the `--`, so the resumed session starts with them again. Not replayed:

- **the prompt**: positional arguments (and everything after a literal `--`),
- **options that select a session**: `--resume`/`-r`, `--continue`/`-c`,
  `--session-id`, `--from-pr`, `--teleport`, `--cloud`, `--fork-session`
  (the placeholder adds its own `--resume`); a short one written with its
  value attached or combined (`-r<id>`, `-wfoo`, `-pc`) goes whole,
- **options that start something new**: `--environment <id>` (a new cloud
  session) and `--file <specs...>` (downloads files at startup),
- **options that change where or how it runs**: `--worktree`/`-w`, `--tmux`,
  `--bg`/`--background`, `--desktop`, and the non-interactive `--print`/`-p`
  (plus `--version` and `--help`).

Options this build does not know are kept as they are. The rules live in
`internal/claudeargs`.

Target forms:

```sh
claude-suspend 5            # window 5 of the session group you're in ($TMUX_PANE)
claude-suspend rcfiles      # window by name, same session group
claude-suspend default 5    # explicit session group + window
claude-suspend --all        # every Claude session on the whole server
claude-suspend --pane %5    # exactly one pane, wherever it is
```

With `--pane` a pane that runs no Claude is reported rather than skipped
silently (`no Claude in the pane`), and so is one already at the placeholder
(`already suspended`). A number is a window's index and nothing else: where
there is no window 5, `5` is an error, not a window whose name starts with it. A
window linked into several sessions is suspended, and reported, once.

`--pane`, `--all` and a window are three ways to name the target: more than one
of them is a usage error (exit 2). So are an empty session or window name or an
empty flag, which a failed `$(…)` in a script gives, and a negative window index.

`--socket NAME` picks another tmux server (`tmux -L NAME`). With `--pane`,
`--all` or a session and a window, the server needs no session named like the
config's `seed_session`: without one, `claude-suspend` attaches to the first
session there is to send its commands, which clears the alert flags of that
session's current window, in a dry run too. The form with a window alone means
the session you are in: it needs the `seed_session` (or, as tmux matches names, a
session whose name starts with it), and on another server than the one you are in
it is refused (exit 2). Name the session too if the window is linked into several
sessions, if tmux has been restarted since this shell started, or from a
`run-shell` or `display-popup` key binding: the session found can then be another
one.

### Output for other tools: `--json`, `--restart`

`--json` (with any target form, and with `--dry-run`) prints one JSON array
instead of the text lines and the summary, followed by a newline; `[]` when
no pane was considered. One object per Claude pane considered:

```json
{"pane":"%5","target":"main:4 %5","session_id":"<uuid>","result":"suspended","reason":"..."}
```

`result` is `suspended`, `skipped`, `failed` or `would suspend` (a dry run);
`reason` is left out when empty; `session_id` is `""` when the pane has no
Claude; `pane` is `""` for a window that could not be listed or resolved.

A run that fails early, once it is running (the process table cannot be
scanned, the pane given to `--pane` no longer exists, the live tmux windows
cannot be listed, a window argument matches nothing), still prints one array
holding a single `failed` object whose `reason` is the error, and exits 1.
Its `target` is `""` for `--pane`, `--all` for `--all`, and the window
argument (`<session>:<window>`) otherwise. A failure before that point
(config, transport, the claude-suspend binary, a window alone where the
session you are in cannot be told, a usage error) prints text on stderr and no
array. The exit status is as without `--json`: 1 when any pane failed.

`--restart` makes the typed placeholder carry `--now`, which asks
`claude-resume` to start the session at once instead of waiting for Enter.

Panes not running Claude are skipped silently (window and `--all` forms;
`--pane` reports it); a pane already at the
placeholder resolves as Claude but has no live process, so it is skipped
too (suspend is idempotent).

### Parking only idle sessions

On a long-lived server, sessions nobody has touched for days still hold a
`claude` process (and its MCP children) each. `--idle-for` limits any
target form to sessions whose **last user or assistant turn** in the
transcript is at least that old:

```sh
claude-suspend --all --idle-for 48h --dry-run   # list candidates, touch nothing
claude-suspend --all --idle-for 48h             # park them
```

The transcript's modification time is deliberately not used:
`/remote-control` appends bookkeeping entries to every open session, so it
says nothing about whether anyone used it. A session with no transcript or
no turn yet is skipped, since resuming it would fail with "No conversation
found". Every skipped pane is reported with its reason (`active 3h0m0s
ago`, `no transcript or no turn yet`).

The idle filter runs before the input-box check, so busy active sessions
are skipped as active rather than reported as mid-turn failures.

`--dry-run` works with or without `--idle-for`. It still runs the
read-only input-box check, so a candidate holding a draft or parked on a
dialog shows up as a failure exactly as a real run would treat it. One
known gap: a `claude --worktree` session stops at the keep/remove-worktree
dialog after `/exit` and times out, leaving the pane mid-dialog (#43).

## The ~/bin/claude-resume and ~/bin/claude-suspend symlinks

`setup install`/`update` manage `~/bin/claude-resume` and
`~/bin/claude-suspend` as symlinks to the binary (busybox-style: invoked
by either name, the binary runs that subcommand), so restores from
historical tmux-resurrect saves and muscle memory keep working, and
`claude-suspend` runs as a command of its own, with no external script.
`setup validate` reports a link that `update` would create or repair as
drift (`claude-resume-link` / `claude-suspend-link`).

Replacement is strictly limited to known predecessors — an absent path, a
broken symlink, a symlink to an old go-tmux-saver binary, or (for
`claude-resume` only) the known rcfiles claude-resume script, by content
checksum. `claude-suspend` has no predecessor script. Anything else at
either path is left untouched and reported, and deliberately never
counted as validate drift.

## Configuration

| key | default | meaning |
|---|---|---|
| `claude_resume_path` | `""` | command typed into restored Claude panes. Empty = the built-in `claude-resume` subcommand; a path selects an external helper |
| `allowlist` | includes `claude`, `claude-resume` | process names eligible for argv-restore; Claude detection itself is not allowlist-gated |

## Privacy

Snapshots store the session **id**, the pane's terminal scrollback (as any
pane's is, honouring `contents.enabled`), and nothing from the transcript.
The transcript under `projects/` of `~/.claude` or any `~/.claude-*` config
directory is only *read*, at placeholder-display time, on the machine it
already lives on; so are the `sessions/` registries of those directories at
save time. `/proc/<pid>/environ` is read for `claude` processes only, and
only for the one variable `CLAUDE_CONFIG_DIR`.
