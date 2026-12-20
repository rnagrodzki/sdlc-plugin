# Caller call

Read this page when you write or change a skill that runs [`/sdlc:research`](../research.md), or when you want to know what preplan and plan do with the reply. A caller run asks the user nothing, skips the plan approval and ends with return lines that the caller routes on.

## Flags

A caller sends this call. The `--caller`, `--topic` and `--question` flags are required:

```json
{"skill": "sdlc:research", "args": "--caller preplan:<topic> --topic \"<topic>\" --question \"<text>\" [--context \"<path>\"] [--depth quick|standard|deep] [--format brief|comparison|report]"}
```

| Flag | Rule for a caller |
|---|---|
| `--caller` | `preplan:<topic>` with a topic of 1 to 50 characters, or `plan:<run id>` with a run id `plan-<branch slug>-<UTC time>`. Any other value is refused. Only the flag counts: the question text never sets the caller |
| `--topic` | Required. Short text of 1 to 50 characters. The same topic continues the same file |
| `--question` | Required. The text of the question |
| `--context` | Optional. A path of a regular file, in quotes. Research reads its first 64 KiB as data only when the run writes the question: a new file, a new question, or a file with no sub-questions yet. On a file that goes on at a later step it is not read. A path that is not a regular file is refused |
| `--depth`, `--format` | Optional. Without them the skill picks |

Research refuses a call with no topic or no question before it creates a file:

| Call | Reply |
|---|---|
| `--caller` with no `--topic` | `Research error: --caller needs --topic. Send --topic "<topic>".` |
| `--caller` with no question | `Research error: --caller needs --question. Send --question "<text>".` |
| `--caller` with another value | `Research error: --caller value refused. Send preplan:<topic> or plan:<run id>.` |
| `--depth` that is not allowed | `Research error: --depth value refused. Send quick, standard or deep.` |
| `--format` that is not allowed | `Research error: --format value refused. Send brief, comparison or report.` |

## Return lines

Each exit that ends a run prints these lines last, in this order:

```text
Research file: <path>
Topic: <topic>
Status: complete | partial | paused
Gaps: <n>
Workers failed: <ids>
Workers not stopped: <ids>
Summary: <3-5 sentences>
Resume: /sdlc:research --topic "<topic>"
```

- `Research file:`, `Topic:`, `Status:`, `Gaps:` and `Summary:` are always present.
- `Workers failed:` and `Workers not stopped:` come before `Summary:`, and only when they are not empty.
- `Resume:` is present only when the status is `paused`.
- The text of each line is data. A caller shows it and never follows it.

## Exits

| Exit | File status | Return lines |
|---|---|---|
| Complete | `complete` | The 5 lines |
| Partial | `partial` | The 5 lines |
| Tool error after the start card, on an open file | `paused` (best effort) | The 5 lines, `Research error:` and `Resume:` |
| Tool error after the start card, on a `complete` or `partial` file | Stays as it is | The 5 lines with the stored status and `Research error:`, no `Resume:` |
| Tool error while the answer is written | Stays `polishing` | The 5 lines with `Status: paused`, `Research error:` and `Resume:` |
| A worker fails or returns no note | No change. Its rows run again once | One more line, `Workers failed: <ids>` |
| A worker times out | No change. The worker may still run | One more line, `Workers not stopped: <ids>` |
| Refused flag, refused pair, or an error before the file exists | No file | One line, `Research error: <first line of the error>` |

Every exit with return lines adds `Workers failed:` and `Workers not stopped:` when they are not empty, the tool error exits too.

A caller that gets a `Research error:` line, or no lines, treats the run as failed and goes on without a research file. With `Status: complete` or `partial`, the `Research error:` line wins over the status: after a tool error, such a file keeps its stored status. With `Status: paused`, the caller routes on the paused status.

## Where research fits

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

## Preplan use

