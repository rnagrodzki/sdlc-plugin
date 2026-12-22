---
name: setup
description: "Use this skill when setting up the SDLC plugin for a project, initializing configuration, or when any skill reports missing config. Renders a selective-section menu so users choose which sections to configure; each selected section prints a verbose header (purpose, files-modified, consuming skills, per-option description) before any prompt. Supports direct sub-flow entry via --only, --dimensions, --pr-template, --guardrails, --execution-guardrails, --openspec-enrich, --plan-template. Arguments: [--migrate] [--force] [--only <ids>] [--dimensions] [--pr-template] [--guardrails] [--execution-guardrails] [--openspec-enrich] [--remove-openspec] [--plan-template] [--add] [--no-copilot]"
user-invocable: true
argument-hint: "[--migrate] [--force] [--only <ids>] [--dimensions] [--pr-template] [--guardrails] [--execution-guardrails] [--openspec-enrich] [--remove-openspec] [--plan-template] [--add] [--no-copilot]"
model: sonnet
---

# SDLC Setup

Unified setup skill that replaces the fragmented first-use experience. Detects existing
configuration, migrates legacy files, walks the user through missing sections, and
delegates content creation to specialized skills.

**Announce at start:** "I'm using setup (sdlc v{sdlc_version})." — extract the version from the `sdlc:` line in the session-start system-reminder. If no version is in context, omit the parenthetical.

**Communication style:** Follow the `sdlc communication style` block in session context for every explanation, status line, summary, and AskUserQuestion text in this skill. Do not apply it to commit messages, PR bodies, review comments, or Jira text: they follow their own templates and config.

---

## Port Notes (Task 44 — read before using this skill)

This is a Go/MCP port of the original script-driven skill. `internal/tools/setup.go`'s
`setup_prepare` tool returns static per-section descriptors (`id`, `label`, `purpose`,
`configFile`, `configPath`, `consumedBy`, `filesModified`, `optional`, `delegatedTo`,
`confirmDetected`, `fields[]`, `defaultTarget`) plus `needsMigration` (a single
project-wide boolean), `defaultBranch`, `remoteOwner`, `userConfigPath` (absolute path of
the user-level local config, `~/.sdlc/local.toml` or `$SDLC_USER_CONFIG`), and
`localValues` (keyed by local-toml section id: the merged user-file + project-file values
and a `"user"`/`"project"` source per leaf key). It has no equivalent of source's
`state`/`summary`/`locked` per row, nor of
`projectConfig`/`legacy`/`openspecConfig`/`content`/
`detected.versionFile-fileType-tagPrefix`/`preReleaseCompat`/`menuInputContract`/
`scriptVersions`. Where the source procedure depended on one of those, this port computes
it LLM-natively (Read/Glob/Grep, inline static tables) rather than depending on a tool
field that does not exist. Deviations, one line each:

- **Q1 (binding ruling):** the `workspace` and `hooks` menu sections (source's 3.workspace
  / 3.hooks, issues #351/#370/#372) are dropped entirely. Go's `internal/setupmeta.Sections()`
  is a frozen 20-id manifest with no `workspace`/`hooks` id — there is nothing to dispatch to.
  `--only` no longer accepts those ids.
- **State/summary/locked (Gap A):** Step 0/1 below compute `state` and `summary` per row
  from `.sdlc-v2/config.toml` (project sections) and from `setup_prepare`'s `localValues`
  (local sections), and Globbing the content markers, reproducing
  `scripts/lib/setup-sections.js`'s `computeState`/`summarize*` functions verbatim (see
  Step 1). The `[legacy]` per-row badge and the "locked, always-included" menu rule are
  dropped — Go's `needsMigration` has no per-section attribution to key a per-row legacy
  state off of. Step 1 prints one migration banner instead, and Step 2 still runs before
  the menu answers are acted on.
- **Misplaced-section detection:** source additionally flagged a section `legacy` when a key
  was nested at the wrong config-file top level (e.g. `ship` under `.sdlc-v2/config.toml`). No
  Go equivalent exists; dropped. No client-side scan of the seven legacy marker files exists
  in this port either — Step 0 never enumerates them. `needsMigration` (from `setup_prepare`)
  is a narrower signal: whether `.sdlc-v2/config.toml`/`local.toml` exist and their schema
  version, not a legacy-marker scan.
- **`preReleaseCompat` (Gap B):** inlined as a static 6-row table in 3.G below, copied
  verbatim from source's `PRE_RELEASE_COMPAT` constant (`scripts/skill/setup.js`) — no Go
  tool field carries it.
- **Diff preview (Gap C):** source's `computeConfigDiff` pure-JS diff has no Go/tool
  equivalent. Replaced with an LLM-native before/after table built from the Step 0 snapshot
  vs. the values assembled during Step 3 (see "Diff preview" below).
- **R-SCRIPT-VERSIONS warning moved to Steps 3c and 4.** `setup_prepare` returns `ciScriptDrift[]`
  (installed vs current version of each `scaffold_ci`-managed script). Step 0 prints no
  warning for it; Step 3c offers the update, and Step 4 reports the scripts still not current.
- **`setup_init` vs `setup_write_sections`:** `setup_init` (existing Go tool) takes no input
  and always writes the *complete* `config.toml`/`local.toml` templates — every field, heavily
  commented — directly to disk in one shot; it cannot accept assembled field values the way
  source's `util/setup-init.js --project-config ... --local-config ...` did, and it no longer
  seeds a caller-selected subset of sections or ids. It is idempotent: an existing
  `config.toml`/`local.toml` is left untouched, so a re-run of `/setup` never clobbers a
  user's edits. This port calls `setup_init({})` once, near Step 0, purely to scaffold
  `.sdlc-v2/`, both managed `.gitignore` blocks, and the two TOML files if they don't already
  exist. All real field values collected in Step 3 are written via the additive
  `setup_write_sections` tool instead (see "Writing config files").
- **`setup_write_sections` keys can be dotted section paths, not just top-level keys.**
  `config.WriteSection` walks a dotted key (e.g. `plan.guardrails.<id>`, `execute.guardrails.<id>`,
  `pr.labels`, `plan.tasks`) to the addressed leaf, replaces only that leaf, and leaves
  every sibling untouched. Use `section.configPath` itself as the write key whenever the
  value at that path is a JSON object/table — every section below qualifies except three:
  `pr`'s own scalar fields, `pr-release` (it merges into the same `pr` write), and the
  guardrail sections. e.g. `received-review`'s `configPath` is `receivedReview` → write under
  key `receivedReview`; `plan-tasks`'s `configPath` is `plan.tasks` → write under
  key `plan.tasks` directly (not `plan`). `plan-guardrails` and `execution-guardrails` have
  the `configPath` `plan.guardrails` and `execute.guardrails`. For them the write key is
  `<configPath>.<id>`, one key per guardrail id. A whole-table write fails with
  `would remove guardrails` unless it keeps every id. A leaf value must itself be a JSON
  object — `config.WriteSection` cannot address a single scalar field this way (see the `pr`
  exception below). The one other leaf value is JSON null on `plan.guardrails.<id>` or
  `execute.guardrails.<id>`: it deletes that guardrail table. Never use `section.id`
  verbatim as the write key.
- **`pr` wholesale-write hazard (one-directional now).** `pr-labels`
  (`setup-pr-labels.md`) writes the dotted leaf `pr.labels` directly and is no longer part of
  this hazard. This file's own 3.pr write, with `pr-release` merged into it, is the one
  exception to the dotted-leaf rule above: `titlePattern`/`allowedTypes`/`allowedScopes`/etc.
  are scalar fields, not tables, so they cannot be addressed as `pr.titlePattern` — 3.pr
  must write the `pr` top-level key wholesale. `config.WriteSection` replaces a key
  wholesale, so "Writing config files" below still re-reads the current `pr` object
  immediately before writing `pr` and keeps every `[pr]` key that the run did not set
  (`labels`, `releaseIntent` and the others).
- **`--only` id list corrected.** Source's own SKILL.md listed 13 ids for `--only`
  (missing `received-review`). The table below lists the true 20 canonical ids from
  `internal/setupmeta.Sections()` (includes `plan-style` and `plan-tasks`, added after the
  original port to expose `/plan`'s narrative-style and task-contract config, and
  `automation`, added to expose per-step pipeline automation mode, the execution report
  toggle, plan-drift halting thresholds, and feature-branch push auto-approval, `github`,
  added to hold the personal `expectedAccount` for `/pr`'s active-account check in
  `.sdlc-v2/local.toml`, and `communication-style`, added to expose the shared `[style]`
  block — reader level, writing standard, tone, language, technical terms — used by every
  sdlc skill, and `pr-release`, added to expose `[pr] releaseIntent` for repos with no
  release pipeline).
- **Delete-legacy-files prompt dropped.** `migrate({ action: "config" })` only checks the
  config schema version: it never converts or ingests legacy files, and its `result` is
  always `"up-to-date"` (a stale JSON-era config makes the call fail instead). There is no
  list of migrated legacy files to offer for deletion, so Step 2 has no delete prompt.
- **`--skip` dropped.** It was listed as a flag but no step ever read it. Use `--only` or
  the menu to choose sections.
- **Tool map:** `setup_prepare` (Step 0, the Step 2 snapshot re-run, the Step 3 option
  explain, Steps 3b and 3c), `setup_init` (Step 0, scaffold-only),
  `migrate` (Step 2), `setup_write_sections` (Step 3 "Writing config files"), `scaffold_ci`
  (Step 3c, only after the user confirms), `dashboard` (Step 0 item 3 `ensure`, Step 4 `status`), `mcp__t3-code__preview_open` (Step 0 item 3, only when `ensure` returns `previewUrl`; loaded with ToolSearch).
  `validate` is called only inside the delegated
  companion sub-flows (`setup-dimensions.md`, `setup-pr-template.md`, `setup-guardrails.md`,
  `setup-execution-guardrails.md`), never directly by this file.

