package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ---------------------------------------------------------------------------
// report action
// ---------------------------------------------------------------------------

func TestExecState_Report_Disabled(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), `[automation.report]
enabled = false
`)
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ReportSkippedOut)
	if !ok {
		t.Fatalf("expected ReportSkippedOut, got %T", result)
	}
	if !out.Skipped {
		t.Error("expected Skipped=true")
	}
}

func TestExecState_Report_DisabledSkipsBeforeStateLookup(t *testing.T) {
	// No execute state exists for this branch at all — report must still
	// return {skipped:true} rather than a "no state file found" error, since
	// disabled reporting is checked before the state file is loaded.
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), `[automation.report]
enabled = false
`)
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/does-not-exist",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ReportSkippedOut)
	if !ok || !out.Skipped {
		t.Fatalf("expected ReportSkippedOut{Skipped:true}, got %#v (err=%v)", result, err)
	}
}

func TestExecState_Report_DefaultsToMDWhenNoConfig(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":     "feat/report",
		"planPath":   "/plans/x.md",
		"startedAt":  "2025-06-15T10:00:00Z",
		"totalTasks": 0,
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ExecutionReportOut)
	if !ok {
		t.Fatalf("expected ExecutionReportOut, got %T", result)
	}
	if out.Format != "md" {
		t.Errorf("expected default format md, got %q", out.Format)
	}
	if out.Branch != "feat/report" {
		t.Errorf("expected branch feat/report, got %q", out.Branch)
	}
	if out.PlanPath != "/plans/x.md" {
		t.Errorf("expected planPath /plans/x.md, got %q", out.PlanPath)
	}
	if out.StartedAt != "2025-06-15T10:00:00Z" {
		t.Errorf("expected startedAt echoed, got %q", out.StartedAt)
	}
	// testNow is 2025-06-15T12:00:00Z, startedAt is 10:00:00Z -> 2h duration.
	if out.Duration == "" {
		t.Error("expected non-empty duration")
	}
	if out.RunID == "" {
		t.Error("expected non-empty runId derived from startedAt")
	}
}

func TestExecState_Report_JSONFormatFromConfig(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), `[automation.report]
format = "json"
`)
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ExecutionReportOut)
	if !ok {
		t.Fatalf("expected ExecutionReportOut, got %T", result)
	}
	if out.Format != "json" {
		t.Errorf("expected format json, got %q", out.Format)
	}
}

