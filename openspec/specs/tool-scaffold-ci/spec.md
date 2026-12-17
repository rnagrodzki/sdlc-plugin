# tool-scaffold-ci Specification

## Purpose
`scaffold_ci` copies the plugin's embedded CI scripts and GitHub workflow files into a user project and reports branch protection that affects release pushes. It is registered as internal to sdlc skills; `setup_write_sections` runs the same scaffold with `force` off after it writes the `version` section, and `validate` action `ci_script_drift` points to it as the fix for drift. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input and output fields
The tool SHALL accept two input fields and return the output fields below.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `force` | boolean | optional at call time; missing = `false` | `true` or `false` | Overwrite every file that already exists, current ones too, and migrate legacy `.js` files |
| `updateOutdated` | boolean | optional at call time; missing = `false` | `true` or `false` | Overwrite only files whose installed version is below the bundled version, migrate legacy `.js` files and create missing files; current files stay unchanged |

| Field | Meaning |
|---|---|
| `root` | Absolute path of the worktree the files were written under |
| `mode` | Overwrite mode of the call: `default`, `force` or `updateOutdated` |
| `warnings` | Warning strings; an empty list when there are none |
| `files` | One entry per manifest file, in manifest order: `path`, `action`, `installedVersion`, `currentVersion`, `group` |
| `protection` | Branch protection report: `hasRulesets`, `hasClassicProtection`, `defaultBranch`, `rulesetNames`, `notes` |
| `next` | Next-step guidance (see the guidance requirement) |

- Annotations: `Title: "Scaffold CI workflow files"`, `ReadOnly: false`, `Destructive: true`, `Idempotent: true`, `OpenWorld: true`. `OpenWorld` is `true` because the branch protection check runs `gh api`.

#### Scenario: Force omitted
- **WHEN** the caller passes `{}`
- **THEN** the tool runs with `force: false`
- **AND** the advertised input schema does not list `force` as required

#### Scenario: updateOutdated omitted
- **WHEN** the caller passes `{}`
- **THEN** the tool runs with `updateOutdated: false`
- **AND** the advertised input schema does not list `updateOutdated` as required

#### Scenario: Fresh project
- **WHEN** the tool runs with `force: false` in a project with no `.github/` files
- **THEN** `files` has 8 entries, each with `action: created`
- **AND** `warnings` is an empty list

### Requirement: File manifest
The tool SHALL manage exactly the 8 files below, under the active worktree root, in this order.

| `path` | `group` | Legacy path | Version marker in the file |
|---|---|---|---|
| `.github/scripts/check-changelog.cjs` | `changelog` | `.github/scripts/check-changelog.js` | `const CHECK_CHANGELOG_SCRIPT_VERSION = N` |
| `.github/workflows/check-changelog.yml` | `changelog` | none | `# check-changelog-version: N` |
| `.github/scripts/release-on-main.cjs` | `release` | none | `const RELEASE_ON_MAIN_SCRIPT_VERSION = N` |
| `.github/workflows/release-on-main.yml` | `release` | none | `# release-on-main-version: N` |
| `.github/scripts/verify-release-intent.cjs` | `release` | none | `const VERIFY_RELEASE_INTENT_SCRIPT_VERSION = N` |
| `.github/workflows/verify-release-intent.yml` | `release` | none | `# verify-release-intent-version: N` |
| `.github/scripts/promote-release.cjs` | `release` | none | `const PROMOTE_RELEASE_SCRIPT_VERSION = N` |
| `.github/workflows/promote-release.yml` | `release` | none | `# promote-release-version: N` |

- `currentVersion` is the marker number in the embedded file.
- `installedVersion` is the marker number in the file on disk (the new path first, else the legacy path); `null` when neither exists.
- A file with no marker counts as version `1`.
- The tool never creates, reports, or deletes `.github/scripts/retag-release.cjs` or `.github/workflows/retag-release.yml`.

#### Scenario: Files land on disk
- **WHEN** the tool runs in a fresh project with releases on
- **THEN** each of the 8 paths exists under the project root

