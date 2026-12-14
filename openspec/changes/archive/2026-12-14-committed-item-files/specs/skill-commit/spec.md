## ADDED Requirements

### Requirement: Item commit message
When `itemPaths` is not empty, the skill SHALL draft a separate message for the item commit and SHALL send it as `itemsMessage` in the same `commit_apply` call. With item changes only, it SHALL call `commit_apply` with `itemsOnly: true` and no `message`.

- One approval covers both commits. `--scope` and `--type` change the code message only.
- With item changes only, the skill does not dispatch `sdlc:commit-orchestrator`.

#### Scenario: Code and one item
- **WHEN** code files and one item file changed
- **THEN** the plan shows both messages and the path of the item file before the question
- **AND** one `commit_apply` call has `message` and `itemsMessage`

#### Scenario: Items only
- **WHEN** only item files changed and the user answers `yes`
- **THEN** the skill calls `commit_apply` with `itemsOnly: true` and no `message`

#### Scenario: Call for each kind of change
- **WHEN** the user approves the commit plan
- **THEN** the call has the fields of the row that matches the changes

| Changes | Commit plan | Call |
|---|---|---|
| Code only | Code message | `message` |
| Code and items | Code message and item message | `message` and `itemsMessage` |
| Items only | Item message | `itemsOnly: true` and `itemsMessage` |

## MODIFIED Requirements

### Requirement: Main flow order
The skill SHALL call `commit_prepare` first, then dispatch `sdlc:commit-orchestrator` when a code change exists, then draft the item commit message when an item file changed, then get approval, then pass the subject-pattern gate and the link gate, and only then call `commit_apply`.

Main flow of one `/commit` run that ends in a commit:

```mermaid
sequenceDiagram
    actor User
    participant Skill
    participant CP as commit_prepare
    participant O as Subagent commit-orchestrator
    participant FS
    participant LV as links_validate
    participant CA as commit_apply
    Skill->>CP: skipConfigCheck false, sessionID empty
    CP->>FS: write manifest JSON
    CP-->>Skill: context plus manifestPath
    Skill->>O: MANIFEST_FILE, PROJECT_ROOT, optional TYPE_HINT and SCOPE_HINT
    O->>FS: read manifest
    O-->>Skill: commit message string
    Skill->>Skill: draft the item commit message when itemPaths is not empty
    Skill->>User: commit plan, then ask Commit as shown?
    User-->>Skill: yes
    Skill->>Skill: subject-pattern gate
    Skill->>FS: write message body to a scratch file
    Skill->>LV: file, offline false
    LV-->>Skill: results with no violation
    Skill->>CA: message, itemsMessage, skipConfigCheck false, sessionID empty
    CA-->>Skill: sha, itemsSha, itemPaths, summary, skipped paths, warnings, next
    Skill->>User: committed sha and summary
```

#### Scenario: Link gate fails
- **WHEN** `links_validate` returns an entry with `status` `violation`
- **THEN** the skill does not call `commit_apply`

### Requirement: Context gathering stop paths
The skill SHALL call `commit_prepare({ skipConfigCheck: false, sessionID: "" })` and SHALL stop when the call fails or its `errors` list is non-empty. It SHALL show every `warnings` entry before continuing.

| Condition | Skill action |
|---|---|
| `commit_prepare` returns a tool error | Show the error, stop |
| `errors` is non-empty (e.g. `no files staged for commit`, `config check failed: ...`) | Show each error, stop |
| `warnings` is non-empty | Show the warnings, continue |

#### Scenario: Nothing staged
- **WHEN** no code file and no item file changed, so `commit_prepare` returns `errors` with `no files staged for commit`
- **THEN** the skill shows that error and stops
- **AND** it does not dispatch `sdlc:commit-orchestrator`

#### Scenario: Only item files changed
- **WHEN** `errors` is empty and only item files changed
- **THEN** the skill goes to the commit plan with the item commit only

### Requirement: Commit plan approval gate
The skill SHALL show the full commit plan and SHALL NOT call `commit_apply` before the user answers `yes` to `Commit as shown?` via AskUserQuestion, unless `--auto` was passed.

| Plan block | Source |
|---|---|
| Message | `MESSAGE` |
| Staged | `staged.diffStat` and `staged.files` |
| Also staged by commit_apply | `unstaged.files` not under `.sdlc-v2/` (omitted when empty) |
| Left out (.sdlc-v2/) | `unstaged.files` under `.sdlc-v2/` (omitted when empty) |
| Not committed (untracked) | `untracked.files` (omitted when empty) |
| Trailer | `OpenSpec-Change` value, when added |

