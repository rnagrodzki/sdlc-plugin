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
	"time"
)

// researchTestNow is the fixed clock of the research store tests.
var researchTestNow = time.Date(2026, 12, 20, 13, 57, 0, 0, time.UTC)

// researchTestFile writes a research file of body into a temp folder.
func researchTestFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "2026-12-20-topic.md")
	writeFile(t, path, body)
	return path
}

// researchTestReadFile replaces the read seam and restores it when the test ends.
func researchTestReadFile(t *testing.T, fn func(string) ([]byte, error)) {
	t.Helper()
	old := researchReadFile
	researchReadFile = fn
	t.Cleanup(func() { researchReadFile = old })
}

func researchTestReadDir(t *testing.T, fn func(string) ([]os.DirEntry, error)) {
	t.Helper()
	old := researchReadDir
	researchReadDir = fn
	t.Cleanup(func() { researchReadDir = old })
}

func TestResearchStoreFileName(t *testing.T) {
	dir := t.TempDir()
	want := []string{"2026-12-20-foo.md", "2026-12-20-foo.2.md", "2026-12-20-foo.3.md"}
	for i, w := range want {
		got, err := researchNewFileName(dir, "foo", researchTestNow)
		if err != nil {
			t.Fatalf("file %d: %v", i+1, err)
		}
		if got != w {
			t.Fatalf("file %d: got %q, want %q", i+1, got, w)
		}
		writeFile(t, filepath.Join(dir, got), "x")
	}
	// A new date starts again at the plain name.
	got, err := researchNewFileName(dir, "foo", researchTestNow.AddDate(0, 0, 1))
	if err != nil || got != "2026-12-21-foo.md" {
		t.Fatalf("next date: got %q, %v", got, err)
	}
	// A missing folder gives the plain name.
	got, err = researchNewFileName(filepath.Join(dir, "none"), "foo", researchTestNow)
	if err != nil || got != "2026-12-20-foo.md" {
		t.Fatalf("missing folder: got %q, %v", got, err)
	}
}

func TestResearchStoreNameClash(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "2026-12-20-foo.md"), "x")
	second, err := researchNewFileName(dir, "foo", researchTestNow)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, second), "x")
	topic, err := researchNewFileName(dir, "foo-2", researchTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if second != "2026-12-20-foo.2.md" || topic != "2026-12-20-foo-2.md" || second == topic {
		t.Fatalf("second file of foo = %q, topic foo 2 = %q: they must differ", second, topic)
	}
	// The lookup of foo does not return the file of foo-2, and the reverse.
	writeFile(t, filepath.Join(dir, topic), "x")
	for slug, want := range map[string][]string{
		"foo":   {"2026-12-20-foo.2.md", "2026-12-20-foo.md"},
		"foo-2": {"2026-12-20-foo-2.md"},
	} {
		got, err := researchFindFiles(dir, slug)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("lookup %q = %v, %v; want %v", slug, got, err, want)
		}
	}
}

func TestResearchStoreLookup(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"2026-12-19-foo.md", "2026-12-20-foo.md", "2026-12-20-foo.2.md", "2026-12-20-foo.10.md",
		"2026-12-20-bar.md", "foo.md", "2026-12-20-foo.md.bak", "2026-12-20-xfoo.md",
		"2026-12-20-foo.notes/w1.jsonl", // the notes folder of a file is not a research file
	} {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	got, err := researchFindFiles(dir, "foo")
	want := []string{"2026-12-20-foo.10.md", "2026-12-20-foo.2.md", "2026-12-20-foo.md", "2026-12-19-foo.md"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("lookup = %v, %v; want %v", got, err, want)
	}
	if got, err := researchFindFiles(filepath.Join(dir, "none"), "foo"); err != nil || got != nil {
		t.Errorf("missing folder = %v, %v; want nil, nil", got, err)
	}
	boom := errors.New("boom")
	researchTestReadDir(t, func(string) ([]os.DirEntry, error) { return nil, boom })
	if _, err := researchFindFiles(dir, "foo"); !errors.Is(err, boom) {
		t.Errorf("list failure = %v, want boom", err)
	}
}

func TestResearchStoreSkeleton(t *testing.T) {
	got := string(researchSkeleton("My topic", "preplan:x", researchTestNow))
	for _, h := range []string{
		"# Research: My topic\n",
		"**Status:** in progress\n",
		"**Started:** 2026-12-20T13:57:00Z\n",
		"**Caller:** preplan:x\n",
		"**Validation:** not checked\n",
	} {
		if !strings.Contains(got, h) {
			t.Errorf("skeleton lacks %q", h)
		}
	}
	if !strings.HasPrefix(got, researchTitleMarker+" My topic\n") {
		t.Errorf("skeleton does not start with the title marker: %q", got[:30])
	}
	last := -1
	for _, s := range researchSections {
		i := strings.Index(got, "\n## "+s+"\n")
		if i < 0 {
			t.Fatalf("skeleton lacks the heading %q", s)
		}
		if i < last {
			t.Errorf("heading %q is out of order", s)
		}
		last = i
	}
	if n := strings.Count(got, "\n## "); n != len(researchSections) || len(researchSections) != 7 {
		t.Errorf("skeleton has %d section headings, want 7", n)
	}
	doc, warns, err := researchParse([]byte(got))
	if err != nil || len(warns) != 0 || doc.Status != "in progress" || len(doc.Rows) != 0 {
		t.Errorf("skeleton parse: %+v %v %v", doc, warns, err)
	}
}

