package history

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func waitLine(kind, session, start, end string) string {
	l := `{"ts":"` + start + `","kind":"` + kind + `","session":"` + session + `","start":"` + start + `"`
	if end != "" {
		l += `,"end":"` + end + `"`
	}
	return l + "}\n"
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPhaseWaitTable(t *testing.T) {
	const day = "2026-12-20T"
	min := int64(time.Minute / time.Millisecond)
	cases := []struct {
		name     string
		lines    []string
		sessions []string
		winEnd   string
		want     int64
	}{
		{
			name: "overlapping question and permission count once",
			lines: []string{
				waitLine(WaitKindQuestion, "s1", day+"10:00:00Z", day+"10:10:00Z"),
				waitLine(WaitKindPermission, "s1", day+"10:05:00Z", day+"10:15:00Z"),
			},
			sessions: []string{"s1"}, winEnd: day + "12:00:00Z", want: 15 * min,
		},
		{
			name: "session-end to next session-start",
			lines: []string{
				waitLine(WaitKindSessionEnd, "s1", day+"11:00:00Z", ""),
				waitLine(WaitKindSessionStart, "s2", day+"11:30:00Z", ""),
			},
			sessions: []string{"s1"}, winEnd: day + "12:00:00Z", want: 30 * min,
		},
		{
			name: "session-end with no later start is cut to the window",
			lines: []string{
				waitLine(WaitKindSessionEnd, "s1", day+"11:00:00Z", ""),
				waitLine(WaitKindSessionStart, "s1", day+"09:00:00Z", ""),
			},
			sessions: []string{"s1"}, winEnd: day + "11:20:00Z", want: 20 * min,
		},
		{
			name: "wait of another session id",
			lines: []string{
				waitLine(WaitKindQuestion, "other", day+"10:00:00Z", day+"10:10:00Z"),
				waitLine(WaitKindSessionEnd, "other", day+"11:00:00Z", ""),
			},
			sessions: []string{"s1"}, winEnd: day + "12:00:00Z", want: 0,
		},
		{
			name: "wait cut to the window start",
			lines: []string{
				waitLine(WaitKindQuestion, "s1", day+"09:50:00Z", day+"10:10:00Z"),
			},
			sessions: []string{"s1"}, winEnd: day + "12:00:00Z", want: 10 * min,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, WaitsPath(root), strings.Join(tc.lines, ""))
			got, warnings, err := PhaseWaitMs(root, tc.sessions, mustTime(t, day+"10:00:00Z"), mustTime(t, tc.winEnd))
			if err != nil || got != tc.want || len(warnings) != 0 {
				t.Errorf("PhaseWaitMs = %d, %v, %v; want %d, no warnings, nil", got, warnings, err, tc.want)
			}
		})
	}
}

func TestPhaseWaitAbsentLog(t *testing.T) {
	got, warnings, err := PhaseWaitMs(t.TempDir(), []string{"s1"}, time.Unix(0, 0), time.Unix(600, 0))
	if err != nil || got != 0 || len(warnings) != 0 {
		t.Errorf("PhaseWaitMs = %d, %v, %v; want 0, no warnings, nil", got, warnings, err)
	}
}

// TestPhaseWaitSkippedLine proves a damaged line of the wait log comes back
// as a warning and the readable records still count.
func TestPhaseWaitSkippedLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, WaitsPath(root), "not json\n"+waitLine(WaitKindQuestion, "s1", "2026-12-20T10:00:00Z", "2026-12-20T10:10:00Z"))
	got, warnings, err := PhaseWaitMs(root, []string{"s1"}, mustTime(t, "2026-12-20T09:00:00Z"), mustTime(t, "2026-12-20T12:00:00Z"))
	if err != nil || got != int64(10*time.Minute/time.Millisecond) {
		t.Fatalf("PhaseWaitMs = %d, %v; want 600000, nil", got, err)
	}
	if want := []string{"waits.jsonl: line 1 is not a valid record, skipped"}; !slices.Equal(warnings, want) {
		t.Errorf("warnings = %q, want %q", warnings, want)
	}
}

func TestPhaseWaitUnreadable(t *testing.T) {
	root := t.TempDir()
	writeFile(t, WaitsPath(root), waitLine(WaitKindQuestion, "s1", "2026-12-20T10:00:00Z", "2026-12-20T10:10:00Z"))
	swapLogSeams(t)
	openLog = func(string) (*os.File, error) { return nil, fs.ErrPermission }
	got, _, err := PhaseWaitMs(root, []string{"s1"}, mustTime(t, "2026-12-20T09:00:00Z"), mustTime(t, "2026-12-20T12:00:00Z"))
	if !errors.Is(err, fs.ErrPermission) || got != 0 {
		t.Errorf("PhaseWaitMs = %d, %v; want 0 and a permission error", got, err)
	}
}
