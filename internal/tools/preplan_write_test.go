package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// This file holds preplan_write tests that the tables of plan_support_test.go
// do not cover: the folder list errors, full summary texts, three repeats of
// a heading or a Status line, the Open questions insert on edge files, the
// cause of a write error, and the order of the write fields on other actions.

// preplanCRLF returns s with each LF changed to CR LF.
func preplanCRLF(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// TestPreplanWriteFolderListErrors checks that preplan_write returns the
// InfraError of preplanMatches for a preplan folder that cannot be listed and
// for a folder with more than preplanDirMax names, and writes nothing. A
// folder with exactly preplanDirMax names is listed.
func TestPreplanWriteFolderListErrors(t *testing.T) {
	t.Run("a regular file in place of the data folder", func(t *testing.T) {
		noPreplanCheckWrite(t)
		root := t.TempDir()
		blocker := filepath.Join(root, ".sdlc-v2")
		writeFile(t, blocker, "not a directory\n")
		dir := filepath.Join(blocker, "preplan")
		_, err := planSupportCore(root, root, preplanWriteIn("Goal", "Ship it.", ""))
		if got := errorClassOf(err); got != "infra" {
			t.Fatalf("error class = %q, want infra (err %v)", got, err)
		}
		// The text of the os error differs by platform, so only the prefix
		// is pinned.
		if msg := err.Error(); !strings.HasPrefix(msg, "preplan_write: list: ") {
			t.Errorf("err.Error() = %q, want prefix %q", msg, "preplan_write: list: ")
		}
		want := "Make " + dir + " a folder that you can read: remove or rename the file or link at that path, or give your user read permission. Then run /sdlc:preplan again."
		if got := suggestionOf(err); got != want {
			t.Errorf("Suggestion = %q, want %q", got, want)
		}
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			t.Errorf("err = %v, want it to wrap the list error (*fs.PathError)", err)
		}
		wantPreplanBytes(t, blocker, "not a directory\n")
	})

	t.Run("a preplan folder with more than preplanDirMax names", func(t *testing.T) {
		noPreplanCheckWrite(t)
		swapPreplanSeam(t, &preplanDirMax, 2)
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		writePreplanTopic(t, root, "b.md", "# Preplan: b\n")
		writePreplanTopic(t, root, "c.md", "# Preplan: c\n")
		dir := filepath.Dir(file)
		_, err := planSupportCore(root, root, preplanWriteIn("Goal", "Ship it.", ""))
		wantPreplanErr(t, err, preplanErrWant{"infra",
			"preplan_write: list " + dir + ": the folder holds more than 2 names",
			"Move old topic files out of " + dir + " until it holds at most 2 names. Then run /sdlc:preplan again."})
		if !errors.Is(err, errPreplanDirFull) {
			t.Errorf("err = %v, want it to wrap errPreplanDirFull", err)
		}
		wantPreplanBytes(t, file, preplanWriteSkeleton)
	})

	t.Run("a preplan folder with exactly preplanDirMax names", func(t *testing.T) {
		swapPreplanSeam(t, &preplanDirMax, 2)
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		writePreplanTopic(t, root, "b.md", "# Preplan: b\n")
		out, err := planSupportCore(root, root, preplanWriteIn("Goal", "Ship it.", ""))
		if err != nil {
			t.Fatalf("preplan_write: %v, want success", err)
		}
		if out.Written == nil || !reflect.DeepEqual(*out.Written, []string{"Goal"}) {
			t.Errorf("Written = %v, want [Goal]", out.Written)
		}
		wantPreplanBytes(t, file, strings.Replace(preplanWriteSkeleton, "## Goal\n\n", "## Goal\n\nShip it.\n\n", 1))
	})
}

// preplanWriteFullCase is one call of preplan_write on a topic file and the
// exact file and summary after it. ready, when set, is what the
// preplanReadyRows seam returns.
type preplanWriteFullCase struct {
	name, before string
	in           PlanSupportIn
	after        string
	written      []string
	summary      string
	ready        *[]dashboardPreplanWarning
}

// runPreplanWriteFullCases runs each case in a new root and checks the file
// bytes, written and the full summary.
func runPreplanWriteFullCases(t *testing.T, cases []preplanWriteFullCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := writePreplanTopic(t, root, "auth-flow.md", tc.before)
			if tc.ready != nil {
				warnings := *tc.ready
				swapPreplanSeam(t, &preplanReadyRows, func(string) ([]DashboardPreplan, []dashboardPreplanWarning) {
					return []DashboardPreplan{}, warnings
				})
			}
			out, err := planSupportCore(root, root, tc.in)
			if err != nil {
				t.Fatalf("preplan_write: %v", err)
			}
			wantPreplanBytes(t, file, tc.after)
			if out.Written == nil || !reflect.DeepEqual(*out.Written, tc.written) {
				t.Errorf("Written = %v, want %q", out.Written, tc.written)
			}
			if out.Summary != tc.summary {
				t.Errorf("Summary =\n%q\nwant\n%q", out.Summary, tc.summary)
			}
		})
	}
}

