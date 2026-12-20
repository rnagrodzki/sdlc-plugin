## REMOVED Requirements

### Requirement: Step card at each ship step
**Reason**: The live start card already shows each step. The step card repeated that data at each step.
**Migration**: The milestone card after execute, review and pr replaces it.

## ADDED Requirements

### Requirement: Milestone card after execute, review and pr
In a run that this invocation started, after item 7d `complete-step` with success of the step `execute`, `review` or `pr`, the ship skill SHALL call `dashboard_card` with `runId` and `snapshot` true. No other step SHALL get a middle card. A resume SHALL make no milestone card call.

#### Scenario: Execute step succeeds
- **WHEN** the step `execute` completes with success
- **THEN** the skill calls `dashboard_card` with `runId` and `snapshot` true

#### Scenario: Commit step
- **WHEN** the step `commit` starts or ends
- **THEN** the skill makes no card call

#### Scenario: Step fails
- **WHEN** a step fails
- **THEN** the skill makes no milestone card call
- **AND** the end card follows the failure route

#### Scenario: Review completes a second time
- **WHEN** the user re-runs review and it completes with success again
- **THEN** the skill calls `dashboard_card` with `snapshot` true again

#### Scenario: Resume
- **WHEN** ship runs with `--resume` or an auto-detected resume
- **THEN** the skill makes no milestone card call
