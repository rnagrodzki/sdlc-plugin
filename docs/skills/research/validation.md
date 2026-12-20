# Validation

Read this page when you want to know how [`/sdlc:research`](../research.md) checks a research file, why a claim became a gap, or why a file ended `partial`. The tool runs the same rules on every file. The model adds judgement checks on top.

## Tool checks

The `check` action of the research tool runs the rules below on the merged file. Each failed rule names its section and, when it applies, its sub-question.

| Rule | Section | Passes when |
|---|---|---|
| `question-fields` | Question | The Question, Scope in, Scope out and Done when lines are present. An older file with no Depth or Format line passes |
| `subq-rows` | Sub-questions | The table has 1 to 12 rows |
| `subq-open` | Sub-questions | No row is open |
| `findings-block` | Findings | Each row has a `### Q<n>` block with a claim or a Gap line |
| `claim-source` | Findings | Each claim has a source id |
| `findings-quote` | Findings | Each claim has a quote |
| `conflict-sources` | Findings | Each Conflict line names 2 sources |
| `sources-cited` | Sources | Each cited source id has a row |
| `sources-used` | Sources | Each row is cited in Findings |
| `sources-fields` | Sources | Location and Kind are filled |
| `primary-source` | Sources | Each answered row has a primary, code or doc source |
| `searchlog-row` | Search log | Each sub-question has a row |
| `gap-queries` | Search log | A row that has only gaps shows 2 or more different queries |
| `answer-coverage` | Answer | Each sub-question and its confidence appear, in one of the 3 forms |
| `openq-bullets` | Open questions | The section holds only `- ` bullets |
| `quote-not-found` | Findings | Each file or code quote is in its file |

The check also turns each claim whose quote it did not find into a Gap line. The Validation line then counts it.

## Model checks

After the tool checks, the skill reads the file and runs these checks. A finding about one sub-question becomes a Gap line in Findings. A finding about no sub-question becomes a bullet in Open questions.

| Check | Fails when |
|---|---|
| Coverage | A viewpoint or a part of the question has no sub-question |
| Source quality | An answered sub-question rests only on secondary sources |
| Quote support | A quote does not support its claim |
| Answer facts | The answer holds a fact that Findings does not hold. The skill drops that fact before it writes the answer |
| Skeptic pass | See [Skeptic pass](#skeptic-pass) |

A failed tool check or a model finding starts one extra round for its sub-questions, with new workers. That applies to the first round on the standard and deep tiers. After the second round, or on the quick tier, the finding stays as a Gap line or an Open questions bullet, and the skill writes the answer.

## Quote results

Each claim holds a quote of at most 300 characters. The check compares the quote with its source after it collapses whitespace. It keeps the letter case. A quote gets one of three results:

| Result | Meaning | Effect on the file |
|---|---|---|
| found | The quote is in the source | None |
| not-found | The source loaded and the quote is not in it | The claim becomes `Gap: quote not found in S<n>: <claim>`, and the Validation line counts it |
| unverified | The check could not compare | The Validation line counts it. A web quote that the verifier could not compare also gets `[unverified]` at the end of the claim. This does not stop `complete` |

The tool checks the quotes of file and code sources. For a web source, the skill starts one verifier on the standard and deep tiers. It fetches each web source once, and the verifier sends one result for each quote. A page that does not load is unverified, not a false quote. The verifier fetches only an `http` or `https` URL on a public host, with no user name, password or secret in it; it marks the quotes of any other source unverified. The verifier is a model that judges each web quote from the page text, and the summary says so. The tool compares only file and code quotes itself. When the verifier fails or does not stop, the web quotes stay unverified and the summary says the web quote check was not done.

The tool reads a file quote from the active worktree only:

| Location of the quote | Result |
|---|---|
| A relative path inside the worktree, up to 1 MiB | Read and compared |
| An absolute path, a `..` path, or a link that leaves the worktree | unverified: `path outside the repository` |
| A file over 1 MiB | unverified: `file over 1 MiB` |
| The active worktree is not found, or the file cannot be read | unverified |
| A quote that holds the mask marker or the cut marker | unverified, not compared |

## Skeptic pass

On the standard and deep tiers, the skill reads the file as a critic before it writes the answer. It looks for:

- a weak claim
- missing counter-evidence
- one-sided sources
- a noted fact that no sub-question uses

Each finding follows the model checks rule: a Gap line for one sub-question, an Open questions bullet otherwise. The quick tier skips the pass.

## Partial status

The final check runs after the answer is written. It sets the status:

| Final check | Status | Notes folder |
|---|---|---|
| No failed tool check | `complete` | Deleted |
| One or more failed tool checks | `partial` | Kept |

Unverified quotes alone never make a file `partial`. A `partial` file is still a usable answer: read its Gap lines and its Open questions before you rely on it. Run the command with the same topic to continue it. The return lines show the number of gaps.

The final check writes the Validation line, with 8 counts and the UTC time:

```text
**Validation:** questions 3, answered 2, gaps 1, claims 7, unsourced 0, no quote 0, quotes not found 1, quotes unverified 1, checked 2026-12-20T09:41:00Z
```

| Count | Meaning |
|---|---|
| questions | Sub-question rows |
| answered | Rows with a claim |
| gaps | Rows with only Gap lines |
| claims | Claim lines |
| unsourced | Claims with no source id |
| no quote | Claims with no quote |
| quotes not found | Quotes with the result not-found |
| quotes unverified | Quotes with the result unverified |
