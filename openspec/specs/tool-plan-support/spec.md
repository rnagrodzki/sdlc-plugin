# tool-plan-support Specification

## Purpose
`plan_support` is an internal multi-action MCP tool that the `sdlc:plan` skill calls to merge review results, detect material plan changes, build an OpenSpec appendix, and keep a per-run evidence store for resume after context compaction. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Action dispatch
The tool SHALL run exactly one operation per call, selected by the `action` field, and SHALL ignore every input field that the selected action does not list, except `section`, `content`, `topicStatus`, `verifyKind` and `verifyValue`: a call with another action refuses them (see Requirement: Preplan write input errors and Requirement: verify_requirements_context inputs).

| Action | Required fields | Optional fields | Result fields | Writes |
|---|---|---|---|---|
| `merge_results` | `laneResults` or `lensResults` (at least one) | `expectedGates`, `isRedispatch` | `allIssues`, `coverageGaps`, `laneFailures`, `mergedStatus`, `recommendations` | nothing |
| `material_snapshot` | `filePath` | — | `snapshotPath` | one temp snapshot file |
| `material_compare` | `filePath`, `snapshotPath` | — | `material`, `triggers` | nothing |
| `openspec_appendix` | `changeName` | `proposalPath`, `designPath`, `specPaths`, `planTasks` | `appendixMarkdown` | nothing |
| `openspec_instructions` | `changeName` | — | `schemaName`, `artifacts`, `guardrails` | one temp dir |
| `openspec_stage` | `changeName`, `files` | `planPath` | `stagingDir`, `files`, `valid`, `validateOutput` | `<main-worktree>/.sdlc-v2/openspec-staging/<changeName>/`, one temp validation dir |
| `evidence_record` | `runId`, `writerId` | `status`, `items`, `brief` | `record` | `<writerId>.json`, `brief.md` |
| `evidence_digest` | `runId` | `expectedWriters`, `timeoutSeconds`, `statusOnly` | `writers`, `digest` (not with `statusOnly`) | nothing |
| `evidence_get` | `runId`, plus `ids` or `writerIds` | — | `get` | nothing |
| `preplan_context` | `topic` | — | `guardrails`, `preplanFile`, `preplanCreated` | `<main-worktree>/.sdlc-v2/preplan/YYYY-MM-DD-<slug>.md`, only when no topic file of the slug exists |
| `preplan_check` | `topic`, `passCount`, `keptCount`, `droppedCount` | — | `preplanFile`, `guardrailCheckLine` | the existing topic file of the slug: a temp file in the same folder, then a rename |
| `preplan_write` | `topic`, plus `section` or `topicStatus` | `content` (with `section` only) | `preplanFile`, `written`, `readyTopicFiles`, `readyLeftOut` | the existing topic file of the slug: a temp file in the same folder, then a rename |
| `verify_requirements_context` | `verifyKind`, `verifyValue` | — | `verifyKind`, `verifySource`, `structureChecks`, `structureFindings`, `openQuestions`, `guardrails`, `guardrailsStatus`, `jiraProject`, `issueTitle`, `issueBody`, `openspecStatus`, `openspecMainSpecs`, `openspecActiveChanges`, `openspecWarnings` | nothing |

- Every action returns `summary` and `next`.
- `material` and `triggers` are always present in the result, also for actions that do not set them (`material: false`, `triggers: (none)`).

#### Scenario: Unknown action
- **WHEN** `action` is not one of the thirteen listed values
- **THEN** the tool returns a `DomainError` whose message starts with `unknown action "<value>"`
- **AND** the message lists `merge_results, material_snapshot, material_compare, openspec_appendix, openspec_instructions, openspec_stage, evidence_record, evidence_digest, evidence_get, preplan_context, preplan_check, preplan_write, verify_requirements_context`

#### Scenario: Unused fields are ignored
- **WHEN** `action` is `merge_results` and the call also sets `filePath`
- **THEN** the tool merges the results and does not read `filePath`

### Requirement: Registration and annotations
The tool SHALL be registered as `plan_support`, described as `INTERNAL — called by sdlc skills only`, with the annotations below.

| Annotation | Value |
|---|---|
| `Title` | `Plan support and evidence store` |
| `ReadOnly` | `true` |
| `Idempotent` | `true` |
| `OpenWorld` | `true` |

#### Scenario: Client lists tools
- **WHEN** an MCP client lists the server's tools
- **THEN** `plan_support` reports `Title` `Plan support and evidence store`, `ReadOnly` `true`, `Idempotent` `true`, `OpenWorld` `true`

### Requirement: Root resolution
The tool SHALL anchor the evidence store at the main worktree root, and SHALL fall back to the process working directory when the main root cannot be resolved.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Main root and working directory both fail to resolve | `InfraError` | `resolve root: <cause>` / run plan_support from inside a git repository or worktree |

#### Scenario: Called from a linked worktree
- **WHEN** the tool runs inside a linked git worktree
- **THEN** evidence actions read and write under `<main worktree root>/.sdlc-v2/runs/`

#### Scenario: Main root not resolvable
- **WHEN** the main worktree root cannot be resolved but the working directory can
- **THEN** the tool uses the working directory as the root

### Requirement: merge_results inputs
The `merge_results` action SHALL require at least one non-empty list among `laneResults` and `lensResults`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `laneResults` | array of lane result | one of the two | JSON array | Lane outcomes: `name`, `status` (`pass` or `fail`), `issues`, `passes`, `gateIds` |
| `lensResults` | array of lens result | one of the two | JSON array | Lens outcomes: `name`, `status` (as the lens wrote it, e.g. `Approved` or `Issues Found`), `issues`, `recommendations` |
| `expectedGates` | string array | no | JSON array | Gate IDs that lanes must cover |
| `isRedispatch` | boolean | no | JSON boolean | `true` when the results come from a re-run of lanes or lenses |

- Each issue has `gateId`, `severity` (`blocking` or `advisory`), `summary`, and `source`.
- Lane `status` and issue `severity` are compared exactly: a lane counts as failed only when `status` is `fail`, and an issue counts as blocking only when `severity` is `blocking`.
- The action SHALL reject any lane `status` other than `pass` or `fail`, and any lane or lens issue `severity` other than `blocking` or `advisory` (including an empty value), before it merges anything.
- Lens `status` is compared ignoring letter case and outer spaces: `Approved`, `approved`, and ` APPROVED ` all count as approved.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `laneResults` and `lensResults` both empty | `DomainError` | `merge_results requires at least one of laneResults or lensResults to be non-empty` / collect reviewer results first |
| A lane `status` or an issue `severity` outside its allowed values | `DomainError` | `merge_results: lane status must be "pass" or "fail" and issue severity must be "blocking" or "advisory"; got <items>`, one `; `-joined entry per bad value, e.g. `laneResults[0] ("static-structural"): status "ok"` or `lensResults[1].issues[0] ("<summary>"): severity "error"` / map each value, then call again |

#### Scenario: No results given
- **WHEN** `merge_results` is called with neither `laneResults` nor `lensResults`
- **THEN** the tool returns `DomainError` `merge_results requires at least one of laneResults or lensResults to be non-empty`

#### Scenario: Unknown lane status
- **WHEN** lane `static-structural` is sent with `status: ok`
- **THEN** the tool returns `DomainError` naming `laneResults[0] ("static-structural")` and `status "ok"`
- **AND** the message lists the allowed values `pass` and `fail`

#### Scenario: Unknown issue severity
- **WHEN** a lane or lens issue is sent with `severity: error` or with no `severity`
- **THEN** the tool returns `DomainError` naming that issue by its index and `summary`
- **AND** the message lists the allowed values `blocking` and `advisory`

### Requirement: merge_results issue collection
The `merge_results` action SHALL collect issues from lanes first, then lenses, set each issue's `source` to its lane or lens name, and keep only the first issue per (`gateId`, lower-cased trimmed `summary`) pair.

- Lens `recommendations` are merged into `recommendations`: trimmed, blanks dropped, duplicates dropped.
- `laneFailures` lists every lane with `status: fail`, except G17-only lanes (see G17 requirement). A failed lane with empty `gateIds` is always listed.

#### Scenario: Duplicate issues across lanes and lenses
- **WHEN** lane `lane-a`, lane `lane-b`, and lens `lens-a` each report gate `G5` with summary `Missing acceptance criteria for G5` in different letter case and spacing
- **THEN** `allIssues` holds exactly one issue
- **AND** its `source` is `lane-a`

#### Scenario: Failed lane is listed
- **WHEN** lane `static-structural` has `status: fail` and `gateIds: ["G1"]`
- **THEN** `laneFailures` is `["static-structural"]`

### Requirement: merge_results gate coverage
The `merge_results` action SHALL report every `expectedGates` entry that no lane lists in its `gateIds` as a coverage gap and as a blocking issue.

- The synthesized issue has `severity: blocking`, `source: coverage-check`, summary `Gate <id> was not covered by any lane`.
- Lens results never cover gates.

#### Scenario: One gate uncovered
- **WHEN** `expectedGates` includes `G14` and no lane lists `G14` in `gateIds`
- **THEN** `coverageGaps` is `["G14"]`
- **AND** `allIssues` contains a `blocking` issue for `G14` with `source` `coverage-check`

#### Scenario: All gates covered
- **WHEN** every `expectedGates` entry appears in some lane's `gateIds`
- **THEN** `coverageGaps` is empty

### Requirement: merge_results G17 advisory gate
The `merge_results` action SHALL treat gate `G17` as advisory: a failed lane whose `gateIds` is non-empty and holds only `G17` does not count as a lane failure, and with `isRedispatch: true` every lane issue for `G17` is downgraded to `advisory`.

- A G17-only failed lane adds an advisory issue: `Lane "<name>" failed but covers only G17 (advisory gate)`, `gateId: G17`, `source: <lane name>`.

#### Scenario: G17-only lane fails
- **WHEN** lane `g17-lane` has `status: fail` and `gateIds: ["G17"]`
- **THEN** `laneFailures` is empty
- **AND** `mergedStatus` is `Approved`