// preplanWriteFolderWarning is a folder warning of the preplanReadyRows seam.
var preplanWriteFolderWarning = []dashboardPreplanWarning{{kind: dashboardPreplanWarnFolder,
	text: preplanFolderNotReadPrefix + "open x: permission denied", detail: "open x: permission denied"}}

// TestPreplanWriteSummaryFullText checks the full summary of a section edit,
// a Status edit and a ready list, also where an outcome comes with a warning
// or a second outcome.
func TestPreplanWriteSummaryFullText(t *testing.T) {
	addedOpen := preplanWriteSkeleton + "\n## Open questions\n\n- Which tab?\n"
	runPreplanWriteFullCases(t, []preplanWriteFullCase{
		{name: "section: Open questions added", before: preplanWriteSkeleton,
			in: preplanWriteIn("Open questions", "- Which tab?", ""), after: addedOpen, written: []string{"Open questions"},
			summary: "Topic file auth-flow.md. Added the ## Open questions section after ## Decisions."},
		{name: "section: Open questions deleted", before: addedOpen,
			in: preplanWriteIn("Open questions", "", ""), after: preplanWriteSkeleton + "\n", written: []string{"Open questions"},
			summary: "Topic file auth-flow.md. Deleted the ## Open questions section. The old body had 1 line of text."},
		{name: "section and status: Decisions replaced and status paused", before: preplanWriteSkeleton,
			in:    preplanWriteIn("Decisions", preplanWriteRowsA, preplanStatusPaused),
			after: strings.Replace(preplanWriteSkeletonHead, "in progress", "paused", 1) + preplanWriteRowsA + "\n", written: []string{"Decisions", "Status"},
			summary: "Topic file auth-flow.md. Replaced the body of ## Decisions. The old body had 2 lines of text. " +
				"Set the Status line to paused. Old status: in progress."},
		{name: "section: Goal replaced before a fence that never closes", before: preplanParityFenceFile,
			in:    preplanWriteIn("Goal", "Ship it.", ""),
			after: strings.Replace(preplanParityFenceFile, "## Goal\n\n", "## Goal\n\nShip it.\n\n", 1), written: []string{"Goal"},
			summary: "Topic file auth-flow.md. Replaced the body of ## Goal. The old body had 0 lines of text. " +
				"A ``` fence is still open at the end of the file, so each ## heading after it counts as absent."},
		{name: "status: two Status lines", before: preplanWriteStatusLine + "\n" + preplanWriteStatusLine + "\n",
			in: preplanWriteIn("", "", preplanStatusInProgress), after: "**Status:** in progress\n" + preplanWriteStatusLine + "\n", written: []string{"Status"},
			summary: "Topic file auth-flow.md. Set the Status line to in progress. Old status: paused. 1 more Status lines stay in the file."},
		{name: "status: inserted before the Started line", before: "# Preplan: auth flow\n\n" + preplanWriteStartedLine + "\n## Goal\n",
			in:    preplanWriteIn("", "", preplanStatusInProgress),
			after: "# Preplan: auth flow\n\n**Status:** in progress\n\n" + preplanWriteStartedLine + "\n## Goal\n", written: []string{"Status"},
			summary: "Topic file auth-flow.md. Inserted the Status line in progress before the Started line."},
		{name: "ready list: the folder list fails after the write", before: preplanWriteSkeleton,
			in:    preplanWriteIn("", "", preplanStatusReadyForPlan),
			after: strings.Replace(preplanWriteSkeleton, "in progress", preplanStatusReadyForPlan, 1), written: []string{"Status"},
			summary: "Topic file auth-flow.md. Set the Status line to ready for plan. Old status: in progress. Ready topic files not listed: open x: permission denied.",
			ready:   &preplanWriteFolderWarning},
	})
}

// TestPreplanWriteThreeRepeats checks the "N more stay" counts with three
// copies: three ## Decisions headings far apart, with one more copy in a
// closed fence that does not count, and three Status lines in the head.
func TestPreplanWriteThreeRepeats(t *testing.T) {
	const rest = "\n## Decisions\n\nold2\n\n## Notes\n\n```\n## Decisions\n```\n\n## Decisions\n\nold3\n"
	runPreplanWriteFullCases(t, []preplanWriteFullCase{
		{name: "three ## Decisions headings far apart", before: preplanWriteSkeleton + rest,
			in:    preplanWriteIn("Decisions", preplanWriteRowsA, ""),
			after: preplanWriteSkeletonHead + preplanWriteRowsA + "\n" + rest, written: []string{"Decisions"},
			summary: "Topic file auth-flow.md. Replaced the body of ## Decisions. The old body had 2 lines of text. " +
				`2 more "## Decisions" headings stay in the file.`},
		{name: "three Status lines in the head",
			before: "**Status:** paused\n\n## Goal\n\nx\n\n**Status:** paused\n\n## Notes\n\n**Status:** paused\n",
			in:     preplanWriteIn("", "", preplanStatusInProgress),
			after:  "**Status:** in progress\n\n## Goal\n\nx\n\n**Status:** paused\n\n## Notes\n\n**Status:** paused\n", written: []string{"Status"},
			summary: "Topic file auth-flow.md. Set the Status line to in progress. Old status: paused. 2 more Status lines stay in the file."},
	})
}

