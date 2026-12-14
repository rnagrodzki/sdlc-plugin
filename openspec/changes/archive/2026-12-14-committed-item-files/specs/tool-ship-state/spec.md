## ADDED Requirements

### Requirement: Held finding after the pull request
When the `pr` step of the live run is completed and the worktree has no change outside `.sdlc-v2/`, the `defer` action SHALL write no item file. It SHALL write the run entry with `itemHeld: true` and no `deferredId`, and the run report SHALL name the finding.

- A held finding counts as deferred in the run report.

#### Scenario: No fix commit follows
- **WHEN** the `pr` step is completed, no code file is changed, and `defer` is called for `a.go`
- **THEN** no item file is written
- **AND** the run entry and the result of `defer` have `itemHeld: true`
- **AND** the run report shows the title, the severity and the file of the finding

#### Scenario: Fix is in progress
- **WHEN** the `pr` step is completed, `a.go` has an uncommitted change, and `defer` is called
- **THEN** one item file is written and the run entry has a `deferredId`

#### Scenario: Result of defer for each state
- **WHEN** `defer` runs in a state of this table
- **THEN** the result is the one of the third column

| Step `pr` of the live run | Change outside `.sdlc-v2/` | Result of `defer` |
|---|---|---|
| Not completed | any | Item file and run entry |
| No live run | any | Item file only |
| Completed | yes | Item file and run entry. The fix commit includes the file |
| Completed | no | Run entry with `itemHeld: true` |
| Completed | git cannot answer | `InfraError`, nothing is written |
| Status is not a string | any | `DataError` that names the state file, nothing is written |

### Requirement: deferred_add adds a repeat file
For a key that an open item has, `deferred_add` SHALL add one repeat file with the new lines only. With no new line it SHALL write nothing and return `changed: false` with the id of the root item.

#### Scenario: Same text two times
- **WHEN** `deferred_add` runs twice with the same id and text
- **THEN** one file exists
- **AND** the second result has `changed: false`

#### Scenario: New text for the same key
- **WHEN** an item with key `harden-pending-plan` is open and `deferred_add` sends that key with one new line
- **THEN** a second file holds only the new line
- **AND** the result has `changed: true` and `repeats` 1

#### Scenario: Merge input
- **WHEN** `deferred_add` gets `detail.merge` `true`
- **THEN** the tool returns a `DomainError` and writes nothing

### Requirement: defer updates the fix-progress record
After a good item write, the `defer` action SHALL set the matching `healing.fixProgress` record of the live run to `deferred` and SHALL copy the `deferredId` of the run entry onto it. When the item write fails, it SHALL NOT change the record. Match: the only record with the same file, line and title, else the only `queued` or `fixing` record with the same file and line. A stored `failed` record keeps status `failed`.

#### Scenario: Defer sets the record
- **WHEN** a `queued` `fix-progress` record exists on `internal/foo.go` line 12 with title `unchecked error`
- **AND** `defer` is called for the same file, line and title
- **THEN** that record has status `deferred` and `updatedAt` set to the call time
- **AND** that record has the `deferredId` of the new run entry

#### Scenario: Defer keeps failed
- **WHEN** a `failed` `fix-progress` record matches the deferred finding
- **THEN** that record keeps status `failed` and its `updatedAt`
- **AND** that record gets the `deferredId`

#### Scenario: Defer after a fixed record
- **WHEN** a `fixed` `fix-progress` record matches the deferred finding
- **THEN** that record has status `deferred` and the `deferredId`

#### Scenario: No matching record
- **WHEN** no `fix-progress` record matches the deferred finding
- **THEN** the `defer` result is the same as with no `healing` key

#### Scenario: Failed item write
- **WHEN** the item write fails
- **THEN** the matching record is unchanged
- **AND** `summary` and `next` hold no `Fix-progress row` note

## MODIFIED Requirements

### Requirement: Action dispatch
The tool SHALL select one operation from the `action` input and SHALL return a `DomainError` that lists every accepted action when `action` is unknown.