func TestResearchStoreCheckTopic(t *testing.T) {
	slug, err := researchCheckTopic("research", "  Foo Bar 2  ")
	if err != nil || slug != "foo-bar-2" {
		t.Fatalf("slug = %q, %v", slug, err)
	}
	for name, topic := range map[string]string{
		"empty":     "  ",
		"too long":  strings.Repeat("a", preplanTopicMaxChars+1),
		"no ascii":  "!!!",
		"line feed": "a\nb",
	} {
		if _, err := researchCheckTopic("research", topic); errorClassOf(err) != "domain" {
			t.Errorf("%s: err = %v, want a domain error", name, err)
		}
	}
	if got := researchNotesDir("/a/2026-12-20-foo.md"); got != "/a/2026-12-20-foo.notes" {
		t.Errorf("notes dir = %q", got)
	}
}

const researchTestDoc = `# Research: topic

**Status:** in progress

**Started:** 2026-12-20T13:57:00Z

**Caller:** user

**Validation:** not checked

## Question

**Question:** What is X?

**Added question:** And Y?

**Depth:** standard

**Format:** brief

## Sub-questions

| # | Sub-question | Lane | Status |
|---|---|---|---|
| Q1 | What is X \| really? | web | open |
| Q2 | Second | code | open |
| Q3 | Third | web | open |
| Q4 | Fourth | web | open |

## Findings

### Q1

- X is a thing [S1] — "a thing"
- Another claim [S1] [S2] — "quote"
Inference: so X matters
Conflict: S1 and S2 disagree [S1] [S2]
Some free text
` + "```" + `
- not a claim [S9]
## Not a heading
` + "```" + `

### Q2

Gap: nothing found
Gap: quote not found in S3: a claim

### Q3

Some text only

## Sources

| S# | Title | Location | Kind | Date | Used by |
|---|---|---|---|---|---|
| S1 | T | u | web | 2026 | Q1 |

## Answer

Done.
`

func TestResearchStoreParse(t *testing.T) {
	doc, warns, err := researchParse([]byte(researchTestDoc))
	if err != nil || len(warns) != 0 {
		t.Fatalf("parse: %v %v", warns, err)
	}
	if doc.Status != "in progress" || doc.Depth != "standard" || doc.Format != "brief" || doc.OpenFence != 0 {
		t.Errorf("header fields: %+v", doc)
	}
	if want := []string{"What is X?", "And Y?"}; !reflect.DeepEqual(doc.Questions, want) {
		t.Errorf("questions = %v, want %v", doc.Questions, want)
	}
	wantRows := []ResearchRow{
		{"Q1", "What is X | really?", "web", "open"},
		{"Q2", "Second", "code", "open"},
		{"Q3", "Third", "web", "open"},
		{"Q4", "Fourth", "web", "open"},
	}
	if !reflect.DeepEqual(doc.Rows, wantRows) {
		t.Errorf("rows = %+v", doc.Rows)
	}
	kinds := func(id string) []string {
		var k []string
		for _, l := range doc.Blocks[id] {
			k = append(k, l.Kind)
		}
		return k
	}
	if got, want := kinds("Q1"), []string{"claim", "claim", "inference", "conflict", "text", "text", "text"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Q1 kinds = %v, want %v", got, want)
	}
	if got, want := kinds("Q2"), []string{"gap", "gap"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Q2 kinds = %v, want %v", got, want)
	}
	if got, want := kinds("Q3"), []string{"text"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Q3 kinds = %v, want %v", got, want)
	}
	if _, ok := doc.Blocks["Q4"]; ok {
		t.Error("Q4 has no block")
	}
	if doc.Blocks["Q1"][0].Text != `- X is a thing [S1] — "a thing"` {
		t.Errorf("claim text = %q", doc.Blocks["Q1"][0].Text)
	}
}

func TestResearchStoreParseOlderForm(t *testing.T) {
	doc, warns, err := researchParse([]byte("# Research: t\n\n**Status:** paused\n\n## Question\n\n**Question:** Q?\n"))
	if err != nil || len(warns) != 0 {
		t.Fatalf("parse: %v %v", warns, err)
	}
	if doc.Depth != "" || doc.Format != "" || doc.Status != "paused" || len(doc.Questions) != 1 {
		t.Errorf("older form: %+v", doc)
	}
}

