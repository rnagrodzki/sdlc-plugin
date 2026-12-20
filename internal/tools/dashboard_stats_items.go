// This file builds the items block of GET /api/stats: the open items come from
// the item files, the open and close dates from the git log of the item folder.
// The git log needs no new write and also holds the items that other people
// close.

package tools

import (
	"errors"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

const (
	// statsWeeks is the number of weeks of the weekly series.
	statsWeeks = 12
	// statsOldestHighMax is the length of the oldest-items list.
	statsOldestHighMax = 5
	// statsOldDays is the age in days over which an open item counts as old.
	statsOldDays = 30
	// statsTitleMaxRunes is the length limit of the title of an old item.
	statsTitleMaxRunes = 120
	// statsHistoryNotRead starts each warning of an item history that is not
	// read.
	statsHistoryNotRead = "Item history not read: "
	// statsGitNotFound is the warning of a git that is not installed.
	statsGitNotFound = statsHistoryNotRead + "git not found."
)

// statsItemData holds the raw item values of one repo.
type statsItemData struct {
	historyAvailable bool
	recorded, closed int
	opened, closedBy [statsWeeks]int // index 0 is the oldest week
	open, over30     int
	ages             []int64 // age in days of each open item with a valid created time
	high             []statsHighItem
}

// statsHighItem is an open item of severity high or critical.
type statsHighItem struct {
	created time.Time
	row     DashboardStatsOldItem
}

// statsGitEvent is one add or delete of an item file in the git log.
type statsGitEvent struct {
	added bool
	at    time.Time
}

// dashboardStatsItems reads the items of one repo. An item is a root item of
// kind deferred, with its repeats. A directory read error is returned; a git
// failure only gives a warning and no history.
func dashboardStatsItems(root, repoName string, now time.Time) (statsItemData, []string, error) {
	var d statsItemData
	groups, listWarnings, err := statsListItems(root, items.KindDeferred)
	if err != nil {
		return d, nil, err
	}
	warnings := []string{}
	for _, w := range listWarnings {
		warnings = append(warnings, "Item file skipped: "+strings.TrimSuffix(items.MaskLine(w), ".")+".")
	}

	open := map[string]bool{}  // root ids of the open groups
	known := map[string]bool{} // every id of the open groups
	for _, g := range groups {
		d.open++
		open[g.Root.ID] = true
		known[g.Root.ID] = true
		for _, r := range g.Repeats {
			known[r.ID] = true
		}
		created, err := time.Parse(time.RFC3339, g.Root.Created)
		if err != nil {
			continue
		}
		age := int64(max(now.Sub(created), 0) / (24 * time.Hour))
		d.ages = append(d.ages, age)
		if age > statsOldDays {
			d.over30++
		}
		if sev := strings.ToLower(g.Root.Severity); sev == "high" || sev == "critical" {
			d.high = append(d.high, statsHighItem{created: created, row: DashboardStatsOldItem{
				ID:      g.Root.ID,
				Repo:    repoName,
				Title:   statsTruncate(items.MaskLine(statsFirstLine(g.Root.Body)), statsTitleMaxRunes),
				AgeDays: int(age),
			}})
		}
	}
	statsSortHigh(d.high)
	if len(d.high) > statsOldestHighMax {
		d.high = d.high[:statsOldestHighMax]
	}

	events, warning := statsItemHistory(root)
	if warning != "" {
		warnings = append(warnings, warning)
		return d, warnings, nil
	}
	d.historyAvailable = true
	starts := statsWeekStarts(now)
	// week returns the index of the week of t, or -1 before the first week.
	week := func(t time.Time) int {
		for i := statsWeeks - 1; i >= 0; i-- {
			if !t.Before(starts[i]) {
				return i
			}
		}
		return -1
	}
	for id, evs := range events {
		// The newest event says if the file is gone; the oldest add is the
		// open date. The log lists newer commits first, so on a tie the first
		// event is the newer one.
		latest, firstAdd := evs[0], time.Time{}
		for _, e := range evs {
			if e.at.After(latest.at) {
				latest = e
			}
			if e.added && (firstAdd.IsZero() || !e.at.After(firstAdd)) {
				firstAdd = e.at
			}
		}
		// Known limit: the log has no file content, so a deleted file of
		// kind learning, and each deleted repeat of a closed group, count as
		// closed items too. The open side reads the files and has no such
		// error.
		closed := !latest.added && !known[id]
		if !closed && !open[id] {
			// An open file of another kind, an open repeat, or a file that
			// the store refuses.
			continue
		}
		if closed {
			d.closed++
			if i := week(latest.at); i >= 0 {
				d.closedBy[i]++
			}
		}
		if !firstAdd.IsZero() {
			if i := week(firstAdd); i >= 0 {
				d.opened[i]++
			}
		}
	}
	d.recorded = d.open + d.closed
	return d, warnings, nil
}

// statsItemHistory runs the git log of the item folder and returns the events
// of each item id, in log order. A failure gives one warning and no events.
// The log runs before the ignore check, so a missing git or a folder that is
// not a repository names its own cause.
func statsItemHistory(root string) (map[string][]statsGitEvent, string) {
	out, err := statsGitLog("git", []string{"log", "--diff-filter=AD", "--no-renames", "--name-status", "--format=%x00%cI", "--", paths.ItemsRelDir},
		execx.Options{Dir: root, MaxBytes: statsGitLogMaxBytes})
	if err != nil {
		return nil, statsGitWarning(err)
	}
	ignored, err := statsItemsIgnored(root)
	switch {
	case err != nil && errors.Is(err, exec.ErrNotFound):
		return nil, statsGitNotFound
	case err != nil:
		return nil, statsHistoryNotRead + "the ignore check failed: " + statsCause(err) + "."
	case ignored:
		return nil, statsHistoryNotRead + "git ignores the item folder."
	}
	return statsParseGitLog(out), ""
}

// statsGitWarning is the warning of a failed git log.
func statsGitWarning(err error) string {
	var exitErr *exec.ExitError
	switch {
	case errors.Is(err, execx.ErrOutputCap):
		return statsHistoryNotRead + "git log output is over 4 MiB."
	case errors.Is(err, exec.ErrNotFound):
		return statsGitNotFound
	case errors.As(err, &exitErr):
		return statsHistoryNotRead + statsCause(errors.New(statsStderrLine(err, exitErr))) + "."
	default:
		return statsHistoryNotRead + statsCause(err) + "."
	}
}

// statsStderrLine returns the first stderr line that execx.Run put after the
// exit error in the text of err, or the exit error when there is none.
func statsStderrLine(err error, exitErr *exec.ExitError) string {
	msg := err.Error()
	marker := exitErr.Error() + ": "
	if i := strings.Index(msg, marker); i >= 0 {
		rest := strings.TrimSpace(msg[i+len(marker):])
		if line, _, _ := strings.Cut(rest, "\n"); strings.TrimSpace(line) != "" {
			return strings.TrimSpace(line)
		}
	}
	return exitErr.Error()
}

// statsParseGitLog reads the output of the git log. Each commit starts with a
// line of NUL and the committer date; lines "A<TAB>path" and "D<TAB>path"
// follow. Blank lines and paths outside the item folder are skipped.
func statsParseGitLog(out string) map[string][]statsGitEvent {
	events := map[string][]statsGitEvent{}
	var at time.Time
	dated := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "\x00") {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(line[1:]))
			at, dated = t.UTC(), err == nil
			continue
		}
		status, p, ok := strings.Cut(line, "\t")
		if !ok || !dated || (status != "A" && status != "D") {
			continue
		}
		dir, name := path.Split(p)
		if dir != paths.ItemsRelDir+"/" {
			continue
		}
		id, ok := items.IDFromName(name)
		if !ok || !items.ValidID(id) {
			continue
		}
		events[id] = append(events[id], statsGitEvent{added: status == "A", at: at})
	}
	return events
}

