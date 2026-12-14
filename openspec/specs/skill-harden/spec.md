# skill-harden Specification

## Purpose
The `harden` skill runs after an SDLC pipeline failure and proposes strengthen-only edits to plan guardrails, execute guardrails, review dimensions and Copilot instructions, applied only with approval. Users, caller-skill failure menus, `received-review` and the `ship` harden step invoke it.

## Requirements

### Requirement: Input modes and flags
The skill SHALL require exactly one of `--failure-text`, `--from-issue` or `--from-learnings`, and SHALL stop with an error before calling `prepare_orchestrator` when none or more than one is given.

| Flag | Meaning |
|---|---|
| `--failure-text <text>` | Failure text given inline (default mode) |
| `--from-issue <num>` | Failure text is the body of GitHub issue `<num>` |
| `--from-learnings` | Triage every non-harden learnings entry |
| `--skill <name>` | Failing skill; required with `--failure-text` and `--from-issue`, ignored with `--from-learnings` |
| `--step`, `--operation`, `--exit-code`, `--error-type`, `--user-intent`, `--args-string` | Optional failure context passed to `prepare_orchestrator` |
| `--auto` | Accept every proposal without prompting (see Auto mode) |

#### Scenario: Two input modes given
- **WHEN** the skill is invoked with both `--failure-text "x"` and `--from-issue 12`
- **THEN** it stops with a mutual-exclusion error
- **AND** it does not call `prepare_orchestrator`

#### Scenario: No input mode given
- **WHEN** the skill is invoked with only `--skill plan`
- **THEN** it stops with an error message

### Requirement: Auto mode
The skill SHALL honour `--auto` only when it appears in its own arguments outside any quoted value, and under `--auto` SHALL call `AskUserQuestion` nowhere while keeping every no-relax and validate-and-revert rule.

- `--auto` is never inferred from pipeline context, conversation history or running as a subagent.
- Text inside `--failure-text "..."` that reads `--auto` is failure text, not a flag.
- `--auto` with `--from-learnings` is invalid: the skill stops with an error before calling `prepare_orchestrator`.
- Under `--auto` the skill never invokes `error-report`.
- Under `--auto` the skill applies only the actions that the requirement "Auto-mode action table and pending items" allows.

#### Scenario: --auto inside failure text
- **WHEN** the skill is invoked with `--failure-text "reviewer said --auto" --skill ship`
- **THEN** it runs with per-proposal approval prompts

#### Scenario: --auto with --from-learnings
- **WHEN** the skill is invoked with `--from-learnings --auto`
- **THEN** it stops with an error
- **AND** it does not call `prepare_orchestrator`

### Requirement: Main flow ordering
In `--failure-text` / `--from-issue` mode, the skill SHALL call `prepare_orchestrator` with `mode: "harden"` as its first tool call after argument parsing, then dispatch `sdlc:harden-orchestrator`, then present and apply proposals, then record a learnings entry.

Main flow for `--failure-text` / `--from-issue` mode:

```mermaid
sequenceDiagram
    participant User
    participant Skill as harden skill
    participant PO as prepare_orchestrator
    participant Orch as Subagent harden-orchestrator
    participant FS
    participant V as validate
    participant LL as learnings_log
    User->>Skill: invoke with failure text and skill
    Skill->>PO: mode harden, failure fields
    PO-->>Skill: manifestPath
    Skill->>FS: read failure fields, classification_hint and repository roots
    Skill->>Orch: MANIFEST_FILE and PROJECT_ROOT
    Orch-->>Skill: classification and proposals JSON
    loop each proposal
        Skill->>User: apply, skip or cancel
        User-->>Skill: apply
        Skill->>FS: write targetFile
        Skill->>V: validate guardrails or dimensions
        V-->>Skill: findings
    end
    Skill->>LL: append harden entry
    Skill->>FS: rm manifestPath
```

- `skipConfigCheck` is `false` in this call.
- The skill does not read `.sdlc-v2/config.toml`, guardrail files or dimension files to decide classification.

#### Scenario: prepare_orchestrator returns an error
- **WHEN** `prepare_orchestrator` returns an error
- **THEN** the skill shows the error and stops
- **AND** it does not dispatch `harden` again or offer `error-report` for a validation error

