## MODIFIED Requirements

### Requirement: Version diagnostics gating
The tool SHALL add version diagnostics only when `.sdlc-v2/config.toml` reads cleanly and has a `version` section that does not turn releases off, and SHALL turn every diagnostic failure into a warning.

| Output field | Meaning |
|---|---|
| `versionConfig` | Resolved `version` section: `preRelease`, `preReleasePolicy`, `method`, `pushAuth`, `tag`, `versionFile`, `changelog` |
| `versionSource` | `path`, `type`, `version` of the current version |
| `tags` | `all`, `atHead`, `latest`, `tagPrefix` |
| `idempotency` | `alreadyBumped`, `tagAtHead` |
| `versionDivergence` | `fileVersion`, `tagVersion`, `message` |
| `bumpOptions` | One entry per level: `level`, `result`, `current`, `rcNext`, `suggestedPreRelease` |
| `existingRCs` | Map: bump result version → existing RC tags for it |
| `commitsSinceTag` | `git log --oneline` lines since the last release tag |
| `conventionalSummary` | `breaking`, `feat`, `fix`, `other`, `total`, `suggest` |
| `changelogExists` | Whether the changelog file exists |
| `defaultBranch` / `onDefaultBranch` | Detected default branch; whether the current branch equals it |

- No `version` section, releases off, no `.sdlc-v2/config.toml`, or a config read error: every field above is absent (`changelogExists` and `onDefaultBranch` are `false`).
- A missing `config.toml` and releases off add no warning. Any other config read error (for example an unknown top-level key) adds the warning `version config unreadable, version diagnostics skipped: <error>`, and `ok` stays `true`.
- Warning prefixes: `defaultBranch:`, `version detection failed:`, `fetchTags:`, `tags:`, `allTags:`, `tagsAtHead:`, `bump <level>:`, `commitsSinceTag:`.
- A version-file read failure stops the diagnostics early: `bumpOptions`, `tags.all`, and `tags.atHead` are empty, and `ok` stays `true`.
- Side effect: `git fetch --tags --force` runs in the active worktree whenever diagnostics run, unless the version-file read fails first.

#### Scenario: No version config
- **WHEN** the config has no `version` section
- **THEN** `versionSource`, `bumpOptions`, `tags`, `commitsSinceTag`, `conventionalSummary`, and `versionConfig` are absent
- **AND** `defaultBranch` is empty

#### Scenario: Bad version config
- **WHEN** `.sdlc-v2/config.toml` has a `version` section with only `tag.enabled = false`
- **THEN** `ok` is `true` and `errors` is empty
- **AND** `versionConfig` and `bumpOptions` are absent
- **AND** `warnings` contains `version config unreadable, version diagnostics skipped:` followed by the config error

#### Scenario: Version file missing
- **WHEN** `version.versionFile.enabled` is `true` and the file cannot be read
- **THEN** `ok` is `true` and `errors` is empty
- **AND** `warnings` contains `version detection failed`

#### Scenario: Releases off
- **WHEN** `tag.enabled` and `versionFile.enabled` are both `false` in the `version` section
- **THEN** `versionConfig` and `bumpOptions` are absent
- **AND** `warnings` has no version entry
- **AND** no `git fetch --tags` runs

### Requirement: Release intent mode
The tool SHALL return the top-level field `releaseIntentMode` from `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root. The value is `"ask"` or `"off"`. With no file, no `[pr]` section or no key, the tool reads `[version]`: the value is `"off"` when releases are off (see the `releases-off` spec), else `"ask"`. The field is set also when the repo has no `[version]` section. The tool description names both reads, the field and its two values.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** `releaseIntentMode` is `"ask"`
- **AND** `errors` is empty

#### Scenario: No config file
- **WHEN** the main worktree root has no `.sdlc-v2/config.toml`
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `releaseIntentMode` is `"ask"`

#### Scenario: Key absent
- **WHEN** `[pr]` holds `titlePattern` and no `releaseIntent`
- **THEN** `releaseIntentMode` is `"ask"`

#### Scenario: Release intent off
- **WHEN** `[pr]` holds `releaseIntent = "off"`
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: No version section
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the config has no `[version]` section
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: Releases off and no key
- **WHEN** `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: Releases off and ask
- **WHEN** `[pr]` holds `releaseIntent = "ask"` and `[version]` turns releases off
- **THEN** `releaseIntentMode` is `"ask"`

### Requirement: Release intent read errors
The tool SHALL add one `errors` entry, and so set `ok` to `false`, when the `[pr]` section cannot be read, when the `[version]` section cannot be read and the key is absent, or when `releaseIntent` is not exactly the string `"ask"` or `"off"`. Values are case-sensitive. A read error leaves `releaseIntentMode` empty. An entry about `[version]` has the text of the `[pr]` entry with `[version]` in place of `[pr]`. The tool description names each `errors` route.

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `errors` has the entry `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off". Set [pr] releaseIntent to "ask" or "off", or delete the key, then call pr_prepare again.`
- **AND** `ok` is `false`

#### Scenario: Upper-case value
- **WHEN** `[pr]` holds `releaseIntent = "OFF"`
- **THEN** `errors` has one entry that names `"OFF"` and both allowed values

#### Scenario: Value that is not a string
- **WHEN** `[pr]` holds `releaseIntent = 1`
- **THEN** `errors` has one entry that names `1` and both allowed values

#### Scenario: Config that does not parse
- **WHEN** `.sdlc-v2/config.toml` is not valid TOML
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `[pr] of .sdlc-v2/config.toml is not valid TOML:`
- **AND** the entry ends with `Fix .sdlc-v2/config.toml so that it parses, then call pr_prepare again.`
- **AND** `releaseIntentMode` is `""`

#### Scenario: Legacy config layout
- **WHEN** `.sdlc-v2/config.toml` has a `schemaVersion` field
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet, then call pr_prepare again.`

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Check that .sdlc-v2/config.toml is a readable file, then call pr_prepare again.`
- **AND** `releaseIntentMode` is `""`

#### Scenario: Version section that cannot be read
- **WHEN** `[pr]` has no `releaseIntent`
- **AND** the read of `[version]` fails
- **THEN** `errors` has one entry that starts with `read [version] of .sdlc-v2/config.toml:`
- **AND** `releaseIntentMode` is `""`

### Requirement: Next line with release intent off
When `errors` is empty and `releaseIntentMode` is `"off"`, the tool SHALL set `next` to `Call pr_apply with title and body. The release intent is "off": send no release fields (releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason).` This row comes right after the `errors` row of "Next guidance", before the `alreadyBumped` row. It names the same fields, in the same order, as the `pr_apply` warning.

#### Scenario: Release intent off
- **WHEN** all checks pass and `releaseIntentMode` is `"off"`
- **THEN** `next` is `Call pr_apply with title and body. The release intent is "off": send no release fields (releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason).`

#### Scenario: Release intent off wins over already bumped
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** `idempotency.alreadyBumped` is `true`
- **THEN** `next` is the `"off"` text

#### Scenario: Bad setting
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `next` is `Fix the errors above, then call pr_prepare again.`
