## ADDED Requirements

### Requirement: Item read route
`GET /api/item?repo=<root>&id=<item id>` SHALL return the header fields, the full text and the `version` of one item file, and SHALL need no token. The `version` SHALL be a hash of the file bytes.

| Condition | Status | Code |
|---|---|---|
| Good item | 200 | — |
| Bad id, file over 64 KiB, bad header, symlink or directory | 400 | `ITEM_INVALID` |
| The item has no file | 404 | `ITEM_GONE` |
| The file cannot be read | 500 | `ITEM_WRITE_FAILED` |

#### Scenario: Item read
- **WHEN** a request names an open deferred item
- **THEN** the response has its `kind`, `key`, `priority`, full `body` and `version`

#### Scenario: Item closed
- **WHEN** the item has no file
- **THEN** the response is 404 with code `ITEM_GONE`

### Requirement: Item save route
`POST /api/item-save` `{repo, id, version, body, priority?}` SHALL replace the text, and for a deferred item the priority, of one item file. It SHALL change no other header field, SHALL mask private data before the write, and SHALL make no commit.

```mermaid
sequenceDiagram
  participant U as user
  participant P as page
  participant S as dashboard server
  participant F as item file
  U->>P: edit the text, then Save
  P->>S: POST /api/item-save with the version of the read
  S->>F: read the current version
  alt version is equal
    S->>F: write the masked text
    S-->>P: 200 with the new version and the stored text
  else version differs
    S-->>P: 409 ITEM_CHANGED
    P->>S: GET /api/item
    S-->>P: new text and version
    P-->>U: new text, and the text of the user to copy
  end
```

- An absent `priority` keeps the stored value.
- `message` says that the edit is not committed. It also says when the mask changed the text.

#### Scenario: Edit saved
- **WHEN** a save has the current `version`, a new `body` and `priority` `high`
- **THEN** the response is 200 with `saved: true` and a new `version`
- **AND** the file keeps its name, `key` and `created`

#### Scenario: Stale edit
- **WHEN** the file changed after the page read it
- **THEN** the response is 409 with code `ITEM_CHANGED`
- **AND** the bytes of the file do not change

#### Scenario: Private data in the edit
- **WHEN** the new `body` holds an email address
- **THEN** the file and the `body` of the response hold `[email:REDACTED]`

#### Scenario: Refused saves
- **WHEN** a save request matches a condition of this table
- **THEN** the route answers with the status and the code of the row
- **AND** the file keeps its bytes

| Condition | Status | Code |
|---|---|---|
| Absent or empty `body`, over 32 KiB after the mask, absent `version`, unknown priority, `priority` for a `learning` item | 400 | `ITEM_INVALID` |
| The item has no file | 404 | `ITEM_GONE` |
| `version` differs from the file | 409 | `ITEM_CHANGED` |
| Request over 256 KiB | 413 | `BODY_TOO_LARGE` |
| The write fails | 500 | `ITEM_WRITE_FAILED` |

### Requirement: Item edit in the detail viewer
The detail viewer SHALL let the user edit the text of an item, and the priority of a deferred item, with `Save` and `Cancel`. It SHALL save only after a click on `Save`.

```mermaid
stateDiagram-v2
  [*] --> loading: click on a row
  loading --> clean: text read
  loading --> gone: 404
  clean --> dirty: user changes text or priority
  dirty --> saving: Save
  saving --> clean: 200
  saving --> dirty: 400 or 500 with the error text
  saving --> conflict: 409
  saving --> gone: 404
  conflict --> dirty: user types
  dirty --> clean: Cancel
```

- A new snapshot SHALL NOT change the text in the field or the position of the cursor.
- The viewer lists each repeat of the group. A click opens that repeat.
- Item text goes into the page as plain text, never as HTML.

#### Scenario: Conflict
- **WHEN** a save answers 409
- **THEN** the viewer shows the new text of the file
- **AND** the text of the user stays visible to copy

#### Scenario: Close with an unsaved edit
- **WHEN** the user presses Esc with an unsaved edit
- **THEN** the viewer shows one warning and stays open
- **AND** a second Esc closes it

#### Scenario: Failure log entry
- **WHEN** the user opens a failure log entry
- **THEN** the viewer shows no priority menu

### Requirement: Item selection and bulk delete
The boxes `Open deferred` and `Learnings` SHALL each have a select box for each row, `select all shown`, `N selected` and `Delete selected`. A change of a filter or of the repo scope SHALL clear the selection.

- `select all shown` selects only the rows that the filter shows.
- The page sends one delete request for each repo, each with at most 500 ids, and stops at the first request that fails.
- An item that a new snapshot no longer holds leaves the selection.

#### Scenario: Select all with a filter
- **WHEN** the priority filter `high` shows 4 of 20 items and the user clicks `select all shown`
- **THEN** the page shows `4 selected`

