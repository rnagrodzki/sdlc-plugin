# tool-ship-state Specification

## Purpose
MCP tool `ship_state` reads and updates the ship pipeline's run state: step lifecycle, decisions, deferred findings, self-healing records, resume data, cleanup, garbage collection, the end-of-run report, and the durable history store. The `ship` skill and its sub-skills (`received-review`, `harden`, `deferred`) call it throughout a run. Output follows docs/internal/mcp-output-contract.md.

## Requirements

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

### Requirement: Common inputs and state lookup
The tool SHALL resolve the ship state file for `detail.branch`, or for the current git branch when `detail.branch` is absent, as the newest `.sdlc-v2/runs/ship-<branch-slug>-<timestamp>.json` under the main worktree root.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `action` | string | yes | enum, see the actions table | Operation to run. |
| `step` | string | for `begin-step`, `complete-step`, `start`, `complete`, `skip`, `fail`, `decide` | plain text, e.g. `"review"` | Step name. |
| `detail` | object | no | JSON object, e.g. `{"branch":"feat/x"}` | Action-specific fields; all action parameters travel here. |
| `sessionId` | string | no | plain text | Stamped into the state by `init`. |
| `detail.branch` | string | no | plain text branch name | Branch whose state to use. |
| `detail.stateFile` | string | no | absolute path | Read this file directly. Honored only by `begin-step`, `complete-step`, `next`, `todos`. |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Required `step` missing | `DomainError` | `<action>: step is required` |
| Branch cannot be resolved | `DomainError` | `could not determine branch: ...` / pass the branch explicitly |
| No state file for the branch | `DataError` | `no ship state found for branch "<b>"` |
| `step` not in the state's `steps[]` | `DataError` | `step "<s>" not found in state` / run `read` for valid names |
| `detail.stateFile` does not exist | `DataError` | `state file not found: <path>` |
| `detail.stateFile` is not valid JSON | `DomainError` | `failed to parse state file <path>: ...` |
| `detail.stateFile` cannot be read | `InfraError` | `read state file <path>: ...` |
| State file write fails | `InfraError` | `write ship state to <path>: ...` |

- Every input-validation message starts with the action name.
- A failed `step` lookup leaves the state file unchanged.
- The branch slug must match exactly: a file for a branch whose slug only starts with this slug (e.g. `feat-x-2` for `feat-x`) is never used.

#### Scenario: Other branch with a longer slug
- **WHEN** only `ship-feat-errs-2-20260101T000000Z.json` exists
- **AND** the call passes `action:"read"` with `detail.branch:"feat/errs"`
- **THEN** the tool returns a `DataError` `no ship state found for branch "feat/errs"`

#### Scenario: Step missing
- **WHEN** the call passes `action:"skip"` with no `step`
- **THEN** the tool returns a `DomainError` naming the `step` field

#### Scenario: No state for branch
- **WHEN** the call passes `action:"read"` and `detail.branch:"feat/none"` has no state file
- **THEN** the tool returns a `DataError` whose message names `feat/none`

#### Scenario: stateFile bypasses branch lookup
- **WHEN** the call passes `action:"next"` and `detail.stateFile` pointing at a valid state file
- **THEN** the tool reads that file without resolving a branch

#### Scenario: Unknown step name
- **WHEN** the call passes `action:"begin-step"` and `step:"bogus"`
- **THEN** the tool returns a `DataError` naming `bogus`
- **AND** the state file bytes are unchanged

### Requirement: Repeated step names
When a step name occurs more than once in `steps[]`, `begin-step`, `complete-step`, `start`, `complete`, `skip` and `fail` SHALL act on one entry with that name, selected as the table says.

| Entries with the name | Selected entry |
|---|---|
| At least one is not `completed` or `skipped` | The first such entry |
| All are `completed` or `skipped` | The first entry with the name |

- The `<pos>` in the narration `summary` is the position of the selected entry, taken before the action changes its status.
- The journal key of the selected entry is `<step>` for the first entry with the name and `<step>#<n>` for the n-th entry (n ≥ 2).

#### Scenario: Skip the second commit
- **WHEN** `steps[]` is `commit`, `harden`, `commit`, `pr`, the first `commit` and `harden` are `completed`, and the call passes `action:"skip"` with `step:"commit"`
- **THEN** the third entry is `skipped`
- **AND** the first entry is still `completed` with its old `result` and `completedAt`
- **AND** `summary` is `Step 'commit' skipped (3 of 4).`

#### Scenario: Retry of a failed first commit
- **WHEN** `steps[]` is `commit`, `harden`, `commit`, the first `commit` is `failed`, and the call passes `action:"begin-step"` with `step:"commit"`
- **THEN** the first entry is `in_progress`
- **AND** the third entry is still `pending`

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

### Requirement: Step lifecycle
The tool SHALL move a `steps[]` entry between `pending`, `in_progress`, `completed`, `skipped`, and `failed` only through the lifecycle actions, and SHALL NOT check the target step's own current status before changing it.

Status transitions of one `steps[]` entry:

```mermaid
stateDiagram-v2
    [*] --> pending: ship_prepare seeds the entry
    pending --> in_progress: begin-step
    pending --> skipped: skip
    in_progress --> completed: complete-step with outcome success
    in_progress --> failed: fail, or complete-step with outcome failure
    failed --> in_progress: begin-step on resume
    completed --> [*]: cleanup stamps the run
    skipped --> [*]: cleanup stamps the run
    failed --> [*]: cleanup stamps the run
```

| Action | New `status` | Fields set |
|---|---|---|
| `begin-step`, `start` | `in_progress` | `startedAt` |
| `complete-step` (outcome `success`), `complete` | `completed` | `completedAt`; `result` when `detail.result` is present |
| `complete-step` (outcome `failure`) | `failed` | `error` from `detail.result` when present; no `completedAt` |
| `skip` | `skipped` | `completedAt`; `reason` when `detail.reason` is present |
| `fail` | `failed` | `error` when `detail.error` is present; no `completedAt` |

- `decide` never changes any `steps[]` entry.

#### Scenario: Failure outcome stores result as error
- **WHEN** the call passes `action:"complete-step"`, `detail.outcome:"failure"`, and `detail.result:"boom"`
- **THEN** the step's `status` is `failed` and its `error` is `"boom"`

#### Scenario: Retry after failure
- **WHEN** a step is `failed` and the call passes `action:"begin-step"` for it
- **THEN** the step's `status` becomes `in_progress`

### Requirement: Proceed gate on begin-step
The `begin-step` action SHALL return a `DomainError` when any earlier entry in `steps[]` blocks progress.

- A `pending` entry blocks unless it has a `condition` key.
- An `in_progress` or `failed` entry always blocks.
- A `completed` or `skipped` entry never blocks.
- Message: `cannot begin step "<s>" — prior step(s) not terminal-OK: <name>=<status>, ...; complete or skip the blocking step(s) first`.
- The legacy `start` action has no gate.

#### Scenario: Pending predecessor blocks
- **WHEN** `execute` is `pending` without `condition` and the call begins `commit`
- **THEN** the tool returns a `DomainError` naming `execute=pending`

#### Scenario: Skipped predecessor
- **WHEN** `execute` is `skipped` and the call begins `commit`
- **THEN** `commit` becomes `in_progress`

#### Scenario: Conditional pending predecessor
- **WHEN** an earlier entry is `pending` with a `condition` key
- **THEN** it does not block `begin-step`

#### Scenario: Failed predecessor blocks
- **WHEN** `execute` is `failed` and the call begins `commit`
- **THEN** the tool returns a `DomainError` naming `execute=failed`

### Requirement: Step narration output
The lifecycle actions and `decide`/`defer` SHALL return a narration whose fields depend on the action, as the table says.

| Field | Meaning |
|---|---|
| `summary` | One line, e.g. `Step '<s>' started (<pos> of <total>).`, `Step '<s>' completed in <dur> (<pos> of <total>).`, `Step '<s>' failed (<pos> of <total>).`, `Step '<s>' skipped (<pos> of <total>).`, `Decision recorded for step '<s>'.` |
| `display` | Markdown progress block of every step. All these actions; see the detail-level requirement. `defer` with no state file never returns it. |
| `timing` | `{stepSeconds, pipelineSeconds, idleSeconds, human}`; `complete-step`/`complete` only, when computable. |
| `next` | `{id, instruction, etaSeconds, etaBasis}`; `begin-step`, `complete-step`, `start`, `complete` only. `instruction` is `Dispatch the <step> sub-skill.` |
| `todos` | `begin-step`/`complete-step` only: task list (see `todos`). |
| `alreadyDone` | `begin-step` only: `true` when the journal entry of the selected step entry exists in the state (`sideEffects.<step>`, or `sideEffects.<step>#<n>` for a repeated name). |
| `issueCount`, `issueHighlights` | `complete-step` only, when `issues[]` is non-empty: total count and the last 5 issues as `[severity] summary` lines. |

