package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pelletier/go-toml/v2"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
)

// ---------------------------------------------------------------------------
// plan_prepare tests
// ---------------------------------------------------------------------------

// runPlanPrepare calls planPrepareCore with the fsseam's mkdirTempFunc
// redirected into a t.TempDir() (redirectTempManifests). A non-resume call
// builds an explore pack in a fresh sdlc-explore-* dir; without the redirect
// every test run leaves one such dir per call in the OS temp dir. Several
// calls in one test each get their own redirect; the cleanups restore the
// seam in reverse order.
func runPlanPrepare(t *testing.T, mainRoot, contentRoot string, in PlanPrepareIn) (PlanPrepareOut, error) {
	t.Helper()
	redirectTempManifests(t)
	return planPrepareCore(mainRoot, contentRoot, in)
}

// TestPlanPrepare_KeySetAndDefaults verifies the top-level PlanPrepareOut
// shape (fixture parity with plan.js's main() output object) on a repo with
// no OpenSpec, no guardrail config, and no plan template.
func TestPlanPrepare_KeySetAndDefaults(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}

	data, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	expectedTopKeys := []string{
		"openspec", "fromOpenspec", "openspecContext", "guardrails",
		"style", "tasks", "styleGuideFile",
		"explorePack", "planTemplate", "githubHosting", "g17Dispatch",
		"intakeAuditDispatch", "lanes", "lensReviewers", "gateChecks", "reviewLoop", "errors",
	}
	for _, k := range expectedTopKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("missing top-level key: %s", k)
		}
	}
	if _, ok := m["warnings"]; ok {
		t.Error("unexpected top-level key: warnings (plan.js has no warnings field)")
	}

	if out.FromOpenspec != nil {
		t.Errorf("FromOpenspec = %+v, want nil (no --from-openspec given)", out.FromOpenspec)
	}
	if out.OpenspecContext.Tasks != nil {
		t.Errorf("OpenspecContext.Tasks = %v, want nil", out.OpenspecContext.Tasks)
	}
	if out.OpenspecContext.TasksUpdated != 0 {
		t.Errorf("OpenspecContext.TasksUpdated = %d, want 0", out.OpenspecContext.TasksUpdated)
	}
	if len(out.Guardrails) != 0 {
		t.Errorf("Guardrails = %v, want empty", out.Guardrails)
	}
	if out.PlanTemplate.Path != nil {
		t.Errorf("PlanTemplate.Path = %v, want nil", out.PlanTemplate.Path)
	}
	if out.Openspec.Present {
		t.Error("Openspec.Present = true, want false (no openspec/config.yaml)")
	}
	if len(out.Errors) != 0 {
		t.Errorf("Errors = %v, want empty", out.Errors)
	}

	// Lane fan-out: 3 static lanes + 1 mirrored G17 (dimension-coverage) lane + 1 style lane.
	if len(out.Lanes) != 5 {
		t.Fatalf("len(Lanes) = %d, want 5", len(out.Lanes))
	}
	wantLaneNames := []string{"static-structural", "content-coverage", "guardrail-compliance", "dimension-coverage", "style-compliance"}
	for i, name := range wantLaneNames {
		if out.Lanes[i].Name != name {
			t.Errorf("Lanes[%d].Name = %q, want %q", i, out.Lanes[i].Name, name)
		}
	}
	wantGuardrailGates := []string{"G14"}
	if !reflect.DeepEqual(out.Lanes[2].GateIDs, wantGuardrailGates) {
		t.Errorf("Lanes[2] (guardrail-compliance) GateIDs = %v, want %v", out.Lanes[2].GateIDs, wantGuardrailGates)
	}
	last := out.Lanes[3]
	if last.SubagentType != out.G17Dispatch.SubagentType || last.Model != out.G17Dispatch.Model {
		t.Errorf("dimension-coverage lane %+v does not mirror g17Dispatch %+v", last, out.G17Dispatch)
	}
	if len(last.GateIDs) != 1 || last.GateIDs[0] != "G17" {
		t.Errorf("dimension-coverage lane GateIDs = %v, want [G17]", last.GateIDs)
	}
	if !reflect.DeepEqual(out.Lanes[4].GateIDs, []string{"G22"}) {
		t.Errorf("Lanes[4] (style-compliance) GateIDs = %v, want [G22]", out.Lanes[4].GateIDs)
	}
	if out.Lanes[4].SubagentType != "general-purpose" || out.Lanes[4].Model != "sonnet" {
		t.Errorf("Lanes[4] (style-compliance) = %+v, want subagentType=general-purpose model=sonnet", out.Lanes[4])
	}

	// Lens reviewers: 3 static lenses.
	if len(out.LensReviewers) != 3 {
		t.Fatalf("len(LensReviewers) = %d, want 3", len(out.LensReviewers))
	}
	wantLensNames := []string{"architecture", "requirements", "risk"}
	for i, name := range wantLensNames {
		if out.LensReviewers[i].Lens != name {
			t.Errorf("LensReviewers[%d].Lens = %q, want %q", i, out.LensReviewers[i].Lens, name)
		}
	}

	if out.G17Dispatch.SubagentType != "general-purpose" || out.G17Dispatch.Model != "sonnet" {
		t.Errorf("G17Dispatch = %+v, want subagentType=general-purpose model=sonnet", out.G17Dispatch)
	}
	if out.IntakeAuditDispatch.SubagentType != "general-purpose" || out.IntakeAuditDispatch.Model != "sonnet" {
		t.Errorf("IntakeAuditDispatch = %+v, want subagentType=general-purpose model=sonnet", out.IntakeAuditDispatch)
	}

	if out.ReviewLoop.MaxRounds != 5 {
		t.Errorf("ReviewLoop.MaxRounds = %d, want 5", out.ReviewLoop.MaxRounds)
	}
}

// TestPlanPrepare_LanesCoverAllGates verifies the five plan_prepare lanes and
// the gateChecks entries together cover G1..G22 exactly once each: feeding
// every lane and gate check to merge_results as a passing result reports no
// coverage gap, and no gate id appears in two entries. G22 lives in its own
// style-compliance lane, so an entry that drops or repeats a gate shows up here.
func TestPlanPrepare_LanesCoverAllGates(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if len(out.Lanes) != 5 {
		t.Fatalf("len(Lanes) = %d, want 5", len(out.Lanes))
	}
	if len(out.GateChecks) != 2 {
		t.Fatalf("len(GateChecks) = %d, want 2", len(out.GateChecks))
	}

	results := make([]LaneResult, 0, len(out.Lanes)+len(out.GateChecks))
	seen := map[string]string{}
	record := func(owner string, gateIDs []string) {
		for _, id := range gateIDs {
			if prev, dup := seen[id]; dup {
				t.Errorf("gate %s is in both %q and %q, want one owner", id, prev, owner)
			}
			seen[id] = owner
		}
		results = append(results, LaneResult{Name: owner, Status: "pass", GateIDs: gateIDs})
	}
	for _, lane := range out.Lanes {
		record(lane.Name, lane.GateIDs)
	}
	for _, check := range out.GateChecks {
		record(check.Name, check.GateIDs)
	}

	merged, err := mergeResults(PlanSupportIn{LaneResults: results, ExpectedGates: allGates()})
	if err != nil {
		t.Fatalf("mergeResults: %v", err)
	}
	if len(merged.CoverageGaps) != 0 {
		t.Errorf("CoverageGaps = %v, want empty (lanes and gateChecks must cover G1..G22)", merged.CoverageGaps)
	}
	if len(seen) != len(allGates()) {
		t.Errorf("distinct gates = %d, want %d", len(seen), len(allGates()))
	}
}

// TestPlanPrepare_GateChecks verifies the gateChecks entries: names, kinds,
// and gate lists. go-gates must reuse planGatesGateIDs (plan_gates.go) so the
// plan_gates validator and plan_prepare cannot drift apart.
func TestPlanPrepare_GateChecks(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}

	want := []GateCheck{
		{Name: "go-gates", Kind: "validate", GateIDs: planGatesGateIDs},
		{Name: "inline-checks", Kind: "inline", GateIDs: []string{"G5", "G6", "G13", "G15"}},
	}
	if !reflect.DeepEqual(out.GateChecks, want) {
		t.Errorf("GateChecks = %+v, want %+v", out.GateChecks, want)
	}
	for _, check := range out.GateChecks {
		if len(check.GateIDs) == 0 {
			t.Errorf("GateChecks[%q].GateIDs is empty, want at least one gate", check.Name)
		}
	}

	data, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	checks, ok := m["gateChecks"].([]any)
	if !ok || len(checks) != 2 {
		t.Fatalf(`JSON "gateChecks" = %v, want 2 entries`, m["gateChecks"])
	}
	first, _ := checks[0].(map[string]any)
	for _, k := range []string{"name", "kind", "gateIds"} {
		if _, ok := first[k]; !ok {
			t.Errorf(`gateChecks[0] missing JSON key %q`, k)
		}
	}
}

// TestPlanPrepare_UserPromptForwarded verifies UserPrompt flows through to
// buildExplorePack (surfaced in the written manifest's userPromptLength)
// instead of the previously hardcoded empty string.
func TestPlanPrepare_UserPromptForwarded(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	const prompt = "fix the login bug"
	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, UserPrompt: prompt})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.ExplorePack.ManifestPath == nil {
		t.Fatalf("ExplorePack.ManifestPath is nil: %+v", out.ExplorePack)
	}
	data, err := os.ReadFile(*out.ExplorePack.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if got, want := manifest["userPromptLength"], float64(len(prompt)); got != want {
		t.Errorf("manifest.userPromptLength = %v, want %v", got, want)
	}
}

// TestPlanPrepare_EmptyUserPromptBackwardCompatible verifies that omitting
// UserPrompt behaves identically to the prior hardcoded-empty-string
// behavior (manifest userPromptLength stays 0).
func TestPlanPrepare_EmptyUserPromptBackwardCompatible(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.ExplorePack.ManifestPath == nil {
		t.Fatalf("ExplorePack.ManifestPath is nil: %+v", out.ExplorePack)
	}
	data, err := os.ReadFile(*out.ExplorePack.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if got := manifest["userPromptLength"]; got != float64(0) {
		t.Errorf("manifest.userPromptLength = %v, want 0 for empty UserPrompt", got)
	}
}

// TestPlanPrepare_PlanTemplate verifies planTemplate.path is populated when
// .sdlc/plan-template.md exists under mainRoot.
func TestPlanPrepare_PlanTemplate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	sdlcDir := filepath.Join(dir, paths.DataDir)
	if err := os.MkdirAll(sdlcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	templatePath := filepath.Join(sdlcDir, "plan-template.md")
	if err := os.WriteFile(templatePath, []byte("# Plan Template\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.PlanTemplate.Path == nil {
		t.Fatal("PlanTemplate.Path = nil, want templatePath")
	}
	if *out.PlanTemplate.Path != templatePath {
		t.Errorf("PlanTemplate.Path = %q, want %q", *out.PlanTemplate.Path, templatePath)
	}
}

// TestPlanPrepare_Guardrails verifies guardrails are read from the "plan"
// config section as a raw passthrough array, and that an absent config
// section degrades to an empty slice without an error.
func TestPlanPrepare_Guardrails(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
		"[plan.guardrails.no-secrets]\n"+
		"description = \"Never commit secrets\"\n"+
		"\n"+
		"[plan.guardrails.test-coverage]\n"+
		"description = \"Cover new branches\"\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if len(out.Guardrails) != 2 {
		t.Fatalf("len(Guardrails) = %d, want 2: %+v", len(out.Guardrails), out.Guardrails)
	}
	if out.Guardrails[0]["id"] != "no-secrets" {
		t.Errorf("Guardrails[0][id] = %v, want no-secrets", out.Guardrails[0]["id"])
	}
	if out.Guardrails[1]["description"] != "Cover new branches" {
		t.Errorf("Guardrails[1][description] = %v, want %q", out.Guardrails[1]["description"], "Cover new branches")
	}
}

// TestPlanPrepare_StyleAndTasksDefaults verifies loadPlanStyle and
// loadPlanTasks's zero-config defaults surface through PlanPrepareOut: the
// commstyle defaults (functional audience, plain-language writing standard,
// direct tone, balanced visual density, English, no technical terms), no
// narrative rules, no required fields, and the "full" contract shape.
func TestPlanPrepare_StyleAndTasksDefaults(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.Style.Audience != "functional" {
		t.Errorf("Style.Audience = %q, want functional", out.Style.Audience)
	}
	if out.Style.WritingStandard != "plain-language" {
		t.Errorf("Style.WritingStandard = %q, want plain-language", out.Style.WritingStandard)
	}
	if out.Style.Tone != "direct" {
		t.Errorf("Style.Tone = %q, want direct", out.Style.Tone)
	}
	if out.Style.VisualDensity != "balanced" {
		t.Errorf("Style.VisualDensity = %q, want balanced", out.Style.VisualDensity)
	}
	if out.Style.Language != "English" {
		t.Errorf("Style.Language = %q, want English", out.Style.Language)
	}
	if len(out.Style.TechnicalTerms) != 0 {
		t.Errorf("Style.TechnicalTerms = %v, want empty", out.Style.TechnicalTerms)
	}
	if len(out.Style.NarrativeRules) != 0 {
		t.Errorf("Style.NarrativeRules = %v, want empty", out.Style.NarrativeRules)
	}
	if len(out.Style.Instructions) != 0 {
		t.Errorf("Style.Instructions = %v, want empty", out.Style.Instructions)
	}
	if len(out.Tasks.RequiredFields) != 0 {
		t.Errorf("Tasks.RequiredFields = %v, want empty", out.Tasks.RequiredFields)
	}
	if out.Tasks.ContractShape != "full" {
		t.Errorf("Tasks.ContractShape = %q, want full", out.Tasks.ContractShape)
	}

	data, err := json.Marshal(out.Style)
	if err != nil {
		t.Fatalf("marshal Style: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal Style: %v", err)
	}
	if _, ok := m["verbosity"]; ok {
		t.Error(`Style has a "verbosity" key, want it gone`)
	}
}

// TestPlanPrepare_StyleAndTasksPopulated verifies planStyle (from
// .sdlc-v2/local.toml) and plan.tasks (from .sdlc-v2/config.toml) values
// round-trip into PlanPrepareOut.Style and PlanPrepareOut.Tasks, and that an
// invalid enum value (audience "business") falls back to its commstyle
// default with one warning instead of round-tripping verbatim.
func TestPlanPrepare_StyleAndTasksPopulated(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), ""+
		"[planStyle]\n"+
		"verbosity = \"detailed\"\n"+
		"audience = \"business\"\n"+
		"narrativeRules = [\"Lead with impact\", \"Avoid jargon\"]\n"+
		"instructions = [\"Cite file:line for every claim about existing code.\"]\n")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
		"[plan.tasks]\n"+
		"requiredFields = [\"Owner\", \"Rollback\"]\n"+
		"contractShape = \"minimal\"\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	// "business" is not a valid commstyle audience: it falls back to the
	// default ("functional") with one warning, rather than round-tripping
	// verbatim the way the old free-text PlanStyle.Audience did.
	if out.Style.Audience != "functional" {
		t.Errorf("Style.Audience = %q, want functional (business is not a valid audience)", out.Style.Audience)
	}
	audienceWarnings := 0
	for _, w := range out.Style.Warnings {
		if strings.Contains(w, `audience "business" is not valid`) && strings.Contains(w, `using "functional"`) {
			audienceWarnings++
		}
	}
	if audienceWarnings != 1 {
		t.Errorf("Style.Warnings = %v, want exactly one audience-fallback warning", out.Style.Warnings)
	}
	wantRules := []string{"Lead with impact", "Avoid jargon"}
	if !reflect.DeepEqual(out.Style.NarrativeRules, wantRules) {
		t.Errorf("Style.NarrativeRules = %v, want %v", out.Style.NarrativeRules, wantRules)
	}
	wantInstructions := []string{"Cite file:line for every claim about existing code."}
	if !reflect.DeepEqual(out.Style.Instructions, wantInstructions) {
		t.Errorf("Style.Instructions = %v, want %v", out.Style.Instructions, wantInstructions)
	}
	wantFields := []string{"Owner", "Rollback"}
	if !reflect.DeepEqual(out.Tasks.RequiredFields, wantFields) {
		t.Errorf("Tasks.RequiredFields = %v, want %v", out.Tasks.RequiredFields, wantFields)
	}
	if out.Tasks.ContractShape != "minimal" {
		t.Errorf("Tasks.ContractShape = %q, want minimal", out.Tasks.ContractShape)
	}
}

// TestPlanPrepare_StyleInstructionsFiltering verifies loadPlanStyle drops
// non-string and blank instructions entries and trims the survivors, mirroring
// how narrativeRules is filtered but with the added trim/blank-drop step.
func TestPlanPrepare_StyleInstructionsFiltering(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), ""+
		"[planStyle]\n"+
		"instructions = [\"A\", \"  \", 3, \" B \"]\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	want := []string{"A", "B"}
	if !reflect.DeepEqual(out.Style.Instructions, want) {
		t.Errorf("Style.Instructions = %v, want %v (non-strings and blank entries dropped, survivors trimmed)", out.Style.Instructions, want)
	}
}

// TestPlanStyle_MalformedConfigSurfacesError verifies a local.toml that does
// not parse is not silently treated as "no planStyle": plan_prepare lists the
// read error in Errors, and a checkpoint's Next carries a warning.
func TestPlanStyle_MalformedConfigSurfacesError(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "[planStyle\ninstructions = [\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	// The malformed file fails to parse for both the "style" and
	// "planStyle" section reads, so the combined error string carries both
	// messages (not necessarily "planStyle" first) — match by substring.
	found := false
	for _, e := range out.Errors {
		if strings.Contains(e, "Failed to read planStyle config: ") {
			found = true
		}
	}
	if !found {
		t.Errorf("Errors = %v, want a \"Failed to read planStyle config: \" entry", out.Errors)
	}

	mk, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "3"}})
	if err != nil {
		t.Fatalf("planMark(checkpoint): %v", err)
	}
	if !strings.Contains(mk.Next, "Warning: ") || !strings.Contains(mk.Next, "Failed to read planStyle config: ") {
		t.Errorf("Next = %q, want a planStyle read warning", mk.Next)
	}
}

// TestPlanPrepare_ResumeOutsideGit_InfraError verifies a resume whose branch
// lookup fails returns an InfraError carrying the git error, not the
// "no active plan run" DomainError that would tell the caller to start over.
func TestPlanPrepare_ResumeOutsideGit_InfraError(t *testing.T) {
	dir := t.TempDir()
	_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true})
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %T %v, want *mcpserver.InfraError", err, err)
	}
	if ie.Cause == nil {
		t.Error("InfraError.Cause is nil, want the git error")
	}
}

// TestLocalTemplatePlanStyleKeysMatchSchema verifies every active [planStyle]
// key shipped in localTemplate is declared as a property of
// $defs.planStyleSection in the local-config JSON Schema, and that the
// schema declares "instructions" even though the template only ships it as a
// commented-out example (so it would not otherwise be caught by the
// key-parity loop below).
func TestLocalTemplatePlanStyleKeysMatchSchema(t *testing.T) {
	var local map[string]any
	if err := toml.Unmarshal([]byte(localTemplate), &local); err != nil {
		t.Fatalf("localTemplate is not valid TOML: %v", err)
	}
	planStyle, ok := local["planStyle"].(map[string]any)
	if !ok {
		t.Fatal("localTemplate has no [planStyle] table")
	}

	schemaPath := "../../plugins/sdlc/schemas/sdlc-local.schema.json"
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%s): %v", schemaPath, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	defs, ok := schema["$defs"].(map[string]any)
	if !ok {
		t.Fatal("schema has no $defs")
	}
	section, ok := defs["planStyleSection"].(map[string]any)
	if !ok {
		t.Fatal("schema has no $defs.planStyleSection")
	}
	properties, ok := section["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema has no $defs.planStyleSection.properties")
	}

	for key := range planStyle {
		if _, ok := properties[key]; !ok {
			t.Errorf("[planStyle] key %q in localTemplate is not a property of $defs.planStyleSection in the schema", key)
		}
	}

	if _, ok := properties["instructions"]; !ok {
		t.Error(`$defs.planStyleSection.properties has no "instructions" property`)
	}
}

// TestPlanPrepare_TasksRequiredFieldsDedup verifies requiredFields entries
// that duplicate one of the five fields already guaranteed by the task
// contract's fixed shape (Complexity, Risk, Files, Verify, Depends on) are
// silently dropped, while non-overlapping custom fields are retained.
func TestPlanPrepare_TasksRequiredFieldsDedup(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
		"[plan.tasks]\n"+
		"requiredFields = [\"Complexity\", \"Risk\", \"Files\", \"Verify\", \"Depends on\", \"Owner\", \"Rollback\"]\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	want := []string{"Owner", "Rollback"}
	if !reflect.DeepEqual(out.Tasks.RequiredFields, want) {
		t.Errorf("Tasks.RequiredFields = %v, want %v (core 5 fields deduped)", out.Tasks.RequiredFields, want)
	}
}

// TestPlanPrepare_TasksContractShapeEnum verifies every documented
// contractShape enum value (full, minimal, none) is accepted and
// round-trips through PlanPrepareOut.Tasks.ContractShape unchanged.
func TestPlanPrepare_TasksContractShapeEnum(t *testing.T) {
	for _, shape := range []string{"full", "minimal", "none"} {
		t.Run(shape, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")

			writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), fmt.Sprintf(
				"[plan.tasks]\ncontractShape = %q\n", shape))

			out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
			if err != nil {
				t.Fatalf("planPrepareCore: %v", err)
			}
			if out.Tasks.ContractShape != shape {
				t.Errorf("Tasks.ContractShape = %q, want %q", out.Tasks.ContractShape, shape)
			}
		})
	}
}

