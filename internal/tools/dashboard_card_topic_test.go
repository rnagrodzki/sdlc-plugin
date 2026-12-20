package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

// cardTopicName is the topic that most topic card tests read, and
// cardTopicFileName is the name of its file.
const (
	cardTopicName     = "login code"
	cardTopicFileName = "2026-12-12-login-code.md"
)

// cardTopicStarted is the Started line of cardTopicBody.
const cardTopicStarted = "**Started:** 2026-12-12T09:02:00Z\n"

// cardSubjectSuggestion is the Suggestion of the both-set and none-set errors.
const cardSubjectSuggestion = "Send runId for a ship, execute or plan run, topic for a preplan topic, or research for a research file."

// cardTopicNext is the Next text of a topic card for a client that shows no
// card view.
const cardTopicNext = "This client shows no card. Print the text field in the chat unchanged, in a code block. Call dashboard_card again at the next card point of this topic."

// cardTopicSnapshotNote ends Next when the call sent final and snapshot.
const cardTopicSnapshotNote = " snapshot was ignored because final is true."

// cardTopicBody returns a topic file with the given status and cardTopicStarted.
// Each section has content, with 2 pass proposals, 1 kept proposal and 1 open
// question. A body in over replaces the body of that section.
func cardTopicBody(status string, over map[string]string) string {
	bodies := map[string]string{preplanDecisionsSection: formatRows(
		"| 1 | pick A | because |",
		"| 2 | pick B | Kept with warning: x breaks y |",
		"| 3 | pick C | because |",
	)}
	maps.Copy(bodies, over)
	text := strings.Replace(preplanTopicWithBodies(bodies), "**Status:** in progress\n", "**Status:** "+status+"\n\n"+cardTopicStarted, 1)
	return "# Preplan: " + cardTopicName + "\n\n" + text + "## Open questions\n\n- Which port?\n"
}

// cardTopicOf writes content as the file of cardTopicName under a new root and
// returns the card of it for a client with no card. The test fails when the
// card reads the dashboard server status.
func cardTopicOf(t *testing.T, content string, in DashboardCardIn) DashboardCardTopicOut {
	t.Helper()
	root := t.TempDir()
	writePreplanTopic(t, root, cardTopicFileName, content)
	cardTopicNoServer(t)
	in.Topic = cardTopicName
	out, err := dashboardCardTopic(root, false, in)
	if err != nil {
		t.Fatalf("dashboardCardTopic: %v", err)
	}
	return out
}

// cardTopicNoServer fails the test when the card reads the server status.
func cardTopicNoServer(t *testing.T) {
	t.Helper()
	swapPreplanSeam(t, &dashboardCardServerStatus, func() (dashboard.Result, error) {
		t.Error("the topic card read the dashboard server status")
		return dashboard.Result{}, nil
	})
}

// cardSectionStatuses returns the status of each section of out, in order. It
// fails the test when the names are not preplanSections.
func cardSectionStatuses(t *testing.T, out DashboardCardTopicOut) []string {
	t.Helper()
	names, statuses := []string{}, []string{}
	for _, s := range out.Sections {
		names, statuses = append(names, s.Name), append(statuses, s.Status)
	}
	if !reflect.DeepEqual(names, preplanSections) {
		t.Errorf("section names = %q, want %q", names, preplanSections)
	}
	return statuses
}

// wantCardText fails the test when the text block of out has no line.
func wantCardText(t *testing.T, out DashboardCardTopicOut, lines ...string) {
	t.Helper()
	have := strings.Split(out.Text, "\n")
	for _, want := range lines {
		if !slices.Contains(have, want) {
			t.Errorf("text has no line %q:\n%s", want, out.Text)
		}
	}
}

// TestDashboardCard_Subject covers the rows of the input table over the
// registered tool: exactly one of runId, topic and research, where a blank or whitespace
// value counts as not sent.
func TestDashboardCard_Subject(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardShipID, cardShipState())
	writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(preplanStatusInProgress, nil))
	both := cardErrText("domain", `use exactly one of runId, topic, research: runId, topic`, cardSubjectSuggestion)
	none := cardErrText("domain", "runId, topic or research is required", cardSubjectSuggestion)
	for _, tc := range []struct {
		name string
		args map[string]any
		kind string // kind of the card, "" for an error
		text string // whole text of the error
	}{
		{"runId only", map[string]any{"runId": cardShipID}, "ship", ""},
		{"runId, blank topic", map[string]any{"runId": cardShipID, "topic": " \t"}, "ship", ""},
		{"topic only", map[string]any{"topic": cardTopicName}, "preplan", ""},
		{"topic, blank runId", map[string]any{"runId": "  ", "topic": cardTopicName}, "preplan", ""},
		{"both", map[string]any{"runId": cardShipID, "topic": cardTopicName}, "", both},
		{"none", map[string]any{}, "", none},
		{"both blank", map[string]any{"runId": " ", "topic": "\n"}, "", none},
		{"final and snapshot with no subject", map[string]any{"final": true, "snapshot": true}, "", none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, text := callRegisteredDashboardCard(t, tc.args)
			if tc.kind == "" {
				if !res.IsError || text != tc.text || res.StructuredContent != nil {
					t.Errorf("isError %v, structuredContent %v, text =\n%s\nwant\n%s", res.IsError, res.StructuredContent, text, tc.text)
				}
				return
			}
			if res.IsError {
				t.Fatalf("isError = true:\n%s", text)
			}
			if got := cardStructured(t, res)["kind"]; got != tc.kind {
				t.Errorf("kind = %v, want %s", got, tc.kind)
			}
		})
	}
}

// TestDashboardCard_Topic pins the whole structuredContent of a topic in each
// status, over the registered tool with a client that shows the card. The
// DeepEqual also proves that the result has no field of a run.
func TestDashboardCard_Topic(t *testing.T) {
	for _, status := range PreplanStatuses {
		t.Run(status, func(t *testing.T) {
			root := cardRepo(t)
			t.Setenv(t3.EnvThreadID, "")
			writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(status, nil))
			res, text := callDashboardCardOn(t, connectDashboardCardWith(t, mcpAppsClient()), map[string]any{"topic": "  " + cardTopicName + " ", "final": true})
			if res.IsError {
				t.Fatalf("isError = true:\n%s", text)
			}
			sections := []any{}
			for _, name := range preplanSections {
				sections = append(sections, map[string]any{"name": name, "status": "filled"})
			}
			want := map[string]any{
				"summary":       "preplan topic login code is " + status + ".",
				"kind":          "preplan",
				"topic":         cardTopicName,
				"topicFile":     cardTopicFileName,
				"status":        status,
				"final":         true,
				"startedAt":     "2026-12-12T09:02:00Z",
				"sections":      sections,
				"proposals":     map[string]any{"pass": float64(2), "kept": float64(1), "dropped": float64(0)},
				"openQuestions": float64(1),
				"next":          "Card shows topic login code (" + status + "). Continue the current step.",
			}
			if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
				t.Errorf("structuredContent =\n%#v\nwant\n%#v", got, want)
			}
		})
	}
}

