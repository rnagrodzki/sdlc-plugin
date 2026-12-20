package tools

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/branch"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// The research tool: the input check of every action, and the context and
// write actions. The note and merge actions are in research_notes.go, the
// check action in research_check.go. The research file store
// (research_store.go) owns the file names, the parser and the status line.

const (
	// researchSectionMaxBytes is the largest content of one write.
	researchSectionMaxBytes = 65536
	// researchCallerMaxRunes is the longest caller: "plan:" and a run id of up
	// to 200 runes.
	researchCallerMaxRunes = 210
	// researchEchoMaxRunes is the longest refused value in an error text, the
	// "…" of a cut included.
	researchEchoMaxRunes = 40
	// researchItemsMax is the most note items of one call.
	researchItemsMax = 200
	// researchItemSourcesMax is the most sources of one claim or conflict item.
	researchItemSourcesMax = 20
)

// The actions of the research tool.
const (
	researchActionContext = "context"
	researchActionWrite   = "write"
	researchActionNote    = "note"
	researchActionMerge   = "merge"
	researchActionCheck   = "check"
)

// researchActions are the actions of the research tool, in description order.
var researchActions = []string{researchActionContext, researchActionWrite, researchActionNote, researchActionMerge, researchActionCheck}

// researchWriteSections are the sections that the write action replaces.
var researchWriteSections = []string{"Question", "Sub-questions", "Answer", "Open questions"}

// researchMergeSections are the sections that only the merge action writes.
var researchMergeSections = []string{"Findings", "Sources", "Search log"}

// researchWriteStatuses are the statuses that the write action sets. The check
// action sets complete and partial.
var researchWriteStatuses = []string{"in progress", "polishing", "paused"}

// researchWorkerIDRe matches the worker id of a note: w1 to w99, or verifier.
var researchWorkerIDRe = regexp.MustCompile(`^(?:w[1-9][0-9]?|verifier)$`)

// The next texts of the research tool.
const (
	researchNextContext          = "Write the Question section, or follow the resume rules."
	researchNextQuestion         = "Question saved. Write the Sub-questions section."
	researchNextSubQuestions     = "Sub-questions saved. Continue with the approval step, or start the workers when the plan is approved."
	researchNextOpenQuestions    = "Open questions saved. Continue the current step."
	researchNextAnswer           = "Answer saved. Run the check action with final true."
	researchNextSectionUnchanged = "Section unchanged. Continue the current step."
	researchNextReopened         = "File reopened. Write the Question section with the Added question line."
	researchTopicSuggestion      = "Send a topic of 1 to 50 characters with a letter or digit."
	researchTopicLineSuggestion  = "Send the topic on one line: 1 to 50 characters with a letter or digit."
	researchNoFileSuggestion     = "Run the context action for the topic first."
	researchFreshSuggestion      = "Start a fresh file with context and fresh true."
	researchStatusLineSuggestion = "Add a **Status:** line near the top of the research file by hand, then try again."
	researchNoHandlerSuggestion  = "Send the action through the research tool handler (researchRun)."
)

// ResearchIn is the input of the research tool.
type ResearchIn struct {
	Action         string             `json:"action" jsonschema:"enum=context,enum=write,enum=note,enum=merge,enum=check" jsonschema_description:"Selects the operation: \"context\", \"write\", \"note\", \"merge\" or \"check\". A field sent to an action that does not take it returns DomainError and changes no file. Example: context"`
	Topic          string             `json:"topic" jsonschema_description:"Every action (required): plain-text topic name, one line, 1-50 characters after outer spaces are trimmed, with at least one ASCII letter or digit. The file name uses the slug of the topic (lowercased, each run of other characters made one hyphen): YYYY-MM-DD-<slug>.md, or YYYY-MM-DD-<slug>.<n>.md for a fresh file of the same date. Example: cache eviction"`
	Caller         string             `json:"caller,omitempty" jsonschema_description:"context only: who starts the research, written into the Caller line of a new file. One of user, preplan:<topic> or plan:<run id>, at most 210 runes, one line. Empty means user. Example: preplan:auth flow"`
	Fresh          bool               `json:"fresh,omitempty" jsonschema_description:"context only: true creates a new research file even when the topic has one; the new name adds a suffix (.2, .3, ...) on the same date and never replaces a file. false continues the newest file of the topic. Example: true"`
	Section        string             `json:"section,omitempty" jsonschema_description:"write only: the section whose whole body content replaces. One of Question, Sub-questions, Answer or Open questions. Findings, Sources and Search log are written only by the merge action. Example: Answer"`
	Content        *string            `json:"content,omitempty" jsonschema_description:"write only, required with section: the full new body of the section, not blank, at most 65536 bytes. No # or ## line outside a code fence, every code fence closed, and at most 12 table rows for Sub-questions. Example: The cache keeps 100 entries [S1]."`
	ResearchStatus string             `json:"researchStatus,omitempty" jsonschema_description:"write only: the new Status line of the file. One of in progress, polishing or paused. in progress on a complete or partial file reopens it. complete and partial are set only by the check action. Example: paused"`
	WorkerID       string             `json:"workerId,omitempty" jsonschema_description:"note only (required): the id of the worker that sends the items: w1 to w99, or verifier. Example: w1"`
	Items          []ResearchNoteItem `json:"items,omitempty" jsonschema_description:"note only (required): 1 to 200 note items of one worker. Example: [{\"kind\":\"claim\",\"q\":\"Q1\",\"text\":\"...\",\"sources\":[\"w1-s1\"]}]"`
	Final          bool               `json:"final,omitempty" jsonschema_description:"check only: true sets the file complete when every check passes, else partial. Example: true"`
}