| Answer | Skill action |
|---|---|
| `yes` | Go to the subject-pattern gate |
| `edit` | Ask what to change, revise `MESSAGE`, re-check the subject pattern, show the plan again |
| `cancel` | Abort with no change |

- The plan says that `MESSAGE` describes the staged diff only.
- With `--auto`, the plan is still shown and the answer is taken as `yes`.

#### Scenario: User cancels
- **WHEN** the user answers `cancel`
- **THEN** the skill calls neither `links_validate` nor `commit_apply`

#### Scenario: Auto mode
- **WHEN** the skill runs with `--auto`
- **THEN** it shows the commit plan
- **AND** it asks no approval question

#### Scenario: Item files in the plan
- **WHEN** `itemPaths` is not empty
- **THEN** the plan has a block `Items` with the item files and the item commit message
- **AND** the block `Left out (.sdlc-v2/)` names no item file

### Requirement: Commit call and failure handling
The skill SHALL call `commit_apply({ message: MESSAGE, skipConfigCheck: false, sessionID: "" })` once both gates pass, and SHALL show any tool error and stop.

- When a pre-commit hook rejected the commit, the skill says `The commit hook rejected this commit. Fix the hook issue and re-run /commit.`
- There is no stash to restore after a failure.

#### Scenario: Hook rejects the commit
- **WHEN** `commit_apply` fails because a pre-commit hook rejected the commit
- **THEN** the skill says `The commit hook rejected this commit. Fix the hook issue and re-run /commit.`
- **AND** it stops

#### Scenario: Item files changed
- **WHEN** item files changed
- **THEN** the call has `itemsMessage`, and `itemsOnly: true` when no code changed

#### Scenario: Item commit fails after the code commit
- **WHEN** the code commit works and the item commit fails
- **THEN** the skill prints the warning and its recovery
- **AND** it does not report a failure of the code commit

### Requirement: Commit contents
The skill SHALL commit every tracked change outside `.sdlc-v2/` together with what is already staged. It SHALL commit new, changed and deleted item files under `.sdlc-v2/items/` in a second commit. It SHALL NOT stage any other untracked file, stash, or amend.

- At least one file must be staged, or at least one item file must be changed, before the run.
- Staging a subset does not narrow the commit: unstaged tracked edits outside `.sdlc-v2/` are committed too.

#### Scenario: Partial staging
- **WHEN** `a.ts` is staged and the tracked `b.ts` has unstaged edits
- **THEN** the commit holds both `a.ts` and `b.ts`
- **AND** the plan lists `b.ts` under `Also staged by commit_apply`

### Requirement: Result reporting
The skill SHALL treat a `sha` or `itemsSha` other than `(none)` as success, show its first 7 characters, subject and `summary` verbatim, and SHALL NOT report any path in `skippedUntrackedPaths` or `skippedTrackedPaths` as committed.

- The skill does not recompute a file count or diff stat.
- Blocks `Not committed (untracked)` and `Not committed (.sdlc-v2/)` are shown only when the matching list is not `(none)`.
- When a skipped list is non-empty, the skill follows the `**Next:**` line verbatim.
- Without a `**Next:**` line, the skill tells the user to `git add` the listed paths and run `/commit` again, and says this makes a second commit.

#### Scenario: Untracked file left out
- **WHEN** `commit_apply` returns `skippedUntrackedPaths` holding `src/auth/notes.md`
- **THEN** the skill lists `src/auth/notes.md` under `Not committed (untracked)`
- **AND** it follows the returned `**Next:**` instruction

### Requirement: Learning capture
When the detected commit style is non-conventional or unusual, the skill SHALL call `learnings_log` with `action: "append"` before it shows the commit plan, so the item commit of the same run holds the entry. After the commit, the skill SHALL only print a lesson and SHALL write no file.

- Entry format: `## YYYY-MM-DD — commit: <brief summary>` followed by what was learned.

#### Scenario: Ticket-prefix style
- **WHEN** `recentCommits` use a non-conventional style such as `PROJ-123: ...`
- **THEN** the skill calls `learnings_log` with `action: "append"` and an entry that starts with `## ` and contains `— commit:`
- **AND** the commit plan lists the item file of the entry
