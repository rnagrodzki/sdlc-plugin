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

// The check action of the research tool: the tool checks of the rule table,
// the file quote check, the Validation line, the final status and the delete
// of the notes folder. Write order of one call:
//   - read the file, check.jsonl and the notes; build the merge in memory;
//     run the rule table and the quote check on the built file. Nothing is
//     written when a read fails.
//   - append one quote-check line for each file quote that is not found, and
//     one check-run line, to check.jsonl in one write.
//   - run the merge (researchMerge), which turns each not-found claim into a
//     Gap line. The check-run line of the append stays when the merge fails: the
//     call counts as one round.
//   - write the Validation line, and with final true the status, in one write.
//   - with final true and no failed check, delete the notes folder.

// researchRemoveAll deletes the notes folder after a complete check. Tests
// replace it.
var researchRemoveAll = os.RemoveAll // test seam

// researchQuoteFileMaxBytes is the largest repository file that the quote
// check reads.
const researchQuoteFileMaxBytes = 1 << 20

// researchCheckDetailMaxRunes is the longest detail of a failed check, the cut
// marker not counted.
const researchCheckDetailMaxRunes = 300

// The next texts of the check action, one for each row of the outcome table.
const (
	researchNextCheckPass      = "All tool checks pass. Run the J checks, then polish the Answer."
	researchNextCheckRound     = "Run one extra round for the rows of the failed checks, then call check again. A quick run polishes the Answer instead."
	researchNextCheckNoRound   = "No extra round is left. Write each open item as a Gap line or an Open questions bullet, then polish the Answer."
	researchNextCheckComplete  = "Research complete. Print the return lines."
	researchNextCheckDeleteFmt = "Research complete. Delete the notes folder %s, then print the return lines."
	researchNextCheckPartial   = "Research partial. Print the return lines with the gap count."

	researchCheckBoundSuggestion = "Run the check with final: true to end the run, or start a fresh file with the fresh flag."
	researchValidationPrefix     = "**Validation:**"
)

// The rule ids of the rule table, in table order.
const (
	researchRuleQuestionFields = "question-fields"
	researchRuleSubqRows       = "subq-rows"
	researchRuleSubqOpen       = "subq-open"
	researchRuleFindingsBlock  = "findings-block"
	researchRuleClaimSource    = "claim-source"
	researchRuleFindingsQuote  = "findings-quote"
	researchRuleConflictSrc    = "conflict-sources"
	researchRuleSourcesCited   = "sources-cited"
	researchRuleSourcesUsed    = "sources-used"
	researchRuleSourcesFields  = "sources-fields"
	researchRulePrimarySource  = "primary-source"
	researchRuleSearchlogRow   = "searchlog-row"
	researchRuleGapQueries     = "gap-queries"
	researchRuleAnswerCoverage = "answer-coverage"
	researchRuleOpenqBullets   = "openq-bullets"
	researchRuleQuoteNotFound  = "quote-not-found"
)

// The quote results of the quote table.
const (
	researchQuoteFound      = "found"
	researchQuoteNotFound   = "not-found"
	researchQuoteUnverified = "unverified"
)

// The details of an unverified file quote.
const (
	researchQuoteNoRoot  = "active worktree not found"
	researchQuoteOutside = "path outside the repository"
	researchQuoteTooBig  = "file over 1 MiB"
	researchQuoteAbsent  = "file absent"
	researchQuoteNoRead  = "file unreadable"
	researchQuoteMarker  = "quote holds a mask or cut marker"
)

// researchQuestionLabels are the Question lines that question-fields needs.
var researchQuestionLabels = []string{"Question", "Scope in", "Scope out", "Done when"}

// researchPrimaryKinds are the source kinds that primary-source accepts.
var researchPrimaryKinds = []string{"primary", "code", "doc"}

// researchQuoteGapRe matches the Gap line that the merge writes for a claim
// with a not-found quote, with the source id in group 1.
var researchQuoteGapRe = regexp.MustCompile(`^Gap: quote not found in S([0-9]+):`)

// researchMarkerRe matches a marker of items.MaskText or telemetry.Redact.
var researchMarkerRe = regexp.MustCompile(`\[(?:[a-z\-]+:)?REDACTED[^\]]*\]`)

