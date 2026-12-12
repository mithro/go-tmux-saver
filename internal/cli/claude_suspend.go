package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mithro/go-tmux-saver/internal/claudeargs"
	"github.com/mithro/go-tmux-saver/internal/config"
	"github.com/mithro/go-tmux-saver/internal/procs"
	"github.com/mithro/go-tmux-saver/internal/restore"
	"github.com/mithro/go-tmux-saver/internal/resume"
	"github.com/mithro/go-tmux-saver/internal/tmuxctl"
)

// SuspendDeps bundles what RunSuspend needs so tests can drive it with a
// tmuxctl.Fake, fixture /proc tables and no real sleeping.
type SuspendDeps struct {
	T   tmuxctl.Transport
	Reg procs.ClaudeRegistry
	// Scan re-reads the process table — called once up front and again on
	// every exit-confirmation poll.
	Scan      func() (*procs.Table, error)
	Allowlist []string
	// Exe is the binary whose claude-resume placeholder gets typed into
	// the pane after Claude exits.
	Exe string
	// SavedDir receives one pane-capture file per suspended pane, handed
	// to the placeholder via --saved-output (issue #15).
	SavedDir    string
	Out         io.Writer
	Sleep       func(time.Duration)
	ExitTimeout time.Duration
	// IdleFor, when > 0, restricts suspension to sessions whose last
	// user/assistant turn is at least this old (issue #46). ConfigDirs are
	// the Claude config directories their transcripts may live in; Now is the
	// clock.
	IdleFor    time.Duration
	ConfigDirs []string
	Now        func() time.Time
	// DryRun reports what would be suspended without touching any pane.
	DryRun bool
	// JSON prints one JSON array of SuspendResult to Out (and no text
	// lines) when the run ends: claude-profile's monitor parses it.
	JSON bool
	// Restart types claude-resume --now, so the session starts again
	// without waiting for Enter.
	Restart bool
}

// SuspendResult is one Claude pane considered by claude-suspend; with --json
// the keys are an interface other tools read. SessionID is "" (but present)
// when the pane has no Claude, Pane is "" for a window that could not be
// listed or resolved, Reason is left out when empty.
type SuspendResult struct {
	Pane      string `json:"pane"`
	Target    string `json:"target"`
	SessionID string `json:"session_id"`
	Result    string `json:"result"` // suspended, skipped, failed or would suspend
	Reason    string `json:"reason,omitempty"`
}

// reporter prints each result as a text line as it happens (unless the run
// is --json) and keeps them all for the JSON array and the counts.
type reporter struct {
	seen map[string]bool // the panes suspendWindow has dealt with
	d    SuspendDeps
	rs   []SuspendResult
}

func (r *reporter) add(res SuspendResult) {
	r.rs = append(r.rs, res)
	if r.d.JSON {
		return
	}
	sid := ""
	if res.SessionID != "" {
		sid = " (" + res.SessionID[:8] + "…)"
	}
	switch res.Result {
	case "suspended":
		fmt.Fprintf(r.d.Out, "suspended %s%s\n", res.Target, sid)
	case "would suspend":
		fmt.Fprintf(r.d.Out, "would suspend %s%s %s\n", res.Target, sid, res.Reason)
	case "skipped":
		fmt.Fprintf(r.d.Out, "skip %s%s: %s\n", res.Target, sid, res.Reason)
	default:
		fmt.Fprintf(r.d.Out, "error: %s: %s\n", res.Target, res.Reason)
	}
}

// finish writes the JSON array (never null) when asked, and returns how
// many panes were suspended (or would be) and how many failed.
func (r *reporter) finish() (done, failed int, err error) {
	for _, res := range r.rs {
		switch res.Result {
		case "suspended", "would suspend":
			done++
		case "failed":
			failed++
		}
	}
	if r.d.JSON {
		rs := r.rs
		if rs == nil {
			rs = []SuspendResult{}
		}
		b, err := json.Marshal(rs)
		if err != nil {
			return done, failed, err
		}
		fmt.Fprintf(r.d.Out, "%s\n", b)
	}
	return done, failed, nil
}

