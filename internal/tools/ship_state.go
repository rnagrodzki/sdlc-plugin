package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/hardensurfaces"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/pipeline"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// Input / Output types
// ---------------------------------------------------------------------------

// ShipStateIn is the merged input for the ship_state tool's 16 actions (14
// mirroring scripts/state/ship.js's subcommands: init, start, complete,
// begin-step, complete-step, skip, fail, decide, defer, read, cleanup,
// cleanup-pipeline, gc, migrate; plus the Go-native next and todos actions).
// Action-specific parameters travel in Detail rather than as named fields,
// per the task-35 contract — every JS opts field (branch, flags, stateFile,
// result, outcome, reason, error, text, severity, file, line, title,
// ttlDays, dryRun, force, from, to) is read out of Detail by the relevant
// action handler via key-presence checks. That is also how the *int-
// equivalent nil-vs-zero distinction for ttlDays, and the undefined-vs-
// empty-string distinction for reason/error/result, are preserved without
// literal typed struct fields (see detailIntPtr below).
type ShipStateIn struct {
	Action    string         `json:"action" jsonschema:"enum=init,enum=begin-step,enum=complete-step,enum=commit-check,enum=openspec-check,enum=openspec-tasks,enum=start,enum=complete,enum=skip,enum=fail,enum=decide,enum=defer,enum=wait,enum=read,enum=next,enum=todos,enum=cleanup,enum=cleanup-pipeline,enum=gc,enum=migrate,enum=history_record,enum=deferred_add,enum=deferred_list,enum=deferred_propose_followups,enum=deferred_resolve,enum=log-cli,enum=healing_record,enum=harden_clusters,enum=report,enum=instructions-next,enum=instruction-record" jsonschema_description:"Operation to perform: init, begin-step, complete-step, commit-check, openspec-check, openspec-tasks, start (legacy), complete (legacy), skip, fail, decide, defer, wait, healing_record, harden_clusters, report, instructions-next, instruction-record, read, next, todos, cleanup, cleanup-pipeline, gc, migrate, history_record, deferred_add, deferred_list, deferred_propose_followups, deferred_resolve, or log-cli. Each action uses a subset of the other fields (unlisted fields are ignored)."`
	Step      string         `json:"step,omitempty" jsonschema_description:"Pipeline step name. Required by begin-step, complete-step, start, complete, skip, fail, decide, wait; ignored by other actions."`
	Detail    map[string]any `json:"detail,omitempty" jsonschema_description:"Action-specific extra fields (e.g. branch, flags, outcome, result, reason, description, error, text (decide: plain text, 1 to 2000 characters after trimming), seconds (wait only: a whole number from 1 to 3600), ids (deferred_list only: a JSON array of 1 to 50 non-empty strings, each an item id or a key. Every other action refuses detail.seconds and detail.ids with a DomainError that names the action sent and the action that takes the key), severity, file, title, line, force, ttlDays, dryRun, from, to, detail; log-cli reads branch, command, exitCode, outputHead, step; healing_record reads kind, total, dimensions, origin, severity, file, line, title, deferredId (kind fixed: the id of the deferred item to close; the deferredFindings entries with it get fixedInRun:true), status, phase, trigger, classification, applied (at most 100 entries {surface, action, targetFile, rationale?, patch?}; rationale at most 600 runes; a patch over 1536 bytes is cut and gets patchCut:true, which the caller never sends), skipped, held (optional, at most 100 entries {surface, action, targetFile, reason, deferredId?}; [] is valid; reason is one of pending-stored | pending-not-stored | not-processed; deferredId is a non-empty string, required for reason pending-stored and absent for the other reasons; entries can share one deferredId; not checked against the harden summary or the deferred items; a longer list or a bad entry is a DomainError and writes nothing), branch; harden_clusters reads findings, branch. Each finding may also carry line, deferredId and fixedInRun. report reads write, format, branch; instructions-next and instruction-record read key (one of execute, commit, review, received-review, commit-fixes, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review, ship; example: key: commit) and branch. instruction-record also reads instructionNumber (1 to the record count), instructionAll (true closes each open record of the key; needs instructionStatus not run and an outcome; a pending record becomes not run with the outcome, a running record becomes failed with outcome result not recorded, not run again), instructionStatus (done, failed, not run), instructionOutcome (max 1000 characters after trimming, required for failed and not run; a longer outcome is a DomainError, never cut). Every other action refuses instructionNumber, instructionAll, instructionStatus and instructionOutcome; deferred_add reads id, description, created, source, priority (each a string; id is stored as the key of the item; priority is high, medium or low; merge is a DomainError)). See the action list for which sub-fields each action reads."`
	SessionID string         `json:"sessionId,omitempty" jsonschema_description:"Session identifier used by init to stamp the created state's sessionId field, for correlating this run with the calling session. init also uses it to keep older ship runs of the branch: a run that is not a dry-run and whose non-empty sessionId differs from this non-empty value is kept. When either value is empty, a sibling run that is not completed is deleted."`
}

// ShipTodosOut is the output shape for the Go-native todos action. Mutating
// actions (begin-step, complete-step, skip, fail, decide, defer) now return
// ShipStepNarrationOut instead.
type ShipTodosOut struct {
	Todos []shipmeta.Todo `json:"todos"`
	// IssueCount and IssueHighlights are populated (complete-step only) when
	// state.Data["issues"] is nonempty. Response-only — never persisted.
	IssueCount      int      `json:"issueCount,omitempty"`
	IssueHighlights []string `json:"issueHighlights,omitempty"`
}

// ShipStepNarrationOut is the narrated output for mutating ship_state actions
// (begin-step, complete-step, skip, fail, decide, defer, and the legacy
// start/complete pair). It embeds pipeline.Narration at the top level (JSON
// fields: summary, display, timing, next) alongside the Todos/IssueCount/
// IssueHighlights fields carried by begin-step and complete-step, so existing
// consumers that read those fields see no change.
type ShipStepNarrationOut struct {
	pipeline.Narration
	Todos           []shipmeta.Todo `json:"todos,omitempty"`
	IssueCount      int             `json:"issueCount,omitempty"`
	IssueHighlights []string        `json:"issueHighlights,omitempty"`
	// AlreadyDone is true when begin-step found a verified sideEffects
	// journal entry for this step already (see ship.go's
	// shipVerifySideEffect/shipRecordSideEffect) — signaling a resumed
	// pipeline that the step's side effect landed before a crash/restart,
	// so its work need not be redone. omitempty: the common case (no prior
	// verification) should not clutter every begin-step response with
	// alreadyDone:false.
	AlreadyDone bool `json:"alreadyDone,omitempty"`
	// Warnings names a best-effort write that failed without failing the
	// action: fail sets it when the failure row could not be appended to
	// runs.jsonl, and complete-step / complete of execute set it when the
	// linked plan times could not be saved. Response-only — never persisted.
	// omitempty: most calls have nothing to warn about.
	Warnings []string `json:"warnings,omitempty"`
	// ItemHeld is true when defer wrote no item file because the pull request is
	// open and no code change follows (deferHoldsItem). Response-only: the run
	// entry has its own itemHeld key.
	ItemHeld bool `json:"itemHeld,omitempty" jsonschema_description:"defer only: true when the call wrote no item file, because the pr step is completed and the worktree has no code change. The finding is in the run state and the run report names it. Absent in every other case."`
	// LinkedPlan is the ship state linkedPlan after complete-step or complete
	// of execute: the value that this call saved, or the value that an
	// earlier call saved and this call kept. It is absent when no linked plan
	// run was found, and on every other step. Response-only.
	LinkedPlan map[string]any `json:"linkedPlan,omitempty"`
}

// ShipNextOut is the output of the Go-native next action: the first step
// that still needs work (in_progress, failed, or a bare pending step with no
// condition key — the same predicate as begin-step's R-b1 proceed-gate,
// walked over the whole steps[] array instead of a slice up to some index)
// and its resolved automation mode (config.AutomationSection.StepMode).
// Step is "" when every step is terminal-OK (pipeline complete) — no error,
// since "nothing left to do" is an expected steady state for an executor
// loop, not a failure.
type ShipNextOut struct {
	Step       string `json:"step,omitempty"`
	Automation string `json:"automation,omitempty"`
}

// ShipStateGCReport mirrors cmdGc's real-run JSON output shape exactly:
// {ttlDays, ship, execute, plan, commit} — no exploreTempdirs field. This is
// deliberately NOT the same type as ship.go's ShipGCReport (used by
// ship_prepare's --gc branch), which additionally reports exploreTempdirs;
// cmdGc's own JSON output has no such field even though the underlying
// state.GC call still sweeps tempdirs as an unavoidable side effect — the
// same documented tension execActionGC already accepts (state.GC has no
// gcTempdirs-optional mode to suppress the sweep).
type ShipStateGCReport struct {
	TTLDays int          `json:"ttlDays"`
	Ship    ShipGCBucket `json:"ship"`
	Execute ShipGCBucket `json:"execute"`
	Plan    ShipGCBucket `json:"plan"`
	Commit  ShipGCBucket `json:"commit"`
}

// ---------------------------------------------------------------------------
// Detail extraction helpers
// ---------------------------------------------------------------------------

func detailStr(d map[string]any, key string) string {
	if v, _ := d[key].(string); v != "" {
		return v
	}
	return ""
}

// shipDetailString reads an optional string out of Detail and fails loud on
// a wrong-typed value instead of silently reading it as absent. detailStr
// yields "" for any non-string, which for an optional field is
// indistinguishable from "omitted" — so `detail.reason: 5` would quietly
// record the omitted-reason default while the caller believes it passed a
// reason. A JSON null is treated as omitted (same convention as
// detailIntPtr), since that is how a caller spells "no value".
func shipDetailString(d map[string]any, action, key, suggestion string) (string, error) {
	v, ok := d[key]
	if !ok || v == nil {
		return "", nil
	}
	s, isStr := v.(string)
	if !isStr {
		return "", &mcpserver.DomainError{
			Msg: fmt.Sprintf("%s: detail.%s must be a string, got %T", action, key, v),
			// The literal prefix states the type rule that every caller
			// shares; the caller's own suggestion names the accepted
			// values. Keeping the prefix inline (not a parameter) is what
			// mcp-error-suggestion-coverage checks for.
			Suggestion: fmt.Sprintf("Pass detail.%s as a JSON string, or omit the key entirely. %s", key, suggestion),
		}
	}
	return s, nil
}

// shipDetailBool reads an optional boolean out of Detail and fails loud on
// a wrong-typed value, for the same reason shipDetailString does: detailBool
// yields false for any non-bool (the string "true" or the number 1
// included), which is indistinguishable from "omitted" — so `detail.write:
// "true"` would quietly skip the write while the caller believes it asked
// for one. A JSON null is treated as omitted.
func shipDetailBool(d map[string]any, action, key, suggestion string) (bool, error) {
	v, ok := d[key]
	if !ok || v == nil {
		return false, nil
	}
	b, isBool := v.(bool)
	if !isBool {
		return false, &mcpserver.DomainError{
			Msg: fmt.Sprintf("%s: detail.%s must be a boolean, got %T", action, key, v),
			// Literal prefix inline, caller's suggestion appended — same
			// shape as shipDetailString (mcp-error-suggestion-coverage).
			Suggestion: fmt.Sprintf("Pass detail.%s as the JSON boolean true or false (not a string or number), or omit the key entirely. %s", key, suggestion),
		}
	}
	return b, nil
}

// detailIntPtr extracts an optional integer from Detail, distinguishing
// "absent" (nil) from "explicitly present, including zero" (non-nil) — the
// *int-equivalent shape the ttlDays contract requires (pitfall #2: this is
// the third call site in this codebase needing this exact distinction,
// after state.GCOptions.TTL's own doc contract and execute_state's TTLDays
// *int field), expressed here as a map key-presence check instead of a
// struct tag. Detail values decode from JSON, so numbers surface as
// float64; a bare int is also accepted for direct (non-JSON-roundtripped)
// test fixtures.
func detailIntPtr(d map[string]any, key string) *int {
	v, ok := d[key]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		i := int(n)
		return &i
	case int:
		return &n
	}
	return nil
}

// ---------------------------------------------------------------------------
// Step-array helpers (data["steps"] is []any of map[string]any, per state.State.Data)
// ---------------------------------------------------------------------------

func shipStepsSlice(data map[string]any) []any {
	steps, _ := data["steps"].([]any)
	return steps
}

// shipFindStepIndex returns the steps[] index that an action on name
// targets, or -1 when no entry has that name. A name can occur more than
// once in a hand-built state (ship_prepare never writes one: table keys
// are unique and a duplicate --steps name is an error), so the target is
// the first entry with that name whose status is not completed or skipped.
// When every entry with that name is completed or skipped, the target is
// the first entry with that name.
func shipFindStepIndex(data map[string]any, name string) int {
	first := -1
	for i, s := range shipStepsSlice(data) {
		sm, ok := s.(map[string]any)
		if !ok || sm["name"] != name {
			continue
		}
		if first < 0 {
			first = i
		}
		if status, _ := sm["status"].(string); status != "completed" && status != "skipped" {
			return i
		}
	}
	return first
}

// shipFindStepEntry returns the steps[] entry that an action on name
// targets (see shipFindStepIndex), or nil when no entry has that name.
func shipFindStepEntry(data map[string]any, name string) map[string]any {
	i := shipFindStepIndex(data, name)
	if i < 0 {
		return nil
	}
	sm, _ := shipStepsSlice(data)[i].(map[string]any)
	return sm
}

// shipSideEffectKey returns the sideEffects journal key for the steps[]
// entry that an action on step targets: step for the first entry with
// that name, "<step>#<n>" for the n-th (n >= 2). With no steps[] entry for
// the name, it returns step.
func shipSideEffectKey(data map[string]any, step string) string {
	idx := shipFindStepIndex(data, step)
	if idx < 0 {
		return step
	}
	n := 0
	for _, s := range shipStepsSlice(data)[:idx+1] {
		if sm, ok := s.(map[string]any); ok && sm["name"] == step {
			n++
		}
	}
	if n <= 1 {
		return step
	}
	return fmt.Sprintf("%s#%d", step, n)
}

// shipStepAlreadyDone reports whether data["sideEffects"] already holds a
// verified journal entry for the steps[] entry that step targets (written
// by ship.go's shipVerifySideEffect/shipRecordSideEffect). Used by
// begin-step to signal a resumed pipeline that this step's side effect
// already landed.
func shipStepAlreadyDone(data map[string]any, step string) bool {
	_, ok := shipSideEffectEntry(data, shipSideEffectKey(data, step))
	return ok
}

// shipStepBlocksProceed implements the R-b1 proceed-gate predicate from
// ship.js (cmdBeginStep): a step blocks progress past it unless it is
// terminal-OK. `skipped` is terminal-OK. A `pending` step blocks UNLESS it
// carries a `condition` key (conditional-by-design steps like
// received-review/commit-fixes rest at pending when their trigger never
// fired — that is their expected steady state, not a stall). Any other
// non-terminal status (`in_progress`, `failed`) always blocks.
func shipStepBlocksProceed(step map[string]any) bool {
	status, _ := step["status"].(string)
	if status == "pending" {
		_, hasCondition := step["condition"]
		return !hasCondition
	}
	return status == "in_progress" || status == "failed"
}

// ---------------------------------------------------------------------------
// Narration helpers
// ---------------------------------------------------------------------------

// shipBuildStepRows converts the state's steps[] array into pipeline.StepRow
// slices for rendering by StepProgressBlock.
func shipBuildStepRows(data map[string]any) []pipeline.StepRow {
	steps := shipStepsSlice(data)
	rows := make([]pipeline.StepRow, 0, len(steps))
	for _, s := range steps {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		name, _ := sm["name"].(string)
		status, _ := sm["status"].(string)
		startedAt, _ := sm["startedAt"].(string)
		completedAt, _ := sm["completedAt"].(string)
		rows = append(rows, pipeline.StepRow{
			Name:        name,
			Status:      status,
			StartedAt:   startedAt,
			CompletedAt: completedAt,
		})
	}
	return rows
}

// shipStepPosition returns the 1-based index and total count of steps for
// the steps[] entry that an action on stepName targets (see
// shipFindStepIndex). Returns (0, total) if the step is not found.
func shipStepPosition(data map[string]any, stepName string) (pos, total int) {
	return shipFindStepIndex(data, stepName) + 1, len(shipStepsSlice(data))
}

// shipFirstBlockingStep returns the name of the first step in the pipeline
// that blocks progress (same predicate as the R-b1 proceed-gate in
// shipStateNext). Returns "" when no blocking step remains.
func shipFirstBlockingStep(data map[string]any) string {
	for _, s := range shipStepsSlice(data) {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if shipStepBlocksProceed(sm) {
			name, _ := sm["name"].(string)
			return name
		}
	}
	return ""
}

// shipPrevCompletedAt returns the completedAt timestamp of the last step
// before steps[idx] that has one, or "" if none or idx is out of range.
func shipPrevCompletedAt(data map[string]any, idx int) string {
	steps := shipStepsSlice(data)
	if idx < 0 || idx > len(steps) {
		return ""
	}
	var prev string
	for _, s := range steps[:idx] {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if ca, _ := sm["completedAt"].(string); ca != "" {
			prev = ca
		}
	}
	return prev
}

// shipDetailLevel returns the detail level from the input's Detail map.
// Must only be called after the dispatcher's detail-value validation.
func shipDetailLevel(in ShipStateIn) string {
	if detailStr(in.Detail, "detail") == "concise" {
		return "concise"
	}
	return "full"
}

// shipStepInstruction returns the dispatch instruction for a step.
func shipStepInstruction(step string) string {
	return fmt.Sprintf("Dispatch the %s sub-skill.", step)
}

// shipCompletionTiming computes timing info for the completed step at
// steps[idx], records the step duration to TimingsStore (except for
// HumanWaitSteps), and returns both the timing and the store for reuse in
// ETA lookups.
func shipCompletionTiming(root string, data map[string]any, idx int, stepName, startedAt, completedAt string, now time.Time) (*pipeline.TimingInfo, *pipeline.TimingsStore) {
	ts := pipeline.NewTimingsStore(root)
	stepDur, ok := pipeline.Duration(startedAt, completedAt)
	if !ok {
		return nil, ts
	}
	timing := &pipeline.TimingInfo{
		StepSeconds: int(stepDur.Round(time.Second).Seconds()),
	}
	if !pipeline.HumanWaitSteps[stepName] {
		_ = ts.Record("ship:"+stepName, stepDur)
	}
	if pipelineStartedAt, _ := data["startedAt"].(string); pipelineStartedAt != "" {
		if pStart, parseErr := time.Parse(time.RFC3339, pipelineStartedAt); parseErr == nil {
			timing.PipelineSeconds = int(now.Sub(pStart).Round(time.Second).Seconds())
		}
	}
	prevCA := shipPrevCompletedAt(data, idx)
	if idle, idleOK := pipeline.IdleGap(prevCA, startedAt); idleOK {
		timing.IdleSeconds = int(idle.Round(time.Second).Seconds())
	}
	timing.Human = "step " + pipeline.Humanize(time.Duration(timing.StepSeconds)*time.Second)
	if timing.PipelineSeconds > 0 {
		timing.Human += ", pipeline " + pipeline.Humanize(time.Duration(timing.PipelineSeconds)*time.Second)
	}
	return timing, ts
}

// shipBuildNextAction builds a NextAction for the first blocking step in
// the pipeline, or nil when no blocking step remains.
func shipBuildNextAction(data map[string]any, ts *pipeline.TimingsStore) *pipeline.NextAction {
	nextName := shipFirstBlockingStep(data)
	if nextName == "" {
		return nil
	}
	next := &pipeline.NextAction{
		ID:          nextName,
		Instruction: shipStepInstruction(nextName),
	}
	if ts != nil {
		if est, ok := ts.Estimate("ship:" + nextName); ok {
			next.EtaSeconds = est.Seconds
			next.EtaBasis = est.Basis
		}
	}
	return next
}

// ---------------------------------------------------------------------------
// Branch / state resolution helpers
// ---------------------------------------------------------------------------

// errNoShipState is the Cause behind shipFindState's "no ship state found"
// DataError. Wrapping it lets a caller detect this specific, expected case
// with errors.Is instead of matching on Msg text, which would break the
// moment the message is reworded.
var errNoShipState = errors.New("no ship state found for branch")

func shipFindState(root, branch string) (*state.State, error) {
	st, err := state.Find(root, "ship", branch)
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("find ship state for branch %q: %s", branch, err.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/ship-<branch-slug>-*.json and that the directory exists, then retry.",
			Cause:      err,
		}
	}
	if st == nil {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("no ship state found for branch %q", branch),
			Suggestion: "Run ship_state init with detail.branch set to this branch before calling other ship_state actions.",
			Cause:      errNoShipState,
		}
	}
	return st, nil
}

func shipResolveAndFind(branchIn, workDir, root string) (*state.State, error) {
	branch, err := execResolveBranch(branchIn, workDir)
	if err != nil {
		return nil, err
	}
	return shipFindState(root, branch)
}

// shipLoadState implements loadShipStateOrExit's dual resolution path: a
// caller-supplied --state-file wins outright (read directly, no branch
// resolution at all), otherwise fall back to branch resolve + state.Find.
// The direct-file State value has an empty Prefix/BranchSlug; state.Write's
// prune-on-write loop only prunes files whose parsed prefix+slug equals the
// State's own (never true for an empty prefix, since parseStateFilename
// never yields one), so persisting through state.Write is safe either way.
func shipLoadState(root, workDir string, in ShipStateIn) (*state.State, error) {
	stateFile := detailStr(in.Detail, "stateFile")
	if stateFile == "" {
		return shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	}

	var data map[string]any
	if err := fsx.ReadJSON(stateFile, &data); err != nil {
		if errors.Is(err, fsx.ErrNotFound) {
			return nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("state file not found: %s", stateFile),
				Suggestion: "Pass an existing state file path in detail.stateFile, or omit stateFile to resolve by branch instead.",
				Cause:      err,
			}
		}
		if errors.Is(err, fsx.ErrParse) {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("failed to parse state file %s: %s", stateFile, err.Error()),
				Suggestion: "Fix the JSON syntax in the state file named above, or delete it and re-run ship_state init to regenerate it.",
				Cause:      err,
			}
		}
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("read state file %s: %s", stateFile, err.Error()),
			Suggestion: "Check read permission on the state file path passed as detail.stateFile, then retry.",
			Cause:      err,
		}
	}
	return &state.State{Path: stateFile, Root: root, Data: data}, nil
}

// ---------------------------------------------------------------------------
// Step mutation cores (mirror startStepCore / completeStepCore in ship.js)
// ---------------------------------------------------------------------------

func shipStartStepCore(data map[string]any, stepName string, now func() time.Time) error {
	step := shipFindStepEntry(data, stepName)
	if step == nil {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("step %q not found in state", stepName),
			Suggestion: "Run ship_state read and pass one of the step names listed under steps, then retry.",
		}
	}
	step["status"] = "in_progress"
	step["startedAt"] = now().UTC().Format(time.RFC3339)
	delete(step, ShipStepWaitingUntilKey)
	return nil
}

// shipCompleteStepCore mutates the named step to completed (outcome ==
// "success", the default) or failed (outcome == "failure"), matching
// completeStepCore in ship.js exactly, including the outcome=="failure"
// branch storing the result payload under step["error"] rather than
// step["result"]. hasResult/resultVal implement the "result !== undefined"
// check via Detail key-presence — an explicit empty string/zero/false is a
// legal value that must still be stored, so this cannot be a truthiness
// check on resultVal alone.
func shipCompleteStepCore(data map[string]any, stepName string, hasResult bool, resultVal any, outcome string, now func() time.Time) error {
	step := shipFindStepEntry(data, stepName)
	if step == nil {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("step %q not found in state", stepName),
			Suggestion: "Run ship_state read to list the step names recorded in the state file, then pass one of those names.",
		}
	}
	delete(step, ShipStepWaitingUntilKey)
	if outcome == "failure" {
		step["status"] = "failed"
		if hasResult {
			step["error"] = resultVal
		}
		return nil
	}
	step["status"] = "completed"
	step["completedAt"] = now().UTC().Format(time.RFC3339)
	if hasResult {
		step["result"] = resultVal
	}
	return nil
}

// ---------------------------------------------------------------------------
// Pipeline contract validation (mirrors validatePipelineContract in ship.js)
// ---------------------------------------------------------------------------

type shipContractViolation struct {
	Step         string `json:"step"`
	ActualStatus string `json:"actualStatus"`
	Message      string `json:"message"`
}

// shipValidatePipelineContract ports validatePipelineContract from ship.js:
// in_progress is always a violation; pending is a violation only when the
// step has no condition key (a conditional step's pending is its expected
// resting state, not a violation). failed is never flagged — cleanup only
// blocks on steps that never reached ANY terminal state.
func shipValidatePipelineContract(data map[string]any) (bool, []shipContractViolation) {
	var violations []shipContractViolation
	for _, s := range shipStepsSlice(data) {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		status, _ := sm["status"].(string)
		name, _ := sm["name"].(string)
		_, hasCondition := sm["condition"]
		if status == "in_progress" || (status == "pending" && !hasCondition) {
			violations = append(violations, shipContractViolation{
				Step:         name,
				ActualStatus: status,
				Message:      fmt.Sprintf("step %q has status %q — expected completed, skipped, or failed", name, status),
			})
		}
	}
	return len(violations) == 0, violations
}

func shipFormatViolations(violations []shipContractViolation) string {
	parts := make([]string, len(violations))
	for i, v := range violations {
		parts[i] = fmt.Sprintf("%s=%s", v.Step, v.ActualStatus)
	}
	return strings.Join(parts, ", ")
}

// ---------------------------------------------------------------------------
// Dispatcher
// ---------------------------------------------------------------------------

// shipState validates detail.detail for the narrated actions, then routes
// in.Action to its handler. Ship state is read from and written to root, the
// main worktree. Item files are read from and written to workDir, the active
// worktree; git commands and branch resolution run there too. An unknown action
// returns a DomainError that lists the valid actions.
func shipState(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if err := shipCheckActionInputs(in); err != nil {
		return nil, err
	}

	switch in.Action {
	case "init":
		return shipStateInit(root, workDir, in, now)
	case "start":
		return shipStateStart(root, workDir, in, now)
	case "complete":
		return shipStateComplete(root, workDir, in, now)
	case "begin-step":
		return shipStateBeginStep(root, workDir, in, now)
	case "complete-step":
		return shipStateCompleteStep(root, workDir, in, now)
	case "commit-check":
		return shipStateCommitCheck(root, workDir, in, now)
	case "openspec-check":
		return shipStateOpenspecCheck(root, workDir, in, now)
	case "openspec-tasks":
		return shipStateOpenspecTasks(root, workDir, in)
	case "skip":
		return shipStateSkip(root, workDir, in, now)
	case "fail":
		return shipStateFail(root, workDir, in, now)
	case "decide":
		return shipStateDecide(root, workDir, in, now)
	case "defer":
		return shipStateDefer(root, workDir, in, now)
	case "wait":
		return shipStateWait(root, workDir, in, now)
	case "read":
		return shipStateRead(root, workDir, in, now)
	case "cleanup":
		return shipStateCleanup(root, workDir, in, now)
	case "cleanup-pipeline":
		return shipStateCleanupPipeline(root, workDir, in, now)
	case "gc":
		return shipStateGC(root, workDir, in, now)
	case "migrate":
		return shipStateMigrate(root, in)
	case "next":
		return shipStateNext(root, workDir, in)
	case "todos":
		return shipStateTodos(root, workDir, in)

	// History action — persistent JSONL store that survives state-file GC.
	case "history_record":
		return shipStateHistoryRecord(root, in)

	// Deferred items — one file each in .sdlc-v2/items/ of the active worktree.
	case "deferred_add":
		return shipStateDeferredAdd(workDir, in, now)
	case "deferred_list":
		return shipStateDeferredList(workDir, in)
	case "deferred_propose_followups":
		return shipStateDeferredProposeFollowups(workDir)
	case "deferred_resolve":
		return shipStateDeferredResolve(workDir, in)

	// CLI evidence logging — persistent JSONL store that survives state-file GC.
	case "log-cli":
		return shipStateLogCLI(root, workDir, in)

	// Self-healing ledger — review total, fixed findings, harden results.
	case "healing_record":
		return shipStateHealingRecord(root, workDir, in, now)

	// Harden-cluster grouping — review findings clustered by file for harden's fix loop.
	case "harden_clusters":
		return shipStateHardenClusters(root, workDir, in)

	// End-of-run report — composed, rendered and optionally written by the tool.
	case "report":
		return shipStateReport(root, workDir, in, now)

	// Instruction records — the follow-up instructions of each step and of the run.
	case "instructions-next":
		return shipStateInstructionsNext(root, workDir, in, now)
	case "instruction-record":
		return shipStateInstructionRecord(root, workDir, in, now)

	default:
		return nil, unknownActionError("ship_state action", in.Action, "",
			"pass one of: init, begin-step, complete-step, commit-check, openspec-check, openspec-tasks, start, complete, skip, fail, decide, defer, wait, read, next, todos, cleanup, cleanup-pipeline, gc, migrate, history_record, deferred_add, deferred_list, deferred_propose_followups, deferred_resolve, log-cli, healing_record, harden_clusters, report, instructions-next, instruction-record (start and complete are legacy aliases of begin-step and complete-step)")
	}
}

