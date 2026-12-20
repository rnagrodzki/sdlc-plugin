package tools

import (
	_ "embed"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/pipeline"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// ---------------------------------------------------------------------------
// dashboard_card tool
// ---------------------------------------------------------------------------

// DashboardCardIn is the input for the dashboard_card tool. Exactly one of
// RunID, Topic and Research is set (dashboardCardSubject).
type DashboardCardIn struct {
	RunID    string `json:"runId,omitempty" jsonschema_description:"Plain text: the state file name of a ship, execute or plan run, without .json: ship-, execute- or plan-, then 1 to 200 characters of A-Z a-z 0-9 . _ -. Send exactly one of runId, topic, research: a blank value counts as not sent. Example: ship-feat-x-20261116T175538Z"`
	Topic    string `json:"topic,omitempty" jsonschema_description:"Plain text: the name of a preplan topic, one line, 1 to 50 characters, with at least one ASCII letter or digit. The topic file must exist. Send exactly one of runId, topic, research: a blank value counts as not sent. Example: login code"`
	Research string `json:"research,omitempty" jsonschema_description:"Plain text, the topic of a research file, one line, 1 to 50 characters, with at least one ASCII letter or digit. Send exactly one of runId, topic, research. A blank value counts as not sent. Example: vector databases"`
	Final    bool   `json:"final,omitempty" jsonschema_description:"Plain JSON bool. true for the end card of a run or a topic: the view does not refresh. A ship or execute run whose state still says running then shows as stopped, resumable, and such a plan run shows as not finished. Omitted: the start card, which refreshes while the run runs or the topic is in progress. Example: true"`
	Snapshot bool   `json:"snapshot,omitempty" jsonschema_description:"Plain JSON bool. true for a middle card: the view draws the run or the topic once and does not refresh. final wins when both are true. Omitted: a live card. Example: true"`
}

// DashboardCardStep is one step of the run that the card shows.
type DashboardCardStep struct {
	Name       string               `json:"name" jsonschema_description:"Step name: a ship step, wave <n> for an execute run, or setup, explore, draft, review or finalize for a plan run."`
	Status     string               `json:"status" jsonschema_description:"Step status as the run state stores it, for example pending, in_progress, completed, skipped or failed."`
	TasksDone  *int                 `json:"tasksDone,omitempty" jsonschema_description:"Count of the tasks of the wave with status completed. Only on a wave <n> step of an execute run."`
	TasksTotal *int                 `json:"tasksTotal,omitempty" jsonschema_description:"Count of all tasks of the wave. Only on a wave <n> step of an execute run."`
	Waves      []DashboardCardWave  `json:"waves,omitempty" jsonschema_description:"Waves of the execute run that the dashboard joins to the ship run. Only on the execute step of a ship run, and only when an execute run is joined."`
	DurationMs *int64               `json:"durationMs,omitempty" jsonschema_description:"Time of the step in milliseconds. Only on a completed step of a plan run whose time is known."`
	Rounds     []DashboardCardRound `json:"rounds,omitempty" jsonschema_description:"Review rounds in stored order, plus the round that runs now. Only on the review step of a plan run, and only when the run stores one round or more."`
}

// DashboardCardRound is one review round of a plan run.
type DashboardCardRound struct {
	Round  int    `json:"round" jsonschema_description:"Round number, from 1."`
	Status string `json:"status" jsonschema_description:"Approved or Issues Found as the run state stores it, or in_progress for the round that runs now."`
	Found  *int   `json:"found,omitempty" jsonschema_description:"Count of the blocking findings of the round. Absent while the round is in_progress."`
	Fixed  *int   `json:"fixed,omitempty" jsonschema_description:"Count of the findings that the round fixed. Absent while the round is in_progress."`
}

// DashboardCardFindings is the sum of the stored review rounds of a plan run.
type DashboardCardFindings struct {
	Found int `json:"found" jsonschema_description:"Sum of found over the stored review rounds."`
	Fixed int `json:"fixed" jsonschema_description:"Sum of fixed over the stored review rounds."`
}

// DashboardCardWave is one wave of the execute run joined to a ship run. It
// is a flat type, not a DashboardCardStep: a []DashboardCardStep field inside
// DashboardCardStep is a recursive type, and the schema inference of
// RegisterUI fails on a cycle.
type DashboardCardWave struct {
	Name       string `json:"name" jsonschema_description:"wave <n>: the same string as the name of the wave step in the card of the joined execute run. Example: wave 2"`
	Status     string `json:"status" jsonschema_description:"Wave status: the same value as the status of that wave step, for example pending, in_progress, completed or failed."`
	TasksDone  int    `json:"tasksDone" jsonschema_description:"Count of the tasks of the wave with status completed: the same value as tasksDone of that wave step."`
	TasksTotal int    `json:"tasksTotal" jsonschema_description:"Count of all tasks of the wave: the same value as tasksTotal of that wave step."`
}

// DashboardCardOut is the output of the dashboard_card tool for a run
// (DashboardCardTopicOut is the output for a preplan topic). A tool
// registered with RegisterUI also returns it as structuredContent.
type DashboardCardOut struct {
	Summary      string                    `json:"summary" jsonschema_description:"One line: the kind, run id, branch and status of the run. When an ended plan run stores no valid end time, the last sentence is the warning about it."`
	RunID        string                    `json:"runId" jsonschema_description:"The run id of the input."`
	Kind         string                    `json:"kind" jsonschema_description:"ship, execute or plan."`
	Branch       string                    `json:"branch" jsonschema_description:"Branch of the run."`
	Status       string                    `json:"status" jsonschema_description:"Run status: running, completed or failed as the run state stores it, or stopped for a plan run that the user stopped. The end card (final true) shows a running ship or execute run as stopped, resumable, and a running plan run as not finished; this field still says running."`
	Final        bool                      `json:"final" jsonschema_description:"Copy of the final input: true for the end card."`
	Snapshot     bool                      `json:"snapshot,omitempty" jsonschema_description:"true for a middle card that the view draws once and does not refresh. Absent unless true: absent when snapshot was not sent, and absent when final is true, because final wins."`
	T3ThreadID   string                    `json:"t3ThreadId,omitempty" jsonschema_description:"T3 Code thread id stored in the run state. Absent when the run has none."`
	StartedAt    string                    `json:"startedAt" jsonschema_description:"Start time of the run, RFC 3339."`
	CompletedAt  *string                   `json:"completedAt" jsonschema_description:"End time of a completed run, RFC 3339. null while the run has no end time, and when an ended plan run stores no valid one (see summary); the text renders it as (none)."`
	Steps        []DashboardCardStep       `json:"steps" jsonschema_description:"Steps of the run in order. Empty when the run has no step yet."`
	Issues       map[string]int            `json:"issues" jsonschema_description:"Count of the issues of the run for each severity. Empty when the run has no issue, and always empty for a plan run."`
	PlanFile     string                    `json:"planFile,omitempty" jsonschema_description:"Plan run only: the file name of the plan, without its folder, masked. A topic card gives the absolute path in its planFile. Absent when the run stores no plan file path."`
	Guardrails   *DashboardGuardrailCounts `json:"guardrails,omitempty" jsonschema_description:"Plan run only: the total, error and warning counts of the plan guardrails. Absent when the run stores no valid counts."`
	Findings     *DashboardCardFindings    `json:"findings,omitempty" jsonschema_description:"Plan run only: the sums of found and fixed over the stored review rounds. Absent when the run stores no round."`
	Next         string                    `json:"next" jsonschema_description:"What the caller does next."`
	Text         string                    `json:"text,omitempty" jsonschema_description:"Client with no card only: the run card as a fixed-width text block. Print it in the chat unchanged, in a code block. Its last line is Dashboard: <url>#<runId> when the dashboard runs, and Dashboard: link unavailable when the server record cannot be read; with no server it has no Dashboard line."`
	DashboardURL string                    `json:"dashboardUrl,omitempty" jsonschema_description:"Client with no card only, when the dashboard server runs: the link to the run block, <url>#<runId>."`
}

// dashboardCardMaxHTML is the size limit of dashboard_card.html. It is
// lower than mcpserver.MaxUIHTMLBytes, the limit of every view.
const dashboardCardMaxHTML = 64 << 10

// dashboardCardToolName is the registered name of the tool. The view calls
// the tool again by this name to refresh.
const dashboardCardToolName = "dashboard_card"

// dashboardCardViewURI is the ui:// address of the card view.
const dashboardCardViewURI = "ui://sdlc/dashboard-card"

// dashboardCardHTML is the card view: one self-contained HTML file, because
// an MCP Apps host such as T3 Code can block every asset and network call of
// a view.
//
//go:embed dashboard_card.html
var dashboardCardHTML string

// dashboardCardNetworkRe matches the view text that loads an asset or calls
// the network: a src attribute, an href to an http, https or
// protocol-relative address, a fetch call, or XMLHttpRequest.
var dashboardCardNetworkRe = regexp.MustCompile(`(?i)\bsrc\s*=|\bhref\s*=\s*["']?\s*(https?:|//)|\bfetch\s*\(|XMLHttpRequest`)

// dashboardCardDescription is the MCP description of dashboard_card.
const dashboardCardDescription = "Show one ship, execute or plan run, one preplan topic, or one research file, as an MCP App card (view ui://sdlc/dashboard-card) in a client that supports MCP Apps. A process in a T3 Code thread (T3CODE_THREAD_ID set) also counts as such a client, whatever capabilities the client announces. Other clients get the card as a text block. Requires: exactly one of runId, topic, research; a blank value counts as not sent. Optional: final (end card), snapshot (middle card, no refresh). Call it at the start and at the end of a preplan dialogue, a plan run or a standalone execute run, and of a top-level ship run also after the execute, review and pr steps. Writes nothing. A bearer token, JWT, cookie, cloud id or email address in a branch, a plan file name, a summary, a text card or an error is masked." +
	"\n\nFor a run: reads the run state files in <main-worktree>/.sdlc-v2/runs, the evidence folder of a plan run and the dashboard server record, and probes that server over loopback HTTP. Returns summary, runId, kind, branch, status, startedAt, completedAt, steps and issues. A plan run also gives planFile (the file name only, without its folder), guardrails and findings, durationMs on each finished step, and rounds on the review step. A client with no card also gets the dashboard link of the run when the dashboard runs. Errors for a run: DomainError for a bad runId, a missing run, or a run of another T3 thread. DataError when the run is not found and some run files could not be read, or, in a T3 Code thread, when the run stores a t3ThreadId that is not a string. InfraError when the runs folder cannot be listed. A dashboard server record that cannot be read is not an error: the text card says that the link is unavailable." +
	"\n\nFor a topic: reads the one topic file in <main-worktree>/.sdlc-v2/preplan, at most " + dashboardDeleteReadMaxText + ", and never creates one. Reads no server record and gives no dashboard link. Returns summary, kind (preplan), topic, topicFile, status (in progress, ready for plan, paused, planned or unknown), planFile (the absolute path from the Plan line, masked, then cut at 4096 bytes with a cut marker: not the file name that a run card gives), workingNotes (at most 20 notes; each text masked, then cut at 500 bytes with a cut marker) and workingNotesLeft, startedAt, sections (the name and the status of each one), proposals (pass, kept and dropped counts) and openQuestions. A file that plan_support preplan_check refuses for a missing Status and Started line still gives a card, with status unknown. Errors for a topic: DomainError for a bad name, no file, or a file that is not regular. DataError for two matching files or a file over " + dashboardDeleteReadMaxText + ". InfraError when the folder or the file cannot be read, or the folder holds too many names. A code fence that is open at the end of the topic file is not an error: the last sentence of summary is the warning, and the sections after the fence have the status not read." +
	"\n\nFor a research file: reads the newest research file of the topic in <main-worktree>/.sdlc-v2/research, at most " + dashboardCardResearchMaxText + ", and never creates one. A topic with more than one file gives the newest: a fresh run of the research skill adds a suffix on purpose. Reads no server record and gives no dashboard link. Returns summary, kind (research), topic, researchFile, status, startedAt, subQuestions (answered, gap and open counts), sources, validation and, for a paused file, resume. Errors for a research file: DomainError for a bad name, no file, or a file that is not regular. DataError for a file over " + dashboardCardResearchMaxText + ". InfraError when the folder or the file cannot be read. A code fence that is open at the end of the file is not an error: the last sentence of summary is the warning."

// dashboardCardCheckView returns an error when html is larger than
// dashboardCardMaxHTML or has text that dashboardCardNetworkRe matches.
func dashboardCardCheckView(html string) error {
	if len(html) > dashboardCardMaxHTML {
		return fmt.Errorf("dashboard_card view is %d bytes, above the limit of %d", len(html), dashboardCardMaxHTML)
	}
	if m := dashboardCardNetworkRe.FindString(html); m != "" {
		return fmt.Errorf("dashboard_card view loads an asset or calls the network: %q", m)
	}
	return nil
}

// dashboardCardCheckRunID returns a DomainError when runID is not the name of
// a ship, execute or plan run.
func dashboardCardCheckRunID(runID string) error {
	if runIDRe.MatchString(runID) {
		return nil
	}
	return &mcpserver.DomainError{
		Msg: fmt.Sprintf("runId %q is not a ship, execute or plan run name: ship-, execute- or plan-, then 1 to %d characters of A-Z a-z 0-9 . _ - (got %d characters after the prefix)",
			runID, t3.MaxRunSlugLen, runIDSlugLen(runID)),
		Suggestion: "Pass the state file name of a ship, execute or plan run without .json, for example plan-feat-x-20261212T091500Z.",
	}
}

// dashboardCardFind returns the run of root whose state.RunID is runID, and
// every state that the one state.List call read, so the caller can join runs
// without a second list. The error is an InfraError when the runs folder
// cannot be listed, a DataError when the run is missing and some run files
// could not be read, and a DomainError when the run is missing and every run
// file was read.
func dashboardCardFind(root, runID string) (*state.State, []*state.State, error) {
	runsDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	list, err := state.List(root)
	if err != nil {
		return nil, nil, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("cannot list runs: %s", err.Error()),
			Suggestion: fmt.Sprintf("Check that %s is a readable folder, then call again.", runsDir),
			Cause:      err,
		}
	}
	for _, st := range list.States {
		if state.RunID(st) == runID {
			return st, list.States, nil
		}
	}
	// state.List returns only a count of the unreadable files, not their
	// names or causes, so the error names the runs folder. When the run is
	// found, the unreadable files do not matter to the card and are ignored.
	if list.Skipped > 0 {
		return nil, nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("run %s not found — %d run files could not be read", runID, list.Skipped),
			Suggestion: fmt.Sprintf("Open the run files in %s and check their JSON. The dashboard skips the same files.", runsDir),
		}
	}
	return nil, nil, &mcpserver.DomainError{
		Msg:        fmt.Sprintf("run %s not found", runID),
		Suggestion: "Use the stateFile of ship_prepare or the filePath of execute_state init, without .json, or the runId of plan_prepare.",
	}
}

