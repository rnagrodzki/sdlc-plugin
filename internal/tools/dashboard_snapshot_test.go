package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/attention"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// dashNow is the fixed "now" of every dashboard snapshot test.
var dashNow = time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)

// dashRoot returns a temp repo root with an empty .sdlc-v2/runs/ folder.
func dashRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(resetDashboardParseCache)
	if err := os.MkdirAll(filepath.Join(root, paths.DataDir, paths.RunsSubdir), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// dashWriteJSON writes v as JSON to path (creating parent folders) and sets
// the file modification time to mtime.
func dashWriteJSON(t *testing.T, path string, v any, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// dashWriteState writes a state file named name under root's runs/ folder.
func dashWriteState(t *testing.T, root, name string, data map[string]any, mtime time.Time) {
	t.Helper()
	dashWriteJSON(t, filepath.Join(root, paths.DataDir, paths.RunsSubdir, name), data, mtime)
}

// dashWriteReviewDim writes one review dimension ledger file.
func dashWriteReviewDim(t *testing.T, root, run, dim string, data map[string]any, mtime time.Time) {
	t.Helper()
	dashWriteJSON(t, filepath.Join(root, paths.DataDir, paths.RunsSubdir, "ledger", run, dim+".json"), data, mtime)
}

// dashCollect collects a snapshot of one root at dashNow.
func dashCollect(t *testing.T, root string) DashboardRepo {
	t.Helper()
	snap := CollectDashboardSnapshot([]string{root}, dashNow, "test")
	if len(snap.Repos) != 1 {
		t.Fatalf("repos = %d, want 1", len(snap.Repos))
	}
	return snap.Repos[0]
}

// dashSessions returns dashboardSessionsFromEvidence of root at now, and
// fails the test on a read error.
func dashSessions(t *testing.T, root string, now time.Time) []DashboardSession {
	t.Helper()
	got, err := dashboardSessionsFromEvidence(root, now)
	if err != nil {
		t.Fatalf("dashboardSessionsFromEvidence: %v", err)
	}
	return got
}

// dashItemRoot is dashRoot for a test with item files. The root is a git
// repository with no commit, so the collect gives no git warning.
func dashItemRoot(t *testing.T) string {
	t.Helper()
	root := dashRoot(t)
	initGitFixture(t, root)
	return root
}

// dashWriteItem writes it to the item file of it.ID under root and returns the
// path. Kind, Key, Created and Body get a value when they are empty.
func dashWriteItem(t *testing.T, root string, it items.Item) string {
	t.Helper()
	for field, def := range map[*string]string{
		&it.Kind: items.KindDeferred, &it.Key: "k-" + it.ID, &it.Created: "2026-10-07T08:00:00Z", &it.Body: "text of " + it.ID,
	} {
		if *field == "" {
			*field = def
		}
	}
	data, err := it.Render()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(items.Dir(root), it.ID+".md")
	writeFile(t, path, string(data))
	return path
}

// dashLearnings returns dashboardLearnings of root at now, and fails the test
// on an item warning.
func dashLearnings(t *testing.T, root string, now time.Time) []DashboardLearning {
	t.Helper()
	got, err := dashboardLearnings(root, now)
	if err != nil {
		t.Fatalf("dashboardLearnings: %v", err)
	}
	return got
}

// dashDeferred returns dashboardOpenDeferred of root at dashNow, and fails the
// test on an item warning.
func dashDeferred(t *testing.T, root string) []DashboardDeferred {
	t.Helper()
	got, err := dashboardOpenDeferred(root, dashNow)
	if err != nil {
		t.Fatalf("dashboardOpenDeferred: %v", err)
	}
	return got
}

// dashRuns returns dashboardRecentRuns of root, and fails the test on a read
// error.
func dashRuns(t *testing.T, root string) []DashboardRun {
	t.Helper()
	got, err := dashboardRecentRuns(root)
	if err != nil {
		t.Fatalf("dashboardRecentRuns: %v", err)
	}
	return got
}

// dashOne collects a snapshot of one root and returns its only pipeline.
func dashOne(t *testing.T, root string) DashboardPipeline {
	t.Helper()
	repo := dashCollect(t, root)
	if len(repo.Pipelines) != 1 {
		t.Fatalf("pipelines = %d, want 1: %+v", len(repo.Pipelines), repo.Pipelines)
	}
	return repo.Pipelines[0]
}

func dashSteps(statuses ...string) []any {
	names := []string{"execute", "commit", "review", "pr", "verify-pipeline"}
	out := make([]any, 0, len(statuses))
	for i, s := range statuses {
		step := map[string]any{"name": names[i], "status": s}
		if s != StepPending {
			step["startedAt"] = "2026-10-07T09:00:00Z"
		}
		out = append(out, step)
	}
	return out
}

func dashStepStatuses(p DashboardPipeline) []string {
	out := make([]string, 0, len(p.Steps))
	for _, s := range p.Steps {
		out = append(out, s.Status)
	}
	return out
}

func TestDashboardSnapshot_PipelineStatus(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)
	old := dashNow.Add(-45 * time.Minute)

	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
		want  string
	}{
		// ship
		{"ship/completed when pipelineStatus is completed", func(t *testing.T, root string) {
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "pipelineStatus": "completed", "pipelineCompletedAt": "2026-10-07T09:50:00Z",
				"steps": dashSteps(StepCompleted, StepCompleted),
			}, fresh)
		}, PipelineCompleted},
		{"ship/failed when a step failed and the run is not in flight", func(t *testing.T, root string) {
			// No step was ever started, so shipRunInFlight is false.
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"steps":  []any{map[string]any{"name": "execute", "status": StepFailed, "error": "boom"}},
			}, fresh)
		}, PipelineFailed},
		{"ship/running when a failed step is still in flight", func(t *testing.T, root string) {
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "steps": dashSteps(StepFailed, StepPending),
			}, fresh)
		}, PipelineRunning},
		{"ship/running otherwise", func(t *testing.T, root string) {
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "steps": dashSteps(StepCompleted, StepInProgress, StepPending),
			}, fresh)
		}, PipelineRunning},
		{"ship/stalled when updatedAt is older than 30 min", func(t *testing.T, root string) {
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "steps": dashSteps(StepCompleted, StepInProgress, StepPending),
			}, old)
		}, PipelineStalled},

		// execute
		{"execute/completed when runStatus is completed", func(t *testing.T, root string) {
			dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "runStatus": "completed", "runCompletedAt": "2026-10-07T09:50:00Z",
				"waves": []any{map[string]any{"number": 1, "status": "completed"}},
			}, fresh)
		}, PipelineCompleted},
		{"execute/failed when a wave failed and no wave is in progress", func(t *testing.T, root string) {
			dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"waves": []any{
					map[string]any{"number": 1, "status": "completed"},
					map[string]any{"number": 2, "status": "failed"},
				},
			}, fresh)
		}, PipelineFailed},
		{"execute/running when a wave failed but another is in progress", func(t *testing.T, root string) {
			dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"waves": []any{
					map[string]any{"number": 1, "status": "failed"},
					map[string]any{"number": 2, "status": "in_progress"},
				},
			}, fresh)
		}, PipelineRunning},
		{"execute/running when a wave is partial only", func(t *testing.T, root string) {
			dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"waves":  []any{map[string]any{"number": 1, "status": "partial"}},
			}, fresh)
		}, PipelineRunning},
		{"execute/stalled when updatedAt is older than 30 min", func(t *testing.T, root string) {
			dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"waves":  []any{map[string]any{"number": 1, "status": "in_progress"}},
			}, old)
		}, PipelineStalled},

		// plan
		{"plan/completed when planIntegrity.done is set", func(t *testing.T, root string) {
			dashWriteState(t, root, "plan-main-20261007T090000Z.json", map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z", "done": "2026-10-07T09:40:00Z"},
				"checkpoint":    map[string]any{"step": "7"},
			}, fresh)
		}, PipelineCompleted},
		{"plan/running otherwise (never failed)", func(t *testing.T, root string) {
			dashWriteState(t, root, "plan-main-20261007T090000Z.json", map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z"},
				"checkpoint":    map[string]any{"step": "3"},
			}, fresh)
		}, PipelineRunning},
		{"plan/stalled when updatedAt is older than 30 min", func(t *testing.T, root string) {
			dashWriteState(t, root, "plan-main-20261007T090000Z.json", map[string]any{
				"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z"},
				"checkpoint":    map[string]any{"step": "3"},
			}, old)
		}, PipelineStalled},

		// review
		{"review/completed when each file has checkoutAt", func(t *testing.T, root string) {
			run := "review-2026-10-07T09-00-00Z"
			dashWriteReviewDim(t, root, run, "security", map[string]any{"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z"}, fresh)
			dashWriteReviewDim(t, root, run, "docs", map[string]any{"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:06:00Z"}, fresh)
		}, PipelineCompleted},
		{"review/running when a file has no checkoutAt (never failed)", func(t *testing.T, root string) {
			run := "review-2026-10-07T09-00-00Z"
			dashWriteReviewDim(t, root, run, "security", map[string]any{"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z"}, fresh)
			dashWriteReviewDim(t, root, run, "docs", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, fresh)
		}, PipelineRunning},
		{"review/stalled when updatedAt is older than 30 min", func(t *testing.T, root string) {
			run := "review-2026-10-07T09-00-00Z"
			dashWriteReviewDim(t, root, run, "docs", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, old)
		}, PipelineStalled},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			tc.setup(t, root)
			p := dashOne(t, root)
			if p.Status != tc.want {
				t.Errorf("status = %q, want %q", p.Status, tc.want)
			}
			if tc.want == PipelineCompleted && p.CompletedAt == nil {
				t.Errorf("completedAt = nil for a completed pipeline")
			}
			if tc.want != PipelineCompleted && p.CompletedAt != nil {
				t.Errorf("completedAt = %q, want nil", *p.CompletedAt)
			}
		})
	}
}