// ResearchNoteItem is one item of a note call.
type ResearchNoteItem struct {
	Kind       string   `json:"kind" jsonschema:"enum=claim,enum=inference,enum=gap,enum=conflict,enum=source,enum=search,enum=quote-check" jsonschema_description:"The item kind: claim, inference, gap, conflict, source, search or quote-check. Example: claim"`
	Q          string   `json:"q,omitempty" jsonschema_description:"The sub-question id the item belongs to. Example: Q1"`
	Text       string   `json:"text,omitempty" jsonschema_description:"The text of a claim, inference, gap or conflict item. Masked, then cut to 1000 characters with \" [cut]\" added after a cut; never refused, and a cut gives a warning. Example: The cache keeps 100 entries."`
	Sources    []string `json:"sources,omitempty" jsonschema_description:"claim and conflict items: 1 to 20 source ids of the same worker, each once. Example: [\"w1-s1\"]"`
	Quote      string   `json:"quote,omitempty" jsonschema_description:"A short quote of the source that backs the claim. Masked, then cut to 300 characters with \" [cut]\" added after a cut; never refused, and a cut gives a warning. Example: keeps at most 100 entries"`
	ID         string   `json:"id,omitempty" jsonschema_description:"source items: the source id, <workerId>-s<n>. Example: w1-s1"`
	Title      string   `json:"title,omitempty" jsonschema_description:"source items: the title of the source. Masked, then cut to 200 characters with \" [cut]\" added after a cut; never refused, and a cut gives a warning. Example: Cache design notes"`
	Location   string   `json:"location,omitempty" jsonschema_description:"source items: a URL, or a repository path with a line. Masked, then cut to 500 characters with \" [cut]\" added after a cut; never refused, and a cut gives a warning. Example: internal/cache/lru.go:42"`
	SourceKind string   `json:"sourceKind,omitempty" jsonschema:"enum=primary,enum=secondary,enum=code,enum=doc,enum=internal" jsonschema_description:"source items: primary, secondary, code, doc or internal. Example: code"`
	Date       string   `json:"date,omitempty" jsonschema_description:"source items: YYYY-MM-DD or undated. Example: 2026-12-20"`
	Query      string   `json:"query,omitempty" jsonschema_description:"search items: the query or the tool call. Masked, then cut to 300 characters with \" [cut]\" added after a cut; never refused, and a cut gives a warning. Example: lru cache eviction"`
	Result     string   `json:"result,omitempty" jsonschema:"enum=useful,enum=empty,enum=weak,enum=found,enum=not-found,enum=unverified" jsonschema_description:"search items: useful, empty or weak. quote-check items: found, not-found or unverified. Example: useful"`
	Source     string   `json:"source,omitempty" jsonschema_description:"quote-check items: the source of the file, S<n>. Example: S1"`
}

// ResearchRowOut is the state of one Sub-questions row in the context output.
type ResearchRowOut struct {
	Q     string `json:"q" jsonschema_description:"The # cell of the row. Example: Q1"`
	State string `json:"state" jsonschema_description:"open, answered or gap. Example: answered"`
}

// ResearchOut is the output of the research tool. The pointer fields render
// (none), false or 0 for the action that sets them and stay out of the output
// of the other actions.
type ResearchOut struct {
	Summary            string            `json:"summary"`
	Next               string            `json:"next"`
	ResearchFile       string            `json:"researchFile,omitempty" jsonschema_description:"The absolute path of the research file that the call used."`
	ResearchCreated    *bool             `json:"researchCreated,omitempty" jsonschema_description:"context only: true when this call created the file."`
	ExistingFiles      *[]string         `json:"existingFiles,omitempty" jsonschema_description:"context only: every research file of the topic, newest first."`
	NotesDir           string            `json:"notesDir,omitempty" jsonschema_description:"context only: the notes folder of the research file."`
	UnmergedNotes      *int              `json:"unmergedNotes,omitempty" jsonschema_description:"context only: the notes lines that the merge action did not take in yet."`
	Today              string            `json:"today,omitempty" jsonschema_description:"context only: the UTC date, YYYY-MM-DD."`
	MaxParallelWorkers *int              `json:"maxParallelWorkers,omitempty" jsonschema_description:"context only: the most research workers that run at the same time."`
	ResearchStatus     string            `json:"researchStatus,omitempty" jsonschema_description:"context only: the Status line of the file."`
	Question           *[]string         `json:"question,omitempty" jsonschema_description:"context only: each Question and Added question line, masked and cut."`
	Depth              *string           `json:"depth,omitempty" jsonschema_description:"context only: the Depth line, empty for the older form."`
	Format             *string           `json:"format,omitempty" jsonschema_description:"context only: the Format line, empty for the older form."`
	Rows               *[]ResearchRowOut `json:"rows,omitempty" jsonschema_description:"context only: each Sub-questions row and its state."`
	Findings           *int              `json:"findings,omitempty" jsonschema_description:"context only: the count of claim lines in Findings."`
	Gaps               *int              `json:"gaps,omitempty" jsonschema_description:"context only: the count of rows with the state gap."`
	CheckRuns          *int              `json:"checkRuns,omitempty" jsonschema_description:"context only: the count of check runs in check.jsonl."`
	Written            *bool             `json:"written,omitempty" jsonschema_description:"write with section: false when the body is the same as the file holds."`
	Status             string            `json:"status,omitempty" jsonschema_description:"write with researchStatus: the status that the file holds now."`
	Warnings           []string          `json:"warnings,omitempty" jsonschema_description:"Set when the call read input it could not fully use, for example a parse warning of the research file or of a notes file. Each warning names the place and the effect. Left out when there is none."`
}

