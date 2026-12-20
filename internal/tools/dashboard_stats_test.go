package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// statsNow is a Wednesday. The last week of the series starts on Monday
// 2026-12-14; the first one on Monday 2026-09-28.
var statsNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// stubStatsSeams restores every stats seam after the test. The git seams
// answer an empty log of a folder that git does not ignore, and the plugin is
// an empty skills folder, so no test depends on the git or the plugin of the
// machine.
func stubStatsSeams(t *testing.T) {
	t.Helper()
	li, gl, rr, ru, ii, rh := statsListItems, statsGitLog, statsReadRuns, statsReadUsage, statsItemsIgnored, statsReadSkillHead
	t.Cleanup(func() {
		statsListItems, statsGitLog, statsReadRuns, statsReadUsage, statsItemsIgnored, statsReadSkillHead = li, gl, rr, ru, ii, rh
	})
	statsGitLog = func(string, []string, execx.Options) (string, error) { return "", nil }
	statsItemsIgnored = func(string) (bool, error) { return false, nil }
	statsPluginSkills(t, nil)
}

// statsPluginSkills points CLAUDE_PLUGIN_ROOT at a plugin whose skills folder
// holds one SKILL.md for each entry of skills.
func statsPluginSkills(t *testing.T, skills map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range skills {
		dir := filepath.Join(root, "skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_PLUGIN_ROOT", root)
	return root
}

func statsSkillMD(desc string) string {
	return "---\nname: x\ndescription: \"" + desc + "\"\nuser-invocable: true\n---\n# Body\n"
}

// statsRepo makes a repo folder with a .sdlc-v2 folder.
func statsRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, paths.DataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// statsItem writes one item file and returns its id.
func statsItem(t *testing.T, root, kind, key, severity, created string, at time.Time) string {
	t.Helper()
	out, err := items.Create(root, items.Item{Kind: kind, Key: key, Severity: severity, Created: created, Body: "Title of " + key + "\nmore text"}, at)
	if err != nil {
		t.Fatal(err)
	}
	return out.Item.ID
}

func statsRuns(t *testing.T, root string, recs ...history.RunRecord) {
	t.Helper()
	w := history.NewFileWriter(paths.HistoryDir(root))
	for _, r := range recs {
		if err := w.AppendRun(r); err != nil {
			t.Fatal(err)
		}
	}
}

func statsRepoRow(t *testing.T, out DashboardStatsOut, root string) DashboardStatsRepo {
	t.Helper()
	for _, r := range out.Repos {
		if r.Root == root {
			return r
		}
	}
	t.Fatalf("no repo row for %s in %+v", root, out.Repos)
	return DashboardStatsRepo{}
}

func ms(n int64) *int64 { return &n }

func TestDashboardStats_EmptyListsNotNull(t *testing.T) {
	stubStatsSeams(t)
	statsGitLog = func(string, []string, execx.Options) (string, error) { return "", errors.New("no git here") }
	root := statsRepo(t)
	out := DashboardStats([]string{root}, statsNow)
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	repo := doc["repos"].([]any)[0].(map[string]any)
	for _, blocks := range []map[string]any{doc["totals"].(map[string]any), repo["stats"].(map[string]any)} {
		it := blocks["items"].(map[string]any)
		for _, k := range []string{"weeks", "oldestHigh"} {
			if _, ok := it[k].([]any); !ok {
				t.Errorf("items.%s = %v; want []", k, it[k])
			}
		}
		for _, k := range []string{"recorded", "closed", "closedPercent", "medianAgeDays"} {
			if v, ok := it[k]; !ok || v != nil {
				t.Errorf("items.%s = %v (present %v); want null", k, v, ok)
			}
		}
		if _, ok := blocks["phases"].([]any); !ok {
			t.Errorf("phases = %v; want []", blocks["phases"])
		}
		skills := blocks["skills"].(map[string]any)
		if _, ok := skills["rows"].([]any); !ok {
			t.Errorf("skills.rows = %v; want []", skills["rows"])
		}
		if v, ok := skills["recordedSince"]; !ok || v != nil {
			t.Errorf("skills.recordedSince = %v; want null", v)
		}
		issues := blocks["issues"].(map[string]any)
		for _, k := range []string{"found", "fixed", "leftOpen"} {
			if v, ok := issues[k]; !ok || v != nil {
				t.Errorf("issues.%s = %v; want null", k, v)
			}
		}
	}
	if _, ok := repo["warnings"].([]any); !ok {
		t.Errorf("warnings = %v; want a list", repo["warnings"])
	}
	if v, ok := repo["error"]; !ok || v != nil {
		t.Errorf("error = %v; want null", v)
	}
}

func TestDashboardStats_NoRepos(t *testing.T) {
	stubStatsSeams(t)
	out := DashboardStats(nil, statsNow)
	if out.Repos == nil || len(out.Repos) != 0 {
		t.Errorf("repos = %v; want []", out.Repos)
	}
	if out.Totals.Items != nil || out.Totals.Pipelines != nil || out.Totals.Issues != nil {
		t.Errorf("totals = %+v; want null blocks with no repo", out.Totals)
	}
	if out.GeneratedAt != "2026-12-16T12:00:00Z" {
		t.Errorf("generatedAt = %q", out.GeneratedAt)
	}
}

func TestDashboardStats_FolderNotFound(t *testing.T) {
	stubStatsSeams(t)
	good := statsRepo(t)
	statsRuns(t, good, history.RunRecord{Skill: "plan", Branch: "b", StartedAt: "t1"})
	missing := filepath.Join(t.TempDir(), "gone")
	out := DashboardStats([]string{missing, good}, statsNow)
	row := statsRepoRow(t, out, missing)
	if row.Error == nil || *row.Error != "Folder not found." || row.Stats != nil {
		t.Errorf("missing row = %+v; want error Folder not found. and null stats", row)
	}
	if out.Totals.Pipelines == nil || out.Totals.Pipelines.Plan != 1 {
		t.Errorf("totals pipelines = %+v; want the good repo only", out.Totals.Pipelines)
	}
}

func TestDashboardStats_PipelineKey(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsRuns(t, root,
		// Two ship rows with one started_at and two branches: 2 runs.
		history.RunRecord{Skill: "ship", Branch: "a", StartedAt: "2026-12-01T10:00:00Z"},
		history.RunRecord{Skill: "ship", Branch: "b", StartedAt: "2026-12-01T10:00:00Z"},
		// A first-fail row and a done row of one run: 1 run. Only the done
		// row holds phases and issues.
		history.RunRecord{Skill: "ship", Branch: "c", StartedAt: "2026-12-02T10:00:00Z", Outcome: "failed"},
		history.RunRecord{Skill: "ship", Branch: "c", StartedAt: "2026-12-02T10:00:00Z", Outcome: "completed",
			Phases: []history.Phase{{Name: "execute", DurationMs: 1000}}, Issues: &history.Issues{Found: 3, Fixed: 2, LeftOpen: 1}},
		// Two old rows with no started_at: each counts alone.
		history.RunRecord{Skill: "ship", Branch: "d"},
		history.RunRecord{Skill: "ship", Branch: "d"},
		// Plan rows: the same key twice is 1 run.
		history.RunRecord{Skill: "plan", Branch: "a", StartedAt: "2026-12-03T10:00:00Z"},
		history.RunRecord{Skill: "plan", Branch: "a", StartedAt: "2026-12-03T10:00:00Z"},
		history.RunRecord{Skill: "harden", Branch: "a", StartedAt: "2026-12-03T10:00:00Z"},
	)
	out := DashboardStats([]string{root}, statsNow)
	if got := *out.Totals.Pipelines; got != (DashboardStatsPipelines{Ship: 5, Plan: 1}) {
		t.Errorf("pipelines = %+v; want ship 5, plan 1", got)
	}
	if len(out.Totals.Phases) != 1 || out.Totals.Phases[0].Runs != 1 {
		t.Errorf("phases = %+v; want one execute row of 1 run", out.Totals.Phases)
	}
	if out.Totals.Issues.Runs != 1 {
		t.Errorf("issues runs = %d; want 1", out.Totals.Issues.Runs)
	}
}

func TestDashboardStats_WorktreeCountsOnce(t *testing.T) {
	stubStatsSeams(t)
	main := statsRepo(t)
	statsRuns(t, main, history.RunRecord{Skill: "ship", Branch: "a", StartedAt: "t1"})
	if err := os.MkdirAll(filepath.Join(main, paths.DataDir, paths.RunsSubdir), 0o755); err != nil {
		t.Fatal(err)
	}
	linked := statsRepo(t)
	if err := os.Symlink(filepath.Join(main, paths.DataDir, paths.RunsSubdir), filepath.Join(linked, paths.DataDir, paths.RunsSubdir)); err != nil {
		t.Fatal(err)
	}
	out := DashboardStats([]string{linked, main}, statsNow)
	if len(out.Repos) != 1 || out.Repos[0].Root != main {
		t.Fatalf("repos = %+v; want one row for the main root", out.Repos)
	}
	if out.Totals.Pipelines.Ship != 1 {
		t.Errorf("ship = %d; want 1", out.Totals.Pipelines.Ship)
	}
}

func TestDashboardStats_Phases(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsRuns(t, root,
		history.RunRecord{Skill: "plan", Phases: []history.Phase{{Name: "plan", DurationMs: 100}}},
		history.RunRecord{Skill: "plan", Phases: []history.Phase{{Name: "plan", DurationMs: 300, WaitMs: ms(100)}}},
		history.RunRecord{Skill: "plan", Phases: []history.Phase{{Name: "plan", DurationMs: 600, WaitMs: ms(400)}}},
		history.RunRecord{Skill: "ship", Phases: []history.Phase{{Name: "execute", DurationMs: 50}}},
	)
	out := DashboardStats([]string{root}, statsNow)
	want := []DashboardStatsPhase{
		{Name: "plan", Runs: 3, AverageMs: 333, MedianMs: 300, Split: &DashboardStatsSplit{Runs: 2, AverageWorkMs: 200, MedianWorkMs: 200, AverageWaitMs: 250, MedianWaitMs: 250}},
		{Name: "execute", Runs: 1, AverageMs: 50, MedianMs: 50},
	}
	if !reflect.DeepEqual(out.Totals.Phases, want) {
		t.Errorf("phases = %+v; want %+v", out.Totals.Phases, want)
	}
}

func TestDashboardStats_Issues(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsRuns(t, root,
		history.RunRecord{Skill: "ship", Issues: &history.Issues{Found: 10, Fixed: 8, LeftOpen: 2}},
		history.RunRecord{Skill: "ship", Issues: &history.Issues{Found: 20, Fixed: 10, LeftOpen: 10}},
		history.RunRecord{Skill: "ship", Issues: &history.Issues{Found: 60, Fixed: 50, LeftOpen: 10}},
		history.RunRecord{Skill: "ship"},
	)
	got := DashboardStats([]string{root}, statsNow).Totals.Issues
	want := DashboardStatsIssues{Runs: 3, Found: &DashboardStatsSample{30, 20}, Fixed: &DashboardStatsSample{23, 10}, LeftOpen: &DashboardStatsSample{7, 10}}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("issues = %+v; want %+v", *got, want)
	}
}