// TestDashboardCard_TopicTextGolden pins the text block of a topic in progress
// with a Plan line and Working notes, for a client with no card. The golden file holds the block with one trailing
// newline.
func TestDashboardCard_TopicTextGolden(t *testing.T) {
	body := cardTopicBody(preplanStatusInProgress, map[string]string{
		preplanFlowsSection: "", preplanContractsSection: "",
	})
	out := cardTopicOf(t, cardTopicWithNotes(cardTopicWithPlan(body, "/Users/me/.claude/plans/2026-12-20-login.md"),
		"- idea: login with a code", "- draft: #1 send the code by mail"), DashboardCardIn{})
	golden, err := os.ReadFile(filepath.Join("testdata", "dashboard_card_text_topic.golden"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got := out.Text + "\n"; got != string(golden) {
		t.Errorf("text =\n%s\nwant golden\n%s", got, golden)
	}
	if out.Next != cardTopicNext {
		t.Errorf("Next = %q, want %q", out.Next, cardTopicNext)
	}
}

// TestDashboardCard_TopicRenderedText pins the whole Markdown result of a topic
// for a client with no card: it reads only this text. Zero open questions stays
// in it as 0.
func TestDashboardCard_TopicRenderedText(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writePreplanTopic(t, root, cardTopicFileName, strings.Split(cardTopicBody(preplanStatusPaused, nil), "## Open questions")[0])
	res, text := callRegisteredDashboardCard(t, map[string]any{"topic": cardTopicName})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	block := "PREPLAN  [paused]\nlogin code\nStarted:   2026-12-12T09:02:00Z\nFile:      " + cardTopicFileName + "\n\n" +
		"SECTIONS                                8 of 8 filled\n[########]\n"
	sections := ""
	for i, name := range preplanSections {
		block += fmt.Sprintf("  [x] %-22sfilled\n", name)
		sections += fmt.Sprintf("\n## sections[%d]\n- name: %s\n- status: filled\n", i, name)
	}
	block += "\nPROPOSALS        pass 2, kept with warning 1, dropped 0\nOPEN QUESTIONS   none"
	want := "# dashboard_card — ok\n\n**Next:** " + cardTopicNext + "\n\n" +
		"## Summary\npreplan topic login code is paused.\n\n" +
		"## Fields\n- kind: preplan\n- topic: login code\n- topicFile: " + cardTopicFileName + "\n- status: paused\n- final: false\n" +
		"- startedAt: 2026-12-12T09:02:00Z\n- openQuestions: 0\n- text:\n```\n" + block + "\n```\n" +
		sections + "\n## proposals\n- pass: 2\n- kept: 1\n- dropped: 0\n"
	if text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
}

// TestDashboardCard_TopicClientT3 calls the registered tool in a T3 thread with
// a client that announces no extension: the topic has no thread check, and the
// result has no text field.
func TestDashboardCard_TopicClientT3(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "thread-b")
	writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(preplanStatusPaused, nil)+"t3ThreadId: thread-a\n")
	res, text := callRegisteredDashboardCard(t, map[string]any{"topic": cardTopicName})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	got := cardStructured(t, res)
	if _, ok := got["text"]; ok || got["next"] != "Card shows topic login code (paused). Continue the current step." {
		t.Errorf("structuredContent = %v, want the card next and no text", got)
	}
}

// TestDashboardCard_TopicSections has one case for each place of the empty
// sections: next goes on the first empty section of a topic in progress only.
func TestDashboardCard_TopicSections(t *testing.T) {
	const f, n, e = "filled", "next", "empty"
	allEmpty := map[string]string{}
	for _, name := range preplanSections {
		allEmpty[name] = ""
	}
	allEmpty[preplanDecisionsSection] = preplanDecisionsHeader
	first, last := preplanSections[0], preplanSections[len(preplanSections)-1]
	noFinalEOL := func(over map[string]string) string {
		return strings.TrimRight(strings.Split(cardTopicBody(preplanStatusInProgress, over), "## Open questions")[0], "\n")
	}
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"first section empty", cardTopicBody(preplanStatusInProgress, map[string]string{first: ""}), []string{n, f, f, f, f, f, f, f}},
		{"last section empty", cardTopicBody(preplanStatusInProgress, map[string]string{last: preplanDecisionsHeader}), []string{f, f, f, f, f, f, f, n}},
		{"none empty", cardTopicBody(preplanStatusInProgress, nil), []string{f, f, f, f, f, f, f, f}},
		{"all empty", cardTopicBody(preplanStatusInProgress, allEmpty), []string{n, e, e, e, e, e, e, e}},
		{"all empty, ready for plan", cardTopicBody(preplanStatusReadyForPlan, allEmpty), []string{e, e, e, e, e, e, e, e}},
		{"one empty, paused", cardTopicBody(preplanStatusPaused, map[string]string{first: ""}), []string{e, f, f, f, f, f, f, f}},
		{"last section with no final line end", noFinalEOL(nil), []string{f, f, f, f, f, f, f, f}},
		{"empty last section with no final line end", noFinalEOL(map[string]string{last: ""}), []string{f, f, f, f, f, f, f, n}},
		{"no section heading", "**Status:** in progress\n", []string{n, e, e, e, e, e, e, e}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cardSectionStatuses(t, cardTopicOf(t, tc.content, DashboardCardIn{})); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("sections = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDashboardCard_TopicOpenFence reads a topic whose open code fence hides
// the Contracts and Decisions headings: both sections are not read, the counts
// are absent, and the last sentence of summary is the warning.
func TestDashboardCard_TopicOpenFence(t *testing.T) {
	out := cardTopicOf(t, cardTopicBody(preplanStatusInProgress, map[string]string{
		preplanGoalSection: "", preplanFlowsSection: "```\ncode\n",
	}), DashboardCardIn{})
	want := []string{"next", "filled", "filled", "filled", "filled", "filled", "not read", "not read"}
	if got := cardSectionStatuses(t, out); !reflect.DeepEqual(got, want) {
		t.Errorf("sections = %q, want %q", got, want)
	}
	if out.Proposals != nil || out.OpenQuestions != nil {
		t.Errorf("proposals = %v, openQuestions = %v, want both absent", out.Proposals, out.OpenQuestions)
	}
	if want := "preplan topic login code is in progress. " + preplanOpenFenceWarning("```"); out.Summary != want {
		t.Errorf("Summary = %q, want %q", out.Summary, want)
	}
	wantCardText(t, out,
		"SECTIONS                                5 of 8 filled",
		"[>#####??]",
		"  [?] Contracts             not read",
		"  [?] Decisions             not read",
		"PROPOSALS        not read",
		"OPEN QUESTIONS   not read")
}

// TestDashboardCard_TopicStatus covers each Status line that gives unknown, and
// the last place in the file head that still gives its value.
func TestDashboardCard_TopicStatus(t *testing.T) {
	const prefix, line = "# Preplan: login code\n", "**Status:** paused"
	for _, tc := range []struct{ name, content, want string }{
		{"no Status line", prefix + "\n" + cardTopicStarted, "unknown"},
		{"another Status value", prefix + "**Status:** done\n", "unknown"},
		{"empty Status value", prefix + "**Status:**\n", "unknown"},
		{"a CRLF line", prefix + line + "\r\n", "paused"},
		{"ends at byte dashboardPreplanHeadMax", prefix + preplanFiller(dashboardPreplanHeadMax-len(prefix)-len(line)) + line + "\n", "paused"},
		{"starts at byte dashboardPreplanHeadMax", prefix + preplanFiller(dashboardPreplanHeadMax-len(prefix)) + line + "\n", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := cardTopicOf(t, tc.content, DashboardCardIn{})
			if out.Status != tc.want {
				t.Errorf("Status = %q, want %q", out.Status, tc.want)
			}
			if want := "preplan topic login code is " + tc.want + "."; out.Summary != want {
				t.Errorf("Summary = %q, want %q", out.Summary, want)
			}
			wantCardText(t, out, "PREPLAN  ["+tc.want+"]")
		})
	}
}

// TestDashboardCard_TopicStartedAt covers the Started line: absent or not a
// time gives no startedAt, and an offset time gives UTC.
func TestDashboardCard_TopicStartedAt(t *testing.T) {
	for _, tc := range []struct{ name, line, want, text string }{
		{"no Started line", "", "", "Started:   not recorded"},
		{"not a time", "**Started:** yesterday\n", "", "Started:   not recorded"},
		{"offset time", "**Started:** 2026-12-12T11:02:00+02:00\n", "2026-12-12T09:02:00Z", "Started:   2026-12-12T09:02:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := cardTopicOf(t, strings.Replace(cardTopicBody(preplanStatusPaused, nil), cardTopicStarted, tc.line, 1), DashboardCardIn{})
			if out.StartedAt != tc.want {
				t.Errorf("StartedAt = %q, want %q", out.StartedAt, tc.want)
			}
			wantCardText(t, out, tc.text)
		})
	}
}

