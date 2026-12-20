package tools

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// ---------------------------------------------------------------------------
// dashboard_card tool: the card of a preplan topic
// ---------------------------------------------------------------------------

// DashboardCardTopicOut is the output of the dashboard_card tool for a preplan
// topic. It has no field of a run.
type DashboardCardTopicOut struct {
	Summary          string                     `json:"summary" jsonschema_description:"One line: the topic and its status. When a code fence is open at the end of the topic file, the last sentence is the warning about it."`
	Kind             string                     `json:"kind" jsonschema_description:"preplan."`
	Topic            string                     `json:"topic" jsonschema_description:"The topic of the input, without the spaces around it."`
	TopicFile        string                     `json:"topicFile" jsonschema_description:"File name of the topic file, without its folder."`
	Status           string                     `json:"status" jsonschema_description:"Topic status: in progress, ready for plan, paused or planned as the topic file stores it, or unknown when the first 4096 bytes of the file hold no such status."`
	Final            bool                       `json:"final" jsonschema_description:"Copy of the final input: true for the end card."`
	Snapshot         bool                       `json:"snapshot,omitempty" jsonschema_description:"true for a middle card that the view draws once and does not refresh. Absent unless true: absent when snapshot was not sent, and absent when final is true, because final wins."`
	StartedAt        string                     `json:"startedAt,omitempty" jsonschema_description:"Start time of the topic, RFC 3339 UTC. Absent when the topic file has no valid Started line."`
	PlanFile         string                     `json:"planFile,omitempty" jsonschema_description:"Absolute plan file path from the **Plan:** line of the topic file, not the file name that a run card gives in its planFile. Masked for secrets, then cut at 4096 bytes: a cut path ends with the cut marker, and no warning names the cut. Absent when the file has no Plan line."`
	Sections         []DashboardCardSection     `json:"sections" jsonschema_description:"The 8 skeleton sections of a topic file, in skeleton order."`
	Proposals        *DashboardCardProposals    `json:"proposals,omitempty" jsonschema_description:"Counts of the proposals in the Decisions section. Absent when the section cannot be read."`
	OpenQuestions    *int                       `json:"openQuestions,omitempty" jsonschema_description:"Count of the open questions; 0 when there is none. Absent when the section cannot be read."`
	WorkingNotes     []DashboardCardWorkingNote `json:"workingNotes,omitempty" jsonschema_description:"Up to 20 Working notes of the topic file, in file order. Absent when the file has no Working notes section, the section holds no note line, or an open code fence hides it."`
	WorkingNotesLeft int                        `json:"workingNotesLeft,omitempty" jsonschema_description:"Count of the Working notes after the first 20. Absent when it is 0: the file has no Working notes section, or the section holds 20 notes or fewer."`
	Next             string                     `json:"next" jsonschema_description:"What the caller does next."`
	Text             string                     `json:"text,omitempty" jsonschema_description:"Client with no card only: the topic card as a fixed-width text block. Print it in the chat unchanged, in a code block."`
}

// DashboardCardWorkingNote is one Working note of a topic file.
type DashboardCardWorkingNote struct {
	Tag  string `json:"tag" jsonschema_description:"idea, finding, draft, check in progress, or note for a line with no known tag."`
	Text string `json:"text" jsonschema_description:"The text of the note after its tag: masked for secrets, then cut at 500 bytes. A cut text ends with the cut marker, which counts toward the 500."`
}

// DashboardCardSection is one skeleton section of a topic file.
type DashboardCardSection struct {
	Name   string `json:"name" jsonschema_description:"Section name, for example Goal."`
	Status string `json:"status" jsonschema_description:"filled, next (the first empty section of a topic in progress), empty, or not read (an open code fence can hide the section)."`
}

// DashboardCardProposals holds the proposal counts of a topic.
type DashboardCardProposals struct {
	Pass    int `json:"pass" jsonschema_description:"Count of the live proposals with no guardrail warning."`
	Kept    int `json:"kept" jsonschema_description:"Count of the live proposals that the user kept with a guardrail warning."`
	Dropped int `json:"dropped" jsonschema_description:"Count of the dropped proposals."`
}