#### Scenario: Failed lane with no gates
- **WHEN** lane `broken-lane` has `status: fail` and empty `gateIds`
- **THEN** `laneFailures` is `["broken-lane"]`
- **AND** `allIssues` has no `covers only G17` advisory issue

#### Scenario: Redispatch downgrades G17 findings
- **WHEN** `isRedispatch` is `true` and a passing lane reports a `blocking` issue for `G17`
- **THEN** that issue appears in `allIssues` with `severity: advisory`
- **AND** `mergedStatus` is `Approved`

### Requirement: merge_results status and next step
The `merge_results` action SHALL set `mergedStatus` to `Issues Found` when any rule below matches, and to `Approved` otherwise.

| Rule | Applies when |
|---|---|
| Any issue in `allIssues` has `severity: blocking` | always |
| Any lens `status` is not `approved` (ignoring letter case and outer spaces) | `lensResults` given, with or without `laneResults` |
| `laneFailures` is not empty (a failed lane that is not G17-only, with or without issues) | `laneResults` given |

`next` is chosen by the first matching row:

| Condition | `next` |
|---|---|
| `coverageGaps` not empty | `Re-dispatch lanes for missing gates: <ids>.` |
| `mergedStatus` is `Issues Found` | `Address blocking issues and re-run the review.` |
| At least one advisory issue | `Review advisory findings before proceeding.` |
| Otherwise | `Proceed to the next step.` |

- `summary` is `Merged <n> lane(s) and <m> lens(es): <b> blocking issue(s), <a> advisory issue(s). Status: <mergedStatus>.`

#### Scenario: All lenses approved
- **WHEN** only `lensResults` is given and every lens has `status: approved`
- **THEN** `mergedStatus` is `Approved`

#### Scenario: One lens rejected
- **WHEN** only `lensResults` is given and one lens has `status: rejected`
- **THEN** `mergedStatus` is `Issues Found`

#### Scenario: Lens status as the lens prompt writes it
- **WHEN** only `lensResults` is given and the lenses have `status` values `Approved`, ` APPROVED `, and `approved`
- **THEN** `mergedStatus` is `Approved`

#### Scenario: One lens reports Issues Found
- **WHEN** only `lensResults` is given, one lens has `status: Approved`, and one has `status: Issues Found`
- **THEN** `mergedStatus` is `Issues Found`

#### Scenario: Rejected lens alongside lanes
- **WHEN** `laneResults` holds one passing lane that covers every `expectedGates` entry and `lensResults` holds one lens with `status: rejected` and no issues
- **THEN** `mergedStatus` is `Issues Found`

#### Scenario: Failed lane without issues
- **WHEN** lane `static-structural` has `status: fail`, `gateIds: ["G1"]`, and no issues
- **THEN** `mergedStatus` is `Issues Found`

#### Scenario: Redispatch with a failed G17-only lane
- **WHEN** `isRedispatch` is `true` and failed lane `g17-lane` has `gateIds: ["G17"]` and a `blocking` issue for `G17`
- **THEN** that issue appears in `allIssues` with `severity: advisory`
- **AND** `mergedStatus` is `Approved`

### Requirement: material_snapshot
The `material_snapshot` action SHALL read the plan file at `filePath`, extract seven structural dimensions, write them as JSON to a new file `<OS temp dir>/sdlc-plan-snapshot-*/snapshot.json`, and return that file's path as `snapshotPath`.

| Snapshot key | Extracted from the plan |
|---|---|
| `taskCount` | Number of `### Task N:` headings |
| `deviationsRows` | First cell of each table row under `## Deviations & assumptions` (header row dropped) |
| `filesSet` | Per task, the bullet lines under `**Files:**` |
| `contracts` | Per task, all text after `**Contract:**` up to the next `**<Field>:**` line, `### `, `## `, or `---` line |
| `dependsOn` | Per task, the value of `**Depends on:**` |
| `keyDecisions` | Under `## Key Decisions`: first table cell per row, or the leading phrase of each bullet |
| `openspecTaskMapping` | Per task, the `- ref:` value inside the `**openspec-task:**` block |

- Per-task keys are `Task <N>`.
- Content inside fenced code blocks is ignored.
- `summary` is `Snapshot captured: <t> tasks, <d> deviation rows, <k> key decisions.`

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `filePath` empty | `DomainError` | `material_snapshot requires filePath — provide the path to the plan file to snapshot` |
| Plan file unreadable | `InfraError` | `read plan file "<path>": <cause>` / check the file, retry with the corrected filePath |
| Temp dir or snapshot file cannot be written | `InfraError` | `create snapshot temp dir: …` or `write snapshot file "<path>": …` / check temp dir space and permissions |

#### Scenario: Snapshot of a plan
- **WHEN** `material_snapshot` is called with the path of a plan that has 4 tasks
- **THEN** the file at the returned `snapshotPath` holds `taskCount` 4
- **AND** `next` tells the caller to call `material_compare` with the same `filePath` and this `snapshotPath`

#### Scenario: Snapshot write fails
- **WHEN** the snapshot file cannot be written
- **THEN** the tool returns `InfraError` with a message containing `write snapshot file`
- **AND** the temp directory it created is removed

### Requirement: material_compare
The `material_compare` action SHALL re-extract the seven dimensions from `filePath`, compare them with the snapshot at `snapshotPath`, and return `material: true` with one trigger per changed dimension, in the order below.

Snapshot-then-compare flow around a plan rewrite:

```mermaid
sequenceDiagram
  participant Skill as Skill sdlc:plan
  participant PS as plan_support
  participant FS
  Skill->>PS: "material_snapshot (filePath)"
  PS->>FS: read plan file
  PS->>FS: "write <temp>/sdlc-plan-snapshot-*/snapshot.json"
  PS-->>Skill: snapshotPath
  Skill->>FS: rewrite plan file
  Skill->>PS: "material_compare (filePath, snapshotPath)"
  PS->>FS: read plan file, then snapshot file
  PS-->>Skill: "material, triggers"
```

| Order | Trigger text |
|---|---|
| 1 | `Task count changed: <before> -> <after>` |
| 2 | `Deviations & assumptions table modified` |
| 3 | `Files changed in: <Task N, …>` |
| 4 | `Contract changed in: <Task N, …>` |
| 5 | `Depends on changed in: <Task N, …>` |
| 6 | `Key Decisions modified` |
| 7 | `OpenSpec task mapping changed in: <Task N, …>` |

| Result | `summary` | `next` |
|---|---|---|
| No trigger | `No material changes detected — wording/formatting only.` | `Proceed to the next step without re-validation.` |
| One or more triggers | `Material change detected: <n> trigger(s) fired.` | `Material change detected — re-run critique lanes and lenses before proceeding.` |

- A snapshot of a plan with zero tasks is valid input.

#### Scenario: Task added after snapshot
- **WHEN** a task with no `**Files:**`, `**Contract:**`, `**Depends on:**`, or `**openspec-task:**` field is appended to the 4-task plan at `filePath` after `material_snapshot` returned `snapshotPath`
- **THEN** `material` is `true`
- **AND** `triggers` is `["Task count changed: 4 -> 5"]`