// statsWeekStarts returns the Mondays (UTC) of the last statsWeeks weeks,
// oldest first; the last one is the Monday of the week of now.
func statsWeekStarts(now time.Time) [statsWeeks]time.Time {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	back := (int(day.Weekday()) + 6) % 7 // days since Monday
	monday := day.AddDate(0, 0, -back)
	var out [statsWeeks]time.Time
	for i := range out {
		out[i] = monday.AddDate(0, 0, -7*(statsWeeks-1-i))
	}
	return out
}

// statsItemsBlock pools the item values of each readable repo.
func statsItemsBlock(all []*statsItemData, now time.Time) DashboardStatsItems {
	b := DashboardStatsItems{Weeks: []DashboardStatsWeek{}, OldestHigh: []DashboardStatsOldItem{}}
	var ages []int64
	var high []statsHighItem
	var opened, closedBy [statsWeeks]int
	recorded, closed := 0, 0
	for _, d := range all {
		b.Open += d.open
		b.OpenOver30Days += d.over30
		ages = append(ages, d.ages...)
		high = append(high, d.high...)
		if !d.historyAvailable {
			continue
		}
		b.HistoryAvailable = true
		recorded += d.recorded
		closed += d.closed
		for i := range opened {
			opened[i] += d.opened[i]
			closedBy[i] += d.closedBy[i]
		}
	}
	if len(ages) > 0 {
		b.MedianAgeDays = statsInt(int(statsMedian(ages)))
	}
	statsSortHigh(high)
	for i, h := range high {
		if i >= statsOldestHighMax {
			break
		}
		b.OldestHigh = append(b.OldestHigh, h.row)
	}
	if b.HistoryAvailable {
		b.Recorded, b.Closed = statsInt(recorded), statsInt(closed)
		if recorded > 0 {
			b.ClosedPercent = statsInt(statsPercent(closed, recorded))
		}
		for i, start := range statsWeekStarts(now) {
			b.Weeks = append(b.Weeks, DashboardStatsWeek{WeekStart: start.Format(time.DateOnly), Opened: opened[i], Closed: closedBy[i]})
		}
	}
	return b
}

// statsPercent is part of whole in percent, rounded half up. whole is not 0.
func statsPercent(part, whole int) int {
	return (part*200 + whole) / (2 * whole)
}

// statsSortHigh sorts the oldest item first; the id breaks a tie.
func statsSortHigh(h []statsHighItem) {
	sort.SliceStable(h, func(i, j int) bool {
		if !h[i].created.Equal(h[j].created) {
			return h[i].created.Before(h[j].created)
		}
		return h[i].row.ID < h[j].row.ID
	})
}

// statsFirstLine returns the first line of s that is not blank, trimmed.
func statsFirstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}