// researchDescription is the description of the research tool. Its numbers,
// paths and file names come from the constants that the code uses.
var researchDescription = fmt.Sprintf(`INTERNAL — called by the sdlc research skill only. Owns research files in
<main-worktree>/%[1]s/%[2]s/. Pass "action":
- context: Requires topic. Optional caller, fresh. Finds or creates the research file.
- write: Requires topic and section with content, or researchStatus. Replaces one section or the Status line.
- note: Requires topic, workerId, items. Appends masked, cut items to the notes file of the worker.
- merge: Requires topic. Builds Findings, Sources and Search log from all notes. It replaces each
  ### Q block that has notes lines: a hand edit in such a block is lost. Other blocks stay.
- check: Requires topic. Optional final. Runs the tool checks. It turns each claim whose file quote
  is not found into a Gap line, writes the Validation line and appends lines to %[4]s.
  final sets complete or partial.
No action is terminal: each output names the next step in next. write replaces the whole body of
one section. A topic with two or more files uses the newest one: a fresh file adds a suffix.
Files read and written: the research files of the topic (context lists them);
in <file stem>.notes/ the files <worker-id>.jsonl (note), %[3]s (merge),
%[4]s (check). Files read only: the local sdlc config files, for
maxParallelWorkers (context); the repository files that file quote locations
name, inside the active worktree (check). context also returns the state of an
existing file for a resume: researchStatus, question, depth, format, rows,
findings, gaps, checkRuns, unmergedNotes. check with final true and every check
passed deletes the notes folder. write researchStatus in progress reopens a
complete or partial file; the next note creates a new notes folder. note on a
complete or partial file is refused. note caps: more than %[5]d items, or a
notes file that would pass %[6]d bytes, is refused and writes nothing; text,
quote, title, location and query are cut to %[7]d, %[8]d, %[9]d, %[10]d and
%[11]d characters with %[12]q added, and each cut is a warning.
Errors: DomainError for bad input, a field sent to an action that does not take it, a missing file or a refused write;
DataError for a file over %[13]d MiB, a file with no Status line, a bad notes line or
more than %[14]d notes files; InfraError for a read, write, rename or delete
failure. Every error has a Suggestion. A refused value in an error text is
masked and cut to %[15]d characters. Warnings are in the warnings field.`,
	paths.DataDir, paths.ResearchSubdir, researchMergeFile, researchCheckFile,
	researchItemsMax, researchNotesFileMaxBytes, researchTextMaxRunes, researchQuoteMaxRunes,
	researchTitleMaxRunes, researchLocationMaxRunes, researchQueryMaxRunes, researchCutMarker,
	researchMaxFileBytes>>20, researchNotesFilesMax, researchEchoMaxRunes)

// RegisterResearchTools registers the research tool.
func RegisterResearchTools(s *mcpserver.Server) {
	mcpserver.Register(s, "research", researchDescription,
		mcpserver.Annotations{
			Title:      "Research file store",
			ReadOnly:   true,
			Idempotent: true,
			OpenWorld:  false,
		},
		func(_ mcpserver.Ctx, in ResearchIn) (any, error) {
			root, err := worktree.MainRoot()
			if err != nil {
				return nil, &mcpserver.InfraError{
					Msg:        "research: resolve main worktree: " + items.MaskLine(err.Error()),
					Suggestion: "Run the research skill from inside a git repository or one of its worktrees, then call research again.",
					Cause:      err,
				}
			}
			return researchRun(root, worktree.ActiveRoot, in)
		},
	)
}

// researchRun is the body of the research tool handler. The note, merge and
// check actions have their own output types (ResearchNoteOut,
// ResearchMergeOut, ResearchCheckOut), so it returns any; researchCore stays
// the typed path of context and write. activeRoot resolves the active
// worktree for the file quotes of the check action; the handler passes
// worktree.ActiveRoot.
func researchRun(mainRoot string, activeRoot func() (string, error), in ResearchIn) (any, error) {
	if err := researchInputError(in); err != nil {
		return nil, err
	}
	switch in.Action {
	case researchActionNote:
		return researchNote(mainRoot, in)
	case researchActionMerge:
		return researchMerge(mainRoot, in)
	case researchActionCheck:
		return researchCheck(mainRoot, activeRoot, in)
	}
	return researchCore(mainRoot, in)
}

