# skill-preplan Specification

## Purpose
Lets a user shape an idea into one topic file, with each proposal checked against the plan guardrails, before `/sdlc:plan` reads that file.

## Requirements

### Requirement: Topic file start
The `/sdlc:preplan` skill SHALL get the plan guardrails and the topic file path from `plan_support` action `preplan_context`, and SHALL NOT start a plan run.

#### Scenario: First run for a topic
- **WHEN** the user runs `/sdlc:preplan auth flow` on 2026-10-12 (UTC) and `.sdlc-v2/preplan/` holds no `auth-flow.md` and no `YYYY-MM-DD-auth-flow.md`
- **THEN** the skill calls `plan_support` with `action: "preplan_context"` and `topic: "auth flow"`
- **AND** `.sdlc-v2/preplan/2026-10-12-auth-flow.md` exists with status `in progress` and a `**Started:**` line
- **AND** no new `plan-*` state file exists in `.sdlc-v2/runs/`

#### Scenario: Run again for a topic
- **WHEN** the user runs `/sdlc:preplan auth flow` and `.sdlc-v2/preplan/auth-flow.md` exists from before dated names
- **THEN** the skill continues `auth-flow.md`
- **AND** no dated file is created

#### Scenario: Tool error
- **WHEN** `preplan_context` returns an error
- **THEN** the skill prints the error and stops

#### Scenario: Two matching topic files
- **WHEN** `preplan_context` returns the error for two topic files that match
- **THEN** the skill prints the error's `## Do this` text and stops

### Requirement: One question at a time
The skill SHALL ask one question in each AskUserQuestion call and SHALL update the topic file after each answer.

- Questions ask about function and effect, not about code. The one exception is the contract shapes of `## Contracts`: URLs, payload fields, data fields, config keys and message fields.
- A vague answer gets one follow-up question.

#### Scenario: Answer recorded
- **WHEN** the user answers a question with a new decision
- **THEN** the topic file `## Decisions` table has one more row before the next question

#### Scenario: Contract shape question
- **WHEN** the skill asks the contract question for a live proposal
- **THEN** the question asks for the exact URL, payload fields, data fields, config keys or message fields of that proposal

### Requirement: Guardrail check per proposal
The skill SHALL check each live proposal against each plan guardrail at each Step 4, SHALL record a kept or dropped result as a note in the Reason cell of the `## Decisions` row, and SHALL call `plan_support` action `preplan_check` once at the end of Step 4.

- A live proposal is a `## Decisions` row whose Decision cell starts with neither `Dropped:` nor `Moved:`.
- The skill writes no other check text into the topic file: no basis, no pass list, no table.
- The skill never writes the `**Guardrail check:**` line itself.

| Conflict | Topic file record | Count |
|---|---|---|
| breaks an `error` guardrail after one rework | `Dropped:` at the start of the Decision cell, `Dropped by: <ids>.` at the end of the Reason cell | `droppedCount` |
| breaks only `warning` guardrails, user keeps it | `Kept with warning: <ids>.` at the end of the Reason cell | `keptCount` |
| guardrails loaded, no conflict | none; a kept note is deleted | `passCount` |
| guardrails unavailable | none; kept notes stay | `keptCount` with a kept note, else `passCount` |

#### Scenario: Error guardrail conflict
- **WHEN** a proposal still breaks an `error` guardrail `no-ci-bypass` after one rework
- **THEN** its Decision cell starts with `Dropped:`
- **AND** its Reason cell ends with `Dropped by: no-ci-bypass.`

#### Scenario: Warning guardrail conflict
- **WHEN** a proposal breaks a `warning` guardrail and its Reason cell has no kept note for that guardrail
- **THEN** the skill shows the reason and asks the user to keep, rework or cancel

#### Scenario: Kept proposal on a later check
- **WHEN** a proposal breaks only the `warning` guardrail `kiss` and its Reason cell ends with `Kept with warning: kiss.`
- **THEN** the skill asks no question about that proposal

#### Scenario: Check line written
- **WHEN** Step 4 ends with 6 pass, 1 kept and 0 dropped proposals
- **THEN** the skill calls `plan_support({ action: "preplan_check", topic: "<topic>", passCount: 6, keptCount: 1, droppedCount: 0 })`
- **AND** the skill reads the topic file again before its next edit
- **AND** the topic file has no `## Guardrail check` section

