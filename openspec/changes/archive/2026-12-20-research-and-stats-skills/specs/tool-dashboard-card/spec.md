## ADDED Requirements

### Requirement: Research card data
For `research`, the `dashboard_card` tool SHALL read the newest research file of the topic, by the lookup of the `research` tool. It SHALL return `kind` `research` and the fields of this block, with `resume` for a paused file only.

```json
{"kind": "research", "topic": "…", "researchFile": "…", "status": "…", "startedAt": "…",
 "subQuestions": {"answered": 4, "gap": 1, "open": 0}, "sources": 23, "validation": "…",
 "resume": "/sdlc:research --topic \"…\"", "next": "…"}
```

The tool SHALL never create a research file.

#### Scenario: Paused file
- **WHEN** `dashboard_card` gets `research` `oauth scopes`
- **AND** the newest file of the topic is `paused`
- **THEN** the result has `kind` `research`
- **AND** the result has `resume` `/sdlc:research --topic "oauth scopes"`

#### Scenario: File in progress
- **WHEN** the newest file of the topic is `in progress`
- **THEN** the result has no `resume` field

#### Scenario: Two files of the topic
- **WHEN** `2026-12-20-x.md` and `2026-12-20-x.2.md` exist for topic `x`
- **THEN** the card shows `2026-12-20-x.2.md` with no error

### Requirement: Research card counts
`subQuestions` SHALL count the Sub-questions rows by the row state of the `research` tool: `answered`, `gap` and `open`. `sources` SHALL count the rows of the Sources table.

#### Scenario: Row counts
- **WHEN** the research file has 4 answered rows, 1 gap row and 23 Sources rows
- **THEN** `subQuestions` is `{"answered": 4, "gap": 1, "open": 0}`
- **AND** `sources` is 23

### Requirement: Research card text masks
The tool SHALL mask `status`, `startedAt` and `validation`, then cut each value to 500 characters with `…` as the last character. `topic` SHALL be the input value, unchanged.

#### Scenario: Long validation line
- **WHEN** the Validation line of the research file has 600 characters
- **THEN** `validation` has 500 characters
- **AND** the last character of `validation` is `…`

#### Scenario: Topic unchanged
- **WHEN** `dashboard_card` gets `research` `oauth scopes`
- **THEN** the result has `topic` `oauth scopes`

### Requirement: Research card input and errors
The `research` input SHALL be plain text of 1 to 50 characters with at least one ASCII letter or digit. Each error of a research card SHALL have a Suggestion.

#### Scenario: Topic length boundary
- **WHEN** `research` has 51 characters
- **THEN** the tool returns a DomainError
- **AND** a `research` value of 50 characters is accepted

#### Scenario: No research file
- **WHEN** no research file matches `research`
- **THEN** the tool returns a DomainError
- **AND** the research folder holds no new file

#### Scenario: Topic with no letter or digit
- **WHEN** `research` is `---`
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Send the topic of a research file: 1 to 50 characters with a letter or digit.`

#### Scenario: Folder or link in place of a file
- **WHEN** the research path of the topic is a folder or a link
- **THEN** the tool returns a DomainError

#### Scenario: Large file
- **WHEN** the research file is over 8 MiB
- **THEN** the tool returns a DataError

#### Scenario: Read failure
- **WHEN** the read of the research folder or file fails
- **THEN** the tool returns an InfraError

#### Scenario: No Status and no Started line
- **WHEN** the research file has no Status line and no Started line
- **THEN** the tool returns a card with status `unknown`

#### Scenario: Open code fence at the end
- **WHEN** a code fence is open at the end of the research file
- **THEN** the tool returns a card
- **AND** the last sentence of `summary` is the warning

### Requirement: Research card labels
The card view SHALL show the status label, class and final footer of this table for a research card.

| Status | Label | Class | Final footer |
|---|---|---|---|
| `in progress` | In progress | running | End of research |
| `polishing` | Polishing | running | End of research |
| `complete` | Complete | completed | End of research |
| `partial` | Partial | stopped | End of research |
| `paused` | Paused | stopped | Run research again to continue |
| unknown | Unknown | unknown | End of research |

#### Scenario: End card of a paused file
- **WHEN** `final` is true
- **AND** the research file is `paused`
- **THEN** the card shows `Paused`
- **AND** the footer is `Run research again to continue`

## MODIFIED Requirements

### Requirement: Card run selector
The `dashboard_card` tool MUST take exactly one of `runId`, `topic` and `research`. The tool MUST accept only a ship, execute or plan run name as `runId`, and MUST refuse a run of another T3 thread.

#### Scenario: Plan run name
- **WHEN** `runId` starts with `plan-` and that run file exists
- **THEN** the tool returns the card data of that plan run

#### Scenario: Other run name
- **WHEN** `runId` is `commit-x`
- **THEN** the tool returns a DomainError that names `runId` and the prefixes `ship-`, `execute-` and `plan-`

#### Scenario: Both subjects
- **WHEN** `runId` and `topic` both hold a value
- **THEN** the tool returns DomainError `use exactly one of runId, topic, research: <names of the fields sent>`
- **AND** the message holds the field names `runId` and `topic` and no field value
- **AND** the Suggestion is `Send runId for a ship, execute or plan run, topic for a preplan topic, or research for a research file.`

#### Scenario: No subject
- **WHEN** `runId`, `topic` and `research` are all absent or blank
- **THEN** the tool returns DomainError `runId, topic or research is required`

#### Scenario: Run name too long
- **WHEN** the part after `ship-` has 201 characters
- **THEN** the tool returns a DomainError

#### Scenario: Run of another thread
- **WHEN** the run has `t3ThreadId` `t-2` and the server thread is `t-1`
- **THEN** the tool returns DomainError `run <runId> belongs to another T3 thread`

#### Scenario: Thread id of the wrong type
- **WHEN** the server thread is `t-1` and the run stores `t3ThreadId` as a value that is not a string
- **THEN** the tool returns DataError `run <runId> has t3ThreadId of type <type>, expected string`

#### Scenario: Missing run
- **WHEN** no run file has the name `runId`
- **THEN** the tool returns DomainError `run <runId> not found`

### Requirement: Masked card text
The `dashboard_card` tool SHALL mask each bearer token, JWT, cookie, cloud id and email address in `branch`, `planFile`, `text`, the branch in the `summary` of a run, the `summary` and the `next` of a topic, and in each error message and Suggestion. The tool MUST return `runId` and the `topic` of a topic card or a research card unchanged, because the view calls the tool again with them. For a research card, the tool SHALL mask `status`, `startedAt` and `validation`.

#### Scenario: Branch with an email address
- **WHEN** the branch of a run holds `jo.doe@example.com`
- **THEN** `branch`, `summary` and `text` hold `[email:REDACTED]` in its place

#### Scenario: Error that repeats the input
- **WHEN** `runId` is `Bearer abc.def-123`
- **THEN** the DomainError message holds `Bearer [REDACTED]` in its place

#### Scenario: Research validation line with a token
- **WHEN** the Validation line of a research file holds `ghp_` and 36 letters
- **THEN** the `validation` of the research card holds no `ghp_` token
