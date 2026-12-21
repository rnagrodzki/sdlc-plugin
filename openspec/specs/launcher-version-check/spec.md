# launcher-version-check Specification

## Purpose

The launcher refuses to cache a downloaded binary whose version differs from `plugin.json`, so a session never runs a binary of another version from a cold cache.

## Requirements

### Requirement: Version check before cache
After download and checksum, `sdlc-launcher.sh` SHALL run the temp binary `version` once and SHALL cache it only when the printed version equals the `plugin.json` version.

```mermaid
stateDiagram-v2
  [*] --> Downloaded
  Downloaded --> Resigned: macOS only
  Downloaded --> Checked: other OS
  Resigned --> Checked
  Checked --> Cached: versions equal
  Checked --> Refused: mismatch or unreadable
  Cached --> [*]
  Refused --> [*]
```

#### Scenario: Versions equal
- **WHEN** the downloaded binary prints the `plugin.json` version
- **THEN** the launcher caches and runs it, and `version` runs once

#### Scenario: Mismatch
- **WHEN** the downloaded binary prints another version
- **THEN** the launcher prints `sdlc-launcher: downloaded binary reports version <v>, plugin.json says <p>; refusing to cache it`
- **THEN** the launcher prints `sdlc binary not ready — run any sdlc tool or re-open session`
- **THEN** the launcher exits 0 and leaves no binary, no `.tmp-*` folder and no lock

#### Scenario: Unreadable output
- **WHEN** the output is empty, the exit is non-zero, the version is over 64 bytes or holds control characters
- **THEN** the launcher prints `<unreadable>` as the binary version and refuses the binary

#### Scenario: Warm cache
- **WHEN** the cache already holds a binary for the version
- **THEN** the launcher runs it and does not call `version`
