# skill-ship Specification

## Purpose
The `ship` skill runs the full ship pipeline for the current branch: execute a plan, commit, review, fix findings, open a PR, and optionally verify CI and wait for a remote reviewer. It is a thin loop over the `ship_prepare` and `ship_state` MCP tools; users start it with `/sdlc:ship`.

## Requirements

### Requirement: Arguments
The skill SHALL accept the flags below and map each one to a `ship_prepare` input or an entry mode.

| Flag | Listed in | Effect |
|---|---|---|
| `--auto` | `argument-hint` | `auto:true` on `ship_prepare`; skips the skill's own prompts except the manual-push pause and the in-flight-run prompt (see State read before ship_prepare); forwarded as `--auto` to the sub-skills that accept it. |
| `--steps <csv>` | `argument-hint` | `steps` on `ship_prepare`. |
| `--quick` | `argument-hint` | `quick:true` on `ship_prepare`. |
| `--quality full\|balanced\|minimal` | `argument-hint` | `quality` on `ship_prepare`; reaches `execute` through `flags.executeDispatchArgs`. |
| `--bump patch\|minor\|major\|<label>` | `argument-hint` (label in description only) | `bump` on `ship_prepare`. |
| `--draft` | `argument-hint` | `draft:true` on `ship_prepare`; `--draft` on the `pr` dispatch. |
| `--dry-run` | `argument-hint` | `dryRun:true` on `ship_prepare`, then the dry-run flow. |
| `--resume` | `argument-hint` | Resume entry mode. |
| `--plan <path>` | `argument-hint` | `planFile` on `ship_prepare`; plan path for the `execute` dispatch. |
| `--gc` | `argument-hint` | GC entry mode. |
| `--init-config` | `argument-hint` | Redirect entry mode. |
| `--openspec-change <name>` | description only | `openspecChange` on `ship_prepare`. |
| `--ttl-days <N>` | description only | `ttlDays` for `--gc`; `detail.ttlDays` on terminal `cleanup-pipeline`. |

- The skill announces `I'm using ship (sdlc v{sdlc_version}).` at start, omitting the version when unknown.
- Every `display` or `resumeBriefing.display` field from `ship_prepare`/`ship_state` is printed verbatim.

#### Scenario: Flags reach ship_prepare
- **WHEN** the user runs `/sdlc:ship --auto --draft --plan docs/plan.md`
- **THEN** `ship_prepare` receives `auto:true`, `draft:true`, `planFile:"docs/plan.md"`

### Requirement: Entry modes
The skill SHALL handle `--init-config`, `--gc`, and `--resume` before the normal flow.

| Flag | Behavior | Then |
|---|---|---|
| `--init-config` | Tells the user to run `/setup` instead. Writes no config. | Stop. |
| `--gc` | Calls `ship_prepare({gc:true, ttlDays?})`; prints each report bucket (`ship`, `execute`, `plan`, `commit`, `exploreTempdirs`) with its deleted and kept files, and any `errors`. | Stop. |
| `--resume` | Calls `ship_state({action:"read"})`; with a `resumeBriefing`, prints its `display` verbatim and continues from `resumeBriefing.next` using the state's `flags`, `steps`, `decisions`. | Continue from that step. |

- `--gc` never calls `ship_state({action:"gc"})` as a substitute.
- `--resume` with no `resumeBriefing` falls through to a fresh run.
- A resumed step that was `in_progress` is retried from its start.
- A resume skips branch setup, `ship_prepare`, `gh auth status`, and both confirmation gates.
- After a resume, a later `pr` step uses the stored `flags.bump` with `releaseSource:"config"`; an earlier user override of the level is lost.

#### Scenario: init-config redirect
- **WHEN** the user runs `/sdlc:ship --init-config`
- **THEN** the skill tells the user to run `/setup` and stops

#### Scenario: GC entry mode
- **WHEN** the user runs `/sdlc:ship --gc --ttl-days 3`
- **THEN** the skill calls `ship_prepare` with `gc:true` and `ttlDays:3`
- **AND** the pipeline does not run

### Requirement: Preflight stop gates
The skill SHALL stop when plan mode is active, and SHALL stop when `gh auth status` fails after `ship_prepare`.

| Gate | When | Message to user |
|---|---|---|
| Plan mode | Before anything else | Exit plan mode and re-invoke `/ship`. |
| `gh auth status` | After a clean `ship_prepare` | Run `gh auth login`. |

#### Scenario: Plan mode active
- **WHEN** the system context says plan mode is active
- **THEN** the skill asks the user to exit plan mode and stops

#### Scenario: gh not authenticated
- **WHEN** `gh auth status` fails
- **THEN** the skill tells the user to run `gh auth login` and stops

### Requirement: State read before ship_prepare
The skill SHALL call `ship_state({action:"read"})` before any other `ship_state` or `ship_prepare` call, and SHALL use its result, not the files under `.sdlc-v2/`, to decide between resume and a fresh run.