func TestDashboardSnapshot_Progress(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)

	t.Run("ship current comes from shipLastActiveStep", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "steps": dashSteps(StepCompleted, StepSkipped, StepCompleted, StepInProgress, StepPending),
		}, fresh)
		got := dashOne(t, root).Progress
		want := DashboardProgress{Done: 3, Total: 5, Current: "pr", Label: "step 4 of 5"}
		if got != want {
			t.Errorf("progress = %+v, want %+v", got, want)
		}
	})

	t.Run("execute done and total count tasks", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "totalTasks": 5,
			"waves": []any{
				map[string]any{"number": 1, "status": "completed", "tasks": []any{
					map[string]any{"id": "1", "status": "completed"},
					map[string]any{"id": "2", "status": "completed"},
				}},
				map[string]any{"number": 2, "status": "in_progress", "tasks": []any{
					map[string]any{"id": "3", "status": "completed"},
					map[string]any{"id": "4", "status": "in_progress"},
				}},
			},
		}, fresh)
		got := dashOne(t, root).Progress
		want := DashboardProgress{Done: 3, Total: 5, Current: "wave 2", Label: "3 of 5 tasks"}
		if got != want {
			t.Errorf("progress = %+v, want %+v", got, want)
		}
	})

	t.Run("plan position of checkpoint.step", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "plan-main-20261007T090000Z.json", map[string]any{
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z"},
			"checkpoint":    map[string]any{"step": "6.5"},
		}, fresh)
		got := dashOne(t, root).Progress
		want := DashboardProgress{Done: 4, Total: 5, Current: "finalize", Label: "finalize (5 of 5)"}
		if got != want {
			t.Errorf("progress = %+v, want %+v", got, want)
		}
	})

	t.Run("review done and total count dimensions", func(t *testing.T) {
		root := dashRoot(t)
		run := "review-2026-10-07T09-00-00Z"
		dashWriteReviewDim(t, root, run, "a-docs", map[string]any{"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z"}, fresh)
		dashWriteReviewDim(t, root, run, "b-security", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, fresh)
		dashWriteReviewDim(t, root, run, "c-tests", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, fresh)
		got := dashOne(t, root).Progress
		want := DashboardProgress{Done: 1, Total: 3, Current: "b-security", Label: "1 of 3 dimensions"}
		if got != want {
			t.Errorf("progress = %+v, want %+v", got, want)
		}
	})
}

func TestDashboardSnapshot_StepStatus(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)

	t.Run("ship step keeps the schema value", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "steps": dashSteps(StepCompleted, StepSkipped, StepInProgress, StepPending),
		}, fresh)
		got := dashStepStatuses(dashOne(t, root))
		want := []string{StepCompleted, StepSkipped, StepInProgress, StepPending}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("steps = %v, want %v", got, want)
		}
	})

	t.Run("ship failed step keeps the schema value", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "steps": dashSteps(StepCompleted, StepFailed),
		}, fresh)
		got := dashStepStatuses(dashOne(t, root))
		want := []string{StepCompleted, StepFailed}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("steps = %v, want %v", got, want)
		}
	})

	t.Run("execute wave keeps its value and partial becomes failed", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x",
			"waves": []any{
				map[string]any{"number": 1, "status": "completed"},
				map[string]any{"number": 2, "status": "partial"},
				map[string]any{"number": 3, "status": "failed"},
				map[string]any{"number": 4, "status": "in_progress"},
				map[string]any{"number": 5, "status": "pending"},
			},
		}, fresh)
		p := dashOne(t, root)
		got := dashStepStatuses(p)
		want := []string{StepCompleted, StepFailed, StepFailed, StepInProgress, StepPending}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("steps = %v, want %v", got, want)
		}
		if p.Steps[1].Name != "wave 2" {
			t.Errorf("step name = %q, want %q", p.Steps[1].Name, "wave 2")
		}
	})

	t.Run("plan step before, at, after the current step", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "plan-main-20261007T090000Z.json", map[string]any{
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z"},
			"checkpoint":    map[string]any{"step": "2"},
		}, fresh)
		got := dashStepStatuses(dashOne(t, root))
		want := []string{StepCompleted, StepCompleted, StepInProgress, StepPending, StepPending}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("steps = %v, want %v", got, want)
		}
	})

	t.Run("review dimension with and without checkoutAt", func(t *testing.T) {
		root := dashRoot(t)
		run := "review-2026-10-07T09-00-00Z"
		dashWriteReviewDim(t, root, run, "a", map[string]any{"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z"}, fresh)
		dashWriteReviewDim(t, root, run, "b", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, fresh)
		p := dashOne(t, root)
		got := dashStepStatuses(p)
		want := []string{StepCompleted, StepInProgress}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("steps = %v, want %v", got, want)
		}
		wantDetail := []*DashboardStepDetail{{Kind: dashboardKindFindings}, nil}
		for i, s := range p.Steps {
			if !reflect.DeepEqual(s.Detail, wantDetail[i]) {
				t.Errorf("step %q detail = %+v, want %+v", s.Name, s.Detail, wantDetail[i])
			}
		}
	})
}

func TestDashboardSnapshot_IssueSources(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)

	t.Run("ship step failed gives a step issue", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x",
			"steps": []any{
				map[string]any{"name": "pr", "status": StepFailed, "error": "gh auth failed", "startedAt": "2026-10-07T09:00:00Z"},
				map[string]any{"name": "verify-pipeline", "status": StepFailed, "reason": "ci red", "startedAt": "2026-10-07T09:00:00Z"},
			},
		}, fresh)
		got := dashOne(t, root).Issues
		want := []DashboardIssue{
			{Source: "step", Severity: "high", Text: "gh auth failed", Ref: "pr"},
			{Source: "step", Severity: "high", Text: "ci red", Ref: "verify-pipeline"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("issues = %+v, want %+v", got, want)
		}
	})

	t.Run("execute wave failed or partial gives a wave issue", func(t *testing.T) {
		root := dashRoot(t)
		dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x",
			"waves": []any{
				map[string]any{"number": 1, "status": "completed"},
				map[string]any{"number": 2, "status": "partial"},
				map[string]any{"number": 3, "status": "failed"},
			},
		}, fresh)
		got := dashOne(t, root).Issues
		want := []DashboardIssue{
			{Source: "wave", Severity: "high", Text: "partial", Ref: "wave 2"},
			{Source: "wave", Severity: "high", Text: "failed", Ref: "wave 3"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("issues = %+v, want %+v", got, want)
		}
	})

	t.Run("review finding gives a review issue", func(t *testing.T) {
		root := dashRoot(t)
		findings, _ := json.Marshal([]map[string]any{
			{"severity": "medium", "file": "a.go", "line": 12, "rationale": "nil map write"},
			{"severity": "low", "file": "b.go", "line": 3, "rationale": "typo"},
		})
		run := "review-2026-10-07T09-00-00Z"
		dashWriteReviewDim(t, root, run, "code", map[string]any{
			"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z", "findings": string(findings),
		}, fresh)
		dashWriteReviewDim(t, root, run, "docs", map[string]any{
			"checkinAt": "2026-10-07T09:00:00Z", "checkoutAt": "2026-10-07T09:05:00Z", "findings": "## markdown, not JSON",
		}, fresh)
		p := dashOne(t, root)
		want := []DashboardIssue{
			{Source: "review", Severity: "medium", Text: "nil map write", File: "a.go", Line: "12", Ref: "code"},
			{Source: "review", Severity: "low", Text: "typo", File: "b.go", Line: "3", Ref: "code"},
			// Markdown findings count as none, and a state issue says so.
			{Source: "state", Severity: "medium", Text: "the findings of worker file docs.json are not a JSON list: the dimension shows no findings"},
		}
		if !reflect.DeepEqual(p.Issues, want) {
			t.Errorf("issues = %+v, want %+v", p.Issues, want)
		}
		wantSteps := []DashboardStep{
			{Name: "code", Status: StepCompleted, Detail: &DashboardStepDetail{
				Kind: dashboardKindFindings,
				Findings: []DashboardReviewFinding{
					{Text: "nil map write", Severity: "medium", File: "a.go", Line: "12"},
					{Text: "typo", Severity: "low", File: "b.go", Line: "3"},
				},
			}},
			{Name: "docs", Status: StepCompleted, Detail: &DashboardStepDetail{Kind: dashboardKindFindings}},
		}
		if !reflect.DeepEqual(p.Steps, wantSteps) {
			t.Errorf("steps = %+v, want %+v", p.Steps, wantSteps)
		}
	})
}

func TestDashboardSnapshot_ExecuteProgressJoinsByWaveRunID(t *testing.T) {
	root := dashRoot(t)
	runs := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	stateTime := dashNow.Add(-2 * time.Hour)
	progressTime := dashNow.Add(-5 * time.Minute)
	decoyTime := dashNow.Add(-10 * time.Second)

	dashWriteState(t, root, "execute-feat-x-20261007T080000Z.json", map[string]any{
		"branch": "feat/x",
		"waves":  []any{map[string]any{"number": 1, "status": "in_progress", "runId": "run-abc"}},
	}, stateTime)
	dashWriteJSON(t, filepath.Join(runs, "run-abc", "progress", "1.json"), map[string]any{"phase": "editing"}, progressTime)
	// Decoys named after the state file timestamp: a join by file name would
	// pick these newer files.
	dashWriteJSON(t, filepath.Join(runs, "20261007T080000Z", "progress", "1.json"), map[string]any{}, decoyTime)
	dashWriteJSON(t, filepath.Join(runs, "20261007T080000", "progress", "1.json"), map[string]any{}, decoyTime)

	p := dashOne(t, root)
	if want := dashFormat(progressTime); p.UpdatedAt != want {
		t.Errorf("updatedAt = %q, want %q (from runs/run-abc/progress)", p.UpdatedAt, want)
	}
	if p.Status != PipelineRunning {
		t.Errorf("status = %q, want %q", p.Status, PipelineRunning)
	}
}

