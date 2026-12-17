# tool-ship-prepare Specification

## Purpose
MCP tool `ship_prepare` merges ship CLI flags with ship config, validates the resolved pipeline, and initializes the ship state file for a new run; with `gc:true` it prunes stale state files instead. The `ship` skill calls it at most once per run. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input fields
The tool SHALL accept these input fields; every field is optional.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `skipConfigCheck` | bool | no | JSON bool | Skip the config-version gate. |
| `hasPlan` | bool | no | JSON bool | A plan exists for this run. |
| `planFile` | string | no | plain text path, e.g. `"docs/plan.md"` | Plan for the `execute` step. |
| `auto` | bool | no | JSON bool | Run unattended. Overrides config `ship.auto` only when `true`. |
| `steps` | string[] | no | plain JSON array, e.g. `["execute","review","pr"]` | Set of step names to run. The order does not matter: the tool sorts the names into the fixed pipeline order. A duplicate name is an error. |
| `quick` | bool | no | JSON bool | Run the steps set to `true` in the `[ship.quick]` table. A step not in the table is off. |
| `quality` | string | no | enum `full` \| `balanced` \| `minimal` | Quality level forwarded to `execute`. |
| `bump` | string | no | plain text, e.g. `"minor"` | Release bump level. |
| `draft` | bool | no | JSON bool | Open the PR as a draft. Overrides config only when `true`. |
| `rebase` | string | no | plain text, e.g. `"skip"` | Rebase strategy. |
| `dryRun` | bool | no | JSON bool | Recorded in `flags.dryRun`. State is still initialized. |
| `resume` | bool | no | JSON bool | Recorded in `flags.resume`. |
| `openspecChange` | string | no | plain text, e.g. `"add-x"` | Recorded in `flags.openspecChange` (`null` when empty). |
| `hookActivePipeline` | bool | no | JSON bool | Recorded in `flags.hookActivePipeline`. |
| `planModeBlocked` | bool | no | JSON bool | Recorded in `flags.planModeBlocked`. |
| `gc` | bool | no | JSON bool | Run the GC branch instead of a pipeline init. |
| `ttlDays` | int | no | JSON integer, e.g. `14`; `0` is legal | GC time-to-live in days. |
| `sessionId` | string | no | plain text | Stamped into the state's `sessionId`. |

- The `steps` field description ends with `Optional. Defaults to config ship.steps. Pass only to override.`

#### Scenario: Pass-through flags recorded
- **WHEN** the call passes `hasPlan:true`, `dryRun:true`, and `openspecChange:""`
- **THEN** `flags.hasPlan` and `flags.dryRun` are `true`
- **AND** `flags.openspecChange` is `null`

#### Scenario: Steps input order ignored
- **WHEN** the call passes `steps:["pr","review","commit"]`
- **THEN** `flags.steps` is `["commit","review","pr"]`
- **AND** `sources.steps` is `"cli"`

### Requirement: Config-version gate
Unless `skipConfigCheck` is `true`, the tool SHALL check the project config version before any other work and SHALL return a successful call with one `errors` entry prefixed `config-version:` when the check fails.

- The error path writes no state file and returns empty `flags`, `sources`, `warnings`, and `prunedOrphans`.
- The gate migrates nothing. A current config is not touched and no backup file is written.
- The gate also runs before the `gc` branch.

#### Scenario: Missing config
- **WHEN** the project has no `.sdlc-v2/config.toml`
- **THEN** `errors` holds exactly one entry that mentions `/setup`
- **AND** `stateFile` is empty

#### Scenario: Legacy JSON config
- **WHEN** the project has only `.sdlc-v2/config.json`
- **THEN** `errors[0]` mentions `/setup`
- **AND** no file is created under `.sdlc-v2/runs/`

#### Scenario: Current config
- **WHEN** `.sdlc-v2/config.toml` is already current
- **THEN** `errors` is empty
- **AND** no `.sdlc-v2/config.toml.bak` is written

#### Scenario: GC blocked by bad config
- **WHEN** the call passes `gc:true` and the config is missing
- **THEN** `errors` holds the `config-version:` entry and no GC runs

### Requirement: Flag merge precedence
The tool SHALL resolve each flag from input, then the `[ship]` section of the local files, then the built-in default, and SHALL record the winning tier per key in `sources`.

| Flag key | Precedence | Default |
|---|---|---|
| `steps` | non-empty `steps` input (`cli`) > `quick:true` → the `[ship.quick]` table (`quick`) > the `[ship.steps]` table (`local`) > default | `["execute","commit","review","archive-openspec","learnings-commit","pr"]` |
| `auto`, `draft` | input `true` (`cli`) > config bool (`local`) > default | `false` |
| `quality` | input only; key omitted when not given | none |
| `bump` | see the bump requirement | `"patch"` |
| `reviewThreshold` | config string (`local`) > default | `"info"` |
| `rebase` | input string > config (`true`→`"auto"`, `false`→`"skip"`, string verbatim, any other type passed through) (`local`) > default | `"auto"` |
| `verifyPipelineTimeout` | config number (`local`) > default | `1200` |
| `verifyPipelineInterval` | config number (`local`) > default | `60` |
| `verifyPipelineMaxIterations` | config number (`local`) > default | `3` |
| `awaitRemoteReviewTimeout` | config number (`local`) > default | `600` |
| `awaitRemoteReviewInterval` | config number (`local`) > default | `60` |
| `awaitRemoteReviewers` | non-empty config array (`local`) > default | `["copilot"]` |
| `executeWaveTimeout` | config number (`local`) > default | `1800` |
| `executeWaveInterval` | config number (`local`) > default | `60` |
| `executeCommitWaves` | `[ship]` `execute.commitWaves` bool (`local`) > default | `true` |

