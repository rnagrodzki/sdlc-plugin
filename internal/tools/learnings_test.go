package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// learnT0 is the time of the first entry that a test appends.
var learnT0 = time.Date(2026, 12, 13, 10, 15, 0, 0, time.UTC)

// learnClock gives each append of a test its own second, so the order of the
// item ids is the order of the calls.
type learnClock struct{ n int }

func (c *learnClock) next() time.Time {
	c.n++
	return learnT0.Add(time.Duration(c.n-1) * time.Second)
}

// append adds one entry under root and returns the output of the tool.
func (c *learnClock) append(t *testing.T, root, entry, runID, branch string) LearningsLogOut {
	t.Helper()
	out, err := learningsLogAt(root, LearningsLogIn{Action: "append", Entry: entry, RunID: runID, Branch: branch}, c.next())
	if err != nil {
		t.Fatalf("append %q: %v", entry, err)
	}
	return out
}

// learnCall runs one call that must succeed.
func learnCall(t *testing.T, root string, in LearningsLogIn) LearningsLogOut {
	t.Helper()
	out, err := learningsLog(root, in)
	if err != nil {
		t.Fatalf("%s: %v", in.Action, err)
	}
	if !out.OK || out.Action != in.Action || out.Path != ".sdlc-v2/items" || out.Warnings == nil || out.Entries == nil {
		t.Errorf("%s: output = %+v, want ok, the action, the item directory, and lists that are not null", in.Action, out)
	}
	return out
}

// learnRefused runs one call that must give a DomainError with the recovery
// wantSugg and must leave the item files of root as they are.
func learnRefused(t *testing.T, root string, in LearningsLogIn, wantSugg string) string {
	t.Helper()
	before := itemFileContents(t, root)
	_, err := learningsLog(root, in)
	text, _ := requireShipErr(t, err, shipErrDomain)
	if !strings.Contains(text, wantSugg) {
		t.Errorf("error text = %q, want it to contain %q", text, wantSugg)
	}
	if after := itemFileContents(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused call changed the item files: %v, want %v", after, before)
	}
	return text
}

// learnGet returns the item id of root.
func learnGet(t *testing.T, root, id string) items.Item {
	t.Helper()
	v, err := items.Get(root, id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return v.Item
}

func TestLearningsAppend_CreatesItem(t *testing.T) {
	root := t.TempDir()
	const entry = "## 2026-12-13 — execute: first lesson\nWhat failed.\n\nSecond paragraph."

	var clock learnClock
	out := clock.append(t, root, "\n"+entry+"\n\n", "20261213T100000", "fix/one")
	if !out.OK || !out.Changed || !out.Exists || out.Path != ".sdlc-v2/items" || len(out.Warnings) != 0 {
		t.Errorf("output = %+v, want a changed item in .sdlc-v2/items", out)
	}
	if want := "Entry written. The next commit_apply commits it."; out.Next != want {
		t.Errorf("next = %q, want %q", out.Next, want)
	}
	if files := itemFileNames(t, root); !slices.Equal(files, []string{out.ID + ".md"}) {
		t.Fatalf("item files = %v, want only %s.md", files, out.ID)
	}
	want := items.Item{
		ID: out.ID, Kind: items.KindLearning, Key: "## 2026-12-13 — execute: first lesson",
		Run: "20261213T100000", Branch: "fix/one", Created: "2026-12-13T10:15:00Z", Body: entry,
	}
	if got := learnGet(t, root, out.ID); got != want {
		t.Errorf("item = %+v, want %+v", got, want)
	}
}

func TestLearningsAppend_SameFirstLineAddsRepeat(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	first := clock.append(t, root, "## lint fails\nline one", "", "")

	out := clock.append(t, root, "## lint fails\nline one\nline two", "", "")
	if !out.Changed || out.ID != first.ID {
		t.Errorf("output = %+v, want changed with the id of the root item %s", out, first.ID)
	}
	if want := "Entry added to item " + first.ID + ". The next commit_apply commits it."; out.Next != want {
		t.Errorf("next = %q, want %q", out.Next, want)
	}
	if files := itemFileNames(t, root); len(files) != 2 {
		t.Errorf("item files = %v, want the root item and one repeat", files)
	}
}

func TestLearningsAppend_SameTextWritesNothing(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	first := clock.append(t, root, "## lint fails\nline one", "", "")
	before := itemFileContents(t, root)

	out := clock.append(t, root, "## lint fails\nline one", "", "")
	if out.Changed || out.ID != first.ID {
		t.Errorf("output = %+v, want changed false with the id %s", out, first.ID)
	}
	if want := "The entry is there already. Continue."; out.Next != want {
		t.Errorf("next = %q, want %q", out.Next, want)
	}
	if after := itemFileContents(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("item files = %v, want %v", after, before)
	}
}

func TestLearningsAppend_RefusesEmptyEntry(t *testing.T) {
	for _, entry := range []string{"", " \n\t\n"} {
		learnRefused(t, t.TempDir(), LearningsLogIn{Action: "append", Entry: entry}, "Pass entry with the text of the lesson.")
	}
}

func TestLearningsAppend_NamesTruncatedText(t *testing.T) {
	var clock learnClock
	out := clock.append(t, t.TempDir(), "## long\n"+strings.Repeat("x", items.BodyMaxBytes), "", "")
	if !out.Changed || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "truncated") {
		t.Errorf("output = %+v, want one warning about the truncated text", out)
	}
}