### Requirement: Classification preview and plugin-defect hint
The skill SHALL read only `failure.*` and `classification_hint` from the manifest for the preview, show the preview, and SHALL skip the orchestrator when `classification_hint` is `plugin-defect`.

- Before dispatch it also reads `repository.contentRoot` and `repository.root`; it never loads the surface arrays.
- `classification_hint` is `plugin-defect` when `--from-issue` fetched an issue labelled `mcp-failure`.
- With that hint the skill goes straight to the plugin-defect route.
- With that hint the skill builds the result itself, in the orchestrator's plugin-defect shape: `classification: "plugin-defect"`, `routeToErrorReport: true`, `proposals: []`, a rationale naming the `mcp-failure` label, and `errorReportPayload` filled from `failure.*` (`errorType` defaults to `script crash`).

#### Scenario: Issue labelled mcp-failure
- **WHEN** `--from-issue 42` fetches an issue with label `mcp-failure`
- **THEN** the skill does not dispatch `sdlc:harden-orchestrator`
- **AND** it follows the plugin-defect route
- **AND** the payload it shows on that route is built from the manifest's `failure.*` fields

### Requirement: Orchestrator dispatch
The skill SHALL dispatch `sdlc:harden-orchestrator` with model `sonnet` and a prompt of exactly two lines, `MANIFEST_FILE: <manifestPath>` and `PROJECT_ROOT: <repository.contentRoot>`, and SHALL stop when the response is not valid JSON.

The subagent returns one JSON object:

| Field | Meaning |
|---|---|
| `classification` | `user-code`, `plugin-defect` or `ambiguous` |
| `classificationRationale` | One sentence tied to the failure text or a manifest field |
| `routeToErrorReport` | `true` only for `plugin-defect` |
| `errorReportPayload` | `skill`, `step`, `operation`, `errorText`, `exitOrHttpCode`, `errorType`, or `null` |
| `skipped.reviewDimensions.rationale` | Why no review-dimension proposal was made |
| `skipped.drafts[]` | `failureClass` and `reason` of each draft that failed the generic-rule gate |
| `proposals[]` | `surface`, `action` (`add` / `strengthen` / `consolidate` / `repair` / `remove` / `merge`), `targetFile`, `patch`, `rationale`, `failureClass`, `extends`, `evidence`, `oldText`, `removalReason`, `removeIds`, `mergedInto`, `deadReferenceTokens` |

- The subagent only reads files. It does not call `gh` or `git` and writes nothing.
- `proposals` list `repair` proposals first, then `review-dimensions`, `plan-guardrails`, `execute-guardrails`, `copilot-instructions`.

#### Scenario: Orchestrator returns prose
- **WHEN** the subagent response is not parseable JSON
- **THEN** the skill shows the raw response and stops without retrying
- **AND** it removes the manifest file

### Requirement: Classification branching
The skill SHALL pick the next step from the orchestrator result by four ordered conditions, and the first condition that matches SHALL apply: (a) any `repair` proposal goes to the proposal loop; (b) `plugin-defect` with `routeToErrorReport: true` goes to the plugin-defect route with no surface edits; (c) any other proposal goes to the proposal loop after the classification and rationale are shown; (d) else the skill exits.

- After the proposal loop, a `plugin-defect` result goes to the plugin-defect route after the 5e record.

#### Scenario: No proposals
- **WHEN** the classification is `user-code` and `proposals` is empty
- **THEN** the skill prints `No actionable hardening proposals — the failure signal does not point at any of the loaded surfaces.`
- **AND** it removes the manifest and exits

#### Scenario: Plugin defect with a repair
- **WHEN** the classification is `plugin-defect` and `proposals` holds one `repair` proposal
- **THEN** the skill presents the repair first
- **AND** it goes to the plugin-defect route after the 5e record

### Requirement: Per-proposal approval and write order
The skill SHALL ask `AskUserQuestion` with options **apply**, **skip**, **cancel** for each proposal (unless `--auto`), and SHALL write each approved proposal to disk before presenting the next one.

- Each iteration re-reads `targetFile` from disk first.
- Approved changes are never batched across proposals.
- **cancel** stops the whole run after recording what was applied so far.
- Under `--auto` every proposal is treated as **apply**.