// The Next texts for a client that shows no MCP App view are built from these
// sentences. The skills match dashboardCardNoViewLead, the
// first sentence of each text, so every text starts with it.
const (
	dashboardCardNoViewLead   = "This client shows no card. Print the text field in the chat unchanged, in a code block."
	dashboardCardNoViewTail   = "Call dashboard_card again at the next card point of this run."
	dashboardCardNoViewEnsure = "No dashboard runs: call dashboard({action:\"ensure\", runId:\"%s\"}), then print its url with #%s."
	dashboardCardNoViewNoLink = "The dashboard server record could not be read: the text has no link."
)

// dashboardCardNoView is the Next text for a client that shows no MCP App
// view, when the dashboard server runs. A plan run also gets it when no server
// runs: the plan skill runs in plan mode and must not start a server.
const dashboardCardNoView = dashboardCardNoViewLead + " " + dashboardCardNoViewTail

// dashboardCardNoViewNoServer is the Next text for a client that shows no MCP
// App view, when no dashboard server runs and the run is a ship or execute
// run. Its two %s verbs are the run id.
const dashboardCardNoViewNoServer = dashboardCardNoViewLead + " " + dashboardCardNoViewEnsure + " " + dashboardCardNoViewTail

// dashboardCardNoViewUnknown is the Next text for a client that shows no MCP
// App view, when the dashboard server record cannot be read. It orders no
// ensure: a server can run while only its record read fails.
const dashboardCardNoViewUnknown = dashboardCardNoViewLead + " " + dashboardCardNoViewNoLink + " " + dashboardCardNoViewTail

