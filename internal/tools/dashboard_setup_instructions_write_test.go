package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	version "github.com/rnagrodzki/sdlc-plugin"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// setupInstrEntry is an entry with the default settings.
func setupInstrEntry(text string) DashboardSetupInstruction {
	return DashboardSetupInstruction{Text: text, OnQuestionNotAllowed: "skip"}
}

// setupInstrEntries gives one default entry for each text. With no text it
// gives an empty, non-nil list.
func setupInstrEntries(texts ...string) []DashboardSetupInstruction {
	out := []DashboardSetupInstruction{}
	for _, text := range texts {
		out = append(out, setupInstrEntry(text))
	}
	return out
}

// setupInstrHash is the hash that the page reads for a list. "" when absent.
func setupInstrHash(t *testing.T, root, file, key string) string {
	t.Helper()
	return dashSetupState(t, root).Instructions.Files[file][key].Hash
}

// setupInstrSet is a set with the current hash of the list.
func setupInstrSet(t *testing.T, root, file, key string, entries []DashboardSetupInstruction) DashboardSetupInstructionChange {
	t.Helper()
	return DashboardSetupInstructionChange{File: file, Key: key, Op: "set", Hash: setupInstrHash(t, root, file, key), Entries: entries}
}

// setupInstrRemove is a remove with the current hash of the list.
func setupInstrRemove(t *testing.T, root, file, key string) DashboardSetupInstructionChange {
	t.Helper()
	return DashboardSetupInstructionChange{File: file, Key: key, Op: "remove", Hash: setupInstrHash(t, root, file, key)}
}

func setupInstrIn(changes ...DashboardSetupInstructionChange) DashboardSetupSaveIn {
	return DashboardSetupSaveIn{Instructions: changes}
}

// setupInstrRun returns the texts that a run in root uses for key.
func setupInstrRun(t *testing.T, root, key string) []string {
	t.Helper()
	lists, err := config.ReadInstructions(root)
	if err != nil {
		t.Fatalf("ReadInstructions: %v", err)
	}
	texts := []string{}
	for _, in := range lists[key] {
		texts = append(texts, in.Text)
	}
	return texts
}

func setupInstrFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// setupInstrInvalid fails unless err refuses exactly one list, and returns its row.
func setupInstrInvalid(t *testing.T, err error) SetupFieldError {
	t.Helper()
	var invalid *DashboardSetupInvalid
	if !errors.As(err, &invalid) || len(invalid.Fields) != 1 {
		t.Fatalf("err = %v, want *DashboardSetupInvalid with one field", err)
	}
	return invalid.Fields[0]
}

// replaceInstructionsWrite replaces writeInstructionsFunc for the test.
func replaceInstructionsWrite(t *testing.T, fn func(path, name string, v map[string]any) (bool, error)) {
	t.Helper()
	orig := writeInstructionsFunc
	t.Cleanup(func() { writeInstructionsFunc = orig })
	writeInstructionsFunc = fn
}

const setupInstrChanged = "The list changed on disk. Reload the page."

const setupInstrEmpty = "Only the project file can hold an empty list. To delete this list, use remove."

func TestDashboardSetupInstructions_LimitCoversKeys(t *testing.T) {
	// docs/dashboard.md states the limit as 39: 13 keys in each of 3 files.
	if maxSetupInstructionChanges != 39 {
		t.Errorf("maxSetupInstructionChanges = %d, want 39", maxSetupInstructionChanges)
	}
}

// Each row of the file state table.
func TestDashboardSetupInstructions_FileStates(t *testing.T) {
	const ship = "[[instructions.ship]]\ntext = [ \"s1\",  's2' ] # both\nnormalQuestions = false\n"

	t.Run("change one list", func(t *testing.T) {
		root, userPath := saveRepo(t, "# top\n[[instructions.pr]]\ntext = \"old\"\n\n# about ship\n"+ship+"\n[jira]\n# the project\ndefaultProject = \"A\"\n",
			"[[instructions.pr]]\ntext = \"mine\"\n", "[[instructions.pr]]\ntext = \"user\"\n")
		others := saveSnapshot(saveLocalPath(root), userPath)
		entries := []DashboardSetupInstruction{
			setupInstrEntry("Open the PR."),
			{Text: "Say \"hi\"\nto 'all' — ü", NormalQuestions: true, CriticalQuestions: true, OnQuestionNotAllowed: "decide"},
		}
		out := saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "team", "pr", entries)))
		if want := []DashboardSetupWrite{{Section: "instructions", ID: "team/pr", File: saveConfigPath(root)}}; !slices.Equal(out.Written, want) {
			t.Errorf("written = %+v, want %+v", out.Written, want)
		}
		got := setupInstrFile(t, saveConfigPath(root))
		if n := strings.Count(got, "[[instructions.pr]]"); n != 2 {
			t.Errorf("%d pr tables, want 2:\n%s", n, got)
		}
		for _, part := range []string{"# top\n", "# about ship\n" + ship, "[jira]\n# the project\ndefaultProject = \"A\"\n"} {
			if !strings.Contains(got, part) {
				t.Errorf("the file lost %q:\n%s", part, got)
			}
		}
		// Only the second entry has settings that are not a default.
		if strings.Count(got, "normalQuestions") != 2 || strings.Count(got, "criticalQuestions") != 1 || strings.Count(got, "onQuestionNotAllowed") != 1 {
			t.Errorf("a default setting was written:\n%s", got)
		}
		if state := dashSetupState(t, root).Instructions.Files["team"]["pr"].Entries; !slices.Equal(state, entries) {
			t.Errorf("entries = %+v, want %+v", state, entries)
		}
		if run := setupInstrRun(t, root, "pr"); !slices.Equal(run, []string{entries[0].Text, entries[1].Text, "mine"}) {
			t.Errorf("run uses %q, want the two sent texts and the project text", run)
		}
		if after := saveSnapshot(saveLocalPath(root), userPath); !reflect.DeepEqual(after, others) {
			t.Errorf("another file changed: %v", after)
		}
	})

	t.Run("no section", func(t *testing.T) {
		root, _ := saveRepo(t, "[jira]\ndefaultProject = \"A\"\n", "", "")
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "team", "pr", setupInstrEntries("one"))))
		if got := setupInstrFile(t, saveConfigPath(root)); strings.Count(got, "[[instructions.pr]]") != 1 {
			t.Errorf("want one new table:\n%s", got)
		}
		if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, []string{"one"}) {
			t.Errorf("run uses %q", got)
		}
	})

	t.Run("empty project list hides the user list", func(t *testing.T) {
		root, userPath := saveRepo(t, "", "[[instructions.pr]]\ntext = \"mine\"\n", "[[instructions.pr]]\ntext = \"user\"\n")
		before := setupInstrFile(t, userPath)
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "project", "pr", setupInstrEntries())))
		got := setupInstrFile(t, saveLocalPath(root))
		if !strings.Contains(got, "[instructions]\npr = []") || strings.Contains(got, "\n[[instructions.pr]]") {
			t.Errorf("want pr = [] under [instructions]:\n%s", got)
		}
		if run := setupInstrRun(t, root, "pr"); len(run) != 0 {
			t.Errorf("run uses %q, want none", run)
		}
		if setupInstrFile(t, userPath) != before {
			t.Error("the user file changed")
		}
	})

	t.Run("remove the only list", func(t *testing.T) {
		root, _ := saveRepo(t, "", "[[instructions.pr]]\ntext = \"mine\"\n", "[[instructions.pr]]\ntext = \"user\"\n")
		saveOK(t, root, setupInstrIn(setupInstrRemove(t, root, "project", "pr")))
		section, ok := saveValue(t, saveLocalPath(root), "instructions")
		if table, isTable := section.(map[string]any); !ok || !isTable || len(table) != 0 {
			t.Errorf("instructions = %v, want an empty table", section)
		}
		if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, []string{"user"}) {
			t.Errorf("run uses %q, want the user list", got)
		}
	})

	t.Run("equal list keeps its stored form", func(t *testing.T) {
		const content = "[[instructions.pr]]\ntext = [\"a\", \"b\"] # keep\n"
		root, _ := saveRepo(t, content, "", "")
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "team", "pr", setupInstrEntries("a", "b"))))
		if got := setupInstrFile(t, saveConfigPath(root)); !strings.Contains(got, content) {
			t.Errorf("the stored form changed:\n%s", got)
		}
	})
}

