// This file builds the body of GET /api/stats: the totals of every registered
// repo and one row for each repo. The item block is in dashboard_stats_items.go.
// The stats only read files: no read here writes or deletes a file.

package tools

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

const (
	// statsRunsMax is the number of newest rows read from runs.jsonl.
	statsRunsMax = 10000
	// statsGitLogMaxBytes caps the output of the git log of the item folder.
	statsGitLogMaxBytes = 4 << 20
	// statsSkillHeadBytes is the number of bytes read from the start of each
	// SKILL.md to find its description.
	statsSkillHeadBytes = 8192
	// statsAboutMaxRunes is the length limit of the about text of a skill row.
	statsAboutMaxRunes = 120
)

// Test seams of the reads of one repo.
var (
	statsListItems = items.List
	statsGitLog    = execx.Run // func(cmd string, args []string, opt execx.Options) (string, error)
	statsReadRuns  = func(historyDir string, n int) ([]history.RunRecord, error) {
		return history.NewFileWriter(historyDir).ReadRecentRuns(n)
	}
	statsReadUsage     = history.ReadUsage
	statsItemsIgnored  = gitx.ItemsIgnored
	statsReadSkillHead = statsReadHead
)

// DashboardStatsOut is the body of GET /api/stats. Totals holds the sums of the
// readable repos; each entry of Repos holds the same blocks for one repo.
type DashboardStatsOut struct {
	GeneratedAt string               `json:"generatedAt"`
	Totals      DashboardStatsBlocks `json:"totals"`
	Repos       []DashboardStatsRepo `json:"repos"`
}

// DashboardStatsRepo is one repo row. Error names a read that failed; Stats is
// null only when the repo folder cannot be read at all.
type DashboardStatsRepo struct {
	Root     string                `json:"root"`
	Name     string                `json:"name"`
	Error    *string               `json:"error"`
	Warnings []string              `json:"warnings"`
	Stats    *DashboardStatsBlocks `json:"stats"`
}

// DashboardStatsBlocks holds the five stats blocks. A block with no source is
// null; an empty list is [] and never null.
type DashboardStatsBlocks struct {
	Items     *DashboardStatsItems     `json:"items"`
	Pipelines *DashboardStatsPipelines `json:"pipelines"`
	Skills    DashboardStatsSkills     `json:"skills"`
	Phases    []DashboardStatsPhase    `json:"phases"`
	Issues    *DashboardStatsIssues    `json:"issues"`
}

// DashboardStatsItems is the items block: root items of kind deferred, with
// their repeats. Recorded, Closed and ClosedPercent are null when the git
// history is not available.
type DashboardStatsItems struct {
	HistoryAvailable bool                    `json:"historyAvailable"`
	Recorded         *int                    `json:"recorded"`
	Closed           *int                    `json:"closed"`
	ClosedPercent    *int                    `json:"closedPercent"`
	Open             int                     `json:"open"`
	OpenOver30Days   int                     `json:"openOver30Days"`
	MedianAgeDays    *int                    `json:"medianAgeDays"`
	Weeks            []DashboardStatsWeek    `json:"weeks"`
	OldestHigh       []DashboardStatsOldItem `json:"oldestHigh"`
}

// DashboardStatsWeek is one week of the items block. WeekStart is a Monday.
type DashboardStatsWeek struct {
	WeekStart string `json:"weekStart"`
	Opened    int    `json:"opened"`
	Closed    int    `json:"closed"`
}

// DashboardStatsOldItem is one open item of severity high or critical.
type DashboardStatsOldItem struct {
	ID      string `json:"id"`
	Repo    string `json:"repo"`
	Title   string `json:"title"`
	AgeDays int    `json:"ageDays"`
}

// DashboardStatsPipelines counts one run for each distinct skill, branch and
// start time.
type DashboardStatsPipelines struct {
	Ship int `json:"ship"`
	Plan int `json:"plan"`
}

// DashboardStatsSkills is the skills block. Error holds the cause when the
// plugin folder or usage.jsonl cannot be read; Rows is then empty.
type DashboardStatsSkills struct {
	RecordedSince *string                  `json:"recordedSince"`
	Error         *string                  `json:"error"`
	Rows          []DashboardStatsSkillRow `json:"rows"`
}

// DashboardStatsSkillRow counts the starts of one skill of the plugin.
type DashboardStatsSkillRow struct {
	Name    string `json:"name"`
	About   string `json:"about"`
	ByUser  int    `json:"byUser"`
	BySkill int    `json:"bySkill"`
}