func TestExecState_Report_WavesTasksAndAggregates(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":     "feat/report",
		"startedAt":  "2025-06-15T09:00:00Z",
		"totalTasks": 3,
		"waves": []any{
			map[string]any{
				"number":       float64(1),
				"status":       "completed",
				"startedAt":    "2025-06-15T09:00:00Z",
				"completedAt":  "2025-06-15T09:30:00Z",
				"committedSha": "abc123",
				"tasks": []any{
					map[string]any{
						"id":           "1",
						"name":         "Task One",
						"status":       "completed",
						"complexity":   "Standard",
						"risk":         "Low",
						"filesChanged": []any{"a.go", "b.go"},
					},
					map[string]any{
						"id":     "2",
						"name":   "Task Two",
						"status": "failed",
					},
				},
			},
			map[string]any{
				"number":      float64(2),
				"status":      "completed",
				"startedAt":   "2025-06-15T09:30:00Z",
				"completedAt": "2025-06-15T09:45:00Z",
				"tasks": []any{
					map[string]any{
						"id":     "3",
						"name":   "Task Three",
						"status": "skipped-dependency",
					},
				},
			},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.TotalTasks != 3 {
		t.Errorf("expected totalTasks=3, got %d", out.TotalTasks)
	}
	if out.CompletedTasks != 1 {
		t.Errorf("expected completedTasks=1, got %d", out.CompletedTasks)
	}
	if out.FailedTasks != 1 {
		t.Errorf("expected failedTasks=1, got %d", out.FailedTasks)
	}
	if out.SkippedTasks != 1 {
		t.Errorf("expected skippedTasks=1, got %d", out.SkippedTasks)
	}
	if len(out.Waves) != 2 {
		t.Fatalf("expected 2 waves, got %d", len(out.Waves))
	}

	w1 := out.Waves[0]
	if w1.Number != 1 || w1.Status != "completed" || w1.CommittedSHA != "abc123" {
		t.Errorf("unexpected wave 1: %+v", w1)
	}
	if w1.Duration == "" {
		t.Error("expected wave 1 duration to be computed")
	}
	if len(w1.Tasks) != 2 {
		t.Fatalf("expected 2 tasks in wave 1, got %d", len(w1.Tasks))
	}
	t1 := w1.Tasks[0]
	if t1.ID != "1" || t1.Name != "Task One" || t1.Status != "completed" || t1.Complexity != "Standard" || t1.Risk != "Low" {
		t.Errorf("unexpected task 1: %+v", t1)
	}
	if t1.Files != "a.go, b.go" {
		t.Errorf("expected files 'a.go, b.go', got %q", t1.Files)
	}
}

func TestExecState_Report_IssueBuckets(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"issues": []any{
			map[string]any{"category": "drift", "severity": "error", "summary": "drift error"},
			map[string]any{"category": "drift", "severity": "warning", "summary": "drift warning"},
			map[string]any{"category": "drift", "severity": "info", "summary": "drift info"},
			map[string]any{"category": "wave-fail", "severity": "error", "summary": "wave failed"},
			map[string]any{"category": "task-fail", "severity": "error", "summary": "task failed"},
			map[string]any{"category": "done-with-concerns", "severity": "warning", "summary": "concern"},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if len(out.Drifts) != 3 {
		t.Errorf("expected 3 drift issues (all severities), got %d: %+v", len(out.Drifts), out.Drifts)
	}
	if len(out.Errors) != 2 {
		t.Errorf("expected 2 error issues (wave-fail, task-fail), got %d: %+v", len(out.Errors), out.Errors)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("expected 0 bare warnings (done-with-concerns is bucketed separately), got %d: %+v", len(out.Warnings), out.Warnings)
	}
	if len(out.Concerns) != 1 {
		t.Errorf("expected 1 concern issue, got %d: %+v", len(out.Concerns), out.Concerns)
	}
}

func TestExecState_Report_DecisionsAndFollowUps(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"context": map[string]any{
			"decisionsFromPriorWaves": []any{"decision A", "decision B"},
		},
		"pendingIssueDrafts": []any{
			map[string]any{"title": "draft 1", "body": "body 1"},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if len(out.Decisions) != 2 || out.Decisions[0] != "decision A" || out.Decisions[1] != "decision B" {
		t.Errorf("unexpected decisions: %v", out.Decisions)
	}
	if len(out.PendingIssueDrafts) != 1 {
		t.Errorf("expected 1 pending issue draft, got %d", len(out.PendingIssueDrafts))
	}
	if out.DeferredFindings != nil {
		t.Errorf("expected nil deferredFindings (not stamped on execute state), got %v", out.DeferredFindings)
	}
}

func TestExecState_Report_StepTimings(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	createShipState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"steps": []any{
			map[string]any{
				"name":        "execute",
				"status":      "completed",
				"startedAt":   "2025-06-15T09:00:00Z",
				"completedAt": "2025-06-15T09:30:00Z",
			},
			map[string]any{
				"name":        "await-remote-review",
				"status":      "completed",
				"startedAt":   "2025-06-15T10:00:00Z",
				"completedAt": "2025-06-15T10:05:00Z",
			},
			map[string]any{
				"name":   "pr",
				"status": "pending",
			},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if len(out.StepTimings) != 3 {
		t.Fatalf("expected 3 step timings, got %d: %+v", len(out.StepTimings), out.StepTimings)
	}

	execStep := out.StepTimings[0]
	if execStep.Name != "execute" || execStep.Status != "completed" {
		t.Errorf("unexpected execute step: %+v", execStep)
	}
	if execStep.Duration != "30m 00s" {
		t.Errorf("expected execute step duration '30m 00s', got %q", execStep.Duration)
	}
	if execStep.HumanWait {
		t.Error("expected execute step HumanWait=false")
	}

	reviewStep := out.StepTimings[1]
	if !reviewStep.HumanWait {
		t.Error("expected await-remote-review step HumanWait=true")
	}
	if reviewStep.Duration != "5m 00s" {
		t.Errorf("expected await-remote-review duration '5m 00s', got %q", reviewStep.Duration)
	}

	prStep := out.StepTimings[2]
	if prStep.StartedAt != "" || prStep.Duration != "" {
		t.Errorf("expected pending pr step to have no startedAt/duration, got %+v", prStep)
	}
}

func TestExecState_Report_CLIEvidence_FiltersByBranchAndShipStartedAt(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	// Ship state's startedAt predates the execute state's startedAt — since
	// must come from shipSt.Data["startedAt"], not out.StartedAt, so the
	// earlier entry below (08:30) is included.
	createShipState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T08:00:00Z",
	})

	if err := appendCLIEvidence(root, CLIEvidenceEntry{
		Timestamp: "2025-06-15T07:00:00Z", // before since — excluded
		Pipeline:  "ship",
		Branch:    "feat/report",
		Command:   "too-early",
	}); err != nil {
		t.Fatalf("appendCLIEvidence failed: %v", err)
	}
	if err := appendCLIEvidence(root, CLIEvidenceEntry{
		Timestamp: "2025-06-15T08:30:00Z", // after ship startedAt — included
		Pipeline:  "ship",
		Branch:    "feat/report",
		Command:   "in-window",
	}); err != nil {
		t.Fatalf("appendCLIEvidence failed: %v", err)
	}
	if err := appendCLIEvidence(root, CLIEvidenceEntry{
		Timestamp: "2025-06-15T08:30:00Z",
		Pipeline:  "ship",
		Branch:    "other-branch", // different branch — excluded
		Command:   "wrong-branch",
	}); err != nil {
		t.Fatalf("appendCLIEvidence failed: %v", err)
	}
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if len(out.CLIEvidence) != 1 {
		t.Fatalf("expected 1 CLI evidence entry, got %d: %+v", len(out.CLIEvidence), out.CLIEvidence)
	}
	if out.CLIEvidence[0].Command != "in-window" {
		t.Errorf("expected 'in-window' entry, got %q", out.CLIEvidence[0].Command)
	}
}

func TestExecState_Report_CLIEvidenceAndStepTimings_EmptyWhenNoShipState(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.CLIEvidence == nil || len(out.CLIEvidence) != 0 {
		t.Errorf("expected empty non-nil CLIEvidence, got %#v", out.CLIEvidence)
	}
	if out.StepTimings == nil || len(out.StepTimings) != 0 {
		t.Errorf("expected empty non-nil StepTimings, got %#v", out.StepTimings)
	}
}

func TestExecState_Report_GuardrailHits_ExtractedFromGuardrailDecisions(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"guardrailDecisions": []any{
			map[string]any{"decideType": "guardrail", "id": "no-real-fs-git-in-tests", "decision": "override"},
			map[string]any{"decideType": "guardrail", "id": "handler-data-contracts", "decision": "harden"},
			map[string]any{"decideType": "other", "id": "ignored-non-guardrail-type"},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	want := []string{"no-real-fs-git-in-tests", "handler-data-contracts"}
	if len(out.GuardrailHits) != len(want) {
		t.Fatalf("expected %d guardrail hits, got %d: %+v", len(want), len(out.GuardrailHits), out.GuardrailHits)
	}
	for i, id := range want {
		if out.GuardrailHits[i] != id {
			t.Errorf("guardrailHits[%d] = %q, want %q", i, out.GuardrailHits[i], id)
		}
	}
}

func TestExecState_Report_GuardrailHits_EmptyWhenNoDecisions(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.GuardrailHits == nil || len(out.GuardrailHits) != 0 {
		t.Errorf("expected empty non-nil GuardrailHits, got %#v", out.GuardrailHits)
	}
}

// reportLearning creates one failure log item for the run under root. A key
// that an open item holds already makes a repeat of that item.
func reportLearning(t *testing.T, root string, at time.Time, key, run, body string) items.Created {
	t.Helper()
	out, err := items.Create(root, items.Item{
		Kind: items.KindLearning, Key: key, Run: run, Body: body,
	}, at)
	if err != nil {
		t.Fatalf("create learning %q: %v", key, err)
	}
	return out
}

func TestExecState_Report_LinkedLearnings_CountsItemsOfTheRun(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	// startedAt "2025-06-15T09:00:00Z" derives runId "20250615T090000"
	// (execDeriveRunID strips non-digit/non-T characters).
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	const run = "20250615T090000"
	at := time.Date(2025, 6, 15, 9, 0, 0, 0, time.UTC)
	reportLearning(t, root, at, "## entry one", run, "## entry one")
	reportLearning(t, root, at.Add(1*time.Second), "## entry from a different run", "some-other-run", "## entry from a different run")
	reportLearning(t, root, at.Add(2*time.Second), "## entry two", run, "## entry two")
	// A deferred item with the run id is not a failure log entry.
	if _, err := items.Create(root, items.Item{
		Kind: items.KindDeferred, Key: "d1", Run: run, Body: "deferred",
	}, at.Add(3*time.Second)); err != nil {
		t.Fatalf("create deferred item: %v", err)
	}
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.LinkedLearnings != 2 {
		t.Errorf("expected LinkedLearnings=2, got %d", out.LinkedLearnings)
	}
}

// TestExecState_Report_LinkedLearnings_CountsEachGroupOnce pins the table of
// the contract: a group counts one time when one of its files has the run id.
func TestExecState_Report_LinkedLearnings_CountsEachGroupOnce(t *testing.T) {
	const run = "20250615T090000"
	at := time.Date(2025, 6, 15, 9, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, root string)
		want  int
	}{
		{"root item of the run", func(t *testing.T, root string) {
			reportLearning(t, root, at, "## k", run, "line one")
		}, 1},
		{"root item of another run, repeat of the run", func(t *testing.T, root string) {
			reportLearning(t, root, at, "## k", "other", "line one")
			if out := reportLearning(t, root, at.Add(time.Second), "## k", run, "line two"); out.Item.Parent == "" {
				t.Fatalf("second item has no parent, want a repeat: %+v", out.Item)
			}
		}, 1},
		{"root item and repeat of the run", func(t *testing.T, root string) {
			reportLearning(t, root, at, "## k", run, "line one")
			if out := reportLearning(t, root, at.Add(time.Second), "## k", run, "line two"); out.Item.Parent == "" {
				t.Fatalf("second item has no parent, want a repeat: %+v", out.Item)
			}
		}, 1},
		{"no file of the run", func(t *testing.T, root string) {
			reportLearning(t, root, at, "## k", "other", "line one")
		}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
			createExecState(t, root, "feat/report", map[string]any{
				"branch":    "feat/report",
				"startedAt": "2025-06-15T09:00:00Z",
			})
			tt.setup(t, root)

			result, err := executeState(root, root, ExecuteStateIn{Action: "report", Branch: "feat/report"}, fixedClock(testNow))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := result.(ExecutionReportOut).LinkedLearnings; got != tt.want {
				t.Errorf("LinkedLearnings = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestExecState_Report_LinkedLearnings_CountsTheActiveWorktree pins that the
// count reads the items of workDir, not the items of the main worktree.
func TestExecState_Report_LinkedLearnings_CountsTheActiveWorktree(t *testing.T) {
	root := t.TempDir()
	workDir := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	const run = "20250615T090000"
	at := time.Date(2025, 6, 15, 9, 0, 0, 0, time.UTC)
	reportLearning(t, root, at, "## main only", run, "## main only")
	reportLearning(t, workDir, at, "## linked one", run, "## linked one")
	reportLearning(t, workDir, at.Add(time.Second), "## linked two", run, "## linked two")

	result, err := executeState(root, workDir, ExecuteStateIn{Action: "report", Branch: "feat/report"}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := result.(ExecutionReportOut).LinkedLearnings; got != 2 {
		t.Errorf("LinkedLearnings = %d, want 2 (the items of the linked worktree)", got)
	}
}

func TestExecState_Report_LinkedLearnings_ZeroWhenNoItems(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.LinkedLearnings != 0 {
		t.Errorf("expected LinkedLearnings=0 when the item directory is missing, got %d", out.LinkedLearnings)
	}
}

func TestExecState_Report_UnknownBranch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/does-not-exist",
	}, clock)
	if err == nil {
		t.Fatal("expected error for missing state file")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Fatalf("expected DataError, got %T: %v", err, err)
	}
}

func TestExecState_Report_ReadOnly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"waves":  []any{},
	})
	clock := fixedClock(testNow)

	stPath := findExecStatePath(t, root, "feat/report")
	before, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatalf("read state file before call: %v", err)
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	after, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatalf("read state file after call: %v", err)
	}
	if string(before) != string(after) {
		t.Error("report action must not mutate the state file on disk")
	}
}

// findExecStatePath locates the on-disk execute state file for a branch,
// for byte-for-byte before/after comparison in TestExecState_Report_ReadOnly.
func findExecStatePath(t *testing.T, root, branch string) string {
	t.Helper()
	dir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read execution dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if filepath := e.Name(); len(filepath) > 0 {
			return dirJoin(dir, filepath)
		}
	}
	t.Fatalf("no execute state file found under %s", dir)
	return ""
}

