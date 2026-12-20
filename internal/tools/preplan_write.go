package tools

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// This file holds the preplan_write action of plan_support: it replaces one
// section body or the Status line of an existing topic file. The find, read
// and write steps are the ones of preplan_check (preplanReadTopicFile,
// preplanWriteBytes), and the content check is preplanCheckSection
// (preplan_format.go).

// preplanReadyMax is the most entries of readyTopicFiles: this topic file and
// up to 3 other ready files. A question offers 4 options at most.
const preplanReadyMax = 4

// preplanReadyRows lists the topic files of a root for the ready list. It is
// dashboardPreplanScan, which reads only the first dashboardPreplanHeadMax
// bytes of each file and gives each warning its kind. Tests replace it to
// make the list fail or warn.
var preplanReadyRows = dashboardPreplanScan

// The starts of the summary sentences of the ready list. The preplan skill
// (Step 5) prints each summary sentence that starts with
// preplanReadyNotePrefix.
const (
	preplanReadyNotePrefix = "Ready topic files "
	preplanReadyNotListed  = preplanReadyNotePrefix + "not listed: "
	preplanReadyIncomplete = preplanReadyNotePrefix + "may be incomplete: "
)

// The next texts of preplan_write, one for each outcome. preplanWriteNext
// picks one.
const (
	// preplanWriteNextWritten is the next text when a section or the Status
	// line was written (also for the status in progress).
	preplanWriteNextWritten = "Continue the current preplan step. Read preplanFile only when you need its new state."
	// preplanWriteNextNoop is the next text of a call that wrote nothing.
	preplanWriteNextNoop = "Nothing changed: the section is absent and content is empty. Continue the current preplan step."
	// preplanWriteNextReady is the next text of topicStatus ready for plan.
	preplanWriteNextReady = "Go to the Step 5 handoff. Offer readyTopicFiles as the plan files. readyLeftOut more ready files are not in the list."
	// preplanWriteNextPaused is the next text of topicStatus paused.
	preplanWriteNextPaused = "The topic file is paused. End the preplan run. Run /sdlc:preplan with the same topic to continue."
	// preplanWriteNextPlanned is the next text of topicStatus planned.
	preplanWriteNextPlanned = "The topic file is planned and names the plan file. Continue the current /sdlc:plan step."
)

// The entries of written for the Status line and the Plan line.
const (
	preplanWriteStatusPart = "Status"
	preplanWritePlanPart   = "Plan"
)

// preplanTitleRe matches the "# " title line of a topic file.
var preplanTitleRe = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(preplanTitlePrefix))