| `read` result | `--resume` | `--auto` | Action |
|---|---|---|---|
| Has `resumeBriefing` | given | any | Resume handler; no `ship_prepare`. |
| Has `resumeBriefing` | not given | not given | Resume handler; no `ship_prepare`. |
| Has `resumeBriefing` | not given | given | Print `resumeBriefing.display`, then `AskUserQuestion` (asked even under `--auto`): **Resume it** → resume handler, no `ship_prepare`; **Start fresh** → fresh run, `ship_prepare` deletes the old same-branch file. |
| No `resumeBriefing` | any | any | Fresh run. |
| Error: `DataError` (no state file) or `InfraError` (unreadable state file) | any | any | Treated as no prior run; fresh run. |

#### Scenario: In-flight run found interactively
- **WHEN** `read` returns a `resumeBriefing` and the user passed neither `--resume` nor `--auto`
- **THEN** the skill resumes from `resumeBriefing.next`
- **AND** does not call `ship_prepare`

#### Scenario: No state file is not a failure
- **WHEN** `read` returns a `DataError` `no ship state found for branch "feat/x"`
- **THEN** the skill continues to a fresh run with `ship_prepare`
- **AND** does not call `fail` or stop

#### Scenario: Auto run asks before discarding an old briefing
- **WHEN** `read` returns a `resumeBriefing` and the user passed `--auto` without `--resume`
- **THEN** the skill asks with `AskUserQuestion` whether to resume the run or start fresh
- **AND** calls `ship_prepare` only when the user picks **Start fresh**

### Requirement: Feature branch setup
When the current branch is the default branch and `--plan <path>` was given, the skill SHALL create a feature branch with `git checkout -b` before calling `ship_prepare`.

- Under `--auto`: create the derived branch name with a log line, no prompt.
- Otherwise: `AskUserQuestion` with options **Create `{derivedName}`** or **Use a different name**, then `git checkout -b` with the chosen name.

#### Scenario: Interactive custom name
- **WHEN** the user is on the default branch, passed `--plan`, and picks **Use a different name**
- **THEN** the skill asks for the name and runs `git checkout -b <name>`

#### Scenario: Auto branch
- **WHEN** the user is on the default branch and passed `--plan` and `--auto`
- **THEN** the skill runs `git checkout -b <derivedName>` without a prompt

### Requirement: ship_prepare call
The skill SHALL call `ship_prepare` at most once per run, with `skipConfigCheck:false`, `resume:false`, `gc:false`, and the parsed flags.

- Non-empty `errors`: print each string verbatim and stop; no state exists.
- Non-empty `warnings`: print each string verbatim and continue.
- The skill never tells the user to edit `schemaVersion` by hand.
- `ship_prepare` migrates no config: a missing or pre-TOML config is an `errors` entry prefixed `config-version:`, printed verbatim, and the run stops.
- A `DomainError` (for example `pr` on `main`/`master`) stops the run.

#### Scenario: Validation errors
- **WHEN** `ship_prepare` returns `errors:["--bump \"minor\" specified but pr step is skipped ..."]`
- **THEN** the skill prints that text verbatim and stops

#### Scenario: Warnings only
- **WHEN** `ship_prepare` returns only `warnings`
- **THEN** the skill prints them and continues

### Requirement: Dry run
With `--dry-run`, the skill SHALL render the pipeline table from `flags`/`sources`, mark every step skipped, stamp the run, and stop.

- For every step in `flags.steps`: `ship_state({action:"skip", step, detail:{reason:"dry-run"}})`.
- Then `ship_state({action:"cleanup-pipeline", detail:{force:false}})`.
- No sub-skill is dispatched.

#### Scenario: Dry run stamps the throwaway run
- **WHEN** the user runs `/sdlc:ship --dry-run`
- **THEN** every configured step is `skipped` with reason `dry-run`
- **AND** `cleanup-pipeline` runs with `force:false`

### Requirement: Confirmation gates before the loop
The skill SHALL confirm the step plan and the release level with `AskUserQuestion` unless `flags.auto` is `true`.

| Gate | Runs when | Options | Under `flags.auto` |
|---|---|---|---|
| Step plan | Always | Confirm the listed will-run and skip steps | Skipped |
| Release level | `pr` is in `flags.steps` | **Continue with {flags.bump}** → `releaseSource:"config"`; **Change level** → ask `major`/`minor`/`patch` (optional RC label) → `releaseSource:"user"` | Skipped; `releaseSource:"config"` |

- The confirmed step list is binding: the skill never skips a will-run step on its own judgment.
- The release prompt shows `flags.bump` and `sources.bump` from `ship_prepare`.

#### Scenario: User changes level
- **WHEN** the release prompt shows `patch` and the user picks **Change level** then `minor`
- **THEN** the `pr` step forwards `releaseLevel:"minor"` and `releaseSource:"user"`

