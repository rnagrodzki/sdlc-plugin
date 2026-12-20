package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// rnoteRows is a Sub-questions body of three rows.
const rnoteRows = "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | First? | web | open |\n| Q2 | Second? | code | open |\n| Q3 | Third? | web | open |"

// rnoteSetup creates the research file of "topic" with the three rows of
// rnoteRows and returns the root and the file path.
func rnoteSetup(t *testing.T) (root, file string) {
	t.Helper()
	root = rtoolRoot(t)
	file = rtoolContext(t, root, "topic")
	if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Sub-questions", Content: rtoolText(rnoteRows)}); err != nil {
		t.Fatalf("write Sub-questions: %v", err)
	}
	return root, file
}

// rnoteRun runs the research tool handler body against root.
func rnoteRun(root string, in ResearchIn) (any, error) {
	in.Topic = "topic"
	return researchRun(root, nil, in)
}

// rnoteNote sends items of worker and fails the test on an error.
func rnoteNote(t *testing.T, root, worker string, items ...ResearchNoteItem) ResearchNoteOut {
	t.Helper()
	out, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: worker, Items: items})
	if err != nil {
		t.Fatalf("note %s: %v", worker, err)
	}
	return out.(ResearchNoteOut)
}

// rnoteMerge runs the merge action and fails the test on an error.
func rnoteMerge(t *testing.T, root string) ResearchMergeOut {
	t.Helper()
	out, err := rnoteRun(root, ResearchIn{Action: "merge"})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	return out.(ResearchMergeOut)
}

func rnoteSource(id, loc string) ResearchNoteItem {
	return ResearchNoteItem{Kind: "source", ID: id, Title: "Title " + id, Location: loc, SourceKind: "doc", Date: "2026-11-02"}
}

func rnoteClaim(q, text, quote string, sources ...string) ResearchNoteItem {
	return ResearchNoteItem{Kind: "claim", Q: q, Text: text, Quote: quote, Sources: sources}
}

// rnoteLines returns the parsed lines of the notes file of worker.
func rnoteLines(t *testing.T, file, worker string) []ResearchNoteItem {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(researchNotesDir(file), worker+".jsonl"))
	if err != nil {
		t.Fatalf("read notes: %v", err)
	}
	var out []ResearchNoteItem
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var it ResearchNoteItem
		if err := json.Unmarshal([]byte(l), &it); err != nil {
			t.Fatalf("notes line %q: %v", l, err)
		}
		out = append(out, it)
	}
	return out
}

// rnoteNoNotes fails the test when the notes file of worker exists.
func rnoteNoNotes(t *testing.T, file, worker string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(researchNotesDir(file), worker+".jsonl")); err == nil {
		t.Errorf("notes file of %s written by a refused call", worker)
	}
}

// rnoteSeedFile writes a research file of "topic" from the skeleton with the
// Sub-questions rows, Findings, Sources rows and Search log rows given.
func rnoteSeedFile(t *testing.T, root, rows, findings, sources, searchLog string) string {
	t.Helper()
	s := rtoolSkeleton("topic")
	s = strings.Replace(s, "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n", "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n"+rows, 1)
	s = strings.Replace(s, "## Findings\n\n", "## Findings\n\n"+findings, 1)
	s = strings.Replace(s, "| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n", "| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n"+sources, 1)
	s = strings.Replace(s, "| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n", "| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n"+searchLog, 1)
	return rtoolSeed(t, root, "2026-12-20-topic.md", s)
}

func TestResearchNoteAppends(t *testing.T) {
	root, file := rnoteSetup(t)
	out := rnoteNote(t, root, "w1",
		rnoteClaim("Q1", "The cache keeps 100 entries.", "keeps at most 100 entries", "w1-s1"),
		rnoteSource("w1-s1", "internal/cache/lru.go:42"),
		ResearchNoteItem{Kind: "search", Q: "Q1", Query: "lru cache", Result: "useful"})
	want := filepath.Join(researchNotesDir(file), "w1.jsonl")
	if out.Appended != 3 || out.NotesFile != want || out.Next != researchNextNote || out.ResearchFile != file {
		t.Errorf("out = %+v", out)
	}
	if got := rnoteLines(t, file, "w1"); len(got) != 3 || got[0].Kind != "claim" || got[1].ID != "w1-s1" {
		t.Errorf("lines = %+v", got)
	}
	// A second call of the worker appends and may cite its earlier source.
	rnoteNote(t, root, "w1", rnoteClaim("Q2", "Also so.", "also", "w1-s1"))
	if got := rnoteLines(t, file, "w1"); len(got) != 4 {
		t.Errorf("lines after the second call = %d, want 4", len(got))
	}
}

func TestResearchNoteItemTable(t *testing.T) {
	gap := ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "No source."}
	cases := []struct {
		name  string
		items []ResearchNoteItem
		msg   string
		sugg  string
	}{
		{"unknown kind", []ResearchNoteItem{gap, {Kind: "fact", Q: "Q1", Text: "x"}}, "note: item 2 (fact): kind is not claim, inference, gap, conflict, source, search or quote-check",
			"Send kind of item 2 as one of claim, inference, gap, conflict, source, search or quote-check. Then send all items again."},
		{"check-run kind", []ResearchNoteItem{{Kind: "check-run"}}, "note: item 1 (check-run): kind is not", ""},
		{"q with no row", []ResearchNoteItem{{Kind: "gap", Q: "Q9", Text: "x"}}, "note: item 1 (gap): q Q9 has no Sub-questions row",
			"Send q of item 1 as the # cell of a Sub-questions row, for example Q1: the rows field of the context action lists them. Then send all items again."},
		{"claim without quote", []ResearchNoteItem{rnoteSource("w1-s1", "a"), rnoteClaim("Q1", "x", "", "w1-s1")}, "note: item 2 (claim): field quote is required",
			"Add quote to item 2: a claim item needs each of q, text, sources, quote. Then send all items again."},
		{"claim without sources", []ResearchNoteItem{rnoteClaim("Q1", "x", "q")}, "note: item 1 (claim): field sources is required", ""},
		{"claim with an unknown source", []ResearchNoteItem{rnoteClaim("Q1", "x", "q", "w1-s3")}, "note: item 1 (claim): source w1-s3 is not a source item of w1",
			"Add a source item with that id to this call, or cite in item 1 only ids that w1 sent as source items. Then send all items again."},
		{"claim with a source of another worker", []ResearchNoteItem{rnoteSource("w1-s1", "a"), rnoteClaim("Q1", "x", "q", "w2-s1")}, "source w2-s1 is not a source item of w1", ""},
		{"inference without text", []ResearchNoteItem{{Kind: "inference", Q: "Q1"}}, "note: item 1 (inference): field text is required", ""},
		{"gap with blank text", []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "  "}}, "note: item 1 (gap): field text is required", ""},
		{"conflict with 1 source", []ResearchNoteItem{rnoteSource("w1-s1", "a"), {Kind: "conflict", Q: "Q1", Text: "x", Sources: []string{"w1-s1"}}}, "note: item 2 (conflict): conflict lists 1 sources, at least 2",
			`List at least 2 source ids in sources of item 2, for example ["w1-s1","w1-s2"], or send it as a claim. Then send all items again.`},
		{"source id used in the call", []ResearchNoteItem{rnoteSource("w1-s1", "a"), rnoteSource("w1-s1", "b")}, "note: item 2 (source): id w1-s1 is already used by w1",
			"Give item 2 an id w1-s<n> that w1 has not sent yet, or drop the item and cite the source that holds the id. Then send all items again."},
		{"source without title", []ResearchNoteItem{{Kind: "source", ID: "w1-s1", Location: "a", SourceKind: "doc", Date: "undated"}}, "note: item 1 (source): field title is required",
			"Add title to item 1: a source item needs each of id, title, location, sourceKind, date. Then send all items again."},
		{"search without query", []ResearchNoteItem{{Kind: "search", Q: "Q1", Result: "useful"}}, "note: item 1 (search): field query is required", ""},
		{"quote-check with a bad source", []ResearchNoteItem{{Kind: "quote-check", Q: "Q1", Source: "w1-s1", Quote: "q", Result: "found"}}, "note: item 1 (quote-check): source w1-s1 is not S<n>",
			"Send source of item 1 as the S# cell of a Sources row of the research file, for example S1. Then send all items again."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, file := rnoteSetup(t)
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: c.items})
			rtoolWantErr(t, err, "domain", c.msg, c.sugg)
			rnoteNoNotes(t, file, "w1")
		})
	}

	t.Run("source id used in the notes file", func(t *testing.T) {
		root, file := rnoteSetup(t)
		rnoteNote(t, root, "w1", rnoteSource("w1-s1", "a"))
		_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{rnoteSource("w1-s1", "b")}})
		rtoolWantErr(t, err, "domain", "note: item 1 (source): id w1-s1 is already used by w1",
			"Give item 1 an id w1-s<n> that w1 has not sent yet, or drop the item and cite the source that holds the id. Then send all items again.")
		if got := rnoteLines(t, file, "w1"); len(got) != 1 {
			t.Errorf("lines = %d, want 1", len(got))
		}
	})
}

