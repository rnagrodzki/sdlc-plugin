# tool-dashboard-card Specification

## Purpose
Shows one ship, execute or plan run, or one preplan topic, as a read-only MCP App card in the chat of any client that supports MCP Apps, so the user sees the state next to the chat. Other clients get the same summary as text.

## Requirements

### Requirement: Card of one run
The `dashboard_card` tool SHALL return the summary of one ship, execute or plan run, or of one preplan topic, as Markdown text and as card data for the MCP App view `ui://sdlc/dashboard-card`.

#### Scenario: Ship run found
- **WHEN** `dashboard_card` gets `runId` `ship-feat-x-20261116T175538Z` and that run file exists
- **THEN** the result holds the run status, steps and issue counts
- **AND** the tool writes no file

#### Scenario: Plan run found
- **WHEN** `dashboard_card` gets `runId` `plan-feat-x-20261212T091500Z` and that run file exists
- **THEN** the result has `kind` `plan` and the steps `setup`, `explore`, `draft`, `review` and `finalize`
- **AND** the tool writes no file

#### Scenario: Topic found
- **WHEN** `dashboard_card` gets `topic` `login code` and one topic file matches
- **THEN** the result has `kind` `preplan`, the topic status and 8 sections
- **AND** the tool writes no file

### Requirement: Client support for the card
The `dashboard_card` tool SHALL treat a client as one that shows the card when the client announces the MCP Apps extension `io.modelcontextprotocol/ui` in `initialize` `capabilities.extensions`, or when `T3CODE_THREAD_ID` holds a valid thread id. The tool MUST return the run data or the topic data and no error for every other client.

#### Scenario: Client announces MCP Apps
- **WHEN** the client announces `io.modelcontextprotocol/ui` and the run status is `running`
- **THEN** the result `next` is `Card shows run <runId> (running). Continue the current step.`

#### Scenario: T3 thread fallback
- **WHEN** the client announces no extension and `T3CODE_THREAD_ID` is a valid thread id
- **THEN** the result `next` is `Card shows run <runId> (<status>). Continue the current step.`

#### Scenario: Topic in a card client
- **WHEN** the client announces `io.modelcontextprotocol/ui` and the call has `topic` `login code`
- **THEN** the result `next` is `Card shows topic login code (<status>). Continue the current step.`

#### Scenario: Client shows no card
- **WHEN** the client does not announce `io.modelcontextprotocol/ui` and `T3CODE_THREAD_ID` is not set
- **THEN** the result `next` starts with `This client shows no card. Print the text field in the chat unchanged, in a code block.`
- **AND** the result `next` of a run ends with `Call dashboard_card again at the next card point of this run.`
- **AND** the result `next` of a topic ends with `Call dashboard_card again at the next card point of this topic.`
- **AND** the result holds the run status, steps and issue counts, or the topic status and sections, with no error

### Requirement: Card run selector
The `dashboard_card` tool MUST take exactly one of `runId`, `topic` and `research`. The tool MUST accept only a ship, execute or plan run name as `runId`, and MUST refuse a run of another T3 thread.

#### Scenario: Plan run name
- **WHEN** `runId` starts with `plan-` and that run file exists
- **THEN** the tool returns the card data of that plan run

#### Scenario: Other run name
- **WHEN** `runId` is `commit-x`
- **THEN** the tool returns a DomainError that names `runId` and the prefixes `ship-`, `execute-` and `plan-`

#### Scenario: Both subjects
- **WHEN** `runId` and `topic` both hold a value
- **THEN** the tool returns DomainError `use exactly one of runId, topic, research: <names of the fields sent>`
- **AND** the message holds the field names `runId` and `topic` and no field value
- **AND** the Suggestion is `Send runId for a ship, execute or plan run, topic for a preplan topic, or research for a research file.`

#### Scenario: No subject
- **WHEN** `runId`, `topic` and `research` are all absent or blank
- **THEN** the tool returns DomainError `runId, topic or research is required`

#### Scenario: Run name too long
- **WHEN** the part after `ship-` has 201 characters
- **THEN** the tool returns a DomainError

#### Scenario: Run of another thread
- **WHEN** the run has `t3ThreadId` `t-2` and the server thread is `t-1`
- **THEN** the tool returns DomainError `run <runId> belongs to another T3 thread`

#### Scenario: Thread id of the wrong type
- **WHEN** the server thread is `t-1` and the run stores `t3ThreadId` as a value that is not a string
- **THEN** the tool returns DataError `run <runId> has t3ThreadId of type <type>, expected string`

#### Scenario: Missing run
- **WHEN** no run file has the name `runId`
- **THEN** the tool returns DomainError `run <runId> not found`