#### Scenario: User skips a proposal
- **WHEN** the user answers **skip** for proposal 1 of 2
- **THEN** proposal 1 is not written
- **AND** proposal 2 is presented

### Requirement: Target path confinement
Before any write, in every mode, the skill SHALL resolve `targetFile` to a clean absolute path and SHALL write only when it matches the proposal surface.

| `surface` | Allowed `targetFile` |
|---|---|
| `plan-guardrails`, `execute-guardrails` | exactly `<CONTENT_ROOT>/.sdlc-v2/config.toml` |
| `review-dimensions` | a `*.md` file directly in `<CONTENT_ROOT>/.sdlc-v2/review-dimensions/` |
| `copilot-instructions` | a `*.instructions.md` file directly in `<CONTENT_ROOT>/.github/instructions/` |

- A `..` segment, a symlink leaving the tree, a mismatch, or any other surface blocks the write.
- Without `--auto` the rejected path is shown and the proposal counts as **skip**.
- With `--auto` it is listed under `Skipped` as `targetFile outside surface: <path>`.
- A `skill-recommendation` proposal is never applied; under `--auto` it is listed as `skill-recommendation surface`.

#### Scenario: Path outside the surface
- **WHEN** a `plan-guardrails` proposal has `targetFile` `<CONTENT_ROOT>/../other/config.toml`
- **THEN** the skill does not write the file

### Requirement: Write, validate, revert
The skill SHALL validate each written proposal right after the write and SHALL restore the previous file content when validation reports findings. For a `plan-guardrails` or `execute-guardrails` proposal, the skill SHALL first check the proposed entries in memory, repair them on findings, and SHALL write only after a clean check.

| `surface` | Check before the write | Write | Validation call after the write |
|---|---|---|---|
| `plan-guardrails` / `execute-guardrails` | `validate({action: "guardrails", section: "plan" or "execute", activeWorktree: true, candidatesJson: <proposal.guardrails>})` | `setup_write_sections({sectionsJson: {"<section>.guardrails.<id>": {description, severity}}})`, one full leaf object per entry | `validate({action: "guardrails", section: "plan" or "execute", activeWorktree: true})` |
| `review-dimensions` | none | Edit or Write on `targetFile` | `validate({action: "dimensions"})` |
| `copilot-instructions` | none | Edit or Write on `targetFile` | none |

Guardrail branch of the apply step:

```mermaid
sequenceDiagram
    participant Skill as harden skill
    participant V as validate
    participant W as setup_write_sections
    participant FS
    Skill->>FS: read targetFile bytes
    Skill->>V: guardrails with candidatesJson
    V-->>Skill: findings
    opt findings, at most 2 repair rounds
        Skill->>Skill: repair each entry per its fix
        Skill->>V: guardrails with repaired candidatesJson
        V-->>Skill: findings
    end
    Skill->>W: one full leaf object per guardrail id
    Skill->>V: guardrails on disk
    V-->>Skill: findings
    opt findings on disk
        Skill->>FS: restore the bytes read first
    end
```

- Repair: shorten the description to 1024 bytes or less, or split the rule into independent guardrails `<id>-1`, `<id>-2`, each a complete rule. The repair follows each finding's `fix`.
- At most 2 repair rounds, with and without `--auto`.
- After 2 failed repair rounds nothing is written. Without `--auto`, `AskUserQuestion` offers **retry** or **cancel**. With `--auto`, the proposal is listed under `Reverted` with the first finding, and the next proposal follows.
- Guardrail writes never use the Edit or Write tools on `.sdlc-v2/config.toml`, so the file's comments and tips stay.
- The restore to the bytes read at the start of the apply step is the last step, only after a clean check and a write.
- A rerun repeats the check and writes the same leaf objects, with no duplicate entry.
- Without `--auto`: after the revert, `AskUserQuestion` offers **retry** (user adjusts the patch) or **cancel** (skip this proposal).
- With `--auto`: revert, no retry, list under `Reverted` with the first finding, continue.
- A `consolidate` proposal replaces the fields of the guardrail with the id cited in `patch`; it never removes fields or lowers severity.
- A `consolidate` whose guardrail id does not exist is malformed: shown to the user, or under `--auto` listed as `malformed consolidate` and skipped.

