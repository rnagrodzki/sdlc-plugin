package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/pipeline"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

// ---------------------------------------------------------------------------
// ship_prepare tests
// ---------------------------------------------------------------------------

// checkoutBranch creates and switches to a new branch, avoiding the
// "You are on the default branch" warning that a main-branch fixture would
// otherwise trigger (gitx.DefaultBranch falls back to the local "main" branch
// when no origin remote exists).
func checkoutBranch(t *testing.T, dir, name string) {
	t.Helper()
	cmd := exec.Command("git", "checkout", "-b", name)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b %s: %s: %v", name, out, err)
	}
}

// TestShipPrepare_StateInit verifies the happy-path shape: zero errors, a
// merged flags/sources map, and a state file written with the config-driven
// step scaffold (one entry per configured step — here the built-in default
// steps) plus the fields cmdInit/initState stamp (version, startedAt,
// branch, worktree, flags, steps, decisions, deferredFindings, sessionId).
func TestShipPrepare_StateInit(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/my-feature")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{
		SkipConfigCheck: true,
		HasPlan:         false,
		SessionID:       "sess-123",
	})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if out.StateFile == "" {
		t.Fatal("StateFile is empty, want a written path")
	}
	if out.Branch != "feat/my-feature" {
		t.Errorf("Branch = %q, want %q", out.Branch, "feat/my-feature")
	}
	if out.Worktree != dir {
		t.Errorf("Worktree = %q, want %q", out.Worktree, dir)
	}
	if len(out.PrunedOrphans) != 0 {
		t.Errorf("PrunedOrphans = %v, want empty (no pre-existing state files)", out.PrunedOrphans)
	}

	wantStateDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	if filepath.Dir(out.StateFile) != wantStateDir {
		t.Errorf("StateFile dir = %q, want %q", filepath.Dir(out.StateFile), wantStateDir)
	}

	// Default-derived flags/sources sanity check.
	if src, ok := out.Sources["steps"]; !ok || src != "default" {
		t.Errorf("Sources[steps] = %q, want %q", src, "default")
	}
	if v, _ := out.Flags["bump"].(string); v != "patch" {
		t.Errorf("Flags[bump] = %v, want %q", out.Flags["bump"], "patch")
	}

	// Verify the on-disk state file shape.
	raw, err := os.ReadFile(out.StateFile)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unmarshal state file: %v", err)
	}

	wantKeys := []string{
		"version", "startedAt", "branch", "worktree", "flags", "steps",
		"decisions", "deferredFindings", "sessionId",
	}
	for _, k := range wantKeys {
		if _, ok := data[k]; !ok {
			t.Errorf("state file missing key: %s", k)
		}
	}
	if data["sessionId"] != "sess-123" {
		t.Errorf("sessionId = %v, want %q", data["sessionId"], "sess-123")
	}
	if data["branch"] != "feat/my-feature" {
		t.Errorf("branch = %v, want %q", data["branch"], "feat/my-feature")
	}
	// Default steps come from shipmeta.ShipBuiltInDefaults.Steps (6 entries),
	// plus the received-review entry that ship_prepare seeds after review.
	steps, ok := data["steps"].([]any)
	if !ok || len(steps) != 7 {
		t.Fatalf("steps = %v, want a 7-entry array", data["steps"])
	}
	first, _ := steps[0].(map[string]any)
	if first["name"] != "execute" || first["status"] != "pending" || first["kind"] != "tracked" {
		t.Errorf("steps[0] = %v, want {name: execute, status: pending, kind: tracked}", first)
	}

	if out.PipelineDisplay == "" {
		t.Error("PipelineDisplay is empty, want a rendered pipeline table")
	}
	if !strings.Contains(out.PipelineDisplay, "| execute |") {
		t.Errorf("PipelineDisplay = %q, want it to contain a row for %q", out.PipelineDisplay, "execute")
	}
}

// TestShipPrepare_StepScaffold_AllCanonicalSteps verifies that ship_prepare
// seeds one step entry per configured step, in configured order, correctly
// classified tracked/inline, and renders a matching PipelineDisplay table —
// exercising all 10 shipmeta.CanonicalSteps names at once (4 tracked, 6
// inline, harden included; "received-review"/"commit-fixes" are conditional-only and never
// appear in ship.steps/CanonicalSteps, so they cannot be exercised via
// config here). The state also holds the received-review entry that
// ship_prepare seeds after review (shipSeedReceivedReview), so the state
// has 11 entries: 5 tracked, 6 inline. The expected names are a literal
// list, so a wrong seed position fails here too.
func TestShipPrepare_StepScaffold_AllCanonicalSteps(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/all-canonical-steps")

	var tbl strings.Builder
	tbl.WriteString("[ship.steps]\n")
	for _, name := range shipmeta.CanonicalSteps {
		fmt.Fprintf(&tbl, "%s = true\n", name)
	}
	writeFile(t, filepath.Join(dir, ".sdlc-v2", "local.toml"), tbl.String())

	out, err := shipPrepare(dir, dir, ShipPrepareIn{
		SkipConfigCheck: true,
		SessionID:       "sess-all-steps",
	})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}

	raw, err := os.ReadFile(out.StateFile)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unmarshal state file: %v", err)
	}

	// received-review is seeded right after review; every other name keeps
	// its CanonicalSteps position.
	var wantNames []string
	for _, name := range shipmeta.CanonicalSteps {
		wantNames = append(wantNames, name)
		if name == "review" {
			wantNames = append(wantNames, "received-review")
		}
	}
	want := shipSeedReceivedReview(shipmeta.InitialShipStepsFromConfig(shipmeta.CanonicalSteps))
	steps, ok := data["steps"].([]any)
	if !ok || len(steps) != len(wantNames) {
		t.Fatalf("steps = %v, want a %d-entry array", data["steps"], len(wantNames))
	}

	trackedCount, inlineCount := 0, 0
	for i, raw := range steps {
		sm, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("steps[%d] not an object: %v", i, raw)
		}
		if sm["name"] != wantNames[i] {
			t.Errorf("steps[%d].name = %v, want %q (config order preserved)", i, sm["name"], wantNames[i])
		}
		if sm["status"] != "pending" {
			t.Errorf("steps[%d].status = %v, want %q", i, sm["status"], "pending")
		}
		wantKind := "inline"
		if shipmeta.IsTrackedShipStep(wantNames[i]) {
			wantKind = "tracked"
		}
		if sm["kind"] != wantKind {
			t.Errorf("steps[%d].kind = %v, want %q", i, sm["kind"], wantKind)
		}
		switch sm["kind"] {
		case "tracked":
			trackedCount++
		case "inline":
			inlineCount++
		}
	}
	if trackedCount != 5 || inlineCount != 6 {
		t.Errorf("tracked/inline split = %d/%d, want 5/6", trackedCount, inlineCount)
	}

	wantTable := pipeline.PipelineTable(configStepsFromScaffold(want))
	if out.PipelineDisplay != wantTable {
		t.Errorf("PipelineDisplay = %q, want %q", out.PipelineDisplay, wantTable)
	}
	for _, name := range shipmeta.CanonicalSteps {
		if !strings.Contains(out.PipelineDisplay, "| "+name+" |") {
			t.Errorf("PipelineDisplay missing row for %q:\n%s", name, out.PipelineDisplay)
		}
	}
}

// TestShipSeedReceivedReview pins the pure seed function: one entry right
// after review, none without review, and the input slice stays untouched.
func TestShipSeedReceivedReview(t *testing.T) {
	t.Run("seeds right after review", func(t *testing.T) {
		in := shipmeta.InitialShipStepsFromConfig([]string{"execute", "review", "pr"})
		got := shipSeedReceivedReview(in)

		wantNames := []string{"execute", "review", "received-review", "pr"}
		if len(got) != len(wantNames) {
			t.Fatalf("len(got) = %d, want %d: %+v", len(got), len(wantNames), got)
		}
		for i, name := range wantNames {
			if got[i].Name != name {
				t.Errorf("got[%d].Name = %q, want %q", i, got[i].Name, name)
			}
		}
		rr := got[2]
		if rr.Status != "pending" || rr.Kind != "tracked" || rr.Condition == "" {
			t.Errorf("received-review = %+v, want status pending, kind tracked and a non-empty condition", rr)
		}
		if len(in) != 3 {
			t.Errorf("input slice len = %d, want 3 (input must stay unchanged)", len(in))
		}
	})

	t.Run("no review leaves steps unchanged", func(t *testing.T) {
		in := shipmeta.InitialShipStepsFromConfig([]string{"execute", "commit", "pr"})
		got := shipSeedReceivedReview(in)
		if len(got) != 3 {
			t.Fatalf("len(got) = %d, want 3: %+v", len(got), got)
		}
		for _, s := range got {
			if s.Name == "received-review" {
				t.Errorf("got a received-review entry with no review step: %+v", got)
			}
		}
	})
}

// TestShipPrepare_SeedsReceivedReview proves ship_prepare writes a pending,
// tracked received-review entry with a condition key right after review, and
// that the written state validates against ship-state.schema.json. Without a
// review step the entry is absent. received-review stays outside ValidSteps.
func TestShipPrepare_SeedsReceivedReview(t *testing.T) {
	validate := shipStateSchemaValidator(t)

	readSteps := func(t *testing.T, stateFile string) ([]map[string]any, map[string]any) {
		t.Helper()
		data := readStateData(t, stateFile)
		raw, _ := data["steps"].([]any)
		steps := make([]map[string]any, 0, len(raw))
		for _, s := range raw {
			sm, ok := s.(map[string]any)
			if !ok {
				t.Fatalf("step not an object: %v", s)
			}
			steps = append(steps, sm)
		}
		return steps, data
	}

	t.Run("review in the list", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feat/seed-received-review")

		out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, SessionID: "sess-seed"})
		if err != nil {
			t.Fatalf("shipPrepare: %v", err)
		}
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want empty", out.Errors)
		}

		steps, data := readSteps(t, out.StateFile)
		reviewIdx := -1
		for i, s := range steps {
			if s["name"] == "review" {
				reviewIdx = i
			}
		}
		if reviewIdx < 0 || reviewIdx+1 >= len(steps) {
			t.Fatalf("review not found with a successor in %v", steps)
		}
		rr := steps[reviewIdx+1]
		if rr["name"] != "received-review" || rr["status"] != "pending" || rr["kind"] != "tracked" {
			t.Errorf("entry after review = %v, want {name: received-review, status: pending, kind: tracked}", rr)
		}
		if cond, _ := rr["condition"].(string); cond == "" {
			t.Errorf("received-review has no condition: %v", rr)
		}
		if !strings.Contains(out.PipelineDisplay, "| received-review |") {
			t.Errorf("PipelineDisplay missing the received-review row:\n%s", out.PipelineDisplay)
		}
		if err := validate(data); err != nil {
			t.Errorf("seeded state does not validate against ship-state.schema.json: %v", err)
		}
	})

	t.Run("no review in the list", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feat/seed-no-review")

		out, err := shipPrepare(dir, dir, ShipPrepareIn{
			SkipConfigCheck: true,
			Steps:           []string{"commit", "pr"},
		})
		if err != nil {
			t.Fatalf("shipPrepare: %v", err)
		}
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want empty", out.Errors)
		}
		steps, data := readSteps(t, out.StateFile)
		if len(steps) != 2 {
			t.Errorf("steps = %v, want 2 entries (no seed without review)", steps)
		}
		for _, s := range steps {
			if s["name"] == "received-review" {
				t.Errorf("unexpected received-review entry without review: %v", steps)
			}
		}
		if err := validate(data); err != nil {
			t.Errorf("state does not validate against ship-state.schema.json: %v", err)
		}
	})

	t.Run("received-review stays outside ValidSteps", func(t *testing.T) {
		if slices.Contains(shipmeta.ValidSteps, "received-review") {
			t.Errorf("ValidSteps = %v, must not contain received-review", shipmeta.ValidSteps)
		}
	})
}

// TestShipPrepare_NoSessionID verifies that an empty SessionID is stamped as
// JSON null (matching lib/state.js's initState, not omitted or "").
func TestShipPrepare_NoSessionID(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/no-session")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}

	raw, err := os.ReadFile(out.StateFile)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unmarshal state file: %v", err)
	}
	if v, ok := data["sessionId"]; !ok || v != nil {
		t.Errorf("sessionId = %v, want JSON null", v)
	}
}

