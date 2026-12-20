package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// rcheckBase is a research file of topic "topic" that passes every rule of
// the rule table when rcheckActive is the active worktree.
const rcheckBase = "# Research: topic\n\n**Status:** in progress\n\n**Started:** 2026-12-20T13:57:00Z\n\n**Caller:** user\n\n**Validation:** not checked\n\n" +
	"## Question\n\n**Question:** Why?\n**Scope in:** the cache\n**Scope out:** the disk\n**Done when:** both rows hold an answer\n\n" +
	"## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | How many entries? | code | answered |\n| Q2 | Who owns it? | web | gap |\n\n" +
	"## Findings\n\n### Q1\n\n- The cache keeps 100 entries [S1] — \"keeps at most 100 entries\"\n\n### Q2\n\nGap: no source names the owner.\n\n" +
	"## Sources\n\n| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n| S1 | LRU code | src/lru.go:2 | code | undated | w1:Q1 |\n\n" +
	"## Search log\n\n| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n| w1 | Q1 | grep lru | useful |\n| w2 | Q2 | owner of the cache | empty |\n| w2 | Q2 | cache maintainers | empty |\n\n" +
	"## Answer\n\nThe cache keeps 100 entries [S1].\n\nQ1: 100 entries (confidence: high)\nQ2: unknown (confidence: low)\n\n" +
	"## Open questions\n\n- Who owns the cache?\n"

// rcheckLRU is the text of src/lru.go in the active worktree: the quote of
// rcheckBase is in it after a white space collapse.
const rcheckLRU = "/*\nThe cache keeps at\n\tmost 100 entries.\n*/\n"

// rcheckSetup seeds body as the research file of topic "topic" and an active
// worktree with src/lru.go. It returns the main root, the research file and
// the active worktree.
func rcheckSetup(t *testing.T, body string) (root, file, active string) {
	t.Helper()
	root = rtoolRoot(t)
	file = rtoolSeed(t, root, "2026-12-20-topic.md", body)
	active = t.TempDir()
	writeFile(t, filepath.Join(active, "src", "lru.go"), rcheckLRU)
	return root, file, active
}

// rcheckRun runs the check action through the handler body with active as the
// active worktree.
func rcheckRun(root, active string, final bool) (ResearchCheckOut, error) {
	out, err := researchRun(root, func() (string, error) { return active, nil }, ResearchIn{Action: "check", Topic: "topic", Final: final})
	if err != nil {
		return ResearchCheckOut{}, err
	}
	return out.(ResearchCheckOut), nil
}

// rcheckMust runs the check action and fails the test on an error.
func rcheckMust(t *testing.T, root, active string, final bool) ResearchCheckOut {
	t.Helper()
	out, err := rcheckRun(root, active, final)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	return out
}

// rcheckHas reports whether failed holds a check of rule, section and q.
func rcheckHas(failed []ResearchFailedCheck, rule, section, q string) bool {
	for _, f := range failed {
		if f.Rule == rule && f.Section == section && f.Q == q {
			return true
		}
	}
	return false
}