### Requirement: Final card
The `dashboard_card` tool SHALL take `final`. The tool SHALL show a ship or execute run that is still `running` at a final call as stopped, and SHALL show such a plan run as not finished.

#### Scenario: End card of a stopped run
- **WHEN** `final` is true and the status of a ship or execute run is `running`
- **THEN** the card shows `Stopped — resume with --resume`

#### Scenario: End card of a plan run with an error
- **WHEN** `final` is true and the status of a plan run is `running`
- **THEN** the card shows `Not finished`

#### Scenario: End card of a plan run that the user stopped
- **WHEN** `final` is true and the status of a plan run is `stopped`
- **THEN** the card shows `Stopped by you`

#### Scenario: End card of a ready plan
- **WHEN** `final` is true and the status of a plan run is `completed`
- **THEN** the card shows `Plan ready`

### Requirement: Card view has no network access
The card view MUST use only inline script and style, and MUST NOT load a network address.

#### Scenario: Card HTML check
- **WHEN** the card HTML is built
- **THEN** it has no `src=`, no `fetch(` and no `XMLHttpRequest`
- **AND** it is 65536 bytes or less

### Requirement: Text card for a client with no card
For a client that shows no card, the `dashboard_card` tool SHALL return the run card or the topic card as a fixed-width text block in the `text` field. A client that shows the card MUST get no `text` field.

```text
SHIP  [running]
ship-feat-x-20261116T175538Z
Branch:    feat/x
Started:   2026-11-16T17:55:38Z
Completed: not recorded

STEPS                                   1 of 4 done
[#>..]
  [x] execute            completed
        wave 1  2/2 tasks  completed
  [>] commit             in_progress
  [ ] review             pending
  [ ] pr                 pending

ISSUES   high 1
Dashboard: http://127.0.0.1:55551#ship-feat-x-20261116T175538Z
```

#### Scenario: Ship run in a client with no card
- **WHEN** the client shows no card and the ship run has steps execute, commit, review and pr
- **THEN** `text` has one row for each step with the markers `[x]`, `[>]`, `[ ]`, `[-]` or `[!]`
- **AND** `text` has the line `STEPS` with `<done> of <total> done`

#### Scenario: Plan run in a client with no card
- **WHEN** the client shows no card and the run is a plan run with one review round that found 5 and fixed 5
- **THEN** `text` has the row `round 1  5 found, 5 fixed  Issues Found` under the `review` row
- **AND** `text` has a `GUARDRAILS` line and a `FINDINGS` line, and no `ISSUES` line

#### Scenario: Topic in a client with no card
- **WHEN** the client shows no card and 6 of the 8 sections of the topic have content
- **THEN** the first line of `text` is `PREPLAN  [<status>]`
- **AND** `text` has the line `SECTIONS` with `6 of 8 filled`
- **AND** `text` has a `PROPOSALS` line, an `OPEN QUESTIONS` line and no `Dashboard:` line

#### Scenario: Run with no steps
- **WHEN** the run has 0 steps
- **THEN** `text` has the line `No steps yet.` in place of the step rows

#### Scenario: Stopped run at the end card
- **WHEN** `final` is true and the status of a ship or execute run is `running`
- **THEN** the first line of `text` ends with `[stopped]`

#### Scenario: Plan run with an error at the end card
- **WHEN** `final` is true and the status of a plan run is `running`
- **THEN** the first line of `text` ends with `[not finished]`

#### Scenario: Card client
- **WHEN** the client announces `io.modelcontextprotocol/ui`
- **THEN** the result has no `text` field and no `dashboardUrl` field

### Requirement: Dashboard link in the text card
The `dashboard_card` tool SHALL read the dashboard server status for a run and MUST NOT start a server. When the server runs, the tool SHALL return `dashboardUrl` as `<url>#<runId>`. A server status that cannot be read MUST NOT fail the card call. The `next` of a plan run or a topic MUST NOT order a server start.

#### Scenario: Server runs
- **WHEN** the client shows no card and the dashboard server answers its health probe
- **THEN** `dashboardUrl` is `<url>#<runId>`
- **AND** the last line of `text` is `Dashboard: <url>#<runId>`

#### Scenario: No server
- **WHEN** the run is a ship or execute run, the client shows no card, and no dashboard server record exists (a broken link at the record path included), or the server does not answer its health probe
- **THEN** `text` has no `Dashboard:` line: its last line is the `ISSUES` line
- **AND** `next` tells the skill to call `dashboard` `ensure` with `runId`, then print its url with `#<runId>`
- **AND** the result has no `dashboardUrl` field

