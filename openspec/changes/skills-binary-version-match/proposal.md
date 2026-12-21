# Proposal

## Why

- Problem: skill files, `plugin.json` and the MCP binary can name different versions. Stable users can get RC skill files from `main`.
- Evidence: the v0.7.0 release binary prints `sdlc v0.6.7`, because the tag sits on a commit whose `plugin.json` says `0.6.7`. Issues #22 and #48.
- Why now: v0.7.0, the current release, ships this mismatch.

## What Changes

| Area | Before | After |
|---|---|---|
| Release tag | sits on the merge commit or the bump commit. The tree can name another version | sits on a release commit whose version file names the tag version (switch `version.versionFile.releaseCommit`) |
| Stable install | marketplace entry reads `./plugins/sdlc` from `main` HEAD | marketplace entry reads `plugins/sdlc` from protected branch `stable` through a `git-subdir` source |
| RC install | no route. RC files reach users only through `main` | marketplace `sdlc-plugin-rc` on branch `rc-channel` reads branch `rc` |
| Local dev install | through the root marketplace | dev marketplace `sdlc-plugin-dev` at `plugins/.claude-plugin/marketplace.json` |
| RC binaries | no GitHub release for an RC tag | GitHub pre-release with `sdlc-X.Y.Z-rcN-<os>-<arch>` assets and `checksums.txt` |
| Release dispatch | reads `main` HEAD, drops RC tags | dispatches the RC or final tag that the run made (`head_sha` or its child) |
| Branch moves | none | `release.yml` moves `rc`, and `stable` for a final tag, after goreleaser publishes |
| Release cleanup | one pool of 10 releases | 10 stable releases, RCs of promoted series deleted, 5 RCs of open series |
| Launcher | caches any downloaded binary | refuses to cache a binary whose version differs from `plugin.json` |
| Session banner | binary version only | binary and `plugin.json` versions, one warning line on a mismatch |
| Discovery PD4 | string marketplace source only | also a `git-subdir` object source with a relative path |

Stable install after the change, new and changed steps marked:

```mermaid
flowchart LR
  U[User runs /plugin install sdlc@sdlc-plugin] --> M[Marketplace entry: git-subdir, ref stable]:::changed
  M --> F[Copies plugins/sdlc from branch stable]:::changed
  F --> L[Launcher downloads binary v plugin.json version]
  L --> C{Binary version equals plugin.json?}:::new
  C -- yes --> R[Cache and run]
  C -- no --> X[Refuse to cache, print reason]:::new
  R --> B[Banner prints both versions]:::changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff
```

## Capabilities

### New Capabilities

- `release-commits`: release commits per tag, the source-commit trailer and the chain rule.
- `release-channels`: stable, RC and dev install routes, RC pre-releases, dispatch, branch moves and cleanup.
- `launcher-version-check`: the launcher compares a downloaded binary with `plugin.json` before it caches it.
- `session-start-version-banner`: the session-start banner shows both versions and warns on a mismatch.

### Modified Capabilities

- `tool-verify-tag-ancestry`: a tag on a release commit is checked through its source commit.
- `release-ci-payloads`: script number 13, and a refused `releaseCommit` pair before the releases-off check.
- `releases-off`: a config with releases off is not valid when `releaseCommit` is `true`.
- `skill-setup`: the version routes ask or clear `releaseCommit`.
- `tool-validate`: discovery PD4 accepts a `git-subdir` object source.
- `tool-setup-write-sections`: a setup write refuses `releaseCommit = true` without both switches.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/config/config.go` | MCP tool | new key `version.versionFile.releaseCommit`, pair check |
| `plugins/sdlc/schemas/sdlc-config.schema.json` | schema | new key |
| `plugins/sdlc/templates/config.toml` | template | new key |
| `internal/setupmeta/sections.go`, `plugins/sdlc/skills/setup/SKILL.md` | skill | form field and routes |
| `internal/tools/setup_values.go` | MCP tool | pair check on write |
| `.github/scripts/release-on-main.cjs`, `.github/scripts/promote-release.cjs` and payload copies | CI | release commits, chain rule, script version 13 |
| `internal/tools/scaffold.go` | MCP tool | `verify_tag_ancestry` chain rule |
| `.github/scripts/release-tags.cjs`, `find-run-tag.cjs`, `move-channel-branches.cjs`, `release-cleanup.cjs` | CI | tag parser, dispatch lookup, branch moves, cleanup pools |
| `.github/workflows/release.yml`, `release-dispatch.yml`, `test.yml`, `.goreleaser.yaml` | CI | RC builds, dispatch, branch move job, launcher test |
| `plugins/sdlc/bin/sdlc-launcher.sh` | hook | version check after download |
| `internal/hooks/session_start.go` | hook | banner, root order, object source |
| `internal/discovery/discovery.go` | MCP tool | PD4 object source |
| `.claude-plugin/marketplace.json`, `plugins/.claude-plugin/marketplace.json`, `.sdlc-v2/config.toml` | template | stable entry, dev marketplace, switch on |
| `README.md`, `docs/`, `site/src/data/features.mjs` | doc | install routes, versioning, product page |