func TestDashboardSnapshot_EvidenceLinesExtendUpdatedAt(t *testing.T) {
	root := dashRoot(t)
	dashWriteState(t, root, "ship-feat-x-20261007T080000Z.json", map[string]any{
		"branch": "feat/x", "steps": dashSteps(StepInProgress),
	}, dashNow.Add(-2*time.Hour))
	ev := filepath.Join(root, paths.DataDir, paths.EvidenceSubdir)
	if err := os.MkdirAll(ev, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"ts":"2026-10-07T09:58:00Z","branch":"feat/x","command":"go test"}` + "\n" +
		`{"ts":"2026-10-07T09:59:30Z","branch":"other","command":"ls"}` + "\n"
	if err := os.WriteFile(filepath.Join(ev, "cli-executions.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}

	p := dashOne(t, root)
	if p.UpdatedAt != "2026-10-07T09:58:00Z" {
		t.Errorf("updatedAt = %q, want the newest evidence line of the branch", p.UpdatedAt)
	}
	if p.Status != PipelineRunning {
		t.Errorf("status = %q, want %q", p.Status, PipelineRunning)
	}
}

func TestDashboardSnapshot_HistoryWindow(t *testing.T) {
	cases := []struct {
		name  string
		file  string
		data  map[string]any
		age   time.Duration
		shows bool
	}{
		{"completed after 25 h still shows", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"pipelineStatus": "completed", "steps": dashSteps(StepCompleted)}, 25 * time.Hour, true},
		{"completed within the window shows", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"pipelineStatus": "completed", "steps": dashSteps(StepCompleted)}, dashboardPipelineWindow - time.Hour, true},
		{"completed at the window limit shows", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"pipelineStatus": "completed", "steps": dashSteps(StepCompleted)}, dashboardPipelineWindow, true},
		{"completed 1 ns past the window is hidden", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"pipelineStatus": "completed", "steps": dashSteps(StepCompleted)}, dashboardPipelineWindow + time.Nanosecond, false},
		{"completed older than the window is hidden", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"pipelineStatus": "completed", "steps": dashSteps(StepCompleted)}, dashboardPipelineWindow + time.Hour, false},
		{"failed after 25 h still shows", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"steps": []any{map[string]any{"name": "pr", "status": StepFailed}}}, 25 * time.Hour, true},
		{"failed at the window limit shows", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"steps": []any{map[string]any{"name": "pr", "status": StepFailed}}}, dashboardPipelineWindow, true},
		{"failed 1 ns past the window is hidden", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"steps": []any{map[string]any{"name": "pr", "status": StepFailed}}}, dashboardPipelineWindow + time.Nanosecond, false},
		{"failed older than the window is hidden", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"steps": []any{map[string]any{"name": "pr", "status": StepFailed}}}, dashboardPipelineWindow + time.Hour, false},
		{"running older than the window shows as stalled", "ship-feat-x-20261006T090000Z.json",
			map[string]any{"steps": dashSteps(StepInProgress)}, 2 * dashboardPipelineWindow, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, tc.file, tc.data, dashNow.Add(-tc.age))
			repo := dashCollect(t, root)
			if got := len(repo.Pipelines) == 1; got != tc.shows {
				t.Errorf("shows = %v, want %v", got, tc.shows)
			}
		})
	}
}

func TestDashboardSnapshot_Worktree(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)
	root := dashRoot(t)
	dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
		"branch": "feat/x", "worktree": "/wt/ship", "steps": dashSteps(StepInProgress),
	}, fresh)
	dashWriteState(t, root, "execute-feat-y-20261007T090100Z.json", map[string]any{
		"branch": "feat/y", "worktree": "/wt/exec", "waves": []any{},
	}, fresh)
	dashWriteState(t, root, "plan-feat-x-20261007T090200Z.json", map[string]any{
		"worktree": "/wt/ignored", "checkpoint": map[string]any{"step": "1"},
	}, fresh)
	dashWriteReviewDim(t, root, "review-2026-10-07T09-00-00Z", "docs", map[string]any{"checkinAt": "2026-10-07T09:00:00Z"}, fresh)

	got := map[string]string{}
	for _, p := range dashCollect(t, root).Pipelines {
		got[p.Kind] = p.Worktree
	}
	want := map[string]string{"ship": "/wt/ship", "execute": "/wt/exec", "plan": "", "review": ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktree by kind = %v, want %v", got, want)
	}
}

func TestDashboardSnapshot_LinkedWorktreeShowsOnce(t *testing.T) {
	main := dashRoot(t)
	linked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(linked, paths.DataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	// A linked worktree's runs/ is a symlink to the main worktree's runs/.
	if err := os.Symlink(filepath.Join(main, paths.DataDir, paths.RunsSubdir), filepath.Join(linked, paths.DataDir, paths.RunsSubdir)); err != nil {
		t.Fatal(err)
	}
	dashWriteState(t, main, "ship-feat-x-20261007T090000Z.json", map[string]any{
		"branch": "feat/x", "worktree": linked, "steps": dashSteps(StepInProgress),
	}, dashNow.Add(-time.Minute))

	t.Run("main and linked roots give one repo", func(t *testing.T) {
		snap := CollectDashboardSnapshot([]string{linked, main}, dashNow, "test")
		if len(snap.Repos) != 1 {
			t.Fatalf("repos = %d, want 1", len(snap.Repos))
		}
		repo := snap.Repos[0]
		if repo.Root != filepath.Clean(main) {
			t.Errorf("root = %q, want main root %q", repo.Root, main)
		}
		if len(repo.Pipelines) != 1 || repo.Pipelines[0].Worktree != linked {
			t.Errorf("pipelines = %+v, want one with worktree %q", repo.Pipelines, linked)
		}
	})

	t.Run("linked root alone maps to the main root", func(t *testing.T) {
		snap := CollectDashboardSnapshot([]string{linked}, dashNow, "test")
		if len(snap.Repos) != 1 {
			t.Fatalf("repos = %d, want 1", len(snap.Repos))
		}
		wantRoot, err := filepath.EvalSymlinks(main)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Repos[0].Root != wantRoot {
			t.Errorf("root = %q, want %q", snap.Repos[0].Root, wantRoot)
		}
		if len(snap.Repos[0].Pipelines) != 1 {
			t.Errorf("pipelines = %d, want 1", len(snap.Repos[0].Pipelines))
		}
	})
}

func TestDashboardSnapshot_ListsAreNeverNull(t *testing.T) {
	orig := dashboardActivity
	t.Cleanup(func() { dashboardActivity = orig })
	dashboardActivity = func(string, time.Time) dashboardActivityOut {
		return dashboardActivityOut{}
	}

	empty := dashRoot(t)
	withRun := dashRoot(t)
	dashWriteState(t, withRun, "execute-feat-x-20261007T090000Z.json", map[string]any{"branch": "feat/x"}, dashNow.Add(-time.Minute))
	absent := filepath.Join(t.TempDir(), "gone")

	snap := CollectDashboardSnapshot([]string{empty, withRun, absent}, dashNow, "test")
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	// completedAt is the only field allowed to be null.
	s := strings.ReplaceAll(string(b), `"completedAt":null`, "")
	if strings.Contains(s, "null") {
		t.Errorf("snapshot JSON holds null: %s", b)
	}

	none := CollectDashboardSnapshot(nil, dashNow, "test")
	if b, _ := json.Marshal(none); !strings.Contains(string(b), `"repos":[]`) {
		t.Errorf("empty snapshot = %s, want repos []", b)
	}
}

func TestDashboardSnapshot_AbsentRepo(t *testing.T) {
	calls := 0
	orig := dashboardActivity
	t.Cleanup(func() { dashboardActivity = orig })
	dashboardActivity = func(root string, now time.Time) dashboardActivityOut {
		calls++
		return orig(root, now)
	}

	absent := filepath.Join(t.TempDir(), "gone")
	repo := dashCollect(t, absent)
	if repo.Error == "" {
		t.Error("error = \"\", want error text")
	}
	if repo.Root != absent || repo.Name != "gone" {
		t.Errorf("root, name = %q, %q", repo.Root, repo.Name)
	}
	if len(repo.Pipelines) != 0 || len(repo.Sessions) != 0 || len(repo.Learnings) != 0 || len(repo.Deferred) != 0 {
		t.Errorf("lists not empty: %+v", repo)
	}
	if repo.Pipelines == nil || repo.Sessions == nil || repo.Learnings == nil || repo.Deferred == nil {
		t.Errorf("a list is nil: %+v", repo)
	}
	if calls != 0 {
		t.Errorf("collectActivity calls = %d for an absent repo, want 0", calls)
	}
}

func TestDashboardSnapshot_CallsActivityOncePerRepo(t *testing.T) {
	calls := map[string]int{}
	orig := dashboardActivity
	t.Cleanup(func() { dashboardActivity = orig })
	dashboardActivity = func(root string, now time.Time) dashboardActivityOut {
		calls[root]++
		if !now.Equal(dashNow) {
			t.Errorf("now = %v, want %v", now, dashNow)
		}
		return dashboardActivityOut{
			sessions:  []DashboardSession{{ID: "s-" + filepath.Base(root), Timeline: []DashboardEvent{}}},
			learnings: []DashboardLearning{{Heading: "l-" + filepath.Base(root)}},
			deferred:  []DashboardDeferred{{ID: "d-" + filepath.Base(root)}},
			history:   []DashboardRun{{Kind: "r-" + filepath.Base(root)}},
		}
	}

	a, b := dashRoot(t), dashRoot(t)
	snap := CollectDashboardSnapshot([]string{a, b, a}, dashNow, "test")
	if len(snap.Repos) != 2 {
		t.Fatalf("repos = %d, want 2", len(snap.Repos))
	}
	if calls[a] != 1 || calls[b] != 1 || len(calls) != 2 {
		t.Errorf("calls = %v, want one for each repo", calls)
	}
	for _, repo := range snap.Repos {
		base := filepath.Base(repo.Root)
		if len(repo.Sessions) != 1 || repo.Sessions[0].ID != "s-"+base ||
			len(repo.Learnings) != 1 || repo.Learnings[0].Heading != "l-"+base ||
			len(repo.Deferred) != 1 || repo.Deferred[0].ID != "d-"+base ||
			len(repo.History) != 1 || repo.History[0].Kind != "r-"+base {
			t.Errorf("repo %s activity = %+v %+v %+v %+v", repo.Root, repo.Sessions, repo.Learnings, repo.Deferred, repo.History)
		}
	}
}

func TestDashboardSnapshot_StepConstantsMatchSchema(t *testing.T) {
	b, err := os.ReadFile("../../plugins/sdlc/schemas/ship-state.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Steps struct {
				Items struct {
					Properties struct {
						Status struct {
							Enum []string `json:"enum"`
						} `json:"status"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"steps"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	got := []string{StepPending, StepInProgress, StepCompleted, StepSkipped, StepFailed}
	want := append([]string(nil), schema.Properties.Steps.Items.Properties.Status.Enum...)
	sort.Strings(got)
	sort.Strings(want)
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("Step* constants = %v, schema steps[].status enum = %v", got, want)
	}
}