// ResearchFailedCheck is one failed tool check.
type ResearchFailedCheck struct {
	Rule    string `json:"rule" jsonschema_description:"The rule id of the rule table. Example: findings-quote"`
	Section string `json:"section" jsonschema_description:"The section of the research file the rule checks. Example: Findings"`
	Q       string `json:"q" jsonschema_description:"The sub-question id, empty when the rule is not about one row. Example: Q2"`
	Detail  string `json:"detail" jsonschema_description:"What failed. Masked, then cut to 300 characters with the marker [cut]."`
}

// ResearchCheckOut is the output of the check action.
type ResearchCheckOut struct {
	Summary          string                `json:"summary"`
	Next             string                `json:"next"`
	ResearchFile     string                `json:"researchFile" jsonschema_description:"The absolute path of the research file that the call used."`
	ValidationLine   string                `json:"validationLine" jsonschema_description:"The Validation line that the call wrote."`
	Complete         bool                  `json:"complete" jsonschema_description:"true when final was true and no check failed."`
	Status           string                `json:"status" jsonschema_description:"The Status line of the file after the call."`
	ClaimsToGap      int                   `json:"claimsToGap" jsonschema_description:"The count of claims that a not-found quote turned into a Gap line in the merge of this call."`
	QuotesUnverified int                   `json:"quotesUnverified" jsonschema_description:"The count of quotes with the result unverified."`
	Gaps             int                   `json:"gaps" jsonschema_description:"The count of Sub-questions rows with Gap lines only."`
	CheckRuns        int                   `json:"checkRuns" jsonschema_description:"The count of check runs in check.jsonl, this call included."`
	FailedChecks     []ResearchFailedCheck `json:"failedChecks" jsonschema_description:"Each failed tool check, in rule table order."`
	Warnings         []string              `json:"warnings,omitempty"`
}

// researchQuoteCheck is the quote result of one claim.
type researchQuoteCheck struct {
	q, source, quote, result, detail string
}

// researchCheckSource is one row of the Sources table.
type researchCheckSource struct {
	num            int
	location, kind string
}