- `sources` values: `cli`, `quick`, `local`, `default`, plus the three bump-policy values below.
- `local` marks a value from the `[ship]` section of `~/.sdlc/local.toml` merged with `.sdlc-v2/local.toml` (the project file wins per key). `sources` cannot tell which of the two files set it.
- A non-boolean `execute.commitWaves` sets `flags.commitWavesInvalidType:true` and keeps the default.
- `[ship.steps]` and `[ship.quick]` are tables of step name → `true` or `false`. The table can also be an inline table under `[ship]`, for example `steps = { harden = true }`.
- In the `[ship.steps]` table, a step that the table does not name uses its default. In the `[ship.quick]` table, a step that the table does not name is off.
- The tool reads each table once per call and reads the keys in sorted order.
- `flags.steps` is always a JSON array of step names in the fixed order: `execute, commit, review, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review`.

Step resolution from config to `flags.steps`:

```mermaid
flowchart TD
  C2["[ship.steps] table of true/false"] --> R2["defaults + table"]
  R2 --> O2["sort into the fixed order"]
  O2 --> F2["flags.steps as ordered list"]
  F2 --> N2["ship_state next and the skill loop agree"]
  X2["old steps list"] --> E2["errors: run /setup --only ship"]
  class R2,O2,E2 new
  class C2,F2 changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

#### Scenario: Steps from config
- **WHEN** config has `[ship.steps]` with `commit = true`, `review = true`, `execute = false`, `archive-openspec = false`, `pr = false`, `learnings-commit = false`, and the input has no `steps`
- **THEN** `flags.steps` is `["commit","review"]`
- **AND** `sources.steps` is `"local"`

#### Scenario: Defaults with no config
- **WHEN** no `[ship]` section exists and the input sets no flags
- **THEN** `flags.bump` is `"patch"` and `sources.steps` is `"default"`

#### Scenario: Malformed rebase config passes through
- **WHEN** config `[ship]` sets `rebase` to a number
- **THEN** `flags.rebase` holds that number
- **AND** `sources.rebase` is `"local"`

#### Scenario: reviewThreshold from config
- **WHEN** config `[ship]` sets `reviewThreshold = "low"`
- **THEN** `flags.reviewThreshold` is `"low"` and `sources.reviewThreshold` is `"local"`

#### Scenario: Draft from the local file
- **WHEN** `.sdlc-v2/local.toml` `[ship]` sets `draft = true`
- **AND** the input has no `draft`
- **THEN** `flags.draft` is `true` and `sources.draft` is `"local"`

#### Scenario: Step table fills defaults
- **WHEN** config has `[ship.steps]` with only `harden = true`
- **THEN** `flags.steps` is `["execute","commit","review","archive-openspec","harden","learnings-commit","pr"]`

#### Scenario: Quick table
- **WHEN** config has `[ship.quick]` with `execute = true` and `review = true`, and the call passes `quick:true`
- **THEN** `flags.steps` is `["execute","review"]`
- **AND** `sources.steps` is `"quick"`

### Requirement: Bump resolution with release policy
The tool SHALL resolve `bump` as input > config `ship.bump` > `"patch"`, then apply config `version.preRelease` and `version.preReleasePolicy` in that order.

| Step | Rule | `sources.bump` |
|---|---|---|
| 1 | `bump` input wins; else config `ship.bump`; else `"patch"` | `cli` / `local` / `default` |
| 2 | `version.preRelease` matching `^[a-z][a-z0-9]*$` replaces a non-`cli` bump | `config (version.preRelease)` |
| 3 | `preReleasePolicy: "always-rc"` replaces any non-RC bump with `"rc"`, CLI included | `config (version.preReleasePolicy)`, or `config (version.preReleasePolicy enforced over cli)` when it replaced a CLI value |
| 3 | `preReleasePolicy: "default-rc"` replaces a non-RC bump with `"rc"` only when the bump did not come from input | `config (version.preReleasePolicy)` |

- A bump counts as RC when it is `rc` or any label matching `^[a-z][a-z0-9]*$` other than `major`, `minor`, `patch`.
- `ship.bump` comes from the `[ship]` section of the local files. `version.*` comes from `.sdlc-v2/config.toml`, so its labels keep the `config (version.…)` form.

#### Scenario: always-rc overrides CLI bump
- **WHEN** the call passes `bump:"minor"` and config sets `version.preReleasePolicy = "always-rc"`
- **THEN** `flags.bump` is `"rc"`
- **AND** `sources.bump` is `"config (version.preReleasePolicy enforced over cli)"`
- **AND** `warnings` contains `preReleasePolicy "always-rc" overrode explicit CLI --bump "minor" to "rc"`

#### Scenario: default-rc yields to CLI bump
- **WHEN** the call passes `bump:"minor"` and config sets `version.preReleasePolicy = "default-rc"`
- **THEN** `flags.bump` is `"minor"` and `sources.bump` is `"cli"`

#### Scenario: default-rc without CLI bump
- **WHEN** the input has no `bump` and config sets `version.preReleasePolicy = "default-rc"`
- **THEN** `flags.bump` is `"rc"`

#### Scenario: preRelease wins over policy
- **WHEN** config sets `version.preRelease = "rc"` and `preReleasePolicy = "always-rc"`, and the input has no `bump`
- **THEN** `flags.bump` is `"rc"`
- **AND** `sources.bump` is `"config (version.preRelease)"`

#### Scenario: Other policy values do nothing
- **WHEN** config sets `version.preReleasePolicy = "continue-rc"` and nothing else
- **THEN** `flags.bump` is `"patch"` and `sources.bump` is `"default"`

#### Scenario: Bump from the local file
- **WHEN** `.sdlc-v2/local.toml` `[ship]` sets `bump = "minor"`
- **AND** the input has no `bump` and no `version.preRelease` or `version.preReleasePolicy` is set
- **THEN** `flags.bump` is `"minor"` and `sources.bump` is `"local"`

#### Scenario: preRelease wins over a local bump
- **WHEN** `.sdlc-v2/local.toml` `[ship]` sets `bump = "minor"`
- **AND** `.sdlc-v2/config.toml` sets `version.preRelease = "rc"`
- **THEN** `flags.bump` is `"rc"`
- **AND** `sources.bump` is `"config (version.preRelease)"`

#### Scenario: Release intent off drops the bump
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the input has no `bump`
- **THEN** `flags.bump` is absent
- **AND** `sources.bump` is absent

### Requirement: Pipeline validation
The tool SHALL collect validation problems into `errors` and `warnings`, and SHALL NOT create a state file when `errors` is non-empty.

| Condition | Goes to | Text (short) |
|---|---|---|
| `cleanup` in the step list | error | `"cleanup" is a reserved terminal step appended automatically by the pipeline. ...` |
| `received-review` or `commit-fixes` in the step list, from any tier | error | `"<s>" in --steps is a conditional step the pipeline dispatches itself when review findings need fixing — remove it. Valid values: ...` (`ship.steps` or `ship.quick` in place of `--steps` when not from input) |
| Unknown step name, `sources.steps` is `cli` | error | `Unrecognized step "<s>" in --steps. Valid values: execute, commit, review, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review` |
| Unknown step name from any other tier | warning | same text, with `ship.steps` or `ship.quick` in place of `--steps` |
| `steps = [...]` (old list shape) | error | `ship.steps in .sdlc-v2/local.toml (or ~/.sdlc/local.toml) uses the old list shape (steps = [...]). The plugin now fixes the step order, so each step is an on/off flag. Replace the list with a [ship.steps] table, for example: [ship.steps] harden = true. Run /setup --only ship to rewrite it.` |
| `quick = [...]` (old list shape) | error | the same text with `ship.quick`, `quick = [...]` and `[ship.quick]` |
| Non-bool value in a step table, e.g. `harden = "yes"` | error | `ship.steps.harden must be true or false, got "yes". Set it to true or false in [ship.steps].` (`ship.quick.<name>` for the quick table) |
| Scalar `steps` or `quick` value, e.g. `steps = "harden"` | error | `ship.steps must be a [ship.steps] table of true/false values, got string. Run /setup --only ship to rewrite it.` (`ship.quick` for the quick key) |
| Unknown key in a step table, e.g. `draft = false` below `[ship.steps]` | error | `ship.steps has an unknown key "draft". Every key below the [ship.steps] header belongs to that table. Move other [ship] keys above the header.` |
| Duplicate name in the `steps` input | error | `--steps lists "review" more than once. List each step once. The order does not matter.` |
| `quality` not `full`/`balanced`/`minimal` | error | `Invalid --quality "<q>". Valid values: full, balanced, minimal` |
| `reviewThreshold` not exactly `critical`/`high`/`medium`/`low`/`info` | error | `invalid reviewThreshold "<t>": use one of critical, high, medium, low, info in [ship] of .sdlc-v2/local.toml (or ~/.sdlc/local.toml)` |
| Resolved step list is empty | error | `All steps are skipped. At least one step must run.` |
| `hasPlan:true`, `execute` in steps, `planFile` empty | error | `ship cannot run the "execute" step without a plan document. Fix: re-run with --plan <path-to-plan.md>. ...` |
| `bump` from input and `pr` not in steps | error | `--bump "<b>" specified but pr step is skipped — resolve by removing --bump or adding "pr" to ship.steps.` |
| `quick:true` with a non-empty `steps` input | error | `--quick + --steps not allowed: use --quick or --steps, not both` |
| `quick:true` and no `[ship.quick]` table, or a table with no step set to `true` | error | `No quick profile defined. Run \`ship --init-config\` to set one.` |
| `[version]` config read fails for a reason other than not-found | error | `version config: <cause>` |
| `execute.commitWaves` is not a boolean | warning | `execute.commitWaves in ship config is not a boolean — value ignored, defaulting to true. ...` |
| Always | warning | `If review finds critical/high issues, pipeline will pause for fix approval` |
| Current branch equals the git default branch | warning | `You are on the default branch "<b>". Ship pipelines should run on feature branches.` |

