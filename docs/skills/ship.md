# /sdlc:ship

Go from a plan file, or from changes you already made, to a reviewed pull request with one command.

## Why use it

A change needs many commands before it is a pull request: implement, commit, review, fix the findings, rebase, open the PR.
Each command is a place where the work stops or a step is forgotten.
`/sdlc:ship` runs these steps in a fixed order and saves its progress, so a stopped run continues where it stopped.

## Example

```
/sdlc:ship --plan ~/.claude/plans/auth-redesign.md
```

Ship executes the plan, commits the changes, reviews them, and opens a pull request.
It pauses for your confirmation between steps.

Review findings at or above the review threshold go to `/sdlc:received-review`. Its fixes land in a separate commit before the pull request opens.

At the end, ship prints the step table, the decisions log and the deferred findings.

## What you get

- **One command from plan to pull request.** Execute, commit, review, fix and PR run in a fixed order.
- **Resume a stopped run.** `/sdlc:ship --resume` continues from the saved progress, also in a new session.
- **Fixes before the pull request.** Findings at or above the review threshold go to `/sdlc:received-review`, and its fixes get their own commit.
- **No finding lost.** Findings below the threshold are saved for `/sdlc:deferred`, and a review ledger in the summary accounts for every finding.
- **A preview before you run.** `/sdlc:ship --dry-run` prints the steps and the pauses, and runs nothing.

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| run panel and start card | tool | In a T3 Code thread only, opens the block of the run on the Pipelines tab, filtered to the thread, in the T3 preview tab (`dashboard` ensure with `runId`, then `preview_open` with `previewUrl`). Then calls `dashboard_card` to show the run as a card in the chat of a client that supports MCP Apps. Other clients get the card as a text block. The block ends with the dashboard link when the dashboard runs. Otherwise ship starts the dashboard once and prints `Dashboard: <url>#<runId>`, or prints `Warning: dashboard not started` and continues with no link. The first failed call prints one warning, and the run continues. | A preview tab and a card | yes | after the confirmation. The panel also needs `t3ThreadId` from `ship_prepare` |
| execute | agent | Runs the plan wave by wave. Execute is always the first step (order `execute → commit → review → … → learnings-commit → pr → …`), so the live start card shows it and each wave with its task count. | Changed files on the feature branch | no | always, when a plan file is given |
| milestone card | tool | After the step `execute`, `review` or `pr` completes with success (the `complete-step` call), calls `dashboard_card` with `snapshot` set to true. No other step gets a card. A failed or skipped step gets no milestone card. A second successful review gets a second card. | A card or a text block | yes | a run that this invocation started |
| commit | agent | Stages every change except `.sdlc-v2/`. The item files of `.sdlc-v2/items/` get a second commit. The `commit-check` tool completes the step when nothing is left to commit. Otherwise an agent writes the commit. Then pushes the branch, best effort. A failed push gives a warning, and the step still succeeds. | The feature commit | no | always |
| review | agent | Reviews the changes across the project review dimensions. | Findings by severity | no | always |
| received-review | agent | Sends the findings at or above the review threshold to `/sdlc:received-review`, which applies the fixes. Ship commits the fixes as a separate commit when `/sdlc:received-review` changed files. Ship defers the findings below the threshold. | Fixes in the working tree | no | the review found issues at or above the threshold |
| rebase | tool | Rebases the branch onto the base branch. The step skips when the branch is already up to date. | A rebased branch | no | after review, when the `rebase` setting is true, the default |
| verify-openspec | tool | Runs the strict OpenSpec validation of the change. | A validation result | yes | in the steps list and a change exists |
| archive-openspec | tool | Asks for consent, checks that no other tracked edit is open, syncs the `tasks.md` boxes when boxes are open, and archives the change. An agent commits the archive with `/sdlc:commit`. | The archive commit | no | a change exists |
| harden | skill | Runs `/sdlc:harden` through the Skill tool to propose guardrail edits. | Approved guardrail edits | yes | in the steps list |
| learnings-commit | tool | Writes one failure log entry. The item commit is a separate action: it runs at [four points](ship/pipeline-steps.md#log-step-learnings-commit), also when this step is not in the list. | The entry file, for the item commit | yes | in the steps list, the default |
| pr | agent | Creates the pull request, or updates the open one. Pushes with a lease when the branch is already on the remote. | The PR URL | no | always |
| verify-pipeline | tool | Polls the CI checks of the PR. An agent fixes a failed run. Ship commits the fix and does not push it. | The CI verdict | yes | in the steps list |
| await-remote-review | tool | Polls for the review of an automated reviewer and reads the Copilot overview header. An agent runs `/sdlc:received-review` when the review is actionable. Ship commits the fixes and does not push them. | The remote review verdict | yes | in the steps list |
| step instructions | skill | After each step, runs the follow-up instructions of that step from the `[instructions]` config. | One result for each instruction | yes | the step has a list |
| ship instructions | skill | After the last step, runs the `ship` list. | One result for each instruction | yes | the config has a `ship` list |
| end card | tool | Calls `dashboard_card` again with `final` set to true at each exit after the start card: at success, and before the stop message of a step failure, an Error Recovery stop or a user stop. A config error, `--dry-run` and a stop before the confirmation end before the start card, so they show no card. | The final card | yes | a run that this invocation started |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:ship`. With `--plan <path>` the run starts at execute. Ship stops first when that file is not an implementation plan: a preplan topic file, or a file with no task heading. Run `/sdlc:plan` to make a plan (see [Plan file check](ship/pipeline-steps.md#plan-file-check-at-the-start-of-a-run)). Without it the run starts at commit. A config error in `[instructions]` stops the run before the first step. |
| Ends | After the last step of the list and the `ship` instruction list. Ship writes the run report, cleans up the run state and prints the summary. |
| Asks the user | Between steps, unless `--auto` is set. With `--auto`, three cases still ask: resume or replace a run in flight on the branch, push the branch after a fix of verify-pipeline or await-remote-review, and a critical question of an instruction whose `criticalQuestions` flag is `true`. The item commit never asks. After the follow-up triage it also pushes the branch. |
| Resume | `/sdlc:ship --resume` continues from the saved progress of the run. A resumed run first runs the open instructions of the completed steps. |
| Run card | In every client: a card in a client that supports MCP Apps, a text block in other clients. A start card, a milestone card after execute, review and pr, and an end card. No card for `--dry-run`, `--gc`, `--init-config`, `--resume`, or a stop before the confirmation ends. A stop of the plan file check prints "Run card: not shown, the run did not start." `--resume` prints `Run card: not shown on a resumed run.` and `--dry-run` prints `Run card: not shown in a dry run.` The run panel opens in a T3 Code thread only, when `ship_prepare` returns `t3ThreadId`. |

## More examples

**Ship without prompts**

```
/sdlc:ship --plan tasks/my-plan.md --auto
```

Runs the full pipeline with no confirmation prompt between steps.
Three cases still ask: a run still in flight on the branch, the push after a fix of a CI failure or a remote review, and a critical question of an instruction that allows it.

**Ship changes you already made**

```
/sdlc:ship
```

No plan is needed. The run skips execute and starts with commit.

**Resume after an interruption**

```
/sdlc:ship --resume
```

Continues from the saved progress in a new session. You do not pass `--plan` again.

## Reference

- [Flags](./ship/flags.md) — every flag, its default, and the flags that do not run the pipeline.
- [Pipeline steps](./ship/pipeline-steps.md) — what each step does, when it skips, and what stops the run.
- [State, summary and run report](./ship/state-and-trace.md) — what a run saves, how it resumes, and what it prints and writes at the end.
- [Tips and gotchas](./ship/tips-and-gotchas.md) — the settings to check before the first run.
- [Follow-up instructions](../instructions.md): the `[instructions]` config, the merge rule, the question rules and the summary line.

## Related skills

- [/sdlc:setup](./setup.md) — Configures the pipeline steps and settings. Run it before the first ship.
- [/sdlc:plan](./plan.md) — Creates the plan file for the execute step.
- [/sdlc:execute](./execute.md) — The first step of the pipeline, when a plan is given.
- [/sdlc:commit](./commit.md) — The commit step. It runs only when the working tree has changes to commit.
- [/sdlc:review](./review.md) — The review step.
- [/sdlc:received-review](./received-review.md) — Fixes the review findings at or above the threshold.
- [/sdlc:harden](./harden.md) — The opt-in `harden` step. It turns clustered review findings into guardrail edits.
- [/sdlc:pr](./pr.md) — The PR step.
- [/sdlc:verify-pipeline](./verify-pipeline.md) — The opt-in CI check after the PR.
- [/sdlc:deferred](./deferred.md) — Triages the findings and issue drafts that a run left open.