#### Scenario: No server for a plan run
- **WHEN** the run is a plan run, the client shows no card, and no dashboard server runs
- **THEN** the last line of `text` is the `FINDINGS` line
- **AND** `next` orders no `dashboard` `ensure` call
- **AND** the result has no `dashboardUrl` field

#### Scenario: Server record cannot be read
- **WHEN** the server record exists and cannot be read (a folder, bad JSON or no read permission)
- **THEN** the last line of `text` is `Dashboard: link unavailable`
- **AND** `next` orders no `dashboard` `ensure` call
- **AND** the card call returns no error

### Requirement: Snapshot card
The `dashboard_card` tool SHALL take `snapshot`. A snapshot card view MUST draw the run once and MUST NOT refresh. When `final` and `snapshot` are both true, `final` SHALL win.

#### Scenario: Middle card
- **WHEN** `snapshot` is true and `final` is false
- **THEN** the result has `snapshot` true
- **AND** the card view makes no refresh call

#### Scenario: Final and snapshot
- **WHEN** `final` is true and `snapshot` is true
- **THEN** the result has `final` true and no `snapshot` field
- **AND** `next` ends with `snapshot was ignored because final is true.`

### Requirement: Wave task counters
The `dashboard_card` tool SHALL give each `wave <n>` step of an execute run the count of tasks with status `completed` and the count of all tasks of the wave.

#### Scenario: Wave with a failed task
- **WHEN** wave 2 has 5 tasks, 3 `completed` and 1 `failed`
- **THEN** the `wave 2` step has `tasksDone` 3 and `tasksTotal` 5

#### Scenario: Planned wave not started
- **WHEN** wave 3 has 4 planned tasks and did not start
- **THEN** the `wave 3` step has `tasksDone` 0 and `tasksTotal` 4

#### Scenario: Queued step
- **WHEN** the execute run has a `queued` step
- **THEN** that step has no task counters

### Requirement: Ship card shows execute waves
The `dashboard_card` tool SHALL show the waves of the execute run that the dashboard page joins to a ship run, under the ship `execute` step. A ship run with no joined execute run MUST give the same card data as before this change.

#### Scenario: Joined execute run
- **WHEN** an execute run of the same branch is inside the time window of the ship run
- **THEN** the ship `execute` step has `waves` with one row for each wave, with `tasksDone` and `tasksTotal`

#### Scenario: Two execute runs in the window
- **WHEN** two execute runs of the same branch are inside the time window of the ship run
- **THEN** the card shows the waves of the newer execute run

#### Scenario: No joined execute run
- **WHEN** no execute run of the same branch is inside the time window of the ship run
- **THEN** the ship `execute` step has no `waves`

### Requirement: Plan run card data
For a plan run, the `dashboard_card` tool SHALL return the time of each finished step, the review rounds, the guardrail counts, and the found and fixed counts. The tool MUST leave out a value that the run does not store, and MUST NOT show it as 0.

#### Scenario: Finished plan run
- **WHEN** a plan run is done, has 2 stored review rounds and has 66 guardrails
- **THEN** the `review` step has 2 `rounds`, each with `round`, `status`, `found` and `fixed`
- **AND** the result has `guardrails` with `total` 66 and `findings` with the sum of the rounds
- **AND** each finished step has `durationMs`

#### Scenario: Round that runs now
- **WHEN** the run is `running`, `review` is in progress, and the last stored round has the status `Issues Found` and is not the last allowed round
- **THEN** the `review` step has one more round with the status `in_progress`
- **AND** that round has no `found` and no `fixed`

#### Scenario: No round stored
- **WHEN** the plan run stores no review round
- **THEN** the result has no `findings` field and the `review` step has no `rounds` field

#### Scenario: Time entry absent
- **WHEN** a time entry of a step is absent, negative or in the wrong order
- **THEN** that step has no `durationMs`

### Requirement: Plan run status in the card
The `dashboard_card` tool SHALL return the status `stopped` for a plan run that the user stopped, `completed` for a run with a done marker, and `running` for each other plan run.

Status of a plan run in the card:

```mermaid
stateDiagram-v2
  [*] --> running: first plan_prepare call
  running --> completed: done marker
  running --> stopped: stopped marker
  completed --> [*]
  stopped --> [*]
```

#### Scenario: User stop
- **WHEN** the plan run has a stopped marker and no done marker
- **THEN** the result `status` is `stopped`

#### Scenario: Run that ended with an error
- **WHEN** the plan run has no done marker and no stopped marker
- **THEN** the result `status` is `running`

