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
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

const (
	cardResearchTopic    = "vector databases"
	cardResearchFileName = "2026-12-20-vector-databases.md"
)

// cardResearchBody returns a research file with the given header values, three
// Sub-questions rows (answered, gap, open) and two Sources rows.
func cardResearchBody(status, started, validation string) string {
	return "# Research: " + cardResearchTopic + "\n\n" +
		"**Status:** " + status + "\n\n" +
		"**Started:** " + started + "\n\n" +
		"**Caller:** user\n\n" +
		"**Validation:** " + validation + "\n\n" +
		"## Question\n\nWhat is a vector database?\n\n" +
		"## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n" +
		"| Q1 | what is it | web | done |\n| Q2 | who makes it | web | done |\n| Q3 | what does it cost | web | open |\n\n" +
		"## Findings\n\n### Q1\n\n- It stores vectors [S1]\n\n### Q2\n\nGap: no maker named\n\n" +
		"## Sources\n\n| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n" +
		"| S1 | Doc | https://example.com/a | web | 2026 | Q1 |\n| S2 | Doc | https://example.com/b | web | 2026 | Q1 |\n\n" +
		"## Search log\n\n| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n\n" +
		"## Answer\n\n## Open questions\n"
}

// cardResearchDir returns the research folder of root.
func cardResearchDir(root string) string {
	return filepath.Join(root, ".sdlc-v2", "research")
}

// cardResearchWrite writes content as the research file name of root and
// returns its path.
func cardResearchWrite(t *testing.T, root, name, content string) string {
	t.Helper()
	file := filepath.Join(cardResearchDir(root), name)
	writeFile(t, file, content)
	return file
}

// cardResearchOf writes content as the file of cardResearchTopic under a new
// root and returns the card of it for a client with no card.
func cardResearchOf(t *testing.T, content string, in DashboardCardIn) DashboardCardResearchOut {
	t.Helper()
	root := t.TempDir()
	cardResearchWrite(t, root, cardResearchFileName, content)
	cardTopicNoServer(t)
	in.Research = cardResearchTopic
	out, err := dashboardCardResearch(root, false, in)
	if err != nil {
		t.Fatalf("dashboardCardResearch: %v", err)
	}
	return out
}