// researchCheck runs the check action on the newest research file of the
// topic. activeRoot resolves the active worktree, the root of every file
// quote. See the write order at the top of this file.
func researchCheck(mainRoot string, activeRoot func() (string, error), in ResearchIn) (any, error) {
	const action = researchActionCheck
	path, data, err := researchOpenNewest(action, mainRoot, in.Topic)
	if err != nil {
		return nil, err
	}
	doc, _, err := researchParse(data)
	if err != nil {
		return nil, err
	}
	if doc.Status == "" {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("research file %s has no **Status:** line in its first %d bytes", path, researchStatusHeadBytes),
			Suggestion: researchStatusLineSuggestion,
		}
	}
	notesDir := researchNotesDir(path)
	checkPath := filepath.Join(notesDir, researchCheckFile)
	appendRetry := fmt.Sprintf("Check the permissions of %s, then run the check again.", checkPath)

	// Reads, then the rule table and the quote table in memory.
	priorRuns, _, err := researchReadCheckRuns(notesDir)
	if err != nil {
		return nil, researchCheckReadErr(err, checkPath, appendRetry)
	}
	built, _, _, err := researchMergeBuild(action, path, notesDir)
	if err != nil {
		return nil, err
	}
	bdoc, _, err := researchParse(built)
	if err != nil {
		return nil, err
	}
	quotes := researchCheckQuotes(built, bdoc, activeRoot)
	failed := researchCheckRules(built, bdoc, quotes)

	// researchCheckAppend: the quote-check lines and the check-run line, in one append.
	var lines [][]byte
	for _, qc := range quotes {
		if qc.result != researchQuoteNotFound {
			continue
		}
		line, jerr := json.Marshal(ResearchNoteItem{Kind: researchItemQuoteCheck, Q: qc.q, Source: qc.source, Quote: qc.quote, Result: researchQuoteNotFound})
		if jerr != nil {
			return nil, researchInfra("check file", checkPath, jerr, appendRetry)
		}
		lines = append(lines, line)
	}
	run, jerr := json.Marshal(struct {
		Kind   string `json:"kind"`
		At     string `json:"at"`
		Final  bool   `json:"final"`
		Failed int    `json:"failed"`
	}{researchCheckRunKind, researchNow().UTC().Format(time.RFC3339), in.Final, len(failed)})
	if jerr != nil {
		return nil, researchInfra("check file", checkPath, jerr, appendRetry)
	}
	lines = append(lines, run)
	if err := researchCheckAppend(notesDir, checkPath, lines, appendRetry); err != nil {
		return nil, err
	}
	checkRuns := priorRuns + 1

	// researchMerge: the merge write order of the merge action.
	merged, err := researchMerge(mainRoot, in)
	if err != nil {
		return nil, err
	}
	warnings := slices.Clone(merged.Warnings)

	// The Validation line, and with final the status, in one write.
	writeSuggestion := fmt.Sprintf("Check the permissions of %s, then run the check again. This call counts as one round.", path)
	cur, err := researchReadChecked(action, path)
	if err != nil {
		var ie *mcpserver.InfraError
		if errors.As(err, &ie) && ie.Cause != nil {
			return nil, researchInfra("research file", path, ie.Cause, writeSuggestion)
		}
		return nil, err
	}
	fdoc, _, err := researchParse(cur)
	if err != nil {
		return nil, err
	}
	validation := researchValidationPrefix + " " + researchValidationText(fdoc, quotes, researchNow())
	next, err := researchSetValidation(cur, validation)
	if err != nil {
		return nil, err
	}
	complete := in.Final && len(failed) == 0
	status := fdoc.Status
	if in.Final {
		status = "partial"
		if complete {
			status = "complete"
		}
		replaced, found := researchReplaceStatus(next, status)
		if !found {
			return nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("research file %s has no **Status:** line in its first %d bytes", path, researchStatusHeadBytes),
				Suggestion: researchStatusLineSuggestion,
			}
		}
		next = replaced
	}
	if !bytes.Equal(next, cur) {
		if len(next) > researchMaxFileBytes {
			return nil, &mcpserver.DataError{
				Msg:        fmt.Sprintf("check: %s would be %d bytes, limit %d", path, len(next), researchMaxFileBytes),
				Suggestion: researchFreshSuggestion,
			}
		}
		if err := researchWriteReplace(path, next, writeSuggestion); err != nil {
			return nil, err
		}
	}

	// The outcome.
	nextText := researchNextCheckPass
	switch {
	case complete:
		nextText = researchNextCheckComplete
	case in.Final:
		nextText = researchNextCheckPartial
	case len(failed) > 0 && checkRuns >= 2:
		nextText = researchNextCheckNoRound
	case len(failed) > 0:
		nextText = researchNextCheckRound
	}

	// researchRemoveAll: delete the notes folder of a complete file.
	if complete {
		if err := researchRemoveAll(notesDir); err != nil {
			warnings = append(warnings, fmt.Sprintf("notes folder %s was not deleted: %s", notesDir, items.MaskLine(err.Error())))
			nextText = fmt.Sprintf(researchNextCheckDeleteFmt, notesDir)
		}
	}

	gaps, unverified := 0, 0
	for _, r := range fdoc.Rows {
		if researchRowState(fdoc, r.ID) == "gap" {
			gaps++
		}
	}
	for _, qc := range quotes {
		if qc.result != researchQuoteUnverified {
			continue
		}
		unverified++
		if qc.detail != "" {
			warnings = append(warnings, researchCheckDetail(fmt.Sprintf("quote of %s unverified: %s", qc.q, qc.detail)))
		}
	}

	return ResearchCheckOut{
		Summary: fmt.Sprintf("Research file %s. Check run %d: %d failed check(s), %d claim(s) turned into Gap lines, %d quote(s) unverified. Status %s.",
			filepath.Base(path), checkRuns, len(failed), merged.ClaimsToGap, unverified, researchShown(status)),
		Next:             nextText,
		ResearchFile:     path,
		ValidationLine:   validation,
		Complete:         complete,
		Status:           status,
		ClaimsToGap:      merged.ClaimsToGap,
		QuotesUnverified: unverified,
		Gaps:             gaps,
		CheckRuns:        checkRuns,
		FailedChecks:     failed,
		Warnings:         warnings,
	}, nil
}

// researchCheckDetail returns s as the detail of a failed check: one line,
// masked, then cut to researchCheckDetailMaxRunes runes with researchCutMarker.
func researchCheckDetail(s string) string {
	return researchCut(researchFlat(s), researchCheckDetailMaxRunes)
}