func TestDashboardStats_Totals(t *testing.T) {
	stubStatsSeams(t)
	a, b := statsRepo(t), statsRepo(t)
	// Ages 75, 45 and 15 days in a; 5 days in b.
	statsItem(t, a, items.KindDeferred, "a1", "high", "2026-10-02T12:00:00Z", statsNow)
	statsItem(t, a, items.KindDeferred, "a2", "critical", "2026-11-01T12:00:00Z", statsNow)
	statsItem(t, a, items.KindDeferred, "a3", "low", "2026-12-01T12:00:00Z", statsNow)
	statsItem(t, b, items.KindDeferred, "b1", "high", "2026-12-11T12:00:00Z", statsNow)
	statsRuns(t, a, history.RunRecord{Skill: "ship", StartedAt: "1"}, history.RunRecord{Skill: "plan", StartedAt: "2"})
	statsRuns(t, b, history.RunRecord{Skill: "ship", StartedAt: "3"})
	// git history only in a: b has an empty log but its folder is ignored.
	statsItemsIgnored = func(root string) (bool, error) { return root == b, nil }

	out := DashboardStats([]string{a, b}, statsNow)
	it := out.Totals.Items
	if it.Open != 4 || it.OpenOver30Days != 2 {
		t.Errorf("open = %d, over 30 = %d; want 4 and 2", it.Open, it.OpenOver30Days)
	}
	if it.MedianAgeDays == nil || *it.MedianAgeDays != 30 {
		t.Errorf("median age = %v; want 30 (pooled 5, 15, 45, 75)", it.MedianAgeDays)
	}
	if !it.HistoryAvailable || it.Recorded == nil || *it.Recorded != 3 || *it.Closed != 0 || *it.ClosedPercent != 0 {
		t.Errorf("history = %v recorded %v closed %v; want the 3 items of a only", it.HistoryAvailable, it.Recorded, it.Closed)
	}
	var high []string
	for _, h := range it.OldestHigh {
		high = append(high, h.Repo+"/"+strings.TrimPrefix(h.Title, "Title of "))
	}
	if want := []string{filepath.Base(a) + "/a1", filepath.Base(a) + "/a2", filepath.Base(b) + "/b1"}; !reflect.DeepEqual(high, want) {
		t.Errorf("oldest high = %v; want %v", high, want)
	}
	if *out.Totals.Pipelines != (DashboardStatsPipelines{Ship: 2, Plan: 1}) {
		t.Errorf("pipelines = %+v; want ship 2, plan 1", *out.Totals.Pipelines)
	}
	rowB := statsRepoRow(t, out, b)
	if rowB.Stats.Items.HistoryAvailable || rowB.Stats.Items.Recorded != nil {
		t.Errorf("b items = %+v; want no history", rowB.Stats.Items)
	}
}