- `begin-step`'s `next.id` is the step it began.
- `complete-step`'s `next` is the first blocking step; it is absent when no step blocks.
- `etaSeconds`/`etaBasis` appear when `.sdlc-v2/timings.json` has samples for `ship:<step>`.

#### Scenario: alreadyDone from journal
- **WHEN** the state holds `sideEffects.pr` and the call begins `pr`
- **THEN** `alreadyDone` is `true`

#### Scenario: Second commit not done by the first commit's journal entry
- **WHEN** `steps[]` has `commit` twice, the first is `completed`, the state holds only `sideEffects.commit`, and the call begins `commit`
- **THEN** `alreadyDone` is `false`

#### Scenario: No next at pipeline end
- **WHEN** `complete-step` finishes the last blocking step
- **THEN** `next` is absent

### Requirement: Step timing records
On `complete-step` and `complete`, the tool SHALL record the step's duration in `.sdlc-v2/timings.json` under key `ship:<step>`, except for `await-remote-review`.

#### Scenario: Duration recorded
- **WHEN** `review` completes with both `startedAt` and `completedAt` set
- **THEN** `.sdlc-v2/timings.json` holds a sample under `ship:review`

#### Scenario: Human wait step not recorded
- **WHEN** `await-remote-review` completes
- **THEN** no sample is recorded under `ship:await-remote-review`

### Requirement: complete-step outcome input
The `complete-step` action SHALL accept `detail.outcome` of `"success"` (default) or `"failure"` and SHALL return a `DomainError` for any other value.

- Message: `complete-step: outcome must be "success" or "failure", got <value>`.

#### Scenario: Invalid outcome
- **WHEN** the call passes `detail.outcome:"done"`
- **THEN** the tool returns a `DomainError`

### Requirement: fail records an issue
The `fail` action SHALL set `lastFailedStep` to the step name and append one entry to `issues[]`.

```text
{step:<s>, severity:"error", category:"ship-fail", summary:"Step <s> failed", detail:<detail.error as text>, timestamp:<RFC3339 UTC>}
```

- Only `detail.error` is read; a non-string `detail.error` is stored as given and rendered as text in `detail`.
- A state file with no `issues` key gets one.

#### Scenario: Fail appends issue
- **WHEN** the call passes `action:"fail"`, `step:"review"`, `detail.error:"timeout"`
- **THEN** `lastFailedStep` is `"review"`
- **AND** `issues[]` ends with `{step:"review", severity:"error", category:"ship-fail", summary:"Step review failed", detail:"timeout"}`

### Requirement: Narration detail level
For `begin-step`, `complete-step`, `start`, `complete`, `skip`, `fail`, `decide`, and `defer`, the tool SHALL accept `detail.detail` of `"full"` (default) or `"concise"`, and SHALL return a `DomainError` for any other string.

- `"concise"` omits `display` on `skip`, `fail`, `decide`, `defer`.
- `begin-step`, `complete-step`, `start`, `complete` always include `display`.

#### Scenario: Concise skip
- **WHEN** the call passes `action:"skip"` with `detail.detail:"concise"`
- **THEN** the response has no `display`

#### Scenario: Invalid detail level
- **WHEN** the call passes `detail.detail:"verbose"`
- **THEN** the tool returns a `DomainError`

### Requirement: decide
The `decide` action SHALL append `{step, decision, at}` to `decisions[]`, with `decision` taken from `detail.text` and `at` set to the call time (RFC 3339 UTC), without checking `step` against `steps[]`. A blank, absent or longer than 2000 runes `detail.text` SHALL return a DomainError and write nothing.

#### Scenario: Decision for a step with no entry
- **WHEN** the call passes `action:"decide"`, `step:"received-review"`, `detail.text:"fixed 3"`
- **THEN** `decisions[]` ends with `{step:"received-review", decision:"fixed 3", at:<now>}`

#### Scenario: Blank text
- **WHEN** the call passes `action:"decide"`, `step:"pr"` and no `detail.text`
- **THEN** the call returns a DomainError with the message `decide: detail.text is required`
- **AND** `decisions[]` does not change

#### Scenario: Text over the limit
- **WHEN** `detail.text` has 2001 runes
- **THEN** the call returns a DomainError that names the limit 2000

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

### Requirement: harden_clusters
The `harden_clusters` action SHALL group `detail.findings` into at most 5 clusters keyed by file, without writing any state.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `detail.findings[].file` | string | yes | non-empty path | Cluster key. |
| `detail.findings[].severity` | string | yes | review severity, case-insensitive | Stored lowercase. |
| `detail.findings[].verdict` | string | yes | `agree-will-fix` \| `agree-won't-fix` \| `disagree` \| `needs-direction` \| `not-evaluated` | Reviewer verdict. `not-evaluated` only with reason `below-threshold`. |
| `detail.findings[].title`, `.body` | string | no | plain text | Rendered into `failureText`. |
| `detail.findings[].reason` | string | no | deferral reason | Decides the output list. |
| `detail.findings[].line` | number | no | line number | Copied to the output lists. |
| `detail.findings[].deferredId` | string | no | deferred item id | Needed for `fixNow`. |
| `detail.findings[].fixedInRun` | bool | no | `true` after a fix-pass fix | Removes the finding from `fixNow`. |

- A finding with `reason:"below-threshold"` joins the cluster of its file only when the file has another finding.
- A file whose only finding is a disagree (`verdict:"disagree"` or `reason:"disagree"`) goes to `loneDisagree`.
- Clusters sort by finding count (most first), then file path; files past the fifth go to `suppressed`, sorted.
- `failureText` is `[<severity>] <title> — <verdict>\n<body>` per finding, joined by a blank line; every `"` becomes `'` and every `\` becomes `/`; capped at 4096 characters. `fixedInRun` does not change it.
- `alreadyHardened` is `true` when `failureText` equals a `healing.hardened[].trigger` of either phase in the branch's state after each is trimmed of surrounding white space, capped at 200 characters, and trimmed again.
- `dirtySurfaces` lists which of `.sdlc-v2/config.toml`, `.sdlc-v2/review-dimensions`, `.github/instructions` have uncommitted changes in the active worktree (`git status --porcelain`).
- `fixNow` holds `below-threshold` findings with a `deferredId` and `fixedInRun` false. `staysDeferred` holds `below-threshold` findings with no `deferredId` and every `needs-direction` finding. `evidenceOnly` holds `disagree` and `wont-fix` findings.

| Output field | Meaning |
|---|---|
| `clusters` | `[{key, findings, failureText, alreadyHardened}]` |
| `suppressed`, `loneDisagree`, `dirtySurfaces` | Path lists; `[]` never `null`. |
| `fixNow`, `staysDeferred`, `evidenceOnly` | Finding lists; `[]` never `null`. |
| `narration` | `harden_clusters: <n> cluster(s), <s> suppressed, <l> lone-disagree file(s), <d> dirty surface(s).` |
| `next` | `no clusters — skip`, `no clusters to harden. Run one fix pass for <m> fix-now finding(s)`, `all clusters already hardened — commit leftover edits`, `dispatch <n> cluster(s) with alreadyHardened:false, one at a time`, or `dispatch <n> cluster(s), then run one fix pass for <m> fix-now finding(s)` |

| Condition | Class | Message (short) |
|---|---|---|
| `findings` missing or not an array | `DomainError` | `harden_clusters: detail.findings is required` / `must be an array` |
| Bad finding field | `DomainError` | `harden_clusters: detail.findings[<i>].<field> ...` |
| `not-evaluated` with another reason | `DomainError` | `harden_clusters: detail.findings[<i>].verdict not-evaluated needs reason below-threshold ...` |
| `git status` fails | `DomainError` | `harden_clusters: git status failed: ...` |

#### Scenario: Trigger without the trailing newline
- **WHEN** a finding has an empty `body`, so its `failureText` ends with a newline
- **AND** the state holds a `healing.hardened[].trigger` equal to that text without the newline
- **THEN** the cluster has `alreadyHardened:true`

#### Scenario: Quote-safe failure text
- **WHEN** a finding title contains `"` and `\`
- **THEN** `failureText` contains `'` and `/` in their place

#### Scenario: Cap at five
- **WHEN** findings span 6 files with 1 finding each
- **THEN** `clusters` has 5 entries in alphabetical order
- **AND** `suppressed` holds the sixth file

#### Scenario: Git status failure
- **WHEN** `git status --porcelain` fails
- **THEN** the tool returns a `DomainError`, never an empty `dirtySurfaces`

#### Scenario: First status line keeps its status column
- **WHEN** the only change in the active worktree is an unstaged edit to tracked `.sdlc-v2/config.toml`, so `git status --porcelain` prints ` M .sdlc-v2/config.toml` as its first line
- **THEN** `dirtySurfaces` is `[".sdlc-v2/config.toml"]`