func dashFormat(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// dashQuestionRecord returns a question wait record of session sid on branch,
// asked at the given time, with the fixed header "Approach".
func dashQuestionRecord(sid, toolUseID, branch, text string, asked time.Time) attention.Record {
	return attention.Record{
		Kind:      attention.KindQuestion,
		SessionID: sid,
		ToolUseID: toolUseID,
		Branch:    branch,
		Header:    "Approach",
		Text:      text,
		AskedAt:   dashFormat(asked),
	}
}

// dashWriteAttention stores r under root with attention.Write and fails the
// test when the write fails.
func dashWriteAttention(t *testing.T, root string, r attention.Record) {
	t.Helper()
	if err := attention.Write(root, r); err != nil {
		t.Fatalf("attention.Write: %v", err)
	}
}

// dashRunningShip writes a running ship state on feat/x for session sid and
// sets the file modification time to mtime. An empty sid leaves the state
// without a session ID.
func dashRunningShip(t *testing.T, root, sid string, mtime time.Time) {
	t.Helper()
	data := map[string]any{"branch": "feat/x", "steps": dashSteps(StepCompleted, StepInProgress)}
	if sid != "" {
		data["sessionId"] = sid
	}
	dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", data, mtime)
}

// TestDashboardSnapshot_AttentionJoin checks which wait records the snapshot
// joins to a running pipeline: the session ID must match, the branch slugs
// must match, and the record must be inside the history window.
func TestDashboardSnapshot_AttentionJoin(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)
	asked := dashNow.Add(-5 * time.Minute)
	perm := attention.Record{
		Kind: attention.KindPermission, SessionID: "s1", Branch: "feat/x",
		Header: "Permission", Text: "Bash: go test ./...", AskedAt: dashFormat(asked),
	}

	cases := []struct {
		name string
		rec  attention.Record
		sid  string // session ID of the pipeline; "" for none
		want bool
	}{
		{"same session and branch", dashQuestionRecord("s1", "t1", "feat/x", "Which approach?", asked), "s1", true},
		{"branch spelled as its slug", dashQuestionRecord("s1", "t1", "feat-x", "Which approach?", asked), "s1", true},
		{"permission record", perm, "s1", true},
		{"other branch", dashQuestionRecord("s1", "t1", "main", "Which approach?", asked), "s1", false},
		{"other session", dashQuestionRecord("s2", "t1", "feat/x", "Which approach?", asked), "s1", false},
		{"pipeline without a session ID", dashQuestionRecord("s1", "t1", "feat/x", "Which approach?", asked), "", false},
		{"record older than the history window", dashQuestionRecord("s1", "t1", "feat/x", "Which approach?", dashNow.Add(-25*time.Hour)), "s1", false},
		{"record inside the history window", dashQuestionRecord("s1", "t1", "feat/x", "Which approach?", dashNow.Add(-23*time.Hour)), "s1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashRunningShip(t, root, tc.sid, fresh)
			dashWriteAttention(t, root, tc.rec)

			p := dashOne(t, root)
			if !tc.want {
				if p.Attention != nil {
					t.Errorf("attention = %+v, want nil", *p.Attention)
				}
				return
			}
			if p.Attention == nil {
				t.Fatalf("attention = nil, want the record %+v", tc.rec)
			}
			want := DashboardAttention{Kind: tc.rec.Kind, AskedAt: tc.rec.AskedAt, Header: tc.rec.Header, Text: tc.rec.Text}
			if *p.Attention != want {
				t.Errorf("attention = %+v, want %+v", *p.Attention, want)
			}
		})
	}
}

// TestDashboardSnapshot_AttentionNewestWins checks that, with two records for
// one pipeline, the record with the newest askedAt is the one shown. The newer
// record is written first, so the file order cannot decide the result.
func TestDashboardSnapshot_AttentionNewestWins(t *testing.T) {
	root := dashRoot(t)
	dashRunningShip(t, root, "s1", dashNow.Add(-time.Minute))
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-new", "feat/x", "new question", dashNow.Add(-2*time.Minute)))
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-old", "feat/x", "old question", dashNow.Add(-20*time.Minute)))

	p := dashOne(t, root)
	if p.Attention == nil || p.Attention.Text != "new question" {
		t.Errorf("attention = %+v, want the record with text %q", p.Attention, "new question")
	}
}

// TestDashboardSnapshot_AttentionKeepsRunning checks that a running pipeline
// with an open wait stays running after the stall limit, with no stalled
// issue, and that a pipeline with no wait of its own still stalls.
func TestDashboardSnapshot_AttentionKeepsRunning(t *testing.T) {
	idle := dashNow.Add(-31 * time.Minute)
	asked := dashNow.Add(-30 * time.Minute)

	cases := []struct {
		name       string
		rec        *attention.Record
		wantStatus string
	}{
		{"matching record keeps running", &attention.Record{
			Kind: attention.KindQuestion, SessionID: "s1", ToolUseID: "t1", Branch: "feat/x",
			Header: "Approach", Text: "Which approach?", AskedAt: dashFormat(asked),
		}, PipelineRunning},
		{"no record stalls", nil, PipelineStalled},
		{"record of another session stalls", &attention.Record{
			Kind: attention.KindQuestion, SessionID: "s2", ToolUseID: "t1", Branch: "feat/x",
			Header: "Approach", Text: "Which approach?", AskedAt: dashFormat(asked),
		}, PipelineStalled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashRunningShip(t, root, "s1", idle)
			if tc.rec != nil {
				dashWriteAttention(t, root, *tc.rec)
			}

			p := dashOne(t, root)
			if p.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", p.Status, tc.wantStatus)
			}
			stalledIssues := 0
			for _, is := range p.Issues {
				if is.Source == dashboardSourcePipeline && is.Text == dashboardStalledText {
					stalledIssues++
				}
			}
			if wantIssues := map[string]int{PipelineRunning: 0, PipelineStalled: 1}[tc.wantStatus]; stalledIssues != wantIssues {
				t.Errorf("stalled issues = %d, want %d", stalledIssues, wantIssues)
			}
		})
	}
}

// TestDashboardSnapshot_AttentionShipNestedExecute checks that a ship run and
// its nested execute run share a session and a branch, so the record joins
// the ship and the snapshot shows one attention mark, on the ship only.
func TestDashboardSnapshot_AttentionShipNestedExecute(t *testing.T) {
	root := dashRoot(t)
	dashWriteState(t, root, dashJoinShipFile, dashJoinShipData(), dashJoinFresh)
	exec := dashJoinExecData("feat/x", "2026-10-07T08:01:00Z", "a1b2c3d")
	exec["sessionId"] = "s-ship"
	dashWriteState(t, root, dashJoinExecFile("20261007T080100Z"), exec, dashJoinFresh)
	dashWriteAttention(t, root, dashQuestionRecord("s-ship", "t1", "feat/x", "Which approach?", dashNow.Add(-5*time.Minute)))

	repo := dashCollect(t, root)
	if len(repo.Pipelines) != 1 || repo.Pipelines[0].Kind != "ship" {
		t.Fatalf("pipelines = %v, want the ship only", dashJoinKinds(repo.Pipelines))
	}
	ship := repo.Pipelines[0]
	if ship.Attention == nil || ship.Attention.Text != "Which approach?" {
		t.Errorf("ship attention = %+v, want the record", ship.Attention)
	}
	if d := dashJoinStep(t, ship, "execute").Detail; d == nil || d.Kind != dashboardKindWaves {
		t.Errorf("execute detail = %+v, want the nested execute waves", d)
	}
	b, err := json.Marshal(repo)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `"attention":`); n != 1 {
		t.Errorf("attention marks in the repo JSON = %d, want 1", n)
	}
}

// TestDashboardSnapshot_AttentionRunningOnly checks that a pipeline whose
// status is not running never gets attention, even when a record has the same
// session and branch, and that a running plan does get it.
func TestDashboardSnapshot_AttentionRunningOnly(t *testing.T) {
	fresh := dashNow.Add(-time.Minute)
	cases := []struct {
		name  string
		file  string
		data  map[string]any
		wants bool
	}{
		{"completed ship", "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "sessionId": "s1", "pipelineStatus": "completed",
			"pipelineCompletedAt": "2026-10-07T09:50:00Z", "steps": dashSteps(StepCompleted, StepCompleted),
		}, false},
		{"failed ship", "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "sessionId": "s1",
			"steps": []any{map[string]any{"name": "execute", "status": StepFailed, "error": "boom"}},
		}, false},
		{"completed plan", "plan-feat-x-20261007T090000Z.json", map[string]any{
			"sessionId":     "s1",
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z", "done": "2026-10-07T09:40:00Z"},
			"checkpoint":    map[string]any{"step": "7"},
		}, false},
		{"running plan", "plan-feat-x-20261007T090000Z.json", map[string]any{
			"sessionId":     "s1",
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-07T09:00:00Z"},
			"checkpoint":    map[string]any{"step": "3"},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, tc.file, tc.data, fresh)
			dashWriteAttention(t, root, dashQuestionRecord("s1", "t1", "feat/x", "Which approach?", dashNow.Add(-5*time.Minute)))

			p := dashOne(t, root)
			if got := p.Attention != nil; got != tc.wants {
				t.Errorf("attention set = %v, want %v (status %q)", got, tc.wants, p.Status)
			}
		})
	}
}

