package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/wave"
)

// ---------------------------------------------------------------------------
// wave-compute action tests
//
// wave-compute (internal/tools/execute_waves.go) is a stateless action: it
// parses a plan markdown file directly and calls wave.ComputeWaves
// (internal/wave/compute.go, not reimplemented here). These tests exercise
// the adapter's plan parsing and response shaping, not the wave-assignment
// algorithm itself (see internal/wave/compute_test.go for that).
// ---------------------------------------------------------------------------

// waveComputeWritePlan writes content to a temp file and returns its path.
func waveComputeWritePlan(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture plan: %v", err)
	}
	return path
}

// multiWaveFixture exercises, in one plan: an explicit dependency (Task 4 on
// Task 3), a same-file conflict between two independent tasks (1 and 2, both
// touching shared.go), a pre-wave trivial candidate (Task 3: Trivial, no
// deps, has a successor), and a shared verify hint ("tests") across the
// tasks that land in wave 1.
const multiWaveFixture = `# Plan

**Goal:** test fixture
**Architecture:** n/a
**Source:** n/a
**Verification:** n/a

### Task 1: Touch shared file A

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Modify: ` + "`shared.go`" + ` — add helper

**Acceptance criteria:**
- [ ] works

### Task 2: Touch shared file B

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Modify: ` + "`shared.go`" + ` — add another helper

**Acceptance criteria:**
- [ ] works

### Task 3: Trivial config bump

**Complexity:** Trivial
**Risk:** Low
**Depends on:** none
**Verify:** build

**Files:**
- Modify: ` + "`config.go`" + ` — bump version

**Acceptance criteria:**
- [ ] works

### Task 4: Consume the bump

**Complexity:** Standard
**Risk:** Medium
**Depends on:** Task 3
**Verify:** tests

**Files:**
- Create: ` + "`other.go`" + `

**Acceptance criteria:**
- [ ] works
`

func TestExecActionWaveCompute_MultiWave(t *testing.T) {
	path := waveComputeWritePlan(t, multiWaveFixture)

	res, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err != nil {
		t.Fatalf("execActionWaveCompute: %v", err)
	}
	out, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("result is %T, want map[string]any", res)
	}

	if got := out["route"]; got != "waves" {
		t.Fatalf("route = %v, want %q", got, "waves")
	}

	preWave, ok := out["preWave"].([]map[string]any)
	if !ok {
		t.Fatalf("preWave is %T, want []map[string]any", out["preWave"])
	}
	if len(preWave) != 1 || preWave[0]["id"] != "3" {
		t.Fatalf("preWave = %+v, want single task id 3", preWave)
	}

	waves, ok := out["waves"].([]map[string]any)
	if !ok {
		t.Fatalf("waves is %T, want []map[string]any", out["waves"])
	}
	if len(waves) != 2 {
		t.Fatalf("len(waves) = %d, want 2: %+v", len(waves), waves)
	}

	wave1 := waves[0]
	if wave1["number"] != 1 {
		t.Fatalf("waves[0].number = %v, want 1", wave1["number"])
	}
	wave1Tasks, _ := wave1["tasks"].([]map[string]any)
	if len(wave1Tasks) != 2 {
		t.Fatalf("wave1 tasks = %+v, want 2 (task 1 and task 4)", wave1Tasks)
	}
	wave1Ids := map[string]bool{}
	for _, tk := range wave1Tasks {
		wave1Ids[tk["id"].(string)] = true
	}
	if !wave1Ids["1"] || !wave1Ids["4"] {
		t.Fatalf("wave1 task ids = %v, want {1,4}", wave1Ids)
	}
	if hint := wave1["verificationHint"]; hint != "tests" {
		t.Fatalf("wave1.verificationHint = %v, want %q", hint, "tests")
	}
	expectedFiles1, _ := wave1["expectedFiles"].([]string)
	if !containsStr(expectedFiles1, "shared.go") || !containsStr(expectedFiles1, "other.go") {
		t.Fatalf("wave1.expectedFiles = %v, want to contain shared.go and other.go", expectedFiles1)
	}

	wave2 := waves[1]
	if wave2["number"] != 2 {
		t.Fatalf("waves[1].number = %v, want 2", wave2["number"])
	}
	wave2Tasks, _ := wave2["tasks"].([]map[string]any)
	if len(wave2Tasks) != 1 || wave2Tasks[0]["id"] != "2" {
		t.Fatalf("wave2 tasks = %+v, want single task id 2 (bumped for same-file conflict)", wave2Tasks)
	}
}

