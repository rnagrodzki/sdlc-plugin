---
name: skill-flow-soundness
description: Walks a SKILL.md's narrated step flow end-to-end to catch missing steps, unreachable branches, contradictory gates, orphaned flags, and unreachable exit states.
triggers:
  - "plugins/sdlc/skills/**/SKILL.md"
severity: high
---

## What to check

- **Step reachability.** Every step must be reachable under some valid
  input. A branch gated on a condition that can never hold — or that
  contradicts an earlier gate in the same flow — is dead.
- **Exit-state completeness.** Every terminal state the skill describes
  (success, cancel, error, stall, interrupt) must have an explicit next
  instruction. When the skill has a routes table, each terminal state needs
  its own row. A state the flow can enter but never says how to leave is
  incomplete. A recovery step in a refusal or error row must change the failing condition for every input state that reaches that row. Read the tool or flag that the step names, and list the states that reach the row (for example a new file and an existing file). A step that works for only some of these states leaves the others stuck, and it is a finding. When an error or refusal row ends the run, also read the Suggestion and Next text of the tool that returned the error. The row must follow the recovery that text names, or the prose must state why the run ends instead. A row that ends the run while the tool tells the caller to retry, or the reverse, is a finding. The next instruction of a stop, cancel or error exit that ends the run says what the user does next (for example fix an input and run the skill again), or states that nothing is left to do. This holds for a stop in the first step, before any file or state is written, and for each cause that a step lists. Read each listed cause, not only the causes that have a row. A cause that names the reason and no next action for the user is a finding.
- **Gate consistency.** A condition gating one step must not be
  contradicted by another step in the same file assuming the opposite
  (e.g. one step skips work "if `--force` was NOT passed" while a later
  step assumes `--force` is always set by that point). The same holds
  for an absolute statement (never, only, always, does not) in a rules
  list, a description or a table: no step may do what it forbids or skip
  what it requires, for example a rule that says the skill never adds a
  section heading while a step adds one. A step that breaks such a
  statement is a finding.
- **Condition wording.** A condition that gates a check, a step or a route
  (a phrase such as 'when the plan is missing', 'if the file is not ready',
  'when nothing changed') names the field, value or state that it tests, in
  words that have one reading. For each such phrase, list the readings it
  allows (an absent file, an empty file, an unreadable file; a flag not
  passed, a flag set to false) and the route each reading takes. A phrase
  that allows two readings with different routes is a finding. The text
  states the test and the route for each reading, or names the one reading
  that holds. This extends the Gate consistency bullet, which compares
  conditions across steps and not the wording of one condition.
- **Arguments-table / Workflow parity.** Every flag documented in the
  Arguments table must be referenced by name somewhere in Workflow, and
  every flag referenced in Workflow must appear in the Arguments table.
  An orphan in either direction is a flow defect — a flag nobody reads, or
  a behavior nobody can invoke. The same parity applies to a value, note,
  marker or status that a step defines or records (for example a kind of
  kept note or a column value): some later step or tool must read it, and
  each value a step reads must be recorded by some step. A recorded value
  that nothing reads is a finding. The same parity applies to each field
  that a tool returns and that the skill documents: some step must read
  it, or the skill must state that it is informational only. A documented
  field that no step reads is a finding.
- **Used items leave the selection.** When a skill lists or picks stored items by a status or marker (for example topic files that are ready for the next skill) and a later step or skill uses an item, read what clears or changes that status. Some step must move a used item out of the selection, or the prose must say that it stays and state what a cap or a sort order of the list then does to a new item. A status that selects items and that no step clears is a finding. A capped list that puts used items ahead of new ones can hide new work, and it is a finding. This extends the status parity rule in Arguments-table / Workflow parity, which checks that a status is recorded and read, not that it ends.
- **Numbered-step drift.** After steps are renumbered or reordered, every
  cross-reference to a step number — in the same file, or in a companion
  sub-flow it dispatches — must be updated to match.