// TestDashboardStats_PhasesDamaged checks that a phase with no name is left
// out and that a wait over the duration gives a work time of 0.
func TestDashboardStats_PhasesDamaged(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsRuns(t, root,
		history.RunRecord{Skill: "ship", Phases: []history.Phase{{Name: "", DurationMs: 999}, {Name: "review", DurationMs: 100, WaitMs: ms(250)}}},
	)
	out := DashboardStats([]string{root}, statsNow)
	want := []DashboardStatsPhase{
		{Name: "review", Runs: 1, AverageMs: 100, MedianMs: 100, Split: &DashboardStatsSplit{Runs: 1, AverageWorkMs: 0, MedianWorkMs: 0, AverageWaitMs: 250, MedianWaitMs: 250}},
	}
	if !reflect.DeepEqual(out.Totals.Phases, want) {
		t.Errorf("phases = %+v; want %+v", out.Totals.Phases, want)
	}
}

// TestDashboardStats_ItemEdgeCases checks a severity in upper case, the id
// tie-break of equal created times, and an item whose created time does not
// parse: it counts as open but is left out of the ages and the oldest list.
func TestDashboardStats_ItemEdgeCases(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	const created = "2026-11-01T00:00:00Z"
	statsListItems = func(string, string) ([]items.Group, []string, error) {
		return []items.Group{
			{Root: items.Item{ID: "20261101T000000Z-bbbbbb", Kind: items.KindDeferred, Severity: "HIGH", Created: created, Body: "b"}},
			{Root: items.Item{ID: "20261101T000000Z-aaaaaa", Kind: items.KindDeferred, Severity: "critical", Created: created, Body: "a"}},
			{Root: items.Item{ID: "20261101T000000Z-cccccc", Kind: items.KindDeferred, Severity: "high", Created: "not a date", Body: "c"}},
		}, nil, nil
	}
	it := DashboardStats([]string{root}, statsNow).Totals.Items
	if it.Open != 3 {
		t.Errorf("open = %d; want 3", it.Open)
	}
	// 2026-11-01T00:00Z to 2026-12-16T12:00Z is 45.5 days: 45 full days.
	if it.MedianAgeDays == nil || *it.MedianAgeDays != 45 || it.OpenOver30Days != 2 {
		t.Errorf("median age %v, over 30 days %d; want 45 and 2", it.MedianAgeDays, it.OpenOver30Days)
	}
	var ids []string
	for _, h := range it.OldestHigh {
		ids = append(ids, h.ID)
	}
	if want := []string{"20261101T000000Z-aaaaaa", "20261101T000000Z-bbbbbb"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("oldest high = %v; want %v", ids, want)
	}
}

// TestStatsPercent pins the half-up rounding of statsPercent.
func TestStatsPercent(t *testing.T) {
	for _, tc := range []struct{ part, whole, want int }{
		{0, 5, 0}, {1, 8, 13}, {1, 200, 1}, {1, 3, 33}, {2, 3, 67}, {1, 2, 50}, {5, 5, 100},
	} {
		if got := statsPercent(tc.part, tc.whole); got != tc.want {
			t.Errorf("statsPercent(%d, %d) = %d; want %d", tc.part, tc.whole, got, tc.want)
		}
	}
}