// dashboardCardSnapshotIgnored is added to Next when the call sent both final
// and snapshot: final wins, and the caller learns that snapshot was dropped.
const dashboardCardSnapshotIgnored = " snapshot was ignored because final is true."

// dashboardCardFinalWins returns the snapshot value of the card and the note
// for Next: final wins over snapshot, and the note tells the caller that
// snapshot was dropped.
func dashboardCardFinalWins(in DashboardCardIn) (snapshot bool, note string) {
	if in.Snapshot && in.Final {
		return false, dashboardCardSnapshotIgnored
	}
	return in.Snapshot, ""
}

// dashboardCardStatusStopped is the status of a plan run that the user
// stopped, and the text label of the end card of a ship or execute run that
// still says running.
const dashboardCardStatusStopped = "stopped"

// dashboardCardTextNoLink is the last line of the text block when the
// dashboard server record cannot be read.
const dashboardCardTextNoLink = "Dashboard: link unavailable"

// dashboardCardServer is what the card knows about the dashboard server.
type dashboardCardServer int

const (
	// dashboardCardServerNone: no server runs (no record, or a record of a
	// server that does not answer).
	dashboardCardServerNone dashboardCardServer = iota
	// dashboardCardServerRunning: a server answers; the URL is set.
	dashboardCardServerRunning
	// dashboardCardServerUnknown: the server record cannot be read, so the
	// card cannot tell whether a server runs.
	dashboardCardServerUnknown
)

