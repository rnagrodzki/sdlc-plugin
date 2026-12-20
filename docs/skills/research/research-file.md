# Research file

Read this page when you want to know where [`/sdlc:research`](../research.md) keeps its state, what each section of the file holds, or what a status means. The research file and its notes folder are the only state of the skill.

## Example

On 2026-12-20 (UTC), `/sdlc:research --topic "queue choice" ...` creates `.sdlc-v2/research/2026-12-20-queue-choice.md`. A finished file looks like this, cut to one sub-question:

```markdown
# Research: queue choice

**Status:** complete

**Started:** 2026-12-20T09:14:00Z

**Caller:** user

**Validation:** questions 3, answered 3, gaps 0, claims 7, unsourced 0, no quote 0, quotes not found 0, quotes unverified 1, checked 2026-12-20T09:41:00Z

## Question
## Sub-questions
## Findings

### Q1

- The library handles 12k jobs a minute on one node. [S1] — "sustained 12,000 jobs/min"

## Sources
## Search log
## Answer
## Open questions
```

## File name

The file is `.sdlc-v2/research/<date>-<name>.md` in the main worktree, so every worktree of the repo sees the same file. `<date>` is the UTC date of the first run, as `YYYY-MM-DD`. The name comes from the topic with the same four steps as the [preplan topic name](../preplan/topic-file.md#file-name): lowercase, only `a-z` and `0-9` kept, other characters become hyphens, runs of hyphens become one, and the ends are trimmed.

The topic holds 1 to 50 characters and at least one ASCII letter or digit. A run that starts fresh on the same date adds a number: `2026-12-20-queue-choice.2.md`, then `.3.md`. A topic with two or more files uses the newest one.

## Sections

The file starts with the heading, then 4 header lines. Seven sections follow, in this order. Each section has one writer:

| Section | Holds | Written by |
|---|---|---|
| `**Status:**` line | The status of the file | The skill, or the final check |
| `**Started:**`, `**Caller:**` lines | The UTC start time and who started the run: `user`, `preplan:<topic>` or `plan:<run id>` | The tool, when it creates the file |
| `**Validation:**` line | The counts of the last check and its UTC time | The check |
| `## Question` | The question, the added questions, the reason, the scope in and out, the time window, the depth, the format, the viewpoints, the constraints, the missing tools and the done-when line | The skill |
| `## Sub-questions` | A table of 1 to 12 rows: `Q1` to `Q12`, the text, the viewpoint (Lane) and the state `open`, `answered` or `gap` | The skill, and the merge and the check for the state |
| `## Findings` | One `### Q<n>` block for each row. A line is a claim with its source ids and its quote, an `Inference:`, a `Gap:` or a `Conflict:` line | The merge. Each check runs the merge too |
| `## Sources` | One row for each source: id, title, location, kind, date and the sub-questions that use it | The merge, also inside each check |
| `## Search log` | One row for each search: worker, sub-question, query or tool, and the result | The merge, also inside each check |
| `## Answer` | A short answer, then a confidence for each sub-question, in the form of the format line | The skill |
| `## Open questions` | `- ` bullets of what stayed open | The skill |

A claim line reads `- <claim> [S1] — "<quote>"`. A web quote that the verifier could not compare gets `[unverified]` at the end. A file quote that could not be read is only counted in the Validation line. A quote that the check did not find turns the claim into `Gap: quote not found in S1: <claim>`.

The answer takes one of three forms, from the format line:

| Format | Answer |
|---|---|
| `brief` | A short answer, then one line `Q<n>: <answer> (confidence: high, medium or low)` for each sub-question |
| `comparison` | A short answer, then one table: a row for each option, a column for each sub-question, and a last row `Confidence` |
| `report` | A short answer, then one `### Q<n>` paragraph for each sub-question that ends with `Confidence: <value>.` |

You can read the file in any editor. Do not edit the Findings, Sources or Search log by hand: the next merge replaces each `### Q` block that has notes.

## Status values

| Status | Meaning | Set by |
|---|---|---|
| `in progress` | The run is working, or a run stopped before it ended. A reopened file has this status too | The skill |
| `polishing` | The answer is written and the final check has not run | The skill |
| `paused` | You cancelled, or a tool error stopped the run. Resume with the same topic | The skill |
| `complete` | The final check found no failed tool check | The final check |
| `partial` | The final check found a failed tool check. The file keeps its notes | The final check |

The status of a file can be changed from the Research tab of the dashboard, for an `in progress` or `paused` file.

## Notes folder

Next to the file, a folder `<file name without .md>.notes/` holds the working state:

| File | Holds |
|---|---|
| `<worker id>.jsonl` | The notes of one worker: `w1`, `w2` and so on, and `verifier` |
| `merge.json` | The state of the last merge |
| `check.jsonl` | One line for each check run and for each quote result |

The final check deletes the folder when the status becomes `complete`. A `partial` file keeps it, so a later run continues with the same worker ids and the same check count. A failed delete keeps `complete` and tells you the folder to delete.

## Continue an existing file

Run `/sdlc:research --topic "<topic>"` again to continue the newest file of the topic. The skill reads the file and the folder, and takes the first row that matches, from the top. The rows above the last one apply only to a file with the status `in progress`, `paused` or `polishing`:

| The file holds | The skill goes on with |
|---|---|
| No question, or no sub-questions | Writing the question and the sub-questions |
| Notes that no merge took in | The merge |
| The status `polishing` | The answer and the final check |
| Sub-questions that are all answered or gaps | The check, in the next round |
| No findings yet | The plan approval (Step 3). A call from preplan or plan skips it |
| Open sub-questions | Workers for those sub-questions only |
| The status `complete` or `partial` | Nothing: it prints the return lines of the file |

A new question on an existing file reopens it. The sub-questions of the new question join the table, the status becomes `in progress`, and the question section gets an `**Added question:**` line. A reopened `complete` file usually starts with no notes folder, so the check count starts again at 0. A reopened `partial` file keeps its count.

When you give a new question and the topic has a file, the skill asks you to continue it, start fresh or cancel. A fresh start creates a new file with the next number.