func TestResearchNoteValueRules(t *testing.T) {
	src := func(mod func(*ResearchNoteItem)) ResearchNoteItem {
		it := rnoteSource("w1-s1", "a")
		mod(&it)
		return it
	}
	type rule struct {
		field      string
		accepted   []ResearchNoteItem
		refused    ResearchNoteItem
		msg        string
		suggestion string
	}
	var kinds, results, checks []ResearchNoteItem
	for _, v := range []string{"primary", "secondary", "code", "doc", "internal"} {
		kinds = append(kinds, src(func(it *ResearchNoteItem) { it.SourceKind = v }))
	}
	for _, v := range []string{"useful", "empty", "weak"} {
		results = append(results, ResearchNoteItem{Kind: "search", Q: "Q1", Query: "q", Result: v})
	}
	for _, v := range []string{"found", "not-found", "unverified"} {
		checks = append(checks, ResearchNoteItem{Kind: "quote-check", Q: "Q1", Source: "S1", Quote: "q", Result: v})
	}
	rules := []rule{
		{"sourceKind", kinds, src(func(it *ResearchNoteItem) { it.SourceKind = "blog" }),
			"note: item 1 (source): sourceKind blog is not primary, secondary, code, doc or internal", "Send one of primary, secondary, code, doc or internal."},
		{"date", []ResearchNoteItem{src(func(it *ResearchNoteItem) { it.Date = "2026-02-28" }), src(func(it *ResearchNoteItem) { it.Date = "undated" })},
			src(func(it *ResearchNoteItem) { it.Date = "2026-02-30" }),
			"note: item 1 (source): date 2026-02-30 is not YYYY-MM-DD or undated", "Send the date as YYYY-MM-DD, or undated."},
		{"date upper case", nil, src(func(it *ResearchNoteItem) { it.Date = "Undated" }),
			"note: item 1 (source): date Undated is not YYYY-MM-DD or undated", "Send the date as YYYY-MM-DD, or undated."},
		{"search result", results, ResearchNoteItem{Kind: "search", Q: "Q1", Query: "q", Result: "great"},
			"note: item 1 (search): result great is not useful, empty or weak", "Send useful, empty or weak."},
		{"quote-check result", checks, ResearchNoteItem{Kind: "quote-check", Q: "Q1", Source: "S1", Quote: "q", Result: "maybe"},
			"note: item 1 (quote-check): result maybe is not found, not-found or unverified", "Send found, not-found or unverified."},
		{"id", []ResearchNoteItem{src(func(it *ResearchNoteItem) { it.ID = "w1-s12" })}, src(func(it *ResearchNoteItem) { it.ID = "w1-s0" }),
			"note: item 1 (source): id w1-s0 is not w1-s<n>", "Send the id as w1-s1, w1-s2 and so on."},
	}
	for _, r := range rules {
		t.Run(r.field, func(t *testing.T) {
			for _, it := range r.accepted {
				root, _ := rnoteSetup(t)
				if _, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{it}}); err != nil {
					t.Errorf("accepted value %+v refused: %v", it, err)
				}
			}
			root, file := rnoteSetup(t)
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{r.refused}})
			rtoolWantErr(t, err, "domain", r.msg, r.suggestion)
			rnoteNoNotes(t, file, "w1")
		})
	}
}

func TestResearchNoteFieldNotTaken(t *testing.T) {
	cases := []struct {
		name  string
		item  ResearchNoteItem
		msg   string
		field string
	}{
		{"quote on a gap", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "x", Quote: "q"}, "note: item 1 (gap): field quote is not taken by gap", "quote"},
		{"sources on a search", ResearchNoteItem{Kind: "search", Q: "Q1", Query: "q", Result: "useful", Sources: []string{"w1-s1"}}, "note: item 1 (search): field sources is not taken by search", "sources"},
		{"q on a source", ResearchNoteItem{Kind: "source", Q: "Q1", ID: "w1-s1", Title: "t", Location: "a", SourceKind: "doc", Date: "undated"}, "note: item 1 (source): field q is not taken by source", "q"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, file := rnoteSetup(t)
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{c.item}})
			rtoolWantErr(t, err, "domain", c.msg, fmt.Sprintf("Remove %s from item 1, then send all items again.", c.field))
			rnoteNoNotes(t, file, "w1")
		})
	}
}

func TestResearchNoteEchoMasked(t *testing.T) {
	const token = "Bearer abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJ"
	root, _ := rnoteSetup(t)
	for name, in := range map[string]ResearchIn{
		"worker id": {Action: "note", WorkerID: token, Items: []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "x"}}},
		"source id": {Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{rnoteSource(token, "a")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := rnoteRun(root, in)
			if err == nil {
				t.Fatal("got no error")
			}
			_, msg, _ := mcpserver.ErrorParts(err)
			if !strings.Contains(msg, "[REDACTED]") || strings.Contains(msg, "abcdefghij") {
				t.Errorf("msg %q, want the token masked", msg)
			}
			for _, part := range strings.Fields(msg) {
				if strings.Contains(part, "REDACTED") && len([]rune(part)) > researchEchoMaxRunes {
					t.Errorf("echoed value %q is over %d runes", part, researchEchoMaxRunes)
				}
			}
		})
	}
}

func TestResearchNoteListLimits(t *testing.T) {
	sources := func(n int) ([]ResearchNoteItem, []string) {
		var items []ResearchNoteItem
		var ids []string
		for i := 1; i <= n; i++ {
			id := fmt.Sprintf("w1-s%d", i)
			items = append(items, rnoteSource(id, fmt.Sprintf("https://example.com/%d", i)))
			ids = append(ids, id)
		}
		return items, ids
	}
	gaps := func(n int) []ResearchNoteItem {
		items := make([]ResearchNoteItem, n)
		for i := range items {
			items[i] = ResearchNoteItem{Kind: "gap", Q: "Q1", Text: fmt.Sprintf("gap %d", i)}
		}
		return items
	}

	t.Run("20 sources", func(t *testing.T) {
		root, _ := rnoteSetup(t)
		items, ids := sources(20)
		rnoteNote(t, root, "w1", append(items, rnoteClaim("Q1", "x", "q", ids...))...)
	})
	t.Run("21 sources", func(t *testing.T) {
		root, file := rnoteSetup(t)
		items, ids := sources(21)
		_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: append(items, rnoteClaim("Q1", "x", "q", ids...))})
		rtoolWantErr(t, err, "domain", "note: item 22 lists 21 sources, limit 20", "Keep the 20 strongest sources of item 22.")
		rnoteNoNotes(t, file, "w1")
	})
	t.Run("repeated source id", func(t *testing.T) {
		root, file := rnoteSetup(t)
		_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{rnoteSource("w1-s1", "a"), rnoteClaim("Q1", "x", "q", "w1-s1", "w1-s1")}})
		rtoolWantErr(t, err, "domain", "note: item 2 lists source w1-s1 twice", "Remove the repeated source id from item 2.")
		rnoteNoNotes(t, file, "w1")
	})
	for _, n := range []int{0, 201} {
		t.Run(fmt.Sprintf("%d items", n), func(t *testing.T) {
			root, file := rnoteSetup(t)
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: gaps(n)})
			rtoolWantErr(t, err, "domain", fmt.Sprintf("note: items holds %d items, limit 1 to 200", n), "Send 1 to 200 items in one call. Split a larger list into more calls.")
			rnoteNoNotes(t, file, "w1")
		})
	}
	t.Run("200 items", func(t *testing.T) {
		root, file := rnoteSetup(t)
		if out := rnoteNote(t, root, "w1", gaps(200)...); out.Appended != 200 {
			t.Errorf("appended = %d, want 200", out.Appended)
		}
		if got := rnoteLines(t, file, "w1"); len(got) != 200 {
			t.Errorf("lines = %d, want 200", len(got))
		}
	})
}

