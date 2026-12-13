# Spec Delta

## ADDED Requirements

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