#### Scenario: New guardrail fails validation
- **WHEN** an applied `plan-guardrails` proposal passed the check before the write
- **AND** the `validate` call after the write returns findings
- **THEN** `.sdlc-v2/config.toml` is restored to its pre-write content
- **AND** the findings are shown to the user

#### Scenario: Long guardrail split before the write
- **WHEN** a `plan-guardrails` proposal has entry `dry` with a 1310-byte description
- **AND** `validate` with `candidatesJson` returns the finding `dry: description exceeds 1024 bytes (1310 bytes, 286 over)`
- **THEN** the skill replaces `dry` with `dry-1` and `dry-2`, each a complete rule of 1024 bytes or less
- **AND** checks again with `candidatesJson` before any write
- **AND** writes `plan.guardrails.dry-1` and `plan.guardrails.dry-2` through `setup_write_sections`

#### Scenario: Repair fails twice under --auto
- **WHEN** `--auto` is set
- **AND** the check still returns findings after 2 repair rounds
- **THEN** `.sdlc-v2/config.toml` is not written
- **AND** the proposal is listed under `Reverted` with the first finding
- **AND** the skill continues with the next proposal

#### Scenario: Two guardrails written in two calls
- **WHEN** the skill writes `plan.guardrails.a`, then `plan.guardrails.b`, in two `setup_write_sections` calls
- **THEN** both `a` and `b` exist in `.sdlc-v2/config.toml` after the second call

#### Scenario: Review dimension keeps write-then-validate
- **WHEN** a `review-dimensions` proposal is applied
- **THEN** the skill writes `targetFile` first and then calls `validate({action: "dimensions"})`

### Requirement: Copilot mirror for a new review dimension
After a successful `add` on `review-dimensions`, the skill SHALL call `dimensions_render_instructions` with `file: <targetFile>`, `commonFile: <CONTENT_ROOT>/.sdlc-v2/review-dimensions/_common.md` and `projectRoot: <CONTENT_ROOT>`, and SHALL halt the proposal loop when it fails, except when the tool refuses to replace a mirror that has hand-written content.

- `strengthen` and `consolidate` actions do not regenerate a mirror.
- On failure the skill prints `Dimension written to <targetFile> but the Copilot mirror could not be created (<error>) — resolve manually before continuing.`
- On refusal (the error contains `has hand-written content`) the skill prints `Copilot mirror skipped: hand-written content in <path>` and continues with the next proposal.
- Under `--auto`, a refused mirror appends `; Copilot mirror skipped: hand-written content in <path>` to the `Auto-accepted` line of its proposal.
- The skill never passes `overwrite`. A user adopts a refused mirror by moving its hand-written rows into the dimension file, then calling the tool with `overwrite: true`.
- On success it prints `Mirrored review dimension → <path>`.

#### Scenario: Mirror generation fails
- **WHEN** `dimensions_render_instructions` returns an error that does not contain `has hand-written content`
- **THEN** no further proposal is processed
- **AND** under `--auto` the remaining proposals are listed under `Not processed`

#### Scenario: Mirror refused
- **WHEN** `dimensions_render_instructions` returns an error containing `has hand-written content`
- **THEN** the skill prints `Copilot mirror skipped: hand-written content in <path>`
- **AND** the skill processes the next proposal
- **AND** the skill does not pass `overwrite`

#### Scenario: Mirror refused under auto mode
- **WHEN** `--auto` is set and the tool refuses the mirror of an accepted proposal
- **THEN** the `Auto-accepted` line of that proposal ends with `; Copilot mirror skipped: hand-written content in <path>`

### Requirement: Ambiguous upstream-report offer
When the classification is `ambiguous` and `errorReportPayload` is not `null`, the skill SHALL ask, after the proposal loop, whether to invoke `error-report` with options **invoke error-report** and **skip**.

- With `errorReportPayload: null` no offer is shown.
- Under `--auto` no offer is shown and the payload is listed under `Not filed`.

#### Scenario: User accepts the offer
- **WHEN** the user picks **invoke error-report**
- **THEN** the skill invokes `error-report` with the payload fields

### Requirement: Plugin-defect route
On the plugin-defect route the skill SHALL show `errorReportPayload`, ask **invoke error-report** or **cancel**, and SHALL edit no hardening surface.

