## MODIFIED Requirements

### Requirement: CI script drift
The tool SHALL report one `ciScriptDrift` entry per CI script or workflow that `scaffold_ci` manages, except a file that is not installed when releases are off. It SHALL compare the version installed in the active worktree root with the embedded version. It SHALL NOT write any file.

| Field | Meaning |
|---|---|
| `script` | Destination path of the script or workflow. |
| `installedVersion` | Version found in the installed file; `0` when not installed. |
| `currentVersion` | Version embedded in the binary. |
| `action` | `current`, `outdated`, or `missing`. |

- `outdated`: installed version is lower than current, or only the legacy file exists.
- `missing`: neither file exists, and releases are on.
- When the active worktree root cannot be resolved, the comparison uses the project root.
- If the comparison fails, `ciScriptDrift` is `[]`, `ciScriptDriftError` holds the error message and its Suggestion, and the tool still returns `ok: true`. The text is the message, a period when the message has none, a space and the Suggestion; with no Suggestion it is the message alone.
- An installed file above 1048576 bytes makes the comparison fail with the size error of the `tool-scaffold-ci` spec.
- Remediation is `scaffold_ci({updateOutdated:true})`.

#### Scenario: Nothing scaffolded
- **WHEN** no CI script is installed in the project
- **THEN** every `ciScriptDrift` entry has `action: "missing"`
- **AND** `installedVersion: 0`

#### Scenario: Scaffolded in a linked worktree
- **WHEN** `scaffold_ci` ran in a linked worktree and `setup_prepare` runs from the same linked worktree
- **THEN** every `ciScriptDrift` entry has `action: "current"`

#### Scenario: Installed file above the limit
- **WHEN** one installed CI file is 1048577 bytes
- **THEN** `ok` is `true`
- **AND** `ciScriptDrift` is `[]`
- **AND** `ciScriptDriftError` contains `Restore the file with git or delete it.`

#### Scenario: Version section not readable
- **WHEN** a CI file is not installed and `[version]` cannot be read
- **THEN** `ciScriptDrift` is `[]`
- **AND** `ciScriptDriftError` holds the read error of `[version]`

#### Scenario: Drift after an update
- **WHEN** `.github/workflows/release-on-main.yml` holds `# release-on-main-version: 1`
- **AND** `scaffold_ci` runs with `updateOutdated: true` between two `setup_prepare` calls
- **THEN** the first call reports that script with `action: "outdated"`
- **AND** the second call reports it with `action: "current"`

#### Scenario: Releases off and nothing scaffolded
- **WHEN** `[version]` turns releases off and no CI script is installed
- **THEN** `ciScriptDrift` is `[]`
