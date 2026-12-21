# Spec Delta

## ADDED Requirements

### Requirement: PD4 git-subdir object source
The `discovery` check PD4 SHALL accept a marketplace entry with a `git-subdir` object source and a relative `path`.

#### Scenario: Relative object source
- **WHEN** the entry source is a `git-subdir` object with a relative `path`
- **THEN** PD4 resolves the path against the repo root and PD5 to PD16 run

#### Scenario: Remote source kind
- **WHEN** the entry source is `{"source":"github",...}`
- **THEN** PD4 gives the warning `Plugin <name>: source kind <kind> is not local. Checks PD5-PD16 are skipped.`

#### Scenario: Long plugin name
- **WHEN** the plugin name has 200 runes
- **THEN** the message holds the name masked by `telemetry.Redact` and cut to 100 runes

#### Scenario: String source
- **WHEN** the entry source is a string
- **THEN** PD4 works as today

## MODIFIED Requirements

### Requirement: discovery action
The `discovery` action SHALL run the plugin discovery checks `PD1`–`PD16` on the main worktree root. A check skipped because a prerequisite failed produces no finding.

#### Scenario: Check for each ID
- **WHEN** a project breaks the check of one row
- **THEN** the finding has the ID and the severity of the row

| ID | Checks | Severity |
|---|---|---|
| `PD1` | `.claude-plugin/marketplace.json` exists and is valid JSON | error |
| `PD2` | Marketplace `$schema` field present | warning |
| `PD3` | Marketplace `name` and `plugins` array present | error |
| `PD4` | Each plugin source path has a `plugin.json`. A string source and a `git-subdir` object source with a relative path are checked | error. Another object source kind gives a warning |
| `PD5` | Marketplace plugin name matches `plugin.json` name | error |
| `PD6` | `plugin.json` has `name`, `description`, `version` | error |
| `PD7` | `version` is valid semver | error |
| `PD8` | Commands have frontmatter with `description` | error |
| `PD9` | Skill names referenced by commands exist | error |
| `PD10` | Scripts referenced by commands exist | error |
| `PD11` | Skills have `SKILL.md` with `name` and `description` | error |
| `PD12` | Sibling `.md` files referenced in `SKILL.md` exist | error |
| `PD13` | Agents referenced by skills exist | error |
| `PD14` | Scripts referenced by skills exist | warning |
| `PD15` | `hooks.json` exists and parses | error |
| `PD16` | Agents have frontmatter with `name`, `description`, `tools` | warning |

#### Scenario: Bare directory
- **WHEN** `action: "discovery"` runs on an empty directory
- **THEN** the call succeeds without an error result