- A conditional step name (`received-review`, `commit-fixes`) set to `true` in a step table is kept, so the conditional-step check rejects it. Set to `false`, it is ignored with no problem.
- An unknown key in a step table is an error whatever its value.

#### Scenario: Execute without plan
- **WHEN** the call passes `hasPlan:true`, `steps:["execute","commit"]`, and no `planFile`
- **THEN** `errors` is non-empty
- **AND** `stateFile` is empty

#### Scenario: Invalid reviewThreshold
- **WHEN** config `[ship]` sets `reviewThreshold = "LOW"`
- **THEN** `errors` has an entry naming every value `critical`, `high`, `medium`, `low`, `info`
- **AND** no `ship-*.json` file exists under `.sdlc-v2/runs/`

#### Scenario: Reserved step
- **WHEN** the call passes `steps:["commit","cleanup"]`
- **THEN** `errors` is non-empty

#### Scenario: Conditional step in config
- **WHEN** config has `[ship.steps]` with `received-review = true` and the input has no `steps`
- **THEN** `errors` has one entry naming `"received-review"` as a conditional step in `ship.steps` and listing every valid step
- **AND** `warnings` has no entry naming `received-review`
- **AND** no `ship-*.json` file exists under `.sdlc-v2/runs/`

#### Scenario: Conditional step in input
- **WHEN** the call passes `steps:["commit","commit-fixes"]`
- **THEN** `errors` has one entry naming `"commit-fixes"` as a conditional step in `--steps`

