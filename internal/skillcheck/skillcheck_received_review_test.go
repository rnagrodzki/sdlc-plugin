// Package skillcheck cross-checks the received-review skill
// (plugins/sdlc/skills/received-review/SKILL.md) against the live MCP registry
// and against the harden skill it dispatches in Step 11.6. Issue #51 was this
// dispatch: received-review told harden to run with --auto, and harden did not
// document that flag.
//
// The shared matching and registry helpers live in skillcheck_flags_test.go.
// Every unexported identifier below is prefixed receivedReviewSkills, and the
// one declared Test function is TestReceivedReviewSkillParity.
package skillcheck

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// receivedReviewSkillsSkillValueRe reads the value of --skill in a dispatch.
var receivedReviewSkillsSkillValueRe = regexp.MustCompile(`--skill\s+([a-z][a-z0-9-]*)`)

// receivedReviewSkillsFixedCallRe matches the healing_record call of the
// implement section that records a fixed finding, from its opening line to
// its closing "}})".
var receivedReviewSkillsFixedCallRe = regexp.MustCompile(`(?s)action:"healing_record"[^\n]*\n\s*kind:\s+"fixed",.*?\n\}\}\)`)

// receivedReviewSkillsUnfixedRuleRe matches the sentence of the implement
// section that limits the defer call to a finding without a Deferred-id line.
var receivedReviewSkillsUnfixedRuleRe = regexp.MustCompile("still\\s+\\*\\*unfixed\\*\\*\\s+and\\s+without\\s+a\\s+`\\*\\*Deferred-id:\\*\\*`\\s+line")

// receivedReviewSkillsNoDeferRe matches the sentence of the implement section
// that tells the skill to make no defer call for a finding with a Deferred-id
// line.
var receivedReviewSkillsNoDeferRe = regexp.MustCompile("already\\s+deferred:\\s+make\\s+no\\s+`defer`\\s+call,\\s+and\\s+say\\s+\"stays\\s+deferred\\s+as")

// receivedReviewSkillsPreApprovalRe matches the Step 10 rule that marks a
// will-fix finding with a listed severity as pre-approved.
var receivedReviewSkillsPreApprovalRe = regexp.MustCompile(`mark\s+each\s+"agree,\s+will\s+fix"\s+finding\s+as\s+\*\*pre-approved\*\*`)

// receivedReviewSkillsEmptySeverityRe matches the Step 1b rule that gives an
// empty Severity cell the value `medium` in Step 4, Step 10 and Step 11.
var receivedReviewSkillsEmptySeverityRe = regexp.MustCompile("Step\\s+4,\\s+Step\\s+10\\s+and\\s+Step\\s+11\\s+use\\s+`medium`\\s+for\\s+an\\s+empty\\s+cell")

// receivedReviewSkillsPartialSkipRe matches the Step 11 rule that keeps a
// finding skipped at the Step 10 prompt out of the fix, defer and reply passes.
var receivedReviewSkillsPartialSkipRe = regexp.MustCompile("skipped\\s+at\\s+the\\s+Step\\s+10\\s+prompt\\s+gets\\s+no\\s+`fix-progress`\\s+call,\\s+no\\s+fix,\\s+no\\s+`defer`\\s+record\\s+and\\s+no\\s+reply")

