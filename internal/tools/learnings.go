package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// learnings_log tool
// ---------------------------------------------------------------------------

// Limits of the read action. The texts of the input schema and of the tool
// description repeat these numbers as literals, and a test compares them.
const (
	learningsReadMax     = 200
	learningsReadDefault = 50
	learningsOffsetMax   = items.ListMaxFiles // 20000
)

// learningsLogPath returns the absolute path to the old learnings log file. No
// action of learnings_log reads or writes it.
func learningsLogPath(root string) string {
	return filepath.Join(root, paths.DataDir, paths.LearningsSubdir, "log.md")
}

// LearningsLogIn is the input for the learnings_log tool.
type LearningsLogIn struct {
	// Action selects the operation: "append", "read", "remove", or "stats".
	Action string `json:"action" jsonschema:"enum=append,enum=read,enum=remove,enum=stats" jsonschema_description:"Selects the operation: \"append\", \"read\", \"remove\", or \"stats\"."`
	// Entry is the text of the failure log entry (required for "append"). Its
	// first line is the key of the item.
	Entry string `json:"entry,omitempty" jsonschema_description:"Markdown text of the entry (required for action \"append\"). The first line is the key: an entry with the same first line is added to the open item. Blank lines are allowed. Example: \"## 2026-12-13 — execute: short title\\nWhat failed. Rule: what to do next time\""`
	// IDs, for "remove", selects which entries to delete.
	IDs []string `json:"ids,omitempty" jsonschema_description:"JSON array of 1 to 500 item ids from read. remove only. A repeated id counts one time. Example: [\"20261213T101500Z-3f9a1c\"]"`
	// Limit, for "read", is the number of entries in the result.
	Limit int `json:"limit,omitempty" jsonschema_description:"Integer 1 to 200. read only. Absent or 0: 50. Example: 50"`
	// Offset, for "read", is the number of newer entries to skip.
	Offset int `json:"offset,omitempty" jsonschema_description:"Integer 0 to 20000, entries to skip. read only. Absent: 0. Example: 50"`
	// RunID, for "append", links the entry to an execution run.
	RunID string `json:"runId,omitempty" jsonschema_description:"Execution run ID to tag this entry for later linkage."`
	// Branch, for "append", links the entry to the branch of the run.
	Branch string `json:"branch,omitempty" jsonschema_description:"Branch name to tag this entry for later linkage."`
}

// LearningsLogOut is the output for the learnings_log tool.
type LearningsLogOut struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	// Path is the item directory, from the root of the active worktree.
	Path string `json:"path"`
	// Exists tells if the item directory exists after the call.
	Exists bool `json:"exists"`
	// ID is the id of the root item, for "append".
	ID string `json:"id,omitempty"`
	// Changed is false for an append whose text is there already.
	Changed bool `json:"changed"`
	// Warnings names each file that a read or a remove skipped, and tells when
	// an append truncated its text.
	Warnings []string `json:"warnings"`
	// Entries is the page of a read. It is never null.
	Entries []LearningEntryOut `json:"entries"`
	// Total is the number of entries of a read, on all pages.
	Total int                `json:"total"`
	Next  string             `json:"next"`
	Stats *LearningsStatsOut `json:"stats,omitempty"`
}

// LearningEntryOut is one failure log entry: a root item and its repeats.
type LearningEntryOut struct {
	ID      string `json:"id"`
	Key     string `json:"key"`
	Created string `json:"created"`
	Run     string `json:"run,omitempty"`
	Branch  string `json:"branch,omitempty"`
	// Body is the text of the root item and of each repeat, with a blank line
	// between them.
	Body    string `json:"body"`
	Repeats int    `json:"repeats"`
}

// LearningsStatsOut is the aggregated result of the "stats" action: entry
// counts by inferred category and skill, the top recurring mined lessons,
// and a recent-failure count. A missing or empty item directory gives zero
// counts.
type LearningsStatsOut struct {
	TotalEntries   int              `json:"totalEntries"`
	ByCategory     map[string]int   `json:"byCategory"`
	BySkill        map[string]int   `json:"bySkill"`
	TopPatterns    []PatternSummary `json:"topPatterns"`
	RecentFailures int              `json:"recentFailures"`
	LastUpdated    string           `json:"lastUpdated"`
}