| Action | Group | Writes |
|---|---|---|
| `begin-step` | step lifecycle | ship state file |
| `complete-step` | step lifecycle | ship state file, `.sdlc-v2/timings.json` |
| `skip` | step lifecycle | ship state file |
| `fail` | step lifecycle | ship state file |
| `start` | step lifecycle (legacy alias of `begin-step`) | ship state file |
| `complete` | step lifecycle (legacy alias of `complete-step`) | ship state file, `.sdlc-v2/timings.json` |
| `decide` | run records | ship state file |
| `defer` | run records | ship state file, item files |
| `healing_record` | run records | ship state file, item files |
| `harden_clusters` | query | nothing |
| `read` | query | nothing |
| `next` | query | nothing |
| `todos` | query | nothing |
| `report` | end of run | `.sdlc-v2/reports/` when `detail.write` is `true` |
| `cleanup` | end of run | ship state file (stamp) |
| `cleanup-pipeline` | end of run | ship state file (stamp), deletes stale state files and run directories |
| `gc` | housekeeping | deletes stale state files unless `detail.dryRun` |
| `init` | housekeeping (legacy) | new ship state file |
| `migrate` | housekeeping | renames state files |
| `history_record` | history store | `.sdlc-v2/history/runs.jsonl` |
| `deferred_add` | item store | item files |
| `deferred_list` | item store | nothing |
| `deferred_propose_followups` | item store | nothing |
| `deferred_resolve` | item store | deletes item files |
| `log-cli` | evidence | `.sdlc-v2/evidence/cli-executions.jsonl` |

#### Scenario: Unknown action
- **WHEN** the call passes `action:"bogus"`
- **THEN** the tool returns a `DomainError`
- **AND** the suggestion names every action in the table

#### Scenario: Item file actions
- **WHEN** an action of the group `item store` runs, or `defer`, or `healing_record` with kind `fixed`
- **THEN** it uses the item files in `.sdlc-v2/items/` of the active worktree
- **AND** `healing_record` with kind `fixed` deletes the item files of `deferredId`

### Requirement: Behavior with no ship state
The tool SHALL handle a branch with no ship state file per action as follows.

| Action | Result with no state file |
|---|---|
| `begin-step`, `complete-step`, `start`, `complete`, `skip`, `fail`, `decide`, `read`, `next`, `todos`, `report` | `DataError` naming the branch |
| `defer` | Succeeds; writes only the item file in `.sdlc-v2/items/` |
| `healing_record` | Succeeds with `written:false`; writes nothing |
| `harden_clusters` | Succeeds; every cluster has `alreadyHardened:false` |
| `cleanup` | Succeeds with an empty result |
| `cleanup-pipeline` | Succeeds with `currentRun.reason:"no-state-file"`; still runs the GC sweep |

#### Scenario: defer without state
- **WHEN** the call passes `action:"defer"` with valid fields on a branch with no state file
- **THEN** the call succeeds
- **AND** no run-scoped entry is written

### Requirement: defer
The `defer` action SHALL record one deferred finding in the run's `deferredFindings[]` and as one item file in `.sdlc-v2/items/` of the active worktree, and SHALL name the item file in `summary`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `detail.severity` | string | yes | `critical` \| `high` \| `medium` \| `low` \| `info`, case-insensitive | Stored lowercase. |
| `detail.file` | string | yes | plain text path | Finding's file. |
| `detail.title` | string | yes | plain text | Finding's title. |
| `detail.line` | int | no | JSON integer | Finding's line. |
| `detail.reason` | string | no | `below-threshold` \| `needs-direction` \| `disagree` \| `wont-fix` | Defaults to `below-threshold`. |
| `detail.description` | string | no | plain text | Deferring agent's reasoning. Defaults to `title`. |
| `detail.source` | string | no | plain text, e.g. `"received-review"` | Defaults to `review-below-threshold`. |

- Run entry: `{severity, file, line, title, reason, description}`.
- Item file: kind `deferred` with `key`, `created`, `source`, `priority`, `severity`, `file`, `line`, `reason` and the description as text.
- `key` is `review-deferred-<RFC3339 timestamp>-<N>`; `N` is the smallest number that no open item uses.
- `priority`: `critical`/`high` → `high`; `medium` → `medium`; `low`/`info` → `low`.
- After the `pr` step, see "Held finding after the pull request".
- A failed item write does not fail the call. `warnings` gets `Item file not written: <cause>.` plus where the finding is stored, and `next` names the `deferred_add` call with `detail.id` and `detail.description` and says not to repeat the first call.
- A JSON `null` value counts as omitted.

