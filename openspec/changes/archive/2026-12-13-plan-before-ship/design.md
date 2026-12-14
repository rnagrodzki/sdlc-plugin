# Design

## Context

See [proposal.md](proposal.md) for the problem. Facts of today that shape the approach:

- One function reads `### Task N:` headings outside code fences (`internal/tools/validators.go:844`). `wave-compute` uses it.
- `ship_prepare`, `wave-compute` and `init` read the plan file in three places (`internal/tools/ship.go:383-402`, `internal/tools/execute_waves.go:48-85`, `internal/tools/execute_state.go:2544-2609`).
- The branch and the rebase occur in the skill text, before the three tools run.
- preplan writes `# Preplan: <topic>` as line 1 of each topic file, in `<main-worktree>/.sdlc-v2/preplan/`.

## Goals / Non-Goals

**Goals:**

- One rule gives the type of a file. The skills and the three tools use the same rule.
- Layer 1 (skill text) stops before any change. Layer 2 (tool code) stops when an agent skips layer 1.
- No real plan stops.

**Non-Goals:**

- No understanding check in ship and no check of plan quality.
- No change of the topic file format and no check of its section headings.
- No way to continue with a file that has no tasks.
- No offer to start plan from the stop.
- No change of the "at least 2 tasks" rule of execute.

## Architecture

Parts that the change touches (new and changed parts marked):

```mermaid
flowchart LR
  subgraph skills
    PP["preplan"]
    SH["ship"]
    EX["execute"]
  end
  subgraph tools["MCP tools"]
    V["validate plan_source"]
    SP["ship_prepare"]
    WC["execute_state wave-compute"]
    IN["execute_state init"]
  end
  subgraph pkg["internal/tools"]
    C["classifyPlanSource"]
    T["extractTasks"]
  end
  subgraph ext["external"]
    FS["filesystem"]
  end
  SH --> V
  EX --> V
  SH --> SP
  EX --> WC
  EX --> IN
  V --> C
  SP --> C
  WC --> C
  IN --> C
  C --> T
  C --> FS
  PP -. "names /sdlc:plan" .-> FS
  class V,C new
  class PP,SH,EX,SP,WC,IN changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Runtime flow when a user gives a topic file to ship:

```mermaid
sequenceDiagram
    participant User
    participant Ship as Skill ship
    participant V as validate
    participant FS as filesystem
    participant SP as ship_prepare
    User->>Ship: /sdlc:ship --plan topic file
    Ship->>V: action plan_source, file
    V->>FS: resolve links, read at most 8 MiB
    FS-->>V: text
    V-->>Ship: PS1 with message and fix
    Ship-->>User: message, fix, stop. No branch, no state
    Note over Ship,SP: When an agent skips the first call
    Ship->>SP: planFile
    SP->>FS: read the same file by the same rule
    SP-->>Ship: errors holds message and fix, no state file
    Ship-->>User: errors, stop
```

No state file gets a new key or a new transition, so there is no state diagram.

## Data contracts

`validate` gets no new field. One new value of `action`:

```diff
-enum=worktree_anchoring,enum=plan_gates
+enum=worktree_anchoring,enum=plan_gates,enum=plan_source
```

| Field | Type | Encoding | Example |
|---|---|---|---|
| `action` | string | plain text, one of 12 values | `plan_source` |
| `file` | string | plain text path, absolute or relative to the active worktree, at most 4096 bytes after it is made absolute | `.sdlc-v2/preplan/2026-12-12-a.md` |
| `findings[].id` | string | plain text | `PS1` |
| `findings[].fix` | string | plain text | `Run /sdlc:plan "<path>" first. …` |

Result of the shared check:

```go
type planSource struct {
	Path    string // absolute
	Kind    planSourceKind // plan, topic file, not a plan, unreadable
	Content string
	ReadErr error
}

func classifyPlanSource(mainRoot, activeRoot, file string) planSource
```

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Place of the check | an action of `validate` | a new MCP tool | a new tool adds its schema to each model call |
| Layers | skill text and tool code | tool code only | the branch exists before the tools run |
| Marker of a topic file | the folder and line 1 | the section headings | section headings can stop a real plan |
| Marker of a plan | 1 or more task headings | the plan header fields | execute can run each file with task headings |
| Read of the file | one read, the content goes to the tool | a second read in the tool | two reads can differ |
| File that cannot be read | a warning, then the errors of today | a stop | the worst failure is a stopped real plan |
| Override | none | a flag, a question | an override lets an agent skip plan |
| Relative path | active worktree in both layers | the working folder of the server | both layers must read the same file |
| Place of the check in `init` | at the place of the read of today | before the config check | the config check writes nothing, so this place is before each write |
| Copied text in messages | mask secrets first, then cut at 300 characters | no mask | a path or a cause can hold a token |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| The check stops a real plan | the user cannot ship | only fixed markers decide. The case table has plans that look like a topic file |
| A changed topic file copy with added tasks passes | the run starts with no plan | no marker is left. This result is accepted |
| An old run whose saved file is a topic file stops on resume | the user runs `/sdlc:plan` | the fix text names the command |
| An agent skips the first check in ship | the branch can exist | `ship_prepare` writes no state. The stop text is the same |
| Test plans with no task heading break | red tests | task 1.1 adds a heading to each one first |