// receivedReviewSkillsDeferredIDClauses are the sentences that handle a
// finding with a Deferred-id line outside the fixed call itself: they keep it
// from being deferred a second time, allow one retry of its fixed call and
// account for it in the ledger. Each regexp matches one sentence across line
// breaks. The sentences sit in the unclear-item branch, the rule on
// recording, the failure rule for the fixed call and the ledger of the final
// summary.
var receivedReviewSkillsDeferredIDClauses = []struct {
	where string
	re    *regexp.Regexp
}{
	{
		"Step 2 (an unclear item with a **Deferred-id:** line gets no defer call)",
		regexp.MustCompile("unclear\\s+item\\s+with\\s+a\\s+`\\*\\*Deferred-id:\\*\\*`\\s+line\\s+is\\s+already\\s+deferred:\\s+make\\s+no\\s+`defer`\\s+call"),
	},
	{
		"Step 4 (a finding with a **Deferred-id:** line is the one case that needs no new record)",
		regexp.MustCompile("`\\*\\*Deferred-id:\\*\\*`\\s+line\\s+\\(Step\\s+1b\\)\\s+is\\s+the\\s+one\\s+case\\s+that\\s+needs\\s+no\\s+new\\s+record"),
	},
	{
		"Step 11 (one retry of the fixed call for a finding with a **Deferred-id:** line)",
		regexp.MustCompile("retry\\s+the\\s+same\\s+call\\s+once,\\s+with\\s+the\\s+same\\s+detail"),
	},
	{
		"Step 12 (the Deferred-id exception to the deferred count)",
		regexp.MustCompile("Except\\s+for\\s+the\\s+Deferred-id\\s+case\\s+below,\\s+a\\s+finding\\s+counts\\s+as\\s+\\*\\*deferred\\*\\*"),
	},
	{
		"Step 12 (a finding with a **Deferred-id:** line that stays deferred counts as deferred)",
		regexp.MustCompile("`\\*\\*Deferred-id:\\*\\*`\\s+line\\s+that\\s+stays\\s+deferred\\s+also\\s+counts\\s+as\\s+\\*\\*deferred\\*\\*"),
	},
	{
		"Step 12 (the ledger names each such finding as stays deferred as <id>)",
		regexp.MustCompile("`<file:line>\\s+stays\\s+deferred\\s+as\\s+<id>`"),
	},
}

