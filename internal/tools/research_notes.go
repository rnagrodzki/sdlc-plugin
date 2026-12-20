package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// The note and merge actions of the research tool. A worker sends its items
// with the note action; each item becomes one masked, cut JSON line of the
// notes file of the worker (<file stem>.notes/<worker-id>.jsonl). The merge
// action builds the Findings, Sources and Search log sections again from every
// notes line, so a failed or repeated merge gives the same research file.

// The caps of the copied note fields, in characters. A longer value is cut to
// the cap and researchCutMarker is added after it.
const (
	researchQuoteMaxRunes    = 300
	researchTextMaxRunes     = 1000
	researchTitleMaxRunes    = 200
	researchLocationMaxRunes = 500
	researchQueryMaxRunes    = 300
)

// researchCutMarker follows a note field that was cut to its cap.
const researchCutMarker = " [cut]"

// The next texts of the note and merge actions.
const (
	researchNextNote  = "Return to the skill. The merge runs after the wave."
	researchNextMerge = "Run the next wave, or the check action after the last wave."
)

// The item kinds that only the note action takes. claim, inference, gap and
// conflict are the researchKind* line kinds of the research file store.
const (
	researchItemSource     = "source"
	researchItemSearch     = "search"
	researchItemQuoteCheck = "quote-check"
)

// Seams of the note action. Tests replace them.
var (
	researchOpenAppend = os.OpenFile // append seam of a notes line
	researchMkdirAll   = os.MkdirAll // create seam of the notes folder
)

// researchItemTaken lists, for each item kind, the fields it takes. Each field
// that a kind takes is also required for it.
var researchItemTaken = map[string][]string{
	researchKindClaim:      {"q", "text", "sources", "quote"},
	researchKindInference:  {"q", "text"},
	researchKindGap:        {"q", "text"},
	researchKindConflict:   {"q", "text", "sources"},
	researchItemSource:     {"id", "title", "location", "sourceKind", "date"},
	researchItemSearch:     {"q", "query", "result"},
	researchItemQuoteCheck: {"q", "source", "quote", "result"},
}

// researchItemKinds are the keys of researchItemTaken, in description order.
var researchItemKinds = []string{
	researchKindClaim, researchKindInference, researchKindGap, researchKindConflict,
	researchItemSource, researchItemSearch, researchItemQuoteCheck,
}

// The accepted values of the value rules of a note item.
var (
	researchSourceKinds   = []string{"primary", "secondary", "code", "doc", "internal"}
	researchSearchResults = []string{"useful", "empty", "weak"}
	researchQuoteResults  = []string{"found", "not-found", "unverified"}
)

var (
	researchSourceRefRe  = regexp.MustCompile(`^S[1-9][0-9]*$`)
	researchSourceRowRe  = regexp.MustCompile(`^S([0-9]+)$`)
	researchLineSuffixRe = regexp.MustCompile(`(?::[0-9]+(?:-[0-9]+)?)+$`)
	researchWorkerNumRe  = regexp.MustCompile(`^w([0-9]+)$`)
	researchFlatReplacer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", " ", " ", " ", " ", "\u0085", " ")
)

// ResearchNoteOut is the output of the note action.
type ResearchNoteOut struct {
	Summary      string   `json:"summary"`
	Next         string   `json:"next"`
	ResearchFile string   `json:"researchFile" jsonschema_description:"The absolute path of the research file that the call used."`
	Appended     int      `json:"appended" jsonschema_description:"The count of notes lines that the call appended."`
	NotesFile    string   `json:"notesFile" jsonschema_description:"The absolute path of the notes file of the worker."`
	Warnings     []string `json:"warnings,omitempty" jsonschema_description:"Set when the call changed stored data: an item field cut to its cap (item number, field, cap in characters, stored with the [cut] marker), or a last notes line with no line end that did not parse and was dropped before the append. Left out when the call changed nothing."`
}

// ResearchMergeCounts are the counts of one merge build.
type ResearchMergeCounts struct {
	Merged         int               `json:"merged"`
	SourcesDeduped int               `json:"sourcesDeduped"`
	ClaimsToGap    int               `json:"claimsToGap"`
	Rows           researchRowCounts `json:"rows"`

	// lines holds, for each notes file name, the count of lines that the
	// build read (researchCountLines). The merge action stores it in
	// merge.json.
	lines map[string]int
}

// ResearchMergeOut is the output of the merge action.
type ResearchMergeOut struct {
	Summary        string            `json:"summary"`
	Next           string            `json:"next"`
	ResearchFile   string            `json:"researchFile" jsonschema_description:"The absolute path of the research file that the call used."`
	Merged         int               `json:"merged" jsonschema_description:"The count of notes lines that merge.json did not list before this merge."`
	SourcesDeduped int               `json:"sourcesDeduped" jsonschema_description:"The count of note sources whose location another note source already holds."`
	ClaimsToGap    int               `json:"claimsToGap" jsonschema_description:"The count of claims that a not-found quote result turned into a Gap line."`
	Rows           researchRowCounts `json:"rows" jsonschema_description:"The count of Sub-questions rows in each state after the merge."`
	Warnings       []string          `json:"warnings,omitempty" jsonschema_description:"Set when the merge skipped or changed input it could not use: a notes line or check.jsonl line that does not parse or has an unknown kind, a Sources row that is not read, two Sources rows with the same location, a dropped second Findings block of one Q, a quote-check whose source is not S<n>, a missing notes folder, or a parse warning of the research file. Each warning names the place, the effect and the fix. Left out when there is none."`
}

// researchRowCounts are the counts of Sub-questions rows in each state.
type researchRowCounts struct {
	Answered int `json:"answered" jsonschema_description:"The count of rows whose state is answered: its ### Q block in Findings holds at least one claim line. 0 when no row is answered."`
	Gap      int `json:"gap" jsonschema_description:"The count of rows whose state is gap: its ### Q block holds Gap lines and no claim line. 0 when no row is a gap."`
	Open     int `json:"open" jsonschema_description:"The count of rows whose state is open: neither answered nor gap. 0 when every row is answered or a gap."`
}

// researchCut masks s with items.MaskText, cuts it to limit characters and
// adds researchCutMarker after a cut. The marker is not part of the cap.
func researchCut(s string, limit int) string {
	s = items.MaskText(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit]) + researchCutMarker
}

// researchFlat joins the lines of s with a space and trims it, so a copied
// value never adds a line to the research file.
func researchFlat(s string) string {
	return strings.TrimSpace(researchFlatReplacer.Replace(s))
}

// researchCell returns s as a table cell: one line, "|" escaped as "\|".
func researchCell(s string) string {
	return strings.ReplaceAll(researchFlat(s), "|", `\|`)
}

// researchRow returns the table line of cells.
func researchRow(cells ...string) string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = researchCell(c)
	}
	return "| " + strings.Join(out, " | ") + " |"
}