// TestShipPrepare_StepsFromConfig verifies that a [ship.steps] table
// configured in .sdlc-v2/local.toml is picked up with Sources["steps"] ==
// "local" (ship is not a project section, so its config lives in
// local.toml, not config.toml).
func TestShipPrepare_StepsFromConfig(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/config-steps")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), `[ship.steps]
commit = true
review = true
execute = false
archive-openspec = false
pr = false
learnings-commit = false
`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if src := out.Sources["steps"]; src != "local" {
		t.Errorf("Sources[steps] = %q, want %q", src, "local")
	}
	steps, _ := out.Flags["steps"].([]string)
	if len(steps) != 2 || steps[0] != "commit" || steps[1] != "review" {
		t.Errorf("Flags[steps] = %v, want [commit review]", out.Flags["steps"])
	}
}

// TestShipPrepare_BumpFromLocal verifies that ship.bump set in
// .sdlc-v2/local.toml wins over the default and reports Sources["bump"] ==
// "local".
func TestShipPrepare_BumpFromLocal(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/local-bump", "[ship]\nbump = \"minor\"\n", ShipPrepareIn{})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if got, _ := out.Flags["bump"].(string); got != "minor" {
		t.Errorf("Flags[bump] = %v, want %q", out.Flags["bump"], "minor")
	}
	if src := out.Sources["bump"]; src != "local" {
		t.Errorf("Sources[bump] = %q, want %q", src, "local")
	}
}

// TestShipPrepare_LocalBumpVersionPreReleaseWins verifies that
// version.preRelease keeps priority over a local ship.bump, and that its
// "config (version.preRelease)" label does not change to "local".
func TestShipPrepare_LocalBumpVersionPreReleaseWins(t *testing.T) {
	cfg := map[string]any{"bump": "minor"}
	versionCfg := map[string]any{"preRelease": "rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, cfg, versionCfg)

	if got, _ := merged["bump"].(string); got != "rc" {
		t.Errorf("Flags[bump] = %v, want %q (version.preRelease wins over local ship.bump)", merged["bump"], "rc")
	}
	if src := sources["bump"]; src != "config (version.preRelease)" {
		t.Errorf("Sources[bump] = %q, want %q", src, "config (version.preRelease)")
	}
}

// TestShipPrepare_RebaseConfigMalformedValuePassesThrough verifies that a
// config `ship.rebase` value which is neither bool nor string (a number,
// here) is still passed through verbatim into Flags["rebase"], with
// Sources["rebase"] == "local" — matching ship.js's mergeFlags, which does
// `merged.rebase = cfg.rebase` unconditionally with no type gate. Before the
// fix, Go's type-switch had no default case, so Flags["rebase"] was left
// unset (absent from the map) while Sources["rebase"] was still stamped
// "local" — a merged/sources disagreement that this test locks against
// regressing.
func TestShipPrepare_RebaseConfigMalformedValuePassesThrough(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/config-rebase")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), `[ship]
rebase = 42
`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if src := out.Sources["rebase"]; src != "local" {
		t.Errorf("Sources[rebase] = %q, want %q", src, "local")
	}
	if v, ok := out.Flags["rebase"]; !ok {
		t.Error("Flags[rebase] is absent, want the malformed config value passed through verbatim")
	} else if f, _ := v.(float64); f != 42 {
		t.Errorf("Flags[rebase] = %v, want 42", v)
	}
}

// TestShipPrepare_PrunedOrphans verifies that PrunedOrphans lists exactly the
// pre-existing ship-<slug>-*.json files that state.Write deletes: a live
// sibling, and not a completed one or a live one of another session.
func TestShipPrepare_PrunedOrphans(t *testing.T) {
	tests := []struct {
		name       string
		sibling    string
		callerSess string
		wantPruned bool
		wantOnDisk bool
	}{
		{"live sibling without sessionId", `{"sessionId": null}`, "", true, false},
		{"completed sibling", `{"pipelineStatus": "completed"}`, "", false, true},
		{"completed dry-run sibling", `{"pipelineStatus": "completed", "flags": {"dryRun": true}}`, "", true, false},
		{"live sibling of another session", `{"sessionId": "s1"}`, "s2", false, true},
		{"live sibling with sessionId, caller without", `{"sessionId": "s1"}`, "", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/orphans")

			execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
			orphan := filepath.Join(execDir, "ship-feat-orphans-20200101T000000Z.json")
			writeFile(t, orphan, tt.sibling)
			// Decoy: a different (longer) slug that merely starts with the same
			// prefix. Must NOT be reported or pruned — only exact slug matches
			// ("feat-orphans", not "feat-orphans-x") are in state.Write's prune set.
			decoy := filepath.Join(execDir, "ship-feat-orphans-x-20200101T000000Z.json")
			writeFile(t, decoy, `{"sessionId": null}`)

			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, SessionID: tt.callerSess})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			if len(out.Errors) != 0 {
				t.Fatalf("Errors = %v, want empty", out.Errors)
			}
			if tt.wantPruned {
				if len(out.PrunedOrphans) != 1 || out.PrunedOrphans[0] != orphan {
					t.Errorf("PrunedOrphans = %v, want [%s]", out.PrunedOrphans, orphan)
				}
			} else {
				if out.PrunedOrphans == nil || len(out.PrunedOrphans) != 0 {
					t.Errorf("PrunedOrphans = %#v, want a non-nil empty list", out.PrunedOrphans)
				}
				assertJSONEmptyList(t, out, "prunedOrphans")
			}
			_, statErr := os.Stat(orphan)
			if tt.wantOnDisk && statErr != nil {
				t.Errorf("sibling %s should still exist, got stat error: %v", orphan, statErr)
			}
			if !tt.wantOnDisk && !os.IsNotExist(statErr) {
				t.Errorf("sibling %s still exists, want removed (stat err = %v)", orphan, statErr)
			}
			if _, err := os.Stat(decoy); err != nil {
				t.Errorf("decoy file %s should still exist, got stat error: %v", decoy, err)
			}
		})
	}
}

// TestShipPrepare_PruneScanError verifies that a regular file at runs/ makes
// the prune scan fail with an InfraError that carries a Suggestion.
func TestShipPrepare_PruneScanError(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/scan-error")
	writeFile(t, filepath.Join(dir, paths.DataDir, paths.RunsSubdir), "not a directory")

	_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("err = %v, want *mcpserver.InfraError", err)
	}
	if !strings.Contains(infra.Msg, "scan existing ship state files") || !strings.Contains(infra.Msg, "state: readdir for prune") {
		t.Errorf("InfraError.Msg = %q, want the scan failure with the readdir error", infra.Msg)
	}
	if !strings.Contains(infra.Suggestion, "retry ship_prepare") {
		t.Errorf("InfraError.Suggestion = %q, want a retry hint", infra.Suggestion)
	}
	assertInfraReaddirCause(t, infra)
}

// assertInfraReaddirCause checks that infra.Cause wraps the *fs.PathError of
// the failed runs/ ReadDir, with cause syscall.ENOTDIR (runs/ is a regular
// file in the test setup).
func assertInfraReaddirCause(t *testing.T, infra *mcpserver.InfraError) {
	t.Helper()
	var pathErr *fs.PathError
	if !errors.As(infra.Cause, &pathErr) {
		t.Fatalf("InfraError.Cause = %v, want it to wrap *fs.PathError", infra.Cause)
	}
	if !errors.Is(infra.Cause, syscall.ENOTDIR) {
		t.Fatalf("InfraError.Cause = %v, want it to wrap syscall.ENOTDIR", infra.Cause)
	}
}

// assertJSONEmptyList checks that v serializes key as the JSON list [] and
// not as null or a missing key.
func assertJSONEmptyList(t *testing.T, v any, key string) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	got, ok := m[key]
	if !ok || string(got) != "[]" {
		t.Fatalf("JSON %s = %s (present %v), want []", key, got, ok)
	}
}

// TestShipPrepare_OnDefaultBranchWarning verifies the default-branch warning
// fires when staying on "main" (gitx.DefaultBranch resolves to the local
// "main" branch since the fixture has no origin remote).
func TestShipPrepare_OnDefaultBranchWarning(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	// Steps excludes "pr" so this exercises only the informational warning,
	// not the KD-1 hard gate (TestShipPrepare_DefaultBranchPushHardGate
	// covers that — default steps include "pr" and would otherwise collide
	// with this test's default-branch setup).
	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Steps: []string{"commit"}})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	found := false
	for _, w := range out.Warnings {
		if w == `You are on the default branch "main". Ship pipelines should run on feature branches.` {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want a default-branch warning", out.Warnings)
	}
}

// TestShipPrepare_DefaultBranchPushHardGate verifies KD-1's server-side hard
// gate: running on main with the default steps (which include "pr", the
// step that performs the git push) returns a DomainError instead of the
// soft warning TestShipPrepare_OnDefaultBranchWarning exercises. No
// automation.push config can override this — the gate is unconditional.
func TestShipPrepare_DefaultBranchPushHardGate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err == nil {
		t.Fatal("shipPrepare: want DomainError for pr step on default branch, got nil error")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
}

// TestShipPrepare_DefaultBranchNoPRStepAllowed verifies the hard gate is
// scoped to the "pr" step specifically: a default-branch run that excludes
// "pr" from steps never pushes, so nothing is gated.
func TestShipPrepare_DefaultBranchNoPRStepAllowed(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Steps: []string{"commit"}})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
}

// TestShipPrepare_FeatureBranchPushAllowed verifies the hard gate does not
// fire on a feature branch, even with the default steps (including "pr").
func TestShipPrepare_FeatureBranchPushAllowed(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feature/x")

	_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
}

// TestShipPushGateBaseBranch covers the KD-1 push gate's extension to a
// configured [git] baseBranch, alongside the existing hardcoded main/master
// coverage: the gate must fire the same *mcpserver.DomainError, with the
// same message/suggestion shape, whether it's triggered by main/master or by
// a configured baseBranch — and must NOT fire merely because a baseBranch is
// configured while the current branch is something else.
func TestShipPushGateBaseBranch(t *testing.T) {
	wantDomainErr := func(t *testing.T, err error, branch string) {
		t.Helper()
		if err == nil {
			t.Fatalf("shipPrepare: want DomainError for pr step on branch %q, got nil error", branch)
		}
		domainErr, ok := err.(*mcpserver.DomainError)
		if !ok {
			t.Fatalf("expected DomainError, got %T: %v", err, err)
		}
		wantMsg := fmt.Sprintf("ship cannot run the \"pr\" step on default branch %q — pushing to main/master is never auto-approved", branch)
		if domainErr.Msg != wantMsg {
			t.Errorf("Msg = %q, want %q", domainErr.Msg, wantMsg)
		}
		wantSuggestion := "Switch to a feature branch, or remove \"pr\" from --steps/ship.steps if you don't intend to push."
		if domainErr.Suggestion != wantSuggestion {
			t.Errorf("Suggestion = %q, want %q", domainErr.Suggestion, wantSuggestion)
		}
	}

	t.Run("configured baseBranch matching current branch fires the gate", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "develop")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "[git]\nbaseBranch = \"develop\"\n")

		_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
		wantDomainErr(t, err, "develop")
	})

	t.Run("main still blocked with no baseBranch configured", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")

		_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
		wantDomainErr(t, err, "main")
	})

	t.Run("configured baseBranch not matching current branch does not fire", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feature/x")
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "[git]\nbaseBranch = \"develop\"\n")

		_, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
		if err != nil {
			t.Fatalf("shipPrepare: %v", err)
		}
	})
}

func TestIsDefaultBranch(t *testing.T) {
	cases := map[string]bool{
		"main":          true,
		"master":        true,
		"feature/x":     false,
		"":              false,
		"main-ish":      false,
		"trunk":         false,
		"release/1.0.0": false,
	}
	for branch, want := range cases {
		if got := isDefaultBranch(branch); got != want {
			t.Errorf("isDefaultBranch(%q) = %v, want %v", branch, got, want)
		}
	}
}

// TestShipPrepare_KD5Gate verifies the config-version gate's blocking case:
// a JSON-era config.json with no config.toml is stale by definition (the
// TOML migration removed JSON->TOML auto-migration entirely — see
// TestShipPrepare_StaleConfigRequiresSetup), so the gate short-circuits
// using the soft style (matching plan.go/commit.go): nil Go error, a
// minimal errors-only payload naming /setup, and no state file written.
func TestShipPrepare_KD5Gate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/kd5")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.json"), `{"schemaVersion": 1}`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false})
	if err != nil {
		t.Fatalf("shipPrepare: %v (KD5 gate must return nil error with Errors populated)", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a config-version error")
	}
	if !strings.Contains(out.Errors[0], "/setup") {
		t.Errorf("Errors[0] = %q, want it to mention /setup", out.Errors[0])
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty (KD5 gate must not init state)", out.StateFile)
	}

	entries, _ := os.ReadDir(filepath.Join(dir, paths.DataDir, paths.RunsSubdir))
	if len(entries) != 0 {
		t.Errorf("execution dir has %d entries, want 0 (no state file written)", len(entries))
	}
}

// TestShipPrepare_StaleConfigRequiresSetup verifies the KD5 gate on a
// JSON-era config with no config.toml present: the TOML migration removed
// JSON->TOML auto-migration entirely (configmigrate no longer has any
// migration steps to run), so ship_prepare must report an actionable
// /setup error via the soft errors-only payload instead of silently
// migrating in place.
//
// This replaces the former TestShipPrepare_AutoMigratesStaleConfig, which
// asserted the pre-TOML behavior (auto-migrate with a config.json.bak
// backup, threaded through as a MigrationReport) — a capability that no
// longer exists once .sdlc-v2/config.toml is the only source of truth.
func TestShipPrepare_StaleConfigRequiresSetup(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/kd5-stale")

	// Legacy JSON-era config, no config.toml: must not be silently migrated.
	writeFile(t, filepath.Join(dir, paths.DataDir, "config.json"), `{"schemaVersion": 4}`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false, SessionID: "sess-stale"})
	if err != nil {
		t.Fatalf("shipPrepare: %v (KD5 gate must return nil error with Errors populated)", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a config-version error naming /setup")
	}
	if !strings.Contains(out.Errors[0], "/setup") {
		t.Errorf("Errors[0] = %q, want it to mention /setup", out.Errors[0])
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty (stale config must not init state)", out.StateFile)
	}
}

// TestShipPrepare_MissingConfig verifies the KD5 gate's missing-config case:
// a project that never ran /setup gets an actionable error naming /setup in
// the soft errors-only payload, rather than a generic or silent failure.
func TestShipPrepare_MissingConfig(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/kd5-missing")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false})
	if err != nil {
		t.Fatalf("shipPrepare: %v (KD5 gate must return nil error with Errors populated)", err)
	}
	if len(out.Errors) != 1 || !strings.Contains(out.Errors[0], "/setup") {
		t.Fatalf("Errors = %v, want a single error mentioning /setup", out.Errors)
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty", out.StateFile)
	}
}

// TestShipPrepare_CurrentConfig_NoExtraIO verifies the KD5 gate's no-op
// case: an already-current config is not touched at all — no .bak backup.
func TestShipPrepare_CurrentConfig_NoExtraIO(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/kd5-current")

	configPath := filepath.Join(dir, paths.DataDir, "config.toml")
	writeFile(t, configPath, "")
	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "")
	before, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false, SessionID: "sess-current"})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if _, statErr := os.Stat(configPath + ".bak"); statErr == nil {
		t.Error("config.toml.bak written for an already-current config; want zero extra I/O")
	}

	after, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("config.toml mtime changed (%v -> %v), want untouched", before.ModTime(), after.ModTime())
	}
}

// TestShipPrepare_ExecuteWithoutPlan verifies the execute-without-plan
// validation: hasPlan + "execute" in the resolved step list, but no plan
// file, is an error (source: ship.js R72/C19, #505).
func TestShipPrepare_ExecuteWithoutPlan(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/no-plan")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{
		SkipConfigCheck: true,
		HasPlan:         true,
		Steps:           []string{"execute", "commit"},
		PlanFile:        "",
	})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want an execute-without-plan error")
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty (validation errors block state init)", out.StateFile)
	}
}

// TestShipPrepare_InvalidReviewThreshold verifies that a ship.reviewThreshold
// outside dimensions.ValidSeverities is a hard error that blocks state init,
// while every valid severity — "info" included — is accepted, and an unset
// value resolves to the "info" default.
func TestShipPrepare_InvalidReviewThreshold(t *testing.T) {
	cases := []struct {
		name      string
		config    string // [ship] body; empty means no reviewThreshold key
		wantErr   bool
		wantValue string
		wantSrc   string
	}{
		{name: "invalid", config: `reviewThreshold = "severe"`, wantErr: true},
		{name: "uppercase", config: `reviewThreshold = "LOW"`, wantErr: true},
		{name: "info", config: `reviewThreshold = "info"`, wantValue: "info", wantSrc: "local"},
		{name: "low", config: `reviewThreshold = "low"`, wantValue: "low", wantSrc: "local"},
		{name: "unset", config: "", wantValue: "info", wantSrc: "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/threshold-"+tc.name)
			writeFile(t, filepath.Join(dir, ".sdlc-v2", "local.toml"),
				"[ship]\nsteps = { commit = true, pr = true, execute = false, review = false, archive-openspec = false, learnings-commit = false }\n"+tc.config+"\n")

			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}

			var thresholdErrs []string
			for _, e := range out.Errors {
				if strings.Contains(e, "reviewThreshold") {
					thresholdErrs = append(thresholdErrs, e)
				}
			}
			if !tc.wantErr {
				if len(thresholdErrs) != 0 {
					t.Fatalf("Errors = %v, want no reviewThreshold error", out.Errors)
				}
				if got := out.Flags["reviewThreshold"]; got != tc.wantValue {
					t.Errorf("Flags[reviewThreshold] = %v, want %q", got, tc.wantValue)
				}
				if got := out.Sources["reviewThreshold"]; got != tc.wantSrc {
					t.Errorf("Sources[reviewThreshold] = %q, want %q", got, tc.wantSrc)
				}
				return
			}
			if len(thresholdErrs) == 0 {
				t.Fatalf("Errors = %v, want a reviewThreshold error", out.Errors)
			}
			for _, sev := range dimensions.ValidSeverities {
				if !strings.Contains(thresholdErrs[0], sev) {
					t.Errorf("error %q does not list valid severity %q", thresholdErrs[0], sev)
				}
			}
			if out.StateFile != "" {
				t.Errorf("StateFile = %q, want empty (validation errors block state init)", out.StateFile)
			}
			matches, _ := filepath.Glob(filepath.Join(dir, paths.DataDir, paths.RunsSubdir, "ship-*.json"))
			if len(matches) != 0 {
				t.Errorf("ship state files = %v, want none", matches)
			}
		})
	}
}

// TestShipPrepare_InvalidStep verifies that a CLI-supplied unrecognized step
// is a hard error, while the reserved terminal step "cleanup" is always
// rejected regardless of source.
func TestShipPrepare_InvalidStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/bad-step")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{
		SkipConfigCheck: true,
		Steps:           []string{"commit", "cleanup"},
	})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a reserved-step error for \"cleanup\"")
	}
}

// TestShipPrepare_ConditionalStepRejected verifies that the conditional
// steps "received-review" and "commit-fixes" are a hard error from every
// source — config ship.steps, config ship.quick and --steps — and never
// a warning. Before the fix a config-sourced conditional step only warned,
// and ship_prepare seeded it as a "tracked" state entry that nothing ever
// dispatches.
func TestShipPrepare_ConditionalStepRejected(t *testing.T) {
	cases := []struct {
		name    string
		step    string
		config  string // local.toml body
		in      ShipPrepareIn
		wantSrc string
		label   string
	}{
		{
			name:    "config steps received-review",
			step:    "received-review",
			config:  "[ship.steps]\nreceived-review = true\n",
			wantSrc: "local",
			label:   "ship.steps",
		},
		{
			name:    "config steps commit-fixes",
			step:    "commit-fixes",
			config:  "[ship.steps]\ncommit-fixes = true\n",
			wantSrc: "local",
			label:   "ship.steps",
		},
		{
			name:    "config quick received-review",
			step:    "received-review",
			config:  "[ship.quick]\ncommit = true\nreceived-review = true\n",
			in:      ShipPrepareIn{Quick: true},
			wantSrc: "quick",
			label:   "ship.quick",
		},
		{
			name:    "cli commit-fixes",
			step:    "commit-fixes",
			in:      ShipPrepareIn{Steps: []string{"commit", "commit-fixes"}},
			wantSrc: "cli",
			label:   "--steps",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, fmt.Sprintf("feat/conditional-step-%d", i))
			if tc.config != "" {
				writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), tc.config)
			}

			in := tc.in
			in.SkipConfigCheck = true
			out, err := shipPrepare(dir, dir, in)
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			if got := out.Sources["steps"]; got != tc.wantSrc {
				t.Fatalf("Sources[steps] = %q, want %q", got, tc.wantSrc)
			}

			var stepErrs []string
			for _, e := range out.Errors {
				if strings.Contains(e, `"`+tc.step+`"`) {
					stepErrs = append(stepErrs, e)
				}
			}
			if len(stepErrs) != 1 {
				t.Fatalf("Errors = %v, want exactly one entry naming %q", out.Errors, tc.step)
			}
			if !strings.Contains(stepErrs[0], "conditional step") || !strings.Contains(stepErrs[0], "in "+tc.label) {
				t.Errorf("error %q, want it to call %q a conditional step in %s", stepErrs[0], tc.step, tc.label)
			}
			if !strings.Contains(stepErrs[0], "Valid values: "+strings.Join(shipmeta.ValidSteps, ", ")) {
				t.Errorf("error %q does not name the allowed steps", stepErrs[0])
			}
			for _, w := range out.Warnings {
				if strings.Contains(w, tc.step) {
					t.Errorf("Warnings contains %q, want it only in Errors", w)
				}
			}
			if out.StateFile != "" {
				t.Errorf("StateFile = %q, want empty (validation errors block state init)", out.StateFile)
			}
			matches, _ := filepath.Glob(filepath.Join(dir, paths.DataDir, paths.RunsSubdir, "ship-*.json"))
			if len(matches) != 0 {
				t.Errorf("ship state files = %v, want none", matches)
			}
		})
	}
}

// shipPrepareWithLocal runs shipPrepare in a fresh git fixture on a feature
// branch, with localToml (when non-empty) written to .sdlc-v2/local.toml.
func shipPrepareWithLocal(t *testing.T, branch, localToml string, in ShipPrepareIn) ShipPrepareOut {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	if localToml != "" {
		writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), localToml)
	}
	in.SkipConfigCheck = true
	out, err := shipPrepare(dir, dir, in)
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	return out
}

// errorsContaining returns the entries of errs that contain substr.
func errorsContaining(errs []string, substr string) []string {
	var hits []string
	for _, e := range errs {
		if strings.Contains(e, substr) {
			hits = append(hits, e)
		}
	}
	return hits
}

// TestShipPrepare_StepTableDefaults verifies that a [ship.steps] table only
// turns steps on or off relative to the built-in defaults: harden = true
// gives the default steps plus harden, in the fixed pipeline order (harden
// after archive-openspec). flags.steps in the state file stays a JSON array of
// strings.
func TestShipPrepare_StepTableDefaults(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/step-table-defaults", "[ship.steps]\nharden = true\n", ShipPrepareIn{})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	want := shipmeta.OrderSteps([]string{"learnings-commit", "pr", "harden", "archive-openspec", "review", "commit", "execute"})
	got, _ := out.Flags["steps"].([]string)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Flags[steps] = %v, want %v", out.Flags["steps"], want)
	}
	if src := out.Sources["steps"]; src != "local" {
		t.Errorf("Sources[steps] = %q, want %q", src, "local")
	}

	raw, err := os.ReadFile(out.StateFile)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var data struct {
		Flags struct {
			Steps []string `json:"steps"`
		} `json:"flags"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("state flags.steps is not a JSON array of strings: %v", err)
	}
	if strings.Join(data.Flags.Steps, ",") != strings.Join(want, ",") {
		t.Errorf("state flags.steps = %v, want %v", data.Flags.Steps, want)
	}
}

// TestShipPrepare_StepsCLIOrderIgnored verifies that --steps is sorted into
// the fixed pipeline order, whatever order the caller wrote.
func TestShipPrepare_StepsCLIOrderIgnored(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/steps-cli-order", "", ShipPrepareIn{Steps: []string{"pr", "review", "commit"}})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	got, _ := out.Flags["steps"].([]string)
	if strings.Join(got, ",") != "commit,review,pr" {
		t.Errorf("Flags[steps] = %v, want [commit review pr]", out.Flags["steps"])
	}
	if src := out.Sources["steps"]; src != "cli" {
		t.Errorf("Sources[steps] = %q, want %q", src, "cli")
	}
}

// TestShipPrepare_OldStepListRejected verifies that the old list shape of
// ship.steps and ship.quick is an error that names the table to use instead.
func TestShipPrepare_OldStepListRejected(t *testing.T) {
	cases := []struct {
		name, config, want string
	}{
		{
			name:   "steps",
			config: "[ship]\nsteps = [\"commit\", \"review\"]\n",
			want: "ship.steps in .sdlc-v2/local.toml (or ~/.sdlc/local.toml) uses the old list shape (steps = [...]). " +
				"The plugin now fixes the step order, so each step is an on/off flag. " +
				"Replace the list with a [ship.steps] table, for example: [ship.steps] harden = true. " +
				"Run /setup --only ship to rewrite it.",
		},
		{
			name:   "quick",
			config: "[ship]\nquick = [\"commit\", \"review\"]\n",
			want: "ship.quick in .sdlc-v2/local.toml (or ~/.sdlc/local.toml) uses the old list shape (quick = [...]). " +
				"The plugin now fixes the step order, so each step is an on/off flag. " +
				"Replace the list with a [ship.quick] table, for example: [ship.quick] harden = true. " +
				"Run /setup --only ship to rewrite it.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := shipPrepareWithLocal(t, "feat/old-list-"+tc.name, tc.config, ShipPrepareIn{})
			if !sliceContainsStr(out.Errors, tc.want) {
				t.Errorf("Errors = %v, want it to contain %q", out.Errors, tc.want)
			}
			if out.StateFile != "" {
				t.Errorf("StateFile = %q, want empty (validation errors block state init)", out.StateFile)
			}
		})
	}
}