// TestDashboardSnapshot_AttentionUnreadableFolder checks that a record folder
// that cannot be read gives no attention and no repo error. A regular file in
// place of the folder makes the read fail.
func TestDashboardSnapshot_AttentionUnreadableFolder(t *testing.T) {
	root := dashRoot(t)
	dashRunningShip(t, root, "s1", dashNow.Add(-time.Minute))
	dir := attention.Dir(root)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := attention.List(root, dashNow, dashboardHistoryWindow); err == nil {
		t.Fatal("attention.List error = nil, want a read error for the setup to be valid")
	}

	repo := dashCollect(t, root)
	if repo.Error != "" {
		t.Errorf("repo error = %q, want empty", repo.Error)
	}
	if len(repo.Pipelines) != 1 {
		t.Fatalf("pipelines = %d, want 1", len(repo.Pipelines))
	}
	if repo.Pipelines[0].Attention != nil {
		t.Errorf("attention = %+v, want nil", *repo.Pipelines[0].Attention)
	}
	if repo.LoneWaits == nil || len(repo.LoneWaits) != 0 {
		t.Errorf("loneWaits = %#v, want []", repo.LoneWaits)
	}
	if len(repo.Warnings) != 1 || !strings.HasPrefix(repo.Warnings[0], "Attention folder unread: ") {
		t.Errorf("warnings = %q, want one \"Attention folder unread: ...\" entry", repo.Warnings)
	}
}

// TestDashboardAttachAttention checks the branches of dashboardAttachAttention
// that the snapshot tests do not reach: the guards, a record whose time does
// not parse, equal times, and the UTC form of askedAt.
func TestDashboardAttachAttention(t *testing.T) {
	rec := func(sid, text, asked string) attention.Record {
		return attention.Record{
			Kind: attention.KindQuestion, SessionID: sid, ToolUseID: "t-" + text, Branch: "feat/x",
			Header: "Approach", Text: text, AskedAt: asked,
		}
	}
	pipeline := func(status, sid string) DashboardPipeline {
		return DashboardPipeline{Kind: "ship", Branch: "feat/x", Status: status, SessionID: sid}
	}

	cases := []struct {
		name     string
		p        DashboardPipeline
		recs     []attention.Record
		wantText string // "" means attention stays nil
		wantAsk  string
		wantIdx  []int // indexes in recs that belong to p
	}{
		{"no records", pipeline(PipelineRunning, "s1"), nil, "", "", nil},
		{"empty session never matches an empty record session", pipeline(PipelineRunning, ""),
			[]attention.Record{rec("", "q", "2026-10-07T09:55:00Z")}, "", "", nil},
		{"completed pipeline", pipeline(PipelineCompleted, "s1"),
			[]attention.Record{rec("s1", "q", "2026-10-07T09:55:00Z")}, "", "", nil},
		{"stalled pipeline", pipeline(PipelineStalled, "s1"),
			[]attention.Record{rec("s1", "q", "2026-10-07T09:55:00Z")}, "", "", nil},
		{"record with an unparseable time is skipped", pipeline(PipelineRunning, "s1"),
			[]attention.Record{rec("s1", "valid", "2026-10-07T09:50:00Z"), rec("s1", "broken", "yesterday")}, "valid", "2026-10-07T09:50:00Z", []int{0, 1}},
		{"equal times: the later record wins", pipeline(PipelineRunning, "s1"),
			[]attention.Record{rec("s1", "first", "2026-10-07T09:50:00Z"), rec("s1", "second", "2026-10-07T09:50:00Z")}, "second", "2026-10-07T09:50:00Z", []int{0, 1}},
		{"newest wins whatever the list order", pipeline(PipelineRunning, "s1"),
			[]attention.Record{rec("s1", "newer", "2026-10-07T09:55:00Z"), rec("s1", "older", "2026-10-07T09:40:00Z")}, "newer", "2026-10-07T09:55:00Z", []int{0, 1}},
		{"askedAt is written in UTC", pipeline(PipelineRunning, "s1"),
			[]attention.Record{rec("s1", "zoned", "2026-10-07T11:00:00+01:00")}, "zoned", "2026-10-07T10:00:00Z", []int{0}},
		{"only the records of the session and branch belong to the pipeline", pipeline(PipelineRunning, "s1"),
			[]attention.Record{rec("s2", "other session", "2026-10-07T09:55:00Z"), rec("s1", "mine", "2026-10-07T09:50:00Z"),
				{Kind: attention.KindQuestion, SessionID: "s1", ToolUseID: "t-main", Branch: "main", Header: "Approach", Text: "other branch", AskedAt: "2026-10-07T09:56:00Z"}},
			"mine", "2026-10-07T09:50:00Z", []int{1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.p
			idx := dashboardAttachAttention(&p, tc.recs)
			if !reflect.DeepEqual(idx, tc.wantIdx) {
				t.Errorf("matched indexes = %v, want %v", idx, tc.wantIdx)
			}
			if tc.wantText == "" {
				if p.Attention != nil {
					t.Errorf("attention = %+v, want nil", *p.Attention)
				}
				return
			}
			if p.Attention == nil {
				t.Fatalf("attention = nil, want text %q", tc.wantText)
			}
			if p.Attention.Text != tc.wantText || p.Attention.AskedAt != tc.wantAsk {
				t.Errorf("attention = %+v, want text %q asked at %q", *p.Attention, tc.wantText, tc.wantAsk)
			}
		})
	}
}

// dashLoneTexts returns the Text of every lone wait of repo, in order.
func dashLoneTexts(repo DashboardRepo) []string {
	out := make([]string, 0, len(repo.LoneWaits))
	for _, w := range repo.LoneWaits {
		out = append(out, w.Text)
	}
	return out
}

// TestDashboardSnapshot_LoneWaitsJoin checks which records the snapshot lists
// as lone waits next to a running ship pipeline of session s1 on feat/x. The
// records of that session and branch are taken by the pipeline, the newest
// one and the older ones. The other records are lone.
func TestDashboardSnapshot_LoneWaitsJoin(t *testing.T) {
	root := dashRoot(t)
	dashRunningShip(t, root, "s1", dashNow.Add(-time.Minute))
	at := func(min int) time.Time { return dashNow.Add(-time.Duration(min) * time.Minute) }
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-new", "feat/x", "matched newest", at(2)))
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-old", "feat/x", "matched older", at(20)))
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-slug", "feat-x", "matched by slug", at(30)))
	dashWriteAttention(t, root, dashQuestionRecord("s1", "t-main", "main", "other branch", at(10)))
	dashWriteAttention(t, root, dashQuestionRecord("s9", "t-s9", "main", "no run", at(5)))

	repo := dashCollect(t, root)
	if len(repo.Pipelines) != 1 || repo.Pipelines[0].Attention == nil || repo.Pipelines[0].Attention.Text != "matched newest" {
		t.Fatalf("pipelines = %+v, want one pipeline with attention %q", repo.Pipelines, "matched newest")
	}
	want := []string{"no run", "other branch"}
	if got := dashLoneTexts(repo); !reflect.DeepEqual(got, want) {
		t.Errorf("lone wait texts = %v, want %v", got, want)
	}
}

// TestDashboardSnapshot_LoneWaitsHiddenPipeline checks that a record of a
// pipeline that the page does not show is a lone wait: a completed ship older
// than the pipeline window is hidden, and a completed ship inside the window
// is shown but takes no record, because only a running pipeline takes one.
func TestDashboardSnapshot_LoneWaitsHiddenPipeline(t *testing.T) {
	cases := []struct {
		name      string
		completed time.Time
		wantShown int
	}{
		{"hidden completed pipeline", dashNow.Add(-8 * 24 * time.Hour), 0},
		{"shown completed pipeline", dashNow.Add(-time.Hour), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x", "sessionId": "s1", "pipelineStatus": "completed",
				"pipelineCompletedAt": dashFormat(tc.completed), "steps": dashSteps(StepCompleted, StepCompleted),
			}, tc.completed)
			dashWriteAttention(t, root, dashQuestionRecord("s1", "t1", "feat/x", "left behind", dashNow.Add(-5*time.Minute)))

			repo := dashCollect(t, root)
			if len(repo.Pipelines) != tc.wantShown {
				t.Fatalf("pipelines = %d, want %d", len(repo.Pipelines), tc.wantShown)
			}
			if got, want := dashLoneTexts(repo), []string{"left behind"}; !reflect.DeepEqual(got, want) {
				t.Errorf("lone wait texts = %v, want %v", got, want)
			}
		})
	}
}

// TestDashboardSnapshot_LoneWaitsNestedExecute checks that a record of the
// session of a nested execute run is not a lone wait. The join drops the
// nested execute pipeline from the final list, so the take must happen in the
// attach loop and not from the final pipelines.
func TestDashboardSnapshot_LoneWaitsNestedExecute(t *testing.T) {
	root := dashRoot(t)
	dashWriteState(t, root, dashJoinShipFile, dashJoinShipData(), dashJoinFresh)
	exec := dashJoinExecData("feat/x", "2026-10-07T08:01:00Z", "a1b2c3d")
	exec["sessionId"] = "s-exec"
	dashWriteState(t, root, dashJoinExecFile("20261007T080100Z"), exec, dashJoinFresh)
	dashWriteAttention(t, root, dashQuestionRecord("s-exec", "t1", "feat/x", "execute question", dashNow.Add(-5*time.Minute)))
	dashWriteAttention(t, root, dashQuestionRecord("s-ship", "t2", "feat/x", "ship question", dashNow.Add(-4*time.Minute)))

	repo := dashCollect(t, root)
	if len(repo.Pipelines) != 1 || repo.Pipelines[0].Kind != "ship" {
		t.Fatalf("pipelines = %v, want the ship only", dashJoinKinds(repo.Pipelines))
	}
	if got := dashLoneTexts(repo); len(got) != 0 {
		t.Errorf("lone wait texts = %v, want none", got)
	}
}