#### Scenario: Old retag-release install left alone
- **WHEN** the project already has `.github/workflows/retag-release.yml`
- **THEN** the file is unchanged after the tool runs with `force: true`
- **AND** no `files` entry names it

### Requirement: Per-file action
The tool SHALL choose one `action` per manifest file from this table, and SHALL write the file only for `created`, `overwritten`, and `migrated`.

| New path exists | Legacy path exists | `force` | `updateOutdated` | Installed < current | `action` | Effect |
|---|---|---|---|---|---|---|
| no | yes | true | false | any | `migrated` | Write new file, then delete legacy file |
| no | yes | false | true | any | `migrated` | Write new file, then delete legacy file |
| no | yes | false | false | any | `outdated` | Warning `Legacy file found: <legacy> → run scaffold_ci with updateOutdated true to migrate to <path>` |
| no | no | any | any | n/a | `created` | Write file and folders if releases are on |
| yes | any | true | false | any | `overwritten` | Write new file |
| yes | any | false | true | yes | `overwritten` | Write new file. When the old file has no version marker, warning `<path> had no version marker, so it counted as v1 and was overwritten with v<C>. Git keeps the old content of a committed file.` |
| yes | any | false | true | no | `skipped` | None |
| yes | any | false | false | yes | `outdated` | Warning `<path> is outdated (installed: v<I>, current: v<C>). Run scaffold_ci with updateOutdated true to update.` |
| yes | any | false | false | no | `skipped` | None |

#### Scenario: Second run without force skips
- **WHEN** the tool runs twice with `force: false`
- **THEN** every entry of the second run has `action: skipped`

#### Scenario: Second run with force overwrites
- **WHEN** the tool runs once, then again with `force: true`
- **THEN** every entry of the second run has `action: overwritten`

#### Scenario: Legacy file without force
- **WHEN** `.github/scripts/retag-release.js` exists and `.github/scripts/retag-release.cjs` does not, and `force` is `false`
- **THEN** the `.github/scripts/retag-release.cjs` entry has `action: outdated`
- **AND** the legacy file is not deleted

#### Scenario: Legacy file migrated with force
- **WHEN** the same legacy file exists and `force` is `true`
- **THEN** the entry has `action: migrated`
- **AND** `.github/scripts/retag-release.js` is deleted and `.github/scripts/retag-release.cjs` exists

#### Scenario: updateOutdated updates an outdated file
- **WHEN** `.github/workflows/release-on-main.yml` holds `# release-on-main-version: 1`
- **AND** the tool runs with `updateOutdated: true`
- **THEN** the entry of that file has `action: overwritten`

#### Scenario: updateOutdated keeps a current file
- **WHEN** `.github/workflows/release-on-main.yml` holds the current version marker and a local edit
- **AND** the tool runs with `updateOutdated: true`
- **THEN** the entry of that file has `action: skipped`
- **AND** the local edit is still in the file

#### Scenario: Second run with updateOutdated skips
- **WHEN** the tool runs twice with `updateOutdated: true`
- **THEN** every entry of the second run has `action: skipped`

#### Scenario: Releases off in a fresh project
- **WHEN** `[version]` turns releases off and no CI file is installed
- **THEN** every entry has `action: skipped`
- **AND** `.github/` has no new file
- **AND** `warnings` has one entry `Releases are off in .sdlc-v2/config.toml: no new CI file was created.`

#### Scenario: Releases off with an old file
- **WHEN** `[version]` turns releases off and an installed file is older than the current version
- **THEN** its entry has `action: outdated` with no force input

#### Scenario: Version section that cannot be read
- **WHEN** the `[version]` section cannot be read
- **THEN** the actions are the same as with releases on

### Requirement: Push-auth secret rewrite
The tool SHALL read `version.pushAuth.secretName` from `.sdlc-v2/config.toml`. When it is set and differs from `RELEASE_TOKEN`, the tool SHALL replace every `secrets.RELEASE_TOKEN` with `secrets.<secretName>` in `release-on-main.yml` and `promote-release.yml` before writing them.

