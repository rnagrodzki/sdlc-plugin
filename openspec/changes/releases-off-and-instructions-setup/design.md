# Design

## Context

- The config check and the release script refuse both release switches off. `pr_prepare`, `pr_apply` and `ship_prepare` share one reader of the release intent.
- 13 keys of `[instructions]` exist in three files. Only a hand edit changes them now.
- The guardrail editor of the Setup page is the model for the instruction editor.

The touched parts, with new and changed elements marked:

```mermaid
flowchart TB
  subgraph skills["Skills"]
    SU["/sdlc:setup"]:::changed
    PR["/sdlc:pr, /sdlc:ship"]
  end
  subgraph page["Setup page"]
    ST["release status"]:::new
    IE["instruction editor"]:::new
  end
  subgraph tools["MCP tools and routes"]
    PP["pr_prepare, pr_apply, ship_prepare"]:::changed
    SW["setup_write_sections, scaffold_ci"]:::changed
    RT["/api/setup-state, /api/setup-save"]:::changed
  end
  subgraph pkg["internal/config"]
    RU["VersionReleasesOff"]:::new
    PA["ParseInstructionLists"]:::new
  end
  subgraph ext["git, gh, filesystem"]
    CF["config.toml, local.toml, user file"]
    CI["release-on-main.cjs, promote-release.cjs"]:::changed
  end
  SU --> SW
  PR --> PP
  ST --> RT
  IE --> RT
  PP --> RU
  SW --> RU
  RT --> RU
  RT --> PA
  RU --> CF
  PA --> CF
  CI --> CF
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Goals / Non-Goals

**Goals:**

- A repo turns releases off with no error in the config file, in `/sdlc:setup` and on the Setup page.
- The Setup page shows and edits each instruction list that a run reads.

**Non-Goals:**

- Instruction lists for more skills.
- An editor for `[harden.instructions]`.
- Dotted TOML keys in the CI scripts.
- Removal of installed CI files.
- A lock for setup saves.

## Runtime flows

Release intent of a PR:

```mermaid
sequenceDiagram
  actor U as User
  participant S as /sdlc:pr
  participant T as pr_prepare
  participant F as .sdlc-v2/config.toml
  U->>S: /sdlc:pr
  S->>T: pr_prepare
  T->>F: read [pr] releaseIntent
  alt key absent
    T->>F: read [version]
  end
  T-->>S: releaseIntentMode "off"
  S-->>U: no release question, PR with no release label
```

Save of an instruction list:

```mermaid
sequenceDiagram
  actor U as User
  participant P as Setup page
  participant R as /api/setup-save
  participant F as Config files
  U->>P: edit a list, Review and save
  P->>R: instructions with the hash of each list
  R->>F: read the three files
  alt a change is refused
    R-->>P: 400 SETUP_INVALID, no write
  else all changes are valid
    R->>F: write user, then team, then project
    R-->>P: written, failed
  end
  P-->>U: save note, or the message at the list
```

## Persisted state

States of the release setting in `[version]`:

```mermaid
stateDiagram-v2
  [*] --> NotSet
  NotSet --> Off: no releases
  NotSet --> On: one switch true
  On --> Off: both switches false
  Off --> On: one switch true
```

Config of a repo with no releases:

```diff
 [version.tag]
-enabled = true
+enabled = false
 [version.versionFile]
 enabled = false
```

States of one list in the project file:

```mermaid
stateDiagram-v2
  [*] --> Absent
  Absent --> Filled: add an entry
  Absent --> Empty: Hide my user list here
  Filled --> Absent: remove the last entry
  Empty --> Absent: Show my user list here
  Empty --> Filled: add an entry
```

## Data contracts

| Field | Type | Encoding | Example |
|---|---|---|---|
| `instructions.keys[]` | key row | `{key, label, group, when}` | `{"key":"pr","label":"/pr","group":"skill","when":"After /pr, or after the pr step of /ship."}` |
| `instructions.files.<file>.<key>` | list | `{hash, entries}` | `{"hash":"4f53cda18c2baa0c","entries":[]}` |
| `instructions.errors.<file>` | text | at most 500 characters, masked | `instructions.pr[1].text: the text is blank. set a non-blank string or a non-empty array of strings.` |

```go
// One changed list in the body of POST /api/setup-save.
type DashboardSetupInstructionChange struct {
	File    string                      `json:"file"` // "team" | "project" | "user"
	Key     string                      `json:"key"`
	Op      string                      `json:"op"`   // "set" | "remove"
	Hash    string                      `json:"hash"` // "" when the key was absent
	Entries []DashboardSetupInstruction `json:"entries,omitempty"`
}
```

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Form of "releases off" | Both switches written as `false` | A new config key; an absent switch as `false` | Users already try this form. The page shows an absent switch as "yes" |
| Changelog on with both switches off | Error, as now | Accept it | A changelog entry needs a version |
| Copies of the rule | One function in Go and one copy in each script and the page, with one case file | No shared cases | The scripts and the page cannot call Go code. A difference fails a test |
| `releaseIntent` that is set | Wins over the rule | The rule wins | A user can keep the question for another reason |
| Release script | Code 0 and one line | Code 1 | A push to `main` in such a repo is correct |
| Promotion script | Code 1 | Code 0 | A person starts it to get a release |
| Missing CI file with releases off | Existing action `skipped` and one warning | A new action | No reader of the action must change |
| Place of the lists | Own field in the state and save messages | A new setup section | A new section changes the `/setup` menu and all section counts for no gain |
| Save unit | One whole list with the hash that the page read | One entry | An entry has no id and the order matters. The hash stops a save over a hand edit |
| Empty list | Accepted in the project file only | Refused, or accepted in each file | An empty project list hides the user list. It has no meaning in the other files |
| User-file save of a list | The project list stays | Reset of the project copy, as for other fields | Both lists are valid at the same time |
| Stored `[version]` keys in `/setup` | The skill sends them again | A tool that merges | Departs from the warning guardrail `mcp-deterministic-work-split`. `/setup` does the same for `[pr]` now, and one more tool input is out of scope |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| A wrong rule stops the release of a repo that makes releases | No tag and no error | Only two explicit `false` values count. One case file tests each copy |
| An installed `release-on-main.cjs` is older than number 12 | CI still fails on this config | `scaffold_ci` reports it as outdated. The docs give the update command |
| A save loses an instruction list | Lost work of a developer | Checks before any write, a hash for each list, a temp file and a rename for each file |
| Two processes save at the same time | One change can be lost | Not solved. Setup saves have no lock now. The hash makes the time window small |
| A larger body limit of the save route | More memory for one request | The route stays behind the Origin and token checks. The limit equals the read limit of one config file |
