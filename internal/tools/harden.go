package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/frontmatter"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// hardenPluginRepoURL is harden-prepare.js's PLUGIN_REPO_URL literal.
// Deliberately NOT shared with error_report.go's errorReportTargetRepo
// constant — source keeps the two independent so each script has a single,
// locally-visible source of truth (source comment, confirmed in fact
// sheet); the Go port preserves that separation.
const hardenPluginRepoURL = "https://github.com/rnagrodzki/sdlc-plugin"

// hardenIssueNumberRe validates --from-issue as a bare positive integer
// (digits only, not all zeros), mirroring source's defense-in-depth regex
// check (the argv-array gh call below already avoids shell metacharacter
// parsing on its own).
var hardenIssueNumberRe = regexp.MustCompile(`^0*[1-9]\d*$`)

// ---------------------------------------------------------------------------
// Input / Output
// ---------------------------------------------------------------------------

// HardenPrepareIn is prepare_orchestrator's harden-mode input.
// FailureText/Skill are required (checked after --from-issue processing,
// since an issue body can supply FailureText); all other string fields are
// optional with empty-string defaults, matching source's `!= null` checks.
type HardenPrepareIn struct {
	FailureText string `json:"failureText"`
	Skill       string `json:"skill"`

	Step       string `json:"step,omitempty"`
	Operation  string `json:"operation,omitempty"`
	ExitCode   string `json:"exitCode,omitempty"`
	ErrorType  string `json:"errorType,omitempty"`
	UserIntent string `json:"userIntent,omitempty"`
	ArgsString string `json:"argsString,omitempty"`

	// FromIssue, when set, is mutually exclusive with FailureText (R19):
	// the manifest's failure.text is populated from the issue body instead.
	FromIssue string `json:"fromIssue,omitempty"`

	// SkipConfigCheck skips the config-version gate (configmigrate.Verify). Source:
	// ensureConfigVersion(cwdForVerify, { skip: skipConfigCheck, ... }).
	SkipConfigCheck bool `json:"skipConfigCheck,omitempty"`

	// catalog lists the registered MCP tools for the dead-reference scan. It
	// is unexported, so it is not in the input schema; the prepare_orchestrator
	// handler sets it. A nil catalog skips the tool and action checks.
	catalog toolCatalog
}

// HardenPrepareOut is hardenPrepare's result: the path to the written
// manifest (the orchestrator agent reads the manifest by file) plus a set of the manifest's top-level fields
// mirrored inline (R7), so callers that only need small/cheap fields (the
// failure preview, surface/guardrail/dimension counts, branch) can read them
// from the tool result instead of re-opening the manifest file. The full
// manifest — surface arrays, pipeline state, CLI evidence, history — is still
// only available by reading ManifestPath; this struct intentionally does not
// duplicate those larger sections.
type HardenPrepareOut struct {
	// ManifestPath is kept for the orchestrator agent, which still consumes
	// the full manifest file.
	ManifestPath string `json:"manifestPath"`

	// Failure mirrors hardenManifest.Failure verbatim.
	Failure hardenFailure `json:"failure"`
	// ClassificationHint mirrors hardenManifest.ClassificationHint verbatim.
	ClassificationHint *string `json:"classificationHint"`

	// Surfaces lists the IDs of surfaces that loaded at least one item:
	// any of "plan-guardrails", "execute-guardrails", "review-dimensions",
	// "copilot-instructions", "error-report-skill", "skill-recommendation".
	Surfaces []string `json:"surfaces"`
	// GuardrailCount is len(planGuardrails) + len(executeGuardrails).
	GuardrailCount int `json:"guardrailCount"`
	// DimensionCount is len(reviewDimensions).
	DimensionCount int `json:"dimensionCount"`
	// SkillRecommendationCount is len(skillRecommendations). The
	// recommendations themselves are not mirrored here (same "cheap summary
	// only" rule as the rest of this struct's doc comment) — the orchestrator
	// reads the full list from manifestPath's surfaces.skillRecommendations.
	SkillRecommendationCount int `json:"skillRecommendationCount"`
	// PreflightFindingCount is len(preflightFindings). The findings
	// themselves are not mirrored here — the orchestrator reads the full list
	// from manifestPath's preflightFindings.
	PreflightFindingCount int `json:"preflightFindingCount"`
	// DeadReferenceSkips mirrors surfaces.deadReferenceSkips. It is not on
	// the wire: prepare_orchestrator adds it to Next, so the skill can show
	// the user which dead-reference checks did not run.
	DeadReferenceSkips []string `json:"-"`

	// Branch mirrors hardenManifest.Repository.Branch verbatim.
	Branch string `json:"branch"`

	// CustomInstructions mirrors hardenManifest.CustomInstructions verbatim.
	// The skill prints it from the tool result, so it needs no manifest read.
	CustomInstructions map[string][]string `json:"customInstructions"`

	// Summary is a deterministic one-line triage string: skill/step plus
	// surface/guardrail/dimension counts and the load-error count. It is
	// assembled from already-known fields, not generated prose.
	Summary string `json:"summary"`
}

