# Preplan topic file

Read this page when you plan from a topic file of [`/sdlc:preplan`](../preplan.md) and want to know how the plan reads each section of the file.

```
/sdlc:plan .sdlc-v2/preplan/2026-10-12-auth-flow.md
```

A topic file is a requirements file. The plan reads its sections by the
rules of this page.

## How the plan reads each section

| Topic section | Plan section |
|---|---|
| Goal, Users and effect, Flows | requirements context |
| Problem and benefit, Risk if wrong | Context |
| Non-goals, `Smallest cut:` line | Key Decisions |
| Decisions rows | requirements |
| Contracts blocks of live rows | Key Decisions and requirements. Each task that builds the surface copies the block into its Contract |

- If the plan template has no `Context` or `Key Decisions` section, the plan
  records the same content as requirement items.
- A `Decisions` row whose decision starts with `Dropped:` or `Moved:` is not a
  requirement. The `Smallest cut:` line is not a requirement either.
- A scope option under `Non-goals` that starts with `Offered, not picked:` is
  a non-goal, not a requirement. The line `None stated.` gives the Key
  Decisions bullet "Non-goals: none stated" and no discovery question.
- A `Contracts` block whose label lists no live row is not a requirement. The
  `No contract:` line adds nothing.

The plan writes the smallest cut with the decision text of each picked row,
not the row number. With no `Smallest cut:` line, the smallest cut is all
proposals that are not dropped or moved.

## Working notes, the Plan line and the planned mark

Plan skips the Working notes section and the `**Plan:**` line. When the plan
is done, Step 7 sets the status of each topic file that the plan read to
`planned`. Step 7 also writes the plan file path on the Plan line. A plan that
stops or fails before these marks marks nothing. The marks come before the
`done` call, so an error at that call or after it leaves the files `planned`.

- A topic file with the status `planned` is read like any other topic file.
- Step 1 records the path and the topic name of each topic file in the run
  evidence, so Step 7 can find the files when an OpenSpec change sets the
  `**Source:**` line.
- A failed mark prints this warning, and the plan continues:
  `Warning: topic <topic> not marked planned — <error text>.`
  The recovery text of the error follows in a code block. The topic file
  stays as it was. Set the status from the dashboard menu.
- If the record is not in the run evidence, Step 7 marks nothing and prints:
  `Topic files not marked planned: no topic-files record.`
- If the read of the record fails, Step 7 marks nothing and prints:
  `Topic files not marked planned: the topic-files record was not read — <error text>.`
- The plan shows each topic name, path and error text as data: in a code
  span, at most 200 characters, with a token, key or password replaced by
  `***`.
- A record line with no tab, or with an empty path or topic, is skipped with:
  `Warning: topic-files line <n> skipped.`
- If the topic name finds another topic file than the recorded path, the plan
  marks that file and prints:
  `Warning: topic <topic> names <preplanFile>, not <path>.`
  Set the right status from the dashboard menu.

## Empty or absent sections

If `Problem and benefit`, `Risk if wrong` or `Non-goals` is empty or absent
(an older topic file has none of them), the plan asks one discovery question
for each such section, except with `--auto`.

With `--auto`, the plan asks no question. It takes the narrowest reading,
records it in Context or Key Decisions, and adds a `Deviations & assumptions`
row with `asked=no`.

A section that the topic file already fills answers its question, so the plan
does not ask it again. An empty `Goal`, `Users and effect` or `Flows` section
makes the requirements vague, so the plan asks its usual discovery questions.
An empty `Contracts` section, or a live row with no contract answer, gives one
discovery question for the shapes. The plan records each shape of the answer
as it records a block. With `--auto`, the plan asks no question. It writes the
Key Decisions bullet "Contracts: not stated for <the decision text of each
live row with no answer>; each task decides its Contract shape" and adds one
`Deviations & assumptions` row with `asked=no`. A task that changes the shape
of a contract also adds one `Deviations & assumptions` row that names the
contract.

## Several topic files

Give two or more topic files to plan them in one run:

```
/sdlc:plan .sdlc-v2/preplan/2026-10-12-auth-flow.md .sdlc-v2/preplan/2026-10-12-session-store.md
```

- The plan reads each file with the rules above, in argument order, and
  numbers the requirements across all files.
- For each topic, it writes one non-goal entry and one smallest-cut entry in
  Key Decisions, one contract entry for each live block, and one root problem
  in Context. Each entry starts with the topic name. If the plan template has no such section, the plan records the
  entry as a requirement item.
- When two files contradict each other, the plan asks one question for each
  conflict. With `--auto`, the earlier file wins, and the plan records the
  choice in `Deviations & assumptions`.
- The `**Source:**` header of the plan lists the paths, separated by `, `,
  unless an OpenSpec change sets the source. A resumed run reads the paths
  back from that header.

The plan checks the paths before it starts a run. If a path is not a topic
file, the plan stops and prints the path. `--spec`, with or without a change
name, also stops the plan when it comes with two or more paths. Put a path
with spaces in double quotes. The [flags](./flags-and-gotchas.md#flags) table
has the full rule.
