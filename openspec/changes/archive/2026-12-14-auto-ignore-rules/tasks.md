# Tasks

## 1. Update of the rules

- [x] 1.1 Write the update of the sdlc block in internal/tools/gitignore_sync.go — verify: go test ./internal/tools/ -run 'SdlcIgnoreRules|SyncDataGitignore'
- [x] 1.2 Call the update at the session start in internal/hooks/session_start.go — verify: go test ./internal/hooks/

## 2. Commits

- [x] 2.1 Add the file to the item commit of commit_apply and to itemPaths of commit_prepare — verify: go test ./internal/tools/ -run 'IgnoreRule|CommitApply|CommitPrepare'
- [x] 2.2 Name the rule to remove when a rule that sdlc does not manage ignores the items — verify: go test ./internal/tools/ ./internal/hooks/

## 3. Texts

- [x] 3.1 Update the commit skill, the ship reference and the docs — verify: go test ./internal/skillcheck/