// TestPreplanWriteOpenQuestionsEdgeFiles checks the insert of an absent Open
// questions section in a file with no final line feed, in a CR LF file, and
// after a Decisions heading that is the last line with no line end.
func TestPreplanWriteOpenQuestionsEdgeFiles(t *testing.T) {
	const added = "Topic file auth-flow.md. Added the ## Open questions section after ## Decisions."
	written := []string{"Open questions"}
	runPreplanWriteFullCases(t, []preplanWriteFullCase{
		{name: "the file has no final line feed", before: preplanWriteNoEOL,
			in:    preplanWriteIn("Open questions", "- Which tab?", ""),
			after: preplanWriteNoEOL + "\n\n## Open questions\n\n- Which tab?\n", written: written, summary: added},
		{name: "a CR LF file", before: preplanCRLF(preplanWriteSkeleton),
			in:    preplanWriteIn("Open questions", "- a\n- b", ""),
			after: preplanCRLF(preplanWriteSkeleton) + "\r\n## Open questions\r\n\r\n- a\r\n- b\r\n", written: written, summary: added},
		{name: "a CR LF file with a section after Decisions", before: preplanCRLF(preplanWriteSkeleton + "\n## Notes\n\nx\n"),
			in:    preplanWriteIn("Open questions", "- a", ""),
			after: preplanCRLF(preplanWriteSkeleton + "\n## Open questions\n\n- a\n\n## Notes\n\nx\n"), written: written, summary: added},
		{name: "the Decisions heading is the last line with no line end", before: "# Preplan: auth flow\n\n## Decisions",
			in:    preplanWriteIn("Open questions", "- a", ""),
			after: "# Preplan: auth flow\n\n## Decisions\n\n## Open questions\n\n- a\n", written: written, summary: added},
	})
}

// TestPreplanWriteWriteErrorCause checks that a failed write of the topic
// file is an InfraError that wraps the write error, and that the file and
// the output stay as they were.
func TestPreplanWriteWriteErrorCause(t *testing.T) {
	root := t.TempDir()
	file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
	swapPreplanSeam(t, &preplanWriteBytes, func(string, []byte) error { return errInjectedPreplan })
	out, err := planSupportCore(root, root, preplanWriteIn("Goal", "Ship it.", ""))
	if got := errorClassOf(err); got != "infra" {
		t.Fatalf("error class = %q, want infra (err %v)", got, err)
	}
	if want := "preplan_write: " + errInjectedPreplan.Error(); err.Error() != want {
		t.Errorf("err.Error() = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, errInjectedPreplan) {
		t.Errorf("err = %v, want it to wrap errInjectedPreplan", err)
	}
	if !reflect.DeepEqual(out, PlanSupportOut{}) {
		t.Errorf("output = %+v, want empty on a failed write", out)
	}
	wantPreplanBytes(t, file, preplanWriteSkeleton)
}

// TestPreplanWriteFieldOrder checks the order of the write fields on another
// action (section, then content, then topicStatus), that content of line
// ends only or an empty content counts as sent there, and that content of
// line ends only with no section is "content needs section" on preplan_write.
func TestPreplanWriteFieldOrder(t *testing.T) {
	// Each row sends content, also as an empty string.
	for _, tc := range []struct {
		name, field                  string
		section, content, topicState string
	}{
		{"all three fields: section first", "section", "Goal", "x", preplanStatusPaused},
		{"content and topicStatus: content first", "content", "", "x", preplanStatusPaused},
		{"content of line ends only", "content", "", "\n\r\n", ""},
		{"an empty content", "content", "", "", ""},
	} {
		t.Run("preplan_check: "+tc.name, func(t *testing.T) {
			root := t.TempDir()
			in := preplanCheckIn("auth flow", 1, 0, 0)
			in.Section, in.Content, in.TopicStatus = tc.section, preplanContentPtr(tc.content), tc.topicState
			_, err := planSupportCore(root, root, in)
			wantPreplanErr(t, err, preplanErrWant{"domain", preplanCheckAction + ": " + tc.field + " is a preplan_write field",
				"Remove " + tc.field + ", or use action preplan_write."})
			if names := preplanDirNames(t, filepath.Join(root, ".sdlc-v2", "preplan")); len(names) != 0 {
				t.Errorf("preplan folder holds %v, want nothing: the action must not run", names)
			}
		})
	}
	for _, tc := range []struct{ name, content, status string }{
		{"line ends only, no section, no topicStatus", "\n\n", ""},
		{"CR LF only, no section, with topicStatus", "\r\n", preplanStatusPaused},
	} {
		t.Run("preplan_write: "+tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
			writes := countPreplanWrites(t)
			_, err := planSupportCore(root, root, preplanWriteIn("", tc.content, tc.status))
			wantPreplanErr(t, err, preplanErrWant{"domain", "preplan_write: content needs section",
				"Add section with the name of the section to write, or remove content."})
			if *writes != 0 {
				t.Errorf("writes = %d, want 0", *writes)
			}
			wantPreplanBytes(t, file, preplanWriteSkeleton)
		})
	}
}