// independentTasksFixture has four tasks with no explicit dependencies and
// four distinct files, so absent extraDeps they all land in wave 1.
const independentTasksFixture = `### Task 1: A

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Create: ` + "`a.go`" + `

### Task 2: B

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Create: ` + "`b.go`" + `

### Task 3: C

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Create: ` + "`c.go`" + `

### Task 4: D

**Complexity:** Standard
**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Create: ` + "`d.go`" + `
`

func TestExecActionWaveCompute_ExtraDepsMergedWithDependsOn(t *testing.T) {
	path := waveComputeWritePlan(t, independentTasksFixture)

	// Baseline: no extraDeps, all four tasks land in wave 1.
	baseline, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err != nil {
		t.Fatalf("execActionWaveCompute (baseline): %v", err)
	}
	baseWaves := baseline.(map[string]any)["waves"].([]map[string]any)
	if len(baseWaves) != 1 {
		t.Fatalf("baseline waves = %+v, want 1 wave with all 4 tasks", baseWaves)
	}

	// extraDepsJson makes Task 4 depend on Task 1 -> Task 4 must move to a
	// later wave than Task 1, even though the plan's own "Depends on" field
	// says "none" for Task 4.
	withExtra, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{
		PlanPath:      path,
		ExtraDepsJSON: `[{"task":4,"dependsOn":1,"reason":"inferred"}]`,
	})
	if err != nil {
		t.Fatalf("execActionWaveCompute (extraDeps): %v", err)
	}
	out := withExtra.(map[string]any)
	if out["route"] != "waves" {
		t.Fatalf("route = %v, want waves once extraDeps forces a split", out["route"])
	}
	waves := out["waves"].([]map[string]any)
	if len(waves) < 2 {
		t.Fatalf("waves = %+v, want at least 2 waves (task 4 forced after task 1)", waves)
	}
	// Task 4 must not appear in the same wave as, or an earlier wave than, Task 1.
	waveOfID := map[string]int{}
	for _, w := range waves {
		num := w["number"].(int)
		for _, tk := range w["tasks"].([]map[string]any) {
			waveOfID[tk["id"].(string)] = num
		}
	}
	if waveOfID["4"] <= waveOfID["1"] {
		t.Fatalf("wave(task 4)=%d, wave(task 1)=%d; want task 4 strictly after task 1", waveOfID["4"], waveOfID["1"])
	}
}

func TestExecActionWaveCompute_DirectRoute(t *testing.T) {
	fixture := `### Task 1: A

**Complexity:** Trivial
**Risk:** Low
**Depends on:** none
**Verify:** build

**Files:**
- Create: ` + "`a.go`" + `

### Task 2: B

**Complexity:** Standard
**Risk:** Low
**Depends on:** Task 1
**Verify:** tests

**Files:**
- Create: ` + "`b.go`" + `
`
	path := waveComputeWritePlan(t, fixture)

	res, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err != nil {
		t.Fatalf("execActionWaveCompute: %v", err)
	}
	out := res.(map[string]any)
	if out["route"] != "direct" {
		t.Fatalf("route = %v, want direct", out["route"])
	}
	if preWave, ok := out["preWave"].([]map[string]any); !ok || len(preWave) != 0 {
		t.Fatalf("preWave = %+v, want empty slice", out["preWave"])
	}
	if waves, ok := out["waves"].([]map[string]any); !ok || len(waves) != 0 {
		t.Fatalf("waves = %+v, want empty slice", out["waves"])
	}
}

