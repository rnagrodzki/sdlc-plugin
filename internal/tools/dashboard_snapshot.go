package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/attention"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

// Pipeline status values of a dashboard pipeline. Other dashboard code uses
// these constants, never new literals.
const (
	PipelineRunning   = "running"
	PipelineStalled   = "stalled"
	PipelineCompleted = "completed"
	PipelineFailed    = "failed"
)

// Run kinds of a dashboard pipeline: the state file prefix of a ship, execute
// or plan run (DashboardPipeline.Kind).
const (
	dashboardRunKindShip    = "ship"
	dashboardRunKindExecute = "execute"
	dashboardRunKindPlan    = "plan"
)

// Step status values of a dashboard step: the same set as steps[].status in
// plugins/sdlc/schemas/ship-state.schema.json. Second copy:
// internal/dashboard/web/static/view.js (stepGlyph). Tests check both
// against the schema.
const (
	StepPending    = "pending"
	StepInProgress = "in_progress"
	StepCompleted  = "completed"
	StepSkipped    = "skipped"
	StepFailed     = "failed"
)

const (
	// dashboardStallAfter is the age of updatedAt after which a running
	// pipeline shows as stalled.
	dashboardStallAfter = 30 * time.Minute
	// dashboardPipelineWindow is how long a completed or failed pipeline
	// stays on the dashboard after its updatedAt. The state sweep
	// (state.gc.ttlDays) is a separate rule.
	dashboardPipelineWindow = 4 * 24 * time.Hour
	// dashboardHistoryWindow is how far back the dashboard lists open waits.
	dashboardHistoryWindow = 24 * time.Hour
	// dashboardReviewPrefix starts the folder name of a review run under
	// runs/ledger/.
	dashboardReviewPrefix = "review-"
	// dashboardFilenameTimeLayout is the timestamp layout of a state file
	// name (<prefix>-<slug>-<ts>.json).
	dashboardFilenameTimeLayout = "20060102T150405Z"
	// dashboardReviewTimeLayout is the timestamp layout of a review run
	// folder name (review-<ts>).
	dashboardReviewTimeLayout = "2006-01-02T15-04-05Z"
)

// dashboardActivity is the per-repo activity collector that
// CollectDashboardSnapshot calls. It is a variable so tests can count calls.
var dashboardActivity = collectActivity

// DashboardSnapshot is the JSON body of GET /api/snapshot.
type DashboardSnapshot struct {
	GeneratedAt string          `json:"generatedAt"`
	Version     string          `json:"version"`
	Repos       []DashboardRepo `json:"repos"`
}

// DashboardRepo is one registered repo of a snapshot. Error is set when the
// repo could not be read; every list is then empty. Warnings holds one text
// for each part of the repo that could not be read while the rest is right;
// unlike Error it does not block the archive of a run.
type DashboardRepo struct {
	Root      string              `json:"root"`
	Name      string              `json:"name"`
	Error     string              `json:"error"`
	Warnings  []string            `json:"warnings"` // [] until filled, never null
	Preplans  []DashboardPreplan  `json:"preplans"` // [] until filled, never null
	Research  []DashboardResearch `json:"research"` // [] until filled, never null
	Pipelines []DashboardPipeline `json:"pipelines"`
	LoneWaits []DashboardWait     `json:"loneWaits"` // [] until filled, never null
	Sessions  []DashboardSession  `json:"sessions"`
	Learnings []DashboardLearning `json:"learnings"`
	Deferred  []DashboardDeferred `json:"deferred"`
	History   []DashboardRun      `json:"history"` // [] until filled, never null

	// err is the error that set Error, with its type and cause, for a caller
	// that checks it with errors.Is or errors.As. It is nil when Error is "".
	err error
	// sessionsErr is the first read error of the session evidence files. The
	// sessions then hold the lines that could be read.
	sessionsErr error
}

// errDashboardRepoNotFolder is the error of a repo root that exists but is
// not a folder.
var errDashboardRepoNotFolder = errors.New("repo path is not a folder")

// DashboardWait is one open wait that matches no shown pipeline.
type DashboardWait struct {
	Kind      string `json:"kind"` // "question" | "permission"
	SessionID string `json:"sessionId"`
	ToolUseID string `json:"toolUseId"` // "" for a permission wait
	Branch    string `json:"branch"`
	Header    string `json:"header"`
	Text      string `json:"text"`    // copied from the record: attention.Write redacts it and keeps at most 121 runes (120 plus "…")
	AskedAt   string `json:"askedAt"` // RFC3339 UTC
}

// DashboardPipeline is one ship, execute, plan, or review run.
type DashboardPipeline struct {
	ID          string              `json:"id"`
	Kind        string              `json:"kind"`
	Branch      string              `json:"branch"`
	Worktree    string              `json:"worktree"`
	Status      string              `json:"status"`
	StartedAt   string              `json:"startedAt"`
	UpdatedAt   string              `json:"updatedAt"`
	CompletedAt *string             `json:"completedAt"`
	Progress    DashboardProgress   `json:"progress"`
	Steps       []DashboardStep     `json:"steps"`
	Issues      []DashboardIssue    `json:"issues"`
	SessionID   string              `json:"sessionId"`             // "" when unknown
	T3ThreadID  string              `json:"t3ThreadId,omitempty"`  // absent outside T3 Code
	CommitWaves *bool               `json:"commitWaves,omitempty"` // execute and ship only; absent elsewhere
	Attention   *DashboardAttention `json:"attention,omitempty"`   // absent when no wait is open
	// IssueCount is the number of issues of the run. Only the page snapshot
	// (SlimDashboardSnapshot) sets it; absent when the run has no issue.
	IssueCount int `json:"issueCount,omitempty"`
	// DetailDeferred is true in the page snapshot on a completed or failed
	// run: this copy has no step detail and an empty issue list.
	DetailDeferred bool `json:"detailDeferred,omitempty"`
	// PlanStartedAt is the start of the plan run that came before a ship
	// run, RFC 3339. Ship only; absent when the plan time is unknown.
	PlanStartedAt string `json:"planStartedAt,omitempty"`
	// EndInstructions holds the instruction records that belong to no step:
	// the ship records of a ship run, and the records of a standalone execute
	// run. Absent when the run has none, or when its instructions key is
	// damaged.
	EndInstructions []DashboardInstruction `json:"endInstructions,omitempty"`
	// EndLabel names the group of EndInstructions: "end of run (ship)" or
	// "end of run (execute)". Absent when EndInstructions is absent.
	EndLabel string            `json:"endLabel,omitempty"`
	join     dashboardJoinInfo // not serialized; read by dashboardJoinRuns
}

// DashboardAttention is the open wait of a running pipeline: the run waits
// for a person to answer a question or grant a permission.
type DashboardAttention struct {
	Kind    string `json:"kind"`    // "question" | "permission"
	AskedAt string `json:"askedAt"` // RFC3339 UTC
	Header  string `json:"header"`  // question header, or "Permission"
	Text    string `json:"text"`    // max 120 runes, redacted
}