// shipActionOnlyInputs maps each detail key that only some actions take to
// those actions. shipCheckActionInputs refuses the key with any other action,
// and its error lists the actions from this table.
var shipActionOnlyInputs = []struct {
	key     string
	actions []string
}{
	{"seconds", []string{"wait"}},
	{"ids", []string{"deferred_list"}},
}

// shipActionOnlyInputsText states the shipActionOnlyInputs table for the
// tool description, for example "detail.seconds (wait), detail.ids
// (deferred_list)".
func shipActionOnlyInputsText() string {
	parts := make([]string, len(shipActionOnlyInputs))
	for i, rule := range shipActionOnlyInputs {
		parts[i] = fmt.Sprintf("detail.%s (%s)", rule.key, strings.Join(rule.actions, ", "))
	}
	return strings.Join(parts, ", ")
}

// shipRefuseActionOnlyInputs refuses a detail key of shipActionOnlyInputs
// sent with an action that does not take it. The error names the key, the
// action sent and the actions that take the key.
func shipRefuseActionOnlyInputs(in ShipStateIn) error {
	for _, rule := range shipActionOnlyInputs {
		if _, ok := in.Detail[rule.key]; !ok || slices.Contains(rule.actions, in.Action) {
			continue
		}
		accepted := strings.Join(rule.actions, ", ")
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("%s: detail.%s is valid only with action %s, got action %q", in.Action, rule.key, accepted, in.Action),
			Suggestion: fmt.Sprintf("Remove detail.%s, or send it with action %s. Nothing was read or written.", rule.key, accepted),
		}
	}
	return nil
}

// shipCheckActionInputs runs the input checks that apply across actions,
// before the dispatch: detail.detail of the narrated actions must be
// "concise" or "full", detail.seconds and detail.ids go only with the actions
// of shipActionOnlyInputs, and only instruction-record takes the record
// inputs.
func shipCheckActionInputs(in ShipStateIn) error {
	if err := shipRefuseActionOnlyInputs(in); err != nil {
		return err
	}
	switch in.Action {
	case "begin-step", "complete-step", "start", "complete", "skip", "fail", "decide", "defer":
		if v := detailStr(in.Detail, "detail"); v != "" && v != "full" && v != "concise" {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf(`%s: detail must be "concise" or "full", got %q; pass detail.detail="concise" or omit for default "full"`, in.Action, v),
				Suggestion: "Pass detail.detail as the string \"concise\" or \"full\" only, or omit the field entirely to use the default.",
			}
		}
	}
	if in.Action != "instruction-record" {
		return shipRefuseInstructionInputs(in.Detail)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Action: init
// ---------------------------------------------------------------------------

// shipStateInit ports cmdInit: list the ship state files of this branch's
// slug that the state write deletes (state.PruneTargets, reported through
// state.Removed so a failed delete is not listed), then create a fresh
// state file scaffolded with shipmeta.InitialShipSteps(). Unlike
// shipPrepare's own init sequence (which hard-requires --branch as part of a
// much larger flag-merge/validation flow), this mirrors cmdInit's simpler
// shape and auto-detects the current branch via execResolveBranch when
// Detail["branch"] is absent, consistent with every other action in this
// file.
func shipStateInit(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	branch, err := execResolveBranch(detailStr(in.Detail, "branch"), workDir)
	if err != nil {
		return nil, err
	}

	flags, _ := in.Detail["flags"].(map[string]any)
	if flags == nil {
		flags = map[string]any{}
	}

	branchSlug := state.SlugifyBranch(branch)
	pruned, err := state.PruneTargets(state.PruneQuery{Root: root, Prefix: "ship", BranchSlug: branchSlug, SessionID: in.SessionID})
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("scan existing ship state files for branch slug %q: %s", branchSlug, err.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/ and that ship-<branch-slug>-*.json files are not corrupted, then retry ship_state init.",
			Cause:      err,
		}
	}

	st, err := state.Init(root, "ship", branch, in.SessionID)
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("init ship state for branch %q: %s", branch, err.Error()),
			Suggestion: "Check write permission on " + paths.DataDir + "/runs/ and available disk space on the project root, then retry ship_state init.",
			Cause:      err,
		}
	}

	st.Data["version"] = 1
	st.Data["startedAt"] = now().UTC().Format(time.RFC3339)
	st.Data["branch"] = branch
	st.Data["worktree"] = workDir
	st.Data["flags"] = flags
	st.Data["steps"] = shipmeta.InitialShipSteps()
	st.Data["decisions"] = []any{}
	st.Data["deferredFindings"] = []any{}

	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state init.",
			Cause:      err,
		}
	}

	return map[string]any{
		"filePath":      st.Path,
		"prunedOrphans": state.Removed(pruned),
		"worktree":      workDir,
	}, nil
}

// ---------------------------------------------------------------------------
// Actions: start / complete (legacy always-success pair, predate
// begin-step/complete-step's outcome parameter)
// ---------------------------------------------------------------------------

func shipStateStart(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "start: step is required",
			Suggestion: "Pass the step field naming a pipeline step (e.g. \"execute\"), then retry ship_state start.",
		}
	}
	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if err != nil {
		return nil, err
	}
	if err := shipStartStepCore(st.Data, in.Step, now); err != nil {
		return nil, err
	}
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state start.",
			Cause:      err,
		}
	}

	ts := pipeline.NewTimingsStore(root)
	pos, total := shipStepPosition(st.Data, in.Step)
	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("Step '%s' started (%d of %d).", in.Step, pos, total),
			Display: pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts),
			Next: &pipeline.NextAction{
				ID:          in.Step,
				Instruction: shipStepInstruction(in.Step),
			},
		},
	}
	if est, ok := ts.Estimate("ship:" + in.Step); ok {
		out.Next.EtaSeconds = est.Seconds
		out.Next.EtaBasis = est.Basis
	}
	return out, nil
}

func shipStateComplete(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "complete: step is required",
			Suggestion: "Pass the step field naming the pipeline step to complete, then retry ship_state complete.",
		}
	}
	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if err != nil {
		return nil, err
	}

	// Resolve the target entry before the mutation: once it is completed,
	// a lookup by name moves on to a later entry with the same name.
	stepIdx := shipFindStepIndex(st.Data, in.Step)
	stepEntry := shipFindStepEntry(st.Data, in.Step)
	var startedAtBefore string
	if stepEntry != nil {
		startedAtBefore, _ = stepEntry["startedAt"].(string)
	}

	resultVal, hasResult := in.Detail["result"]
	if err := shipCompleteStepCore(st.Data, in.Step, hasResult, resultVal, "success", now); err != nil {
		return nil, err
	}
	linkedPlan, warnings := shipCompleteLinkedPlan(root, in.Step, "success", st.Data)
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state complete.",
			Cause:      err,
		}
	}

	var completedAtAfter string
	if stepEntry != nil {
		completedAtAfter, _ = stepEntry["completedAt"].(string)
	}
	timing, ts := shipCompletionTiming(root, st.Data, stepIdx, in.Step, startedAtBefore, completedAtAfter, now())
	rows := shipBuildStepRows(st.Data)
	pos, total := stepIdx+1, len(shipStepsSlice(st.Data))

	summary := fmt.Sprintf("Step '%s' completed (%d of %d).", in.Step, pos, total)
	if timing != nil {
		summary = fmt.Sprintf("Step '%s' completed in %s (%d of %d).",
			in.Step, pipeline.Humanize(time.Duration(timing.StepSeconds)*time.Second), pos, total)
	}

	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: summary,
			Display: pipeline.StepProgressBlock(rows, ts),
			Timing:  timing,
			Next:    shipBuildNextAction(st.Data, ts),
		},
		Warnings:   warnings,
		LinkedPlan: linkedPlan,
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Action: begin-step (R-b1 proceed-gate)
// ---------------------------------------------------------------------------

func shipStateBeginStep(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "begin-step: step is required",
			Suggestion: "Pass the step field naming the pipeline step to begin, then retry ship_state begin-step.",
		}
	}
	st, err := shipLoadState(root, workDir, in)
	if err != nil {
		return nil, err
	}

	steps := shipStepsSlice(st.Data)
	idx := -1
	for i, s := range steps {
		if sm, ok := s.(map[string]any); ok && sm["name"] == in.Step {
			idx = i
			break
		}
	}

	if idx > 0 {
		var blocking []string
		for _, s := range steps[:idx] {
			sm, ok := s.(map[string]any)
			if !ok {
				continue
			}
			if shipStepBlocksProceed(sm) {
				name, _ := sm["name"].(string)
				status, _ := sm["status"].(string)
				blocking = append(blocking, fmt.Sprintf("%s=%s", name, status))
			}
		}
		if len(blocking) > 0 {
			// DomainError, not DataError: unlike the structurally similar
			// contract-violation check in cleanup/cleanup-pipeline (which
			// flags a *stored* state as bad data), this is a caller trying
			// an operation the current — valid — state doesn't yet permit.
			// The fact sheet calls out begin-step specifically for this
			// override; the rest of the proceed-gate call sites (cleanup,
			// cleanup-pipeline) keep DataError.
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("cannot begin step %q — prior step(s) not terminal-OK: %s; complete or skip the blocking step(s) first", in.Step, strings.Join(blocking, ", ")),
				Suggestion: "Call ship_state complete-step or skip for each blocking step listed above, then retry begin-step.",
			}
		}
	}

	if err := shipStartStepCore(st.Data, in.Step, now); err != nil {
		return nil, err
	}
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state begin-step.",
			Cause:      err,
		}
	}

	ts := pipeline.NewTimingsStore(root)
	pos, total := shipStepPosition(st.Data, in.Step)
	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("Step '%s' started (%d of %d).", in.Step, pos, total),
			Display: pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts),
			Next: &pipeline.NextAction{
				ID:          in.Step,
				Instruction: shipStepInstruction(in.Step),
			},
		},
		Todos:       shipmeta.TodosForStep(in.Step, st),
		AlreadyDone: shipStepAlreadyDone(st.Data, in.Step),
	}
	if est, ok := ts.Estimate("ship:" + in.Step); ok {
		out.Next.EtaSeconds = est.Seconds
		out.Next.EtaBasis = est.Basis
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Action: complete-step (outcome-aware; consolidates markCompleted and the
// failure-path renderTodos call into one shipmeta.TodosForStep render, since
// its status-priority switch already checks recorded terminal statuses
// before stepName==step and so renders correctly for either outcome as long
// as it runs after the mutation is persisted)
// ---------------------------------------------------------------------------

func shipStateCompleteStep(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "complete-step: step is required",
			Suggestion: "Pass the step field naming the pipeline step to complete, then retry complete-step.",
		}
	}

	outcome := "success"
	if raw, ok := in.Detail["outcome"]; ok {
		s, isStr := raw.(string)
		if !isStr || (s != "success" && s != "failure") {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf(`complete-step: outcome must be "success" or "failure", got %v`, raw),
				Suggestion: "Pass detail.outcome as the exact string \"success\" or \"failure\", then retry complete-step.",
			}
		}
		outcome = s
	}

	st, err := shipLoadState(root, workDir, in)
	if err != nil {
		return nil, err
	}

	// Capture startedAt and the target index before mutation: once the
	// entry is completed, a lookup by name moves on to a later entry with
	// the same name.
	stepIdx := shipFindStepIndex(st.Data, in.Step)
	stepEntry := shipFindStepEntry(st.Data, in.Step)
	var startedAtBefore string
	if stepEntry != nil {
		startedAtBefore, _ = stepEntry["startedAt"].(string)
	}

	resultVal, hasResult := in.Detail["result"]
	if err := shipCompleteStepCore(st.Data, in.Step, hasResult, resultVal, outcome, now); err != nil {
		return nil, err
	}
	linkedPlan, warnings := shipCompleteLinkedPlan(root, in.Step, outcome, st.Data)
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state complete-step.",
			Cause:      err,
		}
	}

	var completedAtAfter string
	if stepEntry != nil {
		completedAtAfter, _ = stepEntry["completedAt"].(string)
	}
	timing, ts := shipCompletionTiming(root, st.Data, stepIdx, in.Step, startedAtBefore, completedAtAfter, now())
	rows := shipBuildStepRows(st.Data)
	pos, total := stepIdx+1, len(shipStepsSlice(st.Data))

	verb := "completed"
	if outcome == "failure" {
		verb = "failed"
	}
	var summary string
	if timing != nil {
		summary = fmt.Sprintf("Step '%s' %s in %s (%d of %d).",
			in.Step, verb, pipeline.Humanize(time.Duration(timing.StepSeconds)*time.Second), pos, total)
	} else {
		summary = fmt.Sprintf("Step '%s' %s (%d of %d).", in.Step, verb, pos, total)
	}

	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: summary,
			Display: pipeline.StepProgressBlock(rows, ts),
			Timing:  timing,
			Next:    shipBuildNextAction(st.Data, ts),
		},
		Todos:      shipmeta.TodosForStep(in.Step, st),
		Warnings:   warnings,
		LinkedPlan: linkedPlan,
	}
	if count, highlights := execIssueSummary(st.Data, 5); count > 0 {
		out.IssueCount = count
		out.IssueHighlights = highlights
	}
	return out, nil
}

// shipLinkedPlanKey is the ship state data key that holds the plan run times
// saved by complete-step of execute.
const shipLinkedPlanKey = "linkedPlan"

// shipFindPlanRunByPlanFile is the plan state lookup of shipLinkedPlanRun.
// Tests replace it to force the read error that a real runs/ folder cannot
// give here, because the execute state lookup reads the same folder first.
var shipFindPlanRunByPlanFile = state.FindPlanRunByPlanFile

// shipLinkedPlanRun returns the plan run linked to the ship run of branch,
// and the plan file that links them. The execute state of branch names the
// plan file (shipExecPlanPath: the planPath, joined to the worktree when it
// is relative, and cleaned), and the newest plan state of that plan file is
// the plan run. A branch with no execute state, an execute state with no
// planPath, and a plan file with no plan state give a nil run and no error.
// A failed read of the execute state or of the plan states gives the error.
// shipSaveLinkedPlan and shipDeleteReportedPlanRun share this lookup, and
// each decides what an error means for it.
func shipLinkedPlanRun(root, branch string) (planRun *state.State, planFile string, err error) {
	execSt, err := state.Find(root, "execute", branch)
	if err != nil || execSt == nil {
		return nil, "", err
	}
	planFile = shipExecPlanPath(execSt.Data)
	if planFile == "" {
		return nil, "", nil
	}
	planRun, err = shipFindPlanRunByPlanFile(root, planFile)
	if err != nil || planRun == nil {
		return nil, planFile, err
	}
	return planRun, planFile, nil
}

// shipCompleteLinkedPlan is the linkedPlan side effect of complete-step and
// of legacy complete. Only the execute step with an outcome that is not
// "failure" saves the linked plan run times (legacy complete passes
// "success"). It returns the linkedPlan that the ship state holds after the
// call, nil when none, and the warnings for the step output.
func shipCompleteLinkedPlan(root, step, outcome string, data map[string]any) (linked map[string]any, warnings []string) {
	if step != "execute" || outcome == "failure" {
		return nil, nil
	}
	linked, warnings = shipSaveLinkedPlan(root, dashboardStr(data["branch"]), data)
	return linked, warnings
}

// shipSaveLinkedPlan sets data["linkedPlan"] when it is not already an object
// and the linked plan run is found (shipLinkedPlanRun). A linkedPlan that is
// an object is kept: the first save wins. A linkedPlan of another type is
// replaced. It never returns an error. It returns the linkedPlan that data
// holds after the call (nil when none) and the warnings for the step output.
// root is the main root.
//
// startedAt is planIntegrity.skillInvoked and completedAt is
// planIntegrity.done (the handoff). Both must be RFC 3339. A start time that
// is absent or not RFC 3339 saves nothing and gives a warning that names the
// cause. A done mark that is absent leaves completedAt out with no warning; a
// done mark that is not RFC 3339 leaves completedAt out with a warning.
// Having no linked plan run is not a warning: an execute run can start from a
// plan file that has no plan state.
func shipSaveLinkedPlan(root, branch string, data map[string]any) (linked map[string]any, warnings []string) {
	if kept, set := data[shipLinkedPlanKey].(map[string]any); set {
		return kept, nil
	}
	planRun, planFile, err := shipLinkedPlanRun(root, branch)
	if err != nil {
		return nil, []string{fmt.Sprintf("Plan times not saved: %s. The dashboard falls back to the history join.", err.Error())}
	}
	if planRun == nil {
		return nil, nil
	}

	integrity, ok := planRun.Data["planIntegrity"].(map[string]any)
	if !ok {
		return nil, []string{fmt.Sprintf("Plan times not saved: the plan run of %s has no planIntegrity object.", planFile)}
	}
	rawStart, has := integrity["skillInvoked"]
	if !has || rawStart == nil || rawStart == "" {
		return nil, []string{fmt.Sprintf("Plan times not saved: the plan run of %s has no start time (planIntegrity.skillInvoked).", planFile)}
	}
	startedAt, isText := rawStart.(string)
	if _, err := time.Parse(time.RFC3339, startedAt); !isText || err != nil {
		return nil, []string{fmt.Sprintf("Plan times not saved: the start time of the plan run of %s (planIntegrity.skillInvoked) is %v, not an RFC 3339 time.", planFile, rawStart)}
	}

	linked = map[string]any{"planFile": planFile, "startedAt": startedAt}
	if rawDone, has := integrity["done"]; has && rawDone != nil && rawDone != "" {
		completedAt, isText := rawDone.(string)
		if _, err := time.Parse(time.RFC3339, completedAt); isText && err == nil {
			linked["completedAt"] = completedAt
		} else {
			warnings = append(warnings, fmt.Sprintf("Plan end time not saved: the done mark of the plan run of %s (planIntegrity.done) is %v, not an RFC 3339 time.", planFile, rawDone))
		}
	}
	data[shipLinkedPlanKey] = linked
	return linked, warnings
}

// shipHistoryPlanFields copies the plan data of the ship state linkedPlan into
// the plan fields of rec: plan_file, plan_started_at and plan_duration_ms. An
// absent linkedPlan leaves rec as it is with no warning. A linkedPlan that is
// not an object, or has a startedAt that is absent or not RFC 3339, leaves rec
// as it is and returns a warning that names the bad value, because the
// history row is append-only and cannot be repaired later.
// plan_duration_ms is completedAt minus startedAt (planWindowEnd). An absent
// completedAt leaves it out with no warning; a completedAt that is not RFC
// 3339 or is before startedAt leaves it out with a warning.
func shipHistoryPlanFields(rec *history.RunRecord, shipData map[string]any) (warning string) {
	raw, has := shipData[shipLinkedPlanKey]
	if !has || raw == nil {
		return ""
	}
	linked, ok := raw.(map[string]any)
	if !ok {
		return fmt.Sprintf("Plan fields not added to the history row: linkedPlan is %s, not an object.", shipJSONKind(raw))
	}
	startedAt := dashboardStr(linked["startedAt"])
	start, ok := dashboardParseTime(startedAt)
	if !ok {
		return fmt.Sprintf("Plan fields not added to the history row: linkedPlan.startedAt %q is not an RFC 3339 time.", startedAt)
	}
	rec.PlanFile = dashboardStr(linked["planFile"])
	rec.PlanStartedAt = startedAt
	completedAt := dashboardStr(linked["completedAt"])
	if completedAt == "" {
		return ""
	}
	end, ok := planWindowEnd(start, completedAt)
	if !ok {
		return fmt.Sprintf("Plan duration not added to the history row: linkedPlan.completedAt %q is not an RFC 3339 time at or after startedAt.", completedAt)
	}
	rec.PlanDurationMs = end.Sub(start).Milliseconds()
	return ""
}

// shipJSONKind names the JSON type of a decoded value for a message: "a
// string", "a number", "a boolean", "a list", "an object" or "null".
func shipJSONKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case float64, int, int64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("a %T", v)
}

// shipHistoryPlanFieldsFor reads the ship state of branch and adds its plan
// fields to rec through shipHistoryPlanFields. An empty branch names no ship
// state and a branch without a ship state adds nothing; neither gives a
// warning. A failed read leaves rec as it is and returns the warning text for
// the history_record response, as does a bad linkedPlan.
func shipHistoryPlanFieldsFor(root, branch string, rec *history.RunRecord) (warning string) {
	if branch == "" {
		return ""
	}
	st, err := state.Find(root, "ship", branch)
	if err != nil {
		return "Plan fields not added to the history row: " + err.Error() + "."
	}
	if st == nil {
		return ""
	}
	return shipHistoryPlanFields(rec, st.Data)
}

// shipHistoryFindState is the test seam of the ship state read in
// shipHistoryRunFieldsFor.
var shipHistoryFindState = state.Find

// shipWaitNotSaved starts the warning of ship phases saved without wait_ms.
const shipWaitNotSaved = "Ship wait time not saved: "

// shipHistoryRunFieldsFor reads the ship state of branch and adds its phases
// and review issues to rec. An empty branch and a branch without a ship state
// add nothing and give no warning. A failed state read leaves rec as it is and
// returns a warning whose cause is masked. A session id that is not text, or a
// wait log that cannot be read, leaves wait_ms out of every phase and adds one
// warning; a skipped step or a review value of the wrong JSON type adds its
// own warning. The row is written in every case.
func shipHistoryRunFieldsFor(root, branch string, rec *history.RunRecord) (warnings []string) {
	if branch == "" {
		return nil
	}
	st, err := shipHistoryFindState(root, "ship", branch)
	if err != nil {
		return []string{"Run fields not added to the history row: " + items.MaskLine(err.Error()) + "."}
	}
	if st == nil {
		return nil
	}
	sid, sidErr := runStateText(st.Data, "sessionId", "sessionId") // state.Init stores an empty id as nil
	if sidErr != nil {
		warnings = append(warnings, shipWaitNotSaved+sidErr.Error()+".")
	}
	phases, phaseWarnings := shipHistoryPhases(root, sid, st.Data)
	rec.Phases = phases
	warnings = append(warnings, phaseWarnings...)
	issues, issuesErr := shipHistoryIssues(st.Data)
	if issuesErr != nil {
		warnings = append(warnings, "Issues not added to the history row: "+issuesErr.Error()+".")
	}
	rec.Issues = issues
	return warnings
}

// shipHistoryPhases returns one phase for each ship step that has a start and
// an end time, in step order. A step with no start or no end time (absent or
// empty) gives no phase and no warning. A step with no name, a time that is
// not RFC 3339 text, or an end before its start gives no phase and one warning
// that names the step and the field. wait_ms comes from phaseWaitMs over the
// step window. It is left out when sessionID is empty; a wait log that cannot
// be read leaves it out of every phase and gives one warning. The warnings of a
// wait log read in part are given once.
func shipHistoryPhases(mainRoot, sessionID string, data map[string]any) ([]history.Phase, []string) {
	var phases []history.Phase
	var warnings []string
	waitOK := sessionID != ""
	seenWait := map[string]bool{}
	for i, raw := range shipStepsSlice(data) {
		sm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, nameErr := runStateText(sm, "name", fmt.Sprintf("steps[%d].name", i))
		switch {
		case nameErr != nil:
			warnings = append(warnings, "Phase not added to the history row: "+nameErr.Error()+".")
			continue
		case name == "":
			warnings = append(warnings, fmt.Sprintf("Phase not added to the history row: steps[%d] of the ship state has no name.", i))
			continue
		}
		start, startSet, startProblem := shipStepTime(sm, "startedAt")
		end, endSet, endProblem := shipStepTime(sm, "completedAt")
		switch {
		case startProblem != "":
			warnings = append(warnings, "Phase "+name+" not added to the history row: "+startProblem)
			continue
		case endProblem != "":
			warnings = append(warnings, "Phase "+name+" not added to the history row: "+endProblem)
			continue
		case !startSet || !endSet:
			continue
		case end.Before(start):
			warnings = append(warnings, "Phase "+name+" not added to the history row: completedAt is before startedAt.")
			continue
		}
		phase := history.Phase{Name: name, DurationMs: end.Sub(start).Milliseconds()}
		if waitOK {
			ms, waitWarnings, err := phaseWaitMs(mainRoot, []string{sessionID}, start, end)
			if err != nil {
				warnings = append(warnings, shipWaitNotSaved+items.MaskLine(err.Error())+".")
				waitOK = false
			} else {
				phase.WaitMs = &ms
				for _, w := range waitWarnings {
					if !seenWait[w] {
						seenWait[w] = true
						warnings = append(warnings, "Ship wait time is partial: "+w+".")
					}
				}
			}
		}
		phases = append(phases, phase)
	}
	if !waitOK && sessionID != "" {
		// A failed read leaves wait_ms out of every phase, the earlier ones too.
		for i := range phases {
			phases[i].WaitMs = nil
		}
	}
	return phases, warnings
}

// shipStepTime reads the time key of a ship step. set is false when the key
// is absent, null or empty. problem is set when the value is not text or not
// an RFC 3339 time; it names the field and the expected form.
func shipStepTime(step map[string]any, key string) (t time.Time, set bool, problem string) {
	raw := step[key]
	if raw == nil || raw == "" {
		return time.Time{}, false, ""
	}
	if s, isText := raw.(string); isText {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t, true, ""
		}
	}
	return time.Time{}, false, fmt.Sprintf("%s is not an RFC 3339 time (found %s; example: %s).", key, jsonTypeName(raw), rfc3339Example)
}

// shipHistoryIssues returns the review issue counts of a ship state: found is
// the ledger total, fixed the ledger fixed count and left_open the rest. It
// returns nil when the state has no review ledger. A healing or
// deferredFindings value of the wrong JSON type gives a *shipDataShapeError
// and no counts.
func shipHistoryIssues(data map[string]any) (*history.Issues, error) {
	healing, err := shipDataHealing(data)
	if err != nil {
		return nil, err
	}
	deferredFindings, err := shipDataList(data, "deferredFindings", "deferredFindings")
	if err != nil {
		return nil, err
	}
	ledger := shipBuildReviewLedger(healing, deferredFindings)
	if ledger == nil {
		return nil, nil
	}
	return &history.Issues{Found: ledger.Total, Fixed: ledger.Fixed, LeftOpen: max(ledger.Total-ledger.Fixed, 0)}, nil
}

// ---------------------------------------------------------------------------
// Action: commit-check
// ---------------------------------------------------------------------------

// commitNothingPrefix starts the commit step result that commit-check stores
// when the commit step had nothing to commit.
const commitNothingPrefix = "nothing to commit"

// shipCommitBaseHeadKey is the root ship state key that holds the HEAD sha
// seen by the first commit-check call of a run.
const shipCommitBaseHeadKey = "commitBaseHead"

// shipCommitStep is the pipeline step name that commit-check acts on.
const shipCommitStep = "commit"

// shipCommitCheckGit runs one git command in dir and returns its stdout.
// Tests replace it to make one git call fail without a broken repository.
var shipCommitCheckGit = func(dir string, args ...string) (string, error) {
	return execx.Run("git", args, execx.Options{Dir: dir})
}