// dashboardCardServerStatus is the call to dashboard.Status. It is a
// package-level seam, like dashboardDefaultDeps, so tests never reach a real
// server.
var dashboardCardServerStatus = func() (dashboard.Result, error) {
	return dashboard.Status(dashboardDefaultDeps())
}

// dashboardCardServerURL returns the address of the running dashboard server
// and what the card knows about the server. A card error must never stop a
// run, so a failed read of the server record is not returned as an error:
// dashboard.Status returns a missing record as no error, so any error here is
// a record that exists and cannot be read, and the server state is unknown.
func dashboardCardServerURL() (string, dashboardCardServer) {
	res, err := dashboardCardServerStatus()
	if err != nil {
		return "", dashboardCardServerUnknown
	}
	return dashboardCardServerFrom(res)
}

// dashboardCardServerFrom maps a dashboard.Result with no error to the address
// of a running server.
func dashboardCardServerFrom(res dashboard.Result) (string, dashboardCardServer) {
	if !res.Running || res.URL == "" {
		return "", dashboardCardServerNone
	}
	return res.URL, dashboardCardServerRunning
}

// dashboardCardShowsView reports whether the client of the call can show the
// card view. A client that announces the MCP Apps extension
// (mcpserver.MCPAppsExtension) can. A process in a T3 Code thread (threadID
// non-empty) also counts as one: T3 Code renders the card (manual check of
// 2026-11-17), but which capabilities T3 Code announces in initialize is not
// verified. Without this fallback a T3 client that does not announce the
// extension would get the text block printed in the chat at every card
// point, in place of the card.
func dashboardCardShowsView(ctx mcpserver.Ctx, threadID string) bool {
	return ctx.SupportsMCPApps() || threadID != ""
}

// The values of dashboardCardSubject.
const (
	dashboardCardSubjectRun      = "run"
	dashboardCardSubjectTopic    = "topic"
	dashboardCardSubjectResearch = "research"
)

// dashboardCardSubject returns the subject that in asks for: run, topic or
// research. It returns a DomainError unless exactly one of runId, topic and
// research is set. A blank or whitespace value counts as not sent. The error
// of two or three fields names the fields, never their values.
func dashboardCardSubject(in DashboardCardIn) (string, error) {
	const suggestion = "Send runId for a ship, execute or plan run, topic for a preplan topic, or research for a research file."
	var sent []string
	subject := ""
	for _, f := range []struct{ name, value, subject string }{
		{"runId", in.RunID, dashboardCardSubjectRun},
		{"topic", in.Topic, dashboardCardSubjectTopic},
		{"research", in.Research, dashboardCardSubjectResearch},
	} {
		if strings.TrimSpace(f.value) != "" {
			sent = append(sent, f.name)
			subject = f.subject
		}
	}
	switch len(sent) {
	case 0:
		return "", &mcpserver.DomainError{Msg: "runId, topic or research is required", Suggestion: suggestion}
	case 1:
		return subject, nil
	}
	return "", &mcpserver.DomainError{
		Msg:        "use exactly one of runId, topic, research: " + strings.Join(sent, ", "),
		Suggestion: suggestion,
	}
}

// dashboardCardMaskError returns err with the secrets in its message and its
// Suggestion masked (telemetry.Redact): an error can hold the input of the
// caller or a path. The class and the cause of err stay.
func dashboardCardMaskError(err error) error {
	switch e := err.(type) {
	case *mcpserver.DomainError:
		return &mcpserver.DomainError{Msg: telemetry.Redact(e.Msg), Suggestion: telemetry.Redact(e.Suggestion), Cause: e.Cause}
	case *mcpserver.DataError:
		return &mcpserver.DataError{Msg: telemetry.Redact(e.Msg), Suggestion: telemetry.Redact(e.Suggestion), Cause: e.Cause}
	case *mcpserver.InfraError:
		return &mcpserver.InfraError{Msg: telemetry.Redact(e.Msg), Suggestion: telemetry.Redact(e.Suggestion), Cause: e.Cause}
	}
	return err
}

// dashboardCardCall checks the subject of in and returns the card of that
// subject: a DashboardCardOut for a run (dashboardCard), a
// DashboardCardTopicOut for a topic (dashboardCardTopic) or a
// DashboardCardResearchOut for a research file (dashboardCardResearch). threadID and
// showsView are the same as in dashboardCard. Secrets in an error are masked.
func dashboardCardCall(root, threadID string, showsView bool, in DashboardCardIn) (any, error) {
	subject, err := dashboardCardSubject(in)
	if err != nil {
		return nil, dashboardCardMaskError(err)
	}
	var out any
	switch subject {
	case dashboardCardSubjectTopic:
		out, err = dashboardCardTopic(root, showsView, in)
	case dashboardCardSubjectResearch:
		out, err = dashboardCardResearch(root, showsView, in)
	default:
		out, err = dashboardCard(root, threadID, showsView, in)
	}
	if err != nil {
		return nil, dashboardCardMaskError(err)
	}
	return out, nil
}