| Condition | Class | Message (short) |
|---|---|---|
| `severity`, `file`, or `title` missing or empty | `DomainError` | `defer: severity, file, and title are required` |
| Unknown severity | `DomainError` | `defer: detail.severity "<s>" is not a recognised review severity — accepted values are critical \| high \| medium \| low \| info` |
| Unknown reason | `DomainError` | `defer: detail.reason "<r>" is not a recognised deferral reason — accepted values are below-threshold \| needs-direction \| disagree \| wont-fix` |
| `reason`, `description`, or `source` not a string | `DomainError` | `defer: detail.<key> must be a string, got <type>` |
| `line` not an integer | `DomainError` | `defer: detail.line must be an integer, got <type>` |
| Git cannot answer the check of a held finding | `InfraError` | run `git status` in the worktree, then call `defer` again; nothing is written |

#### Scenario: Deferred with defaults
- **WHEN** the call passes `detail:{severity:"LOW", file:"a.go", title:"t"}` on a branch with state
- **THEN** the run entry has `severity:"low"`, `reason:"below-threshold"`, `description:"t"`
- **AND** one new item file has `source: review-below-threshold` and `priority: low`

#### Scenario: Source override
- **WHEN** the call passes `detail.source:"received-review"`
- **THEN** the `source` of the item file is `received-review`

#### Scenario: Persist failure named
- **WHEN** the item write fails
- **THEN** the call succeeds
- **AND** `warnings` contains `Item file not written:` and `next` contains `deferred_add`
- **AND** `next` names `detail.id`, `detail.source`, `detail.priority` and `detail.description` with their values

#### Scenario: Damaged run state
- **WHEN** `deferredFindings` in the state is not a list
- **THEN** the tool returns a `DataError` that names the key and the state file
- **AND** nothing is written

### Requirement: healing_record
The `healing_record` action SHALL validate one record of `detail.kind` `review-total`, `fixed`, `hardened`, or `fix-progress`, and SHALL write it to the live run's `healing` object.

| `detail.kind` | Required fields | Write rule |
|---|---|---|
| `review-total` | `total`, `dimensions` (non-negative integers) | Replaces `healing.reviewTotal`. |
| `fixed` | `origin` (`local-review` \| `pr-comment`), `severity` (review severity, stored lowercase), `file`, `title`; optional integer `line` (>= 1) | Appends to `healing.fixed`; a record with the same `(origin, file, line, title)` is a duplicate. Also sets the matching `healing.fixProgress` record to `fixed`, also on a duplicate. Match: the same `(origin, file, line, title)`, else the only record with the same file, line and title, else the only `queued` or `fixing` record with the same file and line. It adds no `fixProgress` record. A `fixProgress` value that is not a list does not fail the call: the `fixed` record is written, no `fixProgress` record changes, and the response carries a warning. |
| `hardened` | `phase` (`started` \| `done`), `trigger`, `classification`, `applied` (array of `{surface, action, targetFile}`, may be empty; each entry also takes optional string `rationale` and `patch`), `skipped` (non-negative integer); optional `held` (array of `{surface, action, targetFile, reason, deferredId}`, at most 100 entries, may be empty) | Upserts `healing.hardened` by `trigger`: `done` replaces a stored `started`; any other repeat is a duplicate. An empty `rationale` or `patch` stores no key. A `patch` over 1536 bytes is cut to at most 1536 bytes on a UTF-8 boundary, and the entry gets `patchCut: true`. An absent `held` stays absent; `held: []` is stored as `[]`. |
| `fix-progress` | The `fixed` fields plus `status` (`queued` \| `fixing` \| `fixed` \| `failed` \| `deferred`) | Upserts `healing.fixProgress` on `(origin, file, line, title)`: the same status changes nothing; a stored final status (`fixed`, `failed`, `deferred`) is kept against `queued` or `fixing`; a `deferred` status keeps a stored `failed`; any other change replaces the record, keeps `firstAt` and `deferredId`, and sets `updatedAt`; at most 200 records. |

