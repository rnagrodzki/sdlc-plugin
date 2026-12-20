# hook-attention-records Specification

## Purpose
Records each open wait for a user answer (a question or a permission prompt) as a file, so the dashboard can show which runs wait for a person.

## Requirements

### Requirement: Wait record file
The system SHALL store each open wait as one JSON file under `.sdlc-v2/evidence/attention/` of the main worktree, with `version`, `kind` (`question` or `permission`), `sessionId`, `toolUseId` (question only), `branch`, `header`, `text`, and `askedAt` (RFC3339 UTC). `header` and `text` SHALL be redacted and capped at 120 characters.

#### Scenario: Question record
- **WHEN** session `s1` asks a question with tool use id `toolu_9` and header `Guardrail`
- **THEN** the file `.sdlc-v2/evidence/attention/s1-toolu_9.json` exists with `kind` `question` and `header` `Guardrail`

#### Scenario: Long text
- **WHEN** the question text has 300 characters
- **THEN** the stored `text` has at most 120 characters plus `…`

### Requirement: Question wait write
The `block-askuserquestion-auto` hook SHALL write a question record on every path that allows the question. An auto ship run that gets the deny output SHALL get no record. A write error SHALL not change the hook output or exit code.

#### Scenario: Auto ship run
- **WHEN** an auto ship run calls AskUserQuestion
- **THEN** the hook denies the call
- **AND** no record file exists

#### Scenario: Normal run
- **WHEN** a normal session calls AskUserQuestion
- **THEN** one question record exists for its tool use id

### Requirement: Permission wait write
The `record-permission-wait` hook SHALL write a `permission` record with header `Permission` for a `Notification` event of type `permission_prompt`. It SHALL ignore other notification types.

#### Scenario: Permission prompt
- **WHEN** a `Notification` event has `notification_type` `permission_prompt` and message `Claude needs your permission to use Bash`
- **THEN** `.sdlc-v2/evidence/attention/s1-permission.json` exists with `text` `Claude needs your permission to use Bash`

#### Scenario: Other notification
- **WHEN** a `Notification` event has type `idle_prompt`
- **THEN** no record is written

### Requirement: Wait close
The `close-permission-wait` hook SHALL delete the session permission record on `PostToolUse` and `PostToolUseFailure`. The `close-session-waits` hook SHALL delete every record of the session on `SessionEnd`. A delete of a missing file SHALL not be an error, and a delete error SHALL not change the hook output.

#### Scenario: Tool call ends
- **WHEN** a session with a permission record finishes a tool call
- **THEN** the permission record does not exist

#### Scenario: Session ends
- **WHEN** session `s1` ends with 2 records
- **THEN** no record of `s1` exists

### Requirement: Fast close hook
The `close-permission-wait` hook SHALL run as an async hook on every tool call. With no record, it SHALL do no write and SHALL return after one directory lookup.

#### Scenario: No record
- **WHEN** a tool call ends and the session has no permission record
- **THEN** the hook writes nothing
- **AND** the hook output is empty with exit code 0

### Requirement: Wait log file
The system SHALL keep a wait log at `<main-worktree>/.sdlc-v2/history/waits.jsonl`, one JSON line for each closed wait, session start and session end. A line SHALL hold no prompt text, no file name and no branch name.

#### Scenario: Closed question record
- **WHEN** session `s1` asked a question at 10:00
- **AND** the answer closes the wait at 10:10
- **THEN** `waits.jsonl` gets one line with `kind` `question`, `session` `s1`, `start` 10:00 and `end` 10:10

#### Scenario: Line with no private text
- **WHEN** the answer to a question closes the wait
- **THEN** the new line holds no prompt text
- **AND** the new line holds no file name
- **AND** the new line holds no branch name

### Requirement: Wait log line fields
Each wait log line SHALL hold `ts`, `kind`, `session` and `start`. Only a `question` line and a `permission` line SHALL hold `end`.

- `ts`, `start` and `end` are UTC RFC 3339 times, for example `2026-12-20T10:10:00Z`.
- `ts` is the write time.
- `start` is the asked time of a wait, or the event time.
- `kind` is `question`, `permission`, `session-start` or `session-end`.
- `session` is the session id as plain text, for example `s1`.

#### Scenario: Session start line
- **WHEN** a session starts at `2026-12-20T10:00:00Z` with the source `startup`
- **THEN** the `session-start` line has `start` `2026-12-20T10:00:00Z`
- **AND** the line has no `end`