// dashboardCard builds the card of run in.RunID under root. threadID is the
// T3 Code thread id of this process, "" outside T3 Code. A run that stores
// another thread id is refused only when threadID is set. showsView is true
// when the client can show the card view; it selects the Next text.
func dashboardCard(root, threadID string, showsView bool, in DashboardCardIn) (DashboardCardOut, error) {
	if err := dashboardCardCheckRunID(in.RunID); err != nil {
		return DashboardCardOut{}, err
	}
	st, all, err := dashboardCardFind(root, in.RunID)
	if err != nil {
		return DashboardCardOut{}, err
	}
	// The prefix is ship, execute or plan (checked above), so ok is always
	// true.
	p, _, _ := dashboardStatePipeline(st, nil)
	if err := dashboardCardCheckThread(st, p, threadID, in.RunID); err != nil {
		return DashboardCardOut{}, err
	}
	snapshot, note := dashboardCardFinalWins(in)
	out := dashboardCardRunOut(p, in, snapshot)
	switch p.Kind {
	case dashboardRunKindPlan:
		dashboardCardPlan(&out, p, st)
	case dashboardRunKindShip:
		dashboardCardAttachWaves(&out, p, all)
	}
	if showsView {
		out.Next = fmt.Sprintf("Card shows run %s (%s). Continue the current step.", in.RunID, out.Status) + note
		return out, nil
	}
	dashboardCardAddText(&out, note)
	return out, nil
}

// dashboardCardCheckThread returns an error when the run st cannot show in the
// T3 Code thread threadID: a DataError when the run stores a thread id that is
// not a string, and a DomainError when it stores the id of another thread. p is
// the pipeline of st. Outside T3 Code (threadID "") every run passes.
func dashboardCardCheckThread(st *state.State, p DashboardPipeline, threadID, runID string) error {
	if threadID == "" {
		return nil
	}
	// A t3ThreadId that is not a string would read as "no thread" in p and skip
	// the guard below, so it is refused.
	if raw, ok := st.Data[t3.StateKey]; ok {
		if _, isString := raw.(string); !isString {
			return &mcpserver.DataError{
				Msg:        fmt.Sprintf("run %s has %s of type %T, expected string", runID, t3.StateKey, raw),
				Suggestion: fmt.Sprintf("Fix %s in %s: a thread id string, or remove the key. Continue the current step.", t3.StateKey, st.Path),
			}
		}
	}
	if p.T3ThreadID != "" && p.T3ThreadID != threadID {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("run %s belongs to another T3 thread", runID),
			Suggestion: "Pass the runId of a run of this thread: the stateFile of ship_prepare or the filePath of execute_state init, without .json, or the runId of plan_prepare. Continue the current step.",
		}
	}
	return nil
}

// dashboardCardRunOut returns the card fields that every run kind has, from
// the pipeline p of the run. Secrets in the branch are masked: the skills print
// the card in the chat.
func dashboardCardRunOut(p DashboardPipeline, in DashboardCardIn, snapshot bool) DashboardCardOut {
	// dashboardPlan gives a plan run the status failed only when the user
	// stopped it.
	status := p.Status
	if p.Kind == dashboardRunKindPlan && status == PipelineFailed {
		status = dashboardCardStatusStopped
	}
	branch := telemetry.Redact(p.Branch)
	out := DashboardCardOut{
		Summary:     fmt.Sprintf("%s run %s on branch %s is %s.", p.Kind, in.RunID, branch, status),
		RunID:       in.RunID,
		Kind:        p.Kind,
		Branch:      branch,
		Status:      status,
		Final:       in.Final,
		Snapshot:    snapshot,
		T3ThreadID:  p.T3ThreadID,
		StartedAt:   p.StartedAt,
		CompletedAt: p.CompletedAt,
		Steps:       dashboardCardSteps(p),
		Issues:      map[string]int{},
	}
	// A plan run has only stop issues. The status and completedAt show the same
	// information, so its issues stay empty.
	if p.Kind != dashboardRunKindPlan {
		for _, issue := range p.Issues {
			out.Issues[issue.Severity]++
		}
	}
	return out
}

// dashboardCardAttachWaves puts the waves of the execute run that joins the
// ship run p on the execute step of out (dashboardCardShipWaves). It adds no
// issue of the joined run to the card.
func dashboardCardAttachWaves(out *DashboardCardOut, p DashboardPipeline, all []*state.State) {
	waves := dashboardCardShipWaves(p, all)
	if waves == nil {
		return
	}
	for i := range out.Steps {
		if out.Steps[i].Name == dashboardShipStepExecute {
			out.Steps[i].Waves = waves
			return
		}
	}
}

// dashboardCardAddText gives out the text block, the Next text and, when the
// dashboard runs, the link to the run, for a client that shows no card. note
// ends the Next text.
func dashboardCardAddText(out *DashboardCardOut, note string) {
	url, server := dashboardCardServerURL()
	switch {
	case server == dashboardCardServerRunning:
		out.DashboardURL = url + "#" + out.RunID
		out.Next = dashboardCardNoView
	case server == dashboardCardServerUnknown:
		out.Next = dashboardCardNoViewUnknown
	case out.Kind == dashboardRunKindPlan:
		out.Next = dashboardCardNoView
	default:
		out.Next = fmt.Sprintf(dashboardCardNoViewNoServer, out.RunID, out.RunID)
	}
	out.Next += note
	out.Text = dashboardCardText(*out, server)
}