// ShipCommitCheckOut is the output of the commit-check action. Clean and
// StagedCount describe the working tree after staging. StepCompleted is true
// when commit-check completed the commit step itself; Result is then the
// result stored on the step, and Todos and Display come from the completed
// step. Next always names what the caller does next.
type ShipCommitCheckOut struct {
	Clean         bool            `json:"clean" jsonschema_description:"True when nothing is staged after git add."`
	StagedCount   int             `json:"stagedCount" jsonschema_description:"Number of staged paths that git diff --cached --name-only lists."`
	WaveCommits   int             `json:"waveCommits" jsonschema_description:"Number of execute waves with a non-empty committedSha; set only for a clean tree with HEAD equal to commitBaseHead."`
	StepCompleted bool            `json:"stepCompleted" jsonschema_description:"True when this call completed the commit step."`
	Result        string          `json:"result" jsonschema_description:"Result stored on the completed commit step; empty when the step was not completed."`
	Todos         []shipmeta.Todo `json:"todos,omitempty" jsonschema_description:"Pipeline todos after the commit step completed; absent when the step was not completed."`
	Display       string          `json:"display,omitempty" render:"raw" jsonschema_description:"Markdown step progress block after the commit step completed; absent when the step was not completed."`
	Warnings      []string        `json:"warnings,omitempty" jsonschema_description:"Problems that did not stop the call, such as an unreadable execute state."`
	Next          string          `json:"next" jsonschema_description:"What the caller does next."`
}

// shipCommitGitError wraps a failed git call in an InfraError.
func shipCommitGitError(args []string, err error) error {
	return &mcpserver.InfraError{
		Msg:        fmt.Sprintf("commit-check: git %s: %s", strings.Join(args, " "), err.Error()),
		Suggestion: "Check the repository state with git status, then call commit-check again.",
		Cause:      err,
	}
}

// shipCountWaveCommits counts the waves with a non-empty committedSha in the
// execute state of branch. No execute state gives 0. An unreadable execute
// state also gives 0, plus a warning that names the cause.
func shipCountWaveCommits(root, branch string) (int, []string) {
	st, err := state.Find(root, "execute", branch)
	if err != nil {
		return 0, []string{"execute state not read, wave commits counted as 0: " + err.Error()}
	}
	if st == nil {
		return 0, nil
	}
	waves, _ := st.Data["waves"].([]any)
	n := 0
	for _, w := range waves {
		wm, ok := w.(map[string]any)
		if !ok {
			continue
		}
		if sha, _ := wm["committedSha"].(string); sha != "" {
			n++
		}
	}
	return n, nil
}

// shipNothingToCommitResult returns the commit step result for a clean tree
// with no new commit since the first commit-check of the run.
func shipNothingToCommitResult(waveCommits int) string {
	if waveCommits > 0 {
		return fmt.Sprintf("%s: execute committed %d wave commit(s)", commitNothingPrefix, waveCommits)
	}
	return commitNothingPrefix + ": the working tree is clean"
}

// shipStateCommitCheck stages the working tree (except the data directory)
// in workDir and decides the commit step from the result. The ship state in
// root must have its commit step in_progress. The first call of a run stores
// HEAD under commitBaseHead; later calls keep the stored value. A dirty tree
// leaves the step for the commit agent. A clean tree with HEAD at
// commitBaseHead records one decision and completes the step with a
// "nothing to commit" result. A clean tree with HEAD past commitBaseHead
// journals HEAD as the commit side effect and completes the step with
// "committed <short sha>". All state changes go to disk in one write.
func shipStateCommitCheck(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	branch, err := execResolveBranch(detailStr(in.Detail, "branch"), workDir)
	if err != nil {
		return nil, err
	}
	st, err := shipFindState(root, branch)
	if err != nil {
		return nil, err
	}
	stepIdx := shipFindStepIndex(st.Data, shipCommitStep)
	step := shipFindStepEntry(st.Data, shipCommitStep)
	if step == nil {
		return nil, &mcpserver.DataError{
			Msg:        "commit-check: no commit step in the ship state",
			Suggestion: "Run ship_state read to list the steps. Call commit-check only for a pipeline that has a commit step.",
		}
	}
	if status, _ := step["status"].(string); status != "in_progress" {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("commit-check: commit step status is %q, want \"in_progress\"", status),
			Suggestion: "Call begin-step for commit first, then call commit-check again.",
		}
	}
	// An absent key or an empty string means no earlier commit-check call
	// stored HEAD. Any other non-string value is a broken state file: using
	// it as absent would overwrite it and hide a landed commit.
	baseHead := ""
	if raw, present := st.Data[shipCommitBaseHeadKey]; present && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("commit-check: ship state key %s is %T, want a string sha", shipCommitBaseHeadKey, raw),
				Suggestion: fmt.Sprintf("Set %s in %s to the HEAD sha seen at the start of the commit step, or remove the key, then call commit-check again.", shipCommitBaseHeadKey, st.Path),
			}
		}
		baseHead = s
	}

	addArgs := []string{"add", "-A", "--", ":!" + paths.DataDir + "/"}
	if _, err := shipCommitCheckGit(workDir, addArgs...); err != nil {
		return nil, shipCommitGitError(addArgs, err)
	}
	diffArgs := []string{"diff", "--cached", "--name-only"}
	staged, err := shipCommitCheckGit(workDir, diffArgs...)
	if err != nil {
		return nil, shipCommitGitError(diffArgs, err)
	}
	stagedCount := 0
	for _, line := range strings.Split(staged, "\n") {
		if strings.TrimSpace(line) != "" {
			stagedCount++
		}
	}
	headArgs := []string{"rev-parse", "HEAD"}
	headOut, err := shipCommitCheckGit(workDir, headArgs...)
	if err != nil {
		return nil, shipCommitGitError(headArgs, err)
	}
	head := strings.TrimSpace(headOut)

	baseChanged := false
	if baseHead == "" {
		baseHead = head
		st.Data[shipCommitBaseHeadKey] = head
		baseChanged = true
	}

	if stagedCount > 0 {
		if baseChanged {
			if err := shipStateWriteFunc(st); err != nil {
				return nil, shipCommitWriteError(st, err)
			}
		}
		return ShipCommitCheckOut{
			Clean:       false,
			StagedCount: stagedCount,
			Next:        "Changes are staged. Dispatch the commit agent, then 7c2, then complete-step.",
		}, nil
	}

	out := ShipCommitCheckOut{Clean: true, StepCompleted: true}
	// One instant for the decision, the side effect, completedAt and the
	// step timing, so the recorded times agree.
	at := now()
	atNow := func() time.Time { return at }
	if head == baseHead {
		out.WaveCommits, out.Warnings = shipCountWaveCommits(root, branch)
		out.Result = shipNothingToCommitResult(out.WaveCommits)
		decisions, _ := st.Data["decisions"].([]any)
		st.Data["decisions"] = append(decisions, map[string]any{
			"step":     shipCommitStep,
			"decision": out.Result,
			"at":       at.UTC().Format(time.RFC3339),
		})
		out.Next = "Commit step completed. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step."
	} else {
		out.Result = "committed " + shortSHA(head)
		shipRecordSideEffect(st.Data, shipSideEffectKey(st.Data, shipCommitStep), shipStepSideEffects[shipCommitStep], head, at)
		out.Next = "Commit step completed from the landed commit. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step."
	}

	startedAt, _ := step["startedAt"].(string)
	if err := shipCompleteStepCore(st.Data, shipCommitStep, true, out.Result, "success", atNow); err != nil {
		return nil, err
	}
	if err := shipStateWriteFunc(st); err != nil {
		return nil, shipCommitWriteError(st, err)
	}
	// The step can complete without a commit_apply push (execute committed
	// the waves, or the commit landed outside the commit skill), so the
	// branch reaches the remote here. A push warning never changes
	// stepCompleted.
	if _, warning := pushBestEffort(workDir); warning != "" {
		out.Warnings = append(out.Warnings, warning)
	}
	completedAt, _ := step["completedAt"].(string)
	_, ts := shipCompletionTiming(root, st.Data, stepIdx, shipCommitStep, startedAt, completedAt, at)
	out.Display = pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts)
	out.Todos = shipmeta.TodosForStep(shipCommitStep, st)
	return out, nil
}

// shipCommitWriteError wraps a failed ship state write in commit-check.
func shipCommitWriteError(st *state.State, err error) error {
	return &mcpserver.InfraError{
		Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
		Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then call commit-check again.",
		Cause:      err,
	}
}

// ---------------------------------------------------------------------------
// Actions: skip / fail / decide / defer / read
// ---------------------------------------------------------------------------

func shipStateSkip(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "skip: step is required",
			Suggestion: "Pass the step field naming the pipeline step to skip, then retry ship_state skip.",
		}
	}
	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if err != nil {
		return nil, err
	}
	// Resolve the index before the mutation: once the entry is skipped, a
	// lookup by name moves on to a later entry with the same name.
	stepIdx := shipFindStepIndex(st.Data, in.Step)
	step := shipFindStepEntry(st.Data, in.Step)
	if step == nil {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("step %q not found in state", in.Step),
			Suggestion: "Run ship_state read and pass one of the step names listed under steps, then retry ship_state skip.",
		}
	}
	skippedAt := now()
	step["status"] = "skipped"
	step["completedAt"] = skippedAt.UTC().Format(time.RFC3339)
	if v, ok := in.Detail["reason"]; ok {
		step["reason"] = v
	}
	// The open records of the skipped step close in the same write. A damaged
	// list never blocks the skip: the response names it.
	var warnings []string
	if _, err := instrSweep(st.Data, func(rec map[string]any) bool {
		return instrString(rec, instrFieldKey) == in.Step
	}, shipInstrOutcomeSkipped, skippedAt); err != nil {
		warnings = append(warnings, instrSweepWarning(err))
	}
	if err := shipStateWriteFunc(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state skip.",
			Cause:      err,
		}
	}

	pos, total := stepIdx+1, len(shipStepsSlice(st.Data))
	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("Step '%s' skipped (%d of %d).", in.Step, pos, total),
		},
		Warnings: warnings,
	}
	if shipDetailLevel(in) == "full" {
		ts := pipeline.NewTimingsStore(root)
		out.Display = pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts)
	}
	return out, nil
}

// shipHistoryAppendFunc appends one run record to runs.jsonl. Tests replace it
// to force an append failure without touching file permissions.
var shipHistoryAppendFunc = func(root string, rec history.RunRecord) error {
	return history.NewFileWriter(historyDir(root)).AppendRun(rec)
}

// shipStateWriteFunc writes a ship state file. Tests replace it to force a
// write failure without touching file permissions.
var shipStateWriteFunc = state.Write

// shipCleanupStampWriteFunc writes the completed stamp of cleanup-pipeline.
// It is apart from shipStateWriteFunc so that a test can fail the stamp write
// and keep the later writes of cleanup-pipeline working, and the reverse.
var shipCleanupStampWriteFunc = state.Write

// shipFailDurationMs returns the milliseconds between startedAt and now. It
// returns 0 when startedAt does not parse as an RFC3339 timestamp.
func shipFailDurationMs(startedAt string, now time.Time) int64 {
	d, ok := pipeline.Duration(startedAt, now.UTC().Format(time.RFC3339))
	if !ok {
		return 0
	}
	return d.Milliseconds()
}

// shipApplyFail sets the fail row on a step entry in memory: status "failed",
// the error value when hasErr, state key lastFailedStep, one ship-fail issue,
// and the historyFailureRecorded flag. It returns true for the first fail of
// the run, the only one that appends a history row. It does not write the
// state.
func shipApplyFail(data, step map[string]any, stepName string, errVal any, hasErr bool, failedAt time.Time) (firstFail bool) {
	step["status"] = "failed"
	var detail string
	if hasErr {
		step["error"] = errVal
		if s, isStr := errVal.(string); isStr {
			detail = s
		} else {
			detail = fmt.Sprint(errVal)
		}
	}

	data["lastFailedStep"] = stepName
	execAppendIssue(data, StateIssue{
		Step:      stepName,
		Severity:  "error",
		Category:  "ship-fail",
		Summary:   fmt.Sprintf("Step %s failed", stepName),
		Detail:    detail,
		Timestamp: failedAt.UTC().Format(time.RFC3339),
	})

	recorded, _ := data["historyFailureRecorded"].(bool)
	firstFail = !recorded
	if firstFail {
		data["historyFailureRecorded"] = true
	}
	return firstFail
}

// shipAppendFailHistory appends the failure row of the first fail of a run to
// runs.jsonl. A failed append does not fail the caller: the warnings name the
// history_record call that adds the row.
func shipAppendFailHistory(root string, data map[string]any, failedAt time.Time) []string {
	var warnings []string
	startedAt := dashboardStr(data["startedAt"])
	rec := history.RunRecord{
		Timestamp:  failedAt.UTC().Format(time.RFC3339),
		Skill:      "ship",
		Branch:     dashboardStr(data["branch"]),
		Outcome:    "failure",
		DurationMs: shipFailDurationMs(startedAt, failedAt),
		StartedAt:  startedAt,
	}
	if w := shipHistoryPlanFields(&rec, data); w != "" {
		warnings = append(warnings, w)
	}
	if err := shipHistoryAppendFunc(root, rec); err != nil {
		warnings = append(warnings, "Failure history row not written to "+paths.DataDir+"/history/runs.jsonl: "+err.Error()+
			`. To add it, call ship_state history_record with detail.skill "ship" and detail.outcome "failure".`)
	}
	return warnings
}

// shipStateFail marks a step failed and records the issue. The first fail of a
// run also appends one failure row to runs.jsonl, so the dashboard can show a
// run that never reached cleanup. It sets historyFailureRecorded before the
// state write, so a later fail in the same run appends no second row. If the
// state write fails, the flag is not persisted and no row exists, so a retry is
// safe. If the append fails, the action still succeeds and the response
// carries a warning that names the runs path.
func shipStateFail(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "fail: step is required",
			Suggestion: "Pass the step field naming the pipeline step to fail, then retry ship_state fail.",
		}
	}
	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if err != nil {
		return nil, err
	}
	step := shipFindStepEntry(st.Data, in.Step)
	if step == nil {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("step %q not found in state", in.Step),
			Suggestion: "Run ship_state read and pass one of the step names listed under steps, then retry ship_state fail.",
		}
	}
	errVal, hasErr := in.Detail["error"]
	failedAt := now()
	firstFail := shipApplyFail(st.Data, step, in.Step, errVal, hasErr, failedAt)
	// Each open record of the run closes in the same write as the fail row. A
	// damaged list never blocks the fail: the response names it.
	var warnings []string
	if _, err := instrSweep(st.Data, shipInstrMatchAll, shipInstrOutcomeFailed, failedAt); err != nil {
		warnings = append(warnings, instrSweepWarning(err))
	}

	if err := shipStateWriteFunc(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state fail.",
			Cause:      err,
		}
	}

	// The flag is persisted before the append. A crash between the two loses
	// the row but never writes a second one.
	if firstFail {
		warnings = append(warnings, shipAppendFailHistory(root, st.Data, failedAt)...)
	}

	pos, total := shipStepPosition(st.Data, in.Step)
	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("Step '%s' failed (%d of %d).", in.Step, pos, total),
		},
		Warnings: warnings,
	}
	if shipDetailLevel(in) == "full" {
		ts := pipeline.NewTimingsStore(root)
		out.Display = pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts)
	}
	return out, nil
}

// shipDecideTextMax is the longest detail.text, in runes, that decide accepts.
const shipDecideTextMax = 2000

func shipStateDecide(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "decide: step is required",
			Suggestion: "Pass the step field naming the pipeline step this decision applies to, then retry ship_state decide.",
		}
	}
	text, err := shipDetailString(in.Detail, "decide", "text",
		fmt.Sprintf("Pass the decision as plain text of 1 to %d characters. Nothing was written.", shipDecideTextMax))
	if err != nil {
		return nil, err
	}
	// The trimmed text is checked and stored, so the limit counts the
	// stored characters only.
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "decide: detail.text is required",
			Suggestion: fmt.Sprintf("Pass detail.text with the decision as plain text (1 to %d characters after trimming), for example ship_state({action:\"decide\", step:\"pr\", detail:{text:\"user declined archive\"}}), then retry. Nothing was written.", shipDecideTextMax),
		}
	}
	if n := utf8.RuneCountInString(text); n > shipDecideTextMax {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("decide: detail.text is longer than the limit of %d characters after trimming, got %d", shipDecideTextMax, n),
			Suggestion: fmt.Sprintf("Shorten detail.text to %d characters or fewer, then retry ship_state decide. Nothing was written.", shipDecideTextMax),
		}
	}
	branch, err := shipDetailString(in.Detail, "decide", "branch",
		"Omit detail.branch to use the current branch. Nothing was written.")
	if err != nil {
		return nil, err
	}
	st, err := shipResolveAndFind(branch, workDir, root)
	if err != nil {
		return nil, err
	}
	decisions, _ := st.Data["decisions"].([]any)
	decisions = append(decisions, map[string]any{
		"step":     in.Step,
		"decision": text,
		"at":       now().UTC().Format(time.RFC3339),
	})
	st.Data["decisions"] = decisions
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state decide.",
			Cause:      err,
		}
	}

	out := ShipStepNarrationOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("Decision recorded for step '%s'.", in.Step),
		},
	}
	if shipDetailLevel(in) == "full" {
		ts := pipeline.NewTimingsStore(root)
		out.Display = pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts)
	}
	return out, nil
}

// shipWaitMinSeconds and shipWaitMaxSeconds bound detail.seconds of wait.
// The upper limit stops a lost wait from hiding a real stall for more than
// one hour.
const (
	shipWaitMinSeconds = 1
	shipWaitMaxSeconds = 3600
)

// ShipStepWaitingUntilKey is the step key that wait sets. Its value is an
// RFC 3339 UTC time (time.RFC3339). Before this time the Stop hook
// (internal/hooks stopPipelineContinue) does not block or count turn ends for
// the step. begin-step and complete-step delete the key.
const ShipStepWaitingUntilKey = "waitingUntil"

// ShipStateWaitOut is the output of the wait action.
type ShipStateWaitOut struct {
	Step         string `json:"step" jsonschema_description:"The step that waits, as sent in step. The step is in_progress."`
	WaitingUntil string `json:"waitingUntil" jsonschema_description:"RFC 3339 UTC time stored in the step: now plus detail.seconds. Before this time the Stop hook does not block or count turn ends for the step. begin-step and complete-step remove it."`
	Narration    string `json:"narration" jsonschema_description:"One line that names the step and the waitingUntil time."`
	Next         string `json:"next" jsonschema_description:"What to do now: end the turn, then continue the step when the wait ends."`
}

// shipWaitSeconds reads detail.seconds of wait. It accepts a JSON number
// with no fraction (float64 after a JSON decode, or an int from a direct
// call) from shipWaitMinSeconds to shipWaitMaxSeconds. The range check runs
// on the float before the conversion, so a huge value cannot overflow.
func shipWaitSeconds(d map[string]any) (int, error) {
	v, ok := d["seconds"]
	var f float64
	valid := false
	switch n := v.(type) {
	case float64:
		f, valid = n, n == math.Trunc(n)
	case int:
		f, valid = float64(n), true
	}
	if valid && f >= shipWaitMinSeconds && f <= shipWaitMaxSeconds {
		return int(f), nil
	}
	got := "none"
	if ok {
		got = fmt.Sprintf("%#v", v)
	}
	return 0, &mcpserver.DomainError{
		Msg:        fmt.Sprintf("wait: detail.seconds must be a whole number from %d to %d, got %s", shipWaitMinSeconds, shipWaitMaxSeconds, got),
		Suggestion: fmt.Sprintf("Pass detail.seconds from %d to %d. Nothing was written.", shipWaitMinSeconds, shipWaitMaxSeconds),
	}
}

// shipStateWait records a declared wait on an in_progress step: it sets
// step.waitingUntil to now plus detail.seconds (RFC 3339, UTC). The Stop
// hook does not block or count turn ends for that step before this time.
// begin-step and complete-step remove the field. wait reads only
// detail.seconds and detail.branch; it stores no other detail key. It gets
// the state with shipResolveAndFind, the same call as decide, so both
// actions give the same result class for each state.
func shipStateWait(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	if in.Step == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "wait: step is required",
			Suggestion: "Pass step, the name of the step that waits. Nothing was written.",
		}
	}
	seconds, err := shipWaitSeconds(in.Detail)
	if err != nil {
		return nil, err
	}
	branch, err := shipDetailString(in.Detail, "wait", "branch",
		"Omit detail.branch to use the current branch. Nothing was written.")
	if err != nil {
		return nil, err
	}
	st, err := shipResolveAndFind(branch, workDir, root)
	if err != nil {
		return nil, err
	}
	step := shipFindStepEntry(st.Data, in.Step)
	if step == nil {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("wait: step %q not found", in.Step),
			Suggestion: "Pass a step name from ship_state read. Nothing was written.",
		}
	}
	if err := shipWaitStatusCheck(step, in.Step, st.Path); err != nil {
		return nil, err
	}
	until := now().UTC().Add(time.Duration(seconds) * time.Second).Format(time.RFC3339)
	step[ShipStepWaitingUntilKey] = until
	if err := shipStateWriteFunc(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state wait.",
			Cause:      err,
		}
	}
	return ShipStateWaitOut{
		Step:         in.Step,
		WaitingUntil: until,
		Narration:    fmt.Sprintf("Wait recorded for step '%s' until %s.", in.Step, until),
		Next:         fmt.Sprintf("End the turn. The Stop hook does not count turn ends for step %q before %s. When the wait ends, continue the step.", in.Step, until),
	}, nil
}

// shipWaitStatusCheck refuses a wait on a step that is not in_progress. The
// Suggestion depends on the status: a pending or failed step can begin again,
// while a completed or skipped step is finished, and begin-step would start
// it again. A status that is not a string is a DataError of the state file.
func shipWaitStatusCheck(step map[string]any, name, statePath string) error {
	raw := step["status"]
	status, ok := raw.(string)
	if !ok {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("wait: step %q has a status that is not a string, got %T, in %s", name, raw, statePath),
			Suggestion: "Fix the status of the step in the state file named above (pending, in_progress, completed, skipped or failed), or start a new run with ship_state init. Nothing was written.",
		}
	}
	switch status {
	case "in_progress":
		return nil
	case "completed", "skipped":
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("wait: step %q is %s, not in_progress", name, status),
			Suggestion: fmt.Sprintf("Do not wait: step %q is finished. Call ship_state next and continue with the step it names. Nothing was written.", name),
		}
	default:
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("wait: step %q is %s, not in_progress", name, status),
			Suggestion: fmt.Sprintf("Call begin-step for %q first, then wait. Nothing was written.", name),
		}
	}
}

// shipStateDefer records a deferred review finding. It writes the finding
// twice: as one item file in .sdlc-v2/items/ of workDir, the active worktree,
// and as one entry of data["deferredFindings"] in the run-scoped ship state
// file, which GC eventually sweeps. Persistence happens here, at creation, so
// it does not depend on a later step of the ship skill.
//
// The item file is written first, then the run entry: the entry stores the id
// of the group root as deferredId (absent when the item write failed). A failed
// item write does not fail the call: warnings and next carry the texts of
// itemNotWritten. A failed state write after a good item write names the item,
// so the caller can close it when it does not retry.
//
// After the run entry is built, and only when the item write succeeded,
// shipDeferSetFixRow sets the fixProgress row of the finding to deferred. This
// happens in memory before the state write, so a failed state write persists no
// row change. Its note goes to the summary and to next. When the item write
// failed, the row stays as it is: the caller's deferred_add fallback and its
// own fix-progress call decide the row.
func shipStateDefer(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	d, err := shipDeferParse(in.Detail)
	if err != nil {
		return nil, err
	}

	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	stateless := errors.Is(err, errNoShipState)
	if err != nil && !stateless {
		return nil, err
	}

	// The check runs before any write: a git failure leaves no file and no entry.
	held := false
	var findings []any
	if !stateless {
		held, err = deferHoldsItem(st, workDir)
		if err != nil {
			return nil, err
		}
		findings, err = shipDeferredFindings(st)
		if err != nil {
			return nil, err
		}
	}

	at := now()
	timestamp := at.UTC().Format(time.RFC3339)
	var item shipDeferItem
	if held {
		item.held = true
	} else {
		item = shipDeferWriteItem(workDir, d, timestamp, at)
	}

	// The run entry is written after the item file, so it can carry the id of
	// the group that holds the text (the id of an older item for a repeat).
	rowNote := ""
	if !stateless {
		entry := d.runEntry()
		switch {
		case held:
			entry["itemHeld"] = true
			rowNote = shipDeferSetFixRow(st, entry, timestamp)
		case item.err == nil:
			entry["deferredId"] = item.created.GroupID
			rowNote = shipDeferSetFixRow(st, entry, timestamp)
		}
		st.Data["deferredFindings"] = append(findings, entry)
		if err := state.Write(st); err != nil {
			return nil, shipDeferStateWriteError(st.Path, item, err)
		}
	}

	out := shipDeferNarration(d, item, stateless)
	if rowNote != "" {
		out.Summary += " " + rowNote
		out.Next.Instruction += " " + rowNote
	}
	if !stateless && shipDetailLevel(in) == "full" {
		ts := pipeline.NewTimingsStore(root)
		out.Display = pipeline.StepProgressBlock(shipBuildStepRows(st.Data), ts)
	}
	return out, nil
}

// shipDeferItem is the result of the item write of one defer call.
type shipDeferItem struct {
	key      string        // the key of this call, also when the write failed
	created  items.Created // valid when err is nil
	warnings []string      // files that the list skipped, and truncated text
	err      error         // the error of the item store, or nil
	held     bool          // true when defer wrote no item file (see deferHoldsItem)
}

// shipDeferredFindings returns data.deferredFindings of st, or nil when the key is
// absent or null. Any other value that is not a list is a DataError: an append
// would drop the stored findings.
func shipDeferredFindings(st *state.State) ([]any, error) {
	raw := st.Data["deferredFindings"]
	if raw == nil {
		return nil, nil
	}
	findings, ok := raw.([]any)
	if !ok {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("defer: data.deferredFindings in %s is not a list, got %T — the ship state is damaged", st.Path, raw),
			Suggestion: "Set data.deferredFindings to [] in the state file named above, or remove the key, then call defer again. Nothing was written.",
		}
	}
	return findings, nil
}

// deferHoldsItem reports whether defer writes no item file. It is true when the
// pr step of the live run is completed and the worktree has no code change: the
// pull request is open, and no fix commit follows, so an item file would stay
// uncommitted. The check runs git status, read-only, and a code change is any
// output: a staged, changed, deleted or untracked file outside the data
// directory. The path filter is the one of commit-check, which also stages. A
// git failure is an InfraError, and the caller writes nothing then.
func deferHoldsItem(st *state.State, workDir string) (bool, error) {
	switch status := shipFindStepEntry(st.Data, "pr")["status"].(type) {
	case nil: // the run has no pr step, or the step did not begin
		return false, nil
	case string:
		if status != "completed" {
			return false, nil
		}
	default:
		return false, &mcpserver.DataError{
			Msg:        fmt.Sprintf("defer: step \"pr\" has a status that is not a string, got %T, in %s", status, st.Path),
			Suggestion: "Correct the status of the pr step in the state file named above (pending, in_progress, completed, skipped or failed), then call defer again. Nothing was written.",
		}
	}
	args := []string{"status", "--porcelain", "-z", "--untracked-files=all", "--", ".", paths.DataDirExcludePathspec}
	out, err := execx.Run("git", args, execx.Options{Dir: workDir, MaxBytes: gitQueryMaxBytes})
	if errors.Is(err, execx.ErrOutputCap) {
		return false, nil // a list over the cap is a code change
	}
	if err != nil {
		return false, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("defer: git %s: %s", strings.Join(args, " "), items.MaskLine(err.Error())),
			Suggestion: "Run git status in the worktree, correct the named cause, then call defer again.",
			Cause:      err,
		}
	}
	return out == "", nil
}

// shipDeferWriteItem writes the item file of d in workDir. The key is
// review-deferred-<timestamp>-<n> (items.CreateNumbered). A directory that
// cannot be listed counts as a failed write.
func shipDeferWriteItem(workDir string, d shipDeferInput, timestamp string, at time.Time) shipDeferItem {
	created, key, err := items.CreateNumbered(workDir, deferredItem(history.DeferredIssue{
		Key:         "review-deferred-" + timestamp,
		Created:     timestamp,
		Source:      d.source,
		Priority:    priorityFromSeverity(d.severity),
		Description: d.description,
		Severity:    d.severity,
		File:        d.file,
		Line:        d.line,
		Reason:      d.reason,
	}), at)
	return shipDeferItem{key: key, created: created, warnings: slices.Concat(created.Skipped, created.Warnings), err: err}
}

