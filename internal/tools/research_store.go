package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// The research file store: names, lookup, skeleton, status writer, notes
// folder layout, parser and row state of a research file. The research tool,
// the dashboard route and the check action share it, so no caller damages a
// header line or parses a research file on its own.

// researchTitleMarker starts line 1 of each research file.
const researchTitleMarker = "# Research:"

// researchMaxSubQuestions is the most Sub-questions rows a research file holds.
const researchMaxSubQuestions = 12

// researchMaxFileBytes is the largest research file the status writer reads.
const researchMaxFileBytes = 8 << 20

// researchStatusHeadBytes is the part of a research file, counted from byte 1,
// in which the Status line must start.
const researchStatusHeadBytes = 4096

// researchNotesFilesMax is the most files a notes folder holds.
const researchNotesFilesMax = 100

// researchNotesFileMaxBytes is the read bound of a notes file, merge.json and
// check.jsonl.
const researchNotesFileMaxBytes = 1 << 20

const (
	// researchMergeFile lists, for each notes file, the count of lines that the
	// merge action already took in.
	researchMergeFile = "merge.json"
	// researchCheckFile holds the quote-check items and the check-run lines.
	researchCheckFile = "check.jsonl"
	// researchCheckRunKind is the kind of a check-run line of researchCheckFile.
	researchCheckRunKind = "check-run"

	researchStatusPrefix = "**Status:** "
)

// ResearchStatuses are the values of the Status line of a research file. The
// preplan status list is a separate list, so the preplan parity test stays.
var ResearchStatuses = []string{"in progress", "polishing", "complete", "partial", "paused"}

// researchSections are the section headings of a research file, in file order.
var researchSections = []string{"Question", "Sub-questions", "Findings", "Sources", "Search log", "Answer", "Open questions"}

// Seams of the research file store. Tests replace them.
var (
	researchNow      = time.Now    // clock seam
	researchReadFile = os.ReadFile // read seam of every research file read
	researchRename   = os.Rename   // rename seam of each temp-file write
	researchReadDir  = os.ReadDir  // list seam: the research folder and the notes folder

	researchCreateTemp = os.CreateTemp // temp-file seam of each temp-file write
	researchChmod      = os.Chmod      // mode seam of each temp-file write
)

// researchDatePattern is the date prefix of a research file name, with the
// date in group 1. A pattern adds the slug after it.
const researchDatePattern = `^([0-9]{4}-[0-9]{2}-[0-9]{2})-`

// researchFindFiles returns the names in dir that are research files of slug:
// YYYY-MM-DD-<slug>.md or YYYY-MM-DD-<slug>.<n>.md. The names are in lookup
// order: newest date first, then the highest n. A name with no n counts as 1.
// A missing dir gives no names and no error. The notes folder of a file
// (<stem>.notes) and every other name is skipped.
func researchFindFiles(dir, slug string) ([]string, error) {
	entries, err := researchReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	re := regexp.MustCompile(researchDatePattern + regexp.QuoteMeta(slug) + `(?:\.([0-9]+))?\.md$`)
	type hit struct {
		name, date string
		n          int
	}
	var hits []hit
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := re.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n := 1
		if m[2] != "" {
			if n, err = strconv.Atoi(m[2]); err != nil {
				continue
			}
		}
		hits = append(hits, hit{name: e.Name(), date: m[1], n: n})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].date != hits[j].date {
			return hits[i].date > hits[j].date
		}
		return hits[i].n > hits[j].n
	})
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.name
	}
	return names, nil
}