// TestShipPrepare_StepTableNonBool verifies that a non-bool step value is an
// error that names the key and the value.
func TestShipPrepare_StepTableNonBool(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/step-table-non-bool", "[ship.steps]\nharden = \"yes\"\n", ShipPrepareIn{})
	want := `ship.steps.harden must be true or false, got "yes". Set it to true or false in [ship.steps].`
	if !sliceContainsStr(out.Errors, want) {
		t.Errorf("Errors = %v, want it to contain %q", out.Errors, want)
	}
}

// TestShipPrepare_StepsScalarRejected verifies that a scalar ship.steps value
// is an error that names its type.
func TestShipPrepare_StepsScalarRejected(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/steps-scalar", "[ship]\nsteps = \"harden\"\n", ShipPrepareIn{})
	want := "ship.steps must be a [ship.steps] table of true/false values, got string. Run /setup --only ship to rewrite it."
	if !sliceContainsStr(out.Errors, want) {
		t.Errorf("Errors = %v, want it to contain %q", out.Errors, want)
	}
}

// TestShipStepConfigErrors_ScalarTypeNames verifies that every kind of scalar
// value of ship.steps or ship.quick names its TOML type in the error, that a
// table value gives no error, and that a missing key gives no error.
func TestShipStepConfigErrors_ScalarTypeNames(t *testing.T) {
	cases := []struct {
		name     string
		value    any
		wantType string
	}{
		{name: "string", value: "harden", wantType: "string"},
		{name: "boolean", value: true, wantType: "boolean"},
		{name: "int", value: 3, wantType: "integer"},
		{name: "int64", value: int64(3), wantType: "integer"},
		{name: "float64", value: 1.5, wantType: "float"},
		{name: "other type", value: map[string]string{}, wantType: "map[string]string"},
	}
	for _, key := range []string{"steps", "quick"} {
		for _, tc := range cases {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				want := fmt.Sprintf("ship.%[1]s must be a [ship.%[1]s] table of true/false values, got %[2]s. Run /setup --only ship to rewrite it.", key, tc.wantType)
				got := shipStepConfigErrors(map[string]any{key: tc.value}, nil)
				if len(got) != 1 || got[0] != want {
					t.Errorf("shipStepConfigErrors = %q, want [%q]", got, want)
				}
			})
		}
	}
	if got := shipStepConfigErrors(map[string]any{"steps": map[string]any{"harden": true}, "quick": map[string]any{}}, nil); len(got) != 0 {
		t.Errorf("table values: shipStepConfigErrors = %q, want none", got)
	}
	if got := shipStepConfigErrors(map[string]any{}, nil); len(got) != 0 {
		t.Errorf("no keys: shipStepConfigErrors = %q, want none", got)
	}
}

// TestShipPrepare_StepsCLIDuplicate verifies that a --steps name listed
// twice is reported once as an error.
func TestShipPrepare_StepsCLIDuplicate(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/steps-cli-duplicate", "", ShipPrepareIn{Steps: []string{"review", "review"}})
	want := `--steps lists "review" more than once. List each step once. The order does not matter.`
	if got := errorsContaining(out.Errors, "more than once"); len(got) != 1 || got[0] != want {
		t.Errorf("Errors = %v, want exactly one %q", out.Errors, want)
	}
}

// TestShipPrepare_StepTableUnknownKey verifies that a key below [ship.steps]
// that is not a step name is an error. A [ship] key written after the
// [ship.steps] header lands in that table, so the message says to move it.
func TestShipPrepare_StepTableUnknownKey(t *testing.T) {
	out := shipPrepareWithLocal(t, "feat/step-table-unknown", "[ship.steps]\ndraft = false\n", ShipPrepareIn{})
	want := `ship.steps has an unknown key "draft". Every key below the [ship.steps] header belongs to that table. Move other [ship] keys above the header.`
	if !sliceContainsStr(out.Errors, want) {
		t.Errorf("Errors = %v, want it to contain %q", out.Errors, want)
	}
}

// TestShipPrepare_QuickTable verifies that --quick runs the steps set to true
// in [ship.quick], that a missing quick table gives the "No quick profile
// defined" error, and that a non-bool quick value names ship.quick.<step>.
func TestShipPrepare_QuickTable(t *testing.T) {
	t.Run("two steps", func(t *testing.T) {
		out := shipPrepareWithLocal(t, "feat/quick-two", "[ship.quick]\nexecute = true\nreview = true\n", ShipPrepareIn{Quick: true})
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want empty", out.Errors)
		}
		got, _ := out.Flags["steps"].([]string)
		if strings.Join(got, ",") != "execute,review" {
			t.Errorf("Flags[steps] = %v, want [execute review]", out.Flags["steps"])
		}
		if src := out.Sources["steps"]; src != "quick" {
			t.Errorf("Sources[steps] = %q, want %q", src, "quick")
		}
	})
	t.Run("no quick table", func(t *testing.T) {
		out := shipPrepareWithLocal(t, "feat/quick-none", "", ShipPrepareIn{Quick: true})
		if len(errorsContaining(out.Errors, "No quick profile defined")) != 1 {
			t.Errorf("Errors = %v, want a %q error", out.Errors, "No quick profile defined")
		}
	})
	t.Run("non-bool value", func(t *testing.T) {
		out := shipPrepareWithLocal(t, "feat/quick-non-bool", "[ship.quick]\nexecute = \"yes\"\n", ShipPrepareIn{Quick: true})
		if len(errorsContaining(out.Errors, "ship.quick.execute")) != 1 {
			t.Errorf("Errors = %v, want one error naming %q", out.Errors, "ship.quick.execute")
		}
	})
}

// TestShipPrepare_BumpWithoutPRStep verifies that a CLI-supplied --bump is
// rejected when the "pr" step is skipped: version diagnostics now run inside
// pr_prepare (the standalone "version" step no longer exists), so --bump has
// nothing to feed once "pr" drops out of the resolved step list.
func TestShipPrepare_BumpWithoutPRStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/bump-no-pr")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{
		SkipConfigCheck: true,
		Steps:           []string{"commit"},
		Bump:            "minor",
	})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a --bump-without-pr-step error")
	}
	found := false
	for _, e := range out.Errors {
		if strings.Contains(e, "pr step is skipped") && strings.Contains(e, `"pr"`) {
			found = true
		}
		if strings.Contains(e, "version step") {
			t.Errorf("error still references the removed version step: %q", e)
		}
	}
	if !found {
		t.Errorf("Errors = %v, want one referencing the skipped pr step", out.Errors)
	}
}

// ---------------------------------------------------------------------------
// ship --gc tests
// ---------------------------------------------------------------------------

func intPtr(v int) *int { return &v }

// setStateFileMtime backdates a state file's mtime by age, used to simulate
// TTL expiry without waiting on real wall-clock time.
func setStateFileMtime(t *testing.T, path string, age time.Duration) {
	t.Helper()
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("Chtimes %s: %v", path, err)
	}
}

// TestShipGC_DefaultTTL verifies that with neither --ttl-days nor
// config.state.gc.ttlDays supplied, gc resolves ttlDays to the default (7)
// and prunes a stale state file belonging to a branch that no longer exists,
// while keeping a fresh one for the still-current branch.
func TestShipGC_DefaultTTL(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	stale := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, stale, `{"sessionId": null}`)
	setStateFileMtime(t, stale, 30*24*time.Hour)

	fresh := filepath.Join(execDir, "ship-main-20260901T100000Z.json")
	writeFile(t, fresh, `{"sessionId": null}`)
	setStateFileMtime(t, fresh, 1*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Action != "gc" {
		t.Fatalf("Action = %q, want %q", out.Action, "gc")
	}
	if out.Report == nil {
		t.Fatal("Report is nil, want a populated gc report")
	}
	if out.Report.TtlDays != 7 {
		t.Errorf("TtlDays = %d, want 7 (default)", out.Report.TtlDays)
	}
	if len(out.Report.Ship.Deleted) != 1 || out.Report.Ship.Deleted[0] != stale {
		t.Errorf("Ship.Deleted = %v, want [%s]", out.Report.Ship.Deleted, stale)
	}
	if len(out.Report.Ship.Kept) != 1 || out.Report.Ship.Kept[0] != fresh {
		t.Errorf("Ship.Kept = %v, want [%s]", out.Report.Ship.Kept, fresh)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file %s should have been deleted", stale)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh file %s should still exist: %v", fresh, err)
	}
}

// TestShipGC_CLITTLDaysOverridesConfig verifies --ttl-days (CLI) wins over
// config.state.gc.ttlDays.
func TestShipGC_CLITTLDaysOverridesConfig(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), `[state.gc]
ttlDays = 30
`)

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	f := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, f, `{"sessionId": null}`)
	setStateFileMtime(t, f, 2*24*time.Hour) // 2 days old: stale under ttl=1, fresh under ttl=30

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true, TtlDays: intPtr(1)})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if out.Report.TtlDays != 1 {
		t.Errorf("TtlDays = %d, want 1 (CLI must win over config's 30)", out.Report.TtlDays)
	}
	if len(out.Report.Ship.Deleted) != 1 || out.Report.Ship.Deleted[0] != f {
		t.Errorf("Ship.Deleted = %v, want [%s] (CLI ttl=1 makes a 2-day-old dead-branch file stale)", out.Report.Ship.Deleted, f)
	}
}

// TestShipGC_CLITTLDaysZeroMeansImmediate verifies --ttl-days 0 is taken
// literally (instant expiry), not silently upgraded to the 7-day default.
// ship.js's ttlDays resolution uses `typeof cli.ttlDays === 'number'`, which
// is true for 0, and gcStateFiles/gcTempdirs compute ttlMs = ttlDays *
// 86400000 = 0, so ageMs < ttlMs is never true: nothing is ttl-fresh and
// only branch-liveness decides. This guards internal/state/gc.go's GC
// against reintroducing a "TTL==0 means apply the 7-day default" fallback,
// which would silently contradict Report.TtlDays == 0.
func TestShipGC_CLITTLDaysZeroMeansImmediate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	deadBranch := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, deadBranch, `{"sessionId": null}`)
	setStateFileMtime(t, deadBranch, 1*time.Second) // 1 second old: fresh under any real TTL, stale only under ttl=0

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true, TtlDays: intPtr(0)})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if out.Report.TtlDays != 0 {
		t.Errorf("TtlDays = %d, want 0 (CLI --ttl-days 0 must survive, not be upgraded to the 7-day default)", out.Report.TtlDays)
	}
	if len(out.Report.Ship.Deleted) != 1 || out.Report.Ship.Deleted[0] != deadBranch {
		t.Errorf("Ship.Deleted = %v, want [%s] (ttl=0 means nothing is ttl-fresh; dead-branch file must be pruned immediately)", out.Report.Ship.Deleted, deadBranch)
	}
}

// TestShipGC_CLITTLDaysZeroLiveBranchCutoffMath complements
// TestShipGC_CLITTLDaysZeroMeansImmediate, which only ever exercises a
// dead-branch file: state.GC's `branchDeleted` path deletes unconditionally,
// bypassing TTL entirely, so that test alone would still pass even if the
// TTL==0 cutoff arithmetic itself regressed (e.g. TTL silently defaulting
// back to 7 days). This test uses a live branch instead, with two state
// files in the same slug group: the newest is always kept regardless of TTL
// (state.GC's "never delete the newest file for a live branch" rule), so the
// only file whose fate actually depends on the TTL value is the second,
// slightly older one — 1 hour old, well inside a 7-day default (would be
// kept) but outside a true TTL=0 cutoff of "now" (must be deleted). If
// GC ever re-defaults TTL==0 to 7 days, this file would wrongly survive and
// the assertion below would catch it.
func TestShipGC_CLITTLDaysZeroLiveBranchCutoffMath(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	// Stay on the default branch ("main"): it is live per `git branch --list`.
	liveSlug := state.SlugifyBranch("main")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	newest := filepath.Join(execDir, fmt.Sprintf("ship-%s-20200101T000000Z.json", liveSlug))
	writeFile(t, newest, `{"sessionId": null}`)
	setStateFileMtime(t, newest, 1*time.Second)

	older := filepath.Join(execDir, fmt.Sprintf("ship-%s-19990101T000000Z.json", liveSlug))
	writeFile(t, older, `{"sessionId": null}`)
	setStateFileMtime(t, older, 1*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true, TtlDays: intPtr(0)})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if out.Report.TtlDays != 0 {
		t.Errorf("TtlDays = %d, want 0", out.Report.TtlDays)
	}
	if !sliceContainsStr(out.Report.Ship.Kept, newest) {
		t.Errorf("Ship.Kept = %v, want it to include newest file %s (always kept for a live branch)", out.Report.Ship.Kept, newest)
	}
	if !sliceContainsStr(out.Report.Ship.Deleted, older) {
		t.Errorf("Ship.Deleted = %v, want it to include %s (1h old must not survive a true ttl=0 cutoff, even though it would survive a wrongly-defaulted 7-day TTL)", out.Report.Ship.Deleted, older)
	}
}

// TestShipGC_ConfigTTLDaysUsedWhenNoCLI verifies config.state.gc.ttlDays is
// used when --ttl-days is not supplied.
func TestShipGC_ConfigTTLDaysUsedWhenNoCLI(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), `[state.gc]
ttlDays = 1
`)

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	f := filepath.Join(execDir, "ship-dead-branch-20200101T000000Z.json")
	writeFile(t, f, `{"sessionId": null}`)
	setStateFileMtime(t, f, 2*24*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if out.Report.TtlDays != 1 {
		t.Errorf("TtlDays = %d, want 1 (from config.state.gc.ttlDays)", out.Report.TtlDays)
	}
	if len(out.Report.Ship.Deleted) != 1 || out.Report.Ship.Deleted[0] != f {
		t.Errorf("Ship.Deleted = %v, want [%s]", out.Report.Ship.Deleted, f)
	}
}

// TestShipGC_KnownBranchesFromGit verifies knownBranches is resolved via a
// real `git branch --list` shell-out (not just the currently checked-out
// branch): a state file for a branch that exists locally but is not
// currently checked out must be kept, while one for a branch that does not
// exist at all must be pruned once stale.
func TestShipGC_KnownBranchesFromGit(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	cmd := exec.Command("git", "branch", "feat/other-branch")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git branch feat/other-branch: %s: %v", out, err)
	}
	// Still on "main" — feat/other-branch exists locally but is not checked out.

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	liveSlug := state.SlugifyBranch("feat/other-branch")
	liveFile := filepath.Join(execDir, fmt.Sprintf("ship-%s-20200101T000000Z.json", liveSlug))
	writeFile(t, liveFile, `{"sessionId": null}`)
	setStateFileMtime(t, liveFile, 30*24*time.Hour)

	deadFile := filepath.Join(execDir, "ship-totally-gone-20200101T000000Z.json")
	writeFile(t, deadFile, `{"sessionId": null}`)
	setStateFileMtime(t, deadFile, 30*24*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if !sliceContainsStr(out.Report.Ship.Kept, liveFile) {
		t.Errorf("Ship.Kept = %v, want it to include %s (branch exists locally, even if not checked out)", out.Report.Ship.Kept, liveFile)
	}
	if !sliceContainsStr(out.Report.Ship.Deleted, deadFile) {
		t.Errorf("Ship.Deleted = %v, want it to include %s (no such branch exists)", out.Report.Ship.Deleted, deadFile)
	}
}

// TestGCBranchExistsFunc_GitFailureAssumesLive pins that a failed
// `git branch --list` (here: not a git repository) yields "every branch is
// live", not "every branch is gone". Otherwise one git failure makes gc
// delete every state file.
func TestGCBranchExistsFunc_GitFailureAssumesLive(t *testing.T) {
	dir := t.TempDir() // not a git repository: git branch --list fails

	branchExists := gcBranchExistsFunc(dir)
	if branchExists == nil {
		t.Fatal("gcBranchExistsFunc returned nil, want a non-nil func")
	}
	if !branchExists("any-branch") {
		t.Error(`branchExists("any-branch") = false after git failure, want true (unknown liveness must not delete state)`)
	}
}

// TestGCBranchExistsFunc_UnbornHeadAssumesLive pins that an empty branch
// list (a repository with no commits yet lists no branches) is treated as
// unknown liveness, not as "every branch is gone".
func TestGCBranchExistsFunc_UnbornHeadAssumesLive(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir) // no commit: HEAD is unborn, git branch --list prints nothing

	if !gcBranchExistsFunc(dir)("main") {
		t.Error(`branchExists("main") = false on an unborn HEAD, want true`)
	}
}

// TestShipGC_BranchListFailureKeepsStateFiles is the end-to-end guard for
// gcBranchExistsFunc's failure path: a stale state file must survive gc when
// branch liveness cannot be read.
func TestShipGC_BranchListFailureKeepsStateFiles(t *testing.T) {
	dir := t.TempDir() // not a git repository

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	f := filepath.Join(execDir, "ship-some-branch-20200101T000000Z.json")
	writeFile(t, f, `{"sessionId": null}`)
	setStateFileMtime(t, f, 30*24*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatalf("Report is nil; errors: %v", out.Errors)
	}
	if len(out.Report.Ship.Deleted) != 0 {
		t.Errorf("Ship.Deleted = %v, want none (branch liveness unknown)", out.Report.Ship.Deleted)
	}
	if _, err := os.Stat(f); err != nil {
		t.Errorf("state file %s should still exist: %v", f, err)
	}
}

// TestShipGC_BucketsByPrefix verifies stale, dead-branch files across all
// four state prefixes are each routed into their own report bucket.
func TestShipGC_BucketsByPrefix(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	execDir := filepath.Join(dir, paths.DataDir, paths.RunsSubdir)
	files := map[string]string{
		"ship":    filepath.Join(execDir, "ship-gone-20200101T000000Z.json"),
		"execute": filepath.Join(execDir, "execute-gone-20200101T000000Z.json"),
		"plan":    filepath.Join(execDir, "plan-gone-20200101T000000Z.json"),
		"commit":  filepath.Join(execDir, "commit-gone-20200101T000000Z.json"),
	}
	for _, p := range files {
		writeFile(t, p, `{"sessionId": null}`)
		setStateFileMtime(t, p, 30*24*time.Hour)
	}

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	checks := map[string]ShipGCBucket{
		"ship":    out.Report.Ship,
		"execute": out.Report.Execute,
		"plan":    out.Report.Plan,
		"commit":  out.Report.Commit,
	}
	for prefix, bucket := range checks {
		want := files[prefix]
		if len(bucket.Deleted) != 1 || bucket.Deleted[0] != want {
			t.Errorf("%s.Deleted = %v, want [%s]", prefix, bucket.Deleted, want)
		}
	}
}

