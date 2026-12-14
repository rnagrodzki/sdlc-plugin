## ADDED Requirements

### Requirement: Item commit at four points
The skill SHALL call `commit_apply({itemsOnly: true})` at the points below. This item commit SHALL NOT depend on the step `learnings-commit` and SHALL never stop the run.

```mermaid
flowchart LR
  A["harden"] --> B["learnings-commit"]:::changed
  B --> C["pr"]
  P1["item commit before a rebase"]:::new --> R["rebase"]
  B --> P2["item commit before pr"]:::new --> C
  C --> D["polls and follow-ups"]
  D --> P4["item commit with push, when an item was closed"]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

- The skill prints the summary of the call when `itemsSha` is not `(none)`, prints each warning, and goes on after an error.
- The run summary names the item commits and each item file with no commit.
- With `--dry-run`, the skill makes no call.

#### Scenario: Log step switched off
- **WHEN** `flags.steps` is `execute, commit, review, pr` and the review deferred one finding
- **THEN** the branch holds an item commit with that finding before the pull request opens

#### Scenario: Item commit fails
- **WHEN** `commit_apply` returns an error or a warning at the point before `pr`
- **THEN** the skill prints it and runs `pr`

#### Scenario: Points of the item commit
- **WHEN** the run reaches a point of this table and its condition is true
- **THEN** the skill calls `commit_apply({itemsOnly: true})`

| Point | Runs when |
|---|---|
| Directly before the rebase | a rebase is due |
| Directly before `pr`, after `learnings-commit` when it is configured | `flags.steps` has `pr` |
| After the last step | `flags.steps` has no `pr` |
| After the follow-up triage, with `push: true` | the triage closed at least one item |

### Requirement: Lesson after the pull request
After the `pr` step is completed, the skill SHALL write no failure log entry. It SHALL store a `Lesson: <text>` line of a sub-skill with `ship_state({action:"decide"})`, so the run report shows it.

- A fix commit after the pull request includes the item files that the fix wrote.

#### Scenario: Lesson from the pr skill
- **WHEN** the result of the `pr` step has the line `Lesson: the repository needs a ticket key in the title`
- **THEN** the skill records that line with `decide` on step `pr`
- **AND** it does not call `learnings_log`

## MODIFIED Requirements

### Requirement: Step loop
The skill SHALL run each name in `flags.steps` in the order `execute, commit, review, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review`, strictly one at a time, with a `ship_state` lifecycle call pair per step.

- `ship_prepare` always returns `flags.steps` in this fixed order, so the skill loop and the `next` step of `ship_state` agree.

Main pipeline flow between the user, the skill, the MCP tools, and sub-skills:

```mermaid
sequenceDiagram
    actor User
    participant Skill
    participant ship_state
    participant ship_prepare
    participant verify as ship_verify_side_effect
    participant gh
    participant Sub as Subagent step
    User->>Skill: invoke ship with flags
    Skill->>ship_state: read
    ship_state-->>Skill: state or no prior run
    Skill->>ship_prepare: parsed flags, once
    ship_prepare-->>Skill: flags, sources, stateFile
    Skill->>gh: gh auth status
    Skill->>User: confirm steps and release level unless auto
    loop each step in flags.steps, in the fixed order
        Skill->>ship_state: begin-step
        ship_state-->>Skill: todos, display, alreadyDone
        alt Agent-dispatched step
            Skill->>Sub: dispatch sub-skill
            Sub-->>Skill: structured result
            opt commit or pr succeeded
                Skill->>verify: record the side effect in sideEffects
            end
        else inline step
            Skill->>Skill: inline work
        end
        Skill->>ship_state: complete-step, skip, or fail
    end
    Skill->>ship_state: cleanup-pipeline with force false
    Skill->>ship_state: read for the summary
    Skill->>ship_state: deferred_propose_followups
    Skill->>ship_state: report with write true
    Skill->>ship_state: history_record