func TestResearchNoteCaps(t *testing.T) {
	root, file := rnoteSetup(t)
	over := func(n int) string { return strings.Repeat("a", n) + "b" }
	out := rnoteNote(t, root, "w1",
		ResearchNoteItem{Kind: "source", ID: "w1-s1", Title: over(researchTitleMaxRunes), Location: over(researchLocationMaxRunes), SourceKind: "doc", Date: "undated"},
		rnoteClaim("Q1", over(researchTextMaxRunes), over(researchQuoteMaxRunes), "w1-s1"),
		ResearchNoteItem{Kind: "search", Q: "Q1", Query: over(researchQueryMaxRunes), Result: "weak"},
		// A multi-byte character at the cut, and a token that the cut would split.
		ResearchNoteItem{Kind: "gap", Q: "Q1", Text: strings.Repeat("a", researchTextMaxRunes-1) + "ąę"},
		ResearchNoteItem{Kind: "inference", Q: "Q1", Text: strings.Repeat("a", researchTextMaxRunes-20) + " Bearer abcdefghijklmnopqrstuvwxyz0123456789"},
		ResearchNoteItem{Kind: "gap", Q: "Q2", Text: strings.Repeat("a", researchTextMaxRunes)},
	)
	got := rnoteLines(t, file, "w1")
	cut := func(n int) string { return strings.Repeat("a", n) + researchCutMarker }
	checks := []struct{ name, got, want string }{
		{"title", got[0].Title, cut(researchTitleMaxRunes)},
		{"location", got[0].Location, cut(researchLocationMaxRunes)},
		{"text", got[1].Text, cut(researchTextMaxRunes)},
		{"quote", got[1].Quote, cut(researchQuoteMaxRunes)},
		{"query", got[2].Query, cut(researchQueryMaxRunes)},
		{"multi-byte", got[3].Text, strings.Repeat("a", researchTextMaxRunes-1) + "ą" + researchCutMarker},
		{"at the cap", got[5].Text, strings.Repeat("a", researchTextMaxRunes)},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q (%d runes), want %q", c.name, c.got, len([]rune(c.got)), c.want)
		}
	}
	if masked := got[4].Text; strings.Contains(masked, "abcdefghij") || !strings.Contains(masked, "[REDACTED]") {
		t.Errorf("inference text %q, want the token masked before the cut", masked)
	}
	// Each cut field gives one warning; a value at the cap or under it after
	// masking gives none.
	w := func(item int, kind, field string, max int) string {
		return fmt.Sprintf("item %d (%s): %s cut to %d characters (was %d); the stored value ends with %q", item, kind, field, max, max+1, researchCutMarker)
	}
	wantWarnings := []string{
		w(1, "source", "title", researchTitleMaxRunes),
		w(1, "source", "location", researchLocationMaxRunes),
		w(2, "claim", "text", researchTextMaxRunes),
		w(2, "claim", "quote", researchQuoteMaxRunes),
		w(3, "search", "query", researchQueryMaxRunes),
		w(4, "gap", "text", researchTextMaxRunes),
	}
	if strings.Join(out.Warnings, "\n") != strings.Join(wantWarnings, "\n") {
		t.Errorf("warnings =\n%s\nwant\n%s", strings.Join(out.Warnings, "\n"), strings.Join(wantWarnings, "\n"))
	}
	if out := rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "short"}); out.Warnings != nil {
		t.Errorf("warnings of a call with no cut = %q, want none", out.Warnings)
	}
}

func TestResearchNoteFileLimit(t *testing.T) {
	item := ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "No source."}
	line, _ := json.Marshal(item)
	lineLen := len(line) + 1
	for _, c := range []struct {
		name string
		fill int
		ok   bool
	}{
		{"1048576 bytes", researchNotesFileMaxBytes - lineLen, true},
		{"1048577 bytes", researchNotesFileMaxBytes - lineLen + 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, file := rnoteSetup(t)
			notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
			// One valid notes line of c.fill bytes, its line end included.
			pad := `{"kind":"gap","q":"Q1","text":""}`
			seed := pad[:len(pad)-2] + strings.Repeat("x", c.fill-1-len(pad)) + `"}` + "\n"
			writeFile(t, notes, seed)
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{item}})
			data, _ := os.ReadFile(notes)
			if c.ok {
				if err != nil {
					t.Fatalf("note: %v", err)
				}
				if len(data) != researchNotesFileMaxBytes {
					t.Errorf("file is %d bytes, want %d", len(data), researchNotesFileMaxBytes)
				}
				return
			}
			rtoolWantErr(t, err, "data", "note: notes file w1.jsonl is 1048577 bytes, limit 1048576", "Start the next worker with a new worker id.")
			if string(data) != seed {
				t.Error("the notes file changed")
			}
		})
	}
}

func TestResearchNoteMkdirFailure(t *testing.T) {
	root, file := rnoteSetup(t)
	old := researchMkdirAll
	researchMkdirAll = func(string, os.FileMode) error { return fs.ErrPermission }
	t.Cleanup(func() { researchMkdirAll = old })
	_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "x"}}})
	dir := researchNotesDir(file)
	rtoolWantErr(t, err, "infra", "note: "+dir, fmt.Sprintf("Check the permissions of %s, then send the items again.", dir))
	if _, err := os.Stat(dir); err == nil {
		t.Error("notes folder created")
	}
}

func TestResearchNoteAppendFailure(t *testing.T) {
	root, file := rnoteSetup(t)
	old := researchOpenAppend
	researchOpenAppend = func(string, int, os.FileMode) (*os.File, error) { return nil, fs.ErrPermission }
	t.Cleanup(func() { researchOpenAppend = old })
	_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "x"}}})
	notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
	rtoolWantErr(t, err, "infra", "note: "+notes, fmt.Sprintf("Check the permissions of %s, then send the items again.", notes))
	rnoteNoNotes(t, file, "w1")
}

// A middle notes line that does not parse refuses the note call, as the merge
// refuses it, so a damaged source line cannot hide a used source id.
func TestResearchNoteBadMiddleLine(t *testing.T) {
	root, file := rnoteSetup(t)
	notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
	seed := `{"kind":"source","id":"w1-s1"` + "\n" + `{"kind":"gap","q":"Q1","text":"a"}` + "\n"
	writeFile(t, notes, seed)
	_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{rnoteSource("w1-s1", "b")}})
	rtoolWantErr(t, err, "data", "note: notes file "+notes+" line 1 does not parse: unexpected end of JSON input",
		fmt.Sprintf("Back up %s, delete or repair line 1 of it, then run the note again.", notes))
	var de *mcpserver.DataError
	var se *json.SyntaxError
	if !errors.As(err, &de) || !errors.As(err, &se) {
		t.Errorf("err = %v, want a DataError with the json.SyntaxError cause", err)
	}
	if data, _ := os.ReadFile(notes); string(data) != seed {
		t.Errorf("notes file changed: %q", data)
	}
}

// A failed write rolls back with Truncate; a failed rollback is joined to the
// write error and names the state left on disk.
func TestResearchNoteRollbackFailure(t *testing.T) {
	root, file := rnoteSetup(t)
	notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
	writeFile(t, notes, `{"kind":"gap","q":"Q1","text":"a"}`+"\n")
	old := researchOpenAppend
	// A read-only handle fails both the Write and the Truncate.
	researchOpenAppend = func(name string, _ int, _ os.FileMode) (*os.File, error) { return os.Open(name) }
	t.Cleanup(func() { researchOpenAppend = old })
	_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap", Q: "Q2", Text: "b"}}})
	rtoolWantErr(t, err, "infra", "the file may end with a part line that the next note call drops",
		fmt.Sprintf("Check the permissions of %s, then send the items again.", notes))
	if _, msg, _ := mcpserver.ErrorParts(err); !strings.Contains(msg, "note: "+notes+": write ") || !strings.Contains(msg, "; rollback to 35 bytes failed") || strings.Contains(msg, "\n") {
		t.Errorf("msg = %q, want the write error and the rollback error on one line", msg)
	}
}

func TestResearchNoteRefusedStatus(t *testing.T) {
	for _, status := range []string{"complete", "partial"} {
		t.Run(status, func(t *testing.T) {
			root := rtoolRoot(t)
			file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "", "", "")
			if err := researchSetStatus(file, status); err != nil {
				t.Fatal(err)
			}
			_, err := rnoteRun(root, ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "x"}}})
			rtoolWantErr(t, err, "domain", "note: the research file is "+status+". Notes are not accepted",
				"Call research with action context, this topic and fresh true to start a new file, or call research with action write, this topic and researchStatus in progress to reopen this file.")
			rnoteNoNotes(t, file, "w1")
		})
	}
}