// TestShipGC_ExploreTempdirsSweep verifies the exploreTempdirs bucket sweeps
// sdlc-explore-* directories under SDLC_EXPLORE_TMPDIR_OVERRIDE, applying
// the same TTL/branch-liveness rule as state files.
func TestShipGC_ExploreTempdirsSweep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	tmpDir := t.TempDir()
	t.Setenv("SDLC_EXPLORE_TMPDIR_OVERRIDE", tmpDir)

	deadDir := filepath.Join(tmpDir, "sdlc-explore-dead-branch-abc123")
	if err := os.MkdirAll(deadDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	setStateFileMtime(t, deadDir, 30*24*time.Hour)

	liveSlug := state.SlugifyBranch("main")
	liveDir := filepath.Join(tmpDir, fmt.Sprintf("sdlc-explore-%s-def456", liveSlug))
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	setStateFileMtime(t, liveDir, 30*24*time.Hour)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if !sliceContainsStr(out.Report.ExploreTempdirs.Deleted, deadDir) {
		t.Errorf("ExploreTempdirs.Deleted = %v, want it to include %s", out.Report.ExploreTempdirs.Deleted, deadDir)
	}
	if !sliceContainsStr(out.Report.ExploreTempdirs.Kept, liveDir) {
		t.Errorf("ExploreTempdirs.Kept = %v, want it to include %s", out.Report.ExploreTempdirs.Kept, liveDir)
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Errorf("dead-branch tempdir %s should have been removed", deadDir)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Errorf("live-branch tempdir %s should still exist: %v", liveDir, err)
	}
}

// TestShipGC_ExploreTempdirsEmptyIsNotNull verifies that when the tempdir
// sweep finds zero sdlc-explore-* directories, ExploreTempdirs.Deleted/Kept
// serialize as JSON [] rather than null. gcTempdirs (internal/state/gc.go)
// builds both slices by append from a nil zero-value and returns nil, nil on
// a ReadDir error, so a naive pass-through would leak that nil into the
// report — diverging from ship.js's gcTempdirs, which always emits
// {deleted: [], kept: []}.
func TestShipGC_ExploreTempdirsEmptyIsNotNull(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	// Empty override dir: gcTempdirs's ReadDir succeeds but finds nothing,
	// so both returned slices stay nil.
	tmpDir := t.TempDir()
	t.Setenv("SDLC_EXPLORE_TMPDIR_OVERRIDE", tmpDir)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Report == nil {
		t.Fatal("Report is nil")
	}
	if out.Report.ExploreTempdirs.Deleted == nil {
		t.Error("ExploreTempdirs.Deleted is nil, want non-nil empty slice (would serialize as null)")
	}
	if out.Report.ExploreTempdirs.Kept == nil {
		t.Error("ExploreTempdirs.Kept is nil, want non-nil empty slice (would serialize as null)")
	}

	b, err := json.Marshal(out.Report)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(b), "null") {
		t.Errorf("marshaled report contains null: %s", b)
	}
}

// TestShipGC_NoStateWritten verifies gc mode never initializes a ship state
// file (it is a pure prune-and-report short-circuit).
func TestShipGC_NoStateWritten(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty (gc must not init ship state)", out.StateFile)
	}
}

// TestShipGC_RespectsKD5Gate verifies gc mode does NOT bypass the
// config-version gate: ship.js's main() runs ensureConfigVersion
// unconditionally before ever checking cli.gc.
func TestShipGC_RespectsKD5Gate(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.json"), `{"schemaVersion": 1}`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v (KD5 gate must return nil error)", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a config-version error (KD5 gate must run before the gc short-circuit)")
	}
	if !strings.Contains(out.Errors[0], "/setup") {
		t.Errorf("Errors[0] = %q, want it to mention /setup", out.Errors[0])
	}
	if out.Action == "gc" {
		t.Errorf("Action = %q, want empty (KD5 gate must short-circuit before gc runs)", out.Action)
	}
}

// TestShipGC_StaleConfigRequiresSetup verifies gc mode does not bypass the
// KD5 gate's /setup error: a JSON-era config.json with no config.toml is
// stale by definition (JSON->TOML auto-migration no longer exists), so gc
// must report the error via the gc-shaped ShipPrepareOut with Action still
// empty, rather than proceeding.
//
// This replaces the former TestShipGC_AutoMigratesStaleConfig, which
// asserted the pre-TOML auto-migrate-with-backup behavior threaded through
// shipGC's return points.
func TestShipGC_StaleConfigRequiresSetup(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "config.json"), `{"schemaVersion": 4}`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: false, Gc: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v (KD5 gate must return nil error)", err)
	}
	if len(out.Errors) == 0 {
		t.Fatal("Errors is empty, want a config-version error naming /setup")
	}
	if !strings.Contains(out.Errors[0], "/setup") {
		t.Errorf("Errors[0] = %q, want it to mention /setup", out.Errors[0])
	}
	if out.Action == "gc" {
		t.Errorf("Action = %q, want empty (KD5 gate must short-circuit before gc runs)", out.Action)
	}
}

// ---------------------------------------------------------------------------
// mergeShipFlags tests
// ---------------------------------------------------------------------------

// TestMergeShipFlags_PreReleasePolicyAlwaysRC verifies that
// preReleasePolicy: "always-rc" in versionCfg overrides a non-cli bump
// (patch/minor/major) to "rc" when no explicit preRelease is set, and records
// the source as "config (version.preReleasePolicy)".
func TestMergeShipFlags_PreReleasePolicyAlwaysRC(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "always-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "rc" {
		t.Errorf("Flags[bump] = %v, want %q (overridden by preReleasePolicy)", merged["bump"], "rc")
	}
	if src := sources["bump"]; src != "config (version.preReleasePolicy)" {
		t.Errorf("Sources[bump] = %q, want %q", src, "config (version.preReleasePolicy)")
	}
}

// TestMergeShipFlags_PreReleasePolicyContinueRC_NoOverride verifies that
// preReleasePolicy: "continue-rc" does NOT override bump at ship time
// (continue-rc enforcement is deferred to pr_prepare diagnostics only).
func TestMergeShipFlags_PreReleasePolicyContinueRC_NoOverride(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "continue-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, versionCfg)

	// Should resolve to the default bump (patch), not rc.
	if b, ok := merged["bump"].(string); !ok || b != "patch" {
		t.Errorf("Flags[bump] = %v, want %q (continue-rc must not override)", merged["bump"], "patch")
	}
	if src := sources["bump"]; src != "default" {
		t.Errorf("Sources[bump] = %q, want %q (policy did not fire)", src, "default")
	}
}

// TestMergeShipFlags_ExplicitPreReleaseTakesPrecedenceOverPolicy verifies
// that an explicit version.preRelease field takes precedence over
// version.preReleasePolicy, even when both are set.
func TestMergeShipFlags_ExplicitPreReleaseTakesPrecedenceOverPolicy(t *testing.T) {
	versionCfg := map[string]any{
		"preRelease":       "rc",
		"preReleasePolicy": "always-rc",
	}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "rc" {
		t.Errorf("Flags[bump] = %v, want %q", merged["bump"], "rc")
	}
	// Explicit preRelease takes precedence over policy, so source should be
	// "config (version.preRelease)", not "config (version.preReleasePolicy)".
	if src := sources["bump"]; src != "config (version.preRelease)" {
		t.Errorf("Sources[bump] = %q, want %q (preRelease must take precedence over policy)", src, "config (version.preRelease)")
	}
}

// TestMergeShipFlags_PreReleasePolicyAlwaysRC_OverridesCLI verifies that
// preReleasePolicy: "always-rc" overrides an explicit CLI bump (e.g. "patch")
// to "rc" and records the source as enforced-over-cli.
func TestMergeShipFlags_PreReleasePolicyAlwaysRC_OverridesCLI(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "always-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{Bump: "patch"}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "rc" {
		t.Errorf("Flags[bump] = %v, want %q (overridden by preReleasePolicy over cli)", merged["bump"], "rc")
	}
	if src := sources["bump"]; src != "config (version.preReleasePolicy enforced over cli)" {
		t.Errorf("Sources[bump] = %q, want %q", src, "config (version.preReleasePolicy enforced over cli)")
	}
}

// TestMergeShipFlags_PreReleasePolicyDefaultRC_NoCLI verifies that
// preReleasePolicy: "default-rc" overrides a non-cli bump to "rc" when no
// explicit CLI --bump was supplied, same as "always-rc" would.
func TestMergeShipFlags_PreReleasePolicyDefaultRC_NoCLI(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "default-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "rc" {
		t.Errorf("Flags[bump] = %v, want %q (overridden by default-rc)", merged["bump"], "rc")
	}
	if src := sources["bump"]; src != "config (version.preReleasePolicy)" {
		t.Errorf("Sources[bump] = %q, want %q", src, "config (version.preReleasePolicy)")
	}
}

// TestMergeShipFlags_PreReleasePolicyDefaultRC_CLIOverrides verifies that
// preReleasePolicy: "default-rc" leaves an explicit CLI --bump patch alone
// (CLI wins under default-rc, unlike always-rc).
func TestMergeShipFlags_PreReleasePolicyDefaultRC_CLIOverrides(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "default-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{Bump: "patch"}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "patch" {
		t.Errorf("Flags[bump] = %v, want %q (default-rc must not override an explicit cli bump)", merged["bump"], "patch")
	}
	if src := sources["bump"]; src != "cli" {
		t.Errorf("Sources[bump] = %q, want %q", src, "cli")
	}
}

// TestMergeShipFlags_PreReleasePolicyDefaultRC_CLIMinor verifies that
// preReleasePolicy: "default-rc" leaves an explicit CLI --bump minor alone.
func TestMergeShipFlags_PreReleasePolicyDefaultRC_CLIMinor(t *testing.T) {
	versionCfg := map[string]any{"preReleasePolicy": "default-rc"}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{Bump: "minor"}, map[string]any{}, versionCfg)

	if b, ok := merged["bump"].(string); !ok || b != "minor" {
		t.Errorf("Flags[bump] = %v, want %q (default-rc must not override an explicit cli bump)", merged["bump"], "minor")
	}
	if src := sources["bump"]; src != "cli" {
		t.Errorf("Sources[bump] = %q, want %q", src, "cli")
	}
}

// TestMergeShipFlags_ExecuteDispatchArgs_QualityAbsent verifies that when no
// --quality was supplied, executeDispatchArgs omits --quality entirely
// (rather than interpolating a bare/empty --quality flag) and still includes
// --wave-timeout/--wave-interval computed from the merged flags.
func TestMergeShipFlags_ExecuteDispatchArgs_QualityAbsent(t *testing.T) {
	cfg := map[string]any{"executeWaveTimeout": 900, "executeWaveInterval": 30}
	merged, _, _ := mergeShipFlags(ShipPrepareIn{}, cfg, map[string]any{})

	want := "--wave-timeout 900 --wave-interval 30"
	if got, _ := merged["executeDispatchArgs"].(string); got != want {
		t.Errorf("Flags[executeDispatchArgs] = %q, want %q", got, want)
	}
}

// TestMergeShipFlags_ExecuteDispatchArgs_QualityPresent verifies that when
// --quality was supplied via CLI, executeDispatchArgs leads with
// "--quality <value>" ahead of the wave-timeout/wave-interval flags.
func TestMergeShipFlags_ExecuteDispatchArgs_QualityPresent(t *testing.T) {
	cfg := map[string]any{"executeWaveTimeout": 900, "executeWaveInterval": 30}
	merged, _, _ := mergeShipFlags(ShipPrepareIn{Quality: "full"}, cfg, map[string]any{})

	want := "--quality full --wave-timeout 900 --wave-interval 30"
	if got, _ := merged["executeDispatchArgs"].(string); got != want {
		t.Errorf("Flags[executeDispatchArgs] = %q, want %q", got, want)
	}
}

// TestMergeShipFlags_CommitWaves_DefaultTrueNotForwarded verifies the fixed
// dead default (was false, must be true) and that an unconfigured
// ship.execute.commitWaves forwards no --commit-waves flag at all —
// execute's own top-level execute.commitWaves config must decide instead.
func TestMergeShipFlags_CommitWaves_DefaultTrueNotForwarded(t *testing.T) {
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, map[string]any{})

	if v, _ := merged["executeCommitWaves"].(bool); !v {
		t.Errorf("Flags[executeCommitWaves] = %v, want true", merged["executeCommitWaves"])
	}
	if src := sources["executeCommitWaves"]; src != "default" {
		t.Errorf("Sources[executeCommitWaves] = %q, want %q", src, "default")
	}
	if got, _ := merged["executeDispatchArgs"].(string); strings.Contains(got, "--commit-waves") {
		t.Errorf("executeDispatchArgs = %q, want no --commit-waves for an unconfigured default", got)
	}
}

// TestMergeShipFlags_CommitWaves_ConfigForwarded verifies that an explicitly
// configured ship.execute.commitWaves is both merged with source "local"
// and forwarded as --commit-waves in executeDispatchArgs.
func TestMergeShipFlags_CommitWaves_ConfigForwarded(t *testing.T) {
	cfg := map[string]any{"execute": map[string]any{"commitWaves": false}}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, cfg, map[string]any{})

	if v, _ := merged["executeCommitWaves"].(bool); v {
		t.Errorf("Flags[executeCommitWaves] = %v, want false", merged["executeCommitWaves"])
	}
	if src := sources["executeCommitWaves"]; src != "local" {
		t.Errorf("Sources[executeCommitWaves] = %q, want %q", src, "local")
	}
	want := "--wave-timeout 1800 --wave-interval 60 --commit-waves false"
	if got, _ := merged["executeDispatchArgs"].(string); got != want {
		t.Errorf("executeDispatchArgs = %q, want %q", got, want)
	}
}

// TestMergeShipFlags_CommitWaves_InvalidType verifies the wrong-typed-value
// path: the dead default's fix must land here too (defaults to true, not
// false), and an invalid type never sets source to "local", so it is never
// forwarded to execute.
func TestMergeShipFlags_CommitWaves_InvalidType(t *testing.T) {
	cfg := map[string]any{"execute": map[string]any{"commitWaves": "nope"}}
	merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, cfg, map[string]any{})

	if v, _ := merged["executeCommitWaves"].(bool); !v {
		t.Errorf("Flags[executeCommitWaves] = %v, want true", merged["executeCommitWaves"])
	}
	if src := sources["executeCommitWaves"]; src != "default" {
		t.Errorf("Sources[executeCommitWaves] = %q, want %q", src, "default")
	}
	if invalid, _ := merged["commitWavesInvalidType"].(bool); !invalid {
		t.Error("Flags[commitWavesInvalidType] = false, want true")
	}
	if got, _ := merged["executeDispatchArgs"].(string); strings.Contains(got, "--commit-waves") {
		t.Errorf("executeDispatchArgs = %q, want no --commit-waves for an invalid-type config value", got)
	}
}

// TestShipPrepare_CommitWavesInvalidTypeWarns verifies the warning text at
// the shipPrepare level says "defaulting to true", matching the dead
// default's fix — it previously said "defaulting to false", which was wrong
// twice over: the merged default is true, and the warning must describe it.
func TestShipPrepare_CommitWavesInvalidTypeWarns(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), `[ship.execute]
commitWaves = "nope"
`)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, Steps: []string{"commit"}})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	want := "execute.commitWaves in ship config is not a boolean — value ignored, defaulting to true. Set it to true or false explicitly."
	found := false
	for _, w := range out.Warnings {
		if w == want {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want to contain %q", out.Warnings, want)
	}
}

// TestMergeShipFlags_ReviewThreshold_ConfigOverDefault pins the precedence of
// ship.reviewThreshold: a configured value wins and reports source "local";
// an absent or empty value falls back to the built-in default and reports
// source "default". The default's value is pinned separately by
// TestShippedReviewThresholdDefaultsAgree in internal/config.
func TestMergeShipFlags_ReviewThreshold_ConfigOverDefault(t *testing.T) {
	def := shipmeta.ShipBuiltInDefaults.ReviewThreshold
	cases := []struct {
		name       string
		cfg        map[string]any
		wantValue  string
		wantSource string
	}{
		{"configured value wins over the default", map[string]any{"reviewThreshold": "critical"}, "critical", "local"},
		{"absent key falls back to the default", map[string]any{}, def, "default"},
		{"empty string falls back to the default", map[string]any{"reviewThreshold": ""}, def, "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, sources, _ := mergeShipFlags(ShipPrepareIn{}, tc.cfg, map[string]any{})
			if got, _ := merged["reviewThreshold"].(string); got != tc.wantValue {
				t.Errorf("Flags[reviewThreshold] = %q, want %q", got, tc.wantValue)
			}
			if got := sources["reviewThreshold"]; got != tc.wantSource {
				t.Errorf("Sources[reviewThreshold] = %q, want %q", got, tc.wantSource)
			}
		})
	}
}

// TestMergeShipFlags_LocalLabels pins the source label of the [ship] keys that
// are merged by mergeShipBool (auto, draft), mergeShipInt (the seven timing
// keys) and the awaitRemoteReviewers branch: a value set in the [ship] config
// reports "local" (the [ship] section lives in local.toml), and an absent key
// reports "default".
func TestMergeShipFlags_LocalLabels(t *testing.T) {
	cases := []struct {
		key string
		set any // value for the key in the [ship] config
	}{
		{"auto", true},
		{"draft", true},
		{"verifyPipelineTimeout", float64(1111)},
		{"verifyPipelineInterval", float64(22)},
		{"verifyPipelineMaxIterations", float64(33)},
		{"awaitRemoteReviewTimeout", float64(4444)},
		{"awaitRemoteReviewInterval", float64(55)},
		{"executeWaveTimeout", float64(6666)},
		{"executeWaveInterval", float64(77)},
		{"awaitRemoteReviewers", []any{"some-reviewer"}},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			_, set, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{tc.key: tc.set}, map[string]any{})
			if got := set[tc.key]; got != "local" {
				t.Errorf("Sources[%s] with the key set = %q, want %q", tc.key, got, "local")
			}
			_, absent, _ := mergeShipFlags(ShipPrepareIn{}, map[string]any{}, map[string]any{})
			if got := absent[tc.key]; got != "default" {
				t.Errorf("Sources[%s] with the key absent = %q, want %q", tc.key, got, "default")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// ship_verify_side_effect tests
// ---------------------------------------------------------------------------

// TestShipVerifySideEffect_NoSideEffectStep verifies steps with no configured
// side effect (e.g. "review") always report landed:true, reason:no-side-effect.
func TestShipVerifySideEffect_NoSideEffectStep(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "review"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if !out.Landed {
		t.Error("Landed = false, want true")
	}
	if out.Reason != "no-side-effect" {
		t.Errorf("Reason = %q, want %q", out.Reason, "no-side-effect")
	}
	if out.SideEffect != "" {
		t.Errorf("SideEffect = %q, want empty", out.SideEffect)
	}
}

// TestShipVerifySideEffect_ExpectedEcho checks the Expected field the
// renderer prints: nil when the caller passed none, the caller's value when
// one was passed. The rendered shape itself (including the "(none)" line and
// the field staying visible) is pinned by tests/integration's
// TestShipVerifySideEffect_RenderedFields.
func TestShipVerifySideEffect_ExpectedEcho(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	t.Run("no expected value", func(t *testing.T) {
		out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit"}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("shipVerifySideEffect: %v", err)
		}
		if out.Expected != nil {
			t.Errorf("Expected = %q, want nil", *out.Expected)
		}
	})

	t.Run("with expected value", func(t *testing.T) {
		const sha = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: sha}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("shipVerifySideEffect: %v", err)
		}
		if out.Expected == nil || *out.Expected != sha {
			t.Errorf("Expected = %v, want %q", out.Expected, sha)
		}
	})

	t.Run("no side effect leaves expected nil", func(t *testing.T) {
		out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "review"}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("shipVerifySideEffect: %v", err)
		}
		if out.Expected != nil {
			t.Errorf("Expected = %q, want nil", *out.Expected)
		}
	})
}

