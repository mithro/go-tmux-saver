package claudeargs

import (
	"reflect"
	"testing"
)

const uuid = "0b6f2c1e-8a4d-4e0b-9c53-7d1f6a2b3e45"

func TestReplay(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"prompt dropped, switch kept",
			[]string{"--model", "opus", "--dangerously-skip-permissions", "fix it"},
			[]string{"--model", "opus", "--dangerously-skip-permissions"}},
		{"resume and continue dropped, variadic kept",
			[]string{"-r", uuid, "--add-dir", "/a", "/b", "-c"},
			[]string{"--add-dir", "/a", "/b"}},
		{"= forms",
			[]string{"--resume=x", "--settings=/s.json", "-p", "q"},
			[]string{"--settings=/s.json"}},
		{"after -- dropped",
			[]string{"--verbose", "--", "--model", "x"},
			[]string{"--verbose"}},
		{"quotes survive",
			[]string{"--append-system-prompt", `it's "q"`, "--name", "n"},
			[]string{"--append-system-prompt", `it's "q"`, "--name", "n"}},
		{"empty", []string{}, []string{}},
		{"nil", nil, []string{}},
		{"session-id and from-pr dropped with values",
			[]string{"--session-id", uuid, "--from-pr", "12", "--fork-session", "--ide"},
			[]string{"--ide"}},
		{"short name kept with value, short resume dropped",
			[]string{"-n", "work", "-r", uuid},
			[]string{"-n", "work"}},
		{"dropped value flag last",
			[]string{"--model", "opus", "--resume"},
			[]string{"--model", "opus"}},
		{"kept value flag last",
			[]string{"--verbose", "--model"},
			[]string{"--verbose", "--model"}},
		{"variadic stops at next flag; trailing prompt dropped",
			[]string{"--allowedTools", "Bash", "Read", "--verbose", "hello"},
			[]string{"--allowedTools", "Bash", "Read", "--verbose"}},
		{"prompt after variadic was never a prompt",
			[]string{"--mcp-config", "a.json", "do it"},
			[]string{"--mcp-config", "a.json", "do it"}},
		{"version help print dropped",
			[]string{"--print", "-v", "--version", "-h", "--help", "--continue", "--debug-file", "/d"},
			[]string{"--debug-file", "/d"}},
		{"optional resume value is not a flag",
			[]string{"--resume", "--model", "opus"},
			[]string{"--model", "opus"}},
		{"optional resume value dropped",
			[]string{"--model", "opus", "--from-pr", "12", "--teleport", "--ide"},
			[]string{"--model", "opus", "--ide"}},
		{"optional debug keeps both",
			[]string{"--debug", "--verbose"},
			[]string{"--debug", "--verbose"}},
		{"optional debug filter kept",
			[]string{"-d", "hooks,mcp"},
			[]string{"-d", "hooks,mcp"}},
		{"effort and tools added in 2.1.339",
			[]string{"--effort", "high", "--tools", "Bash", "Edit", "--plugin-dir", "/p", "do it"},
			[]string{"--effort", "high", "--tools", "Bash", "Edit", "--plugin-dir", "/p"}},
		{"tmux dropped", []string{"--tmux", "--ide"}, []string{"--ide"}},
		{"tmux=classic dropped", []string{"--tmux=classic", "--ide"}, []string{"--ide"}},
		{"bg dropped", []string{"--bg", "--ide"}, []string{"--ide"}},
		{"background dropped", []string{"--background", "--ide"}, []string{"--ide"}},
		{"desktop dropped", []string{"--desktop", "--ide"}, []string{"--ide"}},
		{"worktree with value dropped", []string{"-w", "wt", "--ide"}, []string{"--ide"}},
		{"worktree without value dropped", []string{"--worktree", "--ide"}, []string{"--ide"}},
		{"worktree=x dropped", []string{"--worktree=wt", "--ide"}, []string{"--ide"}},
		{"remote-control kept with name", []string{"--remote-control", "n", "--ide"}, []string{"--remote-control", "n", "--ide"}},
		{"environment dropped with value",
			[]string{"--environment", "env_1", "--model", "opus"},
			[]string{"--model", "opus"}},
		{"system prompt file options kept with value",
			[]string{"--append-system-prompt-file", "p.md", "--model", "opus"},
			[]string{"--append-system-prompt-file", "p.md", "--model", "opus"}},
		{"system-prompt-file and permission-prompt-tool kept with value",
			[]string{"--system-prompt-file", "s.md", "--permission-prompt-tool", "mcp__x__y", "--ide"},
			[]string{"--system-prompt-file", "s.md", "--permission-prompt-tool", "mcp__x__y", "--ide"}},
		{"short options with attached value or combined dropped whole",
			[]string{"-r" + uuid, "-wfoo", "-pc", "-cx", "--ide"},
			[]string{"--ide"}},
		{"file dropped with its values",
			[]string{"--file", "a:b", "c:d", "--model", "opus"},
			[]string{"--model", "opus"}},
		{"file=x dropped", []string{"--file=a:b", "--ide"}, []string{"--ide"}},
		{"unknown flags kept, = kept whole",
			[]string{"--future", "--x=v", "-z"},
			[]string{"--future", "--x=v", "-z"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orig := append([]string{}, tt.in...)
			got := Replay(tt.in)
			if got == nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Replay(%q) = %#v, want %#v", tt.in, got, tt.want)
			}
			if len(tt.in) != len(orig) || (len(orig) > 0 && !reflect.DeepEqual(tt.in, orig)) {
				t.Errorf("input modified: %q", tt.in)
			}
		})
	}
}