- On **invoke error-report** it passes `skill`, `step`, `operation`, `error` (failure text), `exitOrHttpCode` and `errorType` (default `script crash`).
- Under `--auto` it only shows the payload, lists it under `Not filed`, and records `Routed: no`.

#### Scenario: Plugin defect under --auto
- **WHEN** the classification is `plugin-defect` and `--auto` is set
- **THEN** the skill does not invoke `error-report`
- **AND** the auto summary lists the payload under `Not filed`

### Requirement: Auto summary
Under `--auto` the skill SHALL print one summary block as its output, after the ambiguous offer step and on every early exit (empty proposals, mirror halt, plugin-defect route).

```text
harden --auto: {A} auto-accepted, {R} reverted, {S} skipped, {U} not processed
Auto-accepted:
Repaired:
Reverted (validation failed, file restored):
Skipped:
Not processed (5b halt):
Not filed (needs a human — invoke error-report manually):
```

- The header line is always printed; empty sections are omitted.
- A reverted proposal never appears under `Auto-accepted`.
- `Repaired` lists each guardrail repaired before its write, with id, method and reason, e.g. `dry → split into dry-1, dry-2 (description 1310 bytes)`.

#### Scenario: One accepted, one reverted
- **WHEN** under `--auto` proposal 1 passes validation and proposal 2 fails it
- **THEN** the header reads `harden --auto: 1 auto-accepted, 1 reverted, 0 skipped, 0 not processed`

#### Scenario: Repaired guardrail listed
- **WHEN** under `--auto` guardrail `dry` was split into `dry-1` and `dry-2` before its write
- **THEN** the summary has a `Repaired:` section with the line `dry → split into dry-1, dry-2 (description 1310 bytes)`

### Requirement: Ship healing records
When its own `--step` argument is exactly `ship harden`, the skill SHALL call `ship_state` `healing_record` with `step: "harden"` and `detail.kind: "hardened"`: with `phase: "started"` before the proposal loop handles its first proposal, and with `phase: "done"` once at the run's exit.

- Both calls pass the same `trigger` (first 200 characters of the failure text), so `done` replaces `started`.
- `started` carries `applied: []` and no `held`.
- On the empty-proposals exit and the plugin-defect route only `done` is sent, with `applied: []` and `held: []`.
- `done` carries `classification`, `applied[]`, `held[]` and `skipped` count.
- Each `applied[]` entry is `{surface, action, targetFile, rationale, patch}` for a proposal that reached the 5b `Applied {action} on {surface} → {targetFile}` line. `rationale` is sent only when the proposal rationale is a non-empty string; otherwise the key is left out.
- `patch` is the text that the write added: the repaired guardrail entry when 5a or `consolidate` repaired the candidate before the write, else the proposal patch, else `""`. The skill never sends `patchCut`.
- `held[]` holds one `{surface, action, targetFile, reason, deferredId}` entry for each proposal that the run left for a person, by the table below. `deferredId` is sent only with reason `pending-stored`.
- A skipped, reverted or cancelled proposal gives no `held` entry.
- A tool error prints one warning line and the run continues.
- With any other `--step` value neither call is made.

| Mode | Exit into the `done` call | `held` |
|---|---|---|
| `--auto` | normal path | `pending-stored` with its `deferredId` for each `Pending (needs a person — stored …)` item; `pending-not-stored` for each `Pending (NOT stored …)` item |
| `--auto` | 5a write-back halt or 5b halt | the entries of the row above, plus `not-processed` for each `Not processed (halt)` item |
| interactive | normal path | `[]` |
| interactive | 5a write-back halt or 5b halt | `not-processed` for each proposal after the halted proposal |
| interactive | `cancel` at the approval gate | `[]` |
| any | Step 4 route (b) or route (d) | `[]` |

Order of the two record calls:

```mermaid
sequenceDiagram
  participant Skill as harden skill
  participant Tool as ship_state healing_record
  Skill->>Tool: phase started, applied empty
  Skill->>Tool: phase done, applied with rationale and patch, held
  Tool-->>Skill: stored record, patchCut on a cut patch
```

#### Scenario: Standalone run
- **WHEN** the skill runs with `--step "Step 5"`
- **THEN** it does not call `ship_state`

#### Scenario: Repaired guardrail patch
- **WHEN** step 5a split guardrail `dry` into `dry-1` and `dry-2` before the write
- **THEN** the `patch` of the `done` entry is the TOML text that the write added
- **AND** it is not the proposal patch

