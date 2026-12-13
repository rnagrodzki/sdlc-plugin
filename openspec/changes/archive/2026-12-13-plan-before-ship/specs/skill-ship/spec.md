# Spec Delta

## ADDED Requirements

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
