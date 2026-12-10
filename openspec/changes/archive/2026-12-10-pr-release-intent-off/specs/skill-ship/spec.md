# Spec Delta

## ADDED Requirements

### Requirement: Release intent off in ship
When `releaseIntentMode` is `"off"` (from `ship_prepare`, or from the state file on `--resume`), the skill SHALL skip the release level gate with no line of its own and SHALL tell the `pr` Agent to send no release fields and no `skipReleaseCheck`. On `--resume`, a state with no `releaseIntentMode` key counts as `"ask"`. A resumed run does not read the config again: a change of `[pr] releaseIntent` takes effect on the next fresh run.

#### Scenario: Resume with release intent off
- **WHEN** the user runs `/sdlc:ship --resume`
- **AND** the state has `releaseIntentMode: "off"`
- **THEN** the `pr` step is dispatched with no release fields

#### Scenario: Resume of an old state
- **WHEN** the user runs `/sdlc:ship --resume`
- **AND** the state has no `releaseIntentMode` key and `flags.bump` is `"minor"`
- **THEN** the `pr` step forwards `releaseLevel:"minor"` and `releaseSource:"config"`

#### Scenario: Release intent off
- **WHEN** `pr` is in `flags.steps`
- **AND** `ship_prepare` returns `releaseIntentMode: "off"`
- **THEN** no release-level prompt is shown

## MODIFIED Requirements

### Requirement: Confirmation gates before the loop
The skill SHALL confirm the step plan and the release level with `AskUserQuestion` unless `flags.auto` is `true`.

| Gate | Runs when | Options | Under `flags.auto` |
|---|---|---|---|
| Step plan | Always | Confirm the listed will-run and skip steps | Skipped |
| Release level | `pr` is in `flags.steps` | **Continue with {flags.bump}** → `releaseSource:"config"`; **Change level** → ask `major`/`minor`/`patch` (optional RC label) → `releaseSource:"user"` | Skipped; `releaseSource:"config"` |

- The confirmed step list is binding: the skill never skips a will-run step on its own judgment.
- The release prompt shows `flags.bump` and `sources.bump` from `ship_prepare`.

#### Scenario: User changes level
- **WHEN** the release prompt shows `patch` and the user picks **Change level** then `minor`
- **THEN** the `pr` step forwards `releaseLevel:"minor"` and `releaseSource:"user"`

#### Scenario: No pr step
- **WHEN** `pr` is not in `flags.steps`
- **THEN** no release-level prompt is shown

#### Scenario: Release intent off
- **WHEN** `pr` is in `flags.steps`
- **AND** `ship_prepare` returns `releaseIntentMode: "off"`
- **THEN** no release-level prompt is shown

### Requirement: pr step release forwarding
The skill SHALL translate the resolved bump into release fields and instruct the `pr` Agent to pass them to its own `pr_apply` call.

| Resolved bump | `releaseLevel` | `releasePreRelease` |
|---|---|---|
| `major`, `minor`, `patch` | same value | not set |
| Other label matching `^[a-z][a-z0-9]*$` (e.g. `rc`) | `"patch"` | the label |

- The Agent also passes `releaseSource` (`"config"` or `"user"` from the release gate) and freshly drafted `releaseNotes`.
- The skill never forwards `skipReleaseCheck`.
- A `pr_apply` rejection surfaces as a normal `pr` step failure (`fail`).

#### Scenario: RC bump
- **WHEN** the resolved bump is `rc`
- **THEN** the `pr` Agent is told `releaseLevel:"patch"` and `releasePreRelease:"rc"`

#### Scenario: Release intent off
- **WHEN** `releaseIntentMode` is `"off"`
- **THEN** the `pr` Agent is told to send no release fields and no `skipReleaseCheck`
