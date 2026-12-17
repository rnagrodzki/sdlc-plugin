## ADDED Requirements

### Requirement: Release status of the version card
The `version` card SHALL show one status line for the release state of the form values, and one button that changes that state. The line SHALL change on each switch click, before a save.

The states of the card:

```mermaid
stateDiagram-v2
  [*] --> notset: no version value
  notset --> off: Turn releases off
  on --> off: Turn releases off
  off --> on: Turn releases on
  invalid --> off: Turn releases off
  invalid --> on: a release path set to yes
  on --> invalid: last path set to no, changelog on
```

#### Scenario: Text of each state
- **WHEN** the form values are in one state of this table
- **THEN** the card shows the status text and the button of the row

| State | Status text | Button |
|---|---|---|
| on | `Releases are on: <the switches that are on>.` | `Turn releases off` |
| off | `The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label.` | `Turn releases on` |
| notset | `No release setting is saved. /pr asks for a release level on each PR.` | `Turn releases off` |
| invalid | `This combination is not valid. Turn on the git tag or the version file, or turn releases off.` | `Turn releases off` |

#### Scenario: Turn releases off
- **WHEN** the user clicks `Turn releases off`
- **THEN** the form values of `tag.enabled`, `versionFile.enabled` and `changelog.enabled` are `false`
- **AND** no file changes before a save

#### Scenario: Turn releases on
- **WHEN** the user clicks `Turn releases on`
- **THEN** the form value of `tag.enabled` is `true`
- **AND** the form value of `versionFile.enabled` stays `false`

#### Scenario: Save with releases off
- **WHEN** the user saves the form with releases off
- **THEN** the review dialog shows `After this save, the repo makes no releases.`
- **AND** the page shows no `CONFIG PROBLEM` after the save

#### Scenario: Keyboard and screen reader
- **WHEN** the status changes
- **THEN** the status line has `role="status"`
- **AND** the button works from the keyboard

### Requirement: Release intent note with releases off
The `pr-release` card SHALL show a note with a link to the `version` card when the form values turn releases off and the intent is `ask` or not set.

| Intent in the form | Note |
|---|---|
| not set | `Releases are off in the version card, so this counts as "off".` |
| `ask` | `Releases are off in the version card. /pr still asks for a release level, but CI makes no release.` |

#### Scenario: Intent not set
- **WHEN** releases are off in the form and `releaseIntent` is not set
- **THEN** the card shows `Releases are off in the version card, so this counts as "off".`

#### Scenario: Releases on
- **WHEN** releases are on in the form
- **THEN** the card shows no note

### Requirement: Setup instruction lists
`GET /api/setup-state` SHALL return `instructions` with the 13 keys of the `[instructions]` section, the lists of each file, and one error text for each file that has an error.

- The `hash` changes when a text, a setting or the order changes.
- An error text has at most 500 characters, and each secret-shaped part of it is masked. When the text is cut, the fix at its end stays.

#### Scenario: Content of the answer
- **WHEN** the page reads the state of a repo with a config
- **THEN** `instructions` has the fields of this table

| Field | Content |
|---|---|
| `keys` | `{key, label, group, when}` for each key, with `group` `skill` or `ship-step` |
| `files` | `team`, `project` and `user`, each with a map from a key to `{hash, entries}`; an absent key has no entry |
| `entries` | `{text, normalQuestions, criticalQuestions, onQuestionNotAllowed}` in file order |
| `errors` | map from a file to its error text; a file with an error has no lists |

#### Scenario: Lists of two files
- **WHEN** `.sdlc-v2/config.toml` and the user file each hold a `pr` list
- **THEN** `files.team.pr` and `files.user.pr` each hold the list of that file

#### Scenario: Empty project list
- **WHEN** `.sdlc-v2/local.toml` holds `pr = []` under `[instructions]`
- **THEN** `files.project.pr.entries` is `[]`

#### Scenario: Bad entry in one file
- **WHEN** the user file holds a `pr` entry with a blank text
- **THEN** `errors.user` is `instructions.pr[1].text: the text is blank. set a non-blank string or a non-empty array of strings.`
- **AND** `files.user` is `{}`
- **AND** `files.team` still holds its lists

#### Scenario: No user config path
- **WHEN** the machine has no user config path
- **THEN** `errors.user` is `No user config path on this machine.`

### Requirement: Setup instruction save
A save SHALL accept at most 39 instruction changes `{file, key, op, hash, entries}`, with `file` `team`, `project` or `user` and `op` `set` or `remove`. The server SHALL check each change before any write with the same rules that a skill run uses. It SHALL replace only the named list and keep every other list, section and comment. A user-file save SHALL NOT remove the project list of the same key.

#### Scenario: Answer for each input
- **WHEN** a save holds one input of this table
- **THEN** the answer is the one of the row