// researchCore dispatches context and write. researchRun checks the input of
// every action and dispatches note, merge and check before it. mainRoot holds
// .sdlc-v2/research/.
func researchCore(mainRoot string, in ResearchIn) (ResearchOut, error) {
	switch in.Action {
	case researchActionContext:
		return researchContext(mainRoot, in)
	case researchActionWrite:
		return researchWrite(mainRoot, in)
	}
	return ResearchOut{}, &mcpserver.DomainError{
		Msg:        fmt.Sprintf("research: action %s has no handler", researchEcho(in.Action)),
		Suggestion: researchNoHandlerSuggestion,
	}
}

// researchEcho returns v for an error text: masked by items.MaskLine, then cut
// to researchEchoMaxRunes runes. The "…" of a cut is part of the limit.
func researchEcho(v string) string {
	v = items.MaskLine(v)
	if utf8.RuneCountInString(v) > researchEchoMaxRunes {
		v = telemetry.TruncateRunes(v, researchEchoMaxRunes-1)
	}
	return v
}

// researchShown is researchEcho, with "" for an empty value so the error text
// still names it.
func researchShown(v string) string {
	if v == "" {
		return `""`
	}
	return researchEcho(v)
}

// researchFieldRule names a field, the action that takes it, whether the call
// sent it, and the Suggestion of a refusal.
type researchFieldRule struct {
	field, takenBy string
	sent           bool
	suggestion     func(action string) string
}

// researchInputError checks the input of every action before any file is
// read: the action, the field and action pairs, the topic, and the fields of
// the action. The first refusal wins.
func researchInputError(in ResearchIn) error {
	if !slices.Contains(researchActions, in.Action) {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("research: action %s is not context, write, note, merge or check", researchShown(in.Action)),
			Suggestion: "Send one of context, write, note, merge or check.",
		}
	}
	fixed := func(s string) func(string) string { return func(string) string { return s } }
	rules := []researchFieldRule{
		{"caller", researchActionContext, in.Caller != "", func(a string) string { return "Remove caller, then call " + a + " again." }},
		{"fresh", researchActionContext, in.Fresh, fixed("Remove fresh. Send it with the context action.")},
		{"section", researchActionWrite, in.Section != "", fixed("Send the section with the write action.")},
		{"content", researchActionWrite, in.Content != nil, fixed("Send the content with the write action.")},
		{"researchStatus", researchActionWrite, in.ResearchStatus != "", fixed("Set the status with the write action.")},
		{"workerId", researchActionNote, in.WorkerID != "", fixed("Send workerId with the note action.")},
		{"items", researchActionNote, in.Items != nil, fixed("Send items with the note action.")},
		{"final", researchActionCheck, in.Final, fixed("Send final with the check action.")},
	}
	for _, r := range rules {
		if r.sent && in.Action != r.takenBy {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("%s: %s is taken only by %s", in.Action, r.field, r.takenBy),
				Suggestion: r.suggestion(in.Action),
			}
		}
	}
	if _, err := researchTopic(in.Action, in.Topic); err != nil {
		return err
	}
	switch in.Action {
	case researchActionContext:
		return researchCallerError(in.Caller)
	case researchActionWrite:
		return researchWriteInputError(in)
	case researchActionNote:
		return researchNoteInputError(in)
	}
	return nil
}

// researchTopic trims topic and returns its slug (researchCheckTopic). A bad
// topic is a DomainError whose message starts with action + ":".
func researchTopic(action, topic string) (string, error) {
	topic = strings.TrimSpace(topic)
	slug, err := researchCheckTopic(action, topic)
	if err == nil {
		return slug, nil
	}
	msg, suggestion := err.Error(), researchTopicSuggestion
	switch {
	case branch.Slug(topic) == "":
		msg = fmt.Sprintf("%s: topic %s has no ASCII letter or digit", action, researchShown(topic))
	case strings.ContainsAny(topic, "\r\n"):
		suggestion = researchTopicLineSuggestion
	}
	return "", &mcpserver.DomainError{Msg: msg, Suggestion: suggestion, Cause: err}
}

// researchCallerError checks the caller of a context call. Empty means user.
func researchCallerError(caller string) error {
	if caller == "" {
		return nil
	}
	if n := utf8.RuneCountInString(caller); n > researchCallerMaxRunes {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("context: caller has %d runes, limit %d", n, researchCallerMaxRunes),
			Suggestion: fmt.Sprintf("Send a caller of %d runes or fewer: user, preplan:<topic> or plan:<run id>.", researchCallerMaxRunes),
		}
	}
	rest, ok := caller, caller == "user"
	for _, prefix := range []string{"preplan:", "plan:"} {
		if r, cut := strings.CutPrefix(caller, prefix); cut {
			rest, ok = r, true
		}
	}
	if !ok || strings.TrimSpace(rest) == "" || strings.ContainsAny(caller, "\r\n") {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("context: caller %s is not user, preplan:<topic> or plan:<run id>", researchEcho(caller)),
			Suggestion: "Send caller user, or the form that the calling skill uses.",
		}
	}
	return nil
}

