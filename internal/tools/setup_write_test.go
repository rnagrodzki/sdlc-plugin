// Package tools: tests for setup_write_sections's scaffold_ci auto-trigger
// (Task 10 addition).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	version "github.com/rnagrodzki/sdlc-plugin"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
)

// callRegisteredSetupWriteSections runs the registered setup_write_sections
// tool over an in-memory MCP session from a fresh non-git directory, so the
// handler falls back to that directory as the project root. It returns the
// result and that directory.
func callRegisteredSetupWriteSections(t *testing.T, sectionsJSON string) (*mcp.CallToolResult, string, string) {
	t.Helper()
	dir := t.TempDir()
	res, text := callRegisteredSetupWriteSectionsIn(t, dir, sectionsJSON)
	return res, text, dir
}

// callRegisteredSetupWriteSectionsIn is callRegisteredSetupWriteSections run
// from a caller-made (and possibly pre-seeded) non-git directory.
func callRegisteredSetupWriteSectionsIn(t *testing.T, dir, sectionsJSON string) (*mcp.CallToolResult, string) {
	t.Helper()
	return callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{"sectionsJson": sectionsJSON})
}

// callRegisteredSetupWriteSectionsInArgs is callRegisteredSetupWriteSectionsIn
// generalized over the full call arguments, so a test can also pass "target"
// (or any other future field) alongside "sectionsJson".
func callRegisteredSetupWriteSectionsInArgs(t *testing.T, dir string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)

	s := mcpserver.New("test", "0.0.0-test")
	RegisterSetupWriteTools(s)
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	res, err := c.CallTool(ctx, &mcp.CallToolParams{
		Name:      "setup_write_sections",
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatal("CallTool: no content")
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] is %T, want *mcp.TextContent", res.Content[0])
	}
	return res, text.Text
}

// TestSetupWriteSections_FallbackWarns verifies that a layout the splicer
// cannot edit in place (the section inside an inline table) in a file with
// no comment line is still written correctly by a full rewrite, and that the
// tool warns about it.
func TestSetupWriteSections_FallbackWarns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".sdlc-v2", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("plan = { tasks = { note = \"old\" } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.tasks":{"note":"new"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "Section plan.tasks: could not edit .sdlc-v2/config.toml in place; the file had no comments, so it was rewritten and template tips were added") {
		t.Errorf("missing full-rewrite warning:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "note = 'new'") {
		t.Errorf("plan.tasks.note not written:\n%s", got)
	}
}

// TestSetupWriteSections_FallbackKeepsIntegers verifies that the full-rewrite
// fallback writes whole numbers in the other sections as integers, not as
// floats such as "60.0".
func TestSetupWriteSections_FallbackKeepsIntegers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".sdlc-v2", "local.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "workspace = { tasks = { note = \"old\" } }\n\n[ship]\nexecuteWaveInterval = 60\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"workspace.tasks":{"note":"new"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "Section workspace.tasks: could not edit .sdlc-v2/local.toml in place; the file had no comments, so it was rewritten and template tips were added") {
		t.Errorf("missing full-rewrite warning:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "executeWaveInterval = 60\n") || strings.Contains(string(got), "60.0") {
		t.Errorf("fallback rewrite turned the [ship] integer into a float:\n%s", got)
	}
}

// TestSetupWriteSections_KeepsTemplateComments verifies that writing one
// section into the commented config.toml/local.toml templates replaces only
// that section's text: every comment and every other section stays
// byte-for-byte, and the file decodes to the written values.
func TestSetupWriteSections_KeepsTemplateComments(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		template string
		json     string
		oldBlock string // exact template text of the replaced section
		newBlock string // exact spliced text
	}{
		{
			name:     "config.toml commit",
			file:     "config.toml",
			template: configTemplate,
			json:     `{"commit":{"allowedTypes":["feat","fix"],"allowedScopes":["api"]}}`,
			oldBlock: "[commit]\n" +
				"# Allowed commit types (conventional-commit prefix before the colon).\n" +
				"allowedTypes = [\"feat\", \"fix\", \"chore\", \"docs\", \"refactor\", \"test\", \"ci\", \"perf\"]\n" +
				"# Allowed scopes (empty = any scope accepted).\n" +
				"allowedScopes = []\n",
			newBlock: "[commit]\n" +
				"# Allowed commit types (conventional-commit prefix before the colon).\n" +
				"allowedTypes = ['feat', 'fix']\n" +
				"# Allowed scopes (empty = any scope accepted).\n" +
				"allowedScopes = ['api']\n",
		},
		{
			name:     "config.toml dotted plan.guardrails.<id>",
			file:     "config.toml",
			template: configTemplate,
			json:     `{"plan.guardrails.no-ci-bypass":{"severity":"warning","description":"d"}}`,
			oldBlock: "[plan.guardrails.no-ci-bypass]\n" +
				"severity = \"error\"\n" +
				"description = \"Plans must not include steps that skip or disable CI checks.\"\n",
			newBlock: "[plan.guardrails.no-ci-bypass]\nseverity = 'warning'\ndescription = 'd'\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.template, tc.oldBlock) {
				t.Fatalf("template no longer contains the expected block:\n%s", tc.oldBlock)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, ".sdlc-v2", tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.template), 0o644); err != nil {
				t.Fatal(err)
			}

			res, text := callRegisteredSetupWriteSectionsIn(t, dir, tc.json)
			if res.IsError {
				t.Fatalf("expected success, got tool error:\n%s", text)
			}
			if strings.Contains(text, "could not edit") {
				t.Errorf("tool fell back to a full rewrite:\n%s", text)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(tc.template, tc.oldBlock, tc.newBlock, 1)
			if string(got) != want {
				t.Errorf("file is not the template with only the section replaced.\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
		})
	}
}

// TestSetupWriteSections_UnknownTopLevelKeyRejected verifies that a section
// key whose first segment is neither a project nor a local section (e.g. a
// typo) is rejected with a DomainError naming the key and the allowed keys,
// and that nothing is written — not even the valid keys in the same call.
func TestSetupWriteSections_UnknownTopLevelKeyRejected(t *testing.T) {
	cases := map[string]struct {
		sectionsJSON string
		unknown      string
	}{
		"typo of a local key":        {`{"shp":{"draft":true}}`, "shp"},
		"dotted unknown key":         {`{"foo.bar":{"x":1}}`, "foo.bar"},
		"unknown next to valid keys": {`{"commit":{"style":"conventional"},"ship":{"draft":true},"reviw":{"x":1}}`, "reviw"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res, text, dir := callRegisteredSetupWriteSections(t, tc.sectionsJSON)
			if !res.IsError {
				t.Fatalf("expected a tool error, got success:\n%s", text)
			}
			for _, want := range []string{"setup_write_sections: unknown section keys", tc.unknown, "ship", "automation", "commit"} {
				if !strings.Contains(text, want) {
					t.Errorf("error text missing %q:\n%s", want, text)
				}
			}
			for _, f := range []string{"config.toml", "local.toml"} {
				if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", f)); !os.IsNotExist(err) {
					t.Errorf(".sdlc-v2/%s was written (stat err: %v); want no write", f, err)
				}
			}
		})
	}
}

// TestSetupWriteSections_KnownLocalKeyWritten verifies that a known local
// section key still routes to .sdlc-v2/local.toml.
func TestSetupWriteSections_KnownLocalKeyWritten(t *testing.T) {
	res, text, dir := callRegisteredSetupWriteSections(t, `{"planStyle":{"style":"compact"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".sdlc-v2", "local.toml"))
	if err != nil {
		t.Fatalf("read local.toml: %v", err)
	}
	if !strings.Contains(string(data), "planStyle") {
		t.Errorf("local.toml has no planStyle table:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("config.toml was written for a local key (stat err: %v)", err)
	}
}

// TestSetupWriteSections_ResearchKeyWritten verifies that the research
// section routes to .sdlc-v2/local.toml and writes no config.toml.
func TestSetupWriteSections_ResearchKeyWritten(t *testing.T) {
	res, text, dir := callRegisteredSetupWriteSections(t, `{"research":{"maxParallelWorkers":4}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".sdlc-v2", "local.toml"))
	if err != nil {
		t.Fatalf("read local.toml: %v", err)
	}
	if !strings.Contains(string(data), "[research]") {
		t.Errorf("local.toml has no [research] table:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("config.toml was written for a local key (stat err: %v)", err)
	}
}

// TestSetupWriteSections_VersionTriggersScaffold verifies that writing a
// "version" section auto-triggers scaffold_ci and reports the resulting
// file actions on the output.
func TestSetupWriteSections_VersionTriggersScaffold(t *testing.T) {
	root := t.TempDir()

	out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
		SectionsJSON: `{"version":{"tag.enabled":true,"tag.prefix":"v"}}`,
	})
	if err != nil {
		t.Fatalf("setupWriteSections: %v", err)
	}
	if !out.OK {
		t.Fatalf("expected OK=true, got errors: %v", out.Errors)
	}
	if len(out.Written) != 1 || out.Written[0] != "version" {
		t.Fatalf("expected written=[version], got %v", out.Written)
	}

	if len(out.Scaffold) != 8 {
		t.Fatalf("expected 8 scaffold file reports, got %d", len(out.Scaffold))
	}
	for _, f := range out.Scaffold {
		if f.Action != "created" {
			t.Errorf("file %s: expected action 'created', got %q", f.Path, f.Action)
		}
	}

	destPath := filepath.Join(root, ".github", "workflows", "release-on-main.yml")
	if !scaffoldFileExists(destPath) {
		t.Errorf("release-on-main.yml not written to disk at %s", destPath)
	}
}

// TestSetupWriteSections_NonVersionSkipsScaffold verifies that writing a
// section batch without "version" does not trigger scaffold_ci.
func TestSetupWriteSections_NonVersionSkipsScaffold(t *testing.T) {
	root := t.TempDir()

	out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
		SectionsJSON: `{"commit":{"style":"conventional"}}`,
	})
	if err != nil {
		t.Fatalf("setupWriteSections: %v", err)
	}
	if !out.OK {
		t.Fatalf("expected OK=true, got errors: %v", out.Errors)
	}
	if out.Scaffold != nil {
		t.Errorf("expected no scaffold reports, got %v", out.Scaffold)
	}

	destPath := filepath.Join(root, ".github", "workflows", "release-on-main.yml")
	if scaffoldFileExists(destPath) {
		t.Errorf("release-on-main.yml unexpectedly written to disk at %s", destPath)
	}
}

// TestSetupWriteSections_VersionScaffoldIdempotent verifies a second call
// with "version" re-triggers scaffold_ci non-destructively (all skipped,
// no error, config write still succeeds).
func TestSetupWriteSections_VersionScaffoldIdempotent(t *testing.T) {
	root := t.TempDir()

	if _, err := setupWriteSections(root, root, SetupWriteSectionsIn{
		SectionsJSON: `{"version":{"tag.enabled":true,"tag.prefix":"v"}}`,
	}); err != nil {
		t.Fatalf("setupWriteSections (first): %v", err)
	}

	out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
		SectionsJSON: `{"version":{"tag.enabled":true,"tag.prefix":"v"}}`,
	})
	if err != nil {
		t.Fatalf("setupWriteSections (second): %v", err)
	}
	if !out.OK {
		t.Fatalf("expected OK=true, got errors: %v", out.Errors)
	}
	for _, f := range out.Scaffold {
		if f.Action != "skipped" {
			t.Errorf("file %s: expected action 'skipped' on second run, got %q", f.Path, f.Action)
		}
	}
}

// TestSetupWriteSections_LinkedWorktree_SplitsRoots verifies the
// contentRoot/stateRoot split (Task 9, R5): run from a linked worktree,
// config.toml and the scaffolded CI files (triggered by the "version"
// write) land under the linked worktree, while local.toml (a local
// section, "planStyle") lands under the main worktree — and the reported
// root matches the linked worktree.
func TestSetupWriteSections_LinkedWorktree_SplitsRoots(t *testing.T) {
	mainDir, linkedDir := scaffoldWorktreeFixture(t)

	resolvedLinked, err := filepath.EvalSymlinks(linkedDir)
	if err != nil {
		t.Fatal(err)
	}

	res, text := callRegisteredSetupWriteSectionsIn(t, linkedDir,
		`{"version":{"tag.enabled":true,"tag.prefix":"v"},"planStyle":{"style":"compact"}}`)
	if res.IsError {
		t.Fatalf("setup_write_sections from a linked worktree returned an error:\n%s", text)
	}
	if !strings.Contains(text, "- root: "+resolvedLinked) {
		t.Errorf("output must report root=%s:\n%s", resolvedLinked, text)
	}

	if !scaffoldFileExists(filepath.Join(linkedDir, ".sdlc-v2", "config.toml")) {
		t.Error("config.toml not written under the linked worktree")
	}
	if scaffoldFileExists(filepath.Join(mainDir, ".sdlc-v2", "config.toml")) {
		t.Error("config.toml must not be written under the main worktree")
	}

	if !scaffoldFileExists(filepath.Join(linkedDir, ".github", "workflows", "release-on-main.yml")) {
		t.Error("release-on-main.yml not scaffolded under the linked worktree")
	}
	if scaffoldFileExists(filepath.Join(mainDir, ".github", "workflows", "release-on-main.yml")) {
		t.Error("release-on-main.yml must not be scaffolded under the main worktree")
	}

	if !scaffoldFileExists(filepath.Join(mainDir, ".sdlc-v2", "local.toml")) {
		t.Error("local.toml not written under the main worktree")
	}
	if scaffoldFileExists(filepath.Join(linkedDir, ".sdlc-v2", "local.toml")) {
		t.Error("local.toml must not be written under the linked worktree")
	}
}