// TestShipVerifySideEffect_VersionStepHasNoSideEffect verifies the "version"
// step — its release diagnostics now run inside the pr step's pr_prepare
// call, not as a standalone step — reports landed:true, reason
// "no-side-effect", regardless of Expected, since it no longer has an entry
// in shipStepSideEffects.
func TestShipVerifySideEffect_VersionStepHasNoSideEffect(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "version", Expected: "v9.9.9"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if !out.Landed {
		t.Error("Landed = false, want true")
	}
	if out.Reason != "no-side-effect" {
		t.Errorf("Reason = %q, want %q", out.Reason, "no-side-effect")
	}
	if out.SideEffect != "" {
		t.Errorf("SideEffect = %q, want empty", out.SideEffect)
	}
}

// ---------------------------------------------------------------------------
// ship_verify_side_effect: "pr" and "commit" kinds + sideEffects journal
// ---------------------------------------------------------------------------

// stubPRForBranch replaces the shipPRForBranch seam for the duration of the
// test, restoring the original (ghx.PRForBranch) on cleanup.
func stubPRForBranch(t *testing.T, meta ghx.PRMetadata) {
	t.Helper()
	orig := shipPRForBranch
	shipPRForBranch = func(string) ghx.PRMetadata { return meta }
	t.Cleanup(func() { shipPRForBranch = orig })
}

// TestShipVerifySideEffect_PRLanded verifies the "pr" step reports
// landed:true with sideEffect "pr" when a PR exists for the branch, and
// records {kind:"pr", ref:"#<number>"} in the ship state's sideEffects
// journal.
func TestShipVerifySideEffect_PRLanded(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/pr-landed")
	statePath := shipStateInitFixture(t, dir, "feat/pr-landed")
	stubPRForBranch(t, ghx.PRMetadata{Exists: true, Number: 141, State: "OPEN"})

	fixedAt := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "pr"}, fixedNow(fixedAt))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if !out.Landed {
		t.Error("Landed = false, want true")
	}
	if out.SideEffect != "pr" {
		t.Errorf("SideEffect = %q, want %q", out.SideEffect, "pr")
	}

	data := readStateData(t, statePath)
	journal, ok := data["sideEffects"].(map[string]any)
	if !ok {
		t.Fatalf("sideEffects missing or wrong type: %#v", data["sideEffects"])
	}
	entry, ok := journal["pr"].(map[string]any)
	if !ok {
		t.Fatalf(`sideEffects["pr"] missing or wrong type: %#v`, journal["pr"])
	}
	if entry["kind"] != "pr" {
		t.Errorf(`kind = %v, want "pr"`, entry["kind"])
	}
	if entry["ref"] != "#141" {
		t.Errorf(`ref = %v, want "#141"`, entry["ref"])
	}
	if entry["verifiedAt"] != fixedAt.UTC().Format(time.RFC3339) {
		t.Errorf("verifiedAt = %v, want %v", entry["verifiedAt"], fixedAt.UTC().Format(time.RFC3339))
	}
}

// TestShipVerifySideEffect_PRNotFound verifies the "pr" step reports
// landed:false and writes no journal entry when no PR exists for the
// branch.
func TestShipVerifySideEffect_PRNotFound(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/pr-missing")
	statePath := shipStateInitFixture(t, dir, "feat/pr-missing")
	stubPRForBranch(t, ghx.PRMetadata{Exists: false})

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "pr"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if out.Landed {
		t.Error("Landed = true, want false")
	}

	data := readStateData(t, statePath)
	if journal, ok := data["sideEffects"].(map[string]any); ok {
		if _, ok := journal["pr"]; ok {
			t.Errorf(`sideEffects["pr"] present, want no entry: %#v`, journal["pr"])
		}
	}
}

// TestShipVerifySideEffect_PRClosedOrMergedNotLanded pins that only an open
// PR counts as the pr step's side effect. With no open PR, gh pr view falls
// back to the branch's newest closed or merged PR; an older PR on a reused
// branch must not make a resumed pipeline skip opening a new one.
func TestShipVerifySideEffect_PRClosedOrMergedNotLanded(t *testing.T) {
	for _, prState := range []string{"CLOSED", "MERGED"} {
		t.Run(prState, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/pr-old")
			statePath := shipStateInitFixture(t, dir, "feat/pr-old")
			stubPRForBranch(t, ghx.PRMetadata{Exists: true, Number: 7, State: prState})

			out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "pr"}, fixedNow(time.Now()))
			if err != nil {
				t.Fatalf("shipVerifySideEffect: %v", err)
			}
			if out.Landed {
				t.Errorf("Landed = true for a %s PR, want false", prState)
			}

			data := readStateData(t, statePath)
			if journal, ok := data["sideEffects"].(map[string]any); ok {
				if _, ok := journal["pr"]; ok {
					t.Errorf(`sideEffects["pr"] present, want no entry: %#v`, journal["pr"])
				}
			}
		})
	}
}

// TestShipVerifySideEffect_CommitSha_ExpectedMatch verifies the "commit"
// step reports landed:true and journals {kind:"sha", ref:<HEAD>} when
// Expected matches the current HEAD sha (the write-path: a caller who just
// produced a commit passes its own sha as Expected).
func TestShipVerifySideEffect_CommitSha_ExpectedMatch(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/sha-match")
	statePath := shipStateInitFixture(t, dir, "feat/sha-match")

	headSHA, err := shipHeadSHA(dir)
	if err != nil {
		t.Fatalf("shipHeadSHA: %v", err)
	}

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: headSHA}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if !out.Landed {
		t.Error("Landed = false, want true")
	}
	if out.SideEffect != "sha" {
		t.Errorf("SideEffect = %q, want %q", out.SideEffect, "sha")
	}

	data := readStateData(t, statePath)
	journal := data["sideEffects"].(map[string]any)
	entry := journal["commit"].(map[string]any)
	if entry["kind"] != "sha" {
		t.Errorf(`kind = %v, want "sha"`, entry["kind"])
	}
	if entry["ref"] != headSHA {
		t.Errorf("ref = %v, want %v", entry["ref"], headSHA)
	}
}

// TestShipVerifySideEffect_CommitSha_ExpectedMismatch verifies landed:false
// (and no journal write) when Expected does not match HEAD.
func TestShipVerifySideEffect_CommitSha_ExpectedMismatch(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/sha-mismatch")
	statePath := shipStateInitFixture(t, dir, "feat/sha-mismatch")

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if out.Landed {
		t.Error("Landed = true, want false")
	}

	data := readStateData(t, statePath)
	if journal, ok := data["sideEffects"].(map[string]any); ok {
		if _, ok := journal["commit"]; ok {
			t.Errorf(`sideEffects["commit"] present, want no entry: %#v`, journal["commit"])
		}
	}
}

// TestShipVerifySideEffect_CommitSha_NoBaseline verifies that a bare call
// (no Expected, no prior journal entry) reports landed:false rather than
// treating the ambient HEAD sha as verified — recording an unverified
// observation as "landed" would make begin-step's alreadyDone lie for a
// step that may never have actually run.
func TestShipVerifySideEffect_CommitSha_NoBaseline(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/sha-no-baseline")
	statePath := shipStateInitFixture(t, dir, "feat/sha-no-baseline")

	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect: %v", err)
	}
	if out.Landed {
		t.Error("Landed = true, want false (no baseline to compare HEAD against)")
	}

	data := readStateData(t, statePath)
	if journal, ok := data["sideEffects"].(map[string]any); ok {
		if _, ok := journal["commit"]; ok {
			t.Errorf(`sideEffects["commit"] present, want no entry: %#v`, journal["commit"])
		}
	}
}

// TestShipVerifySideEffect_CommitSha_ResumeConfirmsJournal verifies the
// literal "checks HEAD sha vs the previously recorded sha" resume path: once
// a journal entry exists for "commit", a later bare call (no Expected)
// reports landed:true when HEAD still matches it, and landed:false once HEAD
// has moved on.
func TestShipVerifySideEffect_CommitSha_ResumeConfirmsJournal(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/sha-resume")
	statePath := shipStateInitFixture(t, dir, "feat/sha-resume")

	headSHA, err := shipHeadSHA(dir)
	if err != nil {
		t.Fatalf("shipHeadSHA: %v", err)
	}
	// Establish the baseline via the write path (Expected supplied).
	if _, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: headSHA}, fixedNow(time.Now())); err != nil {
		t.Fatalf("shipVerifySideEffect (establish): %v", err)
	}

	// Resume check, same HEAD: confirmed.
	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect (resume, same HEAD): %v", err)
	}
	if !out.Landed {
		t.Error("Landed = false, want true (HEAD matches journaled sha)")
	}

	// A new commit lands; resume check against the stale journal entry.
	gitCommit(t, dir, "second")
	out, err = shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("shipVerifySideEffect (resume, moved HEAD): %v", err)
	}
	if out.Landed {
		t.Error("Landed = true, want false (HEAD has moved past the journaled sha)")
	}

	data := readStateData(t, statePath)
	journal := data["sideEffects"].(map[string]any)
	entry := journal["commit"].(map[string]any)
	if entry["ref"] != headSHA {
		t.Errorf("ref = %v, want unchanged %v (only landed:true calls refresh the journal)", entry["ref"], headSHA)
	}
}

// TestShipVerifySideEffect_CommitSha_SecondCommitGetsOwnKey verifies that,
// with commit twice in steps[], verifying while the second commit is in
// progress writes sideEffects["commit#2"] and leaves the first commit's
// sideEffects["commit"] entry unchanged.
func TestShipVerifySideEffect_CommitSha_SecondCommitGetsOwnKey(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	branch := "feat/sha-second-commit"
	checkoutBranch(t, dir, branch)
	statePath := shipStateInitFixture(t, dir, branch)
	setSteps(t, statePath, "commit", "harden", "commit")

	firstSHA, err := shipHeadSHA(dir)
	if err != nil {
		t.Fatalf("shipHeadSHA: %v", err)
	}
	for _, c := range []struct{ action, step string }{
		{"begin-step", "commit"}, {"complete-step", "commit"},
		{"begin-step", "harden"}, {"complete-step", "harden"},
	} {
		if c.action == "complete-step" && c.step == "commit" {
			if _, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: firstSHA}, fixedNow(time.Now())); err != nil {
				t.Fatalf("verify first commit: %v", err)
			}
		}
		if _, err := shipState(dir, dir, ShipStateIn{Action: c.action, Step: c.step, Detail: map[string]any{"branch": branch}}, fixedNow(time.Now())); err != nil {
			t.Fatalf("%s %s: %v", c.action, c.step, err)
		}
	}

	gitCommit(t, dir, "harden edits")
	secondSHA, err := shipHeadSHA(dir)
	if err != nil {
		t.Fatalf("shipHeadSHA: %v", err)
	}
	if _, err := shipState(dir, dir, ShipStateIn{Action: "begin-step", Step: "commit", Detail: map[string]any{"branch": branch}}, fixedNow(time.Now())); err != nil {
		t.Fatalf("begin-step second commit: %v", err)
	}
	out, err := shipVerifySideEffect(dir, dir, ShipVerifySideEffectIn{Step: "commit", Expected: secondSHA}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("verify second commit: %v", err)
	}
	if !out.Landed {
		t.Fatal("Landed = false, want true")
	}

	journal := readStateData(t, statePath)["sideEffects"].(map[string]any)
	if ref := journal["commit"].(map[string]any)["ref"]; ref != firstSHA {
		t.Errorf(`sideEffects["commit"].ref = %v, want first commit %v`, ref, firstSHA)
	}
	second, ok := journal["commit#2"].(map[string]any)
	if !ok {
		t.Fatalf(`sideEffects["commit#2"] missing: %#v`, journal)
	}
	if second["ref"] != secondSHA {
		t.Errorf(`sideEffects["commit#2"].ref = %v, want %v`, second["ref"], secondSHA)
	}
}

// TestShipStateSchema_SideEffectsKindEnum proves AC4's schema-level
// enforcement: ship-state.schema.json must accept a sideEffects entry with a
// valid kind ("pr"/"sha") and reject one with an unrecognized kind, via the
// enum restriction — not merely something application code happens to
// filter out.
func TestShipStateSchema_SideEffectsKindEnum(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "ship-state.schema.json"))
	if err != nil {
		t.Fatal(err)
	}

	c := jsonschema.NewCompiler()
	sch, err := c.Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	baseState := func(sideEffects map[string]any) map[string]any {
		return map[string]any{
			"version":   float64(1),
			"startedAt": "2026-03-01T12:00:00Z",
			"branch":    "feat/schema-test",
			"flags":     map[string]any{},
			"steps": []any{
				map[string]any{"name": "execute", "status": "completed"},
			},
			"sideEffects": sideEffects,
		}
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

	t.Run("valid kind accepted", func(t *testing.T) {
		doc := baseState(map[string]any{
			"pr": map[string]any{
				"kind":       "pr",
				"ref":        "42",
				"verifiedAt": "2026-03-01T12:00:00Z",
			},
		})
		if err := validate(t, doc); err != nil {
			t.Errorf("expected valid sideEffects entry to pass schema validation, got: %v", err)
		}
	})

	t.Run("unknown kind rejected", func(t *testing.T) {
		doc := baseState(map[string]any{
			"version": map[string]any{
				"kind":       "bogus",
				"ref":        "v0.22.0",
				"verifiedAt": "2026-03-01T12:00:00Z",
			},
		})
		if err := validate(t, doc); err == nil {
			t.Error("expected schema validation to reject unknown sideEffects kind, got nil error")
		}
	})

	t.Run("release-intent kind rejected", func(t *testing.T) {
		// release-intent was removed from the enum when the standalone
		// version tool was retired (its side effects now record as
		// pr/sha only); prove the schema enforces the removal.
		doc := baseState(map[string]any{
			"version": map[string]any{
				"kind":       "release-intent",
				"ref":        "minor",
				"verifiedAt": "2026-03-01T12:00:00Z",
			},
		})
		if err := validate(t, doc); err == nil {
			t.Error("expected schema validation to reject release-intent sideEffects kind, got nil error")
		}
	})
}