#### Scenario: Below-threshold finding alone
- **WHEN** the only finding is `below-threshold` with `deferredId` `review-deferred-x-1` and verdict `not-evaluated`
- **THEN** `clusters` is empty
- **AND** `fixNow` has 1 entry
- **AND** `next` is `no clusters to harden. Run one fix pass for 1 fix-now finding(s)`

#### Scenario: Fixed finding on resume
- **WHEN** the same input is sent again with `fixedInRun:true` on the fix-now finding
- **THEN** `fixNow` is empty
- **AND** each `failureText` is the same as before

### Requirement: read returns state and report data
The `read` action SHALL return the full state object plus a computed `reportData` object, and SHALL NOT modify the state file.

| `reportData` field | Meaning |
|---|---|
| `version` | Always `""`. |
| `bump`, `bumpSource` | `flags.bump` and `sources.bump`. |
| `preRelease`, `preReleasePolicy` | From the state's `versionCfg`; omitted when empty. |
| `stepsTotal`, `stepsCompleted`, `stepsSkipped`, `stepsFailed` | Counts over `steps[]`. |
| `stepsPending` | Count of every other status, `in_progress` included. |
| `duration` | Humanized `startedAt` → `pipelineCompletedAt`, or → now. |
| `decisions` | `"<step>: <decision>"` strings. |
| `deferredFindings` | Count of `deferredFindings[]` entries without `fixedInRun:true`. |
| `binaryVersion` | String fields of the state's `binaryVersion`. |
| `reviewLedger` | `{total, fixed, deferredByReason, unaccounted}` or `null`. |
| `reviewLedgerNote` | `review did not run or its total was not recorded`; only when `reviewLedger` is `null`. |
| `healing` | The state's `healing` object, or `{}`. |

- `reviewLedger.total` is `healing.reviewTotal.total`; `null` when that is not an integer.
- `reviewLedger.fixed` counts only `healing.fixed` records with `origin:"local-review"`.
- `reviewLedger.deferredByReason` counts `deferredFindings[]` entries without `fixedInRun:true` by `reason`; a missing reason counts as `below-threshold`.
- `reviewLedger.unaccounted` is `total - fixed - deferred` and is never clamped.

#### Scenario: Ledger with a negative gap
- **WHEN** `reviewTotal.total` is 2, one `local-review` fix and two deferrals exist
- **THEN** `reviewLedger.unaccounted` is `-1`

#### Scenario: No review total
- **WHEN** no `review-total` record exists
- **THEN** `reportData.reviewLedger` is `null`
- **AND** `reportData.reviewLedgerNote` is `review did not run or its total was not recorded`

#### Scenario: Fix-pass fix counts once
- **WHEN** `reviewTotal.total` is 3, all 3 findings are deferred, and one entry has `fixedInRun:true` with its `local-review` fix record
- **THEN** `reviewLedger` is `fixed 1`, deferred 2, `unaccounted 0`

### Requirement: read attaches a resume briefing
The `read` action SHALL attach `resumeBriefing` when the run is not stamped `pipelineStatus:"completed"`, some step blocks progress, and at least one step has started.

- "Blocks" uses the proceed-gate rule: `pending` without `condition`, `in_progress`, or `failed`.
- The last step is the `in_progress` entry, else the last entry with `startedAt`.
- A `failed` last step still reports `resumable:true`; `read` never errors for it.
- A freshly initialized run (nothing started) has no `resumeBriefing`.
- A run stamped `pipelineStatus:"completed"` has no `resumeBriefing`, even when a step ended `failed`.

| Field | Meaning |
|---|---|
| `resumable` | Always `true`. |
| `lastStep`, `lastStepStatus` | Name and status of the last step. |
| `sideEffects` | Sorted `"<step> (<kind>): <ref>"` lines from `sideEffects`; `sha` refs shortened to 7 characters; `[]` when none. |
| `summary` | `Run resumable: last step "<s>" (<status>), interrupted <duration> ago.` |
| `display` | Markdown block starting `**Resume briefing**`. |
| `timing` | `{stepSeconds, pipelineSeconds, idleSeconds, human}`; idle time counts from the last step's `completedAt`, else its `startedAt`. |
| `next` | `{id, instruction, etaSeconds, etaBasis}` for the first blocking step. |

#### Scenario: Failed step is resumable
- **WHEN** `execute` is `failed` with `startedAt` 5 minutes ago and `sideEffects.execute` holds a 40-char sha
- **THEN** `resumeBriefing.resumable` is `true` and `lastStepStatus` is `"failed"`
- **AND** `timing.stepSeconds` and `timing.idleSeconds` are `300`
- **AND** `sideEffects` has one entry with the sha shortened to 7 characters

#### Scenario: Fresh run has no briefing
- **WHEN** every step is `pending` with no `startedAt`
- **THEN** the response has no `resumeBriefing`

#### Scenario: Completed run has no briefing
- **WHEN** `execute` is `failed` with a `startedAt`, every other step is `skipped`, and `cleanup` stamped the run `pipelineStatus:"completed"`
- **THEN** the response has no `resumeBriefing`

### Requirement: next
The `next` action SHALL return the first `steps[]` entry that blocks progress as `step`, with its automation mode as `automation`.

- `automation` is the config `automation.steps.<step>` value when set; else `"auto"` under `automation.mode = "unattended"`; else `"confirm"`.
- A config read failure or a missing `automation` section yields `"confirm"`.
- When no step blocks, the result has neither `step` nor `automation`.
- Entries that are not objects are skipped.

#### Scenario: Unattended mode
- **WHEN** `.sdlc-v2/local.toml` sets `[automation] mode = "unattended"`
- **THEN** `automation` is `"auto"`

#### Scenario: Pipeline complete
- **WHEN** every entry is `completed`, `skipped`, or conditional `pending`
- **THEN** the result has no `step`

### Requirement: todos
The `todos` action SHALL return a task list built from `flags.steps` plus a trailing `cleanup` entry, with each step expanded into fixed sub-step items.

- Item `content` is `<Step name with dashes as spaces, first letter upper>: <sub-step>`; `activeForm` is the sub-step with its first letter upper.
- A `completed` step's items are `completed`; `skipped` and `failed` steps are also `completed`, with ` (skipped)` or ` (failed)` appended to `content`.
- For the `step` input, the first item is `in_progress` and the rest are `pending`, unless that step is already terminal.
- Any other `in_progress` step's items are `in_progress`; everything else is `pending`.
- Only names in `flags.steps`, plus `cleanup`, appear.

#### Scenario: Current step
- **WHEN** the call passes `action:"todos"`, `step:"execute"`, and `execute` is `in_progress`
- **THEN** the first `Execute:` item is `in_progress`

### Requirement: cleanup
The `cleanup` action SHALL validate that no `steps[]` entry is `in_progress` or `pending` without `condition`, then stamp `pipelineStatus:"completed"` and `pipelineCompletedAt` and keep the file.

- Success returns `{valid:true, cleaned:true, pipelineStatus:"completed", pipelineCompletedAt}`.
- `failed` entries never violate the contract.
- A violation returns a `DataError` and leaves the file untouched: `pipeline contract violation: <n> step(s) not in terminal state (<name>=<status>, ...) — state file preserved`.

#### Scenario: Valid stamp
- **WHEN** every entry is `completed`, `skipped`, or `failed`
- **THEN** the state file still exists with `pipelineStatus:"completed"`

#### Scenario: Violation preserves file
- **WHEN** an entry is `in_progress`
- **THEN** the tool returns a `DataError` and the file is unchanged

### Requirement: cleanup-pipeline
The `cleanup-pipeline` action SHALL settle the current run, delete the plan run linked to this ship run, then run a GC sweep and a per-run-directory reap, unless the contract check fails.

| Path | `currentRun` |
|---|---|
| `detail.force:true` | `{cleaned:false, preservedReason:"force"}`; no check, no stamp |
| No state file | `{valid:true, cleaned:false, reason:"no-state-file"}` |
| Valid contract | `{valid:true, cleaned:true, pipelineStatus:"completed", pipelineCompletedAt}`; file stamped |
| Violation | `DataError` as in `cleanup`; no sweep runs |

| Output field | Meaning |
|---|---|
| `currentRun` | See the table above. |
| `planRun` | `{deleted: true, runId}` when the linked plan run and its `.evidence/` dir were deleted; `{deleted: false, reason}` otherwise (`run not stamped`, `no linked plan run`, `report not written`, `remove failed: <error>`). |
| `gc` | `{ship, execute, plan, commit}`, each `{deleted, kept}`. |
| `directories` | Reap result for stale per-run directories under `.sdlc-v2/runs/`. |
| `force`, `ttlDays` | Resolved inputs. TTL: `detail.ttlDays` > config `state.gc.ttlDays` > `7`. |
| `issueSummary` | `{total, byCategory, items, display, hardenSuggestion?}`; only after a stamp, and only when `issues[]` is non-empty. |

