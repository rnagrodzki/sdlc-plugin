# Spec Delta

## ADDED Requirements

### Requirement: plan_source action
The `plan_source` action SHALL tell whether `file` is an implementation plan. It SHALL do the tests of the diagram in order, and the first match wins. It SHALL return no finding for a plan and one finding for each other type, with `path` = the absolute path. It SHALL write nothing and read no config.

Order of the tests (links of both paths are resolved before the first test):

```mermaid
flowchart TD
  T1{"inside main worktree .sdlc-v2/preplan/ at any depth?"} -- yes --> PS1["PS1, error: topic file"]
  T1 -- no --> T2{"readable regular file of at most 8 MiB?"}
  T2 -- no --> PS2["PS2, warning: cannot be read"]
  T2 -- yes --> T3{"line 1 starts with # Preplan: (a BOM is ignored)?"}
  T3 -- yes --> PS1
  T3 -- no --> T4{"1 or more ### Task N: headings outside code fences?"}
  T4 -- yes --> OK["no finding: plan"]
  T4 -- no --> PS3["PS3, error: not a plan"]
```

#### Scenario: Plan
- **WHEN** `file` has the heading `### Task 1: a` outside a code fence and its line 1 is `# A Implementation Plan`
- **THEN** `findings` is an empty list

#### Scenario: File in the preplan folder
- **WHEN** `file` is inside `<main-worktree>/.sdlc-v2/preplan/`, has a changed line 1 and has task headings
- **THEN** `findings` holds one `PS1` finding

#### Scenario: Link to a topic file
- **WHEN** `file` is a link outside the preplan folder that points to a topic file
- **THEN** `findings` holds one `PS1` finding

#### Scenario: Copy of a topic file with task headings
- **WHEN** `file` is outside the preplan folder, its line 1 is `# Preplan: a`, and it has task headings
- **THEN** `findings` holds one `PS1` finding

#### Scenario: Similar title
- **WHEN** line 1 is `# Preplan Stop Implementation Plan` and the file has task headings
- **THEN** `findings` is an empty list

#### Scenario: Title marker below line 1
- **WHEN** line 3 is `# Preplan: a` and the file has task headings
- **THEN** `findings` is an empty list

#### Scenario: Task heading only in a code fence
- **WHEN** the only `### Task 1: a` line is inside a code fence
- **THEN** `findings` holds one `PS3` finding

#### Scenario: Empty file
- **WHEN** `file` is an empty file outside the preplan folder
- **THEN** `findings` holds one `PS3` finding

#### Scenario: Absent file
- **WHEN** `file` does not exist and is outside the preplan folder
- **THEN** `findings` holds one `PS2` finding

#### Scenario: Relative path in a linked worktree
- **WHEN** the tool runs in a linked worktree with a relative `file` that exists only there
- **THEN** the tool reads the file of the linked worktree

### Requirement: plan_source finding texts
Each `plan_source` finding SHALL hold the `message` and the `fix` below. `message` SHALL mask secrets first, then cut a path or a cause at 300 characters with `…`. `path` and `fix` SHALL keep the full path.

```text
PS1 message: <path> is a preplan topic file, not a plan. It does not lock all technical decisions.
PS1 fix:     Run /sdlc:plan "<path>" first. Then give the plan file that plan writes to /sdlc:ship --plan or /sdlc:execute.
PS2 message: Cannot read <path>: <cause>. The plan check did not run on its content.
PS2 fix:     Check the path of the plan file.
PS3 message: <path> is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.
PS3 fix:     the PS1 fix, then: Do not add task headings by hand.
```

#### Scenario: Topic file text
- **WHEN** `file` is the topic file `/repo/.sdlc-v2/preplan/2026-12-12-a.md`
- **THEN** `fix` starts with `Run /sdlc:plan "/repo/.sdlc-v2/preplan/2026-12-12-a.md" first.`

#### Scenario: Long path
- **WHEN** the absolute path has 301 characters
- **THEN** the path in `message` is cut and ends with `…`
- **AND** `path` and `fix` hold the full path

### Requirement: Cause text of a worktree error
When a worktree root cannot be resolved, each action SHALL mask the secrets in the cause first, then cut the cause at 300 characters with `…`.

#### Scenario: Secret in the cause
- **WHEN** the active worktree cannot be resolved and the cause holds a token and more than 300 characters
- **THEN** the message holds no token
- **AND** the message ends with `…`

### Requirement: plan_source input errors
The `plan_source` action SHALL return a `DomainError` with a Suggestion when `file` is empty or when the absolute path is over 4096 bytes.

#### Scenario: Empty file input
- **WHEN** `plan_source` runs with an empty `file`
- **THEN** the result is a `DomainError` `plan_source: file is required`

#### Scenario: Path over the limit
- **WHEN** the absolute path of `file` is 4097 bytes
- **THEN** the result is a `DomainError` `plan_source: the absolute path of file is 4097 bytes, over the 4096 byte limit`

## MODIFIED Requirements

