# Design

## Context

See proposal.md - Why. Facts that shape the approach:

- The release checks live only in `pr_apply` (`internal/tools/pr.go:1079-1120`). A fix in skill text alone fails: `skipReleaseCheck: true` is refused unattended when a `feat`/`fix` commit exists since the last tag.
- With no tags, `pr_apply` reads the full history (`internal/tools/pr.go:546-560`). Thus any old `feat`/`fix` commit fails the unattended skip.
- No Go code reads a `[pr]` key today (`internal/config/schema.go:20-48`). The JSON schema `prSection` refuses unknown keys (`plugins/sdlc/schemas/sdlc-config.schema.json:252-283`).
- `pr_apply` output already has a field `releaseIntent` (an object, `internal/tools/pr.go:953-966`). The new field needs another name.
- Ship always resolves a bump (default `patch`) and forwards it to the pr step (`internal/tools/ship.go:966-975`).
- A resumed ship run does not call `ship_prepare`. It reads flags and steps from the state file (`plugins/sdlc/skills/ship/entry-modes.md:15-23`).
- The end report and the run card show `bump <level>` only when `flags.bump` is not empty (`internal/tools/ship_report.go:1111-1112`, `internal/tools/ship.go:1650-1655`).
- Setup writes the whole `[pr]` table and keeps only `labels` (`plugins/sdlc/skills/setup/SKILL.md:903-920`). No MCP tool returns the `[pr]` table.
- The dashboard save keeps the other keys of a table (`internal/tools/dashboard_setup_write.go:264-286`). The form shows each enum field with no new UI code (`internal/dashboard/web/static/setup.js:773-824`).

## Goals / Non-Goals

**Goals:**
- One parse of `[pr] releaseIntent` in `internal/config`, used by `pr_prepare`, `pr_apply` and `ship_prepare`.
- One class for each config state in the three readers (see the error policy below).
- `pr_apply` decides the release checks from the config only. No caller flag can turn them off.
- With `"ask"` or no setting, every flow stays as today.

**Non-Goals:**
- Do not remove a stale `release:*` label from an updated PR. Today the skip path does the same (`internal/tools/pr.go:1258-1263`).
- Do not change the release CI scripts. `verify-release-intent.cjs` checks only PRs with a `release:*` label (`internal/tools/payloads/verify-release-intent.cjs:1-25`).
- Add no `[pr.release]` sub-table.
- Add no new `/pr` flag.
- Add no `jsonschema_description` tags to the other `pr_prepare` output fields.
- Do not edit `CHANGELOG.md` by hand. `pr_apply` writes the notes.
- Add no product page. No product page covers this feature (`site/src/data/features.mjs:5-79`).

## Architecture

Touched parts. New elements are green, changed elements are amber:

```mermaid
flowchart LR
  subgraph Skills
    PRS["skills/pr/SKILL.md"]
    SHS["skills/ship/SKILL.md"]
    SES["skills/setup/SKILL.md"]
    OSS["skills/openspec-save/SKILL.md"]
  end
  subgraph MCP_tools["MCP tools"]
    PP["pr_prepare"]
    PA["pr_apply"]
    SP["ship_prepare"]
    SWS["setup_write_sections"]
    DS["dashboard Setup tab routes"]
  end
  subgraph Internal["internal packages"]
    CFG["internal/config: release intent parse"]
    SM["internal/setupmeta: section pr-release"]
  end
  subgraph External
    FS[".sdlc-v2/config.toml"]
    ST[".sdlc-v2/runs/ship-*.json"]
    GH["gh"]
  end
  PRS --> PP
  PRS --> PA
  SHS --> SP
  SHS --> PRS
  SES --> SWS
  OSS --> PRS
  PP --> CFG
  PA --> CFG
  SP --> CFG
  CFG --> FS
  SP --> ST
  PA --> GH
  SWS --> FS
  DS --> SM
  DS --> FS
  SES --> SM
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
  class CFG,SM new
  class PRS,SHS,SES,OSS,PP,PA,SP,DS changed
```

Main runtime flow of `/sdlc:pr --auto` with `[pr] releaseIntent = "off"`:

```mermaid
sequenceDiagram
  participant U as user
  participant K as pr skill
  participant P as pr_prepare
  participant A as pr_apply
  participant F as filesystem
  participant G as gh
  U->>K: /sdlc:pr --auto
  K->>P: call
  P->>F: read [pr] of .sdlc-v2/config.toml
  F-->>P: releaseIntent = "off"
  P-->>K: releaseIntentMode off, next with no release fields
  Note over K: Step 1b skipped. No release question.
  K->>A: title, body, autoMode true
  A->>F: read [pr] of .sdlc-v2/config.toml
  F-->>A: releaseIntent = "off"
  Note over A: release checks skipped, no markers, no label
  A->>G: push, gh pr create or gh pr edit
  G-->>A: PR URL
  A-->>K: Markdown result: url, created, next
  K-->>U: Pull request created: URL
```