// writeSDLCFile writes content to .sdlc-v2/<name> under dir and returns the
// file path.
func writeSDLCFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, ".sdlc-v2", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSetupWriteSections_WholeNumbersWrittenAsIntegers verifies that whole
// JSON numbers are written as TOML integers ("60", not "60.0") at every
// depth, while a number with a fraction stays a float.
func TestSetupWriteSections_WholeNumbersWrittenAsIntegers(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml", "# local settings\n[review]\nscope = \"all\"\n")

	// testList is not a real review key; local.toml sections are not
	// key-checked, and it exercises numbers inside an array.
	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"automation":{"reviewFixIterations":3,"drift":{"maxErrorRate":0.5,"minErrorFloor":2}},`+
			`"review":{"scope":"all","testList":[1,2.5]}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if strings.Contains(text, "could not edit") {
		t.Fatalf("tool fell back to a full rewrite:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"reviewFixIterations = 3\n",
		"minErrorFloor = 2\n",
		"maxErrorRate = 0.5\n",
		"testList = [1, 2.5]\n",
		"# local settings\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("local.toml missing %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"3.0", "2.0", "1.0"} {
		if strings.Contains(string(got), bad) {
			t.Errorf("local.toml has whole number written as float %q:\n%s", bad, got)
		}
	}
}

// TestSetupWriteSections_KeepsCRLFLineEndings verifies that a file with
// CRLF line endings keeps them after a replaced section and an appended
// section are written, so the file never ends up with mixed line endings.
func TestSetupWriteSections_KeepsCRLFLineEndings(t *testing.T) {
	dir := t.TempDir()
	orig := "# project settings\r\n[commit]\r\n# old comment\r\nallowedTypes = [\"feat\"]\r\n\r\n# tail comment\r\n"
	path := writeSDLCFile(t, dir, "config.toml", orig)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"commit":{"allowedTypes":["fix"],"subjectPatternError":"line one\nline two"},"jira":{"defaultProject":"PROJ"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if strings.Contains(text, "could not edit") {
		t.Fatalf("tool fell back to a full rewrite:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// subjectPatternError has no comment of its own in orig, so it picks up
	// the shipped config.toml template's commented-example tip, same as any
	// other key restored from the whole file (internal/config/tips.go).
	want := "# project settings\r\n" +
		"[commit]\r\n# old comment\r\nallowedTypes = ['fix']\r\n" +
		"# Human-readable error message when subject pattern fails.\r\n" +
		"subjectPatternError = \"line one\\nline two\"\r\n" +
		"\r\n# tail comment\r\n" +
		"\r\n[jira]\r\n# Default Jira project key (2–10 uppercase letters, e.g. \"PROJ\").\r\ndefaultProject = 'PROJ'\r\n"
	if string(got) != want {
		t.Errorf("unexpected file.\n--- got ---\n%q\n--- want ---\n%q", got, want)
	}
	if n := strings.Count(string(got), "\n"); n != strings.Count(string(got), "\r\n") {
		t.Errorf("file has LF line endings without CR:\n%q", got)
	}
}

// TestSetupWriteSections_NullClearsLeaf verifies the spec'd null handling:
// a null section value writes an empty table at that key, which clears its
// fields, while sibling tables and the comments around them stay.
func TestSetupWriteSections_NullClearsLeaf(t *testing.T) {
	dir := t.TempDir()
	// jira keeps its own comment directly above defaultProject so the
	// whole-file tip restore (tips.go) never touches it: this test pins
	// plan.tasks clearing, not tip restore in an unrelated section.
	path := writeSDLCFile(t, dir, "config.toml",
		"# top\n[plan.guardrails.a]\nseverity = \"error\"\n\n"+
			"# tasks doc\n[plan.tasks]\ncontractShape = \"strict\"\nrequiredFields = [\"x\"]\n\n"+
			"[jira]\n# own comment\ndefaultProject = \"P\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.tasks":null}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "- ok: true") || !strings.Contains(text, "  - plan.tasks") {
		t.Errorf("result does not report plan.tasks as written:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# top\n[plan.guardrails.a]\nseverity = \"error\"\n\n" +
		"# tasks doc\n[plan.tasks]\n\n" +
		"[jira]\n# own comment\ndefaultProject = \"P\"\n"
	if string(got) != want {
		t.Errorf("plan.tasks not cleared to an empty table.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// shipSectionLinesOf returns the lines of tmpl's top-level "ship" section
// (the lines strictly between the "[ship]" header and the next top-level
// header), split on "\n". Generalized over shipSectionLines so a test can
// run it against a modified copy of localTemplate.
func shipSectionLinesOf(t *testing.T, tmpl string) []string {
	t.Helper()
	lines := strings.Split(tmpl, "\n")
	start := -1
	for i, l := range lines {
		if l == "[ship]" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatal("template has no [ship] header")
	}
	end := len(lines)
	for i := start; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "[") {
			end = i
			break
		}
	}
	return lines[start:end]
}

// shipSectionLines returns shipSectionLinesOf(t, localTemplate): the shipped
// template's own "ship" section lines.
func shipSectionLines(t *testing.T) []string {
	t.Helper()
	return shipSectionLinesOf(t, localTemplate)
}

// shipSectionUncommentedTemplate returns localTemplate with every commented
// "# key = value" example line inside the top-level "ship" section turned
// live (its "#" prefix removed) — every other line, including each example's
// own tip comment, is untouched. Task 11 ships every [ship] key as a
// commented example (ShipBuiltInDefaults applies at runtime instead), so
// [ship] itself has no live key for TestSetupWriteSections_ShipSection* to
// exercise the splice/tip-restore write path with; this reconstructs a
// fixture that does, straight from the shipped text rather than a
// hand-written literal, so a future ship tip or key changes with it.
func shipSectionUncommentedTemplate(t *testing.T) string {
	t.Helper()
	lines := strings.Split(localTemplate, "\n")
	start, end := -1, -1
	for i, l := range lines {
		if l == "[ship]" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatal("localTemplate has no [ship] header")
	}
	end = len(lines)
	for i := start; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "[") {
			end = i
			break
		}
	}
	uncommented := 0
	for i := start; i < end; i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "#") || !templateKVRe.MatchString(lines[i]) {
			continue
		}
		lines[i] = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
		uncommented++
	}
	if uncommented == 0 {
		t.Fatal("test fixture assumption broke: localTemplate's [ship] section has no commented key=value example to uncomment")
	}
	return strings.Join(lines, "\n")
}

// shipTipsOf independently recomputes, straight from tmpl's text (not a
// hardcoded literal), the comment block directly above each "key = value"
// line of its "ship" section, keyed by that exact key/value line. A key with
// no comment directly above it (no blank line between) is left out. This
// mirrors config.RestoreTips' own notion of a tip, so a future wording change
// to a ship tip (e.g. Task 6's rebase tip) needs no change here. Generalized
// over shipTips so a test can run it against a modified copy of
// localTemplate (see shipSectionUncommentedTemplate).
func shipTipsOf(t *testing.T, tmpl string) map[string]string {
	t.Helper()
	lines := shipSectionLinesOf(t, tmpl)
	isComment := func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") }
	tips := make(map[string]string)
	for i, l := range lines {
		if l == "" || isComment(l) || !strings.Contains(l, "=") {
			continue
		}
		if i == 0 || !isComment(lines[i-1]) {
			continue
		}
		start := i - 1
		for start > 0 && isComment(lines[start-1]) {
			start--
		}
		tips[l] = strings.Join(lines[start:i], "\n") + "\n"
	}
	if len(tips) == 0 {
		t.Fatal("test fixture assumption broke: the template's [ship] section has no key with a tip above it")
	}
	return tips
}

// shipTips returns shipTipsOf(t, localTemplate): the shipped template's own
// "ship" section tips.
func shipTips(t *testing.T) map[string]string {
	t.Helper()
	return shipTipsOf(t, localTemplate)
}

// shipSectionValuesOf decodes the "ship" table out of tmpl, as the
// field-value object setup_write_sections expects for sectionsJson.
// Generalized over shipSectionValues so a test can run it against a
// modified copy of localTemplate (see shipSectionUncommentedTemplate).
func shipSectionValuesOf(t *testing.T, tmpl string) map[string]any {
	t.Helper()
	var full map[string]any
	if err := fsx.DecodeTOML([]byte(tmpl), &full); err != nil {
		t.Fatalf("decode template: %v", err)
	}
	ship, ok := full["ship"].(map[string]any)
	if !ok {
		t.Fatal("test fixture assumption broke: template has no [ship] table")
	}
	return ship
}

// shipSectionValues decodes the "ship" table out of localTemplate, as the
// field-value object setup_write_sections expects for sectionsJson. Values
// come straight from the template so the test exercises real field values,
// not an invented fixture. Since Task 11, the shipped [ship] table has no
// live key, so this decodes to an empty map — callers that need a populated
// ship fixture use shipSectionValuesOf with shipSectionUncommentedTemplate
// instead.
func shipSectionValues(t *testing.T) map[string]any {
	t.Helper()
	return shipSectionValuesOf(t, localTemplate)
}

// stripTemplateComments removes every comment line from tmpl, leaving every
// other line (including blank ones) untouched, so a write into the result
// must restore any tip from the template rather than finding it already
// there.
func stripTemplateComments(tmpl string) string {
	var out []string
	for _, l := range strings.Split(tmpl, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// TestSetupWriteSections_ShipSectionNoopKeepsEveryTip verifies that writing
// the "ship" section back into the shipped local.toml template with its own
// unchanged values keeps the file byte-for-byte identical — so every ship
// tip (and everything else) survives.
func TestSetupWriteSections_ShipSectionNoopKeepsEveryTip(t *testing.T) {
	// Task 11: the shipped [ship] section has no live key of its own
	// (ShipBuiltInDefaults applies at runtime instead), so this exercises
	// the write path against a reconstructed fixture that does.
	tmpl := shipSectionUncommentedTemplate(t)
	tips := shipTipsOf(t, tmpl) // fixture guard: fails fast if [ship] loses its tips
	if len(tips) == 0 {
		t.Fatal("no ship tips found")
	}

	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml", tmpl)

	shipJSON, err := json.Marshal(shipSectionValuesOf(t, tmpl))
	if err != nil {
		t.Fatalf("marshal ship values: %v", err)
	}
	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"ship":`+string(shipJSON)+`}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if strings.Contains(text, "could not edit") {
		t.Fatalf("tool fell back to a full rewrite:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != tmpl {
		t.Errorf("no-op ship write changed the file.\n--- got ---\n%s\n--- want (unchanged) ---\n%s", got, tmpl)
	}
}

// TestSetupWriteSections_ShipSectionRestoresStrippedTips verifies that
// writing the "ship" section into a local.toml whose comments were all
// stripped out restores every one of the ship section's tips, derived live
// from localTemplate rather than a hardcoded literal.
func TestSetupWriteSections_ShipSectionRestoresStrippedTips(t *testing.T) {
	tmpl := shipSectionUncommentedTemplate(t) // see TestSetupWriteSections_ShipSectionNoopKeepsEveryTip
	tips := shipTipsOf(t, tmpl)

	dir := t.TempDir()
	stripped := stripTemplateComments(tmpl)
	path := writeSDLCFile(t, dir, "local.toml", stripped)

	shipJSON, err := json.Marshal(shipSectionValuesOf(t, tmpl))
	if err != nil {
		t.Fatalf("marshal ship values: %v", err)
	}
	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"ship":`+string(shipJSON)+`}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for keyLine, tip := range tips {
		if !strings.Contains(string(got), tip+keyLine+"\n") {
			t.Errorf("tip not restored directly above %q:\n--- got ---\n%s", keyLine, got)
		}
	}

	// Spec "Lost tips restored": "no section other than ship changes" — the
	// text strictly before "[ship]" and strictly from the next top-level
	// header onward must stay exactly as stripTemplateComments left it (no
	// tip restored into an unwritten, equally-stripped section).
	wantBefore, wantAfter := splitAtShipSection(t, stripped)
	gotBefore, gotAfter := splitAtShipSection(t, string(got))
	if gotBefore != wantBefore {
		t.Errorf("text before [ship] changed:\n--- got ---\n%s\n--- want ---\n%s", gotBefore, wantBefore)
	}
	if gotAfter != wantAfter {
		t.Errorf("text from the section after [ship] onward changed (a tip was restored outside ship):\n--- got ---\n%s\n--- want ---\n%s", gotAfter, wantAfter)
	}
}

// splitAtShipSection splits text at its "[ship]" header: before is every
// line strictly above "[ship]", after is every line from the next
// top-level header (the first following line starting with "[") onward.
// Used to assert that writing the ship section leaves every other section
// of the file untouched, independent of ship's own content.
func splitAtShipSection(t *testing.T, text string) (before, after string) {
	t.Helper()
	lines := strings.Split(text, "\n")
	start := -1
	for i, l := range lines {
		if l == "[ship]" {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("text has no [ship] header")
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "[") {
			end = i
			break
		}
	}
	return strings.Join(lines[:start], "\n"), strings.Join(lines[end:], "\n")
}

// TestSetupWriteSections_ErrWouldDropCommentsSetsNext verifies that a
// section write refused because splicing would drop comments
// (config.ErrWouldDropComments) is reported as a per-section error with next
// carrying the hand-edit recovery step, and that the batch still writes
// every other section.
func TestSetupWriteSections_ErrWouldDropCommentsSetsNext(t *testing.T) {
	dir := t.TempDir()
	content := "# kept\nplan = { tasks = { note = \"old\" } }\n"
	path := writeSDLCFile(t, dir, "config.toml", content)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"plan.tasks":{"note":"new"},"commit":{"style":"conventional"}}`)
	if res.IsError {
		t.Fatalf("expected a tool success carrying per-section errors, got tool error:\n%s", text)
	}
	for _, want := range []string{
		"- ok: false",
		"section plan.tasks:",
		"Edit section plan.tasks in .sdlc-v2/config.toml by hand, then run setup again for that section. Other sections were written.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# kept\nplan = { tasks = { note = \"old\" } }\n") {
		t.Errorf("refused section's original text did not survive:\n%s", got)
	}
	if !strings.Contains(string(got), "style = 'conventional'") {
		t.Errorf("the other section (commit) was not written:\n%s", got)
	}
}

// TestSetupWriteSections_ErrWouldDropCommentsFileUnchanged verifies the
// spec's "Layout that cannot be spliced, file with comments" scenario in
// isolation: when the only section selected is the one that gets refused,
// the file is byte-identical, not merely "the refused text survived
// somewhere in a larger file" (TestSetupWriteSections_ErrWouldDropCommentsSetsNext
// above also writes a second, unrelated section that succeeds).
func TestSetupWriteSections_ErrWouldDropCommentsFileUnchanged(t *testing.T) {
	dir := t.TempDir()
	content := "# kept\nplan = { tasks = { note = \"old\" } }\n"
	path := writeSDLCFile(t, dir, "config.toml", content)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.tasks":{"note":"new"}}`)
	if res.IsError {
		t.Fatalf("expected a tool success carrying a per-section error, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "Edit section plan.tasks in .sdlc-v2/config.toml by hand, then run setup again for that section. Other sections were written.") {
		t.Errorf("missing next recovery text:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("file changed despite the refusal:\n--- got ---\n%s\n--- want (unchanged) ---\n%s", got, content)
	}
}

// TestSetupWriteSections_TwoRefusedSectionsBothInNext verifies that when two
// sections in one call are both refused with config.ErrWouldDropComments,
// each one gets its own errors entry and next names both, in sorted order,
// so neither recovery step is lost.
func TestSetupWriteSections_TwoRefusedSectionsBothInNext(t *testing.T) {
	dir := t.TempDir()
	content := "# kept\nexecute = { waves = { note = \"old\" } }\nplan = { tasks = { note = \"old\" } }\n"
	path := writeSDLCFile(t, dir, "config.toml", content)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"plan.tasks":{"note":"new"},"execute.waves":{"note":"new"}}`)
	if res.IsError {
		t.Fatalf("expected a tool success carrying per-section errors, got tool error:\n%s", text)
	}
	for _, want := range []string{
		"- ok: false",
		"section execute.waves:",
		"section plan.tasks:",
		"Edit section execute.waves in .sdlc-v2/config.toml by hand; Edit section plan.tasks in .sdlc-v2/config.toml by hand, then run setup again for those sections. Other sections were written.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("file changed despite both refusals:\n--- got ---\n%s\n--- want (unchanged) ---\n%s", got, content)
	}
}

// TestSetupWriteSections_InvalidTargetRejected verifies that a target value
// outside the "project"/"user" enum is rejected with the exact Suggestion
// from the task contract's routing table, and that nothing is written.
func TestSetupWriteSections_InvalidTargetRejected(t *testing.T) {
	dir := t.TempDir()
	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style":{"foo":"bar"}}`,
		"target":       "bogus",
	})
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	for _, want := range []string{
		`setup_write_sections: invalid target "bogus"`,
		"Set target to project or user, or leave it empty.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	for _, f := range []string{"config.toml", "local.toml"} {
		if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", f)); !os.IsNotExist(err) {
			t.Errorf(".sdlc-v2/%s was written (stat err: %v); want no write", f, err)
		}
	}
}

