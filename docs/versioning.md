# Versioning and Release Management

This guide explains how the SDLC plugin manages project versions, automates releases through CI, and gives you control over version bumps through PRs.

## Three Independent Release Paths

Versioning is configured in `.sdlc-v2/config.toml` under the `version` key. This is the config location the Go-side tool `pr_prepare` reads for its version diagnostics, along with the CI scripts (`scaffold_ci` scaffolds those CI workflow files and does not itself read or write this config). `pr_apply` does not read the version config.

A release is made of three independently toggleable paths, each carrying its own `enabled` flag:

| Path | What it does | Config sub-object |
|---|---|---|
| **tag** | Creates a git tag (and GitHub Release) at the release commit. | `version.tag` |
| **versionFile** | Bumps the version string inside a tracked file. | `version.versionFile` |
| **changelog** | Prepends a release entry to a changelog file. | `version.changelog` |

Each path is on or off independently — there is no single "mode" governing all three. A missing sub-object means that path is disabled; there is no ambiguous default. The three paths share only two things: the bump policy (`preRelease`, `preReleasePolicy`) and, for `versionFile`/`changelog`, a delivery `method` (`push` or `pr`) that controls how their writes land on the default branch. `tag` always pushes directly — it is never blocked by `method` or by the other two paths failing.

