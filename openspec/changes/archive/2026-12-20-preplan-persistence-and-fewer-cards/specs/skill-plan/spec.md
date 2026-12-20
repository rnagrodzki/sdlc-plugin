## MODIFIED Requirements

### Requirement: Run card for a plan run
The plan skill SHALL call `dashboard_card` with the `runId` of the run after the step 0 checkpoint, and at each exit after the start card. The skill SHALL NOT make a card call after the step 3 checkpoint or after a review round record. Each call SHALL come after the state write that it shows.

Order of the card calls in a plan run:

```mermaid
sequenceDiagram
  participant S as plan skill
  participant T as dashboard_card
  S->>T: runId (after checkpoint 0)
  S->>T: runId, final true (after the done or stopped marker)
```

#### Scenario: Plan run with two review rounds
- **WHEN** a plan run has 2 review rounds and ends with the done marker
- **THEN** the skill calls `dashboard_card` 2 times: 1 start card and 1 call with `final` true

#### Scenario: Lightweight plan
- **WHEN** the plan skips the review loop
- **THEN** the skill shows the start card and the end card

#### Scenario: User stop
- **WHEN** the user picks Stop and the start card came before
- **THEN** the skill calls `dashboard_card` with `final` true after the `stopped` marker and after the stop of the explorers
- **AND** it then prints the plan path and the step

#### Scenario: Error after the start card
- **WHEN** the run ends with an error after the start card
- **THEN** the skill calls `dashboard_card` with `final` true before it prints the error

#### Scenario: OpenSpec files fail
- **WHEN** the skill stops with no handoff because `openspec_instructions` or `openspec_stage` fails, or because `openspec_stage` refuses the change name 3 times
- **THEN** the skill calls `dashboard_card` with `final` true before it prints the error

#### Scenario: Split question with no question tool
- **WHEN** the requirements need a split and AskUserQuestion is not available
- **THEN** the skill calls `dashboard_card` with `final` true before it reports the proposed split

#### Scenario: Run ends before the start card
- **WHEN** the run ends before the step 0 checkpoint
- **THEN** the skill makes no card call
- **AND** it prints `Run card: not shown, the run did not start.`

#### Scenario: Rejected handoff
- **WHEN** the user rejects the handoff with feedback
- **THEN** the skill makes no card call
- **AND** it prints `Run card: not updated after the handoff.`

#### Scenario: Run state gone at a round record
- **WHEN** the round record call returns `plan run <runId> not found`
- **THEN** the skill makes no card call

#### Scenario: Review round recorded
- **WHEN** the skill makes a review round record call
- **THEN** the skill makes no card call

#### Scenario: Run state gone
- **WHEN** a tool call returns `plan run <runId> not found` and a new plan starts
- **THEN** the skill prints `Run card: the old run gets no end card. The new run gets its own cards.`

### Requirement: Run card after a compaction
After a context compaction, the plan skill SHALL NOT show a second start card for the same run, and SHALL make the end card call.

#### Scenario: Compaction at checkpoint 0
- **WHEN** the run resumes at checkpoint 0 and the skill cannot tell that the start card was shown
- **THEN** the skill makes no start card call
- **AND** it prints `Run card: start card not shown after a compaction.`

#### Scenario: Compaction at a later checkpoint
- **WHEN** the run resumes at checkpoint 5
- **THEN** the skill makes no start card call and prints no line about it
- **AND** it shows the end card at the exit

## ADDED Requirements

### Requirement: Topic file record
When the requirements are one or more preplan topic files, the plan skill SHALL record them in Step 1 as the `main` evidence item `topic-files`. The item SHALL hold one line `<absolute path>\t<topic name>` for each file, in argument order. The topic name SHALL be the text after `# Preplan: ` on the first line. The plan SHALL skip the Working notes section and the Plan line of a topic file.

#### Scenario: Two topic files
- **WHEN** a plan starts from two topic files
- **THEN** the `topic-files` item has two lines, in argument order

#### Scenario: Requirements file that is not a topic file
- **WHEN** a plan starts from a file that is not a topic file
- **THEN** the skill records no `topic-files` item

### Requirement: Topic files marked planned
In Step 7, after `criticalDecisions` and before the `done` marker, the plan skill SHALL call `preplan_write` with `topicStatus: "planned"` and `planFile` set to the plan file path, once for each line of the `topic-files` item. A plan that stops or fails before these calls SHALL mark nothing. A failed mark SHALL NOT stop the plan.

#### Scenario: Plan done from two topic files
- **WHEN** a plan from two topic files reaches Step 7
- **THEN** each topic file has `**Status:** planned` and `**Plan:** <plan file path>`

#### Scenario: Mark fails
- **WHEN** one `preplan_write` call returns an error
- **THEN** the skill prints `Warning: topic <topic> not marked planned — <error text>.`, then the `## Do this` text of the error in a code block, and continues

#### Scenario: Record missing
- **WHEN** the `evidence_get` result lists the `topic-files` item under not found
- **THEN** the skill prints `Topic files not marked planned: no topic-files record.` and goes on to the `done` marker

#### Scenario: Record read fails
- **WHEN** the `evidence_get` call for the `topic-files` item returns an error
- **THEN** the skill prints `Topic files not marked planned: the topic-files record was not read — <error text>.` and goes on to the `done` marker

#### Scenario: Values shown as data
- **WHEN** a warning line holds a topic name, a path or an error text
- **THEN** the skill prints the value in a code span, at most 200 characters, with a token, key or password replaced by `***`

#### Scenario: Topic name picks another file
- **WHEN** the returned `preplanFile` differs from the recorded path
- **THEN** the skill prints `Warning: topic <topic> names <preplanFile>, not <path>.`

#### Scenario: Plan stops
- **WHEN** the user stops the plan before Step 7
- **THEN** no topic file changes