#### Scenario: Ended run with no valid end time
- **WHEN** the plan run has a done marker or a stopped marker that is not an RFC 3339 time
- **THEN** the result `completedAt` is null
- **AND** the last sentence of `summary` is the warning about the stored end time

### Requirement: Masked card text
The `dashboard_card` tool SHALL mask each bearer token, JWT, cookie, cloud id and email address in `branch`, `planFile`, `text`, the branch in the `summary` of a run, the `summary` and the `next` of a topic, and in each error message and Suggestion. The tool MUST return `runId` and the `topic` of a topic card or a research card unchanged, because the view calls the tool again with them. For a research card, the tool SHALL mask `status`, `startedAt` and `validation`.

#### Scenario: Branch with an email address
- **WHEN** the branch of a run holds `jo.doe@example.com`
- **THEN** `branch`, `summary` and `text` hold `[email:REDACTED]` in its place

#### Scenario: Error that repeats the input
- **WHEN** `runId` is `Bearer abc.def-123`
- **THEN** the DomainError message holds `Bearer [REDACTED]` in its place

#### Scenario: Research validation line with a token
- **WHEN** the Validation line of a research file holds `ghp_` and 36 letters
- **THEN** the `validation` of the research card holds no `ghp_` token

### Requirement: Topic card data
For a preplan topic, the `dashboard_card` tool SHALL return the topic status, the 8 skeleton sections, the proposal counts and the open question count. The result MUST have no run field and no run time.

#### Scenario: Topic in progress
- **WHEN** the topic is `in progress` and the first section with no content is `Flows`
- **THEN** the `Flows` section has the status `next`
- **AND** each later section with no content has the status `empty`
- **AND** each section with content has the status `filled`

#### Scenario: Ready topic with an empty section
- **WHEN** the topic is `ready for plan` and one section has no content
- **THEN** that section has the status `empty` and no section has the status `next`

#### Scenario: Open code fence
- **WHEN** a code fence is open at the end of the topic file and hides `## Decisions`
- **THEN** the `Decisions` section has the status `not read`
- **AND** the result has no `proposals` field and no `openQuestions` field
- **AND** the last sentence of `summary` is the warning about the open fence

#### Scenario: Status line absent
- **WHEN** the topic file has no Status line in its first 4096 bytes
- **THEN** the result `status` is `unknown`

### Requirement: Topic lookup errors
The `dashboard_card` tool SHALL find and read a topic file by the rules of `plan_support` `preplan_check`, and MUST NOT create a topic file. Each error SHALL have a Suggestion.

#### Scenario: No topic file
- **WHEN** no topic file matches `topic`
- **THEN** the tool returns a DomainError with the Suggestion `Run /sdlc:preplan with this topic to create its file, or pass the topic of an existing file.`
- **AND** the preplan folder holds no new file

#### Scenario: Two topic files
- **WHEN** two topic files match `topic`
- **THEN** the tool returns a DataError that names both files

#### Scenario: Large topic file
- **WHEN** the topic file is over 8 MiB
- **THEN** the tool returns a DataError

#### Scenario: Folder that cannot be listed
- **WHEN** the preplan folder cannot be listed
- **THEN** the tool returns an InfraError

### Requirement: Sub rows stay inside the card
The card view SHALL keep each wave row and each review round row inside the border of the card at a chat width of 400 px.

#### Scenario: Review round row
- **WHEN** a plan run card with 2 review rounds shows at 400 px width
- **THEN** no round row goes past the right border of the card

#### Scenario: Wave row
- **WHEN** a ship run card with 3 waves shows at 400 px width
- **THEN** no wave row goes past the right border of the card

### Requirement: Topic card plan file and planned status
For a preplan topic, the `dashboard_card` tool SHALL treat `planned` as a known status. It SHALL return `planFile` from the `**Plan:**` line, masked. The text card SHALL show a `Plan:` line. `planFile` SHALL be absent when the file has no Plan line.

#### Scenario: Planned topic
- **WHEN** the topic file has `**Status:** planned` and a Plan line
- **THEN** the result has `status` `planned` and `planFile` with the masked path

#### Scenario: No Plan line
- **WHEN** the topic file has no Plan line
- **THEN** the result has no `planFile`

### Requirement: Topic card Working notes
For a preplan topic, the `dashboard_card` tool SHALL return `workingNotes` with at most 20 notes of the `## Working notes` section in file order, and `workingNotesLeft` with the count of the other notes. The tool SHALL mask each note text, then cut it to 500 bytes on a rune boundary with the marker `…`. A note line with no known tag SHALL show with the tag `note`. The text card SHALL show a `WORKING NOTES` block.