// researchCheckReadErr turns a failed read of check.jsonl into the error of
// the check action: the bound DataError of the read table, or an InfraError
// with the append Suggestion.
func researchCheckReadErr(err error, checkPath, retry string) error {
	var de *mcpserver.DataError
	if errors.As(err, &de) {
		size := int64(0)
		if info, serr := os.Stat(checkPath); serr == nil {
			size = info.Size()
		}
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("check: %s is %d bytes, limit %d", researchCheckFile, size, researchNotesFileMaxBytes),
			Suggestion: researchCheckBoundSuggestion,
		}
	}
	var ie *mcpserver.InfraError
	if errors.As(err, &ie) && ie.Cause != nil {
		return researchInfra("check file", checkPath, ie.Cause, retry)
	}
	return err
}

// researchCheckAppend appends lines to check.jsonl in one write. The notes
// folder is created when it is absent. A last line with no line end gets one
// first. A failed write cuts the file back, so no line is appended.
func researchCheckAppend(notesDir, path string, lines [][]byte, retry string) error {
	if err := researchMkdirAll(notesDir, 0o755); err != nil {
		return researchInfra("check file", notesDir, err, retry)
	}
	existing, size, _, err := researchReadLimited(path, researchNotesFileMaxBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		existing, size = nil, 0
	case err != nil:
		return researchInfra("check file", path, err, retry)
	}
	var buf bytes.Buffer
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		buf.WriteByte('\n')
	}
	for _, l := range lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	f, err := researchOpenAppend(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return researchInfra("check file", path, err, retry)
	}
	_, werr := f.Write(buf.Bytes())
	if werr != nil {
		// Roll back to the old end. A failed rollback may leave a part line
		// at the end, which the next merge skips with a warning.
		if terr := f.Truncate(int64(size)); terr != nil {
			werr = fmt.Errorf("%w; rollback to %d bytes failed, the file may end with a part line: %w", werr, size, terr)
		}
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return researchInfra("check file", path, werr, retry)
	}
	return nil
}

// researchIsBullet reports whether a Findings line is a claim line: a "- " or
// "* " bullet. A bullet with no [S<n>] is a claim with no source id;
// researchLineKind gives it the kind text.
func researchIsBullet(t string) bool {
	return strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ")
}

// researchClaimQuote returns the quote of a claim line `- <claim> [S<n>] —
// "<quote>"`, cut the way researchKeptClaim cuts it, so a quote-check line of
// this quote matches the claim in the merge. marked is true when the line
// ends with " [unverified]". ok is false when the line has no quote.
func researchClaimQuote(t string) (quote string, marked, ok bool) {
	i := strings.LastIndex(t, ` — "`)
	if i < 0 {
		return "", false, false
	}
	tail := t[i+len(` — "`):]
	marked = strings.HasSuffix(tail, " [unverified]")
	tail = strings.TrimSuffix(tail, " [unverified]")
	if !strings.HasSuffix(tail, `"`) {
		return "", marked, false
	}
	return researchFlat(strings.TrimSuffix(tail, `"`)), marked, true
}

// researchSourceNums returns the distinct S<n> numbers that line t cites, in
// line order.
func researchSourceNums(t string) []int {
	var nums []int
	for _, ref := range researchSourceRe.FindAllString(t, -1) {
		if n, err := strconv.Atoi(strings.Trim(ref, "[S]")); err == nil && !slices.Contains(nums, n) {
			nums = append(nums, n)
		}
	}
	return nums
}

// researchCheckSources returns the rows of the Sources table of data.
func researchCheckSources(data []byte) []researchCheckSource {
	var rows []researchCheckSource
	for _, l := range researchSplitTable(researchBodyLines(researchSectionBody(data, "Sources"))).rows {
		cells, _ := researchSplitRow(l)
		if len(cells) != 6 {
			continue
		}
		m := researchSourceRowRe.FindStringSubmatch(cells[0])
		if m == nil {
			continue
		}
		num, _ := strconv.Atoi(m[1])
		rows = append(rows, researchCheckSource{num: num, location: cells[2], kind: cells[3]})
	}
	return rows
}