// A user save keeps the project list of the same key, and files that do not
// exist are made. The rows are in write order.
func TestDashboardSetupInstructions_ThreeFiles(t *testing.T) {
	root, userPath := saveRepo(t, "", "", "")
	out := saveOK(t, root, DashboardSetupSaveIn{
		Changes: []DashboardSetupChange{saveSet("jira", "defaultProject", "NEW")},
		Instructions: []DashboardSetupInstructionChange{
			setupInstrSet(t, root, "project", "pr", setupInstrEntries("project")),
			setupInstrSet(t, root, "team", "pr", setupInstrEntries("team")),
			setupInstrSet(t, root, "user", "pr", setupInstrEntries("user")),
		},
	})
	want := []DashboardSetupWrite{
		{Section: "jira", File: saveConfigPath(root)},
		{Section: "instructions", ID: "user/pr", File: userPath},
		{Section: "instructions", ID: "team/pr", File: saveConfigPath(root)},
		{Section: "instructions", ID: "project/pr", File: saveLocalPath(root)},
	}
	if !slices.Equal(out.Written, want) {
		t.Errorf("written = %+v, want %+v", out.Written, want)
	}
	if v, _ := saveValue(t, saveConfigPath(root), "jira.defaultProject"); v != "NEW" {
		t.Errorf("jira.defaultProject = %v: the list write lost the form write", v)
	}
	saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "user", "pr", setupInstrEntries("user 2"))))
	if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, []string{"team", "project"}) {
		t.Errorf("run uses %q, want the team and the project list", got)
	}
}

// Both shipped templates accept a first list and keep their comments.
func TestDashboardSetupInstructions_Templates(t *testing.T) {
	root, _ := saveRepo(t, version.ConfigTemplate, version.LocalTemplate, "")
	for _, file := range []string{"team", "project"} {
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, file, "pr", setupInstrEntries(file))))
	}
	saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "project", "ship", setupInstrEntries())))
	if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, []string{"team", "project"}) {
		t.Errorf("run uses %q", got)
	}
	for path, tmpl := range map[string]string{saveConfigPath(root): version.ConfigTemplate, saveLocalPath(root): version.LocalTemplate} {
		if lost, err := setupLostComment([]byte(tmpl), []byte(setupInstrFile(t, path))); err != nil || lost != "" {
			t.Errorf("%s lost %q (%v)", path, lost, err)
		}
	}
}

