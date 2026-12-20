# Data sources

Read this page when you want to know what each block of the [`/sdlc:stats`](../stats.md) tab reads, why a block shows fewer rows than you expect, or how the usage data reaches the tab.

## Data sources

The Stats tab reads files that already exist in each registered repo. It writes nothing. A block with no source shows `No data`, and a repo that cannot be read shows its cause. The tab reads the 10000 newest rows of `runs.jsonl`, so the Pipelines, Phases and Issues blocks cover only those rows.

| Block | Reads | Notes |
|---|---|---|
| Items | The item files in `.sdlc-v2/items/` and their git history | Counts deferred items only. Shows the last 12 weeks, the open items over 30 days and the oldest open items of severity high or critical. Without git history it shows the open counts only and adds a warning. That happens when the repo is not a git repository, the git log fails, git is not found, git ignores the folder, or the git log of the folder is over 4 MiB. |
| Pipelines | The run history, `.sdlc-v2/history/runs.jsonl` | Counts each ship and plan run one time. |
| Skills | The usage records, `.sdlc-v2/history/usage.jsonl`, and the `SKILL.md` files of the plugin | Counts the starts of each skill by you and by another skill. A skill with no start shows `Not used`. A usage log over 16 MiB is read from its last 16 MiB only, with a warning, so the counts can be low. |
| Phases | The run history | Average and median time of each phase. The work and wait split uses the wait time that a run row holds. |
| Issues | The ship rows of the run history | Average and median count of issues found, fixed and left open. |

The wait records, `.sdlc-v2/history/waits.jsonl`, reach the page through the run history: when a plan or ship run ends, the run row stores the wait time of each phase. The tab does not read the wait file itself. It does not read the learnings entries or any learnings stats either.

## Flow of the usage data

Changed flow of the usage data:

```mermaid
flowchart TB
  subgraph Before
    direction TB
    B1[Skill starts] --> B2[Skill works] --> B3[Plan or ship ends] --> B4[History row with total time]
  end
  subgraph After
    direction TB
    A1[Skill starts] --> A2[Hook saves usage record]:::new
    A2 --> A3[Skill works]
    A3 --> A4[Hooks log closed waits and session start and end]:::new
    A4 --> A5[Plan or ship ends]
    A5 --> A6[History row with phases, wait time and issues]:::changed
  end
  Before ~~~ After
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Before:
1. A skill starts and works. No record shows it.
2. A plan or ship run ends. The history gets one row with the total time.

After:
1. A skill starts. A hook saves one usage record. A failed write does not stop the skill (new).
2. Hooks log each closed wait and each session start and end (new).
3. A plan or ship run ends. The row also holds the phases, the wait time and the issues (changed).
