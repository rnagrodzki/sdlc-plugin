# releases-off Specification

## Purpose

TBD - created by archiving change releases-off-and-instructions-setup. Update Purpose after archive.

## Requirements

### Requirement: Releases off rule
The system SHALL treat `[version]` as "releases off" when `tag.enabled` and `versionFile.enabled` are both written as `false` and `changelog.enabled` is not `true`. A config with releases off SHALL be valid.

#### Scenario: Cases of the rule
- **WHEN** `[version]` holds the values of one row of this table
- **THEN** the result is the one of the row

| `tag.enabled` | `versionFile.enabled` | `changelog.enabled` | Releases off | Config check |
|---|---|---|---|---|
| `false` | `false` | absent or `false` | yes | valid |
| `false` | `false` | `true` | no | error |
| `false` | absent | any | no | error |
| absent | `false` | any | no | error |
| `true` | `false` | any | no | valid |
| `"false"` (text) | `false` | any | no | error |
| `0` (number) | `false` | any | no | error |
| `false` | `false` | not a boolean | yes | valid |
| absent | absent | any | no | error |

#### Scenario: Both switches false
- **WHEN** `.sdlc-v2/config.toml` holds `[version.tag] enabled = false` and `[version.versionFile] enabled = false`
- **THEN** the config check gives no error

#### Scenario: One switch absent
- **WHEN** `[version]` holds only `tag.enabled = false`
- **THEN** the config check gives `config: version section requires at least one of tag.enabled or versionFile.enabled to be true. To make no releases, write both as false and do not set changelog.enabled to true`

#### Scenario: Changelog on
- **WHEN** both switches are `false` and `changelog.enabled` is `true`
- **THEN** the config check gives `config: version section requires at least one of tag.enabled or versionFile.enabled to be true. To make no releases, write both as false and do not set changelog.enabled to true`

#### Scenario: Other TOML forms
- **WHEN** the two switches are `false` as dotted keys, an inline table or nested tables
- **THEN** the config check gives the same result for each form

### Requirement: One set of cases for each copy of the rule
The tests of the config check, `release-on-main.cjs`, `promote-release.cjs`, `verify-release-intent.cjs` and the Setup page SHALL read one shared case file. A copy of the rule that gives another result SHALL fail its test.

#### Scenario: A copy differs
- **WHEN** one copy counts an absent switch as `false`
- **THEN** the test of that copy fails

### Requirement: Release intent default
The release intent SHALL be the value of `[pr] releaseIntent` when that key is set. With the key absent, it SHALL be `"off"` when releases are off, else `"ask"`. `pr_prepare`, `pr_apply` and `ship_prepare` SHALL give the same result for the same config.

#### Scenario: Cases of the default
- **WHEN** the config holds the values of one row of this table
- **THEN** the release intent is the one of the row

| `[version]` | `releaseIntent` | Release intent |
|---|---|---|
| releases off | absent | `"off"` |
| releases off | `"off"` | `"off"` |
| releases off | `"ask"` | `"ask"` |
| on, absent or not valid | absent | `"ask"` |
| any | any other value | the error of the tool |

#### Scenario: Releases off and no key
- **WHEN** releases are off and `[pr]` has no `releaseIntent`
- **THEN** `pr_prepare` and `ship_prepare` return `releaseIntentMode: "off"`
- **AND** `pr_apply` adds no release label

#### Scenario: The key wins
- **WHEN** releases are off and `[pr]` holds `releaseIntent = "ask"`
- **THEN** `pr_prepare` and `ship_prepare` return `releaseIntentMode: "ask"`
