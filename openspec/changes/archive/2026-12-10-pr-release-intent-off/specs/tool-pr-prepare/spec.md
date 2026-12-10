# Spec Delta

## ADDED Requirements

### Requirement: Release intent mode
The tool SHALL return the top-level field `releaseIntentMode` from `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root. The value is `"ask"` or `"off"`. No file, no `[pr]` section or no key gives `"ask"`. The field is set also when the repo has no `[version]` section. The tool description names this read, the field and its two values.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** `releaseIntentMode` is `"ask"`
- **AND** `errors` is empty

#### Scenario: No config file
- **WHEN** the main worktree root has no `.sdlc-v2/config.toml`
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `releaseIntentMode` is `"ask"`

#### Scenario: Key absent
- **WHEN** `[pr]` holds `titlePattern` and no `releaseIntent`
- **THEN** `releaseIntentMode` is `"ask"`

#### Scenario: Release intent off
- **WHEN** `[pr]` holds `releaseIntent = "off"`
- **THEN** `releaseIntentMode` is `"off"`

#### Scenario: No version section
- **WHEN** `[pr]` holds `releaseIntent = "off"` and the config has no `[version]` section
- **THEN** `releaseIntentMode` is `"off"`

### Requirement: Release intent read errors
The tool SHALL add one `errors` entry, and so set `ok` to `false`, when the `[pr]` section cannot be read or `releaseIntent` is not exactly the string `"ask"` or `"off"`. Values are case-sensitive. A read error leaves `releaseIntentMode` empty. The tool description names both `errors` routes.

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `errors` has the entry `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off". Set [pr] releaseIntent to "ask" or "off", or delete the key, then call pr_prepare again.`
- **AND** `ok` is `false`

#### Scenario: Upper-case value
- **WHEN** `[pr]` holds `releaseIntent = "OFF"`
- **THEN** `errors` has one entry that names `"OFF"` and both allowed values

#### Scenario: Value that is not a string
- **WHEN** `[pr]` holds `releaseIntent = 1`
- **THEN** `errors` has one entry that names `1` and both allowed values

#### Scenario: Config that does not parse
- **WHEN** `.sdlc-v2/config.toml` is not valid TOML
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `[pr] of .sdlc-v2/config.toml is not valid TOML:`
- **AND** the entry ends with `Fix .sdlc-v2/config.toml so that it parses, then call pr_prepare again.`
- **AND** `releaseIntentMode` is `""`

#### Scenario: Legacy config layout
- **WHEN** `.sdlc-v2/config.toml` has a `schemaVersion` field
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet, then call pr_prepare again.`

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **AND** the call passes `skipConfigCheck: true`
- **THEN** `errors` has one entry that starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the entry ends with `Check that .sdlc-v2/config.toml is a readable file, then call pr_prepare again.`
- **AND** `releaseIntentMode` is `""`

### Requirement: Next line with release intent off
When `errors` is empty and `releaseIntentMode` is `"off"`, the tool SHALL set `next` to `Call pr_apply with title and body. [pr] releaseIntent is "off": send no release fields (releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason).` This row comes right after the `errors` row of "Next guidance", before the `alreadyBumped` row. It names the same fields, in the same order, as the `pr_apply` warning.

#### Scenario: Release intent off
- **WHEN** all checks pass and `releaseIntentMode` is `"off"`
- **THEN** `next` is `Call pr_apply with title and body. [pr] releaseIntent is "off": send no release fields (releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason).`

#### Scenario: Release intent off wins over already bumped
- **WHEN** `releaseIntentMode` is `"off"`
- **AND** `idempotency.alreadyBumped` is `true`
- **THEN** `next` is the `"off"` text

#### Scenario: Bad setting
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** `next` is `Fix the errors above, then call pr_prepare again.`

## MODIFIED Requirements

### Requirement: Preflight order and failure shape
The tool SHALL run its checks in a fixed order and report every preflight failure as a normal result with `ok` `false`, a non-empty `errors` list, and a `next` hint.

Order of checks and where each one stops:

```mermaid
flowchart TD
    S(["pr_prepare called"]) --> C{"skipConfigCheck"}
    C -- "false" --> CFG["Config-version check, then personal-key move"]
    C -- "true" --> AUTH["gh auth check"]
    CFG -- "fails" --> F1["ok false, needsMigration true"]
    CFG -- "passes" --> AUTH
    AUTH -- "not logged in" --> F2["ok false, diagnostics.loginHint"]
    AUTH --> ACC{"github expectedAccount"}
    ACC -- "set and differs" --> F3["ok false, accountMismatch true"]
    ACC -- "unset, origin parses" --> PROBE["Repo access probe"]
    PROBE -- "denied" --> F4["ok false, diagnostics.owner"]
    ACC -- "set and matches" --> BR["Current branch and git status"]
    ACC -- "unset, no origin" --> BR
    PROBE -- "allowed or unknown" --> BR
    BR -- "branch read fails" --> F5["ok false"]
    BR --> BG{"Branch guard"}
    BG -- "mismatch" --> F6["ok false, branchGuard.ok false"]
    BG -- "ok or inactive" --> PB{"main or master"}
    PB -- "yes" --> F7["ok false"]
    PB -- "no" --> D["needsPush, jiraTicket, commitsSinceBase, template, [pr] releaseIntent, version diagnostics"]
    D -- "[pr] unreadable or bad releaseIntent" --> F8["ok false, one errors entry"]
    D -- "template has release marker" --> E1["DomainError"]
    D --> OK["ok true"]
    classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
    classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
    class F8 new
    class D changed
```

- `ok` is `true` only when every check passed and `errors` is empty.
- Every exit after the config check, including the not-logged-in, account-mismatch, and repo-access-denied exits, returns the `warnings` collected before it.
- Only two conditions return a tool error instead of a result: a template with a release marker (`DomainError`) and an unresolvable project root (`InfraError`).

#### Scenario: Failure is a payload
- **WHEN** any preflight check fails
- **THEN** the tool returns a result, not a tool error
- **AND** `ok` is `false` and `errors` explains the failure

#### Scenario: Warnings kept on auth failure
- **WHEN** the personal-key move produced a warning
- **AND** the gh auth check, the expected-account check, or the repo access probe then fails
- **THEN** `warnings` still contains the `Moved personal settings` line

#### Scenario: Bad release intent is a payload
- **WHEN** every other check passes and `[pr]` holds `releaseIntent = "maybe"`
- **THEN** the tool returns a result, not a tool error
- **AND** `ok` is `false` and `errors` has one entry that names `releaseIntent`