// TestShipBuildReportData_ReviewLedger pins the review ledger arithmetic:
// fixed counts only local-review records, deferred counts every
// deferredFindings entry by reason (a missing reason is below-threshold),
// and unaccounted is total - fixed - deferred without clamping.
func TestShipBuildReportData_ReviewLedger(t *testing.T) {
	now := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)

	t.Run("no review total", func(t *testing.T) {
		for name, data := range map[string]map[string]any{
			"no healing":            {},
			"healing without total": {"healing": map[string]any{"fixed": []any{map[string]any{"origin": "local-review"}}}},
			"non-integer total":     {"healing": map[string]any{"reviewTotal": map[string]any{"total": "7"}}},
		} {
			rd := shipBuildReportData(data, now)
			if rd.ReviewLedger != nil {
				t.Errorf("%s: ReviewLedger = %+v, want nil", name, rd.ReviewLedger)
			}
			if rd.ReviewLedgerNote != "review did not run or its total was not recorded" {
				t.Errorf("%s: ReviewLedgerNote = %q", name, rd.ReviewLedgerNote)
			}
			if rd.Healing == nil {
				t.Errorf("%s: Healing is nil, want a non-nil map", name)
			}
		}
		raw, err := json.Marshal(shipBuildReportData(map[string]any{}, now))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"reviewLedger":null`, `"healing":{}`, `"reviewLedgerNote":"review did not run or its total was not recorded"`} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("JSON %s does not contain %s", raw, want)
			}
		}
	})

	t.Run("counts", func(t *testing.T) {
		healing := map[string]any{
			"reviewTotal": map[string]any{"total": float64(10), "dimensions": float64(4)},
			"fixed": []any{
				map[string]any{"origin": "local-review", "title": "a"},
				map[string]any{"origin": "local-review", "title": "b"},
				map[string]any{"origin": "pr-comment", "title": "c"},
			},
		}
		data := map[string]any{
			"healing": healing,
			"deferredFindings": []any{
				map[string]any{"title": "d", "reason": "needs-direction"},
				map[string]any{"title": "e", "reason": "wont-fix"},
				map[string]any{"title": "f", "reason": "wont-fix"},
				map[string]any{"title": "g"}, // recorded before the reason field
			},
		}
		rd := shipBuildReportData(data, now)
		want := &ShipReviewLedger{
			Total: 10, Fixed: 2,
			DeferredByReason: map[string]int{"needs-direction": 1, "wont-fix": 2, "below-threshold": 1},
			Unaccounted:      4,
		}
		if rd.ReviewLedger == nil || rd.ReviewLedger.Total != want.Total || rd.ReviewLedger.Fixed != want.Fixed ||
			rd.ReviewLedger.Unaccounted != want.Unaccounted || fmt.Sprint(rd.ReviewLedger.DeferredByReason) != fmt.Sprint(want.DeferredByReason) {
			t.Errorf("ReviewLedger = %+v, want %+v", rd.ReviewLedger, want)
		}
		if rd.ReviewLedgerNote != "" {
			t.Errorf("ReviewLedgerNote = %q, want empty", rd.ReviewLedgerNote)
		}
		if fixed, _ := rd.Healing["fixed"].([]any); len(fixed) != 3 {
			t.Errorf("Healing = %v, want data.healing verbatim", rd.Healing)
		}
	})

	t.Run("negative unaccounted is not clamped", func(t *testing.T) {
		data := map[string]any{
			"healing": map[string]any{
				"reviewTotal": map[string]any{"total": 1},
				"fixed":       []any{map[string]any{"origin": "local-review"}, map[string]any{"origin": "local-review"}},
			},
			"deferredFindings": []any{map[string]any{"reason": "disagree"}},
		}
		rd := shipBuildReportData(data, now)
		if rd.ReviewLedger == nil || rd.ReviewLedger.Unaccounted != -2 {
			t.Errorf("ReviewLedger = %+v, want Unaccounted -2", rd.ReviewLedger)
		}
	})

	t.Run("zero total with nothing deferred", func(t *testing.T) {
		rd := shipBuildReportData(map[string]any{"healing": map[string]any{"reviewTotal": map[string]any{"total": float64(0)}}}, now)
		want := ShipReviewLedger{DeferredByReason: map[string]int{}}
		if rd.ReviewLedger == nil || rd.ReviewLedger.Total != 0 || rd.ReviewLedger.Unaccounted != 0 ||
			rd.ReviewLedger.DeferredByReason == nil || len(rd.ReviewLedger.DeferredByReason) != 0 {
			t.Errorf("ReviewLedger = %+v, want %+v", rd.ReviewLedger, want)
		}
	})
}

// ---------------------------------------------------------------------------
// deferredFindings entries with fixedInRun: the ledger, the report count and
// the report lists skip them
// ---------------------------------------------------------------------------

// shipFixedInRunFindings returns three data.deferredFindings entries for the
// skip-rule tests: the first has fixedInRun true, the second has fixedInRun
// false and the third has no fixedInRun key.
func shipFixedInRunFindings() []any {
	return []any{
		map[string]any{"severity": "low", "file": "a.go", "line": float64(1), "title": "fixed by the fix pass", "reason": "below-threshold", "deferredId": "d-1", "fixedInRun": true},
		map[string]any{"severity": "medium", "file": "b.go", "line": float64(2), "title": "open with flag false", "reason": "wont-fix", "deferredId": "d-2", "fixedInRun": false},
		map[string]any{"severity": "low", "file": "c.go", "line": float64(3), "title": "open without flag", "reason": "needs-direction", "deferredId": "d-3"},
	}
}

// shipFixedInRunHealing returns a data.healing map for a review of three
// findings, where the fix pass fixed the first of them.
func shipFixedInRunHealing() map[string]any {
	return map[string]any{
		"reviewTotal": map[string]any{"total": float64(3), "dimensions": float64(2)},
		"fixed": []any{
			map[string]any{"origin": "local-review", "severity": "low", "file": "a.go", "line": float64(1), "title": "fixed by the fix pass", "deferredId": "d-1"},
		},
	}
}

// shipFindingTitles returns the title of each object in a deferredFindings
// list, in order.
func shipFindingTitles(list []any) []string {
	titles := make([]string, 0, len(list))
	for _, e := range list {
		m, _ := e.(map[string]any)
		title, _ := m["title"].(string)
		titles = append(titles, title)
	}
	return titles
}

// TestDeferredFixedInRun pins the skip rule: only a boolean true counts. A
// false, a missing key, a nil map and a non-boolean value all mean "open".
func TestDeferredFixedInRun(t *testing.T) {
	tests := []struct {
		name string
		m    map[string]any
		want bool
	}{
		{"true", map[string]any{"fixedInRun": true}, true},
		{"false", map[string]any{"fixedInRun": false}, false},
		{"absent", map[string]any{"title": "t"}, false},
		{"nil map", nil, false},
		{"string true", map[string]any{"fixedInRun": "true"}, false},
		{"null", map[string]any{"fixedInRun": nil}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deferredFixedInRun(tt.m); got != tt.want {
				t.Errorf("deferredFixedInRun(%v) = %v, want %v", tt.m, got, tt.want)
			}
		})
	}
}

// TestOpenDeferred pins the filter that the report count and the report lists
// share: it drops an entry with fixedInRun true, keeps every other entry (an
// entry that is not an object included) in its order, and never returns nil.
func TestOpenDeferred(t *testing.T) {
	t.Run("true, false and absent", func(t *testing.T) {
		got := openDeferred(shipFixedInRunFindings())
		want := []string{"open with flag false", "open without flag"}
		if titles := shipFindingTitles(got); fmt.Sprint(titles) != fmt.Sprint(want) {
			t.Errorf("titles = %v, want %v", titles, want)
		}
	})
	t.Run("non-object entry is kept", func(t *testing.T) {
		raw := []any{"stray", map[string]any{"title": "x", "fixedInRun": true}, map[string]any{"title": "y"}}
		got := openDeferred(raw)
		if len(got) != 2 || got[0] != "stray" || shipFindingTitles(got[1:])[0] != "y" {
			t.Errorf("openDeferred = %v, want the stray entry and y", got)
		}
	})
	t.Run("nil and all fixed give an empty non-nil list", func(t *testing.T) {
		for name, raw := range map[string][]any{
			"nil":       nil,
			"empty":     {},
			"all fixed": {map[string]any{"title": "x", "fixedInRun": true}},
		} {
			got := openDeferred(raw)
			if got == nil || len(got) != 0 {
				t.Errorf("%s: openDeferred = %#v, want an empty non-nil list", name, got)
			}
		}
	})
}

// TestShipBuildReportData_SkipsFixedInRun pins the ledger and the report
// count: a finding that the fix pass fixed is counted once, under fixed, and
// not again under deferred.
// TestShipBuildReportData_HealingNotObject checks that a data.healing value
// that is not an object gives no ledger, a note and a warning that name it,
// instead of reading as absent.
func TestShipBuildReportData_HealingNotObject(t *testing.T) {
	data := map[string]any{"healing": "broken", "deferredFindings": []any{map[string]any{"title": "a"}}}
	rd := shipBuildReportData(data, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	const cause = "healing of the ship state is not an object (found string)"
	if rd.ReviewLedger != nil || rd.ReviewLedgerNote != cause {
		t.Errorf("ReviewLedger = %+v, note = %q; want nil and %q", rd.ReviewLedger, rd.ReviewLedgerNote, cause)
	}
	if !slices.Contains(rd.Warnings, "Review ledger not built: "+cause+".") {
		t.Errorf("Warnings = %q, want the review ledger warning", rd.Warnings)
	}
	if rd.Healing == nil || len(rd.Healing) != 0 {
		t.Errorf("Healing = %v, want an empty non-nil map", rd.Healing)
	}
}

func TestShipBuildReportData_SkipsFixedInRun(t *testing.T) {
	now := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)

	t.Run("1 of 3 fixed gives fixed 1, deferred 2, unaccounted 0", func(t *testing.T) {
		rd := shipBuildReportData(map[string]any{
			"healing":          shipFixedInRunHealing(),
			"deferredFindings": shipFixedInRunFindings(),
		}, now)
		want := &ShipReviewLedger{
			Total: 3, Fixed: 1,
			DeferredByReason: map[string]int{"wont-fix": 1, "needs-direction": 1},
			Unaccounted:      0,
		}
		if rd.ReviewLedger == nil || rd.ReviewLedger.Total != want.Total || rd.ReviewLedger.Fixed != want.Fixed ||
			rd.ReviewLedger.Unaccounted != want.Unaccounted || fmt.Sprint(rd.ReviewLedger.DeferredByReason) != fmt.Sprint(want.DeferredByReason) {
			t.Errorf("ReviewLedger = %+v, want %+v", rd.ReviewLedger, want)
		}
		if rd.DeferredFindings != 2 {
			t.Errorf("DeferredFindings = %d, want 2", rd.DeferredFindings)
		}
	})

	t.Run("every entry fixed leaves nothing deferred", func(t *testing.T) {
		rd := shipBuildReportData(map[string]any{
			"healing": shipFixedInRunHealing(),
			"deferredFindings": []any{
				map[string]any{"title": "a", "reason": "below-threshold", "fixedInRun": true},
				map[string]any{"title": "b", "reason": "below-threshold", "fixedInRun": true},
				map[string]any{"title": "c", "reason": "below-threshold", "fixedInRun": true},
			},
		}, now)
		if rd.DeferredFindings != 0 {
			t.Errorf("DeferredFindings = %d, want 0", rd.DeferredFindings)
		}
		if rd.ReviewLedger == nil || len(rd.ReviewLedger.DeferredByReason) != 0 || rd.ReviewLedger.Unaccounted != 2 {
			t.Errorf("ReviewLedger = %+v, want no deferred reason and unaccounted 2 (3 total - 1 fixed record)", rd.ReviewLedger)
		}
	})

	t.Run("no fixedInRun anywhere counts every entry", func(t *testing.T) {
		rd := shipBuildReportData(map[string]any{
			"healing": map[string]any{"reviewTotal": map[string]any{"total": float64(2)}},
			"deferredFindings": []any{
				map[string]any{"title": "a", "reason": "wont-fix"},
				map[string]any{"title": "b", "reason": "wont-fix", "fixedInRun": false},
			},
		}, now)
		if rd.DeferredFindings != 2 || rd.ReviewLedger == nil || rd.ReviewLedger.DeferredByReason["wont-fix"] != 2 || rd.ReviewLedger.Unaccounted != 0 {
			t.Errorf("DeferredFindings = %d, ReviewLedger = %+v, want 2 and wont-fix 2", rd.DeferredFindings, rd.ReviewLedger)
		}
	})
}

// TestShipStateReport_DeferredSkipsFixedInRun pins the ship report: its
// Deferred list, its Display and its ledger row leave out the entry with
// fixedInRun true.
func TestShipStateReport_DeferredSkipsFixedInRun(t *testing.T) {
	root := shipReportRoot(t)
	createShipReportState(t, root, map[string]any{
		"healing":          shipFixedInRunHealing(),
		"deferredFindings": shipFixedInRunFindings(),
	})

	out := runShipReport(t, root, nil)
	want := []string{"open with flag false", "open without flag"}
	if titles := shipFindingTitles(out.Deferred); fmt.Sprint(titles) != fmt.Sprint(want) {
		t.Errorf("Deferred titles = %v, want %v", titles, want)
	}
	_, afterDeferred, _ := strings.Cut(out.Display, "## Deferred\n")
	deferredSection, _, _ := strings.Cut(afterDeferred, "\n## ")
	if strings.Contains(deferredSection, "fixed by the fix pass") || !strings.Contains(deferredSection, "open with flag false") || !strings.Contains(deferredSection, "open without flag") {
		t.Errorf("Deferred section = %q, want the two open findings and not the fixed one", deferredSection)
	}
	for _, line := range []string{"total 3 · fixed 1 · deferred 2 · unaccounted 0", "| Deferred | 2 |"} {
		if !strings.Contains(out.Display, line) {
			t.Errorf("Display missing %q:\n%s", line, out.Display)
		}
	}
	if out.ReviewLedger == nil || out.ReviewLedger.Unaccounted != 0 {
		t.Errorf("ReviewLedger = %+v, want unaccounted 0", out.ReviewLedger)
	}

	t.Run("all fixed gives an empty list", func(t *testing.T) {
		root := shipReportRoot(t)
		createShipReportState(t, root, map[string]any{
			"deferredFindings": []any{map[string]any{"title": "only", "fixedInRun": true}},
		})
		out := runShipReport(t, root, nil)
		if len(out.Deferred) != 0 {
			t.Errorf("Deferred = %#v, want an empty list", out.Deferred)
		}
		if !strings.Contains(out.Display, "_No findings deferred._") {
			t.Errorf("Display missing the no-findings line:\n%s", out.Display)
		}
	})
}

// TestExecState_Report_DeferredFindingsSkipFixedInRun pins the execute report:
// the DeferredFindings list that it reads from the ship state leaves out the
// entry with fixedInRun true, and is empty when every entry is fixed.
func TestExecState_Report_DeferredFindingsSkipFixedInRun(t *testing.T) {
	const branch = "feat/report-fixed"
	run := func(t *testing.T, findings []any) ExecutionReportOut {
		t.Helper()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		createExecState(t, root, branch, map[string]any{"branch": branch})
		createShipState(t, root, branch, map[string]any{"branch": branch, "deferredFindings": findings})
		result, err := executeState(root, root, ExecuteStateIn{Action: "report", Branch: branch}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("report: %v", err)
		}
		return result.(ExecutionReportOut)
	}

	t.Run("true, false and absent", func(t *testing.T) {
		out := run(t, shipFixedInRunFindings())
		want := []string{"open with flag false", "open without flag"}
		if titles := shipFindingTitles(out.DeferredFindings); fmt.Sprint(titles) != fmt.Sprint(want) {
			t.Errorf("DeferredFindings titles = %v, want %v", titles, want)
		}
	})
	t.Run("all fixed leaves the list empty", func(t *testing.T) {
		out := run(t, []any{map[string]any{"title": "only", "fixedInRun": true}})
		if len(out.DeferredFindings) != 0 {
			t.Errorf("DeferredFindings = %v, want an empty list", out.DeferredFindings)
		}
	})
}

// ---------------------------------------------------------------------------
// ship_prepare: openspec change from the plan, and materialize
//
// These reuse execute_state_test.go's materialize fixtures
// (writeMaterializeStaging, stubOpenspecForMaterialize, matPlanHeaders).
// ---------------------------------------------------------------------------

// shipMaterializeFixture returns a git repo on a feature branch with a plan
// file holding planContent, plus the plan's path.
func shipMaterializeFixture(t *testing.T, planContent string) (dir, planPath string) {
	t.Helper()
	dir = t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/openspec")
	planPath = filepath.Join(dir, "plan.md")
	writeFile(t, planPath, planContent)
	return dir, planPath
}

// TestShipPrepareMaterialize_Created: a staged plan, not dry-run, creates
// openspec/changes/<c>/, stages it in git, reports materialized:"created",
// and still initializes ship state.
func TestShipPrepareMaterialize_Created(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if out.Openspec == nil || *out.Openspec != (ShipOpenspecOut{Change: "add-widget", Materialized: "created"}) {
		t.Fatalf("Openspec = %+v, want {add-widget created}", out.Openspec)
	}
	if _, err := os.Stat(filepath.Join(dir, "openspec", "changes", "add-widget", "tasks.md")); err != nil {
		t.Errorf("materialized tasks.md missing: %v", err)
	}
	cmd := exec.Command("git", "diff", "--cached", "--name-only")
	cmd.Dir = dir
	staged, gitErr := cmd.Output()
	if gitErr != nil {
		t.Fatalf("git diff --cached: %v", gitErr)
	}
	if !strings.Contains(string(staged), "openspec/changes/add-widget/tasks.md") {
		t.Errorf("git index = %q, want openspec/changes/add-widget/tasks.md staged", staged)
	}
	if out.StateFile == "" {
		t.Error("StateFile is empty, want ship state initialized after materialize")
	}
}

// TestShipPrepareMaterialize_TargetDiffers: a Materialize failure (rule 5,
// target exists and differs from staging) lands in errors and no ship-state
// file is written.
func TestShipPrepareMaterialize_TargetDiffers(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	targetDir := filepath.Join(dir, "openspec", "changes", "add-widget")
	writeFile(t, filepath.Join(targetDir, ".openspec.yaml"), "schema: spec-driven\n")
	writeFile(t, filepath.Join(targetDir, "tasks.md"), "- [ ] Different\n")
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 1 || !strings.Contains(out.Errors[0], "already exists and differs from staging") {
		t.Fatalf("Errors = %v, want one materialize target-differs error", out.Errors)
	}
	if strings.HasPrefix(out.Errors[0], "init: ") {
		t.Errorf("Errors[0] = %q, want no execute_state \"init: \" prefix", out.Errors[0])
	}
	if out.StateFile != "" || out.Openspec != nil {
		t.Errorf("StateFile = %q, Openspec = %+v, want both empty", out.StateFile, out.Openspec)
	}
	st, findErr := state.Find(dir, "ship", "feat/openspec")
	if findErr != nil {
		t.Fatalf("state.Find: %v", findErr)
	}
	if st != nil {
		t.Fatalf("ship state file exists at %s after materialize error; want none", st.Path)
	}
}

// TestShipPrepareMaterialize_OwnerMismatch: a staging whose stage.json names
// another plan lands in errors with the owner Suggestion appended. No
// ship-state file is written and no file changes.
func TestShipPrepareMaterialize_OwnerMismatch(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})
	owner := filepath.Join(dir, "plan-a.md")
	setMaterializeStagePlanPath(t, dir, "add-widget", owner)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	// The message and its Suggestion are two elements of the errors list.
	want := []string{
		`openspec materialize: staging of "add-widget" belongs to plan ` + owner + ", not " + planPath,
		"Run ship or execute with the plan " + owner + ", or pick another change name in the plan header and run /sdlc:plan again.",
	}
	if !reflect.DeepEqual(out.Errors, want) {
		t.Fatalf("Errors = %q, want %q", out.Errors, want)
	}
	if out.StateFile != "" || out.Openspec != nil {
		t.Errorf("StateFile = %q, Openspec = %+v, want both empty", out.StateFile, out.Openspec)
	}
	st, findErr := state.Find(dir, "ship", "feat/openspec")
	if findErr != nil {
		t.Fatalf("state.Find: %v", findErr)
	}
	if st != nil {
		t.Fatalf("ship state file exists at %s after owner error; want none", st.Path)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "openspec-staging", "add-widget", "tasks.md")); err != nil {
		t.Errorf("staging tasks.md: %v, want it kept", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "openspec", "changes", "add-widget")); !os.IsNotExist(err) {
		t.Errorf("change dir stat = %v, want not exist", err)
	}
}

// TestShipPrepareMaterialize_DryRun: dryRun reports materialized:"dry-run"
// and Materialize writes nothing — the target dir does not exist and the
// staging dir is untouched.
func TestShipPrepareMaterialize_DryRun(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath, DryRun: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if out.Openspec == nil || *out.Openspec != (ShipOpenspecOut{Change: "add-widget", Materialized: "dry-run"}) {
		t.Fatalf("Openspec = %+v, want {add-widget dry-run}", out.Openspec)
	}
	if _, err := os.Stat(filepath.Join(dir, "openspec", "changes", "add-widget")); !os.IsNotExist(err) {
		t.Errorf("openspec/changes/add-widget stat err = %v, want not-exist (dry-run must not materialize)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "openspec-staging", "add-widget", "tasks.md")); err != nil {
		t.Errorf("staging tasks.md stat err = %v, want it kept", err)
	}
}

// TestShipPrepareMaterialize_NoStagingHeader: a plan without an
// **OpenSpec-Staging:** header leaves Openspec nil, so the JSON output has
// no "openspec" key.
func TestShipPrepareMaterialize_NoStagingHeader(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, "# Plan\n\n**Source:** conversation context\n"+demoTask)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if out.Openspec != nil {
		t.Fatalf("Openspec = %+v, want nil", out.Openspec)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"openspec"`) {
		t.Errorf("JSON output has an \"openspec\" key; want it omitted: %s", raw)
	}
}

// TestShipPrepareOpenspecChangeFromPlan covers openspecChange resolution:
// plan Source fills it when no input is given; an explicit input wins and
// warns when it differs; no input and no Source leaves it nil.
func TestShipPrepareOpenspecChangeFromPlan(t *testing.T) {
	sourceOnly := "# Plan\n\n**Source:** openspec/changes/add-widget/\n" + demoTask
	mismatchWarning := `openspecChange "other-change" differs from plan Source "add-widget"; using "other-change"`

	cases := []struct {
		name        string
		plan        string
		input       string
		wantChange  any
		wantSource  string // "" means no sources entry
		wantWarning bool
	}{
		{name: "plan source", plan: sourceOnly, wantChange: "add-widget", wantSource: "plan"},
		{name: "input wins and warns", plan: sourceOnly, input: "other-change", wantChange: "other-change", wantSource: "cli", wantWarning: true},
		{name: "input matches plan", plan: sourceOnly, input: "add-widget", wantChange: "add-widget", wantSource: "cli"},
		{name: "no input no source", plan: "# Plan\n" + demoTask, wantChange: nil},
		{name: "unsafe plan source ignored", plan: "# Plan\n\n**Source:** openspec/changes/../\n" + demoTask, wantChange: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, planPath := shipMaterializeFixture(t, tc.plan)
			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath, OpenspecChange: tc.input})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			if len(out.Errors) != 0 {
				t.Fatalf("Errors = %v, want empty", out.Errors)
			}
			if v, present := out.Flags["openspecChange"]; !present || v != tc.wantChange {
				t.Errorf("Flags[openspecChange] = %v (present %v), want %v", v, present, tc.wantChange)
			}
			if got := out.Sources["openspecChange"]; got != tc.wantSource {
				t.Errorf("Sources[openspecChange] = %q, want %q", got, tc.wantSource)
			}
			hasWarning := false
			for _, w := range out.Warnings {
				if w == mismatchWarning {
					hasWarning = true
				}
			}
			if hasWarning != tc.wantWarning {
				t.Errorf("mismatch warning present = %v, want %v; warnings = %v", hasWarning, tc.wantWarning, out.Warnings)
			}
		})
	}
}