// TestDashboardCard_TopicNoOpenQuestions checks that zero open questions is a
// real count, not an absent value.
func TestDashboardCard_TopicNoOpenQuestions(t *testing.T) {
	content := strings.Split(cardTopicBody(preplanStatusPaused, nil), "## Open questions")[0]
	out := cardTopicOf(t, content, DashboardCardIn{})
	if out.OpenQuestions == nil || *out.OpenQuestions != 0 {
		t.Errorf("OpenQuestions = %v, want 0", out.OpenQuestions)
	}
	wantCardText(t, out, "OPEN QUESTIONS   none")
}

// TestDashboardCard_TopicDecisionsUnreadable checks that a Decisions table that
// breaks the format gives no proposal counts, while the section has content.
func TestDashboardCard_TopicDecisionsUnreadable(t *testing.T) {
	out := cardTopicOf(t, cardTopicBody(preplanStatusPaused, map[string]string{
		preplanDecisionsSection: preplanDecisionsHeader + "| x | no number | because |\n",
	}), DashboardCardIn{})
	if out.Proposals != nil || out.OpenQuestions == nil || *out.OpenQuestions != 1 {
		t.Errorf("proposals = %v, openQuestions = %v, want absent and 1", out.Proposals, out.OpenQuestions)
	}
	wantCardText(t, out, "PROPOSALS        not read", "  [x] Decisions             filled")
}

// TestDashboardCard_TopicFinalWins covers final and snapshot for both clients.
func TestDashboardCard_TopicFinalWins(t *testing.T) {
	root := t.TempDir()
	writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(preplanStatusPaused, nil))
	for _, showsView := range []bool{true, false} {
		for _, tc := range []struct {
			name            string
			final, snapshot bool
			wantSnapshot    bool
			wantNote        string
		}{
			{"final and snapshot", true, true, false, cardTopicSnapshotNote},
			{"snapshot", false, true, true, ""},
			{"final", true, false, false, ""},
		} {
			t.Run(fmt.Sprintf("%s, view %v", tc.name, showsView), func(t *testing.T) {
				out, err := dashboardCardTopic(root, showsView, DashboardCardIn{Topic: cardTopicName, Final: tc.final, Snapshot: tc.snapshot})
				if err != nil {
					t.Fatalf("dashboardCardTopic: %v", err)
				}
				next := cardTopicNext
				if showsView {
					next = "Card shows topic login code (paused). Continue the current step."
				}
				if out.Final != tc.final || out.Snapshot != tc.wantSnapshot || out.Next != next+tc.wantNote {
					t.Errorf("final %v, snapshot %v, next %q, want %v, %v, %q", out.Final, out.Snapshot, out.Next, tc.final, tc.wantSnapshot, next+tc.wantNote)
				}
			})
		}
	}
}

// TestDashboardCard_TopicNameLimit reads a topic of preplanTopicMaxChars
// characters, then refuses one character more.
func TestDashboardCard_TopicNameLimit(t *testing.T) {
	root := t.TempDir()
	atLimit := strings.Repeat("a", preplanTopicMaxChars)
	writePreplanTopic(t, root, atLimit+".md", cardTopicBody(preplanStatusPaused, nil))
	out, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: atLimit})
	if err != nil || out.Topic != atLimit {
		t.Fatalf("topic = %q, err = %v, want the card of the topic at the limit", out.Topic, err)
	}
	_, err = dashboardCardTopic(root, true, DashboardCardIn{Topic: atLimit + "a"})
	wantPreplanErr(t, err, preplanErrWant{"domain",
		fmt.Sprintf("dashboard_card: topic has %d characters, max %d", preplanTopicMaxChars+1, preplanTopicMaxChars), preplanTopicLongSuggestion})
}

// TestDashboardCard_TopicFileLimit reads a topic file of dashboardDeleteReadMax
// bytes, then refuses one byte more.
func TestDashboardCard_TopicFileLimit(t *testing.T) {
	const head = "**Status:** paused\n"
	root := t.TempDir()
	file := writePreplanTopic(t, root, cardTopicFileName, head+preplanFiller(dashboardDeleteReadMax-len(head)))
	if out, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: cardTopicName}); err != nil || out.Status != preplanStatusPaused {
		t.Fatalf("status = %q, err = %v, want the card of the file at the limit", out.Status, err)
	}
	writeFile(t, file, head+preplanFiller(dashboardDeleteReadMax+1-len(head)))
	_, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: cardTopicName})
	wantPreplanErr(t, err, preplanErrWant{"data",
		fmt.Sprintf("dashboard_card: %s is %d bytes, more than the %d bytes (%s) that dashboard_card reads", file, dashboardDeleteReadMax+1, dashboardDeleteReadMax, dashboardDeleteReadMaxText),
		"Make the topic file smaller than " + dashboardDeleteReadMaxText + " by hand, then call dashboard_card again."})
}

