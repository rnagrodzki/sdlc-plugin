package history

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// MemWriter tests — pure unit tests, no filesystem
// ---------------------------------------------------------------------------

func TestMemWriter_AppendRun(t *testing.T) {
	m := &MemWriter{}

	r1 := RunRecord{Timestamp: "2026-01-01T00:00:00Z", Skill: "ship", Branch: "main", Outcome: "success", DurationMs: 1234}
	r2 := RunRecord{Timestamp: "2026-01-02T00:00:00Z", Skill: "execute", Branch: "feat-x", Outcome: "failure", DurationMs: 5678}

	if err := m.AppendRun(r1); err != nil {
		t.Fatalf("AppendRun r1: %v", err)
	}
	if err := m.AppendRun(r2); err != nil {
		t.Fatalf("AppendRun r2: %v", err)
	}

	if len(m.Runs) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(m.Runs))
	}
	if m.Runs[0].Skill != "ship" {
		t.Errorf("expected first run skill=ship, got %q", m.Runs[0].Skill)
	}
	if m.Runs[1].Outcome != "failure" {
		t.Errorf("expected second run outcome=failure, got %q", m.Runs[1].Outcome)
	}
}

func TestOpenDeferred(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Status: "open", Priority: "high"},
		{ID: "d2", Status: "resolved", Priority: "low"},
		{ID: "d3", Status: "open", Priority: "medium"},
		{ID: "d4", Status: "wont-fix", Priority: "low"},
	}

	open := OpenDeferred(issues)
	if len(open) != 2 {
		t.Fatalf("expected 2 open issues, got %d", len(open))
	}
	if open[0].ID != "d1" || open[1].ID != "d3" {
		t.Errorf("unexpected open issue IDs: %q, %q", open[0].ID, open[1].ID)
	}
}

func TestDeferredByPriority(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Status: "open", Priority: "high"},
		{ID: "d2", Status: "open", Priority: "low"},
		{ID: "d3", Status: "resolved", Priority: "high"},
		{ID: "d4", Status: "open", Priority: "high"},
		{ID: "d5", Status: "open", Priority: "medium"},
	}

	groups := DeferredByPriority(issues)
	if len(groups["high"]) != 2 {
		t.Errorf("expected 2 high-priority open issues, got %d", len(groups["high"]))
	}
	if len(groups["medium"]) != 1 {
		t.Errorf("expected 1 medium-priority open issue, got %d", len(groups["medium"]))
	}
	if len(groups["low"]) != 1 {
		t.Errorf("expected 1 low-priority open issue, got %d", len(groups["low"]))
	}
}

func TestFormatDeferredSummary_NoOpen(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Status: "resolved", Priority: "high"},
	}
	summary := FormatDeferredSummary(issues)
	if summary != "" {
		t.Errorf("expected empty summary for no open issues, got %q", summary)
	}
}

func TestFormatDeferredSummary_WithOpen(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Created: "2026-01-01", Source: "plan:pr", Priority: "high", Description: "Fix labels", Status: "open"},
		{ID: "d2", Created: "2026-01-02", Source: "ship:ci", Priority: "low", Description: "Pin actions", Status: "open"},
		{ID: "d3", Created: "2026-01-03", Source: "ship:review", Priority: "high", Description: "Add lint", Status: "resolved"},
	}

	summary := FormatDeferredSummary(issues)
	if summary == "" {
		t.Fatal("expected non-empty summary")
	}

	// Should mention count
	if !contains(summary, "2 deferred issue(s)") {
		t.Errorf("expected summary to contain issue count, got:\n%s", summary)
	}
	// Should have High section before Low
	highIdx := indexOf(summary, "High")
	lowIdx := indexOf(summary, "Low")
	if highIdx < 0 || lowIdx < 0 || highIdx > lowIdx {
		t.Errorf("expected High before Low in summary, got:\n%s", summary)
	}
}