#### Scenario: No pr step
- **WHEN** `pr` is not in `flags.steps`
- **THEN** no release-level prompt is shown

#### Scenario: Release intent off
- **WHEN** `pr` is in `flags.steps`
- **AND** `ship_prepare` returns `releaseIntentMode: "off"`
- **THEN** no release-level prompt is shown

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

### Requirement: Staging before commit dispatches
The skill SHALL leave staging for `commit` to `ship_state` `commit-check`, and SHALL run `git add -A -- ':!.sdlc-v2/'` right before the `commit-fixes` dispatch.

- A failed `git add` stops the pipeline.
- The harden commit stages only `dirtySurfaces` paths with `git add -- <path>`; never `git add -A`.

#### Scenario: New file from execute
- **WHEN** `execute` creates a new untracked test file
- **THEN** `commit-check` stages it before the skill dispatches `commit`

#### Scenario: Fixes after review
- **WHEN** `received-review` changes files
- **THEN** the skill stages them before the `commit-fixes` dispatch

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

### Requirement: received-review and commit-fixes
The skill SHALL dispatch `received-review` only when at least one finding was collected, SHALL dispatch `commit-fixes` only when `received-review` made changes, SHALL record `received-review` with `begin-step` and then `complete-step` or `fail`, and SHALL record `commit-fixes` with `decide` only.

- `ship_prepare` seeds a `received-review` entry right after `review`, with a `condition` key. `commit-fixes` has no `steps[]` entry; the skill never calls `begin-step`, `complete-step`, `start`, `complete`, `skip`, or `fail` for it.
- They are not configurable: `ship_prepare` rejects either name set to `true` in the `[ship.steps]` table, in the `[ship.quick]` table, or in `--steps` with an error.
- The skill calls `begin-step received-review` after the count cross-check. When parsed headings are fewer than `M`, it calls `begin-step` only after the user answers.
- With `K` collected findings, the skill dispatches `received-review`, runs `commit-fixes` when files changed, then calls `complete-step` with result `K finding(s) sent to received-review`.
- With no collected finding, the skill calls `complete-step` with a result that starts with `0 fixes —` and goes to rebase.
- A dispatch error, a user stop, a dispatch with no result, or a failed `commit-fixes` gives `fail` with `detail.error` `received-review: <reason>`.
- On resume, an `in_progress` or `failed` entry runs step 8 again. A `completed` entry goes to rebase, then to the next configured main-loop step. `next` skips a `pending` entry.
- The `received-review` payload is `Review findings to address (from /review, <K> of <M>):` followed by each collected finding's heading, `**File:**` line, and body verbatim.
- `received-review` pauses for the user unless `flags.auto`.
- `commit-fixes` is a separate commit, never squashed into the feature commit.

#### Scenario: No collected findings
- **WHEN** every finding is below the threshold
- **THEN** neither `received-review` nor `commit-fixes` is dispatched
- **AND** the skill calls `begin-step` and then `complete-step` for `received-review` with a result that starts with `0 fixes —`

#### Scenario: Findings collected before a PR exists
- **WHEN** findings are collected and no PR exists yet
- **THEN** the `received-review` prompt has no `--pr` and carries every collected finding

#### Scenario: Dispatch with no result
- **WHEN** the `received-review` dispatch returns no result
- **THEN** the skill calls `fail` for `received-review` with `detail.error` that starts with `received-review:`

#### Scenario: Resume after completion
- **WHEN** the run resumes and the `received-review` entry is `completed`
- **THEN** the skill makes no `received-review` call and runs rebase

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

### Requirement: harden step
When `harden` is in `flags.steps`, the skill SHALL turn review findings into clusters with `ship_state({action:"harden_clusters"})`, invoke the `harden` skill once per approved cluster with the `Skill` tool, commit the edited surfaces as a separate commit, and then run one fix pass for the `fixNow` findings with its own commit.

- Input findings come from a fresh `read`: `reportData.healing.fixed` records without a `deferredId` (`body:""`, `verdict:"agree-will-fix"`) and the top-level `deferredFindings` array (`body` from `description`, plus `line`, `deferredId`, `fixedInRun`; verdict `not-evaluated` for reason `below-threshold`), in stored order; never from review text in the conversation.
- Invocation: `Skill("harden", "--failure-text \"<failureText>\" --skill ship --step \"ship harden\" --operation \"review-feedback-driven hardening\" [--auto]")`; `failureText` is copied verbatim; `--auto` only from `flags.auto`.
- Consent: under `flags.auto`, every cluster with `alreadyHardened:false` runs; otherwise `AskUserQuestion` per cluster `dispatch | skip`, each skip recorded with `decide`.
- A failed invocation is recorded with `decide` (`cluster <key>: harden failed — <error>`) and the next cluster runs.
- After the clusters, `harden_clusters` runs again with the same input; non-empty `dirtySurfaces` → stage those paths, dispatch `commit` (haiku, `--auto`). Then the fix pass runs when `fixNow` is not empty, else `complete-step` (`"<sha> <subject>"` or `"harden made no changes"`).
- Fix pass: a tree that is not clean outside `.sdlc-v2/` and `openspec/` skips it with `decide`. Else dispatch `received-review` (opus, `--no-harden`, `--auto` under `flags.auto`) with each `fixNow` finding and its `**Deferred-id:**` line.
- Fix-pass commit: stage the exact paths from `git status --porcelain -z -- . ':!.sdlc-v2/' ':!openspec/'` with `git add -- <paths>`, dispatch `commit` (haiku, `--auto`), record `decide` `fix-pass commit <sha>`.
- A fix-pass dispatch failure is not fatal: the findings stay deferred and the step completes with a note. A staging or commit failure calls `fail` with step `harden`.