func dirJoin(dir, name string) string {
	return filepath.Join(dir, name)
}

// ---------------------------------------------------------------------------
// H2: JSON marshal assertions — verify omitempty removal
// ---------------------------------------------------------------------------

func TestExecState_Report_MarshalIncludesEmptyFields(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	s := string(b)

	for _, field := range []string{`"cliEvidence":[]`, `"stepTimings":[]`, `"guardrailHits":[]`, `"linkedLearnings":0`} {
		if !strings.Contains(s, field) {
			t.Errorf("expected JSON to contain %s, got:\n%s", field, s)
		}
	}
}

// ---------------------------------------------------------------------------
// M3: run ID collision test — the run id is compared in full
// ---------------------------------------------------------------------------

func TestExecState_Report_LinkedLearnings_NoPrefixCollision(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	// RunID derived: "20250615T090000"
	// An item with a runID that has the target runID as a PREFIX must not match.
	at := time.Date(2025, 6, 15, 9, 0, 0, 0, time.UTC)
	reportLearning(t, root, at, "## entry with longer runID (prefix collision)", "20250615T090000X", "x")
	reportLearning(t, root, at.Add(time.Second), "## entry with exact runID", "20250615T090000", "y")
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.LinkedLearnings != 1 {
		t.Errorf("expected LinkedLearnings=1 (only exact match), got %d", out.LinkedLearnings)
	}
}