// TestExecActionWaveCompute_CleansDotSlashPath pins that the shared Files
// parser (parseTaskFiles) cleans each path: a "./shared.go" bullet lands in
// the wave file list as "shared.go".
func TestExecActionWaveCompute_CleansDotSlashPath(t *testing.T) {
	fixture := strings.Replace(multiWaveFixture, "`shared.go`"+` — add helper`, "`./shared.go`"+` — add helper`, 1)
	if fixture == multiWaveFixture {
		t.Fatal("fixture replace did not apply")
	}
	path := waveComputeWritePlan(t, fixture)

	res, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err != nil {
		t.Fatalf("execActionWaveCompute: %v", err)
	}
	waves, _ := res.(map[string]any)["waves"].([]map[string]any)
	var files []string
	for _, w := range waves {
		files = append(files, w["expectedFiles"].([]string)...)
	}
	found := false
	for _, f := range files {
		if f == "./shared.go" {
			t.Fatalf("wave file list holds %q, want it cleaned: %v", f, files)
		}
		if f == "shared.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("wave file list %v must hold shared.go", files)
	}
}

// TestExecActionWaveCompute_SlashWordsAndFolders pins how the shared Files
// parser schedules a bullet with a slash word or a folder. A slash word in
// the "what changes" text ("the `read/write` helper in `a.go`") does not
// replace the file path, so two tasks that share only that word stay in one
// wave. A bullet whose only path is a folder yields that folder, so two tasks
// that modify one folder are put in different waves.
func TestExecActionWaveCompute_SlashWordsAndFolders(t *testing.T) {
	task := func(n int, bullet string) string {
		return fmt.Sprintf("### Task %d: t%d\n\n**Complexity:** Standard\n**Risk:** Low\n**Depends on:** none\n**Verify:** tests\n\n**Files:**\n- %s\n\n**Acceptance criteria:**\n- [ ] works\n\n", n, n, bullet)
	}
	fixture := "# Plan\n\n**Goal:** g\n**Architecture:** a\n**Source:** s\n**Verification:** v\n\n" +
		task(1, "Modify: the `read/write` helper in `a.go`") +
		task(2, "Modify: the `read/write` helper in `b.go`") +
		task(3, "Modify: `internal/dir/` — add a file") +
		task(4, "Modify: `internal/dir/` — add another file")
	path := waveComputeWritePlan(t, fixture)

	res, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err != nil {
		t.Fatalf("execActionWaveCompute: %v", err)
	}
	waves, _ := res.(map[string]any)["waves"].([]map[string]any)
	waveOf := map[string]int{}
	var files []string
	for i, w := range waves {
		tasks, _ := w["tasks"].([]map[string]any)
		for _, tk := range tasks {
			waveOf[tk["id"].(string)] = i
		}
		files = append(files, w["expectedFiles"].([]string)...)
	}
	if len(waveOf) != 4 {
		t.Fatalf("waves = %+v, want all 4 tasks scheduled", waves)
	}
	if waveOf["1"] != waveOf["2"] {
		t.Errorf("tasks 1 and 2 share only the word read/write, want one wave: %v", waveOf)
	}
	if waveOf["3"] == waveOf["4"] {
		t.Errorf("tasks 3 and 4 both modify internal/dir, want different waves: %v", waveOf)
	}
	for _, want := range []string{"a.go", "b.go", "internal/dir"} {
		if !containsStr(files, want) {
			t.Errorf("expectedFiles %v must hold %s", files, want)
		}
	}
	if containsStr(files, "read/write") {
		t.Errorf("expectedFiles %v must not hold the slash word read/write", files)
	}
}

func TestExecActionWaveCompute_MissingPlanPath(t *testing.T) {
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{})
	if err == nil {
		t.Fatal("want error for missing planPath, got nil")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("err is %T, want *mcpserver.DomainError", err)
	}
}

func TestExecActionWaveCompute_InvalidExtraDepsJSON(t *testing.T) {
	path := waveComputeWritePlan(t, independentTasksFixture)
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path, ExtraDepsJSON: "{not json"})
	if err == nil {
		t.Fatal("want error for invalid extraDepsJson, got nil")
	}
}

func TestExecActionWaveCompute_PlanFileNotFound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Bearer abcdefghijklmnopqrstuvwxyz", "missing.md")
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	masked := filepath.Join(dir, "Bearer [REDACTED]", "missing.md")
	assertWaveComputeUnreadable(t, err, fs.ErrNotExist,
		fmt.Sprintf("wave-compute: read plan file %q: stat %s: no such file or directory", masked, masked))
}