// shipDeferInput is the validated detail of a defer call.
type shipDeferInput struct {
	severity, file, title, reason, description, source string
	line                                               int // 0 when absent
	lineValue                                          any // nil when absent, else line
}

// runEntry returns the deferredFindings entry of d, without deferredId.
// description rides along so a later reader of the run-scoped entry (ship's
// harden step builds each finding's body from it) sees the deferring agent's
// reasoning, not just the title.
func (d shipDeferInput) runEntry() map[string]any {
	return map[string]any{
		"severity":    d.severity,
		"file":        d.file,
		"line":        d.lineValue,
		"title":       d.title,
		"reason":      d.reason,
		"description": d.description,
	}
}

// recoveryText is the description of the deferred_add call that replaces a failed
// item write. deferred_add has no field for the severity, the place and the
// reason, so the first line holds them.
func (d shipDeferInput) recoveryText() string {
	place := d.file
	if d.line > 0 {
		place = fmt.Sprintf("%s:%d", d.file, d.line)
	}
	text := fmt.Sprintf("%s [%s] %s — reason: %s.", place, d.severity, d.title, d.reason)
	if d.description != d.title {
		text += "\n" + d.description
	}
	return text
}

// shipDeferParse validates the detail of a defer call. Every error is a
// DomainError or the error of shipDetailString, and names the field to fix.
func shipDeferParse(detail map[string]any) (shipDeferInput, error) {
	var d shipDeferInput
	rawSeverity := detailStr(detail, "severity")
	d.file = detailStr(detail, "file")
	d.title = detailStr(detail, "title")
	if rawSeverity == "" || d.file == "" || d.title == "" {
		return d, &mcpserver.DomainError{
			Msg:        "defer: severity, file, and title are required",
			Suggestion: "Pass detail.severity, detail.file, and detail.title all as non-empty strings, then retry ship_state defer.",
		}
	}
	// severity must name one of the review severities: priorityFromSeverity
	// gives an unknown value the priority medium without a warning. The accepted set is dimensions.ValidSeverities
	// (the same vocabulary review findings are emitted with), not a literal
	// restated here; "info" is in it deliberately: the default
	// reviewThreshold is "info", so a default run defers nothing as
	// below-threshold, but a project on "low" defers exactly its info
	// findings. The normalized lowercase form is what both stores record.
	d.severity = strings.ToLower(strings.TrimSpace(rawSeverity))
	acceptedSeverities := strings.Join(dimensions.ValidSeverities, " | ")
	if !slices.Contains(dimensions.ValidSeverities, d.severity) {
		return d, &mcpserver.DomainError{
			Msg: fmt.Sprintf("defer: detail.severity %q is not a recognised review severity — accepted values are %s",
				rawSeverity, acceptedSeverities),
			Suggestion: "Pass detail.severity as one of " + acceptedSeverities +
				" (case-insensitive — the lowercase form is what gets recorded), then retry ship_state defer.",
		}
	}
	// reason is optional; when present it must be a string naming one of
	// the values history.ValidDeferredReason accepts. The set is defined
	// once, in internal/history, and is not restated here. The message
	// names the whole accepted set, so a caller reading only the error text
	// knows every value it may pass (mcp-error-actionable).
	accepted := strings.Join(history.DeferredReasons(), " | ")
	reasonSuggestion := "Pass detail.reason as one of " + accepted +
		", or omit it entirely to record " + history.ReasonBelowThreshold + ", then retry ship_state defer."
	reason, err := shipDetailString(detail, "defer", "reason", reasonSuggestion)
	if err != nil {
		return d, err
	}
	if reason != "" && !history.ValidDeferredReason(reason) {
		return d, &mcpserver.DomainError{
			Msg: fmt.Sprintf("defer: detail.reason %q is not a recognised deferral reason — accepted values are %s",
				reason, accepted),
			// Spelled out inline rather than reusing reasonSuggestion:
			// mcp-error-suggestion-coverage requires the Suggestion field
			// to carry its own literal text.
			Suggestion: "Pass detail.reason as one of " + accepted +
				", or omit it entirely to record " + history.ReasonBelowThreshold + ", then retry ship_state defer.",
		}
	}
	if reason == "" {
		// An omitted reason is the below-threshold case: the finding was
		// routed out of the fix loop by its severity, not by a judgment
		// call. Recording it explicitly keeps every deferred entry
		// attributable — no entry carries an empty reason.
		reason = history.ReasonBelowThreshold
	}
	d.reason = reason
	// description is optional and carries the deferring agent's own
	// reasoning (for needs-direction: the candidate approaches and the
	// trade-off). It falls back to the title, which is what every caller
	// that predates the field records today.
	d.description, err = shipDetailString(detail, "defer", "description",
		"Pass detail.description as a string carrying your reasoning for deferring, or omit it to default to detail.title, then retry ship_state defer.")
	if err != nil {
		return d, err
	}
	if d.description == "" {
		d.description = d.title
	}
	// line is optional. A present value that is not an integer is refused, so
	// the run entry and the item file always hold the same parsed value.
	if v, ok := detail["line"]; ok && v != nil {
		linePtr := detailIntPtr(detail, "line")
		if linePtr == nil {
			return d, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("defer: detail.line must be an integer, got %T", v),
				Suggestion: "Pass detail.line as a JSON number naming the line of the finding, or omit it entirely, then retry ship_state defer.",
			}
		}
		d.line = *linePtr
		d.lineValue = d.line
	}
	// source names the tool actually recording this deferral. It defaults to
	// the review-below-threshold value every caller used to get hardcoded,
	// but received-review (and any future caller) can name itself instead.
	d.source, err = shipDetailString(detail, "defer", "source",
		"Common values: \"review-below-threshold\" (the default) or \"received-review\".")
	if err != nil {
		return d, err
	}
	if d.source == "" {
		d.source = history.SourceReviewBelowThreshold
	}
	return d, nil
}

// shipDeferStateWriteError is the InfraError of a defer call whose ship state
// write failed with writeErr. item is the result of the item write before it.
func shipDeferStateWriteError(statePath string, item shipDeferItem, writeErr error) error {
	msg := fmt.Sprintf("write ship state to %s: %s", statePath, writeErr.Error())
	var written string
	id := item.created.GroupID
	switch {
	case item.held:
		written = " No item file was written, because the pull request is open and no code change follows. A retry gives the same result."
	case item.err != nil:
		// Both writes failed: name the item failure too, or a retry that fixes
		// only the state write fails again on it.
		msg += "; the item file was not written either: " + items.MaskLine(item.err.Error())
		written = " This call stored the finding nowhere. Before the retry: " + itemsRecovery(item.err)
	case item.created.New && item.created.Item.ID == id:
		written = fmt.Sprintf(" Deferred item %s is written. If you retry, call ship_state with action deferred_resolve and detail.id %s first: a retry adds a second item. Retry without it only when you accept the second item.", id, id)
	default:
		// A retry finds the text in the group and writes no file. A close of
		// the group here would also close the older finding.
		written = fmt.Sprintf(" Deferred item %s holds the text. Do not close it before the retry: a retry adds no second file.", id)
	}
	return &mcpserver.InfraError{
		Msg:        msg,
		Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state defer." + written,
		Cause:      writeErr,
	}
}

// shipDeferNarration returns the summary, the next instruction and the warnings
// of a defer call that stored its records, or that only the item write failed.
// stateless means that the branch has no ship state file.
func shipDeferNarration(d shipDeferInput, item shipDeferItem, stateless bool) ShipStepNarrationOut {
	title := items.MaskLine(d.title)
	out := ShipStepNarrationOut{Warnings: item.warnings}
	var next string
	id := item.created.GroupID
	switch {
	case item.held:
		out.ItemHeld = true
		out.Summary = fmt.Sprintf("Deferred finding recorded in the run state only: %s. No item file: the pull request is open and no fix commit follows.", title)
		next = "No item file written. The run report names this finding. Continue the step."
	case item.err != nil:
		var warning string
		warning, next = itemNotWritten(item.err, history.DeferredIssue{
			Key: item.key, Source: d.source, Priority: priorityFromSeverity(d.severity), Description: d.recoveryText(),
		}, !stateless)
		out.Warnings = append(out.Warnings, warning)
		if stateless {
			out.Summary = fmt.Sprintf("Deferred finding not stored: %s. Its item file was not written.", title)
		} else {
			out.Summary = fmt.Sprintf("Deferred finding recorded in the run state only: %s. Its item file was not written.", title)
		}
	case !item.created.New:
		out.Summary = fmt.Sprintf("Deferred item %s already holds this text. No item file written.", id)
		next = deferredNoNewTextNext
	case item.created.Item.ID != id:
		out.Summary = fmt.Sprintf("Deferred finding recorded: %s. Added to deferred item %s as a repeat. Written to %s.",
			title, id, itemRelPath(item.created.Item.ID))
		next = "Item file written. Continue the step."
	default:
		out.Summary = fmt.Sprintf("Deferred finding recorded: %s (id %s). Written to %s.", title, id, itemRelPath(id))
		next = "Item file written. Continue the step."
	}
	out.Next = &pipeline.NextAction{ID: deferredNextID, Instruction: next}
	return out
}

// shipDeferSetFixRow sets the fixProgress row that entry names to deferred
// (healingSetFixStatus, useOrigin false) and copies entry.deferredId onto it.
// The caller calls it only after a good item write. It never fails
// the defer call. It returns one of:
//   - "" when data.healing or data.healing.fixProgress is absent, when no row
//     matches, and when nothing changed;
//   - "Fix-progress row set to deferred (was X)." when the status of the row
//     changed from X;
//   - "Fix-progress row kept X and got the deferred id." when the status stays
//     (a failed row stays failed) and the row only received the deferredId;
//   - the healingRowWarning of a damaged data.healing (not an object, or a
//     fixProgress that is not a list). The row is not changed.
func shipDeferSetFixRow(st *state.State, entry map[string]any, timestamp string) string {
	healing, err := healingObject(st, "defer")
	if err != nil {
		return healingRowWarning(err, st.Path)
	}
	deferredID, _ := entry["deferredId"].(string)
	res, err := healingSetFixStatus(healing, healingFixUpdate{
		Rec: entry, Kind: "defer", Status: "deferred", Timestamp: timestamp, DeferredID: deferredID,
	}, st.Path)
	if err != nil {
		return healingRowWarning(err, st.Path)
	}
	switch {
	case !res.Changed:
		return ""
	case res.Kept:
		return fmt.Sprintf("Fix-progress row kept %s and got the deferred id.", res.Prior)
	}
	return fmt.Sprintf("Fix-progress row set to deferred (was %s).", res.Prior)
}

// healingRowWarning returns the warning of a fixProgress row update that
// failed with err: a damaged data.healing. The warning names the cause (the
// Msg of a *mcpserver.DataError, else the error text) and the state file, so
// the user can repair it. The call that carries the warning still succeeds.
func healingRowWarning(err error, path string) string {
	cause := err.Error()
	var de *mcpserver.DataError
	if errors.As(err, &de) {
		cause = de.Msg
	}
	cause = strings.TrimPrefix(cause, "healing_record: ")
	return fmt.Sprintf("Fix-progress row not updated: %s. Tell the user to repair the ship state file %s (set the damaged key to {} or [], or remove it).", cause, path)
}

// ---------------------------------------------------------------------------
// Action: healing_record
// ---------------------------------------------------------------------------

// healingOriginLocal is the origin of a finding of the local review. It is
// the one copy of this string in Go code: healingOrigins, the review ledger
// and the dashboard use it.
const healingOriginLocal = "local-review"

// healingKinds, healingOrigins and healingPhases are the accepted values for
// healing_record's detail.kind, detail.origin (kinds "fixed" and
// "fix-progress") and detail.phase (kind "hardened"). ship-state.schema.json
// carries the same sets.
var (
	healingKinds   = []string{"review-total", "fixed", "hardened", "fix-progress"}
	healingOrigins = []string{healingOriginLocal, "pr-comment"}
	healingPhases  = []string{healingPhaseStarted, healingPhaseDone}
)

// The phases of a hardened record: a harden run writes a started record,
// then a done record that replaces it.
const (
	healingPhaseStarted = "started"
	healingPhaseDone    = "done"
)

// healingFixStatuses is the one list of fix statuses that a fix-progress
// record takes (detail.status). healingFixFinal holds the statuses that end
// the fix of one finding. ship-state.schema.json carries the same status set.
var (
	healingFixStatuses = []string{"queued", "fixing", "fixed", "failed", "deferred"}
	healingFixFinal    = []string{"fixed", "failed", "deferred"}
)

// healingFixProgressMax is the most records data.healing.fixProgress holds
// for one run. A fix-progress call for a new key past it is rejected.
const healingFixProgressMax = 200

// healingPatchMaxBytes is the byte limit of applied[].patch. A longer
// patch is cut on a UTF-8 boundary and marked patchCut. No setting changes it.
const healingPatchMaxBytes = 1536

// healingHeldMax is the most entries detail.held holds for one record. A
// longer list is a DomainError and the call writes nothing.
const healingHeldMax = 100

// healingAppliedMax is the most entries detail.applied holds for one record.
// A longer list is a DomainError and the call writes nothing.
const healingAppliedMax = 100

// healingRationaleMaxRunes is the rune limit of applied[].rationale. A longer
// rationale is a DomainError and the call writes nothing. The limit counts
// runes, as JSON Schema maxLength does.
const healingRationaleMaxRunes = 600

// The reasons a held[] entry may carry: how harden left the proposal for a
// person.
const (
	healingHeldPendingStored = "pending-stored" // stored as a deferred item, deferredId required
	// healingHeldPendingNotStored covers two causes: the deferred_add call
	// failed, or the id check of its result failed. Both leave the proposal
	// with no deferred item, and the recovery is the same.
	healingHeldPendingNotStored = "pending-not-stored"
	healingHeldNotProcessed     = "not-processed" // harden stopped before this proposal
)

// healingEntryFields are the string fields that every applied[] and held[]
// entry needs.
var healingEntryFields = []string{"surface", "action", "targetFile"}

// healingHeldReasons is the set of held[].reason values. ship-state.schema.json
// carries the same set.
var healingHeldReasons = []string{healingHeldPendingStored, healingHeldPendingNotStored, healingHeldNotProcessed}

// healingPatchCutWarning returns the warning of a hardened call that stored
// a record with a cut patch, or "" when no patch of d (the incoming detail,
// already validated) is over healingPatchMaxBytes. It names each cut entry
// and the received length.
func healingPatchCutWarning(d map[string]any) string {
	items, _ := d["applied"].([]any)
	var cuts []string
	for i, item := range items {
		m, _ := item.(map[string]any)
		if p, _ := m["patch"].(string); len(p) > healingPatchMaxBytes {
			cuts = append(cuts, fmt.Sprintf("applied[%d].patch (%d bytes)", i, len(p)))
		}
	}
	if len(cuts) == 0 {
		return ""
	}
	return fmt.Sprintf("Patch cut to %d bytes and marked patchCut: %s.", healingPatchMaxBytes, strings.Join(cuts, ", "))
}

// healingCutPatch cuts s to at most healingPatchMaxBytes bytes on a UTF-8
// boundary. cut is true when s was longer than the limit.
func healingCutPatch(s string) (out string, cut bool) {
	if len(s) <= healingPatchMaxBytes {
		return s, false
	}
	return strings.ToValidUTF8(s[:healingPatchMaxBytes], ""), true
}

// Narrations returned by healing_record. Callers and tests match on them.
const (
	healingNarrRecorded  = "recorded"
	healingNarrReplaced  = "replaced started record"
	healingNarrDuplicate = "already recorded — no change"
	// healingNarrRowFixed is the narration of a repeat fixed call that still
	// set its fixProgress row to fixed.
	healingNarrRowFixed  = "fix-progress row set to fixed"
	healingNarrNoLiveRun = "no live ship run on this branch — healing not recorded"
	// healingNarrKept starts the narration of a fix-progress call that keeps
	// the stored status: "kept " + the stored status, for example "kept failed".
	healingNarrKept = "kept "
)

// healingFixNextID is the next.id of every fix-progress response and of
// every fixed response.
const healingFixNextID = "continue-fix-pass"

// healingReviewTotalNextID and healingHardenedNextID are the next.id of a
// review-total and a hardened response.
const (
	healingReviewTotalNextID = "continue-after-review-total"
	healingHardenedNextID    = "continue-harden"
)

// healingSurfaceIDs returns the ids of hardensurfaces.List(), the only
// values an applied[].surface may take.
func healingSurfaceIDs() []string {
	surfaces := hardensurfaces.List()
	ids := make([]string, 0, len(surfaces))
	for _, s := range surfaces {
		ids = append(ids, s.ID)
	}
	return ids
}

// healingRequiredString reads a required string field out of d. A missing,
// null or empty value and a wrong-typed value are both rejected, and the
// error names the field.
func healingRequiredString(d map[string]any, field, kind string) (string, error) {
	v, ok := d[field]
	if !ok || v == nil {
		return "", &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s is required for kind %q", field, kind),
			Suggestion: fmt.Sprintf("Pass detail.%s as a non-empty string — kind %q needs it — then retry ship_state healing_record.",
				field, kind),
		}
	}
	s, isStr := v.(string)
	if !isStr || strings.TrimSpace(s) == "" {
		return "", &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s must be a non-empty string, got %T %v", field, v, v),
			Suggestion: fmt.Sprintf("Pass detail.%s as a non-empty JSON string — kind %q needs it — then retry ship_state healing_record.",
				field, kind),
		}
	}
	return s, nil
}

// healingNonNegInt reads a required non-negative integer field out of d.
// JSON numbers arrive as float64, so a fractional value is rejected here
// rather than truncated the way detailIntPtr would. A bare int is accepted
// for in-process callers.
func healingNonNegInt(d map[string]any, field, kind string) (int, error) {
	v, ok := d[field]
	if !ok || v == nil {
		return 0, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s is required for kind %q", field, kind),
			Suggestion: fmt.Sprintf("Pass detail.%s as a non-negative JSON integer — kind %q needs it — then retry ship_state healing_record.",
				field, kind),
		}
	}
	n, isInt := healingInt(v)
	if !isInt || n < 0 {
		return 0, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s must be a non-negative integer, got %T %v", field, v, v),
			Suggestion: fmt.Sprintf("Pass detail.%s as a whole number of 0 or more (for example 0 or 14), then retry ship_state healing_record.",
				field),
		}
	}
	return n, nil
}

// healingInt converts a decoded JSON number (float64) or a Go int to an int.
// It reports false for any other type and for a float64 with a fraction.
func healingInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}

// healingLineKey returns a stored or incoming line value in a form that
// compares equal across a JSON round trip: nil when absent, else the int.
func healingLineKey(v any) any {
	if n, ok := healingInt(v); ok {
		return n
	}
	return nil
}

// shipStateHealingRecord records one self-healing change in the live ship
// run's data.healing. Four kinds exist:
//
//   - review-total sets data.healing.reviewTotal, replacing any earlier value.
//   - fixed appends to data.healing.fixed; a record with the same
//     (origin, file, line, title) is a duplicate and is not written again.
//     It also sets the matching data.healing.fixProgress row to fixed
//     (healingSetFixStatus), also on a duplicate. A fixProgress value that
//     is not a list does not fail the call: the fixed record is written and
//     the response carries a warning (healingApplyFixed).
//     With detail.deferredId it first deletes the item files of that id in
//     workDir (an item with no file counts as resolved), then sets
//     fixedInRun:true on the deferredFindings entries with that deferredId
//     (healingCloseDeferred). A failed delete gives a warning and no error.
//   - hardened upserts data.healing.hardened by trigger: a "done" record
//     replaces a "started" one in place, and every other repeat is a
//     duplicate. Triggers match as hardenTriggerMatches says: equal, or a
//     recorded key of at least hardenTriggerMinPrefixLen runes that is a prefix of the other.
//   - fix-progress upserts data.healing.fixProgress on (origin, file, line,
//     title): see healingUpsertFix. It never touches data.healing.fixed.
//
// Input is validated before the state lookup, so a bad call fails even when
// no run is live. With no ship state for the branch, or a state stamped
// pipelineCompletedAt, the call succeeds and writes nothing, so standalone
// /harden and /received-review keep working outside /ship. A data.healing
// that is not an object, or a fixed, hardened or fixProgress value in it that
// is not a list, is a DataError (healingObject, healingList): the call
// writes nothing. The one exception is the fixProgress value of a fixed call
// (see above).
func shipStateHealingRecord(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	kinds := strings.Join(healingKinds, " | ")
	kind, err := shipDetailString(in.Detail, "healing_record", "kind",
		"Accepted kinds: "+kinds+".")
	if err != nil {
		return nil, err
	}
	if kind == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "healing_record: detail.kind is required — accepted values are " + kinds,
			Suggestion: "Pass detail.kind as one of " + kinds + " with that kind's fields, then retry ship_state healing_record.",
		}
	}
	if !slices.Contains(healingKinds, kind) {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.kind %q is not a recognised healing kind — accepted values are %s", kind, kinds),
			Suggestion: "Pass detail.kind as one of " + kinds + " with that kind's fields, then retry ship_state healing_record.",
		}
	}

	timestamp := now().UTC().Format(time.RFC3339)
	var record map[string]any
	switch kind {
	case "review-total":
		record, err = healingReviewTotal(in.Detail, timestamp)
	case "fixed":
		record, err = healingFixed(in.Detail, timestamp)
	case "hardened":
		record, err = healingHardened(in.Detail, timestamp)
	case "fix-progress":
		record, err = healingFixProgress(in.Detail, timestamp)
	}
	if err != nil {
		return nil, err
	}

	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if errors.Is(err, errNoShipState) {
		return healingNoLiveRun(kind, record), nil
	}
	if err != nil {
		return nil, err
	}
	if completedAt, _ := st.Data["pipelineCompletedAt"].(string); completedAt != "" {
		return healingNoLiveRun(kind, record), nil
	}

	// deferredID is read from the validated incoming record: healingApply may
	// return the stored entry of a duplicate instead, which can lack it.
	deferredID, _ := record["deferredId"].(string)
	healing, err := healingObject(st, kind)
	if err != nil {
		return nil, err
	}
	res, err := healingApply(healing, kind, record, timestamp, st.Path)
	if err != nil {
		return nil, err
	}
	if kind == "hardened" && res.Changed {
		res.Warning = healingPatchCutWarning(in.Detail)
	}
	changed := res.Changed
	var deferred healingDeferredResult
	if deferredID != "" {
		// The item files go before the state write, so a failed state write
		// leaves the item closed and the flag unset: a retry finds no file
		// (no-op) and sets the flag.
		deferred, err = healingCloseDeferred(workDir, st, deferredID)
		if err != nil {
			return nil, err
		}
		changed = changed || deferred.FlagChanged
	}
	if !changed {
		return healingWithDeferred(healingNarration(kind, res, false), deferredID, deferred), nil
	}
	st.Data["healing"] = healing
	if err := state.Write(st); err != nil {
		resolved := ""
		switch {
		case deferredID == "":
		case deferred.Warning != "":
			resolved = " " + deferred.Warning + " The retry tries the delete again and sets fixedInRun."
		default:
			resolved = fmt.Sprintf(" The item files of deferred item %s are deleted already; the retry finds it resolved and sets fixedInRun.", deferredID)
		}
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state healing_record." + resolved,
			Cause:      err,
		}
	}
	return healingWithDeferred(healingNarration(kind, res, true), deferredID, deferred), nil
}

// healingNoLiveRun builds the response of a call with no live ship run: the
// call records nothing. A fixed record with a deferredId also gets a next
// that says the deferred item stays open, so the caller does not take the fix
// as a resolved item.
func healingNoLiveRun(kind string, record map[string]any) ShipHealingRecordOut {
	out := healingNarration(kind, healingApplyResult{Narration: healingNarrNoLiveRun, Record: record}, false)
	if id, _ := record["deferredId"].(string); id != "" {
		out.Next = &pipeline.NextAction{
			ID: healingFixNextID,
			Instruction: fmt.Sprintf("No live ship run, so deferred item %s is not resolved and stays open. Resolve it with ship_state deferred_resolve when the fix is verified. Continue the fix pass.",
				id),
		}
	}
	return out
}

// healingDeferredResult is the outcome of healingCloseDeferred.
type healingDeferredResult struct {
	// AlreadyResolved is true when the item had no file before this call.
	AlreadyResolved bool
	// FlagChanged is true when at least one run entry had no fixedInRun:true
	// before this call.
	FlagChanged bool
	// Warning names the cause when the item files could not be deleted. The
	// item is still open then. It is empty after a good delete.
	Warning string
}

// healingCloseDeferred handles the deferredId of a fixed record on the live
// run st. It finds every deferredFindings entry with that deferredId, deletes
// the item files of that id in workDir, and then sets fixedInRun:true on each
// entry in memory (the caller writes st). An id with no file counts as resolved
// before this call; so does an id of an older plugin version, which names no
// item file. A failed delete sets Warning and not an error, and the entries
// still get the flag: the fix is done, and only the item stays open.
//
// An id that no entry carries is a DomainError. A deferredFindings key that is
// not a list is a DataError that names st.Path. On any error no entry and no
// file is changed.
func healingCloseDeferred(workDir string, st *state.State, id string) (healingDeferredResult, error) {
	var out healingDeferredResult
	findings, isList := st.Data["deferredFindings"].([]any)
	if raw, present := st.Data["deferredFindings"]; present && raw != nil && !isList {
		return out, &mcpserver.DataError{
			Msg: fmt.Sprintf("healing_record: data.deferredFindings in %s is not a list — the ship state is damaged", st.Path),
			Suggestion: fmt.Sprintf("Do not retry with detail.deferredId. Call healing_record again without it, and resolve the item with ship_state deferred_resolve. Tell the user to repair the ship state file %s: set data.deferredFindings to a list or remove the key.",
				st.Path),
		}
	}
	var entries []map[string]any
	for _, f := range findings {
		if m, ok := f.(map[string]any); ok && m["deferredId"] == id {
			entries = append(entries, m)
		}
	}
	if len(entries) == 0 {
		return out, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: deferredId %q is not in deferredFindings of the ship state %s", id, st.Path),
			Suggestion: "Pass a deferredId from ship_state read deferredFindings, or omit detail.deferredId to record the fix without resolving a deferred item.",
		}
	}

	resolved, err := resolveDeferredItem(workDir, id)
	switch {
	case errors.Is(err, errUnknownDeferredKey):
		out.AlreadyResolved = true
	case err != nil:
		out.Warning = fmt.Sprintf("Deferred item %s is still open: %s.", id, strings.TrimRight(err.Error(), "."))
	default:
		out.AlreadyResolved = resolved.AlreadyClosed
	}
	for _, m := range entries {
		if m["fixedInRun"] != true {
			m["fixedInRun"] = true
			out.FlagChanged = true
		}
	}
	return out, nil
}

// healingWithDeferred adds the deferredId outcome to out, the response of a
// fixed record on a live run. With no deferredId out is returned unchanged.
// Otherwise out echoes the id and fixedInRun:true, and next names the deferred
// item and whether this call resolved it or found it resolved. When the delete
// failed, next names the deferred_resolve call that closes the item, and the
// cause goes to warnings.
func healingWithDeferred(out ShipHealingRecordOut, deferredID string, res healingDeferredResult) ShipHealingRecordOut {
	if deferredID == "" {
		return out
	}
	out.DeferredID = deferredID
	out.FixedInRun = true
	var instruction string
	switch {
	case res.Warning != "":
		instruction = fmt.Sprintf("Call ship_state with action deferred_resolve and detail.id %s. Continue the fix pass.", deferredID)
	case res.AlreadyResolved:
		instruction = fmt.Sprintf("deferred item %s was already resolved. Continue the fix pass.", deferredID)
	default:
		instruction = fmt.Sprintf("deferred item %s resolved. Continue the fix pass.", deferredID)
	}
	for _, w := range out.Warnings {
		instruction += " " + w
	}
	if res.Warning != "" {
		out.Warnings = append(out.Warnings, res.Warning)
	}
	out.Next = &pipeline.NextAction{ID: healingFixNextID, Instruction: instruction}
	return out
}