// TestPlanPrepare_OpenspecDetection verifies detectActiveChanges surfaces an
// active OpenSpec change with the authoritative block populated.
func TestPlanPrepare_OpenspecDetection(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	changeDir := filepath.Join(dir, "openspec", "changes", "add-widget")
	writeOpenspecFixtureChange(t, changeDir, "- [ ] Do the thing\n- [x] Done thing\n")
	if err := os.MkdirAll(filepath.Join(dir, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "openspec", "config.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "add openspec change")
	stubOpenspecCLI(t, map[string]openspecCLIStub{
		"list --json":         {stdout: openspecListStubJSON(t, "add-widget")},
		"list --specs --json": {stdout: `{"specs":[]}`},
		"status --change add-widget --json": {stdout: openspecStatusStubJSON(t, "add-widget", map[string][]string{
			"proposal": {filepath.Join(changeDir, "proposal.md")},
			"specs":    {filepath.Join(changeDir, "specs", "widget.md")},
			"tasks":    {filepath.Join(changeDir, "tasks.md")},
		})},
	})

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if !out.Openspec.Present {
		t.Fatal("Openspec.Present = false, want true")
	}
	if out.Openspec.Authoritative == nil {
		t.Fatal("Openspec.Authoritative = nil, want populated")
	}
	if out.Openspec.Authoritative.Path != "openspec/config.yaml" {
		t.Errorf("Authoritative.Path = %q, want openspec/config.yaml", out.Openspec.Authoritative.Path)
	}
	if len(out.Openspec.ActiveChanges) != 1 {
		t.Fatalf("len(ActiveChanges) = %d, want 1", len(out.Openspec.ActiveChanges))
	}
	change := out.Openspec.ActiveChanges[0]
	if change.Name != "add-widget" {
		t.Errorf("ActiveChanges[0].Name = %q, want add-widget", change.Name)
	}
	if !change.HasProposal || !change.HasTasks {
		t.Errorf("ActiveChanges[0] = %+v, want HasProposal=true HasTasks=true", change)
	}
	if change.TasksTotal != 2 || change.TasksDone != 1 {
		t.Errorf("ActiveChanges[0] tasks = done=%d total=%d, want done=1 total=2", change.TasksDone, change.TasksTotal)
	}
	if change.Stage == nil || *change.Stage != "implementation-in-progress" {
		t.Errorf("ActiveChanges[0].Stage = %v, want implementation-in-progress", change.Stage)
	}
}

// TestPlanPrepare_FromOpenspec_ValidChange verifies --from-openspec
// validation, the flat FromOpenspecResult shape, and the ref-stamp
// relocation: planPrepareCore only computes a PENDING count and must not
// touch tasks.md on disk (plan mode's no-tracked-file-write contract); the
// stamp itself is applied later by execute_state({action:"init"}), and only
// then does a second planPrepareCore report 0 pending (idempotent).
func TestPlanPrepare_FromOpenspec_ValidChange(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "")

	changeDir := filepath.Join(dir, "openspec", "changes", "add-widget")
	tasksContent := "- [ ] First task\n- [x] Second task <!-- ref:existing-ref -->\n"
	writeOpenspecFixtureChange(t, changeDir, tasksContent)
	stubOpenspecCLI(t, map[string]openspecCLIStub{
		"status --change add-widget --json": {stdout: openspecStatusStubJSON(t, "add-widget", map[string][]string{
			"proposal": {filepath.Join(changeDir, "proposal.md")},
			"specs":    {filepath.Join(changeDir, "specs", "widget.md")},
			"tasks":    {filepath.Join(changeDir, "tasks.md")},
		})},
	})

	// Step 1: planPrepareCore computes the pending ref stamps but writes
	// nothing to disk.
	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "add-widget"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty for a valid change", out.Errors)
	}
	if out.FromOpenspec == nil {
		t.Fatal("FromOpenspec = nil, want populated")
	}
	fo := out.FromOpenspec
	if !fo.Valid {
		t.Errorf("FromOpenspec.Valid = false, want true")
	}
	if fo.ChangeName != "add-widget" {
		t.Errorf("FromOpenspec.ChangeName = %q, want add-widget", fo.ChangeName)
	}
	if !fo.HasProposal || !fo.HasTasks {
		t.Errorf("FromOpenspec = %+v, want HasProposal=true HasTasks=true", fo)
	}
	if fo.TasksTotal != 2 || fo.TasksDone != 1 {
		t.Errorf("FromOpenspec tasks = done=%d total=%d, want done=1 total=2", fo.TasksDone, fo.TasksTotal)
	}
	if len(fo.DeltaSpecPaths) != 1 || fo.DeltaSpecPaths[0] != "openspec/changes/add-widget/specs/widget.md" {
		t.Errorf("FromOpenspec.DeltaSpecPaths = %v, want [openspec/changes/add-widget/specs/widget.md]", fo.DeltaSpecPaths)
	}

	// The first task line has no ref comment (1 pending); the second
	// already has one and must not be double-counted.
	if out.OpenspecContext.TasksUpdated != 1 {
		t.Errorf("OpenspecContext.TasksUpdated = %d, want 1 (pending)", out.OpenspecContext.TasksUpdated)
	}
	if len(out.OpenspecContext.Tasks) != 2 {
		t.Fatalf("len(OpenspecContext.Tasks) = %d, want 2", len(out.OpenspecContext.Tasks))
	}
	if out.OpenspecContext.Tasks[1].Ref != "existing-ref" {
		t.Errorf("Tasks[1].Ref = %q, want existing-ref (from inline comment)", out.OpenspecContext.Tasks[1].Ref)
	}

	unchanged, err := os.ReadFile(filepath.Join(changeDir, "tasks.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(unchanged) != tasksContent {
		t.Errorf("tasks.md changed on disk after planPrepareCore; want untouched (plan mode must not write tracked files): got %q, want %q", string(unchanged), tasksContent)
	}

	// Step 2: execute_state({action:"init"}) is what actually stamps the
	// file, keyed off the plan document's "**Source:**" header.
	planPath := filepath.Join(dir, "plan.md")
	planContent := "# Widget Implementation Plan\n\n**Goal:** Add a widget\n**Source:** openspec/changes/add-widget/\n" + demoTask
	writeFile(t, planPath, planContent)

	if _, err := executeState(dir, dir, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/add-widget",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("execute_state init: %v", err)
	}

	rewritten, err := os.ReadFile(filepath.Join(changeDir, "tasks.md"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(rewritten), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("rewritten tasks.md has %d lines, want 2: %q", len(lines), string(rewritten))
	}
	if !strings.Contains(lines[0], "<!-- ref:") {
		t.Errorf("line 0 missing injected ref comment: %q", lines[0])
	}
	if strings.Count(lines[1], "<!-- ref:") != 1 {
		t.Errorf("line 1 ref comment count != 1 (must not double-inject): %q", lines[1])
	}

	// Step 3: now that execute's init has stamped the file, a fresh
	// planPrepareCore run must report 0 pending — genuinely idempotent.
	out2, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "add-widget"})
	if err != nil {
		t.Fatalf("planPrepareCore (2nd run): %v", err)
	}
	if out2.OpenspecContext.TasksUpdated != 0 {
		t.Errorf("2nd run OpenspecContext.TasksUpdated = %d, want 0 (idempotent, already stamped by execute init)", out2.OpenspecContext.TasksUpdated)
	}
}

// TestPlanPrepare_FromOpenspec_MissingChange verifies an unknown change name
// is reported through the top-level Errors slice with Valid=false.
func TestPlanPrepare_FromOpenspec_MissingChange(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	stubOpenspecCLI(t, nil) // every call answers "change not found"

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "does-not-exist"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.FromOpenspec == nil || out.FromOpenspec.Valid {
		t.Fatalf("FromOpenspec = %+v, want non-nil with Valid=false", out.FromOpenspec)
	}
	want := []string{"Change directory not found: openspec/changes/does-not-exist/"}
	if !reflect.DeepEqual(out.Errors, want) {
		t.Errorf("Errors = %v, want %v", out.Errors, want)
	}
}

// TestPlanPrepare_FromOpenspec_GroupedName verifies a grouped change name is
// rejected before the CLI runs, with the flat-name error text.
func TestPlanPrepare_FromOpenspec_GroupedName(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	stubOpenspecCLI(t, nil)

	for _, name := range []string{"grp/demo", `grp\demo`} {
		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: name})
		if err != nil {
			t.Fatalf("planPrepareCore(%q): %v", name, err)
		}
		if out.FromOpenspec == nil || out.FromOpenspec.Valid {
			t.Fatalf("FromOpenspec(%q) = %+v, want Valid=false", name, out.FromOpenspec)
		}
		want := []string{"Invalid change name '" + name + "': grouped changes are not supported — rename to a flat name"}
		if !reflect.DeepEqual(out.Errors, want) {
			t.Errorf("Errors(%q) = %v, want %v", name, out.Errors, want)
		}
	}
}

// TestPlanPrepare_FromOpenspec_MissingProposal verifies a change the CLI
// knows but without proposal.md keeps the existing missing-file error text.
func TestPlanPrepare_FromOpenspec_MissingProposal(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	changeDir := filepath.Join(dir, "openspec", "changes", "no-proposal")
	writeFile(t, filepath.Join(changeDir, "design.md"), "# Design\n")
	stubOpenspecCLI(t, map[string]openspecCLIStub{
		"status --change no-proposal --json": {stdout: openspecStatusStubJSON(t, "no-proposal", map[string][]string{
			"design": {filepath.Join(changeDir, "design.md")},
		})},
	})

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "no-proposal"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.FromOpenspec == nil || out.FromOpenspec.Valid {
		t.Fatalf("FromOpenspec = %+v, want Valid=false", out.FromOpenspec)
	}
	want := []string{"Missing required file: openspec/changes/no-proposal/proposal.md"}
	if !reflect.DeepEqual(out.Errors, want) {
		t.Errorf("Errors = %v, want %v", out.Errors, want)
	}
}

// TestPlanPrepareOpenspec_NestedSpecsAndGrouped verifies CLI-backed
// detection: nested delta specs are counted, a grouped directory is reported
// in groupedChanges (never in activeChanges), and fromOpenspec returns
// repo-relative deltaSpecPaths at any depth.
func TestPlanPrepareOpenspec_NestedSpecsAndGrouped(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeFile(t, filepath.Join(dir, "openspec", "config.yaml"), "schema: spec-driven\n")
	changeDir := filepath.Join(dir, "openspec", "changes", "add-widget")
	writeFile(t, filepath.Join(changeDir, "proposal.md"), "# Proposal\n")
	writeFile(t, filepath.Join(changeDir, "tasks.md"), "- [ ] 1.1 todo\n")
	specA := filepath.Join(changeDir, "specs", "a", "spec.md")
	specB := filepath.Join(changeDir, "specs", "identity", "b", "spec.md")
	writeFile(t, specA, "# A\n")
	writeFile(t, specB, "# B\n")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "grp", "demo", "proposal.md"), "# P\n")

	const groupedMsg = `"grp" is not a change: it is a folder wrapping openspec/changes/grp/demo/.`
	listJSON, err := json.Marshal(map[string]any{
		"changes": []map[string]any{
			{"name": "add-widget", "completedTasks": 0, "totalTasks": 1, "status": "in-progress"},
			{"name": "grp", "completedTasks": 0, "totalTasks": 0, "status": "no-tasks", "nested": []string{"grp/demo"}},
		},
		"warnings": []map[string]any{
			{"code": "nested_change_directory", "name": "grp", "nested": []string{"grp/demo"}, "message": groupedMsg},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stubOpenspecCLI(t, map[string]openspecCLIStub{
		"list --json":         {stdout: string(listJSON)},
		"list --specs --json": {stdout: `{"specs":[{"id":"core","requirementCount":1}]}`},
		"status --change add-widget --json": {stdout: openspecStatusStubJSON(t, "add-widget", map[string][]string{
			"proposal": {filepath.Join(changeDir, "proposal.md")},
			"specs":    {specA, specB},
			"tasks":    {filepath.Join(changeDir, "tasks.md")},
		})},
	})

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "add-widget"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if out.Openspec.Authoritative == nil || out.Openspec.Authoritative.SpecsCount != 1 {
		t.Errorf("Authoritative = %+v, want specsCount 1 from list --specs", out.Openspec.Authoritative)
	}
	if len(out.Openspec.ActiveChanges) != 1 || out.Openspec.ActiveChanges[0].Name != "add-widget" {
		t.Fatalf("ActiveChanges = %+v, want only add-widget", out.Openspec.ActiveChanges)
	}
	if got := out.Openspec.ActiveChanges[0].DeltaSpecCount; got != 2 {
		t.Errorf("DeltaSpecCount = %d, want 2 (nested specs)", got)
	}
	wantGrouped := []openspec.GroupedChange{{Name: "grp", Nested: []string{"grp/demo"}, Message: groupedMsg}}
	if !reflect.DeepEqual(out.Openspec.GroupedChanges, wantGrouped) {
		t.Errorf("GroupedChanges = %+v, want %+v", out.Openspec.GroupedChanges, wantGrouped)
	}
	wantPaths := []string{
		"openspec/changes/add-widget/specs/a/spec.md",
		"openspec/changes/add-widget/specs/identity/b/spec.md",
	}
	if out.FromOpenspec == nil || !reflect.DeepEqual(out.FromOpenspec.DeltaSpecPaths, wantPaths) {
		t.Errorf("FromOpenspec.DeltaSpecPaths = %v, want %v", out.FromOpenspec, wantPaths)
	}
	if out.FromOpenspec != nil && out.FromOpenspec.DeltaSpecCount != 2 {
		t.Errorf("FromOpenspec.DeltaSpecCount = %d, want 2", out.FromOpenspec.DeltaSpecCount)
	}

	raw, err := json.Marshal(out.Openspec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"groupedChanges":[{"name":"grp","nested":["grp/demo"]`) {
		t.Errorf("openspec JSON = %s, want groupedChanges key with the grp entry", raw)
	}
}

// TestPlanPrepareOpenspec_CLIUnavailable verifies a missing openspec CLI
// leaves present=true (from config.yaml) with no active changes and reports
// "openspec CLI unavailable: <cause>" once, even when fromOpenspec also needs
// the CLI.
func TestPlanPrepareOpenspec_CLIUnavailable(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeFile(t, filepath.Join(dir, "openspec", "config.yaml"), "schema: spec-driven\n")
	pathWithoutOpenspec(t)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, FromOpenspec: "add-widget"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if !out.Openspec.Present || out.Openspec.Authoritative == nil {
		t.Errorf("Openspec = %+v, want present with authoritative block", out.Openspec)
	}
	if out.Openspec.ActiveChanges == nil || len(out.Openspec.ActiveChanges) != 0 {
		t.Errorf("ActiveChanges = %v, want empty", out.Openspec.ActiveChanges)
	}
	want := []string{"openspec CLI unavailable: openspec CLI not found on PATH"}
	if !reflect.DeepEqual(out.Errors, want) {
		t.Errorf("Errors = %v, want %v", out.Errors, want)
	}
	if out.FromOpenspec == nil || out.FromOpenspec.Valid {
		t.Errorf("FromOpenspec = %+v, want Valid=false", out.FromOpenspec)
	}
}

// TestOpenspecSourceChangeFromPlan verifies the plan-document "**Source:**" header
// parser that execute_state's init handler uses to find which openspec
// change to ref-stamp. It returns "" whenever there is nothing safe to act
// on: no header, the unfilled "[TBD]" placeholder, or a non-openspec source.
// A bare change-name segment (e.g. "..") is returned verbatim — traversal
// safety is deliberately NOT duplicated here; the init call site gates the
// result through isSafeChangeName before using it (see execActionInit).
func TestOpenspecSourceChangeFromPlan(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"valid header with trailing slash", "# Plan\n\n**Source:** openspec/changes/add-widget/\n", "add-widget"},
		{"valid header without trailing slash", "**Source:** openspec/changes/add-widget\n", "add-widget"},
		{"no header at all", "# Plan\n\n**Goal:** something\n", ""},
		{"unfilled TBD placeholder", "**Source:** [TBD]\n", ""},
		{"non-openspec source", "**Source:** conversation context\n", ""},
		{"traversal-shaped segment returned raw", "**Source:** openspec/changes/../\n", ".."},
		{"list of preplan topic files", "**Source:** .sdlc-v2/preplan/2026-10-29-a.md, .sdlc-v2/preplan/2026-10-29-b.md\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := openspecSourceChangeFromPlan(tc.content)
			if got != tc.want {
				t.Errorf("openspecSourceChangeFromPlan(%q) = %q, want %q", tc.content, got, tc.want)
			}
		})
	}

	// Close the loop: the traversal-shaped segment above is exactly what
	// isSafeChangeName must reject, so execActionInit's
	// `change != "" && isSafeChangeName(change)` guard does nothing with it.
	if isSafeChangeName("..") {
		t.Error(`isSafeChangeName("..") = true, want false — init's traversal guard would not fire`)
	}
}

// TestStampTaskRefs_WriteOnceIdempotent verifies stampTaskRefs (called by
// execute_state's init handler) only writes when a task line actually gains
// a ref comment, and reports 0 on a second call against the already-stamped
// file.
func TestStampTaskRefs_WriteOnceIdempotent(t *testing.T) {
	dir := t.TempDir()
	tasksPath := filepath.Join(dir, "tasks.md")
	original := "- [ ] First task\n- [x] Second task <!-- ref:existing-ref -->\n"
	if err := os.WriteFile(tasksPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	updated, err := stampTaskRefs(tasksPath)
	if err != nil {
		t.Fatalf("stampTaskRefs: %v", err)
	}
	if updated != 1 {
		t.Errorf("updated = %d, want 1", updated)
	}

	updated2, err := stampTaskRefs(tasksPath)
	if err != nil {
		t.Fatalf("stampTaskRefs (2nd call): %v", err)
	}
	if updated2 != 0 {
		t.Errorf("2nd call updated = %d, want 0 (write-once, idempotent)", updated2)
	}
}

// TestPlanPrepare_KD5Gate verifies the config-version gate hard-returns a
// minimal errors-only payload without touching openspec/guardrails/lanes.
func TestPlanPrepare_KD5Gate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	// A stale schemaVersion (below configmigrate.CurrentSchemaVersion) is a
	// genuine migration-needed condition; a merely-absent config.json is NOT
	// (configmigrate.Verify treats "no config yet" as a fresh v5 project).
	sdlcDir := filepath.Join(dir, paths.DataDir)
	if err := os.MkdirAll(sdlcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleCfg := []byte(`{"schemaVersion": 1}`)
	if err := os.WriteFile(filepath.Join(sdlcDir, "config.json"), staleCfg, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: false})
	if err != nil {
		t.Fatalf("planPrepareCore: %v (KD5 gate must return nil error with Errors populated)", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a config-version error")
	}
	if out.Openspec.Present {
		t.Error("Openspec.Present = true, want zero-value (KD5 gate short-circuits before detection)")
	}
	if len(out.Lanes) != 0 {
		t.Errorf("len(Lanes) = %d, want 0 (KD5 gate short-circuits before lane build)", len(out.Lanes))
	}
}

// ---------------------------------------------------------------------------
// plan_mark tests
// ---------------------------------------------------------------------------

// TestPlanMark_NoStateFile verifies plan_mark refuses to run before
// plan_prepare has ever created a plan state file for the branch.
func TestPlanMark_NoStateFile(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := planMark(dir, dir, PlanMarkIn{Marker: "guardrailsEvaluated"})
	if err == nil {
		t.Fatal("planMark = nil error, want an error (no plan state file exists yet)")
	}
}

// TestPlanMark_BranchError verifies the branch error only fires when git
// cannot run in the active worktree, and its suggestion says so. A detached
// HEAD is not this error: it reads as branch "HEAD".
func TestPlanMark_BranchError(t *testing.T) {
	t.Run("not a git repository", func(t *testing.T) {
		dir := t.TempDir()
		_, err := planMark(dir, dir, PlanMarkIn{Marker: "guardrailsEvaluated"})
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %T %v, want *mcpserver.InfraError", err, err)
		}
		if ie.Msg != "could not determine current branch" {
			t.Errorf("Msg = %q", ie.Msg)
		}
		want := "Run plan_mark from inside a git repository or worktree (git branch --show-current must succeed there), then retry plan_mark."
		if ie.Suggestion != want {
			t.Errorf("Suggestion = %q, want %q", ie.Suggestion, want)
		}
	})
	t.Run("detached HEAD", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		runGit(t, dir, "checkout", "--detach")
		_, err := planMark(dir, dir, PlanMarkIn{Marker: "guardrailsEvaluated"})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
		}
		if !strings.Contains(de.Msg, `branch "HEAD"`) {
			t.Errorf("Msg = %q, want it to name branch \"HEAD\"", de.Msg)
		}
	})
}

// TestPlanMark_InvalidMarker verifies the enum rejects unknown marker names.
func TestPlanMark_InvalidMarker(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := planMark(dir, dir, PlanMarkIn{Marker: "not-a-real-marker"})
	if err == nil {
		t.Fatal("planMark = nil error, want an error for an unknown marker")
	}
}

// TestPlanMark_PlanFileRequiresPath verifies the "plan-file" marker requires
// a non-empty path.
func TestPlanMark_PlanFileRequiresPath(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: ""})
	if err == nil {
		t.Fatal("planMark = nil error, want an error for plan-file with empty path")
	}
}

// TestPlanMark_WriteAndUpdate verifies plan_mark writes/updates the same
// plan-<slug>-*.json state file created by plan_prepare's skillInvoked
// marker, and that repeated marks converge on a single surviving file
// (prune-on-write) rather than accumulating extra state files.
func TestPlanMark_WriteAndUpdate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	// Seed the plan state file the way plan_prepare does.
	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	stateFiles := listStateFiles(t, dir)
	if len(stateFiles) != 1 {
		t.Fatalf("state files after prepare = %v, want exactly 1", stateFiles)
	}
	if !regexp.MustCompile(`^plan-main-\d{8}T\d{6}Z\.json$`).MatchString(stateFiles[0]) {
		t.Errorf("state filename %q does not match plan-<slug>-<timestamp>.json grammar", stateFiles[0])
	}

	out1, err := planMark(dir, dir, PlanMarkIn{Marker: "guardrailsEvaluated"})
	if err != nil {
		t.Fatalf("planMark(guardrailsEvaluated): %v", err)
	}
	if !out1.OK {
		t.Error("planMark(guardrailsEvaluated).OK = false, want true")
	}

	out2, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: "plans/my-plan.md"})
	if err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}
	if !out2.OK {
		t.Error("planMark(plan-file).OK = false, want true")
	}

	out3, err := planMark(dir, dir, PlanMarkIn{Marker: "critiqueRan"})
	if err != nil {
		t.Fatalf("planMark(critiqueRan): %v", err)
	}
	if !out3.OK {
		t.Error("planMark(critiqueRan).OK = false, want true")
	}

	// Exactly one state file must survive prune-on-write across all writes.
	stateFilesAfter := listStateFiles(t, dir)
	if len(stateFilesAfter) != 1 {
		t.Fatalf("state files after marks = %v, want exactly 1 (prune-on-write)", stateFilesAfter)
	}

	raw, err := os.ReadFile(filepath.Join(dir, paths.DataDir, paths.RunsSubdir, stateFilesAfter[0]))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	integrity, ok := doc["planIntegrity"].(map[string]any)
	if !ok {
		t.Fatalf("planIntegrity missing or wrong type: %v", doc["planIntegrity"])
	}
	for _, key := range []string{"skillInvoked", "guardrailsEvaluated", "planFile", "critiqueRan"} {
		if _, ok := integrity[key]; !ok {
			t.Errorf("planIntegrity missing key %q: %v", key, integrity)
		}
	}
	if doc["planFilePath"] != "plans/my-plan.md" {
		t.Errorf("planFilePath = %v, want plans/my-plan.md", doc["planFilePath"])
	}
}

// ---------------------------------------------------------------------------
// plan_mark plan-timing tests
// ---------------------------------------------------------------------------

// seedPlanTimingRun seeds a plan state file via planPrepareCore and returns
// the run's skillInvoked timestamp, parsed. Every plan-timing test starts
// from this same fixture.
func seedPlanTimingRun(t *testing.T, dir string) time.Time {
	t.Helper()
	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}
	doc := readSoleStateDoc(t, dir)
	integrity, ok := doc["planIntegrity"].(map[string]any)
	if !ok {
		t.Fatalf("planIntegrity missing or wrong type: %v", doc["planIntegrity"])
	}
	skillInvoked, _ := integrity["skillInvoked"].(string)
	startedAt, err := time.Parse(time.RFC3339, skillInvoked)
	if err != nil {
		t.Fatalf("parse seeded skillInvoked %q: %v", skillInvoked, err)
	}
	return startedAt
}

// TestPlanMark_PlanTiming_ComputedFromMtimeAndSkillInvoked verifies that a
// plan_mark call with planFilePath set stamps data.planTiming from
// planIntegrity.skillInvoked and the plan file's own mtime — not from the
// time of the plan_mark call — and normalizes a relative planFilePath to an
// absolute, cleaned path.
func TestPlanMark_PlanTiming_ComputedFromMtimeAndSkillInvoked(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Set an mtime clearly later than startedAt but well before "now", so a
	// regression that used time.Now() instead of the file's mtime would be
	// caught by the exact-value assertions below.
	wantModTime := startedAt.Add(5 * time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath})
	if err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}
	if !out.OK {
		t.Error("planMark(plan-file).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	if doc["planFilePath"] != absPath {
		t.Errorf("planFilePath = %v, want absolute+cleaned %q", doc["planFilePath"], absPath)
	}
	timing, ok := doc["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type: %v", doc["planTiming"])
	}
	wantStartedAt := startedAt.UTC().Format(time.RFC3339)
	if timing["startedAt"] != wantStartedAt {
		t.Errorf("planTiming.startedAt = %v, want %q", timing["startedAt"], wantStartedAt)
	}
	wantLastModified := wantModTime.UTC().Format(time.RFC3339)
	if timing["lastModifiedAt"] != wantLastModified {
		t.Errorf("planTiming.lastModifiedAt = %v, want %q", timing["lastModifiedAt"], wantLastModified)
	}
	wantDurationMs := float64(5 * time.Minute / time.Millisecond)
	if timing["durationMs"] != wantDurationMs {
		t.Errorf("planTiming.durationMs = %v, want %v", timing["durationMs"], wantDurationMs)
	}
}

// TestPlanMark_PlanTiming_NoPlanFilePath_LeavesUnchanged verifies a
// plan_mark call before any "plan-file" marker leaves planTiming absent and
// still succeeds.
func TestPlanMark_PlanTiming_NoPlanFilePath_LeavesUnchanged(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	seedPlanTimingRun(t, dir)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "guardrailsEvaluated"})
	if err != nil {
		t.Fatalf("planMark(guardrailsEvaluated): %v", err)
	}
	if !out.OK {
		t.Error("planMark(guardrailsEvaluated).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	if _, present := doc["planTiming"]; present {
		t.Errorf("planTiming = %v, want absent (no planFilePath set)", doc["planTiming"])
	}
}

// TestPlanMark_PlanTiming_UnstatableFile_LeavesPreviousValue verifies that
// once planTiming has been computed, a later call whose plan file can no
// longer be stat'ed leaves planTiming (and planFilePath) at their previous
// values, and the marker call still succeeds.
func TestPlanMark_PlanTiming_UnstatableFile_LeavesPreviousValue(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantModTime := startedAt.Add(2 * time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}
	before := readSoleStateDoc(t, dir)
	timingBefore, ok := before["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type after plan-file: %v", before["planTiming"])
	}

	// The plan file disappears before the next marker call.
	if err := os.Remove(absPath); err != nil {
		t.Fatal(err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "critiqueRan"})
	if err != nil {
		t.Fatalf("planMark(critiqueRan): %v", err)
	}
	if !out.OK {
		t.Error("planMark(critiqueRan).OK = false, want true")
	}

	after := readSoleStateDoc(t, dir)
	if after["planFilePath"] != before["planFilePath"] {
		t.Errorf("planFilePath = %v, want unchanged %v", after["planFilePath"], before["planFilePath"])
	}
	timingAfter, ok := after["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type after critiqueRan: %v", after["planTiming"])
	}
	if !reflect.DeepEqual(timingAfter, timingBefore) {
		t.Errorf("planTiming = %v, want unchanged %v", timingAfter, timingBefore)
	}
}

