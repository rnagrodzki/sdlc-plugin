# Spec Delta

## ADDED Requirements

### Requirement: init refuses a file that is not a plan
The `init` action SHALL return a DomainError when `planPath` names a preplan topic file or a file with no `### Task N: <title>` heading outside a code fence. The message and the Suggestion SHALL be the `PS1` or `PS3` message and fix of `validate` `plan_source`. The refusal SHALL occur before `init` writes an OpenSpec change or a state file. A relative `planPath` SHALL resolve against the active worktree, and the state SHALL store the absolute path.

#### Scenario: Topic file
- **WHEN** `init` gets a `planPath` that is a preplan topic file
- **THEN** the tool fails with a DomainError whose Suggestion starts with `Run /sdlc:plan`
- **AND** no execute state file and no OpenSpec change is written

#### Scenario: File with no task heading
- **WHEN** `init` gets a `planPath` of a notes file with no task heading
- **THEN** the tool fails with a DomainError whose message contains `is not an implementation plan`

#### Scenario: Relative plan path of init
- **WHEN** `init` gets a relative `planPath` and the active worktree is a linked worktree
- **THEN** the state holds the absolute path of the file in the linked worktree

#### Scenario: Plan over 8 MiB
- **WHEN** the plan file is over 8 MiB
- **THEN** `init` succeeds
- **AND** `warnings` contains `init: openspec ref stamp skipped: plan unreadable:`

## MODIFIED Requirements

### Requirement: wave-compute action
The `wave-compute` action SHALL parse the plan at `planPath` and return a wave schedule without reading or writing any execution state.

| Output field | Meaning |
|---|---|
| `route` | `direct` (no waves needed) or `waves` |
| `preWave` | Trivial tasks with no dependencies and at least one dependent, run before wave 1 |
| `waves[]` | `{number, tasks[], expectedFiles[], verificationHint?}` |
| `waves[].tasks[]` | `{id, name, complexity, risk, files[], verify}`; `id` is a string |
| `errors` | soft errors, e.g. `ExtraDep references unknown task <n>`; present only when non-empty |

- Tasks come from `### Task N: <title>` headings with `**Complexity:**`, `**Risk:**`, `**Depends on:**`, `**Verify:**`, and `**Files:**` fields.
- `route` is `direct` for 3 or fewer tasks that are all Trivial/Standard with no High risk.
- Empty lists serialize as `[]`, never `null`.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `planPath` empty | DomainError | `wave-compute: planPath is required` |
| `extraDepsJson` not JSON | DomainError | `wave-compute: extraDepsJson is not valid JSON: <err>` |
| plan file unreadable | InfraError | `wave-compute: read plan file "<path>": <err>` |
| topic file, or no task headings | DomainError | `PS1` or `PS3` message and fix of `validate` `plan_source` |
| missing or invalid Complexity/Risk | DomainError | `wave-compute: plan task metadata invalid: <issues>` |
| dependency cycle or bad reference | DomainError | `wave-compute: <err>` / fix the Depends-on reference |

#### Scenario: Small simple plan
- **WHEN** the plan has two Trivial/Standard, Low-risk tasks
- **THEN** `route` is `direct` and `preWave` and `waves` are empty lists

#### Scenario: Extra dependencies merged
- **WHEN** `extraDepsJson` adds a dependency not in any `**Depends on:**` field
- **THEN** the schedule honors both the plan dependencies and the extra one

#### Scenario: Circular dependency
- **WHEN** Task 1 depends on Task 2 and Task 2 depends on Task 1
- **THEN** the tool fails with a DomainError

#### Scenario: Topic file with task headings
- **WHEN** `planPath` is a preplan topic file with a `### Task 1: a` heading
- **THEN** the tool fails with a DomainError whose message contains `is a preplan topic file, not a plan`
- **AND** its Suggestion starts with `Run /sdlc:plan`

#### Scenario: File with no task heading
- **WHEN** the plan file has no `### Task N: <title>` heading outside a code fence
- **THEN** the tool fails with a DomainError whose message contains `is not an implementation plan`
- **AND** its Suggestion ends with `Do not add task headings by hand.`

#### Scenario: Plan over 8 MiB
- **WHEN** the plan file is over 8 MiB
- **THEN** the tool fails with the InfraError of an unreadable plan file
- **AND** its Suggestion is `Pass a planPath that is a readable regular file of at most 8 MiB, then retry.`

#### Scenario: Relative plan path
- **WHEN** `planPath` is relative and the active worktree is a linked worktree
- **THEN** the tool reads the file of the linked worktree

#### Scenario: Secret in the plan path
- **WHEN** the plan file cannot be read and its path holds a token
- **THEN** the message holds no token

### Requirement: init stores planned task names
The `init` action SHALL write `plannedTasks` with one `{id, name}` for each `### Task N:` heading of a readable plan file, in plan order. Headings inside code fences SHALL be ignored. Without a readable plan file, `init` SHALL write no `plannedTasks` key.

#### Scenario: Plan with three tasks
- **WHEN** `init` gets a `planPath` whose plan has 3 task headings
- **THEN** the state has `plannedTasks` with ids `1`, `2`, `3` and their titles

#### Scenario: No plan path
- **WHEN** `init` gets no `planPath`
- **THEN** the state has no `plannedTasks` key

#### Scenario: Plan with no task headings
- **WHEN** the plan file has no task heading
- **THEN** `init` returns a DomainError and writes no state
