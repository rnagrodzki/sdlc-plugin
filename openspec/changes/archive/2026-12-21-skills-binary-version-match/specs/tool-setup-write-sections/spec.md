# Spec Delta

## ADDED Requirements

### Requirement: releaseCommit pair check on write
A write of the `version` section SHALL refuse `versionFile.releaseCommit = true` unless `versionFile.enabled` and `tag.enabled` are both `true`.

#### Scenario: Valid pair
- **WHEN** the write sends `releaseCommit = true` and both switches `true`
- **THEN** the write succeeds

#### Scenario: Bad pair
- **WHEN** the write sends `releaseCommit = true` and a switch `false` or absent
- **THEN** the write returns `SetupFieldError` with path `version.versionFile.releaseCommit` and message `needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`
- **THEN** nothing is written

#### Scenario: Key omitted
- **WHEN** the write omits `releaseCommit`
- **THEN** the key is dropped and the config loads it as `false`