// Each TOML form of a list gives exactly the sent list for a set, an empty
// list and a remove, and keeps the other list.
func TestDashboardSetupInstructions_Forms(t *testing.T) {
	forms := []struct{ name, content string }{
		{"table array", "# top\n[[instructions.pr]]\ntext = \"old\"\n\n# ship\n[[instructions.ship]]\ntext = \"keep\" # why\n"},
		{"inline array", "# top\n[instructions]\npr = [{text = \"old\"}]\n# ship\nship = [{text = \"keep\"}] # why\n"},
		{"dotted key", "# top\ninstructions.pr = [{text = \"old\"}]\n# ship\ninstructions.ship = [{text = \"keep\"}]\n"},
		{"inline table", "# top\ninstructions = { pr = [{text = \"old\"}], ship = [{text = \"keep\"}] }\n\n[jira]\ndefaultProject = \"A\"\n"},
		{"last line", "[[instructions.ship]]\ntext = \"keep\"\n\n# the pr list\n[[instructions.pr]]\ntext = \"old\"\n"},
	}
	ops := []struct {
		name    string
		entries []DashboardSetupInstruction // nil for a remove
		want    []string
	}{
		{"set", setupInstrEntries("new 1", "new\r\n2"), []string{"new 1", "new\r\n2"}},
		{"empty", setupInstrEntries(), []string{}},
		{"remove", nil, []string{}},
	}
	encodings := map[string]func(string) string{
		"LF":           func(s string) string { return s },
		"CRLF":         func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
		"no final end": func(s string) string { return strings.TrimSuffix(s, "\n") },
	}
	for _, form := range forms {
		for _, op := range ops {
			for enc, encode := range encodings {
				t.Run(form.name+"/"+op.name+"/"+enc, func(t *testing.T) {
					content := encode(form.content)
					root, _ := saveRepo(t, "", content, "")
					change := setupInstrRemove(t, root, "project", "pr")
					if op.entries != nil {
						change.Op, change.Entries = "set", op.entries
					}
					saveOK(t, root, setupInstrIn(change))
					if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, op.want) {
						t.Errorf("pr = %q, want %q", got, op.want)
					}
					if got := setupInstrRun(t, root, "ship"); !slices.Equal(got, []string{"keep"}) {
						t.Errorf("ship = %q, want keep", got)
					}
					got := setupInstrFile(t, saveLocalPath(root))
					if lost, err := setupLostComment([]byte(content), []byte(got)); err != nil || lost != "" {
						t.Errorf("lost %q (%v):\n%s", lost, err, got)
					}
					if _, present := dashSetupState(t, root).Instructions.Files["project"]["pr"]; present != (op.entries != nil) {
						t.Errorf("pr present = %v", present)
					}
					if enc == "CRLF" && strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
						t.Errorf("a line has no CRLF end: %q", got)
					}
				})
			}
		}
	}
}

// A write that would delete a comment fails, the file stays, and a later file
// is still written.
func TestDashboardSetupInstructions_CommentKept(t *testing.T) {
	cases := []struct{ name, content, comment string }{
		{"line in an inline array", "[instructions]\npr = [\n  # why\n  {text = \"old\"},\n]\n", "# why"},
		{"end of a replaced line", "[[instructions.pr]]\ntext = \"old\" # why\n", "# why"},
		{"dotted key of another list", "instructions.pr = [{text = \"old\"}]\ninstructions.ship = [{text = \"s\"}] # why\n", "# why"},
		{"same comment two times", "# why\n[[instructions.pr]]\ntext = \"old\" # why\n", "# why"},
		{"secret in the comment", "[[instructions.pr]]\ntext = \"old\" # ghp_abcdefghijklmnopqrstuvwxyz0123456789\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := saveRepo(t, tc.content, "", "")
			out, err := DashboardSetupSave(root, setupInstrIn(
				setupInstrSet(t, root, "team", "pr", setupInstrEntries("new")),
				setupInstrSet(t, root, "project", "pr", setupInstrEntries("project"))))
			if err != nil {
				t.Fatal(err)
			}
			if out.OK || len(out.Failed) != 1 {
				t.Fatalf("out = %+v, want one failed list", out)
			}
			f := out.Failed[0]
			if f.Section != "instructions" || f.ID != "team/pr" || f.File != saveConfigPath(root) || !strings.Contains(f.Message, tc.comment) || strings.Contains(f.Message, "ghp_") {
				t.Errorf("failed = %+v", f)
			}
			if !strings.Contains(f.Suggestion, "by hand") {
				t.Errorf("suggestion = %q, want the hand edit", f.Suggestion)
			}
			if got := setupInstrFile(t, saveConfigPath(root)); got != tc.content {
				t.Errorf("the file changed:\n%s", got)
			}
			if want := []DashboardSetupWrite{{Section: "instructions", ID: "project/pr", File: saveLocalPath(root)}}; !slices.Equal(out.Written, want) {
				t.Errorf("written = %+v, want %+v", out.Written, want)
			}
			if left, err := os.ReadDir(paths.ScratchDir(root)); err != nil || len(left) != 0 {
				t.Errorf("scratch folder holds %v (%v), want no check copy", left, err)
			}
		})
	}
}

// A write that makes a file larger than the read limit fails: no later read
// would accept that file.
func TestDashboardSetupInstructions_ResultTooLarge(t *testing.T) {
	sized := func(n int) string { return "x = \"" + strings.Repeat("a", n-len("x = \"\"\n")) + "\"\n" }
	entries := setupInstrEntries(strings.Repeat("b", 200))

	// The count of bytes that the write adds to the file.
	small, _ := saveRepo(t, "", sized(100), "")
	saveOK(t, small, setupInstrIn(setupInstrSet(t, small, "project", "pr", entries)))
	added := len(setupInstrFile(t, saveLocalPath(small))) - 100

	t.Run("at the limit", func(t *testing.T) {
		root, _ := saveRepo(t, "", sized(maxCheckedFileBytes-added), "")
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "project", "pr", entries)))
		if n := len(setupInstrFile(t, saveLocalPath(root))); n != maxCheckedFileBytes {
			t.Errorf("the file has %d bytes, want %d", n, maxCheckedFileBytes)
		}
		if got := setupInstrRun(t, root, "pr"); len(got) != 1 {
			t.Errorf("run uses %d entries, want 1", len(got))
		}
	})

	t.Run("one byte over", func(t *testing.T) {
		content := sized(maxCheckedFileBytes - added + 1)
		root, _ := saveRepo(t, "", content, "")
		out, err := DashboardSetupSave(root, setupInstrIn(setupInstrSet(t, root, "project", "pr", entries)))
		if err != nil {
			t.Fatal(err)
		}
		want := []DashboardSetupFailure{{
			Section: "instructions", ID: "project/pr", File: saveLocalPath(root),
			Message: fmt.Sprintf("the file would be too large after the write: %s would have %d bytes. The limit is %d",
				saveLocalPath(root), maxCheckedFileBytes+1, maxCheckedFileBytes),
			Suggestion: "Shorten the instruction lists or remove one, then save again.",
		}}
		if out.OK || !slices.Equal(out.Failed, want) {
			t.Errorf("ok = %v, failed = %+v; want %+v", out.OK, out.Failed, want)
		}
		if setupInstrFile(t, saveLocalPath(root)) != content {
			t.Error("the file changed")
		}
	})
}