- `applied[].surface` is one of `plan-guardrails`, `execute-guardrails`, `review-dimensions`, `copilot-instructions`, `error-report-skill`, `skill-recommendation`.
- `held[].surface` takes the same values as `applied[].surface`. `held[].reason` is one of `pending-stored`, `pending-not-stored`, `not-processed`.
- `held[].deferredId` is required for reason `pending-stored` and absent for the other reasons. Two entries can share one `deferredId`. The tool does not check that `held` lists every item of the harden summary, and does not check `deferredId` against the stored deferred items.
- The 1536-byte patch limit is fixed; no setting changes it. Only the tool sets `patchCut`.
- A `hardened` record without `rationale`, `patch` and `held` stays valid against the ship state schema.
- Each `review-total`, `fixed`, and `hardened` record gets `recordedAt`. A `fix-progress` record gets `firstAt` and `updatedAt`.
- A `fix-progress` write never changes `healing.fixed`.
- A `fixed` write that sets a `fixProgress` record keeps its `firstAt` and sets `updatedAt` to the `recordedAt` of the call.
- Input is validated before the state lookup. A DomainError of kind `hardened` writes nothing.
- With no state file, or a state with `pipelineCompletedAt` set, the call succeeds and writes nothing.

| Output field | Meaning |
|---|---|
| `summary` | `healing_record <kind>: <narration>`; narration is `recorded`, `replaced started record`, `already recorded — no change`, `fix-progress row set to fixed`, `kept <status>`, or `no live ship run on this branch — healing not recorded`. |
| `kind` | The kind. |
| `written` | `true` only when this call changed the state file. |
| `record` | The record as stored after the call: `recordedAt` for `review-total`, `fixed` and `hardened`; `status`, `firstAt` and `updatedAt` for `fix-progress`. On a no-op call, and on a repeat `fixed` call that only sets its `fixProgress` row, it is the stored entry. With no live run it is the validated incoming record. |
| `fixRow` | Kind `fixed` only, when the call changed the status of a `fixProgress` record: `{status, prior, updatedAt}`. |
| `warnings` | Kind `fixed` only, when `healing.fixProgress` is not a list: one warning that names the state file. The warning is also at the end of `summary` and `next`. |
| `next` | Every kind returns it. Kinds `fix-progress` and `fixed` use id `continue-fix-pass`; with `detail.deferredId`, the instruction of kind `fixed` names the deferred item; when kind `fixed` changed a row, the instruction names the prior status. Kind `review-total` uses id `continue-after-review-total`. Kind `hardened` uses id `continue-harden`: phase `started` asks for the `done` record, and phase `done` ends the harden run. |

| Condition | Class | Message (short) |
|---|---|---|
| `kind` missing | `DomainError` | `healing_record: detail.kind is required — accepted values are review-total \| fixed \| hardened \| fix-progress` |
| Unknown `kind`, `origin`, `severity`, `phase`, or `status` | `DomainError` | `healing_record: detail.<field> "<v>" is not a recognised ... — accepted values are ...` |
| Unknown `applied[].surface` | `DomainError` | `healing_record: detail.applied[<i>].surface "<s>" is not a harden surface id — accepted values are ...` |
| `applied[].rationale` or `applied[].patch` is not a string | `DomainError` | names `detail.applied[<i>].<field>`; the Suggestion names the optional `rationale` and `patch` fields |
| `applied[].patchCut` sent by the caller | `DomainError` | `detail.applied[<i>].patchCut is set by the tool — remove it` |
| `held` is not a list, or a `held` entry is not an object or misses `surface`, `action` or `targetFile` | `DomainError` | names `detail.held` or `detail.held[<i>].<field>` |
| `held` has more than 100 entries | `DomainError` | `detail.held has <n> entries — the limit is 100`; Suggestion `Send at most 100 held entries, then retry ship_state healing_record.` |
| Unknown `held[].surface` or `held[].reason` | `DomainError` | names the field and lists the accepted values |
| `held[].deferredId` missing with `pending-stored`, present with another reason, empty, or not a string | `DomainError` | names the `deferredId` rule |
| Required field missing | `DomainError` | `healing_record: detail.<field> is required for kind "<kind>"` |
| Integer field negative or fractional | `DomainError` | `healing_record: detail.<field> must be a non-negative integer, got ...` |
| New `fix-progress` key when 200 records exist | `DomainError` | `healing_record: data.healing.fixProgress holds 200 records — the cap for one run` |
| `line` below 1 | `DomainError` | `healing_record: detail.line must be >= 1, got <n>` |
| Stored `healing.fixed`, `healing.hardened` or `healing.fixProgress` is not a list, or `healing` is not an object (except `healing.fixProgress` on kind `fixed`, which gives a warning) | `DataError` | `healing_record: data.healing.<key> in <state file> is not a list — the ship state is damaged` |