// TestPlanMark_PlanTiming_DoneAppendsHistoryRecord verifies the "done"
// marker appends one history.RunRecord to .sdlc-v2/history/runs.jsonl with
// skill "plan", outcome "done", the resolved absolute plan_file, and timing
// fields that match the plan file's last edit — not the time of the "done"
// call itself, even when "done" is marked well after the last edit.
func TestPlanMark_PlanTiming_DoneAppendsHistoryRecord(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantModTime := startedAt.Add(3 * time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}

	// "done" is marked without touching the plan file again — simulates a
	// done call made well after the last edit.
	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if !out.OK {
		t.Error("planMark(done).OK = false, want true")
	}
	if len(out.Warnings) != 0 {
		t.Errorf("planMark(done).Warnings = %q, want empty", out.Warnings)
	}
	if out.Next != planDoneNext {
		t.Errorf("planMark(done).Next = %q, want %q", out.Next, planDoneNext)
	}
	if !strings.HasPrefix(out.Timing, "Step 7: Timing (wall clock, UTC)\n") {
		t.Errorf("planMark(done).Timing = %q, want the Step 7 timing report", out.Timing)
	}

	runs, err := history.NewFileWriter(historyDir(dir)).ReadRecentRuns(10)
	if err != nil {
		t.Fatalf("ReadRecentRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("history runs = %v, want exactly 1", runs)
	}
	rec := runs[0]
	if rec.Skill != "plan" || rec.Outcome != "done" || rec.Branch != "main" {
		t.Errorf("record skill/outcome/branch = %q/%q/%q, want plan/done/main", rec.Skill, rec.Outcome, rec.Branch)
	}
	if rec.PlanFile != absPath {
		t.Errorf("record.PlanFile = %q, want absolute+cleaned %q", rec.PlanFile, absPath)
	}
	wantStartedAt := startedAt.UTC().Format(time.RFC3339)
	if rec.StartedAt != wantStartedAt {
		t.Errorf("record.StartedAt = %q, want %q", rec.StartedAt, wantStartedAt)
	}
	wantLastModified := wantModTime.UTC().Format(time.RFC3339)
	if rec.LastModifiedAt != wantLastModified {
		t.Errorf("record.LastModifiedAt = %q, want %q (the plan file's mtime, not the done-call time)", rec.LastModifiedAt, wantLastModified)
	}
	wantDurationMs := int64(3 * time.Minute / time.Millisecond)
	if rec.DurationMs != wantDurationMs {
		t.Errorf("record.DurationMs = %d, want %d", rec.DurationMs, wantDurationMs)
	}
}

// TestPlanMark_PlanTiming_DoneHistoryWriteFailure_ReturnsWarning verifies
// that when the history append fails, "done" still returns ok:true and
// names the error in Warnings, rather than failing the call.
func TestPlanMark_PlanTiming_DoneHistoryWriteFailure_ReturnsWarning(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantModTime := startedAt.Add(time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}

	// Force AppendRun to fail: pre-create a directory where runs.jsonl
	// should be a regular file. Not chmod — running as root ignores
	// permission bits, so a chmod-based failure would not reproduce in CI.
	hDir := historyDir(dir)
	if err := os.MkdirAll(filepath.Join(hDir, "runs.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if !out.OK {
		t.Error("planMark(done).OK = false, want true even when the history write fails")
	}
	if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], "Plan timing not saved to history: ") {
		t.Errorf("planMark(done).Warnings = %q, want one warning naming the history write failure", out.Warnings)
	}
	if out.Next != planDoneNext || out.Timing == "" {
		t.Errorf("Next = %q, Timing = %q, want the done next text and a timing report", out.Next, out.Timing)
	}

	// With a timing warning too, the history warning comes first.
	files := listStateFiles(t, dir)
	evidenceDir := state.EvidenceDir(dir, strings.TrimSuffix(files[0], ".json"))
	if err := os.RemoveAll(evidenceDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidenceDir, []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done) again: %v", err)
	}
	if len(out.Warnings) != 2 || !strings.HasPrefix(out.Warnings[0], "Plan timing not saved to history: ") ||
		!strings.HasPrefix(out.Warnings[1], "Timing: cannot read evidence: ") {
		t.Errorf("Warnings = %q, want the history warning, then the timing warning", out.Warnings)
	}
}

// seedPlanDoneRun seeds a plan run whose plan file was last edited 3 minutes
// after the run start, so the next "done" marker writes a history row. It
// returns the start time and the plan file's edit time.
func seedPlanDoneRun(t *testing.T, dir string) (startedAt, editedAt time.Time) {
	t.Helper()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt = seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	editedAt = startedAt.Add(3 * time.Minute)
	if err := os.Chtimes(absPath, editedAt, editedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}
	return startedAt, editedAt
}

// setPlanStateSessionID rewrites the sessionId of the sole plan state file.
func setPlanStateSessionID(t *testing.T, dir string, value any) {
	t.Helper()
	files := listStateFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("state files = %v, want exactly 1", files)
	}
	path := filepath.Join(dir, paths.DataDir, paths.RunsSubdir, files[0])
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["sessionId"] = value
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// errStubWaitLog is the wait log read error of the stubbed phaseWaitMs.
var errStubWaitLog = errors.New("history: open waits.jsonl: permission denied")

// stubPhaseWaitMs replaces the phaseWaitMs seam and restores it at cleanup.
// The returned slice records each call's session ids and window.
type phaseWaitCall struct {
	sessions   []string
	start, end time.Time
}

func stubPhaseWaitMs(t *testing.T, ms int64, warnings []string, err error) *[]phaseWaitCall {
	t.Helper()
	var calls []phaseWaitCall
	prev := phaseWaitMs
	phaseWaitMs = func(_ string, sessions []string, start, end time.Time) (int64, []string, error) {
		calls = append(calls, phaseWaitCall{sessions, start, end})
		return ms, warnings, err
	}
	t.Cleanup(func() { phaseWaitMs = prev })
	return &calls
}

func soleRunRow(t *testing.T, dir string) history.RunRecord {
	t.Helper()
	runs, err := history.NewFileWriter(historyDir(dir)).ReadRecentRuns(10)
	if err != nil {
		t.Fatalf("ReadRecentRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("history runs = %v, want exactly 1", runs)
	}
	return runs[0]
}

// TestPlanMark_PlanTiming_DonePhases verifies the done row holds one "plan"
// phase with the row's own duration and the wait time of the run's session
// over the row's window, and that "done" adds no warning.
func TestPlanMark_PlanTiming_DonePhases(t *testing.T) {
	dir := t.TempDir()
	startedAt, editedAt := seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, "sess-1")
	calls := stubPhaseWaitMs(t, 45000, nil, nil)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("Warnings = %q, want none", out.Warnings)
	}
	if len(*calls) != 1 {
		t.Fatalf("phaseWaitMs calls = %d, want 1", len(*calls))
	}
	c := (*calls)[0]
	if len(c.sessions) != 1 || c.sessions[0] != "sess-1" || !c.start.Equal(startedAt.UTC().Truncate(time.Second)) || !c.end.Equal(editedAt.UTC().Truncate(time.Second)) {
		t.Errorf("phaseWaitMs call = %+v, want session sess-1 over %v..%v", c, startedAt, editedAt)
	}

	rec := soleRunRow(t, dir)
	if len(rec.Phases) != 1 {
		t.Fatalf("Phases = %+v, want exactly 1", rec.Phases)
	}
	p := rec.Phases[0]
	if p.Name != "plan" || p.DurationMs != rec.DurationMs {
		t.Errorf("phase = %+v, want name plan and duration_ms %d", p, rec.DurationMs)
	}
	if p.WaitMs == nil || *p.WaitMs != 45000 {
		t.Errorf("phase.WaitMs = %v, want 45000", p.WaitMs)
	}
}

// TestPlanMark_PlanTiming_DonePhasesNoSession verifies a run without a session
// id gets the phase with no wait_ms, no wait log read, and no warning.
func TestPlanMark_PlanTiming_DonePhasesNoSession(t *testing.T) {
	dir := t.TempDir()
	seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, nil)
	calls := stubPhaseWaitMs(t, 45000, nil, nil)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("Warnings = %q, want none", out.Warnings)
	}
	if len(*calls) != 0 {
		t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
	}
	rec := soleRunRow(t, dir)
	if len(rec.Phases) != 1 || rec.Phases[0].Name != "plan" || rec.Phases[0].WaitMs != nil {
		t.Errorf("Phases = %+v, want one plan phase without wait_ms", rec.Phases)
	}
}

// TestPlanMark_PlanTiming_DoneWaitLogUnreadable verifies an unreadable wait
// log leaves wait_ms out, adds one warning, and still writes the row.
func TestPlanMark_PlanTiming_DoneWaitLogUnreadable(t *testing.T) {
	dir := t.TempDir()
	seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, "sess-1")
	stubPhaseWaitMs(t, 0, nil, errStubWaitLog)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if !out.OK {
		t.Error("OK = false, want true")
	}
	const want = "Plan wait time not saved: history: open waits.jsonl: permission denied."
	if len(out.Warnings) != 1 || out.Warnings[0] != want {
		t.Errorf("Warnings = %q, want [%q]", out.Warnings, want)
	}
	rec := soleRunRow(t, dir)
	if len(rec.Phases) != 1 || rec.Phases[0].WaitMs != nil {
		t.Errorf("Phases = %+v, want one plan phase without wait_ms", rec.Phases)
	}
}

// TestPlanMark_PlanTiming_DoneSessionNotText verifies a session id that is
// not text leaves wait_ms out, adds one warning, and still writes the row.
func TestPlanMark_PlanTiming_DoneSessionNotText(t *testing.T) {
	dir := t.TempDir()
	seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, 42)
	calls := stubPhaseWaitMs(t, 45000, nil, nil)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	const want = "Plan wait time not saved: sessionId of the run state is not text (found number)."
	if len(out.Warnings) != 1 || out.Warnings[0] != want {
		t.Errorf("Warnings = %q, want [%q]", out.Warnings, want)
	}
	if len(*calls) != 0 {
		t.Errorf("phaseWaitMs calls = %d, want 0", len(*calls))
	}
	rec := soleRunRow(t, dir)
	if len(rec.Phases) != 1 || rec.Phases[0].WaitMs != nil {
		t.Errorf("Phases = %+v, want one plan phase without wait_ms", rec.Phases)
	}
}

// TestPlanMark_PlanTiming_DoneEmptySession verifies an empty-string session
// id, like a null one, reads no wait log and adds no warning.
func TestPlanMark_PlanTiming_DoneEmptySession(t *testing.T) {
	dir := t.TempDir()
	seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, "")
	calls := stubPhaseWaitMs(t, 45000, nil, nil)

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if len(out.Warnings) != 0 || len(*calls) != 0 {
		t.Errorf("Warnings = %q, calls = %d; want none and 0", out.Warnings, len(*calls))
	}
	rec := soleRunRow(t, dir)
	if len(rec.Phases) != 1 || rec.Phases[0].WaitMs != nil {
		t.Errorf("Phases = %+v, want one plan phase without wait_ms", rec.Phases)
	}
}

// TestPlanMark_PlanTiming_DoneWaitWarningAndHistoryFailure verifies that a
// wait warning and a failed history write are both returned, the wait warning
// first.
func TestPlanMark_PlanTiming_DoneWaitWarningAndHistoryFailure(t *testing.T) {
	dir := t.TempDir()
	seedPlanDoneRun(t, dir)
	setPlanStateSessionID(t, dir, "sess-1")
	stubPhaseWaitMs(t, 0, nil, errStubWaitLog)
	if err := os.MkdirAll(filepath.Join(historyDir(dir), "runs.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{Marker: "done"})
	if err != nil {
		t.Fatalf("planMark(done): %v", err)
	}
	if len(out.Warnings) != 2 || out.Warnings[0] != "Plan wait time not saved: history: open waits.jsonl: permission denied." ||
		!strings.HasPrefix(out.Warnings[1], "Plan timing not saved to history: ") {
		t.Errorf("Warnings = %q, want the wait warning, then the history warning", out.Warnings)
	}
}

// planRecordState is a plan run state that appendPlanRunRecord writes a row
// for, with the planTiming times given.
func planRecordState(startedAt, lastModifiedAt any) *state.State {
	return &state.State{Data: map[string]any{
		"planFilePath": "docs/plan.md",
		"sessionId":    "sess-1",
		"planTiming":   map[string]any{"startedAt": startedAt, "lastModifiedAt": lastModifiedAt, "durationMs": float64(180000)},
	}}
}

// TestAppendPlanRunRecord_WaitArms pins the wait_ms arms of the plan row: a
// window time that is not RFC 3339 and a wait log read in part.
func TestAppendPlanRunRecord_WaitArms(t *testing.T) {
	const good = "2026-12-20T10:00:00Z"
	const later = "2026-12-20T10:03:00Z"
	cases := []struct {
		name          string
		st            *state.State
		stubWarnings  []string
		wantWarnings  []string
		wantCalls     int
		wantWaitSaved bool
	}{
		{
			name:         "startedAt not RFC 3339",
			st:           planRecordState("yesterday", later),
			wantWarnings: []string{"Plan wait time not saved: planTiming.startedAt of the run state is not an RFC 3339 time (example: 2026-12-20T10:00:00Z)."},
		},
		{
			name:         "lastModifiedAt not RFC 3339",
			st:           planRecordState(good, "2026-12-20 10:03"),
			wantWarnings: []string{"Plan wait time not saved: planTiming.lastModifiedAt of the run state is not an RFC 3339 time (example: 2026-12-20T10:00:00Z)."},
		},
		{
			name:          "wait log read in part",
			st:            planRecordState(good, later),
			stubWarnings:  []string{"waits.jsonl: line 2 is not a valid record, skipped"},
			wantWarnings:  []string{"Plan wait time is partial: waits.jsonl: line 2 is not a valid record, skipped."},
			wantCalls:     1,
			wantWaitSaved: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			calls := stubPhaseWaitMs(t, 45000, tc.stubWarnings, nil)
			warnings, err := appendPlanRunRecord(dir, "main", tc.st)
			if err != nil {
				t.Fatalf("appendPlanRunRecord: %v", err)
			}
			if !slices.Equal(warnings, tc.wantWarnings) {
				t.Errorf("warnings = %q, want %q", warnings, tc.wantWarnings)
			}
			if len(*calls) != tc.wantCalls {
				t.Errorf("phaseWaitMs calls = %d, want %d", len(*calls), tc.wantCalls)
			}
			rec := soleRunRow(t, dir)
			if len(rec.Phases) != 1 || (rec.Phases[0].WaitMs != nil) != tc.wantWaitSaved {
				t.Errorf("Phases = %+v, want one plan phase, wait_ms saved %v", rec.Phases, tc.wantWaitSaved)
			}
		})
	}
}

// TestAppendPlanRunRecord_WrongTypeWritesNothing verifies a run state value of
// the wrong JSON type writes no row and returns an error that names it.
func TestAppendPlanRunRecord_WrongTypeWritesNothing(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(map[string]any)
		wantErr string
	}{
		{"planFilePath", func(d map[string]any) { d["planFilePath"] = float64(3) }, "planFilePath of the run state is not text (found number)"},
		{"planTiming", func(d map[string]any) { d["planTiming"] = []any{} }, "planTiming of the run state is not an object (found list)"},
		{"startedAt", func(d map[string]any) { d["planTiming"].(map[string]any)["startedAt"] = true }, "planTiming.startedAt of the run state is not text (found boolean)"},
		{"lastModifiedAt", func(d map[string]any) { d["planTiming"].(map[string]any)["lastModifiedAt"] = float64(1) }, "planTiming.lastModifiedAt of the run state is not text (found number)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubPhaseWaitMs(t, 45000, nil, nil)
			st := planRecordState("2026-12-20T10:00:00Z", "2026-12-20T10:03:00Z")
			tc.mutate(st.Data)
			warnings, err := appendPlanRunRecord(dir, "main", st)
			if err == nil || err.Error() != tc.wantErr || len(warnings) != 0 {
				t.Fatalf("appendPlanRunRecord = %q, %v; want no warnings and error %q", warnings, err, tc.wantErr)
			}
			runs, rerr := history.NewFileWriter(historyDir(dir)).ReadRecentRuns(10)
			if rerr != nil || len(runs) != 0 {
				t.Errorf("history runs = %v, %v; want none", runs, rerr)
			}
		})
	}
}

// TestPlanMark_PlanTiming_SecondDoneAppendsNewerRecord verifies a second
// "done" call for the same run (e.g. a revision after a rejected
// ExitPlanMode) appends a newer record rather than replacing the first, so
// readers take the latest one.
func TestPlanMark_PlanTiming_SecondDoneAppendsNewerRecord(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstModTime := startedAt.Add(time.Minute)
	if err := os.Chtimes(absPath, firstModTime, firstModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "done"}); err != nil {
		t.Fatalf("planMark(done) #1: %v", err)
	}

	// The plan is revised after a rejected ExitPlanMode: the file is edited
	// again, later than the first "done".
	if err := os.WriteFile(absPath, []byte("# plan\n\nrevised\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	secondModTime := startedAt.Add(10 * time.Minute)
	if err := os.Chtimes(absPath, secondModTime, secondModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file) #2: %v", err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "done"}); err != nil {
		t.Fatalf("planMark(done) #2: %v", err)
	}

	runs, err := history.NewFileWriter(historyDir(dir)).ReadRecentRuns(10)
	if err != nil {
		t.Fatalf("ReadRecentRuns: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("history runs = %v, want exactly 2", runs)
	}
	latest := runs[len(runs)-1]
	wantLastModified := secondModTime.UTC().Format(time.RFC3339)
	if latest.LastModifiedAt != wantLastModified {
		t.Errorf("latest record.LastModifiedAt = %q, want %q", latest.LastModifiedAt, wantLastModified)
	}
	wantDurationMs := int64(10 * time.Minute / time.Millisecond)
	if latest.DurationMs != wantDurationMs {
		t.Errorf("latest record.DurationMs = %d, want %d", latest.DurationMs, wantDurationMs)
	}
}

// TestPlanMark_PlanTiming_CheckpointBranchAlsoRefreshesTiming verifies the
// "checkpoint" marker branch also refreshes planTiming, not just the
// generic timestamp-marker branch.
func TestPlanMark_PlanTiming_CheckpointBranchAlsoRefreshesTiming(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantModTime := startedAt.Add(4 * time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}

	// Edit the file again, then mark a checkpoint — the checkpoint branch
	// must pick up the new mtime too.
	laterModTime := startedAt.Add(6 * time.Minute)
	if err := os.Chtimes(absPath, laterModTime, laterModTime); err != nil {
		t.Fatal(err)
	}
	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "checkpoint",
		Data:   map[string]any{"step": "3"},
	})
	if err != nil {
		t.Fatalf("planMark(checkpoint): %v", err)
	}
	if !out.OK {
		t.Error("planMark(checkpoint).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	timing, ok := doc["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type after checkpoint: %v", doc["planTiming"])
	}
	wantLastModified := laterModTime.UTC().Format(time.RFC3339)
	if timing["lastModifiedAt"] != wantLastModified {
		t.Errorf("planTiming.lastModifiedAt = %v, want %q", timing["lastModifiedAt"], wantLastModified)
	}
}

// readSoleStateDoc reads the single surviving plan-<slug>-*.json state file
// under root and unmarshals it, failing the test if zero or more than one
// file exists.
func readSoleStateDoc(t *testing.T, root string) map[string]any {
	t.Helper()
	files := listStateFiles(t, root)
	if len(files) != 1 {
		t.Fatalf("state files = %v, want exactly 1", files)
	}
	raw, err := os.ReadFile(filepath.Join(root, paths.DataDir, paths.RunsSubdir, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// TestPlanPrepare_CreationIntent_FirstCallThenResolveTemplate verifies the
// first plan_prepare call writes creationIntent {userPrompt, timestamp}
// only, and a following resolveTemplate:true call reuses the same run (same
// runId, one state file) and adds scope, routing and flags.
func TestPlanPrepare_CreationIntent_FirstCallThenResolveTemplate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	const prompt = "fix the login bug"
	first, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, UserPrompt: prompt})
	if err != nil {
		t.Fatalf("planPrepareCore (first call): %v", err)
	}
	if first.RunID == "" {
		t.Fatal("RunID empty after first call")
	}
	// Literal text, not the constant: the test fails when the runId
	// instruction is removed from the hint.
	const wantFirstNext = "Print the context detection summary. Then run the gate check and complexity routing, and call plan_prepare again with resolveTemplate:true, the same userPrompt and the runId of this result. Follow style.writingGuide for every narrative section."
	if first.Next != wantFirstNext {
		t.Errorf("Next = %q, want %q", first.Next, wantFirstNext)
	}
	doc := readSoleStateDoc(t, dir)
	firstIntent, ok := doc["creationIntent"].(map[string]any)
	if !ok {
		t.Fatalf("creationIntent missing after first call: %v", doc)
	}
	if got := planTestKeys(firstIntent); !reflect.DeepEqual(got, []string{"timestamp", "userPrompt"}) {
		t.Errorf("first-call creationIntent keys = %v, want [timestamp userPrompt]", got)
	}
	if firstIntent["userPrompt"] != prompt {
		t.Errorf("first-call creationIntent.userPrompt = %v, want %q", firstIntent["userPrompt"], prompt)
	}
	integrity, _ := doc["planIntegrity"].(map[string]any)
	if _, ok := integrity["skillInvoked"]; !ok {
		t.Fatalf("planIntegrity.skillInvoked missing after first call: %v", doc)
	}

	second, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{
		SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: prompt, FileCount: 2,
	})
	if err != nil {
		t.Fatalf("planPrepareCore (resolveTemplate call): %v", err)
	}
	if second.RunID != first.RunID {
		t.Errorf("resolveTemplate RunID = %q, want %q (same run)", second.RunID, first.RunID)
	}
	const wantTmplNext = "Write template.headerMarkdown + template.skeletonMarkdown to the plan file, then call plan_mark with marker \"plan-file\", the plan path and runId. Pass runId on every later plan_mark call. Follow style.writingGuide for every narrative section."
	if second.Next != wantTmplNext {
		t.Errorf("Next = %q, want %q", second.Next, wantTmplNext)
	}

	doc = readSoleStateDoc(t, dir) // still exactly one file
	integrity, _ = doc["planIntegrity"].(map[string]any)
	if _, ok := integrity["skillInvoked"]; !ok {
		t.Errorf("planIntegrity.skillInvoked missing after resolveTemplate call: %v", doc)
	}

	intent, ok := doc["creationIntent"].(map[string]any)
	if !ok {
		t.Fatalf("creationIntent missing or wrong type after resolveTemplate call: %v", doc["creationIntent"])
	}
	if intent["userPrompt"] != prompt {
		t.Errorf("creationIntent.userPrompt = %v, want %q", intent["userPrompt"], prompt)
	}
	if intent["scope"] != "lightweight" {
		t.Errorf("creationIntent.scope = %v, want %q (2 files -> lightweight routing)", intent["scope"], "lightweight")
	}
	if s, ok := intent["routing"].(string); !ok || s == "" {
		t.Errorf("creationIntent.routing = %v, want a non-empty string", intent["routing"])
	}
	if s, ok := intent["timestamp"].(string); !ok || s == "" {
		t.Errorf("creationIntent.timestamp = %v, want a non-empty string", intent["timestamp"])
	}
	flags, ok := intent["flags"].(map[string]any)
	if !ok {
		t.Fatalf("creationIntent.flags missing: %v", intent)
	}
	wantFlags := map[string]any{
		"fromOpenspec": "", "fromOpenspecDirect": false, "openspecStage": false,
		"lightweight": false, "fileCount": float64(2),
	}
	if !reflect.DeepEqual(flags, wantFlags) {
		t.Errorf("creationIntent.flags = %v, want %v", flags, wantFlags)
	}
}

// ---------------------------------------------------------------------------
// plan_prepare run selection, resume mode, guardrails file
// ---------------------------------------------------------------------------

func planTestKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func planTestRunsDir(root string) string {
	return filepath.Join(root, paths.DataDir, paths.RunsSubdir)
}

// planTestSeedRun writes a plan state file <runID>.json with data, and an
// evidence directory holding one file.
func planTestSeedRun(t *testing.T, root, runID string, data map[string]any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(planTestRunsDir(root), runID+".json"), string(raw))
	writeFile(t, filepath.Join(planTestRunsDir(root), runID+".evidence", "note.md"), "old evidence")
}

