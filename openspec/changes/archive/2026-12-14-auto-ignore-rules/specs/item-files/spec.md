## MODIFIED Requirements

### Requirement: Session start names open items and a missing ignore rule
The session start SHALL count the open deferred items of the active worktree and SHALL print the lines below. A failure of this check SHALL NOT stop the session start.

#### Scenario: Old ignore file
- **WHEN** the active worktree has 3 open deferred items and the sdlc block of its `.sdlc-v2/.gitignore` has no rule for `items/`
- **THEN** the session start adds the rule before it makes the check of the ignore rule
- **AND** it prints the count line with `3` and no line of the ignore check

#### Scenario: Lines of the session start
- **WHEN** a session starts in a state of this table
- **THEN** it prints the line of the second column

| State | Line |
|---|---|
| No open deferred item | none |
| `<n>` open deferred items | `sdlc: <n> deferred items open — run /sdlc:deferred to triage` |
| A file that cannot be read | `sdlc: 1 item file cannot be read — open .sdlc-v2/items/<name>` |
| An item file exists and git ignores the directory | `sdlc: git ignores .sdlc-v2/items/, so other contributors do not see your items — <step>`. `<step>` is `remove this ignore rule: <file>:<line>:<rule>`, or `run /sdlc:setup: .sdlc-v2/.gitignore has no sdlc block` |
| An item file exists and git cannot answer the ignore check | `sdlc: git cannot check the ignore rule of .sdlc-v2/items (<cause>) — run git status` |
| The directory cannot be read | `sdlc: deferred items cannot be read (<cause>) — check the access rights of .sdlc-v2/items` |

## ADDED Requirements

### Requirement: Ignore rules follow the installed version
The plugin SHALL add each ignore rule of the installed version that is missing in the sdlc block of `.sdlc-v2/.gitignore`, at each session start and at each `commit_apply` call, with no `/sdlc:setup` run. It SHALL NOT remove a line. A failure SHALL NOT stop the session start or the commit.

```mermaid
flowchart LR
  A["Session start"] --> C["Add the missing rules"]:::new
  B["commit_apply"] --> C
  C --> D["Item commit holds the file"]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

- The rules stay in their order, because `*` must come before each exception. The other lines of the block follow them.
- The lines outside the block and the position of the block do not change.
- The update applies to the active worktree.

#### Scenario: Rule of a new version
- **WHEN** a session starts in a project with the block of an older version
- **THEN** the block holds each rule of the installed version
- **AND** the session start prints `sdlc: added the missing rules to .sdlc-v2/.gitignore — commit this file, or let the next /sdlc:commit do it`
- **AND** the next session start does not write the file and prints no line about it

#### Scenario: Two versions in one team
- **WHEN** the block holds each rule of the installed version and one more rule of a newer version
- **THEN** the file does not change

#### Scenario: State of the file
- **WHEN** the update runs in a state of this table
- **THEN** the result is the one of the second column

| State | Result |
|---|---|
| No `.sdlc-v2/.gitignore` | No file is written |
| The file has text and no block | The file does not change |
| A begin line or an end line is missing or is there twice, the file has an open merge conflict, or it is not a regular file | The file does not change, and the session start prints `sdlc: .sdlc-v2/.gitignore was not updated (<cause>) — correct the cause, then start a new session` |
