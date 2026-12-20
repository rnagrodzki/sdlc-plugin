# Pipeline State File Format

`ship` persists pipeline progress through the `ship_state` MCP tool (`internal/tools/ship_state.go`), a single tool with a many-valued `action` parameter (the enum on `ShipStateIn.Action` is the authoritative list). This document describes the on-disk JSON shape that tool reads and writes, so pipeline prose can be verified against the real contract instead of assumed from the JS source this skill was ported from.

Every `ship_state` call takes `{action, step?, detail?, sessionId?}`. Action-specific parameters (`result`, `reason`, `error`, `text`, `severity`, `file`, `title`, `line`, `from`, `to`, `force`, `ttlDays`, `branch`, `outcome`, ...) always travel inside `detail` as a nested object — never as top-level fields alongside `action`.

---

## File Location

```
.sdlc-v2/runs/ship-<branch-slug>-<timestamp>.json
```

Managed by the shared `internal/state` package (the same one `execute_state`, `plan_state`, and `commit`'s state helpers use). The skill never constructs or parses this filename itself — every action that reads ship state resolves the file by current branch or by an explicit `detail.branch`; only `begin-step`, `complete-step`, `next`, and `todos` also honor `detail.stateFile`, which reads that file directly and returns the parsed state rendered as Markdown (see `docs/internal/mcp-output-contract.md`), never a raw file to parse.

---

## Top-Level Schema

```json
{
  "version": 1,
  "startedAt": "2026-03-27T14:30:00Z",
  "branch": "feat/ship",
  "worktree": "/Users/you/repo",
  "sessionId": "abc123",
  "t3ThreadId": "7da2a17d-7244-4ecf-a30c-7e5e50d609a1",
  "flags": { ... },
  "steps": [ ... ],
  "decisions": [ ... ],
  "deferredFindings": [ ... ],
  "instructions": [ ... ],
  "issues": [ ... ],
  "lastFailedStep": null,
  "historyFailureRecorded": true,
  "commitBaseHead": "3f2a9c1e...",
  "openspecBaseHead": "8b41d07a...",
  "sideEffects": { ... },
  "healing": { ... },
  "linkedPlan": { "planFile": "...", "startedAt": "...", "completedAt": "..." },
  "planExploreSummary": [ ... ],
  "planReviewRounds": [ ... ],
  "pipelineStatus": "completed",
  "pipelineCompletedAt": "2026-03-27T15:10:00Z"
}
```

| Field | Type | Description |
|---|---|---|
| `version` | number | Always `1`. |
| `startedAt` | string | ISO 8601 UTC timestamp, set at pipeline init. |
| `branch` | string | Git branch name at pipeline start. |
| `worktree` | string | Absolute path of the working directory at init. |
| `sessionId` | string | The `sessionId` passed to init. For ship and execute runs, only init stamps it: no later action changes it. The ship skill passes no `sessionId`. |
| `t3ThreadId` | string \| absent | The T3 Code thread of the MCP server process that created the run: the value of `T3CODE_THREAD_ID` when it is 1 to 128 characters of `A-Z a-z 0-9 . _ -` (pattern `^[A-Za-z0-9._-]{1,128}$`), read by `state.Init` when the run is created. Any other value is ignored. Only init writes it; no later action changes it. Absent outside T3 Code (the example shows a run in a T3 Code thread). |
| `flags` | object | The resolved pipeline configuration `ship_prepare` merged — see below. |
| `steps` | array | One entry per configured step, plus a seeded `received-review` entry when `review` is configured. See "The `steps[]` scaffold" below — this is config-driven, not a fixed list. |
| `decisions` | array | Appended by `ship_state{action:"decide"}` and by `ship_state{action:"commit-check"}`. See "`decisions` Array" below. |
| `deferredFindings` | array | Appended by `ship_state{action:"defer"}`. `healing_record` kind `fixed` with `detail.deferredId` sets `fixedInRun:true` on the matching entries. |
| `instructions` | array | One record for each configured instruction of the run, seeded `pending` by `ship_prepare`. Absent on a state file from an older version. See "instructions" below. |
| `issues` | array | Structured issue accumulator, appended by `ship_state{action:"fail"}`. See "Issues and `lastFailedStep`" below. |
| `lastFailedStep` | string \| null | Name of the most recent step passed to `fail`. |
| `historyFailureRecorded` | boolean | Absent until the first `fail` of the run. The first `ship_state{action:"fail"}` of a run sets it to `true` before it appends the failure row to `runs.jsonl`. `true` does not prove the row exists: a failed append leaves the flag set. It stops a second `fail` row for the same run. It does not stop Step 10c's `history_record` row, so a run that fails, resumes, and completes has two rows: the `failure` row and the final row. See "Issues and `lastFailedStep`" below. |
| `commitBaseHead` | string | Absent until the first `ship_state{action:"commit-check"}` of the run. That call stores the HEAD sha of the active worktree. Later `commit-check` calls do not change it. With a clean tree, HEAD equal to `commitBaseHead` means nothing to commit; HEAD not equal to it means the commit landed. See "The `commit-check` Action" below. |
| `openspecBaseHead` | string | Absent when no OpenSpec change is named, on a dry run, and when `git rev-parse HEAD` fails in `ship_prepare` (a warning then says so). Otherwise `ship_prepare` stores the HEAD sha of the active worktree once, at the run start. A resume does not call `ship_prepare` again, so the value stays. For outcome `invalid`, `ship_state{action:"openspec-check"}` returns `overlaps`: each spec of the named change that an archive folder added since this commit edited, one `{spec, change}` entry per spec and archive folder. Archived changes that touch no spec of the named change are not listed. An absent key, or a value that is not a full commit sha (40 or 64 lowercase hex characters), gives no overlaps and one warning; git never gets such a value. |
| `sideEffects` | object | Idempotency journal keyed by step name (`<step>#<n>` for a repeated name, which `ship_prepare` never writes — see "Repeated step names"). Written by `ship_verify_side_effect` and by `commit-check` when it finds a landed commit; consulted by `begin-step`'s `alreadyDone` flag. See below. |
| `healing` | object | Absent until the first `ship_state{action:"healing_record"}` call. Self-healing ledger (`reviewTotal`, `fixed[]`, `fixProgress[]`, `hardened[]`). See "`data.healing`" below. |
| `linkedPlan` | object | Absent until `complete-step` of `execute` ends with an outcome that is not `failure`, or legacy `complete` of `execute` runs (it has no outcome). That call reads the execute state of the branch and the plan state of its plan file, then saves `{planFile, startedAt, completedAt}` once; a later call keeps the saved object, and a value that is not an object is replaced. `planFile` is the resolved path: the execute state `planPath`, joined to the execute state worktree when it is relative, and cleaned. `startedAt` is the plan state `planIntegrity.skillInvoked`. `completedAt` is `planIntegrity.done` (the handoff) and is absent when the plan run has no valid done mark. Nothing is saved, and no warning is returned, when the branch has no execute state, the execute state has no `planPath`, or no plan state matches. Nothing is saved, and the call returns a `warnings` entry, when the read of the execute state or of the plan states fails, or when the plan run has no valid start time (the entry names the cause). A done mark that is present but not RFC 3339 saves the object without `completedAt` and returns a `warnings` entry. The step still completes in every case. The response carries `linkedPlan`: the object that the state holds after the call, or no field when nothing is linked. The key survives `cleanup-pipeline` and the garbage collection of the plan state. |
| `planExploreSummary` | array | Absent until `cleanup-pipeline` saves the summary copy, which it does before it deletes the linked plan run. If the delete then fails (`planRun.reason` `remove failed: ...`), the key stays set and the plan run stays on disk. One `{name, status, total, top[]}` entry for each plan explorer; `status` is `running`, `done`, or `unreadable`; `top` holds at most 5 `{summary, ref}` findings. `[]` when the plan run had no explorer files. See "Lifecycle: Cleanup." |
| `planReviewRounds` | array | Absent until `cleanup-pipeline` copies the plan state `reviewRounds` before it deletes the linked plan run. The copy goes into the same ship state write as `planExploreSummary`. If the delete then fails (`planRun.reason` `remove failed: ...`), the key stays set and the plan run stays on disk. Absent when the plan run had no rounds. A later call on a plan run with no rounds keeps a stored list as it is. Same row shape as the plan state: `{round, mergedStatus, found, fixed, lenses[{name, verdict}], findings?[{id, fixed}]}`. See "Lifecycle: Cleanup." |
| `pipelineStatus` | string | Absent until the pipeline is stamped terminal. Set to `"completed"` by `cleanup`/`cleanup-pipeline` — see "Lifecycle: Cleanup." |
| `pipelineCompletedAt` | string | Paired timestamp, set alongside `pipelineStatus`. |

There is no `nextPendingStep` field written into the file. The closest equivalent is `ship_state{action:"next"}`, a live query (see "The `next` action" below) — not a stored field.

---

## `flags` Object

`ship_prepare` writes its own resolved `merged` flags object here verbatim when it initializes the run — the same values reported in its own output (`auto`, `steps` — the full resolved canonical step-name list, `bump`, `draft`, `reviewThreshold`, `rebase`, `dryRun`, and the rest of the merged config). `dryRun` is `true` for a `--dry-run` run. The state write of a later run on the branch always deletes a dry-run state file, also a completed one. It is an opaque map as far as `ship_state` itself is concerned, not a validated struct; there is no fixed field list enforced by the tool. `flags.steps` is what actually drives the `steps[]` scaffold below — the two must always agree, since both come from the same `ship_prepare` call.

---

## The `steps[]` Scaffold

`ship_prepare` — the real, sole entry point this skill uses to start a run — seeds `steps[]` from `shipmeta.InitialShipStepsFromConfig(stepsList)`, where `stepsList` is the same resolved step list written to `flags.steps`. **This is config-driven: one entry per configured step name, plus one seeded `received-review` entry when `review` is configured.** `ship_prepare` inserts that entry (`shipSeedReceivedReview`) right after `review`. It has `kind:"tracked"` and a `condition` key. With no `review` in `stepsList`, nothing is seeded. A pipeline configured with 6 steps that include `review` seeds 7 entries; 6 steps without `review` seed 6.

```json
[
  { "name": "execute",           "status": "pending", "kind": "tracked" },
  { "name": "commit",            "status": "pending", "kind": "tracked" },
  { "name": "review",            "status": "pending", "kind": "tracked" },
  { "name": "received-review",   "status": "pending", "kind": "tracked", "condition": "if review findings at or above the threshold" },
  { "name": "archive-openspec",  "status": "pending", "kind": "inline"  },
  { "name": "pr",                "status": "pending", "kind": "tracked" }
]
```

(This example reflects `steps: ["execute","commit","review","archive-openspec","pr"]`, with the seeded `received-review` entry after `review`; substitute the project's actual configured list.)

Every entry carries a `kind`: `"tracked"` for the four configurable step names with a purpose-built dispatch shape in this skill (`execute`, `commit`, `review`, `pr`) and for the seeded `received-review` entry, `"inline"` for everything else that can appear in `ship.steps` (`verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `verify-pipeline`, `await-remote-review`). **`kind` only signals which dispatch style the skill's own prose uses for that step — Agent-dispatched sub-skill for `tracked`, done in this skill's own prose for `inline` — it does NOT mean "no `steps[]` entry" or "no lifecycle."** Both kinds get a real entry and both require the same `begin-step` → `complete-step`/`skip`/`fail` lifecycle calls. An entry with no `condition` key that is left `pending` sits there forever and blocks `next` and the cleanup contract check (see below). An entry with a `condition` key (the seeded `received-review` entry) is exempt: left `pending`, it blocks neither.

> **Known divergence:** the schema's own doc comment for `kind` describes `"inline"` as "recorded via the generic decide action" — this reads as if `decide` replaces the lifecycle calls for inline steps. It does not. `decide` only appends a free-text note to `decisions[]`; it never looks up or mutates a `steps[]` entry (confirmed by reading `shipStateDecide`'s full body — it has no step-lookup at all). An inline step still needs `begin-step`/`complete-step` (or `skip`/`fail`) exactly like a tracked step. Treat the schema comment's phrasing as legacy/misleading, not as the operative contract; this document and `reference.md` describe the actual behavior.

### received-review and commit-fixes

`received-review` and `commit-fixes` are **never** members of `ship.steps` / `flags.steps` — they are conditional sub-steps triggered by review findings at or above `flags.reviewThreshold` (per finding, not by the review's overall Verdict line), not pipeline-composition choices (see `shipmeta.CanonicalSteps`, which excludes both). Because `InitialShipStepsFromConfig` only creates an entry for names present in `stepsList`, it creates neither. `received-review` gets the seeded entry above when `review` is configured. Under a `ship_prepare`-driven run, `commit-fixes` **never gets a `steps[]` entry** (only the legacy raw-`init` scaffold below has one). `begin-step`, `complete-step`, `start`, `complete`, `skip`, and `fail` all look a step up by name (`shipFindStepEntry` — see "Repeated step names" below). The lifecycle actions return a `DataError` ("step %q not found in state") for `commit-fixes`. Track its outcome with `ship_state{action:"decide", step:"commit-fixes", detail:{text:"..."}}` instead — `decide` never validates against `steps[]`, so it always succeeds.

### A legacy raw scaffold still exists, but this skill never uses it

The raw `ship_state{action:"init"}` action (distinct from `ship_prepare`, which this skill always calls instead) still seeds the **old fixed 6-entry scaffold** (`shipmeta.InitialShipSteps()`) for backward byte-compatibility with pre-existing callers/tests:

```json
[
  { "name": "execute",          "status": "pending" },
  { "name": "commit",           "status": "pending" },
  { "name": "review",           "status": "pending" },
  { "name": "received-review",  "status": "pending", "condition": "if critical/high findings" },
  { "name": "commit-fixes",     "status": "pending", "condition": "if received-review made changes" },
  { "name": "pr",               "status": "pending" }
]
```

This scaffold's entries carry no `kind` field at all (omitted). It gives both `received-review` and `commit-fixes` a `condition` key, which lets them rest at `pending` without blocking R-b1 below; `ship_prepare` sets a `condition` key on its seeded `received-review` entry only. The `"if critical/high findings"` string is a stale label kept byte-for-byte from `shipmeta.InitialShipSteps()`; it is not the trigger rule. The two writers store different texts (`ship_prepare` stores `"if review findings at or above the threshold"`). The text is a display label only: the code checks only that the key is present. Ship routes each finding on its own severity against `flags.reviewThreshold` (default `"info"`, so every finding). **This skill never calls raw `init` — it always starts a run via `ship_prepare`.** Do not describe this fixed scaffold as what a real run looks like; it is documented here only so a reader who encounters an old state file (or a test fixture) is not confused by the difference.

### Step Fields

| Field | Type | Present when | Description |
|---|---|---|---|
| `name` | string | always | One of the configurable step names in `shipmeta.CanonicalSteps` (`harden` included), or `received-review` (seeded after `review`), or — on the legacy raw-`init` scaffold only — `commit-fixes`. |
| `status` | string | always | See Status Values below. |
| `kind` | string | `ship_prepare`-driven runs only | `"tracked"` or `"inline"` — dispatch-style hint, not a lifecycle exemption (see above). |
| `startedAt` | string | status is `in_progress` | Set by `begin-step`. |
| `completedAt` | string | status is `completed` or `skipped` | Set by `complete-step` / `skip`, and by `commit-check` when it completes the `commit` step. |
| `result` | any | status is `completed` and `detail.result` was passed, or `commit-check` completed the `commit` step | Free-form value from `detail.result`. On a `commit` step that `commit-check` completed, the result string that `commit-check` returned. |
| `condition` | string | on the `received-review` entry that `ship_prepare` seeds after `review`, and on the legacy raw-`init` scaffold's `received-review` and `commit-fixes` entries | `InitialShipStepsFromConfig` never sets it. `shipSeedReceivedReview` sets it. The text is a display label: only the presence of the key exempts a `pending` entry from blocking. |
| `reason` | string | status is `skipped` and `detail.reason` was passed | Why the step was skipped. |
| `error` | any | status is `failed` and `detail.error` was passed | Failure detail from `detail.error`. |
| `waitingUntil` | string | `wait` was called on the `in_progress` step | RFC 3339 time, UTC: now plus `detail.seconds`. The Stop hook does not count turn ends of the step before this time. `begin-step` and `complete-step` remove it. |

### Status Values

| Status | Meaning |
|---|---|
| `pending` | Not started. Blocks progress unless the step also carries a `condition` key (R-b1). |
| `in_progress` | Currently executing; always blocks progress. |
| `completed` | Finished successfully; never blocks. |
| `skipped` | Intentionally bypassed; never blocks. |
| `failed` | Terminated with an error; always blocks progress (and never trips the cleanup contract check — see below). |

**R-b1 proceed-gate** (`shipStepBlocksProceed`): a `pending` step blocks unless it has a `condition` key present. The seeded `received-review` entry carries `condition`. A `pending` received-review entry therefore never blocks a later step. Every other entry must reach `completed` or `skipped` before `next`/`begin-step`'s prior-step check will move past it. A `failed` entry blocks until the operator resumes the step and completes it, or skips it. (On the legacy fixed scaffold, the `received-review` and `commit-fixes` entries both carry `condition`; this skill never produces that scaffold.)

### Repeated step names

The step lookup supports a name that occurs more than once in `steps[]`. `ship_prepare` never writes such a state: `[ship.steps]` table keys are unique, and a duplicate `--steps` name is an error. Only a hand-built state file can repeat a name. `begin-step`, `complete-step`, `start`, `complete`, `skip` and `fail` take only a name, and `commit-check` uses the fixed name `commit`, so the lookup (`shipFindStepIndex`) selects one entry:

| Entries with the name | Selected entry |
|---|---|
| at least one is not `completed` or `skipped` | the first such entry |
| all are `completed` or `skipped` | the first entry with the name |

The proceed-gate keeps an earlier entry from being passed while it is `pending`, `in_progress` or `failed`, so the selected entry is the one the pipeline is at. The step position in each summary (`(3 of 9)`) is the position of the selected entry.

---

## The `next` Action

`ship_state{action:"next"}` renders `step` and `automation` as bullet fields: it walks `steps[]` **in the order the entries were scaffolded** (the fixed pipeline order of the version that started the run: an older version stored `learnings-commit` last, and the resume keeps that order), setting `step` to the name of the first entry where R-b1 says progress is blocked. `step` is declared `omitempty` (`ShipNextOut` in `internal/tools/ship_state.go`), so once every entry is terminal it drops out of the rendered output entirely and only `automation` still renders. An `omitempty` field with an empty value is omitted, never shown as `(none)` — see rule 14 in `docs/internal/mcp-output-contract.md`. `automation` resolves via the project's `automation.mode`/`automation.steps` config (see `config-format.md`), defaulting to `"confirm"` on any config-read failure.

Because `steps[]` is now config-driven (see above), `next` walks **every** configured step in order — `verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `verify-pipeline`, and `await-remote-review` are all visible to it when configured, not skipped. `commit-fixes` is never in `steps[]`, so `next` never names it. `next` names the seeded `received-review` entry only when it is `in_progress` or `failed`: a `pending` entry with its `condition` does not block. This skill's own prose dispatches both conditional sub-steps directly (based on each finding's severity, not the review verdict), not something to wait on `next` for. A `next` result with no `step` bullet (only `automation`) means every *configured* step is terminal; it does not by itself distinguish "pipeline actually done" from "conditional review-fix loop still pending a verdict" — that judgment stays with the skill's own review-verdict handling.

---

## `ship_state{action:"todos"}`

Renders one `todos[N]` section per entry — each with `content`, `activeForm`, and `status` bullets — built from `flags.steps` (plus an always-appended synthetic `"cleanup"` entry) joined with whatever status each name has in `steps[]`. Since every configured name now gets a real `steps[]` entry (see above), a configured inline step (`verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `verify-pipeline`, `await-remote-review`) renders its **real, current** status here — not a permanent `"pending"`. `received-review` and `commit-fixes` are not in `flags.steps`, so `todos` has no row for either, even when `review` is configured and `received-review` has a seeded `steps[]` entry. Use `todos` for the task-tray checklist; do not use it to gate pipeline logic for `received-review`/`commit-fixes` — check the `received-review` entry in `steps[]` and `decisions[]` instead.

---

## The `commit-check` Action

`ship_state{action:"commit-check", detail:{branch?}}` decides the commit step from the working tree. It reads only `detail.branch`; it does not honor `detail.stateFile`. The `commit` step must be `in_progress`. A `commit` step in any other status gives a `DomainError` with the suggestion "Call begin-step for commit first, then call commit-check again." A pipeline with no `commit` step gives a `DataError`. A `commitBaseHead` key that holds a value other than a string also gives a `DataError`; an empty string counts as absent. In these cases the call runs none of the three git commands below (`add`, `diff --cached`, `rev-parse`). When `detail.branch` is omitted, the call first runs `git branch --show-current` in the active worktree to find the branch; when that fails, it returns a `DomainError`.

Git runs in the active worktree. The ship state lives in the main root. The call runs these steps in order:

1. `git add -A -- ':!.sdlc-v2/'` stages every change except the data directory, untracked files that are not gitignored included.
2. `git diff --cached --name-only` counts the staged paths (`stagedCount`).
3. `git rev-parse HEAD` reads HEAD. When `commitBaseHead` is absent, the call stores HEAD there. A later call keeps the stored value.
4. Clean tree only: after the state write, a best-effort push of the branch (see below).

A failed git command returns an `InfraError` with the suggestion "Check the repository state with git status, then call commit-check again." The outcome then depends on the tree and on HEAD:

| Tree | HEAD | Effect | `result` |
|---|---|---|---|
| dirty (`stagedCount` > 0) | any | No step change. Writes the state only to store a new `commitBaseHead`. | `""` |
| clean | equal to `commitBaseHead` | Appends one `decisions[]` entry (`step:"commit"`, `decision` = `result`) and completes the `commit` step with `result`. | `nothing to commit: execute committed N wave commit(s)` when N > 0, else `nothing to commit: the working tree is clean` |
| clean | not equal to `commitBaseHead` | Writes the `commit` key of `sideEffects` (`kind:"sha"`, `ref` = the full HEAD sha) and completes the `commit` step with `result`. | `committed <first 7 characters of HEAD>` |

N (`waveCommits`) counts the `waves[]` entries with a non-empty `committedSha` in this branch's execute state. The call reads the execute state only on the clean, HEAD equal to `commitBaseHead` route. On every other route, `waveCommits` is 0. On that route, no execute state gives 0. An unreadable execute state also gives 0, and the response names the cause in `warnings`. All state changes of one call go to disk in one write. When that write fails, the call returns an `InfraError`, and the state file keeps its earlier content. The changes that `git add` staged stay staged.

On both clean routes, after the state write, the call pushes the current branch to `origin` (best effort). It skips the push on the default branch and when no `origin` remote exists. A skip or a push failure adds one entry to `warnings` and never changes `stepCompleted`. The dirty route does not push. So on the clean route with HEAD not equal to `commitBaseHead`, `warnings` can hold a push warning.

The response carries `clean`, `stagedCount`, `waveCommits`, `stepCompleted`, `result`, `warnings`, and `next`. When `stepCompleted` is `true`, it also carries the `todos` and `display` of the completed step, the same as `complete-step`. `next` is one of:

| Outcome | `next` |
|---|---|
| dirty | `Changes are staged. Dispatch the commit agent, then 7c2, then complete-step.` |
| clean, nothing to commit | `Commit step completed. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step.` |
| clean, commit landed | `Commit step completed from the landed commit. Skip 7c2 and 7d. Run the 7g instruction loop for key commit, then go to the next step.` |

---

## `decisions` Array

Appended by `ship_state{action:"decide", step, detail:{text}}`, and by `commit-check` when the commit step has nothing to commit (`decision` is then the commit step `result`). Never overwritten, and never validated against `steps[]` — `step` can be any name, tracked or inline, configured or not (it's most useful for `commit-fixes`, which has no other way to record an outcome under a `ship_prepare`-driven run, but nothing stops calling it for a step with an entry too, e.g. to leave a supplementary note, or to record the outcome of the `received-review` dispatch inside `await-remote-review` after step 8 completed the `received-review` entry).

`decide` requires `detail.text`: plain text, 1 to 2000 characters. A blank, absent or longer `detail.text` gives a `DomainError`, and nothing is written.

```json
{ "step": "archive-openspec", "decision": "user declined archive", "at": "2026-03-27T14:50:00Z" }
```

| Field | Type | Description |
|---|---|---|
| `step` | string | The `step` value passed to `decide`; `"commit"` for a `commit-check` entry. |
| `decision` | string | The `detail.text` value passed to `decide`; the commit step `result` for a `commit-check` entry. |
| `at` | string | ISO 8601 UTC timestamp of the call, written by both `decide` and `commit-check`. |

---

## `deferredFindings` Array

Appended by `ship_state{action:"defer", detail:{severity, file, title, line?, reason?, description?, source?}}`. Each entry stores `{severity, file, line, title, reason, description}`, plus `deferredId` or `itemHeld`, and, after a fix-pass fix, `fixedInRun` (see the field table below). `severity`, `file`, and `title` are required by the tool (a `DomainError` otherwise); `line` is passed through as-is (including `null`). `reason` is optional: one of `below-threshold`, `needs-direction`, `disagree`, `wont-fix` (any other value is a `DomainError` that names the accepted set). An omitted `reason` records `below-threshold`. `description` is optional and defaults to `title`; it is stored on the run-scoped entry as well as in the item file (entries written before this field existed have none). `source` is optional and defaults to `review-below-threshold`; `/received-review` passes `source: "received-review"` to name itself as the item's origin. When the branch has no ship state file, the call skips this run-scoped record and does the item write only. The item write goes to the item directory of the active worktree (`<ACTIVE_ROOT>/.sdlc-v2/items/`), which `/sdlc:deferred` reads. It has three results: a new item file, a repeat file of an open item (a `needs-direction` finding on a file that has an open `needs-direction` item), or no new file because an open item holds the text already. In each result, `deferredId` is the id of the root item of the group. One exception: when the `pr` step is `completed` and the worktree has no change outside the data directory, the call adds no item file, because no later commit would hold it. The entry then has `itemHeld: true` and no `deferredId`, and the run report names the finding.

After a good item write, `defer` also sets the matching `data.healing.fixProgress` record to `deferred` and copies `deferredId` onto it (see `fixProgress` in "`data.healing`" below). When `defer` holds the item (`itemHeld: true`), it sets the record to `deferred` with no `deferredId`. When the item write fails, `defer` does not change the record. A damaged `data.healing` does not fail `defer`: no record changes, and the summary and `next` carry a warning.

```json
{ "severity": "medium", "file": "src/auth.ts", "line": 42, "title": "Extract token validation", "reason": "below-threshold", "description": "Extract token validation", "deferredId": "20260327T145500Z-3f9a1c" }
```

| Field | Type | Description |
|---|---|---|
| `severity` | string | Required. `critical`, `high`, `medium`, `low` or `info`, stored lowercase. |
| `file` | string | Required. |
| `line` | integer \| null | `detail.line` as passed, `null` included. |
| `title` | string | Required. |
| `reason` | string | `below-threshold`, `needs-direction`, `disagree` or `wont-fix`. `below-threshold` when omitted. Absent on an entry written before this field existed. |
| `description` | string | `detail.description`, or `title` when omitted. Absent on an entry written before this field existed. |
| `deferredId` | string | Id of the root item of the group that holds the finding's text. Absent when `defer` could not write the item file, when `itemHeld` is `true`, and on an entry written before this field existed. |
| `itemHeld` | boolean | `true` when `defer` wrote no item file on purpose: the `pr` step was `completed` and the worktree had no change outside the data directory. Absent otherwise. |
| `fixedInRun` | boolean | Absent after `defer`. Set to `true` by `healing_record` kind `fixed` with the same `detail.deferredId` (see `data.healing` below). The entry stays in the list. |

The top-level `deferredFindings` array of the `read` response holds every entry, `fixedInRun:true` entries included. `reportData.deferredFindings` and `reportData.reviewLedger` skip an entry with `fixedInRun:true`: the fix is counted once, under `data.healing.fixed`.

Ship's review routing defers each finding below `flags.reviewThreshold` this way, with `reason: "below-threshold"`. `received-review` defers the findings it does not fix (`needs-direction`, `disagree`, `wont-fix`) at any severity.

---

## instructions

`ship_prepare` writes `instructions` once, when it starts the run (`instrSeed` in `internal/tools/instruction_records.go`). The array holds one record for each instruction of the `[instructions]` config section that belongs to the run: the keys of the resolved steps, `received-review` and `commit-fixes` when `review` is a step, and `ship`. It is `[]` when the config has no such instruction. `source` is `team`, `project local` or `user`.

| Field | Values |
|---|---|
| key, number, source, text | from config |
| normalQuestions, criticalQuestions, onQuestionNotAllowed | from config |
| status | pending, running, done, failed, not run |
| outcome | result line, error, question not allowed, decided, step failed or stopped, step skipped, step did not run, result not recorded, not run again |
| startedAt, endedAt | RFC 3339 or "" |

A record moves in one direction: `pending`, then `running`, then `done`, `failed` or `not run`. A closed record does not change again. A record with a missing or wrong-type field, or a status outside this set, makes the list damaged: `instructions-next` and `instruction-record` return the DataError `run state key instructions: record <i> field <f> is <found>, want <expected>`.

`ship_prepare` seeds the records. The sweeps below close open records. The two actions in this table run the list. Both take `detail.key`, an instruction key.

| Action | What it does |
|---|---|
| `instructions-next` | Marks each `running` record of the key `failed` with the outcome `result not recorded, not run again`. Starts the first `pending` record of the key and returns it with `remaining`, `runMode` (`--auto`, or `interactive` when `flags.auto` is `false`) and `failedRunning` (the numbers of the records it marked `failed`). Returns no instruction when the key has no `pending` record. |
| `instruction-record` | Closes one `running` record with `detail.instructionNumber`, `detail.instructionStatus` (`done`, `failed` or `not run`) and `detail.instructionOutcome` (at most 1000 characters; required for `failed` and `not run`). With `detail.instructionAll:true` and the status `not run`, it closes every open record of the key: a `pending` record becomes `not run` with the given outcome, and a `running` record becomes `failed` with the outcome `result not recorded, not run again`. Returns `key` and `closed` (`number`, `status`, `outcome` and `endedAt` of each record it closed). |

The sweeps of `fail`, `skip` and `cleanup-pipeline` close open records in the same write as their own change. A `pending` record becomes `not run`. A `running` record becomes `failed` with the outcome `result not recorded, not run again`. A damaged list closes no record: the action adds one warning that starts with `Instruction records not closed:` and still completes.

| Action | Records it sweeps | Outcome of a `pending` record |
|---|---|---|
| `fail` | every open record of the run | `step failed or stopped` |
| `skip` | the open records of the skipped step | `step skipped` |
| `cleanup-pipeline` | every open record of the run | `step did not run` |

| Reader | Treats a record as |
|---|---|
| ship_state instructions-next, instruction-record | the live list |
| ship_state fail, skip, cleanup-pipeline | open records to sweep |
| ship_state read, report | counted in the summary |
| in-flight check | an open record keeps the run in flight |
| execute_state instructions-next, instruction-record | the live list (standalone execute) |
| ship skill 7g, item 8, 9-pre, item 10, resume | the live list and the summary |
| dashboard collector | rows under steps and the end group |

`read` returns the summary as `reportData.instructionSummary` (`{total, done, failed, notRun, lines}`). `lines` holds one line for each `failed`, `not run` or `decided:` record. A damaged `instructions` value gives a zero summary and one warning.

The in-flight check (`shipRunInFlight`) reports a started run as in flight when a step blocks proceed, a record is `pending` or `running`, or the `instructions` list is damaged. A `pipelineStatus` of `completed` is never in flight.

Older form: a state file with no instructions key (a run from an older version) is an empty list for each reader.

---

## Issues and `lastFailedStep`

`ship_state{action:"fail", step, detail:{error?}}` — `detail.error` is the only detail field `fail` reads (plus `detail.branch` and `detail.detail`); `reason`, `severity`, and `category` are ignored. Besides setting the target step's `status:"failed"` — also sets `st.Data["lastFailedStep"]` to the failed step's name and appends a structured entry to `issues[]`:

```json
{
  "step": "review",
  "severity": "error",
  "category": "ship-fail",
  "summary": "...",
  "detail": "...",
  "timestamp": "2026-03-27T14:45:00Z"
}
```

`fail` always writes `severity:"error"`, `category:"ship-fail"`, and `summary:"Step <name> failed"`; `detail` is `detail.error` as text, empty when it was not passed. The same write also sweeps every open `instructions` record of the run (see "instructions" above): a `pending` record becomes `not run` with `step failed or stopped`, a `running` record becomes `failed` with `result not recorded, not run again`. In the shared issue shape, `wave`, `step`, `taskId`, and `detail` are optional; `severity`, `category`, `summary`, and `timestamp` are always present. This mirrors `execute-state.schema.json`'s own `issues[]` shape.

The first `fail` of a run also appends one row to `.sdlc-v2/history/runs.jsonl`, so a run that stops before cleanup still has a history row. The row has `skill:"ship"`, `outcome:"failure"`, the run's `branch`, `ts` (the time of the `fail` call), `started_at` (the state's `startedAt`), and `duration_ms` (`started_at` to `ts`; `0` when `startedAt` does not parse). When the state holds a `linkedPlan` with an RFC 3339 `startedAt`, the row also has `plan_file`, `plan_started_at`, and, when `completedAt` is RFC 3339 and not before `startedAt`, `plan_duration_ms` (`startedAt` to `completedAt`). A `linkedPlan` that is not an object or has a bad time adds a `warnings` entry that names the value; the row is still written:

```json
{"ts":"2026-10-07T12:00:00Z","skill":"ship","branch":"feat/x","outcome":"failure","duration_ms":1800000,"started_at":"2026-10-07T11:30:00Z","plan_file":"/work/tree/plans/feature.md","plan_started_at":"2026-10-07T10:20:00Z","plan_duration_ms":4800000}
```

`fail` sets `historyFailureRecorded:true` and writes the state file before it appends the row. A later `fail` in the same run sees the flag and appends nothing. Two failure points follow from this order:

| Failure | Effect |
|---|---|
| The state write fails | `fail` returns an `InfraError`. The flag is not saved and no row exists, so a retry is safe. |
| The row append fails | The flag is saved. `fail` still succeeds and the step stays `failed`. The response carries `warnings` that name `.sdlc-v2/history/runs.jsonl`. A retry adds no row. To add the row, call `ship_state{action:"history_record", detail:{skill:"ship", outcome:"failure", branch:"<branch>"}}`. This recovery row is reduced: `history_record` takes no `started_at`, `ts` is the time of the call unless you pass `detail.ts`, and `duration_ms` is `0` unless you pass `detail.duration_ms`. It gets the same plan fields as the `fail` row only when you pass `detail.branch`: `history_record` with `detail.skill` `ship` reads the ship state of that branch and copies `plan_file`, `plan_started_at`, and `plan_duration_ms` from its `linkedPlan`. With no `detail.branch` it adds none. A failed read of the ship state adds the warning "Plan fields not added to the history row: ..." and the row is still written. The response echoes the copied fields in `planFields`. With `detail.branch` it also adds `phases` and `issues` from that ship state: one `phases` entry `{name, duration_ms, wait_ms}` for each step that has a start and an end time, with `wait_ms` left out when the state has no session id or the wait log cannot be read, and `issues` `{found, fixed, left_open}` when the state holds a review ledger. A failed read of the ship state for these fields adds the warning "Run fields not added to the history row: ...", and a wait log that cannot be read adds "Ship wait time not saved: the wait log cannot be read."; the row is still written. The `fail` row has no `phases` and no `issues`. |

`complete-step`'s response also carries `issueCount` (total issues recorded so far) and `issueHighlights` (up to a handful of the most recent `"[severity] summary"` strings) — read those off the tool's response directly rather than re-deriving them from `issues[]` yourself. `complete-step` and legacy `complete` of `execute` also carry `warnings` when the plan times cannot be saved, and `linkedPlan` when a plan run is linked (see `linkedPlan` above). A warning is informational: show it to the user, and do not retry the step.

---

## `sideEffects` Object

Idempotency journal keyed by step name, recording each step's verified git/PR side effect so a resumed pipeline can skip re-doing work that already landed. A name that occurs more than once in `steps[]` (only in a hand-built state; `ship_prepare` never writes one) gets one key per entry: `commit` for the first `commit` entry, `commit#2` for the second, and so on:

```json
{
  "pr": { "kind": "pr", "ref": "#42", "verifiedAt": "2026-03-27T15:00:00Z" }
}
```

`kind` is one of `"pr"` or `"sha"` — there is no `"release-intent"` kind. `ship_verify_side_effect({step:"commit"})` writes the key of the `commit` entry that the step lookup selects (see "Repeated step names"), which is the one in progress when the call follows `begin-step`. Written by `ship_verify_side_effect`, and by `commit-check` when a clean tree has HEAD past `commitBaseHead`; consulted by `begin-step`'s `alreadyDone` flag (surfaced in `ShipStepNarrationOut.AlreadyDone`) so a resumed pipeline doesn't, say, re-dispatch the pr step once its PR (`ref` = `"#<number>"`) is already journaled. Release-intent correctness (bump level, pre-release label, notes) has no journal entry of its own — it is enforced synchronously by `pr_apply` itself at call time, not tracked as a separate side effect here.

---

## `data.healing`

Self-healing ledger. `ship_state{action:"healing_record", step?, detail:{kind, ...}}` writes it while the run is live. One other action changes it: `ship_state{action:"defer"}` sets an existing `fixProgress` record to `deferred` (see `fixProgress` below). `defer` never creates `data.healing` or a record, and `ship_prepare` never seeds it, so the key is absent until the first `healing_record` call.

```json
{
  "reviewTotal": { "total": 14, "dimensions": 6, "recordedAt": "2026-03-27T14:50:00Z" },
  "fixed": [
    { "origin": "local-review", "severity": "high", "file": "src/auth.ts", "line": 42, "title": "Extract token validation", "recordedAt": "2026-03-27T15:00:00Z" },
    { "origin": "local-review", "severity": "low", "file": "src/auth.ts", "line": 7, "title": "Rename tmp", "deferredId": "review-deferred-2026-03-27T14:55:00Z-2", "recordedAt": "2026-03-27T15:10:00Z" }
  ],
  "fixProgress": [
    { "origin": "pr-comment", "severity": "medium", "file": "internal/api/errors.go", "line": 17,
      "title": "Error message leaks the user id", "status": "failed",
      "firstAt": "2026-10-10T10:00:00Z", "updatedAt": "2026-10-10T10:04:51Z" },
    { "origin": "local-review", "severity": "medium", "file": "src/auth.ts", "line": 90,
      "title": "Two token caches", "status": "deferred", "deferredId": "review-deferred-2026-10-10T10:06:00Z-3",
      "firstAt": "2026-10-10T10:00:00Z", "updatedAt": "2026-10-10T10:06:00Z" }
  ],
  "hardened": [
    { "phase": "done", "trigger": "cluster:src/auth.ts", "classification": "plugin-defect", "applied": [{ "surface": "review-dimensions", "action": "strengthen", "targetFile": ".sdlc-v2/review-dimensions/auth-checks.md", "rationale": "Two reviews found the same gap.", "patch": "- [ ] Check token expiry" }], "skipped": 0, "held": [], "recordedAt": "2026-03-27T15:05:00Z" }
  ]
}
```

| Field | Type | Description |
|---|---|---|
| `reviewTotal` | object | `{total, dimensions, recordedAt}` — the review step's own finding and dimension count. `kind:"review-total"` (`detail.total`, `detail.dimensions`). A later `review-total` record replaces it; there is only ever one. |
| `fixed` | array | One entry per fixed-and-verified finding: `{origin, severity, file, line, title, deferredId, recordedAt}`. `kind:"fixed"` (`detail.origin`, `detail.severity`, `detail.file`, `detail.line`, `detail.title`, `detail.deferredId`). `detail.deferredId` is optional: an absent, `null` or blank value means no id. When set, the call first deletes the item files of that id in the item directory of the active worktree, then sets `fixedInRun:true` on each matching `deferredFindings` entry. An item with no file counts as already resolved, and the flag is still set. A `detail.deferredId` that is not a string is a `DomainError`, also with no live run. An id that is not in the run's `deferredFindings` is a `DomainError`: the call writes no `fixed` record and deletes no file. A `deferredFindings` value that is not a list is a `DataError`. A failed delete does not fail the call: the fix is recorded, and `warnings` names the cause. With no live run, the call records nothing and the item stays open: resolve it with `deferred_resolve` after the fix is verified. A failed state write after the delete is an `InfraError`: the retry finds no item file and sets the flag. `origin` is `"local-review"` or `"pr-comment"`. `detail.line` is optional and must be an integer >= 1. Deduplicated on `(origin, file, line, title)` — a repeat record with the same key is not appended twice. A repeat with `detail.deferredId` still resolves the item and sets `fixedInRun:true`. `kind:"fixed"` also sets the matching `fixProgress` record to `fixed` (see `fixProgress`), also on a repeat. When the call changes the status of a record, the response carries `fixRow` `{status, prior, updatedAt}` and `next` names the prior status. The response `record` is always the stored `fixed` entry. A `fixProgress` value that is not a list does not fail the call: the `fixed` record is written, no `fixProgress` record changes, and `summary`, `next` and `warnings` carry a warning that names the state file. |
| `fixProgress` | array | One record for each finding that received-review Step 11 takes: `{origin, severity, file, line, title, status, firstAt, updatedAt, deferredId?}`. `deferredId` is optional: only `ship_state{action:"defer"}` sets it. Three calls write this list. (1) `healing_record` `kind:"fix-progress"` creates and updates records. It takes the same finding fields as `kind:"fixed"` (`detail.origin` is `"local-review"` or `"pr-comment"`; `detail.severity` is `critical`, `high`, `medium`, `low` or `info`, stored lowercase; `detail.file` and `detail.title` are non-empty; `detail.line` is optional, an integer >= 1, stored as `null` when absent) plus `detail.status`: `queued`, `fixing`, `fixed`, `failed` or `deferred`. Upserted on the key `(origin, file, line, title)`. A repeat of the stored status changes nothing, a new `severity` included. A stored final status (`fixed`, `failed`, `deferred`) is kept when the incoming status is `queued` or `fixing`, and a `deferred` write keeps a stored `failed` (narration `kept <status>`). Any other status change replaces the whole record, `severity` included, and keeps `firstAt` and `deferredId`. `firstAt` is the time of the first write. `updatedAt` is the time of the last status change. At most 200 records for each run; no setting changes the cap. Past the cap, a new key is rejected with a `DomainError`, and a stored key still updates. `fix-progress` writes only `fixProgress`: it never writes `fixed`, and `reportData.reviewLedger.fixed` counts only `fixed`. (2) `healing_record` `kind:"fixed"` sets the matching record to `fixed`. (3) `ship_state{action:"defer"}` sets the matching record to `deferred` and copies its `deferredId` onto it, only after a good item write or for a held item (`itemHeld: true`, no `deferredId`); a `failed` record stays `failed` and still gets the `deferredId` (see "`deferredFindings` Array"). Calls (2) and (3) do not use the upsert key. They match in this order: the exact key (`kind:"fixed"` only, because the `defer` entry has no `origin`); else the only record with the same file, line and title; else the only `queued` or `fixing` record with the same file and line. A call that matches no record creates no record and changes nothing. Both calls change only `status` and `updatedAt` (and `defer` also `deferredId`) and keep the other fields. |
| `hardened` | array | One entry per harden run: `{phase, trigger, classification, applied[], skipped, held?[], recordedAt}`. `kind:"hardened"` (`detail.phase`, `detail.trigger`, `detail.classification`, `detail.applied`, `detail.skipped`, `detail.held`). `phase` is `"started"` or `"done"`. A `"started"` record with no matching `"done"` marks an interrupted run. `healing_record` matches a stored record on `trigger` only. There are four outcomes: (1) no stored record with the `trigger`: the call appends the incoming record (narration `recorded`); (2) stored `"started"`, incoming `"done"`: the incoming record replaces the stored record in place (narration `replaced started record`); (3) stored `"started"`, incoming `"started"`: no change (narration `already recorded — no change`); (4) stored `"done"`, any incoming phase: no change (narration `already recorded — no change`). In outcome (4), a second `"done"` call with a different `applied`, `held` or `patch` is not stored, and the response `record` is the stored record. `applied[]` holds at most 100 entries. Each `applied[]` entry is `{surface, action, targetFile, rationale?, patch?, patchCut?}`, `surface` one of `plan-guardrails`, `execute-guardrails`, `review-dimensions`, `copilot-instructions`, `error-report-skill`, `skill-recommendation`. `rationale` is at most 600 runes. `patch` is at most 1536 bytes: `healing_record` cuts a longer patch on a UTF-8 boundary, sets `patchCut: true`, and names each cut entry and its received byte count in `summary`, `next` and `warnings`. No setting changes the limits. Only `healing_record` sets `patchCut`: a caller `detail.applied[].patchCut` of any value is a `DomainError`. A `rationale` or `patch` that is not a string is a `DomainError`. An empty `rationale` or `patch` stores no key. `held[]` (optional, at most 100) is `{surface, action, targetFile, reason, deferredId?}` with `reason` one of `pending-stored`, `pending-not-stored`, `not-processed`. An empty `held` list is valid. `deferredId` is required with `pending-stored` and absent with the other reasons. `healing_record` stores `deferredId` trimmed. Entries can share one `deferredId`. `healing_record` checks neither that `held` covers every item of the harden summary nor that `deferredId` names a stored deferred item. A `detail.applied` list with more than 100 entries, a `rationale` over the limit, a `detail.held` list with more than 100 entries, or a bad `held` entry is a `DomainError`: the call writes no record, so a `"started"` record stays as it is. |

`step` travels with a `healing_record` call by convention — the caller passes its own step name (`"review"`, `"received-review"`, `"harden"`) — but the handler itself never reads it; only `detail` drives the write.

---

## `reportData` (attached by `read`, never persisted)

`ship_state{action:"read"}` computes `reportData` from `data` on every call and attaches it to the response — it is never written back to the state file. Besides the step counts, duration, and bump provenance already summarized in docs/skills/ship/state-and-trace.md's "State and Resolution Trace" section, it carries the review ledger built from `data.healing` and `data.deferredFindings`:

| Field | Type | Description |
|---|---|---|
| `reviewLedger` | object \| null | `{total, fixed, deferredByReason, unaccounted}`. `null` when `data.healing.reviewTotal` was never recorded — review didn't run, or its `review-total` call was skipped because `{M}` was unreadable. |
| `reviewLedgerNote` | string | Present only when `reviewLedger` is `null`: `"review did not run or its total was not recorded"`, or, when `data.healing` has the wrong JSON type, the cause of that error (for example `healing of the ship state is not an object (found string)`). The wrong-type case also adds a `Review ledger not built: ...` entry to `warnings`. |
| `deferredFindings` | number | Count of `data.deferredFindings` entries without `fixedInRun:true` — a plain, already-computed count. Do not re-derive it by summing `reviewLedger.deferredByReason`'s values yourself; read this field instead. Not the same thing as the top-level `deferredFindings` array on the `read` response, which holds the entries themselves, including entries with `fixedInRun:true`. |
| `healing` | object | `data.healing` verbatim (`{reviewTotal?, fixed?, fixProgress?, hardened?}` — see `data.healing` above), or `{}` when no `healing_record` call has been made. Ship's harden step reads `reportData.healing.fixed` from here. |
| `instructionSummary` | object | `{total, done, failed, notRun, lines}` counted from `data.instructions`. See "instructions" above. |

`reviewLedger`'s own fields, computed server-side, never by the calling skill:
- `total` is `data.healing.reviewTotal.total` verbatim.
- `fixed` counts only `data.healing.fixed` records with `origin:"local-review"` — a PR-comment fix is not part of the review's own total, so it is never counted here.
- `deferredByReason` groups every `data.deferredFindings` entry without `fixedInRun:true` by its `reason` (a missing `reason` is grouped under `"below-threshold"`, since that field predates the `reason` key).
- `unaccounted` is `total - fixed - deferred`, **never clamped** — a negative value means the records disagree, and is reported as-is rather than hidden.

---

## Lifecycle: Cleanup

The JSON objects shown in this section are **field inventories, not the wire format** — every tool result is rendered as Markdown bullets and `## name` sections (see `docs/internal/mcp-output-contract.md`). Read them as "these fields are present with these values", not as text to parse.

Two actions, both terminal, neither a `steps[]` entry. **Neither deletes the state file.** Both stamp it terminal and leave it in place — it survives for later reads (including a subsequent `--resume` attempt, which will correctly report no run in flight) until GC's TTL prunes it. A dry-run run is the exception: the state write of a later run on the branch deletes it.

- **`ship_state{action:"cleanup", detail:{branch?}}`** — validates the pipeline contract (every `steps[]` entry, tracked or inline, must be `completed`, `skipped`, or `failed`, or `pending` with a `condition` key; a `pending` entry without a `condition` key, or any `in_progress` entry, is a violation — `failed` is never a violation, and neither is the seeded `received-review` entry left `pending`), then stamps `pipelineStatus:"completed"` + `pipelineCompletedAt:<timestamp>` via `state.Write` and returns `{"valid":true,"cleaned":true,"pipelineStatus":"completed","pipelineCompletedAt":"..."}`. No state file found is a silent no-op returning `{}`. A contract violation returns a `DataError` listing the violating steps; the file is left completely untouched (not stamped).

- **`ship_state{action:"cleanup-pipeline", detail:{branch?, force?, ttlDays?}}`** — the action this skill's Terminal Cleanup step calls. Three paths for `currentRun`:
  - `force:true` — skips the contract check entirely and does **not** stamp anything: `{"cleaned":false,"preservedReason":"force"}`.
  - no state file found — `{"valid":true,"cleaned":false,"reason":"no-state-file"}`.
  - otherwise — validates the contract exactly like `cleanup` (same violation semantics: `in_progress`, or `pending` without a `condition` key) and, on success, stamps like `cleanup`: `{"valid":true,"cleaned":true,"pipelineStatus":"completed","pipelineCompletedAt":"..."}`. Unlike `cleanup`, the stamp write also sweeps every open `instructions` record of the run with the outcome `step did not run` (a `running` record becomes `failed` with `result not recorded, not run again`). A violation still returns a `DataError` and stops here — the GC sweep below does not run.

  All three non-violation paths then run an unconditional GC sweep and a per-run-directory reap, returning:
  ```json
  {
    "currentRun": { "...one of the three shapes above..." },
    "gc": { "ship": {...}, "execute": {...}, "plan": {...}, "commit": {...} },
    "directories": { "deleted": [...], "kept": [...], "ledger": { "deleted": [...], "kept": [...] } },
    "force": false,
    "ttlDays": 7,
    "planRun": { "deleted": true, "runId": "..." },
    "issueSummary": { "...present only when the stamp landed and issues[] is non-empty..." }
  }
  ```
  `directories` reaps stale per-run execute directories and their ledger subdirectory (keyed off `execute-*.json` state files' `startedAt`) — this is the run-dir/ledger cleanup that happens alongside, not instead of, the state-file stamp.

  `planRun` reports the deletion of the linked plan run (the plan run that this branch's execute state
  `planPath` points to). Its shape is `{deleted, runId?, reason?, exploreSummaryCount?, reviewRoundsCount?}`. The two counts are set only after the ship state write that holds the copies succeeds: they give the number of entries that ship state now holds under `planExploreSummary` and `planReviewRounds`. The delete has two gates: the stamp
  above must have landed, and the ship report `.sdlc-v2/reports/ship-<runId>-report.<md|json>` must
  exist. Before the delete, the action copies the plan explorer summary into ship state
  `planExploreSummary` (one `{name, status, total, top[]}` entry for each explorer, `top` capped at 5)
  and the plan state `reviewRounds` into `planReviewRounds` (copied as is, only when the plan run
  has rounds). It then writes the ship state. `reason` is one of:

  | `planRun.reason` | Meaning |
  |---|---|
  | `run not stamped` | `force:true`, no state file, or no stamp. Nothing is deleted. |
  | `no linked plan run` | No execute state, or no plan run for its `planPath` (also after an earlier delete). |
  | `report not written` | The ship report file does not exist yet. |
  | `explorer summary and review rounds not saved: <err>. Fix the cause and call cleanup-pipeline again.` | The summary read or the ship state write failed. Nothing is deleted. |
  | `remove failed: <err>` | The summary and the review rounds are saved, but the evidence directory or the plan state file was not removed. |

Because contract validation only inspects `steps[]` entries, `commit-fixes` (which never gets an entry under a `ship_prepare`-driven run) can never trip this check. The seeded `received-review` entry can: an `in_progress` entry trips the check, and a `pending` entry with its `condition` does not.

Note: `ship_state{action:"gc"}` (no `-pipeline` suffix) is a different, narrower action used internally by other lifecycle paths — it is **not** the same report shape as `ship_prepare{gc:true}`, which is what the `--gc` CLI entry-mode calls (see `entry-modes.md`). Do not conflate the three.

---

## Resume

`ship_state{action:"read"}` is the native resume-detection call — do not hand-compute a resume point from `next` plus a `decisions[]` scan. One exception: inside the `harden` step, the `resumed` flag of its Step 3 in [`SKILL.md`](SKILL.md) scans `decisions[]` for a `harden` entry whose `decision` starts with `fix pass started`. That scan only tells whether the fix pass started. It does not pick the step to resume at: that step still comes from `resumeBriefing`. When a run is genuinely in flight, the response carries a `resumeBriefing` block:

```
resumable        bool
lastStep         string
lastStepStatus   string   // a "failed" step still reports resumable:true, never an error
sideEffects      string[]
summary          string
display          string   // markdown — render verbatim, do not paraphrase
timing           {stepSeconds, pipelineSeconds, idleSeconds, human}
next             {id, instruction, etaSeconds, etaBasis}   // id is the step to resume from
```

This is a field inventory, not the wire format. In the rendered result the scalars and the `sideEffects` list appear as bullets under a `## resumeBriefing` section, `display` is emitted verbatim as a raw block at column 0, and the two object fields render as their own `### resumeBriefing.timing` and `### resumeBriefing.next` sub-sections.

There is nothing to resume — fall through to a fresh start — in three cases. When no state file exists for the branch, `read` returns a `DataError` (`no ship state found for branch "<branch>"`), not a response. When the only file found is already stamped terminal (`pipelineStatus:"completed"`), or a state file exists but no step has ever actually started (nothing was ever in flight to resume), `read` succeeds with `resumeBriefing` **absent**. All three are safe to treat identically: proceed to the normal fresh-start path (`ship_prepare`). Each of its state writes deletes every other `ship-<slug>-*.json` file of the branch, a file in which no step started included. It keeps only a completed run that is not a dry-run: the dry-run rule wins over every other keep rule. GC deletes a kept file later.

A step left at `in_progress` at resume time should be retried from the beginning of that step, not assumed complete. The exception is the seeded `received-review` entry: it follows the received-review recovery in `entry-modes.md`'s `--resume` handler, because step 8 is not safe to repeat.