#### Scenario: Bump without pr step
- **WHEN** the call passes `steps:["commit"]` and `bump:"minor"`
- **THEN** `errors` has an entry containing `pr step is skipped`

#### Scenario: Default-branch warning without pr
- **WHEN** the call runs on `main` with `steps:["commit"]`
- **THEN** `warnings` contains `You are on the default branch "main". Ship pipelines should run on feature branches.`

#### Scenario: Old step list rejected
- **WHEN** config `[ship]` sets `steps = ["execute", "commit"]`
- **THEN** `errors` has an entry that contains `uses the old list shape` and `Run /setup --only ship to rewrite it.`
- **AND** no `ship-*.json` file exists under `.sdlc-v2/runs/`

#### Scenario: Old quick list rejected
- **WHEN** config `[ship]` sets `quick = ["execute"]`
- **THEN** `errors` has an entry that starts with `ship.quick in .sdlc-v2/local.toml (or ~/.sdlc/local.toml) uses the old list shape`

#### Scenario: Non-bool step value
- **WHEN** config has `[ship.steps]` with `harden = "yes"`
- **THEN** `errors` has the entry `ship.steps.harden must be true or false, got "yes". Set it to true or false in [ship.steps].`

#### Scenario: Non-bool quick value
- **WHEN** config has `[ship.quick]` with `execute = "yes"` and the call passes `quick:true`
- **THEN** `errors` has an entry that names `ship.quick.execute`

#### Scenario: Scalar steps value
- **WHEN** config `[ship]` sets `steps = "harden"`
- **THEN** `errors` has the entry `ship.steps must be a [ship.steps] table of true/false values, got string. Run /setup --only ship to rewrite it.`

#### Scenario: Unknown key below the step table
- **WHEN** config has `[ship.steps]` with `draft = false`
- **THEN** `errors` has an entry that starts with `ship.steps has an unknown key "draft".`

#### Scenario: Duplicate step in input
- **WHEN** the call passes `steps:["review","review"]`
- **THEN** `errors` has the entry `--steps lists "review" more than once. List each step once. The order does not matter.`

#### Scenario: No quick table
- **WHEN** config has no `[ship.quick]` table and the call passes `quick:true`
- **THEN** `errors` has the entry `No quick profile defined. Run \`ship --init-config\` to set one.`

### Requirement: Default-branch push gate
The tool SHALL return a `DomainError` when the current branch is exactly `main` or `master` and `pr` is in the resolved step list, regardless of config.

- Message: `ship cannot run the "pr" step on default branch "<b>" — pushing to main/master is never auto-approved`.
- Suggestion: switch to a feature branch, or remove `"pr"` from `--steps`/`ship.steps`.
- The gate is decided by the branch name only, not by git config, and it wins over any collected `errors`.

#### Scenario: Default steps on main
- **WHEN** the call runs on `main` with the default steps
- **THEN** the tool returns a `DomainError`

#### Scenario: No pr step on main
- **WHEN** the call runs on `main` with `steps:["commit"]`
- **THEN** the call succeeds

#### Scenario: Feature branch
- **WHEN** the call runs on `feature/x` with the default steps
- **THEN** the call succeeds

### Requirement: State initialization
On a clean validation the tool SHALL write a new ship state file at `.sdlc-v2/runs/ship-<branch-slug>-<YYYYMMDDTHHMMSSZ>.json` under the main worktree root, and SHALL delete each other ship state file with the same branch slug that is not kept. It SHALL keep a completed run that is not a dry-run, and a run that is not a dry-run whose non-empty `sessionId` differs from the non-empty `sessionId` of the call.