func TestLearningsRead_NewestFirst(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	one := clock.append(t, root, "## one\nfirst text", "run1", "fix/a")
	two := clock.append(t, root, "## two", "", "")
	clock.append(t, root, "## one\nsecond text", "run2", "fix/b")
	// An item of the other kind is not a failure log entry.
	writeItemFile(t, root, "20261214T000000Z-aaaaaa", items.KindDeferred, "d1", "deferred text")

	out := learnCall(t, root, LearningsLogIn{Action: "read"})
	want := []LearningEntryOut{
		{ID: two.ID, Key: "## two", Created: "2026-12-13T10:15:01Z", Body: "## two"},
		{ID: one.ID, Key: "## one", Created: "2026-12-13T10:15:00Z", Run: "run1", Branch: "fix/a",
			Body: "## one\nfirst text\n\nsecond text", Repeats: 1},
	}
	if !reflect.DeepEqual(out.Entries, want) {
		t.Errorf("entries = %+v, want %+v", out.Entries, want)
	}
	if out.Total != 2 || !out.Exists || out.Changed || out.Next != "All entries read." {
		t.Errorf("output = %+v, want total 2 and the last page", out)
	}
}

func TestLearningsRead_NoEntries(t *testing.T) {
	out := learnCall(t, t.TempDir(), LearningsLogIn{Action: "read"})
	if out.Exists || len(out.Entries) != 0 || out.Total != 0 || out.Next != "All entries read." {
		t.Errorf("output = %+v, want no directory, no entries and total 0", out)
	}
}

func TestLearningsRead_Pages(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	const total = learningsReadDefault + 2
	for i := range total {
		clock.append(t, root, fmt.Sprintf("## entry %d", i), "", "")
	}

	for _, tc := range []struct {
		name          string
		limit, offset int
		wantLen       int
		wantFirst     string
		wantNext      string
	}{
		{"default limit", 0, 0, learningsReadDefault, "## entry 51", "Call read with offset 50 for the next entries."},
		{"last page", 0, 50, 2, "## entry 1", "All entries read."},
		{"middle page", 10, 5, 10, "## entry 46", "Call read with offset 15 for the next entries."},
		{"limit equals the rest", 2, 50, 2, "## entry 1", "All entries read."},
		{"offset after the end", 0, learningsOffsetMax, 0, "", "All entries read."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := learnCall(t, root, LearningsLogIn{Action: "read", Limit: tc.limit, Offset: tc.offset})
			if len(out.Entries) != tc.wantLen || out.Total != total || out.Next != tc.wantNext {
				t.Fatalf("%d entries, total %d, next %q, want %d, %d, %q",
					len(out.Entries), out.Total, out.Next, tc.wantLen, total, tc.wantNext)
			}
			if tc.wantLen > 0 && out.Entries[0].Key != tc.wantFirst {
				t.Errorf("first entry = %q, want %q", out.Entries[0].Key, tc.wantFirst)
			}
		})
	}
}