#### Scenario: Fixed duplicate
- **WHEN** the same `fixed` record is sent twice
- **THEN** the second response has `written:false` and narration `already recorded — no change`

#### Scenario: Hardened done replaces started
- **WHEN** a `started` record exists for trigger `T` and a `done` record for `T` is sent
- **THEN** narration is `replaced started record` and `healing.hardened` has one entry for `T`

#### Scenario: No live run
- **WHEN** the state has `pipelineCompletedAt` set
- **THEN** the call succeeds with `written:false` and narration `no live ship run on this branch — healing not recorded`

#### Scenario: Fix progress status change
- **WHEN** a `fix-progress` record with status `queued` exists and the same key is sent with status `fixing`
- **THEN** `healing.fixProgress` has one record for the key with status `fixing`
- **AND** its `firstAt` does not change

#### Scenario: Deferred keeps failed
- **WHEN** a `fix-progress` record has status `failed` and the same key is sent with status `deferred`
- **THEN** the response has `written:false` and narration `kept failed`
- **AND** `record` is the stored record with status `failed`

#### Scenario: Final status kept against a late queued
- **WHEN** a `fix-progress` record has status `fixed` and the same key is sent with status `queued`
- **THEN** the response has `written:false`, narration `kept fixed`, and `record.status` `fixed`

#### Scenario: Cap reached
- **WHEN** `healing.fixProgress` holds 200 records and a new key is sent
- **THEN** the tool returns a `DomainError` and writes nothing

#### Scenario: Fixed call sets the fix record
- **WHEN** a `fix-progress` record with status `queued` exists for key `K`
- **AND** a `fixed` record with key `K` is sent
- **THEN** the `fix-progress` record for `K` has status `fixed`
- **AND** its `firstAt` does not change

#### Scenario: Fixed call with a changed title
- **WHEN** the only `queued` `fix-progress` record on `internal/foo.go` line 12 has title `unchecked error`
- **AND** a `fixed` record for `internal/foo.go` line 12 with title `unchecked err` is sent
- **THEN** that `fix-progress` record has status `fixed`
- **AND** `healing.fixProgress` has the same number of records

#### Scenario: Two open records on one line
- **WHEN** two `queued` `fix-progress` records on one file and line have other titles than the `fixed` record
- **THEN** no `fix-progress` record changes

#### Scenario: Repeat fixed call repairs the record
- **WHEN** `healing.fixed` already holds the `fixed` record and its `fix-progress` record has status `queued`
- **AND** the same `fixed` record is sent again
- **THEN** the response has `written:true` and narration `fix-progress row set to fixed`
- **AND** `record` is the stored `fixed` record
- **AND** `fixRow` is `{status:"fixed", prior:"queued", updatedAt:<call time>}`

#### Scenario: Fixed call with a damaged fix-progress list
- **WHEN** `healing.fixProgress` is not a list
- **AND** a `fixed` record is sent, with or without `deferredId`
- **THEN** the call succeeds and writes the `fixed` record
- **AND** `healing.fixProgress` is unchanged
- **AND** `summary`, `next` and `warnings` hold `Fix-progress row not updated: data.healing.fixProgress in <path> is not a list — the ship state is damaged. Tell the user to repair the ship state file <path> (set the damaged key to {} or [], or remove it).`
- **AND** with `deferredId` the item files of that id are deleted

#### Scenario: Next for each kind
- **WHEN** a `review-total` record is stored
- **THEN** the response has `next` id `continue-after-review-total`
- **AND** a stored `hardened` record gives `next` id `continue-harden`, with an instruction that differs for phase `started` and phase `done`
- **AND** a stored `fixed` record with no `deferredId` gives `next` id `continue-fix-pass`

