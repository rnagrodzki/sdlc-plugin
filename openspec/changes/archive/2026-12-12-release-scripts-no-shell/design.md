# Design

## Context

See proposal.md - Why. Facts that shape the approach:

- Each command goes through `execSync`, which always starts a shell, with or without `shell: true` (`promote-release.cjs:96-106`, `release-on-main.cjs:59-69`, `verify-release-intent.cjs:50-52`).
- `promote-release.cjs` already has a strict and sorted RC list (`findActiveRCSeries`, `:381-409`). Two looser functions repeat that work (`:587-628`).
- The Go tool computes the next RC number strictly (`internal/tools/pr.go:1687-1704`). The two other scripts do not (`release-on-main.cjs:764-777`, `verify-release-intent.cjs:330-343`).
- Each payload must be byte-identical to its copy in `.github/scripts/` (`internal/tools/scaffold_payloads_test.go:21-42`).
- `verify-release-intent.cjs` starts `main()` on load (`:520-527`). The two other scripts have a `require.main` guard (`promote-release.cjs:886`, `release-on-main.cjs:1171`).

## Goals / Non-Goals

**Goals:**
- No shell between the scripts and git or gh.
- One RC number rule in the three scripts and the Go tool.
- One staged-diff check decides if the promotion needs a commit.

**Non-Goals:**
- `check-changelog.cjs`: its three commands are fixed text (`:166`, `:214`, `:233`).
- The RC suggestion of `/pr` (`internal/tools/pr.go:510-521`): it still counts a tag with extra text as an RC. It changes a suggestion only.
- A character check of the tag prefix. Prefixes such as `pkg@` stay valid.
- A check that a configured path stays in the repo.

Architecture of the touched parts (changed nodes marked):

```mermaid
flowchart LR
  subgraph Skill
    S["/setup"]
  end
  subgraph MCP["MCP tool"]
    T["scaffold_ci"]
  end
  subgraph Payloads["internal/tools/payloads"]
    P["promote-release.cjs"]
    R["release-on-main.cjs"]
    V["verify-release-intent.cjs"]
  end
  subgraph External
    G["git"]
    H["gh"]
  end
  S --> T
  T -- "installs or updates" --> Payloads
  P -- "argument list" --> G
  P -- "argument list" --> H
  R -- "argument list" --> G
  R -- "argument list" --> H
  V -- "argument list" --> G
  V -- "argument list" --> H
  class P,R,V changed
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Runtime flow of a promotion (no MCP tool takes part, the workflow runs the script):

```mermaid
sequenceDiagram
  actor M as maintainer
  participant W as SDLC Promote Release
  participant P as promote-release.cjs
  participant G as git
  participant H as gh
  M->>W: choose the level
  W->>P: LEVEL, RELEASE_BRANCH
  P->>G: tag --list
  G-->>P: all tags
  Note over P: keep exact RC tags only
  P->>G: read the notes of each RC tag
  P->>H: read the release body when a tag has no notes
  Note over P: remove RC entries, add the final entry if absent
  P->>G: add the version file and the changelog
  P->>G: diff --cached --quiet
  opt staged change
    P->>G: commit and push the bump
  end
  P->>G: push the final tag at the RC commit
  P->>H: create the GitHub Release
```

No persisted state, config key or tool field changes, so this design has no state diagram and no struct.

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| How a command starts | `execFileSync(file, args)` | better quotes. An escape function | without a shell, no text has a special meaning. `.github/scripts/release-cleanup.cjs:38-49` already works this way |
| RC tags in a promotion | the list of `findActiveRCSeries`. The two looser functions are deleted | a stricter pattern in the looser functions (proposal of issue #110) | less code, and one list cannot disagree with itself |
| Two tags with one number (`rc1`, `rc01`) | both stay. The last one in git name order (`rc1`) is the latest | an error | the result is stable, and no tool creates such a pair |
| When to stage the changelog | always when it is enabled | compare the file before and after the cleanup | `git diff --cached --quiet` already finds the case with no change |
| Scope | three scripts | only the two scripts of issue #110 | user decision. `verify-release-intent.cjs` has the same problem with read access only |
| Load of `verify-release-intent.cjs` | a `require.main` guard, the same as in the two other scripts | tests that can only run the script as a program | a test can then load the script |
| Test against a shell | Go check `cjsShellProblem` for each `.cjs` payload, used by `TestPayloads_CJSNoShell` and tested by `TestCJSShellProblem` | review only | the test fails when a new script or a new `execSync(` enters the payloads |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| A wrong argument list changes a git or gh call | a release stops | the call tables in the plan map each call. Tests run the scripts on a local bare repo with a fake `gh` |
| A project uses RC tags with text after the number | the tags no longer count | `docs/versioning.md` states the exact form |
| Projects keep the old scripts | the problem stays in those projects | the version bump makes `/setup` report the scripts as `outdated` |
