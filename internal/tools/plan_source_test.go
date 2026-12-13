package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/discovery"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

const (
	planSourceTestTopic = "# Preplan: a\n\n**Status:** ready for plan\n\n## Goal\n\ntext\n"
	planSourceTestPlan  = "# A Implementation Plan\n\n### Task 1: a\n\ntext\n"
	planSourceTestBOM   = "\xef\xbb\xbf"
)

// planSourceSymlink makes link point to target, and skips the test on a
// platform with no symlinks.
func planSourceSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not available (%v)", err)
	}
}

// planSourceAt returns a setup that writes content to rel under the active
// worktree and gives rel to the check.
func planSourceAt(rel, content string) func(t *testing.T, mainRoot, activeRoot string) string {
	return func(t *testing.T, _, activeRoot string) string {
		writeFile(t, filepath.Join(activeRoot, filepath.FromSlash(rel)), content)
		return rel
	}
}

// planSourceInMain returns a setup that writes content to rel under the main
// worktree and gives the absolute path to the check.
func planSourceInMain(rel, content string) func(t *testing.T, mainRoot, activeRoot string) string {
	return func(t *testing.T, mainRoot, _ string) string {
		path := filepath.Join(mainRoot, filepath.FromSlash(rel))
		writeFile(t, path, content)
		return path
	}
}

// planSourceSized returns plan text of exactly n bytes with a task heading.
func planSourceSized(n int) string {
	const head = "### Task 1: a\n"
	return head + strings.Repeat("x", n-len(head))
}

