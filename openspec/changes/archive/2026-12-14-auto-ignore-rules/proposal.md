# Proposal

## Why

- Problem: a plugin update can add a path that git must track in `.sdlc-v2/`. Version 0.6.7 added `items/`. Each existing project keeps the old ignore rules until a person runs `/sdlc:setup`. Until then, git ignores the new item files, and no contributor sees them.
- Evidence: the ignore file is written only by `setup_init` (`internal/tools/setup.go`). The session start and `commit_apply` only print an advice.
- Why now: item files are released, so each existing project has the old rules today.

## What Changes

| Area | Before | After |
|---|---|---|
| Session start | Prints an advice to run `/sdlc:setup` | Adds the missing rules to `.sdlc-v2/.gitignore` and prints one line |
| `commit_apply` | Warns: run `/sdlc:setup` | Adds the missing rules and commits the file with the item files |
| `commit_prepare` | Lists the file as an unstaged change | Lists the file in `itemPaths`. It writes nothing |
| Rule that sdlc does not manage | Advice to run `/sdlc:setup`, which does not help | Names the file, the line and the rule to remove |

This reverses a decision of the change `committed-item-files`, which left the ignore file to the user.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `item-files`: a new rule for the update of the ignore rules, and new texts of the session start.
- `tool-commit-apply`: the item commit can hold the ignore file.
- `tool-commit-prepare`: `itemPaths` can hold the ignore file.
- `skill-commit`: the skill handles the ignore file like an item file.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/tools/gitignore_sync.go` | tool | new: adds the rules, and decides if the item commit holds the file |
| `internal/tools/commit.go`, `internal/tools/commit_items.go` | tool | call of the update, content of the item commit, texts |
| `internal/hooks/session_start.go` | hook | new phase before the deferred items |
| `plugins/sdlc/skills/commit/SKILL.md`, `plugins/sdlc/skills/ship/reference.md` | skill | the ignore file in `itemPaths` |
| `docs/` | doc | no manual setup step after an update |

Cost: the first session in an older project leaves one changed file in the worktree, also on the default branch. When another person committed the same rules first, `git pull` refuses until the person runs `git restore .sdlc-v2/.gitignore`.