// TestSetupWriteSections_TargetUserRejectsProjectSection verifies that a
// project section (e.g. "commit") named alongside target "user" is rejected
// with a DomainError, and that nothing is written — not the project
// section, and not the local sections in the same call.
func TestSetupWriteSections_TargetUserRejectsProjectSection(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)

	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"commit":{"style":"conventional"},"style":{"foo":"bar"}}`,
		"target":       "user",
	})
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	for _, want := range []string{
		`cannot use target "user"`,
		"commit",
		"Remove the project section(s) from sectionsJson",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	for _, f := range []string{"config.toml", "local.toml"} {
		if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", f)); !os.IsNotExist(err) {
			t.Errorf(".sdlc-v2/%s was written (stat err: %v); want no write", f, err)
		}
	}
	if _, err := os.Stat(userPath); !os.IsNotExist(err) {
		t.Errorf("user config file was written (stat err: %v); want no write", err)
	}
}

// TestSetupWriteSections_TargetUserNoHomeDir verifies the routing table's
// last row: target "user", no SDLC_USER_CONFIG override, and no resolvable
// home directory returns the DomainError naming the fix, and writes
// nothing.
func TestSetupWriteSections_TargetUserNoHomeDir(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // os.UserHomeDir's Windows equivalent of $HOME

	dir := t.TempDir()
	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style":{"foo":"bar"}}`,
		"target":       "user",
	})
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	for _, want := range []string{
		"setup_write_sections: no user config path available",
		"Set SDLC_USER_CONFIG to a file path, or use target project.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "local.toml")); !os.IsNotExist(err) {
		t.Errorf("local.toml was written (stat err: %v); want no write", err)
	}
}

// TestSetupWriteSections_TargetUserWritesUserConfigPath verifies the
// routing table's "local, user" row: a local section with target "user"
// lands in the resolved user-level file, not the project's own
// .sdlc-v2/local.toml.
func TestSetupWriteSections_TargetUserWritesUserConfigPath(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)

	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style":{"foo":"bar"}}`,
		"target":       "user",
	})
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "- ok: true") {
		t.Errorf("expected ok: true:\n%s", text)
	}

	got, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatalf("read user config file: %v", err)
	}
	if !strings.Contains(string(got), "[style]") || !strings.Contains(string(got), "foo = 'bar'") {
		t.Errorf("user config file missing written section:\n%s", got)
	}

	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "local.toml")); !os.IsNotExist(err) {
		t.Errorf("project local.toml was written (stat err: %v); want only the user file", err)
	}
}

// TestSetupWriteSections_TargetProjectExplicitMatchesDefault verifies that
// passing target "project" explicitly behaves exactly like omitting target:
// a local section still lands in the project's own .sdlc-v2/local.toml.
func TestSetupWriteSections_TargetProjectExplicitMatchesDefault(t *testing.T) {
	dir := t.TempDir()
	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"planStyle":{"style":"compact"}}`,
		"target":       "project",
	})
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".sdlc-v2", "local.toml"))
	if err != nil {
		t.Fatalf("read local.toml: %v", err)
	}
	if !strings.Contains(string(data), "planStyle") {
		t.Errorf("local.toml has no planStyle table:\n%s", data)
	}
}

// TestSetupWriteSections_TargetUserTwoCallsBothSectionsPersist verifies the
// acceptance criterion's two-call scenario: writing "style" to the user
// file, then "review" to the user file in a second call, leaves both
// sections present afterward — the second write must not clobber the
// first.
func TestSetupWriteSections_TargetUserTwoCallsBothSectionsPersist(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)

	if res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style":{"foo":"bar"}}`,
		"target":       "user",
	}); res.IsError {
		t.Fatalf("first call: expected success, got tool error:\n%s", text)
	}
	if res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"review":{"scope":"all"}}`,
		"target":       "user",
	}); res.IsError {
		t.Fatalf("second call: expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatalf("read user config file: %v", err)
	}
	if !strings.Contains(string(got), "[style]") || !strings.Contains(string(got), "foo = 'bar'") {
		t.Errorf("user config file lost the first call's style section:\n%s", got)
	}
	if !strings.Contains(string(got), "[review]") || !strings.Contains(string(got), "scope = 'all'") {
		t.Errorf("user config file missing the second call's review section:\n%s", got)
	}
}

// TestSetupWriteSections_TargetUserRefusalNamesRealPath verifies that when a
// section write to the user file is refused (config.ErrWouldDropComments),
// the errors and next fields name the real resolved user config path, not
// the project-relative ".sdlc-v2/local.toml" literal used for project-local
// writes.
func TestSetupWriteSections_TargetUserRefusalNamesRealPath(t *testing.T) {
	dir := t.TempDir()
	userDir := t.TempDir()
	userPath := filepath.Join(userDir, "user-local.toml")
	if err := os.WriteFile(userPath, []byte("# kept\nstyle = { foo = { bar = \"old\" } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.UserConfigPathEnv, userPath)

	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style.foo":{"bar":"new"}}`,
		"target":       "user",
	})
	if res.IsError {
		t.Fatalf("expected a tool success carrying a per-section error, got tool error:\n%s", text)
	}
	for _, want := range []string{
		"- ok: false",
		"section style.foo:",
		"Edit section style.foo in " + userPath + " by hand, then run setup again for that section. Other sections were written.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	got, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# kept\nstyle = { foo = { bar = \"old\" } }\n" {
		t.Errorf("user config file changed despite the refusal:\n%s", got)
	}
}

// TestSetupWriteSections_TargetUserFallbackWarningNamesRealPath verifies
// that the full-rewrite fallback warning (a file with no comment line) also
// names the real resolved user config path.
func TestSetupWriteSections_TargetUserFallbackWarningNamesRealPath(t *testing.T) {
	dir := t.TempDir()
	userDir := t.TempDir()
	userPath := filepath.Join(userDir, "user-local.toml")
	// A nested inline table (mirrors TestSetupWriteSections_FallbackWarns /
	// _FallbackKeepsIntegers) the splicer cannot edit in place; with no
	// comment line in the file, that forces the full-rewrite fallback this
	// test exercises.
	if err := os.WriteFile(userPath, []byte("style = { tasks = { note = \"old\" } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.UserConfigPathEnv, userPath)

	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"style.tasks":{"note":"new"}}`,
		"target":       "user",
	})
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if !strings.Contains(text, "Section style.tasks: could not edit "+userPath+" in place; the file had no comments, so it was rewritten and template tips were added") {
		t.Errorf("missing full-rewrite warning naming the real user path:\n%s", text)
	}
}

// TestSetupWriteSections_TargetUserNoopKeepsEveryTip verifies that writing
// the "ship" section's own unchanged values into the shipped template
// through target "user" keeps the user file byte-for-byte identical, the
// same comment-preserving splice guarantee the project-local.toml path
// already has (TestSetupWriteSections_ShipSectionNoopKeepsEveryTip).
func TestSetupWriteSections_TargetUserNoopKeepsEveryTip(t *testing.T) {
	tmpl := shipSectionUncommentedTemplate(t)
	tips := shipTipsOf(t, tmpl)
	if len(tips) == 0 {
		t.Fatal("no ship tips found")
	}

	dir := t.TempDir()
	userDir := t.TempDir()
	// Named "local.toml", matching UserConfigPath's own default basename
	// (~/.sdlc/local.toml): config.sectionTemplate (and so the tip
	// restore) matches templates by file basename, not by directory, so
	// the fixture must use the real basename to exercise that path.
	userPath := filepath.Join(userDir, "local.toml")
	if err := os.WriteFile(userPath, []byte(tmpl), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.UserConfigPathEnv, userPath)

	shipJSON, err := json.Marshal(shipSectionValuesOf(t, tmpl))
	if err != nil {
		t.Fatalf("marshal ship values: %v", err)
	}
	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"ship":` + string(shipJSON) + `}`,
		"target":       "user",
	})
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if strings.Contains(text, "could not edit") {
		t.Fatalf("tool fell back to a full rewrite:\n%s", text)
	}

	got, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != tmpl {
		t.Errorf("no-op ship write changed the user file.\n--- got ---\n%s\n--- want (unchanged) ---\n%s", got, tmpl)
	}
}

// TestSetupWriteSections_TargetUserRestoresStrippedTips verifies that
// writing the "ship" section through target "user" into a user config file
// whose comments were all stripped out restores every one of the ship
// section's tips — the same tip-restore guarantee the project-local.toml
// path already has (TestSetupWriteSections_ShipSectionRestoresStrippedTips).
func TestSetupWriteSections_TargetUserRestoresStrippedTips(t *testing.T) {
	tmpl := shipSectionUncommentedTemplate(t)
	tips := shipTipsOf(t, tmpl)

	dir := t.TempDir()
	userDir := t.TempDir()
	// Named "local.toml" for the same reason as
	// TestSetupWriteSections_TargetUserNoopKeepsEveryTip above.
	userPath := filepath.Join(userDir, "local.toml")
	stripped := stripTemplateComments(tmpl)
	if err := os.WriteFile(userPath, []byte(stripped), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.UserConfigPathEnv, userPath)

	shipJSON, err := json.Marshal(shipSectionValuesOf(t, tmpl))
	if err != nil {
		t.Fatalf("marshal ship values: %v", err)
	}
	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"ship":` + string(shipJSON) + `}`,
		"target":       "user",
	})
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	for keyLine, tip := range tips {
		if !strings.Contains(string(got), tip+keyLine+"\n") {
			t.Errorf("tip not restored directly above %q:\n--- got ---\n%s", keyLine, got)
		}
	}
}

// readShipTable decodes the local.toml at path and returns its "ship" table.
func readShipTable(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := fsx.DecodeTOML(raw, &decoded); err != nil {
		t.Fatalf("local.toml is not valid TOML: %v\n%s", err, raw)
	}
	ship, ok := decoded["ship"].(map[string]any)
	if !ok {
		t.Fatalf("local.toml has no [ship] table:\n%s", raw)
	}
	return ship
}

// assertFlagTable fails unless ship[key] is a table with one bool entry for
// every canonical step, true for exactly the steps named in on.
func assertFlagTable(t *testing.T, ship map[string]any, key string, on ...string) {
	t.Helper()
	table, ok := ship[key].(map[string]any)
	if !ok {
		t.Fatalf("ship.%s is %T, want a table: %v", key, ship[key], ship[key])
	}
	if len(table) != len(shipmeta.CanonicalSteps) {
		t.Errorf("ship.%s has %d keys, want %d: %v", key, len(table), len(shipmeta.CanonicalSteps), table)
	}
	for _, step := range shipmeta.CanonicalSteps {
		want := slices.Contains(on, step)
		got, isBool := table[step].(bool)
		if !isBool || got != want {
			t.Errorf("ship.%s.%s = %v, want %v", key, step, table[step], want)
		}
	}
}

// TestSetupWriteSections_FlagSetArray verifies that a steps array answer
// replaces an old one-line list with a table of every step, and that the other
// [ship] keys and the comments around them stay.
func TestSetupWriteSections_FlagSetArray(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml",
		"[ship]\n# Pipeline steps for /ship.\nsteps = [\"execute\", \"review\", \"harden\"]\n# own note\nbump = \"patch\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"steps":["execute","review","harden"],"bump":"patch"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	if strings.Contains(text, "could not edit") {
		t.Fatalf("tool fell back to a full rewrite:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "steps = [") {
		t.Errorf("old steps list line is still in the file:\n%s", got)
	}
	if !strings.Contains(string(got), "# own note\nbump = \"patch\"\n") {
		t.Errorf("bump or its comment changed:\n%s", got)
	}
	ship := readShipTable(t, path)
	assertFlagTable(t, ship, "steps", "execute", "review", "harden")
	if ship["bump"] != "patch" {
		t.Errorf("ship.bump = %v, want patch", ship["bump"])
	}
}

// TestSetupWriteSections_FlagSetQuick verifies that a quick answer is stored
// as a [ship.quick] table, in the same way as a steps answer.
func TestSetupWriteSections_FlagSetQuick(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml", "[ship]\nquick = [\"execute\"]\nbump = \"minor\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"quick":["execute","pr"],"bump":"minor"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "quick = [") {
		t.Errorf("old quick list line is still in the file:\n%s", got)
	}
	ship := readShipTable(t, path)
	assertFlagTable(t, ship, "quick", "execute", "pr")
	if ship["bump"] != "minor" {
		t.Errorf("ship.bump = %v, want minor", ship["bump"])
	}
}

// TestSetupWriteSections_FlagSetTablePassThrough verifies that a table answer
// is written with only the keys it names. No other step key is added.
func TestSetupWriteSections_FlagSetTablePassThrough(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml", "[ship]\nbump = \"patch\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"steps":{"execute":true,"harden":true},"bump":"patch"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	table, ok := readShipTable(t, path)["steps"].(map[string]any)
	if !ok {
		t.Fatalf("ship.steps is not a table")
	}
	want := map[string]any{"execute": true, "harden": true}
	if len(table) != len(want) || table["execute"] != true || table["harden"] != true {
		t.Errorf("ship.steps = %v, want only %v", table, want)
	}
}

// TestSetupWriteSections_FlagSetMultiLineList verifies that an old multi-line
// steps list is gone after the write.
func TestSetupWriteSections_FlagSetMultiLineList(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml",
		"[ship]\nsteps = [\n  \"execute\",\n  \"pr\",\n]\nbump = \"patch\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"steps":["execute","commit"],"bump":"patch"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "steps = [") || strings.Contains(string(got), "\"pr\",") {
		t.Errorf("old multi-line list is still in the file:\n%s", got)
	}
	assertFlagTable(t, readShipTable(t, path), "steps", "execute", "commit")
}

// TestSetupWriteSections_FlagSetInlineTable verifies that an old inline table
// for steps is gone after the write.
func TestSetupWriteSections_FlagSetInlineTable(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml",
		"[ship]\nsteps = { execute = true }\nbump = \"patch\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"steps":["review"],"bump":"patch"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "steps = {") {
		t.Errorf("old inline table is still in the file:\n%s", got)
	}
	assertFlagTable(t, readShipTable(t, path), "steps", "review")
}

// TestSetupWriteSections_FlagSetHeaderTable verifies that a file that already
// has a [ship.steps] header table ends with exactly one such table, holding
// the new values.
func TestSetupWriteSections_FlagSetHeaderTable(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml",
		"[ship]\nbump = \"patch\"\n\n[ship.steps]\nexecute = true\npr = true\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"ship":{"steps":["execute","review"],"bump":"patch"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(got), "[ship.steps]"); n != 1 {
		t.Errorf("file has %d [ship.steps] headers, want 1:\n%s", n, got)
	}
	assertFlagTable(t, readShipTable(t, path), "steps", "execute", "review")
}

// TestSetupWriteSections_FlagSetEmpty verifies that an empty array writes
// every step key as false.
func TestSetupWriteSections_FlagSetEmpty(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml", "[ship]\nquick = [\"execute\"]\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"ship":{"quick":[]}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	assertFlagTable(t, readShipTable(t, path), "quick")
}

// assertFlagSetRejected runs the write for answerJSON (the value of ship.steps)
// next to a second section, and fails unless the tool returns an error that
// holds every string in want, with no section written and the file unchanged.
func assertFlagSetRejected(t *testing.T, answerJSON string, want ...string) {
	t.Helper()
	dir := t.TempDir()
	content := "[ship]\nbump = \"patch\"\n"
	local := writeSDLCFile(t, dir, "local.toml", content)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"review":{"scope":"all"},"ship":{"steps":`+answerJSON+`}}`)
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q:\n%s", w, text)
		}
	}
	got, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("file changed despite the error (the review section was written):\n%s", got)
	}
}