// cardTopicLookup is one file state of TestDashboardCard_TopicLookupParity.
// setup makes the state in the preplan folder dir, which does not exist yet.
type cardTopicLookup struct {
	name, topic string
	setup       func(t *testing.T, dir string)
	class       string // error class of both tools
	end         string // end of the Suggestion of the card
	cause       error  // error that both tools wrap, nil when the state has no OS error
}

// cardTopicAt returns a setup that makes the preplan folder and calls put with
// the path of the topic file of cardTopicName.
func cardTopicAt(put func(t *testing.T, file string)) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, cardTopicFileName))
	}
}

// cardTopicLookups has one case for each refused file state of the lookup
// table. A seam case injects one state that both tools read.
var cardTopicLookups = []cardTopicLookup{
	{"bad topic name", "???", cardTopicAt(summaryWrite("x\n")), "domain", preplanTopicASCIISuggestion, nil},
	{"topic with a line break", "login\ncode", cardTopicAt(summaryWrite("x\n")), "domain", preplanTopicLineSuggestion, nil},
	{"no preplan folder", cardTopicName, func(*testing.T, string) {}, "domain", dashboardCardNoTopicSuggestion, nil},
	{"no file", cardTopicName, cardTopicAt(func(*testing.T, string) {}), "domain", dashboardCardNoTopicSuggestion, nil},
	{"live link", cardTopicName, cardTopicAt(summaryLink(true)), "domain", ", then call dashboard_card again.", nil},
	{"dangling link", cardTopicName, cardTopicAt(summaryLink(false)), "domain", preplanTopicRerun, nil},
	{"folder at the file path", cardTopicName, cardTopicAt(summaryFolder), "domain", preplanTopicRerun, nil},
	{"pipe", cardTopicName, cardTopicAt(summaryLstatMode(fs.ModeNamedPipe | 0o644)), "domain", preplanTopicRerun, nil},
	{"device", cardTopicName, cardTopicAt(summaryLstatMode(fs.ModeDevice | 0o644)), "domain", preplanTopicRerun, nil},
	{"two files", cardTopicName, cardTopicAt(func(t *testing.T, file string) {
		writeFile(t, file, "x\n")
		writeFile(t, filepath.Join(filepath.Dir(file), "login-code.md"), "x\n")
	}), "data", "Then run /sdlc:preplan again.", nil},
	{"file over the size limit", cardTopicName, cardTopicAt(func(t *testing.T, file string) {
		writeFile(t, file, preplanFiller(dashboardDeleteReadMax+1))
	}), "data", ", then call dashboard_card again.", nil},
	{"broken folder link", cardTopicName, func(t *testing.T, dir string) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), dir); err != nil {
			t.Fatal(err)
		}
	}, "infra", "/gone", nil},
	{"folder with no read permission", cardTopicName, func(t *testing.T, dir string) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory modes")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o300); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}, "infra", "Then run /sdlc:preplan again.", fs.ErrPermission},
	{"folder with too many names", cardTopicName, cardTopicAt(func(t *testing.T, file string) {
		swapPreplanSeam(t, &preplanDirMax, 1)
		writeFile(t, file, "x\n")
		writeFile(t, filepath.Join(filepath.Dir(file), "other.md"), "x\n")
	}), "infra", "Then run /sdlc:preplan again.", nil},
	{"failed Lstat", cardTopicName, cardTopicAt(summaryLstatError), "infra", ", then call dashboard_card again.", errInjectedPreplanLstat},
	{"failed read", cardTopicName, cardTopicAt(summaryReadError), "infra", ", then call dashboard_card again.", errInjectedPreplanRead},
	{"file that went away after the list", cardTopicName, cardTopicAt(func(t *testing.T, file string) {
		writeFile(t, file, "x\n")
		swapPreplanSeam(t, &preplanReadFile, func(string) ([]byte, error) { return nil, fs.ErrNotExist })
	}), "domain", dashboardCardNoTopicSuggestion, fs.ErrNotExist},
}

// TestDashboardCard_TopicLookupParity runs each refused file state through the
// card and preplan_check. Both give the same class and cause, and the same message except
// for the action name. The Suggestion differs only in the retry text and in the
// text for a missing file. Neither call writes.
func TestDashboardCard_TopicLookupParity(t *testing.T) {
	for _, tc := range cardTopicLookups {
		t.Run(tc.name, func(t *testing.T) {
			noPreplanCheckWrite(t)
			root := t.TempDir()
			tc.setup(t, preplanDir(root))
			_, cardErr := dashboardCardTopic(root, true, DashboardCardIn{Topic: tc.topic})
			_, checkErr := planSupportCore(root, root, preplanCheckIn(tc.topic, 1, 0, 0))
			if cardErr == nil || checkErr == nil {
				t.Fatalf("card err = %v, preplan_check err = %v, want two errors", cardErr, checkErr)
			}
			if card, check := errorClassOf(cardErr), errorClassOf(checkErr); card != tc.class || check != tc.class {
				t.Errorf("class: card %q, preplan_check %q, want %q", card, check, tc.class)
			}
			if tc.cause != nil && (!errors.Is(cardErr, tc.cause) || !errors.Is(checkErr, tc.cause)) {
				t.Errorf("card err = %v, preplan_check err = %v, want both to wrap the cause %v of this state", cardErr, checkErr, tc.cause)
			}
			if !strings.HasPrefix(cardErr.Error(), "dashboard_card: ") {
				t.Errorf("card message = %q, want the prefix dashboard_card:", cardErr)
			}
			if got := strings.ReplaceAll(cardErr.Error(), "dashboard_card", "preplan_check"); got != checkErr.Error() {
				t.Errorf("card message = %q, want %q", got, checkErr)
			}
			suggestion := suggestionOf(cardErr)
			if !strings.HasSuffix(suggestion, tc.end) {
				t.Errorf("card Suggestion = %q, want the end %q", suggestion, tc.end)
			}
			want := strings.ReplaceAll(suggestionOf(checkErr), "call preplan_check again", "call dashboard_card again")
			if tc.end == dashboardCardNoTopicSuggestion {
				want = "Run /sdlc:preplan with this topic to create its file, or pass the topic of an existing file."
			}
			if suggestion != want {
				t.Errorf("card Suggestion = %q, want %q", suggestion, want)
			}
		})
	}
}

