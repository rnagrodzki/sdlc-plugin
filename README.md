# sdlc-plugin

A Claude Code plugin that automates software development lifecycle workflows
(commit, version, PR, plan, review, ship, Jira sync) through an MCP server and
a set of session/tool-use hooks. The plugin itself is a small shell launcher;
the actual logic is a single compiled Go binary (`sdlc`) fetched on first use
and cached locally.

This repository is both the plugin and its own marketplace: marketplace name
`sdlc-plugin` (`.claude-plugin/marketplace.json`, repo root) lists one plugin,
`sdlc`, whose source lives at `plugins/sdlc/` on the branch `stable`
(`plugins/sdlc/.claude-plugin/plugin.json`). See [Install](#install) for the
RC channel and the local dev marketplace.

New to this plugin? See [`docs/getting-started.md`](docs/getting-started.md)
for install, project setup, and the day-to-day skill workflow. This README
covers how the plugin works internally.

**Website:** [rnagrodzki.github.io/sdlc-plugin](https://rnagrodzki.github.io/sdlc-plugin/) shows the product pages, the skill pages and the docs.

## Install

Three routes. In each one the skill files, `plugin.json` and the binary name
one version. Install from one marketplace at a time: with both copies
installed, both stay enabled and one copy's hooks are dropped. Each switch
below therefore uninstalls the other copy first.

| Route | Marketplace | Skill files from | Binary the launcher fetches |
|---|---|---|---|
| [Stable channel](#stable-channel) | `sdlc-plugin` | branch `stable` | release `v<plugin.json version>` |
| [RC channel](#rc-channel) | `sdlc-plugin-rc` | branch `rc` | pre-release `v<X.Y.Z-rcN>` |
| [Local development](#local-development) | `sdlc-plugin-dev` | the local checkout | the `task deploy` build |

### Stable channel

```
/plugin marketplace add rnagrodzki/sdlc-plugin
/plugin install sdlc@sdlc-plugin
/reload-plugins
```

Update to the newest final release:

```
/plugin marketplace update
claude plugin update sdlc
```

Then run `/reload-plugins` or re-open the session. The branch `stable` moves
only after the binaries of a final release are published.

### RC channel

For testers of release candidates. Coming from stable, uninstall it first:

```
/plugin uninstall sdlc@sdlc-plugin
/plugin marketplace add rnagrodzki/sdlc-plugin#rc-channel
/plugin install sdlc@sdlc-plugin-rc
/reload-plugins
```

The marketplace `sdlc-plugin-rc` sits on the branch `rc-channel` and points
the plugin at the branch `rc`. That branch moves after the binaries of each
RC (or final) release are published. Update with the same two commands as
stable.

Back to stable:

```
/plugin uninstall sdlc@sdlc-plugin-rc
/plugin marketplace remove sdlc-plugin-rc
/plugin install sdlc@sdlc-plugin
/reload-plugins
```

### Local development

For maintainers. The dev marketplace is `plugins/.claude-plugin/marketplace.json`
and loads `plugins/sdlc` from the checkout. Coming from stable or RC,
uninstall that copy first (`/plugin uninstall sdlc@sdlc-plugin` or
`/plugin uninstall sdlc@sdlc-plugin-rc`):

```
/plugin marketplace remove sdlc-plugin
/plugin marketplace add /abs/path/sdlc-plugin/plugins
/plugin install sdlc@sdlc-plugin-dev
task deploy
/reload-plugins
```

`task deploy` builds the binary and caches it for the launcher. Full detail:
[`docs/local-install.md`](docs/local-install.md).

### After install

Reload plugins so Claude Code picks up `plugins/sdlc/.mcp.json` and
`plugins/sdlc/hooks/hooks.json`:

```
/reload-plugins
```

Reload plugins (or restart the session) again any time `.mcp.json` or
`hooks/hooks.json` change, including a plugin update — neither file is
picked up mid-session without one.

The SessionStart banner names both versions. They match on a healthy install:

```
sdlc: v<binary> (plugin v<plugin.json>, commit <hash>, built <time>) (<N> skills loaded)
```

### First-run binary fetch

`plugins/sdlc/.mcp.json` and every entry in `plugins/sdlc/hooks/hooks.json`
invoke the same script, `plugins/sdlc/bin/sdlc-launcher.sh` (the only file
under `plugins/sdlc/bin/` checked into git — see `.gitignore`). On each
invocation the launcher:

1. Reads the plugin version from `plugins/sdlc/.claude-plugin/plugin.json`.
2. Looks for a cached binary at
   `${SDLC_CACHE_DIR:-$HOME/.sdlc-cache}/bin/sdlc-<version>-<os>-<arch>`.
3. If missing, takes an `mkdir`-based lock, downloads that asset plus
   `checksums.txt` from the `v<version>` GitHub Release of this repo,
   verifies the SHA-256 checksum, and makes the file executable.
4. Runs the downloaded binary with `version` and compares the answer with the
   plugin version. On a mismatch it caches nothing. On a match it atomically
   renames the file into the cache, then exec's it.

The launcher never blocks or hangs a Claude Code session: any transient
failure (offline, download error, checksum mismatch, version mismatch, lock
timeout) prints a one-line diagnostic to stderr and exits `0` ("fail open"),
so a hook simply degrades silently and the MCP connection retries on the next
attempt. The one exception is an unsupported OS/arch, which exits non-zero
since retrying can't help.

Timeout budgets differ by mode: hook invocations (`hook <name>`) get ~1s
connect/max-time budgets, since a hook runs inside Claude Code's own hook
timeout (3-10s, see `plugins/sdlc/hooks/hooks.json`) and must fail open fast rather than
attempt a real download. The MCP connect path (`mcp`) gets a 60s max-time /
65s lock timeout and is the path that actually completes a cold download.
**Practical effect:** on a cold cache, hooks (including the SessionStart
banner) may show nothing on the very first session — that's expected. Opening
the MCP connection (which `/reload-plugins` and any tool call trigger)
finishes the download; hooks work normally from the next session on.

All of the above is overridable via environment variables:
`SDLC_CACHE_DIR`, `SDLC_LAUNCHER_LOCK_TIMEOUT_S`,
`SDLC_LAUNCHER_CURL_CONNECT_TIMEOUT_S`, `SDLC_LAUNCHER_CURL_MAX_TIME_S`.

### Forcing a re-fetch

There is no re-fetch flag — the launcher only downloads when the cached
binary is absent. To force a fresh download (e.g. after a checksum failure,
or to pick up a new release under the same version), delete the cached
binary and let the next invocation re-fetch it:

```
rm ~/.sdlc-cache/bin/sdlc-<version>-<os>-<arch>
# or, to reset the whole cache (including any stale lock directories):
rm -rf ~/.sdlc-cache
```

`<version>` is the `version` field in `plugins/sdlc/.claude-plugin/plugin.json`; `<os>` is
`darwin`/`linux`; `<arch>` is `amd64`/`arm64`.

## Usage

### Tool surface

The MCP server (`sdlc mcp`) registers 36 tools across 18 groups (grepped from
`internal/tools/*.go`, wired in `cmd/sdlc/main.go`):

| Group | Tools |
|---|---|
| Commit | `commit_prepare`, `commit_apply` |
| Pull request | `pr_prepare`, `pr_apply` |
| Plan | `plan_prepare`, `plan_mark`, `plan_explore_prepare`, `plan_support` |
| Review | `review_prepare`, `received_review_prepare`, `received_review_verify` |
| Ship | `ship_prepare`, `ship_verify_side_effect`, `ship_state` |
| Execute state | `execute_state` |
| Jira | `jira` |
| Setup & migrate | `setup_prepare`, `setup_init`, `setup_write_sections`, `migrate` |
| Polling | `poll_await`, `verify_pipeline_classify` |
| Validation & links | `validate`, `links_validate`, `mcp_failure_record` |
| CI scaffolding | `scaffold_ci`, `verify_tag_ancestry` |
| Orchestrator | `prepare_orchestrator` |
| OpenSpec | `openspec_enrich`, `openspec_save` |
| Dimensions rendering | `dimensions_render_instructions` |
| Learnings | `learnings_log` |
| Instructions | `instructions_resolve` |
| Dashboard | `dashboard`, `dashboard_card` |
| Research | `research` |

These are consumed by the plugin's skills (under `plugins/sdlc/skills/`), not typically
called by name directly.

### Migrating a Node-era (pre-v5) project

Config is read from `.sdlc-v2/config.toml` (project) and `.sdlc-v2/local.toml`
(user-local, gitignored). Personal settings for every project go in
`~/.sdlc/local.toml` (or the path in `SDLC_USER_CONFIG`), and
`.sdlc-v2/local.toml` overrides it key by key. If any legacy pre-v5 marker
file is found —
`.claude/sdlc.json`, `.claude/version.json`, `.sdlc/jira-config.json`,
`.sdlc/ship-config.json`, `.sdlc/review.json`, `.claude/review.json`,
`.sdlc-v2/config.json` (a v0/JSON-era config left in the current data dir) —
any tool that needs config fails with an error naming the `migrate` tool
(`internal/config/config.go`, `detectLegacy`).

Ask Claude to run the `migrate` tool to move a project from the legacy
(Node-plugin era) layout to the current one. It takes one of two actions,
each independently, with an optional `dryRun`:

- `config` — schema-migrates the legacy config file(s) into `.sdlc-v2/config.toml`.
- `import` — non-destructively copies config, templates, jira-templates,
  learnings, and review-dimensions from the old plugin's data directory into
  the current one, skipping anything that already exists.

For a project that has never had any sdlc config (not a migration, a fresh
install), use `setup_init` instead — it scaffolds `.sdlc-v2/config.toml` and
`.sdlc-v2/local.toml` from scratch.

Git tracks only some entries of `.sdlc-v2/`. The managed block of
`.sdlc-v2/.gitignore` lists them:

| Entry in `.sdlc-v2/` | In git | Holds |
|---|---|---|
| `.gitignore` | yes | the managed ignore block |
| `config.toml` | yes | project config |
| `review-dimensions/` | yes | review rules |
| `items/` | yes, after `/sdlc:setup` | one file for each open deferred item and failure log entry |
| `history/`, `runs/` and the rest | no | run log and run state of this machine |

### Automation config

`.sdlc-v2/local.toml`'s `automation` section controls how much confirmation
pipeline steps require (`internal/config/config.go`):

- `mode` — `supervised` (default) or `unattended`.
- `reviewFixIterations` — max automatic review-fix loops (default 3).
- `reviewFixSeverityThreshold` — minimum severity that blocks ship without a
  fix (default `high`).
- `steps` — a per-step map overriding `mode` with `auto` or `confirm` for an
  individual pipeline step; a per-step override always wins over `mode`.

`unattended` mode plus per-step `auto` overrides is what lets a pipeline run
end-to-end (commit → version → PR → ship) without stopping for confirmation
at each step; `supervised` is the safer default for interactive use.

## Development

- Go module at the repository root; entry point `cmd/sdlc/main.go` with
  subcommands `mcp`, `hook <name>`, `version`.
- `go build ./...` and `go vet ./...` must pass before committing.
- `Taskfile.yml` defines dev tasks; `task deploy` builds and installs the
  binary so `sdlc-launcher.sh` picks up a local build.
- `go test -tags integration ./...` runs the integration-tagged suite (see
  `.github/workflows/test.yml`, which runs on every PR).
- The launcher itself has no Go test — it's exercised by
  `internal/launcher/launcher_test.sh`, a bash harness that stubs `curl` on
  `PATH` to deterministically cover the happy path, checksum mismatch,
  network failure, warm-cache, and concurrent-invocation cases without any
  real network access.
- Releases are cut by `.goreleaser.yaml` (darwin/linux × amd64/arm64,
  `sdlc-<version>-<os>-<arch>` binaries, no archive format, plus a
  sha256sum-compatible `checksums.txt`), which `.github/workflows/release.yml`
  runs. That workflow starts only by a dispatch for a release tag: from
  `release-dispatch.yml` after a merge to main, or from the promote workflow. A
  pushed tag starts nothing (see [versioning](docs/versioning.md#release-workflow-automation)).
  `lefthook.yml` runs the same `go vet` + test steps as CI on `pre-push`.
- `site/` is the Astro project of the website. It builds the pages from
  `README.md`, `CHANGELOG.md` and `docs/**` (not `docs/internal/**`). It uses
  bun. `task site:install` installs the packages, `task site:dev` serves the
  site with live reload, `task site:test` runs the Node tests, and
  `task site:build` builds the site and checks its routes and links. These checks run only
  in `.github/workflows/site.yml`; `lefthook.yml` does not run them. The
  `version` of each entry in `site/src/data/assets.json` and
  `site/src/data/step-times.json` must not be older than the newest minor
  release in `CHANGELOG.md`. Page style rules:
  [`docs/internal/skill-page-style.md`](docs/internal/skill-page-style.md).
  Design reference: [`docs/internal/site-design/`](docs/internal/site-design/README.md).

## Troubleshooting

**"sdlc binary not ready — run any sdlc tool or re-open session" keeps
appearing.** The launcher failed open. Check the preceding
`sdlc-launcher: ...` diagnostic line on stderr:

- `download failed: <url>` — offline, or no GitHub Release exists yet for
  the version in `plugins/sdlc/.claude-plugin/plugin.json`. Confirm a release tagged
  `v<version>` exists at `https://github.com/rnagrodzki/sdlc-plugin/releases`
  and that its assets include `sdlc-<version>-<os>-<arch>` and
  `checksums.txt`.
- `checksum mismatch for ... — download aborted, nothing cached` — the
  downloaded binary didn't match `checksums.txt`. Nothing is cached in this
  case; just retry (transient network corruption) or re-check the release
  assets if it persists.
- `timed out waiting for fetch lock ...` — a previous launcher invocation
  was killed mid-download and left its lock directory behind (the
  `mkdir`-based lock has no liveness check, by design — see the comment in
  `plugins/sdlc/bin/sdlc-launcher.sh`). Remove it manually:
  `rmdir ~/.sdlc-cache/bin/.fetch-<version>.lock`.
- `downloaded binary reports version <X>, plugin.json says <Y>; refusing to
  cache it` — the launcher ran the downloaded binary before caching it, and
  the binary names another version than `plugin.json`. Nothing is cached and
  the file is deleted. The release asset or the skill files are wrong. Update
  the plugin (`/plugin marketplace update`, then `claude plugin update sdlc`)
  and re-open the session. If it persists, the release for that version
  carries a wrong build: file an issue.
- `cached binary missing or not executable: <path>` or `unsupported OS/arch`
  — see "Forcing a re-fetch" above, or file an issue if your platform isn't
  `darwin`/`linux` × `amd64`/`arm64`.

**Banner warning `sdlc: binary v<X> does not match plugin v<Y>`.** The
binary that runs and the skill files name different versions. Run
`/plugin marketplace update`, then `claude plugin update sdlc`, then re-open
the session. On the local development route, run `task deploy` instead.

**Tools don't show up / MCP server doesn't respond.** Run `/reload-plugins`.
`plugins/sdlc/.mcp.json` and `plugins/sdlc/hooks/hooks.json` are only read on
plugin load or explicit reload, not on every message.

**No SessionStart banner on a brand-new install.** Expected on a cold cache
— see "First-run binary fetch" above. Trigger a fresh SessionStart with
`/clear` (matcher is `startup|clear|compact`, `plugins/sdlc/hooks/hooks.json`)
once the first MCP connection has completed the download.

**Legacy config error naming `migrate`.** See "Migrating a Node-era
project" above.