// researchNoteFields returns the fields of it in struct order, and whether the
// call sent each one (a non-empty value).
func researchNoteFields(it ResearchNoteItem) []struct {
	name  string
	value string
	sent  bool
} {
	type f = struct {
		name  string
		value string
		sent  bool
	}
	return []f{
		{"q", it.Q, it.Q != ""},
		{"text", it.Text, it.Text != ""},
		{"sources", strings.Join(it.Sources, ","), len(it.Sources) > 0},
		{"quote", it.Quote, it.Quote != ""},
		{"id", it.ID, it.ID != ""},
		{"title", it.Title, it.Title != ""},
		{"location", it.Location, it.Location != ""},
		{"sourceKind", it.SourceKind, it.SourceKind != ""},
		{"date", it.Date, it.Date != ""},
		{"query", it.Query, it.Query != ""},
		{"result", it.Result, it.Result != ""},
		{"source", it.Source, it.Source != ""},
	}
}

// researchItemErr is the DomainError of an item that breaks the item table.
// fix is the recovery step of the rule; the Suggestion adds that the call
// sends all items again.
func researchItemErr(idx int, kind, rule, fix string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("note: item %d (%s): %s", idx, researchShown(kind), rule),
		Suggestion: fix + " Then send all items again.",
	}
}

// researchOrList joins vals as "a, b or c".
func researchOrList(vals []string) string {
	if len(vals) < 2 {
		return strings.Join(vals, "")
	}
	return strings.Join(vals[:len(vals)-1], ", ") + " or " + vals[len(vals)-1]
}

// researchValueErr is the DomainError of a value outside the set of its value
// rule.
func researchValueErr(idx int, kind, field, value, accepted, suggestion string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("note: item %d (%s): %s %s is not %s", idx, kind, field, researchShown(value), accepted),
		Suggestion: suggestion,
	}
}

// researchNoteItemError checks item idx (1-based) of a note call of worker
// against the item table and the value rules. rows holds the # cells of the
// Sub-questions rows. known holds the source ids of the worker: the existing
// notes file and every source item of this call. used holds the source ids
// that the notes file and the earlier items of this call already hold; a
// valid source item adds its id to it.
func researchNoteItemError(idx int, it ResearchNoteItem, worker string, rows, known, used map[string]bool) error {
	taken, ok := researchItemTaken[it.Kind]
	if !ok {
		return researchItemErr(idx, it.Kind, "kind is not "+researchOrList(researchItemKinds),
			fmt.Sprintf("Send kind of item %d as one of %s.", idx, researchOrList(researchItemKinds)))
	}
	for _, f := range researchNoteFields(it) {
		if f.sent && !slices.Contains(taken, f.name) {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("note: item %d (%s): field %s is not taken by %s", idx, it.Kind, f.name, it.Kind),
				Suggestion: fmt.Sprintf("Remove %s from item %d, then send all items again.", f.name, idx),
			}
		}
	}
	for _, f := range researchNoteFields(it) {
		if slices.Contains(taken, f.name) && strings.TrimSpace(f.value) == "" {
			return researchItemErr(idx, it.Kind, fmt.Sprintf("field %s is required", f.name),
				fmt.Sprintf("Add %s to item %d: a %s item needs each of %s.", f.name, idx, it.Kind, strings.Join(taken, ", ")))
		}
	}
	if slices.Contains(taken, "q") && !rows[it.Q] {
		return researchItemErr(idx, it.Kind, fmt.Sprintf("q %s has no Sub-questions row", researchEcho(it.Q)),
			fmt.Sprintf("Send q of item %d as the # cell of a Sub-questions row, for example Q1: the rows field of the context action lists them.", idx))
	}

	switch it.Kind {
	case researchKindClaim, researchKindConflict:
		if it.Kind == researchKindConflict && len(it.Sources) < 2 {
			return researchItemErr(idx, it.Kind, fmt.Sprintf("conflict lists %d sources, at least 2", len(it.Sources)),
				fmt.Sprintf("List at least 2 source ids in sources of item %d, for example [\"%s-s1\",\"%s-s2\"], or send it as a claim.", idx, worker, worker))
		}
		for _, s := range it.Sources {
			if !known[s] {
				return researchItemErr(idx, it.Kind, fmt.Sprintf("source %s is not a source item of %s", researchShown(s), worker),
					fmt.Sprintf("Add a source item with that id to this call, or cite in item %d only ids that %s sent as source items.", idx, worker))
			}
		}
	case researchItemSource:
		if !regexp.MustCompile(`^` + regexp.QuoteMeta(worker) + `-s[1-9][0-9]*$`).MatchString(it.ID) {
			return researchValueErr(idx, it.Kind, "id", it.ID, worker+"-s<n>",
				fmt.Sprintf("Send the id as %s-s1, %s-s2 and so on.", worker, worker))
		}
		if used[it.ID] {
			return researchItemErr(idx, it.Kind, fmt.Sprintf("id %s is already used by %s", researchEcho(it.ID), worker),
				fmt.Sprintf("Give item %d an id %s-s<n> that %s has not sent yet, or drop the item and cite the source that holds the id.", idx, worker, worker))
		}
		if !slices.Contains(researchSourceKinds, it.SourceKind) {
			return researchValueErr(idx, it.Kind, "sourceKind", it.SourceKind, researchOrList(researchSourceKinds),
				"Send one of "+researchOrList(researchSourceKinds)+".")
		}
		if _, err := time.Parse("2006-01-02", it.Date); err != nil && it.Date != "undated" {
			return researchValueErr(idx, it.Kind, "date", it.Date, "YYYY-MM-DD or undated", "Send the date as YYYY-MM-DD, or undated.")
		}
		used[it.ID] = true
	case researchItemSearch:
		if !slices.Contains(researchSearchResults, it.Result) {
			return researchValueErr(idx, it.Kind, "result", it.Result, researchOrList(researchSearchResults), "Send "+researchOrList(researchSearchResults)+".")
		}
	case researchItemQuoteCheck:
		if !researchSourceRefRe.MatchString(it.Source) {
			return researchItemErr(idx, it.Kind, fmt.Sprintf("source %s is not S<n>", researchShown(it.Source)),
				fmt.Sprintf("Send source of item %d as the S# cell of a Sources row of the research file, for example S1.", idx))
		}
		if !slices.Contains(researchQuoteResults, it.Result) {
			return researchValueErr(idx, it.Kind, "result", it.Result, researchOrList(researchQuoteResults), "Send "+researchOrList(researchQuoteResults)+".")
		}
	}
	return nil
}

