# tool-commit-apply Specification

## Purpose
`commit_apply` creates one git commit with a given message from the tracked working-tree changes plus anything already staged, and returns the new SHA. The `commit` skill calls it after user approval. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input fields
The tool SHALL accept the fields below and those of "Item commit inputs". It SHALL NOT read `sessionID`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `message` | string | unless `itemsOnly` is true | plain text, e.g. `feat(auth): add PKCE flow` | Full message of the code commit. |
| `skipConfigCheck` | bool | no | boolean, e.g. `false` | Skip the config-version check. |
| `sessionID` | string | no | plain text, e.g. `""` | Reserved. Not read. |

#### Scenario: itemsOnly with a code message
- **WHEN** the call has `itemsOnly: true` and `message` `fix: x`
- **THEN** the tool returns a `DomainError`
- **AND** no commit is made

#### Scenario: sessionID is ignored
- **WHEN** the caller passes any `sessionID` value
- **THEN** the result is the same as with `sessionID: ""`

#### Scenario: Message of the code commit
- **WHEN** `message` has text
- **THEN** the tool passes the full text to `git commit -m`

### Requirement: Ordered commit sequence
The tool SHALL run its steps in the order below and SHALL stop at the first failing step.

The order of checks and git calls in one `commit_apply` run:

```mermaid
sequenceDiagram
    participant Caller
    participant T as commit_apply
    participant git
    Caller->>T: message, itemsMessage, itemsOnly, skipConfigCheck, push
    T->>T: check the inputs
    T->>T: config-version check, unless skipConfigCheck
    T->>git: git diff --name-only -z
    T->>git: git status --porcelain -z
    T->>git: git status --porcelain -z, item directory only
    T->>git: unstage the staged item paths
    opt itemsOnly is false
        T->>git: git --literal-pathspecs add -- PATHS, only when PATHS is non-empty
        T->>git: git diff --cached --name-only
        T->>git: git commit -m MESSAGE
        T->>git: git rev-parse HEAD
    end
    opt an item file changed
        T->>git: stage and commit the item paths only, with the item message
    end
    opt push is true and a commit was made
        T->>git: one push
    end
    T-->>Caller: sha, itemsSha, itemPaths, summary, skipped paths, warnings, next
```

- The input checks, the config check and the scope queries run before the index is touched. A failure in one of them leaves the repository unchanged.
- When the code commit fails, the tool stages the item paths again that were staged before the call. No item commit follows.

#### Scenario: Scope query fails
- **WHEN** `git diff --name-only -z` fails in the active worktree root
- **THEN** the tool returns an `InfraError` whose message contains `git diff --name-only`
- **AND** the error carries a non-empty Suggestion

### Requirement: Empty message rejected
The tool SHALL return a `DataError` with message `commit message must not be empty` when `message` is empty after trimming whitespace and `itemsOnly` is not `true`. The Suggestion SHALL also name `itemsOnly: true`.

#### Scenario: Empty message
- **WHEN** `message` is `""` and `itemsOnly` is absent
- **THEN** the tool returns a `DataError` containing `empty`
- **AND** `git status --porcelain` output is the same before and after the call

### Requirement: Config-version check
The tool SHALL run the config-version check unless `skipConfigCheck` is `true`, and SHALL return a `DataError` when it fails.

- The check fails when `.sdlc-v2/config.json` exists in the main worktree root without `config.toml`.
- Error message: `config check failed: <reason>`.
- Suggestion: run `/setup` to write the config, then retry; pass `skipConfigCheck` only when the mismatch is known and intentional.

#### Scenario: Stale config
- **WHEN** `.sdlc-v2/config.json` exists without `config.toml`
- **AND** `skipConfigCheck` is `false`
- **THEN** the tool returns a `DataError` whose message starts with `config check failed:`
- **AND** no git command that changes the index runs

### Requirement: Staging scope
The code commit SHALL stage only tracked files whose working-tree state differs from the index (modified or deleted), excluding everything under `.sdlc-v2/`. It SHALL NOT stage or delete untracked files.

| Path kind | Staged by the tool | Reported in |
|---|---|---|
| Tracked, modified or deleted, outside `.sdlc-v2/` | Yes | — |
| Tracked, changed, no item file, under `.sdlc-v2/` (or `.sdlc-v2` itself) | No | `skippedTrackedPaths` |
| Untracked (`??` in `git status --porcelain -z`) | No | `skippedUntrackedPaths` |
| Already staged, with no later working-tree edit | Not re-added; committed as staged | — |

