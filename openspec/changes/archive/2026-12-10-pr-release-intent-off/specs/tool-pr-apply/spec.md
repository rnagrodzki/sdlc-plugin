# Spec Delta

## ADDED Requirements

### Requirement: Release intent setting read
After the title check and before any other check, push or `gh` call, the tool SHALL read `[pr] releaseIntent` of `.sdlc-v2/config.toml` in the main worktree root. No file, no `[pr]` section or no key gives `"ask"`. A config that does not parse, a legacy config layout or a bad value SHALL return a `DataError`. Any other read error SHALL return an `InfraError`. Each error has a Suggestion and keeps the read error as its Cause. The tool description names this read and both error classes.

#### Scenario: No pr section
- **WHEN** `.sdlc-v2/config.toml` has no `[pr]` section
- **THEN** the release checks run as with `"ask"`

#### Scenario: Config that does not parse
- **WHEN** `.sdlc-v2/config.toml` is not valid TOML
- **THEN** the tool returns a `DataError` whose message starts with `[pr] of .sdlc-v2/config.toml is not valid TOML:`
- **AND** the suggestion is `Fix .sdlc-v2/config.toml so that it parses, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Legacy config layout
- **WHEN** `.sdlc-v2/config.toml` has a `schemaVersion` field, or a legacy config file exists and `.sdlc-v2/config.toml` does not
- **THEN** the tool returns a `DataError` whose message starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the suggestion is `Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Config path is a folder
- **WHEN** `.sdlc-v2/config.toml` is a folder
- **THEN** the tool returns an `InfraError` whose message starts with `read [pr] of .sdlc-v2/config.toml:`
- **AND** the suggestion is `Check that .sdlc-v2/config.toml is a readable file, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Bad value
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** the tool returns a `DataError` with the message `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off"`
- **AND** the suggestion is `Set [pr] releaseIntent to "ask" or "off", or delete the key, then call pr_apply again.`
- **AND** no push and no `gh` command runs

#### Scenario: Upper-case value
- **WHEN** `[pr]` holds `releaseIntent = "OFF"`
- **THEN** the tool returns a `DataError` that names `"OFF"`

#### Scenario: Value that is not a string
- **WHEN** `[pr]` holds `releaseIntent = 1`
- **THEN** the tool returns a `DataError` that names `1`

#### Scenario: Blank title stops first
- **WHEN** `title` is blank
- **THEN** the tool returns the `title is required` `DomainError` before the config read

### Requirement: Release fields ignored when release intent is off
With `[pr] releaseIntent = "off"`, the tool SHALL skip every release check, add no release label or markers, return no `releaseIntent`, and remove no stale `release:*` label. It SHALL ignore the sent release fields and add one `warnings` line `[pr] releaseIntent is "off": ignored <fields>. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.` on the create and the update path.

#### Scenario: Unattended run with feat commits
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** `pr_apply` is called with `autoMode: true` and no release fields
- **AND** a commit since the last tag is `feat: add widget`
- **THEN** the PR is created
- **AND** no release label is applied
- **AND** the body has no release markers
- **AND** the output has no `releaseIntent` and no `warnings`

#### Scenario: Sent level and source ignored
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** the call sends `releaseLevel: "minor"` and `releaseSource: "config"`
- **THEN** the PR is created with no release label
- **AND** `warnings` has the line `[pr] releaseIntent is "off": ignored releaseLevel, releaseSource. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Sent pre-release ignored
- **WHEN** `[pr] releaseIntent` is `"off"` and the call sends only `releasePreRelease: "rc"`
- **THEN** `warnings` has the line `[pr] releaseIntent is "off": ignored releasePreRelease. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Sent notes ignored
- **WHEN** `[pr] releaseIntent` is `"off"` and the call sends only `releaseNotes`
- **THEN** `warnings` has the line `[pr] releaseIntent is "off": ignored releaseNotes. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Sent skip fields ignored
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** the call sends `skipReleaseCheck: true` and `skipReleaseReason: "x"`
- **THEN** `warnings` has the line `[pr] releaseIntent is "off": ignored skipReleaseCheck, skipReleaseReason. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Values that ask rejects are ignored
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** the call sends `releaseLevel: "huge"` and `releaseSource: "robot"`, or `autoMode: true` with `releaseSource: "user"`
- **THEN** the PR is created with no error
- **AND** `warnings` names the sent fields as ignored

#### Scenario: Draft and base warnings follow the release warning
- **WHEN** `[pr] releaseIntent` is `"off"` and an open PR exists for the branch
- **AND** the call sends `releaseLevel`, `draft: true` and `base`
- **THEN** `warnings` holds the release line first, then the `draft` line, then the `base` line

