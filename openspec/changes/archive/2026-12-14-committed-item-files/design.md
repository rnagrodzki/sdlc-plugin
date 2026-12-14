# Design

## Context

- Two single files hold the deferred items and the failure log. Git ignores both, and each write changes one shared file.
- The commit tool leaves out every path under `.sdlc-v2/`. Two actions of execute stage the whole tree.
- The entry of the log step comes after the pull request, so no commit of the run can hold it.

## Goals / Non-Goals

**Goals:**

- Every committed item is visible to each contributor after `git pull`.
- Two branches that add items never change the same file.
- No item file holds a known secret or a home folder path.

**Non-Goals:**

- No move of the items of the old files.
- No list of the items of all worktrees.
- No status `resolved`. The git history keeps closed items.
- No commit by the dashboard.
- No config key for a limit.

## Architecture

Components that read or write item files:

```mermaid
flowchart LR
  subgraph Skills
    SH["ship"]
    EX["execute"]
    HA["harden, deferred, received-review"]
    CO["commit"]
  end
  subgraph Tools["MCP tools"]
    SS["ship_state"]
    ES["execute_state"]
    LL["learnings_log, mcp_failure_record"]
    CA["commit_prepare, commit_apply"]
    PO["prepare_orchestrator"]
  end
  subgraph Internal["Internal packages"]
    IT["items: format, mask, limits"]:::new
    DB["dashboard server"]
    HO["session start hook"]
  end
  subgraph External
    FS[".sdlc-v2/items/*.md"]:::new
    GI["git"]
  end
  SH --> SS
  SH --> CA
  EX --> ES
  HA --> SS
  HA --> LL
  HA --> PO
  CO --> CA
  SS --> IT
  ES --> IT
  LL --> IT
  PO --> IT
  CA --> IT
  DB --> IT
  HO --> IT
  IT --> FS
  CA --> GI
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

Main flow of one ship run, from a deferred finding to the close:

```mermaid
sequenceDiagram
  participant SH as ship skill
  participant SS as ship_state
  participant LL as learnings_log
  participant IT as item files
  participant CA as commit_apply
  participant PR as pr skill
  SH->>SS: defer one finding
  SS->>IT: write one masked file
  SH->>LL: append the entry of the run
  LL->>IT: write one masked file
  SH->>CA: itemsOnly true
  CA->>IT: list changed item files
  CA-->>SH: itemsSha, itemPaths
  SH->>PR: open the pull request
  SH->>SS: deferred_resolve after the triage
  SS->>IT: delete the files of the group
  SH->>CA: itemsOnly true, push true
  CA-->>SH: itemsSha, pushed
```

States of one item:

```mermaid
stateDiagram-v2
  [*] --> Open: file written
  Open --> Open: repeat file, or edit in the dashboard
  Open --> Committed: item commit
  Committed --> Committed: repeat file, or edit in the dashboard
  Open --> Closed: files deleted
  Committed --> Closed: files deleted
  Closed --> [*]
```

## Data contracts

One item file:

```markdown
---
kind: deferred
key: review-deferred-2026-12-13T10:15:00Z-1
created: "2026-12-13T10:15:00Z"
source: received-review
priority: medium
severity: medium
file: internal/tools/ship.go
line: 120
reason: needs-direction
---
The retry does not stop after the last attempt.
```

Functions of the item package:

```go
func Create(worktreeRoot string, in Item, now time.Time) (Created, error)
func List(worktreeRoot, kind string) (groups []Group, warnings []string, err error)
func CheckFile(worktreeRoot, name string) (Item, error)
func Get(worktreeRoot, id string) (Versioned, error)
func Save(worktreeRoot, id, version, body string, priority *string) (Versioned, error)
func Delete(worktreeRoot, kind string, ids []string) (Deleted, error)
func RecordFailure(worktreeRoot string, f telemetry.Failure, now time.Time) (Created, error)
```

Managed block of `.sdlc-v2/.gitignore`, before and after:

```diff
  # >>> sdlc-v2 managed (do not edit) — selective ignores
  *
  !.gitignore
  !config.toml
  !review-dimensions/
  !review-dimensions/**
+ !items/
+ !items/**
  # <<< sdlc-v2 managed
```

Step order of ship, before and after:

```diff
- execute, commit, review, verify-openspec, archive-openspec, harden, pr, verify-pipeline, await-remote-review, learnings-commit
+ execute, commit, review, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review
```

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Place of the code | one new package for items | more code in the two old stores | one place defines the format, the mask and the repeat rule |
| Place of the files | worktree of the current branch | main worktree | the branch must commit its own items |
| Repeat | a new file that names the root item | an edit of the open item | two branches never change the same file |
| Root of a group | the oldest item with the same key and kind | the newest item | each contributor gets the same answer after a merge |
| Same key in two branches | two groups. A close by key stops and names both ids | a silent close of one group | no item is hidden |
| Mask | a wider mask for items only, before each truncation | a change of the shared mask | other callers need real paths in their texts |
| Commit of items | a second commit with exact paths | item files in the code commit | a reviewer reads the code commit alone |
| Trigger of the item commit in ship | four fixed points | only the log step | a user can switch the log step off |
| Failure after the pull request | no item file when no fix commit follows | a new commit on the open pull request | a push starts the checks again |
| Version of an edit | hash of the file bytes | change time of the file | a checkout changes times |
| Ignore rule | setup writes it, other tools warn | an automatic change of the ignore file | the user chose this rule |
| Remove by id | item ids | positions in the log | a position changes after each remove |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| Private data goes into a public commit | the data stays in the git history | mask before each write, and tests with fake tokens for create and edit |
| An old ignore file hides the items | the team does not see them | a warning in `commit_apply` and at the session start |
| A delete removes an item that git does not hold | the item is lost | the dialog names the number of such items |
| Two processes save the same item at the same time | one edit is lost | the version check. The page shows the newer text at its next read |
| Old and new texts of the skills mix during the work | a skill names an old input | merge the branch as one unit. The last task searches for old names |
| Many item files | a slow list | at most 5000 new files and a parse cache in the dashboard |