// researchCheckBlockIDs returns the ids of the Findings blocks of doc: the
// blocks of the Sub-questions rows in row order, then the other blocks by id.
func researchCheckBlockIDs(doc ResearchDoc) []string {
	var ids []string
	seen := map[string]bool{}
	for _, r := range doc.Rows {
		if _, ok := doc.Blocks[r.ID]; ok && !seen[r.ID] {
			ids = append(ids, r.ID)
			seen[r.ID] = true
		}
	}
	var rest []string
	for id := range doc.Blocks {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	return append(ids, rest...)
}

// researchIsFileLocation reports whether a source location is a repository
// path, not a URL.
func researchIsFileLocation(loc string) bool {
	return strings.TrimSpace(loc) != "" && !strings.Contains(loc, "://")
}

// researchCheckQuotes returns the quote result of each claim of data with a
// quote. A claim is a file quote when each source it cites is a Sources row
// with a repository path; the verifier of the skill checks the other claims,
// and such a claim counts as unverified only when the merge marked it so. The
// active worktree is resolved once, on the first file quote.
func researchCheckQuotes(data []byte, doc ResearchDoc, activeRoot func() (string, error)) []researchQuoteCheck {
	sources := map[int]researchCheckSource{}
	for _, s := range researchCheckSources(data) {
		if _, dup := sources[s.num]; !dup {
			sources[s.num] = s
		}
	}
	var (
		root     string
		rootErr  error
		resolved bool
	)
	getRoot := func() (string, error) {
		if !resolved {
			resolved = true
			if activeRoot == nil {
				rootErr = errors.New("no active worktree resolver")
				return root, rootErr
			}
			root, rootErr = activeRoot()
			if rootErr == nil {
				root, rootErr = filepath.EvalSymlinks(root)
			}
		}
		return root, rootErr
	}

	var out []researchQuoteCheck
	for _, id := range researchCheckBlockIDs(doc) {
		for _, l := range doc.Blocks[id] {
			if l.Kind != researchKindClaim {
				continue
			}
			quote, marked, ok := researchClaimQuote(l.Text)
			if !ok {
				continue
			}
			nums := researchSourceNums(l.Text)
			file := len(nums) > 0
			for _, n := range nums {
				if s, ok := sources[n]; !ok || !researchIsFileLocation(s.location) {
					file = false
				}
			}
			if !file {
				if marked {
					out = append(out, researchQuoteCheck{q: id, quote: quote, result: researchQuoteUnverified})
				}
				continue
			}
			qc := researchQuoteCheck{q: id, quote: quote}
			switch r, rerr := getRoot(); {
			case strings.TrimSpace(quote) == "" || researchMarkerRe.MatchString(quote) || strings.Contains(quote, strings.TrimSpace(researchCutMarker)):
				qc.result, qc.detail = researchQuoteUnverified, researchQuoteMarker
			case rerr != nil:
				qc.result, qc.detail = researchQuoteUnverified, researchQuoteNoRoot
			default:
				for _, n := range nums {
					result, detail := researchCheckQuoteFile(r, sources[n].location, quote)
					src := "S" + strconv.Itoa(n)
					// found wins; then unverified, since the quote may be in the
					// file that was not read; not-found only when each file was read.
					switch {
					case result == researchQuoteFound:
						qc.result, qc.source, qc.detail = result, src, ""
					case result == researchQuoteUnverified && qc.result != researchQuoteUnverified:
						qc.result, qc.source, qc.detail = result, src, detail
					case result == researchQuoteNotFound && qc.result == "":
						qc.result, qc.source = result, src
					}
					if qc.result == researchQuoteFound {
						break
					}
				}
			}
			out = append(out, qc)
		}
	}
	return out
}

// researchCheckQuoteFile compares quote with the file that location names,
// inside root (the active worktree after filepath.EvalSymlinks). location is
// written by a worker and is untrusted: an absolute path, a ".." path and a
// link that leaves root are not read. A file over researchQuoteFileMaxBytes is
// not read. The compare collapses each run of white space and keeps the letter
// case. detail names the cause of an unverified result.
func researchCheckQuoteFile(root, location, quote string) (result, detail string) {
	p := researchNormalizeLocation(location)
	if p == "" {
		return researchQuoteUnverified, researchQuoteAbsent
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..") {
		return researchQuoteUnverified, researchQuoteOutside
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(p)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return researchQuoteUnverified, researchQuoteAbsent
	case err != nil:
		return researchQuoteUnverified, researchQuoteNoRead
	}
	if rel, rerr := filepath.Rel(root, resolved); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return researchQuoteUnverified, researchQuoteOutside
	}
	data, _, tooBig, err := researchReadLimited(resolved, researchQuoteFileMaxBytes)
	switch {
	case err != nil:
		return researchQuoteUnverified, researchQuoteNoRead
	case tooBig:
		return researchQuoteUnverified, researchQuoteTooBig
	}
	if strings.Contains(strings.Join(strings.Fields(string(data)), " "), strings.Join(strings.Fields(quote), " ")) {
		return researchQuoteFound, ""
	}
	return researchQuoteNotFound, ""
}

