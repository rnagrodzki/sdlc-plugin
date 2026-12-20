## MODIFIED Requirements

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

## ADDED Requirements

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