#### Scenario: Write time
- **WHEN** the hook writes a `question` line at `2026-12-20T10:10:00Z`
- **THEN** the line has `ts` `2026-12-20T10:10:00Z`

### Requirement: Wait log read and append
An append SHALL make the history folder with mode 0755 when the folder is absent. A reader SHALL never fail on the content of the wait log.

#### Scenario: Append with no history folder
- **WHEN** `.sdlc-v2/history/` does not exist
- **AND** a wait closes
- **THEN** the history folder exists with mode 0755
- **AND** `waits.jsonl` holds one line

#### Scenario: Absent file
- **WHEN** a reader reads the wait log
- **AND** `waits.jsonl` does not exist
- **THEN** the reader gets an empty list

#### Scenario: Bad line
- **WHEN** one line of `waits.jsonl` does not parse
- **THEN** the reader skips the line
- **AND** the reader returns one warning

#### Scenario: Large file
- **WHEN** `waits.jsonl` is larger than 16 MiB
- **THEN** the reader reads only the last 16 MiB
- **AND** the reader returns one warning

### Requirement: Closed wait log
Each delete of a `question` or `permission` record SHALL append one wait log line after the delete. A log failure SHALL never block the delete.

#### Scenario: Answer or prompt closes a question
- **WHEN** the answer hook or the prompt hook closes a question
- **THEN** `waits.jsonl` gets one `question` line

#### Scenario: Permission closes
- **WHEN** `close-permission-wait` closes a permission
- **THEN** `waits.jsonl` gets one `permission` line

#### Scenario: Session records deleted
- **WHEN** `close-session-waits` deletes 3 records of the session
- **THEN** `waits.jsonl` gets one line for each deleted record

#### Scenario: Log write fails
- **WHEN** the wait log append fails while a permission record closes
- **THEN** the permission record file is gone
- **AND** the hook output does not change

#### Scenario: Record that does not parse
- **WHEN** a record file in `.sdlc-v2/evidence/attention/` holds bad JSON
- **AND** its session ends
- **THEN** the file is gone
- **AND** `waits.jsonl` gets no line for it

### Requirement: Session end log
The `close-session-waits` hook SHALL append one `session-end` line on `SessionEnd`, after it deletes the records of the session. A prompt hook SHALL append no `session-end` line.

#### Scenario: Session ends
- **WHEN** session `s1` ends with one open question record
- **THEN** `waits.jsonl` gets one `question` line
- **AND** one `session-end` line for `s1` follows the `question` line

#### Scenario: Prompt closes waits
- **WHEN** a typed prompt closes the waits of session `s1`
- **THEN** `waits.jsonl` gets the closed wait lines
- **AND** `waits.jsonl` gets no `session-end` line

### Requirement: Session start log and prune
The SessionStart hook SHALL log a `session-start` line and prune the usage log and the wait log by the source of the session. A log or prune failure SHALL never change the SessionStart output.

- The source `startup` logs the line and prunes `usage.jsonl` and `waits.jsonl`.
- The source `clear` logs the line and prunes no log.
- The source `compact` logs no line and prunes no log.

#### Scenario: Startup
- **WHEN** a session starts with the source `startup`
- **AND** `usage.jsonl` holds a record of 13 months ago
- **THEN** `waits.jsonl` gets one `session-start` line
- **AND** `usage.jsonl` no longer holds the old record

#### Scenario: Clear
- **WHEN** the SessionStart hook fires with the source `clear`
- **THEN** `waits.jsonl` gets one `session-start` line
- **AND** no log is pruned

#### Scenario: Compaction
- **WHEN** the SessionStart hook fires with the source `compact`
- **THEN** `waits.jsonl` gets no line
- **AND** no log is pruned

#### Scenario: Log write fails at session start
- **WHEN** the `session-start` append fails
- **THEN** the SessionStart output equals the output with no failure

### Requirement: Log prune
The prune SHALL remove each record older than 12 months through a temp file and a rename, and SHALL keep the file mode.

#### Scenario: File mode kept
- **WHEN** `waits.jsonl` has mode 0600
- **AND** the prune removes one old record
- **THEN** `waits.jsonl` still has mode 0600

#### Scenario: No old record
- **WHEN** the first record of `usage.jsonl` is newer than the cutoff
- **THEN** the prune writes nothing

#### Scenario: Rewrite fails
- **WHEN** the prune rewrite of `waits.jsonl` fails
- **THEN** `waits.jsonl` stays as it was