func TestResearchStoreParseNoStatusAndBadRow(t *testing.T) {
	body := "# Research: t\n\n## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | a | web |\nprose line\n| Q2 | b | web | open |\n"
	doc, warns, err := researchParse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"no **Status:** line in the first 4096 bytes",
		"Sub-questions line 7 is not a table row of 4 cells",
		"Sub-questions line 8 is not a table row of 4 cells",
	}
	if !reflect.DeepEqual(warns, want) {
		t.Errorf("warnings = %q, want %q", warns, want)
	}
	if doc.Status != "" || len(doc.Rows) != 1 || doc.Rows[0].ID != "Q2" {
		t.Errorf("doc = %+v", doc)
	}
}

func TestResearchStoreParseDuplicateRow(t *testing.T) {
	body := "**Status:** in progress\n\n## Sub-questions\n\n| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | a | web | open |\n| Q2 | b | web | open |\n| Q1 | c | web | open |\n"
	_, _, err := researchParse([]byte(body))
	if errorClassOf(err) != "data" {
		t.Fatalf("err = %v, want a data error", err)
	}
	if got, want := err.Error(), "Sub-questions rows 1 and 3 hold the same # cell"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
	if got, want := suggestionOf(err), "Give each Sub-questions row its own Q id by hand, then try again."; got != want {
		t.Errorf("suggestion = %q", got)
	}
}

func TestResearchStoreParseOpenFence(t *testing.T) {
	body := "**Status:** in progress\n\n## Findings\n\n### Q1\n\n- a [S1] — \"q\"\n\n```\n## Sources\n\n## Answer\n\nGap: x\n"
	doc, warns, err := researchParse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if doc.OpenFence != 9 {
		t.Errorf("OpenFence = %d, want 9", doc.OpenFence)
	}
	if want := []string{"a code fence opens at line 9 and does not close"}; !reflect.DeepEqual(warns, want) {
		t.Errorf("warnings = %q", warns)
	}
	// The headings after the fence count as absent: Q1 keeps only its claim.
	if got := researchRowState(doc, "Q1"); got != "answered" {
		t.Errorf("Q1 state = %q", got)
	}
	if n := len(doc.Blocks["Q1"]); n != 4 {
		t.Errorf("Q1 holds %d lines, want 4 (the claim and the 3 fenced lines as text)", n)
	}
}

func TestResearchStoreRowState(t *testing.T) {
	doc, _, err := researchParse([]byte(researchTestDoc))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"Q1": "answered", "Q2": "gap", "Q3": "open", "Q4": "open", "Q99": "open"} {
		if got := researchRowState(doc, id); got != want {
			t.Errorf("state of %s = %q, want %q", id, got, want)
		}
	}
	mixed := ResearchDoc{Blocks: map[string][]ResearchLine{"Q1": {{Kind: "gap"}, {Kind: "claim"}}}}
	if got := researchRowState(mixed, "Q1"); got != "answered" {
		t.Errorf("claim and gap = %q, want answered", got)
	}
}

func TestResearchStoreCheckRuns(t *testing.T) {
	dir := t.TempDir()
	if n, w, err := researchReadCheckRuns(dir); n != 0 || w != nil || err != nil {
		t.Errorf("absent file = %d %v %v", n, w, err)
	}
	path := filepath.Join(dir, researchCheckFile)
	writeFile(t, path, strings.Join([]string{
		`{"kind":"check-run","at":"2026-12-20T00:00:00Z","final":false,"failed":3}`,
		`{"kind":"quote-check","source":"S1","result":"found"}`,
		`not json`,
		``,
		`{"kind":"check-run","at":"2026-12-20T00:01:00Z","final":true,"failed":0}`,
	}, "\n"))
	n, warns, err := researchReadCheckRuns(dir)
	wantWarn := filepath.Join(dir, researchCheckFile) + " line 3 does not parse (invalid character 'o' in literal null (expecting 'u')): the line is skipped and does not count as a check run. Back up the file, then repair or delete the line by hand."
	if n != 2 || err != nil || !reflect.DeepEqual(warns, []string{wantWarn}) {
		t.Errorf("two runs and a bad line = %d %q %v", n, warns, err)
	}

	pad := func(size int) string { return strings.Repeat("x", size-1) + "\n" }
	writeFile(t, path, pad(researchNotesFileMaxBytes))
	if _, w, err := researchReadCheckRuns(dir); err != nil || len(w) != 1 {
		t.Errorf("1048576 bytes: warnings %q, err %v; want read with one bad-line warning", w, err)
	}
	writeFile(t, path, pad(researchNotesFileMaxBytes+1))
	_, _, err = researchReadCheckRuns(dir)
	if errorClassOf(err) != "data" || err.Error() != "check.jsonl is 1048577 bytes, limit 1048576" ||
		suggestionOf(err) != "Start a fresh research file, or delete check.jsonl by hand and run the check again." {
		t.Errorf("1048577 bytes: %v / %q", err, suggestionOf(err))
	}

	researchTestReadFile(t, func(string) ([]byte, error) { return nil, errors.New("denied by " + os.Getenv("HOME")) })
	writeFile(t, path, "{}")
	_, _, err = researchReadCheckRuns(dir)
	if errorClassOf(err) != "infra" || suggestionOf(err) != fmt.Sprintf("Check the permissions of %s, then call the action again.", path) {
		t.Errorf("read failure: %v / %q", err, suggestionOf(err))
	}
	if h := os.Getenv("HOME"); h != "" && strings.Contains(err.Error(), h) {
		t.Errorf("message leaks the home directory: %v", err)
	}
}