// researchNewFileName returns the name of a new research file of slug. The
// first file of a UTC date is YYYY-MM-DD-<slug>.md. A fresh file of the same
// date is YYYY-MM-DD-<slug>.<n>.md with n one above the highest n of that
// date, so n starts at 2. A slug never holds a dot, so the name of a topic
// like "foo 2" (foo-2) never clashes with the second file of "foo" (foo.2).
func researchNewFileName(dir, slug string, now time.Time) (string, error) {
	existing, err := researchFindFiles(dir, slug)
	if err != nil {
		return "", err
	}
	date := now.UTC().Format("2006-01-02")
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(date+"-"+slug) + `(?:\.([0-9]+))?\.md$`)
	highest := 0
	for _, name := range existing {
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		n := 1
		if m[1] != "" {
			if n, err = strconv.Atoi(m[1]); err != nil {
				continue
			}
		}
		highest = max(highest, n)
	}
	if highest == 0 {
		return date + "-" + slug + ".md", nil
	}
	return date + "-" + slug + "." + strconv.Itoa(highest+1) + ".md", nil
}

// researchSkeleton returns the text of a new research file: the heading, the
// four header lines and the seven empty sections.
func researchSkeleton(topic, caller string, now time.Time) []byte {
	var b strings.Builder
	b.WriteString(researchTitleMarker + " " + topic + "\n\n")
	b.WriteString(researchStatusPrefix + ResearchStatuses[0] + "\n\n")
	b.WriteString("**Started:** " + now.UTC().Format(time.RFC3339) + "\n\n")
	b.WriteString("**Caller:** " + caller + "\n\n")
	b.WriteString("**Validation:** not checked\n\n")
	b.WriteString("## Question\n\n")
	b.WriteString("## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n\n")
	b.WriteString("## Findings\n\n")
	b.WriteString("## Sources\n\n| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n\n")
	b.WriteString("## Search log\n\n| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n\n")
	b.WriteString("## Answer\n\n")
	b.WriteString("## Open questions\n")
	return []byte(b.String())
}

// researchNotesDir returns the notes folder of a research file: the path with
// ".md" removed and ".notes" added.
func researchNotesDir(researchFile string) string {
	return strings.TrimSuffix(researchFile, ".md") + ".notes"
}

// researchCheckTopic trims topic and returns its slug. It uses preplanSlug, so
// a research file and a preplan file follow one slug rule and one topic limit
// (preplanTopicMaxChars). A bad topic returns the DomainError of preplanSlug.
func researchCheckTopic(action, topic string) (slug string, err error) {
	return preplanSlug(action, strings.TrimSpace(topic))
}

// researchIsFence reports whether line opens or closes a code fence. It
// returns the fence character, the length of the run and the text after it.
func researchIsFence(line string) (ch byte, n int, rest string, ok bool) {
	t := line
	for i := 0; i < 3 && strings.HasPrefix(t, " "); i++ {
		t = t[1:]
	}
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return 0, 0, "", false
	}
	ch = t[0]
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, t[n:], true
}

// researchStatusSpan finds the first Status line outside a code fence that
// starts in the first researchStatusHeadBytes bytes of data. start and end
// are byte offsets of the line without its line feed (a CR stays inside).
func researchStatusSpan(data []byte) (start, end int, found bool) {
	var fenceCh byte
	fenceN := 0
	pos := 0
	for pos < len(data) && pos < researchStatusHeadBytes {
		end = pos + bytes.IndexByte(data[pos:], '\n')
		if end < pos {
			end = len(data)
		}
		line := strings.TrimRight(string(data[pos:end]), "\r")
		ch, n, rest, isFence := researchIsFence(line)
		switch {
		case fenceCh != 0:
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
		case isFence:
			fenceCh, fenceN = ch, n
		case strings.HasPrefix(line, researchStatusPrefix) && pos+len(researchStatusPrefix) <= researchStatusHeadBytes:
			return pos, end, true
		}
		pos = end + 1
	}
	return 0, 0, false
}

// researchReadLimited reads path through researchReadFile. A file over limit
// bytes returns tooBig true and its size, with no data. A file that Stat sees
// as too big is not read.
func researchReadLimited(path string, limit int) (data []byte, size int, tooBig bool, err error) {
	if info, serr := os.Stat(path); serr == nil && info.Size() > int64(limit) {
		return nil, int(info.Size()), true, nil
	}
	data, err = researchReadFile(path)
	if err != nil {
		return nil, 0, false, err
	}
	if len(data) > limit {
		return nil, len(data), true, nil
	}
	return data, len(data), false, nil
}