// ---------------------------------------------------------------------------
// M7a: malformed step timing entry — must not panic
// ---------------------------------------------------------------------------

func TestExecState_Report_StepTimings_MalformedEntrySkipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	createShipState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"steps": []any{
			"not-a-map",
			map[string]any{
				"name":        "execute",
				"status":      "completed",
				"startedAt":   "2025-06-15T09:00:00Z",
				"completedAt": "2025-06-15T09:05:00Z",
			},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	// Should extract the valid entry, skip the malformed one
	if len(out.StepTimings) != 1 {
		t.Errorf("expected 1 step timing (malformed entry skipped), got %d: %+v", len(out.StepTimings), out.StepTimings)
	}
}

// ---------------------------------------------------------------------------
// M7b: malformed guardrail entry — must not panic
// ---------------------------------------------------------------------------

func TestExecState_Report_GuardrailHits_MalformedEntrySkipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"guardrailDecisions": []any{
			"not-a-map",
			42,
			map[string]any{"decideType": "guardrail", "id": "valid-hit", "decision": "override"},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if len(out.GuardrailHits) != 1 || out.GuardrailHits[0] != "valid-hit" {
		t.Errorf("expected [\"valid-hit\"], got %+v", out.GuardrailHits)
	}
}

// ---------------------------------------------------------------------------
// M5: CLI evidence read error surfaced as warning
// ---------------------------------------------------------------------------

