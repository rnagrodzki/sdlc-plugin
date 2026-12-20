package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/commstyle"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// plan_prepare / plan_mark
//
// Ports scripts/skill/plan.js: OpenSpec detection, guardrail loading,
// explore-pack discovery, and G17/lane/lens dispatch metadata for
// plan (plan_prepare), plus the --mark checkpoint-marker CLI mode
// (plan_mark). scripts/skill/plan-handoff-advisory.js is out of scope (a
// permanent no-op wrapper around a dead sidecar).
//
// plan_explore_prepare (scripts/skill/plan-explore.js) lives in
// plan_explore.go; buildExplorePack there is called in-process from
// planPrepareCore below: prepare runs inline, and the explore manifest is
// handed off by file.
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// plan_prepare types
// ---------------------------------------------------------------------------

// PlanPrepareIn is the input for the plan_prepare tool. UserPrompt is
// forwarded into the embedded explorePack (see buildExplorePack below) so
// keyword-scope and web-research-signal detection can run on it — the prior
// deliberate-empty-prompt ruling predates those two features, which degrade
// to no-ops without a prompt. plan_explore_prepare's separate UserPrompt
// field remains the primary way to exercise them explicitly.
type PlanPrepareIn struct {
	SkipConfigCheck    bool   `json:"skipConfigCheck" jsonschema_description:"Skips the config-version auto-migration gate normally run before preparing plan metadata. Set only when the caller has already verified or migrated the config."`
	FromOpenspec       string `json:"fromOpenspec" jsonschema_description:"Name of the openspec change to prepare plan metadata from (change validation, tasks inventory, explore-pack discovery). Empty when not planning from an openspec change."`
	ResolveTemplate    bool   `json:"resolveTemplate" jsonschema_description:"When true, resolves the active plan template (project override, else shipped default) and includes the full template resolution in the output. With runId, the call reuses that run and fails with a DomainError when the run is not found, is done, is stopped, or has no skillInvoked marker; it never starts a new run. Without runId, it reuses the active plan run of this branch, or starts a new run when there is none."`
	FromOpenspecDirect bool   `json:"fromOpenspecDirect" jsonschema_description:"True when the plan is being generated directly from an openspec change (no inline generation step). Combined with openspecStage to determine whether openspec routing is active."`
	OpenspecStage      bool   `json:"openspecStage,omitempty" jsonschema_description:"Plain JSON bool. True when the plan authors a new OpenSpec change and stages it. Example: true"`
	Lightweight        bool   `json:"lightweight" jsonschema_description:"Requests the lightweight complexity-routing path regardless of file count, adjusting dispatch metadata accordingly."`
	FileCount          int    `json:"fileCount" jsonschema_description:"Number of files the change is expected to touch, used with lightweight to compute complexity routing (pipeline mode)."`
	UserPrompt         string `json:"userPrompt" jsonschema_description:"User's plan request text, forwarded to buildExplorePack for keyword-scope and web-research-signal detection. Empty behaves identically to prior versions."`
	Resume             bool   `json:"resume,omitempty" jsonschema_description:"Boolean. Post-compact recovery: true reuses the plan run that runId names (else the active plan run of this branch) without resetting it, and always resolves the template (as if resolveTemplate were true). The saved userPrompt and routing flags replace the input values. With runId, fails with a DomainError when that run is not found, is done, is stopped, or has no skillInvoked marker. Without runId, fails when the branch has no active run. Example: true after the session context shows 'Active plan (post-compact):'."`
	RunID              string `json:"runId,omitempty" jsonschema_description:"Run ID from the first plan_prepare call of this session. Used only with resolveTemplate or resume: the call reuses this run, never the newest run of the branch. Omit it on the first call. Example: plan-main-20261026T084445Z"`
}

// OpenspecChangeInfo, OpenspecAuthoritative, and OpenspecInfo used to be
// defined here; they were relocated (verbatim, unexported
// functions and all) into internal/openspec/openspec.go, since
// internal/hooks' session-start handler needs the same filesystem-walking
// OpenSpec shape and could not reach unexported symbols in this package.
// These aliases keep every existing call site in this file (and the JSON
// output shape) unchanged.
type OpenspecChangeInfo = openspec.OpenspecChangeInfo
type OpenspecAuthoritative = openspec.OpenspecAuthoritative
type OpenspecInfo = openspec.OpenspecInfo

// FromOpenspecResult mirrors plan.js's hand-picked --from-openspec summary
// (a subset of validateChange()'s fields, keyed as "changeName" not "name",
// with no "errors" field — those get folded into the top-level Errors[]).
type FromOpenspecResult struct {
	Valid          bool    `json:"valid"`
	ChangeName     string  `json:"changeName"`
	HasProposal    bool    `json:"hasProposal"`
	DeltaSpecCount int     `json:"deltaSpecCount"`
	HasDesign      bool    `json:"hasDesign"`
	HasTasks       bool    `json:"hasTasks"`
	TasksDone      int     `json:"tasksDone"`
	TasksTotal     int     `json:"tasksTotal"`
	Stage          *string `json:"stage"`
	// DeltaSpecPaths lists every delta spec file of the change at any depth
	// under specs/, repo-relative (e.g. openspec/changes/x/specs/a/b/spec.md),
	// as reported by `openspec status`. Empty when validation failed.
	DeltaSpecPaths []string `json:"deltaSpecPaths"`
}

// TaskEntry mirrors lib/openspec.js's parseTasks() entry shape.
type TaskEntry struct {
	Ref    string `json:"ref"`
	Line   int    `json:"line"`
	Title  string `json:"title"`
	Indent int    `json:"indent"`
	Done   bool   `json:"done"`
}

// RequirementEntry mirrors lib/openspec.js's getRequirementInventory() entry shape.
type RequirementEntry struct {
	ReqID         string `json:"reqId"`
	Capability    string `json:"capability"`
	Type          string `json:"type"`
	Name          string `json:"name"`
	ScenarioCount int    `json:"scenarioCount"`
}

// OpenspecContext mirrors plan.js's openspecContext accumulator. Requirements
// and RequirementsError are always present here (nil renders as JSON null)
// even though plan.js only adds those two keys inside the --from-openspec +
// valid-change branch; see RULING in the task report.
type OpenspecContext struct {
	Tasks             []TaskEntry        `json:"tasks"`
	TasksUpdated      int                `json:"tasksUpdated"`
	Requirements      []RequirementEntry `json:"requirements"`
	RequirementsError *string            `json:"requirementsError"`
}

// GuardrailItem is a single "plan" config-section guardrail entry.
// Guardrails are read as raw JSON objects (config.ReadSection has no fixed
// schema for them, and neither does plan.js — it passes planConfig.guardrails
// through untouched), so PlanPrepareOut.Guardrails is []map[string]any rather
// than a fixed struct.

// PlanTemplate mirrors plan.js's planTemplate = { path: string|null }.
type PlanTemplate struct {
	Path *string `json:"path"`
}

// GithubHosting mirrors plan.js's buildGithubHosting() result shape.
type GithubHosting struct {
	Detected bool    `json:"detected"`
	Host     *string `json:"host"`
}

// Dispatch mirrors plan.js's g17Dispatch/intakeAuditDispatch output shape
// (the internal-only "error" field used for stderr warnings is dropped, same
// as plan.js's own final output.g17Dispatch narrowing at line 638).
type Dispatch struct {
	SubagentType       string  `json:"subagentType"`
	Model              string  `json:"model"`
	PromptTemplatePath *string `json:"promptTemplatePath"`
}

// maxReviewRounds is the Step 5 review-loop limit. After round
// maxReviewRounds with open blocking issues, the skill asks the user
// (AskUserQuestion) instead of starting another round.
const maxReviewRounds = 5

// ReviewLoop carries the Step 5 review-loop limit to the caller so the
// limit lives in one place (this constant) instead of only in SKILL.md
// prose.
type ReviewLoop struct {
	MaxRounds int `json:"maxRounds"`
}

// Lane mirrors plan.js's buildLanes() entry shape.
type Lane struct {
	Name               string   `json:"name"`
	SubagentType       string   `json:"subagentType"`
	Model              string   `json:"model"`
	PromptTemplatePath *string  `json:"promptTemplatePath"`
	GateIDs            []string `json:"gateIds"`
}

// GateCheck is a Step 3 gate check that starts no sub-agent.
type GateCheck struct {
	Name    string   `json:"name" jsonschema_description:"Entry name in merge_results laneResults: go-gates or inline-checks."`
	Kind    string   `json:"kind" jsonschema_description:"validate: call validate({action:\"plan_gates\"}); inline: the main session judges the gates."`
	GateIDs []string `json:"gateIds" jsonschema_description:"Gates this entry covers in merge_results. Never empty. The go-gates entry can also report G18 floor findings (finding id G18, a Contract with no code block, table or diagram) although G18 is not in its gateIds: the content-coverage lane owns G18."`
}

// planInlineGateIDs are the gates the main session judges itself in Step 3.
// planGatesGateIDs (plan_gates.go) holds the gates that validate plan_gates owns.
var planInlineGateIDs = []string{"G5", "G6", "G13", "G15"}

// buildGateChecks returns the Step 3 gate checks that start no sub-agent.
// With buildLanes, the gateIds cover G1..G22, each gate once. The one
// exception is the G18 floor: validate plan_gates (go-gates) also emits G18
// findings, while G18 itself belongs to the content-coverage lane.
func buildGateChecks() []GateCheck {
	return []GateCheck{
		{Name: "go-gates", Kind: "validate", GateIDs: planGatesGateIDs},
		{Name: "inline-checks", Kind: "inline", GateIDs: planInlineGateIDs},
	}
}

// LensReviewer mirrors plan.js's buildLensReviewers() entry shape.
type LensReviewer struct {
	Lens               string   `json:"lens"`
	SubagentType       string   `json:"subagentType"`
	Model              string   `json:"model"`
	PromptTemplatePath *string  `json:"promptTemplatePath"`
	FocusCategories    []string `json:"focusCategories"`
}

// TemplateResolution is the result of resolving the active plan template,
// parsing its sections/questions/patterns, building a plan skeleton, and
// computing complexity routing. Populated only when PlanPrepareIn.ResolveTemplate
// is true; nil otherwise.
type TemplateResolution struct {
	ActiveTemplatePath   string            `json:"activeTemplatePath"`
	Sections             []TemplateSection `json:"sections"`
	DiscoveryQuestions   []string          `json:"discoveryQuestions"`
	VerificationPatterns []string          `json:"verificationPatterns"`
	SkeletonMarkdown     string            `json:"skeletonMarkdown"`
	HeaderMarkdown       string            `json:"headerMarkdown"`
	PipelineMode         string            `json:"pipelineMode"`
	Routing              ComplexityRouting `json:"routing"`
	Summary              string            `json:"summary"`
	Next                 string            `json:"next"`
	Warnings             []string          `json:"warnings"`
}

// ComplexityRouting determines the pipeline mode from the file count.
type ComplexityRouting struct {
	FileCount    int    `json:"fileCount"`
	PipelineMode string `json:"pipelineMode"`
	Reason       string `json:"reason"`
}

// PlanPrepareOut is the output for the plan_prepare tool, mirroring
// plan.js's main() output object field-for-field (see line ~630).
//
// Next is hoisted to the rendered "**Next:**" line. RunID is the plan state
// file stem, GuardrailsFile is <runId>.evidence/guardrails.md, and
// StyleGuideFile is <runId>.evidence/style-guide.md; all three are empty
// (rendered "(none)") outside git, where no plan run is tracked.
type PlanPrepareOut struct {
	Next                string              `json:"next,omitempty"`
	RunID               string              `json:"runId"`
	GuardrailsFile      string              `json:"guardrailsFile"`
	StyleGuideFile      string              `json:"styleGuideFile"`
	Openspec            OpenspecInfo        `json:"openspec"`
	FromOpenspec        *FromOpenspecResult `json:"fromOpenspec"`
	OpenspecContext     OpenspecContext     `json:"openspecContext"`
	Guardrails          []map[string]any    `json:"guardrails"`
	Style               PlanStyle           `json:"style"`
	Tasks               PlanTasks           `json:"tasks"`
	ExplorePack         ExplorePack         `json:"explorePack"`
	PlanTemplate        PlanTemplate        `json:"planTemplate"`
	GithubHosting       GithubHosting       `json:"githubHosting"`
	G17Dispatch         Dispatch            `json:"g17Dispatch"`
	IntakeAuditDispatch Dispatch            `json:"intakeAuditDispatch"`
	Lanes               []Lane              `json:"lanes"`
	LensReviewers       []LensReviewer      `json:"lensReviewers"`
	GateChecks          []GateCheck         `json:"gateChecks"`
	ReviewLoop          ReviewLoop          `json:"reviewLoop"`
	Template            *TemplateResolution `json:"template,omitempty"`
	Errors              []string            `json:"errors"`
}

// ---------------------------------------------------------------------------
// OpenSpec detection (native port of lib/openspec.js — plan.js imports only
// detectActiveChanges, validateChange, parseTasks, getRequirementInventory,
// but those depend internally on countMdFiles/deriveStage/analyzeChange).
// ---------------------------------------------------------------------------

// isSafeChangeName rejects path-traversal-unsafe OpenSpec change names. The
// logic now lives in openspec.IsSafeChangeName; this thin forwarder exists solely so plan_explore.go's
// getOpenSpecPaths call site keeps compiling against the unexported name
// without that file needing to import internal/openspec itself.
func isSafeChangeName(name string) bool {
	return openspec.IsSafeChangeName(name)
}

// countMdFiles, deriveStage, analyzeChange, branchPrefixRe,
// detectActiveChanges, and slugBoundaryMatch used to be defined here; Task
// 37 Ruling A moved them (verbatim) to openspec.CountMdFiles/DeriveStage/
// AnalyzeChange/BranchPrefixRe/DetectActiveChanges/slugBoundaryMatch in
// internal/openspec/openspec.go. Call sites below were updated in place.

// changeValidation is validateChange's result: the change's artifact info
// plus its repo-relative delta spec paths, validity, and error/warning texts
// (warnings carry a "Warning:" prefix and never make Valid false).
type changeValidation struct {
	Valid          bool
	Errors         []string
	DeltaSpecPaths []string
	OpenspecChangeInfo
}

// openspecCLIUnavailablePrefix starts the error plan_prepare reports when an
// `openspec` CLI call fails (binary missing, or the CLI itself errors).
const openspecCLIUnavailablePrefix = "openspec CLI unavailable: "