#### Scenario: Old hardened record form
- **WHEN** a `hardened` record is sent whose `applied` entries have only `surface`, `action` and `targetFile`, with no `held` key
- **THEN** the stored entries have no `rationale`, `patch` or `patchCut` key
- **AND** the stored record has no `held` key

#### Scenario: Empty rationale and patch
- **WHEN** an `applied` entry has `rationale: ""` and `patch: ""`
- **THEN** the stored entry has no `rationale` key and no `patch` key

#### Scenario: Empty held list
- **WHEN** a `hardened` record is sent with `held: []`
- **THEN** the stored record has `held: []`

#### Scenario: Patch at the limit
- **WHEN** an `applied` entry has a `patch` of exactly 1536 bytes
- **THEN** the stored `patch` is whole and the entry has no `patchCut` key

#### Scenario: Patch over the limit
- **WHEN** an `applied` entry has a `patch` of 1537 ASCII bytes
- **THEN** the stored `patch` has 1536 bytes
- **AND** the entry has `patchCut: true`

#### Scenario: Multi-byte character at the cut point
- **WHEN** a multi-byte character spans byte 1536 of a `patch`
- **THEN** the stored `patch` is valid UTF-8 and has at most 1536 bytes
- **AND** the entry has `patchCut: true`

#### Scenario: Caller sends patchCut
- **WHEN** an `applied` entry at index 0 has `patchCut: true`
- **THEN** the tool returns a `DomainError` with `detail.applied[0].patchCut is set by the tool — remove it`
- **AND** the state file does not change

#### Scenario: Held list at and over the limit
- **WHEN** a `hardened` record has 100 `held` entries
- **THEN** the record is stored with 100 `held` entries
- **AND** the same record with 101 `held` entries returns a `DomainError` with `detail.held has 101 entries — the limit is 100` and the Suggestion `Send at most 100 held entries, then retry ship_state healing_record.`

#### Scenario: Pending-stored entry with no deferred id
- **WHEN** a `held` entry has reason `pending-stored` and no `deferredId`
- **THEN** the tool returns a `DomainError` that names the `deferredId` rule
- **AND** the state file does not change

#### Scenario: Deferred id with another reason
- **WHEN** a `held` entry has reason `not-processed` and `deferredId` `harden-pending-plan`
- **THEN** the tool returns a `DomainError` that names the `deferredId` rule

#### Scenario: Two held entries share one deferred id
- **WHEN** two `held` entries have reason `pending-stored` and `deferredId` `harden-pending-dimensions`
- **THEN** the record is stored with both entries

### Requirement: Deferred store actions
The `deferred_add`, `deferred_list`, `deferred_propose_followups`, and `deferred_resolve` actions SHALL read and write the item files of kind `deferred` in `.sdlc-v2/items/` of the active worktree without needing ship state.

| Action | Input | Output |
|---|---|---|
| `deferred_add` | `detail.id` (stored as the key), `detail.description` required; `detail.created` (default now), `detail.source`, `detail.priority` (default `medium`) | `{ok, id, key, changed, repeats, file, created, source, priority, description, warnings, next}`; `id` is the item id, and `file` to `description` are the stored values after the mask and the cut |
| `deferred_list` | optional `detail.ids` (item ids or keys) | `{issues, openCount}`; open groups only, each with `key` and `repeats`; `issues` is `[]` when empty |
| `deferred_propose_followups` | none | `{openCount, groups, display}`; `groups` holds open items keyed by priority |
| `deferred_resolve` | `detail.id` required, an item id or a key | `{ok:true, id, key, deletedFiles, alreadyClosed, warnings, next}`; deletes the files of the group. `alreadyClosed: true` for an item id with no file |

#### Scenario: Resolve unknown id
- **WHEN** the call passes `action:"deferred_resolve"` with a key that no open item has
- **THEN** the tool returns a `DomainError`

#### Scenario: Resolve a closed item id
- **WHEN** the call passes `action:"deferred_resolve"` with an item id that has no file
- **THEN** the call succeeds with `alreadyClosed: true`