// PatternSummary describes one recurring "Rule: ..." lesson mined from
// entries in the failure log.
type PatternSummary struct {
	Pattern  string `json:"pattern"`
	Count    int    `json:"count"`
	LastSeen string `json:"lastSeen"`
}

// learningsLog is the core logic, separated from the handler for testability.
// worktreeRoot is the root of the ACTIVE worktree: git tracks the item files,
// so an entry belongs to the branch of the work that it describes.
func learningsLog(worktreeRoot string, in LearningsLogIn) (LearningsLogOut, error) {
	return learningsLogAt(worktreeRoot, in, time.Now())
}

// learningsLogAt is learningsLog with the time of the call. An item id starts
// with this time, so a test that needs an order of entries sets it.
func learningsLogAt(worktreeRoot string, in LearningsLogIn, now time.Time) (LearningsLogOut, error) {
	switch in.Action {
	case "append", "read", "remove", "stats":
	default:
		return LearningsLogOut{}, unknownActionError("learnings_log action", in.Action,
			"; must be one of: append, read, remove, stats",
			"set action to one of: \"append\", \"read\", \"remove\", \"stats\"")
	}
	if err := learningsCheckFields(in); err != nil {
		return LearningsLogOut{}, err
	}

	var (
		out LearningsLogOut
		err error
	)
	switch in.Action {
	case "append":
		out, err = learningsAppend(worktreeRoot, in, now)
	case "read":
		out, err = learningsRead(worktreeRoot, in.Limit, in.Offset)
	case "remove":
		out, err = learningsRemove(worktreeRoot, in.IDs)
	case "stats":
		return learningsItemStats(worktreeRoot)
	}
	if err != nil {
		return LearningsLogOut{}, err
	}
	return learningsFinish(worktreeRoot, in.Action, out), nil
}

// learningsFinish sets the fields of out that each action fills in the same way.
func learningsFinish(worktreeRoot, action string, out LearningsLogOut) LearningsLogOut {
	info, err := os.Stat(items.Dir(worktreeRoot))
	out.OK, out.Action, out.Path = true, action, itemsRelDir
	out.Exists = err == nil && info.IsDir()
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	if out.Entries == nil {
		out.Entries = []LearningEntryOut{}
	}
	return out
}

// learningsCheckFields refuses limit, offset and ids with an action that does
// not read them, and a limit or an offset out of its range. The value 0 and an
// empty list count as absent.
func learningsCheckFields(in LearningsLogIn) error {
	for _, f := range []struct {
		name, action string
		set          bool
	}{
		{"limit", "read", in.Limit != 0},
		{"offset", "read", in.Offset != 0},
		{"ids", "remove", len(in.IDs) > 0},
	} {
		if f.set && in.Action != f.action {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("action %q does not read the field %s. Nothing changed", in.Action, f.name),
				Suggestion: fmt.Sprintf("Remove %s. Only %s reads it.", f.name, f.action),
			}
		}
	}
	for _, f := range []struct {
		name       string
		value, max int
	}{
		{"limit", in.Limit, learningsReadMax},
		{"offset", in.Offset, learningsOffsetMax},
	} {
		if f.value < 0 || f.value > f.max {
			return &mcpserver.DomainError{
				Msg: fmt.Sprintf("%s %d is out of range", f.name, f.value),
				Suggestion: fmt.Sprintf("limit is 1 to %d, offset is 0 to %d. The call has %s %d.",
					learningsReadMax, learningsOffsetMax, f.name, f.value),
			}
		}
	}
	return nil
}