// Each check of checkSetupInstructionWrite that cannot run refuses the write.
func TestCheckSetupInstructionWrite_CheckFails(t *testing.T) {
	boom := errors.New("boom")
	const before = "# top\n[[instructions.pr]]\ntext = \"old\"\n"
	cases := []struct {
		name  string
		setup func(t *testing.T, path string) // path is the real file
		msg   string
		cause error // nil when the cause has no fixed value
	}{
		{"read of the file", func(t *testing.T, path string) {
			replaceReadFile(t, func(string) ([]byte, error) { return nil, boom })
		}, "read {path}: boom", boom},
		{"folder of the copy", func(t *testing.T, path string) {
			orig := mkdirTempFunc
			t.Cleanup(func() { mkdirTempFunc = orig })
			mkdirTempFunc = func(string, string) (string, error) { return "", boom }
		}, "make a folder to check the write: boom", boom},
		{"write of the copy", func(t *testing.T, path string) {
			replaceWriteFile(t, func(string, []byte, os.FileMode) error { return boom })
		}, "copy {path} to check the write: boom", boom},
		{"section write on the copy", func(t *testing.T, path string) {
			// A folder in place of the copy: the section write cannot read it.
			replaceWriteFile(t, func(p string, _ []byte, _ os.FileMode) error { return os.Mkdir(p, 0o755) })
		}, "check the write of [instructions] in {path} on a copy: ", nil},
		{"read of the copy", func(t *testing.T, path string) {
			replaceReadFile(t, func(p string) ([]byte, error) {
				if p != path {
					return nil, boom
				}
				return os.ReadFile(p)
			})
		}, "read the check copy of {path}: boom", boom},
		{"compare of the comments", func(t *testing.T, path string) {
			replaceReadFile(t, func(p string) ([]byte, error) {
				if p != path {
					return []byte("[bad"), nil
				}
				return os.ReadFile(p)
			})
		}, "compare the comments of {path}: ", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := saveRepo(t, before, "", "")
			path := saveConfigPath(root)
			change := setupInstrSet(t, root, "team", "pr", setupInstrEntries("new"))
			w := &setupInstructionWrite{path: path, section: map[string]any{"pr": setupInstructionValue(change.Entries)}, ids: []string{change.id()}}
			if err := checkSetupInstructionWrite(root, w); err != nil {
				t.Fatalf("the check fails with no fault: %v", err)
			}
			tc.setup(t, path)
			err := checkSetupInstructionWrite(root, w)
			want := strings.ReplaceAll(tc.msg, "{path}", path)
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("err = %v does not wrap the cause", err)
			}

			// The save names the list in failed and does not run the write.
			replaceInstructionsWrite(t, func(string, string, map[string]any) (bool, error) {
				t.Error("the write ran")
				return false, nil
			})
			out := DashboardSetupSaveOut{}
			writeSetupInstructions(root, map[string]*setupInstructionWrite{"team": w}, &out)
			if out.OK || len(out.Failed) != 1 || out.Failed[0].ID != "team/pr" || !strings.HasPrefix(out.Failed[0].Message, want) {
				t.Errorf("out = %+v, want team/pr in failed", out)
			}
			if got := setupInstrFile(t, path); got != before {
				t.Errorf("the file changed:\n%s", got)
			}
		})
	}

	// The real write gives the comment refusal of the section writer, with the
	// real path, so the check lets it through.
	t.Run("comment refusal of the section writer", func(t *testing.T) {
		// TOML has no form for a channel, so the in-place edit cannot run. The
		// file has a comment line, so the section writer refuses a full rewrite.
		root, _ := saveRepo(t, "", "# kept\n[instructions]\npr = []\n", "")
		w := &setupInstructionWrite{path: saveLocalPath(root), section: map[string]any{"pr": make(chan int)}, ids: []string{"project/pr"}}
		if _, err := config.WriteFileSection(saveLocalPath(root), "instructions", setupCopyTable(w.section)); !errors.Is(err, config.ErrWouldDropComments) {
			t.Fatalf("err = %v, want config.ErrWouldDropComments: the case tests nothing", err)
		}
		if err := checkSetupInstructionWrite(root, w); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})
}

// replaceReadFile replaces readFileFunc for the test.
func replaceReadFile(t *testing.T, fn func(string) ([]byte, error)) {
	t.Helper()
	orig := readFileFunc
	t.Cleanup(func() { readFileFunc = orig })
	readFileFunc = fn
}

// replaceWriteFile replaces writeFileFunc for the test.
func replaceWriteFile(t *testing.T, fn func(string, []byte, os.FileMode) error) {
	t.Helper()
	orig := writeFileFunc
	t.Cleanup(func() { writeFileFunc = orig })
	writeFileFunc = fn
}

func TestSetupTOMLComments(t *testing.T) {
	cases := []struct {
		name, data string
		want       []string
	}{
		{"none", "a = 1\n", nil},
		{"empty", "", nil},
		{"own line and end of line", "# one\na = 1 # two\n[t] # three\n", []string{"# one", "# two", "# three"}},
		{"inside an array", "a = [ # one\n  # two\n  1, # three\n]\n", []string{"# one", "# two", "# three"}},
		{"number sign in a text", "a = \"# no\"\nb = '# no'\n", nil},
		{"spaces and CRLF", "  # one  \r\na = 1\r\n", []string{"# one"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := setupTOMLComments([]byte(tc.data))
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %q (%v), want %q", got, err, tc.want)
			}
		})
	}
	if _, err := setupTOMLComments([]byte("[bad")); err == nil {
		t.Error("bad TOML gives no error")
	}
}

