# Spec Delta

## ADDED Requirements

### Requirement: Topic card in the dialogue
The preplan skill SHALL call `dashboard_card` with `topic` at the end of Step 2, once in each guardrail check pass, and after the write of the status `ready for plan` or `paused`. A card call MUST NOT change the topic file.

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
    S->>T: topic, snapshot true
  end
  S->>P: preplan_write with topicStatus
  S->>T: topic, final true
```

#### Scenario: Dialogue starts
- **WHEN** Step 2 ends with no error
- **THEN** the skill calls `dashboard_card` with `topic` before the first question

#### Scenario: Guardrail check ends
- **WHEN** `preplan_check` returns a result that the route table uses
- **THEN** the skill reads the topic file again, then calls `dashboard_card` with `topic` and `snapshot` true

#### Scenario: Check that needs a repair
- **WHEN** `contractChecked` is false and the skill repairs the cause
- **THEN** the skill shows one check card only, after the second `preplan_check` call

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
- **THEN** the skill shows no check card for that pass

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
