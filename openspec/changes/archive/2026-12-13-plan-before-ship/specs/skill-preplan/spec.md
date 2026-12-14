# Spec Delta

## ADDED Requirements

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