// rcheckLines returns the lines of check.jsonl of file, "" when it is absent.
func rcheckLines(t *testing.T, file string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(researchNotesDir(file), researchCheckFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

// rcheckReplace returns s with old replaced once, and fails when s lacks old.
func rcheckReplace(t *testing.T, s, old, repl string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("seed lacks %q", old)
	}
	return strings.Replace(s, old, repl, 1)
}

func TestResearchCheckRules(t *testing.T) {
	t.Run("base file passes", func(t *testing.T) {
		root, _, active := rcheckSetup(t, rcheckBase)
		out := rcheckMust(t, root, active, false)
		if len(out.FailedChecks) != 0 {
			t.Fatalf("failedChecks = %+v, want none", out.FailedChecks)
		}
		if out.Next != researchNextCheckPass || out.QuotesUnverified != 0 {
			t.Errorf("next %q unverified %d", out.Next, out.QuotesUnverified)
		}
	})

	type fc = ResearchFailedCheck
	openQ3 := "| Q2 | Who owns it? | web | gap |\n| Q3 | Third? | web | open |\n"
	cases := []struct {
		name      string
		old, repl string
		want      []fc // every failed check, in output order
	}{
		{"question-fields", "**Scope out:** the disk\n", "", []fc{
			{researchRuleQuestionFields, "Question", "", "the **Scope out:** line is absent"}}},
		{"subq-rows zero rows", "| Q1 | How many entries? | code | answered |\n| Q2 | Who owns it? | web | gap |\n", "", []fc{
			{researchRuleSubqRows, "Sub-questions", "", fmt.Sprintf("0 rows, expected 1 to %d", researchMaxSubQuestions)}}},
		{"open row", "| Q2 | Who owns it? | web | gap |\n", openQ3, []fc{
			{researchRuleSubqOpen, "Sub-questions", "Q3", "row Q3 is open: no claim and no Gap line"},
			{researchRuleFindingsBlock, "Findings", "Q3", "no ### Q3 block"},
			{researchRuleSearchlogRow, "Search log", "Q3", "no Search log row for Q3"},
			{researchRuleAnswerCoverage, "Answer", "Q3", "the Answer does not show Q3 and its confidence in the brief, comparison or report form"}}},
		{"claim-source", "### Q2\n", "- An unsourced claim — \"keeps\"\n\n### Q2\n", []fc{
			{researchRuleClaimSource, "Findings", "Q1", "claim has no source id: - An unsourced claim — \"keeps\""}}},
		{"findings-quote", "### Q2\n", "- A claim with no quote [S1]\n\n### Q2\n", []fc{
			{researchRuleFindingsQuote, "Findings", "Q1", "claim has no quote: - A claim with no quote [S1]"}}},
		{"conflict-sources", "### Q2\n", "Conflict: one source only [S1]\n\n### Q2\n", []fc{
			{researchRuleConflictSrc, "Findings", "Q1", "Conflict line names 1 source(s), at least 2: Conflict: one source only [S1]"}}},
		{"sources-cited", "### Q2\n", "- Another claim [S9] — \"keeps\"\n\n### Q2\n", []fc{
			{researchRuleSourcesCited, "Sources", "Q1", "S9 is cited in ### Q1 and has no Sources row"}}},
		{"sources-used", "| w1:Q1 |\n", "| w1:Q1 |\n| S4 | Unused | src/lru.go | code | undated |  |\n", []fc{
			{researchRuleSourcesUsed, "Sources", "", "S4 is not cited in Findings"}}},
		{"sources-fields location", "| src/lru.go:2 | code |", "|  | code |", []fc{
			{researchRuleSourcesFields, "Sources", "", "S1: Location is empty"}}},
		// An empty Kind also leaves Q1 with no primary, code or doc source.
		{"sources-fields kind", "| src/lru.go:2 | code |", "| src/lru.go:2 |  |", []fc{
			{researchRuleSourcesFields, "Sources", "", "S1: Kind is empty"},
			{researchRulePrimarySource, "Sources", "Q1", "answered row Q1 cites no primary, code or doc source"}}},
		{"primary-source", "| src/lru.go:2 | code |", "| src/lru.go:2 | secondary |", []fc{
			{researchRulePrimarySource, "Sources", "Q1", "answered row Q1 cites no primary, code or doc source"}}},
		{"searchlog-row", "| w1 | Q1 | grep lru | useful |\n", "", []fc{
			{researchRuleSearchlogRow, "Search log", "Q1", "no Search log row for Q1"}}},
		{"gap-queries one query repeated", "| w2 | Q2 | cache maintainers | empty |\n", "| w2 | Q2 | owner of the cache | empty |\n", []fc{
			{researchRuleGapQueries, "Search log", "Q2", "gap row Q2 has 1 different queries, at least 2"}}},
		{"gap-queries one row", "| w2 | Q2 | cache maintainers | empty |\n", "", []fc{
			{researchRuleGapQueries, "Search log", "Q2", "gap row Q2 has 1 different queries, at least 2"}}},
		// Exactly 2 different queries pass, also when one of them repeats.
		{"gap-queries two different and a repeat", "| w2 | Q2 | cache maintainers | empty |\n", "| w2 | Q2 | cache maintainers | empty |\n| w2 | Q2 | owner of the cache | weak |\n", nil},
		{"answer-coverage", "Q2: unknown (confidence: low)\n", "", []fc{
			{researchRuleAnswerCoverage, "Answer", "Q2", "the Answer does not show Q2 and its confidence in the brief, comparison or report form"}}},
		{"openq-bullets", "- Who owns the cache?\n", "1. who owns the scope list\n", []fc{
			{researchRuleOpenqBullets, "Open questions", "", "line is not a - bullet: 1. who owns the scope list"}}},
		{"quote-not-found", "\"keeps at most 100 entries\"", "\"keeps at most 200 entries\"", []fc{
			{researchRuleQuoteNotFound, "Findings", "Q1", "quote not found in S1: keeps at most 200 entries"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, _, active := rcheckSetup(t, rcheckReplace(t, rcheckBase, c.old, c.repl))
			out := rcheckMust(t, root, active, false)
			if (len(out.FailedChecks) != 0 || len(c.want) != 0) && !reflect.DeepEqual(out.FailedChecks, c.want) {
				t.Errorf("failedChecks = %+v\nwant %+v", out.FailedChecks, c.want)
			}
		})
	}

	// The Sub-questions row count: 1 to researchMaxSubQuestions rows pass,
	// one more fails subq-rows and no other rule.
	rowCases := []struct {
		n    int
		want []fc
	}{
		{1, nil},
		{researchMaxSubQuestions, nil},
		{researchMaxSubQuestions + 1, []fc{{researchRuleSubqRows, "Sub-questions", "",
			fmt.Sprintf("%d rows, expected 1 to %d", researchMaxSubQuestions+1, researchMaxSubQuestions)}}},
	}
	for _, c := range rowCases {
		t.Run(fmt.Sprintf("subq-rows %d rows", c.n), func(t *testing.T) {
			root, _, active := rcheckSetup(t, rcheckPassingRows(t, c.n))
			out := rcheckMust(t, root, active, false)
			if (len(out.FailedChecks) != 0 || len(c.want) != 0) && !reflect.DeepEqual(out.FailedChecks, c.want) {
				t.Errorf("failedChecks = %+v\nwant %+v", out.FailedChecks, c.want)
			}
		})
	}
}

// rcheckPassingRows returns rcheckBase with n Sub-questions rows (n >= 1) that
// pass every other rule: n 1 drops Q2; each row Q3 to Q<n> is a gap row with a
// Findings block, two different Search log queries and an Answer line.
func rcheckPassingRows(t *testing.T, n int) string {
	t.Helper()
	body := rcheckBase
	if n == 1 {
		body = rcheckReplace(t, body, "| Q2 | Who owns it? | web | gap |\n", "")
		body = rcheckReplace(t, body, "### Q2\n\nGap: no source names the owner.\n\n", "")
		body = rcheckReplace(t, body, "| w2 | Q2 | owner of the cache | empty |\n| w2 | Q2 | cache maintainers | empty |\n", "")
		return rcheckReplace(t, body, "Q2: unknown (confidence: low)\n", "")
	}
	var rows, blocks, log, answer strings.Builder
	for i := 3; i <= n; i++ {
		fmt.Fprintf(&rows, "| Q%d | Row %d? | web | gap |\n", i, i)
		fmt.Fprintf(&blocks, "### Q%d\n\nGap: no source for row %d.\n\n", i, i)
		fmt.Fprintf(&log, "| w2 | Q%d | first query %d | empty |\n| w2 | Q%d | second query %d | empty |\n", i, i, i, i)
		fmt.Fprintf(&answer, "Q%d: unknown (confidence: low)\n", i)
	}
	body = rcheckReplace(t, body, "| Q2 | Who owns it? | web | gap |\n", "| Q2 | Who owns it? | web | gap |\n"+rows.String())
	body = rcheckReplace(t, body, "## Sources\n", blocks.String()+"## Sources\n")
	body = rcheckReplace(t, body, "| w2 | Q2 | cache maintainers | empty |\n", "| w2 | Q2 | cache maintainers | empty |\n"+log.String())
	return rcheckReplace(t, body, "Q2: unknown (confidence: low)\n", "Q2: unknown (confidence: low)\n"+answer.String())
}

// rcheckRows returns Sub-questions rows Q<from> to Q<to>, each open.
func rcheckRows(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "| Q%d | Row %d? | web | open |\n", i, i)
	}
	return b.String()
}