// learningsAppend implements the "append" action: it creates a learning item, or
// adds the new lines of entry to the open item with the same first line.
func learningsAppend(worktreeRoot string, in LearningsLogIn, now time.Time) (LearningsLogOut, error) {
	entry := strings.TrimSpace(in.Entry)
	if entry == "" {
		return LearningsLogOut{}, &mcpserver.DomainError{
			Msg:        "entry must not be empty",
			Suggestion: "Pass entry with the text of the lesson.",
		}
	}
	key, _, _ := strings.Cut(entry, "\n")

	created, err := items.Create(worktreeRoot, items.Item{
		Kind:   items.KindLearning,
		Key:    strings.TrimSpace(key),
		Run:    in.RunID,
		Branch: in.Branch,
		Body:   entry,
	}, now)
	if err != nil {
		return LearningsLogOut{}, itemsError("write the failure log entry", err)
	}

	out := LearningsLogOut{ID: created.GroupID, Changed: created.New, Warnings: created.Warnings}
	switch {
	case !created.New:
		out.Next = "The entry is there already. Continue."
	case created.GroupID != created.Item.ID:
		out.Next = fmt.Sprintf("Entry added to item %s. The next commit_apply commits it.", created.GroupID)
	default:
		out.Next = "Entry written. The next commit_apply commits it."
	}
	return out, nil
}

// learningsRead implements the "read" action: one page of the entries, newest
// first. A limit of 0 is learningsReadDefault.
func learningsRead(worktreeRoot string, limit, offset int) (LearningsLogOut, error) {
	groups, warnings, err := items.List(worktreeRoot, items.KindLearning)
	if err != nil {
		return LearningsLogOut{}, itemsError("read the failure log entries", err)
	}
	if limit == 0 {
		limit = learningsReadDefault
	}
	slices.Reverse(groups)
	start := min(offset, len(groups))
	end := min(start+limit, len(groups))

	entries := make([]LearningEntryOut, 0, end-start)
	for _, g := range groups[start:end] {
		row := g.Row()
		entries = append(entries, LearningEntryOut{
			ID:      row.ID,
			Key:     row.Key,
			Created: row.Created,
			Run:     g.Root.Run,
			Branch:  g.Root.Branch,
			Body:    row.Description,
			Repeats: row.Repeats,
		})
	}
	next := "All entries read."
	if end < len(groups) {
		next = fmt.Sprintf("Call read with offset %d for the next entries.", end)
	}
	return LearningsLogOut{Warnings: warnings, Entries: entries, Total: len(groups), Next: next}, nil
}

// learningsRemove implements the "remove" action: it deletes the files of each
// entry that ids names. An input error deletes nothing. A file that cannot be
// closed stays, is named in the warnings, and does not stop the other entries.
func learningsRemove(worktreeRoot string, ids []string) (LearningsLogOut, error) {
	const what = "remove the failure log entries"

	unique := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	refuse := func(msg string) (LearningsLogOut, error) {
		return LearningsLogOut{}, &mcpserver.DomainError{
			Msg:        msg + ". Nothing was deleted",
			Suggestion: fmt.Sprintf("Pass 1 to %d item ids from read. The call has %d.", items.MaxIDs, len(unique)),
		}
	}
	switch {
	case len(unique) == 0:
		return refuse("action \"remove\" needs ids")
	case len(unique) > items.MaxIDs:
		return refuse("ids holds too many item ids")
	}
	for _, id := range unique {
		if !items.ValidID(id) {
			return refuse(fmt.Sprintf("%q is not an item id", items.MaskLine(id)))
		}
	}

	res, err := items.Delete(worktreeRoot, items.KindLearning, unique)
	if err != nil {
		if errors.Is(err, items.ErrInvalid) {
			// The ids are valid here, so an item of the other kind is the cause.
			for _, id := range unique {
				if it, getErr := items.Get(worktreeRoot, id); getErr == nil && it.Item.Kind != items.KindLearning {
					return LearningsLogOut{}, &mcpserver.DomainError{
						Msg:        fmt.Sprintf("the item %s is not a failure log entry. Nothing was deleted", id),
						Suggestion: "This id is a deferred item. Use ship_state deferred_resolve.",
						Cause:      err,
					}
				}
			}
		}
		return LearningsLogOut{}, itemsError(what, err)
	}

	out := LearningsLogOut{
		Changed: res.Files > 0,
		Next: fmt.Sprintf("Deleted %d entries, %d were gone already. The next commit_apply commits the delete.",
			res.Groups, len(res.AlreadyGone)),
	}
	var unreadable, noAccess bool
	for _, f := range res.Failed {
		out.Warnings = append(out.Warnings, f.Error)
		// A file that the store can read failed at the delete.
		if _, getErr := items.Get(worktreeRoot, f.ID); getErr != nil {
			unreadable = true
		} else {
			noAccess = true
		}
	}
	if unreadable {
		file := "each file that warnings names"
		if len(res.Failed) == 1 {
			file = itemRelPath(res.Failed[0].ID)
		}
		out.Next += " Correct the header of " + file + ", or delete the file."
	}
	if noAccess {
		out.Next += " " + itemsAccessRecovery
	}
	return out, nil
}