States of the setting and of the ship state key:

```mermaid
stateDiagram-v2
  [*] --> absent: no file, no pr table, or no key
  absent --> ask: read gives "ask"
  [*] --> ask: releaseIntent = "ask"
  [*] --> off: releaseIntent = "off"
  [*] --> bad: other value, parse error, or read error
  ask --> stateAsk: ship_prepare stores releaseIntentMode "ask"
  off --> stateOff: ship_prepare stores releaseIntentMode "off", no flags.bump
  bad --> stopped: errors entry or DataError or InfraError
  [*] --> oldState: state file written before the key existed
  stateAsk --> resumedAsk: --resume reads key
  stateOff --> resumedOff: --resume reads key
  oldState --> resumedAsk: --resume, no key counts as "ask"
  stopped --> [*]
```

## Data contracts

Config, before and after (`.sdlc-v2/config.toml`):

```diff
 [pr]
 titlePattern = "^(feat|fix): .+"
+releaseIntent = "off"   # "ask" (default) | "off"
```

Schema delta (`$defs/prSection.properties` in `plugins/sdlc/schemas/sdlc-config.schema.json`):

```json
"releaseIntent": {
  "type": "string",
  "enum": ["ask", "off"],
  "default": "ask",
  "description": "Release intent of /sdlc:pr and /sdlc:ship. \"ask\" (default): each PR gets a release level, and pr_apply adds a release:<level> label. \"off\": the repo has no release pipeline that reads release:<level> labels; the pr step asks no release question, pr_apply adds no release label or markers, and ship skips its release-level confirmation."
}
```

Template line under `[pr]` (`plugins/sdlc/templates/config.toml`):

```toml
# releaseIntent = "ask"   # "ask" (default) | "off" — "off": no release pipeline reads release:<level> labels; /pr asks no release question and adds no release label
```

Shared reader (`internal/config/prrelease.go`):

```go
const (
    ReleaseIntentAsk = "ask"
    ReleaseIntentOff = "off"
)

var ReleaseIntentModes = []string{ReleaseIntentAsk, ReleaseIntentOff}

// A nil table or an absent key gives ReleaseIntentAsk.
func PRReleaseIntent(pr map[string]any) (string, error)

// Error text: [pr] releaseIntent in .sdlc-v2/config.toml is <json.Marshal of Value>;
// allowed values are "ask" and "off". On a marshal error (nan, inf) the text uses fmt.Sprint(Value).
type ReleaseIntentValueError struct{ Value any }
```

Output fields:

```go
// PRPrepareOut, after CommitsSinceBase
ReleaseIntentMode string `json:"releaseIntentMode,omitempty" jsonschema_description:"Release intent setting from [pr] releaseIntent in .sdlc-v2/config.toml. \"ask\": the default, also when the key, the [pr] section or the file is absent; decide a release level. \"off\": the repo has no release pipeline; send no release fields to pr_apply. Empty when the call stopped before the config read or the read failed (see errors)."`

// ShipPrepareOut, next to Flags/Sources
ReleaseIntentMode string `json:"releaseIntentMode,omitempty" jsonschema_description:"Release intent setting from [pr] releaseIntent in .sdlc-v2/config.toml: \"ask\" (default, also when absent) or \"off\" (skip step 6b; dispatch pr with no release fields; flags.bump is dropped). Also stored as releaseIntentMode in the ship state file for --resume. Empty when the read failed (see errors)."`
```

| Field | Type | Encoding | Example |
|---|---|---|---|
| `pr_prepare` `releaseIntentMode` | string | plain text | `"off"` |
| `ship_prepare` `releaseIntentMode` | string | plain text | `"ask"` |
| ship state `releaseIntentMode` | string | JSON string | `"off"` |
| `pr_apply` `warnings` line | string | plain text | `[pr] releaseIntent is "off": ignored releaseLevel, releaseNotes. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.` |

Error policy, one rule for three readers:

| Read result | `pr_prepare` | `pr_apply` | `ship_prepare` |
|---|---|---|---|
| no file or no `[pr]` section | `"ask"` | `"ask"` | `"ask"` |
| key absent | `"ask"` | `"ask"` | `"ask"` |
| `"ask"` / `"off"` | that mode | that mode | that mode |
| TOML that does not parse | `errors` entry, mode `""` | `DataError` + Suggestion | `errors` entry |
| other read error (I/O, a folder at the path) | `errors` entry, mode `""` | `InfraError` + Suggestion | `errors` entry |
| value not a string, or not `"ask"`/`"off"` (case-sensitive) | `errors` entry | `DataError` + Suggestion, before any push or `gh` call | `errors` entry |

