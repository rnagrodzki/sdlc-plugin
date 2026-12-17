## MODIFIED Requirements

### Requirement: Release intent setting read
After the title check and before any other check, push or `gh` call, the tool SHALL read `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root, and `[version]` when that key is absent (see the `releases-off` spec). A config that does not parse, a legacy config layout or a bad value SHALL return a `DataError`. Any other read error SHALL return an `InfraError`. Each error has a Suggestion and its Cause. The tool description names both reads and both error classes.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** the release checks run as with `"ask"`

#### Scenario: Config that does not parse
- **WHEN** `.sdlc-v2/config.toml` is not valid TOML
- **THEN** the tool returns a `DataError` whose message starts with `[pr] of .sdlc-v2/config.toml is not valid TOML:`
- **AND** the suggestion is `Fix .sdlc-v2/config.toml so that it parses, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Legacy config layout
- **WHEN** `.sdlc-v2/config.toml` has a `schemaVersion` field, or a legacy config file exists and `.sdlc-v2/config.toml` does not
- **THEN** the tool returns a `DataError` whose message starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the suggestion is `Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **THEN** the tool returns an `InfraError` whose message starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the suggestion is `Check that .sdlc-v2/config.toml is a readable file, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** the tool returns a `DataError` with the message `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off"`
- **AND** the suggestion is `Set [pr] releaseIntent to "ask" or "off", or delete the key, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Upper-case value
- **WHEN** `[pr]` holds `releaseIntent = "OFF"`
- **THEN** the tool returns a `DataError` that names `"OFF"`

#### Scenario: Value that is not a string
- **WHEN** `[pr]` holds `releaseIntent = 1`
- **THEN** the tool returns a `DataError` that names `1`

#### Scenario: Blank title stops first
- **WHEN** `title` is blank
- **THEN** the tool returns the `title is required` `DomainError` before the config read

#### Scenario: Releases off and no key
- **WHEN** `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** the tool makes no release check and adds no release label

#### Scenario: Version section that cannot be read
- **WHEN** `[pr]` has no `releaseIntent`
- **AND** the read of `[version]` fails with an error that is not a parse error or a legacy layout
- **THEN** the tool returns an `InfraError` whose message starts with `read [version] of .sdlc-v2/config.toml:`
- **AND** no push and no `gh` command runs

### Requirement: Release fields ignored when release intent is off
When the release intent is `"off"`, the tool SHALL skip every release check, add no release label or markers, return no `releaseIntent`, and remove no stale `release:*` label. It SHALL ignore the sent release fields and add one `warnings` line that names them, on the create and the update path.

#### Scenario: Unattended run with feat commits
- **WHEN** the release intent is `"off"`
- **AND** `pr_apply` is called with `autoMode: true` and no release fields
- **AND** a commit since the last tag is `feat: add widget`
- **THEN** the PR is created
- **AND** no release label is applied
- **AND** the body has no release markers
- **AND** the output has no `releaseIntent` and no `warnings`

#### Scenario: Sent level and source ignored
- **WHEN** the release intent is `"off"`
- **AND** the call sends `releaseLevel: "minor"` and `releaseSource: "config"`
- **THEN** the PR is created with no release label
- **AND** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releaseLevel, releaseSource. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Sent pre-release ignored
- **WHEN** the release intent is `"off"` and the call sends only `releasePreRelease: "rc"`
- **THEN** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releasePreRelease. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Sent notes ignored
- **WHEN** the release intent is `"off"` and the call sends only `releaseNotes`
- **THEN** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releaseNotes. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Sent skip fields ignored
- **WHEN** the release intent is `"off"`
- **AND** the call sends `skipReleaseCheck: true` and `skipReleaseReason: "x"`
- **THEN** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored skipReleaseCheck, skipReleaseReason. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Values that ask rejects are ignored
- **WHEN** the release intent is `"off"`
- **AND** the call sends `releaseLevel: "huge"` and `releaseSource: "robot"`, or `autoMode: true` with `releaseSource: "user"`
- **THEN** the PR is created with no error
- **AND** `warnings` names the sent fields as ignored

#### Scenario: Draft and base warnings follow the release warning
- **WHEN** the release intent is `"off"` and an open PR exists for the branch
- **AND** the call sends `releaseLevel`, `draft: true` and `base`
- **THEN** `warnings` holds the release line first, then the `draft` line, then the `base` line

#### Scenario: Skip flag false is not sent
- **WHEN** the release intent is `"off"`
- **AND** the call sends `skipReleaseCheck: false` and no other release field
- **THEN** the PR is created
- **AND** `warnings` is absent

#### Scenario: All six fields sent
- **WHEN** the release intent is `"off"` and the call sends all six release fields
- **THEN** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Update with no release fields
- **WHEN** the release intent is `"off"` and an open PR exists for the branch
- **AND** the call sends no release fields
- **THEN** the PR is updated with `gh pr edit`
- **AND** no label call runs and `warnings` is absent

#### Scenario: Update path warning
- **WHEN** the release intent is `"off"` and an open PR exists for the branch
- **AND** the call sends `releaseLevel: "minor"` and `releaseNotes`
- **THEN** the PR is updated with `gh pr edit`
- **AND** `warnings` has the line `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releaseLevel, releaseNotes. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`

#### Scenario: Minimal call with release intent off
- **WHEN** the release intent is `"off"`
- **AND** `pr_apply` is called with only `title` and `body`
- **THEN** the PR is created or updated with no release label

#### Scenario: Create with release intent off and a sent level
- **WHEN** the release intent is `"off"` and the call sends `releaseLevel: "minor"`
- **THEN** `created` is `true`
- **AND** `releaseIntent` is absent
- **AND** `next` is `PR created. If verify-pipeline is configured, call verify_pipeline_classify next.`
