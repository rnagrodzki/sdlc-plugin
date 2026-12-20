# /sdlc:research

Answer an open question with one research file where each claim has a source and a quote you can check.

## Why use it

You need a fact from outside the repo, such as a vendor limit or the behavior of a library, and an unchecked answer is a risk.
`/sdlc:research` splits the question into sub-questions, runs workers that note each claim with a source and a quote, and checks the result.
You get one file with an answer, a confidence for each sub-question, and a list of what stayed open.

## Example

```text
/sdlc:research --topic "queue choice" --depth standard Which queue library fits 10k jobs a minute?
```

1. The skill shows the sub-questions. You approve, edit or cancel.
2. Workers run in the foreground and note each claim with a source and a quote.
3. The tool checks each source and quote. The skill writes the answer with a confidence for each sub-question.
4. You get `.sdlc-v2/research/2026-12-20-queue-choice.md`, the status `complete` or `partial`, and the number of gaps.

## What you get

- **Claims you can check.** Each claim names its source and holds a quote of at most 300 characters. The tool looks a file or code quote up in the file. A verifier agent checks a web quote on the page. See [Validation](research/validation.md).
- **One file for each question.** The file holds the question, the sub-questions, the findings, the sources, the search log, the answer and the open questions. See [Research file](research/research-file.md).
- **Honest gaps.** A sub-question with no supported claim stays a gap with a reason. It is never filled with a guess.
- **A resume that loses nothing.** Run the command with the same topic, and the skill continues the file.
- **A call from preplan and plan.** They run research for you when an answer needs outside facts. See [Caller call](research/caller-call.md).

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| Step 0: Read the flags | skill | Refuses an unknown depth, format or caller, and a refused flag pair. Takes the question from `--question` or the argument. Derives a topic when the run has none. | The topic and the question | no | always |
| Step 1: Find the research file | tool | Finds the file of the topic or creates it, and shows the start card. With a new question on an existing file, asks you to continue, start fresh or cancel. | The file and its state | no | always |
| Step 2: Write the question and sub-questions | skill | Writes the Question section with the time window, the depth, the format and 2 to 4 viewpoints. Then writes 1 to 12 sub-questions. | A file with open sub-questions | no | a new file, or a new question on an existing file |
| Step 3: Approve the plan | user | Shows the topic, the question and the sub-questions. You approve, edit or cancel. A cancel sets the status `paused`. | Your approval | yes | a run that you start. A call from preplan or plan skips it |
| Step 4: Start the workers | agent | Starts the workers of one wave in the foreground, up to the cap. Each worker notes sources and claims as it finds them. | Notes of the workers | no | until no sub-question is open |
| Step 5: Merge the notes | tool | Builds Findings, Sources and Search log from all notes. | The merged sections | no | after each wave |
| Step 6: Check | tool | Runs the tool checks and the model checks on every tier. On the standard and deep tiers, a verifier also reads the web sources and the skill runs the skeptic pass. A failed check starts one extra round for its rows, in round 1 and not on the quick tier. | The failed checks, if any | no | always |
| Step 7: Write the answer | skill | Writes the Answer section from the findings only. Then the final check sets the status `complete` or `partial`. | The answer and the final status | no | always |
| Step 8: Return | skill | Prints the research file path, the topic, the status, the gap count and a summary. Shows the end card. | The return lines | no | always |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:research [question]`, or with a call from preplan or plan. The skill creates the research file of the topic, or continues it. |
| Ends | After Step 8 with the status `complete` or `partial`. A cancel or a tool error sets `paused`, and the skill prints the resume command. A refused flag ends the run before any file exists. |
| Asks the user | In a run that you start: for the question when you gave none, to continue or start fresh when you give a question and the topic has a file, at most once to clear up the scope, and for the plan (Step 3). A call from preplan or plan asks nothing. |
| Resume | Run `/sdlc:research --topic "<topic>"` again. The file and its notes folder are the only state. |

## Reference

- [Research file](research/research-file.md): the file name, the sections, the statuses and the notes folder.
- [Validation](research/validation.md): the tool checks, the model checks, the quote results and the skeptic pass.
- [Caller call](research/caller-call.md): the flags of a call, the return lines and how preplan and plan use them.

### Flags

| Flag | Default | Values |
|---|---|---|
| `[question]` or `--question` | none | The question text. Give it once, not in both forms. |
| `--topic` | 3 to 6 words from the question | Short topic text of 1 to 50 characters, with at least one letter or digit. With no question, the run continues the newest file of the topic. |
| `--depth` | the skill picks | `quick`, `standard` or `deep`. The worker cap wins over the depth. |
| `--format` | the skill picks | `brief`, `comparison` or `report`. Independent of `--depth`. |
| `--context` | none | Path of a file with background. The skill reads its first 64 KiB as data. |
| `--caller` | `user` | `preplan:<topic>` or `plan:<run id>`. Set only by a calling skill. |

### Config

| Key | Range | Default | File |
|---|---|---|---|
| `research.maxParallelWorkers` | 1 to 8 | 4 | `.sdlc-v2/local.toml` |

The key is the most workers that run at the same time. Rows above the cap run in waves. The file `~/.sdlc/local.toml` can set it too, and the project file wins.

### Where it fits

```mermaid
flowchart TB
  subgraph Before
    direction TB
    B1[preplan] --> B2[plan] --> B3[ship]
  end
  subgraph After
    direction TB
    A1[preplan] --> A2[research, optional]:::new
    A2 --> A3[plan]:::changed
    A1 --> A3
    A3 --> A4[ship]
  end
  Before ~~~ After
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Before:
1. You run preplan, then plan, then ship.

After:
1. You run preplan.
2. Preplan or plan can run research for outside facts (new).
3. Plan uses the research file as evidence (changed).
4. You run ship.

## Related skills

- [/sdlc:preplan](preplan.md): Offers a research run when an answer needs outside facts.
- [/sdlc:plan](plan.md): Runs research in discovery and cites the research file in its plan.