// dashboardCardKindPreplan is the kind of a topic card.
const dashboardCardKindPreplan = "preplan"

// dashboardCardTopicUnknown is the status of a topic whose file head holds no
// status of PreplanStatuses.
const dashboardCardTopicUnknown = "unknown"

// dashboardCardWorkingNotesMax is the most Working notes that a topic card
// shows. The notes after it count in WorkingNotesLeft.
const dashboardCardWorkingNotesMax = 20

// dashboardCardWorkingNoteMaxText is the most bytes of the text of one Working
// note on a topic card, with the cut marker.
const dashboardCardWorkingNoteMaxText = 500

// dashboardCardCutMarker ends a text that the card cut. It counts toward the
// cap of the text.
const dashboardCardCutMarker = "…"

// dashboardCardWorkingNoteUntagged is the tag of a Working notes line that
// starts with no tag of preplanWorkingNotesTags.
const dashboardCardWorkingNoteUntagged = "note"

// The values of DashboardCardSection.Status.
const (
	dashboardCardSectionFilled  = "filled"
	dashboardCardSectionNext    = "next"
	dashboardCardSectionEmpty   = "empty"
	dashboardCardSectionNotRead = "not read"
)

// dashboardCardCallAgain ends each topic lookup Suggestion that a second card
// call can fix (preplanRetry).
const dashboardCardCallAgain = ", then call dashboard_card again."

// dashboardCardNoTopicSuggestion is the Suggestion of a card call that finds
// no topic file (preplanNoFileSuggestionFor).
const dashboardCardNoTopicSuggestion = "Run /sdlc:preplan with this topic to create its file, or pass the topic of an existing file."

// dashboardCardTopicNoView is the Next text of a topic card for a client that
// shows no MCP App view. It names no dashboard: a topic has no page of its own.
const dashboardCardTopicNoView = dashboardCardNoViewLead + " Call dashboard_card again at the next card point of this topic."

// dashboardCardTopic builds the card of the preplan topic in.Topic under root.
// It finds and reads the topic file with preplanReadTopicFile, the same as
// preplan_check, and writes nothing. A file with no Status line gives a card
// with the status unknown. It checks no T3 thread, because a topic file stores
// no thread id, and it reads no dashboard server record. showsView is true when
// the client can show the card view.
func dashboardCardTopic(root string, showsView bool, in DashboardCardIn) (DashboardCardTopicOut, error) {
	file, err := preplanReadTopicFile(dashboardCardToolName, root, in.Topic)
	if err != nil {
		return DashboardCardTopicOut{}, err
	}
	topic := strings.TrimSpace(in.Topic)
	status, startedAt := dashboardCardTopicHead(file.data)
	spans, openFence := preplanSectionSpans(file.data)
	snapshot, note := dashboardCardFinalWins(in)
	out := DashboardCardTopicOut{
		Summary:   telemetry.Redact(fmt.Sprintf("preplan topic %s is %s.", topic, status)),
		Kind:      dashboardCardKindPreplan,
		Topic:     topic, // not masked: the view calls the tool again with it
		TopicFile: file.name,
		Status:    status,
		Final:     in.Final,
		Snapshot:  snapshot,
		StartedAt: startedAt,
		PlanFile:  dashboardCardTopicPlanFile(file.data),
		Sections:  dashboardCardTopicSections(file.data, spans, openFence != "", status),
	}
	if openFence != "" {
		out.Summary += " " + preplanOpenFenceWarning(openFence)
	}

	// The counts come from the summary of the dashboard row, so the card and
	// the page agree. A part that the summary could not read stays absent.
	var row DashboardPreplan
	dashboardPreplanSummarize(&row, file.data)
	if !slices.Contains(row.Unread, dashboardPreplanUnreadProposals) {
		// Live counts the kept proposals too.
		out.Proposals = &DashboardCardProposals{Pass: row.Live - row.Kept, Kept: row.Kept, Dropped: row.Dropped}
	}
	if !slices.Contains(row.Unread, dashboardPreplanUnreadOpenQuestions) {
		out.OpenQuestions = &row.OpenQuestions
	}

	if body, found := dashboardPreplanSectionBody(file.data, spans, preplanWorkingNotesSection); found {
		out.WorkingNotes, out.WorkingNotesLeft = dashboardCardWorkingNotes(body)
	}

	if showsView {
		out.Next = telemetry.Redact(fmt.Sprintf("Card shows topic %s (%s). Continue the current step.", topic, status)) + note
		return out, nil
	}
	out.Next = dashboardCardTopicNoView + note
	out.Text = dashboardCardTopicText(out)
	return out, nil
}