func planTestActiveData() map[string]any {
	return map[string]any{"planIntegrity": map[string]any{"skillInvoked": "2020-01-01T00:00:00Z"}}
}

func planTestGitRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	if branch != "main" {
		runGit(t, dir, "checkout", "-b", branch)
	}
	return dir
}

// planTestTemplateRepo is planTestGitRepo on main with a project plan
// template, so template resolution does not depend on the shipped default.
func planTestTemplateRepo(t *testing.T) string {
	t.Helper()
	dir := planTestGitRepo(t, "main")
	writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)
	return dir
}

// planTestAgeRun sets the file time of the state file of runID to now minus
// age, so the keep rule for a live plan run (state.PlanRunLiveWindow) reads it.
func planTestAgeRun(t *testing.T, root, runID string, age time.Duration) {
	t.Helper()
	setStateFileMtime(t, filepath.Join(planTestRunsDir(root), runID+".json"), age)
}

// TestPlanPrepare_FirstCallKeepsLiveRun verifies a first call keeps an older
// run on the branch that was written inside state.PlanRunLiveWindow, with its
// state file and .evidence/ directory.
func TestPlanPrepare_FirstCallKeepsLiveRun(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	const liveRun = "plan-main-20200101T000000Z"
	planTestSeedRun(t, dir, liveRun, planTestActiveData())
	planTestAgeRun(t, dir, liveRun, state.PlanRunLiveWindow-time.Hour)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID == "" || out.RunID == liveRun {
		t.Fatalf("RunID = %q, want a new run ID", out.RunID)
	}
	if _, err := os.Stat(filepath.Join(planTestRunsDir(dir), liveRun+".evidence")); err != nil {
		t.Errorf("live evidence dir removed (stat err = %v)", err)
	}
	want := []string{liveRun + ".json", out.RunID + ".json"}
	if files := listStateFiles(t, dir); !reflect.DeepEqual(files, want) {
		t.Errorf("state files = %v, want %v", files, want)
	}
}

// TestPlanPrepare_FirstCallStartsNewRunAndPrunesOld verifies a first call
// with an older run on the branch returns a new runId, and removes the
// older run's state file and .evidence/ directory when that run is past
// state.PlanRunLiveWindow.
func TestPlanPrepare_FirstCallStartsNewRunAndPrunesOld(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	const oldRun = "plan-main-20200101T000000Z"
	planTestSeedRun(t, dir, oldRun, planTestActiveData())
	planTestAgeRun(t, dir, oldRun, state.PlanRunLiveWindow+time.Hour)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID == "" || out.RunID == oldRun {
		t.Fatalf("RunID = %q, want a new run ID", out.RunID)
	}
	if _, err := os.Stat(filepath.Join(planTestRunsDir(dir), oldRun+".evidence")); !os.IsNotExist(err) {
		t.Errorf("old evidence dir still exists (stat err = %v)", err)
	}
	if files := listStateFiles(t, dir); !reflect.DeepEqual(files, []string{out.RunID + ".json"}) {
		t.Errorf("state files = %v, want only %s.json", files, out.RunID)
	}
	if _, err := os.Stat(out.GuardrailsFile); err != nil {
		t.Errorf("guardrails file not written: %v", err)
	}
}

// TestPlanPrepare_ResolveTemplateWithoutRunCreatesRun verifies a
// resolveTemplate:true call with no active run creates the run itself.
func TestPlanPrepare_ResolveTemplateWithoutRunCreatesRun(t *testing.T) {
	dir := planTestGitRepo(t, "main")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: "p", FileCount: 12})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID == "" {
		t.Fatal("RunID empty")
	}
	doc := readSoleStateDoc(t, dir)
	integrity, _ := doc["planIntegrity"].(map[string]any)
	if _, ok := integrity["skillInvoked"]; !ok {
		t.Errorf("planIntegrity.skillInvoked missing: %v", doc)
	}
	intent, _ := doc["creationIntent"].(map[string]any)
	if _, ok := intent["flags"]; !ok {
		t.Errorf("creationIntent.flags missing: %v", doc)
	}
	want := filepath.Join(planTestRunsDir(dir), out.RunID+".evidence", "guardrails.md")
	if out.GuardrailsFile != want {
		t.Errorf("GuardrailsFile = %q, want %q", out.GuardrailsFile, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("guardrails.md missing: %v", err)
	}
}

// TestPlanPrepare_StyleGuideFile verifies plan_prepare writes
// <runId>.evidence/style-guide.md with the same text as style.writingGuide,
// and StyleGuideFile holds its path.
func TestPlanPrepare_StyleGuideFile(t *testing.T) {
	dir := planTestGitRepo(t, "main")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	want := filepath.Join(planTestRunsDir(dir), out.RunID+".evidence", "style-guide.md")
	if out.StyleGuideFile != want {
		t.Errorf("StyleGuideFile = %q, want %q", out.StyleGuideFile, want)
	}
	got, err := os.ReadFile(out.StyleGuideFile)
	if err != nil {
		t.Fatalf("style-guide.md missing: %v", err)
	}
	if out.Style.WritingGuide == "" {
		t.Fatal("Style.WritingGuide empty")
	}
	if string(got) != out.Style.WritingGuide {
		t.Errorf("style-guide.md content = %q, want %q (style.writingGuide)", got, out.Style.WritingGuide)
	}
}

// TestPlanPrepare_ExactSlugRunSelection verifies that on branch feat an
// active plan-feat-x-* run is reused by neither resolveTemplate nor resume.
func TestPlanPrepare_ExactSlugRunSelection(t *testing.T) {
	dir := planTestGitRepo(t, "feat")
	const other = "plan-feat-x-20200101T000000Z"
	planTestSeedRun(t, dir, other, planTestActiveData())

	_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true})
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("resume err = %T %v, want *mcpserver.DomainError", err, err)
	}

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID == other || !strings.HasPrefix(out.RunID, "plan-feat-2") {
		t.Errorf("RunID = %q, want a new plan-feat-<ts> run", out.RunID)
	}
	if _, err := os.Stat(filepath.Join(planTestRunsDir(dir), other+".json")); err != nil {
		t.Errorf("other branch's run was touched: %v", err)
	}
}

// TestPlanPrepare_ResumeReusesActiveRun verifies resume:true reuses the
// active run without a state write, applies the saved userPrompt and flags
// over the input, skips the explore pack, and returns the resume next text.
func TestPlanPrepare_ResumeReusesActiveRun(t *testing.T) {
	dir := planTestTemplateRepo(t)
	const prompt = "saved prompt"

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, UserPrompt: prompt}); err != nil {
		t.Fatal(err)
	}
	prev, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: prompt, FileCount: 12, OpenspecStage: true})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(planTestRunsDir(dir), prev.RunID+".json")
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	in := PlanPrepareIn{SkipConfigCheck: true, Resume: true, UserPrompt: "different", FileCount: 1, Lightweight: true}
	out, err := runPlanPrepare(t, dir, dir, in)
	if err != nil {
		t.Fatalf("planPrepareCore (resume): %v", err)
	}
	if out.RunID != prev.RunID {
		t.Errorf("RunID = %q, want %q", out.RunID, prev.RunID)
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("state file changed on resume:\nbefore=%s\nafter=%s", before, after)
	}
	if out.Template == nil {
		t.Fatal("Template nil on resume")
	}
	if out.Template.Routing.FileCount != 12 || out.Template.PipelineMode != "full" {
		t.Errorf("routing = %+v, want saved fileCount 12 / full", out.Template.Routing)
	}
	wantNext := planPrepareResumeNext(prev.RunID)
	if out.Next != wantNext || out.Template.Next != wantNext {
		t.Errorf("Next = %q, Template.Next = %q, want %q", out.Next, out.Template.Next, wantNext)
	}
	if out.ExplorePack != (ExplorePack{}) {
		t.Errorf("ExplorePack = %+v, want zero value", out.ExplorePack)
	}

	_, eff, err := selectPlanRun(dir, dir, in)
	if err != nil {
		t.Fatal(err)
	}
	if eff.UserPrompt != prompt || eff.FileCount != 12 || eff.Lightweight || !eff.ResolveTemplate || !eff.OpenspecStage {
		t.Errorf("effective input = %+v, want saved prompt/flags, resolveTemplate, and openspecStage restored", eff)
	}
}

// TestPlanPrepare_ResumeWithoutCreationIntentUsesInput verifies resume on
// an active run with no creationIntent keeps the input values.
func TestPlanPrepare_ResumeWithoutCreationIntentUsesInput(t *testing.T) {
	dir := planTestTemplateRepo(t)
	planTestSeedRun(t, dir, "plan-main-20200101T000000Z", planTestActiveData())

	in := PlanPrepareIn{SkipConfigCheck: true, Resume: true, UserPrompt: "input prompt", FileCount: 12}
	out, err := runPlanPrepare(t, dir, dir, in)
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID != "plan-main-20200101T000000Z" {
		t.Errorf("RunID = %q", out.RunID)
	}
	if out.Template == nil || out.Template.Routing.FileCount != 12 {
		t.Errorf("Template = %+v, want input fileCount 12", out.Template)
	}
	_, eff, err := selectPlanRun(dir, dir, in)
	if err != nil {
		t.Fatal(err)
	}
	if eff.UserPrompt != "input prompt" {
		t.Errorf("UserPrompt = %q, want input value", eff.UserPrompt)
	}
}

// TestPlanPrepare_ResumeImpliesResolveTemplate verifies resume:true alone
// returns the same template fields as resume:true, resolveTemplate:true.
func TestPlanPrepare_ResumeImpliesResolveTemplate(t *testing.T) {
	dir := planTestTemplateRepo(t)
	planTestSeedRun(t, dir, "plan-main-20200101T000000Z", planTestActiveData())

	a, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true, FileCount: 5})
	if err != nil {
		t.Fatal(err)
	}
	b, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true, ResolveTemplate: true, FileCount: 5})
	if err != nil {
		t.Fatal(err)
	}
	if a.Template == nil || !reflect.DeepEqual(a.Template, b.Template) {
		t.Errorf("templates differ:\nresume=%+v\nresume+resolveTemplate=%+v", a.Template, b.Template)
	}
}

// TestPlanPrepare_ResumeNoActiveRun verifies resume:true fails with a
// DomainError when there is no run, or the latest run is done or stopped.
func TestPlanPrepare_ResumeNoActiveRun(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"no run": func(t *testing.T, dir string) {},
		"done run": func(t *testing.T, dir string) {
			planTestSeedRun(t, dir, "plan-main-20200101T000000Z", map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "x", "done": "y"},
			})
		},
		"stopped run": func(t *testing.T, dir string) {
			planTestSeedRun(t, dir, "plan-main-20200101T000000Z", map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "x", "stopped": "y"},
			})
		},
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			dir := planTestGitRepo(t, "main")
			seed(t, dir)
			_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true})
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
			}
			if de.Msg != "no active plan run on branch main" {
				t.Errorf("Msg = %q", de.Msg)
			}
			if de.Suggestion != "call plan_prepare without resume to start a new plan run" {
				t.Errorf("Suggestion = %q", de.Suggestion)
			}
		})
	}
}

// TestPlanPrepareDoneRunNotResumed verifies plan_prepare({resolveTemplate:
// true}) does not resume a "done" run: state.ActivePlanRun excludes any run
// whose planIntegrity.done is set, so selectPlanRun's "no active run" branch
// fires and a fresh run replaces it — mirroring
// TestPlanPrepare_ResumeNoActiveRun's done-run case, but for the plain
// resolveTemplate:true path (no resume, so it must not error).
func TestPlanPrepareDoneRunNotResumed(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	const doneRun = "plan-main-20200101T000000Z"
	planTestSeedRun(t, dir, doneRun, map[string]any{
		"planIntegrity":  map[string]any{"skillInvoked": "2020-01-01T00:00:00Z", "done": "2020-01-01T01:00:00Z"},
		"creationIntent": map[string]any{"userPrompt": "first run"},
	})

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: "second run"})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID == "" || out.RunID == doneRun {
		t.Fatalf("RunID = %q, want a new run ID distinct from the done run %q", out.RunID, doneRun)
	}

	// The done run's state file is now kept (Task 6: done plan runs survive
	// a re-plan, for the ship report), so both files exist: the done run and
	// the new one. Read the new run's own file by its RunID rather than
	// assuming sole survival.
	if files := listStateFiles(t, dir); len(files) != 2 {
		t.Fatalf("state files = %v, want exactly 2 (kept done run + new run)", files)
	}
	raw, err := os.ReadFile(filepath.Join(planTestRunsDir(dir), out.RunID+".json"))
	if err != nil {
		t.Fatalf("read new run's state file: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal new run's state file: %v", err)
	}
	integrity, _ := doc["planIntegrity"].(map[string]any)
	if _, hasDone := integrity["done"]; hasDone {
		t.Error("surviving run's planIntegrity already has \"done\" — the done run was resumed instead of starting a new one")
	}
	intent, _ := doc["creationIntent"].(map[string]any)
	if intent["userPrompt"] != "second run" {
		t.Errorf("creationIntent.userPrompt = %v, want %q (a resumed run would keep the done run's prompt)", intent["userPrompt"], "second run")
	}
}

// Two live plan runs of one branch, as two plan sessions leave them: run A
// is older, run B is the newest run of the branch.
const (
	planTestRunA = "plan-main-20260101T000000Z"
	planTestRunB = "plan-main-20260102T000000Z"
)

// planTestReadRun returns the raw bytes of the state file of runID under root.
func planTestReadRun(t *testing.T, root, runID string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(planTestRunsDir(root), runID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestPlanMark_RunIDTargetsOwnRun verifies a checkpoint with run A's ID
// changes run A and leaves the newer run B as it was.
func TestPlanMark_RunIDTargetsOwnRun(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	planTestSeedRun(t, dir, planTestRunA, planTestActiveData())
	planTestSeedRun(t, dir, planTestRunB, planTestActiveData())
	beforeB := planTestReadRun(t, dir, planTestRunB)

	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "checkpoint",
		RunID:  planTestRunA,
		Data:   map[string]any{"step": "3", "iteration": float64(1)},
	})
	if err != nil {
		t.Fatalf("planMark(checkpoint, runId A): %v", err)
	}
	if got := filepath.Base(out.Path); got != planTestRunA+".json" {
		t.Errorf("planMark wrote %q, want %q", got, planTestRunA+".json")
	}
	var docA map[string]any
	if err := json.Unmarshal(planTestReadRun(t, dir, planTestRunA), &docA); err != nil {
		t.Fatal(err)
	}
	if _, ok := docA["checkpoint"]; !ok {
		t.Errorf("run A has no checkpoint: %v", docA)
	}
	if afterB := planTestReadRun(t, dir, planTestRunB); string(afterB) != string(beforeB) {
		t.Errorf("run B changed:\nbefore=%s\nafter=%s", beforeB, afterB)
	}
}

// TestPlanPrepare_ResumeByRunID verifies resume and resolveTemplate calls
// with run A's ID reuse run A, not the newer run B, and that both calls with
// the ID of a done run fail without starting a new run.
func TestPlanPrepare_ResumeByRunID(t *testing.T) {
	dir := planTestTemplateRepo(t)
	planTestSeedRun(t, dir, planTestRunA, planTestActiveData())
	planTestSeedRun(t, dir, planTestRunB, planTestActiveData())
	beforeB := planTestReadRun(t, dir, planTestRunB)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true, RunID: planTestRunA})
	if err != nil {
		t.Fatalf("resume with runId A: %v", err)
	}
	if out.RunID != planTestRunA {
		t.Errorf("resume RunID = %q, want %q", out.RunID, planTestRunA)
	}
	if want := planPrepareResumeNext(planTestRunA); out.Next != want {
		t.Errorf("resume Next = %q, want %q", out.Next, want)
	}

	out, err = runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: "session A", RunID: planTestRunA})
	if err != nil {
		t.Fatalf("resolveTemplate with runId A: %v", err)
	}
	if out.RunID != planTestRunA {
		t.Errorf("resolveTemplate RunID = %q, want %q", out.RunID, planTestRunA)
	}
	var docA map[string]any
	if err := json.Unmarshal(planTestReadRun(t, dir, planTestRunA), &docA); err != nil {
		t.Fatal(err)
	}
	if intent, _ := docA["creationIntent"].(map[string]any); intent["userPrompt"] != "session A" {
		t.Errorf("run A creationIntent = %v, want userPrompt %q", docA["creationIntent"], "session A")
	}
	if afterB := planTestReadRun(t, dir, planTestRunB); string(afterB) != string(beforeB) {
		t.Errorf("run B changed:\nbefore=%s\nafter=%s", beforeB, afterB)
	}

	const doneRun = "plan-main-20260103T000000Z"
	planTestSeedRun(t, dir, doneRun, map[string]any{
		"planIntegrity": map[string]any{"skillInvoked": "x", "done": "y"},
	})
	filesBefore := listStateFiles(t, dir)
	for name, in := range map[string]PlanPrepareIn{
		"resume":          {SkipConfigCheck: true, Resume: true, RunID: doneRun},
		"resolveTemplate": {SkipConfigCheck: true, ResolveTemplate: true, RunID: doneRun},
	} {
		_, err := runPlanPrepare(t, dir, dir, in)
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("%s with done runId: err = %T %v, want *mcpserver.DomainError", name, err, err)
		}
		if want := "plan run " + doneRun + " is done"; de.Msg != want {
			t.Errorf("%s Msg = %q, want %q", name, de.Msg, want)
		}
		if de.Suggestion != "Start a new plan: call plan_prepare with no runId, no resume and no resolveTemplate." {
			t.Errorf("%s Suggestion = %q", name, de.Suggestion)
		}
	}
	if filesAfter := listStateFiles(t, dir); !reflect.DeepEqual(filesAfter, filesBefore) {
		t.Errorf("state files = %v, want %v (no new run for a done runId)", filesAfter, filesBefore)
	}
}

// TestPlanPrepare_RunIDNotActiveRefused verifies resume and resolveTemplate
// calls with the runId of a run that has no usable skillInvoked marker
// return the "has no skillInvoked marker" DomainError and leave the run
// file byte-for-byte unchanged.
func TestPlanPrepare_RunIDNotActiveRefused(t *testing.T) {
	const runID = "plan-main-20260104T000000Z"
	shapes := map[string]map[string]any{
		"wrong-type planIntegrity":           {"planIntegrity": "not an object"},
		"planIntegrity without skillInvoked": {"planIntegrity": map[string]any{"plan-file": "x"}},
	}
	for shape, data := range shapes {
		for mode, in := range map[string]PlanPrepareIn{
			"resume":          {SkipConfigCheck: true, Resume: true, RunID: runID},
			"resolveTemplate": {SkipConfigCheck: true, ResolveTemplate: true, RunID: runID},
		} {
			t.Run(shape+"/"+mode, func(t *testing.T) {
				dir := planTestTemplateRepo(t)
				planTestSeedRun(t, dir, runID, data)
				before := planTestReadRun(t, dir, runID)

				_, err := runPlanPrepare(t, dir, dir, in)
				var de *mcpserver.DomainError
				if !errors.As(err, &de) {
					t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
				}
				if want := "plan run " + runID + " has no skillInvoked marker"; de.Msg != want {
					t.Errorf("Msg = %q, want %q", de.Msg, want)
				}
				if de.Suggestion != "Start a new plan: call plan_prepare with no runId, no resume and no resolveTemplate." {
					t.Errorf("Suggestion = %q", de.Suggestion)
				}
				if after := planTestReadRun(t, dir, runID); string(after) != string(before) {
					t.Errorf("run file changed:\nbefore=%s\nafter=%s", before, after)
				}
				if files := listStateFiles(t, dir); len(files) != 1 {
					t.Errorf("state files = %v, want only the seeded run (no new run)", files)
				}
			})
		}
	}
}

// TestPlanMark_EchoesRunID verifies plan_mark returns the run ID it wrote
// to, with runId and when the lookup falls back to the newest run.
func TestPlanMark_EchoesRunID(t *testing.T) {
	dir := planTestTemplateRepo(t)
	planTestSeedRun(t, dir, planTestRunA, planTestActiveData())
	planTestSeedRun(t, dir, planTestRunB, planTestActiveData())
	const newest = planTestRunB // the later filename timestamp

	for name, tc := range map[string]struct{ runID, want string }{
		"runId set":     {runID: planTestRunA, want: planTestRunA},
		"runId omitted": {runID: "", want: newest},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := planMark(dir, dir, PlanMarkIn{Marker: "critiqueRan", RunID: tc.runID})
			if err != nil {
				t.Fatalf("planMark: %v", err)
			}
			if out.RunID != tc.want {
				t.Errorf("RunID = %q, want %q", out.RunID, tc.want)
			}
		})
	}
}

// TestPlanPrepare_RunIDDoneWithoutSkillInvoked verifies a run with the done
// marker and no skillInvoked marker gives "is done", not "has no
// skillInvoked marker": the done check comes first.
func TestPlanPrepare_RunIDDoneWithoutSkillInvoked(t *testing.T) {
	const runID = "plan-main-20260105T000000Z"
	for mode, in := range map[string]PlanPrepareIn{
		"resume":          {SkipConfigCheck: true, Resume: true, RunID: runID},
		"resolveTemplate": {SkipConfigCheck: true, ResolveTemplate: true, RunID: runID},
	} {
		t.Run(mode, func(t *testing.T) {
			dir := planTestTemplateRepo(t)
			planTestSeedRun(t, dir, runID, map[string]any{
				"planIntegrity": map[string]any{"done": "y"},
			})
			before := planTestReadRun(t, dir, runID)

			_, err := runPlanPrepare(t, dir, dir, in)
			if got, want := planTestErrResult(err), "domain: plan run "+runID+" is done"; got != want {
				t.Fatalf("result = %q, want %q", got, want)
			}
			if after := planTestReadRun(t, dir, runID); string(after) != string(before) {
				t.Errorf("run file changed:\nbefore=%s\nafter=%s", before, after)
			}
		})
	}
}

// TestPlanPrepare_NoBranchNextNamesNoRunID verifies that a call outside git
// (no branch, so no run) returns no runId and a Next that does not ask for
// one.
func TestPlanPrepare_NoBranchNextNamesNoRunID(t *testing.T) {
	for name, tc := range map[string]struct {
		in   PlanPrepareIn
		want string
	}{
		"first call": {
			in:   PlanPrepareIn{SkipConfigCheck: true},
			want: "Print the context detection summary. Then run the gate check and complexity routing, and call plan_prepare again with resolveTemplate:true and the same userPrompt. No plan run is tracked outside a git branch, so this result has no runId. Follow style.writingGuide for every narrative section.",
		},
		"resolveTemplate": {
			in:   PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true},
			want: "Write template.headerMarkdown + template.skeletonMarkdown to the plan file. No plan run is tracked outside a git branch, so this result has no runId and plan_mark cannot record markers. Follow style.writingGuide for every narrative section.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir() // not a git repository: no branch
			out, err := runPlanPrepare(t, dir, dir, tc.in)
			if err != nil {
				t.Fatalf("planPrepareCore: %v", err)
			}
			if out.RunID != "" {
				t.Errorf("RunID = %q, want empty", out.RunID)
			}
			if out.Next != tc.want {
				t.Errorf("Next = %q, want %q", out.Next, tc.want)
			}
		})
	}
}

// TestPlanPrepare_FirstCallIgnoresRunID verifies a first call (no resume,
// no resolveTemplate) with a runId starts a new run with no error.
func TestPlanPrepare_FirstCallIgnoresRunID(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	const missing = "plan-main-20200101T000000Z"
	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, RunID: missing})
	if err != nil {
		t.Fatalf("first call with runId: %v", err)
	}
	if out.RunID == "" || out.RunID == missing {
		t.Errorf("RunID = %q, want a new run", out.RunID)
	}
	if _, err := os.Stat(filepath.Join(planTestRunsDir(dir), out.RunID+".json")); err != nil {
		t.Errorf("new run state file missing: %v", err)
	}
}

// planTestErrResult classifies err as "ok", "domain: <msg>" or
// "infra: <msg>", so the parity test compares tools on one string.
func planTestErrResult(err error) string {
	var de *mcpserver.DomainError
	var ie *mcpserver.InfraError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &de):
		return "domain: " + de.Msg
	case errors.As(err, &ie):
		return "infra: " + ie.Msg
	default:
		return fmt.Sprintf("other %T: %v", err, err)
	}
}

// planTestErrSuggestion returns the Suggestion of a DomainError or
// InfraError, and "" for any other value.
func planTestErrSuggestion(err error) string {
	var de *mcpserver.DomainError
	var ie *mcpserver.InfraError
	switch {
	case errors.As(err, &de):
		return de.Suggestion
	case errors.As(err, &ie):
		return ie.Suggestion
	default:
		return ""
	}
}