// researchTestNotes writes the notes files of a notes folder.
func researchTestNotes(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "x.notes")
	for name, body := range files {
		writeFile(t, filepath.Join(dir, name), body)
	}
	return dir
}

func TestResearchStoreUnmerged(t *testing.T) {
	two := "{\"a\":1}\n{\"a\":2}\n"
	three := "{\"a\":1}\n{\"a\":2}\n{\"a\":3}\n"
	tests := []struct {
		name      string
		files     map[string]string
		count     int
		warnings  []string
		noFolder  bool
		wantClass string
	}{
		{name: "no folder", noFolder: true},
		{name: "no merge.json", files: map[string]string{"w1.jsonl": two, "w2.jsonl": three, researchCheckFile: three}, count: 5},
		{name: "merge.json lists some", files: map[string]string{"w1.jsonl": three, researchMergeFile: `{"w1.jsonl": 2}`}, count: 1},
		{name: "merge.json lists all", files: map[string]string{"w1.jsonl": two, researchMergeFile: `{"w1.jsonl": 2}`}, count: 0},
		{name: "merge.json does not parse", files: map[string]string{"w1.jsonl": two, researchMergeFile: `{`}, count: 2,
			warnings: []string{"merge.json does not parse, every notes line counts as unmerged"}},
		{name: "fewer lines than listed", files: map[string]string{"w1.jsonl": two, "w2.jsonl": two, researchMergeFile: `{"w1.jsonl": 5, "w2.jsonl": 1}`}, count: 1,
			warnings: []string{"notes file w1.jsonl holds 2 lines, fewer than the 5 that merge.json lists"}},
		{name: "file not in merge.json", files: map[string]string{"w1.jsonl": two, researchMergeFile: `{"w9.jsonl": 3}`}, count: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "none.notes")
			if !tc.noFolder {
				dir = researchTestNotes(t, tc.files)
			}
			n, warns, err := researchUnmergedNotes(dir)
			if err != nil || n != tc.count || !reflect.DeepEqual(warns, tc.warnings) {
				t.Errorf("= %d %q %v; want %d %q", n, warns, err, tc.count, tc.warnings)
			}
		})
	}
}

func TestResearchStoreMergeJSONLimit(t *testing.T) {
	dir := researchTestNotes(t, map[string]string{"w1.jsonl": "{}\n"})
	path := filepath.Join(dir, researchMergeFile)
	// 1048576 bytes of valid JSON: spaces around an empty object.
	body := "{}" + strings.Repeat(" ", researchNotesFileMaxBytes-2)
	writeFile(t, path, body)
	if n, w, err := researchUnmergedNotes(dir); err != nil || n != 1 || len(w) != 0 {
		t.Errorf("1048576 bytes = %d %q %v", n, w, err)
	}
	writeFile(t, path, body+" ")
	_, _, err := researchUnmergedNotes(dir)
	if errorClassOf(err) != "data" || err.Error() != "merge.json is 1048577 bytes, limit 1048576" ||
		suggestionOf(err) != "Delete merge.json by hand. The next merge builds it again from every notes line." {
		t.Errorf("1048577 bytes = %v / %q", err, suggestionOf(err))
	}
}

func TestResearchStoreUnmergedLimit(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < researchNotesFilesMax; i++ {
		files[fmt.Sprintf("w%03d.jsonl", i)] = "{}\n"
	}
	dir := researchTestNotes(t, files)
	if n, _, err := researchUnmergedNotes(dir); err != nil || n != 100 {
		t.Errorf("100 files = %d %v", n, err)
	}
	writeFile(t, filepath.Join(dir, "w100.jsonl"), "{}\n")
	_, _, err := researchUnmergedNotes(dir)
	if errorClassOf(err) != "data" || err.Error() != "notes folder "+dir+" holds 101 files, limit 100" ||
		suggestionOf(err) != researchNotesLimitSuggestion(dir) ||
		!strings.Contains(suggestionOf(err), "back up "+dir+" first") {
		t.Errorf("101 files = %v / %q", err, suggestionOf(err))
	}
}

