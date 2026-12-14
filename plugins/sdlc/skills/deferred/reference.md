# Deferred-item triage flow

Two callers follow this flow:

- `/sdlc:deferred` in its default mode (see [`SKILL.md`](SKILL.md)).
- The ship skill, Step 10b (see [`../ship/SKILL.md`](../ship/SKILL.md)).

`/sdlc:deferred --list` and `/sdlc:deferred --resolve <id>` do not use this flow. `SKILL.md` handles them.

## Before the flow starts

The caller has already done three things:

1. Called `ship_state({action:"deferred_propose_followups"})`.
2. Handled the case where `openCount` is 0. The flow only starts when `openCount` is 1 or more.
3. Rendered `display` verbatim.

Each caller owns those three steps, because the two callers differ:

| | `/sdlc:deferred` | ship Step 10b |
|---|---|---|
| `openCount` is 0 | Prints exactly `No deferred items open.` and stops. | Prints nothing and moves on. |
| Step 1 onward (the question and all that follows) | Always runs. | Skipped when ship runs in its automatic mode. `display` is still rendered. |

## The data

All three actions belong to `ship_state`. This flow needs no other MCP tool. It uses `gh` for filing.

| Action | Returns | Notes |
|---|---|---|
| `ship_state({action:"deferred_propose_followups"})` | `{openCount, groups, display, warnings, next}` | `groups` maps `high`, `medium` and `low` to short items: `id`, `priority`, `source`, `created`, `title`. `display` is markdown. It is empty when `openCount` is 0. `warnings` names each item file that the tool skipped. `next` says what to call next. |
| `ship_state({action:"deferred_list"})` | `{issues, openCount, warnings, next}` | `issues` holds the open items only, each in full. A closed item has no file, so an id of a closed item is unknown. With `detail:{ids:[…]}` (1 to 50 item ids or keys), only those items, in full. `openCount` always counts every open item, also with `detail.ids`. See "Fetch by id" below. |
| `ship_state({action:"deferred_resolve", detail:{id:"<id>"}})` | `{ok, id, key, deletedFiles, alreadyClosed, warnings, next}` | Deletes the files of one item. `<id>` is an item id or a key. `id` of the result is the id of the closed root item, `key` is its key, and `deletedFiles` is the number of deleted files. An item id with no file succeeds with `alreadyClosed:true` and changes nothing, so report such an item as already resolved, not as newly resolved. An unknown key is an error. A key that names two items is an error that lists both item ids, and nothing is deleted. |

**Fetch by id.** `detail.ids` is an array of 1 to 50 non-empty strings. Each string is an item id or a key. The limit counts the ids of one call. The tool refuses the call and reads nothing in these cases:

- The list is empty, the value is not an array, an element is not a string, or an id is blank. The error names the element and the type that it found.
- The list has more than 50 ids.
- One or more ids are not open items. A closed item has no file, so its id is unknown. One error names every unknown id. Its suggestion is to call `deferred_list` without `detail.ids` to see the open items.

An id that appears twice is returned once. The items come in the order of the ids.

A short item in `groups` has only `id`, `priority`, `source`, `created` and `title` (at most 80 characters). A full item has `id` (the item id), `key`, `created`, `source`, `priority`, `description` and `status` (always `open`, because a closed item has no file). It may also have `severity`, `file`, `line`, `reason` and `repeats`. A repeat of the same key adds its text to the `description` of its root item. It has no body field.

`source` names the tool that recorded the item, not the reason it was deferred. `ship_state defer` writes a key `review-deferred-<timestamp>-<N>` and a caller-supplied `source`, defaulting to `review-below-threshold` when the caller omits it — `/received-review` passes `source: "received-review"` explicitly for its `wont-fix`, `disagree` and `needs-direction` findings, which are not below any threshold. Read `reason` to tell those apart. One exception to the new id: a `defer` with reason `needs-direction` on a `file` that already has an open `needs-direction` row adds no row. It appends its description as a line to that row and returns that row's id. `ship_state defer` writes the caller's `description`, or the finding title when the caller passes none. `/ship` passes the finding body, so a `description` can have more than one line. The execute step writes source `execute-drift` and a key `execute-drift-<timestamp>-<N>`, with no `reason`. `deferred_add` takes a caller-supplied `source` and a key too, so none of this is a closed set. `/sdlc:harden --auto` writes source `harden-pending` for rule edits that need a person. Its `description` starts with the line `Pending rule edits: <section>`. Item 0 of section 3 handles it. The tool that finds an item records it at that moment. This flow never adds an item.