// researchInfra builds the InfraError of a failed read, list or write. The
// cause is masked by items.MaskLine.
func researchInfra(what, path string, cause error, suggestion string) error {
	return &mcpserver.InfraError{
		Msg:        fmt.Sprintf("%s %s: %s", what, path, items.MaskLine(cause.Error())),
		Suggestion: suggestion,
		Cause:      cause,
	}
}

// researchSetStatus changes the first Status line of the research file at path
// to status and keeps every other byte, a CR before a line feed included. The
// Status line is the first line outside a code fence that starts with
// "**Status:** " in the first researchStatusHeadBytes bytes. The same status
// as the file holds writes nothing. The new bytes go through a temp file in the
// same folder and researchRename. DashboardSetResearchStatus calls it.
//
// Errors: a status outside ResearchStatuses gives a DomainError. A file over
// researchMaxFileBytes and a file with no Status line give a DataError. A
// failed read, write or rename gives an InfraError; the file stays as it was.
func researchSetStatus(path, status string) error {
	if !slices.Contains(ResearchStatuses, status) {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("research status %q is not one of: %s", status, strings.Join(ResearchStatuses, ", ")),
			Suggestion: "Pick one of: " + strings.Join(ResearchStatuses, ", ") + ".",
		}
	}
	readSuggestion := fmt.Sprintf("Check the permissions of %s, then try the status change again.", path)
	data, size, tooBig, err := researchReadLimited(path, researchMaxFileBytes)
	if err != nil {
		return researchInfra("research file", path+": read failed", err, readSuggestion)
	}
	if tooBig {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("research file %s is %d bytes, limit %d", path, size, researchMaxFileBytes),
			Suggestion: "Start a fresh file with the research skill.",
		}
	}
	start, end, found := researchStatusSpan(data)
	if !found {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("research file %s has no **Status:** line in its first %d bytes", path, researchStatusHeadBytes),
			Suggestion: "Add a **Status:** line near the top of the research file by hand, then try again.",
		}
	}
	line := data[start:end]
	replacement := researchStatusPrefix + status
	if bytes.HasSuffix(line, []byte("\r")) {
		replacement += "\r"
		line = line[:len(line)-1]
	}
	if strings.TrimSpace(strings.TrimPrefix(string(line), researchStatusPrefix)) == status {
		return nil
	}
	next := make([]byte, 0, len(data)-(end-start)+len(replacement))
	next = append(next, data[:start]...)
	next = append(next, replacement...)
	next = append(next, data[end:]...)
	return researchWriteReplace(path, next, readSuggestion)
}

// researchWriteReplace replaces the file at path with data: temp file in the
// same folder, then researchRename. The mode of the old file stays. A failure
// removes the temp file and leaves the old file as it was.
func researchWriteReplace(path string, data []byte, suggestion string) error {
	tmp, err := researchCreateTemp(filepath.Dir(path), ".research-*.tmp")
	if err != nil {
		return researchInfra("research file", path+": write failed", err, suggestion)
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		if info, serr := os.Stat(path); serr == nil {
			werr = researchChmod(tmpName, info.Mode().Perm())
		}
	}
	if werr != nil {
		_ = os.Remove(tmpName)
		return researchInfra("research file", path+": write failed", werr, suggestion)
	}
	if err := researchRename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return researchInfra("research file", path+": rename failed", err, suggestion)
	}
	return nil
}