// validateChange validates a --from-openspec change name through `openspec
// status --change <name> --json` (never by globbing the change directory).
// A grouped name ("grp/demo") is rejected before the CLI runs: OpenSpec does
// not support grouped changes (design.md D4).
func validateChange(contentRoot, changeName string) changeValidation {
	invalid := func(msg string) changeValidation {
		return changeValidation{
			Valid:              false,
			Errors:             []string{msg},
			DeltaSpecPaths:     []string{},
			OpenspecChangeInfo: OpenspecChangeInfo{Name: changeName},
		}
	}

	if strings.ContainsAny(changeName, `/\`) {
		return invalid(fmt.Sprintf("Invalid change name '%s': grouped changes are not supported — rename to a flat name", changeName))
	}

	info, deltaSpecPaths, err := openspec.StatusChange(contentRoot, changeName)
	if err != nil {
		if isOpenspecChangeNotFound(err) {
			return invalid(fmt.Sprintf("Change directory not found: openspec/changes/%s/", changeName))
		}
		return invalid(openspecCLIUnavailablePrefix + err.Error())
	}

	errs := []string{}
	if !info.HasProposal {
		errs = append(errs, fmt.Sprintf("Missing required file: openspec/changes/%s/proposal.md", changeName))
	}
	if len(deltaSpecPaths) == 0 {
		errs = append(errs, fmt.Sprintf("Warning: openspec/changes/%s/specs/ is empty or missing", changeName))
	}

	valid := true
	for _, e := range errs {
		if !strings.HasPrefix(e, "Warning:") {
			valid = false
			break
		}
	}

	return changeValidation{
		Valid:              valid,
		Errors:             errs,
		DeltaSpecPaths:     deltaSpecPaths,
		OpenspecChangeInfo: info,
	}
}

// isOpenspecChangeNotFound reports whether err is `openspec status`'s
// "Change '<name>' not found" failure. The CLI reports it as an error-severity
// status entry with code change_error, which openspec.Status embeds in the
// error text (there is no typed sentinel for it).
func isOpenspecChangeNotFound(err error) bool {
	if errors.Is(err, openspec.ErrCLINotFound) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "change_error") && strings.Contains(msg, "not found")
}

// appendUnique appends s to list unless list already holds it.
func appendUnique(list []string, s string) []string {
	for _, existing := range list {
		if existing == s {
			return list
		}
	}
	return append(list, s)
}

// ---------------------------------------------------------------------------
// Task parsing (lib/openspec.js's parseTasks/computeRef/extractInlineRef)
// ---------------------------------------------------------------------------

var (
	taskLineRe           = regexp.MustCompile(`^([ \t]*)- \[([ xX])\] (.*)$`)
	inlineRefRe          = regexp.MustCompile(`<!--\s*ref:([^\s]+?)\s*-->`)
	trailingCommentRe    = regexp.MustCompile(`(?s)\s*<!--.*?-->\s*$`)
	slugNonAlnumRe       = regexp.MustCompile(`[^a-z0-9]+`)
	slugCollapseHyphenRe = regexp.MustCompile(`-+`)
	refCommentPresenceRe = regexp.MustCompile(`<!--\s*ref:`)
)

// computeRef mirrors lib/openspec.js's computeRef: kebab-slug(title, <=40) +
// '-' + first 6 hex chars of sha256(title).
func computeRef(title string) string {
	slug := strings.ToLower(title)
	slug = slugNonAlnumRe.ReplaceAllString(slug, "-")
	slug = slugCollapseHyphenRe.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	slug = strings.TrimRight(slug, "-")

	sum := sha256.Sum256([]byte(title))
	hash := hex.EncodeToString(sum[:])[:6]
	return slug + "-" + hash
}

// extractInlineRef mirrors lib/openspec.js's extractInlineRef.
func extractInlineRef(line string) string {
	m := inlineRefRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return m[1]
}

// parseTasks mirrors lib/openspec.js's parseTasks.
func parseTasks(content string) []TaskEntry {
	lines := strings.Split(content, "\n")
	out := []TaskEntry{}
	for i, raw := range lines {
		m := taskLineRe.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		indent := len(m[1])
		done := strings.ToLower(m[2]) == "x"
		rawAfterBox := m[3]
		inlineRef := extractInlineRef(rawAfterBox)
		title := strings.TrimSpace(trailingCommentRe.ReplaceAllString(rawAfterBox, ""))
		ref := inlineRef
		if ref == "" {
			ref = computeRef(title)
		}
		out = append(out, TaskEntry{Ref: ref, Line: i + 1, Title: title, Indent: indent, Done: done})
	}
	return out
}

// pendingTaskRefs computes what ref-stamping a tasks.md file's content would
// do, without writing anything: parsed is what planPrepareCore assigns to
// openspecContext.Tasks; lines is the content with every missing ref stamped
// in (write-once — a task line that already carries an inline ref comment is
// left untouched); updated is how many lines gained a ref (0 when every task
// line was already stamped). The actual write is stampTaskRefs's job.
func pendingTaskRefs(original string) (lines []string, parsed []TaskEntry, updated int) {
	parsed = parseTasks(original)
	lines = strings.Split(original, "\n")
	for _, entry := range parsed {
		idx := entry.Line - 1
		if idx < 0 || idx >= len(lines) {
			continue
		}
		if refCommentPresenceRe.MatchString(lines[idx]) {
			continue // write-once
		}
		trimmed := strings.TrimRightFunc(lines[idx], unicode.IsSpace)
		lines[idx] = trimmed + fmt.Sprintf(" <!-- ref:%s -->", entry.Ref)
		updated++
	}
	return lines, parsed, updated
}

// stampTaskRefs reads tasksPath, applies pendingTaskRefs, and writes the
// result back only when at least one line gained a ref comment. Called from
// execute_state's init handler (after plan approval) and from openspecSave —
// plan_prepare itself must not write git-tracked files, since it runs inside
// plan mode.
func stampTaskRefs(tasksPath string) (updated int, err error) {
	original, err := os.ReadFile(tasksPath)
	if err != nil {
		return 0, err
	}
	lines, _, updated := pendingTaskRefs(string(original))
	if updated > 0 {
		if err := os.WriteFile(tasksPath, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return 0, err
		}
	}
	return updated, nil
}

// ---------------------------------------------------------------------------
// Requirement inventory (lib/openspec.js's getRequirementInventory)
// ---------------------------------------------------------------------------

// requirementInventory is the internal result of getRequirementInventory,
// mirroring lib/openspec.js's { ok, cliAvailable, requirements, error }.
type requirementInventory struct {
	OK           bool
	CLIAvailable bool
	Requirements []RequirementEntry
	Error        *string
}

// isBinaryNotFound reports whether err indicates the executable was not
// found on PATH (mirrors internal/ghx's private isBinaryNotFound idiom;
// duplicated locally since that helper is unexported in another package).
func isBinaryNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	return strings.Contains(err.Error(), "executable file not found")
}

// getRequirementInventory shells `openspec show <name> --json --deltas-only`
// and normalizes its output, mirroring lib/openspec.js's getRequirementInventory.
func getRequirementInventory(contentRoot, changeName string) requirementInventory {
	out, err := execx.Run("openspec", []string{"show", changeName, "--json", "--deltas-only"}, execx.Options{Dir: contentRoot})
	if err != nil {
		if isBinaryNotFound(err) {
			msg := "openspec CLI not found on PATH"
			return requirementInventory{CLIAvailable: false, Error: &msg}
		}
		msg := err.Error()
		return requirementInventory{CLIAvailable: true, Error: &msg}
	}

	var parsed any
	if jsonErr := json.Unmarshal([]byte(out), &parsed); jsonErr != nil {
		msg := fmt.Sprintf("JSON parse error: %s", jsonErr.Error())
		return requirementInventory{CLIAvailable: true, Error: &msg}
	}

	raw := extractRequirementsArray(parsed)
	if raw == nil {
		msg := "Unexpected JSON shape from openspec CLI"
		return requirementInventory{CLIAvailable: true, Error: &msg}
	}

	requirements := make([]RequirementEntry, 0, len(raw))
	for idx, entryRaw := range raw {
		entry, _ := entryRaw.(map[string]any)
		requirements = append(requirements, RequirementEntry{
			ReqID:         firstNonEmptyJSONString(fmt.Sprintf("req-%d", idx), entry["reqId"], entry["id"]),
			Capability:    firstNonEmptyJSONString("", entry["capability"], entry["description"], entry["summary"]),
			Type:          strings.ToUpper(firstNonEmptyJSONString("ADDED", entry["type"], entry["changeType"])),
			Name:          firstNonEmptyJSONString("", entry["name"], entry["title"], entry["capability"]),
			ScenarioCount: extractScenarioCount(entry["scenarioCount"], entry["scenarios"]),
		})
	}

	return requirementInventory{OK: true, CLIAvailable: true, Requirements: requirements}
}

// extractRequirementsArray tolerantly extracts an array of requirement
// objects from the openspec CLI's JSON output, mirroring
// lib/openspec.js's shape-fallback chain (array directly, .requirements,
// or .deltas).
func extractRequirementsArray(parsed any) []any {
	if arr, ok := parsed.([]any); ok {
		return arr
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	if arr, ok := obj["requirements"].([]any); ok {
		return arr
	}
	if arr, ok := obj["deltas"].([]any); ok {
		return arr
	}
	return nil
}

// firstNonEmptyJSONString mirrors JS's `String(a || b || c || fallback)`
// chain: candidates are tried in order, an empty/nil/absent value falls
// through to the next, and fallback is returned (as-is) if all are empty.
// fallback is given first so callers list JSON candidates in priority order
// while still supplying a literal Go string default.
func firstNonEmptyJSONString(fallback string, candidates ...any) string {
	for _, v := range candidates {
		if s := stringifyJSONValue(v); s != "" {
			return s
		}
	}
	return fallback
}

func stringifyJSONValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return ""
	}
}

// extractScenarioCount mirrors lib/openspec.js's scenarioCount fallback
// chain: a numeric scenarioCount, else a numeric scenarios, else the length
// of an array scenarios, else 0.
func extractScenarioCount(scenarioCount, scenarios any) int {
	if n, ok := scenarioCount.(float64); ok {
		return int(n)
	}
	if n, ok := scenarios.(float64); ok {
		return int(n)
	}
	if arr, ok := scenarios.([]any); ok {
		return len(arr)
	}
	return 0
}

// ---------------------------------------------------------------------------
// Guardrail loading (config section "plan", key "guardrails")
// ---------------------------------------------------------------------------

// loadGuardrails reads the "plan" config section's guardrails array,
// mirroring plan.js's `readSection(projectRoot, 'plan')` + Array.isArray
// check. An absent config file or an absent "plan" section both map to
// config.ErrNotFound in Go (stricter than JS's readSection, which returns a
// benign null for either case without throwing) — both are treated here as
// the same benign "guardrails = [], no error" outcome as JS. Any other
// ReadSection error (e.g. malformed JSON) is surfaced as an error string,
// matching plan.js's catch block.
func loadGuardrails(mainRoot string) ([]map[string]any, string) {
	planConfig, err := config.ReadSection(mainRoot, "plan")
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return []map[string]any{}, ""
		}
		return []map[string]any{}, fmt.Sprintf("Failed to read plan config: %s", err.Error())
	}

	raw, ok := planConfig["guardrails"]
	if !ok {
		return []map[string]any{}, ""
	}
	arr, ok := raw.([]any)
	if !ok {
		return []map[string]any{}, ""
	}

	guardrails := make([]map[string]any, 0, len(arr))
	for _, el := range arr {
		if m, ok := el.(map[string]any); ok {
			guardrails = append(guardrails, m)
		}
	}
	return guardrails, ""
}

// ---------------------------------------------------------------------------
// PlanStyle / PlanTasks loading (sections "planStyle" and "plan" -> "tasks")
// ---------------------------------------------------------------------------

// PlanStyle is the resolved communication style plan_prepare returns:
// commstyle.Style, the [style] and [planStyle] config sections merged,
// validated, and defaulted by commstyle.FromSections, plus the derived
// numeric Limits and the rendered WritingGuide. [style] holds the keys
// every sdlc skill shares (audience, writingStandard, tone, language,
// technicalTerms); [planStyle] holds the plan-only keys (visualDensity,
// narrativeRules, instructions). Neither is a config.ProjectSections
// member, so both route to .sdlc-v2/local.toml (per-developer, gitignored).
type PlanStyle = commstyle.Style

// PlanTasks is the team contract for plan task deliverables: which fields
// are required on every task, and the overall contract shape. Loaded from
// the "plan" config section's "tasks" sub-key; "plan" is a
// config.ProjectSections member, so it routes to .sdlc-v2/config.toml
// (team-shared, committed).
type PlanTasks struct {
	RequiredFields []string `json:"requiredFields"`
	ContractShape  string   `json:"contractShape"`
}

// readStyleSection reads one style config section ("style" or "planStyle"),
// mirroring loadGuardrails: a missing file or section (config.ErrNotFound)
// is benign and returns nil, "". Any other ReadSection error (malformed
// TOML, unreadable file) also returns nil, plus an error string the caller
// must surface — otherwise a broken local.toml would silently drop the
// custom plan instructions.
func readStyleSection(mainRoot, name string) (map[string]any, string) {
	section, err := config.ReadSection(mainRoot, name)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return nil, ""
		}
		return nil, fmt.Sprintf("Failed to read %s config: %s", name, err.Error())
	}
	return section, ""
}

// withGuide fills in the rendered plan writing guide of a commstyle.Style
// built by FromSections (which already set the numeric Limits).
func withGuide(s commstyle.Style) commstyle.Style {
	s.WritingGuide = commstyle.Guide(s)
	return s
}

// loadPlanStyle reads the "style" and "planStyle" config sections and
// merges them with commstyle.FromSections (which sets Limits), then fills
// in the WritingGuide with withGuide. A read error on either section
// is reported in the returned string (both are surfaced, space-joined,
// when both fail); the Style itself always falls back to commstyle's
// defaults on a read error, mirroring loadGuardrails' benign-absence
// handling.
func loadPlanStyle(mainRoot string) (PlanStyle, string) {
	shared, sErr := readStyleSection(mainRoot, "style")
	plan, pErr := readStyleSection(mainRoot, "planStyle")
	s := withGuide(commstyle.FromSections(shared, plan))
	if sErr != "" || pErr != "" {
		return s, strings.TrimSpace(sErr + " " + pErr)
	}
	return s, ""
}

// loadPlanTasks reads the "plan" config section's "tasks" sub-key,
// mirroring loadGuardrails' readSection + benign-absence handling: any
// error from config.ReadSection or an absent/malformed "tasks" sub-key
// falls back to defaults. Applies the "full" default for ContractShape
// when absent, and silently drops any requiredFields entry that duplicates
// one of the five fields already guaranteed by the task contract's fixed
// shape (Complexity, Risk, Files, Verify, Depends on): requiredFields can only
// add fields, never remove a fixed one.
func loadPlanTasks(mainRoot string) PlanTasks {
	tasks := PlanTasks{ContractShape: "full"}

	planConfig, err := config.ReadSection(mainRoot, "plan")
	if err != nil {
		return tasks
	}

	raw, ok := planConfig["tasks"].(map[string]any)
	if !ok {
		return tasks
	}

	if v, ok := raw["contractShape"].(string); ok && v != "" {
		tasks.ContractShape = v
	}
	if arr, ok := raw["requiredFields"].([]any); ok {
		coreFields := map[string]bool{
			"Complexity": true, "Risk": true, "Files": true,
			"Verify": true, "Depends on": true,
		}
		fields := make([]string, 0, len(arr))
		for _, el := range arr {
			s, ok := el.(string)
			if !ok || coreFields[s] {
				continue
			}
			fields = append(fields, s)
		}
		tasks.RequiredFields = fields
	}

	return tasks
}

// ---------------------------------------------------------------------------
// GitHub hosting signal (P14, R32)
// ---------------------------------------------------------------------------

// remoteOwner mirrors lib/git.js's parseRemoteOwner result shape. It is
// reimplemented locally (rather than reusing internal/ghx.ParseRemoteOwner)
// because that function parses a raw URL string and does not return a host
// field; lib/git.js's version shells `git remote get-url origin` itself and
// extracts host+owner+repo together, which is what buildGithubHosting needs.
type remoteOwner struct {
	Host  string
	Owner string
	Repo  string
}

var (
	sshRemoteRe   = regexp.MustCompile(`^git@([^:]+):([^/]+)/(.+?)(?:\.git)?$`)
	httpsRemoteRe = regexp.MustCompile(`^https?://([^/]+)/([^/]+)/(.+?)(?:\.git)?$`)
)

// parseRemoteOwner mirrors lib/git.js's parseRemoteOwner(projectRoot).
func parseRemoteOwner(projectRoot string) *remoteOwner {
	url, err := execx.Run("git", []string{"remote", "get-url", "origin"}, execx.Options{Dir: projectRoot})
	if err != nil || url == "" {
		return nil
	}
	if m := sshRemoteRe.FindStringSubmatch(url); m != nil {
		return &remoteOwner{Host: m[1], Owner: m[2], Repo: m[3]}
	}
	if m := httpsRemoteRe.FindStringSubmatch(url); m != nil {
		return &remoteOwner{Host: m[1], Owner: m[2], Repo: m[3]}
	}
	return nil
}

// buildGithubHosting mirrors plan.js's buildGithubHosting.
func buildGithubHosting(projectRoot string) GithubHosting {
	parsed := parseRemoteOwner(projectRoot)
	if parsed == nil {
		return GithubHosting{Detected: false, Host: nil}
	}
	host := parsed.Host
	return GithubHosting{Detected: host == "github.com", Host: &host}
}

// ---------------------------------------------------------------------------
// Skill template resolution (P15/P16/P17/P20)
//
// plan.js's resolveSkillTemplate/buildG17Dispatch try a workspace-relative
// path (__dirname-sibling skills/plan/<name>) before falling back to a
// find cascade over ~/.claude/plugins. The Go binary mirrors that first step
// with CLAUDE_PLUGIN_ROOT (see buildSkillTemplateIndex) and falls back to
// the same find cascade; a miss on both degrades to nil, matching plan.js's
// own null-degrade contract exactly.
//
// CLAUDE_PLUGIN_ROOT must be checked directly: a plugin installed in
// dev/path mode (a marketplace entry whose "path" points at a local
// checkout) is loaded straight from that path and never copied into
// ~/.claude/plugins, so the find cascade alone can never see its templates.
// ---------------------------------------------------------------------------

// pluginVersionRe extracts a semver-looking path segment (".../N.N.N/skills")
// used to pick the highest-versioned match, mirroring plan.js's `ver()`.
var pluginVersionRe = regexp.MustCompile(`/(\d+)\.(\d+)\.(\d+)/skills`)

// skillWalkSkipDirs lists directory names that are pruned during the
// ~/.claude/plugins walk below. Installed plugins can vendor full package
// checkouts (observed in practice: a marketplace clone containing a
// devtools-frontend checkout with a multi-hundred-thousand-file
// node_modules tree), and a plan skill template markdown file can
// never live inside any of these — pruning them is a pure performance
// safeguard with no effect on which file is found.
var skillWalkSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".cache":       true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
}