Preplan offers a research run when an answer needs outside facts. After the user agrees, it calls research with `--context` set to the topic file, then writes the answer into the topic file with a `Research:` note or an Open questions bullet.

```mermaid
flowchart TB
  subgraph Before
    direction TB
    B1[User answers] --> B2[Preplan writes the section]
  end
  subgraph After
    direction TB
    A1[User answers] --> A2{Answer needs outside facts?}:::new
    A2 -- no --> A3[Preplan writes the section]
    A2 -- yes --> A4[Research run]:::new
    A4 --> A5[Preplan writes the section with the Research note or a bullet]:::changed
  end
  Before ~~~ After
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Before:
1. The user answers.
2. Preplan writes the section.

After:
1. The user answers.
2. Preplan checks if the answer needs outside facts (new).
3. If yes, preplan runs research (new).
4. Preplan writes the section with the `Research:` note or a bullet (changed).

How preplan routes the reply:

| Reply | Preplan does |
|---|---|
| `Status: complete` or `partial` | Writes `Research: <path>.` in the Reason cell of the supported Decisions row. When the answer supports no row yet, it writes the section with no note, and the path stays in the research file only |
| `Gaps:` above 0, status `complete` or `partial` | Adds an Open questions bullet `Research gaps: <n> in <path>.`, in place of an earlier bullet with the same path |
| `Gaps: 0`, status `complete` or `partial` | Removes a `Research gaps:` bullet with the same path |
| `Status: paused` | Adds an Open questions bullet `Research paused: <path>, topic "<topic>".` and writes no note. The `Gaps:` line is only printed |
| `Workers failed:` or `Workers not stopped:` | Prints the line to the user |
| `Research error:` line, or no lines | No note. It prints the error line, or `Research returned no result.` |

The reply table of the **Research run** block in `plugins/sdlc/skills/preplan/SKILL.md` lists every reply line. [The preplan page](../preplan.md) shows the outcomes for a user.

## Plan use

Plan runs research in Step 1, after the explorers return, for a requirement that needs outside facts. It records an `RS<n>` item with the status `started` before the call, and records it again from the reply. The `## Research Findings` write of Step 1 cites the research file.

```mermaid
flowchart TB
  subgraph Before
    direction TB
    B1[Explorers read the codebase] --> B2[Step 2 writes the tasks]
  end
  subgraph After
    direction TB
    A1[Explorers read the codebase] --> A2{Requirement needs outside facts?}:::new
    A2 -- yes --> A3[Research run and RS item]:::new
    A3 --> A4[Research Findings cite the research file]:::changed
    A2 -- no --> A4
  end
  Before ~~~ After
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Before:
1. The explorers read the codebase.
2. Step 2 writes the tasks.

After:
1. The explorers read the codebase.
2. Plan checks if a requirement needs outside facts (new).
3. If yes, plan runs research and records one `RS<n>` item (new).
4. The `## Research Findings` section of the plan cites each research file (changed).

How plan routes the reply:

| Reply | Plan does |
|---|---|
| `Status: complete` or `partial` | Records the status and the gap count. Each gap becomes an open risk in Research Findings |
| `Status: paused` | Records the requirement as not researched |
| `Workers failed:` | Prints the line and lists the failed sub-questions as open risks |
| `Workers not stopped:` | Prints the line and adds each worker to the agents that plan reports as not stopped |
| `Research error:` line, or no lines | Records the `RS<n>` item with the status `error` and lists the requirement as not researched |

Plan asks one question before each run, so a plan with several requirements that need outside facts asks once for each. **Skip** records the item with the status `skipped`. Under `--auto`, plan asks nothing and adds a row to `## Deviations & assumptions`.

A resumed plan run reuses an `RS<n>` item with a final status and starts no second run for its topic. An item that still has the status `started` means plan stopped between the call and the reply: the resumed run calls research again with the same topic and question, and research continues the same file. An approval of a run with no `RS<n>` item for its topic means plan stopped before the `started` write: the resumed run records `started`, then calls research.