// DashboardProgress is the progress summary of a pipeline.
type DashboardProgress struct {
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Current string `json:"current"`
	Label   string `json:"label"`
}

// DashboardStep is one step of a pipeline. Status is one of the Step*
// constants.
type DashboardStep struct {
	Name        string               `json:"name"`
	Status      string               `json:"status"`
	StartedAt   string               `json:"startedAt,omitempty"`   // RFC 3339, copied when it parses
	CompletedAt string               `json:"completedAt,omitempty"` // absent while the step runs
	Detail      *DashboardStepDetail `json:"detail,omitempty"`
	// DetailKind is Detail.Kind. Only the page snapshot
	// (SlimDashboardSnapshot) sets it; absent when the step has no detail.
	DetailKind string `json:"detailKind,omitempty"`
	// Instructions holds the instruction records of this step. They have their
	// own field because Detail holds one kind only. Absent when the step has
	// none.
	Instructions []DashboardInstruction `json:"instructions,omitempty"`
}

// DashboardInstruction is one instruction record of a run. Status is one of
// pending, running, done, failed, or not run.
type DashboardInstruction struct {
	Key     string `json:"key"`
	Number  int    `json:"number"`
	Source  string `json:"source"`
	Text    string `json:"text"`
	Status  string `json:"status"`
	Outcome string `json:"outcome,omitempty"`
}

// DashboardIssue is one problem of a pipeline. Source is "step", "wave",
// "review", "state", "task", or "pipeline".
type DashboardIssue struct {
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Text     string `json:"text"`
	File     string `json:"file"`
	Line     string `json:"line"` // "" | "42" | "12-14"
	Ref      string `json:"ref"`  // step, wave, dimension, or task of the issue
}

// Kind values of a DashboardStepDetail: a closed set. Every detail literal
// sets Kind from one of these constants, never from a new literal.
const (
	dashboardKindWaves      = "waves"
	dashboardKindDimensions = "dimensions"
	dashboardKindExplorers  = "explorers"
	dashboardKindRounds     = "rounds"
	dashboardKindFindings   = "findings"
	dashboardKindGuardrails = "guardrails" // plan setup station
	dashboardKindResult     = "result"     // one result line of a ship step
	dashboardKindFixes      = "fixes"      // received-review station of a ship run
	dashboardKindHarden     = "harden"     // harden station of a ship run
)

// DashboardStepDetail is what a pipeline did inside one step. Kind tells
// which list is filled. Every slice field is [] when empty, never nil; the
// omitempty fields are absent, not null.
type DashboardStepDetail struct {
	Kind         string                    `json:"kind"` // a dashboardKind* value; never ""
	Waves        []DashboardWave           `json:"waves,omitempty"`
	Queued       []DashboardTask           `json:"queued,omitempty"` // planned, wave not started
	Dimensions   []DashboardDimension      `json:"dimensions,omitempty"`
	ReviewTotals *DashboardReviewTotals    `json:"reviewTotals,omitempty"`
	Explorers    []DashboardExplorer       `json:"explorers,omitempty"`
	Rounds       []DashboardRound          `json:"rounds,omitempty"`
	MaxRounds    int                       `json:"maxRounds,omitempty"`
	Findings     []DashboardReviewFinding  `json:"findings,omitempty"`    // kind findings: one dimension of a standalone review
	Guardrails   *DashboardGuardrailCounts `json:"guardrails,omitempty"`  // kind guardrails
	Result       string                    `json:"result,omitempty"`      // kind result
	RoundTotals  *DashboardRoundTotals     `json:"roundTotals,omitempty"` // kind rounds
	RepairLimit  bool                      `json:"repairLimit,omitempty"` // kind rounds
	Outcomes     []DashboardFindingOutcome `json:"outcomes,omitempty"`    // kind rounds
	ReviewPlan   *DashboardReviewPlan      `json:"reviewPlan,omitempty"`  // kind dimensions
	Fixes        []DashboardFix            `json:"fixes,omitempty"`       // kind fixes
	ReviewQueue  *DashboardReviewQueue     `json:"reviewQueue,omitempty"` // review step of a ship run
	Harden       *DashboardHarden          `json:"harden,omitempty"`      // kind harden
}

// DashboardReviewQueue is the review queue of a ship review step.
type DashboardReviewQueue struct {
	Threshold string              `json:"threshold"` // a dimensions.ValidSeverities value
	Rows      []DashboardQueueRow `json:"rows"`      // [] when empty, never null; max 200
	Unrouted  int                 `json:"unrouted"`  // findings that no step took yet
	Reason    string              `json:"reason"`    // "" | dashboardQueueReason* value
}

// DashboardQueueRow is one finding of the queue.
type DashboardQueueRow struct {
	Title     string `json:"title"` // dashboardPreview: redacted, max 120 runes
	Severity  string `json:"severity"`
	File      string `json:"file"`
	Line      string `json:"line"`      // "" when none
	Status    string `json:"status"`    // dashboardQueueStatus* value, or one of healingFixStatuses
	Origin    string `json:"origin"`    // local-review | pr-comment
	Dimension string `json:"dimension"` // "" when unknown
	Text      string `json:"text"`      // review rationale or deferred description, "" when unknown
}

// Queue row statuses and queue reasons. The page uses the same strings. The
// other row statuses are the fix statuses of healingFixStatuses: the queue
// copies them and adds no new string. dashboardQueueStatusDeferred, the
// status of a deferred finding that is not below the threshold, is also a
// member of healingFixStatuses. The fix origin of a row is one of
// healingOrigins; healingOriginLocal is the default.
const (
	dashboardQueueStatusOpen     = "open"
	dashboardQueueStatusBelow    = "below"
	dashboardQueueStatusDeferred = "deferred"
	dashboardQueueReasonNone     = "no-findings"
	dashboardQueueReasonAllBelow = "all-below-threshold"
)

// DashboardFix is one finding that received-review took. Line 0 means no
// line. DeferredID is the deferredId of the fixProgress row; it is not in the
// JSON and serves only to pair the row with a deferred finding in the review
// queue.
type DashboardFix struct {
	Title      string `json:"title"` // dashboardPreview: redacted, max 120 runes
	Severity   string `json:"severity"`
	File       string `json:"file"`
	Line       int    `json:"line,omitempty"`
	Status     string `json:"status"` // one of healingFixStatuses
	Origin     string `json:"origin"` // one of healingOrigins
	DeferredID string `json:"-"`
}

// DashboardGuardrailCounts is the guardrail count of a plan setup station.
type DashboardGuardrailCounts struct {
	Total   int `json:"total"`
	Error   int `json:"error"`
	Warning int `json:"warning"`
}