// researchNoteCopy returns it with each copied text field masked and cut to
// its cap (researchCut), and one warning for each field that was cut. idx is
// the 1-based item number.
func researchNoteCopy(idx int, it ResearchNoteItem) (ResearchNoteItem, []string) {
	var warnings []string
	cut := func(field, v string, limit int) string {
		if n := utf8.RuneCountInString(items.MaskText(v)); n > limit {
			warnings = append(warnings, fmt.Sprintf("item %d (%s): %s cut to %d characters (was %d); the stored value ends with %q",
				idx, it.Kind, field, limit, n, researchCutMarker))
		}
		return researchCut(v, limit)
	}
	it.Text = cut("text", it.Text, researchTextMaxRunes)
	it.Quote = cut("quote", it.Quote, researchQuoteMaxRunes)
	it.Title = cut("title", it.Title, researchTitleMaxRunes)
	it.Location = cut("location", it.Location, researchLocationMaxRunes)
	it.Query = cut("query", it.Query, researchQueryMaxRunes)
	return it, warnings
}

// researchNote appends the items of one worker to its notes file. Every item
// is checked first; a refused call writes nothing. The notes folder is
// created when it is absent. A reopened partial file keeps its notes folder:
// the full merge builds the old blocks again from the old lines, and a new
// worker id adds a new notes file.
func researchNote(mainRoot string, in ResearchIn) (ResearchNoteOut, error) {
	const action = researchActionNote
	path, data, err := researchOpenNewest(action, mainRoot, in.Topic)
	if err != nil {
		return ResearchNoteOut{}, err
	}
	doc, _, err := researchParse(data)
	if err != nil {
		return ResearchNoteOut{}, err
	}
	if doc.Status == "complete" || doc.Status == "partial" {
		return ResearchNoteOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("note: the research file is %s. Notes are not accepted", doc.Status),
			Suggestion: "Call research with action context, this topic and fresh true to start a new file, or call research with action write, this topic and researchStatus in progress to reopen this file.",
		}
	}

	notesDir := researchNotesDir(path)
	file := filepath.Join(notesDir, in.WorkerID+".jsonl")
	retry := fmt.Sprintf("Check the permissions of %s, then send the items again.", file)
	limitErr := func(size int) error {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("note: notes file %s.jsonl is %d bytes, limit %d", in.WorkerID, size, researchNotesFileMaxBytes),
			Suggestion: "Start the next worker with a new worker id.",
		}
	}
	existing, size, tooBig, err := researchReadLimited(file, researchNotesFileMaxBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		existing, size = nil, 0
	case err != nil:
		return ResearchNoteOut{}, researchInfra("note:", file, err, retry)
	case tooBig:
		return ResearchNoteOut{}, limitErr(size)
	}

	// A middle line that does not parse is refused as the merge refuses it,
	// because a damaged source line would hide a used source id. A last line
	// with no line end is a stopped write: the append below drops it.
	used := map[string]bool{}
	raw := bytes.Split(existing, []byte("\n"))
	for i, l := range raw {
		t := bytes.TrimSpace(l)
		if len(t) == 0 {
			continue
		}
		var it ResearchNoteItem
		if jerr := json.Unmarshal(t, &it); jerr != nil {
			if i == len(raw)-1 {
				continue
			}
			return ResearchNoteOut{}, researchBadLineErr(action, file, i+1, jerr)
		}
		if it.Kind == researchItemSource {
			used[it.ID] = true
		}
	}
	known := map[string]bool{}
	for id := range used {
		known[id] = true
	}
	for _, it := range in.Items {
		if it.Kind == researchItemSource && it.ID != "" {
			known[it.ID] = true
		}
	}
	rows := map[string]bool{}
	for _, r := range doc.Rows {
		rows[r.ID] = true
	}
	for i, it := range in.Items {
		if err := researchNoteItemError(i+1, it, in.WorkerID, rows, known, used); err != nil {
			return ResearchNoteOut{}, err
		}
	}

	// A worker that stopped in a write leaves a last line with no line end.
	// A last line that does not parse is cut off before the append, so it
	// never becomes a middle line that stops the merge. A complete last line
	// gets its line end.
	keep := size
	var (
		buf      bytes.Buffer
		warnings []string
	)
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		start := bytes.LastIndexByte(existing, '\n') + 1
		var it ResearchNoteItem
		if jerr := json.Unmarshal(bytes.TrimSpace(existing[start:]), &it); jerr != nil {
			keep = start
			warnings = append(warnings, fmt.Sprintf("%s: the last line (line %d, %d bytes) had no line end and did not parse (%s), so it was dropped before the append. A write of %s stopped part way: send its items again if this call does not hold them.",
				file, len(raw), size-start, items.MaskLine(jerr.Error()), in.WorkerID))
		} else {
			buf.WriteByte('\n')
		}
	}
	for i, it := range in.Items {
		stored, w := researchNoteCopy(i+1, it)
		warnings = append(warnings, w...)
		line, err := json.Marshal(stored)
		if err != nil {
			return ResearchNoteOut{}, researchInfra("note:", file, err, retry)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if total := keep + buf.Len(); total > researchNotesFileMaxBytes {
		return ResearchNoteOut{}, limitErr(total)
	}

	if err := researchMkdirAll(notesDir, 0o755); err != nil {
		return ResearchNoteOut{}, researchInfra("note:", notesDir, err, fmt.Sprintf("Check the permissions of %s, then send the items again.", notesDir))
	}
	f, err := researchOpenAppend(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return ResearchNoteOut{}, researchInfra("note:", file, err, retry)
	}
	var werr error
	if keep < size {
		werr = f.Truncate(int64(keep))
	}
	if werr == nil {
		if _, werr = f.Write(buf.Bytes()); werr != nil {
			// Roll back to the old end. A failed rollback may leave a part
			// line at the end; the next note call drops it.
			if terr := f.Truncate(int64(keep)); terr != nil {
				werr = fmt.Errorf("%w; rollback to %d bytes failed, the file may end with a part line that the next note call drops: %w", werr, keep, terr)
			}
		}
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return ResearchNoteOut{}, researchInfra("note:", file, werr, retry)
	}

	return ResearchNoteOut{
		Summary:      fmt.Sprintf("Appended %d item(s) of %s to %s.", len(in.Items), in.WorkerID, filepath.Base(file)),
		Next:         researchNextNote,
		ResearchFile: path,
		Appended:     len(in.Items),
		NotesFile:    file,
		Warnings:     warnings,
	}, nil
}

// researchBadLineErr is the DataError of line n of the notes file path that
// does not parse. action names the action that read it.
func researchBadLineErr(action, path string, n int, jerr error) error {
	return &mcpserver.DataError{
		Msg:        fmt.Sprintf("%s: notes file %s line %d does not parse: %s", action, path, n, items.MaskLine(jerr.Error())),
		Suggestion: fmt.Sprintf("Back up %s, delete or repair line %d of it, then run the %s again.", path, n, action),
		Cause:      jerr,
	}
}

// researchMerge builds Findings, Sources and Search log of the newest research
// file of the topic again from every notes line (researchMergeBuild). Write
// order: 1. build in memory, 2. atomic write of the research file, 3. atomic
// write of merge.json. A failure at step 3 leaves unmergedNotes above 0, so
// the resume rule runs the merge again.
func researchMerge(mainRoot string, in ResearchIn) (ResearchMergeOut, error) {
	const action = researchActionMerge
	path, data, err := researchOpenNewest(action, mainRoot, in.Topic)
	var ie *mcpserver.InfraError
	if path != "" && errors.As(err, &ie) && ie.Cause != nil {
		return ResearchMergeOut{}, researchInfra("merge:", path, ie.Cause, researchMergeRetry(path))
	}
	if err != nil {
		return ResearchMergeOut{}, err
	}
	notesDir := researchNotesDir(path)
	built, counts, warnings, err := researchMergeBuild(action, path, notesDir)
	if err != nil {
		return ResearchMergeOut{}, err
	}
	if _, serr := os.Lstat(notesDir); errors.Is(serr, fs.ErrNotExist) {
		warnings = append(warnings, fmt.Sprintf("notes folder %s does not exist: no notes line was merged. Run the note action for each worker first.", notesDir))
	}
	if len(built) > researchMaxFileBytes {
		return ResearchMergeOut{}, &mcpserver.DataError{
			Msg:        fmt.Sprintf("merge: %s would be %d bytes, limit %d", path, len(built), researchMaxFileBytes),
			Suggestion: researchFreshSuggestion,
		}
	}
	changed := !bytes.Equal(built, data)
	if changed {
		if err := researchMergeWrite(path, built); err != nil {
			return ResearchMergeOut{}, err
		}
	}
	if len(counts.lines) > 0 {
		mergePath := filepath.Join(notesDir, researchMergeFile)
		progress, err := json.Marshal(counts.lines)
		if err != nil {
			return ResearchMergeOut{}, researchInfra("merge:", mergePath, err, researchMergeRetry(mergePath))
		}
		progress = append(progress, '\n')
		if old, rerr := researchReadFile(mergePath); rerr != nil || !bytes.Equal(old, progress) {
			if err := researchMergeWrite(mergePath, progress); err != nil {
				return ResearchMergeOut{}, err
			}
		}
	}

	note := "The research file is unchanged."
	if changed {
		note = "Rebuilt Findings, Sources and Search log."
	}
	out := ResearchMergeOut{
		Summary: fmt.Sprintf("Research file %s. %s Merged %d new notes line(s); %d source(s) deduplicated; %d claim(s) turned into Gap lines. Rows: %d answered, %d gap, %d open.",
			filepath.Base(path), note, counts.Merged, counts.SourcesDeduped, counts.ClaimsToGap, counts.Rows.Answered, counts.Rows.Gap, counts.Rows.Open),
		Next:           researchNextMerge,
		ResearchFile:   path,
		Merged:         counts.Merged,
		SourcesDeduped: counts.SourcesDeduped,
		ClaimsToGap:    counts.ClaimsToGap,
		Warnings:       warnings,
	}
	out.Rows = counts.Rows
	return out, nil
}

// researchMergeRetry is the Suggestion of a failed merge read or write of path.
func researchMergeRetry(path string) string {
	return researchRetry(researchActionMerge, path)
}

// researchRetry is the Suggestion of a failed read or write of path by action.
func researchRetry(action, path string) string {
	return fmt.Sprintf("Check the permissions of %s, then run the %s again.", path, action)
}

// researchNotesLimitSuggestion is the Suggestion of a notes folder or notes
// file over its limit. Its first step keeps every stored note.
func researchNotesLimitSuggestion(path string) string {
	return fmt.Sprintf("Start a fresh file with context and fresh true: the current research file and its notes stay as they are. To keep this file, back up %s first, then cut it under the limit by hand.", path)
}

// researchMergeWrite replaces path with data through researchWriteReplace (temp
// file and researchRename). A failure is the InfraError "merge: <path>: <cause>".
func researchMergeWrite(path string, data []byte) error {
	err := researchWriteReplace(path, data, researchMergeRetry(path))
	var ie *mcpserver.InfraError
	if errors.As(err, &ie) && ie.Cause != nil {
		return researchInfra("merge:", path, ie.Cause, researchMergeRetry(path))
	}
	return err
}

// researchNormalizeLocation returns the key of a source location: two
// locations with the same key are one source. Line breaks become spaces. A
// URL drops its fragment, its utm_*, fbclid and gclid query keys and its final
// slash, and its scheme and host go to lower case. A file path drops a
// fragment, a :line suffix and a final slash.
func researchNormalizeLocation(loc string) string {
	loc = researchFlat(loc)
	if strings.Contains(loc, "://") {
		if u, err := url.Parse(loc); err == nil && u.Host != "" {
			u.Fragment, u.RawFragment = "", ""
			u.Scheme = strings.ToLower(u.Scheme)
			u.Host = strings.ToLower(u.Host)
			u.RawQuery = researchDropTrackers(u.RawQuery)
			u.ForceQuery = false
			u.Path = strings.TrimSuffix(u.Path, "/")
			u.RawPath = strings.TrimSuffix(u.RawPath, "/")
			return u.String()
		}
	}
	if i := strings.IndexByte(loc, '#'); i >= 0 {
		loc = loc[:i]
	}
	loc = researchLineSuffixRe.ReplaceAllString(loc, "")
	return strings.TrimSuffix(loc, "/")
}

// researchDropTrackers removes the utm_*, fbclid and gclid keys of a raw query
// and keeps the order of the other keys.
func researchDropTrackers(raw string) string {
	if raw == "" {
		return ""
	}
	var keep []string
	for _, part := range strings.Split(raw, "&") {
		key, _, _ := strings.Cut(part, "=")
		if k, err := url.QueryUnescape(key); err == nil {
			key = k
		}
		key = strings.ToLower(key)
		if part == "" || strings.HasPrefix(key, "utm_") || key == "fbclid" || key == "gclid" {
			continue
		}
		keep = append(keep, part)
	}
	return strings.Join(keep, "&")
}

// researchWorkerFile is one notes file of a worker and its parsed lines.
type researchWorkerFile struct {
	worker string
	items  []ResearchNoteItem
}

// researchWorkerRank orders worker ids: w1 to w99 by number, then verifier,
// then any other name.
func researchWorkerRank(worker string) int {
	if m := researchWorkerNumRe.FindStringSubmatch(worker); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	if worker == "verifier" {
		return 1000
	}
	return 2000
}

// researchReadNotes reads every <worker-id>.jsonl file of notesDir, in worker
// number order. lines holds the researchCountLines count of each file. A
// missing folder gives no files. action names the action in error texts.
func researchReadNotes(action, notesDir string) (files []researchWorkerFile, lines map[string]int, warnings []string, err error) {
	entries, err := researchReadDir(notesDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, researchInfra(action+":", notesDir, err, researchRetry(action, notesDir))
	}
	if len(entries) > researchNotesFilesMax {
		return nil, nil, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s: notes folder %s holds %d files, limit %d", action, notesDir, len(entries), researchNotesFilesMax),
			Suggestion: researchNotesLimitSuggestion(notesDir),
		}
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") && e.Name() != researchCheckFile {
			names = append(names, e.Name())
		}
	}
	sort.SliceStable(names, func(i, j int) bool {
		wi, wj := strings.TrimSuffix(names[i], ".jsonl"), strings.TrimSuffix(names[j], ".jsonl")
		if ri, rj := researchWorkerRank(wi), researchWorkerRank(wj); ri != rj {
			return ri < rj
		}
		return wi < wj
	})
	lines = map[string]int{}
	for _, name := range names {
		path := filepath.Join(notesDir, name)
		data, size, tooBig, rerr := researchReadLimited(path, researchNotesFileMaxBytes)
		if rerr != nil {
			return nil, nil, nil, researchInfra(action+":", path, rerr, researchRetry(action, path))
		}
		if tooBig {
			return nil, nil, nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("%s: notes file %s is %d bytes, limit %d", action, path, size, researchNotesFileMaxBytes),
				Suggestion: researchNotesLimitSuggestion(path),
			}
		}
		worker := strings.TrimSuffix(name, ".jsonl")
		wf := researchWorkerFile{worker: worker}
		raw := strings.Split(string(data), "\n")
		for i, l := range raw {
			t := strings.TrimSpace(l)
			if t == "" {
				continue
			}
			var it ResearchNoteItem
			if jerr := json.Unmarshal([]byte(t), &it); jerr != nil {
				if i == len(raw)-1 {
					warnings = append(warnings, fmt.Sprintf("%s: the last line (line %d) has no line end and does not parse (%s): it is skipped, so its item is not merged. The next note call of %s drops it.",
						path, i+1, items.MaskLine(jerr.Error()), worker))
					continue
				}
				return nil, nil, nil, researchBadLineErr(action, path, i+1, jerr)
			}
			if _, ok := researchItemTaken[it.Kind]; !ok {
				warnings = append(warnings, fmt.Sprintf("%s line %d: kind %s is not %s: the line is skipped. Repair or delete the line by hand.",
					path, i+1, researchShown(it.Kind), researchOrList(researchItemKinds)))
				continue
			}
			wf.items = append(wf.items, it)
		}
		lines[name] = researchCountLines(data)
		files = append(files, wf)
	}
	return files, lines, warnings, nil
}