// researchUnmergedNotes counts the notes lines that merge.json does not list.
// Each <worker-id>.jsonl file of notesDir counts, check.jsonl does not. See
// the notes folder layout of the research file store: researchNote writes the
// notes files, researchMerge writes merge.json, and researchContext and the
// merge build read them through this function.
//
// A missing notes folder gives 0. A missing merge.json counts every line. A
// merge.json that does not parse counts every line and gives one warning. A
// notes file with fewer lines than merge.json lists gives 0 for that file and
// one warning. More than researchNotesFilesMax files, a file over
// researchNotesFileMaxBytes, and a merge.json over that size give a DataError.
// A failed list or read gives an InfraError.
func researchUnmergedNotes(notesDir string) (count int, warnings []string, err error) {
	runAgain := func() string {
		return fmt.Sprintf("Check the permissions of %s, then run the research skill again.", notesDir)
	}
	entries, err := researchReadDir(notesDir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, researchInfra("notes folder", notesDir, err, runAgain())
	}
	if len(entries) > researchNotesFilesMax {
		return 0, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("notes folder %s holds %d files, limit %d", notesDir, len(entries), researchNotesFilesMax),
			Suggestion: researchNotesLimitSuggestion(notesDir),
		}
	}

	merged := map[string]int{}
	mergePath := filepath.Join(notesDir, researchMergeFile)
	mergeData, mergeSize, tooBig, err := researchReadLimited(mergePath, researchNotesFileMaxBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// No merge.json: every line counts.
	case err != nil:
		return 0, nil, researchInfra("notes file", mergePath, err, fmt.Sprintf("Check the permissions of %s, then run the research skill again.", mergePath))
	case tooBig:
		return 0, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s is %d bytes, limit %d", researchMergeFile, mergeSize, researchNotesFileMaxBytes),
			Suggestion: "Delete merge.json by hand. The next merge builds it again from every notes line.",
		}
	default:
		if jerr := json.Unmarshal(mergeData, &merged); jerr != nil {
			merged = map[string]int{}
			warnings = append(warnings, "merge.json does not parse, every notes line counts as unmerged")
		}
	}

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jsonl") || name == researchCheckFile {
			continue
		}
		path := filepath.Join(notesDir, name)
		data, size, tooBig, rerr := researchReadLimited(path, researchNotesFileMaxBytes)
		if rerr != nil {
			return 0, nil, researchInfra("notes file", path, rerr, fmt.Sprintf("Check the permissions of %s, then run the research skill again.", path))
		}
		if tooBig {
			return 0, nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("notes file %s is %d bytes, limit %d", path, size, researchNotesFileMaxBytes),
				Suggestion: researchNotesLimitSuggestion(path),
			}
		}
		lines := researchCountLines(data)
		listed := merged[name]
		if lines < listed {
			warnings = append(warnings, fmt.Sprintf("notes file %s holds %d lines, fewer than the %d that merge.json lists", name, lines, listed))
			continue
		}
		count += lines - listed
	}
	return count, warnings, nil
}

// researchCountLines counts the lines of data that hold more than white space.
func researchCountLines(data []byte) int {
	n := 0
	for _, l := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(l)) > 0 {
			n++
		}
	}
	return n
}

// researchReadCheckRuns counts the check-run lines of <notesDir>/check.jsonl.
// The check action writes one line for each call. A quote-check line is not
// counted. A line that does not parse is skipped with one warning. A missing
// file gives 0. A file over researchNotesFileMaxBytes gives a DataError, a
// failed read an InfraError.
func researchReadCheckRuns(notesDir string) (count int, warnings []string, err error) {
	path := filepath.Join(notesDir, researchCheckFile)
	data, size, tooBig, err := researchReadLimited(path, researchNotesFileMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, researchInfra("check file", path, err, fmt.Sprintf("Check the permissions of %s, then call the action again.", path))
	}
	if tooBig {
		return 0, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s is %d bytes, limit %d", researchCheckFile, size, researchNotesFileMaxBytes),
			Suggestion: "Start a fresh research file, or delete check.jsonl by hand and run the check again.",
		}
	}
	for i, l := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		var item struct {
			Kind string `json:"kind"`
		}
		if jerr := json.Unmarshal(l, &item); jerr != nil {
			warnings = append(warnings, fmt.Sprintf("%s line %d does not parse (%s): the line is skipped and does not count as a check run. Back up the file, then repair or delete the line by hand.",
				path, i+1, items.MaskLine(jerr.Error())))
			continue
		}
		if item.Kind == researchCheckRunKind {
			count++
		}
	}
	return count, warnings, nil
}