// dashboardCardNoEndTime ends the summary of a plan run that ended and stores
// no valid end time: completedAt is null, the same as for a run that still
// runs.
const dashboardCardNoEndTime = " The run ended, but its stored end time is not valid RFC 3339, so completedAt is null."

// dashboardCardPlan fills the fields of out that only a plan run has. p is the
// pipeline of the plan state st, so the card shows the same steps as the
// dashboard page. A value that the run does not store, or stores with a bad
// type, leaves its field absent. An ended run with no valid end time also adds
// dashboardCardNoEndTime to the summary.
func dashboardCardPlan(out *DashboardCardOut, p DashboardPipeline, st *state.State) {
	// dashboardPlan copies any stored string. The card shows only a timestamp.
	if out.CompletedAt != nil {
		if _, ok := planParseTime(*out.CompletedAt); !ok {
			out.CompletedAt = nil
		}
	}
	if out.CompletedAt == nil && out.Status != PipelineRunning {
		out.Summary += dashboardCardNoEndTime
	}
	// filepath.Base of an empty path is ".", so an absent path is left out.
	if path := dashboardStr(st.Data["planFilePath"]); path != "" {
		out.PlanFile = telemetry.Redact(filepath.Base(path))
	}
	durations := dashboardCardPlanDurations(st)
	for i, s := range p.Steps {
		if d, ok := durations[s.Name]; ok && s.Status == StepCompleted {
			ms := d.Milliseconds()
			out.Steps[i].DurationMs = &ms
		}
		if s.Detail == nil {
			continue
		}
		switch s.Name {
		case dashboardPlanStationSetup:
			out.Guardrails = s.Detail.Guardrails
		case dashboardPlanStationReview:
			out.Steps[i].Rounds, out.Findings = dashboardCardPlanRounds(p.Status, s)
		}
	}
}

// dashboardCardPlanDurations returns the time of each station of the plan run
// st, by station name: the sum of planStepSpan over the stepTimes entries of
// its checkpoints. A station is absent when it has no entry, when one of its
// entries is not valid, or when one span is unknown: a sum of the known spans
// would show a time that is too short. When the list is full, later
// checkpoints were not stored, so the station of the last entry is absent too.
func dashboardCardPlanDurations(st *state.State) map[string]time.Duration {
	integrity, ok := st.Data[state.PlanIntegrityKey].(map[string]any)
	if !ok {
		// With no run stamps, only the spans that need one are unknown.
		integrity = map[string]any{}
	}
	clock := newPlanClock(dashboardStr(integrity["skillInvoked"]), dashboardStr(integrity["done"]))
	parsed := parseStepTimes(st.Data[planStepTimesKey])

	sums := map[string]time.Duration{}
	unknown := map[string]bool{}
	for i, e := range parsed.entries {
		idx := dashboardPlanStationIndex(e.step)
		if idx < 0 {
			continue
		}
		name := dashboardPlanStations[idx].name
		d, ok := planStepSpan(parsed.entries, i, clock)
		if !ok || (parsed.stored >= maxStepTimesStored && i == len(parsed.entries)-1) {
			unknown[name] = true
			continue
		}
		sums[name] += d
	}
	// parseStepTimes skips an entry that is not valid. Its station is unknown
	// when the entry still names its checkpoint.
	for _, step := range parsed.badSteps {
		if idx := dashboardPlanStationIndex(step); idx >= 0 {
			unknown[dashboardPlanStations[idx].name] = true
		}
	}
	for name := range unknown {
		delete(sums, name)
	}
	return sums
}

// dashboardCardPlanRounds returns the round rows of the review step of a plan
// run and the sums of their counts. review.Detail holds one stored round or
// more. While the run and the review step run, the round after the last stored
// one runs too, unless the last one is approved or was the last allowed round.
// The running round has no counts.
func dashboardCardPlanRounds(runStatus string, review DashboardStep) ([]DashboardCardRound, *DashboardCardFindings) {
	stored := review.Detail.Rounds
	if len(stored) == 0 {
		return nil, nil
	}
	rounds := make([]DashboardCardRound, 0, len(stored)+1)
	sums := &DashboardCardFindings{}
	for _, r := range stored {
		found, fixed := r.Found, r.Fixed
		rounds = append(rounds, DashboardCardRound{Round: r.N, Status: r.Status, Found: &found, Fixed: &fixed})
		sums.Found += found
		sums.Fixed += fixed
	}
	last := stored[len(stored)-1]
	if runStatus == PipelineRunning && review.Status == StepInProgress &&
		last.Status != planStatusApproved && last.N < maxReviewRounds {
		rounds = append(rounds, DashboardCardRound{Round: last.N + 1, Status: StepInProgress})
	}
	return rounds, sums
}

// The layout of the text block. A field row is its label padded to
// dashboardCardTextLabelWidth, then its value. A step row is the step indent,
// the marker, a space, the name padded to dashboardCardTextNameWidth (a longer
// name is not cut), a space, then the columns (task count, status) separated by
// dashboardCardTextGap. A wave row of a ship run is the wave indent, the wave
// name, then the same columns, each after dashboardCardTextGap. A round row of a
// plan run has the wave indent, the round name, then its counts and status.
const (
	dashboardCardTextLabelWidth  = 11
	dashboardCardTextNameWidth   = 18
	dashboardCardTextHeaderWidth = 40 // the STEPS or SECTIONS header is padded to this width before its count
	dashboardCardTextStepIndent  = "  "
	dashboardCardTextWaveIndent  = "        "
	dashboardCardTextGap         = "  "
)

// dashboardCardTextNotRecorded stands for an empty branch or time.
const dashboardCardTextNotRecorded = "not recorded"

// dashboardCardTextNotFinished is the text label of the end card of a plan run
// that still says running: an error ended the run, not the user.
const dashboardCardTextNotFinished = "not finished"