// preplanPlanFilePath is the plan file path of the planFile tests.
const preplanPlanFilePath = "/Users/me/.claude/plans/2026-12-20-login.md"

// preplanPlannedIn returns a preplan_write input for the topic "auth flow"
// with topicStatus planned and planFile.
func preplanPlannedIn(planFile string) PlanSupportIn {
	return PlanSupportIn{Action: preplanWriteAction, Topic: "auth flow", TopicStatus: preplanStatusPlanned, PlanFile: planFile}
}

// preplanHeadLines returns the title of the topic "auth flow", a blank line,
// and the given head lines, each with its own line end.
func preplanHeadLines(lines ...string) string {
	return "# Preplan: auth flow\n\n" + strings.Join(lines, "")
}

// preplanPlanAt returns a topic file whose first Plan line, oldPlan, starts at
// byte offset at. A line of "x" fills the space before it. status and plan
// are the lines under the title: plan is empty or a full Plan line with its
// line end. The filler length comes from the file with status "ready for plan"
// and no plan, so a call with another status or plan keeps the same filler.
func preplanPlanAt(at int, status, plan, oldPlan string) string {
	const before = "# Preplan: auth flow\n\n**Status:** ready for plan\n\n"
	filler := strings.Repeat("x", at-len(before)-1) + "\n"
	return preplanHeadLines("**Status:** "+status+"\n", plan) + "\n" + filler + oldPlan
}

// TestPreplanWrite_PlannedPlanLine drives the Plan line write: insert after
// the Status line, replace the first Plan line, the 4096-byte head, a file
// with no Status line, and a Plan line that is the last line with no line end.
// A second identical call gives the same bytes.
func TestPreplanWrite_PlannedPlanLine(t *testing.T) {
	const (
		status  = "**Status:** planned\n"
		started = "\n**Started:** 2026-10-12T12:00:00Z\n"
		plan    = "**Plan:** " + preplanPlanFilePath + "\n"
		oldPlan = "**Plan:** /old/plan.md\n"
		setOld  = "Topic file auth-flow.md. Set the Status line to planned. Old status: ready for plan. "
		inserts = "Inserted the Plan line " + preplanPlanFilePath + " after the Status line."
		sets    = "Set the Plan line to " + preplanPlanFilePath + "."
	)
	for _, tc := range []struct {
		name, before, after, summary string
	}{
		{"a ready file gets a new Plan line after the Status line",
			preplanHeadLines("**Status:** ready for plan\n") + started,
			preplanHeadLines(status, plan) + started,
			setOld + inserts},
		{"the first Plan line is replaced",
			preplanHeadLines("**Status:** ready for plan\n", oldPlan) + started,
			preplanHeadLines(status, plan) + started,
			setOld + sets},
		{"two Plan lines: the second stays and the summary names it",
			preplanHeadLines("**Status:** planned\n", oldPlan, "**Plan:** /older/plan.md\n") + started,
			preplanHeadLines(status, plan, "**Plan:** /older/plan.md\n") + started,
			"Topic file auth-flow.md. Set the Status line to planned. Old status: planned. " + sets + " 1 more Plan line stays in the file."},
		{"three Plan lines: the two after the first stay and the summary counts them",
			preplanHeadLines("**Status:** planned\n", oldPlan, "**Plan:** /older/plan.md\n", "**Plan:** /oldest/plan.md\n") + started,
			preplanHeadLines(status, plan, "**Plan:** /older/plan.md\n", "**Plan:** /oldest/plan.md\n") + started,
			"Topic file auth-flow.md. Set the Status line to planned. Old status: planned. " + sets + " 2 more Plan lines stay in the file."},
		{"a file with no Status line gets Status, then Plan, before Started",
			preplanHeadLines() + "**Started:** 2026-10-12T12:00:00Z\n",
			preplanHeadLines(status, plan) + started,
			"Topic file auth-flow.md. Inserted the Status line planned before the Started line. " + inserts},
		{"a Plan line that is the last line with no line end",
			preplanHeadLines("**Status:** ready for plan\n", "**Plan:** /old/plan.md"),
			preplanHeadLines(status, "**Plan:** "+preplanPlanFilePath),
			setOld + sets},
		{"a Status line that is the last line with no line end",
			"# Preplan: auth flow\n\n**Status:** ready for plan",
			"# Preplan: auth flow\n\n**Status:** planned\n**Plan:** " + preplanPlanFilePath,
			setOld + inserts},
		{"a CR LF file keeps its line ends",
			preplanCRLF(preplanHeadLines("**Status:** ready for plan\n") + started),
			preplanCRLF(preplanHeadLines(status, plan) + started),
			setOld + inserts},
		// The head is the first dashboardPreplanHeadMax bytes. The match needs
		// the whole prefix "**Plan:**" (9 bytes) in the head, so the last start
		// inside is dashboardPreplanHeadMax-9. The Status write comes first and
		// makes the file 7 bytes shorter ("ready for plan" to "planned"), so the
		// starts below are 7 more: dashboardPreplanHeadMax-2 and -1.
		{"a Plan line that starts at the last byte inside the head is replaced",
			preplanPlanAt(dashboardPreplanHeadMax-2, "ready for plan", "", oldPlan),
			preplanPlanAt(dashboardPreplanHeadMax-2, "planned", "", "**Plan:** "+preplanPlanFilePath+"\n"),
			setOld + sets},
		{"a Plan line that starts one byte past the head stays",
			preplanPlanAt(dashboardPreplanHeadMax-1, "ready for plan", "", oldPlan),
			preplanPlanAt(dashboardPreplanHeadMax-1, "planned", plan, oldPlan),
			setOld + inserts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := writePreplanTopic(t, root, "auth-flow.md", tc.before)
			out, err := planSupportCore(root, root, preplanPlannedIn(preplanPlanFilePath))
			if err != nil {
				t.Fatalf("preplan_write: %v", err)
			}
			wantPreplanBytes(t, file, tc.after)
			if want := []string{"Status", "Plan"}; out.Written == nil || !reflect.DeepEqual(*out.Written, want) {
				t.Errorf("Written = %v, want %q", out.Written, want)
			}
			if out.Summary != tc.summary {
				t.Errorf("Summary =\n%q\nwant\n%q", out.Summary, tc.summary)
			}
			if out.Next != preplanWriteNextPlanned {
				t.Errorf("Next = %q, want %q", out.Next, preplanWriteNextPlanned)
			}
			if _, err := planSupportCore(root, root, preplanPlannedIn(preplanPlanFilePath)); err != nil {
				t.Fatalf("second preplan_write: %v", err)
			}
			wantPreplanBytes(t, file, tc.after)
		})
	}
}