- The rewrite does not depend on `version.method`.
- The `secrets.GITHUB_TOKEN` fallback stays in the two files.
- All other files are written unchanged.
- With `secretName` unset or equal to `RELEASE_TOKEN`, all files are byte-identical to the embedded payloads.
- A `[version]` read failure other than "not found" adds warning `reading version config: <cause>` and the run continues without a rewrite.

#### Scenario: Custom secret for any method
- **WHEN** `.sdlc-v2/config.toml` sets `version.method` to `push`, `pr`, or `push-with-secret` and `version.pushAuth.secretName = "MY_BOT"`
- **THEN** the two workflows contain `secrets.MY_BOT` and no `secrets.RELEASE_TOKEN`
- **AND** they still contain `secrets.GITHUB_TOKEN`

#### Scenario: Default secret name leaves payloads unchanged
- **WHEN** `version.pushAuth.secretName` is `RELEASE_TOKEN`
- **THEN** the two workflows are byte-identical to the embedded payloads

### Requirement: Secret name validation
The tool SHALL reject a non-default `version.pushAuth.secretName` that is not a legal GitHub Actions secret name with a `DomainError`, before writing any file.

- Legal: letters, digits, and underscores; does not start with a digit; does not start with `GITHUB_` (any case).

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Illegal `secretName` | `DomainError` | `version.pushAuth.secretName "<name>" is not a valid GitHub Actions secret name` / use letters, digits, underscores; fix it in `.sdlc-v2/config.toml`, then run `scaffold_ci` again |

#### Scenario: Illegal secret names are rejected
- **WHEN** `secretName` is one of `1BAD`, `MY-BOT`, `MY BOT`, `GITHUB_BOT`, `a.b`, `x'y`
- **THEN** the result is a `DomainError`
- **AND** `.github/workflows/release-on-main.yml` is not written

### Requirement: Branch protection check
The tool SHALL check the project's default branch for rulesets and classic branch protection after writing files, and SHALL never fail because of this check.

Order of calls in one `scaffold_ci` run:

```mermaid
sequenceDiagram
    participant Skill
    participant scaffold_ci
    participant FS
    participant git
    participant gh
    Skill->>scaffold_ci: "scaffold_ci({force})"
    scaffold_ci->>FS: read .sdlc-v2/config.toml [version]
    scaffold_ci->>FS: read, delete legacy, write the 10 files
    scaffold_ci->>git: remote get-url origin
    scaffold_ci->>gh: "api repos/OWNER/REPO --jq .default_branch"
    scaffold_ci->>gh: "api repos/OWNER/REPO/rulesets"
    scaffold_ci->>gh: "api repos/OWNER/REPO/branches/BRANCH/protection"
    scaffold_ci-->>Skill: files, warnings, protection, next
```

| Step result | Effect on `protection` |
|---|---|
| No `origin` remote | note `no git remote 'origin' found — skipping branch protection check`; stop |
| Remote URL has no owner/repo | note `could not parse owner/repo from remote "<url>": <cause>`; stop |
| Default-branch `gh api` fails or is empty | note `could not reach GitHub via gh api (is gh installed and authenticated?) — skipping branch protection check`; stop |
| Rulesets call fails | note `could not query repository rulesets (insufficient gh permissions, or none configured)` |
| Rulesets reply is not JSON | note `could not parse rulesets response: <cause>` |
| Rulesets reply is a list | `rulesetNames` = their names; `hasRulesets` = list not empty |
| Protection call succeeds | `hasClassicProtection: true` |
| Either kind found | note `branch protection is active on "<branch>" — release pushes need a token on the ruleset bypass list (see scaffold next steps); tag rulesets need the same bypass entry` |
| Neither found | note `no branch protection detected on "<branch>"` |

- `rulesetNames` and `notes` are empty lists, never null.