| Input | Answer |
|---|---|
| unknown file, key or op; the same file and key two times; more than 39 changes | `400 BAD_REQUEST` |
| `set` with no `entries`, or `remove` with `entries` | `400 BAD_REQUEST` |
| `hash` differs from the list on disk | `400 SETUP_INVALID` with `The list changed on disk. Reload the page.` |
| a blank text, a text over 4000 characters, more than 50 entries | `400 SETUP_INVALID` with the text of the check |
| `set` with `[]` for `team` or `user` | `400 SETUP_INVALID` with `Only the project file can hold an empty list. To delete this list, use remove.` |
| `set` with `[]` for `project` | writes an empty list |

#### Scenario: Change one list
- **WHEN** `config.toml` holds `[[instructions.pr]]` and `[[instructions.ship]]`, and a save sets the team list of `pr`
- **THEN** the `pr` list holds the sent entries
- **AND** the `ship` tables stay byte for byte

#### Scenario: Hand edit after the page read
- **WHEN** a person changes the project list of `pr` on disk after the page read it, and the user saves that list
- **THEN** the answer is `400 SETUP_INVALID` with the field `project/pr`
- **AND** no file changes

#### Scenario: Hide the user list
- **WHEN** a save sets the project list of `pr` to `[]`
- **THEN** `.sdlc-v2/local.toml` holds `pr = []` under `[instructions]`
- **AND** a run in this repo does not use the user list of `pr`

#### Scenario: One file fails at the write
- **WHEN** a save changes the user list and the team list, and the write of the team file fails
- **THEN** the answer has `ok` `false` and `failed` names `team/pr`
- **AND** `written` names `user/pr`

### Requirement: Instruction editor of the Setup tab
The Setup tab SHALL show two instruction cards, one for skills and one for ship steps, with one row for each of the 13 keys and a link row to the plan instructions field. An open row SHALL show the team, project and user lists and their order of work. The user SHALL be able to add, change, move and remove an entry in each file and to undo each list change before a save.

#### Scenario: Change for each action
- **WHEN** the user does one action of this table and saves
- **THEN** the save holds the change of the row

| Action | Change in the save |
|---|---|
| add, change, move, or remove an entry with others left | `set` with all entries |
| remove the last entry | `remove` |
| `Hide my user list here` | `set` with `[]` in the project file |
| `Show my user list here` | `remove` in the project file |

#### Scenario: Add a project entry
- **WHEN** the user adds one entry to the project list of `/pr` and saves
- **THEN** `.sdlc-v2/local.toml` holds one `[[instructions.pr]]` table

#### Scenario: Order of work
- **WHEN** the team list and the user list of a key each hold one entry and the project file has no list
- **THEN** the row shows the team entry first and the user entry second

#### Scenario: Hidden user list
- **WHEN** the project list of a key is empty but set
- **THEN** the row shows the user entries as hidden

#### Scenario: Text with markup
- **WHEN** an instruction text holds `<b>`
- **THEN** the page shows the characters `<b>`

#### Scenario: Refused list
- **WHEN** the server answers `400 SETUP_INVALID` with the field `project/pr`
- **THEN** the `/pr` row opens and shows the message at the project list
- **AND** the edits stay in the form

#### Scenario: File with an error
- **WHEN** `instructions.errors` names the user file
- **THEN** each row shows that error in place of the user list
- **AND** the user list has no edit control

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
- **THEN** the tab shows 11 form section cards, the `plan-guardrails` and `execution-guardrails` cards, 2 instruction cards, and 7 read-only cards for the other delegated sections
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

#### Scenario: Warning of a save
- **WHEN** the server answers a save with one text in `warnings`
- **THEN** the save bar note shows what was saved and then that text

### Requirement: Setup state route
The server SHALL serve `GET /api/setup-state?repo=<root>` with no Origin check and no token. It SHALL answer 200 `{root, state, configError, files, values, delegated, layers, guardrails, instructions}`. `state` SHALL be `ready`, `no-config`, or `legacy-config`. Each value SHALL name its source: `config`, `project`, or `user`. `layers` SHALL map `<section id>.<field>` to the value in each file. `guardrails` SHALL map `plan.guardrails` and `execute.guardrails` to lists of `{id, severity, description}` sorted by id. A repo that the page does not show SHALL get `404 REPO_NOT_FOUND`.

#### Scenario: Value source
- **WHEN** both `.sdlc-v2/local.toml` and the user file hold `ship.bump`
- **THEN** the value of `ship.bump` has the source `project`

#### Scenario: Value of each file
- **WHEN** `.sdlc-v2/local.toml` holds `ship.bump = "minor"` and the user file holds `ship.bump = "patch"`
- **THEN** `layers["ship.bump"]` is `{"project": "minor", "user": "patch"}`

#### Scenario: Guardrail lists
- **WHEN** `config.toml` has `[plan.guardrails.dry]` with `severity = "warning"` and no `execute.guardrails`
- **THEN** `guardrails["plan.guardrails"]` has one entry with `id` `dry` and `severity` `warning`
- **AND** `guardrails["execute.guardrails"]` is `[]`