// preplanWriteDescription returns the preplan_write line of the plan_support
// tool description. The numbers come from the constants that the code uses,
// so the text cannot go stale; TestPreplanToolDescription pins the text.
func preplanWriteDescription() string {
	head := strconv.Itoa(dashboardPreplanHeadMax)
	return "- preplan_write: Replace one section body, the Status line or the Plan line of an existing topic file. " +
		"Requires topic, and section with content, or topicStatus; topicStatus planned also requires planFile. content is required with section and not allowed without it; an empty string counts as content. " +
		"section, content, topicStatus and planFile sent with another action return DomainError. " +
		"It finds and reads the file as preplan_check does and never creates one. " +
		"It checks content against the topic-file format rules and refuses a body that breaks one, with the rule id. " +
		"Before the check it changes each CR LF in content to LF and removes the final line ends; the rules, the " + strconv.Itoa(preplanWriteContentMax) + "-byte limit of rule P1 included, check that value, and the file stores it with the line ends of the file. " +
		"It replaces the body under the first matching section heading, adds an absent Working notes section after Decisions, adds an absent Open questions section after Working notes (else after Decisions), and deletes the Open questions, Guardrail check or Working notes section when content is empty. " +
		"When section is the last section and a code fence in its body never closes, the replace or the delete runs to the end of the file: it also removes the text after the fence, each ## heading that the fence hides included. " +
		"summary gives the line count of the old body. " +
		"It replaces the first Status line in the first " + head + " bytes, else inserts one before the Started line, else after the title line, else as the first line. " +
		"topicStatus planned requires planFile, the absolute plan file path (at most " + strconv.Itoa(preplanPlanFileMaxBytes) + " bytes; the white space around it is trimmed first). It writes **Plan:** <planFile> right after the Status line and replaces the first Plan line in the first " + head + " bytes. " +
		"A later write that omits planFile keeps the Plan line. planFile with another status, with section or with another action returns DomainError; the message gives a byte count or a position, never the value. " +
		"summary names each extra heading, Status line or Plan line that stays, and the planFile that a planned write stored, masked for secrets. " +
		"It writes a temp file and renames it, and the file keeps its mode. " +
		"topicStatus ready for plan also lists the preplan folder and reads the first " + head + " bytes of each other topic file there (the newest " + strconv.Itoa(dashboardPreplanLimit) + "). " +
		"It returns readyTopicFiles (this file first, then up to " + strconv.Itoa(preplanReadyMax-1) + " other ready files, newest first) and readyLeftOut. " +
		"A failed list or head read of another file does not fail the call: summary names it. " +
		"Returns preplanFile, written (the section name, Status and Plan, as written), readyTopicFiles, readyLeftOut, summary, next. " +
		"A bad input or a broken rule returns DomainError and writes nothing. " +
		"A missing file, a link or a file that is not regular returns DomainError. " +
		"Two matching files, a file over " + dashboardDeleteReadMaxText + ", a write that would make it larger than " + dashboardDeleteReadMaxText + ", or a section heading that is absent or hidden by an open fence returns DataError. " +
		"A list failure of the preplan folder, or a preplan folder that holds more than " + strconv.Itoa(preplanDirMax) + " names, returns InfraError. " +
		"An Lstat, read or write failure of the topic file returns InfraError and leaves the file as it was. " +
		"A dangling link at the preplan folder returns InfraError."
}

// preplanWriteFieldError returns a DomainError when an action other than
// preplan_write gets section, content, topicStatus or planFile, in that order,
// so that nothing runs. It returns nil for preplan_write and for a call with
// none of the four fields.
func preplanWriteFieldError(in PlanSupportIn) error {
	if in.Action == preplanWriteAction {
		return nil
	}
	// content counts when it is sent, also as an empty string.
	for _, f := range []struct {
		name string
		sent bool
	}{
		{"section", in.Section != ""},
		{"content", in.Content != nil},
		{"topicStatus", in.TopicStatus != ""},
		{"planFile", in.PlanFile != ""},
	} {
		if f.sent {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("%s: %s is a preplan_write field", in.Action, f.name),
				Suggestion: fmt.Sprintf("Remove %s, or use action preplan_write.", f.name),
			}
		}
	}
	return nil
}