func TestResearchNoteIncompleteLastLine(t *testing.T) {
	root, file := rnoteSetup(t)
	notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
	first := `{"kind":"gap","q":"Q1","text":"a"}`
	writeFile(t, notes, first+"\n"+`{"kind":"ga`)
	noted := rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q2", Text: "b"})
	data, _ := os.ReadFile(notes)
	if want := first + "\n" + `{"kind":"gap","q":"Q2","text":"b"}` + "\n"; string(data) != want {
		t.Errorf("notes file = %q, want the cut line gone and the new line on its own line %q", data, want)
	}
	wantWarning := notes + ": the last line (line 2, 11 bytes) had no line end and did not parse (unexpected end of JSON input), so it was dropped before the append. A write of w1 stopped part way: send its items again if this call does not hold them."
	if len(noted.Warnings) != 1 || noted.Warnings[0] != wantWarning {
		t.Errorf("warnings = %q, want [%q]", noted.Warnings, wantWarning)
	}
	out := rnoteMerge(t, root)
	if out.Rows.Gap != 2 {
		t.Errorf("rows = %+v, want 2 gap rows", out.Rows)
	}

	// A complete last line with no line end keeps its line.
	writeFile(t, notes, first)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q3", Text: "c"})
	if data, _ := os.ReadFile(notes); string(data) != first+"\n"+`{"kind":"gap","q":"Q3","text":"c"}`+"\n" {
		t.Errorf("notes file = %q", data)
	}
}

func TestResearchMergeBuildsSections(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1",
		rnoteClaim("Q1", "The cache keeps 100 entries.", "keeps at most 100 entries", "w1-s1"),
		rnoteSource("w1-s1", "internal/cache/lru.go:42"),
		ResearchNoteItem{Kind: "inference", Q: "Q1", Text: "So it is small."},
		ResearchNoteItem{Kind: "search", Q: "Q1", Query: "lru | cache", Result: "useful"})
	rnoteNote(t, root, "w2",
		rnoteSource("w2-s1", "https://example.com/a"),
		rnoteSource("w2-s2", "https://example.com/b"),
		ResearchNoteItem{Kind: "conflict", Q: "Q2", Text: "Two sources disagree.", Sources: []string{"w2-s1", "w2-s2"}},
		ResearchNoteItem{Kind: "gap", Q: "Q3", Text: "No source found.\n## Injected"},
		ResearchNoteItem{Kind: "search", Q: "Q3", Query: "nothing", Result: "empty"})
	out := rnoteMerge(t, root)
	if out.Merged != 9 || out.SourcesDeduped != 0 || out.ClaimsToGap != 0 || out.Next != researchNextMerge {
		t.Errorf("out = %+v", out)
	}
	if out.Rows.Answered != 1 || out.Rows.Gap != 1 || out.Rows.Open != 1 {
		t.Errorf("rows = %+v, want 1 answered, 1 gap, 1 open", out.Rows)
	}
	got := rtoolRead(t, file)
	sections := rtoolSections(got)
	wantFindings := "\n### Q1\n\n- The cache keeps 100 entries. [S1] — \"keeps at most 100 entries\"\n\nInference: So it is small.\n\n" +
		"### Q2\n\nConflict: Two sources disagree. [S2] [S3]\n\n### Q3\n\nGap: No source found. ## Injected\n\n"
	if sections["Findings"] != wantFindings {
		t.Errorf("Findings = %q, want %q", sections["Findings"], wantFindings)
	}
	wantSources := "\n| S# | Title | Location | Kind | Date | Used by |\n|---|---|---|---|---|---|\n" +
		"| S1 | Title w1-s1 | internal/cache/lru.go:42 | doc | 2026-11-02 | w1:Q1 |\n" +
		"| S2 | Title w2-s1 | https://example.com/a | doc | 2026-11-02 | w2:Q2 |\n" +
		"| S3 | Title w2-s2 | https://example.com/b | doc | 2026-11-02 | w2:Q2 |\n\n"
	if sections["Sources"] != wantSources {
		t.Errorf("Sources = %q, want %q", sections["Sources"], wantSources)
	}
	wantLog := "\n| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n| w1 | Q1 | lru \\| cache | useful |\n| w2 | Q3 | nothing | empty |\n\n"
	if sections["Search log"] != wantLog {
		t.Errorf("Search log = %q, want %q", sections["Search log"], wantLog)
	}
	if !strings.Contains(sections["Sub-questions"], "| Q1 | First? | web | answered |\n| Q2 | Second? | code | open |\n| Q3 | Third? | web | gap |") {
		t.Errorf("Sub-questions = %q", sections["Sub-questions"])
	}
	if strings.Contains(got, "\n## Injected") {
		t.Error("a note line added a section heading")
	}
	merge, _ := os.ReadFile(filepath.Join(researchNotesDir(file), researchMergeFile))
	if string(merge) != `{"w1.jsonl":4,"w2.jsonl":5}`+"\n" {
		t.Errorf("merge.json = %s", merge)
	}
	if n, _, _ := researchUnmergedNotes(researchNotesDir(file)); n != 0 {
		t.Errorf("unmerged after merge = %d, want 0", n)
	}
}

func TestResearchMergeTwice(t *testing.T) {
	root, file := rnoteSetup(t)
	for _, w := range []string{"w10", "w2", "w1"} {
		rnoteNote(t, root, w,
			rnoteSource(w+"-s1", "https://example.com/"+w),
			rnoteClaim("Q1", "Claim of "+w+".", "quote "+w, w+"-s1"),
			ResearchNoteItem{Kind: "search", Q: "Q1", Query: "query " + w, Result: "useful"})
	}
	writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile),
		`{"kind":"quote-check","q":"Q1","source":"S2","quote":"quote w2","result":"not-found"}`+"\n"+`{"kind":"check-run"}`+"\n")
	first := rnoteMerge(t, root)
	once := rtoolRead(t, file)
	second := rnoteMerge(t, root)
	if twice := rtoolRead(t, file); twice != once {
		t.Errorf("the second merge changed the file:\n%s\nwas:\n%s", twice, once)
	}
	if first.Merged != 9 || second.Merged != 0 || second.ClaimsToGap != first.ClaimsToGap {
		t.Errorf("first %+v second %+v", first, second)
	}
	// Worker number order: w1, w2, then w10.
	for i, w := range []string{"w1", "w2", "w10"} {
		if !strings.Contains(once, fmt.Sprintf("| S%d | Title %s-s1 |", i+1, w)) {
			t.Errorf("S%d is not the source of %s:\n%s", i+1, w, once)
		}
	}
	if !strings.Contains(once, "Gap: quote not found in S2: Claim of w2.") {
		t.Errorf("the not-found quote did not make a Gap line:\n%s", once)
	}
}

func TestResearchMergeSourceDedupe(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "HTTPS://Example.COM/a/?utm_source=x&id=7&fbclid=z#frag"), rnoteClaim("Q1", "One.", "one", "w1-s1"))
	rnoteNote(t, root, "w2", rnoteSource("w2-s1", "https://example.com/a?gclid=q&id=7"), rnoteClaim("Q2", "Two.", "two", "w2-s1"))
	out := rnoteMerge(t, root)
	got := rtoolRead(t, file)
	if out.SourcesDeduped != 1 || strings.Count(got, "| S1 |") != 1 || strings.Contains(got, "| S2 |") {
		t.Errorf("sourcesDeduped %d, file:\n%s", out.SourcesDeduped, got)
	}
	if !strings.Contains(got, "| doc | 2026-11-02 | w1:Q1, w2:Q2 |") {
		t.Errorf("Used by does not name both workers:\n%s", got)
	}
	if !strings.Contains(got, "- One. [S1]") || !strings.Contains(got, "- Two. [S1]") {
		t.Errorf("claims do not cite S1:\n%s", got)
	}
}

func TestResearchMergeDuplicateSourceRows(t *testing.T) {
	root := rtoolRoot(t)
	sources := "| S1 | Other | docs/b.md | doc | undated | |\n| S2 | A | docs/a.md:10 | doc | undated | w0:Q1 |\n| S7 | A again | docs/a.md:20 | doc | undated | |\n"
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "", sources, "")
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "docs/a.md:5"), rnoteClaim("Q1", "From a.", "a", "w1-s1"))
	out := rnoteMerge(t, root)
	got := rtoolRead(t, file)
	for _, want := range []string{
		"| S1 | Other | docs/b.md | doc | undated | |\n",
		"| S2 | A | docs/a.md:10 | doc | undated | w0:Q1, w1:Q1 |\n",
		"| S7 | A again | docs/a.md:20 | doc | undated | |\n",
		"- From a. [S2]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not hold %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "| S8 |") {
		t.Errorf("a new row was added:\n%s", got)
	}
	if !strings.Contains(strings.Join(out.Warnings, "|"), "Sources rows S2 and S7 hold the same location") {
		t.Errorf("warnings = %q", out.Warnings)
	}
}

