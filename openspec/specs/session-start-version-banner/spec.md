# session-start-version-banner Specification

## Purpose

The session-start banner shows the binary version and the `plugin.json` version, so a user sees a version mismatch at once.

## Requirements

### Requirement: Banner with both versions
The session-start header SHALL be `sdlc: v<binaryVersion> (plugin v<pluginJsonVersion>, commit <commit>, built <time>) (<n> skills loaded)`.

#### Scenario: Equal versions
- **WHEN** the binary and `plugin.json` name the same version
- **THEN** the banner prints the header and no version warning

#### Scenario: Different versions
- **WHEN** the versions differ
- **THEN** the next line is `sdlc: binary v<binaryVersion> does not match plugin v<pluginJsonVersion> — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session`

#### Scenario: plugin.json unreadable
- **WHEN** `plugin.json` is absent, over 1 MiB, bad JSON, or has no string `version`
- **THEN** the header shows `plugin v?` and no warning, and the hook returns no error

### Requirement: Plugin root order
The hook SHALL take the plugin root from `CLAUDE_PLUGIN_ROOT` first, before the home scan.

#### Scenario: Env set
- **WHEN** `CLAUDE_PLUGIN_ROOT` names a folder with `.claude-plugin/plugin.json`
- **THEN** the banner reads the version from that folder

### Requirement: Object marketplace source
The root walk SHALL skip a marketplace entry with a `git-subdir` object source and SHALL read a string source as today.

#### Scenario: Object source
- **WHEN** the marketplace entry has `{"source":"git-subdir",...}`
- **THEN** the hook decodes the file without an error and skips the entry
