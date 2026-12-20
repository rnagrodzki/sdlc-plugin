---
name: dashboard
description: "Use this skill to open the local sdlc dashboard: one web page that shows the pipelines of every registered repo, their progress, session activity, and issues. --status reports the server. --stop ends it. --no-open starts it without a browser. Arguments: [--status | --stop | --no-open]. Triggers on: dashboard, open dashboard, pipeline dashboard, show pipelines, stop dashboard."
user-invocable: true
argument-hint: "[--status | --stop | --no-open]"
model: sonnet
---

# Dashboard (SDLC)

The sdlc dashboard is one local web page that shows every registered repo's
pipeline state, session activity, issues, preplan topic files (Preplans
tab, and the Preplans box on the Activity tab), research files (Research tab,
and the Research box on the Activity tab), and stats (Stats tab), without switching sessions or terminals. This skill starts it, reports on it, or stops it through the
`dashboard` MCP tool. Run with no argument in a T3 Code thread, it opens a T3 preview tab in place of the browser.

The page can also change files. It has no undo for any change. It shows and changes the item files of the main worktree only. An item that a run writes in a linked worktree shows on the page after the branch merges. When the user asks to recover from a wrong change, use this table:

| Page control | The server changes | Recovery |
|---|---|---|
| Archive a run | moves the run files to `.sdlc-v2/run-archive/` and deletes its working files | The moved files stay in `.sdlc-v2/run-archive/` |
| Clear cache | deletes rotated evidence files older than 30 minutes, reports of runs that no longer exist, and the `sdlc-*` folders of `.sdlc-v2/scratch/` older than 24 hours, except `sdlc-explore-*` folders (the `gc` sweep of state removes those). It also empties the server log | None |
| Delete a preplan topic file | deletes `.sdlc-v2/preplan/<slug>.md` | None |
| Edit the text or priority of an item | rewrites one item file in `.sdlc-v2/items/` of the main worktree. The page makes no commit. | Edit the item again on the page |
| Delete one item (a deferred item or a learning) | deletes the item files of its group in `.sdlc-v2/items/` of the main worktree. The page makes no commit. | Restore the files with `git restore` when a commit holds them |
| Delete many items | deletes the item files of each selected group in `.sdlc-v2/items/` of the main worktree. The page makes no commit. A file that the server cannot delete stays, and the page shows the cause | Restore the files with `git restore` when a commit holds them |
| Set a preplan status | rewrites the `**Status:**` line of `.sdlc-v2/preplan/<slug>.md` | Set the old status again on the page |
| Delete History rows | rewrites `.sdlc-v2/history/runs.jsonl` | None |
| Dismiss a wait | deletes one record in `.sdlc-v2/evidence/attention/` | None needed. The session still waits for its answer |
| Save in the Setup tab | rewrites the changed keys in `.sdlc-v2/config.toml`, `.sdlc-v2/local.toml`, or the user file (`$SDLC_USER_CONFIG` when it is set, else `~/.sdlc/local.toml`). A save with Save to `All my projects` also removes each changed key from `.sdlc-v2/local.toml`. A save of the Version section also creates each missing CI script file. It does not change an existing CI script file. A guardrail change adds, rewrites or deletes one `[plan.guardrails.<id>]` or `[execute.guardrails.<id>]` table in `.sdlc-v2/config.toml` | Set the old value again on the page, with the old Save to choice. To get back a key that the save removed from `.sdlc-v2/local.toml`, set its old value again with Save to `This project`. Delete by hand each CI script file that the save result lists in `ciFiles`. Add a removed guardrail again with its old severity and description. Change a changed guardrail back to its old severity and description. Remove an added guardrail |
| Create config in the Setup tab | creates `.sdlc-v2/config.toml` and `.sdlc-v2/local.toml` from the templates, each one only when it is absent. It creates the folder `.sdlc-v2/runs/`, and adds or updates the sdlc block in `.sdlc-v2/.gitignore` and in the root `.gitignore`. It renames a leftover `.sdlc-v2/local.json` to `local.json.bak` when no `local.json.bak` exists | Delete by hand each config file that the Create result lists in `created`. Rename `local.json.bak` back to `local.json` only when the Create result lists that rename in `changed`. A `local.json.bak` from before Create is an older backup: keep it. The other changes can stay |

