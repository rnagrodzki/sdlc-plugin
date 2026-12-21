# Manual smoke test

Run this after installing the plugin (or after any launcher/hook/`.mcp.json`
change) to confirm the plugin actually works end to end. Every step is
manual — there is no automated harness for this flow. Do the steps in order;
step 3 is what completes the cold-cache binary download, and steps 4-5
depend on it having finished.

Prerequisite: a real GitHub Release tagged `v<version>` (matching
`plugins/sdlc/.claude-plugin/plugin.json`) must exist at
`https://github.com/rnagrodzki/sdlc-plugin/releases`, with assets
`sdlc-<version>-<os>-<arch>` and `checksums.txt` — the launcher cannot
download a binary that was never released. Check this first if any step
below fails with "binary not ready".

## 1. Install

Run the route under test. Uninstall any other copy first: with two copies
installed, both stay enabled and one copy's hooks are dropped.

Stable channel:

```
/plugin marketplace add rnagrodzki/sdlc-plugin
/plugin install sdlc@sdlc-plugin
```

RC channel (uninstall the stable copy first, `/plugin uninstall sdlc@sdlc-plugin`):

```
/plugin marketplace add rnagrodzki/sdlc-plugin#rc-channel
/plugin install sdlc@sdlc-plugin-rc
```

Local development (uninstall the stable or RC copy first, then run
`/plugin marketplace remove sdlc-plugin`):

```
/plugin marketplace add /abs/path/sdlc-plugin/plugins
/plugin install sdlc@sdlc-plugin-dev
task deploy
```

Expect: no error from any command. Skill files come from branch `stable`,
branch `rc`, or the checkout. The binary is release `v<plugin.json version>`,
pre-release `v<X.Y.Z-rcN>`, or the `task deploy` build.

## 2. Reload plugins

```
/reload-plugins
```

Expect: no error. This is what makes Claude Code read `.mcp.json` and
`hooks/hooks.json`.

## 3. Verify tools are registered

Ask Claude something that requires listing available tools (e.g. "what MCP
tools do you have from the sdlc plugin?"), or check your client's MCP/tool
inspector if it has one.

Expect: tools prefixed `mcp__plugin_sdlc_sdlc__`, e.g.
`mcp__plugin_sdlc_sdlc__commit_prepare`, `mcp__plugin_sdlc_sdlc__pr_prepare`.
36 tools total (see README "Tool surface" table for the full list).

If no tools appear: this is the step that triggers the cold-cache binary
download (the MCP connect path has a 60s budget, unlike hooks). Wait a few
seconds and retry. If it still fails, check stderr for a
`sdlc-launcher: ...` line and see `README.md` → Troubleshooting.

## 4. One full commit flow

In a repo with an uncommitted change, ask Claude to commit it using the sdlc
commit flow (e.g. "commit this using sdlc" or invoke the `commit`
skill if installed).

Expect:
- `commit_prepare` runs and returns a manifest / diff summary.
- A commit message is produced and a real `git commit` happens.
- `git log -1` shows the new commit with the expected message.

Push check: on a feature branch with an `origin` remote, run
`/sdlc:commit --push` with an uncommitted change.

Expect:
- The commit lands, and the output has no push warning.
- `git status -sb` shows the branch even with `origin` (no `ahead` count).

## 5. One hook firing (SessionStart banner)

Hooks fire in the background of a normal session; the easiest one to
observe directly is SessionStart.

- If step 3 already completed the binary download, start a new session (or
  run `/clear`, matcher `startup|clear|compact` in `hooks/hooks.json`).
- Expect additional context injected at session start starting with
  `sdlc: v<binary> (plugin v<plugin.json>, commit <hash>, built <time>) (<N> skills loaded)`.
  Both versions are equal. If they differ, a line
  `sdlc: binary v<X> does not match plugin v<Y> — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session`
  follows: record it as a failure.

If nothing appears on the very first session after install: expected on a
cold cache (see README → "First-run binary fetch"). Do step 3 first, then
retry this step with `/clear`.

## 6. OpenSpec plan → ship

- [ ] `/sdlc:plan` in plan mode → **Create OpenSpec change** → approve
- [ ] only the plan file and `.sdlc-v2/openspec-staging/<name>/` of the main worktree exist; `git status` clean
- [ ] `/sdlc:ship --plan <file>` → `openspec/changes/<name>/` committed, validated, archived
- [ ] `.sdlc-v2/reports/ship-<runId>-report.md` has `## Planning` and `## Timeline`
- [ ] `.sdlc-v2/runs/plan-*.json` for this plan is gone after ship
- [ ] instruction check: add `[[instructions.ship]]` with `text = "Print the PR number."` to `.sdlc-v2/local.toml` (no other `ship` instruction in `.sdlc-v2/config.toml`), then run ship → the summary has `Ship instructions: 1 total, 1 done, 0 failed, 0 not run.`

## 7. Linked worktree state

- [ ] `git worktree add ../wt -b smoke` → start a session in `../wt`
- [ ] `.sdlc-v2/runs` is a symlink to the main worktree; live run files visible
- [ ] `git status --porcelain` empty
- [ ] precondition: in the main worktree, `.sdlc-v2/run-archive/` exists and `ls -A .sdlc-v2/run-archive` prints nothing; if it holds archives, use a scratch clone, or skip the next four items
- [ ] in the main worktree, `rmdir .sdlc-v2/run-archive` (`rmdir` refuses a folder that is not empty, so no archive is lost)
- [ ] start a session in `../wt`
- [ ] in the main worktree, `.sdlc-v2/run-archive/` exists again
- [ ] `ls ../wt/.sdlc-v2/run-archive` succeeds (the link resolves)
- [ ] `.sdlc-v2/openspec-staging` in `../wt` is a symlink to `.sdlc-v2/openspec-staging` of the main worktree

## Channel force-move check

Run this after a release moves the branch `stable` or `rc` by force, and
before the next release relies on it. Install the matching channel (step 1)
on an older version, run `/plugin marketplace update` and
`claude plugin update sdlc`, then start a session (step 5). Add one row per
check.

| Date | Channel | From | To | Updated by `claude plugin update sdlc` | Banner versions equal |
|---|---|---|---|---|---|

## Pass criteria

All seven steps produce their expected result with no unhandled error. A
step failing with a `sdlc-launcher: ...` fail-open diagnostic on stderr is a
launcher/release problem, not a hook or tool-registration bug — resolve it
per `README.md` → Troubleshooting before treating any later step as a real
failure.