// skillTemplateIndex caches every discovered "<templateName> -> best (highest
// semver) match path" pair from a single walk of ~/.claude/plugins, keyed by
// templateName. All of buildG17Dispatch/buildIntakeAuditDispatch/buildLanes/
// buildLensReviewers resolve their templates within one plan_prepare call, so
// without this cache a single call would re-walk the (potentially huge)
// plugins tree once per template (9 times) instead of once.
var (
	skillTemplateIndex     map[string]string
	skillTemplateIndexOnce sync.Once
)

// buildSkillTemplateIndex walks ~/.claude/plugins once, recording for every
// filename found under a "/plan/" path segment the highest-semver match
// (mirroring plan.js's per-template find + version-sort cascade, but
// computed for all template names in a single pass). Entries served
// directly from CLAUDE_PLUGIN_ROOT (this plugin's own skills/plan/
// directory, when running in dev/path mode) always win over anything the
// walk finds, since they name the exact templates shipped with the
// binary that is currently running.
func buildSkillTemplateIndex() map[string]string {
	index := map[string]string{}

	home, err := os.UserHomeDir()
	if err == nil {
		pluginsRoot := filepath.Join(home, ".claude", "plugins")

		_ = filepath.WalkDir(pluginsRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil || d == nil {
				return nil // skip unreadable entries, continue walking
			}
			if d.IsDir() {
				if skillWalkSkipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.Contains(filepath.ToSlash(p), "/plan/") {
				return nil
			}
			name := d.Name()
			existing, ok := index[name]
			if !ok || comparePathVersion(existing, p) < 0 {
				index[name] = p
			}
			return nil
		})
	}

	if pluginRoot := os.Getenv("CLAUDE_PLUGIN_ROOT"); pluginRoot != "" {
		planDir := filepath.Join(pluginRoot, "skills", "plan")
		entries, err := os.ReadDir(planDir)
		if err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					index[e.Name()] = filepath.Join(planDir, e.Name())
				}
			}
		}
	}

	return index
}

// resetSkillTemplateIndex clears the cached skill template index and resets
// the sync.Once guard so the next resolveSkillTemplate/buildSkillTemplateIndex
// call re-walks and rebuilds it from scratch. Test seam only: production
// code relies on the index being built at most once per process
// (skillTemplateIndexOnce); tests that vary CLAUDE_PLUGIN_ROOT or HOME
// between cases need a way to invalidate that cache between them.
func resetSkillTemplateIndex() {
	skillTemplateIndexOnce = sync.Once{}
	skillTemplateIndex = nil
}

// resolveSkillTemplate finds a plan skill template file under
// ~/.claude/plugins/*/skills/.../<templateName>, mirroring plan.js's find
// cascade (`find ~/.claude/plugins -name <templateName> -path '*/plan/*'`)
// with the highest-semver match winning. Returns nil when not found. The
// underlying plugins-tree walk runs at most once per process (see
// skillTemplateIndexOnce).
func resolveSkillTemplate(templateName string) *string {
	skillTemplateIndexOnce.Do(func() {
		skillTemplateIndex = buildSkillTemplateIndex()
	})

	best, ok := skillTemplateIndex[templateName]
	if !ok {
		return nil
	}
	return &best
}

func comparePathVersion(a, b string) int {
	va := extractPathVersion(a)
	vb := extractPathVersion(b)
	for i := 0; i < 3; i++ {
		if va[i] != vb[i] {
			if va[i] < vb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func extractPathVersion(p string) [3]int {
	m := pluginVersionRe.FindStringSubmatch(filepath.ToSlash(p))
	if m == nil {
		return [3]int{0, 0, 0}
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	c, _ := strconv.Atoi(m[3])
	return [3]int{a, b, c}
}

// buildG17Dispatch mirrors plan.js's buildG17Dispatch (output-narrowed to
// {subagentType, model, promptTemplatePath}; the internal-only error field
// used for a stderr warning is dropped, matching plan.js's own output
// narrowing at line 638).
func buildG17Dispatch() Dispatch {
	return Dispatch{
		SubagentType:       "general-purpose",
		Model:              "sonnet",
		PromptTemplatePath: resolveSkillTemplate("g17-dimension-coverage-prompt.md"),
	}
}

// buildIntakeAuditDispatch mirrors plan.js's buildIntakeAuditDispatch.
func buildIntakeAuditDispatch() Dispatch {
	return Dispatch{
		SubagentType:       "general-purpose",
		Model:              "sonnet",
		PromptTemplatePath: resolveSkillTemplate("intake-verify-prompt.md"),
	}
}

// buildLanes returns the Step 3 lanes: three static lane definitions, a
// fourth entry that copies g17Dispatch verbatim, and a fifth style-compliance
// lane that owns G22.
func buildLanes(g17Dispatch Dispatch) []Lane {
	type laneDef struct {
		name         string
		model        string
		templateName string
		gateIDs      []string
	}
	defs := []laneDef{
		{"static-structural", "haiku", "lane-static-structural-prompt.md", []string{"G1", "G2", "G7"}},
		{"content-coverage", "sonnet", "lane-content-coverage-prompt.md", []string{"G11", "G16", "G18", "G19", "G20", "G21"}},
		{"guardrail-compliance", "sonnet", "lane-guardrail-compliance-prompt.md", []string{"G14"}},
	}

	lanes := make([]Lane, 0, len(defs)+2)
	for _, d := range defs {
		lanes = append(lanes, Lane{
			Name:               d.name,
			SubagentType:       "general-purpose",
			Model:              d.model,
			PromptTemplatePath: resolveSkillTemplate(d.templateName),
			GateIDs:            d.gateIDs,
		})
	}

	lanes = append(lanes, Lane{
		Name:               "dimension-coverage",
		SubagentType:       g17Dispatch.SubagentType,
		Model:              g17Dispatch.Model,
		PromptTemplatePath: g17Dispatch.PromptTemplatePath,
		GateIDs:            []string{"G17"},
	})

	// The style lane stays last. SKILL.md names lanes by name, not by index.
	lanes = append(lanes, Lane{
		Name:               "style-compliance",
		SubagentType:       "general-purpose",
		Model:              "sonnet",
		PromptTemplatePath: resolveSkillTemplate("lane-style-compliance-prompt.md"),
		GateIDs:            []string{"G22"},
	})

	return lanes
}

// buildLensReviewers mirrors plan.js's buildLensReviewers (lens
// partitioning: three lens definitions).
func buildLensReviewers() []LensReviewer {
	type lensDef struct {
		lens            string
		templateName    string
		focusCategories []string
	}
	defs := []lensDef{
		{"architecture", "lens-architecture-prompt.md", []string{"Buildability", "Task descriptions", "Decision documentation", "Dependency accuracy"}},
		{"requirements", "lens-requirements-prompt.md", []string{"Requirements coverage", "Metadata completeness", "Plan completeness", "OpenSpec G16", "Exploration provenance", "Best-practice traceability"}},
		{"risk", "lens-risk-prompt.md", []string{"File paths", "Verification strategy", "Scope discipline", "Guardrail compliance"}},
	}

	reviewers := make([]LensReviewer, 0, len(defs))
	for _, d := range defs {
		reviewers = append(reviewers, LensReviewer{
			Lens:               d.lens,
			SubagentType:       "general-purpose",
			Model:              "sonnet",
			PromptTemplatePath: resolveSkillTemplate(d.templateName),
			FocusCategories:    d.focusCategories,
		})
	}
	return reviewers
}

// ---------------------------------------------------------------------------
// Template resolution (plan_prepare resolveTemplate=true path)
//
// Resolves the active plan template (project override -> shipped default
// fallback), parses sections/discovery-questions/verification-patterns,
// builds the plan skeleton + header markdown, and computes complexity
// routing from the file count.
// ---------------------------------------------------------------------------

// step5OwnedSections lists sections whose content is produced exclusively
// by Step 5 (the multi-lens review). When lightweight routing skips Step 5,
// these get "Not applicable — lightweight plan" instead of "[TBD]".
var step5OwnedSections = map[string]bool{
	"Verification Scorecard": true,
}

// openspecConditionPrefix is the prefix that identifies an OpenSpec-conditional
// section. A HasPrefix check (not an exact match) is used deliberately: the
// condition text after the prefix is never parsed — only openspecActive
// (fromOpenspecDirect || openspecStage) decides the section body. This lets
// the prefix match the bare form ("source matches openspec/changes/", used
// in tests) and any suffixed form, including the legacy "... or
// openspecInlineGenerate" that may still appear in project template
// overrides and in the shipped default template on disk until a later task
// renames it to "... or openspecStage".
const openspecConditionPrefix = "source matches openspec/changes/"

// computeComplexityRouting maps a file count to a pipeline mode.
func computeComplexityRouting(fileCount int, lightweight bool) ComplexityRouting {
	var mode, reason string
	switch {
	case fileCount <= 0:
		mode = "full"
		reason = "file count unknown — defaulting to full pipeline"
	case fileCount == 1:
		if lightweight {
			mode = "lightweight"
			reason = fmt.Sprintf("%d file detected — lightweight pipeline", fileCount)
		} else {
			mode = "skip"
			reason = fmt.Sprintf("%d file detected — skip pipeline", fileCount)
		}
	case fileCount <= 3:
		mode = "lightweight"
		reason = fmt.Sprintf("%d files detected — lightweight pipeline", fileCount)
	default:
		mode = "full"
		reason = fmt.Sprintf("%d files detected — full pipeline", fileCount)
	}
	return ComplexityRouting{
		FileCount:    fileCount,
		PipelineMode: mode,
		Reason:       reason,
	}
}

// extractTemplateBullets extracts a bullet list (lines starting with "- ")
// from the block under a given ## heading in a markdown template. Returns
// nil when the heading is absent.
func extractTemplateBullets(content, heading string) []string {
	locs := reqHeadingRe.FindAllStringSubmatchIndex(content, -1)
	blockStart := -1
	blockEnd := len(content)
	for _, loc := range locs {
		headingText := strings.TrimSpace(content[loc[2]:loc[3]])
		if blockStart == -1 {
			if headingText == heading {
				blockStart = loc[1]
			}
			continue
		}
		blockEnd = loc[0]
		break
	}
	if blockStart == -1 {
		return nil
	}
	block := content[blockStart:blockEnd]
	var items []string
	for _, m := range reqListItemRe.FindAllStringSubmatch(block, -1) {
		if text := strings.TrimSpace(m[1]); text != "" {
			items = append(items, text)
		}
	}
	return items
}

// buildSkeletonMarkdown builds the plan skeleton from the parsed template
// sections, evaluating conditions and applying lightweight adjustments.
func buildSkeletonMarkdown(sections []TemplateSection, openspecActive, lightweight bool) string {
	var b strings.Builder
	for _, sec := range sections {
		b.WriteString("## ")
		b.WriteString(sec.Name)
		b.WriteString("\n\n")

		body := "[TBD]"

		// Conditional section evaluation.
		if sec.Condition != nil {
			cond := *sec.Condition
			if strings.HasPrefix(cond, openspecConditionPrefix) {
				if !openspecActive {
					body = "Not applicable — no OpenSpec change"
				}
			} else {
				body = fmt.Sprintf("Not applicable — condition %q not recognized", cond)
			}
		}

		// Deviations table placeholder.
		if body == "[TBD]" && sec.Name == "Deviations & assumptions" {
			body = "| Item | asked | does | why |\n|---|---|---|---|\n| [TBD] | [TBD] | [TBD] | [TBD] |"
		}

		// Lightweight adjustment: step-5-owned sections.
		if body == "[TBD]" && lightweight && step5OwnedSections[sec.Name] {
			body = "Not applicable — lightweight plan"
		}

		b.WriteString(body)
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// buildHeaderMarkdown builds the plan document header with placeholder fields.
func buildHeaderMarkdown() string {
	return `# [Feature Name] Implementation Plan

**Goal:** [TBD]
**Architecture:** [TBD]
**Source:** [TBD]
**Verification:** [TBD]

---
`
}

// buildTemplateResolution resolves the active plan template and builds
// the full TemplateResolution struct. It is called from planPrepareCore
// only when in.ResolveTemplate is true.
func buildTemplateResolution(mainRoot string, in PlanPrepareIn, planTemplatePath *string) (*TemplateResolution, []string) {
	warnings := []string{}

	openspecActive := in.FromOpenspecDirect || in.OpenspecStage
	routing := computeComplexityRouting(in.FileCount, in.Lightweight)

	// Resolve the active template path: project override -> shipped default.
	activePath := ""
	if planTemplatePath != nil {
		activePath = *planTemplatePath
	}

	// Try to parse the active template (project override).
	var sections []TemplateSection
	var templateContent string
	if activePath != "" {
		content, err := os.ReadFile(activePath)
		if err == nil {
			templateContent = string(content)
			parsed, parseErr := parseTemplateRequiredSectionsFull(activePath)
			if parseErr != nil || len(parsed) == 0 {
				// Malformed project override — fall back to shipped default.
				warnings = append(warnings, "Project template unreadable — fell back to shipped default")
				activePath = ""
			} else {
				sections = parsed
			}
		} else {
			warnings = append(warnings, "Project template unreadable — fell back to shipped default")
			activePath = ""
		}
	}

	// Fallback to shipped default template.
	if activePath == "" {
		defaultPath := resolveSkillTemplate("plan-template-default.md")
		if defaultPath == nil {
			// Both project override and shipped default unavailable.
			return nil, []string{"Active plan template and shipped default both unresolvable — run error-report"}
		}
		activePath = *defaultPath
		content, err := os.ReadFile(activePath)
		if err != nil {
			return nil, []string{fmt.Sprintf("Shipped default template unreadable: %s — run error-report", err.Error())}
		}
		templateContent = string(content)
		parsed, parseErr := parseTemplateRequiredSectionsFull(activePath)
		if parseErr != nil || len(parsed) == 0 {
			return nil, []string{"Shipped default template malformed (no Required Sections) — run error-report"}
		}
		sections = parsed
	}

	// Extract discovery questions and verification patterns from template content.
	discoveryQuestions := extractTemplateBullets(templateContent, "Discovery Questions")
	if discoveryQuestions == nil {
		discoveryQuestions = []string{}
	}
	verificationPatterns := extractTemplateBullets(templateContent, "Verification Patterns")
	if verificationPatterns == nil {
		verificationPatterns = []string{}
	}

	// Build skeleton and header markdown. The lightweight adjustment fires
	// when Step 5 (the multi-lens review) will be skipped — either explicitly
	// requested or inferred from routing (any mode other than "full" skips it).
	lightweightAdjust := in.Lightweight || routing.PipelineMode != "full"
	skeletonMarkdown := buildSkeletonMarkdown(sections, openspecActive, lightweightAdjust)
	headerMarkdown := buildHeaderMarkdown()

	// Populate summary and next hint.
	summary := fmt.Sprintf(
		"Resolved plan template at %s with %d sections, %d discovery questions. Routing: %s (%s).",
		activePath, len(sections), len(discoveryQuestions), routing.PipelineMode, routing.Reason,
	)
	next := "Write headerMarkdown + skeletonMarkdown to plan file. Use routing.pipelineMode to select full or lightweight path."

	return &TemplateResolution{
		ActiveTemplatePath:   activePath,
		Sections:             sections,
		DiscoveryQuestions:   discoveryQuestions,
		VerificationPatterns: verificationPatterns,
		SkeletonMarkdown:     skeletonMarkdown,
		HeaderMarkdown:       headerMarkdown,
		PipelineMode:         routing.PipelineMode,
		Routing:              routing,
		Summary:              summary,
		Next:                 next,
		Warnings:             warnings,
	}, nil
}

// ---------------------------------------------------------------------------
// Plan run selection — stable run ID, resume mode, guardrails file
// ---------------------------------------------------------------------------

// styleGuideReminder is appended to every plan_prepare root "next" hint, so
// the plan author always sees the style reminder, not just at the first
// call.
const styleGuideReminder = " Follow style.writingGuide for every narrative section."

// Root "next" hints returned by plan_prepare, one per run-selection row.
// The NoRun hints are for a call that tracks no run (no git branch): they
// name no runId, because the result has none.
const (
	planPrepareNextFirst      = "Print the context detection summary. Then run the gate check and complexity routing, and call plan_prepare again with resolveTemplate:true, the same userPrompt and the runId of this result." + styleGuideReminder
	planPrepareNextTmpl       = "Write template.headerMarkdown + template.skeletonMarkdown to the plan file, then call plan_mark with marker \"plan-file\", the plan path and runId. Pass runId on every later plan_mark call." + styleGuideReminder
	planPrepareNextFirstNoRun = "Print the context detection summary. Then run the gate check and complexity routing, and call plan_prepare again with resolveTemplate:true and the same userPrompt. No plan run is tracked outside a git branch, so this result has no runId." + styleGuideReminder
	planPrepareNextTmplNoRun  = "Write template.headerMarkdown + template.skeletonMarkdown to the plan file. No plan run is tracked outside a git branch, so this result has no runId and plan_mark cannot record markers." + styleGuideReminder
)

// planPrepareResumeNext is the root next (and template.next) of a resume call.
func planPrepareResumeNext(runID string) string {
	return fmt.Sprintf("Resume mode: run %s reused. Write template.headerMarkdown + template.skeletonMarkdown to the plan file only if the plan file is empty. Then call plan_support with action \"evidence_digest\" and runId \"%s\".", runID, runID) + styleGuideReminder
}

// planRun is the plan run selected for this plan_prepare call. st is nil
// outside git (no branch), where no run is tracked.
type planRun struct {
	st   *state.State
	next string
}

// selectPlanRun applies plan_prepare's run-selection table:
//
//	first call (no resolveTemplate, no resume) -> new run: skillInvoked +
//	    creationIntent {userPrompt, timestamp}; older evidence dirs of runs
//	    that are not kept (state.keepPlanSibling) pruned; runId ignored.
//	resolveTemplate or resume, runId set       -> reuse that run, never a
//	    new run. DomainError "plan run <runId> not found" (no such run, or
//	    an invalid ID), "plan run <runId> is stopped" (stopped marker
//	    set), "plan run <runId> is done" (done marker set) or
//	    "plan run <runId> has no skillInvoked marker" (not active, not
//	    stopped, not done); InfraError for a state file that cannot be
//	    read or parsed.
//	resolveTemplate, active run                -> reuse it; full creationIntent.
//	resolveTemplate, no active run             -> new run; full creationIntent.
//	resume, active run                         -> reuse it; no state write.
//	resume, no active run                      -> DomainError.
//
// It returns the effective input: on resume, the saved userPrompt (when not
// empty) and saved flags (when present) replace the input values, and
// ResolveTemplate is forced on. When the current branch cannot be read
// (outside git, or a failed git call) a resume call returns an InfraError
// carrying the git error; the other calls return a nil run with a NoRun
// next hint.
func selectPlanRun(mainRoot, contentRoot string, in PlanPrepareIn) (planRun, PlanPrepareIn, error) {
	if in.Resume {
		in.ResolveTemplate = true
	}

	branch, err := gitx.CurrentBranch(contentRoot)
	if err != nil {
		if in.Resume {
			// A resume must not tell the caller to start a new run when the
			// real problem is a failed git call: surface it with its cause.
			return planRun{}, in, &mcpserver.InfraError{
				Msg:        "could not determine current branch for resume",
				Suggestion: "Run plan_prepare from a git worktree on a named branch; if git itself failed, fix that and retry the resume.",
				Cause:      err,
			}
		}
		branch = ""
	}
	if branch == "" {
		next := planPrepareNextFirstNoRun
		if in.ResolveTemplate {
			next = planPrepareNextTmplNoRun
		}
		return planRun{next: next}, in, nil
	}

	runsDir := filepath.Join(mainRoot, paths.DataDir, paths.RunsSubdir)

	// First call: always a new run, no read of the old one.
	if !in.ResolveTemplate {
		st, err := newPlanRun(mainRoot, branch, runsDir, map[string]any{
			"userPrompt": in.UserPrompt,
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			return planRun{}, in, err
		}
		return planRun{st: st, next: planPrepareNextFirst}, in, nil
	}
	return reusePlanRun(mainRoot, branch, runsDir, in)
}

// reusePlanRun applies the resolveTemplate and resume rows of the
// selectPlanRun table (in.ResolveTemplate is true): it reuses the run that
// planRunForReuse returns, or creates one for a resolveTemplate call that
// finds none.
func reusePlanRun(mainRoot, branch, runsDir string, in PlanPrepareIn) (planRun, PlanPrepareIn, error) {
	active, err := planRunForReuse(mainRoot, branch, in.RunID)
	if err != nil {
		return planRun{}, in, err
	}

	if in.Resume {
		if active == nil {
			return planRun{}, in, noActivePlanRunError(branch)
		}
		in = applySavedIntent(active, in)
		return planRun{st: active, next: planPrepareResumeNext(state.RunID(active))}, in, nil
	}

	if active == nil {
		st, err := newPlanRun(mainRoot, branch, runsDir, fullCreationIntent(in))
		if err != nil {
			return planRun{}, in, err
		}
		return planRun{st: st, next: planPrepareNextTmpl}, in, nil
	}

	writeCreationIntent(active, in)
	if err := state.Write(active); err != nil {
		return planRun{}, in, planStateWriteError(active.Path, runsDir, err)
	}
	return planRun{st: active, next: planPrepareNextTmpl}, in, nil
}

// newPlanRun creates a fresh plan run for branch: state.Init, then
// skillInvoked and creationIntent, then state.Write (which prunes the older
// state files of the branch), then a best-effort prune of older evidence
// directories.
func newPlanRun(mainRoot, branch, runsDir string, intent map[string]any) (*state.State, error) {
	st, err := state.Init(mainRoot, "plan", branch, "")
	if err != nil {
		return nil, planStateWriteError(runsDir, runsDir, err)
	}
	st.Data["planIntegrity"] = map[string]any{
		"skillInvoked": time.Now().UTC().Format(time.RFC3339),
	}
	st.Data["creationIntent"] = intent
	if err := state.Write(st); err != nil {
		return nil, planStateWriteError(st.Path, runsDir, err)
	}
	state.PruneEvidenceDirs(st)
	return st, nil
}

// writeCreationIntent records the full creation intent — the originating
// user prompt, the computed complexity routing and the routing flags — into
// st.Data. The caller writes st.
func writeCreationIntent(st *state.State, in PlanPrepareIn) {
	st.Data["creationIntent"] = fullCreationIntent(in)
}

// fullCreationIntent builds the creationIntent written by a resolveTemplate
// call. flags is what a later resume call restores.
func fullCreationIntent(in PlanPrepareIn) map[string]any {
	routing := computeComplexityRouting(in.FileCount, in.Lightweight)
	return map[string]any{
		"userPrompt": in.UserPrompt,
		"scope":      routing.PipelineMode,
		"routing":    routing.Reason,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"flags": map[string]any{
			"fromOpenspec":       in.FromOpenspec,
			"fromOpenspecDirect": in.FromOpenspecDirect,
			"openspecStage":      in.OpenspecStage,
			"lightweight":        in.Lightweight,
			"fileCount":          in.FileCount,
		},
	}
}

// applySavedIntent replaces input values with the ones saved in st's
// creationIntent: userPrompt when not empty, and each flag when present.
// Missing values leave the input unchanged.
func applySavedIntent(st *state.State, in PlanPrepareIn) PlanPrepareIn {
	intent, ok := st.Data["creationIntent"].(map[string]any)
	if !ok {
		return in
	}
	if p, ok := intent["userPrompt"].(string); ok && p != "" {
		in.UserPrompt = p
	}
	flags, ok := intent["flags"].(map[string]any)
	if !ok {
		return in
	}
	if v, ok := flags["fromOpenspec"].(string); ok {
		in.FromOpenspec = v
	}
	if v, ok := flags["fromOpenspecDirect"].(bool); ok {
		in.FromOpenspecDirect = v
	}
	if v, ok := flags["openspecStage"].(bool); ok {
		in.OpenspecStage = v
	}
	if v, ok := flags["lightweight"].(bool); ok {
		in.Lightweight = v
	}
	if v, ok := flags["fileCount"].(float64); ok {
		in.FileCount = int(v)
	}
	return in
}

// planRunNotFoundSuggestion is the Suggestion of the "plan run <runId> not
// found" DomainError of planRunByID.
const planRunNotFoundSuggestion = `Pass the runId that plan_prepare returned in this session. After a compaction, use the runId of the "Resume with:" line. If that run no longer exists, call plan_prepare with no runId, no resume and no resolveTemplate to start a new run.`

// planRunNewRunSuggestion is the Suggestion of the planRunForReuse
// DomainErrors for a run that cannot be reused.
const planRunNewRunSuggestion = "Start a new plan: call plan_prepare with no runId, no resume and no resolveTemplate."

// planRunByID loads the plan run runID. It is the one run-by-ID lookup of
// the plan tools: evidenceLoadRun (plan_evidence.go) calls it too.
// An invalid ID or a missing file is a DomainError; any other read or
// parse failure is an InfraError. It does not check done.
func planRunByID(mainRoot, runID string) (*state.State, error) {
	st, err := state.LoadRun(mainRoot, runID)
	if err != nil && !errors.Is(err, state.ErrInvalidRunID) {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("plan run %s state read failed", runID),
			Suggestion: "the plan state file is unreadable or corrupt: fix its permissions or delete it, then call plan_prepare again",
			Cause:      err,
		}
	}
	if err != nil || st == nil {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("plan run %s not found", runID),
			Suggestion: planRunNotFoundSuggestion,
		}
	}
	return st, nil
}

// planRunForMark returns the run that plan_mark writes to:
// planRunByID(runID) when runID is set, else LatestPlanRun(branch). Every
// error is typed: planRunByID's errors, an InfraError for a failed
// LatestPlanRun, and a DomainError when the branch has no plan run.
func planRunForMark(mainRoot, branch, runID string) (*state.State, error) {
	if runID != "" {
		return planRunByID(mainRoot, runID)
	}
	st, err := state.LatestPlanRun(mainRoot, branch)
	if err != nil {
		return nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("find plan state file: %s", err.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/plan-<branch-slug>-*.json and that the file is not corrupted, then retry plan_mark.",
			Cause:      err,
		}
	}
	if st == nil {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("no plan state file found for branch %q; run plan_prepare first", branch),
			Suggestion: "Confirm this is the same branch plan_prepare was run on — the plan state file is looked up by branch name, so switching branches loses it.",
		}
	}
	return st, nil
}

// planRunForReuse returns the run that a resolveTemplate or resume call
// reuses. Every error is typed. With runID set: planRunByID(runID), and a
// DomainError when that run is not active (state.IsActivePlanRun): "is
// stopped" when state.IsStoppedPlanRun, "is done" when
// state.IsDonePlanRun, else "has no skillInvoked marker"
// (planIntegrity missing, null, of another type, or without skillInvoked).
// With runID empty: ActivePlanRun(branch), which returns nil when the branch
// has no active run, and an InfraError that names the unreadable path when
// the lookup fails.
func planRunForReuse(mainRoot, branch, runID string) (*state.State, error) {
	if runID == "" {
		st, err := state.ActivePlanRun(mainRoot, branch)
		if err != nil {
			p := planStateReadPath(filepath.Join(mainRoot, paths.DataDir, paths.RunsSubdir), branch)
			return nil, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("plan state read failed: %s", p),
				Suggestion: fmt.Sprintf("if %s is a file, delete it (the plan state file is corrupt); if it is the runs directory, make it a readable directory; then call plan_prepare again", p),
				Cause:      err,
			}
		}
		return st, nil
	}
	st, err := planRunByID(mainRoot, runID)
	if err != nil {
		return nil, err
	}
	if state.IsActivePlanRun(st) {
		return st, nil
	}
	if state.IsStoppedPlanRun(st) {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("plan run %s is stopped", runID),
			Suggestion: planRunNewRunSuggestion,
		}
	}
	if state.IsDonePlanRun(st) {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("plan run %s is done", runID),
			Suggestion: planRunNewRunSuggestion,
		}
	}
	return nil, &mcpserver.DomainError{
		Msg:        fmt.Sprintf("plan run %s has no skillInvoked marker", runID),
		Suggestion: planRunNewRunSuggestion,
	}
}

func noActivePlanRunError(branch string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("no active plan run on branch %s", branch),
		Suggestion: "call plan_prepare without resume to start a new plan run",
	}
}