// DashboardStatsPhase is the time of one phase over the rows that hold it.
// Split is null when no row of the phase holds wait_ms.
type DashboardStatsPhase struct {
	Name      string               `json:"name"`
	Runs      int                  `json:"runs"`
	AverageMs int64                `json:"averageMs"`
	MedianMs  int64                `json:"medianMs"`
	Split     *DashboardStatsSplit `json:"split"`
}

// DashboardStatsSplit is the work and wait time of the rows of a phase that
// hold wait_ms.
type DashboardStatsSplit struct {
	Runs          int   `json:"runs"`
	AverageWorkMs int64 `json:"averageWorkMs"`
	MedianWorkMs  int64 `json:"medianWorkMs"`
	AverageWaitMs int64 `json:"averageWaitMs"`
	MedianWaitMs  int64 `json:"medianWaitMs"`
}

// DashboardStatsIssues is the issues block of the ship rows that hold an
// issues field. Found, Fixed and LeftOpen are null when Runs is 0.
type DashboardStatsIssues struct {
	Runs     int                   `json:"runs"`
	Found    *DashboardStatsSample `json:"found"`
	Fixed    *DashboardStatsSample `json:"fixed"`
	LeftOpen *DashboardStatsSample `json:"leftOpen"`
}

// DashboardStatsSample is the average and the median of a count.
type DashboardStatsSample struct {
	Average int `json:"average"`
	Median  int `json:"median"`
}

// statsPlugin is the skill list of the plugin, read once for each call.
type statsPlugin struct {
	names    []string
	about    map[string]string
	err      *string  // the plugin folder cannot be read
	warnings []string // one for each SKILL.md whose description is not read
}

// statsRepoData holds the raw values of one repo, so the totals can pool them.
// Medians and averages of the totals are computed over the pooled values, not
// summed.
type statsRepoData struct {
	items    *statsItemData // nil: the item files are not read
	runs     []history.RunRecord
	runsOK   bool
	usage    []history.UsageRecord
	usageOK  bool
	pipeline DashboardStatsPipelines
}

// DashboardStats builds the stats of roots at now. It returns no error: each
// repo carries its own error, so a failed repo does not hide the others. A
// linked worktree root and its main root give one repo row.
func DashboardStats(roots []string, now time.Time) DashboardStatsOut {
	now = now.UTC()
	plugin := statsLoadPlugin()
	out := DashboardStatsOut{
		GeneratedAt: now.Format(time.RFC3339),
		Repos:       []DashboardStatsRepo{},
	}
	var all []*statsRepoData
	for _, root := range dashboardRepoRoots(roots) {
		row, data := dashboardStatsRepo(root, now, plugin)
		out.Repos = append(out.Repos, row)
		if data != nil {
			all = append(all, data)
		}
	}
	// The totals pool the raw values of every readable repo.
	out.Totals = statsBlocks(all, now, plugin)
	return out
}

// dashboardStatsRepo builds the row of one repo and returns its raw values for
// the totals. The data is nil when the repo folder cannot be read.
func dashboardStatsRepo(root string, now time.Time, plugin statsPlugin) (DashboardStatsRepo, *statsRepoData) {
	row := DashboardStatsRepo{Root: root, Name: filepath.Base(root), Warnings: []string{}}
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		row.Error = statsText("Folder not found.")
		return row, nil
	case err != nil:
		row.Error = statsText("Folder not read: " + statsCause(err) + ".")
		return row, nil
	case !info.IsDir():
		row.Error = statsText("Folder not found.")
		return row, nil
	}

	data := &statsRepoData{}
	var errs []string
	it, warnings, err := dashboardStatsItems(root, row.Name, now)
	row.Warnings = append(row.Warnings, warnings...)
	if err != nil {
		errs = append(errs, "Item files not read: "+statsCause(err)+".")
	} else {
		data.items = &it
	}

	runs, err := statsReadRuns(paths.HistoryDir(root), statsRunsMax)
	if err != nil {
		errs = append(errs, "Run history not read: "+statsCause(err)+".")
	} else {
		data.runs, data.runsOK = runs, true
		data.pipeline = statsPipelines(runs)
	}

	var skillsErr *string
	if plugin.err == nil {
		usage, usageWarnings, err := statsReadUsage(root)
		if err != nil {
			skillsErr = statsText("Usage log not read: " + statsCause(err) + ".")
		} else {
			data.usage, data.usageOK = usage, true
			for _, w := range usageWarnings {
				row.Warnings = append(row.Warnings, "Usage log: "+items.MaskLine(w))
			}
		}
		row.Warnings = append(row.Warnings, plugin.warnings...)
	}

	if len(errs) > 0 {
		row.Error = statsText(strings.Join(errs, " "))
	}
	blocks := statsBlocks([]*statsRepoData{data}, now, plugin)
	if skillsErr != nil {
		blocks.Skills.Error = skillsErr
	}
	row.Stats = &blocks
	return row, data
}

