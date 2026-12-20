package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// ---------------------------------------------------------------------------
// dashboard_card tool: the card of a research file
// ---------------------------------------------------------------------------

// DashboardCardResearchOut is the output of the dashboard_card tool for a
// research file. It has no field of a run.
type DashboardCardResearchOut struct {
	Summary      string                      `json:"summary" jsonschema_description:"One line: the topic and its status. Then one sentence when Sub-questions lines are not table rows of 4 cells (the subQuestions counts leave them out), and one when two Sub-questions rows hold the same # cell (the counts hold both rows). When a code fence is open at the end of the research file, the last sentence is the warning about it."`
	Kind         string                      `json:"kind" jsonschema_description:"research."`
	Topic        string                      `json:"topic" jsonschema_description:"The topic of the input, without the spaces around it."`
	ResearchFile string                      `json:"researchFile" jsonschema_description:"File name of the newest research file of the topic, without its folder."`
	Status       string                      `json:"status" jsonschema_description:"Research status as the file stores it: in progress, polishing, complete, partial or paused, or unknown when the first 4096 bytes of the file hold no Status line. Masked for secrets, then cut at 500 characters."`
	Final        bool                        `json:"final" jsonschema_description:"Copy of the final input: true for the end card."`
	Snapshot     bool                        `json:"snapshot,omitempty" jsonschema_description:"true for a middle card that the view draws once and does not refresh. Absent unless true: absent when snapshot was not sent, and absent when final is true, because final wins."`
	StartedAt    string                      `json:"startedAt,omitempty" jsonschema_description:"The text of the Started line of the research file. Masked for secrets, then cut at 500 characters. Absent when the first 4096 bytes of the file hold no Started line."`
	SubQuestions DashboardCardResearchCounts `json:"subQuestions" jsonschema_description:"Counts of the Sub-questions rows by state: answered (a claim line in the Findings block of the row), gap (Gap lines only) and open."`
	Sources      int                         `json:"sources" jsonschema_description:"Count of the rows of the Sources table."`
	Validation   string                      `json:"validation,omitempty" jsonschema_description:"The text of the Validation line of the research file. Masked for secrets, then cut at 500 characters. Absent when the first 4096 bytes of the file hold no Validation line."`
	Resume       string                      `json:"resume,omitempty" jsonschema_description:"The command that resumes the research. Only for a paused file."`
	Next         string                      `json:"next" jsonschema_description:"What the caller does next."`
	Text         string                      `json:"text,omitempty" jsonschema_description:"Client with no card only: the research card as a fixed-width text block. Print it in the chat unchanged, in a code block."`
}

// DashboardCardResearchCounts holds the Sub-questions row counts of a research
// file.
type DashboardCardResearchCounts struct {
	Answered int `json:"answered" jsonschema_description:"Count of the rows with 1 or more claim lines in their Findings block."`
	Gap      int `json:"gap" jsonschema_description:"Count of the rows with Gap lines and no claim line."`
	Open     int `json:"open" jsonschema_description:"Count of the other rows."`
}

// dashboardCardKindResearch is the kind of a research card.
const dashboardCardKindResearch = "research"

// dashboardCardResearchUnknown is the status of a research file whose head
// holds no Status line.
const dashboardCardResearchUnknown = "unknown"

// dashboardCardResearchMaxText is researchMaxFileBytes as the tool description
// writes it.
const dashboardCardResearchMaxText = "8 MiB"

// dashboardCardResearchNoTopicSuggestion is the Suggestion of a card call that
// finds no research file.
const dashboardCardResearchNoTopicSuggestion = "Run /sdlc:research with this topic to create its file, or pass the topic of an existing file."

// dashboardCardResearchTopicSuggestion is the Suggestion of a research value
// that cannot name a file.
const dashboardCardResearchTopicSuggestion = "Send the topic of a research file: 1 to 50 characters with a letter or digit."