// researchReadQuoteChecks returns the quote-check items of
// <notesDir>/check.jsonl. Each check-run line is skipped. A line that does not
// parse is skipped with one warning that states the effect; it is not refused,
// because the check action appends to the file and does not drop a part line.
// A missing file gives none. action names the action in error texts.
func researchReadQuoteChecks(action, notesDir string) (checks []ResearchNoteItem, warnings []string, err error) {
	path := filepath.Join(notesDir, researchCheckFile)
	data, size, tooBig, err := researchReadLimited(path, researchNotesFileMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, researchInfra(action+":", path, err, researchRetry(action, path))
	}
	if tooBig {
		return nil, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s is %d bytes, limit %d", researchCheckFile, size, researchNotesFileMaxBytes),
			Suggestion: "Start a fresh research file, or delete check.jsonl by hand and run the check again.",
		}
	}
	for i, l := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		var it ResearchNoteItem
		if jerr := json.Unmarshal([]byte(t), &it); jerr != nil {
			warnings = append(warnings, fmt.Sprintf("%s line %d does not parse (%s): the line is skipped, so a not-found quote result it held does not turn its claim into a Gap line. Back up the file, then repair or delete the line by hand.",
				path, i+1, items.MaskLine(jerr.Error())))
			continue
		}
		if it.Kind == researchItemQuoteCheck {
			checks = append(checks, it)
		}
	}
	return checks, warnings, nil
}