func TestLearningsRead_NamesSkippedFile(t *testing.T) {
	const bad = "20260101T000000Z-ffffff.md"
	root := t.TempDir()
	var clock learnClock
	clock.append(t, root, "## one", "", "")
	writeFile(t, filepath.Join(items.Dir(root), bad), "no header\n")

	for _, action := range []string{"read", "stats"} {
		out := learnCall(t, root, LearningsLogIn{Action: action})
		if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], bad) {
			t.Errorf("%s: warnings = %q, want one that names %s", action, out.Warnings, bad)
		}
	}
}

func TestLearningsRemove_DeletesGroups(t *testing.T) {
	const gone = "20260101T000000Z-aaaaaa"
	root := t.TempDir()
	var clock learnClock
	one := clock.append(t, root, "## one\nfirst", "", "")
	clock.append(t, root, "## one\nsecond", "", "")
	two := clock.append(t, root, "## two", "", "")
	keep := clock.append(t, root, "## three", "", "")

	// The repeated id counts one time.
	out := learnCall(t, root, LearningsLogIn{Action: "remove", IDs: []string{one.ID, gone, two.ID, one.ID}})
	if want := "Deleted 2 entries, 1 were gone already. The next commit_apply commits the delete."; out.Next != want {
		t.Errorf("next = %q, want %q", out.Next, want)
	}
	if !out.Changed || len(out.Warnings) != 0 {
		t.Errorf("output = %+v, want changed and no warning", out)
	}
	if !slices.Equal(out.Deleted, []string{one.ID, two.ID}) || !slices.Equal(out.AlreadyGone, []string{gone}) {
		t.Errorf("deleted = %v, alreadyGone = %v, want [%s %s] and [%s]", out.Deleted, out.AlreadyGone, one.ID, two.ID, gone)
	}
	if files := itemFileNames(t, root); !slices.Equal(files, []string{keep.ID + ".md"}) {
		t.Errorf("item files = %v, want only %s.md", files, keep.ID)
	}

	out = learnCall(t, root, LearningsLogIn{Action: "remove", IDs: []string{one.ID}})
	if out.Changed || !strings.HasPrefix(out.Next, "Deleted 0 entries, 1 were gone already.") {
		t.Errorf("second remove = %+v, want no change", out)
	}
}

// learnIDs returns n different item ids that have no file.
func learnIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("20260101T000000Z-%06x", i)
	}
	return ids
}

func TestLearningsRemove_RefusesIDs(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	good := clock.append(t, root, "## one", "", "").ID

	for _, tc := range []struct {
		name string
		ids  []string
		sent int
	}{
		{"absent", nil, 0},
		{"empty", []string{}, 0},
		{"one bad id in the list", []string{good, "../" + good}, 2},
		{"an empty id", []string{good, ""}, 2},
		{"over the limit", append(learnIDs(items.MaxIDs), good), items.MaxIDs + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			learnRefused(t, root, LearningsLogIn{Action: "remove", IDs: tc.ids},
				fmt.Sprintf("Pass 1 to %d item ids from read. The call has %d.", items.MaxIDs, tc.sent))
		})
	}

	// A repeated id does not count for the limit.
	atLimit := learnIDs(items.MaxIDs)
	out := learnCall(t, root, LearningsLogIn{Action: "remove", IDs: append(atLimit, atLimit[0])})
	if want := fmt.Sprintf("Deleted 0 entries, %d were gone already.", items.MaxIDs); !strings.HasPrefix(out.Next, want) {
		t.Errorf("next = %q, want it to start with %q", out.Next, want)
	}
}