func TestExecState_Report_CLIEvidenceReadError_Warning(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	// Create a directory at the evidence file path — os.ReadFile on a
	// directory returns an error that is not IsNotExist.
	evidencePath := filepath.Join(root, paths.DataDir, "evidence", "cli-executions.jsonl")
	if err := os.MkdirAll(evidencePath, 0o755); err != nil {
		t.Fatalf("mkdir at evidence path: %v", err)
	}
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.CLIEvidence == nil || len(out.CLIEvidence) != 0 {
		t.Errorf("expected empty non-nil CLIEvidence on read error, got %#v", out.CLIEvidence)
	}
	found := false
	for _, w := range out.Warnings {
		if strings.Contains(w.Summary, "CLI evidence read failed") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected a warning about CLI evidence read failure, got warnings: %+v", out.Warnings)
	}
}

// ---------------------------------------------------------------------------
// M6: learnings count read error surfaced as warning
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// write mode: persisting the report under <root>/.sdlc-v2/reports/
// ---------------------------------------------------------------------------

func TestExecState_Report_WriteJSON_AnchorsToRootNotWorkDir(t *testing.T) {
	root := t.TempDir()
	// workDir simulates a linked worktree's cwd — distinct from root, which
	// simulates the main worktree. The report must land under root.
	workDir := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, workDir, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "json",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ExecutionReportOut)
	if !ok {
		t.Fatalf("expected ExecutionReportOut, got %T", result)
	}
	if !out.Written {
		t.Error("expected written=true")
	}
	wantPath := filepath.Join(root, paths.DataDir, "reports", out.RunID+"-report.json")
	if out.Path != wantPath {
		t.Errorf("expected path %q, got %q", wantPath, out.Path)
	}

	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("expected report file at %s: %v", wantPath, err)
	}
	var persisted ExecutionReportOut
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted report is not valid JSON: %v", err)
	}
	if persisted.Branch != "feat/report" {
		t.Errorf("persisted report branch = %q, want feat/report", persisted.Branch)
	}

	if _, err := os.Stat(filepath.Join(workDir, paths.DataDir, "reports")); !os.IsNotExist(err) {
		t.Errorf("expected no reports dir under workDir %s, stat err=%v", workDir, err)
	}
}