---

## Arguments

| Flag | Description | Default |
|------|-------------|---------|
| `--migrate` | Force migration of legacy config files even if no legacy files are auto-detected | off |
| `--force` | Reconfigure every section, including sections already `set`: skip the menu and select all 20 ids. Ignored when `--only` or a direct-entry flag is also passed | off |
| `--only <ids>` | Comma-separated section ids to configure (skips the menu). Valid values: any of the 20 canonical ids — `version`, `ship`, `jira`, `review`, `received-review`, `commit`, `pr`, `pr-release`, `github`, `pr-labels`, `review-dimensions`, `pr-template`, `plan-template`, `communication-style`, `plan-style`, `plan-tasks`, `plan-guardrails`, `execution-guardrails`, `openspec-block`, `automation` | none |
| `--dimensions` | Jump directly to review dimensions sub-flow (alias for `--only review-dimensions`) | off |
| `--pr-template` | Jump directly to PR template sub-flow (skip config builder) | off |
| `--guardrails` | Jump directly to plan guardrails sub-flow (skip config builder) | off |
| `--execution-guardrails` | Jump directly to execution guardrails sub-flow (skip config builder) | off |
| `--openspec-enrich` | Jump directly to openspec config enrichment sub-flow | off |
| `--remove-openspec` | Remove the managed block from openspec/config.yaml (with --openspec-enrich) | off |
| `--plan-template` | Jump directly to plan template sub-flow (alias for `--only plan-template`) | off |
| `--add` | Expansion mode (with --dimensions or --guardrails or --execution-guardrails; the PR template sub-flow takes no arguments). In the guardrail sub-flows, `--add` and the default mode behave the same: no dedupe against configured ids, and a reselected id overwrites its description and severity | off |
| `--no-copilot` | Skip GitHub Copilot instructions (with --dimensions) | off |

---

## Plan Mode Check

If the system context contains "Plan mode is active":

1. Announce: "This skill requires write operations. Exit plan mode first, then re-invoke `/setup`."
2. Stop. Do not proceed to subsequent steps.

---

## Workflow

### Step 0 — Pre-flight

1. Call the `setup_prepare` MCP tool:

   ```
   setup_prepare({ skipConfigCheck: false }) → { ok, needsMigration, sections[], defaultBranch, remoteOwner, ciScriptDrift[], ciScriptDriftError, userConfigPath, localValues }
   ```

   `sections[]` is the static 20-row descriptor list, always in canonical
   `internal/setupmeta.Sections()` order: `version`, `ship`, `jira`, `review`,
   `received-review`, `commit`, `pr`, `pr-release`, `github`, `pr-labels`, `review-dimensions`, `pr-template`,
   `plan-template`, `communication-style`, `plan-style`, `plan-tasks`, `plan-guardrails`,
   `execution-guardrails`, `openspec-block`, `automation`. Each row carries `{ id, label, purpose,
   configFile, configPath, consumedBy, filesModified, optional, delegatedTo, confirmDetected,
   fields[], defaultTarget }`. `defaultTarget` (`"user"` or `"project"`) is set only on
   local.toml rows; it is omitted on config.toml rows and delegated rows.

2. Call `setup_init({})` once, unconditionally, to scaffold `.sdlc-v2/` (see Port Notes — it
   takes no input and always writes the complete TOML templates):

   ```
   setup_init({}) → { ok, created[], changed[] }
   ```

   This ensures `.sdlc-v2/.gitignore`, the root `.gitignore` managed block, and
   `.sdlc-v2/config.toml` / `.sdlc-v2/local.toml` all exist before any read below. A new
   `config.toml` / `local.toml` holds the full commented template (every field, heavily
   commented), so users can also edit settings by hand. An existing file is left unchanged. Tell the user to commit `.sdlc-v2/.gitignore`: this step shares the items of the repository.

   Keep two values for item 3, Step 1 and Step 4:
   - `mainWorktree` — run `git rev-parse --path-format=absolute --git-dir --git-common-dir`. True when the output is exactly 2 lines and the 2 lines are the same path, else false. If the command fails, `mainWorktree` is false.
   - `formIds` — the ids of the `sections[]` rows of the item 1 `setup_prepare` call where the `delegatedTo` key is absent or empty. When no row matches, `formIds` is empty. `<F>` is the count of `formIds`, and `<FIELDS>` is the sum of the lengths of their `fields[]` arrays. The dashboard Setup tab builds its form with the same rule: one form section for each section with no `delegatedTo`. So the form holds exactly the `formIds` sections.
     <!-- Checked by TestSetupSkillsFormIdsMatchSetupTab in internal/skillcheck/skillcheck_setup_test.go. -->

3. **Form sections: dialogue or Setup tab.** Ask the question below only when all 4 conditions are true. Otherwise go to item 4.

   | Condition (all must be true) | Source |
   |---|---|
   | no `--only`, `--force` or direct-entry flag | Arguments |
   | `mainWorktree` is true | item 2 |
   | `needsMigration` is false and `--migrate` is not passed | item 1, Arguments |
   | `formIds` is not empty (`<F>` is 1 or more) | item 2 |

   Question (the same question tool as Step 3c): `The dashboard Setup tab shows the <F> form sections (<FIELDS> fields) in one form. Where do you want to change the form sections?` Options: `Setup tab (Recommended)`, `Dialogue`.

   | Answer | Call | Effect | Print |
   |---|---|---|---|
   | Setup tab, call returns, no `previewUrl` | `dashboard({ action: "ensure", open: true, tab: "setup" })` | set `formsDeferred` to true and keep `<url>` for Step 4 | `Setup tab: <url>#setup — save the form sections there. This run continues with the sections that need the assistant.`, then `next` |
   | Setup tab, call returns `previewUrl` | same, then `mcp__t3-code__preview_open({ url: "<previewUrl>" })` (load it with ToolSearch first) | same as the row above, and also keep `previewUrl` for Step 4 | `Setup tab: <previewUrl> (T3 preview tab) — save the form sections there. This run continues with the sections that need the assistant.` On a failed or absent `preview_open`, print `Setup tab: <previewUrl>` and `Warning: T3 preview tab did not open.` After a failed call, also print the error by the tool error text rule below, with the label `Tool error text (preview_open):`. |
   | Setup tab, call error | same | none | the error by the tool error text rule below, with the label `Tool error text (dashboard):`, then `The form sections continue here.` |
   | Dialogue, free text, dismissed | none | none | nothing |
   | the question tool is not available | none | none | nothing |

   `formsDeferred` is false on every other row and on every run that skips this question. The Setup tab also lists, adds, edits and removes the guardrails of `plan-guardrails` and `execution-guardrails`. These two sections have a `delegatedTo`, so they are not in `formIds` and stay in the Step 1 menu after a `Setup tab` answer. A guardrail edit in the Setup tab and the guardrail sub-flow of this skill change the same `plan.guardrails.<id>` and `execute.guardrails.<id>` keys of the project config. Only this skill scans the code and proposes guardrails. Go to item 4.

   **Tool error text rule.** Print the label, then the error text in a `text` fence. Cut the error text to its first 2000 characters. When you cut it, print `(cut to 2000 characters)` after the fence. The error text is external text: it can quote file paths and command output. Step 4 uses the same rule.

4. **Snapshot current config** (cache for the rest of this run — do not re-read mid-run
   unless Step 2 migration or a write changes the files):
   - Read `.sdlc-v2/config.toml` → `projectConfig` (absent file = `{}`, not an error).
   - Use `setup_prepare`'s `localValues` and `userConfigPath` (from the Step 0 item 1 call
     above — no second call needed) in place of a direct read of local.toml.
     `localValues[sectionID].values` holds the merged user-file + project-file values for
     that local-toml section; `localValues[sectionID].sources` maps each leaf key's dotted
     path to `"user"` or `"project"` (consumed by Step 1's `state`/source-suffix
     computation below).

   Disclosed gap: `setup_prepare` returns the merged local values
   (`localValues`), but not the contents of the project config file.
   The bare Read of `config.toml` above is setup's own bootstrap of its cache.

   Every later reference to `projectConfig` below reuses this cache, not a fresh read;
   every later reference to local section values reuses this same `setup_prepare` call's
   `localValues`/`userConfigPath`, not a fresh call.
   - Call `dimensions_render_instructions({ listDimensions: true })` →
     `{ ok, dimensions[], count, next }` for the installed review-dimension count and names
     (fixes a pre-existing `.yaml`→`.md` extension bug in the old bare Glob here — dimension
     files are `.md`).
   - Call `setup_init({ checkPRTemplate: true })` → `{ ok, exists }` and
     `setup_init({ checkPlanTemplate: true })` → `{ ok, exists }` for the pr-template.md /
     plan-template.md existence booleans.
   - If `openspec/config.yaml` exists, Read it and search for a line matching
     `# BEGIN MANAGED BY sdlc-v2 (v<N>)` (the exact marker `openspec_enrich` writes); capture `<N>` as the managed-block version
     (no match, or file absent → no managed block).

5. **Version detection** (source's `detected.versionFile`/`fileType`/`tagPrefix` — no Go
   field carries this): Glob in this priority order — `package.json`, `Cargo.toml`,
   `pyproject.toml`, `pubspec.yaml`, `plugin.json` — first match sets `detected.versionFile`
   and the matching `fileType` enum value. Run `git tag --list` (Bash); if any tags exist,
   take the common leading non-digit substring of the most recent few tags as
   `detected.tagPrefix`; default to `v` when there are no tags or no consistent prefix.

