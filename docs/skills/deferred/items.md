# Deferred items

Read this page when you want to know where an item of the backlog comes from, what its file holds and what its fields mean. It also explains why an expected item can be absent from the list.

Triage prints one line for each open item, under its priority (`High`, `Medium` or `Low`):

```text
- [<id>] `<title>` (source: `<source>`)
```

The title is the first line of the description that has text, with no spaces at its ends. A line longer than 80 characters is cut and ends with `…`. An item with no text has the title `Deferred follow-up <id>`. [Triage](triage.md#the-issue-text) gives the full rule.

The [overview](../deferred.md#example) shows the command.

## Where an item comes from

The step that finds an item records it at that moment. `/sdlc:deferred` reads and closes items. It never adds one.

| Recorded by | `source` | `key` |
|---|---|---|
| The review step of `/sdlc:ship`, for a finding below the review threshold | `review-below-threshold` | `review-deferred-<timestamp>-<N>` |
| `/sdlc:received-review`, for a finding that it does not fix | `received-review` | `review-deferred-<timestamp>-<N>` |
| The execute step, for an issue draft raised while a plan runs | `execute-drift` | `execute-drift-<timestamp>-<N>` |
| `/sdlc:harden --auto`, for rule edits that need a person | `harden-pending` | such as `harden-pending-plan` |

- `/sdlc:harden --auto` stores one item for each rule section. Its description starts with the line `Pending rule edits: <section>`.
- A key names the item for people. The file name of the item is its `id`. See [The item file](#the-item-file).
- This table is not a closed set. The recording tools take the source from their caller, so other sources can appear.

## The item file

Each open item is one Markdown file in `.sdlc-v2/items/` of the worktree. A file that exists is an open item. A closed item has no file, so the header has no `status` field.

```markdown
---
kind: deferred
key: review-deferred-2026-09-21T10:15:00Z-1
created: "2026-09-21T10:15:00Z"
source: review-below-threshold
priority: medium
severity: low
file: internal/foo/bar.go
line: 42
reason: below-threshold
---
The text of the item. It can have more than one line.
```

**The name rule.** The file name is `<YYYYMMDDThhmmssZ>-<6 hex characters>.md`, for example `20260921T101500Z-a3f9c2.md`. The name without `.md` is the item `id`. The plugin reads no other name in this folder.

**The repeat rule.** The same failure can come again while its item is open. The plugin then does not edit the old file. It writes a new file that names the open item in the field `parent`. That new file is a repeat.

- A new item with the same `key` and the same `kind` as an open item is a repeat of the oldest one.
- A `needs-direction` item with the same `file` and `reason` as an open item of the same `kind` is a repeat too.
- A repeat holds only the lines that no file of its item holds. When no such line exists, the plugin writes nothing.
- Triage and `--list` show the item and its repeats as one row. The text of the row joins the text of each file.
- Closing an item deletes its repeats first, then the file of the item.

Two branches that add repeats thus never change the same file.

## The fields of an item

An item has `kind`, `key`, `created`, `source` and `priority`. It can also have `parent`, `run`, `branch`, `severity`, `file`, `line` and `reason`. The `id` is the file name, not a field.

| Field | What it holds |
|---|---|
| `kind` | `deferred` for a deferred item. `learning` for an entry of the failure log. |
| `key` | The name of the item for people, such as `harden-pending-plan`. `--resolve` accepts it. |
| `parent` | The `id` of the open item that this file repeats. Only a repeat has it. |
| `priority` | `high`, `medium` or `low`. Triage groups the open items by this field. |
| `description` | The text after the header. It can have more than one line. The triage list and the issue title use the title, made from the first line that has text. The `--list` table uses the first line only. |
| `reason` | Why the item was deferred: `below-threshold`, `needs-direction`, `disagree` or `wont-fix`. An execute draft has no reason. |
| `file`, `line`, `severity` | The location and the severity of a finding, when the recording step set them. |

## `source` is not the reason

`source` names the tool that recorded the item. It does not say why the item was deferred.

- Each item recorded through `ship_state defer` has a key that starts with `review-deferred-`.
- Its source is the value that the caller passed. `/sdlc:received-review` passes `received-review`. The source is `review-below-threshold` when the caller passes none.
- Read `reason` to know why an item was deferred. A `received-review` item with the reason `disagree` was never below a threshold.
- An execute draft has the source `execute-drift` and no reason.

## What `--list` prints

`/sdlc:deferred --list` prints a table with the columns `ID`, `Priority`, `Reason`, `Created` and `Description`.

- **Order:** high priority first, and the oldest item first within one priority.
- **Reason:** the `reason` of the item. When the item has no reason, the column shows its `source`.
- **Description:** the first line of the description only. When the item has a file, ` (file:line)` follows that line.
- **Closed items:** they have no file, so they are not in the table.
- **No open item:** the skill prints `No deferred items open.` and no table.
- **Exit:** the skill changes nothing and ends after the table.

## Limits

Every limit is fixed. No config key changes a limit.

| Limit | Value | At the limit |
|---|---|---|
| Text of one item, after the mask | 32 KiB | A new item is cut and ends with the line `[The text was truncated at 32 KiB.]`. A save in the dashboard is refused. |
| One header value, or one text that a message copies | 500 characters | The text is cut and ends with `…`. |
| Read of one item file | 64 KiB | The plugin skips the file and prints a warning. |
| Files in `.sdlc-v2/items/` | 5000 | A new item is refused. The error names the limit and the count. Close items with `/sdlc:deferred` or `/sdlc:harden --from-learnings`. |
| Files in one list | 20000 | The list holds the oldest 20000 files. One warning names the count and the limit. |
| Ids in one close request | 500 | The request is refused. The error names the limit and the count. |
| Ids in one fetch of full texts | 50 | The request is refused. |

- **Items are recorded when they are found.** A review, execute, received-review or harden step writes each item to one file in `.sdlc-v2/items/` at once. An item thus normally survives an early exit from a pipeline run.
- **The write of the file is best-effort.** When the write fails, the recording tool prints a warning and continues. That item is only in the state file of the run. It is lost when that state file is cleaned up, and it never reaches `/sdlc:deferred`. Look for those warnings during a run.
- **One `needs-direction` item for each file.** A new `needs-direction` finding on a file that already has an open `needs-direction` item adds no item. Its new lines go into a repeat file of the open item.
- **Closing deletes files.** The skill deletes the files of the item. Git can restore the file when a commit holds it. No command of this skill opens a closed item again.
- **An unknown id is an error.** `/sdlc:deferred --resolve <id>` with a key that no open item has prints the error of the tool. Run `/sdlc:deferred --list` to see the open items. An item id with no file is closed already.

## Update from an older version

1. Run `/sdlc:deferred` and close or file your open items.
2. Update the plugin.
3. Start a new session. The plugin adds the missing rules to `.sdlc-v2/.gitignore` and prints one line. You do not run `/sdlc:setup`.
4. Run `/sdlc:commit`, or commit that file yourself. Each other contributor gets the rules with that commit.

**`git pull` or `git switch` can refuse.** The plugin adds the rules in each branch that does not have them. When the branch that you pull or switch to has them already, git reports that your change of `.sdlc-v2/.gitignore` blocks the command. Run `git restore .sdlc-v2/.gitignore`, then run the command again. The other version holds the same rules.

**A rule of the project can still hide the items.** When the `.gitignore` of the project ignores `.sdlc-v2/`, the plugin does not edit that file. The session start names the file, the line and the rule. Remove that rule.

The old files `.sdlc-v2/history/deferred.json` and `.sdlc-v2/learnings/log.md` stay on your machine. The plugin does not read them.

## Private data

An item can reach a commit, and the commit stays in the git history. The plugin thus masks the text of each item before it writes the file. The mask finds:

- bearer tokens, JWTs, cookies and cloud ids
- email addresses
- private key blocks
- the user name and the password in a URL
- access tokens with a known prefix, such as `ghp_`, `github_pat_`, `xoxb-`, `sk-` and `AKIA`
- the value after a name such as `token`, `password`, `secret` or `api_key`
- the home folders of other users, such as `/Users/<name>` and `/home/<name>`

The mask cannot find every secret. A secret with no known form, such as a plain word in a sentence, stays in the text. Read an item before you commit it.