- Seeded keys: `version:1`, `startedAt`, `branch`, `worktree`, `sessionId`, `flags`, `sources`, `versionCfg`, `binaryVersion`, `steps`, `decisions:[]`, `deferredFindings:[]`.
- `sideEffects` and `healing` are not seeded.
- `steps` has one `{name, status:"pending", kind}` entry per resolved step, in order.
- When `review` is a resolved step, `steps` also has one `{name:"received-review", status:"pending", kind:"tracked", condition}` entry right after `review`.
- `kind` is `"tracked"` for `execute`, `commit`, `review`, `pr` and the seeded `received-review`; `"inline"` for every other name. `commit-fixes` is never seeded. Pipeline validation rejects `received-review` and `commit-fixes` in the step list.
- Deleted files are listed in `prunedOrphans`; files of other branch slugs are kept. `prunedOrphans` lists exactly the files that the write deleted; a failed delete is not listed, and `prunedOrphans` is `[]`, never `null`, when nothing was deleted.
- A kept file stays until GC (`state.gc.ttlDays`) deletes it.
- `pipelineDisplay` renders the seeded steps as a table with one description per step.

#### Scenario: Fresh init
- **WHEN** the call succeeds on `feat/my-feature` with `sessionId:"sess-123"`
- **THEN** `stateFile` is inside `.sdlc-v2/runs/`
- **AND** the file's `steps[0]` is `{name:"execute", status:"pending", kind:"tracked"}`
- **AND** the file's `sessionId` is `"sess-123"`

#### Scenario: Same-branch orphan pruned
- **WHEN** an older in-flight `ship-<same-slug>-*.json` file exists
- **THEN** that file is deleted and listed in `prunedOrphans`
- **AND** a file for a different slug that starts with the same text is kept

#### Scenario: Completed run kept
- **WHEN** an older `ship-<same-slug>-*.json` file has `pipelineStatus` `completed` and no `flags.dryRun`
- **THEN** that file is kept
- **AND** `prunedOrphans` does not list it

#### Scenario: Dry-run run deleted
- **WHEN** an older `ship-<same-slug>-*.json` file has `flags.dryRun` `true` and `pipelineStatus` `completed`
- **THEN** that file is deleted and listed in `prunedOrphans`

#### Scenario: Run of another session kept
- **WHEN** an older in-flight `ship-<same-slug>-*.json` file has `sessionId` `"s1"`
- **AND** the call passes `sessionId` `"s2"`
- **THEN** that file is kept

#### Scenario: Call with no session id
- **WHEN** an older in-flight `ship-<same-slug>-*.json` file has `sessionId` `"s1"`
- **AND** the call passes no `sessionId`
- **THEN** that file is deleted and listed in `prunedOrphans`

#### Scenario: Seeded received-review entry
- **WHEN** the resolved steps are `execute`, `commit`, `review`, `pr`
- **THEN** `steps[3]` is `received-review` with status `pending`, kind `tracked` and a `condition` key
- **AND** `steps[4]` is `pr`

#### Scenario: No review step
- **WHEN** the resolved steps do not include `review`
- **THEN** `steps` has no `received-review` entry

### Requirement: Execute dispatch arguments
The tool SHALL compute `flags.executeDispatchArgs` as the argument string for the `execute` sub-skill.

```text
[--quality <q>] --wave-timeout <executeWaveTimeout> --wave-interval <executeWaveInterval> [--commit-waves <bool>]
```

- `--quality` appears only when `quality` was given.
- `--commit-waves` appears only when `sources.executeCommitWaves` is `"local"`.

#### Scenario: Quality absent
- **WHEN** config sets `executeWaveTimeout = 900` and `executeWaveInterval = 30`, and the input has no `quality`
- **THEN** `flags.executeDispatchArgs` is `"--wave-timeout 900 --wave-interval 30"`

#### Scenario: Quality present
- **WHEN** the same config applies and the input has `quality:"full"`
- **THEN** `flags.executeDispatchArgs` is `"--quality full --wave-timeout 900 --wave-interval 30"`

#### Scenario: commitWaves configured
- **WHEN** config `[ship]` sets `execute.commitWaves = false` and nothing else
- **THEN** `flags.executeDispatchArgs` is `"--wave-timeout 1800 --wave-interval 60 --commit-waves false"`
- **AND** `sources.executeCommitWaves` is `"local"`

#### Scenario: commitWaves not configured
- **WHEN** config `[ship]` has no `execute.commitWaves`
- **THEN** `flags.executeDispatchArgs` has no `--commit-waves`

### Requirement: GC branch
When `gc` is `true`, the tool SHALL skip flag merge, validation, and state init, and SHALL prune stale state files and explore tempdirs instead.

- TTL: `ttlDays` input > config `state.gc.ttlDays` (integer ≥ 0) > `7`. `0` means no grace period.
- A branch is live when `git branch --list` shows it locally. If that command fails, or lists no branch at all (unborn HEAD), every branch counts as live, so no file is deleted for branch reasons.
- Every state file for a branch that no longer exists locally is deleted, whatever its age.
- For a live branch, the newest file is always kept; an older file is deleted once its age exceeds the TTL.
- Explore tempdirs (`sdlc-explore-*`) are swept from the system temp dir, or from `SDLC_EXPLORE_TMPDIR_OVERRIDE` when set.
- No state file is written.