// TestReceivedReviewSkillParity checks the received-review skill against the
// MCP registry, against the --auto rules of its recording pass and against the
// harden skill it dispatches.
func TestReceivedReviewSkillParity(t *testing.T) {
	t.Run("tools_and_actions_resolve", func(t *testing.T) {
		flagParityAssertToolsResolve(t, "received-review",
			"received_review_prepare",
			"received_review_verify",
			"links_validate",
			"learnings_log:append",
			// Step 4 records every unfixed finding through this action.
			"ship_state:defer",
			// Step 11 records the fix status of each finding through this action.
			"ship_state:healing_record",
		)
	})

	// Under --auto only agree-will-fix ends a finding; every other outcome
	// becomes needs-direction and is recorded. The skill text is the whole
	// implementation of that rule, so these are the assertions that keep it
	// from being edited back out.
	t.Run("auto_mode_has_one_terminal_disposition", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))

		for _, want := range []string{
			"needs-direction", // the renamed verdict
			`action:"defer"`,  // the durable record
			"below-threshold", // the ledger groups deferred records by reason
			"UNACCOUNTED",     // a mismatch is named, never swallowed
			"/sdlc:deferred",  // the backlog has a stated next step
			"two or more",     // the >=2-approaches rule
		} {
			if !strings.Contains(body, want) {
				t.Errorf("received-review no longer states %q — the no-silent-skip rule is incomplete", want)
			}
		}

		// "needs discussion" was renamed. One mention survives, in the Step 4
		// bullet that records the rename; anything beyond that is a site the
		// rename missed.
		if n := strings.Count(strings.ToLower(body), "needs discussion"); n > 1 {
			t.Errorf(`"needs discussion" appears %d times, want at most 1 (the rename note in Step 4)`, n)
		}
	})

	t.Run("argument_hint_flags_are_described", func(t *testing.T) {
		content := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md"))
		hint := flagParityHintFlags(content)
		if len(hint) == 0 {
			t.Fatal("received-review has no flags in its argument-hint frontmatter")
		}
		body := flagParityBody(content)
		for f := range hint {
			// The body must explain the flag: name it as the start of an
			// inline code span, as in "Parse `--pr <number>` if present".
			if !regexp.MustCompile("`" + regexp.QuoteMeta(f) + "[ `]").MatchString(body) {
				t.Errorf("argument-hint lists %s, but the body never describes it in a code span", f)
			}
		}
	})

	t.Run("harden_dispatch_is_documented_by_harden", func(t *testing.T) {
		skills := flagParityLoadSkills(t)
		content, ok := skills["received-review"]
		if !ok {
			t.Fatal("skills/received-review/SKILL.md not found")
		}
		if _, ok := skills["harden"]; !ok {
			t.Fatal("skills/harden/SKILL.md not found")
		}
		known := make(map[string]bool, len(skills))
		for name := range skills {
			known[name] = true
		}

		dispatched := map[string]bool{}
		for _, d := range flagParityExtract("received-review", content, known) {
			if d.to == "harden" {
				dispatched[d.flag] = true
			}
		}

		// Step 11.6 dispatches these flags. If one disappears from the
		// dispatch, or the matcher stops seeing it, this fails loudly
		// instead of the check below passing on an empty set.
		for _, f := range []string{"--failure-text", "--skill", "--step", "--operation", "--auto"} {
			if !dispatched[f] {
				t.Errorf("received-review no longer dispatches %s to harden in Step 11.6", f)
			}
		}

		documented := flagParityDocumented(skills["harden"])
		for f := range dispatched {
			if !documented[f] {
				t.Errorf("received-review dispatches %s to harden, but harden does not document that flag", f)
			}
		}

		// harden files its learnings under the caller named by --skill.
		calls := 0
		for _, c := range flagParitySkillCalls(content) {
			if c.to != "harden" {
				continue
			}
			calls++
			got := ""
			if m := receivedReviewSkillsSkillValueRe.FindStringSubmatch(flagParityBlankQuoted(content[c.start:c.end])); m != nil {
				got = m[1]
			}
			if got != "received-review" {
				t.Errorf("the harden dispatch must pass --skill received-review, got --skill %q", got)
			}
		}
		if calls == 0 {
			t.Error(`found no Skill("harden", ...) call in received-review/SKILL.md`)
		}
	})

	// A finding with a **Deferred-id:** line is already a deferred item. The
	// implement section must pass that id on the fixed record, and must not
	// defer the finding a second time when it stays unfixed. The skill text is
	// the whole implementation of that rule, so these assertions keep both
	// halves from being edited back out.
	t.Run("deferred_id_finding_is_not_deferred_twice", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))

		fixedCall := receivedReviewSkillsFixedCallRe.FindString(body)
		if fixedCall == "" {
			t.Fatal(`found no healing_record call with kind:"fixed" in received-review/SKILL.md`)
		}
		for _, want := range []string{"deferredId:", "**Deferred-id:**"} {
			if !strings.Contains(fixedCall, want) {
				t.Errorf("the Step 11 healing_record call with kind:\"fixed\" no longer contains %q", want)
			}
		}
		if !receivedReviewSkillsUnfixedRuleRe.MatchString(body) {
			t.Error("Step 11 no longer limits the defer call to an unfixed finding without a **Deferred-id:** line")
		}
		if !receivedReviewSkillsNoDeferRe.MatchString(body) {
			t.Error(`Step 11 no longer says a finding with a **Deferred-id:** line gets no defer call and "stays deferred as" its id`)
		}
	})

	// The other places that touch a finding with a **Deferred-id:** line are
	// the unclear-item branch, the recording rule, the retry rule for the
	// fixed call and the ledger of the final summary. Each one holds a
	// sentence that no other place repeats, so deleting it fails here.
	t.Run("deferred_id_exceptions_are_kept", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))

		for _, c := range receivedReviewSkillsDeferredIDClauses {
			if !c.re.MatchString(body) {
				t.Errorf("received-review/SKILL.md lost the sentence for %s", c.where)
			}
		}
	})

	// alwaysFixSeverities pre-approves only the will-fix findings at a listed
	// severity, and a finding skipped at the Step 10 prompt must stay out of
	// the fix, defer and reply passes. A wrong edit of either sentence applies
	// fixes the user did not approve.
	t.Run("pre-approval rules", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))

		for _, c := range []struct {
			name string
			re   *regexp.Regexp
		}{
			{"receivedReviewSkillsPreApprovalRe", receivedReviewSkillsPreApprovalRe},
			{"receivedReviewSkillsPartialSkipRe", receivedReviewSkillsPartialSkipRe},
		} {
			if !c.re.MatchString(body) {
				t.Errorf("received-review/SKILL.md does not match %s", c.name)
			}
		}
	})

	// A finding with an empty Severity cell must count as `medium` in Step 4,
	// Step 10 and Step 11. A wrong edit of this sentence changes which findings are
	// pre-approved.
	t.Run("empty_severity_cell_rule", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))

		if !receivedReviewSkillsEmptySeverityRe.MatchString(body) {
			t.Error("received-review/SKILL.md does not match receivedReviewSkillsEmptySeverityRe")
		}
	})

	// Step 1b reads the received_review_verify fields that decide a skip or
	// add a row: isResolved, overviewSection, isOutdated, overviewFindings
	// and the thread-state warning prefixes. A lost rule silently drops or
	// keeps live feedback.
	t.Run("step_1b_overview_rules", func(t *testing.T) {
		body := flagParityBody(executeSkillsReadFile(t,
			filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md")))
		for _, pin := range []string{
			"skip a thread with `isResolved: true`",
			"for a thread with `overviewSection: \"resolved\"`, read the current",
			"for a thread with `isOutdated: true`, read the current code at its path",
			"add each `overviewFindings` entry as a row with Comment ID `—`",
			"the `overviewFindings` entry `severity`",
			"it must be a relative path inside the repository, with no `..` part",
			"If a line starts with `Thread state not read`",
			"If a line starts with `Thread state missing`",
		} {
			if !strings.Contains(strings.Join(strings.Fields(body), " "), pin) {
				t.Errorf("received-review/SKILL.md does not contain %q", pin)
			}
		}
	})

	// Under --auto, harden applies only the edits of its --auto table and
	// stores the rest as pending deferred items. Step 11.6 must copy the
	// Auto-accepted lines and the Pending lines of the harden output into the
	// Step 12 summary, and the Pending headings must exist in harden's 5d
	// summary. The pins run on the text with whitespace folded, because the
	// sentences wrap across lines. Each pin occurs once.
	t.Run("harden_pending_lines_are_relayed", func(t *testing.T) {
		skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md"))
		flat := strings.Join(strings.Fields(skill), " ")
		for _, want := range []string{
			"harden applies only the edits that its Step 5 `--auto` table allows. It stores the other proposals as pending deferred items.",
			"Copy the `Auto-accepted` lines and the `Pending (needs a person …)` lines into the Step 12 summary.",
			"Copy the `Pending (NOT stored — copy them by hand)` lines too, when they appear.",
		} {
			hardenSkillsAssertOnce(t, "received-review/SKILL.md", flat, want)
		}
		if strings.Contains(flat, "harden auto-accepts its proposals") {
			t.Error("received-review/SKILL.md says harden auto-accepts its proposals, but harden holds back some edits as pending deferred items under --auto")
		}

		harden := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "harden", "SKILL.md"))
		for _, want := range []string{
			"Auto-accepted:\n",
			"Pending (needs a person — stored as deferred item {id}):\n",
			"Pending (NOT stored — copy them by hand):\n",
		} {
			hardenSkillsAssertOnce(t, "harden/SKILL.md 5d block", harden, want)
		}
	})
}

