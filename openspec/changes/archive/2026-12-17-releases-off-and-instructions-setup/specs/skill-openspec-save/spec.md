## MODIFIED Requirements

### Requirement: Release question notice
Before it runs the pr skill, the skill SHALL print one line that states both release intent modes: `The pr skill asks for release intent next, unless the release intent is off. This PR holds only the OpenSpec change. If it asks, choose **Skip release (acknowledged)**.` The skill does not read the config. The text of `--auto` says that the pr skill still asks for release intent, and asks none when the release intent is off.

#### Scenario: Line before the pr skill
- **WHEN** the skill reaches the pr skill call
- **THEN** it prints `The pr skill asks for release intent next, unless the release intent is off. This PR holds only the OpenSpec change. If it asks, choose **Skip release (acknowledged)**.`

#### Scenario: Release intent off
- **WHEN** the release intent is `"off"`
- **THEN** the pr skill asks no release question
- **AND** the skill flow runs the same steps as with `"ask"`

#### Scenario: Auto mode text
- **WHEN** the user passes `--auto`
- **THEN** the skill text says `The pr skill still asks for release intent. When the release intent is off, it asks none.`