#### Scenario: Check call fails
- **WHEN** `preplan_check` returns an error
- **THEN** the skill prints the error's `## Do this` text and goes to the cancel step
- **AND** the status is `paused`

### Requirement: Flow diagrams with a text twin
The skill SHALL write a before and after Mermaid diagram under `## Flows` for each proposal that changes a flow, and SHALL write a numbered text list of the same steps below each diagram.

#### Scenario: Flow change
- **WHEN** a proposal changes how a user starts a plan
- **THEN** `## Flows` has a Mermaid diagram and a numbered list with the same steps

#### Scenario: No flow change
- **WHEN** no proposal changes a flow
- **THEN** `## Flows` has the line `No flow change.`

### Requirement: Topic status
The preplan skill SHALL change the topic file status only as the diagram shows. The dashboard Preplans tab SHALL set any of the three statuses that the user picks, outside this skill.

```mermaid
stateDiagram-v2
  [*] --> InProgress: preplan_context creates the file
  InProgress --> ReadyForPlan: all proposals checked
  InProgress --> Paused: user cancels
  Paused --> InProgress: new run
  ReadyForPlan --> InProgress: new run
```

#### Scenario: Cancel
- **WHEN** the user cancels during a question
- **THEN** the status is `paused` and the file stays

#### Scenario: Status set from the dashboard
- **WHEN** the user picks `paused` in the dashboard status menu of a topic file with status `ready for plan`
- **THEN** the topic file has `**Status:** paused`

### Requirement: Handoff to plan
When the topic is ready, the skill SHALL set the status `ready for plan` with `preplan_write`, SHALL offer Start plan now, Start a new idea and Stop, and SHALL keep the status `ready for plan` on each of these paths.

#### Scenario: User starts the plan
- **WHEN** the user picks Start plan now and `readyTopicFiles` holds only this file
- **THEN** the skill runs `/sdlc:plan` with the topic file path in double quotes in the same session

#### Scenario: Several ready topic files
- **WHEN** the user picks Start plan now and `readyTopicFiles` holds 3 paths
- **THEN** the skill asks which paths to include, with this file first
- **AND** the skill runs `/sdlc:plan` with each picked path in double quotes, in option order

#### Scenario: Start a new idea
- **WHEN** the user picks Start a new idea and answers `export flow`
- **THEN** the skill runs `/sdlc:preplan export flow` in the same session
- **AND** this topic file keeps the status `ready for plan`

#### Scenario: Plan skill fails
- **WHEN** the plan skill stops with an error
- **THEN** the skill prints the error and tells the user to run `/sdlc:plan` with the picked paths

### Requirement: Open questions only when open
The skill SHALL keep a `## Open questions` section in the topic file only while at least one question has no answer.

- The skill adds the section with the first bullet: after `## Working notes` when that section is there, else after `## Decisions`.
- The skill deletes the whole section with the last bullet.

#### Scenario: First open question
- **WHEN** the topic file has no `## Open questions` section and no `## Working notes` section, and an answer opens a new question
- **THEN** the file has a `## Open questions` section after `## Decisions` with one bullet

#### Scenario: Last question closed
- **WHEN** an answer closes the last bullet of `## Open questions`
- **THEN** the file has no `## Open questions` section

#### Scenario: Run again with no open question
- **WHEN** the user runs `/sdlc:preplan auth flow` again and the topic file has no `## Open questions` section
- **THEN** the skill prints `No open questions.`

### Requirement: Old topic file conversion
When the skill continues a topic file that has a `## Guardrail check` section, the skill SHALL move each kept and dropped result into a Reason cell note, and SHALL then delete the section.

- A note that the Reason cell already holds is not added again.
- The skill deletes the old section only after it writes every note.
- An empty `## Open questions` section is also deleted.

#### Scenario: Old kept row
- **WHEN** the old table has the row `| 2 | kiss | warning | kept — kiss |`
- **THEN** the Reason cell of `## Decisions` row 2 ends with `Kept with warning: kiss.`
- **AND** the file has no `## Guardrail check` section

#### Scenario: Conversion runs again
- **WHEN** a run stops after the notes are written but before the table is deleted, and the user runs the skill again
- **THEN** each Reason cell holds the note one time only

