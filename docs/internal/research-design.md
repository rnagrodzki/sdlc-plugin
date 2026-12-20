# Research skill design notes

Read this page when you change `plugins/sdlc/skills/research/SKILL.md` or the research tool (`internal/tools/research*.go`). It explains why the routing rules of the skill hold. The skill file keeps only the rules that the model follows.

## Resume safety

The research file and the notes folder are the checkpoint:

- Each step writes through the research tool before the next step reads the file.
- Workers start only after step 2 writes the rows, so a row with state open has no merged finding (R6).
- R2 merges the notes of an interrupted worker.
- The Depth and Format lines carry the flags across runs.

The round count is `checkRuns` of the context output or the check output. It is never kept in memory:

| File | Notes folder at reopen | `checkRuns` and worker ids |
|---|---|---|
| `complete` | usually gone: the final check deleted it | start at 0 |
| `complete`, the delete failed | stays | continue from the earlier run |
| `partial` | stays, with `check.jsonl` | continue from the earlier run |

The one value that lives only in the conversation is the worker ids and rows of the current waves (step 4.6 of the skill). A compaction that loses them routes as R6 and accepts a repeat worker.

## Tool next values

The skill routes on its step table and its check routes, not on a `next` text. Each `next` text names the same target, so the two never disagree:

| Action | `next` | Step |
|---|---|---|
| context | `Write the Question section, or follow the resume rules.` | 2, or the resume table |
| write of a section or a status | one text for each section, one for `written: false` and one for each status write | the next row of the step table |
| note | `Return to the skill. The merge runs after the wave.` | the worker ends. The skill waits at step 4 |
| merge | `Run the next wave, or the check action after the last wave.` | 4 or 6 by the step 5 rule |
| check | one text for each outcome (see **Check routes** of the skill) | the step of that outcome, then the check routes |

A `next` text or a Suggestion that asks for a hand edit (delete the notes folder, `merge.json` or `check.jsonl`, add a heading, a Status line or a Q id) is for the user. The skill never makes the edit: see **Hand-edit requests** of the skill.

When you change a `next` text in `internal/tools/research*.go`, check that this table still names the same step.

## Copy sites of the `Research error:` line

| Copied value | Rule |
|---|---|
| first line of a tool error | the skill copies the first line, cut to 200 characters, with a token, key or password replaced by `***`. The tool masks values it echoes, but does not cap the whole message |
| a refused flag, pair or caller | the line names the flag and the allowed values. It copies no flag value and no path |

`internal/skillcheck/skillcheck_research_test.go` pins this table and checks that each `Research error:` line of the skill holds no value or path placeholder.