// TestPreplanWrite_PlanLineAfterStatusOutsideHead writes a planned file whose
// title line is longer than the head. The new Status line then lands outside
// the head, and the Plan line goes after it by the search of the whole file
// (the fallback of setPlanLine). A second call finds no Status line in the
// head, as for any other status write, so it is not part of this test.
func TestPreplanWrite_PlanLineAfterStatusOutsideHead(t *testing.T) {
	longTitle := "# Preplan: auth flow " + strings.Repeat("x", dashboardPreplanHeadMax)
	root := t.TempDir()
	file := writePreplanTopic(t, root, "auth-flow.md", longTitle+"\n\n## Goal\n")
	out, err := planSupportCore(root, root, preplanPlannedIn(preplanPlanFilePath))
	if err != nil {
		t.Fatalf("preplan_write: %v", err)
	}
	wantPreplanBytes(t, file, longTitle+"\n\n**Status:** planned\n**Plan:** "+preplanPlanFilePath+"\n\n## Goal\n")
	want := "Topic file auth-flow.md. Inserted the Status line planned after the title line. Inserted the Plan line " + preplanPlanFilePath + " after the Status line."
	if out.Summary != want {
		t.Errorf("Summary =\n%q\nwant\n%q", out.Summary, want)
	}
	if want := []string{"Status", "Plan"}; out.Written == nil || !reflect.DeepEqual(*out.Written, want) {
		t.Errorf("Written = %v, want %q", out.Written, want)
	}
}

