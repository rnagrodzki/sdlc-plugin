# Proposal

## Why

- Problem: ship and execute do not recognize a preplan topic file. A user can go from preplan to ship with no plan, so an agent writes tasks that no user approved.
- Evidence: a maintainer comment on GitHub issue #125. `internal/tools/execute_waves.go:82-83` tells the agent: `Add at least one "### Task N: <title>" heading to the plan file at planPath, then retry.`
- Why now: preplan ends with no next step today, so the wrong command is easy to run.

## What Changes

| Area | Before | After |
|---|---|---|
| End of preplan, the user does not start plan | no next step | prints that the file is not a plan, and the `/sdlc:plan` command |
| **BREAKING** start of ship with `--plan` | makes a branch and a run for each file | checks the file first. A topic file or a file with no task heading stops with the `/sdlc:plan` command |
| **BREAKING** start of execute with a plan path | makes a branch, then stops late or runs the file | the same check and the same stop, before the branch and the rebase |
| `validate` | 11 actions | 12 actions: `plan_source` gives the type of one file |
| `ship_prepare` | writes the ship state for each file | refuses the two wrong file types in `errors`, writes nothing |
| `execute_state` `wave-compute` | makes waves from a topic file with task headings. Tells the agent to add a heading to a file with none | refuses both and names `/sdlc:plan` |
| `execute_state` `init` | writes the execute state for each file | refuses both before each write |
| Relative plan path in the three tools | starts at the working folder of the server | starts at the active worktree |
| Plan file over 8 MiB in the three tools | read | treated as a file that cannot be read |

Flow from preplan to the first change of the repository (new and changed steps marked):

```mermaid
flowchart TD
  A["preplan: topic file is ready for plan"] --> B{"user starts plan?"}
  B -- yes --> P["/sdlc:plan writes a plan file"]
  B -- no --> C["preplan prints the next-step message"]
  C --> P
  P --> D["/sdlc:ship --plan or /sdlc:execute"]
  C -. wrong file .-> D
  D --> E{"validate plan_source"}
  E -- "PS1 or PS3" --> F["print the /sdlc:plan command and stop"]
  E -- "PS2" --> W["print a warning"]
  W --> G["branch and run state"]
  E -- "no finding" --> G
  G --> H{"ship_prepare, wave-compute, init: is it a plan?"}
  H -- no --> F
  H -- yes --> I["execute the tasks"]
  class C,E,F,W new
  class H changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tool-validate`: new action `plan_source` with the findings `PS1`, `PS2`, `PS3`. The cause text of a worktree error is masked and cut.
- `tool-ship-prepare`: refuses a `planFile` that is not a plan.
- `tool-execute-state`: `wave-compute` and `init` refuse a `planPath` that is not a plan.
- `skill-ship`: checks the file of `--plan` before the branch and the run state.
- `skill-execute`: checks the file of the plan argument before the branch and the rebase.
- `skill-preplan`: prints the next-step message at the handoff.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/tools/plan_source.go` | MCP tool | new shared check of the file type |
| `internal/tools/validators.go` | MCP tool | action `plan_source` |
| `internal/tools/plan_support.go`, `internal/tools/dashboard_preplans.go` | MCP tool | one shared constant for the topic title |
| `internal/tools/ship.go` | MCP tool | refusal in `errors` |
| `internal/tools/execute_waves.go`, `internal/tools/execute_state.go` | MCP tool | refusal in `wave-compute` and `init` |
| `plugins/sdlc/schemas/execute-state.schema.json` | schema | description of `plannedTasks` |
| `plugins/sdlc/skills/ship/SKILL.md`, `plugins/sdlc/skills/execute/SKILL.md`, `plugins/sdlc/skills/preplan/SKILL.md` | skill | the check and the message |
| `docs/skills/`, `docs/getting-started.md`, `docs/internal/plan-architecture.md` | doc | the stop, the fix and the new action |
| `tests/integration/plan_source_flow_test.go` | CI | end-to-end test of the four calls |