// researchCheckRules runs the rule table on the built research file data
// (doc is its parse) and returns each failed check in rule table order.
func researchCheckRules(data []byte, doc ResearchDoc, quotes []researchQuoteCheck) []ResearchFailedCheck {
	failed := []ResearchFailedCheck{}
	add := func(rule, section, q, detail string) {
		failed = append(failed, ResearchFailedCheck{
			Rule: rule, Section: section, Q: q,
			Detail: researchCheckDetail(detail),
		})
	}

	// Question.
	question := researchBodyLines(researchSectionBody(data, "Question"))
	for _, label := range researchQuestionLabels {
		prefix := "**" + label + ":**"
		if !slices.ContainsFunc(question, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), prefix) }) {
			add(researchRuleQuestionFields, "Question", "", fmt.Sprintf("the %s line is absent", prefix))
		}
	}

	// Sub-questions.
	if n := len(doc.Rows); n < 1 || n > researchMaxSubQuestions {
		add(researchRuleSubqRows, "Sub-questions", "", fmt.Sprintf("%d rows, expected 1 to %d", n, researchMaxSubQuestions))
	}
	states := map[string]string{}
	for _, r := range doc.Rows {
		states[r.ID] = researchRowState(doc, r.ID)
		if states[r.ID] == "open" {
			add(researchRuleSubqOpen, "Sub-questions", r.ID, fmt.Sprintf("row %s is open: no claim and no Gap line", r.ID))
		}
	}

	// Findings.
	for _, r := range doc.Rows {
		lines, ok := doc.Blocks[r.ID]
		switch {
		case !ok:
			add(researchRuleFindingsBlock, "Findings", r.ID, fmt.Sprintf("no ### %s block", r.ID))
		case !slices.ContainsFunc(lines, func(l ResearchLine) bool { return l.Kind == researchKindClaim || l.Kind == researchKindGap }):
			add(researchRuleFindingsBlock, "Findings", r.ID, fmt.Sprintf("### %s has no claim and no Gap line", r.ID))
		}
	}
	ids := researchCheckBlockIDs(doc)
	type cite struct {
		q   string
		num int
	}
	var cites []cite
	for _, id := range ids {
		for _, l := range doc.Blocks[id] {
			for _, n := range researchSourceNums(l.Text) {
				cites = append(cites, cite{id, n})
			}
		}
	}
	for _, id := range ids {
		for _, l := range doc.Blocks[id] {
			if researchIsBullet(l.Text) && !researchSourceRe.MatchString(l.Text) {
				add(researchRuleClaimSource, "Findings", id, "claim has no source id: "+l.Text)
			}
		}
	}
	for _, id := range ids {
		for _, l := range doc.Blocks[id] {
			if _, _, ok := researchClaimQuote(l.Text); researchIsBullet(l.Text) && !ok {
				add(researchRuleFindingsQuote, "Findings", id, "claim has no quote: "+l.Text)
			}
		}
	}
	for _, id := range ids {
		for _, l := range doc.Blocks[id] {
			if n := len(researchSourceNums(l.Text)); l.Kind == researchKindConflict && n < 2 {
				add(researchRuleConflictSrc, "Findings", id, fmt.Sprintf("Conflict line names %d source(s), at least 2: %s", n, l.Text))
			}
		}
	}

	// Sources.
	sources := researchCheckSources(data)
	rowNums := map[int]bool{}
	for _, s := range sources {
		rowNums[s.num] = true
	}
	reported := map[cite]bool{}
	cited := map[int]bool{}
	for _, c := range cites {
		cited[c.num] = true
		if !rowNums[c.num] && !reported[c] {
			reported[c] = true
			add(researchRuleSourcesCited, "Sources", c.q, fmt.Sprintf("S%d is cited in ### %s and has no Sources row", c.num, c.q))
		}
	}
	// The Gap line of a not-found quote names its source with no [S<n>]; the
	// row still counts as used, since only the merge writes Sources.
	for _, id := range ids {
		for _, l := range doc.Blocks[id] {
			if m := researchQuoteGapRe.FindStringSubmatch(l.Text); m != nil {
				n, _ := strconv.Atoi(m[1])
				cited[n] = true
			}
		}
	}
	for _, s := range sources {
		if !cited[s.num] {
			add(researchRuleSourcesUsed, "Sources", "", fmt.Sprintf("S%d is not cited in Findings", s.num))
		}
	}
	for _, s := range sources {
		if strings.TrimSpace(s.location) == "" {
			add(researchRuleSourcesFields, "Sources", "", fmt.Sprintf("S%d: Location is empty", s.num))
		}
		if strings.TrimSpace(s.kind) == "" {
			add(researchRuleSourcesFields, "Sources", "", fmt.Sprintf("S%d: Kind is empty", s.num))
		}
	}
	kinds := map[int][]string{}
	for _, s := range sources {
		kinds[s.num] = append(kinds[s.num], strings.ToLower(strings.TrimSpace(s.kind)))
	}
	for _, r := range doc.Rows {
		if states[r.ID] != "answered" {
			continue
		}
		ok := false
		for _, l := range doc.Blocks[r.ID] {
			if l.Kind != researchKindClaim {
				continue
			}
			for _, n := range researchSourceNums(l.Text) {
				for _, k := range kinds[n] {
					ok = ok || slices.Contains(researchPrimaryKinds, k)
				}
			}
		}
		if !ok {
			add(researchRulePrimarySource, "Sources", r.ID, fmt.Sprintf("answered row %s cites no primary, code or doc source", r.ID))
		}
	}

	// Search log.
	queries := map[string][]string{}
	logged := map[string]bool{}
	for _, l := range researchSplitTable(researchBodyLines(researchSectionBody(data, "Search log"))).rows {
		cells, _ := researchSplitRow(l)
		if len(cells) != 4 {
			continue
		}
		logged[cells[1]] = true
		if q := strings.TrimSpace(cells[2]); q != "" && !slices.Contains(queries[cells[1]], q) {
			queries[cells[1]] = append(queries[cells[1]], q)
		}
	}
	for _, r := range doc.Rows {
		if !logged[r.ID] {
			add(researchRuleSearchlogRow, "Search log", r.ID, fmt.Sprintf("no Search log row for %s", r.ID))
		}
	}
	for _, r := range doc.Rows {
		if n := len(queries[r.ID]); states[r.ID] == "gap" && n < 2 {
			add(researchRuleGapQueries, "Search log", r.ID, fmt.Sprintf("gap row %s has %d different queries, at least 2", r.ID, n))
		}
	}

	// Answer.
	answer := researchBodyLines(researchSectionBody(data, "Answer"))
	for _, r := range doc.Rows {
		if !researchAnswerCovers(answer, r.ID) {
			add(researchRuleAnswerCoverage, "Answer", r.ID, fmt.Sprintf("the Answer does not show %s and its confidence in the brief, comparison or report form", r.ID))
		}
	}

	// Open questions.
	for _, l := range researchBodyLines(researchSectionBody(data, "Open questions")) {
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "- ") {
			add(researchRuleOpenqBullets, "Open questions", "", "line is not a - bullet: "+l)
		}
	}

	// Quote not found.
	for _, qc := range quotes {
		if qc.result == researchQuoteNotFound {
			add(researchRuleQuoteNotFound, "Findings", qc.q, fmt.Sprintf("quote not found in %s: %s", qc.source, qc.quote))
		}
	}
	return failed
}