| Output field | Meaning |
|---|---|
| `action` | `"gc"` |
| `report.ttlDays` | Resolved TTL. |
| `report.ship` / `execute` / `plan` / `commit` | `{deleted, kept}` path lists for that state-file prefix. |
| `report.exploreTempdirs` | `{deleted, kept}` path lists; `[]` never `null`. |

#### Scenario: ttlDays zero
- **WHEN** the call passes `gc:true, ttlDays:0`
- **THEN** `report.ttlDays` is `0`
- **AND** a 1-second-old state file for a deleted branch is in `report.ship.deleted`

#### Scenario: Config TTL
- **WHEN** the call passes `gc:true` with no `ttlDays` and config sets `state.gc.ttlDays = 1`
- **THEN** `report.ttlDays` is `1`

#### Scenario: Local branch not checked out
- **WHEN** a stale state file belongs to a branch that exists locally but is not checked out
- **THEN** it is in `report.ship.kept`

#### Scenario: Branch list unavailable
- **WHEN** `git branch --list` fails in the active worktree
- **AND** a stale state file exists
- **THEN** the file is not deleted
- **AND** `report.ship.deleted` is empty

#### Scenario: GC sweep fails
- **WHEN** the sweep itself fails
- **THEN** `action` is `"gc"`, `errors` holds `gc failed: <cause>`, and `report` is absent

### Requirement: Output fields
The tool SHALL return these tool-specific fields.

| Field | Meaning |
|---|---|
| `errors` | Validation or gate errors. Non-empty means no state was created. |
| `warnings` | Non-blocking notices. |
| `flags` | Merged flags; the same object is written to the state's `flags`. |
| `sources` | Winning tier per flag key. |
| `versionCfg` | Raw `[version]` config section as read. |
| `binaryVersion` | Build info of the `sdlc` binary. |
| `branch` | Current branch. |
| `worktree` | Active worktree root. |
| `stateFile` | Path of the new state file; empty when none was written. |
| `prunedOrphans` | Same-branch ship state files deleted. |
| `pipelineDisplay` | Rendered step table; only after state init. |
| `action`, `report` | GC branch only. |
| `next` | See the table below. |

| Outcome | `next` |
|---|---|
| Normal path, errors | `Fix the errors above, then call ship_prepare again.` |
| Normal path, success | `Confirm release level, then call ship_state with action:"begin-step" for the first step in flags.steps.` |
| GC, errors | `GC failed. Fix the errors above and retry ship_prepare with gc:true.` |
| GC, success | `GC complete. No further action needed.` |

#### Scenario: Success next line
- **WHEN** validation passes and state is written
- **THEN** `next` is `Confirm release level, then call ship_state with action:"begin-step" for the first step in flags.steps.`

### Requirement: Infrastructure errors
The tool SHALL return an `InfraError` when it cannot resolve the project root or read or write the state directory.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Not inside a git repository | `InfraError` | `resolve project root: ...` / run from inside a git repository |
| Listing `.sdlc-v2/runs/` fails | `InfraError` | `scan existing ship state files: ...` / check read permission on `.sdlc-v2/runs/` |
| Creating the state file fails | `InfraError` | `init ship state: ...` / check write permission and disk space |
| Writing the state file fails | `InfraError` | `write ship state: ...` / check write permission and disk space |

#### Scenario: Run outside a repository
- **WHEN** the tool is called outside any git repository
- **THEN** it returns an `InfraError` whose message starts with `resolve project root:`

### Requirement: OpenSpec materialize at ship start
After validation passes and before the state file is written, the tool SHALL materialize a staged OpenSpec change when `planFile` has an `**OpenSpec-Staging:**` header, as defined by the `openspec-staging` capability, and SHALL return the outcome in `openspec: {change, materialized}`.

- `dryRun: true` reports `openspec.materialized: "dry-run"` and writes nothing.
- A materialize error is added to `errors`, so no state file is created.

#### Scenario: Staged plan
- **WHEN** `ship_prepare({planFile:"<plan>", hasPlan:true})` runs and the plan stages `add-widget`
- **THEN** `openspec/changes/add-widget/` exists and is staged in git
- **AND** the output has `openspec: {change:"add-widget", materialized:"created"}`

#### Scenario: Materialize fails
- **WHEN** `openspec validate add-widget --strict` fails during materialize
- **THEN** `errors` contains the CLI output
- **AND** no ship state file is created

### Requirement: OpenSpec change from the plan header
When the `openspecChange` input is empty and `planFile` has `**Source:** openspec/changes/<name>/`, the tool SHALL set `flags.openspecChange` to `<name>` and `sources.openspecChange` to `"plan"`.

- A non-empty `openspecChange` input wins, with `sources.openspecChange` `"cli"`.
- When the input and the plan header name different changes, `warnings` gets `openspecChange "<input>" differs from plan Source "<name>"; using "<input>"`.

#### Scenario: Name from the plan
- **WHEN** the call has no `openspecChange` and the plan's `**Source:**` is `openspec/changes/add-widget/`
- **THEN** `flags.openspecChange` is `"add-widget"`
- **AND** `sources.openspecChange` is `"plan"`