func TestLearningsRemove_MasksRefusedID(t *testing.T) {
	const token = "ghp_0123456789abcdefghijABCDEFGHIJ"
	text := learnRefused(t, t.TempDir(), LearningsLogIn{Action: "remove", IDs: []string{token}}, "Pass 1 to 500 item ids from read.")
	if strings.Contains(text, token) {
		t.Errorf("error text = %q, want the token masked", text)
	}
}

func TestLearningsRemove_RefusesDeferredItem(t *testing.T) {
	const deferred = "20260101T000000Z-aaaaaa"
	root := t.TempDir()
	var clock learnClock
	good := clock.append(t, root, "## one", "", "").ID
	writeItemFile(t, root, deferred, items.KindDeferred, "d1", "x")

	text := learnRefused(t, root, LearningsLogIn{Action: "remove", IDs: []string{good, deferred}},
		"This id is a deferred item. Use ship_state deferred_resolve.")
	if !strings.Contains(text, deferred) || strings.Contains(text, good) {
		t.Errorf("error text = %q, want it to name %s only", text, deferred)
	}
}

// TestLearningsRemove_KeepsFileThatCannotBeRead pins that a file the store does
// not accept stays and goes to the warnings, and the other entries are deleted.
func TestLearningsRemove_KeepsFileThatCannotBeRead(t *testing.T) {
	const bad, rel = "20260101T000000Z-ffffff", ".sdlc-v2/items/20260101T000000Z-ffffff.md"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root, path string)
	}{
		{"bad header", func(t *testing.T, _, path string) { writeFile(t, path, "no header\n") }},
		{"file over the limit", func(t *testing.T, root, _ string) {
			writeItemFile(t, root, bad, items.KindLearning, "big", strings.Repeat("x", items.FileMaxBytes))
		}},
		{"directory", func(t *testing.T, _, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink", func(t *testing.T, root, path string) {
			target := filepath.Join(root, "target.md")
			writeFile(t, target, "keep")
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var clock learnClock
			good := clock.append(t, root, "## one", "", "").ID
			tc.setup(t, root, filepath.Join(items.Dir(root), bad+".md"))

			out := learnCall(t, root, LearningsLogIn{Action: "remove", IDs: []string{bad, good}})
			if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], bad+".md") {
				t.Errorf("warnings = %q, want one that names %s.md", out.Warnings, bad)
			}
			want := "Deleted 1 entries, 0 were gone already. The next commit_apply commits the delete. " +
				"Correct the header of " + rel + ", or delete the file."
			if !out.Changed || out.Next != want {
				t.Errorf("changed %v, next %q, want true, %q", out.Changed, out.Next, want)
			}
			if files := itemFileNames(t, root); !slices.Equal(files, []string{bad + ".md"}) {
				t.Errorf("item files = %v, want only %s.md", files, bad)
			}
		})
	}
}

// TestLearningsRemove_NamesFailedDelete pins that a file that the store reads
// but cannot delete gives the recovery for the access rights.
func TestLearningsRemove_NamesFailedDelete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory mode")
	}
	root := t.TempDir()
	var clock learnClock
	id := clock.append(t, root, "## one", "", "").ID
	shipErrChmod(t, items.Dir(root), 0o555)

	out := learnCall(t, root, LearningsLogIn{Action: "remove", IDs: []string{id}})
	if out.Changed || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], id+".md") {
		t.Errorf("output = %+v, want no change and one warning that names %s.md", out, id)
	}
	if !strings.HasSuffix(out.Next, "Check the access rights of .sdlc-v2/items, then try again.") || strings.Contains(out.Next, "header") {
		t.Errorf("next = %q, want the recovery for the access rights", out.Next)
	}
}