#### Scenario: Filter change
- **WHEN** 4 items are selected and the user clicks another filter chip
- **THEN** no item is selected

#### Scenario: Two repos
- **WHEN** the selection holds items of two repos and the first request fails
- **THEN** the page sends no second request
- **AND** it shows the error

#### Scenario: Text of the delete dialog
- **WHEN** the user clicks `Delete selected`
- **THEN** the dialog shows the text for the selection

| Selection | Dialog text |
|---|---|
| 1 item in git | `Delete 1 item?` |
| 1 item not in git | `Delete 1 item? It is not in git yet, so you cannot restore it.` |
| 64 items, 5 not in git | `Delete 64 items? 5 are not in git yet, so you cannot restore them.` |

#### Scenario: Failed items of a delete
- **WHEN** the answer of a delete request has entries in `failed`
- **THEN** the page shows the error text of each entry

### Requirement: Deferred severity filter
The Activity tab SHALL show a second row of chips for the severity of the deferred items: all, high, medium, low, info, none. With a priority chip and a severity chip set, the list and the counts SHALL hold only items that match both.

- Severity `critical` counts under `high`. An absent or unknown severity counts under `none`.

#### Scenario: Both filters
- **WHEN** the user clicks the priority chip `high` and the severity chip `low`
- **THEN** only items with priority `high` and severity `low` show

## MODIFIED Requirements

### Requirement: Loopback access
The server SHALL listen on `127.0.0.1` only, SHALL reject a request whose `Host` header is not `127.0.0.1:<port>` or `localhost:<port>`, and SHALL accept GET only, except `POST /api/stop`, `POST /api/run-archive`, `POST /api/cache-clear`, `POST /api/preplan-delete`, `POST /api/item-save`, `POST /api/item-delete`, `POST /api/preplan-status`, `POST /api/history-delete`, `POST /api/wait-dismiss`, `POST /api/setup-save` and `POST /api/setup-create`.

#### Scenario: Foreign host header
- **WHEN** a request has `Host: evil.example:7385`
- **THEN** the response status is 403

#### Scenario: Write method on a read endpoint
- **WHEN** a POST request reaches `/api/snapshot`
- **THEN** the response status is 405

#### Scenario: Unknown path
- **WHEN** a GET request reaches `/nothing`
- **THEN** the response status is 404

#### Scenario: Read method on a delete route
- **WHEN** a GET request reaches `/api/item-delete`
- **THEN** the response status is 405

#### Scenario: Read method on the setup save route
- **WHEN** a GET request reaches `/api/setup-save`
- **THEN** the response status is 405

### Requirement: Endpoints
The server SHALL serve these endpoints and no others.

