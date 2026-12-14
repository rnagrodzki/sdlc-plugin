# tool-mcp-failure-record Specification

## Purpose
`mcp_failure_record` classifies one failed MCP tool call and appends a structured block to the project learnings log. It is internal: sdlc skills (for example `jira`) call it after an MCP call fails. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input fields
The tool SHALL accept the input fields below, with `tool` as the only required field.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `tool` | string | yes | plain text, e.g. `getJiraIssue` | Name of the MCP tool call that failed |
| `httpStatus` | int | no | number, e.g. `401` | HTTP status of the failed call |
| `errorMessage` | string | no | plain text | Error text; used for keyword classification and logged |
| `hookDenyReason` | string | no | plain text, e.g. `R20: blocked` | Deny reason from a hook that blocked the call |
| `rPath` | string | no | plain text, e.g. `R22` | Guardrail / rule code tied to the failure |
| `site` | string | no | plain text | Site id (e.g. Jira host), logged |
| `project` | string | no | plain text | Project id, logged |
| `recovered` | string | no | plain text, e.g. `no`, `yes:R9` | How the failure was recovered, logged |
| `sessionId` | string | no | plain text | Explicit session id override |

There is no input field for the class. The tool always derives it.

#### Scenario: Missing tool is rejected
- **WHEN** `mcp_failure_record` is called with `tool` empty
- **THEN** it returns a DomainError with message `mcp_failure_record: tool is required`
- **AND** no item file is written

### Requirement: Failure classification
The tool SHALL map the failure signal to exactly one class from the closed set `transport`, `auth`, `schema`, `workflow`, `hook-block`, `link-verification`, `unknown`, using the first matching row below.

| Order | Condition | Class |
|---|---|---|
| 1 | `hookDenyReason` contains `R20` or `R21` | `hook-block` |
| 2 | `hookDenyReason` contains `R19`, `C13`, `R18`, `R25` or `G15` | `schema` |
| 3 | `rPath` equals `R22` exactly (no prefix match) | `link-verification` |
| 4 | `httpStatus` is 401, or `errorMessage` contains `cloudId`, `namespace` or `unauthorized` (case-insensitive) | `auth` |
| 5 | `httpStatus` is 403 | `auth` |
| 6 | `httpStatus` is 400 and `errorMessage` contains `transition`, `workflow` or `invalid status` (case-insensitive) | `workflow` |
| 7 | `httpStatus` is 400 | `schema` |
| 8 | `httpStatus` is 500 or higher, or `errorMessage` contains `ECONNREFUSED`, `ETIMEDOUT` or `fetch failed` (case-insensitive) | `transport` |
| 9 | none of the above | `unknown` |

#### Scenario: Hook block wins over a server error
- **WHEN** `hookDenyReason` is `R20: blocked` and `httpStatus` is 500
- **THEN** the returned `class` is `hook-block`

#### Scenario: Auth keyword wins over a workflow keyword
- **WHEN** `httpStatus` is 400 and `errorMessage` is `unauthorized transition`
- **THEN** the returned `class` is `auth`

#### Scenario: 400 without workflow keywords
- **WHEN** `httpStatus` is 400 and `errorMessage` is `bad request`
- **THEN** the returned `class` is `schema`

#### Scenario: rPath is matched exactly
- **WHEN** `rPath` is `R22x` and no other signal is set
- **THEN** the returned `class` is `unknown`

#### Scenario: Workflow keyword without a 400
- **WHEN** `errorMessage` is `workflow` and `httpStatus` is not set
- **THEN** the returned `class` is `unknown`

### Requirement: Same-day de-duplication
The tool SHALL write no second file when an open item has the same UTC date, class and tool. It SHALL then return `recorded: false` and one warning that names that item and says that the new error text is not stored.

- The match is on the full heading line, so tool `foo` is not suppressed by an item of tool `foobar`.

#### Scenario: Duplicate failure is a no-op
- **WHEN** a failure with `tool: "test_tool"` and `httpStatus: 401` is recorded two times on the same UTC day, with two different error texts
- **THEN** the second call succeeds with `recorded: false`
- **AND** `warnings` names the id of the first item
- **AND** the directory holds one file with the first error text

#### Scenario: Tool name prefix does not collide
- **WHEN** a failure for tool `foobar` is recorded and then a failure with the same class for tool `foo`
- **THEN** the directory holds one item for each tool

### Requirement: Secret redaction and truncation
The tool SHALL redact secrets in every text before it writes the item file, and SHALL write `errorMessage` as one line of at most 300 characters.

| Pattern | Written as |
|---|---|
| `Bearer <token>` | `Bearer [REDACTED]` |
| JWT (`eyJ...` three dot-separated parts) | `[jwt:REDACTED]` |
| `cookie:<value>` (case-insensitive) | `cookie:[REDACTED]` |
| `cloudId` / `cloud_id` followed by a 30+ character hex id | `cloudId=[REDACTED:<first 6 chars>…]` |
| Email address | `[email:REDACTED]` |

