// Package skillcheck cross-checks the execute skill family's markdown
// (plugins/sdlc/skills/execute/*.md) against the live execute_state action
// registry, the "## Wave loop" section's coverage of the actions that drive
// it, and the client-side stall-classification symbols (stallCause,
// nudgedAt, STALLED_AFTER_NUDGE, ClassifyStall) deleted from internal/wave
// when the server-driven wave-await poll replaced them.
//
// This file intentionally contains no production logic — every unexported
// identifier below is prefixed executeSkills, and every declared Test
// function is prefixed TestExecuteSkills, to avoid name collisions with the
// sibling skillcheck_*_test.go files in this same package.
package skillcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

// executeSkillsRepoRoot resolves plugins/sdlc from this test file's own
// path (internal/skillcheck/skillcheck_execute_test.go), independent of the
// directory `go test` happens to be invoked from.
func executeSkillsRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("executeSkillsRepoRoot: runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(file))), "plugins", "sdlc")
}

// executeSkillsFiles globs every execute skill markdown file, relative to
// the repo root, rather than hardcoding a list — a new support doc added
// under skills/execute/ is picked up automatically.
func executeSkillsFiles(t *testing.T, repoRoot string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(repoRoot, "skills", "execute", "*.md"))
	if err != nil {
		t.Fatalf("glob skills/execute/*.md: %v", err)
	}
	if len(matches) == 0 {
		t.Fatal("executeSkillsFiles: glob matched zero files")
	}
	sort.Strings(matches)
	return matches
}

// executeSkillsReadFile reads an absolute path, failing the test loudly on
// any read error.
func executeSkillsReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// executeSkillsListTools constructs a fresh mcpserver.Server, registers
// every tool family in internal/tools (every Register*Tools function, not
// just execute_state), starts an in-process MCP client against it, and
// returns the tools reported by a real ListTools() call.
func executeSkillsListTools(t *testing.T) []*mcp.Tool {
	t.Helper()

	srv := mcpserver.New("skillcheck-execute-test", "0.0.0-test")

	tools.RegisterCommitTools(srv)
	tools.RegisterDashboardTools(srv)     // the execute skill calls dashboard
	tools.RegisterDashboardCardTools(srv) // the execute skill calls dashboard_card
	tools.RegisterDimensionsRenderTools(srv)
	tools.RegisterExecuteStateTools(srv)
	tools.RegisterJiraTools(srv)
	tools.RegisterLearningsTools(srv)
	tools.RegisterInstructionsTools(srv)
	tools.RegisterLinksTools(srv)
	tools.RegisterMCPFailureTools(srv)
	tools.RegisterMigrateTools(srv)
	tools.RegisterOpenspecTools(srv)
	tools.RegisterPRTools(srv)
	tools.RegisterPlanExploreTools(srv)
	tools.RegisterPlanSupportTools(srv)
	tools.RegisterPlanTools(srv)
	tools.RegisterPollingTools(srv)
	tools.RegisterPrepareOrchestratorTools(srv)
	tools.RegisterReceivedReviewTools(srv)
	tools.RegisterReviewTools(srv)
	tools.RegisterScaffoldTools(srv)
	tools.RegisterSetupTools(srv)
	tools.RegisterSetupWriteTools(srv)
	tools.RegisterShipStateTools(srv)
	tools.RegisterShipTools(srv)
	tools.RegisterValidateTools(srv)

	mcpSrv := srv.MCPServer()

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := mcpSrv.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "skillcheck-execute-test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if resp == nil || len(resp.Tools) == 0 {
		t.Fatal("registry is empty — Register*Tools calls above registered nothing")
	}
	return resp.Tools
}