// TestDashboardSnapshot_LoneWaitsCutWarning checks that lone waits past
// dashboardLoneWaitLimit give one repo warning with the count of the waits
// not shown.
func TestDashboardSnapshot_LoneWaitsCutWarning(t *testing.T) {
	root := dashRoot(t)
	for i := 0; i < dashboardLoneWaitLimit+3; i++ {
		dashWriteAttention(t, root, dashQuestionRecord("s-lone", fmt.Sprintf("t%02d", i), "main", fmt.Sprintf("q%02d", i), dashNow.Add(-time.Duration(i+1)*time.Minute)))
	}
	repo := dashCollect(t, root)
	if len(repo.LoneWaits) != dashboardLoneWaitLimit {
		t.Fatalf("loneWaits = %d, want %d", len(repo.LoneWaits), dashboardLoneWaitLimit)
	}
	if want := []string{"3 older open waits not shown"}; !reflect.DeepEqual(repo.Warnings, want) {
		t.Errorf("warnings = %q, want %q", repo.Warnings, want)
	}
}

// TestDashboardSnapshot_LoneWaitsEmpty checks that a repo with no records has
// loneWaits [], never null.
func TestDashboardSnapshot_LoneWaitsEmpty(t *testing.T) {
	root := dashRoot(t)
	dashRunningShip(t, root, "s1", dashNow.Add(-time.Minute))
	repo := dashCollect(t, root)
	if repo.LoneWaits == nil || len(repo.LoneWaits) != 0 {
		t.Errorf("loneWaits = %#v, want []", repo.LoneWaits)
	}
	data, err := json.Marshal(repo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"loneWaits":[]`) {
		t.Errorf("repo JSON has no %q: %s", `"loneWaits":[]`, data)
	}
}

// TestDashboardLoneWaits_Mapping checks that each DashboardWait field equals
// the record field, for a question record (with toolUseId) and a permission
// record (toolUseId "").
func TestDashboardLoneWaits_Mapping(t *testing.T) {
	asked := dashFormat(dashNow.Add(-5 * time.Minute))
	recs := []attention.Record{
		{Kind: attention.KindQuestion, SessionID: "s9", ToolUseID: "t1", Branch: "main", Header: "Pick a base", Text: "Which branch?", AskedAt: asked},
		{Kind: attention.KindPermission, SessionID: "s8", Branch: "feat/x", Header: "Permission", Text: "Bash: go test ./...", AskedAt: asked},
	}
	got, _ := dashboardLoneWaits(recs, nil)
	if len(got) != len(recs) {
		t.Fatalf("waits = %d, want %d", len(got), len(recs))
	}
	for _, r := range recs {
		want := DashboardWait{
			Kind: r.Kind, SessionID: r.SessionID, ToolUseID: r.ToolUseID, Branch: r.Branch,
			Header: r.Header, Text: r.Text, AskedAt: r.AskedAt,
		}
		found := false
		for _, w := range got {
			if w == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no wait equals %+v in %+v", want, got)
		}
	}
	for _, w := range got {
		if w.Kind == attention.KindPermission && w.ToolUseID != "" {
			t.Errorf("permission wait toolUseId = %q, want empty", w.ToolUseID)
		}
	}
}

// TestDashboardLoneWaits_OrderAndLimit checks the order (newest askedAt first,
// the later record first on equal askedAt), the taken filter, the skip of an
// unparseable askedAt, the limit of dashboardLoneWaitLimit, and the empty
// non-nil result.
func TestDashboardLoneWaits_OrderAndLimit(t *testing.T) {
	rec := func(text string, min int) attention.Record {
		return dashQuestionRecord("s1", "t-"+text, "main", text, dashNow.Add(-time.Duration(min)*time.Minute))
	}

	t.Run("order and taken", func(t *testing.T) {
		recs := []attention.Record{rec("a", 30), rec("b", 20), rec("c", 20), rec("d", 10), rec("e", 5)}
		recs = append(recs, attention.Record{Kind: attention.KindQuestion, SessionID: "s1", ToolUseID: "t-bad", Text: "bad", AskedAt: "yesterday"})
		waits, older := dashboardLoneWaits(recs, map[int]bool{3: true})
		got := dashLoneTexts(DashboardRepo{LoneWaits: waits})
		want := []string{"e", "c", "b", "a"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("texts = %v, want %v", got, want)
		}
		if older != 0 {
			t.Errorf("older = %d, want 0 under the limit", older)
		}
	})

	t.Run("limit", func(t *testing.T) {
		var recs []attention.Record
		for i := 0; i < dashboardLoneWaitLimit+10; i++ {
			recs = append(recs, rec(fmt.Sprintf("w%02d", i), 200-i)) // later index = newer
		}
		got, older := dashboardLoneWaits(recs, nil)
		if len(got) != dashboardLoneWaitLimit {
			t.Fatalf("waits = %d, want %d", len(got), dashboardLoneWaitLimit)
		}
		if older != 10 {
			t.Errorf("older = %d, want 10", older)
		}
		if got[0].Text != fmt.Sprintf("w%02d", dashboardLoneWaitLimit+9) {
			t.Errorf("first wait = %q, want the newest", got[0].Text)
		}
		if last := got[len(got)-1].Text; last != "w10" {
			t.Errorf("last wait = %q, want %q (the 10 oldest are cut)", last, "w10")
		}
	})

	t.Run("empty is not nil", func(t *testing.T) {
		for _, recs := range [][]attention.Record{nil, {rec("a", 1)}} {
			got, _ := dashboardLoneWaits(recs, map[int]bool{0: true})
			if got == nil || len(got) != 0 {
				t.Errorf("waits = %#v, want []", got)
			}
		}
	})
}

// dashPlanMeta returns a review run plan of three dimensions: security and
// docs in wave 1, perf in wave 2. docs carries stopReason missing.
func dashPlanMeta(shipRunID string) reviewRunMeta {
	return reviewRunMeta{
		Branch: "feat/x", StartedAt: "2026-10-07T08:31:00Z", ShipRunID: shipRunID,
		Waves: [][]string{{"security", "docs"}, {"perf"}},
		Dimensions: []reviewRunMetaDimension{
			{Name: "security", WorkerID: "security", Wave: 1},
			{Name: "docs", WorkerID: "docs", Wave: 1, StopReason: reviewStopMissing},
			{Name: "perf", WorkerID: "perf", Wave: 2},
		},
	}
}

// dashWritePlanRun writes the dashPlanMeta run.meta and a checked-out
// security worker file with one high finding into review ledger folder run.
func dashWritePlanRun(t *testing.T, root, run, shipRunID string, mtime time.Time) {
	t.Helper()
	dashWriteJSON(t, ledgerRunMetaPath(root, run), dashPlanMeta(shipRunID), mtime)
	dashWriteReviewDim(t, root, run, "security", map[string]any{
		"checkinAt": "2026-10-07T08:31:00Z", "checkoutAt": "2026-10-07T08:35:00Z",
		"findings": dashLedgerFindings(t, map[string]any{"severity": "high", "file": "x.go", "line": 4, "rationale": "r"}),
	}, mtime)
}

// TestDashboardSnapshot_ReviewPlanRows checks a standalone review run with a
// plan: one step per planned dimension, a planned dimension with no worker
// file is pending, a stopped one is skipped, the progress total is the
// planned count, and done counts the completed and skipped rows.
func TestDashboardSnapshot_ReviewPlanRows(t *testing.T) {
	root := dashRoot(t)
	dashWritePlanRun(t, root, "review-2026-10-07T08-31-00Z", "", dashNow.Add(-time.Minute))

	p := dashOne(t, root)
	if got, want := dashStepStatuses(p), []string{StepCompleted, StepSkipped, StepPending}; !reflect.DeepEqual(got, want) {
		t.Errorf("step statuses = %v, want %v", got, want)
	}
	wantProgress := DashboardProgress{Done: 2, Total: 3, Current: "perf", Label: "2 of 3 dimensions"}
	if p.Progress != wantProgress {
		t.Errorf("progress = %+v, want %+v", p.Progress, wantProgress)
	}
	if p.Status != PipelineRunning {
		t.Errorf("status = %q, want %q", p.Status, PipelineRunning)
	}
	if len(p.Issues) != 1 || p.Issues[0].Ref != "security" {
		t.Errorf("issues = %+v, want one security finding", p.Issues)
	}
}

// TestDashboardSnapshot_ReviewPlanNested checks a review run with a plan
// nested into its ship: each dimension has its wave and stop reason, and the
// review step detail has the plan totals.
func TestDashboardSnapshot_ReviewPlanNested(t *testing.T) {
	root := dashRoot(t)
	dashWriteState(t, root, dashJoinShipFile, dashJoinShipData(), dashJoinFresh)
	dashWritePlanRun(t, root, dashJoinReview, dashJoinShipID, dashJoinFresh)

	ship := dashOne(t, root)
	d := dashJoinStep(t, ship, "review").Detail
	if d == nil {
		t.Fatal("review detail = nil, want dimensions")
	}
	wantDims := []DashboardDimension{
		{Name: "security", Status: StepCompleted, Findings: 1, Worst: "high", Wave: 1, FindingItems: []DashboardReviewFinding{
			{Text: "r", Severity: "high", File: "x.go", Line: "4"},
		}},
		{Name: "docs", Status: StepSkipped, Wave: 1, Reason: reviewStopMissing, FindingItems: []DashboardReviewFinding{}},
		{Name: "perf", Status: StepPending, Wave: 2, FindingItems: []DashboardReviewFinding{}},
	}
	if !reflect.DeepEqual(d.Dimensions, wantDims) {
		t.Errorf("dimensions = %+v, want %+v", d.Dimensions, wantDims)
	}
	wantPlan := &DashboardReviewPlan{WavesPlanned: 2, WavesRun: 1, DimensionsPlanned: 3, DimensionsRun: 1, NeverStarted: 2}
	if !reflect.DeepEqual(d.ReviewPlan, wantPlan) {
		t.Errorf("reviewPlan = %+v, want %+v", d.ReviewPlan, wantPlan)
	}
}

// TestDashboardSnapshot_ReviewNoPlanHasNoTotals checks that a nested review
// whose run.meta plans no dimension gives dimensions without a wave and no
// reviewPlan totals.
func TestDashboardSnapshot_ReviewNoPlanHasNoTotals(t *testing.T) {
	root := dashRoot(t)
	dashWriteState(t, root, dashJoinShipFile, dashJoinShipData(), dashJoinFresh)
	dashJoinReviewDims(t, root, dashJoinReview)
	dashJoinRunMeta(t, root, dashJoinReview, reviewRunMeta{Branch: "feat/x", StartedAt: "2026-10-07T08:31:00Z", ShipRunID: dashJoinShipID})

	d := dashJoinStep(t, dashOne(t, root), "review").Detail
	if d == nil || d.ReviewPlan != nil {
		t.Fatalf("review detail = %+v, want no reviewPlan", d)
	}
	for _, dim := range d.Dimensions {
		if dim.Wave != 0 || dim.Reason != "" {
			t.Errorf("dimension %+v, want no wave and no reason", dim)
		}
	}
}

// TestDashboardSnapshot_ReviewOnlyRunMetaStall checks the stall rule of a
// review folder: only run.meta written 31 min ago is stalled, only run.meta
// written 1 min ago is running, and an old run.meta with a worker file
// updated 5 min ago is running. It also checks the current step: the first
// pending dimension when no worker runs (security; docs is skipped), and the
// running worker (perf) even though the earlier security dimension is still
// pending.
func TestDashboardSnapshot_ReviewOnlyRunMetaStall(t *testing.T) {
	run := "review-2026-10-07T09-00-00Z"
	cases := []struct {
		name        string
		setup       func(t *testing.T, root string)
		want        string
		wantCurrent string
	}{
		{"only run.meta, 31 min old", func(t *testing.T, root string) {
			dashWriteJSON(t, ledgerRunMetaPath(root, run), dashPlanMeta(""), dashNow.Add(-31*time.Minute))
		}, PipelineStalled, "security"},
		{"only run.meta, 1 min old", func(t *testing.T, root string) {
			dashWriteJSON(t, ledgerRunMetaPath(root, run), dashPlanMeta(""), dashNow.Add(-time.Minute))
		}, PipelineRunning, "security"},
		{"old run.meta, worker file 5 min old", func(t *testing.T, root string) {
			dashWriteJSON(t, ledgerRunMetaPath(root, run), dashPlanMeta(""), dashNow.Add(-31*time.Minute))
			dashWriteReviewDim(t, root, run, "perf", map[string]any{"checkinAt": "2026-10-07T09:50:00Z"}, dashNow.Add(-5*time.Minute))
		}, PipelineRunning, "perf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			tc.setup(t, root)
			p := dashOne(t, root)
			if p.Status != tc.want {
				t.Errorf("status = %q, want %q", p.Status, tc.want)
			}
			if p.Progress.Current != tc.wantCurrent {
				t.Errorf("progress current = %q, want %q", p.Progress.Current, tc.wantCurrent)
			}
			if p.Progress.Total != 3 {
				t.Errorf("progress total = %d, want the planned count 3", p.Progress.Total)
			}
		})
	}
}

// TestDashboardSnapshot_ReviewRunMetaNoDimensionsNoFiles checks that a
// review folder with a run.meta that plans no dimension and no worker file
// gives no pipeline.
func TestDashboardSnapshot_ReviewRunMetaNoDimensionsNoFiles(t *testing.T) {
	root := dashRoot(t)
	dashJoinRunMeta(t, root, dashJoinReview, reviewRunMeta{Branch: "feat/x", StartedAt: "2026-10-07T08:31:00Z"})
	if repo := dashCollect(t, root); len(repo.Pipelines) != 0 {
		t.Errorf("pipelines = %v, want none", dashJoinKinds(repo.Pipelines))
	}
}

// TestDashboardSnapshot_ReviewAllSkippedCompletes checks that a review run
// whose every planned dimension is skipped is completed, and that its
// completedAt is the folder update time when no worker checked out.
func TestDashboardSnapshot_ReviewAllSkippedCompletes(t *testing.T) {
	root := dashRoot(t)
	run := "review-2026-10-07T09-00-00Z"
	mtime := dashNow.Add(-2 * time.Minute)
	dashWriteJSON(t, ledgerRunMetaPath(root, run), reviewRunMeta{
		Waves:      [][]string{{"docs"}},
		Dimensions: []reviewRunMetaDimension{{Name: "docs", WorkerID: "docs", Wave: 1, StopReason: reviewStopStalled}},
	}, mtime)

	p := dashOne(t, root)
	if p.Status != PipelineCompleted {
		t.Fatalf("status = %q, want %q", p.Status, PipelineCompleted)
	}
	if p.CompletedAt == nil || *p.CompletedAt != dashFormat(mtime) {
		t.Errorf("completedAt = %v, want %s", p.CompletedAt, dashFormat(mtime))
	}
}

// TestDashboardReviewPipeline_UnreadableFolder checks that a ledger folder
// path that is not a folder gives no review pipeline.
func TestDashboardReviewPipeline_UnreadableFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-2026-10-07T09-00-00Z")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := dashboardReviewPipeline(path, filepath.Base(path)); ok {
		t.Error("ok = true, want false for a path that is not a folder")
	}
}

// TestDashboardSnapshot_ShipCommitResult checks which ship steps carry a
// detail of kind result: only a completed commit step whose result starts
// with commitNothingPrefix. Every other step, status, or result gives none.
func TestDashboardSnapshot_ShipCommitResult(t *testing.T) {
	const cleanTree = commitNothingPrefix + ": the working tree is clean"
	const waveCommits = commitNothingPrefix + ": execute committed 2 wave commit(s)"

	tests := []struct {
		name   string
		step   map[string]any // the step under test, at index 1
		want   *DashboardStepDetail
		stepAt string // name of the step under test
	}{
		{
			name:   "clean tree result",
			step:   map[string]any{"name": "commit", "status": StepCompleted, "result": cleanTree},
			want:   &DashboardStepDetail{Kind: dashboardKindResult, Result: cleanTree},
			stepAt: "commit",
		},
		{
			name:   "wave commits result",
			step:   map[string]any{"name": "commit", "status": StepCompleted, "result": waveCommits},
			want:   &DashboardStepDetail{Kind: dashboardKindResult, Result: waveCommits},
			stepAt: "commit",
		},
		{
			name:   "committed sha result",
			step:   map[string]any{"name": "commit", "status": StepCompleted, "result": "committed abc1234"},
			stepAt: "commit",
		},
		{
			name:   "no result field",
			step:   map[string]any{"name": "commit", "status": StepCompleted},
			stepAt: "commit",
		},
		{
			name:   "result is not a string",
			step:   map[string]any{"name": "commit", "status": StepCompleted, "result": 7},
			stepAt: "commit",
		},
		{
			name:   "prefix not at the start",
			step:   map[string]any{"name": "commit", "status": StepCompleted, "result": "skip: " + cleanTree},
			stepAt: "commit",
		},
		{
			name:   "commit step still in progress",
			step:   map[string]any{"name": "commit", "status": StepInProgress, "result": cleanTree},
			stepAt: "commit",
		},
		{
			name:   "commit step skipped",
			step:   map[string]any{"name": "commit", "status": StepSkipped, "result": cleanTree},
			stepAt: "commit",
		},
		{
			name:   "other step with the same result",
			step:   map[string]any{"name": "pr", "status": StepCompleted, "result": cleanTree},
			stepAt: "pr",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"steps": []any{
					map[string]any{"name": "execute", "status": StepCompleted, "result": cleanTree},
					tc.step,
					map[string]any{"name": "review", "status": StepPending},
				},
			}, dashNow.Add(-time.Minute))

			p := dashOne(t, root)
			if len(p.Steps) != 3 {
				t.Fatalf("steps = %d, want 3", len(p.Steps))
			}
			if p.Steps[1].Name != tc.stepAt {
				t.Fatalf("step 1 = %q, want %q", p.Steps[1].Name, tc.stepAt)
			}
			if !reflect.DeepEqual(p.Steps[1].Detail, tc.want) {
				t.Errorf("detail = %+v, want %+v", p.Steps[1].Detail, tc.want)
			}
			if p.Steps[0].Detail != nil || p.Steps[2].Detail != nil {
				t.Errorf("other steps carry a detail: execute=%+v review=%+v", p.Steps[0].Detail, p.Steps[2].Detail)
			}
		})
	}
}

// dashStepJSON marshals one step the way the snapshot goes on the wire.
func dashStepJSON(t *testing.T, s DashboardStep) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDashboardStepTimes_Ship(t *testing.T) {
	const started = "2026-10-07T09:00:00Z"
	const completed = "2026-10-07T09:05:30.250Z"

	tests := []struct {
		name          string
		step          map[string]any
		wantStarted   string
		wantCompleted string
	}{
		{
			name:          "both times",
			step:          map[string]any{"name": "execute", "status": StepCompleted, "startedAt": started, "completedAt": completed},
			wantStarted:   started,
			wantCompleted: completed,
		},
		{
			name:        "running step has startedAt only",
			step:        map[string]any{"name": "execute", "status": StepInProgress, "startedAt": started},
			wantStarted: started,
		},
		{
			name: "skipped step with no times",
			step: map[string]any{"name": "execute", "status": StepSkipped},
		},
		{
			name: "empty strings",
			step: map[string]any{"name": "execute", "status": StepCompleted, "startedAt": "", "completedAt": ""},
		},
		{
			name:        "bad completedAt is dropped",
			step:        map[string]any{"name": "execute", "status": StepCompleted, "startedAt": started, "completedAt": "yesterday"},
			wantStarted: started,
		},
		{
			name:          "bad startedAt is dropped",
			step:          map[string]any{"name": "execute", "status": StepCompleted, "startedAt": "2026-10-07 09:00:00", "completedAt": completed},
			wantCompleted: completed,
		},
		{
			name: "time that is not a string",
			step: map[string]any{"name": "execute", "status": StepCompleted, "startedAt": 1791363600, "completedAt": true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, "ship-feat-x-20261007T090000Z.json", map[string]any{
				"branch": "feat/x",
				"steps":  []any{tc.step},
			}, dashNow.Add(-time.Minute))

			p := dashOne(t, root)
			if len(p.Steps) != 1 {
				t.Fatalf("steps = %d, want 1", len(p.Steps))
			}
			got := p.Steps[0]
			if got.StartedAt != tc.wantStarted || got.CompletedAt != tc.wantCompleted {
				t.Errorf("times = (%q, %q), want (%q, %q)", got.StartedAt, got.CompletedAt, tc.wantStarted, tc.wantCompleted)
			}
			assertStepTimeKeys(t, got, tc.wantStarted != "", tc.wantCompleted != "")
		})
	}
}

func TestDashboardStepTimes_Execute(t *testing.T) {
	const started = "2026-10-07T09:00:00Z"
	const completed = "2026-10-07T09:20:00Z"

	root := dashRoot(t)
	dashWriteState(t, root, "execute-feat-x-20261007T090000Z.json", map[string]any{
		"branch": "feat/x",
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "startedAt": started, "completedAt": completed},
			map[string]any{"number": 2, "status": "in_progress", "startedAt": completed},
			map[string]any{"number": 3, "status": "failed", "startedAt": started, "completedAt": "not a time"},
			map[string]any{"number": 4, "status": "pending"},
		},
		"plannedWaves": dashPlannedWaves([2]any{1.0, []any{"1"}}, [2]any{2.0, []any{"2"}}, [2]any{3.0, []any{"3"}}, [2]any{4.0, []any{"4"}}, [2]any{5.0, []any{"5"}}),
	}, dashNow.Add(-time.Minute))

	p := dashOne(t, root)
	if got, want := dashStepNames(p), []string{"wave 1", "wave 2", "wave 3", "wave 4", "wave 5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("step names = %v, want %v", got, want)
	}
	want := []struct{ started, completed string }{
		{started, completed}, // completed wave: both keys
		{completed, ""},      // running wave: startedAt only
		{started, ""},        // bad completedAt is dropped
		{"", ""},             // waves entry with status pending and no times
		{"", ""},             // planned wave with no waves entry: pending step
	}
	for i, w := range want {
		s := p.Steps[i]
		if s.StartedAt != w.started || s.CompletedAt != w.completed {
			t.Errorf("%s times = (%q, %q), want (%q, %q)", s.Name, s.StartedAt, s.CompletedAt, w.started, w.completed)
		}
		assertStepTimeKeys(t, s, w.started != "", w.completed != "")
	}
}

// assertStepTimeKeys checks the JSON text of s: a key is present only when
// wantStarted or wantCompleted is true, and never as null.
func assertStepTimeKeys(t *testing.T, s DashboardStep, wantStarted, wantCompleted bool) {
	t.Helper()
	js := dashStepJSON(t, s)
	if has := strings.Contains(js, `"startedAt"`); has != wantStarted {
		t.Errorf("%s: startedAt key present = %v, want %v in %s", s.Name, has, wantStarted, js)
	}
	if has := strings.Contains(js, `"completedAt"`); has != wantCompleted {
		t.Errorf("%s: completedAt key present = %v, want %v in %s", s.Name, has, wantCompleted, js)
	}
	if strings.Contains(js, "null") {
		t.Errorf("%s: JSON carries null: %s", s.Name, js)
	}
}

func TestDashboardStepTimes_StepTime(t *testing.T) {
	tests := []struct{ in, want string }{
		{"2026-10-07T09:00:00Z", "2026-10-07T09:00:00Z"},
		{"2026-10-07T09:00:00.123456789+02:00", "2026-10-07T09:00:00.123456789+02:00"},
		{"", ""},
		{"yesterday", ""},
		{"2026-10-07", ""},
		{" 2026-10-07T09:00:00Z", ""},
	}
	for _, tc := range tests {
		if got := dashboardStepTime(tc.in); got != tc.want {
			t.Errorf("dashboardStepTime(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestDashboardSnapshot_T3ThreadID checks that the thread id of a run state
// reaches the full and the slim snapshot, and that a state without the key
// gives no t3ThreadId key in the JSON.
func TestDashboardSnapshot_T3ThreadID(t *testing.T) {
	cases := []struct {
		name string
		file string
		data map[string]any
	}{
		{"ship", "ship-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "steps": dashSteps(StepCompleted, StepInProgress),
		}},
		{"execute", "execute-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "waves": []any{map[string]any{"number": 1, "status": "in_progress"}},
		}},
		{"plan", "plan-feat-x-20261007T090000Z.json", map[string]any{
			"branch": "feat/x", "phase": "explore",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/with key", func(t *testing.T) {
			root := dashRoot(t)
			data := map[string]any{"t3ThreadId": "t-1"}
			for k, v := range tc.data {
				data[k] = v
			}
			dashWriteState(t, root, tc.file, data, dashNow.Add(-time.Minute))
			snap := CollectDashboardSnapshot([]string{root}, dashNow, "test")
			for label, s := range map[string]DashboardSnapshot{"full": snap, "slim": SlimDashboardSnapshot(snap)} {
				if len(s.Repos) != 1 || len(s.Repos[0].Pipelines) != 1 {
					t.Fatalf("%s: want 1 repo with 1 pipeline, got %+v", label, s.Repos)
				}
				if got := s.Repos[0].Pipelines[0].T3ThreadID; got != "t-1" {
					t.Errorf("%s: T3ThreadID = %q, want %q", label, got, "t-1")
				}
				b, err := json.Marshal(s.Repos[0].Pipelines[0])
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), `"t3ThreadId":"t-1"`) {
					t.Errorf("%s: JSON lacks t3ThreadId: %s", label, b)
				}
			}
		})
		t.Run(tc.name+"/without key", func(t *testing.T) {
			root := dashRoot(t)
			dashWriteState(t, root, tc.file, tc.data, dashNow.Add(-time.Minute))
			p := dashOne(t, root)
			if p.T3ThreadID != "" {
				t.Errorf("T3ThreadID = %q, want empty", p.T3ThreadID)
			}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "t3ThreadId") {
				t.Errorf("JSON has a t3ThreadId key: %s", b)
			}
		})
	}
}

// dashItemSnapshot collects root at now and returns its repo.
func dashItemSnapshot(t *testing.T, root string, now time.Time) DashboardRepo {
	t.Helper()
	snap := CollectDashboardSnapshot([]string{root}, now, "test")
	if len(snap.Repos) != 1 {
		t.Fatalf("repos = %d, want 1", len(snap.Repos))
	}
	return snap.Repos[0]
}

// TestDashboardSnapshot_InGitAfterCommit checks that a commit of an item file
// shows in the next snapshot, with no change of an item file.
func TestDashboardSnapshot_InGitAfterCommit(t *testing.T) {
	const (
		deferredID = "20261007T080000Z-aaaaaa"
		repeatID   = "20261007T080100Z-bbbbbb"
		learningID = "20261007T080200Z-cccccc"
	)
	root := dashItemRoot(t)
	dashWriteItem(t, root, items.Item{ID: deferredID})
	dashWriteItem(t, root, items.Item{ID: repeatID, Parent: deferredID})
	dashWriteItem(t, root, items.Item{ID: learningID, Kind: items.KindLearning})

	// Each collect is after the end of itemsInHeadTTL of the one before it.
	collect := func(n int) (deferred, learning bool) {
		t.Helper()
		repo := dashItemSnapshot(t, root, dashNow.Add(time.Duration(n)*itemsInHeadTTL))
		if len(repo.Deferred) != 1 || len(repo.Learnings) != 1 || len(repo.Warnings) != 0 {
			t.Fatalf("collect %d = %+v %+v, warnings %q; want 1 of each and no warning", n, repo.Deferred, repo.Learnings, repo.Warnings)
		}
		return repo.Deferred[0].InGit, repo.Learnings[0].InGit
	}

	if d, l := collect(0); d || l {
		t.Errorf("before a commit: inGit = %v, %v; want false, false", d, l)
	}
	runGit(t, root, "add", itemsRelDir+"/"+deferredID+".md", itemsRelDir+"/"+learningID+".md")
	runGit(t, root, "commit", "-m", "add two items")
	if d, l := collect(1); d || !l {
		t.Errorf("with a repeat that git does not hold: inGit = %v, %v; want false, true", d, l)
	}
	runGit(t, root, "add", itemsRelDir)
	runGit(t, root, "commit", "-m", "add the repeat")
	if d, l := collect(2); !d || !l {
		t.Errorf("with each file in git: inGit = %v, %v; want true, true", d, l)
	}
}

// TestDashboardSnapshot_LearningsHaveNoWindowAndWaitsDo checks that an old
// learning shows, and that the wait of a session still ends after 24 hours.
func TestDashboardSnapshot_LearningsHaveNoWindowAndWaitsDo(t *testing.T) {
	root := dashItemRoot(t)
	dashWriteItem(t, root, items.Item{ID: "20250101T080000Z-aaaaaa", Kind: items.KindLearning, Created: "2025-01-01T08:00:00Z"})
	dashWriteAttention(t, root, dashQuestionRecord("s1", "tu1", "feat/x", "new question", dashNow.Add(-23*time.Hour)))
	dashWriteAttention(t, root, dashQuestionRecord("s2", "tu2", "feat/x", "old question", dashNow.Add(-25*time.Hour)))

	repo := dashCollect(t, root)
	if len(repo.Learnings) != 1 || repo.Learnings[0].Date != "2025-01-01" {
		t.Errorf("learnings = %+v, want the one of 2025-01-01", repo.Learnings)
	}
	if len(repo.LoneWaits) != 1 || repo.LoneWaits[0].Text != "new question" {
		t.Errorf("lone waits = %+v, want only the new question", repo.LoneWaits)
	}
}
