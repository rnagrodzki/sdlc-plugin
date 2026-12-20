## ADDED Requirements

### Requirement: Done marker plan phase
For `done`, the history record SHALL hold `phases` with one entry `{"name": "plan", "duration_ms": <duration_ms of the row>, "wait_ms": <wait time>}`. The wait time SHALL come from the wait log for the `sessionId` of the plan state, from `started_at` to `last_modified_at`.

#### Scenario: Done row with a phase
- **WHEN** `done` runs for a plan of 3600000 ms with 900000 ms of closed waits of its session
- **THEN** the `runs.jsonl` row holds `"phases": [{"name": "plan", "duration_ms": 3600000, "wait_ms": 900000}]`

#### Scenario: Row write fails
- **WHEN** `done` runs
- **AND** the `runs.jsonl` write fails
- **THEN** `warnings` holds `plan timing not saved to history: <cause>`
- **AND** the output has `ok: true`

### Requirement: Plan wait time rule
The wait time SHALL count each moment of the window one time, when at least one wait record of the session covers it. A gap between a `session-end` line and the next `session-start` line in the same repository SHALL count as a wait.

#### Scenario: Two waits that overlap
- **WHEN** a question waits from 10:00 to 10:10
- **AND** a permission waits from 10:05 to 10:15
- **THEN** `wait_ms` is 15 minutes

#### Scenario: Gap between sessions
- **WHEN** a `session-end` line is at 11:00
- **AND** the next `session-start` line in the same repository is at 11:30
- **THEN** `wait_ms` is 30 minutes

#### Scenario: Session end with no later start
- **WHEN** a `session-end` line is at 11:00
- **AND** no later `session-start` line exists
- **AND** the window ends at 11:20
- **THEN** `wait_ms` is 20 minutes

#### Scenario: Wait of another session
- **WHEN** the only wait in the window has another session id
- **THEN** `wait_ms` is 0

### Requirement: Plan wait time inputs
The `plan` phase SHALL hold `wait_ms` only when the plan state has a session id, both times parse and the wait log is read. An absent input SHALL never stop the `done` marker.

#### Scenario: All inputs present
- **WHEN** the plan state has a session id and both times
- **AND** the wait log is read
- **THEN** the phase holds `wait_ms`
- **AND** `warnings` holds no wait warning

#### Scenario: No session id
- **WHEN** the plan state has no session id
- **THEN** the phase has no `wait_ms`
- **AND** `warnings` holds no wait warning

#### Scenario: Time that does not parse
- **WHEN** `started_at` of the plan state does not parse
- **THEN** the phase has no `wait_ms`
- **AND** `warnings` holds no wait warning

#### Scenario: Wait log not read
- **WHEN** `done` runs
- **AND** the wait log cannot be read
- **THEN** the row holds the `plan` phase with no `wait_ms`
- **AND** `warnings` holds `Plan wait time not saved: the wait log cannot be read.`
- **AND** the output has `ok: true`

#### Scenario: Session id that is not text
- **WHEN** `sessionId` of the plan state is a number
- **THEN** the phase has no `wait_ms`
- **AND** `warnings` holds `Plan wait time not saved: the run state session id is not text.`