// TestPreplanWrite_PlanFileErrors drives each bad planFile input of the input
// table: DomainError with a Suggestion, no write, and no error text that holds
// the refused value. A path of exactly preplanPlanFileMaxBytes passes.
func TestPreplanWrite_PlanFileErrors(t *testing.T) {
	longest := "/" + strings.Repeat("a", preplanPlanFileMaxBytes-1)
	tooLong := longest + "b"
	for _, tc := range []struct {
		name string
		in   PlanSupportIn
		want preplanErrWant
	}{
		{"planned with no planFile", preplanPlannedIn(""),
			preplanErrWant{"domain", "preplan_write: planFile is required with topicStatus planned", "Add planFile with the absolute path of the plan file."}},
		{"planFile with the status paused", PlanSupportIn{Action: preplanWriteAction, Topic: "auth flow", TopicStatus: preplanStatusPaused, PlanFile: "/secret/plan.md"},
			preplanErrWant{"domain", "preplan_write: planFile is allowed only with topicStatus planned", "Remove planFile, or set topicStatus to planned."}},
		{"planFile with no status", PlanSupportIn{Action: preplanWriteAction, Topic: "auth flow", PlanFile: "/secret/plan.md"},
			preplanErrWant{"domain", "preplan_write: planFile is allowed only with topicStatus planned", "Remove planFile, or set topicStatus to planned."}},
		{"planFile with section", PlanSupportIn{Action: preplanWriteAction, Topic: "auth flow", Section: "Goal", Content: preplanContentPtr("x"), TopicStatus: preplanStatusPlanned, PlanFile: "/secret/plan.md"},
			preplanErrWant{"domain", "preplan_write: planFile is not allowed with section", "Remove planFile, or send it in a separate call with topicStatus planned."}},
		{"a relative path", preplanPlannedIn("secret/plan.md"),
			preplanErrWant{"domain", "preplan_write: planFile must be an absolute path", "Pass the absolute path of the plan file, for example " + preplanPlanFileExample + "."}},
		{"a path one byte over the limit", preplanPlannedIn(tooLong),
			preplanErrWant{"domain", "preplan_write: planFile has 4097 bytes. The limit is 4096 bytes.", "Pass the absolute path of the plan file, at most 4096 bytes."}},
		{"a line feed in the path", preplanPlannedIn("/secret\nplan.md"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 7", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a tab in the path", preplanPlannedIn("/a\tb"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a NUL in the path", preplanPlannedIn("/a\x00b"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a DEL in the path", preplanPlannedIn("/a\x7fb"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a C1 control character (U+0085) in the path", preplanPlannedIn("/a\u0085b"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a line separator (U+2028) in the path", preplanPlannedIn("/a\u2028b"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		{"a paragraph separator (U+2029) in the path", preplanPlannedIn("/a\u2029b"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 2", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		// The position is a byte offset: "é" takes 2 bytes, so the tab after
		// "/é" is at byte 3, not at rune 2.
		{"a multi-byte character before the control character", preplanPlannedIn("/\u00e9\tb"),
			preplanErrWant{"domain", "preplan_write: planFile holds a control character at byte 3", "Remove each control character, such as a line end, a tab or a line separator, from planFile, for example " + preplanPlanFileExample + "."}},
		// The checks run in a fixed order: the first broken rule is the error.
		{"a relative path over the limit: the relative-path rule wins", preplanPlannedIn(strings.Repeat("a", preplanPlanFileMaxBytes+1)),
			preplanErrWant{"domain", "preplan_write: planFile must be an absolute path", "Pass the absolute path of the plan file, for example " + preplanPlanFileExample + "."}},
		{"a relative path with a control character: the relative-path rule wins", preplanPlannedIn("a\tb"),
			preplanErrWant{"domain", "preplan_write: planFile must be an absolute path", "Pass the absolute path of the plan file, for example " + preplanPlanFileExample + "."}},
		{"a path over the limit with a control character: the limit rule wins", preplanPlannedIn(tooLong[:10] + "\t" + tooLong[10:]),
			preplanErrWant{"domain", "preplan_write: planFile has 4098 bytes. The limit is 4096 bytes.", "Pass the absolute path of the plan file, at most 4096 bytes."}},
		{"planFile with a topicStatus that is not a status: the planFile rule wins", PlanSupportIn{Action: preplanWriteAction, Topic: "auth flow", TopicStatus: "done", PlanFile: "/secret/plan.md"},
			preplanErrWant{"domain", "preplan_write: planFile is allowed only with topicStatus planned", "Remove planFile, or set topicStatus to planned."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noPreplanCheckWrite(t)
			root := t.TempDir()
			file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
			_, err := planSupportCore(root, root, tc.in)
			wantPreplanErr(t, err, tc.want)
			for _, text := range []string{err.Error(), suggestionOf(err)} {
				if tc.in.PlanFile != "" && strings.Contains(text, tc.in.PlanFile) {
					t.Errorf("error text %q holds the refused planFile", text)
				}
			}
			wantPreplanBytes(t, file, preplanWriteSkeleton)
		})
	}
	t.Run("spaces around planFile are trimmed before the check and the write", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		if _, err := planSupportCore(root, root, preplanPlannedIn("  "+preplanPlanFilePath+" \t")); err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "**Plan:** "+preplanPlanFilePath+"\n") {
			t.Errorf("the file lacks the trimmed Plan line:\n%s", got)
		}
	})
	t.Run("the summary shows planFile masked, the file stores it as sent", func(t *testing.T) {
		const secretPlan = "/Users/me/plans/jane.doe@example.com.md"
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		out, err := planSupportCore(root, root, preplanPlannedIn(secretPlan))
		if err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
		if strings.Contains(out.Summary, "jane.doe@example.com") {
			t.Errorf("Summary %q holds the unmasked email address", out.Summary)
		}
		if !strings.Contains(out.Summary, "Inserted the Plan line ") {
			t.Errorf("Summary %q lacks the Plan line note", out.Summary)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "**Plan:** "+secretPlan+"\n") {
			t.Errorf("the file lacks the Plan line as sent:\n%s", got)
		}
	})
	t.Run("invalid UTF-8 is not a control character and passes", func(t *testing.T) {
		root := t.TempDir()
		writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		if _, err := planSupportCore(root, root, preplanPlannedIn("/a\xffb.md")); err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
	})
	t.Run("a path of exactly preplanPlanFileMaxBytes passes", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		if _, err := planSupportCore(root, root, preplanPlannedIn(longest)); err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "**Plan:** "+longest+"\n") {
			t.Errorf("the file lacks the Plan line of %d bytes", len(longest))
		}
	})
}

// TestPreplanWrite_PlanFileNeverOpened sends a planFile in a temp folder that
// does not exist: the write passes, and no file or folder appears there.
func TestPreplanWrite_PlanFileNeverOpened(t *testing.T) {
	root := t.TempDir()
	writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	planFile := filepath.Join(missing, "plan.md")
	if _, err := planSupportCore(root, root, preplanPlannedIn(planFile)); err != nil {
		t.Fatalf("preplan_write: %v", err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lstat(%s) = %v, want not exist: the tool must not create or open planFile", missing, err)
	}
}

// TestPreplanWrite_PlanLineStaysOnLaterWrites checks that a write of another
// status, a section write and a ready write never remove a seeded Plan line,
// and that a ready write leaves a planned file out of readyTopicFiles.
func TestPreplanWrite_PlanLineStaysOnLaterWrites(t *testing.T) {
	const planned = "# Preplan: auth flow\n\n**Status:** planned\n**Plan:** " + preplanPlanFilePath + "\n\n**Started:** 2026-10-12T12:00:00Z\n\n## Goal\n\n## Decisions\n\n| # | Decision | Reason |\n|---|---|---|\n"
	for _, tc := range []struct {
		name string
		in   PlanSupportIn
		want string
	}{
		{"in progress", preplanWriteIn("", "", preplanStatusInProgress), strings.Replace(planned, "planned", "in progress", 1)},
		{"paused", preplanWriteIn("", "", preplanStatusPaused), strings.Replace(planned, "planned", "paused", 1)},
		{"ready for plan", preplanWriteIn("", "", preplanStatusReadyForPlan), strings.Replace(planned, "planned", "ready for plan", 1)},
		{"a section", preplanWriteIn("Goal", "Ship it.", ""), strings.Replace(planned, "## Goal\n\n", "## Goal\n\nShip it.\n\n", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := writePreplanTopic(t, root, "auth-flow.md", planned)
			if _, err := planSupportCore(root, root, tc.in); err != nil {
				t.Fatalf("preplan_write: %v", err)
			}
			wantPreplanBytes(t, file, tc.want)
		})
	}
	t.Run("a ready write omits a planned file from readyTopicFiles", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
		writePreplanTopic(t, root, "done.md", strings.Replace(planned, "# Preplan: auth flow", "# Preplan: done", 1))
		other := writePreplanTopic(t, root, "other.md", strings.Replace(preplanWriteSkeleton, "in progress", preplanStatusReadyForPlan, 1))
		out, err := planSupportCore(root, root, preplanWriteIn("", "", preplanStatusReadyForPlan))
		if err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
		if want := []string{file, other}; out.ReadyTopicFiles == nil || !reflect.DeepEqual(*out.ReadyTopicFiles, want) {
			t.Errorf("ReadyTopicFiles = %v, want %v", out.ReadyTopicFiles, want)
		}
	})
}

// TestPreplanWrite_HeadWritersKeepPlanLine checks that each other writer of
// the head keeps a seeded Plan line: the dashboard status writer, the heading
// repair of preplan_context, and the check line of preplan_check.
func TestPreplanWrite_HeadWritersKeepPlanLine(t *testing.T) {
	const head = "# Preplan: auth flow\n\n**Status:** planned\n**Plan:** " + preplanPlanFilePath + "\n"
	const planLine = "**Plan:** " + preplanPlanFilePath + "\n"
	t.Run("DashboardSetPreplanStatus sets paused", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", head)
		if _, err := DashboardSetPreplanStatus(root, "auth-flow", preplanStatusPaused); err != nil {
			t.Fatalf("DashboardSetPreplanStatus: %v", err)
		}
		wantPreplanBytes(t, file, strings.Replace(head, "planned", "paused", 1))
	})
	t.Run("preplan_context adds a missing heading", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", head)
		if _, err := planSupportCore(root, root, PlanSupportIn{Action: preplanContextAction, Topic: "auth flow"}); err != nil {
			t.Fatalf("preplan_context: %v", err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), head+"\n## Goal\n") {
			t.Errorf("file starts with %q, want the head with the Plan line, a blank line and ## Goal", string(got)[:min(len(got), len(head)+20)])
		}
	})
	t.Run("preplan_check writes its line", func(t *testing.T) {
		setPreplanNow(t, preplanCheckTestNow)
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", head+"\n"+strings.TrimPrefix(preplanWriteSkeleton, "# Preplan: auth flow\n\n**Status:** in progress\n\n**Started:** 2026-10-12T12:00:00Z\n\n"))
		if _, err := planSupportCore(root, root, preplanCheckIn("auth flow", 1, 0, 0)); err != nil {
			t.Fatalf("preplan_check: %v", err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), head+"\n**Guardrail check:** ") {
			t.Errorf("file starts with %q, want the head with the Plan line, a blank line and the check line", string(got)[:min(len(got), len(head)+40)])
		}
		if strings.Count(string(got), planLine) != 1 {
			t.Errorf("the file holds %d Plan lines, want 1", strings.Count(string(got), planLine))
		}
	})
}

// TestPreplanWrite_PlannedTopicCases drives each topic name case of the plan
// skill (Step 7) through preplan_write with topicStatus planned.
func TestPreplanWrite_PlannedTopicCases(t *testing.T) {
	skeleton := func(topic string) string { return preplanSkeletonFor(topic) }
	t.Run("a topic with no file", func(t *testing.T) {
		noPreplanCheckWrite(t)
		root := t.TempDir()
		_, err := planSupportCore(root, root, preplanPlannedIn(preplanPlanFilePath))
		dir := filepath.Join(root, ".sdlc-v2", "preplan")
		wantPreplanErr(t, err, preplanErrWant{"domain", `preplan_write: no topic file for topic "auth flow" in ` + dir, preplanNoFileSuggestion})
		if names := preplanDirNames(t, dir); len(names) != 0 {
			t.Errorf("preplan folder holds %v, want nothing", names)
		}
	})
	t.Run("two files with the same slug", func(t *testing.T) {
		noPreplanCheckWrite(t)
		root := t.TempDir()
		a := writePreplanTopic(t, root, "auth-flow.md", skeleton("auth flow"))
		b := writePreplanTopic(t, root, "2026-10-12-auth-flow.md", skeleton("auth flow"))
		_, err := planSupportCore(root, root, preplanPlannedIn(preplanPlanFilePath))
		dir := filepath.Join(root, ".sdlc-v2", "preplan")
		list := filepath.Base(b) + ", " + filepath.Base(a)
		wantPreplanErr(t, err, preplanErrWant{"data",
			`preplan_write: topic "auth flow" matches 2 topic files in ` + dir + ": " + list,
			"Rename or delete one of: " + list + ". Then run /sdlc:preplan again."})
		wantPreplanBytes(t, a, skeleton("auth flow"))
		wantPreplanBytes(t, b, skeleton("auth flow"))
	})
	t.Run("a topic over 50 characters", func(t *testing.T) {
		noPreplanCheckWrite(t)
		root := t.TempDir()
		in := preplanPlannedIn(preplanPlanFilePath)
		in.Topic = strings.Repeat("a", preplanTopicMaxChars+1)
		_, err := planSupportCore(root, root, in)
		wantPreplanErr(t, err, preplanErrWant{"domain",
			fmt.Sprintf("preplan_write: topic has %d characters, max %d", preplanTopicMaxChars+1, preplanTopicMaxChars),
			preplanTopicLongSuggestion})
	})
	t.Run("a topic whose slug picks another file", func(t *testing.T) {
		root := t.TempDir()
		file := writePreplanTopic(t, root, "auth-flow.md", skeleton("auth flow"))
		in := preplanPlannedIn(preplanPlanFilePath)
		in.Topic = "Auth  Flow!"
		out, err := planSupportCore(root, root, in)
		if err != nil {
			t.Fatalf("preplan_write: %v", err)
		}
		if out.PreplanFile != file {
			t.Errorf("PreplanFile = %q, want %q", out.PreplanFile, file)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "**Status:** planned\n**Plan:** "+preplanPlanFilePath+"\n") {
			t.Errorf("file lacks the planned head:\n%s", got)
		}
	})
}

// TestPreplanWriteAcceptsResearchNote pins that rules P4 to P6 and P9 accept
// the text that the preplan skill writes after a research run: the
// `Research:` note in a Reason cell, before a kept or dropped note, and the
// `Research paused:` and `Research gaps:` bullets. It also pins that the
// decisions-table rule of the structure check still parses the row, because the
// note sits inside the cell.
func TestPreplanWriteAcceptsResearchNote(t *testing.T) {
	const path = ".sdlc-v2/research/2026-12-20-vendor-limit.md"
	decisions := "| # | Decision | Reason |\n|---|---|---|\n" +
		"| 1 | Use the vendor batch API | Limit is 100 per call. Research: " + path + ". |\n" +
		"| 2 | Poll every minute | Research: " + path + ". Kept with warning: g1. |\n" +
		"| 3 | Dropped: Push every second | Research: " + path + ". Dropped by: g2. |\n\n" +
		"Smallest cut: #1, #2."
	paused := "- Research paused: " + path + ", topic \"vendor limit\".\n- Research gaps: 2 in " + path + "."

	root := t.TempDir()
	file := writePreplanTopic(t, root, "auth-flow.md", preplanWriteSkeleton)
	for _, in := range []PlanSupportIn{
		preplanWriteIn("Open questions", paused, ""),
		preplanWriteIn("Decisions", decisions, ""),
	} {
		if _, err := planSupportCore(root, root, in); err != nil {
			t.Fatalf("preplan_write section %q: %v, want success", in.Section, err)
		}
	}

	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Research: " + path + ". Kept with warning: g1. |",
		"Research: " + path + ". Dropped by: g2. |",
		"- Research paused: " + path + ", topic \"vendor limit\".\n",
		"- Research gaps: 2 in " + path + ".\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("topic file lacks %q after the writes:\n%s", want, got)
		}
	}
	for _, f := range preplanStructureFindings(got) {
		if f.Rule == preplanRuleDecisionsTable {
			t.Errorf("structure finding %+v: the note in a Reason cell must keep the row at 3 cells", f)
		}
	}
}
