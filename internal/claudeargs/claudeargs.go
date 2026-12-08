// Package claudeargs works out which of a Claude Code command line's
// arguments to start the session with again when it is resumed.
//
// A resumed session must keep the flags it was started with (--model,
// --add-dir, --dangerously-skip-permissions, ...) but never its old prompt
// or the flags that select a session (--resume, --continue, ...), because
// the caller adds its own --resume. The tables below mirror Claude Code's
// own option parser, including its variadic flags, which consume every
// following argument that does not start with "-": so a prompt typed after
// a variadic flag was never a prompt to Claude either, and is kept with it.
package claudeargs

import "strings"

// The tables were checked against `claude --help` of Claude Code 2.1.339.
// An option the tables do not know is kept alone, so a newer Claude's
// switches survive; one of its value-taking options missing here would have
// its value dropped or misread, so recheck the help when updating them.

// dropWithValue are flags removed together with the value after them.
//
// --environment <id> is here because it creates a new cloud session.
var dropWithValue = set("--session-id", "--environment")

// dropVariadic are flags removed together with every following argument that
// does not start with "-". --file downloads files at startup, which a resumed
// session must not do again.
var dropVariadic = set("--file")

// dropOptional are session-selecting flags with an optional value ("[value]"
// in the help): the next argument is theirs only when it does not start
// with "-". Removed together with that value.
//
// --worktree/-w is here for another reason: the resumed session starts in the
// session's own directory, and replaying it would make or enter a worktree a
// second time.
var dropOptional = set("--resume", "-r", "--from-pr", "--teleport", "--cloud",
	"--worktree", "-w")

// dropAlone are flags removed on their own: they pick a session, change the
// mode to non-interactive, or print something and exit. --tmux, --bg and
// --desktop are here because they change where or how the session runs: the
// placeholder resumes it in the pane it was suspended from, so none of them
// may be replayed.
var dropAlone = set("--continue", "-c", "--fork-session", "--print", "-p",
	"--version", "-v", "--help", "-h", "--tmux", "--bg", "--background",
	"--desktop")

// keepWithValue are flags kept with the one value after them ("<value>").
var keepWithValue = set("--agent", "--agents", "--append-system-prompt",
	"--append-system-prompt-file",
	"--autocompact", "--debug-file", "--effort",
	"--fallback-model", "--input-format", "--json-schema", "--max-budget-usd",
	"--max-turns", "--model", "--name", "-n", "--output-format",
	"--permission-mode", "--permission-prompt-tool", "--permission-prompts",
	"--plugin-dir",
	"--plugin-url", "--remote-control-session-name-prefix",
	"--setting-sources", "--settings", "--system-prompt",
	"--system-prompt-file", "--system-prompt-snapshot")

// keepOptional are flags kept with an optional value ("[value]"): the next
// argument is theirs only when it does not start with "-".
var keepOptional = set("--debug", "-d", "--prompt-suggestions",
	"--remote-control")

// keepVariadic are flags kept with every following argument that does not
// start with "-" ("<values...>").
var keepVariadic = set("--add-dir", "--mcp-config", "--allowed-tools",
	"--allowedTools", "--disallowed-tools", "--disallowedTools", "--betas",
	"--tools")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Replay returns, from a Claude command line's arguments (without argv[0]),
// the ones to pass again after --resume <id>. The result is never nil, so
// callers can append to it, and args is not modified.
func Replay(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return out // everything after it is the prompt
		case !strings.HasPrefix(a, "-"):
			// A positional argument: the prompt.
		case dropWithValue[a]:
			i++ // its value; past the end when there is none
		case dropOptional[a]:
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case dropVariadic[a]:
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case dropAlone[a]:
		case dropsShortWithValue(a):
		case keepWithValue[a]:
			out = append(out, a)
			if i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		case keepOptional[a]:
			out = append(out, a)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				out = append(out, args[i])
			}
		case keepVariadic[a]:
			out = append(out, a)
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				out = append(out, args[i])
			}
		case strings.HasPrefix(a, "--") && dropsWithEquals(a):
		default:
			out = append(out, a) // a switch, an --x=v, or an unknown flag
		}
	}
	return out
}

// dropsWithEquals reports whether a is a "--flag=value" of a flag Replay
// drops. The = form is one token, so no value follows it.
func dropsWithEquals(a string) bool {
	name, _, ok := strings.Cut(a, "=")
	return ok && (dropWithValue[name] || dropOptional[name] || dropAlone[name] || dropVariadic[name])
}

// dropsShortWithValue reports whether a is a short option Replay drops
// written with its value attached or combined with others (-r<id>, -wfoo,
// -pc): one token, so no value follows it.
func dropsShortWithValue(a string) bool {
	return len(a) > 2 && a[0] == '-' && a[1] != '-' && strings.IndexByte("rwcp", a[1]) >= 0
}