// planTestWantSuggestion maps a planTestErrResult value of the planRunByID
// lookups to the literal Suggestion text that goes with it. The texts are
// literal, not the constants, so a changed Suggestion fails the test.
func planTestWantSuggestion(result string) string {
	switch {
	case result == "ok":
		return ""
	case strings.HasSuffix(result, " not found"):
		return `Pass the runId that plan_prepare returned in this session. After a compaction, use the runId of the "Resume with:" line. If that run no longer exists, call plan_prepare with no runId, no resume and no resolveTemplate to start a new run.`
	case strings.HasSuffix(result, " state read failed"):
		return "the plan state file is unreadable or corrupt: fix its permissions or delete it, then call plan_prepare again"
	case strings.HasSuffix(result, " is done"):
		return "Start a new plan: call plan_prepare with no runId, no resume and no resolveTemplate."
	default:
		return "unexpected result " + result
	}
}

// TestPlanRunByID_SameResultForEveryTool verifies plan_mark, plan_prepare
// (resume) and plan_support evidence_get give the same result class and
// message for each runId input state (planRunByID is their one lookup).
func TestPlanRunByID_SameResultForEveryTool(t *testing.T) {
	const runID = "plan-main-20261026T084445Z"
	const notFound = "domain: plan run %s not found"
	const readFailed = "infra: plan run %s state read failed"
	runFile := func(dir string) string { return filepath.Join(planTestRunsDir(dir), runID+".json") }

	cases := []struct {
		name    string
		runID   string
		seed    func(t *testing.T, dir string)
		want    string // plan_mark and evidence_get
		wantPre string // plan_prepare; "" means want
	}{
		{name: "no file", runID: runID, seed: func(*testing.T, string) {}, want: fmt.Sprintf(notFound, runID)},
		{name: "ship run ID", runID: "ship-main-20261026T084445Z", seed: func(*testing.T, string) {}, want: fmt.Sprintf(notFound, "ship-main-20261026T084445Z")},
		{name: "path traversal", runID: "../" + runID, seed: func(*testing.T, string) {}, want: fmt.Sprintf(notFound, "../"+runID)},
		{name: "bad JSON", runID: runID, seed: func(t *testing.T, dir string) {
			writeFile(t, runFile(dir), "{not json")
		}, want: fmt.Sprintf(readFailed, runID)},
		{name: "directory at file path", runID: runID, seed: func(t *testing.T, dir string) {
			if err := os.MkdirAll(runFile(dir), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: fmt.Sprintf(readFailed, runID)},
		{name: "symlink to valid run", runID: runID, seed: func(t *testing.T, dir string) {
			planTestSeedRun(t, dir, planTestRunA, planTestActiveData())
			if err := os.Symlink(filepath.Join(planTestRunsDir(dir), planTestRunA+".json"), runFile(dir)); err != nil {
				t.Fatal(err)
			}
		}, want: "ok"},
		{name: "9 MiB run file", runID: runID, seed: func(t *testing.T, dir string) {
			data := planTestActiveData()
			data["padding"] = strings.Repeat("x", 9<<20)
			planTestSeedRun(t, dir, runID, data)
		}, want: "ok"},
		{name: "done run", runID: runID, seed: func(t *testing.T, dir string) {
			planTestSeedRun(t, dir, runID, map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "x", "done": "y"},
			})
		}, want: "ok", wantPre: fmt.Sprintf("domain: plan run %s is done", runID)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := planTestTemplateRepo(t)
			if err := os.MkdirAll(planTestRunsDir(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			tc.seed(t, dir)
			wantPre := tc.wantPre
			if wantPre == "" {
				wantPre = tc.want
			}

			// evidence_get and plan_prepare (resume) do not write the run;
			// plan_mark runs last because it does.
			_, err := planSupportCore(dir, dir, PlanSupportIn{Action: "evidence_get", RunID: tc.runID, IDs: []string{"F-none"}})
			if got := planTestErrResult(err); got != tc.want {
				t.Errorf("evidence_get = %q, want %q", got, tc.want)
			}
			if got, want := planTestErrSuggestion(err), planTestWantSuggestion(tc.want); got != want {
				t.Errorf("evidence_get Suggestion = %q, want %q", got, want)
			}
			_, err = runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true, RunID: tc.runID})
			if got := planTestErrResult(err); got != wantPre {
				t.Errorf("plan_prepare(resume) = %q, want %q", got, wantPre)
			}
			if got, want := planTestErrSuggestion(err), planTestWantSuggestion(wantPre); got != want {
				t.Errorf("plan_prepare(resume) Suggestion = %q, want %q", got, want)
			}
			_, err = planMark(dir, dir, PlanMarkIn{Marker: "critiqueRan", RunID: tc.runID})
			if got := planTestErrResult(err); got != tc.want {
				t.Errorf("plan_mark = %q, want %q", got, tc.want)
			}
			if got, want := planTestErrSuggestion(err), planTestWantSuggestion(tc.want); got != want {
				t.Errorf("plan_mark Suggestion = %q, want %q", got, want)
			}
		})
	}
}

// TestPlanPrepare_GuardrailsFileFormat verifies guardrails.md for configured
// guardrails (multi-line description, a line starting with #) and for none.
func TestPlanPrepare_GuardrailsFileFormat(t *testing.T) {
	t.Run("configured", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
			"[plan.guardrails.no-new-deps]\n"+
			"severity = \"error\"\n"+
			"description = \"Ask before adding a third-party dependency.\"\n"+
			"\n"+
			"[plan.guardrails.prefer-existing-helpers]\n"+
			"severity = \"warning\"\n"+
			"description = \"Reuse helpers in internal/fsx and internal/state\\nbefore adding new ones.\\n# not a heading\"\n")

		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(out.GuardrailsFile)
		if err != nil {
			t.Fatal(err)
		}
		want := "# Active plan guardrails (2)\n\n" +
			"## no-new-deps (error)\n" +
			"> Ask before adding a third-party dependency.\n\n" +
			"## prefer-existing-helpers (warning)\n" +
			"> Reuse helpers in internal/fsx and internal/state\n" +
			"> before adding new ones.\n" +
			"> # not a heading\n"
		if string(got) != want {
			t.Errorf("guardrails.md =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("array of tables form", func(t *testing.T) {
		// [[plan.guardrails]] passes validate, so plan_prepare must read it
		// too. Each entry carries its own id; file order is kept.
		dir := planTestGitRepo(t, "main")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
			"[[plan.guardrails]]\n"+
			"id = \"prefer-existing-helpers\"\n"+
			"severity = \"warning\"\n"+
			"description = \"Reuse existing helpers.\"\n"+
			"\n"+
			"[[plan.guardrails]]\n"+
			"id = \"no-new-deps\"\n"+
			"severity = \"error\"\n"+
			"description = \"Ask before adding a third-party dependency.\"\n")

		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(out.GuardrailsFile)
		if err != nil {
			t.Fatal(err)
		}
		want := "# Active plan guardrails (2)\n\n" +
			"## prefer-existing-helpers (warning)\n" +
			"> Reuse existing helpers.\n\n" +
			"## no-new-deps (error)\n" +
			"> Ask before adding a third-party dependency.\n"
		if string(got) != want {
			t.Errorf("guardrails.md =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("empty", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(out.GuardrailsFile)
		if err != nil {
			t.Fatal(err)
		}
		if want := "# Active plan guardrails (0)\n\nNo plan guardrails configured.\n"; string(got) != want {
			t.Errorf("guardrails.md = %q, want %q", got, want)
		}
	})
	t.Run("newlines in id and severity", func(t *testing.T) {
		got := renderGuardrailsMarkdown([]map[string]any{{"id": "a\nb", "severity": "err\r\nor", "description": "d"}})
		if want := "# Active plan guardrails (1)\n\n## a b (err or)\n> d\n"; got != want {
			t.Errorf("render = %q, want %q", got, want)
		}
	})
}

// TestPlanPrepare_GuardrailCounts verifies plan_prepare stores the
// guardrailCounts key in the plan state file: counts by severity (a missing
// severity counts as error), zeros for no guardrails, no key when the config
// read fails, and no write at all on a resume call.
func TestPlanPrepare_GuardrailCounts(t *testing.T) {
	counts := func(t *testing.T, root string) (map[string]any, bool) {
		t.Helper()
		doc := readSoleStateDoc(t, root)
		v, ok := doc["guardrailCounts"]
		if !ok {
			return nil, false
		}
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("guardrailCounts = %T %v, want object", v, v)
		}
		return m, true
	}
	want := func(total, errCount, warn int) map[string]any {
		return map[string]any{"total": float64(total), "error": float64(errCount), "warning": float64(warn)}
	}

	t.Run("counts by severity, missing severity is error", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), ""+
			"[[plan.guardrails]]\n"+
			"id = \"no-new-deps\"\n"+
			"severity = \"error\"\n"+
			"description = \"Ask before adding a dependency.\"\n"+
			"\n"+
			"[[plan.guardrails]]\n"+
			"id = \"prefer-helpers\"\n"+
			"severity = \"warning\"\n"+
			"description = \"Reuse helpers.\"\n"+
			"\n"+
			"[[plan.guardrails]]\n"+
			"id = \"no-severity\"\n"+
			"description = \"Has no severity.\"\n")

		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
			t.Fatal(err)
		}
		got, ok := counts(t, dir)
		if !ok {
			t.Fatal("guardrailCounts missing after the first call")
		}
		if !reflect.DeepEqual(got, want(3, 2, 1)) {
			t.Errorf("guardrailCounts = %v, want %v", got, want(3, 2, 1))
		}
	})

	t.Run("zero guardrails store zero counts", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
			t.Fatal(err)
		}
		got, ok := counts(t, dir)
		if !ok {
			t.Fatal("guardrailCounts missing for zero guardrails")
		}
		if !reflect.DeepEqual(got, want(0, 0, 0)) {
			t.Errorf("guardrailCounts = %v, want %v", got, want(0, 0, 0))
		}
	})

	t.Run("resolveTemplate call recounts", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		cfg := filepath.Join(dir, paths.DataDir, "config.toml")
		writeFile(t, cfg, "[[plan.guardrails]]\nid = \"a\"\nseverity = \"warning\"\ndescription = \"d\"\n")
		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, cfg, ""+
			"[[plan.guardrails]]\nid = \"a\"\nseverity = \"warning\"\ndescription = \"d\"\n\n"+
			"[[plan.guardrails]]\nid = \"b\"\ndescription = \"d\"\n")
		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true}); err != nil {
			t.Fatal(err)
		}
		got, ok := counts(t, dir)
		if !ok || !reflect.DeepEqual(got, want(2, 1, 1)) {
			t.Errorf("guardrailCounts = %v (present=%v), want %v", got, ok, want(2, 1, 1))
		}
	})

	t.Run("guardrails value that is not an array stores zeros", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "[plan]\nguardrails = \"not-an-array\"\n")

		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want none (loadGuardrails reports no error for a non-array)", out.Errors)
		}
		got, ok := counts(t, dir)
		if !ok || !reflect.DeepEqual(got, want(0, 0, 0)) {
			t.Errorf("guardrailCounts = %v (present=%v), want %v", got, ok, want(0, 0, 0))
		}
	})

	t.Run("config read error stores no key", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "[plan\nguardrails = [\n")

		out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range out.Errors {
			if strings.Contains(e, "Failed to read plan config: ") {
				found = true
			}
		}
		if !found {
			t.Fatalf("Errors = %v, want a \"Failed to read plan config: \" entry", out.Errors)
		}
		if got, ok := counts(t, dir); ok {
			t.Errorf("guardrailCounts = %v, want no key after a config read error", got)
		}
	})

	t.Run("resume writes nothing", func(t *testing.T) {
		dir := planTestTemplateRepo(t)
		cfg := filepath.Join(dir, paths.DataDir, "config.toml")
		writeFile(t, cfg, "[[plan.guardrails]]\nid = \"a\"\nseverity = \"error\"\ndescription = \"d\"\n")
		prev, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, UserPrompt: "p"})
		if err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(planTestRunsDir(dir), prev.RunID+".json")
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}

		// The config changes after the run started. A resume must not recount.
		writeFile(t, cfg, ""+
			"[[plan.guardrails]]\nid = \"a\"\nseverity = \"error\"\ndescription = \"d\"\n\n"+
			"[[plan.guardrails]]\nid = \"b\"\nseverity = \"warning\"\ndescription = \"d\"\n")
		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true}); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("state file changed on resume:\nbefore=%s\nafter=%s", before, after)
		}
		if got, ok := counts(t, dir); !ok || !reflect.DeepEqual(got, want(1, 1, 0)) {
			t.Errorf("guardrailCounts = %v (present=%v), want %v", got, ok, want(1, 1, 0))
		}
	})

	t.Run("resume on a run without counts adds none", func(t *testing.T) {
		dir := planTestTemplateRepo(t)
		planTestSeedRun(t, dir, "plan-main-20200101T000000Z", planTestActiveData())
		if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, Resume: true}); err != nil {
			t.Fatal(err)
		}
		if got, ok := counts(t, dir); ok {
			t.Errorf("guardrailCounts = %v, want no key after a resume", got)
		}
	})
}

// TestCountGuardrails_SeverityArms verifies the three arms of
// countGuardrails: "error", "warning", and every other severity, which counts
// in total only. A missing or non-string severity defaults to "error".
func TestCountGuardrails_SeverityArms(t *testing.T) {
	got := countGuardrails([]map[string]any{
		{"id": "e", "severity": "error"},
		{"id": "w", "severity": "warning"},
		{"id": "missing"},
		{"id": "number", "severity": float64(3)},
		{"id": "info", "severity": "info"},
		{"id": "empty", "severity": ""},
	})
	// "missing" and "number" default to error. "info" and "empty" are in
	// neither count.
	want := map[string]any{"total": 6, "error": 3, "warning": 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("countGuardrails = %v, want %v", got, want)
	}

	other := countGuardrails([]map[string]any{{"severity": "info"}, {"severity": ""}})
	wantOther := map[string]any{"total": 2, "error": 0, "warning": 0}
	if !reflect.DeepEqual(other, wantOther) {
		t.Errorf("countGuardrails(other severities) = %v, want %v", other, wantOther)
	}
}

// TestPlanPrepare_GuardrailCountsWriteFails verifies a failed second state
// write (the one that stores guardrailCounts) returns the plan state write
// InfraError, and that the first write stays on disk without the key.
func TestPlanPrepare_GuardrailCountsWriteFails(t *testing.T) {
	dir := planTestGitRepo(t, "main")
	writeErr := errors.New("disk full")
	orig := planCountsWrite
	planCountsWrite = func(*state.State) error { return writeErr }
	t.Cleanup(func() { planCountsWrite = orig })

	_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})

	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %T %v, want *mcpserver.InfraError", err, err)
	}
	if !strings.HasPrefix(ie.Msg, "plan state write failed: ") {
		t.Errorf("Msg = %q, want prefix %q", ie.Msg, "plan state write failed: ")
	}
	if ie.Suggestion == "" {
		t.Error("Suggestion empty")
	}
	if !errors.Is(err, writeErr) {
		t.Errorf("Cause = %v, want the injected write error", ie.Cause)
	}

	doc := readSoleStateDoc(t, dir)
	if _, ok := doc["planIntegrity"]; !ok {
		t.Errorf("first write missing from state file: %v", doc)
	}
	if v, ok := doc["guardrailCounts"]; ok {
		t.Errorf("guardrailCounts = %v, want no key after the failed second write", v)
	}
}

// TestPlanPrepare_ErrorSites verifies the InfraError paths of run selection
// and the guardrails write.
func TestPlanPrepare_ErrorSites(t *testing.T) {
	infra := func(t *testing.T, err error, msgPrefix string) {
		t.Helper()
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %T %v, want *mcpserver.InfraError", err, err)
		}
		if !strings.HasPrefix(ie.Msg, msgPrefix) {
			t.Errorf("Msg = %q, want prefix %q", ie.Msg, msgPrefix)
		}
		if ie.Suggestion == "" {
			t.Error("Suggestion empty")
		}
		if ie.Cause == nil {
			t.Error("Cause nil")
		}
	}
	blockRuns := func(t *testing.T) string {
		dir := planTestGitRepo(t, "main")
		writeFile(t, planTestRunsDir(dir), "blocker")
		return dir
	}

	t.Run("ENOTDIR first call", func(t *testing.T) {
		dir := blockRuns(t)
		_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true})
		infra(t, err, "plan state write failed: ")
	})
	t.Run("ENOTDIR resolveTemplate", func(t *testing.T) {
		dir := blockRuns(t)
		_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
		infra(t, err, "plan state read failed: ")
	})
	t.Run("EISDIR guardrails.md", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		const run = "plan-main-20200101T000000Z"
		planTestSeedRun(t, dir, run, planTestActiveData())
		writeFile(t, filepath.Join(planTestRunsDir(dir), run+".evidence", "guardrails.md", "x"), "x")
		_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
		infra(t, err, "guardrails file write failed: ")
	})
	t.Run("EISDIR style-guide.md", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		const run = "plan-main-20200101T000000Z"
		planTestSeedRun(t, dir, run, planTestActiveData())
		writeFile(t, filepath.Join(planTestRunsDir(dir), run+".evidence", "style-guide.md", "x"), "x")
		_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
		infra(t, err, "style guide file write failed: ")
	})
	t.Run("corrupt JSON", func(t *testing.T) {
		dir := planTestGitRepo(t, "main")
		p := filepath.Join(planTestRunsDir(dir), "plan-main-20200101T000000Z.json")
		writeFile(t, p, "{not json")
		_, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
		infra(t, err, "plan state read failed: "+p)
	})
}

// TestPlanPrepare_OutsideGitNoRun verifies that outside git no run is
// tracked: runId, guardrailsFile and styleGuideFile are empty (rendered
// "(none)").
func TestPlanPrepare_OutsideGitNoRun(t *testing.T) {
	dir := t.TempDir()
	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.RunID != "" || out.GuardrailsFile != "" || out.StyleGuideFile != "" {
		t.Errorf("RunID = %q, GuardrailsFile = %q, StyleGuideFile = %q, want all empty", out.RunID, out.GuardrailsFile, out.StyleGuideFile)
	}
	if _, err := os.Stat(planTestRunsDir(dir)); !os.IsNotExist(err) {
		t.Errorf("runs dir created outside git (stat err = %v)", err)
	}
}

// ---------------------------------------------------------------------------
// plan_mark structured-data marker tests (guardrailResults, criticalDecisions)
// ---------------------------------------------------------------------------