// lastTurn is when session sid last had a user or assistant entry in its
// transcript. The transcript's mtime is useless for this: /remote-control
// appends bridge/system entries to every open session. ok=false when there
// is no transcript or no turn yet (a never-messaged session).
func lastTurn(configDirs []string, sid string) (time.Time, bool) {
	path, _ := resume.FindTranscriptIn(configDirs, sid)
	if path == "" {
		return time.Time{}, false
	}
	m, ok := resume.ReadMeta(path)
	if !ok || m.LastTS == "" {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, m.LastTS)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

// idleGate decides whether a Claude pane passes the --idle-for filter. It
// returns a short note for the report line: the idle age when it passes,
// the reason when it doesn't.
func idleGate(d SuspendDeps, sid string) (pass bool, note string) {
	if d.IdleFor <= 0 {
		return true, ""
	}
	ts, ok := lastTurn(d.ConfigDirs, sid)
	if !ok {
		return false, "no transcript or no turn yet"
	}
	age := d.Now().Sub(ts).Round(time.Minute)
	if age < d.IdleFor {
		return false, fmt.Sprintf("active %s ago", age)
	}
	return true, fmt.Sprintf("idle %s", age)
}

// shellArgQuote renders argv as a single-quoted, space-joined string safe
// for a pane's shell to re-parse (same rules as restore's shellQuote).
func shellArgQuote(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

// claudeInPane resolves the pane's Claude session and its claude PROCESS
// inside the pane's subtree, or ok=false when the pane isn't running Claude.
// sid is also set when the pane resolves as Claude without a live process
// (the placeholder: claude-resume or --resume on a command line).
func claudeInPane(tb *procs.Table, reg procs.ClaudeRegistry, allowlist []string, panePID int) (proc procs.Proc, sid string, ok bool) {
	r := procs.Resolve(tb, reg, panePID, allowlist)
	if r.Kind != "claude" || r.ClaudeSession == "" {
		return procs.Proc{}, "", false
	}
	for _, pid := range tb.Subtree(panePID) {
		if p, ok := tb.Get(pid); ok && p.Comm == "claude" {
			return p, r.ClaudeSession, true
		}
	}
	// Resolved via a placeholder cmdline (claude-resume/--resume) rather
	// than a live claude process — nothing to suspend.
	return procs.Proc{}, r.ClaudeSession, false
}

// isInputRule reports whether a screen line is one of the horizontal rules
// that frame Claude's input box (the top one may carry a session title).
func isInputRule(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "─") && strings.HasSuffix(t, "─")
}

// promptBlocker inspects the visible screen of a Claude pane and returns ""
// only when /exit can be typed safely: Claude idle at an EMPTY input box.
// Otherwise it names the reason. Typing into anything else destroys work:
// a draft would be submitted with /exit appended (issue #42), and in an
// open dialog Enter picks the highlighted option.
func promptBlocker(screen []string) string {
	last := -1
	for i, l := range screen {
		if strings.Contains(l, "esc to interrupt") {
			return "Claude is mid-turn"
		}
		if strings.HasPrefix(strings.TrimLeft(l, " "), "❯") {
			last = i
		}
	}
	if last < 0 {
		return "no Claude input box on screen"
	}
	// The input box is exactly: rule, one ❯ line, rule. A multi-line draft
	// or a dialog (whose ❯ marks the highlighted option) breaks the frame.
	if last == 0 || last == len(screen)-1 || !isInputRule(screen[last-1]) || !isInputRule(screen[last+1]) {
		return "input box not empty or a dialog is open"
	}
	if strings.TrimSpace(strings.TrimPrefix(strings.TrimLeft(screen[last], " "), "❯")) != "" {
		return "input box not empty"
	}
	return ""
}

// checkPrompt captures the pane's visible screen and refuses to proceed
// unless promptBlocker finds it safe.
func checkPrompt(ctx context.Context, t tmuxctl.Transport, paneID string) error {
	screen, err := t.Run(ctx, fmt.Sprintf("capture-pane -p -t %s", tmuxctl.Quote(paneID)))
	if err != nil {
		return fmt.Errorf("capture-pane: %w", err)
	}
	if b := promptBlocker(screen); b != "" {
		return fmt.Errorf("%s — not suspended", b)
	}
	return nil
}

// suspendPane parks one pane's running Claude behind the placeholder:
// capture scrollback → type /exit → confirm the claude process is gone →
// type the placeholder with the capture as --saved-output.
func suspendPane(ctx context.Context, d SuspendDeps, paneID string, sid string, claude procs.Proc) error {
	claudePID := claude.PID
	capture, err := d.T.Run(ctx, fmt.Sprintf("capture-pane -epJ -S - -t %s", tmuxctl.Quote(paneID)))
	if err != nil {
		return fmt.Errorf("capture-pane: %w", err)
	}
	if err := os.MkdirAll(d.SavedDir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(d.SavedDir, strings.TrimPrefix(paneID, "%")+"-"+sid[:8]+".txt")
	if err := os.WriteFile(file, []byte(strings.Join(capture, "\n")+"\n"), 0o600); err != nil {
		return err
	}

	// /exit typed as text first, Enter separately after a beat — Claude's
	// slash-command palette needs the text settled before the confirm.
	if _, err := d.T.Run(ctx, fmt.Sprintf("send-keys -t %s %s", tmuxctl.Quote(paneID), tmuxctl.Quote("/exit"))); err != nil {
		return fmt.Errorf("send /exit: %w", err)
	}
	d.Sleep(500 * time.Millisecond)
	if _, err := d.T.Run(ctx, fmt.Sprintf("send-keys -t %s Enter", tmuxctl.Quote(paneID))); err != nil {
		return fmt.Errorf("send Enter: %w", err)
	}

	// Confirm Claude actually exited — bounded poll on the process table.
	deadline := time.Now().Add(d.ExitTimeout)
	for {
		tb, err := d.Scan()
		if err != nil {
			return err
		}
		if p, ok := tb.Get(claudePID); !ok || p.Comm != "claude" {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("claude (pid %d) still running after %s — not suspended", claudePID, d.ExitTimeout)
		}
		d.Sleep(250 * time.Millisecond)
	}
	// Give the shell prompt a beat to come back before typing into it.
	d.Sleep(300 * time.Millisecond)

	// Leading space: keep the placeholder invocation out of shell history,
	// like the restore replay does.
	// The session's own flags follow "--" (always written, so an empty list
	// is visible); --now only with --restart.
	argv := []string{d.Exe, "claude-resume", sid, "--saved-output", file}
	if d.Restart {
		argv = append(argv, "--now")
	}
	argv = append(argv, "--")
	if len(claude.Cmdline) > 0 {
		argv = append(argv, claudeargs.Replay(claude.Cmdline[1:])...)
	}
	cmd := " " + shellArgQuote(argv)
	if _, err := d.T.Run(ctx, fmt.Sprintf("send-keys -t %s %s Enter", tmuxctl.Quote(paneID), tmuxctl.Quote(cmd))); err != nil {
		return fmt.Errorf("type placeholder: %w", err)
	}
	return nil
}

// windowPanes lists (paneID, panePID) for one window target. The "=" before
// the index keeps tmux from taking it for the start of a window's name when
// the window has gone since it was looked up (a window named exactly that
// number would still be taken).
func windowPanes(ctx context.Context, t tmuxctl.Transport, sess string, winIdx int) ([][2]string, error) {
	lines, err := t.Run(ctx, fmt.Sprintf("list-panes -t %s -F \"#{pane_id}\t#{pane_pid}\"", tmuxctl.Quote(fmt.Sprintf("=%s:=%d", sess, winIdx))))
	if err != nil {
		return nil, err
	}
	var out [][2]string
	for _, l := range lines {
		if id, pid, ok := strings.Cut(l, "\t"); ok {
			out = append(out, [2]string{id, pid})
		}
	}
	return out, nil
}

// resolveWindow turns a window argument (index or name) into indexes within
// sess. A name may match several windows; all matches are returned.
func resolveWindow(ctx context.Context, t tmuxctl.Transport, sess, winArg string) ([]int, error) {
	index, notIndex := strconv.Atoi(winArg)
	lines, err := t.Run(ctx, fmt.Sprintf("list-windows -t %s -F \"#{window_index}\t#{window_name}\"", tmuxctl.Quote("="+sess)))
	if err != nil {
		return nil, err
	}
	var idxs []int
	for _, l := range lines {
		idxStr, name, ok := strings.Cut(l, "\t")
		n, err := strconv.Atoi(idxStr)
		if !ok || err != nil {
			continue
		}
		if notIndex == nil && n == index || notIndex != nil && name == winArg {
			idxs = append(idxs, n)
		}
	}
	if len(idxs) == 0 && notIndex == nil {
		return nil, fmt.Errorf("no window %d in session %q", index, sess)
	}
	if len(idxs) == 0 {
		return nil, fmt.Errorf("no window named %q in session %q", winArg, sess)
	}
	return idxs, nil
}

// suspendOne runs the per-pane path: idle filter, prompt guard, then the
// suspend (or its dry run). ok=false means nothing is to be reported: the
// pane runs no Claude and the caller did not name it. explicit is true for
// --pane, which reports a pane that has no Claude (or is already parked).
func suspendOne(ctx context.Context, d SuspendDeps, tb *procs.Table, sess string, winIdx int, paneID string, panePID int, explicit bool) (SuspendResult, bool) {
	target := fmt.Sprintf("%s:%d %s", sess, winIdx, paneID)
	res := SuspendResult{Pane: paneID, Target: target}
	proc, sid, ok := claudeInPane(tb, d.Reg, d.Allowlist, panePID)
	res.SessionID = sid
	if !ok {
		if !explicit {
			return res, false
		}
		res.Result, res.Reason = "skipped", "no Claude in the pane"
		if sid != "" {
			res.Reason = "already suspended"
		}
		return res, true
	}
	// Idle filter first: an active session is often mid-turn, and that
	// is a skip, not a prompt-guard failure.
	pass, note := idleGate(d, sid)
	if !pass {
		res.Result, res.Reason = "skipped", note
		return res, true
	}
	// The prompt guard only reads the screen, so a dry run reports the
	// panes a real run would refuse.
	if err := checkPrompt(ctx, d.T, paneID); err != nil {
		res.Result, res.Reason = "failed", err.Error()
		return res, true
	}
	if d.DryRun {
		res.Result, res.Reason = "would suspend", note
		return res, true
	}
	if err := suspendPane(ctx, d, paneID, sid, proc); err != nil {
		res.Result, res.Reason = "failed", err.Error()
		return res, true
	}
	res.Result = "suspended"
	return res, true
}

// suspendWindow suspends every Claude pane in one window. A window linked
// into several sessions, or twice into one, comes up more than once in a run:
// its panes are dealt with the first time only. The process table is from
// before the run, so a pane already suspended would look as if its Claude
// still ran, and the /exit and Enter would start it again.
func suspendWindow(ctx context.Context, d SuspendDeps, rep *reporter, tb *procs.Table, sess string, winIdx int) {
	panes, err := windowPanes(ctx, d.T, sess, winIdx)
	if err != nil {
		rep.add(SuspendResult{Target: fmt.Sprintf("%s:%d", sess, winIdx), Result: "failed", Reason: err.Error()})
		return
	}
	for _, p := range panes {
		panePID, err := strconv.Atoi(p[1])
		if err != nil || rep.seen[p[0]] {
			continue
		}
		if rep.seen == nil {
			rep.seen = map[string]bool{}
		}
		rep.seen[p[0]] = true
		if res, ok := suspendOne(ctx, d, tb, sess, winIdx, p[0], panePID, false); ok {
			rep.add(res)
		}
	}
}

// RunSuspendPane suspends the one pane paneID (e.g. "%5"), wherever it is.
// Unlike the window forms it reports a pane that has no Claude.
func RunSuspendPane(ctx context.Context, d SuspendDeps, paneID string) (done, failed int, err error) {
	done, failed, err = runSuspendPane(ctx, d, paneID)
	return failEarly(d, SuspendResult{Pane: paneID}, done, failed, err)
}

// failEarly is for a run that stops before it can report any pane: with
// --json stdout must still be one array, holding that one failure (the
// exit status is then 1 through failed, and nothing goes to stderr).
func failEarly(d SuspendDeps, res SuspendResult, done, failed int, err error) (int, int, error) {
	if err == nil || !d.JSON {
		return done, failed, err
	}
	res.Result, res.Reason = "failed", err.Error()
	rep := &reporter{d: d, rs: []SuspendResult{res}}
	return rep.finish()
}

func runSuspendPane(ctx context.Context, d SuspendDeps, paneID string) (done, failed int, err error) {
	tb, err := d.Scan()
	if err != nil {
		return 0, 0, err
	}
	lines, err := d.T.Run(ctx, fmt.Sprintf("display-message -p -t %s \"#{session_name}\t#{window_index}\t#{pane_pid}\"", tmuxctl.Quote(paneID)))
	if err != nil {
		return 0, 0, fmt.Errorf("pane %s: %v", paneID, err)
	}
	if len(lines) == 0 {
		return 0, 0, fmt.Errorf("pane %s: not found", paneID)
	}
	f := strings.Split(lines[0], "\t")
	if len(f) != 3 {
		return 0, 0, fmt.Errorf("pane %s: unexpected display-message output %q", paneID, lines[0])
	}
	winIdx, err1 := strconv.Atoi(f[1])
	panePID, err2 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("pane %s: unexpected display-message output %q", paneID, lines[0])
	}
	rep := &reporter{d: d}
	res, _ := suspendOne(ctx, d, tb, f[0], winIdx, paneID, panePID, true)
	rep.add(res)
	return rep.finish()
}

// RunSuspend executes claude-suspend: one window (by [session +] index or
// name) or, with all=true, every window of every session group.
func RunSuspend(ctx context.Context, d SuspendDeps, sessArg, winArg string, all bool) (done, failed int, err error) {
	done, failed, err = runSuspend(ctx, d, sessArg, winArg, all)
	target := sessArg + ":" + winArg
	if all {
		target = "--all"
	}
	return failEarly(d, SuspendResult{Target: target}, done, failed, err)
}

func runSuspend(ctx context.Context, d SuspendDeps, sessArg, winArg string, all bool) (done, failed int, err error) {
	tb, err := d.Scan()
	if err != nil {
		return 0, 0, err
	}
	rep := &reporter{d: d}
	if all {
		live, err := restore.QueryLive(ctx, d.T)
		if err != nil {
			return 0, 0, err
		}
		for sess, wins := range live.Sessions {
			for _, w := range wins {
				suspendWindow(ctx, d, rep, tb, sess, w.Index)
			}
		}
		return rep.finish()
	}
	idxs, err := resolveWindow(ctx, d.T, sessArg, winArg)
	if err != nil {
		return 0, 0, err
	}
	for _, idx := range idxs {
		suspendWindow(ctx, d, rep, tb, sessArg, idx)
	}
	return rep.finish()
}

// currentSession names the tmux session hosting this process's pane
// ($TMUX_PANE), for the session-less argument form, once onOwnServer has
// accepted the server t talks to.
func currentSession(ctx context.Context, t tmuxctl.Transport, socket string) (string, error) {
	pane := os.Getenv("TMUX_PANE")
	lines, err := t.Run(ctx, fmt.Sprintf("display-message -p -t %s \"#{session_name}\"", tmuxctl.Quote(pane)))
	if err != nil {
		return "", fmt.Errorf("resolve current session: %w", err)
	}
	// tmux answers for a pane that has gone with an empty line, and an empty
	// session name would mean the one our client is attached to.
	if len(lines) == 0 || lines[0] == "" {
		return "", fmt.Errorf("resolve current session: no pane %s on tmux server %s", pane, socket)
	}
	return lines[0], nil
}

// onOwnServer is an error unless this process's pane is on the tmux server
// with that socket name: pane IDs are unique within one server only, so on
// any other server $TMUX_PANE is an unrelated pane, and its session not one
// to exit Claude in.
func onOwnServer(socket string) error {
	const name = "name the session: claude-suspend <session> <window>"
	for _, v := range []string{"TMUX_PANE", "TMUX"} {
		if os.Getenv(v) == "" {
			return fmt.Errorf("not inside tmux ($%s unset) — %s", v, name)
		}
	}
	if own, _, _ := strings.Cut(os.Getenv("TMUX"), ","); !sameFile(own, tmuxctl.SocketPath(socket)) {
		return fmt.Errorf("this pane is in another tmux server than %s — %s", socket, name)
	}
	return nil
}

// checkTarget refuses [session] window arguments that name nothing: tmux takes
// an empty session for the one our client is attached to, and a negative
// index as counted from the current window.
func checkTarget(pos []string) error {
	for _, arg := range pos {
		if arg == "" {
			return errors.New("empty session or window name")
		}
	}
	if len(pos) > 0 {
		if n, err := strconv.Atoi(pos[len(pos)-1]); err == nil && n < 0 {
			return fmt.Errorf("no window %d", n)
		}
	}
	return nil
}

// sameFile reports whether two paths are the same, or name one file that
// exists, links followed.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

func init() {
	register(command{"claude-suspend", "park running Claude session(s) behind the claude-resume placeholder (/exit, confirm, re-type)", func(args []string, stdout, stderr io.Writer) int {
		fs := flag.NewFlagSet("claude-suspend", flag.ContinueOnError)
		all := fs.Bool("all", false, "suspend every Claude session in every window of every session group")
		exitTimeout := fs.Duration("exit-timeout", 30*time.Second, "how long to wait for Claude to exit after /exit")
		idleFor := fs.Duration("idle-for", 0, "only suspend sessions whose last user/assistant turn is at least this old (e.g. 48h)")
		dryRun := fs.Bool("dry-run", false, "list the Claude panes that would be suspended; touch nothing")
		pane := fs.String("pane", "", "suspend only this tmux pane (e.g. %5), wherever it is")
		asJSON := fs.Bool("json", false, "print one JSON array of results (pane, target, session_id, result, reason) instead of text")
		restart := fs.Bool("restart", false, "type claude-resume --now, so the session starts again at once")
		socket := fs.String("socket", "", "override config socket")
		dataDir := fs.String("data-dir", "", "override config data dir")
		cfgPath := fs.String("config", config.Path(), "config file")
		fs.SetOutput(stderr)
		if err := fs.Parse(args); err != nil {
			return 2
		}
		// An empty value is a failed $(…) in a script, not a flag left out:
		// the target would be another one than was meant.
		empty := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Value.String() == "" {
				empty = f.Name
			}
		})
		if empty != "" {
			fmt.Fprintf(stderr, "claude-suspend: --%s is empty\n", empty)
			return 2
		}
		pos := fs.Args()
		const usage = "usage: claude-suspend [--idle-for D] [--dry-run] [--json] [--restart] ([<session>] <window> | --all | --pane %N)"
		if *pane != "" {
			if !strings.HasPrefix(*pane, "%") || *all || len(pos) > 0 {
				fmt.Fprintln(stderr, usage)
				return 2
			}
		} else if *all != (len(pos) == 0) || len(pos) > 2 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if err := checkTarget(pos); err != nil {
			fmt.Fprintf(stderr, "claude-suspend: %v\n%s\n", err, usage)
			return 2
		}

		cfg, store, msg, code := commonSetup(*cfgPath, *socket, *dataDir)
		if code != 0 {
			fmt.Fprintln(stderr, msg)
			return code
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		// Where the target is named, any session will do to connect through.
		// A window alone means the session this pane is in, and attaching to
		// another one can change tmux's answer to that (a window linked into
		// both): there only the configured name will do, which tmux also
		// matches as the start of a longer one. A window linked into the
		// session attached to can still be answered wrongly.
		open := openAnyTransport
		if len(pos) == 1 {
			if err := onOwnServer(cfg.Socket); err != nil {
				fmt.Fprintln(stderr, "claude-suspend:", err)
				return 2
			}
			open = openTransport
		}
		tr, err := open(ctx, cfg)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer tr.Close()

		sessArg, winArg := "", ""
		switch len(pos) {
		case 1:
			winArg = pos[0]
			if sessArg, err = currentSession(ctx, tr, cfg.Socket); err != nil {
				fmt.Fprintln(stderr, "claude-suspend:", err)
				return 2
			}
		case 2:
			sessArg, winArg = pos[0], pos[1]
		}

		exe, err := resolveBinary()
		if err != nil {
			fmt.Fprintln(stderr, "claude-suspend:", err)
			return 1
		}
		home, _ := os.UserHomeDir()
		d := SuspendDeps{
			T: tr, Reg: procs.ClaudeRegistry{Home: home},
			Scan:      func() (*procs.Table, error) { return procs.Scan("/proc") },
			Allowlist: cfg.Allowlist, Exe: exe,
			SavedDir: filepath.Join(store.Dir, "suspend"),
			Out:      stdout, Sleep: time.Sleep, ExitTimeout: *exitTimeout,
			IdleFor: *idleFor, ConfigDirs: procs.ConfigDirs(home),
			Now: time.Now, DryRun: *dryRun, JSON: *asJSON, Restart: *restart,
		}
		var done, failed int
		if *pane != "" {
			done, failed, err = RunSuspendPane(ctx, d, *pane)
		} else {
			done, failed, err = RunSuspend(ctx, d, sessArg, winArg, *all)
		}
		if err != nil {
			fmt.Fprintln(stderr, "claude-suspend:", err)
			return 1
		}
		if !*asJSON {
			verb := "suspended"
			if *dryRun {
				verb = "would suspend"
			}
			fmt.Fprintf(stdout, "%s %d, failed %d\n", verb, done, failed)
		}
		if failed > 0 {
			return 1
		}
		return 0
	}})
}
