# item-files Specification

## Purpose

TBD - created by archiving change committed-item-files. Update Purpose after archive.

## Requirements

### Requirement: Item file format
The plugin SHALL store each open deferred item and each failure log entry as one Markdown file `.sdlc-v2/items/<id>.md` in the active worktree. The id SHALL have the form `<YYYYMMDDThhmmssZ>-<6 lower-case hex characters>`.

- The text after the header is the description of the item or the text of the log entry.
- There is no status field. A file that exists is an open item.
- A reader ignores an unknown header field.

#### Scenario: Deferred item written
- **WHEN** a deferred item with key `lint-fail`, source `received-review` and priority `medium` is stored
- **THEN** one new file in `.sdlc-v2/items/` has the header fields `kind: deferred`, `key: lint-fail`, `source: received-review` and `priority: medium`
- **AND** the header has no `parent` field

#### Scenario: Two branches add items
- **WHEN** two branches each add one item and both branches are merged
- **THEN** the merge has no conflict in `.sdlc-v2/items/`
- **AND** the list shows both items

#### Scenario: Header fields of an item file
- **WHEN** the plugin writes an item file
- **THEN** the header holds only the fields of this table

| Header field | Present | Meaning |
|---|---|---|
| `kind` | always | `deferred` or `learning` |
| `key` | always | The name that the caller gives. It finds a repeat |
| `parent` | repeat only | Id of the root item |
| `created` | always | RFC 3339 time, in quotes |
| `run`, `branch` | `learning` only, when the caller sends them | Run id and branch of the entry |
| `source`, `priority`, `severity`, `file`, `line`, `reason` | `deferred` only, when set | Data of the finding |

### Requirement: Repeat of an open item
When a caller stores an item whose key and kind equal those of an open root item, the plugin SHALL write only the new lines, in a new file whose `parent` is the oldest such root item. It SHALL write no file when the text has no new line.

```mermaid
flowchart LR
  A["Caller sends key and text"] --> B{"Open root item with the same key and kind?"}
  B -->|no| C["Write one new root item"]
  B -->|yes| D{"Is there a new line?"}
  D -->|yes| E["Write one repeat with the new lines only"]
  D -->|no| F["Write nothing"]
```

- The plugin never changes an open item file for a repeat.
- A root item and its repeats are one group. A list, a count and a close handle the group as one item.

#### Scenario: Repeat with a new line
- **WHEN** an open item with key `lint-fail` holds `line 1` and `line 2`
- **AND** the caller stores key `lint-fail` with `line 1`, `line 2` and `line 3`
- **THEN** a second file holds only `line 3` and has `parent` set to the id of the first file
- **AND** the bytes of the first file do not change

#### Scenario: Same text again
- **WHEN** the caller stores the same key and the same text two times
- **THEN** the directory holds one file for that key

#### Scenario: Decision item with another key
- **WHEN** a deferred item has reason `needs-direction`, and an open root item has the same file and the same reason
- **THEN** the item is a repeat of that root item, also when the keys differ

#### Scenario: Two root items with one key
- **WHEN** a merge of two branches brings two root items with the same key
- **THEN** the two items stay two groups

### Requirement: Mask before each write
The plugin SHALL mask private data in the header values and the text of an item before it writes the file, for a new item and for an edit. It SHALL mask before it truncates.

- A warning or an error that copies text of an item, a file name or a git error uses the same mask, on one line of at most 500 characters.
- Text with no private data stays unchanged.

#### Scenario: Home folder and token
- **WHEN** an item text holds a home folder path and `token=` with a value
- **THEN** the file holds `~/` in place of the home folder
- **AND** the file holds `token=[REDACTED]`

#### Scenario: Token across the size limit
- **WHEN** a token starts before the size limit of the text and ends after it
- **THEN** the file holds no part of the token

#### Scenario: Masked forms
- **WHEN** a header value or the text holds private data of this table
- **THEN** the file holds the form of the second column

| Text | Written as |
|---|---|
| Bearer token, JWT, cookie, cloud id, email address | the marker that the failure tool uses today |
| Private key block | `[private-key:REDACTED]` |
| User name and password in a URL | `https://[REDACTED]@host/x` |
| Access token with a known prefix, for example `ghp_` or `AKIA` | `[token:REDACTED]` |
| Value after `token=`, `password:`, `secret=` or `api_key=` | the name stays, the value is `[REDACTED]` |
| Home folder path | `~/x` |

### Requirement: Item limits
The plugin SHALL apply the fixed limits below. No config key changes a limit.

#### Scenario: Directory is full
- **WHEN** `.sdlc-v2/items/` holds 5000 files and a caller stores a new item
- **THEN** no file is written
- **AND** the error is a `DataError` that names the limit 5000

#### Scenario: Long text
- **WHEN** the text of a new item is 40 KiB after the mask
- **THEN** the stored text is at most 32 KiB and ends with `[The text was truncated at 32 KiB.]`

#### Scenario: Fixed limits
- **WHEN** a value reaches a limit of this table
- **THEN** the plugin does the action of the third column

| Limit | Value | At the limit |
|---|---|---|
| Text of one item, after the mask | 32 KiB | A new item is truncated and ends with a marker line. An edit is refused |
| One header value | 500 characters | Truncated, with `…` at the end |
| Size of an item file that a reader accepts | 64 KiB | The file is skipped with a warning |
| Files in the item directory | 5000 | A new item is refused with a `DataError` that names the limit, the count, `/sdlc:deferred` and `/sdlc:harden --from-learnings` |
| Files in one list | 20000 | The list holds the oldest 20000 files, and one warning names the count and the limit |
| Ids in one remove or delete request | 500 | The request is refused and deletes nothing |