// learningsSplitEntries splits log content into its header and its entries.
// Entries are blocks separated by a blank line ("\n\n"); the first block is
// the header and is never an entry. A block holding only whitespace (left by
// three or more newlines in a row) is not an entry either.
func learningsSplitEntries(content string) (header string, entries []string) {
	blocks := strings.Split(content, "\n\n")
	entries = make([]string, 0, len(blocks)-1)
	for _, b := range blocks[1:] {
		if strings.TrimSpace(b) != "" {
			entries = append(entries, b)
		}
	}
	return blocks[0], entries
}

// learningsJoin rebuilds a learnings log from its header and kept entries. The
// caller passes each kept entry without trailing newlines.
func learningsJoin(header string, kept []string) string {
	var out strings.Builder
	out.WriteString(strings.TrimRight(header, "\n"))
	out.WriteString("\n")
	if len(kept) > 0 {
		out.WriteString("\n")
		out.WriteString(strings.Join(kept, "\n\n"))
		out.WriteString("\n")
	}
	return out.String()
}

// learningsRecentWindow bounds how many of the most-recently appended
// entries are considered when computing RecentFailures.
const learningsRecentWindow = 20

// learningsTopPatternsLimit caps how many distinct mined patterns "stats"
// returns.
const learningsTopPatternsLimit = 10

var (
	// learningsRunTagRe matches the "<!-- sdlc:run=X branch=Y -->" comment of
	// a tagged entry in the old text log, capturing the branch name. The tag
	// is a line of its own, so it is matched at the start of any line of the
	// entry, not only the first.
	learningsRunTagRe = regexp.MustCompile(`(?m)^<!--[ \t]*sdlc:run=\S+[ \t]+branch=(\S*)[ \t]*-->`)
	// learningsSkillHeadingRe matches a "## <date> — <skill>: <title>" entry
	// heading and captures the skill segment.
	learningsSkillHeadingRe = regexp.MustCompile(`(?m)^##\s.*—\s*([A-Za-z][A-Za-z0-9_-]*)\s*:`)
	// learningsRuleRe captures the actionable "Rule: ..." sentence some
	// entries end with — the only structured "lesson" convention already in
	// use across real log entries.
	learningsRuleRe = regexp.MustCompile(`(?i)Rule:\s*(.+)$`)
	// learningsDateRe extracts the first ISO date found in an entry, used as
	// a best-effort "last seen" timestamp for a mined pattern.
	learningsDateRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
)

// learningsPatternAgg accumulates occurrences of one mined "Rule: ..."
// pattern, keyed case-insensitively.
type learningsPatternAgg struct {
	display  string
	count    int
	lastSeen string
}

// learningsUncategorized is the category of an entry with no run or no branch.
const learningsUncategorized = "uncategorized"

// learningsEntryCategory infers a category from the branch in the run tag of an
// entry of the old text log.
func learningsEntryCategory(entry string) string {
	m := learningsRunTagRe.FindStringSubmatch(entry)
	if m == nil {
		return learningsUncategorized
	}
	return learningsBranchCategory(m[1])
}

// learningsBranchCategory returns the prefix of a branch name (e.g. "feat/x" ->
// "feat", "fix/y" -> "fix"), matching this repo's conventional-commit-style
// branch naming.
func learningsBranchCategory(branch string) string {
	if branch == "" {
		return learningsUncategorized
	}
	if i := strings.Index(branch, "/"); i > 0 {
		return branch[:i]
	}
	return branch
}