```

- Per step: announce `→ <step>`; `begin-step`; `TodoWrite(todos)`; print `display`; do the work; `complete-step` with `detail:{outcome:"success", result}`.
- `alreadyDone:true` on `begin-step` skips the work and goes straight to `complete-step`.
- After the `commit` or `pr` sub-skill reports success, and before `complete-step`, the skill records the side effect: `commit` calls `ship_verify_side_effect({step:"commit", expected:<full HEAD sha>})`; `pr` calls `ship_verify_side_effect({step:"pr"})`. This is the only writer of the `sideEffects` journal that `alreadyDone` reads. `landed:false` is logged as one warning line and is not a step failure.
- A step legitimately bypassed at runtime gets `skip` with a `detail.reason` instead of work plus `complete-step`.
- A name absent from `flags.steps` gets no `ship_state` call at all.
- On failure: `fail` with `detail:{error:"<error summary>"}` (the only detail field `fail` reads), then stop and print `Step <N> (<name>) failed: <summary>`, `State saved to: <path>`, `To resume: /ship --resume`.
- The skill does not end its turn between steps.
- The skill never creates or pushes a git tag and never uses a worktree.

#### Scenario: Step already done on resume
- **WHEN** `begin-step` for `pr` returns `alreadyDone:true`
- **THEN** the skill does not dispatch the `pr` sub-skill
- **AND** calls `complete-step` for `pr`

#### Scenario: Side effect recorded after commit
- **WHEN** the `commit` sub-skill reports success
- **THEN** the skill calls `ship_verify_side_effect` with `step:"commit"` and the full HEAD sha as `expected`
- **AND** then calls `complete-step` for `commit`

#### Scenario: PR side effect not found
- **WHEN** the `pr` sub-skill reports success and `ship_verify_side_effect({step:"pr"})` returns `landed:false`
- **THEN** the skill logs one warning line
- **AND** still calls `complete-step` for `pr`

#### Scenario: Sub-skill failure
- **WHEN** the `review` dispatch fails
- **THEN** the skill calls `ship_state({action:"fail", step:"review", ...})`
- **AND** prints `To resume: /ship --resume` and stops

#### Scenario: Log step runs before the pull request
- **WHEN** `flags.steps` holds `harden`, `learnings-commit` and `pr`
- **THEN** the skill runs `harden`, then `learnings-commit`, then `pr`

#### Scenario: Old run with the log step after pr
- **WHEN** a resumed run has `pr` completed and `learnings-commit` pending
- **THEN** the skill completes `learnings-commit` with `Log step: skipped, the pull request is open.`
- **AND** it writes no entry and makes no commit

#### Scenario: harden runs after the OpenSpec steps
- **WHEN** `flags.steps` holds `verify-openspec`, `archive-openspec` and `harden`
- **THEN** the skill runs `verify-openspec`, then `archive-openspec`, then `harden`
- **AND** `begin-step` accepts each of the three steps

### Requirement: Sub-skill dispatch contract
The skill SHALL dispatch each sub-skill as the table says, always with a fixed `model`, never with an `isolation` value, and with a prompt whose first line is `/sdlc:<skill> <args>` followed only by the named payload.

| Step | Dispatch | Model | Args | Tracking |
|---|---|---|---|---|
| `execute` | Agent → `execute` | sonnet | `{flags.executeDispatchArgs} <plan-path>`; never `--branch`, never `--auto` | `begin-step` / `complete-step` |
| `commit` | Agent → `commit` | haiku | `--auto` (= `flags.auto`) | `begin-step` / `complete-step` |
| `review` | Agent → `review` | sonnet | none, or `--base <branch>`; never `--committed` | `begin-step` / `complete-step` |
| `received-review` | Agent → `received-review` | opus | `[--pr <N>] [--auto] [--no-harden]`; payload: collected findings | `begin-step` / `complete-step`, or `fail` |
| `commit-fixes` | Agent → `commit` | haiku | `--auto` | `decide` only |
| `harden` | `Skill` tool → `harden` (never Agent) | — | see the harden requirement | `begin-step` / `complete-step` or `skip` |
| `pr` | Agent → `pr` | sonnet | `[--draft] [--base <branch>] --skip-approval [--auto]` | `begin-step` / `complete-step` |
| `verify-pipeline` fix | Agent → `verify-pipeline` | sonnet | `--pr <N> --logs "<ext.checks_raw>" --auto` | inside `verify-pipeline` |
| `await-remote-review` fix | Agent → `received-review` | opus | `--pr <N> [--auto]` | inside `await-remote-review` |

- `--auto` comes from `flags.auto`, except `commit-fixes`, the harden commit, and the `verify-pipeline` fix dispatch, which always pass `--auto`.
- `--skip-approval` is always passed to `pr`; it does not imply `--auto`.
- `--draft` is passed to `pr` when `flags.draft` is `true`. The `pr` skill forwards it to `pr_apply` as `draft: true`, so a newly created PR is a draft; an already-open PR is updated, not converted.
- The skill never calls a sub-skill's own MCP tools, for example `pr_apply`, except `commit_apply` with `itemsOnly: true`.

#### Scenario: pr dispatch under auto
- **WHEN** `flags.auto` is `true` and `flags.draft` is `true`
- **THEN** the `pr` Agent prompt starts with `/sdlc:pr --draft --skip-approval --auto`
- **AND** the Agent call has `model: sonnet` and no `isolation`

#### Scenario: received-review with harden configured
- **WHEN** `harden` is in `flags.steps` and findings were collected
- **THEN** the `received-review` prompt includes `--no-harden`

#### Scenario: Flag for a configured harden step
- **WHEN** `harden` is in `flags.steps`
- **THEN** `--no-harden` is added to the `received-review` arguments

### Requirement: Per-finding review routing
After `review` completes, the skill SHALL route each `#### [<SEVERITY>] <title>` finding on its own severity against `flags.reviewThreshold`, and SHALL NOT route on the `Verdict:` line.