// researchBodyLines splits a section body into lines with no line end.
func researchBodyLines(body string) []string {
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, "\r")
	}
	return lines
}

// researchTrimBlank drops the blank lines at both ends of lines.
func researchTrimBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// researchTable is a section body split around its first table.
type researchTable struct {
	before, after []string // lines before and after the table
	header        []string // the first table line and each rule line under it
	rows          []string // the other table lines, verbatim
}

// researchSplitTable splits the lines of a section body around its first run
// of table lines.
func researchSplitTable(lines []string) researchTable {
	var t researchTable
	state := 0 // 0 before, 1 table, 2 after
	for _, l := range lines {
		isRow := strings.HasPrefix(strings.TrimSpace(l), "|")
		switch {
		case state == 0 && !isRow:
			t.before = append(t.before, l)
		case state < 2 && isRow:
			cells, _ := researchSplitRow(l)
			if state == 0 || (len(t.rows) == 0 && researchAllSeparator(cells)) {
				t.header = append(t.header, l)
			} else {
				t.rows = append(t.rows, l)
			}
			state = 1
		default:
			state = 2
			t.after = append(t.after, l)
		}
	}
	return t
}

// researchJoinParts joins the non-empty parts with a blank line.
func researchJoinParts(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "\n\n")
}

// researchRenderTable returns the content of a table section: the text before
// the table, the header (or header when the body has none), rows, and the text
// after the table.
func researchRenderTable(t researchTable, header []string, rows []string) string {
	if len(t.header) > 0 {
		header = t.header
	}
	table := strings.Join(append(slices.Clone(header), rows...), "\n")
	return researchJoinParts(
		strings.Join(researchTrimBlank(t.before), "\n"),
		table,
		strings.Join(researchTrimBlank(t.after), "\n"),
	)
}

// researchReplaceSection returns data with the body of section name set to
// content (LF line ends) in the form of preplanBodyText, the form of the write
// action: a blank line, content, a line end, and a blank line when a heading
// follows. Line ends follow eol. A missing heading is a DataError
// (researchNoSectionErr) that names action and path, the research file.
func researchReplaceSection(action, path string, data []byte, name, content, eol string) ([]byte, error) {
	spans := researchSectionSpans(data)
	i := slices.IndexFunc(spans, func(s researchSpan) bool { return s.name == name })
	if i < 0 {
		return nil, researchNoSectionErr(action, path, name)
	}
	s := spans[i]
	body := preplanBodyText(data[:s.bodyStart], content, eol, s.bodyEnd < len(data))
	return slices.Concat(data[:s.bodyStart], []byte(body), data[s.bodyEnd:]), nil
}

// researchNoSectionErr is the DataError of a research file at path with no ##
// heading of section name outside a code fence. action names the action.
func researchNoSectionErr(action, path, name string) error {
	return &mcpserver.DataError{
		Msg:        fmt.Sprintf("%s: section %s of %s has no ## heading outside a code fence", action, name, path),
		Suggestion: fmt.Sprintf("Add the ## %s heading to %s by hand outside any code fence, or close a code fence above it that never closes, then run the %s again.", name, path, action),
	}
}

// researchSectionBody returns the body of section name, "" when it is absent.
func researchSectionBody(data []byte, name string) string {
	for _, s := range researchSectionSpans(data) {
		if s.name == name {
			return string(data[s.bodyStart:s.bodyEnd])
		}
	}
	return ""
}

