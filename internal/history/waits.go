package history

import (
	"path/filepath"

	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// WaitsFile is the JSON-lines log of waits for the user and session
// boundaries. It sits next to usage.jsonl in the history folder of the main
// worktree.
const WaitsFile = "waits.jsonl"

// Kinds of a wait record.
const (
	WaitKindQuestion     = "question"
	WaitKindPermission   = "permission"
	WaitKindSessionStart = "session-start"
	WaitKindSessionEnd   = "session-end"
)

// WaitRecord is one line of waits.jsonl: a wait for the user, or a session
// boundary. It holds no prompt text, file name or branch name.
type WaitRecord struct {
	Timestamp string `json:"ts"`
	Kind      string `json:"kind"`          // "question" | "permission" | "session-start" | "session-end"
	Session   string `json:"session"`       // session id
	Start     string `json:"start"`         // UTC RFC 3339
	End       string `json:"end,omitempty"` // question and permission only
}

// WaitsPath returns the waits.jsonl file of the main worktree.
func WaitsPath(mainRoot string) string {
	return filepath.Join(paths.HistoryDir(mainRoot), WaitsFile)
}

// AppendWait appends r as one JSON line to waits.jsonl and makes the history
// folder when it is absent. On error nothing is written.
func AppendWait(mainRoot string, r WaitRecord) error {
	return appendLogLine(WaitsPath(mainRoot), r)
}

// ReadWaits reads waits.jsonl with the rules of ReadUsage.
func ReadWaits(mainRoot string) ([]WaitRecord, []string, error) {
	return readLog[WaitRecord](WaitsPath(mainRoot))
}
