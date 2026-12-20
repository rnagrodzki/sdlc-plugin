# skill-plan Specification

## Purpose
The `plan` skill (`/sdlc:plan`) turns requirements, a spec, or a user description into an implementation plan file that `execute` and `ship` consume. It is the designated plan-mode skill and runs its own critique and review loops before handing off.

## Requirements

### Requirement: Invocation flags
The skill SHALL accept the arguments in its `argument-hint`: `[--auto] [--spec [<change-name>]] [spec-file-path...]`.

| Flag | Effect |
|---|---|
| `--auto` | Suppresses the structured-discovery and approach-check questions, the OpenSpec gate-check question (option **Create OpenSpec change** is taken), and every **harden** offer. Choices made without asking go into `## Key Decisions` and get a `## Deviations & assumptions` row with `asked=no`. |
| `--spec` | Opts into OpenSpec and skips the gate-check question. Without a name: use the branch-matched change, else ask which active change to use, or offer **Create OpenSpec change** when none exists. With two or more topic-file paths, the skill stops. |
| `--spec <change-name>` | Plans directly from `openspec/changes/<change-name>/`; passed to `plan_prepare` as `fromOpenspec` |
| `--from-openspec <change-name>` | Deprecated alias of `--spec <change-name>` for one release; prints `--from-openspec is deprecated — use --spec <change-name>` |
| `[spec-file-path...]` | Requirements file; a path into `openspec/changes/<name>/` selects that change. Two or more paths must all be preplan topic files. A path in double quotes is one path |

- `--auto` never bypasses a Gate A `CRITICAL` verdict.
- `--auto` still asks three questions that have no safe default: which OpenSpec change to use when several match, whether to split into N plans, and what to do after `reviewLoop.maxRounds` (5) review rounds with open blocking issues. When AskUserQuestion is unavailable, the skill stops and reports instead of choosing.

#### Scenario: Auto mode at the OpenSpec gate check
- **WHEN** `--auto` is set and the gate check finds a functional request with no matching change
- **THEN** the skill does not call AskUserQuestion
- **AND** it takes **Create OpenSpec change** and adds a `## Deviations & assumptions` row with `asked=no`

#### Scenario: Auto mode with several OpenSpec changes
- **WHEN** `--auto` is set and several active OpenSpec changes exist with no branch match
- **THEN** the skill asks which change to use with AskUserQuestion

#### Scenario: Auto mode resolves an approach question
- **WHEN** `--auto` is set and decomposition reveals two viable approaches
- **THEN** the skill does not call AskUserQuestion
- **AND** it picks the most conservative option, using the closest match to existing codebase patterns as the tiebreaker, and adds a `## Deviations & assumptions` row with `asked=no`

#### Scenario: Deprecated alias
- **WHEN** the skill is invoked with `--from-openspec add-widget`
- **THEN** it behaves as `--spec add-widget`
- **AND** it prints `--from-openspec is deprecated — use --spec <change-name>`

#### Scenario: Spec flag with several topic files
- **WHEN** the skill is invoked with `--spec` and two topic-file paths
- **THEN** the skill stops and prints `--spec cannot be used with several topic files. Run /sdlc:plan --spec <name>, or /sdlc:plan with topic files only.`

### Requirement: Pipeline order
The skill SHALL run Steps 0 to 7 in order: setup, discovery, decomposition, 5-lane critique, improve, lens review, fixes, link check, format check, handoff.

Main flow of a full-pipeline run:

```mermaid
sequenceDiagram
    actor User
    participant S as Skill
    participant PP as plan_prepare
    participant PM as plan_mark
    participant PS as plan_support
    participant SA as Subagent general-purpose
    participant LV as links_validate
    participant V as validate
    participant FS
    User->>S: /sdlc:plan request
    S->>PP: first call with userPrompt
    PP-->>S: runId, guardrails, openspec, lanes, lensReviewers
    S->>PP: second call with resolveTemplate true
    PP-->>S: template header, skeleton, routing
    S->>FS: write plan file skeleton
    S->>PM: plan-file marker
    S->>SA: Step 1 explorers, one per dimension
    SA->>PS: evidence_record
    S->>PS: evidence_digest poll, then evidence_get
    S->>FS: write Context, Research Findings, tasks
    S->>SA: Step 3 five lanes
    S->>PS: merge_results
    S->>PM: guardrailsEvaluated, then critiqueRan
    S->>FS: Step 4 revise plan
    S->>SA: Step 5 lens reviewers
    S->>FS: Step 6 apply fixes
    S->>LV: Step 6.5 check plan URLs
    S->>V: Step 6.6 plan_format
    S->>PM: done marker
    S->>User: handoff menu or ExitPlanMode
```

#### Scenario: Full pipeline
- **WHEN** `template.routing.pipelineMode` is `full` and `explorePack.manifestPath` is non-null with `scopeHintCount` above 3
- **THEN** the skill runs discovery fan-out, the Step 3 lanes, and the Step 5 review loop before Step 6.5

### Requirement: Mandatory state load
The skill SHALL call `plan_prepare({skipConfigCheck, fromOpenspec, userPrompt})` before any planning action. Only mode detection, requirement gathering, and OpenSpec change-name detection may come before it.

- When no spec or requirements are in context, the skill asks "What do you want to implement?" with AskUserQuestion first.
- The skill SHALL NOT read `.sdlc-v2/config.toml`, `.sdlc-v2/local.toml`, or other state files to get guardrails or plan state.
- The skill SHALL NOT call `plan_mark({marker: "skillInvoked"})`; `plan_prepare` writes it.
- It prints the "Context detection (from plan_prepare)" summary and the custom plan instructions from `style.instructions`.

#### Scenario: plan_prepare returns an error
- **WHEN** the first `plan_prepare` call errors
- **THEN** the skill prints the errors and stops

#### Scenario: No run tracked
- **WHEN** `runId` is empty or `(none)`
- **THEN** the skill stops with `plan needs a git repository to track its run`

### Requirement: OpenSpec gate check
When `openspec/config.yaml` exists and neither `--spec` nor a path into `openspec/changes/` was given, the skill SHALL classify the request before planning.

| Request | Action |
|---|---|
| Non-functional (refactor, config, docs, CI, deps, test-only) | Print ``OpenSpec detected — pass `--spec` to include spec context in planning.`` and continue without OpenSpec; no question |
| Functional, an active change matches the branch | Treat as `--spec <match>` and load that change |
| Functional, no match | AskUserQuestion with 3 options (below) |

| Option | Effect |
|---|---|
| 1. Create OpenSpec change (default) | Record the choice in Step 0. Author and stage the change artifacts from the reviewed plan at the end of Step 6 (see "OpenSpec artifact staging"). `--auto` takes this option without asking. |
| 2. Use existing change | List active changes from `openspec list --json`; load the chosen one |
| 3. Skip OpenSpec | Plan without OpenSpec; ship skips its OpenSpec steps with a reason |

- The question restates what OpenSpec is and what each option costs, per the decision-framing rule.
- No option tells the user to leave plan and run the CLI by hand.

#### Scenario: Functional change, user picks option 1
- **WHEN** the gate asks and the user selects "Create OpenSpec change" for `add-widget`
- **THEN** the plan header gets `**Source:** openspec/changes/add-widget/` and `**OpenSpec-Create:** add-widget`
- **AND** the skill calls no `openspec_*` action in Step 0

#### Scenario: Non-functional change
- **WHEN** the request is a refactor and no `--spec` was given
- **THEN** the skill prints ``OpenSpec detected — pass `--spec` to include spec context in planning.``
- **AND** it does not call AskUserQuestion

### Requirement: From-OpenSpec mode
When `fromOpenspec.valid` is true, the skill SHALL read the change's `proposal.md`, `design.md` (optional), every delta spec file listed by `openspec status --change <name> --json` (any depth under `specs/`), and `tasks.md` (optional), set `fromOpenspecDirect = true`, and skip the gate check and complexity routing.

- The plan header gets `**Source:** openspec/changes/<name>/` verbatim; `execute_state` init reads it later.
- `tasks.md` is the primary decomposition skeleton; structured discovery is skipped.
- Each task derived from an OpenSpec task carries an `**openspec-task:**` block with `change`, `ref`, `line`, `title`.
- Every OpenSpec task is covered by a plan task `ref` or listed under `## Out-of-scope OpenSpec tasks`.
- The skill never globs `specs/*.md` itself.

#### Scenario: Invalid change
- **WHEN** `--spec bad-name` is passed and `fromOpenspec.valid` is `false` with errors
- **THEN** the skill displays the errors and stops

#### Scenario: Nested delta specs
- **WHEN** the change has `specs/identity/user-auth/spec.md`
- **THEN** the skill reads that file as a delta spec