func TestResearchMergeQuoteResults(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1",
		rnoteSource("w1-s1", "https://example.com/a"),
		rnoteClaim("Q1", "Found claim.", "found quote", "w1-s1"),
		rnoteClaim("Q1", "Missing claim.", "missing quote", "w1-s1"),
		rnoteClaim("Q2", "Unverified claim.", "web quote", "w1-s1"))
	rnoteNote(t, root, "verifier", ResearchNoteItem{Kind: "quote-check", Q: "Q2", Source: "S1", Quote: "web quote", Result: "unverified"})
	writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile),
		`{"kind":"check-run"}`+"\n"+
			`{"kind":"quote-check","q":"Q1","source":"S1","quote":"found quote","result":"found"}`+"\n"+
			`{"kind":"quote-check","q":"Q1","source":"S1","quote":"missing quote","result":"not-found"}`+"\n")
	out := rnoteMerge(t, root)
	got := rtoolRead(t, file)
	for _, want := range []string{
		"- Found claim. [S1] — \"found quote\"\n",
		"Gap: quote not found in S1: Missing claim.\n",
		"- Unverified claim. [S1] — \"web quote\" [unverified]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not hold %q:\n%s", want, got)
		}
	}
	if out.ClaimsToGap != 1 {
		t.Errorf("claimsToGap = %d, want 1", out.ClaimsToGap)
	}
}

func TestResearchMergeContinuedComplete(t *testing.T) {
	root := rtoolRoot(t)
	rows := "| Q1 | Old? | web | answered |\n| Q2 | New? | web | open |\n"
	findings := "### Q1\n\n- Old claim. [S1] — \"old\"\n\nA hand note.\n\n"
	sources := "| S1 | Old source | https://example.com/old | primary | 2025-01-01 | w1:Q1 |\n"
	searchLog := "| w1 | Q1 | old query | useful |\n"
	file := rnoteSeedFile(t, root, rows, findings, sources, searchLog)
	rnoteNote(t, root, "w3",
		rnoteSource("w3-s1", "https://example.com/new"),
		rnoteSource("w3-s2", "https://EXAMPLE.com/old/"),
		rnoteClaim("Q2", "New claim.", "new", "w3-s1", "w3-s2"),
		ResearchNoteItem{Kind: "search", Q: "Q2", Query: "new query", Result: "useful"})
	rnoteMerge(t, root)
	got := rtoolRead(t, file)
	sections := rtoolSections(got)
	if !strings.HasPrefix(sections["Findings"], "\n"+findings) {
		t.Errorf("the old Q1 block changed:\n%s", sections["Findings"])
	}
	for _, want := range []string{
		"### Q2\n\n- New claim. [S2] [S1] — \"new\"\n",
		"| S1 | Old source | https://example.com/old | primary | 2025-01-01 | w1:Q1, w3:Q2 |\n",
		"| S2 | Title w3-s1 | https://example.com/new | doc | 2026-11-02 | w3:Q2 |\n",
		"| w1 | Q1 | old query | useful |\n| w3 | Q2 | new query | useful |\n",
		"| Q1 | Old? | web | answered |\n| Q2 | New? | web | answered |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not hold %q:\n%s", want, got)
		}
	}
}

func TestResearchMergeQuoteCheckKeepsBlock(t *testing.T) {
	root := rtoolRoot(t)
	findings := "### Q1\n\n- Old claim. [S1] — \"old\"\n\n"
	file := rnoteSeedFile(t, root, "| Q1 | Old? | web | answered |\n", findings, "| S1 | Old | docs/a.md | doc | undated | w1:Q1 |\n", "")
	writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile),
		`{"kind":"quote-check","q":"Q1","source":"S1","quote":"old","result":"found"}`+"\n"+`{"kind":"check-run"}`+"\n")
	seed := rtoolRead(t, file)
	rnoteMerge(t, root)
	if got := rtoolRead(t, file); got != seed {
		t.Errorf("a check.jsonl line alone changed the file:\n%s", got)
	}

	// Results for claims of kept blocks apply in place; the rest of the block
	// stays, and a second merge changes nothing.
	t.Run("not-found and unverified", func(t *testing.T) {
		root := rtoolRoot(t)
		findings := "### Q1\n\n- Kept claim. [S1] — \"kept\"\n\nA hand note.\n\n- Lost claim. [S1] — \"lost\"\n\n- Web claim. [S1] — \"web\"\n\n"
		file := rnoteSeedFile(t, root, "| Q1 | Old? | web | answered |\n", findings, "| S1 | Old | docs/a.md | doc | undated | w1:Q1 |\n", "")
		writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile),
			`{"kind":"quote-check","q":"Q1","source":"S1","quote":"lost","result":"not-found"}`+"\n"+
				`{"kind":"quote-check","q":"Q1","source":"S1","quote":"web","result":"unverified"}`+"\n"+
				`{"kind":"quote-check","q":"Q1","source":"S1","quote":"kept","result":"found"}`+"\n")
		out := rnoteMerge(t, root)
		want := "\n### Q1\n\n- Kept claim. [S1] — \"kept\"\n\nA hand note.\n\nGap: quote not found in S1: Lost claim.\n\n- Web claim. [S1] — \"web\" [unverified]\n\n"
		once := rtoolRead(t, file)
		if got := rtoolSections(once)["Findings"]; got != want {
			t.Errorf("Findings = %q, want %q", got, want)
		}
		if out.ClaimsToGap != 1 {
			t.Errorf("claimsToGap = %d, want 1", out.ClaimsToGap)
		}
		rnoteMerge(t, root)
		if twice := rtoolRead(t, file); twice != once {
			t.Errorf("the second merge changed the file:\n%s", twice)
		}
	})
}

func TestResearchMergeSkipsCheckRun(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "None."})
	writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile), `{"kind":"check-run","q":"Q1","text":"not a finding"}`+"\n")
	out := rnoteMerge(t, root)
	got := rtoolRead(t, file)
	if strings.Contains(got, "not a finding") || out.Merged != 1 {
		t.Errorf("merged %d, file:\n%s", out.Merged, got)
	}
}

