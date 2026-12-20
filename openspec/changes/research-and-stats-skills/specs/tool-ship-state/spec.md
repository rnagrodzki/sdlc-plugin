## ADDED Requirements

### Requirement: History row phases and issues
`history_record` with skill `ship` SHALL add one `phases` entry for each timed ship step, and `issues` when the run has a review. A failed build of these fields SHALL add one warning and SHALL still write the row.

- A phase holds `name`, the ship step name, and `duration_ms`, the step `completedAt` minus `startedAt`.
- `issues.found` is the review ledger total. `issues.fixed` is the review ledger fixed count. `issues.left_open` is the total minus the fixed count.

#### Scenario: Ship row with phases and issues
- **WHEN** the `execute` step of a ship run took 4200000 ms with 300000 ms of waits
- **AND** the review found 52 issues and fixed 44
- **AND** `history_record` runs
- **THEN** the row holds `"phases": [{"name": "execute", "duration_ms": 4200000, "wait_ms": 300000}]`
- **AND** the row holds `"issues": {"found": 52, "fixed": 44, "left_open": 8}`

#### Scenario: Run with no review
- **WHEN** `history_record` runs for a ship run with no review step
- **THEN** the row has no `issues` field

#### Scenario: Step with no end time
- **WHEN** a ship step has a start time and no end time
- **THEN** the row has no phase for that step

#### Scenario: No ship state file
- **WHEN** `history_record` runs for a ship run with no ship state file
- **THEN** the row has no `phases` and no `issues`
- **AND** `warnings` is empty

#### Scenario: First fail row
- **WHEN** `history_record` writes the first `fail` row of a ship run
- **THEN** the row has no `phases` and no `issues`
- **AND** `warnings` is empty

### Requirement: Ship phase wait time
Each phase SHALL hold `wait_ms`, the wait time of the step window for the `sessionId` of the ship state. The wait rule SHALL be the wait rule of the `plan` phase of `plan_mark`.

#### Scenario: Wait log cannot be read
- **WHEN** the wait log cannot be read for two steps
- **THEN** those phases have no `wait_ms`
- **AND** `warnings` holds `Ship wait time not saved: the wait log cannot be read.` one time for the row

### Requirement: Ship state read failure in a history row
When the ship state read fails, `history_record` SHALL write the row with no `phases` and no `issues`. The warning SHALL be `Run fields not added to the history row: <cause>.`, with the cause masked and cut to 500 characters.

#### Scenario: State read fails
- **WHEN** the ship state read fails with a cause that holds a `ghp_` token
- **THEN** the row is written with no `phases` and no `issues`
- **AND** `warnings` holds `Run fields not added to the history row: <cause>.` with the token masked

#### Scenario: Long cause
- **WHEN** the ship state read fails with a cause of 600 characters
- **THEN** the cause in the warning has 500 characters
