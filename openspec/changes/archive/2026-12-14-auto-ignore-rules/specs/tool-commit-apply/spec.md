## MODIFIED Requirements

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