// TestDashboardCard_TopicLookupNoHeadLines covers the file state that
// preplan_check refuses and the card shows: no Status line and no Started line.
func TestDashboardCard_TopicLookupNoHeadLines(t *testing.T) {
	root := t.TempDir()
	const content = "# Preplan: login code\n\n## Goal\n\ntext\n"
	file := writePreplanTopic(t, root, cardTopicFileName, content)
	out, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: cardTopicName})
	if err != nil || out.Status != "unknown" || out.StartedAt != "" {
		t.Errorf("status %q, startedAt %q, err %v, want unknown, none and no error", out.Status, out.StartedAt, err)
	}
	if want := "preplan topic login code is unknown."; out.Summary != want {
		t.Errorf("Summary = %q, want %q with no warning", out.Summary, want)
	}
	if _, err := planSupportCore(root, root, preplanCheckIn(cardTopicName, 1, 0, 0)); errorClassOf(err) != "data" {
		t.Errorf("preplan_check err = %v, want a DataError", err)
	}
	wantPreplanBytes(t, file, content)
}

// TestDashboardCard_TopicLookupOpenFence compares the warning text of the card
// with the one of preplan_check for the same file.
func TestDashboardCard_TopicLookupOpenFence(t *testing.T) {
	root := t.TempDir()
	writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(preplanStatusInProgress, map[string]string{preplanFlowsSection: "~~~~\ncode\n"}))
	out, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: cardTopicName})
	if err != nil {
		t.Fatalf("dashboardCardTopic: %v", err)
	}
	check, err := planSupportCore(root, root, preplanCheckIn(cardTopicName, 1, 0, 0))
	if err != nil {
		t.Fatalf("preplan_check: %v", err)
	}
	warning := strings.TrimPrefix(out.Summary, "preplan topic login code is in progress. ")
	if warning != preplanOpenFenceWarning("~~~~") || !strings.Contains(check.Summary, warning) {
		t.Errorf("card warning = %q, want the one in the preplan_check summary %q", warning, check.Summary)
	}
}

// TestDashboardCard_TopicCountsMatchDashboard compares the counts of the card
// with the dashboard row of the same file.
func TestDashboardCard_TopicCountsMatchDashboard(t *testing.T) {
	for name, text := range map[string]string{
		"kept and dropped proposals": summaryTopic(nil),
		"distinct counts":            summaryTopic(map[string]string{preplanDecisionsSection: summaryDistinctDecisions}),
		"no open questions":          strings.Replace(summaryTopic(nil), summaryTestOpenQuestions, "", 1),
		"Decisions not readable":     summaryTopic(map[string]string{preplanDecisionsSection: preplanDecisionsHeader + "| x | no number | because |\n"}),
		"open fence":                 summaryTopic(map[string]string{preplanFlowsSection: "```\ncode\n"}),
	} {
		t.Run(name, func(t *testing.T) {
			row, warnings, file := summaryRun(t, summaryWrite(text))
			if len(warnings) != 0 {
				t.Fatalf("dashboard warnings = %q, want none", warnings)
			}
			root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
			out, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: "auth flow"})
			if err != nil {
				t.Fatalf("dashboardCardTopic: %v", err)
			}
			if unread := slices.Contains(row.Unread, "proposals"); unread != (out.Proposals == nil) {
				t.Errorf("proposals = %v, dashboard unread = %v", out.Proposals, row.Unread)
			} else if p := out.Proposals; p != nil && (p.Pass+p.Kept != row.Live || p.Kept != row.Kept || p.Dropped != row.Dropped) {
				t.Errorf("proposals = %+v, dashboard live %d, kept %d, dropped %d", *p, row.Live, row.Kept, row.Dropped)
			}
			if unread := slices.Contains(row.Unread, "openQuestions"); unread != (out.OpenQuestions == nil) {
				t.Errorf("openQuestions = %v, dashboard unread = %v", out.OpenQuestions, row.Unread)
			} else if q := out.OpenQuestions; q != nil && *q != row.OpenQuestions {
				t.Errorf("openQuestions = %d, dashboard %d", *q, row.OpenQuestions)
			}
		})
	}
}

// TestDashboardCard_TopicWritesNoFile calls the registered tool for a topic and
// for a topic with no file: the bytes, the time and the mode of the topic file
// stay, and no file is added.
func TestDashboardCard_TopicWritesNoFile(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	content := cardTopicBody(preplanStatusInProgress, map[string]string{preplanFlowsSection: "```\nopen\n"})
	file := writePreplanTopic(t, root, cardTopicFileName, content)
	if err := os.Chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	before := cardTree(t, root)
	if res, text := callRegisteredDashboardCard(t, map[string]any{"topic": cardTopicName}); res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	if res, _ := callRegisteredDashboardCard(t, map[string]any{"topic": "other topic"}); !res.IsError {
		t.Error("isError = false for a topic with no file, want an error")
	}
	if after := cardTree(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed:\nbefore %v\nafter  %v", before, after)
	}
	wantPreplanBytes(t, file, content)
	after, err := os.Lstat(file)
	if err != nil || after.Mode() != info.Mode() || !after.ModTime().Equal(info.ModTime()) {
		t.Errorf("topic file = %v (err %v), want mode %v and time %v", after, err, info.Mode(), info.ModTime())
	}
}

// TestDashboardCard_TopicReadsMainWorktree runs the registered tool in a linked
// worktree that holds another file of the same topic: the card shows the topic
// file of the main worktree.
func TestDashboardCard_TopicReadsMainWorktree(t *testing.T) {
	mainRoot := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeFile(t, filepath.Join(mainRoot, "README.md"), "x\n")
	runGit(t, mainRoot, "add", "README.md")
	runGit(t, mainRoot, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "init")
	writePreplanTopic(t, mainRoot, cardTopicFileName, cardTopicBody(preplanStatusReadyForPlan, nil))
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, mainRoot, "worktree", "add", "-q", "-b", "feat/x", linked)
	writePreplanTopic(t, linked, "login-code.md", cardTopicBody(preplanStatusPaused, nil))
	t.Chdir(linked)

	res, text := callRegisteredDashboardCard(t, map[string]any{"topic": cardTopicName})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	got := cardStructured(t, res)
	if got["topicFile"] != cardTopicFileName || got["status"] != preplanStatusReadyForPlan {
		t.Errorf("topicFile = %v, status = %v, want the topic file of the main worktree", got["topicFile"], got["status"])
	}
}

// TestDashboardCard_TopicErrorCause checks that a failed read keeps its cause.
func TestDashboardCard_TopicErrorCause(t *testing.T) {
	root := t.TempDir()
	cardTopicAt(summaryReadError)(t, preplanDir(root))
	if _, err := dashboardCardTopic(root, true, DashboardCardIn{Topic: cardTopicName}); !errors.Is(err, errInjectedPreplanRead) {
		t.Errorf("err = %v, want it to wrap the read error", err)
	}
}