// dashboardCardMarker returns the marker and the bar character of a step
// status.
func dashboardCardMarker(status string) (marker string, bar byte) {
	switch status {
	case StepCompleted:
		return "[x]", '#'
	case StepInProgress:
		return "[>]", '>'
	case StepSkipped:
		return "[-]", '#'
	case StepFailed:
		return "[!]", '!'
	}
	return "[ ]", '.'
}

// dashboardCardLines holds the lines of the fixed-width text block of a run or
// a topic.
type dashboardCardLines []string

// add adds one line.
func (l *dashboardCardLines) add(format string, args ...any) {
	*l = append(*l, fmt.Sprintf(format, args...))
}

// head adds the kind with its status label, then the name of the subject.
func (l *dashboardCardLines) head(kind, label, subject string) {
	l.add("%s  [%s]", strings.ToUpper(kind), label)
	l.add("%s", subject)
}

// field adds one field row. An empty value shows as not recorded.
func (l *dashboardCardLines) field(label, value string) {
	if value == "" {
		value = dashboardCardTextNotRecorded
	}
	l.add("%-*s%s", dashboardCardTextLabelWidth, label+":", value)
}

// progress adds the header of the rows with the count of the rows that are
// finished, then the bar. bar holds one character for each row, and unit names
// what a finished row is.
func (l *dashboardCardLines) progress(title string, finished int, bar []byte, unit string) {
	l.add("%-*s%d of %d %s", dashboardCardTextHeaderWidth, title, finished, len(bar), unit)
	l.add("[%s]", bar)
}

// block returns the lines as one text with no trailing newline. Secrets in it
// are masked: the skills print it in the chat.
func (l dashboardCardLines) block() string {
	return telemetry.Redact(strings.Join(l, "\n"))
}

// dashboardCardText renders out as the fixed-width text block for a client
// with no card. server is what the card knows about the dashboard server. The
// last line is the dashboard link of out.DashboardURL when the server runs, and
// dashboardCardTextNoLink when its record cannot be read. When no server runs,
// the block has no link line: the last line is the ISSUES line of a ship or
// execute run, whose Next orders the caller to start the server, or the
// FINDINGS line of a plan run, whose Next orders no start. A plan run has a
// Plan line, and GUARDRAILS and FINDINGS lines in place of the ISSUES line.
func dashboardCardText(out DashboardCardOut, server dashboardCardServer) string {
	isPlan := out.Kind == dashboardRunKindPlan
	completed := ""
	if out.CompletedAt != nil {
		completed = *out.CompletedAt
	}
	var l dashboardCardLines
	l.head(out.Kind, dashboardCardTextStatus(out), out.RunID)
	l.field("Branch", out.Branch)
	if isPlan {
		l.field("Plan", out.PlanFile)
	}
	l.field("Started", out.StartedAt)
	l.field("Completed", completed)
	l.add("")
	dashboardCardTextSteps(&l, out.Steps)
	l.add("")
	if isPlan {
		dashboardCardTextPlanTotals(&l, out)
	} else {
		l.add("ISSUES   %s", dashboardCardTextIssues(out.Issues))
	}
	switch server {
	case dashboardCardServerRunning:
		l.add("Dashboard: %s", out.DashboardURL)
	case dashboardCardServerUnknown:
		l.add("%s", dashboardCardTextNoLink)
	}
	return l.block()
}

// dashboardCardTextStatus returns the status label of the text block. The end
// card of a run that still says running shows stopped, or not finished for a
// plan run.
func dashboardCardTextStatus(out DashboardCardOut) string {
	if !out.Final || out.Status != PipelineRunning {
		return out.Status
	}
	if out.Kind == dashboardRunKindPlan {
		return dashboardCardTextNotFinished
	}
	return dashboardCardStatusStopped
}

// dashboardCardTextSteps adds the STEPS part: the count, the bar, and one row
// for each step with its wave rows and round rows.
func dashboardCardTextSteps(l *dashboardCardLines, steps []DashboardCardStep) {
	if len(steps) == 0 {
		l.add("STEPS")
		l.add("No steps yet.")
		return
	}
	done := 0
	bar := make([]byte, 0, len(steps))
	for _, s := range steps {
		if s.Status == StepCompleted || s.Status == StepSkipped {
			done++
		}
		_, c := dashboardCardMarker(s.Status)
		bar = append(bar, c)
	}
	l.progress("STEPS", done, bar, "done")
	const g = dashboardCardTextGap
	for _, s := range steps {
		marker, _ := dashboardCardMarker(s.Status)
		columns := s.Status
		switch {
		case s.TasksDone != nil && s.TasksTotal != nil:
			columns = fmt.Sprintf("%d/%d tasks%s%s", *s.TasksDone, *s.TasksTotal, g, s.Status)
		case s.DurationMs != nil:
			columns = pipeline.Humanize(time.Duration(*s.DurationMs)*time.Millisecond) + g + s.Status
		}
		// The name is padded, so one space ends it.
		l.add("%s%s %-*s %s", dashboardCardTextStepIndent, marker, dashboardCardTextNameWidth, s.Name, columns)
		for _, w := range s.Waves {
			l.add("%s%s%s%d/%d tasks%s%s", dashboardCardTextWaveIndent, w.Name, g, w.TasksDone, w.TasksTotal, g, w.Status)
		}
		for _, r := range s.Rounds {
			counts := ""
			if r.Found != nil && r.Fixed != nil {
				counts = fmt.Sprintf("%d found, %d fixed%s", *r.Found, *r.Fixed, g)
			}
			l.add("%sround %d%s%s%s", dashboardCardTextWaveIndent, r.Round, g, counts, r.Status)
		}
	}
}