// executeSkillsActionEnum returns the live "action" enum values registered
// on the execute_state tool's own input schema — the same
// jsonschema:"enum=..." tag on ExecuteStateIn.Action in
// internal/tools/execute_state.go that the switch statement's case labels
// are written against (both lists were confirmed identical, 29 entries, by
// direct inspection while writing this test). Using the live schema
// (rather than regexing the Go source directly) matches this package's
// established convention (skillcheck_plan_test.go's planSkillsBuildSchemas)
// and is robust against unrelated case-label-shaped strings elsewhere in
// that 5000+ line file (e.g. inner switches on complexity/status/severity).
func executeSkillsActionEnum(t *testing.T) map[string]bool {
	t.Helper()

	for _, tl := range executeSkillsListTools(t) {
		if tl.Name != "execute_state" {
			continue
		}
		raw, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatalf("execute_state: marshal input schema: %v", err)
		}
		var schema struct {
			Properties struct {
				Action struct {
					Enum []string `json:"enum"`
				} `json:"action"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("execute_state: unmarshal input schema: %v", err)
		}
		if len(schema.Properties.Action.Enum) == 0 {
			t.Fatal("execute_state: action property has an empty enum — schema shape changed, update this test's extraction")
		}
		set := make(map[string]bool, len(schema.Properties.Action.Enum))
		for _, v := range schema.Properties.Action.Enum {
			set[v] = true
		}
		return set
	}
	t.Fatal("execute_state tool not found in registry")
	return nil
}

// executeSkillsActionCallRe matches an execute_state call's action value.
// Every execute_state({...}) call site under plugins/sdlc/skills/execute/
// lists "action" as its very first key (confirmed by inspection of every
// call site in this skill family), so anchoring directly on
// `execute_state({ action: "..."` scopes the match to execute_state calls
// only — unlike a bare `action:\s*"..."` scan, which would also catch other
// tools that happen to take an "action" field, e.g.
// learnings_log({action:"append", ...}) in SKILL.md's Learning Capture step.
var executeSkillsActionCallRe = regexp.MustCompile(`execute_state\(\{\s*action:\s*"([a-z0-9_-]+)"`)

// TestExecuteSkillsActionsAreRegistered is Acceptance Criterion (a): every
// execute_state action named in the execute skill markdown must exist in
// the live execute_state action enum (schema-code-sync-required with the
// execute_state.go switch's case labels).
func TestExecuteSkillsActionsAreRegistered(t *testing.T) {
	repoRoot := executeSkillsRepoRoot(t)
	files := executeSkillsFiles(t, repoRoot)
	enum := executeSkillsActionEnum(t)

	totalRefs := 0
	for _, path := range files {
		content := executeSkillsReadFile(t, path)
		matches := executeSkillsActionCallRe.FindAllStringSubmatch(content, -1)
		for _, m := range matches {
			totalRefs++
			action := m[1]
			if !enum[action] {
				t.Errorf("%s: execute_state call references action %q, which is not in the registered execute_state action enum", path, action)
			}
		}
	}
	if totalRefs == 0 {
		t.Fatal("found zero execute_state action references across execute skill files — the call-detection regex likely no longer matches this file's call style")
	}
}

// executeSkillsHeadingRe matches any Markdown ATX heading line ("## ..." or
// deeper), used to find the end boundary of the Wave loop section.
var executeSkillsHeadingRe = regexp.MustCompile(`(?m)^#{2,6} .+$`)

// executeSkillsSection extracts the block of content starting immediately
// after the line exactly equal to heading and ending at the next Markdown
// heading line, or end of file. Returns "" and false if heading does not
// appear as an exact line in content.
func executeSkillsSection(content, heading string) (string, bool) {
	lines := strings.Split(content, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimRight(line, " \t") == heading {
			start = i + 1
			break
		}
	}
	if start == -1 {
		return "", false
	}
	rest := strings.Join(lines[start:], "\n")
	loc := executeSkillsHeadingRe.FindStringIndex(rest)
	if loc == nil {
		return rest, true
	}
	return rest[:loc[0]], true
}

// TestExecuteSkillsWaveLoopNamesCoreActions is Acceptance Criterion (b):
// SKILL.md's "## Wave loop" section — the stage-by-stage
// WAVE-START/RECORD-ON-RETURN/AWAIT/ACT-ON-next/GATES loop that replaced
// the old client-side stall classification — must name all four of the
// actions that drive its stall/failure/retry path: wave-await (the bounded
// server-driven probe), task-done and task-fail (the only completion
// signals the server has), and task-redispatch (reopening a failed task
// for another attempt).
func TestExecuteSkillsWaveLoopNamesCoreActions(t *testing.T) {
	repoRoot := executeSkillsRepoRoot(t)
	content := executeSkillsReadFile(t, filepath.Join(repoRoot, "skills", "execute", "SKILL.md"))

	section, ok := executeSkillsSection(content, "## Wave loop")
	if !ok {
		t.Fatal(`skills/execute/SKILL.md: expected heading "## Wave loop" not found`)
	}

	for _, action := range []string{"wave-await", "task-done", "task-fail", "task-redispatch"} {
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(action) + `\b`)
		if !re.MatchString(section) {
			t.Errorf(`skills/execute/SKILL.md: "## Wave loop" section does not name action %q`, action)
		}
	}
}

// executeSkillsRemovedSymbols are client-side stall-classification symbols
// deleted from internal/wave (commit cabe189, "refactor(wave): delete
// ClassifyStall/StallCause/NudgedAt from internal/wave") when wave-await's
// server-driven poll replaced them. No execute skill file may reference
// them by name — a lingering reference would mean the docs still describe a
// mechanism that no longer exists in the code.
var executeSkillsRemovedSymbols = []string{"stallCause", "nudgedAt", "STALLED_AFTER_NUDGE", "ClassifyStall", "STALLED_RECLAIMED"}

// TestExecuteSkillsNoRemovedSymbols is Acceptance Criterion (c).
func TestExecuteSkillsNoRemovedSymbols(t *testing.T) {
	repoRoot := executeSkillsRepoRoot(t)
	files := executeSkillsFiles(t, repoRoot)

	for _, path := range files {
		content := executeSkillsReadFile(t, path)
		for _, sym := range executeSkillsRemovedSymbols {
			if strings.Contains(content, sym) {
				t.Errorf("%s: references removed symbol %q, deleted from internal/wave when wave-await replaced client-side stall classification", path, sym)
			}
		}
	}
}

// executeSkillsOldItemStoreRe matches the old item stores and the blanket stage
// that the item files replaced.
var executeSkillsOldItemStoreRe = regexp.MustCompile(`deferred\.json|learnings/log|git add -A`)

// TestExecuteAndDashboardSkillsNameItemFiles pins the item-file texts: execute
// names .sdlc-v2/items/ for drafts and log entries and says a wave commit skips
// them, the dashboard table lists edit, delete of one and delete of many with
// "The page makes no commit.", and neither skill names an old store.
func TestExecuteAndDashboardSkillsNameItemFiles(t *testing.T) {
	repoRoot := executeSkillsRepoRoot(t)
	for _, path := range executeSkillsFiles(t, repoRoot) {
		if loc := executeSkillsOldItemStoreRe.FindString(executeSkillsReadFile(t, path)); loc != "" {
			t.Errorf("%s: names the old store or stage %q", path, loc)
		}
	}
	execText := executeSkillsReadFile(t, filepath.Join(repoRoot, "skills", "execute", "SKILL.md"))
	for _, want := range []string{
		"never append to a file in `.sdlc-v2/items/` of the active worktree directly",
		"`<ACTIVE_ROOT>/.sdlc-v2/items/`",
		"A wave commit skips it",
		"item files in `.sdlc-v2/items/` left out",
	} {
		if !strings.Contains(execText, want) {
			t.Errorf("skills/execute/SKILL.md: missing %q", want)
		}
	}
	dashText := dashboardSkillsText(t)
	if loc := executeSkillsOldItemStoreRe.FindString(dashText); loc != "" {
		t.Errorf("skills/dashboard/SKILL.md: names the old store %q", loc)
	}
	for _, want := range []string{
		"| Edit the text or priority of an item |",
		"| Delete one item ",
		"| Delete many items |",
		"The page makes no commit.",
	} {
		if !strings.Contains(dashText, want) {
			t.Errorf("skills/dashboard/SKILL.md: missing %q", want)
		}
	}
}

// executeSkillsSkillCallRe matches a Skill-tool call written as
// Skill("<name>", ...) and captures the skill name.
var executeSkillsSkillCallRe = regexp.MustCompile(`Skill\("([^"]+)"`)

// executeSkillsAllowedSkillCalls is the set of skills the execute family may
// call as Skill("<name>", ...), per its DO NOT rule and the skill-execute spec
// "Self-contained execution". error-report is also allowed, but the markdown
// describes that call in prose, not in this form.
var executeSkillsAllowedSkillCalls = map[string]bool{"harden": true}

// TestExecuteSkillsSkillCallsAreAllowlisted pins the self-contained rule: every
// Skill("<name>", ...) call in the execute markdown names an allowed skill.
func TestExecuteSkillsSkillCallsAreAllowlisted(t *testing.T) {
	repoRoot := executeSkillsRepoRoot(t)
	files := executeSkillsFiles(t, repoRoot)

	calls := 0
	for _, path := range files {
		content := executeSkillsReadFile(t, path)
		for _, m := range executeSkillsSkillCallRe.FindAllStringSubmatch(content, -1) {
			calls++
			if !executeSkillsAllowedSkillCalls[m[1]] {
				t.Errorf("%s: calls Skill(%q), which the self-contained rule does not allow", path, m[1])
			}
		}
	}
	if calls == 0 {
		t.Error(`found no Skill("...") call; the guardrail harden call is expected, so the regexp or the file list is wrong`)
	}
}

// executeSkillsHighRiskGateMarker is the phrase that identifies the high-risk
// warning rule line in skills/execute/SKILL.md. The test keys on it, not on
// sources.highRiskAutoApprove, because another line also holds that name.
const executeSkillsHighRiskGateMarker = "rather than a per-run signal"

// executeSkillsHighRiskGateProblem returns "" when content holds exactly one
// warning-rule line that accepts "local" and does not accept "config", else
// the failure text. execute_state resolve-config labels a saved auto or
// highRiskAutoApprove value "local" and never "config" ("config" is only for
// commitWaves), so a "config" branch in the rule is dead text.
func executeSkillsHighRiskGateProblem(content string) string {
	var rules []string
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(line, executeSkillsHighRiskGateMarker) {
			rules = append(rules, line)
		}
	}
	switch len(rules) {
	case 0:
		return "high-risk warning rule not found"
	case 1:
		if !strings.Contains(rules[0], `"local"`) {
			return `high-risk warning rule must accept "local"`
		}
		if strings.Contains(rules[0], `"config"`) {
			return `high-risk warning rule must not accept "config": the tool never emits it for auto or highRiskAutoApprove`
		}
		return ""
	default:
		return fmt.Sprintf("high-risk warning rule found %d times, want 1", len(rules))
	}
}

// TestExecuteSkillsHighRiskGateLabels checks that the high-risk warning rule
// accepts the saved-setting label the tool emits. Issue #78: a rule that names
// only "config" stops the warning with no error once the tool reports "local".
func TestExecuteSkillsHighRiskGateLabels(t *testing.T) {
	rule := "When a high-risk wave proceeds without a prompt and the value came from a saved file " +
		executeSkillsHighRiskGateMarker + " - Step 0 reported"
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"local only", rule + ` "local"` + "\n", ""},
		{"config only", rule + ` "config"` + "\n", `high-risk warning rule must accept "local"`},
		{"both labels", rule + ` "local" or "config"` + "\n", `high-risk warning rule must not accept "config": the tool never emits it for auto or highRiskAutoApprove`},
		{"rule missing", "no matching line\n", "high-risk warning rule not found"},
		{"rule twice", rule + ` "local"` + "\n" + rule + ` "local"` + "\n", "high-risk warning rule found 2 times, want 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := executeSkillsHighRiskGateProblem(tc.content); got != tc.want {
				t.Errorf("problem = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("real file", func(t *testing.T) {
		path := filepath.Join(executeSkillsRepoRoot(t), "skills", "execute", "SKILL.md")
		if got := executeSkillsHighRiskGateProblem(executeSkillsReadFile(t, path)); got != "" {
			t.Errorf("%s: %s", path, got)
		}
	})
}

// executeSkillsHeadingOrder fails the test when a heading in order is missing
// from content or comes before the heading listed above it.
func executeSkillsHeadingOrder(t *testing.T, label, content string, order []string) {
	t.Helper()
	last := -1
	for _, h := range order {
		i := strings.Index(content, h)
		if i < 0 {
			t.Errorf("%s: missing heading %q", label, h)
			continue
		}
		if i < last {
			t.Errorf("%s: heading %q is out of order", label, h)
		}
		last = i
	}
}

// TestExecuteSkillsInstructionsText pins the standalone instructions steps of
// the execute skill: the flag, the resolve call in Step 0 after
// resolve-config, the Step 9a list before the cleanup call, the resume rule
// for an interrupted list and the exit routes.
func TestExecuteSkillsInstructionsText(t *testing.T) {
	const label = "skills/execute/SKILL.md"
	skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "execute", "SKILL.md"))

	if !flagParityHintFlags(skill)["--no-instructions"] {
		t.Errorf("%s: argument-hint does not list --no-instructions", label)
	}
	if !flagParityFlagSet(flagParityFrontmatterField(skill, "description"))["--no-instructions"] {
		t.Errorf("%s: description does not name --no-instructions", label)
	}

	for _, want := range []string{
		`instructions_resolve({ key: "execute" })`,
		"stop before Step 1. No wave ran and no state was written.",
		"### Step 9a: Run instructions",
		`execute_state({ action: "instructions-next" })`,
		`execute_state({ action: "instruction-record", instructionNumber: rec.number, instructionStatus:`,
		"The run mode is EXECUTE_AUTO, the auto value of `resolve-config` (Step 0).",
		"Instructions (execute): N total, X done, Y failed, Z not run.",
		"If the list stops before its end (an interrupt), do not call `cleanup`.",
		"**All tasks done, open instruction records.**",
		"an `instructions` record has status `pending` or `running`",
		"Then run the Completion call (`cleanup`) of Step 9",
		"| resolve error (Step 0) | no |",
		"| wave `cancel` (`## Wave loop` stage 1: the high-risk gate or the pre-wave guardrail; stage 6: the post-wave guardrail) | no |",
		"| failed or partial run (Step 6) | no | existing. Records stay pending. |",
		"| all tasks completed (Step 9) | yes, before `cleanup` |",
		"| Step 9a interrupted | partial |",
		"The `Instructions (execute): …` line names each failed or skipped instruction. `--resume` runs the open ones.",
		"except an instruction from config in Step 9a",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("%s: missing %q", label, want)
		}
	}

	// Step 0: resolve-config first, then the instructions resolve call.
	resolveConfig := strings.Index(skill, `execute_state({ action: "resolve-config"`)
	resolveInstr := strings.Index(skill, `instructions_resolve({ key: "execute" })`)
	if resolveConfig < 0 || resolveInstr < 0 || resolveInstr < resolveConfig {
		t.Errorf("%s: the instructions_resolve call must follow the resolve-config call in Step 0", label)
	}

	executeSkillsHeadingOrder(t, label, skill, []string{
		"## Step 0: Prerequisites",
		"## Step 1 (LOAD)",
		"\n## Resume\n",
		"## Step 9 (REPORT): Summary",
		"### Step 9a: Run instructions",
		"## Quality Gates",
	})

	// The list runs before cleanup: the Completion paragraph follows Step 9a.
	step9a := strings.Index(skill, "### Step 9a: Run instructions")
	completion := strings.Index(skill, "**Completion:** `execute_state({ action: \"cleanup\" })`")
	if step9a < 0 || completion < 0 || completion < step9a {
		t.Errorf("%s: the Completion call (cleanup) must come after Step 9a", label)
	}
}

// TestExecuteSkillRunCardRule pins the run card rule of the execute skill: the
// wave card call, the text fallback, the skip lines of the direct route and of
// a resumed run (each at its own trigger point), and the end card at each hard
// stop after the start card.
func TestExecuteSkillRunCardRule(t *testing.T) {
	const label = "skills/execute/SKILL.md"
	skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "execute", "SKILL.md"))

	for _, want := range []string{
		`Wave card: in stage 6, after the progress report, only when another wave follows, call dashboard_card({ runId: "<same>", snapshot: true }).`,
		"Then print the text field unchanged in a code block. The communication style does not apply to it.",
		"Make the code fence longer than the longest run of backticks in the text",
		"If the result has dashboardUrl, the text already ends with the link: make no ensure call",
		`If next orders a dashboard ensure call, make it at most once in this run: dashboard({ action: "ensure", runId: "<runId>" }).`,
		"with a token, key or password in it replaced by ***.\nPrint <error text> in a code span",
		"When EXECUTE_SHIP_DISPATCHED is false, also print once: `Run card: not shown on the direct route.`",
		"When EXECUTE_SHIP_DISPATCHED is false, print once at the start of the resume: `Run card: not shown on a resumed run.`",
		"stop and dispatch nothing: apply the run card rule (end card), then render `reason`/`next`.",
		"Apply the run card rule (end card), then print the \"Execution state preserved at ...\" line from Step 9. `## Resume` retries the abort.",
		"Before the escalation, apply the run card rule (end card)",
		"Apply the run card rule (end card), then halt with these lines:",
		"| verify-completeness halt, `missingIds` (`## Wave loop`, after the final wave) | no |",
		"| plan hash mismatch (`## Wave loop` stage 1) | no |",
		"| base-sync abort fails (`## Wave loop` stage 7) | no |",
		"| drift-log halt (Step 8) | no |",
	} {
		hardenSkillsAssertOnce(t, label, skill, want)
	}
	for _, gone := range []string{"no more card calls", "Ensure on a running server returns its link and starts nothing"} {
		if strings.Contains(skill, gone) {
			t.Errorf("%s: the old rule %q must be gone", label, gone)
		}
	}
}