// TestStatsParseGitLog_DamagedInput checks the lines that statsParseGitLog
// skips: the lines after a commit date that does not parse, a line with no
// TAB, a status other than A or D, a name that is not an item id, and paths
// outside the item folder. CRLF line ends are read like LF ones.
func TestStatsParseGitLog_DamagedInput(t *testing.T) {
	const dir = paths.ItemsRelDir + "/"
	log := strings.Join([]string{
		"\x00not a date",
		"A\t" + dir + "20261101T000000Z-aaaaaa.md", // no valid date: dropped
		"\x002026-12-01T10:00:00+01:00",
		"",
		"A\t" + dir + "20261101T000000Z-bbbbbb.md",
		"no tab here",
		"M\t" + dir + "20261101T000000Z-cccccc.md",
		"R100\t" + dir + "20261101T000000Z-dddddd.md\t" + dir + "20261101T000000Z-eeeeee.md",
		"A\t" + dir + "not-an-id.md",
		"A\tother/20261101T000000Z-ffffff.md",
		"\x002026-12-02T00:00:00Z",
		"D\t" + dir + "20261101T000000Z-bbbbbb.md",
		"\x00also bad",
		"D\t" + dir + "20261101T000000Z-gggggg.md", // no valid date: dropped
	}, "\r\n")
	want := map[string][]statsGitEvent{
		"20261101T000000Z-bbbbbb": {
			{added: true, at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
			{added: false, at: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)},
		},
	}
	if got := statsParseGitLog(log); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v; want %+v", got, want)
	}
}

func TestDashboardStats_OldestHighFive(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	for i := 0; i < 7; i++ {
		statsItem(t, root, items.KindDeferred, fmt.Sprintf("k%d", i), "high", fmt.Sprintf("2026-11-%02dT00:00:00Z", 10-i), statsNow.Add(time.Duration(i)*time.Second))
	}
	statsItem(t, root, items.KindDeferred, "old-medium", "medium", "2026-01-01T00:00:00Z", statsNow)
	got := DashboardStats([]string{root}, statsNow).Totals.Items.OldestHigh
	var keys []string
	for _, h := range got {
		keys = append(keys, strings.TrimPrefix(h.Title, "Title of "))
	}
	if want := []string{"k6", "k5", "k4", "k3", "k2"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("oldest high = %v; want %v", keys, want)
	}
	// 2026-11-04T00:00Z to 2026-12-16T12:00Z is 42.5 days: 42 full days.
	if got[0].AgeDays != 42 {
		t.Errorf("age of k6 = %d; want 42", got[0].AgeDays)
	}
}

func TestDashboardStats_Weeks(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	open := statsItem(t, root, items.KindDeferred, "open", "", "2026-12-14T00:00:00Z", statsNow)
	// now is Sunday 2026-12-20; the last week starts on Monday 2026-12-14.
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	log := strings.Join([]string{
		"\x002026-12-14T00:00:00Z",
		"",
		"A\t.sdlc-v2/items/" + open + ".md",
		"\x002026-12-14T01:00:00+02:00", // 2026-12-13T23:00Z: the week before
		"",
		"D\t.sdlc-v2/items/20261101T000000Z-aaaaaa.md",
		"\x002026-11-01T00:00:00Z",
		"",
		"A\t.sdlc-v2/items/20261101T000000Z-aaaaaa.md",
		"A\t.sdlc-v2/items/sub/20261101T000000Z-bbbbbb.md",
		"A\tother/20261101T000000Z-cccccc.md",
		"\x002026-01-02T00:00:00Z",
		"",
		"D\t.sdlc-v2/items/20260101T000000Z-dddddd.md",
		"\x002026-01-01T00:00:00Z",
		"",
		"A\t.sdlc-v2/items/20260101T000000Z-dddddd.md",
	}, "\n")
	statsGitLog = func(string, []string, execx.Options) (string, error) { return log, nil }
	it := DashboardStats([]string{root}, now).Totals.Items
	if len(it.Weeks) != statsWeeks {
		t.Fatalf("weeks = %d; want %d", len(it.Weeks), statsWeeks)
	}
	if it.Weeks[0].WeekStart != "2026-09-28" || it.Weeks[11].WeekStart != "2026-12-14" {
		t.Errorf("weeks from %s to %s; want 2026-09-28 to 2026-12-14", it.Weeks[0].WeekStart, it.Weeks[11].WeekStart)
	}
	for _, w := range it.Weeks {
		d, err := time.Parse(time.DateOnly, w.WeekStart)
		if err != nil || d.Weekday() != time.Monday {
			t.Errorf("week %s is not a Monday", w.WeekStart)
		}
	}
	if it.Weeks[11] != (DashboardStatsWeek{WeekStart: "2026-12-14", Opened: 1, Closed: 0}) {
		t.Errorf("last week = %+v; want 1 opened", it.Weeks[11])
	}
	if it.Weeks[10].Closed != 1 {
		t.Errorf("week %s closed = %d; want 1 (the +02:00 date is 23:00Z on Sunday)", it.Weeks[10].WeekStart, it.Weeks[10].Closed)
	}
	// 2026-11-01 is a Sunday: the week of Monday 2026-10-26. The paths in a
	// sub folder and outside the item folder do not count.
	if it.Weeks[4] != (DashboardStatsWeek{WeekStart: "2026-10-26", Opened: 1}) {
		t.Errorf("week 4 = %+v; want 2026-10-26 with 1 opened", it.Weeks[4])
	}
	// recorded: 1 open + 2 closed (one before the 12 weeks).
	if *it.Recorded != 3 || *it.Closed != 2 || *it.ClosedPercent != 67 {
		t.Errorf("recorded %d closed %d percent %d; want 3, 2, 67", *it.Recorded, *it.Closed, *it.ClosedPercent)
	}
}

func TestDashboardStats_GitLogBound(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	var gotCmd string
	var gotArgs []string
	var gotOpt execx.Options
	statsGitLog = func(cmd string, args []string, opt execx.Options) (string, error) {
		gotCmd, gotArgs, gotOpt = cmd, args, opt
		return "", nil
	}
	DashboardStats([]string{root}, statsNow)
	wantArgs := []string{"log", "--diff-filter=AD", "--no-renames", "--name-status", "--format=%x00%cI", "--", paths.ItemsRelDir}
	if gotCmd != "git" || !reflect.DeepEqual(gotArgs, wantArgs) || gotOpt.Dir != root {
		t.Errorf("git call = %s %v in %s; want git %v in %s", gotCmd, gotArgs, gotOpt.Dir, wantArgs, root)
	}
	if gotOpt.MaxBytes != statsGitLogMaxBytes {
		t.Errorf("MaxBytes = %d; want %d", gotOpt.MaxBytes, statsGitLogMaxBytes)
	}
	statsGitLog = func(string, []string, execx.Options) (string, error) {
		return "", fmt.Errorf("execx: git: %w", execx.ErrOutputCap)
	}
	row := DashboardStats([]string{root}, statsNow).Repos[0]
	if !reflect.DeepEqual(row.Warnings, []string{"Item history not read: git log output is over 4 MiB."}) {
		t.Errorf("warnings = %v", row.Warnings)
	}
}