// planStateWriteError reports a failed state.Init or state.Write. path is
// the file (or runs directory) that failed; runsDir is
// <main-worktree>/.sdlc-v2/runs.
func planStateWriteError(path, runsDir string, cause error) error {
	return &mcpserver.InfraError{
		Msg:        fmt.Sprintf("plan state write failed: %s", path),
		Suggestion: fmt.Sprintf("make sure %s/ is a writable directory, then call plan_prepare again", runsDir),
		Cause:      cause,
	}
}

// planStateTimestampRe is the timestamp part of a state file name.
var planStateTimestampRe = regexp.MustCompile(`^\d{8}T\d{6}Z$`)

// planStateReadPath names the path behind a failed state.ActivePlanRun: the
// runs directory when it is not a directory, else the newest plan state file
// of the branch (exact slug match), else the runs directory.
func planStateReadPath(runsDir, branch string) string {
	info, err := os.Stat(runsDir)
	if err != nil || !info.IsDir() {
		return runsDir
	}
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return runsDir
	}
	prefix := "plan-" + state.SlugifyBranch(branch) + "-"
	best := ""
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		ts := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
		if !planStateTimestampRe.MatchString(ts) {
			continue
		}
		if name > best {
			best = name
		}
	}
	if best == "" {
		return runsDir
	}
	return filepath.Join(runsDir, best)
}

// planCountsWrite writes the plan state file after planPrepareCore adds
// guardrailCounts. It is a seam over state.Write, used only at that call
// site, so a test can fail this second write while the first write (run
// creation in newPlanRun or selectPlanRun) succeeds. Production code never
// reassigns it.
var planCountsWrite = state.Write

// countGuardrails builds the plan state "guardrailCounts" value: the number
// of guardrails and how many have severity "error" and "warning". A
// guardrail without a string severity counts as "error", the same default
// the harden surface loader applies. A string severity other than "error"
// or "warning" counts in "total" only.
func countGuardrails(guardrails []map[string]any) map[string]any {
	errCount, warnCount := 0, 0
	for _, g := range guardrails {
		switch stringOrDefault(g["severity"], "error") {
		case "error":
			errCount++
		case "warning":
			warnCount++
		}
	}
	return map[string]any{
		"total":   len(guardrails),
		"error":   errCount,
		"warning": warnCount,
	}
}

// renderGuardrailsMarkdown renders guardrails as the guardrails.md body.
// Newlines in id and severity become spaces; every description line is
// prefixed with "> ".
func renderGuardrailsMarkdown(guardrails []map[string]any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Active plan guardrails (%d)\n", len(guardrails))
	if len(guardrails) == 0 {
		b.WriteString("\nNo plan guardrails configured.\n")
		return b.String()
	}
	for _, g := range guardrails {
		fmt.Fprintf(&b, "\n## %s (%s)\n", guardrailLine(g["id"]), guardrailLine(g["severity"]))
		desc := strings.ReplaceAll(guardrailString(g["description"]), "\r\n", "\n")
		for _, line := range strings.Split(strings.TrimRight(desc, "\n"), "\n") {
			b.WriteString("> " + line + "\n")
		}
	}
	return b.String()
}

