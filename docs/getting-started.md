# Getting started

This is the onboarding path: install the plugin, set up a project, and learn
which command to run at each stage of a change. For how the plugin works
internally (launcher, binary cache, tool list, config schema), see
[`README.md`](../README.md). For a step-by-step verification checklist after
install, see [`smoke-test.md`](internal/smoke-test.md).

## Prerequisites

- Claude Code with plugin marketplace support.
- `git`.
- [GitHub CLI](https://cli.github.com/) (`gh`), authenticated (`gh auth
  status`). Required by `pr`, `ship`, `received-review`, `verify-pipeline`,
  and link validation — these shell out to `gh` directly. `openspec-save`
  also needs it, because it runs the `pr` skill.
- The [OpenSpec CLI](https://github.com/Fission-AI/OpenSpec)
  (`npm i -g @fission-ai/openspec`), only if you use OpenSpec: `plan` with
  **Create OpenSpec change**, `openspec-save`, and the OpenSpec steps of `ship`.
- A Jira/Atlassian MCP connection, only if you plan to use `jira`.
  Everything else works without it.

## 1. Install the plugin

Pick one of three routes. In each, the skill files, `plugin.json` and the
binary name one version. Install from one marketplace at a time: with both
copies installed, both stay enabled and one copy's hooks are dropped. Each
switch below uninstalls the other copy first.

| Route | Skill files from | Binary the launcher fetches |
|---|---|---|
| Stable channel | branch `stable` | release `v<plugin.json version>` |
| RC channel | branch `rc` | pre-release `v<X.Y.Z-rcN>` |
| Local development | your checkout | the `task deploy` build |

### Stable channel

```
/plugin marketplace add rnagrodzki/sdlc-plugin
/plugin install sdlc@sdlc-plugin
/reload-plugins
```

To update: run `/plugin marketplace update`, then `claude plugin update sdlc`,
then `/reload-plugins`.

### RC channel

For testers of release candidates. Coming from stable, uninstall it first:

```
/plugin uninstall sdlc@sdlc-plugin
/plugin marketplace add rnagrodzki/sdlc-plugin#rc-channel
/plugin install sdlc@sdlc-plugin-rc
/reload-plugins
```

Update the same way as stable. To go back to stable:

```
/plugin uninstall sdlc@sdlc-plugin-rc
/plugin marketplace remove sdlc-plugin-rc
/plugin install sdlc@sdlc-plugin
/reload-plugins
```

### Local development

For maintainers who load the plugin from a clone. Uninstall the stable or RC
copy first, then add the dev marketplace of the checkout. Full steps:
[`local-install.md`](local-install.md).

`/reload-plugins` is what makes Claude Code read `.mcp.json` and
`hooks/hooks.json`. Run it again after any future plugin update.

### What to expect on the first session

The plugin's logic lives in a compiled Go binary that gets downloaded and
cached on first use — nothing is bundled in the plugin install itself. On a
cold cache:

- Hooks (including the `sdlc: v<binary> (plugin v<plugin.json>, commit <hash>,
  built <time>) (<N> skills loaded)` SessionStart banner) may print nothing on this very first
  session. Hooks run under a short (~1s) timeout and fail open rather than
  wait on a download. `<hash>`/`<time>` come from the binary's build info
  (embedded at release build time, or read from Go's VCS stamping on a plain
  `go build`) and default to `dev`/`unknown` when neither is available.
- The first tool call, or `/reload-plugins` itself, opens the MCP connection,
  which has a longer budget (60s) and actually completes the download.

If the banner doesn't show up, don't treat it as broken — run `/clear` (or
start a new session) after the first tool call or reload, and it will appear.
Full detail: `README.md` → "First-run binary fetch".

The two versions in the banner match on a healthy install. When they differ,
a second line follows the banner:

```
sdlc: binary v<X> does not match plugin v<Y> — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session
```

If the launcher fetches a binary that names another version than
`plugin.json`, it refuses to cache it and prints `downloaded binary reports
version <X>, plugin.json says <Y>; refusing to cache it`. Update the plugin
as the banner line says. See `README.md` → Troubleshooting.

## 2. Set up a project

Run `/sdlc:setup` first in each repository. A second run is safe: run it again at any time to change a section.

### Order of the steps on a fresh repo

1. Install the plugin (section 1).
2. Run `/sdlc:setup` in the repo. It creates `.sdlc-v2/config.toml`, `.sdlc-v2/local.toml` and `.sdlc-v2/runs/`, and adds the sdlc block to `.sdlc-v2/.gitignore` and to the root `.gitignore`.
3. In the main worktree, with no old config to migrate, answer the Setup tab question. `/sdlc:setup` asks it before the section menu, for a new config and for an existing config. `Setup tab` opens the [dashboard Setup tab](dashboard.md#setup-tab) for the form sections, in a T3 preview tab when you work in a T3 Code thread. `Dialogue` asks each field here.
4. Select the sections in the menu. After a `Setup tab` answer, the menu lists only the sections that need the assistant.
5. `/sdlc:setup` asks the sections that need the assistant. It then prints the summary and a pointer: after a `Setup tab` answer, the address to save the form sections; else the Setup tab address when the dashboard runs, or `/sdlc:dashboard`.

### Two start points

| Start | First action | Then |
|---|---|---|
| Skill first | `/sdlc:setup` | the Setup tab for the form sections |
| Tab first | **Create config** in the Setup tab | `/sdlc:setup` for the sections that need the assistant |

Both files are written verbatim from browsable, fully-commented template
files shipped with the plugin at `plugins/sdlc/templates/config.toml` and
`plugins/sdlc/templates/local.toml` — read them directly to preview the
whole config shape before running `/sdlc:setup`.

To add fixed actions that run after a ship step, after a ship run, or after
a skill, see [Follow-up instructions](./instructions.md). `/sdlc:setup` does not
write that section: use the Setup tab of the dashboard, or edit the files.

### Who changes each section

The Setup tab shows the 11 form sections (50 fields) in its form. The other 9 sections have no form fields. Of these 9 sections, the Setup tab changes only the guardrails of `plan-guardrails` and `execution-guardrails`. It also edits the `[instructions]` lists, which are not a setup section. Only `/sdlc:setup` changes the rest of them, and only `/sdlc:setup` scans the code for guardrails.

<!-- setup-owner-table:start -->

| Section | Changed by |
|---|---|
| `version` | Setup tab and `/sdlc:setup` |
| `ship` | Setup tab and `/sdlc:setup` |
| `jira` | Setup tab and `/sdlc:setup` |
| `review` | Setup tab and `/sdlc:setup` |
| `received-review` | Setup tab and `/sdlc:setup` |
| `commit` | `/sdlc:setup` only |
| `pr` | `/sdlc:setup` only |
| `pr-release` | Setup tab and `/sdlc:setup` |
| `github` | Setup tab and `/sdlc:setup` |
| `pr-labels` | `/sdlc:setup` only |
| `review-dimensions` | `/sdlc:setup` only |
| `pr-template` | `/sdlc:setup` only |
| `plan-template` | `/sdlc:setup` only |
| `communication-style` | Setup tab and `/sdlc:setup` |
| `plan-style` | Setup tab and `/sdlc:setup` |
| `plan-tasks` | Setup tab and `/sdlc:setup` |
| `plan-guardrails` | `/sdlc:setup` only |
| `execution-guardrails` | `/sdlc:setup` only |
| `openspec-block` | `/sdlc:setup` only |
| `automation` | Setup tab and `/sdlc:setup` |

<!-- setup-owner-table:end -->

In the table, `/sdlc:setup` only means that the Setup tab has no form fields for the section. The Setup tab still lists, adds, edits and removes the guardrails of `plan-guardrails` and `execution-guardrails`. See [Guardrail sections](dashboard.md#guardrail-sections). Only `/sdlc:setup` scans the code and proposes guardrails.

### User-level personal settings
Put values that you want in every project in `~/.sdlc/local.toml` (or the path in `SDLC_USER_CONFIG`).
The file uses the same sections as `.sdlc-v2/local.toml`.
Order: built-in default < `~/.sdlc/local.toml` < `.sdlc-v2/local.toml` < command flags.
Tables merge key by key. A list in the project file replaces the user list.
The template writes every `[ship]` key as a commented example, so a new project uses the built-in defaults or your user file.

If the repo already has SDLC config from the old Node-based plugin
(markers like `.claude/sdlc.json`, `.sdlc/jira-config.json`,
`.sdlc/review.json`), any skill that needs config will tell you to migrate
instead. Run:

```
/sdlc:setup --migrate
```

Don't run plain `/sdlc:setup` on a project you're not sure about — if it
turns out to have legacy config, a skill will tell you so and name
`--migrate` explicitly; you don't need to guess in advance.

## 3. The day-to-day workflow

Each stage of a change maps to one skill. Run them in order, or let
`ship` chain several of them for you.

| Stage | Skill | When to use it |
|---|---|---|
| Preplan | [`/preplan`](skills/preplan.md) | Shape an idea into a topic file, with each proposal checked against the plan guardrails. Pass the file to `/plan`, not to `/ship` or `/execute`: both stop on it. |
| Research (optional) | [`/research`](skills/research.md) | Optional: answer a question about outside facts with a research file that the tool checks. `/preplan` and `/plan` can call it. |
| Check requirements (optional) | [`/verify-requirements`](skills/verify-requirements.md) | Optional, before `/plan`: find gaps and conflicts in a topic file, a file, a Jira ticket or a GitHub issue, with no dialogue. |
| Plan | `/plan` | Turn a requirement, spec, or description into a task-decomposed implementation plan. |
| Save the spec | `/openspec-save <plan-file>` | After `/plan` staged an OpenSpec change, save it as its own branch, commit, and PR. Merge that PR first, then run `/ship` on a new branch from the default branch. |
| Execute | `/execute <plan-file>` | Implement a plan file wave by wave, with per-wave verification. |
| Commit | `/commit` | Generate a commit message from the staged diff and commit history, then commit tracked changes plus staged files (untracked files stay out). |
| Review | `/review` | Multi-dimension code review (security, performance, docs, etc.) of the current diff. |
| Respond to review | `/received-review` | Work through reviewer or CI feedback on an open PR. |
| Open a PR | `/pr` | Generate a PR description from commits/diff and open it via `gh`; also diagnoses version state (source, divergence, recommended next bump) when a version config is set. |
| Verify CI | `/verify-pipeline --pr <N>` | Diagnose and optionally fix a failing CI run on a PR. |
| Jira | `/jira` | Create, read, or update Jira issues linked to the work. |
| After a failure | `/harden` | Propose guardrail changes so the same pipeline failure can't recur. |
| After a run | `/deferred` | Triage findings that were saved but not fixed — review findings and issue drafts earlier runs recorded and left open. |
| Look back | [`/stats`](skills/stats.md) | See item, skill-use, phase-time and issue numbers for all registered repos on the Stats tab of the dashboard. |

For detailed documentation on each skill (flags, examples, tips), see the
[Skill Reference](skills/README.md).

For the full end-to-end flow instead of running each stage by hand:

```
/ship
```

runs execute → commit → review → PR as one pipeline. Optional steps
add OpenSpec checks, harden, CI verification and a remote review wait.

It accepts `--resume` to pick back up from a saved state file if
interrupted.

### Integration branch

Set `[git] baseBranch = "develop"` in `.sdlc-v2/config.toml` when you
integrate on a branch other than the repository default. Execute, ship, pr,
review and commit use it. An explicit `--base` flag on `pr` or `review`
still wins; `execute`, `ship`, and `commit` have no `--base` flag and always
use the resolved value.

Leave it unset (the default, `""`) and each of those skills falls back to the
repository's own default branch instead.

### Linked worktrees

When a skill runs from a git worktree other than the main one, a
session-start hook symlinks the run-generated parts of `.sdlc-v2/` into the
linked worktree, so they stay visible and live without a new session:

- `runs`
- `reports`
- `history`
- `evidence`
- `learnings`
- `reviews`
- `state`
- `timings.json`
- `preplan`
- `run-archive`
- `openspec-staging`

`.sdlc-v2/config.toml` is never linked or symlinked — each worktree keeps its
own real config file.

At each session start the hook also checks the state links. A state link is
`.sdlc-v2/<name>`, where `<name>` is one of the names in the list above.
`<main worktree>` is the path of the main worktree. A broken link is a link
whose target does not exist.

In a linked worktree, the hook does these steps:

- It creates a missing state link as a link to `<main worktree>/.sdlc-v2/<name>`.
- It replaces a broken state link that points to another path with a link to `<main worktree>/.sdlc-v2/<name>`. For example, a `.sdlc-v2/run-archive` link to a deleted worktree becomes a link to `<main worktree>/.sdlc-v2/run-archive`.
- It keeps a state link to another path that exists, and prints a note.
- It creates the folder `<main worktree>/.sdlc-v2/<name>` when it is missing. It does this for each name in the list except `timings.json`. `timings.json` is a file, and a run writes it later.
- When `<main worktree>/.sdlc-v2/<name>` is itself a broken link, it prints a note that tells you to start a session in the main worktree.

In the main worktree, the hook never removes a real file or a real folder. It
does these steps for each state link:

- It removes a broken state link when the target of the state link ends in `.sdlc-v2/<name>`. The next write creates a real folder.
- It keeps each other state link, and prints a note. This includes a link to a path that exists, a broken link to another path, and a link loop.

Two operations stop at a broken link:

- An archive from the dashboard stops with `ARCHIVE_FAILED` when `.sdlc-v2/run-archive`, or a folder above it, is a broken link. See [Archive a run](dashboard.md#archive-a-run).
- `/sdlc:preplan` stops in the `plan_support` action `preplan_context` when `.sdlc-v2/preplan`, or a folder above it, is a broken link. It also stops when the topic file (`YYYY-MM-DD-<slug>.md`, or `<slug>.md` for a file from before dated names) is a broken link.

For a broken folder link, the error says:
`<link> is a link to <target>, which does not exist. Start a new session so the session-start hook repairs the link, or run: mkdir -p <target>`

For a broken topic file link, the error says:
`<link> is a link to <target>, which does not exist. Remove the link, then try again: rm <link>`

When the link is the first link of a chain, the first sentence is
`<link> resolves through links to <target>, which does not exist.`

The dashboard shows the two sentences in one message. `preplan_context`
puts the first sentence in the error message and the recovery sentence in the
suggestion.

To recover from a broken folder link:

- If the link is a state link in a linked worktree, start a new session in that worktree. If the session prints a note about the main worktree, start a session in the main worktree too.
- If the link is a state link in the main worktree and `<target>` ends in `.sdlc-v2/<name>`, start a new session in the main worktree.
- In all other cases, the hook keeps the link, so a new session does not repair it. Run `mkdir -p <target>`, or remove the link by hand: `rm <link>`.

## 4. Supervised vs. unattended

By default (`automation.mode: supervised` in `.sdlc-v2/local.toml`), every
pipeline step stops for your confirmation. Set `mode: unattended`, optionally
with per-step overrides in `automation.steps`, to let `ship`
run end-to-end without stopping. Field reference: `README.md`
→ "Automation config".

## Next steps

- Run through [`smoke-test.md`](internal/smoke-test.md) to confirm the install works
  end to end.
- [Skill Reference](skills/README.md) — detailed docs for every slash command.
- Hit an error? `README.md` → "Troubleshooting" covers launcher and
  MCP-registration failures.