// TestExecuteSkillPlanSourceCheck pins the plan-source check of the execute
// skill. The skill must call validate with the plan_source action, and the
// call must come after the --plan parse line and before the Workspace step.
// The exit table holds the two new rows, and the pre-existing "resolve error
// (Step 0)" row stays once.
func TestExecuteSkillPlanSourceCheck(t *testing.T) {
	const label = "skills/execute/SKILL.md"
	flagParityAssertToolsResolve(t, "execute", "validate:plan_source")

	skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "execute", "SKILL.md"))

	executeSkillsHeadingOrder(t, label, skill, []string{
		"**Parse `--plan <path>` / positional argument:**",
		"**Plan-source check (layer 1):**",
		"**Workspace auto-detection (no flag):**",
	})

	for _, want := range []string{
		`validate({ action: "plan_source", file: "<EXPLICIT_PLAN_FILE>" })`,
		"When `EXPLICIT_PLAN_FILE` is set, with or without `--resume`.",
		"Print the texts of the tool in one fenced `text` block with the label `validate plan_source:`.",
		"EXECUTE_AUTO does not skip it. A path from the saved state gets no check here.",
		"| finding `PS1` or `PS3` | print its `message` and its `fix`, then stop. Ask no question. No flag continues with this file |",
		"| finding `PS2` | print its `message`, then continue |",
		"| no finding | print nothing, then continue |",
		"| tool error | print the error and its suggestion, then stop |",
		"On a stop, when EXECUTE_SHIP_DISPATCHED is false, also print once: `Run card: not shown, the run did not start.` A stop with `--resume` prints the same line, and not the line of `## Resume`: the resume did not start.",
		"On `PS2` with EXECUTE_SHIP_DISPATCHED true, the print stays in the output of this run: item 1a of ship already showed the warning to the user.",
		"| plan-source stop (Step 0): `PS1`, `PS3` or a tool error of `validate` | no | none. No branch and no rebase.",
		"| plan refused by `wave-compute` (Step 2) or `init` (`## Wave loop`) | no | none on a new run.",
		"| resolve error (Step 0) | no |",
	} {
		hardenSkillsAssertOnce(t, label, skill, want)
	}
}
