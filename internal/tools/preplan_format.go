package tools

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// This file holds the format checker of a preplan topic file: the rules P1 to
// P13 for the new body of one section, and the parsers that read the summary
// fields of a section. Every function here works on text it is given and
// reads no file.

// preplanWriteContentMax is the largest section body preplan_write accepts.
const preplanWriteContentMax = 64 << 10

// The marker texts of a Decisions row and the fixed bodies of Non-goals and
// Flows. The section names come from plan_support.go (preplanGoalSection and
// the names next to it).
const (
	preplanDroppedPrefix = "Dropped:"           // starts the Decision cell of a dropped row
	preplanMovedPrefix   = "Moved:"             // starts the Decision cell of a moved row
	preplanKeptNote      = "Kept with warning:" // inside the Reason cell of a kept row
	preplanDroppedByNote = "Dropped by:"        // inside the Reason cell of a dropped row

	preplanNoneStated   = "None stated."
	preplanNoFlowChange = "No flow change."
)

// preplanWorkingNotesTags are the tags that a Working notes line may start
// with, after "- ". Rule P13 checks them.
var preplanWorkingNotesTags = []string{"idea:", "finding:", "draft:", "check in progress:"}

// preplanWriteSections lists preplanSections plus "Working notes", "Open
// questions" and "Guardrail check". It is the one list of section names for
// the write.
var preplanWriteSections = append(slices.Clone(preplanSections),
	preplanWorkingNotesSection, preplanOpenQuestionsSection, preplanGuardrailCheckSection)

// preplanAllowedClassDefs are the two classDef lines of
// plugins/sdlc/skills/preplan/SKILL.md ("Mermaid rule"). P10 compares each
// classDef line to them after it trims the leading spaces, and only the
// leading spaces: a tab or a trailing space makes the line differ.
var preplanAllowedClassDefs = []string{
	"classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px",
	"classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px",
}

// preplanDecisionsHeaderLines are the two header lines of the ## Decisions
// table, without line ends. They come from preplanDecisionsHeader.
var preplanDecisionsHeaderLines = strings.Split(strings.TrimSuffix(preplanDecisionsHeader, "\n"), "\n")

// preplanIDListPattern matches an id list such as "#1, #3": ids joined by
// ", ". It does not check the ids; preplanIDFields parses them. The Smallest
// cut, label and No contract patterns build on it.
const preplanIDListPattern = `#[0-9]+(?:, #[0-9]+)*`

// preplanSmallestCutRe matches a valid Smallest cut line: "Smallest cut: all."
// or "Smallest cut: #1, #3.". It does not check that the ids are live.
var preplanSmallestCutRe = regexp.MustCompile(`^Smallest cut: (all|` + preplanIDListPattern + `)\.$`)

// preplanSmallestCutLabel starts every Smallest cut line. A line that starts
// with it in any letter case, but that preplanSmallestCutRe does not match, is
// a Smallest cut line that does not parse.
const preplanSmallestCutLabel = "Smallest cut"

// preplanLastCheckLabel comes before the time in a Guardrail check line.
// preplanCheckLine writes it and preplanLastCheckRe reads it.
const preplanLastCheckLabel = "Last check: "

// preplanLastCheckRe finds the time in the text of a Guardrail check line.
var preplanLastCheckRe = regexp.MustCompile(regexp.QuoteMeta(preplanLastCheckLabel) + `(\d{4}-\d{2}-\d{2}T\S+?)\.(?:\s|$)`)

// preplanFormatError names the broken rule. Its Error() text is
// `Section "<section>" breaks rule <rule>: <detail>`. The rule helpers return
// it with an empty Section, and preplanCheckSection sets the Section. NoNote
// is true only for a P13 body that holds no note: preplanFormatSuggestion
// reads it to pick its own Suggestion.
type preplanFormatError struct {
	Section, Rule, Detail string
	NoNote                bool
}

// Error returns the text `Section "<section>" breaks rule <rule>: <detail>`.
func (e *preplanFormatError) Error() string {
	return fmt.Sprintf("Section \"%s\" breaks rule %s: %s", e.Section, e.Rule, e.Detail)
}

// preplanRuleError returns the error of a broken rule, with an empty Section.
// Its detail is Sprintf(format, args...).
func preplanRuleError(rule, format string, args ...any) *preplanFormatError {
	return &preplanFormatError{Rule: rule, Detail: fmt.Sprintf(format, args...)}
}