6. **Flag routing** (unchanged from source). The direct-entry flags map onto `--only`, which
   drives Step 3 directly:

   | Flag passed | Equivalent `--only <id>` |
   |---|---|
   | `--dimensions` | `--only review-dimensions` |
   | `--pr-template` | `--only pr-template` |
   | `--guardrails` | `--only plan-guardrails` |
   | `--execution-guardrails` | `--only execution-guardrails` |
   | `--openspec-enrich` | `--only openspec-block` |
   | `--plan-template` | `--only plan-template` |

   If any of those flags is passed (and `--only` is not), translate it into `--only <id>`. If
   `--only <ids>` is passed (directly or via translation), skip Step 1's menu and proceed to
   Step 2 → Step 2b → Step 3 → Step 3b → Step 3c → Step 4 with `selectedIds = <ids>`. Pass through `--add`, `--no-copilot`,
   and `--remove-openspec` to the relevant sub-flow when invoked.

   `--force` (only when neither `--only` nor a direct-entry flag is passed): skip Step 1's
   menu and proceed to Step 2 → Step 2b → Step 3 → Step 3b → Step 3c → Step 4 with
   `selectedIds` = all 20 canonical ids,
   including sections already `set`. When `--only` or a direct-entry flag is also passed,
   ignore `--force`; the `--only` id set wins.

   If none of the direct-entry flags, `--only`, or `--force` were passed: continue with the
   full interactive flow (Steps 1 → 2 → 2b → 3 → 3b → 3c → 4).

---

### Step 1 — Selective-Section Menu

<!-- Implements R-menu-1, R-menu-4. Fixes #337. Step 1 is plain chat output; AskUserQuestion is intentionally NOT used here. -->

**Direct-entry flag bypass (preserved):** When `--only`, `--force`, `--dimensions`,
`--pr-template`, `--guardrails`, `--execution-guardrails`, `--openspec-enrich`, or
`--plan-template` was passed, `selectedIds` are resolved before Step 1 by the flag-alias
routing in Step 0 (`--force` alone resolves to all 20 ids). Skip the entire menu (no
numbered list, no chat prompt) and proceed to Step 2 → Step 2b → Step 3 → Step 3b → Step 3c
→ Step 4 with the resolved id set.

**Compute `state` per row** (evaluate in this order; ported verbatim from
`scripts/lib/setup-sections.js`'s `computeState`, minus the dropped `legacy`/misplaced-section
branches — see Port Notes):

1. **Content/delegated sections** (`review-dimensions`, `pr-template`, `plan-template`,
   `openspec-block`): `set` when the Step 0 existence check found content (dimension count >
   0 / file exists / managed block found), else `not-set`.
2. **`.sdlc-v2/config.toml` sections** (`configFile === '.sdlc-v2/config.toml'`): walk
   `section.configPath` as a dot-path into `projectConfig` (e.g. `plan.guardrails`,
   `pr.labels`). If the resolved value is an array or a table, `set` requires at least one
   entry (an array element, or a key of the table — e.g. one named guardrail table under
   `plan.guardrails`); any other non-null resolved value is `set`. Unresolved (any segment
   missing) → `not-set`.
   The `pr` and `pr-release` sections share `configPath` `pr`. `pr-release` is `set` when
   `pr.releaseIntent` exists. `pr` is `set` when `[pr]` has a key other than `labels` and
   `releaseIntent`. The state tells only if a value is stored. With no stored value,
   `pr-release` is `not-set`, also when its summary shows `off (releases are off)`: that text is
   the default that applies, not a stored value.
3. **`.sdlc-v2/local.toml` sections** (`ship`, `review`, `received-review`, `communication-style`,
   `plan-style`, `github`, `automation`): `set` when `localValues[section.id].values` is
   non-empty (has at least one key), else `not-set`.