#### Scenario: Key of two groups
- **WHEN** two root items have the key `lint-fail` and `deferred_resolve` gets that key
- **THEN** the tool returns a `DomainError` with both item ids
- **AND** no file is deleted

#### Scenario: Empty store
- **WHEN** no item file exists and the call passes `action:"deferred_propose_followups"`
- **THEN** `openCount` is `0`

#### Scenario: Errors of the deferred actions
- **WHEN** a call matches a condition of this table
- **THEN** the tool returns the error of the row

| Condition | Class | Message (short) |
|---|---|---|
| Missing `detail`, `id`, or `description` | `DomainError` | `deferred_add: detail.id is required` / `detail.description is required` |
| `detail.merge` in `deferred_add` | `DomainError` | `Remove detail.merge. A repeat with new text always adds a file.` |
| Missing `detail.id` on resolve | `DomainError` | `deferred_resolve: detail.id is required` |
| Unknown key on resolve | `DomainError` | call `deferred_list` for valid ids |
| Key that names two groups on resolve | `DomainError` | names both item ids; nothing is deleted |
| Id of a failure log entry on resolve | `DomainError` | use `learnings_log` with action `remove` |
| File with a bad header or over 64 KiB, symlink or directory on resolve | `DataError` | names the file; it stays |
| Item directory is full on add | `DataError` | names the limit of 5000 files and how to close items |
| Item directory cannot be read or written | `InfraError` | check the access rights of `.sdlc-v2/items` |

#### Scenario: File that a list skips
- **WHEN** `deferred_list` skips a file that no reader accepts
- **THEN** `warnings` names the file

### Requirement: defer stores the deferred id
The `defer` action SHALL write the item file first and SHALL store the id of the root item as `deferredId` on the run entry. When the item write fails, the run entry SHALL have no `deferredId` and `warnings` SHALL name the cause.

#### Scenario: Item written
- **WHEN** `defer` runs with reason `below-threshold` on file `a.go`
- **THEN** the run entry has a `deferredId` that names an item file in `.sdlc-v2/items/`

#### Scenario: Same file, needs direction
- **WHEN** two `defer` calls with reason `needs-direction` name file `a.go`
- **THEN** the second call adds a repeat file of the first item
- **AND** both run entries have the same `deferredId`

### Requirement: healing_record resolves a deferred id
The `healing_record` action with kind `fixed` and `detail.deferredId` SHALL delete the item files of that id and SHALL set `fixedInRun:true` on the run entry with that id. An id with no file SHALL count as resolved.

#### Scenario: Fix pass fix
- **WHEN** `healing_record` gets kind `fixed` with the `deferredId` of a run entry
- **THEN** the item files of that id are deleted
- **AND** the run entry has `fixedInRun:true`

#### Scenario: Unknown deferred id
- **WHEN** `detail.deferredId` names no run entry
- **THEN** the tool returns a DomainError and writes nothing

### Requirement: Compact deferred follow-ups
`deferred_propose_followups` SHALL return each group item as `{id, priority, source, created, title}`, with `title` the first non-blank line of the description cut to at most 80 runes; an item with an empty description SHALL get the title `Deferred follow-up <id>`, which is not cut. `deferred_list` with `detail.ids` (1 to 50 item ids or keys, each a non-empty string) SHALL return only those items, in full.

#### Scenario: Long description
- **WHEN** an open item has a 400-character first line
- **THEN** its `title` has at most 80 runes and ends with `…`

#### Scenario: Too many ids
- **WHEN** `deferred_list` gets 51 ids
- **THEN** the call returns a DomainError with the message `deferred_list: detail.ids has 51 ids, the limit is 50`

#### Scenario: Unknown id
- **WHEN** `deferred_list` gets an id or a key that no open item has
- **THEN** the call returns a DomainError that names the id

## REMOVED Requirements

### Requirement: Deferred store merge and bounds
**Reason**: An open item file is never changed for a repeat, and one JSON file with a size limit no longer exists.

**Migration**: Use "Repeat of an open item" and "Item limits" of capability `item-files`. Remove `detail.merge` from each `deferred_add` call.

### Requirement: defer sets the fix-progress record
**Reason**: The record follows the write of an item file and no longer the write of one JSON file.

**Migration**: Use the requirement "defer updates the fix-progress record".