// TestSetupWriteSections_FlagSetUnknownName verifies that an unknown step name
// in an array answer returns a DomainError with the list of valid names.
func TestSetupWriteSections_FlagSetUnknownName(t *testing.T) {
	assertFlagSetRejected(t, `["hardn"]`,
		`ship.steps answer has an unknown step "hardn".`,
		"Use only these names: "+strings.Join(shipmeta.CanonicalSteps, ", ")+".")
}

// TestSetupWriteSections_FlagSetNonBool verifies that a table value that is
// not true or false returns a DomainError.
func TestSetupWriteSections_FlagSetNonBool(t *testing.T) {
	assertFlagSetRejected(t, `{"harden":"yes"}`,
		`ship.steps.harden must be true or false, got "yes".`,
		"Send true or false for each step, or send an array of step names.")
}

// TestSetupWriteSections_FlagSetTableUnknownKey verifies that an unknown key
// in a table answer returns a DomainError that names the key.
func TestSetupWriteSections_FlagSetTableUnknownKey(t *testing.T) {
	assertFlagSetRejected(t, `{"hardn":true}`,
		`ship.steps answer has an unknown step "hardn".`)
}

// TestSetupWriteSections_FlagSetScalar verifies that a scalar answer returns a
// DomainError.
func TestSetupWriteSections_FlagSetScalar(t *testing.T) {
	assertFlagSetRejected(t, `"harden"`,
		"ship.steps answer must be an array of step names or a table of step → true/false, got string.",
		`Send an array of step names, for example ["execute","review"].`)
}

// TestSetupWriteSections_FlagSetRejectedValueTypes verifies that each JSON
// value type that is not a valid flag-set answer is named in the error: a
// bool and a number as the whole answer, a non-string item in an array and a
// number as a table value.
func TestSetupWriteSections_FlagSetRejectedValueTypes(t *testing.T) {
	tests := []struct {
		name   string
		answer string
		want   string
	}{
		{name: "bool answer", answer: `true`, want: "got bool."},
		{name: "number answer", answer: `5`, want: "got number."},
		{name: "number array item", answer: `[1]`, want: "ship.steps answer has an unknown step 1."},
		{name: "number table value", answer: `{"harden":5}`, want: "ship.steps.harden must be true or false, got 5."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertFlagSetRejected(t, tc.answer, tc.want)
		})
	}
}

// TestFlagSetTypeName pins the name of each answer type, including the
// fallback to the Go type name for a type that JSON decoding does not produce.
func TestFlagSetTypeName(t *testing.T) {
	tests := []struct {
		value any
		want  string
	}{
		{value: "harden", want: "string"},
		{value: true, want: "bool"},
		{value: float64(5), want: "number"},
		{value: 5, want: "int"},
	}
	for _, tc := range tests {
		if got := flagSetTypeName(tc.value); got != tc.want {
			t.Errorf("flagSetTypeName(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// TestSetupWriteSections_FlagSetIdempotent verifies that the same steps answer
// written twice gives the same file bytes.
func TestSetupWriteSections_FlagSetIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "local.toml",
		"[ship]\n# Pipeline steps for /ship.\nsteps = [\"execute\"]\nbump = \"patch\"\n")
	answer := `{"ship":{"steps":["execute","review","harden"],"bump":"patch"}}`

	var afterWrite [2][]byte
	for i := range afterWrite {
		if res, text := callRegisteredSetupWriteSectionsIn(t, dir, answer); res.IsError {
			t.Fatalf("write %d: expected success, got tool error:\n%s", i+1, text)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		afterWrite[i] = got
	}
	if string(afterWrite[0]) != string(afterWrite[1]) {
		t.Errorf("second write changed the file.\n--- first ---\n%s\n--- second ---\n%s", afterWrite[0], afterWrite[1])
	}
}

// TestNormalizeFlagSetFields pins the cases of normalizeFlagSetFields that the
// tool tests above do not reach: a nil map, a null answer, an id that is not
// a section, and a section with no flag-set field.
func TestNormalizeFlagSetFields(t *testing.T) {
	t.Run("nil values", func(t *testing.T) {
		if err := normalizeFlagSetFields("ship", nil); err != nil {
			t.Errorf("nil values: unexpected error %v", err)
		}
	})
	t.Run("null answer stays", func(t *testing.T) {
		values := map[string]any{"steps": nil}
		if err := normalizeFlagSetFields("ship", values); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		if v, present := values["steps"]; !present || v != nil {
			t.Errorf("values[steps] = %v (present %v), want a nil value left in place", v, present)
		}
	})
	t.Run("unknown section id", func(t *testing.T) {
		values := map[string]any{"steps": "anything"}
		if err := normalizeFlagSetFields("nosuchsection", values); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		if values["steps"] != "anything" {
			t.Errorf("values changed for an id that is not a section: %v", values)
		}
	})
	t.Run("section without flag-set field", func(t *testing.T) {
		values := map[string]any{"scope": []any{"not", "touched"}}
		if err := normalizeFlagSetFields("review", values); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		if _, isList := values["scope"].([]any); !isList {
			t.Errorf("values changed for a section with no flag-set field: %v", values)
		}
	})
	t.Run("array becomes map of bool", func(t *testing.T) {
		values := map[string]any{"steps": []any{"pr"}}
		if err := normalizeFlagSetFields("ship", values); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		table, ok := values["steps"].(map[string]any)
		if !ok || len(table) != len(shipmeta.CanonicalSteps) || table["pr"] != true || table["execute"] != false {
			t.Errorf("values[steps] = %v, want a bool for every step with only pr true", values["steps"])
		}
	})
}

// guardrailsFile is a config.toml with two plan guardrails and a jira
// section, used by the guardrail delete tests.
const guardrailsFile = "[plan.guardrails.dry]\ndescription = \"No duplicate logic.\"\nseverity = \"warning\"\n\n" +
	"[plan.guardrails.dry-old]\ndescription = \"Do not repeat code.\"\nseverity = \"warning\"\n\n" +
	"[jira]\ndefaultProject = \"P\"\n"

// TestIsGuardrailID verifies which ids isGuardrailID accepts: only
// plan.guardrails.<id> and execute.guardrails.<id> with one id part.
func TestIsGuardrailID(t *testing.T) {
	for id, want := range map[string]bool{
		"plan.guardrails.dry":      true,
		"execute.guardrails.a-b":   true,
		"plan.guardrails":          false,
		"plan.guardrails.":         false,
		"plan.guardrails.a.b":      false,
		"plan.tasks.dry":           false,
		"review.guardrails.dry":    false,
		"execute.guardrails":       false,
		"guardrails.dry":           false,
		"":                         false,
		"plan.Guardrails.dry":      false,
		"harden.guardrails.dry":    false,
		"plan.guardrails.dry.more": false,
	} {
		if got := isGuardrailID(id); got != want {
			t.Errorf("isGuardrailID(%q) = %v, want %v", id, got, want)
		}
	}
}

// TestSetupWriteSections_NullDeletesGuardrail verifies that a JSON null on
// plan.guardrails.<id> or execute.guardrails.<id> removes that table block
// and leaves every other block byte-identical. The file is read back after
// each delete.
func TestSetupWriteSections_NullDeletesGuardrail(t *testing.T) {
	t.Run("plan guardrail", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml", guardrailsFile)

		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails.dry-old":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		// The id is reported as deleted, with the removed data, and not
		// as written.
		for _, want := range []string{
			"- ok: true",
			"- written: (none)",
			"## deleted[0]\n- id: plan.guardrails.dry-old\n",
			"### deleted[0].table\n- description: Do not repeat code.\n- severity: warning\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("result missing %q:\n%s", want, text)
			}
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "[plan.guardrails.dry]\ndescription = \"No duplicate logic.\"\nseverity = \"warning\"\n\n" +
			"[jira]\ndefaultProject = \"P\"\n"
		if string(got) != want {
			t.Errorf("unexpected file.\n--- got ---\n%s\n--- want ---\n%s", got, want)
		}
	})
	t.Run("execute guardrail", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml",
			"[execute.guardrails.a]\nseverity = \"error\"\n\n[execute.guardrails.b]\nseverity = \"warning\"\n")

		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"execute.guardrails.a":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := "[execute.guardrails.b]\nseverity = \"warning\"\n"; string(got) != want {
			t.Errorf("unexpected file.\n--- got ---\n%s\n--- want ---\n%s", got, want)
		}
	})
	t.Run("write and delete in one call", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml", guardrailsFile)

		res, text := callRegisteredSetupWriteSectionsIn(t, dir,
			`{"plan.guardrails.dry":{"description":"No duplicate logic.","severity":"error"},"plan.guardrails.dry-old":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// The write of plan.guardrails.dry restores the shipped jira tip
		// (whole-file tip restore), so pin the guardrail blocks only.
		want := "[plan.guardrails.dry]\ndescription = \"No duplicate logic.\"\nseverity = 'error'\n\n[jira]\n"
		if !strings.HasPrefix(string(got), want) {
			t.Errorf("unexpected file start.\n--- got ---\n%s\n--- want prefix ---\n%s", got, want)
		}
		if strings.Contains(string(got), "dry-old") {
			t.Errorf("plan.guardrails.dry-old survived the delete:\n%s", got)
		}
		for _, want := range []string{"- written:\n  - plan.guardrails.dry\n- root:", "## deleted[0]\n- id: plan.guardrails.dry-old\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("result missing %q:\n%s", want, text)
			}
		}
	})
	// A layout the in-place delete cannot edit, in a file with no comment
	// line, is rewritten whole: the delete reports the id as deleted and
	// warns about the rewrite, as a write does.
	t.Run("rewrite fallback warns", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml",
			"[plan.guardrails]\nx = { severity = \"error\" }\ny = { severity = \"warning\" }\n")

		out, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails.x":null}`})
		if err != nil {
			t.Fatalf("setupWriteSections: %v", err)
		}
		if !out.OK || len(out.Written) != 0 || len(out.Deleted) != 1 || out.Deleted[0].ID != "plan.guardrails.x" ||
			out.Deleted[0].Table["severity"] != "error" {
			t.Errorf("out = %+v, want ok, nothing written, and plan.guardrails.x deleted with its data", out)
		}
		wantWarning := "Section plan.guardrails.x: could not edit .sdlc-v2/config.toml in place; the file had no comments, so it was rewritten and template tips were added"
		if !slices.Contains(out.Warnings, wantWarning) {
			t.Errorf("warnings = %q, want %q", out.Warnings, wantWarning)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), "x = ") || !strings.Contains(string(got), "warning") {
			t.Errorf("rewritten file must hold y and not x:\n%s", got)
		}
	})
}

// TestSetupWriteSections_NullOnGuardrailsTableWithIdsRefused pins that a null
// on plan.guardrails, with a guardrail id on disk, is refused and writes nothing.
func TestSetupWriteSections_NullOnGuardrailsTableWithIdsRefused(t *testing.T) {
	dir := t.TempDir()
	const before = "[plan.guardrails.a]\nseverity = \"error\"\n\n[jira]\ndefaultProject = \"P\"\n"
	path := writeSDLCFile(t, dir, "config.toml", before)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails":null}`)
	if !res.IsError || !strings.Contains(text, "would remove guardrails [a]") {
		t.Fatalf("expected the guardrail refusal, got:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != before {
		t.Errorf("config.toml changed after a refusal:\n%s", got)
	}
}

// TestSetupWriteSections_NullOnEmptyGuardrailsTableStillClears pins that a null
// on plan.guardrails, with no guardrail id on disk, still clears the table to
// an empty table: content that is not a guardrail id goes.
func TestSetupWriteSections_NullOnEmptyGuardrailsTableStillClears(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "config.toml", "[plan.guardrails]\nscalar = 1\n\n[jira]\ndefaultProject = \"P\"\n")

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails":null}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "[plan.guardrails]") {
		t.Errorf("plan.guardrails was deleted, want an empty table:\n%s", got)
	}
	if strings.Contains(string(got), "scalar") {
		t.Errorf("plan.guardrails was not cleared:\n%s", got)
	}
}