### Requirement: Topic file writes through the tool
The skill SHALL change the topic file only through the `plan_support` actions `preplan_context`, `preplan_check` and `preplan_write`, and SHALL NOT use a file edit or a file write on it.

#### Scenario: Plan mode is active
- **WHEN** the user runs `/sdlc:preplan auth flow` while plan mode is active and answers a question
- **THEN** the topic file holds the answer before the next question

#### Scenario: Refused body
- **WHEN** `preplan_write` refuses the body of one answer for the first time
- **THEN** the skill fixes the body and sends the call again

#### Scenario: Third refusal
- **WHEN** `preplan_write` refuses the body of one answer three times
- **THEN** the skill prints the error and goes to the cancel step
- **AND** the status is `paused`

### Requirement: No plan warning for a preplan session
The stop hook SHALL NOT print `Plan presented but plan was not invoked` when the transcript, in its first 64 MiB, holds a `/sdlc:preplan` command record or a Skill call for `sdlc:preplan`.

#### Scenario: Preplan session in plan mode
- **WHEN** the transcript holds `<command-name>/sdlc:preplan</command-name>` and later `Plan mode is active`, and no plan state file exists
- **THEN** the stop hook prints no warning

#### Scenario: No preplan record
- **WHEN** the transcript holds `Plan mode is active` and no preplan record, and no plan state file exists
- **THEN** the stop hook prints the warning

#### Scenario: Transcript cannot be read
- **WHEN** the transcript path is a folder and no plan state file exists
- **THEN** the stop hook prints no warning, because an unreadable transcript gives no evidence of plan mode

### Requirement: Check against OpenSpec at the handoff
When the project has `openspec/config.yaml`, the preplan handoff question SHALL offer `Check against OpenSpec`. The option SHALL run `/sdlc:verify-requirements --topic <topic>`, then ask the handoff question again.

#### Scenario: OpenSpec project
- **WHEN** `openspec/config.yaml` exists and the topic is ready for plan
- **THEN** the handoff question has 4 options, one of them `Check against OpenSpec`

#### Scenario: No OpenSpec
- **WHEN** `openspec/config.yaml` does not exist
- **THEN** the handoff question has 3 options

#### Scenario: Check stops with an error
- **WHEN** the check stops with an error
- **THEN** the skill prints the error and asks the handoff question again

### Requirement: Contract answer for each live proposal
In Step 3, the skill SHALL ask for one contract answer for each live proposal that has none, and SHALL send the full new `## Contracts` body with `preplan_write` after each contract answer.

- A contract answer is a label line that lists the `#` value of the proposal, or that `#` value in the one `No contract:` line.
- The skill asks this after a missing `## Flows` entry and before the next proposal, lowest `#` value first.

#### Scenario: Contract question
- **WHEN** `## Flows` has an entry and the live proposals 1 and 2 have no contract answer
- **THEN** the next question restates proposal 1 and asks which endpoints, data shapes, config keys or flags, and messages it adds or changes, with the exact shape of each
- **AND** the options are give the shapes, `no contract`, `done` and `cancel`

#### Scenario: Block answer
- **WHEN** the user gives the shape of `POST /api/topics` for proposal 2
- **THEN** the skill calls `preplan_write` with `section: "Contracts"` and a body that holds `**#2 Endpoint: POST /api/topics**` above an `http` code fence
- **AND** the body keeps each other block and the `No contract:` line

#### Scenario: No contract answer
- **WHEN** the user answers `no contract` for proposal 3 and `## Contracts` holds `No contract: #5.`
- **THEN** the new `## Contracts` body holds `No contract: #3, #5.`

#### Scenario: Answer moves an id to the other form
- **WHEN** `## Contracts` holds `No contract: #3, #5.` and the user gives a shape for proposal 3
- **THEN** the new body holds the block of proposal 3 and `No contract: #5.`

#### Scenario: One answer changes Decisions and Contracts
- **WHEN** one answer changes `## Decisions` and `## Contracts`
- **THEN** the skill sends the Decisions call before the Contracts call

#### Scenario: Stop between the two calls
- **WHEN** the Decisions call succeeds, the session stops before the Contracts call, and the user runs `/sdlc:preplan` with the same topic again
- **THEN** Step 3 asks the contract question for the proposal with no contract answer