func TestSetupLostComment(t *testing.T) {
	cases := []struct{ name, before, after, want string }{
		{"no comment", "a = 1\n", "a = 2\n", ""},
		{"comment stays", "# x\na = 1\n", "# x\na = 2\n", ""},
		{"comment moves", "# x\na = 1\n", "a = 2 # x\n", ""},
		{"comment is gone", "# x\na = 1\n", "a = 2\n", "# x"},
		{"first lost comment", "# x\n# y\na = 1\n", "a = 2\n", "# x"},
		{"one of two equal comments is gone", "# x\na = 1 # x\n", "# x\na = 2\n", "# x"},
		{"commented line is live now", "# [instructions]\na = 1\n", "a = 1\n[instructions]\n", ""},
		{"commented line is live only as a part", "# [instructions]\na = 1\n", "a = 1\n[instructions.x]\n", "# [instructions]"},
		{"empty comment line", "#\na = 1\n", "\na = 1\n", "#"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := setupLostComment([]byte(tc.before), []byte(tc.after))
			if err != nil || got != tc.want {
				t.Errorf("got %q (%v), want %q", got, err, tc.want)
			}
		})
	}
	for _, pair := range [][2]string{{"[bad", "a = 1\n"}, {"a = 1\n", "[bad"}} {
		if _, err := setupLostComment([]byte(pair[0]), []byte(pair[1])); err == nil {
			t.Errorf("%q: bad TOML gives no error", pair)
		}
	}
}

// Each refused request gives a DomainError that does not print the sent value,
// and no file changes.
func TestDashboardSetupInstructions_RequestRules(t *testing.T) {
	const sent = "zz-sent-value"
	const note = " (the first change is instructions[1])"
	ok := DashboardSetupInstructionChange{File: "project", Key: "pr", Op: "set", Entries: setupInstrEntries("a")}
	with := func(edit func(c *DashboardSetupInstructionChange)) DashboardSetupInstructionChange {
		c := ok
		c.Key = "ship"
		edit(&c)
		return c
	}
	many := make([]DashboardSetupInstructionChange, maxSetupInstructionChanges+1)
	cases := []struct {
		name       string
		changes    []DashboardSetupInstructionChange
		msg        string
		suggestion string
	}{
		{"none", []DashboardSetupInstructionChange{}, "changes, guardrails and instructions are empty", "Change a field, a guardrail or an instruction list, then save."},
		{"too many", many, fmt.Sprintf("instructions has %d entries, over the limit of %d", maxSetupInstructionChanges+1, maxSetupInstructionChanges), "Save at most 39 instruction lists at one time."},
		{"file", []DashboardSetupInstructionChange{ok, with(func(c *DashboardSetupInstructionChange) { c.File = sent })}, "instructions[2].file is not a known file" + note, "Use one of: user, team, project."},
		{"key", []DashboardSetupInstructionChange{ok, with(func(c *DashboardSetupInstructionChange) { c.Key = sent })}, "instructions[2].key is not a known key" + note, "Use one of: " + strings.Join(config.InstructionKeys, ", ") + "."},
		{"op", []DashboardSetupInstructionChange{ok, with(func(c *DashboardSetupInstructionChange) { c.Op = sent })}, "instructions[2].op is not a known op" + note, "Use one of: set, remove."},
		{"twice", []DashboardSetupInstructionChange{ok, with(func(*DashboardSetupInstructionChange) {}), ok}, "instructions[1] and instructions[3] change the same list" + note, "Send one change for each file and key."},
		{"two broken rules", []DashboardSetupInstructionChange{with(func(c *DashboardSetupInstructionChange) { c.Key, c.Op = sent, sent }), with(func(c *DashboardSetupInstructionChange) { c.File = sent })}, "instructions[1].key is not a known key" + note, "Use one of: " + strings.Join(config.InstructionKeys, ", ") + "."},
		{"set with no entries", []DashboardSetupInstructionChange{with(func(c *DashboardSetupInstructionChange) { c.Entries = nil })}, "instructions[1] has op set with no entries", "Send entries, or use remove."},
		{"remove with entries", []DashboardSetupInstructionChange{with(func(c *DashboardSetupInstructionChange) { c.Op, c.Entries = "remove", setupInstrEntries(sent) })}, "instructions[1] has op remove with entries", "Send no entries with remove."},
		{"remove with an empty list", []DashboardSetupInstructionChange{with(func(c *DashboardSetupInstructionChange) { c.Op, c.Entries = "remove", setupInstrEntries() })}, "instructions[1] has op remove with entries", "Send no entries with remove."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, userPath := saveRepo(t, "", "", "")
			before := saveSnapshot(saveConfigPath(root), saveLocalPath(root), userPath)
			_, err := DashboardSetupSave(root, DashboardSetupSaveIn{Instructions: tc.changes})
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %v, want a DomainError", err)
			}
			if want := saveRequestMsg(tc.msg); de.Msg != want || de.Suggestion != tc.suggestion {
				t.Errorf("msg = %q, suggestion = %q; want %q and %q", de.Msg, de.Suggestion, want, tc.suggestion)
			}
			if strings.Contains(de.Msg+de.Suggestion, sent) {
				t.Errorf("the error prints the sent value: %q %q", de.Msg, de.Suggestion)
			}
			if after := saveSnapshot(saveConfigPath(root), saveLocalPath(root), userPath); !reflect.DeepEqual(after, before) {
				t.Error("a file changed")
			}
		})
	}
}

// Absent and null entries in the request JSON are no entries. [] is an empty list.
func TestDashboardSetupInstructions_EntriesJSON(t *testing.T) {
	for body, wantErr := range map[string]bool{
		`{"file":"project","key":"pr","op":"set","hash":""}`:                true,
		`{"file":"project","key":"pr","op":"set","hash":"","entries":null}`: true,
		`{"file":"project","key":"pr","op":"set","hash":"","entries":[]}`:   false,
	} {
		var c DashboardSetupInstructionChange
		if err := json.Unmarshal([]byte(body), &c); err != nil {
			t.Fatal(err)
		}
		if err := checkSetupInstructionRequest([]DashboardSetupInstructionChange{c}); (err != nil) != wantErr {
			t.Errorf("%s: err = %v, want an error: %v", body, err, wantErr)
		}
	}
}