// TestShipPrepareOpenspecHeaders: a plan that names an OpenSpec change whose
// artifacts are not authored is refused in errors, with the message and the
// suggestion as two elements, and no ship state file is written. Plans with a
// Saved line, a Staging line, or only a Source line pass the check.
func TestShipPrepareOpenspecHeaders(t *testing.T) {
	cases := []struct {
		name      string
		plan      string
		wantError []string // the expected errors list: message, then suggestion; nil means no error
	}{
		{
			name: "create only is refused",
			plan: "# Plan\n\n**Source:** openspec/changes/add-widget/\n**OpenSpec-Create:** add-widget\n" + demoTask,
			wantError: []string{
				`plan <plan> names OpenSpec change "add-widget" (**OpenSpec-Create:**), but its artifacts are not authored: the plan has no **OpenSpec-Staging:** or **OpenSpec-Saved:** line`,
				"Run /sdlc:plan on the plan again to finish the OpenSpec authoring, or remove the **OpenSpec-Create:** and **Source:** lines to ship without OpenSpec.",
			},
		},
		{
			name: "staging with TBD appendix is refused",
			plan: matPlanHeaders("add-widget") + "\n## OpenSpec Appendix\n\n[TBD: authored at the end of Step 6]\n",
			wantError: []string{
				`plan <plan> names OpenSpec change "add-widget", but its OpenSpec Appendix starts with [TBD: the OpenSpec authoring did not finish`,
				"Run /sdlc:plan on the plan again to finish the OpenSpec authoring.",
			},
		},
		{
			name: "saved line passes",
			plan: "# Plan\n\n**OpenSpec-Create:** add-widget\n**OpenSpec-Saved:** openspec/changes/add-widget/ (branch feat/openspec)\n" + demoTask,
		},
		{
			name: "source only passes",
			plan: "# Plan\n\n**Source:** conversation context\n" + demoTask,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, planPath := shipMaterializeFixture(t, tc.plan)
			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath, DryRun: true})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			if tc.wantError == nil {
				for _, e := range out.Errors {
					if strings.Contains(e, "OpenSpec") {
						t.Errorf("unexpected OpenSpec error: %q", e)
					}
				}
				return
			}
			want := []string{strings.Replace(tc.wantError[0], "<plan>", planPath, 1), tc.wantError[1]}
			if !reflect.DeepEqual(out.Errors, want) {
				t.Fatalf("Errors = %q, want %q", out.Errors, want)
			}
			if out.StateFile != "" {
				t.Errorf("StateFile = %q, want none", out.StateFile)
			}
			st, findErr := state.Find(dir, "ship", "feat/openspec")
			if findErr != nil {
				t.Fatalf("state.Find: %v", findErr)
			}
			if st != nil {
				t.Fatalf("ship state file exists at %s after a refusal; want none", st.Path)
			}
		})
	}
}

// TestShipPrepareRefusesNonPlan: a topic file and a file with no task heading
// each add the message, then the fix, to errors. No state file is written, and
// the OpenSpec header check does not run on the refused file (exactly 2 entries,
// although the topic file has an **OpenSpec-Create:** line).
func TestShipPrepareRefusesNonPlan(t *testing.T) {
	const (
		ps1 = " is a preplan topic file, not a plan. It does not lock all technical decisions."
		ps3 = ` is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.`
	)
	cases := []struct {
		name    string
		rel     string // path of the file, relative to the repo
		content string
		wantMsg string // the text after the path
		wantFix string // the text after the PS1 fix
	}{
		{
			name:    "topic file in the preplan folder",
			rel:     filepath.Join(paths.DataDir, paths.PreplanSubdir, "2026-12-12-topic.md"),
			content: preplanTopicMarker + " a topic\n\n**OpenSpec-Create:** add-widget\n",
			wantMsg: ps1,
		},
		{
			name:    "topic file with the marker outside the preplan folder",
			rel:     "topic.md",
			content: preplanTopicMarker + " a topic\n\n**OpenSpec-Create:** add-widget\n",
			wantMsg: ps1,
		},
		{
			name:    "file with no task heading",
			rel:     "notes.md",
			content: "# Notes\n\n**OpenSpec-Create:** add-widget\n\nNo tasks here.\n",
			wantMsg: ps3,
			wantFix: planRefusalNoHand,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/openspec")
			planPath := filepath.Join(dir, tc.rel)
			if err := os.MkdirAll(filepath.Dir(planPath), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, planPath, tc.content)

			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			want := []string{planPath + tc.wantMsg, planRefusalFix(planPath) + tc.wantFix}
			if !reflect.DeepEqual(out.Errors, want) {
				t.Errorf("Errors = %q, want %q", out.Errors, want)
			}
			if out.StateFile != "" {
				t.Errorf("StateFile = %q, want none", out.StateFile)
			}
			st, findErr := state.Find(dir, "ship", "feat/openspec")
			if findErr != nil {
				t.Fatalf("state.Find: %v", findErr)
			}
			if st != nil {
				t.Fatalf("ship state file exists at %s after a refusal; want none", st.Path)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "openspec")); statErr == nil {
				t.Error("openspec folder exists after a refusal; want no OpenSpec write")
			}
		})
	}
}

// shipPlanWarnings returns the plan unreadable warnings of out.
func shipPlanWarnings(out ShipPrepareOut) []string {
	var got []string
	for _, w := range out.Warnings {
		if strings.HasPrefix(w, "plan unreadable") {
			got = append(got, w)
		}
	}
	return got
}

// TestShipPrepareUnreadablePlan: an absent file, a folder and a plan one byte
// over 8 MiB each give one warning with the path, the cause and the next step,
// and no refusal. A token in the path is masked in the warning. A plan of
// exactly 8 MiB is read. A relative planFile resolves from the active worktree.
func TestShipPrepareUnreadablePlan(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(t *testing.T, dir string) string // returns the planFile to pass
		wantPath  string                                // the path in the warning, relative to the repo
		wantCause string                                // empty for a plan that is read
	}{
		{
			name:      "absent file with a token in the path",
			wantPath:  filepath.Join("Bearer [REDACTED]", "plan.md"),
			wantCause: "no such file or directory",
			setup: func(t *testing.T, dir string) string {
				return filepath.Join(dir, "Bearer abcdefghijklmnopqrstuvwxyz", "plan.md")
			},
		},
		{
			name:      "folder",
			wantPath:  "plan-dir",
			wantCause: "not a regular file",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "plan-dir")
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "plan of exactly 8 MiB",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "big.md")
				writeFile(t, p, planSourceSized(maxPlanFileBytes))
				return p
			},
		},
		{
			name:      "plan one byte over 8 MiB",
			wantPath:  "big.md",
			wantCause: "file is 8388609 bytes, over the 8 MiB limit (8388608 bytes)",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "big.md")
				writeFile(t, p, planSourceSized(maxPlanFileBytes+1))
				return p
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/openspec")

			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: tc.setup(t, dir), DryRun: true})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			for _, e := range out.Errors {
				if strings.Contains(e, "preplan topic file") || strings.Contains(e, "not an implementation plan") {
					t.Errorf("unexpected refusal in errors: %q", e)
				}
			}
			var want []string
			if tc.wantCause != "" {
				want = []string{"plan unreadable, openspec change detection and materialize skipped: cannot read " +
					filepath.Join(dir, tc.wantPath) + ": " + tc.wantCause +
					". Check the path, or give a readable regular file of at most 8 MiB."}
			}
			if got := shipPlanWarnings(out); !reflect.DeepEqual(got, want) {
				t.Errorf("plan warnings = %q, want %q", got, want)
			}
		})
	}

	t.Run("relative planFile resolves from the active worktree", func(t *testing.T) {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		checkoutBranch(t, dir, "feat/openspec")
		writeFile(t, filepath.Join(dir, "plan.md"), "# Plan\n\n**OpenSpec-Create:** add-widget\n"+demoTask)
		// The main worktree has a file of the same name that ship_prepare refuses.
		mainRoot := t.TempDir()
		writeFile(t, filepath.Join(mainRoot, "plan.md"), preplanTopicMarker+" a topic\n")

		out, err := shipPrepare(mainRoot, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: "plan.md", DryRun: true})
		if err != nil {
			t.Fatalf("shipPrepare: %v", err)
		}
		// The plan was read: the OpenSpec header check ran on its content.
		var found bool
		for _, e := range out.Errors {
			if strings.Contains(e, "OpenSpec-Create") {
				found = true
			}
			if strings.Contains(e, "preplan topic file") {
				t.Errorf("the main worktree file was read: %q", e)
			}
		}
		if !found {
			t.Errorf("Errors = %q, want the OpenSpec header error of the relative plan", out.Errors)
		}
		if got := shipPlanWarnings(out); len(got) != 0 {
			t.Errorf("unexpected warnings: %q", got)
		}
	})
}

// ---------------------------------------------------------------------------
// ship_prepare: overlap warning and openspecBaseHead
// ---------------------------------------------------------------------------

// shipOverlapHead returns the HEAD sha of the git repo at dir.
func shipOverlapHead(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// shipOverlapState returns the ship state Data of the feat/openspec branch.
func shipOverlapState(t *testing.T, dir string) map[string]any {
	t.Helper()
	st, err := state.Find(dir, "ship", "feat/openspec")
	if err != nil || st == nil {
		t.Fatalf("state.Find = %v, %v; want a ship state", st, err)
	}
	return st.Data
}

func shipOverlapWarningsOf(out ShipPrepareOut) []string {
	var got []string
	for _, w := range out.Warnings {
		if strings.Contains(w, "OpenSpec overlap") || strings.Contains(w, "both edit specs/") || strings.Contains(w, "openspecBaseHead") {
			got = append(got, w)
		}
	}
	return got
}

// TestShipPrepareOverlap_WarnsAndStoresBaseHead: a staged plan whose change
// shares a capability with one active and one staged change gets one warning
// for each pair, and the state holds HEAD as openspecBaseHead.
func TestShipPrepareOverlap_WarnsAndStoresBaseHead(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{
		"tasks.md":            "- [ ] First task\n",
		"specs/ship/spec.md":  "x",
		"specs/other/spec.md": "x",
	})
	writeFile(t, filepath.Join(dir, "openspec", "changes", "active-one", "specs", "ship", "spec.md"), "x")
	writeMaterializeStaging(t, dir, "staged-two", map[string]string{"specs/other/spec.md": "x"})
	head := shipOverlapHead(t, dir)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	want := []string{
		`OpenSpec change "add-widget" and staged change "staged-two" both edit specs/other/. Merge order decides which delta must be rebased.`,
		`OpenSpec change "add-widget" and active change "active-one" both edit specs/ship/. Merge order decides which delta must be rebased.`,
	}
	if got := shipOverlapWarningsOf(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("overlap warnings = %q, want %q", got, want)
	}
	if got := shipOverlapState(t, dir)["openspecBaseHead"]; got != head {
		t.Errorf("openspecBaseHead = %v, want %s", got, head)
	}
}

// TestShipPrepareOverlap_NoSharedCapability: no shared capability gives no
// overlap warning, and openspecBaseHead is still stored.
func TestShipPrepareOverlap_NoSharedCapability(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, matPlanHeaders("add-widget"))
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, dir, "add-widget", map[string]string{"specs/ship/spec.md": "x"})
	writeFile(t, filepath.Join(dir, "openspec", "changes", "active-one", "specs", "plan", "spec.md"), "x")
	head := shipOverlapHead(t, dir)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if got := shipOverlapWarningsOf(out); len(got) != 0 {
		t.Fatalf("overlap warnings = %q, want none", got)
	}
	if got := shipOverlapState(t, dir)["openspecBaseHead"]; got != head {
		t.Errorf("openspecBaseHead = %v, want %s", got, head)
	}
}

// TestShipPrepareOverlap_OpenspecChangeInput: a change named only by the
// openspecChange input (no plan header) gets the warning and the key.
func TestShipPrepareOverlap_OpenspecChangeInput(t *testing.T) {
	dir, _ := shipMaterializeFixture(t, "# Plan\n")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "mine", "specs", "ship", "spec.md"), "x")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "active-one", "specs", "ship", "spec.md"), "x")
	head := shipOverlapHead(t, dir)

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, OpenspecChange: "mine"})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	want := []string{`OpenSpec change "mine" and active change "active-one" both edit specs/ship/. Merge order decides which delta must be rebased.`}
	if got := shipOverlapWarningsOf(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("overlap warnings = %q, want %q", got, want)
	}
	if got := shipOverlapState(t, dir)["openspecBaseHead"]; got != head {
		t.Errorf("openspecBaseHead = %v, want %s", got, head)
	}
}

// TestShipPrepareOverlap_DryRun: a dry run adds no overlap warning and stores
// no openspecBaseHead.
func TestShipPrepareOverlap_DryRun(t *testing.T) {
	dir, _ := shipMaterializeFixture(t, "# Plan\n")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "mine", "specs", "ship", "spec.md"), "x")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "active-one", "specs", "ship", "spec.md"), "x")

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, OpenspecChange: "mine", DryRun: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if got := shipOverlapWarningsOf(out); len(got) != 0 {
		t.Fatalf("overlap warnings = %q, want none on a dry run", got)
	}
	if _, ok := shipOverlapState(t, dir)["openspecBaseHead"]; ok {
		t.Error("openspecBaseHead stored on a dry run, want no key")
	}
}

// TestShipPrepareOverlap_NoChangeNamed: no named change stores no key.
func TestShipPrepareOverlap_NoChangeNamed(t *testing.T) {
	dir, planPath := shipMaterializeFixture(t, "# Plan\n\n**Source:** conversation context\n"+demoTask)

	if _, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, PlanFile: planPath}); err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	if _, ok := shipOverlapState(t, dir)["openspecBaseHead"]; ok {
		t.Error("openspecBaseHead stored with no named change, want no key")
	}
}

// TestShipPrepareOverlap_RevParseFails: a failed git rev-parse HEAD adds one
// warning and stores no key. The call still succeeds.
func TestShipPrepareOverlap_RevParseFails(t *testing.T) {
	dir, _ := shipMaterializeFixture(t, "# Plan\n")
	writeFile(t, filepath.Join(dir, "openspec", "changes", "mine", "specs", "ship", "spec.md"), "x")
	prev := shipPrepareRevParse
	shipPrepareRevParse = func(string) (string, error) { return "", errors.New("boom") }
	t.Cleanup(func() { shipPrepareRevParse = prev })

	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true, OpenspecChange: "mine"})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	want := []string{"openspecBaseHead not stored: git rev-parse HEAD: boom. ship_state openspec-check will report no overlaps."}
	if got := shipOverlapWarningsOf(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
	if len(out.Errors) != 0 || out.StateFile == "" {
		t.Errorf("Errors = %v, StateFile = %q, want no errors and a state file", out.Errors, out.StateFile)
	}
	if _, ok := shipOverlapState(t, dir)["openspecBaseHead"]; ok {
		t.Error("openspecBaseHead stored after a failed rev-parse, want no key")
	}
}

// TestShipOverlapWarnings_SkippedEntry: an unreadable other change maps to
// one warning with the documented text.
func TestShipOverlapWarnings_SkippedEntry(t *testing.T) {
	got := shipOverlapWarnings("mine", nil, []string{`"broken": permission denied`})
	want := []string{`OpenSpec overlap check skipped change "broken": permission denied. ` +
		"Shared specs with that change are not reported. No action is needed to ship; to get the check, fix read access to that change folder and call ship_prepare again."}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// ship_prepare instructions
// ---------------------------------------------------------------------------

// shipPrepareInstructionsFixture runs shipPrepare in a fresh git fixture on a
// feature branch with the given team and project local config text. An empty
// string writes no file. $SDLC_USER_CONFIG points at a missing file, so the
// tests never read the user-level config of the machine.
func shipPrepareInstructionsFixture(t *testing.T, team, local string, in ShipPrepareIn) (ShipPrepareOut, string) {
	t.Helper()
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "no-user-config.toml"))
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/instructions")
	if team != "" {
		writeFile(t, filepath.Join(dir, paths.DataDir, paths.ConfigFile), team)
	}
	if local != "" {
		writeFile(t, filepath.Join(dir, paths.DataDir, paths.LocalConfigFile), local)
	}
	in.SkipConfigCheck = true
	out, err := shipPrepare(dir, dir, in)
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	return out, dir
}

// seededInstructionKeys returns "key#number" for each seeded record, in order.
func seededInstructionKeys(t *testing.T, stateFile string) []string {
	t.Helper()
	data := readStateData(t, stateFile)
	raw, ok := data["instructions"].([]any)
	if !ok {
		t.Fatalf("state key instructions = %v, want a list", data["instructions"])
	}
	keys := []string{}
	for _, r := range raw {
		rec := r.(map[string]any)
		keys = append(keys, fmt.Sprintf("%v#%v", rec["key"], rec["number"]))
	}
	return keys
}

func TestShipPrepare_InstructionsSeedRunKeysOnly(t *testing.T) {
	team := `
[[instructions.pr]]
text = "pr one"

[[instructions.harden]]
text = "harden is not a step"

[[instructions.ship]]
text = "ship one"

[[instructions.commit-fixes]]
text = "fix one"

[[instructions.received-review]]
text = "rr one"
`
	out, _ := shipPrepareInstructionsFixture(t, team, "", ShipPrepareIn{})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	// Canonical key order. harden is off by default, so it is not seeded.
	want := []string{"received-review#1", "commit-fixes#1", "pr#1", "ship#1"}
	if got := seededInstructionKeys(t, out.StateFile); !slices.Equal(got, want) {
		t.Errorf("seeded = %v, want %v", got, want)
	}

	validate := shipStateSchemaValidator(t)
	if err := validate(readStateData(t, out.StateFile)); err != nil {
		t.Errorf("seeded state does not validate against ship-state.schema.json: %v", err)
	}
}

func TestShipPrepare_InstructionsStepsOnlyReceivedReviewNeedsReview(t *testing.T) {
	team := `
[[instructions.received-review]]
text = "rr"

[[instructions.commit-fixes]]
text = "cf"

[[instructions.pr]]
text = "p"
`
	out, _ := shipPrepareInstructionsFixture(t, team, "", ShipPrepareIn{Steps: []string{"commit", "pr"}})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if got, want := seededInstructionKeys(t, out.StateFile), []string{"pr#1"}; !slices.Equal(got, want) {
		t.Errorf("seeded = %v, want %v", got, want)
	}
}

func TestShipPrepare_InstructionsNoneWritesEmptyList(t *testing.T) {
	out, _ := shipPrepareInstructionsFixture(t, "", "", ShipPrepareIn{})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	data := readStateData(t, out.StateFile)
	assertJSONEmptyList(t, data, "instructions")
}