// dashboardCardResearchNoView is the Next text of a research card for a client
// that shows no MCP App view.
const dashboardCardResearchNoView = dashboardCardNoViewLead + " Call dashboard_card again at the next card point of this research run."

// dashboardCardResearchPaused is the status of a file that a resume opens.
const dashboardCardResearchPaused = "paused"

// The header line prefixes that the card copies.
const (
	dashboardCardResearchStartedPrefix    = "**Started:**"
	dashboardCardResearchValidationPrefix = "**Validation:**"
)

// dashboardCardResearchLstat is the Lstat seam of the research card. Tests
// replace it to force a failed test of the file.
var dashboardCardResearchLstat = os.Lstat

// dashboardCardResearchSourceIDRe matches the first cell of a Sources row.
var dashboardCardResearchSourceIDRe = regexp.MustCompile(`^S[0-9]+$`)

// dashboardCardResearch builds the card of the newest research file of
// in.Research under root. It reads the same file as the research context
// action, so a paused file shows the file that a resume opens. It writes
// nothing, creates no file, reads no dashboard server record and checks no T3
// thread. A file with no Status line gives a card with the status unknown.
// showsView is true when the client can show the card view.
func dashboardCardResearch(root string, showsView bool, in DashboardCardIn) (DashboardCardResearchOut, error) {
	topic := strings.TrimSpace(in.Research)
	name, data, err := dashboardCardResearchRead(root, topic)
	if err != nil {
		return DashboardCardResearchOut{}, err
	}
	// A duplicate # cell is the check action's business. The card shows what
	// was parsed and names it in the summary.
	doc, warnings, dupErr := researchParse(data)
	started, validation, sources := dashboardCardResearchScan(data)

	status := dashboardCardResearchUnknown
	if doc.Status != "" {
		status = items.MaskLine(doc.Status)
	}
	snapshot, note := dashboardCardFinalWins(in)
	out := DashboardCardResearchOut{
		Summary:      telemetry.Redact(fmt.Sprintf("research topic %s is %s.", topic, status)),
		Kind:         dashboardCardKindResearch,
		Topic:        topic, // not masked: the view calls the tool again with it
		ResearchFile: name,
		Status:       status,
		Final:        in.Final,
		Snapshot:     snapshot,
		StartedAt:    items.MaskLine(started),
		SubQuestions: dashboardCardResearchCounts(doc),
		Sources:      sources,
		Validation:   items.MaskLine(validation),
	}
	out.Summary += dashboardCardResearchRowWarnings(warnings, dupErr)
	if doc.OpenFence > 0 {
		out.Summary += " " + preplanOpenFenceWarning(dashboardCardResearchFenceRun(data, doc.OpenFence))
	}
	if doc.Status == dashboardCardResearchPaused {
		out.Resume = telemetry.Redact(fmt.Sprintf("/sdlc:research --topic %q", topic))
	}

	if showsView {
		out.Next = telemetry.Redact(fmt.Sprintf("Card shows research %s (%s). Continue the current step.", topic, status)) + note
		return out, nil
	}
	out.Next = dashboardCardResearchNoView + note
	out.Text = dashboardCardResearchText(out)
	return out, nil
}

// dashboardCardResearchRowPrefix starts each researchParse warning about a
// Sub-questions line that is not a table row of 4 cells.
const dashboardCardResearchRowPrefix = "Sub-questions line "

// dashboardCardResearchRowWarnings returns the summary sentences about the
// Sub-questions rows that the counts do not show as the file holds them: the
// lines that are not table rows of 4 cells (the first one and the count of the
// others) and a duplicate # cell (dupErr of researchParse). Each sentence
// starts with a space. It returns "" when there is nothing to say.
func dashboardCardResearchRowWarnings(warnings []string, dupErr error) string {
	var rows []string
	for _, w := range warnings {
		if strings.HasPrefix(w, dashboardCardResearchRowPrefix) {
			rows = append(rows, w)
		}
	}
	var out string
	switch len(rows) {
	case 0:
	case 1:
		out += " " + rows[0] + ": the counts leave it out."
	default:
		out += fmt.Sprintf(" %s, and %d more Sub-questions lines are not table rows of 4 cells: the counts leave them out.", rows[0], len(rows)-1)
	}
	if dupErr != nil {
		out += " " + dupErr.Error() + ": the counts hold both rows."
	}
	return out
}

