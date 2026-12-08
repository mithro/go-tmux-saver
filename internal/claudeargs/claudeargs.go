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

// dropWithValue are flags removed together with the value after them.
var dropWithValue = set("--resume", "-r", "--session-id", "--from-pr")

// dropAlone are flags removed on their own: they pick a session, change the
// mode to non-interactive, or print something and exit.
var dropAlone = set("--continue", "-c", "--fork-session", "--print", "-p",
	"--version", "-v", "--help", "-h")

// keepWithValue are flags kept with the one value after them.
var keepWithValue = set("--model", "--fallback-model", "--permission-mode",
	"--settings", "--setting-sources", "--append-system-prompt",
	"--system-prompt", "--agent", "--agents", "--output-format",
	"--input-format", "--name", "-n", "--debug-file", "--max-turns")

// keepVariadic are flags kept with every following argument that does not
// start with "-".
var keepVariadic = set("--add-dir", "--mcp-config", "--allowed-tools",
	"--allowedTools", "--disallowed-tools", "--disallowedTools",
	"--plugin-dir", "--betas")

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
		case dropAlone[a]:
		case keepWithValue[a]:
			out = append(out, a)
			if i+1 < len(args) {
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
	return ok && (dropWithValue[name] || dropAlone[name])
}