// Each case has a main worktree and a different active worktree. A case that
// proves the folder test T1 uses plan text, so the title test T3 cannot give
// the same answer.
func TestClassifyPlanSource(t *testing.T) {
	preplan := paths.DataDir + "/" + paths.PreplanSubdir

	cases := []struct {
		name    string
		setup   func(t *testing.T, mainRoot, activeRoot string) string
		want    planSourceKind
		wantErr string // verifyCause of ReadErr; "*" accepts each text
	}{
		// Topic files.
		{name: "topic file in the preplan folder", setup: planSourceInMain(preplan+"/a.md", planSourceTestTopic), want: planSourceTopicFile},
		{name: "topic file in a subfolder of the preplan folder", setup: planSourceInMain(preplan+"/old/x/a.md", planSourceTestTopic), want: planSourceTopicFile},
		{name: "topic file through the data folder link of a linked worktree", want: planSourceTopicFile,
			setup: func(t *testing.T, mainRoot, activeRoot string) string {
				writeFile(t, filepath.Join(preplanDir(mainRoot), "a.md"), planSourceTestPlan)
				planSourceSymlink(t, filepath.Join(mainRoot, paths.DataDir), filepath.Join(activeRoot, paths.DataDir))
				return preplan + "/a.md"
			}},
		{name: "link in another folder to a topic file", want: planSourceTopicFile,
			setup: func(t *testing.T, mainRoot, activeRoot string) string {
				target := filepath.Join(preplanDir(mainRoot), "a.md")
				writeFile(t, target, planSourceTestPlan)
				planSourceSymlink(t, target, filepath.Join(activeRoot, "docs", "plan.md"))
				return "docs/plan.md"
			}},
		{name: "preplan folder, changed line 1 and task headings", setup: planSourceInMain(preplan+"/a.md", planSourceTestPlan), want: planSourceTopicFile},
		{name: "absent file in the preplan folder", want: planSourceTopicFile,
			setup: func(t *testing.T, mainRoot, _ string) string {
				return filepath.Join(preplanDir(mainRoot), "absent.md")
			}},
		{name: "copy in another folder", setup: planSourceAt("docs/a.md", planSourceTestTopic), want: planSourceTopicFile},
		{name: "copy in another folder with added task headings", setup: planSourceAt("docs/a.md", planSourceTestTopic+"\n### Task 1: a\n"), want: planSourceTopicFile},
		{name: "copy with a BOM and CR LF line ends", setup: planSourceAt("a.md", planSourceTestBOM+strings.ReplaceAll(planSourceTestTopic, "\n", "\r\n")), want: planSourceTopicFile},
		{name: "one line with no line end", setup: planSourceAt("a.md", "# Preplan: a"), want: planSourceTopicFile},
		{name: "relative path resolves from the active worktree", want: planSourceTopicFile,
			setup: func(t *testing.T, mainRoot, activeRoot string) string {
				writeFile(t, filepath.Join(mainRoot, "a.md"), planSourceTestPlan)
				writeFile(t, filepath.Join(activeRoot, "a.md"), planSourceTestTopic)
				return "a.md"
			}},
		{name: "other letter case of the folder, topic title", setup: planSourceInMain(paths.DataDir+"/Preplan/a.md", planSourceTestTopic), want: planSourceTopicFile},

		// Plans.
		{name: "similar title", setup: planSourceAt("a.md", "# Preplan Stop Implementation Plan\n\n### Task 1: a\n"), want: planSourcePlan},
		{name: "topic title on line 3", setup: planSourceAt("a.md", "# A\n\n# Preplan: a\n\n### Task 1: a\n"), want: planSourcePlan},
		{name: "topic title in a code fence", setup: planSourceAt("a.md", "```\n# Preplan: a\n```\n\n### Task 1: a\n"), want: planSourcePlan},
		{name: "source line names a topic file", setup: planSourceAt("a.md", "# A Implementation Plan\n\n**Source:** "+preplan+"/a.md\n\n### Task 1: a\n"), want: planSourcePlan},
		{name: "folder next to the preplan folder", setup: planSourceInMain(paths.DataDir+"/preplan-old/a.md", planSourceTestPlan), want: planSourcePlan},
		{name: "other letter case of the folder, changed line 1 and task headings", setup: planSourceInMain(paths.DataDir+"/Preplan/a.md", planSourceTestPlan), want: planSourcePlan},
		{name: "one task heading", setup: planSourceAt("a.md", "### Task 1: a\n"), want: planSourcePlan},
		{name: "CR LF line ends", setup: planSourceAt("a.md", strings.ReplaceAll(planSourceTestPlan, "\n", "\r\n")), want: planSourcePlan},
		{name: "heading as the last line with no line end", setup: planSourceAt("a.md", "# A\n\n### Task 1: a"), want: planSourcePlan},
		{name: "exactly the size limit", setup: planSourceAt("a.md", planSourceSized(maxPlanFileBytes)), want: planSourcePlan},

		// Files that are not plans.
		{name: "lower case topic title, no task heading", setup: planSourceAt("a.md", "# preplan: a\n"), want: planSourceNotAPlan},
		{name: "notes", setup: planSourceAt("a.md", "# Notes\n\ntext\n"), want: planSourceNotAPlan},
		{name: "spec", setup: planSourceAt("a.md", "## ADDED Requirements\n\n### Requirement: a\n\n#### Scenario: b\n"), want: planSourceNotAPlan},
		{name: "backlog list", setup: planSourceAt("a.md", "# Backlog\n\n- [ ] Task 1: a\n- [ ] Task 2: b\n"), want: planSourceNotAPlan},
		{name: "task heading only in a code fence", setup: planSourceAt("a.md", "# A\n\n```\n### Task 1: a\n```\n"), want: planSourceNotAPlan},
		{name: "empty file", setup: planSourceAt("a.md", ""), want: planSourceNotAPlan},

		// Files that cannot be read.
		{name: "absent file", want: planSourceUnreadable, wantErr: "*",
			setup: func(*testing.T, string, string) string { return "absent.md" }},
		{name: "folder", want: planSourceUnreadable, wantErr: "not a regular file",
			setup: func(t *testing.T, _, activeRoot string) string {
				writeFile(t, filepath.Join(activeRoot, "docs", "a.md"), planSourceTestPlan)
				return "docs"
			}},
		{name: "the preplan folder itself", want: planSourceUnreadable, wantErr: "not a regular file",
			setup: func(t *testing.T, mainRoot, _ string) string {
				writeFile(t, filepath.Join(preplanDir(mainRoot), "a.md"), planSourceTestTopic)
				return preplanDir(mainRoot)
			}},
		{name: "pipe", want: planSourceUnreadable, wantErr: "not a regular file",
			setup: func(t *testing.T, _, activeRoot string) string {
				if err := syscall.Mkfifo(filepath.Join(activeRoot, "pipe"), 0o644); err != nil {
					t.Skipf("mkfifo not available (%v)", err)
				}
				return "pipe"
			}},
		{name: "no read permission", want: planSourceUnreadable, wantErr: "permission denied",
			setup: func(t *testing.T, _, activeRoot string) string {
				if os.Geteuid() == 0 {
					t.Skip("root ignores file permissions")
				}
				path := filepath.Join(activeRoot, "a.md")
				writeFile(t, path, planSourceTestPlan)
				if err := os.Chmod(path, 0o000); err != nil {
					t.Fatal(err)
				}
				return "a.md"
			}},
		{name: "one byte over the size limit", setup: planSourceAt("a.md", planSourceSized(maxPlanFileBytes+1)), want: planSourceUnreadable,
			wantErr: fmt.Sprintf("file is %d bytes, over the 8 MiB limit (8388608 bytes)", maxPlanFileBytes+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mainRoot, activeRoot := t.TempDir(), t.TempDir()
			file := tc.setup(t, mainRoot, activeRoot)
			got := classifyPlanSource(mainRoot, activeRoot, file)

			if got.Kind != tc.want {
				t.Fatalf("Kind = %d, want %d (ReadErr %v)", got.Kind, tc.want, got.ReadErr)
			}
			if want := resolvePath(activeRoot, file); got.Path != want {
				t.Errorf("Path = %q, want %q", got.Path, want)
			}
			if tc.want != planSourceUnreadable {
				if got.ReadErr != nil {
					t.Errorf("ReadErr = %v, want nil", got.ReadErr)
				}
			} else {
				if got.ReadErr == nil {
					t.Fatal("ReadErr = nil, want an error")
				}
				if cause := verifyCause(got.ReadErr); tc.wantErr != "*" && cause != tc.wantErr {
					t.Errorf("cause = %q, want %q", cause, tc.wantErr)
				}
			}

			// Content is the file text, except after T1 and T2.
			wantContent := ""
			if tc.want != planSourceUnreadable && !insidePreplanDir(mainRoot, got.Path) {
				data, err := os.ReadFile(got.Path)
				if err != nil {
					t.Fatal(err)
				}
				wantContent = string(data)
			}
			if got.Content != wantContent {
				t.Errorf("Content has %d bytes, want %d", len(got.Content), len(wantContent))
			}
		})
	}
}