- The linked plan run is the plan run whose `planFilePath` equals the execute state's `planPath`.
- The linked plan run is deleted only after the stamp and only when this run's report file `.sdlc-v2/reports/ship-<runId>-report.<md|json>` exists; otherwise it is left for GC.

| Condition | Class | Message (short) |
|---|---|---|
| `detail.force` not a boolean | `DomainError` | `cleanup-pipeline: detail.force must be a boolean, got <type>` |
| Sweep fails after a stamp | `InfraError` | `run is already marked completed; only the gc sweep over <dir> failed: ...` / call `ship_state gc` to retry the sweep |
| Sweep fails without a stamp | `InfraError` | `gc sweep over <dir>: ...` |

#### Scenario: Force preserves the run
- **WHEN** the call passes `detail.force:true` with an `in_progress` step
- **THEN** `currentRun` is `{cleaned:false, preservedReason:"force"}`
- **AND** the state file is not stamped
- **AND** `planRun` is `{deleted:false, reason:"run not stamped"}` — force never stamps, so the linked plan run is always left for GC

#### Scenario: Issue summary after stamp
- **WHEN** the run stamps and `issues[]` has entries
- **THEN** the response has `issueSummary`

#### Scenario: No issues
- **WHEN** the run stamps and `issues[]` is empty
- **THEN** the response has no `issueSummary`

#### Scenario: Plan run deleted after the report
- **WHEN** the report was written and the run stamps
- **THEN** the linked `plan-<slug>-<ts>.json` and its `.evidence/` dir are deleted
- **AND** `planRun.deleted` is `true`

#### Scenario: Report not written
- **WHEN** the run stamps but no report was written
- **THEN** the linked plan run is kept
- **AND** `planRun` is `{deleted:false, reason:"report not written"}`

### Requirement: gc
The `gc` action SHALL prune stale state files, or with `detail.dryRun:true` only classify them, and a dry run SHALL list in `wouldDelete` exactly the files a real run with the same inputs deletes.

- TTL: `detail.ttlDays` > config `state.gc.ttlDays` (integer ≥ 0) > `7`; `0` is literal.
- Real run returns `{ttlDays, ship, execute, plan, commit}`, each `{deleted, kept}`; explore tempdirs are also swept but not reported.
- Dry run returns `{dryRun:true, ttlDays, ship, execute, plan}`, each `{wouldDelete, wouldKeep}` of `{file, branch, reason}`; `commit` files are not classified.
- Both runs use one rule per file. Every file of a gone branch is deleted, whatever its age. A live branch keeps its newest file (per prefix) and every file within the TTL; its older files past the TTL are deleted.

| Branch | File | Result | Dry-run `reason` |
|---|---|---|---|
| gone | within TTL | delete | `branch-gone` |
| gone | past TTL | delete | `stale+branch-gone` |
| live | within TTL | keep | `ttl-fresh` |
| live | newest, past TTL | keep | `branch-exists` |
| live | older, past TTL | delete | `stale+superseded` |

- When `git branch --list` fails, or lists no branch at all, every branch counts as live (real run and dry run).
- `detail.dryRun` that is not a boolean returns a `DomainError` (`gc: detail.dryRun must be a boolean, got <type>`); a top-level `dryRun` is ignored.

#### Scenario: Mistyped dryRun
- **WHEN** the call passes `detail.dryRun:"true"`
- **THEN** the tool returns a `DomainError` and deletes nothing

#### Scenario: Dry run matches the real run
- **WHEN** a gone branch has a state file within the TTL and a live branch has an older state file past the TTL next to a newer one
- **THEN** a dry run lists both files in `wouldDelete`, with reasons `branch-gone` and `stale+superseded`
- **AND** the real run that follows deletes exactly the files the dry run listed

#### Scenario: Dry run skips commit files
- **WHEN** a stale `commit-*.json` file exists and the call passes `detail.dryRun:true`
- **THEN** the result has no `commit` bucket

### Requirement: init (legacy)
The `init` action SHALL create a new ship state file with the fixed legacy scaffold and delete the other ship state files for the same branch slug that are not kept. It SHALL keep a completed run that is not a dry-run, and a run that is not a dry-run whose non-empty `sessionId` differs from the non-empty `sessionId` of the call.

- Seeded: `version:1`, `startedAt`, `branch`, `worktree`, `sessionId`, `flags` (`detail.flags` or `{}`), `decisions:[]`, `deferredFindings:[]`.
- `steps`: `execute`, `commit`, `review`, `received-review` (`condition:"if critical/high findings"`), `commit-fixes` (`condition:"if received-review made changes"`), `pr`; all `pending`, no `kind`.
- Output: `{filePath, prunedOrphans, worktree}`.
- `prunedOrphans` lists exactly the files that the write deleted; a failed delete is not listed. GC deletes a kept file later.

#### Scenario: Legacy scaffold
- **WHEN** the call passes `action:"init"` with `detail.branch:"feat/x"`
- **THEN** the new file's `steps` has 6 entries and `received-review` carries a `condition`

#### Scenario: Legacy init keeps a completed run
- **WHEN** an older `ship-<same-slug>-*.json` file has `pipelineStatus` `completed`
- **AND** the call passes `action:"init"` for the same branch
- **THEN** the older file is kept
- **AND** `prunedOrphans` does not list it

### Requirement: migrate
The `migrate` action SHALL rename every state file under `.sdlc-v2/runs/` whose branch slug equals the slug of `detail.from` to use the slug of `detail.to`.

- Returns `{migrated:true}` on success, even when no file matched.
- The `branch` value inside each file is not changed.
- Missing `from` or `to` returns a `DomainError` `migrate: from and to are required`; a rename failure returns an `InfraError`.

#### Scenario: Rename
- **WHEN** `ship-<old-slug>-20200101T000000Z.json` exists and the call migrates old → new
- **THEN** `ship-<new-slug>-20200101T000000Z.json` exists and the old file does not

### Requirement: report
The `report` action SHALL compose the end-of-run report for the branch's ship run and render it, and SHALL write it to `.sdlc-v2/reports/ship-<runId>-report.<md|json>` only when `detail.write` is `true`.

- `detail.format` (`md` \| `json`) is validated first; the default is config `automation.report.format`, else `md`.
- Config `automation.report.enabled = false` returns `{skipped:true}` before any state read.
- A config read error other than not-found uses the defaults and adds an `issues` warning with `category:"cross-read"`.
- `runId` is the run's `startedAt` with every character except digits and `T` removed (e.g. `20260327T143000`).
- `execution` and `guardrailHits` come from the branch's execute state, only when the `execute` step is `completed`.
- `plan` is the latest `plan` record in `.sdlc-v2/history/runs.jsonl` (last 100) whose plan file equals the execute state's plan path; else `null` with `planNote` `no plan linked to this run`, or `plan history could not be read`.
- `planning` comes from the linked plan run state file (same plan path): `{planFile, decisions[], milestones[]}`. `decisions[]` are its `criticalDecisions` `{key, choice, rejected, reason, at}`; `milestones[]` are its `planIntegrity` timestamps as `{name, at}` in time order. When no plan run file exists, `planning` is `null` with `planningNote` `plan run state not found`.
- `timeline` is one list of `{at, phase, event}` sorted by `at`, merged from: plan milestones and decisions (`phase:"plan"`), execute wave starts, completions, and base syncs (`phase:"execute"`), ship step begins and ends and `decisions[]` (`phase:"ship"`). A plan or ship decision whose text is blank (empty or whitespace only) is not turned into an event.
- `cliEvidence` is the branch's `.sdlc-v2/evidence/cli-executions.jsonl` entries since the run's `startedAt`.
- `userInputs` is the branch's `.sdlc-v2/evidence/user-inputs.jsonl` entries since the run's `startedAt`, oldest first, at most the latest 100; an empty list, never `null`, when there are none. A read failure adds an `issues` warning with `category:"cross-read"`.
- It works on a stamped state and never writes the state file.

| Output field | Meaning |
|---|---|
| `branch`, `runId`, `format`, `bump`, `duration` | Run identity and summary. |
| `plan`, `planNote` | Plan timing `{planFile, startedAt, lastModifiedAt, durationMs}` or `null` with a note. |
| `planning`, `planningNote` | Plan decisions with rejected alternatives, and plan milestones; or `null` with a note. |
| `timeline` | Merged plan → execute → ship event list. |
| `steps`, `issues`, `decisions` | Step timings, state issues plus cross-read warnings, decision lines. |
| `reviewLedger`, `reviewLedgerNote`, `healing` | As in `read`'s `reportData`. |
| `deferredFindings` | The state's `deferredFindings[]` entries. |
| `hardenCommit` | The `harden` step's `result` when that step is `completed`. |
| `execution`, `guardrailHits`, `cliEvidence`, `linkedLearnings` | Cross-read data. |
| `userInputs` | Prompts the user typed and question answers the user gave while the run was active: `{ts, pipeline, step?, wave?, branch, text, kind?}`. `kind` is `prompt` or `answer`; an entry with no `kind` is a prompt. |
| `display` | `md`: the Markdown report described in "report Markdown layout", emitted raw. `json`: one line `Ship run <runId> on <branch>: <c>/<n> steps completed, <f> findings fixed, <d> deferred, <g> guardrail hits.` |
| `path`, `written` | Report file path and `true` after a write. |
| `skipped` | `true` only when reports are disabled. |
| `next` | `Report persisted. Show the path to the user; do not write it yourself.` after a write; else `Show display to the user. Pass detail.write:true to persist the report.` The `next` text is never part of `display`. |