// healingObject returns data.healing of st, or a new empty object when the
// key is absent or null. A value that is not an object is a DataError: the
// ship state is damaged, and resetting it would drop its records.
func healingObject(st *state.State, kind string) (map[string]any, error) {
	raw, ok := st.Data["healing"]
	if !ok || raw == nil {
		return map[string]any{}, nil
	}
	healing, isObj := raw.(map[string]any)
	if !isObj {
		return nil, &mcpserver.DataError{
			Msg: fmt.Sprintf("healing_record: data.healing in %s is not an object — the ship state is damaged", st.Path),
			Suggestion: fmt.Sprintf("Do not retry. Continue without more %s calls in this run. Tell the user to repair the ship state file %s: set data.healing to {} or remove the key.",
				kind, st.Path),
		}
	}
	return healing, nil
}

// healingList returns the list data.healing[key], or nil when the key is
// absent. A present value that is not a list, null included, is a
// DataError: the ship state is damaged, and resetting it would drop its
// records.
func healingList(healing map[string]any, key, kind, path string) ([]any, error) {
	raw, ok := healing[key]
	if !ok {
		return nil, nil
	}
	list, isList := raw.([]any)
	if !isList {
		return nil, &mcpserver.DataError{
			Msg: fmt.Sprintf("healing_record: data.healing.%s in %s is not a list — the ship state is damaged", key, path),
			Suggestion: fmt.Sprintf("Do not retry. Continue without more %s calls in this run. Tell the user to repair the ship state file %s: set data.healing.%s to [] or remove the key.",
				kind, path, key),
		}
	}
	return list, nil
}

// healingApplyResult is what healingApply returns.
type healingApplyResult struct {
	// Narration is the summary text: healingNarrRecorded, healingNarrDuplicate,
	// healingNarrReplaced, healingNarrRowFixed or healingNarrKept+status.
	Narration string
	// Record is the record as it is stored after the call. When nothing
	// changed it is the stored entry that made the call a no-op.
	Record map[string]any
	// Changed is true when healing changed in memory.
	Changed bool
	// FixRow is set when a fixed call changed the status of a fixProgress row.
	FixRow *ShipHealingFixRowOut
	// Warning is set when a fixed call could not update fixProgress
	// (healingRowWarning; the fixed record is still written), or when a
	// hardened call stored a cut patch (healingPatchCutWarning).
	Warning string
}

// healingApply applies the validated record of kind to healing in place.
// timestamp is the time of the call; path names the ship state file in a
// DataError. Kind fixed is healingApplyFixed and kind fix-progress is
// healingApplyFixProgress.
func healingApply(healing map[string]any, kind string, record map[string]any, timestamp, path string) (healingApplyResult, error) {
	switch kind {
	case "review-total":
		healing["reviewTotal"] = record
	case "fixed":
		return healingApplyFixed(healing, record, timestamp, path)
	case "hardened":
		hardened, err := healingList(healing, "hardened", kind, path)
		if err != nil {
			return healingApplyResult{}, err
		}
		hardened, narration, stored, changed := healingUpsertHardened(hardened, record)
		if changed {
			healing["hardened"] = hardened
		}
		return healingApplyResult{Narration: narration, Record: stored, Changed: changed}, nil
	case "fix-progress":
		return healingApplyFixProgress(healing, record, path)
	}
	return healingApplyResult{Narration: healingNarrRecorded, Record: record, Changed: true}, nil
}

// healingApplyFixed appends record to data.healing.fixed, unless a record
// with the same (origin, file, line, title) is stored (a duplicate). In both
// cases it sets the matching fixProgress row to fixed (healingSetFixStatus,
// useOrigin true). Outcomes:
//   - new record: narration recorded, Record is record, Changed true;
//   - duplicate that changed the row: narration healingNarrRowFixed, Record
//     is the stored fixed entry (its recordedAt stays), Changed true;
//   - duplicate with no row change: narration healingNarrDuplicate, Record
//     is the stored entry, Changed false.
//
// FixRow reports a row whose status changed. A fixProgress value that is not
// a list does not fail the call: the row is not changed and Warning is set.
// A fixed value that is not a list is a DataError.
func healingApplyFixed(healing, record map[string]any, timestamp, path string) (healingApplyResult, error) {
	fixed, err := healingList(healing, "fixed", "fixed", path)
	if err != nil {
		return healingApplyResult{}, err
	}
	var res healingApplyResult
	row, err := healingSetFixStatus(healing, healingFixUpdate{
		Rec: record, UseOrigin: true, Kind: "fixed", Status: "fixed", Timestamp: timestamp,
	}, path)
	if err != nil {
		res.Warning = healingRowWarning(err, path)
	}
	if row.Changed {
		res.FixRow = &ShipHealingFixRowOut{Status: "fixed", Prior: row.Prior, UpdatedAt: timestamp}
	}
	if stored := healingFindFinding(fixed, record); stored != nil {
		res.Record = stored
		res.Changed = row.Changed
		res.Narration = healingNarrDuplicate
		if row.Changed {
			res.Narration = healingNarrRowFixed
		}
		return res, nil
	}
	healing["fixed"] = append(fixed, record)
	res.Narration, res.Record, res.Changed = healingNarrRecorded, record, true
	return res, nil
}

// healingApplyFixProgress upserts record into data.healing.fixProgress
// (healingUpsertFix) and returns what healingApply returns.
func healingApplyFixProgress(healing, record map[string]any, path string) (healingApplyResult, error) {
	progress, err := healingList(healing, "fixProgress", "fix-progress", path)
	if err != nil {
		return healingApplyResult{}, err
	}
	progress, narration, stored, changed, err := healingUpsertFix(progress, record)
	if err != nil {
		return healingApplyResult{}, err
	}
	if changed {
		healing["fixProgress"] = progress
	}
	return healingApplyResult{Narration: narration, Record: stored, Changed: changed}, nil
}

// ShipHealingRecordOut is the response of a healing_record call. Record is
// the record as it is stored after the call, so a caller can match it
// against a later read's data.healing. Its fields depend on the kind:
// review-total, fixed and hardened records carry recordedAt; a fix-progress
// record carries status, firstAt and updatedAt instead. When the call adds
// no record (a duplicate, or a fix-progress call that keeps the stored
// status), Record is the stored entry, not the incoming one; a repeat fixed
// call that only sets its fixProgress row also echoes the stored fixed entry.
// With no live run nothing is stored, and Record is the validated incoming
// record.
// Written is true only when this call changed the state file. Next is set
// for every kind (healingNarration). With a deferredId,
// healingWithDeferred or healingNoLiveRun sets the next of kind fixed.
// DeferredID and FixedInRun are set only for kind fixed with a deferredId on
// a live run: they echo the deferred item that the call resolved (or found
// resolved) and the fixedInRun flag that its run entries carry.
// FixRow is set only for kind fixed when the call changed the status of a
// data.healing.fixProgress row. Warnings is set for kind fixed when
// data.healing.fixProgress is not a list (the fixed record is still
// written), and for kind hardened when the call stored a record with a cut
// patch (healingPatchCutWarning).
type ShipHealingRecordOut struct {
	pipeline.Narration
	Kind       string                `json:"kind"`
	Written    bool                  `json:"written"`
	Record     map[string]any        `json:"record"`
	DeferredID string                `json:"deferredId,omitempty"`
	FixedInRun bool                  `json:"fixedInRun,omitempty"`
	FixRow     *ShipHealingFixRowOut `json:"fixRow,omitempty"`
	Warnings   []string              `json:"warnings,omitempty"`
}

// ShipHealingFixRowOut is the data.healing.fixProgress row change of a fixed
// call: the new status, the status before the call, and the updatedAt that
// the call wrote.
type ShipHealingFixRowOut struct {
	Status    string `json:"status"`
	Prior     string `json:"prior"`
	UpdatedAt string `json:"updatedAt"`
}

// healingNarration builds the response for a healing_record call from the
// healingApply result res. Every kind sets next. The instruction tells the
// calling step how to go on. A warning of res goes to the summary, to next and
// to Warnings.
func healingNarration(kind string, res healingApplyResult, written bool) ShipHealingRecordOut {
	out := ShipHealingRecordOut{
		Narration: pipeline.Narration{
			Summary: fmt.Sprintf("healing_record %s: %s", kind, res.Narration),
		},
		Kind:    kind,
		Written: written,
		Record:  res.Record,
		FixRow:  res.FixRow,
	}
	switch kind {
	case "fix-progress":
		out.Next = &pipeline.NextAction{ID: healingFixNextID, Instruction: healingFixNextInstruction(res.Narration)}
	case "fixed":
		out.Next = &pipeline.NextAction{ID: healingFixNextID, Instruction: healingFixedNextInstruction(res.Narration, res.FixRow)}
	case "review-total":
		out.Next = &pipeline.NextAction{ID: healingReviewTotalNextID, Instruction: healingReviewTotalNextInstruction(res.Narration)}
	case "hardened":
		phase, _ := res.Record["phase"].(string)
		out.Next = &pipeline.NextAction{ID: healingHardenedNextID, Instruction: healingHardenedNextInstruction(res.Narration, phase)}
	}
	if res.Warning != "" {
		out.Warnings = []string{res.Warning}
		out.Summary += ". " + res.Warning
		out.Next.Instruction += " " + res.Warning
	}
	return out
}

// healingFixNextInstruction returns the next.instruction of a fix-progress
// response for its narration.
func healingFixNextInstruction(narration string) string {
	switch narration {
	case healingNarrNoLiveRun:
		return "No live ship run, so the status is not stored. Continue without fix-progress calls."
	case healingNarrDuplicate:
		return "No change needed. Continue the fix pass."
	}
	if kept, ok := strings.CutPrefix(narration, healingNarrKept); ok {
		return "The fix keeps status " + kept + ". Continue the fix pass."
	}
	return "Status stored. Continue the fix pass."
}

// healingFixedNextInstruction returns the next.instruction of a fixed
// response for its narration and the row change row (nil when no row
// changed). healingWithDeferred and healingNoLiveRun still replace it when
// the call carries a deferredId.
func healingFixedNextInstruction(narration string, row *ShipHealingFixRowOut) string {
	rowNote := ""
	if row != nil {
		rowNote = fmt.Sprintf(" Fix-progress row set to fixed (was %s).", row.Prior)
	}
	switch narration {
	case healingNarrNoLiveRun:
		return "No live ship run, so the fix is not stored. Continue the fix pass."
	case healingNarrDuplicate:
		return "Fix already recorded. Continue the fix pass."
	case healingNarrRowFixed:
		return "Fix already recorded." + rowNote + " Continue the fix pass."
	}
	return "Fix recorded." + rowNote + " Continue the fix pass."
}

// healingReviewTotalNextInstruction returns the next.instruction of a
// review-total response for its narration.
func healingReviewTotalNextInstruction(narration string) string {
	if narration == healingNarrNoLiveRun {
		return "No live ship run, so the review total is not stored. Run the per-finding review routing."
	}
	return "Review total stored. Run the per-finding review routing."
}

// healingHardenedDoneNext is the end of the next.instruction of a "done"
// record. It follows the held exit table and "End of Step 5" of the harden
// skill: the record ends Step 5, not the harden run.
const healingHardenedDoneNext = "The harden record is final. Go to the step that the held exit table names for this exit: Step 6 when the classification is plugin-defect (Step 4 route (a)), else Step 7. After a halt or a cancel, stop."

// healingHardenedNextInstruction returns the next.instruction of a
// hardened response for its narration and the phase of its record. A
// "started" record asks for the "done" record; a "done" record ends Step 5
// of the harden run (healingHardenedDoneNext).
func healingHardenedNextInstruction(narration, phase string) string {
	stored := "Harden record stored."
	switch narration {
	case healingNarrNoLiveRun:
		stored = "No live ship run, so the harden record is not stored."
	case healingNarrDuplicate:
		stored = "Harden record already stored."
	}
	if phase == healingPhaseDone {
		return stored + " " + healingHardenedDoneNext
	}
	return stored + " Continue the harden run. When it ends, record phase done with the same trigger."
}

// healingReviewTotal validates a review-total record and returns it as it
// is persisted.
func healingReviewTotal(d map[string]any, timestamp string) (map[string]any, error) {
	total, err := healingNonNegInt(d, "total", "review-total")
	if err != nil {
		return nil, err
	}
	dims, err := healingNonNegInt(d, "dimensions", "review-total")
	if err != nil {
		return nil, err
	}
	return map[string]any{"total": total, "dimensions": dims, "recordedAt": timestamp}, nil
}

// healingFixed validates a fixed record and returns it as it is persisted.
// severity is lowercased, as defer does. A non-empty detail.deferredId is
// stored on the record as deferredId (see healingDeferredID).
func healingFixed(d map[string]any, timestamp string) (map[string]any, error) {
	record, err := healingFinding(d, "fixed")
	if err != nil {
		return nil, err
	}
	deferredID, err := healingDeferredID(d)
	if err != nil {
		return nil, err
	}
	if deferredID != "" {
		record["deferredId"] = deferredID
	}
	record["recordedAt"] = timestamp
	return record, nil
}

// healingDeferredID reads the optional detail.deferredId of a fixed record:
// the id of the deferred item, and of the deferredFindings entry, that
// the fix resolves. An absent, null or blank value means none. A value that
// is not a string is a DomainError.
func healingDeferredID(d map[string]any) (string, error) {
	v, ok := d["deferredId"]
	if !ok || v == nil {
		return "", nil
	}
	s, isStr := v.(string)
	if !isStr {
		return "", &mcpserver.DomainError{
			Msg:        "healing_record: detail.deferredId must be a string",
			Suggestion: "pass the deferredId string from the finding's **Deferred-id:** line, or omit it",
		}
	}
	return strings.TrimSpace(s), nil
}

// healingFixProgress validates a fix-progress record and returns it as it is
// persisted for a new key: firstAt and updatedAt both hold timestamp. It
// takes the finding fields of kind "fixed" plus detail.status.
func healingFixProgress(d map[string]any, timestamp string) (map[string]any, error) {
	record, err := healingFinding(d, "fix-progress")
	if err != nil {
		return nil, err
	}
	status, _ := d["status"].(string)
	if !slices.Contains(healingFixStatuses, status) {
		accepted := strings.Join(healingFixStatuses, " | ")
		msg := `healing_record: detail.status is required for kind "fix-progress" — accepted values are ` + accepted
		if v, ok := d["status"]; ok && v != nil {
			msg = fmt.Sprintf("healing_record: detail.status %#v is not a recognised fix status — accepted values are %s", v, accepted)
		}
		return nil, &mcpserver.DomainError{
			Msg:        msg,
			Suggestion: "Pass detail.status as one of " + strings.Join(healingFixStatuses, ", ") + ", then retry ship_state healing_record.",
		}
	}
	record["status"] = status
	record["firstAt"] = timestamp
	record["updatedAt"] = timestamp
	return record, nil
}

// healingFinding validates the finding fields that kinds "fixed" and
// "fix-progress" share (origin, severity, file, line, title) and returns
// them as a record. severity is lowercased, as defer does; an absent line is
// stored as null, and a present line must be >= 1.
func healingFinding(d map[string]any, kind string) (map[string]any, error) {
	origin, err := healingRequiredString(d, "origin", kind)
	if err != nil {
		return nil, err
	}
	origins := strings.Join(healingOrigins, " | ")
	if !slices.Contains(healingOrigins, origin) {
		return nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.origin %q is not a recognised finding origin — accepted values are %s",
				origin, origins),
			Suggestion: "Pass detail.origin as one of " + origins +
				" (local-review for a finding from the local review, pr-comment for one from a PR comment), then retry ship_state healing_record.",
		}
	}
	rawSeverity, err := healingRequiredString(d, "severity", kind)
	if err != nil {
		return nil, err
	}
	severity := strings.ToLower(strings.TrimSpace(rawSeverity))
	severities := strings.Join(dimensions.ValidSeverities, " | ")
	if !slices.Contains(dimensions.ValidSeverities, severity) {
		return nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.severity %q is not a recognised review severity — accepted values are %s",
				rawSeverity, severities),
			Suggestion: "Pass detail.severity as one of " + severities +
				" (case-insensitive — the lowercase form is what gets recorded), then retry ship_state healing_record.",
		}
	}
	file, err := healingRequiredString(d, "file", kind)
	if err != nil {
		return nil, err
	}
	title, err := healingRequiredString(d, "title", kind)
	if err != nil {
		return nil, err
	}
	var line any
	if v, ok := d["line"]; ok && v != nil {
		n, isInt := healingInt(v)
		if !isInt {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("healing_record: detail.line must be an integer, got %T %v", v, v),
				Suggestion: "Pass detail.line as a JSON integer naming the line of the finding, or omit it entirely, then retry ship_state healing_record.",
			}
		}
		if n < 1 {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("healing_record: detail.line must be >= 1, got %d", n),
				Suggestion: "Pass detail.line as the 1-based line of the finding, or omit it when the finding has no line, then retry ship_state healing_record.",
			}
		}
		line = n
	}
	return map[string]any{
		"origin":   origin,
		"severity": severity,
		"file":     file,
		"line":     line,
		"title":    title,
	}, nil
}

// healingHardened validates a hardened record and returns it as it is
// persisted. An empty applied list is valid: harden ran and changed nothing.
func healingHardened(d map[string]any, timestamp string) (map[string]any, error) {
	phase, err := healingRequiredString(d, "phase", "hardened")
	if err != nil {
		return nil, err
	}
	phases := strings.Join(healingPhases, " | ")
	if !slices.Contains(healingPhases, phase) {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.phase %q is not a recognised harden phase — accepted values are %s", phase, phases),
			Suggestion: "Pass detail.phase as one of " + phases + " (started before harden writes, done after), then retry ship_state healing_record.",
		}
	}
	trigger, err := healingRequiredString(d, "trigger", "hardened")
	if err != nil {
		return nil, err
	}
	classification, err := healingRequiredString(d, "classification", "hardened")
	if err != nil {
		return nil, err
	}
	surfaceIDs := healingSurfaceIDs()
	applied, err := healingApplied(d, surfaceIDs)
	if err != nil {
		return nil, err
	}
	skipped, err := healingNonNegInt(d, "skipped", "hardened")
	if err != nil {
		return nil, err
	}
	held, hasHeld, err := healingHeld(d, surfaceIDs)
	if err != nil {
		return nil, err
	}
	rec := map[string]any{
		"phase":          phase,
		"trigger":        trigger,
		"classification": classification,
		"applied":        applied,
		"skipped":        skipped,
		"recordedAt":     timestamp,
	}
	if hasHeld {
		rec["held"] = held
	}
	return rec, nil
}

// healingAppliedShape and healingHeldShape name the entry shape of
// detail.applied and detail.held in DomainError suggestions.
const (
	healingAppliedShape = "{surface, action, targetFile, rationale?, patch?}"
	healingHeldShape    = "{surface, action, targetFile, reason, deferredId?}"
)

// healingApplied validates the required detail.applied list of a hardened
// record and returns it as it is stored. An empty list is valid. A list
// longer than healingAppliedMax is a DomainError.
func healingApplied(d map[string]any, surfaceIDs []string) ([]any, error) {
	raw, ok := d["applied"]
	if !ok || raw == nil {
		return nil, &mcpserver.DomainError{
			Msg:        `healing_record: detail.applied is required for kind "hardened"`,
			Suggestion: "Pass detail.applied as a JSON array of " + healingAppliedShape + " objects (an empty array when harden applied nothing), then retry ship_state healing_record.",
		}
	}
	items, isList := raw.([]any)
	if !isList {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.applied must be an array, got %T", raw),
			Suggestion: "Pass detail.applied as a JSON array of " + healingAppliedShape + " objects (an empty array when harden applied nothing), then retry ship_state healing_record.",
		}
	}
	if len(items) > healingAppliedMax {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.applied has %d entries — the limit is %d", len(items), healingAppliedMax),
			Suggestion: fmt.Sprintf("Send at most %d applied entries, then retry ship_state healing_record.", healingAppliedMax),
		}
	}
	applied := make([]any, 0, len(items))
	for i, item := range items {
		m, entry, err := healingEntryBase(item, "applied", i, surfaceIDs, healingAppliedShape)
		if err != nil {
			return nil, err
		}
		if err := healingAppliedOptional(m, entry, i); err != nil {
			return nil, err
		}
		applied = append(applied, entry)
	}
	return applied, nil
}

// healingMissingEntryField returns the first of healingEntryFields that m
// does not hold as a non-empty string (after strings.TrimSpace), or "" when
// m holds all of them.
func healingMissingEntryField(m map[string]any) string {
	for _, field := range healingEntryFields {
		if s, isStr := m[field].(string); !isStr || strings.TrimSpace(s) == "" {
			return field
		}
	}
	return ""
}

// healingEntryBase validates item, entry i of detail.<list> ("applied" or
// "held"): it must be an object that holds every healingEntryFields field as
// a non-empty string, with a surface from surfaceIDs. shape names the entry
// shape in the suggestions. It returns item as an object and a new entry
// that holds the healingEntryFields values as sent.
func healingEntryBase(item any, list string, i int, surfaceIDs []string, shape string) (m, entry map[string]any, err error) {
	m, isObj := item.(map[string]any)
	if !isObj {
		return nil, nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.%s[%d] must be an object, got %T", list, i, item),
			Suggestion: fmt.Sprintf("Pass every detail.%s entry as a %s object, then retry ship_state healing_record.", list, shape),
		}
	}
	if field := healingMissingEntryField(m); field != "" {
		return nil, nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s[%d].%s is required and must be a non-empty string", list, i, field),
			Suggestion: fmt.Sprintf("Set detail.%s[%d].%s to a non-empty string — every %s entry is %s — then retry ship_state healing_record.",
				list, i, field, list, shape),
		}
	}
	entry = map[string]any{}
	for _, field := range healingEntryFields {
		entry[field] = m[field]
	}
	if surface, _ := m["surface"].(string); !slices.Contains(surfaceIDs, surface) {
		surfaces := strings.Join(surfaceIDs, " | ")
		return nil, nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.%s[%d].surface %q is not a harden surface id — accepted values are %s",
				list, i, surface, surfaces),
			Suggestion: fmt.Sprintf("Set detail.%s[%d].surface to one of %s, then retry ship_state healing_record.", list, i, surfaces),
		}
	}
	return m, entry, nil
}

// healingAppliedOptional copies the optional rationale and patch of the
// applied entry m (index i) into entry. A key that is absent or "" stores
// nothing; any other value that is not a string is a DomainError. A
// rationale longer than healingRationaleMaxRunes is a DomainError. A patch
// longer than healingPatchMaxBytes is cut by healingCutPatch and the entry
// gets patchCut:true. Only the tool sets patchCut: a caller value of any kind
// is a DomainError.
func healingAppliedOptional(m, entry map[string]any, i int) error {
	if _, has := m["patchCut"]; has {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.applied[%d].patchCut is set by the tool — remove it", i),
			Suggestion: fmt.Sprintf("Remove detail.applied[%d].patchCut — healing_record sets patchCut when it cuts a patch over %d bytes — then retry ship_state healing_record.", i, healingPatchMaxBytes),
		}
	}
	for _, field := range []string{"rationale", "patch"} {
		raw, has := m[field]
		if !has {
			continue
		}
		s, isStr := raw.(string)
		if !isStr {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("healing_record: detail.applied[%d].%s must be a string, got %T", i, field, raw),
				Suggestion: fmt.Sprintf("Set detail.applied[%d].%s to a string, or omit it — rationale and patch are optional — then retry ship_state healing_record.", i, field),
			}
		}
		if s == "" {
			continue
		}
		if n := utf8.RuneCountInString(s); field == "rationale" && n > healingRationaleMaxRunes {
			return &mcpserver.DomainError{
				Msg: fmt.Sprintf("healing_record: detail.applied[%d].rationale has %d runes — the limit is %d", i, n, healingRationaleMaxRunes),
				Suggestion: fmt.Sprintf("Shorten detail.applied[%d].rationale to at most %d runes (one or two sentences), then retry ship_state healing_record.",
					i, healingRationaleMaxRunes),
			}
		}
		if field == "patch" {
			var cut bool
			s, cut = healingCutPatch(s)
			if cut {
				entry["patchCut"] = true
			}
		}
		entry[field] = s
	}
	return nil
}

// healingHeld validates the optional detail.held list and returns it as it
// is stored. has is false when the key is absent: the record then gets no
// held key. An empty list is valid and is stored as []. Entries may share
// one deferredId. The tool does not check that the list covers every item of
// the harden summary, or that a deferredId names a stored deferred item.
func healingHeld(d map[string]any, surfaceIDs []string) (held []any, has bool, err error) {
	raw, has := d["held"]
	if !has {
		return nil, false, nil
	}
	items, isList := raw.([]any)
	if !isList {
		return nil, false, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.held must be an array, got %T", raw),
			Suggestion: "Pass detail.held as a JSON array of " + healingHeldShape + " objects (an empty array when harden held nothing), or omit it, then retry ship_state healing_record.",
		}
	}
	if len(items) > healingHeldMax {
		return nil, false, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: detail.held has %d entries — the limit is %d", len(items), healingHeldMax),
			Suggestion: fmt.Sprintf("Send at most %d held entries, then retry ship_state healing_record.", healingHeldMax),
		}
	}
	held = make([]any, 0, len(items))
	for i, item := range items {
		entry, err := healingHeldItem(item, i, surfaceIDs)
		if err != nil {
			return nil, false, err
		}
		held = append(held, entry)
	}
	return held, true, nil
}

// healingHeldItem validates item, entry i of detail.held, and returns it as
// it is stored: the healingEntryBase fields, reason (one of
// healingHeldReasons) and, for reason pending-stored only, the trimmed
// deferredId.
func healingHeldItem(item any, i int, surfaceIDs []string) (map[string]any, error) {
	m, entry, err := healingEntryBase(item, "held", i, surfaceIDs, healingHeldShape)
	if err != nil {
		return nil, err
	}
	rawReason := m["reason"]
	reason, isStr := rawReason.(string)
	if !isStr || !slices.Contains(healingHeldReasons, reason) {
		reasons := strings.Join(healingHeldReasons, " | ")
		msg := fmt.Sprintf("healing_record: detail.held[%d].reason %q is not a held reason — accepted values are %s", i, reason, reasons)
		switch {
		case rawReason == nil:
			msg = fmt.Sprintf("healing_record: detail.held[%d].reason is required — accepted values are %s", i, reasons)
		case !isStr:
			msg = fmt.Sprintf("healing_record: detail.held[%d].reason must be a string, got %T — accepted values are %s", i, rawReason, reasons)
		}
		return nil, &mcpserver.DomainError{
			Msg:        msg,
			Suggestion: fmt.Sprintf("Set detail.held[%d].reason to one of %s, then retry ship_state healing_record.", i, reasons),
		}
	}
	entry["reason"] = reason
	rawID, hasID := m["deferredId"]
	switch {
	case !hasID && reason == healingHeldPendingStored:
		return nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.held[%d].deferredId is required for reason %q", i, healingHeldPendingStored),
			Suggestion: fmt.Sprintf("Set detail.held[%d].deferredId to the id of the stored deferred item — reason %s needs it — then retry ship_state healing_record.",
				i, healingHeldPendingStored),
		}
	case hasID && reason != healingHeldPendingStored:
		return nil, &mcpserver.DomainError{
			Msg: fmt.Sprintf("healing_record: detail.held[%d].deferredId must be absent for reason %q — only %s carries a deferredId", i, reason, healingHeldPendingStored),
			Suggestion: fmt.Sprintf("Remove detail.held[%d].deferredId, or set its reason to %s when a deferred item was stored, then retry ship_state healing_record.",
				i, healingHeldPendingStored),
		}
	case hasID:
		id, isStr := rawID.(string)
		if !isStr || strings.TrimSpace(id) == "" {
			return nil, &mcpserver.DomainError{
				Msg: fmt.Sprintf("healing_record: detail.held[%d].deferredId must be a non-empty string, got %T %v", i, rawID, rawID),
				Suggestion: fmt.Sprintf("Set detail.held[%d].deferredId to the non-empty id of the stored deferred item, then retry ship_state healing_record.",
					i),
			}
		}
		entry["deferredId"] = strings.TrimSpace(id)
	}
	return entry, nil
}

// healingSameFinding reports whether the stored record m has the key
// (origin, file, line, title) of rec. An absent line and a stored null line
// compare equal.
func healingSameFinding(m, rec map[string]any) bool {
	return m["origin"] == rec["origin"] && m["file"] == rec["file"] && m["title"] == rec["title"] &&
		healingLineKey(m["line"]) == healingLineKey(rec["line"])
}

