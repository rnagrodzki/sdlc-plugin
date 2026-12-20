package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/pipeline"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
)

// fixedNow returns a now func() time.Time pinned to a stable instant, so
// timestamp-bearing assertions don't race real wall-clock time.
func fixedNow(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

// shipStateInitFixture creates a git+ship-state fixture with a scaffolded
// pipeline (via the init action) and returns the resulting state file path.
func shipStateInitFixture(t *testing.T, dir, branch string) string {
	t.Helper()
	out, err := shipState(dir, dir, ShipStateIn{
		Action:    "init",
		Detail:    map[string]any{"branch": branch},
		SessionID: "sess-init",
	}, fixedNow(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("init output = %#v, want map[string]any", out)
	}
	path, _ := m["filePath"].(string)
	if path == "" {
		t.Fatalf("init output missing filePath: %#v", m)
	}
	return path
}

func readStateData(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state file %s: %v", path, err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unmarshal state file %s: %v", path, err)
	}
	return data
}

func setStepStatus(t *testing.T, path, stepName, status string, extra map[string]any) {
	t.Helper()
	data := readStateData(t, path)
	steps, _ := data["steps"].([]any)
	for _, s := range steps {
		sm, ok := s.(map[string]any)
		if !ok || sm["name"] != stepName {
			continue
		}
		sm["status"] = status
		for k, v := range extra {
			sm[k] = v
		}
	}
	data["steps"] = steps
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// setSideEffectEntry seeds data["sideEffects"][step] in the state file with a
// journal entry, mirroring setStepStatus's read-mutate-write pattern.
func setSideEffectEntry(t *testing.T, path, step, kind, ref string) {
	t.Helper()
	data := readStateData(t, path)
	journal, _ := data["sideEffects"].(map[string]any)
	if journal == nil {
		journal = map[string]any{}
	}
	journal[step] = map[string]any{
		"kind":       kind,
		"ref":        ref,
		"verifiedAt": "2026-01-01T00:00:00Z",
	}
	data["sideEffects"] = journal
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// ---------------------------------------------------------------------------
// init
// ---------------------------------------------------------------------------

func TestShipState_Init(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/state-init")

	path := shipStateInitFixture(t, dir, "feat/state-init")

	wantDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	if filepath.Dir(path) != wantDir {
		t.Errorf("state file dir = %q, want %q", filepath.Dir(path), wantDir)
	}

	data := readStateData(t, path)
	for _, k := range []string{"version", "startedAt", "branch", "worktree", "flags", "steps", "decisions", "deferredFindings", "sessionId"} {
		if _, ok := data[k]; !ok {
			t.Errorf("state file missing key %q", k)
		}
	}
	if data["branch"] != "feat/state-init" {
		t.Errorf("branch = %v, want feat/state-init", data["branch"])
	}
	if data["sessionId"] != "sess-init" {
		t.Errorf("sessionId = %v, want sess-init", data["sessionId"])
	}
	steps, ok := data["steps"].([]any)
	if !ok || len(steps) != 6 {
		t.Fatalf("steps = %v, want a 6-entry scaffold", data["steps"])
	}
}

// TestShipState_Init_PrunesOrphans verifies that prunedOrphans lists exactly
// the files that state.Write deletes: a live sibling, and not a completed one
// or a live one of another session.
func TestShipState_Init_PrunesOrphans(t *testing.T) {
	tests := []struct {
		name       string
		sibling    string
		callerSess string
		wantPruned bool
	}{
		{"live sibling without sessionId", `{"sessionId": null}`, "", true},
		{"completed sibling", `{"pipelineStatus": "completed"}`, "", false},
		{"completed dry-run sibling", `{"pipelineStatus": "completed", "flags": {"dryRun": true}}`, "", true},
		{"live sibling of another session", `{"sessionId": "s1"}`, "s2", false},
		{"live sibling with sessionId, caller without", `{"sessionId": "s1"}`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/prune-me")

			slug := state.SlugifyBranch("feat/prune-me")
			orphan := filepath.Join(dir, paths.DataDir, paths.RunsSubdir, fmt.Sprintf("ship-%s-20200101T000000Z.json", slug))
			writeFile(t, orphan, tt.sibling)

			out, err := shipState(dir, dir, ShipStateIn{
				Action:    "init",
				SessionID: tt.callerSess,
				Detail:    map[string]any{"branch": "feat/prune-me"},
			}, fixedNow(time.Now()))
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			m := out.(map[string]any)
			pruned, ok := m["prunedOrphans"].([]string)
			if !ok || pruned == nil {
				t.Fatalf("prunedOrphans = %#v, want a non-nil []string", m["prunedOrphans"])
			}
			_, statErr := os.Stat(orphan)
			if tt.wantPruned {
				if len(pruned) != 1 || pruned[0] != orphan {
					t.Errorf("prunedOrphans = %v, want [%s]", pruned, orphan)
				}
				if !os.IsNotExist(statErr) {
					t.Errorf("sibling %s still exists after prune, stat err = %v, want os.IsNotExist", orphan, statErr)
				}
				return
			}
			if len(pruned) != 0 {
				t.Errorf("prunedOrphans = %v, want empty", pruned)
			}
			assertJSONEmptyList(t, m, "prunedOrphans")
			if statErr != nil {
				t.Errorf("sibling %s should still exist, got stat error: %v", orphan, statErr)
			}
		})
	}
}

// TestShipState_Init_PruneScanError verifies that a regular file at runs/
// makes the prune scan fail with an InfraError that carries a Suggestion.
func TestShipState_Init_PruneScanError(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/scan-error")
	writeFile(t, filepath.Join(dir, paths.DataDir, paths.RunsSubdir), "not a directory")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "init",
		Detail: map[string]any{"branch": "feat/scan-error"},
	}, fixedNow(time.Now()))
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("err = %v, want *mcpserver.InfraError", err)
	}
	if !strings.Contains(infra.Msg, "scan existing ship state files") || !strings.Contains(infra.Msg, "state: readdir for prune") {
		t.Errorf("InfraError.Msg = %q, want the scan failure with the readdir error", infra.Msg)
	}
	if !strings.Contains(infra.Suggestion, "retry ship_state init") {
		t.Errorf("InfraError.Suggestion = %q, want a retry hint", infra.Suggestion)
	}
	assertInfraReaddirCause(t, infra)
}

// ---------------------------------------------------------------------------
// start / complete
// ---------------------------------------------------------------------------

func TestShipState_StartComplete(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/start-complete")
	path := shipStateInitFixture(t, dir, "feat/start-complete")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "start",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/start-complete"},
	}, fixedNow(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))); err != nil {
		t.Fatalf("start: %v", err)
	}

	data := readStateData(t, path)
	step := findStepMap(t, data, "execute")
	if step["status"] != "in_progress" {
		t.Errorf("status = %v, want in_progress", step["status"])
	}
	if step["startedAt"] == nil {
		t.Error("startedAt not stamped")
	}

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "complete",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/start-complete", "result": "all waves done"},
	}, fixedNow(time.Date(2026, 1, 2, 1, 0, 0, 0, time.UTC))); err != nil {
		t.Fatalf("complete: %v", err)
	}

	data = readStateData(t, path)
	step = findStepMap(t, data, "execute")
	if step["status"] != "completed" {
		t.Errorf("status = %v, want completed", step["status"])
	}
	if step["result"] != "all waves done" {
		t.Errorf("result = %v, want %q", step["result"], "all waves done")
	}
	if step["completedAt"] == nil {
		t.Error("completedAt not stamped")
	}
}

func findStepMap(t *testing.T, data map[string]any, name string) map[string]any {
	t.Helper()
	steps, _ := data["steps"].([]any)
	for _, s := range steps {
		sm, ok := s.(map[string]any)
		if ok && sm["name"] == name {
			return sm
		}
	}
	t.Fatalf("step %q not found in %v", name, steps)
	return nil
}

// ---------------------------------------------------------------------------
// begin-step proceed-gate (R-b1)
// ---------------------------------------------------------------------------

func TestShipState_BeginStep_BlockedByPendingNonConditionalStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/gate-block")
	shipStateInitFixture(t, dir, "feat/gate-block")

	// "execute" (steps[0]) is still pending with no condition — must block
	// "commit" (steps[1]).
	_, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"branch": "feat/gate-block"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("begin-step commit: want error (execute is still pending), got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want a DomainError", err, err)
	}
}

func TestShipState_BeginStep_SkippedStepDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/gate-skip")
	path := shipStateInitFixture(t, dir, "feat/gate-skip")

	setStepStatus(t, path, "execute", "skipped", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"branch": "feat/gate-skip"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("begin-step commit: %v (skipped predecessor must not block)", err)
	}
	narrOut, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if len(narrOut.Todos) == 0 {
		t.Error("Todos is empty, want a rendered todo list")
	}
	if narrOut.Summary == "" {
		t.Error("Summary is empty, want a narration summary")
	}
}

func TestShipState_BeginStep_ConditionalPendingDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/gate-conditional")
	path := shipStateInitFixture(t, dir, "feat/gate-conditional")

	// Mark execute/commit/review completed so we reach the conditional
	// steps: received-review (pending, has a condition key) must not block
	// commit-fixes from beginning.
	for _, name := range []string{"execute", "commit", "review"} {
		setStepStatus(t, path, name, "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	data := readStateData(t, path)
	rr := findStepMap(t, data, "received-review")
	if _, hasCondition := rr["condition"]; !hasCondition {
		t.Fatal("received-review fixture is missing its condition key — InitialShipSteps() scaffold changed?")
	}

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit-fixes",
		Detail: map[string]any{"branch": "feat/gate-conditional"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("begin-step commit-fixes: %v (conditional pending received-review must not block)", err)
	}
}

// shipPrepareSeededFixture runs ship_prepare with the built-in default steps
// (execute, commit, review, archive-openspec, learnings-commit, pr), which
// seeds the pending received-review entry after review, and returns the state
// file path.
func shipPrepareSeededFixture(t *testing.T, dir, branch string) string {
	t.Helper()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, SessionID: "sess-seed"})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("shipPrepare Errors = %v, want empty", out.Errors)
	}
	return out.StateFile
}

// TestShipState_ReceivedReviewSeed_Lifecycle proves the seeded received-review
// entry takes begin-step and complete-step with timing stamps, and that a
// second begin-step on an in_progress or a failed entry resets startedAt
// with no error.
func TestShipState_ReceivedReviewSeed_Lifecycle(t *testing.T) {
	dir := t.TempDir()
	const branch = "feat/rr-seed-lifecycle"
	path := shipPrepareSeededFixture(t, dir, branch)
	for _, name := range []string{"execute", "commit", "review"} {
		setStepStatus(t, path, name, "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	at := func(h int) func() time.Time {
		return fixedNow(time.Date(2026, 1, 2, h, 0, 0, 0, time.UTC))
	}
	call := func(action string, h int, detail map[string]any) {
		t.Helper()
		detail["branch"] = branch
		if _, err := shipState(dir, dir, ShipStateIn{Action: action, Step: "received-review", Detail: detail}, at(h)); err != nil {
			t.Fatalf("%s received-review: %v", action, err)
		}
	}
	startedAt := func() string {
		t.Helper()
		s, _ := findStepMap(t, readStateData(t, path), "received-review")["startedAt"].(string)
		return s
	}

	call("begin-step", 1, map[string]any{})
	first := startedAt()
	if first != "2026-01-02T01:00:00Z" {
		t.Fatalf("startedAt after first begin-step = %q, want 2026-01-02T01:00:00Z", first)
	}

	// Second begin-step on an in_progress entry resets startedAt.
	call("begin-step", 2, map[string]any{})
	if got := startedAt(); got != "2026-01-02T02:00:00Z" {
		t.Errorf("startedAt after begin-step on in_progress = %q, want 2026-01-02T02:00:00Z", got)
	}

	// Second begin-step on a failed entry resets startedAt.
	call("complete-step", 3, map[string]any{"outcome": "failure", "result": "boom"})
	if st := findStepMap(t, readStateData(t, path), "received-review")["status"]; st != "failed" {
		t.Fatalf("status after failure = %v, want failed", st)
	}
	call("begin-step", 4, map[string]any{})
	if got := startedAt(); got != "2026-01-02T04:00:00Z" {
		t.Errorf("startedAt after begin-step on failed = %q, want 2026-01-02T04:00:00Z", got)
	}

	call("complete-step", 5, map[string]any{"result": "fixed 2, deferred 1"})
	rr := findStepMap(t, readStateData(t, path), "received-review")
	if rr["status"] != "completed" || rr["completedAt"] != "2026-01-02T05:00:00Z" || rr["startedAt"] != "2026-01-02T04:00:00Z" {
		t.Errorf("received-review = %v, want completed with startedAt 04:00 and completedAt 05:00", rr)
	}
}

// TestShipState_ReceivedReviewSeed_PendingDoesNotBlock proves the pending
// seeded entry blocks none of begin-step pr, next and cleanup-pipeline.
func TestShipState_ReceivedReviewSeed_PendingDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	const branch = "feat/rr-seed-nonblocking"
	path := shipPrepareSeededFixture(t, dir, branch)
	// learnings-commit is completed up front, so the test holds whether the
	// canonical order puts it before or after pr.
	for _, name := range []string{"execute", "commit", "review", "archive-openspec", "learnings-commit"} {
		setStepStatus(t, path, name, "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}
	if rr := findStepMap(t, readStateData(t, path), "received-review"); rr["status"] != "pending" {
		t.Fatalf("received-review status = %v, want pending", rr["status"])
	}

	nextOut, err := shipState(dir, dir, ShipStateIn{
		Action: "next",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if got := nextOut.(ShipNextOut).Step; got != "pr" {
		t.Errorf("next Step = %q, want %q (pending received-review must not block)", got, "pr")
	}

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "pr",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("begin-step pr: %v (pending received-review must not block)", err)
	}

	setStepStatus(t, path, "pr", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v (pending received-review must not block)", err)
	}
	currentRun, _ := out.(map[string]any)["currentRun"].(map[string]any)
	if currentRun["cleaned"] != true || currentRun["pipelineStatus"] != "completed" {
		t.Errorf("currentRun = %#v, want cleaned:true pipelineStatus:completed", currentRun)
	}
}

// TestShipState_Next_OldStepOrder stores a run whose steps keep the old order
// (pr before learnings-commit). next follows the stored order, not the
// canonical one, so it gives pr before learnings-commit.
func TestShipState_Next_OldStepOrder(t *testing.T) {
	dir := t.TempDir()
	const branch = "feat/old-step-order"
	path := shipPrepareSeededFixture(t, dir, branch)

	data := readStateData(t, path)
	steps, _ := data["steps"].([]any)
	var pr, log any
	rest := make([]any, 0, len(steps))
	for _, raw := range steps {
		switch raw.(map[string]any)["name"] {
		case "pr":
			pr = raw
		case "learnings-commit":
			log = raw
		default:
			rest = append(rest, raw)
		}
	}
	if pr == nil || log == nil {
		t.Fatalf("seeded steps lack pr or learnings-commit: %v", steps)
	}
	data["steps"] = append(rest, pr, log)
	writeStateData(t, path, data)

	for _, name := range []string{"execute", "commit", "review", "archive-openspec"} {
		setStepStatus(t, path, name, "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	next := func() string {
		t.Helper()
		out, err := shipState(dir, dir, ShipStateIn{
			Action: "next",
			Detail: map[string]any{"branch": branch},
		}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		return out.(ShipNextOut).Step
	}
	if got := next(); got != "pr" {
		t.Errorf("next Step = %q, want %q (stored order: pr before learnings-commit)", got, "pr")
	}
	setStepStatus(t, path, "pr", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	if got := next(); got != "learnings-commit" {
		t.Errorf("next Step after pr = %q, want %q", got, "learnings-commit")
	}
}

func TestShipState_BeginStep_InProgressPredecessorBlocks(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/gate-inprogress")
	path := shipStateInitFixture(t, dir, "feat/gate-inprogress")

	setStepStatus(t, path, "execute", "in_progress", map[string]any{"startedAt": "2026-01-01T00:00:00Z"})

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"branch": "feat/gate-inprogress"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("begin-step commit: want error (execute still in_progress), got nil")
	}
}

// TestShipState_BeginStep_FailedPredecessorBlocks completes the proceed-gate
// (R-b1) truth table: a "failed" predecessor step blocks exactly like
// "in_progress" does, and is never terminal-OK.
func TestShipState_BeginStep_FailedPredecessorBlocks(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/gate-failed")
	path := shipStateInitFixture(t, dir, "feat/gate-failed")

	setStepStatus(t, path, "execute", "failed", map[string]any{"error": "boom"})

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"branch": "feat/gate-failed"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("begin-step commit: want error (execute failed), got nil")
	}
}

// TestShipState_BeginStep_AlreadyDoneWhenJournalEntryExists verifies that
// begin-step reports AlreadyDone:true for a step that already has a
// verified sideEffects journal entry (written by ship_verify_side_effect),
// so a resumed pipeline knows it can skip redoing that step's side effect.
func TestShipState_BeginStep_AlreadyDoneWhenJournalEntryExists(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/already-done")
	path := shipStateInitFixture(t, dir, "feat/already-done")

	setSideEffectEntry(t, path, "execute", "sha", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/already-done"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("begin-step execute: %v", err)
	}
	narrOut, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if !narrOut.AlreadyDone {
		t.Error("AlreadyDone = false, want true (sideEffects journal has an entry for this step)")
	}
}

// TestShipState_BeginStep_AlreadyDoneFalseWithNoJournalEntry verifies
// AlreadyDone stays false (the common case) when no sideEffects journal
// entry exists for the step being begun.
func TestShipState_BeginStep_AlreadyDoneFalseWithNoJournalEntry(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/not-already-done")
	shipStateInitFixture(t, dir, "feat/not-already-done")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/not-already-done"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("begin-step execute: %v", err)
	}
	narrOut, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if narrOut.AlreadyDone {
		t.Error("AlreadyDone = true, want false (no sideEffects journal entry exists)")
	}
}

// ---------------------------------------------------------------------------
// complete-step outcomes
// ---------------------------------------------------------------------------

func TestShipState_CompleteStep_SuccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/complete-step")
	path := shipStateInitFixture(t, dir, "feat/complete-step")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/complete-step", "outcome": "success", "result": "ok"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("complete-step success: %v", err)
	}
	narr, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if !strings.Contains(narr.Summary, "completed") {
		t.Errorf("success summary missing 'completed': %q", narr.Summary)
	}
	data := readStateData(t, path)
	step := findStepMap(t, data, "execute")
	if step["status"] != "completed" || step["result"] != "ok" {
		t.Errorf("step = %v, want status=completed result=ok", step)
	}

	failOut, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "commit",
		Detail: map[string]any{"branch": "feat/complete-step", "outcome": "failure", "result": "boom"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("complete-step failure: %v", err)
	}
	failNarr, ok := failOut.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("failure output = %#v, want ShipStepNarrationOut", failOut)
	}
	if !strings.Contains(failNarr.Summary, "failed") {
		t.Errorf("failure summary missing 'failed': %q", failNarr.Summary)
	}
	// Failed step is itself blocking, so Next must point back at it.
	if failNarr.Next == nil {
		t.Fatal("failure Next is nil, want step that failed")
	}
	if failNarr.Next.ID != "commit" {
		t.Errorf("failure Next.ID = %q, want 'commit'", failNarr.Next.ID)
	}
	data = readStateData(t, path)
	step = findStepMap(t, data, "commit")
	if step["status"] != "failed" {
		t.Errorf("status = %v, want failed", step["status"])
	}
	if step["error"] != "boom" {
		t.Errorf("error = %v, want %q (failure outcome must store under 'error', not 'result')", step["error"], "boom")
	}
	if _, hasResult := step["result"]; hasResult {
		t.Errorf("step unexpectedly has a 'result' key on a failure outcome: %v", step)
	}
}

func TestShipState_CompleteStep_InvalidOutcomeRejected(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/bad-outcome")
	shipStateInitFixture(t, dir, "feat/bad-outcome")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/bad-outcome", "outcome": "maybe"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("want error for outcome=maybe, got nil")
	}
}

// TestShipState_CompleteStep_IssueSummary confirms complete-step's response
// carries issueCount/issueHighlights once the state has recorded issues, and
// omits them (zero value) when there are none.
func TestShipState_CompleteStep_IssueSummary(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/complete-step-issues")
	shipStateInitFixture(t, dir, "feat/complete-step-issues")

	// No issues yet: complete-step response must not carry a count/highlights.
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/complete-step-issues", "outcome": "failure", "result": "boom"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("complete-step failure: %v", err)
	}
	narrOut, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if narrOut.IssueCount != 0 || len(narrOut.IssueHighlights) != 0 {
		t.Errorf("IssueCount/IssueHighlights = %d/%v, want 0/empty (complete-step itself records no issue)", narrOut.IssueCount, narrOut.IssueHighlights)
	}

	// fail records an issue against "execute".
	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "fail",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/complete-step-issues", "error": "boom"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("fail: %v", err)
	}

	// Now complete-step's response must surface the accumulated issue.
	out, err = shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/complete-step-issues", "outcome": "success"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("complete-step: %v", err)
	}
	narrOut, ok = out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if narrOut.IssueCount != 1 {
		t.Errorf("IssueCount = %d, want 1", narrOut.IssueCount)
	}
	wantHighlight := "[error] Step execute failed"
	if len(narrOut.IssueHighlights) != 1 || narrOut.IssueHighlights[0] != wantHighlight {
		t.Errorf("IssueHighlights = %v, want [%q]", narrOut.IssueHighlights, wantHighlight)
	}
}

// ---------------------------------------------------------------------------
// skip / fail / decide / defer / read
// ---------------------------------------------------------------------------

func TestShipState_Skip(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/skip")
	path := shipStateInitFixture(t, dir, "feat/skip")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "skip",
		Step:   "received-review",
		Detail: map[string]any{"branch": "feat/skip", "reason": "no findings"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("skip: %v", err)
	}
	data := readStateData(t, path)
	step := findStepMap(t, data, "received-review")
	if step["status"] != "skipped" {
		t.Errorf("status = %v, want skipped", step["status"])
	}
	if step["reason"] != "no findings" {
		t.Errorf("reason = %v, want %q", step["reason"], "no findings")
	}
	if step["completedAt"] == nil {
		t.Error("completedAt not stamped for a skipped step")
	}
}

func TestShipState_Fail(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/fail")
	path := shipStateInitFixture(t, dir, "feat/fail")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "fail",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/fail", "error": "wave 2 crashed"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("fail: %v", err)
	}
	data := readStateData(t, path)
	step := findStepMap(t, data, "execute")
	if step["status"] != "failed" {
		t.Errorf("status = %v, want failed", step["status"])
	}
	if step["error"] != "wave 2 crashed" {
		t.Errorf("error = %v, want %q", step["error"], "wave 2 crashed")
	}
	if data["lastFailedStep"] != "execute" {
		t.Errorf("lastFailedStep = %v, want execute", data["lastFailedStep"])
	}
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
	issue, _ := issues[0].(map[string]any)
	if issue["step"] != "execute" || issue["severity"] != "error" || issue["category"] != "ship-fail" {
		t.Errorf("issue = %v, want step=execute severity=error category=ship-fail", issue)
	}
	if issue["detail"] != "wave 2 crashed" {
		t.Errorf("issue detail = %v, want %q", issue["detail"], "wave 2 crashed")
	}
	if issue["timestamp"] == nil || issue["timestamp"] == "" {
		t.Error("issue timestamp not stamped")
	}
}

// TestShipState_Fail_NoIssuesOnPreExistingStateFile confirms a ship state
// file written before issues[] existed still loads and fails cleanly,
// getting a fresh issues[] array rather than erroring.
func TestShipState_Fail_BackwardCompatNoIssuesArray(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/fail-no-issues")
	path := shipStateInitFixture(t, dir, "feat/fail-no-issues")

	// Simulate a pre-Task-17 state file: no "issues" key at all.
	data := readStateData(t, path)
	delete(data, "issues")
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "fail",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/fail-no-issues", "error": "boom"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("fail: %v", err)
	}

	data = readStateData(t, path)
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
}

// ---------------------------------------------------------------------------
// fail history row — shipHistoryAppendFunc and shipStateWriteFunc seams
// ---------------------------------------------------------------------------

// useShipHistoryAppend replaces shipHistoryAppendFunc for one test and
// restores it afterwards. tools tests never call t.Parallel(), so swapping a
// package var is safe here.
func useShipHistoryAppend(t *testing.T, fn func(root string, rec history.RunRecord) error) {
	t.Helper()
	prev := shipHistoryAppendFunc
	shipHistoryAppendFunc = fn
	t.Cleanup(func() { shipHistoryAppendFunc = prev })
}

// useShipStateWrite replaces shipStateWriteFunc for one test and restores it
// afterwards.
func useShipStateWrite(t *testing.T, fn func(st *state.State) error) {
	t.Helper()
	prev := shipStateWriteFunc
	shipStateWriteFunc = fn
	t.Cleanup(func() { shipStateWriteFunc = prev })
}

// recordShipHistoryAppends points shipHistoryAppendFunc at a recorder that
// returns appendErr (nil for success) and returns the records it saw.
func recordShipHistoryAppends(t *testing.T, appendErr error) *[]history.RunRecord {
	t.Helper()
	var rows []history.RunRecord
	useShipHistoryAppend(t, func(_ string, rec history.RunRecord) error {
		rows = append(rows, rec)
		return appendErr
	})
	return &rows
}

// shipFail runs the fail action for step on branch at the given instant.
func shipFail(dir, branch, step string, at time.Time) (any, error) {
	return shipState(dir, dir, ShipStateIn{
		Action: "fail",
		Step:   step,
		Detail: map[string]any{"branch": branch, "error": "boom"},
	}, fixedNow(at))
}

// TestShipState_Fail_HistoryRow_FirstFailAppendsOne pins the failure row's
// content and that the flag reaches disk. init stamps startedAt
// 2026-01-01T00:00:00Z, so a fail 30 minutes later gives 1800000 ms.
func TestShipState_Fail_HistoryRow_FirstFailAppendsOne(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-row")
	rows := recordShipHistoryAppends(t, nil)
	at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)

	out, err := shipFail(dir, "feat/fail-row", "execute", at)
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if len(n.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", n.Warnings)
	}

	want := history.RunRecord{
		Timestamp:  "2026-01-01T00:30:00Z",
		Skill:      "ship",
		Branch:     "feat/fail-row",
		Outcome:    "failure",
		DurationMs: 1800000,
		StartedAt:  "2026-01-01T00:00:00Z",
	}
	if len(*rows) != 1 || !reflect.DeepEqual((*rows)[0], want) {
		t.Fatalf("appended rows = %+v, want exactly [%+v]", *rows, want)
	}

	data := readStateData(t, path)
	if data["historyFailureRecorded"] != true {
		t.Errorf("historyFailureRecorded = %v, want true", data["historyFailureRecorded"])
	}
	if step := findStepMap(t, data, "execute"); step["status"] != "failed" {
		t.Errorf("step status = %v, want failed", step["status"])
	}
}

// TestShipState_Fail_HistoryRow_WritesRunsJSONL runs fail through the real
// FileWriter (the production seam value) to prove the row lands in runs.jsonl.
func TestShipState_Fail_HistoryRow_WritesRunsJSONL(t *testing.T) {
	dir, _ := deferFixture(t, "feat/fail-runs-file")

	if _, err := shipFail(dir, "feat/fail-runs-file", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fail: %v", err)
	}

	raw, err := os.ReadFile(history.NewFileWriter(historyDir(dir)).RunsPath())
	if err != nil {
		t.Fatalf("read runs.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("runs.jsonl lines = %d, want 1: %q", len(lines), raw)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	if got["skill"] != "ship" || got["outcome"] != "failure" || got["branch"] != "feat/fail-runs-file" ||
		got["ts"] != "2026-01-01T00:30:00Z" || got["started_at"] != "2026-01-01T00:00:00Z" || got["duration_ms"] != float64(1800000) {
		t.Errorf("row = %v, want the failure row for feat/fail-runs-file", got)
	}
}

// TestShipState_Fail_HistoryRow_SecondFailAppendsNothing proves the flag stops
// a second row when the same run fails again, on the same step or another.
func TestShipState_Fail_HistoryRow_SecondFailAppendsNothing(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-twice")
	rows := recordShipHistoryAppends(t, nil)
	at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)

	for _, step := range []string{"execute", "execute", "review"} {
		if _, err := shipFail(dir, "feat/fail-twice", step, at); err != nil {
			t.Fatalf("fail %s: %v", step, err)
		}
	}

	if len(*rows) != 1 {
		t.Errorf("appended rows = %d, want 1 for three fail calls in one run", len(*rows))
	}
	if readStateData(t, path)["historyFailureRecorded"] != true {
		t.Error("historyFailureRecorded not true after the fails")
	}
}

// TestShipState_Fail_HistoryRow_StateWriteFailure covers the first failure
// point: the state write fails, so the flag is not persisted and no row
// exists. A retry once the write works appends the one row.
func TestShipState_Fail_HistoryRow_StateWriteFailure(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-write")
	rows := recordShipHistoryAppends(t, nil)
	prevWrite := shipStateWriteFunc
	useShipStateWrite(t, func(*state.State) error { return errors.New("no space left on device") })
	at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)

	_, err := shipFail(dir, "feat/fail-write", "execute", at)
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("err = %v, want *mcpserver.InfraError", err)
	}
	if infra.Suggestion == "" {
		t.Error("InfraError.Suggestion is empty, want a recovery hint")
	}
	if !strings.Contains(infra.Msg, "no space left on device") {
		t.Errorf("InfraError.Msg = %q, want it to carry the write error", infra.Msg)
	}

	if len(*rows) != 0 {
		t.Errorf("appended rows = %d after a state write failure, want 0", len(*rows))
	}
	data := readStateData(t, path)
	if _, set := data["historyFailureRecorded"]; set {
		t.Errorf("historyFailureRecorded = %v on disk, want absent after a failed write", data["historyFailureRecorded"])
	}
	if step := findStepMap(t, data, "execute"); step["status"] == "failed" {
		t.Error("step status is failed on disk after a failed write, want unchanged")
	}

	// A retry with a working write appends the row: the failed attempt left no flag.
	useShipStateWrite(t, prevWrite)
	if _, err := shipFail(dir, "feat/fail-write", "execute", at); err != nil {
		t.Fatalf("retry fail: %v", err)
	}
	if len(*rows) != 1 {
		t.Errorf("appended rows after retry = %d, want 1", len(*rows))
	}
}

// TestShipState_Fail_HistoryRow_AppendFailure covers the second failure
// point: the append fails after the state write. The action still succeeds,
// the step stays failed, the warning names the runs path, and a retry adds no
// second row.
func TestShipState_Fail_HistoryRow_AppendFailure(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-append")
	rows := recordShipHistoryAppends(t, errors.New("disk quota exceeded"))
	at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)

	out, err := shipFail(dir, "feat/fail-append", "execute", at)
	if err != nil {
		t.Fatalf("fail must not return an error when the history append fails: %v", err)
	}
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if len(n.Warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly 1", n.Warnings)
	}
	for _, want := range []string{paths.DataDir + "/history/runs.jsonl", "disk quota exceeded", "history_record", `"failure"`} {
		if !strings.Contains(n.Warnings[0], want) {
			t.Errorf("warning = %q, want it to contain %q", n.Warnings[0], want)
		}
	}

	data := readStateData(t, path)
	if step := findStepMap(t, data, "execute"); step["status"] != "failed" {
		t.Errorf("step status = %v, want failed", step["status"])
	}
	if data["historyFailureRecorded"] != true {
		t.Errorf("historyFailureRecorded = %v, want true so a retry adds no second row", data["historyFailureRecorded"])
	}

	out, err = shipFail(dir, "feat/fail-append", "execute", at)
	if err != nil {
		t.Fatalf("retry fail: %v", err)
	}
	if retry := out.(ShipStepNarrationOut); len(retry.Warnings) != 0 {
		t.Errorf("retry warnings = %v, want none", retry.Warnings)
	}
	if len(*rows) != 1 {
		t.Errorf("append attempts = %d, want 1 (the retry must not append)", len(*rows))
	}
}

// TestShipFailDurationMs covers both branches of the duration helper.
func TestShipFailDurationMs(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)
	cases := []struct {
		name      string
		startedAt string
		want      int64
	}{
		{"parses", "2026-01-01T00:00:00Z", 1800000},
		{"empty", "", 0},
		{"not a timestamp", "yesterday", 0},
	}
	for _, c := range cases {
		if got := shipFailDurationMs(c.startedAt, now); got != c.want {
			t.Errorf("%s: shipFailDurationMs(%q) = %d, want %d", c.name, c.startedAt, got, c.want)
		}
	}
}

// TestShipState_Fail_HistoryRow_UnparseableStartedAtGivesZeroDuration proves
// the handler passes the state's startedAt through the helper: a state whose
// startedAt does not parse still yields a row, with duration_ms 0.
func TestShipState_Fail_HistoryRow_UnparseableStartedAtGivesZeroDuration(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-bad-start")
	rows := recordShipHistoryAppends(t, nil)

	data := readStateData(t, path)
	data["startedAt"] = "not-a-timestamp"
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	if _, err := shipFail(dir, "feat/fail-bad-start", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if len(*rows) != 1 || (*rows)[0].DurationMs != 0 || (*rows)[0].StartedAt != "not-a-timestamp" {
		t.Errorf("rows = %+v, want one row with duration_ms 0", *rows)
	}
}

// TestShipStateSchema_T3ThreadID proves ship-state.schema.json accepts a state
// with a valid t3ThreadId and a state without it, and rejects a t3ThreadId
// that is not a string or does not match the thread id pattern.
func TestShipStateSchema_T3ThreadID(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	validate := func(t *testing.T, extra map[string]any) error {
		t.Helper()
		doc := map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps":     []any{map[string]any{"name": "review", "status": "failed"}},
		}
		for k, v := range extra {
			doc[k] = v
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("unmarshal doc for schema validation: %v", err)
		}
		return sch.Validate(inst)
	}

	if err := validate(t, nil); err != nil {
		t.Errorf("state without t3ThreadId: want accepted, got %v", err)
	}
	accepted := map[string]string{
		"typical id":               "abc-1",
		"shortest id, 1 character": "a",
		"longest id, 128 chars":    strings.Repeat("a", 128),
	}
	for name, id := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			if err := validate(t, map[string]any{"t3ThreadId": id}); err != nil {
				t.Errorf("t3ThreadId %q: want accepted, got %v", id, err)
			}
		})
	}
	rejected := map[string]any{
		"number":    float64(5),
		"slash":     "abc/1",
		"empty":     "",
		"129 chars": strings.Repeat("a", 129),
		"null":      nil,
		"boolean":   true,
	}
	for name, v := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			if err := validate(t, map[string]any{"t3ThreadId": v}); err == nil {
				t.Errorf("t3ThreadId %v: want schema rejection, got nil", v)
			}
		})
	}
}

// TestShipStateSchema_HistoryFailureRecorded proves the published schema
// accepts a state with and without the flag, rejects a non-boolean flag, and
// accepts the state file the fail action actually writes.
func TestShipStateSchema_HistoryFailureRecorded(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	validate := func(t *testing.T, doc map[string]any) error {
		t.Helper()
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("unmarshal doc for schema validation: %v", err)
		}
		return sch.Validate(inst)
	}
	base := func(extra map[string]any) map[string]any {
		doc := map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps":     []any{map[string]any{"name": "review", "status": "failed"}},
		}
		for k, v := range extra {
			doc[k] = v
		}
		return doc
	}

	if err := validate(t, base(nil)); err != nil {
		t.Errorf("state without the flag: want accepted, got %v", err)
	}
	for _, v := range []bool{true, false} {
		if err := validate(t, base(map[string]any{"historyFailureRecorded": v})); err != nil {
			t.Errorf("historyFailureRecorded=%v: want accepted, got %v", v, err)
		}
	}
	if err := validate(t, base(map[string]any{"historyFailureRecorded": "yes"})); err == nil {
		t.Error(`historyFailureRecorded="yes": want schema rejection, got nil`)
	}

	// The state file fail writes must validate, flag included.
	dir, path := deferFixture(t, "feat/schema-fail")
	recordShipHistoryAppends(t, nil)
	if _, err := shipFail(dir, "feat/schema-fail", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if err := validate(t, readStateData(t, path)); err != nil {
		t.Errorf("state file written by fail: schema rejected it: %v", err)
	}
}

func TestShipState_Decide(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/decide")
	path := shipStateInitFixture(t, dir, "feat/decide")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "decide",
		Step:   "review",
		Detail: map[string]any{"branch": "feat/decide", "text": "skip perf pass, low risk"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("decide: %v", err)
	}
	data := readStateData(t, path)
	decisions, _ := data["decisions"].([]any)
	if len(decisions) != 1 {
		t.Fatalf("decisions = %v, want 1 entry", decisions)
	}
	d, _ := decisions[0].(map[string]any)
	if d["step"] != "review" || d["decision"] != "skip perf pass, low risk" {
		t.Errorf("decision entry = %v, want step=review decision=%q", d, "skip perf pass, low risk")
	}
}

// TestShipStateDecideAt confirms decide stamps each appended decision with
// "at", the injected clock's time formatted as RFC 3339 UTC — mirroring the
// clock-seam pattern shipStateDefer already follows.
func TestShipStateDecideAt(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/decide-at")
	path := shipStateInitFixture(t, dir, "feat/decide-at")

	fixedTime := time.Date(2026, 3, 1, 12, 30, 0, 0, time.UTC)
	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "decide",
		Step:   "review",
		Detail: map[string]any{"branch": "feat/decide-at", "text": "skip perf pass, low risk"},
	}, fixedNow(fixedTime)); err != nil {
		t.Fatalf("decide: %v", err)
	}
	data := readStateData(t, path)
	decisions, _ := data["decisions"].([]any)
	if len(decisions) != 1 {
		t.Fatalf("decisions = %v, want 1 entry", decisions)
	}
	d, _ := decisions[0].(map[string]any)
	wantAt := fixedTime.UTC().Format(time.RFC3339)
	if d["at"] != wantAt {
		t.Errorf("decision at = %v, want %q", d["at"], wantAt)
	}

	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	minimalDoc := map[string]any{
		"version":   float64(1),
		"startedAt": "2026-03-01T12:00:00Z",
		"branch":    "feat/decide-at",
		"flags":     map[string]any{},
		"steps": []any{
			map[string]any{"name": "review", "status": "completed"},
		},
		"decisions": decisions,
	}
	raw, err := json.Marshal(minimalDoc)
	if err != nil {
		t.Fatalf("marshal minimal doc: %v", err)
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("unmarshal minimal doc for schema validation: %v", err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Errorf("ship state with decide-recorded 'at' failed schema validation: %v", err)
	}
}

func TestShipState_Defer(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/defer")
	path := shipStateInitFixture(t, dir, "feat/defer")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer", "severity": "medium", "file": "internal/foo.go",
			"line": float64(42), "title": "unchecked error",
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer: %v", err)
	}
	data := readStateData(t, path)
	findings, _ := data["deferredFindings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("deferredFindings = %v, want 1 entry", findings)
	}
	f, _ := findings[0].(map[string]any)
	if f["severity"] != "medium" || f["file"] != "internal/foo.go" || f["title"] != "unchecked error" {
		t.Errorf("finding = %v, want severity=medium file=internal/foo.go title=%q", f, "unchecked error")
	}
}

func TestShipState_Defer_RequiresFields(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/defer-missing")
	shipStateInitFixture(t, dir, "feat/defer-missing")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{"branch": "feat/defer-missing", "severity": "medium"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("defer without file/title: want error, got nil")
	}
}

// deferFixture creates a git-backed ship state on branch and returns the
// repo dir plus the state-file path, so the defer-persistence cases below
// share one setup.
func deferFixture(t *testing.T, branch string) (dir, statePath string) {
	t.Helper()
	dir = t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	return dir, shipStateInitFixture(t, dir, branch)
}

// TestShipState_Defer_WritesItemFile pins the item file of a defer call on a
// branch with a ship state, and that the run entry and the narration name it.
func TestShipState_Defer_WritesItemFile(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-persist")
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-persist", "severity": "High", "file": "internal/foo.go",
			"line": float64(42), "title": "unchecked error",
		},
	}, fixedNow(now))
	if err != nil {
		t.Fatalf("defer: %v", err)
	}

	files := itemFileNames(t, dir)
	if len(files) != 1 {
		t.Fatalf("item files = %v, want 1", files)
	}
	id := strings.TrimSuffix(files[0], ".md")
	wantFile := `---
kind: deferred
key: review-deferred-2026-03-04T05:06:07Z-1
created: "2026-03-04T05:06:07Z"
source: review-below-threshold
priority: high
severity: high
file: internal/foo.go
line: 42
reason: below-threshold
---
unchecked error
`
	if got := string(shipErrReadFile(t, filepath.Join(items.Dir(dir), files[0]))); got != wantFile {
		t.Errorf("item file =\n%s\nwant\n%s", got, wantFile)
	}

	// The state entry records the same normalized severity and the same
	// parsed line as the item file — one input must never leave two
	// durable records that disagree.
	f := deferredStateEntry(t, path, 0)
	if f["severity"] != "high" {
		t.Errorf("state finding severity = %v, want the normalized %q", f["severity"], "high")
	}
	if f["line"] != float64(42) {
		t.Errorf("state finding line = %#v, want 42", f["line"])
	}
	if f["deferredId"] != id {
		t.Errorf("state finding deferredId = %v, want the item id %s", f["deferredId"], id)
	}

	// A mutating call names the resource it created (the id a later
	// deferred_resolve needs) and where it landed.
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if want := "Deferred finding recorded: unchecked error (id " + id + "). Written to .sdlc-v2/items/" + files[0] + "."; n.Summary != want {
		t.Errorf("summary = %q, want %q", n.Summary, want)
	}
	if n.Next == nil || n.Next.ID != deferredNextID || n.Next.Instruction != "Item file written. Continue the step." {
		t.Errorf("next = %+v, want the item-written text", n.Next)
	}
	if len(n.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", n.Warnings)
	}
}

// TestShipState_Defer_SourceOverride pins P4: a caller can name its own
// source instead of getting the hardcoded review-below-threshold value —
// received-review needs this to record its own wont-fix/disagree/
// needs-direction findings under a source that names it, not review.
func TestShipState_Defer_SourceOverride(t *testing.T) {
	dir, _ := deferFixture(t, "feat/defer-source-override")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-source-override", "severity": "medium",
			"file": "internal/foo.go", "title": "wont fix this", "source": "received-review",
		},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("defer: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	if got := rows[0].Source; got != history.SourceReceivedReview {
		t.Errorf("Source = %q, want %q", got, history.SourceReceivedReview)
	}
}

// TestShipState_Defer_StatelessFallback pins E10: a branch with no ship
// state file (never ran ship_state init) must still be able to defer a
// finding — the item file is the only durable record then, so the call writes
// that file and does not fail.
func TestShipState_Defer_StatelessFallback(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/defer-stateless")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-stateless", "severity": "medium",
			"file": "internal/foo.go", "title": "unchecked error",
		},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("defer with no ship state: want success with the item file only, got: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	if got := rows[0].Source; got != history.SourceReviewBelowThreshold {
		t.Errorf("Source = %q, want the default %q", got, history.SourceReviewBelowThreshold)
	}

	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if want := itemRelPath(rows[0].ID); !strings.Contains(n.Summary, want) {
		t.Errorf("summary = %q, want it to name the file written %q", n.Summary, want)
	}
}

// TestShipStateDefer_TwoFindingsInOneSecond pins the key of a defer call: two
// findings in one second get two different keys and two item files, with and
// without a ship state.
func TestShipStateDefer_TwoFindingsInOneSecond(t *testing.T) {
	const branch = "feat/defer-one-second"
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for name, fixture := range map[string]func(t *testing.T) string{
		"no ship state": func(t *testing.T) string { return t.TempDir() },
		"ship state": func(t *testing.T) string {
			dir, _ := deferFixture(t, branch)
			return dir
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := fixture(t)
			deferOnce(t, dir, branch, "a.go", "first", "", now)
			deferOnce(t, dir, branch, "a.go", "second", "", now)

			rows := storedDeferred(t, dir)
			if len(rows) != 2 || len(itemFileNames(t, dir)) != 2 {
				t.Fatalf("rows = %+v, want 2 items in 2 files", rows)
			}
			keys := map[string]string{rows[0].Description: rows[0].Key, rows[1].Description: rows[1].Key}
			want := map[string]string{"first": "review-deferred-2026-03-04T05:06:07Z-1", "second": "review-deferred-2026-03-04T05:06:07Z-2"}
			if !reflect.DeepEqual(keys, want) {
				t.Errorf("keys = %v, want %v", keys, want)
			}
		})
	}
}

// TestShipStateDefer_KeyOfRepeatIsNotReused pins that a finding in the same
// second as a repeat gets a key that no item file has, the repeat file included.
func TestShipStateDefer_KeyOfRepeatIsNotReused(t *testing.T) {
	const branch = "feat/defer-repeat-key"
	dir := t.TempDir()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	deferOnce(t, dir, branch, "a.go", "choose A or B", history.ReasonNeedsDirection, now)
	deferOnce(t, dir, branch, "a.go", "also choose C or D", history.ReasonNeedsDirection, now)
	deferOnce(t, dir, branch, "b.go", "nit", "", now)

	groups, _, err := items.List(dir, items.KindDeferred)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, g := range groups {
		keys = append(keys, g.Root.Key)
		for _, r := range g.Repeats {
			keys = append(keys, r.Key)
		}
	}
	slices.Sort(keys)
	prefix := "review-deferred-2026-03-04T05:06:07Z-"
	if want := []string{prefix + "1", prefix + "2", prefix + "3"}; !slices.Equal(keys, want) {
		t.Errorf("keys of the item files = %v, want %v", keys, want)
	}
}

// deferredStateEntry reads deferredFindings[i] out of the state file at
// path. Several defer cases below assert on the run-scoped record as well
// as the durable one.
func deferredStateEntry(t *testing.T, path string, i int) map[string]any {
	t.Helper()
	findings, _ := readStateData(t, path)["deferredFindings"].([]any)
	if len(findings) <= i {
		t.Fatalf("deferredFindings = %v, want at least %d entries", findings, i+1)
	}
	f, ok := findings[i].(map[string]any)
	if !ok {
		t.Fatalf("deferredFindings[%d] = %#v, want an object", i, findings[i])
	}
	return f
}

// TestShipState_Defer_AcceptsInfoSeverity pins the severity the default
// threshold actually defers: reviewThreshold defaults to "low", so "info"
// is the severity ship review routes below threshold on a default run. It
// must be accepted by the handler and by ship-state.schema.json.
func TestShipState_Defer_AcceptsInfoSeverity(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-info")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-info", "severity": "info", "file": "a.go",
			"title": "naming could be clearer",
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer with severity info: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	if got := rows[0].Severity; got != "info" {
		t.Errorf("item severity = %q, want %q", got, "info")
	}
	if got := rows[0].Priority; got != history.PriorityLow {
		t.Errorf("priority = %q, want %q", got, history.PriorityLow)
	}
	if f := deferredStateEntry(t, path, 0); f["severity"] != "info" {
		t.Errorf("state finding severity = %v, want %q", f["severity"], "info")
	}
}

// TestShipState_Defer_RejectsUnknownSeverity covers the symmetric half of
// the reason validation: an unrecognised severity used to be stored raw in
// both records while priorityFromSeverity silently bucketed it as medium.
func TestShipState_Defer_RejectsUnknownSeverity(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-bad-severity")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-bad-severity", "severity": "blocker", "file": "a.go",
			"title": "nit",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal(`defer with severity "blocker": want error, got nil`)
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "blocker") {
		t.Errorf("error message does not name the rejected value: %s", msg)
	}
	for _, want := range dimensions.ValidSeverities {
		if !strings.Contains(msg, want) {
			t.Errorf("error message does not name accepted severity %q: %s", want, msg)
		}
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 0 {
		t.Errorf("deferred entries = %d, want 0 — a rejected call must not persist", len(rows))
	}
	if findings, _ := readStateData(t, path)["deferredFindings"].([]any); len(findings) != 0 {
		t.Errorf("deferredFindings = %v, want 0 — a rejected call must not touch the state file", findings)
	}
}

// TestShipState_Defer_RejectsWrongTypedDetails covers the silent-coercion
// path: detailStr reads any non-string as "", which for these optional
// fields is indistinguishable from "omitted" — so a wrong-typed reason used
// to be recorded as below-threshold and a wrong-typed description as the
// title, both with a success narration.
func TestShipState_Defer_RejectsWrongTypedDetails(t *testing.T) {
	cases := map[string]map[string]any{
		"reason":      {"reason": float64(5)},
		"description": {"description": []any{"a", "b"}},
		"line":        {"line": "42"},
		"source":      {"source": float64(5)},
	}
	for key, extra := range cases {
		t.Run(key, func(t *testing.T) {
			dir, path := deferFixture(t, "feat/defer-bad-"+key)

			detail := map[string]any{
				"branch": "feat/defer-bad-" + key, "severity": "low",
				"file": "a.go", "title": "nit",
			}
			for k, v := range extra {
				detail[k] = v
			}
			_, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: detail}, fixedNow(time.Now()))
			if err == nil {
				t.Fatalf("defer with wrong-typed detail.%s: want error, got nil", key)
			}
			if !isDomainError(err) {
				t.Errorf("error = %v (%T), want DomainError", err, err)
			}
			if !strings.Contains(err.Error(), "detail."+key) {
				t.Errorf("error message does not name the offending key: %s", err.Error())
			}
			rows := storedDeferred(t, dir)
			if len(rows) != 0 {
				t.Errorf("deferred entries = %d, want 0", len(rows))
			}
			if findings, _ := readStateData(t, path)["deferredFindings"].([]any); len(findings) != 0 {
				t.Errorf("deferredFindings = %v, want 0", findings)
			}
		})
	}
}

// TestShipState_Defer_NullDetailsReadAsOmitted pins the other half of the
// type check: a JSON null is how a caller spells "no value", so it must
// take the omitted defaults rather than being rejected as a wrong type.
func TestShipState_Defer_NullDetailsReadAsOmitted(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-null-details")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-null-details", "severity": "low", "file": "a.go",
			"title": "nit", "reason": nil, "description": nil, "line": nil,
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer with null optional details: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	got := rows[0]
	if got.Reason != history.ReasonBelowThreshold || got.Description != "nit" || got.Line != 0 {
		t.Errorf("entry = %+v, want the omitted defaults (reason=%s, description=title, line=0)",
			got, history.ReasonBelowThreshold)
	}
	if f := deferredStateEntry(t, path, 0); f["line"] != nil {
		t.Errorf("state finding line = %#v, want null", f["line"])
	}
}

func TestShipState_Defer_StoresValidReason(t *testing.T) {
	dir, _ := deferFixture(t, "feat/defer-reason")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-reason", "severity": "low", "file": "a.go",
			"title": "nit", "reason": history.ReasonBelowThreshold,
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 || rows[0].Reason != history.ReasonBelowThreshold {
		t.Errorf("reason = %+v, want %q", rows, history.ReasonBelowThreshold)
	}
}

func TestShipState_Defer_RejectsUnknownReason(t *testing.T) {
	dir, _ := deferFixture(t, "feat/defer-bad-reason")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-bad-reason", "severity": "low", "file": "a.go",
			"title": "nit", "reason": "because-i-said-so",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("defer with unknown reason: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 0 {
		t.Errorf("deferred entries = %d, want 0 — a rejected call must not persist", len(rows))
	}
}

// TestShipState_Defer_UnknownReasonErrorNamesEveryAcceptedValue pins the
// message itself, not just the rejection: a caller that sees only the error
// text must learn the full accepted set from it (mcp-error-actionable).
func TestShipState_Defer_UnknownReasonErrorNamesEveryAcceptedValue(t *testing.T) {
	dir, _ := deferFixture(t, "feat/defer-invented-reason")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-invented-reason", "severity": "low", "file": "a.go",
			"title": "nit", "reason": "invented",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal(`defer with reason "invented": want error, got nil`)
	}
	msg := err.Error()
	for _, want := range history.DeferredReasons() {
		if !strings.Contains(msg, want) {
			t.Errorf("error message does not name accepted value %q: %s", want, msg)
		}
	}
}

// TestShipState_Defer_OmittedReasonRecordsBelowThreshold covers the default:
// a caller that passes no reason is the below-threshold case, and the entry
// says so in both stores rather than carrying an empty field.
func TestShipState_Defer_OmittedReasonRecordsBelowThreshold(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-no-reason")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-no-reason", "severity": "low", "file": "a.go",
			"title": "nit",
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer without reason: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	if got := rows[0].Reason; got != history.ReasonBelowThreshold {
		t.Errorf("item reason = %q, want %q", got, history.ReasonBelowThreshold)
	}

	findings, _ := readStateData(t, path)["deferredFindings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("deferredFindings = %v, want 1 entry", findings)
	}
	f, _ := findings[0].(map[string]any)
	if f["reason"] != history.ReasonBelowThreshold {
		t.Errorf("state finding reason = %v, want %q", f["reason"], history.ReasonBelowThreshold)
	}
}

// TestShipState_Defer_DescriptionCarriesReasoning covers the needs-direction
// record: the deferring agent's own reasoning (the candidate approaches and
// the trade-off) is what a human reads later, so it must survive the write
// instead of being replaced by the finding title.
func TestShipState_Defer_DescriptionCarriesReasoning(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-description")
	const reasoning = "either widen the interface or add an adapter; trade-off: churn vs one more layer"

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": "feat/defer-description", "severity": "high", "file": "a.go",
			"title": "leaky abstraction", "reason": history.ReasonNeedsDirection,
			"description": reasoning,
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer with description: %v", err)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("item groups = %d, want 1", len(rows))
	}
	if got := rows[0].Description; got != reasoning {
		t.Errorf("description = %q, want the caller's reasoning %q", got, reasoning)
	}
	if got := rows[0].Reason; got != history.ReasonNeedsDirection {
		t.Errorf("reason = %q, want %q", got, history.ReasonNeedsDirection)
	}
	// The run-scoped entry carries it too: ship's harden step reads each
	// deferred finding's body from there, not from a deferred item file.
	findings, _ := readStateData(t, path)["deferredFindings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("deferredFindings = %v, want 1 entry", findings)
	}
	if entry, _ := findings[0].(map[string]any); entry["description"] != reasoning {
		t.Errorf("run-scoped description = %v, want %q", entry["description"], reasoning)
	}
}

// deferNotWrittenNext is the next text of a defer call with severity medium whose
// item write failed, for the key and the recovery text of the finding.
func deferNotWrittenNext(key, description string) string {
	return fmt.Sprintf("Call ship_state with action deferred_add and these values, each a JSON string: detail.id %q, detail.source %q, detail.priority %q, detail.description %q. Then continue. Do not repeat the first call.",
		key, history.SourceReviewBelowThreshold, history.PriorityMedium, description)
}

// TestShipStateDefer_UnusableStoreNamesHandFixBeforeDeferredAdd pins a defer call whose item write
// fails, for a directory that cannot be read, cannot be written, or is full:
// the call succeeds, warnings names the cause and where the finding is stored,
// next names the deferred_add call, and the run entry has no deferredId.
func TestShipStateDefer_UnusableStoreNamesHandFixBeforeDeferredAdd(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	const key = "review-deferred-2026-03-04T05:06:07Z-1"
	for _, tt := range itemStoreDamages {
		for _, stateless := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s stateless=%v", tt.name, stateless), func(t *testing.T) {
				if tt.skipAsRoot {
					shipErrSkipAsRoot(t)
				}
				branch := "feat/defer-item-fail"
				var dir, path string
				if stateless {
					dir = t.TempDir()
					initGitFixture(t, dir)
					gitCommit(t, dir, "initial")
					checkoutBranch(t, dir, branch)
				} else {
					dir, path = deferFixture(t, branch)
				}
				tt.setup(t, dir)

				n := deferOnce(t, dir, branch, "internal/foo.go", "unchecked error", "", now)
				kept, summary := "The run state holds the item until the cleanup of the run.", "Deferred finding recorded in the run state only: unchecked error."
				if stateless {
					kept, summary = "Nothing stores this item.", "Deferred finding not stored: unchecked error."
				}
				if len(n.Warnings) != 1 || !strings.HasPrefix(n.Warnings[0], "Item file not written: ") ||
					!strings.Contains(n.Warnings[0], tt.wantCause) || !strings.HasSuffix(n.Warnings[0], ". "+kept) {
					t.Errorf("warnings = %q, want one with cause %q and %q", n.Warnings, tt.wantCause, kept)
				}
				if !strings.HasPrefix(n.Summary, summary) {
					t.Errorf("summary = %q, want prefix %q", n.Summary, summary)
				}
				wantNext := deferNotWrittenNext(key, "internal/foo.go [medium] unchecked error — reason: below-threshold.")
				if tt.wantKind == shipErrData { // a full directory: deferred_add fails too
					wantNext = tt.wantSugg + " " + wantNext
				}
				if n.Next == nil || n.Next.Instruction != wantNext {
					t.Errorf("next = %+v, want %q", n.Next, wantNext)
				}

				if stateless {
					return
				}
				// The run-scoped write still happened — only the item file was lost.
				if findings, _ := readStateData(t, path)["deferredFindings"].([]any); len(findings) != 1 {
					t.Fatalf("deferredFindings = %v, want 1 entry", findings)
				}
				if id, has := deferredStateEntry(t, path, 0)["deferredId"]; has {
					t.Errorf("deferredFindings[0].deferredId = %v, want absent after a failed item write", id)
				}
			})
		}
	}
}

// TestShipStateDefer_ParallelCallsInOneSecond pins that parallel defer calls in
// one second never share a key: the choice of the key and the write of the item
// are one step.
func TestShipStateDefer_ParallelCallsInOneSecond(t *testing.T) {
	const calls = 8
	dir := t.TempDir()
	now := fixedNow(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	var wg sync.WaitGroup
	for i := range calls {
		wg.Go(func() {
			if _, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: map[string]any{
				"branch": "feat/parallel", "severity": "low", "file": "a.go", "title": fmt.Sprintf("nit %d", i),
			}}, now); err != nil {
				t.Errorf("defer %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	keys := map[string]bool{}
	for _, r := range storedDeferred(t, dir) {
		keys[r.Key] = true
	}
	if len(keys) != calls {
		t.Errorf("keys = %v, want %d different keys", keys, calls)
	}
}

// TestItemNotWritten pins that both texts mask the cause and each value of the
// row, so a token in a finding never reaches the output, and that each value of
// the recovery call is a JSON string on one line.
func TestItemNotWritten(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	warning, next := itemNotWritten(fmt.Errorf("%w: cannot write %s", items.ErrWrite, token), history.DeferredIssue{
		Key: "k " + token, Source: "received-review " + token, Priority: history.PriorityHigh, Description: "first \"quoted\" line\nsecond, detail.id x " + token,
	}, true)
	for name, text := range map[string]string{"warning": warning, "next": next} {
		if strings.Contains(text, token) {
			t.Errorf("%s = %q, want the token masked", name, text)
		}
	}
	if !strings.Contains(warning, items.ErrWrite.Error()) {
		t.Errorf("warning = %q, want the cause", warning)
	}
	for _, want := range []string{`detail.id "k `, `detail.source "received-review `, `detail.priority "high"`, `detail.description "first \"quoted\" line\nsecond, detail.id x `} {
		if !strings.Contains(next, want) {
			t.Errorf("next = %q, want it to contain %q", next, want)
		}
	}
}

// TestShipState_Defer_BothWritesFailNamesBoth pins the error of a defer whose
// item write and ship state write both fail: the message names both failures,
// and the suggestion says nothing was stored, gives the recovery of the item
// directory before the retry, and claims no written item.
func TestShipState_Defer_BothWritesFailNamesBoth(t *testing.T) {
	shipErrSkipAsRoot(t)
	branch := "feat/defer-both-fail"
	dir, path := deferFixture(t, branch)
	blockItemDir(t, dir)
	before := shipErrReadFile(t, path)
	shipErrChmod(t, filepath.Dir(path), 0o555)

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{"branch": branch, "severity": "medium", "file": "a.go", "title": "t"},
	}, fixedNow(time.Now()))
	text, _ := requireShipErr(t, err, shipErrInfra)
	for _, want := range []string{
		"write ship state to",
		"the item file was not written either: items: read failed",
		"This call stored the finding nowhere.",
		"Before the retry: " + itemsAccessRecovery,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("error text = %q, want it to contain %q", text, want)
		}
	}
	if strings.Contains(text, "is written") {
		t.Errorf("error text = %q, must not name a written item", text)
	}
	if !bytes.Equal(before, shipErrReadFile(t, path)) {
		t.Error("state file changed although the write failed")
	}
}

// ---------------------------------------------------------------------------
// defer / deferred_*: item files in .sdlc-v2/items/, store failures
//
// These tests use the real item store on a temp directory, so they pin what
// reaches the disk and not a stub of it.
// ---------------------------------------------------------------------------

// deferOnce runs one defer call and returns its narration.
func deferOnce(t *testing.T, dir, branch, file, title, reason string, now time.Time) ShipStepNarrationOut {
	t.Helper()
	detail := map[string]any{"branch": branch, "severity": "medium", "file": file, "title": title}
	if reason != "" {
		detail["reason"] = reason
	}
	out, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: detail}, fixedNow(now))
	if err != nil {
		t.Fatalf("defer %q: %v", title, err)
	}
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("defer output = %#v, want ShipStepNarrationOut", out)
	}
	return n
}

// storedDeferred lists the open deferred items under root from disk, as rows.
// It fails the test when the store skips a file.
func storedDeferred(t *testing.T, root string) []history.DeferredIssue {
	t.Helper()
	groups, warnings, err := items.List(root, items.KindDeferred)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("list the item files: %v, warnings %v", err, warnings)
	}
	return groupRows(groups)
}

// itemFileNames returns the name of each entry of the item directory of root,
// oldest item first. A missing directory has no names.
func itemFileNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(items.Dir(root))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read the item directory: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// itemFileContents returns the content of each item file of root by its name.
func itemFileContents(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range itemFileNames(t, root) {
		out[name] = string(shipErrReadFile(t, filepath.Join(items.Dir(root), name)))
	}
	return out
}

// blockItemDir puts a regular file at the path of the item directory, so each
// list and each write of the store fails on any platform.
func blockItemDir(t *testing.T, root string) {
	t.Helper()
	writeFile(t, items.Dir(root), "not a directory")
}

// itemStoreDamages lists the states of the item directory that make a write
// fail. wantKind is the error class that each state gives in an action,
// wantSugg is its recovery, and wantCause is a part of the message.
var itemStoreDamages = []struct {
	name       string
	setup      func(t *testing.T, root string)
	wantKind   shipErrKind
	wantSugg   string
	wantCause  string
	skipAsRoot bool
}{
	{
		name:      "read fails",
		setup:     blockItemDir,
		wantKind:  shipErrInfra,
		wantSugg:  itemsAccessRecovery,
		wantCause: "items: read failed",
	},
	{
		name: "write fails",
		setup: func(t *testing.T, root string) {
			if err := os.MkdirAll(items.Dir(root), 0o755); err != nil {
				t.Fatal(err)
			}
			shipErrChmod(t, items.Dir(root), 0o555)
		},
		wantKind:   shipErrInfra,
		wantSugg:   itemsAccessRecovery,
		wantCause:  "items: write failed",
		skipAsRoot: true,
	},
	{
		name:      "directory full",
		setup:     fillItemDir,
		wantKind:  shipErrData,
		wantSugg:  "Close deferred items with /sdlc:deferred or failure log entries with /sdlc:harden --from-learnings, then try again.",
		wantCause: fmt.Sprintf("%d files, the limit is %d", items.MaxFiles, items.MaxFiles),
	},
}

// fillItemDir writes items.MaxFiles failure log entries under root. Both kinds
// count for the limit of the directory.
func fillItemDir(t *testing.T, root string) {
	t.Helper()
	dir := items.Dir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const content = "---\nkind: learning\nkey: k\ncreated: \"2026-01-01T00:00:00Z\"\n---\nx\n"
	for i := range items.MaxFiles {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("20260101T000000Z-%06x.md", i)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestShipStateDefer_NeedsDirectionSameFileAddsRepeat verifies that a second
// needs-direction defer for one file adds a repeat file to the first item, and
// that the first file does not change.
func TestShipStateDefer_NeedsDirectionSameFileAddsRepeat(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-merge")
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	deferOnce(t, dir, "feat/defer-merge", "a.go", "choose A or B", history.ReasonNeedsDirection, now)
	before := itemFileContents(t, dir)
	second := deferOnce(t, dir, "feat/defer-merge", "a.go", "also choose C or D", history.ReasonNeedsDirection, now.Add(time.Minute))

	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1 group", rows)
	}
	id := rows[0].ID
	if rows[0].Repeats != 1 || rows[0].File != "a.go" || rows[0].Reason != history.ReasonNeedsDirection {
		t.Errorf("row = %+v, want a needs-direction item for a.go with 1 repeat", rows[0])
	}
	if want := "choose A or B\n\nalso choose C or D"; rows[0].Description != want {
		t.Errorf("description = %q, want %q", rows[0].Description, want)
	}
	files := itemFileNames(t, dir)
	if len(files) != 2 || files[0] != id+".md" {
		t.Fatalf("item files = %v, want the root %s.md and one repeat", files, id)
	}
	if after := itemFileContents(t, dir)[files[0]]; after != before[files[0]] {
		t.Errorf("root file = %q, want it unchanged: %q", after, before[files[0]])
	}
	// The narration names the item and the new file.
	want := "Deferred finding recorded: also choose C or D. Added to deferred item " + id + " as a repeat. Written to .sdlc-v2/items/" + files[1] + "."
	if second.Summary != want {
		t.Errorf("second summary = %q, want %q", second.Summary, want)
	}
	if second.Next == nil || second.Next.Instruction != "Item file written. Continue the step." {
		t.Errorf("second next = %+v, want the item-written text", second.Next)
	}
	for i := range 2 {
		if got := deferredStateEntry(t, path, i)["deferredId"]; got != id {
			t.Errorf("deferredFindings[%d].deferredId = %v, want the root id %s", i, got, id)
		}
	}
}

// TestShipStateDefer_RepeatedTextNamesTheItemThatHoldsIt verifies that a defer
// with text that an open item holds writes no file and names that item.
func TestShipStateDefer_RepeatedTextNamesTheItemThatHoldsIt(t *testing.T) {
	dir, path := deferFixture(t, "feat/defer-repeat")
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	deferOnce(t, dir, "feat/defer-repeat", "a.go", "choose A or B", history.ReasonNeedsDirection, now)
	before := itemFileContents(t, dir)
	again := deferOnce(t, dir, "feat/defer-repeat", "a.go", "choose A or B", history.ReasonNeedsDirection, now)

	if after := itemFileContents(t, dir); len(before) != 1 || !reflect.DeepEqual(after, before) {
		t.Fatalf("item files = %v, want them unchanged: %v", after, before)
	}
	id := storedDeferred(t, dir)[0].ID
	if want := "Deferred item " + id + " already holds this text. No item file written."; again.Summary != want {
		t.Errorf("summary = %q, want %q", again.Summary, want)
	}
	if again.Next == nil || again.Next.Instruction != "No new text, no file. Continue." {
		t.Errorf("next = %+v, want the no-new-text instruction", again.Next)
	}
	if got := deferredStateEntry(t, path, 1)["deferredId"]; got != id {
		t.Errorf("deferredFindings[1].deferredId = %v, want %s", got, id)
	}
}

// TestShipStateDefer_BelowThresholdSameFileGivesTwoRows verifies that two
// below-threshold defers for one file give two rows.
func TestShipStateDefer_BelowThresholdSameFileGivesTwoRows(t *testing.T) {
	dir, _ := deferFixture(t, "feat/defer-below")
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	deferOnce(t, dir, "feat/defer-below", "a.go", "nit one", history.ReasonBelowThreshold, now)
	deferOnce(t, dir, "feat/defer-below", "a.go", "nit two", "", now) // an omitted reason is below-threshold

	rows := storedDeferred(t, dir)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want 2", rows)
	}
	// Two items of one second sort by the random part of the id.
	slices.SortFunc(rows, func(a, b history.DeferredIssue) int { return strings.Compare(a.Key, b.Key) })
	if rows[0].Description != "nit one" || rows[1].Description != "nit two" || rows[0].ID == rows[1].ID || rows[0].Key == rows[1].Key {
		t.Errorf("rows = %+v, want two separate rows with their own text and id", rows)
	}
}

// deferredAddOnce runs one deferred_add call and returns its output map.
func deferredAddOnce(t *testing.T, root string, detail map[string]any) map[string]any {
	t.Helper()
	out, err := shipState(root, root, ShipStateIn{Action: "deferred_add", Detail: detail}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_add %v: %v", detail, err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("deferred_add output = %#v, want map[string]any", out)
	}
	return m
}

// TestShipStateDeferredAdd_RepeatHoldsOnlyNewLines verifies the three results
// of deferred_add for one key: a new item, a repeat file with only the new
// line, and a call with no new text that writes nothing.
func TestShipStateDeferredAdd_RepeatHoldsOnlyNewLines(t *testing.T) {
	const key = "harden-pending-plan"
	root := t.TempDir()
	add := func(desc string) map[string]any {
		return deferredAddOnce(t, root, map[string]any{"id": key, "description": desc, "source": "harden-pending"})
	}
	// text and file are those of the file that holds the text after the call.
	want := func(got map[string]any, id string, changed bool, repeats int, file, text, next string) {
		t.Helper()
		w := map[string]any{"ok": true, "id": id, "key": key, "changed": changed, "repeats": repeats,
			"file": ".sdlc-v2/items/" + file, "created": got["created"], "source": "harden-pending", "priority": "medium", "description": text,
			"warnings": []string{}, "next": next}
		if created, _ := got["created"].(string); created == "" {
			t.Errorf("output = %v, want created", got)
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("output = %v, want %v", got, w)
		}
	}

	first := add("plan A is pending")
	files := itemFileNames(t, root)
	if len(files) != 1 {
		t.Fatalf("item files = %v, want 1", files)
	}
	id := strings.TrimSuffix(files[0], ".md")
	want(first, id, true, 0, files[0], "plan A is pending", "Item file written. The next commit_apply commits it.")
	rootFile := itemFileContents(t, root)[files[0]]
	for _, line := range []string{"kind: deferred\n", "key: " + key + "\n", "source: harden-pending\n", "priority: medium\n"} {
		if !strings.Contains(rootFile, line) {
			t.Errorf("item file = %q, want the line %q", rootFile, line)
		}
	}

	second := add("plan A is pending\nplan B is pending")
	contents := itemFileContents(t, root)
	repeatFile := ""
	for name := range contents {
		if name != files[0] {
			repeatFile = name
		}
	}
	want(second, id, true, 1, repeatFile, "plan B is pending", "Item file written. The next commit_apply commits it.")
	if len(contents) != 2 || contents[files[0]] != rootFile {
		t.Fatalf("item files = %v, want the unchanged root and one repeat", contents)
	}
	delete(contents, files[0])
	for _, repeat := range contents {
		if !strings.Contains(repeat, "parent: "+id+"\n") || !strings.HasSuffix(repeat, "---\nplan B is pending\n") {
			t.Errorf("repeat file = %q, want parent %s and only the new line", repeat, id)
		}
	}

	want(add("plan A is pending\nplan B is pending"), id, false, 1, files[0], "plan A is pending", "No new text, no file. Continue.")
	if files := itemFileNames(t, root); len(files) != 2 {
		t.Errorf("item files after the repeat call = %v, want 2", files)
	}
}

// TestShipStateDeferredAdd_RefusedInputs verifies that each refused input gives
// a DomainError with its recovery and writes nothing. detail.merge is refused
// with any value.
func TestShipStateDeferredAdd_RefusedInputs(t *testing.T) {
	const mergeSugg = "Remove detail.merge. A repeat with new text always adds a file."
	for name, tt := range map[string]struct {
		extra map[string]any
		want  string
	}{
		"merge true":       {map[string]any{"merge": true}, mergeSugg},
		"merge false":      {map[string]any{"merge": false}, mergeSugg},
		"merge null":       {map[string]any{"merge": nil}, mergeSugg},
		"merge a string":   {map[string]any{"merge": "true"}, mergeSugg},
		"no id":            {map[string]any{"id": ""}, "deferred_add: detail.id is required"},
		"blank id":         {map[string]any{"id": "  "}, "key is empty"},
		"no description":   {map[string]any{"description": ""}, "deferred_add: detail.description is required"},
		"blank text":       {map[string]any{"description": " \n "}, "the body is empty"},
		"id a number":      {map[string]any{"id": float64(7)}, "It is the key that names the item. Nothing was written."},
		"priority a list":  {map[string]any{"priority": []any{"high"}}, "Use one of: high, medium, low. Nothing was written."},
		"source a number":  {map[string]any{"source": float64(7)}, "It names the tool or step that records the item. Nothing was written."},
		"created a number": {map[string]any{"created": float64(7)}, "It is an RFC 3339 time"},
		"unknown priority": {map[string]any{"priority": "urgent"}, "A priority is one of: high, medium, low."},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			detail := map[string]any{"id": "x", "description": "y"}
			maps.Copy(detail, tt.extra)
			_, err := shipState(root, root, ShipStateIn{Action: "deferred_add", Detail: detail}, shipErrNow)
			text, _ := requireShipErr(t, err, shipErrDomain)
			if !strings.Contains(text, tt.want) {
				t.Errorf("error text = %q, want it to contain %q", text, tt.want)
			}
			if files := itemFileNames(t, root); len(files) != 0 {
				t.Errorf("item files after a refused call = %v, want none", files)
			}
		})
	}
}

// TestShipStateDeferredAdd_StoreFailures verifies the error class and the
// recovery of deferred_add for each failure of the item directory.
func TestShipStateDeferredAdd_StoreFailures(t *testing.T) {
	for _, tt := range itemStoreDamages {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skipAsRoot {
				shipErrSkipAsRoot(t)
			}
			root := t.TempDir()
			tt.setup(t, root)

			_, err := shipState(root, root, ShipStateIn{
				Action: "deferred_add",
				Detail: map[string]any{"id": "x", "description": "y"},
			}, shipErrNow)
			text, _ := requireShipErr(t, err, tt.wantKind)
			for _, want := range []string{tt.wantSugg, tt.wantCause} {
				if !strings.Contains(text, want) {
					t.Errorf("error text = %q, want it to contain %q", text, want)
				}
			}
		})
	}
}

// TestItemsError pins the error class and the recovery for each error of the
// item store, that each keeps the cause, and that the message is masked.
func TestItemsError(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	for _, tt := range []struct {
		name     string
		err      error
		wantKind shipErrKind
		wantSugg string
	}{
		{"refused input", items.ErrInvalid, shipErrDomain, fmt.Sprintf("holds at most %d bytes", items.FileMaxBytes)},
		{"full", items.ErrFull, shipErrData, itemsFullRecovery},
		{"read", items.ErrRead, shipErrInfra, itemsAccessRecovery},
		{"write", items.ErrWrite, shipErrInfra, itemsAccessRecovery},
		{"other", errors.New("the file cannot be removed"), shipErrInfra, itemsAccessRecovery},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cause := fmt.Errorf("%w: %s", tt.err, token)
			text, got := requireShipErr(t, itemsError("do it", cause), tt.wantKind)
			if !strings.HasPrefix(text, "do it: "+tt.err.Error()) || !strings.Contains(text, tt.wantSugg) {
				t.Errorf("error text = %q, want %q and %q", text, "do it: "+tt.err.Error(), tt.wantSugg)
			}
			if strings.Contains(text, token) {
				t.Errorf("error text = %q, want the token masked", text)
			}
			if !errors.Is(got, tt.err) {
				t.Errorf("cause = %v, want %v", got, tt.err)
			}
		})
	}
}

// TestShipStateDeferredReaders_StoreFailureSuggestion covers a directory that
// cannot be read: deferred_list, deferred_propose_followups and
// deferred_resolve (by id and by key) give an InfraError with the recovery.
func TestShipStateDeferredReaders_StoreFailureSuggestion(t *testing.T) {
	for name, in := range map[string]ShipStateIn{
		"deferred_list":              {Action: "deferred_list"},
		"deferred_propose_followups": {Action: "deferred_propose_followups"},
		"deferred_resolve by key":    {Action: "deferred_resolve", Detail: map[string]any{"id": "d1"}},
		"deferred_resolve by id":     {Action: "deferred_resolve", Detail: map[string]any{"id": "20260101T000000Z-aaaaaa"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			blockItemDir(t, root)
			_, err := shipState(root, root, in, shipErrNow)
			text, _ := requireShipErr(t, err, shipErrInfra)
			if !strings.Contains(text, itemsAccessRecovery) {
				t.Errorf("error text = %q, want it to contain %q", text, itemsAccessRecovery)
			}
		})
	}
}

// TestShipStateDeferredResolve_WriteFailureSuggestion covers the delete failure
// of deferred_resolve: the item directory is read-only, so the file stays. The
// Suggestion names the recovery of the item store.
func TestShipStateDeferredResolve_WriteFailureSuggestion(t *testing.T) {
	shipErrSkipAsRoot(t)
	root := t.TempDir()
	id, _ := deferredAddOnce(t, root, map[string]any{"id": "d1", "description": "later"})["id"].(string)
	before := itemFileContents(t, root)
	shipErrChmod(t, items.Dir(root), 0o555)

	for _, idOrKey := range []string{"d1", id} {
		_, err := shipState(root, root, ShipStateIn{Action: "deferred_resolve", Detail: map[string]any{"id": idOrKey}}, shipErrNow)
		text, _ := requireShipErr(t, err, shipErrInfra)
		for _, want := range []string{itemsAccessRecovery, id + ".md", "the file cannot be removed"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: error text = %q, want it to contain %q", idOrKey, text, want)
			}
		}
	}
	if after := itemFileContents(t, root); len(after) != 1 || !reflect.DeepEqual(after, before) {
		t.Errorf("item files = %v, want them unchanged: %v", after, before)
	}
}

// deferredResolve runs one deferred_resolve call under root.
func deferredResolve(root, idOrKey string) (map[string]any, error) {
	out, err := shipState(root, root, ShipStateIn{Action: "deferred_resolve", Detail: map[string]any{"id": idOrKey}}, shipErrNow)
	m, _ := out.(map[string]any)
	return m, err
}

// TestShipStateDeferredResolve_DeletesGroup pins the good outcomes: a key, the
// id of the root and the id of a repeat each delete the whole group and leave
// another item as it is, and an item id with no file is closed already.
func TestShipStateDeferredResolve_DeletesGroup(t *testing.T) {
	for _, by := range []string{"key", "root id", "repeat id"} {
		t.Run(by, func(t *testing.T) {
			root := t.TempDir()
			id, _ := deferredAddOnce(t, root, map[string]any{"id": "d1", "description": "one"})["id"].(string)
			deferredAddOnce(t, root, map[string]any{"id": "d1", "description": "two"})
			other, _ := deferredAddOnce(t, root, map[string]any{"id": "d2", "description": "stays"})["id"].(string)
			groups, _, err := items.List(root, items.KindDeferred)
			if err != nil {
				t.Fatal(err)
			}
			in := map[string]string{"key": "d1", "root id": id, "repeat id": items.Find(groups, id)[0].Repeats[0].ID}[by]

			got, err := deferredResolve(root, in)
			want := map[string]any{"ok": true, "id": id, "key": "d1", "deletedFiles": 2, "alreadyClosed": false, "warnings": []string{}, "next": "Item files deleted. The next commit_apply commits the delete."}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("output = %v, %v, want %v", got, err, want)
			}
			if files := itemFileNames(t, root); !slices.Equal(files, []string{other + ".md"}) {
				t.Errorf("item files = %v, want only %s.md", files, other)
			}

			got, err = deferredResolve(root, id)
			want = map[string]any{"ok": true, "id": id, "key": "", "deletedFiles": 0, "alreadyClosed": true, "warnings": []string{},
				"next": "No file has this id, so the item is closed already. If you expected an open item, call deferred_list and compare the id. Continue."}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("repeat by id = %v, %v, want %v", got, err, want)
			}
		})
	}
}

// TestShipStateDeferredResolve_KeyOfTwoItems pins two root items with one key,
// the state after a merge of two branches: the key deletes nothing and the error
// lists both ids, deferred_list by the key gives both, and an id deletes one.
func TestShipStateDeferredResolve_KeyOfTwoItems(t *testing.T) {
	const a, b = "20260101T000000Z-aaaaaa", "20260102T000000Z-bbbbbb"
	root := t.TempDir()
	for _, id := range []string{a, b} {
		writeItemFile(t, root, id, "deferred", "lint-fail", "text of "+id)
	}

	_, err := deferredResolve(root, "lint-fail")
	text, _ := requireShipErr(t, err, shipErrDomain)
	if want := "Call deferred_resolve with one of these item ids: " + a + ", " + b + "."; !strings.Contains(text, want) {
		t.Errorf("error text = %q, want it to contain %q", text, want)
	}
	if files := itemFileNames(t, root); len(files) != 2 {
		t.Fatalf("item files = %v, want both", files)
	}

	out, err := shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: map[string]any{"ids": []any{"lint-fail", a}}}, shipErrNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.(map[string]any)["issues"].([]history.DeferredIssue); len(got) != 2 || got[0].ID != a || got[1].ID != b {
		t.Errorf("issues = %+v, want both items once", got)
	}

	if _, err := deferredResolve(root, a); err != nil {
		t.Fatalf("resolve by id: %v", err)
	}
	if files := itemFileNames(t, root); !slices.Equal(files, []string{b + ".md"}) {
		t.Errorf("item files = %v, want only %s.md", files, b)
	}
}

// TestShipStateDeferredResolve_NamesSkippedFiles pins that a file the store
// cannot read goes to warnings and does not stop the delete of another item.
func TestShipStateDeferredResolve_NamesSkippedFiles(t *testing.T) {
	const bad = "20260101T000000Z-ffffff.md"
	root := t.TempDir()
	writeFile(t, filepath.Join(items.Dir(root), bad), "no header\n")
	deferredAddOnce(t, root, map[string]any{"id": "d1", "description": "one"})

	got, err := deferredResolve(root, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := got["warnings"].([]string); len(w) != 1 || !strings.Contains(w[0], bad) {
		t.Errorf("warnings = %q, want one that names %s", w, bad)
	}
	if files := itemFileNames(t, root); !slices.Equal(files, []string{bad}) {
		t.Errorf("item files = %v, want only %s", files, bad)
	}
}

// writeItemFile writes an item file with the smallest valid header under root.
func writeItemFile(t *testing.T, root, id, kind, key, body string) {
	t.Helper()
	writeFile(t, filepath.Join(items.Dir(root), id+".md"),
		"---\nkind: "+kind+"\nkey: "+key+"\ncreated: \"2026-01-01T00:00:00Z\"\n---\n"+body+"\n")
}

// TestShipStateDeferredResolve_Refused pins the calls that delete nothing: an
// unknown key, the id of a failure log entry, and a file that the store does not
// accept. Each gives its error class and recovery, and the path stays.
func TestShipStateDeferredResolve_Refused(t *testing.T) {
	const id = "20260101T000000Z-aaaaaa"
	const rel = ".sdlc-v2/items/" + id + ".md"
	const header = "Correct the header of " + rel + ", or delete the file."
	for _, tt := range []struct {
		name       string
		setup      func(t *testing.T, root, path string)
		in         string
		wantKind   shipErrKind
		wantSugg   string
		skipAsRoot bool
	}{
		{"unknown key", func(t *testing.T, root, _ string) { writeItemFile(t, root, id, "deferred", "d1", "x") },
			"nope", shipErrDomain, "Call deferred_list and use an id from its result.", false},
		{"key of a failure log entry", func(t *testing.T, root, _ string) { writeItemFile(t, root, id, "learning", "d1", "x") },
			"d1", shipErrDomain, "Call deferred_list and use an id from its result.", false},
		{"id of a failure log entry", func(t *testing.T, root, _ string) { writeItemFile(t, root, id, "learning", "d1", "x") },
			id, shipErrDomain, "This id is a failure log entry. Use learnings_log with action remove.", false},
		{"bad header", func(t *testing.T, _, path string) { writeFile(t, path, "no header\n") },
			id, shipErrData, header, false},
		{"file over the limit", func(t *testing.T, root, _ string) {
			writeItemFile(t, root, id, "deferred", "d1", strings.Repeat("x", items.FileMaxBytes))
		}, id, shipErrData, header, false},
		{"directory", func(t *testing.T, _, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, id, shipErrData, header, false},
		{"symlink", func(t *testing.T, root, path string) {
			target := filepath.Join(root, "target.md")
			writeFile(t, target, "---\nkind: deferred\nkey: d1\ncreated: \"2026-01-01T00:00:00Z\"\n---\nx\n")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}, id, shipErrData, header, false},
		{"no read permission", func(t *testing.T, root, path string) {
			writeItemFile(t, root, id, "deferred", "d1", "x")
			shipErrChmod(t, path, 0)
		}, id, shipErrData, header, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skipAsRoot {
				shipErrSkipAsRoot(t)
			}
			root := t.TempDir()
			path := filepath.Join(items.Dir(root), id+".md")
			tt.setup(t, root, path)
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}

			_, err = deferredResolve(root, tt.in)
			text, _ := requireShipErr(t, err, tt.wantKind)
			if !strings.Contains(text, tt.wantSugg) {
				t.Errorf("error text = %q, want it to contain %q", text, tt.wantSugg)
			}
			after, err := os.Lstat(path)
			if err != nil || after.Mode() != before.Mode() {
				t.Errorf("path after the call = %v, %v, want it unchanged", after, err)
			}
		})
	}
}

// TestShipStateSchema_DeferredFindingsEntry proves the published schema
// accepts exactly what the defer action writes. The handler and
// ship-state.schema.json carry the severity and reason vocabularies
// separately, so this is the test that keeps them in sync: every value
// dimensions.ValidSeverities and history.DeferredReasons() allow must
// validate, and an invalid one must be rejected by the enum — not merely
// filtered out by application code.
func TestShipStateSchema_DeferredFindingsEntry(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	validate := func(t *testing.T, finding map[string]any) error {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps": []any{
				map[string]any{"name": "review", "status": "completed"},
			},
			"deferredFindings": []any{finding},
		})
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("unmarshal doc for schema validation: %v", err)
		}
		return sch.Validate(inst)
	}

	entry := func(overrides map[string]any) map[string]any {
		f := map[string]any{
			"severity": "low", "file": "a.go", "line": float64(7),
			"title": "nit", "reason": history.ReasonBelowThreshold,
		}
		for k, v := range overrides {
			f[k] = v
		}
		return f
	}

	for _, sev := range dimensions.ValidSeverities {
		if err := validate(t, entry(map[string]any{"severity": sev})); err != nil {
			t.Errorf("severity %q: schema rejected a value the defer action accepts: %v", sev, err)
		}
	}
	for _, reason := range history.DeferredReasons() {
		if err := validate(t, entry(map[string]any{"reason": reason})); err != nil {
			t.Errorf("reason %q: schema rejected a value the defer action accepts: %v", reason, err)
		}
	}
	// reason is absent on entries written before the field existed.
	noReason := entry(nil)
	delete(noReason, "reason")
	if err := validate(t, noReason); err != nil {
		t.Errorf("entry without reason: want accepted (pre-existing state files have none), got %v", err)
	}
	if err := validate(t, entry(map[string]any{"line": nil})); err != nil {
		t.Errorf("entry with null line: want accepted, got %v", err)
	}
	// The enums must do the rejecting. "High" is the raw-case value the
	// handler now normalizes before writing.
	if err := validate(t, entry(map[string]any{"severity": "High"})); err == nil {
		t.Error(`severity "High": want schema rejection, got nil`)
	}
	if err := validate(t, entry(map[string]any{"reason": "because-i-said-so"})); err == nil {
		t.Error(`reason "because-i-said-so": want schema rejection, got nil`)
	}
	// defer writes deferredId and healing_record writes fixedInRun.
	if err := validate(t, entry(map[string]any{"deferredId": "review-deferred-x-1", "fixedInRun": true})); err != nil {
		t.Errorf("entry with deferredId and fixedInRun: want accepted, got %v", err)
	}
	if err := validate(t, entry(map[string]any{"fixedInRun": "yes"})); err == nil {
		t.Error(`fixedInRun "yes": want schema rejection, got nil`)
	}
	if err := validate(t, entry(map[string]any{"deferredId": float64(1)})); err == nil {
		t.Error("deferredId 1: want schema rejection, got nil")
	}
}

func TestPriorityFromSeverity(t *testing.T) {
	// "trivial" and "nit" are NOT review severities (dimensions.ValidSeverities
	// is critical|high|medium|low|info) and no producer emits them, so they
	// take the unknown-value default like any other unrecognised string.
	cases := map[string]string{
		"critical": "high", "Critical": "high", "HIGH": "high", " high ": "high",
		"medium": "medium", "low": "low", "info": "low",
		"trivial": "medium", "nit": "medium",
		"": "medium", "banana": "medium",
	}
	for in, want := range cases {
		if got := priorityFromSeverity(in); got != want {
			t.Errorf("priorityFromSeverity(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShipState_Read(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/read")
	shipStateInitFixture(t, dir, "feat/read")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/read"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	data, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	if data["branch"] != "feat/read" {
		t.Errorf("branch = %v, want feat/read", data["branch"])
	}
	if _, ok := data["resumeBriefing"]; ok {
		t.Error("resumeBriefing should be absent on a freshly init'd pipeline — nothing has run yet")
	}
	style, ok := data["style"].(ChatStyle)
	if !ok {
		t.Fatalf("style = %#v, want ChatStyle", data["style"])
	}
	if style.Audience != "functional" {
		t.Errorf("style.audience = %q, want functional", style.Audience)
	}

	// read is a shallow copy: the state file on disk must not gain a
	// "style" key.
	st, findErr := state.Find(dir, "ship", "feat/read")
	if findErr != nil || st == nil {
		t.Fatalf("state.Find: %v", findErr)
	}
	if _, ok := st.Data["style"]; ok {
		t.Error(`state file on disk has a "style" key, want it absent (read must not mutate state)`)
	}
}

func TestShipState_Read_InFlight_FailedStepNeverReportsFailure(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/resume-failed")
	path := shipStateInitFixture(t, dir, "feat/resume-failed")

	// execute crashed/failed mid-step: status "failed", no completedAt.
	setStepStatus(t, path, "execute", "failed", map[string]any{
		"startedAt": "2026-01-01T00:05:00Z",
	})
	setSideEffectEntry(t, path, "execute", "sha", "abcdef1234567890abcdef1234567890abcdef12")

	readNow := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	result, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/resume-failed"},
	}, fixedNow(readNow))
	if err != nil {
		t.Fatalf("read on a failed step must not error, got: %v", err)
	}

	data, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", result)
	}
	briefing, ok := data["resumeBriefing"].(*ShipResumeBriefing)
	if !ok {
		t.Fatalf("resumeBriefing type = %T, want *ShipResumeBriefing", data["resumeBriefing"])
	}
	if !briefing.Resumable {
		t.Error("Resumable = false, want true — a failed step is resumable, not a dead end")
	}
	if briefing.LastStep != "execute" {
		t.Errorf("LastStep = %q, want execute", briefing.LastStep)
	}
	if briefing.LastStepStatus != "failed" {
		t.Errorf("LastStepStatus = %q, want failed", briefing.LastStepStatus)
	}
	if briefing.Timing == nil {
		t.Fatal("Timing should not be nil")
	}
	if briefing.Timing.StepSeconds != 300 {
		t.Errorf("Timing.StepSeconds = %d, want 300 (now - startedAt, no completedAt fallback)", briefing.Timing.StepSeconds)
	}
	if briefing.Timing.IdleSeconds != 300 {
		t.Errorf("Timing.IdleSeconds = %d, want 300 (idle since startedAt, completedAt unset on a failed step)", briefing.Timing.IdleSeconds)
	}
	if briefing.Timing.PipelineSeconds != 600 {
		t.Errorf("Timing.PipelineSeconds = %d, want 600", briefing.Timing.PipelineSeconds)
	}
	if len(briefing.SideEffects) != 1 || !strings.Contains(briefing.SideEffects[0], "abcdef1") || strings.Contains(briefing.SideEffects[0], "abcdef1234567890") {
		t.Errorf("SideEffects = %v, want one entry with the sha shortened to 7 chars", briefing.SideEffects)
	}
	if briefing.Next == nil {
		t.Error("Next should not be nil for an in-flight pipeline")
	}
	if briefing.Summary == "" || briefing.Display == "" {
		t.Error("Summary/Display should be populated")
	}

	// read is a pure read: the step must remain untouched on disk.
	onDisk := readStateData(t, path)
	steps, _ := onDisk["steps"].([]any)
	for _, s := range steps {
		sm, _ := s.(map[string]any)
		if sm["name"] == "execute" && sm["status"] != "failed" {
			t.Error("read must not mutate state — execute step status changed")
		}
	}
}

// A run that cleanup stamped completed is finished, even when one of its
// steps ended "failed" (failed is terminal for the cleanup contract). read
// must not offer to resume it.
func TestShipState_Read_CompletedRunWithFailedStepHasNoBriefing(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/done-failed")
	path := shipStateInitFixture(t, dir, "feat/done-failed")

	for _, s := range readStateData(t, path)["steps"].([]any) {
		name, _ := s.(map[string]any)["name"].(string)
		if name == "execute" {
			setStepStatus(t, path, name, "failed", map[string]any{"startedAt": "2026-01-01T00:05:00Z"})
			continue
		}
		setStepStatus(t, path, name, "skipped", nil)
	}

	now := fixedNow(time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC))
	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup",
		Detail: map[string]any{"branch": "feat/done-failed"},
	}, now); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got := readStateData(t, path)["pipelineStatus"]; got != "completed" {
		t.Fatalf("pipelineStatus = %v, want completed (cleanup should have stamped the run)", got)
	}

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/done-failed"},
	}, now)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	data, _ := out.(map[string]any)
	if b, ok := data["resumeBriefing"]; ok {
		t.Errorf("resumeBriefing = %#v, want absent on a completed run", b)
	}
}

func TestShipState_Read_InFlight_InProgressStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/resume-inprogress")
	path := shipStateInitFixture(t, dir, "feat/resume-inprogress")

	setStepStatus(t, path, "execute", "in_progress", map[string]any{
		"startedAt": "2026-01-01T00:00:30Z",
	})

	readNow := time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)
	result, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/resume-inprogress"},
	}, fixedNow(readNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	data := result.(map[string]any)
	briefing, ok := data["resumeBriefing"].(*ShipResumeBriefing)
	if !ok {
		t.Fatalf("resumeBriefing type = %T, want *ShipResumeBriefing", data["resumeBriefing"])
	}
	if !briefing.Resumable {
		t.Error("Resumable = false, want true")
	}
	if briefing.LastStep != "execute" || briefing.LastStepStatus != "in_progress" {
		t.Errorf("LastStep/LastStepStatus = %q/%q, want execute/in_progress", briefing.LastStep, briefing.LastStepStatus)
	}
	if len(briefing.SideEffects) != 0 {
		t.Errorf("SideEffects = %v, want none recorded", briefing.SideEffects)
	}
}

// TestShipState_Read_ReportData exercises R9: the read action must attach
// report-ready aggregates (ShipReportData) computed server-side, so the
// calling LLM never re-derives step counts/duration/bump provenance from
// raw state. The fixture is seeded directly on disk (rather than through
// ship_prepare) because sources/versionCfg/binaryVersion are only ever
// written by shipPrepare, never by the "init" action shipStateInitFixture
// uses — reportData must work off whatever the state file actually holds.
func TestShipState_Read_ReportData(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/report-data")
	path := shipStateInitFixture(t, dir, "feat/report-data")

	data := readStateData(t, path)
	data["startedAt"] = "2026-01-01T00:00:00Z"
	data["flags"] = map[string]any{"bump": "minor"}
	data["sources"] = map[string]any{"bump": "config (version.preRelease)"}
	data["versionCfg"] = map[string]any{"preRelease": "beta", "preReleasePolicy": "default-rc"}
	data["binaryVersion"] = map[string]any{"pluginVersion": "0.1.1", "commit": "abcdef1", "buildTime": "2026-01-01T00:00:00Z"}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	setStepStatus(t, path, "execute", "completed", map[string]any{
		"startedAt":   "2026-01-01T00:00:00Z",
		"completedAt": "2026-01-01T00:05:00Z",
	})
	setStepStatus(t, path, "commit", "skipped", nil)
	setStepStatus(t, path, "review", "failed", map[string]any{
		"startedAt": "2026-01-01T00:06:00Z",
	})
	// received-review, commit-fixes, pr stay at their scaffolded "pending".

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "decide",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/report-data", "text": "used minor bump"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("decide: %v", err)
	}
	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch":   "feat/report-data",
			"severity": "low",
			"file":     "foo.go",
			"title":    "cleanup later",
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer: %v", err)
	}

	readNow := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	result, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/report-data"},
	}, fixedNow(readNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	out, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", result)
	}
	rd, ok := out["reportData"].(ShipReportData)
	if !ok {
		t.Fatalf("reportData type = %T, want ShipReportData", out["reportData"])
	}

	if rd.Version != "" {
		t.Errorf("Version = %q, want empty (no resolved release version tracked in ship state)", rd.Version)
	}
	if rd.Bump != "minor" {
		t.Errorf("Bump = %q, want minor", rd.Bump)
	}
	if rd.BumpSource != "config (version.preRelease)" {
		t.Errorf("BumpSource = %q, want %q", rd.BumpSource, "config (version.preRelease)")
	}
	if rd.PreRelease != "beta" {
		t.Errorf("PreRelease = %q, want beta", rd.PreRelease)
	}
	if rd.PreReleasePolicy != "default-rc" {
		t.Errorf("PreReleasePolicy = %q, want default-rc", rd.PreReleasePolicy)
	}
	if rd.StepsTotal != 6 {
		t.Errorf("StepsTotal = %d, want 6", rd.StepsTotal)
	}
	if rd.StepsCompleted != 1 {
		t.Errorf("StepsCompleted = %d, want 1", rd.StepsCompleted)
	}
	if rd.StepsSkipped != 1 {
		t.Errorf("StepsSkipped = %d, want 1", rd.StepsSkipped)
	}
	if rd.StepsFailed != 1 {
		t.Errorf("StepsFailed = %d, want 1", rd.StepsFailed)
	}
	if rd.StepsPending != 3 {
		t.Errorf("StepsPending = %d, want 3 (received-review, commit-fixes, pr)", rd.StepsPending)
	}
	if rd.Duration != "10m 00s" {
		t.Errorf("Duration = %q, want %q (startedAt to read's now, no pipelineCompletedAt)", rd.Duration, "10m 00s")
	}
	if len(rd.Decisions) != 1 || rd.Decisions[0] != "execute: used minor bump" {
		t.Errorf("Decisions = %v, want [\"execute: used minor bump\"]", rd.Decisions)
	}
	if rd.DeferredFindings != 1 {
		t.Errorf("DeferredFindings = %d, want 1", rd.DeferredFindings)
	}
	wantBinary := map[string]string{"pluginVersion": "0.1.1", "commit": "abcdef1", "buildTime": "2026-01-01T00:00:00Z"}
	if !reflect.DeepEqual(rd.BinaryVersion, wantBinary) {
		t.Errorf("BinaryVersion = %v, want %v", rd.BinaryVersion, wantBinary)
	}

	// read must remain a pure read: reportData is derived, never persisted.
	onDisk := readStateData(t, path)
	if _, ok := onDisk["reportData"]; ok {
		t.Error("reportData must not be persisted to the state file")
	}
}

// ---------------------------------------------------------------------------
// cleanup
// ---------------------------------------------------------------------------

func TestShipState_Cleanup_NoStateFile(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-none")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup",
		Detail: map[string]any{"branch": "feat/cleanup-none"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if m, ok := out.(map[string]any); !ok || len(m) != 0 {
		t.Errorf("output = %#v, want an empty map", out)
	}
}

func TestShipState_Cleanup_ValidTerminalStampsCompleted(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-ok")
	path := shipStateInitFixture(t, dir, "feat/cleanup-ok")

	terminalStatus := map[string]string{
		"execute": "completed", "commit": "completed", "review": "completed",
		"received-review": "skipped", "commit-fixes": "skipped",
		"version": "completed", "pr": "completed",
	}
	for name, status := range terminalStatus {
		setStepStatus(t, path, name, status, map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	fixedTime := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup",
		Detail: map[string]any{"branch": "feat/cleanup-ok"},
	}, fixedNow(fixedTime))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok || m["valid"] != true || m["cleaned"] != true {
		t.Errorf("output = %#v, want {valid:true cleaned:true, ...}", out)
	}
	wantCompletedAt := fixedTime.UTC().Format(time.RFC3339)
	if m["pipelineStatus"] != "completed" || m["pipelineCompletedAt"] != wantCompletedAt {
		t.Errorf("output pipelineStatus/pipelineCompletedAt = %v/%v, want completed/%s", m["pipelineStatus"], m["pipelineCompletedAt"], wantCompletedAt)
	}

	// The state file must be preserved (stamped terminal), never deleted —
	// so /harden and other later readers can still find it.
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("state file %s should be preserved (stamped, not deleted): %v", path, statErr)
	}
	st, findErr := state.Find(dir, "ship", "feat/cleanup-ok")
	if findErr != nil || st == nil {
		t.Fatalf("state should still be findable after cleanup, findErr=%v st=%v", findErr, st)
	}
	if st.Data["pipelineStatus"] != "completed" {
		t.Errorf("persisted pipelineStatus = %v, want completed", st.Data["pipelineStatus"])
	}
	if st.Data["pipelineCompletedAt"] != wantCompletedAt {
		t.Errorf("persisted pipelineCompletedAt = %v, want %s", st.Data["pipelineCompletedAt"], wantCompletedAt)
	}
}

func TestShipState_Cleanup_ViolationPreservesFile(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-violation")
	path := shipStateInitFixture(t, dir, "feat/cleanup-violation")
	// Fresh scaffold: every step is a non-conditional "pending" — a contract
	// violation by construction (received-review/commit-fixes are the only
	// steps with a condition key, and those are still pending too, but
	// execute/commit/review/version/pr are bare pending and must violate).

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup",
		Detail: map[string]any{"branch": "feat/cleanup-violation"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("cleanup on a fresh (all-pending) pipeline: want a contract-violation error, got nil")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("state file %s should have been preserved on violation: %v", path, statErr)
	}
}

// ---------------------------------------------------------------------------
// cleanup-pipeline
// ---------------------------------------------------------------------------

func TestShipState_CleanupPipeline_Force(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-pipeline-force")
	path := shipStateInitFixture(t, dir, "feat/cleanup-pipeline-force")
	// Leave the pipeline mid-flight (a violation state) — force must bypass
	// the contract check entirely and still reach the GC sweep.

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-force", "force": true},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("cleanup-pipeline force: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	gc, ok := m["gc"].(map[string]any)
	if !ok {
		t.Fatalf("gc = %#v, want map[string]any", m["gc"])
	}
	if _, hasCommit := gc["commit"]; !hasCommit {
		t.Error("gc report missing 'commit' bucket on the force path")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("force must not delete the in-flight state file: %v", statErr)
	}
}

// TestShipState_CleanupPipeline_ValidTerminalStampsThenRunsGC proves the
// non-force success path stamps pipelineStatus/pipelineCompletedAt via
// state.Write (never deletes the file) and still reaches the GC sweep
// afterward, same as the force and no-state-file paths.
func TestShipState_CleanupPipeline_ValidTerminalStampsThenRunsGC(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-pipeline-ok")
	path := shipStateInitFixture(t, dir, "feat/cleanup-pipeline-ok")

	terminalStatus := map[string]string{
		"execute": "completed", "commit": "completed", "review": "completed",
		"received-review": "skipped", "commit-fixes": "skipped",
		"version": "completed", "pr": "completed",
	}
	for name, status := range terminalStatus {
		setStepStatus(t, path, name, status, map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	fixedTime := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-ok"},
	}, fixedNow(fixedTime))
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	currentRun, ok := m["currentRun"].(map[string]any)
	if !ok {
		t.Fatalf("currentRun = %#v, want map[string]any", m["currentRun"])
	}
	wantCompletedAt := fixedTime.UTC().Format(time.RFC3339)
	if currentRun["cleaned"] != true || currentRun["pipelineStatus"] != "completed" || currentRun["pipelineCompletedAt"] != wantCompletedAt {
		t.Errorf("currentRun = %#v, want cleaned:true pipelineStatus:completed pipelineCompletedAt:%s", currentRun, wantCompletedAt)
	}
	gc, ok := m["gc"].(map[string]any)
	if !ok {
		t.Fatalf("gc = %#v, want map[string]any", m["gc"])
	}
	if _, hasCommit := gc["commit"]; !hasCommit {
		t.Error("gc report missing 'commit' bucket on the valid-terminal path")
	}

	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("state file %s should be preserved (stamped, not deleted): %v", path, statErr)
	}
	st, findErr := state.Find(dir, "ship", "feat/cleanup-pipeline-ok")
	if findErr != nil || st == nil {
		t.Fatalf("state should still be findable after cleanup-pipeline, findErr=%v st=%v", findErr, st)
	}
	if st.Data["pipelineStatus"] != "completed" {
		t.Errorf("persisted pipelineStatus = %v, want completed", st.Data["pipelineStatus"])
	}

	// No issues[] on this fixture — issueSummary must be entirely absent.
	if _, present := m["issueSummary"]; present {
		t.Errorf("issueSummary = %#v, want key absent when issues[] is empty", m["issueSummary"])
	}
}

// cleanupOpenspecFixture builds a ship state on its own branch with every step
// terminal and flags.openspecChange set to change (no flags when empty). It
// returns the project dir, the state file path and the branch.
func cleanupOpenspecFixture(t *testing.T, name, change string) (dir, path, branch string) {
	t.Helper()
	dir = t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch = "feat/cleanup-openspec-" + name
	checkoutBranch(t, dir, branch)
	path = shipStateInitFixture(t, dir, branch)
	for _, step := range []string{"execute", "commit", "review", "received-review", "commit-fixes", "version", "pr"} {
		setStepStatus(t, path, step, "skipped", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}
	if change != "" {
		data := readStateData(t, path)
		data["flags"] = map[string]any{"openspecChange": change}
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return dir, path, branch
}

func cleanupOpenspecRun(t *testing.T, dir, branch string) map[string]any {
	t.Helper()
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	return m
}

func cleanupOpenspecDecisions(t *testing.T, path string) []any {
	t.Helper()
	d, _ := readStateData(t, path)["decisions"].([]any)
	return d
}

// A named change still in openspec/changes/<c>/ returns stillActive true and
// adds one decision entry in the same write as the stamp.
func TestShipStateCleanupPipelineOpenspec_StillActive(t *testing.T) {
	dir, path, branch := cleanupOpenspecFixture(t, "active", "my-change")
	if err := os.MkdirAll(filepath.Join(dir, "openspec", "changes", "my-change"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := cleanupOpenspecRun(t, dir, branch)

	got, ok := m["openspec"].(map[string]any)
	if !ok {
		t.Fatalf("openspec = %#v, want map", m["openspec"])
	}
	want := map[string]any{"change": "my-change", "stillActive": true, "path": "openspec/changes/my-change/"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("openspec = %#v, want %#v", got, want)
	}
	if _, has := m["warnings"]; has {
		t.Errorf("warnings = %#v, want key absent", m["warnings"])
	}
	decisions := cleanupOpenspecDecisions(t, path)
	if len(decisions) != 1 {
		t.Fatalf("decisions = %#v, want 1 entry", decisions)
	}
	wantDecision := map[string]any{
		"step":     "archive-openspec",
		"decision": "OpenSpec change my-change is still active in openspec/changes/my-change/. Archive it with openspec archive my-change.",
		"at":       "2026-03-01T00:00:00Z",
	}
	if !reflect.DeepEqual(decisions[0], wantDecision) {
		t.Errorf("decision = %#v, want %#v", decisions[0], wantDecision)
	}
	if status := readStateData(t, path)["pipelineStatus"]; status != "completed" {
		t.Errorf("pipelineStatus = %v, want completed (decision shares the stamp write)", status)
	}
}

// An archived change returns stillActive false and adds no decision.
func TestShipStateCleanupPipelineOpenspec_Archived(t *testing.T) {
	dir, path, branch := cleanupOpenspecFixture(t, "archived", "my-change")
	if err := os.MkdirAll(filepath.Join(dir, "openspec", "changes", "archive", "2026-03-01-my-change"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := cleanupOpenspecRun(t, dir, branch)

	got, ok := m["openspec"].(map[string]any)
	if !ok {
		t.Fatalf("openspec = %#v, want map", m["openspec"])
	}
	if got["stillActive"] != false || got["change"] != "my-change" {
		t.Errorf("openspec = %#v, want change my-change and stillActive false", got)
	}
	if d := cleanupOpenspecDecisions(t, path); len(d) != 0 {
		t.Errorf("decisions = %#v, want none", d)
	}
}

// No named change returns no openspec key.
func TestShipStateCleanupPipelineOpenspec_NoChange(t *testing.T) {
	dir, path, branch := cleanupOpenspecFixture(t, "none", "")
	m := cleanupOpenspecRun(t, dir, branch)

	if _, has := m["openspec"]; has {
		t.Errorf("openspec = %#v, want key absent", m["openspec"])
	}
	if _, has := m["warnings"]; has {
		t.Errorf("warnings = %#v, want key absent", m["warnings"])
	}
	if d := cleanupOpenspecDecisions(t, path); len(d) != 0 {
		t.Errorf("decisions = %#v, want none", d)
	}
}

// A stat error adds a warning and never fails the call.
func TestShipStateCleanupPipelineOpenspec_StatError(t *testing.T) {
	dir, path, branch := cleanupOpenspecFixture(t, "staterr", "my-change")
	orig := shipOpenspecStatFunc
	shipOpenspecStatFunc = func(string) (os.FileInfo, error) { return nil, errors.New("boom") }
	t.Cleanup(func() { shipOpenspecStatFunc = orig })

	m := cleanupOpenspecRun(t, dir, branch)

	if _, has := m["openspec"]; has {
		t.Errorf("openspec = %#v, want key absent on a stat error", m["openspec"])
	}
	warnings, _ := m["warnings"].([]string)
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "OpenSpec report skipped: ") || !strings.Contains(warnings[0], "boom") {
		t.Errorf("warnings = %#v, want one OpenSpec report skipped line holding the error", m["warnings"])
	}
	if d := cleanupOpenspecDecisions(t, path); len(d) != 0 {
		t.Errorf("decisions = %#v, want none", d)
	}
	if status := readStateData(t, path)["pipelineStatus"]; status != "completed" {
		t.Errorf("pipelineStatus = %v, want completed", status)
	}
}

// An invalid change name adds a warning and no stat runs.
func TestShipStateCleanupPipelineOpenspec_InvalidName(t *testing.T) {
	dir, path, branch := cleanupOpenspecFixture(t, "badname", "../escape")
	called := false
	orig := shipOpenspecStatFunc
	shipOpenspecStatFunc = func(string) (os.FileInfo, error) { called = true; return nil, errors.New("must not run") }
	t.Cleanup(func() { shipOpenspecStatFunc = orig })

	m := cleanupOpenspecRun(t, dir, branch)

	if called {
		t.Error("shipOpenspecStatFunc ran for an invalid change name")
	}
	if _, has := m["openspec"]; has {
		t.Errorf("openspec = %#v, want key absent", m["openspec"])
	}
	warnings, _ := m["warnings"].([]string)
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "OpenSpec report skipped: ") {
		t.Errorf("warnings = %#v, want one OpenSpec report skipped line", m["warnings"])
	}
	if d := cleanupOpenspecDecisions(t, path); len(d) != 0 {
		t.Errorf("decisions = %#v, want none", d)
	}
}

// TestShipState_CleanupPipeline_IssueSummary proves the pipeline-completion
// action attaches a grouped issueSummary (with hardenSuggestion, since "fail"
// records an error-severity issue) when issues[] is non-empty on the stamped
// success path. "failed" is itself a terminal status, so failing one step
// satisfies shipValidatePipelineContract without any extra fixture seeding.
func TestShipState_CleanupPipeline_IssueSummary(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-pipeline-issues")
	path := shipStateInitFixture(t, dir, "feat/cleanup-pipeline-issues")

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "fail",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-issues", "error": "wave 2 crashed"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("fail: %v", err)
	}

	terminalStatus := map[string]string{
		"commit": "completed", "review": "completed",
		"received-review": "skipped", "commit-fixes": "skipped",
		"version": "completed", "pr": "completed",
	}
	for name, status := range terminalStatus {
		setStepStatus(t, path, name, status, map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	fixedTime := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-issues"},
	}, fixedNow(fixedTime))
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	m := out.(map[string]any)

	is, ok := m["issueSummary"].(*IssueSummary)
	if !ok {
		t.Fatalf("issueSummary = %#v (%T), want *IssueSummary", m["issueSummary"], m["issueSummary"])
	}
	if is.Total != 1 {
		t.Errorf("issueSummary.Total = %d, want 1", is.Total)
	}
	if is.ByCategory["ship-fail"] != 1 {
		t.Errorf("issueSummary.ByCategory = %#v, want {ship-fail:1}", is.ByCategory)
	}
	wantSuggestion := "Run /harden --failure-text 'Step execute failed' to strengthen guardrails."
	if is.HardenSuggestion != wantSuggestion {
		t.Errorf("issueSummary.HardenSuggestion = %q, want %q", is.HardenSuggestion, wantSuggestion)
	}
}

func TestShipState_CleanupPipeline_NoStateFileStillRunsGC(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-pipeline-nostate")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-nostate"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	m := out.(map[string]any)
	gc, ok := m["gc"].(map[string]any)
	if !ok {
		t.Fatalf("gc = %#v, want map[string]any", m["gc"])
	}
	if _, hasCommit := gc["commit"]; !hasCommit {
		t.Error("gc report missing 'commit' bucket on the no-state-file path")
	}
}

func TestShipState_CleanupPipeline_ViolationBlocksBeforeGC(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/cleanup-pipeline-violation")
	shipStateInitFixture(t, dir, "feat/cleanup-pipeline-violation")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "cleanup-pipeline",
		Detail: map[string]any{"branch": "feat/cleanup-pipeline-violation"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("cleanup-pipeline on a fresh (all-pending) pipeline: want a contract-violation error, got nil")
	}
}

// planRunCleanupFixture is one cleanup-pipeline plan-run deletion fixture on
// disk: a ship state, a plan run with a populated .evidence directory, and
// (optionally) an execute state whose planPath links the plan run.
type planRunCleanupFixture struct {
	dir, branch, planRunPath, evidenceDir, runID string
}

// newPlanRunCleanupFixture builds the fixture. terminal stamps every ship
// step terminal (so cleanup-pipeline stamps instead of failing the
// contract); execPlanPath is the execute state's planPath ("" = no execute
// state at all; the linked plan file is <dir>/plans/feature.md).
func newPlanRunCleanupFixture(t *testing.T, branch string, terminal bool, execPlanPath func(dir string) string) planRunCleanupFixture {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	shipPath := shipStateInitFixture(t, dir, branch)
	if terminal {
		for name, status := range map[string]string{
			"execute": "completed", "commit": "completed", "review": "completed",
			"received-review": "skipped", "commit-fixes": "skipped",
			"version": "completed", "pr": "completed",
		} {
			setStepStatus(t, shipPath, name, status, map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
		}
	}

	planFile := filepath.Join(dir, "plans", "feature.md")
	planSt, err := state.Init(dir, "plan", branch, "")
	if err != nil {
		t.Fatalf("init plan run: %v", err)
	}
	planSt.Data["planFilePath"] = planFile
	if err := state.Write(planSt); err != nil {
		t.Fatalf("write plan run: %v", err)
	}
	runID := state.RunID(planSt)
	evidenceDir := state.EvidenceDir(dir, runID)
	writeFile(t, filepath.Join(evidenceDir, "critique.md"), "evidence")

	if execPlanPath != nil {
		createExecState(t, dir, branch, map[string]any{"branch": branch, "planPath": execPlanPath(dir)})
	}
	return planRunCleanupFixture{dir: dir, branch: branch, planRunPath: planSt.Path, evidenceDir: evidenceDir, runID: runID}
}

// linkedPlanFile is the execPlanPath that links the fixture's plan run.
func linkedPlanFile(dir string) string { return filepath.Join(dir, "plans", "feature.md") }

// writeShipReport writes this ship run's report through the real report
// action and returns its path.
func (f planRunCleanupFixture) writeShipReport(t *testing.T, format string) string {
	t.Helper()
	out, err := shipState(f.dir, f.dir, ShipStateIn{
		Action: "report",
		Detail: map[string]any{"branch": f.branch, "write": true, "format": format},
	}, fixedNow(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("report write: %v", err)
	}
	rep, ok := out.(ShipRunReportWrittenOut)
	if !ok || !rep.Written || rep.Path == "" {
		t.Fatalf("report output = %#v, want a written report with a path", out)
	}
	return rep.Path
}

func (f planRunCleanupFixture) cleanupPipeline(t *testing.T, detail map[string]any) (ShipPlanRunCleanup, error) {
	t.Helper()
	d := map[string]any{"branch": f.branch}
	for k, v := range detail {
		d[k] = v
	}
	out, err := shipState(f.dir, f.dir, ShipStateIn{Action: "cleanup-pipeline", Detail: d},
		fixedNow(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		return ShipPlanRunCleanup{}, err
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	pr, ok := m["planRun"].(ShipPlanRunCleanup)
	if !ok {
		t.Fatalf("planRun = %#v (%T), want ShipPlanRunCleanup", m["planRun"], m["planRun"])
	}
	return pr, nil
}

func (f planRunCleanupFixture) assertKept(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(f.planRunPath); err != nil {
		t.Errorf("plan run file %s must be kept: %v", f.planRunPath, err)
	}
	if _, err := os.Stat(filepath.Join(f.evidenceDir, "critique.md")); err != nil {
		t.Errorf("evidence dir %s must be kept: %v", f.evidenceDir, err)
	}
}

func (f planRunCleanupFixture) assertDeleted(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(f.planRunPath); !os.IsNotExist(err) {
		t.Errorf("plan run file %s must be deleted, stat err = %v", f.planRunPath, err)
	}
	if _, err := os.Stat(f.evidenceDir); !os.IsNotExist(err) {
		t.Errorf("evidence dir %s must be deleted, stat err = %v", f.evidenceDir, err)
	}
}

// TestCleanupPipelineDeletesReportedPlanRun covers cleanup-pipeline's
// plan-run deletion step: it runs only after the stamp, only for the plan
// run linked through the execute state, and only once the ship report for
// this ship run is on disk. force and contract violations delete nothing.
func TestCleanupPipelineDeletesReportedPlanRun(t *testing.T) {
	for _, format := range []string{"md", "json"} {
		t.Run("report written ("+format+") deletes plan run and evidence", func(t *testing.T) {
			f := newPlanRunCleanupFixture(t, "feat/planrun-reported-"+format, true, linkedPlanFile)
			reportPath := f.writeShipReport(t, format)
			if want := "ship-20260101T000000-report." + format; filepath.Base(reportPath) != want {
				t.Fatalf("report file = %s, want %s", filepath.Base(reportPath), want)
			}

			pr, err := f.cleanupPipeline(t, nil)
			if err != nil {
				t.Fatalf("cleanup-pipeline: %v", err)
			}
			want := ShipPlanRunCleanup{Deleted: true, RunID: f.runID, ExploreSummaryCount: intPtr(0), ReviewRoundsCount: intPtr(0)}
			if !reflect.DeepEqual(pr, want) {
				t.Errorf("planRun = %#v, want %#v", pr, want)
			}
			f.assertDeleted(t)
			if _, err := os.Stat(reportPath); err != nil {
				t.Errorf("report %s must survive cleanup-pipeline: %v", reportPath, err)
			}
			st, _ := state.Find(f.dir, "ship", f.branch)
			if st == nil || st.Data["pipelineStatus"] != "completed" {
				t.Errorf("ship state must be stamped completed, got %#v", st)
			}
		})
	}

	t.Run("report not written keeps plan run", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-noreport", true, linkedPlanFile)

		pr, err := f.cleanupPipeline(t, nil)
		if err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if want := (ShipPlanRunCleanup{Reason: "report not written"}); !reflect.DeepEqual(pr, want) {
			t.Errorf("planRun = %#v, want %#v", pr, want)
		}
		f.assertKept(t)
	})

	t.Run("no execute state is no linked plan run", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-noexec", true, nil)
		f.writeShipReport(t, "md")

		pr, err := f.cleanupPipeline(t, nil)
		if err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if want := (ShipPlanRunCleanup{Reason: "no linked plan run"}); !reflect.DeepEqual(pr, want) {
			t.Errorf("planRun = %#v, want %#v", pr, want)
		}
		f.assertKept(t)
	})

	t.Run("execute planPath matching no plan run is no linked plan run", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-unlinked", true, func(dir string) string {
			return filepath.Join(dir, "plans", "other.md")
		})
		f.writeShipReport(t, "md")

		pr, err := f.cleanupPipeline(t, nil)
		if err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if want := (ShipPlanRunCleanup{Reason: "no linked plan run"}); !reflect.DeepEqual(pr, want) {
			t.Errorf("planRun = %#v, want %#v", pr, want)
		}
		f.assertKept(t)
	})

	t.Run("force does not bypass the gate and deletes nothing", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-force", true, linkedPlanFile)
		f.writeShipReport(t, "md")

		pr, err := f.cleanupPipeline(t, map[string]any{"force": true})
		if err != nil {
			t.Fatalf("cleanup-pipeline force: %v", err)
		}
		if want := (ShipPlanRunCleanup{Reason: "run not stamped"}); !reflect.DeepEqual(pr, want) {
			t.Errorf("planRun = %#v, want %#v", pr, want)
		}
		f.assertKept(t)
	})

	t.Run("contract violation deletes nothing", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-violation", false, linkedPlanFile)
		f.writeShipReport(t, "md")

		if _, err := f.cleanupPipeline(t, nil); err == nil {
			t.Fatal("cleanup-pipeline on an all-pending pipeline: want a contract-violation error, got nil")
		}
		f.assertKept(t)
	})

	t.Run("ship state without startedAt deletes nothing", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/planrun-nostart", true, linkedPlanFile)
		// A report named with the "wave-0" fallback id must not count.
		writeFile(t, filepath.Join(f.dir, paths.DataDir, "reports", "ship-wave-0-report.md"), "report")
		st, err := state.Find(f.dir, "ship", f.branch)
		if err != nil || st == nil {
			t.Fatalf("find ship state: st=%v err=%v", st, err)
		}
		delete(st.Data, "startedAt")
		if err := state.Write(st); err != nil {
			t.Fatalf("write ship state: %v", err)
		}

		pr, err := f.cleanupPipeline(t, nil)
		if err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if want := (ShipPlanRunCleanup{Reason: "report not written"}); !reflect.DeepEqual(pr, want) {
			t.Errorf("planRun = %#v, want %#v", pr, want)
		}
		f.assertKept(t)
	})
}

// ---------------------------------------------------------------------------
// cleanup-pipeline: explorer summary copy before the plan-run delete
// ---------------------------------------------------------------------------

// useShipExploreSummary replaces shipExploreSummaryFunc for one test and
// restores it afterwards.
func useShipExploreSummary(t *testing.T, fn func(root, runID string) ([]ExploreSummaryEntry, error)) {
	t.Helper()
	prev := shipExploreSummaryFunc
	shipExploreSummaryFunc = fn
	t.Cleanup(func() { shipExploreSummaryFunc = prev })
}

// useShipRemoveEvidence replaces shipRemoveEvidenceFunc for one test and
// restores it afterwards.
func useShipRemoveEvidence(t *testing.T, fn func(path string) error) {
	t.Helper()
	prev := shipRemoveEvidenceFunc
	shipRemoveEvidenceFunc = fn
	t.Cleanup(func() { shipRemoveEvidenceFunc = prev })
}

// writeExplorer writes one explorer evidence file with n findings into the
// fixture's evidence folder.
func (f planRunCleanupFixture) writeExplorer(t *testing.T, name, status string, n int) {
	t.Helper()
	id := exploreWriterPrefix + name
	evidenceWriteRaw(t, f.dir, f.runID, id, evidenceWriterFile{
		WriterID: id, Status: status, Items: exploreSummaryItems(n),
	})
}

// shipStateOnDisk reads the ship state file of the fixture's branch.
func (f planRunCleanupFixture) shipStateOnDisk(t *testing.T) map[string]any {
	t.Helper()
	st, err := state.Find(f.dir, "ship", f.branch)
	if err != nil || st == nil {
		t.Fatalf("find ship state: st=%v err=%v", st, err)
	}
	return st.Data
}

// wantExploreEntry is one planExploreSummary entry as the state file stores
// it after a JSON round trip: numbers are float64 and lists are []any. The
// finding texts come from exploreSummaryItems.
func wantExploreEntry(name, status string, total, top int) map[string]any {
	items := make([]any, top)
	for i := range items {
		items[i] = map[string]any{
			"summary": fmt.Sprintf("finding %d", i+1),
			"ref":     fmt.Sprintf("pkg/file.go:%d", i+1),
		}
	}
	return map[string]any{"name": name, "status": status, "total": float64(total), "top": items}
}

// shipStateSchemaValidator compiles ship-state.schema.json and returns a
// function that validates one state document against it.
func shipStateSchemaValidator(t *testing.T) func(doc map[string]any) error {
	t.Helper()
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	return func(doc map[string]any) error {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("unmarshal doc for schema validation: %v", err)
		}
		return sch.Validate(inst)
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_StoredBeforeDelete covers the
// copy: after cleanup deletes the plan run, the ship state file holds the
// summary in the ExploreSummaryEntry shape, and the file validates against
// the schema.
func TestShipState_CleanupPipeline_ExploreSummary_StoredBeforeDelete(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-stored", true, linkedPlanFile)
	f.writeExplorer(t, "zeta", "running", 1)
	f.writeExplorer(t, "auth-flow", "done", 7)
	f.writeShipReport(t, "md")

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if want := (ShipPlanRunCleanup{Deleted: true, RunID: f.runID, ExploreSummaryCount: intPtr(2), ReviewRoundsCount: intPtr(0)}); !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertDeleted(t)

	data := f.shipStateOnDisk(t)
	want := []any{
		wantExploreEntry("auth-flow", "done", 7, 5),
		wantExploreEntry("zeta", "running", 1, 1),
	}
	if got := data[shipPlanExploreSummaryKey]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("stored planExploreSummary = %#v, want %#v", got, want)
	}
	if data["pipelineStatus"] != "completed" {
		t.Errorf("pipelineStatus = %v, want completed", data["pipelineStatus"])
	}
	if err := shipStateSchemaValidator(t)(data); err != nil {
		t.Errorf("ship state written by cleanup-pipeline: schema rejected it: %v", err)
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_WriteComesBeforeDelete pins
// the order: when the ship state write runs, the evidence folder and the
// plan state file still exist, and the summary is already in the state.
func TestShipState_CleanupPipeline_ExploreSummary_WriteComesBeforeDelete(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-order", true, linkedPlanFile)
	f.writeExplorer(t, "auth-flow", "done", 2)
	f.writeShipReport(t, "md")

	var calls int
	var evidenceExisted, planRunExisted, summarySet bool
	useShipStateWrite(t, func(st *state.State) error {
		calls++
		_, evErr := os.Stat(f.evidenceDir)
		_, prErr := os.Stat(f.planRunPath)
		evidenceExisted, planRunExisted = evErr == nil, prErr == nil
		_, summarySet = st.Data[shipPlanExploreSummaryKey]
		return state.Write(st)
	})

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if !pr.Deleted {
		t.Fatalf("planRun = %#v, want Deleted", pr)
	}
	if calls != 1 {
		t.Fatalf("shipStateWriteFunc calls = %d, want 1", calls)
	}
	if !evidenceExisted || !planRunExisted {
		t.Errorf("at the ship state write: evidence dir exists = %v, plan run file exists = %v, want both true", evidenceExisted, planRunExisted)
	}
	if !summarySet {
		t.Error("the ship state must hold planExploreSummary when it is written")
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_NoExplorersStoresEmptyList
// covers a plan run with no explorer files: the key is stored as [], never
// null and never absent.
func TestShipState_CleanupPipeline_ExploreSummary_NoExplorersStoresEmptyList(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-empty", true, linkedPlanFile)
	f.writeShipReport(t, "md")

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if !pr.Deleted {
		t.Fatalf("planRun = %#v, want Deleted", pr)
	}
	data := f.shipStateOnDisk(t)
	got, present := data[shipPlanExploreSummaryKey]
	list, isList := got.([]any)
	if !present || !isList || len(list) != 0 {
		t.Errorf("stored planExploreSummary = %#v (present=%v), want an empty []", got, present)
	}
	if err := shipStateSchemaValidator(t)(data); err != nil {
		t.Errorf("ship state with an empty summary: schema rejected it: %v", err)
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_ReadFailsKeepsPlanRun covers
// the first failure point: the summary read fails. Nothing is deleted, the
// ship state holds no summary, and the stamp from before stays.
func TestShipState_CleanupPipeline_ExploreSummary_ReadFailsKeepsPlanRun(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-readfail", true, linkedPlanFile)
	f.writeShipReport(t, "md")

	useShipExploreSummary(t, func(string, string) ([]ExploreSummaryEntry, error) {
		return nil, errors.New("evidence unreadable")
	})
	writes := 0
	useShipStateWrite(t, func(st *state.State) error {
		writes++
		return state.Write(st)
	})

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	want := ShipPlanRunCleanup{Reason: "explorer summary and review rounds not saved: evidence unreadable. Fix the cause and call cleanup-pipeline again."}
	if !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertKept(t)
	if writes != 0 {
		t.Errorf("shipStateWriteFunc calls = %d, want 0 after a failed summary read", writes)
	}
	data := f.shipStateOnDisk(t)
	if _, present := data[shipPlanExploreSummaryKey]; present {
		t.Errorf("planExploreSummary must be absent after a failed read, got %#v", data[shipPlanExploreSummaryKey])
	}
	if data["pipelineStatus"] != "completed" {
		t.Errorf("pipelineStatus = %v, want completed (the stamp is written before the copy)", data["pipelineStatus"])
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_WriteFailsKeepsPlanRun covers
// the second failure point: the ship state write fails. Nothing is deleted
// and the file on disk holds no summary.
func TestShipState_CleanupPipeline_ExploreSummary_WriteFailsKeepsPlanRun(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-writefail", true, linkedPlanFile)
	f.writeExplorer(t, "auth-flow", "done", 2)
	f.writeShipReport(t, "md")

	useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	want := ShipPlanRunCleanup{Reason: "explorer summary and review rounds not saved: disk full. Fix the cause and call cleanup-pipeline again."}
	if !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertKept(t)
	data := f.shipStateOnDisk(t)
	if _, present := data[shipPlanExploreSummaryKey]; present {
		t.Errorf("planExploreSummary must be absent after a failed write, got %#v", data[shipPlanExploreSummaryKey])
	}
	if data["pipelineStatus"] != "completed" {
		t.Errorf("pipelineStatus = %v, want completed (the stamp is written before the copy)", data["pipelineStatus"])
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_DeleteFailsKeepsSummary covers
// the third failure point: the evidence delete fails after the copy. The
// summary stays in the ship state, the plan run stays, and the reason is the
// remove reason, not the summary reason.
func TestShipState_CleanupPipeline_ExploreSummary_DeleteFailsKeepsSummary(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-deletefail", true, linkedPlanFile)
	f.writeExplorer(t, "auth-flow", "done", 2)
	f.writeShipReport(t, "md")

	useShipRemoveEvidence(t, func(string) error { return errors.New("evidence busy") })

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if want := (ShipPlanRunCleanup{Reason: "remove failed: evidence busy", ExploreSummaryCount: intPtr(1), ReviewRoundsCount: intPtr(0)}); !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertKept(t)
	data := f.shipStateOnDisk(t)
	want := []any{wantExploreEntry("auth-flow", "done", 2, 2)}
	if got := data[shipPlanExploreSummaryKey]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("stored planExploreSummary = %#v, want %#v", got, want)
	}
}

// TestShipState_CleanupPipeline_ExploreSummary_RetryKeepsStoredList seeds the
// state a failed earlier delete leaves: a stored non-empty list, no evidence
// folder, and the plan state file. A new cleanup-pipeline call reads [] from
// the missing folder, and it must not replace the stored list with it.
func TestShipState_CleanupPipeline_ExploreSummary_RetryKeepsStoredList(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-summary-retry", true, linkedPlanFile)
	stored := []any{wantExploreEntry("auth-flow", "done", 2, 2)}
	st, err := state.Find(f.dir, "ship", f.branch)
	if err != nil || st == nil {
		t.Fatalf("find ship state: st=%v err=%v", st, err)
	}
	st.Data[shipPlanExploreSummaryKey] = stored
	if err := state.Write(st); err != nil {
		t.Fatalf("seed ship state: %v", err)
	}
	if err := os.RemoveAll(f.evidenceDir); err != nil {
		t.Fatalf("remove evidence dir: %v", err)
	}
	f.writeShipReport(t, "md")

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if want := (ShipPlanRunCleanup{Deleted: true, RunID: f.runID, ExploreSummaryCount: intPtr(1), ReviewRoundsCount: intPtr(0)}); !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertDeleted(t)
	if got := f.shipStateOnDisk(t)[shipPlanExploreSummaryKey]; !reflect.DeepEqual(got, any(stored)) {
		t.Errorf("stored planExploreSummary = %#v, want the seeded list %#v", got, stored)
	}
}

// wantReviewRound is one plan review round as the state file stores it after a
// JSON round trip: numbers are float64 and lists are []any.
func wantReviewRound(round int, status string, found, fixed int) map[string]any {
	return map[string]any{
		"round": float64(round), "mergedStatus": status,
		"found": float64(found), "fixed": float64(fixed),
		"lenses": []any{map[string]any{"name": "structure", "verdict": status}},
	}
}

// writeReviewRounds stores rounds in the "reviewRounds" key of the fixture's
// plan run.
func (f planRunCleanupFixture) writeReviewRounds(t *testing.T, rounds []any) {
	t.Helper()
	planRun, err := state.FindPlanRunByPlanFile(f.dir, linkedPlanFile(f.dir))
	if err != nil || planRun == nil {
		t.Fatalf("find plan run: st=%v err=%v", planRun, err)
	}
	planRun.Data["reviewRounds"] = rounds
	if err := state.Write(planRun); err != nil {
		t.Fatalf("write plan run: %v", err)
	}
}

// TestShipState_CleanupPipeline_ReviewRounds_StoredBeforeDelete covers the
// copy: after cleanup deletes the plan run, the ship state file holds the
// plan review rounds beside the explorer summary, and the file validates
// against the schema.
func TestShipState_CleanupPipeline_ReviewRounds_StoredBeforeDelete(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-rounds-stored", true, linkedPlanFile)
	f.writeExplorer(t, "auth-flow", "done", 2)
	rounds := []any{wantReviewRound(1, planStatusIssuesFound, 3, 2), wantReviewRound(2, planStatusApproved, 0, 0)}
	f.writeReviewRounds(t, rounds)
	f.writeShipReport(t, "md")

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if want := (ShipPlanRunCleanup{Deleted: true, RunID: f.runID, ExploreSummaryCount: intPtr(1), ReviewRoundsCount: intPtr(2)}); !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertDeleted(t)

	data := f.shipStateOnDisk(t)
	if got := data[shipPlanReviewRoundsKey]; !reflect.DeepEqual(got, any(rounds)) {
		t.Errorf("stored planReviewRounds = %#v, want %#v", got, rounds)
	}
	want := []any{wantExploreEntry("auth-flow", "done", 2, 2)}
	if got := data[shipPlanExploreSummaryKey]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("stored planExploreSummary = %#v, want %#v", got, want)
	}
	if err := shipStateSchemaValidator(t)(data); err != nil {
		t.Errorf("ship state with review rounds: schema rejected it: %v", err)
	}
}

// TestShipState_CleanupPipeline_ReviewRounds_AbsentWhenPlanHasNone covers a
// plan run with no review rounds: the key is not stored, so a ship page shows
// explorers only.
func TestShipState_CleanupPipeline_ReviewRounds_AbsentWhenPlanHasNone(t *testing.T) {
	for name, rounds := range map[string][]any{"no key": nil, "empty list": {}} {
		t.Run(name, func(t *testing.T) {
			f := newPlanRunCleanupFixture(t, "feat/planrun-rounds-none-"+strings.ReplaceAll(name, " ", "-"), true, linkedPlanFile)
			if rounds != nil {
				f.writeReviewRounds(t, rounds)
			}
			f.writeShipReport(t, "md")

			pr, err := f.cleanupPipeline(t, nil)
			if err != nil {
				t.Fatalf("cleanup-pipeline: %v", err)
			}
			if !pr.Deleted {
				t.Fatalf("planRun = %#v, want Deleted", pr)
			}
			if got, present := f.shipStateOnDisk(t)[shipPlanReviewRoundsKey]; present {
				t.Errorf("planReviewRounds must be absent, got %#v", got)
			}
		})
	}
}

// TestShipState_CleanupPipeline_ReviewRounds_RetryKeepsStoredList seeds the
// state a failed earlier delete leaves: stored rounds in the ship state and a
// plan run that holds no rounds. A new cleanup-pipeline call must keep the
// stored list.
func TestShipState_CleanupPipeline_ReviewRounds_RetryKeepsStoredList(t *testing.T) {
	f := newPlanRunCleanupFixture(t, "feat/planrun-rounds-retry", true, linkedPlanFile)
	stored := []any{wantReviewRound(1, planStatusIssuesFound, 3, 3)}
	st, err := state.Find(f.dir, "ship", f.branch)
	if err != nil || st == nil {
		t.Fatalf("find ship state: st=%v err=%v", st, err)
	}
	st.Data[shipPlanReviewRoundsKey] = stored
	if err := state.Write(st); err != nil {
		t.Fatalf("seed ship state: %v", err)
	}
	f.writeShipReport(t, "md")

	pr, err := f.cleanupPipeline(t, nil)
	if err != nil {
		t.Fatalf("cleanup-pipeline: %v", err)
	}
	if want := (ShipPlanRunCleanup{Deleted: true, RunID: f.runID, ExploreSummaryCount: intPtr(0), ReviewRoundsCount: intPtr(1)}); !reflect.DeepEqual(pr, want) {
		t.Errorf("planRun = %#v, want %#v", pr, want)
	}
	f.assertDeleted(t)
	if got := f.shipStateOnDisk(t)[shipPlanReviewRoundsKey]; !reflect.DeepEqual(got, any(stored)) {
		t.Errorf("stored planReviewRounds = %#v, want the seeded list %#v", got, stored)
	}
}

// TestShipStateSchema_PlanReviewRounds covers the optional planReviewRounds
// key: absent, empty and filled lists validate; a wrong shape does not.
func TestShipStateSchema_PlanReviewRounds(t *testing.T) {
	validate := shipStateSchemaValidator(t)
	base := func(extra map[string]any) map[string]any {
		doc := map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps":     []any{map[string]any{"name": "review", "status": "completed"}},
		}
		for k, v := range extra {
			doc[k] = v
		}
		return doc
	}

	accepted := map[string]any{
		"absent":     nil,
		"empty list": []any{},
		"one round":  []any{wantReviewRound(1, planStatusIssuesFound, 3, 2)},
		"two rounds": []any{wantReviewRound(1, planStatusIssuesFound, 3, 2), wantReviewRound(2, planStatusApproved, 0, 0)},
		"with findings": []any{map[string]any{
			"round": float64(1), "mergedStatus": planStatusIssuesFound, "found": float64(1), "fixed": float64(1),
			"lenses":   []any{},
			"findings": []any{map[string]any{"id": "F-1", "fixed": true}},
		}},
	}
	for name, v := range accepted {
		extra := map[string]any{}
		if v != nil {
			extra[shipPlanReviewRoundsKey] = v
		}
		if err := validate(base(extra)); err != nil {
			t.Errorf("%s: want accepted, got %v", name, err)
		}
	}

	rejected := map[string]any{
		"not a list":    map[string]any{"round": float64(1)},
		"null":          nil,
		"entry is text": []any{"round 1"},
		"entry is list": []any{[]any{}},
	}
	for name, v := range rejected {
		if err := validate(base(map[string]any{shipPlanReviewRoundsKey: v})); err == nil {
			t.Errorf("%s: want schema rejection, got nil", name)
		}
	}
}

// TestShipStateSchema_PlanExploreSummary covers the optional planExploreSummary
// key: absent, empty and filled lists validate; a wrong shape does not.
func TestShipStateSchema_PlanExploreSummary(t *testing.T) {
	validate := shipStateSchemaValidator(t)
	base := func(extra map[string]any) map[string]any {
		doc := map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps":     []any{map[string]any{"name": "review", "status": "completed"}},
		}
		for k, v := range extra {
			doc[k] = v
		}
		return doc
	}

	accepted := map[string]any{
		"absent":      nil,
		"empty list":  []any{},
		"full entry":  []any{wantExploreEntry("auth-flow", "done", 7, 5)},
		"empty top":   []any{map[string]any{"name": "zeta", "status": "unreadable", "total": float64(0), "top": []any{}}},
		"two entries": []any{wantExploreEntry("a", "done", 1, 1), wantExploreEntry("b", "running", 0, 0)},
	}
	for name, v := range accepted {
		extra := map[string]any{}
		if v != nil {
			extra[shipPlanExploreSummaryKey] = v
		}
		if err := validate(base(extra)); err != nil {
			t.Errorf("%s: want accepted, got %v", name, err)
		}
	}

	rejected := map[string]any{
		"not a list":    map[string]any{"name": "a"},
		"null":          nil,
		"missing total": []any{map[string]any{"name": "a", "status": "done", "top": []any{}}},
		"missing top":   []any{map[string]any{"name": "a", "status": "done", "total": float64(1)}},
		"string total":  []any{map[string]any{"name": "a", "status": "done", "total": "1", "top": []any{}}},
		"entry is text": []any{"auth-flow"},
	}
	for name, v := range rejected {
		if err := validate(base(map[string]any{shipPlanExploreSummaryKey: v})); err == nil {
			t.Errorf("%s: want schema rejection, got nil", name)
		}
	}
}

// ---------------------------------------------------------------------------
// gc: dry-run and real sweep
// ---------------------------------------------------------------------------

func TestShipState_GC_DryRun_ClassifiesAndDropsCommit(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	staleShip := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, staleShip, `{}`)
	setStateFileMtime(t, staleShip, 30*24*time.Hour)

	freshExecute := filepath.Join(execDir, "execute-main-20260901T000000Z.json")
	writeFile(t, freshExecute, `{}`)
	setStateFileMtime(t, freshExecute, 1*time.Hour)

	// commit-prefixed files must be silently dropped from dry-run output.
	commitFile := filepath.Join(execDir, "commit-dead-branch-20200101T000000Z.json")
	writeFile(t, commitFile, `{}`)
	setStateFileMtime(t, commitFile, 30*24*time.Hour)

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "gc",
		Detail: map[string]any{"dryRun": true},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("gc dry-run: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	if m["dryRun"] != true {
		t.Errorf("dryRun = %v, want true", m["dryRun"])
	}
	if _, hasCommit := m["commit"]; hasCommit {
		t.Error("dry-run output must not include a 'commit' bucket")
	}
	shipBucket, _ := m["ship"].(map[string]any)
	wouldDelete, _ := shipBucket["wouldDelete"].([]any)
	if len(wouldDelete) != 1 {
		t.Errorf("ship.wouldDelete = %v, want 1 entry (stale dead-branch file)", wouldDelete)
	}
	executeBucket, _ := m["execute"].(map[string]any)
	wouldKeep, _ := executeBucket["wouldKeep"].([]any)
	if len(wouldKeep) != 1 {
		t.Errorf("execute.wouldKeep = %v, want 1 entry (ttl-fresh file)", wouldKeep)
	}
}

func TestShipState_GC_RealRunIncludesCommitBucket(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	staleCommit := filepath.Join(execDir, "commit-dead-branch-20200101T000000Z.json")
	writeFile(t, staleCommit, `{}`)
	setStateFileMtime(t, staleCommit, 30*24*time.Hour)

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "gc",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("gc: %v", err)
	}
	rpt, ok := out.(ShipStateGCReport)
	if !ok {
		t.Fatalf("output = %#v, want ShipStateGCReport", out)
	}
	if rpt.TTLDays != 7 {
		t.Errorf("TTLDays = %d, want 7 (default)", rpt.TTLDays)
	}
	if !sliceContainsStr(rpt.Commit.Deleted, staleCommit) {
		t.Errorf("Commit.Deleted = %v, want it to include %s", rpt.Commit.Deleted, staleCommit)
	}
	if _, statErr := os.Stat(staleCommit); !os.IsNotExist(statErr) {
		t.Errorf("stale commit file %s should have been deleted by the real run", staleCommit)
	}
}

func TestShipState_GC_TTLDaysZeroIsLiteral(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	f := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, f, `{}`)
	setStateFileMtime(t, f, 1*time.Second)

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "gc",
		Detail: map[string]any{"ttlDays": float64(0)},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("gc: %v", err)
	}
	rpt := out.(ShipStateGCReport)
	if rpt.TTLDays != 0 {
		t.Errorf("TTLDays = %d, want 0 (explicit zero must survive, not be upgraded to the 7-day default)", rpt.TTLDays)
	}
	if !sliceContainsStr(rpt.Ship.Deleted, f) {
		t.Errorf("Ship.Deleted = %v, want it to include %s (ttlDays=0 means nothing is ttl-fresh)", rpt.Ship.Deleted, f)
	}
}

// A dry run must predict exactly what the real run then deletes. Two cases
// used to differ: a TTL-fresh file of a gone branch (the real run deletes
// it) and a stale, non-newest file of a live branch (the real run deletes
// it too).
func TestShipState_GC_DryRunMatchesRealRun(t *testing.T) {
	t.Setenv("SDLC_EXPLORE_TMPDIR_OVERRIDE", t.TempDir())
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/live")

	runs := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	fixture := []struct {
		name string
		age  time.Duration
	}{
		{"ship-dead-branch-20260901T000000Z.json", 1 * time.Hour},        // gone branch, fresh
		{"ship-dead-branch-20200101T000000Z.json", 30 * 24 * time.Hour},  // gone branch, stale
		{"execute-feat-live-20200101T000000Z.json", 30 * 24 * time.Hour}, // live branch, stale, older
		{"execute-feat-live-20200201T000000Z.json", 20 * 24 * time.Hour}, // live branch, stale, newest
		{"plan-feat-live-20260901T000000Z.json", 1 * time.Hour},          // live branch, fresh
	}
	for _, f := range fixture {
		p := filepath.Join(runs, f.name)
		writeFile(t, p, `{}`)
		setStateFileMtime(t, p, f.age)
	}

	dry, err := shipState(dir, dir, ShipStateIn{
		Action: "gc",
		Detail: map[string]any{"dryRun": true},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("gc dry-run: %v", err)
	}
	dm, _ := dry.(map[string]any)
	wouldDelete := map[string]string{} // file -> reason
	for _, prefix := range []string{"ship", "execute", "plan"} {
		b, _ := dm[prefix].(map[string]any)
		list, _ := b["wouldDelete"].([]any)
		for _, e := range list {
			em, _ := e.(map[string]any)
			wouldDelete[em["file"].(string)] = em["reason"].(string)
		}
	}

	realOut, err := shipState(dir, dir, ShipStateIn{Action: "gc"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("gc: %v", err)
	}
	rpt := realOut.(ShipStateGCReport)
	deleted := map[string]bool{}
	for _, b := range []ShipGCBucket{rpt.Ship, rpt.Execute, rpt.Plan} {
		for _, p := range b.Deleted {
			deleted[filepath.Base(p)] = true
		}
	}

	want := map[string]string{
		"ship-dead-branch-20260901T000000Z.json":  "branch-gone",
		"ship-dead-branch-20200101T000000Z.json":  "stale+branch-gone",
		"execute-feat-live-20200101T000000Z.json": "stale+superseded",
	}
	if len(deleted) != len(want) {
		t.Errorf("real run deleted %v, want exactly %v", deleted, want)
	}
	for name, reason := range want {
		if !deleted[name] {
			t.Errorf("real run did not delete %s", name)
		}
		if got, ok := wouldDelete[name]; !ok || got != reason {
			t.Errorf("dry run wouldDelete[%s] = %q (listed: %v), want reason %q", name, got, ok, reason)
		}
	}
	if len(wouldDelete) != len(deleted) {
		t.Errorf("dry run wouldDelete = %v, real run deleted = %v; they must match", wouldDelete, deleted)
	}
}

// ---------------------------------------------------------------------------
// migrate
// ---------------------------------------------------------------------------

func TestShipState_Migrate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	oldSlug := state.SlugifyBranch("feat/old-name")
	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	oldPath := filepath.Join(execDir, fmt.Sprintf("ship-%s-20200101T000000Z.json", oldSlug))
	writeFile(t, oldPath, `{"branch": "feat/old-name"}`)

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "migrate",
		Detail: map[string]any{"from": "feat/old-name", "to": "feat/new-name"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok || m["migrated"] != true {
		t.Errorf("output = %#v, want {migrated:true}", out)
	}

	newSlug := state.SlugifyBranch("feat/new-name")
	newPath := filepath.Join(execDir, fmt.Sprintf("ship-%s-20200101T000000Z.json", newSlug))
	if _, statErr := os.Stat(newPath); statErr != nil {
		t.Errorf("renamed file %s should exist: %v", newPath, statErr)
	}
	if _, statErr := os.Stat(oldPath); !os.IsNotExist(statErr) {
		t.Errorf("old file %s should no longer exist", oldPath)
	}
}

func TestShipState_Migrate_RequiresFromAndTo(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "migrate",
		Detail: map[string]any{"from": "feat/only-from"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("migrate without 'to': want error, got nil")
	}
}

// ---------------------------------------------------------------------------
// next (Go-native, KD14)
// ---------------------------------------------------------------------------

func TestShipState_Next_ReturnsFirstBlockingStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/next")
	path := shipStateInitFixture(t, dir, "feat/next")
	setStepStatus(t, path, "execute", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "next",
		Detail: map[string]any{"branch": "feat/next"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	nextOut, ok := out.(ShipNextOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipNextOut", out)
	}
	if nextOut.Step != "commit" {
		t.Errorf("Step = %q, want %q (execute is done, commit is the next bare-pending step)", nextOut.Step, "commit")
	}
	if nextOut.Automation != "confirm" {
		t.Errorf("Automation = %q, want %q (no automation config present)", nextOut.Automation, "confirm")
	}
}

func TestShipState_Next_EmptyWhenPipelineComplete(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/next-done")
	path := shipStateInitFixture(t, dir, "feat/next-done")

	for _, name := range []string{"execute", "commit", "review", "received-review", "commit-fixes", "version", "pr"} {
		setStepStatus(t, path, name, "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	}

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "next",
		Detail: map[string]any{"branch": "feat/next-done"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	nextOut := out.(ShipNextOut)
	if nextOut.Step != "" {
		t.Errorf("Step = %q, want empty (pipeline complete is not an error)", nextOut.Step)
	}
}

// TestShipState_Next_MatchesBeginStepAcceptance is the AC3 consistency test:
// "next returns the same step that begin-step would accept next, with the
// automation mode resolved from a fixture config." It writes a config
// fixture, chains next -> begin-step on the same fixture/state, asserts
// begin-step accepts exactly the step next named, and asserts next's
// Automation field reflects the fixture config.
func TestShipState_Next_MatchesBeginStepAcceptance(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/next-matches-beginstep")
	path := shipStateInitFixture(t, dir, "feat/next-matches-beginstep")
	setStepStatus(t, path, "execute", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})

	// "automation" is a local section (internal/config/config.go
	// ProjectSections), read from local.toml, not config.toml.
	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "[automation]\nmode = \"confirm\"\n")

	nextOut, err := shipState(dir, dir, ShipStateIn{
		Action: "next",
		Detail: map[string]any{"branch": "feat/next-matches-beginstep"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	nout := nextOut.(ShipNextOut)
	step := nout.Step
	if step == "" {
		t.Fatal("next returned an empty step, want a concrete next step")
	}
	if nout.Automation != "confirm" {
		t.Errorf("Automation = %q, want %q (from fixture v5 config)", nout.Automation, "confirm")
	}

	if _, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   step,
		Detail: map[string]any{"branch": "feat/next-matches-beginstep"},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("begin-step %q (the step next named): %v, want acceptance", step, err)
	}
}

func TestShipState_Next_HonorsAutomationConfig(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/next-automation")
	shipStateInitFixture(t, dir, "feat/next-automation")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "[automation]\nmode = \"unattended\"\n")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "next",
		Detail: map[string]any{"branch": "feat/next-automation"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	nextOut := out.(ShipNextOut)
	if nextOut.Automation != "auto" {
		t.Errorf("Automation = %q, want %q (mode:unattended)", nextOut.Automation, "auto")
	}
}

// ---------------------------------------------------------------------------
// todos (Go-native, KD16)
// ---------------------------------------------------------------------------

func TestShipState_Todos(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/todos")
	path := shipStateInitFixture(t, dir, "feat/todos")
	setStepStatus(t, path, "execute", "in_progress", map[string]any{"startedAt": "2026-01-01T00:00:00Z"})

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "todos",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/todos"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("todos: %v", err)
	}
	todosOut, ok := out.(ShipTodosOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipTodosOut", out)
	}
	if len(todosOut.Todos) == 0 {
		t.Fatal("Todos is empty")
	}
}

// ---------------------------------------------------------------------------
// --state-file dual resolution path (loadShipStateOrExit equivalent)
// ---------------------------------------------------------------------------

func TestShipState_StateFileParam_BypassesBranchResolution(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/state-file-param")
	path := shipStateInitFixture(t, dir, "feat/state-file-param")

	// No "branch" in Detail at all — only stateFile. If branch resolution
	// were still attempted, this would resolve to the checked-out branch
	// anyway in this fixture, so it wouldn't distinguish "bypassed" from
	// "coincidentally consistent."
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"stateFile": path},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("begin-step commit via stateFile: want proceed-gate error (execute still pending), got nil")
	}
	if _, ok := out.(ShipStepNarrationOut); ok {
		t.Fatal("expected no output on a gated begin-step")
	}

	// Prove it for real: pass a workDir with no git repo at all, where
	// branch auto-detection would fail outright. If stateFile genuinely
	// bypasses branch resolution, the call still reaches the same
	// proceed-gate domain error instead of an infra error from git.
	nonGitDir := t.TempDir()
	out2, err2 := shipState(dir, nonGitDir, ShipStateIn{
		Action: "begin-step",
		Step:   "commit",
		Detail: map[string]any{"stateFile": path},
	}, fixedNow(time.Now()))
	if err2 == nil {
		t.Fatal("begin-step commit via stateFile (non-git workDir): want proceed-gate error, got nil")
	}
	if !isDomainError(err2) {
		t.Fatalf("begin-step commit via stateFile (non-git workDir): err = %v, want a DomainError (proceed-gate), not a branch-resolution failure", err2)
	}
	if _, ok := out2.(ShipTodosOut); ok {
		t.Fatal("expected no output on a gated begin-step")
	}
}

// ---------------------------------------------------------------------------
// sessionId / ClaimSession compatibility (AC2)
// ---------------------------------------------------------------------------

// TestShipState_SessionID_ClaimSessionCompatible verifies init's sessionId
// stamp and state.ClaimSession (Task 9/10's session-locking primitive) write
// through the exact same "sessionId" data key, so a hook or another tool
// using state.ClaimSession directly on a ship_state-initialized file is
// read-compatible with what "read"/"todos"/etc. observe afterward.
func TestShipState_SessionID_ClaimSessionCompatible(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/claim-session")
	shipStateInitFixture(t, dir, "feat/claim-session")

	st, err := state.Find(dir, "ship", "feat/claim-session")
	if err != nil || st == nil {
		t.Fatalf("state.Find: %v (st=%v)", err, st)
	}
	if st.Data["sessionId"] != "sess-init" {
		t.Fatalf("sessionId = %v, want sess-init (from the init fixture)", st.Data["sessionId"])
	}

	if err := state.ClaimSession(st, "sess-reclaimed"); err != nil {
		t.Fatalf("ClaimSession: %v", err)
	}

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/claim-session"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	data := out.(map[string]any)
	if data["sessionId"] != "sess-reclaimed" {
		t.Errorf("sessionId = %v, want sess-reclaimed (ClaimSession's write must be visible to ship_state's own read path)", data["sessionId"])
	}
	// Steps must be untouched by the claim.
	steps, _ := data["steps"].([]any)
	if len(steps) != 6 {
		t.Errorf("steps = %v, want the original 6-entry scaffold preserved", steps)
	}
}

// ---------------------------------------------------------------------------
// narration: JSON shape
// ---------------------------------------------------------------------------

// TestShipStepNarrationOut_JSONFlatShape verifies the anonymous embedding of
// pipeline.Narration produces flat JSON (summary/display/timing/next at the
// top level, not nested under a "Narration" key).
func TestShipStepNarrationOut_JSONFlatShape(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/json-shape")
	shipStateInitFixture(t, dir, "feat/json-shape")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/json-shape"},
	}, fixedNow(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("begin-step: %v", err)
	}

	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var flat map[string]any
	if err := json.Unmarshal(raw, &flat); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"summary", "display", "next", "todos"} {
		if _, ok := flat[key]; !ok {
			t.Errorf("missing top-level key %q in JSON: %s", key, string(raw))
		}
	}
	if _, ok := flat["Narration"]; ok {
		t.Error("Narration is nested as a sub-object instead of being embedded flat")
	}
}

// ---------------------------------------------------------------------------
// narration: timing recording
// ---------------------------------------------------------------------------

func TestShipState_CompleteStep_RecordsTiming(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/timing-record")
	path := shipStateInitFixture(t, dir, "feat/timing-record")

	startTime := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	setStepStatus(t, path, "execute", "in_progress", map[string]any{
		"startedAt": startTime.Format(time.RFC3339),
	})

	completeTime := startTime.Add(42 * time.Second)
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/timing-record", "outcome": "success"},
	}, fixedNow(completeTime))
	if err != nil {
		t.Fatalf("complete-step: %v", err)
	}
	narr, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if narr.Timing == nil {
		t.Fatal("Timing is nil, want timing info")
	}
	if narr.Timing.StepSeconds != 42 {
		t.Errorf("StepSeconds = %d, want 42", narr.Timing.StepSeconds)
	}

	// Verify the timings store has the recorded sample.
	ts := pipeline.NewTimingsStore(dir)
	est, ok := ts.Estimate("ship:execute")
	if !ok {
		t.Fatal("ship:execute not recorded in timings store")
	}
	if est.Seconds != 42 {
		t.Errorf("ship:execute estimate = %d, want 42", est.Seconds)
	}
}

func TestShipState_CompleteStep_AwaitRemoteReviewNotRecorded(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/no-record-await")
	path := shipStateInitFixture(t, dir, "feat/no-record-await")

	// Add await-remote-review to the steps.
	data := readStateData(t, path)
	steps, _ := data["steps"].([]any)
	steps = append(steps, map[string]any{
		"name":      "await-remote-review",
		"status":    "in_progress",
		"startedAt": time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	})
	data["steps"] = steps
	raw, marshalErr := json.Marshal(data)
	if marshalErr != nil {
		t.Fatalf("marshal: %v", marshalErr)
	}
	if writeErr := os.WriteFile(path, raw, 0o644); writeErr != nil {
		t.Fatalf("write: %v", writeErr)
	}

	completeTime := time.Date(2026, 1, 2, 0, 10, 0, 0, time.UTC)
	_, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "await-remote-review",
		Detail: map[string]any{"branch": "feat/no-record-await", "outcome": "success"},
	}, fixedNow(completeTime))
	if err != nil {
		t.Fatalf("complete-step: %v", err)
	}

	ts := pipeline.NewTimingsStore(dir)
	if _, ok := ts.Estimate("ship:await-remote-review"); ok {
		t.Error("ship:await-remote-review was recorded, want it excluded (HumanWaitSteps guard)")
	}
}

// ---------------------------------------------------------------------------
// narration: detail field
// ---------------------------------------------------------------------------

func TestShipState_DetailConcise_OmitsDisplayOnNonBoundary(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/detail-concise")
	shipStateInitFixture(t, dir, "feat/detail-concise")

	// Non-boundary action (skip) with detail="concise" should omit Display.
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "skip",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/detail-concise", "detail": "concise", "reason": "test"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("skip concise: %v", err)
	}
	narr, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if narr.Summary == "" {
		t.Error("Summary is empty, want a narration summary even in concise mode")
	}
	if narr.Display != "" {
		t.Error("Display should be empty in concise mode for non-boundary actions")
	}
}

func TestShipState_DetailConcise_BoundaryAlwaysIncludesDisplay(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/detail-boundary")
	shipStateInitFixture(t, dir, "feat/detail-boundary")

	// Boundary action (begin-step) always includes Display even with concise.
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "begin-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/detail-boundary", "detail": "concise"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("begin-step concise: %v", err)
	}
	narr := out.(ShipStepNarrationOut)
	if narr.Display == "" {
		t.Error("Display should not be empty for boundary action even in concise mode")
	}
}

func TestShipState_DetailInvalid_DomainError(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/detail-invalid")
	shipStateInitFixture(t, dir, "feat/detail-invalid")

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "skip",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/detail-invalid", "detail": "verbose"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("want DomainError for invalid detail value, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

// ---------------------------------------------------------------------------
// narration: next step in complete-step
// ---------------------------------------------------------------------------

func TestShipState_CompleteStep_ReturnsNextStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/next-return")
	path := shipStateInitFixture(t, dir, "feat/next-return")

	setStepStatus(t, path, "execute", "in_progress", map[string]any{
		"startedAt": time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	})

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "execute",
		Detail: map[string]any{"branch": "feat/next-return", "outcome": "success"},
	}, fixedNow(time.Date(2026, 1, 2, 0, 1, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("complete-step: %v", err)
	}
	narr := out.(ShipStepNarrationOut)
	if narr.Next == nil {
		t.Fatal("Next is nil, want next step")
	}
	if narr.Next.ID != "commit" {
		t.Errorf("Next.ID = %q, want %q", narr.Next.ID, "commit")
	}
	if narr.Next.Instruction == "" {
		t.Error("Next.Instruction is empty")
	}
}

func TestShipState_CompleteStep_NilNextAtPipelineEnd(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/nil-next")
	path := shipStateInitFixture(t, dir, "feat/nil-next")

	for _, name := range []string{"execute", "commit", "review", "version"} {
		setStepStatus(t, path, name, "completed", map[string]any{
			"completedAt": "2026-01-01T00:00:00Z",
			"startedAt":   "2026-01-01T00:00:00Z",
		})
	}
	// received-review and commit-fixes are conditional, stay pending.
	setStepStatus(t, path, "pr", "in_progress", map[string]any{
		"startedAt": time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	})

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "complete-step",
		Step:   "pr",
		Detail: map[string]any{"branch": "feat/nil-next", "outcome": "success"},
	}, fixedNow(time.Date(2026, 1, 2, 0, 1, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("complete-step: %v", err)
	}
	narr := out.(ShipStepNarrationOut)
	if narr.Next != nil {
		t.Errorf("Next = %+v, want nil (pipeline complete)", narr.Next)
	}
}

// ---------------------------------------------------------------------------
// history_record
// ---------------------------------------------------------------------------

func TestShipState_HistoryRecord_Success(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	out, err := shipState(root, root, ShipStateIn{
		Action: "history_record",
		Detail: map[string]any{
			"skill":   "ship",
			"outcome": "success",
			"ts":      "2026-06-15T12:00:00Z",
			"branch":  "feat/test",
		},
	}, fixedNow(now))
	if err != nil {
		t.Fatalf("history_record: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	if m["ok"] != true {
		t.Errorf("ok = %v, want true", m["ok"])
	}
	if m["ts"] != "2026-06-15T12:00:00Z" {
		t.Errorf("ts = %v, want 2026-06-15T12:00:00Z", m["ts"])
	}

	// Verify runs.jsonl was written.
	runsPath := filepath.Join(root, paths.DataDir, "history", "runs.jsonl")
	if _, statErr := os.Stat(runsPath); statErr != nil {
		t.Errorf("runs.jsonl should exist: %v", statErr)
	}
}

func TestShipState_HistoryRecord_MissingDetail(t *testing.T) {
	root := t.TempDir()
	_, err := shipState(root, root, ShipStateIn{
		Action: "history_record",
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("history_record with nil detail: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

func TestShipState_HistoryRecord_MissingSkill(t *testing.T) {
	root := t.TempDir()
	_, err := shipState(root, root, ShipStateIn{
		Action: "history_record",
		Detail: map[string]any{
			"outcome": "success",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("history_record without skill: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

// ---------------------------------------------------------------------------
// history_record / fail: plan fields copied from the ship state linkedPlan
// ---------------------------------------------------------------------------

// setShipLinkedPlan writes linked as data["linkedPlan"] in the ship state file
// at path, mirroring setStepStatus's read-mutate-write pattern.
func setShipLinkedPlan(t *testing.T, path string, linked any) {
	t.Helper()
	data := readStateData(t, path)
	data["linkedPlan"] = linked
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// readRunsRows returns the rows of runs.jsonl under root, each as a generic
// map, so a test sees exactly which keys the row holds.
func readRunsRows(t *testing.T, root string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(history.NewFileWriter(historyDir(root)).RunsPath())
	if err != nil {
		t.Fatalf("read runs.jsonl: %v", err)
	}
	var rows []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("unmarshal row %q: %v", line, err)
		}
		rows = append(rows, row)
	}
	return rows
}

// shipHistoryRecordCall calls history_record for a ship row of branch (the
// empty branch leaves detail.branch out) and returns the response map.
func shipHistoryRecordCall(t *testing.T, root, branch string) map[string]any {
	t.Helper()
	detail := map[string]any{"skill": "ship", "outcome": "success", "ts": "2026-10-10T11:00:00Z"}
	if branch != "" {
		detail["branch"] = branch
	}
	out, err := shipState(root, root, ShipStateIn{Action: "history_record", Detail: detail},
		fixedNow(time.Date(2026, 10, 10, 11, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("history_record: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	return m
}

// historyPlanNextOK is the history_record next text when the row is written
// with no warning.
const historyPlanNextOK = "The history row is written."

// assertNoPlanKeys fails when row holds any of the three plan fields.
func assertNoPlanKeys(t *testing.T, row map[string]any) {
	t.Helper()
	for _, key := range []string{"plan_file", "plan_started_at", "plan_duration_ms"} {
		if _, has := row[key]; has {
			t.Errorf("row %v has key %q, want none", row, key)
		}
	}
}

// TestShipHistoryPlanFields pins the linkedPlan to plan field table.
func TestShipHistoryPlanFields(t *testing.T) {
	const (
		start = "2026-10-10T08:20:00Z"
		done  = "2026-10-10T09:40:00Z"
	)
	cases := []struct {
		name    string
		data    map[string]any
		want    history.RunRecord
		warning string
	}{
		{"absent", map[string]any{}, history.RunRecord{}, ""},
		{"null", map[string]any{"linkedPlan": nil}, history.RunRecord{}, ""},
		{"not an object", map[string]any{"linkedPlan": "x"}, history.RunRecord{},
			"Plan fields not added to the history row: linkedPlan is a string, not an object."},
		{"no start time", map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md"}}, history.RunRecord{},
			`Plan fields not added to the history row: linkedPlan.startedAt "" is not an RFC 3339 time.`},
		{"start not RFC 3339", map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": "yesterday"}}, history.RunRecord{},
			`Plan fields not added to the history row: linkedPlan.startedAt "yesterday" is not an RFC 3339 time.`},
		{
			"startedAt only",
			map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": start}},
			history.RunRecord{PlanFile: "/p/x.md", PlanStartedAt: start}, "",
		},
		{
			"startedAt and completedAt",
			map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": start, "completedAt": done}},
			history.RunRecord{PlanFile: "/p/x.md", PlanStartedAt: start, PlanDurationMs: 4800000}, "",
		},
		{
			"completedAt equals startedAt",
			map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": start, "completedAt": start}},
			history.RunRecord{PlanFile: "/p/x.md", PlanStartedAt: start}, "",
		},
		{
			"completedAt before startedAt",
			map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": done, "completedAt": start}},
			history.RunRecord{PlanFile: "/p/x.md", PlanStartedAt: done},
			`Plan duration not added to the history row: linkedPlan.completedAt "` + start + `" is not an RFC 3339 time at or after startedAt.`,
		},
		{
			"completedAt not RFC 3339",
			map[string]any{"linkedPlan": map[string]any{"planFile": "/p/x.md", "startedAt": start, "completedAt": "later"}},
			history.RunRecord{PlanFile: "/p/x.md", PlanStartedAt: start},
			`Plan duration not added to the history row: linkedPlan.completedAt "later" is not an RFC 3339 time at or after startedAt.`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got history.RunRecord
			warning := shipHistoryPlanFields(&got, tc.data)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("rec = %+v, want %+v", got, tc.want)
			}
			if warning != tc.warning {
				t.Errorf("warning = %q, want %q", warning, tc.warning)
			}
		})
	}
}

// TestShipState_HistoryRecordPlanFields_Written proves a ship row gets the
// three plan fields and the plain next text when the ship state has a
// linkedPlan with a start and a done time.
func TestShipState_HistoryRecordPlanFields_Written(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-plan")
	setShipLinkedPlan(t, path, map[string]any{
		"planFile": "/plans/x.md", "startedAt": "2026-10-10T08:20:00Z", "completedAt": "2026-10-10T09:40:00Z",
	})

	out := shipHistoryRecordCall(t, dir, "feat/hist-plan")
	if out["ok"] != true || out["next"] != historyPlanNextOK {
		t.Errorf("out = %v, want ok true and next %q", out, historyPlanNextOK)
	}
	if _, has := out["warnings"]; has {
		t.Errorf("warnings = %v, want none", out["warnings"])
	}
	wantFields := map[string]any{"plan_file": "/plans/x.md", "plan_started_at": "2026-10-10T08:20:00Z", "plan_duration_ms": int64(4800000)}
	if !reflect.DeepEqual(out["planFields"], wantFields) {
		t.Errorf("planFields = %#v, want %#v", out["planFields"], wantFields)
	}
	rows := readRunsRows(t, dir)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0]["plan_file"] != "/plans/x.md" || rows[0]["plan_started_at"] != "2026-10-10T08:20:00Z" ||
		rows[0]["plan_duration_ms"] != float64(4800000) {
		t.Errorf("row = %v, want the three plan fields from linkedPlan", rows[0])
	}
}

// TestShipState_HistoryRecordPlanFields_StartOnly proves a linkedPlan with a
// start time and no done time leaves plan_duration_ms out.
func TestShipState_HistoryRecordPlanFields_StartOnly(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-plan-start")
	setShipLinkedPlan(t, path, map[string]any{"planFile": "/plans/x.md", "startedAt": "2026-10-10T08:20:00Z"})

	out := shipHistoryRecordCall(t, dir, "feat/hist-plan-start")
	if out["next"] != historyPlanNextOK {
		t.Errorf("next = %v, want %q", out["next"], historyPlanNextOK)
	}
	wantFields := map[string]any{"plan_file": "/plans/x.md", "plan_started_at": "2026-10-10T08:20:00Z"}
	if !reflect.DeepEqual(out["planFields"], wantFields) {
		t.Errorf("planFields = %#v, want %#v (no plan_duration_ms)", out["planFields"], wantFields)
	}
	row := readRunsRows(t, dir)[0]
	if row["plan_file"] != "/plans/x.md" || row["plan_started_at"] != "2026-10-10T08:20:00Z" {
		t.Errorf("row = %v, want plan_file and plan_started_at", row)
	}
	if _, has := row["plan_duration_ms"]; has {
		t.Errorf("row = %v, want no plan_duration_ms", row)
	}
}

// TestShipState_HistoryRecordPlanFields_CompletedBeforeStart proves a done
// time before the start time leaves plan_duration_ms out.
func TestShipState_HistoryRecordPlanFields_CompletedBeforeStart(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-plan-back")
	setShipLinkedPlan(t, path, map[string]any{
		"planFile": "/plans/x.md", "startedAt": "2026-10-10T09:40:00Z", "completedAt": "2026-10-10T08:20:00Z",
	})

	shipHistoryRecordCall(t, dir, "feat/hist-plan-back")
	row := readRunsRows(t, dir)[0]
	if row["plan_started_at"] != "2026-10-10T09:40:00Z" {
		t.Errorf("row = %v, want plan_started_at", row)
	}
	if _, has := row["plan_duration_ms"]; has {
		t.Errorf("row = %v, want no plan_duration_ms", row)
	}
}

// TestShipState_HistoryRecordPlanFields_NotApplicable proves the row has no
// plan fields and the response has no warning when there is no linkedPlan,
// no ship state, no detail.branch, or the skill is not ship.
func TestShipState_HistoryRecordPlanFields_NotApplicable(t *testing.T) {
	linked := map[string]any{"planFile": "/plans/x.md", "startedAt": "2026-10-10T08:20:00Z"}
	cases := []struct {
		name  string
		setup func(t *testing.T) (root, branch, skill string)
	}{
		{"no linkedPlan", func(t *testing.T) (string, string, string) {
			dir, _ := deferFixture(t, "feat/hist-none")
			return dir, "feat/hist-none", "ship"
		}},
		{"ship state not found", func(t *testing.T) (string, string, string) {
			return t.TempDir(), "feat/hist-missing", "ship"
		}},
		{"empty branch", func(t *testing.T) (string, string, string) {
			dir, path := deferFixture(t, "feat/hist-nobranch")
			setShipLinkedPlan(t, path, linked)
			return dir, "", "ship"
		}},
		{"skill is not ship", func(t *testing.T) (string, string, string) {
			dir, path := deferFixture(t, "feat/hist-other")
			setShipLinkedPlan(t, path, linked)
			return dir, "feat/hist-other", "execute"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, branch, skill := tc.setup(t)
			detail := map[string]any{"skill": skill, "outcome": "success", "ts": "2026-10-10T11:00:00Z"}
			if branch != "" {
				detail["branch"] = branch
			}
			out, err := shipState(root, root, ShipStateIn{Action: "history_record", Detail: detail},
				fixedNow(time.Date(2026, 10, 10, 11, 0, 0, 0, time.UTC)))
			if err != nil {
				t.Fatalf("history_record: %v", err)
			}
			m, _ := out.(map[string]any)
			if m["ok"] != true || m["next"] != historyPlanNextOK {
				t.Errorf("out = %v, want ok true and next %q", m, historyPlanNextOK)
			}
			if _, has := m["warnings"]; has {
				t.Errorf("warnings = %v, want none", m["warnings"])
			}
			if _, has := m["planFields"]; has {
				t.Errorf("planFields = %v, want none", m["planFields"])
			}
			assertNoPlanKeys(t, readRunsRows(t, root)[0])
		})
	}
}

// TestShipState_HistoryRecordPlanFields_ReadError proves a corrupt ship state
// file writes the row with no plan fields, no run fields, one warning for each and the retry-free
// next text. The call does not fail.
func TestShipState_HistoryRecordPlanFields_ReadError(t *testing.T) {
	root := t.TempDir()
	runsDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	corrupt := filepath.Join(runsDir, "ship-"+state.SlugifyBranch("feat/hist-corrupt")+"-20261010T110000Z.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write %s: %v", corrupt, err)
	}

	out := shipHistoryRecordCall(t, root, "feat/hist-corrupt")
	if out["ok"] != true {
		t.Errorf("ok = %v, want true", out["ok"])
	}
	warnings, _ := out["warnings"].([]string)
	if len(warnings) != 2 || !strings.HasPrefix(warnings[0], "Plan fields not added to the history row: ") ||
		!strings.HasPrefix(warnings[1], "Run fields not added to the history row: ") {
		t.Errorf("warnings = %#v, want the plan fields warning and the run fields warning", out["warnings"])
	}
	wantNext := "The history row is written, without the plan fields that the warnings name. No retry is needed."
	if out["next"] != wantNext {
		t.Errorf("next = %v, want %q", out["next"], wantNext)
	}
	rows := readRunsRows(t, root)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	assertNoPlanKeys(t, rows[0])
}

// TestShipState_FailPlanFields proves the first fail row of a ship run with a
// linkedPlan carries the three plan fields.
func TestShipState_FailPlanFields(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-plan")
	setShipLinkedPlan(t, path, map[string]any{
		"planFile": "/plans/x.md", "startedAt": "2026-10-10T08:20:00Z", "completedAt": "2026-10-10T09:40:00Z",
	})
	rows := recordShipHistoryAppends(t, nil)

	if _, err := shipFail(dir, "feat/fail-plan", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fail: %v", err)
	}
	want := history.RunRecord{
		Timestamp:      "2026-01-01T00:30:00Z",
		Skill:          "ship",
		Branch:         "feat/fail-plan",
		Outcome:        "failure",
		DurationMs:     1800000,
		StartedAt:      "2026-01-01T00:00:00Z",
		PlanFile:       "/plans/x.md",
		PlanStartedAt:  "2026-10-10T08:20:00Z",
		PlanDurationMs: 4800000,
	}
	if len(*rows) != 1 || !reflect.DeepEqual((*rows)[0], want) {
		t.Fatalf("appended rows = %+v, want exactly [%+v]", *rows, want)
	}
}

// TestShipState_FailPlanFields_CorruptLinkedPlanWarns proves the first fail
// of a ship run whose linkedPlan is not an object writes the row with no plan
// fields and names the bad linkedPlan in warnings.
func TestShipState_FailPlanFields_CorruptLinkedPlanWarns(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-plan-corrupt")
	setShipLinkedPlan(t, path, []any{"x"})
	rows := recordShipHistoryAppends(t, nil)

	out, err := shipFail(dir, "feat/fail-plan-corrupt", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if len(*rows) != 1 || (*rows)[0].PlanStartedAt != "" {
		t.Fatalf("appended rows = %+v, want one row with no plan fields", *rows)
	}
	narr, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %T, want ShipStepNarrationOut", out)
	}
	want := []string{"Plan fields not added to the history row: linkedPlan is a list, not an object."}
	if !reflect.DeepEqual(narr.Warnings, want) {
		t.Errorf("warnings = %q, want %q", narr.Warnings, want)
	}
}

// TestShipState_HistoryRecordPlanFields_PlanTimingJoinIgnoresShipRow proves a
// ship row that carries the same plan_file does not change what
// shipPlanTimingFor returns: only skill=plan rows match.
func TestShipState_HistoryRecordPlanFields_PlanTimingJoinIgnoresShipRow(t *testing.T) {
	root := t.TempDir()
	planFile := filepath.Join(root, "plans", "x.md")
	w := history.NewFileWriter(historyDir(root))
	rowsToWrite := []history.RunRecord{
		{
			Timestamp: "2026-10-10T09:40:00Z", Skill: "plan", Branch: "feat/x", Outcome: "done", DurationMs: 300000,
			PlanFile: planFile, StartedAt: "2026-10-10T08:20:00Z", LastModifiedAt: "2026-10-10T09:45:00Z",
		},
		{
			Timestamp: "2026-10-10T11:00:00Z", Skill: "ship", Branch: "feat/x", Outcome: "success", DurationMs: 3600000,
			PlanFile: planFile, PlanStartedAt: "2026-10-10T08:20:00Z", PlanDurationMs: 4800000,
		},
	}
	for _, rec := range rowsToWrite {
		if err := w.AppendRun(rec); err != nil {
			t.Fatalf("append: %v", err)
		}
	}

	got, err := shipPlanTimingFor(root, map[string]any{"planPath": planFile})
	if err != nil {
		t.Fatalf("shipPlanTimingFor: %v", err)
	}
	want := &ShipPlanTiming{
		PlanFile: planFile, StartedAt: "2026-10-10T08:20:00Z", LastModifiedAt: "2026-10-10T09:45:00Z", DurationMs: 300000,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("timing = %+v, want %+v (the plan row, not the ship row)", got, want)
	}
}

// ---------------------------------------------------------------------------
// history_record: phases and issues from the ship state
// ---------------------------------------------------------------------------

// setShipStateKeys writes the keys into the ship state file at path.
func setShipStateKeys(t *testing.T, path string, keys map[string]any) {
	t.Helper()
	data := readStateData(t, path)
	for k, v := range keys {
		data[k] = v
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// runFieldsSteps is a steps list: two timed steps and one step with no times.
func runFieldsSteps() []any {
	return []any{
		map[string]any{"name": "execute", "status": "completed", "startedAt": "2026-10-10T08:00:00Z", "completedAt": "2026-10-10T09:10:00Z"},
		map[string]any{"name": "commit", "status": "skipped"},
		map[string]any{"name": "review", "status": "completed", "startedAt": "2026-10-10T09:10:00Z", "completedAt": "2026-10-10T09:40:00Z"},
	}
}

// runFieldsHealing is a healing map with a review total of total and fixed
// local fixes.
func runFieldsHealing(total, fixed int) map[string]any {
	records := make([]any, 0, fixed)
	for i := 0; i < fixed; i++ {
		records = append(records, map[string]any{"origin": healingOriginLocal})
	}
	return map[string]any{"reviewTotal": map[string]any{"total": float64(total)}, "fixed": records}
}

// TestShipState_HistoryRecordRunFields_Written pins each phase to its own
// step window: the stubbed wait is a tenth of the window, so a swapped or
// wrong window gives a different wait_ms.
func TestShipState_HistoryRecordRunFields_Written(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run")
	setShipStateKeys(t, path, map[string]any{
		"sessionId": "sess-1", "steps": runFieldsSteps(), "healing": runFieldsHealing(52, 44),
	})
	var calls []phaseWaitCall
	prev := phaseWaitMs
	phaseWaitMs = func(_ string, sessions []string, start, end time.Time) (int64, []string, error) {
		calls = append(calls, phaseWaitCall{sessions, start, end})
		return end.Sub(start).Milliseconds() / 10, nil, nil
	}
	t.Cleanup(func() { phaseWaitMs = prev })

	out := shipHistoryRecordCall(t, dir, "feat/hist-run")
	if _, has := out["warnings"]; has {
		t.Errorf("warnings = %v, want none", out["warnings"])
	}
	row := soleRunRow(t, dir)
	execWait, reviewWait := int64(420000), int64(180000)
	wantPhases := []history.Phase{
		{Name: "execute", DurationMs: 4200000, WaitMs: &execWait},
		{Name: "review", DurationMs: 1800000, WaitMs: &reviewWait},
	}
	if !reflect.DeepEqual(row.Phases, wantPhases) {
		t.Errorf("phases = %+v, want %+v", row.Phases, wantPhases)
	}
	if want := (&history.Issues{Found: 52, Fixed: 44, LeftOpen: 8}); !reflect.DeepEqual(row.Issues, want) {
		t.Errorf("issues = %+v, want %+v", row.Issues, want)
	}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	wantCalls := []phaseWaitCall{
		{[]string{"sess-1"}, at("2026-10-10T08:00:00Z"), at("2026-10-10T09:10:00Z")},
		{[]string{"sess-1"}, at("2026-10-10T09:10:00Z"), at("2026-10-10T09:40:00Z")},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("phaseWaitMs calls = %+v, want %+v", calls, wantCalls)
	}
}

// TestShipState_HistoryRecordRunFields_BadSteps proves a step left out of the
// phases gives one warning that names the step and the field.
func TestShipState_HistoryRecordRunFields_BadSteps(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run-bad")
	steps := append(runFieldsSteps(),
		map[string]any{"status": "completed", "startedAt": "2026-10-10T10:00:00Z", "completedAt": "2026-10-10T10:05:00Z"},
		map[string]any{"name": float64(5), "startedAt": "2026-10-10T10:00:00Z", "completedAt": "2026-10-10T10:05:00Z"},
		map[string]any{"name": "pr", "startedAt": "2026-10-10T10:00:00Z", "completedAt": "2026-10-10T09:00:00Z"},
		map[string]any{"name": "verify", "startedAt": float64(1), "completedAt": "2026-10-10T10:05:00Z"},
		map[string]any{"name": "openspec", "startedAt": "2026-10-10T10:00:00Z", "completedAt": "10:05"},
	)
	setShipStateKeys(t, path, map[string]any{"sessionId": "sess-1", "steps": steps})
	stubPhaseWaitMs(t, 5, nil, nil)

	out := shipHistoryRecordCall(t, dir, "feat/hist-run-bad")
	warnings, _ := out["warnings"].([]string)
	want := []string{
		"Phase not added to the history row: steps[3] of the ship state has no name.",
		"Phase not added to the history row: steps[4].name of the run state is not text (found number).",
		"Phase pr not added to the history row: completedAt is before startedAt.",
		"Phase verify not added to the history row: startedAt is not an RFC 3339 time (found number; example: 2026-12-20T10:00:00Z).",
		"Phase openspec not added to the history row: completedAt is not an RFC 3339 time (found string; example: 2026-12-20T10:00:00Z).",
	}
	if !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %#v, want %#v", out["warnings"], want)
	}
	row := soleRunRow(t, dir)
	if len(row.Phases) != 2 || row.Phases[0].Name != "execute" || row.Phases[1].Name != "review" {
		t.Errorf("phases = %+v, want execute and review only", row.Phases)
	}
}

func TestShipState_HistoryRecordRunFields_NoReview(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run-noreview")
	setShipStateKeys(t, path, map[string]any{"sessionId": "sess-1", "steps": runFieldsSteps()})
	stubPhaseWaitMs(t, 0, nil, nil)

	shipHistoryRecordCall(t, dir, "feat/hist-run-noreview")
	row := readRunsRows(t, dir)[0]
	if _, has := row["issues"]; has {
		t.Errorf("row = %v, want no issues field", row)
	}
	if _, has := row["phases"]; !has {
		t.Errorf("row = %v, want a phases field", row)
	}
}

// TestShipState_HistoryRecordRunFields_Issues pins the issue counts of the
// row: a fixed count over the total clamps left_open to 0, a ledger with
// deferred findings and no fixes, and a healing value of the wrong type.
func TestShipState_HistoryRecordRunFields_Issues(t *testing.T) {
	cases := []struct {
		name         string
		keys         map[string]any
		want         *history.Issues
		wantWarnings []string
	}{
		{
			name: "fixed over total",
			keys: map[string]any{"healing": runFieldsHealing(2, 3)},
			want: &history.Issues{Found: 2, Fixed: 3, LeftOpen: 0},
		},
		{
			name: "deferred findings and no fixes",
			keys: map[string]any{
				"healing":          map[string]any{"reviewTotal": map[string]any{"total": float64(3)}},
				"deferredFindings": []any{map[string]any{"title": "a"}, map[string]any{"title": "b"}},
			},
			want: &history.Issues{Found: 3, Fixed: 0, LeftOpen: 3},
		},
		{
			name:         "healing not an object",
			keys:         map[string]any{"healing": "broken"},
			wantWarnings: []string{"Issues not added to the history row: healing of the ship state is not an object (found string)."},
		},
		{
			name:         "deferredFindings not a list",
			keys:         map[string]any{"healing": runFieldsHealing(2, 1), "deferredFindings": map[string]any{}},
			wantWarnings: []string{"Issues not added to the history row: deferredFindings of the ship state is not a list (found object)."},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := fmt.Sprintf("feat/hist-issues-%d", i)
			dir, path := deferFixture(t, branch)
			setShipStateKeys(t, path, tc.keys)
			stubPhaseWaitMs(t, 0, nil, nil)

			out := shipHistoryRecordCall(t, dir, branch)
			warnings, _ := out["warnings"].([]string)
			if !reflect.DeepEqual(warnings, tc.wantWarnings) {
				t.Errorf("warnings = %#v, want %#v", out["warnings"], tc.wantWarnings)
			}
			if row := soleRunRow(t, dir); !reflect.DeepEqual(row.Issues, tc.want) {
				t.Errorf("issues = %+v, want %+v", row.Issues, tc.want)
			}
		})
	}
}

func TestShipState_HistoryRecordRunFields_NoSessionNoWait(t *testing.T) {
	for _, sid := range []any{nil, ""} {
		t.Run(fmt.Sprintf("%q", sid), func(t *testing.T) {
			dir, path := deferFixture(t, "feat/hist-run-nosid")
			setShipStateKeys(t, path, map[string]any{"sessionId": sid, "steps": runFieldsSteps()})
			calls := stubPhaseWaitMs(t, 5, nil, nil)

			out := shipHistoryRecordCall(t, dir, "feat/hist-run-nosid")
			if _, has := out["warnings"]; has {
				t.Errorf("warnings = %v, want none", out["warnings"])
			}
			row := soleRunRow(t, dir)
			if len(row.Phases) != 2 || row.Phases[0].WaitMs != nil || row.Phases[1].WaitMs != nil {
				t.Errorf("phases = %+v, want 2 phases with no wait_ms", row.Phases)
			}
			if len(*calls) != 0 {
				t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
			}
		})
	}
}

func TestShipState_HistoryRecordRunFields_WaitLogUnreadable(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run-wait")
	setShipStateKeys(t, path, map[string]any{"sessionId": "sess-1", "steps": runFieldsSteps()})
	calls := stubPhaseWaitMs(t, 0, nil, errStubWaitLog)

	out := shipHistoryRecordCall(t, dir, "feat/hist-run-wait")
	warnings, _ := out["warnings"].([]string)
	if want := []string{"Ship wait time not saved: history: open waits.jsonl: permission denied."}; !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %#v, want %#v", out["warnings"], want)
	}
	if len(*calls) != 1 {
		t.Errorf("phaseWaitMs calls = %d, want 1 (no read after the first failure)", len(*calls))
	}
	row := soleRunRow(t, dir)
	if len(row.Phases) != 2 || row.Phases[0].WaitMs != nil || row.Phases[1].WaitMs != nil {
		t.Errorf("phases = %+v, want 2 phases with no wait_ms", row.Phases)
	}
}

// TestShipState_HistoryRecordRunFields_WaitLogPartial proves the warnings of a
// wait log read in part are given once, and wait_ms is still saved.
func TestShipState_HistoryRecordRunFields_WaitLogPartial(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run-partial")
	setShipStateKeys(t, path, map[string]any{"sessionId": "sess-1", "steps": runFieldsSteps()})
	stubPhaseWaitMs(t, 7, []string{"waits.jsonl: line 2 is not a valid record, skipped"}, nil)

	out := shipHistoryRecordCall(t, dir, "feat/hist-run-partial")
	warnings, _ := out["warnings"].([]string)
	if want := []string{"Ship wait time is partial: waits.jsonl: line 2 is not a valid record, skipped."}; !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %#v, want %#v", out["warnings"], want)
	}
	row := soleRunRow(t, dir)
	if len(row.Phases) != 2 || row.Phases[0].WaitMs == nil || row.Phases[1].WaitMs == nil {
		t.Errorf("phases = %+v, want 2 phases with wait_ms", row.Phases)
	}
}

func TestShipState_HistoryRecordRunFields_SessionNotText(t *testing.T) {
	dir, path := deferFixture(t, "feat/hist-run-sid")
	setShipStateKeys(t, path, map[string]any{"sessionId": float64(7), "steps": runFieldsSteps()})
	calls := stubPhaseWaitMs(t, 5, nil, nil)

	out := shipHistoryRecordCall(t, dir, "feat/hist-run-sid")
	warnings, _ := out["warnings"].([]string)
	if want := []string{"Ship wait time not saved: sessionId of the run state is not text (found number)."}; !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %#v, want %#v", out["warnings"], want)
	}
	row := soleRunRow(t, dir)
	if len(row.Phases) != 2 || row.Phases[0].WaitMs != nil {
		t.Errorf("phases = %+v, want 2 phases with no wait_ms", row.Phases)
	}
	if len(*calls) != 0 {
		t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
	}
}

func TestShipState_HistoryRecordRunFields_StateReadFailure(t *testing.T) {
	dir, _ := deferFixture(t, "feat/hist-run-err")
	prev := shipHistoryFindState
	shipHistoryFindState = func(_, _, _ string) (*state.State, error) {
		return nil, errors.New("read failed with token ghp_abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("x", 600))
	}
	t.Cleanup(func() { shipHistoryFindState = prev })

	out := shipHistoryRecordCall(t, dir, "feat/hist-run-err")
	warnings, _ := out["warnings"].([]string)
	// The plan fields read still uses state.Find and finds the real state, so
	// the run fields warning is the only one.
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "Run fields not added to the history row: read failed") {
		t.Fatalf("warnings = %#v, want one run fields warning", out["warnings"])
	}
	if strings.Contains(warnings[0], "ghp_abcdefghijklmnop") {
		t.Errorf("warning = %q, want the token masked", warnings[0])
	}
	if n := utf8.RuneCountInString(strings.TrimSuffix(strings.TrimPrefix(warnings[0], "Run fields not added to the history row: "), ".")); n > items.LineMaxRunes {
		t.Errorf("cause is %d runes, want at most %d", n, items.LineMaxRunes)
	}
	row := readRunsRows(t, dir)[0]
	for _, key := range []string{"phases", "issues"} {
		if _, has := row[key]; has {
			t.Errorf("row = %v, want no %s", row, key)
		}
	}
}

func TestShipState_HistoryRecordRunFields_NoState(t *testing.T) {
	root := t.TempDir()
	calls := stubPhaseWaitMs(t, 5, nil, nil)

	out := shipHistoryRecordCall(t, root, "feat/hist-run-missing")
	if _, has := out["warnings"]; has {
		t.Errorf("warnings = %v, want none", out["warnings"])
	}
	row := readRunsRows(t, root)[0]
	for _, key := range []string{"phases", "issues"} {
		if _, has := row[key]; has {
			t.Errorf("row = %v, want no %s", row, key)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
	}
}

// TestShipState_HistoryRecordFailRowNoRunFields proves the first-fail row has
// no phases and no issues even when the state holds timed steps and a review.
func TestShipState_HistoryRecordFailRowNoRunFields(t *testing.T) {
	dir, path := deferFixture(t, "feat/fail-run")
	setShipStateKeys(t, path, map[string]any{
		"sessionId": "sess-1", "steps": runFieldsSteps(), "healing": runFieldsHealing(5, 2),
	})
	calls := stubPhaseWaitMs(t, 5, nil, nil)
	rows := recordShipHistoryAppends(t, nil)

	if _, err := shipFail(dir, "feat/fail-run", "execute", time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if len(*rows) != 1 || (*rows)[0].Phases != nil || (*rows)[0].Issues != nil {
		t.Errorf("appended rows = %+v, want one row with no phases and no issues", *rows)
	}
	if len(*calls) != 0 {
		t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
	}
}

// ---------------------------------------------------------------------------
// deferred_add
// ---------------------------------------------------------------------------

func TestShipState_DeferredAdd_MissingID(t *testing.T) {
	root := t.TempDir()
	_, err := shipState(root, root, ShipStateIn{
		Action: "deferred_add",
		Detail: map[string]any{
			"description": "Fix flaky test",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("deferred_add without id: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

func TestShipState_DeferredAdd_MissingDescription(t *testing.T) {
	root := t.TempDir()
	_, err := shipState(root, root, ShipStateIn{
		Action: "deferred_add",
		Detail: map[string]any{
			"id": "issue-2",
		},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("deferred_add without description: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

// ---------------------------------------------------------------------------
// deferred_list
// ---------------------------------------------------------------------------

func TestShipState_DeferredList_Empty(t *testing.T) {
	root := t.TempDir()

	out, err := shipState(root, root, ShipStateIn{
		Action: "deferred_list",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_list: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	openCount, _ := m["openCount"].(int)
	if openCount != 0 {
		t.Errorf("openCount = %d, want 0", openCount)
	}
}

func TestShipState_DeferredList_AfterAdd(t *testing.T) {
	root := t.TempDir()

	for _, id := range []string{"issue-a", "issue-b"} {
		if _, err := shipState(root, root, ShipStateIn{
			Action: "deferred_add",
			Detail: map[string]any{
				"id":          id,
				"description": "Issue " + id,
			},
		}, fixedNow(time.Now())); err != nil {
			t.Fatalf("deferred_add %s: %v", id, err)
		}
	}

	out, err := shipState(root, root, ShipStateIn{
		Action: "deferred_list",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_list: %v", err)
	}
	m := out.(map[string]any)
	openCount, _ := m["openCount"].(int)
	if openCount != 2 {
		t.Errorf("openCount = %d, want 2", openCount)
	}
}

// ---------------------------------------------------------------------------
// deferred_propose_followups
// ---------------------------------------------------------------------------

func TestShipState_DeferredProposeFollowups_Empty(t *testing.T) {
	root := t.TempDir()

	out, err := shipState(root, root, ShipStateIn{
		Action: "deferred_propose_followups",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_propose_followups: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	openCount, _ := m["openCount"].(int)
	if openCount != 0 {
		t.Errorf("openCount = %d, want 0", openCount)
	}
	if _, hasGroups := m["groups"]; !hasGroups {
		t.Error("missing 'groups' key in output")
	}
	if _, hasDisplay := m["display"]; !hasDisplay {
		t.Error("missing 'display' key in output")
	}
}

func TestShipState_DeferredProposeFollowups_WithData(t *testing.T) {
	root := t.TempDir()

	issues := []map[string]any{
		{"id": "high-1", "description": "Critical bug", "priority": "high"},
		{"id": "med-1", "description": "Minor cleanup", "priority": "medium"},
	}
	for _, issue := range issues {
		if _, err := shipState(root, root, ShipStateIn{
			Action: "deferred_add",
			Detail: issue,
		}, fixedNow(time.Now())); err != nil {
			t.Fatalf("deferred_add %v: %v", issue["id"], err)
		}
	}

	out, err := shipState(root, root, ShipStateIn{
		Action: "deferred_propose_followups",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_propose_followups: %v", err)
	}
	m := out.(map[string]any)
	openCount, _ := m["openCount"].(int)
	if openCount != 2 {
		t.Errorf("openCount = %d, want 2", openCount)
	}
	display, _ := m["display"].(string)
	if display == "" {
		t.Error("display is empty, want a formatted summary")
	}
}

// ---------------------------------------------------------------------------
// deferred_resolve
// ---------------------------------------------------------------------------

func TestShipState_DeferredResolve_Success(t *testing.T) {
	root := t.TempDir()

	// Add an issue first.
	if _, err := shipState(root, root, ShipStateIn{
		Action: "deferred_add",
		Detail: map[string]any{
			"id":          "resolve-me",
			"description": "Will be resolved",
		},
	}, fixedNow(time.Now())); err != nil {
		t.Fatalf("deferred_add: %v", err)
	}

	// Resolve it.
	out, err := shipState(root, root, ShipStateIn{
		Action: "deferred_resolve",
		Detail: map[string]any{"id": "resolve-me"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_resolve: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	if m["ok"] != true {
		t.Errorf("ok = %v, want true", m["ok"])
	}
	if id, _ := m["id"].(string); !items.ValidID(id) || m["key"] != "resolve-me" || m["deletedFiles"] != 1 {
		t.Errorf("output = %v, want the item id, the key resolve-me and one deleted file", m)
	}

	// Verify via list that the issue is no longer open.
	listOut, err := shipState(root, root, ShipStateIn{
		Action: "deferred_list",
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("deferred_list: %v", err)
	}
	lm := listOut.(map[string]any)
	openCount, _ := lm["openCount"].(int)
	if openCount != 0 {
		t.Errorf("openCount after resolve = %d, want 0", openCount)
	}
}

func TestShipState_DeferredResolve_NotFound(t *testing.T) {
	root := t.TempDir()

	_, err := shipState(root, root, ShipStateIn{
		Action: "deferred_resolve",
		Detail: map[string]any{"id": "nonexistent"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("deferred_resolve nonexistent: want error, got nil")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

// ---------------------------------------------------------------------------
// error classification helpers
// ---------------------------------------------------------------------------

func isDomainError(err error) bool {
	var de *mcpserver.DomainError
	return errors.As(err, &de)
}

// ---------------------------------------------------------------------------
// log-cli
// ---------------------------------------------------------------------------

func TestShipState_LogCLI_AppendsEvidence(t *testing.T) {
	root := t.TempDir()

	result, err := shipState(root, root, ShipStateIn{
		Action: "log-cli",
		Detail: map[string]any{
			"branch":     "release/1.2",
			"step":       "commit",
			"command":    "git commit -m \"fix\"",
			"exitCode":   1,
			"outputHead": "error: nothing to commit",
		},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("log-cli: %v", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result = %T, want map[string]any", result)
	}
	if m["ok"] != true || m["action"] != "log-cli" {
		t.Errorf("result = %v, want ok=true action=log-cli", m)
	}

	path := filepath.Join(root, paths.DataDir, "evidence", "cli-executions.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading evidence file: %v", err)
	}
	var entry CLIEvidenceEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &entry); err != nil {
		t.Fatalf("unmarshal evidence entry: %v", err)
	}
	if entry.Pipeline != "ship" {
		t.Errorf("Pipeline = %q, want ship", entry.Pipeline)
	}
	if entry.Step != "commit" {
		t.Errorf("Step = %q, want commit", entry.Step)
	}
	if entry.Branch != "release/1.2" {
		t.Errorf("Branch = %q, want release/1.2", entry.Branch)
	}
	if entry.Command != "git commit -m \"fix\"" {
		t.Errorf("Command = %q, want the git commit invocation", entry.Command)
	}
	if entry.ExitCode != 1 {
		t.Errorf("ExitCode = %d, want 1", entry.ExitCode)
	}
	if entry.OutputHead != "error: nothing to commit" {
		t.Errorf("OutputHead = %q, want the stubbed error text", entry.OutputHead)
	}
	if entry.Wave != nil {
		t.Errorf("Wave = %v, want nil (ship pipeline has no wave concept)", entry.Wave)
	}
}

// TestShipState_LogCLI_MissingExitCodeDefaultsToZero exercises
// detailIntPtr's nil-vs-set distinction from the caller's side: when
// "exitCode" is absent from Detail entirely (as opposed to explicitly
// present and 0), shipStateLogCLI must not error and must record ExitCode 0.
func TestShipState_LogCLI_MissingExitCodeDefaultsToZero(t *testing.T) {
	root := t.TempDir()

	_, err := shipState(root, root, ShipStateIn{
		Action: "log-cli",
		Detail: map[string]any{
			"branch":  "main",
			"command": "echo hi",
		},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("log-cli without exitCode: %v", err)
	}

	path := filepath.Join(root, paths.DataDir, "evidence", "cli-executions.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading evidence file: %v", err)
	}
	var entry CLIEvidenceEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &entry); err != nil {
		t.Fatalf("unmarshal evidence entry: %v", err)
	}
	if entry.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0 when omitted from Detail", entry.ExitCode)
	}
}

// TestShipState_LogCLI_NoBranchNoGitRepo confirms branch resolution failure
// (no explicit branch in Detail, workDir not a git repo) propagates
// unwrapped as the *mcpserver.DomainError execResolveBranch produces,
// rather than being swallowed or re-wrapped as an InfraError.
func TestShipState_LogCLI_NoBranchNoGitRepo(t *testing.T) {
	root := t.TempDir()

	_, err := shipState(root, root, ShipStateIn{
		Action: "log-cli",
		Detail: map[string]any{"command": "echo hi"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("expected error when branch cannot be resolved")
	}
	if !isDomainError(err) {
		t.Errorf("error = %v (%T), want DomainError", err, err)
	}
}

// TestShipState_LogCLI_AppendFailure forces appendCLIEvidence to fail (a
// regular file sits where the evidence directory must be created) and
// confirms shipStateLogCLI wraps it as an *mcpserver.InfraError with a
// "log-cli: " prefixed message.
func TestShipState_LogCLI_AppendFailure(t *testing.T) {
	root := t.TempDir()

	evidenceDir := filepath.Join(root, paths.DataDir, "evidence")
	if err := os.MkdirAll(filepath.Dir(evidenceDir), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(evidenceDir, []byte("not a directory"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	_, err := shipState(root, root, ShipStateIn{
		Action: "log-cli",
		Detail: map[string]any{"branch": "main", "command": "go vet ./..."},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("expected error when evidence directory cannot be created")
	}

	var infraErr *mcpserver.InfraError
	if !errors.As(err, &infraErr) {
		t.Fatalf("expected *mcpserver.InfraError, got %T: %v", err, err)
	}
	if !strings.HasPrefix(infraErr.Msg, "log-cli:") {
		t.Errorf("Msg = %q, want log-cli: prefix", infraErr.Msg)
	}
}

// shipStateDispatcherActions parses ship_state.go and returns every case
// label of the shipState dispatcher switch — the one switch on in.Action
// that has a default clause. The detail-level validation switch above it
// switches on in.Action too, but has no default, so it is skipped.
//
// Reading the labels from the source instead of restating them keeps the
// two tests below honest: adding a case to the dispatcher without touching
// the enum tag or the unknown-action hint fails them.
func shipStateDispatcherActions(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "ship_state.go", nil, 0)
	if err != nil {
		t.Fatalf("parse ship_state.go: %v", err)
	}

	var actions []string
	ast.Inspect(f, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		sel, ok := sw.Tag.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Action" {
			return true
		}
		hasDefault := false
		for _, stmt := range sw.Body.List {
			if cc, isCase := stmt.(*ast.CaseClause); isCase && cc.List == nil {
				hasDefault = true
			}
		}
		if !hasDefault {
			return true
		}
		for _, stmt := range sw.Body.List {
			cc, isCase := stmt.(*ast.CaseClause)
			if !isCase {
				continue
			}
			for _, expr := range cc.List {
				bl, isLit := expr.(*ast.BasicLit)
				if !isLit || bl.Kind != token.STRING {
					continue
				}
				name, uerr := strconv.Unquote(bl.Value)
				if uerr != nil {
					t.Fatalf("unquote case label %s: %v", bl.Value, uerr)
				}
				actions = append(actions, name)
			}
		}
		return true
	})

	if len(actions) == 0 {
		t.Fatal("found no dispatcher case labels in ship_state.go")
	}
	return actions
}

// TestShipStateActionEnumCoversDispatcher pins the jsonschema enum tag on
// ShipStateIn.Action to the dispatcher's own case labels. Without this the
// schema can advertise fewer actions than the tool accepts, which is how
// next, todos and the five history/deferred actions stayed hidden from
// callers while ship/SKILL.md called them.
func TestShipStateActionEnumCoversDispatcher(t *testing.T) {
	field, ok := reflect.TypeOf(ShipStateIn{}).FieldByName("Action")
	if !ok {
		t.Fatal("ShipStateIn has no Action field")
	}

	tagged := map[string]bool{}
	for _, part := range strings.Split(field.Tag.Get("jsonschema"), ",") {
		if v, found := strings.CutPrefix(strings.TrimSpace(part), "enum="); found {
			tagged[v] = true
		}
	}
	if len(tagged) == 0 {
		t.Fatal("Action has no jsonschema enum= entries")
	}

	actions := shipStateDispatcherActions(t)
	for _, a := range actions {
		if !tagged[a] {
			t.Errorf("dispatcher accepts action %q but the enum tag omits it", a)
		}
		delete(tagged, a)
	}
	for extra := range tagged {
		t.Errorf("enum tag advertises action %q that the dispatcher does not accept", extra)
	}

	desc := field.Tag.Get("jsonschema_description")
	for _, a := range actions {
		if !strings.Contains(desc, a) {
			t.Errorf("Action description omits accepted action %q", a)
		}
	}
}

// TestShipStateUnknownActionHintListsEveryAction pins the default case's
// recovery text to the dispatcher's case labels, so a caller who mistypes
// an action name is shown a complete list rather than a partial one.
func TestShipStateUnknownActionHintListsEveryAction(t *testing.T) {
	_, err := shipState(t.TempDir(), t.TempDir(), ShipStateIn{Action: "defered_add"}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("expected an error for an unknown action")
	}
	if got := errorClassOf(err); got != "domain" {
		t.Errorf("error class = %q, want domain", got)
	}

	hint := suggestionOf(err)
	for _, a := range shipStateDispatcherActions(t) {
		if !strings.Contains(hint, a) {
			t.Errorf("unknown-action hint omits accepted action %q: %s", a, hint)
		}
	}
}

// TestShipStateGCRejectsMistypedDryRun covers the guard that keeps a
// mistyped flag from turning a dry run into a real delete: detailBool
// reports false for any non-bool, so without the guard {"dryRun":"true"}
// would fall through and sweep the state directory.
func TestShipStateGCRejectsMistypedDryRun(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	stale := filepath.Join(dir, paths.DataDir, paths.RunsSubdir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, stale, `{}`)
	setStateFileMtime(t, stale, 30*24*time.Hour)

	_, err := shipState(dir, dir, ShipStateIn{
		Action: "gc",
		Detail: map[string]any{"dryRun": "true"},
	}, fixedNow(time.Now()))
	if err == nil {
		t.Fatal("expected an error for a string dryRun value")
	}
	if got := errorClassOf(err); got != "domain" {
		t.Errorf("error class = %q, want domain", got)
	}
	var domainErr *mcpserver.DomainError
	if errors.As(err, &domainErr) && !strings.Contains(domainErr.Msg, "detail.dryRun") {
		t.Errorf("Msg = %q, want it to name detail.dryRun", domainErr.Msg)
	}
	if hint := suggestionOf(err); !strings.Contains(hint, "detail.dryRun") {
		t.Errorf("Suggestion = %q, want it to name detail.dryRun", hint)
	}

	if _, statErr := os.Stat(stale); statErr != nil {
		t.Errorf("stale state file was deleted despite the rejected dryRun: %v", statErr)
	}
}

// ---------------------------------------------------------------------------
// healing_record
// ---------------------------------------------------------------------------

// healingCall runs one healing_record call on branch with detail and returns
// the narration summary.
func healingCall(t *testing.T, dir, branch string, detail map[string]any) string {
	t.Helper()
	d := map[string]any{"branch": branch}
	for k, v := range detail {
		d[k] = v
	}
	out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d},
		fixedNow(time.Date(2026, 9, 30, 1, 2, 3, 0, time.UTC)))
	if err != nil {
		t.Fatalf("healing_record %v: %v", detail, err)
	}
	n, ok := out.(ShipHealingRecordOut)
	if !ok {
		t.Fatalf("healing_record output = %T, want ShipHealingRecordOut", out)
	}
	return n.Summary
}

// TestShipStateHealingRecord_EchoesRecord pins the response fields a caller
// uses to check what was stored: kind, written, and the record itself with
// its generated recordedAt. A duplicate echoes the stored record with
// written:false. Every kind returns next.
func TestShipStateHealingRecord_EchoesRecord(t *testing.T) {
	branch := "feat/heal-echo"
	dir, path := deferFixture(t, branch)
	at := time.Date(2026, 9, 30, 1, 2, 3, 0, time.UTC)
	call := func() ShipHealingRecordOut {
		t.Helper()
		d := healingFixedDetail(map[string]any{"branch": branch})
		out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(at))
		if err != nil {
			t.Fatalf("healing_record: %v", err)
		}
		n, ok := out.(ShipHealingRecordOut)
		if !ok {
			t.Fatalf("healing_record output = %T, want ShipHealingRecordOut", out)
		}
		return n
	}

	first := call()
	if first.Kind != "fixed" || !first.Written {
		t.Errorf("first call kind=%q written=%v, want fixed/true", first.Kind, first.Written)
	}
	want := map[string]any{
		"origin": "local-review", "severity": "high", "file": "a.go", "line": 42,
		"title": "unchecked error", "recordedAt": "2026-09-30T01:02:03Z",
	}
	if !reflect.DeepEqual(first.Record, want) {
		t.Errorf("record = %#v, want %#v", first.Record, want)
	}
	stored, _ := healingData(t, path)["fixed"].([]any)
	if len(stored) != 1 {
		t.Fatalf("fixed has %d records, want 1", len(stored))
	}
	if s, _ := stored[0].(map[string]any); s["recordedAt"] != first.Record["recordedAt"] {
		t.Errorf("stored recordedAt = %v, echoed %v — want equal", s["recordedAt"], first.Record["recordedAt"])
	}

	at = at.Add(time.Hour)
	dup := call()
	if dup.Written {
		t.Error("duplicate call written = true, want false")
	}
	if dup.Record["title"] != "unchecked error" || dup.Record["recordedAt"] != "2026-09-30T01:02:03Z" {
		t.Errorf("duplicate record = %v, want the stored record echoed", dup.Record)
	}
	wantFixNext(t, first, "Fix recorded. Continue the fix pass.")
	wantFixNext(t, dup, "Fix already recorded. Continue the fix pass.")
	for _, tc := range []struct {
		detail          map[string]any
		wantID, wantMsg string
	}{
		{map[string]any{"kind": "review-total", "total": float64(3), "dimensions": float64(2)},
			"continue-after-review-total", "Review total stored. Run the per-finding review routing."},
		{healingHardenedDetail(nil), "continue-harden", "Harden record stored. " + healingHardenedDoneNext},
	} {
		tc.detail["branch"] = branch
		out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: tc.detail}, fixedNow(at))
		if err != nil {
			t.Fatalf("healing_record %s: %v", tc.detail["kind"], err)
		}
		n, _ := out.(ShipHealingRecordOut)
		if n.Next == nil || n.Next.ID != tc.wantID || n.Next.Instruction != tc.wantMsg {
			t.Errorf("%s next = %+v, want id %q instruction %q", tc.detail["kind"], n.Next, tc.wantID, tc.wantMsg)
		}
	}
}

// healingData reads data.healing back from the state file.
func healingData(t *testing.T, path string) map[string]any {
	t.Helper()
	h, _ := readStateData(t, path)["healing"].(map[string]any)
	return h
}

func healingFixedDetail(overrides map[string]any) map[string]any {
	d := map[string]any{
		"kind": "fixed", "origin": "local-review", "severity": "high",
		"file": "a.go", "line": float64(42), "title": "unchecked error",
	}
	for k, v := range overrides {
		d[k] = v
	}
	return d
}

func healingHardenedDetail(overrides map[string]any) map[string]any {
	d := map[string]any{
		"kind": "hardened", "phase": "done", "trigger": "review cluster: unchecked errors",
		"classification": "user-code",
		"applied": []any{map[string]any{
			"surface": "plan-guardrails", "action": "add", "targetFile": "/wt/.sdlc-v2/config.toml",
		}},
		"skipped": float64(1),
	}
	for k, v := range overrides {
		d[k] = v
	}
	return d
}

func healingFixProgressDetail(overrides map[string]any) map[string]any {
	d := healingFixedDetail(map[string]any{"kind": "fix-progress", "status": "queued"})
	for k, v := range overrides {
		d[k] = v
	}
	return d
}

// fixProgressCall runs one fix-progress healing_record call on branch at the
// time at and returns the full response.
func fixProgressCall(t *testing.T, dir, branch string, at time.Time, overrides map[string]any) ShipHealingRecordOut {
	t.Helper()
	d := healingFixProgressDetail(overrides)
	d["branch"] = branch
	out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(at))
	if err != nil {
		t.Fatalf("healing_record fix-progress %v: %v", overrides, err)
	}
	n, ok := out.(ShipHealingRecordOut)
	if !ok {
		t.Fatalf("healing_record output = %T, want ShipHealingRecordOut", out)
	}
	return n
}

// seedFixProgress sets data.healing.fixProgress in the state file to v.
func seedFixProgress(t *testing.T, path string, v any) {
	t.Helper()
	data := readStateData(t, path)
	data["healing"] = map[string]any{"fixProgress": v}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// wantFixNext checks the next field of a fix-progress response.
func wantFixNext(t *testing.T, out ShipHealingRecordOut, instruction string) {
	t.Helper()
	if out.Next == nil {
		t.Fatalf("next = nil, want id %q instruction %q", "continue-fix-pass", instruction)
	}
	if out.Next.ID != "continue-fix-pass" || out.Next.Instruction != instruction {
		t.Errorf("next = %+v, want id %q instruction %q", *out.Next, "continue-fix-pass", instruction)
	}
}

// TestShipStateHealingRecord_FixProgressTransitions walks the upsert rows of
// the fix-progress decisions table: new key, new status, same status (a new
// severity included), a stored final status against queued or fixing, and
// deferred over failed. Every row checks the echoed record against the
// record as stored, written or not.
func TestShipStateHealingRecord_FixProgressTransitions(t *testing.T) {
	t1 := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 10, 10, 10, 2, 13, 0, time.UTC)
	cases := []struct {
		name        string
		stored      string // "" = no stored record
		incoming    string
		wantStatus  string
		wantWritten bool
		wantNarr    string
		wantNext    string
	}{
		{"new key", "", "fixing", "fixing", true, ": recorded", "Status stored. Continue the fix pass."},
		{"new status", "queued", "fixing", "fixing", true, ": recorded", "Status stored. Continue the fix pass."},
		{"same status with a new severity", "fixing", "fixing", "fixing", false, ": already recorded — no change", "No change needed. Continue the fix pass."},
		{"deferred over failed", "failed", "deferred", "failed", false, ": kept failed", "The fix keeps status failed. Continue the fix pass."},
		{"failed over deferred", "deferred", "failed", "failed", true, ": recorded", "Status stored. Continue the fix pass."},
		{"queued over fixed", "fixed", "queued", "fixed", false, ": kept fixed", "The fix keeps status fixed. Continue the fix pass."},
		{"fixing over failed", "failed", "fixing", "failed", false, ": kept failed", "The fix keeps status failed. Continue the fix pass."},
		{"queued over deferred", "deferred", "queued", "deferred", false, ": kept deferred", "The fix keeps status deferred. Continue the fix pass."},
		{"failed over fixed", "fixed", "failed", "failed", true, ": recorded", "Status stored. Continue the fix pass."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/heal-fix-progress"
			dir, path := deferFixture(t, branch)
			// A record with another key stays untouched in every case.
			fixProgressCall(t, dir, branch, t1, map[string]any{"title": "other finding", "status": "queued"})
			if tc.stored != "" {
				fixProgressCall(t, dir, branch, t1, map[string]any{"status": tc.stored, "severity": "low"})
			}
			out := fixProgressCall(t, dir, branch, t2, map[string]any{"status": tc.incoming})
			if !strings.HasSuffix(out.Summary, tc.wantNarr) {
				t.Errorf("summary = %q, want suffix %q", out.Summary, tc.wantNarr)
			}
			if out.Kind != "fix-progress" || out.Written != tc.wantWritten {
				t.Errorf("kind=%q written=%v, want fix-progress/%v", out.Kind, out.Written, tc.wantWritten)
			}
			wantFixNext(t, out, tc.wantNext)

			progress, _ := healingData(t, path)["fixProgress"].([]any)
			if len(progress) != 2 {
				t.Fatalf("fixProgress has %d records, want 2: %v", len(progress), progress)
			}
			other, _ := progress[0].(map[string]any)
			if other["title"] != "other finding" || other["status"] != "queued" {
				t.Errorf("unrelated record = %v, want title %q status queued", other, "other finding")
			}
			wantFirst, wantUpdated, wantSeverity := t1.Format(time.RFC3339), t2.Format(time.RFC3339), "high"
			switch {
			case tc.stored == "":
				wantFirst = t2.Format(time.RFC3339)
			case !tc.wantWritten:
				wantUpdated, wantSeverity = t1.Format(time.RFC3339), "low"
			}
			want := map[string]any{
				"origin": "local-review", "severity": wantSeverity, "file": "a.go", "line": float64(42),
				"title": "unchecked error", "status": tc.wantStatus, "firstAt": wantFirst, "updatedAt": wantUpdated,
			}
			if rec, _ := progress[1].(map[string]any); !reflect.DeepEqual(rec, want) {
				t.Errorf("stored record = %#v, want %#v", rec, want)
			}
			// The echo is the record as stored. A written record still holds
			// the Go int line it was built with; a stored one was read back
			// from JSON and holds a float64.
			echo := maps.Clone(out.Record)
			if n, ok := echo["line"].(int); ok {
				echo["line"] = float64(n)
			}
			if !reflect.DeepEqual(echo, want) {
				t.Errorf("echoed record = %#v, want the record as stored %#v", out.Record, want)
			}
		})
	}
}

// TestShipStateHealingRecord_FixProgressNoLine pins the upsert key for a
// finding with no line: an omitted line on both calls matches the stored
// null line, so the second call updates the one record.
func TestShipStateHealingRecord_FixProgressNoLine(t *testing.T) {
	branch := "feat/heal-fix-no-line"
	dir, path := deferFixture(t, branch)
	fixProgressCall(t, dir, branch, time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC), map[string]any{"line": nil, "status": "queued"})
	out := fixProgressCall(t, dir, branch, time.Date(2026, 10, 10, 10, 1, 0, 0, time.UTC), map[string]any{"line": nil, "status": "fixing"})
	if !out.Written || !strings.HasSuffix(out.Summary, ": recorded") {
		t.Errorf("second call written=%v summary=%q, want an update", out.Written, out.Summary)
	}
	progress, _ := healingData(t, path)["fixProgress"].([]any)
	if len(progress) != 1 {
		t.Fatalf("fixProgress has %d records, want 1: %v", len(progress), progress)
	}
	rec, _ := progress[0].(map[string]any)
	if line, present := rec["line"]; !present || line != nil {
		t.Errorf("line = %#v (present %v), want a stored null", line, present)
	}
	if rec["status"] != "fixing" || rec["firstAt"] != "2026-10-10T10:00:00Z" || rec["updatedAt"] != "2026-10-10T10:01:00Z" {
		t.Errorf("record = %v, want status fixing, the first firstAt and the new updatedAt", rec)
	}
}

// TestShipStateHealingRecord_FixProgressBadFirstAt pins the replace path
// when the stored record has no usable firstAt: the record takes the time of
// the call for both firstAt and updatedAt.
func TestShipStateHealingRecord_FixProgressBadFirstAt(t *testing.T) {
	for name, firstAt := range map[string]any{"absent": nil, "empty": "", "not a string": float64(7)} {
		t.Run(name, func(t *testing.T) {
			branch := "feat/heal-fix-first-at"
			dir, path := deferFixture(t, branch)
			stored := map[string]any{
				"origin": "local-review", "severity": "high", "file": "a.go", "line": float64(42),
				"title": "unchecked error", "status": "queued", "updatedAt": "2026-10-10T09:00:00Z",
			}
			if firstAt != nil {
				stored["firstAt"] = firstAt
			}
			seedFixProgress(t, path, []any{stored})
			out := fixProgressCall(t, dir, branch, time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC), map[string]any{"status": "fixing"})
			if !out.Written {
				t.Fatalf("written = false, want true (%s)", out.Summary)
			}
			progress, _ := healingData(t, path)["fixProgress"].([]any)
			rec, _ := progress[0].(map[string]any)
			if rec["firstAt"] != "2026-10-10T10:00:00Z" || rec["updatedAt"] != "2026-10-10T10:00:00Z" {
				t.Errorf("record = %v, want firstAt and updatedAt at the call time", rec)
			}
		})
	}
}

// TestShipStateHealingRecord_FixProgressCap pins the 200-record cap: a new key
// is rejected, an existing key still updates, and an entry that is not an
// object is kept as it is and counts toward the cap.
func TestShipStateHealingRecord_FixProgressCap(t *testing.T) {
	branch := "feat/heal-fix-cap"
	dir, path := deferFixture(t, branch)
	seeded := []any{"not an object"}
	for i := 1; len(seeded) < healingFixProgressMax; i++ {
		seeded = append(seeded, map[string]any{
			"origin": "local-review", "severity": "low", "file": "a.go", "line": float64(i),
			"title": "unchecked error", "status": "queued",
			"firstAt": "2026-10-10T09:00:00Z", "updatedAt": "2026-10-10T09:00:00Z",
		})
	}
	seedFixProgress(t, path, seeded)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	d := healingFixProgressDetail(map[string]any{"branch": branch, "line": float64(9999)})
	_, err = shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
	if !isDomainError(err) {
		t.Fatalf("error = %v (%T), want DomainError", err, err)
	}
	if want := "healing_record: data.healing.fixProgress holds 200 records — the cap for one run"; err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
	if want := "Do not retry. Continue the fix pass without more fix-progress calls for this run."; suggestionOf(err) != want {
		t.Errorf("suggestion = %q, want %q", suggestionOf(err), want)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("state file changed although the call was rejected")
	}

	// An existing key at the cap still updates.
	out := fixProgressCall(t, dir, branch, time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC),
		map[string]any{"line": float64(1), "status": "fixed"})
	if !out.Written {
		t.Fatalf("update at the cap: written = false, want true (%s)", out.Summary)
	}
	progress, _ := healingData(t, path)["fixProgress"].([]any)
	if len(progress) != healingFixProgressMax {
		t.Fatalf("fixProgress has %d records, want %d", len(progress), healingFixProgressMax)
	}
	if progress[0] != "not an object" {
		t.Errorf("non-object entry = %#v, want it kept unchanged", progress[0])
	}
	if rec, _ := progress[1].(map[string]any); rec["status"] != "fixed" || rec["firstAt"] != "2026-10-10T09:00:00Z" {
		t.Errorf("updated record = %v, want status fixed and the stored firstAt", rec)
	}
}

// TestShipStateHealingRecord_FixProgressNotAList pins the DataError for a
// damaged data.healing: a list key that is not a list, or a data.healing
// that is not an object. The error names the state file and the repair, and
// nothing is written.
func TestShipStateHealingRecord_FixProgressNotAList(t *testing.T) {
	cases := []struct {
		name    string
		healing any
		detail  map[string]any
		key     string // "" = data.healing itself
		kind    string
	}{
		{"fixProgress", map[string]any{"fixProgress": "oops"}, healingFixProgressDetail(nil), "fixProgress", "fix-progress"},
		{"fixed", map[string]any{"fixed": map[string]any{}}, healingFixedDetail(nil), "fixed", "fixed"},
		{"hardened", map[string]any{"hardened": "oops"}, healingHardenedDetail(nil), "hardened", "hardened"},
		{"healing", []any{"oops"}, healingFixProgressDetail(nil), "", "fix-progress"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/heal-fix-damaged"
			dir, path := deferFixture(t, branch)
			data := readStateData(t, path)
			data["healing"] = tc.healing
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			d := maps.Clone(tc.detail)
			d["branch"] = branch
			_, err = shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
			var de *mcpserver.DataError
			if !errors.As(err, &de) {
				t.Fatalf("error = %v (%T), want DataError", err, err)
			}
			field, shape, repair := "data.healing."+tc.key, "is not a list", "[]"
			if tc.key == "" {
				field, shape, repair = "data.healing", "is not an object", "{}"
			}
			file := filepath.Base(path)
			if !strings.HasPrefix(de.Msg, "healing_record: "+field+" in ") ||
				!strings.HasSuffix(de.Msg, file+" "+shape+" — the ship state is damaged") {
				t.Errorf("message = %q, want %s, the state file %s and %q", de.Msg, field, file, shape)
			}
			wantSugg := "Do not retry. Continue without more " + tc.kind + " calls in this run. Tell the user to repair the ship state file "
			wantRepair := file + ": set " + field + " to " + repair + " or remove the key."
			if !strings.HasPrefix(de.Suggestion, wantSugg) || !strings.HasSuffix(de.Suggestion, wantRepair) {
				t.Errorf("suggestion = %q, want prefix %q and suffix %q", de.Suggestion, wantSugg, wantRepair)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(raw, after) {
				t.Error("state file changed although the call failed")
			}
		})
	}
}

// TestShipStateHealingRecord_FixProgressNull pins that a stored null is not a
// list either: the call fails with the same DataError and writes nothing.
func TestShipStateHealingRecord_FixProgressNull(t *testing.T) {
	branch := "feat/heal-fix-null"
	dir, path := deferFixture(t, branch)
	seedFixProgress(t, path, nil)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d := healingFixProgressDetail(map[string]any{"branch": branch})
	_, err = shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
	var de *mcpserver.DataError
	if !errors.As(err, &de) {
		t.Fatalf("error = %v (%T), want DataError", err, err)
	}
	if de.Suggestion == "" {
		t.Error("DataError has no Suggestion")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("state file changed although the call failed")
	}
}

// TestShipStateHealingRecord_FixProgressNoLiveRun pins that fix-progress
// writes nothing without a live run and tells the fix pass to stop calling.
func TestShipStateHealingRecord_FixProgressNoLiveRun(t *testing.T) {
	const want = "No live ship run, so the status is not stored. Continue without fix-progress calls."

	t.Run("no ship state", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feat/heal-fix-none")
		out := fixProgressCall(t, dir, "feat/heal-fix-none", time.Now(), nil)
		if out.Written || !strings.HasSuffix(out.Summary, healingNarrNoLiveRun) {
			t.Errorf("written=%v summary=%q, want false and the no-live-run narration", out.Written, out.Summary)
		}
		wantFixNext(t, out, want)
		if st, err := state.Find(dir, "ship", "feat/heal-fix-none"); err != nil || st != nil {
			t.Errorf("state.Find = %v, %v — want no ship state created", st, err)
		}
	})

	t.Run("pipelineCompletedAt set", func(t *testing.T) {
		branch := "feat/heal-fix-done"
		dir, path := deferFixture(t, branch)
		data := readStateData(t, path)
		data["pipelineCompletedAt"] = "2026-10-10T00:00:00Z"
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		out := fixProgressCall(t, dir, branch, time.Now(), nil)
		if out.Written {
			t.Error("written = true, want false for a completed run")
		}
		wantFixNext(t, out, want)
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, after) {
			t.Error("state file changed — a completed run must not be written")
		}
	})
}

// TestShipStateHealingRecord_FixProgressLeavesFixed pins that fix-progress
// writes change neither data.healing.fixed nor reportData.reviewLedger.fixed.
func TestShipStateHealingRecord_FixProgressLeavesFixed(t *testing.T) {
	branch := "feat/heal-fix-ledger"
	dir, path := deferFixture(t, branch)
	healingCall(t, dir, branch, map[string]any{"kind": "review-total", "total": float64(4), "dimensions": float64(2)})
	healingCall(t, dir, branch, healingFixedDetail(nil))
	fixedBefore := healingData(t, path)["fixed"]

	at := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC)
	fixProgressCall(t, dir, branch, at, map[string]any{"status": "fixed"})
	fixProgressCall(t, dir, branch, at, map[string]any{"title": "second", "status": "fixed"})
	fixProgressCall(t, dir, branch, at, map[string]any{"title": "third", "origin": "pr-comment", "status": "fixed"})

	if after := healingData(t, path)["fixed"]; !reflect.DeepEqual(after, fixedBefore) {
		t.Errorf("healing.fixed = %v, want it unchanged: %v", after, fixedBefore)
	}
	out, err := shipState(dir, dir, ShipStateIn{Action: "read", Detail: map[string]any{"branch": branch}}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	rd, ok := out.(map[string]any)["reportData"].(ShipReportData)
	if !ok {
		t.Fatalf("reportData missing or wrong type: %#v", out)
	}
	if rd.ReviewLedger == nil || rd.ReviewLedger.Fixed != 1 {
		t.Errorf("ReviewLedger = %+v, want Fixed 1 (fix-progress records do not count)", rd.ReviewLedger)
	}
	if progress, _ := rd.Healing["fixProgress"].([]any); len(progress) != 3 {
		t.Errorf("Healing.fixProgress = %v, want the 3 records verbatim", rd.Healing["fixProgress"])
	}
}

// TestShipStateHealingRecord_FixFinalInStatuses pins that every final fix
// status is an accepted fix status.
func TestShipStateHealingRecord_FixFinalInStatuses(t *testing.T) {
	for _, s := range healingFixFinal {
		if !slices.Contains(healingFixStatuses, s) {
			t.Errorf("final status %q is not in healingFixStatuses %v", s, healingFixStatuses)
		}
	}
}

func TestShipStateHealingRecord_ReviewTotalSetsAndReplaces(t *testing.T) {
	branch := "feat/heal-total"
	dir, path := deferFixture(t, branch)

	summary := healingCall(t, dir, branch, map[string]any{"kind": "review-total", "total": float64(14), "dimensions": float64(5)})
	if !strings.Contains(summary, "recorded") {
		t.Errorf("summary = %q, want it to say recorded", summary)
	}
	rt, _ := healingData(t, path)["reviewTotal"].(map[string]any)
	if rt["total"] != float64(14) || rt["dimensions"] != float64(5) || rt["recordedAt"] != "2026-09-30T01:02:03Z" {
		t.Fatalf("reviewTotal = %v, want total 14, dimensions 5, recordedAt 2026-09-30T01:02:03Z", rt)
	}

	// A second call replaces the value; zero is a valid total.
	healingCall(t, dir, branch, map[string]any{"kind": "review-total", "total": float64(0), "dimensions": float64(3)})
	rt, _ = healingData(t, path)["reviewTotal"].(map[string]any)
	if rt["total"] != float64(0) || rt["dimensions"] != float64(3) {
		t.Errorf("reviewTotal after second call = %v, want total 0, dimensions 3", rt)
	}
}

func TestShipStateHealingRecord_FixedAppendsAndDedupes(t *testing.T) {
	branch := "feat/heal-fixed"
	dir, path := deferFixture(t, branch)

	if s := healingCall(t, dir, branch, healingFixedDetail(map[string]any{"severity": "HIGH"})); !strings.HasSuffix(s, ": recorded") {
		t.Errorf("first fixed summary = %q, want suffix %q", s, ": recorded")
	}
	// Same (origin, file, line, title) with a different severity is a duplicate.
	if s := healingCall(t, dir, branch, healingFixedDetail(map[string]any{"severity": "low"})); !strings.Contains(s, "already recorded — no change") {
		t.Errorf("duplicate fixed summary = %q, want %q", s, "already recorded — no change")
	}
	// Any change to the natural key is a new record.
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"line": float64(43)}))
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"origin": "pr-comment"}))
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"file": "b.go"}))
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"title": "other"}))
	// An absent line is its own key, and repeating it is a duplicate after the
	// JSON round trip stores it as null.
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"line": nil}))
	if s := healingCall(t, dir, branch, healingFixedDetail(map[string]any{"line": nil})); !strings.Contains(s, "already recorded — no change") {
		t.Errorf("duplicate no-line fixed summary = %q, want %q", s, "already recorded — no change")
	}

	fixed, _ := healingData(t, path)["fixed"].([]any)
	if len(fixed) != 6 {
		t.Fatalf("fixed has %d records, want 6: %v", len(fixed), fixed)
	}
	first, _ := fixed[0].(map[string]any)
	want := map[string]any{
		"origin": "local-review", "severity": "high", "file": "a.go", "line": float64(42),
		"title": "unchecked error", "recordedAt": "2026-09-30T01:02:03Z",
	}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("first fixed record = %v, want %v (severity lowercased, duplicate did not overwrite it)", first, want)
	}
	last, _ := fixed[5].(map[string]any)
	if v, ok := last["line"]; !ok || v != nil {
		t.Errorf("no-line record line = %v (present %v), want stored null", v, ok)
	}
}

// healingOut runs one healing_record call with detail at the time at and
// returns the full response.
func healingOut(t *testing.T, dir string, at time.Time, detail map[string]any) ShipHealingRecordOut {
	t.Helper()
	out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: detail}, fixedNow(at))
	if err != nil {
		t.Fatalf("healing_record %v: %v", detail["kind"], err)
	}
	n, ok := out.(ShipHealingRecordOut)
	if !ok {
		t.Fatalf("healing_record output = %T, want ShipHealingRecordOut", out)
	}
	return n
}

// fixedCall runs one kind fixed healing_record call on branch at the time at
// and returns the full response.
func fixedCall(t *testing.T, dir, branch string, at time.Time, overrides map[string]any) ShipHealingRecordOut {
	t.Helper()
	d := healingFixedDetail(overrides)
	d["branch"] = branch
	return healingOut(t, dir, at, d)
}

// seedHealing sets data.healing in the state file to healing.
func seedHealing(t *testing.T, path string, healing map[string]any) {
	t.Helper()
	data := readStateData(t, path)
	data["healing"] = healing
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// fixRowSeed returns a fixProgress row for the finding of healingFixedDetail
// with the given status, firstAt and updatedAt 2026-10-10T10:00:00Z, and the
// overrides applied.
func fixRowSeed(status string, overrides map[string]any) map[string]any {
	row := map[string]any{
		"origin": "local-review", "severity": "high", "file": "a.go", "line": float64(42),
		"title": "unchecked error", "status": status,
		"firstAt": "2026-10-10T10:00:00Z", "updatedAt": "2026-10-10T10:00:00Z",
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

// TestShipStateHealingRecord_FixedOutcomeTable walks the outcome table of a
// fixed call with no deferredId on a live run: the stored fix row, the
// narration, written, next and fixRow, for a new fixed record and for a
// repeat of a stored one. Every row checks the fixProgress list read back
// from disk, and that Record echoes the stored fixed entry.
func TestShipStateHealingRecord_FixedOutcomeTable(t *testing.T) {
	const old, stamp = "2026-10-10T10:00:00Z", "2026-10-13T10:07:00Z"
	at := time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC)
	const recorded, already = "Fix recorded. Continue the fix pass.", "Fix already recorded. Continue the fix pass."
	type outcome struct {
		name        string
		rows        []any // seeded fixProgress
		storedFixed bool  // a fixed record with the same key is stored
		want        []any // fixProgress after the call
		wantNarr    string
		wantWritten bool
		wantNext    string
		wantPrior   string // fixRow.prior; "" = no fixRow
	}
	var cases []outcome
	for _, status := range []string{"queued", "fixing", "failed", "deferred"} {
		rows := []any{fixRowSeed(status, nil)}
		want := []any{fixRowSeed("fixed", map[string]any{"updatedAt": stamp})}
		note := " Fix-progress row set to fixed (was " + status + ")."
		cases = append(cases,
			outcome{status + " row, new fixed record", rows, false, want, healingNarrRecorded, true,
				"Fix recorded." + note + " Continue the fix pass.", status},
			outcome{status + " row, repeat fixed record", rows, true, want, healingNarrRowFixed, true,
				"Fix already recorded." + note + " Continue the fix pass.", status},
		)
	}
	fixedRows := []any{fixRowSeed("fixed", nil)}
	otherFile := []any{fixRowSeed("queued", map[string]any{"file": "b.go"})}
	twoOpen := []any{fixRowSeed("queued", map[string]any{"title": "other one"}), fixRowSeed("fixing", map[string]any{"title": "other two"})}
	cases = append(cases,
		outcome{"fixed row, new fixed record", fixedRows, false, fixedRows, healingNarrRecorded, true, recorded, ""},
		outcome{"fixed row, repeat fixed record", fixedRows, true, fixedRows, healingNarrDuplicate, false, already, ""},
		outcome{"no matching row", otherFile, false, otherFile, healingNarrRecorded, true, recorded, ""},
		outcome{"two open rows on the line, other titles", twoOpen, false, twoOpen, healingNarrRecorded, true, recorded, ""},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/heal-fixed-table"
			dir, path := deferFixture(t, branch)
			healing := map[string]any{"fixProgress": tc.rows}
			if tc.storedFixed {
				healing["fixed"] = []any{map[string]any{
					"origin": "local-review", "severity": "high", "file": "a.go", "line": float64(42),
					"title": "unchecked error", "recordedAt": old,
				}}
			}
			seedHealing(t, path, healing)
			before := shipErrReadFile(t, path)

			out := fixedCall(t, dir, branch, at, nil)
			if out.Kind != "fixed" || out.Written != tc.wantWritten {
				t.Errorf("kind=%q written=%v, want fixed/%v", out.Kind, out.Written, tc.wantWritten)
			}
			if !strings.HasSuffix(out.Summary, ": "+tc.wantNarr) {
				t.Errorf("summary = %q, want suffix %q", out.Summary, ": "+tc.wantNarr)
			}
			wantFixNext(t, out, tc.wantNext)
			if out.DeferredID != "" || out.FixedInRun {
				t.Errorf("deferredId=%q fixedInRun=%v, want empty/false", out.DeferredID, out.FixedInRun)
			}
			var wantRow *ShipHealingFixRowOut
			if tc.wantPrior != "" {
				wantRow = &ShipHealingFixRowOut{Status: "fixed", Prior: tc.wantPrior, UpdatedAt: stamp}
			}
			if !reflect.DeepEqual(out.FixRow, wantRow) {
				t.Errorf("fixRow = %+v, want %+v", out.FixRow, wantRow)
			}

			got := healingData(t, path)
			if progress, _ := got["fixProgress"].([]any); !reflect.DeepEqual(progress, tc.want) {
				t.Errorf("fixProgress = %#v, want %#v", progress, tc.want)
			}
			fixed, _ := got["fixed"].([]any)
			if len(fixed) != 1 {
				t.Fatalf("fixed has %d records, want 1: %v", len(fixed), fixed)
			}
			wantAt := stamp
			if tc.storedFixed {
				wantAt = old
			}
			// Record always echoes the stored fixed entry; the row change is
			// in fixRow.
			if rec, _ := fixed[0].(map[string]any); rec["recordedAt"] != wantAt || out.Record["recordedAt"] != wantAt {
				t.Errorf("stored recordedAt = %v, echoed %v, want %s for both", rec["recordedAt"], out.Record["recordedAt"], wantAt)
			}
			if !tc.wantWritten {
				if after := shipErrReadFile(t, path); !bytes.Equal(before, after) {
					t.Error("state file changed although written = false")
				}
			}
		})
	}
}

// TestShipStateHealingRecord_FixedTitleFallback pins the match rules that a
// fixed call applies when the exact key finds no row: the only row with the
// same file, line and title (any origin, any status), else the only queued or
// fixing row with the same file and line. The matched row keeps its title.
func TestShipStateHealingRecord_FixedTitleFallback(t *testing.T) {
	const reworded = "reworded title"
	cases := []struct {
		name       string
		rows       []any
		wantStatus []string
	}{
		{"only queued row on the line", []any{fixRowSeed("queued", nil)}, []string{"fixed"}},
		{"only fixing row on the line", []any{fixRowSeed("fixing", nil)}, []string{"fixed"}},
		{"failed row on the line is not taken", []any{fixRowSeed("failed", nil)}, []string{"failed"}},
		{"deferred row on the line is not taken", []any{fixRowSeed("deferred", nil)}, []string{"deferred"}},
		{"queued row on another line", []any{fixRowSeed("queued", map[string]any{"line": float64(43)})}, []string{"queued"}},
		{"queued row in another file", []any{fixRowSeed("queued", map[string]any{"file": "b.go"})}, []string{"queued"}},
		{"queued row of another origin", []any{fixRowSeed("queued", map[string]any{"origin": "pr-comment"})}, []string{"fixed"}},
		{"same title of another origin, final status", []any{fixRowSeed("failed", map[string]any{"origin": "pr-comment", "title": reworded})}, []string{"fixed"}},
		{"open row and final row on the line", []any{fixRowSeed("failed", nil), fixRowSeed("queued", map[string]any{"title": "third"})}, []string{"failed", "fixed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/heal-fixed-title"
			dir, path := deferFixture(t, branch)
			seedFixProgress(t, path, tc.rows)

			out := fixedCall(t, dir, branch, time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC), map[string]any{"title": reworded})
			if !out.Written || !strings.HasSuffix(out.Summary, ": "+healingNarrRecorded) {
				t.Errorf("written=%v summary=%q, want a recorded write", out.Written, out.Summary)
			}
			progress, _ := healingData(t, path)["fixProgress"].([]any)
			if len(progress) != len(tc.rows) {
				t.Fatalf("fixProgress has %d rows, want %d", len(progress), len(tc.rows))
			}
			for i, raw := range progress {
				row, _ := raw.(map[string]any)
				seed, _ := tc.rows[i].(map[string]any)
				if row["status"] != tc.wantStatus[i] {
					t.Errorf("row %d status = %v, want %s", i, row["status"], tc.wantStatus[i])
				}
				if row["title"] != seed["title"] || row["firstAt"] != seed["firstAt"] || row["severity"] != seed["severity"] {
					t.Errorf("row %d = %v, want title, firstAt and severity of %v", i, row, seed)
				}
				wantUpdated := seed["updatedAt"]
				if row["status"] != seed["status"] {
					wantUpdated = "2026-10-13T10:07:00Z"
				}
				if row["updatedAt"] != wantUpdated {
					t.Errorf("row %d updatedAt = %v, want %v", i, row["updatedAt"], wantUpdated)
				}
			}
		})
	}
}

// TestShipStateHealingRecord_FixedAmbiguousLine pins that a fixed call with a
// title no row holds changes no row when two open rows share the line, and
// that the exact key still picks its row from rows with the same title.
func TestShipStateHealingRecord_FixedAmbiguousLine(t *testing.T) {
	branch := "feat/heal-fixed-ambiguous"
	at := time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC)

	t.Run("two open rows on the line", func(t *testing.T) {
		dir, path := deferFixture(t, branch)
		rows := []any{fixRowSeed("queued", map[string]any{"title": "one"}), fixRowSeed("fixing", map[string]any{"title": "two"})}
		seedFixProgress(t, path, rows)
		out := fixedCall(t, dir, branch, at, map[string]any{"title": "three"})
		if !out.Written || !strings.HasSuffix(out.Summary, ": "+healingNarrRecorded) {
			t.Errorf("written=%v summary=%q, want a recorded write", out.Written, out.Summary)
		}
		if progress, _ := healingData(t, path)["fixProgress"].([]any); !reflect.DeepEqual(progress, rows) {
			t.Errorf("fixProgress = %#v, want it unchanged: %#v", progress, rows)
		}
	})

	t.Run("exact key beats a same-title row of another origin", func(t *testing.T) {
		dir, path := deferFixture(t, branch)
		rows := []any{fixRowSeed("queued", map[string]any{"origin": "pr-comment"}), fixRowSeed("queued", nil)}
		seedFixProgress(t, path, rows)
		fixedCall(t, dir, branch, at, nil)
		progress, _ := healingData(t, path)["fixProgress"].([]any)
		if len(progress) != 2 {
			t.Fatalf("fixProgress has %d rows, want 2", len(progress))
		}
		other, _ := progress[0].(map[string]any)
		exact, _ := progress[1].(map[string]any)
		if other["status"] != "queued" || exact["status"] != "fixed" {
			t.Errorf("statuses = %v / %v, want queued (other origin) / fixed (exact key)", other["status"], exact["status"])
		}
	})
}

// TestShipStateHealingRecord_FixedNoFixProgress pins that a fixed call never
// creates a fixProgress row or key: with the key absent it stays absent, and
// an empty list stays empty.
func TestShipStateHealingRecord_FixedNoFixProgress(t *testing.T) {
	branch := "feat/heal-fixed-no-progress"
	at := time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC)

	t.Run("key absent", func(t *testing.T) {
		dir, path := deferFixture(t, branch)
		out := fixedCall(t, dir, branch, at, nil)
		if !out.Written || !strings.HasSuffix(out.Summary, ": "+healingNarrRecorded) {
			t.Errorf("written=%v summary=%q, want a recorded write", out.Written, out.Summary)
		}
		wantFixNext(t, out, "Fix recorded. Continue the fix pass.")
		healing := healingData(t, path)
		if _, has := healing["fixProgress"]; has {
			t.Errorf("healing = %v, want no fixProgress key", healing)
		}
		if fixed, _ := healing["fixed"].([]any); len(fixed) != 1 {
			t.Errorf("fixed = %v, want 1 record", fixed)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		dir, path := deferFixture(t, branch)
		seedFixProgress(t, path, []any{})
		fixedCall(t, dir, branch, at, nil)
		progress, has := healingData(t, path)["fixProgress"].([]any)
		if !has || len(progress) != 0 {
			t.Errorf("fixProgress = %v (list %v), want an empty list", progress, has)
		}
	})
}

// TestShipStateHealingRecord_FixedDamagedFixProgress pins that a fixed call
// with a fixProgress value that is not a list still writes the fixed record:
// the damaged value stays as it is, and the summary, next and warnings carry
// a warning that names the state file. With a deferredId the call also
// deletes the item files and sets fixedInRun.
func TestShipStateHealingRecord_FixedDamagedFixProgress(t *testing.T) {
	for name, damaged := range map[string]any{"string": "oops", "null": nil, "object": map[string]any{}} {
		for _, withID := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, deferredId %v", name, withID), func(t *testing.T) {
				branch := "feat/heal-fixed-damaged"
				var dir, path, id string
				if withID {
					dir, path, id = deferredFixedFixture(t, branch)
				} else {
					dir, path = deferFixture(t, branch)
				}
				seedFixProgress(t, path, damaged)

				var out ShipHealingRecordOut
				if withID {
					out = healingFixedOut(t, dir, branch, id, nil)
				} else {
					out = fixedCall(t, dir, branch, time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC), nil)
				}
				if !out.Written || out.FixRow != nil {
					t.Errorf("written=%v fixRow=%+v, want a write and no fixRow", out.Written, out.FixRow)
				}
				wantWarn := "Fix-progress row not updated: data.healing.fixProgress in " + path +
					" is not a list — the ship state is damaged. Tell the user to repair the ship state file " + path +
					" (set the damaged key to {} or [], or remove it)."
				if len(out.Warnings) != 1 || out.Warnings[0] != wantWarn {
					t.Errorf("warnings = %q, want [%q]", out.Warnings, wantWarn)
				}
				if !strings.HasSuffix(out.Summary, ". "+wantWarn) {
					t.Errorf("summary = %q, want suffix %q", out.Summary, ". "+wantWarn)
				}
				wantNext := "Fix recorded. Continue the fix pass. " + wantWarn
				if withID {
					wantNext = "deferred item " + id + " resolved. Continue the fix pass. " + wantWarn
				}
				wantFixNext(t, out, wantNext)

				healing := healingData(t, path)
				if !reflect.DeepEqual(healing["fixProgress"], damaged) {
					t.Errorf("fixProgress = %#v, want it unchanged: %#v", healing["fixProgress"], damaged)
				}
				if fixed, _ := healing["fixed"].([]any); len(fixed) != 1 {
					t.Errorf("fixed = %v, want 1 record", fixed)
				}
				if !withID {
					return
				}
				if files := itemFileNames(t, dir); len(files) != 0 {
					t.Errorf("item files = %v, want none after the fix", files)
				}
				if entry := deferredStateEntry(t, path, 0); entry["fixedInRun"] != true {
					t.Errorf("deferredFindings[0] = %v, want fixedInRun true", entry)
				}
			})
		}
	}
}

// TestShipStateHealingRecord_FixedDeferredIDSetsRow pins that a fixed call
// with a deferredId also sets the fix row to fixed, and that next still names
// the deferred item.
func TestShipStateHealingRecord_FixedDeferredIDSetsRow(t *testing.T) {
	branch := "feat/heal-deferred-row"
	dir, path, id := deferredFixedFixture(t, branch)
	seedFixProgress(t, path, []any{fixRowSeed("queued", nil)})

	out := healingFixedOut(t, dir, branch, id, nil)
	wantFixNext(t, out, "deferred item "+id+" resolved. Continue the fix pass.")
	progress, _ := healingData(t, path)["fixProgress"].([]any)
	if row, _ := progress[0].(map[string]any); row["status"] != "fixed" || row["updatedAt"] != "2026-10-12T04:00:00Z" {
		t.Errorf("row = %v, want status fixed and updatedAt 2026-10-12T04:00:00Z", row)
	}
}

// TestShipStateHealingRecord_KindNext walks the outcomes of the kinds that
// returned no next before: fixed with no live run and no deferredId,
// review-total and hardened. Each outcome pins the next id and instruction.
func TestShipStateHealingRecord_KindNext(t *testing.T) {
	const branch = "feat/heal-kind-next"
	at := time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC)
	reviewTotal := map[string]any{"kind": "review-total", "total": float64(3), "dimensions": float64(2)}
	started := healingHardenedDetail(map[string]any{"phase": "started"})
	done := healingHardenedDetail(nil)
	cases := []struct {
		name     string
		noLive   bool
		setup    []map[string]any // calls made before the checked call
		detail   map[string]any
		wantNarr string
		wantID   string
		wantMsg  string
	}{
		{"fixed, no live run", true, nil, healingFixedDetail(nil), healingNarrNoLiveRun,
			"continue-fix-pass", "No live ship run, so the fix is not stored. Continue the fix pass."},
		{"review-total stored", false, nil, reviewTotal, healingNarrRecorded,
			"continue-after-review-total", "Review total stored. Run the per-finding review routing."},
		{"review-total, no live run", true, nil, reviewTotal, healingNarrNoLiveRun,
			"continue-after-review-total", "No live ship run, so the review total is not stored. Run the per-finding review routing."},
		{"hardened started recorded", false, nil, started, healingNarrRecorded,
			"continue-harden", "Harden record stored. Continue the harden run. When it ends, record phase done with the same trigger."},
		{"hardened started repeat", false, []map[string]any{started}, started, healingNarrDuplicate,
			"continue-harden", "Harden record already stored. Continue the harden run. When it ends, record phase done with the same trigger."},
		{"hardened started, no live run", true, nil, started, healingNarrNoLiveRun,
			"continue-harden", "No live ship run, so the harden record is not stored. Continue the harden run. When it ends, record phase done with the same trigger."},
		{"hardened done recorded", false, nil, done, healingNarrRecorded,
			"continue-harden", "Harden record stored. " + healingHardenedDoneNext},
		{"hardened replaced started record", false, []map[string]any{started}, done, healingNarrReplaced,
			"continue-harden", "Harden record stored. " + healingHardenedDoneNext},
		{"hardened done repeat", false, []map[string]any{done}, done, healingNarrDuplicate,
			"continue-harden", "Harden record already stored. " + healingHardenedDoneNext},
		{"hardened done, no live run", true, nil, done, healingNarrNoLiveRun,
			"continue-harden", "No live ship run, so the harden record is not stored. " + healingHardenedDoneNext},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dir string
			if tc.noLive {
				dir = t.TempDir()
				initGitFixture(t, dir)
				gitCommit(t, dir, "initial")
				checkoutBranch(t, dir, branch)
			} else {
				dir, _ = deferFixture(t, branch)
			}
			call := func(detail map[string]any) ShipHealingRecordOut {
				d := maps.Clone(detail)
				d["branch"] = branch
				return healingOut(t, dir, at, d)
			}
			for _, s := range tc.setup {
				call(s)
			}
			out := call(tc.detail)
			if !strings.HasSuffix(out.Summary, ": "+tc.wantNarr) {
				t.Errorf("summary = %q, want suffix %q", out.Summary, ": "+tc.wantNarr)
			}
			if out.Next == nil || out.Next.ID != tc.wantID || out.Next.Instruction != tc.wantMsg {
				t.Errorf("next = %+v, want id %q instruction %q", out.Next, tc.wantID, tc.wantMsg)
			}
		})
	}
}

// TestHealingMatchFix walks the three match steps of healingMatchFix: the
// exact key, the only row with the file, line and title, and the only open
// row with the file and line. 0 or 2+ candidates at a step go to the next.
func TestHealingMatchFix(t *testing.T) {
	local, pr := healingOriginLocal, "pr-comment"
	row := func(origin, title, status string, line any) any {
		return map[string]any{"origin": origin, "file": "a.go", "line": line, "title": title, "status": status}
	}
	rec := func(origin, title string, line any) map[string]any {
		return map[string]any{"origin": origin, "file": "a.go", "line": line, "title": title}
	}
	cases := []struct {
		name      string
		list      []any
		rec       map[string]any
		useOrigin bool
		want      int
	}{
		{"empty list", nil, rec(local, "x", 42), true, -1},
		{"exact key", []any{row(local, "x", "queued", float64(42))}, rec(local, "x", 42), true, 0},
		{"exact key beats an earlier same-title row of another origin",
			[]any{row(pr, "x", "queued", float64(42)), row(local, "x", "queued", float64(42))}, rec(local, "x", 42), true, 1},
		{"origin ignored when useOrigin is false",
			[]any{row(pr, "x", "queued", float64(42))}, rec(local, "x", 42), false, 0},
		{"same title of two origins, both open: ambiguous",
			[]any{row(pr, "x", "queued", float64(42)), row(local, "x", "queued", float64(42))}, rec(local, "x", 42), false, -1},
		{"same title of two origins: the open row wins at step 3",
			[]any{row(pr, "x", "fixed", float64(42)), row(local, "x", "queued", float64(42))}, rec(local, "x", 42), false, 1},
		{"two identical exact keys fall through and stay ambiguous",
			[]any{row(local, "x", "queued", float64(42)), row(local, "x", "queued", float64(42))}, rec(local, "x", 42), true, -1},
		{"other title: the only fixing row", []any{row(local, "old", "fixing", float64(42))}, rec(local, "new", 42), true, 0},
		{"other title: a final row is not taken", []any{row(local, "old", "failed", float64(42))}, rec(local, "new", 42), true, -1},
		{"other title: two open rows",
			[]any{row(local, "one", "queued", float64(42)), row(local, "two", "fixing", float64(42))}, rec(local, "new", 42), true, -1},
		{"other title: one open row and one final row",
			[]any{row(local, "one", "failed", float64(42)), row(local, "two", "queued", float64(42))}, rec(local, "new", 42), true, 1},
		{"other line", []any{row(local, "x", "queued", float64(43))}, rec(local, "x", 42), true, -1},
		{"other file", []any{map[string]any{"origin": local, "file": "b.go", "line": float64(42), "title": "x", "status": "queued"}}, rec(local, "x", 42), true, -1},
		{"entries that are not objects are skipped",
			[]any{"text", 7, nil, row(local, "x", "queued", float64(42))}, rec(local, "x", 42), true, 3},
		{"no line on both", []any{row(local, "x", "queued", nil)}, rec(local, "x", nil), true, 0},
		{"record with a line, row without", []any{row(local, "x", "queued", nil)}, rec(local, "x", 42), true, -1},
		{"record without a line, row with a line", []any{row(local, "x", "queued", float64(42))}, rec(local, "x", nil), true, -1},
		{"row without a status string is not open",
			[]any{map[string]any{"origin": local, "file": "a.go", "line": float64(42), "title": "old"}}, rec(local, "new", 42), true, -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := healingMatchFix(tc.list, tc.rec, tc.useOrigin); got != tc.want {
				t.Errorf("healingMatchFix = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestHealingFixTransition pins every row of the transition table: the same
// status, a final status against queued or fixing, failed against deferred,
// and the changes that replace the stored status.
func TestHealingFixTransition(t *testing.T) {
	cases := []struct {
		stored, incoming string
		keep             bool
		narration        string
	}{
		{"queued", "queued", true, healingNarrDuplicate},
		{"fixed", "fixed", true, healingNarrDuplicate},
		{"fixed", "queued", true, healingNarrKept + "fixed"},
		{"failed", "fixing", true, healingNarrKept + "failed"},
		{"deferred", "queued", true, healingNarrKept + "deferred"},
		{"failed", "deferred", true, healingNarrKept + "failed"},
		{"queued", "fixing", false, ""},
		{"queued", "fixed", false, ""},
		{"fixing", "deferred", false, ""},
		{"failed", "fixed", false, ""},
		{"deferred", "fixed", false, ""},
		{"deferred", "failed", false, ""},
		{"fixed", "failed", false, ""},
		{"", "fixed", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.stored+" to "+tc.incoming, func(t *testing.T) {
			keep, narration := healingFixTransition(tc.stored, tc.incoming)
			if keep != tc.keep || narration != tc.narration {
				t.Errorf("healingFixTransition(%q, %q) = %v, %q — want %v, %q", tc.stored, tc.incoming, keep, narration, tc.keep, tc.narration)
			}
		})
	}
}

// TestHealingSetFixStatus walks the arms of healingSetFixStatus: no fixProgress,
// a damaged one (the Suggestion names the kind of the call), no matching row,
// a status change, a kept status and the deferredId on a changed and on a
// kept row.
func TestHealingSetFixStatus(t *testing.T) {
	const stamp = "2026-10-13T10:07:00Z"
	rec := map[string]any{"origin": "local-review", "file": "a.go", "line": 42, "title": "unchecked error"}
	fixedUpd := healingFixUpdate{Rec: rec, UseOrigin: true, Kind: "fixed", Status: "fixed", Timestamp: stamp}
	deferUpd := healingFixUpdate{Rec: rec, Kind: "defer", Status: "deferred", Timestamp: stamp, DeferredID: "d-1"}

	t.Run("fixProgress absent", func(t *testing.T) {
		healing := map[string]any{}
		got, err := healingSetFixStatus(healing, fixedUpd, "state.json")
		if got != (healingFixRowChange{}) || err != nil {
			t.Errorf("got %+v, %v — want a zero result, nil", got, err)
		}
		if _, has := healing["fixProgress"]; has {
			t.Errorf("healing = %v, want no fixProgress key", healing)
		}
	})

	for _, upd := range []healingFixUpdate{fixedUpd, deferUpd} {
		t.Run("fixProgress not a list, kind "+upd.Kind, func(t *testing.T) {
			healing := map[string]any{"fixProgress": "oops"}
			got, err := healingSetFixStatus(healing, upd, "state.json")
			var de *mcpserver.DataError
			if got.Changed || !errors.As(err, &de) {
				t.Fatalf("got %+v, %v — want no change and a DataError", got, err)
			}
			if !strings.Contains(de.Suggestion, "Continue without more "+upd.Kind+" calls") ||
				!strings.HasSuffix(de.Suggestion, "state.json: set data.healing.fixProgress to [] or remove the key.") {
				t.Errorf("suggestion = %q, want the %s kind and the repair", de.Suggestion, upd.Kind)
			}
		})
	}

	t.Run("no matching row", func(t *testing.T) {
		rows := []any{fixRowSeed("queued", map[string]any{"file": "b.go"})}
		healing := map[string]any{"fixProgress": rows}
		got, err := healingSetFixStatus(healing, deferUpd, "state.json")
		if got != (healingFixRowChange{}) || err != nil {
			t.Errorf("got %+v, %v — want a zero result, nil", got, err)
		}
		if row, _ := rows[0].(map[string]any); row["status"] != "queued" || row["deferredId"] != nil {
			t.Errorf("row = %v, want it unchanged", row)
		}
	})

	t.Run("status change keeps the other fields", func(t *testing.T) {
		row := fixRowSeed("queued", nil)
		healing := map[string]any{"fixProgress": []any{row}}
		got, err := healingSetFixStatus(healing, fixedUpd, "state.json")
		want := healingFixRowChange{Matched: true, Prior: "queued", Changed: true}
		if got != want || err != nil {
			t.Fatalf("got %+v, %v — want %+v, nil", got, err, want)
		}
		if wantRow := fixRowSeed("fixed", map[string]any{"updatedAt": stamp}); !reflect.DeepEqual(row, wantRow) {
			t.Errorf("row = %#v, want %#v", row, wantRow)
		}
	})

	t.Run("kept status", func(t *testing.T) {
		row := fixRowSeed("fixed", nil)
		healing := map[string]any{"fixProgress": []any{row}}
		got, err := healingSetFixStatus(healing, fixedUpd, "state.json")
		want := healingFixRowChange{Matched: true, Prior: "fixed", Kept: true}
		if got != want || err != nil {
			t.Errorf("got %+v, %v — want %+v, nil", got, err, want)
		}
		if !reflect.DeepEqual(row, fixRowSeed("fixed", nil)) {
			t.Errorf("row = %#v, want it unchanged", row)
		}
	})

	t.Run("deferredId on a changed row", func(t *testing.T) {
		row := fixRowSeed("queued", nil)
		healing := map[string]any{"fixProgress": []any{row}}
		got, err := healingSetFixStatus(healing, deferUpd, "state.json")
		want := healingFixRowChange{Matched: true, Prior: "queued", Changed: true}
		if got != want || err != nil {
			t.Fatalf("got %+v, %v — want %+v, nil", got, err, want)
		}
		if row["status"] != "deferred" || row["updatedAt"] != stamp || row["deferredId"] != "d-1" {
			t.Errorf("row = %v, want status deferred, updatedAt %s and deferredId d-1", row, stamp)
		}
	})

	t.Run("deferredId on a kept row", func(t *testing.T) {
		row := fixRowSeed("failed", nil)
		healing := map[string]any{"fixProgress": []any{row}}
		got, err := healingSetFixStatus(healing, deferUpd, "state.json")
		want := healingFixRowChange{Matched: true, Prior: "failed", Kept: true, Changed: true}
		if got != want || err != nil {
			t.Fatalf("got %+v, %v — want %+v, nil", got, err, want)
		}
		if row["status"] != "failed" || row["updatedAt"] != "2026-10-10T10:00:00Z" || row["deferredId"] != "d-1" {
			t.Errorf("row = %v, want status failed, the old updatedAt and deferredId d-1", row)
		}
		got, err = healingSetFixStatus(healing, deferUpd, "state.json")
		if got.Changed || err != nil {
			t.Errorf("repeat got %+v, %v — want no change, nil", got, err)
		}
	})
}

// TestShipStateHealingRecord_HardenedTransitions walks every row of the
// hardened upsert table: stored record for the trigger x incoming phase.
func TestShipStateHealingRecord_HardenedTransitions(t *testing.T) {
	cases := []struct {
		name      string
		stored    string // "" = no stored record
		incoming  string
		wantPhase string
		wantNarr  string
	}{
		{"none+started", "", "started", "started", ": recorded"},
		{"none+done", "", "done", "done", ": recorded"},
		{"started+done", "started", "done", "done", "replaced started record"},
		{"started+started", "started", "started", "started", "already recorded — no change"},
		{"done+started", "done", "started", "done", "already recorded — no change"},
		{"done+done", "done", "done", "done", "already recorded — no change"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/heal-hardened"
			dir, path := deferFixture(t, branch)
			// An unrelated trigger stays untouched in every case.
			healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"trigger": "other trigger", "phase": "started"}))
			if tc.stored != "" {
				healingCall(t, dir, branch, healingHardenedDetail(map[string]any{
					"phase": tc.stored, "applied": []any{}, "skipped": float64(0),
				}))
			}
			summary := healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"phase": tc.incoming}))
			if !strings.HasSuffix(summary, tc.wantNarr) {
				t.Errorf("summary = %q, want suffix %q", summary, tc.wantNarr)
			}

			hardened, _ := healingData(t, path)["hardened"].([]any)
			if len(hardened) != 2 {
				t.Fatalf("hardened has %d records, want 2 (one per trigger): %v", len(hardened), hardened)
			}
			other, _ := hardened[0].(map[string]any)
			if other["trigger"] != "other trigger" || other["phase"] != "started" {
				t.Errorf("unrelated record = %v, want trigger %q phase started", other, "other trigger")
			}
			rec, _ := hardened[1].(map[string]any)
			if rec["phase"] != tc.wantPhase {
				t.Errorf("stored phase = %v, want %s", rec["phase"], tc.wantPhase)
			}
			// Which record survived: the stored one (applied empty, skipped 0)
			// unless the incoming one was appended or replaced it.
			incomingKept := tc.stored == "" || tc.wantNarr == "replaced started record"
			applied, _ := rec["applied"].([]any)
			if incomingKept && (len(applied) != 1 || rec["skipped"] != float64(1)) {
				t.Errorf("record = %v, want the incoming record (1 applied, skipped 1)", rec)
			}
			if !incomingKept && (len(applied) != 0 || rec["skipped"] != float64(0)) {
				t.Errorf("record = %v, want the stored record unchanged (0 applied, skipped 0)", rec)
			}
		})
	}
}

// TestShipStateHealingRecord_EmptyAppliedRecorded pins that a harden run that
// changed nothing is still recorded.
func TestShipStateHealingRecord_EmptyAppliedRecorded(t *testing.T) {
	branch := "feat/heal-empty-applied"
	dir, path := deferFixture(t, branch)
	healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"applied": []any{}, "skipped": float64(0)}))
	hardened, _ := healingData(t, path)["hardened"].([]any)
	if len(hardened) != 1 {
		t.Fatalf("hardened = %v, want one record", hardened)
	}
	rec, _ := hardened[0].(map[string]any)
	if applied, ok := rec["applied"].([]any); !ok || len(applied) != 0 {
		t.Errorf("applied = %#v, want an empty array", rec["applied"])
	}
}

func TestShipStateHealingRecord_Rejections(t *testing.T) {
	surfaceIDs := healingSurfaceIDs()
	cases := []struct {
		name      string
		detail    map[string]any
		msgWants  []string
		suggWants []string
	}{
		{"missing kind", map[string]any{}, []string{"detail.kind"}, healingKinds},
		{"unknown kind", map[string]any{"kind": "patched"}, []string{"patched"}, healingKinds},
		{"wrong-typed kind", map[string]any{"kind": float64(1)}, []string{"detail.kind"}, healingKinds},

		{"review-total missing total", map[string]any{"kind": "review-total", "dimensions": float64(1)}, []string{"detail.total"}, nil},
		{"review-total missing dimensions", map[string]any{"kind": "review-total", "total": float64(1)}, []string{"detail.dimensions"}, nil},
		{"review-total negative total", map[string]any{"kind": "review-total", "total": float64(-1), "dimensions": float64(1)}, []string{"detail.total"}, nil},
		{"review-total fractional total", map[string]any{"kind": "review-total", "total": 1.5, "dimensions": float64(1)}, []string{"detail.total"}, nil},
		{"review-total string dimensions", map[string]any{"kind": "review-total", "total": float64(1), "dimensions": "5"}, []string{"detail.dimensions"}, nil},

		{"fixed missing origin", healingFixedDetail(map[string]any{"origin": nil}), []string{"detail.origin"}, nil},
		{"fixed missing severity", healingFixedDetail(map[string]any{"severity": nil}), []string{"detail.severity"}, nil},
		{"fixed missing file", healingFixedDetail(map[string]any{"file": nil}), []string{"detail.file"}, nil},
		{"fixed empty title", healingFixedDetail(map[string]any{"title": ""}), []string{"detail.title"}, nil},
		{"fixed unknown origin", healingFixedDetail(map[string]any{"origin": "ci"}), []string{"ci"}, healingOrigins},
		{"fixed unknown severity", healingFixedDetail(map[string]any{"severity": "blocker"}), []string{"blocker"}, dimensions.ValidSeverities},
		{"fixed non-integer line", healingFixedDetail(map[string]any{"line": "42"}), []string{"detail.line"}, nil},

		{"hardened missing phase", healingHardenedDetail(map[string]any{"phase": nil}), []string{"detail.phase"}, nil},
		{"hardened unknown phase", healingHardenedDetail(map[string]any{"phase": "finished"}), []string{"finished"}, healingPhases},
		{"hardened missing trigger", healingHardenedDetail(map[string]any{"trigger": nil}), []string{"detail.trigger"}, nil},
		{"hardened missing classification", healingHardenedDetail(map[string]any{"classification": nil}), []string{"detail.classification"}, nil},
		{"hardened missing applied", healingHardenedDetail(map[string]any{"applied": nil}), []string{"detail.applied"}, []string{"rationale", "patch"}},
		{"hardened applied not array", healingHardenedDetail(map[string]any{"applied": "none"}), []string{"detail.applied"}, []string{"rationale", "patch"}},
		{"hardened applied entry not object", healingHardenedDetail(map[string]any{"applied": []any{"x"}}), []string{"detail.applied[0]"}, []string{"rationale", "patch"}},
		{
			"hardened applied missing targetFile",
			healingHardenedDetail(map[string]any{"applied": []any{map[string]any{"surface": "plan-guardrails", "action": "add"}}}),
			[]string{"detail.applied[0].targetFile"}, []string{"rationale", "patch"},
		},
		{
			"hardened unknown surface",
			healingHardenedDetail(map[string]any{"applied": []any{map[string]any{"surface": "readme", "action": "add", "targetFile": "/x"}}}),
			[]string{"readme"}, surfaceIDs,
		},
		{"hardened missing skipped", healingHardenedDetail(map[string]any{"skipped": nil}), []string{"detail.skipped"}, nil},
		{"hardened negative skipped", healingHardenedDetail(map[string]any{"skipped": float64(-2)}), []string{"detail.skipped"}, nil},

		{"fixed line 0", healingFixedDetail(map[string]any{"line": float64(0)}), []string{"detail.line must be >= 1, got 0"}, []string{"omit it"}},
		{"fixed negative line", healingFixedDetail(map[string]any{"line": float64(-3)}), []string{"detail.line must be >= 1, got -3"}, nil},

		{"fix-progress missing status", healingFixProgressDetail(map[string]any{"status": nil}),
			[]string{`detail.status is required for kind "fix-progress"`}, healingFixStatuses},
		{"fix-progress unknown status", healingFixProgressDetail(map[string]any{"status": "done"}),
			[]string{`detail.status "done" is not a recognised fix status`}, healingFixStatuses},
		{"fix-progress wrong-typed status", healingFixProgressDetail(map[string]any{"status": float64(1)}),
			[]string{"detail.status 1 is not a recognised fix status"}, healingFixStatuses},
		{"fix-progress line 0", healingFixProgressDetail(map[string]any{"line": float64(0)}), []string{"detail.line must be >= 1, got 0"}, nil},
		{"fix-progress missing origin", healingFixProgressDetail(map[string]any{"origin": nil}), []string{"detail.origin", `"fix-progress"`}, nil},
		{"fix-progress unknown severity", healingFixProgressDetail(map[string]any{"severity": "blocker"}), []string{"blocker"}, dimensions.ValidSeverities},
		{"fix-progress missing file", healingFixProgressDetail(map[string]any{"file": nil}), []string{"detail.file"}, nil},
		{"fix-progress empty title", healingFixProgressDetail(map[string]any{"title": ""}), []string{"detail.title"}, nil},
	}

	branch := "feat/heal-reject"
	dir, path := deferFixture(t, branch)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := map[string]any{"branch": branch}
			for k, v := range tc.detail {
				if v == nil {
					continue // nil in the table means "omit the key"
				}
				d[k] = v
			}
			_, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
			if err == nil {
				t.Fatal("want DomainError, got nil")
			}
			if !isDomainError(err) {
				t.Fatalf("error = %v (%T), want DomainError", err, err)
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, "healing_record: ") {
				t.Errorf("message %q does not start with the action name", msg)
			}
			for _, w := range tc.msgWants {
				if !strings.Contains(msg, w) {
					t.Errorf("message %q does not name %q", msg, w)
				}
			}
			sugg := suggestionOf(err)
			for _, w := range tc.suggWants {
				if !strings.Contains(sugg, w) {
					t.Errorf("suggestion %q does not list accepted value %q", sugg, w)
				}
			}
		})
	}
	if h, ok := readStateData(t, path)["healing"]; ok {
		t.Errorf("data.healing = %v, want absent — rejected calls must not write", h)
	}
}

// healingHeldEntry returns a valid held entry with reason pending-stored. A
// nil override deletes the key.
func healingHeldEntry(overrides map[string]any) map[string]any {
	e := map[string]any{
		"surface": "review-dimensions", "action": "add", "targetFile": "/wt/.sdlc-v2/review-dimensions/x.md",
		"reason": healingHeldPendingStored, "deferredId": "harden-deferred-1",
	}
	for k, v := range overrides {
		if v == nil {
			delete(e, k)
			continue
		}
		e[k] = v
	}
	return e
}

// healingAppliedWith returns detail.applied with one valid entry that also
// carries the extra keys.
func healingAppliedWith(extra map[string]any) []any {
	e := map[string]any{"surface": "plan-guardrails", "action": "add", "targetFile": "/wt/.sdlc-v2/config.toml"}
	for k, v := range extra {
		e[k] = v
	}
	return []any{e}
}

// TestShipStateHealingRecord_HeldRejections has one case for each rule of
// the optional hardened fields (applied[].rationale, applied[].patch,
// applied[].patchCut, held and its entries). Each case returns a DomainError
// whose Suggestion names the field, and the state file does not change.
func TestShipStateHealingRecord_HeldRejections(t *testing.T) {
	tooMany := make([]any, healingHeldMax+1)
	for i := range tooMany {
		tooMany[i] = healingHeldEntry(nil)
	}
	var tooManyApplied []any
	for range healingAppliedMax + 1 {
		tooManyApplied = append(tooManyApplied, healingAppliedWith(nil)...)
	}
	held := func(entry any) map[string]any {
		return healingHardenedDetail(map[string]any{"held": []any{entry}})
	}
	cases := []struct {
		name      string
		detail    map[string]any
		msgWants  []string
		suggWants []string
	}{
		{"rationale not a string", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"rationale": float64(1)})}),
			[]string{"detail.applied[0].rationale must be a string"}, []string{"detail.applied[0].rationale"}},
		{"rationale null", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"rationale": nil})}),
			[]string{"detail.applied[0].rationale must be a string"}, []string{"detail.applied[0].rationale"}},
		{"patch not a string", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"patch": []any{"x"}})}),
			[]string{"detail.applied[0].patch must be a string"}, []string{"detail.applied[0].patch"}},
		{"caller patchCut true", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"patch": "x", "patchCut": true})}),
			[]string{"detail.applied[0].patchCut is set by the tool — remove it"}, []string{"detail.applied[0].patchCut"}},
		{"caller patchCut false", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"patchCut": false})}),
			[]string{"detail.applied[0].patchCut is set by the tool — remove it"}, []string{"detail.applied[0].patchCut"}},
		{"held not a list", healingHardenedDetail(map[string]any{"held": "none"}),
			[]string{"detail.held must be an array"}, []string{"detail.held"}},
		{"held null", healingHardenedDetail(map[string]any{"held": nil}),
			[]string{"detail.held must be an array"}, []string{"detail.held"}},
		{"held over the limit", healingHardenedDetail(map[string]any{"held": tooMany}),
			[]string{fmt.Sprintf("detail.held has %d entries — the limit is %d", healingHeldMax+1, healingHeldMax)},
			[]string{fmt.Sprintf("Send at most %d held entries, then retry ship_state healing_record.", healingHeldMax)}},
		{"held entry not an object", held("x"), []string{"detail.held[0] must be an object"}, []string{"detail.held entry"}},
		{"held surface missing", held(healingHeldEntry(map[string]any{"surface": nil})),
			[]string{"detail.held[0].surface"}, []string{"detail.held[0].surface"}},
		{"held surface unknown", held(healingHeldEntry(map[string]any{"surface": "readme"})),
			[]string{"readme", "detail.held[0].surface"}, append([]string{"detail.held[0].surface"}, healingSurfaceIDs()...)},
		{"held action empty", held(healingHeldEntry(map[string]any{"action": ""})),
			[]string{"detail.held[0].action"}, []string{"detail.held[0].action"}},
		{"held targetFile missing", held(healingHeldEntry(map[string]any{"targetFile": nil})),
			[]string{"detail.held[0].targetFile"}, []string{"detail.held[0].targetFile"}},
		{"held reason missing", held(healingHeldEntry(map[string]any{"reason": nil})),
			[]string{"detail.held[0].reason"}, append([]string{"detail.held[0].reason"}, healingHeldReasons...)},
		{"held reason unknown", held(healingHeldEntry(map[string]any{"reason": "later"})),
			[]string{`detail.held[0].reason "later" is not a held reason`}, append([]string{"detail.held[0].reason"}, healingHeldReasons...)},
		{"held reason not a string", held(healingHeldEntry(map[string]any{"reason": float64(3)})),
			[]string{"detail.held[0].reason must be a string, got float64"}, append([]string{"detail.held[0].reason"}, healingHeldReasons...)},
		{"held reason null", held(map[string]any{"surface": "review-dimensions", "action": "add", "targetFile": "/x", "reason": nil}),
			[]string{"detail.held[0].reason is required"}, append([]string{"detail.held[0].reason"}, healingHeldReasons...)},
		// A valid entry first, so the index of the bad entry is 1.
		{"second held entry bad", healingHardenedDetail(map[string]any{"held": []any{healingHeldEntry(nil), healingHeldEntry(map[string]any{"targetFile": nil})}}),
			[]string{"detail.held[1].targetFile is required"}, []string{"detail.held[1].targetFile"}},
		{"second held deferredId whitespace only", healingHardenedDetail(map[string]any{"held": []any{healingHeldEntry(nil), healingHeldEntry(map[string]any{"deferredId": "  "})}}),
			[]string{"detail.held[1].deferredId must be a non-empty string"}, []string{"detail.held[1].deferredId"}},
		{"held action whitespace only", held(healingHeldEntry(map[string]any{"action": " \t"})),
			[]string{"detail.held[0].action is required"}, []string{"detail.held[0].action"}},
		{"second applied entry bad", healingHardenedDetail(map[string]any{"applied": append(healingAppliedWith(nil), map[string]any{"surface": "plan-guardrails", "action": "add"})}),
			[]string{"detail.applied[1].targetFile is required"}, []string{"detail.applied[1].targetFile"}},
		{"second applied surface unknown", healingHardenedDetail(map[string]any{"applied": append(healingAppliedWith(nil), map[string]any{"surface": "readme", "action": "add", "targetFile": "/x"})}),
			[]string{`detail.applied[1].surface "readme"`}, append([]string{"detail.applied[1].surface"}, healingSurfaceIDs()...)},
		{"second applied rationale not a string", healingHardenedDetail(map[string]any{"applied": append(healingAppliedWith(nil), healingAppliedWith(map[string]any{"rationale": true})...)}),
			[]string{"detail.applied[1].rationale must be a string"}, []string{"detail.applied[1].rationale"}},
		{"applied action whitespace only", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"action": "   "})}),
			[]string{"detail.applied[0].action is required"}, []string{"detail.applied[0].action"}},
		{"rationale over the limit", healingHardenedDetail(map[string]any{"applied": healingAppliedWith(map[string]any{"rationale": strings.Repeat("é", healingRationaleMaxRunes+1)})}),
			[]string{fmt.Sprintf("detail.applied[0].rationale has %d runes — the limit is %d", healingRationaleMaxRunes+1, healingRationaleMaxRunes)},
			[]string{"detail.applied[0].rationale", fmt.Sprint(healingRationaleMaxRunes)}},
		{"applied over the limit", healingHardenedDetail(map[string]any{"applied": tooManyApplied}),
			[]string{fmt.Sprintf("detail.applied has %d entries — the limit is %d", healingAppliedMax+1, healingAppliedMax)},
			[]string{fmt.Sprintf("Send at most %d applied entries", healingAppliedMax)}},
		{"held deferredId missing with pending-stored", held(healingHeldEntry(map[string]any{"deferredId": nil})),
			[]string{"detail.held[0].deferredId is required"}, []string{"detail.held[0].deferredId"}},
		{"held deferredId with pending-not-stored", held(healingHeldEntry(map[string]any{"reason": healingHeldPendingNotStored})),
			[]string{"detail.held[0].deferredId must be absent"}, []string{"detail.held[0].deferredId"}},
		{"held deferredId with not-processed", held(healingHeldEntry(map[string]any{"reason": healingHeldNotProcessed})),
			[]string{"detail.held[0].deferredId must be absent"}, []string{"detail.held[0].deferredId"}},
		{"held deferredId empty", held(healingHeldEntry(map[string]any{"deferredId": ""})),
			[]string{"detail.held[0].deferredId must be a non-empty string"}, []string{"detail.held[0].deferredId"}},
		{"held deferredId not a string", held(healingHeldEntry(map[string]any{"deferredId": float64(7)})),
			[]string{"detail.held[0].deferredId must be a non-empty string"}, []string{"detail.held[0].deferredId"}},
	}

	branch := "feat/heal-held-reject"
	dir, path := deferFixture(t, branch)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := map[string]any{"branch": branch}
			maps.Copy(d, tc.detail)
			_, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
			if err == nil {
				t.Fatal("want DomainError, got nil")
			}
			if !isDomainError(err) {
				t.Fatalf("error = %v (%T), want DomainError", err, err)
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, "healing_record: ") {
				t.Errorf("message %q does not start with the action name", msg)
			}
			for _, w := range tc.msgWants {
				if !strings.Contains(msg, w) {
					t.Errorf("message %q does not contain %q", msg, w)
				}
			}
			sugg := suggestionOf(err)
			for _, w := range tc.suggWants {
				if !strings.Contains(sugg, w) {
					t.Errorf("suggestion %q does not contain %q", sugg, w)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("state file changed — a rejected call must not write")
			}
		})
	}
}

// hardenedStored runs one hardened healing_record call with the overrides and
// returns the hardened record as stored in the state file.
func hardenedStored(t *testing.T, overrides map[string]any) map[string]any {
	t.Helper()
	branch := "feat/heal-optional"
	dir, path := deferFixture(t, branch)
	healingCall(t, dir, branch, healingHardenedDetail(overrides))
	hardened, _ := healingData(t, path)["hardened"].([]any)
	if len(hardened) != 1 {
		t.Fatalf("hardened = %v, want one record", hardened)
	}
	rec, _ := hardened[0].(map[string]any)
	return rec
}

// storedApplied returns applied[0] of rec.
func storedApplied(t *testing.T, rec map[string]any) map[string]any {
	t.Helper()
	applied, _ := rec["applied"].([]any)
	if len(applied) != 1 {
		t.Fatalf("applied = %v, want one entry", rec["applied"])
	}
	e, _ := applied[0].(map[string]any)
	return e
}

// TestShipStateHealingRecord_OptionalFields pins how healing_record stores
// the optional hardened fields: rationale, patch (cut at
// healingPatchMaxBytes on a UTF-8 boundary, with patchCut) and held.
func TestShipStateHealingRecord_OptionalFields(t *testing.T) {
	t.Run("old record shape stays as today", func(t *testing.T) {
		rec := hardenedStored(t, nil)
		e := storedApplied(t, rec)
		want := map[string]any{"surface": "plan-guardrails", "action": "add", "targetFile": "/wt/.sdlc-v2/config.toml"}
		if !reflect.DeepEqual(e, want) {
			t.Errorf("applied[0] = %v, want %v", e, want)
		}
	})
	t.Run("rationale and patch stored", func(t *testing.T) {
		e := storedApplied(t, hardenedStored(t, map[string]any{
			"applied": healingAppliedWith(map[string]any{"rationale": "Two reviews found the same gap.", "patch": "- [ ] Check token expiry"}),
		}))
		if e["rationale"] != "Two reviews found the same gap." || e["patch"] != "- [ ] Check token expiry" {
			t.Errorf("applied[0] = %v, want rationale and patch stored", e)
		}
		if _, ok := e["patchCut"]; ok {
			t.Errorf("applied[0] = %v, want no patchCut on a short patch", e)
		}
	})
	t.Run("empty rationale stores no key", func(t *testing.T) {
		e := storedApplied(t, hardenedStored(t, map[string]any{"applied": healingAppliedWith(map[string]any{"rationale": ""})}))
		if _, ok := e["rationale"]; ok {
			t.Errorf("applied[0] = %v, want no rationale key", e)
		}
	})
	t.Run("empty patch stores no key", func(t *testing.T) {
		e := storedApplied(t, hardenedStored(t, map[string]any{"applied": healingAppliedWith(map[string]any{"patch": ""})}))
		if _, ok := e["patch"]; ok {
			t.Errorf("applied[0] = %v, want no patch key", e)
		}
		if _, ok := e["patchCut"]; ok {
			t.Errorf("applied[0] = %v, want no patchCut key", e)
		}
	})
	t.Run("no held key stores no held key", func(t *testing.T) {
		rec := hardenedStored(t, nil)
		if _, ok := rec["held"]; ok {
			t.Errorf("record = %v, want no held key", rec)
		}
	})
	t.Run("empty held stored as empty list", func(t *testing.T) {
		rec := hardenedStored(t, map[string]any{"held": []any{}})
		if h, ok := rec["held"].([]any); !ok || len(h) != 0 {
			t.Errorf("held = %#v, want []", rec["held"])
		}
	})

	patchCases := []struct {
		name    string
		patch   string
		wantLen int
		wantCut bool
	}{
		{"patch at the limit stays whole", strings.Repeat("a", healingPatchMaxBytes), healingPatchMaxBytes, false},
		{"patch one byte over is cut", strings.Repeat("a", healingPatchMaxBytes+1), healingPatchMaxBytes, true},
		// "é" is 2 bytes and starts at byte healingPatchMaxBytes-1: the cut
		// splits it, so the partial rune is dropped.
		{"multi-byte rune at the cut point", strings.Repeat("a", healingPatchMaxBytes-1) + "é", healingPatchMaxBytes - 1, true},
	}
	for _, tc := range patchCases {
		t.Run(tc.name, func(t *testing.T) {
			e := storedApplied(t, hardenedStored(t, map[string]any{"applied": healingAppliedWith(map[string]any{"patch": tc.patch})}))
			got, _ := e["patch"].(string)
			if len(got) != tc.wantLen {
				t.Errorf("stored patch has %d bytes, want %d", len(got), tc.wantLen)
			}
			if !utf8.ValidString(got) {
				t.Error("stored patch is not valid UTF-8")
			}
			if !strings.HasPrefix(tc.patch, got) {
				t.Error("stored patch is not a prefix of the sent patch")
			}
			cut, has := e["patchCut"]
			if tc.wantCut && cut != true {
				t.Errorf("patchCut = %v, want true", cut)
			}
			if !tc.wantCut && has {
				t.Errorf("patchCut = %v, want no key", cut)
			}
		})
	}

	t.Run("held at the limit stored, entries share one deferredId", func(t *testing.T) {
		entries := make([]any, healingHeldMax)
		for i := range entries {
			entries[i] = healingHeldEntry(map[string]any{"action": fmt.Sprintf("add-%d", i)})
		}
		entries[1] = healingHeldEntry(map[string]any{"reason": healingHeldPendingNotStored, "deferredId": nil, "extra": "dropped"})
		entries[2] = healingHeldEntry(map[string]any{"reason": healingHeldNotProcessed, "deferredId": nil})
		rec := hardenedStored(t, map[string]any{"held": entries})
		h, _ := rec["held"].([]any)
		if len(h) != healingHeldMax {
			t.Fatalf("held has %d entries, want %d", len(h), healingHeldMax)
		}
		first, _ := h[0].(map[string]any)
		want := map[string]any{
			"surface": "review-dimensions", "action": "add-0", "targetFile": "/wt/.sdlc-v2/review-dimensions/x.md",
			"reason": healingHeldPendingStored, "deferredId": "harden-deferred-1",
		}
		if !reflect.DeepEqual(first, want) {
			t.Errorf("held[0] = %v, want %v", first, want)
		}
		if last, _ := h[healingHeldMax-1].(map[string]any); last["deferredId"] != "harden-deferred-1" {
			t.Errorf("held[last] = %v, want the shared deferredId", last)
		}
		second, _ := h[1].(map[string]any)
		if _, ok := second["deferredId"]; ok || second["reason"] != healingHeldPendingNotStored {
			t.Errorf("held[1] = %v, want reason %s and no deferredId", second, healingHeldPendingNotStored)
		}
		if _, ok := second["extra"]; ok {
			t.Errorf("held[1] = %v, want unknown keys dropped", second)
		}
	})

	t.Run("rationale at the limit stored", func(t *testing.T) {
		r := strings.Repeat("é", healingRationaleMaxRunes)
		e := storedApplied(t, hardenedStored(t, map[string]any{"applied": healingAppliedWith(map[string]any{"rationale": r})}))
		if e["rationale"] != r {
			t.Errorf("rationale has %d runes, want the %d-rune value stored whole", utf8.RuneCountInString(fmt.Sprint(e["rationale"])), healingRationaleMaxRunes)
		}
	})
	t.Run("held deferredId stored trimmed", func(t *testing.T) {
		rec := hardenedStored(t, map[string]any{"held": []any{healingHeldEntry(map[string]any{"deferredId": "  harden-deferred-1\n"})}})
		h, _ := rec["held"].([]any)
		first, _ := h[0].(map[string]any)
		if first["deferredId"] != "harden-deferred-1" {
			t.Errorf("held[0].deferredId = %q, want %q", first["deferredId"], "harden-deferred-1")
		}
	})
}

// TestShipStateHealingRecord_PatchCutWarning pins that a hardened call that
// stores a cut patch names each cut entry, the limit and the received byte
// count in summary, next and warnings, and that a call with no cut patch, or
// a call that stores nothing, has no warning.
func TestShipStateHealingRecord_PatchCutWarning(t *testing.T) {
	call := func(t *testing.T, dir, branch string, detail map[string]any) ShipHealingRecordOut {
		t.Helper()
		d := map[string]any{"branch": branch}
		maps.Copy(d, detail)
		out, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("healing_record: %v", err)
		}
		return out.(ShipHealingRecordOut)
	}
	long := strings.Repeat("p", healingPatchMaxBytes+10)
	applied := append(healingAppliedWith(map[string]any{"patch": "short"}), healingAppliedWith(map[string]any{"patch": long})...)
	want := fmt.Sprintf("Patch cut to %d bytes and marked patchCut: applied[1].patch (%d bytes).", healingPatchMaxBytes, len(long))

	branch := "feat/heal-cut-warning"
	dir, _ := deferFixture(t, branch)
	out := call(t, dir, branch, healingHardenedDetail(map[string]any{"applied": applied}))
	if !slices.Equal(out.Warnings, []string{want}) {
		t.Errorf("warnings = %q, want [%q]", out.Warnings, want)
	}
	if !strings.Contains(out.Summary, want) || out.Next == nil || !strings.Contains(out.Next.Instruction, want) {
		t.Errorf("summary %q / next %v, want both to carry %q", out.Summary, out.Next, want)
	}
	// The same done record again stores nothing, so there is no warning.
	if again := call(t, dir, branch, healingHardenedDetail(map[string]any{"applied": applied})); len(again.Warnings) != 0 || again.Written {
		t.Errorf("repeat call: warnings = %q, written = %v, want no warning and no write", again.Warnings, again.Written)
	}
	if plain := call(t, dir, branch, healingHardenedDetail(map[string]any{"trigger": "no cut"})); len(plain.Warnings) != 0 {
		t.Errorf("call with no cut patch: warnings = %q, want none", plain.Warnings)
	}
}

// TestShipStateHealingRecord_DoneNextFollowsHardenSkill pins that the next
// of a done record follows the held exit table of the harden skill: Step 6
// or Step 7 after the record, and a stop after a halt. It does not send the
// caller back to the step that dispatched harden.
func TestShipStateHealingRecord_DoneNextFollowsHardenSkill(t *testing.T) {
	for _, w := range []string{"Step 6", "plugin-defect", "Step 7", "halt", "stop"} {
		if !strings.Contains(healingHardenedDoneNext, w) {
			t.Errorf("healingHardenedDoneNext %q does not contain %q", healingHardenedDoneNext, w)
		}
	}
	if strings.Contains(healingHardenedDoneNext, "dispatched harden") {
		t.Errorf("healingHardenedDoneNext %q sends the caller back to the dispatching step", healingHardenedDoneNext)
	}
}

// TestShipStateHealingRecord_TextsMatchLimits pins the limits and the held
// reasons in the ShipStateIn.Detail tag (a literal) and in the healing_record
// action description (built from the constants) to the Go constants.
func TestShipStateHealingRecord_TextsMatchLimits(t *testing.T) {
	field, ok := reflect.TypeOf(ShipStateIn{}).FieldByName("Detail")
	if !ok {
		t.Fatal("ShipStateIn has no Detail field")
	}
	tag := field.Tag.Get("jsonschema_description")
	wants := []string{
		fmt.Sprintf("applied (at most %d entries", healingAppliedMax),
		fmt.Sprintf("rationale at most %d runes", healingRationaleMaxRunes),
		fmt.Sprintf("a patch over %d bytes is cut", healingPatchMaxBytes),
		fmt.Sprintf("held (optional, at most %d entries", healingHeldMax),
		"reason is one of " + strings.Join(healingHeldReasons, " | "),
		"required for reason " + healingHeldPendingStored,
		// The tag is a literal, so the numbers of wait, decide and
		// deferred_list are pinned to their constants here.
		fmt.Sprintf("text (decide: plain text, 1 to %d characters after trimming)", shipDecideTextMax),
		fmt.Sprintf("seconds (wait only: a whole number from %d to %d)", shipWaitMinSeconds, shipWaitMaxSeconds),
		fmt.Sprintf("ids (deferred_list only: a JSON array of 1 to %d non-empty strings, each an item id or a key.", deferredListMaxIDs),
		"Every other action refuses detail.seconds and detail.ids with a DomainError that names the action sent and the action that takes the key",
	}
	for _, w := range wants {
		if !strings.Contains(tag, w) {
			t.Errorf("Detail tag does not contain %q", w)
		}
	}

	s := mcpserver.New("test", "0.0.0-test")
	RegisterShipStateTools(s)
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	desc := ""
	for _, tool := range resp.Tools {
		if tool.Name == "ship_state" {
			desc = tool.Description
		}
	}
	for _, w := range []string{
		fmt.Sprintf("at most %d runes; a longer rationale is a DomainError", healingRationaleMaxRunes),
		fmt.Sprintf("a patch over %d bytes is cut", healingPatchMaxBytes),
		fmt.Sprintf("(at most %d entries; a longer list is a DomainError and writes nothing)", healingAppliedMax),
		fmt.Sprintf("detail.held, at most %d entries (a longer list is a DomainError and writes nothing)", healingHeldMax),
		"reason (one of " + strings.Join(healingHeldReasons, " | ") + ")",
		fmt.Sprintf("trimmed, then 1 to %d characters", shipDecideTextMax),
		"Optional: detail.branch (a string), detail.detail.",
		fmt.Sprintf("detail.seconds (a whole number from %d to %d)", shipWaitMinSeconds, shipWaitMaxSeconds),
		"Returns step, waitingUntil (RFC 3339 UTC: now plus detail.seconds), narration and next",
		"(wait also changes the state, but returns its own shape: see wait)",
		fmt.Sprintf("detail.ids (an array of 1 to %d non-empty strings, each an item id or a key)", deferredListMaxIDs),
		"Returns {issues, openCount, warnings, next}",
		fmt.Sprintf("cut to %d characters or fewer)", history.DeferredTitleMaxRunes),
		"Returns {openCount, groups, display, warnings, next}: next is always set",
		"detail.seconds (wait), detail.ids (deferred_list); any other action refuses them with a DomainError",
		fmt.Sprintf("they are equal, or one has at least %d runes and is a prefix of the other", hardenTriggerMinPrefixLen),
		fmt.Sprintf("the trigger has at least %d runes and is a prefix of it", hardenTriggerMinPrefixLen),
		fmt.Sprintf("cutting each to its first %d runes", hardenTriggerPrefixLen),
	} {
		if !strings.Contains(desc, w) {
			t.Errorf("ship_state description does not contain %q", w)
		}
	}
}

func TestShipStateHealingRecord_NoLiveRun(t *testing.T) {
	t.Run("no ship state", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feat/heal-none")
		for _, detail := range []map[string]any{
			{"kind": "review-total", "total": float64(3), "dimensions": float64(2)},
			healingFixedDetail(nil),
			healingHardenedDetail(nil),
			healingFixProgressDetail(nil),
		} {
			s := healingCall(t, dir, "feat/heal-none", detail)
			if !strings.Contains(s, "no live ship run on this branch — healing not recorded") {
				t.Errorf("summary = %q, want the no-live-run narration", s)
			}
		}
		if st, err := state.Find(dir, "ship", "feat/heal-none"); err != nil || st != nil {
			t.Errorf("state.Find = %v, %v — want no ship state created", st, err)
		}
	})

	t.Run("pipelineCompletedAt set", func(t *testing.T) {
		branch := "feat/heal-done"
		dir, path := deferFixture(t, branch)
		data := readStateData(t, path)
		data["pipelineCompletedAt"] = "2026-09-30T00:00:00Z"
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s := healingCall(t, dir, branch, healingFixedDetail(nil))
		if !strings.Contains(s, "no live ship run on this branch — healing not recorded") {
			t.Errorf("summary = %q, want the no-live-run narration", s)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("state file changed — a completed run must not be written")
		}
	})
}

// TestShipStateHealingRecord_SchemaAcceptsWrittenRecords validates the
// data.healing the handler actually wrote against ship-state.schema.json,
// and checks that the schema's enums match the Go sets the handler checks.
func TestShipStateHealingRecord_SchemaAcceptsWrittenRecords(t *testing.T) {
	branch := "feat/heal-schema"
	dir, path := deferFixture(t, branch)
	healingCall(t, dir, branch, map[string]any{"kind": "review-total", "total": float64(4), "dimensions": float64(2)})
	healingCall(t, dir, branch, healingFixedDetail(nil))
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"line": nil, "origin": "pr-comment"}))
	healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"phase": "started", "applied": []any{}, "skipped": float64(0)}))
	var applied []any
	for _, id := range healingSurfaceIDs() {
		applied = append(applied, map[string]any{"surface": id, "action": "add", "targetFile": "/x"})
	}
	healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"trigger": "every surface", "applied": applied}))
	// A record with every new optional field: rationale, a patch over the
	// limit (so the tool writes patchCut), and held with every reason and a
	// shared deferredId.
	healingCall(t, dir, branch, healingHardenedDetail(map[string]any{
		"trigger": "every new field",
		"applied": healingAppliedWith(map[string]any{"rationale": "why", "patch": strings.Repeat("p", healingPatchMaxBytes+1)}),
		"held": []any{
			healingHeldEntry(nil),
			healingHeldEntry(map[string]any{"surface": "copilot-instructions"}),
			healingHeldEntry(map[string]any{"reason": healingHeldPendingNotStored, "deferredId": nil}),
			healingHeldEntry(map[string]any{"reason": healingHeldNotProcessed, "deferredId": nil}),
		},
	}))
	healingCall(t, dir, branch, healingHardenedDetail(map[string]any{"trigger": "empty held", "held": []any{}}))
	healingCall(t, dir, branch, healingFixProgressDetail(nil))
	healingCall(t, dir, branch, healingFixProgressDetail(map[string]any{"status": "fixing"}))
	healingCall(t, dir, branch, healingFixProgressDetail(map[string]any{"line": nil, "origin": "pr-comment", "status": "deferred"}))
	healing := healingData(t, path)
	if progress, _ := healing["fixProgress"].([]any); len(progress) != 2 {
		t.Fatalf("fixProgress = %v, want 2 records", healing["fixProgress"])
	}
	if hardened, _ := healing["hardened"].([]any); len(hardened) != 4 {
		t.Fatalf("hardened = %v, want 4 records", healing["hardened"])
	}
	if rec, _ := healing["hardened"].([]any)[2].(map[string]any); storedApplied(t, rec)["patchCut"] != true {
		t.Fatalf("record %v, want applied[0].patchCut true so the schema sees it", rec)
	}

	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	validate := func(h any) error {
		raw, err := json.Marshal(map[string]any{
			"version": float64(1), "startedAt": "2026-03-01T12:00:00Z", "branch": branch,
			"flags": map[string]any{}, "steps": []any{map[string]any{"name": "review", "status": "completed"}},
			"healing": h,
		})
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("unmarshal doc: %v", err)
		}
		return sch.Validate(inst)
	}
	if err := validate(healing); err != nil {
		t.Errorf("schema rejected data.healing written by healing_record: %v", err)
	}
	bad := map[string]any{"fixed": []any{map[string]any{
		"origin": "ci", "severity": "high", "file": "a.go", "title": "t", "recordedAt": "2026-09-30T01:02:03Z",
	}}}
	if err := validate(bad); err == nil {
		t.Error(`origin "ci": want schema rejection, got nil`)
	}
	withID := map[string]any{"fixed": []any{map[string]any{
		"origin": "local-review", "severity": "high", "file": "a.go", "title": "t",
		"recordedAt": "2026-09-30T01:02:03Z", "deferredId": "review-deferred-x-1",
	}}}
	if err := validate(withID); err != nil {
		t.Errorf("fixed record with deferredId: want accepted, got %v", err)
	}
	// held: the schema pairs deferredId with reason pending-stored, as
	// healingHeldItem does.
	heldDoc := func(entry map[string]any) map[string]any {
		return map[string]any{"hardened": []any{map[string]any{
			"phase": "done", "trigger": "t", "classification": "user-code", "applied": []any{},
			"skipped": float64(0), "recordedAt": "2026-09-30T01:02:03Z", "held": []any{entry},
		}}}
	}
	for name, entry := range map[string]map[string]any{
		"pending-stored without deferredId":  healingHeldEntry(map[string]any{"deferredId": nil}),
		"not-processed with deferredId":      healingHeldEntry(map[string]any{"reason": healingHeldNotProcessed}),
		"pending-not-stored with deferredId": healingHeldEntry(map[string]any{"reason": healingHeldPendingNotStored}),
		"empty deferredId":                   healingHeldEntry(map[string]any{"deferredId": ""}),
	} {
		if err := validate(heldDoc(entry)); err == nil {
			t.Errorf("held %s: want schema rejection, got nil", name)
		}
	}
	if err := validate(heldDoc(healingHeldEntry(map[string]any{"reason": healingHeldNotProcessed, "deferredId": nil}))); err != nil {
		t.Errorf("held not-processed without deferredId: want accepted, got %v", err)
	}
	goodFix := func() map[string]any {
		return map[string]any{
			"origin": "local-review", "severity": "high", "file": "a.go", "line": float64(4), "title": "t",
			"status": "queued", "firstAt": "2026-10-10T10:00:00Z", "updatedAt": "2026-10-10T10:00:00Z",
		}
	}
	if err := validate(map[string]any{"fixProgress": []any{goodFix()}}); err != nil {
		t.Fatalf("schema rejected a valid fixProgress record: %v", err)
	}
	for name, edit := range map[string]func(map[string]any){
		"unknown status":  func(m map[string]any) { m["status"] = "done" },
		"missing firstAt": func(m map[string]any) { delete(m, "firstAt") },
		"missing status":  func(m map[string]any) { delete(m, "status") },
		"extra field":     func(m map[string]any) { m["recordedAt"] = "2026-10-10T10:00:00Z" },
	} {
		rec := goodFix()
		edit(rec)
		if err := validate(map[string]any{"fixProgress": []any{rec}}); err == nil {
			t.Errorf("fixProgress %s: want schema rejection, got nil", name)
		}
	}

	// Enum sync: the schema's enums must equal the Go sets.
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties struct {
			Healing struct {
				Properties struct {
					Fixed struct {
						Items struct {
							Properties struct {
								Origin   struct{ Enum []string } `json:"origin"`
								Severity struct{ Enum []string } `json:"severity"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"fixed"`
					FixProgress struct {
						MaxItems int `json:"maxItems"`
						Items    struct {
							Properties struct {
								Origin   struct{ Enum []string } `json:"origin"`
								Severity struct{ Enum []string } `json:"severity"`
								Status   struct{ Enum []string } `json:"status"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"fixProgress"`
					Hardened struct {
						Items struct {
							Properties struct {
								Phase   struct{ Enum []string } `json:"phase"`
								Applied struct {
									MaxItems    int    `json:"maxItems"`
									Description string `json:"description"`
									Items       struct {
										Properties struct {
											Surface   struct{ Enum []string } `json:"surface"`
											Rationale struct {
												MaxLength int `json:"maxLength"`
											} `json:"rationale"`
											Patch struct {
												Description string `json:"description"`
											} `json:"patch"`
										} `json:"properties"`
									} `json:"items"`
								} `json:"applied"`
								Held struct {
									MaxItems int `json:"maxItems"`
									Items    struct {
										Properties struct {
											Surface struct{ Enum []string } `json:"surface"`
											Reason  struct{ Enum []string } `json:"reason"`
										} `json:"properties"`
									} `json:"items"`
								} `json:"held"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"hardened"`
				} `json:"properties"`
			} `json:"healing"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	fp := doc.Properties.Healing.Properties.Fixed.Items.Properties
	xp := doc.Properties.Healing.Properties.FixProgress.Items.Properties
	hp := doc.Properties.Healing.Properties.Hardened.Items.Properties
	if got := doc.Properties.Healing.Properties.FixProgress.MaxItems; got != healingFixProgressMax {
		t.Errorf("schema fixProgress.maxItems = %d, want %d (healingFixProgressMax)", got, healingFixProgressMax)
	}
	if got := hp.Held.MaxItems; got != healingHeldMax {
		t.Errorf("schema hardened.held.maxItems = %d, want %d (healingHeldMax)", got, healingHeldMax)
	}
	if got := hp.Applied.MaxItems; got != healingAppliedMax {
		t.Errorf("schema hardened.applied.maxItems = %d, want %d (healingAppliedMax)", got, healingAppliedMax)
	}
	if got := hp.Applied.Items.Properties.Rationale.MaxLength; got != healingRationaleMaxRunes {
		t.Errorf("schema applied.rationale.maxLength = %d, want %d (healingRationaleMaxRunes)", got, healingRationaleMaxRunes)
	}
	if got := hp.Applied.Items.Properties.Patch.Description; !strings.Contains(got, fmt.Sprintf("At most %d bytes", healingPatchMaxBytes)) {
		t.Errorf("schema applied.patch.description = %q, want it to name %d bytes (healingPatchMaxBytes)", got, healingPatchMaxBytes)
	}
	for name, pair := range map[string][2][]string{
		"fixed.origin":         {fp.Origin.Enum, healingOrigins},
		"fixed.severity":       {fp.Severity.Enum, dimensions.ValidSeverities},
		"fixProgress.origin":   {xp.Origin.Enum, healingOrigins},
		"fixProgress.severity": {xp.Severity.Enum, dimensions.ValidSeverities},
		"fixProgress.status":   {xp.Status.Enum, healingFixStatuses},
		"hardened.phase":       {hp.Phase.Enum, healingPhases},
		"applied.surface":      {hp.Applied.Items.Properties.Surface.Enum, healingSurfaceIDs()},
		"held.surface":         {hp.Held.Items.Properties.Surface.Enum, healingSurfaceIDs()},
		"held.reason":          {hp.Held.Items.Properties.Reason.Enum, healingHeldReasons},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("schema enum %s = %v, want %v (the Go set the handler checks)", name, pair[0], pair[1])
		}
	}
}

// TestShipStateHealingRecord_ReadReportsLedger drives the whole path: healing
// records and deferrals written through the tool, then read's reportData.
func TestShipStateHealingRecord_ReadReportsLedger(t *testing.T) {
	branch := "feat/heal-read"
	dir, _ := deferFixture(t, branch)

	read := func() ShipReportData {
		t.Helper()
		out, err := shipState(dir, dir, ShipStateIn{Action: "read", Detail: map[string]any{"branch": branch}}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		rd, ok := out.(map[string]any)["reportData"].(ShipReportData)
		if !ok {
			t.Fatalf("reportData missing or wrong type: %#v", out)
		}
		return rd
	}

	rd := read()
	if rd.ReviewLedger != nil || rd.ReviewLedgerNote != "review did not run or its total was not recorded" {
		t.Errorf("before review-total: ledger = %v, note = %q; want nil and the not-recorded note", rd.ReviewLedger, rd.ReviewLedgerNote)
	}
	if rd.Healing == nil || len(rd.Healing) != 0 {
		t.Errorf("Healing = %#v, want an empty non-nil map", rd.Healing)
	}

	healingCall(t, dir, branch, map[string]any{"kind": "review-total", "total": float64(5), "dimensions": float64(3)})
	healingCall(t, dir, branch, healingFixedDetail(nil))
	healingCall(t, dir, branch, healingFixedDetail(map[string]any{"origin": "pr-comment"}))
	if _, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: map[string]any{
		"branch": branch, "severity": "low", "file": "c.go", "title": "later", "reason": "needs-direction",
	}}, fixedNow(time.Now())); err != nil {
		t.Fatalf("defer: %v", err)
	}

	rd = read()
	want := &ShipReviewLedger{Total: 5, Fixed: 1, DeferredByReason: map[string]int{"needs-direction": 1}, Unaccounted: 3}
	if !reflect.DeepEqual(rd.ReviewLedger, want) {
		t.Errorf("ReviewLedger = %+v, want %+v", rd.ReviewLedger, want)
	}
	if rd.ReviewLedgerNote != "" {
		t.Errorf("ReviewLedgerNote = %q, want empty once a total is recorded", rd.ReviewLedgerNote)
	}
	if fixed, _ := rd.Healing["fixed"].([]any); len(fixed) != 2 {
		t.Errorf("Healing.fixed = %v, want both records verbatim", rd.Healing["fixed"])
	}
}

// ---------------------------------------------------------------------------
// duplicate step names (hand-built states only: ship_prepare never repeats a name)
// ---------------------------------------------------------------------------

// setSteps replaces data["steps"] in the state file with one pending entry
// per name, in order.
func setSteps(t *testing.T, path string, names ...string) {
	t.Helper()
	data := readStateData(t, path)
	steps := make([]any, 0, len(names))
	for _, n := range names {
		steps = append(steps, map[string]any{"name": n, "kind": "tracked", "status": "pending"})
	}
	data["steps"] = steps
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// stepStatuses returns "name:status" for each steps[] entry, in order.
func stepStatuses(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for _, s := range readStateData(t, path)["steps"].([]any) {
		sm := s.(map[string]any)
		out = append(out, fmt.Sprintf("%v:%v", sm["name"], sm["status"]))
	}
	return out
}

// TestShipState_DuplicateStepName_ActionsTargetFirstUnfinishedEntry drives
// a pipeline with commit twice through begin-step, complete-step, skip and
// fail, and checks that each action changes only the first commit entry that
// is not completed or skipped, and that the summary names its position.
func TestShipState_DuplicateStepName_ActionsTargetFirstUnfinishedEntry(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch := "feat/dup-step"
	checkoutBranch(t, dir, branch)
	path := shipStateInitFixture(t, dir, branch)
	setSteps(t, path, "commit", "harden", "commit", "pr")

	call := func(action, step string, detail map[string]any) ShipStepNarrationOut {
		t.Helper()
		d := map[string]any{"branch": branch, "detail": "concise"}
		for k, v := range detail {
			d[k] = v
		}
		out, err := shipState(dir, dir, ShipStateIn{Action: action, Step: step, Detail: d}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("%s %s: %v", action, step, err)
		}
		return out.(ShipStepNarrationOut)
	}

	call("begin-step", "commit", nil)
	if out := call("complete-step", "commit", map[string]any{"result": "first"}); !strings.Contains(out.Summary, "(1 of 4)") {
		t.Errorf("complete-step summary = %q, want position (1 of 4)", out.Summary)
	}
	call("begin-step", "harden", nil)
	call("complete-step", "harden", nil)

	out := call("skip", "commit", map[string]any{"reason": "nothing to commit"})
	if !strings.Contains(out.Summary, "(3 of 4)") {
		t.Errorf("skip summary = %q, want position (3 of 4)", out.Summary)
	}
	want := []string{"commit:completed", "harden:completed", "commit:skipped", "pr:pending"}
	if got := stepStatuses(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("steps after skip = %v, want %v", got, want)
	}
	first := findStepMap(t, readStateData(t, path), "commit")
	if first["result"] != "first" {
		t.Errorf("first commit result = %v, want %q (skip must not touch it)", first["result"], "first")
	}
	if _, has := first["reason"]; has {
		t.Errorf("first commit has a skip reason: %v", first)
	}
}

// TestShipState_DuplicateStepName_FailThenRetryTargetsSameEntry checks that
// fail and the following begin-step act on the first commit while it is
// failed, not on the later pending commit.
func TestShipState_DuplicateStepName_FailThenRetryTargetsSameEntry(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch := "feat/dup-step-fail"
	checkoutBranch(t, dir, branch)
	path := shipStateInitFixture(t, dir, branch)
	setSteps(t, path, "commit", "harden", "commit")

	for _, action := range []string{"begin-step", "fail", "begin-step"} {
		if _, err := shipState(dir, dir, ShipStateIn{
			Action: action, Step: "commit",
			Detail: map[string]any{"branch": branch, "error": "boom", "detail": "concise"},
		}, fixedNow(time.Now())); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	want := []string{"commit:in_progress", "harden:pending", "commit:pending"}
	if got := stepStatuses(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

// TestShipState_DuplicateStepName_AlreadyDonePerOccurrence checks that a
// journal entry for the first commit does not mark the second commit as
// already done, and that a "commit#2" entry does.
func TestShipState_DuplicateStepName_AlreadyDonePerOccurrence(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch := "feat/dup-step-journal"
	checkoutBranch(t, dir, branch)
	path := shipStateInitFixture(t, dir, branch)
	setSteps(t, path, "commit", "commit")
	setStepStatus(t, path, "commit", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	// setStepStatus changes every entry with the name; reset the second one.
	data := readStateData(t, path)
	data["steps"].([]any)[1].(map[string]any)["status"] = "pending"
	raw, _ := json.Marshal(data)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	setSideEffectEntry(t, path, "commit", "sha", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")

	begin := func() bool {
		t.Helper()
		out, err := shipState(dir, dir, ShipStateIn{
			Action: "begin-step", Step: "commit", Detail: map[string]any{"branch": branch},
		}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("begin-step: %v", err)
		}
		return out.(ShipStepNarrationOut).AlreadyDone
	}
	if begin() {
		t.Error(`AlreadyDone = true for the second commit, want false (only sideEffects["commit"] exists)`)
	}
	setSideEffectEntry(t, path, "commit#2", "sha", "feedfacefeedfacefeedfacefeedfacefeedface")
	if !begin() {
		t.Error(`AlreadyDone = false for the second commit, want true (sideEffects["commit#2"] exists)`)
	}
}

// ---------------------------------------------------------------------------
// commit-check
// ---------------------------------------------------------------------------

// commitCheckFixture builds a git repository on branch with one commit, a
// ship state whose commit step is in_progress, and returns the repository
// directory and the ship state file path. The ship state lives under the
// data directory inside the repository, so every commit-check call also
// proves that the data directory is not staged.
func commitCheckFixture(t *testing.T, branch string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	path := shipStateInitFixture(t, dir, branch)
	setStepStatus(t, path, "execute", "completed", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
	setStepStatus(t, path, "commit", "in_progress", map[string]any{"startedAt": "2026-01-01T00:00:00Z"})
	// No test pushes for real. A test that checks the push stubs it again.
	stubPushBestEffort(t, true, "")
	return dir, path
}

// runCommitCheck calls the commit-check action through the dispatcher with
// root and workDir both set to dir.
func runCommitCheck(t *testing.T, dir, branch string) (ShipCommitCheckOut, error) {
	t.Helper()
	out, err := shipState(dir, dir, ShipStateIn{
		Action: "commit-check",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)))
	if err != nil {
		return ShipCommitCheckOut{}, err
	}
	res, ok := out.(ShipCommitCheckOut)
	if !ok {
		t.Fatalf("commit-check output = %T, want ShipCommitCheckOut", out)
	}
	return res, nil
}

// gitOut runs git in dir and returns its trimmed stdout.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := execRun(dir, "git", args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
}

// commitStepEntry returns the commit step entry of the state file at path.
func commitStepEntry(t *testing.T, path string) map[string]any {
	t.Helper()
	for _, s := range readStateData(t, path)["steps"].([]any) {
		if sm, ok := s.(map[string]any); ok && sm["name"] == "commit" {
			return sm
		}
	}
	t.Fatalf("no commit step in %s", path)
	return nil
}

// writeExecuteWaves writes an execute state for branch under root whose
// waves list is waves.
func writeExecuteWaves(t *testing.T, root, branch string, waves []any) {
	t.Helper()
	st, err := state.Init(root, "execute", branch, "sess-exec")
	if err != nil {
		t.Fatalf("init execute state: %v", err)
	}
	st.Data["waves"] = waves
	if err := state.Write(st); err != nil {
		t.Fatalf("write execute state: %v", err)
	}
}

// TestShipState_CommitCheck_DirtyStagesAndKeepsStep checks that a dirty tree is staged without the data directory, stores commitBaseHead, and leaves the commit step in_progress.
func TestShipState_CommitCheck_DirtyStagesAndKeepsStep(t *testing.T) {
	branch := "feat/cc-dirty"
	dir, path := commitCheckFixture(t, branch)
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	writeFile(t, filepath.Join(dir, "b.txt"), "b")
	head := gitOut(t, dir, "rev-parse", "HEAD")

	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("commit-check: %v", err)
	}
	if out.Clean || out.StagedCount != 2 || out.StepCompleted || out.Result != "" {
		t.Errorf("out = %+v, want clean=false stagedCount=2 stepCompleted=false result=\"\"", out)
	}
	if out.Next != "Changes are staged. Dispatch the commit agent, then 7c2, then complete-step." {
		t.Errorf("next = %q", out.Next)
	}
	staged := gitOut(t, dir, "diff", "--cached", "--name-only")
	if staged != "a.txt\nb.txt" {
		t.Errorf("staged = %q, want a.txt and b.txt only (no %s path)", staged, paths.DataDir)
	}
	data := readStateData(t, path)
	if data["commitBaseHead"] != head {
		t.Errorf("commitBaseHead = %v, want %s", data["commitBaseHead"], head)
	}
	if got := commitStepEntry(t, path)["status"]; got != "in_progress" {
		t.Errorf("commit status = %v, want in_progress", got)
	}
}

// TestShipState_CommitCheck_CleanCountsWaveCommits checks that a clean tree at commitBaseHead counts committed waves, records one decision, and completes the commit step.
func TestShipState_CommitCheck_CleanCountsWaveCommits(t *testing.T) {
	branch := "feat/cc-waves"
	dir, path := commitCheckFixture(t, branch)
	writeExecuteWaves(t, dir, branch, []any{
		map[string]any{"number": 1, "committedSha": "aaaaaaa"},
		map[string]any{"number": 2, "committedSha": ""},
		map[string]any{"number": 3, "committedSha": "bbbbbbb"},
		"not a wave object",
	})

	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("commit-check: %v", err)
	}
	wantResult := "nothing to commit: execute committed 2 wave commit(s)"
	if !out.Clean || out.StagedCount != 0 || out.WaveCommits != 2 || !out.StepCompleted || out.Result != wantResult {
		t.Errorf("out = %+v, want clean, waveCommits=2, stepCompleted, result %q", out, wantResult)
	}
	if out.Next != "Commit step completed. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step." {
		t.Errorf("next = %q", out.Next)
	}
	if len(out.Todos) == 0 || out.Display == "" {
		t.Errorf("todos/display missing: todos=%d display=%q", len(out.Todos), out.Display)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", out.Warnings)
	}
	step := commitStepEntry(t, path)
	if step["status"] != "completed" || step["result"] != wantResult {
		t.Errorf("commit step = %v, want completed with result %q", step, wantResult)
	}
	if step["completedAt"] != "2026-01-01T00:05:00Z" {
		t.Errorf("commit step completedAt = %v, want the call time 2026-01-01T00:05:00Z", step["completedAt"])
	}
	data := readStateData(t, path)
	decisions, _ := data["decisions"].([]any)
	if len(decisions) != 1 {
		t.Fatalf("decisions = %v, want 1 entry", decisions)
	}
	d := decisions[0].(map[string]any)
	if d["step"] != "commit" || d["decision"] != wantResult {
		t.Errorf("decision = %v, want step commit and decision %q", d, wantResult)
	}
	if _, ok := data["sideEffects"]; ok {
		t.Errorf("sideEffects = %v, want absent for a nothing-to-commit step", data["sideEffects"])
	}
	if data["commitBaseHead"] != gitOut(t, dir, "rev-parse", "HEAD") {
		t.Errorf("commitBaseHead = %v, want HEAD", data["commitBaseHead"])
	}
}

// TestShipCommitCheckOut_DisplayIsRaw checks that the display field is tagged
// to render verbatim, so the multi-line progress block is not code-fenced.
func TestShipCommitCheckOut_DisplayIsRaw(t *testing.T) {
	field, ok := reflect.TypeOf(ShipCommitCheckOut{}).FieldByName("Display")
	if !ok {
		t.Fatal("ShipCommitCheckOut has no Display field")
	}
	if got := field.Tag.Get("render"); got != "raw" {
		t.Errorf(`Display render tag = %q, want "raw"`, got)
	}
}

// TestShipState_CommitCheck_CleanNoExecuteState checks the clean-tree result when the branch has no execute state.
func TestShipState_CommitCheck_CleanNoExecuteState(t *testing.T) {
	branch := "feat/cc-clean"
	dir, path := commitCheckFixture(t, branch)

	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("commit-check: %v", err)
	}
	want := "nothing to commit: the working tree is clean"
	if out.WaveCommits != 0 || out.Result != want || !out.StepCompleted {
		t.Errorf("out = %+v, want waveCommits=0 result %q", out, want)
	}
	if got := commitStepEntry(t, path)["result"]; got != want {
		t.Errorf("stored result = %v, want %q", got, want)
	}
	if !strings.HasPrefix(out.Result, commitNothingPrefix) {
		t.Errorf("result %q does not start with commitNothingPrefix", out.Result)
	}
}

// TestShipState_CommitCheck_UnreadableExecuteStateWarns checks that an unreadable execute state gives 0 wave commits and a warning.
func TestShipState_CommitCheck_UnreadableExecuteStateWarns(t *testing.T) {
	branch := "feat/cc-badexec"
	dir, _ := commitCheckFixture(t, branch)
	bad := filepath.Join(dir, paths.DataDir, paths.RunsSubdir,
		fmt.Sprintf("execute-%s-20260101T000000Z.json", state.SlugifyBranch(branch)))
	writeFile(t, bad, "{not json")

	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("commit-check: %v", err)
	}
	if out.WaveCommits != 0 || out.Result != "nothing to commit: the working tree is clean" {
		t.Errorf("out = %+v, want waveCommits=0 and the clean-tree result", out)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "execute state not read") {
		t.Errorf("warnings = %v, want one execute-state warning", out.Warnings)
	}
}

// TestShipState_CommitCheck_LandedCommitAfterInterrupt checks that later calls keep commitBaseHead and that a clean tree past it journals HEAD and completes the step.
func TestShipState_CommitCheck_LandedCommitAfterInterrupt(t *testing.T) {
	branch := "feat/cc-landed"
	dir, path := commitCheckFixture(t, branch)
	base := gitOut(t, dir, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	if _, err := runCommitCheck(t, dir, branch); err != nil {
		t.Fatalf("first commit-check: %v", err)
	}
	mustRun(t, dir, "git", "commit", "-m", "first")

	// A later dirty call keeps the stored base.
	writeFile(t, filepath.Join(dir, "b.txt"), "b")
	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("second commit-check: %v", err)
	}
	if out.Clean || out.StagedCount != 1 {
		t.Errorf("second out = %+v, want dirty with 1 staged path", out)
	}
	if got := readStateData(t, path)["commitBaseHead"]; got != base {
		t.Errorf("commitBaseHead after second call = %v, want unchanged %s", got, base)
	}
	mustRun(t, dir, "git", "commit", "-m", "second")
	head := gitOut(t, dir, "rev-parse", "HEAD")

	out, err = runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("third commit-check: %v", err)
	}
	want := "committed " + head[:7]
	if !out.Clean || !out.StepCompleted || out.Result != want {
		t.Errorf("third out = %+v, want clean, completed, result %q", out, want)
	}
	if out.Next != "Commit step completed from the landed commit. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step." {
		t.Errorf("next = %q", out.Next)
	}
	data := readStateData(t, path)
	if data["commitBaseHead"] != base {
		t.Errorf("commitBaseHead = %v, want unchanged %s", data["commitBaseHead"], base)
	}
	entry, ok := data["sideEffects"].(map[string]any)["commit"].(map[string]any)
	if !ok || entry["kind"] != "sha" || entry["ref"] != head {
		t.Errorf("sideEffects.commit = %v, want kind sha ref %s", data["sideEffects"], head)
	}
	if decisions, _ := data["decisions"].([]any); len(decisions) != 0 {
		t.Errorf("decisions = %v, want none for a landed commit", decisions)
	}
	if step := commitStepEntry(t, path); step["status"] != "completed" || step["result"] != want || step["completedAt"] != "2026-01-01T00:05:00Z" {
		t.Errorf("commit step = %v, want completed with result %q and completedAt 2026-01-01T00:05:00Z", step, want)
	}
}

// TestShipStateCommitCheck_PushOnCompletedStep checks that commit-check pushes the work directory when it completes the step, for a clean tree and for a landed commit, and adds the push warning without changing stepCompleted.
func TestShipStateCommitCheck_PushOnCompletedStep(t *testing.T) {
	t.Run("nothing to commit pushes with no warning", func(t *testing.T) {
		branch := "feat/cc-push-clean"
		dir, _ := commitCheckFixture(t, branch)
		calls := stubPushBestEffort(t, true, "")
		out, err := runCommitCheck(t, dir, branch)
		if err != nil {
			t.Fatalf("commit-check: %v", err)
		}
		if !out.StepCompleted || len(out.Warnings) != 0 {
			t.Errorf("out = %+v, want stepCompleted and no warnings", out)
		}
		if len(*calls) != 1 || (*calls)[0] != dir {
			t.Errorf("push calls = %v, want one call in %s", *calls, dir)
		}
	})
	t.Run("push warning is added and the step stays completed", func(t *testing.T) {
		branch := "feat/cc-push-warn"
		dir, path := commitCheckFixture(t, branch)
		want := pushFailedWarning("auth", "denied")
		calls := stubPushBestEffort(t, false, want)
		writeFile(t, filepath.Join(dir, "a.txt"), "a")
		if _, err := runCommitCheck(t, dir, branch); err != nil {
			t.Fatalf("first commit-check: %v", err)
		}
		mustRun(t, dir, "git", "commit", "-m", "first")
		if len(*calls) != 0 {
			t.Fatalf("push calls after a dirty check = %v, want none", *calls)
		}
		out, err := runCommitCheck(t, dir, branch)
		if err != nil {
			t.Fatalf("second commit-check: %v", err)
		}
		if !out.StepCompleted || len(out.Warnings) != 1 || out.Warnings[0] != want {
			t.Errorf("out = %+v, want stepCompleted and warnings [%q]", out, want)
		}
		if len(*calls) != 1 {
			t.Errorf("push calls = %v, want 1", *calls)
		}
		if got := commitStepEntry(t, path)["status"]; got != "completed" {
			t.Errorf("commit status = %v, want completed", got)
		}
	})
	t.Run("push warning joins an execute-state warning", func(t *testing.T) {
		branch := "feat/cc-push-both"
		dir, _ := commitCheckFixture(t, branch)
		stubPushBestEffort(t, false, "push skipped: no remote origin")
		writeFile(t, filepath.Join(dir, paths.DataDir, paths.RunsSubdir,
			fmt.Sprintf("execute-%s-20260101T000000Z.json", state.SlugifyBranch(branch))), "{not json")
		out, err := runCommitCheck(t, dir, branch)
		if err != nil {
			t.Fatalf("commit-check: %v", err)
		}
		if len(out.Warnings) != 2 || out.Warnings[1] != "push skipped: no remote origin" {
			t.Errorf("warnings = %v, want the execute-state warning then the push warning", out.Warnings)
		}
	})
}

// TestShipStateCommitCheck_DirtyTreeDoesNotPush checks that a call that hands the step to the commit skill does not push.
func TestShipStateCommitCheck_DirtyTreeDoesNotPush(t *testing.T) {
	branch := "feat/cc-push-dirty"
	dir, _ := commitCheckFixture(t, branch)
	calls := stubPushBestEffort(t, true, "")
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("commit-check: %v", err)
	}
	if out.StepCompleted || len(out.Warnings) != 0 {
		t.Errorf("out = %+v, want a dirty hand-off with no warnings", out)
	}
	if len(*calls) != 0 {
		t.Errorf("push calls = %v, want none", *calls)
	}
}

// TestShipState_CommitCheck_StepNotInProgress checks that a commit step that is not in_progress gives a DomainError before any staging.
func TestShipState_CommitCheck_StepNotInProgress(t *testing.T) {
	branch := "feat/cc-pending"
	dir, path := commitCheckFixture(t, branch)
	setStepStatus(t, path, "commit", "pending", nil)
	writeFile(t, filepath.Join(dir, "a.txt"), "a")

	_, err := runCommitCheck(t, dir, branch)
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v, want DomainError", err)
	}
	if de.Suggestion != "Call begin-step for commit first, then call commit-check again." {
		t.Errorf("suggestion = %q", de.Suggestion)
	}
	if staged := gitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged = %q, want nothing staged before the step check passes", staged)
	}
	if _, ok := readStateData(t, path)["commitBaseHead"]; ok {
		t.Error("commitBaseHead set, want absent after a rejected call")
	}
}

// TestShipState_CommitCheck_NoCommitStep checks that a pipeline with no commit step gives a DataError.
func TestShipState_CommitCheck_NoCommitStep(t *testing.T) {
	branch := "feat/cc-nostep"
	dir, path := commitCheckFixture(t, branch)
	setSteps(t, path, "execute", "review")

	_, err := runCommitCheck(t, dir, branch)
	var de *mcpserver.DataError
	if !errors.As(err, &de) || de.Suggestion == "" {
		t.Fatalf("err = %v, want DataError with a Suggestion", err)
	}
}

// TestShipState_CommitCheck_GitFailures checks that each failed git call gives an InfraError and stores no commitBaseHead.
func TestShipState_CommitCheck_GitFailures(t *testing.T) {
	for _, sub := range []string{"add", "diff", "rev-parse"} {
		t.Run(sub, func(t *testing.T) {
			branch := "feat/cc-git-" + sub
			dir, path := commitCheckFixture(t, branch)
			writeFile(t, filepath.Join(dir, "a.txt"), "a")
			prev := shipCommitCheckGit
			shipCommitCheckGit = func(d string, args ...string) (string, error) {
				if args[0] == sub {
					return "", errors.New("git exploded")
				}
				return prev(d, args...)
			}
			t.Cleanup(func() { shipCommitCheckGit = prev })

			_, err := runCommitCheck(t, dir, branch)
			var ie *mcpserver.InfraError
			if !errors.As(err, &ie) {
				t.Fatalf("err = %v, want InfraError", err)
			}
			if ie.Suggestion != "Check the repository state with git status, then call commit-check again." {
				t.Errorf("suggestion = %q", ie.Suggestion)
			}
			if !strings.Contains(ie.Msg, "git "+sub) {
				t.Errorf("msg = %q, want it to name git %s", ie.Msg, sub)
			}
			if _, ok := readStateData(t, path)["commitBaseHead"]; ok {
				t.Error("commitBaseHead set, want absent after a git failure")
			}
			// A failure after git add leaves the staging in place.
			wantStaged := "a.txt"
			if sub == "add" {
				wantStaged = ""
			}
			if staged := gitOut(t, dir, "diff", "--cached", "--name-only"); staged != wantStaged {
				t.Errorf("staged = %q, want %q", staged, wantStaged)
			}
		})
	}
}

// TestShipState_CommitCheck_NotAGitRepository checks that a work directory outside git gives an InfraError.
func TestShipState_CommitCheck_NotAGitRepository(t *testing.T) {
	branch := "feat/cc-nogit"
	root, _ := commitCheckFixture(t, branch)
	workDir := t.TempDir()

	_, err := shipState(root, workDir, ShipStateIn{
		Action: "commit-check",
		Detail: map[string]any{"branch": branch},
	}, fixedNow(time.Now()))
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) || ie.Suggestion == "" {
		t.Fatalf("err = %v, want InfraError with a Suggestion", err)
	}
}

// TestShipState_CommitCheck_WriteFailureDirty checks that a failed state write on a dirty tree keeps the staging and persists no commitBaseHead.
func TestShipState_CommitCheck_WriteFailureDirty(t *testing.T) {
	branch := "feat/cc-wfail-dirty"
	dir, path := commitCheckFixture(t, branch)
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })

	_, err := runCommitCheck(t, dir, branch)
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) || ie.Suggestion == "" {
		t.Fatalf("err = %v, want InfraError with a Suggestion", err)
	}
	// Staging ran before the write, so it stays; the state file is unchanged.
	if staged := gitOut(t, dir, "diff", "--cached", "--name-only"); staged != "a.txt" {
		t.Errorf("staged = %q, want a.txt", staged)
	}
	if _, ok := readStateData(t, path)["commitBaseHead"]; ok {
		t.Error("commitBaseHead persisted, want absent after a failed write")
	}
}

// TestShipState_CommitCheck_WriteFailureClean checks that a failed state write on a clean tree persists no decision, no commitBaseHead, and no step change.
func TestShipState_CommitCheck_WriteFailureClean(t *testing.T) {
	branch := "feat/cc-wfail-clean"
	dir, path := commitCheckFixture(t, branch)
	useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })

	_, err := runCommitCheck(t, dir, branch)
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) || ie.Suggestion == "" {
		t.Fatalf("err = %v, want InfraError with a Suggestion", err)
	}
	data := readStateData(t, path)
	if _, ok := data["commitBaseHead"]; ok {
		t.Error("commitBaseHead persisted, want absent after a failed write")
	}
	if decisions, _ := data["decisions"].([]any); len(decisions) != 0 {
		t.Errorf("decisions = %v, want none after a failed write", decisions)
	}
	if got := commitStepEntry(t, path)["status"]; got != "in_progress" {
		t.Errorf("commit status = %v, want in_progress after a failed write", got)
	}
}

// TestShipState_CommitCheck_DirtyWithStoredBaseSkipsWrite checks that a dirty call with a stored commitBaseHead writes no state.
func TestShipState_CommitCheck_DirtyWithStoredBaseSkipsWrite(t *testing.T) {
	branch := "feat/cc-nowrite"
	dir, _ := commitCheckFixture(t, branch)
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	if _, err := runCommitCheck(t, dir, branch); err != nil {
		t.Fatalf("first commit-check: %v", err)
	}
	writes := 0
	useShipStateWrite(t, func(*state.State) error { writes++; return nil })

	out, err := runCommitCheck(t, dir, branch)
	if err != nil {
		t.Fatalf("second commit-check: %v", err)
	}
	if out.Clean || writes != 0 {
		t.Errorf("clean=%v writes=%d, want a dirty result and no state write", out.Clean, writes)
	}
}

// TestShipState_CommitCheck_ShortSHA checks that shortSHA, which the landed
// commit result uses, cuts a long sha to 7 characters and keeps a short one.
func TestShipState_CommitCheck_ShortSHA(t *testing.T) {
	if got := shortSHA("0123456789abcdef"); got != "0123456" {
		t.Errorf("long sha = %q, want 0123456", got)
	}
	if got := shortSHA("abc"); got != "abc" {
		t.Errorf("short sha = %q, want abc", got)
	}
}

// commitCheckValidateSchema validates the ship state file at path against
// the published ship-state.schema.json.
func commitCheckValidateSchema(t *testing.T, path string) {
	t.Helper()
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state file %s: %v", path, err)
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("unmarshal state file for schema validation: %v", err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Errorf("state file written by commit-check: schema rejected it: %v", err)
	}
}

// TestShipStateSchema_CommitCheckWrites checks that every state file that
// commit-check writes passes ship-state.schema.json: the dirty call that
// stores commitBaseHead, the landed-commit call that journals a sha side
// effect, and the nothing-to-commit call that appends a decision.
func TestShipStateSchema_CommitCheckWrites(t *testing.T) {
	t.Run("dirty then landed commit", func(t *testing.T) {
		branch := "feat/cc-schema-landed"
		dir, path := commitCheckFixture(t, branch)
		writeFile(t, filepath.Join(dir, "a.txt"), "a")
		if _, err := runCommitCheck(t, dir, branch); err != nil {
			t.Fatalf("dirty commit-check: %v", err)
		}
		if _, ok := readStateData(t, path)["commitBaseHead"].(string); !ok {
			t.Fatal("dirty commit-check stored no commitBaseHead")
		}
		commitCheckValidateSchema(t, path)

		mustRun(t, dir, "git", "commit", "-m", "landed")
		out, err := runCommitCheck(t, dir, branch)
		if err != nil {
			t.Fatalf("landed commit-check: %v", err)
		}
		if !out.StepCompleted || !strings.HasPrefix(out.Result, "committed ") {
			t.Fatalf("landed out = %+v, want a completed step with a committed result", out)
		}
		if _, ok := readStateData(t, path)["sideEffects"].(map[string]any)["commit"]; !ok {
			t.Fatal("landed commit-check journaled no commit side effect")
		}
		commitCheckValidateSchema(t, path)
	})
	t.Run("nothing to commit", func(t *testing.T) {
		branch := "feat/cc-schema-clean"
		dir, path := commitCheckFixture(t, branch)
		out, err := runCommitCheck(t, dir, branch)
		if err != nil {
			t.Fatalf("commit-check: %v", err)
		}
		if !out.StepCompleted || !strings.HasPrefix(out.Result, commitNothingPrefix) {
			t.Fatalf("out = %+v, want a completed nothing-to-commit step", out)
		}
		commitCheckValidateSchema(t, path)
	})
}

// TestShipState_CommitCheck_NonStringBaseHead checks that a commitBaseHead
// that is not a string gives a DataError before any staging, and that the
// state file keeps the bad value instead of a new HEAD.
func TestShipState_CommitCheck_NonStringBaseHead(t *testing.T) {
	branch := "feat/cc-badbase"
	dir, path := commitCheckFixture(t, branch)
	data := readStateData(t, path)
	data["commitBaseHead"] = 42
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "a")

	_, err = runCommitCheck(t, dir, branch)
	var de *mcpserver.DataError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v (%T), want *mcpserver.DataError", err, err)
	}
	if !strings.Contains(de.Msg, "commitBaseHead") || de.Suggestion == "" {
		t.Errorf("DataError = %+v, want a message naming commitBaseHead and a suggestion", de)
	}
	if staged := gitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged = %q, want nothing staged", staged)
	}
	if got := readStateData(t, path)["commitBaseHead"]; got != float64(42) {
		t.Errorf("commitBaseHead = %v, want the bad value kept", got)
	}
	if got := commitStepEntry(t, path)["status"]; got != "in_progress" {
		t.Errorf("commit status = %v, want in_progress", got)
	}
}

// TestShipState_CommitCheck_BranchUnresolved checks that a missing
// detail.branch in a work directory outside git gives a DomainError.
func TestShipState_CommitCheck_BranchUnresolved(t *testing.T) {
	dir := t.TempDir()

	_, err := shipState(dir, dir, ShipStateIn{Action: "commit-check"}, fixedNow(time.Now()))
	var de *mcpserver.DomainError
	if !errors.As(err, &de) || de.Suggestion == "" {
		t.Fatalf("err = %v, want DomainError with a Suggestion", err)
	}
	if !strings.Contains(de.Msg, "could not determine branch") {
		t.Errorf("msg = %q, want the branch resolution failure", de.Msg)
	}
}

// TestShipState_CommitCheck_NoShipState checks that a branch with no ship
// state gives a DataError and stages nothing.
func TestShipState_CommitCheck_NoShipState(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeFile(t, filepath.Join(dir, "a.txt"), "a")

	_, err := runCommitCheck(t, dir, "feat/cc-nostate")
	var de *mcpserver.DataError
	if !errors.As(err, &de) || de.Suggestion == "" {
		t.Fatalf("err = %v, want DataError with a Suggestion", err)
	}
	if !errors.Is(err, errNoShipState) {
		t.Errorf("err = %v, want the no-ship-state cause", err)
	}
	if staged := gitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged = %q, want nothing staged", staged)
	}
}

// TestShipState_CommitCheck_ToolSurface checks that the registered ship_state
// tool lists commit-check in its action enum and describes its inputs, side
// effects and errors.
func TestShipState_CommitCheck_ToolSurface(t *testing.T) {
	s := mcpserver.New("test", "0.0.0-test")
	RegisterShipStateTools(s)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var tool *mcp.Tool
	for _, candidate := range resp.Tools {
		if candidate.Name == "ship_state" {
			tool = candidate
		}
	}
	if tool == nil {
		t.Fatal(`no "ship_state" tool registered`)
	}

	var line string
	for _, l := range strings.Split(tool.Description, "\n") {
		if strings.HasPrefix(l, "- commit-check: ") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("tool description has no commit-check line")
	}
	for _, want := range []string{
		"Requires: (none). Optional: detail.branch.",
		"staging", "commitBaseHead", "decide", "complete-step", "side-effect journal",
		"git InfraError", "step-state DomainError",
		commitNothingPrefix + ": execute committed N wave commit(s)",
		commitNothingPrefix + ": the working tree is clean",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("commit-check description %q does not contain %q", line, want)
		}
	}

	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("marshal input schema: %v", err)
	}
	var schema struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("unmarshal input schema: %v", err)
	}
	found := false
	for _, a := range schema.Properties["action"].Enum {
		if a == "commit-check" {
			found = true
		}
	}
	if !found {
		t.Errorf("action enum = %v, want it to contain commit-check", schema.Properties["action"].Enum)
	}
}

// ---------------------------------------------------------------------------
// linkedPlan: complete-step / complete of execute saves the plan run times
// ---------------------------------------------------------------------------

const (
	linkedPlanStart = "2026-10-10T08:20:00Z"
	linkedPlanDone  = "2026-10-10T09:40:00Z"
)

// newLinkedPlanFixture builds a ship run whose execute state links a plan
// run (plan file linkedPlanFile). integrity replaces the plan state
// planIntegrity; nil leaves the plan state as state.Init made it.
func newLinkedPlanFixture(t *testing.T, branch string, integrity map[string]any) planRunCleanupFixture {
	t.Helper()
	f := newPlanRunCleanupFixture(t, branch, false, linkedPlanFile)
	if integrity != nil {
		f.setPlanIntegrity(t, integrity)
	}
	return f
}

// setPlanIntegrity rewrites planIntegrity in the fixture's plan state file.
func (f planRunCleanupFixture) setPlanIntegrity(t *testing.T, integrity map[string]any) {
	t.Helper()
	data := readStateData(t, f.planRunPath)
	data["planIntegrity"] = integrity
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal plan state: %v", err)
	}
	if err := os.WriteFile(f.planRunPath, raw, 0o644); err != nil {
		t.Fatalf("write plan state %s: %v", f.planRunPath, err)
	}
}

// completeStep runs one complete-step or complete call on the fixture's ship
// run and returns the narration output.
func (f planRunCleanupFixture) completeStep(t *testing.T, action, step string, detail map[string]any) ShipStepNarrationOut {
	t.Helper()
	d := map[string]any{"branch": f.branch}
	for k, v := range detail {
		d[k] = v
	}
	out, err := shipState(f.dir, f.dir, ShipStateIn{Action: action, Step: step, Detail: d},
		fixedNow(time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("%s %s: %v", action, step, err)
	}
	narr, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("%s output = %#v, want ShipStepNarrationOut", action, out)
	}
	return narr
}

func TestShipState_LinkedPlan_SavedOnExecuteSuccess(t *testing.T) {
	for _, action := range []string{"complete-step", "complete"} {
		t.Run(action, func(t *testing.T) {
			f := newLinkedPlanFixture(t, "feat/linked-plan-"+action, map[string]any{
				"skillInvoked": linkedPlanStart,
				"done":         linkedPlanDone,
			})

			narr := f.completeStep(t, action, "execute", nil)
			if len(narr.Warnings) != 0 {
				t.Errorf("warnings = %v, want none", narr.Warnings)
			}

			data := f.shipStateOnDisk(t)
			want := map[string]any{
				"planFile":    filepath.Clean(linkedPlanFile(f.dir)),
				"startedAt":   linkedPlanStart,
				"completedAt": linkedPlanDone,
			}
			if got := data[shipLinkedPlanKey]; !reflect.DeepEqual(got, any(want)) {
				t.Errorf("linkedPlan = %#v, want %#v", got, want)
			}
			if !reflect.DeepEqual(narr.LinkedPlan, want) {
				t.Errorf("output linkedPlan = %#v, want the saved %#v", narr.LinkedPlan, want)
			}
			if step := findStepMap(t, data, "execute"); step["status"] != "completed" {
				t.Errorf("execute status = %v, want completed", step["status"])
			}
			if err := shipStateSchemaValidator(t)(data); err != nil {
				t.Errorf("ship state with linkedPlan: schema rejected it: %v", err)
			}
		})
	}
}

func TestShipState_LinkedPlan_CompletedAtAbsent(t *testing.T) {
	cases := map[string]struct {
		integrity map[string]any
		badDone   string // the done value that the warning names; "" means no warning
	}{
		"no done mark":          {map[string]any{"skillInvoked": linkedPlanStart}, ""},
		"done is not RFC 3339":  {map[string]any{"skillInvoked": linkedPlanStart, "done": "yesterday"}, "yesterday"},
		"done is not a string":  {map[string]any{"skillInvoked": linkedPlanStart, "done": true}, "true"},
		"done is an empty text": {map[string]any{"skillInvoked": linkedPlanStart, "done": ""}, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLinkedPlanFixture(t, "feat/linked-plan-no-done", tc.integrity)

			narr := f.completeStep(t, "complete-step", "execute", nil)
			var wantWarnings []string
			if tc.badDone != "" {
				wantWarnings = []string{"Plan end time not saved: the done mark of the plan run of " +
					filepath.Clean(linkedPlanFile(f.dir)) + " (planIntegrity.done) is " + tc.badDone + ", not an RFC 3339 time."}
			}
			if !reflect.DeepEqual(narr.Warnings, wantWarnings) {
				t.Errorf("warnings = %v, want %v", narr.Warnings, wantWarnings)
			}

			data := f.shipStateOnDisk(t)
			want := map[string]any{
				"planFile":  filepath.Clean(linkedPlanFile(f.dir)),
				"startedAt": linkedPlanStart,
			}
			if got := data[shipLinkedPlanKey]; !reflect.DeepEqual(got, any(want)) {
				t.Errorf("linkedPlan = %#v, want %#v (no completedAt)", got, want)
			}
			if err := shipStateSchemaValidator(t)(data); err != nil {
				t.Errorf("ship state with linkedPlan: schema rejected it: %v", err)
			}
		})
	}
}

func TestShipState_LinkedPlan_SecondCompleteStepKeepsFirst(t *testing.T) {
	f := newLinkedPlanFixture(t, "feat/linked-plan-keep", map[string]any{
		"skillInvoked": linkedPlanStart,
		"done":         linkedPlanDone,
	})
	f.completeStep(t, "complete-step", "execute", nil)
	first := f.shipStateOnDisk(t)[shipLinkedPlanKey]

	f.setPlanIntegrity(t, map[string]any{
		"skillInvoked": "2026-10-10T11:00:00Z",
		"done":         "2026-10-10T12:00:00Z",
	})
	narr := f.completeStep(t, "complete-step", "execute", nil)
	if len(narr.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", narr.Warnings)
	}

	if got := f.shipStateOnDisk(t)[shipLinkedPlanKey]; !reflect.DeepEqual(got, first) {
		t.Errorf("linkedPlan after the second call = %#v, want the first %#v", got, first)
	}
	if !reflect.DeepEqual(any(narr.LinkedPlan), first) {
		t.Errorf("output linkedPlan = %#v, want the kept %#v", narr.LinkedPlan, first)
	}
}

// TestShipState_LinkedPlan_NonObjectIsReplaced pins the write side for a
// linkedPlan that is not an object: complete-step replaces it with the saved
// object, because only an object counts as an earlier save.
func TestShipState_LinkedPlan_NonObjectIsReplaced(t *testing.T) {
	f := newLinkedPlanFixture(t, "feat/linked-plan-non-object", map[string]any{
		"skillInvoked": linkedPlanStart,
		"done":         linkedPlanDone,
	})
	st, err := state.Find(f.dir, "ship", f.branch)
	if err != nil || st == nil {
		t.Fatalf("find ship state: st=%v err=%v", st, err)
	}
	setShipLinkedPlan(t, st.Path, "not an object")

	narr := f.completeStep(t, "complete-step", "execute", nil)
	if len(narr.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", narr.Warnings)
	}
	want := map[string]any{
		"planFile":    filepath.Clean(linkedPlanFile(f.dir)),
		"startedAt":   linkedPlanStart,
		"completedAt": linkedPlanDone,
	}
	if got := f.shipStateOnDisk(t)[shipLinkedPlanKey]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("linkedPlan = %#v, want the string replaced by %#v", got, want)
	}
}

func TestShipState_LinkedPlan_NoSaveNoWarning(t *testing.T) {
	integrity := map[string]any{"skillInvoked": linkedPlanStart, "done": linkedPlanDone}

	t.Run("no execute state", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/linked-plan-no-exec", false, nil)
		f.setPlanIntegrity(t, integrity)
		narr := f.completeStep(t, "complete-step", "execute", nil)
		assertNoLinkedPlan(t, f, narr)
	})
	t.Run("execute state without planPath", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/linked-plan-no-path", false, func(string) string { return "" })
		f.setPlanIntegrity(t, integrity)
		narr := f.completeStep(t, "complete-step", "execute", nil)
		assertNoLinkedPlan(t, f, narr)
	})
	t.Run("no plan state for the planPath", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/linked-plan-no-plan", false, func(dir string) string {
			return filepath.Join(dir, "plans", "other.md")
		})
		f.setPlanIntegrity(t, integrity)
		narr := f.completeStep(t, "complete-step", "execute", nil)
		assertNoLinkedPlan(t, f, narr)
	})
	t.Run("step is not execute (complete-step)", func(t *testing.T) {
		f := newLinkedPlanFixture(t, "feat/linked-plan-other-step", integrity)
		narr := f.completeStep(t, "complete-step", "commit", nil)
		assertNoLinkedPlan(t, f, narr)
	})
	t.Run("step is not execute (complete)", func(t *testing.T) {
		f := newLinkedPlanFixture(t, "feat/linked-plan-other-step-legacy", integrity)
		narr := f.completeStep(t, "complete", "commit", nil)
		assertNoLinkedPlan(t, f, narr)
	})
	t.Run("outcome failure", func(t *testing.T) {
		f := newLinkedPlanFixture(t, "feat/linked-plan-failure", integrity)
		narr := f.completeStep(t, "complete-step", "execute", map[string]any{"outcome": "failure", "result": "boom"})
		assertNoLinkedPlan(t, f, narr)
		if step := findStepMap(t, f.shipStateOnDisk(t), "execute"); step["status"] != "failed" {
			t.Errorf("execute status = %v, want failed", step["status"])
		}
	})
}

// assertNoLinkedPlan checks that a call saved no linkedPlan and returned no
// warning.
func assertNoLinkedPlan(t *testing.T, f planRunCleanupFixture, narr ShipStepNarrationOut) {
	t.Helper()
	if len(narr.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", narr.Warnings)
	}
	if narr.LinkedPlan != nil {
		t.Errorf("output linkedPlan = %#v, want none", narr.LinkedPlan)
	}
	if got, has := f.shipStateOnDisk(t)[shipLinkedPlanKey]; has {
		t.Errorf("linkedPlan = %#v, want the key absent", got)
	}
}

func TestShipState_LinkedPlan_StartTimeNotRFC3339(t *testing.T) {
	const (
		absent  = "Plan times not saved: the plan run of %s has no start time (planIntegrity.skillInvoked)."
		invalid = "Plan times not saved: the start time of the plan run of %s (planIntegrity.skillInvoked) is %s, not an RFC 3339 time."
	)
	cases := map[string]struct {
		integrity map[string]any
		warning   func(planFile string) string
	}{
		"skillInvoked absent": {map[string]any{"done": linkedPlanDone},
			func(p string) string { return fmt.Sprintf(absent, p) }},
		"skillInvoked not RFC 3339": {map[string]any{"skillInvoked": "yesterday", "done": linkedPlanDone},
			func(p string) string { return fmt.Sprintf(invalid, p, "yesterday") }},
		"skillInvoked not a string": {map[string]any{"skillInvoked": 42, "done": linkedPlanDone},
			func(p string) string { return fmt.Sprintf(invalid, p, "42") }},
		"planIntegrity has no content": {map[string]any{},
			func(p string) string { return fmt.Sprintf(absent, p) }},
		"planIntegrity is not an object": {nil,
			func(p string) string {
				return "Plan times not saved: the plan run of " + p + " has no planIntegrity object."
			}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLinkedPlanFixture(t, "feat/linked-plan-bad-start", tc.integrity)
			if tc.integrity == nil {
				data := readStateData(t, f.planRunPath)
				data["planIntegrity"] = "x"
				raw, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f.planRunPath, raw, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			wantWarning := tc.warning(filepath.Clean(linkedPlanFile(f.dir)))

			narr := f.completeStep(t, "complete-step", "execute", nil)
			if !reflect.DeepEqual(narr.Warnings, []string{wantWarning}) {
				t.Errorf("warnings = %v, want [%q]", narr.Warnings, wantWarning)
			}

			data := f.shipStateOnDisk(t)
			if got, has := data[shipLinkedPlanKey]; has {
				t.Errorf("linkedPlan = %#v, want the key absent", got)
			}
			if step := findStepMap(t, data, "execute"); step["status"] != "completed" {
				t.Errorf("execute status = %v, want completed", step["status"])
			}
		})
	}
}

// TestShipState_LinkedPlan_PlanStateReadErrorStillCompletesStep forces a read
// error from the plan state lookup: the step still completes, and the output
// carries the warning.
func TestShipState_LinkedPlan_PlanStateReadErrorStillCompletesStep(t *testing.T) {
	for _, action := range []string{"complete-step", "complete"} {
		t.Run(action, func(t *testing.T) {
			f := newLinkedPlanFixture(t, "feat/linked-plan-plan-read-"+action, map[string]any{
				"skillInvoked": linkedPlanStart,
				"done":         linkedPlanDone,
			})
			prev := shipFindPlanRunByPlanFile
			shipFindPlanRunByPlanFile = func(string, string) (*state.State, error) {
				return nil, errors.New("state: readdir runs: permission denied")
			}
			t.Cleanup(func() { shipFindPlanRunByPlanFile = prev })

			narr := f.completeStep(t, action, "execute", nil)

			want := []string{"Plan times not saved: state: readdir runs: permission denied. The dashboard falls back to the history join."}
			if !reflect.DeepEqual(narr.Warnings, want) {
				t.Errorf("warnings = %v, want %v", narr.Warnings, want)
			}
			data := f.shipStateOnDisk(t)
			if got, has := data[shipLinkedPlanKey]; has {
				t.Errorf("linkedPlan = %#v, want the key absent", got)
			}
			if step := findStepMap(t, data, "execute"); step["status"] != "completed" {
				t.Errorf("execute status = %v, want completed", step["status"])
			}
		})
	}
}

// TestShipState_LinkedPlan_LookupErrorStillCompletesStep corrupts the execute
// state file: state.Find returns a read error, the step still completes, and
// the output carries the warning.
func TestShipState_LinkedPlan_LookupErrorStillCompletesStep(t *testing.T) {
	for _, action := range []string{"complete-step", "complete"} {
		t.Run(action, func(t *testing.T) {
			f := newLinkedPlanFixture(t, "feat/linked-plan-lookup-"+action, map[string]any{
				"skillInvoked": linkedPlanStart,
				"done":         linkedPlanDone,
			})
			execSt, err := state.Find(f.dir, "execute", f.branch)
			if err != nil || execSt == nil {
				t.Fatalf("find execute state: st=%v err=%v", execSt, err)
			}
			if err := os.WriteFile(execSt.Path, []byte("{not json"), 0o644); err != nil {
				t.Fatalf("corrupt execute state: %v", err)
			}

			narr := f.completeStep(t, action, "execute", nil)

			if len(narr.Warnings) != 1 {
				t.Fatalf("warnings = %v, want exactly one", narr.Warnings)
			}
			w := narr.Warnings[0]
			if !strings.HasPrefix(w, "Plan times not saved: state: read ") ||
				!strings.HasSuffix(w, ". The dashboard falls back to the history join.") {
				t.Errorf("warning = %q, want the plan-times lookup warning", w)
			}
			data := f.shipStateOnDisk(t)
			if got, has := data[shipLinkedPlanKey]; has {
				t.Errorf("linkedPlan = %#v, want the key absent", got)
			}
			if step := findStepMap(t, data, "execute"); step["status"] != "completed" {
				t.Errorf("execute status = %v, want completed", step["status"])
			}
		})
	}
}

// TestShipStateSchema_LinkedPlan pins the linkedPlan constraints of
// ship-state.schema.json: planFile and startedAt are required, completedAt is
// optional, and no other key is allowed. format date-time is an annotation in
// the default compiler, so a startedAt that is not RFC 3339 is not rejected
// here; shipSaveLinkedPlan only writes RFC 3339 times.
func TestShipStateSchema_LinkedPlan(t *testing.T) {
	validate := shipStateSchemaValidator(t)
	doc := func(linked any) map[string]any {
		return map[string]any{
			"version":    float64(1),
			"startedAt":  "2026-03-01T12:00:00Z",
			"branch":     "feat/schema-linked-plan",
			"flags":      map[string]any{},
			"steps":      []any{map[string]any{"name": "execute", "status": "completed"}},
			"linkedPlan": linked,
		}
	}
	const start, end = "2026-10-10T08:20:00Z", "2026-10-10T09:40:00Z"

	accepted := map[string]map[string]any{
		"start only":     {"planFile": "/p/x.md", "startedAt": start},
		"start and done": {"planFile": "/p/x.md", "startedAt": start, "completedAt": end},
	}
	for name, linked := range accepted {
		if err := validate(doc(linked)); err != nil {
			t.Errorf("%s: want accepted, got %v", name, err)
		}
	}

	rejected := map[string]any{
		"missing startedAt":    map[string]any{"planFile": "/p/x.md"},
		"missing planFile":     map[string]any{"startedAt": start},
		"extra key":            map[string]any{"planFile": "/p/x.md", "startedAt": start, "runId": "plan-x"},
		"startedAt not a text": map[string]any{"planFile": "/p/x.md", "startedAt": float64(42)},
		"completedAt not text": map[string]any{"planFile": "/p/x.md", "startedAt": start, "completedAt": true},
		"linkedPlan is a text": "x",
		"linkedPlan is a list": []any{},
	}
	for name, linked := range rejected {
		if err := validate(doc(linked)); err == nil {
			t.Errorf("%s: want schema rejection, got nil", name)
		}
	}
}

// ---------------------------------------------------------------------------
// defer deferredId and healing_record fixed with deferredId
// ---------------------------------------------------------------------------

// TestShipStateDefer_StateWriteFailsAfterDeferredWrite pins the failure of
// the state write that follows a good item write: the call fails with an
// InfraError that names the item, the item file stays, and the state file is
// unchanged. After a write of a new item the recovery closes it before a retry.
// When the text is in an older item, the recovery keeps that item.
func TestShipStateDefer_StateWriteFailsAfterDeferredWrite(t *testing.T) {
	shipErrSkipAsRoot(t)
	branch := "feat/defer-state-fail"
	dir, path := deferFixture(t, branch)
	before := shipErrReadFile(t, path)
	shipErrChmod(t, filepath.Dir(path), 0o555)

	_, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: map[string]any{
		"branch": branch, "severity": "low", "file": "a.go", "title": "nit",
	}}, fixedNow(time.Date(2026, 10, 12, 3, 0, 0, 0, time.UTC)))
	text, _ := requireShipErr(t, err, shipErrInfra)
	rows := storedDeferred(t, dir)
	if len(rows) != 1 || rows[0].Description != "nit" {
		t.Fatalf("rows = %+v, want the one open item", rows)
	}
	id := rows[0].ID
	for _, want := range []string{
		"retry ship_state defer.",
		"Deferred item " + id + " is written. If you retry, call ship_state with action deferred_resolve and detail.id " + id + " first: a retry adds a second item. Retry without it only when you accept the second item.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("error text = %q, want it to contain %q", text, want)
		}
	}

	// Two calls with one needs-direction text: the second finds it in the first item.
	needsDirection := func() string {
		_, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: map[string]any{
			"branch": branch, "severity": "low", "file": "b.go", "title": "A or B", "reason": history.ReasonNeedsDirection,
		}}, fixedNow(time.Date(2026, 10, 12, 3, 1, 0, 0, time.UTC)))
		text, _ := requireShipErr(t, err, shipErrInfra)
		return text
	}
	needsDirection()
	files := itemFileNames(t, dir)
	want := "Deferred item " + storedDeferred(t, dir)[1].ID + " holds the text. Do not close it before the retry: a retry adds no second file."
	if text := needsDirection(); !strings.Contains(text, want) {
		t.Errorf("error text = %q, want it to contain %q", text, want)
	}
	if got := itemFileNames(t, dir); len(got) != 2 || !slices.Equal(got, files) {
		t.Errorf("item files = %v, want no new file: %v", got, files)
	}
	if after := shipErrReadFile(t, path); !bytes.Equal(after, before) {
		t.Error("ship state changed by a failed state write")
	}
}

// deferredFixedFixture runs a ship state on branch with one deferred finding
// (title "unchecked error" in a.go) written by defer through the real item
// store. It returns the repo dir, the state path and the deferredId of the
// run entry.
func deferredFixedFixture(t *testing.T, branch string) (dir, path, id string) {
	t.Helper()
	dir, path = deferFixture(t, branch)
	deferOnce(t, dir, branch, "a.go", "unchecked error", "", time.Date(2026, 10, 12, 3, 0, 0, 0, time.UTC))
	id, _ = deferredStateEntry(t, path, 0)["deferredId"].(string)
	if id == "" {
		t.Fatalf("deferredFindings[0] = %v, want a deferredId", deferredStateEntry(t, path, 0))
	}
	return dir, path, id
}

// healingFixedWithID runs one healing_record kind fixed call on branch with
// the given deferredId value (and overrides of the finding fields) and returns
// the raw result.
func healingFixedWithID(dir, branch string, deferredID any, overrides map[string]any) (any, error) {
	d := healingFixedDetail(overrides)
	d["branch"] = branch
	d["deferredId"] = deferredID
	return shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: d},
		fixedNow(time.Date(2026, 10, 12, 4, 0, 0, 0, time.UTC)))
}

// healingFixedOut runs healingFixedWithID, checks that the call succeeded and
// returns its response.
func healingFixedOut(t *testing.T, dir, branch string, deferredID any, overrides map[string]any) ShipHealingRecordOut {
	t.Helper()
	out, err := healingFixedWithID(dir, branch, deferredID, overrides)
	if err != nil {
		t.Fatalf("healing_record: %v", err)
	}
	n, ok := out.(ShipHealingRecordOut)
	if !ok {
		t.Fatalf("healing_record output = %T, want ShipHealingRecordOut", out)
	}
	return n
}

// TestShipStateHealingRecord_FixedDeferredIDResolvesRow pins the main path:
// the item files are deleted, the run entry gets fixedInRun:true, the
// fixed record stores the deferredId, and the response echoes it with the
// resolved next.
func TestShipStateHealingRecord_FixedDeferredIDResolvesRow(t *testing.T) {
	branch := "feat/heal-deferred"
	dir, path, id := deferredFixedFixture(t, branch)

	out := healingFixedOut(t, dir, branch, id, nil)
	if !out.Written || out.DeferredID != id || !out.FixedInRun {
		t.Errorf("written=%v deferredId=%q fixedInRun=%v, want true/%q/true", out.Written, out.DeferredID, out.FixedInRun, id)
	}
	if out.Record["deferredId"] != id {
		t.Errorf("record = %v, want deferredId %q", out.Record, id)
	}
	wantFixNext(t, out, "deferred item "+id+" resolved. Continue the fix pass.")
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files = %v, want none after the fix", files)
	}
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Errorf("deferredFindings[0].fixedInRun = %v, want true", got)
	}
	fixed, _ := healingData(t, path)["fixed"].([]any)
	if len(fixed) != 1 {
		t.Fatalf("healing.fixed = %v, want 1 record", fixed)
	}
	if rec, _ := fixed[0].(map[string]any); rec["deferredId"] != id {
		t.Errorf("stored fixed record = %v, want deferredId %q", rec, id)
	}
}

// TestShipStateHealingRecord_FixedDeferredIDAlreadyResolved pins that an item
// with no file counts as resolved: the flag is still set, and next says the
// item was already resolved. A repeat of the same call then changes nothing.
func TestShipStateHealingRecord_FixedDeferredIDAlreadyResolved(t *testing.T) {
	branch := "feat/heal-deferred-resolved"
	dir, path, id := deferredFixedFixture(t, branch)
	if _, err := deferredResolve(dir, id); err != nil {
		t.Fatalf("deferred_resolve: %v", err)
	}

	out := healingFixedOut(t, dir, branch, id, nil)
	if !out.Written || !out.FixedInRun {
		t.Errorf("written=%v fixedInRun=%v, want true/true", out.Written, out.FixedInRun)
	}
	wantFixNext(t, out, "deferred item "+id+" was already resolved. Continue the fix pass.")
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Errorf("deferredFindings[0].fixedInRun = %v, want true", got)
	}

	stateBefore := shipErrReadFile(t, path)
	again := healingFixedOut(t, dir, branch, id, nil)
	if again.Written {
		t.Error("repeat call written = true, want false")
	}
	wantFixNext(t, again, "deferred item "+id+" was already resolved. Continue the fix pass.")
	if after := shipErrReadFile(t, path); !bytes.Equal(after, stateBefore) {
		t.Error("ship state changed by a repeat call that has nothing to change")
	}
}

// TestShipStateHealingRecord_FixedDuplicateStillSetsFlag pins that a fixed
// record that is a duplicate of a stored one still writes the state when the
// deferredId sets fixedInRun for the first time.
func TestShipStateHealingRecord_FixedDuplicateStillSetsFlag(t *testing.T) {
	branch := "feat/heal-deferred-dup"
	dir, path, id := deferredFixedFixture(t, branch)
	healingCall(t, dir, branch, healingFixedDetail(nil))

	out := healingFixedOut(t, dir, branch, id, nil)
	if !out.Written || !strings.HasSuffix(out.Summary, healingNarrDuplicate) {
		t.Errorf("written=%v summary=%q, want true and the duplicate narration", out.Written, out.Summary)
	}
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Errorf("deferredFindings[0].fixedInRun = %v, want true", got)
	}
	if fixed, _ := healingData(t, path)["fixed"].([]any); len(fixed) != 1 {
		t.Errorf("healing.fixed = %v, want the one stored record", fixed)
	}
}

// TestShipStateHealingRecord_FixedWithoutDeferredIDNext pins that a fixed
// record with no deferredId (absent, null, empty or blank) returns the fixed
// next and echoes no deferred field.
func TestShipStateHealingRecord_FixedWithoutDeferredIDNext(t *testing.T) {
	branch := "feat/heal-deferred-none"
	dir, path, _ := deferredFixedFixture(t, branch)
	for _, v := range []any{nil, "", "  "} {
		out := healingFixedOut(t, dir, branch, v, map[string]any{"title": fmt.Sprintf("t %q", v)})
		wantFixNext(t, out, "Fix recorded. Continue the fix pass.")
		if out.DeferredID != "" || out.FixedInRun {
			t.Errorf("deferredId %#v: deferredId=%q fixedInRun=%v, want empty/false", v, out.DeferredID, out.FixedInRun)
		}
		if _, has := out.Record["deferredId"]; has {
			t.Errorf("deferredId %#v: record = %v, want no deferredId", v, out.Record)
		}
	}
	if _, has := deferredStateEntry(t, path, 0)["fixedInRun"]; has {
		t.Error("fixedInRun set although no call named the deferredId")
	}
	if rows := storedDeferred(t, dir); len(rows) != 1 {
		t.Errorf("rows = %+v, want the one open item", rows)
	}
}

// TestShipStateHealingRecord_FixedDeferredIDNotAString pins the input error:
// a deferredId that is not a string is a DomainError with the pinned text,
// with or without a live run, and nothing is written.
func TestShipStateHealingRecord_FixedDeferredIDNotAString(t *testing.T) {
	branch := "feat/heal-deferred-type"
	dir, path, _ := deferredFixedFixture(t, branch)
	stateBefore := shipErrReadFile(t, path)
	itemsBefore := itemFileContents(t, dir)

	for _, v := range []any{float64(7), true, []any{"x"}} {
		_, err := healingFixedWithID(dir, branch, v, nil)
		text, _ := requireShipErr(t, err, shipErrDomain)
		for _, want := range []string{
			"healing_record: detail.deferredId must be a string",
			"pass the deferredId string from the finding's **Deferred-id:** line, or omit it",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("deferredId %#v: error text = %q, want %q", v, text, want)
			}
		}
	}
	if after := shipErrReadFile(t, path); !bytes.Equal(after, stateBefore) {
		t.Error("ship state changed by a rejected call")
	}
	if after := itemFileContents(t, dir); !reflect.DeepEqual(after, itemsBefore) {
		t.Error("item files changed by a rejected call")
	}

	noRun := t.TempDir()
	initGitFixture(t, noRun)
	gitCommit(t, noRun, "initial")
	checkoutBranch(t, noRun, "feat/heal-deferred-type-none")
	_, err := healingFixedWithID(noRun, "feat/heal-deferred-type-none", float64(7), nil)
	requireShipErr(t, err, shipErrDomain)
}

// TestShipStateHealingRecord_SchemaAcceptsDeferFixFlow validates the ship
// state that the real defer then healing_record kind fixed with deferredId
// write against ship-state.schema.json: the deferredFindings entry with
// deferredId and fixedInRun, and the healing.fixed record with deferredId.
// It also pins that the schema rejects a deferredId that is not a string in
// either place.
func TestShipStateHealingRecord_SchemaAcceptsDeferFixFlow(t *testing.T) {
	branch := "feat/heal-deferred-schema"
	dir, path, id := deferredFixedFixture(t, branch)
	if out := healingFixedOut(t, dir, branch, id, nil); !out.Written || !out.FixedInRun {
		t.Fatalf("healing_record = %+v, want written and fixedInRun", out)
	}
	validate := shipStateSchemaValidator(t)
	data := readStateData(t, path)
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Fatalf("deferredFindings[0].fixedInRun = %v, want true", got)
	}
	if err := validate(data); err != nil {
		t.Fatalf("schema rejected the state written by defer then healing_record: %v", err)
	}

	for name, edit := range map[string]func(d map[string]any){
		"deferredFindings[0].deferredId": func(d map[string]any) {
			d["deferredFindings"].([]any)[0].(map[string]any)["deferredId"] = float64(7)
		},
		"healing.fixed[0].deferredId": func(d map[string]any) {
			d["healing"].(map[string]any)["fixed"].([]any)[0].(map[string]any)["deferredId"] = float64(7)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := readStateData(t, path)
			edit(d)
			if err := validate(d); err == nil {
				t.Errorf("%s = 7: want schema rejection, got nil", name)
			}
		})
	}
}

// TestShipStateHealingRecord_FixedDeferredIDNoLiveRun pins that a fixed record
// with a deferredId on a run that already completed returns the no-live-run
// narration, writes nothing, and leaves the item open. Its next
// names the row and says it stays open, so the caller does not count it as
// resolved.
func TestShipStateHealingRecord_FixedDeferredIDNoLiveRun(t *testing.T) {
	branch := "feat/heal-deferred-done"
	dir, path, id := deferredFixedFixture(t, branch)
	data := readStateData(t, path)
	data["pipelineCompletedAt"] = "2026-10-12T05:00:00Z"
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	itemsBefore := itemFileContents(t, dir)

	out := healingFixedOut(t, dir, branch, id, nil)
	if out.Written || !strings.HasSuffix(out.Summary, healingNarrNoLiveRun) || out.FixedInRun || out.DeferredID != "" {
		t.Errorf("out = %+v, want written false, the no-live-run narration, no fixedInRun and no deferredId echo", out)
	}
	if out.Next == nil || out.Next.ID != healingFixNextID ||
		!strings.Contains(out.Next.Instruction, "deferred item "+id+" is not resolved and stays open") ||
		!strings.Contains(out.Next.Instruction, "deferred_resolve") {
		t.Errorf("next = %+v, want %s naming %s as not resolved, with the deferred_resolve recovery", out.Next, healingFixNextID, id)
	}
	if after := shipErrReadFile(t, path); !bytes.Equal(after, raw) {
		t.Error("ship state of a completed run changed")
	}
	if after := itemFileContents(t, dir); !reflect.DeepEqual(after, itemsBefore) {
		t.Error("item files changed without a live run")
	}
}

// TestShipStateHealingRecord_FixedDeferredIDNoStateFile pins the other
// no-live-run form: the branch has no ship state file. The call records
// nothing, and its next says the deferred item stays open.
func TestShipStateHealingRecord_FixedDeferredIDNoStateFile(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch := "feat/heal-deferred-no-state"
	checkoutBranch(t, dir, branch)

	out := healingFixedOut(t, dir, branch, "review-deferred-x-1", nil)
	if out.Written || !strings.HasSuffix(out.Summary, healingNarrNoLiveRun) || out.FixedInRun {
		t.Errorf("out = %+v, want written false, the no-live-run narration and no fixedInRun", out)
	}
	if out.Next == nil || !strings.Contains(out.Next.Instruction, "deferred item review-deferred-x-1 is not resolved and stays open") {
		t.Errorf("next = %+v, want it to say the deferred item stays open", out.Next)
	}
}

// TestShipStateHealingRecord_FixedDeferredIDUnknown pins the two forms of an
// unknown deferredId. An id that no deferredFindings entry carries is a
// DomainError and changes nothing. An id that an entry carries and that names no
// item file counts as resolved.
func TestShipStateHealingRecord_FixedDeferredIDUnknown(t *testing.T) {
	t.Run("not in deferredFindings", func(t *testing.T) {
		branch := "feat/heal-deferred-unknown"
		dir, path, _ := deferredFixedFixture(t, branch)
		stateBefore := shipErrReadFile(t, path)
		itemsBefore := itemFileContents(t, dir)

		_, err := healingFixedWithID(dir, branch, "review-deferred-ghost-9", nil)
		text, _ := requireShipErr(t, err, shipErrDomain)
		for _, want := range []string{
			"is not in deferredFindings",
			"Pass a deferredId from ship_state read deferredFindings",
			"omit detail.deferredId to record the fix without resolving a deferred item",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("error text = %q, want %q", text, want)
			}
		}
		if after := shipErrReadFile(t, path); !bytes.Equal(after, stateBefore) {
			t.Error("ship state changed by a rejected call")
		}
		if after := itemFileContents(t, dir); !reflect.DeepEqual(after, itemsBefore) {
			t.Error("item files changed by a rejected call")
		}
	})
	t.Run("no item file", func(t *testing.T) {
		// An id that the run entry carries and that names no file: an item that
		// is closed, and a key-form id that an older plugin version stored.
		for _, oldID := range []string{"", "review-deferred-2026-10-12T03:00:00Z-1"} {
			branch := "feat/heal-deferred-missing-row"
			dir, path, id := deferredFixedFixture(t, branch)
			if oldID != "" {
				data := readStateData(t, path)
				data["deferredFindings"].([]any)[0].(map[string]any)["deferredId"] = oldID
				writeStateData(t, path, data)
				id = oldID
			}
			if err := os.RemoveAll(items.Dir(dir)); err != nil {
				t.Fatal(err)
			}

			out := healingFixedOut(t, dir, branch, id, nil)
			wantFixNext(t, out, "deferred item "+id+" was already resolved. Continue the fix pass.")
			if got := deferredStateEntry(t, path, 0)["fixedInRun"]; !out.Written || len(out.Warnings) != 0 || got != true {
				t.Errorf("out = %+v, fixedInRun = %v, want a written record, no warning and the flag", out, got)
			}
		}
	})
}

// TestShipStateHealingRecord_FixedDeferredIDBothWritesFail pins a fixed record
// whose item delete and ship state write both fail: the error names both, the
// item files and the state stay, and the retry after the repair closes the item.
func TestShipStateHealingRecord_FixedDeferredIDBothWritesFail(t *testing.T) {
	shipErrSkipAsRoot(t)
	branch := "feat/heal-deferred-both-fail"
	dir, path, id := deferredFixedFixture(t, branch)
	stateBefore, itemsBefore := shipErrReadFile(t, path), itemFileContents(t, dir)
	shipErrChmod(t, items.Dir(dir), 0o555)
	shipErrChmod(t, filepath.Dir(path), 0o555)

	_, err := healingFixedWithID(dir, branch, id, nil)
	text, _ := requireShipErr(t, err, shipErrInfra)
	for _, want := range []string{
		"write ship state to " + path,
		"then retry ship_state healing_record. Deferred item " + id + " is still open: ",
		"the file cannot be removed",
		"The retry tries the delete again and sets fixedInRun.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("error text = %q, want it to contain %q", text, want)
		}
	}
	if !bytes.Equal(stateBefore, shipErrReadFile(t, path)) || !reflect.DeepEqual(itemsBefore, itemFileContents(t, dir)) {
		t.Error("the ship state or the item files changed although both writes failed")
	}

	for _, d := range []string{items.Dir(dir), filepath.Dir(path)} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out := healingFixedOut(t, dir, branch, id, nil)
	wantFixNext(t, out, "deferred item "+id+" resolved. Continue the fix pass.")
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files after the retry = %v, want none", files)
	}
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Errorf("fixedInRun after the retry = %v, want true", got)
	}
}

// TestShipStateHealingRecord_FixedDeferredIDStoreFailures pins a fixed record
// with a deferredId when the item files cannot be deleted: the call succeeds,
// the fix is recorded and flagged, a warning names the cause, and next names the
// deferred_resolve call. The item files stay.
func TestShipStateHealingRecord_FixedDeferredIDStoreFailures(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T, dir, id string)
		wantCause  string
		skipAsRoot bool
	}{
		{"directory cannot be read", func(t *testing.T, dir, _ string) {
			if err := os.RemoveAll(items.Dir(dir)); err != nil {
				t.Fatal(err)
			}
			blockItemDir(t, dir)
		}, "items: read failed", false},
		{"bad header", func(t *testing.T, dir, id string) {
			writeFile(t, filepath.Join(items.Dir(dir), id+".md"), "no header\n")
		}, "the file has no header", false},
		{"delete fails", func(t *testing.T, dir, _ string) { shipErrChmod(t, items.Dir(dir), 0o555) }, "the file cannot be removed", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skipAsRoot {
				shipErrSkipAsRoot(t)
			}
			branch := "feat/heal-deferred-store"
			dir, path, id := deferredFixedFixture(t, branch)
			tt.setup(t, dir, id)

			out := healingFixedOut(t, dir, branch, id, nil)
			if !out.Written || !out.FixedInRun || out.DeferredID != id {
				t.Errorf("out = %+v, want a written record with fixedInRun and deferredId %s", out, id)
			}
			wantFixNext(t, out, "Call ship_state with action deferred_resolve and detail.id "+id+". Continue the fix pass.")
			if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], "Deferred item "+id+" is still open: ") || !strings.Contains(out.Warnings[0], tt.wantCause) {
				t.Errorf("warnings = %q, want one that names %s and %q", out.Warnings, id, tt.wantCause)
			}
			if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
				t.Errorf("deferredFindings[0].fixedInRun = %v, want true", got)
			}
			if _, err := os.Lstat(items.Dir(dir)); err != nil {
				t.Errorf("item path after the call: %v, want it to stay", err)
			}
		})
	}
}

// TestShipStateHealingRecord_FixedDeferredIDStateWriteFails pins the failure
// of the state write that follows the delete of the item files: the item stays
// closed, the flag is not set, and a retry finds the item resolved and sets the
// flag.
func TestShipStateHealingRecord_FixedDeferredIDStateWriteFails(t *testing.T) {
	shipErrSkipAsRoot(t)
	branch := "feat/heal-deferred-state-fail"
	dir, path, id := deferredFixedFixture(t, branch)
	stateBefore := shipErrReadFile(t, path)
	stateDir := filepath.Dir(path)
	shipErrChmod(t, stateDir, 0o555)

	_, err := healingFixedWithID(dir, branch, id, nil)
	text, _ := requireShipErr(t, err, shipErrInfra)
	if !strings.Contains(text, "retry ship_state healing_record.") {
		t.Errorf("error text = %q, want the state-write recovery", text)
	}
	if want := "The item files of deferred item " + id + " are deleted already"; !strings.Contains(text, want) {
		t.Errorf("error text = %q, want it to name the closed item: %q", text, want)
	}
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files = %v, want none", files)
	}
	if after := shipErrReadFile(t, path); !bytes.Equal(after, stateBefore) {
		t.Error("ship state changed by a failed state write")
	}

	if err := os.Chmod(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := healingFixedOut(t, dir, branch, id, nil)
	if !out.Written || !out.FixedInRun {
		t.Errorf("retry written=%v fixedInRun=%v, want true/true", out.Written, out.FixedInRun)
	}
	wantFixNext(t, out, "deferred item "+id+" was already resolved. Continue the fix pass.")
	if got := deferredStateEntry(t, path, 0)["fixedInRun"]; got != true {
		t.Errorf("deferredFindings[0].fixedInRun after the retry = %v, want true", got)
	}
}

// TestHealingCloseDeferred_SetsEveryEntryWithTheID pins that every run
// entry with the deferredId gets the flag (two defers in one group), entries
// with another id or of another type are left as they are, and a second call
// reports no flag change.
func TestHealingCloseDeferred_SetsEveryEntryWithTheID(t *testing.T) {
	const d1, d2 = "20260101T000000Z-aaaaaa", "20260101T000000Z-bbbbbb"
	root := t.TempDir()
	writeItemFile(t, root, d1, "deferred", "k1", "x")
	writeItemFile(t, root, d2, "deferred", "k2", "x")
	other := map[string]any{"deferredId": d2}
	a, b := map[string]any{"deferredId": d1}, map[string]any{"deferredId": d1}
	st := &state.State{Path: "ship.json", Data: map[string]any{"deferredFindings": []any{a, "not an object", other, b}}}

	got, err := healingCloseDeferred(root, st, d1)
	if want := (healingDeferredResult{FlagChanged: true}); err != nil || got != want {
		t.Fatalf("first call = %+v, %v, want %+v", got, err, want)
	}
	if a["fixedInRun"] != true || b["fixedInRun"] != true {
		t.Errorf("entries = %v / %v, want both fixedInRun:true", a, b)
	}
	if _, has := other["fixedInRun"]; has {
		t.Errorf("entry with another id = %v, want it unchanged", other)
	}
	if files := itemFileNames(t, root); !slices.Equal(files, []string{d2 + ".md"}) {
		t.Errorf("item files = %v, want only %s.md", files, d2)
	}
	got, err = healingCloseDeferred(root, st, d1)
	if want := (healingDeferredResult{AlreadyResolved: true}); err != nil || got != want {
		t.Errorf("second call = %+v, %v, want %+v", got, err, want)
	}
}

// TestHealingCloseDeferred_DeferredFindingsNotAList pins how a damaged
// deferredFindings key is told from a missing one: a key that exists and is
// not a list (a string, an object, a number) is a DataError that names the
// state path and the recovery, and a key that is absent or null is the
// unknown-id DomainError. The item file stays in every case.
func TestHealingCloseDeferred_DeferredFindingsNotAList(t *testing.T) {
	const d1 = "20260101T000000Z-aaaaaa"
	tests := []struct {
		name     string
		data     map[string]any
		wantKind shipErrKind
		wantText string
	}{
		{"string", map[string]any{"deferredFindings": "oops"}, shipErrData, "data.deferredFindings in ship.json is not a list"},
		{"object", map[string]any{"deferredFindings": map[string]any{"deferredId": d1}}, shipErrData, "data.deferredFindings in ship.json is not a list"},
		{"number", map[string]any{"deferredFindings": float64(3)}, shipErrData, "data.deferredFindings in ship.json is not a list"},
		{"null", map[string]any{"deferredFindings": nil}, shipErrDomain, "is not in deferredFindings"},
		{"absent", map[string]any{}, shipErrDomain, "is not in deferredFindings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeItemFile(t, root, d1, "deferred", "k1", "x")
			st := &state.State{Path: "ship.json", Data: tt.data}

			_, err := healingCloseDeferred(root, st, d1)
			text, _ := requireShipErr(t, err, tt.wantKind)
			if !strings.Contains(text, tt.wantText) {
				t.Errorf("error text = %q, want it to contain %q", text, tt.wantText)
			}
			if tt.wantKind == shipErrData && !strings.Contains(text, "Call healing_record again without it, and resolve the item with ship_state deferred_resolve") {
				t.Errorf("error text = %q, want the recovery that omits detail.deferredId", text)
			}
			if files := itemFileNames(t, root); len(files) != 1 {
				t.Errorf("item files = %v, want the one file", files)
			}
		})
	}
}

// TestShipStateHealingRecord_FixedDeferredIDDamagedFindings pins the damaged
// deferredFindings key through the handler with the real file store: the
// call fails with a DataError that names the state file, neither store
// changes, and the recovery in the suggestion (the same record without
// detail.deferredId) succeeds and leaves the item open.
func TestShipStateHealingRecord_FixedDeferredIDDamagedFindings(t *testing.T) {
	branch := "feat/heal-deferred-damaged"
	dir, path, id := deferredFixedFixture(t, branch)
	data := readStateData(t, path)
	data["deferredFindings"] = "oops"
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	itemsBefore := itemFileContents(t, dir)

	_, err = healingFixedWithID(dir, branch, id, nil)
	text, _ := requireShipErr(t, err, shipErrData)
	for _, want := range []string{"data.deferredFindings in " + path + " is not a list", "set data.deferredFindings to a list or remove the key"} {
		if !strings.Contains(text, want) {
			t.Errorf("error text = %q, want it to contain %q", text, want)
		}
	}
	if after := shipErrReadFile(t, path); !bytes.Equal(after, raw) {
		t.Error("ship state changed by a rejected call")
	}
	if after := itemFileContents(t, dir); !reflect.DeepEqual(after, itemsBefore) {
		t.Error("item files changed by a rejected call")
	}

	healingCall(t, dir, branch, healingFixedDetail(nil))
	if fixed, _ := healingData(t, path)["fixed"].([]any); len(fixed) != 1 {
		t.Errorf("healing.fixed = %v, want the one record from the recovery call", fixed)
	}
	if rows := storedDeferred(t, dir); len(rows) != 1 || rows[0].ID != id {
		t.Errorf("rows = %+v, want the one open item", rows)
	}
}

// deferFixRowCall runs one defer call on branch at the time at for the
// finding of fixRowSeed (a.go:42, "unchecked error"), with the detail
// overrides applied, and returns the narration.
func deferFixRowCall(t *testing.T, dir, branch string, at time.Time, overrides map[string]any) ShipStepNarrationOut {
	t.Helper()
	detail := map[string]any{
		"branch": branch, "severity": "high", "file": "a.go", "line": float64(42), "title": "unchecked error",
	}
	maps.Copy(detail, overrides)
	out, err := shipState(dir, dir, ShipStateIn{Action: "defer", Detail: detail}, fixedNow(at))
	if err != nil {
		t.Fatalf("defer: %v", err)
	}
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("defer output = %T, want ShipStepNarrationOut", out)
	}
	return n
}

// wantDeferNote checks that the summary and next.instruction of a defer
// response both end with note, and that next keeps its id.
func wantDeferNote(t *testing.T, n ShipStepNarrationOut, note string) {
	t.Helper()
	if !strings.HasSuffix(n.Summary, " "+note) {
		t.Errorf("summary = %q, want suffix %q", n.Summary, " "+note)
	}
	if n.Next == nil || n.Next.ID != deferredNextID || !strings.HasSuffix(n.Next.Instruction, " "+note) {
		t.Errorf("next = %+v, want id %s and an instruction with suffix %q", n.Next, deferredNextID, " "+note)
	}
}

// seedHealingValue sets data.healing in the state file to v, which may be a
// damaged (not an object) value.
func seedHealingValue(t *testing.T, path string, v any) {
	t.Helper()
	data := readStateData(t, path)
	data["healing"] = v
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// deferFixRows reads data.healing.fixProgress back from the state file.
func deferFixRows(t *testing.T, path string) []any {
	t.Helper()
	rows, _ := healingData(t, path)["fixProgress"].([]any)
	return rows
}

// TestShipState_Defer_SetsFixRow pins the row update of a defer call for a
// queued and a fixing row: the row becomes deferred, updatedAt is the call
// time, firstAt and the other fields stay, and deferredId is the id of the
// item file. The summary and next end with the note that echoes the
// write and the prior status. The state on disk validates against the schema.
func TestShipState_Defer_SetsFixRow(t *testing.T) {
	const stamp = "2026-10-13T10:05:00Z"
	at := time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC)
	for _, status := range []string{"queued", "fixing"} {
		t.Run(status, func(t *testing.T) {
			branch := "feat/defer-row-set"
			dir, path := deferFixture(t, branch)
			seedFixProgress(t, path, []any{fixRowSeed(status, nil)})

			n := deferFixRowCall(t, dir, branch, at, nil)
			wantDeferNote(t, n, "Fix-progress row set to deferred (was "+status+").")

			wantID := storedDeferred(t, dir)[0].ID
			want := []any{fixRowSeed("deferred", map[string]any{"updatedAt": stamp, "deferredId": wantID})}
			if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
				t.Errorf("fixProgress = %#v, want %#v", rows, want)
			}
			if got := deferredStateEntry(t, path, 0)["deferredId"]; got != wantID {
				t.Errorf("deferredFindings[0].deferredId = %v, want %s", got, wantID)
			}
			if err := shipStateSchemaValidator(t)(readStateData(t, path)); err != nil {
				t.Errorf("schema rejected the state written by defer: %v", err)
			}
		})
	}
}

// TestShipState_Defer_TitleFallback pins that a defer call with another title
// than the stored row matches the only open row on the same file and line.
// The row keeps its title.
func TestShipState_Defer_TitleFallback(t *testing.T) {
	const stamp = "2026-10-13T10:05:00Z"
	branch := "feat/defer-row-title"
	dir, path := deferFixture(t, branch)
	seedFixProgress(t, path, []any{fixRowSeed("queued", map[string]any{"title": "reworded title"})})

	n := deferFixRowCall(t, dir, branch, time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC), nil)
	wantDeferNote(t, n, "Fix-progress row set to deferred (was queued).")

	want := []any{fixRowSeed("deferred", map[string]any{
		"title": "reworded title", "updatedAt": stamp, "deferredId": storedDeferred(t, dir)[0].ID,
	})}
	if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
		t.Errorf("fixProgress = %#v, want %#v", rows, want)
	}
}

// TestShipState_Defer_KeepsFailed pins the three kept outcomes: a failed row
// stays failed with its updatedAt and gets the deferredId; a deferred row that
// a second defer call reaches gets the new deferredId; a failed row stays
// as it is, with no note, when the item write failed and the entry
// has no deferredId.
func TestShipState_Defer_KeepsFailed(t *testing.T) {
	const old = "2026-10-10T10:00:00Z"
	at := time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC)

	t.Run("failed row gets the id", func(t *testing.T) {
		branch := "feat/defer-row-failed"
		dir, path := deferFixture(t, branch)
		seedFixProgress(t, path, []any{fixRowSeed("failed", nil)})

		n := deferFixRowCall(t, dir, branch, at, nil)
		wantDeferNote(t, n, "Fix-progress row kept failed and got the deferred id.")
		want := []any{fixRowSeed("failed", map[string]any{
			"updatedAt": old, "deferredId": storedDeferred(t, dir)[0].ID,
		})}
		if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
			t.Errorf("fixProgress = %#v, want %#v", rows, want)
		}
	})

	t.Run("second defer on a deferred row", func(t *testing.T) {
		branch := "feat/defer-row-twice"
		dir, path := deferFixture(t, branch)
		seedFixProgress(t, path, []any{fixRowSeed("queued", nil)})

		deferFixRowCall(t, dir, branch, at, nil)
		later := at.Add(time.Minute)
		n := deferFixRowCall(t, dir, branch, later, nil)
		wantDeferNote(t, n, "Fix-progress row kept deferred and got the deferred id.")
		want := []any{fixRowSeed("deferred", map[string]any{
			"updatedAt": "2026-10-13T10:05:00Z", "deferredId": storedDeferred(t, dir)[1].ID,
		})}
		if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
			t.Errorf("fixProgress = %#v, want %#v", rows, want)
		}
	})

	t.Run("failed row, item write failed", func(t *testing.T) {
		branch := "feat/defer-row-failed-nostore"
		dir, path := deferFixture(t, branch)
		blockItemDir(t, dir)
		seedFixProgress(t, path, []any{fixRowSeed("failed", nil)})

		n := deferFixRowCall(t, dir, branch, at, nil)
		if strings.Contains(n.Summary, "Fix-progress row") || strings.Contains(n.Next.Instruction, "Fix-progress row") {
			t.Errorf("summary = %q, next = %q, want no row note when the row does not change", n.Summary, n.Next.Instruction)
		}
		want := []any{fixRowSeed("failed", nil)}
		if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
			t.Errorf("fixProgress = %#v, want %#v", rows, want)
		}
	})
}

// TestShipState_Defer_FixedRowToDeferred pins the rule that a finding that
// was fixed earlier moves to deferred when it is deferred.
func TestShipState_Defer_FixedRowToDeferred(t *testing.T) {
	const stamp = "2026-10-13T10:05:00Z"
	branch := "feat/defer-row-fixed"
	dir, path := deferFixture(t, branch)
	seedFixProgress(t, path, []any{fixRowSeed("fixed", nil)})

	n := deferFixRowCall(t, dir, branch, time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC), nil)
	wantDeferNote(t, n, "Fix-progress row set to deferred (was fixed).")
	want := []any{fixRowSeed("deferred", map[string]any{"updatedAt": stamp, "deferredId": storedDeferred(t, dir)[0].ID})}
	if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
		t.Errorf("fixProgress = %#v, want %#v", rows, want)
	}
}

// TestShipState_Defer_DamagedHealing pins that a damaged data.healing does not
// fail the defer call: the finding is recorded, the summary and next end with
// the warning and the repair step, and the healing value stays as it was.
func TestShipState_Defer_DamagedHealing(t *testing.T) {
	repair := func(path string) string {
		return " — the ship state is damaged. Tell the user to repair the ship state file " + path + " (set the damaged key to {} or [], or remove it)."
	}
	notObject := func(path string) string {
		return "Fix-progress row not updated: data.healing in " + path + " is not an object" + repair(path)
	}
	notList := func(path string) string {
		return "Fix-progress row not updated: data.healing.fixProgress in " + path + " is not a list" + repair(path)
	}
	cases := []struct {
		name    string
		healing any
		warning func(path string) string
	}{
		{"healing is a string", "oops", notObject},
		{"healing is a list", []any{}, notObject},
		{"fixProgress is a string", map[string]any{"fixProgress": "oops"}, notList},
		{"fixProgress is null", map[string]any{"fixProgress": nil}, notList},
		{"fixProgress is an object", map[string]any{"fixProgress": map[string]any{}}, notList},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/defer-row-damaged"
			dir, path := deferFixture(t, branch)
			seedHealingValue(t, path, tc.healing)

			n := deferFixRowCall(t, dir, branch, time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC), nil)
			wantDeferNote(t, n, tc.warning(path))
			if got := readStateData(t, path)["healing"]; !reflect.DeepEqual(got, tc.healing) {
				t.Errorf("data.healing = %#v, want it unchanged: %#v", got, tc.healing)
			}
			if findings, _ := readStateData(t, path)["deferredFindings"].([]any); len(findings) != 1 {
				t.Errorf("deferredFindings = %v, want 1 entry", findings)
			}
		})
	}
}

// TestShipState_Defer_NoRow pins that a defer call with no healing key, no
// fixProgress key, an empty list, a row of another file or an ambiguous match
// changes no row and returns the same summary and next as a defer call
// without healing data.
func TestShipState_Defer_NoRow(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, path string)
		rows []any // fixProgress after the call; nil when the key is absent
	}{
		{"no healing key", func(*testing.T, string) {}, nil},
		{"healing is null", func(t *testing.T, path string) { seedHealingValue(t, path, nil) }, nil},
		{"no fixProgress key", func(t *testing.T, path string) { seedHealing(t, path, map[string]any{}) }, nil},
		{"empty fixProgress", func(t *testing.T, path string) { seedFixProgress(t, path, []any{}) }, []any{}},
		{"row of another file", func(t *testing.T, path string) {
			seedFixProgress(t, path, []any{fixRowSeed("queued", map[string]any{"file": "b.go"})})
		}, []any{fixRowSeed("queued", map[string]any{"file": "b.go"})}},
		{"two open rows on the line", func(t *testing.T, path string) {
			seedFixProgress(t, path, []any{
				fixRowSeed("queued", map[string]any{"title": "other one"}),
				fixRowSeed("fixing", map[string]any{"title": "other two"}),
			})
		}, []any{
			fixRowSeed("queued", map[string]any{"title": "other one"}),
			fixRowSeed("fixing", map[string]any{"title": "other two"}),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := "feat/defer-row-none"
			dir, path := deferFixture(t, branch)
			tc.seed(t, path)
			beforeHealing, beforePresent := readStateData(t, path)["healing"]

			n := deferFixRowCall(t, dir, branch, time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC), nil)
			afterHealing, afterPresent := readStateData(t, path)["healing"]
			if beforePresent != afterPresent || !reflect.DeepEqual(beforeHealing, afterHealing) {
				t.Errorf("data.healing = %#v (present %v), want %#v (present %v): the call must not create or change it",
					afterHealing, afterPresent, beforeHealing, beforePresent)
			}
			id := storedDeferred(t, dir)[0].ID
			wantSummary := "Deferred finding recorded: unchecked error (id " + id + "). Written to .sdlc-v2/items/" + id + ".md."
			if n.Summary != wantSummary {
				t.Errorf("summary = %q, want %q", n.Summary, wantSummary)
			}
			if want := "Item file written. Continue the step."; n.Next == nil || n.Next.Instruction != want {
				t.Errorf("next = %+v, want instruction %q", n.Next, want)
			}
			if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, tc.rows) {
				t.Errorf("fixProgress = %#v, want %#v", rows, tc.rows)
			}
		})
	}
}

// TestShipStateHealingRecord_FixProgressKeepsDeferredID pins that a
// fix-progress status change that replaces a row keeps the deferredId that
// defer copied onto the row: a fix-progress record never carries one.
func TestShipStateHealingRecord_FixProgressKeepsDeferredID(t *testing.T) {
	const stamp = "2026-10-13T10:07:00Z"
	for _, status := range []string{"fixed", "failed"} {
		t.Run("deferred to "+status, func(t *testing.T) {
			branch := "feat/heal-progress-keeps-id"
			dir, path := deferFixture(t, branch)
			seedFixProgress(t, path, []any{fixRowSeed("deferred", map[string]any{"deferredId": "d-1"})})

			out := fixProgressCall(t, dir, branch, time.Date(2026, 10, 13, 10, 7, 0, 0, time.UTC), map[string]any{"status": status})
			if !out.Written || out.Record["deferredId"] != "d-1" {
				t.Errorf("written=%v record=%v, want a write that echoes deferredId d-1", out.Written, out.Record)
			}
			want := []any{fixRowSeed(status, map[string]any{"updatedAt": stamp, "deferredId": "d-1"})}
			if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
				t.Errorf("fixProgress = %#v, want %#v", rows, want)
			}
		})
	}
}

// TestShipState_Defer_PersistFailureKeepsRow pins that a failed item
// write leaves the fix row as it is, with no row note: the caller's
// deferred_add fallback and its own fix-progress call decide the row. The
// warnings still carries the item write failure.
func TestShipState_Defer_PersistFailureKeepsRow(t *testing.T) {
	branch := "feat/defer-row-persist-fail"
	dir, path := deferFixture(t, branch)
	blockItemDir(t, dir)
	seedFixProgress(t, path, []any{fixRowSeed("queued", nil)})

	n := deferFixRowCall(t, dir, branch, time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC), nil)
	if strings.Contains(n.Summary, "Fix-progress row") || strings.Contains(n.Next.Instruction, "Fix-progress row") {
		t.Errorf("summary = %q, next = %q, want no row note", n.Summary, n.Next.Instruction)
	}
	if len(n.Warnings) != 1 || !strings.HasPrefix(n.Warnings[0], "Item file not written: ") {
		t.Errorf("warnings = %q, want the item write failure", n.Warnings)
	}
	want := []any{fixRowSeed("queued", nil)}
	if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
		t.Errorf("fixProgress = %#v, want it unchanged: %#v", rows, want)
	}
}

// TestShipState_Defer_NoLineRow pins at the defer boundary that a defer call
// with no detail.line matches a fix row with no line on the same file and
// title, and does not match a row with a line.
func TestShipState_Defer_NoLineRow(t *testing.T) {
	const stamp = "2026-10-13T10:05:00Z"
	at := time.Date(2026, 10, 13, 10, 5, 0, 0, time.UTC)
	noLine := map[string]any{"line": nil}

	t.Run("row with no line", func(t *testing.T) {
		branch := "feat/defer-row-no-line"
		dir, path := deferFixture(t, branch)
		seedFixProgress(t, path, []any{fixRowSeed("queued", noLine)})

		n := deferFixRowCall(t, dir, branch, at, noLine)
		wantDeferNote(t, n, "Fix-progress row set to deferred (was queued).")
		want := []any{fixRowSeed("deferred", map[string]any{
			"line": nil, "updatedAt": stamp, "deferredId": storedDeferred(t, dir)[0].ID,
		})}
		if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, want) {
			t.Errorf("fixProgress = %#v, want %#v", rows, want)
		}
	})

	t.Run("row with a line", func(t *testing.T) {
		branch := "feat/defer-row-no-line-other"
		dir, path := deferFixture(t, branch)
		seedFixProgress(t, path, []any{fixRowSeed("queued", nil)})

		n := deferFixRowCall(t, dir, branch, at, noLine)
		if strings.Contains(n.Summary, "Fix-progress row") {
			t.Errorf("summary = %q, want no row note", n.Summary)
		}
		if rows := deferFixRows(t, path); !reflect.DeepEqual(rows, []any{fixRowSeed("queued", nil)}) {
			t.Errorf("fixProgress = %#v, want it unchanged", rows)
		}
	})
}

// ---------------------------------------------------------------------------
// instruction records — instructions-next, instruction-record, sweeps and the
// in-flight rule
// ---------------------------------------------------------------------------

// instrFixture creates a ship state on branch with the given instruction
// records seeded (pending) and returns the dir and state path.
func instrFixture(t *testing.T, branch string, list []config.Instruction) (dir, path string) {
	t.Helper()
	dir, path = deferFixture(t, branch)
	data := readStateData(t, path)
	instrSeed(data, list)
	writeStateData(t, path, data)
	return dir, path
}

func writeStateData(t *testing.T, path string, data map[string]any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// instrList builds n instructions of key from the project local source.
func instrList(key string, texts ...string) []config.Instruction {
	out := make([]config.Instruction, 0, len(texts))
	for i, text := range texts {
		out = append(out, config.Instruction{
			Key: key, Number: i + 1, Source: config.InstructionSourceProjectLocal, Text: text,
			OnQuestionNotAllowed: config.OnQuestionNotAllowedSkip,
		})
	}
	return out
}

// storedRecords returns the stored records as "key#number status outcome".
func storedRecords(t *testing.T, path string) []string {
	t.Helper()
	list, _ := readStateData(t, path)["instructions"].([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		r, _ := item.(map[string]any)
		out = append(out, fmt.Sprintf("%s#%d %s %s", instrString(r, "key"), instrInt(r, "number"), instrString(r, "status"), instrString(r, "outcome")))
	}
	return out
}

func storedRecord(t *testing.T, path string, i int) map[string]any {
	t.Helper()
	list, _ := readStateData(t, path)["instructions"].([]any)
	if i >= len(list) {
		t.Fatalf("stored records = %d, want index %d", len(list), i)
	}
	r, _ := list[i].(map[string]any)
	return r
}

func instrCall(dir, branch, action string, detail map[string]any, at time.Time) (any, error) {
	d := map[string]any{"branch": branch}
	maps.Copy(d, detail)
	return shipState(dir, dir, ShipStateIn{Action: action, Detail: d}, fixedNow(at))
}

var instrT0 = time.Date(2026, 11, 13, 10, 2, 0, 0, time.UTC)

// TestShipStateInstructionNextAndRecord walks one record through next and
// record and compares the stored record with the contract example.
func TestShipStateInstructionNextAndRecord(t *testing.T) {
	const branch = "feat/instr-walk"
	list := append(instrList("commit", "Run the linter."), instrList("pr", "Post in chat.", "Open the PR URL in my browser.")...)
	dir, path := instrFixture(t, branch, list)

	// pr #1 is done, so the next pr record is #2 with none left after it.
	data := readStateData(t, path)
	recs, _ := data["instructions"].([]any)
	recs[1].(map[string]any)["status"] = "done"
	writeStateData(t, path, data)

	out, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0)
	if err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	next, ok := out.(InstructionsNextOut)
	if !ok {
		t.Fatalf("output = %#v, want InstructionsNextOut", out)
	}
	if next.Instruction == nil || next.Instruction.Key != "pr" || next.Instruction.Number != 2 {
		t.Fatalf("instruction = %+v, want pr #2", next.Instruction)
	}
	if got, want := next.Summary, `pr #2 (project local) "Open the PR URL in my browser."`; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if next.Remaining != 0 {
		t.Errorf("remaining = %d, want 0", next.Remaining)
	}
	if got, want := next.Next, "Do instruction pr #2, then call instruction-record."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	stored := storedRecord(t, path, 2)
	if stored["status"] != "running" || stored["startedAt"] != "2026-11-13T10:02:00Z" || stored["endedAt"] != "" {
		t.Errorf("stored after next = %v, want running with startedAt 2026-11-13T10:02:00Z", stored)
	}

	out, err = instrCall(dir, branch, "instruction-record", map[string]any{
		"key": "pr", "instructionNumber": float64(2), "instructionStatus": "done", "instructionOutcome": "opened",
	}, instrT0.Add(9*time.Second))
	if err != nil {
		t.Fatalf("instruction-record: %v", err)
	}
	rec, ok := out.(InstructionRecordResultOut)
	if !ok {
		t.Fatalf("output = %#v, want InstructionRecordResultOut", out)
	}
	if rec.Updated != 1 || rec.Warnings == nil || len(rec.Warnings) != 0 {
		t.Errorf("record out = %+v, want updated 1 and warnings []", rec)
	}
	if got, want := rec.Summary, "Instruction pr #2 recorded as done."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := rec.Next, "Call instructions-next for pr."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	stored = storedRecord(t, path, 2)
	want := map[string]any{"status": "done", "outcome": "opened", "startedAt": "2026-11-13T10:02:00Z", "endedAt": "2026-11-13T10:02:09Z"}
	for k, v := range want {
		if stored[k] != v {
			t.Errorf("stored %s = %v, want %v", k, stored[k], v)
		}
	}
	// The commit record is untouched.
	if got := storedRecords(t, path)[0]; got != "commit#1 pending " {
		t.Errorf("commit record = %q, want it pending", got)
	}

	// No pr record is left: next returns (none) and writes nothing.
	useShipStateWrite(t, func(*state.State) error { t.Fatal("write on a (none) result"); return nil })
	out, err = instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0)
	if err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	next = out.(InstructionsNextOut)
	if next.Instruction != nil || next.Remaining != 0 {
		t.Errorf("next = %+v, want (none) and remaining 0", next)
	}
	if got, want := next.Next, "No open instruction for pr. Continue with the next step."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	raw, _ := json.Marshal(next)
	if !strings.Contains(string(raw), `"instruction":null`) {
		t.Errorf("JSON = %s, want instruction null", raw)
	}
}

// TestShipStateInstructionNextNoRecords covers a valid key with no record and
// the missing instructions key.
func TestShipStateInstructionNextNoRecords(t *testing.T) {
	const branch = "feat/instr-empty"
	dir, _ := deferFixture(t, branch)
	out, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "ship"}, instrT0)
	if err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	next := out.(InstructionsNextOut)
	if next.Instruction != nil || next.Remaining != 0 {
		t.Errorf("next = %+v, want (none) and remaining 0", next)
	}
}

// TestShipStateInstructionNextFailsRunning proves a record left running is
// failed before the next pending record starts.
func TestShipStateInstructionNextFailsRunning(t *testing.T) {
	const branch = "feat/instr-stale"
	dir, path := instrFixture(t, branch, instrList("review", "a", "b", "c"))
	if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "review"}, instrT0); err != nil {
		t.Fatalf("first next: %v", err)
	}
	out, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "review"}, instrT0.Add(time.Minute))
	if err != nil {
		t.Fatalf("second next: %v", err)
	}
	next := out.(InstructionsNextOut)
	if next.Instruction == nil || next.Instruction.Number != 2 || next.Remaining != 1 {
		t.Fatalf("next = %+v, want review #2 with 1 left", next)
	}
	want := []string{
		"review#1 failed result not recorded, not run again",
		"review#2 running ",
		"review#3 pending ",
	}
	if got := storedRecords(t, path); !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

// TestShipStateInstructionRunMode has one case for each run mode row.
func TestShipStateInstructionRunMode(t *testing.T) {
	cases := []struct {
		name     string
		flags    any // nil: flags.auto absent
		set      bool
		wantMode string
		wantWarn []string
	}{
		{"auto true", true, true, "--auto", nil},
		{"auto false", false, true, "interactive", nil},
		{"auto missing", nil, false, "--auto", nil},
		{"auto not boolean", "yes", true, "--auto", []string{"flags.auto of the ship state is string yes, want a boolean. Run mode --auto is used. Start a new run to set flags.auto again."}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := fmt.Sprintf("feat/instr-mode-%d", i)
			dir, path := instrFixture(t, branch, instrList("pr", "x"))
			data := readStateData(t, path)
			flags := map[string]any{"bump": "patch"}
			if tc.set {
				flags["auto"] = tc.flags
			}
			data["flags"] = flags
			writeStateData(t, path, data)

			out, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0)
			if err != nil {
				t.Fatalf("instructions-next: %v", err)
			}
			next := out.(InstructionsNextOut)
			if next.RunMode != tc.wantMode {
				t.Errorf("runMode = %q, want %q", next.RunMode, tc.wantMode)
			}
			if !slices.Equal(next.Warnings, tc.wantWarn) {
				t.Errorf("warnings = %q, want %q", next.Warnings, tc.wantWarn)
			}
		})
	}
}

// TestShipStateInstructionRecordInputs runs each row of the input table.
func TestShipStateInstructionRecordInputs(t *testing.T) {
	cases := []struct {
		name    string
		action  string
		detail  map[string]any
		wantMsg string // "" means success
	}{
		{"both", "instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionAll": true, "instructionStatus": "not run", "instructionOutcome": "x"},
			"use instructionNumber or instructionAll, not both"},
		{"neither", "instruction-record", map[string]any{"key": "pr", "instructionStatus": "done"},
			"instructionNumber or instructionAll is required"},
		{"all false is neither", "instruction-record", map[string]any{"key": "pr", "instructionAll": false, "instructionStatus": "done"},
			"instructionNumber or instructionAll is required"},
		{"all with done", "instruction-record", map[string]any{"key": "pr", "instructionAll": true, "instructionStatus": "done"},
			`instructionAll:true takes only status "not run"`},
		{"key absent", "instruction-record", map[string]any{"instructionNumber": float64(1), "instructionStatus": "done"},
			`key "" is not an instruction key`},
		{"key unknown", "instruction-record", map[string]any{"key": "deploy", "instructionNumber": float64(1), "instructionStatus": "done"},
			`key "deploy" is not an instruction key`},
		{"next key unknown", "instructions-next", map[string]any{"key": "deploy"},
			`key "deploy" is not an instruction key`},
		{"key number", "instruction-record", map[string]any{"key": float64(5), "instructionNumber": float64(1), "instructionStatus": "done"},
			`key "5" is not an instruction key`},
		{"key bool", "instructions-next", map[string]any{"key": true},
			`key "true" is not an instruction key`},
		{"number not whole", "instruction-record", map[string]any{"key": "pr", "instructionNumber": 1.5, "instructionStatus": "done"},
			"instruction-record: detail.instructionNumber must be a whole number, got 1.5"},
		{"number string", "instruction-record", map[string]any{"key": "pr", "instructionNumber": "2", "instructionStatus": "done"},
			"instruction-record: detail.instructionNumber must be a whole number, got 2"},
		{"number bool", "instruction-record", map[string]any{"key": "pr", "instructionNumber": true, "instructionStatus": "done"},
			"instruction-record: detail.instructionNumber must be a whole number, got true"},
		{"number null is absent", "instruction-record", map[string]any{"key": "pr", "instructionNumber": nil, "instructionStatus": "done"},
			"instructionNumber or instructionAll is required"},
		{"all string", "instruction-record", map[string]any{"key": "pr", "instructionAll": "true", "instructionStatus": "not run", "instructionOutcome": "x"},
			"instruction-record: detail.instructionAll must be a boolean, got string"},
		{"status not string", "instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionStatus": float64(1)},
			"instruction-record: detail.instructionStatus must be a string, got float64"},
		{"outcome not string", "instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionStatus": "done", "instructionOutcome": true},
			"instruction-record: detail.instructionOutcome must be a string, got bool"},
		{"number int-typed", "instruction-record", map[string]any{"key": "pr", "instructionNumber": 1, "instructionStatus": "done"}, ""},
		{"failed needs outcome", "instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionStatus": "failed", "instructionOutcome": "  "},
			"outcome is required for failed and not run"},
		{"number one", "instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionStatus": "done"}, ""},
		{"all not run", "instruction-record", map[string]any{"key": "pr", "instructionAll": true, "instructionStatus": "not run", "instructionOutcome": "user stopped"}, ""},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := fmt.Sprintf("feat/instr-input-%d", i)
			dir, _ := instrFixture(t, branch, instrList("pr", "x"))
			if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0); err != nil {
				t.Fatalf("instructions-next: %v", err)
			}
			_, err := instrCall(dir, branch, tc.action, tc.detail, instrT0)
			if tc.wantMsg == "" {
				if err != nil {
					t.Fatalf("err = %v, want success", err)
				}
				return
			}
			var de *mcpserver.DomainError
			if !errors.As(err, &de) || de.Msg != tc.wantMsg {
				t.Fatalf("err = %v, want DomainError %q", err, tc.wantMsg)
			}
			if de.Suggestion == "" {
				t.Error("suggestion is empty")
			}
		})
	}
}

// TestShipStateInstructionInputsOtherAction proves another action refuses
// each of the 4 record keys and writes nothing.
func TestShipStateInstructionInputsOtherAction(t *testing.T) {
	values := map[string]any{
		"instructionNumber":  float64(1),
		"instructionAll":     true,
		"instructionStatus":  "done",
		"instructionOutcome": "ok",
	}
	for _, field := range instrInputFields {
		for _, action := range []string{"complete-step", "instructions-next"} {
			t.Run(field+"/"+action, func(t *testing.T) {
				branch := "feat/instr-other-" + strings.ToLower(field)
				dir, path := instrFixture(t, branch, instrList("execute", "x"))
				before, _ := os.ReadFile(path)
				_, err := shipState(dir, dir, ShipStateIn{
					Action: action, Step: "execute",
					Detail: map[string]any{"branch": branch, "key": "execute", field: values[field]},
				}, fixedNow(instrT0))
				var de *mcpserver.DomainError
				wantMsg := "detail." + field + " is valid only with instruction-record"
				if !errors.As(err, &de) || de.Msg != wantMsg {
					t.Fatalf("err = %v, want DomainError %q", err, wantMsg)
				}
				if want := "Remove detail." + field + ", or use action instruction-record."; de.Suggestion != want {
					t.Errorf("suggestion = %q, want %q", de.Suggestion, want)
				}
				if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
					t.Error("the refused call changed the state file")
				}
			})
		}
	}
}

// TestShipStateInstructionRecordClosed proves a closed record never changes.
func TestShipStateInstructionRecordClosed(t *testing.T) {
	const branch = "feat/instr-closed"
	dir, path := instrFixture(t, branch, instrList("pr", "x"))
	data := readStateData(t, path)
	data["instructions"].([]any)[0].(map[string]any)["status"] = "done"
	writeStateData(t, path, data)
	_, err := instrCall(dir, branch, "instruction-record", map[string]any{
		"key": "pr", "instructionNumber": float64(1), "instructionStatus": "failed", "instructionOutcome": "again",
	}, instrT0)
	var de *mcpserver.DomainError
	if !errors.As(err, &de) || de.Msg != "instruction pr #1 is closed (done)" {
		t.Fatalf("err = %v, want DomainError instruction pr #1 is closed (done)", err)
	}
	if got := storedRecords(t, path); !slices.Equal(got, []string{"pr#1 done "}) {
		t.Errorf("stored = %q, want it unchanged", got)
	}
}

// TestShipStateInstructionRecordAll proves instructionAll closes each open
// record of the key and no record of another key.
func TestShipStateInstructionRecordAll(t *testing.T) {
	const branch = "feat/instr-all"
	dir, path := instrFixture(t, branch, append(instrList("pr", "a", "b", "c"), instrList("ship", "d")...))
	if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0); err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	out, err := instrCall(dir, branch, "instruction-record", map[string]any{
		"key": "pr", "instructionAll": true, "instructionStatus": "not run", "instructionOutcome": "user stopped",
	}, instrT0)
	if err != nil {
		t.Fatalf("instruction-record: %v", err)
	}
	if got := out.(InstructionRecordResultOut).Updated; got != 3 {
		t.Errorf("updated = %d, want 3", got)
	}
	if got, want := out.(InstructionRecordResultOut).Summary, "3 open instructions of pr closed."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	want := []string{
		"pr#1 failed result not recorded, not run again",
		"pr#2 not run user stopped",
		"pr#3 not run user stopped",
		"ship#1 pending ",
	}
	if got := storedRecords(t, path); !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

// TestShipStateInstructionDamagedList proves a damaged instructions key is a
// DataError for both actions.
func TestShipStateInstructionDamagedList(t *testing.T) {
	const branch = "feat/instr-damaged"
	dir, path := deferFixture(t, branch)
	data := readStateData(t, path)
	data["instructions"] = "not a list"
	writeStateData(t, path, data)
	for _, call := range []struct {
		action string
		detail map[string]any
	}{
		{"instructions-next", map[string]any{"key": "pr"}},
		{"instruction-record", map[string]any{"key": "pr", "instructionNumber": float64(1), "instructionStatus": "done"}},
	} {
		_, err := instrCall(dir, branch, call.action, call.detail, instrT0)
		var de *mcpserver.DataError
		if !errors.As(err, &de) || de.Msg != instrDamagedMsg {
			t.Errorf("%s err = %v, want DataError %q", call.action, err, instrDamagedMsg)
		}
	}
}

// TestShipStateInstructionNextWriteFails proves a failed write of call 1
// leaves the stored record pending.
func TestShipStateInstructionNextWriteFails(t *testing.T) {
	const branch = "feat/instr-next-write"
	dir, path := instrFixture(t, branch, instrList("pr", "x"))
	useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })
	_, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0)
	assertInstrWriteError(t, err)
	if got := storedRecords(t, path); !slices.Equal(got, []string{"pr#1 pending "}) {
		t.Errorf("stored = %q, want pr#1 pending", got)
	}
}

// TestShipStateInstructionRecordWriteFails proves a failed write of call 2
// leaves the stored record running, and the next call turns it into failed.
func TestShipStateInstructionRecordWriteFails(t *testing.T) {
	const branch = "feat/instr-record-write"
	dir, path := instrFixture(t, branch, instrList("pr", "x"))
	if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0); err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	prev := shipStateWriteFunc
	shipStateWriteFunc = func(*state.State) error { return errors.New("disk full") }
	_, err := instrCall(dir, branch, "instruction-record", map[string]any{
		"key": "pr", "instructionNumber": float64(1), "instructionStatus": "done",
	}, instrT0)
	shipStateWriteFunc = prev
	assertInstrWriteError(t, err)
	if got := storedRecords(t, path); !slices.Equal(got, []string{"pr#1 running "}) {
		t.Fatalf("stored after failed record = %q, want pr#1 running", got)
	}

	out, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0.Add(time.Minute))
	if err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	if out.(InstructionsNextOut).Instruction != nil {
		t.Errorf("instruction = %+v, want (none)", out.(InstructionsNextOut).Instruction)
	}
	if got, want := storedRecords(t, path), []string{"pr#1 failed result not recorded, not run again"}; !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

func assertInstrWriteError(t *testing.T, err error) {
	t.Helper()
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) || ie.Msg != "cannot write the ship state: disk full" {
		t.Fatalf("err = %v, want InfraError cannot write the ship state: disk full", err)
	}
	if !strings.HasPrefix(ie.Suggestion, "Continue the run. The next instructions-next call closes the record.") {
		t.Errorf("suggestion = %q", ie.Suggestion)
	}
}

// TestShipStateSweepSkip proves skip closes the open records of that step
// only, keeps a closed record of that step as it was, and on a failed state
// write persists neither the step row nor the records.
func TestShipStateSweepSkip(t *testing.T) {
	// setup seeds review #1-#3 and pr #1, closes review #1 as done, and starts
	// review #2.
	setup := func(t *testing.T, branch string) (dir, path string) {
		t.Helper()
		dir, path = instrFixture(t, branch, append(instrList("review", "a", "b", "c"), instrList("pr", "d")...))
		data := readStateData(t, path)
		done := data["instructions"].([]any)[0].(map[string]any)
		done["status"], done["outcome"], done["endedAt"] = "done", "ok", "2026-11-13T10:00:00Z"
		writeStateData(t, path, data)
		if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "review"}, instrT0); err != nil {
			t.Fatalf("instructions-next: %v", err)
		}
		return dir, path
	}
	skip := func(dir, branch string) error {
		_, err := shipState(dir, dir, ShipStateIn{Action: "skip", Step: "review", Detail: map[string]any{"branch": branch}}, fixedNow(instrT0))
		return err
	}

	t.Run("success", func(t *testing.T) {
		const branch = "feat/instr-sweep-skip"
		dir, path := setup(t, branch)
		if err := skip(dir, branch); err != nil {
			t.Fatalf("skip: %v", err)
		}
		want := []string{
			"review#1 done ok",
			"review#2 failed result not recorded, not run again",
			"review#3 not run step skipped",
			"pr#1 pending ",
		}
		if got := storedRecords(t, path); !slices.Equal(got, want) {
			t.Errorf("stored = %q, want %q", got, want)
		}
		if got := storedRecord(t, path, 0)["endedAt"]; got != "2026-11-13T10:00:00Z" {
			t.Errorf("done record endedAt = %v, want it unchanged", got)
		}
	})
	t.Run("state write fails", func(t *testing.T) {
		const branch = "feat/instr-sweep-skip-write"
		dir, path := setup(t, branch)
		before, _ := os.ReadFile(path)
		useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })
		err := skip(dir, branch)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) || !strings.HasPrefix(ie.Msg, "write ship state to ") {
			t.Fatalf("err = %v, want the skip write InfraError", err)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Error("the failed skip changed the state file")
		}
		if step := findStepMap(t, readStateData(t, path), "review"); step["status"] == "skipped" {
			t.Error("step status persisted as skipped after a failed write")
		}
	})
}

// TestShipStateSweepFail proves fail closes each open record of the run in
// the state write, and covers both write failure points of fail: the state
// write (nothing persisted) and the history append (records persisted).
func TestShipStateSweepFail(t *testing.T) {
	list := append(instrList("execute", "a"), instrList("ship", "b", "c")...)
	wantSwept := []string{
		"execute#1 not run step failed or stopped",
		"ship#1 not run step failed or stopped",
		"ship#2 not run step failed or stopped",
	}
	wantOpen := []string{"execute#1 pending ", "ship#1 pending ", "ship#2 pending "}

	t.Run("success", func(t *testing.T) {
		const branch = "feat/instr-sweep-fail-ok"
		dir, path := instrFixture(t, branch, list)
		recordShipHistoryAppends(t, nil)
		if _, err := shipFail(dir, branch, "execute", instrT0); err != nil {
			t.Fatalf("fail: %v", err)
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantSwept) {
			t.Errorf("stored = %q, want %q", got, wantSwept)
		}
	})
	t.Run("state write fails", func(t *testing.T) {
		const branch = "feat/instr-sweep-fail-write"
		dir, path := instrFixture(t, branch, list)
		rows := recordShipHistoryAppends(t, nil)
		useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })
		if _, err := shipFail(dir, branch, "execute", instrT0); err == nil {
			t.Fatal("fail succeeded, want the write error")
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantOpen) {
			t.Errorf("stored = %q, want %q", got, wantOpen)
		}
		if step := findStepMap(t, readStateData(t, path), "execute"); step["status"] == "failed" {
			t.Error("step status persisted as failed after a failed write")
		}
		if len(*rows) != 0 {
			t.Errorf("history rows = %d, want 0", len(*rows))
		}
	})
	t.Run("history append fails", func(t *testing.T) {
		const branch = "feat/instr-sweep-fail-hist"
		dir, path := instrFixture(t, branch, list)
		recordShipHistoryAppends(t, errors.New("history down"))
		out, err := shipFail(dir, branch, "execute", instrT0)
		if err != nil {
			t.Fatalf("fail: %v", err)
		}
		if len(out.(ShipStepNarrationOut).Warnings) == 0 {
			t.Error("warnings empty, want the history warning")
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantSwept) {
			t.Errorf("stored = %q, want %q", got, wantSwept)
		}
	})
}

// TestShipStateSweepCleanupPipeline proves cleanup-pipeline closes each open
// record of the run in the stamp write, and covers its write failure points:
// the stamp write (nothing persisted) and the gc sweep after it (records
// persisted with the stamp). force does not stamp and closes nothing.
func TestShipStateSweepCleanupPipeline(t *testing.T) {
	setup := func(t *testing.T, branch string) (dir, path string) {
		t.Helper()
		dir, path = instrFixture(t, branch, append(instrList("pr", "a"), instrList("ship", "b")...))
		if _, err := instrCall(dir, branch, "instructions-next", map[string]any{"key": "pr"}, instrT0); err != nil {
			t.Fatalf("instructions-next: %v", err)
		}
		for _, step := range []string{"execute", "commit", "review", "received-review", "commit-fixes", "version", "pr"} {
			setStepStatus(t, path, step, "skipped", map[string]any{"completedAt": "2026-01-01T00:00:00Z"})
		}
		return dir, path
	}
	wantSwept := []string{
		"pr#1 failed result not recorded, not run again",
		"ship#1 not run step did not run",
	}
	wantOpen := []string{"pr#1 running ", "ship#1 pending "}
	cleanup := func(dir, branch string, detail map[string]any) error {
		d := map[string]any{"branch": branch}
		maps.Copy(d, detail)
		_, err := shipState(dir, dir, ShipStateIn{Action: "cleanup-pipeline", Detail: d}, fixedNow(instrT0))
		return err
	}

	t.Run("success", func(t *testing.T) {
		const branch = "feat/instr-sweep-clean-ok"
		dir, path := setup(t, branch)
		if err := cleanup(dir, branch, nil); err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantSwept) {
			t.Errorf("stored = %q, want %q", got, wantSwept)
		}
	})
	t.Run("stamp write fails", func(t *testing.T) {
		const branch = "feat/instr-sweep-clean-write"
		dir, path := setup(t, branch)
		// The stamp write seam fails, so the state file stays as it was. A
		// seam, not a read-only folder: a root process ignores file modes.
		orig := shipCleanupStampWriteFunc
		shipCleanupStampWriteFunc = func(*state.State) error { return errors.New("disk full") }
		t.Cleanup(func() { shipCleanupStampWriteFunc = orig })
		err := cleanup(dir, branch, nil)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) || !strings.HasPrefix(ie.Msg, "write ship state to ") {
			t.Fatalf("err = %v, want the stamp write InfraError", err)
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantOpen) {
			t.Errorf("stored = %q, want %q", got, wantOpen)
		}
		if readStateData(t, path)["pipelineStatus"] == "completed" {
			t.Error("pipelineStatus persisted after a failed stamp write")
		}
	})
	t.Run("gc fails after the stamp", func(t *testing.T) {
		const branch = "feat/instr-sweep-clean-gc"
		dir, path := setup(t, branch)
		orig := shipGCFunc
		shipGCFunc = func(string, state.GCOptions) (*state.GCReport, error) { return nil, errors.New("gc down") }
		t.Cleanup(func() { shipGCFunc = orig })
		if err := cleanup(dir, branch, nil); err == nil {
			t.Fatal("cleanup-pipeline succeeded, want the gc error")
		}
		data := readStateData(t, path)
		if data["pipelineStatus"] != "completed" {
			t.Errorf("pipelineStatus = %v, want completed", data["pipelineStatus"])
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantSwept) {
			t.Errorf("stored = %q, want %q", got, wantSwept)
		}
	})
	t.Run("plan run copy write fails after the stamp", func(t *testing.T) {
		f := newPlanRunCleanupFixture(t, "feat/instr-sweep-clean-copy", true, linkedPlanFile)
		f.writeExplorer(t, "auth-flow", "done", 2)
		f.writeShipReport(t, "md")
		st, err := state.Find(f.dir, "ship", f.branch)
		if err != nil || st == nil {
			t.Fatalf("find ship state: %v", err)
		}
		data := readStateData(t, st.Path)
		instrSeed(data, instrList("ship", "b"))
		writeStateData(t, st.Path, data)
		useShipStateWrite(t, func(*state.State) error { return errors.New("disk full") })
		if _, err := f.cleanupPipeline(t, nil); err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if got, want := storedRecords(t, st.Path), []string{"ship#1 not run step did not run"}; !slices.Equal(got, want) {
			t.Errorf("stored = %q, want %q", got, want)
		}
	})
	t.Run("force", func(t *testing.T) {
		const branch = "feat/instr-sweep-clean-force"
		dir, path := setup(t, branch)
		if err := cleanup(dir, branch, map[string]any{"force": true}); err != nil {
			t.Fatalf("cleanup-pipeline: %v", err)
		}
		if got := storedRecords(t, path); !slices.Equal(got, wantOpen) {
			t.Errorf("stored = %q, want %q", got, wantOpen)
		}
	})
}

// TestShipRunInFlight has one case for each row of the in-flight table, plus
// the existing blocked-step rule.
func TestShipRunInFlight(t *testing.T) {
	steps := func(statuses ...string) []any {
		names := []string{"execute", "commit", "pr"}
		out := make([]any, 0, len(statuses))
		for i, s := range statuses {
			step := map[string]any{"name": names[i], "status": s}
			if s != "pending" {
				step["startedAt"] = "2026-01-01T00:00:00Z"
			}
			out = append(out, step)
		}
		return out
	}
	records := func(status string) []any {
		return []any{map[string]any{"key": "ship", "number": 1, "status": status}}
	}
	cases := []struct {
		name string
		data map[string]any
		want bool
	}{
		{"fresh run", map[string]any{"steps": steps("pending", "pending", "pending"), "instructions": records("pending")}, false},
		{"open end list", map[string]any{"steps": steps("completed", "completed", "completed"), "instructions": records("pending")}, true},
		{"running end record", map[string]any{"steps": steps("completed", "completed", "completed"), "instructions": records("running")}, true},
		{"completed run", map[string]any{"pipelineStatus": "completed", "steps": steps("completed", "completed", "completed"), "instructions": records("pending")}, false},
		{"all closed", map[string]any{"steps": steps("completed", "completed", "completed"), "instructions": records("done")}, false},
		{"damaged list", map[string]any{"steps": steps("completed", "completed", "completed"), "instructions": "x"}, true},
		{"blocked step", map[string]any{"steps": steps("completed", "in_progress", "pending")}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shipRunInFlight(tc.data); got != tc.want {
				t.Errorf("shipRunInFlight = %v, want %v", got, tc.want)
			}
		})
	}
}

// shipStateReadFixture seeds a ship state on branch with extra data keys and
// returns the root of the repo.
func shipStateReadFixture(t *testing.T, branch string, extra map[string]any) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	path := shipStateInitFixture(t, dir, branch)
	data := readStateData(t, path)
	for k, v := range extra {
		data[k] = v
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func shipStateReadReportData(t *testing.T, dir, branch string) ShipReportData {
	t.Helper()
	result, err := shipState(dir, dir, ShipStateIn{Action: "read", Detail: map[string]any{"branch": branch}}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	rd, ok := result.(map[string]any)["reportData"].(ShipReportData)
	if !ok {
		t.Fatalf("reportData type = %T, want ShipReportData", result.(map[string]any)["reportData"])
	}
	return rd
}

func TestShipStateReadInstructionSummary(t *testing.T) {
	t.Run("counts and lines", func(t *testing.T) {
		dir := shipStateReadFixture(t, "feat/instr-read", map[string]any{"instructions": shipReportInstructionRecords()})
		rd := shipStateReadReportData(t, dir, "feat/instr-read")
		want := instrSummaryOut{Total: 6, Done: 4, Failed: 1, NotRun: 1, Lines: []string{
			"pr #1 (team) failed: Jira transition 'In Review' not found for ticket INT-123.",
			`ship #1 (team) not run: question not allowed (critical, --auto): "Two channels match #releases: #releases, #releases-eu. Which one?"`,
			`ship #2 (project local) done, decided: "Which notes file?" -> ~/notes/shipped.md`,
		}}
		if !reflect.DeepEqual(rd.InstructionSummary, want) {
			t.Errorf("InstructionSummary = %#v, want %#v", rd.InstructionSummary, want)
		}
		if len(rd.Warnings) != 0 {
			t.Errorf("Warnings = %v, want none", rd.Warnings)
		}
	})

	t.Run("no line to show: lines is [] in JSON and (none) in text", func(t *testing.T) {
		const branch = "feat/instr-none"
		dir := shipStateReadFixture(t, branch, map[string]any{"instructions": shipReportInstructionRecords()[1:2]})
		rd := shipStateReadReportData(t, dir, branch)
		if rd.InstructionSummary.Total != 1 || rd.InstructionSummary.Done != 1 {
			t.Fatalf("InstructionSummary = %+v", rd.InstructionSummary)
		}
		raw, err := json.Marshal(rd.InstructionSummary)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != `{"total":1,"done":1,"failed":0,"notRun":0,"lines":[]}` {
			t.Errorf("JSON = %s", raw)
		}

		t.Chdir(dir)
		res, text := callRegisteredTool(t, RegisterShipStateTools, "ship_state", map[string]any{
			"action": "read", "detail": map[string]any{"branch": branch},
		})
		if res.IsError {
			t.Fatalf("read failed:\n%s", text)
		}
		if !strings.Contains(text, "lines: (none)") {
			t.Errorf("text output has no %q:\n%s", "lines: (none)", text)
		}
	})

	t.Run("damaged key gives one warning and the read succeeds", func(t *testing.T) {
		dir := shipStateReadFixture(t, "feat/instr-damaged", map[string]any{"instructions": "damaged"})
		rd := shipStateReadReportData(t, dir, "feat/instr-damaged")
		if rd.InstructionSummary.Total != 0 || len(rd.InstructionSummary.Lines) != 0 || rd.InstructionSummary.Lines == nil {
			t.Errorf("InstructionSummary = %#v, want zero with empty lines", rd.InstructionSummary)
		}
		if len(rd.Warnings) != 1 || rd.Warnings[0] != instrDamagedMsg {
			t.Errorf("Warnings = %v, want [%q]", rd.Warnings, instrDamagedMsg)
		}
	})
}

// ---------------------------------------------------------------------------
// Action: wait
// ---------------------------------------------------------------------------

// shipWaitFixture creates a ship state on branch with step review set to
// in_progress and returns the state file path.
func shipWaitFixture(t *testing.T, dir, branch string) string {
	t.Helper()
	path := shipStateInitFixture(t, dir, branch)
	setStepStatus(t, path, "review", "in_progress", nil)
	return path
}

// TestShipStateWait_SetsWaitingUntil covers the boundary values 1 and 3600:
// wait sets waitingUntil to now plus detail.seconds (RFC 3339, UTC) and
// returns {step, waitingUntil, narration, next}. Other detail keys are
// ignored and not stored. The written state passes the ship-state schema.
func TestShipStateWait_SetsWaitingUntil(t *testing.T) {
	validate := shipStateSchemaValidator(t)
	at := time.Date(2026, 11, 16, 18, 0, 0, 0, time.FixedZone("CET", 3600))
	for _, tc := range []struct {
		seconds any
		want    string
	}{
		{float64(1), "2026-11-16T17:00:01Z"},
		{float64(3600), "2026-11-16T18:00:00Z"},
		{60, "2026-11-16T17:01:00Z"}, // a direct int, not JSON-decoded
	} {
		t.Run(fmt.Sprint(tc.seconds), func(t *testing.T) {
			dir := t.TempDir()
			const branch = "feat/wait"
			path := shipWaitFixture(t, dir, branch)

			out, err := shipState(dir, dir, ShipStateIn{
				Action: "wait",
				Step:   "review",
				Detail: map[string]any{"branch": branch, "seconds": tc.seconds, "note": "x"},
			}, fixedNow(at))
			if err != nil {
				t.Fatalf("wait: %v", err)
			}
			got, ok := out.(ShipStateWaitOut)
			if !ok {
				t.Fatalf("output = %T, want ShipStateWaitOut", out)
			}
			wantNext := `End the turn. The Stop hook does not count turn ends for step "review" before ` + tc.want + `. When the wait ends, continue the step.`
			if got.Step != "review" || got.WaitingUntil != tc.want || got.Next != wantNext || got.Narration == "" {
				t.Errorf("output = %+v, want step=review waitingUntil=%s next=%q", got, tc.want, wantNext)
			}

			data := readStateData(t, path)
			step := findStepMap(t, data, "review")
			if step["waitingUntil"] != tc.want {
				t.Errorf("state waitingUntil = %v, want %s", step["waitingUntil"], tc.want)
			}
			if step["status"] != "in_progress" {
				t.Errorf("state status = %v, want in_progress unchanged", step["status"])
			}
			if _, has := step["note"]; has {
				t.Error("wait stored detail.note on the step")
			}
			if _, has := data["note"]; has {
				t.Error("wait stored detail.note in the state")
			}
			if err := validate(data); err != nil {
				t.Errorf("state written by wait: schema rejected it: %v", err)
			}
		})
	}
}

// TestShipStateWait_RemovedByBeginStepAndCompleteStep pins that begin-step
// and complete-step (both outcomes) remove waitingUntil, through the actions
// and not only the cores.
func TestShipStateWait_RemovedByBeginStepAndCompleteStep(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action string
		detail map[string]any
	}{
		{"begin-step", "begin-step", nil},
		{"complete-step success", "complete-step", nil},
		{"complete-step failure", "complete-step", map[string]any{"outcome": "failure", "result": "boom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const branch = "feat/wait-clear"
			path := shipStateInitFixture(t, dir, branch)
			setStepStatus(t, path, "execute", "in_progress", map[string]any{"waitingUntil": "2099-01-01T00:00:00Z"})

			detail := map[string]any{"branch": branch}
			maps.Copy(detail, tc.detail)
			if _, err := shipState(dir, dir, ShipStateIn{
				Action: tc.action,
				Step:   "execute",
				Detail: detail,
			}, fixedNow(time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC))); err != nil {
				t.Fatalf("%s: %v", tc.action, err)
			}
			step := findStepMap(t, readStateData(t, path), "execute")
			if v, has := step["waitingUntil"]; has {
				t.Errorf("%s kept waitingUntil = %v, want it removed", tc.action, v)
			}
		})
	}
}

// shipResultClass names the result class of a ship_state call: "ok" for
// success, else the type of the mcpserver error.
func shipResultClass(err error) string {
	var (
		domainErr *mcpserver.DomainError
		dataErr   *mcpserver.DataError
		infraErr  *mcpserver.InfraError
	)
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &domainErr):
		return "domain"
	case errors.As(err, &dataErr):
		return "data"
	case errors.As(err, &infraErr):
		return "infra"
	}
	return fmt.Sprintf("other %T", err)
}

// TestShipStateWait_DecideParity runs each state of the plan's parity table
// through decide and wait. Both get the state with shipResolveAndFind, so
// both give the same result class. Each action gets its own fresh fixture,
// because decide and wait both write.
//
// Two rows of the plan table do not exist in the code: fsx.ReadJSON has no
// size cap (a large file reads like any other, so the row pins "ok" for
// both), and shipResolveAndFind returns no warnings (no state can be built
// for that row, so it is left out). The "steps not an array" row is the one
// row where the classes differ: decide never reads steps, so it succeeds,
// and wait cannot find the step, so it gives its own "not found" error.
func TestShipStateWait_DecideParity(t *testing.T) {
	const branch = "feat/parity"
	type setup func(t *testing.T, dir string) (workDir string)
	plain := func(edit func(t *testing.T, path string)) setup {
		return func(t *testing.T, dir string) string {
			path := shipWaitFixture(t, dir, branch)
			if edit != nil {
				edit(t, path)
			}
			return dir
		}
	}
	rows := []struct {
		name       string
		setup      setup
		wantDecide string
		wantWait   string
	}{
		{"no state file for the branch", func(t *testing.T, dir string) string { return dir }, "data", "data"},
		{"steps not an array", plain(func(t *testing.T, path string) {
			data := readStateData(t, path)
			data["steps"] = "x"
			writeStateData(t, path, data)
		}), "ok", "domain"},
		{"state of another branch, detail.branch given", func(t *testing.T, dir string) string {
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/current")
			shipWaitFixture(t, dir, branch)
			return dir
		}, "ok", "ok"},
		{"valid state, step in_progress", plain(nil), "ok", "ok"},
		{"state path is a folder", plain(func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}), "infra", "infra"},
		{"large state file (no size cap)", plain(func(t *testing.T, path string) {
			data := readStateData(t, path)
			data["padding"] = strings.Repeat("x", 4<<20)
			writeStateData(t, path, data)
		}), "ok", "ok"},
		{"state path is a link", plain(func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "target.json")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}), "ok", "ok"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			run := func(in ShipStateIn) string {
				dir := t.TempDir()
				workDir := row.setup(t, dir)
				_, err := shipState(dir, workDir, in, fixedNow(time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC)))
				return shipResultClass(err)
			}
			gotDecide := run(ShipStateIn{Action: "decide", Step: "review", Detail: map[string]any{"branch": branch, "text": "go"}})
			gotWait := run(ShipStateIn{Action: "wait", Step: "review", Detail: map[string]any{"branch": branch, "seconds": float64(60)}})
			if gotDecide != row.wantDecide || gotWait != row.wantWait {
				t.Errorf("decide = %s, wait = %s; want decide = %s, wait = %s", gotDecide, gotWait, row.wantDecide, row.wantWait)
			}
		})
	}
}

// TestShipState_Read_RunID checks that the read action returns runId, the
// base name of the state file without .json, and that the key does not hide
// a state key.
func TestShipState_Read_RunID(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/read-runid")
	path := shipStateInitFixture(t, dir, "feat/read-runid")

	out, err := shipState(dir, dir, ShipStateIn{
		Action: "read",
		Detail: map[string]any{"branch": "feat/read-runid"},
	}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	data := out.(map[string]any)
	runID, _ := data["runId"].(string)
	if !strings.HasPrefix(runID, "ship-") {
		t.Fatalf("runId = %q, want a ship- run id", runID)
	}
	if want := strings.TrimSuffix(filepath.Base(path), ".json"); runID != want {
		t.Errorf("runId = %q, want %q (the state file name without .json)", runID, want)
	}
	if data["branch"] != "feat/read-runid" {
		t.Errorf("branch = %v, want feat/read-runid (state keys must survive the copy)", data["branch"])
	}
}

// TestRegisteredShipState_ReadRunID calls the registered ship_state tool and
// asserts the runId line of the rendered read output.
func TestRegisteredShipState_ReadRunID(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/reg-read-runid")
	path := shipStateInitFixture(t, dir, "feat/reg-read-runid")
	t.Chdir(dir)

	res, text := callRegisteredTool(t, RegisterShipStateTools, "ship_state",
		map[string]any{"action": "read", "detail": map[string]any{"branch": "feat/reg-read-runid"}})
	if res.IsError {
		t.Fatalf("read returned a tool error:\n%s", text)
	}
	want := "- runId: " + strings.TrimSuffix(filepath.Base(path), ".json")
	if !slices.Contains(strings.Split(text, "\n"), want) {
		t.Errorf("output has no line %q:\n%s", want, text)
	}
}

// deferHeldCall runs one defer call for the finding of the held-item tests.
func deferHeldCall(t *testing.T, dir, branch string) (any, error) {
	t.Helper()
	return shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{
			"branch": branch, "severity": "medium", "file": "internal/foo.go",
			"line": float64(42), "title": "unchecked error",
		},
	}, fixedNow(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
}

// TestShipStateDefer_PrNotCompletedWritesItem pins the first row of the state
// table of deferHoldsItem: the pr step is not completed, so defer writes the
// item file and the run entry, also when the worktree has no code change.
func TestShipStateDefer_PrNotCompletedWritesItem(t *testing.T) {
	branch := "feat/defer-held-pr-open"
	dir, path := deferFixture(t, branch)
	setStepStatus(t, path, "pr", "in_progress", nil)

	if _, err := deferHeldCall(t, dir, branch); err != nil {
		t.Fatalf("defer: %v", err)
	}
	files := itemFileNames(t, dir)
	if len(files) != 1 {
		t.Fatalf("item files = %v, want 1", files)
	}
	entry := deferredStateEntry(t, path, 0)
	if entry["deferredId"] != strings.TrimSuffix(files[0], ".md") {
		t.Errorf("deferredId = %v, want the item id", entry["deferredId"])
	}
	if _, ok := entry["itemHeld"]; ok {
		t.Errorf("entry = %v, want no itemHeld", entry)
	}
	if err := shipStateSchemaValidator(t)(readStateData(t, path)); err != nil {
		t.Errorf("schema rejected a run entry without itemHeld: %v", err)
	}
}

// TestShipStateDefer_NoLiveRunWritesItemOnly pins the second row: with no ship
// state, defer writes the item file only, and it runs no git check.
func TestShipStateDefer_NoLiveRunWritesItemOnly(t *testing.T) {
	dir := t.TempDir() // not a git repository: a git check would fail
	if _, err := deferHeldCall(t, dir, "feat/defer-held-none"); err != nil {
		t.Fatalf("defer: %v", err)
	}
	if files := itemFileNames(t, dir); len(files) != 1 {
		t.Fatalf("item files = %v, want 1", files)
	}
}

// TestShipStateDefer_PrCompletedWithCodeChangeWritesItem pins the third row:
// the pr step is completed and the worktree has a code change, so the item
// file and the run entry are written. Each kind of change counts.
func TestShipStateDefer_PrCompletedWithCodeChangeWritesItem(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, dir string){
		"untracked": func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "new.go"), "package x\n")
		},
		"modified": func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "initial.txt"), "changed")
		},
		"staged": func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "new.go"), "package x\n")
			runGit(t, dir, "add", "new.go")
		},
		"deleted": func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "initial.txt")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			branch := "feat/defer-held-change-" + name
			dir, path := deferFixture(t, branch)
			setStepStatus(t, path, "pr", "completed", nil)
			change(t, dir)

			if _, err := deferHeldCall(t, dir, branch); err != nil {
				t.Fatalf("defer: %v", err)
			}
			files := itemFileNames(t, dir)
			if len(files) != 1 {
				t.Fatalf("item files = %v, want 1", files)
			}
			entry := deferredStateEntry(t, path, 0)
			if entry["deferredId"] != strings.TrimSuffix(files[0], ".md") {
				t.Errorf("deferredId = %v, want the item id", entry["deferredId"])
			}
			if _, ok := entry["itemHeld"]; ok {
				t.Errorf("entry = %v, want no itemHeld", entry)
			}
		})
	}
}

// TestShipStateDefer_PrCompletedNoCodeChangeHoldsItem pins the fourth row: no
// item file, a run entry with itemHeld:true and no deferredId, a narration
// that names the run report, and a state that the schema accepts. A change
// under .sdlc-v2/ is no code change.
func TestShipStateDefer_PrCompletedNoCodeChangeHoldsItem(t *testing.T) {
	branch := "feat/defer-held"
	dir, path := deferFixture(t, branch)
	setStepStatus(t, path, "pr", "completed", nil)
	writeFile(t, filepath.Join(dir, paths.DataDir, "scratch.txt"), "x")

	out, err := deferHeldCall(t, dir, branch)
	if err != nil {
		t.Fatalf("defer: %v", err)
	}
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files = %v, want none", files)
	}
	entry := deferredStateEntry(t, path, 0)
	if entry["itemHeld"] != true {
		t.Errorf("itemHeld = %v, want true", entry["itemHeld"])
	}
	if _, ok := entry["deferredId"]; ok {
		t.Errorf("entry = %v, want no deferredId", entry)
	}
	n, ok := out.(ShipStepNarrationOut)
	if !ok {
		t.Fatalf("output = %#v, want ShipStepNarrationOut", out)
	}
	if !n.ItemHeld {
		t.Errorf("output = %+v, want itemHeld", n)
	}
	if !strings.Contains(n.Summary, "No item file") || n.Next == nil || !strings.Contains(n.Next.Instruction, "run report") {
		t.Errorf("summary = %q, next = %+v, want the held text that names the run report", n.Summary, n.Next)
	}
	if len(n.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", n.Warnings)
	}
	if err := shipStateSchemaValidator(t)(readStateData(t, path)); err != nil {
		t.Errorf("schema rejected a run entry with itemHeld: %v", err)
	}
}

// TestShipStateDefer_HeldFindingShowsInRunReport pins that a finding with no
// item file shows in the run report with its title, severity and file, and
// that the entry has no deferredId.
func TestShipStateDefer_HeldFindingShowsInRunReport(t *testing.T) {
	branch := "feat/defer-held-report"
	dir, path := deferFixture(t, branch)
	setStepStatus(t, path, "pr", "completed", nil)
	if _, err := deferHeldCall(t, dir, branch); err != nil {
		t.Fatalf("defer: %v", err)
	}

	res, err := shipState(dir, dir, ShipStateIn{Action: "report", Detail: map[string]any{"branch": branch}}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	rep, ok := res.(ShipRunReportOut)
	if !ok {
		t.Fatalf("report output = %T, want ShipRunReportOut", res)
	}
	if len(rep.Deferred) != 1 {
		t.Errorf("deferredFindings in the report = %d, want 1", len(rep.Deferred))
	}
	for _, want := range []string{"unchecked error", "medium", "internal/foo.go"} {
		if !strings.Contains(rep.Display, want) {
			t.Errorf("report display lacks %q:\n%s", want, rep.Display)
		}
	}
}

// TestShipStateDefer_GitFailureIsInfraErrorBeforeAnyWrite pins the fifth row:
// when git cannot answer, defer gives an InfraError and writes no item file
// and no run entry. The test uses a directory that is not a git repository.
func TestShipStateDefer_GitFailureIsInfraErrorBeforeAnyWrite(t *testing.T) {
	branch := "feat/defer-held-git"
	dir, path := deferFixture(t, branch)
	setStepStatus(t, path, "pr", "completed", nil)
	before := shipErrReadFile(t, path)

	notRepo := t.TempDir()
	_, err := shipState(dir, notRepo, ShipStateIn{
		Action: "defer",
		Detail: map[string]any{"branch": branch, "severity": "medium", "file": "a.go", "title": "t"},
	}, fixedNow(time.Now()))
	text, _ := requireShipErr(t, err, shipErrInfra)
	if !strings.Contains(text, "Run git status in the worktree, correct the named cause, then call defer again.") {
		t.Errorf("error text = %q, want the suggestion of the table", text)
	}
	if files := itemFileNames(t, notRepo); len(files) != 0 {
		t.Errorf("item files = %v, want none", files)
	}
	if !bytes.Equal(before, shipErrReadFile(t, path)) {
		t.Error("state file changed although the check failed")
	}
}

// TestShipStateDefer_HeldStateWriteFails pins the error of a held finding whose
// ship state write fails: it says that no item file was written and why, and
// nothing is on the disk.
func TestShipStateDefer_HeldStateWriteFails(t *testing.T) {
	shipErrSkipAsRoot(t)
	branch := "feat/defer-held-write"
	dir, path := deferFixture(t, branch)
	setStepStatus(t, path, "pr", "completed", nil)
	before := shipErrReadFile(t, path)
	shipErrChmod(t, filepath.Dir(path), 0o555)

	_, err := deferHeldCall(t, dir, branch)
	requireShipErr(t, err, shipErrInfra)
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("error = %T, want *mcpserver.InfraError", err)
	}
	if want := "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state defer. " +
		"No item file was written, because the pull request is open and no code change follows. A retry gives the same result."; infra.Suggestion != want {
		t.Errorf("suggestion = %q, want %q", infra.Suggestion, want)
	}
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files = %v, want none", files)
	}
	if !bytes.Equal(before, shipErrReadFile(t, path)) {
		t.Error("state file changed although the write failed")
	}
}

// TestShipStateDefer_HeldSetsFixRow pins a held finding that has an open
// fixProgress row: the row gets the status deferred and no deferredId, and the
// summary and next name the change.
func TestShipStateDefer_HeldSetsFixRow(t *testing.T) {
	for _, prior := range []string{"queued", "fixing"} {
		t.Run(prior, func(t *testing.T) {
			branch := "feat/defer-held-row-" + prior
			dir, path := deferFixture(t, branch)
			setStepStatus(t, path, "pr", "completed", nil)
			if _, err := shipState(dir, dir, ShipStateIn{Action: "healing_record", Detail: map[string]any{
				"branch": branch, "kind": "fix-progress", "origin": "local-review", "severity": "medium",
				"file": "internal/foo.go", "line": float64(42), "title": "unchecked error", "status": prior,
			}}, fixedNow(time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC))); err != nil {
				t.Fatalf("healing_record: %v", err)
			}

			out, err := deferHeldCall(t, dir, branch)
			if err != nil {
				t.Fatalf("defer: %v", err)
			}
			n := out.(ShipStepNarrationOut)
			note := " Fix-progress row set to deferred (was " + prior + ")."
			if want := "Deferred finding recorded in the run state only: unchecked error. No item file: the pull request is open and no fix commit follows." + note; n.Summary != want {
				t.Errorf("summary = %q, want %q", n.Summary, want)
			}
			if want := "No item file written. The run report names this finding. Continue the step." + note; n.Next == nil || n.Next.Instruction != want {
				t.Errorf("next = %+v, want %q", n.Next, want)
			}
			healing, _ := readStateData(t, path)["healing"].(map[string]any)
			rows, _ := healing["fixProgress"].([]any)
			if len(rows) != 1 {
				t.Fatalf("fixProgress = %v, want one row", rows)
			}
			row, _ := rows[0].(map[string]any)
			if _, has := row["deferredId"]; row["status"] != "deferred" || has {
				t.Errorf("row = %v, want the status deferred and no deferredId", row)
			}
			if err := shipStateSchemaValidator(t)(readStateData(t, path)); err != nil {
				t.Errorf("schema rejected the state: %v", err)
			}
		})
	}
}

// TestShipStateDefer_DamagedStateIsDataError pins two damaged values of the ship
// state: defer names the file and the repair, and writes nothing.
func TestShipStateDefer_DamagedStateIsDataError(t *testing.T) {
	for name, tt := range map[string]struct {
		damage func(data map[string]any)
		want   string
	}{
		"pr status a number": {func(data map[string]any) {
			for _, s := range data["steps"].([]any) {
				if step := s.(map[string]any); step["name"] == "pr" {
					step["status"] = float64(7)
				}
			}
		}, "Correct the status of the pr step in the state file named above"},
		"deferredFindings an object": {func(data map[string]any) {
			data["deferredFindings"] = map[string]any{"a": "b"}
		}, "Set data.deferredFindings to [] in the state file named above"},
	} {
		t.Run(name, func(t *testing.T) {
			branch := "feat/defer-damaged"
			dir, path := deferFixture(t, branch)
			data := readStateData(t, path)
			tt.damage(data)
			writeStateData(t, path, data)
			before := shipErrReadFile(t, path)

			_, err := deferHeldCall(t, dir, branch)
			text, _ := requireShipErr(t, err, shipErrData)
			for _, want := range []string{tt.want, "then call defer again. Nothing was written.", path} {
				if !strings.Contains(text, want) {
					t.Errorf("error text = %q, want it to contain %q", text, want)
				}
			}
			if files := itemFileNames(t, dir); len(files) != 0 {
				t.Errorf("item files = %v, want none", files)
			}
			if !bytes.Equal(before, shipErrReadFile(t, path)) {
				t.Error("state file changed by a refused call")
			}
		})
	}
}