func TestExecState_Report_WriteJSON_DoesNotMutateStateFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
		"waves":  []any{},
	})
	clock := fixedClock(testNow)

	stPath := findExecStatePath(t, root, "feat/report")
	before, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatalf("read state file before call: %v", err)
	}

	if _, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "json",
	}, clock); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	after, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatalf("read state file after call: %v", err)
	}
	if string(before) != string(after) {
		t.Error("report write mode must not mutate the execute state file — only the reports/ file")
	}
}

func TestExecState_Report_WriteMD_PersistsBodyVerbatim(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	clock := fixedClock(testNow)
	body := "# Execution Report\n\nSomething rendered by the skill.\n"

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "md",
		Body:   body,
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ExecutionReportOut)
	if !ok {
		t.Fatalf("expected ExecutionReportOut, got %T", result)
	}
	if !out.Written {
		t.Error("expected written=true")
	}
	if !strings.HasSuffix(out.Path, "-report.md") {
		t.Errorf("expected path to end in -report.md, got %q", out.Path)
	}
	if out.Next == "" {
		t.Error("expected non-empty next guidance")
	}

	data, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatalf("expected report file at %s: %v", out.Path, err)
	}
	if string(data) != body {
		t.Errorf("persisted markdown body = %q, want %q", string(data), body)
	}
}

func TestExecState_Report_WriteMD_MissingBodyFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "md",
	}, clock)
	if err == nil {
		t.Fatal("expected error when write=true, format=md and body is empty")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
}

func TestExecState_Report_WriteWithUnknownFormatFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "yaml",
	}, clock)
	if err == nil {
		t.Fatal("expected error for unknown format")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
}