### Requirement: Actions and input fields
The tool SHALL run the validator named by `action` and SHALL use only the input fields listed for that action; other fields are ignored.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `action` | string (enum) | yes | one of the 12 actions below, e.g. `plan_format` | Validator to run |
| `file` | string | `plan_format`, `plan_style`, `plan_gates` and `plan_source` only | path, absolute or relative to the root of the action, e.g. `docs/plans/x.md` | Plan file to check |
| `final` | boolean | no | `true` / `false` | `plan_format`: also run PF9, and PF10 when `template` is set |
| `template` | string | no | path, e.g. `.sdlc-v2/plan-template.md` | `plan_format`: template for PF10 and for the PF13 measured sections; `plan_style`: template for the measured sections |
| `strict` | boolean | no | `true` / `false` | `cost_tiers`: report `INHERITED` as `error` instead of `warning` |
| `section` | string | no | config section name, e.g. `execute`; default `plan` | `guardrails`: section to read |
| `activeWorktree` | boolean | no | `true` / `false` | `guardrails`: read the active worktree's config |
| `candidatesJson` | string | no | JSON-encoded array of guardrail entries, e.g. `[{"id":"no-ci-bypass","description":"Plans must not skip CI.","severity":"error"}]` | `guardrails`: proposed entries checked in memory together with the section on disk; nothing is written |
| `body` | string | `pr_body` only | plain text PR body | PR body to check |

| `action` | Inputs used | Root read | Finding IDs |
|---|---|---|---|
| `plan_format` | `file`, `final`, `template` | main | `PF1`–`PF7`, `PF9`, `PF10`, `PF11`, `PF12`, `PF13`, `PF14` |
| `plan_style` | `file`, `template` | main | `PF13` |
| `plan_gates` | `file` | active | `G3`, `G4`, `G8`, `G9`, `G10`, `G12`, `G18` |
| `plan_source` | `file` | main, active | `PS1`–`PS3` |
| `discovery` | none | main | `PD1`–`PD16` |
| `pr_template` | none | main | `V1`–`V5` |
| `cost_tiers` | `strict` | main | `INHERITED`, `MISSING_DOC`, `DRIFT`, `STALE_DOC`, `NO_COST_DOC` |
| `guardrails` | `section`, `activeWorktree`, `candidatesJson` | main; active with `activeWorktree: true` | the guardrail id |
| `dimensions` | none | active, else main | `D0`–`D13`, `UNKNOWN` |
| `pr_body` | `body` | main | `PR_BODY` |
| `ci_script_drift` | none | main | `CI_SCRIPT_OUTDATED`, `CI_SCRIPT_MISSING` |
| `worktree_anchoring` | none | main and active | `WORKTREE_ANCHOR_BARE`, `WORKTREE_ANCHOR_MISMATCH`, `WORKTREE_ANCHOR_STRAY_STATE` |

- Annotations: `Title: "Validate SDLC artifacts"`, `ReadOnly: true`, `Idempotent: true`, `OpenWorld: false`. No action writes files.

#### Scenario: Unused field is ignored
- **WHEN** the tool is called with `action: "discovery"` and `activeWorktree: true`
- **THEN** the findings are the same as without `activeWorktree`

#### Scenario: Tool description
- **WHEN** a client lists the tools
- **THEN** the description of `validate` names `candidatesJson` and the `fix` field for the `guardrails` action

### Requirement: Findings output
The tool SHALL return `findings` for failed checks only; an empty `findings` list means every check passed.

| Field | Meaning |
|---|---|
| `findings[].id` | Check id (see the actions table) |
| `findings[].severity` | `error` or `warning` |
| `findings[].message` | What is wrong |
| `findings[].path` | File the finding is about; empty for some actions |
| `findings[].fix` | Accepted shape, inline (for `guardrails`: the repair step); set on every `plan_format`, `plan_style`, `guardrails` and `plan_source` finding, omitted by other actions |
| `worktreeAnchoring` | `worktree_anchoring` only |
| `styleReport` | `plan_style` only, returned on every call, pass or fail; omitted for other actions |

#### Scenario: All checks pass
- **WHEN** `action: "guardrails"` runs on a project with no `.sdlc-v2/config.toml`
- **THEN** `findings` is an empty list

### Requirement: Root selection
The tool SHALL read from the main worktree root, except for the cases below that read the active worktree root.

| Case | Root | Active root cannot be resolved |
|---|---|---|
| `dimensions`, `ci_script_drift` | active | falls back to main (no error) |
| `plan_gates`, and `plan_source` with a relative `file` | active | `InfraError` `resolve active worktree for <action>: <cause>` |
| `guardrails` with `activeWorktree: true` | active | `InfraError` `resolve active worktree for guardrails activeWorktree:true: <cause>` |
| Every other case | main | n/a |
| Main root cannot be resolved (any action) | n/a | `InfraError` `resolve project root: <cause>` |

#### Scenario: Guardrails from a linked worktree
- **WHEN** the tool runs from a linked worktree whose `.sdlc-v2/config.toml` has guardrail `Bad_ID` and the main worktree's config does not
- **THEN** `action: "guardrails", activeWorktree: true` reports `Bad_ID`
- **AND** `action: "guardrails"` without the flag does not

#### Scenario: Opt-in with no active worktree fails loud
- **WHEN** the tool runs from the main repo's `.git` directory with `action: "guardrails", activeWorktree: true`
- **THEN** the result is an `InfraError` whose message contains `resolve active worktree`
- **AND** `action: "dimensions"` from the same place succeeds

#### Scenario: CI drift from a linked worktree
- **WHEN** CI files were scaffolded only in a linked worktree and the tool runs there with `action: "ci_script_drift"`
- **THEN** `findings` is an empty list

#### Scenario: plan_gates with no active worktree fails loud
- **WHEN** the tool runs from the main repo's `.git` directory with `action: "plan_gates"`
- **THEN** the result is an `InfraError` whose message starts with `resolve active worktree for plan_gates`

#### Scenario: plan_source with no active worktree fails loud
- **WHEN** the active worktree cannot be resolved and the tool runs with `action: "plan_source"` and a relative `file`
- **THEN** the result is an `InfraError` whose message starts with `resolve active worktree for plan_source`
- **AND** its Suggestion says to run inside the active git working tree or to pass an absolute file path