**`tag.enabled` and `versionFile.enabled` both `false`, with `changelog.enabled` not `true`, means that the repo makes no releases.** Write both values. A section where one of them is absent and no path is on is rejected. `changelog` alone is rejected too: it has nothing to determine a release version from. See [Repos with no release pipeline](#repos-with-no-release-pipeline).

**Which path determines the "current version"?** `versionFile.enabled` — not `tag.enabled` — decides where the current version is read from:
- `versionFile.enabled: true` — the current version comes from the configured file (`versionSource.type` is `"file"`).
- `versionFile.enabled: false` — the current version is derived from the highest semver git tag instead (`versionSource.type` is `"tag"`, `path` is empty). When no matching tags exist yet, the version defaults to `0.0.0`. When git cannot list the tags, the CI scripts stop with the git error. They do not use `0.0.0`.

This holds regardless of whether `tag.enabled` is true — a project can read its version from a file while never creating tags, or derive its version from tags while never writing a file.

### Example: file + tag + changelog, delivered via PR

```json
{
  "version": {
    "preReleasePolicy": "continue-rc",
    "method": "pr",
    "tag": {
      "enabled": true,
      "prefix": "v"
    },
    "versionFile": {
      "enabled": true,
      "path": "package.json",
      "fileType": "package.json"
    },
    "changelog": {
      "enabled": true,
      "file": "CHANGELOG.md"
    }
  }
}
```

### Example: tag-only, no version file, no changelog

```json
{
  "version": {
    "method": "push",
    "tag": {
      "enabled": true,
      "prefix": "v"
    }
  }
}
```

`versionFile` and `changelog` are simply omitted — both default to `{enabled: false}`.

**Supported `versionFile.fileType` values:**

| File | `fileType` value | How version is stored |
|---|---|---|
| `package.json` | `"package.json"` | `"version": "1.2.3"` JSON field |
| `plugin.json` | `"plugin.json"` | `"version": "1.2.3"` JSON field |
| `Cargo.toml` | `"cargo.toml"` | `version = "1.2.3"` under `[package]` |
| `pyproject.toml` | `"pyproject.toml"` | `version = "1.2.3"` under `[tool.poetry]` or `[project]` |
| `pubspec.yaml` | `"pubspec.yaml"` | `version: 1.2.3` top-level key |
| `VERSION` | `"version-file"` | Plain text, first line |

When `versionFile.enabled` is true and `versionFile.path` is omitted, the plugin auto-detects by probing the project root in the order listed above.

### Setup

Run `/setup` to auto-detect and configure versioning. The setup skill:
- Asks if the repo makes releases. The answer "no releases" turns off all three paths
- Probes for known version files (package.json, Cargo.toml, etc.)
- If found: proposes `versionFile.enabled: true` with the detected path and type, plus `tag.enabled: true`
- If none found: proposes `tag.enabled: true` with `tag.prefix: "v"` and `versionFile` left disabled

You can also write the config manually, or run `/setup --only version` to reconfigure just this section (also the required path to migrate an old flat-shape `version` section — see "Breaking Config Change" below).

### Config and State Location in Git Worktrees

`.sdlc-v2/` state and config are read from the **main** git worktree root,
never whichever worktree you happen to be running a command from (the one
exception — files that setup and `scaffold_ci` write — is listed under
"Files written to the active worktree" below). This matters for repos
that use linked worktrees (e.g. a bare anchor repo with one or more linked
checkouts): reading or writing `.sdlc-v2/` from the wrong worktree would
silently split config and pipeline state across checkouts.

Two failure modes are checked for and surfaced via
`validate({action: "worktree_anchoring"})`:

- **`WORKTREE_ANCHOR_BARE`** (error) — the resolved main worktree is itself
  a bare repository (no working tree). This should not happen — worktree
  resolution skips bare entries when scanning `git worktree list` — but is
  checked as a regression guard.
- **`WORKTREE_ANCHOR_MISMATCH`** (warning) — `.sdlc-v2/` exists under the
  active worktree but not the main one, meaning config/state reads and
  writes are currently split across worktrees.

The check's output also reports `mainRoot`, `activeRoot`, `isLinked`,
`isBare`, `stateDir`, and `stateDirOwner` (`"main"` or `"active"`) for
diagnosis.

#### Files written to the active worktree

`setup_init`, `setup_write_sections` and `scaffold_ci` write git-tracked
files into the worktree you run them from, so the change lands on your branch:

| File | Written under |
|---|---|
| `.sdlc-v2/config.toml` | active worktree |
| `.sdlc-v2/.gitignore`, `.gitignore` (managed blocks) | active worktree |
| `.sdlc-v2/plan-template.md`, `.sdlc-v2/pr-template.md` | active worktree |
| `.github/scripts/*`, `.github/workflows/*` | active worktree |
| `.sdlc-v2/local.toml`, `.sdlc-v2/runs/` | main worktree (gitignored, shared) |

Other tools still read `config.toml` from the main worktree, so a config
change made in a linked worktree takes effect after the branch merges.

## Breaking Config Change

The pre-redesign flat shape (top-level `mode`, string `versionFile`, `changelogMethod`, boolean `changelog`, `rcAutoContinue`, `ticketPrefix`) is not parsed — there is no backward-compatible parsing and no automatic migration. `release-on-main.cjs` fails with a hard error naming `/setup --only version` as the fix. The Go config reader also fails on it, but `pr_prepare` treats that failure as "no version config": it returns no version diagnostics (no `versionConfig`, `bumpOptions`, or `conventionalSummary`) and raises no error or warning. `pr_apply` does not read the version config, so it neither rejects nor detects the old shape. Run `/setup --only version` to migrate. `ticketPrefix` in particular is dropped entirely — no CI script ever read it, and there is no replacement field.

## How Releases Work

Releases are **never created during the ship pipeline**. Version diagnostics (release readiness, bump level, and notes) are computed during PR preparation and validation. Actual version bumps, tags, and changelog writes happen **post-merge via CI**.

When you run `/ship`, the resolved `[version]` config section is snapshotted into the pipeline's saved state file at flag-resolution time (for diagnosability, not because a release happens there) — see [`skills/ship.md`](skills/ship/state-and-trace.md#state-and-resolution-trace) for exactly what's recorded and how to read it back.

### Pre-Merge Safety: verify-release-intent

**You will never have a broken release after merge.** The `verify-release-intent.cjs` CI check runs on every PR event and catches all release problems before merge:

| Check | What it catches |
|---|---|
| Missing release notes markers | PR body edited/corrupted after `pr_apply` |
| Empty release notes | Label applied manually without writing notes |
| Level mismatch | Label says `release:minor` but marker says `patch` |
| Missing RC marker | RC label applied without `<!-- release-pre:rc -->` |
| Version file unreadable | Corrupt or missing version file (when `versionFile.enabled`) |
| Target tag already exists | Version already released — prevents duplicate releases |
| No version config | Label applied to a project without version config |

If any check fails, the PR CI status blocks merge (when branch protection requires it). All failures are reported together — one CI run shows every problem, not one at a time.

This check validates any combination of enabled paths. When `versionFile.enabled` is false, it reads the current version from git tags instead (same as `release-on-main.cjs` does post-merge) and computes the target tag to verify it does not already exist.

### The Release Flow

```
1. Developer runs /ship (or /pr)
2. PR skill analyzes conventional commits since last tag
3. PR skill suggests bump level (major/minor/patch)
4. PR skill creates PR with:
   - release:<level> label (e.g., release:minor); re-running pr_apply replaces any earlier release:* label
   - <!-- release-level:minor --> marker in PR body
   - <!-- release-notes-start/end --> markers with drafted notes under "## [Unreleased]" (no version number)
5. CI runs verify-release-intent.cjs on PR (pre-merge check)
6. PR is reviewed and merged
7. CI runs release-on-main.cjs on push to main (post-merge)
8. release-on-main.cjs runs 4 phases, tag creation never blocked by the others:

   PHASE 1 (read-only): find the merged PR, its release:* label, notes, and
     compute the bumped version.

   PHASE 2 (file writes — skipped entirely for RC releases):
     method "push": write the enabled versionFile/changelog files, commit
       "chore(release): <version>", push directly to main.
     method "pr": write the same files and commit locally (nothing pushed
       yet — phase 4 delivers it).
     Idempotent: a file write that produces no diff is treated as already
       up to date, not as a failure.

   PHASE 3 (tag — never blocked by phase 2 failures): if tag.enabled, tag
     the release commit from phase 2 (or, on re-run after a partial
     failure, a chore(release) commit already on origin, or the merge
     commit itself as last resort) and create a GitHub Release.

   PHASE 4 (PR delivery — only when method is "pr" and phase 2 wrote at
     least one file, skipped for RC): push the local commit from phase 2
     to a release/<tag> branch, open a PR labeled no-release, and enable
     auto-merge.

   Exit: every enabled path is attempted regardless of the others'
   outcome. Exit code is 0 only if every enabled path succeeded or was
   idempotently skipped; 1 if any failed.
```

### CI Workflows

Four CI scripts handle the release pipeline. All live under `.github/scripts/` and are scaffolded by running `scaffold_ci`:

| Script | Trigger | Purpose |
|---|---|---|
| `release-on-main.cjs` | push to main | Runs the 4-phase release flow above: file writes, tag (never blocked), and PR delivery |
| `verify-release-intent.cjs` | pull_request | Pre-merge check: validates release markers. Ends with code 0 and checks nothing when `[version]` turns releases off |
| `promote-release.cjs` | workflow_dispatch | Promotes RC to final release |
| `check-changelog.cjs` | push, pull_request | Push to main: fails if `changelog.enabled` and no changelog entry exists for the current version. PR: warns (never fails) if the changelog file was hand-edited on a feature branch |

Matching workflow files live under `.github/workflows/`.

**To scaffold CI workflows:** Configure the `version` section in `/setup` to create missing files. When `[version]` turns releases off, no missing file is created: see [Repos with no release pipeline](#repos-with-no-release-pipeline). When a CI script is outdated or missing, `/setup` lists it and asks before it updates it. You can also call `scaffold_ci` directly. Scaffolding also runs a read-only branch protection check against the repo's rulesets/classic protection and reports the result — see below.

**To update outdated CI scripts:** Run `/setup`. Step 3c asks before it updates a script that is `outdated` or `missing`. Or call `scaffold_ci({updateOutdated: true})` directly. It overwrites only scripts whose installed version is below the bundled version, migrates legacy `.js` files and creates missing files (no missing file when releases are off). Current files stay unchanged. Local edits in an overwritten script are lost; git keeps the old content of a committed file. The `force` input overwrites every existing file instead. Do not pass both inputs: the tool returns an error.

### Delivery Method (`method`)

Controls how the `versionFile` and `changelog` paths deliver their writes when either is enabled. Does not affect the `tag` path, which always pushes tags and creates GitHub Releases directly regardless of `method`.

| Value | Behavior |
|---|---|
| `"push"` (default) | Direct commit and push to main. Simple, but blocked by branch protection. |
| `"pr"` | Writes land on a single `release/<tag>` branch carrying both file writes, opened as a PR with auto-merge enabled. Works with branch protection. |
| `"push-with-secret"` (deprecated) | Alias for `"push"` — `release-on-main.cjs` and `promote-release.cjs` normalize it to `"push"` before running. The secret-name rewrite it used to gate is now independent of `method`; see "`push-with-secret` (deprecated)" below. |

There is no `"skip"` value — to skip a path entirely, disable it (`versionFile.enabled: false` / `changelog.enabled: false`) rather than routing its delivery through a no-op method.

Delivery runs after the tag and GitHub Release already exist (phase 3 above, when `tag.enabled`) and is always best-effort for the file-writing paths: a delivery failure is logged and reported in the final exit status, but never undoes a tag or release already created. See "Protected branches and rulesets" below for how `"push"` and `"pr"` behave under branch protection/rulesets, and for the token chain every scaffolded workflow uses.

## Protected branches and rulesets

### Why the default token fails

Every scaffolded release workflow (`release-on-main.yml`, `promote-release.yml`)
ends by pushing a release commit and/or a tag. On an
unprotected `main` that needs nothing special — the workflow's default
`secrets.GITHUB_TOKEN` pushes directly.

A GitHub ruleset or classic branch protection rule on `main` — or a tag
ruleset covering the release tag pattern — changes that. The default token
has no path around either kind of rule: it cannot receive an admin-override
on classic protection, and it cannot be added as a bypass actor on a
ruleset. Any push it makes to a protected ref is rejected with `GH013:
Repository rule violations` (classic protection instead returns a plain
permission error) — regardless of `version.method`, since even `"pr"` still
pushes the release tag directly when `tag.enabled` is true.

### How the workflows pick a token

`release-on-main.yml` and `promote-release.yml` both
resolve their push/`gh` credential through the same 3-way fallback chain,
tried in this order:

| Order | Source | Used when |
|---|---|---|
| 1 | App token (`steps.release-token.outputs.token`) | Repo variable `RELEASE_APP_CLIENT_ID` is set — a short-lived token is minted via `actions/create-github-app-token`, authenticated with secret `RELEASE_APP_PRIVATE_KEY` |
| 2 | `secrets.RELEASE_TOKEN` | No App token was minted, and repo secret `RELEASE_TOKEN` exists |
| 3 | `secrets.GITHUB_TOKEN` | Neither of the above — the workflow's own default token |

The same expression appears wherever a token is needed — the `checkout`
step's `token:` input and the release script's `GH_TOKEN` env var:

```yaml
token: ${{ steps.release-token.outputs.token || secrets.RELEASE_TOKEN || secrets.GITHUB_TOKEN }}
```

The App-token step (`id: release-token`) only runs when
`vars.RELEASE_APP_CLIENT_ID != ''`; with no App configured, the chain falls
straight from step 1 to step 2.

### Per-repo setup checklist

1. Check whether a ruleset or classic branch protection rule already covers
   `main`, and whether a tag ruleset covers your release tag pattern (e.g.
   `v*`). If neither exists, skip the rest of this checklist — the default
   token works as-is.
2. Choose one identity to authenticate release pushes: a GitHub App
   installed on this repo, or a fine-grained personal access token (PAT)
   belonging to a user whose role is exempt from the rule.
3. For a GitHub App: grant it `Contents`, `Pull requests`, and `Actions`
   read/write, install it on this repository, then set repo variable
   `RELEASE_APP_CLIENT_ID` and repo secret `RELEASE_APP_PRIVATE_KEY`. For a
   PAT: create a fine-grained PAT with the same scopes and store it as repo
   secret `RELEASE_TOKEN` (or another name, configured under
   `[version.pushAuth]` — see the deprecated section below).
4. Add that App, or the PAT-owning user, as a bypass actor on every ruleset
   that covers `main` and on every ruleset that covers your release tag
   pattern. Classic branch protection instead needs the automation identity
   exempted from the rule directly (an admin-override alone may not cover
   it).
5. Run `scaffold_ci` (or `/setup`, which asks before it updates outdated files) to install/refresh the workflows and
   their token chain, and check its `protection` report for what it still
   sees configured.
6. Trigger a real release, or dispatch **SDLC Promote Release**, and confirm
   the push and tag steps actually succeed in the run log — not just that
   the job finished.

### Recommended ruleset

Scope the ruleset to the default branch specifically, require the
release-relevant status check, and add your chosen bypass actor:

```json
{
  "name": "protect-main",
  "target": "branch",
  "enforcement": "active",
  "conditions": {
    "ref_name": { "include": ["~DEFAULT_BRANCH"], "exclude": [] }
  },
  "rules": [
    { "type": "deletion" },
    { "type": "non_fast_forward" },
    {
      "type": "required_status_checks",
      "parameters": {
        "required_status_checks": [{ "context": "verify-release-intent" }],
        "strict_required_status_checks_policy": false
      }
    }
  ],
  "bypass_actors": [
    { "actor_type": "Integration", "actor_id": 123456, "bypass_mode": "always" }
  ]
}
```

Replace `actor_id` with your GitHub App's ID (or use
`actor_type: "RepositoryRole"` / `"Team"` for a PAT-based bypass). Add a
second ruleset with `"target": "tag"` and a matching `ref_name` pattern
(e.g. `v*`) if `tag.enabled` is true, with the same `bypass_actors` entry.

### Do not

- Do not scope `required_status_checks` to `~ALL` branches. Require them on
  `~DEFAULT_BRANCH` only — the release commit and tag both land on `main`
  itself, and scoping to every branch adds required checks unrelated to
  release pushes.
- Do not assume classic branch protection's admin-override covers your
  automation identity. Verify the App or PAT-owning user is actually exempt
  from the rule you added — an admin-override that excludes them still
  rejects the push.
- Do not protect `main` without also covering release tags. A branch
  ruleset alone stops the file-writing commit; if `tag.enabled` is true, the
  tag push (`refs/tags/...`) needs the same bypass actor on a matching tag
  ruleset, or it fails on its own.

### Using `method = "pr"` under rulesets

`method = "pr"` writes the release commit to a `release/<tag>` branch and
opens a PR into `main` labeled `no-release`, with auto-merge requested — it
never pushes to `main` directly, so a branch ruleset does not block it. It
does not exempt you from the setup checklist above: with `tag.enabled` true,
the tag is still pushed directly (`git push origin refs/tags/<tag>`, then
`gh release create`), so a tag ruleset still needs a bypass identity.
`promote-release.cjs`'s promotion bump follows the same rule: `deliverBump`
pushes to `release/<targetTag>` and opens a PR (`gh pr create --label
no-release --base <branch>`) when `method` is `"pr"`, with auto-merge
failures treated as a non-fatal warning.

Auto-merge itself needs "Allow auto-merge" enabled in Settings → General,
and no required check that never runs against the release PR — otherwise the
PR sits open and must be merged by hand; the tag and release from phase 3,
when `tag.enabled` is true, are created independently and do not wait on
that PR.

### `push-with-secret` (deprecated)

`push-with-secret` is a deprecated alias for `"push"`. `release-on-main.cjs`
and `promote-release.cjs` — the two scripts that read `method` — normalize
it before running:

```js
const method = config.method === 'push-with-secret' ? 'push' : (config.method || 'push');
```

What `push-with-secret` used to gate — rewriting the scaffolded workflows'
`secrets.RELEASE_TOKEN` reference to a custom secret name — no longer
depends on `method` at all: `scaffold_ci` rewrites `secrets.RELEASE_TOKEN`
to `secrets.<pushAuth.secretName>` in `release-on-main.yml` and
`promote-release.yml` (the workflow files, not the
`method` value) whenever `[version.pushAuth] secretName` is set to something
other than the default `RELEASE_TOKEN` — for any `method` value, including
`"push"` and `"pr"`.

If your config still has `method = "push-with-secret"`, it keeps working (as
`"push"`), but migrate it to `method = "push"` when convenient — the value
only exists for config files written before this change. If you're only
setting a custom push-auth secret name, configure `[version.pushAuth]`
directly; `method` no longer needs to be `"push-with-secret"` to activate
the rewrite:

```toml
[version]
method = "push"

[version.pushAuth]
secretName = "RELEASE_TOKEN"
```

## Controlling Version Bumps via PRs

### Bump Levels

Version bumps follow semver. Given current version `1.2.3`:

| Level | Result | When to use |
|---|---|---|
| `patch` | `1.2.4` | Bug fixes, minor changes |
| `minor` | `1.3.0` | New features, backward-compatible |
| `major` | `2.0.0` | Breaking changes |

Version bumps are auto-suggested based on conventional commit prefixes:
- `feat:` commits → suggests `minor`
- `fix:` commits → suggests `patch`
- `BREAKING CHANGE:` or `feat!:`/`fix!:` → suggests `major`

You can override the suggestion by passing the level explicitly: `/pr --bump patch` or `/ship --bump minor`.

### PR Labels and Markers

When the PR skill creates a PR with release intent, it adds:

**Label:** `release:<level>` (e.g., `release:minor`, `release:patch-rc`)

The label is what CI reads to decide whether to create a release. No label = no release. You can:
- **Add a label manually** to trigger a release on an existing PR
- **Remove the label** to prevent a release
- **Re-run `/pr`** (or `pr_apply`) with a new level: it removes the old `release:*` label and adds the new one, so the PR never has two

**PR body markers** (injected automatically, validated by CI):
```html
<!-- release-level:minor -->
<!-- release-notes-start -->
## [Unreleased]
### Added
- New feature X
### Fixed
- Bug Y
<!-- release-notes-end -->
```

The PR never contains a version number. At merge time, `release-on-main.cjs` computes it from
the tags present at that moment: the next `<level>` bump over the current version, and for an RC
the next free `-rcN`. A release that lands on the default branch while the PR is open does not
make the PR stale.

The `verify-release-intent.cjs` CI check validates that:
- Markers exist when a `release:*` label is present
- The marker level matches the label level
- The version file exists and is parseable (only when `versionFile.enabled`)
- The target version is not already tagged

### Editing Release Notes

Release notes live in the PR body between `<!-- release-notes-start -->` and `<!-- release-notes-end -->` markers. Edit them directly in the PR description before merging. CI reads the final PR body at merge time.

Do NOT edit the `<!-- release-level:... -->` marker — change the PR label instead.

### Repos with no release pipeline

To make no releases, set both release paths to `false` and do not set
`changelog.enabled` to `true`:

```toml
[version.tag]
enabled = false

[version.versionFile]
enabled = false

[version.changelog]
enabled = false
```

Releases are off only when all of these conditions are true:

- `tag.enabled` is written as the boolean `false`.
- `versionFile.enabled` is written as the boolean `false`.
- `changelog.enabled` is absent or is not `true`. With `true`, the config is an
  error, because a changelog entry needs a release version.

| You want to use | Do this |
|---|---|
| the dashboard | open Setup, `version` card, click **Turn releases off** |
| the skill | run `/sdlc:setup --only version` and answer **no releases** |
| the file | write the block above |

| `[version]` | `[pr] releaseIntent` | `/sdlc:pr` and `/sdlc:ship` |
|---|---|---|
| off | not set, or `"off"` | ask nothing and add no label |
| off | `"ask"` | ask for a level. CI makes no release |
| on or not set | not set, or `"ask"` | ask for a level |
| on or not set | `"off"` | ask nothing and add no label |

If the repo already has the release scripts, update them:
`scaffold_ci({updateOutdated: true})`. The workflows stay in the repo, and the
scripts do this while releases are off:

| Script | With releases off | Before the update |
|---|---|---|
| `release-on-main.cjs` | ends with code 0, with no bump and no tag | before number 12: ends with code 1 |
| `verify-release-intent.cjs` | ends with code 0 and checks no marker and no tag | before number 6: checks the PR as if the repo makes releases |
| `promote-release.cjs` | ends with code 1, because you start it by hand and it has nothing to promote | before number 12: does not check if releases are off |

Number 13 of `release-on-main.cjs` and of `promote-release.cjs` adds the
release commit (see [Release commit](#release-commit-versionfilereleasecommit)).
The rows `before number 12` stay as they are. With `releaseCommit = false`, a
script of number 13 does what number 12 does.

While releases are off, `scaffold_ci` creates no missing CI file, in any mode.
This also applies to `updateOutdated`, to `/sdlc:setup` and to a save of the
Setup tab. The answer holds the warning `Releases are off in
.sdlc-v2/config.toml: no new CI file was created.` An installed file that is
outdated is still updated. When `[version]` cannot be read, `scaffold_ci` counts
releases as on and gives a warning.

The CI scripts read `[version.tag]` table headers only. They do not read
dotted keys such as `tag.enabled = false`.

Set `releaseIntent = "off"` under `[pr]` in `.sdlc-v2/config.toml` when
`[version]` makes releases but no workflow reads the `release:<level>` labels.
`/sdlc:setup` and the dashboard Setup tab also set it (section `pr-release`).

| Release flow step | `"ask"` (default) | `"off"` |
|---|---|---|
| 3. PR skill suggests a bump level | asks | asks nothing, also with `--auto` |
| 4. PR gets a label and markers | `release:<level>` label, level and notes markers | adds no label and no markers |
| 5. `verify-release-intent.cjs` | checks the PR | does nothing when the PR has no `release:*` label |
| 7. `release-on-main.cjs` after merge | bumps and tags | no bump and no tag when the PR has no `release:*` label |

With `"off"`, `pr_apply` ignores each release field that a caller sends, and
names each ignored field in a warning. It does not remove a `release:*` label
that the PR already has. With that label and no markers,
`verify-release-intent.cjs` fails, unless `[version]` turns releases off. Remove
the label by hand:
`gh pr edit <number> --remove-label <label>`.

An absent file, `[pr]` table or key counts as `"ask"`, unless `[version]`
turns releases off. Then it counts as `"off"`. The value is
case-sensitive: `"Off"` is not valid. A problem with `[pr]` stops `/sdlc:pr`
and `/sdlc:ship` with an error, before any push. With no `releaseIntent` key, a
problem with `[version]` stops them too:

| Problem | What to do |
|---|---|
| A value other than `"ask"` or `"off"` | Set `[pr] releaseIntent` to `"ask"` or `"off"`, or delete the key. |
| `.sdlc-v2/config.toml` is not valid TOML | Correct the TOML syntax. |
| The config has the legacy layout | Run the sdlc `migrate` tool, or `/sdlc:setup` when no config exists yet. |
| The file cannot be read | Check that `.sdlc-v2/config.toml` is a readable file. |

## Release Candidates (RC)

RC releases let you publish a pre-release version for testing before committing to a final release.

### Creating an RC

Use the `--rc` flag: `/pr --bump minor-rc` or `/ship --bump minor-rc`.

Alternatively, configure `version.preReleasePolicy: "always-rc"` in `.sdlc-v2/config.toml` to enforce RC bumps automatically in the `/ship` pipeline without needing the `--rc` flag. See the [Configuration Reference](#configuration-reference) table below for details.

This creates:
- Label: `release:minor-rc`
- Marker: `<!-- release-pre:rc -->`
- On merge: CI creates tag `v1.3.0-rc1` (auto-incremented RC number) (when `tag.enabled`). With `versionFile.releaseCommit` on, the tag sits on a release commit (see [Release commit](#release-commit-versionfilereleasecommit)). With it off, the tag sits on the merge commit.
- After the tag: `release-dispatch.yml` starts `release.yml`. It builds the RC binaries and publishes them as a GitHub pre-release of the RC tag.

The pre-release holds these assets (`<os>` is `darwin` or `linux`, `<arch>` is `amd64` or `arm64`):

| Asset | Example for `v1.3.0-rc1` |
|---|---|
| `sdlc-<X.Y.Z>-rc<N>-<os>-<arch>` | `sdlc-1.3.0-rc1-darwin-arm64` |
| `checksums.txt` | `checksums.txt` |

The RC tag has this exact form:

```
<tag.prefix><X.Y.Z>-rc<N>
```

- `<tag.prefix>` is the `tag.prefix` value in `.sdlc-v2/config.toml`. The examples in this document use `v`.
- `<X.Y.Z>` is the target version of the bump. It has no prefix and no suffix.
- `<N>` is one or more digits. The scripts write `N` without a leading zero.
- No text follows `<N>`. A tag such as `v1.3.0-rc7-test` or `v1.3.0-rc9x` is not counted as an RC tag. The scripts ignore it and name it in the log: `Ignored tags (not an exact RC tag): v1.3.0-rc7-test`.

The script sets `N` to the highest existing RC number for the same `<X.Y.Z>`, plus 1. When no RC tag exists for that version, `N` is `1`.

RC releases skip phase 2 (file writes) entirely — the `versionFile` and `changelog` paths never write to main for an RC, regardless of whether they're enabled. Only the `tag` path runs. The version file on main stays at the pre-bump value until the final release.

### Release commit (`versionFile.releaseCommit`)

By default, an RC tag sits on the merge commit. That commit holds the old version in the version file, so the binary that `release.yml` builds from the tag reports the old version. The switch `version.versionFile.releaseCommit` fixes this. It is `false` by default.

With the switch **on**:

| Release | Where the tag goes | Version in that commit |
|---|---|---|
| RC merge | a release commit on top of the merge commit. Main does not move | `X.Y.Z-rcN` |
| Direct final, `method = "push"` | the bump commit on main, as before | `X.Y.Z` |
| Direct final, `method = "pr"` | a release commit on top of the merge commit | `X.Y.Z` |
| Promote | a release commit on top of the last RC commit (see [Promoting RC to Final Release](#promoting-rc-to-final-release)) | `X.Y.Z` |

- The release commit is built with git plumbing (blob, temporary index, tree, commit). No checkout happens and no branch moves.
- Its subject is `release: <tag>`. Its last line is the trailer `Sdlc-Release-Source: <40-hex sha of the source commit>`.
- The workflow pushes only `refs/tags/<tag>`. The commit is reachable from the tag only, not from main.
- A re-run of the same merge reuses the RC tag whose trailer names that merge commit. It makes no new RC number and no new release commit.
- `verify_tag_ancestry` and `release-on-main.cjs` follow the trailer (at most 5 hops) to the source commit. The tool uses it to check that the tag belongs to main. The script uses it to find the RC tag of a re-run and to date the release notes window. `promote-release.cjs` writes the trailer and does not follow it.

With the switch **off**, every path works as before this section: the RC tag sits on the merge commit and the promoted tag sits on the RC commit.

The switch needs `tag.enabled = true` and `versionFile.enabled = true`. See the [Configuration Reference](#configuration-reference).

### Multiple RCs

Each merge with a `release:<level>-rc` label creates the next RC number:
- First merge: `v1.3.0-rc1`
- Second merge: `v1.3.0-rc2`
- Third merge: `v1.3.0-rc3`

RC numbers are auto-detected from existing tags.

### Promoting RC to Final Release

When testing is complete, promote the latest RC to a final release without rebuilding:

1. Go to **Actions** → **SDLC Promote Release** workflow
2. Choose the bump level: `patch`, `minor`, or `major`. The workflow bumps the latest stable tag by this level to get the final version.
3. The workflow (`promote-release.cjs`) will:
   - Run `git fetch --tags --force` to ensure all remote tags are present
   - Find the latest RC tag of the active RC series (e.g., `v1.3.0-rc3` — the highest RC number). A tag with text after the RC number, such as `v1.3.0-rc7-test`, is ignored
   - Verify the final tag does not already exist (prevents duplicate promotions)
   - Create the final version tag. Where it goes depends on `versionFile.releaseCommit`:
     - **Off:** the **exact commit** where that RC tag points (no rebuild, no commit is added).
     - **On:** a final release commit on top of the last RC commit. The commit sets the version file to the final version. The tag goes on that commit. Nothing is added to main by this step.
   - Bump the version file (when `versionFile.enabled`) and update the changelog (when `changelog.enabled`) on the current branch HEAD as bookkeeping. The changelog update:
     - Removes each `## [<series base>-rcN]` section. `<series base>` is the base version of the RC series, for example `1.3.0`. A section ends at the next `## [` heading or at the end of the file.
     - Prepends the final entry for the target version, when that entry is missing.
     - Stages the changelog file on every promotion when the file exists. The promotion commit therefore includes the removed RC sections. When nothing changed, no commit is made.
   - Create a non-pre-release GitHub Release with notes aggregated from all RC releases, deduplicated and labeled per-RC

| Final version compared to the RC series | Result |
|---|---|
| Equal | Tags the final version at the latest RC commit. |
| Higher (RC `1.3.1-rcN`, stable `1.3.0`, level `minor` gives `v1.4.0`) | Prints a `NOTICE:` line, then tags the higher version at the latest RC commit. Release notes come from the RC series. |
| Lower | Fails before any git write and names the level to use. |
| RC series not above the latest stable tag | Fails with `Nothing to promote`. |

With the switch off, the final release tags the exact commit that was tested as the RC — what you tested is what ships, no rebuild. With the switch on, the final release commit differs from the tested RC commit in the version file only, and the binary is built from the final tag. A config that breaks the switch rule makes `promote-release.cjs` exit 1 before any write.

In the sdlc-plugin repo, after the final binaries publish, `release.yml` moves the `stable` and `rc` branches to the final release commit (see [Channel branches](#channel-branches)).

## Configuration Reference

Full `.sdlc-v2/config.toml` `version` section:

```json
{
  "version": {
    "preRelease": "rc",
    "preReleasePolicy": "continue-rc",
    "method": "push",
    "tag": {
      "enabled": true,
      "prefix": "v"
    },
    "versionFile": {
      "enabled": true,
      "path": "path/to/version-file",
      "fileType": "package.json",
      "releaseCommit": false
    },
    "changelog": {
      "enabled": false,
      "file": "CHANGELOG.md"
    },
    "pushAuth": {
      "secretName": "RELEASE_TOKEN"
    }
  }
}
```

| Field | Required | Default | Description |
|---|---|---|---|
| `preRelease` | No | — | Default pre-release label (e.g., `"rc"`). Overrides the resolved bump when the bump did not come from a CLI `--bump` flag (i.e., overrides config `ship.bump` and the built-in default, but not an explicit CLI flag). |
| `preReleasePolicy` | No | `"continue-rc"` | Controls RC suggestion and enforcement. `"always-rc"`: enforces RC bumps in `/ship` (overrides resolved bump to `"rc"` regardless of source, including an explicit CLI `--bump`); standalone `/pr` only suggests RC, it does not enforce. `"default-rc"`: suggests RC in `/pr` and makes `/ship` resolve the bump to `"rc"` by default, but an explicit CLI `--bump` overrides it to a final release. `"continue-rc"`: suggests RC only when existing RC tags are found (no ship-time enforcement). `"never"`: never suggests RC. |
| `method` | No | `"push"` | How the `versionFile` and `changelog` paths deliver their writes: `"push"` (direct commit to the default branch), `"pr"` (via a single `release/<tag>` PR — works with branch protection), or `"push-with-secret"` (deprecated alias for `"push"` — see "`push-with-secret` (deprecated)" under [Protected branches and rulesets](#protected-branches-and-rulesets)). Does not affect `tag`, which always pushes directly. |
| `tag.enabled` | No | `false` | Whether the tag path is active: creates a git tag and GitHub Release on every bump. |
| `tag.prefix` | No | auto-detected from existing tags; `/setup` writes `"v"` explicitly for new tag-only projects | Prefix for git tags (e.g., `v` for `v1.2.3`). |
| `versionFile.enabled` | No | `false` | Whether the version-file path is active. Also determines whether the current version is read from this file (`true`) or derived from git tags (`false`), independent of `tag.enabled`. |
| `versionFile.path` | Required if `versionFile.enabled` | auto-detected | Relative path to the version file. |
| `versionFile.fileType` | Required if `versionFile.enabled` | inferred | Parser to use for the version file: `package.json`, `cargo.toml`, `pyproject.toml`, `pubspec.yaml`, `plugin.json`, or `version-file`. |
| `versionFile.releaseCommit` | No | `false` | Makes the version file at each release tag name the tag version. An RC tag, a promoted final tag and a `method = "pr"` final tag go on a release commit off main; a `method = "push"` final tag stays on the bump commit. See [Release commit](#release-commit-versionfilereleasecommit). Needs `tag.enabled = true` and `versionFile.enabled = true`. A non-boolean value counts as `false`. With the switch on, `release-on-main.cjs` and `promote-release.cjs` refuse an unknown `versionFile.fileType` before any git write. |
| `changelog.enabled` | No | `false` | Whether the changelog path is active: prepends a release entry on every bump. |
| `changelog.file` | No | `"CHANGELOG.md"` (used only when `changelog.enabled`) | Path to changelog file. |
| `pushAuth.secretName` | No | `""` (effectively `RELEASE_TOKEN`) | Name of the repo secret holding the App or PAT token used in place of the default `RELEASE_TOKEN` fallback for release pushes. When set to a value other than `RELEASE_TOKEN`, `scaffold_ci` rewrites the scaffolded workflows' `secrets.RELEASE_TOKEN` reference to this name, for any `method`. See [Protected branches and rulesets](#protected-branches-and-rulesets). |

With both `tag.enabled` and `versionFile.enabled` `false`, `release-on-main.cjs` ends with success and makes no release. `promote-release.cjs` refuses. With one of them absent and no path on, the config is rejected. `pr_prepare` treats it as "no version config" and returns no version diagnostics; `pr_apply` does not read the version config.

`releaseCommit = true` is accepted only when `versionFile.enabled` and `tag.enabled` are both `true`. Every other pair is refused, also when releases are off. Each config load, the release scripts and the Setup write return this error:

```
config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false
```

`/sdlc:setup` writes `releaseCommit = false` whenever it turns `tag.enabled` or `versionFile.enabled` off. The button `Turn releases off` of the dashboard Setup tab does the same. A single switch that you turn off in the dashboard form does not change `releaseCommit`: the save is refused with the text above until you set `releaseCommit` to `no`. No save stores a refused pair.

The release intent key of the `[pr]` section:

| Field | Required | Default | Description |
|---|---|---|---|
| `pr.releaseIntent` | No | `"ask"`, or `"off"` when `[version]` turns releases off | `"ask"`: `/sdlc:pr` and `/sdlc:ship` decide a release level for each PR. `"off"`: the repo has no release pipeline. See [Repos with no release pipeline](#repos-with-no-release-pipeline). |

## Release Workflow Automation

The plugin provides two workflows for automated releases:

### release-on-main.cjs (Push to main)

Triggered automatically on every push to `main`. Implements the 4-phase release flow:
1. Find the merged PR and its `release:<level>` label
2. Bump version file and changelog (skipped for RC)
3. Create git tag and GitHub Release (never blocked by step 2)
4. Deliver file writes via PR (when `method: "pr"`, skipped for RC)

**Tag resolution:** When `tag.enabled` is true, the tag is created at the current commit (typically the merge commit). With `versionFile.releaseCommit` on, an RC tag and a `method = "pr"` final tag go on a release commit on top of that commit (see [Release commit](#release-commit-versionfilereleasecommit)). The tag is pushed to remote.

### release-dispatch.yml (Release Dispatch workflow)

A companion workflow that listens for `release-on-main` completion. Its purpose is to dispatch further CI actions (e.g., GoReleaser binary builds, deployments) for the tag that the run made. RC tags and final tags both dispatch.

**Tag resolution (hardened):**
The workflow checks out the run commit (`workflow_run.head_sha`, with all tags) and runs `.github/scripts/find-run-tag.cjs <head_sha>`. The script picks the release tag:
1. whose commit is `head_sha`, or
2. whose commit has `head_sha` as its first parent. An RC tag, a release commit tag and a `method = "push"` bump commit tag all sit on a child of the merge commit.

The script ignores a tag that is not an exact release tag (`vX.Y.Z` or `vX.Y.Z-rcN`) and names each ignored tag of the run in a `::notice::` line. With two matches, it picks the higher version and writes the others as a `::notice::` line. With no match, the workflow dispatches nothing. When git fails, or the run commit is not in the checkout, the script exits 1 and the job fails.

This replaces the older lookup, which read the tags at main HEAD and dropped every `-rc` tag. A tag that sits on a commit off main is found through its parent link.

### release.yml (Release workflow)

Dispatched by `release-dispatch.yml`, never by a tag push. It has two jobs:
1. `goreleaser` builds the binaries and publishes the GitHub release. An RC tag builds too: `.goreleaser.yaml` sets `release.prerelease: auto`, so an RC release is a pre-release.
2. `move-channel-branches` moves the channel branches (see [Channel branches](#channel-branches)).

### Release cleanup

`release-cleanup.yml` runs `release-cleanup.cjs 10 5` every week. It deletes GitHub Release objects and their binaries. It never deletes a git tag.

| Release | Rule |
|---|---|
| stable | keep the newest 10 by creation date, delete the rest |
| RC of a promoted series (base version at or below the highest stable version) | delete, also inside the newest 5 |
| RC of an open series | keep the newest 5, delete the rest |
| draft, or a tag that is not an exact release tag | keep |

RC releases do not count toward the 10. The second argument must be a whole number of 1 or more.

## Channel branches

Two protected branches carry the plugin files that users install. The release workflow moves them. Nobody pushes to them by hand.

| Branch | Holds | Moves when | Installed by |
|---|---|---|---|
| `stable` | the files of the last final release | a final tag publishes | the default marketplace `rnagrodzki/sdlc-plugin` |
| `rc` | the files of the last RC or final release | an RC tag or a final tag publishes | the marketplace `sdlc-plugin-rc` |
| `rc-channel` | only `.claude-plugin/marketplace.json` of `sdlc-plugin-rc` | never (static) | `/plugin marketplace add rnagrodzki/sdlc-plugin#rc-channel` |

**Order of events for a release:**

```
Release on Main -> tag (release commit) -> release-dispatch -> release.yml
   goreleaser publishes binaries  ->  move-channel-branches moves rc (and stable for a final tag)
```

A branch moves only after goreleaser has published the binaries, so a branch never names a version whose binary is absent.

**Rules of `move-channel-branches.cjs`:**

| Case | Result |
|---|---|
| RC tag | moves `rc` |
| Final tag | moves `stable` and `rc` |
| The tag tree's `plugin.json` does not name the tag version (for example `v0.7.0`, whose tree names `0.6.7`) | job fails, nothing moves |
| The branch already has an equal or higher version | skips that branch, prints a notice. Claude Code keeps its old cache when the version does not rise |
| A branch is missing | job fails: `Branch <name> does not exist. Create and protect it first. See <the URL of this section>` |
| The `plugin.json` of the tag or of a branch cannot be read | job fails, nothing moves. The error names the kind of problem |

The push uses `--force-with-lease=<branch>:<old sha>`.

**The release App token.** The job needs the release GitHub App, the same App as in [Protected branches and rulesets](#protected-branches-and-rulesets). `GITHUB_TOKEN` cannot force-push a protected branch. Set the repo variable `RELEASE_APP_CLIENT_ID` and the secret `RELEASE_APP_PRIVATE_KEY`. With an empty `vars.RELEASE_APP_CLIENT_ID`, the job fails at once with a clear error. Give the App a bypass on the ruleset of `stable`, `rc` and `rc-channel`.

**Bootstrap (one time, before the marketplace entry merges):**

1. Create `stable` and `rc` at the commit of the last published release: `git push origin <sha>:refs/heads/stable` and `git push origin <sha>:refs/heads/rc`.
2. Create the orphan branch `rc-channel` with one file, `.claude-plugin/marketplace.json`. It names the marketplace `sdlc-plugin-rc` and points the `sdlc` plugin at branch `rc` of this repo (`git-subdir`, path `plugins/sdlc`). Check it with `claude plugin validate`.
3. Add a ruleset for `stable`, `rc` and `rc-channel`. Block deletion and force-push. Give a bypass to the release App only.
4. After the first RC of the new pipeline, run `/plugin marketplace update` and `claude plugin update sdlc` on an RC install. Confirm that it takes the new RC version, and record the date and the result in `docs/internal/smoke-test.md`.

## Troubleshooting

### "GH013: Repository rule violations" on a release push

A branch or tag ruleset rejected the push — the release commit, the release
tag, or both — because it came from a token that isn't on the ruleset's
bypass list. `release-on-main.cjs` and `promote-release.cjs` each recognize
this failure (`GH013`, "Repository rule violations", or "protected branch"
in the git error) through their own push helper, and both prepend the same
hint to the workflow log:

```
Push rejected by a branch/tag ruleset: the pushing identity is not on its bypass list
(GITHUB_TOKEN can never bypass rulesets).
If a GitHub App or PAT is already configured: add that App or user to the bypass list of
every ruleset covering this ref, and check that the PAT has not expired.
Otherwise fix one of:
  1. Set repo variable RELEASE_APP_CLIENT_ID + secret RELEASE_APP_PRIVATE_KEY for a GitHub App
     that is on the ruleset bypass list.
  2. Set secret RELEASE_TOKEN to a fine-grained PAT of a user on the bypass list.
  3. Use version.method = "pr" (release commits go through a PR).
Docs: https://github.com/rnagrodzki/sdlc-plugin/blob/main/docs/versioning.md#protected-branches-and-rulesets
```

Option 2 names the configured `version.pushAuth.secretName` when one is set
(the secret the scaffolded workflow actually reads). Option 3 is left out in
two cases:

- The rejected ref is a tag. `method = "pr"` only reroutes the version bump
  commit, never the tag push.
- The rejected ref is the `release/<tag>` branch. The run already uses
  `method = "pr"`.

Follow the "Per-repo setup checklist" under [Protected branches and
rulesets](#protected-branches-and-rulesets) to configure one of the first
two options, or switch to `method = "pr"` — remembering that `"pr"` still
needs a bypass identity for the tag push when `tag.enabled` is true and a
tag ruleset covers it.

### "config: version section uses the old flat shape"

The project's `.sdlc-v2/config.toml` still has a `version` section in the pre-redesign flat shape (`mode`, string `versionFile`, `changelogMethod`, boolean `changelog`, or `rcAutoContinue`). Run `/setup --only version` to migrate to the new nested `tag`/`versionFile`/`changelog` shape — there is no automatic migration.

### No release created after PR merge

Check:
1. Does the PR have a `release:*` label? No label = no release.
2. Are CI workflows scaffolded and current? Run `/setup`, or call `scaffold_ci({updateOutdated: true})` to add missing files and update outdated ones. With releases off, the call adds no missing file: see [Repos with no release pipeline](#repos-with-no-release-pipeline).
3. Did `verify-release-intent.cjs` pass? Check the PR checks tab.
4. Are the `<!-- release-notes-start/end -->` markers in the PR body?

### Version file not bumped

Expected behavior when `versionFile.enabled` is false. CI derives the current version from git tags instead and — when `tag.enabled` — creates only a git tag and GitHub Release; no file is bumped.

### RC number unexpected

RC numbers are determined by scanning existing tags. If `v1.3.0-rc1` and `v1.3.0-rc2` exist, the next RC is `v1.3.0-rc3`. Deleting tags can cause gaps but not collisions.

Only tags of the exact form `<prefix>X.Y.Z-rc<number>` count. A tag with other text after the number, such as `v1.3.0-rc7-test`, is ignored.

### Tag prefix mismatch

If your tags use a prefix other than `v` (or no prefix), set `tag.prefix` accordingly. The plugin detects the prefix from existing tags, but explicit config is more reliable. Tags that do not match the prefix pattern are ignored.

### verify-release-intent not blocking merge

The CI check only blocks merge when GitHub branch protection requires it. To enable:
1. Go to repo Settings → Branches → Branch protection rules
2. Add rule for `main`
3. Enable "Require status checks to pass before merging"
4. Add `verify-release-intent` to required checks

Without this, the check runs but a failing result does not prevent merge.

### Squash merge breaks tag reachability

Not an issue in the current flow. `release-on-main.cjs` runs on push to main (after any merge, including squash merge) and creates the tag directly at HEAD (phase 3), so there is no pre-merge tag for a squash merge to orphan.

### verify-release-intent fails with "No version config found"

The scaffolded CI scripts (`release-on-main.cjs`, `verify-release-intent.cjs`, `promote-release.cjs`, `check-changelog.cjs`) read version config exclusively from `.sdlc-v2/config.toml`, matching the Go-side tool `pr_prepare`. There is no legacy fallback — a project still on the old `.sdlc/config.json` (or `.claude/sdlc.json` / `.claude/version.json`) layout must run the `migrate` tool first.

If `.sdlc-v2/config.toml` is missing or has no `.version` section, release automation fails with:

```
No version config found (.sdlc-v2/config.toml ".version" section). A release:* label requires a version config to compute the release target.
```

**Fix:** run `/setup` (or the `migrate` tool, if this project still has a legacy config) to create `.sdlc-v2/config.toml` with a `version` section.