#### Scenario: Many notes
- **WHEN** the topic file has 25 Working notes
- **THEN** `workingNotes` has the first 20 notes and `workingNotesLeft` is 5

#### Scenario: Note with a secret
- **WHEN** a note text holds a token
- **THEN** the note text shows the token masked

#### Scenario: No notes
- **WHEN** the topic file has no Working notes section
- **THEN** the result has no `workingNotes` and no `workingNotesLeft`

### Requirement: Research card data
For `research`, the `dashboard_card` tool SHALL read the newest research file of the topic, by the lookup of the `research` tool. It SHALL return `kind` `research` and the fields of this block, with `resume` for a paused file only.

```json
{"kind": "research", "topic": "…", "researchFile": "…", "status": "…", "startedAt": "…",
 "subQuestions": {"answered": 4, "gap": 1, "open": 0}, "sources": 23, "validation": "…",
 "resume": "/sdlc:research --topic \"…\"", "next": "…"}
```

The tool SHALL never create a research file.

#### Scenario: Paused file
- **WHEN** `dashboard_card` gets `research` `oauth scopes`
- **AND** the newest file of the topic is `paused`
- **THEN** the result has `kind` `research`
- **AND** the result has `resume` `/sdlc:research --topic "oauth scopes"`

#### Scenario: File in progress
- **WHEN** the newest file of the topic is `in progress`
- **THEN** the result has no `resume` field

#### Scenario: Two files of the topic
- **WHEN** `2026-12-20-x.md` and `2026-12-20-x.2.md` exist for topic `x`
- **THEN** the card shows `2026-12-20-x.2.md` with no error

### Requirement: Research card counts
`subQuestions` SHALL count the Sub-questions rows by the row state of the `research` tool: `answered`, `gap` and `open`. `sources` SHALL count the rows of the Sources table.

#### Scenario: Row counts
- **WHEN** the research file has 4 answered rows, 1 gap row and 23 Sources rows
- **THEN** `subQuestions` is `{"answered": 4, "gap": 1, "open": 0}`
- **AND** `sources` is 23

### Requirement: Research card text masks
The tool SHALL mask `status`, `startedAt` and `validation`, then cut each value to 500 characters with `…` as the last character. `topic` SHALL be the input value, unchanged.

#### Scenario: Long validation line
- **WHEN** the Validation line of the research file has 600 characters
- **THEN** `validation` has 500 characters
- **AND** the last character of `validation` is `…`

#### Scenario: Topic unchanged
- **WHEN** `dashboard_card` gets `research` `oauth scopes`
- **THEN** the result has `topic` `oauth scopes`

### Requirement: Research card input and errors
The `research` input SHALL be plain text of 1 to 50 characters with at least one ASCII letter or digit. Each error of a research card SHALL have a Suggestion.

#### Scenario: Topic length boundary
- **WHEN** `research` has 51 characters
- **THEN** the tool returns a DomainError
- **AND** a `research` value of 50 characters is accepted

#### Scenario: No research file
- **WHEN** no research file matches `research`
- **THEN** the tool returns a DomainError
- **AND** the research folder holds no new file

#### Scenario: Topic with no letter or digit
- **WHEN** `research` is `---`
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Send the topic of a research file: 1 to 50 characters with a letter or digit.`

#### Scenario: Folder or link in place of a file
- **WHEN** the research path of the topic is a folder or a link
- **THEN** the tool returns a DomainError

#### Scenario: Large file
- **WHEN** the research file is over 8 MiB
- **THEN** the tool returns a DataError

#### Scenario: Read failure
- **WHEN** the read of the research folder or file fails
- **THEN** the tool returns an InfraError

#### Scenario: No Status and no Started line
- **WHEN** the research file has no Status line and no Started line
- **THEN** the tool returns a card with status `unknown`

#### Scenario: Open code fence at the end
- **WHEN** a code fence is open at the end of the research file
- **THEN** the tool returns a card
- **AND** the last sentence of `summary` is the warning

### Requirement: Research card labels
The card view SHALL show the status label, class and final footer of this table for a research card.

| Status | Label | Class | Final footer |
|---|---|---|---|
| `in progress` | In progress | running | End of research |
| `polishing` | Polishing | running | End of research |
| `complete` | Complete | completed | End of research |
| `partial` | Partial | stopped | End of research |
| `paused` | Paused | stopped | Run research again to continue |
| unknown | Unknown | unknown | End of research |

#### Scenario: End card of a paused file
- **WHEN** `final` is true
- **AND** the research file is `paused`
- **THEN** the card shows `Paused`
- **AND** the footer is `Run research again to continue`