| Method | Path | Success |
|---|---|---|
| GET | `/` | 200, the page with the token of this server start in `<meta name="sdlc-token">` |
| GET | `/static/*` | 200, an embedded page file |
| GET | `/api/snapshot` | 200, the snapshot JSON |
| GET | `/api/events` | 200, a `text/event-stream` of snapshots |
| GET | `/api/health` | 200, `{"pid":<n>,"version":"<v>","startedAt":"<RFC3339>"}` |
| GET | `/api/item` | 200, `{"id","version","fields":{...},"body"}` |
| GET | `/api/run-detail` | 200, `{"found":<bool>,"id":"<id>","steps":[...],"issues":[...]}` |
| GET | `/api/session-detail` | 200, `{"found":<bool>,"id":"<id>","timeline":[...],"commandGroups":[...]}` |
| GET | `/api/setup-fields` | 200, `{"sections":[...]}` |
| GET | `/api/setup-state` | 200, `{"root","state","configError","files","values","delegated"}` |
| POST | `/api/stop` | 202, `{"stopping":true}` |
| POST | `/api/run-archive` | 200, `{"runId","dir","moved","deleted"}` |
| POST | `/api/cache-clear` | 200, `{"freedBytes","classes","skipped"}` |
| POST | `/api/preplan-delete` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/item-save` | 200, `{"saved","version","body","message"}` |
| POST | `/api/item-delete` | 200, `{"deleted":<n>,"alreadyGone":<n>,"failed":[{"id","error"}],"message"}` |
| POST | `/api/preplan-status` | 200, `{"changed","status","message"}` |
| POST | `/api/history-delete` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/wait-dismiss` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/setup-save` | 200, `{"ok","written","failed","warnings","ciFiles","next"}` |
| POST | `/api/setup-create` | 200, `{"ok","created","changed","errors"}` |

#### Scenario: Health answer
- **WHEN** a GET request reaches `/api/health`
- **THEN** the body has the server `pid`, `version`, and `startedAt`
- **AND** the body does not hold the token

#### Scenario: Detail route method
- **WHEN** a POST request reaches `/api/run-detail`
- **THEN** the response status is 405

#### Scenario: Removed item routes
- **WHEN** a GET request reaches `/api/learning`, `/api/deferred-delete` or `/api/learning-delete`
- **THEN** the response status is 404

#### Scenario: Setup fields with no token
- **WHEN** a GET request with no token reaches `/api/setup-fields`
- **THEN** the response status is 200

### Requirement: Learnings and deferred items
The snapshot SHALL list each open failure log entry and each open deferred item of the main worktree of a repo from its item files. Failure log entries SHALL come newest first with no time limit. Deferred items SHALL come with `high` priority first, oldest first within one priority.

- Each row SHALL carry `id`, `repeats`, `repeatIds` (`[]` with no repeat) and `inGit`.
- `inGit` SHALL be `true` only when the last commit of the branch holds every file of the group.

#### Scenario: Learnings of today
- **WHEN** one entry is dated today and one is dated 3 days ago
- **THEN** the snapshot lists both, the entry of today first

#### Scenario: Deferred order
- **WHEN** one `low` and one `high` deferred item are open
- **THEN** the `high` item is listed first

#### Scenario: Item with no commit
- **WHEN** an item file is new and no commit holds it
- **THEN** its row has `inGit: false`
- **AND** after a commit of the file, the next snapshot has `inGit: true`

#### Scenario: Git cannot answer
- **WHEN** the git query for the committed files fails or takes longer than 5 seconds
- **THEN** each row of the repo has `inGit: false`
- **AND** the repo has one warning

#### Scenario: Long item text
- **WHEN** the text of an item has more than 2000 characters
- **THEN** the list shows the first 2000 characters
- **AND** the file keeps the full text

### Requirement: Activity and history tabs
The Activity tab SHALL show `Open deferred (n)`, then `Learnings (n)`, then a full-width `Preplans (n)` box, each row with its repo. The History tab SHALL show one table with outcome, kind, branch, repo, finished time, plan time, ship time, and total time. Each list SHALL have its own empty text.

#### Scenario: No history
- **WHEN** no repo in scope has history rows
- **THEN** the History tab shows `No finished runs for the selected repos.`

#### Scenario: No deferred items
- **WHEN** no repo in scope has open deferred items
- **THEN** the Activity tab shows `No open deferred items.`

#### Scenario: Ship row columns
- **WHEN** a ship row has `planDurationMs` 4800000, `durationMs` 3600000 and `totalMs` 9600000
- **THEN** the plan, ship and total cells show `1h 20m`, `1h 00m` and `2h 40m`

#### Scenario: No preplans
- **WHEN** no repo in scope has preplan topic files
- **THEN** the Activity tab shows the box `Preplans (0)` with the text `No preplans.`

### Requirement: Deferred item metadata
Each open deferred item SHALL carry `created`, `source`, `severity`, `file`, `line` and `reason`, with `""` or `0` for an absent value. The values come from the header of the root item.

#### Scenario: Absent file
- **WHEN** a deferred item has no file
- **THEN** `file` is `""`

### Requirement: Detail viewer
The page SHALL open a right-side modal panel with the full text and metadata of a deferred item, issue, learning or finding, and SHALL return focus to the same row when the panel closes.

#### Scenario: Open a learning
- **WHEN** the user clicks a learning row or a deferred row
- **THEN** the panel fills the full text from `GET /api/item`

#### Scenario: Item gone
- **WHEN** the next snapshot no longer has the open item
- **THEN** the panel shows `no longer open`

### Requirement: Repo read warnings
The snapshot SHALL give each repo `warnings`: the read errors that do not block an archive. A read error of the preplan folder, a topic file, `runs.jsonl` or an execute state for plan times SHALL add one warning and SHALL leave `error` empty. A read error of an evidence file, an item file, the item directory or `runs.jsonl` for the activity tabs SHALL add one warning that names the source and the file, and SHALL leave `error` empty.

| Source | Warning starts with |
|---|---|
| evidence file, for the sessions | `Session evidence unread:` |
| CLI or user-input evidence file, for the stalled rule | `Branch activity times unread:` |
| item directory | names `.sdlc-v2/items` and the cause |
| `runs.jsonl`, for the History tab | `Run history unread:` |

#### Scenario: Unreadable preplan folder
- **WHEN** `.sdlc-v2/preplan` cannot be read
- **THEN** `warnings` has one entry that starts with `preplan folder not read:`
- **AND** `error` is `""`
- **AND** a run of the same repo can still be archived

#### Scenario: Deferred file over the size limit
- **WHEN** one item file is larger than 64 KiB and two other item files are good
- **THEN** both good items are in the snapshot
- **AND** `warnings` has one entry that names the bad file

#### Scenario: Unreadable learnings log
- **WHEN** `.sdlc-v2/items` exists but cannot be read
- **THEN** `deferred` and `learnings` are `[]`
- **AND** `warnings` names `.sdlc-v2/items`

#### Scenario: No warnings
- **WHEN** every read succeeds
- **THEN** the repo has `"warnings":[]`

#### Scenario: Item file that no reader accepts
- **WHEN** one item file has a bad header or is over the size limit
- **THEN** one warning names the file and the cause
- **AND** the lists show the other items

#### Scenario: Git query for `inGit` fails
- **WHEN** git cannot answer which item files the last commit holds
- **THEN** one warning names the cause

### Requirement: Delete routes
The server SHALL serve `POST /api/preplan-delete` `{repo, slug}` and `POST /api/item-delete` `{repo, ids}`. Each route SHALL pass the `Origin` and `X-Sdlc-Token` checks before it reads the body. The item route SHALL delete every file of the group of each id and SHALL go on after an item that it cannot delete.

```mermaid
sequenceDiagram
  participant U as user
  participant P as page
  participant S as dashboard server
  participant F as item files
  U->>P: select items, Delete selected, then Delete
  P->>S: POST /api/item-delete with X-Sdlc-Token and ids
  S->>F: delete the repeats, then the root item, for each id
  S-->>P: 200 with deleted, alreadyGone and failed
  P-->>U: dialog closes, rows leave with the next snapshot