| Condition | Class | Message (short) |
|---|---|---|
| `detail.format` not `md`/`json` | `DomainError` | `report: unknown detail.format "<f>" (want md or json)` |
| `detail.format` not a string / `detail.write` not a boolean | `DomainError` | `report: detail.<key> must be a ...` |
| No ship state | `DataError` | `no ship state found for branch "<b>"` |
| Report file write fails | `InfraError` | `write report: ...` |

#### Scenario: Disabled
- **WHEN** config sets `automation.report.enabled = false`
- **THEN** the result is `{skipped:true}` and no file is written

#### Scenario: Write markdown
- **WHEN** the call passes `detail.write:true` with format `md`
- **THEN** `.sdlc-v2/reports/ship-<runId>-report.md` holds `display`
- **AND** `written` is `true`
- **AND** the file has no `## Next` section

#### Scenario: Stale execute state excluded
- **WHEN** an execute state exists for the branch but this run's `execute` step is not `completed`
- **THEN** the report has no `execution`

#### Scenario: Planning section
- **WHEN** the linked plan run has a `criticalDecisions` entry `{key:"base-sync-method", choice:"merge", rejected:[{option:"rebase", why:"rewrites SHAs"}]}`
- **THEN** the `## Plan` section of `display` has a row `base-sync-method | merge | rebase: rewrites SHAs | ...`
- **AND** `display` has no `## Planning` heading

#### Scenario: Timeline order
- **WHEN** the plan was done at 10:00, wave 1 started at 10:05, and ship `pr` began at 10:30
- **THEN** `timeline` lists those three events in that order with phases `plan`, `execute`, `ship`

#### Scenario: Blank decision not in the timeline
- **WHEN** a ship `decisions[]` entry for step `await-remote-review` has an empty decision text
- **THEN** `timeline` has no event for it

### Requirement: history_record
The `history_record` action SHALL append one run record to `.sdlc-v2/history/runs.jsonl` and return `{ok:true, ts}`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `detail.skill` | string | yes | plain text, e.g. `"ship"` | Skill that ran. |
| `detail.outcome` | string | yes | enum: `"success"`, `"failure"`, `"partial"` | Run result. |
| `detail.ts` | string | no | RFC3339 | Defaults to now. |
| `detail.branch`, `detail.version` | string | no | plain text | Stored as given. |
| `detail.duration_ms` | int | no | JSON number | Run duration. |
| `detail.steps`, `detail.guardrail_hits`, `detail.deferred_issues` | string[] | no | JSON array of strings | Non-string items are dropped. |

- Missing `detail`, `skill`, or `outcome` returns a `DomainError` before the history directory is touched.
- An `outcome` outside the enum returns a `DomainError` before the history directory is touched: `history_record: detail.outcome must be "success", "failure" or "partial", got "<value>"`.
- An append failure returns an `InfraError` naming the `runs.jsonl` path.

#### Scenario: Missing outcome
- **WHEN** the call passes `detail:{skill:"ship"}`
- **THEN** the tool returns a `DomainError` naming `detail.outcome`

#### Scenario: Outcome outside the enum
- **WHEN** the call passes `detail:{skill:"ship", outcome:"done"}`
- **THEN** the tool returns a `DomainError` whose message ends `got "done"`
- **AND** `runs.jsonl` is not written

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

### Requirement: log-cli
The `log-cli` action SHALL append one CLI execution entry to `.sdlc-v2/evidence/cli-executions.jsonl` and return `{ok:true, action:"log-cli"}`.

- Entry: `{ts, pipeline:"ship", step, branch, command, exitCode, outputHead}` from `detail.step`, the resolved branch, `detail.command`, `detail.exitCode` (default `0`), `detail.outputHead`.
- An unresolvable branch returns a `DomainError`; an append failure returns an `InfraError` whose message starts with `log-cli:`.

#### Scenario: Missing exit code
- **WHEN** the call omits `detail.exitCode`
- **THEN** the appended entry has `exitCode:0`

### Requirement: report Markdown layout
The `report` action SHALL render `md` `display` with the sections below, in this order, and SHALL summarize high-volume data as counts instead of one line per record.

| Section | Content |
|---|---|
| Title | `# Ship run report — <branch>` |
| `## Summary` | Table `Area \| Result` with rows Run, Plan, Steps, User input, Execution, Review, Fixed by severity, Hardened, Deferred, Guardrail hits, CLI commands, Decisions, Learnings (see below) |
| `## Plan` | Plan file and planning time (or the existing "not available" line), then the critical-decision table `Decision \| Chosen \| Rejected \| Reason` with short-form cells (120 characters), or the existing "no planning data" / "no critical decisions" line. No milestone lines; milestones appear in `## Timeline` |
| `## Steps` | As before |
| `## User input` | `<n> prompts typed and <m> answers given during the run.` (plus `Shows the latest 100 prompts only.` when 100 were read), then table `At \| Step \| Kind \| Text`, oldest first; Step is the ship step, `wave <n>` for an execute entry, or `—`; Kind is `prompt` or `answer` (`prompt` for an entry with no kind); Text uses the flat form (below). Injected-turn entries are not rendered and not counted (see "User input filter") |
| `## Timeline` | Table `At \| Phase \| Event`; event text uses the short form (below) |
| `## Review ledger` | Total, fixed, deferred by reason, unaccounted; a negative unaccounted adds `— ledger mismatch: fixes plus deferrals exceed the review total` |
| `## Self-healing` / `### Fixed` | `<n> findings fixed.`, table `Severity \| <one column per origin> \| Total` (severities critical, high, medium, low, info, unknown; rows with 0 omitted), then `Critical, high and medium:` list `- [<sev>] <file>:<line> — <title> (<origin>)` in that severity order |
| `### Hardened` | `<r> runs, <a> edits applied, <s> skipped.`, table `Trigger \| Class \| Applied \| Skipped` (one row per run, short trigger), table `Surface \| Edits \| Files` (files as paths from their first `.sdlc-v2/` or `.github/` segment, de-duplicated) |
| `### Harden commit` | As before |
| `## Deferred` | One line per finding, as before |
| `## Execution` | Tasks line, duration, table `Wave \| Status \| Tasks \| Duration \| Commit` (7-char SHA, `—` when absent), issues line |
| `## Guardrail hits` | As before |
| `## CLI evidence` | `<n> commands, <f> failed.`, table `Step \| Commands \| Failed` (steps in first-seen order; step falls back to pipeline), table `Command \| Runs \| Failed` (commands grouped by program name, plus the subcommand for `git`, `gh`, `go`, `task`, `npm`, `pnpm`, `openspec`; most runs first; at most 15 rows, the rest in one `other (<k> kinds)` row), `Failed commands:` list `- <code span> — exit <code> (<step>)` capped at 20 with `- … <k> more`, and `Full log: .sdlc-v2/evidence/cli-executions.jsonl`; when 200 entries were read, the count line adds `Counts cover the latest 200 commands only (evidence read limit).` |
| `## Decisions` | `- <step>: <short decision>`; entries whose decision text is blank are dropped |
| `## Learnings` | As before |

- Summary rows use the form `label value` joined by ` · ` (for example `total 12 · fixed 11 · deferred 1 · unaccounted 0`). A row whose source is missing shows `—`; the Execution row shows `not run` when `execution` is absent. The User input row is `prompts <n> · answers <m>`, or `none` when no entry is kept.
- Every Summary number equals the matching number in the section below it.
- Sanitizing: no stored string reaches `display` raw. A command is rendered as one inline code span of its short form, fenced with one backtick more than the longest backtick run inside it. Free text in a list line goes through the short form; a table cell goes through the short form and has `|` escaped.
- Short form: first non-blank line, runs of whitespace collapsed to one space, cut to 200 characters (120 for a command, trigger or plan decision cell) with `…` appended when cut or when later lines were dropped.
- Flat form (User input Text cell only): the whole text, every run of whitespace (new lines included) collapsed to one space, cut to 500 runes with `…` appended when cut, `|` escaped. No line of the text is dropped.
- User input filter: an entry of kind `prompt` (or with no kind) is checked again with the same injected-turn rules as the `record-user-input` hook. An injected turn (for example text that starts with `<task-notification>`) is dropped; an editor or `system-reminder` envelope is removed and only the user text is shown. The filter runs after the 100-entry read, so it also cleans entries recorded before the hook filtered them.
- Every empty section still renders one explicit `_No ..._` line: `_No CLI evidence recorded._`, `_No failed commands._`, `_No findings fixed._`, `_No harden runs recorded._`, `_No waves recorded._`, `_No decisions recorded._`, `_No user input during the run._`.
- A finding with an empty severity counts under `unknown`.