func TestResearchCheckAnswerForms(t *testing.T) {
	cases := []struct {
		name, answer, id string
		want             bool
	}{
		{"brief", "Short.\n\nQ1: yes (confidence: high)", "Q1", true},
		{"brief bullet", "- Q1: yes (Confidence: Medium)", "Q1", true},
		{"brief no confidence", "Q1: yes", "Q1", false},
		{"brief other id", "Q10: yes (confidence: high)", "Q1", false},
		{"report", "Short.\n\n### Q1\n\nThe cache keeps 100. Confidence: high.", "Q1", true},
		{"report no confidence", "### Q1\n\nThe cache keeps 100.\n\n### Q2\n\nConfidence: low.", "Q1", false},
		{"comparison", "Short.\n\n| Option | Q1 | Q2 |\n|---|---|---|\n| LRU | 100 | x |\n| Confidence | high | low |", "Q2", true},
		{"comparison no confidence row", "| Option | Q1 |\n|---|---|\n| LRU | 100 |", "Q1", false},
		{"comparison no column", "| Option | Q1 |\n|---|---|\n| LRU | 100 |\n| Confidence | high |", "Q2", false},
		{"absent", "Short answer only.", "Q1", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := researchAnswerCovers(researchBodyLines(c.answer), c.id); got != c.want {
				t.Errorf("researchAnswerCovers(%q, %s) = %v, want %v", c.answer, c.id, got, c.want)
			}
		})
	}
}

func TestResearchCheckQuotePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "a.go"), "func A() {\n\treturn   42\n}\n")
	writeFile(t, filepath.Join(outside, "x.go"), "return 42")
	if err := os.Symlink(filepath.Join(outside, "x.go"), filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	quote := "return 42"
	exact := strings.Repeat(" ", researchQuoteFileMaxBytes-len(quote)) + quote
	writeFile(t, filepath.Join(root, "exact.txt"), exact)
	writeFile(t, filepath.Join(root, "over.txt"), exact+" ")

	cases := []struct {
		name, location, quote, result, detail string
	}{
		{"inside", "src/a.go:2", quote, researchQuoteFound, ""},
		{"inside with fragment", "src/a.go#L2", quote, researchQuoteFound, ""},
		{"inside letter case differs", "src/a.go", "RETURN 42", researchQuoteNotFound, ""},
		{"inside not in file", "src/a.go", "return 43", researchQuoteNotFound, ""},
		{"outside dot dot", "../other/x.go:4", quote, researchQuoteUnverified, researchQuoteOutside},
		{"outside dot dot inside path", "src/../../x.go", quote, researchQuoteUnverified, researchQuoteOutside},
		{"absolute", filepath.Join(outside, "x.go"), quote, researchQuoteUnverified, researchQuoteOutside},
		{"link out", "link.go", quote, researchQuoteUnverified, researchQuoteOutside},
		{"1 MiB", "exact.txt", quote, researchQuoteFound, ""},
		{"1 MiB plus 1 byte", "over.txt", quote, researchQuoteUnverified, researchQuoteTooBig},
		{"absent", "src/none.go", quote, researchQuoteUnverified, researchQuoteAbsent},
		{"folder", "src", quote, researchQuoteUnverified, researchQuoteNoRead},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, detail := researchCheckQuoteFile(root, c.location, c.quote)
			if result != c.result || detail != c.detail {
				t.Errorf("researchCheckQuoteFile(%q) = %s %q, want %s %q", c.location, result, detail, c.result, c.detail)
			}
		})
	}
}

