# Proposal

## Why

- **Problem:** two single files that git ignores hold all deferred items and the failure log. Each contributor sees only their own failures.
- **Evidence:** on 2026-12-12 one machine held 160 open items of 209 and 374 failure log entries. Other contributors saw none of them.
- **Why now:** the harden skill makes new rules from the failures of one person only, so the team decides about the same failures again.

## What Changes

| Area | Before | After |
|---|---|---|
| **BREAKING** store of deferred items and of the failure log | two ignored files, `history/deferred.json` and `learnings/log.md` | one Markdown file for each item in `.sdlc-v2/items/`, tracked by git. No reader and no writer of the old files |
| Private data in an item | the failure tool masks 5 kinds of text. A deferred item has no mask | one wider mask before each write |
| Same failure again | the open row gets the new lines | a new file holds the new lines and names the first item |
| Close of an item | the row gets the status `resolved` | the files of the item are deleted |
| `commit_apply` | one commit. It leaves out the whole data folder | two commits: the code first, the item files second. New inputs `itemsMessage` and `itemsOnly` |
| `commit_prepare` | an error when only item files changed | ok, with the list `itemPaths` |
| Wave commit and base sync of execute | stage the whole tree | stage each changed path by name, item files left out |
| **BREAKING** `learnings_log` | inputs `tailLines` and `indices` | inputs `limit`, `offset` and `ids` |
| **BREAKING** `deferred_add` | `merge: true` joins a repeat | a call with `merge` is refused |
| `mcp_failure_record` | `recorded` is always true | `recorded` is false for a second failure of the same day, class and tool |
| Step order of ship | `learnings-commit` is the last step and makes no commit | it runs directly before `pr`, and ship commits item files at four points |
| Failure after the pull request | one more row | no item file when no fix commit follows. The run report names the failure |
| Session start | count of open items | count, plus a line when git ignores the item directory |
| Dashboard, Activity tab | read and delete of one item. Failure log entries of the last 24 hours | filter by severity, select, delete of many, edit of text and priority, all entries |
| **BREAKING** dashboard routes | `GET /api/learning`, `POST /api/deferred-delete`, `POST /api/learning-delete` | `GET /api/item`, `POST /api/item-save`, `POST /api/item-delete` |
| Ignore file of the data folder | setup lets git track the config and the review dimensions | setup also lets git track `items/`. A contributor commits that file |

Flow of one item after the change, new and changed steps marked:

```mermaid
flowchart LR
  A["Pipeline finds a failure"] --> B["Mask private data"]:::new
  B --> C["Write one new item file in the branch"]:::changed
  C --> D["Log step writes the entry of the run"]:::changed
  D --> E["Commit the item files in their own commit"]:::new
  E --> F["Open the pull request"]
  F --> G["Merge and git pull: everyone sees the items"]:::new
  G --> H["Close: delete the item files"]:::changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

- `item-files`: format, mask, limits, repeat and close of one item file, and the session start lines.

### Modified Capabilities

- `tool-commit-apply`, `tool-commit-prepare`: the second commit for item files.
- `tool-execute-state`, `tool-review-prepare`: item files stay out of wave commits, merge commits and reviews.
- `tool-ship-state`, `tool-prepare-orchestrator`: deferred actions and harden context on item files.
- `tool-learnings-log`, `tool-mcp-failure-record`: failure log entries as item files.
- `tool-ship-prepare`, `tool-setup-init`, `tool-setup-prepare`, `tool-setup-write-sections`, `worktree-state-links`: ignore rule, step order and tracked folder.
- `pipeline-dashboard`: item routes, edit, selection, filters and data source.
- `skill-commit`, `skill-deferred`, `skill-execute`, `skill-harden`, `skill-jira`, `skill-plan`, `skill-pr`, `skill-received-review`, `skill-setup`, `skill-ship`: steps that write, read, commit or close items.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/items/` | internal package | new: format, mask, limits, create, list, save, delete |
| `internal/tools/commit.go`, `internal/tools/commit_items.go` | MCP tool | second commit for item files |
| `internal/tools/ship_state.go`, `internal/tools/deferred_items.go` | MCP tool | deferred actions on item files, held finding |
| `internal/tools/execute_state.go`, `internal/tools/review.go` | MCP tool | exact paths, item files left out, issue drafts |
| `internal/tools/learnings.go`, `internal/tools/links.go` | MCP tool | failure log entries as item files |
| `internal/tools/setup.go`, `.sdlc-v2/.gitignore` | config | ignore rule for `items/` |
| `internal/shipmeta/fields.go` | internal package | step order |
| `internal/hooks/session_start.go` | hook | count from item files, two new lines |
| `internal/dashboard/web/`, `internal/tools/dashboard_activity.go` | dashboard | routes, page, data source |
| `internal/history/history.go`, `internal/telemetry/failure.go` | internal package | the code of the old stores is removed |
| `plugins/sdlc/schemas/ship-state.schema.json`, `plugins/sdlc/schemas/sdlc-local.schema.json` | schema | `itemHeld`, step order |
| `plugins/sdlc/skills/` | skill | ten skills and one agent text |
| `docs/`, `README.md`, `site/src/data/features.mjs` | doc | new store, new step order, page actions |
| `tests/integration/item_files_flow_test.go` | CI | end-to-end test with two branches |

- No new dependency. No new config key.
- Existing open items do not move into the new directory. Close them or file issues before the update.
- Each repository needs one run of `/sdlc:setup` and a commit of `.sdlc-v2/.gitignore`.