// ---------------------------------------------------------------------------
// Manifest shape (source: harden-prepare.js lines 286-318)
// ---------------------------------------------------------------------------

type hardenFailure struct {
	Text       string  `json:"text"`
	Skill      string  `json:"skill"`
	Step       string  `json:"step"`
	Operation  string  `json:"operation"`
	ExitCode   *string `json:"exitCode"`
	ErrorType  string  `json:"errorType"`
	UserIntent string  `json:"userIntent"`
	ArgsString string  `json:"argsString"`
}

type reviewDimensionMeta struct {
	Name        string   `json:"name"`
	Severity    string   `json:"severity"`
	Description string   `json:"description"`
	Triggers    []string `json:"triggers"`
	Model       string   `json:"model"`
	Path        string   `json:"path"`
}

type copilotInstruction struct {
	ApplyTo string `json:"applyTo"`
	Name    string `json:"name"`
	Path    string `json:"path"`
}

type hardenSurfaces struct {
	PlanGuardrails       []surfaceGuardrail    `json:"planGuardrails"`
	ExecuteGuardrails    []surfaceGuardrail    `json:"executeGuardrails"`
	ReviewDimensions     []reviewDimensionMeta `json:"reviewDimensions"`
	CopilotInstructions  []copilotInstruction  `json:"copilotInstructions"`
	ErrorReportSkillPath string                `json:"errorReportSkillPath"`
	// SkillRecommendations is advisory-only, like ErrorReportSkillPath: it is
	// not an edit-proposal surface with a targetFile the orchestrator can
	// patch, just additional context (mined recurring learnings patterns) the
	// orchestrator can use the same way it already uses history.recentRuns —
	// see computeSkillRecommendations.
	SkillRecommendations []SkillRecommendation `json:"skillRecommendations"`
	// DeadReferences lists the path, tool, action, flag and step names in the
	// rules that do not exist (see scanDeadReferences). Never null.
	DeadReferences []deadReference `json:"deadReferences"`
	// DeadReferencesTruncated is the count of dead references past the first
	// 200, which the list leaves out.
	DeadReferencesTruncated int `json:"deadReferencesTruncated,omitempty"`
	// DeadReferenceSkips holds one sentence for each check of the scan that
	// did not run. Never null.
	DeadReferenceSkips []string `json:"deadReferenceSkips"`
}

// SkillRecommendation describes one candidate new skill or agent, mined from
// a recurring learnings pattern via learnings_log's "stats" action.
type SkillRecommendation struct {
	Suggested    string `json:"suggested"`
	Reason       string `json:"reason"`
	PatternCount int    `json:"patternCount"`
	Priority     string `json:"priority"` // high|medium|low
}

// hardenShipState / hardenExecuteState mirror readPipelineState()'s field
// selection exactly (source lines 100-131). CurrentStep is `any` because
// source does `data.X || null`, which passes the original JSON value
// through unchanged (string, number, or object) rather than coercing to a
// fixed type — only falsy values collapse to null. LastFailedStep/
// FailedTask/FailedWave are typed fields: each has exactly one
// dedicated writer (ship_state.go / execute_state.go), so their Go type is
// known and asserted directly instead of passed through as `any`.
type hardenShipState struct {
	Paused         bool   `json:"paused"`
	CurrentStep    any    `json:"currentStep"`
	LastFailedStep string `json:"lastFailedStep,omitempty"`
}

type hardenExecuteState struct {
	FailedTask string `json:"failedTask,omitempty"`
	FailedWave int    `json:"failedWave,omitempty"`
}

// hardenPipeline.Issues merges the issues[] accumulator (StateIssue, defined
// in execute_state.go) from both the ship-state and execute-state files
// found by readHardenPipelineState, ship first then execute, in the order
// each was appended on disk. Nil/omitted when neither state carries any
// issues, so older state files without issues[] round-trip unchanged
// (backward compatible).
type hardenPipeline struct {
	ShipState    *hardenShipState    `json:"shipState"`
	ExecuteState *hardenExecuteState `json:"executeState"`
	Issues       []StateIssue        `json:"issues,omitempty"`
}

type hardenRepository struct {
	Root              string `json:"root"`
	ContentRoot       string `json:"contentRoot"`
	Branch            string `json:"branch"`
	RecentDiffSummary string `json:"recentDiffSummary"`
}

// hardenHistory carries recent run records and open deferred issues from the
// persistent history store (.sdlc-v2/history/), providing the orchestrator
// with evidence of recurring patterns (e.g. same guardrail hit across 3+
// runs triggers severity escalation in proposals).
type hardenHistory struct {
	RecentRuns   []history.RunRecord     `json:"recentRuns,omitempty"`
	OpenDeferred []history.DeferredIssue `json:"openDeferred,omitempty"`
}