// TestSetupWriteSections_NullOnMissingGuardrail verifies that a delete with
// nothing to delete returns ok, names the id in the warnings, sets next, and
// leaves the file unchanged (or missing).
func TestSetupWriteSections_NullOnMissingGuardrail(t *testing.T) {
	t.Run("table not in the file", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml", guardrailsFile)

		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails.x":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		for _, want := range []string{
			"- ok: true",
			"plan.guardrails.x: not present, nothing deleted",
			"**Next:**",
			"Nothing was deleted for plan.guardrails.x",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q:\n%s", want, text)
			}
		}
		if strings.Contains(text, "  - plan.guardrails.x") {
			t.Errorf("plan.guardrails.x is listed as written:\n%s", text)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != guardrailsFile {
			t.Errorf("file changed:\n%s", got)
		}
	})
	t.Run("no config file", func(t *testing.T) {
		res, text, dir := callRegisteredSetupWriteSections(t, `{"execute.guardrails.x":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		if !strings.Contains(text, "execute.guardrails.x: not present, nothing deleted") || !strings.Contains(text, "- ok: true") {
			t.Errorf("unexpected result:\n%s", text)
		}
		if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "config.toml")); !os.IsNotExist(err) {
			t.Errorf("config.toml was created (stat err: %v)", err)
		}
	})
}

// TestSetupWriteSections_NullGuardrailWithComment verifies that a guardrail
// table that holds a comment line is not deleted: the call reports the
// comment refusal and next names the hand-edit instruction. The file is unchanged.
func TestSetupWriteSections_NullGuardrailWithComment(t *testing.T) {
	dir := t.TempDir()
	content := "[plan.guardrails.dry]\n# keep this note\nseverity = \"warning\"\n\n[jira]\ndefaultProject = \"P\"\n"
	path := writeSDLCFile(t, dir, "config.toml", content)

	res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails.dry":null}`)
	if res.IsError {
		t.Fatalf("expected a tool success carrying a per-section error, got tool error:\n%s", text)
	}
	for _, want := range []string{
		"- ok: false",
		"section plan.guardrails.dry:",
		"Edit section plan.guardrails.dry in .sdlc-v2/config.toml by hand, then run setup again for that section.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("file changed despite the refusal:\n%s", got)
	}
}

// TestSetupWriteSections_NullGuardrailTargetUserRejected verifies that a
// null guardrail id with target "user" returns a DomainError, writes nothing
// (not even the other sections of the call), and leaves config.toml intact.
func TestSetupWriteSections_NullGuardrailTargetUserRejected(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "config.toml", guardrailsFile)
	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)

	res, text := callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"plan.guardrails.dry-old":null,"style":{"foo":"bar"}}`,
		"target":       "user",
	})
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	for _, want := range []string{
		"guardrail ids live in config.toml",
		"plan.guardrails.dry-old",
		"send the null with target project",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != guardrailsFile {
		t.Errorf("config.toml changed:\n%s", got)
	}
	if _, err := os.Stat(userPath); !os.IsNotExist(err) {
		t.Errorf("user config file was written (stat err: %v); want no write", err)
	}

	// Several null guardrail ids, from both sections: the message lists
	// every one, in sorted order.
	content := guardrailsFile + "\n[execute.guardrails.b]\nseverity = \"warning\"\n"
	path = writeSDLCFile(t, dir, "config.toml", content)
	res, text = callRegisteredSetupWriteSectionsInArgs(t, dir, map[string]any{
		"sectionsJson": `{"plan.guardrails.dry-old":null,"plan.guardrails.dry":null,"execute.guardrails.b":null,"style":{"foo":"bar"}}`,
		"target":       "user",
	})
	if !res.IsError {
		t.Fatalf("expected a tool error, got success:\n%s", text)
	}
	if want := "[execute.guardrails.b plan.guardrails.dry plan.guardrails.dry-old] cannot be deleted"; !strings.Contains(text, want) {
		t.Errorf("missing %q:\n%s", want, text)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Errorf("config.toml changed:\n%s", got)
	}
	if _, err := os.Stat(userPath); !os.IsNotExist(err) {
		t.Errorf("user config file was written (stat err: %v); want no write", err)
	}
}

// nextLine returns the "**Next:**" line of a rendered tool result, or "" when
// the result has none.
func nextLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "**Next:**") {
			return line
		}
	}
	return ""
}

// commentedGuardrailBlock is a plan guardrail block that holds a comment
// line, so a delete of it is refused.
const commentedGuardrailBlock = "[plan.guardrails.dry]\n# keep this note\nseverity = \"warning\"\n"

// TestSetupWriteSections_RefusedGuardrailDeleteAmongWrites pins what a call
// leaves behind when the delete of a commented guardrail fails after, before
// or between writes of other sections. Ids run in sorted order, so the ids
// below place the delete first, last and in the middle. In each case the call
// reports ok false, the refused block stays in config.toml byte for byte,
// every other section is written, and next ends with the sentence that says
// other sections were written.
func TestSetupWriteSections_RefusedGuardrailDeleteAmongWrites(t *testing.T) {
	const deleteID = "plan.guardrails.dry"
	const wantNextSuffix = "then run setup again for that section. Other sections were written."
	tests := []struct {
		name        string
		sections    string
		wantWritten []string // other sections of the call, listed as written
		wantInTOML  []string // text config.toml must hold afterwards
		wantInLocal []string // text local.toml must hold afterwards
	}{
		{
			name:        "delete sorted first, write after it",
			sections:    `{"plan.guardrails.dry":null,"style":{"foo":"bar"}}`,
			wantWritten: []string{"style"},
			wantInLocal: []string{"foo"},
		},
		{
			name:        "delete sorted last, write before it",
			sections:    `{"commit":{"style":"conventional"},"plan.guardrails.dry":null}`,
			wantWritten: []string{"commit"},
			wantInTOML:  []string{"style = 'conventional'"},
		},
		{
			name:        "delete between two writes",
			sections:    `{"commit":{"style":"conventional"},"plan.guardrails.dry":null,"style":{"foo":"bar"}}`,
			wantWritten: []string{"commit", "style"},
			wantInTOML:  []string{"style = 'conventional'"},
			wantInLocal: []string{"foo"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			content := commentedGuardrailBlock + "\n[jira]\ndefaultProject = \"P\"\n"
			path := writeSDLCFile(t, dir, "config.toml", content)

			res, text := callRegisteredSetupWriteSectionsIn(t, dir, tt.sections)
			if res.IsError {
				t.Fatalf("expected a tool success carrying a per-section error, got tool error:\n%s", text)
			}
			for _, want := range []string{"- ok: false", "section " + deleteID + ":", "holds a comment line"} {
				if !strings.Contains(text, want) {
					t.Errorf("output missing %q:\n%s", want, text)
				}
			}
			for _, id := range tt.wantWritten {
				if !strings.Contains(text, "  - "+id+"\n") {
					t.Errorf("output does not list %s as written:\n%s", id, text)
				}
			}
			if strings.Contains(text, "  - "+deleteID+"\n") {
				t.Errorf("output lists the refused %s as written:\n%s", deleteID, text)
			}
			if next := nextLine(text); !strings.HasPrefix(next, "**Next:** Edit section "+deleteID+" in .sdlc-v2/config.toml by hand, ") || !strings.HasSuffix(next, wantNextSuffix) {
				t.Errorf("next line = %q, want it to start with the hand-edit step and end with %q", next, wantNextSuffix)
			}

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got), commentedGuardrailBlock) {
				t.Errorf("the commented guardrail block did not survive:\n%s", got)
			}
			if len(tt.wantInTOML) == 0 && string(got) != content {
				t.Errorf("config.toml changed although no project section was written:\n%s", got)
			}
			for _, want := range tt.wantInTOML {
				if !strings.Contains(string(got), want) {
					t.Errorf("config.toml missing %q:\n%s", want, got)
				}
			}
			for _, want := range tt.wantInLocal {
				local, err := os.ReadFile(filepath.Join(dir, ".sdlc-v2", "local.toml"))
				if err != nil {
					t.Fatalf("read local.toml: %v", err)
				}
				if !strings.Contains(string(local), want) {
					t.Errorf("local.toml missing %q:\n%s", want, local)
				}
			}
		})
	}
}

// TestSetupWriteSections_RefusedAndMissingGuardrailShareNext verifies that a
// refused delete and a delete of a missing table in one call both reach the
// output: the refusal in errors, the missing id in warnings, and one next that
// holds the hand-edit instruction followed by the note on the missing id. A call with
// two missing ids joins them in one note.
func TestSetupWriteSections_RefusedAndMissingGuardrailShareNext(t *testing.T) {
	t.Run("refused and missing", func(t *testing.T) {
		dir := t.TempDir()
		content := commentedGuardrailBlock + "\n[jira]\ndefaultProject = \"P\"\n"
		path := writeSDLCFile(t, dir, "config.toml", content)

		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails.dry":null,"plan.guardrails.zz":null}`)
		if res.IsError {
			t.Fatalf("expected a tool success carrying a per-section error, got tool error:\n%s", text)
		}
		for _, want := range []string{
			"- ok: false",
			"section plan.guardrails.dry:",
			"plan.guardrails.zz: not present, nothing deleted",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("output missing %q:\n%s", want, text)
			}
		}
		wantNext := "**Next:** Edit section plan.guardrails.dry in .sdlc-v2/config.toml by hand, then run setup again for that section. Other sections were written." +
			" Nothing was deleted for plan.guardrails.zz: no such guardrail table. Check the id if you expected a change."
		if next := nextLine(text); next != wantNext {
			t.Errorf("next line = %q, want %q", next, wantNext)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("config.toml changed:\n%s", got)
		}
	})
	t.Run("two missing ids", func(t *testing.T) {
		dir := t.TempDir()
		path := writeSDLCFile(t, dir, "config.toml", guardrailsFile)

		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"plan.guardrails.x":null,"execute.guardrails.y":null}`)
		if res.IsError {
			t.Fatalf("expected success, got tool error:\n%s", text)
		}
		for _, want := range []string{
			"- ok: true",
			"execute.guardrails.y: not present, nothing deleted",
			"plan.guardrails.x: not present, nothing deleted",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("output missing %q:\n%s", want, text)
			}
		}
		wantNext := "**Next:** Nothing was deleted for execute.guardrails.y, plan.guardrails.x: no such guardrail table. Check the id if you expected a change."
		if next := nextLine(text); next != wantNext {
			t.Errorf("next line = %q, want %q", next, wantNext)
		}
		if got, _ := os.ReadFile(path); string(got) != guardrailsFile {
			t.Errorf("config.toml changed:\n%s", got)
		}
	})
}

// TestSetupWriteSections_NullGuardrailOnInvalidConfigFailsWhole pins that a
// null on a guardrail id, on a config.toml that does not parse, fails the whole
// call before any write: the guardrail check must read config.toml first, so
// another section of the call is not written either.
func TestSetupWriteSections_NullGuardrailOnInvalidConfigFailsWhole(t *testing.T) {
	dir := t.TempDir()
	content := "[plan.guardrails.dry\nseverity = \"warning\"\n"
	path := writeSDLCFile(t, dir, "config.toml", content)

	_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails.dry":null,"style":{"foo":"bar"}}`})
	var de *mcpserver.DataError
	if !errors.As(err, &de) || !strings.Contains(de.Msg, "is not valid TOML") {
		t.Fatalf("err = %v, want the *mcpserver.DataError for invalid TOML", err)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Errorf("config.toml changed:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "local.toml")); !os.IsNotExist(err) {
		t.Errorf("local.toml was written (stat err %v), want no write", err)
	}
}