- Newlines in `errorMessage` are replaced by spaces before truncation.

#### Scenario: Email is redacted
- **WHEN** `errorMessage` is `failed for user@example.com`
- **THEN** the item file does not contain `user@example.com`
- **AND** it contains `[email:REDACTED]`

#### Scenario: Long error is truncated
- **WHEN** `errorMessage` is 500 characters long
- **THEN** the `error:` line value is at most 300 characters

#### Scenario: Text with other private data
- **WHEN** a text holds a home folder path, an access token, a private key or a password in a URL
- **THEN** the item file holds the masked form (capability `item-files`)

### Requirement: Session id resolution
The tool SHALL return a `sessionId` taken from the first non-empty source below; it SHALL NOT create any session marker file.

| Order | Source |
|---|---|
| 1 | `sessionId` input field |
| 2 | Session id of the calling MCP connection |
| 3 | Trimmed content of `<main worktree root>/.sdlc-v2/state/mcp-session.id` |
| 4 | `SDLC_SESSION_ID` environment variable |
| 5 | Parent process id of the MCP server |

#### Scenario: Explicit session id wins
- **WHEN** the tool is called with `sessionId: "abc"`
- **THEN** the output `sessionId` is `abc`

#### Scenario: No source available
- **WHEN** no input, connection session, marker file or `SDLC_SESSION_ID` value is available
- **THEN** the output `sessionId` is the parent process id as a decimal string

### Requirement: Output fields
The tool SHALL return the fields below on success.

| Field | Meaning |
|---|---|
| `class` | Derived failure class (see Failure classification) |
| `sessionId` | Resolved session id |
| `recorded` | `true` when the call wrote a file, `false` when an item of the same day, class and tool exists |
| `id` | Item that holds the failure |
| `warnings` | Names the existing item when `recorded` is `false`. Never `null` |
| `next` | The next action of the caller |

#### Scenario: Successful record
- **WHEN** the tool is called with `tool: "test_tool"`, `httpStatus: 401`, `errorMessage: "unauthorized access"`
- **THEN** the output has `class: auth`, `recorded: true`, a non-empty `id` and a non-empty `sessionId`

### Requirement: Error cases
The tool SHALL report failures with the classes below.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `tool` is empty | DomainError | `mcp_failure_record: tool is required` / pass the `tool` field |
| Worktree root not found | InfraError | `resolve project root: <err>` / run inside a git worktree with a valid `.sdlc-v2` root |
| Item file cannot be written | InfraError | `record mcp failure: <err>` / check the access rights of `.sdlc-v2/items` |

#### Scenario: Log is not writable
- **WHEN** `.sdlc-v2/items` is a regular file
- **THEN** the tool returns an InfraError whose message starts with `record mcp failure:`

#### Scenario: Item directory is full
- **WHEN** the item directory holds 5000 files
- **THEN** the tool returns a `DataError` that names the limit and how to close items

### Requirement: Tool annotations
The tool SHALL register with title `Record MCP tool failure` and annotations `ReadOnly: false`, `Destructive: false`, `Idempotent: true`, `OpenWorld: false`.

- Its description marks it `INTERNAL — called by sdlc skills only.`
- It writes only to `.sdlc-v2/items/`, which git tracks.

#### Scenario: Registered annotations
- **WHEN** a client lists the server tools
- **THEN** `mcp_failure_record` reports `ReadOnly: false`, `Idempotent: true` and `OpenWorld: false`

### Requirement: Item file written to the active worktree
The tool SHALL store each recorded failure as one item file of kind `learning` in `.sdlc-v2/items/` of the active worktree, and SHALL create the directory when it is missing.

The key is the heading line. The text of the item is this block:

```text
## <YYYY-MM-DD UTC> — mcp-failure[<class>]: <tool>
tool: <tool>
site: <site>
project: <project>
error: <errorMessage, one line, max 300 characters>
recovered: <recovered, default "no">
```

#### Scenario: First failure
- **WHEN** `.sdlc-v2/items/` does not exist and the tool is called with `tool: "test_tool"`, `httpStatus: 401`, `errorMessage: "unauthorized access"`
- **THEN** one item file exists with the key `## <today UTC> — mcp-failure[auth]: test_tool`
- **AND** `learnings_log` action `stats` reports `totalEntries` `1`

#### Scenario: Called from a linked worktree
- **WHEN** the tool runs in a linked worktree
- **THEN** the item file is in `.sdlc-v2/items/` of that worktree

#### Scenario: Recovered defaults to no
- **WHEN** the tool is called without `recovered`
- **THEN** the item text contains the line `recovered: no`