// learningsEntrySkill infers the authoring skill from a
// "## <date> — <skill>: <title>" heading, when the entry has one. Entries
// without such a heading fall back to "unspecified".
func learningsEntrySkill(entry string) string {
	m := learningsSkillHeadingRe.FindStringSubmatch(entry)
	if m == nil {
		return "unspecified"
	}
	return strings.ToLower(m[1])
}

// learningsEntryPattern extracts the trailing "Rule: ..." sentence from an
// entry, if present, along with the first ISO date found anywhere in the
// entry (used as a best-effort last-seen marker). Returns empty strings when
// the entry has no "Rule:" clause.
func learningsEntryPattern(entry string) (pattern, date string) {
	m := learningsRuleRe.FindStringSubmatch(entry)
	if m == nil {
		return "", ""
	}
	pattern = strings.TrimSpace(m[1])
	if r := []rune(pattern); len(r) > 240 {
		pattern = strings.TrimSpace(string(r[:240])) + "..."
	}
	date = learningsDateRe.FindString(entry)
	return pattern, date
}

// learningsStatEntry is one entry of the failure log as the statistics see it.
type learningsStatEntry struct {
	category string
	skill    string
	// texts holds the text of each file of the entry. Each text can end with a
	// "Rule: ..." lesson.
	texts []string
}

// learningsCount aggregates entries, oldest first: counts by category and skill,
// the top recurring mined patterns, and a recent-failure count. It does not set
// LastUpdated.
func learningsCount(entries []learningsStatEntry) LearningsStatsOut {
	stats := LearningsStatsOut{
		TotalEntries: len(entries),
		ByCategory:   map[string]int{},
		BySkill:      map[string]int{},
		TopPatterns:  []PatternSummary{},
	}
	recentStart := max(0, len(entries)-learningsRecentWindow)

	var patternOrder []string
	patternAggs := map[string]*learningsPatternAgg{}
	for i, e := range entries {
		stats.ByCategory[e.category]++
		stats.BySkill[e.skill]++
		if i >= recentStart && e.category == "fix" {
			stats.RecentFailures++
		}

		for _, text := range e.texts {
			pattern, date := learningsEntryPattern(text)
			if pattern == "" {
				continue
			}
			key := strings.ToLower(pattern)
			agg, ok := patternAggs[key]
			if !ok {
				agg = &learningsPatternAgg{display: pattern}
				patternAggs[key] = agg
				patternOrder = append(patternOrder, key)
			}
			agg.count++
			agg.lastSeen = max(agg.lastSeen, date)
		}
	}

	for _, key := range patternOrder {
		agg := patternAggs[key]
		stats.TopPatterns = append(stats.TopPatterns, PatternSummary{
			Pattern:  agg.display,
			Count:    agg.count,
			LastSeen: agg.lastSeen,
		})
	}
	sort.SliceStable(stats.TopPatterns, func(i, j int) bool {
		if stats.TopPatterns[i].Count != stats.TopPatterns[j].Count {
			return stats.TopPatterns[i].Count > stats.TopPatterns[j].Count
		}
		return stats.TopPatterns[i].LastSeen > stats.TopPatterns[j].LastSeen
	})
	if len(stats.TopPatterns) > learningsTopPatternsLimit {
		stats.TopPatterns = stats.TopPatterns[:learningsTopPatternsLimit]
	}
	return stats
}