// TestPlanMark_GuardrailResults_AppendOnly verifies plan_mark({marker:
// "guardrailResults", data:{results:[...]}}) appends to st.Data
// ["guardrailResults"] across repeated calls without touching planIntegrity.
func TestPlanMark_GuardrailResults_AppendOnly(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	out1, err := planMark(dir, dir, PlanMarkIn{
		Marker: "guardrailResults",
		Data: map[string]any{"results": []any{
			map[string]any{"id": "G1", "status": "pass", "detail": "ok"},
		}},
	})
	if err != nil {
		t.Fatalf("planMark(guardrailResults) #1: %v", err)
	}
	if !out1.OK {
		t.Error("planMark(guardrailResults) #1 .OK = false, want true")
	}

	out2, err := planMark(dir, dir, PlanMarkIn{
		Marker: "guardrailResults",
		Data: map[string]any{"results": []any{
			map[string]any{"id": "G2", "status": "fail", "detail": "missing file"},
		}},
	})
	if err != nil {
		t.Fatalf("planMark(guardrailResults) #2: %v", err)
	}
	if !out2.OK {
		t.Error("planMark(guardrailResults) #2 .OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	results, ok := doc["guardrailResults"].([]any)
	if !ok {
		t.Fatalf("guardrailResults missing or wrong type: %v", doc["guardrailResults"])
	}
	if len(results) != 2 {
		t.Fatalf("len(guardrailResults) = %d, want 2 (append-only across both calls)", len(results))
	}
	first, _ := results[0].(map[string]any)
	if first["id"] != "G1" {
		t.Errorf("guardrailResults[0].id = %v, want G1", first["id"])
	}
	second, _ := results[1].(map[string]any)
	if second["id"] != "G2" {
		t.Errorf("guardrailResults[1].id = %v, want G2", second["id"])
	}

	// The existing integrity marker flow must be entirely unaffected: no
	// planIntegrity key was ever created for a structured-data marker.
	integrity, _ := doc["planIntegrity"].(map[string]any)
	if _, ok := integrity["guardrailResults"]; ok {
		t.Errorf("planIntegrity unexpectedly gained a guardrailResults key: %v", integrity)
	}
}

// TestPlanMark_CriticalDecisions_AppendOnly mirrors
// TestPlanMark_GuardrailResults_AppendOnly for the "criticalDecisions"
// marker (data key "decisions" instead of "results").
func TestPlanMark_CriticalDecisions_AppendOnly(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	if _, err := planMark(dir, dir, PlanMarkIn{
		Marker: "criticalDecisions",
		Data: map[string]any{"decisions": []any{
			map[string]any{"key": "template", "choice": "shipped-default", "reason": "no project override"},
		}},
	}); err != nil {
		t.Fatalf("planMark(criticalDecisions) #1: %v", err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{
		Marker: "criticalDecisions",
		Data: map[string]any{"decisions": []any{
			map[string]any{"key": "routing", "choice": "lightweight", "reason": "2 files"},
		}},
	}); err != nil {
		t.Fatalf("planMark(criticalDecisions) #2: %v", err)
	}

	doc := readSoleStateDoc(t, dir)
	decisions, ok := doc["criticalDecisions"].([]any)
	if !ok {
		t.Fatalf("criticalDecisions missing or wrong type: %v", doc["criticalDecisions"])
	}
	if len(decisions) != 2 {
		t.Fatalf("len(criticalDecisions) = %d, want 2 (append-only across both calls)", len(decisions))
	}
}

// TestPlanMarkCriticalDecisionsRejected verifies plan_mark normalizes every
// "criticalDecisions" entry: a caller-supplied "rejected" list of
// {option,why} is stored unchanged, a missing "rejected" defaults to an
// empty list, and "at" is always the call's own time (RFC 3339 UTC) — even
// when the caller supplied its own "at" value.
func TestPlanMarkCriticalDecisionsRejected(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	before := time.Now().UTC()
	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "criticalDecisions",
		Data: map[string]any{"decisions": []any{
			map[string]any{
				"key":    "template",
				"choice": "shipped-default",
				"reason": "no project override",
				"rejected": []any{
					map[string]any{"option": "custom-template", "why": "no project config found"},
				},
				"at": "2000-01-01T00:00:00Z", // caller-supplied — must be overwritten
			},
			map[string]any{
				"key":    "routing",
				"choice": "lightweight",
				"reason": "2 files",
				// no "rejected" — must default to []
			},
		}},
	})
	after := time.Now().UTC()
	if err != nil {
		t.Fatalf("planMark(criticalDecisions): %v", err)
	}
	if !out.OK {
		t.Error("planMark(criticalDecisions).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	decisions, ok := doc["criticalDecisions"].([]any)
	if !ok || len(decisions) != 2 {
		t.Fatalf("criticalDecisions = %v, want a 2-entry array", doc["criticalDecisions"])
	}

	first, _ := decisions[0].(map[string]any)
	rejected, ok := first["rejected"].([]any)
	if !ok || len(rejected) != 1 {
		t.Fatalf("decisions[0].rejected = %v, want the caller-supplied 1-entry list unchanged", first["rejected"])
	}
	rejectedEntry, _ := rejected[0].(map[string]any)
	if rejectedEntry["option"] != "custom-template" || rejectedEntry["why"] != "no project config found" {
		t.Errorf("decisions[0].rejected[0] = %v, want {option:custom-template, why:no project config found}", rejectedEntry)
	}
	if first["key"] != "template" || first["choice"] != "shipped-default" || first["reason"] != "no project override" {
		t.Errorf("decisions[0] lost its original fields: %v", first)
	}

	second, _ := decisions[1].(map[string]any)
	secondRejected, ok := second["rejected"].([]any)
	if !ok || len(secondRejected) != 0 {
		t.Errorf("decisions[1].rejected = %v, want an empty list (defaulted)", second["rejected"])
	}

	for i, entry := range []map[string]any{first, second} {
		atStr, ok := entry["at"].(string)
		if !ok {
			t.Fatalf("decisions[%d].at missing or wrong type: %v", i, entry["at"])
		}
		at, perr := time.Parse(time.RFC3339, atStr)
		if perr != nil {
			t.Fatalf("decisions[%d].at = %q is not RFC3339: %v", i, atStr, perr)
		}
		at = at.UTC()
		if at.Before(before.Add(-time.Second)) || at.After(after.Add(time.Second)) {
			t.Errorf("decisions[%d].at = %s, want between %s and %s (call time, not the caller-supplied value)", i, at, before, after)
		}
	}
}

// TestPlanMark_PlanTiming_StructuredDataBranchAlsoRefreshesTiming verifies
// the structured-data marker branch ("guardrailResults"/"criticalDecisions")
// also refreshes planTiming, not just the generic timestamp-marker branch
// and the checkpoint branch.
func TestPlanMark_PlanTiming_StructuredDataBranchAlsoRefreshesTiming(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantModTime := startedAt.Add(7 * time.Minute)
	if err := os.Chtimes(absPath, wantModTime, wantModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "guardrailResults",
		Data: map[string]any{"results": []any{
			map[string]any{"id": "G1", "status": "pass", "detail": "ok"},
		}},
	})
	if err != nil {
		t.Fatalf("planMark(guardrailResults): %v", err)
	}
	if !out.OK {
		t.Error("planMark(guardrailResults).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	timing, ok := doc["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type after guardrailResults: %v", doc["planTiming"])
	}
	wantLastModified := wantModTime.UTC().Format(time.RFC3339)
	if timing["lastModifiedAt"] != wantLastModified {
		t.Errorf("planTiming.lastModifiedAt = %v, want %q", timing["lastModifiedAt"], wantLastModified)
	}
}

// TestPlanMark_ExistingIntegrityMarkers_IgnoreData verifies Data is accepted
// but ignored for the pre-existing timestamp markers — passing it must not
// change planIntegrity's stamped-timestamp behavior.
func TestPlanMark_ExistingIntegrityMarkers_IgnoreData(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "critiqueRan",
		Data:   map[string]any{"results": []any{map[string]any{"id": "should-be-ignored"}}},
	})
	if err != nil {
		t.Fatalf("planMark(critiqueRan, with Data): %v", err)
	}
	if !out.OK {
		t.Error("planMark(critiqueRan, with Data).OK = false, want true")
	}

	doc := readSoleStateDoc(t, dir)
	integrity, ok := doc["planIntegrity"].(map[string]any)
	if !ok {
		t.Fatalf("planIntegrity missing or wrong type: %v", doc["planIntegrity"])
	}
	if s, ok := integrity["critiqueRan"].(string); !ok || s == "" {
		t.Errorf("planIntegrity.critiqueRan = %v, want a non-empty timestamp string", integrity["critiqueRan"])
	}
	if _, ok := doc["results"]; ok {
		t.Errorf("Data leaked into a top-level %q key: %v", "results", doc["results"])
	}
}

// readSoleStateFileBytes reads the single surviving plan-<slug>-*.json
// state file's raw bytes (unparsed), for exact before/after comparisons
// that a JSON round-trip through readSoleStateDoc could mask.
func readSoleStateFileBytes(t *testing.T, root string) []byte {
	t.Helper()
	files := listStateFiles(t, root)
	if len(files) != 1 {
		t.Fatalf("state files = %v, want exactly 1", files)
	}
	raw, err := os.ReadFile(filepath.Join(root, paths.DataDir, paths.RunsSubdir, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// ---------------------------------------------------------------------------
// plan_mark "checkpoint" marker tests
// ---------------------------------------------------------------------------

// TestPlanMark_Checkpoint_ReplaceNotAppend verifies a "checkpoint" marker
// call stores a single PlanCheckpoint object (with updatedAt) at
// st.Data["checkpoint"], that a second call REPLACES it rather than
// appending (unlike guardrailResults/criticalDecisions, which append), that
// Next follows the "Checkpoint saved at step N. Continue step N." template,
// and that a non-checkpoint marker returns no Next.
func TestPlanMark_Checkpoint_ReplaceNotAppend(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	out1, err := planMark(dir, dir, PlanMarkIn{
		Marker: "checkpoint",
		Data:   map[string]any{"step": "2", "iteration": float64(0), "expectedWriters": []any{}},
	})
	if err != nil {
		t.Fatalf("planMark(checkpoint) #1: %v", err)
	}
	if !out1.OK {
		t.Error("planMark(checkpoint) #1 .OK = false, want true")
	}
	if want := "Checkpoint saved at step 2. Continue step 2."; out1.Next != want {
		t.Errorf("Next #1 = %q, want %q", out1.Next, want)
	}

	doc := readSoleStateDoc(t, dir)
	cp1, ok := doc["checkpoint"].(map[string]any)
	if !ok {
		t.Fatalf("checkpoint missing or wrong type: %v", doc["checkpoint"])
	}
	if cp1["step"] != "2" {
		t.Errorf(`checkpoint.step = %v, want "2"`, cp1["step"])
	}
	if s, ok := cp1["updatedAt"].(string); !ok || s == "" {
		t.Errorf("checkpoint.updatedAt = %v, want a non-empty timestamp string", cp1["updatedAt"])
	}

	out2, err := planMark(dir, dir, PlanMarkIn{
		Marker: "checkpoint",
		Data: map[string]any{
			"step": "3", "iteration": float64(1),
			"expectedWriters": []any{"lane-static-structural-r1", "lane-content-coverage-r1"},
		},
	})
	if err != nil {
		t.Fatalf("planMark(checkpoint) #2: %v", err)
	}
	if want := "Checkpoint saved at step 3. Continue step 3."; out2.Next != want {
		t.Errorf("Next #2 = %q, want %q", out2.Next, want)
	}

	doc = readSoleStateDoc(t, dir)
	if _, isArray := doc["checkpoint"].([]any); isArray {
		t.Fatal("checkpoint stored as an array; want a single replaced object (no append)")
	}
	cp2, ok := doc["checkpoint"].(map[string]any)
	if !ok {
		t.Fatalf("checkpoint missing or wrong type after 2nd call: %v", doc["checkpoint"])
	}
	if cp2["step"] != "3" {
		t.Errorf(`checkpoint.step = %v, want "3" (replaced, not appended)`, cp2["step"])
	}
	wantWriters := []any{"lane-static-structural-r1", "lane-content-coverage-r1"}
	if !reflect.DeepEqual(cp2["expectedWriters"], wantWriters) {
		t.Errorf("checkpoint.expectedWriters = %v, want %v", cp2["expectedWriters"], wantWriters)
	}

	out3, err := planMark(dir, dir, PlanMarkIn{Marker: "critiqueRan"})
	if err != nil {
		t.Fatalf("planMark(critiqueRan): %v", err)
	}
	if out3.Next != "" {
		t.Errorf("Next for critiqueRan = %q, want empty (only checkpoint returns next)", out3.Next)
	}
}

// TestPlanMark_Checkpoint_NextIncludesStyleInstructions_ReadFresh verifies
// Next gains a "\nCustom plan instructions (follow them in this step):\n"
// block (the full commstyle.InstructionsText, not just a count) once
// [planStyle].instructions is non-empty, and that the style is read fresh
// on every call: writing local.toml AFTER the first call still changes the
// very next call's Next.
func TestPlanMark_Checkpoint_NextIncludesStyleInstructions_ReadFresh(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	data := map[string]any{"step": "3", "iteration": float64(0)}

	out1, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: data})
	if err != nil {
		t.Fatalf("planMark(checkpoint) #1: %v", err)
	}
	if strings.Contains(out1.Next, "custom plan instructions") || strings.Contains(out1.Next, "Custom plan instructions") {
		t.Errorf("Next #1 = %q, want no custom-instructions block (no [planStyle] section yet)", out1.Next)
	}

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), ""+
		"[planStyle]\n"+
		"instructions = [\"Cite file:line for every claim.\", \"State the delta, not the plan.\"]\n")

	out2, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: data})
	if err != nil {
		t.Fatalf("planMark(checkpoint) #2: %v", err)
	}
	want := "\nCustom plan instructions (follow them in this step):\n" +
		"1. Cite file:line for every claim.\n2. State the delta, not the plan."
	if !strings.HasSuffix(out2.Next, want) {
		t.Errorf("Next #2 = %q, want suffix %q", out2.Next, want)
	}
}

// TestPlanMark_Checkpoint_LastReviewRound verifies Next gains the last-round
// sentence only at step "5" once iteration reaches maxReviewRounds (5), a
// past-the-limit sentence at an iteration above it, and neither at an
// earlier iteration or a different step.
func TestPlanMark_Checkpoint_LastReviewRound(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	lastRound := " This is review round 5 of 5, the last round. If blocking issues remain after it, ask the user with AskUserQuestion; do not start round 6."

	notLast, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "5", "iteration": float64(4)}})
	if err != nil {
		t.Fatalf("planMark(checkpoint) iteration=4: %v", err)
	}
	if strings.Contains(notLast.Next, "the last round") {
		t.Errorf("Next at step 5 iteration 4 = %q, want no last-round sentence", notLast.Next)
	}

	last, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "5", "iteration": float64(5)}})
	if err != nil {
		t.Fatalf("planMark(checkpoint) iteration=5: %v", err)
	}
	if !strings.Contains(last.Next, lastRound) {
		t.Errorf("Next at step 5 iteration 5 = %q, want to contain %q", last.Next, lastRound)
	}

	past, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "5", "iteration": float64(6)}})
	if err != nil {
		t.Fatalf("planMark(checkpoint) iteration=6: %v", err)
	}
	pastLimit := " Review round 6 is past the limit of 5 rounds. If blocking issues remain, ask the user with AskUserQuestion; do not start another round."
	if !strings.Contains(past.Next, pastLimit) {
		t.Errorf("Next at step 5 iteration 6 = %q, want to contain %q", past.Next, pastLimit)
	}

	otherStep, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "3", "iteration": float64(5)}})
	if err != nil {
		t.Fatalf("planMark(checkpoint) step=3 iteration=5: %v", err)
	}
	if strings.Contains(otherStep.Next, "the last round") {
		t.Errorf("Next at step 3 iteration 5 = %q, want no last-round sentence", otherStep.Next)
	}
}

// TestPlanMark_Checkpoint_DataErrors table-drives every row of the
// "checkpoint" marker's data-validation error table: each case must return
// a *mcpserver.DomainError with a non-empty Suggestion, matching Msg
// substring, and must write nothing to the plan state file.
func TestPlanMark_Checkpoint_DataErrors(t *testing.T) {
	manyWriters := make([]any, 33)
	for i := range manyWriters {
		manyWriters[i] = fmt.Sprintf("writer-%d", i)
	}

	tests := []struct {
		name    string
		data    map[string]any
		wantMsg string
	}{
		{
			name:    "data missing",
			data:    nil,
			wantMsg: `checkpoint needs data {step, iteration, expectedWriters}`,
		},
		{
			name:    "step missing",
			data:    map[string]any{"iteration": float64(0)},
			wantMsg: `checkpoint step "" is not valid`,
		},
		{
			name:    "step not in validCheckpointSteps",
			data:    map[string]any{"step": "9"},
			wantMsg: `checkpoint step "9" is not valid`,
		},
		{
			name:    "iteration not whole",
			data:    map[string]any{"step": "3", "iteration": float64(1.5)},
			wantMsg: `checkpoint iteration must be an integer >= 0`,
		},
		{
			name:    "iteration negative",
			data:    map[string]any{"step": "3", "iteration": float64(-1)},
			wantMsg: `checkpoint iteration must be an integer >= 0`,
		},
		{
			name:    "unknown key",
			data:    map[string]any{"step": "3", "bogus": "x"},
			wantMsg: `checkpoint data has unknown key "bogus"`,
		},
		{
			name:    "expectedWriters entry fails writerIDRe",
			data:    map[string]any{"step": "3", "expectedWriters": []any{"bad id!"}},
			wantMsg: `checkpoint expectedWriters[0] "bad id!" is not a valid writer ID`,
		},
		{
			name:    "expectedWriters not an array",
			data:    map[string]any{"step": "3", "expectedWriters": "lane-a"},
			wantMsg: `checkpoint expectedWriters must be a JSON array of writer IDs`,
		},
		{
			name:    "expectedWriters over max",
			data:    map[string]any{"step": "3", "expectedWriters": manyWriters},
			wantMsg: `checkpoint expectedWriters has 33 entries, max 32`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")

			if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
				t.Fatalf("planPrepareCore (seed): %v", err)
			}
			before := readSoleStateFileBytes(t, dir)

			_, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: tt.data})
			if err == nil {
				t.Fatal("planMark(checkpoint) = nil error, want an error")
			}
			var domainErr *mcpserver.DomainError
			if !errors.As(err, &domainErr) {
				t.Fatalf("error type = %T, want *mcpserver.DomainError: %v", err, err)
			}
			if !strings.Contains(domainErr.Msg, tt.wantMsg) {
				t.Errorf("Msg = %q, want substring %q", domainErr.Msg, tt.wantMsg)
			}
			if domainErr.Suggestion == "" {
				t.Error("Suggestion is empty, want non-empty")
			}

			after := readSoleStateFileBytes(t, dir)
			if string(before) != string(after) {
				t.Errorf("state file changed after a rejected checkpoint call:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// TestPlanMark_Checkpoint_UsesLatestPlanRunExactSlug verifies planMark's
// state lookup now goes through state.LatestPlanRun (exact slug match) for
// every marker, not state.Find's mtime-based, non-delimited prefix match: a
// checkpoint call on branch "feat" must resolve to the exact-slug
// plan-feat-*.json run and leave a newer plan-feat-x-*.json file (a
// different branch, "feat-x") byte-identical, even though Find's prefix
// match would have picked the newer, wrong file.
func TestPlanMark_Checkpoint_UsesLatestPlanRunExactSlug(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	cmd := exec.Command("git", "checkout", "-b", "feat")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b feat: %s: %v", out, err)
	}

	runsDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	const (
		newerSuperstring = "plan-feat-x-20260929T120000Z.json"
		olderExact       = "plan-feat-20260929T110000Z.json"
	)
	superstringContent := `{"marker":"must-not-change"}`
	if err := os.WriteFile(filepath.Join(runsDir, newerSuperstring), []byte(superstringContent), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", newerSuperstring, err)
	}
	if err := os.WriteFile(filepath.Join(runsDir, olderExact), []byte(`{}`), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", olderExact, err)
	}

	out, err := planMark(dir, dir, PlanMarkIn{
		Marker: "checkpoint",
		Data:   map[string]any{"step": "3", "iteration": float64(1), "expectedWriters": []any{"lane-static-structural-r1"}},
	})
	if err != nil {
		t.Fatalf("planMark(checkpoint): %v", err)
	}
	if got := filepath.Base(out.Path); got != olderExact {
		t.Fatalf("planMark wrote %q, want %q (exact slug match, not Find's prefix match)", got, olderExact)
	}

	got, err := os.ReadFile(filepath.Join(runsDir, newerSuperstring))
	if err != nil {
		t.Fatalf("ReadFile %s: %v", newerSuperstring, err)
	}
	if string(got) != superstringContent {
		t.Errorf("plan-feat-x file changed: got %s, want %s (different branch, must stay untouched)", got, superstringContent)
	}
}

// TestPlanMark_InputSchema_ListsCheckpointEnum verifies the plan_mark input
// schema's "marker" field declares all of validMarkers (11 entries,
// including "checkpoint", "review-round", "review-outcome" and "stopped") as
// a jsonschema enum, keeping the MCP tool schema in sync with the marker set
// planMark actually accepts.
func TestPlanMark_InputSchema_ListsCheckpointEnum(t *testing.T) {
	f, ok := reflect.TypeOf(PlanMarkIn{}).FieldByName("Marker")
	if !ok {
		t.Fatal("PlanMarkIn has no Marker field")
	}
	tag := f.Tag.Get("jsonschema")
	for marker := range validMarkers {
		if !strings.Contains(tag, "enum="+marker) {
			t.Errorf("PlanMarkIn.Marker jsonschema tag missing enum=%s: %q", marker, tag)
		}
	}
	if want := 11; len(validMarkers) != want {
		t.Fatalf("len(validMarkers) = %d, want %d (update this test if the marker set intentionally grows)", len(validMarkers), want)
	}
}

// reviewRoundData builds a valid "review-round" payload as the MCP layer
// decodes it (JSON numbers as float64, arrays as []any).
func reviewRoundData(round, found, fixed int, mergedStatus string) map[string]any {
	return map[string]any{
		"round":        float64(round),
		"mergedStatus": mergedStatus,
		"found":        float64(found),
		"fixed":        float64(fixed),
		"lenses": []any{
			map[string]any{"name": "architecture", "verdict": planStatusApproved},
			map[string]any{"name": "risk", "verdict": mergedStatus},
		},
	}
}

// storedReviewRounds returns st.Data["reviewRounds"] of the sole plan state
// file as a list of objects.
func storedReviewRounds(t *testing.T, dir string) []map[string]any {
	t.Helper()
	doc := readSoleStateDoc(t, dir)
	raw, ok := doc["reviewRounds"].([]any)
	if !ok {
		t.Fatalf("reviewRounds missing or wrong type: %v", doc["reviewRounds"])
	}
	out := make([]map[string]any, 0, len(raw))
	for i, e := range raw {
		m, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("reviewRounds[%d] = %v, want an object", i, e)
		}
		out = append(out, m)
	}
	return out
}

// TestPlanMark_ReviewRound_UpsertSorted verifies "review-round" stores its
// entries in reviewRounds sorted by round, and that a second call with the
// same round replaces the entry instead of adding a row.
func TestPlanMark_ReviewRound_UpsertSorted(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	for _, data := range []map[string]any{
		reviewRoundData(2, 2, 0, planStatusIssuesFound),
		reviewRoundData(1, 5, 5, planStatusIssuesFound),
	} {
		out, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: data})
		if err != nil {
			t.Fatalf("planMark(review-round): %v", err)
		}
		if !out.OK {
			t.Error("planMark(review-round).OK = false, want true")
		}
	}

	rounds := storedReviewRounds(t, dir)
	if len(rounds) != 2 {
		t.Fatalf("len(reviewRounds) = %d, want 2: %v", len(rounds), rounds)
	}
	if rounds[0]["round"] != float64(1) || rounds[1]["round"] != float64(2) {
		t.Errorf("reviewRounds rounds = [%v %v], want [1 2] (sorted by round)", rounds[0]["round"], rounds[1]["round"])
	}

	// Round 2 arrives again (resume): the entry is replaced.
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(2, 2, 2, planStatusApproved)}); err != nil {
		t.Fatalf("planMark(review-round) repeat: %v", err)
	}
	rounds = storedReviewRounds(t, dir)
	if len(rounds) != 2 {
		t.Fatalf("len(reviewRounds) after repeat = %d, want 2 (replace, not append): %v", len(rounds), rounds)
	}
	want := map[string]any{
		"round": float64(2), "mergedStatus": planStatusApproved, "found": float64(2), "fixed": float64(2),
		"lenses": []any{
			map[string]any{"name": "architecture", "verdict": planStatusApproved},
			map[string]any{"name": "risk", "verdict": planStatusApproved},
		},
	}
	if !reflect.DeepEqual(rounds[1], want) {
		t.Errorf("reviewRounds[1] = %v, want %v", rounds[1], want)
	}
	if rounds[0]["fixed"] != float64(5) {
		t.Errorf("reviewRounds[0].fixed = %v, want 5 (round 1 untouched)", rounds[0]["fixed"])
	}
}

// TestPlanMark_ReviewRound_NoNext verifies "review-round" is terminal: its
// output has an empty Next, and an empty lenses array is valid.
func TestPlanMark_ReviewRound_NoNext(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}

	data := reviewRoundData(1, 0, 0, planStatusApproved)
	data["lenses"] = []any{}
	out, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: data})
	if err != nil {
		t.Fatalf("planMark(review-round): %v", err)
	}
	if out.Next != "" {
		t.Errorf("Next = %q, want empty (only checkpoint and review-outcome return next)", out.Next)
	}
	rounds := storedReviewRounds(t, dir)
	if lenses, ok := rounds[0]["lenses"].([]any); !ok || len(lenses) != 0 {
		t.Errorf("reviewRounds[0].lenses = %v, want []", rounds[0]["lenses"])
	}
}

// TestPlanMark_ReviewRound_RefreshesTiming verifies the "review-round"
// branch refreshes planTiming before it writes the state file.
func TestPlanMark_ReviewRound_RefreshesTiming(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	startedAt := seedPlanTimingRun(t, dir)

	relPath := filepath.Join("docs", "plan.md")
	absPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPath, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstModTime := startedAt.Add(4 * time.Minute)
	if err := os.Chtimes(absPath, firstModTime, firstModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "plan-file", Path: relPath}); err != nil {
		t.Fatalf("planMark(plan-file): %v", err)
	}

	laterModTime := startedAt.Add(7 * time.Minute)
	if err := os.Chtimes(absPath, laterModTime, laterModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(1, 1, 1, planStatusIssuesFound)}); err != nil {
		t.Fatalf("planMark(review-round): %v", err)
	}

	doc := readSoleStateDoc(t, dir)
	timing, ok := doc["planTiming"].(map[string]any)
	if !ok {
		t.Fatalf("planTiming missing or wrong type after review-round: %v", doc["planTiming"])
	}
	if want := laterModTime.UTC().Format(time.RFC3339); timing["lastModifiedAt"] != want {
		t.Errorf("planTiming.lastModifiedAt = %v, want %q", timing["lastModifiedAt"], want)
	}
}

// TestPlanMark_ReviewRound_DataErrors table-drives every row of the
// "review-round" error table: each case returns a *mcpserver.DomainError
// with a non-empty Suggestion and the matching Msg substring, and leaves the
// plan state file bytes unchanged.
func TestPlanMark_ReviewRound_DataErrors(t *testing.T) {
	manyLenses := make([]any, 33)
	for i := range manyLenses {
		manyLenses[i] = map[string]any{"name": fmt.Sprintf("lens-%d", i), "verdict": planStatusApproved}
	}
	with := func(key string, v any) map[string]any {
		d := reviewRoundData(1, 2, 1, planStatusIssuesFound)
		d[key] = v
		return d
	}
	without := func(key string) map[string]any {
		d := reviewRoundData(1, 2, 1, planStatusIssuesFound)
		delete(d, key)
		return d
	}
	statusSuggestion := `"Approved" or "Issues Found"`

	tests := []struct {
		name           string
		data           map[string]any
		wantMsg        string
		wantSuggestion string
	}{
		{name: "data missing", data: nil, wantMsg: "review-round needs data {round, mergedStatus, found, fixed, lenses}", wantSuggestion: "round, mergedStatus, found, fixed, lenses, findings"},
		{name: "unknown key", data: with("at", "2026-10-07T00:00:00Z"), wantMsg: `review-round data has unknown key "at"`, wantSuggestion: "allowed keys: round, mergedStatus, found, fixed, lenses, findings"},
		{name: "round missing", data: without("round"), wantMsg: "review-round round must be a whole number >= 1"},
		{name: "round zero", data: with("round", float64(0)), wantMsg: "review-round round must be a whole number >= 1"},
		{name: "round not whole", data: with("round", float64(1.5)), wantMsg: "review-round round must be a whole number >= 1"},
		{name: "round a string", data: with("round", "1"), wantMsg: "review-round round must be a whole number >= 1"},
		{name: "found negative", data: with("found", float64(-1)), wantMsg: "review-round found must be a whole number >= 0"},
		{name: "found missing", data: without("found"), wantMsg: "review-round found must be a whole number >= 0"},
		{name: "fixed not whole", data: with("fixed", float64(0.5)), wantMsg: "review-round fixed must be a whole number >= 0"},
		{name: "mergedStatus lower case", data: with("mergedStatus", "approved"), wantMsg: `review-round mergedStatus "approved" is not valid`, wantSuggestion: statusSuggestion},
		{name: "mergedStatus missing", data: without("mergedStatus"), wantMsg: `review-round mergedStatus "" is not valid`, wantSuggestion: statusSuggestion},
		{name: "lenses missing", data: without("lenses"), wantMsg: "review-round lenses must be a JSON array of {name, verdict}"},
		{name: "lenses not an array", data: with("lenses", "risk"), wantMsg: "review-round lenses must be a JSON array of {name, verdict}"},
		{name: "lenses over max", data: with("lenses", manyLenses), wantMsg: "review-round lenses has 33 entries, max 32"},
		{name: "lens not an object", data: with("lenses", []any{"risk"}), wantMsg: "review-round lenses[0] must be an object {name, verdict}"},
		{name: "lens bad name", data: with("lenses", []any{map[string]any{"name": "bad name!", "verdict": planStatusApproved}}), wantMsg: `review-round lenses[0].name "bad name!" is not a valid lens name`},
		{name: "lens unknown key", data: with("lenses", []any{map[string]any{"name": "risk", "verdict": planStatusApproved, "notes": "x"}}), wantMsg: `review-round lenses[0] has unknown key "notes"`},
		{name: "lens bad verdict", data: with("lenses", []any{map[string]any{"name": "risk", "verdict": "Rejected"}}), wantMsg: `review-round lenses[0].verdict "Rejected" is not valid`, wantSuggestion: statusSuggestion},
		{name: "findings not an array", data: with("findings", "f-3a9c1e07"), wantMsg: "review-round findings must be a JSON array of {id, fixed}"},
		{name: "findings null", data: with("findings", nil), wantMsg: "review-round findings must be a JSON array of {id, fixed}"},
		{name: "findings over max", data: with("findings", manyRoundFindings(maxReviewFindings+1)), wantMsg: "review-round findings has 201 entries, max 200"},
		{name: "finding not an object", data: with("findings", []any{"f-3a9c1e07"}), wantMsg: "review-round findings[0] must be an object {id, fixed}"},
		{name: "finding unknown key", data: with("findings", []any{map[string]any{"id": "f-3a9c1e07", "fixed": true, "kind": "lane"}}), wantMsg: `review-round findings[0] has unknown key "kind"`},
		{name: "finding bad id", data: with("findings", []any{map[string]any{"id": "F-3A9C1E07", "fixed": true}}), wantMsg: `review-round findings[0].id "F-3A9C1E07" does not match ^f-[0-9a-f]{8}$`, wantSuggestion: findingIDSuggestion},
		{name: "finding duplicate id", data: with("findings", []any{map[string]any{"id": "f-3a9c1e07", "fixed": true}, map[string]any{"id": "f-3a9c1e07", "fixed": false}}), wantMsg: `review-round findings[1].id "f-3a9c1e07" repeats findings[0].id`, wantSuggestion: `Pass each finding id once. Remove the second "f-3a9c1e07" entry.`},
		{name: "finding id missing", data: with("findings", []any{map[string]any{"fixed": true}}), wantMsg: `review-round findings[0].id "" does not match`, wantSuggestion: findingIDSuggestion},
		{name: "finding fixed missing", data: with("findings", []any{map[string]any{"id": "f-3a9c1e07"}}), wantMsg: "review-round findings[0].fixed must be true or false"},
		{name: "finding fixed a string", data: with("findings", []any{map[string]any{"id": "f-3a9c1e07", "fixed": "true"}}), wantMsg: "review-round findings[0].fixed must be true or false"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")

			if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
				t.Fatalf("planPrepareCore (seed): %v", err)
			}
			before := readSoleStateFileBytes(t, dir)

			_, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: tt.data})
			assertReviewRoundDomainError(t, err, tt.wantMsg, tt.wantSuggestion)

			if after := readSoleStateFileBytes(t, dir); string(before) != string(after) {
				t.Errorf("state file changed after a rejected review-round call:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// TestPlanMark_ReviewRound_MaxRoundsStored verifies a 21st distinct round is
// a DomainError that leaves the state file unchanged, while a repeat of a
// stored round still succeeds at the cap.
func TestPlanMark_ReviewRound_MaxRoundsStored(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}
	for r := 1; r <= maxReviewRoundsStored; r++ {
		if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(r, 1, 1, planStatusIssuesFound)}); err != nil {
			t.Fatalf("planMark(review-round %d): %v", r, err)
		}
	}
	before := readSoleStateFileBytes(t, dir)

	_, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(maxReviewRoundsStored+1, 0, 0, planStatusApproved)})
	assertReviewRoundDomainError(t, err, "review-round 21 would store 21 rounds, max 20", "")
	if after := readSoleStateFileBytes(t, dir); string(before) != string(after) {
		t.Errorf("state file changed after a rejected 21st round:\nbefore: %s\nafter:  %s", before, after)
	}

	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(maxReviewRoundsStored, 1, 0, planStatusIssuesFound)}); err != nil {
		t.Fatalf("planMark(review-round) repeat at the cap: %v", err)
	}
	if rounds := storedReviewRounds(t, dir); len(rounds) != maxReviewRoundsStored {
		t.Errorf("len(reviewRounds) = %d, want %d", len(rounds), maxReviewRoundsStored)
	}
}