func TestLearningsStats_NoEntries(t *testing.T) {
	out := learnCall(t, t.TempDir(), LearningsLogIn{Action: "stats"})
	want := &LearningsStatsOut{ByCategory: map[string]int{}, BySkill: map[string]int{}, TopPatterns: []PatternSummary{}}
	if out.Exists || !reflect.DeepEqual(out.Stats, want) {
		t.Errorf("exists %v, stats %+v, want false and zero counts", out.Exists, out.Stats)
	}
	if out.Next != "Statistics only. Continue." {
		t.Errorf("next = %q", out.Next)
	}
}

// TestLearningsStats_SameNumbersAsTextLog pins the numbers that the old text log
// gave for the same entries: the category of an entry needs a run, equal counts
// sort by the last date, and equal dates keep the order of the entries.
func TestLearningsStats_SameNumbersAsTextLog(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	for _, e := range []struct{ entry, run, branch string }{
		{"## 2026-09-10 — execute: lesson one\nRule: always verify twice", "r1", "fix/a"},
		{"## 2026-09-11 — plan: lesson two. Rule: check the plan file first", "r2", "feat/c"},
		{"## 2026-09-12 — Execute: lesson three\nRule: Always verify twice", "r3", "fix/b"},
		{"## 2026-09-11 — pr: lesson four. Rule: read the diff", "r4", "main"},
		{"**bold lesson with no heading**", "", ""},
		{"## 2026-09-13 — pr: branch with no run", "", "fix/no-run"},
		{"## 2026-09-13 — pr: run with no branch", "r5", ""},
		{"## 2026-09-13 — mcp-failure[auth]: tool\ntool: x", "r6", "docs/x"},
	} {
		clock.append(t, root, e.entry, e.run, e.branch)
	}

	out := learnCall(t, root, LearningsLogIn{Action: "stats"})
	want := &LearningsStatsOut{
		TotalEntries: 8,
		ByCategory:   map[string]int{"fix": 2, "feat": 1, "main": 1, "docs": 1, "uncategorized": 3},
		BySkill:      map[string]int{"execute": 2, "plan": 1, "pr": 3, "unspecified": 2},
		TopPatterns: []PatternSummary{
			{Pattern: "always verify twice", Count: 2, LastSeen: "2026-09-12"},
			{Pattern: "check the plan file first", Count: 1, LastSeen: "2026-09-11"},
			{Pattern: "read the diff", Count: 1, LastSeen: "2026-09-11"},
		},
		RecentFailures: 2,
		LastUpdated:    "2026-12-13T10:15:07Z",
	}
	if !reflect.DeepEqual(out.Stats, want) {
		t.Errorf("stats = %+v, want %+v", out.Stats, want)
	}
}

// TestLearningsStats_RepeatIsPartOfItsEntry pins that an item and its repeats
// count as one entry, and that a lesson in a repeat still counts.
func TestLearningsStats_RepeatIsPartOfItsEntry(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	clock.append(t, root, "## 2026-09-10 — execute: lint\nRule: run the linter", "r1", "fix/a")
	clock.append(t, root, "## 2026-09-10 — execute: lint\nmore text\nRule: pin the linter", "r2", "feat/b")

	out := learnCall(t, root, LearningsLogIn{Action: "stats"})
	want := &LearningsStatsOut{
		TotalEntries: 1,
		ByCategory:   map[string]int{"fix": 1},
		BySkill:      map[string]int{"execute": 1},
		TopPatterns: []PatternSummary{
			{Pattern: "run the linter", Count: 1, LastSeen: "2026-09-10"},
			{Pattern: "pin the linter", Count: 1, LastSeen: "2026-09-10"},
		},
		RecentFailures: 1,
		LastUpdated:    "2026-12-13T10:15:01Z",
	}
	if !reflect.DeepEqual(out.Stats, want) {
		t.Errorf("stats = %+v, want %+v", out.Stats, want)
	}
}