// preplanWriteInputError checks the fields of a preplan_write call before
// any file is read: content needs section, section needs content (an empty
// string counts as sent), the call writes something, the section and the
// status are known values, and content passes the format rules of the
// section (preplanCheckSection). The content rules, the P1 size limit
// (preplanWriteContentMax) included, check preplanWriteContent of content:
// the same value that the write stores. The combination rules read content
// as sent. Each error is a DomainError whose message starts with
// "preplan_write:"; a broken rule wraps the *preplanFormatError as its Cause,
// and its Suggestion (preplanFormatSuggestion) states the accepted form.
func preplanWriteInputError(in PlanSupportIn) error {
	const action = preplanWriteAction
	if err := preplanPlanFileError(in); err != nil {
		return err
	}
	var msg, suggestion string
	switch {
	case in.Section == "" && in.Content != nil:
		msg, suggestion = "content needs section", "Add section with the name of the section to write, or remove content."
	case in.Section == "" && in.TopicStatus == "":
		msg, suggestion = "nothing to write", "Add section and content, or add topicStatus."
	case in.Section != "" && !slices.Contains(preplanWriteSections, in.Section):
		msg = fmt.Sprintf("section %q is not a topic-file section", in.Section)
		suggestion = "Use one of: " + strings.Join(preplanWriteSections, ", ") + "."
	case in.Section != "" && in.Content == nil:
		msg = "section needs content"
		suggestion = "Add content with the full new body of section. Send content as an empty string only to clear the body, or to delete the " +
			preplanOpenQuestionsSection + ", " + preplanGuardrailCheckSection + " or " + preplanWorkingNotesSection + " section. " +
			preplanFlowsSection + " and " + preplanContractsSection + " refuse an empty string (rules P10 and P12)."
	case in.TopicStatus != "" && !slices.Contains(PreplanStatuses, in.TopicStatus):
		msg = fmt.Sprintf("topicStatus %q is not a preplan status", in.TopicStatus)
		suggestion = "Use " + preplanStatusList() + "."
	case in.Section != "":
		if ferr := preplanCheckSection(in.Section, preplanWriteContent(*in.Content)); ferr != nil {
			return &mcpserver.DomainError{
				Msg:        action + ": " + ferr.Error(),
				Suggestion: preplanFormatSuggestion(ferr),
				Cause:      ferr,
			}
		}
	}
	if msg == "" {
		return nil
	}
	return &mcpserver.DomainError{Msg: action + ": " + msg, Suggestion: suggestion}
}

// preplanStatusList returns the values of PreplanStatuses as one list, for
// example "in progress, ready for plan, paused or planned".
func preplanStatusList() string {
	n := len(PreplanStatuses)
	if n < 2 {
		return strings.Join(PreplanStatuses, "")
	}
	return strings.Join(PreplanStatuses[:n-1], ", ") + " or " + PreplanStatuses[n-1]
}

// preplanPlanFilePathClause is the first clause of the two Suggestions that
// name the form of planFile (a relative path, a path over the limit).
const preplanPlanFilePathClause = "Pass the absolute path of the plan file"

// preplanPlanFileExample is a valid planFile. The Suggestions of a relative
// path and of a control character show it.
const preplanPlanFileExample = "/Users/me/.claude/plans/2026-12-20-login.md"

// preplanPlanFileError checks the planFile input of a preplan_write call, in
// this order: planned needs planFile, planFile needs the status planned,
// planFile is not allowed with section, it is an absolute path, it has at most
// preplanPlanFileMaxBytes bytes, and it holds no control character and no line
// or paragraph separator (U+2028, U+2029). planPreplanWrite trims the spaces
// around planFile before this check, so the checked value is the stored value.
// The path is only text: it is never opened. No message holds the value of
// planFile. Each error is a DomainError whose message starts with
// "preplan_write:".
func preplanPlanFileError(in PlanSupportIn) error {
	const action = preplanWriteAction
	var msg, suggestion string
	switch {
	case in.PlanFile == "" && in.TopicStatus == preplanStatusPlanned:
		msg, suggestion = "planFile is required with topicStatus planned", "Add planFile with the absolute path of the plan file."
	case in.PlanFile == "":
		return nil
	case in.TopicStatus != preplanStatusPlanned:
		msg, suggestion = "planFile is allowed only with topicStatus planned", "Remove planFile, or set topicStatus to planned."
	case in.Section != "":
		msg, suggestion = "planFile is not allowed with section", "Remove planFile, or send it in a separate call with topicStatus planned."
	case !filepath.IsAbs(in.PlanFile):
		msg, suggestion = "planFile must be an absolute path", preplanPlanFilePathClause+", for example "+preplanPlanFileExample+"."
	case len(in.PlanFile) > preplanPlanFileMaxBytes:
		msg = fmt.Sprintf("planFile has %d bytes. The limit is %d bytes.", len(in.PlanFile), preplanPlanFileMaxBytes)
		suggestion = preplanPlanFilePathClause + ", at most " + strconv.Itoa(preplanPlanFileMaxBytes) + " bytes."
	default:
		for i, r := range in.PlanFile {
			if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
				msg = fmt.Sprintf("planFile holds a control character at byte %d", i)
				suggestion = "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."
				break
			}
		}
	}
	if msg == "" {
		return nil
	}
	return &mcpserver.DomainError{Msg: action + ": " + msg, Suggestion: suggestion}
}