### Requirement: Contract block forms
Each `## Contracts` block SHALL have one label line `**#<id>[, #<id>] <Kind>: <name>**` above a code fence or a table in the form of its kind.

| Kind | Body |
|---|---|
| `Endpoint` (HTTP or RPC call) | `http` fence: method, URL, request, each response |
| `Data` (stored shape) | table `Field \| Type \| Change \| Notes` |
| `Config` (key, flag, env var) | table `Op \| Key \| Type \| Default \| Values` |
| `Message` (event or tool fields) | `json` fence with every field |

#### Scenario: Data block
- **WHEN** proposal 3 adds a `topics` table with the fields `id` and `owner`
- **THEN** the block is the label line `**#3 Data: topics table**` above a table with the header `| Field | Type | Change | Notes |`
- **AND** each Change cell is `+`, `−` or `~`

#### Scenario: One block for two proposals
- **WHEN** proposals 1 and 3 change the same table
- **THEN** one block has the label line `**#1, #3 Data: topics table**`

#### Scenario: Note about a block
- **WHEN** a block needs the note `Errors are 4xx.`
- **THEN** the skill writes the note inside the code fence or in a table cell, not as a line of its own

### Requirement: Contract blocks in the guardrail check
At each Step 4, the skill SHALL check each live proposal together with its `## Contracts` blocks against each plan guardrail.

#### Scenario: Contract block in the check
- **WHEN** proposal 3 is live and `## Contracts` holds the block `**#3 Config: preplan.maxTopics**`
- **THEN** the Step 4 check of proposal 3 checks that block against each guardrail together with the proposal

### Requirement: Step 4 write order
At the end of Step 4, the skill SHALL send `preplan_write` for `## Open questions`, then for `## Decisions`, then for `## Contracts`, then `preplan_check`.

Step 4 calls of the preplan skill, in order:

```mermaid
sequenceDiagram
  participant S as preplan skill
  participant T as plan_support
  S->>T: preplan_write Open questions
  S->>T: preplan_write Decisions
  S->>T: preplan_write Contracts
  S->>T: preplan_check
  T-->>S: contractMissing, contractStale and contractChecked
```

#### Scenario: Contracts call fails after the Decisions call
- **WHEN** the Decisions call drops proposal 2 and the Contracts call then fails
- **THEN** the next `preplan_check` lists `#2` in `contractStale`
- **AND** the next Contracts write that keeps another block removes `#2`

#### Scenario: Decisions call fails
- **WHEN** the Decisions call of Step 4 fails
- **THEN** the skill sends no Contracts call

### Requirement: Contracts prune at Step 4
After the `## Decisions` write of Step 4, the skill SHALL remove from `## Contracts` each `#` value whose row is not live, and SHALL send the pruned body in one `preplan_write` call.

- A block whose label line then lists no `#` value is deleted, and so is a `No contract:` line that lists none.
- A rework that changes a shape writes the new shape into its block in the same body.
- When the pruned body is blank or unchanged, the skill sends no Contracts call.

#### Scenario: Block of a dropped proposal
- **WHEN** proposal 2 is dropped in this pass and `## Contracts` holds `**#2 Endpoint: POST /x**` and its fence
- **THEN** the pruned body has no such block

#### Scenario: Shared label
- **WHEN** proposal 2 is dropped and `## Contracts` holds `**#1, #2 Data: topics**` and its table
- **THEN** the pruned body holds `**#1 Data: topics**` and the same table

#### Scenario: No-contract line
- **WHEN** proposal 2 is dropped and `## Contracts` holds `No contract: #2, #4.`
- **THEN** the pruned body holds `No contract: #4.`

#### Scenario: Blank prune result
- **WHEN** proposal 2 is dropped and `## Contracts` holds only `No contract: #2.`
- **THEN** the skill sends no Contracts call
- **AND** `preplan_check` lists `#2` in `contractStale`

#### Scenario: Rework changes a shape
- **WHEN** a rework changes the URL of the endpoint of proposal 1
- **THEN** the pruned body holds the new URL in the block of proposal 1

### Requirement: Contract gate before the handoff
Step 4 SHALL go to Step 5 or to the soft gate only when `preplan_check` returns `contractChecked` as true and `contractMissing` as `(none)`, and SHALL go back to Step 3 when `contractMissing` lists 1 or more `#` values.

- The first matching route row applies, so the cut question comes first.
- `contractStale` routes nothing. The skill tells the user its ids in one line.