func guardrailString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func guardrailLine(v any) string {
	s := strings.ReplaceAll(guardrailString(v), "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

// writeGuardrailsFile writes <runId>.evidence/guardrails.md for st and
// returns its path.
func writeGuardrailsFile(st *state.State, guardrails []map[string]any) (string, error) {
	dir := state.EvidenceDir(st.Root, state.RunID(st))
	path := filepath.Join(dir, evidenceGuardrails)
	werr := os.MkdirAll(dir, 0o755)
	if werr == nil {
		werr = fsx.AtomicWriteBytes(path, []byte(renderGuardrailsMarkdown(guardrails)))
	}
	if werr != nil {
		return "", &mcpserver.InfraError{
			Msg:        fmt.Sprintf("guardrails file write failed: %s", path),
			Suggestion: fmt.Sprintf("make sure %s.evidence/ is a writable directory and guardrails.md is a file, then call plan_prepare again", state.RunID(st)),
			Cause:      werr,
		}
	}
	return path, nil
}

const evidenceStyleGuide = "style-guide.md"

// writeStyleGuideFile writes <runId>.evidence/style-guide.md for st and
// returns its path.
func writeStyleGuideFile(st *state.State, guide string) (string, error) {
	dir := state.EvidenceDir(st.Root, state.RunID(st))
	path := filepath.Join(dir, evidenceStyleGuide)
	werr := os.MkdirAll(dir, 0o755)
	if werr == nil {
		werr = fsx.AtomicWriteBytes(path, []byte(guide))
	}
	if werr != nil {
		return "", &mcpserver.InfraError{
			Msg:        fmt.Sprintf("style guide file write failed: %s", path),
			Suggestion: fmt.Sprintf("make sure %s.evidence/ is a writable directory and style-guide.md is a file, then call plan_prepare again", state.RunID(st)),
			Cause:      werr,
		}
	}
	return path, nil
}

// ---------------------------------------------------------------------------
// plan_prepare core logic
// ---------------------------------------------------------------------------

// planPrepareCore is the core logic, separated from the handler for
// testability. mainRoot anchors config/.sdlc-v2/runs/ lookups;
// contentRoot anchors OpenSpec content and git-branch detection (OpenSpec
// scans live on the active branch in the active worktree).
func planPrepareCore(mainRoot, contentRoot string, in PlanPrepareIn) (PlanPrepareOut, error) {
	errs := []string{}

	// Config-version gate: hard-abort with a minimal errors-only payload on config
	// migration failure, mirroring plan.js's ensureConfigVersion short-circuit
	// (main() returns before touching openspec/guardrails/lanes/etc). Go's
	// fixed output schema cannot reproduce JS's differently-shaped early
	// payload ({errors, flags, migration}); this returns the same
	// PlanPrepareOut type with only Errors populated.
	if !in.SkipConfigCheck {
		if err := configmigrate.Verify(mainRoot); err != nil {
			errs = append(errs, fmt.Sprintf("config-version: %s", err.Error()))
			return PlanPrepareOut{Errors: errs}, nil
		}
	}

	// Run selection: stable run ID, resume mode. On resume, in now carries
	// the saved userPrompt/flags and ResolveTemplate is forced on.
	run, in, err := selectPlanRun(mainRoot, contentRoot, in)
	if err != nil {
		return PlanPrepareOut{}, err
	}

	// 1. OpenSpec detection.
	openspecInfo, cliErr := openspec.DetectActiveChangesCLI(contentRoot)
	if cliErr != nil {
		errs = append(errs, openspecCLIUnavailablePrefix+cliErr.Error())
	}
	if openspecInfo.Present {
		openspecInfo.Authoritative = &OpenspecAuthoritative{
			Path:       "openspec/config.yaml",
			SpecsCount: openspecInfo.SpecsCount,
		}
	}

	// 1a. Plan template detection.
	planTemplate := PlanTemplate{}
	planTemplatePath := filepath.Join(mainRoot, paths.DataDir, paths.PlanTemplateFile)
	if fileExists(planTemplatePath) {
		p := planTemplatePath
		planTemplate.Path = &p
	}

	// 2. --from-openspec validation.
	var fromOpenspecResult *FromOpenspecResult
	openspecContext := OpenspecContext{}
	if in.FromOpenspec != "" {
		validation := validateChange(contentRoot, in.FromOpenspec)
		fromOpenspecResult = &FromOpenspecResult{
			Valid:          validation.Valid,
			ChangeName:     in.FromOpenspec,
			HasProposal:    validation.HasProposal,
			DeltaSpecCount: validation.DeltaSpecCount,
			HasDesign:      validation.HasDesign,
			HasTasks:       validation.HasTasks,
			TasksDone:      validation.TasksDone,
			TasksTotal:     validation.TasksTotal,
			Stage:          validation.Stage,
			DeltaSpecPaths: validation.DeltaSpecPaths,
		}

		if !validation.Valid {
			for _, e := range validation.Errors {
				if !strings.HasPrefix(e, "Warning:") {
					// appendUnique: a missing CLI fails both detection
					// and validation with the same text.
					errs = appendUnique(errs, e)
				}
			}
		}

		// 2a. Parse tasks.md and compute which lines are still missing an
		// inline <!-- ref:<ref> --> comment. plan_prepare runs inside plan
		// mode and must not write git-tracked files — the actual stamp is
		// applied later by execute_state({action:"init"}), once the plan is
		// approved (see stampTaskRefs). TasksUpdated here is a PENDING count,
		// not a record of a write plan_prepare itself performed.
		if validation.Valid && validation.HasTasks && isSafeChangeName(in.FromOpenspec) {
			tasksPath := filepath.Join(contentRoot, "openspec", "changes", in.FromOpenspec, "tasks.md")
			if original, err := os.ReadFile(tasksPath); err == nil {
				_, parsed, updated := pendingTaskRefs(string(original))
				openspecContext.Tasks = parsed
				openspecContext.TasksUpdated = updated
			}
			// Read failures are non-fatal in plan.js (stderr warning only);
			// silently absorbed here for the same "do not block prepare"
			// contract.
		}

		// 2b. Requirement inventory — only runs for a valid change.
		if validation.Valid {
			inv := getRequirementInventory(contentRoot, in.FromOpenspec)
			if inv.OK {
				openspecContext.Requirements = inv.Requirements
			} else {
				openspecContext.RequirementsError = inv.Error
			}
		}
	}

	// 3. Guardrails from the "plan" config section.
	guardrails, guardErr := loadGuardrails(mainRoot)
	if guardErr != "" {
		errs = append(errs, guardErr)
	}

	// 3a. Guardrail counts for the dashboard plan setup tile. Nothing is
	// written on a resume call (the state file stays byte-identical), when
	// the run has no named branch (run.st is nil), or when loadGuardrails
	// returned an error (the call adds no key and leaves a key from an
	// earlier call as it is). loadGuardrails returns an empty list with no
	// error when plan.guardrails is not an array, so that case stores zeros.
	if run.st != nil && !in.Resume && guardErr == "" {
		run.st.Data["guardrailCounts"] = countGuardrails(guardrails)
		if err := planCountsWrite(run.st); err != nil {
			return PlanPrepareOut{}, planStateWriteError(run.st.Path, filepath.Join(mainRoot, paths.DataDir, paths.RunsSubdir), err)
		}
	}

	// 3b. Plan style (personal preference) and plan tasks (team contract).
	planStyle, styleErr := loadPlanStyle(mainRoot)
	if styleErr != "" {
		errs = append(errs, styleErr)
	}
	planTasks := loadPlanTasks(mainRoot)

	// 3c. guardrails.md and style-guide.md in the run's evidence directory.
	runID, guardrailsFile, styleGuideFile := "", "", ""
	if run.st != nil {
		runID = state.RunID(run.st)
		p, err := writeGuardrailsFile(run.st, guardrails)
		if err != nil {
			return PlanPrepareOut{}, err
		}
		guardrailsFile = p
		sp, err := writeStyleGuideFile(run.st, planStyle.WritingGuide)
		if err != nil {
			return PlanPrepareOut{}, err
		}
		styleGuideFile = sp
	}

	// 4. plan-explore discovery pack (an in-process call, not a subprocess).
	// A resume call keeps the zero value: the run's research already exists,
	// so no new explore tempdir is created.
	var explorePack ExplorePack
	if !in.Resume {
		explorePack = buildExplorePack(mainRoot, contentRoot, in.FromOpenspec, in.UserPrompt)
	}

	// 5. G17 dispatch + githubHosting signals.
	githubHosting := buildGithubHosting(mainRoot)
	g17Dispatch := buildG17Dispatch()

	// 6. Lane fan-out + lens reviewer signals.
	lanes := buildLanes(g17Dispatch)
	lensReviewers := buildLensReviewers()

	// 7a. Intake audit dispatch.
	intakeAuditDispatch := buildIntakeAuditDispatch()

	// 8. Template resolution (only when resolveTemplate=true).
	var templateResolution *TemplateResolution
	if in.ResolveTemplate {
		tmpl, tmplErrs := buildTemplateResolution(mainRoot, in, planTemplate.Path)
		if tmplErrs != nil {
			errs = append(errs, tmplErrs...)
		}
		templateResolution = tmpl
		if in.Resume && templateResolution != nil {
			templateResolution.Next = run.next
		}
	}

	return PlanPrepareOut{
		Next:                run.next,
		RunID:               runID,
		GuardrailsFile:      guardrailsFile,
		StyleGuideFile:      styleGuideFile,
		Openspec:            openspecInfo,
		FromOpenspec:        fromOpenspecResult,
		OpenspecContext:     openspecContext,
		Guardrails:          guardrails,
		Style:               planStyle,
		Tasks:               planTasks,
		ExplorePack:         explorePack,
		PlanTemplate:        planTemplate,
		GithubHosting:       githubHosting,
		G17Dispatch:         g17Dispatch,
		IntakeAuditDispatch: intakeAuditDispatch,
		Lanes:               lanes,
		LensReviewers:       lensReviewers,
		GateChecks:          buildGateChecks(),
		ReviewLoop:          ReviewLoop{MaxRounds: maxReviewRounds},
		Template:            templateResolution,
		Errors:              errs,
	}, nil
}

// ---------------------------------------------------------------------------
// plan_mark
// ---------------------------------------------------------------------------

// validMarkers is the plan_mark marker enum. It is deliberately WIDER than
// plan.js's CLI-only VALID_MARK_NAMES (plan-file, guardrailsEvaluated,
// critiqueRan): the task's own binding Contract adds "skillInvoked" as a
// fourth valid value (skillInvoked is otherwise only ever written
// automatically during plan_prepare, never via an explicit CLI --mark in
// the JS original), and "done" as a fifth: a terminal marker the plan
// SKILL.md stamps right before ExitPlanMode to signal the plan is finished.
// "done" is deliberately excluded from stop_hooks.go's requiredPlanMarkers —
// it gates *whether* those four markers are checked at all (see
// planIntegrityFromState), it is not itself one of the checked markers.
//
// "guardrailResults" and "criticalDecisions" are a sixth/seventh kind:
// structured-data markers (see PlanMarkIn.Data) that append to their own
// top-level st.Data key instead of stamping a timestamp into planIntegrity —
// they never participate in the requiredPlanMarkers check.
//
// "checkpoint" is an eighth kind: it also owns its own top-level st.Data
// key ("checkpoint"), but unlike guardrailResults/criticalDecisions it
// REPLACES that key's value on every call rather than appending to it — see
// PlanCheckpoint. It is deliberately absent from structuredDataMarkers below
// (that map is append-only) and is handled by its own branch in planMark.
//
// "review-round" is a ninth kind: it owns the top-level st.Data key
// "reviewRounds", a list of PlanReviewRound sorted by round. Each call
// replaces the entry with the same round, or inserts a new one, because the
// plan skill can send the same round twice after a resume. Like
// "checkpoint", it is absent from structuredDataMarkers and has its own
// branch in planMark, but it returns no Next.
//
// "review-outcome" is a tenth kind: it owns the top-level st.Data key
// "reviewOutcome", a PlanReviewOutcome that holds the user's answer to
// each finding still open at the review-loop limit. Like "checkpoint", it
// replaces its key on every call and returns a Next.
//
// "stopped" is an eleventh kind: a terminal timestamp marker in
// planIntegrity, like "done", that records a user stop. Unlike the other
// timestamp markers it keeps its first time on a repeat call. It is refused
// on a done run, and a "done" call on a stopped run is refused. A
// "review-outcome" call with a "stop" choice stamps it in the same write.
var validMarkers = map[string]bool{
	"plan-file":           true,
	"skillInvoked":        true,
	"guardrailsEvaluated": true,
	"critiqueRan":         true,
	"done":                true,
	"guardrailResults":    true,
	"criticalDecisions":   true,
	"checkpoint":          true,
	"review-round":        true,
	"review-outcome":      true,
	state.PlanStoppedKey:  true,
}

// structuredDataMarkers maps a plan_mark structured-data marker name to the
// key inside PlanMarkIn.Data holding its array payload
// (plan_mark({marker:"guardrailResults", data:{results:[...]}}) and
// plan_mark({marker:"criticalDecisions", data:{decisions:[...]}})).
var structuredDataMarkers = map[string]string{
	"guardrailResults":  "results",
	"criticalDecisions": "decisions",
}

// normalizeCriticalDecisions stamps the call-time "at" timestamp onto every
// "criticalDecisions" entry — overwriting any caller-supplied "at" — and
// defaults a missing "rejected" field to an empty list. An entry that
// already carries "rejected" (expected shape [{option,why}]) is otherwise
// stored unchanged. It never touches "guardrailResults", which appends its
// raw payload as-is (byte-identical to input) via the caller's separate
// branch. A non-object entry (not map[string]any) passes through unchanged,
// since it has no "at"/"rejected" fields to normalize.
func normalizeCriticalDecisions(entries []any, at string) []any {
	normalized := make([]any, len(entries))
	for i, e := range entries {
		m, ok := e.(map[string]any)
		if !ok {
			normalized[i] = e
			continue
		}
		copied := make(map[string]any, len(m)+2)
		for k, v := range m {
			copied[k] = v
		}
		if _, hasRejected := copied["rejected"]; !hasRejected {
			copied["rejected"] = []any{}
		}
		copied["at"] = at
		normalized[i] = copied
	}
	return normalized
}

// markerKey maps a marker name to its planIntegrity JSON key, mirroring
// plan.js's markerKey ('plan-file' -> 'planFile'; others map identity).
func markerKey(marker string) string {
	if marker == "plan-file" {
		return "planFile"
	}
	return marker
}

// PlanCheckpoint is the "checkpoint" marker's payload: the plan run's
// current SKILL.md step, its retry/iteration counter within that step, and
// the writer IDs the current fan-out is waiting on. Stored whole at
// st.Data["checkpoint"], replacing any previous value (see validMarkers).
type PlanCheckpoint struct {
	Step            string   `json:"step"`
	Iteration       int      `json:"iteration"`
	ExpectedWriters []string `json:"expectedWriters"`
	UpdatedAt       string   `json:"updatedAt"`
}

// writerIDRe validates a single PlanCheckpoint.ExpectedWriters entry: it
// must start with a letter or digit, followed by up to 63 more letters,
// digits, dots, underscores or hyphens (max 64 total). The evidence store
// (plan_support evidence_* actions) validates writer IDs with it too.
var writerIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// validCheckpointSteps lists the plan SKILL.md step identifiers a
// "checkpoint" marker may record, including the two review sub-steps 6.5
// (lane fan-out) and 6.6 (lens reviewers).
var validCheckpointSteps = []string{"0", "1", "2", "3", "4", "5", "6", "6.5", "6.6", "7"}

// validateCheckpointData validates and parses the "checkpoint" marker's
// data payload into a PlanCheckpoint (UpdatedAt is left zero; the caller
// stamps it at write time). Every failure is a DomainError with a non-empty
// Suggestion; nothing is written to state by this function.
func validateCheckpointData(data map[string]any) (PlanCheckpoint, error) {
	if len(data) == 0 {
		return PlanCheckpoint{}, &mcpserver.DomainError{
			Msg:        `checkpoint needs data {step, iteration, expectedWriters}`,
			Suggestion: `call plan_mark with the same runId and data {step:"3", iteration:1}`,
		}
	}

	for k := range data {
		switch k {
		case "step", "iteration", "expectedWriters":
		default:
			return PlanCheckpoint{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("checkpoint data has unknown key %q", k),
				Suggestion: fmt.Sprintf("remove %q; allowed keys: step, iteration, expectedWriters", k),
			}
		}
	}

	step, _ := data["step"].(string)
	if !slices.Contains(validCheckpointSteps, step) {
		return PlanCheckpoint{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("checkpoint step %q is not valid — valid steps: %s", step, strings.Join(validCheckpointSteps, ", ")),
			Suggestion: `pass step as one of these strings, e.g. data {step:"3"}`,
		}
	}

	iteration := 0
	if raw, present := data["iteration"]; present {
		// JSON numbers always decode to float64 (matching intField's
		// convention elsewhere in this package); anything else, or a
		// non-whole or negative value, is rejected.
		f, ok := raw.(float64)
		if !ok || f < 0 || f != math.Trunc(f) {
			return PlanCheckpoint{}, &mcpserver.DomainError{
				Msg:        "checkpoint iteration must be an integer >= 0",
				Suggestion: `pass iteration as a whole number, e.g. data {step:"3", iteration:1}`,
			}
		}
		iteration = int(f)
	}

	var expectedWriters []string
	if raw, present := data["expectedWriters"]; present {
		arr, ok := raw.([]any)
		if !ok {
			return PlanCheckpoint{}, &mcpserver.DomainError{
				Msg:        "checkpoint expectedWriters must be a JSON array of writer IDs",
				Suggestion: `pass expectedWriters as an array, e.g. data {step:"3", expectedWriters:["lane-static-structural-r1"]}`,
			}
		}
		if len(arr) > 32 {
			return PlanCheckpoint{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("checkpoint expectedWriters has %d entries, max 32", len(arr)),
				Suggestion: "pass only the writers of the current fan-out",
			}
		}
		expectedWriters = make([]string, 0, len(arr))
		for i, el := range arr {
			s, _ := el.(string)
			if !writerIDRe.MatchString(s) {
				return PlanCheckpoint{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("checkpoint expectedWriters[%d] %q is not a valid writer ID", i, s),
					Suggestion: "use letters, digits, '.', '_' or '-' (max 64), e.g. lane-static-structural-r1",
				}
			}
			expectedWriters = append(expectedWriters, s)
		}
	}

	return PlanCheckpoint{Step: step, Iteration: iteration, ExpectedWriters: expectedWriters}, nil
}

// planReviewRoundsKey is the plan state data key that holds the list of
// PlanReviewRound entries. The plan_mark review-round marker writes it; the
// dashboard and ship_state cleanup-pipeline read it.
const planReviewRoundsKey = "reviewRounds"

// maxReviewRoundsStored caps the number of entries in st.Data[planReviewRoundsKey].
const maxReviewRoundsStored = 20

// maxReviewRoundLenses caps PlanReviewRound.Lenses, the same cap as
// PlanCheckpoint.ExpectedWriters.
const maxReviewRoundLenses = 32

// maxReviewFindings caps PlanReviewRound.Findings and
// PlanReviewOutcome.Findings.
const maxReviewFindings = 200

// maxOutcomeFieldRunes caps PlanOutcomeFinding.Text and
// PlanOutcomeFinding.Reason, counted in runes.
const maxOutcomeFieldRunes = 200

// findingIDRe validates a review finding ID: "f-" plus 8 lower-case hex
// characters, the id that plan_support merge_results gives each issue in
// allIssues.
var findingIDRe = regexp.MustCompile(`^f-[0-9a-f]{8}$`)

// findingIDSuggestion is the Suggestion for a finding id that fails
// findingIDRe.
const findingIDSuggestion = "Pass the id from merge_results allIssues."

// findingIDError is the DomainError for a finding id that fails findingIDRe.
// field names the payload entry, e.g. "review-round findings[0]". The
// message quotes findingIDRe itself, so the pattern has one source.
func findingIDError(field, id string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("%s.id %q does not match %s", field, id, findingIDRe.String()),
		Suggestion: findingIDSuggestion,
	}
}

// duplicateFindingIDError is the DomainError for a finding id that appears
// twice in one payload. field names the second entry; first is the index of
// the first entry with the same id.
func duplicateFindingIDError(field, id string, first int) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("%s.id %q repeats findings[%d].id", field, id, first),
		Suggestion: fmt.Sprintf("Pass each finding id once. Remove the second %q entry.", id),
	}
}