- Paths come from `git diff --name-only -z`, so names with spaces, quotes or non-ASCII bytes stay intact.
- Untracked paths come from `git status --porcelain -z`, so `skippedUntrackedPaths`, `summary` and `next` hold raw names, never git's C-quoted form.

#### Scenario: Untracked runtime file left alone
- **WHEN** `initial.txt` is modified and `.sdlc-v2/runs/x.json` is untracked
- **THEN** the commit holds only `initial.txt`
- **AND** `.sdlc-v2/runs/x.json` still exists and is still untracked
- **AND** `skippedUntrackedPaths` has one entry starting with `.sdlc-v2/`

#### Scenario: Tracked deletion committed
- **WHEN** the tracked file `initial.txt` is deleted from the working tree
- **THEN** the commit records status `D` for `initial.txt`
- **AND** `initial.txt` is no longer tracked

#### Scenario: Tracked .sdlc-v2 change not staged
- **WHEN** the tracked `.sdlc-v2/config.toml` and `initial.txt` are both modified
- **THEN** the commit holds only `initial.txt`
- **AND** `.sdlc-v2/config.toml` stays a pending modification
- **AND** `skippedTrackedPaths` is `[".sdlc-v2/config.toml"]`

#### Scenario: Staged rename plus unstaged edit
- **WHEN** `initial.txt` is renamed to `renamed.txt` with `git mv`
- **AND** the tracked `keep.txt` is edited but not staged
- **THEN** without rename detection, the commit records status `D` for `initial.txt`, `M` for `keep.txt` and `A` for `renamed.txt`

#### Scenario: Item file left out of the code commit
- **WHEN** an item file under `.sdlc-v2/items/` is new or changed
- **THEN** the code commit does not hold it
- **AND** `itemPaths` names it, and no skipped list names it

#### Scenario: Wholly untracked directory
- **WHEN** a directory holds only untracked files
- **THEN** `skippedUntrackedPaths` has one entry for it, with a trailing `/`

### Requirement: Literal pathspecs
The tool SHALL stage paths with `git --literal-pathspecs add -- <paths>`, so each path matches only the file with that exact name. It SHALL skip `git add` when the path list is empty.

#### Scenario: File name with glob characters
- **WHEN** the tracked file `[x] notes é.txt` is modified
- **AND** an untracked file `x notes é.txt` exists
- **THEN** the commit holds only `[x] notes é.txt`
- **AND** `skippedUntrackedPaths` is `["x notes é.txt"]`

#### Scenario: Untracked non-ASCII name
- **WHEN** `initial.txt` is modified and the untracked file `été notes.txt` exists
- **THEN** `skippedUntrackedPaths` is `["été notes.txt"]`
- **AND** `next` names `été notes.txt` as written on disk

### Requirement: Nothing to commit
The tool SHALL return a `DataError` and SHALL NOT create a commit when the index holds no staged change after staging and no item file changed.

- Message: `nothing to commit: pathspec <paths> produced no staged changes and nothing was staged before; untracked paths left out: <paths>; tracked paths under .sdlc-v2/ left out: <paths>`.
- Suggestion: `git add` the wanted untracked or `.sdlc-v2/` paths and call again, or change files and call `commit_prepare` again first.

#### Scenario: Message with item changes only
- **WHEN** the only change is one new item file and the call has a `message`
- **THEN** the tool makes one item commit and `sha` is `(none)`

#### Scenario: Clean working tree
- **WHEN** the working tree has no changes
- **THEN** the tool returns an error containing `nothing to commit`

#### Scenario: Only an untracked file
- **WHEN** the only change is the untracked file `stray.txt`
- **THEN** the tool returns a `DataError` containing `nothing to commit`, `pathspec (none)` and `stray.txt`
- **AND** the Suggestion is non-empty
- **AND** `HEAD` does not move and `stray.txt` stays untracked

#### Scenario: Only a tracked .sdlc-v2 change
- **WHEN** the only change is to the tracked `.sdlc-v2/config.toml`
- **THEN** the error contains `tracked paths under .sdlc-v2/ left out` and `.sdlc-v2/config.toml`
- **AND** `HEAD` does not move

#### Scenario: Paths in the message
- **WHEN** the message names left-out paths
- **THEN** each `<paths>` is an inline path list (see Inline path lists)

#### Scenario: Items only with no item change
- **WHEN** `itemsOnly` is `true` and no item file changed
- **THEN** the call succeeds with no commit, and both commit ids are `(none)`