// DashboardRoundTotals is the total of the plan review rounds.
type DashboardRoundTotals struct {
	Iterations int  `json:"iterations"` // rounds recorded
	Violations int  `json:"violations"`
	Fixes      int  `json:"fixes"`
	Distinct   bool `json:"distinct"` // true: counted by finding ID; false: sum of per-round counts
}

// DashboardFindingOutcome is the choice of a person on one plan review
// finding.
type DashboardFindingOutcome struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Choice string `json:"choice"` // "accepted" | "rejected" | "stop"
	Reason string `json:"reason"`
}

// DashboardReviewPlan is the run plan of a ship review step: what the plan
// listed and how much of it ran.
type DashboardReviewPlan struct {
	WavesPlanned      int `json:"wavesPlanned"`
	WavesRun          int `json:"wavesRun"`
	DimensionsPlanned int `json:"dimensionsPlanned"`
	DimensionsRun     int `json:"dimensionsRun"`
	NeverStarted      int `json:"neverStarted"`
}

// DashboardReviewFinding is one finding of a review dimension.
type DashboardReviewFinding struct {
	Text     string `json:"text"`     // rationale
	Severity string `json:"severity"` // dashboardSeverity value
	File     string `json:"file"`
	Line     string `json:"line"`
}

// DashboardWave is one execute wave with its tasks.
type DashboardWave struct {
	Number       int             `json:"number"`
	Status       string          `json:"status"`
	CommittedSHA string          `json:"committedSha"` // "" = not committed
	Tasks        []DashboardTask `json:"tasks"`
}

// DashboardTask is one execute task.
type DashboardTask struct {
	ID     string `json:"id"`
	Name   string `json:"name"`   // "" -> page shows the id only
	Status string `json:"status"` // pending | in_progress | completed | failed
}

// DashboardDimension is one review dimension of a ship review step.
type DashboardDimension struct {
	Name         string                   `json:"name"`
	Status       string                   `json:"status"`
	Findings     int                      `json:"findings"`
	Worst        string                   `json:"worst"`            // highest severity, "" when none
	Wave         int                      `json:"wave,omitempty"`   // 1-based wave of the review plan; absent when the dimension is not planned
	Reason       string                   `json:"reason,omitempty"` // "stalled" | "missing" | "unstopped" when Status is skipped
	FindingItems []DashboardReviewFinding `json:"findingItems"`     // same rows as kind findings; [] when the dimension has no finding
}

// DashboardReviewTotals is the finding ledger of a ship review step.
type DashboardReviewTotals struct {
	Found       int `json:"found"`       // ShipReviewLedger.Total
	Fixed       int `json:"fixed"`       // ShipReviewLedger.Fixed
	Deferred    int `json:"deferred"`    // sum of ShipReviewLedger.DeferredByReason
	Unaccounted int `json:"unaccounted"` // ShipReviewLedger.Unaccounted
}

// DashboardExplorer is one plan explorer with its first findings.
type DashboardExplorer struct {
	Name     string             `json:"name"`
	Status   string             `json:"status"`
	Total    int                `json:"total"`
	Findings []DashboardFinding `json:"findings"` // first 5
}

// DashboardFinding is one plan explorer finding.
type DashboardFinding struct {
	Summary string `json:"summary"`
	Ref     string `json:"ref"`
}

// DashboardRound is one plan review round.
type DashboardRound struct {
	N      int             `json:"n"`
	Status string          `json:"status"` // planStatusApproved | planStatusIssuesFound
	Found  int             `json:"found"`
	Fixed  int             `json:"fixed"`
	Lenses []DashboardLens `json:"lenses"`
}

// DashboardLens is the verdict of one review lens in a plan review round.
type DashboardLens struct {
	Name    string `json:"name"`
	Verdict string `json:"verdict"`
}

// DashboardRun is one finished run of a repo's history.
type DashboardRun struct {
	Kind       string `json:"kind"`
	Branch     string `json:"branch"`
	Outcome    string `json:"outcome"` // success | failure | partial (history_record values) | done (plan_mark done)
	StartedAt  string `json:"startedAt"`
	EndedAt    string `json:"endedAt"`
	DurationMs int64  `json:"durationMs"`
	// PlanStartedAt (RFC 3339) and PlanDurationMs describe the plan run
	// that came before a ship run. Both are absent on a row without a
	// linked plan.
	PlanStartedAt  string `json:"planStartedAt,omitempty"`
	PlanDurationMs int64  `json:"planDurationMs,omitempty"`
	// PlanPaired is true when the History pairing pass gave this ship row the
	// plan time of a plan row of the same branch (it has no stored plan
	// fields). Absent otherwise. PlanEndedAt (RFC 3339) is the end of that
	// plan row; absent when no plan row was paired.
	PlanPaired  bool   `json:"planPaired,omitempty"`
	PlanEndedAt string `json:"planEndedAt,omitempty"`
	// TotalMs is the time from the plan start to EndedAt for a ship row with
	// a linked plan, else DurationMs. 0 means unknown.
	TotalMs int64 `json:"totalMs"`
}

// DashboardPreplan is one preplan topic file of a repo.
type DashboardPreplan struct {
	// Slug is the file name without .md, so a dated file gives
	// YYYY-MM-DD-<slug>. It is not the bare slug of plan_support
	// (preplanSlug), which has no date.
	Slug      string `json:"slug"`
	Topic     string `json:"topic"`     // from "# Preplan: <topic>", else the slug
	Status    string `json:"status"`    // raw "**Status:**" value, "" when absent
	Path      string `json:"path"`      // repo-relative: .sdlc-v2/preplan/<slug>.md
	UpdatedAt string `json:"updatedAt"` // file mtime, RFC 3339 UTC
	// DurationMs is the file change time minus the time on the
	// "**Started:**" line, in milliseconds. 0 means unknown, as in DashboardRun.
	DurationMs int64 `json:"durationMs"`

	// The summary fields below come from the whole topic file, read up to
	// dashboardPreplanSummaryMax bytes (dashboardPreplanSummaries); a larger
	// topic file leaves every summary field unread and the row stays. A topic
	// file that went away after the head read has no row. A field
	// shows a value only when its section passes the format checker
	// (preplan_format.go); otherwise the field keeps its zero value and
	// Unread names it. An absent section is not unread, but a section whose
	// heading is not found while a code fence is open at the end of the file
	// can be hidden in that fence, so Unread names it.
	Goal          string `json:"goal"`          // first Goal sentence, redacted, cut to dashboardPreviewTextMax runes; "" when empty
	Live          int    `json:"live"`          // live ## Decisions rows (neither Dropped: nor Moved:)
	Kept          int    `json:"kept"`          // live rows whose Reason holds "Kept with warning:"
	Dropped       int    `json:"dropped"`       // rows that start with "Dropped:"
	LastCheckAt   string `json:"lastCheckAt"`   // RFC 3339 UTC time of the "Last check:" text; "" when unread or never checked
	OpenQuestions int    `json:"openQuestions"` // bullets of ## Open questions; 0 when the section is absent or unread
	// Gaps names the skeleton sections that are absent or empty, without
	// "## " (preplanEmptySections, the emptySections list of preplan_check).
	// It encodes as [], never null.
	Gaps        []string `json:"gaps"`
	SmallestCut string   `json:"smallestCut"` // "set" or "not set"
	// Unread holds one name for each part of the topic file whose summary
	// is not shown: goal, proposals (live, kept, dropped), smallestCut,
	// lastCheck (lastCheckAt), openQuestions and gaps. A part is unread when
	// its section failed the checker, its heading can be hidden in a code
	// fence that is open at the end of the file, or the file was not read.
	// lastCheck is also unread when the **Guardrail check:** line in the
	// first dashboardPreplanHeadMax bytes has no valid "Last check:" time, or
	// when the file holds the legacy ## Guardrail check section. A topic file
	// with no check line in that head and no legacy section was never
	// checked: lastCheck is not unread and LastCheckAt is "". The names come
	// in the order of dashboardPreplanUnreadAll. It encodes as [], never
	// null.
	Unread []string `json:"unread"`
}