func TestResearchCheckQuoteCases(t *testing.T) {
	cases := []struct {
		name, quote, location string
		notFound, unverified  int
		warning               string
	}{
		{"found after collapse", "keeps at most 100 entries", "src/lru.go:2", 0, 0, ""},
		{"not found", "keeps at most 200 entries", "src/lru.go:2", 1, 0, ""},
		{"mask marker", "token [token:REDACTED] here", "src/lru.go:2", 0, 1, researchQuoteMarker},
		{"bare mask marker", "keeps [REDACTED]", "src/lru.go:2", 0, 1, researchQuoteMarker},
		{"cut marker", "keeps at most [cut]", "src/lru.go:2", 0, 1, researchQuoteMarker},
		{"file absent", "keeps at most 100 entries", "src/none.go", 0, 1, researchQuoteAbsent},
		{"web source not compared", "keeps at most 200 entries", "https://example.com/lru", 0, 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := rcheckReplace(t, rcheckBase, "\"keeps at most 100 entries\"", "\""+c.quote+"\"")
			body = rcheckReplace(t, body, "| src/lru.go:2 |", "| "+c.location+" |")
			root, file, active := rcheckSetup(t, body)
			out := rcheckMust(t, root, active, false)
			got := rtoolRead(t, file)
			v := fmt.Sprintf("quotes not found %d, quotes unverified %d", c.notFound, c.unverified)
			if !strings.Contains(out.ValidationLine, v) || out.QuotesUnverified != c.unverified {
				t.Errorf("validation %q unverified %d, want %q", out.ValidationLine, out.QuotesUnverified, v)
			}
			if c.notFound > 0 {
				if !strings.Contains(got, "Gap: quote not found in S1: The cache keeps 100 entries") || out.ClaimsToGap != 1 {
					t.Errorf("claimsToGap %d, the claim is not a Gap line:\n%s", out.ClaimsToGap, got)
				}
			} else if !strings.Contains(got, "- The cache keeps 100 entries [S1]") {
				t.Errorf("the claim changed:\n%s", got)
			}
			if c.warning != "" && !strings.Contains(strings.Join(out.Warnings, "|"), c.warning) {
				t.Errorf("warnings = %q, want %q", out.Warnings, c.warning)
			}
		})
	}
}

func TestResearchCheckDetailCut(t *testing.T) {
	long := strings.Repeat("a", 299) + "ż" + "b"
	if n := utf8.RuneCountInString(long); n != 301 {
		t.Fatalf("seed has %d runes", n)
	}
	got := researchCheckDetail(long)
	want := strings.Repeat("a", 299) + "ż" + researchCutMarker
	if got != want {
		t.Errorf("detail = %q, want %q", got, want)
	}
	if !utf8.ValidString(got) {
		t.Errorf("detail is not valid UTF-8: %q", got)
	}
	if got := researchCheckDetail(strings.Repeat("a", 300)); got != strings.Repeat("a", 300) {
		t.Errorf("a 300-rune detail changed: %q", got)
	}

	// A token in a claim line is masked in the detail of the failed check.
	token := "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	body := rcheckReplace(t, rcheckBase, "### Q2\n", "- The key "+token+" works — \"keeps\"\n\n### Q2\n")
	root, _, active := rcheckSetup(t, body)
	out := rcheckMust(t, root, active, false)
	found := false
	for _, f := range out.FailedChecks {
		if strings.Contains(f.Detail, "ghp_abc") {
			t.Errorf("detail %q holds the token", f.Detail)
		}
		if f.Rule == researchRuleClaimSource && strings.Contains(f.Detail, "REDACTED") {
			found = true
		}
	}
	if !found {
		t.Errorf("failedChecks = %+v, want a claim-source detail with the token masked", out.FailedChecks)
	}
}