// statsBlocks builds the five blocks over the pooled values of data. A block
// is null when no entry of data has its source.
func statsBlocks(data []*statsRepoData, now time.Time, plugin statsPlugin) DashboardStatsBlocks {
	b := DashboardStatsBlocks{Phases: []DashboardStatsPhase{}}

	var its []*statsItemData
	var runs []history.RunRecord
	var usage []history.UsageRecord
	runsOK, usageOK := false, false
	var pipe DashboardStatsPipelines
	for _, d := range data {
		if d.items != nil {
			its = append(its, d.items)
		}
		if d.runsOK {
			runsOK = true
			runs = append(runs, d.runs...)
			pipe.Ship += d.pipeline.Ship
			pipe.Plan += d.pipeline.Plan
		}
		if d.usageOK {
			usageOK = true
			usage = append(usage, d.usage...)
		}
	}
	if len(its) > 0 {
		items := statsItemsBlock(its, now)
		b.Items = &items
	}
	if runsOK {
		b.Pipelines = &pipe
		b.Phases = statsPhases(runs)
		issues := statsIssues(runs)
		b.Issues = &issues
	}
	b.Skills = statsSkills(plugin, usage, usageOK)
	return b
}

// statsPipelines counts one run for each distinct skill, branch and start time.
// A row with no started_at counts alone: ship writes a first-fail row and a
// done row with the same key for one run.
func statsPipelines(runs []history.RunRecord) DashboardStatsPipelines {
	seen := map[string]bool{}
	var p DashboardStatsPipelines
	for _, r := range runs {
		if r.Skill != "ship" && r.Skill != "plan" {
			continue
		}
		if r.StartedAt != "" {
			key := r.Skill + "\x00" + r.Branch + "\x00" + r.StartedAt
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		if r.Skill == "ship" {
			p.Ship++
		} else {
			p.Plan++
		}
	}
	return p
}

// statsPhases builds one row for each phase name, in order of first
// appearance. Only rows that hold phases count.
func statsPhases(runs []history.RunRecord) []DashboardStatsPhase {
	type acc struct {
		total, work, wait []int64
	}
	var order []string
	byName := map[string]*acc{}
	for _, r := range runs {
		for _, p := range r.Phases {
			if p.Name == "" {
				continue
			}
			a, ok := byName[p.Name]
			if !ok {
				a = &acc{}
				byName[p.Name] = a
				order = append(order, p.Name)
			}
			a.total = append(a.total, p.DurationMs)
			if p.WaitMs != nil {
				a.wait = append(a.wait, *p.WaitMs)
				a.work = append(a.work, max(p.DurationMs-*p.WaitMs, 0))
			}
		}
	}
	out := make([]DashboardStatsPhase, 0, len(order))
	for _, name := range order {
		a := byName[name]
		row := DashboardStatsPhase{Name: name, Runs: len(a.total), AverageMs: statsAverage(a.total), MedianMs: statsMedian(a.total)}
		if len(a.wait) > 0 {
			row.Split = &DashboardStatsSplit{
				Runs:          len(a.wait),
				AverageWorkMs: statsAverage(a.work),
				MedianWorkMs:  statsMedian(a.work),
				AverageWaitMs: statsAverage(a.wait),
				MedianWaitMs:  statsMedian(a.wait),
			}
		}
		out = append(out, row)
	}
	return out
}

// statsIssues builds the issues block from the ship rows with an issues field.
func statsIssues(runs []history.RunRecord) DashboardStatsIssues {
	var found, fixed, left []int64
	for _, r := range runs {
		if r.Skill != "ship" || r.Issues == nil {
			continue
		}
		found = append(found, int64(r.Issues.Found))
		fixed = append(fixed, int64(r.Issues.Fixed))
		left = append(left, int64(r.Issues.LeftOpen))
	}
	out := DashboardStatsIssues{Runs: len(found)}
	if len(found) > 0 {
		out.Found = statsSampleOf(found)
		out.Fixed = statsSampleOf(fixed)
		out.LeftOpen = statsSampleOf(left)
	}
	return out
}

func statsSampleOf(v []int64) *DashboardStatsSample {
	return &DashboardStatsSample{Average: int(statsAverage(v)), Median: int(statsMedian(v))}
}

// statsSkills builds the skills block: one row for each skill of the plugin.
// A usage record of a skill outside the plugin is not counted, nor is its
// session field.
func statsSkills(plugin statsPlugin, usage []history.UsageRecord, usageOK bool) DashboardStatsSkills {
	s := DashboardStatsSkills{Error: plugin.err, Rows: []DashboardStatsSkillRow{}}
	if plugin.err != nil || !usageOK {
		return s
	}
	byUser, bySkill := map[string]int{}, map[string]int{}
	known := map[string]bool{}
	for _, n := range plugin.names {
		known[n] = true
	}
	var since time.Time
	for _, u := range usage {
		name := strings.TrimPrefix(u.Skill, "sdlc:")
		if !known[name] {
			continue
		}
		switch u.StartedBy {
		case history.StartedByUser:
			byUser[name]++
		case history.StartedBySkill:
			bySkill[name]++
		default:
			continue
		}
		if t, err := time.Parse(time.RFC3339, u.Timestamp); err == nil && (since.IsZero() || t.Before(since)) {
			since = t
		}
	}
	if !since.IsZero() {
		s.RecordedSince = statsText(since.UTC().Format(time.DateOnly))
	}
	for _, n := range plugin.names {
		s.Rows = append(s.Rows, DashboardStatsSkillRow{Name: n, About: plugin.about[n], ByUser: byUser[n], BySkill: bySkill[n]})
	}
	return s
}

// statsLoadPlugin lists the skills of the plugin and reads the about text of
// each one. A plugin folder that is not found gives err and no names.
func statsLoadPlugin() statsPlugin {
	p := statsPlugin{about: map[string]string{}}
	dir, known, note := loadDeadRefSkillNames()
	if note != "" {
		p.err = statsText("Plugin skills not read: " + statsCause(errors.New(strings.TrimPrefix(note, "flag and step checks skipped: "))) + ".")
		return p
	}
	for n := range known {
		p.names = append(p.names, n)
	}
	sort.Strings(p.names)
	for _, n := range p.names {
		about, err := statsSkillAbout(filepath.Join(dir, n, "SKILL.md"))
		if err != nil {
			p.warnings = append(p.warnings, "Skill description not read: "+n+": "+statsCause(err)+".")
			continue
		}
		p.about[n] = about
	}
	return p
}

// errStatsNoDescription is the cause of a SKILL.md whose description line does
// not end in the first statsSkillHeadBytes bytes.
var errStatsNoDescription = fmt.Errorf("no description in the first %d bytes", statsSkillHeadBytes)

// statsSkillAbout returns the first sentence of the description of the SKILL.md
// at path, cut to statsAboutMaxRunes runes. Only the first statsSkillHeadBytes
// bytes are read; the description line must end in them.
func statsSkillAbout(path string) (string, error) {
	head, err := statsReadSkillHead(path, statsSkillHeadBytes)
	if err != nil {
		return "", err
	}
	// A head shorter than the limit holds the whole file, so its last line
	// is complete even with no line end.
	whole := len(head) < statsSkillHeadBytes
	sc := bufio.NewScanner(bytes.NewReader(head))
	sc.Buffer(make([]byte, 0, statsSkillHeadBytes), statsSkillHeadBytes+1)
	offset, first := 0, true
	for sc.Scan() {
		line := sc.Text()
		offset += len(line) + 1
		complete := offset <= len(head) || whole
		trimmed := strings.TrimRight(line, "\r")
		if first {
			first = false
			if trimmed != "---" {
				return "", errStatsNoDescription
			}
			continue
		}
		if trimmed == "---" {
			break
		}
		if !strings.HasPrefix(trimmed, "description:") {
			continue
		}
		if !complete {
			return "", errStatsNoDescription
		}
		var meta struct {
			Description string `yaml:"description"`
		}
		if err := yaml.Unmarshal([]byte(trimmed), &meta); err != nil {
			return "", err
		}
		return statsTruncate(statsFirstSentence(meta.Description), statsAboutMaxRunes), nil
	}
	return "", errStatsNoDescription
}

// statsFirstSentence returns s up to and with the first period that ends a
// sentence (a period followed by a space or the end of s).
func statsFirstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// statsReadHead reads at most max bytes from the start of the file at path.
func statsReadHead(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max))
}

// statsCause is the text of err as a stats message copies it: masked, on one
// line, and cut to items.LineMaxRunes runes with "…" at the cut.
func statsCause(err error) string {
	if err == nil {
		return ""
	}
	return items.MaskLine(err.Error())
}

// statsTruncate cuts s to n runes; "…" marks the cut and is part of the limit.
func statsTruncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func statsText(s string) *string { return &s }

func statsInt(n int) *int { return &n }

// statsAverage is the rounded mean of v, 0 for an empty v.
func statsAverage(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	var sum float64
	for _, x := range v {
		sum += float64(x)
	}
	return int64(math.Round(sum / float64(len(v))))
}

// statsMedian is the median of v (the rounded mean of the two middle values
// for an even count), 0 for an empty v. v is not changed.
func statsMedian(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return int64(math.Round((float64(s[m-1]) + float64(s[m])) / 2))
}
