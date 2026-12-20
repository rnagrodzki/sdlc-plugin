## ADDED Requirements

### Requirement: Research as an optional workflow step
The home workflow SHALL show five steps in the order preplan, research, plan, ship, deferred, and SHALL mark only research with the label `optional`. The home text SHALL name 4 required commands and 1 optional command.

#### Scenario: Built home page
- **WHEN** the site builds
- **THEN** `site/dist/index.html` holds exactly one `>optional</span>`

#### Scenario: Only research is optional
- **WHEN** the site tests read the workflow data
- **THEN** `research` is the only step with `optional: true`

#### Scenario: Hero line
- **WHEN** the site builds the home page
- **THEN** the hero line is `Four commands take an idea to a reviewed pull request. A fifth command, research, is optional.`

#### Scenario: Workflow heading
- **WHEN** the site builds the home page
- **THEN** the workflow heading is `The workflow: 5 commands.`

#### Scenario: Workflow lead
- **WHEN** the site builds the home page
- **THEN** the workflow lead is `Four commands take an idea to a pull request. Research is the optional fifth command.`

#### Scenario: Skills count sentence
- **WHEN** the site builds the home page
- **THEN** the skills count sentence is `The workflow uses {workflow.length} of them. Research is optional.`

### Requirement: Research feature page and benefit
The site SHALL have a feature entry `research` with the title `Research with checked sources` and two claims that link the research docs pages. It SHALL have a benefit `Facts with a source before the plan` for the skill `research`.

| Claim | Link |
|---|---|
| `Each claim has a source id and a quote` | `docs/skills/research/validation.md` |
| `Preplan and plan call research for outside facts` | `docs/skills/research/caller-call.md` |

#### Scenario: Research claim link
- **WHEN** the site builds the `research` feature page
- **THEN** the claim `Each claim has a source id and a quote` links `docs/skills/research/validation.md`
- **AND** the scan fails if the target heading does not exist

### Requirement: Stats skill claim
The site feature `stats` SHALL hold the claim `The stats skill opens the Stats tab with items, pipelines, skills, times and issues`, linked to `docs/skills/stats.md`.

#### Scenario: Stats claim
- **WHEN** the site builds the `stats` feature page
- **THEN** the page shows the stats skill claim with a link to the stats skill docs page