// preplanEdit is the topic file text that preplan_write builds: the bytes,
// the parts that the call writes (a section name, "Status" and "Plan"), and
// the sentences of the summary.
type preplanEdit struct {
	data    []byte
	written []string
	notes   []string
}

// planPreplanWrite replaces one section body and/or the Status line of the
// existing topic file for in.Topic. The steps run in this order, and no step
// before step 4 writes. Every error message starts with "preplan_write:".
//
//  1. preplanWriteInputError: the fields and the content rules (DomainError).
//  2. preplanReadTopicFile: the slug, the one topic file, its checks and its
//     bytes, as for preplan_check.
//  3. preplanEdit.setSection, then preplanEdit.setStatus, then (for
//     topicStatus planned) preplanEdit.setPlanLine, on the bytes in memory
//     (a section that is not found: DataError).
//  4. preplanSaveTopic: the size check (DataError) and one write through
//     preplanWriteBytes (InfraError; the old file stays as it was). A call
//     whose written list is empty writes nothing.
//  5. For topicStatus ready for plan, preplanReadyList lists the ready topic
//     files. A failed list does not fail the call.
func planPreplanWrite(mainRoot string, in PlanSupportIn) (PlanSupportOut, error) {
	const action = preplanWriteAction
	// The card reader trims the Plan line, so the stored value is trimmed too.
	in.PlanFile = strings.TrimSpace(in.PlanFile)
	if err := preplanWriteInputError(in); err != nil {
		return PlanSupportOut{}, err
	}
	topic, err := preplanReadTopicFile(action, mainRoot, in.Topic)
	if err != nil {
		return PlanSupportOut{}, err
	}
	var content string
	if in.Content != nil {
		content = preplanWriteContent(*in.Content)
	}
	edit := &preplanEdit{data: topic.data, written: []string{}}
	if in.Section != "" {
		if err := edit.setSection(topic.file, in.Section, content); err != nil {
			return PlanSupportOut{}, err
		}
	}
	if in.TopicStatus != "" {
		edit.setStatus(in.TopicStatus)
	}
	if in.TopicStatus == preplanStatusPlanned {
		edit.setPlanLine(in.PlanFile)
	}
	if len(edit.written) > 0 {
		if err := preplanSaveTopic(action, topic, edit.data, preplanWriteLargeSuggestion(content)); err != nil {
			return PlanSupportOut{}, err
		}
	}
	if _, openFence := preplanSectionSpans(edit.data); openFence != "" {
		edit.notes = append(edit.notes, fmt.Sprintf("A %s fence is still open at the end of the file, so each ## heading after it counts as absent.", openFence))
	}
	out := PlanSupportOut{PreplanFile: topic.file, Written: &edit.written}
	if in.TopicStatus == preplanStatusReadyForPlan {
		files, leftOut, notes := preplanReadyList(mainRoot, topic.file)
		out.ReadyTopicFiles, out.ReadyLeftOut = &files, &leftOut
		edit.notes = append(edit.notes, notes...)
	}
	out.Summary = strings.Join(append([]string{"Topic file " + topic.name + "."}, edit.notes...), " ")
	out.Next = preplanWriteNext(in.TopicStatus, edit.written)
	return out, nil
}

// preplanWriteContent returns content in the form that preplan_write checks
// and stores: each CR LF changed to LF, and the final line ends removed.
// preplanBodyText then gives each line the line end of the file.
func preplanWriteContent(content string) string {
	return strings.TrimRight(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
}

// preplanSaveTopic writes data over the topic file through preplanWriteBytes.
// data larger than dashboardDeleteReadMax is a DataError with the Suggestion
// large, and nothing is written: the next read would refuse the file. A write
// failure is the InfraError of preplanWriteFailure.
func preplanSaveTopic(action string, topic preplanFoundTopic, data []byte, large string) error {
	if len(data) > dashboardDeleteReadMax {
		return &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s: %s would be %d bytes, more than %d", action, topic.file, len(data), dashboardDeleteReadMax),
			Suggestion: large,
		}
	}
	if err := preplanWriteBytes(topic.file, data); err != nil {
		return preplanWriteFailure(action, topic.dir, err)
	}
	return nil
}