// dashboardCardTopicHead returns the status and the start time of the topic
// file data. It reads only preplanHead, as preplan_check does. The status is a
// value of PreplanStatuses, or dashboardCardTopicUnknown. startedAt is RFC 3339
// UTC, or "" when the head has no valid Started line.
func dashboardCardTopicHead(data []byte) (status, startedAt string) {
	head := preplanHead(data)
	status = dashboardCardTopicUnknown
	if m := dashboardPreplanStatusRe.FindSubmatch(head); m != nil {
		if v := strings.TrimSpace(string(m[1])); slices.Contains(PreplanStatuses, v) {
			status = v
		}
	}
	if m := dashboardPreplanStartedRe.FindSubmatch(head); m != nil {
		if at, ok := dashboardParseTime(string(m[1])); ok {
			startedAt = dashboardFormatTime(at)
		}
	}
	return status, startedAt
}

// dashboardCardCut returns s when it has at most limit bytes. A longer s is cut
// before a byte that starts a rune and ends with dashboardCardCutMarker, so the
// result has at most limit bytes. A byte of invalid UTF-8 stays as it is in s.
func dashboardCardCut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := limit - len(dashboardCardCutMarker)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + dashboardCardCutMarker
}

// dashboardCardTopicPlanFile returns the path of the Plan line in the head of
// the topic file data: masked, then cut at preplanPlanFileMaxBytes. It returns
// "" when the head has no Plan line or the line holds no path.
func dashboardCardTopicPlanFile(data []byte) string {
	line := preplanPlanLineRe.Find(preplanHead(data))
	if line == nil {
		return ""
	}
	path := strings.TrimSpace(strings.TrimPrefix(string(line), preplanPlanPrefix))
	return dashboardCardCut(telemetry.Redact(path), preplanPlanFileMaxBytes)
}

// dashboardCardWorkingNotes reads the notes of the body of the Working notes
// section: one for each line that is not blank, in file order. It returns the
// first dashboardCardWorkingNotesMax notes and the count of the notes after
// them. A line with no tag of preplanWorkingNotesTags has the tag
// dashboardCardWorkingNoteUntagged and its whole text, because the card shows
// what the file holds. The text is masked, then cut at
// dashboardCardWorkingNoteMaxText bytes.
func dashboardCardWorkingNotes(body string) (notes []DashboardCardWorkingNote, left int) {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(notes) >= dashboardCardWorkingNotesMax {
			left++
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		note := DashboardCardWorkingNote{Tag: dashboardCardWorkingNoteUntagged, Text: rest}
		if tag, text, ok := preplanWorkingNoteSplit(rest); ok {
			note.Tag, note.Text = strings.TrimSuffix(tag, ":"), strings.TrimSpace(text)
		}
		note.Text = dashboardCardCut(telemetry.Redact(note.Text), dashboardCardWorkingNoteMaxText)
		notes = append(notes, note)
	}
	return notes, left
}

// dashboardCardTopicSections returns one row for each name of preplanSections.
// spans is preplanSectionSpans of data. hidden is true when a code fence is
// open at the end of data: a heading that is not found can then be inside the
// fence, so its section is not read. Only a topic in progress has a next
// section, the first empty one.
func dashboardCardTopicSections(data []byte, spans []preplanSpan, hidden bool, topicStatus string) []DashboardCardSection {
	empty := preplanEmptySectionsOf(data, spans)
	wantNext := topicStatus == preplanStatusInProgress // false after the next section is found
	out := make([]DashboardCardSection, 0, len(preplanSections))
	for _, name := range preplanSections {
		status := dashboardCardSectionEmpty
		switch {
		case hidden && preplanFindSpan(spans, name) < 0:
			status = dashboardCardSectionNotRead
		case !slices.Contains(empty, preplanHeadingPrefix+name):
			status = dashboardCardSectionFilled
		case wantNext:
			status, wantNext = dashboardCardSectionNext, false
		}
		out = append(out, DashboardCardSection{Name: name, Status: status})
	}
	return out
}