#### Scenario: No remote
- **WHEN** the project has no `origin` remote
- **THEN** `protection.defaultBranch` is empty, both flags are `false`, and `notes` has exactly one entry
- **AND** the tool still returns success

#### Scenario: Rulesets and classic protection found
- **WHEN** gh reports default branch `main`, rulesets `main-protection` and `release-guard`, and a protection object for `main`
- **THEN** `hasRulesets` and `hasClassicProtection` are `true` and `rulesetNames` is `["main-protection", "release-guard"]`
- **AND** a note mentions the bypass list

#### Scenario: gh unavailable
- **WHEN** `origin` exists but every gh call fails
- **THEN** `defaultBranch` is empty and a note mentions gh

### Requirement: Next-step guidance
The tool SHALL set `next` from the protection result and the configured secret name. The text SHALL NOT depend on `version.method`.

| Case | `next` contains |
|---|---|
| No protection, no custom secret | `No branch protection detected.` and that both `"push"` and `"pr"` delivery methods will work |
| No protection, custom `secretName` | The above plus `The release workflows read secret <name> first (then fall back to GITHUB_TOKEN)`, the PAT scopes `Contents, Pull requests, Actions`, and the bypass list |
| Protection found | `Branch protection/rulesets detected on "<branch>"`, `GH013`, `Pick one:` with 3 options: GitHub App (`RELEASE_APP_CLIENT_ID`, `RELEASE_APP_PRIVATE_KEY`, bypass list), Admin PAT stored as `secret <secretName or RELEASE_TOKEN>`, and `method = "pr"`; the `~ALL` / `~DEFAULT_BRANCH` status-check advice; link `docs/versioning.md#protected-branches-and-rulesets` |
| Every case | Ends with `promote-release.yml was also scaffolded — use Actions > SDLC Promote Release to promote an RC to a final release without creating a PR.` |

#### Scenario: Protection with no secret configured
- **WHEN** rulesets are found on `main` and `secretName` is unset
- **THEN** `next` contains `secret RELEASE_TOKEN`

#### Scenario: Protection with custom secret
- **WHEN** rulesets are found and `secretName` is `RELEASE_APP_TOKEN`
- **THEN** `next` contains `secret RELEASE_APP_TOKEN`

#### Scenario: Default secret adds no secret note
- **WHEN** no protection is found and `secretName` is `RELEASE_TOKEN`
- **THEN** `next` does not contain `read secret`

### Requirement: Payload content
The tool SHALL install payloads that match this repo's own checked-in `.github/` copies, and whose `.cjs` scripts read only `.sdlc-v2/config.toml`.

- Each embedded payload is byte-identical to the same path under this repo's `.github/`.
- No written `.cjs` file references `.sdlc-v2/config.json`, `.sdlc/config.json`, or `.claude/sdlc.json`.

#### Scenario: Written scripts read the TOML config only
- **WHEN** the tool runs in a fresh project
- **THEN** each of the 4 written `.cjs` files contains `.sdlc-v2/config.toml`
- **AND** none contains `.sdlc/config.json` or `.claude/sdlc.json`

### Requirement: Infrastructure errors
The tool SHALL stop and return an `InfraError` on the file-system failures below. Files written before the failure stay on disk.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Active worktree root cannot be resolved | `InfraError` | `resolve project root: <cause>` / run `git rev-parse --show-toplevel`, fix, retry |
| Embedded payload missing | `InfraError` | `embedded payload "<name>" not found` / update or reinstall the plugin |
| Installed file cannot be checked or read | `InfraError` | `check installed version of CI script <path>: <cause>` / check read permission |
| Legacy file cannot be deleted after the new file is written | `InfraError` | `remove legacy <file>: <cause> (the new file <path> is already written)` / delete it by hand |
| Folder cannot be created | `InfraError` | `mkdir <dir>: <cause>` / remove the blocking file, make the parent writable |
| File cannot be written | `InfraError` | `write <file>: <cause>` / check write permission and disk space |