// TestReceivedReviewSkillItemFiles pins the item file texts of the skill: the
// held finding, the ledger and reply rules for each result of defer, the
// recovery of an item file failure, Learning Capture and the exit table. The
// texts run on the skill with whitespace folded, because the sentences wrap
// across lines.
func TestReceivedReviewSkillItemFiles(t *testing.T) {
	skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md"))
	flat := strings.Join(strings.Fields(skill), " ")

	t.Run("old_store_is_gone", func(t *testing.T) {
		for _, bad := range []string{"deferred" + ".json", "learnings/log", "could not persist", "run-scoped copy"} {
			if strings.Contains(skill, bad) {
				t.Errorf("received-review/SKILL.md still holds %q", bad)
			}
		}
	})

	t.Run("defer_results", func(t *testing.T) {
		for _, want := range []string{
			// The held finding: the run entry has itemHeld, and no tracking claim.
			"the `defer` result and the run entry of the finding both have `itemHeld: true`",
			"Do not call `deferred_add` for it, and do not retry `defer`.",
			"A held finding is not UNACCOUNTED.",
			"| `itemHeld: true` | deferred | \"named in the report of this run\". Never say that a follow-up is tracked |",
			"| item file written | deferred | tracked as a deferred follow-up |",
			"| write failed, `deferred_add` fallback works | deferred | tracked as a deferred follow-up |",
			"| both writes failed | UNACCOUNTED | no tracking sentence |",
			`-f body="Recorded for a decision — <approach A> or <approach B>; trade-off: <one line>. Named in the report of this run."`,
			"record actually reached an item file, or the result has `itemHeld: true`",
			// The failure texts.
			"The `warnings` contain `Item file not written:` — the finding has no item file.",
			"the call writes the item file only, with no run entry.",
			"this skill never closes an item (it never calls `deferred_resolve`), so a record for a finding that you fix later stays open",
			"a retry appends a second entry under a new id",
			// Recovery by error code.
			"`infra` (an item file read or write failure, or a ship state write failure)",
			"The second delete finds no file, counts the item as closed, and sets the flag.",
			"`data` (a damaged ship state, or an item file that needs a repair by hand)",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("received-review/SKILL.md does not contain %q", want)
			}
		}
	})

	t.Run("learning_capture_and_exits", func(t *testing.T) {
		for _, want := range []string{
			"The caller commits the fixes after the skill ends, and that commit includes the entry file",
			"Print `Lesson: <text>` in the summary. Write nothing and do not call `learnings_log`",
			"| stopped, cancelled or ended on an error | No entry |",
			"## Exits",
			"| success, files changed | deferred findings have item files | instructions, then one entry file | none of its own. Ship completes the step | ship: commit-fixes. Alone: the user commits |",
			"| success, no file changed | as above, or held | instructions, then the lesson in the summary | the same | ship: the next step. Alone: end |",
			"| `skip` at Step 10 with no applied fix | nothing changed | none | none | end |",
			"| config error at Step 0a, or a tool error before Step 11 | nothing changed | none | ship fails the step with the error | end |",
			"| link violation at Step 11.7 | the fixes and the item files stay on disk | none | ship fails the step with the error | the user corrects the link and starts the skill again |",
			"| interrupt or stall | each item that was written stays | none | the step stays `in_progress` | ship `--resume`. Alone: start again. A finding with a deferred id gets no second call |",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("received-review/SKILL.md does not contain %q", want)
			}
		}
	})
}