If `needsMigration` is `true`, print one banner line above the status block (no per-row
`[legacy]` badge — Go's `needsMigration` carries no per-section attribution):

```
⚠ Legacy or outdated config detected — see Step 2 (migration) before configuring sections below.
```

**Compute `summary` per row** (ported verbatim from `scripts/lib/setup-sections.js`'s
`summarize*` functions; "join non-empty" means: build each listed piece only when its
source value is present/non-empty, then join the resulting pieces with `, ` unless noted
otherwise). A local-toml section (`ship`, `review`, `received-review`,
`communication-style`, `plan-style`, `github`, `automation`) reads its field values from
`localValues[section.id].values`; a config.toml section reads from `projectConfig`:

| id | Summary rule |
|---|---|
| `version` | No config: `detected: <versionFile> (<fileType>), tag: <tagPrefix>` if detected, else empty. With config and releases off (`tag.enabled` and `versionFile.enabled` are both stored as `false`, and `changelog.enabled` is not `true`): `no releases`. With config and releases on: join non-empty of `file: <versionFile.path>` (when `versionFile.enabled` is true), `tag: <tag.prefix>` (when `tag.enabled` is true), `pre: <preRelease>`. |
| `ship` | Join non-empty (joined with two spaces) of `steps: <a,b,c>` (the steps set to true, in pipeline order), `bump: <bump>`, and any present R57 tunable rendered as `<field>: <value>` (`verifyPipelineTimeout`, `verifyPipelineInterval`, `verifyPipelineMaxIterations`, `awaitRemoteReviewTimeout`, `awaitRemoteReviewInterval`, `awaitRemoteReviewers` joined `a,b`). |
| `jira` | `project: <defaultProject>` or empty. |
| `review` | `scope: <scope>` or empty. |
| `received-review` | `auto-apply: <a,b>` (joined `alwaysFixSeverities`) or empty. |
| `commit` | Join non-empty (two spaces) of `pattern: <subjectPattern>` (truncate to 37 chars + `...` if over 40) and `types: <allowedTypes.length>`. |
| `pr` | `pattern: <titlePattern>` (same 40-char truncation), or empty. Does **not** include `labels` — see the `pr-labels` row. |
| `pr-release` | `release intent: <pr.releaseIntent>`. When `pr.releaseIntent` is absent and releases are off (the rule of the `version` row): `off (releases are off)`. Otherwise empty. |
| `github` | `account: <expectedAccount>`, or empty. |
| `pr-labels` | From `pr.labels.mode`: `off` → `off — no automatic labels`; `rules` → `rules: <N> rule(s)`; `llm` → `llm — model picks labels`; absent → empty. |
| `review-dimensions` | `<count> installed` or empty. |
| `pr-template` | `installed` or empty. |
| `plan-template` | `installed` or empty. |
| `communication-style` | Join non-empty (two spaces) of `audience: <audience>`, `standard: <writingStandard>`, `tone: <tone>`, `language: <language>`, `terms: <technicalTerms.length>` (only when > 0). |
| `plan-style` | Join non-empty (two spaces) of `density: <visualDensity>`, `rules: <narrativeRules.length>` (only when > 0), `instructions: <instructions.length>` (only when > 0). |
| `plan-tasks` | Join non-empty (two spaces) of `contract: <contractShape>` and `required: <requiredFields.length>` (only when > 0). |
| `plan-guardrails` | `<N> configured` (N = number of named guardrail tables under `plan.guardrails`, e.g. `[plan.guardrails.no-ci-bypass]`) or empty. |
| `execution-guardrails` | `<N> configured` (N = number of named guardrail tables under `execute.guardrails`) or empty. |
| `openspec-block` | `managed-block v<N>` when a block was found, else empty. |
| `automation` | Join non-empty (two spaces) of `mode: <mode>` and `steps: <N> override(s)` (only when > 0). |

**Listed rows** (read before Phase 1). Phase 1, Phase 2 and Phase 4 use only the listed rows.
When `formsDeferred` is true (Step 0 item 3), the status block, the menu and Phase 4 use only
the rows whose id is not in `formIds`. N counts these rows from 1.
At least one `sections[]` row has a `delegatedTo` value, so this filter never gives an empty list.
When `formsDeferred` is false, every row is a listed row.
<!-- The non-empty fact is checked by TestSetupSkillsFormIdsMatchSetupTab in internal/skillcheck/skillcheck_setup_test.go. -->

**Phase 1 — Render the status block.** Print the status block for the listed rows, using
`section.label` and the computed `summary` verbatim:

**State badge per row** (driven by the computed `state`):
- `[set]` — section is already configured.
- `[not set]` — section has no config.

**Source suffix for `[set]` local-toml rows** (`ship`, `review`, `received-review`,
`communication-style`, `plan-style`, `github`, `automation` only — config.toml and
delegated/content rows never show this suffix). Derive from
`localValues[section.id].sources` (the per-key `"user"`/`"project"` map `setup_prepare`
returns):
- Every value in `sources` is `"user"` → append ` (user)`.
- Every value in `sources` is `"project"` → append ` (project)`.
- At least one of each appears → append ` (user+project)`.

**Layout:**

```
SDLC Setup
---------------------------------------------------
Detected configuration:

  [set] (user)          <id>            <summary>
  [set] (project)        <id>            <summary>
  [set] (user+project)   <id>            <summary>
  [set]                  <id>            <summary>   (config.toml section — no suffix)
  [not set]               <id>            <summary or "—">
  ...
```

**Phase 2 — Print the numbered menu directly to chat.** One line per listed row, in the
canonical order, format:

```
<N>. [<state>] <section.label> — <first sentence of section.purpose>
```

- N is 1-indexed, assigned in array order.
- `<state>` mirrors the badge: `set` | `not-set`.
- All strings MUST come from the manifest (`internal/setupmeta.Sections()` /
  `setup_prepare`'s output); do NOT hardcode labels or descriptions.

Example rendering (the first four rows; each label is the section id):
```
1. [set] version — Tells /pr and /ship where the canonical version string lives (a file, or only git tags) and how releases are tagged.
2. [not-set] ship — Developer-local pipeline preferences for /ship: which steps run by default, default version bump, draft-PR mode, auto-approve, workspace isolation, rebase policy, and review-failure threshold.
3. [not-set] jira — Default Jira project key used by /jira, /commit, and /pr when extracting or assigning ticket IDs.
4. [set] review — Default scope for /review (committed/staged/working/worktree/all).
```

**Phase 3 — Ask via plain chat (NOT `AskUserQuestion`).** Print the following prompt as a
literal chat message, then end the model turn so the user's next message is the answer:

```
Reply with the numbers to configure (e.g. 1,3,5 or 1-3,7), or type:
  all       — configure every listed section
  not-set   — configure only listed sections currently [not set]
  none      — configure no section (setup still offers CI script updates)
  cancel    — configure no section (alias for none)
Default: all
```

Do NOT wrap this in `AskUserQuestion`. It is a literal chat output followed by a turn
boundary. (Source's default token could flip to `not-set` behind an internal `--unset-only`
flag; that flag was never exposed in source's own SKILL.md argument surface, so this port's
default is always `all`.)

**Phase 4 — Parse the reply**:
- Empty reply → `all`.
- `all` → every id of the listed rows.
- `not-set` → the ids of the listed rows whose computed `state === 'not-set'`.
- `none` or `cancel` → empty list → print `No sections selected — no config changes.` and jump
  to Step 3c.
- Comma- or space-separated numbers, optionally including `M-N` ranges → resolve each token
  to a row by 1-indexed position; union the results.
- **Invalid input:** if any token is unknown or out of range, print one line:
  `Invalid input: "<token>" is not a number, range, or known keyword. Try again.` Then
  re-print the numbered list and the prompt; wait for a new reply. Maximum 3 retries; after
  that, exit with `No valid input after 3 attempts — no changes made.`

Store the resolved section ids as `selectedIds`. Go to Step 2. Defer migration and field
collection to Step 2 / Step 2b / Step 3.

---

### Step 2 — Migration

**Skip this step if:** `needsMigration` is `false` AND `--migrate` was NOT passed.

Since this step only runs when `needsMigration` is `true` (a JSON-era `.sdlc-v2/config.json`
existed without `.sdlc-v2/config.toml` when `setup_prepare` ran in Step 0 item 1 — not a scan
for legacy marker files) or `--migrate` was passed, use AskUserQuestion:

> Legacy or outdated config files detected. Migrate to the current config format before
> proceeding?

Options:
- **yes** — migrate now (recommended)
- **no** — configure from scratch (legacy files are left untouched)

On **yes**, first import legacy data from the old plugin directory (the tool itself
no-ops per-file/dir when a legacy source is absent, so this is safe even when no legacy
`.sdlc/` content exists):

```
migrate({ action: "import", dryRun: false }) → { ok, result, changed[], skippedKeys[] }
```

This non-destructively imports config (`config.toml`/`local.toml`, or `config.json`/
`local.json` when no TOML source exists), templates, jira-templates, and
review-dimensions from the old data directory into `.sdlc-v2/`. `config.toml` and
`local.toml` merge per top-level key. A legacy value is written when the new file lacks the
key, or when the key still holds the default from the template `setup_init` wrote in Step 0.
A key the user already changed is never overwritten. Only the replaced table's text changes,
so the template comments elsewhere stay. Everything else (`pr-template.md`,
`plan-template.md`, `jira-templates/`, `learnings/`, `review-dimensions/`) is skipped
whole-file/whole-dir when the destination already exists. The tool still copies an old
`learnings/` folder, but no skill reads it: failure log entries are item files in
`.sdlc-v2/items/`. `result` is either
`"up-to-date: nothing to import"` or `"imported: [<path> <path> ...]"` (or
`"would-import: [...]"` when `dryRun` is true). `skippedKeys` (omitted when empty) lists
legacy top-level keys left out: `<dest path>: <key>` when the destination file does not allow
the key, `(not a section)` after a key that is not a table, `(already set)` after a user change.

Then run the config check:

```
migrate({ action: "config", dryRun: false }) → { ok, result, changed[] }
```

This call only checks the config schema version for both `.sdlc-v2/config.toml` and
`.sdlc-v2/local.toml`. It never converts or ingests legacy files, and `changed` is always
empty. `result` is `"up-to-date"`. A stale project (`.sdlc-v2/config.json` without
`config.toml`, or `.sdlc-v2/local.json` without `local.toml`) makes the call fail with
`config migration failed: ... TOML config required. Run /setup to initialize.` Step 0's
`setup_init` creates both TOML files first, so this failure is not expected here; if it
happens, show the error to the user and stop.

Then run the layout migration (moves any pre-existing `.sdlc-v2/execution/` directory
tree into the current `.sdlc-v2/runs/` layout — idempotent, always safe to run):

```
migrate({ action: "layout", dryRun: false }) → { ok, action, result, changed[] }
```

Report all three results to the user verbatim. When the import returned `skippedKeys`, also
show each entry on its own line under the heading `Legacy keys not imported:` (an entry
ending in `(already set)` is a key the user changed, so the import kept the current value).

On **no** (top-level choice: configure from scratch): proceed directly to Step 2b, then
Step 3, without migrating.

After migration, re-run Step 0's snapshot (re-call `setup_prepare` — same disclosed gap as
Step 0, no tool-backed alternative — and re-Read `.sdlc-v2/config.toml` only; take
`localValues`/`userConfigPath` from the same re-call) so Step 3's "Current value" lines and
Step 1's already-computed `state`/`summary` reflect the migrated config. Then proceed to
Step 2b, then Step 3.

---

### Step 2b — Save-Target Question

<!-- Implements the setup save-target choice (Task 16). -->

**Skip this step if** no id in `selectedIds` names a section whose `configFile` is
`.sdlc-v2/local.toml` (`ship`, `review`, `received-review`, `communication-style`,
`plan-style`, `github`, `automation` — see Step 1's state rule 3). Ask this once per run,
after Step 2 and before Step 3's dispatch loop begins.

Use AskUserQuestion:

> Where should setup save your personal settings?

Options:
1. **Defaults per section (Recommended)** — communication style, plan style, review,
   received review, automation, github → `~/.sdlc/local.toml` (all projects). ship → this
   project.
2. **All to this project** — `.sdlc-v2/local.toml` only. Other projects do not see them.
3. **All to user profile** — `~/.sdlc/local.toml`. This project overrides only keys set in
   `.sdlc-v2/local.toml`.

Store the answer as `saveTarget` (`per-section` | `project` | `user`) for the rest of this
run only — it is not written to disk anywhere, so a later `/setup` rerun asks again (see
Idempotency).

**Resolving a write target per local section** (used in "Writing config files" below):
- `saveTarget === 'project'` → every local section writes with `target: "project"`.
- `saveTarget === 'user'` → every local section writes with `target: "user"`.
- `saveTarget === 'per-section'` → each local section writes with
  `target: section.defaultTarget` (from `setup_prepare`'s `sections[]` — `"user"` or
  `"project"`; see `internal/setupmeta.Section.DefaultTarget`).

---

### Step 3 — Dispatch Loop (Verbose Per-Section Configuration)

For each id in `selectedIds`, in canonical `internal/setupmeta.Sections()` order, look up
`section = sections.find(s => s.id === id)` and:

1. **Print the verbose header** (every line below sourced from `section.*` plus the `summary`
   computed in Step 1 — do NOT hardcode):

   ```
   --- Configuring: <section.label> ----------------------------------
   Purpose:        <section.purpose>

   Files modified: <section.filesModified joined with ", ">
   Consumed by:    <section.consumedBy joined with ", ">
   Config file:    <section.configFile> (path: <section.configPath || "—">)
   Current value:  <summary from Step 1, or "<none>">
   ```

2. **Print the per-option description block** (only when `section.fields.length > 0`):

   ```
   Options:
     <field.name>  ({field.type}, default: <field.default>)
                   <field.description>
                   Examples: <field.examples joined with "; ">
     ...
   ```

3. **Run the dispatcher for the section's `delegatedTo` value**:

   | `delegatedTo` value | Dispatcher |
   |---|---|
   | (empty) | Generic field-loop (3.G below) — dispatch one AskUserQuestion per `section.fields[]` entry, optionally gated by `section.confirmDetected`. Applies to `version`, `ship`, `jira`, `review`, `received-review`, `pr-release`, `github`, `communication-style`, `plan-style`, `plan-tasks`, `automation`. |
   | `'inline-commit-builder'` | Inline commit-pattern builder (3.commit below). |
   | `'inline-pr-builder'` | Inline PR-pattern builder (3.pr below). |
   | `'setup-dimensions'` | Run scan phase (3.S below), then read and follow `@setup-dimensions.md`, passing scan results as "Scan Input". Pass through `--add` and `--no-copilot` if present. |
   | `'setup-pr-template'` | Run scan phase (3.S), then read and follow `@setup-pr-template.md`, passing scan results. It takes no arguments; do not pass `--add`. |
   | `'setup-pr-labels'` | Read and follow `@setup-pr-labels.md` (it runs `gh label list` itself; no scan input from parent required). |
   | `'setup-guardrails'` | Read and follow `@setup-guardrails.md` (it runs its own scan internally). Pass through `--add` if present. |
   | `'setup-execution-guardrails'` | Read and follow `@setup-execution-guardrails.md`. Pass through `--add` if present. |
   | `'setup-openspec'` | Read and follow `@setup-openspec.md`. Pass through `--remove-openspec` as `--remove` if present. |
   | `'setup-plan-template'` | Read and follow `@setup-plan-template.md` (it checks for an existing template itself; no scan input from parent required). |

After the loop, write any pending project-config and local-config slices via the "Writing
config files" sub-section at the end of Step 3.

#### 3.G. Generic field loop (`delegatedTo` empty)

For sections with no `delegatedTo` (`version`, `ship`, `jira`, `review`, `received-review`,
`pr-release`, `github`, `communication-style`, `plan-style`, `plan-tasks`, `automation`):

If `section.confirmDetected === true` (currently only `version`), dispatch a meta-prompt
FIRST using AskUserQuestion:

> Does this repo make releases? Detected: <version file, file type, tag prefix>.

Options: `yes, detected settings`, `yes, customize`, `no releases`, `skip`.

Put the default option first and mark it as recommended. The default is `no releases` when the
stored `[version]` table turns releases off (the rule of the `version` summary row), else
`yes, detected settings`. The default sets only the order: always wait for the answer.

`<version file, file type, tag prefix>` comes from the version detection of Step 0. When no
version file was detected, print `no version file` for the file and file type.

`stored` is the stored `[version]` table: the `version` key of `projectConfig`. It is empty
when the file or the table is absent. Each answer builds the `version` value from `stored`:

| Answer in 3.G | `version` value that the skill stores | Next step |
|---|---|---|
| `yes, detected settings`, with a detected version file | `{...stored, tag:{...stored.tag, enabled:true, prefix:<tagPrefix>}, versionFile:{...stored.versionFile, enabled:true, path:<versionFile>, fileType:<fileType>}}` | next section |
| `yes, detected settings`, no detected version file | `{...stored, tag:{...stored.tag, enabled:true, prefix:<tagPrefix>}, versionFile:{...stored.versionFile, enabled:false, releaseCommit:false}}` | next section |
| `yes, customize`, then `yes` for one switch or for both | the field answers | field loop, then the compatibility check |
| `yes, customize`, then `no` for both switches | the same value as `no releases` | stop the field loop, next section |
| `no releases` | `{...stored, tag:{...stored.tag, enabled:false}, versionFile:{...stored.versionFile, enabled:false, releaseCommit:false}, changelog:{...stored.changelog, enabled:false}}` | next section |
| `skip` | nothing | next section |

The two switches are `tag.enabled` and `versionFile.enabled`. In the field loop, ask `tag.enabled`
first. When the answer is `no`, skip `tag.prefix` and ask `versionFile.enabled` next. When that
answer is also `no`, stop the field loop. This route and the option `no releases` store the same
value on purpose.

Send each stored `version` key again. The write replaces the table. A key that you do not send is lost.

On a `yes, detected settings` path, do NOT add a new `preRelease` key. A stored `preRelease` is
part of `{...stored}`: send it again unchanged. The pre-release compatibility check below does
not apply on a `yes, detected settings` path or on a `no releases` path, because the user enters
no `preRelease` value there.

`pr-release` is a separate section. When it runs in the same run as `version`, "releases off"
means the answer of this run when `version` was answered, else the stored `[version]` table
under the rule of the `version` summary row. The answer `skip` writes nothing, so it does not
count as an answer: use the stored table. The rows below decide the `pr-release` step:

| `pr-release` in the same run | Releases off? | `[pr] releaseIntent` stored | Step |
|---|---|---|---|
| chosen | no | any | ask, as now |
| chosen | yes | absent or `"off"` | print `Releases are off, so releaseIntent counts as "off".` Do not ask |
| chosen | yes | `"ask"` | ask, with `off` first and marked as recommended |
| not chosen | yes | `"ask"` | print `releaseIntent is "ask": /pr still asks for a level. Run /sdlc:setup --only pr-release to change it.` |
| not chosen | yes | absent or `"off"` | print nothing. The value stays |
| not chosen | no | any | print nothing. The value stays |

- **`chosen` rows:** apply the row at the `pr-release` step of the loop.
- **`Do not ask` row:** there is no answer, so `pr-release` counts as skipped. This run writes no
  `releaseIntent` key. A stored value stays.
- **`not chosen` rows:** apply the row one time, after the last section of the Step 3 loop and
  before the diff preview. Do this also when `version` was not chosen.

For each entry `field` in `section.fields` (when iterating), dispatch one AskUserQuestion:

- **Question prompt:** `field.label`
- **Helper text:** `field.description` (verbatim from the manifest)
- **Choices:** `field.options` (or free-text input when `options` is empty)
- **Default:** `field.default` — except `github.expectedAccount`, whose default is
  `remoteOwner` from `setup_prepare`
- **Skip gate:** if `field.whenStepInActiveSteps` is set, skip this field entirely (do not
  ask, do not write a value) unless that step name is present in the `ship.steps` value the
  user already chose earlier in this same field loop.

**Explain flow** (the user may ask what a field means instead of answering the AskUserQuestion
above; this loop has no retry limit — keep re-explaining until the user answers or skips):

| State | Input | Next |
|---|---|---|
| ask | user answer | record the value, go to the next field |
| ask | user asks what the option means | call `setup_prepare({ explain: "<section.id>.<field.name>" })`, show the result, ask again |
| explain | tool error | show the error message, ask again without an explanation |
| ask | user skips | existing skip rule |

On a successful `explain` call, show `explanation.details` and `explanation.examples` (joined
with "; ") to the user, then re-ask the exact same question — the field is still unanswered.

Skip a field when an upstream answer makes it irrelevant. For `version`:

| Upstream answer | Fields to skip |
|---|---|
| `tag.enabled` is `false` (the answer `no`) | `tag.prefix` |
| `versionFile.enabled` is `false` (the answer `no`) | `versionFile.path`, `versionFile.fileType` |
| `changelog.enabled` is `false` (the answer `no`) | `changelog.file` |

A skipped field keeps its stored value.

**Forced value (`versionFile.releaseCommit`):** when `tag.enabled` or `versionFile.enabled` is
`false`, do not ask this field and write `false` for it, not the stored value. This field loop
then never sends a refused pair. The server checks the pair too: `setup_write_sections` refuses
`versionFile.releaseCommit = true` unless both switches are `true`.

Omit `preRelease` from the written config when the user enters an empty string.

<!-- Implements R-version-prerelease-compat, G4. Fixes #338 (Gap B). -->
**Version pre-release compatibility check:**
After all `version` section fields are collected and BEFORE storing the section object:

1. If `versionFile.enabled` is no or `preRelease` is empty/omitted → skip this check.
2. Look up `<chosen fileType>` in this static table (ported verbatim from source's
   `PRE_RELEASE_COMPAT`, `scripts/skill/setup.js`):

   | fileType | level | message |
   |---|---|---|
   | `package.json` | compatible | — |
   | `cargo.toml` | compatible | — |
   | `plugin.json` | compatible | — |
   | `pyproject.toml` | partial | pyproject.toml uses PEP 440 pre-release format (e.g., `.rc1`), which differs from semver (`-rc.1`). The version bump, written post-merge by CI, may not parse cleanly with PEP 440 tooling. Confirm before writing. |
   | `pubspec.yaml` | incompatible | pubspec.yaml does not support semver pre-release labels. Setting preRelease will break the post-merge CI version bump. |
   | `version-file` | unknown | Plain text version files accept any string, but downstream tooling that reads this file may not. Confirm before writing. |

3. Branch on `level`:
   - `compatible` → store the section as-is; no prompt.
   - `partial` or `unknown` → print the message, then use AskUserQuestion (single-select):
     "Proceed with `preRelease: <value>` for `<fileType>`?" → options `yes` (store as-is),
     `no` (omit `preRelease` from the stored section).
   - `incompatible` → print the message, then use AskUserQuestion (single-select):
     "Pre-release labels are not supported for `<fileType>`. Clear `preRelease`, or proceed
     anyway?" → options `clear` (omit `preRelease`), `proceed` (store as-is, accepting risk).
4. This check runs once per version-section dispatch; do not re-ask if the same compat
   verdict was already resolved earlier in this same execution of Step 3.

**Answer mapping when assembling the section object:**
- `enum` fields → write the selected option string verbatim
- `multi-select`, `multi-enum` and `flag-set` fields → ask a multi-select question, then write the array of selected options (`setup_write_sections` stores a `flag-set` answer as a true/false table; a `multi-enum` answer with no selection is the empty array `[]`)
- `boolean` fields → map `yes` → `true`, `no` → `false` (exception: `rebase` writes
  `auto`/`skip`/`prompt` verbatim — do NOT translate to yes/no)
- `string` fields → write the entered string; omit when empty (and the field is optional)
- `number` fields → coerce to an integer; validate against `field.min`/`field.max` when
  present; re-prompt on invalid input, citing the violated bound
- `list` fields → accept comma-separated input; split on `,` and trim each element to
  produce a string array (exception: `narrativeRules` and `instructions` — see below)
- `narrativeRules` and `instructions` (`list` fields on `plan-style`) → individual entries may themselves contain
  commas (e.g. "avoid idioms, jargon, and complex sentence structures"), so comma-splitting is
  unsafe. Prompt for free text with one entry per line; split on newline instead, trim each
  line, and drop empty lines.

You MUST issue exactly one AskUserQuestion per `section.fields[]` entry that survives the
gating above. Do not batch, reorder, or hand-enumerate fields — the manifest owns the list.

After the field loop, store the assembled section object keyed by id; the "Writing config
files" step will persist it.

#### 3.commit. Inline commit-pattern builder (`delegatedTo === 'inline-commit-builder'`)

The verbose header from Step 3 (purpose / files-modified / consumed-by / config-file /
current-value) has already been printed. Then run the conditional builder:

Use AskUserQuestion:

> Do you enforce commit message patterns in this project?

Options:
- **conventional** — Conventional commits: `type(scope): description`
- **ticket-prefix** — Ticket prefix: `PROJ-123: description`
- **custom** — Enter your own regex pattern
- **skip** — Don't configure commit patterns

On **conventional**: Use AskUserQuestion for sequential refinement:

1. "Require scope?" — yes / no → Determines `subjectPattern`:
   - yes: `^(feat|fix|refactor|chore|docs|test|ci)(\\(.*\\)): .+$`
   - no: `^(feat|fix|refactor|chore|docs|test|ci)(\\(.*\\))?: .+$`
2. "Allowed types?" — multi-select (feat, fix, refactor, chore, docs, test, ci; all selected
   by default) → Updates regex `(type1|type2|...)`
3. "Allowed scopes?" — free text comma-separated or skip → Adds scope constraint if provided:
   - If scopes provided: `^(types)(\\((scope1|scope2)\\)): .+$`
   - If skip: use pattern without scope constraint
4. "Require body for which types?" — multi-select (feat, fix, or skip) → Sets
   `requiresBody` array
5. "Required trailers?" — free text comma-separated (e.g., `Ticket`, `Reviewed-By`) or skip
   → Sets `trailers` array

Assemble the `commit` section object. Only include optional fields if the user provided
values; omit empty arrays.

On **ticket-prefix**: Use AskUserQuestion for sequential refinement:

1. "Ticket pattern?" — free text regex (default: `[A-Z]{2,10}-\\d+` for `PROJ-123`) → Sets
   `ticketPattern`
2. "Combine with conventional type?" — yes / no:
   - yes: `subjectPattern` becomes `^PROJ-\\d+ (feat|fix|...)(\\(.*\\))?: .+$`
   - no: `subjectPattern` becomes `^PROJ-\\d+: .+$`
3. If combined with types, ask the same type/scope/body/trailer refinement questions as
   **conventional**.

On **custom**: Use AskUserQuestion:

1. "Enter your regex pattern for commit subject:" → free text → `subjectPattern`
2. "Enter error message if pattern doesn't match:" → free text → `subjectPatternError`

On **skip**: Do not write a commit section.

Store the assembled `commit` config for use in the "Writing config files" step. `commit` is
not shared with any other section — write it wholesale.

#### 3.pr. Inline PR-pattern builder (`delegatedTo === 'inline-pr-builder'`)

Verbose header from Step 3 already printed. Then:

Use AskUserQuestion:

> Do you enforce PR title patterns?

Options:
- **same-as-commit** — Use the same pattern as commit (only when 3.commit produced a config)
- **conventional** — Conventional format
- **ticket-prefix** — Ticket prefix format
- **custom** — Enter your own regex
- **skip** — Don't configure PR title patterns

On **same-as-commit** (if available): Copy the commit config fields to PR config with
renamed fields: `subjectPattern` → `titlePattern`, `subjectPatternError` →
`titlePatternError`. Keep `allowedTypes`, `allowedScopes`, `requiresBody`, `trailers`
as-is.

On **conventional**: Use sequential AskUserQuestion:

1. "Allowed types?" — multi-select (feat, fix, refactor, chore, docs, test, ci; all selected
   by default)
2. "Require scope?" — yes / no
3. "Allowed scopes?" — free text comma-separated or skip
4. "Required trailers?" — free text comma-separated or skip

On **ticket-prefix**: Ask the same questions as commit (ticket pattern, combine with types,
etc.).

On **custom**: Ask:

1. "Enter your regex pattern for PR title:" → free text → `titlePattern`
2. "Enter error message if pattern doesn't match:" → free text → `titlePatternError`

On **skip**: Do not write a `pr` section.

The expected GitHub account is not part of `pr`. The `github` section (3.G) collects it
into `.sdlc-v2/local.toml`.

`pr` no longer collects `defaultBranch`. It is not a property of the config schema and no
tool reads it: `/pr` detects the base branch at runtime. The `defaultBranch` value that
`setup_prepare` returns is informational only.

Store the assembled `pr` config for use in the "Writing config files" step. **`pr` is shared
with `pr-labels` and `pr-release`** — see "Writing config files" below for the required
read-preserve-write sequencing; never write the object assembled here directly with
`setup_write_sections` without first merging in every existing `[pr]` key that the run did
not set (`labels`, `releaseIntent` and the others).

#### 3.S. Scan phase (delegated content sections only)

Before invoking `setup-dimensions` or `setup-pr-template`, run the project signal scan:

> **Shell safety:** Use the **Glob** tool for all file/directory existence checks. Do NOT use
> Bash `ls` with glob patterns — zsh (macOS default) errors on unmatched globs. Use Bash only
> for `git` commands, `gh` CLI, and `which`.

- **Dependency manifests:** Glob for `package.json`, `requirements.txt`, `Pipfile`,
  `pyproject.toml`, `Cargo.toml`, `go.mod`, `pom.xml`, `build.gradle`. Read each found file.
- **Framework config:** Glob for `**/jest.config.*`, `**/vitest.config.*`, `**/.eslintrc*`,
  `**/tsconfig.json`, `**/openapi.yaml`, `**/openapi.json`, `**/.prettierrc*`.
- **Directory structure:** Glob for `src/`, `lib/`, `controllers/`, `services/`,
  `middleware/`, `models/`, `routes/`, `api/`, `pkg/`, `cmd/`, `internal/` and patterns from
  `@scan-patterns.md`.
- **CI/CD config:** Glob for `.github/workflows/*.yml`, `Jenkinsfile`, `.circleci/config.yml`,
  `.gitlab-ci.yml`.
- **Database presence:** Glob for `prisma/`, `migrations/`, `alembic.ini`, `db/migrate/`,
  `**/sequelize*`, `**/typeorm*`, `**/sqlalchemy*`.
- **Test structure:** Glob for `test/`, `tests/`, `spec/`, `__tests__/`, `cypress/`,
  `**/playwright.config.*`.
- **Existing review dimensions:** reuse the Step 0 snapshot's `listDimensions` result (count
  and names) — no fresh call needed.
- **Existing guardrails:** Step 0 reads `.sdlc-v2/config.toml` into `projectConfig`, so
  `projectConfig` holds `plan.guardrails` and `execute.guardrails`. `plan_prepare`
  (`guardrails`) and `prepare_orchestrator` in harden mode (`planGuardrails`,
  `executeGuardrails`) return them too. The guardrail sub-flows use none of these: they do
  not use `projectConfig`, and they call no tool that returns the guardrails. So in those
  sub-flows `--add` and the default mode behave the same: the
  proposal list is not deduplicated against existing ids, and a reselected id overwrites its
  description and severity (see the Gotchas of `setup-guardrails.md`).
- **GitHub hosting detection:** Bash for `git remote -v` and `gh repo view` (safe). Glob for
  `.github/`.
- **CLAUDE.md / AGENTS.md:** Read `CLAUDE.md`, `AGENTS.md`, `.claude/CLAUDE.md` if present.
- **PR template:** Glob for `.github/PULL_REQUEST_TEMPLATE.md`,
  `.github/pull_request_template.md`.
- **Recent PRs:** Bash for `gh pr list --limit 5 --json title,body` (safe).
- **Existing PR template:** reuse the Step 0 snapshot's `checkPRTemplate` result — no fresh
  call needed.
- **JIRA evidence:** Bash for `git log --oneline -20` and `git rev-parse --abbrev-ref HEAD`
  (safe).

Collect all signals into a "Scan Input" object to pass to the sub-flow. Run the scan once
per setup invocation; cache the result for any subsequent delegated section in the same
`selectedIds` list.

#### Legacy section reference

The historical step labels map onto the dispatcher above for anyone updating tests or docs:

| Legacy step | Manifest section id | Dispatcher branch |
|---|---|---|
| 3a | `version` | 3.G with `confirmDetected: true` |
| 3b | `ship` | 3.G |
| 3c | `jira` | 3.G |
| 3d | `review` | 3.G |
| 3e | `commit` | 3.commit |
| 3f | `pr` | 3.pr |

(Source's `3g`/`3h` rows — `workspace`/`hooks` — are dropped per Q1; there is no manifest id
for them in this port.)

#### Diff preview (Gap C)

Before writing, render an end-of-run diff preview comparing the Step 0 snapshot
(`projectConfig`/`localValues`) against the values assembled in Step 3. There is no Go
equivalent of `computeConfigDiff` — build the table directly:

For each config key touched during Step 3 (i.e. each key that will be passed to
`setup_write_sections` in "Writing config files" below), compare the pre-Step-3 snapshot
value at that path (`projectConfig` for a config.toml key, `localValues[id].values` for a
local.toml key) to the newly assembled value and list only the paths whose value actually
changed. For each local section, print its resolved save-target file (from Step 2b) on
its own line directly above that section's row(s):

```text
Save target: .sdlc-v2/local.toml
| path                      | before        | after         |
|---------------------------|---------------|---------------|
| ship.bump                 | patch         | minor         |

Save target: /Users/you/.sdlc/local.toml
| path                      | before        | after         |
|---------------------------|---------------|---------------|
| github.expectedAccount    | (unset)       | rnagrodzki    |

| path                      | before        | after         |
|---------------------------|---------------|---------------|
| version.tag.prefix        | v             | release/      |
```

(The last, unlabeled table holds config.toml paths, which have no save-target choice.)

When no path changed, skip the preview and print `No changes — nothing to write.`; bypass
the write step and proceed directly to Step 3b (a no-op confirmation in that case).

Otherwise, ask the user to confirm the diff via AskUserQuestion. On rejection, print
`Write cancelled — no config changes.` and skip the write step.

#### Writing config files

After collecting all answers AND confirming the diff preview above:

1. **Assemble the write map.** For each section actually configured in Step 3 (not skipped),
   compute its `setup_write_sections` key as `section.configPath` itself (see Port Notes),
   used as a dotted leaf: `version`→`version`, `ship`→`ship`, `jira`→`jira`, `review`→`review`,
   `received-review`→`receivedReview`, `commit`→`commit`, `github`→`github`,
   `communication-style`→`style`, `plan-style`→`planStyle`, `plan-tasks`→`plan.tasks`,
   `automation`→`automation`. `pr` is the first exception — its
   `configPath` is `pr` but its value has scalar fields, so it is written as the `pr`
   top-level key wholesale (see "pr merge-preserve" below), never as a dotted leaf.
   `pr-release` is the second exception: its value merges into the same `pr` write (item 2).

   Note: `pr-labels`, `plan-guardrails`, and `execution-guardrails` are configured by their
   own companion sub-flows (`setup-pr-labels.md`, `setup-guardrails.md`,
   `setup-execution-guardrails.md`), which each call `setup_write_sections` themselves with
   their own dotted leaves (`pr.labels`, `plan.guardrails.<id>`,
   `execute.guardrails.<id>`) — do not re-write those keys here.

2. **`pr` merge-preserve (genuinely still needed).** `pr`'s fields
   (`titlePattern`/`allowedTypes`/`allowedScopes`/etc.) are scalars, not
   tables, so — unlike every other section here — they cannot be written as a dotted leaf;
   3.pr's write must replace the `pr` top-level key wholesale. If `pr` (3.pr) or pr-release (3.G) was configured this run
   (a `pr-release` step that asked no question does not count, see 3.G),
   immediately before writing, Read the current `.sdlc-v2/config.toml` and
   keep every [pr] key that this run did not set (labels, titlePattern, releaseIntent and the others).
   For example, `pr.labels` may have been written by `setup-pr-labels.md` in an earlier or
   the same run: include it unchanged in the object being written.
   No MCP tool returns this value, so this Read is a deliberate, disclosed exception to the
   dotted-leaf posture elsewhere in this file — it is the one place a wholesale `pr` write is
   unavoidable:

   ```
   setup_write_sections({
     sectionsJson: JSON.stringify({
       pr: { ...<existing [pr] table>, ...assembledPrFromStep3 (when 3.pr ran), releaseIntent: <answer> (when the user answered pr-release) }
     })
   }) → { ok, written, errors }
   ```

   | Sections in the run | `pr` value to write |
   |---|---|
   | `pr` only | `pr: { ...<existing [pr] table>, ...assembledPrFromStep3 }` |
   | `pr-release` only, no question asked (releases are off) | no `pr` write |
   | `pr` and `pr-release`, no `pr-release` question asked | the same value as `pr` only |
   | `pr-release` only | `pr: { ...<existing [pr] table>, releaseIntent: <answer> }` |
   | both | `pr: { ...<existing [pr] table>, ...assembledPrFromStep3, releaseIntent: <answer> }` |

   The result of the pre-write Read decides the action:

   | Read result | Action | Effect on stored keys |
   |---|---|---|
   | the Read tool reports that the file does not exist, or the file has no `[pr]` table | write only the keys of this run | none: no key is stored |
   | `[pr]` table read | write `{ ...<existing [pr] table>, <keys of this run> }` | every key this run did not set stays |
   | the Read tool returns any other error | stop. Print the error by the tool error text rule of Step 0, with the label `Tool error text (Read):`. Then print `Nothing was written. Fix the file access, then run /sdlc:setup again.` | none: no write |
   | the text is not valid TOML, or `pr` is not a table | stop. Print `[pr] of the project config cannot be parsed. Nothing was written. Fix the file, then run /sdlc:setup again.` | none: no write |

   Do not merge onto an empty table after a failed Read. That write erases each stored `[pr]` key.

3. **`plan.tasks` writes as a dotted leaf — no read needed.** If `plan-tasks` was configured
   in the generic field loop (3.G) this run, write it directly as `"plan.tasks"`. This is a
   dotted leaf, not the `plan` top-level key, so `plan.guardrails` (written independently by
   `setup-guardrails.md`) is never touched by this call and there is nothing to preserve:

   ```
   setup_write_sections({
     sectionsJson: JSON.stringify({
       "plan.tasks": <assembledPlanTasksFromStep3>
     })
   }) → { ok, written, errors }
   ```

4. **Everything else writes directly, split into at most two calls by resolved save
   target.** For each remaining assembled section (not `pr`, `pr-release` or `plan.tasks`,
   handled above):
   - A config.toml section (`version`, `jira`, `commit`) has no save-target choice; it
     always writes with no `target` (equivalently `target: "project"` — both mean the
     same thing for a config.toml key).
   - A local.toml section (`ship`, `review`, `receivedReview`, `github`, `style`,
     `planStyle`, `automation`) writes with the target Step 2b resolved for it (see
     "Resolving a write target per local section").

   Group every section whose resolved target is `"user"` into one call with
   `target: "user"`. Group every other assembled section (every config.toml section, plus
   any local section resolved to `"project"`) into a second call with no `target` (or
   `target: "project"`) — `setup_write_sections` rejects `target: "user"` outright when a
   config.toml section is present, so the two groups must never share a call (the whole call
   fails with `project sections [...] cannot use target "user"` and nothing is written — see
   `setupWriteSections` in `internal/tools/setup_write.go`). Omit either
   call entirely when its group is empty.

   ```
   setup_write_sections({
     sectionsJson: JSON.stringify({
       version: { ... }, jira: { ... }, commit: { ... }, ship: { ... }
     })
   }) → { ok, written, errors }

   setup_write_sections({
     target: "user",
     sectionsJson: JSON.stringify({
       style: { ... }, planStyle: { ... }, receivedReview: { ... }, review: { ... },
       github: { ... }, automation: { ... }
     })
   }) → { ok, written, errors }
   ```

   Omit any key whose section was skipped or not selected. Display `written[]` and any
   `errors[]` from both responses.

5. **A refused value.** Before any write, `setup_write_sections` checks each new form
   field value. A refused value fails the whole call with the error
   `setup_write_sections: N field values are refused. <path>: <message> ...` (for one
   field: `1 field value is refused.`), and nothing is written. On this error:
   - Show the user each named `<path>` and its `<message>`.
   - Ask one AskUserQuestion for each named field: a corrected value, or the default.
     For the default, leave the field out of its section.
   - Call `setup_write_sections` again with the same sections and the corrected values.

---

### Step 3b — Validate Written Config

Re-run Step 0's snapshot (re-call `setup_prepare` — same disclosed gap as Step 0, no
tool-backed alternative — and re-Read `.sdlc-v2/config.toml` only; take the refreshed
`localValues`/`userConfigPath` from the same re-call) and recompute `state` for every id
that was just written.

