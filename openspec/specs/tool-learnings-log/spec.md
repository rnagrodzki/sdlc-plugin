# tool-learnings-log Specification

## Purpose
The `learnings_log` MCP tool appends, reads, removes, and summarizes entries in the shared learnings log `.sdlc-v2/learnings/log.md` of the main git worktree. Skills such as `execute`, `harden`, `ship`, and `plan` call it instead of editing the file directly. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Actions and inputs
The tool SHALL select its operation from the `action` input and SHALL refuse a field that the action does not read.

| Action | Required inputs | Optional inputs | Changes files | Result |
|---|---|---|---|---|
| `append` | `entry` | `runId`, `branch` | yes | Adds one entry or one repeat |
| `read` | none | `limit`, `offset` | no | Returns `entries`, newest first |
| `remove` | `ids` | none | yes | Deletes the files of each entry |
| `stats` | none | none | no | Returns aggregated counts in `stats` |

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `action` | string (enum) | yes | plain text | `append`, `read`, `remove`, or `stats` |
| `entry` | string | for `append` | Markdown text | Text of the entry. The first line is the key |
| `ids` | string array | for `remove` | JSON array, e.g. `["20261213T101500Z-3f9a1c"]` | 1 to 500 item ids from `read` |
| `limit` | integer | no | JSON number, 1 to 200 | For `read`: entries on one page. Absent or 0: 50 |
| `offset` | integer | no | JSON number, 0 to 20000 | For `read`: entries to skip. Absent: 0 |
| `runId` | string | no | plain text | For `append`: execution run id of the entry |
| `branch` | string | no | plain text | For `append`: branch name of the entry |

| Output field | Meaning |
|---|---|
| `ok`, `action` | `true` on success, and the action that ran |
| `id` | `append`: the item that holds the entry |
| `changed` | `append`: `false` when the text is there already |
| `entries` | `read`: list of `id`, `key`, `created`, `run`, `branch`, `body`, `repeats`. Never `null` |
| `total` | `read`: number of entries, all pages |
| `warnings` | Files that a read or a remove skipped. Never `null` |
| `next` | The next action of the caller |
| `stats` | Only for `stats`: see "Stats counts" |

#### Scenario: Unknown action
- **WHEN** `action` is `"delete"`
- **THEN** the tool returns a `DomainError` whose message starts with `unknown learnings_log action "delete"`
- **AND** the message ends with `must be one of: append, read, remove, stats`

#### Scenario: Misspelled stats action
- **WHEN** `action` is `"stat"`
- **THEN** the tool returns a `DomainError` for an unknown action

#### Scenario: Limit over the maximum
- **WHEN** `read` is called with `limit` 201
- **THEN** the tool returns a `DomainError` that names the range 1 to 200 and the value 201

#### Scenario: Offset with append
- **WHEN** `append` is called with an `entry` and `offset` 5
- **THEN** the tool returns a `DomainError`
- **AND** no file is written

#### Scenario: Refused inputs
- **WHEN** the call matches a condition of this table
- **THEN** the tool returns the error of the row and changes no file

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `limit` below 0 or over 200, `offset` below 0 or over 20000 | `DomainError` | names both ranges and the sent value |
| `entry`, `runId`, `branch`, `limit`, `offset` or `ids` with another action | `DomainError` | `Remove <field>. Only <action> reads it.` |

#### Scenario: Entry with a blank line
- **WHEN** `entry` has a blank line between two paragraphs
- **THEN** the tool stores the full text as one entry

#### Scenario: Location in the result
- **WHEN** any action succeeds
- **THEN** `path` is `.sdlc-v2/items`
- **AND** `exists` is `true` when that directory of the active worktree exists after the call

### Requirement: Append an entry
The `append` action SHALL store `entry` as one item of kind `learning` whose `key` is the first line of the entry.

| Call | Result | `changed` |
|---|---|---|
| No open entry with this first line | One new file | `true` |
| Same first line, at least one new line | One repeat with the new lines only | `true` |
| Same text again | No file. `id` names the item that holds the text | `false` |

#### Scenario: First append creates the file
- **WHEN** `.sdlc-v2/items/` does not exist
- **AND** `append` is called with `entry` `"## 2026-12-13 — setup: first entry"`
- **THEN** the directory holds one file with `kind: learning` and that line as `key`

#### Scenario: Second append
- **WHEN** `append` is called with `"## first"` and then with `"## second"`
- **THEN** the directory holds two files, one for each entry