func TestResearchSubQuestionsTwoWriters(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "a"), rnoteClaim("Q1", "Yes.", "yes", "w1-s1"), ResearchNoteItem{Kind: "gap", Q: "Q2", Text: "None."})
	rnoteMerge(t, root)
	// The write sends a new row Q4, a changed Lane cell of Q1, and a Status
	// cell of Q2 that is not its state.
	write := "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | First? | code \\| web | answered |\n| Q2 | Second? | code | answered |\n| Q3 | Third? | web | open |\n| Q4 | Fourth? | web | open |"
	if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Sub-questions", Content: &write}); err != nil {
		t.Fatalf("write: %v", err)
	}
	out := rnoteMerge(t, root)
	doc, _, err := researchParse([]byte(rtoolRead(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	want := []ResearchRow{
		{"Q1", "First?", "code | web", "answered"},
		{"Q2", "Second?", "code", "gap"},
		{"Q3", "Third?", "web", "open"},
		{"Q4", "Fourth?", "web", "open"},
	}
	if fmt.Sprint(doc.Rows) != fmt.Sprint(want) {
		t.Errorf("rows = %v, want %v", doc.Rows, want)
	}
	for _, r := range doc.Rows {
		if r.Status != researchRowState(doc, r.ID) {
			t.Errorf("row %s status %q, want %q", r.ID, r.Status, researchRowState(doc, r.ID))
		}
	}
	if out.Rows.Answered != 1 || out.Rows.Gap != 1 || out.Rows.Open != 2 {
		t.Errorf("rows = %+v", out.Rows)
	}
	if !strings.Contains(rtoolRead(t, file), "| Q1 | First? | code \\| web | answered |") {
		t.Error("the Q1 row lost its escaped cell")
	}
}

func TestResearchMergeBadLine(t *testing.T) {
	t.Run("not the last line", func(t *testing.T) {
		root, file := rnoteSetup(t)
		notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
		writeFile(t, notes, "not json\n"+`{"kind":"gap","q":"Q1","text":"a"}`+"\n")
		seed := rtoolRead(t, file)
		_, err := rnoteRun(root, ResearchIn{Action: "merge"})
		_, msg, sugg := mcpserver.ErrorParts(err)
		if want := "merge: notes file " + notes + " line 1 does not parse: invalid character 'o' in literal null (expecting 'u')"; msg != want {
			t.Errorf("msg = %q, want %q", msg, want)
		}
		if want := fmt.Sprintf("Back up %s, delete or repair line 1 of it, then run the merge again.", notes); sugg != want {
			t.Errorf("suggestion = %q, want %q", sugg, want)
		}
		var de *mcpserver.DataError
		var se *json.SyntaxError
		if !errors.As(err, &de) || !errors.As(err, &se) {
			t.Errorf("err = %v, want a DataError with the json.SyntaxError cause", err)
		}
		if rtoolRead(t, file) != seed {
			t.Error("the research file changed")
		}
	})
	t.Run("unknown kind", func(t *testing.T) {
		root, file := rnoteSetup(t)
		notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
		writeFile(t, notes, `{"kind":"fact","q":"Q1","text":"a"}`+"\n")
		out := rnoteMerge(t, root)
		want := notes + " line 1: kind fact is not claim, inference, gap, conflict, source, search or quote-check: the line is skipped. Repair or delete the line by hand."
		if len(out.Warnings) != 1 || out.Warnings[0] != want {
			t.Errorf("warnings = %q, want [%q]", out.Warnings, want)
		}
	})
	t.Run("last line not complete", func(t *testing.T) {
		root, file := rnoteSetup(t)
		notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
		writeFile(t, notes, `{"kind":"gap","q":"Q1","text":"a"}`+"\n"+`{"kind":"ga`)
		out := rnoteMerge(t, root)
		want := notes + ": the last line (line 2) has no line end and does not parse (unexpected end of JSON input): it is skipped, so its item is not merged. The next note call of w1 drops it."
		if len(out.Warnings) != 1 || out.Warnings[0] != want {
			t.Errorf("warnings = %q, want [%q]", out.Warnings, want)
		}
		if !strings.Contains(rtoolRead(t, file), "Gap: a") {
			t.Error("the complete line is not merged")
		}
		if n, _, _ := researchUnmergedNotes(researchNotesDir(file)); n != 0 {
			t.Errorf("unmerged = %d, want 0", n)
		}
	})
}

func TestResearchMergeCheckFileLimit(t *testing.T) {
	for _, c := range []struct {
		size int
		ok   bool
	}{{researchNotesFileMaxBytes, true}, {researchNotesFileMaxBytes + 1, false}} {
		t.Run(fmt.Sprint(c.size), func(t *testing.T) {
			root, file := rnoteSetup(t)
			writeFile(t, filepath.Join(researchNotesDir(file), researchCheckFile), strings.Repeat(" ", c.size-1)+"\n")
			_, err := rnoteRun(root, ResearchIn{Action: "merge"})
			if c.ok {
				if err != nil {
					t.Errorf("merge: %v", err)
				}
				return
			}
			rtoolWantErr(t, err, "data", "check.jsonl is 1048577 bytes, limit 1048576",
				"Start a fresh research file, or delete check.jsonl by hand and run the check again.")
		})
	}
}

func TestResearchMergeReadFailure(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "None."})
	seed := rtoolRead(t, file)
	researchTestReadFile(t, func(string) ([]byte, error) {
		return nil, fmt.Errorf("denied: Bearer abcdefghijklmnopqrstuvwxyz0123456789")
	})
	_, err := rnoteRun(root, ResearchIn{Action: "merge"})
	rtoolWantErr(t, err, "infra", "merge: "+file+": ", researchMergeRetry(file))
	if _, msg, _ := mcpserver.ErrorParts(err); strings.Contains(msg, "abcdefghij") || !strings.Contains(msg, "[REDACTED]") {
		t.Errorf("the cause is not masked: %q", msg)
	}
	if got, _ := os.ReadFile(file); string(got) != seed {
		t.Error("the research file changed")
	}
}

func TestResearchMergeNotesReadFailure(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "None."})
	seed := rtoolRead(t, file)
	notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
	researchTestReadFile(t, func(p string) ([]byte, error) {
		if strings.HasSuffix(p, ".jsonl") {
			return nil, fs.ErrPermission
		}
		return os.ReadFile(p)
	})
	_, err := rnoteRun(root, ResearchIn{Action: "merge"})
	rtoolWantErr(t, err, "infra", "merge: "+notes+": ", researchMergeRetry(notes))
	if got, _ := os.ReadFile(file); string(got) != seed {
		t.Error("the research file changed")
	}
}

func TestResearchMergeWriteFailure(t *testing.T) {
	setup := func(t *testing.T) (root, file string) {
		root, file = rnoteSetup(t)
		rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "None."})
		return root, file
	}
	failRename := func(t *testing.T, match func(string) bool) {
		old := researchRename
		researchRename = func(from, to string) error {
			if match(to) {
				return fs.ErrPermission
			}
			return old(from, to)
		}
		t.Cleanup(func() { researchRename = old })
	}
	mergePath := func(file string) string { return filepath.Join(researchNotesDir(file), researchMergeFile) }

	t.Run("step 2", func(t *testing.T) {
		root, file := setup(t)
		seed := rtoolRead(t, file)
		failRename(t, func(string) bool { return true })
		_, err := rnoteRun(root, ResearchIn{Action: "merge"})
		rtoolWantErr(t, err, "infra", "merge: "+file, researchMergeRetry(file))
		if rtoolRead(t, file) != seed {
			t.Error("the research file changed")
		}
		if _, err := os.Stat(mergePath(file)); err == nil {
			t.Error("merge.json written after a failed research file write")
		}
	})
	t.Run("step 3", func(t *testing.T) {
		root, file := setup(t)
		failRename(t, func(to string) bool { return strings.HasSuffix(to, researchMergeFile) })
		_, err := rnoteRun(root, ResearchIn{Action: "merge"})
		rtoolWantErr(t, err, "infra", "merge: "+mergePath(file), researchMergeRetry(mergePath(file)))
		if !strings.Contains(rtoolRead(t, file), "Gap: None.") {
			t.Error("the research file of step 2 is not stored")
		}
		if n, _, _ := researchUnmergedNotes(researchNotesDir(file)); n != 1 {
			t.Errorf("unmerged = %d, want 1 so the resume rule merges again", n)
		}
	})
}

func TestResearchMergeNoNotes(t *testing.T) {
	root, file := rnoteSetup(t)
	seed := rtoolRead(t, file)
	out := rnoteMerge(t, root)
	if got := rtoolRead(t, file); got != seed {
		t.Errorf("a merge with no notes changed the file:\n%s", got)
	}
	if out.Merged != 0 || out.Rows.Open != 3 {
		t.Errorf("out = %+v", out)
	}
	if _, err := os.Stat(researchNotesDir(file)); err == nil {
		t.Error("the merge created a notes folder")
	}
}

func TestResearchMergeNormalizeLocation(t *testing.T) {
	cases := []struct{ a, b string }{
		{"https://example.com/a#part", "https://example.com/a"},
		{"https://example.com/a?utm_source=x&utm_medium=y", "https://example.com/a"},
		{"https://example.com/a?fbclid=1&q=2&gclid=3", "https://example.com/a?q=2"},
		{"HTTPS://EXAMPLE.COM/A", "https://example.com/A"},
		{"https://example.com/a/", "https://example.com/a"},
		{"internal/cache/lru.go:42", "internal/cache/lru.go"},
		{"internal/cache/lru.go:42-50", "internal/cache/lru.go"},
		{"docs/guide/", "docs/guide"},
		{"https://example.com:8080", "https://example.com:8080"},
	}
	for _, c := range cases {
		if got, want := researchNormalizeLocation(c.a), researchNormalizeLocation(c.b); got != want {
			t.Errorf("%q gives %q, %q gives %q: want one key", c.a, got, c.b, want)
		}
	}
	if got := researchNormalizeLocation("https://example.com:8080"); got != "https://example.com:8080" {
		t.Errorf("a URL port is dropped: %q", got)
	}
	if researchNormalizeLocation("https://example.com/a") == researchNormalizeLocation("https://example.com/b") {
		t.Error("two paths give one key")
	}
}