func TestLearningsStats_RecentFailuresCountsWithinWindow(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	// One old "fix" entry, then enough newer entries to push it out of the window.
	clock.append(t, root, "old failure", "r0", "fix/old")
	for i := range learningsRecentWindow {
		clock.append(t, root, fmt.Sprintf("filler %d", i), "r1", "feat/filler")
	}
	if got := learnCall(t, root, LearningsLogIn{Action: "stats"}).Stats.RecentFailures; got != 0 {
		t.Errorf("RecentFailures = %d, want 0", got)
	}
	clock.append(t, root, "new failure", "r2", "fix/new")
	if got := learnCall(t, root, LearningsLogIn{Action: "stats"}).Stats.RecentFailures; got != 1 {
		t.Errorf("RecentFailures = %d, want 1", got)
	}
}

func TestLearningsLog_UnknownActionRejected(t *testing.T) {
	learnRefused(t, t.TempDir(), LearningsLogIn{Action: "stat", Limit: 1}, `"stats"`)
}

// TestLearningsLog_FieldOfAnotherAction pins that each field is refused with
// each action that does not read it.
func TestLearningsLog_FieldOfAnotherAction(t *testing.T) {
	root := t.TempDir()
	var clock learnClock
	id := clock.append(t, root, "## one", "", "").ID

	for _, tc := range []struct {
		field, reader string
		set           func(*LearningsLogIn)
	}{
		{"entry", "append", func(in *LearningsLogIn) { in.Entry = "## two" }},
		{"runId", "append", func(in *LearningsLogIn) { in.RunID = "r1" }},
		{"branch", "append", func(in *LearningsLogIn) { in.Branch = "feat/x" }},
		{"limit", "read", func(in *LearningsLogIn) { in.Limit = 1 }},
		{"offset", "read", func(in *LearningsLogIn) { in.Offset = 1 }},
		{"ids", "remove", func(in *LearningsLogIn) { in.IDs = []string{id} }},
	} {
		for _, action := range []string{"append", "read", "remove", "stats"} {
			if action == tc.reader {
				continue
			}
			t.Run(tc.field+" with "+action, func(t *testing.T) {
				in := LearningsLogIn{Action: action}
				switch action {
				case "append":
					in.Entry = "## two"
				case "remove":
					in.IDs = []string{id}
				}
				tc.set(&in)
				learnRefused(t, root, in, fmt.Sprintf("Remove %s. Only %s reads it.", tc.field, tc.reader))
			})
		}
	}
}

func TestLearningsRead_Limits(t *testing.T) {
	for _, tc := range []struct {
		field         string
		limit, offset int
		sent          int
		refused       bool
	}{
		{"limit", 1, 0, 1, false},
		{"limit", learningsReadMax, 0, learningsReadMax, false},
		{"limit", learningsReadMax + 1, 0, learningsReadMax + 1, true},
		{"limit", -1, 0, -1, true},
		{"offset", 0, learningsOffsetMax, learningsOffsetMax, false},
		{"offset", 0, learningsOffsetMax + 1, learningsOffsetMax + 1, true},
		{"offset", 0, -1, -1, true},
	} {
		t.Run(fmt.Sprintf("%s %d", tc.field, tc.sent), func(t *testing.T) {
			in := LearningsLogIn{Action: "read", Limit: tc.limit, Offset: tc.offset}
			if !tc.refused {
				learnCall(t, t.TempDir(), in)
				return
			}
			learnRefused(t, t.TempDir(), in, fmt.Sprintf("limit is 1 to %d, offset is 0 to %d. The call has %s %d.",
				learningsReadMax, learningsOffsetMax, tc.field, tc.sent))
		})
	}
}