// guardrailListing returns the sorted names inside dir/.sdlc-v2, or nil when
// the folder is absent.
func guardrailListing(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, ".sdlc-v2"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// guardrailGuardDisk is a config.toml with two plan guardrails and two
// execute guardrails, in the named-table form.
const guardrailGuardDisk = "[plan.guardrails.a]\nseverity = \"error\"\n\n[plan.guardrails.b]\nseverity = \"warning\"\n\n" +
	"[execute.guardrails.a]\nseverity = \"error\"\n\n[execute.guardrails.b]\nseverity = \"warning\"\n"

// guardrailGuardArrayDisk is a config.toml that holds the plan guardrails as
// an array of tables.
const guardrailGuardArrayDisk = "[[plan.guardrails]]\nid = \"a\"\nseverity = \"error\"\n\n[[plan.guardrails]]\nid = \"b\"\nseverity = \"warning\"\n"

// TestSetupWriteSections_GuardrailTableGuard runs the guard of a whole-table
// guardrail key through setupWriteSections, one case for each branch. A refused
// case must return a DomainError that holds the wanted text, leave config.toml
// byte for byte as it was, and add no file to .sdlc-v2. A case that must
// succeed runs its check on the file.
func TestSetupWriteSections_GuardrailTableGuard(t *testing.T) {
	tests := []struct {
		name           string
		disk           string // config.toml content; empty means no file
		json           string
		wantMsg        []string // refusal: text of the error message; empty means the call succeeds
		wantSuggestion []string // refusal: text of the Suggestion
		wantFile       []string // success: text config.toml must hold
		notWantFile    []string // success: text config.toml must not hold
	}{
		{
			name:    "execute.guardrails drops b",
			disk:    guardrailGuardDisk,
			json:    `{"execute.guardrails":{"a":{"severity":"error"}}}`,
			wantMsg: []string{`key "execute.guardrails" would remove guardrails [b] from execute.guardrails`, "Nothing was written."},
		},
		{
			name:    "plan value has no guardrails",
			disk:    guardrailGuardDisk,
			json:    `{"plan":{"x":1}}`,
			wantMsg: []string{`key "plan" would remove guardrails [a b] from plan.guardrails`},
		},
		{
			name:     "execute value keeps all ids and adds one",
			disk:     guardrailGuardDisk,
			json:     `{"execute":{"guardrails":{"a":{"severity":"error"},"b":{"severity":"warning"},"c":{"severity":"error"}}}}`,
			wantFile: []string{"[execute.guardrails.a]", "[execute.guardrails.b]", "[execute.guardrails.c]", "[plan.guardrails.a]", "[plan.guardrails.b]"},
		},
		{
			name:    "array form, key drops a",
			disk:    guardrailGuardArrayDisk,
			json:    `{"plan.guardrails":{"b":{"severity":"warning"}}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [a] from plan.guardrails`},
			wantSuggestion: []string{
				`Put guardrail ids [a] back into the value of key "plan.guardrails".`,
				"as an array of tables ([[plan.guardrails]])",
				`"plan.guardrails.a" is refused too`,
				"[plan.guardrails.<id>]",
			},
		},
		{
			name:           "named form, the Suggestion names the null key",
			disk:           guardrailGuardDisk,
			json:           `{"execute.guardrails":{"b":{"severity":"warning"}}}`,
			wantMsg:        []string{`key "execute.guardrails" would remove guardrails [a] from execute.guardrails`},
			wantSuggestion: []string{`Put guardrail ids [a] back into the value of key "execute.guardrails".`, `send null on its own key, for example "execute.guardrails.a"`},
		},
		{
			name:    "a null id does not keep it",
			disk:    guardrailGuardDisk,
			json:    `{"plan.guardrails":{"a":{"severity":"error"},"b":null}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [b] from plan.guardrails`},
		},
		{
			name:    "a scalar id does not keep it",
			disk:    guardrailGuardDisk,
			json:    `{"plan.guardrails":{"a":"oops","b":{"severity":"warning"}}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [a] from plan.guardrails`},
		},
		{
			name:    "an array id does not keep it",
			disk:    guardrailGuardDisk,
			json:    `{"plan.guardrails":{"a":[1],"b":{"severity":"warning"}}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [a] from plan.guardrails`},
		},
		{
			name:    "dotted key in a section value keeps only its id",
			disk:    guardrailGuardDisk,
			json:    `{"plan":{"guardrails.a":{"severity":"error"}}}`,
			wantMsg: []string{`key "plan" would remove guardrails [b] from plan.guardrails`},
		},
		{
			name:     "dotted keys in a section value keep both ids",
			disk:     guardrailGuardDisk,
			json:     `{"plan":{"guardrails.a":{"severity":"error"},"guardrails.b":{"severity":"warning"}}}`,
			wantFile: []string{"[plan.guardrails.a]", "[plan.guardrails.b]"},
		},
		{
			name:    "dotted field key in a table value keeps only its id",
			disk:    guardrailGuardDisk,
			json:    `{"plan.guardrails":{"a.severity":"warning"}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [b] from plan.guardrails`},
		},
		{
			name:     "dotted field keys in a table value keep both ids",
			disk:     guardrailGuardDisk,
			json:     `{"plan.guardrails":{"a.severity":"warning","b.severity":"error"}}`,
			wantFile: []string{"[plan.guardrails.a]", "[plan.guardrails.b]"},
		},
		{
			name:    "array form with two entries of id a lists a once",
			disk:    "[[plan.guardrails]]\nid = \"a\"\n\n[[plan.guardrails]]\nid = \"a\"\nseverity = \"error\"\n",
			json:    `{"plan.guardrails":{}}`,
			wantMsg: []string{"would remove guardrails [a] from plan.guardrails"},
		},
		{
			name:    "one-id key of the dropped id in the same section does not keep it",
			disk:    guardrailGuardDisk,
			json:    `{"plan.guardrails":{"a":{"severity":"error"}},"plan.guardrails.b":{"severity":"warning"}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [b] from plan.guardrails`, "Nothing was written."},
		},
		{
			name:    "one-id key and a refused key in one call",
			disk:    guardrailGuardDisk,
			json:    `{"execute.guardrails.x":{"severity":"error"},"plan.guardrails":{"a":{"severity":"error"}},"style":{"foo":"bar"}}`,
			wantMsg: []string{`key "plan.guardrails" would remove guardrails [b] from plan.guardrails`},
		},
		{
			name:     "config.toml absent",
			json:     `{"plan.guardrails":{"a":{"severity":"error","description":"d"}}}`,
			wantFile: []string{"[plan.guardrails.a]"},
		},
		{
			name:        "plan.guardrails is a string on disk",
			disk:        "[plan]\nguardrails = \"x\"\n",
			json:        `{"plan.guardrails":{"a":{"severity":"error","description":"d"}}}`,
			wantFile:    []string{"[plan.guardrails.a]"},
			notWantFile: []string{`guardrails = "x"`, "guardrails = 'x'"},
		},
		{
			name:        "plan is a string on disk",
			disk:        "plan = \"x\"\n",
			json:        `{"plan":{"guardrails":{"a":{"severity":"error","description":"d"}}}}`,
			wantFile:    []string{"[plan.guardrails.a]"},
			notWantFile: []string{`plan = "x"`, "plan = 'x'"},
		},
		{
			name:    "array form where one entry is not a table and one has no id",
			disk:    "[plan]\nguardrails = [{ id = \"a\", severity = \"error\" }, \"junk\", { severity = \"warning\" }, { id = \"b\" }]\n",
			json:    `{"plan.guardrails":{"b":{"severity":"warning"}}}`,
			wantMsg: []string{"would remove guardrails [a] from plan.guardrails"},
		},
		{
			name:    "plan value whose guardrails is an array of tables keeps its ids",
			disk:    guardrailGuardDisk,
			json:    `{"plan":{"guardrails":[{"id":"a"}]}}`,
			wantMsg: []string{`key "plan" would remove guardrails [b] from plan.guardrails`},
		},
		{
			name:        "whole-table key and one-id key for the same id",
			disk:        guardrailGuardDisk,
			json:        `{"plan.guardrails":{"a":{"severity":"error","description":"X"},"b":{"severity":"warning"}},"plan.guardrails.a":{"severity":"warning","description":"Y"}}`,
			wantFile:    []string{"description = 'Y'"},
			notWantFile: []string{"description = 'X'"},
		},
		{
			name: "two refused keys",
			disk: guardrailGuardDisk,
			json: `{"plan.guardrails":{},"execute.guardrails":{}}`,
			wantMsg: []string{
				`key "execute.guardrails" would remove guardrails [a b] from execute.guardrails and key "plan.guardrails" would remove guardrails [a b] from plan.guardrails.`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".sdlc-v2", "config.toml")
			if tt.disk != "" {
				writeSDLCFile(t, dir, "config.toml", tt.disk)
			}
			before := guardrailListing(t, dir)

			out, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: tt.json})

			if len(tt.wantMsg) > 0 {
				var de *mcpserver.DomainError
				if !errors.As(err, &de) {
					t.Fatalf("want *mcpserver.DomainError, got %T: %v (out %+v)", err, err, out)
				}
				for _, want := range tt.wantMsg {
					if !strings.Contains(de.Msg, want) {
						t.Errorf("message = %q, want it to hold %q", de.Msg, want)
					}
				}
				for _, want := range tt.wantSuggestion {
					if !strings.Contains(de.Suggestion, want) {
						t.Errorf("Suggestion = %q, want it to hold %q", de.Suggestion, want)
					}
				}
				if strings.Contains(de.Msg, "[a a]") {
					t.Errorf("message lists an id twice: %q", de.Msg)
				}
				if tt.disk != "" {
					got, readErr := os.ReadFile(path)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if string(got) != tt.disk {
						t.Errorf("config.toml changed after a refusal:\n%s", got)
					}
				}
				if after := guardrailListing(t, dir); !slices.Equal(before, after) {
					t.Errorf(".sdlc-v2 holds %q after a refusal, want %q", after, before)
				}
				return
			}

			if err != nil {
				t.Fatalf("setupWriteSections: %v", err)
			}
			if !out.OK {
				t.Fatalf("out = %+v, want ok", out)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, want := range tt.wantFile {
				if !strings.Contains(string(got), want) {
					t.Errorf("config.toml missing %q:\n%s", want, got)
				}
			}
			for _, notWant := range tt.notWantFile {
				if strings.Contains(string(got), notWant) {
					t.Errorf("config.toml holds %q:\n%s", notWant, got)
				}
			}
		})
	}
}

// TestSetupWriteSections_GuardrailGuardRunsAfterEarlierChecks pins the order of
// the checks: the unknown-key check and the target "user" check refuse a call
// before the guard reads config.toml, so their message wins over the guard
// message even when the whole-table key would also drop an id.
func TestSetupWriteSections_GuardrailGuardRunsAfterEarlierChecks(t *testing.T) {
	tests := []struct {
		name    string
		in      SetupWriteSectionsIn
		wantMsg string
	}{
		{
			name:    "unknown key",
			in:      SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails":{"a":{"severity":"error"}},"bogus":{"x":1}}`},
			wantMsg: "unknown section keys",
		},
		{
			name:    "project key with target user",
			in:      SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails":{"a":{"severity":"error"}}}`, Target: "user"},
			wantMsg: `cannot use target "user"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeSDLCFile(t, dir, "config.toml", guardrailGuardDisk)

			_, err := setupWriteSections(dir, dir, tt.in)

			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("want *mcpserver.DomainError, got %T: %v", err, err)
			}
			if !strings.Contains(de.Msg, tt.wantMsg) {
				t.Errorf("Msg = %q, want it to contain %q", de.Msg, tt.wantMsg)
			}
			if strings.Contains(de.Msg, "would remove guardrails") {
				t.Errorf("Msg = %q, the guard message must not win over the earlier check", de.Msg)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != guardrailGuardDisk {
				t.Errorf("config.toml changed:\n%s", got)
			}
		})
	}
}

// TestSetupWriteSections_KeyInsideArrayFormIsRefused pins that a key inside a
// guardrails table that config.toml holds as an array of tables is refused
// before any write. Without the refusal, config.WriteSection replaces the
// whole array, so a file with no comment line loses the other entries.
func TestSetupWriteSections_KeyInsideArrayFormIsRefused(t *testing.T) {
	const executeArray = "[[execute.guardrails]]\nid = \"a\"\nseverity = \"error\"\n"
	tests := []struct {
		name    string
		disk    string
		json    string
		wantMsg []string
	}{
		{"one-id key, no comment line", guardrailGuardArrayDisk, `{"plan.guardrails.c":{"severity":"warning","description":"d"}}`,
			[]string{`keys ["plan.guardrails.c"] write inside plan.guardrails`, "as an array of tables ([[plan.guardrails]])"}},
		{"one-id key, with a comment line", "# project guardrails\n" + guardrailGuardArrayDisk, `{"plan.guardrails.a":{"severity":"warning","description":"d"}}`,
			[]string{`keys ["plan.guardrails.a"] write inside plan.guardrails`}},
		{"null on a one-id key", guardrailGuardArrayDisk, `{"plan.guardrails.a":null}`,
			[]string{`keys ["plan.guardrails.a"]`}},
		{"field key inside an entry", guardrailGuardArrayDisk, `{"plan.guardrails.a.severity":{"x":1}}`,
			[]string{`keys ["plan.guardrails.a.severity"]`}},
		{"execute section", executeArray, `{"execute.guardrails.b":{"severity":"warning","description":"d"}}`,
			[]string{`keys ["execute.guardrails.b"] write inside execute.guardrails`, "([[execute.guardrails]])"}},
		{"two sections", guardrailGuardArrayDisk + "\n" + executeArray, `{"execute.guardrails.b":{"severity":"warning"},"plan.guardrails.c":{"severity":"warning"}}`,
			[]string{`keys ["execute.guardrails.b"] write inside execute.guardrails`, ` and keys ["plan.guardrails.c"] write inside plan.guardrails`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeSDLCFile(t, dir, "config.toml", tt.disk)

			_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: tt.json})

			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("want *mcpserver.DomainError, got %T: %v", err, err)
			}
			for _, want := range append(tt.wantMsg, "Nothing was written.") {
				if !strings.Contains(de.Msg, want) {
					t.Errorf("Msg = %q, want it to hold %q", de.Msg, want)
				}
			}
			if !strings.Contains(de.Suggestion, "convert each [[") || !strings.Contains(de.Suggestion, path) {
				t.Errorf("Suggestion = %q, want the conversion step for %s", de.Suggestion, path)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != tt.disk {
				t.Errorf("config.toml changed:\n%s", got)
			}
		})
	}
}

// TestSetupWriteSections_OneIDKeyOnNamedFormKeepsOtherIDs pins that a one-id
// key on the named-table form replaces only its own id.
func TestSetupWriteSections_OneIDKeyOnNamedFormKeepsOtherIDs(t *testing.T) {
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "config.toml", guardrailGuardDisk)

	out, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails.c":{"severity":"warning","description":"d"}}`})
	if err != nil || !out.OK {
		t.Fatalf("out = %+v, err = %v, want ok", out, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[plan.guardrails.a]", "[plan.guardrails.b]", "[plan.guardrails.c]", "[execute.guardrails.a]", "[execute.guardrails.b]"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("config.toml missing %q:\n%s", want, got)
		}
	}
}

// TestSetupWriteSections_GuardrailGuardEachWholeTableKey runs every whole-table
// key, with an empty value and with a null, against a config.toml that holds
// ids a and b in both sections. Each call must be refused for its own section.
func TestSetupWriteSections_GuardrailGuardEachWholeTableKey(t *testing.T) {
	keys := map[string]string{"plan": "plan", "plan.guardrails": "plan", "execute": "execute", "execute.guardrails": "execute"}
	for key, section := range keys {
		for _, value := range []string{"{}", "null"} {
			t.Run(key+" "+value, func(t *testing.T) {
				dir := t.TempDir()
				path := writeSDLCFile(t, dir, "config.toml", guardrailGuardDisk)

				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: `{"` + key + `":` + value + `}`})

				var de *mcpserver.DomainError
				if !errors.As(err, &de) {
					t.Fatalf("want *mcpserver.DomainError, got %T: %v", err, err)
				}
				want := `key "` + key + `" would remove guardrails [a b] from ` + section + `.guardrails.`
				if de.Msg != "setup_write_sections: "+want+" Nothing was written." {
					t.Errorf("Msg = %q, want it to be about %q only", de.Msg, want)
				}
				if got, _ := os.ReadFile(path); string(got) != guardrailGuardDisk {
					t.Errorf("config.toml changed:\n%s", got)
				}
			})
		}
	}
}

// TestSetupWriteSections_GuardrailGuardReadsContentRoot pins that the guard
// reads config.toml under contentRoot, where the write goes, and not under
// stateRoot.
func TestSetupWriteSections_GuardrailGuardReadsContentRoot(t *testing.T) {
	const call = `{"plan.guardrails":{"x":{"severity":"error","description":"d"}}}`
	t.Run("ids under contentRoot refuse the call", func(t *testing.T) {
		contentRoot, stateRoot := t.TempDir(), t.TempDir()
		writeSDLCFile(t, contentRoot, "config.toml", guardrailGuardDisk)

		_, err := setupWriteSections(contentRoot, stateRoot, SetupWriteSectionsIn{SectionsJSON: call})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) || !strings.Contains(de.Msg, "would remove guardrails [a b]") {
			t.Fatalf("err = %v, want the guardrail refusal", err)
		}
	})
	t.Run("ids under stateRoot only do not refuse the call", func(t *testing.T) {
		contentRoot, stateRoot := t.TempDir(), t.TempDir()
		statePath := writeSDLCFile(t, stateRoot, "config.toml", guardrailGuardDisk)

		out, err := setupWriteSections(contentRoot, stateRoot, SetupWriteSectionsIn{SectionsJSON: call})
		if err != nil || !out.OK {
			t.Fatalf("out = %+v, err = %v, want ok", out, err)
		}
		if got, _ := os.ReadFile(statePath); string(got) != guardrailGuardDisk {
			t.Errorf("config.toml under stateRoot changed:\n%s", got)
		}
		if got, _ := os.ReadFile(filepath.Join(contentRoot, ".sdlc-v2", "config.toml")); !strings.Contains(string(got), "[plan.guardrails.x]") {
			t.Errorf("config.toml under contentRoot = %q, want the new id", got)
		}
	})
}

