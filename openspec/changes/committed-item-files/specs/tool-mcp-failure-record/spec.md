## ADDED Requirements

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

## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: Log entry written to the main worktree
**Reason**: The tool writes one item file in the active worktree and no longer appends to one log file of the main worktree.

**Migration**: Use the requirement "Item file written to the active worktree".