#### Scenario: Wording-only edit
- **WHEN** only prose outside the seven dimensions changes (for example a task's notes)
- **THEN** `material` is `false`
- **AND** `triggers` is empty

#### Scenario: Field after the contract edited
- **WHEN** Task 1 has a `**Notes:**` field after its `**Contract:**` block and only the notes text changes
- **THEN** `material` is `false`
- **AND** the snapshot's `contracts` entry for `Task 1` holds only the contract text

#### Scenario: OpenSpec ref changed
- **WHEN** the `- ref:` value inside Task 1's `**openspec-task:**` block changes
- **THEN** `triggers` is `["OpenSpec task mapping changed in: Task 1"]`

### Requirement: material_compare errors
The `material_compare` action SHALL read the plan file before the snapshot file, and SHALL NOT tell the caller to re-snapshot an already edited plan in any error suggestion.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `filePath` empty | `DomainError` | `material_compare requires filePath — provide the path to the updated plan file` |
| `snapshotPath` empty | `DomainError` | `material_compare requires snapshotPath — call material_snapshot first and pass its returned snapshotPath` |
| Plan file unreadable | `InfraError` | `read plan file "<path>": <cause>` / retry with the corrected filePath |
| Snapshot file missing | `InfraError` | `snapshotPath "<path>" points to a file that is missing: it was deleted or never written` / re-snapshot only if the plan is unedited, else treat as material |
| Snapshot file unreadable (other cause) | `InfraError` | `read snapshot file "<path>": <cause>` / fix permissions, else treat as material |
| Snapshot not JSON | `DataError` | `snapshot file "<path>" is not valid JSON: <cause>` / baseline lost, do NOT re-snapshot an edited plan |
| Snapshot JSON has no `taskCount` key | `DataError` | `snapshot file "<path>" is not a plan snapshot (missing taskCount field)` / same as above |
| Snapshot JSON does not decode as a snapshot | `DataError` | `snapshot file "<path>" could not be decoded as a plan snapshot: <cause>` / same as above |

#### Scenario: Both paths bad
- **WHEN** neither `filePath` nor `snapshotPath` exists
- **THEN** the tool returns `InfraError` with a message containing `read plan file`
- **AND** the message does not mention the snapshot

#### Scenario: Snapshot is not a plan snapshot
- **WHEN** `snapshotPath` holds well-formed JSON without a `taskCount` key
- **THEN** the tool returns `DataError` `snapshot file "<path>" is not a plan snapshot (missing taskCount field)`

### Requirement: openspec_appendix
The `openspec_appendix` action SHALL return `appendixMarkdown` that starts with `## OpenSpec Appendix` and `**Change:** <changeName>`, followed by the sections below.

| Input | Present and usable | Present but unusable | Absent |
|---|---|---|---|
| `proposalPath` | `**Proposal summary:** <first paragraph>` (max 300 characters, cut with `...`) | `**Proposal:** _(file not found or unreadable)_`, or `**Proposal:** _(empty)_` | section omitted |
| `designPath` | ``**Design:** `<designPath>` `` | `**Design:** _(not provided)_` | section omitted |
| `specPaths` | `**Spec deltas:**` with one `` - `<path>` `` bullet each | — | `**Spec deltas:** _(none)_` |
| `planTasks` | `**Task mapping:**` with one `- <task>` bullet each | — | section omitted |

- An unreadable proposal or design file never fails the call.
- `next` is `Append this markdown to the plan file's OpenSpec Appendix section.`

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `changeName` empty | `DomainError` | `openspec_appendix requires changeName — provide the openspec change name` / use the folder name under `openspec/changes/` |

#### Scenario: Full appendix
- **WHEN** `changeName` is `add-foo-feature`, the proposal's first paragraph is `This proposal adds the Foo feature to support bar workflows.`, and `specPaths` has two entries
- **THEN** `appendixMarkdown` contains `**Change:** add-foo-feature`
- **AND** it contains `**Proposal summary:** This proposal adds the Foo feature to support bar workflows.`
- **AND** it contains one `` - `<path>` `` bullet per spec path

#### Scenario: No spec paths
- **WHEN** `specPaths` is empty
- **THEN** `appendixMarkdown` contains `**Spec deltas:** _(none)_`

#### Scenario: Design file missing
- **WHEN** `designPath` points to a file that does not exist
- **THEN** `appendixMarkdown` contains `**Design:** _(not provided)_`

### Requirement: Evidence store location and run validation
The evidence actions SHALL store one run's evidence under `<main root>/.sdlc-v2/runs/<runId>.evidence/`, and SHALL accept only a `runId` that names an existing plan run state file `.sdlc-v2/runs/<runId>.json`.

```text
.sdlc-v2/runs/
├── <runId>.json              plan run state (written by plan_prepare / plan_mark)
└── <runId>.evidence/
    ├── <writerId>.json       one file per writer: writerId, status, updatedAt, items[]
    ├── brief.md              discovery brief (writerId main only)
    └── guardrails.md         guardrails snapshot (written by plan_prepare)
```

- A `runId` with a path separator or `..` is rejected before any file is read.
- Any `DomainError` from an evidence action leaves every file under `.sdlc-v2/runs/` unchanged.
- The evidence actions, `plan_mark` and `plan_prepare` return the same class and message for the same `runId` state.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `runId` empty | `DomainError` | `runId is required for <action>` / pass runId from plan_prepare's runId output |
| `runId` invalid or run state file absent | `DomainError` | `plan run <runId> not found` / `Pass the runId that plan_prepare returned in this session. After a compaction, use the runId of the "Resume with:" line. If that run no longer exists, call plan_prepare with no runId, no resume and no resolveTemplate to start a new run.` |
| Run state file unreadable or not JSON | `InfraError` | `plan run <runId> state read failed` / fix or delete the state file, call plan_prepare again |
| OS read failure in the evidence directory | `InfraError` | `evidence read failed: <path>` / make sure `<runId>.evidence/` is a writable directory |
| OS write failure in the evidence directory | `InfraError` | `evidence write failed: <path>` / same as above |

#### Scenario: Path traversal runId
- **WHEN** an evidence action is called with `runId` `../x`
- **THEN** the tool returns `DomainError` `plan run ../x not found`
- **AND** no file under `.sdlc-v2/runs/` changes

#### Scenario: Evidence directory is a regular file
- **WHEN** `<runId>.evidence` exists as a regular file
- **THEN** each evidence action returns `InfraError` with a message starting `evidence read failed: `

#### Scenario: Not-found suggestion names this session's run
- **WHEN** `evidence_digest` is called with the `runId` of a deleted run
- **THEN** the tool returns `DomainError` `plan run <runId> not found`
- **AND** the suggestion starts with `Pass the runId that plan_prepare returned in this session.`

### Requirement: evidence_record upsert
The `evidence_record` action SHALL upsert `items` into `<writerId>.json` by item `id`: an existing id is replaced in place as a whole item, and a new id is appended in input order.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `runId` | string | yes | plain text | Plan run ID from `plan_prepare`, e.g. `plan-main-20260929T114125Z` |
| `writerId` | string | yes | plain text, `[A-Za-z0-9][A-Za-z0-9._-]{0,63}` | Writer that owns the file, e.g. `lane-static-structural-r1`, `main` |
| `status` | string enum | no | `running` or `done` | New writer status; omit to keep the stored one |
| `items` | array | no | JSON array, max 200 | Items with `id`, `summary`, `ref`, `body` |
| `brief` | string | no | Markdown, max 65536 bytes | Discovery brief; `writerId` `main` only |

| Item field | Limit |
|---|---|
| `id` | `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`, unique within its writer |
| `summary` | one line, max 200 characters |
| `ref` | one line, max 500 characters |
| `body` | no own limit; counts toward the 65536-byte file limit |

- The writer file's `updatedAt` is set to the current UTC time (RFC 3339) on every call.
- Result `record`: `writerId`, `status`, `itemCount` (items now in the file), `fileBytes` (file size), `briefPath` (empty unless this call stored a brief).
- `next` is `Stored <n> items for <writerId> (status <status>). Continue your step.`

#### Scenario: Replace and append
- **WHEN** writer `w1` holds items `F-x-1` and `F-x-0`, and `evidence_record` sends `F-x-1` (new summary, no body) and `F-x-2`
- **THEN** the file holds `F-x-1` (new content, no body), `F-x-0`, `F-x-2` in that order

#### Scenario: Record reports file size
- **WHEN** `evidence_record` stores two items for `explore-auth-flow` with `status: done`
- **THEN** `record.itemCount` is 2 and `record.status` is `done`
- **AND** `record.fileBytes` equals the size of `explore-auth-flow.json` on disk

### Requirement: evidence_record writer status
The `evidence_record` action SHALL set the writer status as shown below.

Writer status after each evidence_record call:

```mermaid
stateDiagram-v2
  [*] --> running: first record, status omitted or running
  [*] --> done: first record, status done
  [*] --> unreadable: file on disk is not valid JSON
  running --> done: status done
  done --> running: status running
  running --> running: status omitted
  done --> done: status omitted
  unreadable --> running: record, status omitted or running
  unreadable --> done: record, status done
```

- `unreadable` is a writer file that exists but is not valid JSON; a record replaces it and drops its old content.
- On replacement, `summary` contains `Replaced the unreadable writer file <path>.`

#### Scenario: New writer without status
- **WHEN** `evidence_record` is called for a writer with no file and no `status`
- **THEN** the stored status is `running`

#### Scenario: Corrupt writer file replaced
- **WHEN** `w1.json` holds invalid JSON and `evidence_record` sends one item for `w1`
- **THEN** `w1.json` holds exactly that item with status `running`
- **AND** `summary` contains `Replaced the unreadable writer file <path>`

### Requirement: evidence_record validation and brief
The `evidence_record` action SHALL validate every input before writing, SHALL store `brief` as `brief.md` only for `writerId` `main`, and SHALL write the writer file before `brief.md`.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `status` not `running` or `done` | `DomainError` | `status "<value>" is not valid` |
| `writerId` fails the pattern | `DomainError` | `writerId "<value>" is invalid` |
| More than 200 items | `DomainError` | `items has <n> entries, max 200` |
| Item id fails the pattern | `DomainError` | `items[<i>].id "<value>" is invalid` |
| Summary too long or multi-line | `DomainError` | `items[<i>].summary must be one line of at most 200 characters (got <n>)` |
| Ref too long or multi-line | `DomainError` | `items[<i>].ref must be one line of at most 500 characters` |
| `brief` with `writerId` other than `main` | `DomainError` | `brief is accepted only for writerId main` |
| `brief` over 65536 bytes | `DomainError` | `brief is <n> bytes, limit 65536` |
| Resulting writer file over 65536 bytes | `DomainError` | `writer <writerId> evidence would be <n> bytes, limit 65536` / split items or shorten body |

#### Scenario: Brief stored for main
- **WHEN** `evidence_record` is called with `writerId` `main` and `brief` `# Discovery Brief`
- **THEN** `<runId>.evidence/brief.md` holds that text
- **AND** `record.briefPath` is that file's path

#### Scenario: Brief write fails after writer file
- **WHEN** `brief.md` cannot be written
- **THEN** the tool returns `InfraError` `evidence write failed: <brief.md path>`
- **AND** `main.json` already holds the new items, so a retry does not duplicate them

### Requirement: evidence_digest writers section
The `evidence_digest` action SHALL return a `writers` section with a table of every writer file and the lists `missingWriters`, `stalledWriters`, and `unreadableWriters`, judged against the expected writer set.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `runId` | string | yes | plain text | Plan run ID |
| `expectedWriters` | string array | no | JSON array, max 32 | Dispatched writers; default is the run checkpoint's `expectedWriters` |
| `timeoutSeconds` | integer | no | 60–86400; 0 or absent = 1800 | Age of `updatedAt` after which a running writer is stalled |
| `statusOnly` | boolean | no | JSON boolean | `true` returns only the writers section |

| Output | Meaning |
|---|---|
| `writers.table` | Columns `writer`, `status`, `items`, `updatedAt`, `stalled`; one row per writer file, in writer-name order; `(no writers recorded)` when empty |
| `writers.missingWriters` | Expected writers with no file |
| `writers.stalledWriters` | Expected writers that are `running` with `updatedAt` older than the timeout (or unparsable), or whose file is unreadable |
| `writers.unreadableWriters` | Every writer whose file is not valid JSON, expected or not; its table row shows status `unreadable` |

- With no `expectedWriters` input and no checkpoint, `missingWriters` and `stalledWriters` are empty.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| An `expectedWriters` entry fails the writer pattern | `DomainError` | `expectedWriters[<i>] "<value>" is invalid` |
| More than 32 `expectedWriters` | `DomainError` | `expectedWriters has <n> entries, max 32` |
| `timeoutSeconds` outside 60–86400 | `DomainError` | `timeoutSeconds <n> is out of range 60-86400` / omit for the 1800-second default |
| Run checkpoint does not decode | `InfraError` | `plan run <runId> has a malformed checkpoint in <path>` / replace it with `plan_mark` marker `checkpoint` |

#### Scenario: Missing and stalled writers
- **WHEN** `expectedWriters` lists `lane-static-structural-r1` (no file) and `lane-content-coverage-r1` (running, updated 2000 seconds ago)
- **THEN** `missingWriters` is `["lane-static-structural-r1"]`
- **AND** `stalledWriters` is `["lane-content-coverage-r1"]`
- **AND** the table has no row for `lane-static-structural-r1`

#### Scenario: Unexpected running writer is never stalled
- **WHEN** writer `main` is running with `updatedAt` 5000 seconds old and `main` is not expected
- **THEN** the `main` row shows `stalled` `no`

#### Scenario: Expected writers from checkpoint
- **WHEN** `expectedWriters` is omitted and the run checkpoint lists `lane-static-structural-r1`, which has no file
- **THEN** `missingWriters` is `["lane-static-structural-r1"]`

#### Scenario: Wider timeout
- **WHEN** `timeoutSeconds` is 3000 and the only running expected writer was updated 2000 seconds ago
- **THEN** `stalledWriters` is empty

### Requirement: evidence_digest poll mode
With `statusOnly: true` the `evidence_digest` action SHALL return only the writers section (no `digest`), and SHALL choose `next` by the first matching row below.

| Condition | `next` |
|---|---|
| Any missing or stalled writer | `Missing: <list or (none)>. Stalled: <list or (none)>. Wait one more poll cycle; if a writer is still listed, force-progress past it (SKILL.md POLL step).` |
| No expected writers (none in the input and none in the run checkpoint) | `No expected writers: expectedWriters is empty and the run checkpoint lists none. Pass expectedWriters with the writer IDs you dispatched, then poll again.` |
| Every expected writer has a readable file with status `done` | `All expected writers are done. Fetch their results with evidence_get writerIds.` |
| Otherwise | `Poll again in about 60 seconds.` |

#### Scenario: All expected writers done
- **WHEN** `statusOnly` is `true` and the only expected writer `lane-a` has status `done`
- **THEN** `digest` is absent
- **AND** `next` is `All expected writers are done. Fetch their results with evidence_get writerIds.`

#### Scenario: No expected writers while polling
- **WHEN** `statusOnly` is `true`, `expectedWriters` is omitted, and the run checkpoint lists no expected writers
- **THEN** `next` is `No expected writers: expectedWriters is empty and the run checkpoint lists none. Pass expectedWriters with the writer IDs you dispatched, then poll again.`
- **AND** `next` does not say that all expected writers are done

#### Scenario: Stalled writer while polling
- **WHEN** `statusOnly` is `true` and expected writer `lane-b` is stalled
- **THEN** `next` is `Missing: (none). Stalled: lane-b. Wait one more poll cycle; if a writer is still listed, force-progress past it (SKILL.md POLL step).`
- **AND** `next` does not contain `re-dispatch`

### Requirement: evidence_digest run summary
Without `statusOnly` the `evidence_digest` action SHALL also return a `digest` section that never contains an item `body`.

| Output | Meaning |
|---|---|
| `digest.runId` | The run ID |
| `digest.planFilePath` | Plan file path stored in the run state |
| `digest.userPrompt` | The user prompt stored in the run state's creation intent |
| `digest.guardrailsFile` | Path of `<runId>.evidence/guardrails.md`, or empty when it does not exist |
| `digest.briefPath` | Path of `<runId>.evidence/brief.md`, or empty when it does not exist |
| `digest.instructions` | `planStyle.instructions` from `.sdlc-v2/local.toml`, read fresh on every call |
| `digest.checkpoint` | The run checkpoint: `step`, `iteration`, `expectedWriters`, `updatedAt` |
| `digest.index` | Columns `id`, `writer`, `ref`, `summary`; writers in name order, items in file order; max 200 item rows plus one overflow row; `(no items recorded)` when empty |

- The overflow row is `| … | — | — | <n> more; use evidence_get writerIds |`.
- Table cells escape `|` as `\|`, replace line breaks with spaces, and show `—` for an empty value.
- Items of unreadable writer files are left out of the index.
- `summary` is `<runId> — step <step>, iteration <i>; writers: <d> done, <r> running, <m> missing, <s> stalled[, <u> unreadable]; <n> items; <c> custom instructions.` Step defaults to `0` without a checkpoint.
- `next` starts with `If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first` and names `continue at step <step> (iteration <i>)`.
- `next` says: when lanes and lensReviewers are not in context, call `plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:"<runId>"})` first, with the `runId` of this call.
- When writers are missing or stalled, `next` ends with `Missing: <list>. Stalled: <list>. Wait one poll cycle (evidence_digest statusOnly); if a writer is still listed, re-dispatch it or force-progress past it.`

#### Scenario: Digest hides bodies
- **WHEN** a writer stored an item with body `BODY-SECRET-ONE` and `evidence_digest` is called
- **THEN** the rendered output does not contain `BODY-SECRET-ONE`
- **AND** `digest.index` contains `| F-auth-1 | explore-auth-flow | internal/auth.go:42 | token check skips expiry |`

#### Scenario: Resume point from checkpoint
- **WHEN** the run checkpoint has step `6.5` and iteration 2
- **THEN** `next` contains `continue at step 6.5 (iteration 2)`

#### Scenario: Resume call names the run
- **WHEN** `evidence_digest` is called with `runId` `plan-main-20261026T084445Z`
- **THEN** `next` contains `plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:"plan-main-20261026T084445Z"})`

#### Scenario: Index cap
- **WHEN** the run holds 201 items
- **THEN** `digest.index` has 200 item rows
- **AND** its last row is `| … | — | — | 1 more; use evidence_get writerIds |`

#### Scenario: Custom instructions added
- **WHEN** `.sdlc-v2/local.toml` gains `[planStyle] instructions = ["Cite file:line.", "Ask before adding a dependency."]` between two calls
- **THEN** the second call's `digest.instructions` holds both entries
- **AND** `summary` contains `; 2 custom instructions.`

### Requirement: evidence_get
The `evidence_get` action SHALL return the full content of items selected by `ids` and by `writerIds`, and SHALL list every id or writer it cannot find in `notFound`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `runId` | string | yes | plain text | Plan run ID |
| `ids` | string array | one of the two | JSON array, max 200 | Item ids; each matches items in every writer |
| `writerIds` | string array | one of the two | JSON array, max 32 | Writers whose items are all returned |

- An id found in several writers returns one block per writer, in writer-name order.
- An item selected twice (by id and by writer) is returned once.
- Unreadable writer files are skipped.
- Each item renders as `### <id> — <writerId>`, `- ref: <ref or —>`, `- summary: <summary>`, a blank line, then the body (`(no body)` when blank).
- `get.evidence` is `(no items found)` when nothing matches.

| Result | `next` |
|---|---|
| Everything found | `Bodies returned for <n> items.` |
| Something not found | `Not found: <list>. Check the digest index for valid ids.` |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Neither `ids` nor `writerIds` | `DomainError` | `evidence_get needs ids or writerIds` |
| More than 200 `ids` | `DomainError` | `ids has <n> entries, max 200` |
| An `ids` entry fails the item pattern | `DomainError` | `ids[<i>] "<value>" is invalid` |
| More than 32 `writerIds` | `DomainError` | `writerIds has <n> entries, max 32` |
| A `writerIds` entry fails the writer pattern | `DomainError` | `writerIds[<i>] "<value>" is invalid` |

#### Scenario: Known and unknown selectors
- **WHEN** `ids` is `["F-1", "F-missing"]` and `writerIds` is `["w-missing"]`, and only `F-1` exists
- **THEN** `get.evidence` contains the body of `F-1`
- **AND** `get.notFound` is `["F-missing", "w-missing"]`
- **AND** `next` is `Not found: F-missing, w-missing. Check the digest index for valid ids.`

#### Scenario: Same id in two writers
- **WHEN** writers `zeta` and `alpha` both hold item `R1` and `ids` is `["R1"]`
- **THEN** `get.evidence` contains `### R1 — alpha` before `### R1 — zeta`

#### Scenario: All items of a writer
- **WHEN** `writerIds` is `["w1"]` and `w1` holds items `A` and `B`
- **THEN** `get.evidence` contains `### A — w1` and `### B — w1`
- **AND** `next` is `Bodies returned for 2 items.`

### Requirement: openspec_instructions
The `openspec_instructions` action SHALL copy `openspec/config.yaml` into a new temp directory, run
`openspec new change <changeName>`, `openspec status --change <changeName> --json`, and
`openspec instructions <artifact> --change <changeName> --json` for each artifact there, and SHALL
return `schemaName` and `artifacts[]` `{id, outputPath, requires, template, instruction, context, rules}`
in status order, plus `guardrails` — the same list `plan_prepare` returns. It writes nothing in the repository.

| Condition | Class | Message (short) |
|---|---|---|
| Active worktree cannot be resolved | `DomainError` | `openspec_instructions: active worktree not resolved` |

#### Scenario: New change
- **WHEN** `openspec_instructions` is called with `changeName:"add-widget"` and no such change exists
- **THEN** `artifacts` lists `proposal`, `specs`, `design`, `tasks` with their templates
- **AND** `git status --porcelain` prints nothing

### Requirement: openspec_stage
The `openspec_stage` action SHALL replace the staging dir for `changeName` with the given `files`, write `stage.json`, and validate a temp copy, as defined by the `openspec-staging` capability. It SHALL also check every staged `.md` file for hard-to-read Mermaid colors, as defined by "Diagram contrast" in the `plan-writing-style` capability.

| Input | Encoding | Example |
|---|---|---|
| `changeName` | plain text, bare kebab-case | `add-widget` |
| `files` | JSON array of `{path, content}`; `path` relative to the change dir | `[{"path":"proposal.md","content":"# Proposal\n..."}]` |
| `planPath` | plain text, absolute path | `/Users/me/.claude/plans/add-widget.md` |

| Output | Meaning |
|---|---|
| `stagingDir` | Staging dir relative to the main worktree, e.g. `.sdlc-v2/openspec-staging/add-widget/` |
| `files` | `[{path, sha256}]` as written to `stage.json` |
| `valid` | `true` when `openspec validate <changeName> --strict` exits 0 in the temp copy and no staged file has a diagram contrast hit |
| `validateOutput` | CLI output of that validation, then one line `diagram contrast: <path>:<line>: <reason>: <text>` per hit |

- Each call replaces the whole staging dir, so a file dropped from `files` is removed.
- The staging dir is under the main worktree, so a run in any worktree of the repo finds it. The temp validation copy reads `openspec/config.yaml` and the current specs from the active worktree.
- The Suggestion of the staged-by-another-plan DomainError names the absolute path of the staging dir under the main worktree.
- `next` is `Staged and valid. Add the **OpenSpec-Staging:** header to the plan.` when `valid`, else `Fix the artifacts using validateOutput and call openspec_stage again.`
- The tool keeps `ReadOnly: true`: it writes only gitignored paths and the OS temp dir, and no path comes from a caller field without the name and path checks.

| Condition | Class | Message (short) |
|---|---|---|
| `changeName` empty or not bare kebab-case | `DomainError` | `openspec_stage: invalid changeName "<name>"` |
| A `files[].path` fails the path check | `DomainError` | `openspec_stage: path "<path>" not allowed` |
| `openspec` CLI not on PATH | `InfraError` | `openspec CLI not found on PATH` |
| Active worktree cannot be resolved | `DomainError` | `openspec_stage: active worktree not resolved` |

#### Scenario: Stage and validate
- **WHEN** `openspec_stage` is called with `changeName:"add-widget"` and valid proposal, spec, design, and tasks files
- **THEN** `stagingDir` is `.sdlc-v2/openspec-staging/add-widget/`
- **AND** `valid` is `true`
- **AND** `git status --porcelain` prints nothing

#### Scenario: Restage drops a file
- **WHEN** a second call for `add-widget` omits `design.md`
- **THEN** `<main-worktree>/.sdlc-v2/openspec-staging/add-widget/design.md` no longer exists

#### Scenario: Pastel diagram in a staged artifact
- **WHEN** line 30 of the staged `proposal.md` is `classDef new fill:#d4f7d4,stroke:#2a7a2a` inside a mermaid block and the CLI validation passes
- **THEN** `valid` is `false`
- **AND** `validateOutput` contains `diagram contrast: proposal.md:30: no text color: classDef new fill:#d4f7d4,stroke:#2a7a2a`

#### Scenario: Stage from a linked worktree
- **WHEN** `openspec_stage` is called for `add-widget` in the linked worktree `/repo-wt` of the main worktree `/repo`
- **THEN** `stagingDir` is `.sdlc-v2/openspec-staging/add-widget/`
- **AND** the files exist under `/repo/.sdlc-v2/openspec-staging/add-widget/`

#### Scenario: Staged-by-another-plan Suggestion names the main dir
- **WHEN** the `stage.json` under `/repo/.sdlc-v2/openspec-staging/add-widget/` has `planPath` `/plans/a.md`
- **AND** an `openspec_stage` call for `add-widget` has `planPath` `/plans/b.md`
- **THEN** the Suggestion of the DomainError names `/repo/.sdlc-v2/openspec-staging/add-widget`

### Requirement: merge_results blocking count
The `merge_results` action SHALL return `blockingCount`: the number of blocking issues after the merge, `0` too. The value SHALL equal the count in its summary text. Other actions SHALL not return `blockingCount`.

#### Scenario: Two blocking issues
- **WHEN** `merge_results` merges lens results with 2 blocking issues and 1 advisory issue
- **THEN** the output has `blockingCount: 2`

#### Scenario: No blocking issues
- **WHEN** `merge_results` merges lens results with no blocking issue
- **THEN** the output has `blockingCount: 0` and `mergedStatus: "Approved"`

#### Scenario: Other action
- **WHEN** the call uses `action: "material_snapshot"`
- **THEN** the output has no `blockingCount`

### Requirement: Stable finding IDs
`merge_results` SHALL give every issue in `allIssues` an `id`: `f-` plus the first 8 hex characters of the SHA-256 of its dedup key (gate ID and lower-case trimmed summary). It SHALL ignore an `id` in the input.

#### Scenario: Same finding twice
- **WHEN** two `merge_results` calls each hold gate `G14` with summary `Missing test`
- **THEN** both issues have the same `id`

#### Scenario: Case and spaces
- **WHEN** one summary is ` Missing Test ` and another is `missing test` on the same gate
- **THEN** both issues have the same `id`

#### Scenario: Input id
- **WHEN** an input issue has `id` `f-00000000`
- **THEN** the output `id` is the computed value

### Requirement: Preplan context
The `preplan_context` action SHALL return the plan guardrails and the topic file path, SHALL create the topic file with the skeleton only when no topic file of the slug exists, and SHALL NOT start a plan run.

- Skeleton: the title, `**Status:**` and `**Started:**` lines, then `## Goal`, `## Problem and benefit`, `## Users and effect`, `## Risk if wrong`, `## Non-goals`, `## Flows`, `## Contracts`, `## Decisions` (table header only).

#### Scenario: New topic
- **WHEN** `topic` is `auth flow`, the UTC date is `2026-10-12`, and `<main-worktree>/.sdlc-v2/preplan/` holds no topic file of the slug `auth-flow`
- **THEN** `<main-worktree>/.sdlc-v2/preplan/2026-10-12-auth-flow.md` exists with the skeleton text
- **AND** the file starts with the line `# Preplan: auth flow`, then the line `**Status:** in progress`
- **AND** the file holds a `**Started:**` line with the UTC time of the call (RFC 3339), after the `**Status:**` line
- **AND** the file holds the 8 sections in skeleton order, and `## Contracts` comes right after `## Flows` and right before `## Decisions`
- **AND** the file has no `## Open questions` section and no `## Guardrail check` section
- **AND** the file ends after the `## Decisions` table header
- **AND** `preplanCreated` is `true`
- **AND** the summary says `Created topic file 2026-10-12-auth-flow.md.`
- **AND** `next` is `Read preplanFile, then do Step 2 of the preplan skill: write the topic argument as an idea: note, then show the start card. Then ask the first question.`

#### Scenario: Existing topic
- **WHEN** the folder holds `auth-flow.md` or `2026-10-01-auth-flow.md` with all 8 skeleton headings
- **THEN** the tool returns that file
- **AND** the file content does not change
- **AND** `preplanCreated` is `false`
- **AND** `next` is `Read preplanFile, then do Step 2 of the preplan skill: write the status in progress, list the open questions and the earlier Working notes as not checked, then show the start card. Then continue with its first gap: the first empty section, then the open questions, if any.`

#### Scenario: Name that does not match
- **WHEN** the folder holds only `other-auth-flow.md`, `2026-1-12-auth-flow.md` and `auth-flow.md.bak`
- **THEN** the tool creates a new dated topic file

#### Scenario: Two matching files
- **WHEN** the folder holds `auth-flow.md` and `2026-10-01-auth-flow.md`
- **THEN** the tool returns a `DataError` that names both files
- **AND** the Suggestion is `Rename or delete one of: 2026-10-01-auth-flow.md, auth-flow.md. Then run /sdlc:preplan again.`
- **AND** no file is written

#### Scenario: Folder that cannot be listed
- **WHEN** a regular file is at the `.sdlc-v2/preplan` path
- **THEN** the tool returns an `InfraError` whose message starts with `preplan_context: list: `
- **AND** the Suggestion starts with `Make <dir> a folder that you can read`
- **AND** no file is written

#### Scenario: Folder over the bound
- **WHEN** `.sdlc-v2/preplan` holds more than 10000 names
- **THEN** the tool returns an `InfraError` with the Suggestion `Move old topic files out of <dir>. Then run /sdlc:preplan again.`
- **AND** no file is written

#### Scenario: Missing folder
- **WHEN** `.sdlc-v2/preplan` does not exist
- **THEN** the tool creates the folder and a dated topic file

#### Scenario: Bad topic
- **WHEN** `topic` is `!!!`
- **THEN** the tool returns a `DomainError` with a Suggestion
- **AND** no file is written

#### Scenario: No guardrails configured
- **WHEN** the config has no plan guardrails
- **THEN** the summary says `0 guardrail(s) loaded — none configured.`
- **AND** `next` is not empty

#### Scenario: Guardrails unavailable
- **WHEN** the plan config cannot be read
- **THEN** `next` ends with `preplan_check writes the warning into the Guardrail check line at Step 4.`

#### Scenario: Dangling preplan folder link
- **WHEN** `.sdlc-v2/preplan` is a symlink to `<target>`, which does not exist
- **THEN** the tool returns an `InfraError` whose message names `.sdlc-v2/preplan` and `<target>`
- **AND** the Suggestion is `Start a new session so the session-start hook repairs the link, or run: mkdir -p <target>`
- **AND** `<target>` is not created
- **AND** nothing is written

#### Scenario: Dangling topic file link
- **WHEN** the topic file path is a symlink whose target does not exist
- **THEN** the tool returns an `InfraError` that names the link and its target, with the Suggestion `Remove the link, then try again: rm <link>`
- **AND** the result is not `preplanCreated: false`
- **AND** nothing is written

### Requirement: Stage error for a target spec
The `openspec_stage` action SHALL return an InfraError with a Suggestion when it cannot copy a current target spec into its validation copy.

#### Scenario: Target spec too large
- **WHEN** `openspec/specs/tool-validate/spec.md` is over 1 MiB and the change has a delta for `tool-validate`
- **THEN** the tool returns an InfraError that names the file
- **AND** the Suggestion is `Check read permission on the named spec under openspec/specs/, then call openspec_stage again.`

### Requirement: Preplan check line
The `preplan_check` action SHALL write one `**Guardrail check:**` line into the existing topic file of the topic, and SHALL NOT create a topic file.

- Line form: `**Guardrail check:** <G> guardrails, <P> proposals: <a> pass, <b> kept, <c> dropped. Last check: <UTC RFC 3339 time>.`
- `<G>` is the loaded guardrail count. `<P>` is the sum of the three counts.

#### Scenario: First check
- **WHEN** the topic file `2026-10-21-auth-flow.md` has no check line, 53 guardrails load, the counts are 6, 1 and 0, and the UTC time is `2026-10-21T17:05:00Z`
- **THEN** the line after the `**Started:**` line and one blank line is `**Guardrail check:** 53 guardrails, 7 proposals: 6 pass, 1 kept, 0 dropped. Last check: 2026-10-21T17:05:00Z.`
- **AND** every other byte of the file is the same
- **AND** the summary is `Wrote the Guardrail check line of 2026-10-21-auth-flow.md.`
- **AND** `next` is `Read preplanFile again before your next edit: preplan_check rewrote it. Then follow the Step 4 route table.`

#### Scenario: No Started line
- **WHEN** the first 4096 bytes have a `**Status:**` line, no `**Started:**` line and no check line
- **THEN** the tool adds the check line after the `**Status:**` line

#### Scenario: Later check
- **WHEN** the first 4096 bytes of the topic file hold a check line and the counts are 2, 0 and 0
- **THEN** the tool replaces that line
- **AND** the file has exactly one check line
- **AND** the line shows `2 proposals: 2 pass, 0 kept, 0 dropped`

#### Scenario: Undated file name
- **WHEN** the only topic file of the slug `auth-flow` is `auth-flow.md`
- **THEN** the tool writes the check line into `auth-flow.md`

#### Scenario: Guardrails unavailable
- **WHEN** the plan config cannot be read
- **THEN** the check line ends with ` Guardrails unavailable: Failed to read plan config: <error text>.` on the same line

#### Scenario: Clock not in UTC
- **WHEN** the clock of the server is in UTC+2
- **THEN** the time in the check line ends with `Z`

#### Scenario: Line end of the file
- **WHEN** the topic file uses CR LF line ends
- **THEN** the new check line ends with CR LF

### Requirement: Preplan check errors
The `preplan_check` action SHALL return an error with a Suggestion and SHALL leave the topic file unchanged when the input or the topic file is not valid.

#### Scenario: Missing count
- **WHEN** `keptCount` is absent
- **THEN** the tool returns a `DomainError` whose message is `preplan_check: keptCount is required`
- **AND** the file bytes do not change

#### Scenario: Negative count
- **WHEN** `passCount` is `-1`
- **THEN** the tool returns a `DomainError` whose message is `preplan_check: passCount is -1, must be 0 or more`

#### Scenario: Bad topic
- **WHEN** `topic` is `!!!`
- **THEN** the tool returns a `DomainError` whose message starts with `preplan_check:`

#### Scenario: No topic file
- **WHEN** `topic` is `no such topic` and no topic file of its slug exists
- **THEN** the tool returns a `DomainError` whose message contains `no topic file for topic`
- **AND** the Suggestion is `Run plan_support with action preplan_context and this topic first.`
- **AND** no file is created

#### Scenario: Two topic files
- **WHEN** the folder holds `auth-flow.md` and `2026-10-01-auth-flow.md`
- **THEN** the tool returns a `DataError` that names both files
- **AND** the Suggestion is `Rename or delete one of: 2026-10-01-auth-flow.md, auth-flow.md. Then run /sdlc:preplan again.`

#### Scenario: Symlink at the topic file
- **WHEN** the topic file path is a symlink, a folder or a named pipe
- **THEN** the tool returns a `DomainError`
- **AND** the link and its target do not change

#### Scenario: File over the read limit
- **WHEN** the topic file has 8 MiB plus 1 byte
- **THEN** the tool returns a `DataError`
- **AND** the Suggestion is `Make the topic file smaller than 8 MiB by hand, then call preplan_check again.`

#### Scenario: No header line
- **WHEN** the first 4096 bytes hold no check line, no `**Started:**` line and no `**Status:**` line
- **THEN** the tool returns a `DataError`
- **AND** the Suggestion is `Add a **Status:** line near the top of the topic file by hand, then call preplan_check again.`

#### Scenario: Write failure
- **WHEN** the rename of the temp file fails
- **THEN** the tool returns an `InfraError`
- **AND** the topic file stays as it was

### Requirement: evidence_record writer start time
The `evidence_record` action SHALL set `updatedAt` (UTC, RFC 3339) on every write. A write to a writer file that has no `startedAt` SHALL set `startedAt` to that `updatedAt`; every later write SHALL keep it. The `record` output SHALL echo `startedAt` and `updatedAt`. The `evidence_digest` writers table does not change.

#### Scenario: First write
- **WHEN** `evidence_record` writes writer `lane-style-compliance-r1` for the first time
- **THEN** the writer file has `startedAt` equal to `updatedAt`

#### Scenario: Later write
- **WHEN** `evidence_record` writes the same writer again later
- **THEN** `startedAt` keeps its first value
- **AND** `updatedAt` holds the time of the later write
- **AND** `record` echoes that `startedAt` and `updatedAt`

#### Scenario: File from before the change
- **WHEN** a writer file has no `startedAt` and `evidence_record` writes that writer
- **THEN** the call succeeds and the file has `startedAt` equal to `updatedAt`, which is later than the writer's real start

#### Scenario: Unreadable file replaced
- **WHEN** a writer file cannot be decoded (for example its `startedAt` is not a string) and `evidence_record` writes that writer
- **THEN** the call replaces the file and sets a new `startedAt` equal to `updatedAt`

### Requirement: Preplan section write
The `preplan_write` action SHALL replace the body under the first matching `## <section>` heading of an existing topic file with `content`, after `content` passes the topic-file format rules. It SHALL find and read the file as `preplan_check` does and SHALL never create one.

#### Scenario: Repeated write
- **WHEN** two calls send the same `Decisions` body
- **THEN** the file after the second call equals the file after the first call

#### Scenario: Absent section with empty content
- **WHEN** `section` is `Open questions`, `content` is empty and the file has no `## Open questions` heading
- **THEN** the file is unchanged and `written` is `(none)`

#### Scenario: Empty content deletes Open questions
- **WHEN** `section` is `Open questions`, `content` is empty and the file has a `## Open questions` section
- **THEN** the file has no `## Open questions` section

#### Scenario: Open questions added
- **WHEN** `section` is `Open questions`, `content` is `- Who owns the cut?` the file has no `## Open questions` heading and no `## Working notes` heading
- **THEN** the file has a `## Open questions` section after `## Decisions`

#### Scenario: Open questions added after Working notes
- **WHEN** `section` is `Open questions`, `content` is `- Who owns the cut?`, the file has no `## Open questions` heading and has a `## Working notes` section
- **THEN** the file has a `## Open questions` section after `## Working notes`

#### Scenario: File mode kept
- **WHEN** the topic file has mode 0600 and a write succeeds
- **THEN** the topic file still has mode 0600

### Requirement: Preplan format rules for every section
The `preplan_write` action SHALL refuse a body that breaks P1, P2 or P3 with a `DomainError` `Section "<section>" breaks rule <id>: <detail>`, and SHALL write nothing.

| Rule | Rule text |
|---|---|
| P1 | body is at most 65536 bytes |
| P2 | no line that starts with `# ` or `## ` outside a code fence |
| P3 | every code fence opened in the body closes in the body |

#### Scenario: Body too large
- **WHEN** the body of `content` is 65537 bytes after the line ends are normalised (CRLF to LF, final line ends removed)
- **THEN** the tool returns a `DomainError` that names rule `P1`, 65537 bytes and the limit 65536 bytes
- **AND** the file bytes are unchanged

#### Scenario: Heading in the body
- **WHEN** `content` for `Goal` holds the line `## Extra`
- **THEN** the tool returns a `DomainError` that names rule `P2`

### Requirement: Preplan format rules for each section
The `preplan_write` action SHALL refuse a body that breaks the rule of its section with a `DomainError` that names the rule, and SHALL write nothing.

| Rule | Section |
|---|---|
| P4-P7 | Decisions: table header, rows, notes, `Smallest cut:` line |
| P8 | Non-goals: bullets or `None stated.` |
| P9 | Open questions: bullets |
| P10 | Flows: `No flow change.` or a `mermaid` fence with allowed `classDef` lines |
| P11 | Guardrail check: empty body only |

#### Scenario: Repeated Decisions id
- **WHEN** the `Decisions` body has two rows with `#` value `2`
- **THEN** the tool returns a `DomainError` that names rule `P5`

#### Scenario: Smallest cut names a dropped row
- **WHEN** the `Decisions` body ends with `Smallest cut: #4.` and row 4 starts with `Dropped:`
- **THEN** the tool returns a `DomainError` that names rule `P7`

#### Scenario: Pastel classDef
- **WHEN** the `Flows` body holds `classDef new fill:#ccffcc`
- **THEN** the tool returns a `DomainError` that names rule `P10`

#### Scenario: Guardrail check body
- **WHEN** `section` is `Guardrail check` and `content` is not empty
- **THEN** the tool returns a `DomainError` that names rule `P11`

### Requirement: Preplan status write
The `preplan_write` action SHALL write `**Status:** <topicStatus>` in place of the first Status line in the first 4096 bytes. With no such line it SHALL insert one before the `**Started:**` line, else after the `# ` title line, else as the first line.

#### Scenario: No Status line
- **WHEN** the file has a `**Started:**` line and no Status line, and `topicStatus` is `paused`
- **THEN** the line `**Status:** paused` is before the `**Started:**` line

#### Scenario: Paused
- **WHEN** `topicStatus` is `paused`
- **THEN** `next` is `The topic file is paused. End the preplan run. Run /sdlc:preplan with the same topic to continue.`

#### Scenario: Section and status in one call
- **WHEN** a call sets `section` `Decisions` and `topicStatus` `ready for plan`
- **THEN** `written` holds `Decisions` and `Status`

### Requirement: Preplan ready list
When `topicStatus` is `ready for plan`, the `preplan_write` action SHALL return `readyTopicFiles` with this file first, then up to 3 other topic files with status `ready for plan` from the newest 100 topic files, newest first, as absolute paths, and `readyLeftOut` with the count of ready files not listed.

#### Scenario: Five ready files
- **WHEN** this file and 4 other topic files have status `ready for plan`
- **THEN** `readyTopicFiles` holds 4 paths, this file first
- **AND** `readyLeftOut` is 1

#### Scenario: Folder list fails
- **WHEN** the preplan folder list fails after the write
- **THEN** the call succeeds and `readyTopicFiles` holds this file only
- **AND** `summary` holds `Ready topic files not listed:`

### Requirement: Preplan write input errors
The tool SHALL return a `DomainError` and write nothing for each bad input below.

| Input | Message stem |
|---|---|
| `content` without `section` | `content needs section` |
| no `section` and no `topicStatus` | `nothing to write` |
| unknown `section` | `section "<s>" is not a topic-file section` |
| `topicStatus` not in the 3 values | `topicStatus "<v>" is not a preplan status` |
| `section`, `content` or `topicStatus` with another action | `<field> is a preplan_write field` |

#### Scenario: Field sent with another action
- **WHEN** `action` is `preplan_check` and the call sets `section`
- **THEN** the tool returns a `DomainError` `section is a preplan_write field`
- **AND** the check line is not written

#### Scenario: Section hidden by an open fence
- **WHEN** an open code fence comes before the `## Decisions` heading
- **THEN** the tool returns a `DataError` `section "Decisions" not found in <file>`
- **AND** its Suggestion names `preplan_context`

### Requirement: verify_requirements_context inputs
The action SHALL require `verifyKind` (one of `topic`, `file`, `jira`, `issue`) and `verifyValue` (at most 4096 bytes), and SHALL refuse `topic`, `section`, `content` and `topicStatus`.

#### Scenario: Bad kind
- **WHEN** `verifyKind` is omitted or not in the enum
- **THEN** the tool returns a `DomainError` that starts with `verify_requirements_context: verifyKind must be one of topic, file, jira, issue`

#### Scenario: Value too long
- **WHEN** `verifyValue` is 4097 bytes
- **THEN** the tool returns a `DomainError` that starts with `verify_requirements_context: verifyValue is 4097 bytes; the limit is 4096 bytes`

#### Scenario: Field of another action
- **WHEN** `action` is `preplan_check` and the call sets `verifyKind`
- **THEN** the tool returns a `DomainError` that starts with `preplan_check: verifyKind is a verify_requirements_context field`

### Requirement: verify_requirements_context writes nothing
The action SHALL write, create and delete no file for every input kind.

#### Scenario: Topic with no file
- **WHEN** `verifyKind` is `topic` and no topic file of the slug exists
- **THEN** the tool returns a `DomainError` with the Suggestion `Check the topic name against the files in .sdlc-v2/preplan/. For a file outside that folder, run /sdlc:verify-requirements --file <path>.`
- **AND** no file is created

### Requirement: verify_requirements_context topic kind
The action SHALL find the topic file as `preplan_check` does and SHALL return `structureFindings` and `openQuestions` with `structureChecks` `ran`.

#### Scenario: Cut line names a dropped row
- **WHEN** row `#2` starts with `Dropped:` and the cut line is `Smallest cut: #1, #2.`
- **THEN** `structureFindings` holds `{rule: cut-not-live, section: "## Decisions", row: "#2"}`

#### Scenario: Two matching topic files
- **WHEN** two topic files match the slug
- **THEN** the tool returns a `DataError`

### Requirement: verify_requirements_context file kind
The action SHALL accept a regular file of at most 8 MiB, with a relative path resolved against the active worktree, and SHALL return `structureChecks` `not run: the input is not a topic file`.

#### Scenario: No file at the path
- **WHEN** no file exists at `verifyValue`
- **THEN** the tool returns a `DomainError` that starts with `verify_requirements_context: no file at`

#### Scenario: File over 8 MiB
- **WHEN** the file is 8388609 bytes
- **THEN** the tool returns a `DataError` that names the size and the limit `8388608 bytes (8 MiB)`

### Requirement: verify_requirements_context jira kind
The action SHALL check the key format and SHALL return `jiraProject` with `structureChecks` `not run: the input is a Jira ticket`. It SHALL NOT read Jira.

#### Scenario: Valid key
- **WHEN** `verifyValue` is `INT-4571`
- **THEN** the result holds `verifySource: INT-4571` and `jiraProject: INT`

#### Scenario: Bad key
- **WHEN** `verifyValue` is `int4571`
- **THEN** the tool returns a `DomainError` that starts with `verify_requirements_context: int4571 is not a Jira key`

### Requirement: verify_requirements_context issue kind
The action SHALL accept an issue number of 1 to 10 digits with no leading zero, SHALL run `gh issue view <n> --json title,body` in the active worktree, and SHALL return `issueTitle` and `issueBody` as data.

#### Scenario: Issue read
- **WHEN** `gh` prints `{"title":"T","body":"B"}` for issue 42
- **THEN** the result holds `issueTitle: T`, `issueBody: B`, `verifySource: #42`

#### Scenario: Issue not found
- **WHEN** `gh` fails with `Could not resolve to an Issue`
- **THEN** the tool returns a `DomainError` that starts with `verify_requirements_context: issue #<n> not found in this repository`

#### Scenario: gh not authenticated
- **WHEN** `gh` fails with `gh auth login` in its error text
- **THEN** the tool returns an `InfraError` with the Suggestion `Run gh auth login, then run /sdlc:verify-requirements again.`

### Requirement: verify_requirements_context OpenSpec lists
The action SHALL return the main specs and the active changes of the active worktree, each spec with its requirement headings, and SHALL report a read failure as a warning line, not as an error.

#### Scenario: No OpenSpec
- **WHEN** `openspec/config.yaml` does not exist
- **THEN** `openspecStatus` reads `not present: openspec/config.yaml not found` and both lists render `(none)`

#### Scenario: Archived change
- **WHEN** a change is under `openspec/changes/archive/`
- **THEN** `openspecActiveChanges` does not hold the change

#### Scenario: Spec over 1 MiB
- **WHEN** a spec file is larger than 1 MiB
- **THEN** the list holds the spec with `requirements: []` and `openspecWarnings` names it

### Requirement: Preplan topic file name
The `preplan_context` action SHALL use the one file in `.sdlc-v2/preplan/` named exactly `<slug>.md` or `YYYY-MM-DD-<slug>.md` (4, 2 and 2 digits) as the topic file, and SHALL name a new file `YYYY-MM-DD-<slug>.md` with the UTC date of the call.

- The slug of the topic: lowercase ASCII letters, digits and `-`.
- A topic is 1-50 characters on one line, with at least one ASCII letter or digit.
- The tool reads at most 10000 names of the folder.

#### Scenario: Undated file name
- **WHEN** the only topic file of the slug `auth-flow` is `auth-flow.md`
- **THEN** `preplan_context` returns `auth-flow.md` as `preplanFile`
- **AND** no dated file is created

#### Scenario: Topic with two words
- **WHEN** `topic` is `Auth Flow`, the UTC date is `2026-10-12` and no topic file of the slug exists
- **THEN** the new file is `2026-10-12-auth-flow.md`

#### Scenario: Topic too long
- **WHEN** `topic` has 51 characters after the outer spaces are trimmed
- **THEN** the tool returns a `DomainError` with a Suggestion
- **AND** no file is written

### Requirement: Preplan heading repair
The `preplan_context` action SHALL add each absent skeleton heading of an existing topic file after its nearest earlier section, SHALL return the added headings in `addedSections` in skeleton order, and SHALL write nothing when every heading is there.

#### Scenario: Older topic file
- **WHEN** the topic file has only the sections `## Goal`, `## Users and effect`, `## Flows` and `## Decisions`
- **THEN** the tool adds `## Problem and benefit`, `## Risk if wrong`, `## Non-goals` and `## Contracts`
- **AND** `## Contracts` comes right after `## Flows` and right before `## Decisions`
- **AND** `addedSections` lists `## Problem and benefit`, `## Risk if wrong`, `## Non-goals`, `## Contracts`
- **AND** the summary holds `Added 4 section heading(s): ## Problem and benefit, ## Risk if wrong, ## Non-goals, ## Contracts.`
- **AND** `next` starts with `Read preplanFile: preplan_context added 4 section heading(s).`

#### Scenario: Older topic file with no Flows section
- **WHEN** the topic file has each skeleton section except `## Flows` and `## Contracts`
- **THEN** the file has `## Flows` right after `## Non-goals`, then `## Contracts`, then `## Decisions`

#### Scenario: Every heading present
- **WHEN** the topic file has all 8 skeleton headings
- **THEN** the file bytes do not change
- **AND** `addedSections` is `(none)`

#### Scenario: Open fence at the end of an older file
- **WHEN** a code fence is still open at the end of a topic file that lacks a skeleton heading
- **THEN** the tool adds a closing fence line at the end of the file before the added headings
- **AND** the summary names that closing fence line

### Requirement: Preplan Contracts format rule
The `preplan_write` action SHALL refuse a `Contracts` body that breaks rule P12 with a `DomainError` that names `P12`, and SHALL write nothing.

- P12 form: each line outside a code fence is a label line `**#<id>[, #<id>] <Kind>: <name>**` (Kind is `Endpoint`, `Data`, `Config` or `Message`), a line of the code fence or table right below a label, or the one line `No contract: #<id>, #<id>.` with ascending ids.
- P12 reads only the Contracts body, not the `## Decisions` table.

#### Scenario: Valid Contracts body
- **WHEN** the `Contracts` body is the line `**#2 Endpoint: POST /api/topics**`, an `http` code fence that closes, a blank line and the line `No contract: #1, #5.`
- **THEN** the tool replaces the full `## Contracts` body with that body

#### Scenario: Contracts ids that are not in Decisions
- **WHEN** the `Contracts` body has the label line `**#9 Data: topics table**` and a table, and `## Decisions` has no row 9
- **THEN** the tool writes the body

#### Scenario: Blank Contracts body
- **WHEN** `section` is `Contracts` and `content` is an empty string
- **THEN** the tool returns the `DomainError` `Section "Contracts" breaks rule P12: the body is blank: send a labelled block or a No contract line`
- **AND** the file bytes are unchanged

#### Scenario: Prose line in Contracts
- **WHEN** the `Contracts` body is the line `The endpoint takes a name.`
- **THEN** the tool returns the `DomainError` `Section "Contracts" breaks rule P12: line 1 is not a label line, a code fence, a table row or the No contract line: "The endpoint takes a name.". A label line is **#<id>[, #<id>] <Kind>: <name>**, and Kind is one of Endpoint, Data, Config, Message`

#### Scenario: Old no-contract line
- **WHEN** the `Contracts` body is the line `No contract change.`
- **THEN** the tool returns a `DomainError` that names rule `P12` and line 1

#### Scenario: Label with no block
- **WHEN** the `Contracts` body is `**#2 Endpoint: POST /x**`, then `**#3 Data: t**` and a table
- **THEN** the tool returns the `DomainError` `Section "Contracts" breaks rule P12: line 1 is a label line with no code fence or table below it: put a code fence or a table right below each label line`

#### Scenario: Unknown kind
- **WHEN** the `Contracts` body is `**#2 Api: x**` and a code fence
- **THEN** the tool returns a `DomainError` that names rule `P12` and line 1

#### Scenario: Id in a label and in the no-contract line
- **WHEN** the `Contracts` body is `**#2 Endpoint: POST /x**`, a code fence and `No contract: #2.`
- **THEN** the tool returns the `DomainError` `Section "Contracts" breaks rule P12: #2 is in a label line and in the No contract line: keep each id in one place only`

#### Scenario: Two blocks with one kind and name
- **WHEN** the `Contracts` body has `**#1 Data: Topics**` with a table and `**#2 Data: topics**` with a table
- **THEN** the tool returns a `DomainError` that names rule `P12`

#### Scenario: No-contract ids out of order
- **WHEN** the `Contracts` body is the line `No contract: #5, #2.`
- **THEN** the tool returns a `DomainError` that names rule `P12`

#### Scenario: Repeated no-contract id
- **WHEN** the `Contracts` body is the line `No contract: #2, #2.`
- **THEN** the tool returns the `DomainError` `Section "Contracts" breaks rule P12: line 1 (the No contract line) lists #2 twice: list each id once`

#### Scenario: P12 Suggestion
- **WHEN** the tool refuses a `Contracts` body with rule `P12`
- **THEN** the Suggestion names the label form `**#<id>[, #<id>] <Kind>: <name>**` and each kind: `Endpoint, Data, Config, Message`

#### Scenario: Open fence in Contracts
- **WHEN** the `Contracts` body is a label line and a code fence that does not close
- **THEN** the tool returns a `DomainError` that names rule `P3`, not `P12`

### Requirement: Preplan check contract gaps
The `preplan_check` action SHALL return `contractMissing` and `contractStale`, read from the live `## Decisions` rows and the contract answers in `## Contracts`, each in ascending order, and SHALL render an empty list as `(none)`.

- A live row has a Decision cell that starts with neither `Dropped:` nor `Moved:`.
- A contract answer is a label line outside a code fence that lists `#<n>`, or `#<n>` in the `No contract:` line.
- Other actions return neither field.

#### Scenario: Skeleton file
- **WHEN** the topic file has no `## Decisions` row and a blank `## Contracts` body
- **THEN** the output holds `- contractMissing: (none)` and `- contractStale: (none)`

#### Scenario: Live rows with no answer
- **WHEN** `## Decisions` has the live rows 1 and 2 and `## Contracts` is blank
- **THEN** the output holds the line `- contractMissing:` followed by the lines `  - #1` and `  - #2`
- **AND** `contractStale` is `(none)`
- **AND** `next` holds `contractMissing lists 2 live proposal(s) with no contract answer: #1, #2.`

#### Scenario: Each live row answered
- **WHEN** `## Decisions` has the live rows 1 and 2, and `## Contracts` holds `**#1 Data: topics table**` with a table and the line `No contract: #2.`
- **THEN** `contractMissing` is `(none)`
- **AND** `contractStale` is `(none)`

#### Scenario: Dropped and moved rows
- **WHEN** row 1 is live, row 2 starts with `Dropped:`, row 3 starts with `Moved:`, and `## Contracts` holds `**#1, #2 Data: topics table**` with a table and `No contract: #3.`
- **THEN** `contractMissing` is `(none)`
- **AND** `contractStale` lists `#2` and `#3`
- **AND** `next` holds `contractStale lists 2 id(s) that are not live: #2, #3. Readers skip them. The next ## Contracts write that keeps another block removes them.`

#### Scenario: No Contracts heading
- **WHEN** row 1 is live and the topic file has no `## Contracts` heading
- **THEN** `contractMissing` lists `#1`

#### Scenario: Label that is not valid
- **WHEN** row 1 is live and the only text that names `#1` in `## Contracts` is `**#1 Api: x**` or a line inside a code fence
- **THEN** `contractMissing` lists `#1`
- **AND** `next` holds `## Contracts breaks a format rule` and the P12 error of the body

#### Scenario: Decisions table that breaks P4 or P5
- **WHEN** `## Decisions` has two rows with `#` value `1`, or a row with 2 cells, or a damaged header line
- **THEN** `contractMissing` and `contractStale` are `(none)`
- **AND** `contractChecked` is false
- **AND** `next` holds `The contract check did not run: the ## Decisions table breaks rule P4 or P5.`

### Requirement: Preplan check contract status
The `preplan_check` action SHALL return `contractChecked`: true when the contract check ran, and false when a code fence is still open at the end of the file, when the file has no `## Decisions` heading, or when the `## Decisions` table breaks rule P4 or P5.

- When `contractChecked` is false, `contractMissing` and `contractStale` are `(none)`, and `summary` and `next` name the cause.
- Other actions do not return the field.

#### Scenario: Open fence hides Contracts and Decisions
- **WHEN** a code fence that opens in `## Flows` is still open at the end of the file
- **THEN** `contractChecked` is false and both lists are `(none)`
- **AND** `next` holds `The contract check did not run: a code fence is still open, so the headings after it count as absent.`

#### Scenario: No Decisions heading
- **WHEN** the topic file has no `## Decisions` heading and `## Contracts` lists `#1`
- **THEN** `contractChecked` is false and `contractStale` is `(none)`
- **AND** `next` holds `The contract check did not run: the file has no ## Decisions heading.`

#### Scenario: Other action
- **WHEN** `action` is `preplan_context`
- **THEN** the output has no `contractMissing` field and no `contractStale` field

### Requirement: Working notes section of preplan_write
The `preplan_write` action SHALL accept the section `Working notes`. It SHALL add an absent section directly after `## Decisions`, so the section comes before `## Open questions` when that section is there. An empty `content` SHALL delete the section. Each line of the body SHALL be a bullet `- <tag>: <text>` with the tag `idea:`, `finding:`, `draft:` or `check in progress:`. A body that breaks this rule, or a body of only spaces, SHALL be refused with rule P13 and a Suggestion.

#### Scenario: Add the section
- **WHEN** a call sets `section` `Working notes` on a file with no such section
- **THEN** the file has the section after `## Decisions` with the body

#### Scenario: Add the section before Open questions
- **WHEN** a call sets `section` `Working notes` on a file with a `## Open questions` section and no `## Working notes` section
- **THEN** the file has the section after `## Decisions` and before `## Open questions`

#### Scenario: Delete the section
- **WHEN** a call sets `section` `Working notes` with an empty `content`
- **THEN** the section is gone

#### Scenario: Bad note line
- **WHEN** a body line has no known tag
- **THEN** the call returns DomainError with rule P13 and writes nothing

### Requirement: Planned status and the Plan line
The `preplan_write` action SHALL accept `topicStatus` `planned` with the `planFile` input. It SHALL write `**Plan:** <planFile>` right after the Status line, and SHALL replace the first Plan line in the first 4096 bytes. A later write that omits `planFile` SHALL keep the Plan line. The `ready for plan` result SHALL NOT list a `planned` file in `readyTopicFiles`. `preplan_check` SHALL treat the Plan line as a head line.

#### Scenario: Planned write
- **WHEN** a call sets `topicStatus` `planned` and `planFile` `/Users/me/.claude/plans/2026-12-20-login.md`
- **THEN** the file has `**Status:** planned` and the next line `**Plan:** /Users/me/.claude/plans/2026-12-20-login.md`

#### Scenario: Later status write
- **WHEN** a file has a Plan line and a call sets `topicStatus` `in progress`
- **THEN** the Plan line stays

#### Scenario: Ready list skips a planned file
- **WHEN** a call sets `topicStatus` `ready for plan` and another topic file has the status `planned`
- **THEN** `readyTopicFiles` does not list the planned file

### Requirement: planFile input checks
With `topicStatus` `planned`, the `planFile` input SHALL be required: an absolute path of at most 4096 bytes with no control character and no U+2028 or U+2029, after the white space around it is trimmed. `planFile` with another status, with `section` or with another action SHALL return DomainError and write nothing. An error SHALL give a byte count or a position, never the value. The action SHALL store the path as text and SHALL NOT open it.

#### Scenario: Planned with no planFile
- **WHEN** a call sets `topicStatus` `planned` and no `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: Path too long
- **WHEN** `planFile` has 4097 bytes
- **THEN** the error says `planFile has 4097 bytes. The limit is 4096 bytes.` and holds no part of the path

#### Scenario: planFile with another action
- **WHEN** a `preplan_check` call sets `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: White space around the path
- **WHEN** `planFile` is `/Users/me/.claude/plans/2026-12-20-login.md` with spaces before it and a tab after it
- **THEN** the file has the Plan line `**Plan:** /Users/me/.claude/plans/2026-12-20-login.md`

#### Scenario: Line separator in the path
- **WHEN** `planFile` holds U+2028 or U+2029
- **THEN** the call returns DomainError with the byte position and writes nothing

#### Scenario: Path not opened
- **WHEN** `planFile` names a path in a folder that does not exist
- **THEN** the write passes and no file or folder appears at that path