// manyRoundFindings returns n valid "review-round" findings entries with
// distinct ids.
func manyRoundFindings(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"id": fmt.Sprintf("f-%08x", i), "fixed": i%2 == 0}
	}
	return out
}

// seedPlanRun creates a git fixture with one plan run in a fresh temp dir
// and returns the dir.
func seedPlanRun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	if _, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true}); err != nil {
		t.Fatalf("planPrepareCore (seed): %v", err)
	}
	return dir
}

// TestPlanMark_ReviewRound_Findings verifies the optional "findings" key of
// "review-round": a list is stored as given, [] is stored as [], an absent
// key stays absent (old callers), and 200 entries are accepted.
func TestPlanMark_ReviewRound_Findings(t *testing.T) {
	dir := seedPlanRun(t)

	withFindings := reviewRoundData(1, 2, 2, planStatusIssuesFound)
	withFindings["findings"] = []any{
		map[string]any{"id": "f-3a9c1e07", "fixed": true},
		map[string]any{"id": "f-0b77d2c4", "fixed": false},
	}
	empty := reviewRoundData(2, 0, 0, planStatusApproved)
	empty["findings"] = []any{}
	full := reviewRoundData(3, 0, 0, planStatusApproved)
	full["findings"] = manyRoundFindings(maxReviewFindings)
	absent := reviewRoundData(4, 0, 0, planStatusApproved)

	for _, data := range []map[string]any{withFindings, empty, full, absent} {
		if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: data}); err != nil {
			t.Fatalf("planMark(review-round %v): %v", data["round"], err)
		}
	}

	rounds := storedReviewRounds(t, dir)
	if len(rounds) != 4 {
		t.Fatalf("len(reviewRounds) = %d, want 4: %v", len(rounds), rounds)
	}
	wantFindings := []any{
		map[string]any{"id": "f-3a9c1e07", "fixed": true},
		map[string]any{"id": "f-0b77d2c4", "fixed": false},
	}
	if !reflect.DeepEqual(rounds[0]["findings"], wantFindings) {
		t.Errorf("reviewRounds[0].findings = %v, want %v", rounds[0]["findings"], wantFindings)
	}
	if got, ok := rounds[1]["findings"].([]any); !ok || len(got) != 0 {
		t.Errorf("reviewRounds[1].findings = %#v, want [] (a passed [] is stored as [])", rounds[1]["findings"])
	}
	if got, ok := rounds[2]["findings"].([]any); !ok || len(got) != maxReviewFindings {
		t.Errorf("len(reviewRounds[2].findings) = %d, want %d", len(got), maxReviewFindings)
	}
	if _, present := rounds[3]["findings"]; present {
		t.Errorf("reviewRounds[3].findings = %v, want the key absent (no findings sent)", rounds[3]["findings"])
	}
}

// TestPlanMark_ReviewRound_FindingsSurviveUpsert verifies a stored findings
// list of one round is kept when another round is upserted, so the stored
// rows round-trip through the state file without loss.
func TestPlanMark_ReviewRound_FindingsSurviveUpsert(t *testing.T) {
	dir := seedPlanRun(t)

	first := reviewRoundData(1, 1, 1, planStatusIssuesFound)
	first["findings"] = []any{map[string]any{"id": "f-3a9c1e07", "fixed": true}}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: first}); err != nil {
		t.Fatalf("planMark(review-round 1): %v", err)
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-round", Data: reviewRoundData(2, 0, 0, planStatusApproved)}); err != nil {
		t.Fatalf("planMark(review-round 2): %v", err)
	}

	rounds := storedReviewRounds(t, dir)
	want := []any{map[string]any{"id": "f-3a9c1e07", "fixed": true}}
	if !reflect.DeepEqual(rounds[0]["findings"], want) {
		t.Errorf("reviewRounds[0].findings = %v, want %v", rounds[0]["findings"], want)
	}
	if _, present := rounds[1]["findings"]; present {
		t.Errorf("reviewRounds[1].findings = %v, want the key absent", rounds[1]["findings"])
	}
}

// TestPlanMark_StateWriteFails covers the state write of the "checkpoint",
// "review-round" and "review-outcome" markers: with the state directory
// read-only after one good call, each returns an InfraError with a
// Suggestion.
func TestPlanMark_StateWriteFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	cases := []struct {
		name string
		in   PlanMarkIn
	}{
		{"checkpoint", PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "4"}}},
		{"review-round", PlanMarkIn{Marker: "review-round", Data: reviewRoundData(1, 0, 0, planStatusApproved)}},
		{"review-outcome", PlanMarkIn{Marker: "review-outcome", Data: map[string]any{
			"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := seedPlanRun(t)
			first, err := planMark(dir, dir, PlanMarkIn{Marker: "checkpoint", Data: map[string]any{"step": "3"}})
			if err != nil {
				t.Fatalf("planMark(checkpoint): %v", err)
			}
			stateDir := filepath.Dir(first.Path)
			if err := os.Chmod(stateDir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(stateDir, 0o755); err != nil {
					t.Errorf("restore mode of %s: %v", stateDir, err)
				}
			})

			_, err = planMark(dir, dir, tc.in)
			var ie *mcpserver.InfraError
			if !errors.As(err, &ie) {
				t.Fatalf("err = %T (%v), want *mcpserver.InfraError", err, err)
			}
			if ie.Suggestion == "" {
				t.Errorf("InfraError has an empty Suggestion: %+v", ie)
			}
		})
	}
}

// outcomeFinding builds one valid "review-outcome" findings entry.
func outcomeFinding(id, choice string) map[string]any {
	return map[string]any{"id": id, "text": "Missing test for the stop route", "choice": choice, "reason": "Covered by the flow walk"}
}

// storedReviewOutcome returns st.Data["reviewOutcome"].findings of the sole
// plan state file.
func storedReviewOutcome(t *testing.T, dir string) []any {
	t.Helper()
	doc := readSoleStateDoc(t, dir)
	outcome, ok := doc["reviewOutcome"].(map[string]any)
	if !ok {
		t.Fatalf("reviewOutcome missing or wrong type: %v", doc["reviewOutcome"])
	}
	findings, ok := outcome["findings"].([]any)
	if !ok {
		t.Fatalf("reviewOutcome.findings missing or wrong type: %v", outcome["findings"])
	}
	return findings
}

// TestPlanMark_ReviewOutcome_ReplacesEachCall verifies "review-outcome"
// stores the full list of each call and returns the Next for its choices:
// call 1 stores a and b (no stop, reviewOutcomeNext), call 2 with a alone
// leaves only a (a stop choice, reviewOutcomeStopNext).
func TestPlanMark_ReviewOutcome_ReplacesEachCall(t *testing.T) {
	dir := seedPlanRun(t)

	a := outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)
	b := outcomeFinding("f-0b77d2c4", outcomeChoiceRejected)
	b["reason"] = ""
	out, err := planMark(dir, dir, PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": []any{a, b}}})
	if err != nil {
		t.Fatalf("planMark(review-outcome) call 1: %v", err)
	}
	if !out.OK {
		t.Error("planMark(review-outcome).OK = false, want true")
	}
	if out.Next != reviewOutcomeNext {
		t.Errorf("Next = %q, want %q", out.Next, reviewOutcomeNext)
	}
	if want := "Outcome stored. No choice is stop: run Create-flow authoring (Create flow only), then Step 6.5."; reviewOutcomeNext != want {
		t.Errorf("reviewOutcomeNext = %q, want %q", reviewOutcomeNext, want)
	}
	if got := storedReviewOutcome(t, dir); !reflect.DeepEqual(got, []any{a, b}) {
		t.Errorf("reviewOutcome.findings after call 1 = %v, want [a b]", got)
	}

	stop := outcomeFinding("f-9d01aa42", outcomeChoiceStop)
	out, err = planMark(dir, dir, PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": []any{stop}}})
	if err != nil {
		t.Fatalf("planMark(review-outcome) call 2: %v", err)
	}
	if out.Next != reviewOutcomeStopNext {
		t.Errorf("Next with a stop choice = %q, want %q", out.Next, reviewOutcomeStopNext)
	}
	if want := "Outcome stored. The run is stopped. Offer harden when interactive, then end the run and report the open findings. Do not hand off the plan."; reviewOutcomeStopNext != want {
		t.Errorf("reviewOutcomeStopNext = %q, want %q", reviewOutcomeStopNext, want)
	}
	if got := storedReviewOutcome(t, dir); !reflect.DeepEqual(got, []any{stop}) {
		t.Errorf("reviewOutcome.findings after call 2 = %v, want only a (replaced, not merged)", got)
	}
}

// TestPlanMark_ReviewOutcome_Limits verifies the accepted edges: 200
// findings, and text and reason of exactly 200 multi-byte runes.
func TestPlanMark_ReviewOutcome_Limits(t *testing.T) {
	dir := seedPlanRun(t)

	long := strings.Repeat("é", maxOutcomeFieldRunes)
	many := make([]any, maxReviewFindings)
	for i := range many {
		f := outcomeFinding(fmt.Sprintf("f-%08x", i), outcomeChoiceAccepted)
		f["text"] = long
		f["reason"] = long
		many[i] = f
	}
	if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": many}}); err != nil {
		t.Fatalf("planMark(review-outcome) at the limits: %v", err)
	}
	if got := storedReviewOutcome(t, dir); len(got) != maxReviewFindings {
		t.Errorf("len(reviewOutcome.findings) = %d, want %d", len(got), maxReviewFindings)
	}
}

// TestPlanMark_ReviewOutcome_DataErrors table-drives every rejected
// "review-outcome" input: each case returns a *mcpserver.DomainError with
// the matching Msg and Suggestion, and leaves the stored outcome bytes
// unchanged.
func TestPlanMark_ReviewOutcome_DataErrors(t *testing.T) {
	entry := func(key string, v any) map[string]any {
		f := outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)
		if v == nil {
			delete(f, key)
		} else {
			f[key] = v
		}
		return map[string]any{"findings": []any{f}}
	}
	tooMany := make([]any, maxReviewFindings+1)
	for i := range tooMany {
		tooMany[i] = outcomeFinding(fmt.Sprintf("f-%08x", i), outcomeChoiceAccepted)
	}
	const allFields = `Give all 4 fields for each finding. Use an empty reason only as "".`

	tests := []struct {
		name           string
		data           map[string]any
		wantMsg        string
		wantSuggestion string
	}{
		{name: "data missing", data: nil, wantMsg: "review-outcome needs data {findings}", wantSuggestion: "Pass at least one answered finding. The stored outcome is unchanged."},
		{name: "findings empty", data: map[string]any{"findings": []any{}}, wantMsg: "review-outcome needs data {findings}", wantSuggestion: "Pass at least one answered finding. The stored outcome is unchanged."},
		{name: "findings not an array", data: map[string]any{"findings": "f-9d01aa42"}, wantMsg: "review-outcome findings must be a JSON array of {id, text, choice, reason}", wantSuggestion: "Pass findings as a JSON array, not a string or an object"},
		{name: "findings an object", data: map[string]any{"findings": outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)}, wantMsg: "review-outcome findings must be a JSON array", wantSuggestion: "Pass findings as a JSON array"},
		{name: "findings null", data: map[string]any{"findings": nil}, wantMsg: "review-outcome needs data {findings}", wantSuggestion: "Pass at least one answered finding. The stored outcome is unchanged."},
		{name: "duplicate id", data: map[string]any{"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceAccepted), outcomeFinding("f-0b77d2c4", outcomeChoiceRejected), outcomeFinding("f-9d01aa42", outcomeChoiceStop)}}, wantMsg: `review-outcome findings[2].id "f-9d01aa42" repeats findings[0].id`, wantSuggestion: `Pass each finding id once. Remove the second "f-9d01aa42" entry.`},
		{name: "unknown key", data: map[string]any{"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)}, "round": float64(5)}, wantMsg: `review-outcome data has unknown key "round"`, wantSuggestion: `Remove "round". The only allowed key is findings.`},
		{name: "over 200 findings", data: map[string]any{"findings": tooMany}, wantMsg: "review-outcome findings has 201 entries, max 200", wantSuggestion: "Stop and report the open findings. Do not call review-outcome."},
		{name: "entry not an object", data: map[string]any{"findings": []any{"f-9d01aa42"}}, wantMsg: "review-outcome findings[0] must be an object", wantSuggestion: allFields},
		{name: "entry unknown key", data: entry("kind", "lane"), wantMsg: `review-outcome findings[0] has unknown key "kind"`, wantSuggestion: `Remove "kind". The allowed finding keys are id, text, choice, and reason.`},
		{name: "id missing", data: entry("id", nil), wantMsg: "review-outcome findings[0] has no string id", wantSuggestion: allFields},
		{name: "text missing", data: entry("text", nil), wantMsg: "review-outcome findings[0] has no string text", wantSuggestion: allFields},
		{name: "choice missing", data: entry("choice", nil), wantMsg: "review-outcome findings[0] has no string choice", wantSuggestion: allFields},
		{name: "reason missing", data: entry("reason", nil), wantMsg: "review-outcome findings[0] has no string reason", wantSuggestion: allFields},
		{name: "reason not a string", data: entry("reason", float64(1)), wantMsg: "review-outcome findings[0] has no string reason", wantSuggestion: allFields},
		{name: "bad id", data: entry("id", "f-9D01AA42"), wantMsg: `review-outcome findings[0].id "f-9D01AA42" does not match ^f-[0-9a-f]{8}$`, wantSuggestion: "Pass the id from merge_results allIssues."},
		{name: "short id", data: entry("id", "f-9d01aa4"), wantMsg: `review-outcome findings[0].id "f-9d01aa4" does not match`, wantSuggestion: "Pass the id from merge_results allIssues."},
		{name: "bad choice", data: entry("choice", "Accepted"), wantMsg: `review-outcome findings[0].choice "Accepted" is not valid`, wantSuggestion: "Use accepted, rejected, or stop."},
		{name: "text over 200 runes", data: entry("text", strings.Repeat("é", maxOutcomeFieldRunes+1)), wantMsg: "review-outcome findings[0].text has 201 characters, max 200", wantSuggestion: "Shorten the text to 200 characters."},
		{name: "reason over 200 runes", data: entry("reason", strings.Repeat("a", maxOutcomeFieldRunes+1)), wantMsg: "review-outcome findings[0].reason has 201 characters, max 200", wantSuggestion: "Shorten the text to 200 characters."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := seedPlanRun(t)
			// Store an outcome first, so the test proves a rejected call
			// leaves the stored outcome unchanged.
			if _, err := planMark(dir, dir, PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": []any{outcomeFinding("f-0b77d2c4", outcomeChoiceRejected)}}}); err != nil {
				t.Fatalf("planMark(review-outcome) seed: %v", err)
			}
			before := readSoleStateFileBytes(t, dir)

			_, err := planMark(dir, dir, PlanMarkIn{Marker: "review-outcome", Data: tt.data})
			if err == nil {
				t.Fatal("planMark(review-outcome) = nil error, want an error")
			}
			var domainErr *mcpserver.DomainError
			if !errors.As(err, &domainErr) {
				t.Fatalf("error type = %T, want *mcpserver.DomainError: %v", err, err)
			}
			if !strings.Contains(domainErr.Msg, tt.wantMsg) {
				t.Errorf("Msg = %q, want substring %q", domainErr.Msg, tt.wantMsg)
			}
			if domainErr.Suggestion == "" || !strings.Contains(domainErr.Suggestion, tt.wantSuggestion) {
				t.Errorf("Suggestion = %q, want non-empty with substring %q", domainErr.Suggestion, tt.wantSuggestion)
			}
			if after := readSoleStateFileBytes(t, dir); string(before) != string(after) {
				t.Errorf("state file changed after a rejected review-outcome call:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// assertReviewRoundDomainError fails unless err is a *mcpserver.DomainError
// whose Msg contains wantMsg and whose Suggestion is non-empty and contains
// wantSuggestion.
func assertReviewRoundDomainError(t *testing.T, err error, wantMsg, wantSuggestion string) {
	t.Helper()
	if err == nil {
		t.Fatal("planMark(review-round) = nil error, want an error")
	}
	var domainErr *mcpserver.DomainError
	if !errors.As(err, &domainErr) {
		t.Fatalf("error type = %T, want *mcpserver.DomainError: %v", err, err)
	}
	if !strings.Contains(domainErr.Msg, wantMsg) {
		t.Errorf("Msg = %q, want substring %q", domainErr.Msg, wantMsg)
	}
	if domainErr.Suggestion == "" {
		t.Error("Suggestion is empty, want non-empty")
	}
	if !strings.Contains(domainErr.Suggestion, wantSuggestion) {
		t.Errorf("Suggestion = %q, want substring %q", domainErr.Suggestion, wantSuggestion)
	}
}

// ---------------------------------------------------------------------------
// plan_explore_prepare tests
// ---------------------------------------------------------------------------

// TestPlanExplorePrepare_TempdirPattern verifies buildExplorePack writes its
// manifest into a fresh sdlc-explore-<slug>-XXXXXX tempdir (the pattern the
// GC sweep in internal/state matches on), and that the manifest is valid
// JSON with a non-negative scope-hint count.
func TestPlanExplorePrepare_TempdirPattern(t *testing.T) {
	redirectTempManifests(t) // keep the sdlc-explore-* dir out of the OS temp dir
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	pack := buildExplorePack(dir, dir, "", "investigate the widget rendering pipeline")
	if pack.Error != nil {
		t.Fatalf("buildExplorePack error: %s", *pack.Error)
	}
	if pack.ManifestPath == nil || pack.OutDir == nil {
		t.Fatalf("pack = %+v, want ManifestPath and OutDir populated", pack)
	}

	base := filepath.Base(*pack.OutDir)
	if !regexp.MustCompile(`^sdlc-explore-main-[A-Za-z0-9]+$`).MatchString(base) {
		t.Errorf("outDir basename %q does not match sdlc-explore-<slug>-XXXXXX pattern", base)
	}
	if filepath.Dir(*pack.ManifestPath) != *pack.OutDir {
		t.Errorf("manifestPath %q is not inside outDir %q", *pack.ManifestPath, *pack.OutDir)
	}

	data, err := os.ReadFile(*pack.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if manifest["projectRoot"] != dir {
		t.Errorf("manifest.projectRoot = %v, want %q", manifest["projectRoot"], dir)
	}
}

// TestPlanExplorePrepare_Handler verifies the plan_explore_prepare tool
// handler surfaces exactly {manifestPath} and that the file exists on disk.
func TestPlanExplorePrepare_Handler(t *testing.T) {
	redirectTempManifests(t) // keep the sdlc-explore-* dir out of the OS temp dir
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	pack := buildExplorePack(dir, dir, "", "")
	if pack.Error != nil {
		t.Fatalf("buildExplorePack error: %s", *pack.Error)
	}
	out := PlanExploreOut{ManifestPath: *pack.ManifestPath}

	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 {
		t.Fatalf("PlanExploreOut marshaled to %d keys, want exactly 1: %v", len(m), m)
	}
	if _, ok := m["manifestPath"]; !ok {
		t.Error("missing manifestPath key")
	}
	if _, err := os.Stat(out.ManifestPath); err != nil {
		t.Errorf("manifestPath does not exist on disk: %v", err)
	}
}

// ---------------------------------------------------------------------------
// plan template resolution tests
// ---------------------------------------------------------------------------

// planTemplateResolveFixture is a project-override plan template exercising
// every buildSkeletonMarkdown body-selection branch: a plain section, an
// OpenSpec-conditional section, a section with an unrecognized condition,
// and the one step-5-owned section ("Verification Scorecard"). It also
// carries a Discovery Questions and a Verification Patterns block for the
// bullet-extraction assertions.
const planTemplateResolveFixture = `# Plan Template

## Required Sections

- Summary
- OpenSpec Sync <!-- conditional: source matches openspec/changes/ -->
- Weird Condition <!-- conditional: bogus-condition -->
- Verification Scorecard

## Discovery Questions

- What is the goal?
- What are the risks?

## Verification Patterns

- Run go test ./...
- Run go vet ./...
`

// TestPlanTemplateResolve_ProjectOverride verifies that a project-override
// template at .sdlc/plan-template.md becomes the active template (instead
// of the shipped default), that its discovery questions and verification
// patterns are extracted verbatim, and that the skeleton markdown emits one
// "## <name>" heading per declared section in declaration order.
func TestPlanTemplateResolve_ProjectOverride(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	templatePath := writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.Template == nil {
		t.Fatal("Template = nil, want populated (project override present)")
	}
	if out.Template.ActiveTemplatePath != templatePath {
		t.Errorf("ActiveTemplatePath = %q, want %q", out.Template.ActiveTemplatePath, templatePath)
	}

	wantQuestions := []string{"What is the goal?", "What are the risks?"}
	if !reflect.DeepEqual(out.Template.DiscoveryQuestions, wantQuestions) {
		t.Errorf("DiscoveryQuestions = %v, want %v", out.Template.DiscoveryQuestions, wantQuestions)
	}
	wantPatterns := []string{"Run go test ./...", "Run go vet ./..."}
	if !reflect.DeepEqual(out.Template.VerificationPatterns, wantPatterns) {
		t.Errorf("VerificationPatterns = %v, want %v", out.Template.VerificationPatterns, wantPatterns)
	}

	// Skeleton heading order must match the template's declared section order.
	md := out.Template.SkeletonMarkdown
	names := []string{"Summary", "OpenSpec Sync", "Weird Condition", "Verification Scorecard"}
	prevIdx := -1
	for _, name := range names {
		idx := strings.Index(md, "## "+name)
		if idx == -1 {
			t.Fatalf("skeleton markdown missing heading %q: %s", name, md)
		}
		if idx <= prevIdx {
			t.Errorf("heading %q out of order in skeleton markdown", name)
		}
		prevIdx = idx
	}
}

// TestPlanTemplateResolve_ConditionOpenspec verifies OpenSpec-conditional
// section bodies in both directions: with fromOpenspecDirect=true the
// section is left as "[TBD]" (still to be written); otherwise it is marked
// not applicable.
func TestPlanTemplateResolve_ConditionOpenspec(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)

	outActive, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, FromOpenspecDirect: true})
	if err != nil {
		t.Fatalf("planPrepareCore (openspec active): %v", err)
	}
	if body := sectionBody(t, outActive.Template.SkeletonMarkdown, "OpenSpec Sync"); body != "[TBD]" {
		t.Errorf("OpenSpec Sync body (fromOpenspecDirect=true) = %q, want [TBD]", body)
	}

	outInactive, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore (openspec inactive): %v", err)
	}
	want := "Not applicable — no OpenSpec change"
	if body := sectionBody(t, outInactive.Template.SkeletonMarkdown, "OpenSpec Sync"); body != want {
		t.Errorf("OpenSpec Sync body (no openspec flags) = %q, want %q", body, want)
	}
}

// TestPlanPrepareSkeletonOpenspecStage verifies that OpenspecStage=true
// alone (the plan authoring and staging a new OpenSpec change, independent
// of FromOpenspecDirect) is enough to leave the OpenSpec-conditional section
// as "[TBD]", mirroring TestPlanTemplateResolve_ConditionOpenspec's
// fromOpenspecDirect case.
func TestPlanPrepareSkeletonOpenspecStage(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, OpenspecStage: true})
	if err != nil {
		t.Fatalf("planPrepareCore (openspecStage active): %v", err)
	}
	if body := sectionBody(t, out.Template.SkeletonMarkdown, "OpenSpec Sync"); body != "[TBD]" {
		t.Errorf("OpenSpec Sync body (openspecStage=true) = %q, want [TBD]", body)
	}
}

// TestPlanTemplateResolve_ConditionUnknown verifies a section whose
// condition does not start with the OpenSpec prefix gets the
// not-recognized message, quoting the condition string verbatim.
func TestPlanTemplateResolve_ConditionUnknown(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	want := fmt.Sprintf("Not applicable — condition %q not recognized", "bogus-condition")
	if body := sectionBody(t, out.Template.SkeletonMarkdown, "Weird Condition"); body != want {
		t.Errorf("Weird Condition body = %q, want %q", body, want)
	}
}

// TestPlanTemplateResolve_Lightweight verifies that Lightweight=true alone
// (independent of routing) marks step-5-owned sections ("Verification
// Scorecard") not applicable.
func TestPlanTemplateResolve_Lightweight(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeProjectPlanTemplate(t, dir, planTemplateResolveFixture)

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true, Lightweight: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	want := "Not applicable — lightweight plan"
	if body := sectionBody(t, out.Template.SkeletonMarkdown, "Verification Scorecard"); body != want {
		t.Errorf("Verification Scorecard body = %q, want %q", body, want)
	}
}

// TestPlanTemplateResolve_Routing1File verifies computeComplexityRouting's
// single-file boundary: a lone file routes to "skip" unless lightweight is
// explicitly requested, in which case it routes to "lightweight".
func TestPlanTemplateResolve_Routing1File(t *testing.T) {
	cases := []struct {
		name        string
		lightweight bool
		wantMode    string
	}{
		{"not lightweight", false, "skip"},
		{"lightweight", true, "lightweight"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routing := computeComplexityRouting(1, tc.lightweight)
			if routing.FileCount != 1 {
				t.Errorf("FileCount = %d, want 1", routing.FileCount)
			}
			if routing.PipelineMode != tc.wantMode {
				t.Errorf("PipelineMode = %q, want %q", routing.PipelineMode, tc.wantMode)
			}
		})
	}
}

// TestPlanTemplateResolve_Routing4Files verifies computeComplexityRouting's
// upper bands: 2-3 files route to "lightweight", 4+ files route to "full".
func TestPlanTemplateResolve_Routing4Files(t *testing.T) {
	cases := []struct {
		name      string
		fileCount int
		wantMode  string
	}{
		{"3 files (lightweight band)", 3, "lightweight"},
		{"4 files (full)", 4, "full"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routing := computeComplexityRouting(tc.fileCount, false)
			if routing.PipelineMode != tc.wantMode {
				t.Errorf("PipelineMode = %q, want %q", routing.PipelineMode, tc.wantMode)
			}
		})
	}
}