// preplanWriteLargeSuggestion returns the Suggestion of a write that would
// make the topic file larger than dashboardDeleteReadMax. With content, a
// shorter content fixes it. Without content (a Status write, or an empty
// content), only a smaller file fixes it.
func preplanWriteLargeSuggestion(content string) string {
	if content != "" {
		return "Shorten the content" + preplanWriteAgain
	}
	return "Make the topic file smaller than " + dashboardDeleteReadMaxText + " by hand" + preplanWriteAgain
}

// preplanWriteNext returns the next text of a successful preplan_write call.
// The first match wins: topicStatus ready for plan, topicStatus paused,
// topicStatus planned, a written list that is not empty, else the no-op text.
func preplanWriteNext(status string, written []string) string {
	switch {
	case status == preplanStatusReadyForPlan:
		return preplanWriteNextReady
	case status == preplanStatusPaused:
		return preplanWriteNextPaused
	case status == preplanStatusPlanned:
		return preplanWriteNextPlanned
	case len(written) > 0:
		return preplanWriteNextWritten
	}
	return preplanWriteNextNoop
}

// setSection sets the body of section to content, in the form of
// preplanWriteContent, in e.data. It replaces the
// body under the first "## <section>" heading outside a fence. An empty
// content deletes an Open questions, Guardrail check or Working notes
// section, and on such a section that is absent it changes nothing. An absent
// Working notes section goes after the Decisions section, and an absent Open
// questions section goes after the Working notes section, else after the
// Decisions section (addSectionAfter). Any other absent section, or an insert
// place inside a fence that is still open, is a DataError that names file.
// The section name goes into e.written when it replaces, adds or deletes a
// section: a replace with the same body still counts as written. When the
// target is the last section and a fence is still open in its body, the
// replace or the delete runs to the end of the file, and a note says so. A
// replace or a delete also notes the size of the old body
// (preplanOldBodyNote).
func (e *preplanEdit) setSection(file, section, content string) error {
	spans, openFence := preplanSectionSpans(e.data)
	eol := preplanFileEOL(e.data)
	deletable := section == preplanOpenQuestionsSection || section == preplanGuardrailCheckSection || section == preplanWorkingNotesSection
	i := preplanFindSpan(spans, section)
	// The last span holds the fence that is still open: its body runs to the
	// end of the file, over every heading that the fence hides.
	fenceInBody := i >= 0 && openFence != "" && spans[i].bodyEnd == len(e.data)
	switch {
	case i < 0 && deletable && content == "":
		e.notes = append(e.notes, fmt.Sprintf("Nothing changed in ## %s: the section is absent and content is empty.", section))
		return nil
	case i < 0 && section == preplanWorkingNotesSection:
		return e.addSectionAfter(file, section, content, preplanDecisionsSection)
	case i < 0 && section == preplanOpenQuestionsSection:
		return e.addSectionAfter(file, section, content, preplanWorkingNotesSection, preplanDecisionsSection)
	case i < 0:
		return preplanSectionNotFound(file, section, preplanNotFoundSuggestion)
	case deletable && content == "":
		old := e.data[spans[i].bodyStart:spans[i].bodyEnd]
		e.notes = append(e.notes, fmt.Sprintf("Deleted the ## %s section.", section), preplanOldBodyNote(old))
		e.data = slices.Concat(e.data[:spans[i].lineStart], e.data[spans[i].bodyEnd:])
		if fenceInBody {
			e.notes = append(e.notes, "The old body held a code fence that never closed, so the write deleted the text up to the end of the file.")
		}
	default:
		s := spans[i]
		body := preplanBodyText(e.data[:s.bodyStart], content, eol, s.bodyEnd < len(e.data))
		e.notes = append(e.notes, fmt.Sprintf("Replaced the body of ## %s.", section), preplanOldBodyNote(e.data[s.bodyStart:s.bodyEnd]))
		e.data = slices.Concat(e.data[:s.bodyStart], []byte(body), e.data[s.bodyEnd:])
		if fenceInBody {
			e.notes = append(e.notes, "The old body held a code fence that never closed, so the write replaced the text up to the end of the file.")
		}
	}
	if extra := preplanSpanCount(spans, section) - 1; extra > 0 {
		e.notes = append(e.notes, fmt.Sprintf("%d more \"## %s\" headings stay in the file.", extra, section))
	}
	e.written = append(e.written, section)
	return nil
}