// assertWaveComputeUnreadable checks the whole error of an unreadable plan: an
// InfraError with wantMsg and the fixed Suggestion, that wraps wantCause.
func assertWaveComputeUnreadable(t *testing.T, err, wantCause error, wantMsg string) {
	t.Helper()
	var infra *mcpserver.InfraError
	if !errors.As(err, &infra) {
		t.Fatalf("err is %T (%v), want *mcpserver.InfraError", err, err)
	}
	if infra.Msg != wantMsg {
		t.Errorf("Msg = %q, want %q", infra.Msg, wantMsg)
	}
	if want := "Pass a planPath that is a readable regular file of at most 8 MiB, then retry."; infra.Suggestion != want {
		t.Errorf("Suggestion = %q, want %q", infra.Suggestion, want)
	}
	if !errors.Is(err, wantCause) {
		t.Errorf("err = %v, want errors.Is %v", err, wantCause)
	}
}

// A plan of exactly 8 MiB is read: the error is about its task fields, not
// about the file.
func TestExecActionWaveCompute_PlanFileAtLimit(t *testing.T) {
	path := waveComputeWritePlan(t, planSourceSized(maxPlanFileBytes))
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err is %T (%v), want *mcpserver.DomainError", err, err)
	}
	if want := "wave-compute: plan task metadata invalid: Task 1: missing **Complexity:**; Task 1: missing **Risk:**"; de.Msg != want {
		t.Errorf("Msg = %q, want %q", de.Msg, want)
	}
}

func TestExecActionWaveCompute_PlanFileOverLimit(t *testing.T) {
	path := waveComputeWritePlan(t, planSourceSized(maxPlanFileBytes+1))
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	assertWaveComputeUnreadable(t, err, errPlanTooLarge,
		fmt.Sprintf("wave-compute: read plan file %q: file is 8388609 bytes, over the 8 MiB limit (8388608 bytes)", path))
}

// A file that is not a plan is refused with the whole PS1 or PS3 text, which
// names the refused path.
func TestExecActionWaveCompute_RefusesNonPlan(t *testing.T) {
	const (
		ps1 = " is a preplan topic file, not a plan. It does not lock all technical decisions."
		ps3 = ` is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.`
	)
	cases := []struct {
		name    string
		rel     string // path of the file, relative to the main worktree
		content string
		wantMsg string // the text after the path
		wantFix string // the text after the PS1 fix
	}{
		{"no task heading", "plan.md", "# Just a heading, no ### Task sections\n", ps3, planRefusalNoHand},
		{"topic file in the preplan folder", filepath.Join(paths.DataDir, paths.PreplanSubdir, "idea.md"), independentTasksFixture, ps1, ""},
		{"topic marker with task headings", "idea.md", preplanTopicMarker + " idea\n\n" + independentTasksFixture, ps1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, tc.rel)
			writeFile(t, path, tc.content)
			_, err := execActionWaveCompute(root, root, ExecuteStateIn{PlanPath: path})
			assertPlanRefusal(t, err, path+tc.wantMsg, planRefusalFix(path)+tc.wantFix)
		})
	}
}

// Bad extraDepsJson wins over each plan error.
func TestExecActionWaveCompute_ExtraDepsWinsOverPlanErrors(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing.md")
	noTasks := waveComputeWritePlan(t, "# no tasks\n")
	topic := waveComputeWritePlan(t, preplanTopicMarker+" idea\n")
	for name, path := range map[string]string{"absent": missing, "no tasks": noTasks, "topic": topic} {
		t.Run(name, func(t *testing.T) {
			_, err := execActionWaveCompute(root, root, ExecuteStateIn{PlanPath: path, ExtraDepsJSON: "{not json"})
			de, ok := err.(*mcpserver.DomainError)
			if !ok || !strings.Contains(de.Msg, "extraDepsJson is not valid JSON") {
				t.Fatalf("err = %v, want the extraDepsJson error", err)
			}
		})
	}
}

// A direct call of the parser with no task returns an empty list and no error.
func TestWaveComputeParseTasks_NoTasks(t *testing.T) {
	tasks, err := waveComputeParseTasks("# no tasks\n")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if len(tasks) != 0 {
		t.Fatalf("tasks = %v, want an empty list", tasks)
	}
}