// researchWriteInputError checks the fields of a write call: the combination
// of section, content and researchStatus, their values, and the content rules.
func researchWriteInputError(in ResearchIn) error {
	switch {
	case in.Section != "" && in.Content == nil:
		return &mcpserver.DomainError{Msg: "write: content is required with section", Suggestion: "Send the full section body in content."}
	case in.Section == "" && in.Content != nil:
		return &mcpserver.DomainError{Msg: "write: section is required with content", Suggestion: "Name the section that content replaces."}
	case in.Section == "" && in.ResearchStatus == "":
		return &mcpserver.DomainError{Msg: "write: send section with content, or researchStatus", Suggestion: "Send section with content, or researchStatus."}
	}
	if in.Section != "" {
		switch {
		case slices.Contains(researchMergeSections, in.Section):
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("write: section %s is written only by the merge action", in.Section),
				Suggestion: "Send the items with the note action, then run the merge action.",
			}
		case !slices.Contains(researchWriteSections, in.Section):
			values := strings.Join(researchWriteSections, ", ")
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("write: section %s is not one of %s", researchEcho(in.Section), values),
				Suggestion: "Send one of " + values + ".",
			}
		}
	}
	if in.ResearchStatus != "" {
		switch {
		case in.ResearchStatus == "complete" || in.ResearchStatus == "partial":
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("write: status %s is set only by the check action", in.ResearchStatus),
				Suggestion: "Run the check action with final true.",
			}
		case !slices.Contains(researchWriteStatuses, in.ResearchStatus):
			values := strings.Join(researchWriteStatuses, ", ")
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("write: researchStatus %s is not one of %s", researchEcho(in.ResearchStatus), values),
				Suggestion: "Send one of " + values + ".",
			}
		}
	}
	if in.Content != nil {
		return researchContentError(in.Section, *in.Content)
	}
	return nil
}

// researchContentError checks the content of a write of section: not blank,
// at most researchSectionMaxBytes bytes, no # or ## line outside a fence, no
// fence open at the end, and at most researchMaxSubQuestions rows for
// Sub-questions. The fence rule is researchIsFence, the rule of researchParse.
func researchContentError(section, content string) error {
	if strings.TrimSpace(content) == "" {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("write: content of %s is blank. Send the full new body", section),
			Suggestion: "Send the full section body. The stored text stays as it is.",
		}
	}
	if n := len(content); n > researchSectionMaxBytes {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("write: content is %d bytes, limit %d", n, researchSectionMaxBytes),
			Suggestion: fmt.Sprintf("Shorten the section to %d bytes or less.", researchSectionMaxBytes),
		}
	}
	var (
		fenceCh   byte
		fenceN    int
		fenceLine int
		rows      int
	)
	for i, raw := range strings.Split(preplanWriteContent(content), "\n") {
		line := strings.TrimRight(raw, "\r")
		ch, n, rest, isFence := researchIsFence(line)
		if fenceCh != 0 {
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
			continue
		}
		if isFence {
			fenceCh, fenceN, fenceLine = ch, n, i+1
			continue
		}
		if researchIsTopHeading(line) {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("write: line %d starts a heading", i+1),
				Suggestion: "Use ### or deeper headings, or put the line in a code fence.",
			}
		}
		if cells, ok := researchSplitRow(line); ok && len(cells) > 0 && cells[0] != "#" && !researchAllSeparator(cells) {
			rows++
		}
	}
	if fenceCh != 0 {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("write: a code fence opens at line %d and does not close", fenceLine),
			Suggestion: "Close the fence, then send the body again.",
		}
	}
	if section == "Sub-questions" && rows > researchMaxSubQuestions {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("write: Sub-questions has %d rows, limit %d", rows, researchMaxSubQuestions),
			Suggestion: fmt.Sprintf("Merge sub-questions until %d rows or fewer stay.", researchMaxSubQuestions),
		}
	}
	return nil
}

// researchIsTopHeading reports whether line is a # or ## heading line.
func researchIsTopHeading(line string) bool {
	for _, h := range []string{"#", "##"} {
		if line == h || strings.HasPrefix(line, h+" ") || strings.HasPrefix(line, h+"\t") {
			return true
		}
	}
	return false
}

// researchNoteInputError checks the list fields of a note call: the worker id,
// the item count, and the source list of each item. The item table (kinds and
// text caps) is the note action's own check.
func researchNoteInputError(in ResearchIn) error {
	if !researchWorkerIDRe.MatchString(in.WorkerID) {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("note: worker id %s is not w1 to w99 or verifier", researchShown(in.WorkerID)),
			Suggestion: "Send w1 to w99 for a worker, or verifier for the verifier.",
		}
	}
	if n := len(in.Items); n < 1 || n > researchItemsMax {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("note: items holds %d items, limit 1 to %d", n, researchItemsMax),
			Suggestion: fmt.Sprintf("Send 1 to %d items in one call. Split a larger list into more calls.", researchItemsMax),
		}
	}
	for i, it := range in.Items {
		idx := i + 1
		if n := len(it.Sources); n > researchItemSourcesMax {
			return &mcpserver.DomainError{
				Msg:        fmt.Sprintf("note: item %d lists %d sources, limit %d", idx, n, researchItemSourcesMax),
				Suggestion: fmt.Sprintf("Keep the %d strongest sources of item %d.", researchItemSourcesMax, idx),
			}
		}
		seen := map[string]bool{}
		for _, s := range it.Sources {
			if seen[s] {
				return &mcpserver.DomainError{
					Msg:        fmt.Sprintf("note: item %d lists source %s twice", idx, researchEcho(s)),
					Suggestion: fmt.Sprintf("Remove the repeated source id from item %d.", idx),
				}
			}
			seen[s] = true
		}
	}
	return nil
}