// TestResearchMergeOutputRender calls the note and merge actions through the
// real RegisterResearchTools registration and checks the rendered Markdown:
// each count when it is 0 and when it is not, the warnings section when it is
// set and its absence when it is empty, and the path keys.
func TestResearchMergeOutputRender(t *testing.T) {
	rtoolRoot(t)        // the clock and layer stubs
	root := cardRepo(t) // a git repo as the working folder: worktree.MainRoot finds it
	file := rtoolContext(t, root, "topic")
	if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Sub-questions", Content: rtoolText(rnoteRows)}); err != nil {
		t.Fatalf("write Sub-questions: %v", err)
	}
	s := mcpserver.New("test", "0.0.0-test")
	RegisterResearchTools(s)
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
		in.Topic = "topic"
		args, _ := json.Marshal(in)
		res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "research", Arguments: json.RawMessage(args)})
		if err != nil || res.IsError {
			t.Fatalf("CallTool: err %v result %+v", err, res)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	want := func(name, text string, holds []string, lacks []string) {
		t.Helper()
		for _, w := range holds {
			if !strings.Contains(text, w) {
				t.Errorf("%s output does not hold %q:\n%s", name, w, text)
			}
		}
		for _, w := range lacks {
			if strings.Contains(text, w) {
				t.Errorf("%s output holds %q:\n%s", name, w, text)
			}
		}
	}
	notesDir := researchNotesDir(file)

	// Empty path: no notes folder. Every count is 0 and the warning names the
	// missing folder.
	want("empty merge", call(ResearchIn{Action: "merge"}),
		[]string{"- researchFile: " + file, "- merged: 0", "- sourcesDeduped: 0", "- claimsToGap: 0", "- answered: 0", "- gap: 0", "- open: 3",
			"## Warnings", "notes folder " + notesDir + " does not exist", researchNextMerge}, nil)

	// Note with no cut: no warnings section. Note with a cut: the warning.
	want("note", call(ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{
		rnoteSource("w1-s1", "docs/a.md"), rnoteClaim("Q1", "Kept.", "kept quote", "w1-s1"), rnoteClaim("Q2", "Lost.", "lost quote", "w1-s1")}}),
		[]string{"- appended: 3", "- notesFile: " + filepath.Join(notesDir, "w1.jsonl"), "- researchFile: " + file, researchNextNote}, []string{"## Warnings"})
	want("cut note", call(ResearchIn{Action: "note", WorkerID: "w2", Items: []ResearchNoteItem{
		rnoteSource("w2-s1", "docs/a.md#top"), {Kind: "gap", Q: "Q3", Text: strings.Repeat("a", researchTextMaxRunes+1)}}}),
		[]string{"- appended: 2", "## Warnings", fmt.Sprintf("item 2 (gap): text cut to %d characters", researchTextMaxRunes)}, nil)
	call(ResearchIn{Action: "note", WorkerID: "verifier", Items: []ResearchNoteItem{
		{Kind: "quote-check", Q: "Q2", Source: "S1", Quote: "lost quote", Result: "not-found"}}})

	// Fill path: 6 new lines, one deduplicated source, one claim turned into
	// a Gap line, and no warning.
	want("full merge", call(ResearchIn{Action: "merge"}),
		[]string{"- merged: 6", "- sourcesDeduped: 1", "- claimsToGap: 1", "- answered: 1", "- gap: 2", "- open: 0"}, []string{"## Warnings"})
}

// rnoteWantWarnings fails the test unless warnings is exactly want, in order.
func rnoteWantWarnings(t *testing.T, warnings []string, want ...string) {
	t.Helper()
	if strings.Join(warnings, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings =\n%s\nwant\n%s", strings.Join(warnings, "\n"), strings.Join(want, "\n"))
	}
}

// Sources rows that the merge cannot read stay as they are, each with one
// warning, and an S number that does not fit an int never sets the next one.
func TestResearchMergeSourceRowWarnings(t *testing.T) {
	root := rtoolRoot(t)
	sources := "| S1 | A | docs/a.md | doc | undated | |\n" +
		"| S5 | bad row |\n" +
		"| X3 | B | docs/b.md | doc | undated | |\n" +
		"| S99999999999999999999 | C | docs/c.md | doc | undated | |\n"
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "", sources, "")
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "docs/new.md"), rnoteClaim("Q1", "New.", "n", "w1-s1"),
		rnoteSource("w1-s2", "docs/b.md"), rnoteClaim("Q1", "From b.", "b", "w1-s2"))
	out := rnoteMerge(t, root)
	rnoteWantWarnings(t, out.Warnings,
		"Sources row 2 (| S5 | bad row |) has 2 cells, not 6: it stays as it is, but no note source is matched to it and its Used by is not updated. Repair the row by hand.",
		"Sources row 3 has S# cell X3, not S<n> with a number that fits: it stays as it is, but no note source is matched to it and its Used by is not updated. Repair the cell by hand.",
		"Sources row 4 has S# cell S99999999999999999999, not S<n> with a number that fits: it stays as it is, but no note source is matched to it and its Used by is not updated. Repair the cell by hand.",
	)
	got := rtoolRead(t, file)
	for _, want := range []string{
		sources,
		"| S2 | Title w1-s1 | docs/new.md | doc | 2026-11-02 | w1:Q1 |\n",
		"| S3 | Title w1-s2 | docs/b.md | doc | 2026-11-02 | w1:Q1 |\n",
		"- New. [S2]", "- From b. [S3]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not hold %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "| S-") {
		t.Errorf("a negative S number was written:\n%s", got)
	}
}

func TestResearchMergeDuplicateSourceRowsWarning(t *testing.T) {
	root := rtoolRoot(t)
	sources := "| S2 | A | docs/a.md:10 | doc | undated | |\n| S7 | A again | docs/a.md:20 | doc | undated | |\n"
	rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "", sources, "")
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "x"})
	out := rnoteMerge(t, root)
	rnoteWantWarnings(t, out.Warnings,
		"Sources rows S2 and S7 hold the same location: note sources with it get S2, the lower number, and S7 stays in the table as it is.")
}

// A quote-check whose source is not S<n> with a number that fits, and a
// check.jsonl line that does not parse, are skipped with a warning that
// states the effect.
func TestResearchMergeQuoteCheckWarnings(t *testing.T) {
	root, file := rnoteSetup(t)
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "docs/a.md"), rnoteClaim("Q1", "Claim.", "quote", "w1-s1"))
	rnoteNote(t, root, "verifier", ResearchNoteItem{Kind: "quote-check", Q: "Q1", Source: "S99999999999999999999", Quote: "quote", Result: "not-found"})
	checkPath := filepath.Join(researchNotesDir(file), researchCheckFile)
	writeFile(t, checkPath, "not json\n")
	out := rnoteMerge(t, root)
	rnoteWantWarnings(t, out.Warnings,
		checkPath+" line 1 does not parse (invalid character 'o' in literal null (expecting 'u')): the line is skipped, so a not-found quote result it held does not turn its claim into a Gap line. Back up the file, then repair or delete the line by hand.",
		"quote-check of Q1 has source S99999999999999999999, not S<n> with a number that fits: the check is ignored, so its claim stays as written.",
	)
	if out.ClaimsToGap != 0 || !strings.Contains(rtoolRead(t, file), `- Claim. [S1] — "quote"`) {
		t.Errorf("claimsToGap = %d, want the claim kept:\n%s", out.ClaimsToGap, rtoolRead(t, file))
	}
}

// A merge with no notes folder warns that it merged nothing; a kept claim
// with a [S<n>] ref that does not fit an int warns too.
func TestResearchMergeNoNotesFolder(t *testing.T) {
	root := rtoolRoot(t)
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "### Q1\n\n- Old. [S99999999999999999999] — \"q\"\n\n", "", "")
	out := rnoteMerge(t, root)
	rnoteWantWarnings(t, out.Warnings,
		"Findings Q1: source ref [S99999999999999999999] is a number that does not fit, so no quote result applies to it. Repair the ref by hand.",
		"notes folder "+researchNotesDir(file)+" does not exist: no notes line was merged. Run the note action for each worker first.",
	)
	if out.Merged != 0 {
		t.Errorf("merged = %d, want 0", out.Merged)
	}

	// With a notes folder there is no folder warning.
	root, _ = rnoteSetup(t)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "x"})
	if out := rnoteMerge(t, root); out.Warnings != nil {
		t.Errorf("warnings = %q, want none", out.Warnings)
	}
}

// A second "### Q<n>" block of a rebuilt Q is dropped with a warning that
// names it; an indented "### Q<n>" line is not a heading and warns.
func TestResearchMergeBlockWarnings(t *testing.T) {
	root := rtoolRoot(t)
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n| Q2 | b | web | open |\n",
		"### Q1\n\n- Old. [S1] — \"x\"\n\n### Q1 again\n\nHand text.\n\n### Q2\n\nKept.\n\n  ### Q2 more\n\n", "", "")
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "New gap."})
	out := rnoteMerge(t, root)
	rnoteWantWarnings(t, out.Warnings,
		`Findings line "  ### Q2 more" starts with spaces, so it is not a heading: its block is not rebuilt. Remove the spaces before ### by hand.`,
		"Findings holds a second block ### Q1 again of Q1: it was dropped with its 1 non-blank line(s), and the rebuilt block holds the notes lines of Q1. Keep one ### Q1 heading in the file.",
	)
	if got := rtoolRead(t, file); strings.Contains(got, "Hand text.") || !strings.Contains(got, "### Q1\n\nGap: New gap.") || !strings.Contains(got, "  ### Q2 more") {
		t.Errorf("file:\n%s", got)
	}
}