// PlanReviewRound is one entry of data.reviewRounds: the result of one plan
// review round of the plan skill. Found is the blocking-issue count of the
// round's merge_results call (its blockingCount); Fixed is how many of them
// the round fixed. Findings is nil when the caller sent no findings key (the
// JSON key is then absent), and points to an empty list when the caller
// sent findings: [].
type PlanReviewRound struct {
	Round        int                 `json:"round"`
	MergedStatus string              `json:"mergedStatus"` // planStatusApproved | planStatusIssuesFound
	Found        int                 `json:"found"`
	Fixed        int                 `json:"fixed"`
	Lenses       []PlanRoundLens     `json:"lenses"`
	Findings     *[]PlanRoundFinding `json:"findings,omitempty"`
}

// PlanRoundFinding is one finding of a PlanReviewRound: its merge_results
// id and whether the round fixed it.
type PlanRoundFinding struct {
	ID    string `json:"id"` // matches findingIDRe
	Fixed bool   `json:"fixed"`
}

// PlanReviewOutcome is the "review-outcome" marker's payload, stored at
// st.Data["reviewOutcome"]: the user's answer to each finding that was
// still open when the review loop reached its limit. Each call replaces
// the stored value.
type PlanReviewOutcome struct {
	Findings []PlanOutcomeFinding `json:"findings"`
}

// The PlanOutcomeFinding.Choice values. They are the only source of the
// choice set.
const (
	// outcomeChoiceAccepted: the user accepts the open finding as is.
	outcomeChoiceAccepted = "accepted"
	// outcomeChoiceRejected: the user rejects the open finding.
	outcomeChoiceRejected = "rejected"
	// outcomeChoiceStop: the user ends the plan run on this finding.
	outcomeChoiceStop = "stop"
)

// PlanOutcomeFinding is one answered finding of a PlanReviewOutcome.
type PlanOutcomeFinding struct {
	ID     string `json:"id"`     // matches findingIDRe
	Text   string `json:"text"`   // max maxOutcomeFieldRunes runes
	Choice string `json:"choice"` // outcomeChoiceAccepted | outcomeChoiceRejected | outcomeChoiceStop
	Reason string `json:"reason"` // max maxOutcomeFieldRunes runes
}

// reviewOutcomeNext is the Next of a successful "review-outcome" call with
// no "stop" choice. reviewOutcomeStopNext is the Next when at least one
// choice is "stop". The handler picks one, so the caller does not branch.
const (
	reviewOutcomeNext     = "Outcome stored. No choice is stop: run Create-flow authoring (Create flow only), then Step 6.5."
	reviewOutcomeStopNext = "Outcome stored. The run is stopped. Offer harden when interactive, then end the run and report the open findings. Do not hand off the plan."
	// reviewOutcomeStopOnDoneNext replaces reviewOutcomeStopNext when the
	// run is done: the outcome is stored, but nothing is stamped.
	reviewOutcomeStopOnDoneNext = "Outcome stored. The run is done, so stopped is not recorded. Report the open findings. Do not hand off the plan again."
)

// reviewOutcomeHasStop reports whether at least one finding of o has the
// "stop" choice.
func reviewOutcomeHasStop(o PlanReviewOutcome) bool {
	for _, f := range o.Findings {
		if f.Choice == outcomeChoiceStop {
			return true
		}
	}
	return false
}

// reviewOutcomeNextFor returns the Next of a successful "review-outcome"
// call for the stored outcome o.
func reviewOutcomeNextFor(o PlanReviewOutcome) string {
	if reviewOutcomeHasStop(o) {
		return reviewOutcomeStopNext
	}
	return reviewOutcomeNext
}

// stoppedNext is the Next of a successful "stopped" plan_mark call.
const stoppedNext = "Run stopped. Print the plan file path and the step. End the plan. Do not hand off the plan."

// stoppedOnDoneSuggestion and doneOnStoppedSuggestion are the Suggestions
// of the DomainErrors for a "stopped" call on a done run and a "done" call
// on a stopped run.
const (
	stoppedOnDoneSuggestion = "The run is closed. Do not write stopped after done."
	doneOnStoppedSuggestion = "The user stopped this run. Start a new plan run."
)

// stoppedOnDoneMsg is the text for a stop on a done run: the Msg of the
// "stopped" DomainError and the "review-outcome" warning.
func stoppedOnDoneMsg(runID string) string {
	return fmt.Sprintf("plan run %s is done; stopped not recorded", runID)
}

// The Status values of PlanStopResult.
const (
	stopStatusStamped     = "stamped"
	stopStatusKept        = "kept"
	stopStatusNotRecorded = "not recorded"
)

// PlanStopResult tells what a plan_mark call did to planIntegrity.stopped.
type PlanStopResult struct {
	// At is the stored stop time: the time that this call wrote
	// ("stamped") or the first time ("kept"). Empty for "not recorded".
	At string `json:"at,omitempty"`
	// Status is "stamped" (this call wrote the time), "kept" (the run was
	// already stopped, so the time did not change) or "not recorded" (the
	// run is done, so nothing was stamped).
	Status string `json:"status"`
}

// PlanRoundLens is the verdict of one review lens in a PlanReviewRound.
type PlanRoundLens struct {
	Name    string `json:"name"`    // matches writerIDRe
	Verdict string `json:"verdict"` // planStatusApproved | planStatusIssuesFound
}

// reviewRoundStatusSuggestion is the Suggestion for an out-of-enum
// mergedStatus or lens verdict.
var reviewRoundStatusSuggestion = fmt.Sprintf("pass exactly %q or %q", planStatusApproved, planStatusIssuesFound)

// reviewRoundInt reads a required whole-number field of the "review-round"
// payload. JSON numbers decode to float64; a missing key, another type, a
// fraction, or a value below lowest is rejected.
func reviewRoundInt(data map[string]any, key string, lowest int) (int, error) {
	f, ok := data[key].(float64)
	if !ok || f < float64(lowest) || f != math.Trunc(f) {
		return 0, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-round %s must be a whole number >= %d", key, lowest),
			Suggestion: fmt.Sprintf("pass %s as a whole number >= %d, e.g. data {round:2, mergedStatus:%q, found:4, fixed:4, lenses:[]}", key, lowest, planStatusIssuesFound),
		}
	}
	return int(f), nil
}

// validateReviewRoundData validates and parses the "review-round" marker's
// data payload into a PlanReviewRound. The keys round, mergedStatus, found,
// fixed and lenses are required; findings is optional. Every failure is a
// DomainError with a non-empty Suggestion; nothing is written to state by
// this function. The cap on stored rounds needs the state file, so planMark
// checks it.
func validateReviewRoundData(data map[string]any) (PlanReviewRound, error) {
	const requiredKeys = "round, mergedStatus, found, fixed, lenses"
	const allowedKeys = requiredKeys + ", findings"
	if len(data) == 0 {
		return PlanReviewRound{}, &mcpserver.DomainError{
			Msg:        "review-round needs data {" + requiredKeys + "}",
			Suggestion: fmt.Sprintf("call plan_mark with the same runId and data {round:1, mergedStatus:%q, found:0, fixed:0, lenses:[]}; keys: %s", planStatusApproved, allowedKeys),
		}
	}

	for k := range data {
		switch k {
		case "round", "mergedStatus", "found", "fixed", "lenses", "findings":
		default:
			return PlanReviewRound{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round data has unknown key %q", k),
				Suggestion: fmt.Sprintf("remove %q; allowed keys: %s", k, allowedKeys),
			}
		}
	}

	round, err := reviewRoundInt(data, "round", 1)
	if err != nil {
		return PlanReviewRound{}, err
	}
	found, err := reviewRoundInt(data, "found", 0)
	if err != nil {
		return PlanReviewRound{}, err
	}
	fixed, err := reviewRoundInt(data, "fixed", 0)
	if err != nil {
		return PlanReviewRound{}, err
	}

	mergedStatus, _ := data["mergedStatus"].(string)
	if mergedStatus != planStatusApproved && mergedStatus != planStatusIssuesFound {
		return PlanReviewRound{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-round mergedStatus %q is not valid", mergedStatus),
			Suggestion: reviewRoundStatusSuggestion + " as mergedStatus (the mergedStatus of merge_results)",
		}
	}

	arr, ok := data["lenses"].([]any)
	if !ok {
		return PlanReviewRound{}, &mcpserver.DomainError{
			Msg:        "review-round lenses must be a JSON array of {name, verdict}",
			Suggestion: fmt.Sprintf("pass lenses as an array, e.g. lenses:[{name:\"risk\", verdict:%q}]; pass [] when no lens ran", planStatusApproved),
		}
	}
	if len(arr) > maxReviewRoundLenses {
		return PlanReviewRound{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-round lenses has %d entries, max %d", len(arr), maxReviewRoundLenses),
			Suggestion: "pass only the lenses of this round",
		}
	}
	lenses := make([]PlanRoundLens, 0, len(arr))
	for i, el := range arr {
		obj, ok := el.(map[string]any)
		if !ok {
			return PlanReviewRound{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round lenses[%d] must be an object {name, verdict}", i),
				Suggestion: fmt.Sprintf("pass each lens as {name:\"risk\", verdict:%q}", planStatusApproved),
			}
		}
		for k := range obj {
			if k != "name" && k != "verdict" {
				return PlanReviewRound{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("review-round lenses[%d] has unknown key %q", i, k),
					Suggestion: fmt.Sprintf("remove %q; allowed lens keys: name, verdict", k),
				}
			}
		}
		name, _ := obj["name"].(string)
		if !writerIDRe.MatchString(name) {
			return PlanReviewRound{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round lenses[%d].name %q is not a valid lens name", i, name),
				Suggestion: "use letters, digits, '.', '_' or '-' (max 64), e.g. architecture",
			}
		}
		verdict, _ := obj["verdict"].(string)
		if verdict != planStatusApproved && verdict != planStatusIssuesFound {
			return PlanReviewRound{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round lenses[%d].verdict %q is not valid", i, verdict),
				Suggestion: reviewRoundStatusSuggestion + " as verdict",
			}
		}
		lenses = append(lenses, PlanRoundLens{Name: name, Verdict: verdict})
	}

	rr := PlanReviewRound{Round: round, MergedStatus: mergedStatus, Found: found, Fixed: fixed, Lenses: lenses}
	if raw, present := data["findings"]; present {
		findings, err := validateRoundFindings(raw)
		if err != nil {
			return PlanReviewRound{}, err
		}
		rr.Findings = &findings
	}
	return rr, nil
}

// validateRoundFindings validates the optional "findings" value of a
// "review-round" payload: a JSON array of at most maxReviewFindings
// {id, fixed} objects. It returns a non-nil list, empty for [], so the
// stored key holds [] and not null. Every failure is a DomainError with a
// non-empty Suggestion.
func validateRoundFindings(raw any) ([]PlanRoundFinding, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, &mcpserver.DomainError{
			Msg:        "review-round findings must be a JSON array of {id, fixed}",
			Suggestion: `pass findings as an array, e.g. findings:[{id:"f-3a9c1e07", fixed:true}]; pass [] when the round found nothing`,
		}
	}
	if len(arr) > maxReviewFindings {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-round findings has %d entries, max %d", len(arr), maxReviewFindings),
			Suggestion: fmt.Sprintf("pass at most %d findings: only the findings of this round", maxReviewFindings),
		}
	}
	findings := make([]PlanRoundFinding, 0, len(arr))
	seen := make(map[string]int, len(arr))
	for i, el := range arr {
		obj, ok := el.(map[string]any)
		if !ok {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round findings[%d] must be an object {id, fixed}", i),
				Suggestion: `pass each finding as {id:"f-3a9c1e07", fixed:true}`,
			}
		}
		for k := range obj {
			if k != "id" && k != "fixed" {
				return nil, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("review-round findings[%d] has unknown key %q", i, k),
					Suggestion: fmt.Sprintf("remove %q; allowed finding keys: id, fixed", k),
				}
			}
		}
		id, _ := obj["id"].(string)
		field := fmt.Sprintf("review-round findings[%d]", i)
		if !findingIDRe.MatchString(id) {
			return nil, findingIDError(field, id)
		}
		if first, dup := seen[id]; dup {
			return nil, duplicateFindingIDError(field, id, first)
		}
		seen[id] = i
		fixed, ok := obj["fixed"].(bool)
		if !ok {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-round findings[%d].fixed must be true or false", i),
				Suggestion: "pass fixed as a JSON boolean: true when this round fixed the finding, else false",
			}
		}
		findings = append(findings, PlanRoundFinding{ID: id, Fixed: fixed})
	}
	return findings, nil
}

// validateReviewOutcomeData validates and parses the "review-outcome"
// marker's data payload into a PlanReviewOutcome. data must hold only
// "findings": a non-empty array of at most maxReviewFindings entries, each
// with exactly the string keys id, text, choice and reason. Every failure
// is a DomainError with a non-empty Suggestion; nothing is written to state
// by this function.
func validateReviewOutcomeData(data map[string]any) (PlanReviewOutcome, error) {
	for k := range data {
		if k != "findings" {
			return PlanReviewOutcome{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-outcome data has unknown key %q", k),
				Suggestion: fmt.Sprintf("Remove %q. The only allowed key is findings.", k),
			}
		}
	}
	raw, present := data["findings"]
	arr, isArray := raw.([]any)
	if present && raw != nil && !isArray {
		return PlanReviewOutcome{}, &mcpserver.DomainError{
			Msg:        "review-outcome findings must be a JSON array of {id, text, choice, reason}",
			Suggestion: `Pass findings as a JSON array, not a string or an object: findings:[{id:"f-9d01aa42", text:"…", choice:"accepted", reason:""}]. The stored outcome is unchanged.`,
		}
	}
	if len(arr) == 0 {
		return PlanReviewOutcome{}, &mcpserver.DomainError{
			Msg:        "review-outcome needs data {findings} with at least one entry {id, text, choice, reason}",
			Suggestion: "Pass at least one answered finding. The stored outcome is unchanged.",
		}
	}
	if len(arr) > maxReviewFindings {
		return PlanReviewOutcome{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-outcome findings has %d entries, max %d", len(arr), maxReviewFindings),
			Suggestion: "Stop and report the open findings. Do not call review-outcome.",
		}
	}

	const allFieldsSuggestion = `Give all 4 fields for each finding. Use an empty reason only as "".`
	findings := make([]PlanOutcomeFinding, 0, len(arr))
	seen := make(map[string]int, len(arr))
	for i, el := range arr {
		obj, ok := el.(map[string]any)
		if !ok {
			return PlanReviewOutcome{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-outcome findings[%d] must be an object {id, text, choice, reason}", i),
				Suggestion: allFieldsSuggestion,
			}
		}
		for k := range obj {
			switch k {
			case "id", "text", "choice", "reason":
			default:
				return PlanReviewOutcome{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("review-outcome findings[%d] has unknown key %q", i, k),
					Suggestion: fmt.Sprintf("Remove %q. The allowed finding keys are id, text, choice, and reason.", k),
				}
			}
		}
		fields := make(map[string]string, 4)
		for _, k := range []string{"id", "text", "choice", "reason"} {
			s, ok := obj[k].(string)
			if !ok {
				return PlanReviewOutcome{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("review-outcome findings[%d] has no string %s", i, k),
					Suggestion: allFieldsSuggestion,
				}
			}
			fields[k] = s
		}
		field := fmt.Sprintf("review-outcome findings[%d]", i)
		if !findingIDRe.MatchString(fields["id"]) {
			return PlanReviewOutcome{}, findingIDError(field, fields["id"])
		}
		if first, dup := seen[fields["id"]]; dup {
			return PlanReviewOutcome{}, duplicateFindingIDError(field, fields["id"], first)
		}
		seen[fields["id"]] = i
		switch fields["choice"] {
		case outcomeChoiceAccepted, outcomeChoiceRejected, outcomeChoiceStop:
		default:
			return PlanReviewOutcome{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("review-outcome findings[%d].choice %q is not valid", i, fields["choice"]),
				Suggestion: fmt.Sprintf("Use %s, %s, or %s.", outcomeChoiceAccepted, outcomeChoiceRejected, outcomeChoiceStop),
			}
		}
		for _, k := range []string{"text", "reason"} {
			if n := utf8.RuneCountInString(fields[k]); n > maxOutcomeFieldRunes {
				return PlanReviewOutcome{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("review-outcome findings[%d].%s has %d characters, max %d", i, k, n, maxOutcomeFieldRunes),
					Suggestion: fmt.Sprintf("Shorten the text to %d characters.", maxOutcomeFieldRunes),
				}
			}
		}
		findings = append(findings, PlanOutcomeFinding{ID: fields["id"], Text: fields["text"], Choice: fields["choice"], Reason: fields["reason"]})
	}
	return PlanReviewOutcome{Findings: findings}, nil
}