// ResearchDoc is a parsed research file, built by researchParse. The dashboard
// header scanners (dashboardResearchHeader, dashboardCardResearchScan) still
// read the Started, Caller and Validation lines on their own.
type ResearchDoc struct {
	Status    string                    // first Status line outside a fence in the first 4096 bytes, "" when none
	Questions []string                  // each **Question:** and **Added question:** line, file order
	Depth     string                    // **Depth:** line, "" for the older form
	Format    string                    // **Format:** line, "" for the older form
	Rows      []ResearchRow             // Sub-questions table rows, file order
	Blocks    map[string][]ResearchLine // Findings: "Q<n>" of each "### Q<n>" block -> its lines
	OpenFence int                       // line of a code fence that does not close, 0 when none
}

// ResearchRow holds the four cells of a Sub-questions row.
type ResearchRow struct{ ID, Text, Lane, Status string }

// ResearchLine is a line of a Findings block. Kind is claim, inference, gap,
// conflict or text. Text is the line without its outer white space.
type ResearchLine struct{ Kind, Text string }

const (
	researchKindClaim     = "claim"
	researchKindInference = "inference"
	researchKindGap       = "gap"
	researchKindConflict  = "conflict"
	researchKindText      = "text"
)

var (
	researchSourceRe   = regexp.MustCompile(`\[S[0-9]+\]`)
	researchQHeadingRe = regexp.MustCompile(`^### (Q[0-9]+)\b`)
	researchSepCellRe  = regexp.MustCompile(`^:?-+:?$`)
)