// A save of every list of every file is at the limit and works.
func TestDashboardSetupInstructions_AtChangeLimit(t *testing.T) {
	root, _ := saveRepo(t, "", "", "")
	var changes []DashboardSetupInstructionChange
	for _, file := range []string{"team", "project", "user"} {
		for _, key := range config.InstructionKeys {
			changes = append(changes, DashboardSetupInstructionChange{File: file, Key: key, Op: "set", Entries: setupInstrEntries(file + " " + key)})
		}
	}
	if len(changes) != maxSetupInstructionChanges {
		t.Fatalf("%d changes, want %d", len(changes), maxSetupInstructionChanges)
	}
	if out := saveOK(t, root, setupInstrIn(changes...)); len(out.Written) != maxSetupInstructionChanges {
		t.Errorf("%d lists written, want %d", len(out.Written), maxSetupInstructionChanges)
	}
	for _, key := range config.InstructionKeys {
		if got := setupInstrRun(t, root, key); !slices.Equal(got, []string{"team " + key, "project " + key}) {
			t.Errorf("%s = %q", key, got)
		}
	}
}

// Each refused list gives its message, and no file changes.
func TestDashboardSetupInstructions_ListRules(t *testing.T) {
	const secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	const stored = "[[instructions.pr]]\ntext = \"old\"\n"
	hash := setupInstructionHash(setupInstrEntries("old"))
	long := strings.Repeat("long ", setupInstructionErrorMax)
	entry := func(e DashboardSetupInstruction) []DashboardSetupInstruction {
		return []DashboardSetupInstruction{e}
	}
	cases := []struct {
		name, local string
		file, op    string
		hash        string
		entries     []DashboardSetupInstruction
		want        string // the start of the message; the whole message unless cut
		cut         bool
	}{
		{"empty team list", stored, "team", "set", "", setupInstrEntries(), setupInstrEmpty, false},
		{"empty user list", stored, "user", "set", "", setupInstrEntries(), setupInstrEmpty, false},
		{"other hash", stored, "project", "set", "0000000000000000", setupInstrEntries("a"), setupInstrChanged, false},
		{"list is new on disk", stored, "project", "set", "", setupInstrEntries("a"), setupInstrChanged, false},
		{"list is gone", "", "project", "set", hash, setupInstrEntries("a"), setupInstrChanged, false},
		{"remove with another hash", stored, "project", "remove", "", nil, setupInstrChanged, false},
		{"remove of no list", "", "project", "remove", "", nil, "The file does not hold this list, so there is nothing to remove. Reload the page.", false},
		{"blank text", stored, "project", "set", hash, setupInstrEntries("a", "  "),
			"instructions.pr[2].text: the text is blank. set a non-blank string or a non-empty array of strings.", false},
		{"long text", stored, "project", "set", hash, setupInstrEntries(strings.Repeat("é", config.MaxInstructionText+1)),
			"instructions.pr[1].text: the text has 4001 characters. The limit is 4000. shorten the text or split it into 2 instructions.", false},
		{"too many entries", stored, "project", "set", hash, setupInstrEntries(strings.Split(strings.Repeat("a,", config.MaxInstructionsPerKey)+"a", ",")...),
			"instructions.pr: the list has 51 instructions after text expansion. The limit is 50. split or shorten the list.", false},
		{"entry with a secret", stored, "project", "set", hash, entry(DashboardSetupInstruction{Text: "a", OnQuestionNotAllowed: secret}),
			"instructions.pr[1].onQuestionNotAllowed: the value ", true},
		{"entry with a long value", stored, "project", "set", hash, entry(DashboardSetupInstruction{Text: "a", OnQuestionNotAllowed: long}),
			"instructions.pr[1].onQuestionNotAllowed: the value ", true},
		{"bad file", "[[instructions.ship]]\ntext = \" \"\n", "project", "set", "", setupInstrEntries("a"),
			"instructions.ship[1].text: the text is blank. set a non-blank string or a non-empty array of strings.", false},
		{"bad file with a secret", "[[instructions.ship]]\ntext = \"a\"\nonQuestionNotAllowed = \"" + secret + "\"\n", "project", "set", "", setupInstrEntries("a"),
			"instructions.ship[1].onQuestionNotAllowed: the value ", true},
		{"bad file with a long value", "[[instructions.ship]]\ntext = \"a\"\nonQuestionNotAllowed = \"" + long + "\"\n", "project", "set", "", setupInstrEntries("a"),
			"instructions.ship[1].onQuestionNotAllowed: the value ", true},
		{"section is not a table", "instructions = 1\n", "project", "set", "", setupInstrEntries("a"),
			"instructions: the value is not a table. use [[instructions.<key>]] entries.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, userPath := saveRepo(t, "", tc.local, "")
			before := saveSnapshot(saveConfigPath(root), saveLocalPath(root), userPath)
			_, err := DashboardSetupSave(root, DashboardSetupSaveIn{
				Changes:      []DashboardSetupChange{saveSet("jira", "defaultProject", "NEW")},
				Instructions: []DashboardSetupInstructionChange{{File: tc.file, Key: "pr", Op: tc.op, Hash: tc.hash, Entries: tc.entries}},
			})
			f := setupInstrInvalid(t, err)
			if f.Section != "instructions" || f.Field != tc.file+"/pr" || f.Path != "instructions.pr" {
				t.Errorf("row = %+v", f)
			}
			if (!tc.cut && f.Message != tc.want) || !strings.HasPrefix(f.Message, tc.want) {
				t.Errorf("message = %q, want %q", f.Message, tc.want)
			}
			if strings.Contains(f.Message, secret) || utf8.RuneCountInString(f.Message) > setupInstructionErrorMax {
				t.Errorf("the message is not masked or not cut: %q", f.Message)
			}
			if strings.Contains(tc.name, "long value") && !strings.HasSuffix(f.Message, "… use \"skip\" or \"decide\".") {
				t.Errorf("message = %q, want a cut problem and the whole fix", f.Message)
			}
			if after := saveSnapshot(saveConfigPath(root), saveLocalPath(root), userPath); !reflect.DeepEqual(after, before) {
				t.Error("a file changed")
			}
		})
	}

	t.Run("at the limits", func(t *testing.T) {
		root, _ := saveRepo(t, "", "", "")
		texts := slices.Repeat([]string{strings.Repeat("é", config.MaxInstructionText)}, config.MaxInstructionsPerKey)
		saveOK(t, root, setupInstrIn(setupInstrSet(t, root, "project", "pr", setupInstrEntries(texts...))))
		if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, texts) {
			t.Errorf("run uses %d entries, want %d", len(got), len(texts))
		}
	})

	t.Run("two lists", func(t *testing.T) {
		root, _ := saveRepo(t, "", "", "")
		_, err := DashboardSetupSave(root, setupInstrIn(
			DashboardSetupInstructionChange{File: "project", Key: "pr", Op: "set", Hash: "x", Entries: setupInstrEntries("a")},
			DashboardSetupInstructionChange{File: "project", Key: "ship", Op: "set", Entries: setupInstrEntries("fine")},
			DashboardSetupInstructionChange{File: "team", Key: "pr", Op: "set", Entries: setupInstrEntries()}))
		var invalid *DashboardSetupInvalid
		if !errors.As(err, &invalid) || len(invalid.Fields) != 2 || invalid.Fields[0].Field != "project/pr" || invalid.Fields[1].Field != "team/pr" {
			t.Errorf("err = %v, want rows for project/pr and team/pr", err)
		}
	})
}