func TestExecState_Report_WriteDisabled_NoFileWritten(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	writeFile(t, filepath.Join(root, paths.DataDir, "local.toml"), `[automation.report]
enabled = false
`)
	createExecState(t, root, "feat/report", map[string]any{
		"branch": "feat/report",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
		Write:  true,
		Format: "json",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, ok := result.(ReportSkippedOut)
	if !ok {
		t.Fatalf("expected ReportSkippedOut, got %T", result)
	}
	if !out.Skipped {
		t.Error("expected skipped=true")
	}
	if out.Written {
		t.Error("expected written=false when reporting is disabled")
	}
	if _, statErr := os.Stat(filepath.Join(root, paths.DataDir, "reports")); !os.IsNotExist(statErr) {
		t.Errorf("expected no reports dir to be created, stat err=%v", statErr)
	}
}

// TestExecState_Report_LearningsCountNamesSkippedFile pins that a file that the
// count skips is a warning of the report and not a silent lower count.
func TestExecState_Report_LearningsCountNamesSkippedFile(t *testing.T) {
	const bad = "20260101T000000Z-ffffff.md"
	root := t.TempDir()
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	writeFile(t, filepath.Join(items.Dir(root), bad), "no header\n")

	result, err := executeState(root, root, ExecuteStateIn{Action: "report", Branch: "feat/report"}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got []string
	for _, w := range result.(ExecutionReportOut).Warnings {
		if strings.HasPrefix(w.Summary, linkedLearningsSkipped) {
			got = append(got, w.Summary)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], bad) {
		t.Errorf("warnings of the count = %q, want one that names %s", got, bad)
	}
}

func TestExecState_Report_LearningsCountError_Warning(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T09:00:00Z",
	})
	// Create a file at the item directory path — os.ReadDir on a file returns
	// an error that is not IsNotExist, so the count fails.
	writeFile(t, items.Dir(root), "not a directory")
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.LinkedLearnings != 0 {
		t.Errorf("expected LinkedLearnings=0 on read error, got %d", out.LinkedLearnings)
	}
	found := false
	for _, w := range out.Warnings {
		if strings.Contains(w.Summary, "Learnings count failed") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected a warning about learnings count failure, got warnings: %+v", out.Warnings)
	}
}

// ---------------------------------------------------------------------------
// report duration end (KD-11, execReportEnd)
// ---------------------------------------------------------------------------

func TestExecState_Report_Duration_UsesRunCompletedAt(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":         "feat/report",
		"startedAt":      "2025-06-15T10:00:00Z",
		"runCompletedAt": "2025-06-15T10:30:00Z",
	})
	// testNow (12:00:00Z) and any wave completedAt must both be ignored once
	// runCompletedAt is set.
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.Duration != "30m 00s" {
		t.Errorf("expected duration '30m 00s' (start -> runCompletedAt), got %q", out.Duration)
	}
}

func TestExecState_Report_Duration_FallsBackToLatestWaveCompletedAt(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T10:00:00Z",
		"waves": []any{
			map[string]any{
				"number":      float64(1),
				"status":      "completed",
				"startedAt":   "2025-06-15T10:00:00Z",
				"completedAt": "2025-06-15T10:30:00Z",
			},
			map[string]any{
				"number":      float64(2),
				"status":      "completed",
				"startedAt":   "2025-06-15T10:30:00Z",
				"completedAt": "2025-06-15T11:00:00Z",
			},
		},
	})
	// testNow is 12:00:00Z but must be ignored: the latest wave completedAt
	// (11:00:00Z) wins once no runCompletedAt is set.
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	if out.Duration != "1h 00m" {
		t.Errorf("expected duration '1h 00m' (start -> latest wave completedAt), got %q", out.Duration)
	}
}

func TestExecState_Report_Duration_FallsBackToNowWhenNoCompletion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/report", map[string]any{
		"branch":    "feat/report",
		"startedAt": "2025-06-15T10:00:00Z",
		"waves": []any{
			map[string]any{
				"number":    float64(1),
				"status":    "in_progress",
				"startedAt": "2025-06-15T10:00:00Z",
			},
		},
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action: "report",
		Branch: "feat/report",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := result.(ExecutionReportOut)

	// No runCompletedAt and no completed wave: falls back to now
	// (testNow 12:00:00Z), unchanged from the pre-existing behavior.
	if out.Duration != "2h 00m" {
		t.Errorf("expected duration '2h 00m' (start -> now), got %q", out.Duration)
	}
}