func TestResearchStoreUnmergedReadFailure(t *testing.T) {
	dir := researchTestNotes(t, map[string]string{"w1.jsonl": "{}\n"})

	t.Run("list seam", func(t *testing.T) {
		researchTestReadDir(t, func(string) ([]os.DirEntry, error) { return nil, fs.ErrPermission })
		_, _, err := researchUnmergedNotes(dir)
		if errorClassOf(err) != "infra" || !strings.Contains(err.Error(), dir) ||
			suggestionOf(err) != fmt.Sprintf("Check the permissions of %s, then run the research skill again.", dir) {
			t.Errorf("err = %v / %q", err, suggestionOf(err))
		}
	})
	t.Run("read seam", func(t *testing.T) {
		path := filepath.Join(dir, "w1.jsonl")
		researchTestReadFile(t, func(p string) ([]byte, error) {
			if p == path {
				return nil, fs.ErrPermission
			}
			return nil, fs.ErrNotExist
		})
		_, _, err := researchUnmergedNotes(dir)
		if errorClassOf(err) != "infra" || !strings.Contains(err.Error(), path) ||
			suggestionOf(err) != fmt.Sprintf("Check the permissions of %s, then run the research skill again.", path) {
			t.Errorf("err = %v / %q", err, suggestionOf(err))
		}
	})
}

const researchTestHeader = "# Research: t\n\n**Status:** in progress\n\n**Started:** 2026-12-20T13:57:00Z\n\n## Question\n\nkeep me\n"