// healingFindFinding returns the entry of list with the same
// (origin, file, line, title) as rec (healingSameFinding), or nil when there
// is none. An entry that is not an object never matches.
func healingFindFinding(list []any, rec map[string]any) map[string]any {
	for _, entry := range list {
		if m, ok := entry.(map[string]any); ok && healingSameFinding(m, rec) {
			return m
		}
	}
	return nil
}

// healingSameTrigger reports whether a stored and an incoming hardened
// trigger name the same failure. It uses hardenTriggerMatches in both
// directions, so a trigger cut short matches the full one whichever was
// recorded first. A value that is not a string never matches.
func healingSameTrigger(stored, incoming any) bool {
	a, okA := stored.(string)
	b, okB := incoming.(string)
	if !okA || !okB {
		return false
	}
	return hardenTriggerMatches(a, b) || hardenTriggerMatches(b, a)
}

// healingUpsertHardened applies rec to hardened by trigger and returns the
// new list, the narration, the record as stored now, and whether anything
// changed:
//
//	stored     incoming  result
//	none       any       appended          recorded
//	started    done      replaced in place replaced started record
//	started    started   unchanged         already recorded — no change
//	done       any       unchanged         already recorded — no change
func healingUpsertHardened(hardened []any, rec map[string]any) ([]any, string, map[string]any, bool) {
	for i, h := range hardened {
		m, ok := h.(map[string]any)
		if !ok || !healingSameTrigger(m["trigger"], rec["trigger"]) {
			continue
		}
		if m["phase"] == healingPhaseStarted && rec["phase"] == healingPhaseDone {
			hardened[i] = rec
			return hardened, healingNarrReplaced, rec, true
		}
		return hardened, healingNarrDuplicate, m, false
	}
	return append(hardened, rec), healingNarrRecorded, rec, true
}

// healingUpsertFix applies rec to list on the key (origin, file, line, title)
// and returns the new list, the narration, the record as stored now, and
// whether the list changed:
//
//	stored          incoming          result
//	none            any               appended                recorded
//	status A        status A          unchanged               already recorded — no change
//	final status F  queued or fixing  unchanged               kept F
//	failed          deferred          unchanged               kept failed
//	status A        other status B    whole record replaced,  recorded
//	                                  firstAt kept
//
// The final statuses are healingFixFinal; healingFixTransition holds the
// table of the unchanged rows. A same-status repeat changes nothing, a new
// severity included. On a replace, rec takes the stored firstAt (when it is
// a non-empty string) and becomes the stored entry. When nothing changes,
// the stored entry is returned, so the caller echoes what is stored. An
// entry that is not an object never matches a key but counts toward
// healingFixProgressMax. A new key when the list already holds
// healingFixProgressMax entries is a DomainError.
func healingUpsertFix(list []any, rec map[string]any) ([]any, string, map[string]any, bool, error) {
	for i, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok || !healingSameFinding(m, rec) {
			continue
		}
		stored, _ := m["status"].(string)
		incoming, _ := rec["status"].(string)
		if keep, narration := healingFixTransition(stored, incoming); keep {
			return list, narration, m, false, nil
		}
		if firstAt, ok := m["firstAt"].(string); ok && firstAt != "" {
			rec["firstAt"] = firstAt
		}
		// A fix-progress record carries no deferredId, so the replace keeps
		// the one that defer copied onto the stored row.
		if id, ok := m["deferredId"]; ok {
			if _, has := rec["deferredId"]; !has {
				rec["deferredId"] = id
			}
		}
		list[i] = rec
		return list, healingNarrRecorded, rec, true, nil
	}
	if len(list) >= healingFixProgressMax {
		return list, "", nil, false, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("healing_record: data.healing.fixProgress holds %d records — the cap for one run", healingFixProgressMax),
			Suggestion: "Do not retry. Continue the fix pass without more fix-progress calls for this run.",
		}
	}
	return append(list, rec), healingNarrRecorded, rec, true, nil
}

// healingFixTransition is the transition table of healingUpsertFix:
// keep is true when stored wins (same status, final vs queued|fixing,
// failed vs deferred); narration is then healingNarrDuplicate or
// healingNarrKept+stored. keep false gives narration "" (the caller uses
// healingNarrRecorded).
func healingFixTransition(stored, incoming string) (keep bool, narration string) {
	switch {
	case stored == incoming:
		return true, healingNarrDuplicate
	case slices.Contains(healingFixFinal, stored) && !slices.Contains(healingFixFinal, incoming),
		stored == "failed" && incoming == "deferred":
		return true, healingNarrKept + stored
	}
	return false, ""
}

// healingMatchFix returns the index of the fixProgress row that rec names,
// or -1. Steps: (1) useOrigin and the same (origin, file, line, title);
// (2) the only row with the same file, line and title; (3) the only row
// with the same file and line whose status is queued or fixing.
// 0 or 2+ candidates at a step go to the next step. Non-object entries never match.
// A record with no line matches a row with no line (healingLineKey gives nil
// for both).
func healingMatchFix(list []any, rec map[string]any, useOrigin bool) int {
	steps := []func(m map[string]any) bool{
		func(m map[string]any) bool {
			return useOrigin && healingSameFinding(m, rec)
		},
		func(m map[string]any) bool {
			return m["file"] == rec["file"] && m["title"] == rec["title"] &&
				healingLineKey(m["line"]) == healingLineKey(rec["line"])
		},
		func(m map[string]any) bool {
			status, _ := m["status"].(string)
			return (status == "queued" || status == "fixing") && m["file"] == rec["file"] &&
				healingLineKey(m["line"]) == healingLineKey(rec["line"])
		},
	}
	for _, matches := range steps {
		found, count := -1, 0
		for i, entry := range list {
			if m, ok := entry.(map[string]any); ok && matches(m) {
				found = i
				count++
			}
		}
		if count == 1 {
			return found
		}
	}
	return -1
}

// healingFixUpdate names the fixProgress row that healingSetFixStatus
// changes and the change.
type healingFixUpdate struct {
	Rec        map[string]any // the record that names the row (healingMatchFix)
	UseOrigin  bool           // match step 1 (the exact key) applies
	Kind       string         // the calling action, named in the DataError Suggestion
	Status     string         // the status to set
	Timestamp  string         // the updatedAt to set with the status
	DeferredID string         // copied onto the row when non-empty
}

// healingFixRowChange is the result of healingSetFixStatus.
type healingFixRowChange struct {
	Matched bool   // a row matched
	Prior   string // the status of the row before the call
	Kept    bool   // healingFixTransition kept the stored status
	Changed bool   // the status or the deferredId of the row changed
}

// healingSetFixStatus sets u.Status and updatedAt (= u.Timestamp) on the row
// that u.Rec names, when healingFixTransition allows it. It keeps firstAt,
// title, severity and the other fields. A non-empty u.DeferredID is copied
// onto the matched row also when the status is kept; updatedAt then stays.
// fixProgress absent, or no row that matches: a zero result and nil.
// fixProgress not a list: the DataError of healingList, whose Suggestion
// names u.Kind.
func healingSetFixStatus(healing map[string]any, u healingFixUpdate, path string) (healingFixRowChange, error) {
	list, err := healingList(healing, "fixProgress", u.Kind, path)
	if err != nil {
		return healingFixRowChange{}, err
	}
	i := healingMatchFix(list, u.Rec, u.UseOrigin)
	if i < 0 {
		return healingFixRowChange{}, nil
	}
	row, ok := list[i].(map[string]any)
	if !ok {
		return healingFixRowChange{}, nil // healingMatchFix matches objects only
	}
	res := healingFixRowChange{Matched: true}
	res.Prior, _ = row["status"].(string)
	res.Kept, _ = healingFixTransition(res.Prior, u.Status)
	if !res.Kept {
		row["status"] = u.Status
		row["updatedAt"] = u.Timestamp
		res.Changed = true
	}
	if u.DeferredID != "" && row["deferredId"] != u.DeferredID {
		row["deferredId"] = u.DeferredID
		res.Changed = true
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Resume bearings briefing (read)
// ---------------------------------------------------------------------------

// ShipResumeBriefing is attached under the "resumeBriefing" key on a
// ship_state read response when shipRunInFlight reports a pipeline that has
// started but not finished. A step left "failed" is still reported here as
// Resumable: true — a crashed or interrupted run is presented as
// resumable, never surfaced as a failure.
type ShipResumeBriefing struct {
	pipeline.Narration
	Resumable      bool     `json:"resumable"`
	LastStep       string   `json:"lastStep,omitempty"`
	LastStepStatus string   `json:"lastStepStatus,omitempty"`
	SideEffects    []string `json:"sideEffects"`
}

// shipRunInFlight reports whether a ship pipeline has been started but not
// finished: at least one step has actually been touched (has a startedAt)
// AND some work is left — a step still blocks proceed (shipFirstBlockingStep
// is non-empty) or an instruction record is pending or running. The
// started-step condition distinguishes a freshly init'd pipeline — nothing
// has run yet, so there is nothing to resume or report an interruption for —
// from a genuinely interrupted one. The record condition keeps a run whose
// steps are all done, but whose end list is still open, in flight.
//
// A run that cleanup stamped pipelineStatus:"completed" is never in flight.
// "failed" is terminal for the cleanup contract, so a stamped run can still
// hold a failed step that blocks proceed; without this check read would
// offer to resume a finished run.
func shipRunInFlight(data map[string]any) bool {
	if status, _ := data["pipelineStatus"].(string); status == "completed" {
		return false
	}
	if shipLastActiveStep(data) == nil {
		return false
	}
	return shipFirstBlockingStep(data) != "" || shipHasOpenInstruction(data)
}

// shipLastActiveStep returns the step most recently touched: the
// in_progress step if one exists (R-b1 leaves a crashed run's step sitting
// at in_progress, so this also covers the crash case), else the last step
// (by position, scanning forward — last match wins) that has a startedAt.
// Mirrors buildShipRecovery's (hooks/pre_compact_save.go) precedent for
// deriving "current step" from step statuses. Returns nil if no step has
// ever been started.
func shipLastActiveStep(data map[string]any) map[string]any {
	var last map[string]any
	for _, s := range shipStepsSlice(data) {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if status, _ := sm["status"].(string); status == "in_progress" {
			return sm
		}
		if startedAt, _ := sm["startedAt"].(string); startedAt != "" {
			last = sm
		}
	}
	return last
}

// shipLastActivityAt returns the timestamp of a step's most recent recorded
// activity: its completedAt if it finished, else its startedAt. Both
// shipStateFail and shipCompleteStepCore's outcome=="failure" path leave
// completedAt unset on a failed step, so this falls back to startedAt —
// exactly the "how long since anything happened" signal a resume briefing
// needs.
func shipLastActivityAt(step map[string]any) string {
	if completedAt, _ := step["completedAt"].(string); completedAt != "" {
		return completedAt
	}
	startedAt, _ := step["startedAt"].(string)
	return startedAt
}

// shipStepDuration returns how long step has been running (if it has no
// completedAt yet — in_progress or failed) or how long it took (if
// completed/skipped).
func shipStepDuration(step map[string]any, now time.Time) (time.Duration, bool) {
	startedAt, _ := step["startedAt"].(string)
	if startedAt == "" {
		return 0, false
	}
	if completedAt, _ := step["completedAt"].(string); completedAt != "" {
		return pipeline.Duration(startedAt, completedAt)
	}
	start, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return 0, false
	}
	if d := now.Sub(start); d > 0 {
		return d, true
	}
	return 0, true
}

// shipSideEffectSummary renders data["sideEffects"] (the verified-effect
// journal, step -> {kind, ref, verifiedAt} — see shipRecordSideEffect in
// ship.go) as a sorted list of "step (kind): ref" strings. Always returns a
// non-nil slice (empty when the journal is empty or absent) so the field
// serializes as JSON "[]", never "null".
func shipSideEffectSummary(data map[string]any) []string {
	journal, _ := data["sideEffects"].(map[string]any)
	out := []string{}
	if journal == nil {
		return out
	}
	steps := make([]string, 0, len(journal))
	for step := range journal {
		steps = append(steps, step)
	}
	sort.Strings(steps)
	for _, step := range steps {
		entry, _ := journal[step].(map[string]any)
		if entry == nil {
			continue
		}
		kind, _ := entry["kind"].(string)
		ref, _ := entry["ref"].(string)
		if kind == "sha" {
			ref = shortSHA(ref)
		}
		out = append(out, fmt.Sprintf("%s (%s): %s", step, kind, ref))
	}
	return out
}

// shipBuildResumeBriefing composes the ResumeBriefing attached to read's
// response when shipRunInFlight reports an in-flight pipeline. Timing
// carries the three figures the resume-bearings AC asks for: StepSeconds
// (the last step's own duration/elapsed-so-far), PipelineSeconds (elapsed
// time since the pipeline started), and IdleSeconds (time since the last
// recorded activity — the "interrupted N ago" signal). next reuses
// shipBuildNextAction, the same helper complete-step/skip already use, so
// the briefing's next step matches what the rest of the tool would compute.
func shipBuildResumeBriefing(root string, data map[string]any, now time.Time) *ShipResumeBriefing {
	step := shipLastActiveStep(data)
	name, _ := step["name"].(string)
	status, _ := step["status"].(string)

	timing := &pipeline.TimingInfo{}
	stepDur, stepDurOK := shipStepDuration(step, now)
	if stepDurOK {
		timing.StepSeconds = int(stepDur.Round(time.Second).Seconds())
	}
	if pipelineStartedAt, _ := data["startedAt"].(string); pipelineStartedAt != "" {
		if pStart, parseErr := time.Parse(time.RFC3339, pipelineStartedAt); parseErr == nil {
			timing.PipelineSeconds = int(now.Sub(pStart).Round(time.Second).Seconds())
		}
	}
	var idleDur time.Duration
	var idleOK bool
	if lastActivity := shipLastActivityAt(step); lastActivity != "" {
		if lastAt, parseErr := time.Parse(time.RFC3339, lastActivity); parseErr == nil {
			idleDur = now.Sub(lastAt)
			if idleDur < 0 {
				idleDur = 0
			}
			idleOK = true
			timing.IdleSeconds = int(idleDur.Round(time.Second).Seconds())
		}
	}

	var humanParts []string
	if stepDurOK {
		humanParts = append(humanParts, "step "+pipeline.Humanize(stepDur))
	}
	if timing.PipelineSeconds > 0 {
		humanParts = append(humanParts, "pipeline "+pipeline.Humanize(time.Duration(timing.PipelineSeconds)*time.Second))
	}
	if idleOK {
		humanParts = append(humanParts, "idle "+pipeline.Humanize(idleDur))
	}
	timing.Human = strings.Join(humanParts, ", ")

	sideEffects := shipSideEffectSummary(data)

	idleText := "an unknown time"
	if idleOK {
		idleText = pipeline.Humanize(idleDur) + " ago"
	}

	b := &ShipResumeBriefing{
		Resumable:      true,
		LastStep:       name,
		LastStepStatus: status,
		SideEffects:    sideEffects,
	}
	b.Summary = fmt.Sprintf("Run resumable: last step %q (%s), interrupted %s.", name, status, idleText)

	lines := []string{fmt.Sprintf("Last step: %s (%s)", name, status)}
	if timing.Human != "" {
		lines = append(lines, "Timing: "+timing.Human)
	}
	if len(sideEffects) > 0 {
		lines = append(lines, "Side effects: "+strings.Join(sideEffects, "; "))
	}
	b.Display = "**Resume briefing**\n- " + strings.Join(lines, "\n- ")
	b.Timing = timing
	b.Next = shipBuildNextAction(data, pipeline.NewTimingsStore(root))
	return b
}

func shipStateRead(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	st, err := shipResolveAndFind(detailStr(in.Detail, "branch"), workDir, root)
	if err != nil {
		return nil, err
	}

	nowVal := now()
	out := make(map[string]any, len(st.Data)+2)
	for k, v := range st.Data {
		out[k] = v
	}
	// reportData (R9): report-ready aggregates (step counts, duration, bump
	// provenance, decisions, deferred findings, binary version) so the
	// calling LLM can render the ship report without re-deriving it from
	// raw state. Always attached, in-flight or not — a completed pipeline's
	// final report needs this exactly as much as a resumed one's does.
	out["reportData"] = shipBuildReportData(st.Data, nowVal)
	out["style"] = chatStyleFor(root)
	// runId is the state file name without .json. The skill passes it to
	// dashboard_card for the end card when a context compaction lost it.
	out["runId"] = state.RunID(st)
	if shipRunInFlight(st.Data) {
		out["resumeBriefing"] = shipBuildResumeBriefing(root, st.Data, nowVal)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Action: cleanup (single branch)
// ---------------------------------------------------------------------------

func shipStateCleanup(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	branch, err := execResolveBranch(detailStr(in.Detail, "branch"), workDir)
	if err != nil {
		return nil, err
	}
	st, findErr := state.Find(root, "ship", branch)
	if findErr != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("find ship state for branch %q: %s", branch, findErr.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/ship-<branch-slug>-*.json and that the directory exists, then retry ship_state cleanup.",
			Cause:      findErr,
		}
	}
	if st == nil {
		// Nothing to clean up — cmdCleanup exits 0 silently in this case.
		return map[string]any{}, nil
	}

	valid, violations := shipValidatePipelineContract(st.Data)
	if !valid {
		return nil, &mcpserver.DataError{
			Msg: fmt.Sprintf(
				"pipeline contract violation: %d step(s) not in terminal state (%s) — state file preserved",
				len(violations), shipFormatViolations(violations)),
			Suggestion: "Complete, skip, or fail each step listed above so it reaches a terminal state, then retry ship_state cleanup.",
		}
	}

	completedAt := now().UTC().Format(time.RFC3339)
	st.Data["pipelineStatus"] = "completed"
	st.Data["pipelineCompletedAt"] = completedAt
	if err := state.Write(st); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state cleanup.",
			Cause:      err,
		}
	}
	return map[string]any{
		"valid":               true,
		"cleaned":             true,
		"pipelineStatus":      "completed",
		"pipelineCompletedAt": completedAt,
	}, nil
}

// ---------------------------------------------------------------------------
// Action: cleanup-pipeline (single branch's cleanup + a full GC sweep)
// ---------------------------------------------------------------------------

// shipGCFunc is the GC sweep entry point. Tests replace it to force a sweep
// failure: state.GC fails only on a read error that Find and Write hit first.
var shipGCFunc = state.GC

// ShipPlanRunCleanup is cleanup-pipeline's "planRun" output: whether the
// plan run linked to this ship run was deleted, and if not, why.
//
// ExploreSummaryCount and ReviewRoundsCount are set only after the ship state
// write that holds the copies succeeded. They give the number of entries the
// ship state now holds under planExploreSummary and planReviewRounds. They
// are nil (omitted) when the copy was not written.
type ShipPlanRunCleanup struct {
	Deleted             bool   `json:"deleted"`
	RunID               string `json:"runId,omitempty"`
	Reason              string `json:"reason,omitempty"`
	ExploreSummaryCount *int   `json:"exploreSummaryCount,omitempty"`
	ReviewRoundsCount   *int   `json:"reviewRoundsCount,omitempty"`
}

// shipExploreSummaryFunc reads the plan explorer summary of one plan run.
// Tests replace it to force a read failure: planExploreSummary fails only on
// an OS read error that file permissions would cause.
var shipExploreSummaryFunc = planExploreSummary

// shipRemoveEvidenceFunc deletes the evidence directory of a plan run. Tests
// replace it to force a delete failure without touching file permissions.
var shipRemoveEvidenceFunc = os.RemoveAll

// planRun.reason values. A failed remove reports "remove failed: <error>". A
// failed copy of the explorer summary and review rounds reports
// shipPlanRunReasonCopyFailed, then "<error>", then shipPlanRunCopyRetryHint.
const (
	shipPlanRunReasonNotStamped   = "run not stamped"
	shipPlanRunReasonNoLinked     = "no linked plan run"
	shipPlanRunReasonNoReport     = "report not written"
	shipPlanRunReasonRemoveFailed = "remove failed: "
	shipPlanRunReasonCopyFailed   = "explorer summary and review rounds not saved: "
	shipPlanRunCopyRetryHint      = ". Fix the cause and call cleanup-pipeline again."
)

// shipPlanExploreSummaryKey is the ship state data key that holds the plan
// explorer summary copied at cleanup.
const shipPlanExploreSummaryKey = "planExploreSummary"

// shipPlanReviewRoundsKey is the ship state data key that holds the plan
// review rounds copied at cleanup. The rows have the shape of the plan state
// planReviewRoundsKey list.
const shipPlanReviewRoundsKey = "planReviewRounds"

// shipDeleteReportedPlanRun deletes the plan run linked to this ship run —
// its plan-<slug>-<ts>.json state file and its .evidence directory — once
// the ship report for this ship run is on disk. The link is the one the
// ship report itself follows: the branch's execute state's planPath, looked
// up with state.FindPlanRunByPlanFile. The report gate is
// <root>/.sdlc-v2/reports/ship-<ship runId>-report.<md|json>, where the
// runId is derived from the ship state's startedAt exactly as the report
// action derives it.
//
// Before the delete, it copies the plan explorer summary into ship.Data
// under "planExploreSummary" and writes the ship state. It also copies the
// plan review rounds under "planReviewRounds" when the plan run has any. The
// write comes before the evidence delete, because the delete loses the
// explorer data. If the summary read or the ship state write fails, nothing
// is deleted and the reason starts with shipPlanRunReasonCopyFailed, so a
// retry finds the plan run again. After a successful write, the result
// carries the number of stored summary entries and review rounds. A retry
// after a failed delete reads an empty summary. It then keeps a stored
// non-empty list. A plan run with no rounds leaves a stored list of rounds as
// it is.
//
// It fails safe: any lookup error, a missing startedAt, or a stat error
// other than not-exist deletes nothing. It never returns an error, so the
// gc sweep after it still runs on a run that is already stamped. The
// evidence directory is removed before the state file; if that remove
// fails, the state file stays so a retry can find the run again.
func shipDeleteReportedPlanRun(root, branch string, ship *state.State) ShipPlanRunCleanup {
	planRun, _, err := shipLinkedPlanRun(root, branch)
	if err != nil || planRun == nil {
		return ShipPlanRunCleanup{Reason: shipPlanRunReasonNoLinked}
	}

	if !shipReportWritten(root, ship.Data) {
		return ShipPlanRunCleanup{Reason: shipPlanRunReasonNoReport}
	}

	runID := state.RunID(planRun)
	summary, err := shipExploreSummaryFunc(root, runID)
	if err != nil {
		return ShipPlanRunCleanup{Reason: shipPlanRunReasonCopyFailed + err.Error() + shipPlanRunCopyRetryHint}
	}
	// A retry after the evidence delete reads []. Keep a stored non-empty list.
	summaryCount := len(summary)
	if prev, _ := ship.Data[shipPlanExploreSummaryKey].([]any); len(summary) > 0 || len(prev) == 0 {
		ship.Data[shipPlanExploreSummaryKey] = summary
	} else {
		summaryCount = len(prev)
	}
	// A plan run with no rounds leaves a stored list as it is.
	rounds, _ := planRun.Data[planReviewRoundsKey].([]any)
	if len(rounds) > 0 {
		ship.Data[shipPlanReviewRoundsKey] = rounds
	} else {
		rounds, _ = ship.Data[shipPlanReviewRoundsKey].([]any)
	}
	roundsCount := len(rounds)
	if err := shipStateWriteFunc(ship); err != nil {
		return ShipPlanRunCleanup{Reason: shipPlanRunReasonCopyFailed + err.Error() + shipPlanRunCopyRetryHint}
	}
	copied := ShipPlanRunCleanup{ExploreSummaryCount: &summaryCount, ReviewRoundsCount: &roundsCount}
	if err := shipRemoveEvidenceFunc(state.EvidenceDir(root, runID)); err != nil {
		copied.Reason = shipPlanRunReasonRemoveFailed + err.Error()
		return copied
	}
	if err := os.Remove(planRun.Path); err != nil && !os.IsNotExist(err) {
		copied.Reason = shipPlanRunReasonRemoveFailed + err.Error()
		return copied
	}
	copied.Deleted, copied.RunID = true, runID
	return copied
}