// researchDir returns the research folder under mainRoot.
func researchDir(mainRoot string) string {
	return filepath.Join(mainRoot, paths.DataDir, paths.ResearchSubdir)
}

// researchRetrySuggestion is the Suggestion of a failed read or write of path.
func researchRetrySuggestion(path string) string {
	return fmt.Sprintf("Check the permissions of %s, then call the action again.", path)
}

// researchNotRegular is the DomainError of a research file path that is a
// folder, a link or another file that is not regular.
func researchNotRegular(action, path string, mode fs.FileMode) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("%s: %s is %s, not a regular file", action, path, preplanFileKind(mode)),
		Suggestion: fmt.Sprintf("Remove %s, then run the context action again.", path),
	}
}

// researchFolderMatch returns the path of a folder in dir whose name is the
// name of a research file of slug, or "" when there is none. researchFindFiles
// skips such a folder; the lookup reports it so no file is created over it.
func researchFolderMatch(dir, slug string) string {
	entries, err := researchReadDir(dir)
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(researchDatePattern + regexp.QuoteMeta(slug) + `(?:\.[0-9]+)?\.md$`)
	for _, e := range entries {
		if e.IsDir() && re.MatchString(e.Name()) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// researchList lists the research files of slug in dir, newest first. A
// failed list is an InfraError.
func researchList(dir, slug string) ([]string, error) {
	names, err := researchFindFiles(dir, slug)
	if err != nil {
		return nil, researchInfra("research folder", dir, err, researchRetrySuggestion(dir))
	}
	return names, nil
}

// researchReadChecked reads the research file at path: a regular file of at
// most researchMaxFileBytes bytes. A file that is gone is the DomainError of a
// missing file. A link, a folder or another file that is not regular is a
// DomainError. A larger file is a DataError. A failed Lstat or read is an
// InfraError with the cause masked.
func researchReadChecked(action, path string) ([]byte, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, researchNoFile(action, path)
	case err != nil:
		return nil, researchInfra("research file", path+": stat failed", err, researchRetrySuggestion(path))
	case !info.Mode().IsRegular():
		return nil, researchNotRegular(action, path, info.Mode())
	}
	data, size, tooBig, err := researchReadLimited(path, researchMaxFileBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, researchNoFile(action, path)
	case err != nil:
		return nil, researchInfra("research file", path+": read failed", err, researchRetrySuggestion(path))
	case tooBig:
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("%s: %s is %d bytes, limit %d", action, path, size, researchMaxFileBytes),
			Suggestion: researchFreshSuggestion,
		}
	}
	return data, nil
}

// researchNoFile is the DomainError of a topic, or a path, with no research
// file.
func researchNoFile(action, where string) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("%s: no research file at %s", action, where),
		Suggestion: researchNoFileSuggestion,
	}
}

// researchOpenNewest finds and reads the newest research file of topic. No
// file is a DomainError; a folder with the name of a research file is the
// DomainError of a path that is not regular.
func researchOpenNewest(action, mainRoot, topic string) (path string, data []byte, err error) {
	slug, err := researchTopic(action, topic)
	if err != nil {
		return "", nil, err
	}
	dir := researchDir(mainRoot)
	names, err := researchList(dir, slug)
	if err != nil {
		return "", nil, err
	}
	if len(names) == 0 {
		if folder := researchFolderMatch(dir, slug); folder != "" {
			return "", nil, researchNotRegular(action, folder, fs.ModeDir)
		}
		return "", nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("%s: no research file for topic %s in %s", action, researchEcho(strings.TrimSpace(topic)), dir),
			Suggestion: researchNoFileSuggestion,
		}
	}
	path = filepath.Join(dir, names[0])
	data, err = researchReadChecked(action, path)
	return path, data, err
}

// researchCreate creates a new research file of slug in dir with the
// skeleton. The create uses O_EXCL, so it never replaces a file.
func researchCreate(dir, slug, topic, caller string) (string, []byte, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, researchInfra("research folder", dir+": create failed", err, researchRetrySuggestion(dir))
	}
	now := researchNow()
	name, err := researchNewFileName(dir, slug, now)
	if err != nil {
		return "", nil, researchInfra("research folder", dir, err, researchRetrySuggestion(dir))
	}
	path := filepath.Join(dir, name)
	data := researchSkeleton(topic, items.MaskLine(caller), now)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if info, lerr := os.Lstat(path); lerr == nil && !info.Mode().IsRegular() {
			return "", nil, researchNotRegular(researchActionContext, path, info.Mode())
		}
		return "", nil, researchInfra("research file", path+": create failed", err, "Call the context action again. A new name is picked then.")
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(path)
		return "", nil, researchInfra("research file", path+": write failed", werr, researchRetrySuggestion(path))
	}
	return path, data, nil
}

