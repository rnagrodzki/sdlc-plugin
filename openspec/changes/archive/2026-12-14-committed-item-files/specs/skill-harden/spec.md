## MODIFIED Requirements

### Requirement: Learnings triage mode
With `--from-learnings`, the skill SHALL read every page of entries with `learnings_log({action: "read", limit: 200, offset})`, skip entries whose first line matches `## YYYY-MM-DD — harden:`, and run `prepare_orchestrator` (`skipConfigCheck: false`) plus the orchestrator once per remaining entry.

- The item id names an entry. Its repeats belong to it.
- The skill name comes from `## YYYY-MM-DD — <skill>: ...`, else `unknown`.
- A per-entry tool error or JSON parse failure marks that entry errored; the run continues.
- A `config-version:` error is not per-entry: the skill shows it and stops the triage, removes no learnings entry, and writes no learnings entry.
- Results are grouped: `user-code` first, then `ambiguous`, then `plugin-defect`.
- Messages: `No learnings to triage.` when no entry exists; `All learnings entries are harden-owned — nothing to triage.` when no candidate remains.

#### Scenario: Addressed entries are removed in one call
- **WHEN** two entries each had at least one applied proposal
- **THEN** the skill calls `learnings_log({action: "remove", ids: [<id 1>, <id 2>]})` once
- **AND** it makes no remove call for a single entry

#### Scenario: Stale config stops the triage
- **WHEN** `prepare_orchestrator` returns a `config-version:` error for the first candidate entry
- **THEN** the skill shows the error and dispatches no further entry
- **AND** it calls no `learnings_log` remove

#### Scenario: Plugin-defect entries are kept
- **WHEN** an entry was classified `plugin-defect`
- **THEN** it is not removed, even if `error-report` was invoked

#### Scenario: All pages before the first remove
- **WHEN** the log has more than one page
- **THEN** the skill reads every page before it removes an entry
- **AND** when the read of a later page fails, it prints the error, removes nothing and ends

### Requirement: Auto-mode action table and pending items
Under `--auto` the skill SHALL apply add, strengthen, consolidate, pre-flight repairs, and dead-reference repairs and removals whose tokens are all in `surfaces.deadReferences`. It SHALL store each other proposal in one deferred item for each rule section.

- The pending call is `ship_state` `deferred_add` with `detail.id` `harden-pending-<section>` (the key), source `harden-pending` and no `merge`. New text for an open key adds a repeat file.

#### Scenario: Merge waits for a person
- **WHEN** `--auto` is set and a proposal has action `merge` on `plan-guardrails`
- **THEN** the skill writes no rule for it
- **AND** it calls `deferred_add` with the key `harden-pending-plan`
- **AND** the 5d summary lists it under `Pending (needs a person`

#### Scenario: Unproven dead reference
- **WHEN** `--auto` is set and a `remove` proposal names a token that is not in `surfaces.deadReferences`
- **THEN** the skill stores the proposal as pending

#### Scenario: Pending write fails
- **WHEN** `deferred_add` returns an error
- **THEN** the 5d summary prints the items under `Pending (NOT stored — copy them by hand)`
- **AND** the run continues to the 5e record

### Requirement: Learnings and pending items as proposal input
A learnings pattern with `patternCount` 3 or more and no covering rule SHALL become a proposal with evidence `learning`. For failure text `Pending rule edits: <id>`, where `<id>` is an item id or a key, the orchestrator SHALL draft again each edit of each open deferred item that `<id>` names, repeats included. The skill SHALL close each handled item by its item id.

#### Scenario: Recurring learning
- **WHEN** the manifest has a learnings pattern with `patternCount` 3 and no rule covers it
- **THEN** one proposal has evidence `learning`

#### Scenario: Pending item run
- **WHEN** the failure text is `Pending rule edits: harden-pending-plan`
- **THEN** the proposals repeat the edits listed in that open deferred item

#### Scenario: Two items with one pending key
- **WHEN** two open items have the key `harden-pending-plan` and the user handles all their edits
- **THEN** the skill calls `deferred_resolve` one time for each item id