// shipReportWritten reports whether the ship report for the ship run in
// shipData exists as a regular file, in either format. A ship state with no
// startedAt has no real runId (execDeriveRunID falls back to "wave-0"), so
// it never counts as reported.
func shipReportWritten(root string, shipData map[string]any) bool {
	if startedAt, _ := shipData["startedAt"].(string); startedAt == "" {
		return false
	}
	runID := execDeriveRunID(shipData, 0)
	dir := filepath.Join(root, paths.DataDir, paths.ReportsSubdir)
	for _, ext := range []string{"md", "json"} {
		fi, err := os.Stat(filepath.Join(dir, "ship-"+runID+"-report."+ext))
		if err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// shipStateCleanupPipeline ports cmdCleanupPipeline: force and no-state-file
// both skip the contract check but still fall through to the GC sweep; only
// an actual contract violation returns early before the sweep runs. Both the
// force and successful-cleanup and no-state-file branches reach the same
// 4-prefix (including commit) GC sweep afterward — confirmed by a full read
// of scripts/state/ship.js's cmdCleanupPipeline, which pre-seeds its report
// object with only {ship,execute,plan} but always executes a further section
// after the branch that adds a 4th "commit" bucket on every non-violation
// path.
//
// Flow: stamp -> plan-run deletion (shipDeleteReportedPlanRun, only when the
// stamp landed) -> gc sweep -> reap run directories.
func shipStateCleanupPipeline(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	branch, err := execResolveBranch(detailStr(in.Detail, "branch"), workDir)
	if err != nil {
		return nil, err
	}
	st, findErr := state.Find(root, "ship", branch)
	if findErr != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("find ship state for branch %q: %s", branch, findErr.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/ship-<branch-slug>-*.json and that the directory exists, then retry ship_state cleanup-pipeline.",
			Cause:      findErr,
		}
	}

	force, err := shipDetailBool(in.Detail, "cleanup-pipeline", "force",
		"force:true skips the contract check and the stamp; omit it for a normal cleanup.")
	if err != nil {
		return nil, err
	}
	ttlDays := resolveGCTTLDays(root, detailIntPtr(in.Detail, "ttlDays"))

	var stamp shipCleanupStamp
	switch {
	case force:
		stamp.currentRun = map[string]any{"cleaned": false, "preservedReason": "force"}
	case st == nil:
		stamp.currentRun = map[string]any{"valid": true, "cleaned": false, "reason": "no-state-file"}
	default:
		if stamp, err = shipCleanupStampRun(workDir, st, now); err != nil {
			return nil, err
		}
	}

	// Plan-run deletion runs only after a successful stamp: force and
	// no-state-file never stamp, and a contract violation or a failed stamp
	// write has already returned above.
	planRun := ShipPlanRunCleanup{Reason: shipPlanRunReasonNotStamped}
	if stamp.stamped {
		planRun = shipDeleteReportedPlanRun(root, branch, st)
	}

	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	rpt, err := shipGCFunc(root, state.GCOptions{
		TTL:          time.Duration(ttlDays) * 24 * time.Hour,
		BranchExists: gcBranchExistsFunc(workDir),
		TempDir:      os.Getenv("SDLC_EXPLORE_TMPDIR_OVERRIDE"),
	})
	if err != nil {
		msg := fmt.Sprintf("gc sweep over %s: %s", stateDir, err.Error())
		if stamp.stamped {
			msg = fmt.Sprintf("run is already marked completed; only the gc sweep over %s failed: %s", stateDir, err.Error())
		}
		return nil, &mcpserver.InfraError{
			Msg:        msg,
			Suggestion: "Check that no other process holds a lock on " + paths.DataDir + "/runs/ and that files there are not corrupted. Then call ship_state gc to retry only the sweep, with the same detail.ttlDays if you set one.",
			Cause:      err,
		}
	}

	reapResult := execReapRunDirectories(stateDir, ttlDays, false, now)

	out := map[string]any{
		"currentRun": stamp.currentRun,
		"gc": map[string]any{
			"ship":    bucketGCByPrefix(rpt, "ship"),
			"execute": bucketGCByPrefix(rpt, "execute"),
			"plan":    bucketGCByPrefix(rpt, "plan"),
			"commit":  bucketGCByPrefix(rpt, "commit"),
		},
		"directories": reapResult,
		"force":       force,
		"ttlDays":     ttlDays,
		"planRun":     planRun,
	}
	stamp.addOutputKeys(out)
	return out, nil
}

// shipCleanupStamp is the result of the stamp phase of cleanup-pipeline.
// stamped is true only after the stamp write succeeded. The pointer and map
// fields stay nil when the phase did not produce them.
type shipCleanupStamp struct {
	currentRun     map[string]any
	stamped        bool
	issueSummary   *IssueSummary
	openspecReport map[string]any
	warnings       []string
}

// addOutputKeys adds the optional output keys of the stamp phase to out:
// issueSummary, openspec and warnings, each only when it has a value.
func (s shipCleanupStamp) addOutputKeys(out map[string]any) {
	if s.issueSummary != nil {
		out["issueSummary"] = s.issueSummary
	}
	if s.openspecReport != nil {
		out["openspec"] = s.openspecReport
	}
	if len(s.warnings) > 0 {
		out["warnings"] = s.warnings
	}
}

// shipCleanupStampRun checks the pipeline contract of st and stamps the run
// completed in one state write, together with the run-end OpenSpec decision.
// A contract violation is a DataError and a failed write is an InfraError;
// neither writes anything.
func shipCleanupStampRun(workDir string, st *state.State, now func() time.Time) (shipCleanupStamp, error) {
	valid, violations := shipValidatePipelineContract(st.Data)
	if !valid {
		return shipCleanupStamp{}, &mcpserver.DataError{
			Msg: fmt.Sprintf(
				"pipeline contract violation: %d step(s) not in terminal state (%s) — state file preserved",
				len(violations), shipFormatViolations(violations)),
			Suggestion: "Complete, skip, or fail each step listed above so it reaches a terminal state, then retry ship_state cleanup-pipeline.",
		}
	}
	var stamp shipCleanupStamp
	stampedAt := now()
	completedAt := stampedAt.UTC().Format(time.RFC3339)
	st.Data["pipelineStatus"] = "completed"
	st.Data["pipelineCompletedAt"] = completedAt
	// Each open record of the run closes in the same write as the stamp. A
	// damaged list never blocks the stamp: the response names it.
	if _, err := instrSweep(st.Data, shipInstrMatchAll, shipInstrOutcomeDidNotRun, stampedAt); err != nil {
		stamp.warnings = append(stamp.warnings, instrSweepWarning(err))
	}
	// The OpenSpec decision goes into the same write as the stamp.
	var openspecWarning string
	stamp.openspecReport, openspecWarning = shipCleanupOpenspecReport(workDir, st.Data, now())
	if openspecWarning != "" {
		stamp.warnings = append(stamp.warnings, openspecWarning)
	}
	if err := shipCleanupStampWriteFunc(st); err != nil {
		return shipCleanupStamp{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state to %s: %s", st.Path, err.Error()),
			Suggestion: "Check write permission on the ship state file path above and free disk space on the project root, then retry ship_state cleanup-pipeline.",
			Cause:      err,
		}
	}
	stamp.stamped = true
	stamp.currentRun = map[string]any{
		"valid":               true,
		"cleaned":             true,
		"pipelineStatus":      "completed",
		"pipelineCompletedAt": completedAt,
	}
	stamp.issueSummary = execIssueSummaryFull(st.Data)
	return stamp, nil
}

// ---------------------------------------------------------------------------
// Action: gc (standalone; dry-run classifier + real sweep)
// ---------------------------------------------------------------------------

// shipDryRunStateFileRE matches a ship/execute/plan/commit state file
// basename for gc's dry-run classifier. state.go's own equivalent regex is
// unexported, so this duplicates its 4-prefix grammar; the dry-run bucket
// map below narrows to the 3 prefixes cmdGc's --dry-run branch recognizes.
var shipDryRunStateFileRE = regexp.MustCompile(`^(ship|execute|plan|commit)-(.+)-\d{8}T\d{6}Z\.json$`)

func shipStateGC(root, workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	ttlDays := resolveGCTTLDays(root, detailIntPtr(in.Detail, "ttlDays"))

	// gc deletes state files when dryRun is absent or false, so a mistyped
	// or misplaced flag must fail loud rather than fall through to the real
	// sweep: detailBool reports false for any non-bool value (the string
	// "true" included), and a top-level dryRun argument never reaches Detail
	// at all.
	dryRun, err := shipDetailBool(in.Detail, "gc", "dryRun",
		"Omit it to run the real sweep. dryRun is read from detail, never from the top level of the arguments.")
	if err != nil {
		return nil, err
	}

	if dryRun {
		return shipGCDryRun(filepath.Join(root, paths.DataDir, paths.RunsSubdir), ttlDays, gcBranchExistsFunc(workDir), now)
	}

	rpt, err := shipGCFunc(root, state.GCOptions{
		TTL:          time.Duration(ttlDays) * 24 * time.Hour,
		BranchExists: gcBranchExistsFunc(workDir),
		TempDir:      os.Getenv("SDLC_EXPLORE_TMPDIR_OVERRIDE"),
	})
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("gc sweep over %s: %s", filepath.Join(root, paths.DataDir, paths.RunsSubdir), err.Error()),
			Suggestion: "Check that no other process holds a lock on " + paths.DataDir + "/runs/ and that files there are not corrupted, then retry ship_state gc.",
			Cause:      err,
		}
	}

	return ShipStateGCReport{
		TTLDays: ttlDays,
		Ship:    bucketGCByPrefix(rpt, "ship"),
		Execute: bucketGCByPrefix(rpt, "execute"),
		Plan:    bucketGCByPrefix(rpt, "plan"),
		Commit:  bucketGCByPrefix(rpt, "commit"),
	}, nil
}

// shipGCDryRun enumerates the state directory without deleting anything.
// Only ship/execute/plan are classified — a commit-prefixed file's bucket
// lookup misses and is silently skipped, matching JS's `if (!bucket)
// continue`. Each entry is classified by state.ClassifyGCFile, the same rule
// state.GC applies on a real run, so wouldDelete lists exactly what a real
// run deletes. Its reason is that function's reason string.
func shipGCDryRun(stateDir string, ttlDays int, branchExists func(string) bool, now func() time.Time) (any, error) {
	buckets := map[string]map[string]any{
		"ship":    {"wouldDelete": []any{}, "wouldKeep": []any{}},
		"execute": {"wouldDelete": []any{}, "wouldKeep": []any{}},
		"plan":    {"wouldDelete": []any{}, "wouldKeep": []any{}},
	}

	entries, err := os.ReadDir(stateDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("read state directory %s: %s", stateDir, err.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/, then retry ship_state gc with detail.dryRun true.",
			Cause:      err,
		}
	}

	nowMs := now().UnixMilli()
	ttlMs := int64(ttlDays) * 86400000

	// First pass: stat every classified file and find the newest mtime of
	// each prefix+branch group; the rule needs it to spare a live branch's
	// newest file.
	type gcFile struct {
		name, prefix, slug string
		mtimeMs            int64
	}
	var files []gcFile
	newestMs := map[string]int64{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		m := shipDryRunStateFileRE.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		prefix, slug := m[1], m[2]
		if _, ok := buckets[prefix]; !ok {
			continue // "commit" (and anything unrecognized) is silently skipped, matching cmdGc's dry-run.
		}
		info, infoErr := e.Info()
		if infoErr != nil {
			continue
		}
		f := gcFile{name: name, prefix: prefix, slug: slug, mtimeMs: info.ModTime().UnixMilli()}
		files = append(files, f)
		key := prefix + "\x00" + slug
		if cur, seen := newestMs[key]; !seen || f.mtimeMs > cur {
			newestMs[key] = f.mtimeMs
		}
	}

	// Second pass: classify with the rule state.GC applies on a real run.
	// fresh uses <= to match state.GC's cutoff (mtime not before now-TTL).
	for _, f := range files {
		fresh := (nowMs - f.mtimeMs) <= ttlMs
		branchLive := branchExists != nil && branchExists(f.slug)
		newest := f.mtimeMs == newestMs[f.prefix+"\x00"+f.slug]
		del, reason := state.ClassifyGCFile(branchLive, newest, fresh)
		entry := map[string]any{"file": f.name, "branch": f.slug, "reason": reason}
		bucket := buckets[f.prefix]
		if del {
			bucket["wouldDelete"] = append(bucket["wouldDelete"].([]any), entry)
		} else {
			bucket["wouldKeep"] = append(bucket["wouldKeep"].([]any), entry)
		}
	}

	return map[string]any{
		"dryRun":  true,
		"ttlDays": ttlDays,
		"ship":    buckets["ship"],
		"execute": buckets["execute"],
		"plan":    buckets["plan"],
	}, nil
}

// ---------------------------------------------------------------------------
// Action: migrate
// ---------------------------------------------------------------------------

// shipStateMigrate ports cmdMigrate via the shared state.MigrateBranchSlug
// primitive, per "reuse, don't reimplement." Two disclosed gaps
// inherited from that primitive, neither patched here:
//  1. state.MigrateBranchSlug is a pure filename rename; it never rewrites
//     data["branch"] inside the JSON payload, unlike ship.js's richer
//     migrateBranchSlug library function.
//  2. state.MigrateBranchSlug returns only an error, not a count/bool of
//     files actually renamed, so this handler cannot distinguish "renamed N
//     files" from "found nothing to rename" the way cmdMigrate's
//     exit(migrated?0:1) does — a successful call always reports
//     migrated:true here, even when zero files matched oldSlug.
func shipStateMigrate(root string, in ShipStateIn) (any, error) {
	from := detailStr(in.Detail, "from")
	to := detailStr(in.Detail, "to")
	if from == "" || to == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "migrate: from and to are required",
			Suggestion: "Pass detail.from and detail.to as the old and new branch names, then retry ship_state migrate.",
		}
	}
	// from/to are branch names, but MigrateBranchSlug matches against
	// slug-shaped filename fragments — slugify both first. Safe even when
	// the caller already passed slugs: SlugifyBranch is idempotent on
	// already-slug input.
	oldSlug := state.SlugifyBranch(from)
	newSlug := state.SlugifyBranch(to)
	if err := state.MigrateBranchSlug(root, oldSlug, newSlug); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("migrate ship state files from slug %q to %q: %s", oldSlug, newSlug, err.Error()),
			Suggestion: "Check write permission on " + paths.DataDir + "/runs/ for both the old and new branch slugs above, then retry ship_state migrate.",
			Cause:      err,
		}
	}
	return map[string]any{"migrated": true}, nil
}

// ---------------------------------------------------------------------------
// Action: next (Go-native; drives the executor loop)
// ---------------------------------------------------------------------------

func shipStateNext(root, workDir string, in ShipStateIn) (any, error) {
	st, err := shipLoadState(root, workDir, in)
	if err != nil {
		return nil, err
	}

	var nextStep string
	for _, s := range shipStepsSlice(st.Data) {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if shipStepBlocksProceed(sm) {
			nextStep, _ = sm["name"].(string)
			break
		}
	}

	if nextStep == "" {
		return ShipNextOut{}, nil
	}

	automationMode := "confirm"
	if cfg, cfgErr := config.Read(root); cfgErr == nil && cfg.Automation != nil {
		automationMode = cfg.Automation.StepMode(nextStep)
	}

	return ShipNextOut{Step: nextStep, Automation: automationMode}, nil
}

// ---------------------------------------------------------------------------
// Action: todos (Go-native; TodoWrite fold)
// ---------------------------------------------------------------------------

func shipStateTodos(root, workDir string, in ShipStateIn) (any, error) {
	st, err := shipLoadState(root, workDir, in)
	if err != nil {
		return nil, err
	}
	return ShipTodosOut{Todos: shipmeta.TodosForStep(in.Step, st)}, nil
}

// ---------------------------------------------------------------------------
// Action: history_record — append a pipeline run record to .sdlc-v2/history/runs.jsonl
// ---------------------------------------------------------------------------

// historyDir is a thin alias for paths.HistoryDir so this file keeps one
// short local name for a path it joins in many places. The literal
// "history" subdirectory lives in internal/paths and is never repeated here.
func historyDir(root string) string {
	return paths.HistoryDir(root)
}

// deferredNextID is the next.id of a defer response.
const deferredNextID = "continue-after-deferred"

// deferredNoNewTextNext is the next text of defer and deferred_add when an open
// item holds the text already.
const deferredNoNewTextNext = "No new text, no file. Continue."

// priorityFromSeverity maps a review finding's severity onto the three
// priority buckets DeferredByPriority groups on. The cases cover
// dimensions.ValidSeverities exactly — shipStateDefer rejects anything else
// before calling this, so the fallback is only reached by callers that do
// not validate first; it stays "medium", matching deferred_add's default.
func priorityFromSeverity(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "high":
		return history.PriorityHigh
	case "medium":
		return history.PriorityMedium
	case "low", "info":
		return history.PriorityLow
	}
	return history.PriorityMedium
}

func shipStateHistoryRecord(root string, in ShipStateIn) (any, error) {
	d := in.Detail
	if d == nil {
		return nil, &mcpserver.DomainError{
			Msg:        "history_record: detail with run record fields is required",
			Suggestion: "Pass detail.skill and detail.outcome (plus optional ts, branch, duration_ms, version), then retry history_record.",
		}
	}

	rec := history.RunRecord{
		Timestamp:  detailStr(d, "ts"),
		Skill:      detailStr(d, "skill"),
		Branch:     detailStr(d, "branch"),
		Outcome:    detailStr(d, "outcome"),
		DurationMs: detailInt64(d, "duration_ms"),
		Version:    detailStr(d, "version"),
	}
	var warnings []string
	if rec.Skill == "ship" {
		if w := shipHistoryPlanFieldsFor(root, rec.Branch, &rec); w != "" {
			warnings = append(warnings, w)
		}
		warnings = append(warnings, shipHistoryRunFieldsFor(root, rec.Branch, &rec)...)
	}
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if rec.Skill == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "history_record: detail.skill is required",
			Suggestion: "Pass detail.skill naming the skill that ran, then retry. Example: ship_state({action:\"history_record\", detail:{skill:\"ship\", branch:\"<branch>\", outcome:\"success\"}}).",
		}
	}
	if rec.Outcome == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "history_record: detail.outcome is required",
			Suggestion: "Pass detail.outcome as one of \"success\", \"failure\" or \"partial\", then retry history_record.",
		}
	}
	switch rec.Outcome {
	case "success", "failure", "partial":
	default:
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf(`history_record: detail.outcome must be "success", "failure" or "partial", got %q`, rec.Outcome),
			Suggestion: "Pass detail.outcome as one of \"success\", \"failure\" or \"partial\", then retry history_record.",
		}
	}

	rec.Steps = detailStrSlice(d, "steps")
	rec.GuardrailHits = detailStrSlice(d, "guardrail_hits")
	rec.DeferredIssues = detailStrSlice(d, "deferred_issues")

	w := history.NewFileWriter(historyDir(root))
	if err := w.AppendRun(rec); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("append run record to %s: %s", w.RunsPath(), err.Error()),
			Suggestion: "Check write permission on " + paths.DataDir + "/history/runs.jsonl and free disk space on the project root, then retry history_record.",
			Cause:      err,
		}
	}
	next := "The history row is written."
	if len(warnings) > 0 {
		next = "The history row is written, without the plan fields that the warnings name. No retry is needed."
	}
	out := map[string]any{"ok": true, "ts": rec.Timestamp, "next": next}
	if rec.PlanStartedAt != "" {
		planFields := map[string]any{"plan_file": rec.PlanFile, "plan_started_at": rec.PlanStartedAt}
		if rec.PlanDurationMs > 0 {
			planFields["plan_duration_ms"] = rec.PlanDurationMs
		}
		out["planFields"] = planFields
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Action: deferred_add — add a deferred item file to .sdlc-v2/items/
// ---------------------------------------------------------------------------

// shipStateDeferredAdd writes one deferred item file in workDir, the active
// worktree. detail.id is the key of the item. An open item with the same key
// gets a repeat file with the new lines only, and no new line means no file.
// The output id is the id of the group root, repeats is the number of repeat
// files of the group after the call, and changed says if the call wrote a file.
// file, created, source, priority and description are the stored values of the
// file that holds the text after the call.
func shipStateDeferredAdd(workDir string, in ShipStateIn, now func() time.Time) (any, error) {
	d := in.Detail
	if d == nil {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_add: detail with issue fields is required",
			Suggestion: "Pass detail.id and detail.description (plus optional created, source, priority), then retry deferred_add.",
		}
	}
	if _, ok := d["merge"]; ok {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_add: detail.merge is not an input of this action. Nothing was written",
			Suggestion: "Remove detail.merge. A repeat with new text always adds a file.",
		}
	}

	var row history.DeferredIssue
	for _, f := range []struct {
		key, rule string
		value     *string
	}{
		{"id", "It is the key that names the item.", &row.Key},
		{"created", "It is an RFC 3339 time, for example 2026-12-13T10:15:00Z.", &row.Created},
		{"source", "It names the tool or step that records the item.", &row.Source},
		{"priority", "Use one of: " + strings.Join(items.Priorities(), ", ") + ".", &row.Priority},
		{"description", "It is the text of the item.", &row.Description},
	} {
		value, err := shipDetailString(d, "deferred_add", f.key, f.rule+" Nothing was written.")
		if err != nil {
			return nil, err
		}
		*f.value = value
	}
	if row.Key == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_add: detail.id is required",
			Suggestion: "Pass detail.id as the key that names this deferred item, then retry deferred_add.",
		}
	}
	if row.Description == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_add: detail.description is required",
			Suggestion: "Pass detail.description describing the deferred issue, then retry deferred_add.",
		}
	}
	if row.Priority == "" {
		row.Priority = history.PriorityMedium
	}

	created, err := items.Create(workDir, deferredItem(row), now())
	if err != nil {
		return nil, itemsError("add the deferred item", err)
	}

	next := "Item file written. The next commit_apply commits it."
	if !created.New {
		next = deferredNoNewTextNext
	}
	it := created.Item
	return map[string]any{
		"ok":          true,
		"id":          created.GroupID,
		"key":         it.Key,
		"changed":     created.New,
		"repeats":     created.Repeats,
		"file":        itemRelPath(it.ID),
		"created":     it.Created,
		"source":      it.Source,
		"priority":    it.Priority,
		"description": it.Body,
		"warnings":    deferredWarnings(created.Skipped, created.Warnings),
		"next":        next,
	}, nil
}

// deferredWarnings joins lists of warnings to one list that is never nil, so an
// output shows an empty list and not null.
func deferredWarnings(lists ...[]string) []string {
	return append([]string{}, slices.Concat(lists...)...)
}

// ---------------------------------------------------------------------------
// Action: deferred_resolve — delete the files of one deferred item
// ---------------------------------------------------------------------------

// shipStateDeferredResolve closes one deferred item of workDir, the active
// worktree: it deletes the files of the group that detail.id names, an item id
// or a key. The output names the root item, its key and the number of deleted
// files. See resolveDeferredItem for the errors. warnings names each file that
// the store skips.
func shipStateDeferredResolve(workDir string, in ShipStateIn) (any, error) {
	d := in.Detail
	if d == nil {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_resolve: detail with id field is required",
			Suggestion: "Pass detail.id naming the deferred issue to resolve, then retry deferred_resolve.",
		}
	}
	id := detailStr(d, "id")
	if id == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_resolve: detail.id is required",
			Suggestion: "Pass detail.id naming the deferred issue to resolve, then retry deferred_resolve.",
		}
	}
	res, err := resolveDeferredItem(workDir, id)
	if err != nil {
		return nil, err
	}
	next := "Item files deleted. The next commit_apply commits the delete."
	if res.AlreadyClosed {
		next = "No file has this id, so the item is closed already. If you expected an open item, call deferred_list and compare the id. Continue."
	}
	return map[string]any{
		"ok":            true,
		"id":            items.MaskLine(res.ID),
		"key":           res.Key,
		"deletedFiles":  res.Files,
		"alreadyClosed": res.AlreadyClosed,
		"warnings":      deferredWarnings(res.Warnings),
		"next":          next,
	}, nil
}

// ---------------------------------------------------------------------------
// Action: deferred_list — list the open deferred items, or the items named by
// item id or key
// ---------------------------------------------------------------------------

// deferredListMaxIDs is the most ids one deferred_list call takes in
// detail.ids.
const deferredListMaxIDs = 50

// DeferredFollowupItem is one item of a deferred_propose_followups group. It
// holds no description: the caller fetches the full item through
// deferred_list with detail.ids.
type DeferredFollowupItem struct {
	ID       string `json:"id" jsonschema_description:"The item id: the name of the root file in .sdlc-v2/items/ without .md. Pass it in detail.ids of deferred_list for the full item, or in detail.id of deferred_resolve."`
	Priority string `json:"priority" jsonschema_description:"The priority of the item: high, medium or low. It is also the group key."`
	Source   string `json:"source" jsonschema_description:"The tool or step that recorded the item, for example review-below-threshold."`
	Created  string `json:"created" jsonschema_description:"The time the item was recorded, as stored in the item file."`
	Title    string `json:"title" jsonschema_description:"Short title: the first non-blank line of the description, cut at a word boundary to at most 80 characters with a trailing ellipsis. An item with an empty description gets 'Deferred follow-up <id>', which is not cut. The full text comes only from deferred_list with detail.ids."` // history.DeferredIssueTitle
}

// deferredListIDs reads detail.ids. It returns nil and no error when the key
// is absent. It checks the shape and the count of the ids before the caller
// reads any file: every element must be a string with text other than
// spaces, and the list must hold 1 to deferredListMaxIDs ids.
func deferredListIDs(d map[string]any) ([]string, error) {
	raw, present := d["ids"]
	if !present {
		return nil, nil
	}
	var items []any
	switch v := raw.(type) {
	case []string:
		items = make([]any, len(v))
		for i, s := range v {
			items[i] = s
		}
	case []any:
		items = v
	default:
		return nil, deferredIDsNotArray(raw)
	}
	ids := make([]string, 0, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			got := "null"
			if item != nil {
				got = fmt.Sprintf("%T", item)
			}
			return nil, deferredIDNotString(i, got)
		}
		if strings.TrimSpace(s) == "" {
			return nil, deferredIDNotString(i, "a blank string")
		}
		ids = append(ids, s)
	}
	if len(ids) == 0 {
		return nil, &mcpserver.DomainError{
			Msg:        "deferred_list: detail.ids is empty",
			Suggestion: "Pass at least one id, or omit detail.ids to list every item. Nothing was read.",
		}
	}
	if len(ids) > deferredListMaxIDs {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("deferred_list: detail.ids has %d ids, the limit is %d", len(ids), deferredListMaxIDs),
			Suggestion: fmt.Sprintf("Split the ids into calls of %d or fewer. Nothing was read.", deferredListMaxIDs),
		}
	}
	return ids, nil
}

// deferredIDsNotArray is the error for a detail.ids that is not an array. It
// names the type found; a JSON null is reported as null.
func deferredIDsNotArray(raw any) error {
	got := "null"
	if raw != nil {
		got = fmt.Sprintf("%T", raw)
	}
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("deferred_list: detail.ids must be an array of strings, got %s", got),
		Suggestion: `Pass detail.ids as ["<id>", …] with each id a non-empty string, or omit it to list every item. Nothing was read.`,
	}
}

// deferredIDNotString is the error for element i of detail.ids that is not a
// non-empty string. got names the type found, "null", or "a blank string".
func deferredIDNotString(i int, got string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("deferred_list: detail.ids[%d] must be a non-empty string, got %s", i, got),
		Suggestion: `Pass detail.ids as ["<id>", …] with each id a non-empty string, or omit it to list every item. Nothing was read.`,
	}
}

// shipStateDeferredList lists the open deferred items of workDir, the active
// worktree. Without detail.ids it returns every open group in full. With
// detail.ids it returns only the groups that the item ids or keys name, in
// input order, each once; a key that two groups have gives both. An id or a key
// that names no group fails the whole call, and the error names each one.
// openCount always counts every open group, not only the named ones. warnings
// names each file that the store skips. next is always set.
func shipStateDeferredList(workDir string, in ShipStateIn) (any, error) {
	ids, err := deferredListIDs(in.Detail)
	if err != nil {
		return nil, err
	}
	groups, skipped, err := items.List(workDir, items.KindDeferred)
	if err != nil {
		return nil, itemsError("list the deferred items", err)
	}
	if ids == nil {
		next := "Each item is in full. To file items, draft one issue per chosen item."
		if len(groups) == 0 {
			next = "No open deferred items."
		}
		return map[string]any{
			"issues":    groupRows(groups),
			"openCount": len(groups),
			"warnings":  deferredWarnings(skipped),
			"next":      next,
		}, nil
	}

	var chosen []items.Group
	picked := make(map[string]bool, len(ids))
	var unknown []string
	for _, id := range ids {
		found := items.Find(groups, id)
		if len(found) == 0 {
			if q := strconv.Quote(items.MaskLine(id)); !slices.Contains(unknown, q) {
				unknown = append(unknown, q)
			}
			continue
		}
		for _, g := range found {
			if !picked[g.Root.ID] {
				picked[g.Root.ID] = true
				chosen = append(chosen, g)
			}
		}
	}
	if len(unknown) > 0 {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("deferred_list: %d unknown id(s), no open item in %s has them: %s", len(unknown), itemsRelDir, strings.Join(unknown, ", ")),
			Suggestion: "Call deferred_list without detail.ids to see the open items.",
		}
	}
	return map[string]any{
		"issues":    groupRows(chosen),
		"openCount": len(groups),
		"warnings":  deferredWarnings(skipped),
		"next":      "Draft one issue per item. Use the item description as the body.",
	}, nil
}

// ---------------------------------------------------------------------------
// Action: deferred_propose_followups — return open issues grouped by priority
// ---------------------------------------------------------------------------

// shipStateDeferredProposeFollowups groups the open deferred items of workDir,
// the active worktree, by priority. A repeat counts with its root item.
func shipStateDeferredProposeFollowups(workDir string) (any, error) {
	rows, skipped, err := deferredRows(workDir)
	if err != nil {
		return nil, itemsError("list the deferred items", err)
	}

	// The three priorities are always present, so a caller never sees null.
	groups := map[string][]DeferredFollowupItem{
		history.PriorityHigh:   {},
		history.PriorityMedium: {},
		history.PriorityLow:    {},
	}
	for prio, items := range history.DeferredByPriority(rows) {
		for _, item := range items {
			groups[prio] = append(groups[prio], DeferredFollowupItem{
				ID:       item.ID,
				Priority: item.Priority,
				Source:   item.Source,
				Created:  item.Created,
				Title:    history.DeferredIssueTitle(item),
			})
		}
	}

	next := "No open deferred items. Nothing to file."
	if len(rows) > 0 {
		next = `To file items, call ship_state({action:"deferred_list", detail:{ids:["<id>", …]}}) for their full text.`
	}
	return map[string]any{
		"openCount": len(rows),
		"groups":    groups,
		"display":   history.FormatDeferredSummary(rows),
		"warnings":  deferredWarnings(skipped),
		"next":      next,
	}, nil
}

// ---------------------------------------------------------------------------
// Action: log-cli
// ---------------------------------------------------------------------------

// shipStateLogCLI logs a CLI execution to the evidence JSONL file.
func shipStateLogCLI(root, workDir string, in ShipStateIn) (any, error) {
	branch, err := execResolveBranch(detailStr(in.Detail, "branch"), workDir)
	if err != nil {
		return nil, err
	}

	exitCode := 0
	if ptr := detailIntPtr(in.Detail, "exitCode"); ptr != nil {
		exitCode = *ptr
	}

	entry := CLIEvidenceEntry{
		Timestamp:  time.Now().UTC().Format(time.RFC3339),
		Pipeline:   "ship",
		Step:       detailStr(in.Detail, "step"),
		Branch:     branch,
		Command:    detailStr(in.Detail, "command"),
		ExitCode:   exitCode,
		OutputHead: detailStr(in.Detail, "outputHead"),
	}

	if err := appendCLIEvidence(root, entry); err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("log-cli: append CLI evidence to %s: %s", cliEvidencePath(root), err.Error()),
			Suggestion: "Check write permission on the CLI evidence file named above and free disk space on the project root, then retry.",
			Cause:      err,
		}
	}

	return map[string]any{"ok": true, "action": "log-cli"}, nil
}