// researchAnswerCovers reports whether the Answer lines show sub-question id
// and its confidence in one of the 3 answer forms:
//   - brief: a line "Q<n>: <answer> (confidence: high|medium|low)"
//   - report: a "### Q<n>" paragraph with "Confidence: high|medium|low."
//   - comparison: a table with a Q<n> column and a last row "Confidence"
func researchAnswerCovers(lines []string, id string) bool {
	idRe := regexp.QuoteMeta(id) + `\b`
	brief := regexp.MustCompile(`(?i)^(?:[-*]\s+)?` + idRe + `:.*\(confidence:\s*(?:high|medium|low)\)`)
	heading := regexp.MustCompile(`^###\s+` + idRe)
	cell := regexp.MustCompile(`^` + idRe)
	confidence := regexp.MustCompile(`(?i)\bconfidence:\s*(?:high|medium|low)\.`)
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		switch {
		case brief.MatchString(t):
			return true
		case heading.MatchString(t):
			for j := i + 1; j < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[j]), "#"); j++ {
				if confidence.MatchString(lines[j]) {
					return true
				}
			}
		case strings.HasPrefix(t, "|"):
			var table [][]string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				if cells, ok := researchSplitRow(lines[i]); ok && !researchAllSeparator(cells) {
					table = append(table, cells)
				}
			}
			i--
			if len(table) < 2 || !slices.ContainsFunc(table[0], cell.MatchString) {
				continue
			}
			if last := table[len(table)-1]; strings.EqualFold(strings.Trim(last[0], "* "), "Confidence") {
				return true
			}
		}
	}
	return false
}