#### Scenario: Guardrail with no severity
- **WHEN** a guardrail table has no `severity` key and no `description` key
- **THEN** its entry has `severity` `error` and `description` `""`

#### Scenario: Config problem
- **WHEN** the config check of the whole config fails
- **THEN** the state stays `ready`
- **AND** `configError` holds the error text

### Requirement: Setup save route
The server SHALL serve `POST /api/setup-save` `{repo, changes, targets, guardrails, instructions}` behind the Origin and token checks, with a body of at most 1 MiB. Each change SHALL be `{section, field, op, value}` with `op` `set` or `reset`. Each guardrail change SHALL be `{id, op, severity, description}` with `op` `add`, `change` or `remove`. The server SHALL check every change before any write, keep every other key, and write through the setup write code. A refused change SHALL write no file.

#### Scenario: Version save creates missing CI files
- **WHEN** a save writes the `version` section with releases on
- **THEN** each missing CI script file is created
- **AND** an existing CI script file does not change
- **AND** `ciFiles` lists the created files

#### Scenario: Refused value writes nothing
- **WHEN** a save sets `ship.verifyPipelineMaxIterations` to `0`
- **THEN** the answer is `400 SETUP_INVALID` with a `fields` list
- **AND** no file changes

#### Scenario: Comments stay
- **WHEN** a save changes one key of a file that holds comment lines
- **THEN** every comment line and the key order stay

#### Scenario: Too many changes
- **WHEN** a save holds more than 64 changes
- **THEN** the answer is `400 BAD_REQUEST` and no file changes

#### Scenario: Wrong repo state
- **WHEN** a save names a repo with the state `no-config`
- **THEN** the answer is `409 SETUP_NOT_READY`

#### Scenario: Guardrail changes
- **WHEN** a save adds `new-rule`, changes `dry` to `warning` and removes `old-rule` in `plan-guardrails`
- **THEN** `config.toml` has `[plan.guardrails.new-rule]`, `dry` has `severity = "warning"`, and `[plan.guardrails.old-rule]` is gone
- **AND** every comment line outside the removed table stays

#### Scenario: Lower severity accepted
- **WHEN** a save changes a guardrail from `error` to `warning`
- **THEN** the save writes the change

#### Scenario: Stale guardrail change
- **WHEN** a save removes a guardrail id that `config.toml` no longer holds
- **THEN** the answer is `400 SETUP_INVALID` with a field entry for the id
- **AND** no file changes

#### Scenario: Guardrail request rules
- **WHEN** a save has an empty `changes` list, an empty `guardrails` field and no `instructions`
- **THEN** the answer is `400 BAD_REQUEST` with the message `changes, guardrails and instructions are empty`

#### Scenario: Array form refused
- **WHEN** `config.toml` holds `[[plan.guardrails]]` and a save changes `plan-guardrails`
- **THEN** the answer is `400 BAD_REQUEST`
- **AND** the suggestion is `Change the list in config.toml to [plan.guardrails.<id>] tables manually, then reload the page.`

#### Scenario: Mixed save with one refused side
- **WHEN** a save has a valid field change and a guardrail change that breaks a rule
- **THEN** the answer is `400 SETUP_INVALID`
- **AND** no file changes

#### Scenario: Body limit
- **WHEN** a `POST /api/setup-save` body has 1 MiB plus 1 byte
- **THEN** the answer is `413 BODY_TOO_LARGE`
- **AND** a `POST /api/setup-create` body over 8 KiB still gets `413 BODY_TOO_LARGE`

#### Scenario: Version save with releases off
- **WHEN** a save sets `tag.enabled` and `versionFile.enabled` of the `version` section to `false`
- **THEN** the answer has `ok` `true` and an empty `ciFiles`
- **AND** the state route then reports no `configError`

### Requirement: Setup file filter
The Setup tab SHALL show FILE chips with a value count: `Any file`, `config.toml`, `local.toml`, `~/.sdlc/local.toml`, `Default`, and `Other files` for the sections that the assistant handles. A file chip SHALL show only the fields and instruction lists that its file sets. A key with no list counts in `Default`. The counts of `config.toml`, `local.toml`, `~/.sdlc/local.toml` and `Default` SHALL add up to the `Any file` count. The FILE label and its chips SHALL wrap as one unit.

#### Scenario: Pick a file
- **WHEN** the user picks the `local.toml` chip
- **THEN** the form shows only the fields that `.sdlc-v2/local.toml` sets

#### Scenario: Counts add up
- **WHEN** the form shows the FILE chips
- **THEN** the counts of `config.toml`, `local.toml`, `~/.sdlc/local.toml` and `Default` add up to the count of `Any file`

#### Scenario: Instruction list of a file
- **WHEN** only `.sdlc-v2/config.toml` holds a `pr` instruction list and the user picks the `config.toml` chip
- **THEN** the form shows the `/pr` row
