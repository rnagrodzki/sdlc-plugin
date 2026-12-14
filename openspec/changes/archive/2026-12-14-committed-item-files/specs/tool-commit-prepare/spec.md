## MODIFIED Requirements

### Requirement: Staged context
The tool SHALL describe the staged changes in `staged` and SHALL add `no files staged for commit` to `errors` when nothing is staged and no item file changed.

| Field | Meaning |
|---|---|
| `staged.files` | Paths from `git diff --name-only -z --cached`, as raw names (never C-quoted) |
| `staged.diff` | Output of `git -c core.quotePath=false diff --cached` (non-ASCII names raw in the file headers), truncated when over budget |
| `staged.diffStat` | Output of `git diff --cached --stat` |
| `staged.diffTruncated` | `true` when the full staged diff is over 8000 bytes |
| `staged.truncatedFiles` | Entries of `staged.files` whose diff was left out of `staged.diff`, as raw names (never C-quoted), in `staged.files` order |

#### Scenario: Nothing staged
- **WHEN** the index has no staged changes and no item file changed
- **THEN** `errors` holds `no files staged for commit`
- **AND** `next` is `Fix the errors above, then call commit_prepare again.`

#### Scenario: Item changes only
- **WHEN** the only change is one new item file
- **THEN** `errors` is empty and `itemPaths` holds the path of that file
- **AND** `next` names `commit_apply` with `itemsOnly: true`

#### Scenario: One file staged
- **WHEN** `hello.txt` is staged
- **THEN** `staged.files` is `["hello.txt"]` and `staged.fileCount` is `1`

#### Scenario: Staged item file
- **WHEN** an item file under `.sdlc-v2/items/` is staged
- **THEN** no field of `staged` names it or holds its diff

#### Scenario: Count of staged files
- **WHEN** files are staged
- **THEN** `staged.fileCount` is the length of `staged.files`

### Requirement: Output shape and next step
The tool SHALL always return every top-level output field, with list fields as arrays (never `null`), and SHALL set `next` from the `errors` list.

| Field | Meaning |
|---|---|
| `errors` | Blocking problems; the caller must stop when non-empty |
| `warnings` | Non-blocking problems (see Soft-fail data gathering) |
| `currentBranch`, `defaultBranch`, `onDefaultBranch` | Branch information |
| `flags`, `migration`, `branchGuard` | Fixed legacy fields |
| `commitConfig` | `commit` config section or `null` |
| `staged`, `unstaged`, `untracked` | File context |
| `recentCommits`, `lastCommitMessage` | Style context |
| `wipSquash` | WIP commit detection |
| `next` | Next step text |
| `manifestPath` | Path to the JSON manifest, or empty |

| `errors` | `next` |
|---|---|
| Empty | `Call commit_apply with the prepared payload.` |
| Non-empty | `Fix the errors above, then call commit_prepare again.` |

#### Scenario: Staged change and valid state
- **WHEN** one file is staged and `skipConfigCheck` is `true`
- **THEN** the output holds all top-level fields listed above
- **AND** `next` is `Call commit_apply with the prepared payload.`

#### Scenario: Item paths in the output
- **WHEN** item files under `.sdlc-v2/items/` are new, changed or deleted
- **THEN** `itemPaths` lists them for the separate item commit
- **AND** with no staged and no unstaged code change, `next` names `commit_apply` with `itemsOnly: true`