#### Scenario: Blank rationale
- **WHEN** an applied proposal has `rationale` `""`
- **THEN** its `applied` entry has no `rationale` key

#### Scenario: Stored pending item under auto mode
- **WHEN** `--auto` is set and a `merge` proposal on `plan-guardrails` is stored as deferred item `harden-pending-plan`
- **THEN** `held` has an entry with reason `pending-stored` and `deferredId` `harden-pending-plan`

#### Scenario: Pending item not stored
- **WHEN** `--auto` is set and `deferred_add` returns an error for a pending proposal
- **THEN** `held` has an entry with reason `pending-not-stored` and no `deferredId`

#### Scenario: Interactive run on the normal path
- **WHEN** an interactive run ends on the normal path
- **THEN** the `done` call has `held: []`

#### Scenario: Interactive halt
- **WHEN** an interactive run halts at step 5b on proposal 2 of 4
- **THEN** `held` has `not-processed` entries for proposals 3 and 4

### Requirement: Learning capture
The skill SHALL append one entry through `learnings_log({action: "append"})` at the end of every run that reaches it.

```text
## YYYY-MM-DD — harden: <classification> for <failure.skill> at <failure.step>
Applied: <count> proposal(s) across <surface-list> | Skipped: <count> | Routed: <yes|no>
AmbiguousOffer: <not-applicable|offered-dispatched|offered-skipped|auto-suppressed>
Trigger: <first 80 chars of failure.text>
Dimensions: <dimension names created or modified>
```

- The `Dimensions:` line is present only when `review-dimensions` is in the surface list.

#### Scenario: No dimension touched
- **WHEN** only `plan-guardrails` proposals were applied
- **THEN** the entry has no `Dimensions:` line

### Requirement: Learnings triage mode
With `--from-learnings`, the skill SHALL read every page of entries with `learnings_log({action: "read", limit: 200, offset})`, skip entries whose first line matches `## YYYY-MM-DD — harden:`, and run `prepare_orchestrator` (`skipConfigCheck: false`) plus the orchestrator once per remaining entry.

- The item id names an entry. Its repeats belong to it.
- The skill name comes from `## YYYY-MM-DD — <skill>: ...`, else `unknown`.
- A per-entry tool error or JSON parse failure marks that entry errored; the run continues.
- A `config-version:` error is not per-entry: the skill shows it and stops the triage, removes no learnings entry, and writes no learnings entry.
- Results are grouped: `user-code` first, then `ambiguous`, then `plugin-defect`.
- Messages: `No learnings to triage.` when no entry exists; `All learnings entries are harden-owned — nothing to triage.` when no candidate remains.

#### Scenario: Addressed entries are removed in one call
- **WHEN** two entries each had at least one applied proposal
- **THEN** the skill calls `learnings_log({action: "remove", ids: [<id 1>, <id 2>]})` once
- **AND** it makes no remove call for a single entry

#### Scenario: Stale config stops the triage
- **WHEN** `prepare_orchestrator` returns a `config-version:` error for the first candidate entry
- **THEN** the skill shows the error and dispatches no further entry
- **AND** it calls no `learnings_log` remove

#### Scenario: Plugin-defect entries are kept
- **WHEN** an entry was classified `plugin-defect`
- **THEN** it is not removed, even if `error-report` was invoked

#### Scenario: All pages before the first remove
- **WHEN** the log has more than one page
- **THEN** the skill reads every page before it removes an entry
- **AND** when the read of a later page fails, it prints the error, removes nothing and ends

### Requirement: Manifest cleanup
The skill SHALL run `rm -f "<manifestPath>"` on every exit path, including cancel, parse failure, empty proposals, the plugin-defect route and normal completion.

- In `--from-learnings` mode every manifest in the per-entry table is removed.

#### Scenario: Cancel mid-loop
- **WHEN** the user answers **cancel** on proposal 2
- **THEN** the manifest file is removed before the skill exits

### Requirement: Review-finding cluster dispatch
Callers that harden from review findings (`received-review` Step 11.6, `ship` step `harden`) SHALL build clusters with `ship_state({action: "harden_clusters"})` and SHALL invoke the skill once per cluster whose `alreadyHardened` is false, one cluster at a time.

