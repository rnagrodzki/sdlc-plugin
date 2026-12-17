## ADDED Requirements

### Requirement: No new CI file with releases off
When `[version]` turns releases off (see the `releases-off` spec), the tool SHALL create no file that is not installed, in every mode. Such a file SHALL get `action: skipped`, and the call SHALL add one warning. When `[version]` cannot be read, the tool SHALL count releases as on and add a warning with the read error. All other actions SHALL stay the same.

#### Scenario: Next step
- **WHEN** releases are off and at least one file was not created for that reason
- **THEN** `next` is `Releases are off. To make releases again, set version.tag.enabled or version.versionFile.enabled to true, then run scaffold_ci. That run gives the branch protection and push auth steps.` in place of the text of "Next-step guidance"

#### Scenario: Force
- **WHEN** releases are off, no CI file is installed and `force` is `true`
- **THEN** every entry has `action: skipped`

## MODIFIED Requirements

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