// TestPlanTemplateResolve_DefaultFallback verifies that with no project
// override present, the active template resolves to the shipped default
// found under ~/.claude/plugins. resolveSkillTemplate walks the real home
// directory and is cached process-wide (sync.Once), so it cannot be faked
// hermetically here; when the shipped default is not discoverable in the
// current environment (e.g. a CI runner with no plugins installed), the
// test skips rather than asserting a false result.
func TestPlanTemplateResolve_DefaultFallback(t *testing.T) {
	want := resolveSkillTemplate("plan-template-default.md")
	if want == nil {
		t.Skip("shipped default plan template not discoverable under ~/.claude/plugins in this environment")
	}

	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.Template == nil {
		t.Fatal("Template = nil, want populated (shipped default resolvable)")
	}
	if out.Template.ActiveTemplatePath != *want {
		t.Errorf("ActiveTemplatePath = %q, want shipped default %q", out.Template.ActiveTemplatePath, *want)
	}
}

// TestPlanTemplateResolve_UnreadableFallback verifies that a project
// template which fails to parse (no "## Required Sections" heading, so
// parseTemplateRequiredSectionsFull yields zero sections) falls back to the
// shipped default exactly like a read error does, and records the
// fallback warning. Skip-gated for the same reason as DefaultFallback: the
// shipped default must be discoverable under ~/.claude/plugins.
func TestPlanTemplateResolve_UnreadableFallback(t *testing.T) {
	want := resolveSkillTemplate("plan-template-default.md")
	if want == nil {
		t.Skip("shipped default plan template not discoverable under ~/.claude/plugins in this environment")
	}

	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeProjectPlanTemplate(t, dir, "# Plan Template\n\nNo required sections heading here.\n")

	out, err := runPlanPrepare(t, dir, dir, PlanPrepareIn{SkipConfigCheck: true, ResolveTemplate: true})
	if err != nil {
		t.Fatalf("planPrepareCore: %v", err)
	}
	if out.Template == nil {
		t.Fatal("Template = nil, want populated (shipped default resolvable)")
	}
	if out.Template.ActiveTemplatePath != *want {
		t.Errorf("ActiveTemplatePath = %q, want shipped default %q", out.Template.ActiveTemplatePath, *want)
	}
	wantWarning := "Project template unreadable — fell back to shipped default"
	found := false
	for _, w := range out.Template.Warnings {
		if w == wantWarning {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want to contain %q", out.Template.Warnings, wantWarning)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// writeOpenspecFixtureChange creates a minimal OpenSpec change directory with
// a proposal.md, a specs/ dir containing one spec, and a tasks.md containing
// tasksContent.
func writeOpenspecFixtureChange(t *testing.T, changeDir, tasksContent string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(changeDir, "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(changeDir, "proposal.md"), []byte("# Proposal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(changeDir, "specs", "widget.md"), []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(changeDir, "tasks.md"), []byte(tasksContent), 0o644); err != nil {
		t.Fatal(err)
	}
}

// openspecCLIStub is one canned `openspec` stub reply: stdout and exit code.
type openspecCLIStub struct {
	stdout string
	exit   int
}

// stubOpenspecCLI installs an `openspec` stub ahead of the real PATH (git
// must stay reachable for the fixtures), so plan_prepare tests never depend
// on whether the openspec CLI is installed. Replies are keyed by the
// space-joined argument list (e.g. "status --change add-widget --json"). Any
// other call answers the CLI's "change not found" error envelope with exit 1.
func stubOpenspecCLI(t *testing.T, cases map[string]openspecCLIStub) {
	t.Helper()
	binDir := t.TempDir()
	var b strings.Builder
	b.WriteString("#!/bin/sh\nargs=\"$*\"\ncase \"$args\" in\n")
	for pattern, stub := range cases {
		escaped := strings.ReplaceAll(stub.stdout, "'", `'\''`)
		fmt.Fprintf(&b, "  '%s') printf '%%s\\n' '%s'; exit %d ;;\n", pattern, escaped, stub.exit)
	}
	b.WriteString(`  *) printf '%s\n' '{"status":[{"severity":"error","code":"change_error","message":"Change not found"}]}'; exit 1 ;;` + "\n")
	b.WriteString("esac\n")
	if err := os.WriteFile(filepath.Join(binDir, "openspec"), []byte(b.String()), 0o755); err != nil {
		t.Fatalf("write openspec stub: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// pathWithoutOpenspec replaces PATH with a directory holding only a git
// symlink, so `openspec` cannot resolve while git-based fixtures still work.
func pathWithoutOpenspec(t *testing.T) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	binDir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(binDir, "git")); err != nil {
		t.Fatalf("symlink git: %v", err)
	}
	t.Setenv("PATH", binDir)
}

// openspecListStubJSON renders `openspec list --json` output listing names
// as changes (no warnings).
func openspecListStubJSON(t *testing.T, names ...string) string {
	t.Helper()
	changes := []map[string]any{}
	for _, n := range names {
		changes = append(changes, map[string]any{"name": n, "completedTasks": 0, "totalTasks": 0, "status": "no-tasks"})
	}
	b, err := json.Marshal(map[string]any{"changes": changes, "warnings": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// openspecStatusStubJSON renders `openspec status --change <name> --json`
// output (CLI 1.13.2 shape) for the spec-driven artifacts, with existing[id]
// as each artifact's absolute existingOutputPaths.
func openspecStatusStubJSON(t *testing.T, name string, existing map[string][]string) string {
	t.Helper()
	outputs := map[string]string{"proposal": "proposal.md", "specs": "specs/**/*.md", "design": "design.md", "tasks": "tasks.md"}
	artifactPaths := map[string]any{}
	artifacts := []map[string]any{}
	for _, id := range []string{"proposal", "specs", "design", "tasks"} {
		paths := existing[id]
		if paths == nil {
			paths = []string{}
		}
		artifactPaths[id] = map[string]any{"outputPath": outputs[id], "existingOutputPaths": paths}
		artifacts = append(artifacts, map[string]any{"id": id, "outputPath": outputs[id], "requires": []string{}})
	}
	b, err := json.Marshal(map[string]any{
		"changeName":    name,
		"schemaName":    "spec-driven",
		"artifactPaths": artifactPaths,
		"artifacts":     artifacts,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writeProjectPlanTemplate writes content as the project-override plan
// template at the fixed path (<dir>/paths.DataDir/plan-template.md) that
// planPrepareCore and buildTemplateResolution both read, returning the
// full path.
func writeProjectPlanTemplate(t *testing.T, dir, content string) string {
	t.Helper()
	sdlcDir := filepath.Join(dir, paths.DataDir)
	if err := os.MkdirAll(sdlcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	templatePath := filepath.Join(sdlcDir, "plan-template.md")
	if err := os.WriteFile(templatePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return templatePath
}

// sectionBody extracts the body text of a "## <name>" section from
// buildSkeletonMarkdown's output: the text between that section's heading
// and the next "## " heading, or end of string for the last section.
func sectionBody(t *testing.T, markdown, name string) string {
	t.Helper()
	marker := "## " + name + "\n\n"
	idx := strings.Index(markdown, marker)
	if idx == -1 {
		t.Fatalf("section %q not found in skeleton markdown: %s", name, markdown)
	}
	rest := markdown[idx+len(marker):]
	if end := strings.Index(rest, "\n\n##"); end != -1 {
		return rest[:end]
	}
	return strings.TrimRight(rest, "\n")
}

// listStateFiles lists the basenames of files under <root>/.sdlc/execution/.
func listStateFiles(t *testing.T, root string) []string {
	t.Helper()
	dir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// stopped marker
// ---------------------------------------------------------------------------

// stoppedTestRun is the plan run ID that the stopped-marker tests seed.
const stoppedTestRun = "plan-main-20260105T000000Z"

// stoppedTestFirstStop is the stop time that a seeded stopped run holds.
const stoppedTestFirstStop = "2020-01-02T00:00:00Z"

// stoppedTestSeed returns the state data of a seeded run: "active" has only
// skillInvoked, "stopped" adds stopped, "done" adds done.
func stoppedTestSeed(kind string) map[string]any {
	integrity := map[string]any{"skillInvoked": "2020-01-01T00:00:00Z"}
	switch kind {
	case "stopped":
		integrity["stopped"] = stoppedTestFirstStop
	case "done":
		integrity["done"] = "2020-01-02T00:00:00Z"
	}
	return map[string]any{"planIntegrity": integrity}
}

// stoppedTestIntegrity returns planIntegrity of the seeded run.
func stoppedTestIntegrity(t *testing.T, dir string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(planTestReadRun(t, dir, stoppedTestRun), &doc); err != nil {
		t.Fatal(err)
	}
	integrity, ok := doc["planIntegrity"].(map[string]any)
	if !ok {
		t.Fatalf("planIntegrity missing or wrong type: %v", doc["planIntegrity"])
	}
	return integrity
}

// TestPlanMark_Stopped_CombinationRules covers one row of the plan_mark
// combination table for the stopped marker in each case.
func TestPlanMark_Stopped_CombinationRules(t *testing.T) {
	stopOutcome := map[string]any{"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceStop)}}
	doneOnStop := "plan run " + stoppedTestRun + " is done; stopped not recorded"

	tests := []struct {
		name      string
		seed      string
		in        PlanMarkIn
		wantErr   string // planTestErrResult of the call
		wantSugg  string // Suggestion of the DomainError
		wantNext  string
		wantWarn  []string
		unchanged bool // the state file keeps its bytes
		// wantStopped: "new" (a fresh RFC 3339 time), "first" (the seeded
		// time), or "absent".
		wantStopped string
		wantOutcome bool   // reviewOutcome is stored
		wantStop    string // out.Stopped.Status; "" means out.Stopped is nil
	}{
		{name: "active run, stopped", seed: "active", in: PlanMarkIn{Marker: "stopped"},
			wantErr: "ok", wantNext: stoppedNext, wantStopped: "new", wantStop: stopStatusStamped},
		{name: "stopped run, stopped", seed: "stopped", in: PlanMarkIn{Marker: "stopped"},
			wantErr: "ok", wantNext: stoppedNext, unchanged: true, wantStopped: "first", wantStop: stopStatusKept},
		{name: "done run, stopped", seed: "done", in: PlanMarkIn{Marker: "stopped"},
			wantErr: "domain: " + doneOnStop, wantSugg: "The run is closed. Do not write stopped after done.", unchanged: true, wantStopped: "absent"},
		{name: "stopped run, done", seed: "stopped", in: PlanMarkIn{Marker: "done"},
			wantErr: "domain: plan run " + stoppedTestRun + " is stopped; done not recorded", wantSugg: "The user stopped this run. Start a new plan run.", unchanged: true, wantStopped: "first"},
		{name: "stopped run, other marker", seed: "stopped", in: PlanMarkIn{Marker: "critiqueRan"},
			wantErr: "ok", wantStopped: "first"},
		{name: "active run, review-outcome with stop", seed: "active", in: PlanMarkIn{Marker: "review-outcome", Data: stopOutcome},
			wantErr: "ok", wantNext: reviewOutcomeStopNext, wantStopped: "new", wantOutcome: true, wantStop: stopStatusStamped},
		{name: "stopped run, review-outcome with stop", seed: "stopped", in: PlanMarkIn{Marker: "review-outcome", Data: stopOutcome},
			wantErr: "ok", wantNext: reviewOutcomeStopNext, wantStopped: "first", wantOutcome: true, wantStop: stopStatusKept},
		{name: "done run, review-outcome with stop", seed: "done", in: PlanMarkIn{Marker: "review-outcome", Data: stopOutcome},
			wantErr: "ok", wantNext: reviewOutcomeStopOnDoneNext, wantWarn: []string{doneOnStop}, wantStopped: "absent", wantOutcome: true, wantStop: stopStatusNotRecorded},
		{name: "active run, review-outcome without stop", seed: "active",
			in:      PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)}}},
			wantErr: "ok", wantNext: reviewOutcomeNext, wantStopped: "absent", wantOutcome: true},
		{name: "stopped run, review-outcome without stop", seed: "stopped",
			in:      PlanMarkIn{Marker: "review-outcome", Data: map[string]any{"findings": []any{outcomeFinding("f-9d01aa42", outcomeChoiceAccepted)}}},
			wantErr: "ok", wantNext: reviewOutcomeNext, wantStopped: "first", wantOutcome: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := planTestGitRepo(t, "main")
			planTestSeedRun(t, dir, stoppedTestRun, stoppedTestSeed(tc.seed))
			before := planTestReadRun(t, dir, stoppedTestRun)

			in := tc.in
			in.RunID = stoppedTestRun
			start := time.Now().UTC().Truncate(time.Second)
			out, err := planMark(dir, dir, in)
			if got := planTestErrResult(err); got != tc.wantErr {
				t.Fatalf("result = %q, want %q", got, tc.wantErr)
			}
			if err != nil {
				if got := planTestErrSuggestion(err); got != tc.wantSugg {
					t.Errorf("Suggestion = %q, want %q", got, tc.wantSugg)
				}
			} else {
				if out.Next != tc.wantNext {
					t.Errorf("Next = %q, want %q", out.Next, tc.wantNext)
				}
				if !reflect.DeepEqual(out.Warnings, tc.wantWarn) {
					t.Errorf("Warnings = %q, want %q", out.Warnings, tc.wantWarn)
				}
				planTestCheckStopResult(t, out.Stopped, tc.wantStop, stoppedTestIntegrity(t, dir))
			}

			after := planTestReadRun(t, dir, stoppedTestRun)
			if tc.unchanged && string(after) != string(before) {
				t.Errorf("run file changed:\nbefore=%s\nafter=%s", before, after)
			}

			integrity := stoppedTestIntegrity(t, dir)
			stopped, has := integrity["stopped"]
			switch tc.wantStopped {
			case "absent":
				if has {
					t.Errorf("planIntegrity.stopped = %v, want absent", stopped)
				}
			case "first":
				if stopped != stoppedTestFirstStop {
					t.Errorf("planIntegrity.stopped = %v, want the first time %q", stopped, stoppedTestFirstStop)
				}
			case "new":
				s, _ := stopped.(string)
				at, perr := time.Parse(time.RFC3339, s)
				if perr != nil {
					t.Fatalf("planIntegrity.stopped = %v, want an RFC 3339 time: %v", stopped, perr)
				}
				if at.Before(start) || !strings.HasSuffix(s, "Z") {
					t.Errorf("planIntegrity.stopped = %q, want a UTC time at or after %s", s, start.Format(time.RFC3339))
				}
			}

			var doc map[string]any
			if err := json.Unmarshal(after, &doc); err != nil {
				t.Fatal(err)
			}
			if _, has := doc["reviewOutcome"]; has != tc.wantOutcome {
				t.Errorf("reviewOutcome stored = %v, want %v", has, tc.wantOutcome)
			}
			if tc.in.Marker == "critiqueRan" {
				if _, has := integrity["critiqueRan"]; !has {
					t.Error("planIntegrity.critiqueRan missing: a stopped run must accept other markers")
				}
			}
		})
	}
}

// planTestCheckStopResult checks out.Stopped against want (a stop status,
// or "" for nil). For "stamped" and "kept", At must be the stored
// planIntegrity.stopped; for "not recorded", At must be empty.
func planTestCheckStopResult(t *testing.T, got *PlanStopResult, want string, integrity map[string]any) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("Stopped = %+v, want nil", *got)
		}
		return
	}
	if got == nil {
		t.Fatalf("Stopped = nil, want status %q", want)
	}
	if got.Status != want {
		t.Errorf("Stopped.Status = %q, want %q", got.Status, want)
	}
	wantAt, _ := integrity["stopped"].(string)
	if want == stopStatusNotRecorded {
		wantAt = ""
	}
	if got.At != wantAt {
		t.Errorf("Stopped.At = %q, want %q", got.At, wantAt)
	}
}

// TestPlanMark_Stopped_NoRunIDAndBadIntegrity verifies a stopped call with
// no runId reaches the newest run of the branch, and that a missing
// planIntegrity, or one that is not an object, gets a new object with the
// stop time.
func TestPlanMark_Stopped_NoRunIDAndBadIntegrity(t *testing.T) {
	for name, seed := range map[string]map[string]any{
		"missing planIntegrity":    {"sessionId": "s1"},
		"planIntegrity not a map":  {"planIntegrity": "broken"},
		"planIntegrity null value": {"planIntegrity": nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := planTestGitRepo(t, "main")
			planTestSeedRun(t, dir, stoppedTestRun, seed)

			out, err := planMark(dir, dir, PlanMarkIn{Marker: "stopped"})
			if err != nil {
				t.Fatalf("planMark: %v", err)
			}
			if out.RunID != stoppedTestRun {
				t.Errorf("RunID = %q, want the newest run %q", out.RunID, stoppedTestRun)
			}
			integrity := stoppedTestIntegrity(t, dir)
			planTestCheckStopResult(t, out.Stopped, stopStatusStamped, integrity)
			if _, err := time.Parse(time.RFC3339, out.Stopped.At); err != nil {
				t.Errorf("Stopped.At = %q, want an RFC 3339 time: %v", out.Stopped.At, err)
			}
		})
	}
}

// TestPlanMark_StoppedNextText pins the Next text of a stopped call.
func TestPlanMark_StoppedNextText(t *testing.T) {
	if want := "Run stopped. Print the plan file path and the step. End the plan. Do not hand off the plan."; stoppedNext != want {
		t.Errorf("stoppedNext = %q, want %q", stoppedNext, want)
	}
}

// TestPlanPrepare_RunIDStoppedNotReused verifies a resume or resolveTemplate
// call with the runId of a stopped run returns "is stopped" with the new-run
// Suggestion, and leaves the run file as it is. A run with both done and
// stopped also gives "is stopped": the stopped check comes first.
func TestPlanPrepare_RunIDStoppedNotReused(t *testing.T) {
	for seedName, seed := range map[string]map[string]any{
		"stopped":          stoppedTestSeed("stopped"),
		"stopped and done": {"planIntegrity": map[string]any{"skillInvoked": "x", "stopped": "y", "done": "z"}},
	} {
		for mode, in := range map[string]PlanPrepareIn{
			"resume":          {SkipConfigCheck: true, Resume: true, RunID: stoppedTestRun},
			"resolveTemplate": {SkipConfigCheck: true, ResolveTemplate: true, RunID: stoppedTestRun},
		} {
			t.Run(seedName+"/"+mode, func(t *testing.T) {
				dir := planTestTemplateRepo(t)
				planTestSeedRun(t, dir, stoppedTestRun, seed)
				before := planTestReadRun(t, dir, stoppedTestRun)

				_, err := runPlanPrepare(t, dir, dir, in)
				if got, want := planTestErrResult(err), "domain: plan run "+stoppedTestRun+" is stopped"; got != want {
					t.Fatalf("result = %q, want %q", got, want)
				}
				if got := planTestErrSuggestion(err); got != planRunNewRunSuggestion {
					t.Errorf("Suggestion = %q, want %q", got, planRunNewRunSuggestion)
				}
				if after := planTestReadRun(t, dir, stoppedTestRun); string(after) != string(before) {
					t.Errorf("run file changed:\nbefore=%s\nafter=%s", before, after)
				}
			})
		}
	}
}

// TestPlanTools_DescriptionsNameStopped verifies the plan_mark and
// plan_prepare descriptions name the stopped marker and its errors.
func TestPlanTools_DescriptionsNameStopped(t *testing.T) {
	s := mcpserver.New("test", "0.0.0-test")
	RegisterPlanTools(s)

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
	desc := map[string]string{}
	for _, tool := range resp.Tools {
		desc[tool.Name] = tool.Description
	}

	for tool, wants := range map[string][]string{
		"plan_mark": {
			"record a user stop (stopped)",
			"'plan run <runId> is done; stopped not recorded'",
			"'plan run <runId> is stopped; done not recorded'",
			"A stop choice also stamps planIntegrity.stopped in the same write",
		},
		"plan_prepare": {"DomainError 'plan run <runId> is stopped' for a stopped run"},
	} {
		for _, want := range wants {
			if !strings.Contains(desc[tool], want) {
				t.Errorf("%s description does not contain %q", tool, want)
			}
		}
	}

	f, _ := reflect.TypeOf(PlanMarkIn{}).FieldByName("Marker")
	if d := f.Tag.Get("jsonschema_description"); !strings.Contains(d, `"stopped" stamps the time of a user stop. Refused on a done run`) {
		t.Errorf("PlanMarkIn.Marker description does not name stopped: %q", d)
	}
}
