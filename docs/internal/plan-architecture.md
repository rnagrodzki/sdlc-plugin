# Plan Skill Architecture

> **Verified against: sdlc v1.0.0**
>
> This document describes the internals of the `/plan` skill as implemented in
> the sdlc plugin. Every tool name, gate ID, format check, config key, and
> state marker was verified against source. For the user-facing skill
> definition, see [`plugins/sdlc/skills/plan/SKILL.md`](../../plugins/sdlc/skills/plan/SKILL.md).

---

## Component Inventory

### MCP Tools

Seven MCP tools are called directly by the plan skill pipeline.

| Tool | Registration | Purpose |
|------|-------------|---------|
| `plan_prepare` | `internal/tools/plan.go` `RegisterPlanTools` | Context detection, template resolution, OpenSpec validation, guardrail loading, lane/lens construction, complexity routing. Computes pending OpenSpec tasks.md ref stamps but never writes them — see [OpenSpec tasks.md Ref Stamping](#openspec-tasksmd-ref-stamping) |
| `plan_mark` | `internal/tools/plan.go` `RegisterPlanTools` | Write planIntegrity markers (`skillInvoked`, `plan-file`, `guardrailsEvaluated`, `critiqueRan`, `done`, `stopped`), append `guardrailResults`/`criticalDecisions`, upsert a `review-round` row, replace the `review-outcome` answers (`reviewOutcome`), or replace the `checkpoint` progress marker. A `review-outcome` call with a `stop` choice also stamps `stopped` in the same write. `stopped` and a `review-outcome` stop return `stopped` `{at, status}`. `checkpoint` also adds the first `{step, iteration, at}` of each step and iteration to the top-level `stepTimes` list (max 64). Every call also refreshes `data.planTiming` (run start to the plan file's last edit); `done` additionally appends a `history.RunRecord` to `.sdlc-v2/history/runs.jsonl` and returns the Step 7 `timing` report and a `next` text |
| `plan_explore_prepare` | `internal/tools/plan_explore.go` `RegisterPlanExploreTools` | Build standalone explore pack (git scope, OpenSpec paths, keyword grep, web-research signal, skill registry sample, recent plans) |
| `plan_support` | `internal/tools/plan_support.go` `RegisterPlanSupportTools` | Thirteen actions: `merge_results`, `material_snapshot`, `material_compare`, `openspec_appendix`, `openspec_instructions`, `openspec_stage`, `evidence_record`, `evidence_digest`, `evidence_get`, `preplan_context`, `preplan_check`, `preplan_write`, `verify_requirements_context` |
| `validate` | `internal/tools/validators.go` `RegisterValidateTools` | Twelve actions; the plan pipeline uses `plan_format` (PF1-PF15), `plan_style` and `plan_gates`; the ship and execute skills use `plan_source`. `ship_prepare`, and `wave-compute` and `init` of `execute_state`, do not call it: they use the same Go function, `classifyPlanSource`, and refuse the same files |
| `links_validate` | `internal/tools/links.go` `RegisterLinksTools` | URL extraction + HTTP validation with line tracking |
| `execute_state` | `internal/tools/execute_state.go` `RegisterExecuteStateTools` | Ledger operations (review skill; plan uses the evidence store instead — see [Evidence store and compaction recovery](#evidence-store-and-compaction-recovery)) |

Subagents dispatched by the plan skill may call additional tools (e.g., `Glob`,
`Read`, `Grep`) during their evaluation runs.

### Skill Files

Fourteen files in `plugins/sdlc/skills/plan/`:

| File | Role |
|------|------|
| `SKILL.md` | Skill definition (Steps 0-7 pipeline, dispatch instructions) |
| `plan-template-default.md` | Shipped default plan template (sections, discovery questions, verification patterns) |
| `plan-reviewer-prompt.md` | Plan review subagent template (Step 5 lens dispatch) |
| `plan-format-reference.md` | Plan document format specification (PF checks, contract rendering) |
| `state-format.md` | State file schema reference |
| `intake-verify-prompt.md` | Step 1 intake audit subagent prompt |
| `lane-static-structural-prompt.md` | static-structural lane prompt: G1, G2, G7 |
| `lane-content-coverage-prompt.md` | content-coverage lane prompt: G11, G16, G18-G21 |
| `lane-guardrail-compliance-prompt.md` | guardrail-compliance lane prompt: G14 |
| `g17-dimension-coverage-prompt.md` | dimension-coverage lane prompt: G17 (round 1 only) |
| `lane-style-compliance-prompt.md` | style-compliance lane prompt: G22 |
| `lens-architecture-prompt.md` | Step 5 architecture lens prompt |
| `lens-requirements-prompt.md` | Step 5 requirements lens prompt |
| `lens-risk-prompt.md` | Step 5 risk lens prompt |

### Config Surfaces

| Surface | File | Routing |
|---------|------|---------|
| `plan` section (guardrails, tasks) | `.sdlc-v2/config.toml` | `config.ProjectSections` (team-shared, committed) |
| `plan.tasks.requiredFields` | `.sdlc-v2/config.toml` | Array of field names for PF11 |
| `plan.tasks.contractShape` | `.sdlc-v2/config.toml` | Shape key for PF12 |
| `planStyle` section | `.sdlc-v2/local.toml` | `config.ProjectSections` routing: not a project section (per-developer, gitignored) |
| Plan template override | `.sdlc-v2/plan-template.md` | Detected by `plan_prepare` when `resolveTemplate: true` |
| Plans directory | `.claude/settings.json` `plansDirectory` | Claude Code native setting |

`PlanStyle` (alias of `commstyle.Style`) fields: `audience` (default
`"functional"`), `writingStandard` (default `"plain-language"`), `tone`
(default `"direct"`), `visualDensity` (default `"balanced"`), `language`
(default `"English"`), `technicalTerms`, `narrativeRules` and `instructions`
(default `[]`), plus the derived `limits`, `warnings`, and `writingGuide`.
Loaded by `loadPlanStyle` in `plan.go`, which calls `commstyle.FromSections`
on the `[style]` and `[planStyle]` config sections.

`PlanTasks` fields: `requiredFields` (default `[]`), `contractShape` (default
`"full"`). Loaded from `plan` config section's `tasks` sub-key.

### State System

State files live in `.sdlc-v2/runs/` with the naming pattern:

```
plan-<branchSlug>-<YYYYMMDDTHHmmssZ>.json
```

Branch slugs are computed by `state.SlugifyBranch`. The state package
(`internal/state/state.go`) provides `Init`, `Find`, and `Write`. Lifecycle
rules:

- **Prune-on-write:** When a new `plan-<branch>-*.json` is written, older
  state files for the same branch prefix are deleted — except a sibling
  `plan` run that is `done`, that was written in the last 24 hours
  (`state.PlanRunLiveWindow`), or that has a `sessionId` that differs from
  the writer's. A new run has no `sessionId` yet, so it keeps every stamped
  run. The run of a second plan session on the same branch is thus kept (see
  [Plan run lifetime](#plan-run-lifetime)).
- **Evaluate, don't delete:** The stop hook reads the state file once `done`
  is set and evaluates it, but no longer deletes it — deletion is owned by
  ship's `cleanup-pipeline` step or the GC TTL sweep below.
- **GC orphan sweep:** `internal/state/gc.go` deletes every state file of a
  dead branch regardless of age, and — for a live branch — a file only once
  it is both past the TTL **and** no longer the newest of its branch; this
  is what eventually claims a `done` plan run too, once the branch moves on
  (see [Plan run lifetime](#plan-run-lifetime)). `ship_state({action:
  "cleanup-pipeline"})` additionally removes a `done` plan run as soon as
  the ship report has read it, independently of GC's TTL/newest rule. It first
  copies the explorer summary into ship state `planExploreSummary` and the plan
  state `reviewRounds` into ship state `planReviewRounds`.

### Hooks

| Hook | Trigger | Handler | Effect |
|------|---------|---------|--------|
| `stop-plan-integrity` | `Stop` | `internal/hooks/stop_hooks.go` | Advisory check that all 5 planIntegrity markers were written. Gates on `done` marker before evaluating; never deletes the state file (see [Plan run lifetime](#plan-run-lifetime)). Falls back to transcript scanning when no state file found. The fallback warns only when both conditions are true: the last 64 KiB of the transcript hold "Plan mode is active", and the first 64 MiB hold no preplan marker (`<command-name>/sdlc:preplan</command-name>` or `"skill":"sdlc:preplan"`). A marker after the first 64 MiB does not stop the warning. A failed scan counts as no marker. Always ExitCode 0 (advisory). |
| `post-tool-validate` | `PostToolUse` on `Edit\|Write` | `internal/hooks/post_tool_validate.go` | Runs a validator after edits to plan files, `pr-template.md`, dimension files (`.md`), and `.sdlc-v2/config.toml`. The hook runs after the write, so the edit is already saved and stays on disk. A finding goes back to the model as a block reason (`{decision: "block", reason}`). Scope of each validator: a dimension file edit checks the whole `.sdlc-v2/review-dimensions` folder of the active worktree, so a finding in an untouched dimension file is reported too; a `pr-template.md` edit checks the template; a `.sdlc-v2/config.toml` edit checks the guardrails of `plan` and `execute` together, under the project root two folders above the edited file; a plan file edit checks that file. After an edit of a Copilot mirror `.github/instructions/<name>.instructions.md`, the hook adds a note only when `.sdlc-v2/review-dimensions/<name>.md` exists and the mirror has no valid marker line. The note never blocks. |
| `pipeline-continue` | `PostToolUse` on `Bash\|TodoWrite` | `internal/hooks/pipeline_continue.go` | Signals pipeline-aware hooks that a tool completed during an active pipeline |
| `stop-pipeline-continue` | `Stop` | `internal/hooks/stop_hooks.go` | Counterpart to `pipeline-continue`; fires on session stop during an active pipeline |
| `session-start` | `SessionStart` | `internal/hooks/session_start.go` | OpenSpec detection, version banner (`sdlc: v1.0.0 (plugin v1.0.0, …)`), version-match warning, skill count |

Hook definitions are registered in `plugins/sdlc/hooks/hooks.json`.

---

## Step-by-Step Flow

### Pipeline Overview

```mermaid
flowchart TD
    S0["Step 0 - Mode Detection and Setup"]
    S0 --> route{Complexity Routing}
    route -->|"full (0 or unknown files)"| S1
    route -->|"skip (1 file, normal mode)"| STOP["No plan needed"]
    route -->|"lightweight (1 file plan-mode, 2-3 files)"| S2
    route -->|"full (4+ files)"| S1

    S1["Step 1 - Discovery and Exploration"]
    S1 --> gate_a{"Gate A - Intake Audit"}
    gate_a -->|CRITICAL| BLOCK1["Block - surface to user"]
    gate_a -->|WARNING or PASS| S2

    S2["Step 2 - Decompose Into Tasks"]
    S2 --> S3

    S3["Step 3 - Lanes and Gate Checks"]
    S3 --> S4["Step 4 - Revise Plan From Findings"]
    S4 --> lw_check{Lightweight?}
    lw_check -->|yes| S6_5
    lw_check -->|no| S5

    S5["Step 5 - Multi-Lens Review"]
    S5 --> verdict{Verdict}
    verdict -->|Approved| S6_5
    verdict -->|Issues| S6["Step 6 - Apply Review Fixes"]
    S6 --> material{"Material change?"}
    material -->|yes| S3
    material -->|no| S5

    S6_5["Step 6.5 - Link Verification"]
    S6_5 --> link_ok{All OK?}
    link_ok -->|fail| CONCLUDE{Conclude question}
    link_ok -->|pass| S6_6

    S6_6["Step 6.6 - Format Validation"]
    S6_6 --> fmt_ok{All OK?}
    fmt_ok -->|fail| CONCLUDE
    fmt_ok -->|pass| S7["Step 7 - Handoff"]

    CONCLUDE -->|"Conclude (3 tries)"| FIX["Fix findings, run the same gate again"]
    FIX -->|from 6.5| link_ok
    FIX -->|from 6.6| fmt_ok
    CONCLUDE -->|Change more| S6_5
    CONCLUDE -->|Stop| STOPPED["plan_mark stopped, end"]
```

### Step 0: Mode Detection and Setup

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_prepare({resolveTemplate: true, runId, fileCount: N})`, `plan_mark({marker: "plan-file", runId, path: "..."})` |
| **Subagents** | None |
| **Plan sections written** | Template skeleton (header fields: Goal, Architecture, Source, Verification) via `skeletonMarkdown` + `headerMarkdown` |
| **Failure modes** | Missing `.sdlc-v2/config.toml`: benign fallback to defaults. Invalid OpenSpec change: `errors[]` populated, pipeline stops. |

`plan_prepare` returns the full context payload: OpenSpec info, guardrails,
style, tasks config, explore pack, template resolution, lanes, lens reviewers,
and dispatches. The `ComplexityRouting` object decides the pipeline mode:

```
fileCount ≤ 0  -> full       (file count unknown — defaulting to full pipeline)
fileCount 1    -> skip       (no plan; lightweight override → lightweight)
fileCount 2-3  -> lightweight (skip Step 1, skip Step 5)
fileCount 4+   -> full       (all steps)
```

The `plan_mark({marker: "skillInvoked"})` marker is auto-written by
`plan_prepare` itself. The `plan-file` marker is set explicitly after writing
the plan file.

#### OpenSpec tasks.md Ref Stamping

When the plan attaches to an OpenSpec change, each task line in
`openspec/changes/<name>/tasks.md` eventually carries an inline
`<!-- ref:... -->` comment linking it back to a plan task. That write is
**deferred out of the plan pipeline entirely**:

| Stage | Tool | What happens |
|-------|------|--------------|
| Plan | `plan_prepare` | `pendingTaskRefs` computes which task lines still lack a ref comment. Nothing is written. `openspecContext.tasksUpdated` is that **pending count**. |
| Execute | `execute_state({action: "init"})` | `stampTaskRefs` writes the ref comments for real, once the plan is approved. |

The split exists because `tasks.md` is git-tracked and the plan skill runs
under Claude Code plan mode, which must not modify tracked files.
`plan_prepare` does write — the plan state file and `<runId>.evidence/guardrails.md`,
both under gitignored `.sdlc-v2/runs/` — but never a tracked file, which is
what lets it stay `ReadOnly:true` in its MCP annotations (see
docs/internal/mcp-tool-annotations.md) and therefore callable in plan mode at all. A
call without `resume` or `resolveTemplate` also starts a new run and
best-effort deletes the evidence directories of older runs of the branch
that are not kept (not done, not written in the last 24 hours, and with no
`sessionId` that differs from the writer's). A new run has no `sessionId`
yet, so it keeps the evidence of every stamped run.

Two consequences worth knowing:

- **`tasksUpdated` is not a write count.** Reporting it as "N tasks updated"
  after `plan_prepare` is wrong — nothing has been updated yet.
- **The `**Source:** openspec/changes/<name>/` plan header is load-bearing.**
  `execute_state`'s init handler re-reads the plan file and matches that exact
  header (`openspecSourceRe`) to recover the change name; the resolved name is
  then run through `isSafeChangeName` before any path is built from it. A
  missing or reworded header means no stamp, silently.

Stamping is warning-only on every failure path — a standalone execute has no
plan file, and a non-OpenSpec plan is not an error. An unreadable plan file, or
a change whose `tasks.md` is absent, surfaces as an entry in init's
`warnings[]` rather than failing the run. `stampTaskRefs` is write-once and
idempotent: a line that already has a ref comment is skipped, and a run where
nothing is pending writes no file at all.

### Step 1: Discovery and Exploration

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_explore_prepare` (or inline `explorePack` from `plan_prepare`), `plan_support({action: "evidence_record"})` per dimension writer (running, then done), `plan_support({action: "evidence_record"})` once with the `topic-files` item when the requirements are preplan topic files (summary holds the count, body holds one `<path>\t<topic name>` line per file), `plan_support({action: "evidence_digest"})` (poll), and for a requirement that needs outside facts: one AskUserQuestion (none under `--auto`), `Skill(sdlc:research, "--caller plan:<runId> ...")` after the explorers, and `plan_support({action: "evidence_record"})` for the `RS<n>` item before the call (status `started`) and after the reply |
| **Subagents** | 3-7 dimension exploration subagents (parallel fan-out, one per dimension), then 1 intake-audit subagent (prompt: `intake-verify-prompt.md`, model from `intakeAuditDispatch`) |
| **Plan sections written** | None (discovery data feeds Step 2) |
| **Failure modes** | Intake audit returns CRITICAL findings: pipeline blocks, surfaces to user. Explore pack errors: degraded mode with partial context. Brief has zero `F-DIM-N` findings: falls back to inline exploration. Dimension writer stalled twice, or missing (dispatched but never recorded) twice, in `plan_support({action: "evidence_digest", expectedWriters: [...]})`'s `stalledWriters`/`missingWriters`: skipped with disclosure ("skipped — writer stalled twice" / "skipped — writer never recorded") in the brief's `## Zero-Finding Dimensions` section, and the pipeline force-progresses to CRITIQUE. |

The explore pack gathers: git scope (diff stats, branch info), OpenSpec paths,
keyword grep results, web-research signal, skill registry sample, and recent
plan files.

**Dimension fan-out:** The orchestrator derives 3-7 task-specific dimensions
(code, web, or hybrid) from the user prompt, scope hints, and OpenSpec
context. One `Agent` subagent is dispatched per dimension, all in a single
message with `run_in_background: true`. Each dimension writer records its
findings with `plan_support({action: "evidence_record", writerId: "explore-<slugified-dimension-name>", items: [{id: "F-<slug>-<n>", summary, ref, body}, ...]})`,
written to `<runId>.evidence/<writerId>.json` (see
[Evidence store and compaction recovery](#evidence-store-and-compaction-recovery)).
The orchestrator polls via `plan_support({action: "evidence_digest", statusOnly: true})`,
passing the accumulated `expectedWriters` list, roughly every 60 seconds until
every dispatched writer shows `done`, then compiles a discovery brief.
Stalled or missing writers are given one extra poll cycle before the
orchestrator force-progresses past them with disclosure.

`plan_support`'s evidence actions (`evidence_record`, `evidence_digest`,
`evidence_get`) track dimension writer lifecycle and let the orchestrator
recover in-progress findings after a context compaction.

### Step 2: Decompose Into Tasks

| Aspect | Detail |
|--------|--------|
| **Tools called** | `validate({action: "plan_format", final: false})` (the format pre-check at the end of the step) |
| **Subagents** | None |
| **Plan sections written** | `## Task N` sections with metadata: Complexity, Risk, Depends on, Verify, Files, Contract, Acceptance Criteria, Notes |
| **Failure modes** | None (author-driven step). A format finding that is left after the pre-check does not stop the step |

The orchestrator decomposes the goal into numbered tasks using the template
structure from `plan_prepare.template.sections` and the context from Step 1.

At the end of Step 2, the orchestrator runs the format pre-check as a loop:
it calls `validate({action: "plan_format", final: false})`, fixes each
finding in the plan file, then calls it again. The loop makes at most 3
calls. The call passes the active template path, except for a lightweight
plan. A finding that is left stays until the Step 6.6 format gate. Then the
orchestrator goes to Step 3.

### Step 3: Lanes and Gate Checks

| Aspect | Detail |
|--------|--------|
| **Tools called** | `validate({action: "plan_gates", file: planFilePath})` (the `go-gates` gate check, sent in the lane fan-out message), `plan_support({action: "merge_results"})`, `plan_support({action: "evidence_record"})` (`main` item `S3-guardrail-findings`: the `{id, gateId}` of each `G14` and `G22` issue from `allIssues`, without the synthetic lane issues, read by the round 1 review record), `plan_mark({marker: "guardrailsEvaluated", runId})`, `plan_mark({marker: "critiqueRan", runId})` |
| **Subagents** | 5 lane subagents and the `validate plan_gates` call in a single message, after the inline check of G5, G6, G13 and G15 (see [Fan-Out Architecture](#step-3-lane-and-gate-check-fan-out)) |
| **Plan sections written** | None (findings stored for Step 4) |
| **Failure modes** | Lane failure, or a lane not returned after its retry: the lane is recorded with `status: "fail"` and a blocking synthetic issue (every lane except dimension-coverage, and the go-gates entry). `merge_results` lists it in `laneFailures` and sets the merged status to `Issues Found`. A dimension-coverage failure alone is advisory. Session stops during Step 3: critique markers are not set and the stop hook warns. The resume path dispatches the lanes again. |

All lanes and the `plan_gates` call run in parallel. Each lane evaluates its assigned gates against
the plan file and returns structured findings. `merge_results` deduplicates
issues, checks for coverage gaps (missing gate IDs), and produces a merged
status. The two once-per-run markers (`guardrailsEvaluated`, `critiqueRan`)
are set after the merge barrier.

### Step 4: Revise Plan From Findings

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_support({action: "openspec_appendix"})` (conditional) |
| **Subagents** | None |
| **Plan sections written** | Fixes applied to existing task sections, `## OpenSpec Appendix` (conditional) |
| **Failure modes** | None (author-driven revision) |

The orchestrator applies gate findings from Step 3 to the plan. If
`openspecContext` is non-null, `openspec_appendix` generates a markdown
appendix mapping OpenSpec requirements to plan tasks.

### Step 5: Multi-Lens Review

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_support({action: "merge_results"})`; `plan_mark({marker: "review-round", runId})` when the round is Approved; merged re-dispatch only: `validate({action: "plan_gates", file: planFilePath})` in the dispatch message |
| **Subagents** | 3 lens reviewers dispatched in a single message for plans with 8 or more tasks, else 1 reviewer, both on the opposite model (see [Fan-Out Architecture](#step-5-lens-review)) |
| **Plan sections written** | `## Verification Scorecard` (regenerated after each lens merge iteration) |
| **Failure modes** | All lenses approve: proceed to Step 6.5. Lens or reviewer not returned after its retry: the orchestrator does that review inline from the same filled prompt and records it as `<writerId>-inline-fallback`. Round `reviewLoop.maxRounds` (5) ends with blocking issues: Step 6 runs its fix pass, then asks one AskUserQuestion question per open finding (`accepted` / `rejected` / `stop`, 4 per call) and stores the answers with `plan_mark({marker: "review-outcome", runId})`. No 6th round starts. |

Skipped in `lightweight` mode. For a plan with 8 or more tasks, three lens reviewers (architecture,
requirements, risk) evaluate the plan independently. Results merge through
`plan_support.merge_results`. After each merge, the `## Verification
Scorecard` section is assembled and written (or regenerated) in the plan file.
If round `reviewLoop.maxRounds` (5) ends with blocking issues, Step 6 runs
its fix pass and records the round. It then asks about each open finding
(a blocking issue that the last fix pass did not fix): `accepted`,
`rejected`, or `stop`. It stores the answers with `plan_mark` `review-outcome`
and follows the returned `next`. The plan is handed off only when no answer
is `stop`; each `accepted` finding gets a `## Deviations & assumptions` row.
A `stop` answer ends the run with no hand-off (harden is offered in
interactive mode). With 0 open findings, the skill asks nothing and goes on
to Step 6.5. With more than 200 open findings, or when AskUserQuestion is
unavailable, it asks nothing and stops with no hand-off.

### Step 6: Apply Review Fixes

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_support({action: "material_snapshot"})`, `plan_support({action: "material_compare"})`, `plan_mark({marker: "review-round", runId})` (every round); for a `Gate check go-gates failed` issue: `validate({action: "plan_gates", file: planFilePath})` once more; last round with open findings only: `plan_mark({marker: "review-outcome", runId})`; Create flow only, at the end of the step: `plan_support({action: "openspec_instructions"})`, `plan_support({action: "openspec_stage"})` (see [OpenSpec staging](#openspec-staging)) |
| **Subagents** | None |
| **Plan sections written** | Fixes applied to task sections; Create flow only: `**OpenSpec-Create:**` header line replaced by `**OpenSpec-Staging:**`, `## OpenSpec Appendix` body replaced by the staged-file traceability table |
| **Failure modes** | Material change detected: the next round runs the merged dispatch from Step 5 (lanes, gate checks and lenses). Non-material change: Step 5 dispatches the lenses only. |

Before applying fixes, a `material_snapshot` captures 7 structural dimensions
of the plan, writes them to a temp file (`sdlc-plan-snapshot-*/snapshot.json`)
and returns its `snapshotPath`. After fixes, `material_compare` reads that
`snapshotPath` back and compares it against the current plan. A material
change makes the next Step 5 round a merged dispatch (lanes, gate checks and
lenses); a non-material change re-dispatches only the Step 5 lenses.

The 7 snapshot dimensions (`PlanSnapshot` type in `plan_support.go`):
`taskCount`, `deviationsRows`, `filesSet`, `contracts`, `dependsOn`,
`keyDecisions`, `openspecTaskMapping`.

### Step 6.5: Link Verification

| Aspect | Detail |
|--------|--------|
| **Tools called** | `links_validate({path: planFilePath})` |
| **Subagents** | None |
| **Plan sections written** | None |
| **Failure modes** | Broken URLs found: **blocking** -- pipeline stops and surfaces URLs to user. |

### Step 6.6: Format Validation

| Aspect | Detail |
|--------|--------|
| **Tools called** | `validate({action: "plan_format", path: planFilePath, final: true})` |
| **Subagents** | None |
| **Plan sections written** | None |
| **Failure modes** | PF check failures: **blocking** -- pipeline stops and surfaces findings to user. |

The `final: true` flag enables PF9 (Verification Scorecard) and PF10
(template-required sections) checks that only apply to the finished plan.

### Step 7: Handoff

| Aspect | Detail |
|--------|--------|
| **Tools called** | `plan_mark({marker: "done", runId})`, which returns the `timing` report that Step 7 prints (see [Step 7 timing report](#step-7-timing-report)); `learnings_log({action: "append"})` (writes one item file); `plan_support({action: "evidence_get", ids: ["topic-files"]})` and then `plan_support({action: "preplan_write", topicStatus: "planned", planFile})` once for each topic file, before `plan_mark` |
| **Subagents** | None |
| **Plan sections written** | None (Scorecard already written in Step 5) |
| **Failure modes** | A failed `preplan_write` mark prints `Warning: topic <topic> not marked planned — <error text>.` and the recovery text of the error, and the run continues. A missing `topic-files` record prints `Topic files not marked planned: no topic-files record.`. A failed `evidence_get` prints `Topic files not marked planned: the topic-files record was not read — <error text>.`. Both skip the marks and continue to `done`. Each value from a file or a tool result is printed as data: in a code span, at most 200 characters, with secrets replaced by `***`. |

The orchestrator writes one failure log entry and hands off the finalized plan to the user
or to the `/execute` skill. The next commit in the worktree includes the entry. The Verification Scorecard was already written
during Step 5's lens-merge iterations. When the plan file header has an
`**OpenSpec-Staging:**` line, the hand-off menu also offers `openspec-save`
(`/sdlc:openspec-save --plan <path>`). It saves the change as its own PR first.

#### Step 7 timing report

`plan_mark({marker: "done", runId})` builds the report in
`internal/tools/plan_timing.go` and returns it in `timing`. Step 7 prints
`timing` verbatim, then each `warnings` line. `timing` always holds the
report. All times are wall clock, UTC.

| Line | Start | End | Unit | Left out |
|------|-------|-----|------|----------|
| `Total` | `planIntegrity.skillInvoked` | the `done` stamp | minutes | nothing: it includes the time the user spends answering questions |
| `Steps` | each step: its entry in `stepTimes` (the first checkpoint of that step and iteration); Step 0: `skillInvoked` | the next ordered `stepTimes` entry; the last step: the `done` stamp; Step 0: its own entry | minutes | an entry with a time before the entry before it (shown as `unknown`) |
| `Slowest agents` | the writer file's `startedAt` (first `evidence_record` write) | the writer file's `updatedAt` (last write) | minutes and seconds | writer `main`, a writer still `running`, a writer with no `startedAt`; the gate checks are not writers. Only the 3 longest are shown |

A step label is `<step>`, or `<step> r<iteration>` from iteration 1. Example:

```
Step 7: Timing (wall clock, UTC)
  Total: 42m (2026-05-09T13:30:00Z to 2026-05-09T14:12:00Z)
  Steps: 0 2m · 1 9m · 2 6m · 3 r1 7m · 4 r1 5m · 5 r1 8m · 6 r1 4m · 7 1m
  Slowest agents: lane-content-coverage-r1 6m 12s · explore-api 4m 3s · lens-risk-r1 3m 40s
```

- Absent or bad data prints `unknown` in its own line. A state file from
  before the upgrade has no `stepTimes` key (`Steps: unknown`), and a writer
  file from before the upgrade has no `startedAt` (the writer does not rank).
- `Slowest agents: none` means no writer ranks. `Slowest agents: unknown`
  means the evidence folder could not be listed.
- When `stepTimes` holds 64 entries (the limit), the report adds the line
  `Steps: first 64 checkpoints only`.
- Each skipped `stepTimes` entry or writer file, and an evidence folder that
  cannot be listed, adds one `warnings` line. The `done` call still returns ok.
- `Total` is not `planTiming.durationMs`: that window ends at the plan file's
  last edit (see [Plan run lifetime](#plan-run-lifetime)).

### OpenSpec staging

Plan mode must not write to tracked files (see **OpenSpec tasks.md Ref
Stamping** above). The **Create OpenSpec change** path records the choice in
Step 0 and authors the whole change (proposal, delta specs, tasks, design)
from the reviewed plan at the end of Step 6, and again after handoff feedback.
`internal/openspec/stage.go` and `internal/openspec/materialize.go` split
that into an authoring phase (plan mode, gitignored) and a materialize phase
(the first tracked-file write, deferred to the next run's start).

**Header lifecycle — three plan-file header lines, in four phases:**

| Phase | When | Header line in the plan file | `## OpenSpec Appendix` body |
|-------|------|------------------------------|-----------------------------|
| Create chosen | Step 0 (OpenSpec gate check) | `**OpenSpec-Create:** <changeName>` (with `**Source:** openspec/changes/<changeName>/`) | `[TBD — authored at the end of Step 6]` (written in Step 4) |
| Staged | End of Step 6 (**Create-flow authoring**), after `openspec_stage` returns `valid: true` | `**OpenSpec-Staging:** .sdlc-v2/openspec-staging/<changeName>/` replaces `**OpenSpec-Create:**` | Staged-file traceability table |
| Re-staged | Step 7, when the user rejects `ExitPlanMode` with feedback | `**OpenSpec-Staging:**` kept | Table rebuilt from the new files |
| Saved | `/sdlc:openspec-save` (tool `openspec_save`), after the plan hand-off | `**OpenSpec-Saved:** openspec/changes/<changeName>/ (branch openspec/<changeName>)` replaces `**OpenSpec-Staging:**` | Unchanged |

`**OpenSpec-Create:**` marks a run where authoring has not finished yet. A
resume that finds it at checkpoint `6.5` or later runs **Create-flow
authoring** once before it continues. Only `**OpenSpec-Staging:**` is read
by materialize. `openspec_save` rewrites that line to `**OpenSpec-Saved:**`,
so a later ship or execute start materializes nothing.

**Authoring — `plan_support`'s `openspec_instructions`/`openspec_stage`
actions, both plan-mode safe, run by Create-flow authoring at the end of
Step 6 (and again on a Step 7 reject with feedback):**

1. `plan_support({action: "openspec_instructions", changeName})`
   (`openspec.PrepareInstructions`) resolves the artifact list and
   per-artifact authoring guidance (template, instruction, context, rules)
   for `changeName`. It never touches the real repo: it copies
   `openspec/config.yaml` into a throwaway folder under `.sdlc-v2/scratch/`, runs `openspec
   new change <changeName>` there, and asks the CLI about that temp change.
2. The skill authors each artifact's content, following the returned
   guidance and the plan's guardrails.
3. `plan_support({action: "openspec_stage", changeName, files, planPath})`
   (`openspec.Stage`) validates every file's path against the artifact
   `outputPath` glob patterns the CLI reports for a temp change (e.g.
   `specs/**/*.md`, where `**` matches zero or more whole path segments),
   rejecting any path that matches none of them, is absolute, contains
   `..`/`.` segments, or repeats.
   It also refuses the call, before any write, when the `stage.json` of
   the change names another `planPath`: a second plan session that picks
   the same change name cannot replace the staging of the first when both
   calls pass a `planPath`. The skill then picks a new change name and
   retries; a refused call does not count toward its 5-call cap, and it
   stops after 3 refusals.
   On success it replaces the whole
   `<main-worktree>/.sdlc-v2/openspec-staging/<changeName>/` directory
   (gitignored) with the new files, writes a `stage.json` manifest
   (`change`, `schema`, `planPath`, each file's `path` + SHA-256, and
   `validatedAt` once validation passes), and runs `openspec validate
   <changeName> --strict` against a temp copy of the staged change and of
   the current spec of each capability that the change has a delta for, so a
   MODIFIED delta gets the same check as at ship. A failed
   validation is not an error — the result carries `valid: false` and the
   CLI output, `stage.json` keeps no `validatedAt`, and the skill can fix
   the artifacts and re-stage.
   An older plugin staged under the active worktree. Materialize reads that
   folder only when the main folder and the change folder are both missing.
4. When `openspec_stage` returns `valid: true`, the skill replaces the
   plan's `**OpenSpec-Create:** <changeName>` header line with
   `**OpenSpec-Staging:** .sdlc-v2/openspec-staging/<changeName>/` (or keeps
   that line when it is already there) and rewrites the `## OpenSpec
   Appendix` body. The `**OpenSpec-Staging:**` header records the staging
   dir so a later run can find it (`openspec.StagedChangeFromPlan`
   regex-matches that exact header to recover the change name).

**Materialize — `openspec.Materialize`, called by `execute_state`'s `init`
action and by `ship_prepare`, before any other state is written:**

Reads the plan's `**OpenSpec-Staging:**` header (a no-op, nil-error return
when the plan has none) and applies the first matching rule:

| Target `openspec/changes/<name>/` | Staging dir | Result |
|---|---|---|
| missing | missing | error — nothing to materialize from. When the main worktree is not the active worktree, `Materialize` first looks for the staging dir under the active worktree (an older plugin staged there) and uses it as the staging dir; the error is raised only when that dir is missing too, and it names both paths. |
| exists | missing | no-op — already materialized (`"already"`) |
| exists | exists, every staged file's SHA-256 matches the target | staging dir deleted; no-op (`"already"`) |
| exists | exists, any file differs from staging | error — the existing target is never overwritten |
| missing | exists | `openspec new change <name>` for real, copy every staged file in, `openspec validate <name> --strict`, `git add openspec/changes/<name>/`, delete the staging dir (`"created"`) |

Before that last row runs, every staged file's current SHA-256 is re-checked
against `stage.json` — a hand-edit after validation aborts materialize
instead of committing an unvalidated file. A validation or `git add`
failure removes the half-created target directory and leaves the staging
dir untouched, so the next run start can retry. `.openspec.yaml` (the
per-change metadata file `openspec new change` itself creates) is never
part of `stage.json` and is never overwritten by materialize.

### Guardrails and OpenSpec

| Path | Before | After |
|---|---|---|
| Guardrails vs new OpenSpec change (Create) | guardrails unseen while authoring; Step 3 lane rewrites tasks; staged `tasks.md` stays stale | authoring runs at the end of Step 6 from the reviewed plan; `openspec_instructions` returns `guardrails`; authoring follows them; all files are staged again after handoff feedback |
| Guardrails vs existing change (`--spec`) | Gate A audits proposal/specs/tasks/design without guardrails | Gate A gets `{GUARDRAILS}`; conflicts become `## Intake Audit Caveats` before decomposition |

---

## Fan-Out Architecture

### Step 1: Dimension Exploration Fan-Out

The orchestrator derives 3-7 dimensions from the user prompt, scope hints, and
OpenSpec context. Each dimension has a type (`code`, `web`, or `hybrid`) and a
model assignment. One `Agent` subagent is dispatched per dimension in a single
message, all with `run_in_background: true`.

Each writer explores its dimension independently (codebase reads for `code`,
web research for `web`, both for `hybrid`) and records findings with
`plan_support({action: "evidence_record", writerId: "explore-<slug>", items: [...]})`,
written to `<runId>.evidence/<writerId>.json`. The orchestrator polls
`plan_support({action: "evidence_digest", statusOnly: true})` until all
writers complete or stall. Results are compiled into a discovery brief that,
once it passes validation, is stored with
`plan_support({action: "evidence_record", writerId: "main", brief: "<markdown>"})`
at `<runId>.evidence/brief.md` and feeds Step 2's decomposition.

A brief that contains zero `F-DIM-N` finding IDs triggers a fallback to inline
exploration; the brief is never stored (only a brief that passes validation
is written), and the writer evidence files stay in `<runId>.evidence/` until
ship's `cleanup-pipeline` step (only when the stamp landed and the ship report
file exists) or the GC TTL sweep removes the whole directory.

### Step 3: Lane and Gate-Check Fan-Out

Five lane subagents and one `validate plan_gates` call are dispatched in a single message, in the
foreground, each with its filled prompt inline. Each lane
runs independently with its own model and prompt template. All must complete
before the merge barrier. A lane has no timeout: the foreground call returns
when the agent ends.

The same dispatch rules apply to lanes, lenses, the reviewer and Gate A:

- The filled prompt goes inline in the `Agent` call. The orchestrator never
  writes a prompt to a file. It never sends a prompt that tells the agent to
  read its instructions from a file.
- The orchestrator does not poll `evidence_digest` or the evidence directory.
  The text that the `Agent` call returns is the result.
- A transient dispatch failure (an Agent tool error, a timeout, an empty
  return, or a permission denial that is not a user answer) gets one more
  send. A user denial is terminal. A transient failure on the second send is
  terminal too. A writer with a terminal failure is "not returned".
- A lane that is not returned gets a synthetic `laneResults` entry with
  `status: "fail"` and one blocking issue `Lane <name> not returned — <failure>`.
  The entry counts as collected, so the merge and the JOIN barriers go on.
  Every failed entry, except the dimension-coverage entry, carries such a blocking issue. Step 4
  sends the lane again one time (not after a user denial). When the lane
  still fails, Step 4 adds a `## Deviations & assumptions` row and continues.
- A lens, the reviewer or Gate A that is not returned is reviewed inline from
  the same filled prompt. The orchestrator records the text as the `main`
  item `<writerId>-inline-fallback`.
- After each merge, the orchestrator writes the `main` item `dispatch-status`
  (failed, not-returned and skipped lanes, inline fallbacks, explorers that
  were not stopped). Step 7 reads it and prints `unknown` when it is absent.

```mermaid
sequenceDiagram
    participant O as Orchestrator
    participant V as validate plan_gates
    participant SS as static-structural
    participant CC as content-coverage
    participant GC as guardrail-compliance
    participant DC as dimension-coverage
    participant SC as style-compliance
    participant PS as plan_support
    participant PM as plan_mark

    Note over O: Inline check of G5, G6, G13, G15
    O->>V: plan_gates(file)
    O->>SS: dispatch (haiku)
    O->>CC: dispatch (sonnet)
    O->>GC: dispatch (sonnet)
    O->>DC: dispatch (sonnet, round 1 only)
    O->>SC: dispatch (sonnet)
    Note over O,SC: All lanes and plan_gates in one message

    V-->>O: findings (G3, G4, G8, G9, G10, G12, G18 floor)
    SS-->>O: {gateIds, issues, passes}
    CC-->>O: {gateIds, issues, passes}
    GC-->>O: {gateIds, issues, guardrailCompliancePayload}
    DC-->>O: {gateIds, findings}
    SC-->>O: {gateIds, issues, passes}

    O->>PS: merge_results(laneResults incl. go-gates and inline-checks, expectedGates)
    PS-->>O: {allIssues, coverageGaps, mergedStatus}

    Note over O,PM: JOIN barrier (once-per-run)
    O->>PM: plan_mark("guardrailsEvaluated")
    O->>PM: plan_mark("critiqueRan")
```

Lane prompt templates are filled with variables from the `plan_prepare`
payload. Each lane receives the plan file path, format reference path, and
lane-specific context (e.g., `{GUARDRAILS_FILE}` for the static-structural, content-coverage and guardrail-compliance lanes,
`{DIMENSIONS_DIR}` and `{COPILOT_DIR}` for the dimension-coverage lane).

### Step 5: Lens Review

For a plan with 8 or more tasks, three lens reviewers run in parallel. A smaller plan gets one reviewer. Both use the opposite model. Each uses the
`plan-reviewer-prompt.md` template with lens-specific focus categories.

```mermaid
sequenceDiagram
    participant O as Orchestrator
    participant A as Lens architecture
    participant R as Lens requirements
    participant K as Lens risk
    participant PS as plan_support

    loop Max 5 iterations (reviewLoop.maxRounds)
        O->>A: dispatch (opposite model)
        O->>R: dispatch (opposite model)
        O->>K: dispatch (opposite model)
        Note over O,K: Await barrier - all 3 lenses

        A-->>O: {issues, recommendations}
        R-->>O: {issues, recommendations}
        K-->>O: {issues, recommendations}

        O->>PS: merge_results(lensResults)
        PS-->>O: {allIssues, mergedStatus}

        alt Approved
            Note over O: Proceed to Step 6.5
        else Issues found, round 5 (reviewLoop.maxRounds)
            Note over O: Step 6 - apply fixes, record the round
            Note over O: Ask accepted / rejected / stop per open finding
            O->>O: plan_mark(review-outcome)
            Note over O: No stop - Step 6.5. Stop - end run, no hand-off
        else Issues found
            O->>PS: material_snapshot(planPath)
            PS-->>O: {snapshotPath}
            Note over O: Apply fixes to plan
            O->>PS: material_compare(planPath, snapshotPath)
            alt Material change
                Note over O: Merged dispatch from Step 5 - lanes, gate checks, lenses
            else Non-material change
                Note over O: Re-dispatch Step 5 only
            end
        end
    end
```

Lens definitions from `buildLensReviewers()` in `plan.go`:

The `Default model` column is the `lensReviewers[i].model` value that
`plan_prepare` returns. SKILL.md replaces it with the model that did not
write the plan, for every plan.

| Lens | Default model | Focus Categories |
|------|-------|-----------------|
| `architecture` | sonnet | Buildability, Task descriptions, Decision documentation, Dependency accuracy |
| `requirements` | sonnet | Requirements coverage, Metadata completeness, Plan completeness, OpenSpec G16, Exploration provenance, Best-practice traceability |
| `risk` | sonnet | File paths, Verification strategy, Scope discipline, Guardrail compliance |

### Merged Re-Dispatch Path

When Step 6 detects a material change (any of the 7 snapshot dimensions
differ), the next round runs the merged dispatch from Step 5. Every lane
except dimension-coverage, both gate checks and the lens reviewers
re-evaluate the revised plan in one message. The dimension-coverage lane runs in round 1 only: later rounds
pass a fixed G17 entry with no issues. When the change is non-material, only
Step 5 re-dispatches.

The material-change detection uses `plan_support` actions:

1. `material_snapshot` captures the 7 dimensions before fixes, writes them to a
   temp file and returns its `snapshotPath`.
2. The orchestrator applies fixes.
3. `material_compare` is called with the same `filePath` plus that
   `snapshotPath`, and returns `{material: bool, triggers: []}`.

The `triggers` array names which dimensions changed (e.g., `"taskCount"`,
`"contracts"`, `"dependsOn"`), giving the orchestrator visibility into what
shifted.

---

## Evidence store and compaction recovery

Each plan run owns a per-run evidence directory that holds every dispatched
writer's recorded findings, the discovery brief, and the guardrails
snapshot. It is what lets a run resume after a context compaction without
re-doing its research. It is written and read only through `plan_support`'s
`evidence_record`, `evidence_digest`, and `evidence_get` actions
(`internal/tools/plan_evidence.go`).

### Layout

```
<main-worktree>/.sdlc-v2/runs/<runId>.evidence/
├── main.json          # the orchestrator's own recorded items, if any
├── <writerId>.json     # one file per dispatched writer (explorer, lane, lens, reviewer)
├── brief.md            # optional: the discovery brief, recorded by writerId "main" only
└── guardrails.md       # the guardrails snapshot, written by plan_prepare (not evidence_record)
```

`<runId>` is `state.RunID(st)` — the state file's stem (e.g.
`plan-fix-my-bug-20260509T140000Z`), not just the timestamp. `guardrailsFile`,
one of `plan_prepare`'s output fields, is this directory's `guardrails.md`
path.

### Writers

| `writerId` pattern | Writer | Recorded at |
|---|---|---|
| `main` | The orchestrator session itself | Brief (Step 1 CONSOLIDATE), R-items, `F-main-<n>` inline findings, `D<n>` decision records, `RS<n>` research items (one for each research run of Step 1: summary `research <topic>: <status>`, ref the research file, read by the Step 1 Research Findings write and the resume rule), `S3-guardrail-findings` (Step 3), `dispatch-status` (the writers that did not run as planned, read by Step 7), `topic-files` (the paths and topic names of the topic files, written by Step 1, read by Step 7), `<writerId>-inline-fallback` (the inline review of a lens, reviewer, or Gate A writer that was not returned) |
| `explore-<dim>` | Step 1 dimension-exploration subagent | One dimension's findings; `<dim>` = `slugify(dimension.name)` |
| `gate-a` | Step 1 intake-audit subagent | Gate A result |
| `lane-<name>-r<n>` | Step 3 lane subagent | One lane's result; `<n>` = review iteration |
| `lens-<name>-r<n>` | Step 5 lens subagent | One lens's result; `<n>` = review iteration |
| `reviewer-r<n>` | Step 5 single-reviewer path (plans with fewer than 8 tasks) | Reviewer result |

Every writer records `status: "running"` before starting and `status: "done"`
with `items` when finished, via the run-context footer appended to its
prompt. Every `main` write (brief, R-items, `F-main-<n>`, `D<n>`, `RS<n>`,
`S3-guardrail-findings`, `dispatch-status`, `topic-files`, `<writerId>-inline-fallback`) runs alone,
never in parallel with another `main` write, since two parallel upserts of
`main.json` would lose one.

### Tools

| Call | Purpose |
|---|---|
| `plan_support({action: "evidence_record", runId, writerId, status, items?, brief?})` | A writer registers itself running, then done with its items. `writerId: "main"` also records the brief (only when it passes validation) and decision records. |
| `plan_support({action: "evidence_digest", runId, expectedWriters?, timeoutSeconds?, statusOnly?})` | Returns the `writers` status table always, plus a `digest` (run summary including `briefPath`) unless `statusOnly`; never returns item bodies. `expectedWriters` defaults to the checkpoint's `expectedWriters` when omitted. |
| `plan_support({action: "evidence_get", runId, ids?, writerIds?})` | Needs `ids`, `writerIds`, or both. `ids` (max 200) are item IDs: each ID is searched in every writer file, every match is returned in writer-name order (item IDs are unique only within one writer), and an ID with no match is listed in `notFound`. `writerIds` returns every item of each writer; an unknown writer is listed in `notFound`. Fetches recorded item bodies for CRITIQUE, or for template fills like `{REQUIREMENTS_SUMMARY}`, and for the brief ids of the inline G15 check on a resume. |
| `plan_mark({marker: "checkpoint", runId, data: {step, iteration, expectedWriters?}})` | Replaces (not appends) `st.Data["checkpoint"]`. In the same write, the first checkpoint of each step and iteration adds one `{step, iteration, at}` entry to the top-level `stepTimes` list (max 64); a repeat keeps the first entry. At the limit the checkpoint is saved, no entry is added and a warning is returned; a `stepTimes` value that is not a list is kept and a warning is returned. The result echoes `stepTime` (`step`, `iteration`, `at` and status `added`, `kept` or `not recorded`). Called at the start of every step (`1, 2, 3, 4, 5, 6, 6.5, 6.6, 7`); `expectedWriters` is passed only at a fan-out step (Step 1 explorers, Step 3 lanes, Step 5 lenses or reviewer). |
| `plan_mark({marker: "review-round", runId, data: {round, mergedStatus, found, fixed, lenses, findings?}})` | Upserts one row of `st.Data["reviewRounds"]` by `round`. Called once per review round, in Step 5 (Approved) or Step 6 (after the fixes). `findings` is optional: max 200 `{id, fixed}`, where `id` is the `merge_results` `allIssues` id (`^f-[0-9a-f]{8}$`); a passed `[]` is stored as `[]`, an absent key stays absent; a repeated `id` is a `DomainError`. The dashboard reads the rows. |
| `plan_mark({marker: "review-outcome", runId, data: {findings}})` | Replaces (not appends) `st.Data["reviewOutcome"]` with this call's list: 1 to 200 `{id, text, choice, reason}`, `choice` one of `accepted`, `rejected`, `stop` (the `outcomeChoice*` constants), `text` and `reason` max 200 runes. Pass every answered finding on every call. A `stop` choice also stamps `planIntegrity.stopped` in the same write (a stopped run keeps its first time). Returns one of three `next` texts: with a `stop` choice, "Outcome stored. The run is stopped. Offer harden when interactive, then end the run and report the open findings. Do not hand off the plan."; with a `stop` choice on a done run (no stamp, warning `plan run <runId> is done; stopped not recorded`), "Outcome stored. The run is done, so stopped is not recorded. Report the open findings. Do not hand off the plan again."; with no `stop` choice, "Outcome stored. No choice is stop: run Create-flow authoring (Create flow only), then Step 6.5." (`reviewOutcomeStopNext` / `reviewOutcomeNext`). A call with a `stop` choice returns `stopped` `{at, status}` with `status` `stamped`, `kept` or `not recorded`. Also rejects a non-array `findings` and a repeated `id`. Invalid input is a `DomainError` that writes nothing. |
| `plan_prepare({resume: true, resolveTemplate: true, skipConfigCheck: true, runId})` | Reuses the run that `runId` names (else the active run) without resetting it. Restores `runId`, `guardrailsFile`, `styleGuideFile`, `lanes`, `gateChecks`, `lensReviewers`, `style`, and `template.activeTemplatePath` as a fresh run would set them. Without `runId`, returns a `no active plan run on branch <branch>` domain error when the branch has no active run. With `runId`, it never starts a new run and returns a domain error `plan run <runId> not found` (no such run), `plan run <runId> is done` (a done run), or `plan run <runId> has no skillInvoked marker` (a run that is not active), and an infrastructure error `plan run <runId> state read failed` for an unreadable state file. |

### Resume flow

1. The SessionStart hook (post-compact) prints `Active plan (post-compact):
   step <n>, branch <b>; plan file: <path>` plus a `Resume with:` line
   (`internal/hooks/session_start.go`, `planResumeLines`). The hook calls
   `state.PlanRunForSession` with `activeOnly`. It picks the newest active
   plan run of the branch (`skillInvoked` set, `done` not set, written in
   the last 24 hours) in two steps: first the run whose `sessionId` is the
   session of the hook, else the newest active run with no `sessionId`. It
   prints no line when neither exists.
2. The skill's Session recovery rule matches the plan file path and calls
   `plan_prepare({resume: true, resolveTemplate: true, skipConfigCheck:
   true, runId})` with the `runId` of the `Resume with:` line.
3. `plan_support({action: "evidence_digest", runId})` returns the writer
   status table plus `briefPath`. On error, the skill prints it, stops, and
   tells the user to re-invoke `/sdlc:plan`.
4. Execution continues at `checkpoint.step` and `checkpoint.iteration`. Only
   step 1 polls:
   - Step 1 writes its checkpoint at its start with no `expectedWriters`, and
     again with `expectedWriters` just before the explorer dispatch. A step 1
     checkpoint with no `expectedWriters` therefore means no explorer started.
     The skill does not poll: it runs Step 1 from its start, or, when the
     digest index already holds the `main` item `R1` (a path with no
     explorers), continues at the Step 1 Re-anchor. SKILL.md Post-compact
     resume item 5 holds the full rule.
   - At step 1 with `expectedWriters`, a writer listed in `missingWriters` or `stalledWriters` gets
     one poll cycle (`evidence_digest` with `statusOnly: true`). The skill
     then force-progresses past each writer that is still listed. It skips
     the writer and discloses it in the brief's `## Zero-Finding Dimensions`
     section. This is the same fail-partial-open rule a fresh POLL uses.
     After a compaction the task ID is usually lost, so the skill names the
     writer as possibly still running.
   - At step 3 or later, the skill does not poll. Lanes, lenses, the reviewer
     and Gate A run in the foreground. The skill dispatches the step again
     under the dispatch rules of [Step 3: Lane and Gate-Check Fan-Out](#step-3-lane-and-gate-check-fan-out).
     A step 3 resume also runs both gate checks again (`validate plan_gates`
     and the inline check of G5, G6, G13 and G15). A repeat is safe: neither
     gate check writes anything.
5. If the resume call returns `no active plan run`, `plan run <runId> not
   found`, `plan run <runId> is done`, `plan run <runId> is stopped` or
   `plan run <runId> has no skillInvoked marker`, the skill prints "No active plan run to resume —
   starting a new plan.", ignores the `Active plan (post-compact):` line for
   the rest of the session, and runs Step 0 normally.

### Lifecycle

- A new (non-resume) run calls `state.PruneEvidenceDirs(st)`
  (`internal/tools/plan.go`, inside `newPlanRun`), which best-effort deletes
  sibling `<runId>.evidence/` directories that share the same state-file
  prefix and branch slug, skipping its own run's directory **and** any
  sibling whose plan run is kept (done, written in the last 24 hours, or
  with a `sessionId` that differs from the writer's) — the same
  exception `state.Write`'s prune-on-write applies to the `.json` files
  themselves (see [Plan run lifetime](#plan-run-lifetime)). This is not
  the GC TTL — it only fires when a new run starts on the same branch. A new
  run has no `sessionId` yet, so it keeps every stamped run, and it keeps
  each plan run written in the last 24 hours.
- Every `plan_mark` call refreshes `st.Data["planTiming"]`
  (`refreshPlanTiming` in `internal/tools/plan.go`) from
  `planIntegrity.skillInvoked` and the plan file's own mtime — the run's
  timing window is start to last plan-file edit, never the `done` or
  acceptance time. This is best-effort: a missing `planFilePath`, or a plan
  file that cannot be stat'ed, leaves `planTiming` (and `planFilePath`) at
  their previous value and does not fail the marker call.
- `plan_mark({marker: "done", runId})` appends one `history.RunRecord` (skill
  `"plan"`, outcome `"done"`, `plan_file`, `started_at`, `last_modified_at`,
  `duration_ms`, and `phases` with one entry `{name: "plan", duration_ms,
  wait_ms}`; `wait_ms` is left out when the run state has no session id or
  the wait log cannot be read) to `.sdlc-v2/history/runs.jsonl`
  (`appendPlanRunRecord` in `internal/tools/plan.go`) — this file lives
  outside `runs/` under `.sdlc-v2/history/`, so it survives the state file's
  own eventual removal (ship's `cleanup-pipeline` step or the GC TTL sweep —
  see [Plan run lifetime](#plan-run-lifetime)). A revised plan after
  a rejected ExitPlanMode makes no state call, so the first record stays;
  readers take the latest `skill:"plan"` record for the branch. A failed append is non-fatal: the call still returns `ok: true`,
  with the error named in `warning`. After `plan_mark({marker: "done", runId})`,
  the Stop hook (`internal/hooks/stop_hooks.go`, `planIntegrityFromState`)
  reads the state file once and evaluates the five markers, but it does
  **not** delete the state file or `state.EvidenceDir(st.Root, runId)` —
  both are left on disk for ship's `report` step to read, and are removed
  only by ship's `cleanup-pipeline` step or the GC TTL reaper below.
- `execute_state` gc (`execReapRunDirectories` in
  `internal/tools/execute_state.go`) removes `runs/` subdirectories older
  than the TTL that do not belong to a live execute run. This includes
  abandoned `<runId>.evidence/` directories, independently of whether the
  matching `.json` state file has already been removed. It is the TTL
  backstop both for runs that never reached `done` and were never followed
  by a new run on the same branch, and for a `done` run's evidence
  directory that ship's `cleanup-pipeline` step did not delete.

---

## Data Flow

### plan_prepare Payload Map

Every field of `PlanPrepareOut` and its consuming step:

| Field | Type | Consumer |
|-------|------|----------|
| `next` | `string` | Step 0 (the literal next instruction — see [MCP Output Contract](mcp-output-contract.md)) |
| `runId` | `string` | Steps 0-7 (the run ID passed to every `plan_support` evidence call and every subagent's `{RUN_ID}` template var) |
| `guardrailsFile` | `string` | Step 3 static-structural, content-coverage and guardrail-compliance lanes, Step 5 lenses and reviewer (`{GUARDRAILS_FILE}` template var) |
| `styleGuideFile` | `string` | Step 3 style-compliance lane (`{STYLE_GUIDE_FILE}`) |
| `openspec` | `OpenspecInfo` | Step 0 (banner), Step 1 (explore context) |
| `fromOpenspec` | `*FromOpenspecResult` | Step 0 (validation gate) |
| `openspecContext` | `OpenspecContext` | Steps 2, 4 (task mapping, appendix generation) |
| `guardrails` | `[]map[string]any` | Step 0 (`activeGuardrails` banner print), Step 4 (gates whether `## Guardrail Compliance` is written); the same data is persisted to `guardrails.md` (path in `guardrailsFile`) for lane/lens/reviewer subagents |
| `style` | `PlanStyle` | Steps 0-7 (reader level, writing guide, limits, custom instructions) |
| `tasks` | `PlanTasks` | Step 6.6 (PF11 requiredFields, PF12 contractShape) |
| `explorePack` | `ExplorePack` | Step 1 (git scope, OpenSpec paths, keywords) |
| `planTemplate` | `PlanTemplate` | Step 0 (template path detection) |
| `githubHosting` | `GithubHosting` | Step 3 dimension-coverage lane (`{GITHUB_HOSTING_DETECTED}`) |
| `g17Dispatch` | `Dispatch` | Step 3 dimension-coverage lane (subagent type, model, prompt path) |
| `intakeAuditDispatch` | `Dispatch` | Step 1 (intake audit subagent config) |
| `lanes` | `[]Lane` | Step 3 (5 lane configs: name, model, prompt, gateIds) |
| `gateChecks` | `[]GateCheck` | Step 3 (the `go-gates` and `inline-checks` entries: name, kind, gateIds) |
| `lensReviewers` | `[]LensReviewer` | Step 5 (3 lens configs: lens, model, prompt, focusCategories) |
| `reviewLoop` | `ReviewLoop` | Step 5 (loop limit, `reviewLoop.maxRounds`) |
| `template` | `*TemplateResolution` | Step 0 (skeleton, routing, sections, questions) |
| `errors` | `[]string` | Step 0 (pipeline abort on non-empty) |

### Template Variable Bindings

Lane and lens prompt templates use `{PLACEHOLDER}` variables filled from the
`plan_prepare` payload:

| Variable | Source | Used by |
|----------|--------|---------|
| `{PLAN_FILE_PATH}` | Plan file path on disk | All lanes, all lenses |
| `{FORMAT_REFERENCE_PATH}` | `plan-format-reference.md` path | static-structural and content-coverage lanes |
| `{GUARDRAILS_FILE}` | `guardrailsFile` (path to `<runId>.evidence/guardrails.md`) | static-structural, content-coverage and guardrail-compliance lanes; all lenses; reviewer template |
| `{RUN_ID}` | `runId` | Every dispatched writer (explorer, lane, lens, reviewer, gate-a subagent) |
| `{WRITER_ID}` | Computed per dispatch (e.g. `"explore-" + slugify(dimension.name)`, or a lane/lens/reviewer name) | Every dispatched writer, for its own `evidence_record` calls |
| `{PLAN_INSTRUCTIONS}` | `style.instructions` (from `[planStyle] instructions`) | All lanes, all lenses (custom-instruction compliance check) |
| `{DIMENSIONS_DIR}` | `.sdlc-v2/review-dimensions/` | dimension-coverage lane |
| `{COPILOT_DIR}` | `.github/instructions/` | dimension-coverage lane |
| `{GITHUB_HOSTING_DETECTED}` | `githubHosting.detected` (boolean) | dimension-coverage lane |
| `{OPENSPEC_TASKS}` | `openspecContext.tasks` (JSON or null) | content-coverage lane (G11, G16) |

### F-DIM-N Finding Provenance Chain

Step 1 dimension exploration writers produce findings with structured IDs:

```
F-{dimension.name}-{n}
```

For example: `F-auth-layer-1`, `F-perf-budget-3`. Each finding is anchored to
a source (file path + line for `code` dimensions, URL for `web` dimensions,
both for `hybrid`).

**Provenance flow:**

1. **Step 1** -- Dimension writers record `F-DIM-N` findings with `plan_support({action: "evidence_record"})`.
2. **Step 1** -- Orchestrator compiles findings into a discovery brief.
3. **Step 2** -- Tasks cite `F-DIM-N` IDs in their descriptions to trace
   requirements back to discovery evidence.
4. **Step 3** -- G15 (Brief citation coverage) verifies that Standard/Complex
   tasks cite at least one `F-DIM-N` finding ID. Tasks without citations
   must be marked "out-of-scope addition" with rationale.

The `merge_results` action in `plan_support` deduplicates gate findings by
matching `(gateId, lower-cased trimmed summary)` and reports coverage gaps for
any expected gate IDs not returned by lane subagents. The skill maps each
lane's and lens's output to the tool's field names first (`status`
`pass`/`fail`, `severity` `blocking`/`advisory`, `summary`) — see SKILL.md
Step 3 and Step 5.

### Plan File Section Lifecycle

| Step | Sections Created/Modified |
|------|--------------------------|
| Step 0 | Header fields (Goal, Architecture, Source, Verification), template skeleton via `skeletonMarkdown`; Create flow only: `**Source:** openspec/changes/<name>/` and `**OpenSpec-Create:** <name>` header lines |
| Step 2 | `## Task N` sections with full metadata (Complexity, Risk, Depends on, Verify, Files, Contract, Acceptance Criteria, Notes) |
| Step 4 | Fixes applied to existing `## Task N` sections; `## Guardrail Compliance` (when `activeGuardrails` non-empty); `## Suggested Review Dimensions` (when `g17Findings` non-empty); `## OpenSpec Appendix` (`fromOpenspecDirect`: `openspec_appendix` table; `openspecStage`: `[TBD — authored at the end of Step 6]` placeholder; neither: skeleton's `Not applicable — no OpenSpec change` kept) |
| Step 5 | `## Verification Scorecard` written after each lens merge (regenerated per iteration, not appended) |
| Step 6 | Review fixes applied to `## Task N` sections; Create flow only, at the end of the step (**Create-flow authoring**): `**OpenSpec-Create:**` replaced by `**OpenSpec-Staging:**`, `## OpenSpec Appendix` body replaced by the staged-file traceability table |
| Step 7 | Every plan, when the user rejects `ExitPlanMode` with feedback or asks for a change at the Workflow Continuation menu: plan changed for the feedback, then the conclude question. On **Conclude**, only a plan with an `**OpenSpec-Staging:**` line runs **Create-flow authoring** again (`## OpenSpec Appendix` rebuilt); every plan then runs `links_validate` and `validate plan_format` (3 fix tries) |

Steps 1, 3, 5, 6.5, and 6.6 do not write to the plan file directly. They
produce findings or validation results that feed into subsequent writing steps.

---

## Quality Gate Reference

### G1-G22 Partition Table

| Gate | Name | Lane | Model | Severity | Blocking |
|------|------|------|-------|----------|----------|
| G1 | Requirements coverage | static-structural | haiku | warning* | No* |
| G2 | No orphan tasks | static-structural | haiku | warning* | No* |
| G3 | Dependency integrity | go-gates (`validate plan_gates`) | Go | error | **Yes** |
| G4 | File conflict potential | go-gates (`validate plan_gates`) | Go | error | **Yes** |
| G5 | Context sufficiency | inline-checks | main session | warning | No |
| G6 | Classification accuracy | inline-checks | main session | warning | No |
| G7 | No scope creep | static-structural | haiku | warning* | No* |
| G8 | Verification completeness | go-gates (`validate plan_gates`) | Go | warning | No |
| G9 | Decomposition balance | go-gates (`validate plan_gates`) | Go | warning | No |
| G10 | File existence | go-gates (`validate plan_gates`) | Go | error | **Yes** |
| G11 | OpenSpec requirements coverage | content-coverage | sonnet | error | **Yes** |
| G12 | Dependency target existence | go-gates (`validate plan_gates`) | Go | error | **Yes** |
| G13 | Self-containment test | inline-checks | main session | warning | No |
| G14 | Guardrail compliance | guardrail-compliance | sonnet | per-guardrail | per-guardrail |
| G15 | Brief citation coverage | inline-checks | main session | warning | No |
| G16 | OpenSpec tasks.md coverage | content-coverage | sonnet | error | **Yes** |
| G17 | Dimension coverage | dimension-coverage (round 1 only) | sonnet | advisory | No (never) |
| G18 | Contract concreteness | content-coverage | sonnet | error | **Yes** |
| G19 | Render-don't-narrate | content-coverage | sonnet | error | **Yes** |
| G20 | Notes rationale-only | content-coverage | sonnet | error | **Yes** |
| G21 | Self-contained code references | content-coverage | sonnet | error | **Yes** |
| G22 | Style compliance | style-compliance | sonnet | error | **Yes** |

**\* Escalation rule:** G1, G2, G7 escalate from `warning` to `error`
(blocking) when the plan has 3 or more uncovered requirements or orphan tasks.

**G14 note:** Severity inherits from each guardrail's own `severity` field.
`error`-severity guardrails are blocking; `warning`-severity guardrails are
advisory.

**G17 note:** Dimension coverage is always advisory and non-blocking. Findings
are spliced as a `## Suggested Review Dimensions` advisory block in Step 4.

**G18 note:** `go-gates` also reports the G18 floor (a Contract with no code
block, table or diagram). G18 stays with `content-coverage`.

### PF1-PF15 Format Checks

All checks implemented in `internal/tools/validators.go` under the
`plan_format` action.

| Check | What | Source Function | Final-Only |
|-------|------|-----------------|------------|
| PF1 | Header fields present (Goal, Architecture, Source, Verification) | `checkPF1` | No |
| PF2 | Task numbering contiguous, starts at 0 or 1 | `checkPF2` | No |
| PF3 | Task metadata present (Complexity, Risk, Depends on, Verify) | `checkPF3` | No |
| PF4 | Dependency graph valid (no cycles, no dangling refs) | `checkPF4` | No |
| PF5 | Acceptance criteria checkboxes + Notes line cap | `checkPF5` | No |
| PF6 | Deviations and assumptions section present | `checkPF6` | No |
| PF7 | Contract block present for artifact-touching tasks | `checkPF7` | No |
| PF8 | *(Reserved -- not implemented)* | -- | -- |
| PF9 | Verification Scorecard section present | `checkPF9` | **Yes** |
| PF10 | Template-required sections present | `checkPF10` | **Yes** |
| PF11 | Custom required fields (from `plan.tasks.requiredFields`) | `checkPF11` | No |
| PF12 | Contract shape keys (from `plan.tasks.contractShape`) | `checkPF12` | No |
| PF13 | Plan style limits from [planStyle] (prose share, paragraph/list length, sentence length, jargon share, banned phrases, STE rules) | `checkPF13` | No |
| PF14 | Mermaid classDef/style colors text color + contrast >=4.5:1 (whole file in `plan_format`; edited text only in the PostToolUse hook) | `checkPF14` | No |
| PF15 | OpenSpec handoff rule: Create header with no Staging line, a Staging line with an Appendix starting with `[TBD`, an invalid staged change name, staging folder with no readable `stage.json`, no `validatedAt`, or a missing staged file. A plan with an `**OpenSpec-Saved:**` line passes every case. Runs only with `handoff: true` (plan skill Step 6.6, and the second `validate` call after a rejected handoff); not in `planBlockingChecks` or the hook | `checkPF15` | No (needs `handoff`) |

PF9 and PF10 are gated behind `final: true` because the Verification
Scorecard and template sections are written in Step 7, after all revisions.

`parseTemplateRequiredSectionsFull` (shared between template resolution and
PF10) parses the active template to determine which sections are required.

---

## State & Integrity

The `planIntegrity` system tracks whether the plan skill completed its full
pipeline. Five markers must be present in the state file for a clean exit.

```mermaid
stateDiagram-v2
    [*] --> Created: plan_prepare (Step 0)
    Created --> SkillInvoked: Auto-set by plan_prepare
    SkillInvoked --> PlanFileSet: plan_mark("plan-file")
    PlanFileSet --> GuardrailsEvaluated: plan_mark("guardrailsEvaluated")
    GuardrailsEvaluated --> CritiqueRan: plan_mark("critiqueRan")
    CritiqueRan --> Done: plan_mark("done") (Step 7)
    SkillInvoked --> Stopped: plan_mark("stopped") or review-outcome stop
    Stopped --> [*]: Not active; no hook warning
    Done --> Kept: Stop hook reads once, evaluates, does not delete
    Kept --> Removed: ship cleanup-pipeline or GC TTL sweep
    CritiqueRan --> Waiting: Stop fires before "done"
    Waiting --> [*]: State file kept (no evaluation, no deletion)

    note right of Created: Prune-on-write deletes older plan-branch-*.json (done and live runs kept)
    note right of Done: stop-plan-integrity checks all 5 markers
    note right of Kept: Survives so ship's report step can read Planning/Timeline
```

### Marker Definitions

| Marker | Set By | Step | Meaning |
|--------|--------|------|---------|
| `skillInvoked` | `plan_prepare` (auto) | 0 | Plan skill pipeline was entered |
| `plan-file` | `plan_mark` (explicit) | 0 | Plan file path was written |
| `guardrailsEvaluated` | `plan_mark` (explicit) | 3 | Gate evaluation completed |
| `critiqueRan` | `plan_mark` (explicit) | 3 | Critique merge barrier passed |
| `done` | `plan_mark` (explicit) | 7 | Plan completed; gates stop-hook evaluation (the hook reads and evaluates but no longer deletes — see [Plan run lifetime](#plan-run-lifetime)) |
| `stopped` | `plan_mark` (explicit), or `plan_mark` `review-outcome` with a `stop` choice | any | The user stopped the plan. After `done`, the `stopped` marker is refused (DomainError `plan run <runId> is done; stopped not recorded`); a `review-outcome` stop on a done run stores the outcome with that text as a warning and writes no stamp. A second stamp keeps the first time. A stopped run is not active: `plan_prepare` with `resume` refuses it, and `done` after `stopped` is refused. Evidence writes stay allowed. The Stop hook does not warn for it. The dashboard shows it with status `failed` and the issue `Stopped by the user at <station>`. |

### Stop Hook Behavior

`stop-plan-integrity` in `internal/hooks/stop_hooks.go`:

1. Finds the plan state file in three steps (`findPlanState`): first the newest plan run of the branch whose `sessionId` is the session of the hook, else the newest plan run of the branch with no `sessionId` (both from `state.PlanRunForSession`, not limited to active runs, so a run that reached `done` is found), else the newest plan run of the branch (`state.LatestPlanRun`).
2. Calls `planIntegrityFromState`: first checks whether the `done` marker is present. If absent, the plan is still running — returns silently without evaluation or deletion.
3. Once `done` is present, checks all 5 markers present + `planFilePath` stat, and leaves the state file and its evidence directory on disk — this hook no longer deletes them. Deletion is owned by ship's `cleanup-pipeline` step or the GC TTL sweep; see [Plan run lifetime](#plan-run-lifetime) below.
4. If no state file found, falls back to `planIntegrityFromTranscript`: scans the last 64 KiB of the transcript (`transcriptTailLimit`) for "Plan mode is active". When that text is there, `transcriptHasPreplan` reads the transcript from byte 0, up to the first 64 MiB (`transcriptPreplanScanMax`), for a preplan marker: `<command-name>/sdlc:preplan</command-name>` or `"skill":"sdlc:preplan"`. The hook warns only when the scan finds no marker. A marker after the first 64 MiB does not stop the warning. An open or read error of the scan counts as no marker, so the hook warns. When the hook cannot read the last 64 KiB, it gives no warning.
5. Advisory only (ExitCode 0 always). Missing markers produce a warning, not a failure.

### Plan run lifetime

A `done` plan run's state file is not deleted the moment it finishes — it is kept so a later `/sdlc:ship` run can read it for the report's Planning/Timeline sections, then removed once that has happened (or once it ages out):

| Event | Plan run file + evidence |
|---|---|
| `plan_mark done` | kept |
| ship `report` (write) | read for `## Planning` / `## Timeline` |
| ship `cleanup-pipeline` | deleted when the report file exists, after the explorer summary and the review rounds are copied to ship state (`planExploreSummary`, `planReviewRounds`) |
| GC (TTL, default 7 days) | deleted |

`state.Write` deletes sibling state files of the same prefix and branch on every write (prune-on-write). `state.keepSibling` decides which siblings stay. The first matching rule applies:

1. plan: a finished (`done`) plan run is kept. A plan run that was written in the last 24 hours, or that has a `sessionId` that differs from the writer's, is kept too, so two plan sessions can share a branch. A new run has no `sessionId` yet, so it keeps every stamped run. The GC TTL sweep deletes such a run later. `state.PruneEvidenceDirs` keeps its evidence directory by the same rule (`state.keepPlanSibling`).
2. ship: a dry-run run (`flags.dryRun:true`) is deleted, also when it is completed or has another `sessionId`.
3. ship: a run with `pipelineStatus:"completed"` is kept.
4. execute: a run with `runStatus:"completed"` is kept.
5. ship, execute: a run whose non-empty `sessionId` differs from the non-empty `sessionId` of the writer is kept. The ship skill passes no `sessionId`, so this rule does not apply to ship runs that the skill starts.
6. Every other sibling is deleted: an unreadable file, a file over 8 MiB, and every other run.

`state.PruneTargets` returns the delete set. ship's `prunedOrphans` (and `execute_state` `init`'s `prunedOrphans`) list the files of that set that are gone after the write (`state.Removed`): a delete is best-effort, and a failed delete is not listed. The `done` exception is what lets the file survive from Step 7's `done` marker through the Stop hook (which only reads it) to the point ship's `report` step reads `planIntegrity`/`planTiming` from it. Actual removal then comes from whichever happens first: `ship_state({action: "cleanup-pipeline"})` removing it once the ship report has been written (the table's third row), or the standalone TTL/branch-liveness sweep (`ship --gc` / `execute --gc`, `state.GC`) once it is both past the TTL and no longer the newest file for its branch — a gone branch's files are removed regardless of age.

---

## Error Paths & Degraded Modes

| Trigger | Step | Recovery | Blocking |
|---------|------|----------|----------|
| `plan_prepare` returns non-empty `errors[]` | 0 | Pipeline aborts, surfaces errors to user | **Yes** |
| Complexity routing returns `skip` | 0 | Pipeline ends cleanly (no plan needed) | No |
| Intake audit returns CRITICAL findings | 1 | Pipeline blocks, surfaces findings to user | **Yes** |
| Explore pack partial failure (e.g., git scope unavailable) | 1 | Degraded mode with partial context; no block | No |
| Lane subagent fails, or is not returned after its retry | 3 | The lane is recorded with `status: "fail"` and a blocking synthetic issue; Step 4 sends it again one time, then adds a `## Deviations & assumptions` row; Step 7 reports it from `dispatch-status` | No (degraded) |
| `merge_results` finds coverage gaps | 3 | Missing gates flagged in merge output; orchestrator decides | No (advisory) |
| Lens reviewer not returned after its retry | 5 | The orchestrator does that review inline from the same filled prompt, records it as `<writerId>-inline-fallback`, and Step 7 reports it | No |
| Material change after Step 6 fixes | 6 | Re-dispatch from Step 3 (full pipeline re-evaluation) | No (loop) |
| Non-material change after Step 6 fixes | 6 | Re-dispatch from Step 5 only | No (loop) |
| Round `reviewLoop.maxRounds` (5) ends with blocking issues | 5-6 | Last fix pass runs; then one question per open finding (`accepted` / `rejected` / `stop`). Hand-off only when no answer is `stop`. Stops with no hand-off on a `stop` answer, on more than 200 open findings, or when AskUserQuestion is unavailable. 0 open findings: proceeds to Step 6.5 | **Yes** |
| `links_validate` finds broken URLs | 6.5 | Conclude question, 3 fix tries, `--auto` stops with `stopped` | **Yes** |
| `validate({action: "plan_format"})` finds PF failures | 6.6 | Conclude question, 3 fix tries, `--auto` stops with `stopped` | **Yes** |
| Session interrupted (Ctrl+C, timeout) | Any | `stop-plan-integrity` hook fires, warns on missing markers | No (advisory) |
| State file missing at stop time | Stop | Falls back to transcript scanning. No warning when the first 64 MiB of the transcript hold a preplan marker | No (advisory) |

---

## Skill-to-Skill Interfaces

### Inbound

| Source | Interface | What It Provides |
|--------|-----------|-----------------|
| `/setup` | `.sdlc-v2/config.toml` (plan section) | Guardrails, tasks config (requiredFields, contractShape) |
| `/execute` | `execute_state` ledger | Ledger checkin/checkout/status for execution tracking |
| OpenSpec CLI | `openspec/changes/<name>/` directory, `.sdlc-v2/openspec-staging/<name>/` | Proposal, delta specs, tasks, design docs for `--spec <change-name>` plans; staged artifacts for Create-flow plans |
| Session start hook | OpenSpec detection banner | Signals whether OpenSpec is active in the project |

### Outbound

| Target | Interface | What Plan Provides |
|--------|-----------|-------------------|
| `/execute` | Plan file (`.claude/plans/*.md`) | Numbered task list with metadata, contracts, acceptance criteria |
| `/ship` | Plan file reference | Ship pipeline references the plan for commit/PR context |
| `/harden` | Quality gate findings | Gate failures may trigger hardening proposals |

---

## Configurable vs Hard-Coded

| Surface | Configurable | Where | Override Mechanism |
|---------|-------------|-------|-------------------|
| Guardrails list | Yes | `.sdlc-v2/config.toml` `plan.guardrails` | Object keyed by guardrail ID; each value has `{description, severity}` |
| Required task fields | Yes | `.sdlc-v2/config.toml` `plan.tasks.requiredFields` | Array of field name strings |
| Contract shape | Yes | `.sdlc-v2/config.toml` `plan.tasks.contractShape` | Shape key string |
| Plan template | Yes | `.sdlc-v2/plan-template.md` | Project-local override of default template |
| Plans directory | Yes | `.claude/settings.json` `plansDirectory` | Claude Code native setting |
| Audience | Yes | `.sdlc-v2/local.toml` `style.audience` (legacy: `planStyle.audience`) | Per-developer (gitignored) |
| Writing standard | Yes | `.sdlc-v2/local.toml` `style.writingStandard` (legacy: `planStyle.writingStandard`) | Per-developer (gitignored) |
| Tone | Yes | `.sdlc-v2/local.toml` `style.tone` (legacy: `planStyle.tone`) | Per-developer (gitignored) |
| Visual density | Yes | `.sdlc-v2/local.toml` `planStyle.visualDensity` | Per-developer (gitignored) |
| Language | Yes | `.sdlc-v2/local.toml` `style.language` (legacy: `planStyle.language`) | Per-developer (gitignored) |
| Technical terms | Yes | `.sdlc-v2/local.toml` `style.technicalTerms` (legacy: `planStyle.technicalTerms`) | Per-developer (gitignored); code and product names exempt from the strict STE word checks |
| Narrative rules | Yes | `.sdlc-v2/local.toml` `planStyle.narrativeRules` | Per-developer (gitignored) |
| Custom instructions | Yes | `.sdlc-v2/local.toml` `planStyle.instructions` | Per-developer (gitignored); one instruction per array entry |
| Style limits | No | `internal/commstyle` `LimitsFor` | Derived from the keys above |
| Lane count (5) | No | `plan.go` `buildLanes()` | Hard-coded |
| Lane-to-gate assignment | No | `plan.go` `buildLanes()` | Hard-coded |
| Lane models (haiku/sonnet) | No | `plan.go` `buildLanes()` | Hard-coded |
| Lens count (3) | No | `plan.go` `buildLensReviewers()` | Hard-coded |
| Lens focus categories | No | `plan.go` `buildLensReviewers()` | Hard-coded |
| Complexity thresholds (1/2-3/4+) | No | `plan.go` `ComplexityRouting` | Hard-coded |
| Max review iterations (`reviewLoop.maxRounds`, 5) | No | `plan.go` `maxReviewRounds` | Hard-coded |
| PF checks (PF1-PF15) | No | `validators.go` | Hard-coded (PF11/PF12/PF13 are parameterized) |
| G1-G22 gate definitions | No | Lane prompt `.md` files | Hard-coded |
| planIntegrity markers (4) | No | `stop_hooks.go` `requiredPlanMarkers` | Hard-coded |
| Snapshot dimensions (7) | No | `plan_support.go` `PlanSnapshot` | Hard-coded |
| Transcript scan window (last 64 KiB) | No | `stop_hooks.go` `transcriptTailLimit` | Hard-coded |
| Preplan transcript scan bound (first 64 MiB) | No | `stop_hooks.go` `transcriptPreplanScanMax` | Hard-coded |

Every `.sdlc-v2/local.toml` row above also reads `~/.sdlc/local.toml` (or the path in `SDLC_USER_CONFIG`). Order: built-in default < `~/.sdlc/local.toml` < `.sdlc-v2/local.toml`. Tables merge key by key, and a list in the project file replaces the user list.

### Config Knob Connectivity Chains

Full source-to-enforcement chain for the 10 `planStyle`/`plan.tasks` config fields: Go struct field, the loader function that reads it, where the SKILL.md workflow consumes it, and what enforces it.

| Config Field | Go Struct | Loaded By | SKILL.md Step | Enforced By |
|---|---|---|---|---|
| `style.audience` (legacy: `planStyle.audience`) | `Style.Audience` | `commstyle.FromSections` | guide `<reader>`; Step 0/1/5 question framing | G22 (LLM); PF13 jargon share |
| `style.writingStandard` (legacy: `planStyle.writingStandard`) | `Style.WritingStandard` | `commstyle.FromSections` | guide `<writing_standard>` | G22; PF13 sentence length; PF13 STE rules (ste only) |
| `style.technicalTerms` (legacy: `planStyle.technicalTerms`) | `Style.TechnicalTerms` | `commstyle.FromSections` | `Limits.TechnicalTerms` | PF13 STE exemptions |
| `style.tone` (legacy: `planStyle.tone`) | `Style.Tone` | `commstyle.FromSections` | guide `<tone>` | G22; PF13 banned phrases |
| `planStyle.visualDensity` | `Style.VisualDensity` | `commstyle.FromSections` | guide `<visual_rules>`, `<limits>` | PF13 prose share, paragraph, list |
| `style.language` (legacy: `planStyle.language`) | `Style.Language` | `commstyle.FromSections` | guide header | PF13 (sentence length off if not English) |
| `planStyle.narrativeRules` | `Style.NarrativeRules` | `commstyle.FromSections` | guide `<extra_rules>` | G22 |
| `planStyle.instructions` | `Style.Instructions` | `commstyle.FromSections` | Step 0 print; `{PLAN_INSTRUCTIONS}`; guide `<custom_instructions>`; checkpoint next; post-compact hook; `styleReport.instructions` | G22 (LLM); Step 7 table (LLM) |
| `plan.tasks.requiredFields` | unchanged | unchanged | unchanged | PF11 |
| `plan.tasks.contractShape` | unchanged | unchanged | unchanged | PF12 |

---

## Sources of Truth

Maintenance reference: which source files back each section of this document.

| Section | Primary Sources |
|---------|----------------|
| Component Inventory - MCP Tools | `internal/tools/plan.go`, `plan_explore.go`, `plan_support.go`, `validators.go`, `links.go`, `execute_state.go`, `learnings.go` |
| Component Inventory - Skill Files | `plugins/sdlc/skills/plan/` directory listing |
| Component Inventory - Config | `internal/config/schema.go`, `internal/config/config.go`, `internal/tools/plan.go` (`loadPlanStyle`, `PlanTasks`) |
| Component Inventory - State | `internal/state/state.go`, `internal/state/gc.go` |
| Component Inventory - Hooks | `plugins/sdlc/hooks/hooks.json`, `internal/hooks/hooks.go`, `internal/hooks/stop_hooks.go` |
| Step-by-Step Flow | `plugins/sdlc/skills/plan/SKILL.md` (Steps 0-7) |
| Fan-Out Architecture | `internal/tools/plan.go` (`buildLanes`, `buildLensReviewers`), `internal/tools/plan_support.go` (`merge_results`) |
| Data Flow | `internal/tools/plan.go` (`PlanPrepareOut`, `TemplateResolution`), lane/lens prompt `.md` files |
| Quality Gate Reference | Lane prompt files (`lane-*.md`, `g17-*.md`), `internal/tools/validators.go` |
| State & Integrity | `internal/hooks/stop_hooks.go`, `internal/state/state.go` |
| Error Paths | `plugins/sdlc/skills/plan/SKILL.md`, `internal/tools/plan.go`, `internal/tools/validators.go` |
| Skill-to-Skill Interfaces | `plugins/sdlc/skills/plan/SKILL.md`, `internal/config/schema.go` |
| Configurable vs Hard-Coded | `internal/config/schema.go`, `internal/tools/plan.go`, `internal/tools/validators.go`, `internal/hooks/stop_hooks.go` |
