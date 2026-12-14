# /sdlc:commit

Commit your work with a message in the style of your project, after you see the full commit plan.

## Why use it

You have changes ready, and the message must follow the commit style and the commit rules of your project.
A message that breaks a rule, or a file that is missing from the commit, costs you a second commit.
`/sdlc:commit` writes the message from your staged diff and your recent commits, and shows the message with the files.
It commits after you answer `yes`.

## Example

Stage at least one file with `git add <files>`, or change an item file under `.sdlc-v2/items/`. Then run:

```text
/sdlc:commit
```

The skill shows the commit plan and asks `Commit as shown?`. The plan has the message, then these file lists:

- `Staged:` the files that you staged.
- `Also staged by commit_apply:` the other tracked files that have changes. They go into the commit too.
- `Items:` the item files with their own message. They go into a second commit.
- `Left out (.sdlc-v2/):` and `Not committed (untracked):` the files that stay out of the commit.

Answer `yes`, `edit` or `cancel`. After `yes`, the skill shows the short SHA of each new commit and names each path that it did not commit.

## What you get

- **A message in the style of your project.** The skill finds the style in your recent commits and writes the message from the staged diff only.
- **Commit rules applied for you.** The message follows the subject pattern, the allowed types and scopes, the required body and the required trailers of your project config.
- **No surprise in the commit.** You see the files that go in and the files that stay out before you answer.
- **Item files in their own commit.** The files that the pipeline writes under `.sdlc-v2/items/` go into a second commit with their own message. They never mix with your code.
- **Control of each commit.** The skill commits nothing before your `yes`. Only `--auto` skips the question.
- **Bad links stopped before the commit.** The skill checks the links in the message body and stops when a link fails the check.

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| Step 0: Plan Mode Check | skill | Stops the run when plan mode is active, because the skill writes to git. | The go-ahead for the next step | no | always. It stops the run only in plan mode |
| Step 0a — Resolve instructions | tool | Gets the commit list of the `[instructions]` config. A config error stops the run. | The list | yes | `--no-instructions` is not set |
| Step 0 (CONSUME): Call `commit_prepare` | tool | Calls `commit_prepare`. Shows each error and stops, or shows each warning and continues. | `COMMIT_CONTEXT` and the manifest file | no | always |
| Step 0.5 (BRANCH-GUARD): not functional in this port | skill | Does nothing. `branchGuard` is always `ok` in this port, so the skill goes to Step 1. | Nothing | yes | never. The branch guard is not functional in this port |
| Step 1 (CONSUME): Quick Context Read | skill | Reads the branch, the staged, unstaged and untracked files, the recent commits and `commitConfig` from `COMMIT_CONTEXT`. | The facts for the commit plan | no | at least one code file has a change |
| Step 1c (WIP-commit squash detection — reporting only) | skill | Reports the WIP commits (subjects that start with `wip(` or `wip:`). It does not squash them. | A WIP notice | yes | `wipSquash.commits` is not empty |
| Step 2 (PLAN): Dispatch the commit-orchestrator Agent | agent | Dispatches `sdlc:commit-orchestrator` with the manifest path. The agent drafts the message and applies every `commitConfig` rule. | `MESSAGE` | no | at least one code file has a change |
| Step 3 (CRITIQUE) and Step 4 (IMPROVE) | agent | The orchestrator agent runs the critique and the improvement inside Step 2. The main session does not repeat them. | The critiqued `MESSAGE` | no | at least one code file has a change |
| Step 5 (DO): Present and Execute | skill | Writes one failure log entry first, when the run showed a lesson about the commit style or an edge case. Shows the commit plan with the code message and the item message, and asks `yes`, `edit` or `cancel`. After each `edit` it shows the plan again. On `yes` it checks the subject pattern and the links, then calls `commit_apply` once for both commits. When only item files changed, the run skips Steps 1 to 4, writes no entry and commits the item files only. With `--push`, `commit_apply` also pushes the branch once, best effort. | The new commits, `sha` and `itemsSha` | no | always. `--auto` skips the question |
| Step 6 (CRITIQUE): Verify | skill | Reads `sha`, `itemsSha`, `itemPaths`, `summary` and the skipped paths. Shows the result and names each path that was not committed. When the item commit failed, it prints the warning and the recovery. When only item files changed and `commit_apply` then finds no changed item file, the run ends and Step 7 does not run. | The commit report | no | always |
| Step 7 — Run instructions | skill | Runs each instruction of the list, then prints `Instructions (commit): …`. | The summary line | yes | the list is not empty |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:commit`. At least one file must be staged, or one item file has a change. |
| Ends | After Step 7 prints the instructions line. With no list, after Step 6 shows the commit result. A `cancel`, an error or a rejected commit hook of the code commit ends the run with no commit. A `cancel` keeps the item file of the failure log entry, when the skill wrote one before the plan. When the item commit fails, the code commit stays and Step 6 prints the warning. Run `/sdlc:commit` again: the item files are the only change, and the skill commits them alone. An interrupt of the run before the plan, or a stall of the message worker, changes nothing in git and writes no entry. An interrupt after the plan and before the commit changes nothing in git and keeps the entry file. The next run starts from Step 0, and the same entry text adds no second file. An interrupt between the two commits leaves the code commit and the item files, and the next run commits the item files alone. |
| Asks the user | At Step 5: `yes`, `edit` or `cancel`. When the subject does not match `commitConfig.subjectPattern`: `edit subject`, `harden` or `cancel`. `--auto` skips the first question only. An instruction asks only when its question flags allow it. |
| Resume | none |

## More examples

**Commit code and item files:**

```text
/sdlc:commit
```

You staged `src/auth/pkce.ts`, and the pipeline wrote one item file. The skill shows this plan:

```text
Commit plan
  Code:   1 file     feat(auth): add OAuth2 PKCE flow
  Items:  1 file     chore(sdlc): add 1 deferred item
          .sdlc-v2/items/20261213T101500Z-3f9a1c.md (new)