### Requirement: Git failure errors
The tool SHALL report each failing git step as an `InfraError` that names the git command and carries a Suggestion.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Main worktree root cannot be resolved | `InfraError` | `resolve main root: <err>` / run from inside a git repository or worktree |
| Active worktree root cannot be resolved | `InfraError` | `resolve active root: <err>` / change into the repository |
| `git diff --name-only -z` fails | `InfraError` | `git diff --name-only: <err>` / index may be locked or corrupt |
| `git status --porcelain -z` fails | `InfraError` | `git status: <err>` / index may be locked or corrupt |
| `git add` fails | `InfraError` | `git add: <err>` / merge conflict, lock file or permission problem |
| `git diff --cached --name-only` fails | `InfraError` | `git diff --cached: <err>` / index may be locked or corrupt |
| `git commit` fails | `InfraError` | `git commit: <err>` / failing commit hook or missing `user.name`/`user.email`; retry with the same message |
| `git rev-parse HEAD` fails | `InfraError` | `git rev-parse HEAD: <err>` / commit may have landed; run `git log -1` before retrying |

#### Scenario: git status fails after git diff succeeds
- **WHEN** `git status` rejects the repository config but `git diff --name-only` does not
- **THEN** the tool returns an `InfraError` whose message contains `git status`
- **AND** the Suggestion is non-empty

### Requirement: Result fields
The tool SHALL return the fields below after a successful call. Both skipped lists SHALL be arrays, never `null`.

| Field | Meaning |
|---|---|
| `sha` | Full SHA of the code commit (`git rev-parse HEAD`), or `(none)` |
| `summary` | Plain-language outcome (see Summary text) |
| `skippedUntrackedPaths` | Untracked paths not staged or committed |
| `skippedTrackedPaths` | Tracked `.sdlc-v2/` paths not staged or committed |
| `next` | The follow-up step (see Next text) |

#### Scenario: Staged new file committed
- **WHEN** the new file `new.txt` is staged and `message` is `feat: add new file`
- **THEN** `sha` equals `git rev-parse HEAD`
- **AND** `skippedUntrackedPaths` is an empty array
- **AND** the working tree is clean

### Requirement: Summary text
The tool SHALL build `summary` from the parts below, in order, and SHALL NOT put a follow-up instruction in it.

| Part | When | Text |
|---|---|---|
| 1 | A code commit was made | `Committed <first 7 chars of sha> with <N> file(s).` |
| 2a | No untracked path skipped | ` No untracked paths were left out.` |
| 2b | Untracked paths skipped | ` <n> untracked path(s) were NOT committed and are still untracked: <paths>.` |
| 3 | Tracked `.sdlc-v2/` paths skipped | ` <n> tracked path(s) under .sdlc-v2/ were NOT committed and are still modified in the working tree: <paths>.` |

#### Scenario: Item commit in the summary
- **WHEN** the call makes a code commit and an item commit with 1 file
- **THEN** `summary` ends with `Committed 1 item file(s) in a separate commit <first 7 chars of itemsSha>.`

#### Scenario: Untracked file skipped
- **WHEN** `initial.txt` is modified and `stray.txt` is untracked
- **THEN** `skippedUntrackedPaths` is `["stray.txt"]`
- **AND** `summary` contains `stray.txt` and `NOT committed`
- **AND** `summary` does not contain `git add`

#### Scenario: Count in the first part
- **WHEN** a code commit was made
- **THEN** `<N>` in part 1 is the staged file count

#### Scenario: Last part for the item commit
- **WHEN** an item commit was made
- **THEN** the last part of `summary` is ` Committed <content> in a separate commit <first 7 chars of itemsSha>.`
- **AND** `<content>` is `<n> item file(s)`, `<n> item file(s) and .sdlc-v2/.gitignore`, or `.sdlc-v2/.gitignore`

### Requirement: Next text
The tool SHALL set `next` to a fixed confirmation when nothing was skipped, and otherwise to a `git add` plus retry instruction for each skipped list.

| Case | `next` |
|---|---|
| Both lists empty | `Commit created and nothing was left out. Report the sha above as the committed change.` |
| Untracked skipped | `These untracked paths were left out and are still untracked: <paths>. Run git add on the ones that belong in this change, then call commit_apply again. Do not report them as committed.` |
| Tracked `.sdlc-v2/` skipped | `These tracked paths under .sdlc-v2/ were left out and are still uncommitted: <paths>. Run git add on the ones that belong in this change, then call commit_apply again. Do not report them as committed.` |