// TestDashboardCard_TopicTagNumbers compares the numbers that the field
// descriptions of the topic output state with the constants that the code uses.
// A struct tag cannot hold a constant.
func TestDashboardCard_TopicTagNumbers(t *testing.T) {
	for _, tc := range []struct {
		typ         reflect.Type
		field, want string
	}{
		{reflect.TypeFor[DashboardCardTopicOut](), "Status", fmt.Sprintf("the first %d bytes of the file", dashboardPreplanHeadMax)},
		{reflect.TypeFor[DashboardCardTopicOut](), "Sections", fmt.Sprintf("The %d skeleton sections", len(preplanSections))},
		{reflect.TypeFor[DashboardCardTopicOut](), "WorkingNotes", fmt.Sprintf("Up to %d Working notes", dashboardCardWorkingNotesMax)},
		{reflect.TypeFor[DashboardCardTopicOut](), "WorkingNotesLeft", fmt.Sprintf("after the first %d.", dashboardCardWorkingNotesMax)},
		{reflect.TypeFor[DashboardCardTopicOut](), "WorkingNotesLeft", fmt.Sprintf("holds %d notes or fewer", dashboardCardWorkingNotesMax)},
		{reflect.TypeFor[DashboardCardWorkingNote](), "Text", fmt.Sprintf("cut at %d bytes", dashboardCardWorkingNoteMaxText)},
		{reflect.TypeFor[DashboardCardWorkingNote](), "Text", fmt.Sprintf("toward the %d", dashboardCardWorkingNoteMaxText)},
		{reflect.TypeFor[DashboardCardTopicOut](), "PlanFile", fmt.Sprintf("cut at %d bytes", preplanPlanFileMaxBytes)},
	} {
		t.Run(tc.typ.Name()+"."+tc.field+" "+tc.want, func(t *testing.T) {
			f, ok := tc.typ.FieldByName(tc.field)
			if !ok {
				t.Fatalf("%s has no field %s", tc.typ.Name(), tc.field)
			}
			if got := f.Tag.Get("jsonschema_description"); !strings.Contains(got, tc.want) {
				t.Errorf("description of %s = %q, want it to hold %q", tc.field, got, tc.want)
			}
		})
	}
}

// TestPreplanHandTypedLists compares the tag lists and status lists that struct
// tags and tool descriptions type by hand with the constants that the code
// uses. A struct tag and a const description cannot hold a slice, so each
// list is pinned here: a new tag or status fails this test until the text
// names it.
func TestPreplanHandTypedLists(t *testing.T) {
	tag := func(typ reflect.Type, field string) string {
		t.Helper()
		f, ok := typ.FieldByName(field)
		if !ok {
			t.Fatalf("%s has no field %s", typ.Name(), field)
		}
		return f.Tag.Get("jsonschema_description")
	}
	texts := map[string]string{
		"PlanSupportIn.Content":        tag(reflect.TypeFor[PlanSupportIn](), "Content"),
		"DashboardCardWorkingNote.Tag": tag(reflect.TypeFor[DashboardCardWorkingNote](), "Tag"),
		"P13 Suggestion":               preplanRuleSuggestion("P13"),
		"PlanSupportIn.TopicStatus":    tag(reflect.TypeFor[PlanSupportIn](), "TopicStatus"),
		"DashboardCardTopicOut.Status": tag(reflect.TypeFor[DashboardCardTopicOut](), "Status"),
		"dashboard_card description":   dashboardCardDescription,
		"topicStatus Suggestion":       preplanStatusList(),
	}
	for _, name := range []string{"PlanSupportIn.Content", "DashboardCardWorkingNote.Tag", "P13 Suggestion"} {
		for _, wn := range preplanWorkingNotesTags {
			want := wn
			if name == "DashboardCardWorkingNote.Tag" {
				want = strings.TrimSuffix(wn, ":")
			}
			if !strings.Contains(texts[name], want) {
				t.Errorf("%s = %q, want it to name the tag %q", name, texts[name], want)
			}
		}
	}
	for _, name := range []string{"PlanSupportIn.TopicStatus", "DashboardCardTopicOut.Status", "dashboard_card description", "topicStatus Suggestion"} {
		for _, st := range PreplanStatuses {
			if !strings.Contains(texts[name], st) {
				t.Errorf("%s = %q, want it to name the status %q", name, texts[name], st)
			}
		}
	}
	for _, want := range []string{
		fmt.Sprintf("at most %d notes", dashboardCardWorkingNotesMax),
		fmt.Sprintf("cut at %d bytes", dashboardCardWorkingNoteMaxText),
		fmt.Sprintf("cut at %d bytes", preplanPlanFileMaxBytes),
	} {
		if !strings.Contains(dashboardCardDescription, want) {
			t.Errorf("dashboard_card description lacks %q", want)
		}
	}
}

// cardTopicWithPlan returns content with a Plan line under its Status line.
func cardTopicWithPlan(content, plan string) string {
	return strings.Replace(content, "\n\n"+cardTopicStarted, "\n**Plan:** "+plan+"\n\n"+cardTopicStarted, 1)
}

// cardTopicWithNotes returns content with a Working notes section of lines.
// The section goes where preplan_write puts it: before ## Open questions, after
// Decisions. Content with no Open questions section gets it at the end.
func cardTopicWithNotes(content string, lines ...string) string {
	section := "## Working notes\n\n" + strings.Join(lines, "\n") + "\n\n"
	if i := strings.Index(content, "## Open questions"); i >= 0 {
		return content[:i] + section + content[i:]
	}
	return content + "\n" + section
}

// TestDashboardCard_TopicPlanFile covers the Plan line: the path is masked and
// cut, and a file with no line, or one with no path, gives no planFile.
func TestDashboardCard_TopicPlanFile(t *testing.T) {
	const plan = "/Users/me/.claude/plans/2026-12-20-login.md"
	body := cardTopicBody(preplanStatusPlanned, nil)
	for _, tc := range []struct{ name, content, want string }{
		{"a Plan line", cardTopicWithPlan(body, plan), plan},
		{"a CRLF line", cardTopicWithPlan(body, plan+"\r"), plan},
		{"no Plan line", body, ""},
		{"a Plan line with no path", cardTopicWithPlan(body, ""), ""},
		{"a token in the path", cardTopicWithPlan(body, "/plans/Bearer abcdefghijklmnop0123456789.md"), "/plans/Bearer [REDACTED]"},
		{"a long path inside the head", cardTopicWithPlan(body, strings.Repeat("a", 3000)), strings.Repeat("a", 3000)},
		{"two Plan lines: the first one wins", cardTopicWithPlan(cardTopicWithPlan(body, "/first.md"), "/second.md"), "/first.md"},
		{"a Plan line that starts past the head", strings.Replace(cardTopicWithPlan(body, plan), "**Plan:** ", strings.Repeat("x", dashboardPreplanHeadMax)+"\n**Plan:** ", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := cardTopicOf(t, tc.content, DashboardCardIn{})
			if out.PlanFile != tc.want {
				t.Errorf("PlanFile = %q, want %q", out.PlanFile, tc.want)
			}
			if tc.want == "" {
				if strings.Contains(out.Text, "Plan:") {
					t.Errorf("text has a Plan line with no planFile:\n%s", out.Text)
				}
				return
			}
			if line := "Plan:      " + tc.want; !strings.Contains(out.Text, line) {
				t.Errorf("text has no line %q:\n%s", line, out.Text)
			}
		})
	}
}