### Requirement: Template resolution and routing
After the gate check and routing, the skill SHALL call `plan_prepare` again with `resolveTemplate: true`, the `runId` of the first call, `fromOpenspecDirect`, `openspecInlineGenerate`, `lightweight`, `fileCount`, and the same first-call fields. It SHALL write `template.headerMarkdown` + `template.skeletonMarkdown` to the plan file.

| Scope | Normal mode | Plan mode |
|---|---|---|
| 1 file, clear change | Stop — tell the user no plan is needed | Lightweight plan |
| 2–3 files | Lightweight: no explorer fan-out, no Step 5 | Lightweight |
| 4+ files or unclear | Full pipeline | Full pipeline |
| Independent subsystems | Split into separate plans | Split |

- `template.routing.pipelineMode` (`full`, `lightweight`, `skip`) selects the branch; the "no plan needed" and "split" decisions stay with the skill.
- In Step 2, when requirements span independent subsystems, the skill asks with AskUserQuestion whether to proceed as one plan or split into N plans, and waits for the answer. `--auto` does not suppress this question.

#### Scenario: Lightweight routing
- **WHEN** `template.routing.pipelineMode` is `lightweight`
- **THEN** the skill skips explorer dispatch and the Step 5 review loop

#### Scenario: Template call names its run
- **WHEN** the first `plan_prepare` call returned `runId` `plan-main-20261026T084445Z`
- **THEN** the template-resolution call passes `runId: "plan-main-20261026T084445Z"`

### Requirement: Plan file location
The skill SHALL write the plan to exactly one file and record it with `plan_mark({marker: "plan-file", path})`.

- Plan mode: the path from "You should create your plan at `<path>`" is the only writable file.
- Normal mode order: user-given path, project `.claude/settings.json` `plansDirectory`, global `~/.claude/settings.json` `plansDirectory`, `~/.claude/plans/`.
- Normal-mode file name: `YYYY-MM-DD-<feature-name>.md`.
- Existing content is cleared and overwritten without asking, unless the post-compact resume path applies.
- Errors from the `plan-file` marker call are ignored.
- The skill creates no other scratch files; working state lives in the evidence store and checkpoints.

#### Scenario: Plan mode path
- **WHEN** a system-reminder says "Plan mode is active" and names a plan file
- **THEN** the skill writes only to that file and skips path resolution

### Requirement: Checkpoints and integrity markers
The skill SHALL record progress with `plan_mark`, one call at a time, and SHALL pass the `runId` of this session in each call.

| When | Call |
|---|---|
| Step 0, after the `plan-file` marker | `plan_mark({marker: "checkpoint", runId: "<runId>", path: "", data: {step: "0", iteration: 0}})` |
| Start of Step 1, before the path choice, on every path | `plan_mark({marker: "checkpoint", runId: "<runId>", path: "", data: {step: "1", iteration: 0}})` |
| Start of Steps 2, 3, 4, 5, 6, 6.5, 6.6, 7 | `plan_mark({marker: "checkpoint", runId: "<runId>", path: "", data: {step, iteration}})` |
| Fan-outs (Step 1 explorers, Step 3 lanes, Step 5 lenses or reviewer) | same, plus `expectedWriters` with the agent writers only, never the gate checks |
| After the `guardrail-compliance` lane result is merged | `plan_mark({marker: "guardrailsEvaluated", runId: "<runId>"})` |
| After every lane and both gate checks returned and merged | `plan_mark({marker: "critiqueRan", runId: "<runId>"})` |
| Before the Step 7 handoff branch | `plan_mark({marker: "done", runId: "<runId>"})` |

- `guardrailsEvaluated` and `critiqueRan` are written once per run, never on a re-dispatch.
- Steps 0–2 use `iteration: 0`; the first Step 3 and Step 5 rounds are `r1`.
- On a resume at step 1, a step 1 checkpoint with no `expectedWriters` means that no explorer started. The skill then runs Step 1 from its start.

#### Scenario: Critique marker waits for all lanes
- **WHEN** four of the five Step 3 lanes have returned
- **THEN** the skill has not called `plan_mark({marker: "critiqueRan", runId: "<runId>"})`

#### Scenario: Resume before the explorer dispatch
- **WHEN** the session resumes at step 1
- **AND** the step 1 checkpoint has no `expectedWriters`
- **THEN** the skill runs Step 1 from its start

#### Scenario: Done marker names its run
- **WHEN** the skill reaches the Step 7 handoff with `runId` `plan-main-20261026T084445Z`
- **THEN** it calls `plan_mark({marker: "done", runId: "plan-main-20261026T084445Z"})`

### Requirement: Post-compact resume
When the session context has an `Active plan (post-compact):` line whose plan file equals the designated plan file, the skill SHALL resume instead of starting over, with the `runId` of the `Resume with:` line of that banner.

| Condition | Action |
|---|---|
| No line, or plan file differs | Normal Step 0 |
| Match, `step 0` | Redo gate check and routing; call `plan_prepare({resume: true, resolveTemplate: true, skipConfigCheck: true, runId: "<runId of the Resume with: line>", …})` |
| Match, step 1 or later | `plan_prepare({resume: true, resolveTemplate: true, skipConfigCheck: true, runId: "<runId of the Resume with: line>"})`, then `plan_support({action: "evidence_digest", runId})`, then continue at `checkpoint.step` and `checkpoint.iteration` |
| `plan_prepare` returns `no active plan run`, `plan run <runId> not found` or `plan run <runId> is done` | Print `No active plan run to resume — starting a new plan.` and run normal Step 0 |
| `evidence_digest` errors | Print the error; stop; tell the user to re-invoke `/sdlc:plan` |

- The template is written only when the plan file is empty.
- At step 1, explorers marked `done` are kept; missing or stalled ones are not re-dispatched.
- After the resume, every later `plan_mark` call passes the same `runId`.

#### Scenario: No run to resume
- **WHEN** the resume `plan_prepare` call returns `no active plan run`
- **THEN** the skill prints `No active plan run to resume — starting a new plan.`
- **AND** runs Step 0 normally

#### Scenario: Resumed run was deleted
- **WHEN** the resume `plan_prepare` call returns `plan run <runId> not found`
- **THEN** the skill prints `No active plan run to resume — starting a new plan.`
- **AND** runs Step 0 normally

#### Scenario: Resume uses the banner run
- **WHEN** the banner has `Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:"plan-main-20261026T084445Z"})`
- **THEN** the skill calls `plan_prepare` with `runId: "plan-main-20261026T084445Z"`

### Requirement: Sub-agent run context
Every sub-agent prompt (explorer, lane, lens, reviewer, Gate A) SHALL end with the run-context footer: the custom plan instructions and the `plan_support` `evidence_record` calls for status `running` and `done`.

| Writer | Writer ID |
|---|---|
| Explorer | `explore-<slug>` (slug max 56 chars) |
| Lane | `lane-<name>-r<n>` |
| Lens | `lens-<lens>-r<n>` |
| Single reviewer | `reviewer-r<n>` |
| Gate A | `gate-a` |
| Main session | `main` |

- Explorers receive only the instructions part of the footer; their Coordination block carries the `evidence_record` calls.
- After each AskUserQuestion answer the skill records `D<n>` via `plan_support` `evidence_record` as writer `main`.
- `main` `evidence_record` calls never run in parallel.
- When a writer has no `done` evidence, the skill uses the Agent return text and records it as a `main` item.

#### Scenario: Evidence record fails in a sub-agent
- **WHEN** a lane's `evidence_record` call fails
- **THEN** the skill uses the lane's Agent return value and records it as `<writerId>-result` under `main`

### Requirement: Discovery fan-out
In the full pipeline with a non-null `explorePack.manifestPath`, the skill SHALL derive 3–7 task-specific dimensions and dispatch one explorer per dimension in a single message.

- Dispatch: `subagent_type: general-purpose`, `model` from the dimension, `run_in_background: true`, and no `isolation` value.
- Modes: `code`, `web`, `hybrid`. At least one `web` or `hybrid` dimension when `webResearchSignal` is true or the prompt names a new external technology.
- No `web` or `hybrid` dimension for a pure internal refactor when `webResearchSignal` is false.
- Dimension names are task-shaped, never a bare axis such as `architecture` or `tests`.
- Poll `plan_support({action: "evidence_digest", …, statusOnly: true})` about every 60 seconds.
- A writer listed as stalled or missing on two polls in a row is skipped and named in the brief's `## Zero-Finding Dimensions`.
- The brief is stored with `plan_support` `evidence_record` only when it contains at least one `F-<dim>-<n>` finding ID.
- The skill runs `rm -rf <explorePack.outDir>` at every stop point when `outDir` is not null.

