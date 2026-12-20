# /sdlc:preplan

Answer one question at a time, and turn a vague idea into a topic file that `/sdlc:plan` reads as its requirements.

## Why use it

You have an idea, but it is still vague. The goal, the users, the risk and the scope are not written down.
`/sdlc:preplan` asks you one question at a time and writes each answer into one topic file. It checks each proposal against your plan guardrails, so you find a conflict before a plan run finds it.
The skill starts no plan run and writes no plan. It works while plan mode is active.

## Example

```text
/sdlc:preplan auth flow
```

What happens:

1. On 2026-10-12 (UTC), the skill creates `.sdlc-v2/preplan/2026-10-12-auth-flow.md` and asks the first question, about the goal.
2. Each answer goes into the file before the next question.
3. Each proposal is checked against your plan guardrails before you see it as accepted.
4. When you answer "done" and the final check passes, the file gets the status `ready for plan`.
5. The skill asks what to do next: start `/sdlc:plan` with this file, start a new idea, or stop.

## What you get

- **Think the idea through before you plan.** The questions are about function and effect: who uses the change, what changes, and what fails. None is about code, except the contract shapes: URLs, payload fields, data fields, config keys and message fields.
- **Find a guardrail conflict early.** The skill reworks or drops a proposal that breaks an `error` guardrail, and asks you about a `warning` guardrail.
- **Get a written record.** One Markdown file holds the goal, the problem, the users, the risk, the non-goals, the flows, the contracts and the decisions.
- **Stop and continue later.** The topic file is the only state. Run the command again with the same topic, and the dialogue goes on from the file.
- **Go from the idea to the plan in one session.** At the end, start `/sdlc:plan` with one or more ready topic files.

## Steps