// TestDashboardCardCut pins the cut: a text of exactly the cap stays whole, one
// byte more is cut on a rune boundary and ends with the marker, and the result
// is never over the cap. Invalid UTF-8 never panics, and the cut falls before a
// byte that starts a rune. The planFile read cannot reach the cap, because the
// head of the file is shorter, so the cut is pinned here for it too.
func TestDashboardCardCut(t *testing.T) {
	const marker = dashboardCardCutMarker
	for _, limit := range []int{dashboardCardWorkingNoteMaxText, preplanPlanFileMaxBytes} {
		room := limit - len(marker) // bytes before the marker
		for _, tc := range []struct{ name, in, want string }{
			{"exactly the cap", strings.Repeat("a", limit), strings.Repeat("a", limit)},
			{"one byte more", strings.Repeat("a", limit+1), strings.Repeat("a", room) + marker},
			{"a multi-byte character at the cut", strings.Repeat("a", room-1) + "é" + "bbb", strings.Repeat("a", room-1) + marker},
			{"a multi-byte character ends at the cut", strings.Repeat("a", room-2) + "é" + "bbbbbb", strings.Repeat("a", room-2) + "é" + marker},
			{"an invalid byte at the cut", strings.Repeat("a", room) + "\xff\xfe" + "bbb", strings.Repeat("a", room) + marker},
			{"stray continuation bytes at the cut", strings.Repeat("a", room) + "\x80\x80" + "bbb", strings.Repeat("a", room-1) + marker},
			{"a lead byte with no continuation before the cut", strings.Repeat("a", room-1) + "\xe2" + "bbbb", strings.Repeat("a", room-1) + "\xe2" + marker},
			{"only continuation bytes", strings.Repeat("\x80", limit+1), marker},
		} {
			t.Run(fmt.Sprintf("limit %d, %s", limit, tc.name), func(t *testing.T) {
				got := dashboardCardCut(tc.in, limit)
				if got != tc.want || len(got) > limit {
					t.Errorf("got %d bytes %q, want %d bytes %q", len(got), got, len(tc.want), tc.want)
				}
				if utf8.ValidString(tc.in) && !utf8.ValidString(got) {
					t.Errorf("valid input gave invalid UTF-8 %q", got)
				}
			})
		}
	}
}

// TestDashboardCard_TopicWorkingNotes covers the reader of the Working notes
// section: file order, tags, an unknown tag, the cap on the count and the cap
// on the text, with masking before the cut.
func TestDashboardCard_TopicWorkingNotes(t *testing.T) {
	body := cardTopicBody(preplanStatusInProgress, nil)
	t.Run("tags and order", func(t *testing.T) {
		out := cardTopicOf(t, cardTopicWithNotes(body, "- idea: login with a code", "", "- finding: the mail is slow", "- draft: #1 send the code", "- check in progress: pass 1", "- no tag here"), DashboardCardIn{})
		want := []DashboardCardWorkingNote{
			{"idea", "login with a code"}, {"finding", "the mail is slow"}, {"draft", "#1 send the code"},
			{"check in progress", "pass 1"}, {"note", "no tag here"},
		}
		if !reflect.DeepEqual(out.WorkingNotes, want) {
			t.Errorf("WorkingNotes = %#v, want %#v", out.WorkingNotes, want)
		}
		if out.WorkingNotesLeft != 0 {
			t.Errorf("WorkingNotesLeft = %d, want 0", out.WorkingNotesLeft)
		}
		wantCardText(t, out, "WORKING NOTES    5", "  idea              login with a code", "  draft             #1 send the code",
			"  check in progress pass 1", "  note              no tag here")
	})
	t.Run("no section", func(t *testing.T) {
		out := cardTopicOf(t, body, DashboardCardIn{})
		if out.WorkingNotes != nil || out.WorkingNotesLeft != 0 || strings.Contains(out.Text, "WORKING NOTES") {
			t.Errorf("notes = %#v, left = %d, text:\n%s", out.WorkingNotes, out.WorkingNotesLeft, out.Text)
		}
	})
	t.Run("count cap", func(t *testing.T) {
		for _, tc := range []struct{ n, wantShown, wantLeft int }{
			{1, 1, 0},
			{dashboardCardWorkingNotesMax - 1, dashboardCardWorkingNotesMax - 1, 0},
			{dashboardCardWorkingNotesMax, dashboardCardWorkingNotesMax, 0},
			{dashboardCardWorkingNotesMax + 1, dashboardCardWorkingNotesMax, 1},
			{dashboardCardWorkingNotesMax + 2, dashboardCardWorkingNotesMax, 2},
			{dashboardCardWorkingNotesMax + 30, dashboardCardWorkingNotesMax, 30},
		} {
			t.Run(fmt.Sprintf("%d notes", tc.n), func(t *testing.T) {
				out := cardTopicOf(t, cardTopicWithNotes(body, cardNoteLines(tc.n)...), DashboardCardIn{})
				if len(out.WorkingNotes) != tc.wantShown || out.WorkingNotesLeft != tc.wantLeft {
					t.Fatalf("shown %d, left %d, want %d, %d", len(out.WorkingNotes), out.WorkingNotesLeft, tc.wantShown, tc.wantLeft)
				}
				if last := out.WorkingNotes[len(out.WorkingNotes)-1].Text; last != fmt.Sprintf("n%d", tc.wantShown-1) {
					t.Errorf("last shown note = %q, want file order", last)
				}
				wantCardText(t, out, fmt.Sprintf("WORKING NOTES    %d", tc.n))
				tail := fmt.Sprintf("  … %d more", tc.wantLeft)
				if has := slices.Contains(strings.Split(out.Text, "\n"), tail); has != (tc.wantLeft > 0) {
					t.Errorf("tail line %q present = %v, want %v:\n%s", tail, has, tc.wantLeft > 0, out.Text)
				}
			})
		}
	})
	t.Run("text cap", func(t *testing.T) {
		const limit = dashboardCardWorkingNoteMaxText
		for _, tc := range []struct{ name, text, want string }{
			{"exactly the cap", strings.Repeat("a", limit), strings.Repeat("a", limit)},
			{"one byte more", strings.Repeat("a", limit+1), strings.Repeat("a", limit-len("…")) + "…"},
			{"a multi-byte character at the cut", strings.Repeat("a", limit-len("…")-1) + "é" + "bbb", strings.Repeat("a", limit-len("…")-1) + "…"},
			{"invalid UTF-8 at the cut", strings.Repeat("a", limit-len("…")) + "\xff\xfe" + "bbb", strings.Repeat("a", limit-len("…")) + "…"},
			{"a token", "Bearer abcdefghijklmnop0123456789", "Bearer [REDACTED]"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out := cardTopicOf(t, cardTopicWithNotes(body, "- idea: "+tc.text), DashboardCardIn{})
				if len(out.WorkingNotes) != 1 || out.WorkingNotes[0].Text != tc.want {
					t.Errorf("notes = %#v, want text %q", out.WorkingNotes, tc.want)
				}
			})
		}
	})
	t.Run("damaged lines", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			lines []string
			want  []DashboardCardWorkingNote
		}{
			{"CR LF line ends", []string{"- idea: a\r", "- finding: b\r"},
				[]DashboardCardWorkingNote{{"idea", "a"}, {"finding", "b"}}},
			{"an indented bullet keeps its tag", []string{"   - draft: c"},
				[]DashboardCardWorkingNote{{"draft", "c"}}},
			{"a line with no bullet keeps its tag", []string{"idea: d"},
				[]DashboardCardWorkingNote{{"idea", "d"}}},
			{"a line with no bullet and no tag is a note", []string{"plain text"},
				[]DashboardCardWorkingNote{{"note", "plain text"}}},
			{"a tag with no text gives an empty text", []string{"- idea:", "- finding:   "},
				[]DashboardCardWorkingNote{{"idea", ""}, {"finding", ""}}},
			// A fence that opens inside the section and never closes hides
			// each heading after it, so the section runs to the end of the
			// file and each line in the fence counts as a note.
			{"an unclosed code fence in the section", []string{"- idea: e", "```", "- finding: f"},
				[]DashboardCardWorkingNote{{"idea", "e"}, {"note", "```"}, {"finding", "f"}, {"note", "## Open questions"}, {"note", "Which port?"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out := cardTopicOf(t, cardTopicWithNotes(body, tc.lines...), DashboardCardIn{})
				if !reflect.DeepEqual(out.WorkingNotes, tc.want) {
					t.Errorf("WorkingNotes = %#v, want %#v", out.WorkingNotes, tc.want)
				}
			})
		}
	})
	t.Run("a section in a code fence", func(t *testing.T) {
		out := cardTopicOf(t, body+"\n```\n## Working notes\n\n- idea: hidden\n", DashboardCardIn{})
		if out.WorkingNotes != nil {
			t.Errorf("WorkingNotes = %#v, want none", out.WorkingNotes)
		}
	})
}