// researchValidationText returns the text of the Validation line: the 8 counts
// of the count table of doc and quotes, then the UTC time of now.
func researchValidationText(doc ResearchDoc, quotes []researchQuoteCheck, now time.Time) string {
	answered, gaps, claims, unsourced, noQuote, notFound, unverified := 0, 0, 0, 0, 0, 0, 0
	for _, r := range doc.Rows {
		switch researchRowState(doc, r.ID) {
		case "answered":
			answered++
		case "gap":
			gaps++
		}
	}
	for _, id := range researchCheckBlockIDs(doc) {
		for _, l := range doc.Blocks[id] {
			if !researchIsBullet(l.Text) {
				continue
			}
			claims++
			if !researchSourceRe.MatchString(l.Text) {
				unsourced++
			}
			if _, _, ok := researchClaimQuote(l.Text); !ok {
				noQuote++
			}
		}
	}
	for _, qc := range quotes {
		switch qc.result {
		case researchQuoteNotFound:
			notFound++
		case researchQuoteUnverified:
			unverified++
		}
	}
	return fmt.Sprintf("questions %d, answered %d, gaps %d, claims %d, unsourced %d, no quote %d, quotes not found %d, quotes unverified %d, checked %s",
		len(doc.Rows), answered, gaps, claims, unsourced, noQuote, notFound, unverified, now.UTC().Format(time.RFC3339))
}

// researchSetValidation returns data with its Validation line set to line. The
// Validation line is the first line outside a code fence that starts with
// "**Validation:**" in the first researchStatusHeadBytes bytes, before the
// first ## heading: the line that the research card reads. A file with no such
// line gets it after the Status line, with a blank line between. A CR before a
// line feed stays.
func researchSetValidation(data []byte, line string) ([]byte, error) {
	var fenceCh byte
	fenceN := 0
	for pos := 0; pos < len(data) && pos < researchStatusHeadBytes; {
		end := pos + bytes.IndexByte(data[pos:], '\n')
		if end < pos {
			end = len(data)
		}
		text := strings.TrimRight(string(data[pos:end]), "\r")
		ch, n, rest, isFence := researchIsFence(text)
		switch {
		case fenceCh != 0:
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
		case isFence:
			fenceCh, fenceN = ch, n
		case strings.HasPrefix(text, "## "):
			pos = researchStatusHeadBytes // no Validation line before the first section
			continue
		case strings.HasPrefix(text, researchValidationPrefix):
			replacement := line
			if strings.HasSuffix(string(data[pos:end]), "\r") {
				replacement += "\r"
			}
			return slices.Concat(data[:pos], []byte(replacement), data[end:]), nil
		}
		pos = end + 1
	}
	_, end, found := researchStatusSpan(data)
	if !found {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("research file has no **Status:** line in its first %d bytes", researchStatusHeadBytes),
			Suggestion: researchStatusLineSuggestion,
		}
	}
	eol := preplanFileEOL(data)
	if end >= len(data) {
		return slices.Concat(data, []byte(eol+eol+line+eol)), nil
	}
	return slices.Concat(data[:end+1], []byte(eol+line+eol), data[end+1:]), nil
}