func TestDashboardCardResearchSubject(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	cardResearchWrite(t, root, cardResearchFileName, cardResearchBody("in progress", "2026-12-20T13:57:00Z", "not checked"))
	writePreplanTopic(t, root, cardTopicFileName, cardTopicBody(preplanStatusInProgress, nil))
	for _, tc := range []struct {
		name string
		args map[string]any
		kind string // kind of the card, "" for an error
		text string // whole text of the error
	}{
		{"research only", map[string]any{"research": cardResearchTopic}, "research", ""},
		{"research, blank runId and topic", map[string]any{"runId": " ", "topic": "\t", "research": cardResearchTopic}, "research", ""},
		{"research and topic", map[string]any{"topic": cardTopicName, "research": cardResearchTopic},
			"", cardErrText("domain", "use exactly one of runId, topic, research: topic, research", cardSubjectSuggestion)},
		{"research and runId", map[string]any{"runId": cardShipID, "research": cardResearchTopic},
			"", cardErrText("domain", "use exactly one of runId, topic, research: runId, research", cardSubjectSuggestion)},
		{"all three", map[string]any{"runId": cardShipID, "topic": cardTopicName, "research": cardResearchTopic},
			"", cardErrText("domain", "use exactly one of runId, topic, research: runId, topic, research", cardSubjectSuggestion)},
		{"blank research only", map[string]any{"research": "  "},
			"", cardErrText("domain", "runId, topic or research is required", cardSubjectSuggestion)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, text := callRegisteredDashboardCard(t, tc.args)
			if tc.kind == "" {
				if !res.IsError || text != tc.text || res.StructuredContent != nil {
					t.Errorf("isError %v, structuredContent %v, text =\n%s\nwant\n%s", res.IsError, res.StructuredContent, text, tc.text)
				}
				for _, value := range []string{cardShipID, cardTopicName, cardResearchTopic} {
					if strings.Contains(text, value) {
						t.Errorf("error text holds the value %q, want field names only", value)
					}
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

func TestDashboardCardResearchInputLimit(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("a", preplanTopicMaxChars)
	cardResearchWrite(t, root, "2026-12-20-"+long+".md", cardResearchBody("in progress", "2026-12-20T13:57:00Z", "not checked"))

	if _, err := dashboardCardResearch(root, true, DashboardCardIn{Research: long}); err != nil {
		t.Errorf("%d characters: %v, want a card", preplanTopicMaxChars, err)
	}
	_, err := dashboardCardResearch(root, true, DashboardCardIn{Research: long + "a"})
	if errorClassOf(err) != "domain" {
		t.Fatalf("%d characters: err = %v, want a DomainError", preplanTopicMaxChars+1, err)
	}
	_, want := preplanSlug(dashboardCardToolName, long+"a")
	if err.Error() != want.Error() {
		t.Errorf("message = %q, want the message of preplanSlug %q", err, want)
	}
	if got := suggestionOf(err); got != "Send the topic of a research file: 1 to 50 characters with a letter or digit." {
		t.Errorf("Suggestion = %q", got)
	}
	if researchMaxFileBytes != 8<<20 || dashboardDeleteReadMax != researchMaxFileBytes {
		t.Errorf("the card limit must stay 8 MiB, the same as the topic card")
	}
}

func TestDashboardCardResearchCountsAndFields(t *testing.T) {
	out := cardResearchOf(t, cardResearchBody("polishing", "2026-12-20T13:57:00Z", "not checked"), DashboardCardIn{Final: true, Snapshot: true})
	want := DashboardCardResearchCounts{Answered: 1, Gap: 1, Open: 1}
	if out.SubQuestions != want {
		t.Errorf("subQuestions = %+v, want %+v", out.SubQuestions, want)
	}
	if out.Sources != 2 {
		t.Errorf("sources = %d, want 2", out.Sources)
	}
	for field, pair := range map[string][2]string{
		"kind": {out.Kind, "research"}, "topic": {out.Topic, cardResearchTopic}, "researchFile": {out.ResearchFile, cardResearchFileName},
		"status": {out.Status, "polishing"}, "startedAt": {out.StartedAt, "2026-12-20T13:57:00Z"}, "validation": {out.Validation, "not checked"},
		"summary": {out.Summary, "research topic vector databases is polishing."},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", field, pair[0], pair[1])
		}
	}
	if !out.Final || out.Snapshot {
		t.Errorf("final %v, snapshot %v, want final and no snapshot: final wins", out.Final, out.Snapshot)
	}
	if !strings.HasSuffix(out.Next, cardTopicSnapshotNote) || out.Resume != "" {
		t.Errorf("next = %q, resume = %q, want the snapshot note and no resume", out.Next, out.Resume)
	}
}

// TestDashboardCardResearchSourcesOutsideSection counts only the rows of the
// Sources table: a table in another section and a fenced row count for nothing.
func TestDashboardCardResearchSourcesOutsideSection(t *testing.T) {
	body := cardResearchBody("in progress", "2026-12-20T13:57:00Z", "not checked") +
		"\n| S9 | other | table | web | 2026 | Q1 |\n\n## Sources\n\n```\n| S8 | fenced | row | web | 2026 | Q1 |\n```\n"
	if out := cardResearchOf(t, body, DashboardCardIn{}); out.Sources != 2 {
		t.Errorf("sources = %d, want 2", out.Sources)
	}
}

func TestDashboardCardResearchResume(t *testing.T) {
	for _, status := range ResearchStatuses {
		t.Run(status, func(t *testing.T) {
			out := cardResearchOf(t, cardResearchBody(status, "2026-12-20T13:57:00Z", "not checked"), DashboardCardIn{})
			want := ""
			if status == "paused" {
				want = `/sdlc:research --topic "vector databases"`
			}
			if out.Resume != want {
				t.Errorf("resume = %q, want %q", out.Resume, want)
			}
			if has := strings.Contains(out.Text, "Resume:"); has != (want != "") {
				t.Errorf("text has a Resume line = %v, want %v:\n%s", has, want != "", out.Text)
			}
		})
	}
}

func TestDashboardCardResearchNoHeadLines(t *testing.T) {
	out := cardResearchOf(t, "# Research: vector databases\n\n## Question\n\ntext\n", DashboardCardIn{})
	if out.Status != "unknown" || out.StartedAt != "" || out.Validation != "" || out.Summary != "research topic vector databases is unknown." {
		t.Errorf("status %q, startedAt %q, validation %q, summary %q, want unknown, none, none and no warning", out.Status, out.StartedAt, out.Validation, out.Summary)
	}
}

// TestDashboardCardResearchHeadMask passes the card row of the copy rule: each
// value that the card copies from the head goes through items.MaskLine.
func TestDashboardCardResearchHeadMask(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	for _, tc := range []struct {
		name, value string
		check       func(t *testing.T, got string)
	}{
		{"600 runes", strings.Repeat("a", 600), func(t *testing.T, got string) {
			if n := utf8.RuneCountInString(got); n != 500 || !strings.HasSuffix(got, "…") {
				t.Errorf("%d runes, ends with the cut marker %v, want 500 and true", n, strings.HasSuffix(got, "…"))
			}
		}},
		{"multi-byte character at rune 499", strings.Repeat("a", 498) + "é" + strings.Repeat("a", 200), func(t *testing.T, got string) {
			if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 500 {
				t.Errorf("valid %v, %d runes, want valid UTF-8 and 500 runes", utf8.ValidString(got), utf8.RuneCountInString(got))
			}
		}},
		{"token", "see " + token, func(t *testing.T, got string) {
			if strings.Contains(got, token) || !strings.HasPrefix(got, "see ") {
				t.Errorf("got %q, want the token masked", got)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := cardResearchOf(t, cardResearchBody(tc.value, tc.value, tc.value), DashboardCardIn{})
			t.Run("status", func(t *testing.T) { tc.check(t, out.Status) })
			t.Run("startedAt", func(t *testing.T) { tc.check(t, out.StartedAt) })
			t.Run("validation", func(t *testing.T) { tc.check(t, out.Validation) })
			if out.Topic != cardResearchTopic {
				t.Errorf("topic = %q, want it unchanged", out.Topic)
			}
		})
	}
}

func TestDashboardCardResearchText(t *testing.T) {
	out := cardResearchOf(t, cardResearchBody("paused", "2026-12-20T13:57:00Z", "not checked"), DashboardCardIn{})
	golden, err := os.ReadFile(filepath.Join("testdata", "dashboard_card_text_research.golden"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got := out.Text + "\n"; got != string(golden) {
		t.Errorf("text =\n%s\nwant golden\n%s", got, golden)
	}
	if out.Next != dashboardCardResearchNoView {
		t.Errorf("next = %q, want %q", out.Next, dashboardCardResearchNoView)
	}
}

func TestDashboardCardResearchWithView(t *testing.T) {
	root := t.TempDir()
	cardResearchWrite(t, root, cardResearchFileName, cardResearchBody("in progress", "2026-12-20T13:57:00Z", "not checked"))
	out, err := dashboardCardResearch(root, true, DashboardCardIn{Research: " " + cardResearchTopic + " "})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "" || out.Topic != cardResearchTopic || out.Next != "Card shows research vector databases (in progress). Continue the current step." {
		t.Errorf("text %q, topic %q, next %q", out.Text, out.Topic, out.Next)
	}
}

func TestDashboardCardResearchWritesNothing(t *testing.T) {
	root := t.TempDir()
	body := cardResearchBody("paused", "2026-12-20T13:57:00Z", "not checked")
	file := cardResearchWrite(t, root, cardResearchFileName, body)
	before, _ := os.ReadDir(cardResearchDir(root))
	if _, err := dashboardCardResearch(root, false, DashboardCardIn{Research: cardResearchTopic}); err != nil {
		t.Fatal(err)
	}
	wantPreplanBytes(t, file, body)
	if after, _ := os.ReadDir(cardResearchDir(root)); len(after) != len(before) {
		t.Errorf("folder holds %d names, want %d", len(after), len(before))
	}
	empty := t.TempDir()
	if _, err := dashboardCardResearch(empty, false, DashboardCardIn{Research: cardResearchTopic}); errorClassOf(err) != "domain" {
		t.Errorf("err = %v, want a DomainError", err)
	}
	if _, err := os.Stat(cardResearchDir(empty)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the card created the research folder: %v", err)
	}
}

// cardResearchParityCase is one input state of TestDashboardCardResearchParity.
// Each setup makes the state in the folder of its card: the preplan folder for
// the topic card, the research folder for the research card.
type cardResearchParityCase struct {
	name     string
	topic    func(t *testing.T, dir string)
	research func(t *testing.T, dir string)
	class    string // error class of both cards, "" for a card
}

// cardResearchAt returns a setup that makes the folder and calls put with the
// path of the research file of the topic login code.
func cardResearchAt(put func(t *testing.T, file string)) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, cardTopicFileName))
	}
}

const cardResearchLoginBody = "# Research: login code\n\n**Status:** in progress\n\n**Started:** 2026-12-12T09:02:00Z\n\n## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n"

// TestDashboardCardResearchParity sends each input state of the parity table to
// the topic card and the research card. Both give the same class and the same
// warning text. The state with two files is the one difference: a fresh
// research file adds a suffix on purpose, so the research card reads the newest
// file (TestDashboardCardResearchTwoFiles).
func TestDashboardCardResearchParity(t *testing.T) {
	for _, tc := range []cardResearchParityCase{
		{"no file", cardTopicAt(func(*testing.T, string) {}), cardResearchAt(func(*testing.T, string) {}), "domain"},
		{"no folder", func(*testing.T, string) {}, func(*testing.T, string) {}, "domain"},
		{"path is a folder", cardTopicAt(summaryFolder), cardResearchAt(summaryFolder), "domain"},
		{"path is a link", cardTopicAt(summaryLink(true)), cardResearchAt(func(t *testing.T, file string) {
			target := filepath.Join(t.TempDir(), "target.md")
			writeFile(t, target, cardResearchLoginBody)
			if err := os.Symlink(target, file); err != nil {
				t.Fatal(err)
			}
		}), "domain"},
		{"file over 8 MiB", cardTopicAt(func(t *testing.T, file string) {
			writeFile(t, file, preplanFiller(dashboardDeleteReadMax+1))
		}), cardResearchAt(func(t *testing.T, file string) {
			writeFile(t, file, preplanFiller(researchMaxFileBytes+1))
		}), "data"},
		{"wrong shape", cardTopicAt(summaryWrite("# Preplan: login code\n\n## Goal\n\ntext\n")),
			cardResearchAt(summaryWrite("# Research: login code\n\n## Question\n\ntext\n")), ""},
		{"code fence open at the end", cardTopicAt(summaryWrite("# Preplan: login code\n\n**Status:** in progress\n\n**Started:** 2026-12-12T09:02:00Z\n\n## Goal\n\n~~~~\ncode\n")),
			cardResearchAt(summaryWrite("# Research: login code\n\n**Status:** in progress\n\n**Started:** 2026-12-12T09:02:00Z\n\n## Findings\n\n~~~~\ncode\n")), ""},
		{"read failure", cardTopicAt(summaryReadError), cardResearchAt(func(t *testing.T, file string) {
			writeFile(t, file, cardResearchLoginBody)
			researchTestReadFile(t, func(string) ([]byte, error) { return nil, errInjectedPreplanRead })
		}), "infra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			topicRoot, researchRoot := t.TempDir(), t.TempDir()
			tc.topic(t, preplanDir(topicRoot))
			tc.research(t, cardResearchDir(researchRoot))
			topicOut, topicErr := dashboardCardTopic(topicRoot, true, DashboardCardIn{Topic: cardTopicName})
			researchOut, researchErr := dashboardCardResearch(researchRoot, true, DashboardCardIn{Research: cardTopicName})
			if tc.class != "" {
				if got, want := errorClassOf(researchErr), errorClassOf(topicErr); got != tc.class || want != tc.class {
					t.Fatalf("class: research %q (%v), topic %q (%v), want %q", got, researchErr, want, topicErr, tc.class)
				}
				if tc.class == "infra" && !errors.Is(researchErr, errInjectedPreplanRead) {
					t.Errorf("research err = %v, want it to wrap the injected cause", researchErr)
				}
				return
			}
			if topicErr != nil || researchErr != nil {
				t.Fatalf("topic err = %v, research err = %v, want two cards", topicErr, researchErr)
			}
			if tc.name == "wrong shape" && (topicOut.Status != "unknown" || researchOut.Status != "unknown") {
				t.Errorf("status: topic %q, research %q, want unknown for both", topicOut.Status, researchOut.Status)
			}
			warning := func(summary string) string {
				_, w, _ := strings.Cut(summary, ". ")
				return w
			}
			if got, want := warning(researchOut.Summary), warning(topicOut.Summary); got != want {
				t.Errorf("warning: research %q, topic %q, want the same text", got, want)
			}
			if tc.name == "code fence open at the end" && warning(researchOut.Summary) != preplanOpenFenceWarning("~~~~") {
				t.Errorf("warning = %q, want the open fence warning", warning(researchOut.Summary))
			}
		})
	}
}

// TestDashboardCardResearchTwoFiles is the state that differs from the topic
// card: two files of the topic give the newest by the lookup of Task 1, not an
// error.
func TestDashboardCardResearchTwoFiles(t *testing.T) {
	root := t.TempDir()
	cardResearchWrite(t, root, "2026-12-20-vector-databases.md", cardResearchBody("complete", "2026-12-20T13:57:00Z", "not checked"))
	cardResearchWrite(t, root, "2026-12-20-vector-databases.2.md", cardResearchBody("paused", "2026-12-20T15:00:00Z", "not checked"))
	cardResearchWrite(t, root, "2026-12-19-vector-databases.9.md", cardResearchBody("partial", "2026-12-19T15:00:00Z", "not checked"))
	out, err := dashboardCardResearch(root, true, DashboardCardIn{Research: cardResearchTopic})
	if err != nil {
		t.Fatal(err)
	}
	if out.ResearchFile != "2026-12-20-vector-databases.2.md" || out.Status != "paused" || out.Resume == "" {
		t.Errorf("file %q, status %q, resume %q, want the newest file, paused", out.ResearchFile, out.Status, out.Resume)
	}
	// The card reads the file that the context action opens.
	names, err := researchFindFiles(cardResearchDir(root), "vector-databases")
	if err != nil || names[0] != out.ResearchFile {
		t.Errorf("lookup = %v, %v, want %q first", names, err, out.ResearchFile)
	}
}

// TestDashboardCardResearchListFailure forces the failed folder list with the
// researchReadDir seam.
func TestDashboardCardResearchListFailure(t *testing.T) {
	root := t.TempDir()
	researchTestReadDir(t, func(string) ([]os.DirEntry, error) { return nil, os.ErrPermission })
	_, err := dashboardCardResearch(root, true, DashboardCardIn{Research: cardResearchTopic})
	if errorClassOf(err) != "infra" || !errors.Is(err, os.ErrPermission) || !strings.HasPrefix(err.Error(), "dashboard_card: list ") {
		t.Errorf("err = %v, want an InfraError that wraps the cause", err)
	}
	if !strings.HasSuffix(suggestionOf(err), dashboardCardCallAgain) {
		t.Errorf("Suggestion = %q, want the call again ending", suggestionOf(err))
	}
}

func TestDashboardCardResearchErrorsAreMasked(t *testing.T) {
	root := t.TempDir()
	token := "abc.def-123"
	_, err := dashboardCardCall(root, "", true, DashboardCardIn{Research: "login " + cardSecretToken})
	if err == nil || strings.Contains(err.Error(), token) || strings.Contains(suggestionOf(err), token) {
		t.Errorf("err = %v, want the token masked", err)
	}
}

// TestDashboardCardResearchRegistered pins the structuredContent of a research
// card over the registered tool, with a client that shows the card.
func TestDashboardCardResearchRegistered(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	cardResearchWrite(t, root, cardResearchFileName, cardResearchBody("paused", "2026-12-20T13:57:00Z", "not checked"))
	res, text := callDashboardCardOn(t, connectDashboardCardWith(t, mcpAppsClient()), map[string]any{"research": cardResearchTopic, "snapshot": true})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	got := cardStructured(t, res)
	want := map[string]any{
		"summary":      "research topic vector databases is paused.",
		"kind":         "research",
		"topic":        cardResearchTopic,
		"researchFile": cardResearchFileName,
		"status":       "paused",
		"final":        false,
		"snapshot":     true,
		"startedAt":    "2026-12-20T13:57:00Z",
		"subQuestions": map[string]any{"answered": float64(1), "gap": float64(1), "open": float64(1)},
		"sources":      float64(2),
		"validation":   "not checked",
		"resume":       `/sdlc:research --topic "vector databases"`,
		"next":         "Card shows research vector databases (paused). Continue the current step.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent =\n%v\nwant\n%v", got, want)
	}
}

// TestDashboardCardResearchTagNumbers compares the numbers that the field
// descriptions of the research card state with the constants that the code
// uses. A struct tag cannot hold a constant.
func TestDashboardCardResearchTagNumbers(t *testing.T) {
	typ := reflect.TypeFor[DashboardCardResearchOut]()
	head := fmt.Sprintf("the first %d bytes of the file", researchStatusHeadBytes)
	cut := fmt.Sprintf("cut at %d characters", items.LineMaxRunes)
	for _, tc := range []struct{ field, want string }{
		{"Status", head},
		{"Status", cut},
		{"StartedAt", head},
		{"StartedAt", cut},
		{"Validation", head},
		{"Validation", cut},
	} {
		t.Run(tc.field+" "+tc.want, func(t *testing.T) {
			f, ok := typ.FieldByName(tc.field)
			if !ok {
				t.Fatalf("DashboardCardResearchOut has no field %s", tc.field)
			}
			if got := f.Tag.Get("jsonschema_description"); !strings.Contains(got, tc.want) {
				t.Errorf("description of %s = %q, want it to hold %q", tc.field, got, tc.want)
			}
		})
	}
}

// TestDashboardCardResearchRowWarnings pins the summary sentences about
// Sub-questions rows that the counts do not show as the file holds them.
func TestDashboardCardResearchRowWarnings(t *testing.T) {
	const lead = "research topic vector databases is in progress."
	base := cardResearchBody("in progress", "2026-12-20T13:57:00Z", "not checked")
	rows := "| Q1 | what is it | web | done |\n| Q2 | who makes it | web | done |\n| Q3 | what does it cost | web | open |\n"
	for _, tc := range []struct {
		name, rows, summary string
		counts              DashboardCardResearchCounts
	}{
		{"well-formed rows", rows, lead, DashboardCardResearchCounts{Answered: 1, Gap: 1, Open: 1}},
		{"one short row", strings.Replace(rows, "| Q3 | what does it cost | web | open |", "| Q3 | what does it cost |", 1),
			lead + " Sub-questions line 21 is not a table row of 4 cells: the counts leave it out.",
			DashboardCardResearchCounts{Answered: 1, Gap: 1}},
		{"three bad lines", strings.Replace(rows, "| Q3 | what does it cost | web | open |", "| Q3 | what |\nnot a row\n| Q4 | a | b | c | d |", 1),
			lead + " Sub-questions line 21 is not a table row of 4 cells, and 2 more Sub-questions lines are not table rows of 4 cells: the counts leave them out.",
			DashboardCardResearchCounts{Answered: 1, Gap: 1}},
		{"duplicate # cell", strings.Replace(rows, "| Q3 |", "| Q1 |", 1),
			lead + " Sub-questions rows 1 and 3 hold the same # cell: the counts hold both rows.",
			DashboardCardResearchCounts{Answered: 2, Gap: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(base, rows, tc.rows, 1)
			if tc.name != "well-formed rows" && body == base {
				t.Fatal("the test body did not change")
			}
			out := cardResearchOf(t, body, DashboardCardIn{})
			if out.Summary != tc.summary {
				t.Errorf("summary =\n%q\nwant\n%q", out.Summary, tc.summary)
			}
			if out.SubQuestions != tc.counts {
				t.Errorf("subQuestions = %+v, want %+v", out.SubQuestions, tc.counts)
			}
		})
	}
	t.Run("the open fence warning stays last", func(t *testing.T) {
		body := strings.Replace(base, "| Q3 | what does it cost | web | open |", "| Q3 | what does it cost |", 1) + "\n~~~~\ncode\n"
		out := cardResearchOf(t, body, DashboardCardIn{})
		if !strings.HasSuffix(out.Summary, " "+preplanOpenFenceWarning("~~~~")) ||
			!strings.Contains(out.Summary, " Sub-questions line 21 is not a table row of 4 cells: the counts leave it out. ") {
			t.Errorf("summary = %q, want the row warning, then the open fence warning", out.Summary)
		}
	})
}

// TestDashboardCardResearchReadErrors pins the whole message, the Suggestion
// and the cause of each error arm of dashboardCardResearchRead that the parity
// table pins by class only.
func TestDashboardCardResearchReadErrors(t *testing.T) {
	type result struct{ class, msg, suggestion string }
	cases := []struct {
		name  string
		setup func(t *testing.T, file string)
		cause error
		want  func(file string) result
	}{
		{"Lstat fails", func(t *testing.T, file string) {
			cardResearchSeamLstat(t, func(string) (os.FileInfo, error) { return nil, errInjectedPreplanRead })
		}, errInjectedPreplanRead, func(file string) result {
			return result{"infra", "dashboard_card: stat " + file + ": " + errInjectedPreplanRead.Error(),
				"Fix the cause that the message names" + dashboardCardCallAgain}
		}},
		{"Lstat permission denied", func(t *testing.T, file string) {
			cardResearchSeamLstat(t, func(string) (os.FileInfo, error) { return nil, fs.ErrPermission })
		}, fs.ErrPermission, func(file string) result {
			return result{"infra", "dashboard_card: stat " + file + ": " + fs.ErrPermission.Error(),
				"Give your user read permission on " + file + dashboardCardCallAgain}
		}},
		{"read permission denied", func(t *testing.T, file string) {
			researchTestReadFile(t, func(string) ([]byte, error) { return nil, fs.ErrPermission })
		}, fs.ErrPermission, func(file string) result {
			return result{"infra", "dashboard_card: read " + file + ": " + fs.ErrPermission.Error(),
				"Give your user read permission on " + file + dashboardCardCallAgain}
		}},
		{"file went away after the listing", func(t *testing.T, file string) {
			researchTestReadFile(t, func(string) ([]byte, error) { return nil, fs.ErrNotExist })
		}, fs.ErrNotExist, func(file string) result {
			return result{"domain", "dashboard_card: " + file + ": the file went away after the folder listing: " + fs.ErrNotExist.Error(),
				dashboardCardResearchNoTopicSuggestion}
		}},
		{"file over the limit", func(t *testing.T, file string) {
			writeFile(t, file, preplanFiller(researchMaxFileBytes+1))
		}, nil, func(file string) result {
			return result{"data", fmt.Sprintf("dashboard_card: %s is %d bytes, more than the %d bytes (8 MiB) that dashboard_card reads",
				file, researchMaxFileBytes+1, researchMaxFileBytes),
				"Start a fresh research file with the research skill" + dashboardCardCallAgain}
		}},
		{"path is a link", func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "target.md")
			writeFile(t, target, cardResearchLoginBody)
			if err := os.Symlink(target, file); err != nil {
				t.Fatal(err)
			}
		}, nil, func(file string) result {
			return result{"domain", "dashboard_card: " + file + " is not a regular file (mode L---------)",
				"Remove " + file + " or replace it with a regular file" + dashboardCardCallAgain}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := cardResearchWrite(t, root, cardResearchFileName, cardResearchLoginBody)
			tc.setup(t, file)
			_, err := dashboardCardResearch(root, true, DashboardCardIn{Research: cardResearchTopic})
			want := tc.want(file)
			if got := errorClassOf(err); got != want.class {
				t.Fatalf("class = %q (%v), want %q", got, err, want.class)
			}
			if err.Error() != want.msg {
				t.Errorf("message =\n%q\nwant\n%q", err.Error(), want.msg)
			}
			if got := suggestionOf(err); got != want.suggestion {
				t.Errorf("Suggestion =\n%q\nwant\n%q", got, want.suggestion)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("err = %v, want it to carry the cause %v", err, tc.cause)
			}
		})
	}
}