#### Scenario: Summary matches the sections
- **WHEN** the run has 11 fixed findings (5 high, 1 medium, 5 low), 1 deferred finding, and 200 evidence entries with 0 failures
- **THEN** the `## Summary` table has `Fixed by severity | critical 0 · high 5 · medium 1 · low 5`, `Deferred | 1`, and `CLI commands | total 200 · failed 0 · latest 200 only`
- **AND** `### Fixed` says `11 findings fixed.`

#### Scenario: Execution not run
- **WHEN** the report has no `execution`
- **THEN** the Summary row is `Execution | not run`

#### Scenario: Medium findings listed
- **WHEN** fixed findings include one `medium` and one `low`
- **THEN** the `Critical, high and medium:` list has the medium finding
- **AND** the low finding appears only in the count table

#### Scenario: CLI evidence becomes counts
- **WHEN** the run has 150 evidence entries, 2 with a non-zero exit code, across steps `ship`, `review`, `pr`
- **THEN** `## CLI evidence` has a 3-row `Step | Commands | Failed` table and exactly 2 `Failed commands:` lines
- **AND** no successful command text appears in `display`

#### Scenario: Evidence read limit reached
- **WHEN** the run has 200 evidence entries
- **THEN** the `## CLI evidence` count line contains `Counts cover the latest 200 commands only`

#### Scenario: Multi-line decision
- **WHEN** a `decisions[]` entry for step `commit-fixes` has a 900-character, 3-paragraph text
- **THEN** `## Decisions` has one line for it of at most 200 characters after `- commit-fixes: `, ending in `…`

#### Scenario: Blank decision dropped
- **WHEN** a `decisions[]` entry for step `await-remote-review` has an empty decision text
- **THEN** no `- await-remote-review:` line appears in `## Decisions`

#### Scenario: Multi-finding harden trigger
- **WHEN** a hardened record's `trigger` holds two findings separated by blank lines
- **THEN** its `### Hardened` table row shows only the first line, at most 120 characters

#### Scenario: Negative ledger gap
- **WHEN** `reviewLedger.unaccounted` is `-1`
- **THEN** `display` has `- Unaccounted: -1 — ledger mismatch: fixes plus deferrals exceed the review total`

#### Scenario: Multi-line failed command
- **WHEN** a failed evidence entry's command is a 50-line heredoc that contains a backtick pair
- **THEN** its `Failed commands:` entry is exactly one line holding the first command line followed by `…`, inside one code span
- **AND** no other line of the heredoc appears in `display`

#### Scenario: Commands grouped by name
- **WHEN** the run has 73 `grep` commands, 10 `git diff` commands and 10 `git -C /repo log` commands
- **THEN** the `Command | Runs | Failed` table has rows `grep | 73`, `git diff | 10` and `git log | 10`

#### Scenario: User prompts listed
- **WHEN** the evidence file holds, for this branch and after the run's `startedAt`, a prompt at step `review` and a 3-line prompt holding `|` at step `pr`
- **THEN** `## User input` says `2 prompts typed and 0 answers given during the run.` and has 2 table rows in time order
- **AND** the `pr` row shows all 3 lines of the prompt in one cell, joined by one space, with `|` escaped
- **AND** both rows have Kind `prompt`
- **AND** the Summary row is `User input | prompts 2 · answers 0`

#### Scenario: Prompts and answers listed
- **WHEN** the evidence file holds, for this run, 1 entry with `kind:"prompt"` and 6 entries with `kind:"answer"`
- **THEN** `## User input` says `1 prompts typed and 6 answers given during the run.`
- **AND** the table has 1 row with Kind `prompt` and 6 rows with Kind `answer`
- **AND** the Summary row is `User input | prompts 1 · answers 6`

#### Scenario: Long user text cut
- **WHEN** a prompt entry holds 800 runes of text
- **THEN** its Text cell holds the first 500 runes followed by `…`

#### Scenario: Old injected entries filtered
- **WHEN** the evidence file holds, for this run, 92 entries whose text starts with `<task-notification>` and 2 typed prompts, all with no `kind`
- **THEN** `## User input` has 2 table rows
- **AND** the Summary row is `User input | prompts 2 · answers 0`

#### Scenario: Old editor envelope entry
- **WHEN** a prompt entry has the text `<ide_opened_file>The user opened x</ide_opened_file>` then a new line, then `why is it slow?`
- **THEN** its Text cell is `why is it slow?`

#### Scenario: No user input
- **WHEN** no prompt was recorded during the run
- **THEN** `## User input` shows `_No user input during the run._`
- **AND** the Summary row is `User input | none`
- **AND** `userInputs` is an empty list

#### Scenario: Only injected entries
- **WHEN** every entry for this run is an injected turn, for example text that starts with `<task-notification>`
- **THEN** `## User input` shows `_No user input during the run._`
- **AND** the Summary row is `User input | none`

### Requirement: Communication style field
The `read` action output SHALL include a top-level `style` object (capability `communication-style`), read fresh from `.sdlc-v2/local.toml` on each call. Reading the style SHALL NOT fail the call: a read error gives the defaults plus one warning `Failed to read style config: <cause>`. The `style` key SHALL NOT be written to the state file.

| Field | Meaning |
|---|---|
| `style.audience` | reader level in effect |
| `style.writingStandard` | writing standard in effect |
| `style.tone` | tone in effect |
| `style.language` | output language |
| `style.guide` | the chat guide; same text as the session-start block |
| `style.warnings` | style warnings; `[]` when none |

#### Scenario: Default style in the output
- **WHEN** `ship_state({action: "read"})` succeeds in a project with no `[style]` section
- **THEN** `style.audience` is `functional`
- **AND** `style.guide` contains `<sdlc_communication_style>`

### Requirement: fail writes one failure history row
The first `fail` of a ship run SHALL set `historyFailureRecorded: true`, write the state, and then append one `failure` row to `runs.jsonl`. A later `fail` of the same run SHALL append no row.

```mermaid
sequenceDiagram
  participant Skill
  participant SS as ship_state fail
  participant FS
  Skill->>SS: fail step review
  SS->>FS: write ship state with historyFailureRecorded true
  SS->>FS: append failure row to runs.jsonl
  SS-->>Skill: narration and warnings
```

#### Scenario: First fail
- **WHEN** `ship_state({action:"fail", step:"review"})` is the first `fail` of the run
- **THEN** `runs.jsonl` gets one row with `skill:"ship"` and `outcome:"failure"`

#### Scenario: Second fail
- **WHEN** the state has `historyFailureRecorded: true`
- **AND** another `fail` call occurs
- **THEN** `runs.jsonl` gets no new row

#### Scenario: State write fails
- **WHEN** the ship state cannot be written
- **THEN** the action returns an `InfraError`
- **AND** `runs.jsonl` gets no row

#### Scenario: Append fails
- **WHEN** the row cannot be appended to `runs.jsonl`
- **THEN** the step stays `failed`
- **AND** the output `warnings` names `.sdlc-v2/history/runs.jsonl`

### Requirement: cleanup-pipeline keeps the explorer summary
Before `cleanup-pipeline` deletes a `done` plan run, it SHALL copy the explorer summary into ship state `planExploreSummary` and write the ship state. Each entry SHALL have `name`, `status`, `total`, and at most 5 `top` items. If the copy fails, the plan run SHALL stay.

#### Scenario: Copy succeeds
- **WHEN** the plan run has explorer `auth-flow` with 12 items
- **THEN** the ship state has `planExploreSummary` with `{name:"auth-flow", status:"done", total:12}` and 5 `top` items
- **AND** the plan run is deleted

#### Scenario: Copy fails
- **WHEN** the explorer summary cannot be read
- **THEN** the plan run stays
- **AND** `planRun.reason` starts with `explorer summary and review rounds not saved: ` and ends with `. Fix the cause and call cleanup-pipeline again.`

#### Scenario: Retry after the evidence delete
- **WHEN** the ship state already has a non-empty `planExploreSummary`
- **AND** the plan evidence folder is gone
- **THEN** `cleanup-pipeline` keeps the stored list

### Requirement: commit-check action
The action `commit-check` SHALL stage with `git add -A -- ':!.sdlc-v2/'`, count staged paths, and store HEAD once as `commitBaseHead`. It SHALL require the `commit` step `in_progress`. A clean tree SHALL complete the step and return `stepCompleted: true`. A dirty tree SHALL change no step. Every outcome SHALL set `next`.