func TestResearchCheckJSONLFailure(t *testing.T) {
	t.Run("folder in place of check.jsonl", func(t *testing.T) {
		root, file, active := rcheckSetup(t, rcheckBase)
		checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
		rtoolMkdir(t, checkPath)
		_, err := rcheckRun(root, active, false)
		rtoolWantErr(t, err, "infra", checkPath, fmt.Sprintf("Check the permissions of %s, then run the check again.", checkPath))
		if got := rtoolRead(t, file); got != rcheckBase {
			t.Errorf("the research file changed:\n%s", got)
		}
	})
	t.Run("append fails", func(t *testing.T) {
		root, file, active := rcheckSetup(t, rcheckBase)
		checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
		writeFile(t, checkPath, `{"kind":"check-run"}`+"\n")
		old := researchOpenAppend
		researchOpenAppend = func(string, int, os.FileMode) (*os.File, error) { return nil, errors.New("append denied") }
		t.Cleanup(func() { researchOpenAppend = old })
		_, err := rcheckRun(root, active, true)
		rtoolWantErr(t, err, "infra", "append denied", fmt.Sprintf("Check the permissions of %s, then run the check again.", checkPath))
		if got := rtoolRead(t, file); got != rcheckBase {
			t.Errorf("the research file changed:\n%s", got)
		}
		if lines := rcheckLines(t, file); len(lines) != 1 {
			t.Errorf("check.jsonl lines = %q, want the one old line", lines)
		}
	})
	t.Run("write and rollback fail", func(t *testing.T) {
		root, file, active := rcheckSetup(t, rcheckBase)
		checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
		writeFile(t, checkPath, `{"kind":"check-run"}`+"\n")
		old := researchOpenAppend
		// A read-only handle fails both the Write and the Truncate.
		researchOpenAppend = func(name string, _ int, _ os.FileMode) (*os.File, error) { return os.Open(name) }
		t.Cleanup(func() { researchOpenAppend = old })
		_, err := rcheckRun(root, active, true)
		rtoolWantErr(t, err, "infra", "rollback to 21 bytes failed, the file may end with a part line", fmt.Sprintf("Check the permissions of %s, then run the check again.", checkPath))
		if got := rtoolRead(t, file); got != rcheckBase {
			t.Errorf("the research file changed:\n%s", got)
		}
	})
}