| Condition (checked in this order) | Action |
|---|---|
| No review ran, or review's `M` is 0 | `skip` with reason `"no review findings"` |
| Resumed, `decisions[]` has `fix-pass commit <sha>` and `<sha>` is an ancestor of `HEAD` | `complete-step` with that sha |
| Resumed, tree not clean outside `.sdlc-v2/` and `openspec/`, no cluster with `alreadyHardened:false` | Interactive: ask to commit the paths as the fix-pass commit or stop. `flags.auto` or stop: `fail` |
| 0 clusters in total, `fixNow` empty | `skip` with reason `"no qualifying clusters"` |
| 0 clusters in total, `fixNow` not empty | Run the fix pass |
| `dirtySurfaces` non-empty, not resumed | `skip` with reason `"harden surfaces dirty before step"` |
| `dirtySurfaces` non-empty, resumed | Continue with the remaining clusters |
| `dirtySurfaces` empty, resumed, no cluster with `alreadyHardened:false` | Run the fix pass when `fixNow` is not empty, else `complete-step` with the last commit on the harden surfaces since the run start, or `"harden made no changes"` |
| `dirtySurfaces` empty, at least one cluster with `alreadyHardened:false` | Continue to consent |

- "Resumed" means `reportData.healing.hardened` is non-empty, or `decisions[]` has an entry with step `harden` whose `decision` starts with `fix pass started`.
- `suppressed[]` and `loneDisagree[]` are listed in the final summary.

#### Scenario: Dirty surfaces before the step
- **WHEN** `.sdlc-v2/config.toml` has uncommitted edits and no harden record exists
- **THEN** the skill calls `skip` with reason `"harden surfaces dirty before step"`

#### Scenario: Auto hardening
- **WHEN** `flags.auto` is `true` and two clusters have `alreadyHardened:false`
- **THEN** the skill invokes `harden` twice with `--auto`, one at a time

#### Scenario: Fix pass after harden
- **WHEN** the harden commit is done and `fixNow` has 2 findings
- **THEN** the skill dispatches `received-review` once with 2 findings, each with a `**Deferred-id:**` line
- **AND** the fix-pass commit is a separate commit

#### Scenario: Fix pass with a dirty tree
- **WHEN** `src/a.go` has uncommitted edits before the fix pass
- **THEN** the skill records `decide` `fix pass skipped — tree not clean outside .sdlc-v2/ and openspec/`
- **AND** it calls `complete-step`