func TestPlanSourceFindingAndRefusal(t *testing.T) {
	const (
		path    = "/repo/a.md"
		runPlan = `Run /sdlc:plan "/repo/a.md" first. Then give the plan file that plan writes to /sdlc:ship --plan or /sdlc:execute.`
	)
	cases := []struct {
		name        string
		src         planSource
		want        *discovery.Finding
		wantRefusal bool
	}{
		{name: "plan", src: planSource{Path: path, Kind: planSourcePlan}},
		{name: "topic file", src: planSource{Path: path, Kind: planSourceTopicFile}, wantRefusal: true,
			want: &discovery.Finding{ID: "PS1", Severity: "error", Path: path, Fix: runPlan,
				Message: "/repo/a.md is a preplan topic file, not a plan. It does not lock all technical decisions."}},
		{name: "unreadable", src: planSource{Path: path, Kind: planSourceUnreadable, ReadErr: &os.PathError{Op: "open", Path: path, Err: syscall.EACCES}},
			want: &discovery.Finding{ID: "PS2", Severity: "warning", Path: path, Fix: "Check the path of the plan file.",
				Message: "Cannot read /repo/a.md: permission denied. The plan check did not run on its content."}},
		{name: "not a plan", src: planSource{Path: path, Kind: planSourceNotAPlan}, wantRefusal: true,
			want: &discovery.Finding{ID: "PS3", Severity: "error", Path: path, Fix: runPlan + " Do not add task headings by hand.",
				Message: `/repo/a.md is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.src.finding()
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("finding() = %+v, want %+v", got, tc.want)
			}
			refusal := tc.src.refusal()
			if (refusal != nil) != tc.wantRefusal {
				t.Fatalf("refusal() = %v, want a refusal: %v", refusal, tc.wantRefusal)
			}
			if refusal != nil && (refusal.Msg != tc.want.Message || refusal.Suggestion != tc.want.Fix) {
				t.Errorf("refusal() = %+v, want Msg and Suggestion of %+v", refusal, tc.want)
			}
		})
	}
}

func TestPlanSourceTextLimit(t *testing.T) {
	atLimit := strings.Repeat("a", planSourceTextCap)
	if got := planSourceText(atLimit); got != atLimit {
		t.Errorf("text at the limit changed: %q", got)
	}
}

func TestPlanSourceTextOverLimit(t *testing.T) {
	got := planSourceText(strings.Repeat("a", planSourceTextCap+1))
	if want := strings.Repeat("a", planSourceTextCap) + "…"; got != want {
		t.Errorf("planSourceText = %q, want %q", got, want)
	}
}

// The cut counts runes, so a multi-byte rune at the cut stays whole.
func TestPlanSourceTextMultiByteAtCut(t *testing.T) {
	keep := strings.Repeat("a", planSourceTextCap-1) + "ż"
	if got := planSourceText(keep); got != keep {
		t.Errorf("text at the limit changed: %q", got)
	}
	if got, want := planSourceText(keep+"ż"), keep+"…"; got != want {
		t.Errorf("planSourceText = %q, want %q", got, want)
	}
}

// The cut falls 5 runes into the token or its mask. With the cut first, the
// bearer case would hold the whole mask, and the JWT case would show the start
// of the token, because a cut JWT matches no redactor.
func TestPlanSourceTextMasksBeforeCut(t *testing.T) {
	cases := []struct{ name, lead, token, shown string }{
		{name: "bearer token", lead: "/Bearer ", token: "abcdefghijklmnopqrstuvwxyz", shown: "[REDA"},
		{name: "JWT", lead: "/", token: "eyJ" + strings.Repeat("b", 20) + ".cccc.dddd", shown: "[jwt:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pad := "/" + strings.Repeat("a", planSourceTextCap-1-len(tc.lead)-len(tc.shown)) + tc.lead
			path := pad + tc.token + "/a.md"
			src := planSource{Path: path, Kind: planSourceTopicFile}
			f := src.finding()

			if want := pad + tc.shown + "… is a preplan topic file"; !strings.HasPrefix(f.Message, want) {
				t.Errorf("Message = %q, want prefix %q", f.Message, want)
			}
			if strings.Contains(f.Message, tc.token[:5]) {
				t.Errorf("Message holds a part of the token: %q", f.Message)
			}
			if f.Path != path {
				t.Errorf("Path = %q, want the full path", f.Path)
			}
			if !strings.Contains(f.Fix, `"`+path+`"`) {
				t.Errorf("Fix = %q, want the full path", f.Fix)
			}
			if r := src.refusal(); r.Msg != f.Message || r.Suggestion != f.Fix {
				t.Errorf("refusal() = %+v, want the texts of the finding", r)
			}
		})
	}
}

// The cause of PS2 has its own mask and cut, apart from the path.
func TestPlanSourceTextCauseMaskedAndCut(t *testing.T) {
	cause := "Bearer abcdefghijklmnop " + strings.Repeat("a", planSourceTextCap)
	f := planSource{Path: "/a.md", Kind: planSourceUnreadable, ReadErr: errors.New(cause)}.finding()

	masked := "Bearer [REDACTED] "
	want := "Cannot read /a.md: " + masked + strings.Repeat("a", planSourceTextCap-len(masked)) + "…. The plan check did not run on its content."
	if f.Message != want {
		t.Errorf("Message = %q, want %q", f.Message, want)
	}
}

// planSourcePathOfLen returns a path under root of exactly n bytes. No file
// exists at the path.
func planSourcePathOfLen(t *testing.T, root string, n int) string {
	t.Helper()
	p := root
	for len(p) < n {
		part := n - len(p) - 1 // one byte for the separator
		if part > 100 {
			part = 100
		}
		if part < 1 {
			t.Fatalf("cannot build a path of %d bytes under %q", n, root)
		}
		p += string(filepath.Separator) + strings.Repeat("d", part)
	}
	if len(p) != n {
		t.Fatalf("path has %d bytes, want %d", len(p), n)
	}
	return p
}

// planSourceDomainError fails the test unless err is a DomainError, and returns it.
func planSourceDomainError(t *testing.T, err error) *mcpserver.DomainError {
	t.Helper()
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v (%T), want DomainError", err, err)
	}
	if de.Suggestion == "" {
		t.Error("DomainError must carry a Suggestion")
	}
	return de
}

func TestPlanSource_Findings(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "plan.md"), planSourceTestPlan)
	writeFile(t, filepath.Join(root, "notes.md"), "# Notes\n\nno task heading\n")
	writeFile(t, filepath.Join(root, paths.DataDir, paths.PreplanSubdir, "topic.md"), planSourceTestPlan)

	rows := []struct {
		name string
		file string
		id   string // empty for no finding
		sev  string
	}{
		{"plan", filepath.Join(root, "plan.md"), "", ""},
		{"topic file", filepath.Join(root, paths.DataDir, paths.PreplanSubdir, "topic.md"), "PS1", "error"},
		{"no task heading", filepath.Join(root, "notes.md"), "PS3", "error"},
		{"absent", filepath.Join(root, "absent.md"), "PS2", "warning"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			out, err := validate(root, ValidateIn{Action: "plan_source", File: row.file})
			if err != nil {
				t.Fatal(err)
			}
			if out.Findings == nil {
				t.Fatal("Findings is nil, want a non-nil slice")
			}
			if row.id == "" {
				if len(out.Findings) != 0 {
					t.Fatalf("Findings = %v, want none", out.Findings)
				}
				return
			}
			if len(out.Findings) != 1 {
				t.Fatalf("Findings = %v, want exactly one", out.Findings)
			}
			if f := out.Findings[0]; f.ID != row.id || f.Severity != row.sev || f.Path != row.file {
				t.Errorf("finding = %+v, want id %s severity %s path %s", f, row.id, row.sev, row.file)
			}
		})
	}
}

func TestPlanSource_InputErrors(t *testing.T) {
	root := t.TempDir()

	t.Run("file empty", func(t *testing.T) {
		_, err := validate(root, ValidateIn{Action: "plan_source"})
		if de := planSourceDomainError(t, err); de.Msg != "plan_source: file is required" {
			t.Errorf("Msg = %q", de.Msg)
		}
	})

	t.Run("path at the limit is a finding", func(t *testing.T) {
		out, err := validate(root, ValidateIn{Action: "plan_source", File: planSourcePathOfLen(t, root, planSourceMaxPathBytes)})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Findings) != 1 || out.Findings[0].ID != "PS2" {
			t.Errorf("Findings = %v, want one PS2", out.Findings)
		}
	})

	t.Run("path over the limit", func(t *testing.T) {
		_, err := validate(root, ValidateIn{Action: "plan_source", File: planSourcePathOfLen(t, root, planSourceMaxPathBytes+1)})
		want := fmt.Sprintf("plan_source: the absolute path of file is %d bytes, over the %d byte limit", planSourceMaxPathBytes+1, planSourceMaxPathBytes)
		if de := planSourceDomainError(t, err); de.Msg != want {
			t.Errorf("Msg = %q, want %q", de.Msg, want)
		}
	})

	t.Run("relative path counts after it is absolute", func(t *testing.T) {
		rel := strings.Repeat("r", planSourceMaxPathBytes+1-len(root)-1)
		in, err := anchorPlanSourceFile(ValidateIn{Action: "plan_source", File: rel}, func() (string, error) { return root, nil })
		if err != nil {
			t.Fatal(err)
		}
		if len(in.File) != planSourceMaxPathBytes+1 {
			t.Fatalf("anchored file has %d bytes, want %d", len(in.File), planSourceMaxPathBytes+1)
		}
		_, err = validate(root, in)
		planSourceDomainError(t, err)
	})
}

func TestAnchorPlanSourceFile(t *testing.T) {
	active := func() (string, error) { return "/active", nil }
	fail := func() (string, error) { return "", errors.New("boom") }

	pass := []struct {
		name string
		in   ValidateIn
	}{
		{"other action, relative", ValidateIn{Action: "plan_gates", File: "a.md"}},
		{"empty file", ValidateIn{Action: "plan_source"}},
		{"absolute file", ValidateIn{Action: "plan_source", File: "/abs/a.md"}},
	}
	for _, row := range pass {
		t.Run(row.name, func(t *testing.T) {
			// A failed active root must not matter: the input passes unchanged.
			got, err := anchorPlanSourceFile(row.in, fail)
			if err != nil || got.File != row.in.File {
				t.Errorf("got %+v, %v; want %+v unchanged", got, err, row.in)
			}
		})
	}

	t.Run("relative file", func(t *testing.T) {
		got, err := anchorPlanSourceFile(ValidateIn{Action: "plan_source", File: "sub/a.md"}, active)
		if err != nil || got.File != filepath.Join("/active", "sub", "a.md") {
			t.Errorf("got %q, %v", got.File, err)
		}
	})

	t.Run("active root fails", func(t *testing.T) {
		cause := "Bearer abcdefghijklmnop " + strings.Repeat("a", planSourceTextCap)
		failCause := func() (string, error) { return "", errors.New(cause) }
		_, err := anchorPlanSourceFile(ValidateIn{Action: "plan_source", File: "a.md"}, failCause)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %v (%T), want InfraError", err, err)
		}
		masked := "Bearer [REDACTED] "
		want := "resolve active worktree for plan_source: " + masked + strings.Repeat("a", planSourceTextCap-len(masked)) + "…"
		if ie.Msg != want {
			t.Errorf("Msg = %q, want %q", ie.Msg, want)
		}
		if ie.Suggestion == "" {
			t.Error("InfraError must carry a Suggestion")
		}
	})
}

func TestPlanSource_InputStateParity(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real.md"), gatePlan(gateTask{Num: 1}))
	if err := os.Symlink(filepath.Join(root, "real.md"), filepath.Join(root, "link.md")); err != nil {
		t.Skipf("symlink not available (%v)", err)
	}
	if err := os.Mkdir(filepath.Join(root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "notes.md"), "# Notes\n\nno task heading\n")
	writeFile(t, filepath.Join(root, "big.md"), planSourceSized(maxPlanFileBytes+1))

	// Rows where both actions return the same DomainError text.
	t.Run("file empty", func(t *testing.T) {
		for _, action := range []string{"plan_gates", "plan_source"} {
			_, err := validate(root, ValidateIn{Action: action})
			if de := planSourceDomainError(t, err); de.Msg != action+": file is required" {
				t.Errorf("%s: Msg = %q", action, de.Msg)
			}
		}
	})

	// Rows where plan_gates refuses and plan_source returns a finding.
	findingRows := []struct {
		name string
		file string
		id   string
	}{
		{"path absent", "absent.md", "PS2"},
		{"path is a folder", "folder", "PS2"},
		{"over 8 MiB", "big.md", "PS2"},
		{"no task heading", "notes.md", "PS3"},
	}
	for _, row := range findingRows {
		t.Run(row.name, func(t *testing.T) {
			file := filepath.Join(root, row.file)
			_, err := validate(root, ValidateIn{Action: "plan_gates", File: file})
			planSourceDomainError(t, err)
			out, err := validate(root, ValidateIn{Action: "plan_source", File: file})
			if err != nil {
				t.Fatalf("plan_source returned an error: %v", err)
			}
			if len(out.Findings) != 1 || out.Findings[0].ID != row.id {
				t.Errorf("Findings = %v, want one %s", out.Findings, row.id)
			}
		})
	}

	// Rows where both accept the file.
	for _, name := range []string{"real.md", "link.md"} {
		t.Run("accepted "+name, func(t *testing.T) {
			file := filepath.Join(root, name)
			if _, err := validate(root, ValidateIn{Action: "plan_gates", File: file}); err != nil {
				t.Fatalf("plan_gates: %v", err)
			}
			out, err := validate(root, ValidateIn{Action: "plan_source", File: file})
			if err != nil || len(out.Findings) != 0 {
				t.Errorf("plan_source = %v, %v; want no finding", out.Findings, err)
			}
		})
	}
}

func TestPlanSource_OtherFields(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "notes.md"), "# Notes\n\nno task heading\n")
	file := filepath.Join(root, "notes.md")

	base, err := validate(root, ValidateIn{Action: "plan_source", File: file})
	if err != nil || len(base.Findings) != 1 {
		t.Fatalf("base = %v, %v", base.Findings, err)
	}

	t.Run("handoff", func(t *testing.T) {
		_, err := validate(root, ValidateIn{Action: "plan_source", File: file, Handoff: true})
		planSourceDomainError(t, err)
	})

	ignored := []struct {
		name string
		in   ValidateIn
	}{
		{"final", ValidateIn{Final: true}},
		{"template", ValidateIn{Template: "t.md"}},
		{"strict", ValidateIn{Strict: true}},
		{"section", ValidateIn{Section: "s"}},
		{"activeWorktree", ValidateIn{ActiveWorktree: true}},
		{"candidatesJson", ValidateIn{CandidatesJSON: "[]"}},
		{"scopeIds", ValidateIn{ScopeIDs: []string{"a"}}},
		{"body", ValidateIn{Body: "b"}},
	}
	for _, row := range ignored {
		t.Run(row.name, func(t *testing.T) {
			in := row.in
			in.Action, in.File = "plan_source", file
			got, err := validate(root, in)
			if err != nil || len(got.Findings) != 1 || got.Findings[0] != base.Findings[0] {
				t.Errorf("got %v, %v; want %v", got.Findings, err, base.Findings)
			}
		})
	}
}

func TestPlanSource_ActionWiring(t *testing.T) {
	typ := reflect.TypeOf(ValidateIn{})
	f, _ := typ.FieldByName("Action")
	if !strings.Contains(f.Tag.Get("jsonschema"), "enum=plan_source") || !strings.Contains(f.Tag.Get("jsonschema_description"), "plan_source") {
		t.Errorf("Action tag does not name plan_source: %q", f.Tag)
	}
	f, _ = typ.FieldByName("File")
	if !strings.Contains(f.Tag.Get("jsonschema_description"), "plan_gates and plan_source actions") {
		t.Errorf("File description does not name plan_source: %q", f.Tag.Get("jsonschema_description"))
	}
	_, err := validate(t.TempDir(), ValidateIn{Action: "nope"})
	var de *mcpserver.DomainError
	if !errors.As(err, &de) || !strings.Contains(de.Suggestion, "plan_gates, plan_source") {
		t.Errorf("unknown action error must list plan_source: %v", err)
	}
}

// TestActiveRootOrInfraErr_MasksAndCutsCause covers the generic worktree error
// that every fail-loud action shares: the cause is masked first, then cut.
func TestActiveRootOrInfraErr_MasksAndCutsCause(t *testing.T) {
	cause := "Bearer abcdefghijklmnop " + strings.Repeat("a", planSourceTextCap)
	failCause := func() (string, error) { return "", errors.New(cause) }
	_, err := activeRootOrInfraErr(failCause, "plan_gates", "run inside the worktree")
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %v (%T), want InfraError", err, err)
	}
	masked := "Bearer [REDACTED] "
	wantMsg := "resolve active worktree for plan_gates: " + masked + strings.Repeat("a", planSourceTextCap-len(masked)) + "…"
	if ie.Msg != wantMsg {
		t.Errorf("Msg = %q, want %q", ie.Msg, wantMsg)
	}
	if ie.Suggestion != "run inside the worktree" {
		t.Errorf("Suggestion = %q, want the caller suggestion", ie.Suggestion)
	}
	if ie.Cause == nil || ie.Cause.Error() != cause {
		t.Errorf("Cause = %v, want the unmasked original", ie.Cause)
	}
}
