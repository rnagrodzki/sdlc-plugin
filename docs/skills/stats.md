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

- `Stats: <url>#stats`

In a T3 Code thread, the skill opens the tab in a T3 preview tab instead, and prints `Stats: <previewUrl> (T3 preview tab)`.

Then it counts the open deferred items. With open items, it asks `Start the deferred skill now?`. With none, it prints `No deferred items open.`

## What you get

- See one total and one row for each registered repo, with no switch of repo or session.
- Track the deferred items you open and close each week, and the oldest open items of severity high or critical.
- Learn which skills you start yourself and which skills start other skills.
- See where a plan or ship run spends its time, split into work and wait.
- Go from the numbers to the backlog: the skill offers to start [/sdlc:deferred](./deferred.md) when items are open.

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| Step 1: Open the Stats tab | tool | Makes one `dashboard` call with the tab set to `stats`. It prints `Stats: <url>#stats`. In a T3 Code thread it opens a T3 preview tab and prints `Stats: <previewUrl> (T3 preview tab)`. A failed preview tab prints a warning. A dashboard error prints the error text in a fence, with the cause and any address it names, and the skill goes on. | The dashboard address | no | always |
| Step 2: Count the open deferred items | tool | Makes one `ship_state` call that lists the deferred items. It prints each warning about a skipped item file and keeps the count of open items. This is the call of `/sdlc:deferred --list`, so both skills show one count. An error prints the error text in a fence and ends the skill, with a hint to run it again. | The count of open items | no | always |
| Step 3: Offer the triage | skill | Asks `Start the deferred skill now?` when the count is above 0. On `Yes`, it starts `/sdlc:deferred`. With a count of 0, it prints `No deferred items open.` | The started deferred skill, or nothing | no | always |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:stats`. The skill takes no flag and no other argument. |
| Ends | After Step 3. An error of the count call in Step 2 ends it at once. A dashboard error does not end it. |
| Asks the user | One time, in Step 3, and only when open deferred items exist. |
| Resume | none |

## Reference

- [Data sources](stats/data-sources.md): what each block of the Stats tab reads, its caps, and how the usage data reaches the tab.

## Related skills

- [/sdlc:dashboard](./dashboard.md): runs the page that shows the Stats tab.
- [/sdlc:deferred](./deferred.md): triages the open items that the items block counts.
- [/sdlc:ship](./ship.md): writes the run rows that the phase and issue blocks read.