- When both lists are non-empty, the two instructions are joined with one space, untracked first.

#### Scenario: Nothing left out
- **WHEN** only `initial.txt` is modified
- **THEN** `next` is `Commit created and nothing was left out. Report the sha above as the committed change.`

#### Scenario: Untracked path left out
- **WHEN** `initial.txt` is modified and `stray.txt` is untracked
- **THEN** `next` contains `stray.txt`, `git add`, `call commit_apply again` and `Do not report them as committed`
- **AND** `next` does not contain `nothing was left out`

#### Scenario: No item file changed
- **WHEN** `itemsOnly` is `true` and no item file changed
- **THEN** `next` is `No item file changed. Continue.`

### Requirement: Inline path lists
The tool SHALL name at most 10 paths inline in `summary`, `next` and error messages. The full lists SHALL stay in `skippedUntrackedPaths` and `skippedTrackedPaths`.

| Paths | Inline text |
|---|---|
| 0 | `(none)` |
| 1–10 | Paths joined with `, ` |
| More than 10 | First 10 joined with `, `, then `, and <rest> more` |

#### Scenario: Fifteen paths
- **WHEN** a list holds 15 paths `a0`…`a14`
- **THEN** the inline text is `a0, a1, a2, a3, a4, a5, a6, a7, a8, a9, and 5 more`

### Requirement: Tool annotations
The tool SHALL declare the annotations below.

| Annotation | Value |
|---|---|
| Title | `Create a git commit` |
| ReadOnly | `false` |
| Destructive | `true` |
| Idempotent | `false` |
| OpenWorld | `false` |

#### Scenario: Listing tools
- **WHEN** an MCP client lists tools
- **THEN** `commit_apply` is marked destructive, not idempotent and not open-world

### Requirement: Optional best-effort push
With `push: true`, the tool SHALL push the branch to `origin` after the commit. A push failure SHALL NOT fail the call: `hash` stays set, `pushed` is false, and `warnings` names the cause.

#### Scenario: Push omitted
- **WHEN** `push` is omitted
- **THEN** no push runs and `pushed` is false

#### Scenario: Push works
- **WHEN** the push works
- **THEN** `pushed` is true and `warnings` is absent

#### Scenario: Default branch
- **WHEN** the current branch is the default branch
- **THEN** `pushed` is false and `warnings` has `push skipped: <branch> is the default branch`

#### Scenario: No origin remote
- **WHEN** the repository has no `origin` remote
- **THEN** `pushed` is false and `warnings` has `push skipped: no remote origin`

#### Scenario: Branch or remote cannot be read
- **WHEN** the current branch or the remote cannot be read
- **THEN** `pushed` is false
- **AND** `warnings` has `push skipped: cannot read the current branch: <error>` or `push skipped: cannot read remote origin: <error>`

#### Scenario: Auth failure
- **WHEN** the push fails with `Authentication failed`
- **THEN** the call succeeds with the commit hash
- **AND** `pushed` is false and `warnings` has `push failed (auth): <stderr>. The commit is kept and is not on the remote.`

### Requirement: Push after a failed default-branch lookup
When the default-branch lookup fails, the push SHALL still run, and any warning SHALL start with `default-branch check skipped: <error>.`

#### Scenario: Lookup fails and the push works
- **WHEN** the default-branch lookup fails and the push works
- **THEN** `pushed` is true
- **AND** `warnings` starts with `default-branch check skipped: <error>.` and ends with `The branch was pushed.`

### Requirement: Item commit
After the code commit, the tool SHALL commit every new, changed and deleted item file under `.sdlc-v2/items/` in a second commit. That commit SHALL hold the exact item paths, the file `.sdlc-v2/.gitignore` when its change is only the ignore rules that the plugin added, and nothing else.