#### Scenario: Same text again
- **WHEN** `append` is called two times with the same `entry`
- **THEN** the directory holds one file
- **AND** the second result has `changed: false`

### Requirement: Run tag on appended entries
The `append` action SHALL store `runId` and `branch` in the header fields `run` and `branch` of the item, and SHALL add no header field for an empty value.

#### Scenario: Tagged entry
- **WHEN** `append` is called with `entry` `"## entry"`, `runId` `"20260912T100024"`, `branch` `"feat/x"`
- **THEN** the file has the header fields `run` with `20260912T100024` and `branch` with `feat/x`

#### Scenario: Untagged entry
- **WHEN** `append` is called without `runId` and without `branch`
- **THEN** the file has no `run` field and no `branch` field

### Requirement: Append input validation
The `append` action SHALL reject an `entry` that is empty after trim with a `DomainError`, without a file change.

#### Scenario: Whitespace-only entry
- **WHEN** `append` is called with `entry` `"   "`
- **THEN** the tool returns `DomainError` `entry must not be empty`
- **AND** no file is written

#### Scenario: Multi-paragraph entry
- **WHEN** `append` is called with `entry` `"## heading\n\nSecond paragraph"`
- **THEN** the call succeeds
- **AND** one file holds both paragraphs

### Requirement: Read the log
The `read` action SHALL return the entries newest first, at most `limit` of them after `offset`, with the number of all entries in `total`. An entry and its repeats count as one entry.

- With more entries, `next` is `Call read with offset <n> for the next entries.` On the last page, `next` is `All entries read.`

#### Scenario: Log does not exist
- **WHEN** `read` is called and the item directory is missing or holds no `learning` item
- **THEN** the tool returns `ok: true`, an empty `entries` list and `total` 0

#### Scenario: Tail of the log
- **WHEN** the entries are `"## one"` and the newer `"## two"`, and `read` is called with `limit` 1
- **THEN** `entries` holds only `## two`
- **AND** `total` is 2 and `next` names `offset` 1

#### Scenario: Second page
- **WHEN** 60 entries exist and `read` is called with `limit` 50 and `offset` 50
- **THEN** `entries` holds the 10 oldest entries
- **AND** `total` is 60 and `next` is `All entries read.`

#### Scenario: Deferred items are left out
- **WHEN** the directory holds one `learning` item and one `deferred` item
- **THEN** `entries` holds only the `learning` item

### Requirement: Stats counts
The `stats` action SHALL return a `stats` object that counts the entries by inferred category and by inferred skill.

| `stats` field | Meaning |
|---|---|
| `totalEntries` | Number of entries. An entry and its repeats count one time |
| `byCategory` | Count per category. Category = text of the `branch` field before the first `/` (whole branch when no `/`). No `branch` field = `uncategorized`. |
| `bySkill` | Count per skill. Skill = lowercased name from a `## <date> — <skill>: <title>` heading. No such heading = `unspecified`. |
| `topPatterns` | Recurring `Rule:` lessons; see "Stats top patterns" |
| `recentFailures` | Entries with category `fix` among the last 20 entries |
| `lastUpdated` | Newest `created` time of the entries, UTC, RFC 3339. Empty with no entry |

#### Scenario: Mixed entries
- **WHEN** the entries are `"## 2026-09-13 — execute: first lesson"` with branch `fix/issue-1`, `"## 2026-09-14 — plan: second lesson"` with branch `feat/new-thing`, and an entry with no branch and no heading
- **THEN** `totalEntries` is 3
- **AND** `byCategory` is `fix: 1`, `feat: 1`, `uncategorized: 1`
- **AND** `bySkill` is `execute: 1`, `plan: 1`, `unspecified: 1`
- **AND** `lastUpdated` is set

#### Scenario: Run tag below the first line
- **WHEN** the text of an entry has the line `<!-- sdlc:run=r1 branch=fix/tag-late -->` and its header has no `branch` field
- **THEN** `byCategory` is `uncategorized: 1`

#### Scenario: Log does not exist
- **WHEN** `stats` is called and no `learning` item exists
- **THEN** the tool returns `ok: true`
- **AND** `totalEntries` 0, empty `byCategory`, empty `bySkill`, empty `topPatterns`, `recentFailures` 0

### Requirement: Stats top patterns
The `stats` action SHALL mine a `Rule:` clause from the last line of each entry into `topPatterns`, merging patterns case-insensitively.