// learningsItemStats implements the "stats" action. An item and its repeats are
// one entry, with the category and the skill of the root item. Each file of the
// entry can add one mined pattern, because a repeat holds only new lines. A
// missing or empty item directory gives zero counts.
func learningsItemStats(worktreeRoot string) (LearningsLogOut, error) {
	groups, warnings, err := items.List(worktreeRoot, items.KindLearning)
	if err != nil {
		return LearningsLogOut{}, itemsError("read the failure log entries", err)
	}

	var newest time.Time
	entries := make([]learningsStatEntry, 0, len(groups))
	for _, g := range groups {
		e := learningsStatEntry{
			category: learningsUncategorized,
			skill:    learningsEntrySkill(g.Root.Body),
			texts:    []string{g.Root.Body},
		}
		// The old text log tagged an entry only when it had a run.
		if g.Root.Run != "" {
			e.category = learningsBranchCategory(g.Root.Branch)
		}
		for _, r := range g.Repeats {
			// A repeat holds only new lines, so its heading is missing. The key
			// is the heading, and it gives the date of the lesson.
			e.texts = append(e.texts, r.Key+"\n"+r.Body)
		}
		for _, it := range append([]items.Item{g.Root}, g.Repeats...) {
			if created, err := time.Parse(time.RFC3339, it.Created); err == nil && created.After(newest) {
				newest = created
			}
		}
		entries = append(entries, e)
	}

	stats := learningsCount(entries)
	if !newest.IsZero() {
		stats.LastUpdated = newest.UTC().Format(time.RFC3339)
	}
	return learningsFinish(worktreeRoot, "stats", LearningsLogOut{
		Warnings: warnings,
		Next:     "Statistics only. Continue.",
		Stats:    &stats,
	}), nil
}

// learningsStats computes the statistics of the old text log at path. Never
// errors on a missing or empty log.
func learningsStats(path, rel string) (LearningsLogOut, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			stats := learningsCount(nil)
			return LearningsLogOut{OK: true, Action: "stats", Path: rel, Exists: false, Stats: &stats}, nil
		}
		return LearningsLogOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("read learnings log: %s", err.Error()),
			Suggestion: "Check read permission on " + rel + " and that it is a regular file, then retry action=\"stats\".",
			Cause:      err,
		}
	}

	_, blocks := learningsSplitEntries(string(data))
	entries := make([]learningsStatEntry, 0, len(blocks))
	for _, raw := range blocks {
		text := strings.TrimSpace(raw)
		entries = append(entries, learningsStatEntry{
			category: learningsEntryCategory(text),
			skill:    learningsEntrySkill(text),
			texts:    []string{text},
		})
	}
	stats := learningsCount(entries)
	if info, statErr := os.Stat(path); statErr == nil {
		stats.LastUpdated = info.ModTime().UTC().Format(time.RFC3339)
	}
	return LearningsLogOut{OK: true, Action: "stats", Path: rel, Exists: true, Stats: &stats}, nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// learningsLogDescription is the description of the learnings_log tool.
const learningsLogDescription = "Adds, reads, removes or summarizes failure log entries. Each entry is one item file of kind learning in " + itemsRelDir + "/ of the active worktree. Git tracks the files, and the next commit_apply commits them.\n" +
	"- append — Requires: entry. Optional: runId, branch. The first line is the key.\n" +
	"- read — Optional: limit (1 to 200, default 50), offset (0 to 20000, default 0). Newest first. Returns entries and total.\n" +
	"- remove — Requires: ids (1 to 500 item ids from read). Deletes the files of each entry. A file that cannot be read, a symlink or a directory stays and is named in warnings.\n" +
	"- stats — no input. Counts by skill and category.\n" +
	"Errors: DomainError for bad input, DataError when the directory is full, InfraError for a file failure."

// RegisterLearningsTools registers the learnings_log tool on the server.
func RegisterLearningsTools(s *mcpserver.Server) {
	mcpserver.Register(s, "learnings_log",
		learningsLogDescription,
		mcpserver.Annotations{
			Title: "Manage learnings log",
			// git tracks the item files, and remove deletes them.
			ReadOnly:    false,
			Destructive: true,
			// A second append of the same text writes nothing only while the
			// entry is open. After a remove, it writes the entry again.
			Idempotent: false,
			OpenWorld:  false,
		},
		func(ctx mcpserver.Ctx, in LearningsLogIn) (LearningsLogOut, error) {
			root, err := worktree.ActiveRoot()
			if err != nil {
				root, err = os.Getwd()
				if err != nil {
					return LearningsLogOut{}, &mcpserver.InfraError{
						Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
						Suggestion: "Run learnings_log from a directory this process can access; both git-worktree resolution and the current working directory lookup failed.",
						Cause:      err,
					}
				}
			}
			return learningsLog(root, in)
		},
	)
}