| Path | Trigger | Action |
|---|---|---|
| Lightweight | `scopeHintCount <= 3` or no manifest | Inline exploration in one parallel message; no brief |
| Error fallback | `explorePack.error` set, or brief has no finding IDs | `learnings_log` append, then inline exploration |

#### Scenario: Brief without finding IDs
- **WHEN** the consolidated brief matches no `F-[A-Za-z0-9_-]+-[0-9]+`
- **THEN** the skill calls `learnings_log({action: "append", …})`, deletes the temp directory, and explores inline
- **AND** the plan is still produced

### Requirement: Structured discovery questions
The skill SHALL ask targeted AskUserQuestion questions when requirements are vague or several materially different approaches exist, and SHALL wait for answers.

- Questions come verbatim from `template.discoveryQuestions`; when empty, the fallback is Scope, Integration, Success.
- Each question starts with one sentence on what it decides, scaled to `style.audience`.
- Skipped when `fromOpenspecDirect` is true or the OpenSpec artifacts already answer the questions.
- A Step 2 approach question already resolved in Step 1 is not asked again.

#### Scenario: Vague request in interactive mode
- **WHEN** the request is a single ambiguous sentence and `--auto` is not set
- **THEN** the skill asks the discovery questions before decomposing

### Requirement: Gate A intake audit
When `openspecContext.requirements` is not null, the skill SHALL dispatch one audit sub-agent with `subagentType`, `model`, and `promptTemplatePath` from `intakeAuditDispatch`, and SHALL act on its `verdict`.

| Verdict | Action |
|---|---|
| `CRITICAL` | Block Step 2; offer (a) fix the change artifacts and re-run or (b) override, recorded in `## Intake Audit Caveats`. No `--auto` bypass. |
| `WARNING` / `SUGGESTION` | Add `## Intake Audit Caveats` and continue |
| `PASS` | Continue |

- Null `promptTemplatePath`: print `Gate A skipped — intake-verify-prompt.md not found.`
- Plan not OpenSpec-sourced: print `Gate A skipped — plan is not OpenSpec-sourced.`

#### Scenario: Critical intake finding
- **WHEN** the Gate A agent returns `verdict: "CRITICAL"` and `--auto` is set
- **THEN** the skill does not start Step 2 until the user chooses fix or override

### Requirement: Task format
The skill SHALL write every section in the active template's `## Required Sections` in template order (the order of the `template.skeletonMarkdown` skeleton, filled in place), and SHALL give every task the metadata `execute` needs. `plan-format-reference.md` `## Section Order` places only sections the template does not list; where the two disagree, the template order wins.

- Per task: `**Complexity:**`, `**Risk:**`, `**Depends on:**`, `**Verify:**`, `**Files:**`, `**Acceptance criteria:**`, `**Contract:**`, plus any `tasks.requiredFields`.
- Each task touches 1–5 files; a plan has at least 2 tasks.
- `Depends on` defaults to `none` and names a concrete artifact when set.
- `**Contract:**` renders its shape as a fenced block, table, or diff, not prose.
- The temporary `## Requirements` section is removed after Step 2.

#### Scenario: Task touching too many files
- **WHEN** a drafted task touches 8 files
- **THEN** the skill splits it into tasks of at most 5 files

### Requirement: Step 3 lane critique
The skill SHALL dispatch every `lanes[]` entry and one `validate({action: "plan_gates"})` call in one message, using `subagentType`, `model`, and `promptTemplatePath` from `plan_prepare` verbatim and no `isolation` value. It SHALL merge with `plan_support({action: "merge_results", laneResults, expectedGates: ["G1".."G22"]})`, with one entry for each lane and one entry for each `gateChecks[]` item.

```mermaid
sequenceDiagram
  participant S as plan skill
  participant V as validate
  participant A as lane agents
  participant M as plan_support
  S->>S: inline check G5, G6, G13, G15
  S->>V: plan_gates(file)
  S->>A: one Agent call for each lane
  V-->>S: findings
  A-->>S: lane results
  S->>M: merge_results(lanes, go-gates, inline-checks)
```

- Before the merge, the skill maps each lane's JSON to the tool's lane shape; it never passes the raw lane JSON.
- The skill names each lane by `lanes[i].name`, never by its index.

| `laneResults[]` field | Each lane except `dimension-coverage` | `dimension-coverage` (G17) | `go-gates` | `inline-checks` |
|---|---|---|---|---|
| `name` | `lanes[i].name` | `dimension-coverage` | `go-gates` | `inline-checks` |
| `status` | `pass` when `laneStatus` is `ok`; `fail` when `failed`, `timeout`, or no parseable JSON | `pass` when the G17 JSON parsed; `fail` on dispatch failure, timeout, malformed JSON, or null template | `pass` when `plan_gates` returned findings or none; `fail` when it returned an error | `pass` |
| `gateIds` | the lane's `gateIds` | `["G17"]` | `gateIds` of the `go-gates` gate check | `gateIds` of the `inline-checks` gate check |
| `issues[].gateId` | the gate of the issue | no issues | the finding `id` | `G5`, `G6`, `G13` or `G15` |
| `issues[].severity` | `blocking` when the issue has `blocking: true` or `severity: "error"`; otherwise `advisory` | no issues | `blocking` for an `error` finding, `advisory` for a `warning` finding | `advisory` |
| `issues[].summary` | `<taskRef>: <message>`, or `message` when `taskRef` is null | no issues | the finding `message` | `Task N: <issue>` |

- The mapping produces only lane `status` `pass` or `fail` and issue `severity` `blocking` or `advisory`; `merge_results` rejects any other value with a `DomainError` and merges nothing.
- The `dimension-coverage` lane is always in `laneResults`, so G17 is never a coverage gap; a failed `dimension-coverage` lane becomes an advisory note.
- A lane with null `promptTemplatePath` is not dispatched and becomes a synthetic entry with `status: "fail"` and one `blocking` issue.
- Exception: a null `dimension-coverage` template counts as empty advisory findings and is logged with `learnings_log`.
- A `plan_gates` error gives a `go-gates` entry with `status: "fail"` and one `blocking` issue `Gate check go-gates failed — <error>` with `gateId` `G3`.
- Step 3 does not edit the plan file.
- The `style-compliance` lane receives `styleGuideFile` and evaluates G22 (style compliance), including the STE rules that need meaning and each custom plan instruction.

#### Scenario: Missing lane template
- **WHEN** the `static-structural` lane has a null `promptTemplatePath`
- **THEN** the merged issues include a blocking issue `Lane static-structural skipped — promptTemplatePath null (template not found at prepare time)`

#### Scenario: Lane reports an error-severity issue
- **WHEN** the static-structural lane returns `laneStatus: "ok"` and an issue with `severity: "error"`, `blocking: true`, `taskRef: "Task 3"`, and `message: "No requirement for this task"`
- **THEN** the skill sends that lane with `status: "pass"` and an issue with `severity: "blocking"` and `summary: "Task 3: No requirement for this task"`
- **AND** `merge_results` returns `mergedStatus: Issues Found`

#### Scenario: Gate check finding
- **WHEN** `plan_gates` returns a finding with `id: G12`, `severity: error`, and `message: "Task 3: depends on nonexistent Task 9"`
- **THEN** the `go-gates` entry has `status: "pass"` and an issue with `gateId: G12`, `severity: "blocking"`, and `summary: "Task 3: depends on nonexistent Task 9"`

#### Scenario: Full gate coverage
- **WHEN** Step 3 merges the 5 lanes, the `go-gates` entry, and the `inline-checks` entry
- **THEN** `merge_results` returns no coverage gap for G1 to G22

### Requirement: Step 4 improve without a user touchpoint
The skill SHALL fix all Step 3 issues in the plan file without showing the plan to the user, then continue to Step 5.

- With guardrails configured, it writes `## Guardrail Compliance` (`Guardrail | Severity | Status | Rationale`).
- An error-severity guardrail failure it cannot fix triggers an offer of **harden** next to revision options; on selection it dispatches `Skill(harden)` with `--skill plan` and `--step "Step 4 — IMPROVE"`.
- Non-empty G17 findings are spliced in as `## Suggested Review Dimensions`.
- `## OpenSpec Appendix`: `plan_support({action: "openspec_appendix", …})` output when `fromOpenspecDirect`; drafted proposal, delta specs, and tasks with `<!-- openspec-target: <path> -->` markers when `openspecInlineGenerate`; otherwise `Not applicable — no OpenSpec change`.

#### Scenario: Unfixable guardrail in auto mode
- **WHEN** an error-severity guardrail blocks the plan and `--auto` is set
- **THEN** the skill does not offer **harden**