// researchLineKind classifies one non-blank line of a Findings block.
func researchLineKind(t string) string {
	switch {
	case (strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ")) && researchSourceRe.MatchString(t):
		return researchKindClaim
	case strings.HasPrefix(t, "Inference:"):
		return researchKindInference
	case strings.HasPrefix(t, "Gap:"):
		return researchKindGap
	case strings.HasPrefix(t, "Conflict:"):
		return researchKindConflict
	}
	return researchKindText
}

// researchSplitRow splits a table line into trimmed cells. A "\|" stays in its
// cell as "|". ok is false when the line is not a table line.
func researchSplitRow(line string) (cells []string, ok bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "|") {
		return nil, false
	}
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	var cur strings.Builder
	for i := 0; i < len(t); i++ {
		switch {
		case t[i] == '\\' && i+1 < len(t) && t[i+1] == '|':
			cur.WriteByte('|')
			i++
		case t[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(t[i])
		}
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells, true
}

// researchParse parses a research file. Lines inside a code fence never count
// as a heading, a header line or a row. See ResearchDoc for the fields.
//
// Warnings: no Status line in the first 4096 bytes, a Sub-questions line that
// is not a row of 4 cells, a code fence that does not close. Two Sub-questions
// rows with one # cell give a DataError; doc then holds what was parsed.
func researchParse(data []byte) (doc ResearchDoc, warnings []string, err error) {
	if start, end, found := researchStatusSpan(data); found {
		doc.Status = strings.TrimSpace(string(data[start:end])[len(researchStatusPrefix):])
	} else {
		warnings = append(warnings, fmt.Sprintf("no **Status:** line in the first %d bytes", researchStatusHeadBytes))
	}

	var (
		section, block string
		fenceCh        byte
		fenceN         int
		fenceLine      int
		dupErr         error
		seen           = map[string]int{} // # cell -> row number
	)
	doc.Blocks = map[string][]ResearchLine{}
	for i, raw := range strings.Split(string(data), "\n") {
		ln := i + 1
		line := strings.TrimRight(raw, "\r")
		ch, n, rest, isFence := researchIsFence(line)
		if fenceCh != 0 {
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			} else if section == "Findings" && block != "" && strings.TrimSpace(line) != "" {
				doc.Blocks[block] = append(doc.Blocks[block], ResearchLine{Kind: researchKindText, Text: strings.TrimSpace(line)})
			}
			continue
		}
		if isFence {
			fenceCh, fenceN, fenceLine = ch, n, ln
			continue
		}

		switch {
		case strings.HasPrefix(line, "# "):
			section, block = "", ""
			continue
		case strings.HasPrefix(line, "## "):
			section, block = strings.TrimSpace(line[3:]), ""
			continue
		case strings.HasPrefix(line, "### "):
			block = ""
			if m := researchQHeadingRe.FindStringSubmatch(line); m != nil && section == "Findings" {
				block = m[1]
				if _, ok := doc.Blocks[block]; !ok {
					doc.Blocks[block] = []ResearchLine{}
				}
			}
			continue
		}

		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "**Question:**"):
			doc.Questions = append(doc.Questions, strings.TrimSpace(strings.TrimPrefix(t, "**Question:**")))
			continue
		case strings.HasPrefix(t, "**Added question:**"):
			doc.Questions = append(doc.Questions, strings.TrimSpace(strings.TrimPrefix(t, "**Added question:**")))
			continue
		case strings.HasPrefix(t, "**Depth:**"):
			if doc.Depth == "" {
				doc.Depth = strings.TrimSpace(strings.TrimPrefix(t, "**Depth:**"))
			}
			continue
		case strings.HasPrefix(t, "**Format:**"):
			if doc.Format == "" {
				doc.Format = strings.TrimSpace(strings.TrimPrefix(t, "**Format:**"))
			}
			continue
		}

		switch {
		case section == "Sub-questions" && t != "":
			cells, ok := researchSplitRow(t)
			if !ok || len(cells) != 4 {
				warnings = append(warnings, fmt.Sprintf("Sub-questions line %d is not a table row of 4 cells", ln))
				continue
			}
			if cells[0] == "#" || researchAllSeparator(cells) {
				continue // the header row and the rule under it
			}
			row := ResearchRow{ID: cells[0], Text: cells[1], Lane: cells[2], Status: cells[3]}
			doc.Rows = append(doc.Rows, row)
			if row.ID != "" && dupErr == nil {
				if first, dup := seen[row.ID]; dup {
					dupErr = &mcpserver.DataError{
						Msg:        fmt.Sprintf("Sub-questions rows %d and %d hold the same # cell", first, len(doc.Rows)),
						Suggestion: "Give each Sub-questions row its own Q id by hand, then try again.",
					}
				} else {
					seen[row.ID] = len(doc.Rows)
				}
			}
		case section == "Findings" && block != "" && t != "":
			doc.Blocks[block] = append(doc.Blocks[block], ResearchLine{Kind: researchLineKind(t), Text: t})
		}
	}
	if fenceCh != 0 {
		doc.OpenFence = fenceLine
		warnings = append(warnings, fmt.Sprintf("a code fence opens at line %d and does not close", fenceLine))
	}
	return doc, warnings, dupErr
}

// researchAllSeparator reports whether every cell is a table rule like ---.
func researchAllSeparator(cells []string) bool {
	for _, c := range cells {
		if !researchSepCellRe.MatchString(c) {
			return false
		}
	}
	return true
}

// researchRowState returns the state of the Sub-questions row with id (a "Q<n>"
// id): answered with 1 or more claim lines in its Findings block, gap with gap
// lines only, open with no claim, no gap, or no block.
func researchRowState(doc ResearchDoc, id string) string {
	claims, gaps := 0, 0
	for _, l := range doc.Blocks[id] {
		switch l.Kind {
		case researchKindClaim:
			claims++
		case researchKindGap:
			gaps++
		}
	}
	switch {
	case claims > 0:
		return "answered"
	case gaps > 0:
		return "gap"
	}
	return "open"
}
