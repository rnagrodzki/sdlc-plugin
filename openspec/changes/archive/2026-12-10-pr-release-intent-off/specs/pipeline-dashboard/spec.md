# Spec Delta

## ADDED Requirements

### Requirement: Release intent card of the Setup tab
The Setup tab SHALL show the form section `pr-release` as its own card with one choice field `releaseIntent`: `ask` (default) or `off`. A save of the field SHALL write `[pr] releaseIntent` in `.sdlc-v2/config.toml` and keep every other `[pr]` key, the `[pr.labels]` table and the comment lines. A reset SHALL remove the key.

#### Scenario: Set off
- **WHEN** `[pr]` holds `titlePattern = "^(feat|fix): .+"` and `[pr.labels]` holds `mode = "off"`
- **AND** a `POST /api/setup-save` holds the change `{"section":"pr-release","field":"releaseIntent","op":"set","value":"off"}`
- **THEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **AND** `[pr.labels]` and every comment line stay

#### Scenario: Reset
- **WHEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **AND** a save holds `{"section":"pr-release","field":"releaseIntent","op":"reset"}`
- **THEN** `[pr]` holds `titlePattern` only
- **AND** the state route reports `ask`, the default

#### Scenario: Reset with no key
- **WHEN** `[pr]` holds `titlePattern` and no `releaseIntent`
- **AND** a save resets `pr-release` `releaseIntent`
- **THEN** the file does not change
- **AND** the state route reports `ask`, the default

#### Scenario: Set with no pr table
- **WHEN** the config has no `[pr]` table
- **AND** a save sets `pr-release` `releaseIntent` to `off`
- **THEN** the config has a `[pr]` table with only `releaseIntent = "off"`
- **AND** the state route reports `off`

#### Scenario: Refused value
- **WHEN** a save sets `pr-release` `releaseIntent` to `huge`
- **THEN** the answer is `400 SETUP_INVALID` with one `fields` entry for section `pr-release`, field `releaseIntent` and path `pr.releaseIntent`
- **AND** no file changes

### Requirement: pr card count skips release intent
The read-only card of the delegated `pr` section SHALL count the keys of `[pr]` other than `labels` and `releaseIntent`. The `pr-release` card shows `releaseIntent`.

#### Scenario: Title pattern and release intent set
- **WHEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **THEN** the `pr` card counts 1 rule

## MODIFIED Requirements

### Requirement: Setup tab
The page SHALL have a Setup tab that shows one form for the config of one selected repo. The form SHALL be built from the field list of `GET /api/setup-fields`, with one card for each form section, 2 guardrail section cards, an index of the sections, a filter, the views All, Changed and Not set, the FILE chips, and a save bar. The tab SHALL have its own repo bar that selects exactly one repo. The tab count SHALL be the number of unsaved changes of the selected repo.

Form states of the selected repo:

```mermaid
stateDiagram-v2
  [*] --> loading: repo selected
  loading --> ready: state ready
  loading --> noConfig: state no-config
  loading --> legacy: state legacy-config
  loading --> error: failed answer
  ready --> loading: save answered
  noConfig --> loading: Create config answered 200
```

#### Scenario: Repo with a config
- **WHEN** the user opens the Setup tab and the selected repo has `.sdlc-v2/config.toml`
- **THEN** the tab shows 11 form section cards, the `plan-guardrails` and `execution-guardrails` cards, and 7 read-only cards for the other delegated sections
- **AND** the 11 form section cards hold 49 fields in all
- **AND** the `pr-release` card shows the choices `ask` and `off` for `releaseIntent`

#### Scenario: Effect of each option
- **WHEN** a field has a list of options
- **THEN** the field shows one row for each option with its effect on the plugin

#### Scenario: Hidden step fields
- **WHEN** a pipeline step is off in the `ship.steps` field of the form
- **THEN** the fields of that step are hidden
- **AND** the section shows how many fields are hidden and for which steps

#### Scenario: Save to switch
- **WHEN** a local section has the Save to switch on `All my projects` and the user changes one field
- **THEN** the save writes only that field to the user file

#### Scenario: Review before a save
- **WHEN** the user selects `Review and save`
- **THEN** a dialog lists each change as the old value and the new value, grouped by file
- **AND** the dialog lists each guardrail change as NEW, CHANGED or REMOVED

#### Scenario: Saved note
- **WHEN** the server answers a save of 2 changes with `ok` true
- **THEN** the save bar note reads `Saved 2 changes.`
- **AND** the form loads the state of the repo again

#### Scenario: Refused value
- **WHEN** the server answers `400 SETUP_INVALID` with one field
- **THEN** the field shows the message of the server
- **AND** the save bar note reads `Not saved. The config check refused 1 field. No file changed.`

#### Scenario: Body too large
- **WHEN** the server answers a save with `413 BODY_TOO_LARGE`
- **THEN** the save bar note reads `Not saved. The save is larger than the server accepts. Save fewer fields or guardrails at one time.`

#### Scenario: Pipeline runs
- **WHEN** a pipeline of the selected repo has the status `running`
- **THEN** the notice `PIPELINE RUNS` shows above the form and in the review dialog
- **AND** the save stays possible

#### Scenario: Repo with no config
- **WHEN** the selected repo has the state `no-config`
- **THEN** the tab shows the Create config button and the command `/sdlc:setup`

#### Scenario: Old JSON config
- **WHEN** the selected repo has the state `legacy-config`
- **THEN** the tab shows the command `/sdlc:setup --migrate` and no Create config button

### Requirement: Setup fields route
The server SHALL serve `GET /api/setup-fields` with no Origin check and no token. It SHALL answer 200 `{"sections":[...]}` with the 20 setup sections in the order of the field list. Each form field SHALL hold `details`, and each choice field SHALL hold `effects`, a list of `{option, text, before, after}`.

#### Scenario: Effects of a choice field
- **WHEN** a GET request reaches `/api/setup-fields`
- **THEN** the `bump` field of the `ship` section has one `effects` entry for each option


#### Scenario: Effects of the release intent field
- **WHEN** a GET request reaches `/api/setup-fields`
- **THEN** the `releaseIntent` field of the `pr-release` section has one `effects` entry for `ask` and one for `off`