// researchBlock is one "### " block of the Findings section.
type researchBlock struct {
	heading string   // the heading line
	id      string   // "Q<n>" of a "### Q<n>" heading, "" for another heading
	lines   []string // the lines after the heading, verbatim
}

// researchSplitBlocks splits the lines of the Findings body into the text
// before the first "### " heading and the blocks. A heading inside a code
// fence does not start a block. As in researchParse, only a "### " at the
// start of the line is a heading: an indented "### Q<n>" line and a code
// fence that never closes give a warning, because the block after them is
// not rebuilt and the merge adds a new block for its Q at the end.
func researchSplitBlocks(lines []string) (preamble []string, blocks []researchBlock, warnings []string) {
	var (
		fenceCh   byte
		fenceN    int
		fenceLine int
	)
	for k, l := range lines {
		ch, n, rest, isFence := researchIsFence(l)
		heading := false
		switch {
		case fenceCh != 0:
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
		case isFence:
			fenceCh, fenceN, fenceLine = ch, n, k+1
		case strings.HasPrefix(l, "### "):
			heading = true
		case researchQHeadingRe.MatchString(strings.TrimLeft(l, " ")):
			warnings = append(warnings, fmt.Sprintf("Findings line %q starts with spaces, so it is not a heading: its block is not rebuilt. Remove the spaces before ### by hand.", researchEcho(l)))
		}
		if heading {
			b := researchBlock{heading: l}
			if m := researchQHeadingRe.FindStringSubmatch(l); m != nil {
				b.id = m[1]
			}
			blocks = append(blocks, b)
			continue
		}
		if len(blocks) == 0 {
			preamble = append(preamble, l)
		} else {
			blocks[len(blocks)-1].lines = append(blocks[len(blocks)-1].lines, l)
		}
	}
	if fenceCh != 0 {
		warnings = append(warnings, fmt.Sprintf("Findings body line %d opens a code fence that never closes: each ### heading after it is read as text, so its block is not rebuilt. Close the fence by hand.", fenceLine))
	}
	return preamble, blocks, warnings
}

// researchSourceRow is one row of the Sources table of the research file.
type researchSourceRow struct {
	num    int
	idx    int      // index of the row line in the table rows of the file, -1 for a new row
	cells  []string // the six cells
	usedBy []string // the Used by entries, file order, then new entries
	added  bool     // usedBy holds an entry that the file row does not
}