// upsertReviewRound returns the stored reviewRounds list with rr in place
// of the entry with the same round (or added), sorted by round. raw is
// st.Data["reviewRounds"]: absent, a []PlanReviewRound, or the []any a state
// file decodes to. A list with more than maxReviewRoundsStored entries after
// the upsert is a DomainError; a stored value that is not a list of rounds
// is a DataError. Neither error changes st.
func upsertReviewRound(raw any, rr PlanReviewRound) ([]PlanReviewRound, error) {
	var rounds []PlanReviewRound
	if raw != nil {
		b, err := json.Marshal(raw)
		if err == nil {
			err = json.Unmarshal(b, &rounds)
		}
		if err != nil {
			return nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("plan state reviewRounds is not a list of review rounds: %s", err.Error()),
				Suggestion: "Remove the reviewRounds key from the plan state file, then send each review-round again.",
				Cause:      err,
			}
		}
	}

	out := make([]PlanReviewRound, 0, len(rounds)+1)
	for _, r := range rounds {
		if r.Round != rr.Round {
			out = append(out, r)
		}
	}
	out = append(out, rr)
	if len(out) > maxReviewRoundsStored {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("review-round %d would store %d rounds, max %d", rr.Round, len(out), maxReviewRoundsStored),
			Suggestion: "Resend an existing round number to replace its entry; the plan review loop stops long before this limit.",
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Round < out[j].Round })
	return out, nil
}

// checkpointNext builds the "checkpoint" marker's Next instruction: the
// step-continuation sentence, a last-round warning at the Step 5 review-loop
// limit (maxReviewRounds) or a past-the-limit warning after it, plus the full custom-instructions text when the
// "planStyle" config section has any. The section is read fresh on every
// call, never cached, so an edit to local.toml takes effect at the next
// checkpoint without restarting the MCP server.
func checkpointNext(mainRoot string, cp PlanCheckpoint) string {
	next := fmt.Sprintf("Checkpoint saved at step %s. Continue step %s.", cp.Step, cp.Step)
	if cp.Step == "5" && cp.Iteration == maxReviewRounds {
		next += fmt.Sprintf(" This is review round %d of %d, the last round. If blocking issues remain after it, ask the user with AskUserQuestion; do not start round %d.", maxReviewRounds, maxReviewRounds, maxReviewRounds+1)
	} else if cp.Step == "5" && cp.Iteration > maxReviewRounds {
		next += fmt.Sprintf(" Review round %d is past the limit of %d rounds. If blocking issues remain, ask the user with AskUserQuestion; do not start another round.", cp.Iteration, maxReviewRounds)
	}
	style, styleErr := loadPlanStyle(mainRoot)
	if len(style.Instructions) > 0 {
		next += "\nCustom plan instructions (follow them in this step):\n" + commstyle.InstructionsText(style.Instructions)
	}
	if styleErr != "" {
		next += fmt.Sprintf(" Warning: %s — custom plan instructions could not be loaded; fix local.toml.", styleErr)
	}
	return next
}

// ---------------------------------------------------------------------------
// Plan timing (start to last plan-file edit)
//
// Every plan_mark call refreshes st.Data["planTiming"] from the run's
// skillInvoked timestamp and the plan file's current mtime, so the run's
// duration always reflects the last edit to the plan document — never the
// time of the marker call itself (a "done" call minutes after the last edit
// still reports the edit time). The "done" marker additionally appends a
// durable history record, since ship's cleanup step or the GC TTL sweep
// deletes the plan state file later (see docs/internal/plan-architecture.md's
// Lifecycle section) — without this, the timing would be lost when the run
// file goes.
// ---------------------------------------------------------------------------

// refreshPlanTiming updates st.Data["planTiming"] ({startedAt,
// lastModifiedAt, durationMs}) from st.Data["planIntegrity"]["skillInvoked"]
// and the plan file's mtime. A relative st.Data["planFilePath"] is resolved
// against contentRoot and normalized in place (filepath.Join + Clean) so
// every later reader — this run's own history record, and ship_report.go's
// shipPlanTimingFor plan_file comparison — sees an absolute, cleaned path.
//
// Any missing or unusable input (no skillInvoked, no planFilePath, or a
// plan file that cannot be stat'ed) leaves planTiming and planFilePath
// exactly as they were — absent on a fresh run, or the previous value on a
// later call whose plan file momentarily disappeared. The caller's marker
// write still proceeds either way; timing is best-effort, never a reason to
// fail plan_mark.
func refreshPlanTiming(st *state.State, contentRoot string) {
	integrity, _ := st.Data["planIntegrity"].(map[string]any)
	skillInvoked, _ := integrity["skillInvoked"].(string)
	if skillInvoked == "" {
		return
	}
	startedAt, err := time.Parse(time.RFC3339, skillInvoked)
	if err != nil {
		return
	}

	planFilePath, _ := st.Data["planFilePath"].(string)
	if strings.TrimSpace(planFilePath) == "" {
		return
	}
	resolved := planFilePath
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(contentRoot, resolved)
	}
	resolved = filepath.Clean(resolved)

	info, err := os.Stat(resolved)
	if err != nil {
		return
	}

	lastModifiedAt := info.ModTime().UTC()
	st.Data["planFilePath"] = resolved
	st.Data["planTiming"] = map[string]any{
		"startedAt":      startedAt.UTC().Format(time.RFC3339),
		"lastModifiedAt": lastModifiedAt.Format(time.RFC3339),
		"durationMs":     lastModifiedAt.Sub(startedAt.UTC()).Milliseconds(),
	}
}

// planTimingInt64 reads an integer field out of a planTiming map that may
// hold either an int64 (set in-process by refreshPlanTiming earlier in the
// same call) or a float64 (decoded from a plan state file previously read
// back off disk, where every JSON number is a float64).
func planTimingInt64(timing map[string]any, key string) int64 {
	switch v := timing[key].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	default:
		return 0
	}
}

// appendPlanRunRecord appends one history.RunRecord for this plan run's
// "done" marker: skill "plan", outcome "done", branch, and the
// duration_ms/started_at/last_modified_at/plan_file fields that
// shipPlanTimingFor (ship_report.go) reads back from the latest skill:"plan"
// record. It mirrors ship_state.go's
// shipStateHistoryRecord (same history.NewFileWriter(historyDir(...)).AppendRun
// call), scoped to plan's own fixed field set.
//
// Returns nil without writing when there is nothing meaningful to record:
// planFilePath was never set, or planTiming was never successfully computed
// (the plan file was never stat-able during this run). A run state value of
// the wrong JSON type (planFilePath, planTiming, planTiming.startedAt,
// planTiming.lastModifiedAt) writes nothing and is returned as err, as is any
// AppendRun error. The caller reports err as a non-fatal warning: the marker
// write itself already succeeded.
//
// The row holds one "plan" phase over the same window as the row. Its wait_ms
// comes from the wait log (phaseWaitMs) for the run's session id. A session id
// that is not text, a window time that is not RFC 3339, or a wait log that
// cannot be read leaves wait_ms out and adds a warning that names the cause; a
// wait log read in part adds a warning and keeps wait_ms. The row is still
// written.
func appendPlanRunRecord(mainRoot, branch string, st *state.State) (warnings []string, err error) {
	planFilePath, err := runStateText(st.Data, "planFilePath", "planFilePath")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(planFilePath) == "" {
		return nil, nil
	}
	timing, ok := st.Data["planTiming"].(map[string]any)
	if !ok {
		if raw := st.Data["planTiming"]; raw != nil {
			return nil, fmt.Errorf("planTiming of the run state is not an object (found %s)", jsonTypeName(raw))
		}
		return nil, nil
	}
	startedAt, err := runStateText(timing, "startedAt", "planTiming.startedAt")
	if err != nil {
		return nil, err
	}
	lastModifiedAt, err := runStateText(timing, "lastModifiedAt", "planTiming.lastModifiedAt")
	if err != nil {
		return nil, err
	}
	if startedAt == "" || lastModifiedAt == "" {
		return nil, nil
	}

	rec := history.RunRecord{
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
		Skill:          "plan",
		Branch:         branch,
		Outcome:        "done",
		DurationMs:     planTimingInt64(timing, "durationMs"),
		PlanFile:       planFilePath,
		StartedAt:      startedAt,
		LastModifiedAt: lastModifiedAt,
	}

	phase := history.Phase{Name: "plan", DurationMs: rec.DurationMs}
	sid, sidErr := runStateText(st.Data, "sessionId", "sessionId") // state.Init stores an empty id as nil
	if sidErr != nil {
		warnings = append(warnings, planWaitNotSaved+sidErr.Error()+".")
	}
	if sid != "" {
		start, errS := time.Parse(time.RFC3339, startedAt)
		end, errE := time.Parse(time.RFC3339, lastModifiedAt)
		switch {
		case errS != nil:
			warnings = append(warnings, planWaitNotSaved+"planTiming.startedAt of the run state is not an RFC 3339 time (example: "+rfc3339Example+").")
		case errE != nil:
			warnings = append(warnings, planWaitNotSaved+"planTiming.lastModifiedAt of the run state is not an RFC 3339 time (example: "+rfc3339Example+").")
		default:
			ms, waitWarnings, werr := phaseWaitMs(mainRoot, []string{sid}, start, end)
			if werr != nil {
				warnings = append(warnings, planWaitNotSaved+items.MaskLine(werr.Error())+".")
				break
			}
			phase.WaitMs = &ms
			for _, w := range waitWarnings {
				warnings = append(warnings, "Plan wait time is partial: "+w+".")
			}
		}
	}
	rec.Phases = []history.Phase{phase}

	w := history.NewFileWriter(historyDir(mainRoot))
	return warnings, w.AppendRun(rec)
}

// planWaitNotSaved starts the warning of a plan phase saved without wait_ms.
const planWaitNotSaved = "Plan wait time not saved: "

// rfc3339Example is the example time of the warnings that ask for RFC 3339.
const rfc3339Example = "2026-12-20T10:00:00Z"

// runStateText returns the text value m[key] of a run state. An absent or
// null value is "". A value of another JSON type is an error that names field
// and the type found. Callers: appendPlanRunRecord and the ship history row.
func runStateText(m map[string]any, key, field string) (string, error) {
	raw := m[key]
	if raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s of the run state is not text (found %s)", field, jsonTypeName(raw))
	}
	return s, nil
}

// phaseWaitMs is a test seam for history.PhaseWaitMs, shared with the ship
// history row.
var phaseWaitMs = history.PhaseWaitMs

// PlanMarkIn is the input for the plan_mark tool.
type PlanMarkIn struct {
	Marker string         `json:"marker" jsonschema:"enum=plan-file,enum=skillInvoked,enum=guardrailsEvaluated,enum=critiqueRan,enum=done,enum=guardrailResults,enum=criticalDecisions,enum=checkpoint,enum=review-round,enum=review-outcome,enum=stopped" jsonschema_description:"Checkpoint marker: \"plan-file\", \"skillInvoked\", \"guardrailsEvaluated\", \"critiqueRan\", or the terminal \"done\" marker stamp the current timestamp into planIntegrity; \"guardrailResults\" and \"criticalDecisions\" instead append data's array payload to their own state key. \"checkpoint\" replaces the progress checkpoint (requires data). \"review-round\" records one plan review round in reviewRounds and replaces the entry with the same round (requires data {round, mergedStatus, found, fixed, lenses}; findings optional). \"review-outcome\" replaces reviewOutcome with the user's answers to the findings open at the review-loop limit (requires data {findings}); a \"stop\" choice also stamps planIntegrity.stopped in the same write (on a done run it only adds a warning). \"stopped\" stamps the time of a user stop. Refused on a done run (DomainError 'plan run <runId> is done; stopped not recorded'). A done call on a stopped run is refused (DomainError 'plan run <runId> is stopped; done not recorded'). A repeat stopped call keeps the first time."`
	Path   string         `json:"path" jsonschema_description:"Plan file path to record. Only used (and required) when marker is \"plan-file\"."`
	RunID  string         `json:"runId,omitempty" jsonschema_description:"Run ID from plan_prepare (runId). Pass it on every call: the marker goes to that run. Without it, the newest plan run of the current branch is used, which can belong to another session on the same branch. Example: plan-main-20261026T084445Z"`
	Data   map[string]any `json:"data,omitempty" jsonschema_description:"Structured payload for the \"guardrailResults\" marker ({results:[{id,status,detail}]}) or the \"criticalDecisions\" marker ({decisions:[{key,choice,rejected,reason}]}; rejected is [{option,why}], defaults to [] when omitted; the tool always sets at to the call time, overwriting any caller-supplied value). For \"checkpoint\": JSON object {step: string, one of \"0\", \"1\", \"2\", \"3\", \"4\", \"5\", \"6\", \"6.5\", \"6.6\", \"7\"; iteration: integer >= 0; expectedWriters: JSON array of writer IDs (max 32)}. Example: {\"step\":\"3\",\"iteration\":1,\"expectedWriters\":[\"lane-static-structural-r1\"]}. Replaced, not appended. For \"review-round\": JSON object, every key required except findings: {round: integer >= 1; mergedStatus: \"Approved\" or \"Issues Found\" (exact text); found: integer >= 0, blocking issues found in the round; fixed: integer >= 0, blocking issues fixed; lenses: JSON array (max 32) of {name: lens name, letters, digits, '.', '_', '-'; verdict: \"Approved\" or \"Issues Found\"}; findings (optional): JSON array (max 200) of {id: the merge_results allIssues id, \"f-\" plus 8 lower-case hex characters; fixed: boolean}}. Example: {\"round\":2,\"mergedStatus\":\"Issues Found\",\"found\":4,\"fixed\":4,\"lenses\":[{\"name\":\"architecture\",\"verdict\":\"Approved\"},{\"name\":\"risk\",\"verdict\":\"Issues Found\"}],\"findings\":[{\"id\":\"f-3a9c1e07\",\"fixed\":true}]}. Replaces the entry with the same round; max 20 rounds stored. For \"review-outcome\": JSON object {findings: JSON array, 1 to 200 entries, of {id: the merge_results allIssues id; text: string, max 200 characters; choice: \"accepted\", \"rejected\", or \"stop\"; reason: string, max 200 characters, \"\" when there is none}}, all 4 entry keys required. Pass every answered finding on every call: the call replaces the stored reviewOutcome. Example: {\"findings\":[{\"id\":\"f-9d01aa42\",\"text\":\"Missing test for the stop route\",\"choice\":\"accepted\",\"reason\":\"Covered by the flow walk task\"}]}. Ignored for every other marker."`
}

// PlanMarkOut is the output for the plan_mark tool.
type PlanMarkOut struct {
	OK     bool   `json:"ok"`
	Marker string `json:"marker"`
	Path   string `json:"path"`
	// RunID is the run that the marker went to: the runId input, or the
	// newest plan run of the branch when runId was omitted.
	RunID    string   `json:"runId"`
	Next     string   `json:"next,omitempty"`                // checkpoint, review-outcome, stopped and done only
	Warnings []string `json:"warnings,omitempty"`            // checkpoint: step time not recorded; done: history or evidence read failed; review-outcome: stopped not recorded on a done run; the marker itself was saved
	Timing   string   `json:"timing,omitempty" render:"raw"` // done only: the Step 7 timing report
	// StepTime is checkpoint only: what the call did to stepTimes.
	StepTime *PlanStepTimeResult `json:"stepTime,omitempty"`
	// Stopped is set by the stopped marker and by a review-outcome call
	// with a "stop" choice: what the call did to planIntegrity.stopped.
	Stopped *PlanStopResult `json:"stopped,omitempty"`
}

