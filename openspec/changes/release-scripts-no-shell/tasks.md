# Tasks

Group dependencies (groups with no path between them can run in parallel):

```mermaid
flowchart TD
  G1["1. Promotion script without a shell"] --> G2["2. Changelog cleanup in the promotion commit"]
  G3["3. Release-on-main script without a shell"]
  G4["4. Pull request check without a shell"]
  G1 --> G5["5. Test against a shell in the scripts"]
  G2 --> G5
  G3 --> G5
  G4 --> G5
  G1 --> G6["6. Docs for the RC tag rule and the cleanup"]
  G2 --> G6
  G3 --> G6
  G4 --> G6
```

## 1. Promotion script without a shell

- [ ] 1.1 Replace each shell command with an argument list and use one strict RC list in `internal/tools/payloads/promote-release.cjs` and its copy, version 11 — verify: `node --test .github/scripts/__tests__/promote-release-*.test.cjs` <!-- ref:1-1-replace-each-shell-command-with-an-a-b2e368 -->

## 2. Changelog cleanup in the promotion commit

- [ ] 2.1 Stage the changelog in each promotion when it is enabled in `internal/tools/payloads/promote-release.cjs` and its copy — verify: `node --test .github/scripts/__tests__/promote-release-*.test.cjs` <!-- ref:2-1-stage-the-changelog-in-each-promotio-59f82f -->

## 3. Release-on-main script without a shell

- [ ] 3.1 Replace each shell command with an argument list and count RC tags strictly in `internal/tools/payloads/release-on-main.cjs` and its copy, version 11 — verify: `node --test .github/scripts/__tests__/release-on-main-*.test.cjs` <!-- ref:3-1-replace-each-shell-command-with-an-a-78b651 -->

## 4. Pull request check without a shell

- [ ] 4.1 Replace each shell command with an argument list, count RC tags strictly and add the `require.main` guard in `internal/tools/payloads/verify-release-intent.cjs` and its copy, version 5 — verify: `node --test .github/scripts/__tests__/verify-release-intent.test.cjs` <!-- ref:4-1-replace-each-shell-command-with-an-a-67db0e -->

## 5. Test against a shell in the scripts

- [ ] 5.1 Add `cjsShellProblem`, `TestPayloads_CJSNoShell` and `TestCJSShellProblem` in `internal/tools/scaffold_payloads_test.go` — verify: `go test ./internal/tools/ -run "TestPayloads|TestCJSShellProblem"` <!-- ref:5-1-add-cjsshellproblem-testpayloads-cjs-d020de -->

## 6. Docs for the RC tag rule and the cleanup

- [ ] 6.1 State the exact RC tag form and the changelog cleanup in `docs/versioning.md` — verify: compare each new sentence with the code of groups 1 to 4 <!-- ref:6-1-state-the-exact-rc-tag-form-and-the-c51af8 -->