#### Scenario: Missing contract answer
- **WHEN** `final` is set, 1 proposal is live, `## Flows` has an entry and `contractMissing` lists `#3`
- **THEN** the skill goes back to Step 3
- **AND** the skill tells the user that proposal 3 has no contract answer, then asks about it

#### Scenario: Each contract answer present
- **WHEN** `final` is set, 1 proposal is live, `## Flows` has an entry, `contractMissing` is `(none)` and `emptySections` is `(none)`
- **THEN** the skill goes to Step 5

#### Scenario: Empty sections remain
- **WHEN** `final` is set, 1 proposal is live, `## Flows` has an entry, `contractMissing` is `(none)` and `emptySections` lists `## Risk if wrong`
- **THEN** the skill goes to the soft gate

#### Scenario: Cut question first
- **WHEN** `final` is set, 2 proposals are live, the file has no `Smallest cut:` line and `contractMissing` lists `#2`
- **THEN** the skill goes to Step 3 with the cut question

#### Scenario: Stale ids
- **WHEN** `contractStale` lists `#5`
- **THEN** the skill prints one line that names `#5`
- **AND** the route is the same as with `contractStale` `(none)`

### Requirement: Contract check that did not run
When `preplan_check` returns `contractChecked` as false, the skill SHALL repair the cause that `next` names with tool calls, SHALL call `preplan_check` once more, and SHALL go to the cancel step when `contractChecked` is still false.

#### Scenario: Open fence at the check
- **WHEN** `final` is set, 1 proposal is live, `## Flows` has an entry and `preplan_check` returns `contractChecked` false because a code fence is still open
- **THEN** the skill runs the open-fence repair and calls `preplan_check` again
- **AND** the skill does not go to Step 5 or the soft gate while `contractChecked` is false

### Requirement: Topic card in the dialogue
The preplan skill SHALL call `dashboard_card` with `topic` at the end of Step 2, after the write of the status `ready for plan` or `paused`, and after a failed Working notes delete in Step 5. The skill SHALL NOT make a card call in a guardrail check. A card call MUST NOT change the topic file.

Order of the card calls in a dialogue:

```mermaid
sequenceDiagram
  participant S as preplan skill
  participant P as plan_support
  participant T as dashboard_card
  S->>P: preplan_context
  S->>T: topic
  loop each guardrail check
    S->>P: preplan_check
  end
  S->>P: preplan_write with topicStatus
  S->>T: topic, final true
```

#### Scenario: Dialogue starts
- **WHEN** Step 2 ends with no error
- **THEN** the skill calls `dashboard_card` with `topic` before the first question

#### Scenario: Guardrail check ends
- **WHEN** `preplan_check` returns a result that the route table uses
- **THEN** the skill makes no card call

#### Scenario: Check that needs a repair
- **WHEN** `contractChecked` is false and the skill repairs the cause
- **THEN** the skill makes no card call after either `preplan_check` call

#### Scenario: Topic ready
- **WHEN** the write of the status `ready for plan` returns no error
- **THEN** the skill calls `dashboard_card` with `topic` and `final` true before the handoff question

#### Scenario: Handoff question again
- **WHEN** the skill asks the handoff question again after the OpenSpec check
- **THEN** the skill makes no card call

#### Scenario: Cancel in the dialogue
- **WHEN** the user cancels in Step 3 or Step 4
- **THEN** the skill writes the status `paused`, then calls `dashboard_card` with `topic` and `final` true

#### Scenario: Paused write fails
- **WHEN** the write of the status `paused` returns an error
- **THEN** the skill prints the error's `## Do this` text, then calls `dashboard_card` with `topic` and `final` true

#### Scenario: Guardrail check fails
- **WHEN** `preplan_check` returns an error
- **THEN** the skill makes no card call for that pass

#### Scenario: No dialogue
- **WHEN** the skill ends before the end of Step 2
- **THEN** the skill makes no card call
- **AND** it prints `Topic card: not shown, the dialogue did not start.`

### Requirement: Text card of a topic
When the `next` of a card result starts with `This client shows no card`, the preplan skill SHALL print the `text` field unchanged in a code block and SHALL keep the later card calls.