// addSectionAfter inserts a section with content at the end of the body of
// the first anchor section that exists: anchor, then each of fallbacks in
// order. No anchor section at all is the DataError of preplanSectionNotFound
// for the last anchor. An anchor that is the last section while a fence is
// still open (the insert would be code) is the DataError of
// preplanSectionNotFound for section, with the Suggestion of
// preplanFencedSuggestion. The new text takes the line end of the file
// (preplanFileEOL).
func (e *preplanEdit) addSectionAfter(file, section, content, anchor string, fallbacks ...string) error {
	spans, openFence := preplanSectionSpans(e.data)
	eol := preplanFileEOL(e.data)
	anchors := append([]string{anchor}, fallbacks...)
	k := -1
	anchor = anchors[len(anchors)-1]
	for _, name := range anchors {
		if k = preplanFindSpan(spans, name); k >= 0 {
			anchor = name
			break
		}
	}
	if k < 0 {
		return preplanSectionNotFound(file, anchor, preplanNotFoundSuggestion)
	}
	at := spans[k].bodyEnd
	if openFence != "" && at == len(e.data) {
		return preplanSectionNotFound(file, section, preplanFencedSuggestion(anchor, section))
	}
	before := string(e.data[:at])
	heading := preplanSpacing(before, eol) + preplanHeadingPrefix + section + eol
	insert := heading + preplanBodyText([]byte(before+heading), content, eol, at < len(e.data))
	e.data = slices.Concat(e.data[:at], []byte(insert), e.data[at:])
	e.notes = append(e.notes, fmt.Sprintf("Added the ## %s section after ## %s.", section, anchor))
	e.written = append(e.written, section)
	return nil
}

// preplanBodyText returns the text that goes after a heading line: a blank
// line, content (already in the form of preplanWriteContent) with each line
// end made eol, one line end, and one more blank line when more follows
// (more). An empty content gives one blank line only. before is the text up to the body: when
// it does not end with a line feed (a heading with no line end), the text
// starts with eol to end the heading line.
func preplanBodyText(before []byte, content, eol string, more bool) string {
	var b strings.Builder
	if len(before) > 0 && !bytes.HasSuffix(before, []byte("\n")) {
		b.WriteString(eol)
	}
	b.WriteString(eol)
	if content == "" {
		return b.String()
	}
	b.WriteString(strings.ReplaceAll(content, "\n", eol) + eol)
	if more {
		b.WriteString(eol)
	}
	return b.String()
}