- **Step insertion impact on branch routing.** When a new step (e.g. Step
  2b) is inserted into an existing flow, verify that every conditional
  branch and routing that previously connected step N to step N+1 is still
  accurate — the inserted step may now lie in the middle. Also verify that
  bypass notes and direct-entry options that list skippable steps remain
  accurate: is the newly inserted step bypassable, or has it changed the
  mandatory-vs-optional structure of any path?
- **Approval-gate reachability.** An `AskUserQuestion` step must be
  reachable on every path that needs it. Verify no earlier branch can
  silently skip past a mandatory approval gate.
- **Per-step rule wiring.** When a skill's prose defines a general rule
  that applies to multiple steps (e.g. "each checkpoint step calls
  `plan_mark`", "every lane/lens/reviewer that records evidence has a
  fallback when `evidence_record` fails"), grep each named step body to
  verify the inline call or fallback is actually present. A blanket
  paragraph stating the rule does not satisfy a contract that names
  per-step behavior; every named step must carry its own inline
  instruction.
- **AskUserQuestion option quality.** Options offered to the user must be
  mutually exclusive, phrased without a leading/loaded framing, and (per
  this project's own tool convention) carry a real, statable default —
  not a set where only one option is actually workable. Each option must
  lead to a different next action or a different recorded value. Two
  options with the same outcome are one option written twice, and they
  are a finding. Merge them or state what differs.
- **Resource cleanup.** When a skill's flow dispatches background workers,
  sub-agents, or async tasks (e.g. Agent tool calls), verify that every
  possible exit path (success, stall, error, timeout, interrupt, cancel)
  includes an explicit
  cleanup step: a TaskStop call, an agent termination, or a documented
  reason why cleanup is not needed (e.g. workers terminate themselves).
  No worker should be left running after the skill completes or is
  interrupted. Specifically, for stall handlers (Step 3) and cleanup
  phases (Step 9), grep for TaskStop calls or equivalent termination logic
  on each dispatched Agent task. Abandoned workers are a resource leak and
  token waste.
- **Exit-path state record.** Each exit path that ends a dispatched worker
  must also record that worker's outcome in the run state (for example a
  `ledger_skip` reason). A path that stops the worker but writes no outcome
  is a finding.
- **Routing-bullet exclusivity.** When one step lists several routing bullets, or one outcome or routes table lists several rows, keyed on the same input (a round number, a verdict, a gate result, a tool result), exactly one bullet or row must match any given input state. Walk the boundary states, such as the last round, a CRITICAL gate result, or a single-item batch, against every bullet and row. A state that matches two bullets or rows with different outcomes is a finding, even when each reads correctly on its own. A state that matches none is a dead end, and it is a finding. Error rules are routing bullets too. A rule for a class of tool errors (for example any tool error stops the run) and a rule for one tool or one error (for example a card error warns and the run goes on) can match the same error. Each rule either excludes the other or the text names the rule that wins. Two error rules with different outcomes for one error and no stated winner are a finding. So is a stop line worded for all tool errors that is meant to leave out a named tool and does not say so.
- **Shared-record field parity.** When two or more routes write the same
  persisted record (a round record, a history row, a state snapshot),
  every route must derive each field from the same named source, or the
  prose must state which route wins on conflict. A route that hard-codes
  a field (for example zero counts) while another route can still add
  data to that field makes the record disagree with itself, and is a
  finding. The same applies to one call described in two places with
  different arguments. The same holds when one route writes a field twice,
  or when a second pass of the same route writes a field that already holds
  a value (for example a note in a table cell): the prose must state whether
  the second write replaces the value, appends to it or is refused. A second
  write with no stated outcome that leaves two values in one field is a
  finding.
- **One key, one source.** A counter, flag or note in a checkpoint or run
  record that serves two or more gates, lanes or items must hold one value
  for each of them. A single field keyed by a step name that two gates share
  cannot tell their counts apart, and a retry limit that reads it then fires
  for the wrong gate. Name the key that each gate reads and the step that
  writes it. A shared key with no way to tell the sources apart is a
  finding. A checkpoint or run-record field that a step reads or writes
  (for example a retry count such as `gate-tries`) states, where it is first
  used, where it is stored (the tool call and the field, or the file) and
  its format with one literal sample. A field with no stated storage place
  or no format sample is a finding.
- **Route and writer list completeness.** A paragraph, rule, table row or
  list in a SKILL.md that names the writers of a stored value (for example
  the routes that write a `stopped` marker), the routes that reach a stop or
  exit, the steps that a flag changes (for example an Arguments row for
  `--auto`), or the errors a resume flow can return must name every one.
  Grep SKILL.md for each route that writes the value, reaches the stop,
  reads the flag or makes the call, and compare the grep with the text. A
  text that names one member of several and does not say that it names only
  some is a finding, also when each named member is right. This extends
  Shared-record field parity, which checks the fields that routes write, and
  Re-entry and error-route coverage, which checks that each route exists, to
  the prose that lists them.
- **Stopped-worker output.** Output from a stopped, abandoned, or
  never-reported worker must not feed a consolidation or merge step
  unless that step labels it partial.
- **Stop-failure fallback.** When TaskStop or an equivalent call fails,
  the flow must name a fallback and list the worker as not stopped. A
  worker that cannot be stopped still counts toward any wave or
  concurrency cap. A cleanup step that follows an earlier failed stop must
  retry that stop before it lists the worker as not stopped.
- **Running-worker selection.** A stop or cleanup rule that acts only on
  the workers that still run (for example a conclude or stop rule that ends
  the explorers still in flight) must name the record that tells which ones
  run: a dispatch list with task IDs, a status or ledger field, or a poll
  result. It must also say what the rule does with a worker that has no
  record. A rule that says 'stop the workers that still run' and names no
  source for that set is a finding. This extends Resource cleanup and
  Stop-failure fallback, which check that each worker ends, not how the rule
  picks the set.
- **Dispatch without task ID.** An Agent dispatch that returns no task ID
  is a worker that cleanup cannot end. The flow must list it as missing
  or unterminated.
- **Single return target.** Each loop or sub-flow names exactly one
  return step. Two return targets for one loop is a finding.
- **Output slots.** Each disclosed worker state (missing, unterminated,
  still running after a failed stop) has a literal slot in the output
  template.
- **Opt-in step routing.** When a config key or flag enables a step, every
  route into it from an earlier step (a go to, a next, or a skip) must
  reach it while the enabling condition holds. A route that jumps past an
  enabled step is a finding. A route that skips the step only when the
  enabling condition is off is a designed shortcut, not a finding.
- **Overview order and content.** The Steps overview and any numbered step
  list, including a header flow summary, must present steps in run order.
  Each entry must match the body step it names: same step number, same
  name, same action and tool call. An entry that describes a step the body
  no longer does, or keeps a number the body renumbered, is a finding. An
  overview that lists steps out of run order misstates the flow, so it is
  a finding.
- **Restatement parity.** This extends Overview order and content. A restatement of a step in the Steps overview, a write table, a routes table or a header summary gives the same condition and the same scope as the step body. Walk each row or cell against the step that it restates. A row that says an action always runs while the step runs it only under a condition is a finding. A row that says one question for all items while the step asks once for each item, or the reverse, is a finding. A step text and a table that disagree on when a call runs are a finding, also when each place reads correctly alone.
- **Count and flag sources.** A route that counts findings (found, open,
  blocking) must count every source, including findings recorded without an
  id. A route must not advance on a flag that the fixer set on its own work
  (for example `fixed: true`) unless an independent re-check runs first. A
  count named for a good outcome (pass, ok, clean) must count only items
  that reached that outcome. A definition such as 'all other rows' takes in
  items that no check ran on, for example when the source of the check was
  unavailable. Such items need their own bucket or stay out of the count. A
  pass count that includes unchecked items is a finding. The same holds
  in the other direction: a set or count that routes the flow (for
  example the sections still empty) must leave out any item that the
  flow marks optional, or the route fires on a state that needs no
  action. Check each such definition against the tool field it names. Each
  member of a set that routes the flow to a question (for example each
  section still empty) has a defined question or a named source that fills
  it. A member with no defined question or source is a finding.
- **Overlapping fields and exclusive forms.** When a skill reads two or more tool result fields or stored lists that can hold the same item (for example a list of empty sections and a list of sections with a missing contract), the text states whether the lists overlap and which one a step acts on, so that one item gets one question and one write. When a stored item has two forms that exclude each other (for example an id kept as a checked id or as a pending line), each step that writes one form says to remove the item from the other form, and says what a read does when both forms are present. A step that writes the second form and leaves the first in place is a finding. So is an overlap that the text leaves open and that makes a step act twice on one item. This extends Count and flag sources, which checks that a routing set leaves out items that need no action, to sets that overlap.
- **Delegated next routes.** A step that defers to a tool result's `next`
  string is a route. List each `next` value the tool can return, and confirm
  that each one reaches every enabled opt-in step. An offer that hands off
  to another skill or tool must restate that target's own precondition, and
  the flow must skip the offer when the precondition fails.
- **Unattended answers.** An AskUserQuestion that `--auto` or a run without
  a user can reach must state the answer the flow uses without a user. This
  extends the option-quality default rule above. A question that a change adds,
  or splits out of an existing question (for example a question for a new
  section kind), is walked the same way: the step that asks it states the
  `--auto` outcome (the default answer, a skip or a stop), and each place that
  lists `--auto` behavior (the Arguments row for `--auto`, a flag table, the
  overview, the hand-off text) names that outcome or says that it names only
  some. A new question with no stated unattended outcome is a finding, also
  when the older questions of the same step state theirs.
- **Resume and checkpoint inference.** Walk each interruption point of the flow, including a crash between a dispatch and the write of its checkpoint. A resume rule that reads a missing record as 'not started' is a finding unless the record is written before the dispatch. Workers found running on resume must be stopped or adopted. A foreground Agent call that timed out counts as a started worker that may still run. Each value that a later step reads after context compaction (for example a 'material change detected' flag) must be saved in a checkpoint. A value kept only in the conversation is lost.
- **Repeat-safe commands and staged paths.** A step that runs a command that changes the git index, the working tree or a stored file (git add, git mv, git rm, git commit, a move, a delete) is walked as a step that a resume or a retry runs a second time. List the commands in order and the state that each leaves. For each command, read what it does when its work is already done: a path that already moved, a path that no longer exists, nothing staged, nothing to commit. The step states the check that skips the command in that state, or states that the command is safe to repeat. A command that fails on a repeat (for example `git add` of a path that no longer exists exits with 128) and has no stated route is a finding. A step that stages names each path or pathspec it stages. A pathspec is quoted, and a glob is expanded to a list or shown with the shell that expands it. A folder staged whole, or a glob that matches more than the step wrote, is a finding. A commit step that stages by path states the clean-tree check that runs before it, so that a change the step did not make is not committed. This extends Resume and checkpoint inference, which checks records and workers, to the commands that a resume runs again.
- **Multi-call write atomicity.** When one step changes one stored record, or a set of linked records, with two or more tool calls (for example a rework that clears a section and then writes another, or one write for each answer), list the calls in order. State the record after each call, and after a failure or an interruption between two calls. When the tool accepts all the changes in one call, a step that uses two calls is a finding. When two calls stay, the step must name how the next entry detects a half-changed record and what it does: finish the change, undo it or ask the user. A step that leaves a half-changed record with no detection and no recovery is a finding. This extends Resume and checkpoint inference, which walks an interruption between a dispatch and its checkpoint, to writes that one step makes in sequence.
- **Route placement.** A route leaves a step only at the end of that step, or it names the point where the rest of the step goes. A route taken from the middle of a step that skips the rest of it is a finding (for example 'fixes done, go to Step 5' inside a fix loop). Each route row names exactly one target step. A row that names two targets is a finding. Walk zero results and an errored check as boundary states of every routes table and bullet list, together with the last round and a single-item batch. Walk the first step and the last step of the flow as boundary states too. A step that reads the key or the record of the previous step (for example a step key) states its value when no previous step exists, such as when the first step runs. A reference with no value for the first or last step is a finding.
- **Modifier placement and reach.** A rule that changes how a step behaves (a filter, an exclusion, a default, an override, or a flag that hides entries from a menu) is stated at or before the first step it changes, or that step names the rule and points to it. A rule that sits after the step it modifies lets a reader run that step unchanged, and it is a finding. Walk each step, prompt text and menu that the rule affects, and confirm that each one applies or restates it, also in the branch where the rule's flag is set. When the rule removes entries from a list, menu or set, the text states the route for an empty result and for an empty input list. A filter with no stated empty-result route is a finding. This extends Route placement, which checks where a route leaves a step, to where a rule enters the flow.
- **Failure and warning signals.** A gate check, lane or retry that fails, errors or hits its retry limit must be reported as failed. Its gates are listed as unchecked, the final report has a slot for it, and the run records a failure, never a pass or `fixed: true`. A constant pass line that ignores a failed lane is a finding. Each field that a tool returns to report a problem (warnings, a partial-failure list, the result of a sibling check) must be read by a step and shown to the user or routed. A field that no step reads is a finding.
- **Single display of an outcome.** When two or more steps, or a step and the route that follows it, can show the user the same condition (a tool error, a drift report, a warning list, a stop cause), walk each route that reaches that condition. The prose names the one step that prints it. Each other step on that route says that it does not print it again, or prints a different item such as the next action. A route that makes the user see the same error or warning text twice is a finding. A route that skips every print, so that the condition shows nowhere, is a finding too. This extends Failure and warning signals, which checks that each problem field is shown or routed at least once, not at most once.
- **Retry discipline.** A retry is a recovery step, so the recovery-step rule in Exit-state completeness applies: it must change an input or wait on a condition that the failed call did not control. Retrying a call that fails the same way for the same input (for example a deterministic validator error) is a finding. The step must route that error class to a fix or a stop.
- **Re-entry and error-route coverage.** Walk each flow that makes the same tool call (first entry, resume, restart, retry, each variant) as its own entry point. Each error or refusal that the call can return, including one that the change adds (for example a stored run that lacks a marker), must have a route in every flow that makes the call, or the row must state why that flow cannot reach it. A route that exists in the create flow and is missing in the resume flow is a finding. A recovery row that sends the flow back to the step that raised the error, directly or around a cycle of steps, must change the input that raised it or name a retry limit and an exit. A route that can repeat the same call with the same input without end is a finding. This extends Retry discipline to cycles. A restart or re-prepare route is an exit path for Resource cleanup. It must end or adopt each worker started before it, even when the restart replaces the run state. A line, marker or value that a step tells the model to print, read or pass (for example a 'Resume with:' line) must be defined where it is first used: the text names the step or tool that writes it and gives its format. A name that is used and never defined is a finding.
- **Mid-run change of stored data.** When a step deletes, prunes, adds or rewrites data that a later step reads or routes on (a section heading, a marker line such as a cut line, a table row), walk each later step that depends on that data. Each one must say what it does when the data is missing, because an earlier step or the user may have removed it during the run. A value derived from the data (an answer the user gave, a line the skill wrote, a count) must be recomputed or asked again by a named step when a later step changes the data. Check a final pass and a re-run of the step as boundary states. A flow that can reach a state with the data missing or the value stale, and has no step that restores or re-derives it, is a finding.
- **Answer-option boundary states.** Walk each answer option that an `AskUserQuestion` or an approval prompt offers as its own route, including an option that skips every item, declines, stops or selects none. Each option has a next step. An option that skips every item leaves the loop with no item, so the clean-exit condition of each later step (for example a test for 'no finding was skipped') and the final summary must still be reachable from that state. Each term or record that the other routes write for the same outcome (a ledger status, a summary label) is written by this route too, or the prose says it is not. Where an earlier rule already approved work (a pre-approved class, an automatic fix), the prose states what a skip, decline or stop answer does to that work, and the option label matches that effect; an option worded as stopping all work while a pre-approved path still runs is a finding. A rule that says nothing changes before approval lists every step that changes something without an answer; a step that does so and is missing from the list is a finding. A route with no next step, a record that only some routes write, or an exit that the post-skip state cannot reach is a finding.
- **Rule scope and order within a step.** One sentence or bullet of a step holds one rule with one condition. A sentence that joins two rules with different conditions (for example an unattended-run rule and a record-before-skip rule) is a finding: split it so that a reader can tell which rule applies to which case. When a step holds a skip decision, a tool call and a record write, the prose states their order: whether the call runs before or after the skip decision, and whether the record is written when the skip fires. A skip condition that reads a result of the call must come after that call. An order that the prose leaves open, so that two readers run the steps in a different order, is a finding.
- **Resume source of stored lists.** A resume or restart step that continues work driven by a stored list or record (for example the instruction list of each pipeline step, or the lists of later steps after a fail or a stop) must say how it finds each list: the tool call and the field, or the file. Each list or record that resume reads is named where resume first uses it. The prose also states what resume does with a list that an earlier exit already closed or swept: reopen it, or say that it stays closed. A resume that leaves the source of a list implicit, or leaves the fate of a swept list unstated, is a finding. Read the tool output or the stored file that the step names, and confirm that it keeps each value the resume or re-entry rule reuses (a topic, a title, a number, a worker id) in a field. A rule that reuses a value that no stored record holds, or that the named field does not carry, cannot run as written, and it is a finding. This extends Resume and checkpoint inference, which checks missing dispatch records, to the lists that resume reads.
- **Field source per item kind.** When a step reads a field (severity, file, line, status) from a list of items that come from more than one source (for example a review thread, a review overview, a list of missed findings), the skill names, for each source, the step or tool that supplies the field and its format. It also states what the step does for an item whose source gives none. A field read from mixed items that has a named source for only some kinds is a finding, also when a fallback names only some of the steps that use the field. This extends One key, one source and Count and flag sources, which check run-record fields and counts, to the fields of items from several sources.
- **Call order and shared filters.** When a step makes two or more tool calls whose results feed each other or one decision (for example a verify call before a fix call), the step states their order and what it does when each call fails, returns a warning or returns nothing. A step that leaves the order or the fallback to the model is a finding. A skip set or filter that two steps both apply (for example the skip rules of a read step and of a later step) lists the same members in both steps, or the text states each difference. A step output shape that a later step reads is updated when the producing step changes.
- **Reader of an added prompt line.** When a step adds a line, a note or an instruction to the prompt that it sends to a dispatched agent or skill (for example a closer-look note appended to the dispatch prompt of a review step), name the step or section of the receiver that reads and acts on it. Open the receiver (its SKILL.md or its agent file) and look for that reader. A line that no step of the receiver reads, or that the receiver has no text to act on, is a finding: it is dead text that implies a behavior that does not exist. The same holds for a line that asks the worker to report a value: a step of the sender must read that report back. Check each dispatch of the same receiver, including a resume or retry dispatch. This extends Arguments-table / Workflow parity, which checks recorded values and tool fields, to the text that one skill passes to another in a dispatch prompt.
- **Hand-off to an outside actor.** When a step points the user to another
  skill, tool or page, or waits for an actor outside the skill to write a
  stored value (the user, a form on a dashboard page), walk the path in two
  parts. (1) A pointer, hint or offer carries the precondition of its target
  (for example the target is running, or the file does not exist yet) and is
  skipped when the precondition fails, as an offer is in Delegated next
  routes. (2) A later step that routes on the value that the outside actor
  writes reads that value back with a named tool call first. The prose names
  the route for a value that is still missing or unchanged (for example the
  form was closed unsaved): ask again, stop, or continue with a stated
  default. A path that assumes the write happened is a finding. This extends
  Delegated next routes, which checks the precondition of an offer, and
  Mid-run change of stored data, which checks data that an earlier step or
  the user removed, to a write that the skill waits for.
- **Run-level output coverage.** A step that adds a run-level output (a card, a banner, a status line, an end summary that the skill prints or attaches once for the whole run) must be walked against every exit (success, cancel, error, stall, interrupt, stop in the first step) and every entry mode (fresh run, --resume, retry, dry run). At each pair the output is shown, or the text says it is skipped and why, and a skipped output prints one line that says so. A routes table, exit-path table, Arguments row or output-shape list that names the output must name it for every exit and mode, or say that it names only some. An output attached to only some exits, a mode that skips it in silence, or an exit table that leaves it out is a finding. An output that opens a run (a start card) pairs with an end output: walk each exit that can follow the start output, including the error exit and a stop after the first step, and confirm that each one prints the end output or says why it does not. An output that a loop prints in each round (a round card) is walked against each outcome of a round, including an approved round, a round with no finding and a round that ends the loop. A route that reaches the next step without passing the step that prints it is a finding. Each exit that prints the end output carries each slot that the other exits carry, such as the ids of workers that cleanup could not stop. An error exit that leaves a slot out is a finding. This extends Output slots, which checks that the template has a slot for each disclosed worker state, to the exits that fill it. A line that an exit table requires for the output (for example a line that says the output is not shown) is stated by each route row or step that reaches that exit. A line that one place requires and the route that runs the exit omits is a finding. A repair, retry or fix route that reruns the step that prints the output states the order of the prints (before the repair, after it, or both) and which print the end output shows. An order left open is a finding. This extends Restatement parity, which checks that a table gives the same condition as the step body, to the lines that an exit table requires of the routes.
- **Companion-file rules.** A rule, a prohibition or a table in a file that the SKILL.md sends the model to (reference.md, state-format.md, config-format.md) is read as part of the flow. An absolute statement there (never, only, always, must not end the turn) is checked against every SKILL.md step and against every tool `next` text that the flow routes on. A step or a tool text that does what the statement forbids is a finding. A stored field that a step reads or writes, and that the companion file does not document, is a finding. This extends Gate consistency, which checks the statements of one file, to the files that the skill reads while it runs.
- **Re-call hint arguments.** A hint, note or step that tells the model to call a tool again (a re-read, a retry, a resume or a refresh) names each argument of the first call that selects the target: a run ID, a branch, a path, a thread. Grep the SKILL.md for the first call of that tool and compare its arguments with the hint. A hint that drops a selecting argument (for example a re-read of the resolved config that does not pass the branch) can reach a record of another branch, session or worktree, and it is a finding. When the hint leaves an argument out on purpose, the text states why the default is right. This extends Shared-record field parity, which checks one call described in two places for persisted writes, to a re-call hint.
- **Label and its text.** A label that introduces text for the model to print, ask or send (`Print:`, `Ask:`, a dispatch prompt line) is followed at once by that text. An instruction, a condition or a note between the label and its text (for example a line about an end card between `Print:` and the card text) is a finding: the model can print the note, or take the label for the instruction. Put the instruction before the label, or after the text. This extends Rule scope and order within a step, which checks one rule for each sentence and the order of a skip, a call and a record write, not the place of the text that a label introduces.
- **One order for one sequence.** When a step, a table, an overview or a rules list states the order of actions at one point of the flow (for example the completion order: write the state, print the end card, hand off), each place that states it gives the same order, and no step does an action that another place says comes later. Walk each place that names two or more of the actions and compare the order. Two places with different orders, or a step that runs the actions in another order than the rules list, is a finding, also when each place reads correctly alone. This extends Gate consistency, which checks conditions and absolute statements, to the order of actions.
- **Exception beside the rule.** A rule worded as a limit or as an absolute (at most once, only once, never, does not) that has an exception (a resume, a retry, a mode, another step) names the exception in the same sentence, bullet or table row, or points to the step that holds it. An exception stated only in a distant step or section leaves a reader of the rule with a false absolute, and it is a finding, also when the exception is right. Walk each exception back to the rule that it changes and confirm that the rule names it. This extends Gate consistency, which checks that no step breaks an absolute statement, to an exception that the rule itself does not name.
- **Precedence referent.** A sentence that ranks one rule over others ('wins over', 'takes precedence over', 'overrides', 'beats') names each rule that it ranks, and each named rule exists in the same file or in a file that the step points to. A claim such as 'X wins over the last-step and retry rules' has no referent when no step, row or bullet carries a rule that a reader can call a last-step rule or a retry rule: a reader cannot tell what loses, and the claim reads as a rule that does not exist. Grep the SKILL.md for each ranked rule. A ranked rule with no match is a finding. So is a ranking that names only some of the rules that can conflict with the ranked one, without saying that it names only some, and a ranking that two places state in opposite directions. This extends Gate consistency and Shared-record field parity, which check absolute statements and which route wins on a conflict, to the rules that a precedence sentence names.
- **Dispatch reply handling.** For each step that dispatches an agent or a skill and reads its reply (a commit agent, a review dispatch, a step worker), list the states of the reply: success, failure, blocked, no reply and success with warnings. Each state has a route: a step that handles it, or a stated stop. A dispatch with no route for its failure state is a finding. Then list each value that the reply can carry beyond its status (a warning, a lesson line, a follow-up list, a note). Each one has a step of the sender that reads it and then shows it to the user, records it or routes on it. Check each dispatch of the same receiver, including a resume or retry dispatch, and open the receiver to see what it returns. A reply value that no step reads, or that a later step overwrites before it is shown, is lost, and it is a finding. This extends Reader of an added prompt line, which checks the text that the sender passes in, and Failure and warning signals, which checks the problem fields of a tool result, to the reply of a dispatched agent. A reply value that is a disclosure (a failed worker, a worker that was not stopped, a gap, a partial result) reaches every place where the skill records or shows the outcome of the run (an evidence record, a plan section such as open risks, the end summary). List those places. Each one carries the value, or the text says why it leaves the value out. A disclosure that reaches only some of those places is a finding, also when each place that carries it is right.
- **Printed warning content.** A warning or notice that a step tells the model to print names the item it concerns (an id, a key or a path), the cause and the effect on the run. A warning that says an item was skipped, deferred or dropped and leaves out the id or key that the user needs to find the item is a finding. Walk each route that prints the warning, including the below-threshold and the fallback routes. Walk each cause that reaches one printed line too. When a failed read and a missing record, or any two causes that need a different action from the user, reach the same line, the line names the cause or each cause has its own line. One line that reads the same for a failed read and for a missing record is a finding. A step that relays the error of a tool call prints the Msg and the Suggestion, or says which part it leaves out and why. A relay that shows only the first line and drops the recovery text is a finding. This extends Failure and warning signals, which checks that a problem is shown, to what the shown text says.
- **Stored value re-sent.** When a step reads a value that an earlier run, a config file or a dashboard form stored (a release mode, a pre-release flag, a tag prefix) and passes it back to a tool, writes it into a file, or shows it as a default answer, the step names the check that the value is still valid for the receiver now. The check is either the refusal of the receiving tool with a stated route for that refusal, or a check in the step itself. A stored value can be stale, edited by hand, or written by an older version of the skill. A step that re-sends such a value with no check and no route for a refusal is a finding. This extends Resume source of stored lists, which checks where a stored list is found, to whether the value found is still accepted.
- **Failed write keeps user text.** When a step stores text that the user typed or chose (a note, an idea, an answer, a reply) with a tool call or a file write, list each failure exit of that write, and each exit that follows an earlier write of the same step that worked. Each exit states what happens to the text: it is printed in a fence so the user can resend it, it is held in a place that a named later step reads, or the exit says in one line that the text is dropped. When two writes are involved, the exit names which text was stored and which was not. An exit that stops or goes on and loses the text with no signal is a finding. Example: an `idea:` note that is lost when its write fails while the run goes on. This extends Multi-call write atomicity, which checks the state of a record after a failed call, to the text that the user supplied.

## What NOT to flag

- An optional step intentionally skipped by a documented flag — that is a
  designed shortcut, not a dead branch.
- Prose style or wording choices that don't change the actual step
  sequence — that is `skill-prose-accuracy`'s job, not this dimension's.

## Cross-references

- `skill-prose-accuracy.md` — verifies individual factual claims against
  source; this dimension verifies the shape of the flow itself
  (reachability, completeness, gate consistency), a different failure
  mode from "is this sentence true."
- `skill-cross-reference-consistency.md` — verifies claims across
  multiple skill files; this dimension is single-file, flow-shape-only.
- Guardrail: `skill-flow-soundness` (plan and execute) enforces this same
  check at plan time and again independently before a task is marked
  done.