// preplanRuleSuggestion returns the Suggestion of a preplan_write call whose
// content breaks rule: the form that the rule accepts. A second call with a
// body of that form passes the rule. P11 accepts only an empty string. P12
// accepts labelled blocks and one No contract line; each P12 detail ends
// with the step that fixes its own failure. An unknown rule gives a general
// text.
func preplanRuleSuggestion(rule string) string {
	switch rule {
	case "P1":
		return fmt.Sprintf("Shorten the body to at most %d bytes%s", preplanWriteContentMax, preplanWriteAgain)
	case "P2":
		return "Remove each line that starts with " + strconv.Quote(preplanTitlePrefix) + " or " + strconv.Quote(preplanHeadingPrefix) +
			" outside a code fence: a section body holds no heading" + preplanWriteAgain
	case "P3":
		return "Close each code fence with a line that holds the same fence characters" + preplanWriteAgain
	case "P4":
		return fmt.Sprintf("Start the body with the two lines %q and %q, or send an empty string%s",
			preplanDecisionsHeaderLines[0], preplanDecisionsHeaderLines[1], preplanWriteAgain)
	case "P5":
		return "Give each row 3 cells. The # cell is a positive whole number, for example 4, and no two rows have the same one" + preplanWriteAgain
	case "P6":
		return fmt.Sprintf("Put at most one %q note in a Reason cell, and a %q note in the Reason cell of each row that starts with %q%s",
			preplanKeptNote, preplanDroppedByNote, preplanDroppedPrefix, preplanWriteAgain)
	case "P7":
		return "Under the table, write only blank lines and at most one line \"Smallest cut: all.\" or \"Smallest cut: #1, #3.\", " +
			"with ids of live rows in ascending order" + preplanWriteAgain
	case "P8":
		return fmt.Sprintf("Send the body %q, or start each line that is not blank with \"- \"%s", preplanNoneStated, preplanWriteAgain)
	case "P9":
		return "Start each line that is not blank with \"- \"" + preplanWriteAgain
	case "P10":
		return fmt.Sprintf("Send the body %q, or a body with a mermaid fence. A classDef line is one of: %s%s",
			preplanNoFlowChange, strings.Join(preplanAllowedClassDefs, "; "), preplanWriteAgain)
	case "P11":
		return "Call preplan_write again with section " + preplanGuardrailCheckSection +
			" and content as an empty string: it deletes the section. No other body is valid."
	case "P13":
		return preplanWorkingNotesForm + preplanWriteAgain
	case "P12":
		return "Send one labelled block for each contract: a label line " + preplanContractLabelForm +
			", for example **#2 Endpoint: POST /api/topics**, where Kind is one of " + preplanContractKindList +
			", then a code fence or a table right below it. Put each live proposal with no contract on one line such as No contract: #3, #5." +
			" The error detail names the line to fix" + preplanWriteAgain
	}
	return "Fix the content" + preplanWriteAgain
}

// preplanWorkingNotesExample is a valid Working notes line. The P13
// Suggestion shows it.
const preplanWorkingNotesExample = "- finding: the mail takes 4 s"

// preplanWorkingNotesForm states the form of a Working notes line. The tag
// list comes from preplanWorkingNotesTags, so the text cannot go stale.
var preplanWorkingNotesForm = "Write each Working notes line as \"- <tag> <text>\": one note on each line, no indent, a tag of " +
	strings.Join(preplanWorkingNotesTags, ", ") + " in lower case, a space, then the text, for example " + preplanWorkingNotesExample

// preplanP13NoNote is the P13 detail of a body that holds no note, for
// example a body of only spaces. preplanFormatSuggestion gives it its own
// Suggestion.
const preplanP13NoNote = "the body holds no note"

// preplanFormatSuggestion returns the Suggestion of a broken rule. It is
// preplanRuleSuggestion, except for a P13 body with no note (NoNote): that
// Suggestion says to write one note or to send an empty content.
func preplanFormatSuggestion(err *preplanFormatError) string {
	if err.NoNote {
		return "Write at least one note, or send empty content to delete the section."
	}
	return preplanRuleSuggestion(err.Rule)
}

// preplanCheckSection checks the new body of one section against the rules
// P1 to P13. It returns nil when the body passes, else the first broken rule:
// P1 (size), P2 and P3 (headings and fences, all sections), then the rules of
// the section. A section with no rule of its own (for example Goal) has P1 to
// P3 only. CRLF and LF line ends give the same result.
func preplanCheckSection(section, body string) *preplanFormatError {
	err := preplanCheckBody(section, body)
	if err != nil {
		err.Section = section
	}
	return err
}

// preplanCheckBody runs the rules of preplanCheckSection. The error that it
// returns has an empty Section.
func preplanCheckBody(section, body string) *preplanFormatError {
	if len(body) > preplanWriteContentMax {
		return preplanRuleError("P1", "the body is %d bytes, the limit is %d bytes", len(body), preplanWriteContentMax)
	}
	lines := preplanBodyLines(body)
	if err := preplanCheckFences(lines); err != nil {
		return err
	}
	switch section {
	case preplanDecisionsSection:
		return preplanCheckDecisions(lines)
	case preplanNonGoalsSection:
		return preplanCheckNonGoals(lines)
	case preplanWorkingNotesSection:
		return preplanCheckWorkingNotes(body, lines)
	case preplanOpenQuestionsSection:
		return preplanCheckBullets("P9", lines)
	case preplanFlowsSection:
		return preplanCheckFlows(lines)
	case preplanContractsSection:
		return preplanCheckContracts(lines)
	case preplanGuardrailCheckSection:
		return preplanCheckGuardrailSection(body)
	}
	return nil
}

// preplanBodyLines splits body into lines. A CRLF line end counts as an LF
// line end, so the rules see one form. A body that ends with a line end gives
// a last empty line.
func preplanBodyLines(body string) []string {
	return strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
}

// preplanBlank reports whether every line holds only white space.
func preplanBlank(lines []string) bool {
	return !slices.ContainsFunc(lines, func(l string) bool { return strings.TrimSpace(l) != "" })
}

// preplanCheckFences runs P2 and P3. The line numbers count from 1.
func preplanCheckFences(lines []string) *preplanFormatError {
	open, openLine := "", 0
	for i, line := range lines {
		if open == "" && (strings.HasPrefix(line, preplanTitlePrefix) || strings.HasPrefix(line, preplanHeadingPrefix)) {
			return preplanRuleError("P2", "line %d starts a heading", i+1)
		}
		next := preplanFenceStep(open, line)
		if open == "" && next != "" {
			openLine = i + 1
		}
		open = next
	}
	if open != "" {
		return preplanRuleError("P3", "the fence on line %d does not close", openLine)
	}
	return nil
}

// preplanFenceStep returns the fence state after line. open is the run that
// opened the current fence, or "" outside a fence. It holds the CommonMark
// close rule: a fence closes at a line that holds only a run of the same
// character, at least as long as the opening run, then spaces or tabs. Call
// it once for each line, in order.
func preplanFenceStep(open, line string) (next string) {
	run := preplanFenceRun(line)
	if open == "" {
		return run
	}
	if run != "" && run[0] == open[0] && len(run) >= len(open) &&
		strings.TrimRight(line[len(run):], " \t\r\n") == "" {
		return ""
	}
	return open
}