func TestDashboardSetupInstructions_NoUserPath(t *testing.T) {
	root, _ := saveRepo(t, "", "", "")
	t.Setenv(config.UserConfigPathEnv, "")
	for _, env := range []string{"HOME", "USERPROFILE", "home"} {
		t.Setenv(env, "")
	}
	_, err := DashboardSetupSave(root, setupInstrIn(DashboardSetupInstructionChange{File: "user", Key: "pr", Op: "set", Entries: setupInstrEntries("a")}))
	if f := setupInstrInvalid(t, err); f.Field != "user/pr" || f.Message != "No user config path on this machine." {
		t.Errorf("row = %+v", f)
	}
}

// A failed file gets its lists in failed with a masked and cut message. The
// next file still runs.
func TestDashboardSetupInstructions_WriteFails(t *testing.T) {
	const secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	cases := []struct {
		name string
		err  error
		msg  string
	}{
		{"plain", errors.New("disk full"), "disk full"},
		{"secret", errors.New("disk full " + secret), "disk full "},
		{"long", errors.New(strings.Repeat("é", setupInstructionErrorMax+1)), strings.Repeat("é", setupInstructionErrorMax-1) + "…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, userPath := saveRepo(t, "", "", "")
			var order []string
			replaceInstructionsWrite(t, func(path, name string, v map[string]any) (bool, error) {
				order = append(order, path)
				if path == saveConfigPath(root) {
					return false, tc.err
				}
				return config.WriteFileSection(path, name, v)
			})
			out, err := DashboardSetupSave(root, setupInstrIn(
				setupInstrSet(t, root, "project", "pr", setupInstrEntries("p")),
				setupInstrSet(t, root, "team", "pr", setupInstrEntries("t")),
				setupInstrSet(t, root, "team", "ship", setupInstrEntries("t")),
				setupInstrSet(t, root, "user", "pr", setupInstrEntries("u"))))
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{userPath, saveConfigPath(root), saveLocalPath(root)}; !slices.Equal(order, want) {
				t.Errorf("write order = %v, want %v", order, want)
			}
			want := []DashboardSetupWrite{
				{Section: "instructions", ID: "user/pr", File: userPath},
				{Section: "instructions", ID: "project/pr", File: saveLocalPath(root)},
			}
			if out.OK || !slices.Equal(out.Written, want) || len(out.Failed) != 2 {
				t.Fatalf("out = %+v, want ok false, written %+v and 2 failed", out, want)
			}
			for i, id := range []string{"team/pr", "team/ship"} {
				f := out.Failed[i]
				if f.Section != "instructions" || f.ID != id || f.File != saveConfigPath(root) || f.Suggestion != saveCheckSuggestion("instructions", saveConfigPath(root)) {
					t.Errorf("failed[%d] = %+v", i, f)
				}
				if !strings.HasPrefix(f.Message, tc.msg) || strings.Contains(f.Message, secret) || utf8.RuneCountInString(f.Message) > setupInstructionErrorMax {
					t.Errorf("message = %q, want %q, masked and cut", f.Message, tc.msg)
				}
			}
		})
	}

	// Two files fail: each list of both files is in failed, in write order. The
	// files on disk stay.
	t.Run("two files fail", func(t *testing.T) {
		const teamFile, projectFile = "[[instructions.pr]]\ntext = \"old team\"\n", "[[instructions.pr]]\ntext = \"old project\"\n"
		root, userPath := saveRepo(t, teamFile, projectFile, "")
		replaceInstructionsWrite(t, func(path, name string, v map[string]any) (bool, error) {
			switch path {
			case userPath:
				return false, errors.New("disk full")
			case saveConfigPath(root):
				return false, fmt.Errorf("%w: the write of %s", config.ErrWouldDropComments, path)
			}
			return config.WriteFileSection(path, name, v)
		})
		out, err := DashboardSetupSave(root, setupInstrIn(
			setupInstrSet(t, root, "project", "pr", setupInstrEntries("new project")),
			setupInstrSet(t, root, "team", "pr", setupInstrEntries("new team")),
			setupInstrSet(t, root, "user", "pr", setupInstrEntries("new user"))))
		if err != nil {
			t.Fatal(err)
		}
		if out.OK || len(out.Failed) != 2 || out.Failed[0].ID != "user/pr" || out.Failed[1].ID != "team/pr" {
			t.Fatalf("out = %+v, want user/pr and team/pr in failed", out)
		}
		if got := out.Failed[0].Suggestion; got != saveCheckSuggestion("instructions", userPath) {
			t.Errorf("suggestion of a plain error = %q", got)
		}
		// Only a comment refusal (config.ErrWouldDropComments) asks for a hand edit.
		if got, want := out.Failed[1].Suggestion, "Edit instructions in "+saveConfigPath(root)+" by hand, then reload the Setup tab."; got != want {
			t.Errorf("suggestion of a comment refusal = %q, want %q", got, want)
		}
		if got := setupInstrFile(t, saveConfigPath(root)); got != teamFile {
			t.Errorf("the team file changed:\n%s", got)
		}
		if _, err := os.Stat(userPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the user file exists after a failed write (%v)", err)
		}
		if got := setupInstrRun(t, root, "pr"); !slices.Equal(got, []string{"old team", "new project"}) {
			t.Errorf("run uses %q, want the old team text and the new project text", got)
		}
	})

	t.Run("a failed form section does not stop the lists", func(t *testing.T) {
		root, _ := saveRepo(t, "", "", "")
		replaceSetupWrite(t, func(int, string, string, SetupWriteSectionsIn) (SetupWriteSectionsOut, error) {
			return SetupWriteSectionsOut{sectionErrs: map[string]string{"jira": "disk full"}}, nil
		})
		out, err := DashboardSetupSave(root, DashboardSetupSaveIn{
			Changes:      []DashboardSetupChange{saveSet("jira", "defaultProject", "A")},
			Instructions: []DashboardSetupInstructionChange{setupInstrSet(t, root, "team", "pr", setupInstrEntries("t"))},
		})
		if err != nil || out.OK || len(out.Failed) != 1 || len(out.Written) != 1 || out.Written[0].ID != "team/pr" {
			t.Errorf("out = %+v, err = %v; want jira failed and team/pr written", out, err)
		}
	})

	t.Run("an error with no write ends the save", func(t *testing.T) {
		root, _ := saveRepo(t, "", "", "")
		replaceSetupWrite(t, func(int, string, string, SetupWriteSectionsIn) (SetupWriteSectionsOut, error) {
			return SetupWriteSectionsOut{}, errors.New("boom")
		})
		replaceInstructionsWrite(t, func(string, string, map[string]any) (bool, error) {
			t.Error("the list write ran")
			return false, nil
		})
		_, err := DashboardSetupSave(root, DashboardSetupSaveIn{
			Changes:      []DashboardSetupChange{saveSet("jira", "defaultProject", "A")},
			Instructions: []DashboardSetupInstructionChange{setupInstrSet(t, root, "team", "pr", setupInstrEntries("t"))},
		})
		if err == nil || err.Error() != "boom" {
			t.Errorf("err = %v, want boom", err)
		}
	})
}