// statsExitError returns a real *exec.ExitError.
func statsExitError(t *testing.T) *exec.ExitError {
	t.Helper()
	err := exec.Command("sh", "-c", "exit 3").Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("no exit error: %v", err)
	}
	return exitErr
}

func TestDashboardStats_GitFailures(t *testing.T) {
	exitErr := statsExitError(t)
	cases := []struct {
		name    string
		log     error
		ignored bool
		ignErr  error
		want    string
	}{
		{"git not installed", fmt.Errorf("execx: git log: %w", &exec.Error{Name: "git", Err: exec.ErrNotFound}), false, nil,
			"Item history not read: git not found."},
		{"not a git repository", fmt.Errorf("execx: git log: %w: %s", exitErr, "fatal: not a git repository (or any of the parent directories): .git\nsecond line"), false, nil,
			"Item history not read: fatal: not a git repository (or any of the parent directories): .git."},
		{"output over 4 MiB", fmt.Errorf("execx: git: %w", execx.ErrOutputCap), false, nil,
			"Item history not read: git log output is over 4 MiB."},
		{"git ignores the item folder", nil, true, nil,
			"Item history not read: git ignores the item folder."},
		{"the ignore check fails", nil, false, errors.New("gitx: check-ignore: exit 128: boom"),
			"Item history not read: the ignore check failed: gitx: check-ignore: exit 128: boom."},
		{"ignore check finds no git", nil, false, fmt.Errorf("gitx: %w", &exec.Error{Name: "git", Err: exec.ErrNotFound}),
			"Item history not read: git not found."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubStatsSeams(t)
			root := statsRepo(t)
			statsItem(t, root, items.KindDeferred, "k", "high", "2026-12-01T00:00:00Z", statsNow)
			statsRuns(t, root, history.RunRecord{Skill: "ship", StartedAt: "1"})
			statsGitLog = func(string, []string, execx.Options) (string, error) {
				return "A\t.sdlc-v2/items/20261201T000000Z-aaaaaa.md", tc.log
			}
			statsItemsIgnored = func(string) (bool, error) { return tc.ignored, tc.ignErr }
			out := DashboardStats([]string{root}, statsNow)
			row := out.Repos[0]
			if !reflect.DeepEqual(row.Warnings, []string{tc.want}) {
				t.Errorf("warnings = %q; want [%q]", row.Warnings, tc.want)
			}
			it := row.Stats.Items
			if it.HistoryAvailable || it.Recorded != nil || len(it.Weeks) != 0 {
				t.Errorf("items = %+v; want no history", it)
			}
			if it.Open != 1 || len(it.OldestHigh) != 1 || row.Stats.Pipelines.Ship != 1 || row.Error != nil {
				t.Errorf("other blocks: items %+v pipelines %+v error %v; want them shown", it, row.Stats.Pipelines, row.Error)
			}
		})
	}
}

func TestDashboardStats_ItemReadError(t *testing.T) {
	stubStatsSeams(t)
	a, b := statsRepo(t), statsRepo(t)
	statsItem(t, b, items.KindDeferred, "k", "", "2026-12-01T00:00:00Z", statsNow)
	statsListItems = func(root, kind string) ([]items.Group, []string, error) {
		if root == a {
			return nil, nil, errors.New("read dir: permission denied")
		}
		return items.List(root, kind)
	}
	out := DashboardStats([]string{a, b}, statsNow)
	rowA := statsRepoRow(t, out, a)
	if rowA.Error == nil || *rowA.Error != "Item files not read: read dir: permission denied." {
		t.Errorf("a error = %v", rowA.Error)
	}
	if rowA.Stats == nil || rowA.Stats.Items != nil || rowA.Stats.Pipelines == nil {
		t.Errorf("a stats = %+v; want items null and the other blocks shown", rowA.Stats)
	}
	if out.Totals.Items == nil || out.Totals.Items.Open != 1 {
		t.Errorf("totals items = %+v; want b only", out.Totals.Items)
	}
	if statsRepoRow(t, out, b).Error != nil {
		t.Error("b has an error; want none")
	}
}