#### Scenario: Skip flag false is not sent
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** the call sends `skipReleaseCheck: false` and no other release field
- **THEN** the PR is created
- **AND** `warnings` is absent

#### Scenario: All six fields sent
- **WHEN** `[pr] releaseIntent` is `"off"` and the call sends all six release fields
- **THEN** `warnings` has the line `[pr] releaseIntent is "off": ignored releaseLevel, releasePreRelease, releaseSource, releaseNotes, skipReleaseCheck, skipReleaseReason. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Update with no release fields
- **WHEN** `[pr] releaseIntent` is `"off"` and an open PR exists for the branch
- **AND** the call sends no release fields
- **THEN** the PR is updated with `gh pr edit`
- **AND** no label call runs and `warnings` is absent

#### Scenario: Update path warning
- **WHEN** `[pr] releaseIntent` is `"off"` and an open PR exists for the branch
- **AND** the call sends `releaseLevel: "minor"` and `releaseNotes`
- **THEN** the PR is updated with `gh pr edit`
- **AND** `warnings` has the line `[pr] releaseIntent is "off": ignored releaseLevel, releaseNotes. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`

#### Scenario: Minimal call with release intent off
- **WHEN** `[pr] releaseIntent` is `"off"`
- **AND** `pr_apply` is called with only `title` and `body`
- **THEN** the PR is created or updated with no release label

#### Scenario: Create with release intent off and a sent level
- **WHEN** `[pr] releaseIntent` is `"off"` and the call sends `releaseLevel: "minor"`
- **THEN** `created` is `true`
- **AND** `releaseIntent` is absent
- **AND** `next` is `PR created. If verify-pipeline is configured, call verify_pipeline_classify next.`

## MODIFIED Requirements

### Requirement: Processing order
The tool SHALL finish all input checks before it pushes or calls `gh pr create` / `gh pr edit`.

Order of steps; any failed check ends the call with an error:

```mermaid
flowchart TD
    A["title not blank"] --> M["read [pr] releaseIntent"]
    M -- "off" --> W["warn on sent release fields, clear them"]
    W --> H
    M -- "ask" --> B["releaseLevel set, or skipReleaseCheck true"]
    B --> C["skipReleaseCheck verification (only when releaseLevel empty)"]
    C --> D["releaseLevel value check"]
    D --> E["Auto-generate releaseNotes when blank"]
    E --> F["releasePreRelease value check"]
    F --> G["releaseSource and autoMode check"]
    G --> H["Strip attribution, inject release markers"]
    H --> I["Create missing release labels (best effort)"]
    I --> J["Push branch when needed"]
    J --> K["gh pr view: edit existing PR or create new PR"]
    K --> L["Apply release label"]
    classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
    class M,W new
```

- Steps E, I, and L, and the marker part of step H, run only when `releaseLevel` is set.
- With `"off"`, step W leads to step H: the tool still strips attribution from the body. Steps B to G, I and L and the marker part of step H do not run.
- A read failure or a bad value at step M ends the call before any push or `gh` call.

#### Scenario: Bad input never reaches the remote
- **WHEN** `releaseSource` is missing while `releaseLevel` is set
- **THEN** no push and no `gh pr` command runs

#### Scenario: Bad setting never reaches the remote
- **WHEN** `[pr]` holds `releaseIntent = "maybe"`
- **THEN** no push and no `gh pr` command runs

### Requirement: Release intent is never skipped by omission
When `[pr] releaseIntent` is `"ask"` or absent, the tool SHALL reject a call where `releaseLevel` is empty and `skipReleaseCheck` is `false`.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| No `releaseLevel`, no `skipReleaseCheck` | `DomainError` | `releaseLevel is empty and skipReleaseCheck is false` / set `releaseLevel`, or pass `skipReleaseCheck: true` |

- With `[pr] releaseIntent = "off"`, this check does not run.

#### Scenario: Neither field set
- **WHEN** `pr_apply` is called with only `title` and `body`
- **AND** `[pr] releaseIntent` is `"ask"` or absent
- **THEN** the tool returns a `DomainError` whose message contains `releaseLevel is empty`
- **AND** the suggestion mentions `skipReleaseCheck: true`
- **AND** the suggestion does not name a `--releaseLevel` flag

#### Scenario: Neither field set with release intent off
- **WHEN** `pr_apply` is called with only `title` and `body`
- **AND** `[pr] releaseIntent` is `"off"`
- **THEN** the PR is created or updated with no release label