#### Scenario: Client shows no card
- **WHEN** the `next` of a card result starts with `This client shows no card`
- **THEN** the skill prints the `text` field unchanged, in a code block
- **AND** the skill calls `dashboard_card` again at the next card point of the topic

### Requirement: Card failures never stop preplan
A `dashboard_card` error MUST NOT stop the dialogue, MUST NOT start the cancel step and MUST NOT change the topic status. The skill SHALL print one warning line at the first card error of the run and nothing at a later card error.

#### Scenario: First card error
- **WHEN** `dashboard_card` returns an error for the first time in Step 2, Step 4, Step 5 or the cancel step
- **THEN** the skill prints `Warning: topic card not shown — ` and the first line of the error, at most 200 characters, in a code span
- **AND** the skill continues with the same step

#### Scenario: Card fails again
- **WHEN** `dashboard_card` returns an error and an earlier card call of the run failed
- **THEN** the skill prints no warning
- **AND** the skill continues with the same step

### Requirement: Next-step message at the handoff
When the topic file is ready for plan and the user does not start plan, the preplan skill SHALL print the message below one time, as its last text for this topic file. It SHALL NOT print the message when the user starts a new idea with the name of this same topic, because the new run opens this file again.

```text
Topic file ready: <path>
This is not an implementation plan. It does not lock all technical decisions.
Next: /sdlc:plan "<path>"
Then: /sdlc:ship --plan <plan file that plan writes>
Do not give this topic file to /sdlc:ship or /sdlc:execute. Both stop.
```

#### Scenario: Stop
- **WHEN** the user picks Stop at the handoff
- **THEN** the skill prints the message and ends

#### Scenario: New idea
- **WHEN** the user picks Start a new idea and answers `export flow`
- **THEN** the skill prints the message for this topic file before it runs `/sdlc:preplan export flow`

#### Scenario: New idea with the same topic
- **WHEN** the user picks Start a new idea and answers with the name of this topic
- **THEN** the skill does not print the message
- **AND** the new run sets the topic file to `in progress`

#### Scenario: New idea cancelled
- **WHEN** the user picks Start a new idea and cancels the topic question
- **THEN** the skill prints the message and ends
- **AND** the topic file keeps the status `ready for plan`

#### Scenario: Plan starts
- **WHEN** the user picks Start plan now
- **THEN** the skill does not print the message

#### Scenario: Cancel before the file is ready
- **WHEN** the user cancels during a question and the status becomes `paused`
- **THEN** the skill does not print the message

### Requirement: Working notes in the dialogue
The preplan skill SHALL write each note to the `## Working notes` section of the topic file before it asks the next question or reads more code. A note SHALL be one bullet `- <tag>: <text>` with the tag `idea:`, `finding:`, `draft:` or `check in progress:`. The skill SHALL remove a note when its content moves to a final section. Step 5 SHALL delete the section before the `ready for plan` write.

#### Scenario: New topic file
- **WHEN** `preplan_context` returns `preplanCreated` true and the user gave an argument
- **THEN** the skill writes the argument as an `idea:` note before the first question

#### Scenario: Existing file with notes
- **WHEN** Step 2 reads a file that holds Working notes
- **THEN** the skill lists the notes as not checked before the first question

#### Scenario: Topic ready
- **WHEN** Step 5 starts
- **THEN** the skill deletes the Working notes section, then writes the status `ready for plan`

#### Scenario: Delete fails
- **WHEN** the Working notes delete in Step 5 returns an error
- **THEN** the skill makes no `ready for plan` write
- **AND** the status stays `in progress`
- **AND** the skill shows the end card, then stops

### Requirement: Answer written at once
The preplan skill SHALL write the `## Decisions` section after each answer to a warning question, before the next question.

#### Scenario: User keeps a proposal with a warning
- **WHEN** the user answers a warning question
- **THEN** the skill writes the Decisions section with the answer before it asks the next question

### Requirement: Topic file link
The preplan skill SHALL print `Topic file: [<base name>](<preplanFile>)` once in each run, after `preplan_context` returns with no error and before Step 2.

#### Scenario: Step 1 success
- **WHEN** `preplan_context` returns the topic file path
- **THEN** the skill prints the link line once

#### Scenario: Step 1 error
- **WHEN** `preplan_context` returns an error
- **THEN** the skill prints no link line

### Requirement: Planned topic file read again
When a new preplan run reads a topic file with the status `planned`, Step 2 SHALL set the status `in progress`. Preplan SHALL NOT write the status `planned`.