// dashboardCardResearchCounts counts the Sub-questions rows of doc by the
// state that researchRowState gives.
func dashboardCardResearchCounts(doc ResearchDoc) DashboardCardResearchCounts {
	var c DashboardCardResearchCounts
	for _, row := range doc.Rows {
		switch researchRowState(doc, row.ID) {
		case "answered":
			c.Answered++
		case "gap":
			c.Gap++
		default:
			c.Open++
		}
	}
	return c
}

// dashboardCardResearchFenceRun returns the run of fence characters that opens
// the code fence at line (counted from 1) of data.
func dashboardCardResearchFenceRun(data []byte, line int) string {
	lines := strings.Split(string(data), "\n")
	if line < 1 || line > len(lines) {
		return "```"
	}
	ch, n, _, ok := researchIsFence(strings.TrimRight(lines[line-1], "\r"))
	if !ok {
		return "```"
	}
	return strings.Repeat(string(ch), n)
}

// dashboardCardResearchScan reads the text of the Started line and the
// Validation line, and counts the rows of the Sources table. A header line
// counts when it starts in the first researchStatusHeadBytes bytes. Lines in a
// code fence count for nothing. A value is the text after the prefix, trimmed.
func dashboardCardResearchScan(data []byte) (started, validation string, sources int) {
	var (
		section  string
		fenceCh  byte
		fenceN   int
		offset   int
		gotStart bool
		gotCheck bool
	)
	for _, raw := range strings.Split(string(data), "\n") {
		lineStart := offset
		offset += len(raw) + 1
		line := strings.TrimRight(raw, "\r")
		ch, n, rest, isFence := researchIsFence(line)
		if fenceCh != 0 {
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
			continue
		}
		if isFence {
			fenceCh, fenceN = ch, n
			continue
		}
		switch {
		case strings.HasPrefix(line, "# "):
			section = ""
			continue
		case strings.HasPrefix(line, "## "):
			section = strings.TrimSpace(line[3:])
			continue
		}
		t := strings.TrimSpace(line)
		switch {
		case lineStart < researchStatusHeadBytes && !gotStart && strings.HasPrefix(t, dashboardCardResearchStartedPrefix):
			started, gotStart = strings.TrimSpace(strings.TrimPrefix(t, dashboardCardResearchStartedPrefix)), true
		case lineStart < researchStatusHeadBytes && !gotCheck && strings.HasPrefix(t, dashboardCardResearchValidationPrefix):
			validation, gotCheck = strings.TrimSpace(strings.TrimPrefix(t, dashboardCardResearchValidationPrefix)), true
		case section == "Sources" && t != "":
			if cells, ok := researchSplitRow(t); ok && len(cells) > 0 && dashboardCardResearchSourceIDRe.MatchString(cells[0]) {
				sources++
			}
		}
	}
	return started, validation, sources
}

