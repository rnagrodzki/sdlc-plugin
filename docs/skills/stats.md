# /sdlc:stats

See how your work goes across all registered repos: items, skill use, phase times and issues, on the Stats tab of the dashboard.

## Why use it

The Stats tab answers questions about past work with no manual count: how many items you open and close, which skills you start, where a run waits.
You run the skill once. It opens the tab, counts the open deferred items, and offers to triage them.

## Example

Open the Stats tab:

```text
/sdlc:stats
```

The skill opens the dashboard on the Stats tab and prints one line:

- `Stats: <url>`

Then it counts the open deferred items. With open items, it asks `Start the deferred skill now?`. With none, it prints `No deferred items open.`

## What you get

- See one total and one row for each registered repo, with no switch of repo or session.
- Track the deferred items you open and close each week, and the oldest open high items.
- Learn which skills you start yourself and which skills start other skills.
- See where a plan or ship run spends its time, split into work and wait.
- Go from the numbers to the backlog: the skill offers to start [/sdlc:deferred](./deferred.md) when items are open.

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| Step 1: Open the Stats tab | tool | Makes one `dashboard` call with the tab set to `stats`. It prints `Stats: <url>`, or `Stats: <previewUrl>` in a T3 Code thread. A dashboard error prints the address and the cause, and the skill goes on. | The dashboard address | no | always |
| Step 2: Count the open deferred items | tool | Makes one `ship_state` call that lists the deferred items. It keeps the count of open items. This is the call of step 1 of `/sdlc:deferred`, so both skills show one count. An error prints the cause and ends the skill. | The count of open items | no | always |
| Step 3: Offer the triage | skill | Asks `Start the deferred skill now?` when the count is above 0. On `Yes`, it starts `/sdlc:deferred`. With a count of 0, it prints `No deferred items open.` | The started deferred skill, or nothing | no | always |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:stats`. The skill takes no flag and no other argument. |
| Ends | After Step 3. An error of the count call in Step 2 ends it at once. A dashboard error does not end it. |
| Asks the user | One time, in Step 3, and only when open deferred items exist. |
| Resume | none |

## Reference

### Data sources

The Stats tab reads files that already exist in each registered repo. It writes nothing. A block with no source shows `No data`, and a repo that cannot be read shows its cause.

| Block | Reads | Notes |
|---|---|---|
| Items | The item files in `.sdlc-v2/items/` and their git history | Counts deferred items only. Shows the last 12 weeks, the open items over 30 days and the oldest open high items. Without git history it shows the open counts only. |
| Pipelines | The run history, `.sdlc-v2/history/runs.jsonl` | Counts each ship and plan run one time. |
| Skills | The usage records, `.sdlc-v2/history/usage.jsonl`, and the `SKILL.md` files of the plugin | Counts the starts of each skill by you and by another skill. A skill with no start shows `Not used`. |
| Phases | The run history | Average and median time of each phase. The work and wait split uses the wait time that a run row holds. |
| Issues | The ship rows of the run history | Average and median count of issues found, fixed and left open. |

The wait records, `.sdlc-v2/history/waits.jsonl`, reach the page through the run history: when a plan or ship run ends, the run row stores the wait time of each phase. The tab does not read the wait file itself. It does not read the learnings entries or any learnings stats either.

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

## Related skills

- [/sdlc:dashboard](./dashboard.md): runs the page that shows the Stats tab.
- [/sdlc:deferred](./deferred.md): triages the open items that the items block counts.
- [/sdlc:ship](./ship.md): writes the run rows that the phase and issue blocks read.