// researchContext finds the newest research file of the topic, or creates one
// (no file, or fresh), and returns its state for a resume.
func researchContext(mainRoot string, in ResearchIn) (ResearchOut, error) {
	const action = researchActionContext
	topic := strings.TrimSpace(in.Topic)
	slug, err := researchTopic(action, topic)
	if err != nil {
		return ResearchOut{}, err
	}
	caller := in.Caller
	if caller == "" {
		caller = "user"
	}
	workers, err := resolveResearchMaxParallelWorkers(mainRoot)
	if err != nil {
		return ResearchOut{}, err
	}
	dir := researchDir(mainRoot)
	names, err := researchList(dir, slug)
	if err != nil {
		return ResearchOut{}, err
	}

	created := len(names) == 0 || in.Fresh
	var (
		path string
		data []byte
	)
	if created {
		if !in.Fresh {
			if folder := researchFolderMatch(dir, slug); folder != "" {
				return ResearchOut{}, researchNotRegular(action, folder, fs.ModeDir)
			}
		}
		if path, data, err = researchCreate(dir, slug, topic, caller); err != nil {
			return ResearchOut{}, err
		}
		if names, err = researchList(dir, slug); err != nil {
			return ResearchOut{}, err
		}
	} else {
		path = filepath.Join(dir, names[0])
		if data, err = researchReadChecked(action, path); err != nil {
			return ResearchOut{}, err
		}
	}

	doc, warnings, err := researchParse(data)
	if err != nil {
		return ResearchOut{}, err
	}
	notesDir := researchNotesDir(path)
	checkRuns, w, err := researchReadCheckRuns(notesDir)
	if err != nil {
		return ResearchOut{}, err
	}
	warnings = append(warnings, w...)
	unmerged, w, err := researchUnmergedNotes(notesDir)
	if err != nil {
		return ResearchOut{}, err
	}
	warnings = append(warnings, w...)

	questions := make([]string, len(doc.Questions))
	for i, q := range doc.Questions {
		questions[i] = items.MaskLine(q)
	}
	rows := make([]ResearchRowOut, len(doc.Rows))
	gaps := 0
	for i, r := range doc.Rows {
		state := researchRowState(doc, r.ID)
		rows[i] = ResearchRowOut{Q: r.ID, State: state}
		if state == "gap" {
			gaps++
		}
	}
	findings := 0
	for _, lines := range doc.Blocks {
		for _, l := range lines {
			if l.Kind == researchKindClaim {
				findings++
			}
		}
	}
	existing := make([]string, len(names))
	for i, n := range names {
		existing[i] = filepath.Join(dir, n)
	}
	status := doc.Status

	summary := fmt.Sprintf("Research file %s exists, status %s.", filepath.Base(path), researchShown(status))
	if created {
		summary = fmt.Sprintf("Created research file %s.", filepath.Base(path))
	}
	if others := len(existing) - 1; others > 0 {
		summary += fmt.Sprintf(" The topic has %d older research file(s); this call uses the newest.", others)
	}

	return ResearchOut{
		Summary:            summary,
		Next:               researchNextContext,
		ResearchFile:       path,
		ResearchCreated:    &created,
		ExistingFiles:      &existing,
		NotesDir:           notesDir,
		UnmergedNotes:      &unmerged,
		Today:              researchNow().UTC().Format("2006-01-02"),
		MaxParallelWorkers: &workers,
		ResearchStatus:     status,
		Question:           &questions,
		Depth:              &doc.Depth,
		Format:             &doc.Format,
		Rows:               &rows,
		Findings:           &findings,
		Gaps:               &gaps,
		CheckRuns:          &checkRuns,
		Warnings:           warnings,
	}, nil
}

// researchSpan is one "## " heading line outside a code fence: its name and
// the byte offsets of the heading line and of the body after it.
type researchSpan struct {
	name                 string
	lineStart, bodyStart int
	bodyEnd              int // start of the next "#" or "##" line outside a fence, or len(data)
}

// researchSectionSpans returns every "## " heading of data outside a code
// fence, in file order. The fence rule is researchIsFence, the rule of
// researchParse. A fence that never closes hides every heading after it, so
// the section that holds it runs to the end of data.
func researchSectionSpans(data []byte) []researchSpan {
	var (
		spans   []researchSpan
		fenceCh byte
		fenceN  int
	)
	for start := 0; start < len(data); {
		end := len(data)
		if i := bytes.IndexByte(data[start:], '\n'); i >= 0 {
			end = start + i + 1
		}
		line := strings.TrimRight(string(data[start:end]), "\r\n")
		ch, n, rest, isFence := researchIsFence(line)
		switch {
		case fenceCh != 0:
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
		case isFence:
			fenceCh, fenceN = ch, n
		case strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# "):
			if k := len(spans); k > 0 && spans[k-1].bodyEnd == len(data) {
				spans[k-1].bodyEnd = start
			}
			if strings.HasPrefix(line, "## ") {
				spans = append(spans, researchSpan{
					name:      strings.TrimRight(line[3:], " \t"),
					lineStart: start,
					bodyStart: end,
					bodyEnd:   len(data),
				})
			}
		}
		start = end
	}
	return spans
}