// preplanOldBodyNote returns the summary sentence of the size of the body
// that a replace or a delete removes: "The old body had N lines of text.",
// where N counts the lines that are not blank, with "1 line" for one.
func preplanOldBodyNote(old []byte) string {
	n := 0
	for _, line := range preplanBodyLines(string(old)) {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	if n == 1 {
		return "The old body had 1 line of text."
	}
	return fmt.Sprintf("The old body had %d lines of text.", n)
}

// preplanSpanCount returns the number of spans named name.
func preplanSpanCount(spans []preplanSpan, name string) int {
	n := 0
	for _, s := range spans {
		if s.name == name {
			n++
		}
	}
	return n
}

// The Suggestions of a section that preplan_write cannot place.
const (
	// preplanNotFoundSuggestion is the Suggestion of a skeleton heading that
	// is absent or hidden by a fence that is still open. preplan_context adds
	// the heading (addPreplanHeadings), so one retry then finds it.
	preplanNotFoundSuggestion = "Call plan_support preplan_context with the same topic. It adds each absent section heading, and closes a fence that is still open at the end of the file. Then call preplan_write again with the same section and content."
)

// preplanFencedSuggestion returns the Suggestion of a section whose place,
// after the last section anchor, is inside a fence that is still open.
// preplan_context does not help here: every skeleton heading is there, so it
// adds nothing and closes no fence. An anchor replace runs to the end of the
// file and so removes the open fence.
func preplanFencedSuggestion(anchor, section string) string {
	return "Send the full body of ## " + anchor + " with preplan_write, with the fence closed. The write replaces the text up to the end of the file. Then call preplan_write again with section " + section + " and the same content."
}

// preplanSectionNotFound returns the DataError of a section that is absent
// from file or that has no place outside a fence that is still open, with
// the given Suggestion.
func preplanSectionNotFound(file, section, suggestion string) error {
	return &mcpserver.DataError{
		Msg:        fmt.Sprintf("%s: section %q not found in %s", preplanWriteAction, section, file),
		Suggestion: suggestion,
	}
}

// setStatus sets the Status line of e.data to status. It replaces the first
// Status line in the first dashboardPreplanHeadMax bytes
// (dashboardReplaceStatusLine), else inserts one (preplanInsertStatus). The
// same status as now still counts as written: the write is a full-value
// write, so a repeated call gives the same file.
func (e *preplanEdit) setStatus(status string) {
	e.written = append(e.written, preplanWriteStatusPart)
	extra := len(dashboardPreplanStatusRe.FindAllIndex(preplanHead(e.data), -1)) - 1
	next, current, found := dashboardReplaceStatusLine(e.data, status)
	if !found {
		var note string
		e.data, note = preplanInsertStatus(e.data, status)
		e.notes = append(e.notes, note)
		return
	}
	e.data = next
	e.notes = append(e.notes, fmt.Sprintf("Set the Status line to %s. Old status: %s.", status, current))
	if extra > 0 {
		e.notes = append(e.notes, fmt.Sprintf("%d more Status lines stay in the file.", extra))
	}
}

// setPlanLine sets the Plan line of e.data to "**Plan:** <planFile>". It
// replaces the first Plan line in the first dashboardPreplanHeadMax bytes,
// else inserts one on the line after the Status line, with the line end of
// the Status line. setStatus must run first: it always leaves a Status line,
// which this insert needs. An extra Plan line stays, and a note names it. The
// same planFile as now still counts as written, so a repeated call gives the
// same file. planFile is only text: the tool never opens it. The summary notes
// show planFile masked for secrets, as the topic card does.
func (e *preplanEdit) setPlanLine(planFile string) {
	e.written = append(e.written, preplanWritePlanPart)
	line := preplanPlanPrefix + " " + planFile
	shown := telemetry.Redact(planFile)
	extra := len(preplanPlanLineRe.FindAllIndex(preplanHead(e.data), -1)) - 1
	if next, _, found := replacePreplanHeadLine(e.data, preplanPlanLineRe, line); found {
		e.data = next
		e.notes = append(e.notes, "Set the Plan line to "+shown+".")
		switch {
		case extra == 1:
			e.notes = append(e.notes, "1 more Plan line stays in the file.")
		case extra > 1:
			e.notes = append(e.notes, fmt.Sprintf("%d more Plan lines stay in the file.", extra))
		}
		return
	}
	loc := dashboardPreplanStatusRe.FindIndex(preplanHead(e.data))
	if loc == nil {
		// setStatus put the Status line outside the head (a title line that
		// is longer than the head). Place the Plan line after that line.
		// loc is not nil after this search, because setStatus ran first and
		// always leaves a Status line in e.data.
		loc = dashboardPreplanStatusRe.FindIndex(e.data)
	}
	at, eol, last := preplanAfterLine(e.data, loc[0])
	insert := line + eol
	if last {
		insert = preplanFileEOL(e.data) + line
	}
	e.data = slices.Concat(e.data[:at], []byte(insert), e.data[at:])
	e.notes = append(e.notes, "Inserted the Plan line "+shown+" after the Status line.")
}

// preplanAfterLine returns where text goes after the line of data that holds
// the byte pos. at is the byte after the line feed of that line, and eol is
// its line end ("\r\n" or "\n"). last is true when that line is the last line
// and has no line end: then at is len(data), eol is "\n", and the caller must
// end the line before its text.
func preplanAfterLine(data []byte, pos int) (at int, eol string, last bool) {
	nl := preplanLineEnd(data, pos)
	if nl == len(data) {
		return len(data), "\n", true
	}
	return nl + 1, preplanEOL(data, nl), false
}

// preplanInsertStatus returns data with a new "**Status:** <status>" line and
// the summary sentence that names its place: before the Started line in the
// first dashboardPreplanHeadMax bytes, else after the first "# " title line
// there, else as the first line. The new line uses the first line end of
// data. Every other byte stays the same.
func preplanInsertStatus(data []byte, status string) (next []byte, note string) {
	eol := preplanFileEOL(data)
	line := dashboardPreplanStatusPrefix + " " + status
	head := preplanHead(data)
	if loc := dashboardPreplanStartedRe.FindIndex(head); loc != nil {
		return slices.Concat(data[:loc[0]], []byte(line+eol+eol), data[loc[0]:]),
			"Inserted the Status line " + status + " before the Started line."
	}
	if loc := preplanTitleRe.FindIndex(head); loc != nil {
		at, _, last := preplanAfterLine(data, loc[0])
		insert := eol + line + eol
		if last {
			insert = eol + insert
		}
		return slices.Concat(data[:at], []byte(insert), data[at:]),
			"Inserted the Status line " + status + " after the title line."
	}
	insert := line + eol
	if len(data) > 0 {
		insert += eol
	}
	return slices.Concat([]byte(insert), data), "Inserted the Status line " + status + " as the first line."
}

// preplanReadyList returns readyTopicFiles and readyLeftOut for file, the
// topic file under mainRoot that the call set to ready for plan, and the
// summary sentences of the list. file is always first, also when the list
// has no row for it. The other rows with status ready for plan follow in the
// newest-first order of preplanReadyRows, up to preplanReadyMax entries in
// all; leftOut counts the ready rows that do not fit. Only a warning that can
// change the list gives a note, and each note starts with
// preplanReadyNotePrefix:
//
//   - a folder that cannot be listed: "Ready topic files not listed: <error>."
//   - a topic file that is not read: "Ready topic files may be incomplete:
//     <warning>."
//   - files older than the newest dashboardPreplanLimit: "Ready topic files
//     may be incomplete: <warning>, and readyLeftOut does not count them."
//
// A Started time that does not parse changes only the duration of a row, so
// it gives no note.
func preplanReadyList(mainRoot, file string) (files []string, leftOut int, notes []string) {
	files = []string{file}
	self := strings.TrimSuffix(filepath.Base(file), ".md")
	rows, warnings := preplanReadyRows(mainRoot)
	for _, w := range warnings {
		switch w.kind {
		case dashboardPreplanWarnFolder:
			notes = append(notes, preplanReadyNotListed+w.detail+".")
		case dashboardPreplanWarnFile:
			notes = append(notes, preplanReadyIncomplete+w.text+".")
		case dashboardPreplanWarnOlder:
			notes = append(notes, preplanReadyIncomplete+w.text+", and readyLeftOut does not count them.")
		}
	}
	for _, row := range rows {
		if row.Status != preplanStatusReadyForPlan || row.Slug == self {
			continue
		}
		if len(files) < preplanReadyMax {
			files = append(files, filepath.Join(mainRoot, filepath.FromSlash(row.Path)))
			continue
		}
		leftOut++
	}
	return files, leftOut, notes
}