// TestSetupWriteSections_WholeTableWriteKeepsTemplate pins that a whole-table
// guardrail write that keeps every id of the real config template keeps every
// comment line and every id, and adds the new id.
func TestSetupWriteSections_WholeTableWriteKeepsTemplate(t *testing.T) {
	var tmpl map[string]any
	if err := fsx.DecodeTOML([]byte(configTemplate), &tmpl); err != nil {
		t.Fatal(err)
	}
	plan, _ := tmpl["plan"].(map[string]any)
	guardrails, _ := plan["guardrails"].(map[string]any)
	if len(guardrails) == 0 {
		t.Fatal("the config template has no plan guardrails")
	}
	value := map[string]any{"zz-new": map[string]any{"severity": "warning", "description": "d"}}
	for id, entry := range guardrails {
		value[id] = entry
	}
	call, err := json.Marshal(map[string]any{"plan.guardrails": value})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := writeSDLCFile(t, dir, "config.toml", configTemplate)

	out, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: string(call)})
	if err != nil || !out.OK {
		t.Fatalf("out = %+v, err = %v, want ok", out, err)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings = %q, want none (no full rewrite)", out.Warnings)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(configTemplate, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.Contains(string(got), line) {
			t.Errorf("comment line lost: %q", line)
		}
	}
	for id := range value {
		if !strings.Contains(string(got), "[plan.guardrails."+id+"]") {
			t.Errorf("config.toml missing guardrail %q", id)
		}
	}
}

// TestGuardrailIDsOfMatchConfigDecoder pins that guardrailIDsOf returns the
// ids that the decoder of config.toml gives: the sorted, unique, non-empty
// string id of each table entry in config.ReadSection(dir, "plan")["guardrails"].
func TestGuardrailIDsOfMatchConfigDecoder(t *testing.T) {
	tests := []struct {
		name string
		disk string
	}{
		{"named tables", "[plan.guardrails.b]\nseverity = \"error\"\n\n[plan.guardrails.a]\nseverity = \"warning\"\n"},
		{"array of tables", guardrailGuardArrayDisk},
		{"array of tables with an entry that has no id", "[[plan.guardrails]]\nid = \"a\"\n\n[[plan.guardrails]]\nseverity = \"warning\"\n"},
		{"named tables with a scalar key", "[plan.guardrails]\nscalar = 1\n\n[plan.guardrails.b]\nseverity = \"error\"\n"},
		{"array of tables with a duplicate id", "[[plan.guardrails]]\nid = \"a\"\n\n[[plan.guardrails]]\nid = \"a\"\nseverity = \"error\"\n"},
		{"array with a non-table, an empty id and a number id", "[plan]\nguardrails = [{ id = \"a\" }, \"junk\", { id = \"\" }, { id = 1 }, { id = \"b\" }]\n"},
		{"guardrails is a string", "[plan]\nguardrails = \"x\"\n"},
		{"no guardrails", "[plan]\nx = 1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeSDLCFile(t, dir, "config.toml", tt.disk)

			plan, err := config.ReadSection(dir, "plan")
			if err != nil {
				t.Fatalf("config.ReadSection: %v", err)
			}
			entries, _ := plan["guardrails"].([]any)
			want := []string{}
			for _, entry := range entries {
				if m, ok := entry.(map[string]any); ok {
					if id, ok := m["id"].(string); ok && id != "" {
						want = append(want, id)
					}
				}
			}
			slices.Sort(want)
			want = slices.Compact(want)

			var raw map[string]any
			if err := fsx.ReadTOML(path, &raw); err != nil {
				t.Fatal(err)
			}
			if got := guardrailIDsOf(sectionGuardrails(raw, "plan")); !slices.Equal(got, want) {
				t.Errorf("guardrailIDsOf = %q, the decoder gives %q", got, want)
			}
		})
	}
}

// TestToolErrorSites_SetupWriteGuardrailGuard covers the four error sites of
// the guardrail check: the stat error, the read error, invalid TOML and a
// config.toml over the size limit. Each returns the right error class with a
// Suggestion and writes no byte.
func TestToolErrorSites_SetupWriteGuardrailGuard(t *testing.T) {
	const call = `{"plan.guardrails":{"a":{"severity":"error"}}}`
	toolErrSiteRun(t, []toolErrSiteCase{
		{
			name:  "stat error",
			class: toolErrInfra,
			run: func(t *testing.T) ([]string, error) {
				dir := t.TempDir()
				toolErrSiteBlock(t, filepath.Join(dir, ".sdlc-v2"))
				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: call})
				return []string{"config.toml", "Nothing was written"}, err
			},
		},
		{
			name:  "read error",
			class: toolErrInfra,
			run: func(t *testing.T) ([]string, error) {
				dir := t.TempDir()
				toolErrSiteDir(t, filepath.Join(dir, ".sdlc-v2", "config.toml"))
				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: call})
				return []string{"config.toml", "Nothing was written"}, err
			},
		},
		{
			name:  "invalid TOML",
			class: toolErrData,
			run: func(t *testing.T) ([]string, error) {
				dir := t.TempDir()
				const bad = "[plan.guardrails\nseverity = \n"
				path := writeSDLCFile(t, dir, "config.toml", bad)
				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: call})
				if got, readErr := os.ReadFile(path); readErr != nil || string(got) != bad {
					t.Errorf("config.toml changed after the error (read err %v):\n%s", readErr, got)
				}
				return []string{"Fix the TOML syntax", "config.toml", "Nothing was written"}, err
			},
		},
		{
			name:  "invalid TOML on a one-id key",
			class: toolErrData,
			run: func(t *testing.T) ([]string, error) {
				dir := t.TempDir()
				writeSDLCFile(t, dir, "config.toml", "[plan.guardrails\nseverity = \n")
				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: `{"plan.guardrails.a":{"severity":"error"}}`})
				return []string{"Fix the TOML syntax", "Nothing was written"}, err
			},
		},
		{
			name:  "over the size limit",
			class: toolErrData,
			run: func(t *testing.T) ([]string, error) {
				dir := t.TempDir()
				big := strings.Repeat("#", maxCheckedFileBytes+1)
				path := writeSDLCFile(t, dir, "config.toml", big)
				_, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: call})
				wantMsg := fmt.Sprintf("is %d bytes, over the %d byte limit", maxCheckedFileBytes+1, maxCheckedFileBytes)
				if err == nil || !strings.Contains(err.Error(), wantMsg) {
					t.Errorf("error = %v, want it to hold %q", err, wantMsg)
				}
				if got, readErr := os.ReadFile(path); readErr != nil || len(got) != len(big) {
					t.Errorf("config.toml changed after the error (read err %v, %d bytes)", readErr, len(got))
				}
				return []string{fmt.Sprintf("Reduce %s to %d bytes or less", path, maxCheckedFileBytes), "Nothing was written"}, err
			},
		},
	})

	t.Run("at the size limit the check reads the file", func(t *testing.T) {
		dir := t.TempDir()
		writeSDLCFile(t, dir, "config.toml", strings.Repeat("#", maxCheckedFileBytes))
		if _, err := setupWriteSections(dir, dir, SetupWriteSectionsIn{SectionsJSON: call}); err != nil {
			t.Errorf("setupWriteSections at the limit: %v, want no error", err)
		}
	})
}

// TestSetupWriteSections_RefusesBadValue verifies that a bad new value of a
// form field fails the call with a DomainError that names each field, before
// any write, and that each failed read of the target file stops the call.
func TestSetupWriteSections_RefusesBadValue(t *testing.T) {
	t.Run("bad values", func(t *testing.T) {
		root := t.TempDir()
		localBefore := "# keep\n[ship]\ndraft = false\n"
		configBefore := "# keep\n[version]\nmethod = \"push\"\n"
		localPath := writeSDLCFile(t, root, "local.toml", localBefore)
		configPath := writeSDLCFile(t, root, "config.toml", configBefore)

		_, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"ship":{"draft":"yes"},"review":{"scope":"everything"},"version":{"tag.enabled":"no"},"plan.tasks":{"contractShape":"x"}}`,
		})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
		}
		// The errors are sorted by path, not by the order of the keys.
		wantMsg := `setup_write_sections: 4 field values are refused. ` +
			`plan.tasks.contractShape: "x" is not an option. Options: full, minimal, none. ` +
			`review.scope: "everything" is not an option. Options: all, committed, staged, working, worktree. ` +
			`ship.draft: true or false is required, got "yes". ` +
			`version.tag.enabled: true or false is required, got "no".`
		if de.Msg != wantMsg {
			t.Errorf("Msg =\n%s\nwant\n%s", de.Msg, wantMsg)
		}
		if want := "Correct each named field, then call setup_write_sections again. Nothing was written."; de.Suggestion != want {
			t.Errorf("Suggestion = %q, want %q", de.Suggestion, want)
		}
		for path, before := range map[string]string{localPath: localBefore, configPath: configBefore} {
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != before {
				t.Errorf("%s changed:\n%s", path, got)
			}
		}
		if _, err := os.Stat(filepath.Join(root, ".github")); !os.IsNotExist(err) {
			t.Errorf("scaffold ran for a refused call (stat err: %v)", err)
		}
	})

	t.Run("target user reads the user file", func(t *testing.T) {
		root := t.TempDir()
		userPath := filepath.Join(t.TempDir(), "user.toml")
		userBefore := "[ship]\nbump = \"rc\"\n"
		if err := os.WriteFile(userPath, []byte(userBefore), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv(config.UserConfigPathEnv, userPath)
		// local.toml holds the label too, but target user checks the user file.
		writeSDLCFile(t, root, "local.toml", "[ship]\nbump = \"beta\"\n")
		_, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: `{"ship":{"bump":"beta"}}`, Target: "user"})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) || !strings.Contains(de.Msg, `ship.bump: "beta" is not an option.`) {
			t.Fatalf("err = %v, want the refusal of ship.bump", err)
		}
		if got, _ := os.ReadFile(userPath); string(got) != userBefore {
			t.Errorf("user file changed:\n%s", got)
		}
	})

	t.Run("read failures", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(t *testing.T, root string) string // returns the path that the error names
			kind  string                                 // "data" or "infra"
			// want returns the Msg and the Suggestion for path. cause is the
			// Cause of the error, for the part of a Msg that the OS or the
			// TOML decoder writes.
			want func(path string, cause error) (msg, suggestion string)
		}{
			{
				name: "not valid TOML",
				setup: func(t *testing.T, root string) string {
					return writeSDLCFile(t, root, "local.toml", "[ship\n")
				},
				kind: "data",
				want: func(path string, cause error) (string, string) {
					return fmt.Sprintf("setup_write_sections: %s is not valid TOML: %s", path, cause.Error()),
						"Fix the TOML syntax of " + path + " by hand, then retry. Nothing was written."
				},
			},
			{
				name: "over the size limit",
				setup: func(t *testing.T, root string) string {
					path := writeSDLCFile(t, root, "local.toml", "")
					writeSizedTOML(t, path, maxCheckedFileBytes+1)
					return path
				},
				kind: "data",
				want: func(path string, _ error) (string, string) {
					return fmt.Sprintf("setup_write_sections: %s is %d bytes, over the %d byte limit of the setup value check", path, maxCheckedFileBytes+1, maxCheckedFileBytes),
						fmt.Sprintf("Reduce %s to %d bytes or less, then retry. Nothing was written.", path, maxCheckedFileBytes)
				},
			},
			{
				name: "a directory",
				setup: func(t *testing.T, root string) string {
					path := filepath.Join(root, ".sdlc-v2", "local.toml")
					if err := os.MkdirAll(path, 0o755); err != nil {
						t.Fatal(err)
					}
					return path
				},
				kind: "infra",
				want: func(path string, cause error) (string, string) {
					return "setup_write_sections: read " + path + ": " + cause.Error(),
						"Check that " + path + " is a readable file, then retry. Nothing was written."
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				path := tc.setup(t, root)
				_, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: `{"ship":{"draft":true}}`})
				var (
					kind, msg, suggestion string
					cause                 error
				)
				var de *mcpserver.DataError
				var ie *mcpserver.InfraError
				switch {
				case errors.As(err, &de):
					kind, msg, suggestion, cause = "data", de.Msg, de.Suggestion, de.Cause
				case errors.As(err, &ie):
					kind, msg, suggestion, cause = "infra", ie.Msg, ie.Suggestion, ie.Cause
				}
				if kind != tc.kind {
					t.Fatalf("err = %T %v, want a %s error", err, err, tc.kind)
				}
				if tc.kind == "infra" && cause == nil {
					t.Fatal("Cause = nil, want the read error")
				}
				if tc.name == "not valid TOML" && !errors.Is(err, fsx.ErrParse) {
					t.Errorf("err %v does not wrap fsx.ErrParse", err)
				}
				wantMsg, wantSuggestion := tc.want(path, cause)
				if msg != wantMsg {
					t.Errorf("Msg =\n%s\nwant\n%s", msg, wantMsg)
				}
				if suggestion != wantSuggestion {
					t.Errorf("Suggestion = %q, want %q", suggestion, wantSuggestion)
				}
			})
		}
	})

	t.Run("registered tool renders the refusal", func(t *testing.T) {
		dir := t.TempDir()
		res, text := callRegisteredSetupWriteSectionsIn(t, dir, `{"ship":{"draft":"yes"}}`)
		if !res.IsError {
			t.Fatalf("IsError = false, want a refused call:\n%s", text)
		}
		for _, want := range []string{
			`setup_write_sections: 1 field value is refused. ship.draft: true or false is required, got "yes".`,
			"Correct each named field, then call setup_write_sections again. Nothing was written.",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("rendered error does not hold %q:\n%s", want, text)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".sdlc-v2", "local.toml")); !os.IsNotExist(err) {
			t.Errorf("local.toml exists after a refused call (stat err: %v)", err)
		}
	})

	t.Run("stored section not a table counts as empty", func(t *testing.T) {
		root := t.TempDir()
		writeSDLCFile(t, root, "local.toml", "ship = \"x\"\n")
		out, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: `{"ship":{"draft":true}}`})
		if err != nil || !out.OK {
			t.Fatalf("got %+v, %v; want a write", out, err)
		}
		_, err = setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: `{"ship":{"bump":"x"}}`})
		if err == nil || !strings.Contains(err.Error(), "ship.bump") {
			t.Errorf("err = %v, want the refusal of ship.bump", err)
		}
	})
}

// TestSetupWriteSections_KeepsFileValue verifies that a value equal to the
// value that the target file holds passes, even when the check refuses the
// same value as a new value.
func TestSetupWriteSections_KeepsFileValue(t *testing.T) {
	root := t.TempDir()
	localPath := writeSDLCFile(t, root, "local.toml", "[ship]\nbump = \"rc\"\nrebase = true\n")
	writeSDLCFile(t, root, "config.toml", "[version.versionFile]\nfileType = \"\"\n")

	out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
		SectionsJSON: `{"ship":{"bump":"rc","rebase":true,"draft":true},"version":{"versionFile.fileType":"","tag.prefix":"v"}}`,
	})
	if err != nil {
		t.Fatalf("setupWriteSections: %v", err)
	}
	if !out.OK || !slices.Contains(out.Written, "ship") || !slices.Contains(out.Written, "version") {
		t.Fatalf("got %+v, want ship and version written", out)
	}
	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`bump = "rc"`, "rebase = true", "draft = true"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("local.toml misses %q:\n%s", want, got)
		}
	}

	// The same values in an empty repo are new values: the check refuses them.
	_, err = setupWriteSections(t.TempDir(), t.TempDir(), SetupWriteSectionsIn{
		SectionsJSON: `{"ship":{"bump":"rc","rebase":true},"version":{"versionFile.fileType":""}}`,
	})
	for _, want := range []string{"3 field values are refused", "ship.bump", "ship.rebase", "version.versionFile.fileType"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to hold %q", err, want)
		}
	}
}

// TestSetupWriteSections_TemplateValuesPass verifies that the values of both
// shipped config templates, sent as new values to an empty repo, pass the
// check. The placeholder fileType = "" is the one value the check refuses.
func TestSetupWriteSections_TemplateValuesPass(t *testing.T) {
	sections := map[string]map[string]any{}
	for name, tmpl := range map[string]string{"config.toml": version.ConfigTemplate, "local.toml": version.LocalTemplate} {
		var doc map[string]any
		if err := fsx.DecodeTOML([]byte(tmpl), &doc); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		for key, value := range doc {
			table, ok := value.(map[string]any)
			if !ok {
				t.Fatalf("%s: top-level key %q is not a table", name, key)
			}
			sections[key] = table
		}
	}
	data, err := json.Marshal(sections)
	if err != nil {
		t.Fatal(err)
	}

	_, err = setupWriteSections(t.TempDir(), t.TempDir(), SetupWriteSectionsIn{SectionsJSON: string(data)})
	want := `setup_write_sections: 1 field value is refused. version.versionFile.fileType: "" is not an option.`
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v, want only the refusal of the fileType placeholder", err)
	}

	versionFile := sections["version"]["versionFile"].(map[string]any)
	delete(versionFile, "fileType")
	data, err = json.Marshal(sections)
	if err != nil {
		t.Fatal(err)
	}
	errs, err := checkSetupValues(sections, func(string) (map[string]any, error) { return map[string]any{}, nil })
	if err != nil || len(errs) != 0 {
		t.Fatalf("check of the template values without fileType: %v, %v; want no refusal", errs, err)
	}
	root := t.TempDir()
	out, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: string(data)})
	if err != nil || !out.OK {
		t.Fatalf("write of the template values without fileType: %+v, %v; want a write", out, err)
	}
}

// TestSetupWriteSections_ValueLimitsMatchConstants verifies that the tool
// description and the sectionsJson field description state the three value
// limits of the check as the constants hold them. The field description is a
// struct tag literal, so a change of a constant must fail this test.
func TestSetupWriteSections_ValueLimitsMatchConstants(t *testing.T) {
	textBytes := strconv.Itoa(maxSetupTextBytes)
	listItems := strconv.Itoa(maxSetupListItems)
	number := strconv.Itoa(maxSetupNumber)

	desc := registeredToolDescription(t, RegisterSetupWriteTools, "setup_write_sections")
	for _, want := range []string{
		"(a field with no max accepts at most " + number + ")",
		"a text has at most " + textBytes + " bytes",
		"a list has at most " + listItems + " text entries",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("tool description does not hold %q", want)
		}
	}

	field, ok := reflect.TypeOf(SetupWriteSectionsIn{}).FieldByName("SectionsJSON")
	if !ok {
		t.Fatal("SetupWriteSectionsIn has no SectionsJSON field")
	}
	tag := field.Tag.Get("jsonschema_description")
	for _, want := range []string{
		"(at most " + number + " with no max)",
		"a text field takes a text of at most " + textBytes + " bytes",
		"a list field takes at most " + listItems + " text entries of at most " + textBytes + " bytes each",
	} {
		if !strings.Contains(tag, want) {
			t.Errorf("SectionsJSON jsonschema_description does not hold %q", want)
		}
	}
}

// TestSetupWriteSections_RateTextStoredAsNumber verifies that a decimal text
// of a drift rate field is written to local.toml as a TOML number, and that a
// rate out of range is refused before any write.
func TestSetupWriteSections_RateTextStoredAsNumber(t *testing.T) {
	cases := []struct {
		name     string
		sections string
		wantLine string
		key      string
		want     float64
	}{
		{name: "nested", sections: `{"automation":{"drift":{"maxErrorRate":"0.25"}}}`, wantLine: "maxErrorRate = 0.25", key: "maxErrorRate", want: 0.25},
		{name: "dotted with spaces", sections: `{"automation":{"drift.maxWarningRate":" 0.5 "}}`, wantLine: "maxWarningRate = 0.5", key: "maxWarningRate", want: 0.5},
		{name: "key is the drift table", sections: `{"automation.drift":{"maxErrorRate":"0.1"}}`, wantLine: "maxErrorRate = 0.1", key: "maxErrorRate", want: 0.1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			out, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: tc.sections})
			if err != nil || !out.OK {
				t.Fatalf("setupWriteSections: %+v, %v; want a write", out, err)
			}
			path := filepath.Join(root, ".sdlc-v2", "local.toml")
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got), tc.wantLine+"\n") {
				t.Errorf("local.toml misses the line %q:\n%s", tc.wantLine, got)
			}
			if strings.Contains(string(got), `"`+strings.TrimSpace(strings.SplitN(tc.wantLine, "=", 2)[1])) {
				t.Errorf("local.toml holds the rate as a quoted text:\n%s", got)
			}
			var doc map[string]any
			if err := fsx.ReadTOML(path, &doc); err != nil {
				t.Fatal(err)
			}
			drift, _ := doc["automation"].(map[string]any)["drift"].(map[string]any)
			if v, ok := drift[tc.key].(float64); !ok || v != tc.want {
				t.Errorf("automation.drift.%s = %#v, want the number %v", tc.key, drift[tc.key], tc.want)
			}
		})
	}

	t.Run("out of range text is refused", func(t *testing.T) {
		root := t.TempDir()
		_, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: `{"automation":{"drift":{"maxErrorRate":"1.5","maxWarningRate":"banana"}}}`})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *mcpserver.DomainError", err, err)
		}
		wantMsg := `setup_write_sections: 2 field values are refused. ` +
			`automation.drift.maxErrorRate: a number from 0 to 1 is required, got 1.5. ` +
			`automation.drift.maxWarningRate: a number from 0 to 1 is required, got "banana".`
		if de.Msg != wantMsg {
			t.Errorf("Msg =\n%s\nwant\n%s", de.Msg, wantMsg)
		}
		if _, err := os.Stat(filepath.Join(root, ".sdlc-v2", "local.toml")); !os.IsNotExist(err) {
			t.Errorf("local.toml exists after a refused call (stat err: %v)", err)
		}
	})
}