// TestDashboardCardResearchSizeBoundary reads a file of exactly
// researchMaxFileBytes bytes and refuses one byte more.
func TestDashboardCardResearchSizeBoundary(t *testing.T) {
	body := cardResearchLoginBody
	at := body + preplanFiller(researchMaxFileBytes-len(body))
	if len(at) != researchMaxFileBytes {
		t.Fatalf("file is %d bytes, want %d", len(at), researchMaxFileBytes)
	}
	for _, tc := range []struct {
		name, content, class string
	}{
		{"at the limit", at, ""},
		{"one byte over", at + "x", "data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cardResearchWrite(t, root, cardResearchFileName, tc.content)
			out, err := dashboardCardResearch(root, true, DashboardCardIn{Research: cardResearchTopic})
			if got := errorClassOf(err); got != tc.class {
				t.Fatalf("class = %q (%v), want %q", got, err, tc.class)
			}
			if tc.class == "" && out.Status != "in progress" {
				t.Errorf("status = %q, want in progress", out.Status)
			}
		})
	}
}

// cardResearchSeamLstat replaces the Lstat seam of the research card for one
// test.
func cardResearchSeamLstat(t *testing.T, fn func(string) (os.FileInfo, error)) {
	t.Helper()
	old := dashboardCardResearchLstat
	dashboardCardResearchLstat = fn
	t.Cleanup(func() { dashboardCardResearchLstat = old })
}