- Match is case-insensitive on `Rule:`; the pattern text is the rest of that line, trimmed.
- Pattern text longer than 240 characters is cut to 240 characters plus `...`.
- Each item: `pattern` (text of the first occurrence), `count`, `lastSeen` (latest first-ISO-date `YYYY-MM-DD` found in the matching entries).
- Sort: `count` descending, then `lastSeen` descending.
- At most 10 items.

#### Scenario: Same rule with different case
- **WHEN** entries dated `2026-09-10` and `2026-09-12` end with `Rule: always verify twice` and `Rule: Always verify twice`
- **AND** an entry dated `2026-09-11` ends with `Rule: check the plan file first`
- **THEN** `topPatterns` has 2 items
- **AND** the first item has `count` 2 and `lastSeen` `2026-09-12`
- **AND** the second item has `count` 1

### Requirement: Stats recent failures window
The `stats` action SHALL count `recentFailures` only over the 20 most recent entries.

#### Scenario: Old failure outside the window
- **WHEN** one entry tagged with branch `fix/old` is followed by 20 entries tagged `feat/filler`
- **THEN** `recentFailures` is 0

#### Scenario: New failure inside the window
- **WHEN** one more entry tagged with branch `fix/new` is appended
- **THEN** `recentFailures` is 1

### Requirement: File system errors
The tool SHALL report a failure of the item directory with the classes below. Each message SHALL mask private data of the cause.

| Condition | Class | Suggestion (short) |
|---|---|---|
| The directory or a file cannot be created, read, written or deleted | `InfraError` | check the access rights of `.sdlc-v2/items`, then try again |
| The directory holds 5000 files and `append` needs a new one | `DataError` | close items with `/sdlc:deferred` or `/sdlc:harden --from-learnings`, then try again |

#### Scenario: Log path is not readable
- **WHEN** `.sdlc-v2/items` is a regular file and `append` is called
- **THEN** the tool returns an `InfraError` whose Suggestion names `.sdlc-v2/items`

### Requirement: Active worktree item directory
The tool SHALL read, write and delete entries only as item files of kind `learning` in `.sdlc-v2/items/` of the active worktree.

#### Scenario: Called from a linked worktree
- **WHEN** a skill calls `append` from a linked worktree
- **THEN** the new file is in `.sdlc-v2/items/` of that linked worktree
- **AND** the item directory of the main worktree does not change

#### Scenario: Root cannot be resolved
- **WHEN** no worktree root and no current directory can be resolved
- **THEN** the tool returns an `InfraError` with message starting `resolve project root:`

### Requirement: Tool annotations
The tool SHALL register with `ReadOnly: false`, `Destructive: true`, `Idempotent: false` and `OpenWorld: false`, because it adds and deletes files that git tracks.

#### Scenario: Listing tools
- **WHEN** an MCP client lists the server tools
- **THEN** `learnings_log` reports `ReadOnly: false` and `Destructive: true`

### Requirement: Remove entries by id
The `remove` action SHALL delete every file of the entry of each id in `ids`. A repeated id counts one time, and an id with no file counts as gone.

- `next` is `Deleted <n> entries, <m> were gone already. The next commit_apply commits the delete.`
- A file that cannot be read, a symlink or a directory stays, and `warnings` names it. The other entries are deleted.

#### Scenario: Remove one entry
- **WHEN** three entries exist and `remove` is called with the id of the second one
- **THEN** the first and the third entry stay
- **AND** the files of the second entry are gone

#### Scenario: Id with no file
- **WHEN** `remove` is called with one id that has a file and one id that has none
- **THEN** the call succeeds
- **AND** `next` contains `Deleted 1 entries, 1 were gone already`
- **AND** `deleted` holds the first id, `alreadyGone` holds the second id, and `changed` is `true`

### Requirement: Remove id validation
The `remove` action SHALL check the whole `ids` list before it deletes a file, and SHALL delete nothing when a check fails.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `ids` absent or empty, over 500 ids, or an id with a wrong form | `DomainError` | `Pass 1 to 500 item ids from read. The call has <n>.` |
| Id of a deferred item | `DomainError` | `This id is a deferred item. Use ship_state deferred_resolve.` |

#### Scenario: One bad id
- **WHEN** `remove` is called with one good id and the id `../x`
- **THEN** the tool returns a `DomainError`
- **AND** the entry of the good id stays

#### Scenario: Id of a deferred item
- **WHEN** `remove` is called with the id of a deferred item
- **THEN** the tool returns a `DomainError` that names `deferred_resolve`
- **AND** the item stays