// TestLearningsLog_TextsNameTheLimits compares the numbers in the input schema,
// which are literals, with the constants, and pins that the tool description
// names each limit.
func TestLearningsLog_TextsNameTheLimits(t *testing.T) {
	limit := fmt.Sprintf("1 to %d", learningsReadMax)
	offset := fmt.Sprintf("0 to %d", learningsOffsetMax)
	ids := fmt.Sprintf("1 to %d item ids", items.MaxIDs)

	typ := reflect.TypeOf(LearningsLogIn{})
	for field, wants := range map[string][]string{
		"Limit":  {limit, fmt.Sprintf("Absent or 0: %d.", learningsReadDefault)},
		"Offset": {offset},
		"IDs":    {ids},
		"Entry":  {fmt.Sprintf("over %d characters", items.LineMaxRunes), fmt.Sprintf("over %d bytes", items.BodyMaxBytes)},
	} {
		f, _ := typ.FieldByName(field)
		for _, want := range wants {
			if text := f.Tag.Get("jsonschema_description"); !strings.Contains(text, want) {
				t.Errorf("description of %s = %q, want it to contain %q", field, text, want)
			}
		}
	}

	for _, want := range []string{
		fmt.Sprintf("limit (%s, default %d)", limit, learningsReadDefault),
		fmt.Sprintf("offset (%s, default 0)", offset),
		fmt.Sprintf("ids (%s from read)", ids),
	} {
		if !strings.Contains(learningsLogDescription, want) {
			t.Errorf("the tool description does not contain %q", want)
		}
	}
}

// TestLearningsLog_IgnoresOldTextLog pins that no action reads or writes the old
// text log.
func TestLearningsLog_IgnoresOldTextLog(t *testing.T) {
	const old = "# SDLC Execution Learnings\n\n## 2026-09-10 — execute: old entry\n"
	root := t.TempDir()
	path := filepath.Join(root, ".sdlc-v2", "learnings", "log.md")
	writeFile(t, path, old)

	if out := learnCall(t, root, LearningsLogIn{Action: "read"}); out.Total != 0 {
		t.Errorf("read total = %d, want 0", out.Total)
	}
	if out := learnCall(t, root, LearningsLogIn{Action: "stats"}); out.Stats.TotalEntries != 0 {
		t.Errorf("stats totalEntries = %d, want 0", out.Stats.TotalEntries)
	}
	id := learnCall(t, root, LearningsLogIn{Action: "append", Entry: "## new"}).ID
	learnCall(t, root, LearningsLogIn{Action: "remove", IDs: []string{id}})

	if got, err := os.ReadFile(path); err != nil || string(got) != old {
		t.Errorf("old log = %q, %v, want it unchanged", got, err)
	}
}

// TestLearningsLog_StoreFailureIsInfra pins that each action gives an InfraError
// when the item directory cannot be read.
func TestLearningsLog_StoreFailureIsInfra(t *testing.T) {
	for _, in := range []LearningsLogIn{
		{Action: "append", Entry: "## one"},
		{Action: "read"},
		{Action: "remove", IDs: learnIDs(1)},
		{Action: "stats"},
	} {
		t.Run(in.Action, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, items.Dir(root), "a file, not a directory")
			_, err := learningsLog(root, in)
			text, _ := requireShipErr(t, err, shipErrInfra)
			if want := "Check the access rights of .sdlc-v2/items, then try again."; !strings.Contains(text, want) {
				t.Errorf("error text = %q, want it to contain %q", text, want)
			}
		})
	}
}