### Requirement: Close deletes the files
A close of an item SHALL delete every file of its group, the repeats first and the root item last. The git history is the only record of a closed item.

```mermaid
stateDiagram-v2
  [*] --> Open: item file written
  Open --> Open: repeat file added, or edit in the dashboard
  Open --> Closed: all files of the group deleted
  Closed --> [*]
```

- When the delete of a repeat fails, the root item stays, so the group is still in the list.
- The `ship_state` resolve, the `learnings_log` remove and the dashboard delete leave the same files on disk for the same input.

#### Scenario: Close by the id of a repeat
- **WHEN** a group has one root item and one repeat, and a caller closes the id of the repeat
- **THEN** both files are deleted

#### Scenario: Second close
- **WHEN** a caller closes an item id that has no file
- **THEN** the call succeeds and reports that the item is closed already

#### Scenario: Inputs of a close
- **WHEN** a caller closes an item by an input of this table
- **THEN** the result is the one of the second column

| Input of a close | Result |
|---|---|
| Id of a root item or of a repeat | The whole group is deleted |
| Id with no file | Counts as closed already. No error |
| Symlink, directory, file over 64 KiB or bad header | Not deleted. The result names the file |

### Requirement: Files that no reader accepts
Each reader and the commit tool SHALL skip the same files in the item directory, each with one warning that names the file: a symlink, a directory, a file with another name form, a file over 64 KiB, and a file with a bad header or an unknown `kind`.

- One skipped file never hides the other items.
- A missing item directory is an empty list, not an error.

#### Scenario: One bad header
- **WHEN** the directory holds two good item files and one file with no header
- **THEN** the list has two items and one warning with the name of the bad file
- **AND** `commit_apply` does not commit the bad file and returns the same warning

### Requirement: Old stores stay untouched
The plugin SHALL NOT read or write `.sdlc-v2/history/deferred.json` or `.sdlc-v2/learnings/log.md`. It SHALL NOT move their content into the item directory.

#### Scenario: Old files on disk
- **WHEN** both old files exist and a run stores, lists and closes items
- **THEN** the bytes of both old files do not change
- **AND** no item of the old files is in a list

### Requirement: Session start names open items and a missing ignore rule
The session start SHALL count the open deferred items of the active worktree and SHALL print the lines below. A failure of this check SHALL NOT stop the session start.

#### Scenario: Old ignore file
- **WHEN** the active worktree has 3 open deferred items and the sdlc block of its `.sdlc-v2/.gitignore` has no rule for `items/`
- **THEN** the session start adds the rule before it makes the check of the ignore rule
- **AND** it prints the count line with `3` and no line of the ignore check

#### Scenario: Lines of the session start
- **WHEN** a session starts in a state of this table
- **THEN** it prints the line of the second column

| State | Line |
|---|---|
| No open deferred item | none |
| `<n>` open deferred items | `sdlc: <n> deferred items open — run /sdlc:deferred to triage` |
| A file that cannot be read | `sdlc: 1 item file cannot be read — open .sdlc-v2/items/<name>` |
| An item file exists and git ignores the directory | `sdlc: git ignores .sdlc-v2/items/, so other contributors do not see your items — <step>`. `<step>` is `remove this ignore rule: <file>:<line>:<rule>`, or `run /sdlc:setup: .sdlc-v2/.gitignore has no sdlc block` |
| An item file exists and git cannot answer the ignore check | `sdlc: git cannot check the ignore rule of .sdlc-v2/items (<cause>) — run git status` |
| The directory cannot be read | `sdlc: deferred items cannot be read (<cause>) — check the access rights of .sdlc-v2/items` |

### Requirement: Ignore rules follow the installed version
The plugin SHALL add each ignore rule of the installed version that is missing in the sdlc block of `.sdlc-v2/.gitignore`, at each session start and at each `commit_apply` call, with no `/sdlc:setup` run. It SHALL NOT remove a line. A failure SHALL NOT stop the session start or the commit.

```mermaid
flowchart LR
  A["Session start"] --> C["Add the missing rules"]:::new
  B["commit_apply"] --> C
  C --> D["Item commit holds the file"]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

- The rules stay in their order, because `*` must come before each exception. The other lines of the block follow them.
- The lines outside the block and the position of the block do not change.
- The update applies to the active worktree.

#### Scenario: Rule of a new version
- **WHEN** a session starts in a project with the block of an older version
- **THEN** the block holds each rule of the installed version
- **AND** the session start prints `sdlc: added the missing rules to .sdlc-v2/.gitignore — commit this file, or let the next /sdlc:commit do it`
- **AND** the next session start does not write the file and prints no line about it

#### Scenario: Two versions in one team
- **WHEN** the block holds each rule of the installed version and one more rule of a newer version
- **THEN** the file does not change

#### Scenario: State of the file
- **WHEN** the update runs in a state of this table
- **THEN** the result is the one of the second column

| State | Result |
|---|---|
| No `.sdlc-v2/.gitignore` | No file is written |
| The file has text and no block | The file does not change |
| A begin line or an end line is missing or is there twice, the file has an open merge conflict, or it is not a regular file | The file does not change, and the session start prints `sdlc: .sdlc-v2/.gitignore was not updated (<cause>) — correct the cause, then start a new session` |