// researchReplaceStatus returns data with its Status line (researchStatusSpan)
// set to status, every other byte kept. found is false when data has no
// Status line. It is the in-memory form of researchSetStatus, so a write of a
// section and a status checks both before its one rename.
func researchReplaceStatus(data []byte, status string) (next []byte, found bool) {
	start, end, found := researchStatusSpan(data)
	if !found {
		return nil, false
	}
	replacement := researchStatusPrefix + status
	if bytes.HasSuffix(data[start:end], []byte("\r")) {
		replacement += "\r"
	}
	return slices.Concat(data[:start], []byte(replacement), data[end:]), true
}

// researchWrite replaces the body of one section and/or the Status line of the
// newest research file of the topic. Every check runs on the bytes in memory
// before the one write through researchWriteReplace; a refused call changes
// no byte.
func researchWrite(mainRoot string, in ResearchIn) (ResearchOut, error) {
	const action = researchActionWrite
	path, data, err := researchOpenNewest(action, mainRoot, in.Topic)
	if err != nil {
		return ResearchOut{}, err
	}
	old, _, _ := researchParse(data) // the old status; a duplicate row does not stop a write
	next := data
	notes := []string{fmt.Sprintf("Research file %s.", filepath.Base(path))}
	out := ResearchOut{ResearchFile: path}

	if in.Section != "" {
		spans := researchSectionSpans(next)
		i := slices.IndexFunc(spans, func(s researchSpan) bool { return s.name == in.Section })
		if i < 0 {
			return ResearchOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("write: section %s has no ## heading outside a code fence", in.Section),
				Suggestion: fmt.Sprintf("Add the ## %s heading by hand outside any code fence, then send the write again.", in.Section),
			}
		}
		s := spans[i]
		if old.OpenFence > 0 && s.bodyEnd == len(next) {
			notes = append(notes, fmt.Sprintf("The old body of ## %s held a code fence that never closed, so the write replaced the text up to the end of the file.", in.Section))
		}
		body := preplanBodyText(next[:s.bodyStart], preplanWriteContent(*in.Content), preplanFileEOL(next), s.bodyEnd < len(next))
		changed := !bytes.Equal(next[s.bodyStart:s.bodyEnd], []byte(body))
		if changed {
			next = slices.Concat(next[:s.bodyStart], []byte(body), next[s.bodyEnd:])
			notes = append(notes, fmt.Sprintf("Replaced the body of ## %s.", in.Section))
		} else {
			notes = append(notes, fmt.Sprintf("The body of ## %s is the same as the file holds.", in.Section))
		}
		out.Written = &changed
	} else {
		notes = append(notes, "No section sent: sections unchanged.")
	}

	reopened := false
	if in.ResearchStatus != "" {
		replaced, found := researchReplaceStatus(next, in.ResearchStatus)
		if !found {
			return ResearchOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("research file %s has no **Status:** line in its first %d bytes", path, researchStatusHeadBytes),
				Suggestion: researchStatusLineSuggestion,
			}
		}
		next = replaced
		reopened = in.ResearchStatus == "in progress" && (old.Status == "complete" || old.Status == "partial")
		switch {
		case reopened:
			notes = append(notes, fmt.Sprintf("File reopened: status %s, was %s. Every section is kept.", in.ResearchStatus, old.Status))
		case old.Status == in.ResearchStatus:
			notes = append(notes, fmt.Sprintf("Status is %s already.", in.ResearchStatus))
		default:
			notes = append(notes, fmt.Sprintf("Status set to %s, was %s.", in.ResearchStatus, researchShown(old.Status)))
		}
		out.Status = in.ResearchStatus
	} else {
		notes = append(notes, "No researchStatus sent: status unchanged.")
	}

	if !bytes.Equal(next, data) {
		if len(next) > researchMaxFileBytes {
			return ResearchOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("write: %s would be %d bytes, limit %d", path, len(next), researchMaxFileBytes),
				Suggestion: researchFreshSuggestion,
			}
		}
		if err := researchWriteReplace(path, next, researchRetrySuggestion(path)); err != nil {
			return ResearchOut{}, err
		}
	}
	if doc, _, _ := researchParse(next); doc.OpenFence > 0 {
		notes = append(notes, fmt.Sprintf("A code fence opens at line %d and does not close: each ## heading after it counts as absent.", doc.OpenFence))
	}
	out.Summary = strings.Join(notes, " ")
	out.Next = researchWriteNext(in, out.Written, reopened)
	return out, nil
}

// researchWriteNext returns the next text of a successful write: the section
// row when the call wrote a section, else the status row.
func researchWriteNext(in ResearchIn, written *bool, reopened bool) string {
	if in.Section != "" {
		if written != nil && !*written {
			return researchNextSectionUnchanged
		}
		switch in.Section {
		case "Question":
			return researchNextQuestion
		case "Sub-questions":
			return researchNextSubQuestions
		case "Open questions":
			return researchNextOpenQuestions
		}
		return researchNextAnswer
	}
	if reopened {
		return researchNextReopened
	}
	return fmt.Sprintf("Status set to %s. Continue the current step.", in.ResearchStatus)
}