// TestFormatDeferredSummary_MultiLineDescription verifies that a description
// with several lines shows only its first line, so the list item stays on one
// line.
func TestFormatDeferredSummary_MultiLineDescription(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Created: "2026-01-01", Source: "harden-pending", Priority: "high",
			Description: "Pending rule edits: plan\n- edit one\n- edit two", Status: "open"},
	}
	summary := FormatDeferredSummary(issues)
	if !strings.Contains(summary, "- [d1] `Pending rule edits: plan` (source: `harden-pending`)\n") {
		t.Errorf("summary does not show the first line only, got:\n%s", summary)
	}
	if strings.Contains(summary, "edit one") {
		t.Errorf("summary shows later description lines, got:\n%s", summary)
	}
}

// TestFormatDeferredSummary_TextStaysInCodeSpan verifies that the text of an
// item file cannot close its code span.
func TestFormatDeferredSummary_TextStaysInCodeSpan(t *testing.T) {
	for _, tc := range []struct{ title, source, want string }{
		{"plain **bold**", "review", "- [d1] `plain **bold**` (source: `review`)\n"},
		{"run `x` and ``y``", "a`b", "- [d1] ``` run `x` and ``y`` ``` (source: `` a`b ``)\n"},
		{"no source", "", "- [d1] `no source` (source: (none))\n"},
	} {
		summary := FormatDeferredSummary([]DeferredIssue{
			{ID: "d1", Source: tc.source, Priority: "high", Description: tc.title, Status: "open"},
		})
		if !strings.Contains(summary, tc.want) {
			t.Errorf("summary = %q, want it to contain %q", summary, tc.want)
		}
	}
}

// TestDeferredIssueTitle pins the title table: the boundary cases of the
// 80-rune limit, blank first lines, and a multi-byte cut.
func TestDeferredIssueTitle(t *testing.T) {
	r80 := strings.Repeat("a", 80)
	long := "No code reads receivedReview.alwaysFixSeverities: received-review's own Scope section says the rest"
	tests := []struct {
		name string
		desc string
		want string
	}{
		{"80 runes unchanged", r80, r80},
		{"81 runes with spaces cuts at the last space", strings.Repeat("word ", 15) + "abcdefghij", strings.TrimSpace(strings.Repeat("word ", 15)) + "…"},
		{"81 runes no space cuts at 79", strings.Repeat("a", 81), strings.Repeat("a", 79) + "…"},
		{"space at rune 80 keeps 79 runes", strings.Repeat("a", 79) + " tail", strings.Repeat("a", 79) + "…"},
		{"empty", "", "Deferred follow-up d1"},
		{"only blank lines", " \n\t\n  ", "Deferred follow-up d1"},
		{"first non-blank line", "\n  \nsecond\nthird", "second"},
		{"multi-byte runes", strings.Repeat("é", 81), strings.Repeat("é", 79) + "…"},
		{"plan example", long, "No code reads receivedReview.alwaysFixSeverities: received-review's own Scope…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DeferredIssueTitle(DeferredIssue{ID: "d1", Description: tc.desc})
			if got != tc.want {
				t.Errorf("DeferredIssueTitle = %q, want %q", got, tc.want)
			}
			if n := len([]rune(got)); n > DeferredTitleMaxRunes {
				t.Errorf("title has %d runes, limit %d", n, DeferredTitleMaxRunes)
			}
		})
	}
}