// The guardrail save and the instruction save give the same result for each
// state of their target file, config.toml.
func TestDashboardSetupInstructions_TargetFileParity(t *testing.T) {
	const base = "[jira]\ndefaultProject = \"A\"\n"
	sized := func(n int) string { return base + "#" + strings.Repeat("x", n-len(base)-2) + "\n" }
	write := func(content string) func(*testing.T, string) {
		return func(t *testing.T, path string) { dashSetupWrite(t, path, content) }
	}
	cases := []struct {
		name string
		seed func(t *testing.T, path string)
		want string // "" when the save works
	}{
		{"absent", func(*testing.T, string) {}, "*tools.DashboardSetupNotReady"},
		{"folder", func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "*mcpserver.InfraError"},
		{"link", func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "real.toml")
			dashSetupWrite(t, target, base)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				if runtime.GOOS == "windows" { // a link needs a user right there
					t.Skipf("no symlinks here: %v", err)
				}
				t.Fatal(err)
			}
		}, ""},
		{"bad TOML", write("[jira\n"), "*mcpserver.DataError"},
		{"over the size limit", write(sized(maxCheckedFileBytes + 1)), "*mcpserver.DataError"},
		{"warning in the state", write("[jira]\ndefaultProject = \"A\"\n\n[pr]\nlabels = 1\n"), ""},
		{"valid", write(base), ""},
	}
	saves := map[string]DashboardSetupSaveIn{
		"guardrails":   saveGrIn("plan-guardrails", saveGrAdd("dry", "error", "Keep code DRY.")),
		"instructions": setupInstrIn(DashboardSetupInstructionChange{File: "team", Key: "pr", Op: "set", Entries: setupInstrEntries("a")}),
	}
	for _, tc := range cases {
		for name, in := range saves {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				root, _ := dashSetupRoot(t)
				tc.seed(t, saveConfigPath(root))
				before := saveSnapshot(saveConfigPath(root))
				out, err := DashboardSetupSave(root, in)
				if tc.want == "" {
					if err != nil || !out.OK || len(out.Warnings) != 0 {
						t.Fatalf("out = %+v, err = %v; want ok with no warning", out, err)
					}
					if v, _ := saveValue(t, saveConfigPath(root), "jira.defaultProject"); v != "A" {
						t.Errorf("jira.defaultProject = %v, want A: the save did not use the content of the file", v)
					}
					return
				}
				if got := fmt.Sprintf("%T", err); got != tc.want {
					t.Fatalf("err = %s (%v), want %s", got, err, tc.want)
				}
				if after := saveSnapshot(saveConfigPath(root)); !reflect.DeepEqual(after, before) {
					t.Error("the file changed")
				}
			})
		}
	}

	t.Run("warning row has a warning", func(t *testing.T) {
		root, _ := saveRepo(t, "[pr]\nlabels = 1\n", "", "")
		if dashSetupState(t, root).ConfigError == "" {
			t.Error("configError is empty: the warning row tests nothing")
		}
	})

	// A file of exactly the limit is read by both saves. The size of the
	// result is a different check (TestDashboardSetupInstructions_ResultTooLarge).
	t.Run("at the size limit", func(t *testing.T) {
		root, userPath := saveRepo(t, sized(maxCheckedFileBytes), "", "")
		docs := setupDocCache{}
		if _, err := checkSetupGuardrails(root, userPath, saves["guardrails"], docs); err != nil {
			t.Errorf("guardrails: %v", err)
		}
		if _, err := checkSetupInstructions(root, saves["instructions"].Instructions, setupDocCache{}); err != nil {
			t.Errorf("instructions: %v", err)
		}
	})

	// The project and user files can be absent in a ready repo.
	t.Run("absent project and user file", func(t *testing.T) {
		root, userPath := saveRepo(t, "", "", "")
		saveOK(t, root, setupInstrIn(
			setupInstrSet(t, root, "project", "pr", setupInstrEntries("p")),
			setupInstrSet(t, root, "user", "pr", setupInstrEntries("u"))))
		for _, path := range []string{saveLocalPath(root), userPath} {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("not created: %v", err)
			}
		}
	})
}
