## ADDED Requirements

### Requirement: Research question in Step 1
For a requirement that needs outside facts, Step 1 SHALL ask one AskUserQuestion with the options **Run research (Recommended)** and **Skip**, after the explorers return. On **Run research** it SHALL call `Skill(sdlc:research, "--caller plan:<runId> --topic \"<t>\" --question \"<q>\"")`.

```mermaid
sequenceDiagram
  participant U as user
  participant P as plan skill
  participant R as research skill
  participant T as plan_support tool
  P->>U: Run research or Skip
  U-->>P: Run research
  P->>T: evidence_record, D item
  P->>R: Skill(sdlc:research, --caller plan:RUNID ...)
  R-->>P: return lines
  P->>T: evidence_record, RS item
```

#### Scenario: Auto run
- **WHEN** `/sdlc:plan --auto` reaches a requirement that needs outside facts
- **THEN** Step 1 asks no question
- **AND** the research run starts
- **AND** the plan file has a `## Deviations & assumptions` row with `asked=no` that names the topic

#### Scenario: Skip
- **WHEN** the user answers **Skip**
- **THEN** no research run starts
- **AND** the requirement is listed as not researched

#### Scenario: Free text answer
- **WHEN** the user answers the research question with free text
- **THEN** Step 1 asks the question again

#### Scenario: Answer recorded
- **WHEN** the user answers the research question
- **THEN** Step 1 records the answer as one `D<n>` item

### Requirement: Research question text and caller
The research question SHALL restate the topic, the question, the sub-question count and the worker cap. The `--caller` value SHALL be the literal `plan:<runId>`, with `runId` from `plan_prepare`.

#### Scenario: Question text
- **WHEN** Step 1 asks the research question
- **THEN** the question text names the topic, the question, the sub-question count and the worker cap

#### Scenario: Caller value
- **WHEN** plan starts a research run in the run `plan-main-20261220T100000Z`
- **THEN** the call holds `--caller plan:plan-main-20261220T100000Z`
- **AND** no user text or requirement text fills the caller value

### Requirement: Research evidence item
Step 1 SHALL record one `main` evidence item `RS<n>` for each research reply, in its own `evidence_record` call. The item SHALL hold the question as `summary`, the research file path as `ref`, and the topic, status and gap count in `body`. The scenarios give the status and the Step 2 use for each reply.

```json
{"id": "RS1", "summary": "Which OAuth scopes does the API need?", "ref": ".sdlc-v2/research/2026-12-20-oauth-scopes.md", "body": "topic: oauth scopes; status: partial; gaps: 1"}
```

#### Scenario: Partial reply
- **WHEN** the research reply has `Status: partial`
- **AND** the reply has `Gaps: 1`
- **THEN** the `RS<n>` body holds `status: partial`
- **AND** the `RS<n>` body holds `gaps: 1`
- **AND** Step 2 lists the gap as an open risk

#### Scenario: Complete reply
- **WHEN** the research reply has `Status: complete`
- **THEN** the `RS<n>` item has status complete
- **AND** the Research Findings of Step 2 cite the research file

#### Scenario: Paused reply
- **WHEN** the research reply has `Status: paused`
- **THEN** the `RS<n>` item has status paused
- **AND** Step 2 lists the requirement as not researched
- **AND** plan shows the `Resume:` line to the user

#### Scenario: Failed workers
- **WHEN** the research reply has a `Workers failed:` line or a `Workers not stopped:` line
- **THEN** the `RS<n>` body holds the line
- **AND** Step 2 lists the failed sub-questions as open risks

#### Scenario: Research error
- **WHEN** the research reply is one `Research error:` line
- **THEN** the `RS<n>` item has status error
- **AND** Step 2 lists the requirement as not researched

#### Scenario: No reply lines
- **WHEN** the research run returns no lines
- **THEN** the `RS<n>` item has status error
- **AND** Step 2 lists the requirement as not researched

### Requirement: Research resume in plan
On resume at Step 1, plan SHALL reuse each `RS<n>` topic of the `evidence_digest` index and start no second research run for it. For a `D<n>` item that approves a run and has no `RS<n>` item, plan SHALL start research again with the same `--topic`.

#### Scenario: Compaction before the RS write
- **WHEN** a compaction stops plan after the research start and before the `RS<n>` write
- **THEN** the resumed run starts research with the same `--topic`
- **AND** the research folder holds one file of the topic

#### Scenario: RS item exists
- **WHEN** the resumed run finds an `RS<n>` item for the topic
- **THEN** no research run starts for the topic

### Requirement: Research items are not requirements
Plan SHALL leave the `RS<n>` items out of `{REQUIREMENTS_SUMMARY}` and `{REQUIREMENTS_CHECKLIST}`. It SHALL read a topic-file `Research: <path>.` note as a source of its row, not as a requirement.

#### Scenario: Requirements summary
- **WHEN** the evidence holds `R1`, `R2` and `RS1`
- **THEN** `{REQUIREMENTS_SUMMARY}` holds the lines of `R1` and `R2` only

#### Scenario: Research note in a topic file
- **WHEN** a topic file row has the Reason cell `Fast login. Research: .sdlc-v2/research/2026-12-20-x.md.`
- **THEN** Step 1 records no R-item for the note

#### Scenario: Paused bullet in a topic file
- **WHEN** a topic file holds the bullet `Research paused: <path>, topic "<topic>".`
- **THEN** Step 1 reads the bullet as an open question for Structured discovery
- **AND** the answer can start a research run with the same topic

#### Scenario: Gaps bullet in a topic file
- **WHEN** a topic file holds the bullet `Research gaps: <n> in <path>.`
- **THEN** Step 1 reads the bullet as an open question for Structured discovery
- **AND** the answer accepts the gaps as open risks or starts a research run