Confirm every id written in "Writing config files" now shows `state === 'set'`. If any
written id still shows `not-set` (write silently no-opped or the value resolved as empty),
warn the user and offer to retry that section's write. Do not proceed to Step 3c while a
just-written section still reads back as `not-set`.

---

### Step 3c — Update CI Scripts

Run this step before Step 4.

Read `ciScriptDrift[]` and `ciScriptDriftError` of the latest `setup_prepare` call (Step
3b's, else Step 0's). If `ciScriptDriftError` is not empty, ask no question and go to
Step 4. Do not print the error here: Step 4 prints it once.

An absent `ciScriptDrift[]` counts as empty.
Keep the entries whose `action` is `outdated` or `missing`.
Any other `action` value counts as `current`.
With no kept entry, go to Step 4. Ask no question.

1. Print the kept entries, then the effect of an update:

   ```
   CI scripts that differ from the plugin version:
   | Script | State | Installed | Current |
   |---|---|---|---|
   | <script> | <action> | v<installedVersion, or - when 0 (not installed)> | v<currentVersion> |

   Update rewrites the outdated scripts, migrates a legacy .js script and creates the
   missing ones. Scripts that are current stay unchanged. Local edits in an updated
   script are lost. Git keeps the old version of each committed file.
   ```

2. Ask one AskUserQuestion: `Update the CI scripts listed above?`
   - **Update (Recommended)** — rewrite only the listed scripts.
   - **Skip** — change no file. The summary lists the scripts again.

   Ask also with `--force` or `--only`: those flags select sections, not files.
   When AskUserQuestion is not available, do not call the tool: treat the answer as Skip.