- First, record `ship_state({action:"healing_record", step:"review", detail:{kind:"review-total", total:<M>, dimensions:<N>}})` from the `## Code Review — {N} dimension(s), {M} finding(s)` header; skip it when `M` is unreadable.
- At or above the threshold: collect the finding for `received-review`.
- Below the threshold: `ship_state({action:"defer", step:"review", detail:{severity:<lowercase>, file, title, line, reason:"below-threshold", description:<finding body>}})`, one call per finding.
- When `defer` warns `Item file not written:`: call `deferred_add` once with the named `detail.id`, `description:"<file>:<line> [<severity>] <title> — reason: below-threshold"`, `source:"review-below-threshold"`, and `priority` high/medium/low from severity; never retry `defer`. If that fails too, name the finding UNACCOUNTED.
- Always record `ship_state({action:"decide", step:"review", detail:{text:"bypassed N finding(s): ..."}})`, even for zero.

| Parsed headings vs `M` | Action |
|---|---|
| `M` is 0 | Finding-free; record `bypassed 0 finding(s)`. |
| Parsed equals `M` | Route as above. |
| Parsed fewer than `M` | Put `parsed X of M heading(s)` in the `decide` text; ask the user whether to re-run `/review` first. |
| `M` unreadable | No `review-total` record; the summary prints `reviewLedgerNote`. |

#### Scenario: Medium finding under a high threshold
- **WHEN** `flags.reviewThreshold` is `high` and review reports `#### [MEDIUM] Extract helper`
- **THEN** the skill calls `defer` with `severity:"medium"`, `reason:"below-threshold"` and the finding body as `description`

#### Scenario: Heading shortfall
- **WHEN** review's header says 14 findings and 9 headings parse
- **THEN** the `decide` text contains `parsed 9 of 14 heading(s)`
- **AND** the skill never records `bypassed 0`