// dashboardJoinInfo carries join keys between collectors. Never serialized.
type dashboardJoinInfo struct {
	execDetail  *DashboardStepDetail    // full execute detail for the ship execute step
	shipRunID   string                  // review run.meta shipRunId
	startedAt   time.Time               // run start, for the join window
	stepWindows map[string][2]time.Time // ship step name -> [startedAt, completedAt]
	reviewDims  []DashboardDimension    // review rows for the ship review step
	reviewPlan  *DashboardReviewPlan    // review plan totals; nil when run.meta plans no dimension
	members     []string                // nested execute state id and nested review ledger name (review-<ts>), filled by the join
}

// DashboardSession is one Claude Code session seen in the evidence files of
// a repo. Timeline holds only the newest dashboardSessionTimelineMax events.
// CommandGroups counts every command of the session. In Go, CommandGroups is
// [] when the session has no command, never nil. In JSON, omitempty drops an
// empty list, so a session with no command has no commandGroups key. The page
// snapshot drops both lists. GET /api/session-detail returns them, with [] for
// an empty list.
type DashboardSession struct {
	ID        string `json:"id"`
	Active    bool   `json:"active"`
	Branch    string `json:"branch"`
	FirstSeen string `json:"firstSeen"`
	LastSeen  string `json:"lastSeen"`
	Counts    struct {
		Prompts  int `json:"prompts"`
		Commands int `json:"commands"`
		MCPCalls int `json:"mcpCalls"`
	} `json:"counts"`
	Timeline      []DashboardEvent        `json:"timeline,omitempty"`
	CommandGroups []DashboardCommandGroup `json:"commandGroups,omitempty"`
}

// DashboardEvent is one timeline entry of a session. Kind is "prompt",
// "command", or "mcp".
type DashboardEvent struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// DashboardCommandGroup is the share of a session's commands that run the
// same program. Label is the program, "a + b + c" for a command that runs
// three or more programs, or "(other)" for a command with no program.
// Programs lists the programs the label names, and is [] for "(other)".
// Share is Count divided by all commands of the session, rounded to 2
// decimals. Majority marks the largest group. LastAt is the time of the
// newest command of the group.
type DashboardCommandGroup struct {
	Label    string   `json:"label"`
	Programs []string `json:"programs"`
	Count    int      `json:"count"`
	Share    float64  `json:"share"`
	Majority bool     `json:"majority"`
	LastAt   string   `json:"lastAt"`
}

// DashboardLearning is one learnings entry of a repo. Repeats counts the
// later entries that repeat this one, and RepeatIDs lists their ids. RepeatIDs
// is [] when empty, never null. InGit is true when git holds the item file.
type DashboardLearning struct {
	ID        string   `json:"id"`
	Created   string   `json:"created"`
	Date      string   `json:"date"`
	Heading   string   `json:"heading"`
	RunID     string   `json:"runId"`
	Branch    string   `json:"branch"`
	Repeats   int      `json:"repeats"`
	RepeatIDs []string `json:"repeatIds"`
	InGit     bool     `json:"inGit"`
}