// detailInt64 reads a numeric value from the detail map as int64.
func detailInt64(d map[string]any, key string) int64 {
	v, ok := d[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

// detailStrSlice reads a []string from the detail map.
func detailStrSlice(d map[string]any, key string) []string {
	v, ok := d[key]
	if !ok {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterShipStateTools registers the ship_state tool. Registration only;
// runMCP wires it into the server.
func RegisterShipStateTools(s *mcpserver.Server) {
	mcpserver.Register(s, "ship_state",
		`Manage ship execution state.

Pass "action" to select an operation. Each action uses a subset of the input fields (unlisted fields are ignored, except the detail keys that only some actions take: `+shipActionOnlyInputsText()+`; any other action refuses them with a DomainError).

Mutating actions (begin-step, complete-step, start, complete, skip, fail, decide, defer) return a narrated response (wait also changes the state, but returns its own shape: see wait): summary (short text), display (markdown progress block), timing (step/pipeline/idle durations when computable), next (the following pipeline step when one exists), and for begin-step/complete-step: todos, issueCount, issueHighlights. Pass detail.detail="concise" to omit the progress block on non-boundary actions (skip, fail, decide, defer); "full" (the default) always includes it. Step durations are recorded under key "ship:<step>" in the timings store; human-wait steps (await-remote-review) are never recorded.

- init: Create ship state. Optional: detail.branch, detail.flags, sessionId. Each state write deletes every older ship-<branch-slug>-*.json file of the branch that is not kept; prunedOrphans lists the files that this call deleted (a failed delete is not listed). Kept: a completed run that is not a dry-run, and a run that is not a dry-run whose sessionId differs from the sessionId of this call when both are non-empty. GC deletes a kept file later. In a T3 Code thread (T3CODE_THREAD_ID of the server process is a valid thread id), init also stamps t3ThreadId on the new state; no other action writes it. Absent outside T3 Code.
- begin-step: Begin execution of a step (preferred over start). Requires step. Returns narration with progress, ETA, dispatch instruction, todos, and alreadyDone (true when ship_verify_side_effect already recorded this step's side effect in the sideEffects journal — a resumed pipeline can skip redoing it). Optional: detail.branch, detail.stateFile, detail.detail.
- complete-step: Complete execution of a step (preferred over complete). Requires step. Returns narration with timing, next step, todos, issue summary, warnings, and linkedPlan. Side effect: complete-step of execute (outcome not failure) reads the execute state planPath and the plan state it names, then saves linkedPlan {planFile, startedAt, completedAt} once; a later call keeps the first object. linkedPlan in the output is the value that the ship state holds after the call (saved or kept), and is absent when no linked plan run was found. A failed lookup, a plan run with no valid start time (nothing saved), and a done mark that is not RFC 3339 (completedAt left out) each add one warnings entry and never fail the step. Optional: detail.outcome ("success"|"failure"), detail.result, detail.branch, detail.stateFile, detail.detail.
- commit-check: Decide the commit step from the working tree. Requires: (none). Optional: detail.branch. Side effects: staging (git add -A -- ':!.sdlc-v2/' in the active worktree stages every change, untracked files that are not gitignored included; then git diff --cached --name-only counts the staged paths); the first call of a run stores HEAD in state key commitBaseHead, and later calls keep it. Dirty tree: returns {clean:false, stagedCount} and changes no step. Clean tree with HEAD equal to commitBaseHead: appends one decide entry and does what complete-step does for the commit step, with result "`+commitNothingPrefix+`: execute committed N wave commit(s)" (N = non-empty waves[].committedSha of this branch's execute state) or "`+commitNothingPrefix+`: the working tree is clean" (N = 0). Clean tree with HEAD not equal to commitBaseHead: records HEAD in the side-effect journal (sideEffects, kind sha) and does what complete-step does for the commit step, with result "committed <short sha>". When the call completes the commit step itself, it then pushes the branch to origin, best effort: a skipped or failed push adds one entry to warnings and never changes stepCompleted. A dirty tree never pushes. Returns clean, stagedCount, waveCommits, stepCompleted, result, todos and display (when stepCompleted), warnings, next. Errors: a failed git call is a git InfraError; a commit step that is not in_progress is a step-state DomainError; a pipeline with no commit step, or a commitBaseHead that is not a string, is a DataError.
- openspec-check: Check the OpenSpec change of the run for verify-openspec or archive-openspec. Requires: step (verify-openspec | archive-openspec, in_progress). Optional: detail.change (only when flags.openspecChange is empty), detail.branch. Reads: flags.openspecChange, openspecBaseHead, linkedPlan.planFile (for the missing-artifacts next text), openspec/changes/. Side effects: runs openspec validate --strict; on missing-on-disk, missing-artifacts or invalid it writes the fail row of the step, as the fail action does. Returns change, outcome (ok | archived | missing-on-disk | missing-artifacts | invalid), missing, validateOutput (cut at 16384 bytes, with a warning when cut), overlaps (filled only for outcome invalid; empty for every other outcome), warnings, next. Errors: a step other than verify-openspec or archive-openspec, a step that is not in_progress, a bad change name, a detail.change or detail.branch that is not a string, or any detail.sync key is a DomainError; a pipeline with no entry for the step is a DataError; a failed state write, a failed read of the change files other than a missing path, a missing openspec CLI, or a validate output over the execx cap is an InfraError.
- openspec-tasks: Count, and on request sync, the tasks.md checkboxes of the OpenSpec change for archive-openspec. Requires: step (archive-openspec, in_progress). Optional: detail.sync (true rewrites each open box outside code fences; absent or false writes nothing), detail.change (as openspec-check). Reads: flags.openspecChange, openspec/changes/<change>/tasks.md. Side effects: with detail.sync true, replaces tasks.md through a temp file. Returns change, before, after, changed, written, warnings, next. An absent tasks.md and a tasks.md with no box each return counts 0, write nothing, and add one warning that names the case. Read policy: unlike openspec-check and AnalyzeChange, a tasks.md that is a symlink or another non-regular file is refused, because the temp-file rename would replace the link; a tasks.md over 1 MiB is refused, because the action reads it whole to rewrite it. Errors: a step other than archive-openspec, a step that is not in_progress, a bad change name, a detail.change or detail.branch that is not a string, or a detail.sync that is not a boolean is a DomainError; a pipeline with no archive-openspec entry, a non-regular tasks.md, a tasks.md over 1 MiB, or an unclosed code fence (the message names the line) is a DataError; a failed read or write of tasks.md is an InfraError.
- start: (Legacy) Begin a step. Requires step. Returns narration. Optional: detail.branch, detail.detail.
- complete: (Legacy) Complete a step. Requires step. Returns narration with timing, warnings, and linkedPlan. Same linkedPlan side effect and output as complete-step. Optional: detail.branch, detail.result, detail.detail.
- skip: Skip a step. Requires step. Returns narration. Optional: detail.branch, detail.reason, detail.detail. Also closes the open instruction records of that step, in the same write: pending becomes "not run" with outcome "step skipped", running becomes "failed" with outcome "result not recorded, not run again". A damaged instructions list closes no record and adds one warning; the action still completes.
- fail: Fail a step. Requires step. Returns narration. The first fail of a run also appends one failure row to .sdlc-v2/history/runs.jsonl (state key historyFailureRecorded stops a second row); a failed append does not fail the call but is named in warnings, with the history_record call that adds the row. The failure row carries the same plan fields from linkedPlan as history_record; a linkedPlan that is not an object or has a bad time adds a warnings entry. Optional: detail.branch, detail.error (recorded as issue), detail.detail. Also closes the open instruction records of the run, in the same write: pending becomes "not run" with outcome "step failed or stopped", running becomes "failed" with outcome "result not recorded, not run again". A damaged instructions list closes no record and adds one warning; the action still completes.
- decide: Record a decision. Requires step and detail.text (plain text, trimmed, then 1 to `+fmt.Sprint(shipDecideTextMax)+` characters; the trimmed text is stored; a blank, absent, too long or non-string detail.text gives a DomainError and writes nothing). Returns narration. Optional: detail.branch (a string), detail.detail.
- wait: Record a wait on an in_progress step in the ship state file (.sdlc-v2/runs/), so the Stop hook does not count turn ends until the wait ends. Requires step, detail.seconds (a whole number from `+fmt.Sprint(shipWaitMinSeconds)+` to `+fmt.Sprint(shipWaitMaxSeconds)+`). Optional: detail.branch (a string). Returns step, waitingUntil (RFC 3339 UTC: now plus detail.seconds), narration and next (end the turn, then continue the step when the wait ends). A bad step, a step that is not in_progress, a bad seconds or a non-string branch gives a DomainError and writes nothing; a step status that is not a string gives a DataError. A failed state write gives an InfraError. begin-step and complete-step remove the wait.
- defer: Record a deferred finding. Writes one item file to .sdlc-v2/items/ of the active worktree (tracked by git) and one entry to the ship run state, with source detail.source, default "`+history.SourceReviewBelowThreshold+`". No follow-up deferred_add is needed. With no ship state file it writes the item file only. The key of the item is review-deferred-<timestamp>-<n>, with the smallest n that no open item uses. Returns narration that names the item id and the file. A failed item write does not fail the call: the run entry has no deferredId, warnings names the cause and where the finding is stored, and next names the deferred_add call that writes the item, with detail.id, detail.source, detail.priority and detail.description (do not repeat the first call). warnings also names an item file that cannot be read. Requires detail.severity (one of `+strings.Join(dimensions.ValidSeverities, " | ")+`, case-insensitive; the lowercase form is recorded), detail.file, detail.title. Optional: detail.branch, detail.line (integer), detail.detail, detail.description (the deferring agent's own reasoning; defaults to detail.title), detail.reason (one of `+strings.Join(history.DeferredReasons(), " | ")+`; an omitted reason records `+history.ReasonBelowThreshold+`), detail.source (the tool recording the deferral, e.g. "received-review"; defaults to "`+history.SourceReviewBelowThreshold+`"). A defer with reason `+history.ReasonNeedsDirection+` on a file that has an open `+history.ReasonNeedsDirection+` item adds a repeat file with the new lines to that item. When an open item holds the text already, defer writes no file. The run entry is written after the item file and carries deferredId, the id of the root item of the group that holds the text. When the item write succeeded, or when itemHeld is true, defer also reads data.healing.fixProgress of the run: when it holds the finding's row (match: the only row with the same file, line and title, else the only queued or fixing row with the same file and line), defer sets it to deferred (a failed row stays failed) and copies deferredId onto it. The summary and next then end with a note: "Fix-progress row set to deferred (was <prior status>)." when the status changed, or "Fix-progress row kept <status> and got the deferred id." when the status stayed and the row only received the deferredId; with no matching row, or nothing to change, defer adds no note. When the item write failed, defer does not change the row and adds no note. A damaged data.healing (not an object, or a fixProgress that is not a list) leaves the row unchanged and adds a warning with the repair step to the summary and to next, and the defer call does not fail for it. A failed state write after a good item write is an InfraError that names the item and says whether to call deferred_resolve with its id before a retry. When the pr step of the live run is completed and the worktree has no code change, defer writes no item file: the output and the run entry get itemHeld: true, the entry has no deferredId, and the run report names the finding. Errors: DomainError for a refused input; DataError when the status of the pr step is not a string or deferredFindings is not a list, and InfraError when git cannot answer the check, and then nothing is written. A failed item write is no error: the run entry stays, and warnings and next name the deferred_add call.
- healing_record: Record one self-healing change in the live ship run's data.healing. Requires detail.kind: "review-total" (Requires detail.total, detail.dimensions — non-negative integers; replaces the previous value) | "fixed" (Requires detail.origin "local-review"|"pr-comment", detail.severity (one of `+strings.Join(dimensions.ValidSeverities, " | ")+`), detail.file, detail.title; Optional detail.line (integer >= 1); a repeat with the same (origin, file, line, title) is a duplicate; kind fixed also sets the matching data.healing.fixProgress row to fixed (match: the exact key, else the only row with the same file, line and title, else the only queued or fixing row with the same file and line; it creates no row; a duplicate fixed call still repairs the row, with narration "fix-progress row set to fixed" and written true; when the call changes the status of a row, the response carries fixRow {status, prior, updatedAt} and next names the prior status; a fixProgress value that is not a list does not fail the call: the fixed record is written, no row changes, and summary, next and warnings carry a warning that names the state file); Optional detail.deferredId (string, the id from the finding's Deferred-id line): kind fixed deletes the item files of deferredId in .sdlc-v2/items/ of the active worktree. The files go first (an item with no file counts as already resolved), then fixedInRun:true is set on every deferredFindings entry with that deferredId: entries that share one item are all flagged by one call, and the whole item is closed, repeats included; an id that no deferredFindings entry has is a DomainError. A failed delete does not fail the call: the fix is recorded and flagged, warnings names the cause, and next is "Call ship_state with action deferred_resolve and detail.id <id>. Continue the fix pass.". The response echoes deferredId and fixedInRun with next "deferred item <id> resolved. Continue the fix pass." or "deferred item <id> was already resolved. Continue the fix pass.") | "hardened" (Requires detail.phase "started"|"done", detail.trigger, detail.classification, detail.applied [{surface (one of `+strings.Join(healingSurfaceIDs(), " | ")+`), action, targetFile, optional rationale (string, at most `+fmt.Sprint(healingRationaleMaxRunes)+` runes; a longer rationale is a DomainError), optional patch (string; a patch over `+fmt.Sprint(healingPatchMaxBytes)+` bytes is cut, the entry gets patchCut:true, and summary, next and warnings name each cut entry and its received byte count; the caller never sends patchCut)}] (at most `+fmt.Sprint(healingAppliedMax)+` entries; a longer list is a DomainError and writes nothing), detail.skipped (non-negative integer). Optional: detail.held, at most `+fmt.Sprint(healingHeldMax)+` entries (a longer list is a DomainError and writes nothing) [{surface, action, targetFile, reason (one of `+strings.Join(healingHeldReasons, " | ")+`), deferredId (a non-empty string, stored trimmed; required for `+healingHeldPendingStored+`, absent otherwise; entries can share one deferredId)}]; an empty held list is valid and stored as []; the tool does not check that held lists every item of the harden summary, and does not check deferredId against the stored deferred items. A wrong type, a caller patchCut or a bad held entry returns DomainError and writes nothing. A "done" record replaces a "started" record with the same trigger. Two triggers are the same when, after trimming and cutting each to its first `+fmt.Sprint(hardenTriggerPrefixLen)+` runes, they are equal, or one has at least `+fmt.Sprint(hardenTriggerMinPrefixLen)+` runes and is a prefix of the other) | "fix-progress" (Requires the finding fields of "fixed" — detail.origin "local-review"|"pr-comment", detail.severity (one of `+strings.Join(dimensions.ValidSeverities, " | ")+`), detail.file, detail.title; Optional detail.line (integer >= 1) — plus detail.status (one of `+strings.Join(healingFixStatuses, " | ")+`). Upserts data.healing.fixProgress[] on the key (origin, file, line, title): a new key appends a record with firstAt and updatedAt; a repeat of the stored status changes nothing (a new severity included); a stored final status (`+strings.Join(healingFixFinal, " | ")+`) is kept when the incoming status is queued or fixing, and a stored failed is kept when the incoming status is deferred (narration "kept <status>"); any other status change replaces the whole record and keeps firstAt and the deferredId of the stored record. At most `+fmt.Sprint(healingFixProgressMax)+` records: a new key past the cap is a DomainError, while a stored key still updates. Never writes data.healing.fixed). Optional: detail.branch. A no-op call returns narration "already recorded — no change" (or "kept <status>"). With no live ship run (no state, or pipelineCompletedAt set) it returns ok and records nothing; a fixed record with detail.deferredId then resolves nothing, and its next says that the deferred item stays open. A damaged data.healing (not an object, or a list key that is not a list) is a DataError that names the state file, except a fixProgress value on kind fixed (see above). Returns summary, kind, written (true only when this call changed the state file), record (the record as stored after the call: recordedAt for review-total, fixed and hardened; status, firstAt and updatedAt for fix-progress; on a no-op call, and on a repeat fixed call that only sets its fixProgress row, the stored entry, not the incoming one; with no live run the validated incoming record), and next (id "continue-fix-pass" with the instruction for the fix pass: kind fix-progress and kind fixed return it (with detail.deferredId, the instruction of kind fixed names the deferred item); kind review-total returns next id "continue-after-review-total" and kind hardened returns next id "continue-harden", each with the instruction for the calling step; for kind hardened, phase started asks for the done record and phase done ends Step 5 of the harden run and names the step after it).
- harden_clusters: Group review findings into harden clusters (key = file; lone-disagree files dropped; cap 5). Requires detail.findings [{file, severity, title, body, verdict: "agree-will-fix"|"agree-won't-fix"|"disagree"|"needs-direction"|"not-evaluated" (only with reason below-threshold), reason? (one of `+strings.Join(history.DeferredReasons(), " | ")+`), line?, deferredId?, fixedInRun?}]. Optional: detail.branch (the ship run whose healing.hardened triggers set alreadyHardened). A recorded trigger matches a cluster when, after trimming and cutting both to their first `+fmt.Sprint(hardenTriggerPrefixLen)+` runes, the trigger equals the cluster failureText, or the trigger has at least `+fmt.Sprint(hardenTriggerMinPrefixLen)+` runes and is a prefix of it. failureText has every double quote replaced by a single quote and every backslash by a slash, so it is safe inside a quoted --failure-text argument. A below-threshold finding joins the cluster of its file when that file has another finding that is not below-threshold; a file with only below-threshold findings forms no cluster. Each finding also lands in at most one of three lists, which never change the clusters. The reason of a finding picks its list; the verdict picks it only when the reason is empty. fixNow holds a below-threshold finding with a deferredId and fixedInRun false. staysDeferred holds a below-threshold finding without a deferredId and a needs-direction finding. evidenceOnly holds a disagree or wont-fix finding (the verdict agree-won't-fix counts as wont-fix). Returns clusters with failureText and alreadyHardened, suppressed, loneDisagree, fixNow, staysDeferred, evidenceOnly (each [] when empty), and dirtySurfaces (harden surfaces with uncommitted edits in the active worktree). Works without ship state. A healing or healing.hardened value of the wrong JSON type in the ship state of the branch is a DataError.
- instructions-next — Requires: detail.key (an instruction key, for example "commit"; the Detail field lists every key). Optional: detail.branch. Reads the instructions list of the ship state of this branch. Starts the next pending record and returns it, the count left and runMode. A record of the key left running is marked failed first, with outcome "result not recorded, not run again". Returns summary, instruction (the record {key, number, source, text, normalQuestions, criticalQuestions, onQuestionNotAllowed, status, outcome, startedAt, endedAt}, or (none) when no record of the key is pending), remaining, failedRunning (the numbers of the records that were still running and that this call marked failed; (none) when none), runMode ("--auto" or "interactive", from flags.auto of the ship state; a missing flags.auto is "--auto"), warnings and next. Errors: DomainError for bad input or for an instruction key sent with another action, DataError for a damaged instructions key, InfraError for a failed write. Warnings: a flags.auto that is not a boolean names the type found, says that runMode "--auto" is used, and says to start a new run. Differences from execute_state: this action never seeds from config, because ship_prepare seeds the list, so a state with no instructions key is an empty list. A missing or unreadable state file keeps the read error of ship_state.
- instruction-record — Requires: detail.key, detail.instructionStatus (done, failed or not run), and detail.instructionNumber or detail.instructionAll. detail.instructionOutcome is required for failed and not run, optional for done; it is trimmed and may have at most 1000 characters (a longer outcome is a DomainError, never cut). Optional: detail.branch. Closes the running record instructionNumber of the key. With instructionAll:true, status "not run" and an outcome, closes each open record of the key: a pending record becomes not run with the outcome, a running record becomes failed with outcome "result not recorded, not run again". Returns summary, key, updated (the number of records closed), closed (each closed record as stored: number, status, outcome, endedAt), warnings and next ("Call instructions-next for <key>." after one record; "No record of <key> is open. Continue with the next step." after instructionAll). Errors: DomainError for bad input, for a closed record, or for an instruction key sent with another action, DataError for a damaged instructions key, InfraError for a failed write. Warnings: warnings. The error for a misplaced record input names detail.<field>. execute_state names <field>.
- read: Return the full ship state. Optional: detail.branch. Also returns runId: the state file name without .json (for example ship-feat-x-20261116T175538Z); dashboard_card takes it as runId. The response also carries "reportData": report-ready aggregates, including healing (data.healing verbatim, {} when absent) and reviewLedger {total, fixed (local-review only), deferredByReason, unaccounted = total - fixed - deferred, never clamped} — reviewLedger is null, with reviewLedgerNote, when no review total was recorded. reviewLedger and reportData.deferredFindings (a count) skip each deferredFindings entry with fixedInRun:true; the state's own data.deferredFindings array in the same response is not filtered and keeps those entries. reportData.instructionSummary counts the instruction records. Also returns style: the plugin-wide communication style; follow style.guide in chat and questions. When the pipeline is in flight (not stamped pipelineStatus:"completed", some step still blocks proceed or an instruction record is pending or running, and at least one step has been started), the state also carries a "resumeBriefing" (resumable, lastStep, lastStepStatus, sideEffects, summary, display, timing{stepSeconds,pipelineSeconds,idleSeconds,human}, next). A step left "failed" is still reported resumable:true, never as an error.
- report: Compose the end-of-run report from ship state, healing records, this run's execute state (only when the execute step completed) and its linked plan run, the review run ledger of this ship run (for the Review waves section), CLI evidence, user input and learnings, and render it. Its deferredFindings list leaves out each entry with fixedInRun:true (the fix is counted under healing.fixed). Optional: detail.write (true persists the full report under <main worktree>/.sdlc-v2/reports/ and returns only path, counts, guardrailHits and a one-line display), detail.format ("md"|"json", default from automation.report.format), detail.branch. Without write, returns the full report. Returns {skipped:true} when automation.report.enabled is false.
- cleanup: Stamp a branch's ship state terminal (pipelineStatus:"completed", pipelineCompletedAt) instead of deleting it, after validating every step is in a terminal state — the state survives for later reads until GC's TTL prunes it. Optional: detail.branch.
- cleanup-pipeline: Same stamp-instead-of-delete for the current branch's ship state (force/no-state-file skip the contract check). Only after a successful stamp, it deletes the plan run linked through this branch's execute state (its plan-<slug>-<ts>.json and .evidence directory) when the ship report ship-<runId>-report.<md|json> exists; force and no-state-file never delete it. Before it deletes the plan run, it copies the explorer summary into ship state planExploreSummary and the plan review rounds (when the plan run has any) into ship state planReviewRounds, in one ship state write. If the copy fails, the plan run stays and planRun.reason starts with "explorer summary and review rounds not saved: ". Fix the cause and call cleanup-pipeline again. The result's planRun is {deleted, runId?, reason?, exploreSummaryCount?, reviewRoundsCount?} with reason "run not stamped" | "no linked plan run" | "report not written" | "explorer summary and review rounds not saved: <error>. Fix the cause and call cleanup-pipeline again." | "remove failed: <error>". exploreSummaryCount and reviewRoundsCount are present only after the copy write succeeded: the number of entries ship state now holds in planExploreSummary and planReviewRounds. When flags.openspecChange names a change, the output holds openspec {change, stillActive, path}; when the change is still in openspec/changes/<change>/, the stamp write adds one decisions[] entry for step archive-openspec. When that report is skipped (an invalid change name, or a stat error other than a missing path), the output has no openspec key and holds warnings, a list with one "OpenSpec report skipped: <cause>" line; with no skip the warnings key is absent. Then an unconditional GC + per-run-directory sweep. Optional: detail.branch, detail.force, detail.ttlDays. Also closes the open instruction records of the run, in the stamp write only: pending becomes "not run" with outcome "step did not run", running becomes "failed" with outcome "result not recorded, not run again". A damaged instructions list closes no record and adds one warning; the action still completes.
- gc: Garbage-collect stale state files. Optional: detail.ttlDays, detail.dryRun.
- migrate: Migrate state between branches. Requires detail.from, detail.to.
- next: Return the next pending step. Optional: detail.branch, detail.stateFile.
- todos: List remaining todos for a step. Optional: step, detail.branch, detail.stateFile.
- history_record: Append a pipeline run record to .sdlc-v2/history/runs.jsonl (persistent, survives state-file GC). Requires detail.skill, detail.outcome ("success"|"failure"|"partial"). Optional: detail.ts (ISO timestamp, defaults to now), detail.branch, detail.duration_ms, detail.steps, detail.guardrail_hits, detail.deferred_issues, detail.version. For skill "ship" with detail.branch set, the row also gets plan_file, plan_started_at and plan_duration_ms from the linkedPlan of that branch's ship state when present; with no detail.branch the row gets no plan fields and no warning. Returns {ok, ts, next, planFields?, warnings?}: next is "The history row is written." (or a no-retry text when warnings is present), planFields echoes the plan fields written to the row (absent when none), and warnings names a ship state read error, a linkedPlan that is not an object or has a bad time, a step left out of phases (no name, a time that is not RFC 3339, an end before its start), wait_ms not saved (a sessionId that is not text, a wait log that cannot be read) or read in part, or a healing or deferredFindings value of the wrong JSON type. A warning never fails the call.
- deferred_add: Add a deferred item file to .sdlc-v2/items/ of the active worktree. Requires detail.id (stored as the key), detail.description. Optional: detail.created (defaults to now), detail.source, detail.priority ("high"|"medium"|"low", defaults to "medium"). An open item with the same key and new text gets a repeat file with the new lines only; with no new text no file is written. Returns {ok, id, key, changed, repeats, file, created, source, priority, description, warnings, next}: id is the item id of the root item, changed is true when the call wrote a file, repeats is the number of repeat files of the item after the call. file is the path of the item file that holds the text. key, created, source, priority and description are the stored values of that file, after the mask: for a repeat, description holds only the new lines. detail.merge, a value that is not a string, and an unknown priority are a DomainError, and nothing is written.
- deferred_list: List the open deferred items of .sdlc-v2/items/ of the active worktree, in full. Returns {issues, openCount, warnings, next}; each issue has id (the item id), key and repeats (absent when 0), and its description holds the text of the root item and of each repeat. openCount always counts every open item, also when detail.ids picks fewer items; next is always set. Optional: detail.ids (an array of 1 to `+fmt.Sprint(deferredListMaxIDs)+` non-empty strings, each an item id or a key) returns only those items, in input order, each once. A detail.ids that is not an array, has an element that is not a non-empty string, is empty or is too long gives a DomainError before any file is read. An id or a key that no open item has gives a DomainError that names each one, and returns no items. A file that cannot be read is named in warnings.
- deferred_propose_followups: Return the open deferred items of .sdlc-v2/items/ of the active worktree, grouped by priority, with a formatted display summary. Each group item has id (the item id), priority, source, created and title (the first non-blank line of the description, cut to `+fmt.Sprint(history.DeferredTitleMaxRunes)+` characters or fewer). A repeat counts with its root item. A file that cannot be read is named in warnings. Call deferred_list with detail.ids for the full items. Returns {openCount, groups, display, warnings, next}: next is always set, to that deferred_list call when 1 or more items are open, else to "No open deferred items. Nothing to file.".
- deferred_resolve: Delete the files of one deferred item. Requires detail.id (one item id or key). Returns {ok, id, key, deletedFiles, alreadyClosed, warnings, next}: id and key are the id and the key of the root item, and deletedFiles is the number of deleted files, repeats included. A file that the store skips is named in warnings. An item id with no file is ok, with alreadyClosed true, deletedFiles 0, the id of the call and an empty key. A file that cannot be read, a symlink or a directory is a DataError and stays. A key that names two items is a DomainError and deletes nothing. The id of a failure log entry is a DomainError and deletes nothing.
  Errors of the deferred actions: DomainError for a refused input, an unknown key or a key with two items; DataError for a file that cannot be read and for a full item directory; InfraError when the item directory cannot be read or written.
- log-cli: Append one CLI execution row (pipeline "ship") to the CLI evidence JSONL file. Requires: (none). Optional: detail.branch, detail.step, detail.command, detail.exitCode (integer, default 0), detail.outputHead. Returns {ok, action}. A failed append is an InfraError.`,
		mcpserver.Annotations{
			Title:       "Read or update ship run state",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in ShipStateIn) (any, error) {
			root, err := worktree.MainRoot()
			if err != nil {
				return nil, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
					Suggestion: "Check that the current directory is inside a git worktree with a valid " + paths.DataDir + " project root, then retry.",
					Cause:      err,
				}
			}
			workDir, err := worktree.ActiveRoot()
			if err != nil {
				workDir = root
			}
			return shipState(root, workDir, in, time.Now)
		},
	)
}