// hardenManifest is the JSON manifest that hardenPrepare writes for the
// harden orchestrator. It carries the failure, the hardening surfaces, the
// pipeline state, the repository context and the pre-flight findings.
type hardenManifest struct {
	Failure hardenFailure `json:"failure"`
	// classification_hint is deliberately snake_case (matches source
	// byte-for-byte), unlike every other camelCase manifest key.
	ClassificationHint *string             `json:"classification_hint"`
	Surfaces           hardenSurfaces      `json:"surfaces"`
	Pipeline           hardenPipeline      `json:"pipeline"`
	Repository         hardenRepository    `json:"repository"`
	CustomInstructions map[string][]string `json:"customInstructions"`
	History            *hardenHistory      `json:"history,omitempty"`
	CLIEvidence        []CLIEvidenceEntry  `json:"cliEvidence,omitempty"`
	PluginRepoURL      string              `json:"pluginRepoUrl"`
	Timestamp          string              `json:"timestamp"`
	Errors             []surfaceLoadError  `json:"errors"`
	// PreflightFindings lists every guardrail and review-dimension pre-flight
	// finding. Never null: an empty list when the rules are clean.
	PreflightFindings []preflightFinding `json:"preflightFindings"`
}

// ---------------------------------------------------------------------------
// Loaders 2-4 of 4 (loadGuardrails/surfaceGuardrail lives in guardrails.go)
// ---------------------------------------------------------------------------

// loadReviewDimensions is the Go port of harden-surfaces.js's
// loadReviewDimensions(projectRoot, errors). Per RULING 1 (orchestrator),
// this surface stays metadata-only — name/severity/description/triggers/
// model/path extracted from frontmatter — with no rendered instruction
// content and no dimensions.ToInstructions call, mirroring source exactly.
//
// dimensions.Load already returns (nil, nil) when the directory is
// missing, matching source's `if (!fs.existsSync(dir)) return [];` with no
// error pushed. A directory-read failure is reported once under the
// "review-dimensions" surface; a per-file frontmatter/read failure is
// reported per file and that file is skipped (source: try/catch per
// iteration, loop continues).
func loadReviewDimensions(contentRoot string, errs *[]surfaceLoadError) []reviewDimensionMeta {
	dir := filepath.Join(contentRoot, paths.DataDir, paths.ReviewDimensionsSubdir)
	dims, err := dimensions.Load(dir)
	if err != nil {
		*errs = append(*errs, surfaceLoadError{
			Surface: "review-dimensions",
			Message: fmt.Sprintf("readdir failed: %s", err.Error()),
		})
		return []reviewDimensionMeta{}
	}

	out := make([]reviewDimensionMeta, 0, len(dims))
	for _, d := range dims {
		if d.Err != nil {
			if errors.Is(d.Err, frontmatter.ErrNoFrontmatter) {
				*errs = append(*errs, surfaceLoadError{
					Surface: "review-dimensions",
					Message: fmt.Sprintf("Missing frontmatter: %s", d.File),
				})
			} else {
				*errs = append(*errs, surfaceLoadError{
					Surface: "review-dimensions",
					Message: fmt.Sprintf("Read/parse failed for %s: %s", d.File, d.Err.Error()),
				})
			}
			continue
		}
		out = append(out, reviewDimensionMeta{
			Name:        stringOrDefault(d.Meta["name"], ""),
			Severity:    stringOrDefault(d.Meta["severity"], ""),
			Description: stringOrDefault(d.Meta["description"], ""),
			Triggers:    anySliceToStrings(d.Meta["triggers"]),
			Model:       stringOrDefault(d.Meta["model"], ""),
			Path:        filepath.Join(dir, d.File),
		})
	}
	return out
}

// loadCopilotInstructions is the Go port of harden-surfaces.js's
// loadCopilotInstructions(projectRoot, errors): reads every
// *.instructions.md file under .github/instructions and extracts only
// {applyTo, name, path}. Unlike loadReviewDimensions, a missing frontmatter
// block here is NOT an error — source defaults to an empty frontmatter map
// (`fmRaw ? parseSimpleYaml(fmRaw) : {}`) and still emits the entry.
func loadCopilotInstructions(contentRoot string, errs *[]surfaceLoadError) []copilotInstruction {
	dir := dimensions.MirrorDir(contentRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []copilotInstruction{}
		}
		*errs = append(*errs, surfaceLoadError{
			Surface: "copilot-instructions",
			Message: fmt.Sprintf("readdir failed: %s", err.Error()),
		})
		return []copilotInstruction{}
	}

	out := make([]copilotInstruction, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, dimensions.MirrorSuffix) {
			continue
		}
		filePath := filepath.Join(dir, name)
		content, readErr := os.ReadFile(filePath)
		if readErr != nil {
			*errs = append(*errs, surfaceLoadError{
				Surface: "copilot-instructions",
				Message: fmt.Sprintf("Read failed for %s: %s", name, readErr.Error()),
			})
			continue
		}
		meta, _, fmErr := frontmatter.Parse(content)
		if fmErr != nil {
			if !errors.Is(fmErr, frontmatter.ErrNoFrontmatter) {
				*errs = append(*errs, surfaceLoadError{
					Surface: "copilot-instructions",
					Message: fmt.Sprintf("Read failed for %s: %s", name, fmErr.Error()),
				})
				continue
			}
			meta = map[string]any{}
		}
		out = append(out, copilotInstruction{
			ApplyTo: stringOrDefault(meta["applyTo"], ""),
			Name:    strings.TrimSuffix(name, dimensions.MirrorSuffix),
			Path:    filePath,
		})
	}
	return out
}

