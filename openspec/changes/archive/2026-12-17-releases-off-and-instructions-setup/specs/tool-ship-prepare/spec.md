## MODIFIED Requirements

### Requirement: Release intent setting read
The tool SHALL read `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root and return it as `releaseIntentMode`: `"ask"` or `"off"`. When the config-version gate passes or is skipped, no file, no `[pr]` section or no key gives `"off"` when `[version]` turns releases off, else `"ask"`. A read error, or a value other than the exact string `"ask"` or `"off"` SHALL add one `errors` entry and leave `releaseIntentMode` empty. The tool description names both reads.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** `releaseIntentMode` is `"ask"`
- **AND** `flags.bump` is `"patch"`
- **AND** `next` is `Confirm release level, then call ship_state with action:"begin-step" for the first step in flags.steps.`

#### Scenario: Release intent off
- **WHEN** `[pr]` holds `releaseIntent = "off"`
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: Config that does not parse
- **WHEN** the `[pr]` read fails because `.sdlc-v2/config.toml` is not valid TOML
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has an entry `[pr] of .sdlc-v2/config.toml is not valid TOML: <error>. Fix .sdlc-v2/config.toml so that it parses, then call ship_prepare again.`
- **AND** `releaseIntentMode` is `""`
- **AND** no state file is written

#### Scenario: Same advice as pr_apply
- **WHEN** a `[pr]` read fails or the value is bad
- **THEN** the `errors` entry is the message, then the suggestion, of the error that `pr_apply` returns for the same state, with `ship_prepare` in place of `pr_apply`

#### Scenario: Empty mode with no config read
- **WHEN** the call runs the `--gc` path, or the config-version gate fails
- **THEN** `releaseIntentMode` is `""`

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `errors` has the entry `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off". Set [pr] releaseIntent to "ask" or "off", or delete the key, then call ship_prepare again.`
- **AND** `releaseIntentMode` is `""`
- **AND** `next` is `Fix the errors above, then call ship_prepare again.`

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has an entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Check that .sdlc-v2/config.toml is a readable file, then call ship_prepare again.`

#### Scenario: Releases off and no key
- **WHEN** `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** `releaseIntentMode` is `"off"`
- **AND** `flags.bump` is absent

### Requirement: Bump inputs with release intent off
With `releaseIntentMode` `"off"`, the tool SHALL resolve no bump: `flags.bump` and `sources.bump` are absent. A non-empty `bump` input with `pr` in the step list SHALL add an `errors` entry. The check reads the raw `bump` input, not `sources.bump`. A local `ship.bump` with no `bump` input SHALL add one warning. A default bump or a `version.preRelease` or `version.preReleasePolicy` rule SHALL be ignored with no message. With `"ask"`, `flags.bump` is never empty.

#### Scenario: No bump input
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the input has no `bump` and the local files have no `ship.bump`
- **THEN** `flags.bump` is absent
- **AND** `errors` and `warnings` hold no bump entry
- **AND** `next` is `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.`

#### Scenario: CLI bump refused
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` and `pr` is in the step list
- **THEN** `errors` has the entry `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off) — remove --bump, or set [pr] releaseIntent to "ask". If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`
- **AND** no state file is written

#### Scenario: CLI bump refused with a pre-release label
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` with `pr` in the step list
- **AND** config sets `version.preRelease = "rc"`
- **THEN** `errors` has the same `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off)` entry

#### Scenario: Local bump warned
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** `.sdlc-v2/local.toml` `[ship]` sets `bump = "minor"` and the input has no `bump`
- **THEN** `warnings` has the line `ship.bump "minor" is ignored: the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off).`
- **AND** `flags.bump` is absent

#### Scenario: CLI bump without the pr step
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` and `pr` is not in the step list
- **THEN** `errors` has only the existing entry `--bump "minor" specified but pr step is skipped — resolve by removing --bump or adding "pr" to ship.steps.`

#### Scenario: CLI bump refused with a local bump
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** the call passes `bump:"minor"` with `pr` in the step list, and `.sdlc-v2/local.toml` `[ship]` sets `bump = "major"`
- **THEN** `errors` has the `--bump "minor" specified but the release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off)` entry
- **AND** `warnings` holds no bump entry

#### Scenario: Pre-release label ignored
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** config sets `version.preRelease = "rc"` and the input has no `bump` and the local files have no `ship.bump`
- **THEN** `flags.bump` is absent
- **AND** `errors` and `warnings` hold no bump entry

#### Scenario: End report and run card show no bump
- **WHEN** `releaseIntentMode` is `"off"` and the state is written
- **THEN** `ship_state` read returns an empty `reportData.bump`
- **AND** the end report and the run card show no bump item

#### Scenario: Old state with no mode key
- **WHEN** a state file has no `releaseIntentMode` key and `flags.bump` is `"minor"`
- **THEN** `ship_state` read returns no `releaseIntentMode`
- **AND** the end report shows `bump minor`

#### Scenario: Release intent off drops the bump
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the input has no `bump`
- **THEN** `flags.bump` is absent
- **AND** `sources.bump` is absent

### Requirement: Release intent state key
On a clean validation the tool SHALL also seed the state key `releaseIntentMode`: `"ask"` or `"off"`, the release intent when the run started (see "Release intent setting read"). A resumed run reads it from the state file. A state file written before this key existed has no key, and its readers treat it as `"ask"`.

#### Scenario: Release intent stored
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the call succeeds
- **THEN** the state file has `releaseIntentMode: "off"`
- **AND** the state file `flags` has no `bump`

### Requirement: Next line with release intent off
On the normal path with no `errors` and `releaseIntentMode` `"off"`, the tool SHALL set `next` to `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.` in place of the success row of "Output fields".

#### Scenario: Success next line with release intent off
- **WHEN** validation passes and state is written
- **AND** `releaseIntentMode` is `"off"`
- **THEN** `next` is `The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:"begin-step" for the first step in flags.steps.`
