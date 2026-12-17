## ADDED Requirements

### Requirement: No-release choice
For the `version` section, the skill SHALL first ask `Does this repo make releases? Detected: <version file, file type, tag prefix>.` with the options `yes, detected settings`, `yes, customize`, `no releases` and `skip`. Each written value SHALL hold every stored `version` key that the answer does not change. The recommended option SHALL be `no releases` when the stored `[version]` turns releases off, else `yes, detected settings`.

#### Scenario: Written value for each answer
- **WHEN** the user gives one answer of this table
- **THEN** the skill writes the `version` value of the row

| Answer | Written `version` value |
|---|---|
| `yes, detected settings` | the detected values; a stored `preRelease` stays, and a new one is not added |
| `yes, customize` | the field answers; "no" for both switches counts as `no releases` |
| `no releases` | `tag.enabled`, `versionFile.enabled` and `changelog.enabled` are `false` |
| `skip` | nothing; the stored `[version]` still decides if releases are off |

#### Scenario: No releases
- **WHEN** the user answers `no releases`
- **THEN** the skill asks no other `version` field
- **AND** the preview shows `version.tag.enabled`, `version.versionFile.enabled` and `version.changelog.enabled` as `false`

#### Scenario: Both switches off in customize
- **WHEN** the user answers `yes, customize` and then "no" for `tag.enabled` and `versionFile.enabled`
- **THEN** the written value is the same as for `no releases`
- **AND** the skill does not ask for `tag.prefix`

#### Scenario: Menu row with releases off
- **WHEN** `[version]` turns releases off
- **THEN** the menu row of `version` shows `no releases`

#### Scenario: Menu row with releases on
- **WHEN** the tag path and the version file path are on
- **THEN** the menu row of `version` shows `file: <path>` and `tag: <prefix>`

#### Scenario: Stored key stays
- **WHEN** `[version]` holds `preRelease = "rc"` and the user answers `no releases`
- **THEN** the written value holds `preRelease = "rc"`

### Requirement: Release intent question with releases off
When releases are off, by the answer of this run or else by the stored `[version]`, the skill SHALL ask for `[pr] releaseIntent` only when the stored value is `"ask"` and `pr-release` is selected.

#### Scenario: Result for each stored value
- **WHEN** releases are off and one row of this table applies
- **THEN** the skill does what the row says

| `pr-release` selected | Stored value | Result |
|---|---|---|
| yes | absent or `"off"` | no question and no write of `releaseIntent`; prints `Releases are off, so releaseIntent counts as "off".` |
| yes | `"ask"` | asks, with `off` first and recommended |
| no | `"ask"` | prints `releaseIntent is "ask": /pr still asks for a level. Run /sdlc:setup --only pr-release to change it.` |
| no | absent or `"off"` | prints nothing |

#### Scenario: Both sections selected
- **WHEN** the user selects `version` and `pr-release`, answers `no releases`, and no `releaseIntent` is stored
- **THEN** the skill asks no release intent question

### Requirement: Pointer to the instruction lists
The end summary SHALL name the Setup tab of the dashboard as the place to edit the custom instructions of the skills. The skill SHALL ask no question about them.

#### Scenario: End summary
- **WHEN** a setup run ends
- **THEN** the summary names the Setup tab for custom instructions

## MODIFIED Requirements

### Requirement: Generic field loop
For sections with empty `delegatedTo`, the skill SHALL ask exactly one AskUserQuestion per field that survives gating, in manifest order, and SHALL NOT batch or reorder fields.

- Prompt `field.label`, helper text `field.description`, choices `field.options` (free text when empty), default `field.default`.
- When the user asks what the field means, the skill calls `setup_prepare({explain: "<section.id>.<field.name>"})`, shows the details and examples, and asks the same question again.
- When that `explain` call returns an error, the skill shows the error message and asks the same question again.
- The skill holds no option text of its own. Each option string comes from `setup_prepare`.
- `github.expectedAccount` defaults to `remoteOwner` from `setup_prepare`.
- A field with `whenStepInActiveSteps` is skipped unless that step is one of the selected names of the `ship.steps` answer.
- `version`: skip `tag.prefix` when `tag.enabled` is no; skip `versionFile.path` and `versionFile.fileType` when `versionFile.enabled` is no; skip the changelog file when `changelog.enabled` is no; omit an empty `preRelease`.
- When `confirmDetected` is `true` (only `version`), the first question is that of "No-release choice".
- `yes, detected settings` writes the detected values without a new `preRelease`. With no detected file, the version file path is off.
- `skip` writes nothing for the section.
- The skill does not convert a `flag-set` answer to a table. `setup_write_sections` does the conversion.

| Field type | Stored value |
|---|---|
| `enum` | Selected option |
| `multi-select` | Array of selected options |
| `flag-set` | Asked as a multi-select question; the skill sends the array of selected options, and `setup_write_sections` stores it as a table of every option → `true` or `false` |
| `boolean` | `yes` → `true`, `no` → `false`; `rebase` keeps `auto`/`skip`/`prompt` |
| `string` | Entered text; omitted when empty and optional |
| `number` | Integer; re-asked when outside `min`/`max` |
| `list` | Comma-split, trimmed array |
| `list` (`narrativeRules`, `instructions`) | One entry per line; empty lines dropped |

#### Scenario: Ship-step gated field
- **WHEN** a field has `whenStepInActiveSteps: "verify-pipeline"`
- **AND** the user's `ship.steps` answer does not include `verify-pipeline` among the selected names
- **THEN** the skill does not ask that field
- **AND** does not write a value for it

#### Scenario: Detected version accepted
- **WHEN** `package.json` was detected
- **AND** the user answers `yes, detected settings`
- **THEN** the `version` value has `tag.enabled: true` and `versionFile.enabled: true`
- **AND** has no new `preRelease`

#### Scenario: User asks what an option means
- **WHEN** the skill asks the `rebase` field of the `ship` section
- **AND** the user asks what the option means
- **THEN** the skill calls `setup_prepare({explain: "ship.rebase"})`
- **AND** shows the details and examples
- **AND** asks the `rebase` question again

#### Scenario: Flag-set answer sent as an array
- **WHEN** the user selects `execute`, `review` and `harden` for the `steps` field of the `ship` section
- **THEN** the skill sends `"steps": ["execute","review","harden"]` to `setup_write_sections`
- **AND** the `ship` summary line shows the selected steps in pipeline order

### Requirement: Row state of pr and pr-release
The `pr` and `pr-release` sections share `configPath` `pr`. For them the skill SHALL use these rules in place of the `configPath` rule: `pr-release` is `set` when `pr.releaseIntent` exists; `pr` is `set` when `[pr]` has a key other than `labels` and `releaseIntent`. The row summary of `pr-release` is `release intent: <pr.releaseIntent>`, or `off (releases are off)` when the key is absent and releases are off, or empty when the key is absent and releases are on.

#### Scenario: Only release intent set
- **WHEN** `[pr]` holds only `releaseIntent = "off"`
- **THEN** the `pr-release` row is `set` with the summary `release intent: off`
- **AND** the `pr` row is `not-set`

#### Scenario: Releases off and no key
- **WHEN** `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** the `pr-release` row summary is `off (releases are off)`