| Step | Actor | What it does | Hands over | Optional | When |
|---|---|---|---|---|---|
| Step 0: Announce and take the topic | skill | Prints the announce line and takes the topic from the argument. It asks for the topic when the argument is empty. | The topic name | no | always |
| Step 1: Load the guardrails and the topic file | tool | Calls `preplan_context` to load the plan guardrails and to create the topic file, or to add the absent section headings. Prints a link to the topic file. | The guardrails and the topic file path | no | always |
| Step 2: Read the topic file | skill | Reads the topic file, sets the status to `in progress` and converts an old-form file. On a new topic file it writes the argument as an `idea:` note. It lists the notes of an earlier run as not checked. Then shows the start card. | The gaps in the topic file | no | always |
| Step 3: Ask one question | skill | Asks one question about the first gap and writes the answer into its section. When an answer needs outside facts, it offers a research run first (see [Research run](#research-run)). It asks one contract question at a time, for the first live proposal with no contract answer. | An updated topic file section | no | until no section is empty or the user is done |
| Step 4: Check the proposals against the guardrails | skill | Checks each live proposal against the guardrails. It writes the Decisions section after each answer to a warning question. It reworks or drops a proposal that breaks an `error` guardrail. It removes the numbers of dropped and moved proposals from `Contracts` and writes the new shapes of a reworked proposal there (see [Effect on the Contracts section](preplan/guardrail-check.md#effect-on-the-contracts-section)). It tells you about each number in `Contracts` that is not a live proposal. It goes on to the handoff only when each live proposal has a contract answer. | A topic file with a `**Guardrail check:**` line | no | after each Step 3 answer |
| Step 5: Hand off to plan | skill | Deletes the Working notes before it sets the status. Then it sets the status to `ready for plan`, shows the end card and asks what to do next: start `/sdlc:plan`, start a new idea, or stop. When `openspec/config.yaml` exists, it also offers `Check against OpenSpec`: it prints the report of `/sdlc:verify-requirements`, changes no file and asks again (see [Hand off to plan](preplan/dialogue.md#hand-off-to-plan)). | A topic file with the status `ready for plan` | no | the check passes with a contract answer for each live proposal and no empty section, or you choose the handoff with empty sections |

### Run facts

| Fact | Value |
|---|---|
| Starts | With `/sdlc:preplan [topic]`. The skill creates or reopens the topic file of the topic. |
| Ends | After Step 5, when the user starts plan, starts a new idea or stops. The user can cancel at any step, and the status becomes `paused`. A tool error in Step 1 or Step 2, the `idea:` note write included, stops the run without `paused`: the status stays as the file holds it. A failed Working notes delete in Step 5 stops before the `ready for plan` write, so the status stays `in progress`. When the user stops, starts a different new idea or cancels the new topic question, the skill prints the [next-step message](preplan/dialogue.md#next-step-message). |
| Asks the user | One question at a time, for the topic when it is absent and then for each gap in the topic file. When an answer needs outside facts, one more question first: run research, answer without research, or cancel. A research bullet in `Open questions` is asked later, like any gap. |
| Resume | Run `/sdlc:preplan <topic>` again. The skill continues from the topic file. A paused research run also leaves its research file and notes folder under `.sdlc-v2/research/`. The next offer for the same answer sends the same research topic, so research continues that file. |

### Research run

When one of your answers needs facts from outside the repo, such as a limit of a vendor or the behavior of a library, the skill offers a research run before it writes the answer. You can run research, answer without research, or cancel. A run calls [/sdlc:research](research.md) with the topic file as context. The research workers run in the foreground, so the skill waits for them. This is the one case where preplan starts workers.

After the run, the skill writes the answer into its section. What the topic file holds depends on how the run ended:

| Research ended | Topic file | Chat |
|---|---|---|
| complete, no gaps | `Research: <path>.` at the end of the Reason cell of the supported Decisions row. An earlier `Research gaps:` or `Research paused:` bullet of the same file is removed | The summary text, in a code block labelled as research output. |
| complete or partial, with gaps | The `Research:` note, and an `Open questions` bullet `Research gaps: <n> in <path>.` | `Research <topic>: <n> gaps.` |
| paused | An `Open questions` bullet `Research paused: <path>, topic "<topic>".` and no note. A gap count of a paused run adds no gaps bullet | `Research <topic>: paused.` and the command to resume. |
| error, or no result | No note. | The error line in a code block, or `Research returned no result.` |

A bullet is an open question, so the skill asks it after the earlier gaps. Your answer to a bullet, whether you accept the gaps or skip the research, removes it. A new offer for the same answer reuses the topic of a paused run, so research continues the same file and starts no second file.

### Topic card

The chat shows a status card of the topic. A client that shows no cards prints the same data as text.

| Moment | Card |
|---|---|
| The dialogue starts | start card |
| The topic is ready or paused, or the `paused` write fails | end card |

The first card error of a run prints one warning line. A later card error prints nothing. The dialogue continues. See [the card tool](../dashboard.md#the-dashboard_card-tool).

No card shows when the skill ends before the dialogue starts. The skill prints one line that says so.

## More examples

### Start without a topic

```text
/sdlc:preplan
```

The skill asks for a short topic name first. If you cancel at this point, no file is created.

### Continue a topic later

```text
/sdlc:preplan auth flow
```

The file `2026-10-12-auth-flow.md` already exists, so a run on a later day continues it. The status becomes `in progress`, and the skill lists the open questions, if any. Then the dialogue goes on from the first gap.

### Plan from a topic file without the handoff

```text
/sdlc:plan .sdlc-v2/preplan/2026-10-12-auth-flow.md
```

Use this after you chose "Stop" at the handoff, or when the plan skill stopped with an error. The skill prints this command when you stop. Give only the plan file to `/sdlc:ship` or `/sdlc:execute`: both stop on a topic file.

## Flags

| Flag | Meaning |
|---|---|
| `[topic]` | Short topic name. It becomes part of the topic file name. With no topic, the skill asks you for one. See [Topic name](./preplan/topic-file.md#topic-name). |

## Reference

- [Topic file](./preplan/topic-file.md) — the file name, the sections, the status values, the format rules and the errors at the start.
- [Dialogue and handoff](./preplan/dialogue.md) — the order of the questions, the cut question and the options at the handoff.
- [Guardrail check](./preplan/guardrail-check.md) — what the skill does when a proposal breaks a guardrail, and the errors that stop the check.

## Related skills

- [/sdlc:plan](plan.md) — Plans the work after the topic file is ready. Use it directly when your requirements are already clear.
- [/sdlc:research](research.md) — Researches a question with checked sources. Preplan calls it when an answer needs outside facts.
- [/sdlc:verify-requirements](verify-requirements.md) — Checks a topic file with no dialogue and prints a report of findings.
