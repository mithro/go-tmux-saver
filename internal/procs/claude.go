package procs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// ClaudeRegistry reads Claude Code's per-pid session files
// (<config dir>/sessions/<pid>.json). A process started with CLAUDE_CONFIG_DIR
// keeps them in that directory (Proc.ConfigDir); any other uses Home/.claude.
type ClaudeRegistry struct{ Home string }

// ConfigDirs lists home/.claude and every home/.claude-* directory, sorted:
// the places a Claude profile's sessions can live.
func ConfigDirs(home string) []string {
	var out []string
	for _, pat := range []string{".claude", ".claude-*"} {
		ms, _ := filepath.Glob(filepath.Join(home, pat))
		for _, m := range ms {
			if fi, err := os.Stat(m); err == nil && fi.IsDir() {
				out = append(out, m)
			}
		}
	}
	sort.Strings(out)
	return out
}

type registryEntry struct {
	SessionID string          `json:"sessionId"`
	ProcStart json.RawMessage `json:"procStart"`
}

// SessionFor returns the session id recorded for p, validated against the
// process start time so a reused pid cannot match a stale entry.
func (r ClaudeRegistry) SessionFor(p Proc) (string, bool) {
	dir := p.ConfigDir
	if dir == "" {
		dir = filepath.Join(r.Home, ".claude")
	}
	data, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(p.PID)+".json"))
	if err != nil {
		return "", false
	}
	var e registryEntry
	if json.Unmarshal(data, &e) != nil || e.SessionID == "" {
		return "", false
	}
	if len(e.ProcStart) > 0 {
		var asStr string
		var asNum json.Number
		switch {
		case json.Unmarshal(e.ProcStart, &asStr) == nil:
			if asStr != p.StartTime {
				return "", false
			}
		case json.Unmarshal(e.ProcStart, &asNum) == nil:
			if asNum.String() != p.StartTime {
				return "", false
			}
		default:
			// procStart is present but wrong type (e.g. bool, array, object)
			return "", false
		}
	}
	return e.SessionID, true
}