**Announce at start:** "I'm using dashboard (sdlc v{sdlc_version})." - extract the version from the `sdlc:` line in the session-start system-reminder. If no version is in context, omit the parenthetical.

**Communication style:** Follow the `sdlc communication style` block in session context for every explanation, status line, summary, and AskUserQuestion text in this skill.

---

## Step 1: Parse arguments

| Arguments | Mode |
|---|---|
| none | Ensure and open |
| `--no-open` | Ensure without opening |
| `--status` | Status |
| `--stop` | Stop |

Stop with a one-line usage message, `/sdlc:dashboard [--status | --stop | --no-open]`, when more than one of these flags is given, or when any other argument appears. Do not call any tool first.

## Step 2: Call the tool and print the message

Make exactly one `dashboard` tool call, from the mode found in Step 1:

| Arguments | Tool call | Message |
|---|---|---|
| none | `dashboard({action:"ensure", open:true})` | `Dashboard: <url>`. When the tool returns `previewUrl`, print nothing here and run Step 3 |
| `--no-open` | `dashboard({action:"ensure", open:false})` | `Dashboard: <url>` |
| `--status` | `dashboard({action:"status"})` | the tool's `summary` |
| `--stop` | `dashboard({action:"stop"})` | the tool's `summary` |
| tool error | none | print the `## Do this` text as it is, then stop |

`<url>` is the tool's `url` field. `--no-open`, `--status` and `--stop` never return `previewUrl`. Step 3 does not run for these modes.

## Step 3: Open the T3 preview tab

Run this step only when the mode is `none` and the `dashboard` call returned `previewUrl`. In any other case, skip it.

1. Load the tool with ToolSearch: `select:mcp__t3-code__preview_open`.
2. Call `mcp__t3-code__preview_open({ url: "<previewUrl>" })`.
3. Print the result:

| Result | Print |
|---|---|
| Tab opened | `Dashboard: <previewUrl> (T3 preview tab)` |
| Tab failed, or the tool is absent | `Dashboard: <previewUrl>`, then `Warning: T3 preview tab did not open — <reason>.` |

`<previewUrl>` is the tool's `previewUrl` field. A failed tab is a warning, never an error. End the skill after the print, with no error. A second run of this step is safe: `ensure` starts no second server, and `preview_open` opens the same address again.

### Every exit state

- **Started** — the first `ensure` call on this machine (or after a version or port change): the tool returns `Started:true`. Print `Dashboard: <url>`, or run Step 3 when `previewUrl` is set.
- **Already active** — `ensure` finds a server of the current version already listening: the tool returns `Started:false`, `Running:true`. No second server starts. Print the same `Dashboard: <url>`, or run Step 3 when `previewUrl` is set — the message does not change between this case and "started", only the tool's `started` field does.
- **Stopped** — `--stop` succeeds and the server is down. Print the tool's `summary` (it reports the server as not running, with its last known address). If the tool's `running` field is still `true` (the server did not stop within its wait window), also print the tool's `next` line, which says to check the server's log and try again.
- **Status** — `--status` reports the server's current state. Print the tool's `summary` (running, with its URL, pid and version, or not running).
- **T3, tab opened** — tool calls: `dashboard`, `preview_open`. Print `Dashboard: <previewUrl> (T3 preview tab)`.
- **T3, tab failed or tool absent** — tool calls: `dashboard`, then `preview_open` or none. Print `Dashboard: <previewUrl>` and `Warning: T3 preview tab did not open — <reason>.`
- **Error** — any `dashboard` tool error, from any mode. Print the error's `## Do this` text exactly as it is, with no paraphrase, and stop. Make no other call and do not retry. A failed `preview_open` call is not this exit: it is a warning (Step 3, "T3, tab failed or tool absent").

---

## Rules

- This skill makes one dashboard call and at most one mcp__t3-code__preview_open call. It starts no sub-agents.
- It is safe to run twice: `ensure` is idempotent, so running it again with a server already active returns the same URL instead of starting a second server.
- Never paraphrase a tool error's `## Do this` text. Print it exactly as it is.

Related: [`docs/dashboard.md`](../../../../docs/dashboard.md) — how the dashboard server, registry, and web page fit together.