### Requirement: Step 5 review loop
Except for lightweight plans, the skill SHALL review the plan and loop through Step 6 at most `reviewLoop.maxRounds` times, a value that `plan_prepare` returns (5).

| Plan size | Dispatch |
|---|---|
| 8 or more tasks | All 3 `lensReviewers[]` in one message, `run_in_background: false`, model opposite to the plan author's |
| Fewer than 8 tasks | One reviewer from `plan-reviewer-prompt.md` with `{LENS}=all`, model opposite to the plan author's |

- The skill waits for every dispatched result before merging with `plan_support({action: "merge_results", lensResults})`; the iteration counter moves only then.
- Each lens result is sent as `name` = the lens, `status` = the `**Status:**` value as written (`Approved` or `Issues Found`; the tool ignores letter case), one `blocking` issue per `**Issues**` bullet, and one recommendation per `**Recommendations**` bullet.
- It regenerates `## Verification Scorecard` each round: dimension counts, traceability matrix, and a verdict.
- `Approved` ends the loop; Step 6 is a no-op. `Issues Found` goes to Step 6.
- After round `reviewLoop.maxRounds` with open blocking issues it summarizes them, asks with AskUserQuestion, and offers **harden** unless `--auto` is set. `--auto` does not suppress the question itself.
- The skill contains no hardcoded round number; every limit site reads `reviewLoop.maxRounds`.

#### Scenario: Review does not converge
- **WHEN** the fifth review round still has blocking issues
- **THEN** the skill surfaces the issues with AskUserQuestion instead of looping again

#### Scenario: Third round does not stop the loop
- **WHEN** the third review round still has blocking issues
- **THEN** the skill goes to Step 6 and runs round 4

#### Scenario: Seven-task plan
- **WHEN** the plan has 7 tasks and opus wrote it
- **THEN** the skill dispatches one reviewer with `{LENS}=all` on sonnet

#### Scenario: Eight-task plan
- **WHEN** the plan has 8 tasks
- **THEN** the skill dispatches all 3 `lensReviewers[]` in one message

### Requirement: Step 6 fixes and material change re-dispatch
The skill SHALL snapshot the plan with `plan_support({action: "material_snapshot"})` before fixes and compare with `plan_support({action: "material_compare"})` after. A material change SHALL trigger one merged re-dispatch of every lane except `dimension-coverage`, both gate checks, and all lenses.

- The merged re-dispatch adds the fixed entry `{name: "dimension-coverage", status: "pass", gateIds: ["G17"], passes: [], issues: []}`, so G17 is never a coverage gap.
- The merged re-dispatch counts as one iteration and merges with `merge_results` and `isRedispatch: true`.
- A Gate B `CRITICAL` verdict adds its findings to the Step 6 blocking issues.
- An error-severity guardrail finding in the re-dispatch triggers the same **harden** offer as Step 4.

#### Scenario: Wording-only fix
- **WHEN** Step 6 changes only wording
- **THEN** the change is not material
- **AND** only the Step 5 reviewers are dispatched again

#### Scenario: Material change in a later round
- **WHEN** a Step 6 fix in round 2 is material
- **THEN** the skill dispatches 4 lanes, the `plan_gates` call, the inline check, and the reviewers
- **AND** no `dimension-coverage` agent starts
- **AND** `laneResults` holds the fixed `dimension-coverage` entry

### Requirement: Hard gates before handoff
The skill SHALL pass two hard gates before Step 7. On failure it SHALL show the findings verbatim and ask the conclude question at the Gate point. It SHALL not go to Step 7 with findings.

| Gate | Call | Fails when |
|---|---|---|
| Step 6.5 links | `links_validate({file: <plan>, offline: false})` | Any result `status` is not `ok` |
| Step 6.6 format | `validate({action: "plan_format", file: <plan>, final, template})` | `findings` is not empty |

- Full pipeline: `final: true` and `template` set to `template.activeTemplatePath`.
- Lightweight: `final: false` and no `template`.

#### Scenario: Broken link
- **WHEN** `links_validate` returns a result with status other than `ok`
- **THEN** the skill lists the violations and asks the conclude question before Step 7

### Requirement: Handoff
The skill SHALL call `plan_mark({marker: "done"})` and then hand off without running `execute` or `ship` in the same turn.

- After the `done` call, it prints the `timing` text of the result verbatim, then each `warnings` line, before either branch.
- With a scorecard, it prints `Verification Scorecard: <verdict line> — see ## Verification Scorecard in the plan for details.`
- With a non-empty `styleReport.instructions`, it prints a self-check table (`# | Instruction | Followed? | Where`) with evidence from the plan file and fixes every "no" row first.
- Plan mode: announce the path with `ship` and `execute` options, then call ExitPlanMode.
- Normal mode: show the menu `ship`, `execute`, `done`; invoke the chosen skill with the Skill tool.
- After writing the plan it appends a learning entry with `learnings_log`.

#### Scenario: Normal mode handoff
- **WHEN** the plan passes both hard gates in normal mode
- **THEN** the skill shows `ship`, `execute`, `done`
- **AND** on `done` it ends without further action

#### Scenario: Timing report printed
- **WHEN** `plan_mark({marker: "done"})` returns `timing`
- **THEN** the skill prints the `timing` text before the plan-mode or normal-mode branch

### Requirement: OpenSpec artifact staging
When the user picks **Create OpenSpec change**, the skill SHALL author each artifact at the end of Step 6 from the reviewed plan file, in the order of `artifacts` returned by `plan_support({action:"openspec_instructions"})`, using each artifact's `template`, `instruction`, `context`, and `rules` from that result as the template source (not the OpenSpec CLI directly), and SHALL save them only through `plan_support({action:"openspec_stage"})`.

- Step 0 writes only the `**Source:** openspec/changes/<name>/` and `**OpenSpec-Create:** <name>` header lines.
- Authoring runs once, right before Step 6.5, on every path that reaches Step 6.5.
- The skill never writes under `openspec/` and never runs `openspec new change` itself, in plan mode or normal mode.
- `context` and `rules` constrain the content; they are not copied into the artifact.
- When `openspec_stage` returns `valid: false`, the skill fixes the artifacts and stages again, at most 5 times, then shows the CLI output and stops.
- On `valid: true`, the `**OpenSpec-Create:**` line becomes `**OpenSpec-Staging:** .sdlc-v2/openspec-staging/<name>/`. The `**Source:**` line stays.
- Before authoring, the `## OpenSpec Appendix` holds `[TBD — authored at the end of Step 6]`. After authoring, it holds only the link to the staging dir and the requirement-to-task table; it never holds spec content.

Plan header states on the Create path:

```mermaid
stateDiagram-v2
  [*] --> CreatePending: "Step 0: Create chosen"
  CreatePending --> Staged: "end of Step 6: valid true"
  CreatePending --> Stopped: "5th valid false"
  Staged --> Staged: "rejected handoff: authored again"
  class CreatePending new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

#### Scenario: Plan mode
- **WHEN** plan mode is active and the user picks **Create OpenSpec change** for `add-widget`
- **THEN** the only files written are the plan file and files under `.sdlc-v2/openspec-staging/add-widget/`

#### Scenario: Validation keeps failing
- **WHEN** `openspec_stage` returns `valid: false` five times in a row
- **THEN** the skill shows the last CLI output and stops without a plan handoff

#### Scenario: Nothing staged before review
- **WHEN** Step 0 records **Create OpenSpec change** for `add-widget`
- **THEN** `.sdlc-v2/openspec-staging/add-widget/` is not written before Step 6 ends

#### Scenario: Review fix reaches the specs
- **WHEN** a Step 6 fix adds a requirement to the plan
- **THEN** the staged delta spec files hold that requirement
- **AND** the staged `tasks.md` lists every final plan task

### Requirement: OpenSpec artifacts follow plan guardrails
The skill SHALL apply the active plan guardrails to OpenSpec artifacts before the guardrail lane runs.
- Create: the skill SHALL treat `guardrails` from `openspec_instructions` as constraints when it authors
  `design` and `tasks` at the end of Step 6. The staged `tasks.md` SHALL list one checkbox entry per final
  plan task, in plan order.
- Existing change: Gate A SHALL receive the guardrails. A task or design decision that conflicts with an
  `error` guardrail is a `WARNING` finding; with a `warning` guardrail, a `SUGGESTION`. Guardrail findings
  never make the verdict `CRITICAL`.

#### Scenario: Create flow authors tasks from the final plan
- **WHEN** the guardrail lane splits plan task 3 into two tasks
- **THEN** the staged `tasks.md` lists both tasks

#### Scenario: Create flow re-stages tasks
- **WHEN** the guardrail lane splits plan task 3 into two tasks
- **THEN** the staged `tasks.md` lists both tasks and `stage.json` has a new `validatedAt`

#### Scenario: Existing change breaks a guardrail
- **WHEN** `tasks.md` adds a dependency and guardrail `no-new-deps` (severity `error`) is active
- **THEN** Gate A returns a `WARNING` naming `no-new-deps` and the task line
- **AND** the plan lists it under `## Intake Audit Caveats`

