# Item files

Deferred items and failure log entries are Markdown files in `.sdlc-v2/items/` of the worktree. Git shares them across a team. Read this page before you change `internal/items`, the tools that call it, or the item docs.

The code is in `internal/items/` (`item.go`, `store.go`, `change.go`, `failure.go`, `mask.go`). The user view is in [Deferred items](../skills/deferred/items.md).

## Format

One file holds one item. A file that exists is an open item. A closed item has no file, so the header has no `status` field.

```markdown
---
kind: deferred
key: review-deferred-2026-09-21T10:15:00Z-1
created: "2026-09-21T10:15:00Z"
source: review-below-threshold
priority: medium
---
The text of the item.
```

- The header is YAML between two `---` lines. The body is the text after it.
- `kind` is `deferred` or `learning`. `key` and the body must not be empty.
- `parent` holds the id of the root item, in a repeat file only.
- `priority` is `high`, `medium`, `low` or absent.
- `run`, `branch`, `source`, `severity`, `file`, `line` and `reason` are optional. `reason` and `file` drive the repeat rule below.
- `ParseItem` reads CR LF as LF and ignores an unknown header field.
- The id is the file name without `.md`. It is not a header field.

## Names and limits

A file name is `<YYYYMMDDThhmmssZ>-<6 lower-case hex characters>.md`. `ValidID` refuses each other name, so an id cannot leave the folder. `Create` never changes an existing file. It tries `createTries` names, then fails.

Every limit is fixed. No config key changes a limit.

| Constant | Value | Where | Effect |
|---|---|---|---|
| `FileMaxBytes` | 64 KiB | `store.go` | `CheckFile` and `List` skip a larger file with a warning. |
| `MaxFiles` | 5000 | `store.go` | `Create` refuses a new item (`ErrFull`). |
| `ListMaxFiles` | 20000 (4 x `MaxFiles`) | `store.go` | One list reads the oldest 20000 files and warns. A merge can bring more than `MaxFiles` files. |
| `MaxIDs` | 500 | `store.go` | A close request with more ids is refused. |
| `createTries` | 5 | `store.go` | The number of file names that `Create` tries. |
| `BodyMaxBytes` | 32 KiB | `mask.go` | `TruncateBody` cuts the masked text. The marker line is part of the limit. |
| `LineMaxRunes` | 500 | `mask.go` | `MaskLine` cuts a header value. The `…` is part of the limit. |
| `failureErrorMaxRunes` | 300 | `failure.go` | `RecordFailure` cuts the error text of a failure. |
| `learningsReadMax` | 200 | `internal/tools/learnings.go` | The most entries that `learnings_log` `read` returns in one call. |
| `learningsReadDefault` | 50 | `internal/tools/learnings.go` | The number of entries when `limit` is absent. |

`learnings_log` `read` also takes an `offset` from 0 to `learningsOffsetMax`, which is `ListMaxFiles`. The tool schema and the tool description repeat these numbers as text, and a test compares them with the constants. The fetch of full texts takes 50 ids. Change a constant, its docs line and its test together.

## Mask

An item can reach a public commit and stays in the git history. `Create` and `RecordFailure` mask each header value and the body before they compare or write. The order is fixed: mask, then cut. A cut before the mask can split a token so that the mask misses it.

- `MaskText` masks text. It first runs the shared `telemetry.Redact`, then the patterns of `mask.go`. `MaskText(MaskText(s))` equals `MaskText(s)`.
- `MaskLine` runs `MaskText`, joins the lines with a space and cuts the result to `LineMaxRunes`.
- `TruncateBody` cuts a body at a character boundary and adds the marker line `[The text was truncated at 32 KiB.]`.
- The shared mask in `internal/telemetry` stays unchanged. Other callers need real paths in their texts.

The mask cannot find every secret. A secret in plain words stays in the text.

## Repeats and groups

The same finding can come again while its item is open. `Create` does not edit the old file. It writes a new file with `parent` set to the id of the oldest open item that matches. That file is a repeat. The first match wins:

| Case | Result |
|---|---|
| A root item of the same `kind` has the same `key` | Repeat of the oldest one. |
| Reason `needs-direction`, `file` set, and a root item of the same `kind` has the same `file` and `reason` | Repeat of the oldest one. |
| Any other case | New root item. |

- A repeat holds only the lines that no file of its group holds. With no new line, `Create` writes nothing and returns `New: false`.
- `List` returns one `Group` for each root item. `Group.Row` joins the root text and each repeat text.
- Two branches that add repeats never change the same file, so a merge has no conflict.
- `RecordFailure` looks for an open entry with the same key (day, class and tool) first. It writes nothing when one exists.

## Close

Closing deletes files. `items.Delete` removes the repeat files first, then the root file. When a repeat cannot go, the root file stays, so the next list still shows the group. An id of a repeat closes the whole group.

- An id with no file is `AlreadyGone`. A repeated close is safe.
- A problem with one id does not stop the other ids.
- `deferred_resolve`, the dashboard and `learnings_log` `remove` all call `Delete`.
- The harden replay closes an item with `deferred_resolve` when it applies or skips each stored edit. No later `--resolve` is needed.
- Nothing opens a closed item again. A commit that held the file can restore it.

## Who commits the files

The tools write files and never run git. `commit_apply` commits them (`internal/tools/commit_items.go`).

- The item files go into a commit of their own, after the code commit. Each git call names exact paths, so no other change of the user is in that commit. The default message is `chore(sdlc): update items`.
- `commit_apply({itemsOnly: true})` makes only that commit.
- `/sdlc:ship` calls it at four points (see the item commit in `plugins/sdlc/skills/ship/SKILL.md`).
- A file with an open merge conflict is not committed. The call warns about it.
- When git ignores `.sdlc-v2/items/` after the update below and item files exist, the call keeps the code commit. A warning names the rule to remove, or `/sdlc:setup` when the file has no sdlc block (`IgnoredItemsAdvice`).

## Ignore rules

`SyncDataGitignore` (`internal/tools/gitignore_sync.go`) keeps the sdlc block of `.sdlc-v2/.gitignore` on the rules of the installed version. The session start and `commit_apply` call it. To add a rule, add an entry to `CommittableStateDirEntries` in `internal/tools/setup.go`. Each project then gets the rule with no `/sdlc:setup` run.

| State of the file | Result |
|---|---|
| Each rule is in the block | No write |
| A rule is missing | The rules of this version in order, then the other lines of the old block. Lines outside the block do not change |
| No file | No write: git then ignores nothing. Only `/sdlc:setup` makes the block |
| Text with no block | No write: the file belongs to the user |
| No single pair of begin and end lines, an open merge conflict, or not a regular file | No write, and an error that the caller shows |

- The function only adds rules. Two plugin versions in one team thus do not undo the change of each other.
- `/sdlc:setup` still rewrites the block. Both give the same block.
- `commit_apply` puts the file into the item commit only when the change is exactly the added rules (`dataGitignoreDue`). An edit of the user stays out and is in `skippedTrackedPaths`. A staged file goes into the code commit. A file that no commit holds stays untracked.
- `commit_prepare` writes nothing. It computes the same answer, so its route is the one that `commit_apply` takes.

## Add a mask pattern

Make three changes together:

1. **The pattern.** Add a `regexp` var to the block of patterns in `internal/items/mask.go`. Add one step to `MaskText`. Write a marker that no pattern matches, or that the pattern writes again as the same text. Keep `MaskText` idempotent.
2. **Its test row.** Add rows to `TestMaskText_Patterns` in `internal/items/mask_test.go`. Give a row for lower case and a row for mixed case, and one for a text that must stay as it is. Build a fake secret in the test from parts, so that no real token is in the source file. Run `go test ./internal/items/`.
3. **The docs line.** Add the new kind of data to the list under `## Private data` in `docs/skills/deferred/items.md`.