```mermaid
flowchart LR
  A["commit_apply"] --> R["Add missing ignore rules"]:::new
  R --> B{"Code change?"}
  B -->|yes| C["Code commit"]
  B -->|no| D{"Item or rule change?"}
  C --> D
  D -->|yes| E["Item commit"]
  D -->|no| F["Result"]
  E --> F
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

- With `itemsOnly: true`, staged and changed code files stay as they are.
- A file that no reader accepts is not committed, and `warnings` names it.
- The ignore rules change before the first commit, so git finds item files that an old rule ignored.

#### Scenario: Code and one new item
- **WHEN** `a.go` is changed and one new item file exists, and the call has a `message`
- **THEN** the first commit holds only `a.go`
- **AND** the second commit holds only the item file

#### Scenario: Staged item file
- **WHEN** an item file is staged before the call
- **THEN** it is in the item commit and not in the code commit

#### Scenario: Hook stops the item commit
- **WHEN** the code commit works and a commit hook rejects the item commit
- **THEN** the call succeeds with the `sha` of the code commit
- **AND** `warnings` names the cause
- **AND** the next call commits the item files

#### Scenario: Deleted item
- **WHEN** a tracked item file was deleted and the call has `itemsOnly: true`
- **THEN** the item commit records status `D` for that file

#### Scenario: Result for each state
- **WHEN** `commit_apply` runs in a state of this table
- **THEN** the result is the one of the second column

| State | Result |
|---|---|
| Code and item changes | Two commits, the code first. One push after both |
| Code change only | One commit. `itemsSha` is `(none)` |
| Item changes only, `itemsOnly: true` | One item commit. `sha` is `(none)` |
| No item change, `itemsOnly: true` | No commit, no push, no error. Both ids are `(none)` |
| Code commit fails | The error of the code commit. No item commit |
| Item commit fails | The call succeeds, the code commit stays, and `warnings` names the cause and `itemsOnly: true` |
| Item commit made, but git cannot give its id | The call succeeds, `itemsSha` is `(none)`, and `warnings` says that the item commit may already have landed and names `git log -1` and `itemsOnly: true` |
| The sdlc block has no rule for the item directory | The rule is added. The item commit holds `.sdlc-v2/.gitignore` and the new item files |
| Only the ignore rules changed | One item commit with `.sdlc-v2/.gitignore`. The default message is `chore(sdlc): update the ignore rules` |
| `.sdlc-v2/.gitignore` also holds an edit of the user | The item commit leaves it out, and `skippedTrackedPaths` names it |
| `.sdlc-v2/.gitignore` is staged before the call | It is in the code commit |
| The ignore rules cannot be updated | `warnings` names the cause. Both commits continue |
| No commit holds `.sdlc-v2/.gitignore` | The item commit leaves it out, and `skippedUntrackedPaths` names it |
| Another rule ignores the item directory | `warnings` names the file, the line and the rule to remove, or `/sdlc:setup` when `.sdlc-v2/.gitignore` has no sdlc block |
| Git cannot answer the ignore check | One warning with the cause. Both commits continue |
| Git cannot list the item files | `InfraError`, nothing is committed |
| The list of the item files is over the output limit | `InfraError` that says to remove each file that is not an item file from `.sdlc-v2/items`, nothing is committed |

#### Scenario: Item message with no item change
- **WHEN** `itemsMessage` has text, no item file changed and no ignore rule was added
- **THEN** `warnings` has `itemsMessage was not used: no item file changed.`

### Requirement: Item commit inputs
The tool SHALL accept the two input fields below for the item commit and SHALL check them before any git call.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `itemsMessage` | string | no | plain text, at most 2000 characters | Message of the item commit. Absent or blank: `chore(sdlc): update items`, or `chore(sdlc): update the ignore rules` when the commit holds only `.sdlc-v2/.gitignore` |
| `itemsOnly` | bool | no | boolean, default `false` | Commits item files only. `message` must then be absent or blank |

#### Scenario: Refused inputs
- **WHEN** the call matches a condition of this table
- **THEN** the tool returns the error of the row
- **AND** nothing changes

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `itemsOnly: true` with a `message` that has text | `DomainError` | send `message` for a code commit, or `itemsOnly: true` for item files only |
| `itemsMessage` over 2000 characters | `DomainError` | `itemsMessage has <n> characters, the limit is 2000.` |

### Requirement: Item commit result fields
The tool SHALL also return the fields below after a successful call. Both lists SHALL be arrays, never `null`.

| Field | Meaning |
|---|---|
| `itemsSha` | Full SHA of the item commit, or `(none)` |
| `itemPaths` | Paths that the item commit adds, changes or deletes: item files, and `.sdlc-v2/.gitignore` when the plugin added a rule |
| `warnings` | Causes of a failed or left-out item commit, an item commit with an id that git cannot give, files that no reader accepts, and a failed update of the ignore rules |

#### Scenario: Call with no item change
- **WHEN** a code commit is made, no item file changed and no ignore rule was added
- **THEN** `itemsSha` is `(none)` and `itemPaths` is `[]`