// DashboardDeferred is one open deferred item of a repo. Priority is
// "high", "medium", or "low". Created, Source, Severity, File, Line and
// Reason mirror history.DeferredIssue. None of them has omitempty: a value
// the record does not hold serializes as "" or 0, never null or a missing key.
// Repeats counts the later items that repeat this one, and RepeatIDs lists
// their ids. RepeatIDs is [] when empty, never null. InGit is true when git
// holds the item file.
type DashboardDeferred struct {
	ID          string   `json:"id"`
	Priority    string   `json:"priority"`
	Description string   `json:"description"`
	Created     string   `json:"created"`
	Source      string   `json:"source"`
	Severity    string   `json:"severity"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Reason      string   `json:"reason"`
	Repeats     int      `json:"repeats"`
	RepeatIDs   []string `json:"repeatIds"`
	InGit       bool     `json:"inGit"`
}

// CollectDashboardSnapshot reads the pipeline state of every repo in roots
// and returns the dashboard snapshot. Roots that name the same repo (a
// linked worktree's runs/ folder is a symlink to the main worktree's) give
// one repo entry under the main root. now decides the stalled, pipeline
// window and 24 h wait rules; version is copied into the
// snapshot.
//
// The large append-only source files of a repo (evidence lines, runs.jsonl,
// and the item files) are parsed again only when their names, sizes or
// modification times change. After the collect, the parse cache drops the
// data of each repo that is not in roots.
func CollectDashboardSnapshot(roots []string, now time.Time, version string) DashboardSnapshot {
	snap := DashboardSnapshot{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Version:     version,
		Repos:       []DashboardRepo{},
	}
	repoRoots := dashboardRepoRoots(roots)
	for _, root := range repoRoots {
		snap.Repos = append(snap.Repos, collectDashboardRepo(root, now))
	}
	pruneDashboardParseCache(repoRoots)
	return snap
}

// SlimDashboardSnapshot returns a copy of s for the page. Completed and
// failed runs lose step detail and issues. Sessions lose timeline and
// command groups. s is not changed.
func SlimDashboardSnapshot(s DashboardSnapshot) DashboardSnapshot {
	if s.Repos == nil {
		return s
	}
	repos := make([]DashboardRepo, len(s.Repos))
	for i, r := range s.Repos {
		repos[i] = slimDashboardRepo(r)
	}
	s.Repos = repos
	return s
}

// slimDashboardRepo returns a copy of r with each pipeline made slim by
// slimDashboardPipeline and each session without its timeline and command
// groups. A nil list stays nil. r is not changed.
func slimDashboardRepo(r DashboardRepo) DashboardRepo {
	if r.Pipelines != nil {
		pipelines := make([]DashboardPipeline, len(r.Pipelines))
		for i, p := range r.Pipelines {
			pipelines[i] = slimDashboardPipeline(p)
		}
		r.Pipelines = pipelines
	}
	if r.Sessions != nil {
		sessions := make([]DashboardSession, len(r.Sessions))
		for i, s := range r.Sessions {
			s.Timeline, s.CommandGroups = nil, nil
			sessions[i] = s
		}
		r.Sessions = sessions
	}
	return r
}

// slimDashboardPipeline returns a copy of p for the page. Every run gets
// IssueCount and the DetailKind of each step with detail. A completed or
// failed run also loses its step detail, gets an empty non-nil Issues list,
// and gets DetailDeferred true. p is not changed.
func slimDashboardPipeline(p DashboardPipeline) DashboardPipeline {
	finished := p.Status == PipelineCompleted || p.Status == PipelineFailed
	p.IssueCount = len(p.Issues)
	if p.Steps != nil {
		steps := make([]DashboardStep, len(p.Steps))
		for i, st := range p.Steps {
			if st.Detail != nil {
				st.DetailKind = st.Detail.Kind
				if finished {
					st.Detail = nil
				}
			}
			steps[i] = st
		}
		p.Steps = steps
	}
	if finished {
		p.Issues = []DashboardIssue{}
		p.DetailDeferred = true
	}
	return p
}

// dashboardRepoRoots cleans roots, drops empty entries, and keeps one root
// for each repo. A root whose .sdlc-v2/runs is a symlink is a linked
// worktree: it maps to the main root that owns the symlink target, and a
// main root spelled in roots wins over the derived path. Order of first
// appearance is kept.
func dashboardRepoRoots(roots []string) []string {
	type group struct {
		root   string
		linked bool
	}
	var keys []string
	groups := map[string]*group{}
	for _, r := range roots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		root := filepath.Clean(r)
		key, linked := root, false
		runs := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
		if real, err := filepath.EvalSymlinks(runs); err == nil {
			key = real
			if fi, err := os.Lstat(runs); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				linked = true
			}
		}
		g, ok := groups[key]
		if !ok {
			display := root
			if linked {
				display = filepath.Dir(filepath.Dir(key))
			}
			groups[key] = &group{root: display, linked: linked}
			keys = append(keys, key)
			continue
		}
		if g.linked && !linked {
			g.root, g.linked = root, false
		}
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, groups[k].root)
	}
	return out
}

// collectDashboardRepo builds the repo entry of one root.
func collectDashboardRepo(root string, now time.Time) DashboardRepo {
	repo := DashboardRepo{
		Root:      root,
		Name:      filepath.Base(root),
		Warnings:  []string{},
		Preplans:  []DashboardPreplan{},
		Research:  []DashboardResearch{},
		Pipelines: []DashboardPipeline{},
		LoneWaits: []DashboardWait{},
		Sessions:  []DashboardSession{},
		Learnings: []DashboardLearning{},
		Deferred:  []DashboardDeferred{},
		History:   []DashboardRun{},
	}
	info, err := os.Stat(root)
	if err != nil {
		repo.err = fmt.Errorf("repo folder not readable: %w", err)
		repo.Error = repo.err.Error()
		return repo
	}
	if !info.IsDir() {
		repo.err = fmt.Errorf("%w: %s", errDashboardRepoNotFolder, root)
		repo.Error = repo.err.Error()
		return repo
	}

	evidence, err := dashboardEvidenceTimes(root)
	if err != nil {
		// The stalled rule then uses the updatedAt of each run alone.
		repo.Warnings = append(repo.Warnings, "Branch activity times unread: "+err.Error())
	}
	list, err := state.List(root)
	if err != nil {
		repo.err = err
		repo.Error = err.Error()
	}
	// Open waits are best effort: an unreadable record folder shows no
	// attention, adds one warning, and does not fail the snapshot. Unlike a
	// state.List error, it does not set repo.Error: the pipelines are still
	// right. attention.List returns nil records with its error.
	recs, attErr := attention.List(root, now, dashboardHistoryWindow)
	if attErr != nil {
		repo.Warnings = append(repo.Warnings, "Attention folder unread: "+attErr.Error())
	}
	// taken holds the index in recs of every record that belongs to a shown
	// pipeline. The final pipelines are not a source for it: the join drops
	// nested blocks and keeps only the newest record of a pipeline.
	taken := map[int]bool{}
	for _, st := range list.States {
		p, updated, ok := dashboardStatePipeline(st, evidence)
		var matched []int
		if ok {
			// Before dashboardFinish: the stalled rule reads p.Attention.
			matched = dashboardAttachAttention(&p, recs)
		}
		if ok && dashboardFinish(&p, updated, now) {
			for _, i := range matched {
				taken[i] = true
			}
			// Inside the shown branch: only a shown ship run reads the
			// execute state and runs.jsonl. A read problem is a warning,
			// never repo.Error, because repo.Error blocks the archive of
			// every run of the repo.
			if p.Kind == dashboardRunKindShip {
				if w := dashboardAttachPlanTimes(root, &p, st); w != "" {
					repo.Warnings = append(repo.Warnings, w)
				}
			}
			repo.Pipelines = append(repo.Pipelines, p)
		}
	}
	for _, r := range dashboardReviewPipelines(root) {
		if dashboardFinish(&r.pipeline, r.updated, now) {
			repo.Pipelines = append(repo.Pipelines, r.pipeline)
		}
	}
	repo.Pipelines = dashboardJoinRuns(repo.Pipelines)
	var older int
	repo.LoneWaits, older = dashboardLoneWaits(recs, taken)
	if older > 0 {
		repo.Warnings = append(repo.Warnings, fmt.Sprintf("%d older open waits not shown", older))
	}

	// An activity source that cannot be read is a warning, never repo.Error:
	// repo.Error blocks the archive of every run of the repo.
	act := dashboardActivity(root, now)
	if act.sessions != nil {
		repo.Sessions = act.sessions
	}
	if act.learnings != nil {
		repo.Learnings = act.learnings
	}
	if act.deferred != nil {
		repo.Deferred = act.deferred
	}
	if act.history != nil {
		repo.History = act.history
	}
	repo.sessionsErr = act.sessionsErr
	repo.Warnings = append(repo.Warnings, act.warnings...)

	// A preplan read problem is a warning, never repo.Error: repo.Error
	// blocks the archive of every run of the repo.
	preplans, warnings := dashboardPreplans(root)
	preplans, summaryWarnings := dashboardPreplanSummaries(root, preplans)
	warnings = append(warnings, summaryWarnings...)
	repo.Preplans = preplans
	repo.Warnings = append(repo.Warnings, warnings...)

	// A research read problem is a warning too, for the same reason.
	research, researchWarnings := dashboardResearch(root)
	repo.Research = research
	repo.Warnings = append(repo.Warnings, researchWarnings...)
	return repo
}

// dashboardAttachAttention sets p.Attention from the newest record of recs
// that belongs to p. A record belongs to p when its session ID equals
// p.SessionID and the branch slugs (state.SlugifyBranch) of the record and
// of p are equal. Only a running pipeline with a session ID gets attention.
// Of several matching records the newest askedAt wins; of equal askedAt the
// later record in recs wins. A record whose askedAt does not parse is skipped.
// With no matching record p is unchanged.
//
// It returns the index of every record in recs that belongs to p, also when
// no record has a parsable askedAt and p stays unchanged. It returns nil for
// a pipeline that is not running or has no session ID.
func dashboardAttachAttention(p *DashboardPipeline, recs []attention.Record) []int {
	if p.Status != PipelineRunning || p.SessionID == "" {
		return nil
	}
	slug := state.SlugifyBranch(p.Branch)
	var matched []int
	var best *attention.Record
	var bestAt time.Time
	for i := range recs {
		r := &recs[i]
		if r.SessionID != p.SessionID || state.SlugifyBranch(r.Branch) != slug {
			continue
		}
		matched = append(matched, i)
		asked, ok := dashboardParseTime(r.AskedAt)
		if !ok {
			continue
		}
		if best == nil || !asked.Before(bestAt) {
			best, bestAt = r, asked
		}
	}
	if best == nil {
		return matched
	}
	p.Attention = &DashboardAttention{
		Kind:    best.Kind,
		AskedAt: dashboardFormatTime(bestAt),
		Header:  best.Header,
		Text:    best.Text,
	}
	return matched
}

// dashboardLoneWaitLimit is the most waits dashboardLoneWaits returns.
const dashboardLoneWaitLimit = 50

// dashboardLoneWaits returns the records not in taken, newest askedAt first,
// at most dashboardLoneWaitLimit. Never nil. taken holds indexes into recs.
// older is the count of waits cut at dashboardLoneWaitLimit, 0 when none;
// collectDashboardRepo adds a repo warning for it.
// Header and Text are copied as they are: attention.Write already redacted
// and cut them. A record whose askedAt does not parse is skipped, because it
// cannot be put in order; attention.List never returns such a record. Of equal
// askedAt the later record in recs comes first.
func dashboardLoneWaits(recs []attention.Record, taken map[int]bool) (waits []DashboardWait, older int) {
	type dated struct {
		wait DashboardWait
		at   time.Time
	}
	var found []dated
	// Backwards, so the stable sort puts the later record of equal askedAt first.
	for i := len(recs) - 1; i >= 0; i-- {
		if taken[i] {
			continue
		}
		r := recs[i]
		asked, ok := dashboardParseTime(r.AskedAt)
		if !ok {
			continue
		}
		found = append(found, dated{
			wait: DashboardWait{
				Kind:      r.Kind,
				SessionID: r.SessionID,
				ToolUseID: r.ToolUseID,
				Branch:    r.Branch,
				Header:    r.Header,
				Text:      r.Text,
				AskedAt:   r.AskedAt,
			},
			at: asked,
		})
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].at.After(found[j].at) })
	if len(found) > dashboardLoneWaitLimit {
		older = len(found) - dashboardLoneWaitLimit
		found = found[:dashboardLoneWaitLimit]
	}
	waits = make([]DashboardWait, 0, len(found))
	for _, d := range found {
		waits = append(waits, d.wait)
	}
	return waits, older
}

// dashboardFinish stamps updatedAt, applies the stalled rule, and reports
// whether the pipeline shows: a completed or failed pipeline shows only when
// updatedAt is within dashboardPipelineWindow of now. A running pipeline with
// attention waits for a person, so it never turns stalled.
func dashboardFinish(p *DashboardPipeline, updated, now time.Time) bool {
	p.UpdatedAt = dashboardFormatTime(updated)
	if p.Status == PipelineRunning && p.Attention == nil && !updated.IsZero() && now.Sub(updated) > dashboardStallAfter {
		p.Status = PipelineStalled
		dashboardAddStalledIssue(p)
	}
	if p.Status == PipelineCompleted || p.Status == PipelineFailed {
		return !updated.IsZero() && now.Sub(updated) <= dashboardPipelineWindow
	}
	return true
}

// dashboardEvidenceLine is the part of a CLI or user-input evidence line the
// dashboard reads.
type dashboardEvidenceLine struct {
	TS     string `json:"ts"`
	Branch string `json:"branch"`
}

// dashboardEvidenceTimes returns, for each branch slug, the newest ts of the
// CLI and user-input evidence lines of that branch (current and rotated
// files). MCP invocation lines carry no branch and are not read.
//
// The map comes from the parse cache, which is built again when one of the
// evidence files changes. The map is shared between calls: a caller reads it
// and never writes to it. A file that cannot be read adds no line, and the
// cache does not keep that result. The error is then the first read error of
// a file.
func dashboardEvidenceTimes(root string) (map[string]time.Time, error) {
	files := append(dashboardRotatedFiles(cliEvidencePath(root)), dashboardRotatedFiles(userInputPath(root))...)
	return dashboardCached(dashboardCacheKey(root, "evidence-times"), files, func() (map[string]time.Time, error) {
		return dashboardBuildEvidenceTimes(files)
	})
}

// dashboardBuildEvidenceTimes reads the evidence files and returns, for each
// branch slug, the newest ts of its lines. The error is the first read error
// of a file; the map then holds the lines of the other files.
func dashboardBuildEvidenceTimes(files []string) (map[string]time.Time, error) {
	lines, err := dashboardReadJSONLFiles[dashboardEvidenceLine](files, "dashboard evidence")
	out := map[string]time.Time{}
	for _, l := range lines {
		if l.Branch == "" {
			continue
		}
		t, ok := dashboardParseTime(l.TS)
		if !ok {
			continue
		}
		slug := state.SlugifyBranch(l.Branch)
		if t.After(out[slug]) {
			out[slug] = t
		}
	}
	return out, err
}

// dashboardStateBranch returns the branch of the pipeline of st: the branch
// key, else the branch slug of the file name. The join compares
// state.SlugifyBranch of this value.
func dashboardStateBranch(st *state.State) string {
	if b := dashboardStr(st.Data["branch"]); b != "" {
		return b
	}
	return st.BranchSlug
}

// dashboardStatePipeline builds the pipeline of one ship, execute, or plan
// state file and returns its updatedAt. ok is false for other prefixes.
func dashboardStatePipeline(st *state.State, evidence map[string]time.Time) (DashboardPipeline, time.Time, bool) {
	data := st.Data
	p := DashboardPipeline{
		ID:         state.RunID(st),
		Kind:       st.Prefix,
		Branch:     dashboardStateBranch(st),
		T3ThreadID: dashboardStr(data[t3.StateKey]),
		Steps:      []DashboardStep{},
		Issues:     []DashboardIssue{},
	}

	updated := dashboardModTime(st.Path)
	if t, ok := evidence[st.BranchSlug]; ok {
		updated = dashboardLatest(updated, t)
	}

	switch st.Prefix {
	case dashboardRunKindShip:
		p.Worktree = dashboardStr(data["worktree"])
		dashboardShip(&p, data)
		dashboardShipDetail(&p, st)
		dashboardStateIssues(&p, data)
	case dashboardRunKindExecute:
		p.Worktree = dashboardStr(data["worktree"])
		updated = dashboardLatest(updated, dashboardExecute(&p, st))
		dashboardExecuteSteps(&p, st)
		dashboardAttachExecuteInstructions(&p, data)
		dashboardStateIssues(&p, data)
	case dashboardRunKindPlan:
		dashboardPlan(&p, st)
	default:
		return DashboardPipeline{}, time.Time{}, false
	}

	if p.StartedAt == "" {
		id := p.ID
		if len(id) >= len(dashboardFilenameTimeLayout) {
			if t, err := time.Parse(dashboardFilenameTimeLayout, id[len(id)-len(dashboardFilenameTimeLayout):]); err == nil {
				p.StartedAt = dashboardFormatTime(t)
			}
		}
	}
	return p, updated, true
}

// dashboardShip fills a ship pipeline. A completed or skipped step counts
// as done. A completed commit step whose result starts with
// commitNothingPrefix carries a detail of kind result, so the page shows why
// no commit was made.
func dashboardShip(p *DashboardPipeline, data map[string]any) {
	p.StartedAt = dashboardStr(data["startedAt"])
	failed := false
	for _, raw := range shipStepsSlice(data) {
		s, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, status := dashboardStr(s["name"]), dashboardStr(s["status"])
		step := DashboardStep{Name: name, Status: status}
		step.StartedAt, step.CompletedAt = dashboardStepTimes(s)
		result := dashboardStr(s["result"]) // ship_state stores step["result"] on complete-step
		if name == shipCommitStep && status == StepCompleted && strings.HasPrefix(result, commitNothingPrefix) {
			step.Detail = &DashboardStepDetail{Kind: dashboardKindResult, Result: result}
		}
		p.Steps = append(p.Steps, step)
		switch status {
		case StepCompleted, StepSkipped:
			p.Progress.Done++
		case StepFailed:
			failed = true
			text := dashboardStr(s["error"])
			if text == "" {
				text = dashboardStr(s["reason"])
			}
			if text == "" {
				text = "failed"
			}
			p.Issues = append(p.Issues, dashboardStepIssue(name, text))
		}
	}
	p.Progress.Total = len(p.Steps)
	if cur := shipLastActiveStep(data); cur != nil {
		p.Progress.Current = dashboardStr(cur["name"])
	}
	p.Progress.Label = dashboardStepLabel(p.Progress)

	switch {
	case dashboardStr(data["pipelineStatus"]) == "completed":
		p.Status = PipelineCompleted
		p.CompletedAt = dashboardStrPtr(dashboardStr(data["pipelineCompletedAt"]))
	case failed && !shipRunInFlight(data):
		p.Status = PipelineFailed
	default:
		p.Status = PipelineRunning
	}
}

// dashboardExecute fills an execute pipeline: one step for each wave, then one
// pending step for each planned wave that has not started. Done and total
// count tasks. It returns the newest modification time of the task
// progress files, found through waves[].runId.
func dashboardExecute(p *DashboardPipeline, st *state.State) time.Time {
	data := st.Data
	p.StartedAt = dashboardStr(data["startedAt"])

	var newest time.Time
	seenRuns := map[string]bool{}
	seenTasks := map[string]bool{}
	doneTasks := map[string]bool{}
	anyFailed, anyInProgress := false, false

	waves, _ := data["waves"].([]any)
	for _, raw := range waves {
		w, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := fmt.Sprintf("wave %d", dashboardInt(w["number"]))
		status := dashboardStr(w["status"])
		stepStatus := status
		switch status {
		case "partial":
			stepStatus = StepFailed
			p.Issues = append(p.Issues, dashboardWaveIssue(name, status))
		case StepFailed:
			anyFailed = true
			p.Issues = append(p.Issues, dashboardWaveIssue(name, status))
		case StepInProgress:
			anyInProgress = true
			p.Progress.Current = name
		}
		step := DashboardStep{Name: name, Status: stepStatus}
		step.StartedAt, step.CompletedAt = dashboardStepTimes(w)
		p.Steps = append(p.Steps, step)

		if runID := dashboardStr(w["runId"]); runID != "" && !seenRuns[runID] {
			seenRuns[runID] = true
			newest = dashboardLatest(newest, dashboardProgressTime(st.Root, runID))
		}

		tasks, _ := w["tasks"].([]any)
		for _, rt := range tasks {
			t, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			id := dashboardStr(t["id"])
			if id == "" {
				continue
			}
			seenTasks[id] = true
			if dashboardStr(t["status"]) == StepCompleted {
				doneTasks[id] = true
			}
		}
	}

	// A planned wave that no waves entry covers yet is a pending step.
	for _, n := range dashboardPendingWaveNumbers(data) {
		p.Steps = append(p.Steps, DashboardStep{Name: fmt.Sprintf("wave %d", n), Status: StepPending})
	}

	total := dashboardInt(data["totalTasks"])
	if total == 0 {
		planned, _ := data["plannedTaskIds"].([]any)
		total = len(planned)
	}
	if total == 0 {
		total = len(seenTasks)
	}
	p.Progress.Done = len(doneTasks)
	p.Progress.Total = total
	p.Progress.Label = fmt.Sprintf("%d of %d tasks", p.Progress.Done, p.Progress.Total)

	switch {
	case dashboardStr(data["runStatus"]) == "completed":
		p.Status = PipelineCompleted
		p.CompletedAt = dashboardStrPtr(dashboardStr(data["runCompletedAt"]))
	case anyFailed && !anyInProgress:
		p.Status = PipelineFailed
	default:
		p.Status = PipelineRunning
	}
	return newest
}

// dashboardProgressTime returns the newest modification time of the files
// in <root>/.sdlc-v2/runs/<runID>/progress/. A runID that is not a bare
// folder name is ignored.
func dashboardProgressTime(root, runID string) time.Time {
	if filepath.Base(runID) != runID || runID == "." || runID == ".." {
		return time.Time{}
	}
	dir := filepath.Join(root, paths.DataDir, paths.RunsSubdir, runID, "progress")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}
	}
	var newest time.Time
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			newest = dashboardLatest(newest, info.ModTime())
		}
	}
	return newest
}

// dashboardReviewRow is a review pipeline with its updatedAt.
type dashboardReviewRow struct {
	pipeline DashboardPipeline
	updated  time.Time
}

// dashboardReviewDim is the part of a review dimension ledger file the
// dashboard reads.
type dashboardReviewDim struct {
	CheckinAt  string          `json:"checkinAt"`
	CheckoutAt string          `json:"checkoutAt"`
	Findings   json.RawMessage `json:"findings"`
}

// dashboardFinding is one review finding.
type dashboardFinding struct {
	Severity  string `json:"severity"`
	File      string `json:"file"`
	Line      any    `json:"line"`
	Rationale string `json:"rationale"`
}

// dashboardReviewPipelines returns one review pipeline for each
// runs/ledger/review-*/ folder that holds at least one dimension file or a
// run.meta with planned dimensions, newest folder first.
func dashboardReviewPipelines(root string) []dashboardReviewRow {
	dir := ledgerRootDir(root)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), dashboardReviewPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))

	var rows []dashboardReviewRow
	for _, name := range names {
		if row, ok := dashboardReviewPipeline(filepath.Join(dir, name), name); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// dashboardReviewPipeline builds the review pipeline of one ledger folder
// from readReviewLedgerDir: one step for each row, so a planned dimension
// with no worker file is a pending step. The progress total is the row count;
// done counts the completed and skipped rows. The pipeline is completed when
// no row is pending or in progress. Its completedAt is the newest checkoutAt,
// else the folder update time (every row skipped). updated is the newest
// modification time of run.meta and the worker files, so a folder with only
// run.meta turns stalled. Each problem of readReviewLedger (a worker file or
// run.meta that cannot be used) is a state issue of severity medium, after
// the review findings. ok is false when the folder cannot be read or gives
// no row.
func dashboardReviewPipeline(dir, name string) (dashboardReviewRow, bool) {
	read, err := readReviewLedger(dir)
	rows, totals, updated := read.rows, read.totals, read.updated
	if err != nil || len(rows) == 0 {
		return dashboardReviewRow{}, false
	}
	p := DashboardPipeline{
		ID:     name,
		Kind:   "review",
		Steps:  make([]DashboardStep, 0, len(rows)),
		Issues: []DashboardIssue{},
	}
	p.join.reviewDims = make([]DashboardDimension, 0, len(rows))
	if totals.DimensionsPlanned > 0 {
		p.join.reviewPlan = &DashboardReviewPlan{
			WavesPlanned:      totals.WavesPlanned,
			WavesRun:          totals.WavesRun,
			DimensionsPlanned: totals.DimensionsPlanned,
			DimensionsRun:     totals.DimensionsRun,
			NeverStarted:      totals.NeverStarted,
		}
	}
	var firstCheckin, lastCheckout time.Time
	var firstPending string
	for _, r := range rows {
		switch r.Status {
		case StepCompleted:
			p.Progress.Done++
			lastCheckout = dashboardLatest(lastCheckout, r.checkoutAt)
		case StepSkipped:
			p.Progress.Done++
		case StepInProgress:
			if p.Progress.Current == "" {
				p.Progress.Current = r.Name
			}
		case StepPending:
			if firstPending == "" {
				firstPending = r.Name
			}
		}
		if !r.checkinAt.IsZero() && (firstCheckin.IsZero() || r.checkinAt.Before(firstCheckin)) {
			firstCheckin = r.checkinAt
		}
		p.Steps = append(p.Steps, DashboardStep{Name: r.Name, Status: r.Status})
		p.join.reviewDims = append(p.join.reviewDims, DashboardDimension{
			Name: r.Name, Status: r.Status, Findings: r.Findings, Worst: r.Worst, Wave: r.Wave, Reason: r.Reason,
		})
		for _, fd := range r.findings {
			p.Issues = append(p.Issues, dashboardReviewIssue(r.Name, fd))
		}
	}
	for _, text := range read.problems {
		p.Issues = append(p.Issues, DashboardIssue{Source: dashboardSourceState, Severity: "medium", Text: text})
	}
	if p.Progress.Current == "" {
		p.Progress.Current = firstPending
	}

	p.Progress.Total = len(p.Steps)
	p.Progress.Label = fmt.Sprintf("%d of %d dimensions", p.Progress.Done, p.Progress.Total)
	if p.Progress.Done == p.Progress.Total {
		p.Status = PipelineCompleted
		if lastCheckout.IsZero() {
			lastCheckout = updated
		}
		p.CompletedAt = dashboardStrPtr(dashboardFormatTime(lastCheckout))
	} else {
		p.Status = PipelineRunning
	}
	p.StartedAt = dashboardFormatTime(firstCheckin)
	if p.StartedAt == "" {
		if t, err := time.Parse(dashboardReviewTimeLayout, strings.TrimPrefix(name, dashboardReviewPrefix)); err == nil {
			p.StartedAt = dashboardFormatTime(t)
		}
	}
	dashboardReviewFindings(&p)
	dashboardReviewMeta(dir, &p)
	return dashboardReviewRow{pipeline: p, updated: updated}, true
}

// dashboardParseFindings decodes the findings field of a review dimension
// file: a JSON-encoded string holding a list of findings (a bare JSON list
// is accepted too). Any other content, such as a markdown block, gives no
// findings and isList false. An absent field, JSON null, and an empty or
// blank string give no findings and isList true.
func dashboardParseFindings(raw json.RawMessage) (findings []dashboardFinding, isList bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	list := []byte(raw)
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return nil, true
		}
		list = []byte(s)
	}
	var out []dashboardFinding
	if err := json.Unmarshal(list, &out); err != nil {
		return nil, false
	}
	return out, true
}

// dashboardStepLabel returns "step <n> of <total>" while a current step is
// known, else "<done> of <total> steps".
func dashboardStepLabel(pr DashboardProgress) string {
	if pr.Current != "" {
		return fmt.Sprintf("step %d of %d", min(pr.Done+1, pr.Total), pr.Total)
	}
	return fmt.Sprintf("%d of %d steps", pr.Done, pr.Total)
}

// dashboardStr returns v as a string, or "" when v is not a string.
func dashboardStr(v any) string {
	s, _ := v.(string)
	return s
}

// dashboardStrPtr returns a pointer to s, or nil when s is empty.
func dashboardStrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// dashboardInt returns a JSON number as an int, or 0.
func dashboardInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// dashboardParseTime parses an RFC 3339 time with or without fractional
// seconds.
func dashboardParseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// dashboardStepTime returns s when dashboardParseTime accepts it, else "".
// The snapshot never carries a step time that the page cannot read.
func dashboardStepTime(s string) string {
	if _, ok := dashboardParseTime(s); !ok {
		return ""
	}
	return s
}

// dashboardStepTimes returns the startedAt and completedAt of the ship step
// or execute wave m, each through dashboardStepTime.
func dashboardStepTimes(m map[string]any) (started, completed string) {
	return dashboardStepTime(dashboardStr(m["startedAt"])), dashboardStepTime(dashboardStr(m["completedAt"]))
}

// dashboardFormatTime formats t as RFC 3339 UTC, or "" for the zero time.
func dashboardFormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// dashboardModTime returns the modification time of path, or the zero time.
func dashboardModTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// dashboardLatest returns the later of a and b.
func dashboardLatest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