func TestResearchCheckActiveRootError(t *testing.T) {
	root, file, _ := rcheckSetup(t, rcheckBase)
	out, err := researchRun(root, func() (string, error) { return "", errors.New("not a git repository") }, ResearchIn{Action: "check", Topic: "topic"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	co := out.(ResearchCheckOut)
	if co.QuotesUnverified != 1 || !strings.Contains(strings.Join(co.Warnings, "|"), "quote of Q1 unverified: "+researchQuoteNoRoot) {
		t.Errorf("unverified %d warnings %q, want 1 and %q", co.QuotesUnverified, co.Warnings, researchQuoteNoRoot)
	}
	if len(co.FailedChecks) != 0 {
		t.Errorf("failedChecks = %+v, want none: an unverified quote does not fail", co.FailedChecks)
	}
	if !strings.Contains(rtoolRead(t, file), "- The cache keeps 100 entries [S1]") {
		t.Error("the claim changed")
	}
}

func TestResearchCheckOutcomes(t *testing.T) {
	failing := rcheckReplace(t, rcheckBase, "- Who owns the cache?\n", "1. who owns the scope list\n")
	cases := []struct {
		name       string
		body       string
		priorRuns  int
		final      bool
		removeErr  error
		status     string
		next       string
		checkRuns  int
		notesGone  bool
		complete   bool
		warningSub string
	}{
		{"final false pass", rcheckBase, 0, false, nil, "in progress", researchNextCheckPass, 1, false, false, ""},
		{"final false fail first round", failing, 0, false, nil, "in progress", researchNextCheckRound, 1, false, false, ""},
		{"final false fail second round", failing, 1, false, nil, "in progress", researchNextCheckNoRound, 2, false, false, ""},
		{"final true pass", rcheckBase, 1, true, nil, "complete", researchNextCheckComplete, 2, true, true, ""},
		{"final true pass delete fails", rcheckBase, 0, true, errors.New("delete denied"), "complete", "", 1, false, true, "was not deleted"},
		{"final true fail", failing, 2, true, nil, "partial", researchNextCheckPartial, 3, false, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, file, active := rcheckSetup(t, c.body)
			notes := researchNotesDir(file)
			if c.priorRuns > 0 {
				writeFile(t, filepath.Join(notes, researchCheckFile), strings.Repeat(`{"kind":"check-run","at":"2026-12-19T10:00:00Z","final":false,"failed":1}`+"\n", c.priorRuns))
			}
			if c.removeErr != nil {
				old := researchRemoveAll
				researchRemoveAll = func(string) error { return c.removeErr }
				t.Cleanup(func() { researchRemoveAll = old })
			}
			out := rcheckMust(t, root, active, c.final)
			next := c.next
			if next == "" {
				next = fmt.Sprintf(researchNextCheckDeleteFmt, notes)
			}
			if out.Status != c.status || out.Next != next || out.CheckRuns != c.checkRuns || out.Complete != c.complete {
				t.Errorf("status %q next %q checkRuns %d complete %v, want %q %q %d %v", out.Status, out.Next, out.CheckRuns, out.Complete, c.status, next, c.checkRuns, c.complete)
			}
			if got := rtoolRead(t, file); !strings.Contains(got, "**Status:** "+c.status+"\n") {
				t.Errorf("the file does not hold status %s:\n%s", c.status, got)
			}
			_, serr := os.Stat(notes)
			if gone := errors.Is(serr, os.ErrNotExist); gone != c.notesGone {
				t.Errorf("notes folder gone = %v, want %v", gone, c.notesGone)
			}
			if c.warningSub != "" && !strings.Contains(strings.Join(out.Warnings, "|"), notes) {
				t.Errorf("warnings = %q, want one that names %s", out.Warnings, notes)
			}
		})
	}
}

func TestResearchCheckDispatchActiveRoot(t *testing.T) {
	root, _, _ := rcheckSetup(t, rcheckBase)
	// A stub root with the quoted file: the quote is found, so the stub
	// reached researchCheck through the dispatch of researchRun.
	stub := t.TempDir()
	writeFile(t, filepath.Join(stub, "src", "lru.go"), rcheckLRU)
	called := 0
	out, err := researchRun(root, func() (string, error) { called++; return stub, nil }, ResearchIn{Action: "check", Topic: "topic"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	co, ok := out.(ResearchCheckOut)
	if !ok {
		t.Fatalf("output type %T, want ResearchCheckOut", out)
	}
	if called != 1 || co.QuotesUnverified != 0 || len(co.FailedChecks) != 0 {
		t.Errorf("activeRoot called %d times, unverified %d, failed %+v; want 1, 0, none", called, co.QuotesUnverified, co.FailedChecks)
	}
	// A stub root without the file: the quote is unverified (file absent).
	empty := t.TempDir()
	out, err = researchRun(root, func() (string, error) { return empty, nil }, ResearchIn{Action: "check", Topic: "topic"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if co := out.(ResearchCheckOut); co.QuotesUnverified != 1 {
		t.Errorf("unverified %d, want 1 with an empty stub root", co.QuotesUnverified)
	}
}

func TestResearchCheckJSONLBound(t *testing.T) {
	pad := func(size int) string {
		var b strings.Builder
		line := `{"kind":"pad","x":"` + strings.Repeat("x", 1000) + `"}` + "\n"
		for b.Len()+len(line) <= size {
			b.WriteString(line)
		}
		rest := size - b.Len()
		if rest > 0 {
			b.WriteString(strings.Repeat(" ", rest-1) + "\n")
		}
		return b.String()
	}
	t.Run("at the bound the file is read", func(t *testing.T) {
		root, file, active := rcheckSetup(t, rcheckBase)
		checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
		seed := pad(researchNotesFileMaxBytes)
		if len(seed) != researchNotesFileMaxBytes {
			t.Fatalf("seed has %d bytes", len(seed))
		}
		writeFile(t, checkPath, seed)
		_, err := rcheckRun(root, active, false)
		// The read passes; the append of step 2 puts the file over the bound,
		// so the merge read of step 3 refuses it. The check-run line stays.
		if err != nil && strings.Contains(err.Error(), fmt.Sprintf("check: check.jsonl is %d bytes", researchNotesFileMaxBytes)) {
			t.Fatalf("a file of %d bytes was refused by the read: %v", researchNotesFileMaxBytes, err)
		}
		data := rtoolRead(t, checkPath)
		if !strings.HasPrefix(data, seed) || !strings.Contains(data[len(seed):], `"kind":"check-run"`) {
			t.Errorf("check.jsonl has no new check-run line after the seed")
		}
		rtoolWantErr(t, err, "data", "check.jsonl is", "")
	})
	t.Run("one byte over the bound", func(t *testing.T) {
		root, file, active := rcheckSetup(t, rcheckBase)
		checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
		seed := pad(researchNotesFileMaxBytes + 1)
		writeFile(t, checkPath, seed)
		_, err := rcheckRun(root, active, false)
		rtoolWantErr(t, err, "data", fmt.Sprintf("check: check.jsonl is %d bytes, limit %d", researchNotesFileMaxBytes+1, researchNotesFileMaxBytes), researchCheckBoundSuggestion)
		if got := rtoolRead(t, checkPath); got != seed {
			t.Error("check.jsonl changed")
		}
		if got := rtoolRead(t, file); got != rcheckBase {
			t.Errorf("the research file changed:\n%s", got)
		}
	})
}

func TestResearchCheckWriteFailures(t *testing.T) {
	root, file, active := rcheckSetup(t, rcheckBase)
	old := researchRename
	researchRename = func(from, to string) error {
		if data, err := os.ReadFile(from); err == nil && bytes.Contains(data, []byte("**Validation:** questions")) {
			return errors.New("rename denied")
		}
		return old(from, to)
	}
	t.Cleanup(func() { researchRename = old })
	_, err := rcheckRun(root, active, true)
	rtoolWantErr(t, err, "infra", "rename denied", fmt.Sprintf("Check the permissions of %s, then run the check again. This call counts as one round.", file))
	got := rtoolRead(t, file)
	if !strings.Contains(got, "**Status:** in progress\n") || !strings.Contains(got, "**Validation:** not checked\n") {
		t.Errorf("status or Validation line changed:\n%s", got)
	}
	if lines := rcheckLines(t, file); len(lines) != 1 || !strings.Contains(lines[0], `"kind":"check-run"`) {
		t.Errorf("check.jsonl = %q, want the check-run line of the call", lines)
	}
}

func TestResearchCheckValidationLine(t *testing.T) {
	root, file, active := rcheckSetup(t, rcheckBase)
	out := rcheckMust(t, root, active, false)
	want := "**Validation:** questions 2, answered 1, gaps 1, claims 1, unsourced 0, no quote 0, quotes not found 0, quotes unverified 0, checked 2026-12-20T13:57:00Z"
	if out.ValidationLine != want {
		t.Errorf("validationLine = %q, want %q", out.ValidationLine, want)
	}
	if got := rtoolRead(t, file); !strings.Contains(got, "\n"+want+"\n") || strings.Contains(got, "not checked") {
		t.Errorf("the file does not hold the new Validation line:\n%s", got)
	}

	// Each count: an unsourced claim with no quote, and a not-found quote.
	body := rcheckReplace(t, rcheckBase, "### Q2\n", "- An unsourced claim\n\n### Q2\n")
	body = rcheckReplace(t, body, "\"keeps at most 100 entries\"", "\"keeps at most 200 entries\"")
	root, _, active = rcheckSetup(t, body)
	out = rcheckMust(t, root, active, false)
	want = "**Validation:** questions 2, answered 0, gaps 2, claims 1, unsourced 1, no quote 1, quotes not found 1, quotes unverified 0, checked 2026-12-20T13:57:00Z"
	if out.ValidationLine != want {
		t.Errorf("validationLine = %q, want %q", out.ValidationLine, want)
	}

	// A file with no Validation line gets it after the Status line.
	body = rcheckReplace(t, rcheckBase, "**Validation:** not checked\n\n", "")
	root, file, active = rcheckSetup(t, body)
	rcheckMust(t, root, active, false)
	if got := rtoolRead(t, file); !strings.Contains(got, "**Status:** in progress\n\n**Validation:** questions 2,") || !strings.Contains(got, "checked 2026-12-20T13:57:00Z\n\n**Started:**") {
		t.Errorf("the Validation line is not after the Status line:\n%s", got)
	}
}

func TestResearchCheckSideEffects(t *testing.T) {
	// Q1 has notes: a code source and a claim whose quote is not in the file.
	// The ### Q1 block of the file holds a hand edit.
	body := rcheckReplace(t, rcheckBase, "- The cache keeps 100 entries [S1] — \"keeps at most 100 entries\"\n", "- The cache keeps 100 entries [S1] — \"keeps at most 100 entries\"\n\nHand note.\n")
	root, file, active := rcheckSetup(t, body)
	notes := researchNotesDir(file)
	var w1 bytes.Buffer
	for _, it := range []ResearchNoteItem{
		{Kind: "source", ID: "w1-s1", Title: "LRU code", Location: "src/lru.go:2", SourceKind: "code", Date: "undated"},
		{Kind: "claim", Q: "Q1", Text: "The cache holds 200 entries", Sources: []string{"w1-s1"}, Quote: "holds 200 entries"},
	} {
		line, _ := json.Marshal(it)
		w1.Write(line)
		w1.WriteByte('\n')
	}
	writeFile(t, filepath.Join(notes, "w1.jsonl"), w1.String())

	out := rcheckMust(t, root, active, true)
	got := rtoolRead(t, file)

	// check.jsonl: one quote-check line and one check-run line, appended.
	lines := rcheckLines(t, file)
	if len(lines) != 2 || !strings.Contains(lines[0], `"kind":"quote-check"`) || !strings.Contains(lines[0], `"result":"not-found"`) ||
		!strings.Contains(lines[0], `"source":"S1"`) || !strings.Contains(lines[1], `"kind":"check-run","at":"2026-12-20T13:57:00Z","final":true`) {
		t.Errorf("check.jsonl = %q", lines)
	}
	// The claim with a not-found quote is a Gap line.
	if !strings.Contains(got, "Gap: quote not found in S1: The cache holds 200 entries") || out.ClaimsToGap != 1 {
		t.Errorf("claimsToGap %d, file:\n%s", out.ClaimsToGap, got)
	}
	// The merge rebuilt the ### Q1 block: the hand edit is gone.
	if strings.Contains(got, "Hand note.") {
		t.Errorf("the hand edit in a block with notes stayed:\n%s", got)
	}
	// The Validation line replaced the old one.
	if strings.Contains(got, "**Validation:** not checked") || !strings.Contains(got, "\n"+out.ValidationLine+"\n") {
		t.Errorf("Validation line not replaced:\n%s", got)
	}
	// final true with a failed check: partial, and the notes folder stays.
	if out.Status != "partial" || !strings.Contains(got, "**Status:** partial\n") {
		t.Errorf("status %q, file:\n%s", out.Status, got)
	}
	if !rcheckHas(out.FailedChecks, researchRuleQuoteNotFound, "Findings", "Q1") {
		t.Errorf("failedChecks = %+v, want quote-not-found for Q1", out.FailedChecks)
	}
	if _, err := os.Stat(filepath.Join(notes, "w1.jsonl")); err != nil {
		t.Errorf("the notes folder of a partial file is gone: %v", err)
	}
	// The output holds each of the 9 fields.
	raw, _ := json.Marshal(out)
	for _, f := range []string{"validationLine", "complete", "status", "claimsToGap", "quotesUnverified", "gaps", "checkRuns", "failedChecks", "next"} {
		if !bytes.Contains(raw, []byte(`"`+f+`":`)) {
			t.Errorf("output lacks %s: %s", f, raw)
		}
	}
}

func TestResearchCheckFinalFalseKeepsStatus(t *testing.T) {
	body := rcheckReplace(t, rcheckBase, "**Status:** in progress", "**Status:** polishing")
	root, file, active := rcheckSetup(t, body)
	out := rcheckMust(t, root, active, false)
	if out.Status != "polishing" || !strings.Contains(rtoolRead(t, file), "**Status:** polishing\n") {
		t.Errorf("status %q, want polishing unchanged", out.Status)
	}
	raw, _ := json.Marshal(out)
	if !bytes.Contains(raw, []byte(`"failedChecks":[]`)) {
		t.Errorf("failedChecks is not an empty list: %s", raw)
	}
}

func TestResearchCheckSecondRoundAfterNotFound(t *testing.T) {
	// Round 1 turns the claim of Q1 into a Gap line. Round 2 sees the Gap line:
	// it writes no second quote-check line, and S1 still counts as used.
	body := rcheckReplace(t, rcheckBase, "\"keeps at most 100 entries\"", "\"keeps at most 200 entries\"")
	body = rcheckReplace(t, body, "| w1 | Q1 | grep lru | useful |\n", "| w1 | Q1 | grep lru | useful |\n| w1 | Q1 | grep cache | empty |\n")
	root, file, active := rcheckSetup(t, body)
	first := rcheckMust(t, root, active, false)
	if first.CheckRuns != 1 || first.Next != researchNextCheckRound || !rcheckHas(first.FailedChecks, researchRuleQuoteNotFound, "Findings", "Q1") {
		t.Fatalf("round 1: checkRuns %d next %q failed %+v", first.CheckRuns, first.Next, first.FailedChecks)
	}
	second := rcheckMust(t, root, active, false)
	if second.CheckRuns != 2 {
		t.Errorf("round 2: checkRuns %d, want 2", second.CheckRuns)
	}
	if rcheckHas(second.FailedChecks, researchRuleSourcesUsed, "Sources", "") || rcheckHas(second.FailedChecks, researchRuleQuoteNotFound, "Findings", "Q1") {
		t.Errorf("round 2: failedChecks = %+v, want no sources-used and no quote-not-found", second.FailedChecks)
	}
	if len(second.FailedChecks) != 0 || second.Next != researchNextCheckPass {
		t.Errorf("round 2: failed %+v next %q, want none and the pass text", second.FailedChecks, second.Next)
	}
	lines := rcheckLines(t, file)
	quoteChecks := 0
	for _, l := range lines {
		if strings.Contains(l, `"kind":"quote-check"`) {
			quoteChecks++
		}
	}
	if len(lines) != 3 || quoteChecks != 1 {
		t.Errorf("check.jsonl = %q, want 1 quote-check line and 2 check-run lines", lines)
	}
}

func TestResearchCheckOutputRender(t *testing.T) {
	root, _, active := rcheckSetup(t, rcheckReplace(t, rcheckBase, "- Who owns the cache?\n", "1. who owns the scope list\n"))
	s := mcpserver.New("test", "0.0.0-test")
	mcpserver.Register(s, "research", researchDescription,
		mcpserver.Annotations{Title: "Research file store", ReadOnly: true, Idempotent: true, OpenWorld: false},
		func(_ mcpserver.Ctx, in ResearchIn) (any, error) {
			return researchRun(root, func() (string, error) { return active, nil }, in)
		})
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	call := func(in ResearchIn) string {
		t.Helper()
		args, _ := json.Marshal(in)
		res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "research", Arguments: json.RawMessage(args)})
		if err != nil || res.IsError {
			t.Fatalf("CallTool: err %v result %+v", err, res)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	text := call(ResearchIn{Action: "check", Topic: "topic"})
	for _, want := range []string{"validationLine", "questions 2", "- complete: false", "- status: in progress", "- claimsToGap: 0", "- quotesUnverified: 0",
		"- gaps: 1", "- checkRuns: 1", "failedChecks", researchRuleOpenqBullets, "Open questions", "who owns the scope list", researchNextCheckRound} {
		if !strings.Contains(text, want) {
			t.Errorf("check output does not hold %q:\n%s", want, text)
		}
	}
	// No failed check: the empty list and the zero counts still show.
	writeFile(t, rtoolFile(root, "2026-12-20-topic.md"), rcheckBase)
	text = call(ResearchIn{Action: "check", Topic: "topic"})
	for _, want := range []string{"failedChecks", "- complete: false", "- claimsToGap: 0", "- checkRuns: 2", researchNextCheckPass} {
		if !strings.Contains(text, want) {
			t.Errorf("check output does not hold %q:\n%s", want, text)
		}
	}
}