#### Scenario: Unwritable destination
- **WHEN** a destination file cannot be written
- **THEN** the result is an `InfraError` whose message starts with `write `

### Requirement: Active worktree write root
The tool SHALL resolve its root with `git rev-parse --show-toplevel` (the active worktree), read `.sdlc-v2/config.toml` under that root, write every manifest file under it, and return it as `root`.

#### Scenario: Called from a linked worktree
- **WHEN** the tool runs from a linked worktree of a repo whose main worktree is on another branch
- **THEN** the 8 files are written under the linked worktree
- **AND** no file under the main worktree's `.github/` changes
- **AND** `root` is the linked worktree path

### Requirement: Conflicting overwrite inputs
The tool SHALL return a `DomainError` and SHALL NOT read or write any file when both `force` and `updateOutdated` are `true`.

#### Scenario: Both inputs true
- **WHEN** the caller passes `{ "force": true, "updateOutdated": true }` in a project with no `.github/` files
- **THEN** the result is a `DomainError` with the message `force and updateOutdated cannot both be true`
- **AND** no file exists under `.github/`

### Requirement: Atomic file writes
The tool SHALL write each file to a temporary file in the destination folder and then rename it over the destination. A failed write SHALL leave the old file content in place.

- A migration writes the new file first and deletes the legacy `.js` file after it. A failed migration write keeps the legacy file.
- An overwrite keeps the permission bits of the existing file. A new file gets mode `0644`.

#### Scenario: Migration write fails
- **WHEN** `.github/scripts/check-changelog.js` exists and a folder blocks `.github/scripts/check-changelog.cjs`
- **AND** the tool runs with `updateOutdated: true`
- **THEN** the result is an `InfraError` whose message starts with `write `
- **AND** `.github/scripts/check-changelog.js` keeps its content

#### Scenario: Overwrite keeps the file mode
- **WHEN** `.github/workflows/release-on-main.yml` has mode `0755` and holds `# release-on-main-version: 1`
- **AND** the tool runs with `updateOutdated: true`
- **THEN** the file holds the bundled content and still has mode `0755`

#### Scenario: Write fails in a read-only folder
- **WHEN** `.github/workflows/` has mode `0555` and holds `release-on-main.yml` with `# release-on-main-version: 1`
- **AND** the tool runs with `updateOutdated: true`
- **THEN** the result is an `InfraError`
- **AND** `release-on-main.yml` keeps its old content

### Requirement: Installed file size limit
The tool SHALL read at most 1048576 bytes (1 MiB) of each installed CI file. A larger file SHALL give a `DataError` in every mode, with the message `check installed version of CI script <path>: read <file>: installed CI file is too large: <size> bytes, over the 1048576 byte limit` and the Suggestion `The installed file is larger than 1 MiB, so it is not a plugin CI file. Restore the file with git or delete it. Then run the same call again.`

#### Scenario: File at the limit
- **WHEN** an installed CI file is exactly 1048576 bytes
- **THEN** the tool reads the file and chooses an action for it

#### Scenario: File above the limit
- **WHEN** an installed CI file is 1048577 bytes
- **AND** the tool runs with `force: true`
- **THEN** the result is a `DataError`
- **AND** the file is unchanged

### Requirement: No new CI file with releases off
When `[version]` turns releases off (see the `releases-off` spec), the tool SHALL create no file that is not installed, in every mode. Such a file SHALL get `action: skipped`, and the call SHALL add one warning. When `[version]` cannot be read, the tool SHALL count releases as on and add a warning with the read error. All other actions SHALL stay the same.

#### Scenario: Next step
- **WHEN** releases are off and at least one file was not created for that reason
- **THEN** `next` is `Releases are off. To make releases again, set version.tag.enabled or version.versionFile.enabled to true, then run scaffold_ci. That run gives the branch protection and push auth steps.` in place of the text of "Next-step guidance"

#### Scenario: Force
- **WHEN** releases are off, no CI file is installed and `force` is `true`
- **THEN** every entry has `action: skipped`