// TestReceivedReviewSkillInstructionsText pins the standalone instructions
// steps of the received-review skill: the flag, the resolve call before
// Step 0, the list after Step 12.5 and the routes that run no list.
func TestReceivedReviewSkillInstructionsText(t *testing.T) {
	skill := executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "received-review", "SKILL.md"))

	if !flagParityHintFlags(skill)["--no-instructions"] {
		t.Error("received-review argument-hint does not list --no-instructions")
	}

	for _, want := range []string{
		"## Step 0a — Resolve instructions",
		`instructions_resolve({ key: "received-review" })`,
		"## Step 13 — Run instructions",
		"Instructions (received-review): N total, D done, F failed, S not run.",
		"the run is cancelled. Run no Step 13 list.",
		"`--no-harden` does not skip it",
		"Run the remaining instructions by hand.",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("received-review: missing %q", want)
		}
	}

	order := []string{
		"## Step 0a — Resolve instructions",
		"## Step 0 — Plan Mode Check",
		"## Step 12.5 — VERIFY: Confirm All Threads Replied",
		"## Step 13 — Run instructions",
		"## Best Practices",
	}
	last := -1
	for _, h := range order {
		i := strings.Index(skill, h)
		if i < 0 {
			t.Errorf("received-review: missing heading %q", h)
			continue
		}
		if i < last {
			t.Errorf("received-review: heading %q is out of order", h)
		}
		last = i
	}
}
