## ADDED Requirements

### Requirement: Item files are not reviewed
The tool SHALL leave item files under `.sdlc-v2/items/` out of the changed-file list and out of each diff, for every scope.

#### Scenario: Code change and item file
- **WHEN** a branch changes `a.go` and adds one item file
- **THEN** the changed-file list holds only `a.go`
- **AND** no diff holds text of the item file

#### Scenario: Item changes only
- **WHEN** a branch changes item files only
- **THEN** the call fails with a `DomainError` `No changed files found`