### Requirement: Unauthored OpenSpec plan is refused
`ship_prepare` SHALL refuse a plan that has an `**OpenSpec-Create:**` line and no `**OpenSpec-Staging:**` or `**OpenSpec-Saved:**` line, or a Create or Staging line, no Saved line, and an OpenSpec Appendix that starts with `[TBD`. The refusal is in `errors`, names the plan file and the change, holds the fix text, and no state file is written. Text in a code fence is ignored.

#### Scenario: Create line only
- **WHEN** the plan has `**OpenSpec-Create:** cimd-document-redirects` and no Staging or Saved line
- **THEN** `errors` holds `plan <plan-file> names OpenSpec change "cimd-document-redirects" (**OpenSpec-Create:**), but its artifacts are not authored`
- **AND** the message holds `Run /sdlc:plan on the plan again`
- **AND** no ship state file is written

#### Scenario: Saved plan passes
- **WHEN** the plan has an `**OpenSpec-Saved:**` line
- **THEN** `errors` holds no OpenSpec header message

#### Scenario: Header in a code fence
- **WHEN** the only `**OpenSpec-Create:**` line is inside a code fence
- **THEN** `errors` holds no OpenSpec header message

### Requirement: Shared capability warning and base commit
`ship_prepare` SHALL add one warning for each capability spec that the named change and another active or staged change both edit, and SHALL store HEAD as `openspecBaseHead` in the ship state. Neither runs on a dry run. A failed `git rev-parse HEAD` adds a warning and stores no key.

#### Scenario: Shared spec
- **WHEN** the named change `a` and the active change `b` both have `specs/auth/`
- **THEN** `warnings` holds `OpenSpec change "a" and active change "b" both edit specs/auth/. Merge order decides which delta must be rebased.`

#### Scenario: rev-parse fails
- **WHEN** `git rev-parse HEAD` fails
- **THEN** `warnings` holds a line that starts with `openspecBaseHead not stored: git rev-parse HEAD:`
- **AND** the ship state has no `openspecBaseHead` key

### Requirement: Instructions check and seed
The tool SHALL read the `[instructions]` section from the main worktree. A config error SHALL add one `errors` entry that starts with `ship: config error, no step started.`, or `ship: a config file cannot be read, no step started.` when a file cannot be read, and the tool SHALL write no state. Otherwise the tool SHALL write one pending record for each instruction of the run keys.

- Run keys: the configured steps, received-review and commit-fixes when review is a step, and `ship`.

#### Scenario: Config error
- **WHEN** `local.toml` has `[[instructions.deploy]]`
- **THEN** `errors` has one entry that names the field `instructions.deploy`
- **AND** no state file is written

#### Scenario: Step not in the run
- **WHEN** `instructions.harden` is set and harden is not a step
- **THEN** no harden record is seeded

#### Scenario: Dry run
- **WHEN** `dryRun` is true
- **THEN** the records are seeded and none runs

### Requirement: Thread id output
The `ship_prepare` tool SHALL return `t3ThreadId` when the server process runs in a T3 Code thread.

#### Scenario: In a T3 thread
- **WHEN** `T3CODE_THREAD_ID` is `t-1`
- **THEN** the output has `t3ThreadId` `t-1`

#### Scenario: Outside T3 Code
- **WHEN** `T3CODE_THREAD_ID` is not set or not valid
- **THEN** the output has no `t3ThreadId`

#### Scenario: Thread id set but not valid
- **WHEN** `T3CODE_THREAD_ID` is `abc/def`
- **THEN** the output has no `t3ThreadId`
- **AND** `warnings` has one line that names `T3CODE_THREAD_ID` and says that it is ignored

### Requirement: Release intent setting read
The tool SHALL read `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root and return it as `releaseIntentMode`: `"ask"` or `"off"`. When the config-version gate passes or is skipped, no file, no `[pr]` section or no key gives `"off"` when `[version]` turns releases off, else `"ask"`. A read error, or a value other than the exact string `"ask"` or `"off"` SHALL add one `errors` entry and leave `releaseIntentMode` empty. The tool description names both reads.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** `releaseIntentMode` is `"ask"`
- **AND** `flags.bump` is `"patch"`
- **AND** `next` is `Confirm release level, then call ship_state with action:"begin-step" for the first step in flags.steps.`

#### Scenario: Release intent off
- **WHEN** `[pr]` holds `releaseIntent = "off"`
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: Config that does not parse
- **WHEN** the `[pr]` read fails because `.sdlc-v2/config.toml` is not valid TOML
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has an entry `[pr] of .sdlc-v2/config.toml is not valid TOML: <error>. Fix .sdlc-v2/config.toml so that it parses, then call ship_prepare again.`
- **AND** `releaseIntentMode` is `""`
- **AND** no state file is written

#### Scenario: Same advice as pr_apply
- **WHEN** a `[pr]` read fails or the value is bad
- **THEN** the `errors` entry is the message, then the suggestion, of the error that `pr_apply` returns for the same state, with `ship_prepare` in place of `pr_apply`

#### Scenario: Empty mode with no config read
- **WHEN** the call runs the `--gc` path, or the config-version gate fails
- **THEN** `releaseIntentMode` is `""`

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `errors` has the entry `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off". Set [pr] releaseIntent to "ask" or "off", or delete the key, then call ship_prepare again.`
- **AND** `releaseIntentMode` is `""`
- **AND** `next` is `Fix the errors above, then call ship_prepare again.`

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has an entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Check that .sdlc-v2/config.toml is a readable file, then call ship_prepare again.`

#### Scenario: Releases off and no key
- **WHEN** `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** `releaseIntentMode` is `"off"`
- **AND** `flags.bump` is absent