// A code fence that never closes in the Findings body hides the headings
// after it; researchSplitBlocks warns. (In a file of the skeleton order the
// fence also hides ## Sources, and the merge refuses with the missing-heading
// DataError instead.)
func TestResearchSplitBlocksOpenFence(t *testing.T) {
	_, blocks, warnings := researchSplitBlocks([]string{"### Q1", "", "```", "code", "### Q2", "text"})
	if len(blocks) != 1 || blocks[0].id != "Q1" {
		t.Errorf("blocks = %+v, want only Q1", blocks)
	}
	rnoteWantWarnings(t, warnings,
		"Findings body line 3 opens a code fence that never closes: each ### heading after it is read as text, so its block is not rebuilt. Close the fence by hand.")
}

// Each section that the merge rewrites needs its ## heading. A missing
// heading refuses the merge, and the check that runs the same build, with a
// DataError that names the action and the file; the file stays unchanged.
func TestResearchMergeMissingSection(t *testing.T) {
	for _, name := range []string{"Findings", "Sources", "Search log", "Sub-questions"} {
		for _, action := range []string{"merge", "check"} {
			t.Run(name+" "+action, func(t *testing.T) {
				root := rtoolRoot(t)
				body := rtoolSkeleton("topic")
				head := "## " + name + "\n\n"
				i := strings.Index(body, head)
				if i < 0 {
					t.Fatalf("skeleton has no %q", head)
				}
				body = body[:i] + body[i+len(head):]
				file := rtoolSeed(t, root, "2026-12-20-topic.md", body)
				_, err := researchRun(root, nil, ResearchIn{Action: action, Topic: "topic"})
				rtoolWantErr(t, err, "data",
					fmt.Sprintf("%s: section %s of %s has no ## heading outside a code fence", action, name, file),
					fmt.Sprintf("Add the ## %s heading to %s by hand outside any code fence, or close a code fence above it that never closes, then run the %s again.", name, file, action))
				if _, msg, _ := mcpserver.ErrorParts(err); !strings.HasPrefix(msg, action+": section ") {
					t.Errorf("msg = %q, want it to start with the action", msg)
				}
				if got := rtoolRead(t, file); got != body {
					t.Errorf("the research file changed:\n%s", got)
				}
			})
		}
	}
}

// A CRLF research file keeps CRLF on every line after a merge, the row Status
// cells included.
func TestResearchMergeCRLF(t *testing.T) {
	root := rtoolRoot(t)
	body := strings.ReplaceAll(rtoolSkeleton("topic"), "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n",
		"| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | a | web | open |\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	file := rtoolSeed(t, root, "2026-12-20-topic.md", body)
	rnoteNote(t, root, "w1", rnoteSource("w1-s1", "docs/a.md"), rnoteClaim("Q1", "Claim.", "q", "w1-s1"),
		ResearchNoteItem{Kind: "search", Q: "Q1", Query: "a query", Result: "useful"})
	out := rnoteMerge(t, root)
	got := rtoolRead(t, file)
	if strings.Count(got, "\n") != strings.Count(got, "\r\n") {
		t.Errorf("a line lost its CR:\n%q", got)
	}
	for _, want := range []string{
		"| Q1 | a | web | answered |\r\n",
		"### Q1\r\n\r\n- Claim. [S1] — \"q\"\r\n",
		"| S1 | Title w1-s1 | docs/a.md | doc | 2026-11-02 | w1:Q1 |\r\n",
		"| w1 | Q1 | a query | useful |\r\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not hold %q:\n%q", want, got)
		}
	}
	if out.Rows.Answered != 1 {
		t.Errorf("rows = %+v", out.Rows)
	}
}

// A rewritten section that is the last one of a file with no final line end
// gets its body and one line end.
func TestResearchMergeLastSectionNoLineEnd(t *testing.T) {
	root := rtoolRoot(t)
	body := strings.ReplaceAll(rtoolSkeleton("topic"), "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n",
		"| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | a | web | open |\n")
	body = body[:strings.Index(body, "## Answer")]
	body = strings.TrimRight(body, "\n")
	file := rtoolSeed(t, root, "2026-12-20-topic.md", body)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "search", Q: "Q1", Query: "a query", Result: "useful"})
	rnoteMerge(t, root)
	got := rtoolRead(t, file)
	if want := "## Search log\n\n| Worker | Q# | Query or tool | Result |\n|---|---|---|---|\n| w1 | Q1 | a query | useful |\n"; !strings.HasSuffix(got, want) {
		t.Errorf("file end = %q, want suffix %q", got[max(0, len(got)-200):], want)
	}
}

// A Sub-questions row with an empty # cell keeps its Status cell, so the
// merge does not count it and warns.
func TestResearchMergeEmptyIDRow(t *testing.T) {
	root := rtoolRoot(t)
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n|  | x | web | answered |\n", "", "", "")
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "x"})
	out := rnoteMerge(t, root)
	if out.Rows != (researchRowCounts{Gap: 1}) {
		t.Errorf("rows = %+v, want only the Q1 gap", out.Rows)
	}
	rnoteWantWarnings(t, out.Warnings,
		"Sub-questions row 2 has an empty # cell: its Status cell is not set and the row is not counted. Give the row a Q id by hand.")
	if got := rtoolRead(t, file); !strings.Contains(got, "| Q1 | a | web | gap |\n|  | x | web | answered |\n") {
		t.Errorf("file:\n%s", got)
	}
}

// An unclosed code fence in Findings hides the ## Sources heading after it:
// the merge refuses with the missing-heading DataError and changes nothing.
func TestResearchMergeOpenFenceInFindings(t *testing.T) {
	root := rtoolRoot(t)
	file := rnoteSeedFile(t, root, "| Q1 | a | web | open |\n", "### Q1\n\n```\ncode\n\n", "", "")
	seed := rtoolRead(t, file)
	rnoteNote(t, root, "w1", ResearchNoteItem{Kind: "gap", Q: "Q1", Text: "x"})
	_, err := rnoteRun(root, ResearchIn{Action: "merge"})
	rtoolWantErr(t, err, "data", "merge: section Sources of "+file+" has no ## heading outside a code fence",
		fmt.Sprintf("Add the ## Sources heading to %s by hand outside any code fence, or close a code fence above it that never closes, then run the merge again.", file))
	if rtoolRead(t, file) != seed {
		t.Error("the research file changed")
	}
}

// The merge refuses a notes folder over researchNotesFilesMax entries and a
// notes file over researchNotesFileMaxBytes; each Suggestion names the path
// and starts with a step that keeps every note.
func TestResearchMergeNotesLimits(t *testing.T) {
	t.Run("folder", func(t *testing.T) {
		root, file := rnoteSetup(t)
		dir := researchNotesDir(file)
		for i := 0; i <= researchNotesFilesMax; i++ {
			writeFile(t, filepath.Join(dir, fmt.Sprintf("x%d.txt", i)), "")
		}
		_, err := rnoteRun(root, ResearchIn{Action: "merge"})
		rtoolWantErr(t, err, "data", fmt.Sprintf("merge: notes folder %s holds %d files, limit %d", dir, researchNotesFilesMax+1, researchNotesFilesMax),
			fmt.Sprintf("Start a fresh file with context and fresh true: the current research file and its notes stay as they are. To keep this file, back up %s first, then cut it under the limit by hand.", dir))
	})
	t.Run("file", func(t *testing.T) {
		root, file := rnoteSetup(t)
		notes := filepath.Join(researchNotesDir(file), "w1.jsonl")
		writeFile(t, notes, strings.Repeat("x", researchNotesFileMaxBytes+1))
		_, err := rnoteRun(root, ResearchIn{Action: "merge"})
		rtoolWantErr(t, err, "data", fmt.Sprintf("merge: notes file %s is %d bytes, limit %d", notes, researchNotesFileMaxBytes+1, researchNotesFileMaxBytes),
			fmt.Sprintf("Start a fresh file with context and fresh true: the current research file and its notes stay as they are. To keep this file, back up %s first, then cut it under the limit by hand.", notes))
	})
}