#### Scenario: Planned file
- **WHEN** the topic file has `**Status:** planned` and a new run reaches Step 2
- **THEN** the skill writes the status `in progress`
- **AND** the Plan line stays

### Requirement: Research offer in the dialogue
In Step 3, when an answer needs outside facts, preplan SHALL offer a research run before it writes the section. On yes it SHALL call `Skill(sdlc:research, "--caller preplan:<topic> --topic \"<t>\" --question \"<q>\" --context \"<preplanFile>\"")` in the same session.

```mermaid
sequenceDiagram
  participant U as user
  participant P as preplan skill
  participant R as research skill
  participant T as plan_support tool
  U->>P: answer that needs outside facts
  P->>U: offer a research run
  U-->>P: yes
  P->>R: Skill(sdlc:research, --caller preplan:TOPIC ...)
  R-->>P: return lines
  P->>T: preplan_write, in the write order of the reply
  P->>U: Summary text, then the next question
```

#### Scenario: Context of the call
- **WHEN** preplan starts a research run for the topic file `.sdlc-v2/preplan/2026-12-20-auth.md`
- **THEN** the call holds `--context ".sdlc-v2/preplan/2026-12-20-auth.md"`
- **AND** the call holds `--caller preplan:<topic>`

#### Scenario: Offer after a compaction
- **WHEN** a compaction stops preplan after the research run and before the write
- **AND** the user gives the same answer again
- **THEN** the new call sends the same `--topic`
- **AND** the research folder holds one file of the topic

### Requirement: Research topic reuse in preplan
A later research offer for the same answer SHALL send the same `--topic`. The research skill continues the newest file of the topic and starts no second file.

#### Scenario: Second offer for one answer
- **WHEN** preplan offers research again for the same answer
- **AND** the user says yes
- **THEN** the call sends the same `--topic` as the first call
- **AND** the research skill continues the newest file of the topic

#### Scenario: Paused bullet with no research file
- **WHEN** a `Research paused:` bullet names a research file that is gone
- **AND** the user answers the bullet with a research run
- **THEN** preplan starts a new research run with the same topic

### Requirement: Research reply routes in preplan
Preplan SHALL route each research return line to one preplan action. The scenarios of this requirement give the action for each return line.

#### Scenario: Research file line
- **WHEN** the reply has the line `Research file: <path>`
- **THEN** preplan keeps the path

#### Scenario: Topic line
- **WHEN** the reply has the line `Topic: <topic>`
- **THEN** preplan keeps the topic

#### Scenario: Complete with no gaps
- **WHEN** the research reply has `Status: complete`
- **AND** the reply has `Gaps: 0`
- **THEN** the Reason cell of the supported row ends with `Research: <path>.` before any check note

#### Scenario: Partial reply
- **WHEN** the research reply has `Status: partial`
- **THEN** preplan writes `Research: <path>.` at the end of the Reason cell of the supported row
- **AND** the note comes before any `Kept with warning:` or `Dropped by:` note

#### Scenario: Paused reply
- **WHEN** the research reply has `Status: paused`
- **THEN** preplan prints `Research <topic>: paused.`
- **AND** `## Open questions` holds `Research paused: <path>, topic "<topic>".`
- **AND** preplan writes the section with no `Research:` note

#### Scenario: Reply with gaps
- **WHEN** the research reply has `Gaps: 2`
- **THEN** preplan prints `Research <topic>: 2 gaps.`
- **AND** `## Open questions` holds `Research gaps: 2 in <path>.` in place of an earlier bullet with the same path

#### Scenario: Reply with no gaps
- **WHEN** the research reply has `Gaps: 0`
- **THEN** preplan removes the `Research gaps:` bullet with the same path

#### Scenario: Summary line
- **WHEN** the reply has the line `Summary: <text>`
- **THEN** preplan prints the text before the next question

#### Scenario: Resume line
- **WHEN** the reply has the line `Resume: <command>`
- **THEN** preplan prints the command

#### Scenario: Worker lines
- **WHEN** the reply has a `Workers failed: <ids>` line or a `Workers not stopped: <ids>` line
- **THEN** preplan prints `Research <topic>: ` and the line as it is