// cardNoteLines returns n Working notes lines, "- idea: n0" to "- idea: n<n-1>".
func cardNoteLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("- idea: n%d", i)
	}
	return lines
}

// TestDashboardCard_TopicRegisteredPlanAndNotes calls the registered tool for
// a topic with a Plan line and Working notes, with a client that shows no card.
// It pins the whole structuredContent and the whole text block of the filled
// fields planFile, workingNotes and workingNotesLeft. The absent form of the
// three fields is pinned by TestDashboardCard_Topic.
func TestDashboardCard_TopicRegisteredPlanAndNotes(t *testing.T) {
	const plan = "/Users/me/.claude/plans/2026-12-20-login.md"
	for _, tc := range []struct {
		name  string
		notes int
		left  int
	}{
		{"notes under the cap", 3, 0},
		{"notes past the cap", dashboardCardWorkingNotesMax + 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := cardRepo(t)
			t.Setenv(t3.EnvThreadID, "")
			writePreplanTopic(t, root, cardTopicFileName, cardTopicWithNotes(cardTopicWithPlan(cardTopicBody(preplanStatusPlanned, nil), plan), cardNoteLines(tc.notes)...))
			res, text := callRegisteredDashboardCard(t, map[string]any{"topic": cardTopicName})
			if res.IsError {
				t.Fatalf("isError = true:\n%s", text)
			}

			shown := min(tc.notes, dashboardCardWorkingNotesMax)
			notes, sections := []any{}, []any{}
			block := "PREPLAN  [planned]\nlogin code\nStarted:   2026-12-12T09:02:00Z\nFile:      " + cardTopicFileName + "\nPlan:      " + plan + "\n\n" +
				"SECTIONS                                8 of 8 filled\n[########]\n"
			for _, name := range preplanSections {
				sections = append(sections, map[string]any{"name": name, "status": "filled"})
				block += fmt.Sprintf("  [x] %-22sfilled\n", name)
			}
			block += fmt.Sprintf("\nPROPOSALS        pass 2, kept with warning 1, dropped 0\nOPEN QUESTIONS   1\nWORKING NOTES    %d\n", tc.notes)
			for i := range shown {
				notes = append(notes, map[string]any{"tag": "idea", "text": fmt.Sprintf("n%d", i)})
				block += fmt.Sprintf("  idea              n%d\n", i)
			}
			want := map[string]any{
				"summary":       "preplan topic login code is planned.",
				"kind":          "preplan",
				"topic":         cardTopicName,
				"topicFile":     cardTopicFileName,
				"status":        "planned",
				"final":         false,
				"startedAt":     "2026-12-12T09:02:00Z",
				"planFile":      plan,
				"sections":      sections,
				"proposals":     map[string]any{"pass": float64(2), "kept": float64(1), "dropped": float64(0)},
				"openQuestions": float64(1),
				"workingNotes":  notes,
				"next":          cardTopicNext,
			}
			if tc.left > 0 {
				want["workingNotesLeft"] = float64(tc.left)
				block += fmt.Sprintf("  … %d more\n", tc.left)
			}
			block = strings.TrimSuffix(block, "\n")
			want["text"] = block
			if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
				t.Errorf("structuredContent =\n%#v\nwant\n%#v", got, want)
			}

			// The rendered text of the same result holds each filled field.
			for _, line := range []string{"\n- planFile: " + plan + "\n", "\n```\n" + block + "\n```\n"} {
				if !strings.Contains(text, line) {
					t.Errorf("rendered text has no %q:\n%s", line, text)
				}
			}
			left := strings.Contains(text, "\n- workingNotesLeft: "+fmt.Sprint(tc.left)+"\n")
			if left != (tc.left > 0) {
				t.Errorf("rendered text has workingNotesLeft line = %v, want %v:\n%s", left, tc.left > 0, text)
			}
			for i := range shown {
				if line := fmt.Sprintf("\n## workingNotes[%d]\n- tag: idea\n- text: n%d\n", i, i); !strings.Contains(text, line) {
					t.Errorf("rendered text has no %q:\n%s", line, text)
				}
			}
		})
	}
}
