package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"

	version "github.com/rnagrodzki/sdlc-plugin"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
	"github.com/rnagrodzki/sdlc-plugin/internal/wave"
)

// fixedClock returns a clock function that always returns the same time.
func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

var testNow = time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC)

// createExecState creates an execute state file with the given data for tests.
func createExecState(t *testing.T, root, branch string, data map[string]any) {
	t.Helper()
	st, err := state.Init(root, "execute", branch, "")
	if err != nil {
		t.Fatalf("create test state: %v", err)
	}
	for k, v := range data {
		st.Data[k] = v
	}
	if err := state.Write(st); err != nil {
		t.Fatalf("write test state: %v", err)
	}
}

// readExecState reads an execute state file's data.
func readExecState(t *testing.T, root, branch string) map[string]any {
	t.Helper()
	st, err := state.Find(root, "execute", branch)
	if err != nil {
		t.Fatalf("find state: %v", err)
	}
	if st == nil {
		t.Fatal("state file not found")
	}
	return st.Data
}

// ---------------------------------------------------------------------------
// init
// ---------------------------------------------------------------------------

func TestExecState_Init(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action:         "init",
		Branch:         "feat/test",
		Quality:        "standard",
		TotalTasks:     5,
		PlannedTaskIds: []string{"T1", "T2", "T3"},
		PlanPath:       "plan.md",
		PlanHash:       "abc123",
		SessionID:      "sess-1",
	}, clock)
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		t.Fatal("expected map result")
	}
	if _, ok := m["filePath"].(string); !ok {
		t.Fatal("expected filePath string in result")
	}

	data := readExecState(t, root, "feat/test")
	if data["quality"] != "standard" {
		t.Errorf("quality = %v, want standard", data["quality"])
	}
	if data["skill"] != "execute" {
		t.Errorf("skill = %v, want execute", data["skill"])
	}
	if want := filepath.Join(root, "plan.md"); data["planPath"] != want {
		t.Errorf("planPath = %v, want the absolute path %v", data["planPath"], want)
	}

	if m["migration"] != nil {
		t.Errorf("migration = %v, want nil for already-current config", m["migration"])
	}
	if pa, ok := m["pipelineAuto"].(bool); !ok || pa {
		t.Errorf("pipelineAuto = %v, want false (no ship state)", m["pipelineAuto"])
	}
	if _, statErr := os.Stat(filepath.Join(root, paths.DataDir, "config.toml.bak")); statErr == nil {
		t.Error("config.toml.bak written for already-current config; want zero extra I/O")
	}
}

// TestExecState_Init_SiblingKeepRule pins which older execute state files of
// the same branch an init call deletes: an in-flight run of the same session
// (or with no session) is deleted; a completed run and an in-flight run of
// another session are kept.
func TestExecState_Init_SiblingKeepRule(t *testing.T) {
	tests := []struct {
		name       string
		sibling    string
		callerSess string
		wantOnDisk bool
	}{
		{"in-flight sibling without sessionId", `{"sessionId": null}`, "sess-new", false},
		{"in-flight sibling of the same session", `{"sessionId": "sess-new"}`, "sess-new", false},
		{"in-flight sibling of another session", `{"sessionId": "sess-old"}`, "sess-new", true},
		{"completed sibling", `{"runStatus": "completed"}`, "sess-new", true},
		{"in-flight sibling, caller without sessionId", `{"sessionId": "sess-old"}`, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
			writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
			sibling := filepath.Join(root, paths.DataDir, paths.RunsSubdir,
				"execute-"+state.SlugifyBranch("feat/test")+"-20200101T000000Z.json")
			writeFile(t, sibling, tt.sibling)

			res, err := executeState(root, root, ExecuteStateIn{
				Action:    "init",
				Branch:    "feat/test",
				Quality:   "balanced",
				SessionID: tt.callerSess,
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			m, ok := res.(map[string]any)
			if !ok {
				t.Fatalf("init result is %T, want map[string]any", res)
			}
			pruned, ok := m["prunedOrphans"].([]string)
			if !ok || pruned == nil {
				t.Fatalf("prunedOrphans = %#v, want a non-nil []string", m["prunedOrphans"])
			}
			wantPruned := []string{}
			if !tt.wantOnDisk {
				wantPruned = []string{sibling}
			}
			if !slices.Equal(pruned, wantPruned) {
				t.Errorf("prunedOrphans = %v, want %v", pruned, wantPruned)
			}

			_, statErr := os.Stat(sibling)
			if tt.wantOnDisk && statErr != nil {
				t.Errorf("sibling %s should still exist, got stat error: %v", sibling, statErr)
			}
			if !tt.wantOnDisk && !os.IsNotExist(statErr) {
				t.Errorf("sibling %s still exists, want removed (stat err = %v)", sibling, statErr)
			}
		})
	}
}

// TestExecState_Init_StampsCommitWaves covers the st.Data["commitWaves"]
// stamp: init reuses the same field resolve-config resolved, and normalizes
// anything outside {"true","false"} (an omitted CommitWaves, in particular)
// to "true" so the wave-commit gate always finds a valid string.
func TestExecState_Init_StampsCommitWaves(t *testing.T) {
	tests := []struct {
		name        string
		in          string
		wantStamped string
	}{
		{name: "explicit false", in: "false", wantStamped: "false"},
		{name: "explicit true", in: "true", wantStamped: "true"},
		{name: "omitted defaults to true", in: "", wantStamped: "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			seedInitConfig(t, root)

			_, err := executeState(root, root, ExecuteStateIn{
				Action:      "init",
				Branch:      "feat/test",
				Quality:     "standard",
				CommitWaves: tt.in,
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("init: %v", err)
			}

			data := readExecState(t, root, "feat/test")
			if got := data["commitWaves"]; got != tt.wantStamped {
				t.Errorf("commitWaves = %v, want %q", got, tt.wantStamped)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// init: openspec tasks.md ref stamping
// ---------------------------------------------------------------------------
//
// plan_prepare runs inside plan mode and must not write git-tracked files, so
// it only computes which tasks.md lines are pending a ref comment. init
// applies them for real via stampTaskRefs. Every failure on that path is
// warning-only — a standalone execute has no plan file, and a non-openspec
// plan is not an error — which makes the warnings the only externally visible
// evidence that a stamp was skipped. These tests pin that evidence.

// seedInitConfig writes the minimal config pair that gets init past the KD5
// config-version gate.
func seedInitConfig(t *testing.T, root string) {
	t.Helper()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
}

// initResultWarnings extracts the warnings slice from an init result. A nil
// return means init reported no warnings at all.
func initResultWarnings(t *testing.T, result any) []string {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("init result = %T, want map[string]any", result)
	}
	if m["warnings"] == nil {
		return nil
	}
	w, ok := m["warnings"].([]string)
	if !ok {
		t.Fatalf("warnings = %T, want []string", m["warnings"])
	}
	return w
}

// assertWarning fails unless exactly one warning contains substr.
func assertWarning(t *testing.T, warnings []string, substr string) {
	t.Helper()
	count := 0
	for _, w := range warnings {
		if strings.Contains(w, substr) {
			count++
		}
	}
	if count != 1 {
		t.Errorf("warnings containing %q = %d, want 1; got %v", substr, count, warnings)
	}
}

// assertNoWarning fails if any warning contains substr.
func assertNoWarning(t *testing.T, warnings []string, substr string) {
	t.Helper()
	for _, w := range warnings {
		if strings.Contains(w, substr) {
			t.Errorf("unexpected warning containing %q: %v", substr, warnings)
			return
		}
	}
}

// TestExecState_Init_UnreadablePlanPathWarns covers the os.ReadFile failure
// on in.PlanPath. The read error was previously discarded, which made an
// unreadable plan indistinguishable from a plan that simply is not an
// openspec plan.
func TestExecState_Init_UnreadablePlanPathWarns(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: filepath.Join(root, "does-not-exist.md"),
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v (an unreadable plan must stay warning-only)", err)
	}

	assertWarning(t, initResultWarnings(t, result), "openspec ref stamp skipped: plan unreadable")
}

// TestExecState_Init_StoresPlannedTasks covers the plannedTasks stamp: init
// reads the plan file and stores one {id, name} per "### Task N:" heading in
// plan order. A heading inside a code fence is not a task. plannedTaskIds
// stays as the caller passed it, because the completeness gate reads it.
func TestExecState_Init_StoresPlannedTasks(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, "# Plan\n\n"+
		"### Task 1: Explorer summary builder\n\n**Complexity:** Standard\n\n"+
		"```markdown\n### Task 9: Heading inside a fence\n```\n\n"+
		"### Task 2:   Snapshot contract   \n\nBody.\n\n"+
		"### Task 10: Dashboard page\n")

	result, err := executeState(root, root, ExecuteStateIn{
		Action:         "init",
		Branch:         "feat/test",
		Quality:        "standard",
		PlanPath:       planPath,
		PlannedTaskIds: []string{"1", "2", "10"},
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	want := []any{
		map[string]any{"id": "1", "name": "Explorer summary builder"},
		map[string]any{"id": "2", "name": "Snapshot contract"},
		map[string]any{"id": "10", "name": "Dashboard page"},
	}
	if !reflect.DeepEqual(data["plannedTasks"], want) {
		t.Errorf("plannedTasks = %#v, want %#v", data["plannedTasks"], want)
	}
	wantIDs := []any{"1", "2", "10"}
	if !reflect.DeepEqual(data["plannedTaskIds"], wantIDs) {
		t.Errorf("plannedTaskIds = %#v, want %#v (the completeness gate input must not change)", data["plannedTaskIds"], wantIDs)
	}

	assertStateMatchesSchema(t, result.(map[string]any)["filePath"].(string))
}

// TestExecState_Init_NoPlannedTasksWithoutReadablePlan covers the absent-key
// cases: no planPath, and a planPath that cannot be read. Both leave the key
// out. The unreadable-plan warning stays the only signal.
func TestExecState_Init_NoPlannedTasksWithoutReadablePlan(t *testing.T) {
	cases := []struct {
		name     string
		planPath func(root string) string
		warning  string
	}{
		{"no planPath", func(string) string { return "" }, ""},
		{"unreadable planPath", func(root string) string { return filepath.Join(root, "missing.md") }, "plan unreadable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedInitConfig(t, root)

			result, err := executeState(root, root, ExecuteStateIn{
				Action:         "init",
				Branch:         "feat/test",
				Quality:        "standard",
				PlanPath:       tc.planPath(root),
				PlannedTaskIds: []string{"1"},
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("init: %v", err)
			}

			data := readExecState(t, root, "feat/test")
			if v, present := data["plannedTasks"]; present {
				t.Errorf("plannedTasks = %#v, want the key absent", v)
			}
			if tc.warning != "" {
				assertWarning(t, initResultWarnings(t, result), tc.warning)
			}
			assertStateMatchesSchema(t, result.(map[string]any)["filePath"].(string))
		})
	}
}

// treeListing returns every path under root, with its size, as one sorted
// list. Two listings that are equal mean that nothing was written.
func treeListing(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d", path, info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// planRefusalFix is the Suggestion that a PS1 refusal holds for path. A PS3
// refusal adds planRefusalNoHand.
func planRefusalFix(path string) string {
	return fmt.Sprintf("Run /sdlc:plan %q first. Then give the plan file that plan writes to /sdlc:ship --plan or /sdlc:execute.", path)
}

const planRefusalNoHand = " Do not add task headings by hand."

// assertInitRefused runs init on planPath and expects a DomainError with the
// whole wantMsg and wantFix, no wrapped cause, and no changed file.
func assertInitRefused(t *testing.T, root, workDir, planPath, wantMsg, wantFix string) {
	t.Helper()
	before := treeListing(t, root)
	_, err := executeState(root, workDir, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	assertPlanRefusal(t, err, wantMsg, wantFix)
	if after := treeListing(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("init wrote files after a refusal:\nbefore %v\nafter  %v", before, after)
	}
	if _, statErr := os.Stat(filepath.Join(root, "openspec", "changes")); statErr == nil {
		t.Errorf("init created an OpenSpec change folder after a refusal")
	}
}

// TestExecState_Init_RefusesTopicFile covers a preplan topic file: found by
// its folder, and found by its first line in a folder of another name.
func TestExecState_Init_RefusesTopicFile(t *testing.T) {
	t.Run("in the preplan folder", func(t *testing.T) {
		root := t.TempDir()
		seedInitConfig(t, root)
		path := filepath.Join(root, paths.DataDir, paths.PreplanSubdir, "idea.md")
		writeFile(t, path, "# Topic\n\n### Task 1: A heading in a topic file\n")
		assertInitRefused(t, root, root, path,
			path+" is a preplan topic file, not a plan. It does not lock all technical decisions.",
			planRefusalFix(path))
	})
	t.Run("by the first line", func(t *testing.T) {
		root := t.TempDir()
		seedInitConfig(t, root)
		path := filepath.Join(root, "idea.md")
		writeFile(t, path, preplanTopicMarker+" idea\n\n### Task 1: A heading in a topic file\n")
		assertInitRefused(t, root, root, path,
			path+" is a preplan topic file, not a plan. It does not lock all technical decisions.",
			planRefusalFix(path))
	})
}

// TestExecState_Init_RefusesPlanWithoutTaskHeadings covers a readable file
// with no task heading, and an empty file. Both are refused with the PS3 text.
func TestExecState_Init_RefusesPlanWithoutTaskHeadings(t *testing.T) {
	cases := map[string]string{
		"no task headings":   "# Plan\n\nNo task headings here.\n",
		"heading in a fence": "# Plan\n\n```markdown\n### Task 1: In a fence\n```\n",
		"empty file":         "",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			seedInitConfig(t, root)
			path := filepath.Join(root, "plan.md")
			writeFile(t, path, content)
			assertInitRefused(t, root, root, path,
				path+` is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.`,
				planRefusalFix(path)+planRefusalNoHand)
		})
	}
}

// TestExecState_Init_EmptyPlanPathStartsRun covers init with no planPath: it
// starts a run and writes no plannedTasks.
func TestExecState_Init_EmptyPlanPathStartsRun(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "init", Branch: "feat/test", Quality: "standard",
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, present := readExecState(t, root, "feat/test")["plannedTasks"]; present {
		t.Error("plannedTasks present, want the key absent")
	}
}

// TestExecState_Init_RelativePlanPathUsesWorktree covers a relative planPath:
// it resolves from the active worktree, not from the main root, and the state
// stores the absolute path of the file that init read.
func TestExecState_Init_RelativePlanPathUsesWorktree(t *testing.T) {
	root, worktree := t.TempDir(), t.TempDir()
	seedInitConfig(t, root)
	writeFile(t, filepath.Join(worktree, "plan.md"), "# Plan\n\n### Task 1: From the worktree\n")

	if _, err := executeState(root, worktree, ExecuteStateIn{
		Action: "init", Branch: "feat/test", Quality: "standard", PlanPath: "plan.md",
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("init: %v", err)
	}
	want := []any{map[string]any{"id": "1", "name": "From the worktree"}}
	data := readExecState(t, root, "feat/test")
	if got := data["plannedTasks"]; !reflect.DeepEqual(got, want) {
		t.Errorf("plannedTasks = %#v, want %#v", got, want)
	}
	if want := filepath.Join(worktree, "plan.md"); data["planPath"] != want {
		t.Errorf("planPath = %v, want %v", data["planPath"], want)
	}
}

// TestExecState_Init_UnreadablePlanWarningMasksToken covers a token in the
// path of an absent plan file: the run starts and the whole Warnings list is
// the one masked warning.
func TestExecState_Init_UnreadablePlanWarningMasksToken(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)
	path := filepath.Join(root, "Bearer abcdefghijklmnopqrstuvwxyz", "missing.md")

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "init", Branch: "feat/test", Quality: "standard", PlanPath: path,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v (an absent plan must stay warning-only)", err)
	}
	want := []string{"init: openspec ref stamp skipped: plan unreadable: cannot read " +
		filepath.Join(root, "Bearer [REDACTED]", "missing.md") +
		": no such file or directory. Check the path, or give a readable regular file of at most 8 MiB."}
	if got := initResultWarnings(t, result); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

// TestExecState_Init_PlanSizeLimit covers the 8 MiB plan limit at the limit and
// one byte over it. A plan at the limit is read, so plannedTasks is stored. A
// plan over the limit is unreadable: one warning, and the run starts.
func TestExecState_Init_PlanSizeLimit(t *testing.T) {
	head := "### Task 1: At the limit\n"
	tests := []struct {
		name      string
		size      int
		wantTasks bool
	}{
		{name: "at the limit", size: maxPlanFileBytes, wantTasks: true},
		{name: "one byte over", size: maxPlanFileBytes + 1, wantTasks: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			seedInitConfig(t, root)
			path := filepath.Join(root, "plan.md")
			writeFile(t, path, head+strings.Repeat("x", tt.size-len(head)))

			result, err := executeState(root, root, ExecuteStateIn{
				Action: "init", Branch: "feat/test", Quality: "standard", PlanPath: path,
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			_, hasTasks := readExecState(t, root, "feat/test")["plannedTasks"]
			if hasTasks != tt.wantTasks {
				t.Errorf("plannedTasks present = %v, want %v", hasTasks, tt.wantTasks)
			}
			var want []string
			if !tt.wantTasks {
				want = []string{"init: openspec ref stamp skipped: plan unreadable: cannot read " + path +
					": file is 8388609 bytes, over the 8 MiB limit (8388608 bytes). Check the path, or give a readable regular file of at most 8 MiB."}
			}
			if got := initResultWarnings(t, result); !slices.Equal(got, want) {
				t.Errorf("warnings = %q, want %q", got, want)
			}
		})
	}
}

// TestExecState_Init_StoresPlannedWaves covers the plannedWaves stamp: init
// stores the plannedWavesJson input as given, in input order, with wave 0 for
// the pre-wave tasks.
func TestExecState_Init_StoresPlannedWaves(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)

	result, err := executeState(root, root, ExecuteStateIn{
		Action:           "init",
		Branch:           "feat/test",
		Quality:          "balanced",
		PlannedTaskIds:   []string{"1", "2", "3"},
		PlannedWavesJSON: `[{"number":0,"taskIds":["1"]},{"number":1,"taskIds":["2","3"]}]`,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	want := []any{
		map[string]any{"number": float64(0), "taskIds": []any{"1"}},
		map[string]any{"number": float64(1), "taskIds": []any{"2", "3"}},
	}
	if !reflect.DeepEqual(data["plannedWaves"], want) {
		t.Errorf("plannedWaves = %#v, want %#v", data["plannedWaves"], want)
	}
	assertStateMatchesSchema(t, result.(map[string]any)["filePath"].(string))
}

// TestExecState_Init_NoPlannedWavesWithoutInput covers the absent-key case:
// init without plannedWavesJson writes no plannedWaves key.
func TestExecState_Init_NoPlannedWavesWithoutInput(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:         "init",
		Branch:         "feat/test",
		Quality:        "balanced",
		PlannedTaskIds: []string{"1"},
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("init: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	if v, present := data["plannedWaves"]; present {
		t.Errorf("plannedWaves = %#v, want the key absent", v)
	}
}

// TestExecState_Init_PlannedWavesSkipsTaskIDCheckWithoutPlannedTaskIds covers
// the skipped task-ID check: with no plannedTaskIds, init accepts any task ID
// in plannedWavesJson and stores it.
func TestExecState_Init_PlannedWavesSkipsTaskIDCheckWithoutPlannedTaskIds(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:           "init",
		Branch:           "feat/test",
		Quality:          "balanced",
		PlannedWavesJSON: `[{"number":1,"taskIds":["7"]}]`,
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("init: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	want := []any{map[string]any{"number": float64(1), "taskIds": []any{"7"}}}
	if !reflect.DeepEqual(data["plannedWaves"], want) {
		t.Errorf("plannedWaves = %#v, want %#v", data["plannedWaves"], want)
	}
}

// TestExecState_Init_PlannedWavesPartialCoverage covers partial coverage: the
// schedule is display data only, so init accepts waves that leave out some
// plannedTaskIds and stores them as given.
func TestExecState_Init_PlannedWavesPartialCoverage(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:           "init",
		Branch:           "feat/test",
		Quality:          "balanced",
		PlannedTaskIds:   []string{"1", "2", "3"},
		PlannedWavesJSON: `[{"number":1,"taskIds":["2"]}]`,
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("init: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	want := []any{map[string]any{"number": float64(1), "taskIds": []any{"2"}}}
	if !reflect.DeepEqual(data["plannedWaves"], want) {
		t.Errorf("plannedWaves = %#v, want %#v", data["plannedWaves"], want)
	}
}

// TestExecState_Init_PlannedWavesRejected covers each plannedWavesJson error:
// init returns a DomainError with the matching Msg and Suggestion and writes
// no state file.
func TestExecState_Init_PlannedWavesRejected(t *testing.T) {
	const shape = "Pass plannedWavesJson as a JSON-encoded array, for example '[{\"number\":1,\"taskIds\":[\"2\"]}]'."
	const notArray = "plannedWavesJson is not a JSON array of {number, taskIds}: "
	const oneWave = "Put each task ID in one wave, once."
	cases := []struct {
		name       string
		raw        string
		wantMsg    string // substring of the DomainError Msg
		suggestion string
	}{
		{"not JSON", `not json`, notArray + "invalid character", shape},
		{"object, not array", `{"number":1,"taskIds":["2"]}`, notArray + "json: cannot unmarshal object", shape},
		{"null", `null`, notArray + "got null", shape},
		{"unknown key", `[{"number":1,"tasks":["2"]}]`, notArray + `json: unknown field "tasks"`, shape},
		{"missing number", `[{"taskIds":["2"]}]`, "plannedWavesJson entry 0 has no number", shape},
		{"string number", `[{"number":"1","taskIds":["2"]}]`, notArray + "json: cannot unmarshal string", shape},
		{"trailing data", `[{"number":1,"taskIds":["2"]}] []`, notArray + "extra data after the array", shape},
		{"stray closing bracket", `[{"number":1,"taskIds":["2"]}]]`, notArray + "extra data after the array: invalid character ']'", shape},
		{"stray closing brace", `[{"number":1,"taskIds":["2"]}]}`, notArray + "extra data after the array: invalid character '}'", shape},
		{"empty array", `[]`, "plannedWavesJson has no waves", "Leave out plannedWavesJson when the schedule has no waves."},
		{"negative number", `[{"number":-1,"taskIds":["2"]}]`, "plannedWavesJson wave number -1 is below 0", "Use 0 for the pre-wave tasks and 1 or more for each wave."},
		{"repeated number", `[{"number":1,"taskIds":["2"]},{"number":1,"taskIds":["3"]}]`, "plannedWavesJson gives wave number 1 more than once", "Give each wave number once."},
		{"empty taskIds", `[{"number":1,"taskIds":[]}]`, "plannedWavesJson wave 1 has no taskIds", "Leave out a wave that has no tasks."},
		{"missing taskIds", `[{"number":1}]`, "plannedWavesJson wave 1 has no taskIds", "Leave out a wave that has no tasks."},
		{"unknown task ID", `[{"number":1,"taskIds":["2","9"]}]`, `plannedWavesJson wave 1 names task "9", which is not in plannedTaskIds`, "Use the task IDs from plannedTaskIds, for example \"3\"."},
		{"task ID in two waves", `[{"number":1,"taskIds":["2"]},{"number":2,"taskIds":["3","2"]}]`, `plannedWavesJson names task "2" in wave 1 and again in wave 2`, oneWave},
		{"task ID twice in one wave", `[{"number":1,"taskIds":["2","2"]}]`, `plannedWavesJson names task "2" in wave 1 and again in wave 1`, oneWave},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedInitConfig(t, root)

			_, err := executeState(root, root, ExecuteStateIn{
				Action:           "init",
				Branch:           "feat/test",
				Quality:          "balanced",
				PlannedTaskIds:   []string{"1", "2", "3"},
				PlannedWavesJSON: tc.raw,
			}, fixedClock(testNow))
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
			}
			if !strings.Contains(de.Msg, tc.wantMsg) {
				t.Errorf("Msg = %q, want it to contain %q", de.Msg, tc.wantMsg)
			}
			if de.Suggestion != tc.suggestion {
				t.Errorf("Suggestion = %q, want %q", de.Suggestion, tc.suggestion)
			}
			st, findErr := state.Find(root, "execute", "feat/test")
			if findErr != nil {
				t.Fatalf("find state: %v", findErr)
			}
			if st != nil {
				t.Errorf("init wrote a state file at %s, want none", st.Path)
			}
		})
	}
}

// TestExecState_Init_MissingOpenspecTasksWarns covers the stampTaskRefs
// failure path: the plan names an openspec change, but that change has no
// tasks.md on disk.
func TestExecState_Init_MissingOpenspecTasksWarns(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, "# Plan\n\n**Source:** openspec/changes/add-widget/\n"+demoTask)

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v (a missing tasks.md must stay warning-only)", err)
	}

	warnings := initResultWarnings(t, result)
	assertWarning(t, warnings, "openspec ref stamp skipped")
	// The plan itself read fine — this must not be reported as unreadable.
	assertNoWarning(t, warnings, "plan unreadable")
}

// TestExecState_Init_StampsOpenspecTaskRefs covers the success path end to
// end: init resolves the change from the plan's Source header and stamps the
// change's tasks.md, warning about nothing.
func TestExecState_Init_StampsOpenspecTaskRefs(t *testing.T) {
	root := t.TempDir()
	seedInitConfig(t, root)
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, "# Plan\n\n**Source:** openspec/changes/add-widget/\n"+demoTask)
	tasksPath := filepath.Join(root, "openspec", "changes", "add-widget", "tasks.md")
	writeFile(t, tasksPath, "- [ ] First task\n")

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	assertNoWarning(t, initResultWarnings(t, result), "openspec ref stamp skipped")

	stamped, readErr := os.ReadFile(tasksPath)
	if readErr != nil {
		t.Fatalf("read stamped tasks.md: %v", readErr)
	}
	if !strings.Contains(string(stamped), "<!-- ref:") {
		t.Errorf("tasks.md gained no ref comment; got %q", string(stamped))
	}
}

// TestExecState_Init_StaleConfigRequiresSetup covers the KD5 gate on a
// JSON-era config with no config.toml present. The TOML migration removed
// JSON->TOML auto-migration entirely (configmigrate no longer has any
// migration steps to run), so init must hard-fail with an actionable error
// naming /setup instead of silently migrating in place.
//
// This replaces the former TestExecState_Init_MigratesStaleConfig, which
// asserted the pre-TOML behavior (auto-migrate with a config.json.bak
// backup, surfaced as a migration report) — a capability that no longer
// exists once .sdlc-v2/config.toml is the only source of truth.
func TestExecState_Init_StaleConfigRequiresSetup(t *testing.T) {
	root := t.TempDir()
	// Legacy JSON-era config, no config.toml: must not be silently migrated.
	writeFile(t, filepath.Join(root, paths.DataDir, "config.json"), `{"schemaVersion": 4}`)
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "init",
		Branch:  "feat/test",
		Quality: "standard",
	}, clock)
	if err == nil {
		t.Fatal("expected error for stale JSON-era config; TOML auto-migration was removed")
	}
	if !errors.Is(err, configmigrate.ErrVersionStale) {
		t.Errorf("expected ErrVersionStale, got %v", err)
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError, got %T", err)
	}
}

// TestExecState_Init_MissingConfig covers the KD5 gate's missing-config
// case: a project that never ran /setup gets an actionable error naming
// /setup, not a silent proceed-on-defaults or a generic failure.
func TestExecState_Init_MissingConfig(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "init",
		Branch:  "feat/test",
		Quality: "standard",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing config")
	}
	if !errors.Is(err, configmigrate.ErrConfigMissing) {
		t.Errorf("expected ErrConfigMissing, got %v", err)
	}
	if !strings.Contains(err.Error(), "/setup") {
		t.Errorf("expected error to mention /setup, got %q", err.Error())
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError, got %T", err)
	}
}

func TestExecState_Init_MissingBranch(t *testing.T) {
	root := t.TempDir()
	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "init",
		Quality: "standard",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing branch")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

func TestExecState_Init_MissingQuality(t *testing.T) {
	root := t.TempDir()
	_, err := executeState(root, root, ExecuteStateIn{
		Action: "init",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing quality")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// init — pipelineAuto cross-read from ship state
// ---------------------------------------------------------------------------

// createShipState creates a ship state file with the given data for tests.
func createShipState(t *testing.T, root, branch string, data map[string]any) {
	t.Helper()
	st, err := state.Init(root, "ship", branch, "")
	if err != nil {
		t.Fatalf("create ship state: %v", err)
	}
	for k, v := range data {
		st.Data[k] = v
	}
	if err := state.Write(st); err != nil {
		t.Fatalf("write ship state: %v", err)
	}
}

func TestExecState_Init_PipelineAuto(t *testing.T) {
	t.Run("no ship state returns false", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")

		result, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/test",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		m := result.(map[string]any)
		if pa, ok := m["pipelineAuto"].(bool); !ok || pa {
			t.Errorf("pipelineAuto = %v, want false", m["pipelineAuto"])
		}
	})

	t.Run("ship state flags.auto=true returns true", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/test", map[string]any{
			"flags": map[string]any{"auto": true},
		})

		result, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/test",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		m := result.(map[string]any)
		if pa, ok := m["pipelineAuto"].(bool); !ok || !pa {
			t.Errorf("pipelineAuto = %v, want true", m["pipelineAuto"])
		}
	})

	t.Run("ship state flags.auto=false returns false", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/test", map[string]any{
			"flags": map[string]any{"auto": false},
		})

		result, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/test",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		m := result.(map[string]any)
		if pa, ok := m["pipelineAuto"].(bool); !ok || pa {
			t.Errorf("pipelineAuto = %v, want false", m["pipelineAuto"])
		}
	})

	t.Run("ship state flags.auto string type returns false", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/test", map[string]any{
			"flags": map[string]any{"auto": "true"},
		})

		result, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/test",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		m := result.(map[string]any)
		if pa, ok := m["pipelineAuto"].(bool); !ok || pa {
			t.Errorf("pipelineAuto = %v, want false (string \"true\" is not bool true)", m["pipelineAuto"])
		}
	})

	t.Run("corrupt ship state returns false with warning", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		// Create a valid ship state, then overwrite its file with corrupt JSON.
		createShipState(t, root, "feat/test", map[string]any{})
		shipSt, err := state.Find(root, "ship", "feat/test")
		if err != nil || shipSt == nil {
			t.Fatalf("find ship state for corruption: err=%v, st=%v", err, shipSt)
		}
		if err := os.WriteFile(shipSt.Path, []byte("{not json"), 0o644); err != nil {
			t.Fatalf("corrupt ship state: %v", err)
		}

		result, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/test",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		m := result.(map[string]any)
		if pa, ok := m["pipelineAuto"].(bool); !ok || pa {
			t.Errorf("pipelineAuto = %v, want false (corrupt ship state)", m["pipelineAuto"])
		}
		warnings, ok := m["warnings"].([]string)
		if !ok || len(warnings) == 0 {
			t.Errorf("expected non-empty warnings for corrupt ship state, got %v", m["warnings"])
		}
	})
}

// ---------------------------------------------------------------------------
// init: openspec materialize
//
// init materializes a plan's staged OpenSpec change (openspec.Materialize)
// before state.Init writes the run's state file, so a materialize failure
// leaves no execute-state file behind. These tests cover: the create path
// (and that it runs before the ref-stamp step, against the same freshly
// created tasks.md), the idempotent "already" path, and a materialize error
// aborting init before any state file is written.
// ---------------------------------------------------------------------------

// demoTask is one task heading. A plan needs at least one task heading, or
// ship_prepare, wave-compute and init refuse it. Append it to a test plan
// that has only header lines.
const demoTask = "\n### Task 1: Demo task\n"

// matPlanHeaders returns a plan with both the **Source:** header (consumed by
// the ref-stamp step) and the **OpenSpec-Staging:** header (consumed by
// openspec.Materialize), naming the same change — the shape a real staged
// plan has after openspec_instructions then openspec_stage.
func matPlanHeaders(change string) string {
	return "# Plan\n\n**Source:** openspec/changes/" + change + "/\n" +
		"**OpenSpec-Staging:** .sdlc-v2/openspec-staging/" + change + "/\n\n## Tasks\n" + demoTask
}

// writeMaterializeStaging writes files into
// <root>/.sdlc-v2/openspec-staging/<change>/ plus a stage.json recording each
// file's correct SHA-256, mirroring what openspec.Stage leaves behind.
func writeMaterializeStaging(t *testing.T, root, change string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(root, ".sdlc-v2", "openspec-staging", change)
	m := openspec.StageManifest{Change: change, Schema: "spec-driven"}
	for path, content := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(path)), content)
		sum := sha256.Sum256([]byte(content))
		m.Files = append(m.Files, openspec.StagedFile{Path: path, SHA256: hex.EncodeToString(sum[:])})
	}
	if err := fsx.AtomicWriteJSON(filepath.Join(dir, openspec.StageManifestFile), m); err != nil {
		t.Fatalf("write stage.json: %v", err)
	}
}

// stubOpenspecForMaterialize installs an `openspec` PATH stub for the two CLI
// calls Materialize's rule 8 (createChange) makes: `new change <c>` (creates
// openspec/changes/<c>/.openspec.yaml, mirroring the real CLI) and `validate
// <c> --strict`.
func stubOpenspecForMaterialize(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  \"new change\")\n" +
		"    mkdir -p \"openspec/changes/$3\" && : > \"openspec/changes/$3/.openspec.yaml\"\n" +
		"    echo \"Created change '$3'\"\n" +
		"    exit 0 ;;\n" +
		"esac\n" +
		"case \"$1\" in\n" +
		"  validate)\n" +
		"    echo \"Change '$2' is valid\"\n" +
		"    exit 0 ;;\n" +
		"esac\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "openspec"), []byte(script), 0o755); err != nil {
		t.Fatalf("write openspec stub: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// setMaterializeStagePlanPath rewrites the planPath (owner key) of the
// stage.json that writeMaterializeStaging wrote for change.
func setMaterializeStagePlanPath(t *testing.T, root, change, planPath string) {
	t.Helper()
	p := filepath.Join(root, ".sdlc-v2", "openspec-staging", change, openspec.StageManifestFile)
	var m openspec.StageManifest
	if err := fsx.ReadJSON(p, &m); err != nil {
		t.Fatalf("read stage.json: %v", err)
	}
	m.PlanPath = planPath
	if err := fsx.AtomicWriteJSON(p, m); err != nil {
		t.Fatalf("write stage.json: %v", err)
	}
}

// TestExecuteInitMaterialize_OwnerMismatch: a staging whose stage.json names
// another plan makes init return a DomainError with the owner Suggestion. No
// state file is written, the staging stays, and no change dir is created.
func TestExecuteInitMaterialize_OwnerMismatch(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	seedInitConfig(t, root)
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, root, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})
	owner := filepath.Join(root, "plan-a.md")
	setMaterializeStagePlanPath(t, root, "add-widget", owner)
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, matPlanHeaders("add-widget"))

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
	}
	if want := "belongs to plan " + owner + ", not " + planPath; !strings.Contains(de.Msg, want) {
		t.Errorf("Msg = %q, want it to contain %q", de.Msg, want)
	}
	if want := "Run ship or execute with the plan " + owner + ", or pick another change name in the plan header and run /sdlc:plan again."; de.Suggestion != want {
		t.Errorf("Suggestion = %q, want %q", de.Suggestion, want)
	}
	st, findErr := state.Find(root, "execute", "feat/test")
	if findErr != nil {
		t.Fatalf("find state: %v", findErr)
	}
	if st != nil {
		t.Errorf("init wrote a state file at %s, want none", st.Path)
	}
	if _, err := os.Stat(filepath.Join(root, ".sdlc-v2", "openspec-staging", "add-widget", "tasks.md")); err != nil {
		t.Errorf("staging tasks.md: %v, want it kept", err)
	}
	if _, err := os.Stat(filepath.Join(root, "openspec", "changes", "add-widget")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("change dir stat = %v, want not exist", err)
	}
}

// TestMapMaterializeError pins every branch of mapMaterializeError: the
// error class, Msg, Suggestion, and that Cause keeps the original error.
func TestMapMaterializeError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		wantDomain     bool
		wantData       bool
		wantMsg        string
		wantSuggestion string
	}{
		{
			name:           "CLI not found",
			err:            openspec.ErrCLINotFound,
			wantMsg:        openspec.ErrCLINotFound.Error(),
			wantSuggestion: openspecCLISuggestion,
		},
		{
			name:           "invalid change name",
			err:            fmt.Errorf("%w: %q", openspec.ErrInvalidChangeName, "Bad_Name"),
			wantDomain:     true,
			wantMsg:        "init: " + fmt.Errorf("%w: %q", openspec.ErrInvalidChangeName, "Bad_Name").Error(),
			wantSuggestion: openspecNameSuggestion,
		},
		{
			name:           "materialize rule violation",
			err:            fmt.Errorf("%w: staged file proposal.md changed after validation", openspec.ErrMaterialize),
			wantDomain:     true,
			wantMsg:        "init: " + fmt.Errorf("%w: staged file proposal.md changed after validation", openspec.ErrMaterialize).Error(),
			wantSuggestion: "Fix the staged change as the message describes",
		},
		{
			name:           "staging owned by another plan",
			err:            &openspec.StagingOwnerError{Change: "add-widget", Owner: "/plans/a.md", PlanPath: "/plans/b.md"},
			wantDomain:     true,
			wantMsg:        `init: openspec materialize: staging of "add-widget" belongs to plan /plans/a.md, not /plans/b.md`,
			wantSuggestion: "Run ship or execute with the plan /plans/a.md, or pick another change name in the plan header and run /sdlc:plan again.",
		},
		{
			name:           "stage.json too large",
			err:            fmt.Errorf("%w: stage.json is 2000000 bytes, limit 1048576 bytes", openspec.ErrStageManifestTooLarge),
			wantData:       true,
			wantMsg:        "init: stage.json too large: stage.json is 2000000 bytes, limit 1048576 bytes",
			wantSuggestion: "Run openspec_stage again to write a new stage.json.",
		},
		{
			name:           "unknown error",
			err:            errors.New("permission denied"),
			wantMsg:        "init: openspec materialize: permission denied",
			wantSuggestion: "Check that openspec/config.yaml exists in the active worktree",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mapMaterializeError(tc.err)
			var msg, suggestion string
			var cause error
			if tc.wantData {
				de, ok := got.(*mcpserver.DataError)
				if !ok {
					t.Fatalf("got %T, want *mcpserver.DataError", got)
				}
				msg, suggestion, cause = de.Msg, de.Suggestion, de.Cause
			} else if tc.wantDomain {
				de, ok := got.(*mcpserver.DomainError)
				if !ok {
					t.Fatalf("got %T, want *mcpserver.DomainError", got)
				}
				msg, suggestion, cause = de.Msg, de.Suggestion, de.Cause
			} else {
				ie, ok := got.(*mcpserver.InfraError)
				if !ok {
					t.Fatalf("got %T, want *mcpserver.InfraError", got)
				}
				msg, suggestion, cause = ie.Msg, ie.Suggestion, ie.Cause
			}
			if msg != tc.wantMsg {
				t.Errorf("Msg = %q, want %q", msg, tc.wantMsg)
			}
			if !strings.HasPrefix(suggestion, tc.wantSuggestion) {
				t.Errorf("Suggestion = %q, want prefix %q", suggestion, tc.wantSuggestion)
			}
			if cause != tc.err {
				t.Errorf("Cause = %v, want the original error %v", cause, tc.err)
			}
		})
	}
}

// TestExecuteInitMaterialize_Created covers the create path end to end: a
// staged plan with no existing target directory materializes
// openspec/changes/<change>/ before state.Init runs, the result and the
// persisted state both carry openspec:{change, materialized:"created"}, and
// the ref-stamp step (which runs after materialize) stamps the freshly
// created tasks.md -- proof materialize ran first.
func TestExecuteInitMaterialize_Created(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	seedInitConfig(t, root)
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, root, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, matPlanHeaders("add-widget"))

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result = %T, want map[string]any", result)
	}
	osp, ok := m["openspec"].(map[string]any)
	if !ok {
		t.Fatalf("result[\"openspec\"] = %v (%T), want map[string]any", m["openspec"], m["openspec"])
	}
	if osp["change"] != "add-widget" || osp["materialized"] != "created" {
		t.Errorf("result openspec = %v, want {change:add-widget materialized:created}", osp)
	}
	assertNoWarning(t, initResultWarnings(t, result), "openspec ref stamp skipped")

	// Ordering proof: materialize creates tasks.md; the ref-stamp step then
	// finds and stamps that same freshly created file.
	tasksPath := filepath.Join(root, "openspec", "changes", "add-widget", "tasks.md")
	stamped, readErr := os.ReadFile(tasksPath)
	if readErr != nil {
		t.Fatalf("read stamped tasks.md: %v", readErr)
	}
	if !strings.Contains(string(stamped), "<!-- ref:") {
		t.Errorf("tasks.md gained no ref comment; got %q", string(stamped))
	}

	// The persisted state file carries the same openspec field, and it
	// validates against the updated schema.
	data := readExecState(t, root, "feat/test")
	dataOsp, ok := data["openspec"].(map[string]any)
	if !ok || dataOsp["change"] != "add-widget" || dataOsp["materialized"] != "created" {
		t.Fatalf("persisted openspec = %v, want {change:add-widget materialized:created}", data["openspec"])
	}
	assertStateMatchesSchema(t, m["filePath"].(string))
}

// TestExecuteInitMaterialize_Already covers the idempotent path: a second
// init against an already-materialized change reports materialized:"already"
// and does not re-run the CLI or change the target directory.
func TestExecuteInitMaterialize_Already(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	seedInitConfig(t, root)
	stubOpenspecForMaterialize(t)
	writeMaterializeStaging(t, root, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, matPlanHeaders("add-widget"))

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("first init: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test2",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("second init: %v", err)
	}
	m := result.(map[string]any)
	osp, ok := m["openspec"].(map[string]any)
	if !ok {
		t.Fatalf("result[\"openspec\"] = %v, want map[string]any", m["openspec"])
	}
	if osp["materialized"] != "already" {
		t.Errorf("materialized = %v, want already", osp["materialized"])
	}
}

// TestExecuteInitMaterialize_TargetDiffers covers a Materialize error (rule
// 5: target and staging both exist and differ): init must return a
// DomainError and must NOT call state.Init -- no execute-state file is
// written.
func TestExecuteInitMaterialize_TargetDiffers(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	seedInitConfig(t, root)

	targetDir := filepath.Join(root, "openspec", "changes", "add-widget")
	writeFile(t, filepath.Join(targetDir, ".openspec.yaml"), "schema: spec-driven\n")
	writeFile(t, filepath.Join(targetDir, "tasks.md"), "- [ ] Different\n")
	writeMaterializeStaging(t, root, "add-widget", map[string]string{"tasks.md": "- [ ] First task\n"})
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, matPlanHeaders("add-widget"))

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "init",
		Branch:   "feat/test",
		Quality:  "standard",
		PlanPath: planPath,
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for materialize target-differs conflict")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("err = %T (%v), want *mcpserver.DomainError", err, err)
	}

	st, findErr := state.Find(root, "execute", "feat/test")
	if findErr != nil {
		t.Fatalf("state.Find: %v", findErr)
	}
	if st != nil {
		t.Fatalf("execute state file exists at %s after materialize error; want none written", st.Path)
	}
}

// assertStateMatchesSchema validates the state file at filePath against
// plugins/sdlc/schemas/execute-state.schema.json.
func assertStateMatchesSchema(t *testing.T, filePath string) {
	t.Helper()
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "execute-state.schema.json"))
	if err != nil {
		t.Fatalf("abs schema path: %v", err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Errorf("state file does not match execute-state.schema.json: %v\nstate: %s", err, raw)
	}
}

// ---------------------------------------------------------------------------
// wave nil guard (parity with JS --wave required); wave 0 is a valid
// pre-wave number and must be accepted, not rejected.
// ---------------------------------------------------------------------------

func TestExecState_WaveNilRejected(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "main", map[string]any{})

	actions := []string{"wave-start", "wave-done", "wave-fail", "wave-committed", "wave-commit", "task-done", "task-fail"}
	for _, action := range actions {
		t.Run(action, func(t *testing.T) {
			_, err := executeState(root, root, ExecuteStateIn{
				Action: action,
				Branch: "main",
				TaskID: "T1", // needed for task-done/task-fail
			}, fixedClock(testNow))
			if err == nil {
				t.Fatal("expected error for wave=nil")
			}
			de, ok := err.(*mcpserver.DomainError)
			if !ok {
				t.Fatalf("expected DomainError, got %T: %v", err, err)
			}
			if de.Msg != "--wave is required" {
				t.Errorf("msg = %q, want %q", de.Msg, "--wave is required")
			}
		})
	}
}

// TestExecState_WaveZeroAccepted confirms wave:0 (the documented pre-wave)
// is accepted by wave-start and wave-done, creating/completing a wave
// entry with number: 0 rather than being rejected as "not provided".
func TestExecState_WaveZeroAccepted(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(0),
	}, clock)
	if err != nil {
		t.Fatalf("wave-start wave=0: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	waves, _ := data["waves"].([]any)
	if len(waves) != 1 {
		t.Fatalf("expected 1 wave, got %d", len(waves))
	}
	w := waves[0].(map[string]any)
	if w["number"] != float64(0) {
		t.Errorf("wave number = %v, want 0", w["number"])
	}
	if w["status"] != "in_progress" {
		t.Errorf("wave status = %v, want in_progress", w["status"])
	}

	_, err = executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(0),
		Status: "completed",
	}, clock)
	if err != nil {
		t.Fatalf("wave-done wave=0: %v", err)
	}

	data = readExecState(t, root, "feat/test")
	w = data["waves"].([]any)[0].(map[string]any)
	if w["number"] != float64(0) {
		t.Errorf("wave number = %v, want 0", w["number"])
	}
	if w["status"] != "completed" {
		t.Errorf("wave status = %v, want completed", w["status"])
	}
}

// ---------------------------------------------------------------------------
// wave-start
// ---------------------------------------------------------------------------

func TestExecState_WaveStart(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	waves, _ := data["waves"].([]any)
	if len(waves) != 1 {
		t.Fatalf("expected 1 wave, got %d", len(waves))
	}
	w := waves[0].(map[string]any)
	if w["status"] != "in_progress" {
		t.Errorf("wave status = %v, want in_progress", w["status"])
	}
}

func TestExecState_WaveStart_WithTasks(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"T1","name":"Task One","description":"Do thing"}]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-1",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start with tasks: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if m.RunID != "test-run-1" {
		t.Errorf("runId = %v, want test-run-1", m.RunID)
	}
	if len(m.FactSheets) == 0 {
		t.Error("expected factSheets in result")
	}
	if m.Summary == "" {
		t.Error("expected non-empty Summary in narration")
	}
	if m.Next == nil {
		t.Error("expected Next action in narration")
	}
}

func TestExecState_WaveStart_MissingState(t *testing.T) {
	root := t.TempDir()
	// Create the state dir but no state file.
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing state")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// wave-done
// ---------------------------------------------------------------------------

func TestExecState_WaveDone(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	decisions := `["Use REST API for integration"]`

	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-done",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		Status:    "completed",
		Decisions: decisions,
	}, clock)
	if err != nil {
		t.Fatalf("wave-done: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	if w["status"] != "completed" {
		t.Errorf("wave status = %v, want completed", w["status"])
	}
	if _, ok := w["completedAt"]; !ok {
		t.Error("expected completedAt on wave")
	}

	ctx := data["context"].(map[string]any)
	decs, _ := ctx["decisionsFromPriorWaves"].([]any)
	if len(decs) != 1 || decs[0] != "Use REST API for integration" {
		t.Errorf("decisions = %v, want [Use REST API for integration]", decs)
	}
}

func TestExecState_WaveDone_InvalidDecisionsJSON(t *testing.T) {
	root := t.TempDir()
	// Parse error comes BEFORE state lookup.
	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-done",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		Decisions: "not json",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for invalid decisions JSON")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError (arg error before state lookup), got %T", err)
	}
}

// TestExecState_WaveDone_IssueSummary confirms wave-done's response carries
// issueCount/issueHighlights once the state has recorded issues, and omits
// them (backward-compat: no key at all) when there are none.
func TestExecState_WaveDone_IssueSummary(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	// No issues recorded yet: IssueCount should be 0.
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-done: %v", err)
	}
	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if m.IssueCount != 0 {
		t.Errorf("issueCount = %d, want 0 when no issues", m.IssueCount)
	}
	if m.Summary == "" {
		t.Error("expected non-empty Summary in narration")
	}
	if m.Next == nil {
		t.Error("expected Next action in narration")
	}

	// Fail a task, then re-complete the wave: the response must now surface
	// the accumulated issue.
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "task-fail",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TaskID:    "T1",
		ErrorText: "boom",
	}, clock); err != nil {
		t.Fatalf("task-fail: %v", err)
	}
	result, err = executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
		Status: "partial",
	}, clock)
	if err != nil {
		t.Fatalf("wave-done: %v", err)
	}
	m, ok = result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if m.IssueCount != 1 {
		t.Errorf("issueCount = %v, want 1", m.IssueCount)
	}
	wantHighlight := "[error] Task T1 failed"
	if len(m.IssueHighlights) != 1 || m.IssueHighlights[0] != wantHighlight {
		t.Errorf("issueHighlights = %v, want [%q]", m.IssueHighlights, wantHighlight)
	}
}

// TestExecState_BackwardCompatNoIssuesArray confirms a state file written
// before issues[] existed still loads and accepts issue-recording actions
// without erroring — the acceptance criterion for this task.
func TestExecState_BackwardCompatNoIssuesArray(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	data := readExecState(t, root, "feat/test")
	if _, ok := data["issues"]; ok {
		t.Fatal("fixture unexpectedly has an issues key")
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-fail",
		Branch: "feat/test",
		Wave:   intPtr(1),
		TaskID: "T1",
	}, clock); err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	data = readExecState(t, root, "feat/test")
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
}

// ---------------------------------------------------------------------------
// wave-fail
// ---------------------------------------------------------------------------

func TestExecState_WaveFail(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-fail",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-fail: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	if w["status"] != "failed" {
		t.Errorf("wave status = %v, want failed", w["status"])
	}
	if data["failedWave"] != float64(1) {
		t.Errorf("failedWave = %v (%T), want 1", data["failedWave"], data["failedWave"])
	}
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
	issue, _ := issues[0].(map[string]any)
	if issue["wave"] != float64(1) || issue["severity"] != "error" || issue["category"] != "wave-fail" {
		t.Errorf("issue = %v, want wave=1 severity=error category=wave-fail", issue)
	}
}

// TestExecState_WaveFail_TimedOutRecordsDetail confirms a timeout with no
// explicit error text still records a meaningful issue detail.
func TestExecState_WaveFail_TimedOutRecordsDetail(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "wave-fail",
		Branch:   "feat/test",
		Wave:     intPtr(1),
		TimedOut: true,
	}, clock)
	if err != nil {
		t.Fatalf("wave-fail: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	issues, _ := data["issues"].([]any)
	issue, _ := issues[0].(map[string]any)
	if issue["detail"] != "timed out" {
		t.Errorf("issue detail = %v, want %q", issue["detail"], "timed out")
	}
}

// ---------------------------------------------------------------------------
// wave-committed
// ---------------------------------------------------------------------------

func TestExecState_WaveCommitted(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-committed",
		Branch: "feat/test",
		Wave:   intPtr(1),
		SHA:    "abc123",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-committed: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	if w["committedSha"] != "abc123" {
		t.Errorf("committedSha = %v, want abc123", w["committedSha"])
	}
}

func TestExecState_WaveCommitted_Idempotent(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number":       1,
				"status":       "completed",
				"committedSha": "abc123",
				"tasks":        []any{},
			},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-committed",
		Branch: "feat/test",
		Wave:   intPtr(1),
		SHA:    "abc123",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("idempotent commit should not error: %v", err)
	}
}

func TestExecState_WaveCommitted_Conflict(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number":       1,
				"status":       "completed",
				"committedSha": "abc123",
				"tasks":        []any{},
			},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-committed",
		Branch: "feat/test",
		Wave:   intPtr(1),
		SHA:    "def456",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for sha conflict")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError for sha conflict, got %T", err)
	}
}

func TestExecState_WaveCommitted_NotCompleted(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-committed",
		Branch: "feat/test",
		Wave:   intPtr(1),
		SHA:    "abc123",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for non-completed wave")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// wave-commit
// ---------------------------------------------------------------------------

// headSHA returns the full sha of HEAD in the git repo at dir.
func headSHA(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// commitCount returns the number of commits reachable from HEAD in the git
// repo at dir.
func commitCount(t *testing.T, dir string) int {
	t.Helper()
	cmd := exec.Command("git", "rev-list", "--count", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-list --count HEAD: %v", err)
	}
	n := 0
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n); err != nil {
		t.Fatalf("parse commit count %q: %v", out, err)
	}
	return n
}

// seedExecStateCommitted creates a completed-wave exec state in dir (a git
// repo already carrying an initial commit) and commits the state file(s) so
// the working tree is clean before the test exercises wave-commit's git
// side effects in isolation.
func seedExecStateCommitted(t *testing.T, dir string, wave map[string]any) {
	t.Helper()
	createExecState(t, dir, "feat/test", map[string]any{
		"waves":   []any{wave},
		"context": map[string]any{},
	})
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "seed exec state")
}

func TestExecState_WaveCommit_Success(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	seedExecStateCommitted(t, dir, map[string]any{"number": 1, "status": "completed", "tasks": []any{}})

	beforeSHA := headSHA(t, dir)
	beforeCount := commitCount(t, dir)

	// Simulate wave work: one new file to be picked up by `git add -A`.
	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("wave 1 work"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := executeState(dir, dir, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "Add narration payloads",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if !out.Committed {
		t.Error("Committed = false, want true")
	}
	if out.Idempotent {
		t.Error("Idempotent = true, want false")
	}
	if out.SHA == "" {
		t.Error("SHA is empty")
	}
	afterSHA := headSHA(t, dir)
	if out.SHA != afterSHA {
		t.Errorf("SHA = %q, want new HEAD %q", out.SHA, afterSHA)
	}
	if afterSHA == beforeSHA {
		t.Error("HEAD did not move: no commit was created")
	}
	if got, want := commitCount(t, dir), beforeCount+1; got != want {
		t.Errorf("commit count = %d, want %d", got, want)
	}
	if !strings.Contains(out.Summary, "(1 files)") {
		t.Errorf("Summary = %q, want to contain %q", out.Summary, "(1 files)")
	}
	if out.Next == nil || out.Next.ID != "wave-2" {
		t.Errorf("Next = %+v, want ID wave-2", out.Next)
	}
	if out.Next != nil && out.Next.Instruction != "Call wave-start for wave 2." {
		t.Errorf("Next.Instruction = %q", out.Next.Instruction)
	}

	// Commit message lands verbatim: no tool-added prefix.
	logCmd := exec.Command("git", "log", "-1", "--pretty=%B")
	logCmd.Dir = dir
	logOut, err := logCmd.Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if got := strings.TrimSpace(string(logOut)); got != "Add narration payloads" {
		t.Errorf("commit message = %q, want %q", got, "Add narration payloads")
	}

	// feature.txt was staged and committed by wave-commit's own `git add -A`
	// + `git commit`, so it must not show up as a pending change afterward.
	// (The state file itself legitimately shows as modified post-commit:
	// execActionWaveCommit records committedSha via a plain state.Write
	// AFTER the git commit completes, so that bookkeeping write is never
	// part of the commit it describes — same trailing-write shape as the
	// manual wave-committed action.)
	statusCmd := exec.Command("git", "status", "--porcelain")
	statusCmd.Dir = dir
	statusOut, err := statusCmd.Output()
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.Contains(string(statusOut), "feature.txt") {
		t.Errorf("feature.txt not committed, still pending: %q", statusOut)
	}

	// State records the new sha.
	data := readExecState(t, dir, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	if w["committedSha"] != out.SHA {
		t.Errorf("committedSha = %v, want %v", w["committedSha"], out.SHA)
	}
}

func TestExecState_WaveCommit_EmptyDiff(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	seedExecStateCommitted(t, dir, map[string]any{"number": 1, "status": "completed", "tasks": []any{}})

	beforeSHA := headSHA(t, dir)

	res, err := executeState(dir, dir, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "nothing changed",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if out.Committed {
		t.Error("Committed = true, want false")
	}
	if out.Reason != "nothing to commit" {
		t.Errorf("Reason = %q, want %q", out.Reason, "nothing to commit")
	}
	if got := headSHA(t, dir); got != beforeSHA {
		t.Errorf("HEAD moved to %q, want unchanged %q", got, beforeSHA)
	}
}

func TestExecState_WaveCommit_MissingMessage(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-commit",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing message")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T", err)
	}
	if !strings.Contains(de.Msg, "message") {
		t.Errorf("error message = %q, want to mention message", de.Msg)
	}
}

func TestExecState_WaveCommit_BlankMessage(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "   ",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for blank message")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

func TestExecState_WaveCommit_WaveNotFound(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing wave")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

func TestExecState_WaveCommit_NotCompleted(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for non-completed wave")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

func TestExecState_WaveCommit_CommitWavesDisabled(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{}},
		},
		"context": map[string]any{},
	})
	if err := config.WriteSection(root, "execute", map[string]any{"commitWaves": false}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	res, err := executeState(root, root, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if out.Committed {
		t.Error("Committed = true, want false when commitWaves is disabled")
	}
	if out.Next == nil || !strings.Contains(out.Next.Instruction, "manually") {
		t.Errorf("Next = %+v, want a manual-commit instruction", out.Next)
	}

	// No committedSha should have been recorded.
	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	if _, has := w["committedSha"]; has {
		t.Errorf("committedSha = %v, want unset", w["committedSha"])
	}
}

// TestExecState_WaveCommit_StateCommitWavesOverridesConfig covers the
// st.Data["commitWaves"]-first path: a run initialized with commitWaves
// resolved to "false" must skip the commit even though top-level
// execute.commitWaves config says true, since the state file's own
// resolved value (recorded at init) is what this run actually agreed to.
func TestExecState_WaveCommit_StateCommitWavesOverridesConfig(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{}},
		},
		"context":     map[string]any{},
		"commitWaves": "false",
	})
	if err := config.WriteSection(root, "execute", map[string]any{"commitWaves": true}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	res, err := executeState(root, root, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if out.Committed {
		t.Error("Committed = true, want false when st.Data[\"commitWaves\"] is \"false\", even though config says true")
	}
}

// TestExecState_WaveCommit_MissingStateCommitWavesFallsBackToConfig covers
// a pre-existing state file (created before this field existed) with no
// st.Data["commitWaves"] key at all: the gate must fall back to
// execCommitWavesEnabled(root) rather than treating the absent key as false.
func TestExecState_WaveCommit_MissingStateCommitWavesFallsBackToConfig(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")

	seedExecStateCommitted(t, dir, map[string]any{"number": 1, "status": "completed", "tasks": []any{}})
	if err := config.WriteSection(dir, "execute", map[string]any{"commitWaves": true}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("wave 1 work"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := executeState(dir, dir, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if !out.Committed {
		t.Error("Committed = false, want true: no st.Data[\"commitWaves\"] should fall back to config execute.commitWaves=true")
	}
}

func TestExecState_WaveCommit_IdempotentResume(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	existingSHA := headSHA(t, dir)

	seedExecStateCommitted(t, dir, map[string]any{
		"number":       1,
		"status":       "completed",
		"committedSha": existingSHA,
		"tasks":        []any{},
	})
	// seedExecStateCommitted's own "seed exec state" commit moves HEAD past
	// existingSHA (existingSHA remains its ancestor); capture the resume
	// baseline AFTER seeding, not the pre-seed sha, so the "HEAD unchanged"
	// check below reflects what wave-commit itself is expected to leave
	// alone.
	beforeSHA := headSHA(t, dir)
	beforeCount := commitCount(t, dir)

	res, err := executeState(dir, dir, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "should not be used",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}

	out, ok := res.(ExecWaveCommitOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveCommitOut", res)
	}
	if !out.Committed {
		t.Error("Committed = false, want true for idempotent resume")
	}
	if !out.Idempotent {
		t.Error("Idempotent = false, want true")
	}
	if out.SHA != existingSHA {
		t.Errorf("SHA = %q, want existing %q", out.SHA, existingSHA)
	}
	if got := headSHA(t, dir); got != beforeSHA {
		t.Errorf("HEAD moved to %q, want unchanged %q", got, beforeSHA)
	}
	if got := commitCount(t, dir); got != beforeCount {
		t.Errorf("commit count = %d, want unchanged %d (no double-commit)", got, beforeCount)
	}
}

func TestExecState_WaveCommit_DivergedConflict(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	gitCommit(t, dir, "c2")
	divergedSHA := headSHA(t, dir)

	// Roll the branch back so divergedSHA is no longer an ancestor of HEAD.
	runGit(t, dir, "reset", "--hard", "HEAD~1")

	seedExecStateCommitted(t, dir, map[string]any{
		"number":       1,
		"status":       "completed",
		"committedSha": divergedSHA,
		"tasks":        []any{},
	})

	_, err := executeState(dir, dir, ExecuteStateIn{
		Action:  "wave-commit",
		Branch:  "feat/test",
		Wave:    intPtr(1),
		Message: "msg",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for diverged committedSha")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T", err)
	}
	// wave-committed never overwrites a different recorded sha, so the
	// suggestion must not point there. It must name the state file the
	// caller has to edit and the reflog route to restore the history.
	if strings.Contains(de.Suggestion, "wave-committed") {
		t.Errorf("Suggestion = %q, must not suggest wave-committed (it refuses to overwrite a recorded sha)", de.Suggestion)
	}
	st, ferr := state.Find(dir, "execute", "feat/test")
	if ferr != nil || st == nil {
		t.Fatalf("find state: %v", ferr)
	}
	for _, want := range []string{st.Path, "committedSha", "git reflog", "retry wave-commit"} {
		if !strings.Contains(de.Suggestion, want) {
			t.Errorf("Suggestion = %q, want it to mention %q", de.Suggestion, want)
		}
	}
}

// ---------------------------------------------------------------------------
// task-done
// ---------------------------------------------------------------------------

func TestExecState_TaskDone(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T1",
		TaskName:     "Task One",
		FilesChanged: `["src/a.go","src/b.go"]`,
		FilesAdded:   `["src/a.go"]`,
	}, clock)
	if err != nil {
		t.Fatalf("task-done: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	tasks := w["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	task := tasks[0].(map[string]any)
	if task["status"] != "completed" {
		t.Errorf("task status = %v, want completed", task["status"])
	}

	// Check context updated.
	ctx := data["context"].(map[string]any)
	fa := ctx["filesAdded"].([]any)
	fm := ctx["filesModified"].([]any)
	if len(fa) != 1 || fa[0] != "src/a.go" {
		t.Errorf("filesAdded = %v, want [src/a.go]", fa)
	}
	if len(fm) != 1 || fm[0] != "src/b.go" {
		t.Errorf("filesModified = %v, want [src/b.go]", fm)
	}

	ct := ctx["completedTaskIds"].([]any)
	if len(ct) != 1 || ct[0] != "T1" {
		t.Errorf("completedTaskIds = %v, want [T1]", ct)
	}
}

func TestExecState_TaskDone_FilesAddedSubsetViolation(t *testing.T) {
	root := t.TempDir()
	// Validation before state lookup: state not needed.
	_, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		TaskID:       "T1",
		FilesChanged: `["src/a.go"]`,
		FilesAdded:   `["src/b.go"]`,
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for filesAdded not subset of filesChanged")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

// TestExecState_TaskDone_DoneWithConcerns confirms status=DONE_WITH_CONCERNS
// appends a warning issue while the persisted task row still records
// status="completed" (the schema's task status enum has no
// DONE_WITH_CONCERNS member — the concern lives only in issues[]).
func TestExecState_TaskDone_DoneWithConcerns(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "task-done",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TaskID:    "T1",
		Status:    "DONE_WITH_CONCERNS",
		ErrorText: "left a TODO for follow-up",
	}, clock)
	if err != nil {
		t.Fatalf("task-done: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	task := w["tasks"].([]any)[0].(map[string]any)
	if task["status"] != "completed" {
		t.Errorf("task status = %v, want completed (DONE_WITH_CONCERNS must not leak into the status enum)", task["status"])
	}

	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
	issue, _ := issues[0].(map[string]any)
	if issue["taskId"] != "T1" || issue["severity"] != "warning" || issue["category"] != "done-with-concerns" {
		t.Errorf("issue = %v, want taskId=T1 severity=warning category=done-with-concerns", issue)
	}
	if issue["detail"] != "left a TODO for follow-up" {
		t.Errorf("issue detail = %v, want %q", issue["detail"], "left a TODO for follow-up")
	}
}

// TestExecState_TaskDone_DuplicateVerifyTokenWarning confirms a warning
// (not an error — task-done still succeeds) is surfaced when a task's
// verifyToken matches a sibling task's verifyToken already recorded in the
// same wave, a phantom-success smell (two tasks claiming the same evidence).
func TestExecState_TaskDone_DuplicateVerifyTokenWarning(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	// T1 completes first and records a verifyToken.
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T1",
		FilesChanged: `["src/a.go"]`,
		VerifyToken:  `"FooBar in src/a.go"`,
	}, clock); err != nil {
		t.Fatalf("task-done T1: %v", err)
	}

	// T2 reuses T1's exact verifyToken — should warn, not fail.
	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T2",
		FilesChanged: `["src/b.go"]`,
		VerifyToken:  `"FooBar in src/a.go"`,
	}, clock)
	if err != nil {
		t.Fatalf("task-done T2: %v", err)
	}
	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	found := false
	for _, w := range m.Warnings {
		if w == "verifyToken duplicates task T1 — possible phantom success" {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want entry for duplicate verifyToken against T1", m.Warnings)
	}

}

// TestExecState_TaskDone_DuplicateVerifyTokenDedup confirms that a sibling
// with multiple matching tokens produces only one warning per sibling, not
// one per token match.
func TestExecState_TaskDone_DuplicateVerifyTokenDedup(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	// T1 completes with two verify tokens.
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T1",
		FilesChanged: `["src/a.go"]`,
		VerifyToken:  `["tok-A","tok-B"]`,
	}, clock); err != nil {
		t.Fatalf("task-done T1: %v", err)
	}

	// T2 duplicates BOTH of T1's tokens — should produce exactly one warning.
	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T2",
		FilesChanged: `["src/b.go"]`,
		VerifyToken:  `["tok-A","tok-B"]`,
	}, clock)
	if err != nil {
		t.Fatalf("task-done T2: %v", err)
	}
	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	count := 0
	for _, w := range m.Warnings {
		if strings.Contains(w, "duplicates task T1") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected exactly 1 deduped warning for T1, got %d; warnings = %v", count, m.Warnings)
	}
}

// TestExecState_TaskDone_ResubmitNoSelfMatch confirms that re-submitting a
// task (upsert) with the same verifyToken it already recorded does not
// self-match and produce a spurious duplicate warning, since at
// resubmission time it is the only task holding that token.
func TestExecState_TaskDone_ResubmitNoSelfMatch(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T1",
		FilesChanged: `["src/a.go"]`,
		VerifyToken:  `"FooBar in src/a.go"`,
	}, clock); err != nil {
		t.Fatalf("task-done T1: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T1",
		FilesChanged: `["src/a.go"]`,
		VerifyToken:  `"FooBar in src/a.go"`,
	}, clock)
	if err != nil {
		t.Fatalf("task-done T1 resubmit: %v", err)
	}
	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	for _, w := range m.Warnings {
		if strings.Contains(w, "possible phantom success") {
			t.Errorf("Warnings = %v, want no self-match warning on upsert", m.Warnings)
		}
	}
}

// TestExecState_TaskDone_EmptyFilesChangedWarning confirms a warning is
// surfaced when a non-FAILED task-done reports no filesChanged — a smell
// for a task that did nothing observable — and that the warning is absent
// once filesChanged is populated.
func TestExecState_TaskDone_EmptyFilesChangedWarning(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
		TaskID: "T1",
	}, clock)
	if err != nil {
		t.Fatalf("task-done: %v", err)
	}
	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	found := false
	for _, w := range m.Warnings {
		if w == "no files reported changed — verify task produced real output" {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want empty-filesChanged warning", m.Warnings)
	}

	// With filesChanged populated, the warning must not appear.
	result, err = executeState(root, root, ExecuteStateIn{
		Action:       "task-done",
		Branch:       "feat/test",
		Wave:         intPtr(1),
		TaskID:       "T2",
		FilesChanged: `["src/a.go"]`,
	}, clock)
	if err != nil {
		t.Fatalf("task-done T2: %v", err)
	}
	m, ok = result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	for _, w := range m.Warnings {
		if strings.Contains(w, "no files reported changed") {
			t.Errorf("Warnings = %v, want no empty-filesChanged warning when filesChanged is populated", m.Warnings)
		}
	}
}

// TestExecState_TaskDone_UnknownTaskID confirms a taskId outside a non-empty
// plannedTaskIds is still recorded but flagged with a warning, and that
// normalized matches (1 vs T1) and plan-less runs stay silent.
func TestExecState_TaskDone_UnknownTaskID(t *testing.T) {
	withPlan := func(extra map[string]any) map[string]any {
		d := map[string]any{
			"waves":   []any{map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}}},
			"context": map[string]any{},
		}
		for k, v := range extra {
			d[k] = v
		}
		return d
	}

	tests := []struct {
		name     string
		data     map[string]any
		taskID   string
		wantWarn bool
	}{
		{"planned id, same form", withPlan(map[string]any{"plannedTaskIds": []any{"T1", "T2"}}), "T1", false},
		{"planned id, prefix only on the plan side", withPlan(map[string]any{"plannedTaskIds": []any{"T1", "T2"}}), "2", false},
		{"planned id, prefix only on the task side", withPlan(map[string]any{"plannedTaskIds": []any{"1", "2"}}), "T2", false},
		{"unknown id", withPlan(map[string]any{"plannedTaskIds": []any{"1", "2"}}), "T9", true},
		{"unknown id, plan only under context", withPlan(map[string]any{"context": map[string]any{"plannedTaskIds": []any{"1", "2"}}}), "T9", true},
		{"no plannedTaskIds key", withPlan(nil), "T9", false},
		{"empty plannedTaskIds", withPlan(map[string]any{"plannedTaskIds": []any{}}), "T9", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			createExecState(t, root, "feat/test", tt.data)

			result, err := executeState(root, root, ExecuteStateIn{
				Action:       "task-done",
				Branch:       "feat/test",
				Wave:         intPtr(1),
				TaskID:       tt.taskID,
				FilesChanged: `["src/a.go"]`,
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("task-done: %v", err)
			}
			m, ok := result.(ExecTaskNarrationOut)
			if !ok {
				t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
			}
			if tt.wantWarn {
				assertWarning(t, m.Warnings, fmt.Sprintf("taskId %q is not in plannedTaskIds", tt.taskID))
			} else {
				assertNoWarning(t, m.Warnings, "not in plannedTaskIds")
			}

			waves, _ := readExecState(t, root, "feat/test")["waves"].([]any)
			if len(waves) != 1 {
				t.Fatalf("waves = %v, want 1 wave", waves)
			}
			tasks, _ := waves[0].(map[string]any)["tasks"].([]any)
			if len(tasks) != 1 {
				t.Fatalf("tasks = %v, want the task recorded even when its id is unknown", tasks)
			}
			if id, _ := tasks[0].(map[string]any)["id"].(string); id != tt.taskID {
				t.Errorf("recorded task id = %q, want %q", id, tt.taskID)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// task-fail
// ---------------------------------------------------------------------------

func TestExecState_TaskFail(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "task-fail",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TaskID:    "T1",
		ErrorText: "compilation error",
	}, clock)
	if err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	tasks := w["tasks"].([]any)
	task := tasks[0].(map[string]any)
	if task["status"] != "failed" {
		t.Errorf("task status = %v, want failed", task["status"])
	}
	if data["failedTask"] != "T1" {
		t.Errorf("failedTask = %v, want T1", data["failedTask"])
	}
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
	issue, _ := issues[0].(map[string]any)
	if issue["taskId"] != "T1" || issue["severity"] != "error" || issue["category"] != "task-fail" {
		t.Errorf("issue = %v, want taskId=T1 severity=error category=task-fail", issue)
	}
	if issue["detail"] != "compilation error" {
		t.Errorf("issue detail = %v, want %q", issue["detail"], "compilation error")
	}
}

func TestExecState_TaskFail_SkippedDependency(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:     "task-fail",
		Branch:     "feat/test",
		Wave:       intPtr(1),
		TaskID:     "T1",
		SkippedDep: true,
	}, clock)
	if err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	w := data["waves"].([]any)[0].(map[string]any)
	tasks := w["tasks"].([]any)
	task := tasks[0].(map[string]any)
	if task["status"] != "skipped-dependency" {
		t.Errorf("task status = %v, want skipped-dependency", task["status"])
	}
	// A skipped-dependency task-fail is a consequence of a prior real
	// failure, not the root cause — it must not populate failedTask.
	if _, has := data["failedTask"]; has {
		t.Errorf("failedTask unexpectedly set by a skipped-dependency task-fail: %v", data["failedTask"])
	}
	issues, _ := data["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want 1 entry", issues)
	}
	issue, _ := issues[0].(map[string]any)
	if issue["severity"] != "error" || issue["category"] != "task-fail" {
		t.Errorf("issue = %v, want severity=error category=task-fail", issue)
	}
}

// TestExecState_TaskFail_SkippedDependencyDoesNotOverwriteFailedTask ensures
// that once a real failure has set failedTask, a later skipped-dependency
// task-fail (a downstream consequence, not a new root cause) leaves it
// pointing at the original failing task.
func TestExecState_TaskFail_SkippedDependencyDoesNotOverwriteFailedTask(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "task-fail",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TaskID:    "T4",
		ErrorText: "root cause",
	}, clock); err != nil {
		t.Fatalf("task-fail T4: %v", err)
	}
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:     "task-fail",
		Branch:     "feat/test",
		Wave:       intPtr(1),
		TaskID:     "T5",
		SkippedDep: true,
	}, clock); err != nil {
		t.Fatalf("task-fail T5: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	if data["failedTask"] != "T4" {
		t.Errorf("failedTask = %v, want T4 (root cause, not the skipped dependent)", data["failedTask"])
	}
	issues, _ := data["issues"].([]any)
	if len(issues) != 2 {
		t.Fatalf("issues = %v, want 2 entries", issues)
	}
}

// ---------------------------------------------------------------------------
// task-context
// ---------------------------------------------------------------------------

func TestExecState_TaskContext_HappyPath(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"quality":   "balanced",
		"waves":     []any{},
		"context": map[string]any{
			"planSummary":             "Build the widget API.",
			"filesAdded":              []any{"internal/widget/widget.go"},
			"filesModified":           []any{"internal/widget/registry.go"},
			"interfacesCreated":       []any{"Widget in internal/widget/widget.go"},
			"decisionsFromPriorWaves": []any{"Task 3: widgets are immutable."},
		},
	})

	// wave-start writes the fact sheets task-context will read back.
	// Two tasks so we can verify sibling awareness.
	tasksJSON := `[{"id":"1","name":"Build widget","description":"desc","contract":"WidgetNew() *Widget","acceptanceCriteria":["compiles"],"files":["internal/widget/widget.go"]},{"id":"2","name":"Add registry","description":"desc2","contract":"Register()","acceptanceCriteria":["tests pass"],"files":["internal/widget/registry.go","internal/widget/index.go"]}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}

	out, ok := result.(TaskContextOut)
	if !ok {
		t.Fatalf("result = %T, want TaskContextOut", result)
	}
	if out.TaskID != "1" {
		t.Errorf("TaskID = %q, want %q", out.TaskID, "1")
	}
	if out.RunID != "run-1" {
		t.Errorf("RunID = %q, want %q", out.RunID, "run-1")
	}
	for _, want := range []string{"# Task 1: Build widget", "## Contract", "WidgetNew() *Widget", "## Acceptance Criteria", "- compiles"} {
		if !strings.Contains(out.FactSheet, want) {
			t.Errorf("FactSheet missing %q; got:\n%s", want, out.FactSheet)
		}
	}
	for _, want := range []string{"Build the widget API.", "internal/widget/widget.go", "internal/widget/registry.go", "Widget in internal/widget/widget.go", "widgets are immutable"} {
		if !strings.Contains(out.PriorWaves, want) {
			t.Errorf("PriorWaves missing %q; got:\n%s", want, out.PriorWaves)
		}
	}
	if !strings.Contains(out.Verify, "task 1") {
		t.Errorf("Verify = %q, want it to name task 1", out.Verify)
	}
	if !strings.Contains(out.Verify, "VERIFY:") {
		t.Errorf("Verify = %q, want it to mention the VERIFY: canary", out.Verify)
	}
	if !strings.Contains(out.ReportBack, "wave-progress") || !strings.Contains(out.ReportBack, "task-done") {
		t.Errorf("ReportBack = %q, want wave-progress and task-done mentioned", out.ReportBack)
	}
	if !strings.Contains(out.ReportBack, `"1"`) {
		t.Errorf("ReportBack = %q, want the taskId interpolated", out.ReportBack)
	}
	if !strings.Contains(out.ReportBack, `"run-1"`) {
		t.Errorf("ReportBack = %q, want the real runId interpolated", out.ReportBack)
	}
	if strings.Contains(out.ReportBack, "<RUN_ID>") {
		t.Errorf("ReportBack = %q, want no literal <RUN_ID> placeholder", out.ReportBack)
	}
	if out.Truncated {
		t.Error("Truncated = true, want false for a small fact sheet")
	}

	// New fields: wave, quality, siblings, executionRules.
	if out.Wave != 1 {
		t.Errorf("Wave = %d, want 1", out.Wave)
	}
	if out.Quality != "balanced" {
		t.Errorf("Quality = %q, want %q", out.Quality, "balanced")
	}

	// Siblings should contain task 2 but not task 1 (self excluded).
	if len(out.Siblings) != 1 {
		t.Fatalf("len(Siblings) = %d, want 1", len(out.Siblings))
	}
	sib := out.Siblings[0]
	if sib.ID != "2" {
		t.Errorf("Siblings[0].ID = %q, want %q", sib.ID, "2")
	}
	if sib.Name != "Add registry" {
		t.Errorf("Siblings[0].Name = %q, want %q", sib.Name, "Add registry")
	}
	if len(sib.Files) != 2 || sib.Files[0] != "internal/widget/registry.go" {
		t.Errorf("Siblings[0].Files = %v, want [internal/widget/registry.go internal/widget/index.go]", sib.Files)
	}
	if out.SiblingsUnknown {
		t.Error("SiblingsUnknown = true, want false when wave-start recorded a planned task list")
	}

	// ExecutionRules
	if out.ExecutionRules == nil {
		t.Fatal("ExecutionRules is nil")
	}
	if len(out.ExecutionRules.FileScope) != 1 || out.ExecutionRules.FileScope[0] != "internal/widget/widget.go" {
		t.Errorf("ExecutionRules.FileScope = %v, want [internal/widget/widget.go]", out.ExecutionRules.FileScope)
	}
	if out.ExecutionRules.VerifyMethod == "" {
		t.Error("ExecutionRules.VerifyMethod is empty")
	}
	if len(out.ExecutionRules.HeartbeatPhases) != 5 {
		t.Errorf("len(HeartbeatPhases) = %d, want 5", len(out.ExecutionRules.HeartbeatPhases))
	}
	if out.ExecutionRules.ReportFormat == "" {
		t.Error("ExecutionRules.ReportFormat is empty")
	}
}

func TestExecState_TaskContext_NormalizesTaskID(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	tasksJSON := `[{"id":"7","name":"Task seven","description":"desc"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	// "T7" (plan-style ID) must resolve to the same fact sheet as "7".
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
		TaskID: "T7",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if !strings.Contains(out.FactSheet, "Task seven") {
		t.Errorf("FactSheet = %q, want it to contain the task-7 fact sheet content", out.FactSheet)
	}
}

func TestExecState_TaskContext_MissingTaskID(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing taskId")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

func TestExecState_TaskContext_UnknownTaskID_ListsValidIDs(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"First","description":"d1"},{"id":"2","name":"Second","description":"d2"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
		TaskID: "99",
	}, clock)
	if err == nil {
		t.Fatal("expected error for unknown taskId")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if !strings.Contains(de.Msg, "1") || !strings.Contains(de.Msg, "2") {
		t.Errorf("error message = %q, want it to list valid IDs 1 and 2", de.Msg)
	}
}

func TestExecState_TaskContext_UnknownRun_NoFactSheetsYet(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "never-started",
		TaskID: "1",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error when the run has no fact sheets")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if !strings.Contains(de.Msg, "no fact sheets yet") {
		t.Errorf("error message = %q, want it to say no fact sheets yet", de.Msg)
	}
}

func TestExecState_TaskContext_MissingState(t *testing.T) {
	root := t.TempDir()
	_, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/no-such-branch",
		RunID:  "run-1",
		TaskID: "1",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error when no execute state exists for the branch")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError, got %T", err)
	}
}

func TestExecState_TaskContext_Truncation(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	// A huge acceptance-criteria list pushes the rendered fact sheet past
	// the 1 MiB cap.
	var criteria []string
	for i := 0; i < 40000; i++ {
		criteria = append(criteria, fmt.Sprintf(`"criterion number %d, padded so this fact sheet blows past the one mebibyte cap"`, i))
	}
	tasksJSON := fmt.Sprintf(`[{"id":"1","name":"Huge task","description":"desc","acceptanceCriteria":[%s]}]`, strings.Join(criteria, ","))
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if !out.Truncated {
		t.Fatal("Truncated = false, want true for an oversize fact sheet")
	}
	if len(out.FactSheet) > execTaskContextMaxBytes+len(execTaskContextTruncationNote) {
		t.Errorf("FactSheet length = %d, want <= cap + truncation note", len(out.FactSheet))
	}
	if !strings.HasSuffix(out.FactSheet, execTaskContextTruncationNote) {
		t.Error("FactSheet does not end with the truncation note")
	}
}

func TestExecState_TaskContext_TruncatesPriorWavesWhenItAloneOverflows(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	// A huge planSummary — not bounded by execSummarizePriorWaveCtx's
	// maxFiles/maxDecisions/maxInterfaces/maxTaskIds caps, which only bound
	// how many entries are kept, not each entry's length — can alone push
	// the serialized payload over the 1 MiB cap even though the fact sheet
	// itself stays tiny. The cap must catch this case too, not just an
	// oversize FactSheet.
	hugePlanSummary := strings.Repeat("x", 2<<20) // 2 MiB, alone over cap
	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{},
		"context": map[string]any{
			"planSummary": hugePlanSummary,
		},
	})

	tasksJSON := `[{"id":"1","name":"Tiny task","description":"desc"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-1",
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if !out.Truncated {
		t.Fatal("Truncated = false, want true for an oversize planSummary")
	}
	if !strings.HasSuffix(out.PriorWaves, execTaskContextTruncationNote) {
		t.Error("PriorWaves does not end with the truncation note")
	}
	if strings.Contains(out.FactSheet, execTaskContextTruncationNote) {
		t.Error("FactSheet was truncated, but it was never the oversize field here")
	}
	if !strings.Contains(out.FactSheet, "Tiny task") {
		t.Error("FactSheet should be intact and contain the tiny task's name")
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if len(raw) > execTaskContextMaxBytes+len(execTaskContextTruncationNote)*2 {
		t.Errorf("serialized payload length = %d, want roughly <= cap", len(raw))
	}
}

func TestExecState_WaveStart_PersistsPlannedList(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
	})

	tasksJSON := `[{"id":"10","name":"Alpha","description":"d1","files":["a.go"]},{"id":"20","name":"Beta","description":"d2","files":["b.go","c.go"]}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-planned",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	// Read the state back and inspect waves[0].planned.
	st, err := state.Find(root, "execute", "feat/test")
	if err != nil {
		t.Fatalf("state.Find: %v", err)
	}
	waves := st.Data["waves"].([]any)
	w := waves[0].(map[string]any)
	planned, ok := w["planned"].([]any)
	if !ok {
		t.Fatal("wave missing planned list")
	}
	if len(planned) != 2 {
		t.Fatalf("len(planned) = %d, want 2", len(planned))
	}
	first := planned[0].(map[string]any)
	if first["id"] != "10" || first["name"] != "Alpha" {
		t.Errorf("planned[0] = %v, want id=10 name=Alpha", first)
	}
}

func TestExecState_TaskContext_SiblingsExcludeSelf(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"quality":   "full",
		"waves":     []any{},
	})

	tasksJSON := `[{"id":"A","name":"Task A","description":"d1","files":["a.go"]},{"id":"B","name":"Task B","description":"d2","files":["b.go"]}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-sib",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	// Request task-context for task A — siblings should contain only B.
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-sib",
		TaskID: "A",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if out.Wave != 1 {
		t.Errorf("Wave = %d, want 1", out.Wave)
	}
	if out.Quality != "full" {
		t.Errorf("Quality = %q, want %q", out.Quality, "full")
	}
	if len(out.Siblings) != 1 {
		t.Fatalf("len(Siblings) = %d, want 1", len(out.Siblings))
	}
	if out.Siblings[0].ID != "B" {
		t.Errorf("Siblings[0].ID = %q, want %q", out.Siblings[0].ID, "B")
	}
	// ExecutionRules.FileScope should be task A's files
	if out.ExecutionRules == nil {
		t.Fatal("ExecutionRules is nil")
	}
	if len(out.ExecutionRules.FileScope) != 1 || out.ExecutionRules.FileScope[0] != "a.go" {
		t.Errorf("FileScope = %v, want [a.go]", out.ExecutionRules.FileScope)
	}
	if out.SiblingsUnknown {
		t.Error("SiblingsUnknown = true, want false when wave-start recorded a planned task list")
	}
}

// TestExecState_TaskContext_SiblingsUnknownWhenNoPlannedList covers
// execute-drift-2026-09-13T12:31:27Z-2: a wave-start call that received no
// tasksJson (or one where every entry was dropped) never records a
// "planned" list on the wave. task-context must flag SiblingsUnknown so
// callers don't mistake an empty Siblings slice for "no other tasks in this
// wave" when it actually means "sibling data was never captured".
func TestExecState_TaskContext_SiblingsUnknownWhenNoPlannedList(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"quality":   "balanced",
		"waves":     []any{},
	})

	// wave-start with no tasksJson: creates the wave entry but never sets
	// "planned" (see execute_state.go's `if in.TasksJSON != "" { ... }` guard).
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(1),
		RunID:  "run-unk",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	// Fact sheet written directly, bypassing wave-start's tasksJson path, so
	// task-context has something to read back.
	if _, err := wave.WriteFactsheet(root, "run-unk", wave.Factsheet{
		ID:   "1",
		Name: "Task One",
	}); err != nil {
		t.Fatalf("WriteFactsheet: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-unk",
		TaskID: "1",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if !out.SiblingsUnknown {
		t.Error("SiblingsUnknown = false, want true when the wave has no planned task list")
	}
	if len(out.Siblings) != 0 {
		t.Errorf("Siblings = %v, want empty", out.Siblings)
	}
}

func TestExecState_TaskContext_WaveFromExecCurrentWaveNum(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
	})

	tasksJSON := `[{"id":"1","name":"Solo task","description":"desc","files":["x.go"]}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(3),
		TasksJSON: tasksJSON,
		RunID:     "run-wavenum",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	// Do NOT pass Wave — task-context should derive it via execCurrentWaveNum.
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		RunID:  "run-wavenum",
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if out.Wave != 3 {
		t.Errorf("Wave = %d, want 3 (derived from in_progress wave)", out.Wave)
	}
	// Solo task — no siblings
	if len(out.Siblings) != 0 {
		t.Errorf("len(Siblings) = %d, want 0 for a single-task wave", len(out.Siblings))
	}
}

func TestExecState_TaskContext_RunIDFallsBackToDerivedID(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	// No explicit RunID passed to either call: both wave-start and
	// task-context must independently derive the same runID from
	// data["startedAt"] via execDeriveRunID, so task-context can find the
	// fact sheet wave-start actually wrote.
	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"Derived run task","description":"desc"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		Wave:   intPtr(1),
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out := result.(TaskContextOut)
	if !strings.Contains(out.FactSheet, "Derived run task") {
		t.Errorf("FactSheet = %q, want it to contain the fact sheet written under the derived runID", out.FactSheet)
	}
}

func TestExecState_TaskContext_DerivesWaveNumFromStateWhenWaveNil(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	// No top-level startedAt: execDeriveRunID falls back to "wave-<N>", so
	// the derived runID directly reflects whatever waveNum is computed.
	// This makes the test discriminating: before the fix, task-context
	// hardcodes waveNum=0 when in.Wave is nil, deriving "wave-0" and
	// failing to find the fact sheet wave-start wrote under "wave-2".
	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"Wave two task","description":"desc"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(2),
		TasksJSON: tasksJSON,
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context",
		Branch: "feat/test",
		TaskID: "1",
	}, clock)
	if err != nil {
		t.Fatalf("task-context: %v", err)
	}
	out, ok := result.(TaskContextOut)
	if !ok {
		t.Fatalf("result = %T, want TaskContextOut", result)
	}
	if out.RunID != "wave-2" {
		t.Errorf("RunID = %q, want %q (derived from the in-progress wave 2 recorded in state)", out.RunID, "wave-2")
	}
	if !strings.Contains(out.FactSheet, "Wave two task") {
		t.Errorf("FactSheet = %q, want it to contain the fact sheet written under the derived wave-2 runID", out.FactSheet)
	}
	if !strings.Contains(out.ReportBack, `"wave-2"`) {
		t.Errorf("ReportBack = %q, want the derived runId interpolated", out.ReportBack)
	}
	if strings.Contains(out.ReportBack, "<RUN_ID>") {
		t.Errorf("ReportBack = %q, want no literal <RUN_ID> placeholder", out.ReportBack)
	}
}

// ---------------------------------------------------------------------------
// context
// ---------------------------------------------------------------------------

func TestExecState_Context(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{},
		"context": map[string]any{
			"filesAdded": []any{"old.go"},
		},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "context",
		Branch: "feat/test",
		Data:   `{"filesAdded":["new.go"],"planSummary":"Updated plan"}`,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("context: %v", err)
	}

	data := readExecState(t, root, "feat/test")
	ctx := data["context"].(map[string]any)

	// Arrays concatenated (deep merge).
	fa := ctx["filesAdded"].([]any)
	if len(fa) != 2 {
		t.Errorf("expected 2 filesAdded, got %d", len(fa))
	}

	// planSummary overwritten.
	if ctx["planSummary"] != "Updated plan" {
		t.Errorf("planSummary = %v, want Updated plan", ctx["planSummary"])
	}
}

func TestExecState_Context_UnknownKey(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "context",
		Branch: "feat/test",
		Data:   `{"unknownKey":["value"]}`,
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for unknown context key")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// read
// ---------------------------------------------------------------------------

func TestExecState_Read(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"quality": "thorough",
		"waves":   []any{},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		t.Fatal("expected map result")
	}
	if m["quality"] != "thorough" {
		t.Errorf("quality = %v, want thorough", m["quality"])
	}
	style, ok := m["style"].(ChatStyle)
	if !ok {
		t.Fatalf("style = %#v, want ChatStyle", m["style"])
	}
	if style.Audience != "functional" {
		t.Errorf("style.audience = %q, want functional", style.Audience)
	}

	// read is a shallow copy: the state file on disk must not gain a
	// "style" key.
	onDisk := readExecState(t, root, "feat/test")
	if _, ok := onDisk["style"]; ok {
		t.Error(`state file on disk has a "style" key, want it absent (read must not mutate state)`)
	}
}

func TestExecState_Read_Missing(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing state")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// cleanup
// ---------------------------------------------------------------------------

// TestExecState_Cleanup_NoStartedAt_StampsTerminalWithoutTouchingDirs covers
// the no-startedAt branch of the AC: the state file must be preserved and
// stamped runStatus:"completed"/runCompletedAt, remain findable via
// state.Find, and no per-run/ledger directory cleanup may happen at all
// (runDirCleaned/ledgerDirCleaned both false) since there's no startedAt to
// derive a runID from.
func TestExecState_Cleanup_NoStartedAt_StampsTerminalWithoutTouchingDirs(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
		"issues":  []any{map[string]any{"severity": "warning", "category": "x", "summary": "y", "timestamp": "2025-06-15T12:00:00Z"}},
	})

	out, err := executeState(root, root, ExecuteStateIn{
		Action: "cleanup",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}

	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", out)
	}
	if m["runStatus"] != "completed" {
		t.Errorf("runStatus = %v, want %q", m["runStatus"], "completed")
	}
	if m["runCompletedAt"] != testNow.UTC().Format(time.RFC3339) {
		t.Errorf("runCompletedAt = %v, want %q", m["runCompletedAt"], testNow.UTC().Format(time.RFC3339))
	}
	if m["runDirCleaned"] != false || m["ledgerDirCleaned"] != false {
		t.Errorf("runDirCleaned/ledgerDirCleaned = %v/%v, want false/false (no startedAt)", m["runDirCleaned"], m["ledgerDirCleaned"])
	}

	// State file must still exist (not deleted) and carry the stamp.
	st, findErr := state.Find(root, "execute", "feat/test")
	if findErr != nil {
		t.Fatalf("find state after cleanup: %v", findErr)
	}
	if st == nil {
		t.Fatal("state file should be preserved (findable) after cleanup, not deleted")
	}
	if st.Data["runStatus"] != "completed" {
		t.Errorf("persisted runStatus = %v, want %q", st.Data["runStatus"], "completed")
	}
	if st.Data["runCompletedAt"] != testNow.UTC().Format(time.RFC3339) {
		t.Errorf("persisted runCompletedAt = %v, want %q", st.Data["runCompletedAt"], testNow.UTC().Format(time.RFC3339))
	}
	// Task 17's issues[] must survive the stamp-and-write untouched.
	issues, _ := st.Data["issues"].([]any)
	if len(issues) != 1 {
		t.Errorf("issues = %#v, want 1 pre-existing entry preserved", st.Data["issues"])
	}

	// Task 18: cleanup response carries a grouped issueSummary derived from
	// issues[]. Warning-only issues never set hardenSuggestion.
	is, ok := m["issueSummary"].(*IssueSummary)
	if !ok {
		t.Fatalf("issueSummary = %#v (%T), want *IssueSummary", m["issueSummary"], m["issueSummary"])
	}
	if is.Total != 1 {
		t.Errorf("issueSummary.Total = %d, want 1", is.Total)
	}
	if is.ByCategory["x"] != 1 {
		t.Errorf("issueSummary.ByCategory = %#v, want {x:1}", is.ByCategory)
	}
	if is.HardenSuggestion != "" {
		t.Errorf("issueSummary.HardenSuggestion = %q, want empty (no error-severity issue)", is.HardenSuggestion)
	}
	if is.Display == "" {
		t.Error("issueSummary.Display should be non-empty when issues are present")
	}
}

// TestExecState_Cleanup_IssueSummary_ErrorSetsHardenSuggestion proves the
// completion action's issueSummary includes a hardenSuggestion synthesized
// from error-severity issue summaries, and that it renders the same items
// through pipeline.IssueSummaryBlock as Display.
func TestExecState_Cleanup_IssueSummary_ErrorSetsHardenSuggestion(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
		"issues": []any{
			map[string]any{"wave": 2, "taskId": "T4", "severity": "error", "category": "task-fail", "summary": "build failed", "timestamp": "2025-06-15T12:00:00Z"},
			map[string]any{"severity": "warning", "category": "done-with-concerns", "summary": "flaky test", "timestamp": "2025-06-15T12:05:00Z"},
		},
	})

	out, err := executeState(root, root, ExecuteStateIn{
		Action: "cleanup",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	m := out.(map[string]any)

	is, ok := m["issueSummary"].(*IssueSummary)
	if !ok {
		t.Fatalf("issueSummary = %#v (%T), want *IssueSummary", m["issueSummary"], m["issueSummary"])
	}
	if is.Total != 2 {
		t.Errorf("issueSummary.Total = %d, want 2", is.Total)
	}
	if is.ByCategory["task-fail"] != 1 || is.ByCategory["done-with-concerns"] != 1 {
		t.Errorf("issueSummary.ByCategory = %#v, want {task-fail:1, done-with-concerns:1}", is.ByCategory)
	}
	if len(is.Items) != 2 || is.Items[0].TaskID != "T4" || is.Items[0].Wave != 2 {
		t.Errorf("issueSummary.Items = %#v, want first item {wave:2, taskId:T4, ...}", is.Items)
	}
	wantSuggestion := "Run /harden --failure-text 'build failed' to strengthen guardrails."
	if is.HardenSuggestion != wantSuggestion {
		t.Errorf("issueSummary.HardenSuggestion = %q, want %q", is.HardenSuggestion, wantSuggestion)
	}
	if !strings.Contains(is.Display, "[error] build failed") {
		t.Errorf("issueSummary.Display = %q, want it to contain the error item", is.Display)
	}
}

func TestExecState_Cleanup_Missing(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	out, err := executeState(root, root, ExecuteStateIn{
		Action: "cleanup",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatal("cleanup of missing state should succeed")
	}
	m, ok := out.(map[string]any)
	if !ok || len(m) != 0 {
		t.Errorf("output = %#v, want an empty map (nothing to clean up)", out)
	}
}

// TestExecState_Cleanup_WithStartedAt_RemovesRunAndLedgerDirsOnly proves the
// AC's positive directory-cleanup path: when startedAt is present, cleanup
// derives the runID (execNonDigitTRE-stripped, same as execDeriveRunID and
// execReapRunDirectories' live-run detection) and removes exactly that run's
// working directory and ledger directory — leaving an unrelated sibling
// run's directories untouched.
func TestExecState_Cleanup_WithStartedAt_RemovesRunAndLedgerDirsOnly(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)

	startedAt := "2025-06-01T00:00:00Z"
	runID := execNonDigitTRE.ReplaceAllString(startedAt, "") // "20250601T000000"
	otherRunID := "20250501T000000"

	createExecState(t, root, "feat/test", map[string]any{
		"waves":     []any{},
		"context":   map[string]any{},
		"startedAt": startedAt,
	})

	runDir := filepath.Join(stateDir, runID)
	ldgDir := ledgerDir(root, runID)
	otherRunDir := filepath.Join(stateDir, otherRunID)
	otherLedgerDir := ledgerDir(root, otherRunID)
	for _, d := range []string{runDir, ldgDir, otherRunDir, otherLedgerDir} {
		mkRunDir(t, d, testNow)
	}

	out, err := executeState(root, root, ExecuteStateIn{
		Action: "cleanup",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	m := out.(map[string]any)
	if m["runDirCleaned"] != true || m["ledgerDirCleaned"] != true {
		t.Errorf("runDirCleaned/ledgerDirCleaned = %v/%v, want true/true", m["runDirCleaned"], m["ledgerDirCleaned"])
	}

	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Errorf("run dir %s should have been removed: %v", runDir, err)
	}
	if _, err := os.Stat(ldgDir); !os.IsNotExist(err) {
		t.Errorf("ledger dir %s should have been removed: %v", ldgDir, err)
	}
	if _, err := os.Stat(otherRunDir); err != nil {
		t.Errorf("unrelated sibling run dir %s should NOT have been removed: %v", otherRunDir, err)
	}
	if _, err := os.Stat(otherLedgerDir); err != nil {
		t.Errorf("unrelated sibling ledger dir %s should NOT have been removed: %v", otherLedgerDir, err)
	}

	// State file must still be findable and stamped.
	st, findErr := state.Find(root, "execute", "feat/test")
	if findErr != nil || st == nil {
		t.Fatalf("state file should be preserved and findable after cleanup, findErr=%v st=%v", findErr, st)
	}
	if st.Data["runStatus"] != "completed" {
		t.Errorf("persisted runStatus = %v, want completed", st.Data["runStatus"])
	}

	// No issues[] seeded — issueSummary must be entirely absent, not a "0
	// issues" no-op value.
	if _, present := m["issueSummary"]; present {
		t.Errorf("issueSummary = %#v, want key absent when issues[] is empty", m["issueSummary"])
	}
}

// TestExecState_Cleanup_EmptyRunID_NeverRemoveAllsExecutionDir is the
// CRITICAL SAFETY test: filepath.Join(root, DataDir, RunsSubdir, "")
// resolves to the runs directory ITSELF (a trailing empty Join segment
// is a no-op), so if cleanup ever called os.RemoveAll with an empty/derived
// -empty runID it would wipe every run's data at once, not just one. This
// test proves that never happens, both when startedAt is entirely absent and
// when startedAt is present but strips to an empty runID.
func TestExecState_Cleanup_EmptyRunID_NeverRemoveAllsExecutionDir(t *testing.T) {
	cases := []struct {
		name string
		data map[string]any
	}{
		{
			name: "no startedAt field at all",
			data: map[string]any{"waves": []any{}, "context": map[string]any{}},
		},
		{
			name: "startedAt present but strips to empty runID",
			data: map[string]any{"waves": []any{}, "context": map[string]any{}, "startedAt": "----"},
		},
		{
			name: "startedAt explicitly empty string",
			data: map[string]any{"waves": []any{}, "context": map[string]any{}, "startedAt": ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)

			createExecState(t, root, "feat/test", tc.data)

			// Sentinel 1: another run's directory under the execution dir.
			// If cleanup ever RemoveAll'd the execution dir itself (the bug
			// this test guards against), this sentinel would vanish along
			// with everything else under stateDir.
			sentinelDir := filepath.Join(stateDir, "20250101T000000")
			sentinelFile := filepath.Join(sentinelDir, "marker.json")
			mkRunDir(t, sentinelDir, testNow)
			if err := os.WriteFile(sentinelFile, []byte(`{"marker":true}`), 0o644); err != nil {
				t.Fatalf("write sentinel file: %v", err)
			}

			// Sentinel 2: pins the SECOND RemoveAll site (ledger dir). If a
			// future refactor moved ledger removal outside the runID != ""
			// guard, ledgerDir(root, "") resolves to stateDir/ledger itself
			// (same trailing-empty-Join hazard) and would wipe every run's
			// ledger. Sentinel 1 alone would not catch that — no ledger dir
			// exists in that fixture, so RemoveAll on a missing path is a
			// silent no-op and sentinel 1 stays untouched either way.
			ledgerSentinelDir := ledgerDir(root, "20250101T000000")
			ledgerSentinelFile := filepath.Join(ledgerSentinelDir, "marker.json")
			mkRunDir(t, ledgerSentinelDir, testNow)
			if err := os.WriteFile(ledgerSentinelFile, []byte(`{"marker":true}`), 0o644); err != nil {
				t.Fatalf("write ledger sentinel file: %v", err)
			}

			out, err := executeState(root, root, ExecuteStateIn{
				Action: "cleanup",
				Branch: "feat/test",
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("cleanup: %v", err)
			}
			m := out.(map[string]any)
			if m["runDirCleaned"] != false || m["ledgerDirCleaned"] != false {
				t.Errorf("runDirCleaned/ledgerDirCleaned = %v/%v, want false/false (no valid runID)", m["runDirCleaned"], m["ledgerDirCleaned"])
			}

			// The execution directory itself, and both sentinels inside it,
			// must be completely untouched.
			if _, err := os.Stat(sentinelFile); err != nil {
				t.Fatalf("sentinel file must survive cleanup with an empty runID, got: %v", err)
			}
			if _, err := os.Stat(ledgerSentinelFile); err != nil {
				t.Fatalf("ledger sentinel file must survive cleanup with an empty runID, got: %v", err)
			}
			if _, err := os.Stat(stateDir); err != nil {
				t.Fatalf("execution directory itself must survive cleanup with an empty runID, got: %v", err)
			}

			// State must still be stamped and findable.
			st, findErr := state.Find(root, "execute", "feat/test")
			if findErr != nil || st == nil {
				t.Fatalf("state file should be preserved and findable, findErr=%v st=%v", findErr, st)
			}
			if st.Data["runStatus"] != "completed" {
				t.Errorf("persisted runStatus = %v, want completed", st.Data["runStatus"])
			}
		})
	}
}

// ---------------------------------------------------------------------------
// summarize-prior-wave-context
// ---------------------------------------------------------------------------

func TestExecState_SummarizePriorWaveContext(t *testing.T) {
	root := t.TempDir()

	// Create lots of items to test caps.
	files := make([]any, 30)
	for i := range files {
		files[i] = "f" + string(rune('A'+i%26)) + ".go"
	}

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{},
		"context": map[string]any{
			"planSummary":   "Build API",
			"filesAdded":    files,
			"filesModified": []any{"mod1.go"},
		},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "summarize-prior-wave-context",
		Branch:   "feat/test",
		MaxFiles: 5,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}

	m := result.(map[string]any)
	if m["planSummary"] != "Build API" {
		t.Errorf("planSummary = %v, want Build API", m["planSummary"])
	}

	fa := m["filesAdded"].([]string)
	if len(fa) != 5 {
		t.Errorf("expected 5 filesAdded (capped), got %d", len(fa))
	}
}

// ---------------------------------------------------------------------------
// verify-completeness
// ---------------------------------------------------------------------------

func TestExecState_VerifyCompleteness_Complete(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": []any{"1", "2"},
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "completed",
				"tasks": []any{
					map[string]any{"id": "T1", "status": "completed"},
					map[string]any{"id": "T2", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness: %v", err)
	}

	m := result.(map[string]any)
	if m["ok"] != true {
		t.Error("expected ok=true")
	}
}

func TestExecState_VerifyCompleteness_Incomplete(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": []any{"1", "2", "3"},
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "completed",
				"tasks": []any{
					map[string]any{"id": "T1", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	// Snapshot state file bytes before the call.
	st, _ := state.Find(root, "execute", "feat/test")
	beforeBytes, _ := os.ReadFile(st.Path)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))

	if err == nil {
		t.Fatal("expected error for incomplete tasks")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Errorf("expected DataError (exit 65 parity), got %T", err)
	}

	// Verify state file unchanged (data-class AC).
	afterBytes, _ := os.ReadFile(st.Path)
	if string(beforeBytes) != string(afterBytes) {
		t.Error("state file should remain untouched on data-class failure")
	}
}

func TestExecState_VerifyCompleteness_NormalizeTaskID(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": []any{"1", "2"},
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "completed",
				"tasks": []any{
					// T-prefix stripped for matching.
					map[string]any{"id": "T1", "status": "completed"},
					map[string]any{"id": "t2", "status": "failed"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness with normalized IDs: %v", err)
	}

	m := result.(map[string]any)
	if m["ok"] != true {
		t.Error("expected ok=true after normalizing task IDs")
	}
}

// verifyCompletenessState seeds a run with the given plannedTaskIds and one
// wave holding the given id -> status task records.
func verifyCompletenessState(t *testing.T, root string, planned []any, recorded [][2]string) {
	t.Helper()
	tasks := []any{}
	for _, r := range recorded {
		tasks = append(tasks, map[string]any{"id": r[0], "status": r[1]})
	}
	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": planned,
		"waves":          []any{map[string]any{"number": 1, "status": "completed", "tasks": tasks}},
		"context":        map[string]any{},
	})
}

// TestExecState_VerifyCompleteness_IncompleteNamesUnknownIDs confirms the
// incomplete error keeps its original prefix, names recorded ids that are not
// in the plan (sorted, so the text is stable), and carries recovery text.
func TestExecState_VerifyCompleteness_IncompleteNamesUnknownIDs(t *testing.T) {
	tests := []struct {
		name         string
		recorded     [][2]string
		wantMsg      string
		wantSuggests []string
		notSuggests  []string
	}{
		{
			name:         "no unknown ids",
			recorded:     [][2]string{{"T1", "completed"}},
			wantMsg:      "incomplete: 2 of 3 planned tasks unaccounted (missingIds: 2, 3)",
			wantSuggests: []string{"task-done or task-fail", "verify-completeness"},
			notSuggests:  []string{"unknown ids"},
		},
		{
			name:         "unknown ids are sorted",
			recorded:     [][2]string{{"T1", "completed"}, {"T9", "completed"}, {"T10", "completed"}},
			wantMsg:      "incomplete: 2 of 3 planned tasks unaccounted (missingIds: 2, 3); unknown ids recorded: T10, T9",
			wantSuggests: []string{"(T10, T9)", "task-done again with the planned id"},
		},
		{
			name:         "failed task with unknown id",
			recorded:     [][2]string{{"T1", "completed"}, {"t7", "failed"}},
			wantMsg:      "incomplete: 2 of 3 planned tasks unaccounted (missingIds: 2, 3); unknown ids recorded: t7",
			wantSuggests: []string{"(t7)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			verifyCompletenessState(t, root, []any{"1", "2", "3"}, tt.recorded)

			_, err := executeState(root, root, ExecuteStateIn{
				Action: "verify-completeness",
				Branch: "feat/test",
			}, fixedClock(testNow))

			var de *mcpserver.DataError
			if !errors.As(err, &de) {
				t.Fatalf("err = %T (%v), want *mcpserver.DataError", err, err)
			}
			if de.Msg != tt.wantMsg {
				t.Errorf("Msg = %q, want %q", de.Msg, tt.wantMsg)
			}
			for _, s := range tt.wantSuggests {
				if !strings.Contains(de.Suggestion, s) {
					t.Errorf("Suggestion = %q, want it to contain %q", de.Suggestion, s)
				}
			}
			for _, s := range tt.notSuggests {
				if strings.Contains(de.Suggestion, s) {
					t.Errorf("Suggestion = %q, want it not to contain %q", de.Suggestion, s)
				}
			}
		})
	}
}

// TestExecState_VerifyCompleteness_UnknownIDDoesNotBlockSuccess pins the
// success path: a stray recorded id never fails a run whose plan is fully
// accounted for.
func TestExecState_VerifyCompleteness_UnknownIDDoesNotBlockSuccess(t *testing.T) {
	root := t.TempDir()
	verifyCompletenessState(t, root, []any{"1", "2"},
		[][2]string{{"T1", "completed"}, {"T2", "completed"}, {"T9", "completed"}})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness: %v", err)
	}
	m, ok := result.(map[string]any)
	if !ok || m["ok"] != true {
		t.Errorf("result = %v, want ok=true", result)
	}
}

// ---------------------------------------------------------------------------
// verify-completeness — block-cap-exhausted reconcile
// ---------------------------------------------------------------------------

// seedCompleteExecRun seeds an execute run for feat/test whose only planned
// task is completed, so verify-completeness takes its success branch. extra
// is merged into the state data (e.g. a recorded branch).
func seedCompleteExecRun(t *testing.T, root string, extra map[string]any) {
	t.Helper()
	data := map[string]any{
		"plannedTaskIds": []any{"1"},
		"waves": []any{map[string]any{
			"number": 1,
			"status": "completed",
			"tasks":  []any{map[string]any{"id": "T1", "status": "completed"}},
		}},
		"context": map[string]any{},
	}
	for k, v := range extra {
		data[k] = v
	}
	createExecState(t, root, "feat/test", data)
}

// verifyCompletenessOK runs verify-completeness and asserts the success map is
// exactly {ok, totalPlanned, totalAccounted, shipStepReconciled}. The
// ship-state write is never invisible: wantReconciled is the step it reset, or
// "(none)". DeepEqual also pins that no "warnings" key appears on a clean run.
func verifyCompletenessOK(t *testing.T, root string, in ExecuteStateIn, wantReconciled string) {
	t.Helper()
	result, err := executeState(root, root, in, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness: %v", err)
	}
	want := map[string]any{
		"ok": true, "totalPlanned": 1, "totalAccounted": 1,
		"shipStepReconciled": wantReconciled,
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %v, want %v", result, want)
	}
}

// verifyCompletenessWarned runs verify-completeness, asserts it still reports
// ok:true with nothing reconciled, and returns the single warning it carries.
// This is the contract for a ship state that could not be read or written: the
// execute run is complete, but the stale mark on disk must not be hidden.
func verifyCompletenessWarned(t *testing.T, root string, in ExecuteStateIn) string {
	t.Helper()
	result, err := executeState(root, root, in, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness: %v", err)
	}
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result = %T, want map", result)
	}
	if m["ok"] != true {
		t.Errorf("ok = %v, want true (a ship-state problem must not fail the verify)", m["ok"])
	}
	if m["shipStepReconciled"] != "(none)" {
		t.Errorf("shipStepReconciled = %v, want (none)", m["shipStepReconciled"])
	}
	warnings, _ := m["warnings"].([]string)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", m["warnings"])
	}
	return warnings[0]
}

// findShipStateForReconcile returns the ship state for feat/test, failing the
// test when none exists.
func findShipStateForReconcile(t *testing.T, root string) *state.State {
	t.Helper()
	st, err := state.Find(root, "ship", "feat/test")
	if err != nil || st == nil {
		t.Fatalf("find ship state: st=%v err=%v", st, err)
	}
	return st
}

// shipStepAt returns the ship state's i-th step as a map.
func shipStepAt(t *testing.T, st *state.State, i int) map[string]any {
	t.Helper()
	steps, _ := st.Data["steps"].([]any)
	if i >= len(steps) {
		t.Fatalf("ship state has %d steps, want index %d", len(steps), i)
	}
	s, ok := steps[i].(map[string]any)
	if !ok {
		t.Fatalf("ship step %d is %T, want map", i, steps[i])
	}
	return s
}

// TestExecState_VerifyCompleteness_ReconcilesBlockCapExhausted pins the wire
// value the stop hook writes ("block-cap-exhausted"): a step failed with it
// goes back to pending and loses its failedReason key on success.
func TestExecState_VerifyCompleteness_ReconcilesBlockCapExhausted(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": "block-cap-exhausted"},
		map[string]any{"name": "review", "status": "pending"},
	}})

	verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, "execute")

	st := findShipStateForReconcile(t, root)
	first := shipStepAt(t, st, 0)
	if first["status"] != "pending" {
		t.Errorf("status = %v, want pending", first["status"])
	}
	if _, has := first["failedReason"]; has {
		t.Errorf("failedReason still present: %v", first)
	}
	// The mark is not erased, only demoted: it is the stop hook's only record
	// that this run exhausted its continuation budget.
	if first["reconciledReason"] != "block-cap-exhausted" {
		t.Errorf("reconciledReason = %v, want block-cap-exhausted preserved", first["reconciledReason"])
	}
	if first["name"] != "execute" {
		t.Errorf("name = %v, want execute (other fields must survive)", first["name"])
	}
	if second := shipStepAt(t, st, 1); second["status"] != "pending" {
		t.Errorf("second step status = %v, want pending", second["status"])
	}
}

// TestExecState_VerifyCompleteness_ReconcileClearsOnlyBlockCap confirms a step
// failed for another reason survives alongside a cleared block-cap step:
// clearing it would hide a real failure.
func TestExecState_VerifyCompleteness_ReconcileClearsOnlyBlockCap(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
		map[string]any{"name": "review", "status": "failed", "failedReason": "review-rejected"},
	}})

	verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, "execute")

	st := findShipStateForReconcile(t, root)
	if got := shipStepAt(t, st, 0)["status"]; got != "pending" {
		t.Errorf("block-cap step status = %v, want pending", got)
	}
	other := shipStepAt(t, st, 1)
	if other["status"] != "failed" || other["failedReason"] != "review-rejected" {
		t.Errorf("other-reason step = %v, want failed/review-rejected untouched", other)
	}
}

// TestExecState_VerifyCompleteness_ReconcileOnlyTouchesExecuteStep pins that a
// block-cap mark on a step other than execute survives: execute finishing says
// nothing about whether review ran to completion.
func TestExecState_VerifyCompleteness_ReconcileOnlyTouchesExecuteStep(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
		map[string]any{"name": "review", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
	}})

	verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, "execute")

	st := findShipStateForReconcile(t, root)
	if got := shipStepAt(t, st, 0)["status"]; got != "pending" {
		t.Errorf("execute step status = %v, want pending", got)
	}
	review := shipStepAt(t, st, 1)
	if review["status"] != "failed" || review["failedReason"] != state.FailedReasonBlockCapExhausted {
		t.Errorf("review step = %v, want failed/block-cap-exhausted untouched", review)
	}
}

// TestExecState_VerifyCompleteness_ReconcileLeavesOtherFailureByteIdentical
// pins that a ship state with no block-cap step is not rewritten at all.
func TestExecState_VerifyCompleteness_ReconcileLeavesOtherFailureByteIdentical(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "completed"},
		map[string]any{"name": "review", "status": "failed", "failedReason": "review-rejected"},
	}})
	shipSt := findShipStateForReconcile(t, root)
	before, err := os.ReadFile(shipSt.Path)
	if err != nil {
		t.Fatalf("read ship state: %v", err)
	}

	verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, "(none)")

	after, err := os.ReadFile(shipSt.Path)
	if err != nil {
		t.Fatalf("re-read ship state: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("ship state changed:\nbefore: %s\nafter:  %s", before, after)
	}
}

// TestExecState_VerifyCompleteness_ReconcileNoShipState confirms a standalone
// execute run (no ship state) still verifies ok and creates no ship state.
func TestExecState_VerifyCompleteness_ReconcileNoShipState(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)

	verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, "(none)")

	if st, err := state.Find(root, "ship", "feat/test"); err != nil || st != nil {
		t.Errorf("ship state = %v (err %v), want none", st, err)
	}
}

// TestExecState_VerifyCompleteness_ReconcileBrokenShipState covers every
// broken ship state that must not fail the execute call: corrupt JSON, steps
// missing or of the wrong type, and an unreadable ship state file. A file that
// cannot be read at all is reported as a warning (the mark on disk is still
// unknown); a readable file with no usable steps[] is a quiet no-op.
func TestExecState_VerifyCompleteness_ReconcileBrokenShipState(t *testing.T) {
	const shipFile = "ship-feat-test-20250101T000000Z.json"
	tests := []struct {
		name     string
		contents string
		chmod    bool
		wantWarn bool
	}{
		{name: "corrupt json", contents: "{not json", wantWarn: true},
		{name: "steps missing", contents: `{"flags":{}}`},
		{name: "steps wrong type", contents: `{"steps":"oops"}`},
		{
			name:     "unreadable file",
			contents: `{"steps":[{"name":"execute","status":"failed","failedReason":"block-cap-exhausted"}]}`,
			chmod:    true,
			wantWarn: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			seedCompleteExecRun(t, root, nil)
			shipPath := filepath.Join(root, paths.DataDir, paths.RunsSubdir, shipFile)
			writeFile(t, shipPath, tt.contents)
			if tt.chmod {
				if err := os.Chmod(shipPath, 0); err != nil {
					t.Fatalf("chmod: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(shipPath, 0o644) })
				if _, err := os.ReadFile(shipPath); err == nil {
					t.Skip("file stays readable with mode 0 (running as root)")
				}
			}

			in := ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}
			if tt.wantWarn {
				warning := verifyCompletenessWarned(t, root, in)
				if !strings.Contains(warning, "feat/test") || !strings.Contains(warning, "verify-completeness again") {
					t.Errorf("warning = %q, want it to name the branch and the retry", warning)
				}
			} else {
				verifyCompletenessOK(t, root, in, "(none)")
			}

			if tt.chmod {
				if err := os.Chmod(shipPath, 0o644); err != nil {
					t.Fatalf("chmod back: %v", err)
				}
			}
			got, err := os.ReadFile(shipPath)
			if err != nil {
				t.Fatalf("read ship state: %v", err)
			}
			if string(got) != tt.contents {
				t.Errorf("ship state rewritten: %q, want %q", got, tt.contents)
			}
		})
	}
}

// TestExecState_VerifyCompleteness_ReconcileWriteErrorIsWarned makes the ship
// state write fail (read-only runs dir) and confirms verify-completeness still
// returns ok while naming the failure: the stale mark stays on disk, so a
// later /ship --resume would act on it, and the caller must be told.
func TestExecState_VerifyCompleteness_ReconcileWriteErrorIsWarned(t *testing.T) {
	root := t.TempDir()
	seedCompleteExecRun(t, root, nil)
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
	}})
	runsDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	if err := os.Chmod(runsDir, 0o500); err != nil {
		t.Fatalf("chmod runs dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(runsDir, 0o755) })
	if probe, err := os.CreateTemp(runsDir, "probe-*"); err == nil {
		probe.Close()
		t.Skip("runs dir stays writable with mode 0500 (running as root)")
	}

	warning := verifyCompletenessWarned(t, root, ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"})
	if !strings.Contains(warning, "block-cap-exhausted") || !strings.Contains(warning, "/ship --resume") {
		t.Errorf("warning = %q, want it to name the stale mark and its consequence", warning)
	}

	st := findShipStateForReconcile(t, root)
	if got := shipStepAt(t, st, 0); got["status"] != "failed" || got["failedReason"] != "block-cap-exhausted" {
		t.Errorf("step = %v, want unchanged failed/block-cap-exhausted", got)
	}
}

// TestExecState_VerifyCompleteness_ReconcileViaStateFile covers the stateFile
// path: the branch comes from the state data's branch field.
func TestExecState_VerifyCompleteness_ReconcileViaStateFile(t *testing.T) {
	t.Run("recorded branch reconciles", func(t *testing.T) {
		root := t.TempDir()
		seedCompleteExecRun(t, root, map[string]any{"branch": "feat/test"})
		createShipState(t, root, "feat/test", map[string]any{"steps": []any{
			map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
		}})
		execSt, err := state.Find(root, "execute", "feat/test")
		if err != nil || execSt == nil {
			t.Fatalf("find execute state: %v", err)
		}

		verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", StateFile: execSt.Path}, "execute")

		got := shipStepAt(t, findShipStateForReconcile(t, root), 0)
		if got["status"] != "pending" {
			t.Errorf("status = %v, want pending", got["status"])
		}
		if _, has := got["failedReason"]; has {
			t.Errorf("failedReason still present: %v", got)
		}
	})

	t.Run("no branch known is a no-op", func(t *testing.T) {
		root := t.TempDir()
		seedCompleteExecRun(t, root, nil)
		createShipState(t, root, "feat/test", map[string]any{"steps": []any{
			map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
		}})
		execSt, err := state.Find(root, "execute", "feat/test")
		if err != nil || execSt == nil {
			t.Fatalf("find execute state: %v", err)
		}

		verifyCompletenessOK(t, root, ExecuteStateIn{Action: "verify-completeness", StateFile: execSt.Path}, "(none)")

		if got := shipStepAt(t, findShipStateForReconcile(t, root), 0); got["status"] != "failed" {
			t.Errorf("status = %v, want failed (no branch to reconcile)", got["status"])
		}
	})
}

// TestExecState_VerifyCompleteness_ReconcileMatchesStepByID pins the name-or-id
// display rule the reconcile shares with the stop hook: a step carrying only an
// id is matched by that id, and only when the id is "execute".
func TestExecState_VerifyCompleteness_ReconcileMatchesStepByID(t *testing.T) {
	tests := []struct {
		name           string
		stepID         string
		wantReconciled string
		wantStatus     string
	}{
		{name: "id execute is reconciled", stepID: "execute", wantReconciled: "execute", wantStatus: "pending"},
		{name: "id review stays failed", stepID: "review", wantReconciled: "(none)", wantStatus: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			seedCompleteExecRun(t, root, nil)
			createShipState(t, root, "feat/test", map[string]any{"steps": []any{
				map[string]any{"id": tt.stepID, "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
			}})

			verifyCompletenessOK(t, root,
				ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}, tt.wantReconciled)

			got := shipStepAt(t, findShipStateForReconcile(t, root), 0)
			if got["status"] != tt.wantStatus {
				t.Errorf("status = %v, want %v", got["status"], tt.wantStatus)
			}
			if tt.wantStatus == "pending" {
				if _, has := got["failedReason"]; has {
					t.Errorf("failedReason still present: %v", got)
				}
				if got["reconciledReason"] != state.FailedReasonBlockCapExhausted {
					t.Errorf("reconciledReason = %v, want the mark preserved", got["reconciledReason"])
				}
			} else if got["failedReason"] != state.FailedReasonBlockCapExhausted {
				t.Errorf("failedReason = %v, want untouched", got["failedReason"])
			}
		})
	}
}

// TestExecState_VerifyCompleteness_ReconcileWithFailedTask covers the case the
// reconcile is most dangerous in: a run that completes with a failed task still
// counts as "accounted", so the block-cap mark is cleared. The mark must
// survive as reconciledReason, or the stall-failed nested run leaves no trace.
func TestExecState_VerifyCompleteness_ReconcileWithFailedTask(t *testing.T) {
	root := t.TempDir()
	verifyCompletenessState(t, root, []any{"1", "2"},
		[][2]string{{"T1", "completed"}, {"T2", "failed"}})
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
	}})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("verify-completeness: %v", err)
	}
	want := map[string]any{
		"ok": true, "totalPlanned": 2, "totalAccounted": 2,
		"shipStepReconciled": "execute",
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %v, want %v", result, want)
	}

	got := shipStepAt(t, findShipStateForReconcile(t, root), 0)
	if got["status"] != "pending" {
		t.Errorf("status = %v, want pending", got["status"])
	}
	if got["reconciledReason"] != state.FailedReasonBlockCapExhausted {
		t.Errorf("reconciledReason = %v, want the block-cap evidence kept", got["reconciledReason"])
	}
}

// TestExecState_VerifyCompleteness_IncompleteDoesNotReconcile pins that the
// error branch never touches the ship state: the run is not complete.
func TestExecState_VerifyCompleteness_IncompleteDoesNotReconcile(t *testing.T) {
	root := t.TempDir()
	verifyCompletenessState(t, root, []any{"1", "2"}, [][2]string{{"T1", "completed"}})
	createShipState(t, root, "feat/test", map[string]any{"steps": []any{
		map[string]any{"name": "execute", "status": "failed", "failedReason": state.FailedReasonBlockCapExhausted},
	}})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "verify-completeness",
		Branch: "feat/test",
	}, fixedClock(testNow))
	var de *mcpserver.DataError
	if !errors.As(err, &de) {
		t.Fatalf("err = %T (%v), want *mcpserver.DataError", err, err)
	}

	got := shipStepAt(t, findShipStateForReconcile(t, root), 0)
	if got["status"] != "failed" || got["failedReason"] != state.FailedReasonBlockCapExhausted {
		t.Errorf("step = %v, want unchanged failed/block-cap-exhausted", got)
	}
}

// TestExecState_VerifyCompleteness_DomainErrorsCarryRecoveryText covers the
// two input-side failures: no plannedTaskIds in the state, and an unreadable
// stateFile override.
func TestExecState_VerifyCompleteness_DomainErrorsCarryRecoveryText(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T, root string) ExecuteStateIn
		wantMsg     string
		wantSuggest string
	}{
		{
			name: "no plannedTaskIds",
			setup: func(t *testing.T, root string) ExecuteStateIn {
				createExecState(t, root, "feat/test", map[string]any{"context": map[string]any{}})
				return ExecuteStateIn{Action: "verify-completeness", Branch: "feat/test"}
			},
			wantMsg:     "cannot find plannedTaskIds",
			wantSuggest: "plannedTaskIds",
		},
		{
			name: "unreadable stateFile",
			setup: func(t *testing.T, root string) ExecuteStateIn {
				return ExecuteStateIn{Action: "verify-completeness", StateFile: filepath.Join(root, "missing.json")}
			},
			wantMsg:     "cannot read state file",
			wantSuggest: "stateFile",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			in := tt.setup(t, root)

			_, err := executeState(root, root, in, fixedClock(testNow))

			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %T (%v), want *mcpserver.DomainError", err, err)
			}
			if !strings.Contains(de.Msg, tt.wantMsg) {
				t.Errorf("Msg = %q, want it to contain %q", de.Msg, tt.wantMsg)
			}
			if !strings.Contains(de.Suggestion, tt.wantSuggest) {
				t.Errorf("Suggestion = %q, want it to contain %q", de.Suggestion, tt.wantSuggest)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// wave-progress
// ---------------------------------------------------------------------------

func TestExecState_WaveProgress_Write(t *testing.T) {
	root := t.TempDir()

	// Create execution dir for progress files.
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-progress",
		RunID:  "test-run",
		TaskID: "T1",
		Phase:  "editing",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress write: %v", err)
	}
}

func TestExecState_WaveProgress_Read(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	// Write then read.
	_, _ = executeState(root, root, ExecuteStateIn{
		Action: "wave-progress",
		RunID:  "test-run",
		TaskID: "T1",
		Phase:  "started",
	}, fixedClock(testNow))

	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "wave-progress",
		RunID:        "test-run",
		ReadProgress: true,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress read: %v", err)
	}

	if result == nil {
		t.Fatal("expected non-nil progress result")
	}
}

// TestExecState_WaveProgress_ReadSkipsServerStateFiles pins that the
// server-owned <taskId>.server.json sibling of a worker progress file is
// not reported as a task of its own ("T1.server") by readProgress.
func TestExecState_WaveProgress_ReadSkipsServerStateFiles(t *testing.T) {
	root := t.TempDir()

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-progress",
		RunID:  "test-run",
		TaskID: "T1",
		Phase:  "editing",
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("wave-progress write: %v", err)
	}
	if err := wave.StoreServerState(root, "test-run", "T1", wave.ServerTaskState{
		DispatchedAt: "2026-01-01T00:00:00.000Z",
		WorkerName:   "worker-T1",
		Attempt:      1,
	}); err != nil {
		t.Fatalf("store server state: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "wave-progress",
		RunID:        "test-run",
		ReadProgress: true,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress read: %v", err)
	}
	out, ok := result.(ReadProgressOut)
	if !ok {
		t.Fatalf("result type = %T, want ReadProgressOut", result)
	}
	if _, ok := out.Tasks["T1"]; !ok {
		t.Errorf("tasks = %v, want T1 present", out.Tasks)
	}
	if _, ok := out.Tasks["T1.server"]; ok {
		t.Errorf("tasks = %v, want no fake T1.server task from the server-state file", out.Tasks)
	}
	if len(out.Tasks) != 1 {
		t.Errorf("len(tasks) = %d, want 1", len(out.Tasks))
	}
}

// ---------------------------------------------------------------------------
// resume-reset
// ---------------------------------------------------------------------------

func TestExecState_ResumeReset(t *testing.T) {
	root := t.TempDir()

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "completed",
				"tasks":  []any{map[string]any{"id": "T1"}},
			},
			map[string]any{
				"number": 2,
				"status": "in_progress",
				"tasks": []any{
					map[string]any{"id": "T2"},
					map[string]any{"id": "T3"},
				},
				"completedAt": "2025-06-01T00:00:00Z",
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "resume-reset",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("resume-reset: %v", err)
	}

	m := result.(map[string]any)
	resetWaves := m["resetWaves"].([]int)
	if len(resetWaves) != 1 || resetWaves[0] != 2 {
		t.Errorf("resetWaves = %v, want [2]", resetWaves)
	}

	cleared := m["clearedTaskIds"].([]string)
	if len(cleared) != 2 {
		t.Errorf("clearedTaskIds = %v, want 2 entries", cleared)
	}

	// Wave 2 tasks should be cleared.
	data := readExecState(t, root, "feat/test")
	w2 := data["waves"].([]any)[1].(map[string]any)
	tasks := w2["tasks"].([]any)
	if len(tasks) != 0 {
		t.Error("wave 2 tasks should be cleared after resume-reset")
	}
	if _, ok := w2["completedAt"]; ok {
		t.Error("wave 2 completedAt should be removed after resume-reset")
	}

	// Wave 1 (completed) should be untouched.
	w1 := data["waves"].([]any)[0].(map[string]any)
	w1tasks := w1["tasks"].([]any)
	if len(w1tasks) != 1 {
		t.Error("wave 1 tasks should be untouched")
	}
}

func TestExecState_ResumeReset_MissingState(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "resume-reset",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatal("resume-reset on missing state should succeed")
	}

	m := result.(map[string]any)
	if len(m["resetWaves"].([]int)) != 0 {
		t.Error("expected empty resetWaves")
	}
	if _, ok := m["resumeBriefing"]; ok {
		t.Error("resumeBriefing should be absent when there is no state file to resume")
	}
}

// ---------------------------------------------------------------------------
// resume bearings briefing (read + resume-reset)
// ---------------------------------------------------------------------------

// execInFlightFixture seeds an in-flight execute state: wave 1 completed
// (with a committedSha), wave 2 in_progress with two stale tasks left over
// from a crash, and context.completedTaskIds recording T1 as already done.
// Mirrors the TestExecState_ResumeReset fixture so both tests describe the
// same resumable run.
func execInFlightFixture(t *testing.T, root, sha string) {
	t.Helper()
	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": []any{"T1", "T2", "T3"},
		"waves": []any{
			map[string]any{
				"number":       1,
				"status":       "completed",
				"tasks":        []any{map[string]any{"id": "T1"}},
				"committedSha": sha,
			},
			map[string]any{
				"number": 2,
				"status": "in_progress",
				"tasks": []any{
					map[string]any{"id": "T2"},
					map[string]any{"id": "T3"},
				},
				"completedAt": "2025-06-01T00:00:00Z",
			},
		},
		"context": map[string]any{
			"completedTaskIds": []any{"T1"},
		},
	})
}

func TestExecState_Read_InFlight_GitConfirmed(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	sha := headSHA(t, dir)

	execInFlightFixture(t, dir, sha)

	result, err := executeState(dir, dir, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	m := result.(map[string]any)
	briefing, ok := m["resumeBriefing"].(*ExecResumeBriefing)
	if !ok {
		t.Fatalf("resumeBriefing type = %T, want *ExecResumeBriefing", m["resumeBriefing"])
	}
	if !briefing.Resumable {
		t.Error("Resumable = false, want true")
	}
	if briefing.WavesDone != 1 || briefing.WavesRemaining != 1 {
		t.Errorf("WavesDone/WavesRemaining = %d/%d, want 1/1", briefing.WavesDone, briefing.WavesRemaining)
	}
	if briefing.GitCrossCheck != "confirmed" {
		t.Errorf("GitCrossCheck = %q, want confirmed", briefing.GitCrossCheck)
	}
	if len(briefing.GitMismatches) != 0 {
		t.Errorf("GitMismatches = %v, want none", briefing.GitMismatches)
	}
	if want := []string{"T2", "T3"}; !equalStringSlices(briefing.WillRedo, want) {
		t.Errorf("WillRedo = %v, want %v", briefing.WillRedo, want)
	}
	if want := []string{"T1"}; !equalStringSlices(briefing.WillSkip, want) {
		t.Errorf("WillSkip = %v, want %v", briefing.WillSkip, want)
	}
	if briefing.Next == nil || briefing.Next.ID != "resume-reset" {
		t.Errorf("Next = %+v, want ID resume-reset (mutation not yet applied by read)", briefing.Next)
	}
	if briefing.Summary == "" || briefing.Display == "" {
		t.Error("Summary/Display should be populated")
	}

	// read is a pure read: the original wave 2 tasks must be untouched.
	data := readExecState(t, dir, "feat/test")
	w2 := data["waves"].([]any)[1].(map[string]any)
	if len(w2["tasks"].([]any)) != 2 {
		t.Error("read must not mutate state — wave 2 tasks should remain")
	}
}

func TestExecState_Read_InFlight_GitMismatch_NeverHardErrors(t *testing.T) {
	// dir is not a git repo at all: execIsAncestor will fail to run git
	// cleanly, which must surface as a soft gitCrossCheck mismatch, never
	// as a read error.
	dir := t.TempDir()
	execInFlightFixture(t, dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")

	result, err := executeState(dir, dir, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read must never hard-fail on a git cross-check problem, got: %v", err)
	}

	m := result.(map[string]any)
	briefing := m["resumeBriefing"].(*ExecResumeBriefing)
	if !briefing.Resumable {
		t.Error("Resumable = false, want true even when the git cross-check itself fails")
	}
	if briefing.GitCrossCheck != "mismatch" {
		t.Errorf("GitCrossCheck = %q, want mismatch", briefing.GitCrossCheck)
	}
	if len(briefing.GitMismatches) == 0 {
		t.Error("GitMismatches should explain the unverifiable commit")
	}
}

func TestExecState_Read_InFlight_GitMismatch_NonAncestor(t *testing.T) {
	// Rebase/amend scenario: the recorded committedSha is a real, valid
	// commit — git can check it cleanly — but it is no longer an ancestor
	// of HEAD. This exercises execIsAncestor's clean (false, nil) branch,
	// distinct from TestExecState_Read_InFlight_GitMismatch_NeverHardErrors
	// above (which exercises the verify-error branch via a non-git dir).
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	gitCommit(t, dir, "c2")
	staleSha := headSHA(t, dir)

	// Discard c2: staleSha still exists as a valid git object but is no
	// longer reachable from HEAD.
	runGit(t, dir, "reset", "--hard", "HEAD~1")

	execInFlightFixture(t, dir, staleSha)

	result, err := executeState(dir, dir, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read must never hard-fail on a confirmed non-ancestor commit, got: %v", err)
	}

	m := result.(map[string]any)
	briefing := m["resumeBriefing"].(*ExecResumeBriefing)
	if !briefing.Resumable {
		t.Error("Resumable = false, want true even when the recorded commit is no longer an ancestor of HEAD")
	}
	if briefing.GitCrossCheck != "mismatch" {
		t.Errorf("GitCrossCheck = %q, want mismatch", briefing.GitCrossCheck)
	}
	if len(briefing.GitMismatches) != 1 {
		t.Fatalf("GitMismatches = %v, want exactly one entry", briefing.GitMismatches)
	}
	if !strings.Contains(briefing.GitMismatches[0], "not found in current git history") {
		t.Errorf("GitMismatches[0] = %q, want the confirmed-non-ancestor wording, not the verify-error wording", briefing.GitMismatches[0])
	}
	if strings.Contains(briefing.GitMismatches[0], "could not verify") {
		t.Errorf("GitMismatches[0] = %q, this is the verify-error branch's wording — non-ancestor case took the wrong path", briefing.GitMismatches[0])
	}
}

func TestExecState_Read_NotInFlight_AllWavesAndTasksComplete(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/test", map[string]any{
		"plannedTaskIds": []any{"T1"},
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{map[string]any{"id": "T1"}}},
		},
		"context": map[string]any{
			"completedTaskIds": []any{"T1"},
		},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "read",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	m := result.(map[string]any)
	if _, ok := m["resumeBriefing"]; ok {
		t.Error("resumeBriefing should be absent once every recorded wave and planned task is complete")
	}
}

func TestExecState_ResumeReset_BriefingMatchesClearedTaskIds(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	sha := headSHA(t, dir)

	execInFlightFixture(t, dir, sha)

	result, err := executeState(dir, dir, ExecuteStateIn{
		Action: "resume-reset",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("resume-reset: %v", err)
	}

	m := result.(map[string]any)
	cleared := m["clearedTaskIds"].([]string)

	briefing, ok := m["resumeBriefing"].(*ExecResumeBriefing)
	if !ok {
		t.Fatalf("resumeBriefing type = %T, want *ExecResumeBriefing", m["resumeBriefing"])
	}
	sortedCleared := append([]string{}, cleared...)
	sort.Strings(sortedCleared)
	if !equalStringSlices(briefing.WillRedo, sortedCleared) {
		t.Errorf("WillRedo = %v, want it to match clearedTaskIds %v (mirror requirement)", briefing.WillRedo, sortedCleared)
	}
	if want := []string{"T1"}; !equalStringSlices(briefing.WillSkip, want) {
		t.Errorf("WillSkip = %v, want %v", briefing.WillSkip, want)
	}
	// resume-reset already applied the mutation, so Next should point
	// straight at wave-start, not back at resume-reset.
	if briefing.Next == nil || briefing.Next.ID != "wave-2" {
		t.Errorf("Next = %+v, want ID wave-2", briefing.Next)
	}
}

func TestExecState_ResumeReset_CrashedRun_NeverReportsFailure(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "failed", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "resume-reset",
		Branch: "feat/test",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("resume-reset on a failed wave must not error, got: %v", err)
	}

	m := result.(map[string]any)
	briefing, ok := m["resumeBriefing"].(*ExecResumeBriefing)
	if !ok {
		t.Fatalf("resumeBriefing type = %T, want *ExecResumeBriefing", m["resumeBriefing"])
	}
	if !briefing.Resumable {
		t.Error("Resumable = false, want true — a failed wave is resumable, not a dead end")
	}
	if briefing.Next == nil {
		t.Fatal("Next should not be nil for a failed wave")
	}
	if !strings.Contains(briefing.Next.Instruction, "failed") {
		t.Errorf("Next.Instruction = %q, want it to mention the failure", briefing.Next.Instruction)
	}
}

// equalStringSlices compares two string slices ignoring nil-vs-empty.
func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// wave-split
// ---------------------------------------------------------------------------

func TestExecState_WaveSplit(t *testing.T) {
	root := t.TempDir()

	result, err := executeState(root, root, ExecuteStateIn{
		Action:     "wave-split",
		Dispatched: `["T1","T2","T3","T4"]`,
		SplitDepth: 0,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-split: %v", err)
	}

	m := result.(map[string]any)
	halves, ok := m["halves"].([]map[string]any)
	if !ok || len(halves) != 2 {
		t.Fatalf("expected 2 halves, got %v", m["halves"])
	}

	// Each half should have tasks and depth.
	for _, h := range halves {
		if _, ok := h["tasks"]; !ok {
			t.Error("half missing tasks")
		}
		if _, ok := h["depth"]; !ok {
			t.Error("half missing depth")
		}
	}
}

// ---------------------------------------------------------------------------
// Ledger: checkin / checkout / status round-trip
// ---------------------------------------------------------------------------

func TestExecState_Ledger_RoundTrip(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	// Checkin.
	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-1",
		WorkerID: "worker-A",
		StepID:   "step-1",
	}, clock)
	if err != nil {
		t.Fatalf("checkin: %v", err)
	}

	// Status (worker active).
	result, err := executeState(root, root, ExecuteStateIn{
		Action:         "ledger_status",
		RunID:          "run-1",
		TimeoutSeconds: 300,
	}, clock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}

	m := result.(map[string]any)
	workers := m["workers"].([]any)
	if len(workers) != 1 {
		t.Fatalf("expected 1 worker, got %d", len(workers))
	}
	w := workers[0].(map[string]any)
	if w["status"] != "active" {
		t.Errorf("worker status = %v, want active", w["status"])
	}
	if w["stalled"] != false {
		t.Error("worker should not be stalled yet")
	}

	// Checkout.
	_, err = executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkout",
		RunID:    "run-1",
		WorkerID: "worker-A",
	}, clock)
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}

	// Status (worker done).
	result2, _ := executeState(root, root, ExecuteStateIn{
		Action: "ledger_status",
		RunID:  "run-1",
	}, clock)
	m2 := result2.(map[string]any)
	w2 := m2["workers"].([]any)[0].(map[string]any)
	if w2["status"] != "done" {
		t.Errorf("worker status after checkout = %v, want done", w2["status"])
	}

	// Checkout preserves checkinAt.
	fp := ledgerFilePath(root, "run-1", "worker-A")
	var data map[string]any
	if err := fsx.ReadJSON(fp, &data); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if data["checkinAt"] == nil {
		t.Error("checkout should preserve checkinAt")
	}
	if data["stepId"] != "step-1" {
		t.Errorf("checkout should preserve stepId, got %v", data["stepId"])
	}
}

// TestExecState_Ledger_FindingsRoundTrip verifies that findings passed to
// ledger_checkout are persisted and surfaced back via ledger_status, and that
// ledger_cleanup removes the ledger directory (reporting removed=false on a
// second call once it's already gone).
func TestExecState_Ledger_FindingsRoundTrip(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-findings",
		WorkerID: "worker-A",
	}, clock); err != nil {
		t.Fatalf("checkin: %v", err)
	}

	checkoutResult, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkout",
		RunID:    "run-findings",
		WorkerID: "worker-A",
		Findings: `[{"severity":"high","file":"a.go","line":1,"rationale":"x"}]`,
	}, clock)
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	co := checkoutResult.(map[string]any)
	if co["findings"] != `[{"severity":"high","file":"a.go","line":1,"rationale":"x"}]` {
		t.Errorf("checkout confirmation findings = %v, want echoed findings", co["findings"])
	}

	statusResult, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_status",
		RunID:  "run-findings",
	}, clock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	workers := statusResult.(map[string]any)["workers"].([]any)
	if len(workers) != 1 {
		t.Fatalf("expected 1 worker, got %d", len(workers))
	}
	w := workers[0].(map[string]any)
	if w["findings"] != `[{"severity":"high","file":"a.go","line":1,"rationale":"x"}]` {
		t.Errorf("status findings = %v, want checkout's findings echoed back", w["findings"])
	}

	// Cleanup removes the ledger directory.
	cleanupResult, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_cleanup",
		RunID:  "run-findings",
	}, clock)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	cr := cleanupResult.(map[string]any)
	if cr["removed"] != true {
		t.Errorf("cleanup removed = %v, want true", cr["removed"])
	}
	if _, err := os.Stat(ledgerDir(root, "run-findings")); !os.IsNotExist(err) {
		t.Errorf("ledger dir should no longer exist, stat err = %v", err)
	}

	// A second cleanup on an already-gone directory reports removed=false and
	// does not error.
	cleanupResult2, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_cleanup",
		RunID:  "run-findings",
	}, clock)
	if err != nil {
		t.Fatalf("second cleanup: %v", err)
	}
	cr2 := cleanupResult2.(map[string]any)
	if cr2["removed"] != false {
		t.Errorf("second cleanup removed = %v, want false", cr2["removed"])
	}
}

func TestExecState_Ledger_Cleanup_EchoesWorkers(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	for _, workerID := range []string{"worker-B", "worker-A"} {
		if _, err := executeState(root, root, ExecuteStateIn{
			Action:   "ledger_checkin",
			RunID:    "run-echo",
			WorkerID: workerID,
		}, clock); err != nil {
			t.Fatalf("checkin %s: %v", workerID, err)
		}
	}

	cleanupResult, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_cleanup",
		RunID:  "run-echo",
	}, clock)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	cr := cleanupResult.(map[string]any)
	if cr["removed"] != true {
		t.Errorf("cleanup removed = %v, want true", cr["removed"])
	}
	workers, ok := cr["workers"].([]string)
	if !ok {
		t.Fatalf("expected workers to be []string, got %T: %v", cr["workers"], cr["workers"])
	}
	if got, want := workers, []string{"worker-A", "worker-B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("workers = %v, want %v (sorted)", got, want)
	}
}

func TestExecState_Ledger_Checkout_FindingsTooLarge(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-oversized",
		WorkerID: "worker-A",
	}, clock); err != nil {
		t.Fatalf("checkin: %v", err)
	}

	oversized := strings.Repeat("x", execFindingsMaxBytes+1)
	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkout",
		RunID:    "run-oversized",
		WorkerID: "worker-A",
		Findings: oversized,
	}, clock)
	if err == nil {
		t.Fatal("expected error when findings exceeds execFindingsMaxBytes")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected *mcpserver.DomainError, got %T: %v", err, err)
	}
}

func TestExecState_Ledger_Checkout_CorruptExistingFile(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-corrupt",
		WorkerID: "worker-A",
	}, clock); err != nil {
		t.Fatalf("checkin: %v", err)
	}

	fp := ledgerFilePath(root, "run-corrupt", "worker-A")
	if err := os.WriteFile(fp, []byte("not valid json"), 0o644); err != nil {
		t.Fatalf("corrupt ledger file: %v", err)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkout",
		RunID:    "run-corrupt",
		WorkerID: "worker-A",
	}, clock)
	if err == nil {
		t.Fatal("expected error when existing ledger file is corrupt")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected *mcpserver.DomainError, got %T: %v", err, err)
	}
}

// ---------------------------------------------------------------------------
// Ledger: stall detection with injected clock
// ---------------------------------------------------------------------------

func TestExecState_Ledger_StallDetection(t *testing.T) {
	root := t.TempDir()
	checkinTime := testNow
	checkinClock := fixedClock(checkinTime)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-1",
		WorkerID: "worker-A",
	}, checkinClock)
	if err != nil {
		t.Fatalf("checkin: %v", err)
	}

	// Status 10 minutes later with 5-minute timeout — should be stalled.
	laterClock := fixedClock(checkinTime.Add(10 * time.Minute))
	result, err := executeState(root, root, ExecuteStateIn{
		Action:         "ledger_status",
		RunID:          "run-1",
		TimeoutSeconds: 300, // 5 minutes
	}, laterClock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}

	m := result.(map[string]any)
	stalledWorkers := m["stalledWorkers"].([]string)
	if len(stalledWorkers) != 1 || stalledWorkers[0] != "worker-A" {
		t.Errorf("stalledWorkers = %v, want [worker-A]", stalledWorkers)
	}

	w := m["workers"].([]any)[0].(map[string]any)
	if w["stalled"] != true {
		t.Error("worker should be marked stalled")
	}
}

// ---------------------------------------------------------------------------
// Ledger: concurrent checkins (per-worker files, no lost update)
// ---------------------------------------------------------------------------

func TestExecState_Ledger_ConcurrentCheckins(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	const numWorkers = 5
	var wg sync.WaitGroup
	errCh := make(chan error, numWorkers)

	for i := range numWorkers {
		wg.Add(1)
		go func(workerNum int) {
			defer wg.Done()
			_, err := executeState(root, root, ExecuteStateIn{
				Action:   "ledger_checkin",
				RunID:    "concurrent-run",
				WorkerID: fmt.Sprintf("worker-%d", workerNum),
			}, clock)
			if err != nil {
				errCh <- err
			}
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent checkin error: %v", err)
	}

	// All worker files should exist.
	for i := range numWorkers {
		fp := ledgerFilePath(root, "concurrent-run", fmt.Sprintf("worker-%d", i))
		if _, err := os.Stat(fp); err != nil {
			t.Errorf("worker-%d file missing: %v", i, err)
		}
	}

	// Status should show all workers.
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_status",
		RunID:  "concurrent-run",
	}, clock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}

	m := result.(map[string]any)
	workers := m["workers"].([]any)
	if len(workers) != numWorkers {
		t.Errorf("expected %d workers, got %d", numWorkers, len(workers))
	}
}

// ---------------------------------------------------------------------------
// Ledger: path traversal defense
// ---------------------------------------------------------------------------

func TestExecState_Ledger_PathTraversalDefense(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "../escape",
		WorkerID: "ok",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for path traversal in runId")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}

	_, err = executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "ok",
		WorkerID: "../escape",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for path traversal in workerId")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError for workerId traversal, got %T", err)
	}
}

// ---------------------------------------------------------------------------
// Ledger: status on missing directory
// ---------------------------------------------------------------------------

func TestExecState_Ledger_StatusMissingDir(t *testing.T) {
	root := t.TempDir()

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_status",
		RunID:  "nonexistent",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("status on missing dir should succeed: %v", err)
	}

	m := result.(map[string]any)
	workers := m["workers"].([]any)
	if len(workers) != 0 {
		t.Errorf("expected empty workers, got %d", len(workers))
	}
}

// ---------------------------------------------------------------------------
// Ledger: expectedWorkers / missingWorkers detection
// ---------------------------------------------------------------------------

func TestExecState_Ledger_MissingWorkers(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-1",
		WorkerID: "worker-A",
	}, clock)
	if err != nil {
		t.Fatalf("checkin: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action:          "ledger_status",
		RunID:           "run-1",
		ExpectedWorkers: []string{"worker-A", "worker-B", "worker-C"},
	}, clock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}

	m := result.(map[string]any)
	missing, ok := m["missingWorkers"].([]string)
	if !ok {
		t.Fatalf("missingWorkers has wrong type: %T", m["missingWorkers"])
	}
	if len(missing) != 2 || missing[0] != "worker-B" || missing[1] != "worker-C" {
		t.Errorf("missingWorkers = %v, want [worker-B worker-C]", missing)
	}
}

func TestExecState_Ledger_MissingWorkers_NotRequested(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:   "ledger_checkin",
		RunID:    "run-1",
		WorkerID: "worker-A",
	}, clock)
	if err != nil {
		t.Fatalf("checkin: %v", err)
	}

	// No expectedWorkers passed — missingWorkers must be [] (never null), for
	// backward compatibility with existing ledger_status callers.
	result, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_status",
		RunID:  "run-1",
	}, clock)
	if err != nil {
		t.Fatalf("status: %v", err)
	}

	m := result.(map[string]any)
	missing, ok := m["missingWorkers"].([]string)
	if !ok {
		t.Fatalf("missingWorkers has wrong type: %T", m["missingWorkers"])
	}
	if len(missing) != 0 {
		t.Errorf("missingWorkers = %v, want empty", missing)
	}

	encoded, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(encoded), `"missingWorkers":null`) {
		t.Errorf("missingWorkers serialized as null, want []: %s", encoded)
	}
}

func TestExecState_Ledger_MissingWorkers_MissingDir(t *testing.T) {
	root := t.TempDir()

	result, err := executeState(root, root, ExecuteStateIn{
		Action:          "ledger_status",
		RunID:           "nonexistent",
		ExpectedWorkers: []string{"worker-A"},
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("status on missing dir should succeed: %v", err)
	}

	m := result.(map[string]any)
	missing, ok := m["missingWorkers"].([]string)
	if !ok {
		t.Fatalf("missingWorkers has wrong type: %T", m["missingWorkers"])
	}
	if len(missing) != 1 || missing[0] != "worker-A" {
		t.Errorf("missingWorkers = %v, want [worker-A]", missing)
	}
}

// ---------------------------------------------------------------------------
// Ledger: run.meta written by the first ledger_checkin
// ---------------------------------------------------------------------------

// useLedgerMetaOpen replaces ledgerMetaOpenFunc for one test and restores it
// when the test ends.
func useLedgerMetaOpen(t *testing.T, fn func(name string, flag int, perm os.FileMode) (*os.File, error)) {
	t.Helper()
	prev := ledgerMetaOpenFunc
	ledgerMetaOpenFunc = fn
	t.Cleanup(func() { ledgerMetaOpenFunc = prev })
}

// ledgerCheckin runs one ledger_checkin and returns the result map.
func ledgerCheckin(t *testing.T, root, workDir string, in ExecuteStateIn, now time.Time) map[string]any {
	t.Helper()
	in.Action = "ledger_checkin"
	result, err := executeState(root, workDir, in, fixedClock(now))
	if err != nil {
		t.Fatalf("ledger_checkin: %v", err)
	}
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("ledger_checkin result is %T, want map", result)
	}
	return m
}

// readLedgerRunMeta reads and parses the run.meta of a ledger run. It also
// returns the raw bytes.
func readLedgerRunMeta(t *testing.T, root, runID string) (reviewRunMeta, []byte) {
	t.Helper()
	raw, err := os.ReadFile(ledgerRunMetaPath(root, runID))
	if err != nil {
		t.Fatalf("read run.meta: %v", err)
	}
	var meta reviewRunMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("parse run.meta %q: %v", raw, err)
	}
	return meta, raw
}

// seedShipReviewStep creates a ship state for branch whose steps hold one
// review step with the given status, and returns the run id of that state.
func seedShipReviewStep(t *testing.T, root, branch, status string) string {
	t.Helper()
	createShipState(t, root, branch, map[string]any{
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "review", "status": status},
		},
	})
	st, err := state.Find(root, "ship", branch)
	if err != nil || st == nil {
		t.Fatalf("find seeded ship state: st=%v err=%v", st, err)
	}
	return state.RunID(st)
}

func TestExecState_Ledger_RunMeta_FirstCheckinWritesOnce(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-1"

	first := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-A", Branch: "feat/x"}, testNow)
	if _, has := first["warnings"]; has {
		t.Errorf("first check-in has warnings %v, want none", first["warnings"])
	}

	meta, raw := readLedgerRunMeta(t, root, runID)
	if meta.Branch != "feat/x" {
		t.Errorf("meta.Branch = %q, want feat/x", meta.Branch)
	}
	if want := testNow.UTC().Format(time.RFC3339); meta.StartedAt != want {
		t.Errorf("meta.StartedAt = %q, want %q", meta.StartedAt, want)
	}
	if meta.ShipRunID != "" {
		t.Errorf("meta.ShipRunID = %q, want empty with no ship state", meta.ShipRunID)
	}
	if strings.Contains(string(raw), "shipRunId") {
		t.Errorf("run.meta %s holds shipRunId, want the key omitted", raw)
	}

	// A later check-in, with a later clock and another branch, changes nothing.
	second := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-B", Branch: "feat/y"}, testNow.Add(time.Hour))
	if _, has := second["warnings"]; has {
		t.Errorf("second check-in has warnings %v, want none", second["warnings"])
	}
	_, rawAfter := readLedgerRunMeta(t, root, runID)
	if string(rawAfter) != string(raw) {
		t.Errorf("run.meta changed on the second check-in:\nbefore %s\nafter  %s", raw, rawAfter)
	}

	// run.meta is not a dimension: ledger_status lists the two workers only.
	status, err := executeState(root, root, ExecuteStateIn{Action: "ledger_status", RunID: runID}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("ledger_status: %v", err)
	}
	if workers := status.(map[string]any)["workers"].([]any); len(workers) != 2 {
		t.Errorf("ledger_status workers = %d, want 2", len(workers))
	}
}

func TestExecState_Ledger_RunMeta_ShipRunID(t *testing.T) {
	tests := []struct {
		name       string
		seed       bool
		status     string
		wantShipID bool
	}{
		{name: "review in_progress", seed: true, status: StepInProgress, wantShipID: true},
		{name: "review completed", seed: true, status: StepCompleted},
		{name: "review pending", seed: true, status: StepPending},
		{name: "no ship state", seed: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			const branch = "feat/ship-join"
			seededID := ""
			if tt.seed {
				seededID = seedShipReviewStep(t, root, branch, tt.status)
			}
			wantID := ""
			if tt.wantShipID {
				wantID = seededID
			}

			ledgerCheckin(t, root, root, ExecuteStateIn{RunID: "review-run-2", WorkerID: "worker-A", Branch: branch}, testNow)

			meta, raw := readLedgerRunMeta(t, root, "review-run-2")
			if meta.ShipRunID != wantID {
				t.Errorf("meta.ShipRunID = %q, want %q", meta.ShipRunID, wantID)
			}
			if !tt.wantShipID && strings.Contains(string(raw), "shipRunId") {
				t.Errorf("run.meta %s holds shipRunId, want the key omitted", raw)
			}
		})
	}
}

func TestExecState_Ledger_RunMeta_ShipRunIDPicksBranchState(t *testing.T) {
	root := t.TempDir()
	otherID := seedShipReviewStep(t, root, "feat/other", StepInProgress)
	wantID := seedShipReviewStep(t, root, "feat/mine", StepInProgress)
	if otherID == wantID {
		t.Fatalf("seeded ship runs share id %q", wantID)
	}

	ledgerCheckin(t, root, root, ExecuteStateIn{RunID: "review-run-3", WorkerID: "worker-A", Branch: "feat/mine"}, testNow)

	meta, _ := readLedgerRunMeta(t, root, "review-run-3")
	if meta.ShipRunID != wantID {
		t.Errorf("meta.ShipRunID = %q, want %q", meta.ShipRunID, wantID)
	}
}

func TestExecState_Ledger_RunMeta_BranchLookupFails(t *testing.T) {
	root := t.TempDir()
	// Keep git from finding a repository above the temp dir.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))

	result := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: "review-run-4", WorkerID: "worker-A"}, testNow)
	if _, has := result["warnings"]; has {
		t.Errorf("check-in has warnings %v, want none when only the branch lookup fails", result["warnings"])
	}

	meta, raw := readLedgerRunMeta(t, root, "review-run-4")
	if meta.Branch != "" {
		t.Errorf("meta.Branch = %q, want empty", meta.Branch)
	}
	if !strings.Contains(string(raw), `"branch":""`) {
		t.Errorf("run.meta %s lacks the branch key, want branch to be written as empty", raw)
	}
	if want := testNow.UTC().Format(time.RFC3339); meta.StartedAt != want {
		t.Errorf("meta.StartedAt = %q, want %q", meta.StartedAt, want)
	}
	if meta.ShipRunID != "" {
		t.Errorf("meta.ShipRunID = %q, want empty", meta.ShipRunID)
	}
}

func TestExecState_Ledger_RunMeta_WriteFailureWarns(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-5"
	var opened []string
	useLedgerMetaOpen(t, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		opened = append(opened, name)
		return nil, errors.New("disk full")
	})

	result := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-A", Branch: "feat/x", StepID: "review"}, testNow)

	metaPath := ledgerRunMetaPath(root, runID)
	warnings, ok := result["warnings"].([]string)
	if !ok || len(warnings) != 1 {
		t.Fatalf("warnings = %#v, want one string entry", result["warnings"])
	}
	for _, want := range []string{
		"run.meta not written at " + metaPath,
		"disk full",
		"The dashboard cannot join this review to its ship run.",
		"The next review run writes a new run.meta.",
	} {
		if !strings.Contains(warnings[0], want) {
			t.Errorf("warning %q lacks %q", warnings[0], want)
		}
	}
	if len(opened) != 1 || opened[0] != metaPath {
		t.Errorf("seam opened %v, want exactly [%s]", opened, metaPath)
	}

	// The check-in succeeded: the confirmation and the dimension file exist.
	if result["status"] != "active" || result["workerId"] != "worker-A" || result["stepId"] != "review" {
		t.Errorf("confirmation = %v, want an active worker-A check-in for step review", result)
	}
	if _, err := os.Stat(ledgerFilePath(root, runID, "worker-A")); err != nil {
		t.Errorf("dimension file missing after a run.meta failure: %v", err)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Errorf("run.meta exists after a failed write (stat err = %v), want none", err)
	}
}

func TestExecState_Ledger_RunMeta_NextCheckinRetriesAfterFailure(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-6"
	prev := ledgerMetaOpenFunc
	useLedgerMetaOpen(t, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		return nil, errors.New("disk full")
	})
	failed := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-A", Branch: "feat/x"}, testNow)
	if _, has := failed["warnings"]; !has {
		t.Fatal("failed check-in has no warnings, want one")
	}

	// The disk recovers: the next check-in of the same run writes the file.
	ledgerMetaOpenFunc = prev
	ok := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-B", Branch: "feat/x"}, testNow.Add(time.Minute))
	if _, has := ok["warnings"]; has {
		t.Errorf("retry check-in has warnings %v, want none", ok["warnings"])
	}
	meta, _ := readLedgerRunMeta(t, root, runID)
	if want := testNow.Add(time.Minute).UTC().Format(time.RFC3339); meta.StartedAt != want {
		t.Errorf("meta.StartedAt = %q, want %q (time of the first successful write)", meta.StartedAt, want)
	}
}

func TestExecState_Ledger_RunMeta_ExistRaceIsSilent(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-7"
	// The seam reports that another check-in created the file between the
	// existence check and the create call.
	useLedgerMetaOpen(t, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrExist}
	})

	result := ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-A", Branch: "feat/x"}, testNow)

	if _, has := result["warnings"]; has {
		t.Errorf("warnings = %v, want none when the create call loses the race", result["warnings"])
	}
	if _, err := os.Stat(ledgerFilePath(root, runID, "worker-A")); err != nil {
		t.Errorf("dimension file missing after the race: %v", err)
	}
}

// TestExecState_Ledger_RunMeta_DimensionWriteFailsAfterMeta pins the state
// after the second of the two sequential writes fails. fsx has no write seam,
// so a directory occupies the dimension file path and the atomic rename fails.
func TestExecState_Ledger_RunMeta_DimensionWriteFailsAfterMeta(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-8"
	blocked := ledgerFilePath(root, runID, "worker-A")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatalf("occupy dimension path: %v", err)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_checkin", RunID: runID, WorkerID: "worker-A", Branch: "feat/x",
	}, fixedClock(testNow))
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("err = %v (%T), want *mcpserver.InfraError", err, err)
	}
	if infra.Suggestion == "" {
		t.Error("InfraError.Suggestion is empty, want a non-empty suggestion")
	}

	// What persisted: run.meta is complete, the dimension path is still the directory.
	meta, _ := readLedgerRunMeta(t, root, runID)
	if meta.Branch != "feat/x" {
		t.Errorf("meta.Branch = %q, want feat/x", meta.Branch)
	}
	if fi, statErr := os.Stat(blocked); statErr != nil || !fi.IsDir() {
		t.Errorf("dimension path is not the blocking directory (stat err = %v)", statErr)
	}

	// Another worker of the same run checks in and leaves run.meta unchanged.
	_, rawBefore := readLedgerRunMeta(t, root, runID)
	ledgerCheckin(t, root, root, ExecuteStateIn{RunID: runID, WorkerID: "worker-B", Branch: "feat/y"}, testNow.Add(time.Hour))
	_, rawAfter := readLedgerRunMeta(t, root, runID)
	if string(rawAfter) != string(rawBefore) {
		t.Errorf("run.meta changed after the failed check-in:\nbefore %s\nafter  %s", rawBefore, rawAfter)
	}
}

func TestExecState_Ledger_RunMeta_ParallelCheckins(t *testing.T) {
	root := t.TempDir()
	const runID = "review-run-9"
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]any, 2)
	errs := make([]error, 2)

	for i, worker := range []string{"worker-A", "worker-B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = executeState(root, root, ExecuteStateIn{
				Action: "ledger_checkin", RunID: runID, WorkerID: worker, Branch: "feat/x",
			}, fixedClock(testNow))
		}()
	}
	close(start)
	wg.Wait()

	for i := range results {
		if errs[i] != nil {
			t.Fatalf("check-in %d: %v", i, errs[i])
		}
		if _, has := results[i].(map[string]any)["warnings"]; has {
			t.Errorf("check-in %d has warnings %v, want none", i, results[i].(map[string]any)["warnings"])
		}
	}

	entries, err := os.ReadDir(ledgerDir(root, runID))
	if err != nil {
		t.Fatalf("read ledger dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	want := []string{"run.meta", "worker-A.json", "worker-B.json"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("ledger dir holds %v, want %v", names, want)
	}
	meta, _ := readLedgerRunMeta(t, root, runID)
	if meta.Branch != "feat/x" {
		t.Errorf("meta.Branch = %q, want feat/x", meta.Branch)
	}
}

// ---------------------------------------------------------------------------
// unknown action
// ---------------------------------------------------------------------------

func TestExecState_UnknownAction(t *testing.T) {
	root := t.TempDir()
	_, err := executeState(root, root, ExecuteStateIn{
		Action: "does-not-exist",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for unknown action")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Errorf("expected DomainError, got %T", err)
	}
}

// unknownActionTestRoot is a path that does not exist. Every dispatcher
// rejects an unknown action before it touches disk, so the cases below need
// no real filesystem. A handler that did read the root would fail loudly.
const unknownActionTestRoot = "/nonexistent/sdlc-unknown-action-test"

// TestUnknownAction_NamesBinaryAndAdvisesUpdate pins the error every tool
// dispatcher returns for an action the running binary does not know. A skill
// newer than the installed MCP server triggers it, so each error must name
// the binary's version and build commit and offer updating the plugin, while
// keeping the site's own valid-action list and advice. The table covers all
// seven dispatchers: dropping the version suffix or the update advice from
// any one of them fails that row.
func TestUnknownAction_NamesBinaryAndAdvisesUpdate(t *testing.T) {
	const bogus = "not-a-real-action"
	root := unknownActionTestRoot

	info := version.GetBuildInfo()
	if info.PluginVersion == "" || info.Commit == "" {
		t.Fatalf("build info must resolve a plugin version and a commit, got %+v", info)
	}
	wantSuffix := fmt.Sprintf("(sdlc v%s, commit %s)", info.PluginVersion, info.Commit)

	cases := []struct {
		name string
		call func() error
		// kind is the text between "unknown " and the quoted action.
		kind string
		// msgTail is the valid-action list the site already kept in its
		// message after the version suffix; "" when the site has none.
		msgTail string
		// adviceHas lists text of the site's existing "pass a valid action"
		// advice that must survive in the suggestion.
		adviceHas []string
	}{
		{
			name: "execute_state",
			call: func() error {
				_, err := executeState(root, root, ExecuteStateIn{Action: bogus}, fixedClock(testNow))
				return err
			},
			kind:      "action",
			adviceHas: []string{"execute_state's tool description", `"wave-start"`, `"task-done"`, `"ledger_status"`},
		},
		{
			name: "ship_state",
			call: func() error {
				_, err := shipState(root, root, ShipStateIn{Action: bogus}, fixedClock(testNow))
				return err
			},
			kind:      "ship_state action",
			adviceHas: []string{"begin-step", "deferred_resolve", "log-cli", "legacy aliases"},
		},
		{
			name: "plan_support",
			call: func() error {
				_, err := planSupportCore(root, root, PlanSupportIn{Action: bogus})
				return err
			},
			kind:      "action",
			msgTail:   " — valid actions: merge_results, material_snapshot, material_compare, openspec_appendix, openspec_instructions, openspec_stage, evidence_record, evidence_digest, evidence_get, preplan_context, preplan_check, preplan_write, verify_requirements_context",
			adviceHas: []string{"call plan_support again", "openspec_appendix", "evidence_get", "preplan_context", "preplan_check", "preplan_write", "verify_requirements_context"},
		},
		{
			name: "jira",
			call: func() error {
				// SkipConfigCheck bypasses the config-version gate, the only
				// filesystem read that runs before the action switch.
				_, err := jiraCore(root, JiraIn{Action: bogus, Key: "FOO", SkipConfigCheck: true}, true)
				return err
			},
			kind:      "jira action",
			adviceHas: []string{"jira's Action enum", `"validate-body"`},
		},
		{
			name: "learnings_log",
			call: func() error {
				_, err := learningsLog(root, LearningsLogIn{Action: bogus})
				return err
			},
			kind:      "learnings_log action",
			msgTail:   "; must be one of: append, read, remove, stats",
			adviceHas: []string{`"append"`, `"stats"`},
		},
		{
			name: "validate",
			call: func() error {
				_, err := validate(root, ValidateIn{Action: bogus})
				return err
			},
			kind:      "validate action",
			adviceHas: []string{"plan_format", "worktree_anchoring"},
		},
		{
			name: "migrate",
			call: func() error {
				_, err := migrate(root, MigrateIn{Action: bogus})
				return err
			},
			kind:      "migrate action",
			msgTail:   "; must be one of: config, import, layout",
			adviceHas: []string{`"config"`, `"layout"`},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.call()
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("expected *mcpserver.DomainError, got %T: %v", err, err)
			}

			wantMsg := fmt.Sprintf("unknown %s %q %s%s", c.kind, bogus, wantSuffix, c.msgTail)
			if de.Msg != wantMsg {
				t.Errorf("Msg = %q, want %q", de.Msg, wantMsg)
			}

			wants := append([]string{"not in the running binary", "update the sdlc plugin"}, c.adviceHas...)
			for _, want := range wants {
				if !strings.Contains(de.Suggestion, want) {
					t.Errorf("Suggestion omits %q: %s", want, de.Suggestion)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Helpers: deep merge
// ---------------------------------------------------------------------------

func TestExecDeepMerge(t *testing.T) {
	target := map[string]any{
		"key1": "val1",
		"arr":  []any{"a"},
		"nested": map[string]any{
			"n1": "v1",
		},
	}
	source := map[string]any{
		"key1": "overwritten",
		"arr":  []any{"b"},
		"nested": map[string]any{
			"n2": "v2",
		},
		"new": "value",
	}

	result := execDeepMerge(target, source).(map[string]any)

	if result["key1"] != "overwritten" {
		t.Error("scalar should overwrite")
	}
	arr := result["arr"].([]any)
	if len(arr) != 2 || arr[0] != "a" || arr[1] != "b" {
		t.Errorf("arrays should concatenate: %v", arr)
	}
	nested := result["nested"].(map[string]any)
	if nested["n1"] != "v1" || nested["n2"] != "v2" {
		t.Errorf("nested maps should merge: %v", nested)
	}
	if result["new"] != "value" {
		t.Error("new keys should appear")
	}
}

// ---------------------------------------------------------------------------
// Helpers: normalize task ID
// ---------------------------------------------------------------------------

func TestExecNormalizeTaskID(t *testing.T) {
	tests := []struct {
		input, want string
	}{
		{"T1", "1"},
		{"t2", "2"},
		{"T10", "10"},
		{"ABC", "ABC"},
		{"Tabc", "Tabc"},
		{"1", "1"},
	}
	for _, tt := range tests {
		got := execNormalizeTaskID(tt.input)
		if got != tt.want {
			t.Errorf("normalizeTaskID(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// gc: TTLDays=0 must pass through as immediate cutoff (Wave 10 fix)
// ---------------------------------------------------------------------------

func TestExecState_GC_TTLDaysZeroPassthrough(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a state file old enough to be GC-eligible with any positive TTL
	// but should be deleted immediately when TTL=0.
	createExecState(t, root, "stale-branch", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	// TTLDays=nil (not provided) should use config/default (7 days),
	// keeping the just-created file.
	result, err := executeState(root, root, ExecuteStateIn{
		Action:  "gc",
		TTLDays: nil, // not provided
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("gc with nil TTLDays: %v", err)
	}
	m := result.(map[string]any)
	if m["ttlDays"] != 7 {
		t.Errorf("nil TTLDays should resolve to default 7, got %v", m["ttlDays"])
	}

	// TTLDays=ptr(0) (explicitly zero) must pass through as immediate cutoff,
	// NOT fall through to the 7-day default. This is the Wave 10 fix:
	// "state.GC's TTL:0 now means immediate cutoff — pass it through
	// literally, never re-add a zero-value guard."
	result2, err := executeState(root, root, ExecuteStateIn{
		Action:  "gc",
		TTLDays: intPtr(0),
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("gc with TTLDays=0: %v", err)
	}
	m2 := result2.(map[string]any)
	if m2["ttlDays"] != 0 {
		t.Errorf("explicit TTLDays=0 should pass through as 0, got %v (zero-value guard re-added)", m2["ttlDays"])
	}
}

// gcBucketFiles returns the "file" (dry run) or base name (real run) of
// every entry in one execute/plan bucket list, sorted.
func gcBucketFiles(t *testing.T, list any) []string {
	t.Helper()
	var out []string
	switch v := list.(type) {
	case []any:
		for _, e := range v {
			out = append(out, e.(map[string]any)["file"].(string))
		}
	case []string:
		for _, p := range v {
			out = append(out, filepath.Base(p))
		}
	default:
		t.Fatalf("unexpected bucket list type %T", list)
	}
	sort.Strings(out)
	return out
}

// TestExecState_GC_DryRunMatchesRealRun pins that gc's dry run predicts
// exactly what the real run deletes. A live branch with two TTL-expired
// execute files keeps only its newest one; before the shared
// state.ClassifyGCFile rule, the dry run kept both ("branch-exists").
func TestExecState_GC_DryRunMatchesRealRun(t *testing.T) {
	root := t.TempDir()
	runsDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	files := map[string]time.Duration{
		"execute-feat-x-20260101T000000Z.json": 20 * 24 * time.Hour, // older, past TTL
		"execute-feat-x-20260102T000000Z.json": 10 * 24 * time.Hour, // newest, past TTL
		"plan-feat-x-20260103T000000Z.json":    1 * time.Hour,       // fresh
	}
	for name, age := range files {
		p := filepath.Join(runsDir, name)
		if err := os.WriteFile(p, []byte(`{"branch":"feat/x"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// root is not a git repo, so every branch counts as live.
	dry, err := executeState(root, root, ExecuteStateIn{Action: "gc", TTLDays: intPtr(7), DryRun: true}, time.Now)
	if err != nil {
		t.Fatalf("gc dry run: %v", err)
	}
	dm := dry.(map[string]any)
	dryExec := dm["execute"].(map[string]any)
	dryPlan := dm["plan"].(map[string]any)

	wantReasons := map[string]string{
		"execute-feat-x-20260101T000000Z.json": state.GCReasonStaleSuperseded,
		"execute-feat-x-20260102T000000Z.json": state.GCReasonBranchExists,
		"plan-feat-x-20260103T000000Z.json":    state.GCReasonTTLFresh,
	}
	for _, bucket := range []map[string]any{dryExec, dryPlan} {
		for _, key := range []string{"deleted", "kept"} {
			for _, e := range bucket[key].([]any) {
				m := e.(map[string]any)
				if want := wantReasons[m["file"].(string)]; m["reason"] != want {
					t.Errorf("dry run %s reason = %v, want %s", m["file"], m["reason"], want)
				}
			}
		}
	}
	for name := range files {
		if _, err := os.Stat(filepath.Join(runsDir, name)); err != nil {
			t.Fatalf("dry run removed %s: %v", name, err)
		}
	}

	realRun, err := executeState(root, root, ExecuteStateIn{Action: "gc", TTLDays: intPtr(7)}, time.Now)
	if err != nil {
		t.Fatalf("gc real run: %v", err)
	}
	rm := realRun.(map[string]any)
	realExec := rm["execute"].(map[string]any)
	realPlan := rm["plan"].(map[string]any)

	for _, c := range []struct {
		label     string
		dry, real any
	}{
		{"execute deleted", dryExec["deleted"], realExec["deleted"]},
		{"execute kept", dryExec["kept"], realExec["kept"]},
		{"plan deleted", dryPlan["deleted"], realPlan["deleted"]},
		{"plan kept", dryPlan["kept"], realPlan["kept"]},
	} {
		d, r := gcBucketFiles(t, c.dry), gcBucketFiles(t, c.real)
		if strings.Join(d, ",") != strings.Join(r, ",") {
			t.Errorf("%s: dry run %v, real run %v", c.label, d, r)
		}
	}
}

// TestExecGCDryRun_GoneBranchFreshFileDeleted pins the gone-branch case the
// old dry run got wrong: a TTL-fresh file of a deleted branch is deleted by
// the real run, so the dry run must predict it with reason branch-gone.
func TestExecGCDryRun_GoneBranchFreshFileDeleted(t *testing.T) {
	stateDir := t.TempDir()
	name := "execute-gone-20260101T000000Z.json"
	p := filepath.Join(stateDir, name)
	if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := testNow.Add(-time.Hour)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}

	res, err := execGCDryRun(stateDir, 7, func(string) bool { return false }, fixedClock(testNow))
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	deleted := res.(map[string]any)["execute"].(map[string]any)["deleted"].([]any)
	if len(deleted) != 1 {
		t.Fatalf("deleted = %v, want the one fresh file of the gone branch", deleted)
	}
	if got := deleted[0].(map[string]any)["reason"]; got != state.GCReasonBranchGone {
		t.Errorf("reason = %v, want %s", got, state.GCReasonBranchGone)
	}
}

// ---------------------------------------------------------------------------
// execReapRunDirectories: ledger/ subdirectories swept individually (F-rerun-3)
// ---------------------------------------------------------------------------

// mkRunDir creates a directory at path (including parents) with the given mtime.
func mkRunDir(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

// TestExecReapRunDirectories_SkipsLedgerAsTopLevelEntry proves the top-level
// loop never treats "ledger" as a single per-run directory to RemoveAll —
// which, before the fix, could wipe every run's ledger data at once whenever
// the ledger/ directory's own mtime crossed the TTL.
func TestExecReapRunDirectories_SkipsLedgerAsTopLevelEntry(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	clock := fixedClock(testNow)
	stale := testNow.Add(-30 * 24 * time.Hour)

	// A stale top-level "ledger" directory that, under the old logic, would
	// be wiped wholesale by RemoveAll — even though it holds subdirectories
	// belonging to live runs.
	mkRunDir(t, filepath.Join(stateDir, "ledger"), stale)

	result := execReapRunDirectories(stateDir, 7, false, clock)

	deleted := result["deleted"].([]any)
	kept := result["kept"].([]any)
	for _, e := range append(append([]any{}, deleted...), kept...) {
		m := e.(map[string]any)
		if m["dir"] == "ledger" {
			t.Fatalf("top-level loop must skip 'ledger' entirely, found it in result: %v", m)
		}
	}
	if _, err := os.Stat(filepath.Join(stateDir, "ledger")); err != nil {
		t.Fatalf("ledger/ directory itself must never be removed by the top-level loop: %v", err)
	}
}

// TestExecReapRunDirectories_LedgerChildrenSweptIndividually verifies the
// dedicated second loop applies the same live-run and TTL rules per ledger
// child directory, and that a stale top-level RemoveAll can no longer wipe
// live ledger subdirectories.
func TestExecReapRunDirectories_LedgerChildrenSweptIndividually(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	clock := fixedClock(testNow)
	stale := testNow.Add(-30 * 24 * time.Hour)
	fresh := testNow.Add(-1 * time.Hour)

	liveRunID := "20250601T000000"
	staleRunID := "20250501T000000"
	freshRunID := "20250601T110000"

	// A live execute state file whose startedAt (once stripped of non
	// [0-9T] characters) matches liveRunID.
	createExecState(t, root, "live-branch", map[string]any{
		"startedAt": "2025-06-01T00:00:00Z",
	})

	// Live run's ledger subdir is stale by mtime but must be kept because a
	// matching state file exists.
	mkRunDir(t, filepath.Join(stateDir, "ledger", liveRunID), stale)
	// Stale run's ledger subdir has no matching state file and is past TTL —
	// must be removed individually, without touching ledger/ itself.
	mkRunDir(t, filepath.Join(stateDir, "ledger", staleRunID), stale)
	// TTL-fresh ledger subdir has no matching state file either, but must be
	// kept regardless because it's within the TTL window.
	mkRunDir(t, filepath.Join(stateDir, "ledger", freshRunID), fresh)

	// Creating children just bumped ledger/'s own mtime — force it stale
	// again so this test directly reproduces F-rerun-3: a stale top-level
	// ledger/ mtime must never RemoveAll the whole tree.
	if err := os.Chtimes(filepath.Join(stateDir, "ledger"), stale, stale); err != nil {
		t.Fatalf("chtimes ledger dir: %v", err)
	}

	result := execReapRunDirectories(stateDir, 7, false, clock)

	ledger, ok := result["ledger"].(map[string]any)
	if !ok {
		t.Fatalf("result must contain a 'ledger' key with deleted/kept structure, got: %v", result)
	}

	deletedDirs := map[string]string{}
	for _, e := range ledger["deleted"].([]any) {
		m := e.(map[string]any)
		deletedDirs[m["dir"].(string)] = m["reason"].(string)
	}
	keptDirs := map[string]string{}
	for _, e := range ledger["kept"].([]any) {
		m := e.(map[string]any)
		keptDirs[m["dir"].(string)] = m["reason"].(string)
	}

	if reason, ok := deletedDirs[staleRunID]; !ok || reason != "stale+state-file-gone" {
		t.Errorf("stale ledger subdir with no matching state file should be deleted, got deleted=%v kept=%v", deletedDirs, keptDirs)
	}
	if reason, ok := keptDirs[liveRunID]; !ok || reason != "state-file-exists" {
		t.Errorf("live run's ledger subdir should be kept as state-file-exists, got deleted=%v kept=%v", deletedDirs, keptDirs)
	}
	if reason, ok := keptDirs[freshRunID]; !ok || reason != "ttl-fresh" {
		t.Errorf("TTL-fresh ledger subdir should be kept regardless of state file match, got deleted=%v kept=%v", deletedDirs, keptDirs)
	}

	// Verify actual filesystem state matches the report.
	if _, err := os.Stat(filepath.Join(stateDir, "ledger", staleRunID)); !os.IsNotExist(err) {
		t.Errorf("stale ledger subdir should have been removed from disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "ledger", liveRunID)); err != nil {
		t.Errorf("live ledger subdir should remain on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "ledger", freshRunID)); err != nil {
		t.Errorf("fresh ledger subdir should remain on disk: %v", err)
	}
	// The ledger/ directory itself must never be removed as a unit.
	if _, err := os.Stat(filepath.Join(stateDir, "ledger")); err != nil {
		t.Errorf("ledger/ directory itself should remain on disk: %v", err)
	}
}

// TestExecReapRunDirectories_LedgerDryRun verifies dry-run mode reports
// ledger entries without touching the filesystem.
func TestExecReapRunDirectories_LedgerDryRun(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	clock := fixedClock(testNow)
	stale := testNow.Add(-30 * 24 * time.Hour)

	staleRunID := "20250501T000000"
	mkRunDir(t, filepath.Join(stateDir, "ledger", staleRunID), stale)

	result := execReapRunDirectories(stateDir, 7, true, clock)

	ledger := result["ledger"].(map[string]any)
	deleted := ledger["deleted"].([]any)
	if len(deleted) != 1 {
		t.Fatalf("dry-run should report the stale ledger subdir as deleted, got: %v", deleted)
	}
	m := deleted[0].(map[string]any)
	if m["dir"] != staleRunID {
		t.Errorf("dry-run deleted entry dir = %v, want %v", m["dir"], staleRunID)
	}
	if m["reason"] != "stale+state-file-gone" {
		t.Errorf("dry-run deleted entry reason = %v, want stale+state-file-gone", m["reason"])
	}

	// Dry-run must not touch the filesystem.
	if _, err := os.Stat(filepath.Join(stateDir, "ledger", staleRunID)); err != nil {
		t.Errorf("dry-run must not remove anything from disk: %v", err)
	}
}

// TestExecReapRunDirectories_LedgerKeyPresentWhenStateDirMissing verifies the
// "ledger" key is present with the deleted/kept structure even on the
// early-return path taken when stateDir does not exist yet (e.g. GC run
// before any execution has happened). Downstream consumers (Task 21) pass
// this result through unconditionally, so the shape must never omit the key.
func TestExecReapRunDirectories_LedgerKeyPresentWhenStateDirMissing(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir) // never created
	clock := fixedClock(testNow)

	result := execReapRunDirectories(stateDir, 7, false, clock)

	ledger, ok := result["ledger"].(map[string]any)
	if !ok {
		t.Fatalf("result must contain a 'ledger' key even when stateDir is missing, got: %v", result)
	}
	if deleted, ok := ledger["deleted"].([]any); !ok || len(deleted) != 0 {
		t.Errorf("ledger.deleted should be an empty slice, got: %v", ledger["deleted"])
	}
	if kept, ok := ledger["kept"].([]any); !ok || len(kept) != 0 {
		t.Errorf("ledger.kept should be an empty slice, got: %v", ledger["kept"])
	}
}

// ---------------------------------------------------------------------------
// Narration: wave-start
// ---------------------------------------------------------------------------

func TestExecState_WaveStart_Narration(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"Build API","description":"desc","complexity":"Standard"},{"id":"2","name":"Write tests","description":"desc","complexity":"Trivial"}]`
	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if !strings.Contains(m.Summary, "Wave 1 started with 2 tasks") {
		t.Errorf("Summary = %q, want contains 'Wave 1 started with 2 tasks'", m.Summary)
	}
	if m.Display == "" {
		t.Error("expected non-empty Display (full detail)")
	}
	if !strings.Contains(m.Display, "Wave 1") {
		t.Errorf("Display = %q, want contains 'Wave 1'", m.Display)
	}
	if m.Next == nil {
		t.Fatal("expected Next action")
	}
	if m.Next.EtaSeconds <= 0 {
		t.Errorf("Next.EtaSeconds = %d, want > 0", m.Next.EtaSeconds)
	}
	if m.Next.EtaBasis == "" {
		t.Error("expected non-empty Next.EtaBasis")
	}
}

func TestExecState_WaveStart_Concise(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"Task A","description":"desc","complexity":"Complex"}]`
	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "run-1",
		Detail:    "concise",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start concise: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if m.Summary == "" {
		t.Error("expected Summary even in concise mode")
	}
	if m.Display != "" {
		t.Errorf("Display = %q, want empty in concise mode", m.Display)
	}
}

func TestExecState_WaveStart_NoTasksJSON(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-start no tasks: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if !strings.Contains(m.Summary, "0 tasks") {
		t.Errorf("Summary = %q, want contains '0 tasks'", m.Summary)
	}
	if m.RunID != "" {
		t.Errorf("RunID = %q, want empty when no tasksJson", m.RunID)
	}
}

func TestExecState_WaveStart_InvalidDetail(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start",
		Branch: "feat/test",
		Wave:   intPtr(1),
		Detail: "verbose",
	}, clock)
	if err == nil {
		t.Fatal("expected DomainError for invalid detail")
	}
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Errorf("err = %T, want *DomainError", err)
	}
}

// ---------------------------------------------------------------------------
// Narration: wave-done
// ---------------------------------------------------------------------------

func TestExecState_WaveDone_Narration(t *testing.T) {
	root := t.TempDir()
	startTime := testNow
	clock := fixedClock(startTime.Add(7 * time.Minute))

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": startTime.UTC().Format(time.RFC3339),
		"waves": []any{
			map[string]any{
				"number":    1,
				"status":    "in_progress",
				"startedAt": startTime.UTC().Format(time.RFC3339),
				"tasks": []any{
					map[string]any{"id": "T1", "name": "Task 1", "complexity": "Standard", "status": "completed"},
					map[string]any{"id": "T2", "name": "Task 2", "complexity": "Standard", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-done: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if !strings.Contains(m.Summary, "Wave 1 done") {
		t.Errorf("Summary = %q, want contains 'Wave 1 done'", m.Summary)
	}
	if !strings.Contains(m.Summary, "2/2 tasks succeeded") {
		t.Errorf("Summary = %q, want contains '2/2 tasks succeeded'", m.Summary)
	}
	if m.Display == "" {
		t.Error("expected non-empty Display")
	}
	if m.Timing == nil {
		t.Fatal("expected Timing info")
	}
	if m.Timing.StepSeconds <= 0 {
		t.Errorf("Timing.StepSeconds = %d, want > 0", m.Timing.StepSeconds)
	}
	if m.Timing.PipelineSeconds <= 0 {
		t.Errorf("Timing.PipelineSeconds = %d, want > 0", m.Timing.PipelineSeconds)
	}
	if m.Next == nil {
		t.Fatal("expected Next action")
	}
	if !strings.Contains(m.Next.Instruction, "wave-commit") {
		t.Errorf("Next.Instruction = %q, want contains 'wave-commit'", m.Next.Instruction)
	}
	if m.Next.ID != "wave-2" {
		t.Errorf("Next.ID = %q, want wave-2", m.Next.ID)
	}
}

func TestExecState_WaveDone_RecordsTiming(t *testing.T) {
	root := t.TempDir()
	startTime := testNow
	doneTime := startTime.Add(5 * time.Minute)
	clock := fixedClock(doneTime)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number":    1,
				"status":    "in_progress",
				"startedAt": startTime.UTC().Format(time.RFC3339),
				"tasks": []any{
					map[string]any{"id": "T1", "complexity": "Complex", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-done: %v", err)
	}

	// Verify timing was recorded to TimingsStore under bucket key.
	timingsPath := filepath.Join(root, paths.DataDir, "timings.json")
	raw, err := os.ReadFile(timingsPath)
	if err != nil {
		t.Fatalf("read timings.json: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "wave:complex") {
		t.Errorf("timings.json = %s, want to contain 'wave:complex' key", content)
	}
}

func TestExecState_WaveDone_Concise(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow.Add(3 * time.Minute))

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number":    1,
				"status":    "in_progress",
				"startedAt": testNow.UTC().Format(time.RFC3339),
				"tasks":     []any{},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-done",
		Branch: "feat/test",
		Wave:   intPtr(1),
		Detail: "concise",
	}, clock)
	if err != nil {
		t.Fatalf("wave-done concise: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if m.Summary == "" {
		t.Error("expected Summary in concise mode")
	}
	if m.Display != "" {
		t.Errorf("Display = %q, want empty in concise mode", m.Display)
	}
}

// ---------------------------------------------------------------------------
// Narration: wave-fail
// ---------------------------------------------------------------------------

func TestExecState_WaveFail_Narration(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-fail",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		ErrorText: "agent crashed",
	}, clock)
	if err != nil {
		t.Fatalf("wave-fail: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if !strings.Contains(m.Summary, "Wave 1 failed (failure)") {
		t.Errorf("Summary = %q, want contains 'Wave 1 failed (failure)'", m.Summary)
	}
	if !strings.Contains(m.Summary, "agent crashed") {
		t.Errorf("Summary = %q, want contains 'agent crashed'", m.Summary)
	}
}

func TestExecState_WaveFail_Timeout(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:   "wave-fail",
		Branch:   "feat/test",
		Wave:     intPtr(1),
		TimedOut: true,
	}, clock)
	if err != nil {
		t.Fatalf("wave-fail timeout: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if !strings.Contains(m.Summary, "timeout") {
		t.Errorf("Summary = %q, want contains 'timeout'", m.Summary)
	}
}

// ---------------------------------------------------------------------------
// Narration: task-done
// ---------------------------------------------------------------------------

func TestExecState_TaskDone_Narration(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "in_progress",
				"tasks": []any{
					map[string]any{"id": "T1", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:     "task-done",
		Branch:     "feat/test",
		Wave:       intPtr(1),
		TaskID:     "T2",
		TaskName:   "Second task",
		Complexity: "Standard",
	}, clock)
	if err != nil {
		t.Fatalf("task-done: %v", err)
	}

	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	if !strings.Contains(m.Summary, "Task T2 done") {
		t.Errorf("Summary = %q, want contains 'Task T2 done'", m.Summary)
	}
	// After adding T2, wave has T1 (completed) + T2 (completed) = 2 tasks, 2 completed
	if !strings.Contains(m.Summary, "2/2 reported") {
		t.Errorf("Summary = %q, want contains '2/2 reported'", m.Summary)
	}
}

// ---------------------------------------------------------------------------
// Narration: task-fail
// ---------------------------------------------------------------------------

func TestExecState_TaskFail_Narration(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "in_progress",
				"tasks": []any{
					map[string]any{"id": "T1", "status": "completed"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "task-fail",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TaskID:    "T2",
		ErrorText: "compilation error",
	}, clock)
	if err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	m, ok := result.(ExecTaskNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecTaskNarrationOut", result)
	}
	if !strings.Contains(m.Summary, "Task T2 failed") {
		t.Errorf("Summary = %q, want contains 'Task T2 failed'", m.Summary)
	}
	if !strings.Contains(m.Summary, "1 failed") {
		t.Errorf("Summary = %q, want contains '1 failed'", m.Summary)
	}
}

func TestExecState_TaskFail_Skipped_Narration(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "in_progress",
				"tasks":  []any{},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:     "task-fail",
		Branch:     "feat/test",
		Wave:       intPtr(1),
		TaskID:     "T3",
		SkippedDep: true,
	}, clock)
	if err != nil {
		t.Fatalf("task-fail skipped: %v", err)
	}

	m := result.(ExecTaskNarrationOut)
	if !strings.Contains(m.Summary, "Task T3 skipped") {
		t.Errorf("Summary = %q, want contains 'Task T3 skipped'", m.Summary)
	}
}

// ---------------------------------------------------------------------------
// Narration helpers
// ---------------------------------------------------------------------------

func TestExecMaxComplexityFromTasks(t *testing.T) {
	tests := []struct {
		tasks []any
		want  string
	}{
		{nil, ""},
		{[]any{map[string]any{"complexity": "Trivial"}}, "Trivial"},
		{[]any{
			map[string]any{"complexity": "Trivial"},
			map[string]any{"complexity": "Complex"},
		}, "Complex"},
		{[]any{
			map[string]any{"complexity": "Standard"},
			map[string]any{"complexity": "Trivial"},
		}, "Standard"},
		{[]any{map[string]any{"complexity": "unknown"}}, ""},
	}
	for _, tt := range tests {
		got := execMaxComplexityFromTasks(tt.tasks)
		if got != tt.want {
			t.Errorf("execMaxComplexityFromTasks(%v) = %q, want %q", tt.tasks, got, tt.want)
		}
	}
}

func TestWaveComplexityBucket(t *testing.T) {
	tests := []struct {
		complexity string
		want       string
	}{
		{"Trivial", "wave:trivial"},
		{"Standard", "wave:standard"},
		{"Complex", "wave:complex"},
		{"", "wave:unknown"},
		{"invalid", "wave:unknown"},
	}
	for _, tt := range tests {
		got := waveComplexityBucket(tt.complexity)
		if got != tt.want {
			t.Errorf("waveComplexityBucket(%q) = %q, want %q", tt.complexity, got, tt.want)
		}
	}
}

func TestExecCountWaveOutcomes(t *testing.T) {
	w := map[string]any{
		"tasks": []any{
			map[string]any{"id": "1", "status": "completed"},
			map[string]any{"id": "2", "status": "completed"},
			map[string]any{"id": "3", "status": "failed"},
			map[string]any{"id": "4", "status": "skipped-dependency"},
		},
	}
	completed, failed, total := execCountWaveOutcomes(w)
	if completed != 2 {
		t.Errorf("completed = %d, want 2", completed)
	}
	if failed != 2 {
		t.Errorf("failed = %d, want 2", failed)
	}
	if total != 4 {
		t.Errorf("total = %d, want 4", total)
	}
}

func TestExecWaveETA_FallbackToStatic(t *testing.T) {
	// nil store: should return static estimate.
	sec, basis := execWaveETA(nil, "wave:standard")
	if sec != 300 {
		t.Errorf("ETA seconds = %d, want 300", sec)
	}
	if basis != "static estimate" {
		t.Errorf("basis = %q, want 'static estimate'", basis)
	}
}

func TestExecDetailLevel(t *testing.T) {
	if got := execDetailLevel(ExecuteStateIn{Detail: "concise"}); got != "concise" {
		t.Errorf("got %q, want concise", got)
	}
	if got := execDetailLevel(ExecuteStateIn{Detail: "full"}); got != "full" {
		t.Errorf("got %q, want full", got)
	}
	if got := execDetailLevel(ExecuteStateIn{Detail: ""}); got != "full" {
		t.Errorf("got %q, want full (default)", got)
	}
}

func TestExecValidateDetail(t *testing.T) {
	if err := execValidateDetail(ExecuteStateIn{Detail: ""}); err != nil {
		t.Errorf("empty detail should be valid: %v", err)
	}
	if err := execValidateDetail(ExecuteStateIn{Detail: "concise"}); err != nil {
		t.Errorf("concise should be valid: %v", err)
	}
	if err := execValidateDetail(ExecuteStateIn{Detail: "full"}); err != nil {
		t.Errorf("full should be valid: %v", err)
	}
	if err := execValidateDetail(ExecuteStateIn{Detail: "verbose"}); err == nil {
		t.Error("verbose should be invalid")
	}
}

// ---------------------------------------------------------------------------
// wave-progress: lastCompletedTask pass-through
// ---------------------------------------------------------------------------

func TestExecState_WaveProgress_LastCompletedTask(t *testing.T) {
	root := t.TempDir()

	// Write with lastCompletedTask.
	_, err := executeState(root, root, ExecuteStateIn{
		Action:            "wave-progress",
		RunID:             "run-1",
		TaskID:            "T1",
		Phase:             "editing",
		LastCompletedTask: "T0",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress write: %v", err)
	}

	// Read and verify.
	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "wave-progress",
		RunID:        "run-1",
		ReadProgress: true,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress read: %v", err)
	}

	// The result is a *wave.Progress; extract via JSON round-trip.
	raw := fmt.Sprintf("%v", result)
	if !strings.Contains(raw, "T0") {
		t.Errorf("progress = %v, want to contain lastCompletedTask 'T0'", result)
	}
}

// ---------------------------------------------------------------------------
// log-cli
// ---------------------------------------------------------------------------

func TestExecState_LogCLI_AppendsEvidence(t *testing.T) {
	root := t.TempDir()

	result, err := executeState(root, root, ExecuteStateIn{
		Action:      "log-cli",
		Branch:      "feat/test",
		Wave:        intPtr(2),
		CLICommand:  "go test ./...",
		CLIExitCode: 0,
		CLIOutput:   "ok  	github.com/example/pkg	0.5s",
	}, fixedClock(testNow))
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
	line := strings.TrimSpace(string(b))
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("unmarshal evidence entry: %v (line=%q)", err, line)
	}
	if entry.Pipeline != "execute" {
		t.Errorf("Pipeline = %q, want execute", entry.Pipeline)
	}
	if entry.Branch != "feat/test" {
		t.Errorf("Branch = %q, want feat/test", entry.Branch)
	}
	if entry.Wave == nil || *entry.Wave != 2 {
		t.Errorf("Wave = %v, want 2", entry.Wave)
	}
	if entry.Command != "go test ./..." {
		t.Errorf("Command = %q, want %q", entry.Command, "go test ./...")
	}
	if entry.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", entry.ExitCode)
	}
	if !strings.Contains(entry.OutputHead, "ok") {
		t.Errorf("OutputHead = %q, want to contain command output", entry.OutputHead)
	}
}

func TestExecState_LogCLI_BranchFallsBackToCurrent(t *testing.T) {
	root := t.TempDir()

	cmd := exec.Command("git", "init")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action:      "log-cli",
		CLICommand:  "echo hi",
		CLIExitCode: 0,
		CLIOutput:   "hi",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("log-cli without explicit branch: %v", err)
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
	if entry.Branch == "" {
		t.Error("expected Branch to fall back to the current git branch, got empty string")
	}
}

// TestExecState_LogCLI_EmptyCommandFails verifies that log-cli requires
// a non-empty cliCommand field and returns a DomainError with a Suggestion.
func TestExecState_LogCLI_EmptyCommandFails(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action:      "log-cli",
		Branch:      "feat/test",
		CLIExitCode: 0,
		CLIOutput:   "some output",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for empty cliCommand")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected *mcpserver.DomainError, got %T: %v", err, err)
	}
	if de.Suggestion == "" {
		t.Error("expected non-empty Suggestion on DomainError")
	}
}

// TestExecState_LogCLI_AppendFailure forces appendCLIEvidence to fail (a
// regular file sits where the evidence directory must be created) and
// confirms the handler wraps it as an *mcpserver.InfraError with a
// "log-cli: " prefixed message, matching the wrapping convention used by
// every other action in this dispatcher.
func TestExecState_LogCLI_AppendFailure(t *testing.T) {
	root := t.TempDir()

	evidenceDir := filepath.Join(root, paths.DataDir, "evidence")
	if err := os.MkdirAll(filepath.Dir(evidenceDir), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	// Pre-create a regular file where the "evidence" directory must go, so
	// os.MkdirAll inside appendCLIEvidence fails.
	if err := os.WriteFile(evidenceDir, []byte("not a directory"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action:      "log-cli",
		Branch:      "feat/test",
		CLICommand:  "go build ./...",
		CLIExitCode: 1,
	}, fixedClock(testNow))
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

// ---------------------------------------------------------------------------
// decide
// ---------------------------------------------------------------------------

func TestExecState_Decide_MissingDecideType(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/decide", map[string]any{
		"branch": "feat/decide",
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:         "decide",
		Branch:         "feat/decide",
		DecideID:       "no-real-fs-git-in-tests",
		DecideDecision: "override",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing decideType")
	}
	domainErr, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if domainErr.Suggestion == "" {
		t.Error("expected a Suggestion on the DomainError")
	}
}

func TestExecState_Decide_MissingID(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/decide", map[string]any{
		"branch": "feat/decide",
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:         "decide",
		Branch:         "feat/decide",
		DecideType:     "guardrail",
		DecideDecision: "override",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing id")
	}
	domainErr, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if domainErr.Suggestion == "" {
		t.Error("expected a Suggestion on the DomainError")
	}
}

// TestExecState_Decide_RejectsUnknownType pins the runtime enum check on
// decideType: any value other than "guardrail" is a DomainError and nothing
// is appended to guardrailDecisions. The report only reads entries whose
// decideType is "guardrail", so a typo would be stored and then ignored.
func TestExecState_Decide_RejectsUnknownType(t *testing.T) {
	for _, bad := range []string{"guardrails", "Guardrail", " guardrail"} {
		t.Run(bad, func(t *testing.T) {
			root := t.TempDir()
			createExecState(t, root, "feat/decide", map[string]any{
				"branch": "feat/decide",
			})

			_, err := executeState(root, root, ExecuteStateIn{
				Action:         "decide",
				Branch:         "feat/decide",
				DecideType:     bad,
				DecideID:       "no-real-fs-git-in-tests",
				DecideDecision: "override",
			}, fixedClock(testNow))
			if err == nil {
				t.Fatal("expected error for unknown decideType")
			}
			domainErr, ok := err.(*mcpserver.DomainError)
			if !ok {
				t.Fatalf("expected DomainError, got %T: %v", err, err)
			}
			if want := fmt.Sprintf(`decideType must be "guardrail"; got %q`, bad); !strings.Contains(domainErr.Msg, want) {
				t.Errorf("Msg = %q, want it to contain %q", domainErr.Msg, want)
			}
			if domainErr.Suggestion == "" {
				t.Error("expected a Suggestion on the DomainError")
			}

			st, findErr := state.Find(root, "execute", "feat/decide")
			if findErr != nil || st == nil {
				t.Fatalf("find state: %v", findErr)
			}
			if got, ok := st.Data["guardrailDecisions"]; ok {
				t.Errorf("guardrailDecisions = %v, want absent after a rejected decide", got)
			}
		})
	}
}

// TestExecState_Decide_RejectsUnknownDecision pins the runtime enum check on
// decideDecision: a value outside override|harden|cancel|fix is a
// DomainError and nothing is appended to guardrailDecisions.
func TestExecState_Decide_RejectsUnknownDecision(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/decide", map[string]any{
		"branch": "feat/decide",
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:         "decide",
		Branch:         "feat/decide",
		DecideType:     "guardrail",
		DecideID:       "no-real-fs-git-in-tests",
		DecideDecision: "approve",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for unknown decideDecision")
	}
	domainErr, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if !strings.Contains(domainErr.Msg, `decideDecision must be one of override, harden, cancel, fix; got "approve"`) {
		t.Errorf("Msg = %q, want the enum and the bad value", domainErr.Msg)
	}
	if domainErr.Suggestion == "" {
		t.Error("expected a Suggestion on the DomainError")
	}

	st, findErr := state.Find(root, "execute", "feat/decide")
	if findErr != nil || st == nil {
		t.Fatalf("find state: %v", findErr)
	}
	if got, ok := st.Data["guardrailDecisions"]; ok {
		t.Errorf("guardrailDecisions = %v, want absent after a rejected decide", got)
	}
}

func TestExecState_Decide_SingleCall(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/decide", map[string]any{
		"branch": "feat/decide",
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:         "decide",
		Branch:         "feat/decide",
		DecideType:     "guardrail",
		DecideID:       "no-real-fs-git-in-tests",
		DecideDecision: "override",
		DecideReason:   "one-off exception approved by reviewer",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out, ok := result.(ExecDecideOut)
	if !ok {
		t.Fatalf("expected ExecDecideOut, got %T", result)
	}
	if !out.OK {
		t.Error("expected OK=true")
	}
	if out.Action != "decide" {
		t.Errorf("expected Action=decide, got %q", out.Action)
	}
	if out.Next == "" {
		t.Error("expected a non-empty Next")
	}

	data := readExecState(t, root, "feat/decide")
	decisions, _ := data["guardrailDecisions"].([]any)
	if len(decisions) != 1 {
		t.Fatalf("expected 1 guardrail decision in state, got %d", len(decisions))
	}
	decision, ok := decisions[0].(map[string]any)
	if !ok {
		t.Fatalf("expected decision entry to be a map, got %T", decisions[0])
	}
	if decision["decideType"] != "guardrail" {
		t.Errorf("expected decideType %q, got %v", "guardrail", decision["decideType"])
	}
	if decision["id"] != "no-real-fs-git-in-tests" {
		t.Errorf("expected id %q, got %v", "no-real-fs-git-in-tests", decision["id"])
	}
	if decision["decision"] != "override" {
		t.Errorf("expected decision %q, got %v", "override", decision["decision"])
	}
	if decision["reason"] != "one-off exception approved by reviewer" {
		t.Errorf("expected reason %q, got %v", "one-off exception approved by reviewer", decision["reason"])
	}
}

func TestExecState_Decide_AccumulatesAcrossCalls(t *testing.T) {
	root := t.TempDir()
	createExecState(t, root, "feat/decide", map[string]any{
		"branch": "feat/decide",
	})

	for i, id := range []string{"guardrail-a", "guardrail-b", "guardrail-c"} {
		result, err := executeState(root, root, ExecuteStateIn{
			Action:         "decide",
			Branch:         "feat/decide",
			DecideType:     "guardrail",
			DecideID:       id,
			DecideDecision: "harden",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("unexpected error on call %d: %v", i, err)
		}
		if _, ok := result.(ExecDecideOut); !ok {
			t.Fatalf("call %d: expected ExecDecideOut, got %T", i, result)
		}
	}

	data := readExecState(t, root, "feat/decide")
	decisions, _ := data["guardrailDecisions"].([]any)
	if len(decisions) != 3 {
		t.Fatalf("expected 3 accumulated decisions, got %d", len(decisions))
	}
	// Never overwritten: each entry keeps its own distinct id.
	first, _ := decisions[0].(map[string]any)
	third, _ := decisions[2].(map[string]any)
	if first["id"] != "guardrail-a" {
		t.Errorf("expected first decision id %q, got %v", "guardrail-a", first["id"])
	}
	if third["id"] != "guardrail-c" {
		t.Errorf("expected third decision id %q, got %v", "guardrail-c", third["id"])
	}
}

func TestExecState_Decide_UnknownBranch(t *testing.T) {
	root := t.TempDir()

	_, err := executeState(root, root, ExecuteStateIn{
		Action:         "decide",
		Branch:         "feat/does-not-exist",
		DecideType:     "guardrail",
		DecideID:       "some-guardrail",
		DecideDecision: "cancel",
	}, fixedClock(testNow))
	if err == nil {
		t.Fatal("expected error for missing state file")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Fatalf("expected DataError, got %T: %v", err, err)
	}
}

// ---------------------------------------------------------------------------
// wave-start: pre-write validation and plan cross-check
// ---------------------------------------------------------------------------

// TestExecState_WaveStart_DropsInvalidTasksJson verifies that non-map entries
// and empty-id entries in tasksJson are dropped with a warning, and that
// taskCount in the summary reflects only the valid tasks.
func TestExecState_WaveStart_DropsInvalidTasksJson(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	// 5 entries: 1 valid, 1 non-map (string), 1 non-map (number),
	// 1 map with empty id, 1 map with missing id key.
	tasksJSON := `[
		{"id":"T1","name":"Valid Task","description":"ok"},
		"not a map",
		42,
		{"id":"","name":"Empty ID"},
		{"name":"No ID field"}
	]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-drop",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}

	// Only 1 valid task should have produced a fact sheet.
	if len(m.FactSheets) != 1 {
		t.Errorf("factSheets count = %d, want 1", len(m.FactSheets))
	}

	// Summary should report 1 task, not 5.
	want := "Wave 1 started with 1 tasks."
	if m.Summary != want {
		t.Errorf("Summary = %q, want %q", m.Summary, want)
	}

	// Should have a warning about 4 dropped entries.
	foundDropWarning := false
	for _, w := range m.Warnings {
		if strings.Contains(w, "dropped 4 entries") {
			foundDropWarning = true
			break
		}
	}
	if !foundDropWarning {
		t.Errorf("expected warning about 4 dropped entries, got warnings: %v", m.Warnings)
	}
}

// TestExecState_WaveStart_PlanCrossCheck verifies that a name mismatch
// between tasksJson and the plan headings produces a warning.
func TestExecState_WaveStart_PlanCrossCheck(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	// Write a plan file with a task heading.
	planPath := filepath.Join(root, "plan.md")
	writeFile(t, planPath, `## Tasks

### Task 1: Correct Name

**Complexity:** Standard
**Risk:** Low
**Files:** a.go
**Depends on:** none
`)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"planPath":  planPath,
		"waves":     []any{},
		"context":   map[string]any{},
	})

	// tasksJson has a different name for task 1.
	tasksJSON := `[{"id":"1","name":"Wrong Name","description":"mismatch test"}]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-xcheck",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}

	// Should have a warning about the name mismatch.
	foundMismatch := false
	for _, w := range m.Warnings {
		if strings.Contains(w, "does not match plan heading") {
			foundMismatch = true
			break
		}
	}
	if !foundMismatch {
		t.Errorf("expected plan cross-check warning, got warnings: %v", m.Warnings)
	}
}

// TestExecState_WaveStart_PlanCrossCheckSkipsMissingPlan verifies that the
// plan cross-check silently skips when no planPath is recorded.
func TestExecState_WaveStart_PlanCrossCheckSkipsMissingPlan(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"1","name":"Any Name","description":"no plan to check"}]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-noplan",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}

	// No mismatch warnings expected.
	for _, w := range m.Warnings {
		if strings.Contains(w, "does not match plan heading") {
			t.Errorf("unexpected plan cross-check warning when no planPath: %s", w)
		}
	}
}

// TestExecState_WaveStart_NumericIdDropped verifies that a task entry with a
// numeric id (e.g. {"id": 42}) is dropped instead of panicking on type assertion.
func TestExecState_WaveStart_NumericIdDropped(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	// One valid entry, one with numeric id.
	tasksJSON := `[
		{"id":"T1","name":"Valid","description":"ok"},
		{"id":42,"name":"Numeric ID","description":"bad"}
	]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-numid",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	if len(m.FactSheets) != 1 {
		t.Errorf("factSheets count = %d, want 1", len(m.FactSheets))
	}
	foundWarning := false
	for _, w := range m.Warnings {
		if strings.Contains(w, "dropped 1 entr") {
			foundWarning = true
			break
		}
	}
	if !foundWarning {
		t.Errorf("expected warning about 1 dropped entry, got warnings: %v", m.Warnings)
	}
}

// TestExecState_WaveStart_MissingNameOrDescDropped verifies that task entries
// missing name or description are dropped with a warning.
func TestExecState_WaveStart_MissingNameOrDescDropped(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[
		{"id":"T1","name":"Valid","description":"ok"},
		{"id":"T2","name":"No desc"},
		{"id":"T3","description":"No name"},
		{"id":"T4","name":"","description":"empty name"}
	]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-fields",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	m := result.(ExecWaveNarrationOut)
	if len(m.FactSheets) != 1 {
		t.Errorf("factSheets count = %d, want 1", len(m.FactSheets))
	}
	want := "Wave 1 started with 1 tasks."
	if m.Summary != want {
		t.Errorf("Summary = %q, want %q", m.Summary, want)
	}
	foundWarning := false
	for _, w := range m.Warnings {
		if strings.Contains(w, "dropped 3 entr") {
			foundWarning = true
			break
		}
	}
	if !foundWarning {
		t.Errorf("expected warning about 3 dropped entries, got warnings: %v", m.Warnings)
	}
}

// TestExecState_WaveStart_ZeroValidTasksError verifies that when all tasksJson
// entries are invalid, a DomainError with Suggestion is returned and no wave
// is written to disk.
func TestExecState_WaveStart_ZeroValidTasksError(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	// All entries invalid — no id, empty id, numeric id.
	tasksJSON := `[
		{"name":"No id","description":"bad"},
		{"id":"","name":"Empty","description":"bad"},
		{"id":99,"name":"Numeric","description":"bad"}
	]`

	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		RunID:     "test-run-zero",
	}, clock)
	if err == nil {
		t.Fatal("expected error for zero valid tasks")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if de.Suggestion == "" {
		t.Error("expected non-empty Suggestion on DomainError")
	}
	if !strings.Contains(de.Msg, "no valid task entries") {
		t.Errorf("DomainError.Msg = %q, want contains 'no valid task entries'", de.Msg)
	}

	// Verify no wave was written to disk.
	data := readExecState(t, root, "feat/test")
	waves, _ := data["waves"].([]any)
	if len(waves) != 0 {
		t.Errorf("expected 0 waves on disk after zero-valid-tasks error, got %d", len(waves))
	}
}

// TestExecState_WaveStart_InvalidJsonNoStateWrite verifies that invalid tasksJson
// JSON does not leave a half-written wave on disk (validation before state.Write).
func TestExecState_WaveStart_InvalidJsonNoStateWrite(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	_, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: `not valid json`,
	}, clock)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected *mcpserver.DomainError, got %T: %v", err, err)
	}
	if de.Cause == nil {
		t.Error("expected DomainError.Cause to wrap the JSON parse error")
	}
	if de.Suggestion == "" {
		t.Error("expected non-empty Suggestion on DomainError")
	}

	// Verify no wave was written to disk.
	data := readExecState(t, root, "feat/test")
	waves, _ := data["waves"].([]any)
	if len(waves) != 0 {
		t.Errorf("expected 0 waves on disk after invalid-json error, got %d", len(waves))
	}
}

// TestExecState_WaveStart_FullDetail verifies that Detail:"full" populates
// Display (via WaveStartBlock) and Next with ETA fields.
func TestExecState_WaveStart_FullDetail(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)

	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"T1","name":"Build widget","description":"build it","complexity":"Standard"}]`
	result, err := executeState(root, root, ExecuteStateIn{
		Action:    "wave-start",
		Branch:    "feat/test",
		Wave:      intPtr(1),
		TasksJSON: tasksJSON,
		Detail:    "full",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start full detail: %v", err)
	}

	out, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecWaveNarrationOut", result)
	}
	if out.Display == "" {
		t.Error("expected non-empty Display for Detail:full")
	}
	if out.Next == nil {
		t.Fatal("expected non-nil Next")
	}
	if out.Next.EtaSeconds <= 0 {
		t.Errorf("EtaSeconds = %d, want > 0", out.Next.EtaSeconds)
	}
	if out.Next.EtaBasis == "" {
		t.Error("expected non-empty EtaBasis")
	}
}

// ---------------------------------------------------------------------------
// Finding 5: 3-tier waveTimeoutSeconds / waveIntervalSeconds resolution
// ---------------------------------------------------------------------------

func TestExecState_InitWaveTimeout(t *testing.T) {
	t.Run("defaults when no ship state and no explicit input", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")

		_, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/wt-defaults",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}

		data := readExecState(t, root, "feat/wt-defaults")
		if got := execToInt(data["waveTimeoutSeconds"]); got != shipmeta.ShipBuiltInDefaults.ExecuteWaveTimeout {
			t.Errorf("waveTimeoutSeconds = %d, want %d", got, shipmeta.ShipBuiltInDefaults.ExecuteWaveTimeout)
		}
		if got := execToInt(data["waveIntervalSeconds"]); got != shipmeta.ShipBuiltInDefaults.ExecuteWaveInterval {
			t.Errorf("waveIntervalSeconds = %d, want %d", got, shipmeta.ShipBuiltInDefaults.ExecuteWaveInterval)
		}
	})

	t.Run("ship state overrides defaults", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/wt-ship", map[string]any{
			"flags": map[string]any{
				"executeWaveTimeout":  3600,
				"executeWaveInterval": 120,
			},
		})

		_, err := executeState(root, root, ExecuteStateIn{
			Action:  "init",
			Branch:  "feat/wt-ship",
			Quality: "standard",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}

		data := readExecState(t, root, "feat/wt-ship")
		if got := execToInt(data["waveTimeoutSeconds"]); got != 3600 {
			t.Errorf("waveTimeoutSeconds = %d, want 3600", got)
		}
		if got := execToInt(data["waveIntervalSeconds"]); got != 120 {
			t.Errorf("waveIntervalSeconds = %d, want 120", got)
		}
	})

	t.Run("explicit input overrides defaults", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")

		_, err := executeState(root, root, ExecuteStateIn{
			Action:              "init",
			Branch:              "feat/wt-explicit",
			Quality:             "standard",
			WaveTimeoutSeconds:  900,
			WaveIntervalSeconds: 30,
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}

		data := readExecState(t, root, "feat/wt-explicit")
		if got := execToInt(data["waveTimeoutSeconds"]); got != 900 {
			t.Errorf("waveTimeoutSeconds = %d, want 900", got)
		}
		if got := execToInt(data["waveIntervalSeconds"]); got != 30 {
			t.Errorf("waveIntervalSeconds = %d, want 30", got)
		}
	})

	t.Run("full cascade explicit wins over ship state", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/wt-cascade", map[string]any{
			"flags": map[string]any{
				"executeWaveTimeout":  3600,
				"executeWaveInterval": 120,
			},
		})

		_, err := executeState(root, root, ExecuteStateIn{
			Action:              "init",
			Branch:              "feat/wt-cascade",
			Quality:             "standard",
			WaveTimeoutSeconds:  500,
			WaveIntervalSeconds: 15,
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("init: %v", err)
		}

		data := readExecState(t, root, "feat/wt-cascade")
		if got := execToInt(data["waveTimeoutSeconds"]); got != 500 {
			t.Errorf("waveTimeoutSeconds = %d, want 500 (explicit wins)", got)
		}
		if got := execToInt(data["waveIntervalSeconds"]); got != 15 {
			t.Errorf("waveIntervalSeconds = %d, want 15 (explicit wins)", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Finding 6: TaskProgressWithStall / StallCause wiring
// ---------------------------------------------------------------------------

// TestExecState_WaveProgress_StallCauseRemoved is a regression guard for the
// wave-await remodel: execActionWaveProgress no longer computes StallCause
// via wave.ClassifyStall (stall/timeout classification now lives in
// wave-await, driven by server state). readProgress must return an empty
// stallCause for every task regardless of how stale its heartbeat or
// startedAt is — it must never be silently reintroduced here.
func TestExecState_WaveProgress_StallCauseRemoved(t *testing.T) {
	// Helper: write a progress file directly with controlled timestamps.
	writeProgressFile := func(t *testing.T, root, runID, taskID string, tp wave.TaskProgress) {
		t.Helper()
		dir := filepath.Join(root, paths.DataDir, paths.RunsSubdir, runID, "progress")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir progress: %v", err)
		}
		if err := fsx.AtomicWriteJSON(filepath.Join(dir, taskID+".json"), tp); err != nil {
			t.Fatalf("write progress file: %v", err)
		}
	}

	const branch = "feat/stall-test"
	const runID = "run-stall-test"
	nowStr := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	oldStr := time.Now().Add(-1 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")

	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
	// Small timeouts so a wave.ClassifyStall call — if one were mistakenly
	// reintroduced — would trip on both of these tasks.
	createExecState(t, root, branch, map[string]any{
		"waveTimeoutSeconds":  5,
		"waveIntervalSeconds": 5,
	})
	writeProgressFile(t, root, runID, "task-stale-heartbeat", wave.TaskProgress{
		Phase:     "editing",
		StartedAt: nowStr,
		UpdatedAt: oldStr,
	})
	writeProgressFile(t, root, runID, "task-stale-started", wave.TaskProgress{
		Phase:     "editing",
		StartedAt: oldStr,
		UpdatedAt: nowStr,
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action:       "wave-progress",
		RunID:        runID,
		Branch:       branch,
		ReadProgress: true,
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("readProgress: %v", err)
	}
	out, ok := result.(ReadProgressOut)
	if !ok {
		t.Fatalf("result type = %T, want ReadProgressOut", result)
	}
	for _, id := range []string{"task-stale-heartbeat", "task-stale-started"} {
		tp, exists := out.Tasks[id]
		if !exists {
			t.Fatalf("%s not found in readProgress result", id)
		}
		if tp.StallCause != "" {
			t.Errorf("%s: stallCause = %q, want empty (classification moved to wave-await)", id, tp.StallCause)
		}
	}
}

// ---------------------------------------------------------------------------
// Finding 7: ExecuteStateIn → wave.ProgressFields mapping (write path)
// ---------------------------------------------------------------------------

func TestExecState_WaveProgress_FieldsMapping(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")

	const runID = "run-fields-test"

	_, err := executeState(root, root, ExecuteStateIn{
		Action:         "wave-progress",
		RunID:          runID,
		TaskID:         "task-1",
		Phase:          "editing",
		AcceptanceDone: []int{0, 2, 3},
		FilesTouched:   []string{"main.go", "go.mod"},
		Blocker:        "waiting on API review",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-progress write: %v", err)
	}

	// Read back via wave.ReadProgress and verify each field.
	p, err := wave.ReadProgress(root, runID)
	if err != nil {
		t.Fatalf("ReadProgress: %v", err)
	}
	tp, ok := p.Tasks["task-1"]
	if !ok {
		t.Fatal("task-1 not found in progress")
	}

	// AcceptanceDone
	wantAD := []int{0, 2, 3}
	if len(tp.AcceptanceDone) != len(wantAD) {
		t.Errorf("AcceptanceDone = %v, want %v", tp.AcceptanceDone, wantAD)
	} else {
		for i, v := range wantAD {
			if tp.AcceptanceDone[i] != v {
				t.Errorf("AcceptanceDone[%d] = %d, want %d", i, tp.AcceptanceDone[i], v)
			}
		}
	}

	// FilesTouched
	wantFT := []string{"main.go", "go.mod"}
	if len(tp.FilesTouched) != len(wantFT) {
		t.Errorf("FilesTouched = %v, want %v", tp.FilesTouched, wantFT)
	} else {
		for i, v := range wantFT {
			if tp.FilesTouched[i] != v {
				t.Errorf("FilesTouched[%d] = %q, want %q", i, tp.FilesTouched[i], v)
			}
		}
	}

	// Blocker
	if tp.Blocker != "waiting on API review" {
		t.Errorf("Blocker = %q, want %q", tp.Blocker, "waiting on API review")
	}
}

// ---------------------------------------------------------------------------
// Finding 8: execCurrentWaveNum — three branches
// ---------------------------------------------------------------------------

func TestExecCurrentWaveNum(t *testing.T) {
	tests := []struct {
		name string
		data map[string]any
		want int
	}{
		{
			name: "no waves returns 0",
			data: map[string]any{},
			want: 0,
		},
		{
			name: "no in-progress wave returns highest number",
			data: map[string]any{
				"waves": []any{
					map[string]any{"number": 1, "status": "completed"},
					map[string]any{"number": 3, "status": "completed"},
					map[string]any{"number": 2, "status": "failed"},
				},
			},
			want: 3,
		},
		{
			name: "in-progress wave returns its number",
			data: map[string]any{
				"waves": []any{
					map[string]any{"number": 1, "status": "completed"},
					map[string]any{"number": 2, "status": "in_progress"},
					map[string]any{"number": 3, "status": "completed"},
				},
			},
			want: 2,
		},
		{
			name: "multiple in-progress returns highest in-progress",
			data: map[string]any{
				"waves": []any{
					map[string]any{"number": 1, "status": "in_progress"},
					map[string]any{"number": 4, "status": "in_progress"},
					map[string]any{"number": 5, "status": "completed"},
				},
			},
			want: 4,
		},
		{
			name: "empty waves array returns 0",
			data: map[string]any{
				"waves": []any{},
			},
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := execCurrentWaveNum(tt.data)
			if got != tt.want {
				t.Errorf("execCurrentWaveNum() = %d, want %d", got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// wave-await / task-redispatch wiring, server-state seeding
// ---------------------------------------------------------------------------

// TestExecState_WaveStart_SeedsServerState covers the acceptance criterion:
// after wave-start with 3 tasks, all 3 have server state with dispatchedAt,
// the caller-supplied workerName, and attempt:1.
func TestExecState_WaveStart_SeedsServerState(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)
	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[
		{"id":"T1","name":"Task One","description":"d1","workerName":"agent-alpha"},
		{"id":"T2","name":"Task Two","description":"d2","workerName":"agent-beta"},
		{"id":"T3","name":"Task Three","description":"d3","workerName":"agent-gamma"}
	]`

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON, RunID: "run1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	for _, tc := range []struct{ id, worker string }{
		{"T1", "agent-alpha"}, {"T2", "agent-beta"}, {"T3", "agent-gamma"},
	} {
		s, found, err := wave.LoadServerState(root, "run1", tc.id)
		if err != nil {
			t.Fatalf("load server state for %s: %v", tc.id, err)
		}
		if !found {
			t.Fatalf("server state for %s not seeded", tc.id)
		}
		if s.DispatchedAt == "" {
			t.Errorf("%s: dispatchedAt empty", tc.id)
		}
		if s.WorkerName != tc.worker {
			t.Errorf("%s: workerName = %q, want %q", tc.id, s.WorkerName, tc.worker)
		}
		if s.Attempt != 1 {
			t.Errorf("%s: attempt = %d, want 1", tc.id, s.Attempt)
		}
	}
}

// TestExecState_WaveStart_SeedsBatchServerState covers the acceptance
// criterion: a batch of 3 tasks seeds one shared batchId with batchIndex
// 0,1,2 and the same workerName on all three.
func TestExecState_WaveStart_SeedsBatchServerState(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)
	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[
		{"id":"T1","name":"Task One","description":"d1","workerName":"agent-batch","batchId":"batch-1","batchIndex":0},
		{"id":"T2","name":"Task Two","description":"d2","workerName":"agent-batch","batchId":"batch-1","batchIndex":1},
		{"id":"T3","name":"Task Three","description":"d3","workerName":"agent-batch","batchId":"batch-1","batchIndex":2}
	]`

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON, RunID: "run1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	for i, id := range []string{"T1", "T2", "T3"} {
		s, found, err := wave.LoadServerState(root, "run1", id)
		if err != nil {
			t.Fatalf("load server state for %s: %v", id, err)
		}
		if !found {
			t.Fatalf("server state for %s not seeded", id)
		}
		if s.BatchID != "batch-1" {
			t.Errorf("%s: batchId = %q, want batch-1", id, s.BatchID)
		}
		if s.BatchIndex != i {
			t.Errorf("%s: batchIndex = %d, want %d", id, s.BatchIndex, i)
		}
		if s.WorkerName != "agent-batch" {
			t.Errorf("%s: workerName = %q, want agent-batch", id, s.WorkerName)
		}
	}
}

// TestExecState_WaveStart_ResumeDoesNotResetDispatchedAt covers the
// acceptance criterion: wave-start called again on resume must not reset
// dispatchedAt for tasks that already have server state.
func TestExecState_WaveStart_ResumeDoesNotResetDispatchedAt(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)
	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"T1","name":"Task One","description":"d1","workerName":"agent-alpha"}]`

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON, RunID: "run1",
	}, clock); err != nil {
		t.Fatalf("wave-start (first): %v", err)
	}

	first, found, err := wave.LoadServerState(root, "run1", "T1")
	if err != nil || !found || first.DispatchedAt == "" {
		t.Fatalf("expected seeded server state, err=%v found=%v state=%+v", err, found, first)
	}

	laterClock := fixedClock(testNow.Add(time.Hour))
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON, RunID: "run1",
	}, laterClock); err != nil {
		t.Fatalf("wave-start (resume): %v", err)
	}

	second, found, err := wave.LoadServerState(root, "run1", "T1")
	if err != nil || !found {
		t.Fatalf("expected server state still present, err=%v found=%v", err, found)
	}
	if second.DispatchedAt != first.DispatchedAt {
		t.Errorf("dispatchedAt changed on resume: %q -> %q", first.DispatchedAt, second.DispatchedAt)
	}
}

// TestExecState_WaveStart_SeedingFailureIsNonFatal covers the acceptance
// criterion: a seeding failure (here, an invalid runID rejected by
// wave.LoadServerState/StoreServerState) appends a warning instead of
// failing wave-start.
func TestExecState_WaveStart_SeedingFailureIsNonFatal(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)
	createExecState(t, root, "feat/test", map[string]any{
		"waves":   []any{},
		"context": map[string]any{},
	})

	tasksJSON := `[{"id":"T1","name":"Task One","description":"d1"}]`

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON,
		RunID: "bad run id!",
	}, clock)
	if err != nil {
		t.Fatalf("wave-start: expected non-fatal seeding failure, got hard error: %v", err)
	}
	out, ok := result.(ExecWaveNarrationOut)
	if !ok {
		t.Fatalf("result = %T, want ExecWaveNarrationOut", result)
	}
	found := false
	for _, w := range out.Warnings {
		if strings.Contains(w, "seed server state") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a seed-server-state warning, got warnings=%v", out.Warnings)
	}
}

// TestExecState_TaskContext_StampsContextFetchedAtOnce covers the
// acceptance criterion: task-context sets contextFetchedAt once and never
// overwrites it on a later call.
func TestExecState_TaskContext_StampsContextFetchedAtOnce(t *testing.T) {
	root := t.TempDir()
	clock := fixedClock(testNow)
	createExecState(t, root, "feat/test", map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves":     []any{},
		"context":   map[string]any{},
	})

	tasksJSON := `[{"id":"T1","name":"Task One","description":"d1"}]`
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-start", Branch: "feat/test", Wave: intPtr(1), TasksJSON: tasksJSON, RunID: "run1",
	}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context", Branch: "feat/test", Wave: intPtr(1), TaskID: "T1", RunID: "run1",
	}, clock); err != nil {
		t.Fatalf("task-context (first): %v", err)
	}

	first, found, err := wave.LoadServerState(root, "run1", "T1")
	if err != nil || !found || first.ContextFetchedAt == "" {
		t.Fatalf("expected contextFetchedAt stamped, err=%v found=%v state=%+v", err, found, first)
	}

	laterClock := fixedClock(testNow.Add(time.Hour))
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-context", Branch: "feat/test", Wave: intPtr(1), TaskID: "T1", RunID: "run1",
	}, laterClock); err != nil {
		t.Fatalf("task-context (second): %v", err)
	}

	second, found, err := wave.LoadServerState(root, "run1", "T1")
	if err != nil || !found {
		t.Fatalf("expected server state present, err=%v found=%v", err, found)
	}
	if second.ContextFetchedAt != first.ContextFetchedAt {
		t.Errorf("contextFetchedAt overwritten: %q -> %q", first.ContextFetchedAt, second.ContextFetchedAt)
	}
}

// TestExecState_TaskRedispatch_FreshSoloState covers the acceptance
// criterion: task-redispatch produces a fresh dispatchedAt, empty
// contextFetchedAt/reclaimRequestedAt/batchId, and attempt incremented --
// even when the failed attempt was part of a batch.
func TestExecState_TaskRedispatch_FreshSoloState(t *testing.T) {
	root := t.TempDir()
	const branch = "feat/test"
	const runID = "run1"
	clock := fixedClock(testNow)

	createExecState(t, root, branch, map[string]any{
		"waves": []any{
			map[string]any{
				"number":  1,
				"status":  "in_progress",
				"planned": []any{map[string]any{"id": "T1", "name": "Task One", "files": []any{}}},
				"tasks":   []any{},
			},
		},
	})

	oldDispatch := waveAwaitFormat(testNow.Add(-2 * time.Hour))
	if err := wave.StoreServerState(root, runID, "T1", wave.ServerTaskState{
		DispatchedAt:       oldDispatch,
		WorkerName:         "agent-batch",
		BatchID:            "batch-1",
		BatchIndex:         2,
		ContextFetchedAt:   waveAwaitFormat(testNow.Add(-time.Hour)),
		ReclaimRequestedAt: waveAwaitFormat(testNow.Add(-30 * time.Minute)),
		Attempt:            1,
	}); err != nil {
		t.Fatalf("seed server state: %v", err)
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-fail", Branch: branch, Wave: intPtr(1), TaskID: "T1", RunID: runID, ErrorText: "boom",
	}, clock); err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	laterClock := fixedClock(testNow.Add(time.Hour))
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-redispatch", Branch: branch, TaskID: "T1", RunID: runID,
	}, laterClock); err != nil {
		t.Fatalf("task-redispatch: %v", err)
	}

	next, found, err := wave.LoadServerState(root, runID, "T1")
	if err != nil || !found {
		t.Fatalf("expected server state present, err=%v found=%v", err, found)
	}
	if next.DispatchedAt == oldDispatch || next.DispatchedAt == "" {
		t.Errorf("dispatchedAt not refreshed: %q", next.DispatchedAt)
	}
	if next.ContextFetchedAt != "" {
		t.Errorf("contextFetchedAt not cleared: %q", next.ContextFetchedAt)
	}
	if next.ReclaimRequestedAt != "" {
		t.Errorf("reclaimRequestedAt not cleared: %q", next.ReclaimRequestedAt)
	}
	if next.BatchID != "" {
		t.Errorf("batchId not cleared: %q", next.BatchID)
	}
	if next.Attempt != 2 {
		t.Errorf("attempt = %d, want 2", next.Attempt)
	}
}

// TestExecState_TaskRedispatch_RejectsAtRetryCeiling covers the acceptance
// criterion: task-redispatch at the 2-retry ceiling (attempt already at 3)
// returns a DomainError with a Suggestion naming user escalation, and does
// not seed a 4th attempt.
func TestExecState_TaskRedispatch_RejectsAtRetryCeiling(t *testing.T) {
	root := t.TempDir()
	const branch = "feat/test"
	const runID = "run1"
	clock := fixedClock(testNow)

	createExecState(t, root, branch, map[string]any{
		"waves": []any{
			map[string]any{
				"number":  1,
				"status":  "in_progress",
				"planned": []any{map[string]any{"id": "T1", "name": "Task One", "files": []any{}}},
				"tasks":   []any{waveAwaitClosedRow("T1", "failed")},
			},
		},
	})
	if err := wave.StoreServerState(root, runID, "T1", wave.ServerTaskState{
		DispatchedAt: waveAwaitFormat(testNow.Add(-time.Hour)),
		WorkerName:   "agent-1",
		Attempt:      3,
	}); err != nil {
		t.Fatalf("seed server state: %v", err)
	}

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "task-redispatch", Branch: branch, TaskID: "T1", RunID: runID,
	}, clock)
	if err == nil {
		t.Fatal("expected error at retry ceiling")
	}
	de, ok := err.(*mcpserver.DomainError)
	if !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
	if !strings.Contains(strings.ToLower(de.Suggestion), "escalat") {
		t.Errorf("Suggestion = %q, want mention of escalation", de.Suggestion)
	}

	next, found, err := wave.LoadServerState(root, runID, "T1")
	if err != nil || !found {
		t.Fatalf("expected server state unchanged, err=%v found=%v", err, found)
	}
	if next.Attempt != 3 {
		t.Errorf("attempt changed to %d, want unchanged 3 (no 4th attempt seeded)", next.Attempt)
	}
}

// TestExecState_TaskRedispatch_ReopensForWaveAwait covers the acceptance
// criterion: task-redispatch flips the wave manifest row back to
// in_progress, and a following wave-await reports that task in "open". This
// also exercises both new dispatcher cases (task-redispatch, wave-await)
// wired into executeState's switch.
func TestExecState_TaskRedispatch_ReopensForWaveAwait(t *testing.T) {
	root := t.TempDir()
	const branch = "feat/test"
	const runID = "run1"
	clock := fixedClock(testNow)

	createExecState(t, root, branch, map[string]any{
		"waves": []any{
			map[string]any{
				"number":  1,
				"status":  "in_progress",
				"planned": []any{map[string]any{"id": "T1", "name": "Task One", "files": []any{}}},
				"tasks":   []any{},
			},
		},
	})

	if err := wave.StoreServerState(root, runID, "T1", wave.ServerTaskState{
		DispatchedAt: waveAwaitFormat(testNow.Add(-time.Hour)),
		WorkerName:   "worker-T1",
		Attempt:      1,
	}); err != nil {
		t.Fatalf("seed server state: %v", err)
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "task-fail", Branch: branch, Wave: intPtr(1), TaskID: "T1", RunID: runID, ErrorText: "boom",
	}, clock); err != nil {
		t.Fatalf("task-fail: %v", err)
	}

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "task-redispatch", Branch: branch, TaskID: "T1", RunID: runID,
	}, clock)
	if err != nil {
		t.Fatalf("task-redispatch: %v", err)
	}
	redispatchOut, ok := result.(TaskRedispatchOut)
	if !ok {
		t.Fatalf("task-redispatch result = %T, want TaskRedispatchOut", result)
	}
	if redispatchOut.Attempt != 2 {
		t.Errorf("attempt = %v, want 2", redispatchOut.Attempt)
	}
	if redispatchOut.Next == "" {
		t.Error("next is empty, want non-empty next-step instruction")
	}

	data := readExecState(t, root, branch)
	w := data["waves"].([]any)[0].(map[string]any)
	tasks := w["tasks"].([]any)
	tm := tasks[0].(map[string]any)
	if tm["status"] != "in_progress" {
		t.Errorf("wave manifest row status = %v, want in_progress", tm["status"])
	}

	awaitResult, err := executeState(root, root, ExecuteStateIn{
		Action: "wave-await", Branch: branch, RunID: runID, Wave: intPtr(1),
	}, clock)
	if err != nil {
		t.Fatalf("wave-await: %v", err)
	}
	out, ok := awaitResult.(WaveAwaitOut)
	if !ok {
		t.Fatalf("wave-await result = %T, want WaveAwaitOut", awaitResult)
	}
	prog, ok := out.Progress.(waveAwaitProgress)
	if !ok {
		t.Fatalf("Progress = %T, want waveAwaitProgress", out.Progress)
	}
	if !containsStr(prog.Open, "T1") {
		t.Errorf("expected T1 in open bucket, got %+v", prog)
	}
}

// TestExecState_TaskFail_IdempotentAtSameAttempt covers the acceptance
// criterion: task-fail for a task already failed at the same attempt is a
// no-op, not an error, and does not duplicate the issue log or manifest row.
func TestExecState_TaskFail_IdempotentAtSameAttempt(t *testing.T) {
	root := t.TempDir()
	const branch = "feat/test"
	clock := fixedClock(testNow)

	createExecState(t, root, branch, map[string]any{
		"waves": []any{
			map[string]any{"number": 1, "status": "in_progress", "tasks": []any{}},
		},
	})

	in := ExecuteStateIn{
		Action: "task-fail", Branch: branch, Wave: intPtr(1), TaskID: "T1", ErrorText: "boom",
	}

	if _, err := executeState(root, root, in, clock); err != nil {
		t.Fatalf("task-fail (first): %v", err)
	}

	data := readExecState(t, root, branch)
	issuesBefore, _ := data["issues"].([]any)

	if _, err := executeState(root, root, in, clock); err != nil {
		t.Fatalf("task-fail (second, expected no-op not error): %v", err)
	}

	data2 := readExecState(t, root, branch)
	issuesAfter, _ := data2["issues"].([]any)
	if len(issuesAfter) != len(issuesBefore) {
		t.Errorf("issue count changed on repeat task-fail: %d -> %d", len(issuesBefore), len(issuesAfter))
	}

	waves := data2["waves"].([]any)
	w := waves[0].(map[string]any)
	tasks := w["tasks"].([]any)
	if len(tasks) != 1 {
		t.Errorf("expected exactly 1 task row after repeat task-fail, got %d", len(tasks))
	}
}

// TestExecState_ResumeReset_SeedsServerStateForClearedTasks covers the
// acceptance criterion: resume-reset on a wave with 3 in_progress tasks
// produces 3 seeded server-state files.
func TestExecState_ResumeReset_SeedsServerStateForClearedTasks(t *testing.T) {
	root := t.TempDir()
	const branch = "feat/test"
	clock := fixedClock(testNow)

	createExecState(t, root, branch, map[string]any{
		"startedAt": testNow.UTC().Format(time.RFC3339),
		"waves": []any{
			map[string]any{
				"number": 1,
				"status": "in_progress",
				"tasks": []any{
					map[string]any{"id": "T1", "status": "in_progress"},
					map[string]any{"id": "T2", "status": "in_progress"},
					map[string]any{"id": "T3", "status": "in_progress"},
				},
			},
		},
		"context": map[string]any{},
	})

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "resume-reset", Branch: branch,
	}, clock)
	if err != nil {
		t.Fatalf("resume-reset: %v", err)
	}
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result = %T, want map[string]any", result)
	}
	if w, ok := m["warnings"]; ok {
		t.Errorf("unexpected warnings: %v", w)
	}

	runID := execDeriveRunID(readExecState(t, root, branch), 1)
	for _, id := range []string{"T1", "T2", "T3"} {
		s, found, err := wave.LoadServerState(root, runID, id)
		if err != nil {
			t.Fatalf("load server state for %s: %v", id, err)
		}
		if !found {
			t.Fatalf("expected server state seeded for %s", id)
		}
		if s.DispatchedAt == "" {
			t.Errorf("%s: dispatchedAt empty", id)
		}
		if s.Attempt != 1 {
			t.Errorf("%s: attempt = %d, want 1", id, s.Attempt)
		}
	}
}

// TestAnyToIntSlice_JSONRoundTrip covers the shape anyToIntSlice actually
// sees in production: a []int written into a state file, then read back off
// disk as a []any of float64 (encoding/json's default number type) after
// json.Unmarshal into map[string]any.
func TestAnyToIntSlice_JSONRoundTrip(t *testing.T) {
	original := []int{0, 1, 2, 5}

	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var roundTripped any
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if _, ok := roundTripped.([]any); !ok {
		t.Fatalf("roundTripped = %T, want []any (test assumption about encoding/json's default number decoding is wrong)", roundTripped)
	}

	got := anyToIntSlice(roundTripped)
	if !reflect.DeepEqual(got, original) {
		t.Errorf("anyToIntSlice(round-tripped %v) = %v, want %v", roundTripped, got, original)
	}

	// Direct []int (no JSON round-trip) passes through unchanged.
	if got := anyToIntSlice([]int{3, 4}); !reflect.DeepEqual(got, []int{3, 4}) {
		t.Errorf("anyToIntSlice([]int{3,4}) = %v, want [3 4]", got)
	}

	// Unrecognized shapes (including nil, the JSON-null case) return nil.
	for _, v := range []any{nil, "not a slice", 42} {
		if got := anyToIntSlice(v); got != nil {
			t.Errorf("anyToIntSlice(%#v) = %v, want nil", v, got)
		}
	}
}

// TestExecParseResumeFrom_JSONRoundTrip verifies execParseResumeFrom
// reassembles a *ResumeFrom from the map[string]any shape it actually
// receives at runtime: a resumeFrom value written into a wave-manifest task
// row, persisted to the state file as JSON, then read back and unmarshaled
// into map[string]any before task-context hands it to this function. A
// silent mis-decode here (e.g. AcceptanceDone silently dropping elements)
// would corrupt a reopened task's retry worker context without ever
// failing a live dispatch, since this function deliberately treats
// malformed input as "no resumeFrom" rather than erroring.
func TestExecParseResumeFrom_JSONRoundTrip(t *testing.T) {
	original := &ResumeFrom{
		AcceptanceDone:    []int{0, 2},
		FilesTouched:      []string{"internal/tools/execute_state.go", "internal/wave/serverstate.go"},
		LastCompletedTask: "3",
		Blocker:           "waiting on upstream API contract",
	}

	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	got := execParseResumeFrom(m)
	if got == nil {
		t.Fatal("execParseResumeFrom(round-tripped map) = nil, want non-nil")
	}
	if !reflect.DeepEqual(got, original) {
		t.Errorf("execParseResumeFrom(round-tripped map) = %+v, want %+v", got, original)
	}

	// Zero-value slice/string fields round-trip to empty (not nil) slices
	// and empty strings, per execParseResumeFrom's documented normalization.
	sparse := &ResumeFrom{}
	raw, err = json.Marshal(sparse)
	if err != nil {
		t.Fatalf("json.Marshal(sparse): %v", err)
	}
	var sparseMap map[string]any
	if err := json.Unmarshal(raw, &sparseMap); err != nil {
		t.Fatalf("json.Unmarshal(sparse): %v", err)
	}
	gotSparse := execParseResumeFrom(sparseMap)
	if gotSparse == nil {
		t.Fatal("execParseResumeFrom(sparse round-tripped map) = nil, want non-nil")
	}
	if gotSparse.AcceptanceDone == nil || len(gotSparse.AcceptanceDone) != 0 {
		t.Errorf("AcceptanceDone = %#v, want non-nil empty slice", gotSparse.AcceptanceDone)
	}
	if gotSparse.FilesTouched == nil || len(gotSparse.FilesTouched) != 0 {
		t.Errorf("FilesTouched = %#v, want non-nil empty slice", gotSparse.FilesTouched)
	}

	// Malformed input (not a map, or a missing key entirely) reads as "no
	// resumeFrom" rather than panicking or erroring.
	for _, v := range []any{nil, "not a map", 42, []any{1, 2}} {
		if got := execParseResumeFrom(v); got != nil {
			t.Errorf("execParseResumeFrom(%#v) = %+v, want nil", v, got)
		}
	}
}

// TestExecWaveStallTimeouts_DefaultsFromShipBuiltInDefaults pins
// execWaveStallTimeouts's (rawInterval, totalTimeout) return order and
// values against shipmeta.ShipBuiltInDefaults when no execute state exists
// for root/branch. No fs/git seam is introduced for this test: unlike
// os.WriteFile, os.Create, os.MkdirTemp, t.TempDir(), exec.Command, and
// execx.Run (the no-real-fs-git-in-tests guardrail's banned operations),
// pointing state.Find at a nonexistent path is not itself a banned
// operation, and this test performs no filesystem setup of its own — it
// relies on execWaveStallTimeouts's existing "missing state file falls
// back to defaults" contract.
func TestExecWaveStallTimeouts_DefaultsFromShipBuiltInDefaults(t *testing.T) {
	root := "/nonexistent/exec-wave-stall-timeouts-test-root"
	branch := "nonexistent-branch"

	rawInterval, totalTimeout := execWaveStallTimeouts(root, branch)

	wantInterval := time.Duration(shipmeta.ShipBuiltInDefaults.ExecuteWaveInterval) * time.Second
	wantTotal := time.Duration(shipmeta.ShipBuiltInDefaults.ExecuteWaveTimeout) * time.Second
	if rawInterval != wantInterval {
		t.Errorf("rawInterval = %v, want %v", rawInterval, wantInterval)
	}
	if totalTimeout != wantTotal {
		t.Errorf("totalTimeout = %v, want %v", totalTimeout, wantTotal)
	}
}

// ---------------------------------------------------------------------------
// resolve-config action tests
// ---------------------------------------------------------------------------

// TestExecuteState_ResolveConfigDispatch tests that resolve-config routes
// through the executeState dispatcher without writing a state file. It proves
// that resolve-config never creates an execute state file — it reads
// config.toml, local.toml and ship state, and (only when a stale
// auto/quality/highRiskAutoApprove key needs migrating, which this fixture's
// clean [executePrefs]-only local.toml does not trigger) may rewrite
// config.toml/local.toml via configmigrate.MigrateMovedKeys.
func TestExecuteState_ResolveConfigDispatch(t *testing.T) {
	root := t.TempDir()
	localTOML := `[executePrefs]
auto = true
quality = "minimal"
`
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), localTOML)

	// Snapshot os.ReadDir(root) before the call
	entriesBefore, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read root before: %v", err)
	}
	beforeCount := len(entriesBefore)

	// Call resolve-config through the dispatcher
	out, err := executeState(root, root, ExecuteStateIn{
		Action: "resolve-config",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("executeState resolve-config: %v", err)
	}

	// Parse the result
	result, ok := out.(ExecuteResolveConfigOut)
	if !ok {
		t.Fatalf("result type = %T, want ExecuteResolveConfigOut", out)
	}
	if !result.Auto {
		t.Errorf("auto = %v, want true", result.Auto)
	}
	if result.Quality != "minimal" {
		t.Errorf("quality = %q, want minimal", result.Quality)
	}

	// Snapshot os.ReadDir(root) after the call
	entriesAfter, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read root after: %v", err)
	}
	afterCount := len(entriesAfter)

	// Assert no new entries were created (no state file written)
	if beforeCount != afterCount {
		t.Errorf("entry count changed: before=%d, after=%d (resolve-config must not write state)", beforeCount, afterCount)
	}
}

func TestExecuteState_ResolveConfig_CommitWaves_Precedence(t *testing.T) {
	tests := []struct {
		name        string
		cliValue    string
		execCfg     string
		wantValue   bool
		wantSource  string
		wantWarning string
	}{
		{
			name:       "cli true wins over config",
			cliValue:   "true",
			execCfg:    "commitWaves = false\n",
			wantValue:  true,
			wantSource: "cli",
		},
		{
			name:       "cli false wins over config",
			cliValue:   "false",
			execCfg:    "commitWaves = true\n",
			wantValue:  false,
			wantSource: "cli",
		},
		{
			name:       "config true, no cli",
			execCfg:    "commitWaves = true\n",
			wantValue:  true,
			wantSource: "config",
		},
		{
			name:       "config false, no cli",
			execCfg:    "commitWaves = false\n",
			wantValue:  false,
			wantSource: "config",
		},
		{
			name:       "nothing configured defaults to true",
			wantValue:  true,
			wantSource: "default",
		},
		{
			name:        "invalid cli value falls through to default",
			cliValue:    "maybe",
			wantValue:   true,
			wantSource:  "default",
			wantWarning: `--commit-waves "maybe" is not "true" or "false"`,
		},
		{
			name:        "wrong-typed config falls through to default",
			execCfg:     `commitWaves = "yes"` + "\n",
			wantValue:   true,
			wantSource:  "default",
			wantWarning: "config execute.commitWaves has the wrong type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.execCfg != "" {
				writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "[execute]\n"+tt.execCfg)
			}

			out, err := executeState(root, root, ExecuteStateIn{
				Action:      "resolve-config",
				CommitWaves: tt.cliValue,
			}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("executeState resolve-config: %v", err)
			}
			result, ok := out.(ExecuteResolveConfigOut)
			if !ok {
				t.Fatalf("result type = %T, want ExecuteResolveConfigOut", out)
			}
			if result.CommitWaves != tt.wantValue {
				t.Errorf("CommitWaves = %v, want %v", result.CommitWaves, tt.wantValue)
			}
			if got := result.Sources["commitWaves"]; got != tt.wantSource {
				t.Errorf("Sources[commitWaves] = %q, want %q", got, tt.wantSource)
			}
			if tt.wantWarning != "" {
				found := false
				for _, w := range result.Warnings {
					if strings.Contains(w, tt.wantWarning) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("Warnings = %v, want one containing %q", result.Warnings, tt.wantWarning)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Action enum coverage test
// ---------------------------------------------------------------------------

// executeStateDispatcherActions extracts action case labels from the
// executeState dispatcher switch statement, mirroring the approach in
// ship_state_test.go's shipStateDispatcherActions.
func executeStateDispatcherActions(t *testing.T) []string {
	t.Helper()

	// Read execute_state.go from the current package
	content, readErr := os.ReadFile("execute_state.go")
	if readErr != nil {
		t.Fatalf("read execute_state.go: %v", readErr)
	}

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "execute_state.go", content, 0)
	if err != nil {
		t.Fatalf("parse execute_state.go: %v", err)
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
		// Check for default case
		hasDefault := false
		for _, stmt := range sw.Body.List {
			if cc, isCase := stmt.(*ast.CaseClause); isCase && cc.List == nil {
				hasDefault = true
			}
		}
		if !hasDefault {
			return true
		}
		// Extract action names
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
		t.Fatal("found no dispatcher case labels in execute_state.go")
	}
	return actions
}

// TestExecuteStateActionEnumCoversDispatcher pins the jsonschema enum tag on
// ExecuteStateIn.Action to the dispatcher's own case labels, ensuring the
// schema advertises exactly what the tool accepts and no hidden actions.
func TestExecuteStateActionEnumCoversDispatcher(t *testing.T) {
	field, ok := reflect.TypeOf(ExecuteStateIn{}).FieldByName("Action")
	if !ok {
		t.Fatal("ExecuteStateIn.Action field not found")
	}

	tag := field.Tag.Get("jsonschema")
	if tag == "" {
		t.Fatal("ExecuteStateIn.Action has no jsonschema tag")
	}

	// Extract enum values from the tag
	var schemaEnums []string
	for _, part := range strings.Split(tag, ",") {
		if strings.HasPrefix(part, "enum=") {
			schemaEnums = append(schemaEnums, strings.TrimPrefix(part, "enum="))
		}
	}

	if len(schemaEnums) == 0 {
		t.Fatal("no enum values found in jsonschema tag")
	}

	// Get dispatcher actions
	dispatcherActions := executeStateDispatcherActions(t)

	// Check both directions
	schemaSet := make(map[string]bool)
	for _, a := range schemaEnums {
		schemaSet[a] = true
	}

	dispatcherSet := make(map[string]bool)
	for _, a := range dispatcherActions {
		dispatcherSet[a] = true
	}

	// Schema should not advertise actions the dispatcher doesn't handle
	for _, a := range schemaEnums {
		if !dispatcherSet[a] {
			t.Errorf("schema advertises action %q not in dispatcher", a)
		}
	}

	// Dispatcher should not have unlisted actions (except default, which is not an action)
	for _, a := range dispatcherActions {
		if !schemaSet[a] {
			t.Errorf("dispatcher handles action %q not in schema enum", a)
		}
	}
}

// ---------------------------------------------------------------------------
// base-sync (real git, bare origin in t.TempDir)
// ---------------------------------------------------------------------------

// baseSyncFixture is a repo on branch "feature" (one commit ahead of main)
// with a bare "origin" carrying main, an execute run initialized for
// "feature", and a second clone ("other") used to push new commits to
// origin/main the way another developer would.
type baseSyncFixture struct {
	root      string
	origin    string
	other     string
	statePath string
}

// newBaseSyncFixture builds a baseSyncFixture whose .sdlc-v2/config.toml
// holds configTOML. The managed .sdlc-v2/.gitignore (deny-all plus the
// committable allowlist) keeps the run's state file and local.toml out of
// git status, and config.toml is committed, so the tree is clean after
// setup — otherwise base-sync's dirty check would trip on the fixture
// itself.
func newBaseSyncFixture(t *testing.T, configTOML string) baseSyncFixture {
	t.Helper()
	gitSetup := func(dir string) {
		mustRun(t, dir, "git", "config", "user.email", "test@test.com")
		mustRun(t, dir, "git", "config", "user.name", "Test")
		mustRun(t, dir, "git", "config", "commit.gpgsign", "false")
	}

	root := t.TempDir()
	mustRun(t, root, "git", "init")
	gitSetup(root)
	writeFile(t, filepath.Join(root, "README.md"), "# test\n")
	mustRun(t, root, "git", "add", ".")
	mustRun(t, root, "git", "commit", "-m", "init")
	mustRun(t, root, "git", "branch", "-M", "main")

	origin := t.TempDir()
	mustRun(t, origin, "git", "clone", "--bare", root, ".")
	mustRun(t, root, "git", "remote", "add", "origin", origin)
	mustRun(t, root, "git", "fetch", "origin")

	mustRun(t, root, "git", "checkout", "-b", "feature")
	writeFile(t, filepath.Join(root, "feature.go"), "package main\n")
	mustRun(t, root, "git", "add", ".")
	mustRun(t, root, "git", "commit", "-m", "feature work")

	dataDir := filepath.Join(root, paths.DataDir)
	writeFile(t, filepath.Join(dataDir, paths.GitignoreFile), strings.Join(sdlcGitignorePatterns, "\n")+"\n")
	writeFile(t, filepath.Join(dataDir, "config.toml"), configTOML)
	writeFile(t, filepath.Join(dataDir, "local.toml"), "")

	out, err := executeState(root, root, ExecuteStateIn{Action: "init", Branch: "feature", Quality: "balanced"}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	statePath := out.(map[string]any)["filePath"].(string)

	// Commit whatever init left in the tracked set (config.toml, .gitignore).
	mustRun(t, root, "git", "add", "-A")
	mustRun(t, root, "git", "commit", "-m", "sdlc config")
	if st := gitOutTrim(t, root, "status", "--porcelain"); st != "" {
		t.Fatalf("fixture tree is dirty after setup:\n%s", st)
	}

	other := t.TempDir()
	mustRun(t, other, "git", "clone", origin, ".")
	gitSetup(other)

	return baseSyncFixture{root: root, origin: origin, other: other, statePath: statePath}
}

// pushToOriginMain commits file=content in the other clone and pushes it to
// origin/main.
func (fx baseSyncFixture) pushToOriginMain(t *testing.T, file, content string) {
	t.Helper()
	writeFile(t, filepath.Join(fx.other, file), content)
	mustRun(t, fx.other, "git", "add", ".")
	mustRun(t, fx.other, "git", "commit", "-m", "base: "+file)
	mustRun(t, fx.other, "git", "push", "origin", "HEAD:main")
}

func (fx baseSyncFixture) baseSync(t *testing.T, wave int) (ExecBaseSyncOut, error) {
	t.Helper()
	out, err := executeState(fx.root, fx.root, ExecuteStateIn{Action: "base-sync", Branch: "feature", Wave: intPtr(wave)}, fixedClock(testNow))
	if err != nil {
		return ExecBaseSyncOut{}, err
	}
	res, ok := out.(ExecBaseSyncOut)
	if !ok {
		t.Fatalf("base-sync result = %T, want ExecBaseSyncOut", out)
	}
	return res, nil
}

// baseSyncs returns the state file's baseSyncs[] entries (nil when absent).
func (fx baseSyncFixture) baseSyncs(t *testing.T) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(fx.statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if _, present := doc["baseSyncs"]; !present {
		return nil
	}
	list, ok := doc["baseSyncs"].([]any)
	if !ok {
		t.Fatalf("baseSyncs = %T, want array", doc["baseSyncs"])
	}
	entries := make([]map[string]any, 0, len(list))
	for _, e := range list {
		entries = append(entries, e.(map[string]any))
	}
	return entries
}

// assertOneBaseSyncEntry checks the state holds exactly one baseSyncs[]
// entry matching want (wave 2, at = testNow), that sha/conflictedFiles are
// present only when expected, and that the state still matches the schema.
func (fx baseSyncFixture) assertOneBaseSyncEntry(t *testing.T, res ExecBaseSyncOut) {
	t.Helper()
	entries := fx.baseSyncs(t)
	if len(entries) != 1 {
		t.Fatalf("baseSyncs has %d entries, want 1: %v", len(entries), entries)
	}
	e := entries[0]
	if e["wave"] != float64(2) || e["status"] != res.Status || e["base"] != res.Base || e["behind"] != float64(res.Behind) {
		t.Errorf("entry = %v, want wave 2, status %q, base %q, behind %d", e, res.Status, res.Base, res.Behind)
	}
	if e["at"] != testNow.UTC().Format(time.RFC3339) {
		t.Errorf("entry at = %v, want %s", e["at"], testNow.UTC().Format(time.RFC3339))
	}
	sha, hasSHA := e["sha"]
	if res.SHA == "" && hasSHA {
		t.Errorf("entry has sha %v, want none for status %q", sha, res.Status)
	}
	if res.SHA != "" && sha != res.SHA {
		t.Errorf("entry sha = %v, want %s", sha, res.SHA)
	}
	files, hasFiles := e["conflictedFiles"]
	if res.Status != "conflict" && hasFiles {
		t.Errorf("entry has conflictedFiles %v, want none for status %q", files, res.Status)
	}
	if res.Status == "conflict" && fmt.Sprint(files) != fmt.Sprint(res.ConflictedFiles) {
		t.Errorf("entry conflictedFiles = %v, want %v", files, res.ConflictedFiles)
	}
	assertStateMatchesSchema(t, fx.statePath)
}

func assertNextWaveStart(t *testing.T, res ExecBaseSyncOut) {
	t.Helper()
	if res.Next == nil || res.Next.Instruction != "Call wave-start for wave 3." {
		t.Errorf("next = %+v, want \"Call wave-start for wave 3.\"", res.Next)
	}
}

// TestExecuteBaseSync drives base-sync through every status with real git:
// disabled, merge-in-progress DomainError, skipped (dirty tree, base missing
// on origin, fetch failure), up-to-date, merged, and conflict.
func TestExecuteBaseSync(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "[execute]\nbaseSync = false\n")
		fx.pushToOriginMain(t, "base.txt", "new\n")
		headBefore := gitOutTrim(t, fx.root, "rev-parse", "HEAD")
		originBefore := gitOutTrim(t, fx.root, "rev-parse", "refs/remotes/origin/main")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "disabled" || res.Base != "main" || res.Behind != 0 || res.SHA != "" || len(res.Warnings) != 0 {
			t.Errorf("result = %+v, want disabled on main with no git effect", res)
		}
		assertNextWaveStart(t, res)
		if got := gitOutTrim(t, fx.root, "rev-parse", "HEAD"); got != headBefore {
			t.Errorf("HEAD moved: %s -> %s", headBefore, got)
		}
		if got := gitOutTrim(t, fx.root, "rev-parse", "refs/remotes/origin/main"); got != originBefore {
			t.Errorf("origin/main was fetched (%s -> %s); disabled must not touch git", originBefore, got)
		}
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("merge in progress is a DomainError and records nothing", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.pushToOriginMain(t, "README.md", "# base change\n")
		writeFile(t, filepath.Join(fx.root, "README.md"), "# feature change\n")
		mustRun(t, fx.root, "git", "commit", "-am", "feature readme")
		mustRun(t, fx.root, "git", "fetch", "origin", "main")
		if _, err := execRun(fx.root, "git", "merge", "--no-edit", "origin/main"); err == nil {
			t.Fatal("setup: expected git merge to stop on a conflict")
		}

		_, err := fx.baseSync(t, 2)
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
		if de.Msg != "base-sync: merge in progress" {
			t.Errorf("Msg = %q", de.Msg)
		}
		if de.Suggestion != "Call base-sync-resolve (abort:true to drop it), then base-sync again." {
			t.Errorf("Suggestion = %q", de.Suggestion)
		}
		if entries := fx.baseSyncs(t); entries != nil {
			t.Errorf("baseSyncs = %v, want absent", entries)
		}
	})

	t.Run("dirty tree skips without fetching", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.pushToOriginMain(t, "base.txt", "new\n")
		originBefore := gitOutTrim(t, fx.root, "rev-parse", "refs/remotes/origin/main")
		writeFile(t, filepath.Join(fx.root, "scratch.txt"), "uncommitted\n")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "skipped" || res.Base != "main" {
			t.Errorf("result = %+v, want skipped on main", res)
		}
		if len(res.Warnings) != 1 || res.Warnings[0] != "base-sync skipped: working tree has uncommitted changes" {
			t.Errorf("warnings = %q", res.Warnings)
		}
		assertNextWaveStart(t, res)
		if got := gitOutTrim(t, fx.root, "rev-parse", "refs/remotes/origin/main"); got != originBefore {
			t.Errorf("origin/main was fetched (%s -> %s); a dirty tree must skip before the fetch", originBefore, got)
		}
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("configured base missing on origin skips", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "[git]\nbaseBranch = \"develop\"\n")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "skipped" || res.Base != "develop" {
			t.Errorf("result = %+v, want skipped on develop", res)
		}
		want := `base-sync skipped: base branch "develop" not found on origin — push it or fix [git] baseBranch`
		if len(res.Warnings) != 1 || res.Warnings[0] != want {
			t.Errorf("warnings = %q, want [%q]", res.Warnings, want)
		}
		assertNextWaveStart(t, res)
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("fetch failure skips", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		mustRun(t, fx.root, "git", "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing-remote"))

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "skipped" || res.Base != "main" {
			t.Errorf("result = %+v, want skipped on main", res)
		}
		if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "base-sync skipped: fetch failed: ") {
			t.Errorf("warnings = %q, want one \"base-sync skipped: fetch failed: <cause>\"", res.Warnings)
		}
		assertNextWaveStart(t, res)
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("up-to-date", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		headBefore := gitOutTrim(t, fx.root, "rev-parse", "HEAD")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "up-to-date" || res.Base != "main" || res.Behind != 0 || res.SHA != "" || len(res.Warnings) != 0 {
			t.Errorf("result = %+v, want up-to-date on main", res)
		}
		assertNextWaveStart(t, res)
		if got := gitOutTrim(t, fx.root, "rev-parse", "HEAD"); got != headBefore {
			t.Errorf("HEAD moved: %s -> %s", headBefore, got)
		}
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("merged", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		for i := 1; i <= 3; i++ {
			fx.pushToOriginMain(t, fmt.Sprintf("base%d.txt", i), "new\n")
		}
		waveSHA := gitOutTrim(t, fx.root, "rev-parse", "HEAD")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "merged" || res.Base != "main" || res.Behind != 3 {
			t.Errorf("result = %+v, want merged on main with behind 3", res)
		}
		assertNextWaveStart(t, res)
		head := gitOutTrim(t, fx.root, "rev-parse", "HEAD")
		if res.SHA != head || head == waveSHA {
			t.Errorf("sha = %q, HEAD = %q (before %q); want sha = new HEAD", res.SHA, head, waveSHA)
		}
		if parents := strings.Fields(gitOutTrim(t, fx.root, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
			t.Errorf("HEAD is not a merge commit: rev-list --parents = %v", parents)
		}
		if _, err := execRun(fx.root, "git", "merge-base", "--is-ancestor", waveSHA, "HEAD"); err != nil {
			t.Errorf("earlier wave commit %s is no longer an ancestor of HEAD: %v", waveSHA, err)
		}
		if st := gitOutTrim(t, fx.root, "status", "--porcelain"); st != "" {
			t.Errorf("tree dirty after merge:\n%s", st)
		}
		fx.assertOneBaseSyncEntry(t, res)
	})

	t.Run("conflict leaves the merge in progress", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.pushToOriginMain(t, "README.md", "# base change\n")
		writeFile(t, filepath.Join(fx.root, "README.md"), "# feature change\n")
		mustRun(t, fx.root, "git", "commit", "-am", "feature readme")

		res, err := fx.baseSync(t, 2)
		if err != nil {
			t.Fatalf("base-sync: %v", err)
		}
		if res.Status != "conflict" || res.Base != "main" || res.Behind != 1 || res.SHA != "" {
			t.Errorf("result = %+v, want conflict on main with behind 1", res)
		}
		if len(res.ConflictedFiles) != 1 || res.ConflictedFiles[0] != "README.md" {
			t.Errorf("conflictedFiles = %q, want [README.md]", res.ConflictedFiles)
		}
		wantNext := "Resolve the conflicts in conflictedFiles, then call base-sync-resolve. Call base-sync-resolve with abort:true if they cannot be resolved."
		if res.Next == nil || res.Next.Instruction != wantNext {
			t.Errorf("next = %+v, want %q", res.Next, wantNext)
		}
		if _, err := execRun(fx.root, "git", "rev-parse", "-q", "--verify", "MERGE_HEAD"); err != nil {
			t.Errorf("no merge in progress after conflict (MERGE_HEAD missing): %v", err)
		}
		fx.assertOneBaseSyncEntry(t, res)
	})

	// git merge can exit 1 without leaving a merge behind (e.g. it refuses to
	// overwrite files). A git wrapper on PATH fakes exactly that for
	// "merge --no-edit" and passes every other git call to the real binary.
	t.Run("merge exits 1 with no merge in progress is an InfraError", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.pushToOriginMain(t, "base.txt", "new\n")
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatalf("look up git: %v", err)
		}
		binDir := t.TempDir()
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = merge ] && [ \"$2\" = --no-edit ]; then\n" +
			"  echo 'error: merge refused by test stub' >&2\n" +
			"  exit 1\n" +
			"fi\n" +
			"exec '" + realGit + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(script), 0o755); err != nil {
			t.Fatalf("write git stub: %v", err)
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		headBefore := gitOutTrim(t, fx.root, "rev-parse", "HEAD")

		_, err = fx.baseSync(t, 2)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %v (%T), want *mcpserver.InfraError", err, err)
		}
		if !strings.Contains(ie.Msg, "git merge stopped without leaving a merge in progress") {
			t.Errorf("msg = %q, want it to say no merge was left in progress", ie.Msg)
		}
		if got := gitOutTrim(t, fx.root, "rev-parse", "HEAD"); got != headBefore {
			t.Errorf("HEAD moved from %s to %s", headBefore, got)
		}
		if entries := fx.baseSyncs(t); entries != nil {
			t.Errorf("baseSyncs = %v, want absent", entries)
		}
	})

	t.Run("wave is required", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		_, err := executeState(fx.root, fx.root, ExecuteStateIn{Action: "base-sync", Branch: "feature"}, fixedClock(testNow))
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
		if entries := fx.baseSyncs(t); entries != nil {
			t.Errorf("baseSyncs = %v, want absent", entries)
		}
	})

	t.Run("wave below 1 is rejected", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		for _, wave := range []int{0, -1} {
			_, err := fx.baseSync(t, wave)
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("wave %d: err = %v (%T), want *mcpserver.DomainError", wave, err, err)
			}
			want := fmt.Sprintf("wave must be 1 or greater, got %d", wave)
			if de.Msg != want {
				t.Errorf("wave %d: msg = %q, want %q", wave, de.Msg, want)
			}
		}
		if entries := fx.baseSyncs(t); entries != nil {
			t.Errorf("baseSyncs = %v, want absent", entries)
		}
	})
}

// TestBaseSyncKeepsWaveAncestry drives a real base-sync merge (plain
// base-sync, not base-sync-resolve) over two already-committed waves and
// confirms the merge never drops them from history: each wave's recorded
// committedSha must stay an ancestor of the new HEAD, execGitCrossCheckWaves
// must report "confirmed" with no mismatches, and wave-commit called again
// for either wave must still find its sha an ancestor and report idempotent
// rather than erroring (the same path TestExecState_WaveCommit_IdempotentResume
// exercises in isolation).
//
// Deviation from seedExecStateCommitted: that helper calls state.Init (a
// second, independent state file) and git-commits the state file itself, to
// isolate wave-commit's git side effects in tests built on initGitFixture.
// newBaseSyncFixture's state file is deliberately gitignored (see its own
// doc comment: the managed .gitignore "keeps the run's state file ... out of
// git status"), and base-sync only reads/writes st.Data -- it never cares how
// the file was created. Layering seedExecStateCommitted's state.Init + git
// commit on top of newBaseSyncFixture would fight that invariant (a second
// state file for the same branch, and a commit of a file the fixture means
// to keep untracked). So this test reuses newBaseSyncFixture's real-git setup
// (origin remote, "other" clone, config) and its already-initialized state
// file, and seeds the two completed waves directly via state.Find/state.Write.
func TestBaseSyncKeepsWaveAncestry(t *testing.T) {
	fx := newBaseSyncFixture(t, "")

	// Simulate two waves this run already committed, each its own real
	// commit on the feature branch.
	writeFile(t, filepath.Join(fx.root, "wave1.txt"), "wave 1 work\n")
	mustRun(t, fx.root, "git", "add", ".")
	mustRun(t, fx.root, "git", "commit", "-m", "wave 1 work")
	wave1SHA := gitOutTrim(t, fx.root, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(fx.root, "wave2.txt"), "wave 2 work\n")
	mustRun(t, fx.root, "git", "add", ".")
	mustRun(t, fx.root, "git", "commit", "-m", "wave 2 work")
	wave2SHA := gitOutTrim(t, fx.root, "rev-parse", "HEAD")

	st, err := state.Find(fx.root, "execute", "feature")
	if err != nil || st == nil {
		t.Fatalf("find state: %v", err)
	}
	st.Data["waves"] = []any{
		map[string]any{"number": 1, "status": "completed", "committedSha": wave1SHA, "tasks": []any{}},
		map[string]any{"number": 2, "status": "completed", "committedSha": wave2SHA, "tasks": []any{}},
	}
	if err := state.Write(st); err != nil {
		t.Fatalf("write state: %v", err)
	}

	// Someone else merges to the base branch while this run is in progress.
	// A brand-new file keeps the merge conflict-free (it touches nothing
	// wave1/wave2 already modified).
	fx.pushToOriginMain(t, "base-ancestry.txt", "base change\n")

	res, err := fx.baseSync(t, 3)
	if err != nil {
		t.Fatalf("base-sync: %v", err)
	}
	if res.Status != "merged" || res.Behind != 1 {
		t.Fatalf("base-sync result = %+v, want a clean merge 1 commit behind", res)
	}

	newHead := gitOutTrim(t, fx.root, "rev-parse", "HEAD")
	if res.SHA != newHead {
		t.Errorf("base-sync sha = %q, want new HEAD %q", res.SHA, newHead)
	}

	for _, sha := range []string{wave1SHA, wave2SHA} {
		if _, err := execRun(fx.root, "git", "merge-base", "--is-ancestor", sha, "HEAD"); err != nil {
			t.Errorf("wave commit %s is no longer an ancestor of HEAD after base-sync: %v", sha, err)
		}
	}

	data := readExecState(t, fx.root, "feature")
	cross := execGitCrossCheckWaves(fx.root, data)
	if cross.Status != "confirmed" || len(cross.Mismatches) != 0 {
		t.Errorf("execGitCrossCheckWaves = %+v, want confirmed with no mismatches", cross)
	}

	for _, tc := range []struct {
		wave int
		sha  string
	}{
		{1, wave1SHA},
		{2, wave2SHA},
	} {
		res, err := executeState(fx.root, fx.root, ExecuteStateIn{
			Action:  "wave-commit",
			Branch:  "feature",
			Wave:    intPtr(tc.wave),
			Message: "should not be used",
		}, fixedClock(testNow))
		if err != nil {
			t.Fatalf("wave-commit wave %d: %v", tc.wave, err)
		}
		out, ok := res.(ExecWaveCommitOut)
		if !ok {
			t.Fatalf("wave-commit wave %d result = %T, want ExecWaveCommitOut", tc.wave, res)
		}
		if !out.Idempotent {
			t.Errorf("wave-commit wave %d Idempotent = false, want true", tc.wave)
		}
		if out.SHA != tc.sha {
			t.Errorf("wave-commit wave %d SHA = %q, want %q", tc.wave, out.SHA, tc.sha)
		}
	}

	assertStateMatchesSchema(t, fx.statePath)
}

// baseSyncResolve calls base-sync-resolve for fx's run.
func (fx baseSyncFixture) baseSyncResolve(t *testing.T, wave int, abort bool) (ExecBaseSyncOut, error) {
	t.Helper()
	out, err := executeState(fx.root, fx.root, ExecuteStateIn{Action: "base-sync-resolve", Branch: "feature", Wave: intPtr(wave), Abort: abort}, fixedClock(testNow))
	if err != nil {
		return ExecBaseSyncOut{}, err
	}
	res, ok := out.(ExecBaseSyncOut)
	if !ok {
		t.Fatalf("base-sync-resolve result = %T, want ExecBaseSyncOut", out)
	}
	return res, nil
}

// mergeInProgress reports whether fx.root currently has a merge in progress.
func (fx baseSyncFixture) mergeInProgress(t *testing.T) bool {
	t.Helper()
	_, err := execRun(fx.root, "git", "rev-parse", "-q", "--verify", "MERGE_HEAD")
	return err == nil
}

// startBaseSyncConflict drives fx.baseSync into a "conflict" status by
// pushing a conflicting README.md change to origin/main while the feature
// branch has its own conflicting edit, and returns the pre-sync HEAD.
func (fx baseSyncFixture) startBaseSyncConflict(t *testing.T, wave int) (headBefore string) {
	t.Helper()
	fx.pushToOriginMain(t, "README.md", "# base change\n")
	writeFile(t, filepath.Join(fx.root, "README.md"), "# feature change\n")
	mustRun(t, fx.root, "git", "commit", "-am", "feature readme")
	headBefore = gitOutTrim(t, fx.root, "rev-parse", "HEAD")

	res, err := fx.baseSync(t, wave)
	if err != nil {
		t.Fatalf("base-sync: %v", err)
	}
	if res.Status != "conflict" {
		t.Fatalf("setup: base-sync status = %q, want conflict", res.Status)
	}
	if !fx.mergeInProgress(t) {
		t.Fatal("setup: expected a merge in progress after conflict")
	}
	return headBefore
}

// TestExecuteBaseSyncResolve drives base-sync-resolve through every outcome
// with real git: abort with a merge in progress, abort with none (idempotent
// no-op), unresolved conflicts blocking resolve (both the live-unmerged case
// and the "git add"-without-fixing-content case), and a clean resolve that
// commits and records sha. Every case that touches the state file asserts
// the wave's baseSyncs[] entry was updated in place, never appended.
func TestExecuteBaseSyncResolve(t *testing.T) {
	t.Run("abort with merge in progress runs merge --abort", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		headBefore := fx.startBaseSyncConflict(t, 2)

		res, err := fx.baseSyncResolve(t, 2, true)
		if err != nil {
			t.Fatalf("base-sync-resolve: %v", err)
		}
		if res.Status != "aborted" {
			t.Errorf("status = %q, want aborted", res.Status)
		}
		if len(res.Warnings) != 1 || res.Warnings[0] != "base-sync aborted: continuing on the previous base" {
			t.Errorf("warnings = %q, want [%q]", res.Warnings, "base-sync aborted: continuing on the previous base")
		}
		if res.Next == nil || res.Next.Instruction != "Call wave-start for wave 3." {
			t.Errorf("next = %+v, want \"Call wave-start for wave 3.\"", res.Next)
		}
		if fx.mergeInProgress(t) {
			t.Error("merge still in progress after abort")
		}
		if head := gitOutTrim(t, fx.root, "rev-parse", "HEAD"); head != headBefore {
			t.Errorf("HEAD = %s, want pre-sync HEAD %s", head, headBefore)
		}

		entries := fx.baseSyncs(t)
		if len(entries) != 1 {
			t.Fatalf("baseSyncs has %d entries, want 1 (updated in place): %v", len(entries), entries)
		}
		if entries[0]["status"] != "aborted" {
			t.Errorf("baseSyncs[0].status = %v, want aborted", entries[0]["status"])
		}
		assertStateMatchesSchema(t, fx.statePath)
	})

	t.Run("abort with no merge in progress is a safe no-op", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")

		for i := 0; i < 2; i++ {
			res, err := fx.baseSyncResolve(t, 2, true)
			if err != nil {
				t.Fatalf("call %d: base-sync-resolve: %v", i, err)
			}
			if res.Status != "aborted" {
				t.Errorf("call %d: status = %q, want aborted", i, res.Status)
			}
			want := "base-sync-resolve: no merge in progress; nothing to abort"
			if len(res.Warnings) != 1 || res.Warnings[0] != want {
				t.Errorf("call %d: warnings = %q, want [%q]", i, res.Warnings, want)
			}
		}
	})

	t.Run("no merge in progress without abort is a DomainError", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")

		_, err := fx.baseSyncResolve(t, 2, false)
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
		if de.Msg != "base-sync-resolve: no merge in progress" {
			t.Errorf("Msg = %q", de.Msg)
		}
		if de.Suggestion != "Call wave-start for the next wave." {
			t.Errorf("Suggestion = %q", de.Suggestion)
		}
	})

	t.Run("unmerged files remaining blocks resolve", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.startBaseSyncConflict(t, 2)

		_, err := fx.baseSyncResolve(t, 2, false)
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
		if !strings.Contains(de.Msg, "README.md") {
			t.Errorf("Msg = %q, want it to list README.md", de.Msg)
		}
		wantSuggestion := "Resolve the listed files and call base-sync-resolve again, or call it with abort:true."
		if de.Suggestion != wantSuggestion {
			t.Errorf("Suggestion = %q, want %q", de.Suggestion, wantSuggestion)
		}
		if !fx.mergeInProgress(t) {
			t.Error("merge no longer in progress after a blocked resolve")
		}
		entries := fx.baseSyncs(t)
		if len(entries) != 1 || entries[0]["status"] != "conflict" {
			t.Errorf("baseSyncs = %v, want 1 entry still \"conflict\"", entries)
		}
	})

	t.Run("conflict markers surviving a premature git add block resolve", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		fx.startBaseSyncConflict(t, 2)

		// Simulate a worker that ran `git add` without actually removing the
		// conflict markers from the file's content: this clears git's
		// "unmerged" index state but the file content is still broken.
		mustRun(t, fx.root, "git", "add", "README.md")
		if unmerged, err := execRun(fx.root, "git", "diff", "--name-only", "--diff-filter=U"); err != nil || strings.TrimSpace(unmerged) != "" {
			t.Fatalf("setup: expected no unmerged files after git add, got %q (err=%v)", unmerged, err)
		}

		_, err := fx.baseSyncResolve(t, 2, false)
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
		if !strings.Contains(de.Msg, "README.md") {
			t.Errorf("Msg = %q, want it to list README.md", de.Msg)
		}
		if !fx.mergeInProgress(t) {
			t.Error("merge no longer in progress after a blocked resolve")
		}
	})

	t.Run("clean resolve commits and records sha", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		headBefore := fx.startBaseSyncConflict(t, 2)

		writeFile(t, filepath.Join(fx.root, "README.md"), "# resolved change\n")
		mustRun(t, fx.root, "git", "add", "README.md")

		res, err := fx.baseSyncResolve(t, 2, false)
		if err != nil {
			t.Fatalf("base-sync-resolve: %v", err)
		}
		if res.Status != "resolved" {
			t.Errorf("status = %q, want resolved", res.Status)
		}
		if res.SHA == "" {
			t.Error("sha is empty, want the new merge commit sha")
		}
		if res.Next == nil || res.Next.Instruction != "Call wave-start for wave 3." {
			t.Errorf("next = %+v, want \"Call wave-start for wave 3.\"", res.Next)
		}
		if fx.mergeInProgress(t) {
			t.Error("merge still in progress after a clean resolve")
		}
		head := gitOutTrim(t, fx.root, "rev-parse", "HEAD")
		if res.SHA != head || head == headBefore {
			t.Errorf("sha = %q, HEAD = %q (before %q); want sha = new HEAD", res.SHA, head, headBefore)
		}
		if parents := strings.Fields(gitOutTrim(t, fx.root, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
			t.Errorf("HEAD is not a merge commit: rev-list --parents = %v", parents)
		}
		if st := gitOutTrim(t, fx.root, "status", "--porcelain"); st != "" {
			t.Errorf("tree dirty after resolve:\n%s", st)
		}

		entries := fx.baseSyncs(t)
		if len(entries) != 1 {
			t.Fatalf("baseSyncs has %d entries, want 1 (updated in place): %v", len(entries), entries)
		}
		if entries[0]["status"] != "resolved" {
			t.Errorf("baseSyncs[0].status = %v, want resolved", entries[0]["status"])
		}
		if entries[0]["sha"] != res.SHA {
			t.Errorf("baseSyncs[0].sha = %v, want %s", entries[0]["sha"], res.SHA)
		}
		assertStateMatchesSchema(t, fx.statePath)
	})

	t.Run("wave is required", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		_, err := executeState(fx.root, fx.root, ExecuteStateIn{Action: "base-sync-resolve", Branch: "feature"}, fixedClock(testNow))
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
		}
	})

	t.Run("wave below 1 is rejected", func(t *testing.T) {
		fx := newBaseSyncFixture(t, "")
		for _, wave := range []int{0, -1} {
			_, err := executeState(fx.root, fx.root, ExecuteStateIn{Action: "base-sync-resolve", Branch: "feature", Wave: intPtr(wave)}, fixedClock(testNow))
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("wave %d: err = %v (%T), want *mcpserver.DomainError", wave, err, err)
			}
			want := fmt.Sprintf("wave must be 1 or greater, got %d", wave)
			if de.Msg != want {
				t.Errorf("wave %d: msg = %q, want %q", wave, de.Msg, want)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Ledger: ledger_skip records a stopped review worker in run.meta
// ---------------------------------------------------------------------------

// ledgerSkipRunID is the run id of the review run that the ledger_skip tests
// seed.
const ledgerSkipRunID = "review-skip-run"

// seedLedgerSkipRun writes the run.meta that review_prepare writes, with
// docs-review and security in wave 1 and performance in wave 2.
func seedLedgerSkipRun(t *testing.T, root string) {
	t.Helper()
	waves := [][]string{{"docs-review", "security"}, {"performance"}}
	if err := writeReviewRunMeta(root, "feat/x", ledgerSkipRunID, testNow, waves); err != nil {
		t.Fatalf("seed run.meta: %v", err)
	}
}

// ledgerSkip runs ledger_skip for the seeded review run.
func ledgerSkip(root, workerID, reason string) (any, error) {
	return executeState(root, root, ExecuteStateIn{
		Action:   "ledger_skip",
		RunID:    ledgerSkipRunID,
		WorkerID: workerID,
		Reason:   reason,
	}, fixedClock(testNow))
}

// ledgerSkipMetaBytes returns the raw run.meta bytes of the seeded review run.
func ledgerSkipMetaBytes(t *testing.T, root string) []byte {
	t.Helper()
	raw, err := os.ReadFile(ledgerRunMetaPath(root, ledgerSkipRunID))
	if err != nil {
		t.Fatalf("read run.meta: %v", err)
	}
	return raw
}

// ledgerDirNames returns the sorted entry names of a ledger run folder.
func ledgerDirNames(t *testing.T, root, runID string) []string {
	t.Helper()
	entries, err := os.ReadDir(ledgerDir(root, runID))
	if err != nil {
		t.Fatalf("read ledger dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// TestExecState_LedgerSkip_SetsStopReason checks that ledger_skip sets stopReason on only the named dimension for each of the 3 reasons, returns the next hint, and changes nothing else in run.meta.
func TestExecState_LedgerSkip_SetsStopReason(t *testing.T) {
	for _, reason := range []string{reviewStopStalled, reviewStopMissing, reviewStopUnstopped} {
		t.Run(reason, func(t *testing.T) {
			root := t.TempDir()
			seedLedgerSkipRun(t, root)
			before, _ := readLedgerRunMeta(t, root, ledgerSkipRunID)

			result, err := ledgerSkip(root, "security", reason)
			if err != nil {
				t.Fatalf("ledger_skip: %v", err)
			}
			want := map[string]any{"ok": true, "workerId": "security", "stopReason": reason, "next": "Continue Step 3 of review."}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %v, want %v", result, want)
			}

			after, raw := readLedgerRunMeta(t, root, ledgerSkipRunID)
			if n := strings.Count(string(raw), "stopReason"); n != 1 {
				t.Errorf("run.meta holds %d stopReason keys, want 1:\n%s", n, raw)
			}
			for _, d := range after.Dimensions {
				wantReason := ""
				if d.WorkerID == "security" {
					wantReason = reason
				}
				if d.StopReason != wantReason {
					t.Errorf("dimension %s stopReason = %q, want %q", d.WorkerID, d.StopReason, wantReason)
				}
			}
			// Everything else in run.meta stays as review_prepare wrote it.
			for i := range after.Dimensions {
				after.Dimensions[i].StopReason = ""
			}
			if !reflect.DeepEqual(after, before) {
				t.Errorf("run.meta changed beyond stopReason:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

// TestExecState_LedgerSkip_ReplacesEarlierReasonAndKeepsOtherWorkers checks that a later ledger_skip replaces the stopReason of the same worker and keeps the stopReason of the other workers.
func TestExecState_LedgerSkip_ReplacesEarlierReasonAndKeepsOtherWorkers(t *testing.T) {
	root := t.TempDir()
	seedLedgerSkipRun(t, root)

	steps := []struct{ worker, reason, wantPrior string }{
		{"docs-review", reviewStopStalled, ""},
		{"performance", reviewStopMissing, ""},
		{"docs-review", reviewStopUnstopped, reviewStopStalled},
	}
	for _, s := range steps {
		result, err := ledgerSkip(root, s.worker, s.reason)
		if err != nil {
			t.Fatalf("ledger_skip %s %s: %v", s.worker, s.reason, err)
		}
		m := result.(map[string]any)
		prior, present := m["priorStopReason"]
		if s.wantPrior == "" && present {
			t.Errorf("ledger_skip %s %s: priorStopReason = %v, want the key absent", s.worker, s.reason, prior)
		}
		if s.wantPrior != "" && prior != s.wantPrior {
			t.Errorf("ledger_skip %s %s: priorStopReason = %v, want %q", s.worker, s.reason, prior, s.wantPrior)
		}
	}

	meta, _ := readLedgerRunMeta(t, root, ledgerSkipRunID)
	got := map[string]string{}
	for _, d := range meta.Dimensions {
		got[d.WorkerID] = d.StopReason
	}
	want := map[string]string{"docs-review": reviewStopUnstopped, "security": "", "performance": reviewStopMissing}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stop reasons = %v, want %v", got, want)
	}
}

// TestExecState_LedgerSkip_TouchesNoWorkerFile checks that ledger_skip leaves the ledger_status output, the worker files and the entries of the ledger folder unchanged, and returns a warning only for the worker that already checked out.
func TestExecState_LedgerSkip_TouchesNoWorkerFile(t *testing.T) {
	root := t.TempDir()
	seedLedgerSkipRun(t, root)
	for _, w := range []string{"docs-review", "security"} {
		ledgerCheckin(t, root, root, ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: w, Branch: "feat/x"}, testNow)
	}
	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "ledger_checkout", RunID: ledgerSkipRunID, WorkerID: "docs-review", Findings: "[]",
	}, fixedClock(testNow)); err != nil {
		t.Fatalf("ledger_checkout: %v", err)
	}

	statusIn := ExecuteStateIn{
		Action:          "ledger_status",
		RunID:           ledgerSkipRunID,
		TimeoutSeconds:  60,
		ExpectedWorkers: []string{"docs-review", "security", "performance"},
	}
	statusBefore, err := executeState(root, root, statusIn, fixedClock(testNow.Add(time.Hour)))
	if err != nil {
		t.Fatalf("ledger_status before: %v", err)
	}
	filesBefore := map[string][]byte{}
	for _, w := range []string{"docs-review", "security"} {
		raw, err := os.ReadFile(ledgerFilePath(root, ledgerSkipRunID, w))
		if err != nil {
			t.Fatalf("read worker file %s: %v", w, err)
		}
		filesBefore[w] = raw
	}
	namesBefore := ledgerDirNames(t, root, ledgerSkipRunID)

	// One worker checked out, one checked in only, one without a ledger file.
	for _, w := range []string{"docs-review", "security", "performance"} {
		result, err := ledgerSkip(root, w, reviewStopStalled)
		if err != nil {
			t.Fatalf("ledger_skip %s: %v", w, err)
		}
		warnings, present := result.(map[string]any)["warnings"]
		if w == "docs-review" {
			want := []string{"worker already checked out; the dashboard shows it as done and ignores the stop reason"}
			if !reflect.DeepEqual(warnings, want) {
				t.Errorf("ledger_skip %s: warnings = %v, want %v", w, warnings, want)
			}
		} else if present {
			t.Errorf("ledger_skip %s: warnings = %v, want the key absent", w, warnings)
		}
	}

	statusAfter, err := executeState(root, root, statusIn, fixedClock(testNow.Add(time.Hour)))
	if err != nil {
		t.Fatalf("ledger_status after: %v", err)
	}
	if !reflect.DeepEqual(statusAfter, statusBefore) {
		t.Errorf("ledger_status changed:\nbefore %v\nafter  %v", statusBefore, statusAfter)
	}
	for w, before := range filesBefore {
		after, err := os.ReadFile(ledgerFilePath(root, ledgerSkipRunID, w))
		if err != nil {
			t.Fatalf("read worker file %s after: %v", w, err)
		}
		if string(after) != string(before) {
			t.Errorf("worker file %s changed:\nbefore %s\nafter  %s", w, before, after)
		}
	}
	if namesAfter := ledgerDirNames(t, root, ledgerSkipRunID); !reflect.DeepEqual(namesAfter, namesBefore) {
		t.Errorf("ledger folder entries = %v, want %v (no worker file or temp file added)", namesAfter, namesBefore)
	}
}

// TestExecState_LedgerSkip_SharedWorkerID checks that when 2 dimensions of
// run.meta share a workerId (review_prepare gives "Docs Review" and
// "docs-review" the same id), ledger_skip sets the stopReason on both and on
// no other dimension.
func TestExecState_LedgerSkip_SharedWorkerID(t *testing.T) {
	root := t.TempDir()
	waves := [][]string{{"Docs Review", "docs-review"}, {"security"}}
	if err := writeReviewRunMeta(root, "feat/x", ledgerSkipRunID, testNow, waves); err != nil {
		t.Fatalf("seed run.meta: %v", err)
	}

	if _, err := ledgerSkip(root, "docs-review", reviewStopMissing); err != nil {
		t.Fatalf("ledger_skip: %v", err)
	}

	meta, _ := readLedgerRunMeta(t, root, ledgerSkipRunID)
	got := map[string]string{}
	for _, d := range meta.Dimensions {
		got[d.Name] = d.StopReason
	}
	want := map[string]string{"Docs Review": reviewStopMissing, "docs-review": reviewStopMissing, "security": ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stop reasons by dimension = %v, want %v", got, want)
	}
}

// TestExecState_LedgerSkip_MissingRunMeta checks that ledger_skip without a run.meta returns a DomainError that points at review_prepare and creates no ledger folder.
func TestExecState_LedgerSkip_MissingRunMeta(t *testing.T) {
	root := t.TempDir()

	_, err := ledgerSkip(root, "security", reviewStopStalled)

	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
	}
	if want := "run.meta not found for runId " + ledgerSkipRunID; de.Msg != want {
		t.Errorf("Msg = %q, want %q", de.Msg, want)
	}
	const wantSuggestion = "Pass the run_id from the review_prepare manifest of this review run. A dry run or a run with zero waves has no run.meta."
	if de.Suggestion != wantSuggestion {
		t.Errorf("Suggestion = %q, want %q", de.Suggestion, wantSuggestion)
	}
	if _, statErr := os.Stat(ledgerDir(root, ledgerSkipRunID)); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("ledger folder stat error = %v, want not-exist (ledger_skip must not create it)", statErr)
	}
}

// TestExecState_LedgerSkip_RunMetaWithoutDimensions checks that ledger_skip on the fallback run.meta of a check-in, which has no planned dimensions, returns a DomainError and leaves run.meta unchanged.
func TestExecState_LedgerSkip_RunMetaWithoutDimensions(t *testing.T) {
	root := t.TempDir()
	// A check-in without review_prepare writes the fallback run.meta, which
	// has no planned dimensions.
	ledgerCheckin(t, root, root, ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: "security", Branch: "feat/x"}, testNow)
	before := ledgerSkipMetaBytes(t, root)

	_, err := ledgerSkip(root, "security", reviewStopStalled)

	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
	}
	if want := `workerId "security" is not a planned dimension of run ` + ledgerSkipRunID; de.Msg != want {
		t.Errorf("Msg = %q, want %q", de.Msg, want)
	}
	const wantSuggestion = "run.meta holds no planned dimensions: a ledger_checkin wrote it, not review_prepare. Pass the run_id from the review_prepare manifest of this review run."
	if de.Suggestion != wantSuggestion {
		t.Errorf("Suggestion = %q, want %q", de.Suggestion, wantSuggestion)
	}
	if after := ledgerSkipMetaBytes(t, root); string(after) != string(before) {
		t.Errorf("run.meta changed:\nbefore %s\nafter  %s", before, after)
	}
}

// TestExecState_LedgerSkip_UnknownWorker checks that ledger_skip for a worker that is not a planned dimension returns a DomainError that lists the planned worker ids and leaves run.meta unchanged.
func TestExecState_LedgerSkip_UnknownWorker(t *testing.T) {
	root := t.TempDir()
	seedLedgerSkipRun(t, root)
	before := ledgerSkipMetaBytes(t, root)

	_, err := ledgerSkip(root, "not-planned", reviewStopStalled)

	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
	}
	if !strings.Contains(de.Msg, "not-planned") {
		t.Errorf("Msg = %q, want it to name the unknown worker", de.Msg)
	}
	const wantPlanned = "docs-review, security, performance"
	if !strings.Contains(de.Suggestion, wantPlanned) {
		t.Errorf("Suggestion = %q, want it to list %q", de.Suggestion, wantPlanned)
	}
	if after := ledgerSkipMetaBytes(t, root); string(after) != string(before) {
		t.Errorf("run.meta changed:\nbefore %s\nafter  %s", before, after)
	}
}

// TestExecState_LedgerSkip_InvalidInput checks that ledger_skip rejects a missing or unsafe runId or workerId and a reason outside the 3 stop reasons with a DomainError, and leaves run.meta unchanged.
func TestExecState_LedgerSkip_InvalidInput(t *testing.T) {
	tests := []struct {
		name           string
		in             ExecuteStateIn
		wantMsg        string
		wantSuggestion string
	}{
		{
			name:           "empty runId",
			in:             ExecuteStateIn{WorkerID: "security", Reason: reviewStopStalled},
			wantMsg:        "runId is required",
			wantSuggestion: "runId",
		},
		{
			name:           "empty workerId",
			in:             ExecuteStateIn{RunID: ledgerSkipRunID, Reason: reviewStopStalled},
			wantMsg:        "workerId is required",
			wantSuggestion: "workerId",
		},
		{
			name:           "unsafe runId",
			in:             ExecuteStateIn{RunID: "../x", WorkerID: "security", Reason: reviewStopStalled},
			wantMsg:        `runId contains invalid characters (expected only [A-Za-z0-9_-]): "../x"`,
			wantSuggestion: "runId",
		},
		{
			name:           "unsafe workerId",
			in:             ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: "a/b", Reason: reviewStopStalled},
			wantMsg:        `workerId contains invalid characters (expected only [A-Za-z0-9_-]): "a/b"`,
			wantSuggestion: "workerId",
		},
		{
			name:           "empty reason",
			in:             ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: "security"},
			wantMsg:        `reason "" is not a stop reason`,
			wantSuggestion: "stalled, missing, unstopped",
		},
		{
			name:           "unknown reason",
			in:             ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: "security", Reason: "bogus"},
			wantMsg:        `reason "bogus" is not a stop reason`,
			wantSuggestion: "stalled, missing, unstopped",
		},
		{
			name:           "reason in another case",
			in:             ExecuteStateIn{RunID: ledgerSkipRunID, WorkerID: "security", Reason: "Stalled"},
			wantMsg:        `reason "Stalled" is not a stop reason`,
			wantSuggestion: "stalled, missing, unstopped",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			seedLedgerSkipRun(t, root)
			before := ledgerSkipMetaBytes(t, root)
			tt.in.Action = "ledger_skip"

			_, err := executeState(root, root, tt.in, fixedClock(testNow))

			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
			}
			if de.Msg != tt.wantMsg {
				t.Errorf("Msg = %q, want %q", de.Msg, tt.wantMsg)
			}
			if !strings.Contains(de.Suggestion, tt.wantSuggestion) {
				t.Errorf("Suggestion = %q, want it to contain %q", de.Suggestion, tt.wantSuggestion)
			}
			if after := ledgerSkipMetaBytes(t, root); string(after) != string(before) {
				t.Errorf("run.meta changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// TestExecState_LedgerSkip_CorruptRunMeta checks that ledger_skip on a run.meta that is not valid JSON returns a DataError with a Suggestion and leaves the file unchanged.
func TestExecState_LedgerSkip_CorruptRunMeta(t *testing.T) {
	root := t.TempDir()
	seedLedgerSkipRun(t, root)
	corrupt := []byte("{not json")
	if err := os.WriteFile(ledgerRunMetaPath(root, ledgerSkipRunID), corrupt, 0o644); err != nil {
		t.Fatalf("write corrupt run.meta: %v", err)
	}

	_, err := ledgerSkip(root, "security", reviewStopStalled)

	var de *mcpserver.DataError
	if !errors.As(err, &de) {
		t.Fatalf("err = %T %v, want *mcpserver.DataError", err, err)
	}
	if !strings.Contains(de.Suggestion, "review_prepare") {
		t.Errorf("Suggestion = %q, want it to point at review_prepare", de.Suggestion)
	}
	if after := ledgerSkipMetaBytes(t, root); string(after) != string(corrupt) {
		t.Errorf("run.meta changed: %s", after)
	}
}

// TestExecState_LedgerSkip_UnreadableRunMeta checks that ledger_skip returns an
// InfraError with a Suggestion when run.meta exists but cannot be read, and
// that it writes nothing.
func TestExecState_LedgerSkip_UnreadableRunMeta(t *testing.T) {
	root := t.TempDir()
	// A directory at the run.meta path: the path exists, so the read fails
	// with an I/O error and not with a not-found error.
	metaPath := ledgerRunMetaPath(root, ledgerSkipRunID)
	if err := os.MkdirAll(metaPath, 0o755); err != nil {
		t.Fatalf("make run.meta a directory: %v", err)
	}
	writes := 0
	useReviewWriteJSON(t, func(path string, v any) error {
		writes++
		return nil
	})

	_, err := ledgerSkip(root, "security", reviewStopStalled)

	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %T %v, want *mcpserver.InfraError", err, err)
	}
	if !strings.HasPrefix(ie.Msg, "read run.meta: ") {
		t.Errorf("Msg = %q, want the prefix %q", ie.Msg, "read run.meta: ")
	}
	if !strings.Contains(ie.Suggestion, metaPath) || !strings.Contains(ie.Suggestion, "retry ledger_skip") {
		t.Errorf("Suggestion = %q, want it to name %s and tell the caller to retry ledger_skip", ie.Suggestion, metaPath)
	}
	if ie.Cause == nil {
		t.Error("Cause is nil, want the read error")
	}
	if writes != 0 {
		t.Errorf("run.meta writes = %d, want 0", writes)
	}
}

// TestExecState_LedgerSkip_WriteFailureKeepsEarlierSkip checks that when the run.meta write of a second ledger_skip fails, the caller gets an InfraError and run.meta keeps the stopReason of the first call.
func TestExecState_LedgerSkip_WriteFailureKeepsEarlierSkip(t *testing.T) {
	root := t.TempDir()
	seedLedgerSkipRun(t, root)

	// The first write goes to disk. The second write fails.
	calls := 0
	var failedPath string
	var failedMeta reviewRunMeta
	useReviewWriteJSON(t, func(path string, v any) error {
		calls++
		if calls == 1 {
			return fsx.AtomicWriteJSON(path, v)
		}
		failedPath = path
		failedMeta = v.(reviewRunMeta)
		return errors.New("disk full")
	})

	if _, err := ledgerSkip(root, "docs-review", reviewStopStalled); err != nil {
		t.Fatalf("first ledger_skip: %v", err)
	}
	afterFirst := ledgerSkipMetaBytes(t, root)

	_, err := ledgerSkip(root, "security", reviewStopMissing)

	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("second ledger_skip err = %T %v, want *mcpserver.InfraError", err, err)
	}
	if !strings.Contains(ie.Msg, "disk full") {
		t.Errorf("Msg = %q, want it to carry the write error", ie.Msg)
	}
	if !strings.Contains(ie.Suggestion, "ledger_skip") {
		t.Errorf("Suggestion = %q, want it to tell the caller to retry ledger_skip", ie.Suggestion)
	}
	if want := ledgerRunMetaPath(root, ledgerSkipRunID); failedPath != want {
		t.Errorf("failed write path = %q, want %q", failedPath, want)
	}
	for _, d := range failedMeta.Dimensions {
		if d.WorkerID == "security" && d.StopReason != reviewStopMissing {
			t.Errorf("write attempt carried stopReason %q for security, want %q", d.StopReason, reviewStopMissing)
		}
	}

	// The first skip stays on disk. The failed one is not there.
	if afterSecond := ledgerSkipMetaBytes(t, root); string(afterSecond) != string(afterFirst) {
		t.Errorf("run.meta changed by the failed write:\nbefore %s\nafter  %s", afterFirst, afterSecond)
	}
	meta, _ := readLedgerRunMeta(t, root, ledgerSkipRunID)
	got := map[string]string{}
	for _, d := range meta.Dimensions {
		got[d.WorkerID] = d.StopReason
	}
	want := map[string]string{"docs-review": reviewStopStalled, "security": "", "performance": ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("persisted stop reasons = %v, want %v", got, want)
	}
}

// TestExecState_LedgerSkip_ToolSurface checks that the execute_state tool lists ledger_skip in its description, action enum and reason enum, and names ledger_skip in the runId and workerId descriptions.
func TestExecState_LedgerSkip_ToolSurface(t *testing.T) {
	s := mcpserver.New("test", "0.0.0-test")
	RegisterExecuteStateTools(s)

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
		if candidate.Name == "execute_state" {
			tool = candidate
		}
	}
	if tool == nil {
		t.Fatal(`no "execute_state" tool registered`)
	}

	var line string
	for _, l := range strings.Split(tool.Description, "\n") {
		if strings.HasPrefix(l, "- ledger_skip: ") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("tool description has no ledger_skip line")
	}
	for _, want := range []string{
		"Requires runId, workerId, reason",
		"run.meta",
		"atomic write",
		"DomainError",
		"review_prepare",
		"DataError when run.meta is not valid JSON",
		"InfraError when run.meta cannot be read or written",
		"leaves run.meta as it was",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("ledger_skip description %q does not contain %q", line, want)
		}
	}

	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("marshal input schema: %v", err)
	}
	var schema struct {
		Properties map[string]struct {
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("unmarshal input schema: %v", err)
	}
	if got := schema.Properties["reason"].Enum; !reflect.DeepEqual(got, reviewStopReasons) {
		t.Errorf("reason enum = %v, want %v", got, reviewStopReasons)
	}
	if !strings.Contains(schema.Properties["reason"].Description, "ledger_skip only") {
		t.Errorf("reason description = %q, want it to say ledger_skip only", schema.Properties["reason"].Description)
	}
	for _, field := range []string{"runId", "workerId"} {
		if !strings.Contains(schema.Properties[field].Description, "ledger_skip") {
			t.Errorf("%s description = %q, want it to name ledger_skip", field, schema.Properties[field].Description)
		}
	}
	hasSkip := false
	for _, a := range schema.Properties["action"].Enum {
		if a == "ledger_skip" {
			hasSkip = true
		}
	}
	if !hasSkip {
		t.Errorf("action enum %v does not contain ledger_skip", schema.Properties["action"].Enum)
	}
}

// TestExecuteInitOpenspecHeaders: init refuses a plan that names an OpenSpec
// change whose artifacts are not authored. The DomainError carries the
// message and the suggestion, and no execute-state file is written. Plans with
// a Saved line, a Staging line or only a Source line pass the check.
func TestExecuteInitOpenspecHeaders(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		cases := []struct {
			name           string
			plan           string
			wantMsg        string
			wantSuggestion string
		}{
			{
				name:           "create only",
				plan:           "# Plan\n\n**Source:** openspec/changes/add-widget/\n**OpenSpec-Create:** add-widget\n" + demoTask,
				wantMsg:        `names OpenSpec change "add-widget" (**OpenSpec-Create:**), but its artifacts are not authored`,
				wantSuggestion: "Run /sdlc:plan on the plan again to finish the OpenSpec authoring, or remove the **OpenSpec-Create:** and **Source:** lines to ship without OpenSpec.",
			},
			{
				name:           "staging with TBD appendix",
				plan:           matPlanHeaders("add-widget") + "\n## OpenSpec Appendix\n\n[TBD: authored at the end of Step 6]\n",
				wantMsg:        `names OpenSpec change "add-widget", but its OpenSpec Appendix starts with [TBD`,
				wantSuggestion: "Run /sdlc:plan on the plan again to finish the OpenSpec authoring.",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				initGitFixture(t, root)
				seedInitConfig(t, root)
				planPath := filepath.Join(root, "plan.md")
				writeFile(t, planPath, tc.plan)

				_, err := executeState(root, root, ExecuteStateIn{
					Action:   "init",
					Branch:   "feat/test",
					Quality:  "standard",
					PlanPath: planPath,
				}, fixedClock(testNow))
				de, ok := err.(*mcpserver.DomainError)
				if !ok {
					t.Fatalf("err = %T (%v), want *mcpserver.DomainError", err, err)
				}
				if !strings.Contains(de.Msg, tc.wantMsg) || !strings.Contains(de.Msg, planPath) {
					t.Errorf("Msg = %q, want it to contain %q and the plan path", de.Msg, tc.wantMsg)
				}
				if de.Suggestion != tc.wantSuggestion {
					t.Errorf("Suggestion = %q, want %q", de.Suggestion, tc.wantSuggestion)
				}
				st, findErr := state.Find(root, "execute", "feat/test")
				if findErr != nil {
					t.Fatalf("state.Find: %v", findErr)
				}
				if st != nil {
					t.Fatalf("execute state file exists at %s after a refusal; want none", st.Path)
				}
			})
		}
	})

	t.Run("passes", func(t *testing.T) {
		plans := map[string]string{
			"saved":       "# Plan\n\n**OpenSpec-Create:** add-widget\n**OpenSpec-Saved:** openspec/changes/add-widget/ (branch feat/test)\n" + demoTask,
			"source only": "# Plan\n\n**Source:** conversation context\n" + demoTask,
		}
		for name, plan := range plans {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				initGitFixture(t, root)
				seedInitConfig(t, root)
				planPath := filepath.Join(root, "plan.md")
				writeFile(t, planPath, plan)

				if _, err := executeState(root, root, ExecuteStateIn{
					Action:   "init",
					Branch:   "feat/test",
					Quality:  "standard",
					PlanPath: planPath,
				}, fixedClock(testNow)); err != nil {
					t.Fatalf("init: %v", err)
				}
			})
		}
	})
}

// ---------------------------------------------------------------------------
// instruction records — instructions-next and instruction-record
// ---------------------------------------------------------------------------

var execInstrT0 = time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)

// execInstrConfig writes a team config with one execute instruction for each
// text, and points the user-level config at a file that does not exist.
func execInstrConfig(t *testing.T, root string, texts ...string) {
	t.Helper()
	var b strings.Builder
	for _, text := range texts {
		fmt.Fprintf(&b, "[[instructions.execute]]\ntext = %q\n\n", text)
	}
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), b.String())
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "user-local.toml"))
}

// execInstrFixture creates an execute state on branch, with no instructions
// key, under a root whose config holds the given execute instructions. It
// returns the root and the state file path.
func execInstrFixture(t *testing.T, branch string, texts ...string) (root, path string) {
	t.Helper()
	root = t.TempDir()
	execInstrConfig(t, root, texts...)
	createExecState(t, root, branch, map[string]any{"branch": branch})
	st, err := state.Find(root, "execute", branch)
	if err != nil || st == nil {
		t.Fatalf("find state: %v", err)
	}
	return root, st.Path
}

// execInstrSeeded is execInstrFixture with the records already seeded
// pending from the config list.
func execInstrSeeded(t *testing.T, branch string, texts ...string) (root, path string) {
	t.Helper()
	root, path = execInstrFixture(t, branch, texts...)
	data := readStateData(t, path)
	instrSeed(data, instrList("execute", texts...))
	writeStateData(t, path, data)
	return root, path
}

func execInstrCall(root, branch string, in ExecuteStateIn, at time.Time) (any, error) {
	in.Branch = branch
	return executeState(root, root, in, fixedClock(at))
}

func execInstrNext(t *testing.T, root, branch string, at time.Time) InstructionsNextOut {
	t.Helper()
	out, err := execInstrCall(root, branch, ExecuteStateIn{Action: "instructions-next"}, at)
	if err != nil {
		t.Fatalf("instructions-next: %v", err)
	}
	next, ok := out.(InstructionsNextOut)
	if !ok {
		t.Fatalf("output = %#v, want InstructionsNextOut", out)
	}
	return next
}

func execInstrRecordIn(number int, status, outcome string) ExecuteStateIn {
	return ExecuteStateIn{
		Action:             "instruction-record",
		InstructionNumber:  intPtr(number),
		InstructionStatus:  instrStrPtr(status),
		InstructionOutcome: instrStrPtr(outcome),
	}
}

// useExecStateWrite replaces execStateWriteFunc for one test and restores it
// afterwards.
func useExecStateWrite(t *testing.T, fn func(st *state.State) error) {
	t.Helper()
	prev := execStateWriteFunc
	execStateWriteFunc = fn
	t.Cleanup(func() { execStateWriteFunc = prev })
}

func assertExecInstrWriteError(t *testing.T, err error) {
	t.Helper()
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %v, want InfraError", err)
	}
	if want := "cannot write the execute state: disk full"; ie.Msg != want {
		t.Errorf("msg = %q, want %q", ie.Msg, want)
	}
	if want := "Continue to cleanup. A --resume run closes the record. If writes keep failing, check that the execute state folder is writable."; ie.Suggestion != want {
		t.Errorf("suggestion = %q, want %q", ie.Suggestion, want)
	}
}

// TestExecuteStateInstructionNextSeedsAndRecords walks the execute list from
// the seed on the first call to the (none) result.
func TestExecuteStateInstructionNextSeedsAndRecords(t *testing.T) {
	const branch = "feat/exec-instr-walk"
	root, path := execInstrFixture(t, branch, "Post in chat.", "Tag the release.")

	next := execInstrNext(t, root, branch, execInstrT0)
	if next.Instruction == nil || next.Instruction.Key != "execute" || next.Instruction.Number != 1 || next.Instruction.Source != "team" {
		t.Fatalf("instruction = %+v, want execute #1 (team)", next.Instruction)
	}
	if got, want := next.Summary, `execute #1 (team) "Post in chat."`; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if next.Remaining != 1 {
		t.Errorf("remaining = %d, want 1", next.Remaining)
	}
	if got, want := next.Next, "Do instruction execute #1, then call instruction-record."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	if got, want := storedRecords(t, path), []string{"execute#1 running ", "execute#2 pending "}; !slices.Equal(got, want) {
		t.Fatalf("stored = %q, want %q", got, want)
	}
	if got := storedRecord(t, path, 0)["startedAt"]; got != "2026-11-14T09:00:00Z" {
		t.Errorf("startedAt = %v, want 2026-11-14T09:00:00Z", got)
	}

	// A config change after the seed does not change the stored list.
	execInstrConfig(t, root, "Other text.")

	out, err := execInstrCall(root, branch, execInstrRecordIn(1, "done", "posted"), execInstrT0.Add(5*time.Second))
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
	if got, want := rec.Next, "Call instructions-next."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	stored := storedRecord(t, path, 0)
	if stored["status"] != "done" || stored["outcome"] != "posted" || stored["endedAt"] != "2026-11-14T09:00:05Z" {
		t.Errorf("stored #1 = %v, want done, posted, endedAt 2026-11-14T09:00:05Z", stored)
	}

	next = execInstrNext(t, root, branch, execInstrT0)
	if next.Instruction == nil || next.Instruction.Number != 2 || next.Instruction.Text != "Tag the release." || next.Remaining != 0 {
		t.Fatalf("next = %+v, want execute #2 \"Tag the release.\" with remaining 0", next)
	}
	if _, err := execInstrCall(root, branch, execInstrRecordIn(2, "failed", "no tag"), execInstrT0); err != nil {
		t.Fatalf("instruction-record: %v", err)
	}

	// No record is left: next returns (none) and writes nothing.
	useExecStateWrite(t, func(*state.State) error { t.Fatal("write on a (none) result"); return nil })
	next = execInstrNext(t, root, branch, execInstrT0)
	if next.Instruction != nil || next.Remaining != 0 {
		t.Errorf("next = %+v, want (none) and remaining 0", next)
	}
	if got, want := next.Next, "No open instruction for execute. Call cleanup."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	raw, _ := json.Marshal(next)
	if !strings.Contains(string(raw), `"instruction":null`) {
		t.Errorf("JSON = %s, want instruction null", raw)
	}
	if got, want := storedRecords(t, path), []string{"execute#1 done posted", "execute#2 failed no tag"}; !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

// TestExecuteStateInstructionNextEmptyList proves an empty execute list
// returns the cleanup next value and writes nothing.
func TestExecuteStateInstructionNextEmptyList(t *testing.T) {
	const branch = "feat/exec-instr-empty"
	root, path := execInstrFixture(t, branch)
	useExecStateWrite(t, func(*state.State) error { t.Fatal("write on an empty list"); return nil })
	next := execInstrNext(t, root, branch, execInstrT0)
	if next.Instruction != nil || next.Remaining != 0 {
		t.Errorf("next = %+v, want (none) and remaining 0", next)
	}
	if got, want := next.Next, "No instructions for execute. Call cleanup."; got != want {
		t.Errorf("next = %q, want %q", got, want)
	}
	if _, ok := readStateData(t, path)["instructions"]; ok {
		t.Error("the state has an instructions key after an empty list")
	}
}

// TestExecuteStateInstructionNextConfigError proves a config error at the
// seed is a DataError and leaves the state unchanged.
func TestExecuteStateInstructionNextConfigError(t *testing.T) {
	const branch = "feat/exec-instr-config"
	root, path := execInstrFixture(t, branch)
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "[[instructions.execute]]\ntext = 5\n")
	before, _ := os.ReadFile(path)
	_, err := execInstrCall(root, branch, ExecuteStateIn{Action: "instructions-next"}, execInstrT0)
	var de *mcpserver.DataError
	if !errors.As(err, &de) || !strings.HasPrefix(de.Msg, "execute: config error") {
		t.Fatalf("err = %v, want DataError execute: config error", err)
	}
	if after, _ := os.ReadFile(path); string(before) != string(after) {
		t.Error("the refused call changed the state file")
	}
}

// TestExecuteStateInstructionInputsOtherAction proves another action refuses
// each of the 4 record inputs, also when it holds its zero value, and writes
// nothing.
func TestExecuteStateInstructionInputsOtherAction(t *testing.T) {
	set := map[string]func(in *ExecuteStateIn){
		"instructionNumber":  func(in *ExecuteStateIn) { in.InstructionNumber = intPtr(0) },
		"instructionAll":     func(in *ExecuteStateIn) { in.InstructionAll = instrBoolPtr(false) },
		"instructionStatus":  func(in *ExecuteStateIn) { in.InstructionStatus = instrStrPtr("") },
		"instructionOutcome": func(in *ExecuteStateIn) { in.InstructionOutcome = instrStrPtr("") },
	}
	for _, field := range instrInputFields {
		for _, action := range []string{"cleanup", "instructions-next", "read"} {
			t.Run(field+"/"+action, func(t *testing.T) {
				const branch = "feat/exec-instr-other"
				root, path := execInstrSeeded(t, branch, "x")
				before, _ := os.ReadFile(path)
				in := ExecuteStateIn{Action: action}
				set[field](&in)
				_, err := execInstrCall(root, branch, in, execInstrT0)
				var de *mcpserver.DomainError
				wantMsg := field + " is valid only with instruction-record"
				if !errors.As(err, &de) || de.Msg != wantMsg {
					t.Fatalf("err = %v, want DomainError %q", err, wantMsg)
				}
				if want := "Remove " + field + ", or use action instruction-record."; de.Suggestion != want {
					t.Errorf("suggestion = %q, want %q", de.Suggestion, want)
				}
				if after, _ := os.ReadFile(path); string(before) != string(after) {
					t.Error("the refused call changed the state file")
				}
			})
		}
	}
}

// TestExecuteStateInstructionRecordInputs covers the input rules of
// instruction-record. Each refused call leaves the state unchanged.
func TestExecuteStateInstructionRecordInputs(t *testing.T) {
	cases := []struct {
		name string
		in   ExecuteStateIn
		want string
	}{
		{"number and all", ExecuteStateIn{Action: "instruction-record", InstructionNumber: intPtr(1), InstructionAll: instrBoolPtr(true), InstructionStatus: instrStrPtr("not run"), InstructionOutcome: instrStrPtr("x")},
			"use instructionNumber or instructionAll, not both"},
		{"neither", ExecuteStateIn{Action: "instruction-record", InstructionStatus: instrStrPtr("done")},
			"instructionNumber or instructionAll is required"},
		{"all false only", ExecuteStateIn{Action: "instruction-record", InstructionAll: instrBoolPtr(false), InstructionStatus: instrStrPtr("done")},
			"instructionNumber or instructionAll is required"},
		{"all with done", ExecuteStateIn{Action: "instruction-record", InstructionAll: instrBoolPtr(true), InstructionStatus: instrStrPtr("done")},
			`instructionAll:true takes only status "not run"`},
		{"no status", ExecuteStateIn{Action: "instruction-record", InstructionNumber: intPtr(1)},
			`status "" is not valid`},
		{"bad status", execInstrRecordIn(1, "maybe", ""), `status "maybe" is not valid`},
		{"failed without outcome", execInstrRecordIn(1, "failed", " "), "outcome is required for failed and not run"},
		{"outcome too long", execInstrRecordIn(1, "done", strings.Repeat("a", 1001)), "the outcome has 1001 characters, over the limit of 1000"},
		{"number out of range", execInstrRecordIn(3, "done", ""), "instruction number 3 is out of range: execute has 2 instructions"},
		{"number zero", execInstrRecordIn(0, "done", ""), "instruction number 0 is out of range: execute has 2 instructions"},
		{"pending record", execInstrRecordIn(2, "done", ""), "instruction execute #2 is not running (pending)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			const branch = "feat/exec-instr-inputs"
			root, path := execInstrFixture(t, branch, "a", "b")
			execInstrNext(t, root, branch, execInstrT0) // #1 running
			before, _ := os.ReadFile(path)
			_, err := execInstrCall(root, branch, c.in, execInstrT0)
			var de *mcpserver.DomainError
			if !errors.As(err, &de) || de.Msg != c.want {
				t.Fatalf("err = %v, want DomainError %q", err, c.want)
			}
			if after, _ := os.ReadFile(path); string(before) != string(after) {
				t.Error("the refused call changed the state file")
			}
		})
	}
}

// TestExecuteStateInstructionRecordClosed proves a closed record never changes.
func TestExecuteStateInstructionRecordClosed(t *testing.T) {
	const branch = "feat/exec-instr-closed"
	root, path := execInstrSeeded(t, branch, "x")
	data := readStateData(t, path)
	data["instructions"].([]any)[0].(map[string]any)["status"] = "done"
	writeStateData(t, path, data)
	_, err := execInstrCall(root, branch, execInstrRecordIn(1, "failed", "again"), execInstrT0)
	var de *mcpserver.DomainError
	if !errors.As(err, &de) || de.Msg != "instruction execute #1 is closed (done)" {
		t.Fatalf("err = %v, want DomainError instruction execute #1 is closed (done)", err)
	}
	if got := storedRecords(t, path); !slices.Equal(got, []string{"execute#1 done "}) {
		t.Errorf("stored = %q, want it unchanged", got)
	}
}

// TestExecuteStateInstructionRecordAll proves instructionAll closes each open
// record: pending becomes not run, running becomes failed.
func TestExecuteStateInstructionRecordAll(t *testing.T) {
	const branch = "feat/exec-instr-all"
	root, path := execInstrFixture(t, branch, "a", "b", "c")
	execInstrNext(t, root, branch, execInstrT0)
	out, err := execInstrCall(root, branch, ExecuteStateIn{
		Action: "instruction-record", InstructionAll: instrBoolPtr(true),
		InstructionStatus: instrStrPtr("not run"), InstructionOutcome: instrStrPtr("user stopped"),
	}, execInstrT0)
	if err != nil {
		t.Fatalf("instruction-record: %v", err)
	}
	if got := out.(InstructionRecordResultOut); got.Updated != 3 || got.Summary != "3 open instructions of execute closed." {
		t.Errorf("out = %+v, want updated 3", got)
	}
	want := []string{
		"execute#1 failed result not recorded, not run again",
		"execute#2 not run user stopped",
		"execute#3 not run user stopped",
	}
	if got := storedRecords(t, path); !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}

	// With no open record left, the call closes nothing and writes nothing.
	useExecStateWrite(t, func(*state.State) error { t.Fatal("write with no open record"); return nil })
	out, err = execInstrCall(root, branch, ExecuteStateIn{
		Action: "instruction-record", InstructionAll: instrBoolPtr(true),
		InstructionStatus: instrStrPtr("not run"), InstructionOutcome: instrStrPtr("again"),
	}, execInstrT0)
	if err != nil {
		t.Fatalf("instruction-record: %v", err)
	}
	if got := out.(InstructionRecordResultOut).Updated; got != 0 {
		t.Errorf("updated = %d, want 0", got)
	}
}

// TestExecuteStateInstructionDamagedList proves an instructions key of the
// wrong type is a DataError for both actions, with no config read.
func TestExecuteStateInstructionDamagedList(t *testing.T) {
	const branch = "feat/exec-instr-damaged"
	root, path := execInstrFixture(t, branch, "x")
	data := readStateData(t, path)
	data["instructions"] = "not a list"
	writeStateData(t, path, data)
	for _, in := range []ExecuteStateIn{{Action: "instructions-next"}, execInstrRecordIn(1, "done", "")} {
		_, err := execInstrCall(root, branch, in, execInstrT0)
		var de *mcpserver.DataError
		if !errors.As(err, &de) || de.Msg != instrDamagedMsg || de.Suggestion != instrDamagedAdvice {
			t.Errorf("%s err = %v, want DataError %q", in.Action, err, instrDamagedMsg)
		}
	}
}

// TestExecuteStateInstructionNextWriteFails proves a failed write of call 1
// changes no stored record: the seed is not stored, and a seeded record stays
// pending.
func TestExecuteStateInstructionNextWriteFails(t *testing.T) {
	t.Run("seed", func(t *testing.T) {
		const branch = "feat/exec-instr-next-write-seed"
		root, path := execInstrFixture(t, branch, "x")
		useExecStateWrite(t, func(*state.State) error { return errors.New("disk full") })
		_, err := execInstrCall(root, branch, ExecuteStateIn{Action: "instructions-next"}, execInstrT0)
		assertExecInstrWriteError(t, err)
		if _, ok := readStateData(t, path)["instructions"]; ok {
			t.Error("the state has an instructions key after a failed seed write")
		}
	})
	t.Run("seeded", func(t *testing.T) {
		const branch = "feat/exec-instr-next-write"
		root, path := execInstrSeeded(t, branch, "x")
		useExecStateWrite(t, func(*state.State) error { return errors.New("disk full") })
		_, err := execInstrCall(root, branch, ExecuteStateIn{Action: "instructions-next"}, execInstrT0)
		assertExecInstrWriteError(t, err)
		if got := storedRecords(t, path); !slices.Equal(got, []string{"execute#1 pending "}) {
			t.Errorf("stored = %q, want execute#1 pending", got)
		}
	})
}

// TestExecuteStateInstructionRecordWriteFails makes call 2 fail through
// execStateWriteFunc: the stored record stays running, and the next
// instructions-next call turns it into failed.
func TestExecuteStateInstructionRecordWriteFails(t *testing.T) {
	const branch = "feat/exec-instr-record-write"
	root, path := execInstrFixture(t, branch, "x")
	execInstrNext(t, root, branch, execInstrT0)

	prev := execStateWriteFunc
	execStateWriteFunc = func(*state.State) error { return errors.New("disk full") }
	_, err := execInstrCall(root, branch, execInstrRecordIn(1, "done", ""), execInstrT0)
	execStateWriteFunc = prev
	assertExecInstrWriteError(t, err)
	if got := storedRecords(t, path); !slices.Equal(got, []string{"execute#1 running "}) {
		t.Fatalf("stored after failed record = %q, want execute#1 running", got)
	}

	next := execInstrNext(t, root, branch, execInstrT0.Add(time.Minute))
	if next.Instruction != nil {
		t.Errorf("instruction = %+v, want (none)", next.Instruction)
	}
	if got, want := storedRecords(t, path), []string{"execute#1 failed result not recorded, not run again"}; !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

// TestExecuteStateInstructionResumeClosesRunning covers a stop between call 1
// and call 2: the next instructions-next call (a --resume run) fails the
// running record and starts the next one.
func TestExecuteStateInstructionResumeClosesRunning(t *testing.T) {
	const branch = "feat/exec-instr-resume"
	root, path := execInstrFixture(t, branch, "a", "b")
	execInstrNext(t, root, branch, execInstrT0)
	next := execInstrNext(t, root, branch, execInstrT0.Add(time.Hour))
	if next.Instruction == nil || next.Instruction.Number != 2 {
		t.Fatalf("instruction = %+v, want execute #2", next.Instruction)
	}
	want := []string{"execute#1 failed result not recorded, not run again", "execute#2 running "}
	if got := storedRecords(t, path); !slices.Equal(got, want) {
		t.Errorf("stored = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// resolve-config: t3ThreadId and shipDispatched (direct handler)
// ---------------------------------------------------------------------------

// TestExecActionResolveConfig_T3ThreadID checks that t3ThreadId holds the
// accepted value of T3CODE_THREAD_ID and is empty when the variable is unset
// or does not match t3.ThreadIDPattern.
func TestExecActionResolveConfig_T3ThreadID(t *testing.T) {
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
			root := t.TempDir()
			writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
			writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")

			out, err := execActionResolveConfig(root, ExecuteStateIn{})
			if err != nil {
				t.Fatalf("execActionResolveConfig: %v", err)
			}
			if got := out.(ExecuteResolveConfigOut).T3ThreadID; got != tc.want {
				t.Errorf("T3ThreadID = %q, want %q", got, tc.want)
			}
		})
	}
}

// execShipStepsState returns ship state data with one execute step of status.
func execShipStepsState(status string) map[string]any {
	return map[string]any{"steps": []any{
		map[string]any{"name": "review", "status": "pending", "kind": "tracked"},
		map[string]any{"name": "execute", "status": status, "kind": "tracked"},
	}}
}

// TestExecActionResolveConfig_ShipDispatched has one row for each row of the
// shipDispatched table: only a ship state that is not completed and has its
// execute step in_progress gives true. The extra rows pin the branch input,
// the CLI auto flag and a ship state without an execute step.
func TestExecActionResolveConfig_ShipDispatched(t *testing.T) {
	completed := execShipStepsState("in_progress")
	completed["pipelineStatus"] = "completed"

	for _, tc := range []struct {
		name   string
		ship   map[string]any // nil: no ship state
		branch string
		auto   bool
		want   bool
	}{
		{"no ship state", nil, "feat/dispatch", false, false},
		{"no branch input", execShipStepsState("in_progress"), "", false, false},
		{"pipeline completed, execute in_progress", completed, "feat/dispatch", false, false},
		{"execute in_progress", execShipStepsState("in_progress"), "feat/dispatch", false, true},
		{"execute in_progress with CLI auto", execShipStepsState("in_progress"), "feat/dispatch", true, true},
		{"execute failed", execShipStepsState("failed"), "feat/dispatch", false, false},
		{"execute completed", execShipStepsState("completed"), "feat/dispatch", false, false},
		{"execute pending", execShipStepsState("pending"), "feat/dispatch", false, false},
		{"no execute step", map[string]any{"steps": []any{map[string]any{"name": "review", "status": "in_progress"}}}, "feat/dispatch", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
			writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
			if tc.ship != nil {
				createShipState(t, root, "feat/dispatch", tc.ship)
			}

			out, err := execActionResolveConfig(root, ExecuteStateIn{Branch: tc.branch, Auto: tc.auto})
			if err != nil {
				t.Fatalf("execActionResolveConfig: %v", err)
			}
			if got := out.(ExecuteResolveConfigOut).ShipDispatched; got != tc.want {
				t.Errorf("ShipDispatched = %v, want %v", got, tc.want)
			}
		})
	}
}

// resolveConfigFor writes empty config files under a new root, writes ship as
// the ship state of feat/dispatch (nil writes none), and calls resolve-config.
func resolveConfigFor(t *testing.T, ship map[string]any, in ExecuteStateIn) ExecuteResolveConfigOut {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
	if ship != nil {
		createShipState(t, root, "feat/dispatch", ship)
	}
	out, err := execActionResolveConfig(root, in)
	if err != nil {
		t.Fatalf("execActionResolveConfig: %v", err)
	}
	return out.(ExecuteResolveConfigOut)
}

// TestExecActionResolveConfig_ShipCrossReadCombined pins the cross-read that
// runs before the auto resolution: one ship state gives both the pipeline
// auto flag and shipDispatched, and a corrupt ship state warns even with the
// CLI auto flag.
func TestExecActionResolveConfig_ShipCrossReadCombined(t *testing.T) {
	t.Run("pipeline auto and execute in_progress", func(t *testing.T) {
		ship := execShipStepsState("in_progress")
		ship["flags"] = map[string]any{"auto": true}
		got := resolveConfigFor(t, ship, ExecuteStateIn{Branch: "feat/dispatch"})
		if !got.Auto || got.Sources["auto"] != sourcePipeline || !got.ShipDispatched {
			t.Errorf("auto = %v, sources[auto] = %q, shipDispatched = %v; want true, pipeline, true", got.Auto, got.Sources["auto"], got.ShipDispatched)
		}
	})
	t.Run("corrupt ship state with CLI auto", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
		writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
		createShipState(t, root, "feat/dispatch", execShipStepsState("in_progress"))
		shipSt, err := state.Find(root, "ship", "feat/dispatch")
		if err != nil || shipSt == nil {
			t.Fatalf("find ship state: err=%v, st=%v", err, shipSt)
		}
		if err := os.WriteFile(shipSt.Path, []byte("{not json"), 0o644); err != nil {
			t.Fatalf("corrupt ship state: %v", err)
		}
		out, err := execActionResolveConfig(root, ExecuteStateIn{Branch: "feat/dispatch", Auto: true})
		if err != nil {
			t.Fatalf("execActionResolveConfig: %v", err)
		}
		got := out.(ExecuteResolveConfigOut)
		if !got.Auto || got.Sources["auto"] != sourceCLI || got.ShipDispatched {
			t.Errorf("auto = %v, sources[auto] = %q, shipDispatched = %v; want true, cli, false", got.Auto, got.Sources["auto"], got.ShipDispatched)
		}
		if len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "ship state unreadable: ") {
			t.Errorf("warnings = %q, want one ship state unreadable line", got.Warnings)
		}
	})
}

// TestExecActionResolveConfig_ShipStatusWrongType pins the warning for a ship
// pipelineStatus or execute step status that is not a string.
func TestExecActionResolveConfig_ShipStatusWrongType(t *testing.T) {
	badPipeline := execShipStepsState("in_progress")
	badPipeline["pipelineStatus"] = 3
	badStep := map[string]any{"steps": []any{map[string]any{"name": "execute", "status": 3, "kind": "tracked"}}}
	for _, tc := range []struct {
		name string
		ship map[string]any
		want string
	}{
		{"pipelineStatus", badPipeline, "ship state pipelineStatus has type float64, expected string; shipDispatched is false"},
		{"execute step status", badStep, "ship state status of step execute has type float64, expected string; shipDispatched is false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveConfigFor(t, tc.ship, ExecuteStateIn{Branch: "feat/dispatch"})
			if got.ShipDispatched {
				t.Error("ShipDispatched = true, want false")
			}
			if !slices.Contains(got.Warnings, tc.want) {
				t.Errorf("warnings = %q, want them to contain %q", got.Warnings, tc.want)
			}
		})
	}
}

// TestExecActionResolveConfig_InvalidT3ThreadIDWarns pins the warning for a
// T3CODE_THREAD_ID that is set but not valid.
func TestExecActionResolveConfig_InvalidT3ThreadIDWarns(t *testing.T) {
	t.Setenv(t3.EnvThreadID, "abc/def")
	got := resolveConfigFor(t, nil, ExecuteStateIn{})
	if got.T3ThreadID != "" {
		t.Errorf("T3ThreadID = %q, want empty", got.T3ThreadID)
	}
	if want := t3.ThreadIDWarning(); want == "" || !slices.Contains(got.Warnings, want) {
		t.Errorf("warnings = %q, want them to contain %q", got.Warnings, want)
	}
}

// execRegisteredRepo makes a git repository on branch under t.TempDir with
// empty config files, makes it the working directory, and returns its path.
// The registered execute_state handler resolves its root from that directory.
func execRegisteredRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	writeFile(t, filepath.Join(dir, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(dir, paths.DataDir, "local.toml"), "")
	t.Chdir(dir)
	return dir
}

// TestRegisteredExecuteState_ResolveConfigT3Facts calls the registered
// execute_state tool and asserts the rendered lines of t3ThreadId (filled and
// omitted) and of shipDispatched (true and false).
func TestRegisteredExecuteState_ResolveConfigT3Facts(t *testing.T) {
	const branch = "feat/reg-t3-facts"
	hasLine := func(text, line string) bool { return slices.Contains(strings.Split(text, "\n"), line) }
	hasPrefix := func(text, prefix string) bool {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, prefix) {
				return true
			}
		}
		return false
	}

	t.Run("thread set and ship dispatched", func(t *testing.T) {
		dir := execRegisteredRepo(t, branch)
		createShipState(t, dir, branch, execShipStepsState("in_progress"))
		t.Setenv(t3.EnvThreadID, "thr-reg-1")

		res, text := callRegisteredTool(t, RegisterExecuteStateTools, "execute_state",
			map[string]any{"action": "resolve-config", "branch": branch})
		if res.IsError {
			t.Fatalf("resolve-config returned a tool error:\n%s", text)
		}
		for _, want := range []string{"- t3ThreadId: thr-reg-1", "- shipDispatched: true"} {
			if !hasLine(text, want) {
				t.Errorf("output has no line %q:\n%s", want, text)
			}
		}
	})

	t.Run("thread unset and no ship state", func(t *testing.T) {
		execRegisteredRepo(t, branch)
		t.Setenv(t3.EnvThreadID, "")

		res, text := callRegisteredTool(t, RegisterExecuteStateTools, "execute_state",
			map[string]any{"action": "resolve-config", "branch": branch})
		if res.IsError {
			t.Fatalf("resolve-config returned a tool error:\n%s", text)
		}
		if hasPrefix(text, "- t3ThreadId") {
			t.Errorf("output has a t3ThreadId line, want it omitted:\n%s", text)
		}
		if !hasLine(text, "- shipDispatched: false") {
			t.Errorf("output has no line %q:\n%s", "- shipDispatched: false", text)
		}
	})
}

// TestExecState_InitStampsT3ThreadID calls init with T3CODE_THREAD_ID set and
// checks that the state file holds t3ThreadId, and that a later wave-start
// write keeps it.
func TestExecState_InitStampsT3ThreadID(t *testing.T) {
	t.Setenv(t3.EnvThreadID, "thr-init-1")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), "")
	clock := fixedClock(testNow)

	if _, err := executeState(root, root, ExecuteStateIn{
		Action:         "init",
		Branch:         "feat/t3-init",
		Quality:        "balanced",
		TotalTasks:     1,
		PlannedTaskIds: []string{"T1"},
		PlanPath:       "plan.md",
		PlanHash:       "abc123",
	}, clock); err != nil {
		t.Fatalf("init: %v", err)
	}
	if got := readExecState(t, root, "feat/t3-init")[t3.StateKey]; got != "thr-init-1" {
		t.Fatalf("after init: %s = %v, want thr-init-1", t3.StateKey, got)
	}

	if _, err := executeState(root, root, ExecuteStateIn{Action: "wave-start", Branch: "feat/t3-init", Wave: intPtr(1)}, clock); err != nil {
		t.Fatalf("wave-start: %v", err)
	}
	if got := readExecState(t, root, "feat/t3-init")[t3.StateKey]; got != "thr-init-1" {
		t.Errorf("after wave-start: %s = %v, want thr-init-1", t3.StateKey, got)
	}
}

// ---------------------------------------------------------------------------
// read: runId
// ---------------------------------------------------------------------------

// TestExecuteStateRead_RunID checks that the read action returns runId, the
// base name of the state file without .json, and that the key does not hide
// a state key.
func TestExecuteStateRead_RunID(t *testing.T) {
	const branch = "feat/read-runid"
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, branch, map[string]any{"branch": branch, "planPath": "plan.md"})

	out, err := executeState(root, root, ExecuteStateIn{Action: "read", Branch: branch}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	data := out.(map[string]any)
	runID, _ := data["runId"].(string)
	if !regexp.MustCompile(t3.RunIDPattern).MatchString(runID) || !strings.HasPrefix(runID, "execute-") {
		t.Fatalf("runId = %q, want an execute- run id", runID)
	}
	if _, err := os.Stat(filepath.Join(root, paths.DataDir, paths.RunsSubdir, runID+".json")); err != nil {
		t.Errorf("runId %q does not name the state file: %v", runID, err)
	}
	if data["planPath"] != "plan.md" {
		t.Errorf("planPath = %v, want plan.md (state keys must survive the copy)", data["planPath"])
	}
}

// TestRegisteredExecuteState_ReadRunID calls the registered execute_state
// tool and asserts the runId line of the rendered read output.
func TestRegisteredExecuteState_ReadRunID(t *testing.T) {
	const branch = "feat/reg-read-runid"
	dir := execRegisteredRepo(t, branch)
	createExecState(t, dir, branch, map[string]any{"branch": branch})
	st, err := state.Find(dir, "execute", branch)
	if err != nil || st == nil {
		t.Fatalf("state.Find: %v, %v", st, err)
	}

	res, text := callRegisteredTool(t, RegisterExecuteStateTools, "execute_state",
		map[string]any{"action": "read", "branch": branch})
	if res.IsError {
		t.Fatalf("read returned a tool error:\n%s", text)
	}
	want := "- runId: " + strings.TrimSuffix(filepath.Base(st.Path), ".json")
	if !slices.Contains(strings.Split(text, "\n"), want) {
		t.Errorf("output has no line %q:\n%s", want, text)
	}
}

// ---------------------------------------------------------------------------
// Item files stay out of wave commits and of the base sync resolution
// ---------------------------------------------------------------------------

// TestExecState_WaveCommit_LeavesItemFilesOut pins that a wave commit holds
// each new, changed and deleted code file (also one with "[" in its name) and
// no item file. The new item file stays untracked, the changed one stays an
// unstaged change.
func TestExecState_WaveCommit_LeavesItemFilesOut(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	writeFile(t, filepath.Join(dir, "tracked.txt"), "v1\n")
	writeFile(t, filepath.Join(dir, "gone.txt"), "gone\n")
	writeFile(t, filepath.Join(dir, "gone[1].txt"), "gone\n")
	trackedItem := filepath.Join(itemsRelDir, "20260101-tracked.md")
	writeFile(t, filepath.Join(dir, trackedItem), "v1\n")
	runGit(t, dir, "add", "-f", ".")
	gitCommit(t, dir, "initial")
	seedExecStateCommitted(t, dir, map[string]any{"number": 1, "status": "completed", "tasks": []any{}})

	writeFile(t, filepath.Join(dir, "new.txt"), "new\n")
	writeFile(t, filepath.Join(dir, "a[1].txt"), "new\n")
	writeFile(t, filepath.Join(dir, "tracked.txt"), "v2\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "gone[1].txt")); err != nil {
		t.Fatal(err)
	}
	newItem := filepath.Join(itemsRelDir, "20260101-new.md")
	writeFile(t, filepath.Join(dir, newItem), "new item\n")
	writeFile(t, filepath.Join(dir, trackedItem), "v2\n")

	res, err := executeState(dir, dir, ExecuteStateIn{
		Action: "wave-commit", Branch: "feat/test", Wave: intPtr(1), Message: "wave work",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("wave-commit: %v", err)
	}
	if out := res.(ExecWaveCommitOut); !out.Committed {
		t.Fatalf("Committed = false, reason %q", out.Reason)
	}

	got := strings.Split(gitOutTrim(t, dir, "show", "--name-status", "--format=", "HEAD"), "\n")
	sort.Strings(got)
	want := []string{"A\ta[1].txt", "A\tnew.txt", "D\tgone.txt", "D\tgone[1].txt", "M\ttracked.txt"}
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Errorf("commit lacks %q; commit holds %q", w, got)
		}
	}
	for _, g := range got {
		if strings.Contains(g, itemsRelDir) {
			t.Errorf("commit holds an item file: %q", g)
		}
	}
	status := gitOutTrim(t, dir, "status", "--porcelain", "--untracked-files=all", "--", itemsRelDir)
	if !strings.Contains(status, "?? "+filepath.ToSlash(newItem)) {
		t.Errorf("new item file is not untracked: %q", status)
	}
	if unstaged := gitOutTrim(t, dir, "diff", "--name-only", "--", itemsRelDir); unstaged != filepath.ToSlash(trackedItem) {
		t.Errorf("changed item file is not an unstaged change: %q", unstaged)
	}
}

// TestExecState_StageFailures pins each row of the failure table of the
// staging of wave-commit and base-sync-resolve: the error class, the recovery
// text, and an index that does not change.
func TestExecState_StageFailures(t *testing.T) {
	type env struct {
		root  string
		run   func() error
		after func(t *testing.T) // extra checks
	}
	waveCommit := func(t *testing.T) env {
		dir := t.TempDir()
		initGitFixture(t, dir)
		gitCommit(t, dir, "initial")
		seedExecStateCommitted(t, dir, map[string]any{"number": 1, "status": "completed", "tasks": []any{}})
		writeFile(t, filepath.Join(dir, "feature.txt"), "work\n")
		return env{root: dir, run: func() error {
			_, err := executeState(dir, dir, ExecuteStateIn{
				Action: "wave-commit", Branch: "feat/test", Wave: intPtr(1), Message: "wave work",
			}, fixedClock(testNow))
			return err
		}}
	}
	baseSyncResolve := func(t *testing.T) env {
		fx := newBaseSyncFixture(t, "")
		fx.startBaseSyncConflict(t, 2)
		writeFile(t, filepath.Join(fx.root, "README.md"), "# resolved\n")
		mustRun(t, fx.root, "git", "add", "README.md")
		writeFile(t, filepath.Join(fx.root, "extra.go"), "package main\n")
		return env{root: fx.root, run: func() error {
			_, err := fx.baseSyncResolve(t, 2, false)
			return err
		}, after: func(t *testing.T) {
			if !fx.mergeInProgress(t) {
				t.Error("merge is not in progress after the failure")
			}
		}}
	}

	for _, action := range []struct {
		name  string
		setup func(t *testing.T) env
	}{{"wave-commit", waveCommit}, {"base-sync-resolve", baseSyncResolve}} {
		for _, row := range []string{"git status", "git add"} {
			t.Run(action.name+"/"+row, func(t *testing.T) {
				e := action.setup(t)
				indexBefore, err := os.ReadFile(filepath.Join(e.root, ".git", "index"))
				if err != nil {
					t.Fatal(err)
				}
				headBefore := gitOutTrim(t, e.root, "rev-parse", "HEAD")
				if row == "git status" {
					gitQueryMaxBytes = 1
					t.Cleanup(func() { gitQueryMaxBytes = 0 })
				} else {
					lock := filepath.Join(e.root, ".git", "index.lock")
					writeFile(t, lock, "")
					t.Cleanup(func() { os.Remove(lock) })
				}

				err = e.run()
				var ie *mcpserver.InfraError
				if !errors.As(err, &ie) {
					t.Fatalf("err = %v (%T), want *mcpserver.InfraError", err, err)
				}
				if !strings.Contains(ie.Msg, row) {
					t.Errorf("Msg = %q, want it to name %q", ie.Msg, row)
				}
				recovery := "Inspect the repository with git status"
				if row == "git status" { // this row sets an output limit of 1 byte
					recovery = gitCapCause + "Remove the generated files from the worktree or add them to .gitignore"
				}
				for _, w := range []string{recovery, "retry " + action.name} {
					if !strings.Contains(ie.Suggestion, w) {
						t.Errorf("Suggestion = %q, want it to contain %q", ie.Suggestion, w)
					}
				}
				indexAfter, err := os.ReadFile(filepath.Join(e.root, ".git", "index"))
				if err != nil {
					t.Fatal(err)
				}
				if string(indexAfter) != string(indexBefore) {
					t.Error("the index changed")
				}
				if head := gitOutTrim(t, e.root, "rev-parse", "HEAD"); head != headBefore {
					t.Errorf("HEAD moved to %s, want %s", head, headBefore)
				}
				if e.after != nil {
					e.after(t)
				}
			})
		}
	}
}

// TestExecuteBaseSyncResolve_Items pins the item files of the base sync
// resolution: a new local item file is not in the merge commit, an item file
// that the base branch added or deleted is, and an item file with a conflict
// does not stop the resolution.
func TestExecuteBaseSyncResolve_Items(t *testing.T) {
	fx := newBaseSyncFixture(t, "")
	item := func(name string) string { return filepath.Join(itemsRelDir, name) }

	// Shared history: two item files that the base branch changes later.
	writeFile(t, filepath.Join(fx.root, item("20260101-gone.md")), "gone\n")
	writeFile(t, filepath.Join(fx.root, item("20260101-conf.md")), "v0\n")
	mustRun(t, fx.root, "git", "add", ".")
	mustRun(t, fx.root, "git", "commit", "-m", "items")
	mustRun(t, fx.root, "git", "push", "origin", "HEAD:main")
	mustRun(t, fx.other, "git", "pull", "-q", "origin", "main")

	// Base branch: deletes one item file, adds one, changes the third and the README.
	if err := os.Remove(filepath.Join(fx.other, item("20260101-gone.md"))); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fx.other, item("20260101-base.md")), "base\n")
	writeFile(t, filepath.Join(fx.other, item("20260101-conf.md")), "base\n")
	writeFile(t, filepath.Join(fx.other, "README.md"), "# base change\n")
	mustRun(t, fx.other, "git", "add", "-A")
	mustRun(t, fx.other, "git", "commit", "-m", "base work")
	mustRun(t, fx.other, "git", "push", "origin", "HEAD:main")

	// Feature branch: the same two files change too, so the merge conflicts.
	writeFile(t, filepath.Join(fx.root, item("20260101-conf.md")), "feature\n")
	writeFile(t, filepath.Join(fx.root, "README.md"), "# feature change\n")
	mustRun(t, fx.root, "git", "commit", "-am", "feature work")

	res, err := fx.baseSync(t, 2)
	if err != nil {
		t.Fatalf("base-sync: %v", err)
	}
	if res.Status != "conflict" {
		t.Fatalf("setup: base-sync status = %q, want conflict", res.Status)
	}

	// The worker resolves both files, the item file too, and creates a local item file.
	writeFile(t, filepath.Join(fx.root, "README.md"), "# resolved\n")
	writeFile(t, filepath.Join(fx.root, item("20260101-conf.md")), "resolved\n")
	mustRun(t, fx.root, "git", "add", "README.md", item("20260101-conf.md"))
	writeFile(t, filepath.Join(fx.root, item("20260101-local.md")), "local\n")

	res, err = fx.baseSyncResolve(t, 2, false)
	if err != nil {
		t.Fatalf("base-sync-resolve: %v", err)
	}
	if res.Status != "resolved" {
		t.Fatalf("status = %q, want resolved", res.Status)
	}
	if fx.mergeInProgress(t) {
		t.Error("merge still in progress")
	}
	tree := gitOutTrim(t, fx.root, "ls-tree", "-r", "--name-only", "HEAD", "--", itemsRelDir)
	for _, w := range []string{"20260101-base.md", "20260101-conf.md"} {
		if !strings.Contains(tree, w) {
			t.Errorf("merge commit lacks %s: %q", w, tree)
		}
	}
	for _, w := range []string{"20260101-gone.md", "20260101-local.md"} {
		if strings.Contains(tree, w) {
			t.Errorf("merge commit holds %s: %q", w, tree)
		}
	}
	if got := gitOutTrim(t, fx.root, "show", "HEAD:"+filepath.ToSlash(item("20260101-conf.md"))); got != "resolved" {
		t.Errorf("conf item in the merge commit = %q, want resolved", got)
	}
	status := gitOutTrim(t, fx.root, "status", "--porcelain", "--untracked-files=all")
	if !strings.Contains(status, "?? "+filepath.ToSlash(item("20260101-local.md"))) {
		t.Errorf("local item file is not untracked: %q", status)
	}
}