#### Scenario: Research error
- **WHEN** the research reply is one `Research error:` line
- **THEN** preplan prints the line
- **AND** preplan writes the section with no `Research:` note

#### Scenario: No return lines
- **WHEN** the research run returns no lines
- **THEN** preplan prints `Research returned no result.`
- **AND** preplan writes the section with no `Research:` note

### Requirement: Research write order in preplan
Preplan SHALL write the result of one research reply in a fixed call order, each call one `preplan_write` call. The same order SHALL apply to a retry and to a run after a resume of preplan.

#### Scenario: Paused write order
- **WHEN** the research reply has `Status: paused`
- **THEN** call 1 writes `section: "Open questions"` with the `Research paused:` bullet
- **AND** call 2 writes the section of the answer with no note

#### Scenario: Write order with gaps
- **WHEN** the research reply is `complete` or `partial` with gaps above 0
- **THEN** call 1 writes `section: "Open questions"` with the `Research gaps:` bullet
- **AND** call 2 writes the `## Decisions` body with the `Research:` note
- **AND** a `## Contracts` change is call 3

#### Scenario: Write order with no gaps
- **WHEN** the research reply is `complete` or `partial` with no gaps
- **THEN** call 1 writes the `## Decisions` body with the `Research:` note
- **AND** call 2 writes the other changed section, if one exists

#### Scenario: Second call fails
- **WHEN** call 2 fails
- **THEN** the bullet of call 1 stays
- **AND** the Step 3 gap order asks the bullet
- **AND** the answer to the bullet writes the row again

#### Scenario: Write order after a resume
- **WHEN** preplan resumes and writes a research reply again
- **THEN** preplan uses the same call order

### Requirement: Research bullets in the topic file
Preplan SHALL keep at most one `Research gaps:` bullet for each research file path. It SHALL add, replace or remove the `Research paused:` and `Research gaps:` bullets by the event that the scenarios name. `preplan_write` SHALL accept the note and both bullets with no rule change.

#### Scenario: Paused reply adds a bullet
- **WHEN** a reply has `Status: paused`
- **THEN** preplan adds the `Research paused:` bullet
- **AND** the `Research gaps:` bullet stays

#### Scenario: New gap count
- **WHEN** `## Open questions` holds `Research gaps: 2 in <path>.`
- **AND** a new reply for the same path has `Gaps: 1`
- **THEN** `## Open questions` holds `Research gaps: 1 in <path>.`
- **AND** `## Open questions` holds no other `Research gaps:` bullet for the path
- **AND** the `Research paused:` bullet for the path is removed

#### Scenario: Reply with no gaps removes both bullets
- **WHEN** a reply for the same path has `Gaps: 0`
- **THEN** preplan removes the `Research paused:` bullet
- **AND** preplan removes the `Research gaps:` bullet

#### Scenario: User answers a bullet
- **WHEN** the user answers a research bullet in Step 3
- **THEN** preplan removes the `Research paused:` bullet
- **AND** preplan removes the `Research gaps:` bullet

#### Scenario: New run on the same topic
- **WHEN** a new research run on the same topic returns
- **THEN** preplan removes the `Research paused:` bullet
- **AND** the reply of that run replaces the `Research gaps:` bullet

#### Scenario: Research run outside preplan
- **WHEN** a later `/sdlc:research` run outside preplan ends
- **THEN** the `Research paused:` bullet stays
- **AND** the `Research gaps:` bullet stays

### Requirement: Research bullets in the gap order and checks
The Step 3 gap order SHALL ask a `Research paused:` or `Research gaps:` bullet after the earlier gaps. Step 4 SHALL keep the `Research:` note and add its check notes after it.

#### Scenario: Gap order
- **WHEN** `## Open questions` holds an earlier gap and a `Research gaps:` bullet
- **THEN** Step 3 asks the earlier gap first

#### Scenario: Check notes after the research note
- **WHEN** Step 4 adds a check note to a row with a `Research:` note
- **THEN** the `Research:` note stays
- **AND** the check note comes after the `Research:` note

### Requirement: Sub-agent exception for research workers
Preplan SHALL start no sub-agents, with one exception: the workers of the research skill, which run in the foreground inside the research run.

#### Scenario: Research run inside preplan
- **WHEN** preplan starts a research run
- **THEN** the research workers run as foreground Agent calls
- **AND** preplan itself starts no other sub-agent