```

After `yes`, the skill makes two commits: the code commit first, then the item commit. The result shows both short SHAs.

When the item commit fails, for example a commit hook rejects it, the code commit stays. The skill prints the warning with the cause. Correct the cause, then run `/sdlc:commit` again. The skill finds the item files only, and commits them alone.

When only item files changed, the plan has the `Items:` block only. The skill makes the item commit alone.

**Commit with no question:**

```text
/sdlc:commit --auto
```

The skill shows the commit plan, then commits with no question. It drafts the item message with no question too. Use it in an unattended workflow, for example with `/sdlc:ship`.

**Give a hint for the type and the scope:**

```text
/sdlc:commit --type fix --scope auth
```

The message generator gets `fix` as the type hint and `auth` as the scope hint. The skill drops a hint that your commit rules do not allow, and tells you.

**Commit only a part of your changes:**

```text
git stash push -- <paths>
```

Staging a subset does not narrow the commit: each tracked file with changes goes in. Move the edits that must stay out with this command, then run `/sdlc:commit`.

## Reference

- [Flags and limits](./commit/flags-and-limits.md): the 6 flags, the files that go into the commit, the commit plan, the errors and the limits.
- [Message rules](./commit/message-rules.md): the style detection, the commit rules of the project config, the checks on each message and the two gates before the commit.
- [Follow-up instructions](../instructions.md): the `[instructions]` config, the merge rule, the question rules and the summary line.

## Related skills

- [/sdlc:setup](./setup.md): sets the commit rules of your project.
- [/sdlc:execute](./execute.md): makes the WIP commits that this skill reports.
- [/sdlc:review](./review.md): reviews the changes after the commit.
- [/sdlc:pr](./pr.md): opens a pull request after the commit.
- [/sdlc:ship](./ship.md): runs execute, commit, review and the pull request as one pipeline.
