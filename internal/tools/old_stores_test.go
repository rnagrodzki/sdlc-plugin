//go:build integration

package tools

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// TestOldStores_StayUnread puts the two old stores, a deferred.json and a
// learnings log.md, next to new items. Both hold valid, readable text. Every
// deferred action of ship_state and every action of learnings_log runs. No
// output holds the text of an old file, the new items hold none of it, and
// both old files stay byte for byte as they were.
func TestOldStores_StayUnread(t *testing.T) {
	const (
		oldDeferred = `[{"id":"old-row","created":"2025-01-01T00:00:00Z","source":"manual",` +
			`"priority":"high","description":"OLD-DEFERRED-TEXT","status":"open"}]`
		oldLog = "# SDLC Execution Learnings\n\n## 2026-09-10 — execute: OLD-LOG-TEXT\nRule: OLD-LOG-RULE\n"
	)
	const branch = "feat/old-stores"
	dir := shipStateIntegrationRepo(t, branch)
	historyPath := historyDir(dir)
	deferredPath := filepath.Join(historyPath, "deferred.json")
	logPath := filepath.Join(dir, ".sdlc-v2", "learnings", "log.md")
	writeFile(t, deferredPath, oldDeferred)
	writeFile(t, logPath, oldLog)

	var outputs strings.Builder
	record := func(text string) { outputs.WriteString(text + "\n") }
	learn := func(in LearningsLogIn) LearningsLogOut {
		t.Helper()
		out := learnCall(t, dir, in)
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal %s output: %v", in.Action, err)
		}
		record(string(raw))
		return out
	}

	record(shipStateCall(t, "init", nil))
	record(shipStateCall(t, "defer", map[string]any{"severity": "medium", "file": "internal/a.go", "title": "unchecked error"}))
	deferID := storedDeferred(t, dir)[0].ID
	record(shipStateCall(t, "deferred_add", map[string]any{"id": "harden-pending-plan", "description": "plan A is pending"}))
	record(shipStateCall(t, "deferred_list", nil))
	record(shipStateCall(t, "deferred_propose_followups", nil))
	record(shipStateCall(t, "healing_record", map[string]any{
		"kind": "fixed", "origin": "local-review", "file": "internal/a.go", "title": "unchecked error",
		"severity": "medium", "deferredId": deferID,
	}))
	record(shipStateCall(t, "deferred_resolve", map[string]any{"id": "harden-pending-plan"}))
	record(shipStateCall(t, "deferred_list", nil))

	if out := learn(LearningsLogIn{Action: "read"}); out.Total != 0 {
		t.Errorf("read total = %d, want 0: the old log is not an item", out.Total)
	}
	if out := learn(LearningsLogIn{Action: "stats"}); out.Stats.TotalEntries != 0 {
		t.Errorf("stats totalEntries = %d, want 0", out.Stats.TotalEntries)
	}
	id := learn(LearningsLogIn{Action: "append", Entry: "## new entry\nNEW-LOG-TEXT"}).ID
	learn(LearningsLogIn{Action: "read"})
	learn(LearningsLogIn{Action: "remove", IDs: []string{id}})

	for _, marker := range []string{"OLD-DEFERRED-TEXT", "old-row", "OLD-LOG-TEXT", "OLD-LOG-RULE"} {
		if strings.Contains(outputs.String(), marker) {
			t.Errorf("a tool output holds %q from an old file:\n%s", marker, outputs.String())
		}
	}
	for name, content := range itemFileContents(t, dir) {
		for _, marker := range []string{"OLD-DEFERRED-TEXT", "OLD-LOG-TEXT", "OLD-LOG-RULE"} {
			if strings.Contains(content, marker) {
				t.Errorf("item file %s holds %q from an old file", name, marker)
			}
		}
	}

	if got := string(shipErrReadFile(t, deferredPath)); got != oldDeferred {
		t.Errorf("the old deferred file = %q, want it unchanged", got)
	}
	if got := string(shipErrReadFile(t, logPath)); got != oldLog {
		t.Errorf("the old log = %q, want it unchanged", got)
	}
}