### Requirement: Grouped OpenSpec changes are rejected
When `plan_prepare` reports a grouped change warning, the skill SHALL show the warning message verbatim and SHALL NOT offer the grouped change as an option.

#### Scenario: Grouped change present
- **WHEN** `openspec/changes/grp/demo/` exists
- **THEN** the skill prints the `nested_change_directory` message, which tells the user to rename the change to a flat name such as `grp-demo`
- **AND** `grp` and `grp/demo` are not in the "Use existing change" list

### Requirement: Structured decision recording
Before handoff, the skill SHALL record every `## Key Decisions` entry with one `plan_mark({marker:"criticalDecisions", data:{decisions:[...]}})` call, each entry `{key, choice, rejected, reason}`, where `rejected` lists `{option, why}` for each alternative the plan considered and did not choose.

#### Scenario: Decision with a rejected alternative
- **WHEN** the plan chooses merge over rebase for base sync
- **THEN** the recorded entry is `{key:"base-sync-method", choice:"merge", rejected:[{option:"rebase", why:"rewrites committed wave SHAs"}], reason:"..."}`

### Requirement: Writing guide applied
The skill SHALL write every narrative section of the plan per `style.writingGuide` from `plan_prepare`, and SHALL print the style settings and every `style.warnings` entry in Step 0 and on resume.

- The skill does not hardcode writing rules; the guide replaces them.
- The skill marks new and changed Mermaid nodes only with the two classDefs in the guide, in the plan file and in OpenSpec artifacts.
- G22 issues from the `guardrail-compliance` lane are fixed in Step 4 like other blocking issues.

#### Scenario: Warning shown at start
- **WHEN** `style.warnings` has one entry
- **THEN** Step 0 prints that entry under the style settings line

### Requirement: Style report at handoff
Before the instruction self-check and the Step 7 menu, the skill SHALL call `validate({action: "plan_style", file: <plan>})`, adding `template` on the full pipeline, and SHALL print `styleReport` as a table with one row per measured section, then the banned-phrase hits, the STE hits, and the diagram contrast hits.

#### Scenario: Report printed
- **WHEN** Step 6.6 passes
- **THEN** Step 7 prints the style report table above the `ship` / `execute` lines

### Requirement: Contract legend section
The shipped plan template SHALL require `## How to read a task Contract` in place of `## Contract Examples`. Step 2 SHALL write it as one intro sentence and one table with the columns `Key | What it pins | Why the executor needs it | See`, one row per Contract key (`shape`, `names`, `mirror`, `decisions`, `sync`, `example`). Each `See` cell SHALL name a real `Task N` of the same plan, or `not used`. The skill SHALL NOT copy the worked examples from `plan-format-reference.md` into the plan.

- When a project template still lists `Contract Examples`, the skill writes the same legend under that heading.

#### Scenario: Default template
- **WHEN** a plan uses the shipped template
- **THEN** the plan has `## How to read a task Contract` with 6 table rows
- **AND** each `See` cell names a task of that plan or says `not used`

#### Scenario: Old project template
- **WHEN** the active template lists `Contract Examples`
- **THEN** the plan has `## Contract Examples` with the legend table

### Requirement: Create flow resume by header line
On a resume, the skill SHALL read the Create state from the plan header line and SHALL NOT ask the OpenSpec gate question again when the header has an `**OpenSpec-Create:**` or `**OpenSpec-Staging:**` line.

| Checkpoint step | Header line | Action |
|---|---|---|
| before `6.5` | either line | Author nothing now; authoring runs at the end of Step 6 |
| `6.5` or later | `**OpenSpec-Staging:**` | Stage the files on disk again with all files; do not author again |
| `6.5` or later | `**OpenSpec-Create:**` | Run the end-of-Step-6 authoring once |
| any | neither line | Ask the gate question again at step 0 |

#### Scenario: Resume after authoring
- **WHEN** the session resumes at step `6.6` and the header has `**OpenSpec-Staging:** .sdlc-v2/openspec-staging/add-widget/`
- **THEN** the skill calls `openspec_stage` once with every file from that directory except `stage.json`
- **AND** it does not call `openspec_instructions`

#### Scenario: Resume before authoring
- **WHEN** the session resumes at step `3` and the header has `**OpenSpec-Create:** add-widget`
- **THEN** the skill does not ask the gate question
- **AND** it stages nothing before Step 6 ends

### Requirement: OpenSpec files authored again after rejected handoff
When the user rejects the plan-mode handoff with feedback, or replies with a change in normal mode, the skill SHALL change the plan for the feedback and ask the conclude question. On Conclude, a plan with an `**OpenSpec-Staging:**` line SHALL author all OpenSpec files again from the changed plan file and stage them with all files before the next handoff.

- The skill reads and writes no plan run state on this path. It makes no `plan_mark` call and no `evidence_record` call.
- It calls `links_validate` and `validate` with action `plan_format` and `final: true` before the next ExitPlanMode.
- The `openspec_stage` attempt counter starts at 0, with the same 5-attempt rule.
- The `## OpenSpec Appendix` table is replaced in full from the new files.

#### Scenario: Feedback changes a requirement
- **WHEN** the user rejects ExitPlanMode with feedback that removes a plan task
- **THEN** the staged `tasks.md` no longer lists that task
- **AND** the skill calls ExitPlanMode again

#### Scenario: Plan without staging
- **WHEN** the user rejects ExitPlanMode and the plan header has no `**OpenSpec-Staging:**` line
- **THEN** the skill calls no `openspec_*` action
- **AND** the skill asks the conclude question

### Requirement: Review round record
At each exit of a Step 5 review round, the skill SHALL call `plan_mark` marker `review-round` with the round, status, found, fixed, and lens verdicts. A failed call SHALL not stop the skill.

```mermaid
sequenceDiagram
  participant Skill
  participant PS as plan_support
  participant PM as plan_mark
  Skill->>PS: merge_results
  PS-->>Skill: mergedStatus, blockingCount
  Skill->>PM: review-round
```

#### Scenario: Approved round
- **WHEN** round 2 merges with `mergedStatus: "Approved"`
- **THEN** the skill calls `review-round` with `round: 2`, `found: 0`, `fixed: 0` before Step 6.5

#### Scenario: Round with fixes
- **WHEN** round 1 merges with `blockingCount: 4` and Step 6 fixes 4 issues
- **THEN** the skill calls `review-round` with `round: 1`, `found: 4`, `fixed: 4`

#### Scenario: Last round with open issues
- **WHEN** round 5 ends with blocking issues
- **THEN** the skill calls `review-round` for round 5 before it asks the user

#### Scenario: Single reviewer
- **WHEN** the round uses one reviewer and no lenses
- **THEN** `lenses` is `[{name: "all", verdict: "<mergedStatus>"}]`

#### Scenario: Call fails
- **WHEN** the `review-round` call returns an error
- **THEN** the skill prints the error and continues the review loop

### Requirement: Round record carries finding IDs
The Round record call SHALL pass `findings` as `{id, fixed}` from the `allIssues` IDs of that round. Round 1 SHALL also pass each Step 3 guardrail finding with `fixed: true`. Step 3 SHALL store its guardrail findings as evidence item `S3-guardrail-findings`.

#### Scenario: Round 1
- **WHEN** round 1 has lens finding `f-3a9c1e07` and Step 3 stored guardrail finding `f-0b77d2c4`
- **THEN** the round 1 record has both IDs

#### Scenario: Approved round
- **WHEN** a round after round 1 is Approved
- **THEN** the record has `found: 0`, `fixed: 0`, `findings: []`

### Requirement: Choice for each open finding at the repair limit
After the last review round ends with blocking issues, the skill SHALL ask one question for each open blocking finding, 4 for each AskUserQuestion call, with the choices `accepted`, `rejected`, and `stop`. It SHALL store the answers with `plan_mark` `review-outcome` and follow its `next`.

#### Scenario: All accepted or rejected
- **WHEN** every open finding gets `accepted` or `rejected`
- **THEN** the plan is handed off
- **AND** each accepted finding is listed in Deviations

#### Scenario: Stop answer
- **WHEN** the first batch of 4 questions has one `stop` answer
- **THEN** the skill asks no second batch
- **AND** the plan is not handed off