- Dispatch shape: `--failure-text "<cluster.failureText>" --skill <caller> --step "<caller step>" --operation "review-feedback-driven hardening"`.
- `failureText` is passed verbatim; `harden_clusters` already replaced `"` with `'` and `\` with `/`.
- `--auto` is added only when the caller's own invocation had `--auto`.
- Unaccounted findings are not passed as input.
- A `below-threshold` deferral is passed with verdict `not-evaluated` and its `line`, `deferredId` and `fixedInRun`.

#### Scenario: Finding text contains a flag
- **WHEN** a cluster `failureText` contains `--auto` and the caller ran without `--auto`
- **THEN** the dispatch does not carry `--auto` as a flag

#### Scenario: Below-threshold finding in input
- **WHEN** the ship state has a `below-threshold` run entry with `deferredId` `review-deferred-x-1`
- **THEN** the caller passes it with verdict `not-evaluated` and `deferredId` `review-deferred-x-1`

### Requirement: Guardrail proposals carry structured entries
The `sdlc:harden-orchestrator` subagent SHALL add `guardrails: [{id, description, severity}]` to every `plan-guardrails` and `execute-guardrails` proposal, with each `description` 1024 bytes or less.

- A rule that needs more text is split into independent guardrails with kebab-case ids `<base-id>-<n>`; each part is a complete rule that reads alone.
- `patch` stays in the proposal for display; the skill writes the `guardrails[]` entries.

#### Scenario: Guardrail proposal shape
- **WHEN** the subagent proposes a `plan-guardrails` `consolidate` on id `dry`
- **THEN** the proposal has `guardrails` with one entry `{id: "dry", description: "...", severity: "error"}`
- **AND** the proposal still has `patch`

#### Scenario: Long rule split by the subagent
- **WHEN** one rule needs more than 1024 bytes of description
- **THEN** `guardrails` holds `dry-1` and `dry-2`
- **AND** each description is 1024 bytes or less

### Requirement: Custom instruction block
The skill SHALL print the `customInstructions` lists after the prepare step, SHALL pass them to the orchestrator through the manifest, and SHALL keep every approval gate, no-relax rule and `--auto` rule unchanged.

#### Scenario: Lists configured
- **WHEN** `plan-guardrails` has 1 item
- **THEN** the skill prints `Custom harden instructions (config.toml [harden.instructions] — they shape proposals, never relax a rule):` and the item

#### Scenario: None configured
- **WHEN** all four lists are empty
- **THEN** the skill prints `Custom harden instructions: none configured.`

#### Scenario: Summary line
- **WHEN** the run reaches the Step 5d summary
- **THEN** the summary has the line `Custom instructions: <N> configured (config.toml [harden.instructions])`

#### Scenario: Severity downgrade repair
- **WHEN** validation returns a severity-downgrade finding for a proposal
- **THEN** the skill repairs the proposal once and keeps the old severity
- **AND** a repair that fails validation skips the proposal with `skipped: severity downgrade`

### Requirement: Pre-flight findings become repair proposals
The skill SHALL continue when `prepare_orchestrator` reports pre-flight findings, SHALL print `preflightFindingCount`, and SHALL present one `repair` proposal for each pre-flight finding before every other proposal.

#### Scenario: Oversize rule at start
- **WHEN** a plan guardrail description is 1474 bytes
- **THEN** the skill prints a `preflightFindingCount` of 1
- **AND** the first proposal has action `repair` and evidence `preflight`

#### Scenario: Config does not parse
- **WHEN** `prepare_orchestrator` returns an InfraError
- **THEN** the skill stops before the orchestrator dispatch

### Requirement: Rule removal and merge
The skill SHALL remove a rule only for a dead reference, a covering rule or a pre-flight repair. Each preview SHALL show the full old text. A guardrail is deleted by a JSON `null` on its id in `setup_write_sections`.

#### Scenario: Dead-reference removal
- **WHEN** the user approves a `remove` proposal with `removalReason` `dead-reference` for guardrail `old-rule`
- **THEN** the skill calls `setup_write_sections` with `{"plan.guardrails.old-rule": null}`
- **AND** the preview showed `oldText` in full

#### Scenario: Merge check before the delete
- **WHEN** a merge of review dimension `a.md` into `b.md` gets a finding from `validate` action `dimensions` with `file` `b.md`
- **THEN** the skill reverts `b.md`
- **AND** the skill deletes no file

#### Scenario: Restore fails
- **WHEN** the check after a delete has a finding
- **AND** the write-back of `oldText` fails
- **THEN** the skill stops the proposal loop
- **AND** it prints `oldText` in full

#### Scenario: Mirror follows a removal
- **WHEN** review dimension `x` is removed
- **AND** `.github/instructions/x.instructions.md` exists
- **THEN** the skill deletes that mirror file

### Requirement: Scoped checks in the write step
The skill SHALL check each guardrail proposal in memory with `validate` `candidatesJson` and SHALL check the written ids on disk with `scopeIds`, so an older finding in the section does not fail a new proposal.

#### Scenario: Old finding does not block a new rule
- **WHEN** the section holds an old oversize rule
- **AND** a proposal adds the clean rule `new-rule`
- **THEN** the in-memory check returns no finding
- **AND** the on-disk check passes `scopeIds` `["new-rule"]`

### Requirement: Auto-mode action table and pending items
Under `--auto` the skill SHALL apply add, strengthen, consolidate, pre-flight repairs, and dead-reference repairs and removals whose tokens are all in `surfaces.deadReferences`. It SHALL store each other proposal in one deferred item for each rule section.

- The pending call is `ship_state` `deferred_add` with `detail.id` `harden-pending-<section>` (the key), source `harden-pending` and no `merge`. New text for an open key adds a repeat file.

#### Scenario: Merge waits for a person
- **WHEN** `--auto` is set and a proposal has action `merge` on `plan-guardrails`
- **THEN** the skill writes no rule for it
- **AND** it calls `deferred_add` with the key `harden-pending-plan`
- **AND** the 5d summary lists it under `Pending (needs a person`

#### Scenario: Unproven dead reference
- **WHEN** `--auto` is set and a `remove` proposal names a token that is not in `surfaces.deadReferences`
- **THEN** the skill stores the proposal as pending

#### Scenario: Pending write fails
- **WHEN** `deferred_add` returns an error
- **THEN** the 5d summary prints the items under `Pending (NOT stored — copy them by hand)`
- **AND** the run continues to the 5e record

### Requirement: Generic-rule gate
The harden orchestrator SHALL state a `failureClass` for each draft. A draft that names one case only SHALL be dropped with one `skipped.drafts` entry. A draft whose class an existing rule covers SHALL become `strengthen` or `consolidate` with `extends`.

#### Scenario: One-case draft
- **WHEN** a draft names one file as its only condition and no class is found
- **THEN** `proposals` does not hold it
- **AND** `skipped.drafts` holds one entry with its reason

#### Scenario: Covered class
- **WHEN** a draft matches the class of guardrail `dry`
- **THEN** the proposal has action `strengthen` or `consolidate` and `extends` `dry`

### Requirement: Learnings and pending items as proposal input
A learnings pattern with `patternCount` 3 or more and no covering rule SHALL become a proposal with evidence `learning`. For failure text `Pending rule edits: <id>`, where `<id>` is an item id or a key, the orchestrator SHALL draft again each edit of each open deferred item that `<id>` names, repeats included. The skill SHALL close each handled item by its item id.

#### Scenario: Recurring learning
- **WHEN** the manifest has a learnings pattern with `patternCount` 3 and no rule covers it
- **THEN** one proposal has evidence `learning`

#### Scenario: Pending item run
- **WHEN** the failure text is `Pending rule edits: harden-pending-plan`
- **THEN** the proposals repeat the edits listed in that open deferred item

#### Scenario: Two items with one pending key
- **WHEN** two open items have the key `harden-pending-plan` and the user handles all their edits
- **THEN** the skill calls `deferred_resolve` one time for each item id

### Requirement: Standalone instructions
Without `--no-instructions` and not in `--from-learnings` mode, the skill SHALL call `instructions_resolve` with key `harden` in Step 0, and SHALL run the list after Step 7 under the name `Run instructions`.

#### Scenario: From learnings
- **WHEN** `--from-learnings` is given
- **THEN** no instruction runs

#### Scenario: Stop in Step 5
- **WHEN** the run stops in Step 5
- **THEN** no instruction runs
