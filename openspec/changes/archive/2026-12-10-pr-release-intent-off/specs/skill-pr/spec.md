# Spec Delta

## ADDED Requirements

### Requirement: Release intent off
When `PR_CONTEXT.releaseIntentMode` is `"off"` (from `[pr] releaseIntent` via `pr_prepare`), the skill SHALL skip the release intent gate in interactive and `--auto` mode, ask no release question, show no `Release:` line, and call `pr_apply` with no release field and no `skipReleaseCheck`, even when release fields were supplied. `--auto` does not stop for missing release intent. This rule wins over the other release rules of this skill.

#### Scenario: Auto run with release intent off
- **WHEN** `/pr --auto` is invoked with no release intent
- **AND** `[pr] releaseIntent` is `"off"`
- **THEN** the skill does not stop for release intent

#### Scenario: Supplied fields with release intent off
- **WHEN** release fields were supplied at invocation
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** `pr_apply` receives no release fields and no `skipReleaseCheck`

#### Scenario: Standalone auto run with release intent off
- **WHEN** `/pr --auto` runs with no `releaseLevel` supplied
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the skill does not stop
- **AND** `pr_apply` is called with no release fields

#### Scenario: Interactive run with release intent off
- **WHEN** `/pr` runs with no `releaseLevel` supplied
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the skill asks no release question

#### Scenario: No release line with release intent off
- **WHEN** `releaseLevel: "minor"` was passed at invocation
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the approval step shows no `Release:` line

#### Scenario: Release intent off call
- **WHEN** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** `pr_apply` receives `title`, `body` and `autoMode` and no release field

## MODIFIED Requirements

### Requirement: Main flow and tool order
The skill SHALL call `pr_prepare` first, `links_validate` next, and `pr_apply` last, and SHALL NOT run git or gh commands itself.

Main flow of one `/pr` run:

```mermaid
sequenceDiagram
    participant User
    participant Skill
    participant P as pr_prepare
    participant FS
    participant L as links_validate
    participant A as pr_apply
    User->>Skill: /pr with flags
    Skill->>P: skipConfigCheck false, expectedBranch if given
    P-->>Skill: PR_CONTEXT
    opt no releaseLevel at invocation and releaseIntentMode not off
        Skill->>User: release intent gate
    end
    opt openspec/config.yaml exists
        Skill->>FS: read active change proposal.md and design.md
    end
    Skill->>Skill: draft, critique, improve
    Skill->>User: title and description, publish prompt
    User-->>Skill: yes
    Skill->>FS: write body to scratch file
    Skill->>L: file, offline false
    L-->>Skill: results
    Skill->>A: title, body, release fields (none when releaseIntentMode is off), autoMode
    A-->>Skill: url, created
    Skill-->>User: created or updated, with url
```

- The skill starts by announcing `I'm using pr (sdlc v{sdlc_version}).`, dropping the version part when no version is known.
- All data comes from `PR_CONTEXT` and the conversation; the skill does not gather diffs.
- No subagent is dispatched.

#### Scenario: Publish order
- **WHEN** the user approves the draft
- **THEN** `links_validate` runs before `pr_apply`

### Requirement: Preflight via pr_prepare
The skill SHALL call `pr_prepare` with `skipConfigCheck: false`, passing `expectedBranch` only when the caller supplied one, and SHALL stop on any preflight failure.

| `pr_prepare` result | Skill action |
|---|---|
| Tool error | Show the error, stop |
| `ok` is `false` | Show each entry of `errors`, stop |
| `warnings` not empty | Show them prominently, continue without asking |

- `ok: false` covers config migration failure, gh not logged in, gh account mismatch, an unsafe personal-key move, branch-guard failure, and being on `main` / `master`.

#### Scenario: On main branch
- **WHEN** `pr_prepare` returns `ok: false` because the branch is `main`
- **THEN** the skill shows the error and stops

#### Scenario: Uncommitted files
- **WHEN** `warnings` reports uncommitted changes
- **THEN** the skill shows the warning and continues to drafting

#### Scenario: Bad release intent setting
- **WHEN** `pr_prepare` returns `ok: false` with an `errors` entry that names `[pr] releaseIntent`
- **THEN** the skill shows the error and stops
- **AND** `pr_apply` is not called

### Requirement: Release intent gate
The skill SHALL resolve release intent before drafting when no `releaseLevel` was supplied at invocation.

How release intent is resolved:

```mermaid
flowchart TD
    O{"PR_CONTEXT.releaseIntentMode"} -- "off" --> N["gate skipped: no question, no release fields, no skipReleaseCheck"]
    O -- "ask" --> A{"releaseLevel supplied at invocation"}
    A -- "yes" --> B{"idempotency.alreadyBumped"}
    B -- "true" --> S["omit release fields, skipReleaseCheck true"]
    B -- "false" --> F["forward supplied release fields"]
    A -- "no" --> C{"--auto"}
    C -- "yes" --> X["stop with error, advise /ship"]
    C -- "no" --> Q["AskUserQuestion: set release level, or skip release"]
    Q -- "set release level" --> U["releaseLevel chosen, releaseSource user"]
    Q -- "skip release" --> K["skipReleaseCheck true"]
    classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
    class O,N new
```

- Auto mode: the skill stops with an error; standalone `/pr --auto` cannot decide release intent, and `pr_apply` rejects `releaseSource: "user"` under `autoMode`.
- Interactive prompt options: `Set release level` and `Skip release (acknowledged)`.
- With `bumpOptions` present: show `conventionalSummary` counts and `suggest`, then ask with one option per `bumpOptions` entry (`level` → `result`, marked as a preview), defaulting to the `suggest` level, plus an RC option (using `rcNext`) where `suggestedPreRelease` is set.
- With `bumpOptions` absent or empty: ask for `major` / `minor` / `patch` and whether it is an RC, with no version preview.
- The skill tells the user the numbers are a preview; CI picks the final version at merge time.
- A chosen RC variant sets `releasePreRelease: "rc"`.
- `Skip release (acknowledged)` is final; the skill does not ask again later.

#### Scenario: Standalone auto run
- **WHEN** `/pr --auto` runs with no `releaseLevel` supplied
- **AND** `PR_CONTEXT.releaseIntentMode` is `"ask"`
- **THEN** the skill stops with an error and advises running `/ship`
- **AND** `pr_apply` is not called

#### Scenario: User picks a level
- **WHEN** the user picks `minor` in the interactive gate
- **THEN** the skill holds `releaseLevel: "minor"` and `releaseSource: "user"` for `pr_apply`

#### Scenario: User skips release
- **WHEN** the user picks `Skip release (acknowledged)`
- **THEN** `pr_apply` receives `skipReleaseCheck: true` and no release fields