#### Scenario: Too many findings
- **WHEN** more than 200 blocking findings are open
- **THEN** the skill asks no question and reports the open findings

#### Scenario: No AskUserQuestion
- **WHEN** AskUserQuestion is not available
- **THEN** the skill stops and reports the open findings

### Requirement: Hand-off offers openspec-save
When the plan has an `**OpenSpec-Staging:**` line, the hand-off menus SHALL list `openspec-save` with the command `/sdlc:openspec-save --plan <plan path>`. Without that line, the menus SHALL not list it.

#### Scenario: Staged change
- **WHEN** the final plan has `**OpenSpec-Staging:** .sdlc-v2/openspec-staging/add-widget/`
- **THEN** the menu lists `openspec-save — save the OpenSpec change as its own PR first`

### Requirement: Awaited inline lane dispatch
The skill SHALL dispatch every Step 3 lane in one message as foreground Agent calls, with the filled prompt text inline, together with the `validate({action: "plan_gates"})` call, and SHALL NOT poll `evidence_digest` or the evidence directory for lanes, lenses, the reviewer, or Gate A.

```mermaid
sequenceDiagram
  participant S as plan skill
  participant V as validate
  participant A as lane agents
  S->>V: plan_gates(file)
  S->>A: one Agent call for each lane, prompts inline
  V-->>S: findings
  A-->>S: one result for each lane
  S->>S: merge_results
```

#### Scenario: Denied dispatch
- **WHEN** the permission check denies one lane dispatch
- **THEN** the skill sends that dispatch again one time
- **AND** a second denial merges that lane with status `fail`

#### Scenario: Prompt delivery
- **WHEN** the skill dispatches a lane
- **THEN** the Agent prompt holds the filled template text and does not tell the agent to read its instructions from a file

### Requirement: Format pre-check
At the end of Step 2, the skill SHALL call `validate` with `action: "plan_format"` and `final: false`, fix the findings, and stop after 3 calls.

#### Scenario: Findings left after 3 calls
- **WHEN** the third `plan_format` call still returns findings
- **THEN** the skill goes to Step 3
- **AND** the Step 6.6 format gate blocks the handoff until the findings are fixed

### Requirement: Guardrail lane reads plan text only
The `guardrail-compliance` lane SHALL judge G14 from the plan text only, and SHALL report a guardrail that needs source proof without a file:line citation as an issue.

#### Scenario: Missing citation
- **WHEN** a guardrail needs proof from source and the plan cites no file:line
- **THEN** the lane reports a G14 issue for the missing citation
- **AND** the lane opens no source file

### Requirement: Inline gate check
The skill SHALL judge the warning gates G5, G6, G13 and G15 in the main session before the Step 3 lane dispatch. It SHALL send the result as the `inline-checks` entry of `merge_results`, with every issue `advisory`.

#### Scenario: Task with no brief citation
- **WHEN** the run has a brief and a Standard task cites no `F-<dim>-<n>` id
- **THEN** the `inline-checks` entry holds an `advisory` issue with `gateId: G15`

#### Scenario: No brief
- **WHEN** `briefPath` is none
- **THEN** the `inline-checks` entry holds no G15 issue

#### Scenario: Wrong classification
- **WHEN** a task touches one file and its Complexity is `Complex`
- **THEN** the `inline-checks` entry holds an `advisory` issue with `gateId: G6`

#### Scenario: Resume at step 3
- **WHEN** the session resumes at step 3
- **THEN** the skill runs the inline check again and starts no sub-agent for it

### Requirement: Gate check retry
When a `go-gates` entry has `status: "fail"`, the skill SHALL apply the error's Suggestion, call `validate({action: "plan_gates"})` again one time, and fix its findings. After a second error, it SHALL add a Deviations row, keep the issue open, and set `materialChangeDetected = true`.

```mermaid
stateDiagram-v2
  [*] --> Failed
  Failed --> Retried: apply Suggestion, call plan_gates again
  Retried --> Fixed: no findings, or findings returned and fixed
  Retried --> Deviation: second error, Deviations row added, issue stays open
  Fixed --> [*]
  Deviation --> [*]
```

#### Scenario: Retry returns findings
- **WHEN** the Step 3 `plan_gates` call failed and the retry returns a G10 finding
- **THEN** the skill fixes the G10 finding in the plan file
- **AND** the flow continues Step 4

#### Scenario: Retry fails again
- **WHEN** the retry of `plan_gates` returns an error
- **THEN** the plan has a Deviations row that names G3, G4, G8, G9, G10, G12, the G18 no-visual-block floor and the error, with `asked=no`
- **AND** `materialChangeDetected` is true, so round 2 runs `plan_gates` again

#### Scenario: Retry in Step 6
- **WHEN** a merged re-dispatch gives the synthetic issue `Gate check go-gates failed`
- **THEN** a retry with no findings records that issue as `fixed: true`
- **AND** a retry with findings fixes them, records the issue as `fixed: true`, and sets `materialChangeDetected = true`
- **AND** a second error adds a Deviations row, records the issue as `fixed: false`, and sets `materialChangeDetected = true`

### Requirement: Run ID on every plan call
The skill SHALL pass the `runId` of this session in every `plan_mark` call and in every `plan_prepare` call with `resume` or `resolveTemplate`, also for the calls that other requirements of this spec show in short form.

- The first `plan_prepare` call has no `runId`: it creates the run.
- The `runId` comes from the first call result, or after a compaction from the `Resume with:` line.
- The `plan-file` marker call keeps its rule: its errors are ignored.

#### Scenario: Mid-run run not found
- **WHEN** a `plan_mark` call returns `plan run <runId> not found` in the middle of a run
- **THEN** the skill tells the user that the run state is gone
- **AND** starts a new plan with `plan_prepare` and no `runId`

#### Scenario: Second session on the same branch
- **WHEN** another plan session starts a newer run on the same branch
- **THEN** each `plan_mark` call of this session still writes to the run of this session

### Requirement: Several preplan topic files
With two or more paths, the skill SHALL read each preplan topic file in argument order, SHALL number the R-items across all files, and SHALL ask one Structured discovery question for each conflict between two files.

#### Scenario: Two topic files
- **WHEN** the user runs `/sdlc:plan ".sdlc-v2/preplan/2026-10-29-a.md" ".sdlc-v2/preplan/2026-10-29-b.md"`
- **THEN** the requirements of file a come before those of file b, numbered R1 to Rn without a restart

#### Scenario: Per-topic entries
- **WHEN** two topic files are read
- **THEN** `## Key Decisions` has one Non-goals bullet and one Smallest cut bullet for each topic, with the topic name first

#### Scenario: Per-topic contract bullets
- **WHEN** two topic files each hold a live block with the label line `**#2 Endpoint: POST /x**`
- **THEN** each `Contract Endpoint: POST /x` bullet in `## Key Decisions` starts with the name of its topic

#### Scenario: Conflict under auto mode
- **WHEN** `--auto` is set and two files have decisions that contradict each other
- **THEN** the skill takes the decision of the earlier file
- **AND** it adds a `## Deviations & assumptions` row with `asked=no`

#### Scenario: Source header
- **WHEN** two topic files are read and the OpenSpec gate check sets no source
- **THEN** `**Source:**` lists both paths separated by `, `

#### Scenario: Path that is not a topic file
- **WHEN** the second path is `README.md`
- **THEN** the skill stops and prints `README.md is not a preplan topic file. Run /sdlc:plan with topic files only, or with one requirements file.`

### Requirement: Handoff validation adds the OpenSpec rule
The skill SHALL pass `handoff: true` in the Step 6.6 `plan_format` call and in the rejected-handoff rerun, and SHALL NOT pass it in the Step 2 format pre-check. A PF15 finding stops the run before Step 7, so the skill does not call ExitPlanMode.

#### Scenario: Unauthored change at Step 6.6
- **WHEN** the Step 6.6 `plan_format` call returns a PF15 finding
- **THEN** the skill shows the finding and its `fix`
- **AND** the skill does not call ExitPlanMode

#### Scenario: Format pre-check
- **WHEN** the Step 2 format pre-check runs on a plan with `**OpenSpec-Create:**`
- **THEN** the call has no `handoff` field and returns no PF15 finding

### Requirement: Conclude question
The skill SHALL ask one conclude question, "Is this all? Conclude the plan?", with the options Conclude (Recommended), Change more and Stop. Before it asks, it SHALL restate the current step, the steps that are left, the open findings and the plan file path.

#### Scenario: Free-text answer
- **WHEN** the user answers the conclude question with free text
- **THEN** the skill applies the text as one more change
- **AND** the skill asks the conclude question again