// A relative planPath resolves from the active worktree, not the main root.
func TestExecActionWaveCompute_RelativePathUsesWorktree(t *testing.T) {
	mainRoot, worktree := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(worktree, "plan.md"), []byte(independentTasksFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := execActionWaveCompute(mainRoot, worktree, ExecuteStateIn{PlanPath: "plan.md"}); err != nil {
		t.Fatalf("relative path in the worktree: %v", err)
	}
	_, err := execActionWaveCompute(worktree, mainRoot, ExecuteStateIn{PlanPath: "plan.md"})
	if _, ok := err.(*mcpserver.InfraError); !ok {
		t.Fatalf("relative path outside the worktree: err is %T, want *mcpserver.InfraError", err)
	}
}

func TestExecActionWaveCompute_MissingComplexityField(t *testing.T) {
	fixture := `### Task 1: A

**Risk:** Low
**Depends on:** none
**Verify:** tests

**Files:**
- Create: ` + "`a.go`" + `
`
	path := waveComputeWritePlan(t, fixture)
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err == nil {
		t.Fatal("want error for task missing **Complexity:**, got nil")
	}
}

func TestExecActionWaveCompute_CycleDetected(t *testing.T) {
	fixture := `### Task 1: A

**Complexity:** Standard
**Risk:** Low
**Depends on:** Task 2
**Verify:** tests

**Files:**
- Create: ` + "`a.go`" + `

### Task 2: B

**Complexity:** Standard
**Risk:** Low
**Depends on:** Task 1
**Verify:** tests

**Files:**
- Create: ` + "`b.go`" + `
`
	path := waveComputeWritePlan(t, fixture)
	_, err := execActionWaveCompute(t.TempDir(), t.TempDir(), ExecuteStateIn{PlanPath: path})
	if err == nil {
		t.Fatal("want error for circular dependency, got nil")
	}
}

// TestExecuteState_WaveComputeDispatch routes a call through the top-level
// executeState dispatcher (rather than calling execActionWaveCompute
// directly) to cover the "wave-compute" switch case wiring in
// execute_state.go, and confirms the action is stateless: it succeeds even
// when root points at an empty directory with no execution state file.
func TestExecuteState_WaveComputeDispatch(t *testing.T) {
	path := waveComputeWritePlan(t, independentTasksFixture)
	root := t.TempDir() // deliberately empty: no .sdlc/execution/ state file

	res, err := executeState(root, root, ExecuteStateIn{
		Action:   "wave-compute",
		PlanPath: path,
	}, time.Now)
	if err != nil {
		t.Fatalf("executeState(wave-compute): %v", err)
	}
	out, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("result is %T, want map[string]any", res)
	}
	if out["route"] != "direct" && out["route"] != "waves" {
		t.Fatalf("route = %v, want direct or waves", out["route"])
	}

	// No state file should have been created as a side effect: root is a
	// separate empty temp dir from the plan fixture's own temp dir, so any
	// entry here would mean wave-compute wrote something despite being
	// documented as stateless.
	entries, statErr := os.ReadDir(root)
	if statErr != nil {
		t.Fatalf("ReadDir(root): %v", statErr)
	}
	if len(entries) != 0 {
		t.Fatalf("root dir entries = %v, want none written by wave-compute", entries)
	}
}

// TestWaveComputeRenderTasks_NameKey verifies that waveComputeRenderTasks
// emits "name" (not "title") in its output maps, matching the key the
// wave-start fact sheet writer reads via tm["name"].
func TestWaveComputeRenderTasks_NameKey(t *testing.T) {
	tasks := []wave.WaveTask{
		{Number: 1, Title: "Fix the widget", Complexity: "Standard", Risk: "Low", Files: []string{"a.go"}, Verify: "tests"},
		{Number: 2, Title: "Add feature", Complexity: "Complex", Risk: "High", Files: nil, Verify: ""},
	}

	rendered := waveComputeRenderTasks(tasks)

	if len(rendered) != 2 {
		t.Fatalf("len(rendered) = %d, want 2", len(rendered))
	}

	for i, m := range rendered {
		if _, ok := m["title"]; ok {
			t.Errorf("rendered[%d] has 'title' key — should be 'name'", i)
		}
		name, ok := m["name"]
		if !ok {
			t.Errorf("rendered[%d] missing 'name' key", i)
		}
		if name != tasks[i].Title {
			t.Errorf("rendered[%d][\"name\"] = %q, want %q", i, name, tasks[i].Title)
		}
	}
}