// findPluginRootFrom walks up from start looking for a directory
// containing .claude-plugin/plugin.json. It is a deliberately simplified,
// single-strategy stand-in for internal/hooks's unexported
// resolvePluginRoot (which has a fuller 3-tier exe-dir/cwd/
// scan-~/.claude/plugins strategy) — not exported, and too large to
// duplicate in full. resolveErrorReportSkill's use case
// is low-stakes and soft-fail-only (a single manifest field, non-fatal on
// failure), so this simpler version is a proportionate substitute; flagged
// as a known simplification relative to session_start.go's precedent.
func findPluginRootFrom(start string) (string, bool) {
	dir := start
	for {
		if _, err := os.Stat(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// resolveErrorReportSkill is the Go port of harden-surfaces.js's
// resolveErrorReportSkill(projectRoot, errors). It resolves the plugin's own
// shipped skills/error-report/SKILL.md, never a path in the caller's
// project. (The JS source pointed at a REFERENCE.md that the plugin does
// not ship, which made this surface always record a load error.)
//
// It checks CLAUDE_PLUGIN_ROOT first: Claude Code sets it for plugin MCP
// servers, and the installed binary runs from ~/.sdlc-cache/bin, far from
// the plugin tree. Without it, this walks up from the running executable's
// directory (falling back to the working directory) looking for the
// plugin's own .claude-plugin/plugin.json.
func resolveErrorReportSkill(errs *[]surfaceLoadError) string {
	const relPath = "skills/error-report/SKILL.md"

	if pluginRoot := os.Getenv("CLAUDE_PLUGIN_ROOT"); pluginRoot != "" {
		candidate := filepath.Join(pluginRoot, filepath.FromSlash(relPath))
		if _, err := os.Stat(candidate); err == nil {
			if abs, err := filepath.Abs(candidate); err == nil {
				return abs
			}
			return candidate
		}
	}

	start := ""
	if exe, err := os.Executable(); err == nil {
		start = filepath.Dir(exe)
	} else if cwd, cerr := os.Getwd(); cerr == nil {
		start = cwd
	}
	if start == "" {
		*errs = append(*errs, surfaceLoadError{
			Surface: "error-report-skill",
			Message: fmt.Sprintf("%s not found (unable to resolve plugin root)", relPath),
		})
		return ""
	}

	root, ok := findPluginRootFrom(start)
	if !ok {
		*errs = append(*errs, surfaceLoadError{
			Surface: "error-report-skill",
			Message: fmt.Sprintf("%s not found (plugin root not located from %s)", relPath, start),
		})
		return ""
	}

	resolved := filepath.Join(root, filepath.FromSlash(relPath))
	if _, err := os.Stat(resolved); err != nil {
		*errs = append(*errs, surfaceLoadError{
			Surface: "error-report-skill",
			Message: fmt.Sprintf("%s not found at %s", relPath, resolved),
		})
		return ""
	}
	if abs, err := filepath.Abs(resolved); err == nil {
		return abs
	}
	return resolved
}

// hardenCLIEvidenceLimit caps how many active-branch CLI evidence entries
// the harden manifest carries.
const hardenCLIEvidenceLimit = 20

// skillRecommendationMinCount is the minimum recurrence count a mined
// learnings pattern (learningsItemStats' TopPatterns) must reach before it is
// surfaced as a skill/agent recommendation — a one-off lesson is not yet a
// signal worth proposing new tooling for.
const skillRecommendationMinCount = 3

// skillRecommendationPriority maps a pattern's recurrence count to a
// priority bucket. Thresholds are deliberately coarse — this is a heuristic
// triage aid for the orchestrator, not a scored ranking.
func skillRecommendationPriority(count int) string {
	switch {
	case count >= 6:
		return "high"
	case count >= 4:
		return "medium"
	default:
		return "low"
	}
}

// computeSkillRecommendations is the skill-recommendation surface's loader,
// following the same shape as loadReviewDimensions/loadCopilotInstructions:
// populate a manifest field, record a surfaceLoadError on failure and one for
// each item file that was skipped (the counts then miss it), and return an empty (never nil) slice so the surface contributes nothing to
// surfaceIDs when it finds nothing.
//
// It sources learningsItemStats (learnings.go, same package) — the Go function
// backing learnings_log's "stats" action — for recurring mined "Rule: ..."
// lessons and turns each one recurring at least skillRecommendationMinCount
// times into a candidate skill/agent recommendation. The failure log entries
// are item files of the active worktree, so the caller passes contentRoot.
// learningsItemStats gives zero counts for a missing or empty item directory;
// this function relies on that so a project with no learnings yet yields zero
// recommendations, not a crash or a broken surface.
func computeSkillRecommendations(worktreeRoot string, errs *[]surfaceLoadError) []SkillRecommendation {
	out, err := learningsItemStats(worktreeRoot)
	if err != nil {
		*errs = append(*errs, surfaceLoadError{
			Surface: "skill-recommendation",
			Message: fmt.Sprintf("learnings stats failed: %s", err.Error()),
		})
		return []SkillRecommendation{}
	}
	for _, w := range out.Warnings {
		*errs = append(*errs, surfaceLoadError{Surface: "skill-recommendation", Message: w})
	}
	if out.Stats == nil {
		return []SkillRecommendation{}
	}

	recs := make([]SkillRecommendation, 0, len(out.Stats.TopPatterns))
	for _, p := range out.Stats.TopPatterns {
		if p.Count < skillRecommendationMinCount {
			continue
		}
		recs = append(recs, SkillRecommendation{
			Suggested:    fmt.Sprintf("skill or guardrail addressing: %s", p.Pattern),
			Reason:       fmt.Sprintf("Recurring learnings pattern seen %d times (last seen %s)", p.Count, orDash(p.LastSeen)),
			PatternCount: p.Count,
			Priority:     skillRecommendationPriority(p.Count),
		})
	}
	return recs
}

// anySliceToStrings extracts the string elements of a decoded-JSON `[]any`
// value, matching source's `Array.isArray(fm.triggers) ? fm.triggers : []`
// for the common case (a string array); a non-array value or non-string
// element yields an empty result / is dropped rather than erroring, since
// this is best-effort metadata, not a validated field.
func anySliceToStrings(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// R16 dimension pre-flight (harden-prepare.js lines 253-268, dimensions half;
// guardrails half lives in guardrails.go's guardrailsPreflight)
// ---------------------------------------------------------------------------

// dimensionsPreflight validates every review-dimension file under
// <contentRoot>/.sdlc-v2/review-dimensions using dimensions.Load/Validate and
// returns each message as one preflightFinding with surface
// review-dimensions and the severity of classifyDimensionMessage. A file
// that does not parse is a finding too, not an error. The finding id is the
// frontmatter name. It falls back to the file name without ".md" when the
// name is missing or an empty string. A missing directory gives no findings.
// A directory that cannot be read is an InfraError.
func dimensionsPreflight(contentRoot string) ([]preflightFinding, error) {
	dir := filepath.Join(contentRoot, paths.DataDir, paths.ReviewDimensionsSubdir)
	dims, err := dimensions.Load(dir)
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("read review dimensions: %s", err.Error()),
			Suggestion: "Check read permission on .sdlc-v2/review-dimensions/, then retry prepare_orchestrator with mode harden.",
			Cause:      err,
		}
	}
	var out []preflightFinding
	for _, d := range dims {
		id := strings.TrimSuffix(d.File, ".md")
		if name, ok := d.Meta["name"].(string); ok && name != "" {
			id = name
		}
		for _, msg := range dimensions.Validate(d) {
			_, sev := classifyDimensionMessage(msg)
			out = append(out, preflightFinding{
				Surface:  "review-dimensions",
				ID:       id,
				File:     path.Join(paths.DataDir, paths.ReviewDimensionsSubdir, d.File),
				Severity: sev,
				Message:  msg,
				Fix:      "",
			})
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Pipeline state (harden-prepare.js lines 96-131; branch-agnostic per
// state.FindAny, see Open Question 4 / RULING 4)
// ---------------------------------------------------------------------------

// orNil mirrors JS's `x || null`: a JS-falsy decoded value (nil, false, 0,
// "", empty map/slice — see jsFalsyLocal in validators.go) collapses to
// nil; anything else passes through unchanged, preserving its original
// JSON type rather than coercing it.
func orNil(v any) any {
	if jsFalsyLocal(v) {
		return nil
	}
	return v
}

// stringField type-asserts data[key] to string, returning "" for anything
// else (missing key, nil, or a non-string JSON value).
func stringField(data map[string]any, key string) string {
	s, _ := data[key].(string)
	return s
}

// intField type-asserts data[key] to int. JSON numbers always decode to
// float64 (state.FindAny re-parses from disk on every call), so that is the
// only numeric case handled; anything else returns 0.
func intField(data map[string]any, key string) int {
	if f, ok := data[key].(float64); ok {
		return int(f)
	}
	return 0
}

// extractStateIssues type-asserts data["issues"] into []StateIssue via a
// JSON marshal/unmarshal round-trip — the inverse of execAppendIssue's own
// round-trip, and the same idiom since state.FindAny always hands back
// issues[] entries as []any of map[string]any. Missing key, wrong shape, or
// any marshal/unmarshal error all yield nil (no issues), never an error:
// mirrors readHardenPipelineState's existing fail-open behavior for state.
func extractStateIssues(data map[string]any) []StateIssue {
	raw, ok := data["issues"]
	if !ok || raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var issues []StateIssue
	if err := json.Unmarshal(b, &issues); err != nil {
		return nil
	}
	return issues
}

// readHardenPipelineState is the Go port of harden-prepare.js's
// readPipelineState(): looks up the most recent ship/execute state file
// project-wide (state.FindAny — no branch filter, matching source's
// detectResumeState({prefix}) call with no branch argument) and extracts
// only the fields the manifest needs. A missing file or a read/parse
// failure both leave the corresponding state nil — source only logs the
// latter to stderr, it does not surface it as a manifest or surface-load
// error, so neither case is recorded in errs here. The issues[] accumulator
// is merged from both state files, ship first then execute.
func readHardenPipelineState(root string) (*hardenShipState, *hardenExecuteState, []StateIssue) {
	var issues []StateIssue

	var shipState *hardenShipState
	if st, err := state.FindAny(root, "ship"); err == nil && st != nil {
		shipState = &hardenShipState{
			Paused:         !jsFalsyLocal(st.Data["paused"]),
			CurrentStep:    orNil(st.Data["currentStep"]),
			LastFailedStep: stringField(st.Data, "lastFailedStep"),
		}
		issues = append(issues, extractStateIssues(st.Data)...)
	}

	var executeState *hardenExecuteState
	if st, err := state.FindAny(root, "execute"); err == nil && st != nil {
		executeState = &hardenExecuteState{
			FailedTask: stringField(st.Data, "failedTask"),
			FailedWave: intField(st.Data, "failedWave"),
		}
		issues = append(issues, extractStateIssues(st.Data)...)
	}

	return shipState, executeState, issues
}

// ---------------------------------------------------------------------------
// activeWorktreeRootSafe: thin fail-open wrapper around worktree.ActiveRoot
// ---------------------------------------------------------------------------

// activeWorktreeRootSafe mirrors source's resolveActiveWorktreeSafe(): try
// the active worktree root, fall back to the working directory, fall back
// to "" — never erroring. internal/worktree.ActiveRoot itself deliberately
// does NOT fail open (package doc comment, confirmed), and internal/tools
// has no shared "Safe" helper (that pattern only exists, unexported, in
// internal/hooks/session_start.go), so this is a small local copy of the
// same fail-open shape, scoped to this package.
func activeWorktreeRootSafe() string {
	if root, err := worktree.ActiveRoot(); err == nil {
		return root
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return ""
}

// ---------------------------------------------------------------------------
// gh issue view (R19 --from-issue)
// ---------------------------------------------------------------------------

type ghIssueViewResult struct {
	Body   string `json:"body"`
	Labels []any  `json:"labels"`
	Title  string `json:"title"`
}

// issueLabelNames extracts label names from a gh issue view --json labels
// result, matching source's `labels.map(l => typeof l === 'string' ? l :
// l.name)` — an element is either a bare label-name string or an
// {name: string, ...} object, depending on the gh version/output shape.
func issueLabelNames(raw []any) []string {
	names := make([]string, 0, len(raw))
	for _, l := range raw {
		switch v := l.(type) {
		case string:
			names = append(names, v)
		case map[string]any:
			if n, ok := v["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// hardenPrepare
// ---------------------------------------------------------------------------

// hardenPrepare is the Go port of harden-prepare.js's main(). root is the
// main worktree (pipeline state, skill recommendations); contentRoot is the
// active worktree (guardrails, dimensions, copilot instructions — #474).
func hardenPrepare(root, contentRoot string, in HardenPrepareIn) (HardenPrepareOut, error) {
	// Config-version gate: refuse an out-of-date config.toml unless the caller
	// passed skipConfigCheck.
	if !in.SkipConfigCheck {
		if err := configmigrate.Verify(root); err != nil {
			return HardenPrepareOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("config-version: %s", err.Error()),
				Suggestion: "Run the migrate tool to bring the project's config up to date, or pass skipConfigCheck: true once it's already verified, then retry prepare_orchestrator with mode harden.",
				Cause:      err,
			}
		}
	}

	hasFailureText := strings.TrimSpace(in.FailureText) != ""
	hasFromIssue := strings.TrimSpace(in.FromIssue) != ""

	// R19 — --from-issue mutual exclusion with --failure-text.
	if hasFailureText && hasFromIssue {
		return HardenPrepareOut{}, &mcpserver.DomainError{
			Msg:        "--failure-text and --from-issue are mutually exclusive — provide one or the other, not both",
			Suggestion: "If you already have the failure text, drop fromIssue; if you're citing a GitHub issue, drop failureText and pass fromIssue with just the issue number.",
		}
	}

	failureText := in.FailureText
	var classificationHint *string

	// R19 — fetch issue body when --from-issue is used.
	if hasFromIssue {
		issueNum := strings.TrimSpace(in.FromIssue)
		if !hardenIssueNumberRe.MatchString(issueNum) {
			return HardenPrepareOut{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("--from-issue: invalid issue number %q — must be a positive integer", issueNum),
				Suggestion: "Strip any '#' or URL prefix from fromIssue and pass only the digits, e.g. fromIssue: \"123\".",
			}
		}

		out, err := execx.Run("gh", []string{"issue", "view", issueNum, "--json", "body,labels,title"}, execx.Options{Dir: root})
		if err != nil {
			return HardenPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("--from-issue %s: gh issue view failed: %s", issueNum, err.Error()),
				Suggestion: fmt.Sprintf("Verify issue #%s exists in this repo and that gh auth status shows an authenticated account, then retry prepare_orchestrator (mode harden) with fromIssue.", issueNum),
				Cause:      err,
			}
		}

		var issueJSON ghIssueViewResult
		if jsonErr := json.Unmarshal([]byte(out), &issueJSON); jsonErr != nil {
			return HardenPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("--from-issue %s: gh issue view returned invalid JSON: %s", issueNum, jsonErr.Error()),
				Suggestion: fmt.Sprintf("Run gh issue view %s --json body,labels,title directly to inspect the raw output; an outdated gh CLI version is the usual cause of an unexpected JSON shape.", issueNum),
				Cause:      jsonErr,
			}
		}

		failureText = issueJSON.Body
		if containsStr(issueLabelNames(issueJSON.Labels), "mcp-failure") {
			hint := "plugin-defect"
			classificationHint = &hint
		}
	}

	// Required-field check happens AFTER --from-issue processing, so an
	// empty issue body can still trigger "Missing required field: failureText".
	var missing []string
	if strings.TrimSpace(failureText) == "" {
		missing = append(missing, "failureText")
	}
	if strings.TrimSpace(in.Skill) == "" {
		missing = append(missing, "skill")
	}
	if len(missing) > 0 {
		msgs := make([]string, len(missing))
		for i, m := range missing {
			msgs[i] = "Missing required field: " + m
		}
		return HardenPrepareOut{}, &mcpserver.DomainError{
			Msg:        strings.Join(msgs, "; "),
			Suggestion: fmt.Sprintf("Supply %s in the prepare_orchestrator call (mode harden); failureText may come from fromIssue's issue body instead.", strings.Join(missing, " and ")),
		}
	}

	// R16 — pre-flight findings go into the manifest. Only a read or parse
	// error of the config, or a review-dimensions directory that cannot be
	// read, stops the run (no repair without a parsed rule set). No manifest
	// file is written in that case.
	preflight, err := guardrailsPreflight(contentRoot)
	if err != nil {
		return HardenPrepareOut{}, err
	}
	dims, err := dimensionsPreflight(contentRoot)
	if err != nil {
		return HardenPrepareOut{}, err
	}
	preflight = append(preflight, dims...)
	if preflight == nil {
		preflight = []preflightFinding{}
	}

	// The loader runs after the config-version gate and after pre-flight, which reads the
	// same config.toml. A pre-v5 legacy layout is therefore rejected earlier,
	// with its own message, and never reaches the loader's read-error branch.
	customInstructions, err := loadHardenInstructions(contentRoot)
	if err != nil {
		return HardenPrepareOut{}, err
	}

	// Load all five surfaces deterministically (R4).
	loadErrs := []surfaceLoadError{}
	planGuardrails := loadSurfaceGuardrails(contentRoot, "plan", &loadErrs)
	executeGuardrails := loadSurfaceGuardrails(contentRoot, "execute", &loadErrs)
	reviewDimensions := loadReviewDimensions(contentRoot, &loadErrs)
	copilotInstructions := loadCopilotInstructions(contentRoot, &loadErrs)
	errorReportSkillPath := resolveErrorReportSkill(&loadErrs)
	skillRecommendations := computeSkillRecommendations(contentRoot, &loadErrs)
	deadRefs, deadTrunc, deadSkips := scanDeadReferences(contentRoot, hardenSurfaces{PlanGuardrails: planGuardrails,
		ExecuteGuardrails: executeGuardrails, ReviewDimensions: reviewDimensions, CopilotInstructions: copilotInstructions}, in.catalog)

	shipState, executeState, pipelineIssues := readHardenPipelineState(root)

	branch, _ := gitx.CurrentBranch(contentRoot)
	recentDiffSummary, _ := execx.Run("git", []string{"diff", "--shortstat", "HEAD~1..HEAD"}, execx.Options{Dir: contentRoot})

	// Filter to the active branch first, then keep the last 20, so noise
	// from other branches in the shared log cannot crowd out this branch.
	cliEvidence, cliEvidenceErr := readAllCLIEvidence(root)
	if cliEvidenceErr != nil {
		loadErrs = append(loadErrs, surfaceLoadError{
			Surface: "cli-evidence",
			Message: fmt.Sprintf("read failed: %s", cliEvidenceErr.Error()),
		})
	}
	var branchCLIEvidence []CLIEvidenceEntry
	for _, e := range cliEvidence {
		if branch == "" || e.Branch == branch {
			branchCLIEvidence = append(branchCLIEvidence, e)
		}
	}
	if len(branchCLIEvidence) > hardenCLIEvidenceLimit {
		branchCLIEvidence = branchCLIEvidence[len(branchCLIEvidence)-hardenCLIEvidenceLimit:]
	}

	var exitCode *string
	if in.ExitCode != "" {
		v := in.ExitCode
		exitCode = &v
	}

	manifest := hardenManifest{
		Failure: hardenFailure{
			Text:       failureText,
			Skill:      strings.TrimSpace(in.Skill),
			Step:       strings.TrimSpace(in.Step),
			Operation:  strings.TrimSpace(in.Operation),
			ExitCode:   exitCode,
			ErrorType:  strings.TrimSpace(in.ErrorType),
			UserIntent: in.UserIntent,
			ArgsString: in.ArgsString,
		},
		ClassificationHint: classificationHint,
		Surfaces: hardenSurfaces{
			PlanGuardrails:          planGuardrails,
			ExecuteGuardrails:       executeGuardrails,
			ReviewDimensions:        reviewDimensions,
			CopilotInstructions:     copilotInstructions,
			ErrorReportSkillPath:    errorReportSkillPath,
			SkillRecommendations:    skillRecommendations,
			DeadReferences:          deadRefs,
			DeadReferencesTruncated: deadTrunc,
			DeadReferenceSkips:      deadSkips,
		},
		Pipeline: hardenPipeline{
			ShipState:    shipState,
			ExecuteState: executeState,
			Issues:       pipelineIssues,
		},
		Repository: hardenRepository{
			Root:              root,
			ContentRoot:       contentRoot,
			Branch:            branch,
			RecentDiffSummary: recentDiffSummary,
		},
		CustomInstructions: customInstructions,
		CLIEvidence:        branchCLIEvidence,
		PluginRepoURL:      hardenPluginRepoURL,
		Timestamp:          time.Now().UTC().Format(time.RFC3339),
		Errors:             loadErrs,
		PreflightFindings:  preflight,
	}

	tmpDir, err := scratchMkdirTemp(root, "sdlc-harden-")
	if err != nil {
		return HardenPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("create temp dir: %s", err.Error()),
			Suggestion: scratchSuggestion(err, "Check disk space and write permission on .sdlc-v2/scratch/ of the main worktree, then retry prepare_orchestrator with mode harden."),
			Cause:      err,
		}
	}
	manifestPath := filepath.Join(tmpDir, "manifest.json")
	if err := fsx.AtomicWriteJSON(manifestPath, manifest); err != nil {
		return HardenPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write manifest: %s", err.Error()),
			Suggestion: "Check write permission on the scratch folder named in the error above and free disk space, then retry prepare_orchestrator with mode harden.",
			Cause:      err,
		}
	}

	surfaceIDs := []string{}
	if len(planGuardrails) > 0 {
		surfaceIDs = append(surfaceIDs, "plan-guardrails")
	}
	if len(executeGuardrails) > 0 {
		surfaceIDs = append(surfaceIDs, "execute-guardrails")
	}
	if len(reviewDimensions) > 0 {
		surfaceIDs = append(surfaceIDs, "review-dimensions")
	}
	if len(copilotInstructions) > 0 {
		surfaceIDs = append(surfaceIDs, "copilot-instructions")
	}
	if errorReportSkillPath != "" {
		surfaceIDs = append(surfaceIDs, "error-report-skill")
	}
	if len(skillRecommendations) > 0 {
		surfaceIDs = append(surfaceIDs, "skill-recommendation")
	}

	guardrailCount := len(planGuardrails) + len(executeGuardrails)
	dimensionCount := len(reviewDimensions)
	summary := fmt.Sprintf(
		"skill=%s step=%s guardrails=%d dimensions=%d surfaces=%d loadErrors=%d",
		manifest.Failure.Skill, orDash(manifest.Failure.Step), guardrailCount, dimensionCount, len(surfaceIDs), len(loadErrs),
	)

	return HardenPrepareOut{
		ManifestPath:             manifestPath,
		Failure:                  manifest.Failure,
		ClassificationHint:       manifest.ClassificationHint,
		Surfaces:                 surfaceIDs,
		GuardrailCount:           guardrailCount,
		DimensionCount:           dimensionCount,
		SkillRecommendationCount: len(skillRecommendations),
		PreflightFindingCount:    len(preflight),
		DeadReferenceSkips:       deadSkips,
		Branch:                   manifest.Repository.Branch,
		CustomInstructions:       manifest.CustomInstructions,
		Summary:                  summary,
	}, nil
}

// orDash returns "—" for an empty/blank string, otherwise s unchanged. Used
// only for building HardenPrepareOut.Summary's human-readable one-liner.
func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