func TestResearchStoreSetStatus(t *testing.T) {
	path := researchTestFile(t, researchTestHeader)
	if err := researchSetStatus(path, "polishing"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := strings.Replace(researchTestHeader, "in progress", "polishing", 1); string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	// Same status: nothing written, so the mtime stays.
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := researchSetStatus(path, "polishing"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); !info.ModTime().Equal(old) {
		t.Error("the same status rewrote the file")
	}
	// CRLF files keep their CR.
	crlf := researchTestFile(t, strings.ReplaceAll(researchTestHeader, "\n", "\r\n"))
	if err := researchSetStatus(crlf, "paused"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(crlf)
	if want := strings.ReplaceAll(strings.Replace(researchTestHeader, "in progress", "paused", 1), "\n", "\r\n"); string(got) != want {
		t.Errorf("crlf file = %q", got)
	}
	// A status outside the list is refused and writes nothing.
	if err := researchSetStatus(path, "done"); errorClassOf(err) != "domain" {
		t.Errorf("bad status err = %v", err)
	}
	// A second Status line stays.
	two := researchTestFile(t, researchTestHeader+"\n**Status:** in progress\n")
	if err := researchSetStatus(two, "partial"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(two)
	if strings.Count(string(got), "**Status:** partial") != 1 || strings.Count(string(got), "**Status:** in progress") != 1 {
		t.Errorf("two status lines = %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".research-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

// researchStatusAtOffset builds a file whose Status line starts at the 1-based
// byte start.
func researchStatusAtOffset(start int) string {
	pad := strings.Repeat("x", start-2) + "\n" // start-1 bytes before the line
	return pad + "**Status:** in progress\n"
}

func TestResearchStoreSetStatusHeadWindow(t *testing.T) {
	// A line that ends at byte 4096: 12 prefix bytes + value, ending at 4096.
	line := "**Status:** in progress"
	pre := strings.Repeat("x", researchStatusHeadBytes-len(line)-1) + "\n"
	path := researchTestFile(t, pre+line+"\n")
	if err := researchSetStatus(path, "paused"); err != nil {
		t.Errorf("line ending at byte 4096: %v", err)
	}
	// A line starting at byte 4096 still starts inside the window.
	path = researchTestFile(t, researchStatusAtOffset(researchStatusHeadBytes-len(researchStatusPrefix)))
	if err := researchSetStatus(path, "paused"); err != nil {
		t.Errorf("line near the end of the window: %v", err)
	}
	// A line that starts at byte 4097 is outside.
	path = researchTestFile(t, researchStatusAtOffset(researchStatusHeadBytes+1))
	err := researchSetStatus(path, "paused")
	if errorClassOf(err) != "data" {
		t.Errorf("line at byte 4097: err = %v, want a data error", err)
	}
}

func TestResearchStoreSetStatusNoLine(t *testing.T) {
	path := researchTestFile(t, "# Research: t\n\n## Question\n")
	before, _ := os.ReadFile(path)
	err := researchSetStatus(path, "paused")
	want := fmt.Sprintf("research file %s has no **Status:** line in its first 4096 bytes", path)
	if errorClassOf(err) != "data" || err.Error() != want ||
		suggestionOf(err) != "Add a **Status:** line near the top of the research file by hand, then try again." {
		t.Errorf("err = %v / %q", err, suggestionOf(err))
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the file changed")
	}
}

func TestResearchStoreSetStatusFencedLine(t *testing.T) {
	path := researchTestFile(t, "# Research: t\n\n```\n**Status:** in progress\n```\n")
	err := researchSetStatus(path, "paused")
	if errorClassOf(err) != "data" || !strings.Contains(err.Error(), "has no **Status:** line") {
		t.Errorf("err = %v, want the no-line data error", err)
	}
	// A real line after the fence counts.
	path = researchTestFile(t, "# Research: t\n\n```\n**Status:** in progress\n```\n\n**Status:** polishing\n")
	if err := researchSetStatus(path, "paused"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "```\n**Status:** in progress\n```") || !strings.HasSuffix(string(got), "**Status:** paused\n") {
		t.Errorf("file = %q", got)
	}
}

func TestResearchStoreSetStatusReadFailure(t *testing.T) {
	path := researchTestFile(t, researchTestHeader)
	researchTestReadFile(t, func(string) ([]byte, error) { return nil, errors.New("denied") })
	err := researchSetStatus(path, "paused")
	if errorClassOf(err) != "infra" || suggestionOf(err) != fmt.Sprintf("Check the permissions of %s, then try the status change again.", path) {
		t.Errorf("err = %v / %q", err, suggestionOf(err))
	}
	if got, _ := os.ReadFile(path); string(got) != researchTestHeader {
		t.Error("the file changed")
	}
}

func TestResearchStoreSetStatusRenameFailure(t *testing.T) {
	path := researchTestFile(t, researchTestHeader)
	old := researchRename
	researchRename = func(string, string) error { return errors.New("no rename") }
	t.Cleanup(func() { researchRename = old })
	err := researchSetStatus(path, "paused")
	if errorClassOf(err) != "infra" || suggestionOf(err) != fmt.Sprintf("Check the permissions of %s, then try the status change again.", path) {
		t.Errorf("err = %v / %q", err, suggestionOf(err))
	}
	if got, _ := os.ReadFile(path); string(got) != researchTestHeader {
		t.Error("the file changed")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".research-*")); len(left) != 0 {
		t.Errorf("temp file not removed: %v", left)
	}
}

func TestResearchStoreSizeLimit(t *testing.T) {
	fill := func(size int) string {
		return researchTestHeader + strings.Repeat("a", size-len(researchTestHeader)-1) + "\n"
	}
	path := researchTestFile(t, fill(researchMaxFileBytes))
	if err := researchSetStatus(path, "paused"); err != nil {
		t.Errorf("8 MiB file: %v", err)
	}
	path = researchTestFile(t, fill(researchMaxFileBytes+1))
	err := researchSetStatus(path, "paused")
	want := fmt.Sprintf("research file %s is 8388609 bytes, limit 8388608", path)
	if errorClassOf(err) != "data" || err.Error() != want || suggestionOf(err) != "Start a fresh file with the research skill." {
		t.Errorf("8 MiB + 1 byte: %v / %q", err, suggestionOf(err))
	}
}

// TestResearchStoreWriteReplaceKeepsMode replaces a 0o640 file and checks the
// new bytes, the kept mode and that no temp file is left.
func TestResearchStoreWriteReplaceKeepsMode(t *testing.T) {
	path := researchTestFile(t, "old\n")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := researchWriteReplace(path, []byte("new\n"), "retry"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new\n" {
		t.Errorf("file = %q, want %q", got, "new\n")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode = %o, want 640", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".research-*.tmp")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

// TestResearchStoreWriteReplaceFailures drives each "write failed" arm of
// researchWriteReplace: the temp-file create, the temp-file write and the mode
// copy. Each returns the InfraError "research file <path>: write failed:
// <cause>" with the caller's Suggestion, keeps the old file and leaves no temp
// file. The close arm alone is not reachable through a seam: a handle whose
// Close fails also fails its Write first.
func TestResearchStoreWriteReplaceFailures(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T)
		cause string
	}{
		{"create temp", func(t *testing.T) {
			old := researchCreateTemp
			researchCreateTemp = func(string, string) (*os.File, error) { return nil, errors.New("no temp") }
			t.Cleanup(func() { researchCreateTemp = old })
		}, "no temp"},
		{"write temp", func(t *testing.T) {
			// A read-only handle of a real temp file: Write fails, the file
			// exists and must be removed.
			old := researchCreateTemp
			researchCreateTemp = func(dir, pattern string) (*os.File, error) {
				f, err := os.CreateTemp(dir, pattern)
				if err != nil {
					return nil, err
				}
				name := f.Name()
				if err := f.Close(); err != nil {
					return nil, err
				}
				return os.Open(name)
			}
			t.Cleanup(func() { researchCreateTemp = old })
		}, ""},
		{"chmod temp", func(t *testing.T) {
			old := researchChmod
			researchChmod = func(string, os.FileMode) error { return errors.New("no chmod") }
			t.Cleanup(func() { researchChmod = old })
		}, "no chmod"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := researchTestFile(t, "old\n")
			tc.setup(t)
			err := researchWriteReplace(path, []byte("new\n"), "retry the write")
			if errorClassOf(err) != "infra" || suggestionOf(err) != "retry the write" {
				t.Fatalf("err = %v / %q, want an infra error with the caller suggestion", err, suggestionOf(err))
			}
			prefix := "research file " + path + ": write failed: "
			if !strings.HasPrefix(err.Error(), prefix) {
				t.Errorf("message = %q, want prefix %q", err.Error(), prefix)
			}
			if tc.cause != "" && err.Error() != prefix+tc.cause {
				t.Errorf("message = %q, want %q", err.Error(), prefix+tc.cause)
			}
			if got, _ := os.ReadFile(path); string(got) != "old\n" {
				t.Errorf("file = %q, want it unchanged", got)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".research-*.tmp")); len(left) != 0 {
				t.Errorf("temp files left: %v", left)
			}
		})
	}
}

// TestResearchStoreParseCRLF parses the CRLF form of researchTestDoc: every
// field matches the LF parse, with no CR left in a value.
func TestResearchStoreParseCRLF(t *testing.T) {
	want, wantWarns, err := researchParse([]byte(researchTestDoc))
	if err != nil {
		t.Fatal(err)
	}
	got, warns, err := researchParse([]byte(strings.ReplaceAll(researchTestDoc, "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CRLF doc = %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(warns, wantWarns) {
		t.Errorf("CRLF warnings = %q, want %q", warns, wantWarns)
	}
}

func TestResearchStoreIsFence(t *testing.T) {
	cases := []struct {
		line string
		ch   byte
		n    int
		rest string
		ok   bool
	}{
		{"```", '`', 3, "", true},
		{"~~~~ go", '~', 4, " go", true},
		{"   ```", '`', 3, "", true},
		{"    ```", 0, 0, "", false}, // 4 spaces: not a fence
		{"``", 0, 0, "", false},
		{"`~~", 0, 0, "", false},
		{"~~", 0, 0, "", false},
		{"text ```", 0, 0, "", false},
	}
	for _, c := range cases {
		ch, n, rest, ok := researchIsFence(c.line)
		if ch != c.ch || n != c.n || rest != c.rest || ok != c.ok {
			t.Errorf("researchIsFence(%q) = %q %d %q %v, want %q %d %q %v", c.line, ch, n, rest, ok, c.ch, c.n, c.rest, c.ok)
		}
	}
}

// TestResearchStoreStatusSpanFences: a tilde fence hides a Status line, and a
// closing fence that is shorter than the opener or carries text does not close.
func TestResearchStoreStatusSpanFences(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"tilde fence", "~~~\n**Status:** a\n~~~\n**Status:** b\n", "b"},
		{"short closer", "````\n**Status:** a\n```\n**Status:** b\n````\n**Status:** c\n", "c"},
		{"closer with text", "```\n**Status:** a\n``` x\n**Status:** b\n```\n**Status:** c\n", "c"},
		{"other fence char", "```\n**Status:** a\n~~~\n**Status:** b\n```\n**Status:** c\n", "c"},
		{"4-space fence is text", "    ```\n**Status:** a\n", "a"},
	}
	for _, c := range cases {
		start, end, found := researchStatusSpan([]byte(c.body))
		if !found {
			t.Errorf("%s: no Status line found", c.name)
			continue
		}
		if got := c.body[start:end]; got != researchStatusPrefix+c.want {
			t.Errorf("%s: line = %q, want %q", c.name, got, researchStatusPrefix+c.want)
		}
	}
	if _, _, found := researchStatusSpan([]byte("~~~\n**Status:** a\n")); found {
		t.Error("a Status line inside an unclosed tilde fence was found")
	}
}

// TestResearchStoreParseFenceForms drives tilde fences, a shorter closer, a
// closer with trailing text and a fence indented 4 spaces through the
// Findings parse.
func TestResearchStoreParseFenceForms(t *testing.T) {
	body := "**Status:** in progress\n\n## Findings\n\n### Q1\n\n" +
		"~~~\n- fenced tilde [S1]\n~~~\n" +
		"- real [S1] — \"q\"\n" +
		"````\n```\n- still fenced [S2]\n```` x\n````\n" +
		"- after [S3]\n" +
		"    ```\n" +
		"- not fenced [S4]\n"
	doc, warns, err := researchParse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 || doc.OpenFence != 0 {
		t.Errorf("warnings = %q, OpenFence = %d, want none", warns, doc.OpenFence)
	}
	want := []ResearchLine{
		{researchKindText, "- fenced tilde [S1]"},
		{researchKindClaim, "- real [S1] — \"q\""},
		{researchKindText, "```"},
		{researchKindText, "- still fenced [S2]"},
		{researchKindText, "```` x"},
		{researchKindClaim, "- after [S3]"},
		{researchKindText, "```"}, // the 4-space line is text, not a fence
		{researchKindClaim, "- not fenced [S4]"},
	}
	if !reflect.DeepEqual(doc.Blocks["Q1"], want) {
		t.Errorf("Q1 = %+v\nwant %+v", doc.Blocks["Q1"], want)
	}
}

// TestResearchStoreParseBulletsAndHeaders: "* " bullets are claims, a bullet
// with no space or no [S<n>] is text, and the first Depth and Format lines win
// while each Question line is kept.
func TestResearchStoreParseBulletsAndHeaders(t *testing.T) {
	body := "**Status:** in progress\n\n## Question\n\n**Question:** A?\n**Depth:** deep\n**Format:** report\n" +
		"**Depth:** quick\n**Format:** brief\n**Question:** B?\n\n## Findings\n\n### Q1\n\n" +
		"* star claim [S1] — \"q\"\n*no space [S1]\n- no source\n"
	doc, warns, err := researchParse([]byte(body))
	if err != nil || len(warns) != 0 {
		t.Fatalf("parse: %q %v", warns, err)
	}
	if doc.Depth != "deep" || doc.Format != "report" {
		t.Errorf("Depth = %q, Format = %q, want the first lines deep and report", doc.Depth, doc.Format)
	}
	if want := []string{"A?", "B?"}; !reflect.DeepEqual(doc.Questions, want) {
		t.Errorf("questions = %q, want %q", doc.Questions, want)
	}
	want := []ResearchLine{
		{researchKindClaim, "* star claim [S1] — \"q\""},
		{researchKindText, "*no space [S1]"},
		{researchKindText, "- no source"},
	}
	if !reflect.DeepEqual(doc.Blocks["Q1"], want) {
		t.Errorf("Q1 = %+v\nwant %+v", doc.Blocks["Q1"], want)
	}
}

func TestResearchStoreAllSeparator(t *testing.T) {
	cases := []struct {
		cells []string
		want  bool
	}{
		{[]string{"---", ":---:", ":---", "---:"}, true},
		{[]string{"-", ":-:"}, true},
		{[]string{"---", "--- x"}, false},
		{[]string{""}, false},
		{[]string{"::"}, false},
		{[]string{"Q1", "---"}, false},
	}
	for _, c := range cases {
		if got := researchAllSeparator(c.cells); got != c.want {
			t.Errorf("researchAllSeparator(%q) = %v, want %v", c.cells, got, c.want)
		}
	}
}

func TestResearchStoreSplitRow(t *testing.T) {
	cases := []struct {
		line  string
		cells []string
		ok    bool
	}{
		{"a | b", nil, false},
		{"|a|b|", []string{"a", "b"}, true},
		{"  | a \\| b | c |  ", []string{"a | b", "c"}, true},
		{"| a | b", []string{"a", "b"}, true}, // no closing pipe
		{"|", []string{""}, true},
		// current behavior: a final "\|" is read as the closing pipe, so the
		// backslash stays in the last cell instead of escaping the pipe.
		{"| a | b \\|", []string{"a", "b \\"}, true},
		{"| a | b \\", []string{"a", "b \\"}, true}, // trailing backslash, no pipe
	}
	for _, c := range cases {
		cells, ok := researchSplitRow(c.line)
		if ok != c.ok || !reflect.DeepEqual(cells, c.cells) {
			t.Errorf("researchSplitRow(%q) = %q %v, want %q %v", c.line, cells, ok, c.cells, c.ok)
		}
	}
}

// TestResearchStoreParseRowForms: alignment rule rows are skipped, a row with
// no closing pipe or a trailing backslash still counts, rows with an empty #
// cell never clash, and three copies of one id name only the first pair.
func TestResearchStoreParseRowForms(t *testing.T) {
	head := "**Status:** in progress\n\n## Sub-questions\n\n| # | Sub-question | Lane | Status |\n"
	body := head + "|:---:|:---|---:|---|\n" +
		"| Q1 | a | web | open\n" +
		"| Q2 | b | web | open \\|\n" +
		"| Q3 | c | web | open \\\n" +
		"|  | d | web | open |\n" +
		"|  | e | web | open |\n"
	doc, warns, err := researchParse([]byte(body))
	if err != nil || len(warns) != 0 {
		t.Fatalf("parse: %q %v", warns, err)
	}
	want := []ResearchRow{
		{"Q1", "a", "web", "open"},
		{"Q2", "b", "web", "open \\"}, // current behavior: see TestResearchStoreSplitRow
		{"Q3", "c", "web", "open \\"},
		{"", "d", "web", "open"},
		{"", "e", "web", "open"},
	}
	if !reflect.DeepEqual(doc.Rows, want) {
		t.Errorf("rows = %q\nwant %q", doc.Rows, want)
	}

	three := head + "|---|---|---|---|\n| Q1 | a | web | open |\n| Q1 | b | web | open |\n| Q1 | c | web | open |\n"
	doc, _, err = researchParse([]byte(three))
	if errorClassOf(err) != "data" || err.Error() != "Sub-questions rows 1 and 2 hold the same # cell" {
		t.Fatalf("err = %v, want the data error of rows 1 and 2", err)
	}
	if len(doc.Rows) != 3 {
		t.Errorf("doc holds %d rows, want all 3 parsed rows", len(doc.Rows))
	}
}