func TestShipPrepare_InstructionsConfigErrorStopsRun(t *testing.T) {
	out, dir := shipPrepareInstructionsFixture(t, "", "[[instructions.deploy]]\ntext = \"x\"\n", ShipPrepareIn{})
	hits := errorsContaining(out.Errors, "ship: config error, no step started.\n")
	if len(hits) != 1 || len(out.Errors) != 1 {
		t.Fatalf("Errors = %v, want exactly one config error entry", out.Errors)
	}
	if !strings.Contains(hits[0], "instructions.deploy") {
		t.Errorf("error does not name the field instructions.deploy: %q", hits[0])
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty", out.StateFile)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, paths.DataDir, paths.RunsSubdir, "ship-*.json"))
	if len(matches) != 0 {
		t.Errorf("ship state files = %v, want none", matches)
	}
}

// TestShipPrepare_InstructionsUnreadableFileStopsRun checks that an
// infra-kind error (the user-level file is a folder) is named as a file that
// cannot be read, not as a config error, and writes no state.
func TestShipPrepare_InstructionsUnreadableFileStopsRun(t *testing.T) {
	userDir := filepath.Join(t.TempDir(), "user-config-folder")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.UserConfigPathEnv, userDir)
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/instructions")
	out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	hits := errorsContaining(out.Errors, "ship: a config file cannot be read, no step started.\n")
	if len(hits) != 1 || len(errorsContaining(out.Errors, "config error")) != 0 {
		t.Fatalf("Errors = %v, want one cannot-be-read entry and no config error entry", out.Errors)
	}
	if !strings.Contains(hits[0], "Fix: make the file readable.") {
		t.Errorf("error does not carry the fix: %q", hits[0])
	}
	if out.StateFile != "" {
		t.Errorf("StateFile = %q, want empty", out.StateFile)
	}
}

func TestShipPrepare_InstructionsDryRunSeeds(t *testing.T) {
	out, _ := shipPrepareInstructionsFixture(t, "[[instructions.pr]]\ntext = \"p\"\n", "", ShipPrepareIn{DryRun: true})
	if len(out.Errors) != 0 {
		t.Fatalf("Errors = %v, want empty", out.Errors)
	}
	if got, want := seededInstructionKeys(t, out.StateFile), []string{"pr#1"}; !slices.Equal(got, want) {
		t.Errorf("seeded = %v, want %v", got, want)
	}
}

// TestInstructionStatusMatchesSchema proves that the status enum of the
// instruction records in ship-state.schema.json and execute-state.schema.json
// equals the status constants.
func TestInstructionStatusMatchesSchema(t *testing.T) {
	for _, name := range []string{"ship-state.schema.json", "execute-state.schema.json"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "plugins", "sdlc", "schemas", name))
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties struct {
					Instructions struct {
						Items struct {
							Properties struct {
								Status struct {
									Enum []string `json:"enum"`
								} `json:"status"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"instructions"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			got := slices.Clone(schema.Properties.Instructions.Items.Properties.Status.Enum)
			want := []string{instrPending, instrRunning, instrDone, instrFailed, instrNotRun}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("schema status enum = %v, want %v", got, want)
			}
		})
	}
}

// TestShipPrepare_T3ThreadID checks that t3ThreadId holds the accepted value
// of T3CODE_THREAD_ID and is empty when the variable is unset or does not
// match t3.ThreadIDPattern.
func TestShipPrepare_T3ThreadID(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		want string
	}{
		{"set", "thr-1", "thr-1"},
		{"unset", "", ""},
		{"not a valid id", "bad id!", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(t3.EnvThreadID, tc.env)
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/t3-thread")

			out, err := shipPrepare(dir, dir, ShipPrepareIn{SkipConfigCheck: true})
			if err != nil {
				t.Fatalf("shipPrepare: %v", err)
			}
			if len(out.Errors) != 0 {
				t.Fatalf("Errors = %v, want empty", out.Errors)
			}
			if out.T3ThreadID != tc.want {
				t.Errorf("T3ThreadID = %q, want %q", out.T3ThreadID, tc.want)
			}
			// The new state file carries the same thread id, or no key.
			raw, err := os.ReadFile(out.StateFile)
			if err != nil {
				t.Fatalf("read state file: %v", err)
			}
			var data map[string]any
			if err := json.Unmarshal(raw, &data); err != nil {
				t.Fatalf("parse state file: %v", err)
			}
			stored, has := data[t3.StateKey]
			if tc.want == "" && has {
				t.Errorf("state %s = %v, want no key", t3.StateKey, stored)
			}
			if tc.want != "" && stored != tc.want {
				t.Errorf("state %s = %v, want %q", t3.StateKey, stored, tc.want)
			}
			// A set but not valid value adds one warning.
			warned := slices.ContainsFunc(out.Warnings, func(w string) bool { return strings.HasPrefix(w, t3.EnvThreadID+" is set but") })
			if wantWarn := tc.name == "not a valid id"; warned != wantWarn {
				t.Errorf("T3 warning present = %v, want %v; warnings = %q", warned, wantWarn, out.Warnings)
			}
		})
	}
}

// TestRegisteredShipPrepare_T3ThreadID calls the registered ship_prepare tool
// and asserts the rendered t3ThreadId line (filled) and its absence (empty).
func TestRegisteredShipPrepare_T3ThreadID(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		want string // exact line, "" means no t3ThreadId line
	}{
		{"set", "thr-reg-1", "- t3ThreadId: thr-reg-1"},
		{"unset", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(t3.EnvThreadID, tc.env)
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/reg-t3-thread")
			t.Chdir(dir)

			res, text := callRegisteredTool(t, RegisterShipTools, "ship_prepare",
				map[string]any{"skipConfigCheck": true})
			if res.IsError {
				t.Fatalf("ship_prepare returned a tool error:\n%s", text)
			}
			var got string
			for _, l := range strings.Split(text, "\n") {
				if strings.HasPrefix(l, "- t3ThreadId") {
					got = l
				}
			}
			if got != tc.want {
				t.Errorf("t3ThreadId line = %q, want %q:\n%s", got, tc.want, text)
			}
		})
	}
}

// shipPrepareReleaseIntent runs shipPrepare in a fresh repository whose
// .sdlc-v2/config.toml holds cfgToml and whose .sdlc-v2/local.toml holds
// localToml. An empty string writes no file. It returns the output and the repo.
func shipPrepareReleaseIntent(t *testing.T, cfgToml, localToml string, in ShipPrepareIn) (ShipPrepareOut, string) {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/release-intent")
	if cfgToml != "" {
		writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), cfgToml)
	}
	if localToml != "" {
		writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), localToml)
	}
	in.SkipConfigCheck = true
	out, err := shipPrepare(dir, dir, in)
	if err != nil {
		t.Fatalf("shipPrepare: %v", err)
	}
	return out, dir
}

// TestShipPrepare_ReleaseIntent pins the [pr] releaseIntent read of
// ship_prepare: the mode, the errors and warnings for the bump inputs, the
// flags.bump value and the next text, one sub-test for each row.
func TestShipPrepare_ReleaseIntent(t *testing.T) {
	const (
		offCfg     = "[pr]\nreleaseIntent = \"off\"\n"
		offRCCfg   = offCfg + "[version]\npreRelease = \"rc\"\n"
		offPolCfg  = offCfg + "[version]\npreReleasePolicy = \"always-rc\"\n"
		bumpOffErr = `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off) — remove --bump, or set [pr] releaseIntent to "ask". If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`
		bumpNoPR   = `--bump "minor" specified but pr step is skipped — resolve by removing --bump or adding "pr" to ship.steps.`
		offNext    = `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.`
		askNext    = `Confirm release level, then call ship_state with action:"begin-step" for the first step in flags.steps.`
		errorsNext = "Fix the errors above, then call ship_prepare again."
		badValue   = `[pr] releaseIntent in .sdlc-v2/config.toml is %s; allowed values are "ask" and "off". Set [pr] releaseIntent to "ask" or "off", or delete the key, then call ship_prepare again.`
	)

	tests := []struct {
		name       string
		cfg, local string
		in         ShipPrepareIn
		wantMode   string
		// wantErrs is the whole errors list, entry by entry. nil means none.
		wantErrs []string
		// wantErrPrefix and wantErrSuffix, when set, must both hold for one
		// errors entry (for an entry that holds a temp path); other entries
		// are not checked.
		wantErrPrefix, wantErrSuffix string
		wantWarning                  string
		wantBump                     string // "" means flags.bump is absent
		wantNext                     string
	}{
		{name: "no pr section", wantMode: "ask", wantBump: "patch", wantNext: askNext},
		{name: "explicit ask", cfg: "[pr]\nreleaseIntent = \"ask\"\n", wantMode: "ask", wantBump: "patch", wantNext: askNext},
		{name: "off without bump input", cfg: offCfg, wantMode: "off", wantNext: offNext},
		{name: "off with CLI bump", cfg: offCfg, in: ShipPrepareIn{Bump: "minor"}, wantMode: "off", wantErrs: []string{bumpOffErr}, wantNext: errorsNext},
		{name: "off by [version] only, without bump input", cfg: releaseIntentVersionOff, wantMode: "off", wantNext: offNext},
		{name: "off by [version] only, with CLI bump", cfg: releaseIntentVersionOff, in: ShipPrepareIn{Bump: "minor"}, wantMode: "off", wantErrs: []string{bumpOffErr}, wantNext: errorsNext},
		{
			name: "off by [version] only, with local ship.bump", cfg: releaseIntentVersionOff, local: "[ship]\nbump = \"minor\"\n",
			wantMode: "off", wantWarning: `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`, wantNext: offNext,
		},
		{name: "[version] off with releaseIntent ask", cfg: "[pr]\nreleaseIntent = \"ask\"\n" + releaseIntentVersionOff, wantMode: "ask", wantBump: "patch", wantNext: askNext},
		{name: "off with CLI bump and preRelease", cfg: offRCCfg, in: ShipPrepareIn{Bump: "minor"}, wantMode: "off", wantErrs: []string{bumpOffErr}, wantNext: errorsNext},
		{
			name: "off with CLI bump and local ship.bump", cfg: offCfg, local: "[ship]\nbump = \"major\"\n", in: ShipPrepareIn{Bump: "minor"},
			wantMode: "off", wantErrs: []string{bumpOffErr}, wantNext: errorsNext,
		},
		{
			name: "off with CLI bump and no pr step", cfg: offCfg, in: ShipPrepareIn{Bump: "minor", Steps: []string{"commit"}},
			wantMode: "off", wantErrs: []string{bumpNoPR}, wantNext: errorsNext,
		},
		{
			name: "off with local ship.bump", cfg: offCfg, local: "[ship]\nbump = \"minor\"\n",
			wantMode: "off", wantWarning: `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`, wantNext: offNext,
		},
		{name: "off with preRelease and no bump input", cfg: offRCCfg, wantMode: "off", wantNext: offNext},
		{name: "off with preReleasePolicy and no bump input", cfg: offPolCfg, wantMode: "off", wantNext: offNext},
		{
			name: "off with preRelease over local ship.bump", cfg: offRCCfg, local: "[ship]\nbump = \"minor\"\n",
			wantMode: "off", wantWarning: `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`, wantNext: offNext,
		},
		{
			name: "off with preReleasePolicy over local ship.bump", cfg: offPolCfg, local: "[ship]\nbump = \"minor\"\n",
			wantMode: "off", wantWarning: `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`, wantNext: offNext,
		},
		{
			name: "pr section does not parse", cfg: "[pr\nreleaseIntent = \"off\"\n", wantMode: "",
			wantErrPrefix: "[pr] of .sdlc-v2/config.toml is not valid TOML: ",
			wantErrSuffix: ". Fix .sdlc-v2/config.toml so that it parses, then call ship_prepare again.",
			wantNext:      errorsNext,
		},
		{name: "invalid value", cfg: "[pr]\nreleaseIntent = \"maybe\"\n", wantErrs: []string{fmt.Sprintf(badValue, `"maybe"`)}, wantNext: errorsNext},
		{name: "invalid value in upper case", cfg: "[pr]\nreleaseIntent = \"OFF\"\n", wantErrs: []string{fmt.Sprintf(badValue, `"OFF"`)}, wantNext: errorsNext},
		{name: "invalid value of another type", cfg: "[pr]\nreleaseIntent = false\n", wantErrs: []string{fmt.Sprintf(badValue, `false`)}, wantNext: errorsNext},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := shipPrepareReleaseIntent(t, tc.cfg, tc.local, tc.in)

			if out.ReleaseIntentMode != tc.wantMode {
				t.Errorf("ReleaseIntentMode = %q, want %q", out.ReleaseIntentMode, tc.wantMode)
			}
			if tc.wantErrPrefix == "" && !slices.Equal(out.Errors, tc.wantErrs) && !(len(out.Errors) == 0 && len(tc.wantErrs) == 0) {
				t.Errorf("Errors = %q, want %q", out.Errors, tc.wantErrs)
			}
			if tc.wantErrPrefix != "" && !slices.ContainsFunc(out.Errors, func(e string) bool {
				return strings.HasPrefix(e, tc.wantErrPrefix) && strings.HasSuffix(e, tc.wantErrSuffix)
			}) {
				t.Errorf("Errors = %q, want one entry %q...%q", out.Errors, tc.wantErrPrefix, tc.wantErrSuffix)
			}
			if hits := errorsContaining(out.Warnings, "is ignored: the release intent"); tc.wantWarning == "" {
				if len(hits) != 0 {
					t.Errorf("Warnings = %v, want no releaseIntent warning", out.Warnings)
				}
			} else if len(hits) != 1 || hits[0] != tc.wantWarning {
				t.Errorf("releaseIntent warnings = %v, want exactly %q", hits, tc.wantWarning)
			}
			if tc.wantBump == "" {
				if v, ok := out.Flags["bump"]; ok && tc.wantMode == "off" {
					t.Errorf("Flags[bump] = %v, want absent", v)
				}
				if _, ok := out.Sources["bump"]; ok && tc.wantMode == "off" {
					t.Errorf("Sources[bump] present, want absent")
				}
			} else if got, _ := out.Flags["bump"].(string); got != tc.wantBump {
				t.Errorf("Flags[bump] = %v, want %q", out.Flags["bump"], tc.wantBump)
			}
			if out.Next != tc.wantNext {
				t.Errorf("Next = %q, want %q", out.Next, tc.wantNext)
			}
			if (len(tc.wantErrs) > 0 || tc.wantErrPrefix != "") && out.StateFile != "" {
				t.Errorf("StateFile = %q, want none when errors block the run", out.StateFile)
			}
		})
	}
}

// TestRegisteredShipPrepare_ReleaseIntentMode calls the registered
// ship_prepare tool and asserts the rendered releaseIntentMode line and the
// rendered warning of a ship.bump that "off" ignores.
func TestRegisteredShipPrepare_ReleaseIntentMode(t *testing.T) {
	for _, tc := range []struct {
		name, cfg, local string
		wantLine         string
		wantText         string // "" means no extra text is checked
	}{
		{name: "absent", wantLine: "- releaseIntentMode: ask"},
		{name: "off by [version] only", cfg: releaseIntentVersionOff, wantLine: "- releaseIntentMode: off"},
		{
			name: "off", cfg: "[pr]\nreleaseIntent = \"off\"\n", local: "[ship]\nbump = \"minor\"\n",
			wantLine: "- releaseIntentMode: off", wantText: `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitFixture(t, dir)
			gitCommit(t, dir, "initial")
			checkoutBranch(t, dir, "feat/reg-release-intent")
			if tc.cfg != "" {
				writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), tc.cfg)
			}
			if tc.local != "" {
				writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), tc.local)
			}
			t.Chdir(dir)

			res, text := callRegisteredTool(t, RegisterShipTools, "ship_prepare",
				map[string]any{"skipConfigCheck": true, "dryRun": true})
			if res.IsError {
				t.Fatalf("ship_prepare returned a tool error:\n%s", text)
			}
			if !slices.Contains(strings.Split(text, "\n"), tc.wantLine) {
				t.Errorf("no line %q in:\n%s", tc.wantLine, text)
			}
			if tc.wantText != "" && !strings.Contains(text, tc.wantText) {
				t.Errorf("no %q in:\n%s", tc.wantText, text)
			}
		})
	}
}

// TestShipPrepare_ReleaseIntentOff_StateAndReport checks what a run with
// "off" leaves in the state file, and what the readers of the state file do
// with the old shape (no releaseIntentMode key) and the new shape.
func TestShipPrepare_ReleaseIntentOff_StateAndReport(t *testing.T) {
	readState := func(t *testing.T, dir string) map[string]any {
		t.Helper()
		got, err := shipState(dir, dir, ShipStateIn{Action: "read"}, time.Now)
		if err != nil {
			t.Fatalf("ship_state read: %v", err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal read output: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("decode read output: %v", err)
		}
		return m
	}
	reportMarkdown := func(t *testing.T, dir string) string {
		t.Helper()
		got, err := shipState(dir, dir, ShipStateIn{Action: "report"}, time.Now)
		if err != nil {
			t.Fatalf("ship_state report: %v", err)
		}
		rep, ok := got.(ShipRunReportOut)
		if !ok {
			t.Fatalf("report output is %T, want ShipRunReportOut", got)
		}
		return rep.Display
	}

	t.Run("off state has the mode and no bump", func(t *testing.T) {
		out, dir := shipPrepareReleaseIntent(t, "[pr]\nreleaseIntent = \"off\"\n", "", ShipPrepareIn{})
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want none", out.Errors)
		}
		raw, err := os.ReadFile(out.StateFile)
		if err != nil {
			t.Fatalf("read state file: %v", err)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode state file: %v", err)
		}
		if got, _ := data["releaseIntentMode"].(string); got != "off" {
			t.Errorf("state releaseIntentMode = %v, want %q", data["releaseIntentMode"], "off")
		}
		flags, _ := data["flags"].(map[string]any)
		if _, ok := flags["bump"]; ok {
			t.Errorf("state flags.bump = %v, want absent", flags["bump"])
		}

		read := readState(t, dir)
		if got, _ := read["releaseIntentMode"].(string); got != "off" {
			t.Errorf("ship_state read releaseIntentMode = %v, want %q", read["releaseIntentMode"], "off")
		}
		rd, _ := read["reportData"].(map[string]any)
		if got, _ := rd["bump"].(string); got != "" {
			t.Errorf("reportData.bump = %q, want empty", got)
		}
		if md := reportMarkdown(t, dir); strings.Contains(md, "bump ") {
			t.Errorf("end report shows a bump line:\n%s", md)
		}
	})

	t.Run("old state without the key keeps its bump", func(t *testing.T) {
		out, dir := shipPrepareReleaseIntent(t, "", "", ShipPrepareIn{})
		if len(out.Errors) != 0 {
			t.Fatalf("Errors = %v, want none", out.Errors)
		}
		raw, err := os.ReadFile(out.StateFile)
		if err != nil {
			t.Fatalf("read state file: %v", err)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode state file: %v", err)
		}
		delete(data, "releaseIntentMode")
		data["flags"].(map[string]any)["bump"] = "minor"
		patched, err := json.Marshal(data)
		if err != nil {
			t.Fatalf("marshal state: %v", err)
		}
		if err := os.WriteFile(out.StateFile, patched, 0o644); err != nil {
			t.Fatalf("write state file: %v", err)
		}

		read := readState(t, dir)
		if v, ok := read["releaseIntentMode"]; ok {
			t.Errorf("ship_state read releaseIntentMode = %v, want no key", v)
		}
		if md := reportMarkdown(t, dir); !strings.Contains(md, "bump minor") {
			t.Errorf("end report has no \"bump minor\":\n%s", md)
		}
	})
}