func TestDashboardStats_ItemFileSkipped(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsItem(t, root, items.KindDeferred, "k", "", "2026-12-01T00:00:00Z", statsNow)
	bad := filepath.Join(items.Dir(root), "20261201T000000Z-abcdef.md")
	if err := os.WriteFile(bad, []byte("no header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	row := DashboardStats([]string{root}, statsNow).Repos[0]
	if len(row.Warnings) != 1 || !strings.HasPrefix(row.Warnings[0], "Item file skipped: ") || !strings.HasSuffix(row.Warnings[0], ".") {
		t.Errorf("warnings = %q; want one Item file skipped warning", row.Warnings)
	} else if strings.HasSuffix(row.Warnings[0], "..") {
		t.Errorf("warning %q ends with two periods", row.Warnings[0])
	}
	if row.Stats.Items.Open != 1 {
		t.Errorf("open = %d; want 1", row.Stats.Items.Open)
	}
}

func TestDashboardStats_RunsReadError(t *testing.T) {
	stubStatsSeams(t)
	root := statsRepo(t)
	statsReadRuns = func(string, int) ([]history.RunRecord, error) {
		return nil, errors.New("runs.jsonl: input/output error")
	}
	out := DashboardStats([]string{root}, statsNow)
	row := out.Repos[0]
	if row.Error == nil || *row.Error != "Run history not read: runs.jsonl: input/output error." {
		t.Errorf("error = %v", row.Error)
	}
	s := row.Stats
	if s == nil || s.Pipelines != nil || s.Issues != nil || s.Phases == nil || len(s.Phases) != 0 || s.Items == nil {
		t.Errorf("stats = %+v; want pipelines and issues null, phases [], items shown", s)
	}
	if out.Totals.Pipelines != nil {
		t.Errorf("totals pipelines = %+v; want null with no readable runs", out.Totals.Pipelines)
	}
}

func TestDashboardStats_RunsMax(t *testing.T) {
	stubStatsSeams(t)
	var gotN int
	real := statsReadRuns
	statsReadRuns = func(dir string, n int) ([]history.RunRecord, error) {
		gotN = n
		return real(dir, n)
	}
	for _, tc := range []struct {
		rows      int
		wantShip  int
		wantPlans int
	}{
		{statsRunsMax, 1, statsRunsMax - 1},
		{statsRunsMax + 1, 0, statsRunsMax},
	} {
		root := statsRepo(t)
		var sb strings.Builder
		// The oldest row is the only ship row.
		for i := 0; i < tc.rows; i++ {
			skill := "plan"
			if i == 0 {
				skill = "ship"
			}
			fmt.Fprintf(&sb, `{"ts":"t","skill":%q,"branch":"b","outcome":"completed","duration_ms":1,"started_at":"s%d"}`+"\n", skill, i)
		}
		dir := paths.HistoryDir(root)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(history.NewFileWriter(dir).RunsPath(), []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		got := *DashboardStats([]string{root}, statsNow).Totals.Pipelines
		if got.Ship != tc.wantShip || got.Plan != tc.wantPlans {
			t.Errorf("%d rows: pipelines %+v; want ship %d plan %d", tc.rows, got, tc.wantShip, tc.wantPlans)
		}
		if gotN != statsRunsMax {
			t.Errorf("n = %d; want %d", gotN, statsRunsMax)
		}
	}
}

func TestDashboardStats_UsageReadError(t *testing.T) {
	stubStatsSeams(t)
	statsPluginSkills(t, map[string]string{"plan": statsSkillMD("Plan it.")})
	a, b := statsRepo(t), statsRepo(t)
	if err := history.AppendUsage(b, history.UsageRecord{Timestamp: "2026-12-10T00:00:00Z", Skill: "plan", StartedBy: "user"}); err != nil {
		t.Fatal(err)
	}
	real := statsReadUsage
	statsReadUsage = func(root string) ([]history.UsageRecord, []string, error) {
		if root == a {
			return nil, nil, errors.New("usage.jsonl: permission denied")
		}
		return real(root)
	}
	out := DashboardStats([]string{a, b}, statsNow)
	sa := statsRepoRow(t, out, a).Stats.Skills
	if sa.Error == nil || *sa.Error != "Usage log not read: usage.jsonl: permission denied." || len(sa.Rows) != 0 {
		t.Errorf("a skills = %+v; want the cause and no rows", sa)
	}
	if statsRepoRow(t, out, a).Error != nil {
		t.Error("a repo error set; want only skills.error")
	}
	tot := out.Totals.Skills
	if tot.Error != nil || len(tot.Rows) != 1 || tot.Rows[0].ByUser != 1 {
		t.Errorf("totals skills = %+v; want the rows of b", tot)
	}
}

func TestDashboardStats_SkillRows(t *testing.T) {
	stubStatsSeams(t)
	long := strings.Repeat("word ", 40) + "end. Second sentence."
	statsPluginSkills(t, map[string]string{
		"plan":   statsSkillMD("Use when writing a plan. Triggers on: plan."),
		"commit": statsSkillMD(long),
		"jira":   statsSkillMD("Jira work"),
	})
	root := statsRepo(t)
	for _, u := range []history.UsageRecord{
		{Timestamp: "2026-12-12T08:00:00Z", Skill: "plan", StartedBy: "user", Session: "s1"},
		{Timestamp: "2026-12-11T08:00:00Z", Skill: "sdlc:plan", StartedBy: "skill"},
		{Timestamp: "2026-12-13T08:00:00Z", Skill: "commit", StartedBy: "skill"},
		{Timestamp: "2026-12-01T08:00:00Z", Skill: "other-plugin", StartedBy: "user"},
		// A known skill with an unknown or empty starter is not counted and
		// does not set recordedSince.
		{Timestamp: "2026-11-01T08:00:00Z", Skill: "plan", StartedBy: "robot"},
		{Timestamp: "2026-10-01T08:00:00Z", Skill: "commit", StartedBy: ""},
	} {
		if err := history.AppendUsage(root, u); err != nil {
			t.Fatal(err)
		}
	}
	s := DashboardStats([]string{root}, statsNow).Totals.Skills
	if s.RecordedSince == nil || *s.RecordedSince != "2026-12-11" {
		t.Errorf("recordedSince = %v; want 2026-12-11", s.RecordedSince)
	}
	wantAbout := statsTruncate(strings.Repeat("word ", 40)+"end.", 120)
	want := []DashboardStatsSkillRow{
		{Name: "commit", About: wantAbout, BySkill: 1},
		{Name: "jira", About: "Jira work"},
		{Name: "plan", About: "Use when writing a plan.", ByUser: 1, BySkill: 1},
	}
	if !reflect.DeepEqual(s.Rows, want) {
		t.Errorf("rows = %+v; want %+v", s.Rows, want)
	}
	if n := utf8.RuneCountInString(s.Rows[0].About); n != 120 || !strings.HasSuffix(s.Rows[0].About, "…") {
		t.Errorf("about = %d runes %q; want 120 ending with …", n, s.Rows[0].About)
	}
}

func TestDashboardStats_PluginNotFound(t *testing.T) {
	stubStatsSeams(t)
	t.Setenv("CLAUDE_PLUGIN_ROOT", filepath.Join(t.TempDir(), "missing"))
	root := statsRepo(t)
	statsRuns(t, root, history.RunRecord{Skill: "ship", StartedAt: "1"})
	out := DashboardStats([]string{root}, statsNow)
	for _, s := range []DashboardStatsSkills{out.Totals.Skills, out.Repos[0].Stats.Skills} {
		if s.Error == nil || !strings.HasPrefix(*s.Error, "Plugin skills not read: ") || s.Rows == nil || len(s.Rows) != 0 {
			t.Errorf("skills = %+v; want the cause and []", s)
		}
	}
	if out.Totals.Pipelines.Ship != 1 {
		t.Error("pipelines hidden; want the other blocks shown")
	}
}

func TestDashboardStats_SkillHead(t *testing.T) {
	stubStatsSeams(t)
	// fill makes a SKILL.md whose description line ends with its line end at
	// byte end (1-based).
	fill := func(end int) string {
		head := "---\nname: x\n"
		pre := "description: \""
		post := "\"\n"
		n := end - len(head) - len(pre) - len(post)
		return head + pre + "A" + strings.Repeat("b", n-1) + post + "---\n"
	}
	at := fill(statsSkillHeadBytes)
	after := fill(statsSkillHeadBytes + 1)
	if len(at) < statsSkillHeadBytes || at[statsSkillHeadBytes-1] != '\n' {
		t.Fatal("bad fixture")
	}
	statsPluginSkills(t, map[string]string{"at": at, "after": after, "broken": statsSkillMD("Fine.")})
	statsReadSkillHead = func(path string, max int64) ([]byte, error) {
		if max != statsSkillHeadBytes {
			t.Errorf("max = %d; want %d", max, statsSkillHeadBytes)
		}
		if filepath.Base(filepath.Dir(path)) == "broken" {
			return nil, errors.New("open SKILL.md: permission denied")
		}
		return statsReadHead(path, max)
	}
	root := statsRepo(t)
	row := DashboardStats([]string{root}, statsNow).Repos[0]
	about := map[string]string{}
	for _, r := range row.Stats.Skills.Rows {
		about[r.Name] = r.About
	}
	if len(row.Stats.Skills.Rows) != 3 {
		t.Fatalf("rows = %+v; want 3", row.Stats.Skills.Rows)
	}
	if !strings.HasPrefix(about["at"], "Abbb") {
		t.Errorf("at about = %q; want the description", about["at"])
	}
	if about["after"] != "" || about["broken"] != "" {
		t.Errorf("after %q broken %q; want empty", about["after"], about["broken"])
	}
	want := []string{
		"Skill description not read: after: no description in the first 8192 bytes.",
		"Skill description not read: broken: open SKILL.md: permission denied.",
	}
	if !reflect.DeepEqual(row.Warnings, want) {
		t.Errorf("warnings = %q; want %q", row.Warnings, want)
	}
}

func TestDashboardStats_CausesMasked(t *testing.T) {
	token := "ghp_" + strings.Repeat("A1b2C3", 6)
	long := strings.Repeat("x", 501)
	for _, cause := range []string{"token " + token, long} {
		t.Run(cause[:5], func(t *testing.T) {
			stubStatsSeams(t)
			statsPluginSkills(t, map[string]string{"plan": statsSkillMD("Plan.")})
			a, b := statsRepo(t), statsRepo(t)
			statsListItems = func(root, kind string) ([]items.Group, []string, error) {
				if root == a {
					return nil, nil, errors.New(cause)
				}
				return nil, []string{cause}, nil
			}
			statsReadRuns = func(string, int) ([]history.RunRecord, error) { return nil, errors.New(cause) }
			statsReadUsage = func(string) ([]history.UsageRecord, []string, error) { return nil, nil, errors.New(cause) }
			exitErr := statsExitError(t)
			statsGitLog = func(_ string, _ []string, opt execx.Options) (string, error) {
				if opt.Dir == b {
					return "", fmt.Errorf("execx: git log: %w: %s", exitErr, cause)
				}
				return "", nil
			}
			statsReadSkillHead = func(string, int64) ([]byte, error) { return nil, errors.New(cause) }
			out := DashboardStats([]string{a, b}, statsNow)

			rowA, rowB := statsRepoRow(t, out, a), statsRepoRow(t, out, b)
			sites := map[string]string{
				"repo error":    *rowA.Error,
				"skills.error":  *rowA.Stats.Skills.Error,
				"CheckFile":     rowB.Warnings[0],
				"git stderr":    rowB.Warnings[1],
				"SKILL.md read": rowB.Warnings[2],
			}
			// The ignore check error copy site.
			statsGitLog = func(string, []string, execx.Options) (string, error) { return "", nil }
			statsItemsIgnored = func(string) (bool, error) { return false, errors.New(cause) }
			sites["ignore check"] = DashboardStats([]string{b}, statsNow).Repos[0].Warnings[1]
			// The plugin folder copy site: the path of the folder holds the cause.
			if cause != long {
				t.Setenv("CLAUDE_PLUGIN_ROOT", filepath.Join(t.TempDir(), token))
				sites["plugin folder"] = *DashboardStats([]string{b}, statsNow).Totals.Skills.Error
			}
			for site, text := range sites {
				if strings.Contains(text, token) {
					t.Errorf("%s = %q; want the token masked", site, text)
				}
				if cause == long {
					if !strings.Contains(text, strings.Repeat("x", 499)+"…") || strings.Contains(text, strings.Repeat("x", 500)) {
						t.Errorf("%s = %q; want the cause cut to 500 runes with …", site, text)
					}
				} else if !strings.Contains(text, "[token:REDACTED]") {
					t.Errorf("%s = %q; want the mask", site, text)
				}
			}
		})
	}
}

// statsGit runs git in dir with a fixed committer date.
func statsGit(t *testing.T, dir, date string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+date, "GIT_AUTHOR_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// TestDashboardStats_RealGitHistory runs the real git log of the contract in a
// temporary repository: a fake git can pass while the real flags are wrong.
func TestDashboardStats_RealGitHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed: the real git log flags of the contract (--diff-filter=AD --no-renames --name-status) and their output format are not tested")
	}
	stubStatsSeams(t)
	statsGitLog, statsItemsIgnored = execx.Run, gitx.ItemsIgnored
	// The stderr text of git is checked in English, and no config of the
	// machine applies.
	t.Setenv("LC_ALL", "C")
	t.Setenv("LANGUAGE", "C")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	root := statsRepo(t)
	statsGit(t, root, "2026-12-01T10:00:00Z", "init", "-q")
	keep := statsItem(t, root, items.KindDeferred, "keep", "high", "2026-12-01T10:00:00Z", statsNow)
	statsGit(t, root, "2026-12-02T10:00:00Z", "add", "-A")
	statsGit(t, root, "2026-12-02T10:00:00Z", "commit", "-q", "-m", "keep")
	gone := statsItem(t, root, items.KindDeferred, "gone", "", "2026-12-03T10:00:00Z", statsNow.Add(time.Second))
	statsItem(t, root, items.KindLearning, "learning", "", "2026-12-03T10:00:00Z", statsNow.Add(2*time.Second))
	statsGit(t, root, "2026-12-03T10:00:00Z", "add", "-A")
	statsGit(t, root, "2026-12-03T10:00:00Z", "commit", "-q", "-m", "gone and learning")
	if _, err := items.Delete(root, items.KindDeferred, []string{gone}); err != nil {
		t.Fatal(err)
	}
	statsGit(t, root, "2026-12-15T09:00:00+02:00", "add", "-A")
	statsGit(t, root, "2026-12-15T09:00:00+02:00", "commit", "-q", "-m", "close gone")

	row := DashboardStats([]string{root}, statsNow).Repos[0]
	it := row.Stats.Items
	if len(row.Warnings) != 0 || !it.HistoryAvailable {
		t.Fatalf("warnings %q history %v; want the history", row.Warnings, it.HistoryAvailable)
	}
	if it.Open != 1 || *it.Recorded != 2 || *it.Closed != 1 || *it.ClosedPercent != 50 {
		t.Errorf("open %d recorded %d closed %d percent %d; want 1, 2, 1, 50", it.Open, *it.Recorded, *it.Closed, *it.ClosedPercent)
	}
	byWeek := map[string]DashboardStatsWeek{}
	for _, w := range it.Weeks {
		byWeek[w.WeekStart] = w
	}
	if w := byWeek["2026-11-30"]; w.Opened != 2 || w.Closed != 0 {
		t.Errorf("week 2026-11-30 = %+v; want 2 opened (keep and gone; the open learning item does not count)", w)
	}
	if w := byWeek["2026-12-14"]; w.Opened != 0 || w.Closed != 1 {
		t.Errorf("week 2026-12-14 = %+v; want 1 closed", w)
	}
	if len(it.OldestHigh) != 1 || it.OldestHigh[0].ID != keep {
		t.Errorf("oldest high = %+v; want %s", it.OldestHigh, keep)
	}

	// A closed learning item and a closed group with one repeat. The log has
	// no file content, so each deleted file counts as one closed item: the
	// known limit of the one git call of the contract.
	learning := statsItem(t, root, items.KindLearning, "learning-2", "", "2026-12-15T10:00:00Z", statsNow.Add(3*time.Second))
	rep := statsItem(t, root, items.KindDeferred, "rep", "", "2026-12-15T10:00:00Z", statsNow.Add(4*time.Second))
	again, err := items.Create(root, items.Item{Kind: items.KindDeferred, Key: "rep", Created: "2026-12-15T10:00:00Z", Body: "Second text"}, statsNow.Add(5*time.Second))
	if err != nil || again.Item.Parent != rep {
		t.Fatalf("repeat = %+v, %v; want a repeat of %s", again, err, rep)
	}
	statsGit(t, root, "2026-12-15T10:00:00Z", "add", "-A")
	statsGit(t, root, "2026-12-15T10:00:00Z", "commit", "-q", "-m", "learning and rep")
	if _, err := items.Delete(root, items.KindLearning, []string{learning}); err != nil {
		t.Fatal(err)
	}
	if _, err := items.Delete(root, items.KindDeferred, []string{rep}); err != nil {
		t.Fatal(err)
	}
	statsGit(t, root, "2026-12-15T11:00:00Z", "add", "-A")
	statsGit(t, root, "2026-12-15T11:00:00Z", "commit", "-q", "-m", "close learning and rep")

	row = DashboardStats([]string{root}, statsNow).Repos[0]
	it = row.Stats.Items
	// closed: gone, the learning item, the rep root and its repeat.
	if it.Open != 1 || *it.Recorded != 5 || *it.Closed != 4 || *it.ClosedPercent != 80 {
		t.Errorf("with the closed learning and repeat: open %d recorded %d closed %d percent %d; want 1, 5, 4, 80", it.Open, *it.Recorded, *it.Closed, *it.ClosedPercent)
	}
	if w := it.Weeks[statsWeeks-1]; w.WeekStart != "2026-12-14" || w.Opened != 3 || w.Closed != 4 {
		t.Errorf("week 2026-12-14 = %+v; want 3 opened and 4 closed", w)
	}

	// A .gitignore of the data folder: git ignores the item folder.
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(paths.DataDir+"/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	row = DashboardStats([]string{root}, statsNow).Repos[0]
	if row.Stats.Items.HistoryAvailable || !reflect.DeepEqual(row.Warnings, []string{"Item history not read: git ignores the item folder."}) {
		t.Errorf("ignored: history %v warnings %q; want no history and one warning", row.Stats.Items.HistoryAvailable, row.Warnings)
	}

	// A folder that is not a repository: the first stderr line of git.
	plain := statsRepo(t)
	row = DashboardStats([]string{plain}, statsNow).Repos[0]
	if len(row.Warnings) != 1 || !strings.HasPrefix(row.Warnings[0], "Item history not read: fatal: not a git repository") {
		t.Errorf("plain folder warnings = %q; want the git stderr line", row.Warnings)
	}
}
