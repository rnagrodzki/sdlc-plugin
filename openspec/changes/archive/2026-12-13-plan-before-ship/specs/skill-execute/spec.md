# Spec Delta

## ADDED Requirements

### Requirement: Plan file check at the start of a run
When the plan path comes from an argument, the execute skill SHALL call `validate({action: "plan_source", file: "<path>"})` after the plan-argument gate and before it makes a branch or rebases. `--auto` and `--resume` with a plan path SHALL NOT skip the check. A path from the state file gets no check.

#### Scenario: Position of the check
- **WHEN** the user runs `/sdlc:execute docs/plan.md --rebase auto` and the file is a plan
- **THEN** the skill calls `validate` with `plan_source` before the workspace step and before the rebase

#### Scenario: Resume with the saved path
- **WHEN** `--resume` is passed with no plan path
- **THEN** the skill does not call `validate` with `plan_source`

### Requirement: Result of the plan file check
The execute skill SHALL do the action of the table for each result of the plan file check, with no question to the user.

| Result | Action |
|---|---|
| `PS1` or `PS3` | print `message` and `fix`, then stop |
| `PS2` | print `message`, then continue |
| no finding | print nothing, then continue |
| tool error | print the error and its Suggestion, then stop |

#### Scenario: Topic file
- **WHEN** the user runs `/sdlc:execute .sdlc-v2/preplan/2026-12-12-a.md`
- **THEN** the skill prints the `PS1` message and fix and stops
- **AND** it makes no branch, no rebase and no execute state file
- **AND** it prints `Run card: not shown, the run did not start.`

#### Scenario: Started by ship
- **WHEN** ship started the run and the check stops
- **THEN** the skill prints no run card line

#### Scenario: Plan file that cannot be read
- **WHEN** the file of the plan argument does not exist
- **THEN** the skill prints the `PS2` message and continues to the workspace step

### Requirement: Plan file refused by a tool
When `wave-compute` or `init` refuses the plan file, the execute skill SHALL print the error and its Suggestion and SHALL stop with no code change. It SHALL print `Run card: not shown, the run did not start.` only on a new run that ship did not start.

#### Scenario: Agent skipped the first check
- **WHEN** the first check did not run and `wave-compute` refuses a topic file
- **THEN** the skill prints the error and its Suggestion and stops
- **AND** no task of the file runs

#### Scenario: Refused on resume
- **WHEN** `wave-compute` refuses the saved plan file of a resumed run
- **THEN** the skill prints no run card line
- **AND** the state of the run does not change

## MODIFIED Requirements

### Requirement: Startup call order and state access
The skill SHALL call `execute_state` with `action: "read"` as its first action and `action: "resolve-config"` as its second action, and SHALL use `execute_state` as the only way to read or write run state.

Startup order before any plan work:

```mermaid
sequenceDiagram
    participant User
    participant Skill as Skill execute
    participant ES as execute_state
    participant V as validate
    participant FS
    User->>Skill: /execute plan-path flags
    Skill->>ES: action read, current branch
    ES-->>Skill: planPath, resumeBriefing, context, or DataError
    Skill->>ES: action resolve-config
    ES-->>Skill: auto, quality, highRiskAutoApprove, commitWaves, sources, warnings
    Skill->>Skill: plan-argument gate
    Skill->>V: action plan_source, path from an argument only
    V-->>Skill: no finding, PS1, PS2, PS3 or an error
    Skill->>FS: Read plan file
```

- `resolve-config` inputs: `branch`, `quality` (only when `--quality` was passed), `auto` (true only when `--auto` was passed), `commitWaves` (only when `--commit-waves` was passed).
- The skill stores the response's `commitWaves` boolean as the string `"true"` or `"false"`.
- The skill prints one line: `Execute config: auto=<auto> (<sources.auto>), quality=<quality or "prompt"> (<sources.quality>), highRiskAutoApprove=<value> (<sources.highRiskAutoApprove>), commitWaves=<value> (<sources.commitWaves>)`.
- The skill does not read `.sdlc-v2/config.toml` or `.sdlc-v2/local.toml` to get `auto`, `quality`, `highRiskAutoApprove`, or `commitWaves`.
- The skill does not read `.sdlc-v2/runs/*.json` directly and never hand-writes JSON there.
- The skill does not touch `ship-*` state files or the `ship_state` tool.

#### Scenario: No prior run for the branch
- **WHEN** `execute_state` `read` returns a `DataError` "no state file found for branch ..."
- **THEN** the skill treats it as "no prior run"
- **AND** the skill continues Step 0 normally

#### Scenario: resolve-config returns warnings
- **WHEN** the `resolve-config` response carries `warnings`
- **THEN** the skill shows each warning verbatim, including the notice that personal keys moved from `.sdlc-v2/config.toml` to `.sdlc-v2/local.toml`

#### Scenario: resolve-config returns an error
- **WHEN** `resolve-config` returns an error
- **THEN** the skill shows the error message and suggestion
- **AND** the skill stops without falling back to defaults