// preplanRowLive reports whether the Decision cell of a row starts a live
// proposal: it starts with neither "Dropped:" nor "Moved:".
func preplanRowLive(decision string) bool {
	return !strings.HasPrefix(decision, preplanDroppedPrefix) && !strings.HasPrefix(decision, preplanMovedPrefix)
}

// preplanSplitRow splits one table row into trimmed cells. The outer pipes are
// optional, and "\|" is text, not a cell border.
//
// It does not call splitTableRow (validators.go), which splits on every "|"
// and so cuts a cell that holds "\|". The Decision and Reason cells hold such
// text.
func preplanSplitRow(line string) []string {
	s := strings.TrimPrefix(strings.TrimSpace(line), "|")
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == '|':
			cur.WriteString(`\|`)
			i++
		case s[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(s[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// preplanDecisionTable reads the ## Decisions table that starts the lines
// after any blank lines. rows holds the cells of each row below the header and
// separator lines. A row may start with spaces or tabs. after is the index of
// the first line that is not a row. ok is false when the two header lines are
// not there.
//
// It is strict on purpose: the two header lines must equal
// preplanDecisionsHeaderLines, as rule P4 asks. preplanHasDecisionRow
// (plan_support.go) is lenient on purpose: for the emptySections list of a
// file that may be edited by hand, any "|" line below a header and a
// separator counts as a row. The two can disagree on a damaged table; the
// dashboard summary then marks the section unread.
func preplanDecisionTable(lines []string) (rows [][]string, after int, ok bool) {
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	head := preplanDecisionsHeaderLines
	if i+len(head) > len(lines) {
		return nil, 0, false
	}
	for j, want := range head {
		if strings.TrimSpace(lines[i+j]) != want {
			return nil, 0, false
		}
	}
	for i += len(head); i < len(lines); i++ {
		row := strings.TrimLeft(lines[i], " \t")
		if !strings.HasPrefix(row, "|") {
			break
		}
		rows = append(rows, preplanSplitRow(row))
	}
	return rows, i, true
}

// preplanCheckDecisions runs P4 to P7. A blank body passes.
func preplanCheckDecisions(lines []string) *preplanFormatError {
	if preplanBlank(lines) {
		return nil
	}
	rows, after, ok := preplanDecisionTable(lines)
	if !ok {
		return preplanRuleError("P4", "the table header is missing: a body that is not blank starts with %q and %q",
			preplanDecisionsHeaderLines[0], preplanDecisionsHeaderLines[1])
	}
	live, err := preplanCheckRowIDs(rows)
	if err != nil {
		return err
	}
	if err := preplanCheckRowNotes(rows); err != nil {
		return err
	}
	return preplanCheckCutLines(lines[after:], after, live)
}

// preplanCheckRowIDs runs P5. On success live holds the "#" value of each row
// and whether the row is live.
func preplanCheckRowIDs(rows [][]string) (live map[int]bool, err *preplanFormatError) {
	live = map[int]bool{}
	for i, cells := range rows {
		if len(cells) != 3 {
			return nil, preplanRuleError("P5", "row %d has %d cells, want 3", i+1, len(cells))
		}
		id, ok := preplanParseID(cells[0])
		if !ok {
			return nil, preplanRuleError("P5", "row %d has \"#\" value %q", i+1, cells[0])
		}
		if _, seen := live[id]; seen {
			return nil, preplanRuleError("P5", "row %d repeats \"#\" value %d", i+1, id)
		}
		live[id] = preplanRowLive(cells[1])
	}
	return live, nil
}

// preplanParseID parses a positive whole number written with digits only.
func preplanParseID(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || s != strconv.Itoa(n) {
		return 0, false
	}
	return n, true
}

// preplanIDField is one field of an id list: its text, such as "#3", and the
// id that preplanParseID reads from it. ok is false when preplanParseID
// refuses the text after the "#".
type preplanIDField struct {
	text string
	id   int
	ok   bool
}

// preplanIDFields splits list, an id list that preplanIDListPattern matched,
// into its fields in list order. Each caller applies its own rule to the
// fields, so the order of its checks stays the order of the list.
func preplanIDFields(list string) []preplanIDField {
	parts := strings.Split(list, ", ")
	fields := make([]preplanIDField, 0, len(parts))
	for _, text := range parts {
		id, ok := preplanParseID(strings.TrimPrefix(text, "#"))
		fields = append(fields, preplanIDField{text: text, id: id, ok: ok})
	}
	return fields
}

// preplanBadIDDetail is the detail of an id that preplanParseID refuses: the
// line number and the field text. P7 uses it as it is, and P12 adds the rule.
const preplanBadIDDetail = "line %d has the id %q"

// preplanCheckRowNotes runs P6. It returns the first failure.
func preplanCheckRowNotes(rows [][]string) *preplanFormatError {
	for i, cells := range rows {
		decision, reason := cells[1], cells[2]
		if n := strings.Count(reason, preplanKeptNote); n > 1 {
			return preplanRuleError("P6", "row %d has %d kept notes, the limit is 1", i+1, n)
		}
		if strings.HasPrefix(decision, preplanDroppedPrefix) && !strings.Contains(reason, preplanDroppedByNote) {
			return preplanRuleError("P6", "row %d starts with %q but its Reason has no %q", i+1, preplanDroppedPrefix, preplanDroppedByNote)
		}
	}
	return nil
}

// preplanCheckCutLines runs P7 on the lines after the table. offset is the
// index of the first of them in the body, for the line numbers. live holds
// the "#" value of each row and whether the row is live.
func preplanCheckCutLines(lines []string, offset int, live map[int]bool) *preplanFormatError {
	seen := false
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		m := preplanSmallestCutRe.FindStringSubmatch(line)
		switch {
		case m == nil:
			return preplanRuleError("P7", "line %d is not blank and is not a Smallest cut line", offset+i+1)
		case seen:
			return preplanRuleError("P7", "line %d is a second Smallest cut line", offset+i+1)
		}
		seen = true
		if err := preplanCheckCutIDs(m[1], offset+i+1, live); err != nil {
			return err
		}
	}
	return nil
}

// preplanCheckCutIDs runs P7 on the list of a Smallest cut line that
// preplanSmallestCutRe matched: "all", or ids like "#1, #3". lineNo is the
// line number for the error text.
func preplanCheckCutIDs(list string, lineNo int, live map[int]bool) *preplanFormatError {
	if list == "all" {
		return nil
	}
	prev := 0
	for _, f := range preplanIDFields(list) {
		switch {
		case !f.ok:
			return preplanRuleError("P7", preplanBadIDDetail, lineNo, f.text)
		case f.id <= prev:
			return preplanRuleError("P7", "%s is not in ascending order", f.text)
		case !live[f.id]:
			return preplanRuleError("P7", "%s is not a live row", f.text)
		}
		prev = f.id
	}
	return nil
}

// preplanCheckNonGoals runs P8: the whole body is "None stated.", or each
// line that is not blank is a bullet.
func preplanCheckNonGoals(lines []string) *preplanFormatError {
	if strings.TrimSpace(strings.Join(lines, "\n")) == preplanNoneStated {
		return nil
	}
	return preplanCheckBullets("P8", lines)
}

// preplanCheckBullets reports rule when a line that is not blank does not
// start with "- ".
func preplanCheckBullets(rule string, lines []string) *preplanFormatError {
	for i, line := range lines {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "- ") {
			return preplanRuleError(rule, "line %d is not a bullet", i+1)
		}
	}
	return nil
}

// preplanCheckWorkingNotes runs P13: each line that is not blank is
// "- <tag> <text>", where tag is one of preplanWorkingNotesTags and text is
// not empty. An empty body passes: preplan_write deletes the section then. A
// body of only spaces and line ends holds no note and is refused. The detail
// of a bad line names its cause (preplanWorkingNoteProblem) and shows the
// line, masked and cut (preplanQuotedLine).
func preplanCheckWorkingNotes(body string, lines []string) *preplanFormatError {
	if body == "" {
		return nil
	}
	notes := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if problem := preplanWorkingNoteProblem(line); problem != "" {
			return preplanRuleError("P13", "line %d %s %s", i+1, preplanQuotedLine(line), problem)
		}
		notes++
	}
	if notes == 0 {
		err := preplanRuleError("P13", "%s", preplanP13NoNote)
		err.NoNote = true
		return err
	}
	return nil
}

// preplanWorkingNoteProblem returns the cause that makes line break P13, or
// "" for a valid "- <tag> <text>" line. The causes, in check order: no "- "
// bullet at the start, no tag of preplanWorkingNotesTags (tags are case
// sensitive), no space after the tag, no text after the tag.
func preplanWorkingNoteProblem(line string) string {
	rest, ok := strings.CutPrefix(line, "- ")
	if !ok {
		return "does not start with \"- \""
	}
	_, text, ok := preplanWorkingNoteSplit(rest)
	switch {
	case !ok:
		return "starts with no tag of " + strings.Join(preplanWorkingNotesTags, ", ")
	case strings.TrimSpace(text) == "":
		return "has no text after the tag"
	case !strings.HasPrefix(text, " "):
		return "has no space after the tag"
	}
	return ""
}

// preplanQuotedLineMax is the most bytes of a line that a P13 detail shows.
const preplanQuotedLineMax = 80

// preplanQuotedLine returns line for an error detail: masked for secrets, cut
// at preplanQuotedLineMax bytes with dashboardCardCutMarker, then quoted with
// %q, so a control character or a quote in it cannot break the message.
func preplanQuotedLine(line string) string {
	return strconv.Quote(dashboardCardCut(telemetry.Redact(line), preplanQuotedLineMax))
}

// preplanWorkingNoteSplit splits rest, a Working notes line after its "- ",
// into the tag of preplanWorkingNotesTags that it starts with (the colon
// included) and the text after the tag. The text keeps its spaces. ok is false
// when rest starts with no such tag.
func preplanWorkingNoteSplit(rest string) (tag, text string, ok bool) {
	for _, tag = range preplanWorkingNotesTags {
		if text, ok = strings.CutPrefix(rest, tag); ok {
			return tag, text, true
		}
	}
	return "", "", false
}

// preplanCheckFlows runs P10: the body is "No flow change.", or it holds a
// mermaid fence. Each classDef line equals one of preplanAllowedClassDefs
// after its leading spaces go (see preplanBadClassDef). P10 does not check the
// text twin.
func preplanCheckFlows(lines []string) *preplanFormatError {
	if strings.TrimSpace(strings.Join(lines, "\n")) == preplanNoFlowChange {
		return nil
	}
	for i, line := range lines {
		if preplanBadClassDef(line) {
			return preplanRuleError("P10", "classDef on line %d is not allowed", i+1)
		}
	}
	if mermaid, _ := preplanMermaidLines(lines); !mermaid {
		return preplanRuleError("P10", "the body is not %q and holds no mermaid fence", preplanNoFlowChange)
	}
	return nil
}

// preplanBadClassDef reports whether line is a classDef line that differs
// from every line of preplanAllowedClassDefs. A line is a classDef line when
// it starts with "classDef" after its leading spaces and tabs. The compare
// trims the leading spaces only, so a tab, a trailing space or any other
// change makes the line differ.
func preplanBadClassDef(line string) bool {
	probe := strings.TrimLeft(line, " \t")
	if probe != "classDef" && !strings.HasPrefix(probe, "classDef ") {
		return false
	}
	return !slices.Contains(preplanAllowedClassDefs, strings.TrimLeft(line, " "))
}

// preplanCheckGuardrailSection runs P11: only an empty body is valid,
// because the write deletes this legacy section and never fills it. A body of
// white space only is not empty.
func preplanCheckGuardrailSection(body string) *preplanFormatError {
	if body != "" {
		return preplanRuleError("P11", "only an empty body deletes this section")
	}
	return nil
}

// preplanContractKinds is the one source of the kind list of a Contracts
// label line. preplanContractLabelRe, preplanContractKindList (the P12
// Suggestion and the unknown-line detail) and the tests read it. The Content
// description of PlanSupportIn types the list by hand, because a struct tag
// cannot read a variable; TestPreplanContractKindsInContentTag pins it.
var preplanContractKinds = []string{"Endpoint", "Data", "Config", "Message"}

// preplanContractKindList is the kind list for a text: "Endpoint, Data,
// Config, Message".
var preplanContractKindList = strings.Join(preplanContractKinds, ", ")

// preplanContractLabelForm is the form of a label line, for the error texts.
const preplanContractLabelForm = "**#<id>[, #<id>] <Kind>: <name>**"

// preplanContractLabelRe matches a label line of ## Contracts:
// "**#2 Endpoint: POST /x**" or "**#1, #3 Data: topics table**". Group 1 is
// the id list, group 2 the kind, group 3 the name. It does not check the ids.
var preplanContractLabelRe = regexp.MustCompile(`^\*\*(` + preplanIDListPattern + `) (` + strings.Join(preplanContractKinds, "|") + `): (\S(?:.*\S)?)\*\*$`)

// preplanNoContractRe matches the No contract line: "No contract: #3, #5."
var preplanNoContractRe = regexp.MustCompile(`^No contract: (` + preplanIDListPattern + `)\.$`)

// The P12 details that more than one place returns. Each detail ends with
// the step that fixes the body, because the P12 Suggestion gives only the
// general form.
const (
	preplanP12NoBlock = "line %d is a label line with no code fence or table below it: put a code fence or a table right below each label line"
	preplanP12NoLabel = "line %d starts a code fence or a table with no label line above it: put a label line " + preplanContractLabelForm + " right above each block"
	preplanP12BadID   = preplanBadIDDetail + "%s: write each id as # and a positive whole number, for example #2"
	preplanP12Twice   = "line %d%s lists #%d twice: list each id once"
)

// preplanInNoContractLine is the "%s" part of preplanP12BadID and
// preplanP12Twice for the No contract line. A label line uses "".
const preplanInNoContractLine = " (the No contract line)"

// preplanContractLabelKey is the key that makes two blocks the same: the
// kind and the name in lower case.
type preplanContractLabelKey struct{ kind, name string }

// preplanContractsScan holds the P12 state between the lines of one body.
type preplanContractsScan struct {
	labelIDs   map[int]bool                     // each id that a label line lists
	seenLabels map[preplanContractLabelKey]bool // each kind and name with a block
	noContract []int                            // the ids of the No contract line
	noLine     int                              // line number of the No contract line, 0 when none
	pending    int                              // line number of a label that still waits for its block
}

// preplanCheckContracts runs P12 on lines that passed P1 to P3. The body is
// one or more blocks and at most one No contract line. A block is a label
// line, optional blank lines, then a code fence or a run of table rows. A
// blank line ends a run of table rows. The first failure in line order is
// returned. The loop tracks only the fence and the table; the scan methods
// check the label lines, the No contract line and the ids.
func preplanCheckContracts(lines []string) *preplanFormatError {
	if preplanBlank(lines) {
		return preplanRuleError("P12", "the body is blank: send a labelled block or a No contract line")
	}
	s := preplanContractsScan{labelIDs: map[int]bool{}, seenLabels: map[preplanContractLabelKey]bool{}}
	fence := ""      // the run that opened the current fence, "" outside a fence
	inTable := false // the last block is a table that more rows can extend
	for i, raw := range lines {
		no := i + 1
		if fence != "" {
			fence = preplanFenceStep(fence, raw)
			continue
		}
		line := strings.TrimSpace(raw)
		var err *preplanFormatError
		switch {
		case preplanFenceRun(raw) != "":
			err = s.startBlock(no)
			fence, inTable = preplanFenceStep("", raw), false
		case line == "":
			inTable = false
		case strings.HasPrefix(line, "|"):
			if !inTable {
				err = s.startBlock(no)
			}
			inTable = true
		default:
			inTable = false
			err = s.textLine(no, line)
		}
		if err != nil {
			return err
		}
	}
	return s.finish()
}

// startBlock takes a code fence or the first table row on line no: the block
// of the label that waits for one.
func (s *preplanContractsScan) startBlock(no int) *preplanFormatError {
	if s.pending == 0 {
		return preplanRuleError("P12", preplanP12NoLabel, no)
	}
	s.pending = 0
	return nil
}

// waiting returns the P12 error of a label that still waits for its block.
func (s *preplanContractsScan) waiting() *preplanFormatError {
	if s.pending != 0 {
		return preplanRuleError("P12", preplanP12NoBlock, s.pending)
	}
	return nil
}

// textLine checks line no, a line that is not blank, not a fence and not a
// table row: a label line or the No contract line.
func (s *preplanContractsScan) textLine(no int, line string) *preplanFormatError {
	if m := preplanContractLabelRe.FindStringSubmatch(line); m != nil {
		return s.labelLine(no, m)
	}
	if m := preplanNoContractRe.FindStringSubmatch(line); m != nil {
		return s.noContractLine(no, m[1])
	}
	return preplanRuleError("P12", "line %d is not a label line, a code fence, a table row or the No contract line: %q. "+
		"A label line is %s, and Kind is one of %s", no, line, preplanContractLabelForm, preplanContractKindList)
}

// labelLine checks the label line no. m holds the groups of
// preplanContractLabelRe.
func (s *preplanContractsScan) labelLine(no int, m []string) *preplanFormatError {
	if err := s.waiting(); err != nil {
		return err
	}
	seen := map[int]bool{}
	for _, f := range preplanIDFields(m[1]) {
		switch {
		case !f.ok:
			return preplanRuleError("P12", preplanP12BadID, no, f.text, "")
		case seen[f.id]:
			return preplanRuleError("P12", preplanP12Twice, no, "", f.id)
		}
		seen[f.id] = true
		s.labelIDs[f.id] = true
	}
	key := preplanContractLabelKey{m[2], strings.ToLower(m[3])}
	if s.seenLabels[key] {
		return preplanRuleError("P12", "line %d: %s %q has two blocks: keep one block for each kind and name, and list all its ids in its label line", no, m[2], m[3])
	}
	s.seenLabels[key] = true
	s.pending = no
	return nil
}

// noContractLine checks the No contract line no. list is its id list.
func (s *preplanContractsScan) noContractLine(no int, list string) *preplanFormatError {
	if err := s.waiting(); err != nil {
		return err
	}
	if s.noLine != 0 {
		return preplanRuleError("P12", "line %d is a second No contract line: put every id with no contract in the one No contract line", no)
	}
	s.noLine = no
	prev := 0
	for _, f := range preplanIDFields(list) {
		switch {
		case !f.ok:
			return preplanRuleError("P12", preplanP12BadID, no, f.text, preplanInNoContractLine)
		case f.id == prev:
			return preplanRuleError("P12", preplanP12Twice, no, preplanInNoContractLine, f.id)
		case f.id < prev:
			return preplanRuleError("P12", "line %d%s lists #%d after #%d: list the ids in ascending order", no, preplanInNoContractLine, f.id, prev)
		}
		prev = f.id
		s.noContract = append(s.noContract, f.id)
	}
	return nil
}

// finish runs the checks of the whole body after the last line: no label
// waits for its block, and no id is in a label line and in the No contract
// line.
func (s *preplanContractsScan) finish() *preplanFormatError {
	if err := s.waiting(); err != nil {
		return err
	}
	for _, id := range s.noContract {
		if s.labelIDs[id] {
			return preplanRuleError("P12", "#%d is in a label line and in the No contract line: keep each id in one place only", id)
		}
	}
	return nil
}

// preplanContractIDs returns each id that a label line or the No contract
// line outside a fence lists, when preplanParseID accepts it. It skips every
// other line and every other id, so a body edited by hand gives the ids it
// can read. preplan_check names the P12 error of such a body (see
// preplanContractGaps).
func preplanContractIDs(body string) map[int]bool {
	ids := map[int]bool{}
	fence := ""
	for _, raw := range preplanBodyLines(body) {
		wasOpen := fence != ""
		fence = preplanFenceStep(fence, raw)
		if wasOpen || fence != "" {
			continue
		}
		line := strings.TrimSpace(raw)
		m := preplanContractLabelRe.FindStringSubmatch(line)
		if m == nil {
			m = preplanNoContractRe.FindStringSubmatch(line)
		}
		if m == nil {
			continue
		}
		for _, f := range preplanIDFields(m[1]) {
			if f.ok {
				ids[f.id] = true
			}
		}
	}
	return ids
}

// preplanDecisionsSummary holds the proposal counts of a ## Decisions body.
// A kept row is also live, so Kept is part of Live. A Moved row is in no count.
type preplanDecisionsSummary struct {
	Live, Kept, Dropped int
	CutSet              bool // a valid "Smallest cut:" line exists
}

// preplanSummarizeDecisions counts the rows of a ## Decisions body that
// already passed P4 to P7. Live is every row that starts with neither
// "Dropped:" nor "Moved:". Kept is the live rows whose Reason cell holds
// "Kept with warning:". Dropped is the rows that start with "Dropped:". A body
// with no table header gives the zero value. A row with fewer than 3 cells
// (a row that did not pass P5) is in no count.
func preplanSummarizeDecisions(body string) preplanDecisionsSummary {
	var sum preplanDecisionsSummary
	lines := preplanBodyLines(body)
	rows, after, ok := preplanDecisionTable(lines)
	if !ok {
		return sum
	}
	for _, cells := range rows {
		if len(cells) < 3 {
			continue
		}
		switch decision := cells[1]; {
		case strings.HasPrefix(decision, preplanDroppedPrefix):
			sum.Dropped++
		case preplanRowLive(decision):
			sum.Live++
			if strings.Contains(cells[2], preplanKeptNote) {
				sum.Kept++
			}
		}
	}
	for _, line := range lines[after:] {
		if preplanSmallestCutRe.MatchString(strings.TrimSpace(line)) {
			sum.CutSet = true
		}
	}
	return sum
}

// preplanGoalSentence returns the first sentence of a ## Goal body: the text
// of the first paragraph up to and including the first ". ", else the whole
// first paragraph. The lines of a paragraph join with one space. A blank body
// gives "".
func preplanGoalSentence(body string) string {
	var para []string
	for _, line := range preplanBodyLines(body) {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, line)
	}
	text := strings.Join(para, " ")
	if i := strings.Index(text, ". "); i >= 0 {
		return text[:i+1]
	}
	return text
}