// TestSetupWriteSections_PRReleaseIntentKeepsPRKeys writes [pr] releaseIntent
// the way the setup skill does for the pr-release section: the payload of the
// "pr" path carries every stored [pr] key that the run did not set (the
// write of a top-level section replaces the whole table). The other [pr]
// keys, the [pr.labels] table and the comment lines must survive.
func TestSetupWriteSections_PRReleaseIntentKeepsPRKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".sdlc-v2", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "# team config\n[pr]\n# PR title rule\ntitlePattern = \"^(feat|fix): .+\"\n\n[pr.labels]\nmode = \"off\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	res, text := callRegisteredSetupWriteSectionsIn(t, dir,
		`{"pr":{"titlePattern":"^(feat|fix): .+","labels":{"mode":"off"},"releaseIntent":"off"}}`)
	if res.IsError {
		t.Fatalf("expected success, got tool error:\n%s", text)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pr, readErr := config.ReadSection(dir, "pr")
	if readErr != nil {
		t.Fatalf("read [pr] after the write: %v\n%s", readErr, got)
	}
	if pr["releaseIntent"] != "off" || pr["titlePattern"] != "^(feat|fix): .+" {
		t.Errorf("[pr] = %v, want releaseIntent off and titlePattern kept\n%s", pr, got)
	}
	if labels, _ := pr["labels"].(map[string]any); labels["mode"] != "off" {
		t.Errorf("[pr.labels] = %v, want mode off kept\n%s", pr["labels"], got)
	}
	for _, line := range []string{"# team config", "# PR title rule"} {
		if !strings.Contains(string(got), line) {
			t.Errorf("comment line %q lost:\n%s", line, got)
		}
	}
}

// ---------------------------------------------------------------------------
// Ignore rule for the item directory
// ---------------------------------------------------------------------------

const (
	itemsOldGitignoreBlock = "# >>> sdlc-v2 managed (do not edit) \u2014 selective ignores\n" +
		"*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n" +
		"# <<< sdlc-v2 managed\n"
	itemsNewGitignoreBlock = "# >>> sdlc-v2 managed (do not edit) \u2014 selective ignores\n" +
		"*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n!items/\n!items/**\n" +
		"# <<< sdlc-v2 managed\n"
)

// TestSetupInit_ItemsRuleUpgradesOldBlock: setup on a repository with the old
// block writes the new block, keeps the user lines outside the block, and a
// second run changes nothing.
func TestSetupInit_ItemsRuleUpgradesOldBlock(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, paths.DataDir)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	giPath := filepath.Join(dataDir, ".gitignore")
	if err := os.WriteFile(giPath, []byte("# user line\nscratch-*.txt\n"+itemsOldGitignoreBlock), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := setupInit(root, SetupInitIn{}); err != nil {
		t.Fatalf("setupInit (first): %v", err)
	}
	first, err := os.ReadFile(giPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "# user line\nscratch-*.txt\n" + itemsNewGitignoreBlock
	if string(first) != want {
		t.Errorf(".gitignore after first run:\n%s\nwant:\n%s", first, want)
	}

	out, err := setupInit(root, SetupInitIn{})
	if err != nil {
		t.Fatalf("setupInit (second): %v", err)
	}
	second, err := os.ReadFile(giPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Errorf("second run changed .gitignore:\n%s", second)
	}
	if slices.Contains(out.Changed, paths.DataDir+"/.gitignore") {
		t.Errorf("second run reported .gitignore as changed: %v", out.Changed)
	}
}

// TestFindStrayStateEntries_AcceptsItemDirectory: the stray-state check of the
// worktree validator accepts the item directory in a linked worktree.
func TestFindStrayStateEntries_AcceptsItemDirectory(t *testing.T) {
	mainRoot := t.TempDir()
	activeRoot := t.TempDir()

	itemsDir := filepath.Join(activeRoot, paths.DataDir, paths.ItemsSubdir)
	if err := os.MkdirAll(itemsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(itemsDir, "x.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	findings, err := findStrayStateEntries(mainRoot, activeRoot)
	if err != nil {
		t.Fatalf("findStrayStateEntries: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no findings for the item directory, got %+v", findings)
	}
}

const releaseCommitPairMsg = "setup_write_sections: 1 field value is refused. version.versionFile.releaseCommit: needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false"

// TestSetupWriteSections_ReleaseCommitPair verifies the pair rule of
// versionFile.releaseCommit: refused with a switch false or absent (nothing
// written), written with both switches true, and dropped when omitted.
func TestSetupWriteSections_ReleaseCommitPair(t *testing.T) {
	cfgPath := func(root string) string { return filepath.Join(root, ".sdlc-v2", "config.toml") }

	for name, sections := range map[string]string{
		"tag switch false":    `{"version":{"tag.enabled":false,"versionFile.enabled":true,"versionFile.releaseCommit":true}}`,
		"file switch false":   `{"version":{"tag.enabled":true,"versionFile.enabled":false,"versionFile.releaseCommit":true}}`,
		"switches absent":     `{"version":{"versionFile.releaseCommit":true}}`,
		"nested form refused": `{"version":{"tag":{"enabled":false},"versionFile":{"enabled":true,"releaseCommit":true}}}`,
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			root := t.TempDir()
			_, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: sections})
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("err = %v, want *mcpserver.DomainError", err)
			}
			if de.Msg != releaseCommitPairMsg {
				t.Errorf("Msg =\n%s\nwant\n%s", de.Msg, releaseCommitPairMsg)
			}
			if de.Suggestion != "Correct each named field, then call setup_write_sections again. Nothing was written." {
				t.Errorf("Suggestion = %q", de.Suggestion)
			}
			if _, statErr := os.Stat(cfgPath(root)); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("config.toml exists after a refused write: %v", statErr)
			}
		})
	}

	t.Run("a string is refused by the boolean check", func(t *testing.T) {
		root := t.TempDir()
		_, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"version":{"tag.enabled":true,"versionFile.enabled":true,"versionFile.releaseCommit":"true"}}`,
		})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) || !strings.Contains(de.Msg, "version.versionFile.releaseCommit: true or false is required") {
			t.Fatalf("err = %v, want the boolean refusal", err)
		}
		if strings.Contains(de.Msg, "needs version.versionFile.enabled") {
			t.Errorf("Msg names the pair rule for a string value: %s", de.Msg)
		}
	})

	t.Run("a version.versionFile key reads the tag switch from config.toml", func(t *testing.T) {
		root := t.TempDir()
		if _, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"version":{"tag.enabled":true,"versionFile.enabled":true}}`,
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"version.versionFile":{"enabled":true,"releaseCommit":true}}`,
		})
		if err != nil || !out.OK {
			t.Fatalf("write = %+v, %v; want it written", out, err)
		}
	})

	t.Run("written with both switches true, and written again", func(t *testing.T) {
		root := t.TempDir()
		sections := `{"version":{"tag.enabled":true,"versionFile.enabled":true,"versionFile.releaseCommit":true}}`
		for i := 0; i < 2; i++ {
			out, err := setupWriteSections(root, root, SetupWriteSectionsIn{SectionsJSON: sections})
			if err != nil || !out.OK {
				t.Fatalf("write %d = %+v, %v", i, out, err)
			}
			cfg, err := config.Read(root)
			if err != nil {
				t.Fatalf("write %d: config.Read: %v", i, err)
			}
			if cfg.Version == nil || !cfg.Version.VersionFile.ReleaseCommit {
				t.Errorf("write %d: releaseCommit = false, want true", i)
			}
		}
	})

	t.Run("omitting releaseCommit leaves the key out and the config loads false", func(t *testing.T) {
		root := t.TempDir()
		// Seed releaseCommit = true so the omitting write has a key to drop.
		seed, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"version":{"tag.enabled":true,"versionFile.enabled":true,"versionFile.releaseCommit":true}}`,
		})
		if err != nil || !seed.OK {
			t.Fatalf("seed = %+v, %v", seed, err)
		}
		out, err := setupWriteSections(root, root, SetupWriteSectionsIn{
			SectionsJSON: `{"version":{"tag.enabled":true,"versionFile.enabled":true}}`,
		})
		if err != nil || !out.OK {
			t.Fatalf("write = %+v, %v", out, err)
		}
		raw, err := os.ReadFile(cfgPath(root))
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(`(?m)^\s*releaseCommit\s*=`).Match(raw) {
			t.Errorf("config.toml holds a releaseCommit key:\n%s", raw)
		}
		cfg, err := config.Read(root)
		if err != nil {
			t.Fatalf("config.Read: %v", err)
		}
		if cfg.Version != nil && cfg.Version.VersionFile.ReleaseCommit {
			t.Error("releaseCommit = true, want false")
		}
	})
}
