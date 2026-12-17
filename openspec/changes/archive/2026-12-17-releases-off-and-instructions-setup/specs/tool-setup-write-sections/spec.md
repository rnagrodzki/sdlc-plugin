## MODIFIED Requirements

### Requirement: CI scaffold after version write
When `version` is in `written`, the tool SHALL run the `scaffold_ci` logic once with force off, under the same root as `.sdlc-v2/config.toml`, and SHALL report its file reports in `scaffold`. Scaffold failure SHALL NOT fail the call.

- `scaffold[]` entries: `path`, `action`, `installedVersion`, `currentVersion`, `group`. See the `tool-scaffold-ci` spec for the file list.
- Scaffold warnings are appended to `warnings`.
- A scaffold error becomes a `warnings` entry `scaffold_ci: <cause>`; `ok` is unaffected.
- No scaffold runs when `version` is not written.

#### Scenario: First version write
- **WHEN** `sectionsJson` is `{"version":{"tag.enabled":true,"tag.prefix":"v"}}` in an empty directory
- **THEN** `scaffold` has 8 entries, each with `action: "created"`
- **AND** `.github/workflows/release-on-main.yml` exists

#### Scenario: Repeat version write
- **WHEN** the same call runs a second time
- **THEN** `ok` is `true`
- **AND** every `scaffold` entry has `action: "skipped"`

#### Scenario: Non-version write
- **WHEN** `sectionsJson` is `{"commit":{"style":"conventional"}}`
- **THEN** `scaffold` is omitted
- **AND** `.github/workflows/release-on-main.yml` is not created

#### Scenario: Version write with releases off
- **WHEN** `sectionsJson` is `{"version":{"tag.enabled":false,"versionFile.enabled":false}}` in an empty directory
- **THEN** `ok` is `true`
- **AND** every `scaffold` entry has `action: "skipped"`
- **AND** `.github/workflows/release-on-main.yml` is not created
