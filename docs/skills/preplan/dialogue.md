# Dialogue and handoff

Read this page when you want to know which question comes next, what "done"
and "cancel" do, or how a finished topic goes to
[`/sdlc:plan`](../plan.md).

## Example

A run of `/sdlc:preplan auth flow` on a new topic goes like this:

1. The skill asks about the goal, then the problem and benefit, the users and
   effect, the risk and the non-goals. It asks one question at a time.
2. The skill writes each answer into the [topic file](./topic-file.md) before
   the next question.
3. You describe a proposal. The skill checks it against the plan guardrails
   (see [Guardrail check](./guardrail-check.md)).
4. You answer "done". With two or more proposals, the skill asks
   [the cut question](#the-cut-question) first.
5. The final check passes. The status becomes `ready for plan`, and you
   choose: start `/sdlc:plan` now, start a new idea, or stop.

## How the dialogue works

- The skill asks one question at a time. It asks about function and effect:
  who uses it, what changes, and what fails. It does not ask about code,
  except the contract shapes of `Contracts`: URLs, payload fields, data
  fields, config keys and message fields.
- Before each question, the skill restates the facts that you need to answer.
- Each question has a "done" option and a "cancel" option.
- The skill shows a card of the topic when the dialogue starts and when it
  ends. The first card error of a run prints one warning line, a later one
  prints nothing, and the dialogue continues.
- After each answer, the skill sends each changed section to the tool, then
  asks the next question.
- The skill asks for the sections in this order:
  1. `Goal`
  2. `Problem and benefit`
  3. `Users and effect`
  4. `Risk if wrong`
  5. `Non-goals`

  Then it asks the open questions, then a missing `Flows` entry, then one
  contract answer for each proposal that has none, then the next proposal. It
  starts at the first section that has a gap.
- If an answer is vague, the skill asks one follow-up question.
- If a benefit has no measure or no baseline, the skill asks one follow-up
  question for both.
- If a question offers scope options and you pick some, the skill adds each
  option that you did not pick to `Non-goals`, as a bullet in this form:
  `Offered, not picked: <option>.` It does not record the "done" option or
  the "cancel" option.
- If you say that the change excludes nothing, the skill writes the line
  `None stated.` under `Non-goals`. The skill deletes that line when the
  section gets a bullet.

## The cut question

When you answer "done" and the file has two or more proposals that are not
dropped or moved, and no `Smallest cut:` line, the skill asks which proposals
form the smallest version that still gives value.

- Answer `all`, or a list of proposal numbers. "done" means `all`.
- The skill writes your answer as the `Smallest cut:` line under the
  `Decisions` table, for example `Smallest cut: #1, #3.`
- The cut question is not a scope question, so it adds no `Non-goals` bullet.
- If your answer is neither `all` nor the number of a proposal that is not
  dropped or moved, the skill names the valid numbers and asks again.
- With one such proposal, or with a `Smallest cut:` line already in the file,
  the skill does not ask the cut question.
- When you add a new proposal, the skill deletes a `Smallest cut:` line that
  lists numbers, because that cut question did not offer the new proposal,
  and it asks the cut question again. A `Smallest cut: all.` line stays.

The guardrail check can also change the line (see
[Effect on the Smallest cut line](./guardrail-check.md#effect-on-the-smallest-cut-line)).

## The contract question

After the `Flows` entry, the skill asks one contract question for the live
proposal with the lowest number that has no contract answer. A live proposal
is a `Decisions` row that is not dropped or moved. A contract answer is a
label line in `Contracts` that lists the number, or the number in the
`No contract:` line.

- The skill restates the proposal and its number. It asks which endpoints,
  data shapes, config keys or flags, and messages the proposal adds or
  changes, and the exact shape of each.
- The options are: give the shapes, `no contract`, "done" and "cancel".
- When you give the shapes, the skill writes one labelled block for each
  shape (see [Sections](./topic-file.md#sections)).
- When you answer `no contract`, the skill adds the number to the one line
  `No contract: #<id>, #<id>.`, in ascending order.
- A number is in a label line or in the `No contract:` line, never in both.
  When you change an answer, the skill removes the number from the other form.
- Each write sends the full `Contracts` body, so the skill keeps every other
  block and the `No contract:` line.
- The next guardrail check checks the proposal with its blocks.

The guardrail check also prunes `Contracts` (see
[Effect on the Contracts section](./guardrail-check.md#effect-on-the-contracts-section)).

## When a write fails

- When the tool refuses a write, the skill fixes the section and sends it
  again. Each write call has its own count: one answer, one write of the
  working notes, or one end-of-pass write of the guardrail check. On the third
  refusal for one call, the skill stops trying. The count starts at 0 again
  after a write that succeeds. The rules that the
  tool checks are the [Format rules](./topic-file.md#format-rules).
- After the topic file exists, the skill sets the status `paused` and ends
  when you cancel, when the tool refuses one write call three times, or when
  a tool call fails in the dialogue (Step 3 or Step 4) or in the
  `ready for plan` write. It then shows the end card with the status
  `paused`. Run `/sdlc:preplan <topic>` to continue.
- Some failures stop the skill without `paused`. The skill prints the error
  and stops when:
  - a tool call fails in Step 1, before the dialogue starts;
  - any tool call fails in Step 2, the status write and the write of the
    `idea:` note included;
  - the delete of the working notes fails in Step 5.

  After a Step 1 or Step 2 failure, the skill shows no card, and the status
  stays as the file holds it. When the `idea:` note write fails, the skill
  also says that the idea is not stored: give it again in your first answer
  of the next run. After the Step 5 delete failure, the skill shows the end
  card, and the status stays `in progress`. Run `/sdlc:preplan <topic>` again
  to continue.
- If the `paused` write itself fails, the skill prints the error and still
  shows the end card. The status stays as it was, and the card shows that
  status.

## Hand off to plan

When you answer "done", the skill needs at least one proposal that is not
dropped, either a flow diagram or the line `No flow change.` under
`Flows`, and a contract answer for each live proposal (see
[The contract question](#the-contract-question)). If one is missing, the
skill tells you what is missing and keeps asking. When `Contracts` lists a
number that is not a live proposal, the skill tells you in one line. Such a
number blocks nothing. When the check of the contract answers did not run,
for example because a code fence is still open, the skill repairs the file
and runs the check again before the handoff. If the file has two or more proposals that are not dropped or moved,
and no `Smallest cut:` line, the skill asks the cut question first (see
[The cut question](#the-cut-question)).

Then the guardrail check runs. If a section is still empty after the check,
the skill lists the empty sections and asks: fill them, or go to the handoff
with the empty sections. It asks on each final check that still finds an
empty section. A section is empty when it is absent or
holds only blank lines. Only the sections from `Goal` to `Decisions` in
[Sections](./topic-file.md#sections) count:
`Open questions` is never an empty section. An empty `Contracts` section never
reaches this question: each live proposal needs a contract answer first. A `Decisions` table with no row is empty too. The
skill says that `/sdlc:plan` can start with the empty sections, but each one is a
gap in its requirements. The "done" option means go to the handoff. The skill
does not record your answer in the file, so a later "done" with an empty
section asks again.

- **Fill them:** the skill goes back to the dialogue. The first gap is the
  first empty section. If a section heading is missing from the file, for
  example because you deleted it, the tool adds it again first.
- **Go to the handoff:** the skill continues as below.
- **Cancel:** the status becomes `paused` and the skill keeps the file.
- **Any other answer**, for example free text: the skill lists the empty
  sections again and asks again.

When the file is complete, or you chose to go to the handoff, the skill first
deletes the working notes. If this delete fails, the skill prints the error and
stops. The status stays `in progress`. The skill shows the end card with that
status and asks no handoff question. Run `/sdlc:preplan <topic>` again to reach this step.
When the delete succeeds, the status becomes `ready for plan`. If the `ready for plan` write fails, the skill
prints the error and tries to set `paused`. Then it ends and asks no handoff
question. Run `/sdlc:preplan <topic>` again after the fix. When the write
succeeds, the skill shows the end card and asks you to choose:

- **Start plan now:** the skill runs `/sdlc:plan` in the same session. The
  plan skill reads the topic file as its requirements file. If other topic
  files are `ready for plan`, the skill first asks which of them to add. It
  always includes this file. It offers up to 3 other ready files to add, the
  newest first. It looks
  only at the 100 topic files with the latest change, and it names the
  number of other ready files that do not fit in the list. If you pick no
  file, the plan starts with this topic file only. If the tool cannot list
  the ready files, the skill says so, and the plan starts with this topic
  file only. When the plan is done, its Step 7 sets each topic file that it
  read to `planned` and writes the plan file path on the Plan line.
- **Start a new idea:** the skill asks the name of the next topic, then runs
  `/sdlc:preplan <topic>` in the same session. This file stays `ready for plan`,
  unless the topic name matches this file; the new run then sets it to
  `in progress`. When the name is a different topic, the skill prints the
  [next-step message](#next-step-message) before the new run. If you cancel
  at the topic question, the skill prints the message and ends, and this file
  stays `ready for plan`.
- **Stop:** the skill prints the [next-step message](#next-step-message) and
  ends. The status stays `ready for plan`.
- **Check against OpenSpec:** offered only when `openspec/config.yaml`
  exists. The skill runs `/sdlc:verify-requirements --topic <topic>` and
  prints its report. The check changes no file. Then the skill asks you to
  choose again. If the check stops with an error, the skill prints the
  error and asks again. The status stays `ready for plan`.
- **Any other answer**, for example free text: the skill restates the
  options of the question (3, or 4 with `Check against OpenSpec`) and asks
  again.

The handoff has no option that goes back to the questions. To change the
topic file after a finding of the check, choose **Start a new idea** and
give the same topic name, or stop and run `/sdlc:preplan <topic>`. The new
run sets the status to `in progress` and asks its questions again.

If the plan skill stops with an error, the skill prints the error. The
topic file stays `ready for plan` when the error comes before the plan skill
marks the file in its Step 7. An error at the plan skill's `done` call or
after it leaves the file `planned`. Run `/sdlc:plan` with the same topic-file
paths to try again.

### Next-step message

The skill prints this message in three cases: you choose **Stop**, you choose
**Start a new idea** with a different topic, or you cancel the question for the
new topic. The path after `--plan` is a placeholder, because the plan file does
not exist yet.

```text
Topic file ready: <path>
This is not an implementation plan. It does not lock all technical decisions.
Next: /sdlc:plan "<path>"
Then: /sdlc:ship --plan <plan file that plan writes>
Do not give this topic file to /sdlc:ship or /sdlc:execute. Both stop.
```

It does not print the message when you start plan, or when you cancel before
the topic file is ready.