### Requirement: Bump inputs with release intent off
With `releaseIntentMode` `"off"`, the tool SHALL resolve no bump: `flags.bump` and `sources.bump` are absent. A non-empty `bump` input with `pr` in the step list SHALL add an `errors` entry. The check reads the raw `bump` input, not `sources.bump`. A local `ship.bump` with no `bump` input SHALL add one warning. A default bump or a `version.preRelease` or `version.preReleasePolicy` rule SHALL be ignored with no message. With `"ask"`, `flags.bump` is never empty.

#### Scenario: No bump input
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the input has no `bump` and the local files have no `ship.bump`
- **THEN** `flags.bump` is absent
- **AND** `errors` and `warnings` hold no bump entry
- **AND** `next` is `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.`

#### Scenario: CLI bump refused
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` and `pr` is in the step list
- **THEN** `errors` has the entry `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off) — remove --bump, or set [pr] releaseIntent to "ask". If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`
- **AND** no state file is written

#### Scenario: CLI bump refused with a pre-release label
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` with `pr` in the step list
- **AND** config sets `version.preRelease = "rc"`
- **THEN** `errors` has the same `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off)` entry

#### Scenario: Local bump warned
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** `.sdlc-v2/local.toml` `[ship]` sets `bump = "minor"` and the input has no `bump`
- **THEN** `warnings` has the line `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`
- **AND** `flags.bump` is absent

#### Scenario: CLI bump without the pr step
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` and `pr` is not in the step list
- **THEN** `errors` has only the existing entry `--bump "minor" specified but pr step is skipped — resolve by removing --bump or adding "pr" to ship.steps.`

#### Scenario: CLI bump refused with a local bump
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` with `pr` in the step list, and `.sdlc-v2/local.toml` `[ship]` sets `bump = "major"`
- **THEN** `errors` has the `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off)` entry
- **AND** `warnings` holds no bump entry

#### Scenario: Pre-release label ignored
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** config sets `version.preRelease = "rc"` and the input has no `bump` and the local files have no `ship.bump`
- **THEN** `flags.bump` is absent
- **AND** `errors` and `warnings` hold no bump entry

#### Scenario: End report and run card show no bump
- **WHEN** `releaseIntentMode` is `"off"` and the state is written
- **THEN** `ship_state` read returns an empty `reportData.bump`
- **AND** the end report and the run card show no bump item

#### Scenario: Old state with no mode key
- **WHEN** a state file has no `releaseIntentMode` key and `flags.bump` is `"minor"`
- **THEN** `ship_state` read returns no `releaseIntentMode`
- **AND** the end report shows `bump minor`

#### Scenario: Release intent off drops the bump
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the input has no `bump`
- **THEN** `flags.bump` is absent
- **AND** `sources.bump` is absent

### Requirement: Release intent state key
On a clean validation the tool SHALL also seed the state key `releaseIntentMode`: `"ask"` or `"off"`, the release intent when the run started (see "Release intent setting read"). A resumed run reads it from the state file. A state file written before this key existed has no key, and its readers treat it as `"ask"`.

#### Scenario: Release intent stored
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the call succeeds
- **THEN** the state file has `releaseIntentMode: "off"`
- **AND** the state file `flags` has no `bump`

### Requirement: Next line with release intent off
On the normal path with no `errors` and `releaseIntentMode` `"off"`, the tool SHALL set `next` to `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.` in place of the success row of "Output fields".

#### Scenario: Success next line with release intent off
- **WHEN** validation passes and state is written
- **AND** `releaseIntentMode` is `"off"`
- **THEN** `next` is `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.`

### Requirement: Plan file that is not a plan is refused
`ship_prepare` SHALL refuse a `planFile` that is a preplan topic file or a file with no `### Task N: <title>` heading outside a code fence. `errors` SHALL get two entries, the `PS1` or `PS3` message and fix of `validate` `plan_source`, and no state file is written. The OpenSpec header check SHALL NOT run on a refused file. A relative `planFile` SHALL resolve against the active worktree.

#### Scenario: Topic file
- **WHEN** `planFile` is a preplan topic file with an `**OpenSpec-Create:**` line
- **THEN** `errors` holds exactly 2 entries
- **AND** the first entry contains `is a preplan topic file, not a plan`
- **AND** the second entry starts with `Run /sdlc:plan`
- **AND** no ship state file is written

#### Scenario: File with no task heading
- **WHEN** `planFile` is a notes file with no task heading
- **THEN** the first entry of `errors` contains `is not an implementation plan`
- **AND** no ship state file is written

#### Scenario: Plan file that cannot be read
- **WHEN** `planFile` does not exist, or is over 8 MiB
- **THEN** `warnings` has an entry that starts with `plan unreadable, openspec change detection and materialize skipped:`
- **AND** `errors` has no entry about the type of the file