// dashboardCardTextPlanTotals adds the GUARDRAILS and FINDINGS lines of a plan
// run.
func dashboardCardTextPlanTotals(l *dashboardCardLines, out DashboardCardOut) {
	guardrails, findings := dashboardCardTextNotRecorded, "none yet"
	if c := out.Guardrails; c != nil {
		guardrails = fmt.Sprintf("%d error, %d warning", c.Error, c.Warning)
	}
	if f := out.Findings; f != nil {
		findings = fmt.Sprintf("%d found, %d fixed", f.Found, f.Fixed)
	}
	l.add("GUARDRAILS  %s", guardrails)
	l.add("FINDINGS    %s", findings)
}

// dashboardCardTextIssues returns the count of each severity, sorted by
// severity name, or none.
func dashboardCardTextIssues(issues map[string]int) string {
	if len(issues) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(issues))
	for _, k := range slices.Sorted(maps.Keys(issues)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, issues[k]))
	}
	return strings.Join(parts, ", ")
}

// dashboardCardSteps returns the card steps of pipeline p. A step whose
// detail holds exactly one wave (a wave <n> step of an execute run) gets the
// task counters of that wave. Every other step, such as the queued step of an
// execute run or a ship step, gets no counters.
func dashboardCardSteps(p DashboardPipeline) []DashboardCardStep {
	out := make([]DashboardCardStep, 0, len(p.Steps))
	for _, s := range p.Steps {
		step := DashboardCardStep{Name: s.Name, Status: s.Status}
		if s.Detail != nil && s.Detail.Kind == dashboardKindWaves && len(s.Detail.Waves) == 1 {
			done, total := dashboardCardWaveCounts(s.Detail.Waves[0])
			step.TasksDone, step.TasksTotal = &done, &total
		}
		out = append(out, step)
	}
	return out
}

// dashboardCardWaveCounts returns the count of the tasks of w with status
// completed and the count of all tasks of w. A failed, skipped-dependency or
// pending task is not done, the same as the counter of the dashboard page.
func dashboardCardWaveCounts(w DashboardWave) (done, total int) {
	for _, t := range w.Tasks {
		if t.Status == StepCompleted {
			done++
		}
	}
	return done, len(w.Tasks)
}

// dashboardCardShipWaves returns the waves rows of the ship execute step: the
// wave steps of the execute run that dashboardJoinRuns joins to the ship run
// (pipeline p), the same join as the dashboard page. It returns nil when no
// execute run joins, and an empty list when the joined execute run has no
// wave step yet. all is the state list of the one state.List call of this
// card call. Only the execute runs of the same branch slug as the ship go to
// the join; the slug is state.SlugifyBranch of the pipeline branch, the rule
// of the join. When two ship runs of one branch overlap in time, the page can
// join the execute run to the other ship; the card does not see that ship.
func dashboardCardShipWaves(p DashboardPipeline, all []*state.State) []DashboardCardWave {
	slug := state.SlugifyBranch(p.Branch)
	if slug == "" {
		return nil
	}
	ps := []DashboardPipeline{p}
	execs := map[string]DashboardPipeline{}
	for _, st := range all {
		// dashboardStateBranch is the branch that dashboardStatePipeline
		// stores, so the card builds no pipeline of an unrelated run.
		if st.Prefix != dashboardRunKindExecute || state.SlugifyBranch(dashboardStateBranch(st)) != slug {
			continue
		}
		// The prefix is execute, so ok is always true.
		ep, _, _ := dashboardStatePipeline(st, nil)
		ps = append(ps, ep)
		execs[ep.ID] = ep
	}
	if len(execs) == 0 {
		return nil
	}
	// dashboardJoinRuns keeps the order of its input, so the ship stays at
	// index 0, and it adds the id of the joined execute run to the join
	// members of the ship.
	joined := dashboardJoinRuns(ps)
	for _, id := range joined[0].join.members {
		ep, ok := execs[id]
		if !ok {
			continue
		}
		waves := []DashboardCardWave{}
		for _, s := range dashboardCardSteps(ep) {
			if s.TasksDone == nil || s.TasksTotal == nil {
				continue // the queued step is not a wave
			}
			waves = append(waves, DashboardCardWave{Name: s.Name, Status: s.Status, TasksDone: *s.TasksDone, TasksTotal: *s.TasksTotal})
		}
		return waves
	}
	return nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterDashboardCardTools registers the dashboard_card tool and its MCP
// App view on the server. It panics when the embedded view fails
// dashboardCardCheckView.
func RegisterDashboardCardTools(s *mcpserver.Server) {
	if err := dashboardCardCheckView(dashboardCardHTML); err != nil {
		panic("tools: register dashboard_card: " + err.Error())
	}
	mcpserver.RegisterUI(s, dashboardCardToolName,
		dashboardCardDescription,
		mcpserver.Annotations{
			Title:       "Show a run or topic card",
			ReadOnly:    true,
			Destructive: false,
			Idempotent:  true,
			OpenWorld:   false, // the only HTTP call is the loopback health probe of the local dashboard server
		},
		mcpserver.UIResource{URI: dashboardCardViewURI, Name: "dashboard-card", HTML: dashboardCardHTML},
		// The output type is any: a run, a topic and a research file have three shapes, and each
		// result has only the fields of its own type.
		func(ctx mcpserver.Ctx, in DashboardCardIn) (any, error) {
			// Same root as the dashboard tool: the main worktree, so a
			// linked worktree reads the runs and topics of the main worktree.
			root, err := dashboardRoot()
			if err != nil {
				return nil, dashboardCardMaskError(err)
			}
			threadID := t3.ThreadID()
			return dashboardCardCall(root, threadID, dashboardCardShowsView(ctx, threadID), in)
		},
	)
}