// dashboardCardResearchRead finds and reads the newest research file of topic
// under root. It returns the file name and its bytes. Errors, each message
// starts with dashboard_card:
//   - A topic that cannot name a file, no file, a file that went away, or a
//     path that is not a regular file (a folder is not a file name of the
//     lookup, a link is): DomainError.
//   - A file over researchMaxFileBytes: DataError.
//   - A folder or a file that cannot be listed, tested or read: InfraError.
//
// Two files for the topic are no error: the lookup order of researchFindFiles
// gives the newest, because a fresh research file adds a suffix on purpose.
func dashboardCardResearchRead(root, topic string) (name string, data []byte, err error) {
	const action = dashboardCardToolName
	slug, err := researchCheckTopic(action, topic)
	if err != nil {
		var de *mcpserver.DomainError
		if errors.As(err, &de) {
			return "", nil, &mcpserver.DomainError{Msg: de.Msg, Suggestion: dashboardCardResearchTopicSuggestion, Cause: de.Cause}
		}
		return "", nil, err
	}
	dir := filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
	names, err := researchFindFiles(dir, slug)
	if err != nil {
		return "", nil, researchInfra(action+": list", dir, err,
			fmt.Sprintf("Make %s a folder that you can read: remove or rename the file or link at that path, or give your user read permission%s", dir, dashboardCardCallAgain))
	}
	if len(names) == 0 {
		return "", nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("%s: no research file for topic %q in %s", action, topic, dir),
			Suggestion: dashboardCardResearchNoTopicSuggestion,
		}
	}
	name = names[0]
	file := filepath.Join(dir, name)
	info, err := dashboardCardResearchLstat(file)
	if err != nil {
		return "", nil, dashboardCardResearchIOError(action, file, "stat", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("%s: %s is not a regular file (mode %s)", action, file, info.Mode().Type()),
			Suggestion: fmt.Sprintf("Remove %s or replace it with a regular file%s", file, dashboardCardCallAgain),
		}
	}
	data, size, tooBig, err := researchReadLimited(file, researchMaxFileBytes)
	if err != nil {
		return "", nil, dashboardCardResearchIOError(action, file, "read", err)
	}
	if tooBig {
		return "", nil, &mcpserver.DataError{
			Msg: fmt.Sprintf("%s: %s is %d bytes, more than the %d bytes (%s) that %s reads",
				action, file, size, researchMaxFileBytes, dashboardCardResearchMaxText, action),
			Suggestion: "Start a fresh research file with the research skill" + dashboardCardCallAgain,
		}
	}
	return name, data, nil
}

// dashboardCardResearchIOError returns the error of a failed Lstat or read of a
// research file. A file that went away after the folder listing gives a
// DomainError. Any other failure gives an InfraError.
func dashboardCardResearchIOError(action, file, op string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("%s: %s: the file went away after the folder listing: %s", action, file, items.MaskLine(err.Error())),
			Suggestion: dashboardCardResearchNoTopicSuggestion,
			Cause:      err,
		}
	}
	suggestion := "Fix the cause that the message names" + dashboardCardCallAgain
	if errors.Is(err, fs.ErrPermission) {
		suggestion = "Give your user read permission on " + file + dashboardCardCallAgain
	}
	return researchInfra(fmt.Sprintf("%s: %s", action, op), file, err, suggestion)
}

// dashboardCardResearchLabelWidth is the width of the label column of the
// counts block of the text card.
const dashboardCardResearchLabelWidth = 17

// dashboardCardResearchText renders out as the fixed-width text block for a
// client with no card. It has the layout of dashboardCardTopicText, with the
// counts of a research file in place of the sections, and no Dashboard line.
func dashboardCardResearchText(out DashboardCardResearchOut) string {
	var l dashboardCardLines
	l.head(out.Kind, out.Status, out.Topic)
	l.field("Started", out.StartedAt)
	l.field("File", out.ResearchFile)
	if out.Resume != "" {
		l.field("Resume", out.Resume)
	}
	l.add("")
	c := out.SubQuestions
	validation := out.Validation
	if validation == "" {
		validation = dashboardCardTextNotRecorded
	}
	l.add("%-*s%s", dashboardCardResearchLabelWidth, "SUB-QUESTIONS", fmt.Sprintf("answered %d, gap %d, open %d", c.Answered, c.Gap, c.Open))
	l.add("%-*s%d", dashboardCardResearchLabelWidth, "SOURCES", out.Sources)
	l.add("%-*s%s", dashboardCardResearchLabelWidth, "VALIDATION", validation)
	return l.block()
}