#### Scenario: Clean after execute
- **WHEN** execute made 5 wave commits, the tree is clean, and HEAD equals `commitBaseHead`
- **THEN** the commit step is `completed` with result `nothing to commit: execute committed 5 wave commit(s)`

#### Scenario: Commit landed before a stop
- **WHEN** the tree is clean and HEAD is `3f2a9c1`, not `commitBaseHead`
- **THEN** the commit side effect is journaled for `3f2a9c1`
- **AND** the commit step is `completed` with result `committed 3f2a9c1`

#### Scenario: Dirty tree
- **WHEN** 3 paths are staged
- **THEN** the result has `clean: false`, `stagedCount: 3`, `stepCompleted: false`

#### Scenario: Wrong step state
- **WHEN** the `commit` step is `pending`
- **THEN** the call returns a DomainError with the Suggestion `Call begin-step for commit first, then call commit-check again.`

#### Scenario: Git error
- **WHEN** `git add` fails
- **THEN** the call returns an InfraError with a Suggestion

### Requirement: Review wave table in the ship report
The ship report SHALL have a `## Review waves` section right after `## Review ledger`, with one totals line and one row for each planned dimension: wave, name, status, findings, and duration. Row statuses SHALL be `done`, `skipped-stalled`, `skipped-missing`, `still-running`, `never-started`, or `in-progress`.

#### Scenario: Partial review
- **WHEN** the review planned 23 dimensions in 3 waves and ran 8 in wave 1
- **THEN** the totals line is `Waves planned 3 · run 1 · dimensions planned 23 · run 8 · never started 15`

#### Scenario: Unstopped worker
- **WHEN** a dimension has stop reason `unstopped`
- **THEN** its row status is `still-running`

#### Scenario: No ledger
- **WHEN** no review ledger has the ship run id
- **THEN** the section says `Review waves: no review ledger found for this run.`

### Requirement: Linked plan save
`complete-step` and `complete` of step `execute` with an outcome other than `failure` SHALL save `linkedPlan {planFile, startedAt, completedAt}` in the ship state once. `planFile` SHALL come from the execute state `planPath`. `startedAt` and `completedAt` SHALL come from the plan state marks `skillInvoked` and `done`.

```mermaid
sequenceDiagram
  participant K as ship skill
  participant T as ship_state MCP tool
  participant F as filesystem
  K->>T: complete-step step=execute
  T->>F: read execute state planPath
  T->>F: read plan state of planPath
  T->>F: write ship state with linkedPlan
  T-->>K: narration, warnings when the lookup failed
```

#### Scenario: Plan found
- **WHEN** `complete-step` completes `execute` and the plan state has `skillInvoked` and `done`
- **THEN** the ship state has `linkedPlan` with `planFile`, `startedAt` and `completedAt`

#### Scenario: Second call
- **WHEN** `complete-step` of `execute` runs again
- **THEN** `linkedPlan` keeps its first value

#### Scenario: Lookup error
- **WHEN** the execute state cannot be read
- **THEN** the step completes
- **AND** the output `warnings` has one entry that starts with `plan times not saved:`
- **AND** the ship state has no `linkedPlan`

#### Scenario: No done mark
- **WHEN** the plan state has no `done` mark
- **THEN** `linkedPlan` has no `completedAt`

### Requirement: History row plan fields
`history_record` with skill `ship` and the first `fail` row of a ship run SHALL copy `linkedPlan` of the ship state into `plan_file`, `plan_started_at`, and `plan_duration_ms`. A ship state read error SHALL add one `warnings` entry and SHALL still write the row.

#### Scenario: Plan fields
- **WHEN** the ship state has `linkedPlan` with `startedAt` 08:20 and `completedAt` 09:40
- **THEN** the `runs.jsonl` row has `plan_started_at` 08:20 and `plan_duration_ms` 4800000

#### Scenario: Read error
- **WHEN** the ship state file is corrupt
- **THEN** the row is written with no plan fields
- **AND** the output has one `warnings` entry and `next` says no retry is needed

#### Scenario: End before start
- **WHEN** `linkedPlan.completedAt` is before `linkedPlan.startedAt`
- **THEN** the row has `plan_started_at` and no `plan_duration_ms`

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

### Requirement: defer reports the fix-progress change
The `defer` action SHALL add one note to the end of `summary` and of `next` when the call changes a `fix-progress` record.

| Change | Note |
|---|---|
| The status changed from `<status>` to `deferred` | `Fix-progress row set to deferred (was <status>).` |
| The status stayed `<status>` and the record only got the `deferredId` | `Fix-progress row kept <status> and got the deferred id.` |
| No record matched, or the call changed nothing | No note. |

#### Scenario: Note for a changed status
- **WHEN** a `queued` `fix-progress` record matches the deferred finding
- **THEN** `summary` and `next` end with `Fix-progress row set to deferred (was queued).`

#### Scenario: Note for a failed record
- **WHEN** a `failed` `fix-progress` record matches the deferred finding
- **THEN** `summary` and `next` end with `Fix-progress row kept failed and got the deferred id.`

#### Scenario: Second defer reaches a deferred record
- **WHEN** a `deferred` `fix-progress` record matches the deferred finding
- **AND** the call gives it another `deferredId`
- **THEN** that record keeps status `deferred` and its `updatedAt`
- **AND** that record gets the new `deferredId`
- **AND** `summary` and `next` end with `Fix-progress row kept deferred and got the deferred id.`

#### Scenario: No note without a change
- **WHEN** no `fix-progress` record matches, or the call changes no field
- **THEN** `summary` and `next` hold no `Fix-progress row` note

### Requirement: defer warns on damaged healing data
The `defer` action SHALL NOT fail for a damaged `healing` object. It SHALL leave every `fix-progress` record unchanged and SHALL add one warning that names the damage to `summary` and to `next`.

#### Scenario: Healing is not an object
- **WHEN** `data.healing` is not an object
- **THEN** the `defer` call succeeds
- **AND** `summary` and `next` hold `Fix-progress row not updated: data.healing in <path> is not an object — the ship state is damaged. Tell the user to repair the ship state file <path> (set the damaged key to {} or [], or remove it).`

#### Scenario: Fix-progress list is damaged
- **WHEN** `data.healing.fixProgress` is not a list
- **THEN** the `defer` call succeeds
- **AND** `summary` and `next` hold `Fix-progress row not updated: data.healing.fixProgress in <path> is not a list — the ship state is damaged. Tell the user to repair the ship state file <path> (set the damaged key to {} or [], or remove it).`

### Requirement: openspec-check action
`ship_state` action `openspec-check` SHALL check the named change for step `verify-openspec` or `archive-openspec` at status `in_progress`, and return one `outcome` (`archived`, `missing-on-disk`, `missing-artifacts`, `invalid`, `ok`) with a `next` instruction. For `missing-on-disk`, `missing-artifacts` and `invalid`, it SHALL write the fail row of the step.

Step status after the action:

```mermaid
stateDiagram-v2
  [*] --> in_progress: begin-step
  in_progress --> failed: openspec-check writes the fail row
  in_progress --> completed: outcome ok or archived, then complete-step
  failed --> in_progress: resume restarts the step
```

#### Scenario: Proposal missing
- **WHEN** `openspec/changes/a/` has `specs/x/spec.md` and no `proposal.md`
- **THEN** `outcome` is `missing-artifacts`
- **AND** the step is `failed` with error `OpenSpec change "a" is missing proposal.md`

#### Scenario: Archive name clash
- **WHEN** the change is `fix`, `openspec/changes/fix/` is absent, and only `openspec/changes/archive/2026-01-01-add-fix/` exists
- **THEN** `outcome` is `missing-on-disk`, not `archived`

#### Scenario: Wrong step
- **WHEN** `openspec-check` runs with step `harden`
- **THEN** it returns DomainError `openspec-check: step "harden" has no OpenSpec check`

### Requirement: Validate failure names archived overlaps
When `openspec validate <change> --strict` fails, `openspec-check` SHALL list in `overlaps` each archive folder that `git diff --name-only --diff-filter=A <openspecBaseHead>..HEAD` adds and that edits a capability of the change. `next` SHALL tell the user to rebase the deltas of the change on the new spec text.

#### Scenario: Rebase brought a change
- **WHEN** validate fails and the rebase added `openspec/changes/archive/2026-11-01-b/specs/auth/`, and the change edits `specs/auth/`
- **THEN** `overlaps` holds `{spec: openspec/specs/auth/spec.md, change: 2026-11-01-b}`
- **AND** `next` starts with `Rebase the deltas of`

### Requirement: openspec-tasks action
`ship_state` action `openspec-tasks` SHALL count the open and done boxes of `tasks.md` outside code fences for step `archive-openspec`. With `detail.sync: true` it SHALL mark each open box done through a temp file and return each changed line with its number. Without `detail.sync` it SHALL write nothing.