// researchUsedBy splits a Used by cell into its entries.
func researchUsedBy(cell string) []string {
	var out []string
	for _, e := range strings.Split(cell, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// researchMergeBuild builds the research file in memory from the file and all
// notes. It reads the file and its notes; it writes nothing. researchMerge
// and the check action call it. See the merge rules of the research tool:
//   - Findings: each "### Q<n>" block with claim, inference, gap or conflict
//     notes lines is built again; each other block stays as the file holds it.
//   - Sources: each row of the file stays. A note source whose location
//     (researchNormalizeLocation) a row holds takes the lowest S<n> of such
//     rows; a new location takes the next number. Used by is updated.
//   - Search log: the rows of each Q id with search notes lines are built
//     again; the other rows stay.
//   - Sub-questions: each Status cell gets researchRowState of the new file.
//
// The quote-check items of the notes files and of check.jsonl change a claim,
// in a rebuilt block and in a kept block: not-found makes it a Gap line,
// unverified adds " [unverified]". The notes files come first, then
// check.jsonl; the last result for a claim wins. A quote-check line alone
// does not make a block rebuilt.
//
// action names the action that calls it (merge or check) in error texts.
func researchMergeBuild(action, researchFile, notesDir string) (data []byte, counts ResearchMergeCounts, warnings []string, err error) {
	old, size, tooBig, err := researchReadLimited(researchFile, researchMaxFileBytes)
	if err != nil {
		return nil, counts, nil, researchInfra(action+":", researchFile, err, researchRetry(action, researchFile))
	}
	if tooBig {
		return nil, counts, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s: %s is %d bytes, limit %d", action, researchFile, size, researchMaxFileBytes),
			Suggestion: researchFreshSuggestion,
		}
	}
	doc, w, err := researchParse(old)
	if err != nil {
		return nil, counts, nil, err
	}
	warnings = append(warnings, w...)
	files, lines, w, err := researchReadNotes(action, notesDir)
	if err != nil {
		return nil, counts, nil, err
	}
	warnings = append(warnings, w...)
	counts.lines = lines
	unmerged, w, err := researchUnmergedNotes(notesDir) // the merge.json read
	if err != nil {
		return nil, counts, nil, err
	}
	warnings = append(warnings, w...)
	counts.Merged = unmerged
	checks, w, err := researchReadQuoteChecks(action, notesDir)
	if err != nil {
		return nil, counts, nil, err
	}
	warnings = append(warnings, w...)
	// The quote-check lines of the notes files come before those of
	// check.jsonl, which the check action writes later.
	var ordered []ResearchNoteItem
	for _, f := range files {
		for _, it := range f.items {
			if it.Kind == researchItemQuoteCheck {
				ordered = append(ordered, it)
			}
		}
	}
	checks = append(ordered, checks...)
	// researchQuoteResult matches a check only through an S<n> source that
	// fits an int; say so for each check that it can never match.
	for _, c := range checks {
		if _, ok := researchSourceNum(c.Source); !ok {
			warnings = append(warnings, fmt.Sprintf("quote-check of %s has source %s, not S<n> with a number that fits: the check is ignored, so its claim stays as written.",
				researchShown(c.Q), researchShown(c.Source)))
		}
	}

	eol := preplanFileEOL(old)

	// Sources.
	srcTable := researchSplitTable(researchBodyLines(researchSectionBody(old, "Sources")))
	var fileRows []*researchSourceRow
	byKey := map[string]*researchSourceRow{}
	highest := 0
	for idx, l := range srcTable.rows {
		cells, _ := researchSplitRow(l)
		if len(cells) != 6 {
			warnings = append(warnings, fmt.Sprintf("Sources row %d (%s) has %d cells, not 6: it stays as it is, but no note source is matched to it and its Used by is not updated. Repair the row by hand.",
				idx+1, researchEcho(l), len(cells)))
			continue
		}
		m := researchSourceRowRe.FindStringSubmatch(cells[0])
		var (
			num  int
			nerr error
		)
		if m != nil {
			num, nerr = strconv.Atoi(m[1])
		}
		if m == nil || nerr != nil {
			warnings = append(warnings, fmt.Sprintf("Sources row %d has S# cell %s, not S<n> with a number that fits: it stays as it is, but no note source is matched to it and its Used by is not updated. Repair the cell by hand.",
				idx+1, researchShown(cells[0])))
			continue
		}
		row := &researchSourceRow{num: num, idx: idx, cells: cells, usedBy: researchUsedBy(cells[5])}
		fileRows = append(fileRows, row)
		highest = max(highest, num)
	}
	sortedRows := slices.Clone(fileRows)
	sort.SliceStable(sortedRows, func(i, j int) bool { return sortedRows[i].num < sortedRows[j].num })
	for _, row := range sortedRows {
		key := researchNormalizeLocation(row.cells[2])
		if first, dup := byKey[key]; dup {
			if first.num != row.num {
				warnings = append(warnings, fmt.Sprintf("Sources rows S%d and S%d hold the same location: note sources with it get S%d, the lower number, and S%d stays in the table as it is.", first.num, row.num, first.num, row.num))
			}
			continue
		}
		byKey[key] = row
	}
	var newRows []*researchSourceRow
	local := map[string]*researchSourceRow{} // "<worker>\x00<source id>" -> row
	noteKeys := map[string]bool{}
	for _, f := range files {
		for _, it := range f.items {
			if it.Kind != researchItemSource {
				continue
			}
			key := researchNormalizeLocation(it.Location)
			if noteKeys[key] {
				counts.SourcesDeduped++
			}
			noteKeys[key] = true
			row, ok := byKey[key]
			if !ok {
				highest++
				row = &researchSourceRow{num: highest, idx: -1, cells: []string{
					"S" + strconv.Itoa(highest), it.Title, it.Location, it.SourceKind, it.Date, "",
				}}
				byKey[key] = row
				newRows = append(newRows, row)
			}
			local[f.worker+"\x00"+it.ID] = row
		}
	}

	// Findings lines and Used by entries.
	findingQ := map[string][]string{} // Q id -> rebuilt lines
	var findingOrder []string
	searchQ := map[string]bool{}
	var searchRows []string
	for _, f := range files {
		for _, it := range f.items {
			switch it.Kind {
			case researchKindClaim, researchKindInference, researchKindGap, researchKindConflict:
			case researchItemSearch:
				searchQ[it.Q] = true
				searchRows = append(searchRows, researchRow(f.worker, it.Q, it.Query, it.Result))
				continue
			default:
				continue
			}
			var nums []int
			for _, s := range it.Sources {
				row, ok := local[f.worker+"\x00"+s]
				if !ok {
					warnings = append(warnings, fmt.Sprintf("%s.jsonl: source %s has no source line, left out", f.worker, researchShown(s)))
					continue
				}
				if !slices.Contains(nums, row.num) {
					nums = append(nums, row.num)
				}
				if entry := f.worker + ":" + it.Q; !slices.Contains(row.usedBy, entry) {
					row.usedBy = append(row.usedBy, entry)
					row.added = true
				}
			}
			refs := make([]string, len(nums))
			for i, n := range nums {
				refs[i] = fmt.Sprintf("[S%d]", n)
			}
			text := researchFlat(it.Text)
			var line string
			switch it.Kind {
			case researchKindClaim:
				line = researchClaimLine(text, researchFlat(it.Quote), it.Q, nums, refs, checks, &counts)
			case researchKindInference:
				line = "Inference: " + text
			case researchKindGap:
				line = "Gap: " + text
			case researchKindConflict:
				line = strings.TrimSpace("Conflict: " + text + " " + strings.Join(refs, " "))
			}
			if _, seen := findingQ[it.Q]; !seen {
				findingOrder = append(findingOrder, it.Q)
			}
			findingQ[it.Q] = append(findingQ[it.Q], line)
		}
	}

	next := old
	// Findings.
	preamble, blocks, w := researchSplitBlocks(researchBodyLines(researchSectionBody(old, "Findings")))
	warnings = append(warnings, w...)
	var parts []string
	if p := strings.Join(researchTrimBlank(preamble), "\n"); p != "" {
		parts = append(parts, p)
	}
	done := map[string]bool{}
	for _, b := range blocks {
		var body string
		if rebuilt, ok := findingQ[b.id]; ok && b.id != "" {
			if done[b.id] {
				// A second block of the same Q: the rebuilt block holds its
				// notes lines, so the second block is dropped.
				warnings = append(warnings, fmt.Sprintf("Findings holds a second block %s of %s: it was dropped with its %d non-blank line(s), and the rebuilt block holds the notes lines of %s. Keep one ### %s heading in the file.",
					researchShown(b.heading), b.id, researchNonBlank(b.lines), b.id, b.id))
				continue
			}
			done[b.id] = true
			body = strings.Join(rebuilt, "\n\n")
		} else {
			kept := researchTrimBlank(b.lines)
			if b.id != "" {
				for i, l := range kept {
					kept[i] = researchKeptClaim(l, b.id, checks, &counts, &warnings)
				}
			}
			body = strings.Join(kept, "\n")
		}
		parts = append(parts, researchJoinParts(b.heading, body))
	}
	rowIndex := map[string]int{}
	for i, r := range doc.Rows {
		if _, ok := rowIndex[r.ID]; !ok {
			rowIndex[r.ID] = i
		}
	}
	var missing []string
	for _, q := range findingOrder {
		if !done[q] {
			missing = append(missing, q)
		}
	}
	sort.SliceStable(missing, func(i, j int) bool {
		ri, iok := rowIndex[missing[i]]
		rj, jok := rowIndex[missing[j]]
		if iok != jok {
			return iok
		}
		return iok && ri < rj
	})
	for _, q := range missing {
		parts = append(parts, researchJoinParts("### "+q, strings.Join(findingQ[q], "\n\n")))
	}
	if next, err = researchReplaceSection(action, researchFile, next, "Findings", strings.Join(parts, "\n\n"), eol); err != nil {
		return nil, counts, nil, err
	}

	// Sources table.
	srcRows := slices.Clone(srcTable.rows)
	for _, row := range fileRows {
		if row.added {
			cells := slices.Clone(row.cells)
			cells[5] = strings.Join(row.usedBy, ", ")
			srcRows[row.idx] = researchRow(cells...)
		}
	}
	for _, row := range newRows {
		cells := slices.Clone(row.cells)
		cells[5] = strings.Join(row.usedBy, ", ")
		srcRows = append(srcRows, researchRow(cells...))
	}
	srcHeader := []string{"| S# | Title | Location | Kind | Date | Used by |", "|---|---|---|---|---|---|"}
	if next, err = researchReplaceSection(action, researchFile, next, "Sources", researchRenderTable(srcTable, srcHeader, srcRows), eol); err != nil {
		return nil, counts, nil, err
	}

	// Search log.
	logTable := researchSplitTable(researchBodyLines(researchSectionBody(next, "Search log")))
	var logRows []string
	for _, l := range logTable.rows {
		if cells, _ := researchSplitRow(l); len(cells) == 4 && searchQ[cells[1]] {
			continue
		}
		logRows = append(logRows, l)
	}
	logRows = append(logRows, searchRows...)
	logHeader := []string{"| Worker | Q# | Query or tool | Result |", "|---|---|---|---|"}
	if next, err = researchReplaceSection(action, researchFile, next, "Search log", researchRenderTable(logTable, logHeader, logRows), eol); err != nil {
		return nil, counts, nil, err
	}

	// Sub-questions Status cells.
	built, _, err := researchParse(next)
	if err != nil {
		return nil, counts, nil, err
	}
	if next, err = researchSetRowStates(action, researchFile, next, built); err != nil {
		return nil, counts, nil, err
	}
	for i, r := range built.Rows {
		if r.ID == "" {
			// researchSetRowStates skips such a row, so its Status cell keeps
			// its text: do not count a state that the file does not show.
			warnings = append(warnings, fmt.Sprintf("Sub-questions row %d has an empty # cell: its Status cell is not set and the row is not counted. Give the row a Q id by hand.", i+1))
			continue
		}
		switch researchRowState(built, r.ID) {
		case "answered":
			counts.Rows.Answered++
		case "gap":
			counts.Rows.Gap++
		default:
			counts.Rows.Open++
		}
	}
	return next, counts, warnings, nil
}

// researchClaimLine returns the Findings line of a claim. The last quote-check
// item with the same q, a source among nums and the same quote decides:
// not-found gives "Gap: quote not found in S<n>: <claim>" and counts in
// counts.ClaimsToGap, unverified adds " [unverified]" after the quote.
func researchClaimLine(text, quote, q string, nums []int, refs []string, checks []ResearchNoteItem, counts *ResearchMergeCounts) string {
	result, source := researchQuoteResult(q, quote, nums, checks)
	if result == "not-found" {
		counts.ClaimsToGap++
		return fmt.Sprintf("Gap: quote not found in %s: %s", source, text)
	}
	line := strings.TrimSpace("- " + text + " " + strings.Join(refs, " "))
	if quote != "" {
		line += ` — "` + quote + `"`
	}
	if result == "unverified" {
		line += " [unverified]"
	}
	return line
}

// researchQuoteResult returns the result and source of the last quote-check
// item with q, the quote and a source among nums; "" when none matches.
func researchQuoteResult(q, quote string, nums []int, checks []ResearchNoteItem) (result, source string) {
	for _, c := range checks {
		if c.Q != q || researchFlat(c.Quote) != quote {
			continue
		}
		n, ok := researchSourceNum(c.Source)
		if !ok || !slices.Contains(nums, n) {
			continue // a source that is not S<n> gets a warning in researchMergeBuild
		}
		result, source = c.Result, c.Source
	}
	return result, source
}

// researchSourceNum returns n of a quote-check source S<n>, and whether the
// source has that form with an n that fits an int.
func researchSourceNum(source string) (int, bool) {
	m := researchSourceRowRe.FindStringSubmatch(source)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// researchNonBlank returns the count of lines that are not blank.
func researchNonBlank(lines []string) int {
	n := 0
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// researchKeptClaim applies the quote results to line l of a kept block of q
// (a block with no notes lines, for example of a continued complete file). A
// claim line `- <claim> [S<n>] — "<quote>"` with a not-found result becomes
// "Gap: quote not found in S<n>: <claim>"; an unverified result adds
// " [unverified]" once. Every other line is returned as it is. A [S<n>] ref
// whose n does not fit an int adds a warning to warnings: no quote result
// applies through it.
func researchKeptClaim(l, q string, checks []ResearchNoteItem, counts *ResearchMergeCounts, warnings *[]string) string {
	t := strings.TrimSpace(l)
	if researchLineKind(t) != researchKindClaim {
		return l
	}
	i := strings.LastIndex(t, ` — "`)
	if i < 0 {
		return l
	}
	head, tail := t[:i], t[i+len(` — "`):]
	marked := strings.HasSuffix(tail, " [unverified]")
	tail = strings.TrimSuffix(tail, " [unverified]")
	if !strings.HasSuffix(tail, `"`) {
		return l
	}
	var nums []int
	for _, ref := range researchSourceRe.FindAllString(head, -1) {
		n, err := strconv.Atoi(strings.Trim(ref, "[S]"))
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("Findings %s: source ref %s is a number that does not fit, so no quote result applies to it. Repair the ref by hand.", q, researchEcho(ref)))
			continue
		}
		nums = append(nums, n)
	}
	switch result, source := researchQuoteResult(q, researchFlat(strings.TrimSuffix(tail, `"`)), nums, checks); result {
	case "not-found":
		counts.ClaimsToGap++
		text := strings.TrimSpace(researchSourceRe.ReplaceAllString(head[2:], ""))
		return fmt.Sprintf("Gap: quote not found in %s: %s", source, text)
	case "unverified":
		if !marked {
			return l + " [unverified]"
		}
	}
	return l
}

// researchSetRowStates sets the Status cell of each Sub-questions row of data
// to researchRowState of doc. Only the text of the last cell of a row changes;
// every other byte stays. A row whose Status cell holds the state already is
// left as it is, and each line keeps its own line end. A line that is not a
// row of 4 cells is skipped here; researchParse already warns about it. A
// missing heading is the DataError of researchNoSectionErr for action and
// path, the research file.
func researchSetRowStates(action, path string, data []byte, doc ResearchDoc) ([]byte, error) {
	spans := researchSectionSpans(data)
	i := slices.IndexFunc(spans, func(s researchSpan) bool { return s.name == "Sub-questions" })
	if i < 0 {
		return nil, researchNoSectionErr(action, path, "Sub-questions")
	}
	s := spans[i]
	lines := strings.Split(string(data[s.bodyStart:s.bodyEnd]), "\n")
	var (
		fenceCh byte
		fenceN  int
	)
	for k, raw := range lines {
		l := strings.TrimRight(raw, "\r")
		ch, n, rest, isFence := researchIsFence(l)
		switch {
		case fenceCh != 0:
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
			continue
		case isFence:
			fenceCh, fenceN = ch, n
			continue
		}
		cells, ok := researchSplitRow(l)
		if !ok || len(cells) != 4 || cells[0] == "#" || cells[0] == "" || researchAllSeparator(cells) {
			continue
		}
		state := researchRowState(doc, cells[0])
		if cells[3] == state {
			continue
		}
		// researchSplitRow found the leading "|" of the row, so
		// researchSetLastCell always finds a cell border here.
		if updated, ok := researchSetLastCell(l, state); ok {
			lines[k] = updated + strings.TrimPrefix(raw, l)
		}
	}
	return slices.Concat(data[:s.bodyStart], []byte(strings.Join(lines, "\n")), data[s.bodyEnd:]), nil
}

// researchSetLastCell returns the table line l with the text of its last cell
// set to value. A "\|" inside a cell is not a cell border.
func researchSetLastCell(l, value string) (string, bool) {
	t := strings.TrimRight(l, " \t")
	closed := strings.HasSuffix(t, "|") && !strings.HasSuffix(t, `\|`)
	body := t
	if closed {
		body = t[:len(t)-1]
	}
	for i := len(body) - 1; i >= 0; i-- {
		if body[i] == '|' && (i == 0 || body[i-1] != '\\') {
			out := body[:i+1] + " " + value + " "
			if closed {
				out += "|"
			}
			return out, true
		}
	}
	return "", false
}
