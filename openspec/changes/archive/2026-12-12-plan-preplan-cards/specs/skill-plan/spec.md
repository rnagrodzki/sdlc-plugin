# Spec Delta

## ADDED Requirements

### Requirement: Run card for a plan run
The plan skill SHALL call `dashboard_card` with the `runId` of the run after the step 0 checkpoint, after the step 3 checkpoint, after each review round record, and at each exit after the start card. Each call SHALL come after the state write that it shows.

Order of the card calls in a plan run:

```mermaid
sequenceDiagram
  participant S as plan skill
  participant T as dashboard_card
  S->>T: runId (after checkpoint 0)
  S->>T: runId, snapshot true (after checkpoint 3)
  loop each review round
    S->>T: runId, snapshot true (after the round record)
  end
  S->>T: runId, final true (after the done or stopped marker)
```

#### Scenario: Plan run with two review rounds
- **WHEN** a plan run has 2 review rounds and ends with the done marker
- **THEN** the skill calls `dashboard_card` 5 times: 1 start card, 3 calls with `snapshot` true, and 1 call with `final` true

#### Scenario: Lightweight plan
- **WHEN** the plan skips the review loop
- **THEN** the skill shows the start card, the draft card and the end card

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
- **THEN** the skill shows no round card

#### Scenario: Run state gone
- **WHEN** a tool call returns `plan run <runId> not found` and a new plan starts
- **THEN** the skill prints `Run card: the old run gets no end card. The new run gets its own cards.`

### Requirement: Text card of a plan run
When the `next` of a card result starts with `This client shows no card`, the plan skill SHALL print the `text` field unchanged in a code block and SHALL keep the later card calls. The skill MUST NOT start the dashboard for the card.

#### Scenario: Client shows no card
- **WHEN** the `next` of a card result starts with `This client shows no card`
- **THEN** the skill prints the `text` field unchanged, in a code block
- **AND** the skill calls `dashboard_card` again at the next card point
- **AND** the skill makes no `dashboard` `ensure` call

#### Scenario: Long text card
- **WHEN** the `text` field has more than 80 lines
- **THEN** the skill prints its first 80 lines, then `(card text cut at 80 lines).`

### Requirement: Run card after a compaction
After a context compaction, the plan skill SHALL NOT show a second start card for the same run, and SHALL make each later card call.

#### Scenario: Compaction at checkpoint 0
- **WHEN** the run resumes at checkpoint 0 and the skill cannot tell that the start card was shown
- **THEN** the skill makes no start card call
- **AND** it prints `Run card: start card not shown after a compaction.`

#### Scenario: Compaction at a later checkpoint
- **WHEN** the run resumes at checkpoint 5
- **THEN** the skill makes no start card call and prints no line about it
- **AND** it shows the card of each later review round and the end card

### Requirement: Card failures never stop the plan
A `dashboard_card` error MUST NOT stop the plan run and MUST NOT count as a gate try. The skill SHALL print one warning line at the first card error of the run and nothing at a later card error.

#### Scenario: First card error
- **WHEN** `dashboard_card` returns an error for the first time in the run
- **THEN** the skill prints `Warning: run card not shown — ` and the first line of the error, at most 200 characters, in a code span
- **AND** the run continues with the same step

#### Scenario: Card fails again
- **WHEN** `dashboard_card` returns an error and an earlier card call of the run failed
- **THEN** the skill prints no warning
- **AND** the run continues with the same step