3. Route the answer. Every row goes to Step 4 next:

   | Answer | Call | Print |
   |---|---|---|
   | Update, `scaffold_ci` returns a result | `scaffold_ci({ updateOutdated: true })` once, then `setup_prepare({ skipConfigCheck: true })` | each `files[]` entry with `action` `created`, `overwritten` or `migrated`. With no such entry, print `No CI file needed a change.` Then each `warnings[]` entry (none when empty) and `next` |
   | Update, `scaffold_ci` returns an error | `setup_prepare({ skipConfigCheck: true })` | `Tool error text (scaffold_ci):`, then the error and its Suggestion in a `text` fence, then `Some CI files can already be written. Run git status to see them, then run /setup again.` |
   | Skip | none | nothing |
   | Any other answer (free text or a dismissed question) | none | nothing. Treat the answer as Skip. |

The `setup_prepare` call of an Update row is the **re-check**. Step 4 reads its
`ciScriptDrift[]` and `ciScriptDriftError`. If the re-check returns a tool error, print
`Tool error text (setup_prepare):`, then the error in a `text` fence. Step 4 then has no
drift result (see Step 4). The Skip rows make no re-check.

Print tool error text only inside a `text` fence: the text can quote file paths of the
checked-out branch.

A later `/setup` run detects any script that is still outdated. A failed or skipped
update is therefore safe to repeat.