// dashboardCardTopicNameWidth is the width of the section name column in the
// text block: the longest name of preplanSections and two spaces.
var dashboardCardTopicNameWidth = func() int {
	longest := 0
	for _, name := range preplanSections {
		longest = max(longest, len(name))
	}
	return longest + 2
}()

// dashboardCardTopicNoteTagWidth is the width of the tag column of the
// WORKING NOTES block in the text block: the longest card tag, a tag of
// preplanWorkingNotesTags without its colon or dashboardCardWorkingNoteUntagged.
var dashboardCardTopicNoteTagWidth = func() int {
	longest := len(dashboardCardWorkingNoteUntagged)
	for _, tag := range preplanWorkingNotesTags {
		longest = max(longest, len(strings.TrimSuffix(tag, ":")))
	}
	return longest
}()

// dashboardCardTextNotRead stands for the proposal counts or the open question
// count that the card could not read.
const dashboardCardTextNotRead = "not read"

// dashboardCardTopicMarker returns the marker and the bar character of a
// section status: those of the matching step status, or [?] for a section that
// is not read.
func dashboardCardTopicMarker(status string) (marker string, bar byte) {
	switch status {
	case dashboardCardSectionFilled:
		return dashboardCardMarker(StepCompleted)
	case dashboardCardSectionNext:
		return dashboardCardMarker(StepInProgress)
	case dashboardCardSectionNotRead:
		return "[?]", '?'
	}
	return dashboardCardMarker(StepPending)
}

// dashboardCardTopicText renders out as the fixed-width text block for a
// client with no card. It has the layout of dashboardCardText, with sections
// in place of steps, and no Dashboard line.
func dashboardCardTopicText(out DashboardCardTopicOut) string {
	var l dashboardCardLines
	l.head(out.Kind, out.Status, out.Topic)
	l.field("Started", out.StartedAt)
	l.field("File", out.TopicFile)
	if out.PlanFile != "" {
		l.field("Plan", out.PlanFile)
	}
	l.add("")

	filled := 0
	bar := make([]byte, 0, len(out.Sections))
	for _, s := range out.Sections {
		if s.Status == dashboardCardSectionFilled {
			filled++
		}
		_, c := dashboardCardTopicMarker(s.Status)
		bar = append(bar, c)
	}
	l.progress("SECTIONS", filled, bar, "filled")
	for _, s := range out.Sections {
		marker, _ := dashboardCardTopicMarker(s.Status)
		l.add("%s%s %-*s %s", dashboardCardTextStepIndent, marker, dashboardCardTopicNameWidth, s.Name, s.Status)
	}
	l.add("")

	proposals, questions := dashboardCardTextNotRead, dashboardCardTextNotRead
	if p := out.Proposals; p != nil {
		proposals = fmt.Sprintf("pass %d, kept with warning %d, dropped %d", p.Pass, p.Kept, p.Dropped)
	}
	if n := out.OpenQuestions; n != nil {
		questions = "none"
		if *n > 0 {
			questions = fmt.Sprintf("%d", *n)
		}
	}
	l.add("PROPOSALS        %s", proposals)
	l.add("OPEN QUESTIONS   %s", questions)
	if total := len(out.WorkingNotes) + out.WorkingNotesLeft; total > 0 {
		l.add("WORKING NOTES    %d", total)
		for _, n := range out.WorkingNotes {
			l.add("  %-*s %s", dashboardCardTopicNoteTagWidth, n.Tag, n.Text)
		}
		if out.WorkingNotesLeft > 0 {
			l.add("  %s %d more", dashboardCardCutMarker, out.WorkingNotesLeft)
		}
	}
	return l.block()
}