#### Scenario: Count only
- **WHEN** `openspec-tasks` runs without `detail.sync`
- **THEN** `written` is false and `tasks.md` stays byte for byte the same

#### Scenario: Sync
- **WHEN** `openspec-tasks` runs with `detail.sync: true` and line 4 is `- [ ] a`
- **THEN** line 4 becomes `- [x] a`
- **AND** `changed` holds line 4

#### Scenario: Open fence
- **WHEN** `tasks.md` has a code fence that opens at line 7 and never closes
- **THEN** it returns DataError `tasks.md has an open code fence at line 7`

### Requirement: Run-end report of a still-active change
When `flags.openspecChange` names a change that is still in `openspec/changes/<change>/`, `cleanup-pipeline` SHALL return `openspec {change, stillActive, path}` and add one `decisions[]` entry for step `archive-openspec`. The run SHALL NOT stop.

#### Scenario: Change still active
- **WHEN** cleanup-pipeline runs and `openspec/changes/a/` exists
- **THEN** the output holds `openspec.stillActive: true`
- **AND** `decisions[]` gets `OpenSpec change a is still active in openspec/changes/a/. Archive it with openspec archive a.`

#### Scenario: Change archived
- **WHEN** the change is archived
- **THEN** `stillActive` is false and no decision is added

### Requirement: instructions-next action
The action SHALL take `detail.key`, SHALL mark each running record of the key failed with the outcome `result not recorded, not run again`, then SHALL mark the first pending record running and return it with `remaining`, `runMode` and `failedRunning` (the numbers of the records it marked failed).

#### Scenario: Next record
- **WHEN** the key `pr` has a pending record 2
- **THEN** the action returns `pr #2` and `next` says `Do instruction pr #2, then call instruction-record.`

#### Scenario: No open record
- **WHEN** the key has no pending record
- **THEN** the action returns `(none)` and `next` says `No open instruction for <key>. Continue with the next step.`

#### Scenario: Run mode not boolean
- **WHEN** `flags.auto` is not a boolean
- **THEN** `runMode` is `--auto` and `warnings` has `flags.auto of the ship state is <type> <value>, want a boolean. Run mode --auto is used. Start a new run to set flags.auto again.`

### Requirement: instruction-record action
The action SHALL take `detail.key`, `detail.instructionStatus` (done, failed, not run), and `detail.instructionNumber` or `detail.instructionAll: true`, with `detail.instructionOutcome` (required for failed and not run, trimmed, at most 1000 characters). A closed record SHALL NOT change. The output SHALL return `key` and `closed`, one entry for each closed record with `number`, `status`, `outcome` and `endedAt`.

#### Scenario: Closed record
- **WHEN** the record is `done`
- **THEN** the action returns DomainError `instruction pr #1 is closed (done)`

#### Scenario: Outcome required
- **WHEN** the status is `failed` and the outcome is blank
- **THEN** the action returns DomainError `outcome is required for failed and not run`

#### Scenario: Record key with another action
- **WHEN** `complete-step` gets `detail.instructionNumber`
- **THEN** the action returns DomainError `detail.instructionNumber is valid only with instruction-record`

### Requirement: instructionAll closes open records
With `instructionAll: true` the status SHALL be `not run`. A pending record SHALL become `not run` with the outcome. A running record SHALL become `failed` with the outcome `result not recorded, not run again`.

#### Scenario: Pending and running records
- **WHEN** the key has a pending record and a running record, and the call has status `not run` and an outcome
- **THEN** the pending record is `not run` with that outcome
- **AND** the running record is `failed` with the outcome `result not recorded, not run again`

### Requirement: Record states
Each record SHALL move through the states in this diagram.

```mermaid
stateDiagram-v2
  [*] --> pending: seed
  pending --> running: instructions-next
  running --> done: instruction-record
  running --> failed: instruction-record or next call
  running --> notrun: instruction-record
  pending --> notrun: sweep
```

#### Scenario: Start of a record
- **WHEN** `instructions-next` returns a pending record
- **THEN** the record is `running`

### Requirement: Record sweeps
The `fail`, `skip` and `cleanup-pipeline` actions SHALL close the open records. A pending record becomes `not run` with the outcome `step failed or stopped`, `step skipped` or `step did not run`. A running record becomes `failed` with the outcome `result not recorded, not run again`. A damaged list SHALL close no record: the action SHALL add one warning that starts with `Instruction records not closed:` and SHALL still complete.

#### Scenario: Skip
- **WHEN** the harden step is skipped
- **THEN** each open harden record is `not run` with the outcome `step skipped`

### Requirement: Open records keep the run in flight
A started run that is not completed SHALL count as in flight when a step blocks, a record is pending or running, or the list is damaged.

#### Scenario: End list open
- **WHEN** every step is done and a `ship` record is pending
- **THEN** the run is in flight

#### Scenario: Fresh run
- **WHEN** no step started
- **THEN** the run is not in flight

### Requirement: Commit-check push
When `commit-check` completes the commit step itself, it SHALL push the branch, best effort, and SHALL add any push warning to `warnings` with no change to `stepCompleted`.

#### Scenario: Nothing to commit
- **WHEN** the tree is clean
- **THEN** `stepCompleted` is true and `next` says `Commit step completed. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step.`

### Requirement: wait action
The `wait` action SHALL set `waitingUntil` (RFC 3339 UTC) on an `in_progress` step to now plus `detail.seconds` (1 to 3600). `begin-step` and `complete-step` SHALL remove `waitingUntil`. Bad input SHALL return a DomainError and write nothing.

```mermaid
stateDiagram-v2
  [*] --> in_progress: begin-step
  in_progress --> waiting: wait
  waiting --> waiting: wait
  waiting --> in_progress: time passes
  waiting --> completed: complete-step
  in_progress --> completed: complete-step
```

#### Scenario: Valid wait
- **WHEN** the call passes `action:"wait"`, `step:"verify-pipeline"`, `detail.seconds:60` on an `in_progress` step
- **THEN** the step has `waitingUntil` 60 seconds after the call time

#### Scenario: Seconds out of range
- **WHEN** `detail.seconds` is 0 or 3601
- **THEN** the call returns a DomainError with the message `wait: detail.seconds must be a whole number from 1 to 3600, got <v>`

#### Scenario: Step not in progress
- **WHEN** the step status is `completed`
- **THEN** the call returns a DomainError that names the status

#### Scenario: Stop hook during a wait
- **WHEN** a turn ends and the current step has `waitingUntil` after now
- **THEN** the Stop hook does not block and does not count the turn end

#### Scenario: Invalid waitingUntil
- **WHEN** `waitingUntil` is not an RFC 3339 time
- **THEN** the Stop hook blocks and counts as for a step with no wait

### Requirement: Hardened trigger prefix match
A recorded hardened trigger key SHALL match a failure key when the two are equal, or when the recorded key is a prefix of the failure key with at least 100 runes. `harden_clusters` and `healing_record` SHALL use this match.

#### Scenario: Cut trigger
- **WHEN** the recorded key is the first 191 runes of a failure key
- **THEN** the cluster of that failure has `alreadyHardened: true`

#### Scenario: Short key
- **WHEN** the recorded key has 99 runes and is a prefix of the failure key
- **THEN** the keys do not match

### Requirement: history_record missing skill Suggestion
When `history_record` gets no `detail.skill`, the Suggestion SHALL show a full example call with `detail.skill`, `detail.branch` and `detail.outcome`.

#### Scenario: Missing skill
- **WHEN** the call passes `action:"history_record"` with no `detail.skill`
- **THEN** the Suggestion contains `ship_state({action:"history_record", detail:{skill:"ship"`

### Requirement: Short report result on write
With `detail.write:true`, `report` SHALL write the full report file and return only `branch`, `runId`, `format`, counts, `guardrailHits` (`[]` when none), a one-line `display`, `path`, `written` and `next`. Without `write`, the result SHALL not change.

#### Scenario: Large report
- **WHEN** a run with 500 findings calls `report` with `detail.write:true`
- **THEN** the result is under 5,000 characters
- **AND** the written file is byte-equal to the full Markdown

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

### Requirement: Ship state records the thread id
A new ship state file SHALL hold `t3ThreadId` when the server process runs in a T3 Code thread.

#### Scenario: New ship run in T3 Code
- **WHEN** a ship run starts with `T3CODE_THREAD_ID` `abc-1`
- **THEN** the state file has `"t3ThreadId": "abc-1"`

#### Scenario: Invalid thread id
- **WHEN** `T3CODE_THREAD_ID` has a character outside `A-Z a-z 0-9 . _ -` or more than 128 characters
- **THEN** the state file has no `t3ThreadId` key

### Requirement: Read returns the run name
The `ship_state` `read` action SHALL return `runId`, the state file name without `.json`.

#### Scenario: Read after a compaction
- **WHEN** `ship_state` `read` runs for the branch
- **THEN** the output has `runId` and every state key, `t3ThreadId` included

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