---

### Step 4 — Summary

Show what was created or updated:

```
Setup complete
---------------------------------------------------
Created/updated:
  .sdlc-v2/config.toml      — project config (version, jira, ...)
  .sdlc-v2/local.toml       — local config (review, ship, ...)

Content:
  Review dimensions       — [installed via dimensions sub-flow | skipped]
  PR template             — [installed via PR template sub-flow | skipped]
  Plan guardrails         — [N configured via guardrails sub-flow | skipped]

Deferred:
  Form sections           — <F> sections deferred to the dashboard Setup tab; this run did not save them

Custom instructions:
  Edit the custom instructions of the skills in the dashboard Setup tab, group CUSTOM INSTRUCTIONS, cards Skills and Ship steps.

Migrated:
  .sdlc-v2/review-dimensions/  — imported from .sdlc/ (one line per migrate `changed[]` entry)
  ...

CI scripts needing an update:
  <script> — <action> (installed v<installedVersion>, current v<currentVersion>)
  ...
  Fix: run /setup again and choose Update, or call scaffold_ci({ updateOutdated: true }).
```

Only show sections that were actually created, updated, or migrated. Omit sections that were
skipped or unchanged. Show the `Deferred` block only when `formsDeferred` is true (Step 0 item 3).
Always show the `Custom instructions` block. This rule applies only to runs that reach Step 4.
The block is a pointer: `/setup` does not edit the lists of the `[instructions]` table. The
`instructions` list of the `plan-style` section is a different list. Step 3 asks for it when the
section is chosen, and the `plan-style` summary counts it.