// planMark is the core logic, separated from the handler for testability.
// mainRoot anchors the .sdlc-v2/runs/ state directory (state files are
// always resolved relative to the main worktree, matching lib/state.js's
// resolveStateDir); contentRoot anchors current-branch detection (the
// branch actually being worked on, which may differ from main's branch in
// a linked worktree).
func planMark(mainRoot, contentRoot string, in PlanMarkIn) (PlanMarkOut, error) {
	payload, err := validatePlanMarkInput(in)
	if err != nil {
		return PlanMarkOut{}, err
	}

	branch, err := gitx.CurrentBranch(contentRoot)
	if err != nil || branch == "" {
		return PlanMarkOut{}, &mcpserver.InfraError{
			Msg:        "could not determine current branch",
			Suggestion: "Run plan_mark from inside a git repository or worktree (git branch --show-current must succeed there), then retry plan_mark.",
			Cause:      err,
		}
	}

	// With runId, the marker goes to that run. Without it, the lookup
	// resolves the branch's most recent plan run by filename timestamp.
	st, err := planRunForMark(mainRoot, branch, in.RunID)
	if err != nil {
		return PlanMarkOut{}, err
	}

	out := PlanMarkOut{OK: true, Marker: in.Marker, Path: st.Path, RunID: state.RunID(st)}
	if err := applyPlanMark(st, mainRoot, in, payload, &out); err != nil {
		return PlanMarkOut{}, err
	}
	// A repeat "stopped" call changed nothing: the run keeps its first stop
	// time and its state file is left as it is.
	if in.Marker == state.PlanStoppedKey && out.Stopped.Status == stopStatusKept {
		return out, nil
	}
	if err := writePlanMarkState(st, contentRoot, in.Marker); err != nil {
		return PlanMarkOut{}, err
	}

	if in.Marker == "done" {
		warns, herr := appendPlanRunRecord(mainRoot, branch, st)
		out.Warnings = append(out.Warnings, warns...)
		if herr != nil {
			out.Warnings = append(out.Warnings, "Plan timing not saved to history: "+herr.Error()+".")
		}
		attachPlanDoneTiming(&out, st)
	}
	return out, nil
}

// planMarkPayload holds the validated data of the data markers: only the
// field of in.Marker is set.
type planMarkPayload struct {
	checkpoint    PlanCheckpoint
	reviewRound   PlanReviewRound
	reviewOutcome PlanReviewOutcome
}

// validatePlanMarkInput checks the marker name, the plan-file path and the
// data of the checkpoint, review-round and review-outcome markers. It runs
// before any state lookup, so a bad input fails fast without a plan state
// file.
func validatePlanMarkInput(in PlanMarkIn) (planMarkPayload, error) {
	var p planMarkPayload
	if !validMarkers[in.Marker] {
		names := make([]string, 0, len(validMarkers))
		for k := range validMarkers {
			names = append(names, k)
		}
		sort.Strings(names)
		return p, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("unknown marker %q; must be one of: %s", in.Marker, strings.Join(names, ", ")),
			Suggestion: "Pass one of the marker names listed above exactly as spelled (case-sensitive) in the marker field, then retry plan_mark.",
		}
	}
	if in.Marker == "plan-file" && strings.TrimSpace(in.Path) == "" {
		return p, &mcpserver.DomainError{
			Msg:        `marker "plan-file" requires a non-empty path`,
			Suggestion: "Pass the plan document's file path in the path field — it is stored as planFilePath in the plan state file for later steps to read.",
		}
	}

	var err error
	switch in.Marker {
	case "checkpoint":
		p.checkpoint, err = validateCheckpointData(in.Data)
	case "review-round":
		p.reviewRound, err = validateReviewRoundData(in.Data)
	case "review-outcome":
		p.reviewOutcome, err = validateReviewOutcomeData(in.Data)
	}
	if err != nil {
		return planMarkPayload{}, err
	}
	return p, nil
}

// applyPlanMark changes st.Data for one marker and sets the marker-specific
// fields of out. It does not write st.
//
//   - checkpoint replaces its own top-level state key (no append) and adds
//     the first checkpoint of a step and iteration to stepTimes. It returns
//     a Next.
//   - review-round upserts its entry into reviewRounds by round. No Next.
//   - review-outcome replaces reviewOutcome with this call's full list. Its
//     Next is reviewOutcomeStopNext when any choice is "stop", else
//     reviewOutcomeNext (applyReviewOutcome). A "stop" choice also stamps
//     planIntegrity.stopped in the same write; on a done run it adds a
//     warning and returns reviewOutcomeStopOnDoneNext instead.
//   - stopped stamps planIntegrity.stopped once (a repeat call keeps the
//     first time) and returns stoppedNext (applyStopped). It is a
//     DomainError on a done run.
//   - done is a DomainError on a stopped run (refuseDoneOnStopped); else
//     it stamps as below.
//   - the structured-data markers (structuredDataMarkers) append to their own
//     top-level state key and never touch planIntegrity. No Next.
//   - every other marker stamps the current time into planIntegrity;
//     plan-file also records planFilePath.
func applyPlanMark(st *state.State, mainRoot string, in PlanMarkIn, p planMarkPayload, out *PlanMarkOut) error {
	switch in.Marker {
	case "checkpoint":
		cp := p.checkpoint
		cp.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		st.Data["checkpoint"] = cp
		out.StepTime, out.Warnings = recordStepTime(st, cp)
		out.Next = checkpointNext(mainRoot, cp)
		return nil
	case "review-round":
		rounds, err := upsertReviewRound(st.Data[planReviewRoundsKey], p.reviewRound)
		if err != nil {
			return err
		}
		st.Data[planReviewRoundsKey] = rounds
		return nil
	case "review-outcome":
		applyReviewOutcome(st, p.reviewOutcome, out)
		return nil
	case state.PlanStoppedKey:
		return applyStopped(st, out)
	case "done":
		if err := refuseDoneOnStopped(st, out.RunID); err != nil {
			return err
		}
	}

	if dataKey, isStructured := structuredDataMarkers[in.Marker]; isStructured {
		var newEntries []any
		if in.Data != nil {
			if arr, ok := in.Data[dataKey].([]any); ok {
				newEntries = arr
			}
		}
		if in.Marker == "criticalDecisions" {
			newEntries = normalizeCriticalDecisions(newEntries, time.Now().UTC().Format(time.RFC3339))
		}
		existing, _ := st.Data[in.Marker].([]any)
		st.Data[in.Marker] = append(existing, newEntries...)
		return nil
	}

	stampIntegrity(st, markerKey(in.Marker))
	if in.Marker == "plan-file" {
		st.Data["planFilePath"] = in.Path
	}
	return nil
}

// applyReviewOutcome stores o as reviewOutcome and sets out.Next. With a
// "stop" choice it also stamps planIntegrity.stopped (stampStopped) and
// sets out.Stopped; on a done run it stamps nothing, adds the
// stoppedOnDoneMsg warning and returns reviewOutcomeStopOnDoneNext.
func applyReviewOutcome(st *state.State, o PlanReviewOutcome, out *PlanMarkOut) {
	st.Data["reviewOutcome"] = o
	out.Next = reviewOutcomeNextFor(o)
	if !reviewOutcomeHasStop(o) {
		return
	}
	if state.IsDonePlanRun(st) {
		out.Warnings = append(out.Warnings, stoppedOnDoneMsg(out.RunID))
		out.Next = reviewOutcomeStopOnDoneNext
		out.Stopped = &PlanStopResult{Status: stopStatusNotRecorded}
		return
	}
	out.Stopped = stampStopped(st)
}

// applyStopped handles the "stopped" marker: a DomainError on a done run,
// else stampStopped, with out.Stopped and stoppedNext.
func applyStopped(st *state.State, out *PlanMarkOut) error {
	if state.IsDonePlanRun(st) {
		return &mcpserver.DomainError{
			Msg:        stoppedOnDoneMsg(out.RunID),
			Suggestion: stoppedOnDoneSuggestion,
		}
	}
	out.Stopped = stampStopped(st)
	out.Next = stoppedNext
	return nil
}

// refuseDoneOnStopped returns the DomainError for a "done" call on a
// stopped run, and nil for any other run.
func refuseDoneOnStopped(st *state.State, runID string) error {
	if !state.IsStoppedPlanRun(st) {
		return nil
	}
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("plan run %s is stopped; done not recorded", runID),
		Suggestion: doneOnStoppedSuggestion,
	}
}

// stampIntegrity sets planIntegrity[key] to the current UTC time (RFC 3339)
// and returns that time. A missing planIntegrity, or one that is not an
// object, is replaced by a new object.
func stampIntegrity(st *state.State, key string) string {
	integrity, ok := st.Data[state.PlanIntegrityKey].(map[string]any)
	if !ok {
		integrity = map[string]any{}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	integrity[key] = now
	st.Data[state.PlanIntegrityKey] = integrity
	return now
}

// stampStopped stamps planIntegrity.stopped once. It returns "stamped" with
// the new time, or "kept" with the first time when the run is already
// stopped (a stored value that is not a string gives an empty At).
func stampStopped(st *state.State) *PlanStopResult {
	if v, ok := state.PlanIntegrityValue(st, state.PlanStoppedKey); ok {
		at, _ := v.(string)
		return &PlanStopResult{At: at, Status: stopStatusKept}
	}
	return &PlanStopResult{At: stampIntegrity(st, state.PlanStoppedKey), Status: stopStatusStamped}
}

// writePlanMarkState refreshes the plan timing and writes st. A failed write
// is an InfraError whose retry hint names the input that the retry repeats,
// runId included.
func writePlanMarkState(st *state.State, contentRoot, marker string) error {
	refreshPlanTiming(st, contentRoot)
	if err := state.Write(st); err != nil {
		repeat := "the same marker, data and runId"
		if marker == "plan-file" {
			repeat = "the same marker, path and runId"
		} else if !planMarkDataMarkers[marker] {
			repeat = "the same marker and runId"
		}
		return &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write plan state file: %s", err.Error()),
			Suggestion: "Check write permission on the plan state file path above and free disk space on the project root, then retry plan_mark with " + repeat + ".",
			Cause:      err,
		}
	}
	return nil
}

// planMarkDataMarkers are the markers that take a data payload: their retry
// repeats the data.
var planMarkDataMarkers = map[string]bool{
	"checkpoint": true, "review-round": true, "review-outcome": true,
	"guardrailResults": true, "criticalDecisions": true,
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterPlanTools registers plan_prepare and plan_mark on the server.
// plan_explore_prepare is registered separately by RegisterPlanExploreTools
// in plan_explore.go. Registration only — wiring into runMCP/main.go is a
// later task.
func RegisterPlanTools(s *mcpserver.Server) {
	mcpserver.Register(s, "plan_prepare",
		"Prepare OpenSpec detection, guardrails, explore-pack discovery, and G17/lane/lens dispatch metadata for plan, plus gateChecks (the Step 3 gate checks that start no sub-agent). "+
			"Writes the plan state file and <runId>.evidence/guardrails.md and style-guide.md under gitignored .sdlc-v2/runs/. A call without resume or resolveTemplate starts a new run and deletes the older runs of the branch that are not done, not written in the last "+strconv.Itoa(int(state.PlanRunLiveWindow.Hours()))+" hours and not stamped by another session, with their evidence. Optional: resume (post-compact recovery; reuses the run, implies resolveTemplate, and fails when none exists); runId (the runId of the first call; a resume or resolveTemplate call reuses that run, not the newest run of the branch; a first call ignores it). A resume or resolveTemplate call with runId returns DomainError 'plan run <runId> not found' when the run does not exist, DomainError 'plan run <runId> is done' for a done run, DomainError 'plan run <runId> is stopped' for a stopped run, DomainError 'plan run <runId> has no skillInvoked marker' for a run that is not active, and InfraError for an unreadable state file; it never starts a new run. Returns runId, guardrailsFile, styleGuideFile and next. A failed state read, state write, guardrails write or style guide write returns an infrastructure error; the evidence cleanup is best-effort.",
		mcpserver.Annotations{
			Title:      "Prepare plan state and template",
			ReadOnly:   true,
			Idempotent: false,
			OpenWorld:  false,
		},
		func(_ mcpserver.Ctx, in PlanPrepareIn) (PlanPrepareOut, error) {
			mainRoot, err := worktree.MainRoot()
			if err != nil {
				return PlanPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve main root: %s", err.Error()),
					Suggestion: "Run plan_prepare from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			contentRoot, err := worktree.ActiveRoot()
			if err != nil {
				return PlanPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve active root: %s", err.Error()),
					Suggestion: "Run plan_prepare from inside a git working tree — the current directory is not one. Change into the repository, then retry.",
					Cause:      err,
				}
			}
			return planPrepareCore(mainRoot, contentRoot, in)
		},
	)

	mcpserver.Register(s, "plan_mark",
		"INTERNAL — called by sdlc skills only. Write a plan-integrity checkpoint marker (plan-file, skillInvoked, guardrailsEvaluated, critiqueRan, done) into the plan state file that runId names (the newest plan run of the current branch when runId is absent), record a user stop (stopped), append structured data (guardrailResults, criticalDecisions) to it, replace the progress checkpoint (checkpoint), record a review round (review-round), or store the answers to the findings open at the review-loop limit (review-outcome). "+
			"Optional on every marker: runId (the runId that plan_prepare returned; pass it so that a second plan session on the same branch does not get this write). A runId with no state file, or that is not a plan run ID, returns DomainError 'plan run <runId> not found'; an unreadable state file returns InfraError. A done run is accepted, except by the stopped marker. "+
			"checkpoint: replace the progress checkpoint. Requires data.step (one of \"0\", \"1\", \"2\", \"3\", \"4\", \"5\", \"6\", \"6.5\", \"6.6\", \"7\"). Optional: data.iteration, data.expectedWriters. Returns next: the step-continuation sentence, plus the full custom plan instructions text (from [planStyle].instructions) when any are configured, plus a last-round sentence when step is \"5\" and iteration reaches the review-loop limit (plan_prepare's reviewLoop.maxRounds). Invalid input or a limit breach returns DomainError and writes nothing; an OS read/write failure returns InfraError. "+
			"The first checkpoint of each step and iteration also adds {step, iteration, at} to the top-level stepTimes list, and the checkpoint returns stepTime {step, iteration, at, status}: status is added, kept (an earlier entry owns the time; at is its time) or not recorded. "+
			"When stepTimes already holds "+strconv.Itoa(maxStepTimesStored)+" entries, the checkpoint is still saved, no entry is added, status is not recorded and the checkpoint returns a warning. A stepTimes value that is not a list is kept, status is not recorded, and the checkpoint returns a warning. "+
			"review-round — Requires: data.round, data.mergedStatus, data.found, data.fixed, data.lenses. Optional: data.findings (max 200 {id, fixed}). Replaces the row with the same round. Returns no next. "+
			"review-outcome — Requires: data.findings (1 to 200 {id, text, choice, reason}; choice is accepted, rejected, or stop). Pass every answered finding on every call: each call replaces the stored reviewOutcome. A stop choice also stamps planIntegrity.stopped in the same write and returns stopped {at, status} (a stopped run keeps its first time: status kept; a done run gets no stamp, status not recorded, the warning 'plan run <runId> is done; stopped not recorded' and a next that says stopped is not recorded). Returns next. Invalid input returns DomainError and writes nothing. "+
			"stopped — stamps the time of a user stop into planIntegrity.stopped and returns next and stopped {at, status} (status stamped). A repeat call keeps the first time, writes nothing and returns status kept. Refused on a done run: DomainError 'plan run <runId> is done; stopped not recorded'. A done call on a stopped run is refused: DomainError 'plan run <runId> is stopped; done not recorded'. Any other marker on a stopped run is accepted. "+
			"Markers other than checkpoint, review-outcome and done return no next, except stopped, which returns next. A call with no next only records state; continue the current SKILL.md step. "+
			"The done marker also appends the plan's timing (start to last plan-file edit) to .sdlc-v2/history/runs.jsonl; a failed append returns ok with warnings set. Repeating done appends another history record. "+
			"The done marker also returns timing: the Step 7 timing report (total, the time of each step, the "+strconv.Itoa(planTimingTopAgents)+" slowest agents). It reads planIntegrity, stepTimes and the run's evidence writer files (<runId>.evidence/*.json). Absent data shows as unknown in its line. An evidence folder that cannot be listed adds the warning \"Timing: cannot read evidence: <error>\"; each skipped writer file or stepTimes entry adds one warning; done still returns ok.",
		mcpserver.Annotations{
			Title:      "Record plan progress marker",
			ReadOnly:   true,
			Idempotent: false,
			OpenWorld:  false,
		},
		func(_ mcpserver.Ctx, in PlanMarkIn) (PlanMarkOut, error) {
			mainRoot, err := worktree.MainRoot()
			if err != nil {
				return PlanMarkOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve main root: %s", err.Error()),
					Suggestion: "Run plan_mark from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			contentRoot, err := worktree.ActiveRoot()
			if err != nil {
				return PlanMarkOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve active root: %s", err.Error()),
					Suggestion: "Run plan_mark from inside a git working tree — the current directory is not one. Change into the repository, then retry.",
					Cause:      err,
				}
			}
			return planMark(mainRoot, contentRoot, in)
		},
	)
}