#### Scenario: Auto mode
- **WHEN** `--auto` is set
- **THEN** the skill takes Conclude with no question

### Requirement: Conclude question points
The skill SHALL ask the conclude question at three points only: a user message before the done marker, findings at Step 6.5 or Step 6.6, and a change request after the Step 7 handoff.

#### Scenario: Mid-run message, Conclude
- **WHEN** a user message in Steps 1 to 7 before the done marker answers no skill question
- **AND** the user picks Conclude
- **THEN** the skill continues at the saved step and runs every step that is left

#### Scenario: Gate findings, Conclude
- **WHEN** Step 6.6 returns findings and the user picks Conclude
- **THEN** the skill fixes the findings, runs Step 6.6 again and counts one try

#### Scenario: Gate findings, Change more
- **WHEN** a gate has findings and the user picks Change more
- **THEN** the skill applies the next change and runs Step 6.5 again

#### Scenario: After handoff, Stop
- **WHEN** the user asks for a change after the handoff and then picks Stop
- **THEN** the skill ends with no state call and the plan file stays as it is

#### Scenario: Message during gate findings
- **WHEN** a user message arrives while a gate has findings
- **THEN** the skill uses the mid-run point
- **AND** the question lists the gate findings as open findings

### Requirement: Gate fix limit
At a gate, the skill SHALL make at most 3 fix tries for each gate and SHALL store the count, so a resume after a compaction keeps it.

#### Scenario: Third try fails in an interactive run
- **WHEN** the gate still has findings after 3 tries
- **THEN** the conclude question has no Conclude option
- **AND** it offers only Change more and Stop

#### Scenario: Third try fails under auto
- **WHEN** `--auto` is set and the gate still has findings after 3 tries
- **THEN** the skill takes Stop and prints the findings

### Requirement: Conclude stop rule
When the user picks Stop before the done marker, the skill SHALL call `plan_mark` with marker `stopped` and the run ID, SHALL stop each Step 1 explorer that still runs, and SHALL print the plan file path and the step.

#### Scenario: Explorer not stopped
- **WHEN** `TaskStop` fails for an explorer
- **THEN** the skill prints `Warning: <writerId> not stopped, it can still run.`
- **AND** the skill adds the writer ID to `notStopped`

#### Scenario: Marker call fails
- **WHEN** the `stopped` call returns an error
- **THEN** the skill prints the error and ends the plan

### Requirement: Topic contracts bind plan tasks
When a preplan topic file has `## Contracts` blocks, the plan skill SHALL write one `## Key Decisions` bullet `Contract <Kind>: <name>` and one requirement item for each block whose label lists a live `## Decisions` row, and the task that builds that surface SHALL copy the block into the `shape` of its `**Contract:**`.

- The `No contract:` line adds nothing.
- A task that changes the shape adds one `## Deviations & assumptions` row that names the contract.

#### Scenario: Live block
- **WHEN** the topic file holds the block `**#2 Endpoint: POST /api/topics**` and row 2 is live
- **THEN** `## Key Decisions` holds the bullet `Contract Endpoint: POST /api/topics` with the block
- **AND** one requirement item records the contract
- **AND** the task that builds the endpoint copies the block into the `shape` of its `**Contract:**`

#### Scenario: Block of a row that is not live
- **WHEN** a label line lists only `#4` and row 4 starts with `Dropped:`
- **THEN** the plan has no Key Decisions bullet and no requirement item for that block

#### Scenario: No-contract line
- **WHEN** `## Contracts` holds `No contract: #1, #5.`
- **THEN** that line adds no Key Decisions bullet and no requirement item

#### Scenario: Missing contracts in an interactive run
- **WHEN** `## Contracts` is empty or absent, or a live row has no contract answer, and `--auto` is not set
- **THEN** the skill asks one Structured discovery question: `Which endpoints, data shapes, config keys or messages does this change add or change, and what is the exact shape of each?`

#### Scenario: Missing contracts under auto mode
- **WHEN** `## Contracts` is empty and `--auto` is set
- **THEN** the skill asks no question
- **AND** `## Key Decisions` holds the bullet `Contracts: not stated for <the Decision text of each live row with no answer>; each task decides its Contract shape`
- **AND** `## Deviations & assumptions` has one row with `asked=no`

#### Scenario: Template with no Key Decisions
- **WHEN** the active plan template does not list `## Key Decisions`
- **THEN** the skill records each live contract as a requirement item only

### Requirement: Run card for a plan run
The plan skill SHALL call `dashboard_card` with the `runId` of the run after the step 0 checkpoint, and at each exit after the start card. The skill SHALL NOT make a card call after the step 3 checkpoint or after a review round record. Each call SHALL come after the state write that it shows.

Order of the card calls in a plan run:

```mermaid
sequenceDiagram
  participant S as plan skill
  participant T as dashboard_card
  S->>T: runId (after checkpoint 0)
  S->>T: runId, final true (after the done or stopped marker)
```

#### Scenario: Plan run with two review rounds
- **WHEN** a plan run has 2 review rounds and ends with the done marker
- **THEN** the skill calls `dashboard_card` 2 times: 1 start card and 1 call with `final` true

#### Scenario: Lightweight plan
- **WHEN** the plan skips the review loop
- **THEN** the skill shows the start card and the end card

#### Scenario: User stop
- **WHEN** the user picks Stop and the start card came before
- **THEN** the skill calls `dashboard_card` with `final` true after the `stopped` marker and after the stop of the explorers
- **AND** it then prints the plan path and the step

#### Scenario: Error after the start card
- **WHEN** the run ends with an error after the start card
- **THEN** the skill calls `dashboard_card` with `final` true before it prints the error

#### Scenario: OpenSpec files fail
- **WHEN** the skill stops with no handoff because `openspec_instructions` or `openspec_stage` fails, or because `openspec_stage` refuses the change name 3 times
- **THEN** the skill calls `dashboard_card` with `final` true before it prints the error

#### Scenario: Split question with no question tool
- **WHEN** the requirements need a split and AskUserQuestion is not available
- **THEN** the skill calls `dashboard_card` with `final` true before it reports the proposed split

#### Scenario: Run ends before the start card
- **WHEN** the run ends before the step 0 checkpoint
- **THEN** the skill makes no card call
- **AND** it prints `Run card: not shown, the run did not start.`

#### Scenario: Rejected handoff
- **WHEN** the user rejects the handoff with feedback
- **THEN** the skill makes no card call
- **AND** it prints `Run card: not updated after the handoff.`

#### Scenario: Run state gone at a round record
- **WHEN** the round record call returns `plan run <runId> not found`
- **THEN** the skill makes no card call

#### Scenario: Review round recorded
- **WHEN** the skill makes a review round record call
- **THEN** the skill makes no card call

#### Scenario: Run state gone
- **WHEN** a tool call returns `plan run <runId> not found` and a new plan starts
- **THEN** the skill prints `Run card: the old run gets no end card. The new run gets its own cards.`

### Requirement: Text card of a plan run
When the `next` of a card result starts with `This client shows no card`, the plan skill SHALL print the `text` field unchanged in a code block and SHALL keep the later card calls. The skill MUST NOT start the dashboard for the card.

#### Scenario: Client shows no card
- **WHEN** the `next` of a card result starts with `This client shows no card`
- **THEN** the skill prints the `text` field unchanged, in a code block
- **AND** the skill calls `dashboard_card` again at the next card point
- **AND** the skill makes no `dashboard` `ensure` call

#### Scenario: Long text card
- **WHEN** the `text` field has more than 80 lines
- **THEN** the skill prints its first 80 lines, then `(card text cut at 80 lines).`

### Requirement: Run card after a compaction
After a context compaction, the plan skill SHALL NOT show a second start card for the same run, and SHALL make the end card call.

#### Scenario: Compaction at checkpoint 0
- **WHEN** the run resumes at checkpoint 0 and the skill cannot tell that the start card was shown
- **THEN** the skill makes no start card call
- **AND** it prints `Run card: start card not shown after a compaction.`

#### Scenario: Compaction at a later checkpoint
- **WHEN** the run resumes at checkpoint 5
- **THEN** the skill makes no start card call and prints no line about it
- **AND** it shows the end card at the exit

### Requirement: Card failures never stop the plan
A `dashboard_card` error MUST NOT stop the plan run and MUST NOT count as a gate try. The skill SHALL print one warning line at the first card error of the run and nothing at a later card error.

#### Scenario: First card error
- **WHEN** `dashboard_card` returns an error for the first time in the run
- **THEN** the skill prints `Warning: run card not shown — ` and the first line of the error, at most 200 characters, in a code span
- **AND** the run continues with the same step

