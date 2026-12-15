# Flags and limits

Read this page when you want to know each flag of `/sdlc:commit`, which files
go into the commit, or what the skill never does. The short overview is
[/sdlc:commit](../commit.md).

## Example

```text
/sdlc:commit --type fix --scope auth --auto
```

The message generator gets `fix` as the type hint and `auth` as the scope
hint. The skill shows the commit plan and commits with no question.

## Flags

| Flag | What it does |
|---|---|
| `--type <type>` | Gives a hint for the commit type to the message generator. |
| `--scope <scope>` | Gives a hint for the commit scope to the message generator. |
| `--auto` | Skips the `yes`, `edit` or `cancel` question. The skill still shows the commit plan. |
| `--force-default-branch` | Deprecated. It has no effect. |
| `--push` | Push the branch after the commit, best effort. The push skips the default branch and a repository with no `origin` remote. A failed push gives a warning, and the commit stays. Off by default. |
| `--no-instructions` | Do not run the follow-up instructions of the skill. Ship passes this flag, because ship runs the lists itself. Off by default. |

- No tool checks a hint. The skill drops a hint, and tells you, when
  `commit.allowedTypes` (for `--type`) or `commit.allowedScopes` (for
  `--scope`) is set and does not contain the value. The commit rules win over
  the flags. See [Message rules](./message-rules.md#commit-rules-in-the-project-config).
- `--no-stash` and `--amend` are legacy flags. The skill ignores them: it
  never stashes and never amends.
- `--push` and `--no-instructions` do not depend on each other or on
  `--auto`. `--push` with `--force-default-branch` still skips the push on the
  default branch, with a warning.

## What goes into the commit

| Files | In the commit? |
|---|---|
| The files that you staged | Yes. At least one file must be staged, or one item file must have a change. If not, the run stops with `no files staged for commit`. |
| Tracked files with changes that you did not stage (modified or deleted) | Yes. The plan lists them under `Also staged by commit_apply:`. |
| Item files under `.sdlc-v2/items/` (new, changed or deleted) | Yes, in a second commit with its own message. The plan lists them under `Items:`. An item file that you staged goes into the item commit, not into the code commit. |
| Other tracked files under `.sdlc-v2/` that you did not stage | No. The plan lists them under `Left out (.sdlc-v2/):`. |
| Untracked files | No. The plan lists them under `Not committed (untracked):`. Run `git add` on a new file first. |

Staging does not narrow the commit. The message describes the staged diff
only. When the other tracked files change what the commit means, answer
`edit` and correct the message.

The skill makes at most two commits. The code commit comes first. The item
commit comes second and holds the item files, by exact path. It also holds
`.sdlc-v2/.gitignore` when the plugin added a missing rule to that file. The
item commit never holds another change of yours. When only these files changed,
the skill makes the item commit alone.

### Item files that the commit skips

The item commit skips a file that the item store cannot read. The result names
each skipped file in `warnings`, with the same text that the deferred list
shows. The file stays in your working tree. The text of a warning starts with
`items: <file name>:`.

| File in `.sdlc-v2/items/` | In the item commit? | Warning |
|---|---|---|
| A good file (new or changed) | Yes | none |
| A deleted file | Yes. The commit holds the delete. | none |
| A file with a name that is not `<YYYYMMDDThhmmssZ>-<6 hex characters>.md` | No | `the file name is not <YYYYMMDDThhmmssZ>-<6 hex characters>.md` |
| A symlink | No | `the path is a symlink, not a regular file` |
| A directory | No | `the path is a directory, not a regular file` |
| Another file type | No | `the path is not a regular file` |
| A file larger than 65536 bytes | No | `the file is larger than the limit of 65536 bytes` |
| A file with no header between two `---` lines | No | `the file has no header between two --- lines` |
| A file with a header that is not valid, or an unknown kind | No | `the header is not valid: <cause>`, or `unknown kind "<kind>"` |
| A file with an open merge conflict | No | `the file has an open merge conflict` |
| A missing folder | no item change | none |

### Ignore rules

The plugin keeps its block in `.sdlc-v2/.gitignore` on the rules of the
installed version. It adds each missing rule at every session start and before
each commit. It removes no line, and you do not run `/sdlc:setup` for it.

| State | Result |
|---|---|
| The plugin added a missing rule | The item commit holds the file. |
| You edited the file too | The commit leaves the file out. The result names it. Commit it yourself. |
| The file has no sdlc block | The plugin does not change it. Run `/sdlc:setup` to add the block. |
| No commit holds the file | The commit leaves the file out. Add it with `git add`. |
| The plugin cannot update the file | The commit works. A warning names the cause. |
| Another rule ignores `.sdlc-v2/items/`, for example `.sdlc-v2/` in the `.gitignore` of the project | The commit works. A warning names the file, the line and the rule to remove. |

### Limit of the item message

| Input | Limit | Over the limit |
|---|---|---|
| The message of the item commit | 2000 characters, not bytes | The tool refuses the call with an error. It makes no commit and does not cut the message. |

## The commit plan

The skill shows this plan before it asks `Commit as shown?`. The layout comes
from the `SKILL.md` of the skill, and the values are sample values:

```text
Commit
────────────────────────────────────────────
Code:       feat(auth): add OAuth2 PKCE flow

            Replaces the implicit flow with PKCE to comply with
            the new OAuth 2.1 requirements.

Staged:     3 files changed, +142, -12
  src/auth/pkce.ts
  src/auth/index.ts
  tests/auth/pkce.test.ts

Also staged by commit_apply:
  src/auth/session.ts

Items:      1 file     chore(sdlc): add 1 deferred item
  .sdlc-v2/items/20261213T101500Z-3f9a1c.md (new)

Left out (.sdlc-v2/):
  .sdlc-v2/config.toml

Not committed (untracked):
  src/auth/notes.md

Trailer:    OpenSpec-Change: add-oauth2-pkce

Note:       the message describes the staged diff only; the "also staged"
            files are committed with it. No stash-isolation in this port.
────────────────────────────────────────────
```

The skill leaves out the `Also staged`, `Items`, `Left out` and `Not committed`
blocks when they are empty. When only item files changed, the plan has the
`Items:` block and no `Code:` block. The `Trailer:` line shows only when the
[OpenSpec trailer](./message-rules.md#openspec-trailer) applies.

Your answers:

- **yes**: the skill runs the [two gates](./message-rules.md#gates-before-the-commit), then makes the commits. One answer covers both commits.
- **edit**: you say what to change. The skill changes the message and shows the plan again.
- **cancel**: the skill stops and changes nothing.

## After the commit

The skill shows the first 7 characters of the SHA of each commit, the subject
and the result summary of `commit_apply`. It lists the item files of the item
commit. It names each path that it did not commit: the untracked paths and the
tracked paths under `.sdlc-v2/` that are not item files.

A named path is still uncommitted. Run `git add <paths>` and `/sdlc:commit`
again. This makes a second commit, because the first commit is done.

| Part of the run | Before | After |
|---|---|---|
| After `yes` | `commit_apply`, then verify | `commit_apply` (it pushes with `--push`), then the push warnings, then verify, then the instruction list, then the summary line |

With `--push`, the skill prints each push warning after the result. See
[Warnings and notices](#warnings-and-notices).

Then the skill runs the commit list of the
[follow-up instructions](../../instructions.md), one instruction at a time,
and prints one line:

```text
Instructions (commit): 2 total, 1 done, 1 failed, 0 not run.
- `commit #1 (team) failed: <cause>`
```

| Exit | The list runs | What you see |
|---|---|---|
| `--no-instructions`, or the list is empty | no | no instructions line |
| a config error in `[instructions]` | no | the error and its fix. The skill stops before `commit_prepare`, and nothing is committed. |
| `cancel`, or an error before the commit result | no | the error, or nothing for `cancel` |
| the commit landed | yes | the instructions line |
| the run stops in the middle of the list | partly | `Run the remaining instructions by hand. A new run of the skill runs the whole list again unless you pass --no-instructions.` |

## Warnings and notices

- **Default branch.** When you are on the default branch, the skill warns you
  before the question. Nothing blocks the commit: the question is the only
  gate, and `--auto` skips the question.
- **WIP commits.** The skill reports the commits of your branch with a subject
  that starts with `wip(` or `wip:`. It does not squash them. They stay as
  separate commits, and the new commit is one more commit. Squash them
  yourself first when you want one commit for the change.
- **Plan mode.** The skill stops in plan mode, because it writes to git. Exit
  plan mode, then run `/sdlc:commit` again.
- **Push.** Only with `--push`. A push warning never fails the commit: the
  commit stays. The warnings are:
  - `push skipped: <branch> is the default branch`
  - `push skipped: no remote origin`
  - `push skipped: cannot read the current branch: <error>`
  - `push skipped: cannot read remote origin: <error>`
  - `push failed (<kind>): <git error>. The commit is kept and is not on the
    remote.` The kind is `auth`, `network`, `rejected`, `no-remote` or `other`.

  When the default-branch lookup fails, the push still runs. The warning then
  starts with `default-branch check skipped: <error>.`

  A commit without `--push` does not push.

## Errors

| Cause | What the skill does |
|---|---|
| The `[instructions]` config has an error | Shows the error and its fix, and stops before `commit_prepare` runs. Correct the config file, then run the skill again. |
| No file is staged | Shows `no files staged for commit` and stops. Stage a file, then run the skill again. |
| `commit_prepare` fails, or it reports a config-check error | Shows the error and stops. |
| The manifest file for the message generator was not written | Shows the `manifestPath:` warning and stops. |
| The subject does not match `commit.subjectPattern` | Does not commit. See [Subject pattern gate](./message-rules.md#subject-pattern-gate). |
| A link in the message body fails the check | Shows the list of violations and stops. It does not try again. Correct the links. See [Link gate](./message-rules.md#link-gate). |
| A pre-commit hook rejects the code commit | Tells you to correct the hook problem and to run the skill again. No stash exists, so nothing needs a restore. |
| A commit hook rejects the item commit, or the item commit fails for another cause | The code commit stays. The skill prints the warning with the cause. Correct the cause, then run the skill again: it finds the item files only and commits them alone. |
| `commit_apply` fails for another cause | Shows the error. When the error looks like a defect of the plugin, the skill proposes an issue through [/sdlc:error-report](../error-report.md). |

## Limits

- **No amend.** To change the last commit, use `git commit --amend` directly,
  or reset and commit again.
- **No partial commit.** Tracked changes and staged files go into one commit.
  To commit a part of your working tree, move the other edits out first with
  `git stash push -- <paths>`, or commit by hand with plain `git commit`.
- **No untracked files.** Run `git add` on a new file before you run the
  skill, or the file stays out.
- **Only item files of `.sdlc-v2/`.** The skill commits the item files under
  `.sdlc-v2/items/`. It leaves other changes under `.sdlc-v2/` in the working
  tree. Commit them yourself when you want them in the history.
- **No WIP squash.** WIP commits stay as separate commits.
- **No resume.** A stopped run does not continue. Run `/sdlc:commit` again.