- `pr_apply` returns an error because it has no `errors` list. Each tool description states its route.

Combined input rules:

| Pair | Result | Enforced by |
|---|---|---|
| `"off"` + any release field sent to `pr_apply` | ignored. One warning names each sent field | `pr_apply` |
| `"off"` + CLI `--bump` with the pr step | refused: `ship_prepare` `errors` entry. The check reads the raw input, because a `version.preRelease` rule can replace `sources.bump` | `ship_prepare` |
| `"off"` + local `ship.bump`, no CLI `--bump` | ignored. One warning | `ship_prepare` |
| `"off"` + built-in default bump | ignored silently: no user input to report | `ship_prepare` |
| `"off"` + `version.preRelease` or `version.preReleasePolicy`, no CLI `--bump` | ignored silently. These are repo release settings, and `pr_apply` also ignores them with `"off"` | `ship_prepare` |
| `"off"` + release fields given to the pr skill at invocation | the skill sends none | pr skill |
| `"off"` + `idempotency.alreadyBumped` | release fields omitted either way. The `"off"` branch of `next` comes first | pr skill, `pr_prepare` |
| `"ask"` or absent + any input | today's behavior | all |

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Who disables the release checks | `pr_apply` reads the config itself | skill-only fix that sends `skipReleaseCheck: true` | the skip flag fails in unattended mode. PR text cannot change a config value |
| Config shape | `[pr] releaseIntent` | `[pr.release]` sub-table | user choice. Keeps the issue shape. Setup must keep the other `[pr]` keys on each whole-table write |
| Where the value is parsed | one function and two constants in `internal/config`. A test compares them with the schema enum | none recorded in the plan | three tools need it. The schema enum is the source of the values |
| Release fields sent with `"off"` | ignored, one warning | refuse the call | user choice. An old ship text that still sends release fields keeps working |
| Bad or unreadable setting | error in all three tools | a silent `"ask"` | a silent default keeps a broken config unseen (guardrail `validator-error-propagation-complete`) |
| pr skill condition | the value `"off"` alone skips Step 1b and removes every release field in Step 6 | none recorded in the plan | one condition has no mixed state |
| Ship on `--resume` | `ship_prepare` stores `releaseIntentMode` in the state file. A resumed run reads it | none recorded in the plan | a resumed run does not call `ship_prepare`. A config change takes effect on the next fresh run |
| Output field name | `releaseIntentMode` | `releaseIntent` | `pr_apply` output has `releaseIntent` as an object |
| Local `ship.bump` with `"off"` | one warning | silent ignore | a silent ignore keeps a configured value unseen |
| `flags.bump` with `"off"` | dropped | keep it | a shown bump that no PR uses is false |
| Setup and dashboard | new form section `pr-release` (20 sections, 11 cards, 49 fields) | none recorded in the plan | user choice |
| Setup `[pr]` merge | in setup skill text: keep every unset key | tool-side merge in `setup_write_sections` | the skill already reads the file for `labels`. A tool-side merge changes a shared tool contract, which is new scope |

Guardrail note:

- The `[pr]` merge in setup skill text departs from the warning guardrail `mcp-deterministic-work-split`. This is an accepted risk. `setup_write_sections` has no merge for a table with scalar keys, and a tool-side merge is new scope. The guard: `TestSetupSkillsPRMergeKeepsKeys` pins the keep text and the Read failure rows.

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| Setup skill text misses a `[pr]` key during the merge | the key is erased from `.sdlc-v2/config.toml` | the text keeps every key the run did not set. A failed Read stops with no write. `TestSetupSkillsPRMergeKeepsKeys` pins the text |
| Wrong default | teams with a release pipeline lose release labels | the default is `"ask"`. Absent key, section or file gives `"ask"` in all three readers |
| A stale `release:*` label stays on an updated PR with `"off"` | the PR keeps a label that the new mode does not add | non-goal. Today the skip path does the same (`internal/tools/pr.go:1258-1263`). Removal is new scope |
| Resumed run with old state, config now `"off"` | the pr step sends release fields | `pr_apply` reads the config and ignores the fields with a warning |
| Test runtimes with no config stub | tests panic on the new `pr_apply` read | each `prRuntime` literal that `prApplyCoreWith` gets receives a `configReadSection` stub. Tests never read the real config |
| Line-keyed skillcheck maps drift after setup SKILL.md edits | `go test ./internal/skillcheck/...` fails | recompute the four line keys with `grep -n` after the edit |
| Three readers drift apart | one tool accepts a state that another refuses | `TestReleaseIntentReaders_Parity` runs each state through the three tools |

## Migration Plan

- No config migration. An absent key means `"ask"`, today's behavior.
- An old ship state file with no `releaseIntentMode` key counts as `"ask"` on `--resume`.