The Setup tab opens only when the dashboard runs. The Setup tab pointer at the end of this step
gives its URL, or tells the user to run `/sdlc:dashboard` first.

The `CI scripts needing an update` block comes from `ciScriptDrift[]` of the latest drift
result: the Step 3c re-check when Step 3c made one, else Step 3b's `setup_prepare` call,
else Step 0's. Each entry is `{ script, installedVersion, currentVersion, action }`. Show
one line per entry whose `action` is `outdated` or `missing`. Any other `action` value
counts as `current`, the same rule as Step 3c. Omit the block when no entry is shown.

Two cases replace the block:

- **The Step 3c re-check returned a tool error.** There is no drift result. Step 3c already
  printed the error. Omit the block and print `Run /setup again to check the CI scripts.`
- **`ciScriptDriftError` of the latest drift result is not empty.** Print
  `CI script check failed. Tool error text (setup_prepare):`, then the value in a `text`
  fence. This is the only place that prints the drift error.

Print the Setup tab pointer last.

When `formsDeferred` is true, call no tool. Print
`Save the form sections in the dashboard Setup tab: <url>#setup`, with the `<url>` that Step 0 item 3
kept. When Step 0 item 3 kept a `previewUrl` (a T3 Code thread), print
`Save the form sections in the dashboard Setup tab: <previewUrl> (T3 preview tab)` instead. The form sections are not saved yet, so do not print a `Change the form sections later`
line.

Otherwise call `dashboard({ action: "status" })`:

| `dashboard({ action: "status" })` result | Print |
|---|---|
| `running` true | `Change the form sections later in the dashboard Setup tab: <url>#setup` |
| `running` false | `Change the form sections later in the dashboard Setup tab. Run /sdlc:dashboard, then open the Setup tab.` |
| tool error | the error by the tool error text rule of Step 0 item 3, with the label `Tool error text (dashboard):`, then the `running` false line |
| any result, `mainWorktree` false | also `The Setup tab changes the config of the main worktree of this repo.` |

---

## Idempotency

This skill is safe to re-run. Already-configured sections show `[set]` in Step 1 and are
skipped when the user replies `not-set` to the menu. `--force` skips the menu and selects
every section, including `[set]` ones. `setup_write_sections` /
`config.WriteSection` replace a section wholesale per key — writing a dotted leaf (e.g.
`plan.guardrails.<id>`, `plan.tasks`, `pr.labels`) replaces only that leaf and preserves siblings
automatically, no read-merge needed. `pr`'s own scalar fields and `pr-release` are the one
exception: `pr` must still be written as its top-level key wholesale, so "Writing config
files" explicitly re-reads and merges in every existing `[pr]` key that the run did not set
(`labels`, `releaseIntent` and the others) before that write.

Step 2b's `saveTarget` answer is never persisted — it lives only for the current run. A
rerun of `/setup` that selects a local section asks the save-target question again. Each
write is still a full-section write (same as any other section), so a rerun that answers
the same way produces the same files.

---

## DO NOT

- Run full-suite or wide-subset `promptfoo eval` automatically — a single targeted test
  scoped to the change is allowed; tight-loop retries are not.
- Invoke a companion sub-flow via the Agent tool — use the Skill/Read-and-follow pattern
  exclusively (`@setup-dimensions.md`, `@setup-pr-template.md`, etc. are markdown files this
  skill reads and follows inline, not subagents).
- Modify Jira templates directly — delegate to `/jira` via the Skill tool.
- Write config files using the Write or Edit tools directly — always go through
  `setup_write_sections` (or a companion sub-flow's own call to it).
- Skip AskUserQuestion for any user interaction — do not print questions and wait for
  freeform input, except at the two literal-chat-output points explicitly marked as such in
  Step 1 (Phases 1–4).
- Assume that the repo makes releases — always ask.
- Write the `pr` config key without first checking for and keeping every existing `[pr]`
  key that the run did not set (`labels`, `releaseIntent` and the others; see "Writing
  config files") — this is the one remaining wholesale-key write in this file.
- Write `plan.guardrails.<id>`, `plan.tasks`, `execute.guardrails.<id>`, or `pr.labels` as anything
  other than a dotted leaf — writing the `plan`/`execute`/`pr` top-level key instead would
  clobber whichever sibling value wasn't just configured.
- Skip Step 2b's save-target question when any id in `selectedIds` is a local.toml
  section — ask it once, even under `--force` or `--only`.
- Mix a config.toml section into the same `setup_write_sections` call as `target: "user"`
  — the call rejects it outright and nothing in that call is written.

---

## Gotchas

**`setup_prepare` must run from the project root.** It resolves the worktree main root
internally; if invoked from an unexpected working directory inside a detached checkout,
detection may return unexpected results.

**The `version` section needs `tag.enabled` and `versionFile.enabled`.** Write both keys
as booleans. Both `false` means the repo makes no releases. Send each stored `version` key
again, because the write replaces the table.

**Ship config is developer-local.** Ship preferences live in `.sdlc-v2/local.toml`
(gitignored) or in the user file (`~/.sdlc/local.toml` or `$SDLC_USER_CONFIG`) — never in
`.sdlc-v2/config.toml`. Each developer has their own ship preferences; see Step 2b for
which file a given run saves to.

**`setup_write_sections` is wholesale-per-leaf, not merge, at whatever key you name.** Each
call replaces exactly the keys it names — but a key can be a dotted path (`plan.guardrails.<id>`,
`plan.tasks`, `execute.guardrails.<id>`, `pr.labels`), and a dotted-path write replaces only that
leaf, leaving siblings under the parent table untouched with no read needed first. One
exception holds for guardrails: a key that replaces a whole guardrails table (`plan`,
`plan.guardrails`, `execute`, `execute.guardrails`) must keep every guardrail id already in
`config.toml`, or the call fails with `would remove guardrails` and writes nothing. To remove
one guardrail, send JSON null on `plan.guardrails.<id>` or `execute.guardrails.<id>`. When
`config.toml` holds a guardrails section as an array of tables (`[[plan.guardrails]]`), the
tool refuses every key inside that section and writes nothing. The tool also refuses a
call with a bad form field value and writes nothing: a text over 1024 bytes, a list over 64
entries, a number outside its min and max, a choice that is not an option, a bad
`version.pushAuth.secretName`, or a drift rate outside 0 to 1 (see "Writing config files",
step 5). `pr`'s own
fields, with `pr-release` merged into the same write, are the one other exception: they are
scalars, not a table, so they cannot be addressed as a
dotted leaf (`pr.titlePattern` would try to write a table where a string belongs, and fails)
— 3.pr must write the `pr` top-level key wholesale, which is why "Writing config files" still
explicitly re-reads and merges in every existing `[pr]` key that the run did not set
(`labels`, `releaseIntent` and the others) before that one write. The
`setup-pr-labels.md`, `setup-guardrails.md`, and `setup-execution-guardrails.md` companion
sub-flows write their own dotted leaves (`pr.labels`, `plan.guardrails.<id>`,
`execute.guardrails.<id>`) independently and need
no merge step of their own.

**Legacy per-section files are not migrated.** No tool reads or ingests `.claude/sdlc.json`,
`.claude/version.json`, `.claude/review.json`, or `.sdlc/*-config.json` / `.sdlc/review.json`.
They only matter while `.sdlc-v2/config.toml` is missing (config loading then refuses with
"legacy config layout detected"); after Step 0's `setup_init` creates `config.toml`, they are
ignored. This skill does not delete them.

**`state`/`summary` are computed by this skill, not returned by any tool.** If a future Go
tool version adds these fields to `setup_prepare`'s output, prefer the tool's values and
drop the LLM-native computation in Step 1 — this port note (Gap A) exists specifically
because that field does not exist yet.

---

## Learning Capture

After completing setup or encountering unexpected behavior, call:

```
learnings_log({action: "append", entry: "## YYYY-MM-DD — setup: <brief summary>\n<what happened, what was learned>"})
```

Record entries for: projects with unusual version file locations, migration edge cases,
legacy file conflicts, or user preferences that differ from defaults.

The next commit in this worktree includes the entry.

---

## See Also

- [`/ship`](../ship/SKILL.md) — end-to-end feature shipping pipeline
- [`/review`](../review/SKILL.md) — multi-dimension code review
- [`/jira`](../jira/SKILL.md) — Jira integration
- `setup-dimensions.md`, `setup-pr-template.md`, `setup-pr-labels.md`, `setup-guardrails.md`,
  `setup-execution-guardrails.md`, `setup-openspec.md`, `setup-plan-template.md` — companion
  sub-flows dispatched from Step 3