### Requirement: Rebase
After `commit-fixes` and before the next configured step among `verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `pr`, the skill SHALL run `git fetch origin <base>` and skip the rebase when `git merge-base --is-ancestor origin/<base> HEAD` succeeds, where `<base>` is the resolved base branch.

- Otherwise `flags.rebase` `"auto"` rebases and `"skip"` never rebases; any other value is informational.
- The outcome is always recorded with `ship_state({action:"decide", step:"rebase", detail:{text}})`.
- Every later commit, including the archive commit and the `harden` commit, lands on the rebased branch. No second rebase runs.

#### Scenario: Already up to date
- **WHEN** `origin/<base>` is already an ancestor of `HEAD`
- **THEN** no rebase runs and a `rebase` decision is recorded

#### Scenario: Conflict
- **WHEN** the rebase hits a conflict
- **THEN** the skill stops and tells the user to resolve it and `--resume`

#### Scenario: Base branch configured
- **WHEN** `[git] baseBranch = "develop"`
- **THEN** the skill runs `git fetch origin develop` and rebases onto `origin/develop` when behind

#### Scenario: Rebase before verify-openspec
- **WHEN** `flags.steps` holds `verify-openspec` and `harden`
- **THEN** the rebase runs before `verify-openspec`

#### Scenario: Changed item files before a rebase
- **WHEN** a rebase is due and item files changed
- **THEN** the skill makes the item commit first, so the item files do not stop the rebase

#### Scenario: Stop on a conflict
- **WHEN** the rebase stops on a conflict
- **THEN** the pipeline stops; the user resolves the conflict and runs `--resume`

### Requirement: Inline tail steps
The skill SHALL run `verify-pipeline`, `await-remote-review`, and `learnings-commit` inline when configured, recording each poll verdict with `decide`.

| Step | Work | `done` verdict handling |
|---|---|---|
| `verify-pipeline` | `poll_await({target:"pipeline", pr})` loop | `skipped`, `timeout`, `green` → proceed; `failed` → dispatch `verify-pipeline`: `fix-applied` → commit `--auto`, manual-push pause, fresh re-poll, up to `flags.verifyPipelineMaxIterations`; `proposal` → show it, stop the auto-fix loop; `abort` → record and proceed |
| `await-remote-review` | `poll_await({target:"remote_review"})` loop | `skipped`, `timeout`, `approved-clean` → proceed; `actionable` → dispatch `received-review`; a landed fix gets the manual-push pause |
| `learnings-commit` | `learnings_log({action:"append", entry})`, then the item commit | No poll |

- Poll `pending` → sleep `interval_seconds`, re-poll with `state_file`.
- Poll `error` with `ext.retryable: true` → treat as transient and re-probe with `state_file`.
- Poll `error` with `ext.retryable` not `true` → stop polling; record `decide` with text `poll stopped: <ext.error_class>: <error>`, then `fail` the step with `detail.error` set to `<ext.error_class>: <error>`, and stop with the resume instruction.
- `skipped` with `ext.reason: "no-ci"` (no checks and no CI config) proceeds like any other `skipped`.
- The manual-push pause is an `AskUserQuestion`.

#### Scenario: CI green
- **WHEN** the `verify-pipeline` poll returns `done` with `ext.verdict:"green"`
- **THEN** the skill completes the step and proceeds

#### Scenario: Retryable poll error
- **WHEN** the `verify-pipeline` poll returns `status:"error"` with `ext.error_class:"network"` and `ext.retryable:true`
- **THEN** the skill calls `poll_await` again with the returned `state_file`

#### Scenario: Non-retryable poll error stops the loop
- **WHEN** the `await-remote-review` poll returns `status:"error"` with `ext.error_class:"auth"` and `ext.retryable:false`
- **THEN** the skill does not call `poll_await` again
- **AND** calls `ship_state({action:"fail", step:"await-remote-review", detail:{error:"auth: <error>"}})` and prints `To resume: /ship --resume`

#### Scenario: Remote review actionable
- **WHEN** the `await-remote-review` poll returns `actionable`
- **THEN** the skill dispatches `received-review` with `--pr <N>`

#### Scenario: Log step before pr
- **WHEN** `learnings-commit` is configured
- **THEN** it runs before the `pr` step
- **AND** a failed entry is recorded with `decide`, and the step is completed

### Requirement: End-of-run records
After the summary, the skill SHALL call, in order, `deferred_propose_followups` and `history_record`.

| Call | Behavior |
|---|---|
| `ship_state({action:"deferred_propose_followups"})` | `openCount` 0 → print nothing. Else print `display`; under `--auto` stop there; otherwise run the `/sdlc:deferred` triage flow (file GitHub issues labeled `deferred-followup` then `deferred_resolve`, resolve without filing, or skip). |
| `ship_state({action:"history_record", detail:{skill:"ship", branch, outcome, duration_ms, steps, version?, guardrail_hits?}})` | `outcome` is `success`, `failure`, or `partial`. `version` is the bump sent to `pr`, only when `pr` ran. `guardrail_hits` is the earlier `report` call's `guardrailHits`, only when non-empty. An error is one warning. |

- Every issue body is shown in full and approved in chat before `gh issue create`, with no AI attribution line.
- Execute-drift items already in the store are never re-added with `deferred_add`.
- The skill never renders or writes the report itself.

#### Scenario: No open deferred items
- **WHEN** `deferred_propose_followups` returns `openCount:0`
- **THEN** the skill prints nothing for it

#### Scenario: Report disabled
- **WHEN** the earlier `report` call returned `skipped:true`
- **THEN** `history_record` is called without `guardrail_hits`

#### Scenario: Triage closes an item
- **WHEN** the triage closed at least one item
- **THEN** the skill makes one item commit with `push: true`