// TestLearningsLog_RegisteredInLinkedWorktree runs the registered tool in a
// linked worktree: each action works on the items of that worktree, and the
// main worktree stays as it is.
func TestLearningsLog_RegisteredInLinkedWorktree(t *testing.T) {
	const inMain = "20260101T000000Z-aaaaaa"
	main := t.TempDir()
	initGitFixture(t, main)
	gitCommit(t, main, "init")
	linked := filepath.Join(t.TempDir(), "wt")
	runGit(t, main, "worktree", "add", "-b", "feat/linked", linked)
	writeItemFile(t, main, inMain, items.KindLearning, "in-main", "main text")
	before := itemFileContents(t, main)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(linked))
	t.Chdir(linked)

	call := func(args map[string]any) string {
		t.Helper()
		res, text := callRegisteredTool(t, RegisterLearningsTools, "learnings_log", args)
		if res.IsError {
			raw, _ := json.Marshal(args)
			t.Fatalf("learnings_log %s failed:\n%s", raw, text)
		}
		return text
	}

	call(map[string]any{"action": "append", "entry": "## in linked"})
	files := itemFileNames(t, linked)
	if len(files) != 1 {
		t.Fatalf("item files of the linked worktree = %v, want one", files)
	}
	if text := call(map[string]any{"action": "read"}); !strings.Contains(text, "## in linked") || strings.Contains(text, "main text") {
		t.Errorf("read = %s\nwant the entry of the linked worktree only", text)
	}
	if text := call(map[string]any{"action": "stats"}); !strings.Contains(text, "- totalEntries: 1\n") {
		t.Errorf("stats = %s\nwant totalEntries 1", text)
	}
	call(map[string]any{"action": "remove", "ids": []string{strings.TrimSuffix(files[0], ".md")}})
	if left := itemFileNames(t, linked); len(left) != 0 {
		t.Errorf("item files of the linked worktree = %v, want none", left)
	}
	if after := itemFileContents(t, main); !reflect.DeepEqual(after, before) {
		t.Errorf("item files of the main worktree = %v, want %v", after, before)
	}
}

// TestLearningsLog_RegisteredOutput pins the rendered output of each action that
// a skill reads.
func TestLearningsLog_RegisteredOutput(t *testing.T) {
	const bad = "20260101T000000Z-ffffff.md"
	root := t.TempDir()
	initGitFixture(t, root)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	t.Chdir(root)

	call := func(args map[string]any, wants ...string) string {
		t.Helper()
		res, text := callRegisteredTool(t, RegisterLearningsTools, "learnings_log", args)
		if res.IsError {
			t.Fatalf("learnings_log %v failed:\n%s", args, text)
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%v: output does not contain %q:\n%s", args["action"], want, text)
			}
		}
		return text
	}

	add := map[string]any{"action": "append", "entry": "## one\nfirst", "runId": "r1", "branch": "fix/a"}
	call(add, "Entry written. The next commit_apply commits it.", "changed: true", "path: .sdlc-v2/items", "exists: true")
	id := strings.TrimSuffix(itemFileNames(t, root)[0], ".md")
	call(add, "The entry is there already. Continue.", "changed: false", "id: "+id)
	call(map[string]any{"action": "append", "entry": "## one\nsecond"},
		"Entry added to item "+id+". The next commit_apply commits it.", "changed: true", "id: "+id)

	writeFile(t, filepath.Join(items.Dir(root), bad), "no header\n")
	call(map[string]any{"action": "read", "limit": 1},
		"All entries read.", "total: 1", "## one", "first", "second", "fix/a", "r1", "repeats: 1", bad)

	const gone = "20260101T000000Z-aaaaaa"
	badID := strings.TrimSuffix(bad, ".md")
	call(map[string]any{"action": "remove", "ids": []string{id, gone, badID}},
		"Deleted 1 entries, 1 were gone already.", "Correct the header of .sdlc-v2/items/"+bad+", or delete the file.",
		"changed: true", "deleted", id, "alreadyGone", gone)
	if files := itemFileNames(t, root); !slices.Equal(files, []string{bad}) {
		t.Errorf("item files = %v, want only %s", files, bad)
	}
}