```

- A repeated id counts one time. The route accepts ids of both item kinds.
- The preplan route answers 200 `{deleted, alreadyGone, message}` on success.

#### Scenario: Deferred item deleted
- **WHEN** a valid request names a deferred root item that has one repeat
- **THEN** the response is 200 with `deleted` 1
- **AND** both files are gone

#### Scenario: Learning deleted
- **WHEN** two failure log entries have the same first line and a request names the id of one of them
- **THEN** only the files of the named entry are gone

#### Scenario: Write failure
- **WHEN** a repeat of the named item cannot be deleted
- **THEN** the response is 200 with one entry in `failed`
- **AND** the root item stays, so the item is still in the list

#### Scenario: One failure in a list
- **WHEN** a request names two items and one of the files has a bad header
- **THEN** the response is 200 with `deleted` 1 and one entry in `failed`
- **AND** the file with the bad header stays

#### Scenario: Already gone
- **WHEN** the named item has no file
- **THEN** the response is 200 with `alreadyGone` 1

#### Scenario: Too many ids
- **WHEN** a request has 501 ids
- **THEN** the response is 400 and no file is deleted

#### Scenario: Bad slug
- **WHEN** a preplan delete has `slug` `../x`
- **THEN** the response is 400 with code `BAD_REQUEST`
- **AND** no file is removed

#### Scenario: Bad token
- **WHEN** the `X-Sdlc-Token` header is wrong
- **THEN** the response is 403 and no file changes

#### Scenario: Results of the item route
- **WHEN** the item route gets a request of this table
- **THEN** the answer is the one of the second column

| Item request | Result |
|---|---|
| 1 to 500 good ids | 200. `deleted` counts the items, not the files |
| Id with no file | 200. It counts in `alreadyGone` |
| File that cannot be deleted or read, symlink or directory | 200. One entry in `failed`. The others stay deleted |
| Absent or empty list, bad id, over 500 ids | 400 with code `ITEM_INVALID`, nothing is deleted |
| Request over 64 KiB | 413 with code `BODY_TOO_LARGE` |

### Requirement: Delete confirm
Each preplan, deferred and learning row SHALL have a bin icon. A click SHALL open a confirm dialog. For a preplan, the dialog names the topic and says the delete cannot be undone. For an item, the dialog uses the text of "Item selection and bulk delete". A preplan with status `in progress` SHALL add the line `A preplan session can still use this topic file.` A failed delete SHALL keep the row and SHALL show the message and the suggestion.

#### Scenario: In-progress preplan
- **WHEN** the user clicks the bin icon of a topic file with status `in progress`
- **THEN** the dialog shows `A preplan session can still use this topic file.`

#### Scenario: Failed delete
- **WHEN** the delete answers 500
- **THEN** the dialog shows the message and the suggestion with a Close button
- **AND** the row stays

### Requirement: Fresh wait records
Each collect SHALL read the state files, wait records, review ledgers and preplans again. Each collect SHALL parse an evidence or history file again only when its size or modification time changed, and the item files only when a name, a size or a modification time in the directory changed.

#### Scenario: New wait record
- **WHEN** a run writes a wait record and no evidence file changes
- **THEN** the next snapshot shows the wait

#### Scenario: New evidence line
- **WHEN** a session appends one line to `cli-executions.jsonl`
- **THEN** the next snapshot counts the new command

## REMOVED Requirements

### Requirement: Learning body on open
**Reason**: The page reads the full text of both item kinds through one route.

**Migration**: Use `GET /api/item` (requirement "Item read route").
