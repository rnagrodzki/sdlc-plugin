# Spec Delta

## ADDED Requirements

### Requirement: Turn-off button clears releaseCommit
The button `Turn releases off` of the dashboard Setup tab SHALL set `versionFile.releaseCommit` to `false` in the form when its form value is `true`.

#### Scenario: Stored releaseCommit is true
- **WHEN** the form holds `releaseCommit = true` and the user clicks `Turn releases off` and saves
- **THEN** the save is accepted and the stored `releaseCommit` is `false`

#### Scenario: releaseCommit is not on
- **WHEN** `releaseCommit` is absent or `false` and the user clicks `Turn releases off`
- **THEN** the form has no change of `releaseCommit`

## MODIFIED Requirements

### Requirement: Releases off rule
The system SHALL treat `[version]` as "releases off" when `tag.enabled` and `versionFile.enabled` are both written as `false` and `changelog.enabled` is not `true`. A config with releases off SHALL be valid, unless `versionFile.releaseCommit` is `true`.

#### Scenario: Cases of the rule
- **WHEN** `[version]` holds the values of one row of this table, and `versionFile.releaseCommit` is absent or `false`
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

#### Scenario: releaseCommit with releases off
- **WHEN** both switches are `false` and `versionFile.releaseCommit` is `true`
- **THEN** the config check gives `config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`