// preplanOpenQuestionCount counts the bullets of an ## Open questions body.
func preplanOpenQuestionCount(body string) int {
	bullets, _ := preplanBullets(body)
	return len(bullets)
}

// preplanBullets reads a body of "- " bullets. bullets holds the trimmed text
// of each line that starts with "- ", in order. other holds each line that is
// not blank and does not start with "- ", for example "* x", "  - x" or "1. x".
func preplanBullets(body string) (bullets, other []string) {
	for _, line := range preplanBodyLines(body) {
		if text, ok := strings.CutPrefix(line, "- "); ok {
			bullets = append(bullets, strings.TrimSpace(text))
		} else if strings.TrimSpace(line) != "" {
			other = append(other, line)
		}
	}
	return bullets, other
}

// preplanLastCheck returns the "Last check:" time, in UTC, of the first
// **Guardrail check:** line in head. ok is false when head has no such line,
// the line has no valid time, or the check record is the legacy
// "## Guardrail check" section, which is not a check line. It reads the time
// with dashboardParseTime, which accepts an RFC 3339 time with or without
// fractional seconds.
func preplanLastCheck(head string) (at time.Time, ok bool) {
	m := preplanGuardrailCheckRe.FindStringSubmatch(head)
	if m == nil {
		return time.Time{}, false
	}
	t := preplanLastCheckRe.FindStringSubmatch(strings.TrimSpace(m[1]))
	if t == nil {
		return time.Time{}, false
	}
	parsed, ok := dashboardParseTime(t[1])
	if !ok {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

// The rule ids of preplanStructureFindings, in the order of the findings.
const (
	preplanRuleOpenFence      = "open-fence"
	preplanRuleEmptySection   = "empty-section"
	preplanRuleDecisionsTable = "decisions-table"
	preplanRuleCutNotLive     = "cut-not-live"
	preplanRuleMovedNoAsk     = "moved-no-question"
	preplanRuleFlowNoProposal = "flow-no-proposal"
)

// preplanFlowMarkRe finds the class mark of a new or changed node in a mermaid
// line, for example "A2[Check]:::changed".
var preplanFlowMarkRe = regexp.MustCompile(`:::(?:new|changed)\b`)

// preplanStructureFinding is one structure finding of a topic file.
type preplanStructureFinding struct {
	Rule    string `json:"rule"`    // one of the preplanRule* constants
	Section string `json:"section"` // "## Goal" ... "## Decisions", "## Open questions", or "" for open-fence
	Row     string `json:"row"`     // "#3", or "" when the rule has no row
	Detail  string `json:"detail"`  // one plain sentence for the report
}

// preplanStructureFindings returns the structure findings of a topic file.
// It reads only data. It never returns nil.
//
// The rules run in this order, and the findings keep it: open-fence,
// empty-section (in preplanSections order), decisions-table, cut-not-live (by
// row id), moved-no-question, flow-no-proposal. The rules read the section
// spans of preplanSectionSpans, so a heading after an unclosed fence counts
// as absent, as in preplanEmptySectionsOf. CRLF and LF line ends give the same
// findings.
//
// When the ## Decisions table does not parse, decisions-table fires once, and
// cut-not-live and moved-no-question do not run. flow-no-proposal still runs,
// and it counts 0 live rows. When the table parses, decisions-table also fires
// once for each row with fewer than 3 cells (no count holds such a row) and
// once for each line after the table that starts with "Smallest cut" but does
// not parse. The rules moved-no-question and flow-no-proposal compare counts
// of rules, not matches of text. "Smallest cut: all." never fires
// cut-not-live.
func preplanStructureFindings(data []byte) []preplanStructureFinding {
	spans, openFence := preplanSectionSpans(data)
	return preplanStructureFindingsOf(data, spans, openFence)
}

// preplanStructureFindingsOf is preplanStructureFindings for spans and
// openFence that the caller already got from preplanSectionSpans(data).
func preplanStructureFindingsOf(data []byte, spans []preplanSpan, openFence string) []preplanStructureFinding {
	findings := []preplanStructureFinding{}
	body := func(name string) (text string, found bool) {
		i := preplanFindSpan(spans, name)
		if i < 0 {
			return "", false
		}
		return string(data[spans[i].bodyStart:spans[i].bodyEnd]), true
	}

	if openFence != "" {
		findings = append(findings, preplanStructureFinding{
			Rule: preplanRuleOpenFence,
			Detail: fmt.Sprintf("A code fence that starts with %s never closes. Each section after it counts as absent.",
				openFence),
		})
	}
	for _, heading := range preplanEmptySectionsOf(data, spans) {
		findings = append(findings, preplanStructureFinding{
			Rule:    preplanRuleEmptySection,
			Section: heading,
			Detail:  fmt.Sprintf("Section %s is empty.", heading),
		})
	}

	decisions, _ := body(preplanDecisionsSection)
	lines := preplanBodyLines(decisions)
	rows, after, tableOK := preplanDecisionTable(lines)
	decisionsHeading := preplanHeadingPrefix + preplanDecisionsSection
	if !tableOK && !preplanBlank(lines) {
		findings = append(findings, preplanStructureFinding{
			Rule:    preplanRuleDecisionsTable,
			Section: decisionsHeading,
			Detail:  "The " + decisionsHeading + " table does not parse. The cut and moved checks did not run.",
		})
	}

	live, moved := 0, 0
	for n, cells := range rows {
		switch {
		case len(cells) < 3:
			findings = append(findings, preplanStructureFinding{
				Rule:    preplanRuleDecisionsTable,
				Section: decisionsHeading,
				Row:     preplanRowLabel(cells),
				Detail: fmt.Sprintf("Table row %d has %s, not 3. The live, moved and cut checks skip it.",
					n+1, preplanCount(len(cells), "cell")),
			})
		case strings.HasPrefix(cells[1], preplanMovedPrefix):
			moved++
		case preplanRowLive(cells[1]):
			live++
		}
	}
	if tableOK {
		for _, line := range lines[after:] {
			text := strings.TrimSpace(line)
			if len(text) >= len(preplanSmallestCutLabel) && strings.EqualFold(text[:len(preplanSmallestCutLabel)], preplanSmallestCutLabel) &&
				!preplanSmallestCutRe.MatchString(text) {
				findings = append(findings, preplanStructureFinding{
					Rule:    preplanRuleDecisionsTable,
					Section: decisionsHeading,
					Detail:  fmt.Sprintf("The line %q does not parse. The cut check skips it.", text),
				})
			}
		}
		findings = append(findings, preplanCutFindings(rows, lines[after:])...)
		questions, _ := body(preplanOpenQuestionsSection)
		if bullets := preplanOpenQuestionCount(questions); moved > bullets {
			findings = append(findings, preplanStructureFinding{
				Rule:    preplanRuleMovedNoAsk,
				Section: preplanHeadingPrefix + preplanOpenQuestionsSection,
				Detail: fmt.Sprintf("%s with %s, but %s%s holds %s.",
					preplanCountVerb(moved, "row", "starts", "start"), preplanMovedPrefix,
					preplanHeadingPrefix, preplanOpenQuestionsSection, preplanCount(bullets, "bullet")),
			})
		}
	}

	if flows, found := body(preplanFlowsSection); found && live == 0 && preplanFlowsMarkNodes(flows) {
		flowsHeading := preplanHeadingPrefix + preplanFlowsSection
		findings = append(findings, preplanStructureFinding{
			Rule:    preplanRuleFlowNoProposal,
			Section: flowsHeading,
			Detail:  flowsHeading + " marks new or changed steps, but no live proposal exists.",
		})
	}
	return findings
}

// preplanRowLabel returns "#<id>" for a row whose first cell is a positive
// whole number, else "".
func preplanRowLabel(cells []string) string {
	if len(cells) > 0 {
		if id, ok := preplanParseID(cells[0]); ok {
			return "#" + strconv.Itoa(id)
		}
	}
	return ""
}

// preplanCount returns "1 row" or "2 rows": n and the noun, with an "s" after
// the noun for any n other than 1.
func preplanCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// preplanCountVerb returns preplanCount and the verb that agrees with it:
// "1 row starts" or "2 rows start".
func preplanCountVerb(n int, noun, one, many string) string {
	if n == 1 {
		return preplanCount(n, noun) + " " + one
	}
	return preplanCount(n, noun) + " " + many
}

// preplanCutFindings returns the cut-not-live findings. rows are the rows of
// the parsed ## Decisions table and tail holds the lines after the table. Only
// the first Smallest cut line counts. Each id of it that names no row, or a row
// that starts with "Dropped:" or "Moved:", gives one finding. The findings
// come in ascending row id, one for each id. A row with fewer than 3 cells, or
// with an id that is not a positive whole number, is no row. When two rows have
// the same id, the first one counts.
func preplanCutFindings(rows [][]string, tail []string) []preplanStructureFinding {
	var ids []int
	for _, line := range tail {
		m := preplanSmallestCutRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		if m[1] != "all" {
			for _, f := range preplanIDFields(m[1]) {
				if f.ok {
					ids = append(ids, f.id)
				}
			}
		}
		break
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)

	decision := map[int]string{}
	for _, cells := range rows {
		if len(cells) < 3 {
			continue
		}
		if id, ok := preplanParseID(cells[0]); ok {
			if _, seen := decision[id]; !seen {
				decision[id] = cells[1]
			}
		}
	}

	var findings []preplanStructureFinding
	for _, id := range ids {
		row := "#" + strconv.Itoa(id)
		text, isRow := decision[id]
		var detail string
		switch {
		case !isRow:
			detail = fmt.Sprintf("Smallest cut names %s, but no row %s exists.", row, row)
		case preplanRowLive(text):
			continue
		default:
			marker := preplanDroppedPrefix
			if strings.HasPrefix(text, preplanMovedPrefix) {
				marker = preplanMovedPrefix
			}
			detail = fmt.Sprintf("Smallest cut names %s, but row %s starts with %s.", row, row, marker)
		}
		findings = append(findings, preplanStructureFinding{
			Rule:    preplanRuleCutNotLive,
			Section: preplanHeadingPrefix + preplanDecisionsSection,
			Row:     row,
			Detail:  detail,
		})
	}
	return findings
}

// preplanFlowsMarkNodes reports whether the body of ## Flows holds a node with
// a ":::new" or ":::changed" mark inside a mermaid fence. A mark in other
// text is no node.
func preplanFlowsMarkNodes(body string) bool {
	_, inside := preplanMermaidLines(preplanBodyLines(body))
	return slices.ContainsFunc(inside, preplanFlowMarkRe.MatchString)
}

// preplanMermaidLines walks lines with preplanFenceStep. found reports whether
// a fence opens with the info string "mermaid". inside holds the lines between
// the open line and the close line of each mermaid fence, in order; an
// unclosed mermaid fence holds every line after its open line.
func preplanMermaidLines(lines []string) (found bool, inside []string) {
	open, mermaid := "", false
	for _, line := range lines {
		next := preplanFenceStep(open, line)
		switch {
		case open == "" && next != "":
			mermaid = strings.TrimSpace(line[len(next):]) == "mermaid"
			found = found || mermaid
		case open != "" && next != "" && mermaid:
			inside = append(inside, line)
		}
		open = next
	}
	return found, inside
}