// TestFormatDeferredSummary_LongFirstLine verifies the display line uses the
// cut title.
func TestFormatDeferredSummary_LongFirstLine(t *testing.T) {
	issues := []DeferredIssue{
		{ID: "d1", Created: "2026-01-01", Source: "ship:review", Priority: "high",
			Description: strings.Repeat("word ", 130), Status: "open"},
	}
	summary := FormatDeferredSummary(issues)
	want := "- [d1] `" + DeferredIssueTitle(issues[0]) + "` (source: `ship:review`)\n"
	if !strings.Contains(summary, want) {
		t.Errorf("summary = %q, want it to contain %q", summary, want)
	}
	if strings.Contains(summary, strings.Repeat("word ", 20)) {
		t.Errorf("summary holds more than the title:\n%s", summary)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func contains(s, substr string) bool {
	return indexOf(s, substr) >= 0
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// FileWriter tests — filesystem-backed, each test uses t.TempDir()
// ---------------------------------------------------------------------------

func TestFileWriter_AppendRun_ReadRecentRuns(t *testing.T) {
	dir := t.TempDir()
	w := NewFileWriter(dir)

	runs := []RunRecord{
		{Timestamp: "2026-01-01T00:00:00Z", Skill: "ship", Branch: "main", Outcome: "success", DurationMs: 100},
		{Timestamp: "2026-01-02T00:00:00Z", Skill: "execute", Branch: "feat-a", Outcome: "failure", DurationMs: 200},
		{Timestamp: "2026-01-03T00:00:00Z", Skill: "plan", Branch: "feat-b", Outcome: "success", DurationMs: 300},
	}
	for i, r := range runs {
		if err := w.AppendRun(r); err != nil {
			t.Fatalf("AppendRun #%d: %v", i, err)
		}
	}

	// Read last 2 — should return only the two most recent records.
	recent, err := w.ReadRecentRuns(2)
	if err != nil {
		t.Fatalf("ReadRecentRuns: %v", err)
	}
	if len(recent) != 2 {
		t.Fatalf("expected 2 recent runs, got %d", len(recent))
	}
	if recent[0].Skill != "execute" {
		t.Errorf("expected first recent run skill=execute, got %q", recent[0].Skill)
	}
	if recent[1].Skill != "plan" {
		t.Errorf("expected second recent run skill=plan, got %q", recent[1].Skill)
	}

	// Read all 3.
	all, err := w.ReadRecentRuns(10)
	if err != nil {
		t.Fatalf("ReadRecentRuns(10): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 runs total, got %d", len(all))
	}
}

func TestFileWriter_ReadRecentRuns_MissingFile(t *testing.T) {
	dir := t.TempDir()
	w := NewFileWriter(filepath.Join(dir, "nonexistent"))

	runs, err := w.ReadRecentRuns(5)
	if err != nil {
		t.Fatalf("expected nil error for missing file, got %v", err)
	}
	if runs != nil {
		t.Fatalf("expected nil runs for missing file, got %v", runs)
	}
}

// ---------------------------------------------------------------------------
// DeferredIssue optional fields and the Reason enum — no filesystem
// ---------------------------------------------------------------------------

// A row written before Severity/File/Line/Reason existed must
// still parse, leaving the new fields at their zero values.
func TestDeferredIssue_UnmarshalLegacyEntryLeavesNewFieldsZero(t *testing.T) {
	legacy := `[{"id":"old-1","created":"2025-01-01T00:00:00Z","source":"manual",` +
		`"priority":"medium","description":"an older entry","status":"open"}]`

	var issues []DeferredIssue
	if err := json.Unmarshal([]byte(legacy), &issues); err != nil {
		t.Fatalf("unmarshal legacy row: %v", err)
	}
	if len(issues) != 1 {
		t.Fatalf("issues = %d, want 1", len(issues))
	}
	got := issues[0]
	if got.ID != "old-1" || got.Description != "an older entry" || got.Status != "open" {
		t.Errorf("existing fields lost: %+v", got)
	}
	if got.Severity != "" || got.File != "" || got.Line != 0 || got.Reason != "" {
		t.Errorf("new fields = %q/%q/%d/%q, want all zero", got.Severity, got.File, got.Line, got.Reason)
	}
}

// The new fields are omitempty, so an entry that does not set them
// serializes exactly as it did before they were added.
func TestDeferredIssue_MarshalOmitsEmptyOptionalFields(t *testing.T) {
	b, err := json.Marshal(DeferredIssue{
		ID: "x-1", Created: "2025-01-01T00:00:00Z", Source: "manual",
		Priority: "medium", Description: "d", Status: "open",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{"severity", "file", "line", "reason"} {
		if strings.Contains(string(b), `"`+key+`"`) {
			t.Errorf("marshalled entry %s contains empty optional key %q", b, key)
		}
	}
}

func TestDeferredIssue_RoundTripsOptionalFields(t *testing.T) {
	want := DeferredIssue{
		ID: "x-2", Created: "2025-01-01T00:00:00Z", Source: "review-below-threshold",
		Priority: "high", Description: "d", Status: "open",
		Severity: "high", File: "internal/foo.go", Line: 42, Reason: ReasonBelowThreshold,
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got DeferredIssue
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got != want {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

func TestValidDeferredReason(t *testing.T) {
	valid := []string{"below-threshold", "needs-direction", "disagree", "wont-fix"}
	for _, r := range valid {
		if !ValidDeferredReason(r) {
			t.Errorf("ValidDeferredReason(%q) = false, want true", r)
		}
	}
	for _, r := range []string{"", "below threshold", "Below-Threshold", "won't-fix", "other"} {
		if ValidDeferredReason(r) {
			t.Errorf("ValidDeferredReason(%q) = true, want false", r)
		}
	}
}

// DeferredReasons is the rendering half of the same single definition, so
// it must list exactly the values ValidDeferredReason accepts.
func TestDeferredReasons_MatchesValidator(t *testing.T) {
	got := DeferredReasons()
	want := []string{ReasonBelowThreshold, ReasonNeedsDirection, ReasonDisagree, ReasonWontFix}
	if len(got) != len(want) {
		t.Fatalf("DeferredReasons() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("DeferredReasons() = %v, want %v", got, want)
		}
		if !ValidDeferredReason(got[i]) {
			t.Errorf("DeferredReasons() lists %q, which ValidDeferredReason rejects", got[i])
		}
	}
}

// ---------------------------------------------------------------------------
// RunRecord plan-fields tests
// ---------------------------------------------------------------------------

// TestRunRecord_PlanFieldsRoundTrip verifies PlanFile, StartedAt,
// LastModifiedAt, PlanStartedAt and PlanDurationMs survive a
// marshal/unmarshal round trip alongside the pre-existing fields. The first
// three match the shape plan.go's appendPlanRunRecord writes for the "done"
// marker; the last two are the plan fields of a ship row.
func TestRunRecord_PlanFieldsRoundTrip(t *testing.T) {
	want := RunRecord{
		Timestamp:      "2026-09-30T12:00:00Z",
		Skill:          "plan",
		Branch:         "feat-x",
		Outcome:        "done",
		DurationMs:     300000,
		PlanFile:       "/repo/plans/my-plan.md",
		StartedAt:      "2026-09-30T11:55:00Z",
		LastModifiedAt: "2026-09-30T12:00:00Z",
		PlanStartedAt:  "2026-09-30T08:20:00Z",
		PlanDurationMs: 4800000,
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got RunRecord
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

// TestRunRecord_PlanFieldsOmittedWhenEmpty verifies the five plan fields are
// omitempty, so a record that never sets them serializes exactly as it did
// before the fields existed.
func TestRunRecord_PlanFieldsOmittedWhenEmpty(t *testing.T) {
	b, err := json.Marshal(RunRecord{
		Timestamp:  "2026-01-01T00:00:00Z",
		Skill:      "ship",
		Branch:     "main",
		Outcome:    "success",
		DurationMs: 1234,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{"plan_file", "started_at", "last_modified_at", "plan_started_at", "plan_duration_ms"} {
		if strings.Contains(string(b), `"`+key+`"`) {
			t.Errorf("marshalled record %s contains empty optional key %q", b, key)
		}
	}
}

// TestRunRecord_LegacyLineWithoutPlanFieldsParses verifies a runs.jsonl line
// written before PlanFile/StartedAt/LastModifiedAt existed still parses,
// leaving the new fields at their zero value — existing readers of
// runs.jsonl (e.g. ship's history summary) must keep working unchanged.
func TestRunRecord_LegacyLineWithoutPlanFieldsParses(t *testing.T) {
	legacy := `{"ts":"2026-01-01T00:00:00Z","skill":"ship","branch":"main","outcome":"success","duration_ms":100}`

	var got RunRecord
	if err := json.Unmarshal([]byte(legacy), &got); err != nil {
		t.Fatalf("unmarshal legacy runs.jsonl line: %v", err)
	}
	if got.Skill != "ship" || got.Branch != "main" || got.Outcome != "success" || got.DurationMs != 100 {
		t.Errorf("existing fields lost: %+v", got)
	}
	if got.PlanFile != "" || got.StartedAt != "" || got.LastModifiedAt != "" {
		t.Errorf("new fields = %q/%q/%q, want all empty", got.PlanFile, got.StartedAt, got.LastModifiedAt)
	}
	if got.PlanStartedAt != "" || got.PlanDurationMs != 0 {
		t.Errorf("ship plan fields = %q/%d, want empty and 0", got.PlanStartedAt, got.PlanDurationMs)
	}
}

// TestRunRecord_NoPlanFieldsRoundTripsByteForByte verifies a runs.jsonl line
// without any plan field parses and serializes back to the same bytes, so an
// old row is never rewritten with new keys.
func TestRunRecord_NoPlanFieldsRoundTripsByteForByte(t *testing.T) {
	line := `{"ts":"2026-10-10T11:00:00Z","skill":"ship","branch":"feat/x","outcome":"success","duration_ms":3600000,"version":"0.4.2"}`

	var rec RunRecord
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(b) != line {
		t.Errorf("round trip =\n %s\nwant\n %s", b, line)
	}
}

// TestRunRecord_ShipPlanFieldsKeyOrder verifies the ship row layout: the plan
// keys follow plan_file and sit before the other optional keys.
func TestRunRecord_ShipPlanFieldsKeyOrder(t *testing.T) {
	b, err := json.Marshal(RunRecord{
		Timestamp:      "2026-10-10T11:00:00Z",
		Skill:          "ship",
		Branch:         "feat/x",
		Outcome:        "success",
		DurationMs:     3600000,
		Version:        "0.4.2",
		PlanFile:       "/plans/x.md",
		PlanStartedAt:  "2026-10-10T08:20:00Z",
		PlanDurationMs: 4800000,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"ts":"2026-10-10T11:00:00Z","skill":"ship","branch":"feat/x","outcome":"success","duration_ms":3600000,"version":"0.4.2","plan_file":"/plans/x.md","plan_started_at":"2026-10-10T08:20:00Z","plan_duration_ms":4800000}`
	if string(b) != want {
		t.Errorf("row =\n %s\nwant\n %s", b, want)
	}
}

// TestFileWriter_RunsPath_MatchesWrittenFile pins that RunsPath names the file
// the writer really creates. Callers print this path in error messages, so a
// drift would point users at the wrong file.
func TestFileWriter_RunsPath_MatchesWrittenFile(t *testing.T) {
	dir := t.TempDir()
	w := NewFileWriter(dir)

	if err := w.AppendRun(RunRecord{Timestamp: "2026-01-01T00:00:00Z", Skill: "ship", Outcome: "success"}); err != nil {
		t.Fatalf("AppendRun: %v", err)
	}
	want := filepath.Join(dir, "runs.jsonl")
	if got := w.RunsPath(); got != want {
		t.Errorf("RunsPath = %q, want %q", got, want)
	}
	info, err := os.Stat(w.RunsPath())
	if err != nil {
		t.Fatalf("file not found at accessor path: %v", err)
	}
	if info.Size() == 0 {
		t.Errorf("file at %q is empty, want the written record", w.RunsPath())
	}
}

func TestRunRecordOldRows(t *testing.T) {
	old := `{"ts":"2026-01-01T00:00:00Z","skill":"ship","branch":"b","outcome":"success","duration_ms":10}`
	var r RunRecord
	if err := json.Unmarshal([]byte(old), &r); err != nil {
		t.Fatal(err)
	}
	if r.Phases != nil || r.Issues != nil {
		t.Errorf("old row: Phases=%v Issues=%v, want nil, nil", r.Phases, r.Issues)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "phases") || strings.Contains(string(b), "issues") {
		t.Errorf("old row serializes new fields: %s", b)
	}
}

func TestRunRecordPhasesIssuesRoundTrip(t *testing.T) {
	wait := int64(5)
	in := RunRecord{
		Timestamp: "2026-01-01T00:00:00Z", Skill: "ship", Outcome: "success", DurationMs: 100,
		Phases: []Phase{{Name: "execute", DurationMs: 60, WaitMs: &wait}, {Name: "review", DurationMs: 40}},
		Issues: &Issues{Found: 3, Fixed: 2, LeftOpen: 1},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"review","duration_ms":40,"wait_ms"`) {
		t.Errorf("nil WaitMs must be omitted: %s", b)
	}
	var out RunRecord
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("round trip: got %+v, want %+v", out, in)
	}
}