### Requirement: OpenSpec steps
The skill SHALL run `verify-openspec` and `archive-openspec` when `flags.openspecChange` is set (from `--openspec-change` or from the plan's `**Source:**` header) or an active change is auto-detected, and SHALL `skip` them with reason `"no active OpenSpec change"` only when no change is named anywhere.

- Each step calls `ship_state` action `openspec-check` and acts on `outcome` and `next`. The skill passes `detail.change` only for an auto-detected change.
- The skill runs no file check and no `openspec validate` of its own.
- `archive-openspec`: `archived` gives `complete-step` with result `already archived`. `ok` gives `openspec-tasks` (count), one consent gate (`AskUserQuestion`, skipped under `flags.auto`), `openspec-tasks` with `detail.sync: true` when boxes are open, then `openspec archive "$CHANGE"`.
- A `decide` entry records the archive consent outcome.

Call order of `archive-openspec`:

```mermaid
sequenceDiagram
  participant SK as ship skill
  participant T as ship_state
  participant U as user
  participant C as openspec CLI
  SK->>T: openspec-check step archive-openspec
  T-->>SK: outcome ok
  SK->>T: openspec-tasks
  T-->>SK: before, next
  SK->>U: archive consent (skipped under flags.auto)
  SK->>T: openspec-tasks detail.sync true
  SK->>C: openspec archive CHANGE
  SK->>T: complete-step
```

#### Scenario: No active change
- **WHEN** `verify-openspec` is configured, no change is named by flag or plan, and none is auto-detected
- **THEN** the skill calls `skip` with reason `"no active OpenSpec change"`

#### Scenario: Named change missing
- **WHEN** the plan's `**Source:**` names `add-widget` and `openspec/changes/add-widget/` does not exist
- **THEN** `openspec-check` returns `missing-on-disk` and writes the fail row `OpenSpec change "add-widget" named by the plan is missing on disk`
- **AND** the pipeline stops

#### Scenario: Validation fails
- **WHEN** `openspec-check` returns `invalid`
- **THEN** the skill prints `next`
- **AND** the pipeline stops

#### Scenario: Open boxes under auto
- **WHEN** `flags.auto` is set and `openspec-tasks` counts open boxes
- **THEN** the skill asks no question, calls `openspec-tasks` with `detail.sync: true`, then runs `openspec archive`

### Requirement: pr step release forwarding
The skill SHALL translate the resolved bump into release fields and instruct the `pr` Agent to pass them to its own `pr_apply` call.

| Resolved bump | `releaseLevel` | `releasePreRelease` |
|---|---|---|
| `major`, `minor`, `patch` | same value | not set |
| Other label matching `^[a-z][a-z0-9]*$` (e.g. `rc`) | `"patch"` | the label |

- The Agent also passes `releaseSource` (`"config"` or `"user"` from the release gate) and freshly drafted `releaseNotes`.
- The skill never forwards `skipReleaseCheck`.
- A `pr_apply` rejection surfaces as a normal `pr` step failure (`fail`).

#### Scenario: RC bump
- **WHEN** the resolved bump is `rc`
- **THEN** the `pr` Agent is told `releaseLevel:"patch"` and `releasePreRelease:"rc"`

#### Scenario: Release intent off
- **WHEN** `releaseIntentMode` is `"off"`
- **THEN** the `pr` Agent is told to send no release fields and no `skipReleaseCheck`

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

### Requirement: Terminal cleanup and summary
After the loop, the skill SHALL call `ship_state({action:"report", detail:{write:true}})`, then `ship_state({action:"cleanup-pipeline", detail:{force:false, ttlDays?}})`, then a final `read`, and print the run summary from that read.

- The report is written before cleanup, so the linked plan run still exists when the report reads it; cleanup then deletes the plan run.
- `report` returning `skipped:true` is silent; else the skill prints `display` when `format` is `md` and prints `path` as the last line. A report error is one warning; the run continues.
- A `DataError` from cleanup means a contract violation: show the violating steps and stop; never retry with `force:true`.
- The summary prints step/status/result, `reportData.decisions`, `reportData.deferredFindings`, and the cleanup outcome.
- `issueSummary.display` is printed verbatim, then `issueSummary.hardenSuggestion` when present; nothing is printed when `issueSummary` is absent.
- When `review` ran, the ledger is printed from `reportData.reviewLedger`, never computed by hand:

| `reviewLedger` | Printed |
|---|---|
| `null` | `reviewLedgerNote` verbatim |
| `unaccounted` is 0 | `Review ledger: <total> = <fixed> fixed + <deferredFindings> deferred (<reason>: <n>, ...)` |
| `unaccounted` non-zero | The same line, then `UNACCOUNTED: <unaccounted> finding(s) have no fix or deferral record` |

- When `reportData.deferredFindings` is non-zero: `Run /sdlc:deferred to act on the <n> deferred finding(s).`

#### Scenario: Contract violation
- **WHEN** `cleanup-pipeline` returns a `DataError` for `harden=pending`
- **THEN** the skill shows the violation and stops without `force:true`

#### Scenario: Unaccounted findings
- **WHEN** `reviewLedger.unaccounted` is 2
- **THEN** the summary prints `UNACCOUNTED: 2 finding(s) have no fix or deferral record`

#### Scenario: Report before cleanup
- **WHEN** the loop finishes
- **THEN** `report` with `detail.write:true` is called before `cleanup-pipeline`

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

### Requirement: Commit step route
After `begin-step` for `commit` returns no `alreadyDone`, the skill SHALL call `ship_state` `commit-check`. With `stepCompleted: true`, it SHALL run no commit agent, no side-effect check, and no `complete-step`, and SHALL update the todo list from the returned `todos`. With `stepCompleted: false`, it SHALL dispatch the commit agent, record the side effect, and call `complete-step`.

#### Scenario: Clean tree
- **WHEN** `commit-check` returns `stepCompleted: true`
- **THEN** no commit agent runs
- **AND** the loop goes to the next step

#### Scenario: Dirty tree
- **WHEN** `commit-check` returns `stepCompleted: false`
- **THEN** the skill dispatches the commit agent

### Requirement: Review gaps are recorded
Before the review `complete-step`, the skill SHALL record with `decide` each dimension that review reports as never started, stalled, missing, or still running.

#### Scenario: Never-started dimension
- **WHEN** review reports `docs-review` as never started in wave 2
- **THEN** the skill records `decide` with text `docs-review never started (wave 2)`

### Requirement: Saved OpenSpec change missing on disk
When `verify-openspec` or `archive-openspec` finds the named change missing on disk, the failure message SHALL tell the user to merge the OpenSpec PR first when the plan has an `**OpenSpec-Saved:**` line.

#### Scenario: Unmerged OpenSpec PR
- **WHEN** the plan has `**OpenSpec-Saved:**` and `openspec/changes/<n>/` is missing
- **THEN** `verify-openspec` fails with a message that says to merge the OpenSpec PR (branch `openspec/<n>`) first

### Requirement: Step lists run after each step
After each completed step, ship SHALL run the list of that step in its main session with `instructions-next` and `instruction-record`, then go to the next step.

```mermaid
sequenceDiagram
  participant S as ship skill
  participant T as ship_state
  S->>T: complete-step
  loop until none
    S->>T: instructions-next
    T-->>S: record
    S->>T: instruction-record
  end
  S->>S: next step
```

#### Scenario: Commit-check completes the step
- **WHEN** `commit-check` returns `stepCompleted: true`
- **THEN** ship prints each push warning and runs the commit list

#### Scenario: Commit-fixes did not run
- **WHEN** received-review collects no finding
- **THEN** ship marks each commit-fixes record `not run` with `step did not run`

### Requirement: End list
After the last step, ship SHALL run the `ship` list before the report, and SHALL print the instruction summary in the final summary.

#### Scenario: All steps done
- **WHEN** every step completes
- **THEN** the `ship` list runs, then the report, cleanup and summary

### Requirement: Dispatch flags
Ship SHALL pass `--no-instructions` on each skill dispatch, and SHALL pass `--push` only on the commit and commit-fixes dispatches.

#### Scenario: Verify-pipeline fix commit
- **WHEN** verify-pipeline returns `fix-applied`
- **THEN** ship dispatches commit with `--auto --no-instructions` and no `--push`

### Requirement: Resume runs open lists
On `--resume`, ship SHALL run the open records of each completed step, the commit-fixes records when received-review is completed, then continue.

#### Scenario: Stop during a list
- **WHEN** the run stopped with `pr #2` running
- **THEN** the resume marks `pr #2` failed with `result not recorded, not run again` and runs the rest

### Requirement: Copilot overview in the decide entry
The skill SHALL record the await-remote-review verdict with the `decide` text `verdict: <ext.verdict>; overview: <ext.overview, or none when absent or empty>`.

#### Scenario: Clean Copilot review
- **WHEN** the poll returns `done` with `ext.verdict: approved-clean` and `ext.overview: approval-recommended`
- **THEN** the skill records `verdict: approved-clean; overview: approval-recommended` and proceeds

#### Scenario: No overview
- **WHEN** the poll returns `done` with `ext.verdict: actionable` and `ext.overview: ""`
- **THEN** the skill records `verdict: actionable; overview: none`

### Requirement: Copilot closer-look note
When the poll returns `ext.overview: needs-closer-look`, the skill SHALL print `Copilot asks for a closer human look (🔵).` before the received-review dispatch. It SHALL NOT add that line to the dispatch prompt: received-review reads `overview` from `received_review_verify`. The verdict routes do not change.

#### Scenario: Closer look
- **WHEN** the await-remote-review poll returns `done` with `ext.verdict: actionable` and `ext.overview: needs-closer-look`
- **THEN** the skill prints `Copilot asks for a closer human look (🔵).`
- **AND** dispatches `received-review` with `--pr <N>` and without that line in the prompt

### Requirement: Archive commit in archive-openspec
After `openspec archive` exits 0, the `archive-openspec` step SHALL stage the archive paths with no glob: `openspec/changes/<change>` with `git rm -r --cached --ignore-unmatch`, then the archive folder `openspec/changes/archive/<name>` and each `openspec/specs/<capability>` folder of the change with `git add -A`. It SHALL commit them through the commit skill and complete the step with the result `archived, commit <sha>`.

#### Scenario: Normal archive
- **WHEN** `openspec archive` exits 0 and the commit Agent returns a `- sha:` bullet
- **THEN** the step completes with the result `archived, commit <sha>`

#### Scenario: Commit fails
- **WHEN** the commit Agent returns an error or no sha
- **THEN** the step fails with `archive commit failed — <error>`

#### Scenario: Resume with an uncommitted archive
- **WHEN** a resume finds the change archived and the archive paths dirty
- **THEN** the step stages and commits them

#### Scenario: Untracked draft of another change
- **WHEN** `openspec/changes/other-change/` has untracked files
- **THEN** the archive commit does not include them

### Requirement: Archive guard in archive-openspec
Before the archive, the `archive-openspec` step SHALL check that no tracked edit is open outside `.sdlc-v2/` and the archive paths, because the commit skill commits every tracked change.

#### Scenario: Tracked edit outside the archive paths
- **WHEN** a tracked file outside the archive paths has an uncommitted edit
- **THEN** the step fails with `archive precheck failed` before the archive

### Requirement: Wait between poll probes
Between two `poll_await` probes, the ship skill SHALL call `ship_state` `wait` with `min(interval_seconds + 30, 3600)` seconds, then run the sleep in the background and end the turn. It SHALL NOT use a foreground `sleep` or `gh pr checks --watch`.

#### Scenario: Pending poll
- **WHEN** `poll_await` returns `pending` with `interval_seconds` 60
- **THEN** the skill calls `ship_state({action:"wait", step:"verify-pipeline", detail:{seconds:90}})`
- **AND** starts `sleep 60` in the background

#### Scenario: Background worker
- **WHEN** a step ends its turn while a background Agent runs
- **THEN** the skill first calls `ship_state` `wait` with `detail.seconds` 900

### Requirement: Approved PR draft dispatch
When the user approved a PR title and body in the session, the ship skill SHALL pass them to the pr Agent in an `Approved PR draft (publish unchanged):` block.

#### Scenario: Approved draft
- **WHEN** the user approved a title and body before the pr step
- **THEN** the pr dispatch prompt holds the block with that title and body

#### Scenario: New session
- **WHEN** the pr step runs on resume in a new session
- **THEN** the pr dispatch prompt has no block

### Requirement: Short report print
At the report step, the ship skill SHALL print the one-line `display` and the `path` of the report result, and SHALL print deferred follow-ups by `title`.

#### Scenario: Written report
- **WHEN** `report` returns `written: true`
- **THEN** the skill prints the summary line, then the report path

### Requirement: Run card in every client
The ship skill SHALL show the start card before the first pipeline step in every client. The `dashboard_card` tool decides if the client can show the card. In a client with no card, the skill SHALL print the `text` field at each card point and SHALL keep the card points.

#### Scenario: Ship start
- **WHEN** `/sdlc:ship` runs past the confirmation
- **THEN** the skill calls `dashboard_card` with `runId`

#### Scenario: Client shows no card
- **WHEN** the `next` of a card result starts with `This client shows no card`
- **THEN** the skill prints the `text` field unchanged, in a code block
- **AND** the skill calls `dashboard_card` again at the next card point of this run, the end card included

### Requirement: Run panel in T3 Code only
When `ship_prepare` returns `t3ThreadId`, the ship skill SHALL open the run panel before the start card. The skill MUST NOT open the run panel when `t3ThreadId` is absent. Outside T3 Code, the skill prints a dashboard link only by the rule of the text card.

#### Scenario: Ship start in a T3 thread
- **WHEN** `/sdlc:ship` runs and `ship_prepare` returns `t3ThreadId`
- **THEN** the skill calls `dashboard` `ensure` with `open` true and `runId`
- **AND** it calls `preview_open` with `previewUrl`
- **AND** it calls `dashboard_card` with `runId`

#### Scenario: Outside T3 Code
- **WHEN** `ship_prepare` returns no `t3ThreadId`
- **THEN** the skill makes no panel call
- **AND** it calls `dashboard_card` with `runId`

#### Scenario: Resume and other modes
- **WHEN** the flag is `--resume`, `--dry-run`, `--gc` or `--init-config`
- **THEN** the skill makes no card call

### Requirement: End card
At each exit after the start card, the ship skill SHALL call `dashboard_card` with `runId` and `final` true, in every client.

#### Scenario: Ship ends
- **WHEN** the pipeline ends, completed or failed
- **THEN** the skill calls `dashboard_card` with `final` true

#### Scenario: Context compaction
- **WHEN** `runId` is not in context and the skill cannot tell that it started the run
- **THEN** the skill skips the end card

### Requirement: Panel and card failures never stop ship
A failed panel or card call MUST NOT stop the run. The skill SHALL print one warning line at the first card error of the run and nothing at a later card error.

#### Scenario: Card fails
- **WHEN** `dashboard_card` returns an error for the first time in the run
- **THEN** the skill prints `Warning: run card not shown — ` and the first line of the error, at most 200 characters, in an inline code span
- **AND** the pipeline continues

#### Scenario: Card fails again
- **WHEN** `dashboard_card` returns an error and an earlier card call of the run failed
- **THEN** the skill prints no warning
- **AND** the pipeline continues

### Requirement: Dashboard link fallback in ship
When a card `next` tells the skill to call `dashboard` `ensure`, the ship skill SHALL call it at most once in the run, with `runId` and no `open`. The skill MUST NOT open a browser. When the card result has `dashboardUrl`, the text block already ends with the link, so the skill SHALL make no ensure call and print no second `Dashboard:` line.

#### Scenario: Ensure succeeds
- **WHEN** the card `next` names `dashboard({action:"ensure"` and no ensure ran in this run
- **THEN** the skill calls `dashboard` `ensure` with `runId`
- **AND** it prints `Dashboard: <url>#<runId>`

#### Scenario: Server already runs
- **WHEN** the card result has `dashboardUrl`
- **THEN** the skill makes no ensure call and prints no `Dashboard:` line after the text block

#### Scenario: Ensure fails
- **WHEN** `dashboard` `ensure` returns an error
- **THEN** the skill prints `Warning: dashboard not started — ` and the first line of the error, at most 200 characters, with a token, key or password in it replaced by `***`
- **AND** the skill makes no more ensure calls in this run

#### Scenario: Resumed run
- **WHEN** the flag is `--resume`
- **THEN** the skill prints `Run card: not shown on a resumed run.`

### Requirement: Release intent off in ship
When `releaseIntentMode` is `"off"` (from `ship_prepare`, or from the state file on `--resume`), the skill SHALL skip the release level gate with no line of its own and SHALL tell the `pr` Agent to send no release fields and no `skipReleaseCheck`. On `--resume`, a state with no `releaseIntentMode` key counts as `"ask"`. A resumed run does not read the config again: a change of `[pr] releaseIntent` takes effect on the next fresh run.

#### Scenario: Resume with release intent off
- **WHEN** the user runs `/sdlc:ship --resume`
- **AND** the state has `releaseIntentMode: "off"`
- **THEN** the `pr` step is dispatched with no release fields

#### Scenario: Resume of an old state
- **WHEN** the user runs `/sdlc:ship --resume`
- **AND** the state has no `releaseIntentMode` key and `flags.bump` is `"minor"`
- **THEN** the `pr` step forwards `releaseLevel:"minor"` and `releaseSource:"config"`

#### Scenario: Release intent off
- **WHEN** `pr` is in `flags.steps`
- **AND** `ship_prepare` returns `releaseIntentMode: "off"`
- **THEN** no release-level prompt is shown

### Requirement: Plan file check at the start of a run
When `--plan <path>` is present and no entry mode is used, the ship skill SHALL call `validate({action: "plan_source", file: "<path>"})` after it reads the flags and before it makes a branch or calls `ship_prepare`. `--auto`, `--dry-run` and `--steps` SHALL NOT skip the check.

#### Scenario: Position of the check
- **WHEN** the user runs `/sdlc:ship --plan docs/plan.md` and the file is a plan
- **THEN** the skill calls `validate` with `plan_source` before the branch step and before `ship_prepare`

#### Scenario: No check
- **WHEN** the user runs `/sdlc:ship` with no `--plan`, or with `--resume`, `--gc` or `--init-config`
- **THEN** the skill does not call `validate` with `plan_source`

#### Scenario: Unfinished run of the branch
- **WHEN** the check stops and the branch has an unfinished ship run
- **THEN** the state of that run does not change

### Requirement: Result of the plan file check
The ship skill SHALL do the action of the table for each result of the plan file check, with no question to the user.

| Result | Action |
|---|---|
| `PS1` or `PS3` | print `message`, `fix` and `Run card: not shown, the run did not start.`, then stop |
| `PS2` | print `message`, then continue |
| no finding | print nothing, then continue |
| tool error | print the error, its Suggestion and `Run card: not shown, the run did not start.`, then stop |

#### Scenario: Topic file
- **WHEN** the user runs `/sdlc:ship --auto --plan .sdlc-v2/preplan/2026-12-12-a.md`
- **THEN** the skill prints the `PS1` message and fix and stops
- **AND** it makes no branch and no ship state file
- **AND** it asks no question

#### Scenario: Dry run
- **WHEN** the user runs `/sdlc:ship --dry-run --plan notes.md` and `notes.md` has no task heading
- **THEN** the skill prints the `PS3` message and fix and stops

#### Scenario: Plan file that cannot be read
- **WHEN** the file of `--plan` does not exist
- **THEN** the skill prints the `PS2` message and continues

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

### Requirement: Milestone card after execute, review and pr
In a run that this invocation started, after item 7d `complete-step` with success of the step `execute`, `review` or `pr`, the ship skill SHALL call `dashboard_card` with `runId` and `snapshot` true. No other step SHALL get a middle card. A resume SHALL make no milestone card call.

#### Scenario: Execute step succeeds
- **WHEN** the step `execute` completes with success
- **THEN** the skill calls `dashboard_card` with `runId` and `snapshot` true

#### Scenario: Commit step
- **WHEN** the step `commit` starts or ends
- **THEN** the skill makes no card call

#### Scenario: Step fails
- **WHEN** a step fails
- **THEN** the skill makes no milestone card call
- **AND** the end card follows the failure route

#### Scenario: Review completes a second time
- **WHEN** the user re-runs review and it completes with success again
- **THEN** the skill calls `dashboard_card` with `snapshot` true again

#### Scenario: Resume
- **WHEN** ship runs with `--resume` or an auto-detected resume
- **THEN** the skill makes no milestone card call