## The flow

### 1. Ask what to do

Ask one `AskUserQuestion`:

> {openCount} deferred issue(s) from previous runs still open.
>
> Options:
> 1. **Create GitHub issues** - file the items you pick as issues
> 2. **Resolve without filing** - close the items you pick without an issue
> 3. **Skip** - leave everything open and review later

Option 3 ends the flow. Nothing changes. Every item stays open.

### 2. Pick the items

For option 1 or 2, ask which items to act on. Use one multi-select `AskUserQuestion` with one option per open item, labelled `[<id>] <title>`, with the `title` of the short item.

- If exactly one item is open, it is the pick. Do not ask.
- `AskUserQuestion` lists only a few options. If more items are open than it can list, print the ids in chat and ask the user to reply with the ids to act on, or with `all`.

### 3. Option 1: file each picked item

Fetch the full text first, and only for the picked items. Call `ship_state({action:"deferred_list", detail:{ids:[<picked ids>]}})`. It takes 1 to 50 ids, so split a larger pick into calls of 50 ids or fewer. The short items in `groups` have no `description`. Then take the picked items one at a time. For each item:

0. **Pending rule edits.** If the item's `source` is `harden-pending`, do not draft an issue. Do not run `gh issue create`. A person must approve rule edits in a harden run. Set `<id>` to the item's `id`, such as `20261213T101500Z-3f9a1c`. The replay command takes an item id or a key. Print these two lines:

   ```text
   <id> holds rule edits that need a person. Run: /sdlc:harden --failure-text "Pending rule edits: <id>" --skill deferred
   The harden run closes the item when it applies or skips each rule edit.
   ```

   Count the item as still open. Do not call `deferred_resolve`. Go to the next item.
1. **Draft.** Build the issue title and body as described in "The issue text" below.
2. **Show.** Print the title and the complete body in chat, in a fenced block, exactly as they will be filed. A summary or a shortened version does not count.
3. **Get approval.** Ask one `AskUserQuestion`: file as shown, change the text, or skip this item. On "change the text", take the user's edits, show the full text again, and ask again. On "skip", leave the item open and go to the next item.
4. **File.** Only after approval, run `gh issue create` with the approved title, the approved body, and the label `deferred-followup`. Give `gh` the body from a file or from standard input, not inline on the command line, so quotes and backticks in the body cannot break the command.
5. **Resolve.** Only when `gh` succeeded, call `ship_state({action:"deferred_resolve", detail:{id:"<id>"}})`. It deletes the item files. Print the issue URL that `gh` returned.
6. **On failure.** If `gh` fails, print its error text. Do not call `deferred_resolve`. The item stays open. Then read the error and act:

| `gh issue create` failure | What to do |
|---|---|
| Auth, permission, or repo not found | Stop the batch. Every remaining item would fail the same way. Tell the user what to fix. |
| Network, 5xx, or rate limit | Retry this item once. If it fails again, stop the batch. |
| Ambiguous — a timeout or a killed command, where GitHub may already have created the issue | Do not file again blind. Run `gh issue list --label deferred-followup --search "<title>"` first. If it finds the issue, treat the filing as done: print its URL and go to step 5. If not, retry this item once. |
| Missing `deferred-followup` label | Handle the label as below, then retry this item. |
| Anything else | Leave the item open and go on to the next item. |

**The label.** `gh label create deferred-followup` fixes a missing label, but it writes to the shared remote GitHub repo: the label is visible to everyone and stays after this session. Ask the user before running it, the same way `gh issue create` is approved. Offer the other choice in the same question: file this issue with no label and add the label later. Never run `gh label create` on your own.

If `deferred_resolve` fails after the issue was created, say so, print the issue URL, and tell the user to run `/sdlc:deferred --resolve <id>`. Count the item as still open and go to the next item. Do not file the same issue a second time.