#### Scenario: Card fails again
- **WHEN** `dashboard_card` returns an error and an earlier card call of the run failed
- **THEN** the skill prints no warning
- **AND** the run continues with the same step

### Requirement: Past failures in the dimension coverage lane
The dimension coverage lane SHALL read past failures with `learnings_log({action: "read", limit: 50})` and SHALL read no log file. When the tool is not available, the lane SHALL continue with no past failures and SHALL say so in its result.

#### Scenario: Tool not available
- **WHEN** the lane cannot call `learnings_log`
- **THEN** the lane returns its findings with a note that no past failures were read

### Requirement: Topic file record
When the requirements are one or more preplan topic files, the plan skill SHALL record them in Step 1 as the `main` evidence item `topic-files`. The item SHALL hold one line `<absolute path>\t<topic name>` for each file, in argument order. The topic name SHALL be the text after `# Preplan: ` on the first line. The plan SHALL skip the Working notes section and the Plan line of a topic file.

#### Scenario: Two topic files
- **WHEN** a plan starts from two topic files
- **THEN** the `topic-files` item has two lines, in argument order

#### Scenario: Requirements file that is not a topic file
- **WHEN** a plan starts from a file that is not a topic file
- **THEN** the skill records no `topic-files` item

### Requirement: Topic files marked planned
In Step 7, after `criticalDecisions` and before the `done` marker, the plan skill SHALL call `preplan_write` with `topicStatus: "planned"` and `planFile` set to the plan file path, once for each line of the `topic-files` item. A plan that stops or fails before these calls SHALL mark nothing. A failed mark SHALL NOT stop the plan.

#### Scenario: Plan done from two topic files
- **WHEN** a plan from two topic files reaches Step 7
- **THEN** each topic file has `**Status:** planned` and `**Plan:** <plan file path>`

#### Scenario: Mark fails
- **WHEN** one `preplan_write` call returns an error
- **THEN** the skill prints `Warning: topic <topic> not marked planned — <error text>.`, then the `## Do this` text of the error in a code block, and continues

#### Scenario: Record missing
- **WHEN** the `evidence_get` result lists the `topic-files` item under not found
- **THEN** the skill prints `Topic files not marked planned: no topic-files record.` and goes on to the `done` marker

#### Scenario: Record read fails
- **WHEN** the `evidence_get` call for the `topic-files` item returns an error
- **THEN** the skill prints `Topic files not marked planned: the topic-files record was not read — <error text>.` and goes on to the `done` marker

#### Scenario: Values shown as data
- **WHEN** a warning line holds a topic name, a path or an error text
- **THEN** the skill prints the value in a code span, at most 200 characters, with a token, key or password replaced by `***`

#### Scenario: Topic name picks another file
- **WHEN** the returned `preplanFile` differs from the recorded path
- **THEN** the skill prints `Warning: topic <topic> names <preplanFile>, not <path>.`

#### Scenario: Plan stops
- **WHEN** the user stops the plan before Step 7
- **THEN** no topic file changes

### Requirement: Research question in Step 1
For a requirement that needs outside facts, Step 1 SHALL ask one AskUserQuestion with the options **Run research (Recommended)** and **Skip**, after the explorers return. On **Run research** it SHALL call `Skill(sdlc:research, "--caller plan:<runId> --topic \"<t>\" --question \"<q>\"")`.

```mermaid
sequenceDiagram
  participant U as user
  participant P as plan skill
  participant R as research skill
  participant T as plan_support tool
  P->>U: Run research or Skip
  U-->>P: Run research
  P->>T: evidence_record, D item
  P->>R: Skill(sdlc:research, --caller plan:RUNID ...)
  R-->>P: return lines
  P->>T: evidence_record, RS item
```

#### Scenario: Auto run
- **WHEN** `/sdlc:plan --auto` reaches a requirement that needs outside facts
- **THEN** Step 1 asks no question
- **AND** the research run starts
- **AND** the plan file has a `## Deviations & assumptions` row with `asked=no` that names the topic

#### Scenario: Skip
- **WHEN** the user answers **Skip**
- **THEN** no research run starts
- **AND** the requirement is listed as not researched

#### Scenario: Free text answer
- **WHEN** the user answers the research question with free text
- **THEN** Step 1 asks the question again

#### Scenario: Answer recorded
- **WHEN** the user answers the research question
- **THEN** Step 1 records the answer as one `D<n>` item

### Requirement: Research question text and caller
The research question SHALL restate the topic, the question, the sub-question count and the worker cap. The `--caller` value SHALL be the literal `plan:<runId>`, with `runId` from `plan_prepare`.

#### Scenario: Question text
- **WHEN** Step 1 asks the research question
- **THEN** the question text names the topic, the question, the sub-question count and the worker cap

#### Scenario: Caller value
- **WHEN** plan starts a research run in the run `plan-main-20261220T100000Z`
- **THEN** the call holds `--caller plan:plan-main-20261220T100000Z`
- **AND** no user text or requirement text fills the caller value

### Requirement: Research evidence item
Step 1 SHALL record one `main` evidence item `RS<n>` for each research reply, in its own `evidence_record` call. The item SHALL hold the question as `summary`, the research file path as `ref`, and the topic, status and gap count in `body`. The scenarios give the status and the Step 2 use for each reply.

```json
{"id": "RS1", "summary": "Which OAuth scopes does the API need?", "ref": ".sdlc-v2/research/2026-12-20-oauth-scopes.md", "body": "topic: oauth scopes; status: partial; gaps: 1"}
```

#### Scenario: Partial reply
- **WHEN** the research reply has `Status: partial`
- **AND** the reply has `Gaps: 1`
- **THEN** the `RS<n>` body holds `status: partial`
- **AND** the `RS<n>` body holds `gaps: 1`
- **AND** Step 2 lists the gap as an open risk

#### Scenario: Complete reply
- **WHEN** the research reply has `Status: complete`
- **THEN** the `RS<n>` item has status complete
- **AND** the Research Findings of Step 2 cite the research file

#### Scenario: Paused reply
- **WHEN** the research reply has `Status: paused`
- **THEN** the `RS<n>` item has status paused
- **AND** Step 2 lists the requirement as not researched
- **AND** plan shows the `Resume:` line to the user

#### Scenario: Failed workers
- **WHEN** the research reply has a `Workers failed:` line or a `Workers not stopped:` line
- **THEN** the `RS<n>` body holds the line
- **AND** Step 2 lists the failed sub-questions as open risks

#### Scenario: Research error
- **WHEN** the research reply is one `Research error:` line
- **THEN** the `RS<n>` item has status error
- **AND** Step 2 lists the requirement as not researched

#### Scenario: No reply lines
- **WHEN** the research run returns no lines
- **THEN** the `RS<n>` item has status error
- **AND** Step 2 lists the requirement as not researched

### Requirement: Research resume in plan
On resume at Step 1, plan SHALL reuse each `RS<n>` topic of the `evidence_digest` index and start no second research run for it. For a `D<n>` item that approves a run and has no `RS<n>` item, plan SHALL start research again with the same `--topic`.

#### Scenario: Compaction before the RS write
- **WHEN** a compaction stops plan after the research start and before the `RS<n>` write
- **THEN** the resumed run starts research with the same `--topic`
- **AND** the research folder holds one file of the topic

#### Scenario: RS item exists
- **WHEN** the resumed run finds an `RS<n>` item for the topic
- **THEN** no research run starts for the topic

### Requirement: Research items are not requirements
Plan SHALL leave the `RS<n>` items out of `{REQUIREMENTS_SUMMARY}` and `{REQUIREMENTS_CHECKLIST}`. It SHALL read a topic-file `Research: <path>.` note as a source of its row, not as a requirement.

#### Scenario: Requirements summary
- **WHEN** the evidence holds `R1`, `R2` and `RS1`
- **THEN** `{REQUIREMENTS_SUMMARY}` holds the lines of `R1` and `R2` only

#### Scenario: Research note in a topic file
- **WHEN** a topic file row has the Reason cell `Fast login. Research: .sdlc-v2/research/2026-12-20-x.md.`
- **THEN** Step 1 records no R-item for the note

#### Scenario: Paused bullet in a topic file
- **WHEN** a topic file holds the bullet `Research paused: <path>, topic "<topic>".`
- **THEN** Step 1 reads the bullet as an open question for Structured discovery
- **AND** the answer can start a research run with the same topic

#### Scenario: Gaps bullet in a topic file
- **WHEN** a topic file holds the bullet `Research gaps: <n> in <path>.`
- **THEN** Step 1 reads the bullet as an open question for Structured discovery
- **AND** the answer accepts the gaps as open risks or starts a research run