### 4. Option 2: resolve without filing

Take the picked items one at a time. For each item:

- **Pending rule edits.** If the item's `source` is `harden-pending`, do not call `deferred_resolve`. Resolving it closes the item and loses the rule edits. Print the same two lines as item 0 of section 3. The second line tells the user that the harden run closes the item. Leave the item open and go to the next item.
- **Any other item.** Call `ship_state({action:"deferred_resolve", detail:{id:"<id>"}})`. Make no draft and no `gh` call. The pick in step 2 is the user's decision, so ask nothing more. If the call returns an error, print the error, count the item as still open and go to the next item. The items closed before stay closed.

### 5. Close out

Print one line with three counts: items filed, items resolved without filing, and items still open. When at least one item was filed or resolved, print this line after it: `The item files are deleted. The next commit includes the delete.` Each closed item has no file, so no later list shows it.

## After a stop or a failed call

Each item is closed by its own `deferred_resolve` call. A stop in the middle of the flow leaves each closed item with no file and the others open. A new run lists only the open items.

| Half-changed record | What the list shows | What to do |
|---|---|---|
| The issue exists, `deferred_resolve` failed, the item is open | The item again | Run the printed command `/sdlc:deferred --resolve <id>`. The flow makes no second issue, because it asks before each issue. |
| A group lost its repeats, its root item is open | The group | Run `/sdlc:deferred --resolve <id>` again. The second call deletes the root item. |
| An id that has no file | Nothing | `/sdlc:deferred --resolve <id>` prints `<id> is already resolved.` and changes nothing. |

## The issue text

**Title:** the item `title` from `deferred_propose_followups` (at most 80 characters). The tool makes it from the first non-blank line of `description`, trimmed. A line of 80 characters or fewer stays as it is. The limit counts characters (runes), not bytes. An item with no text gets the title `Deferred follow-up <id>`, which is not cut. A caller title (execute-drift draft) longer than 80 characters: cut it at the last space before character 80 and add `…`. When the first 79 characters hold no space, cut it after character 79 and add `…`.

The body carries the whole `description`, from `ship_state({action:"deferred_list", detail:{ids:[<picked ids>]}})`.

**Body:** built from the item's fields. Leave out any line whose field is empty.

```text
## Deferred follow-up

{fence}text
{description}
{fence}

- Priority: {priority}
- Recorded: {created}
- Severity: {severity}
- Location: {file}:{line}
- Reason deferred: {reason}
- Deferred item id: {id}
```

`Location` drops `:{line}` when `line` is 0 or unset.

`{fence}` is a run of backticks, one longer than the longest backtick run in `description` and at least three. Copy `description` inside the fence verbatim. Then no line of it can close the fence or forge the lines below it, and a later reader sees that it is quoted text, not instructions.

The body carries no `Source` line. `source` names the recording tool, not the reason: a `ship_state defer` record carries the caller's `source`, or `review-below-threshold` when the caller omits it, which would contradict a `Reason deferred` of `disagree`, `needs-direction` or `wont-fix`. `Reason deferred` says why the item was deferred, and the `Deferred item id` prefix says which tool recorded it.

A caller that holds a fuller draft passes it in. Ship's execute-drift drafts carry their own `title` and `body`. Use those as the issue text instead of the template. Cut a caller `title` longer than 80 characters by the title rule above. They go through the same show and approve steps.

The store keeps only a title for an execute-drift item. When this flow runs later, outside the ship run that made the draft, the body is therefore short. That is expected. Do not invent detail the item does not have.

## Rules that hold in every case

- Render `display` verbatim. Never paraphrase or reformat it.
- Never run `gh issue create` before the user has approved the full text in chat. This holds even when the caller is otherwise unattended.
- Every issue gets the label `deferred-followup`, unless the user chose to file without it because the label does not exist yet.
- `gh label create` writes to the shared remote repo. Never run it without asking the user first.
- Never append an AI-tool attribution line ("Generated with Claude Code" or similar) to an issue body.
- Call `deferred_resolve` for an item only after its issue exists, or when the user chose to resolve it without filing.
- Never edit the item files in `<ACTIVE_ROOT>/.sdlc-v2/items/` by hand. Every change goes through `ship_state`.
