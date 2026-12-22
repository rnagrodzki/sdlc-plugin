package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/commstyle"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
)

// ---------------------------------------------------------------------------
// Test helpers
//
// worktree.MainRoot/ActiveRoot (called directly by several session-start
// phases, with no directory-override parameter available outside their own
// package — see internal/worktree/worktree.go) always resolve against the
// process's current working directory. Exercising those phases therefore
// requires actually chdir-ing the test process into a fixture git repo, the
// same way internal/worktree/worktree_test.go builds its own git fixtures
// (runGit/realPath helpers duplicated here since they're unexported in that
// package).
// ---------------------------------------------------------------------------

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("could not resolve symlinks for %s: %v", path, err)
	}
	return resolved
}

// chdir switches the process's cwd to dir for the test's duration, restoring
// the original directory on cleanup.
func chdir(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir(%s): %v", dir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(orig)
	})
}

// gitFixture creates a fresh single-worktree git repo with one commit on
// branch, chdirs the test process into it, and returns its (symlink-
// resolved) real path.
func gitFixture(t *testing.T, branch string) string {
	t.Helper()
	dir := realPath(t, t.TempDir())
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "checkout", "-q", "-b", branch)
	runGit(t, dir, "-c", "user.email=hooks-test@example.com", "-c", "user.name=hooks-test", "commit", "--allow-empty", "-q", "-m", "init")
	chdir(t, dir)
	return dir
}

func assertLines(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d\ngot:  %q\nwant: %q", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// ---------------------------------------------------------------------------
// Run dispatch (hooks.go)
// ---------------------------------------------------------------------------

func TestRun_UnknownHook(t *testing.T) {
	var out bytes.Buffer
	code := Run("does-not-exist", strings.NewReader(""), &out)
	if code != 0 {
		t.Errorf("Run(unknown) exit code = %d, want 0", code)
	}
	if out.Len() != 0 {
		t.Errorf("Run(unknown) wrote stdout output: %q, want none", out.String())
	}
}

// TestRun_RegistryContainsExactlyKnownHooks is a closed-set check: the
// registry holds exactly the 16 hook names in want, no more and no fewer. A
// new or removed hook needs an update to this list.
func TestRun_RegistryContainsExactlyKnownHooks(t *testing.T) {
	want := []string{
		"session-start", "block-askuserquestion-auto", "pipeline-continue", "post-tool-validate",
		"pre-compact-save", "stop-state-save", "stop-plan-integrity", "stop-pipeline-continue",
		"record-mcp-invocation", "wave-liveness", "record-user-input", "record-user-answer",
		"record-permission-wait", "close-permission-wait", "close-session-waits",
		"record-skill-usage",
	}
	if len(registry) != len(want) {
		t.Fatalf("registry has %d entries, want exactly %d: %v", len(registry), len(want), registryKeys())
	}
	for _, name := range want {
		if _, ok := registry[name]; !ok {
			t.Errorf("registry missing %q key: %v", name, registryKeys())
		}
	}
}

func registryKeys() []string {
	keys := make([]string, 0, len(registry))
	for k := range registry {
		keys = append(keys, k)
	}
	return keys
}

func TestRun_SessionStart_NoStdin(t *testing.T) {
	// Isolate cwd and HOME from any real repo/plugin/config so the run is
	// deterministic and doesn't walk the real tester's ~/.claude/plugins.
	chdir(t, realPath(t, t.TempDir()))
	t.Setenv("HOME", realPath(t, t.TempDir()))

	var out bytes.Buffer
	code := Run("session-start", strings.NewReader(""), &out)
	if code != 0 {
		t.Errorf("Run(session-start) exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "Plan mode routing:") {
		t.Errorf("Run(session-start) output missing plan-mode-routing line:\n%s", out.String())
	}
}

// TestReadEvent exercises hooks.go's readEvent directly: the JSON-unmarshal
// success and failure paths, source defaulting, and session_id extraction
// into HookCtx. Run() and sessionStart() both build on this function but
// never expose its intermediate result, so its own success/failure/edge
// cases are only directly observable here.
func TestReadEvent(t *testing.T) {
	cases := []struct {
		name       string
		stdin      io.Reader
		wantSource string
		wantRaw    bool
		wantSID    string
	}{
		{"nil stdin", nil, "startup", false, ""},
		{"empty stdin", strings.NewReader(""), "startup", false, ""},
		{"unparseable json", strings.NewReader("{not valid json"), "startup", false, ""},
		{"top-level json array, not an object", strings.NewReader(`["a","b"]`), "startup", false, ""},
		{"valid json, no source field", strings.NewReader(`{"session_id":"sess-1"}`), "startup", true, "sess-1"},
		{"valid json, explicit source", strings.NewReader(`{"source":"resume","session_id":"sess-2"}`), "resume", true, "sess-2"},
		{"valid json, empty source string defaults", strings.NewReader(`{"source":""}`), "startup", true, ""},
		{"valid json, non-string session_id ignored", strings.NewReader(`{"source":"compact","session_id":42}`), "compact", true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, event := readEvent(c.stdin)
			if event.Source != c.wantSource {
				t.Errorf("Source = %q, want %q", event.Source, c.wantSource)
			}
			if (event.Raw != nil) != c.wantRaw {
				t.Errorf("Raw != nil = %v, want %v", event.Raw != nil, c.wantRaw)
			}
			if ctx.SessionID != c.wantSID {
				t.Errorf("SessionID = %q, want %q", ctx.SessionID, c.wantSID)
			}
		})
	}
}

// TestReadEvent_ToolNameAndToolResponse is Task 10's own readEvent case:
// tool_name and tool_response must be read from the envelope's TOP LEVEL
// (never reached for inside tool_input), and both must degrade to their zero
// value (""/nil) rather than error when absent or the wrong JSON type.
func TestReadEvent_ToolNameAndToolResponse(t *testing.T) {
	cases := []struct {
		name         string
		stdin        io.Reader
		wantToolName string
		wantToolResp map[string]any
	}{
		{
			name:         "tool_name and tool_response present",
			stdin:        strings.NewReader(`{"tool_name":"Bash","tool_response":{"stdout":"ok","stderr":""}}`),
			wantToolName: "Bash",
			wantToolResp: map[string]any{"stdout": "ok", "stderr": ""},
		},
		{
			name:         "mcp tool_name",
			stdin:        strings.NewReader(`{"tool_name":"mcp__plugin_sdlc_sdlc__execute_state","tool_response":{"ok":true}}`),
			wantToolName: "mcp__plugin_sdlc_sdlc__execute_state",
			wantToolResp: map[string]any{"ok": true},
		},
		{
			name:         "neither field present",
			stdin:        strings.NewReader(`{"source":"startup"}`),
			wantToolName: "",
			wantToolResp: nil,
		},
		{
			name: "tool_name lives inside tool_input only: top-level read must not find it there",
			stdin: strings.NewReader(
				`{"tool_input":{"tool_name":"decoy","command":"echo hi"}}`,
			),
			wantToolName: "",
			wantToolResp: nil,
		},
		{
			name:         "tool_response not an object: left nil, no panic",
			stdin:        strings.NewReader(`{"tool_name":"Bash","tool_response":"not an object"}`),
			wantToolName: "Bash",
			wantToolResp: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, event := readEvent(c.stdin)
			if event.ToolName != c.wantToolName {
				t.Errorf("ToolName = %q, want %q", event.ToolName, c.wantToolName)
			}
			if len(event.ToolResponse) != len(c.wantToolResp) {
				t.Errorf("ToolResponse = %v, want %v", event.ToolResponse, c.wantToolResp)
				return
			}
			for k, v := range c.wantToolResp {
				if event.ToolResponse[k] != v {
					t.Errorf("ToolResponse[%q] = %v, want %v", k, event.ToolResponse[k], v)
				}
			}
		})
	}
}

// TestRun_SessionStart_MalformedStdin is the AC's explicit "(b) unparseable
// stdin" case, exercised through the real Run() entry point rather than
// readEvent directly: malformed JSON must degrade to the same default
// ("startup"-sourced) output as no stdin at all, with exit 0 and no crash —
// readEvent's fail-open contract never returns an error, so no stderr
// diagnostic is expected here (unlike an unknown hook name or a handler
// error, which do log one).
func TestRun_SessionStart_MalformedStdin(t *testing.T) {
	chdir(t, realPath(t, t.TempDir()))
	t.Setenv("HOME", realPath(t, t.TempDir()))

	var out bytes.Buffer
	code := Run("session-start", strings.NewReader("{not valid json"), &out)
	if code != 0 {
		t.Errorf("Run(session-start) with malformed stdin exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "Plan mode routing:") {
		t.Errorf("Run(session-start) with malformed stdin missing default header output:\n%s", out.String())
	}
}

// TestRun_SessionStart_GoldenSources is the AC's literal "golden test:
// fixture stdin -> stdout" methodology, driven through the real Run() entry
// point (not sessionStart or pipelineResumePhase directly) for each of the
// four documented source values. event.Source only affects
// pipelineResumePhase's output (compact gets a "(post-compact)" banner
// variant; startup/clear/resume all share the plain banner), so an
// in-progress execute fixture is used to make that difference
// observable in real stdout bytes produced from real JSON stdin.
func TestRun_SessionStart_GoldenSources(t *testing.T) {
	branch := "feat/golden-sources"
	root := gitFixture(t, branch)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	st, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "completed"},
		map[string]any{"number": float64(2), "status": "in_progress"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	runWithSource := func(source string) string {
		t.Helper()
		stdin := `{"source":"` + source + `","session_id":"sess-golden"}`
		var out bytes.Buffer
		code := Run("session-start", strings.NewReader(stdin), &out)
		if code != 0 {
			t.Fatalf("Run(session-start, source=%s) exit code = %d, want 0", source, code)
		}
		return out.String()
	}

	wantPlain := "Active execution: execute on " + branch + " (wave 1 of 2 complete)"
	wantPostCompact := "Active execution (post-compact): execute on " + branch + " (wave 1 of 2 complete)"

	for _, source := range []string{"startup", "clear", "resume"} {
		out := runWithSource(source)
		if !strings.Contains(out, wantPlain) {
			t.Errorf("Run(session-start, source=%s) missing %q:\ngot:\n%s", source, wantPlain, out)
		}
		if strings.Contains(out, wantPostCompact) {
			t.Errorf("Run(session-start, source=%s) unexpectedly shows post-compact banner:\ngot:\n%s", source, out)
		}
	}

	compactOut := runWithSource("compact")
	if !strings.Contains(compactOut, wantPostCompact) {
		t.Errorf("Run(session-start, source=compact) missing %q:\ngot:\n%s", wantPostCompact, compactOut)
	}
}

// ---------------------------------------------------------------------------
// safeStringsPhase / safeResolvePluginRoot / safeCountSkills (panic recovery)
// ---------------------------------------------------------------------------

func TestSafeStringsPhase_RecoversPanic(t *testing.T) {
	got := safeStringsPhase("boom", func() []string {
		panic("kaboom")
	})
	if got != nil {
		t.Errorf("safeStringsPhase after panic = %v, want nil", got)
	}
}

// ---------------------------------------------------------------------------
// Small pure helpers
// ---------------------------------------------------------------------------

func TestPluralS(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{{1, ""}, {0, "s"}, {2, "s"}, {-1, "s"}}
	for _, c := range cases {
		if got := pluralS(c.n); got != c.want {
			t.Errorf("pluralS(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestCountNonEmptyLines(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"a\nb\nc", 3},
		{"a\n\nb\n", 2},
		{"\n\n", 0},
	}
	for _, c := range cases {
		if got := countNonEmptyLines(c.in); got != c.want {
			t.Errorf("countNonEmptyLines(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestJiraAgeDisplay(t *testing.T) {
	cases := []struct {
		hours float64
		want  string
	}{
		{0.2, "less than 1h ago"},
		{0.99, "less than 1h ago"},
		{1, "1h ago"},
		{5.6, "6h ago"},
		{24, "1 day ago"},
		{49, "2 days ago"},
	}
	for _, c := range cases {
		if got := jiraAgeDisplay(c.hours); got != c.want {
			t.Errorf("jiraAgeDisplay(%v) = %q, want %q", c.hours, got, c.want)
		}
	}
}

func TestFormatNumber(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{{4, "4"}, {4.5, "4.5"}, {0, "0"}}
	for _, c := range cases {
		if got := formatNumber(c.in); got != c.want {
			t.Errorf("formatNumber(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizePresetValue(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"A", "full"},
		{"b", "balanced"},
		{"C", "minimal"},
		{"custom", "custom"},
		{float64(3), "3"},
	}
	for _, c := range cases {
		if got := normalizePresetValue(c.in); got != c.want {
			t.Errorf("normalizePresetValue(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestJsStringify(t *testing.T) {
	if got := jsStringify("minor"); got != "minor" {
		t.Errorf("jsStringify(minor) = %q, want minor", got)
	}
	if got := jsStringify(float64(80)); got != "80" {
		t.Errorf("jsStringify(80) = %q, want 80", got)
	}
	if got := jsStringify(true); got != "true" {
		t.Errorf("jsStringify(true) = %q, want true", got)
	}
}

func TestStageLabel(t *testing.T) {
	mk := func(stage string, done, total int) openspec.OpenspecChangeInfo {
		s := stage
		return openspec.OpenspecChangeInfo{Stage: &s, TasksDone: done, TasksTotal: total}
	}
	cases := []struct {
		name string
		in   openspec.OpenspecChangeInfo
		want string
	}{
		{"spec-in-progress", mk("spec-in-progress", 0, 0), "spec in progress"},
		{"ready-for-plan", mk("ready-for-plan", 0, 5), "ready for implementation (5 tasks)"},
		{"implementation-in-progress", mk("implementation-in-progress", 2, 5), "implementing (2/5 tasks done)"},
		{"tasks-complete", mk("tasks-complete", 5, 5), "tasks complete"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := stageLabel(c.in); got != c.want {
				t.Errorf("stageLabel(%+v) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRecoveryPipelineLines(t *testing.T) {
	t.Run("ship full", func(t *testing.T) {
		rm := map[string]any{
			"pipeline": "ship", "branch": "feat/x",
			"currentStep": "review", "reviewVerdict": "changes-requested",
			"deferredFindings": float64(2),
		}
		assertLines(t, recoveryPipelineLines(rm), []string{
			"  Pipeline: ship on feat/x",
			"  Current step: review",
			"  Review verdict: changes-requested (2 deferred)",
		})
	})

	t.Run("ship minimal", func(t *testing.T) {
		rm := map[string]any{"pipeline": "ship", "branch": "feat/x"}
		assertLines(t, recoveryPipelineLines(rm), []string{"  Pipeline: ship on feat/x"})
	})

	t.Run("execute", func(t *testing.T) {
		rm := map[string]any{
			"pipeline": "execute", "branch": "feat/x",
			"completedWaves": float64(3), "totalWaves": float64(5),
		}
		assertLines(t, recoveryPipelineLines(rm), []string{
			"  Pipeline: execute on feat/x",
			"  Progress: wave 3 of 5 complete",
		})
	})

	t.Run("unknown pipeline", func(t *testing.T) {
		if got := recoveryPipelineLines(map[string]any{"pipeline": "mystery"}); got != nil {
			t.Errorf("recoveryPipelineLines(unknown) = %v, want nil", got)
		}
	})
}

func TestSameWorktree(t *testing.T) {
	// No git repo here: resolveActiveWorktreeSafe falls back to os.Getwd().
	dir := realPath(t, t.TempDir())
	chdir(t, dir)

	t.Run("absent field fails open to true", func(t *testing.T) {
		if !sameWorktree(map[string]any{}) {
			t.Error("sameWorktree with no worktree field = false, want true (fail open)")
		}
	})

	t.Run("matching worktree", func(t *testing.T) {
		cwd, _ := os.Getwd()
		if !sameWorktree(map[string]any{"worktree": cwd}) {
			t.Error("sameWorktree with matching worktree = false, want true")
		}
	})

	t.Run("mismatched worktree", func(t *testing.T) {
		other := realPath(t, t.TempDir())
		if sameWorktree(map[string]any{"worktree": other}) {
			t.Error("sameWorktree with mismatched worktree = true, want false")
		}
	})

	t.Run("nonexistent worktree path fails open to true", func(t *testing.T) {
		if !sameWorktree(map[string]any{"worktree": "/does/not/exist/anywhere"}) {
			t.Error("sameWorktree with unresolvable worktree path = false, want true (fail open)")
		}
	})
}

// ---------------------------------------------------------------------------
// Plugin root resolution
// ---------------------------------------------------------------------------

func TestWalkUpForPluginManifest(t *testing.T) {
	root := realPath(t, t.TempDir())
	manifestDir := filepath.Join(root, ".claude-plugin")
	mustMkdirAll(t, manifestDir)
	mustWriteFile(t, filepath.Join(manifestDir, "plugin.json"), `{"name":"sdlc"}`)

	nested := filepath.Join(root, "a", "b", "c")
	mustMkdirAll(t, nested)

	got, ok := walkUpForPluginManifest(nested)
	if !ok {
		t.Fatal("walkUpForPluginManifest: not found, want found")
	}
	if got != root {
		t.Errorf("walkUpForPluginManifest = %q, want %q", got, root)
	}
}

func TestWalkUpForPluginManifest_NotFound(t *testing.T) {
	dir := realPath(t, t.TempDir())
	if _, ok := walkUpForPluginManifest(dir); ok {
		t.Error("walkUpForPluginManifest found a manifest in an isolated tmp tree; want not found")
	}
}

func TestWalkUpForMarketplacePluginRoot(t *testing.T) {
	root := realPath(t, t.TempDir())
	manifestDir := filepath.Join(root, ".claude-plugin")
	mustMkdirAll(t, manifestDir)
	mustWriteFile(t, filepath.Join(manifestDir, "marketplace.json"), `{"plugins":[{"name":"sdlc","source":"./plugins/sdlc"}]}`)

	pluginRoot := filepath.Join(root, "plugins", "sdlc")
	pluginManifestDir := filepath.Join(pluginRoot, ".claude-plugin")
	mustMkdirAll(t, pluginManifestDir)
	mustWriteFile(t, filepath.Join(pluginManifestDir, "plugin.json"), `{"name":"sdlc"}`)

	nested := filepath.Join(root, "internal", "hooks")
	mustMkdirAll(t, nested)

	got, ok := walkUpForMarketplacePluginRoot(nested, "sdlc")
	if !ok {
		t.Fatal("walkUpForMarketplacePluginRoot: not found, want found")
	}
	if got != pluginRoot {
		t.Errorf("walkUpForMarketplacePluginRoot = %q, want %q", got, pluginRoot)
	}
}

func TestWalkUpForMarketplacePluginRoot_NameMismatch(t *testing.T) {
	root := realPath(t, t.TempDir())
	manifestDir := filepath.Join(root, ".claude-plugin")
	mustMkdirAll(t, manifestDir)
	mustWriteFile(t, filepath.Join(manifestDir, "marketplace.json"), `{"plugins":[{"name":"other-plugin","source":"./plugins/other"}]}`)

	if _, ok := walkUpForMarketplacePluginRoot(root, "sdlc"); ok {
		t.Error("walkUpForMarketplacePluginRoot matched a differently-named plugin; want not found")
	}
}

func TestResolvePluginRoot_MarketplaceSourceLayout(t *testing.T) {
	// Reproduces this repo's own layout: the repo root's .claude-plugin/
	// holds only marketplace.json (source: "./plugins/sdlc"); the real
	// plugin.json lives one level down, so strategy 1 (walkUpForPluginManifest
	// from cwd) never finds it and strategy 2 must.
	root := realPath(t, t.TempDir())
	manifestDir := filepath.Join(root, ".claude-plugin")
	mustMkdirAll(t, manifestDir)
	mustWriteFile(t, filepath.Join(manifestDir, "marketplace.json"), `{"plugins":[{"name":"sdlc","source":"./plugins/sdlc"}]}`)

	pluginRoot := filepath.Join(root, "plugins", "sdlc")
	pluginManifestDir := filepath.Join(pluginRoot, ".claude-plugin")
	mustMkdirAll(t, pluginManifestDir)
	mustWriteFile(t, filepath.Join(pluginManifestDir, "plugin.json"), `{"name":"sdlc"}`)

	chdir(t, root)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	got, ok := resolvePluginRoot()
	if !ok {
		t.Fatal("resolvePluginRoot: not found, want found via marketplace.json source resolution")
	}
	if got != pluginRoot {
		t.Errorf("resolvePluginRoot = %q, want %q", got, pluginRoot)
	}
}

func TestResolvePluginRoot_FallbackUnderHome(t *testing.T) {
	// Isolate cwd so strategies 1 (executable dir) and 2 (cwd) both miss,
	// forcing the ~/.claude/plugins fallback (strategy 3).
	chdir(t, realPath(t, t.TempDir()))

	fakeHome := realPath(t, t.TempDir())
	t.Setenv("HOME", fakeHome)

	pluginDir := filepath.Join(fakeHome, ".claude", "plugins", "some-marketplace", "sdlc-utilities")
	manifestDir := filepath.Join(pluginDir, ".claude-plugin")
	mustMkdirAll(t, manifestDir)
	mustWriteFile(t, filepath.Join(manifestDir, "plugin.json"), `{"name":"sdlc"}`)

	got, ok := resolvePluginRoot()
	if !ok {
		t.Fatal("resolvePluginRoot: not found, want found via ~/.claude/plugins fallback")
	}
	if got != pluginDir {
		t.Errorf("resolvePluginRoot = %q, want %q", got, pluginDir)
	}
}

func TestResolvePluginRoot_Unresolvable(t *testing.T) {
	chdir(t, realPath(t, t.TempDir()))
	t.Setenv("HOME", realPath(t, t.TempDir())) // empty fake home: no plugins dir at all

	if _, ok := resolvePluginRoot(); ok {
		t.Error("resolvePluginRoot resolved with no manifest anywhere reachable; want not found")
	}
}

func TestCountUserInvocableSkills(t *testing.T) {
	root := t.TempDir()
	writeSkill := func(name, frontmatter string) {
		dir := filepath.Join(root, "skills", name)
		mustMkdirAll(t, dir)
		mustWriteFile(t, filepath.Join(dir, "SKILL.md"), frontmatter)
	}
	writeSkill("plan", "---\nname: plan\nuser-invocable: true\n---\nbody\n")
	writeSkill("internal-only", "---\nname: internal-only\nuser-invocable: false\n---\nbody\n")
	writeSkill("no-flag", "---\nname: no-flag\n---\nbody\n")

	if got := countUserInvocableSkills(root); got != 1 {
		t.Errorf("countUserInvocableSkills = %d, want 1", got)
	}
}

// ---------------------------------------------------------------------------
// Header assembly (Ruling B: plugin-root-line/skill-count-line joint gating)
// ---------------------------------------------------------------------------

func TestSessionStart_HeaderLines_PluginRootUnresolved(t *testing.T) {
	chdir(t, realPath(t, t.TempDir()))
	t.Setenv("HOME", realPath(t, t.TempDir()))

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	if strings.Contains(out.PlainText, "sdlc: v") {
		t.Errorf("version/skills line present despite unresolved plugin root:\n%s", out.PlainText)
	}
	if strings.Contains(out.PlainText, "sdlc plugin root:") {
		t.Errorf("plugin-root line present despite unresolved plugin root:\n%s", out.PlainText)
	}
	if !strings.Contains(out.PlainText, "Plan mode routing:") {
		t.Errorf("plan-mode-routing line missing (must always be present):\n%s", out.PlainText)
	}
}

func TestSessionStart_HeaderLines_PluginRootResolved(t *testing.T) {
	dir := realPath(t, t.TempDir())
	chdir(t, dir)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)
	mustMkdirAll(t, filepath.Join(dir, "skills", "plan"))
	mustWriteFile(t, filepath.Join(dir, "skills", "plan", "SKILL.md"), "---\nuser-invocable: true\n---\nbody\n")

	orig := PluginVersion
	PluginVersion = "9.9.9"
	t.Cleanup(func() { PluginVersion = orig })

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	if !strings.Contains(out.PlainText, "sdlc: v9.9.9 (plugin v9.9.9, commit unknown, built unknown) (1 skills loaded)") {
		t.Errorf("version/skills line missing or wrong:\n%s", out.PlainText)
	}
	if !strings.Contains(out.PlainText, "sdlc plugin root: "+dir) {
		t.Errorf("plugin-root line missing or wrong:\n%s", out.PlainText)
	}
}

func strRef(s string) *string { return &s }

func TestSessionStart_Header_PluginVersionMismatchWarns(t *testing.T) {
	dir := realPath(t, t.TempDir())
	chdir(t, dir)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)

	orig := PluginVersion
	PluginVersion = "1.2.3"
	t.Cleanup(func() { PluginVersion = orig })

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	lines := strings.Split(out.PlainText, "\n")
	header := "sdlc: v1.2.3 (plugin v9.9.9, commit unknown, built unknown) (0 skills loaded)"
	warning := "sdlc: binary v1.2.3 does not match plugin v9.9.9 — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session"
	if lines[0] != header {
		t.Errorf("line 0 = %q, want %q", lines[0], header)
	}
	if lines[1] != warning {
		t.Errorf("line 1 = %q, want the mismatch warning %q", lines[1], warning)
	}
}

// With a wrong plugin version and a stale commit at the same time, both warnings
// print: the version line first, then the commit line.
func TestSessionStart_Header_VersionMismatchThenSkewLine(t *testing.T) {
	dir, head := selfHostFixture(t)
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)
	t.Setenv("CLAUDE_PLUGIN_ROOT", dir)
	stale := otherCommit(head)
	setBuildCommit(t, stale)
	orig := PluginVersion
	PluginVersion = "1.2.3"
	t.Cleanup(func() { PluginVersion = orig })

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	lines := strings.Split(out.PlainText, "\n")
	assertLines(t, lines[:3], []string{
		"sdlc: v1.2.3 (plugin v9.9.9, commit " + stale + ", built unknown) (0 skills loaded)",
		"sdlc: binary v1.2.3 does not match plugin v9.9.9 — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session",
		skewLine(stale, head),
	})
}

func TestSessionStart_Header_PluginVersionEqualNoWarning(t *testing.T) {
	dir := realPath(t, t.TempDir())
	chdir(t, dir)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)

	orig := PluginVersion
	PluginVersion = "9.9.9"
	t.Cleanup(func() { PluginVersion = orig })

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	if strings.Contains(out.PlainText, "does not match plugin") {
		t.Errorf("equal versions printed a mismatch warning:\n%s", out.PlainText)
	}
}

// Each row of the plugin.json failure table prints "plugin v?" and no warning,
// and the hook returns no error.
func TestSessionStart_Header_PluginJSONFailureRows(t *testing.T) {
	pad := func(body string, size int) string {
		return body + strings.Repeat(" ", size-len(body))
	}
	validBody := `{"name":"sdlc","version":"9.9.9"}`
	cases := []struct {
		name    string
		content *string // nil: plugin.json is a directory
	}{
		{"unreadable (a directory)", nil},
		{"over the size cap", strRef(pad(validBody, pluginJSONMaxBytes+1))},
		{"bad JSON", strRef(`{"version":`)},
		{"version absent", strRef(`{"name":"sdlc"}`)},
		{"version not a string", strRef(`{"version":9}`)},
		{"version fails the shape", strRef(`{"version":"v1.2"}`)},
		{"version over the text cap", strRef(`{"version":"1.2.3-` + strings.Repeat("a", versionTextMax) + `"}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := realPath(t, t.TempDir())
			chdir(t, dir)
			t.Setenv("HOME", realPath(t, t.TempDir()))

			mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
			manifest := filepath.Join(dir, ".claude-plugin", "plugin.json")
			if tc.content == nil {
				mustMkdirAll(t, manifest)
			} else {
				mustWriteFile(t, manifest, *tc.content)
			}
			if got := readPluginJSONVersion(dir); got != "?" {
				t.Errorf("readPluginJSONVersion = %q, want %q", got, "?")
			}

			// A directory is no manifest to the root walk, so only the rows with
			// a regular file run the whole hook.
			if tc.content == nil {
				return
			}
			t.Setenv("CLAUDE_PLUGIN_ROOT", dir)
			orig := PluginVersion
			PluginVersion = "9.9.9"
			t.Cleanup(func() { PluginVersion = orig })

			out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
			if err != nil {
				t.Fatalf("sessionStart returned error: %v", err)
			}
			if !strings.Contains(out.PlainText, "sdlc: v9.9.9 (plugin v?, commit unknown, built unknown)") {
				t.Errorf("header missing %q:\n%s", "plugin v?", out.PlainText)
			}
			if strings.Contains(out.PlainText, "does not match plugin") {
				t.Errorf("failure row printed a mismatch warning:\n%s", out.PlainText)
			}
		})
	}

	t.Run("absent", func(t *testing.T) {
		if got := readPluginJSONVersion(realPath(t, t.TempDir())); got != "?" {
			t.Errorf("readPluginJSONVersion = %q, want %q", got, "?")
		}
	})
}

func TestReadPluginJSONVersion_ExactCapIsRead(t *testing.T) {
	dir := realPath(t, t.TempDir())
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	body := `{"version":"1.2.3"}`
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), body+strings.Repeat(" ", pluginJSONMaxBytes-len(body)))
	if got := readPluginJSONVersion(dir); got != "1.2.3" {
		t.Errorf("readPluginJSONVersion of a file of exactly pluginJSONMaxBytes = %q, want %q", got, "1.2.3")
	}
}

func TestReadPluginJSONVersion_TextCap(t *testing.T) {
	prefix := "1.2.3-"
	atCap := prefix + strings.Repeat("a", versionTextMax-len(prefix))
	for _, tc := range []struct{ name, version, want string }{
		{"exactly versionTextMax is accepted", atCap, atCap},
		{"one byte more is refused", atCap + "a", unknownPluginVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := realPath(t, t.TempDir())
			mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
			mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"version":"`+tc.version+`"}`)
			if got := readPluginJSONVersion(dir); got != tc.want {
				t.Errorf("readPluginJSONVersion = %q, want %q", got, tc.want)
			}
		})
	}
}

// A panic in the version read gives the unknown version, and the hook still
// prints its header with no mismatch warning.
func TestSafeReadPluginJSONVersion_PanicFailsOpen(t *testing.T) {
	dir := realPath(t, t.TempDir())
	chdir(t, dir)
	t.Setenv("HOME", realPath(t, t.TempDir()))
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)
	t.Setenv("CLAUDE_PLUGIN_ROOT", dir)
	orig := readPluginJSONVersionFunc
	readPluginJSONVersionFunc = func(string) string { panic("boom") }
	t.Cleanup(func() { readPluginJSONVersionFunc = orig })

	if got := safeReadPluginJSONVersion(dir); got != "?" {
		t.Errorf("safeReadPluginJSONVersion = %q, want %q", got, "?")
	}
	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	if !strings.Contains(out.PlainText, "(plugin v?, commit") {
		t.Errorf("header missing %q:\n%s", "plugin v?", out.PlainText)
	}
	if strings.Contains(out.PlainText, "does not match plugin") {
		t.Errorf("a panic printed a mismatch warning:\n%s", out.PlainText)
	}
}

func TestReadPluginJSONVersion_PreRelease(t *testing.T) {
	dir := realPath(t, t.TempDir())
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"version":"0.8.0-rc.1"}`)
	if got := readPluginJSONVersion(dir); got != "0.8.0-rc.1" {
		t.Errorf("readPluginJSONVersion = %q, want %q", got, "0.8.0-rc.1")
	}
}

func TestResolvePluginRoot_EnvFirst(t *testing.T) {
	envRoot := realPath(t, t.TempDir())
	mustMkdirAll(t, filepath.Join(envRoot, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(envRoot, ".claude-plugin", "plugin.json"), `{"name":"sdlc"}`)

	cwdRoot := realPath(t, t.TempDir())
	mustMkdirAll(t, filepath.Join(cwdRoot, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(cwdRoot, ".claude-plugin", "plugin.json"), `{"name":"sdlc"}`)
	chdir(t, cwdRoot)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	t.Run("env root with a manifest wins", func(t *testing.T) {
		t.Setenv("CLAUDE_PLUGIN_ROOT", envRoot)
		got, ok := resolvePluginRoot()
		if !ok || got != envRoot {
			t.Errorf("resolvePluginRoot = (%q, %v), want (%q, true)", got, ok, envRoot)
		}
	})

	t.Run("env root without a manifest is ignored", func(t *testing.T) {
		t.Setenv("CLAUDE_PLUGIN_ROOT", realPath(t, t.TempDir()))
		got, ok := resolvePluginRoot()
		if !ok || got != cwdRoot {
			t.Errorf("resolvePluginRoot = (%q, %v), want (%q, true)", got, ok, cwdRoot)
		}
	})
}

func TestMarketplacePluginSource_ObjectSourceSkipped(t *testing.T) {
	dir := realPath(t, t.TempDir())
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustMkdirAll(t, filepath.Join(dir, "plugins", "sdlc", ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, "plugins", "sdlc", ".claude-plugin", "plugin.json"), `{"name":"sdlc"}`)

	t.Run("object source is skipped", func(t *testing.T) {
		mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "marketplace.json"),
			`{"plugins":[{"name":"sdlc","source":{"source":"git-subdir","url":"https://example.invalid/x.git","path":"plugins/sdlc"}}]}`)
		if got, ok := marketplacePluginSource(dir, "sdlc"); ok {
			t.Errorf("marketplacePluginSource = (%q, true), want not found", got)
		}
	})

	t.Run("string source works", func(t *testing.T) {
		mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "marketplace.json"),
			`{"plugins":[{"name":"sdlc","source":"./plugins/sdlc"}]}`)
		got, ok := marketplacePluginSource(dir, "sdlc")
		want := filepath.Join(dir, "plugins", "sdlc")
		if !ok || got != want {
			t.Errorf("marketplacePluginSource = (%q, %v), want (%q, true)", got, ok, want)
		}
	})

	// The marketplace folder holds its own plugin.json here, so a source that
	// decodes to an empty path would match that folder by mistake.
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"other"}`)
	mustMkdirAll(t, filepath.Join(dir, "plugins", "broken", ".claude-plugin", "plugin.json"))
	for name, source := range map[string]string{
		"null source is skipped":                `null`,
		"number source is skipped":              `7`,
		"plugin.json that is a directory fails": `"./plugins/broken"`,
	} {
		t.Run(name, func(t *testing.T) {
			mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "marketplace.json"),
				`{"plugins":[{"name":"sdlc","source":`+source+`}]}`)
			if got, ok := marketplacePluginSource(dir, "sdlc"); ok {
				t.Errorf("marketplacePluginSource = (%q, true), want not found", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Binary skew phase (self-host only)
//
// Every case builds a real git repo under t.TempDir and chdirs into it: the
// phase resolves its directory through worktree.ActiveRoot (cwd-based) and
// asks git itself for HEAD, so a fake would not exercise either boundary.
// ---------------------------------------------------------------------------

// setBuildCommit swaps BuildCommit for the test's duration.
func setBuildCommit(t *testing.T, v string) {
	t.Helper()
	orig := BuildCommit
	BuildCommit = v
	t.Cleanup(func() { BuildCommit = orig })
}

// writeSelfHostLauncher creates the file whose presence marks dir as this
// plugin's own source repository.
func writeSelfHostLauncher(t *testing.T, dir string) {
	t.Helper()
	mustMkdirAll(t, filepath.Join(dir, "plugins", "sdlc", "bin"))
	mustWriteFile(t, filepath.Join(dir, "plugins", "sdlc", "bin", "sdlc-launcher.sh"), "#!/bin/sh\n")
}

// selfHostFixture is a one-commit git repo with the launcher present, HOME
// isolated so the plugin-root fallback never walks the real ~/.claude/plugins.
// It returns the repo path and its full HEAD sha.
func selfHostFixture(t *testing.T) (dir, head string) {
	t.Helper()
	t.Setenv("HOME", realPath(t, t.TempDir()))
	dir = gitFixture(t, "main")
	writeSelfHostLauncher(t, dir)
	return dir, runGit(t, dir, "rev-parse", "HEAD")
}

// otherCommit returns a 7-character hex value that is not a prefix of head.
func otherCommit(head string) string {
	if strings.HasPrefix(head, "0000000") {
		return "1111111"
	}
	return "0000000"
}

func skewLine(binary, head string) string {
	return "sdlc: deployed binary is behind this repo (binary " + binary + ", HEAD " + head[:7] + ") — run `task deploy`"
}

func TestBinarySkewPhase_MismatchWarns(t *testing.T) {
	_, head := selfHostFixture(t)
	stale := otherCommit(head)
	setBuildCommit(t, stale)

	assertLines(t, binarySkewPhase(), []string{skewLine(stale, head)})
}

func TestBinarySkewPhase_MatchingCommitIsSilent(t *testing.T) {
	_, head := selfHostFixture(t)

	// BuildCommit is truncated to 7 characters at build time; a shorter
	// abbreviation or a full sha must not be reported as skew either.
	for name, commit := range map[string]string{
		"seven characters": head[:7],
		"shorter prefix":   head[:4],
		"full sha":         head,
	} {
		t.Run(name, func(t *testing.T) {
			setBuildCommit(t, commit)
			if got := binarySkewPhase(); got != nil {
				t.Errorf("binarySkewPhase() = %q, want no lines when BuildCommit %q matches HEAD %q", got, commit, head)
			}
		})
	}
}

func TestBinarySkewPhase_LauncherAbsentIsSilent(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	dir := gitFixture(t, "main") // a downstream repo: no launcher
	setBuildCommit(t, otherCommit(runGit(t, dir, "rev-parse", "HEAD")))

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines outside the self-host repo", got)
	}
}

func TestBinarySkewPhase_LauncherIsDirectoryIsSilent(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	dir := gitFixture(t, "main")
	mustMkdirAll(t, filepath.Join(dir, "plugins", "sdlc", "bin", "sdlc-launcher.sh"))
	setBuildCommit(t, otherCommit(runGit(t, dir, "rev-parse", "HEAD")))

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines when the launcher path is a directory", got)
	}
}

func TestBinarySkewPhase_DetachedHeadIsSilent(t *testing.T) {
	dir, head := selfHostFixture(t)
	setBuildCommit(t, otherCommit(head))
	runGit(t, dir, "checkout", "-q", "--detach")

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines on a detached HEAD", got)
	}
}

func TestBinarySkewPhase_UnbornHeadIsSilent(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	dir := realPath(t, t.TempDir())
	runGit(t, dir, "init", "-q") // no commit: HEAD does not resolve
	chdir(t, dir)
	writeSelfHostLauncher(t, dir)
	setBuildCommit(t, "0000000")

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines when HEAD does not resolve", got)
	}
}

func TestBinarySkewPhase_NotARepositoryIsSilent(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	dir := realPath(t, t.TempDir())
	// Keep git from discovering a repository above the temp dir.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	chdir(t, dir)
	writeSelfHostLauncher(t, dir)
	setBuildCommit(t, "0000000")

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines outside a git repository", got)
	}
}

func TestBinarySkewPhase_GitMissingIsSilent(t *testing.T) {
	_, head := selfHostFixture(t) // built first: the fixture itself needs git
	setBuildCommit(t, otherCommit(head))
	t.Setenv("PATH", realPath(t, t.TempDir())) // an empty PATH: no git binary

	if got := binarySkewPhase(); got != nil {
		t.Errorf("binarySkewPhase() = %q, want no lines when git cannot be run", got)
	}
}

func TestBinarySkewPhase_UnstampedBuildIsSilent(t *testing.T) {
	selfHostFixture(t)

	// None of these is a commit, so none can be "behind" HEAD.
	for _, commit := range []string{"", "unknown", "dev"} {
		t.Run("BuildCommit="+commit, func(t *testing.T) {
			setBuildCommit(t, commit)
			if got := binarySkewPhase(); got != nil {
				t.Errorf("binarySkewPhase() = %q, want no lines for BuildCommit %q", got, commit)
			}
		})
	}
}

// TestSessionStart_BinarySkewLineFollowsVersionLine pins the append point:
// the skew line sits directly under the "sdlc: v..." version line, and
// nothing is added when the commits match or outside the self-host repo.
func TestSessionStart_BinarySkewLineFollowsVersionLine(t *testing.T) {
	dir, head := selfHostFixture(t)
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)
	mustMkdirAll(t, filepath.Join(dir, "skills", "plan"))
	mustWriteFile(t, filepath.Join(dir, "skills", "plan", "SKILL.md"), "---\nuser-invocable: true\n---\nbody\n")

	origVersion := PluginVersion
	PluginVersion = "9.9.9"
	t.Cleanup(func() { PluginVersion = origVersion })

	run := func(t *testing.T) []string {
		t.Helper()
		out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
		if err != nil {
			t.Fatalf("sessionStart returned error: %v", err)
		}
		return strings.Split(strings.TrimRight(out.PlainText, "\n"), "\n")
	}

	t.Run("mismatch", func(t *testing.T) {
		stale := otherCommit(head)
		setBuildCommit(t, stale)

		lines := run(t)
		want := []string{
			"sdlc: v9.9.9 (plugin v9.9.9, commit " + stale + ", built unknown) (1 skills loaded)",
			skewLine(stale, head),
			"Plan mode routing: always invoke plan via the Skill tool when plan mode is active.",
		}
		if len(lines) < len(want) {
			t.Fatalf("header has %d lines, want at least %d:\n%q", len(lines), len(want), lines)
		}
		assertLines(t, lines[:len(want)], want)
	})

	t.Run("match", func(t *testing.T) {
		setBuildCommit(t, head[:7])
		for _, l := range run(t) {
			if strings.Contains(l, "deployed binary is behind") {
				t.Errorf("unexpected skew line when the commits match: %q", l)
			}
		}
	})

	t.Run("launcher absent", func(t *testing.T) {
		setBuildCommit(t, otherCommit(head))
		if err := os.Remove(filepath.Join(dir, "plugins", "sdlc", "bin", "sdlc-launcher.sh")); err != nil {
			t.Fatal(err)
		}
		for _, l := range run(t) {
			if strings.Contains(l, "deployed binary is behind") {
				t.Errorf("unexpected skew line outside the self-host repo: %q", l)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Ignore rules phase
// ---------------------------------------------------------------------------

// oldIgnoreBlock is the ignore file that a plugin version before the item files
// wrote: the sdlc block with no rule for items/.
const oldIgnoreBlock = "# >>> sdlc-v2 managed (do not edit) — selective ignores\n*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n# <<< sdlc-v2 managed\n"

const ignoreUpdatedLine = "sdlc: added the missing rules to .sdlc-v2/.gitignore — commit this file, or let the next /sdlc:commit do it"

func TestIgnoreRulesPhase(t *testing.T) {
	t.Run("an old file is updated one time", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		file := filepath.Join(root, ".sdlc-v2", ".gitignore")
		mustMkdirAll(t, filepath.Dir(file))
		mustWriteFile(t, file, oldIgnoreBlock)

		assertLines(t, ignoreRulesPhase(), []string{ignoreUpdatedLine})
		data, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(data), "\n!items/\n!items/**\n# <<<") {
			t.Errorf("file = %q, %v, want the rules for items/", data, err)
		}
		if got := ignoreRulesPhase(); got != nil {
			t.Errorf("second run = %q, want no lines", got)
		}
	})

	t.Run("a project without sdlc stays untouched", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)

		if got := ignoreRulesPhase(); got != nil {
			t.Errorf("ignoreRulesPhase() = %q, want no lines", got)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Errorf("entries = %v, %v, want an empty directory", entries, err)
		}
	})

	t.Run("a file that cannot be updated gives one line", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		mustMkdirAll(t, filepath.Join(root, ".sdlc-v2", ".gitignore"))

		assertLines(t, ignoreRulesPhase(), []string{
			"sdlc: .sdlc-v2/.gitignore was not updated (.sdlc-v2/.gitignore is not a regular file) — correct the cause, then start a new session",
		})
	})
}

// TestSessionStart_UpdatesIgnoreRulesBeforeTheBacklog runs the whole hook in a
// real repository with an old ignore file. The backlog must not report the rule
// that the same session start just corrected.
func TestSessionStart_UpdatesIgnoreRulesBeforeTheBacklog(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	root := gitFixture(t, "main")
	mustMkdirAll(t, filepath.Join(root, ".sdlc-v2"))
	mustWriteFile(t, filepath.Join(root, ".sdlc-v2", ".gitignore"), oldIgnoreBlock)
	addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

	out, err := sessionStart(HookCtx{}, Event{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.PlainText, ignoreUpdatedLine+"\n"+backlogLine("1", "item")+"\n") {
		t.Errorf("output =\n%s\nwant the update line, then the backlog line", out.PlainText)
	}
	if strings.Contains(out.PlainText, "git ignores") {
		t.Errorf("output =\n%s\nwant no ignore line after the update", out.PlainText)
	}
}

// ---------------------------------------------------------------------------
// Deferred backlog phase
//
// The phase reads the item files under the active worktree. The unit cases
// point activeRootFunc (gitseam.go) at a temp dir and build the files through
// items.Create, the writer the ship and execute handlers use, so the files
// have the real on-disk shape. itemsIgnoredFunc is replaced, so no git process
// runs, except in the two cases that name a real repository.
// ---------------------------------------------------------------------------

// withMainRoot points mainRootFunc at root for the test's duration.
func withMainRoot(t *testing.T, root string) {
	t.Helper()
	orig := mainRootFunc
	mainRootFunc = func() (string, error) { return root, nil }
	t.Cleanup(func() { mainRootFunc = orig })
}

// withItemsIgnored replaces the ignore check for the test's duration and
// returns a pointer to the number of calls.
func withItemsIgnored(t *testing.T, ignored bool, err error) *int {
	t.Helper()
	calls := new(int)
	orig := itemsIgnoredFunc
	itemsIgnoredFunc = func(string) (bool, error) {
		*calls++
		return ignored, err
	}
	t.Cleanup(func() { itemsIgnoredFunc = orig })
	return calls
}

// addItem writes one item file of kind with the given key and returns its id.
// A second call with the same key and kind writes a repeat in the same group,
// so the text of each call differs.
func addItem(t *testing.T, root, kind, key, body string) string {
	t.Helper()
	got, err := items.Create(root, items.Item{Kind: kind, Key: key, Source: "review", Body: body}, time.Now().UTC())
	if err != nil {
		t.Fatalf("items.Create(%s): %v", key, err)
	}
	return got.Item.ID
}

// corruptItemName is a valid item file name for a file that has no header.
const corruptItemName = "20260101T000000Z-aaaaaa.md"

func writeCorruptItem(t *testing.T, root, name string) {
	t.Helper()
	mustMkdirAll(t, items.Dir(root))
	mustWriteFile(t, filepath.Join(items.Dir(root), name), "no header here\n")
}

func backlogLine(n, noun string) string {
	return "sdlc: " + n + " deferred " + noun + " open — run /sdlc:deferred to triage"
}

func TestDeferredBacklogPhase_ThreeOpenItems(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	withItemsIgnored(t, false, nil)
	for _, key := range []string{"d-1", "d-2", "d-3"} {
		addItem(t, root, items.KindDeferred, key, "finding "+key)
	}

	assertLines(t, deferredBacklogPhase(), []string{backlogLine("3", "items")})
}

func TestDeferredBacklogPhase_OneOpenItemIsSingular(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	withItemsIgnored(t, false, nil)
	addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

	assertLines(t, deferredBacklogPhase(), []string{backlogLine("1", "item")})
}

// TestDeferredBacklogPhase_RepeatsCountOnce pins that a repeat belongs to its
// root item: two files of one group are one open item.
func TestDeferredBacklogPhase_RepeatsCountOnce(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	withItemsIgnored(t, false, nil)
	addItem(t, root, items.KindDeferred, "d-1", "first line")
	addItem(t, root, items.KindDeferred, "d-1", "second line")
	addItem(t, root, items.KindDeferred, "d-2", "other finding")

	assertLines(t, deferredBacklogPhase(), []string{backlogLine("2", "items")})
}

// TestDeferredBacklogPhase_SilentWhenNothingToTriage pins that every "nothing
// to report" shape gives no line: there is no "0 deferred" line.
func TestDeferredBacklogPhase_SilentWhenNothingToTriage(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{"directory missing", nil},
		{"empty directory", func(t *testing.T, root string) {
			mustMkdirAll(t, items.Dir(root))
		}},
		{"only a failure log entry", func(t *testing.T, root string) {
			addItem(t, root, items.KindLearning, "l-1", "a failure")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := realPath(t, t.TempDir())
			withActiveRoot(t, root)
			withItemsIgnored(t, false, nil)
			if tc.setup != nil {
				tc.setup(t, root)
			}
			if got := deferredBacklogPhase(); got != nil {
				t.Errorf("deferredBacklogPhase() = %q, want no lines", got)
			}
		})
	}
}

// TestDeferredBacklogPhase_ClosedItemIsNotCounted pins that deleting the files
// of an item removes it from the count.
func TestDeferredBacklogPhase_ClosedItemIsNotCounted(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	withItemsIgnored(t, false, nil)
	id := addItem(t, root, items.KindDeferred, "d-1", "finding d-1")
	addItem(t, root, items.KindDeferred, "d-2", "finding d-2")

	if err := os.Remove(filepath.Join(items.Dir(root), id+".md")); err != nil {
		t.Fatal(err)
	}
	assertLines(t, deferredBacklogPhase(), []string{backlogLine("1", "item")})
}

// TestDeferredBacklogPhase_UnreadableFileNamesTheFile pins the row for a file
// that cannot be read: the count of the good items stays, one line follows.
func TestDeferredBacklogPhase_UnreadableFileNamesTheFile(t *testing.T) {
	t.Run("one bad file and one good item", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, nil)
		addItem(t, root, items.KindDeferred, "d-1", "finding d-1")
		writeCorruptItem(t, root, corruptItemName)

		assertLines(t, deferredBacklogPhase(), []string{
			backlogLine("1", "item"),
			"sdlc: 1 item file cannot be read — open .sdlc-v2/items/" + corruptItemName,
		})
	})

	t.Run("one bad file and no good item", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		calls := withItemsIgnored(t, false, nil)
		writeCorruptItem(t, root, corruptItemName)

		assertLines(t, deferredBacklogPhase(), []string{
			"sdlc: 1 item file cannot be read — open .sdlc-v2/items/" + corruptItemName,
		})
		if *calls != 0 {
			t.Errorf("ignore check ran %d times with no readable item file, want 0", *calls)
		}
	})

	t.Run("a file name that is not an item id", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, nil)
		writeCorruptItem(t, root, "notes.md")

		assertLines(t, deferredBacklogPhase(), []string{
			"sdlc: 1 item file cannot be read — open .sdlc-v2/items/notes.md",
		})
	})

	t.Run("two bad files", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, nil)
		writeCorruptItem(t, root, corruptItemName)
		writeCorruptItem(t, root, "20260102T000000Z-bbbbbb.md")

		assertLines(t, deferredBacklogPhase(), []string{
			"sdlc: 2 item files cannot be read — the first is .sdlc-v2/items/" + corruptItemName,
		})
	})
}

// TestDeferredBacklogPhase_UnreadableStoreWarns pins that an item directory
// that cannot be read gives one warning line, not silence: silence would read
// as "no open items" and hide every item.
func TestDeferredBacklogPhase_UnreadableStoreWarns(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	calls := withItemsIgnored(t, true, nil)
	// A file in place of the directory makes the directory read fail with an
	// error other than "does not exist".
	mustMkdirAll(t, filepath.Dir(items.Dir(root)))
	mustWriteFile(t, items.Dir(root), "not a directory")

	got := deferredBacklogPhase()
	if len(got) != 1 {
		t.Fatalf("deferredBacklogPhase() = %q, want one warning line", got)
	}
	if !strings.HasPrefix(got[0], "sdlc: deferred items cannot be read (") ||
		!strings.HasSuffix(got[0], ") — check the access rights of .sdlc-v2/items") {
		t.Errorf("line = %q, want the cannot-be-read warning", got[0])
	}
	if *calls != 0 {
		t.Errorf("ignore check ran %d times after a failed read, want 0", *calls)
	}
}

// TestDeferredBacklogPhase_IgnoreCheck pins the rows for the ignore rule: they
// need at least one item file, and a failed check gives a line.
func TestDeferredBacklogPhase_IgnoreCheck(t *testing.T) {
	t.Run("git ignores the directory", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, true, nil)
		addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

		assertLines(t, deferredBacklogPhase(), []string{
			backlogLine("1", "item"),
			"sdlc: git ignores .sdlc-v2/items/, so other contributors do not see your items — run git check-ignore -v .sdlc-v2/items/x.md, then remove the rule that it names",
		})
	})

	t.Run("a failure log entry is an item file too", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, true, nil)
		addItem(t, root, items.KindLearning, "l-1", "a failure")

		assertLines(t, deferredBacklogPhase(), []string{
			"sdlc: git ignores .sdlc-v2/items/, so other contributors do not see your items — run git check-ignore -v .sdlc-v2/items/x.md, then remove the rule that it names",
		})
	})

	t.Run("git cannot answer", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, errors.New("gitx: check-ignore: exit 128: fatal: not a git repository"))
		addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

		assertLines(t, deferredBacklogPhase(), []string{
			backlogLine("1", "item"),
			"sdlc: git cannot check the ignore rule of .sdlc-v2/items (gitx: check-ignore: exit 128: fatal: not a git repository) — run git status",
		})
	})

	t.Run("the cause of a failed check is masked", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, errors.New("token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"))
		addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

		got := deferredBacklogPhase()
		if len(got) != 2 {
			t.Fatalf("deferredBacklogPhase() = %q, want 2 lines", got)
		}
		if strings.Contains(got[1], "ghp_") {
			t.Errorf("line = %q, want the token masked", got[1])
		}
	})

	t.Run("git does not ignore the directory", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		withItemsIgnored(t, false, nil)
		addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

		assertLines(t, deferredBacklogPhase(), []string{backlogLine("1", "item")})
	})

	t.Run("no item file starts no check", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withActiveRoot(t, root)
		calls := withItemsIgnored(t, true, nil)

		if got := deferredBacklogPhase(); got != nil {
			t.Errorf("deferredBacklogPhase() = %q, want no lines", got)
		}
		if *calls != 0 {
			t.Errorf("ignore check ran %d times with no item file, want 0", *calls)
		}
	})
}

// TestDeferredBacklogPhase_RealGitIgnoreCheck runs the real ignore check in a
// real repository, so the call of gitx.ItemsIgnored is covered end to end.
func TestDeferredBacklogPhase_RealGitIgnoreCheck(t *testing.T) {
	t.Setenv("HOME", realPath(t, t.TempDir()))
	root := gitFixture(t, "main")
	addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

	t.Run("not ignored", func(t *testing.T) {
		assertLines(t, deferredBacklogPhase(), []string{backlogLine("1", "item")})
	})

	t.Run("ignored", func(t *testing.T) {
		mustWriteFile(t, filepath.Join(root, ".gitignore"), ".sdlc-v2/items/\n")
		got := deferredBacklogPhase()
		if len(got) != 2 || got[1] != "sdlc: git ignores .sdlc-v2/items/, so other contributors do not see your items — remove this ignore rule: .gitignore:1:.sdlc-v2/items/" {
			t.Errorf("deferredBacklogPhase() = %q, want the count line and the line that names the rule", got)
		}
	})
}

func TestDeferredBacklogPhase_NoGitRepositoryIsNotFatal(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	// The real ignore check runs in a directory that is no repository.
	addItem(t, root, items.KindDeferred, "d-1", "finding d-1")

	got := deferredBacklogPhase()
	if len(got) == 0 || got[0] != backlogLine("1", "item") {
		t.Errorf("deferredBacklogPhase() = %q, want the count line first", got)
	}
}

// TestDeferredBacklogPhase_ReadsActiveWorktreeNotMainRoot pins the anchor:
// the item files are committed, so a session inside a linked worktree shows
// the count of the files of its own branch, not the count of the main root.
func TestDeferredBacklogPhase_ReadsActiveWorktreeNotMainRoot(t *testing.T) {
	mainRoot := realPath(t, t.TempDir())
	linked := realPath(t, t.TempDir())
	withMainRoot(t, mainRoot)
	withActiveRoot(t, linked)
	withItemsIgnored(t, false, nil)

	addItem(t, mainRoot, items.KindDeferred, "d-1", "finding d-1")
	addItem(t, linked, items.KindDeferred, "d-x", "finding d-x")
	addItem(t, linked, items.KindDeferred, "d-y", "finding d-y")

	assertLines(t, deferredBacklogPhase(), []string{backlogLine("2", "items")})
}

func TestDeferredBacklogPhase_ReadsNoDeferredJSON(t *testing.T) {
	root := realPath(t, t.TempDir())
	withActiveRoot(t, root)
	withItemsIgnored(t, false, nil)
	dir := paths.HistoryDir(root)
	mustMkdirAll(t, dir)
	mustWriteFile(t, filepath.Join(dir, "deferred.json"), "{not valid json")

	if got := deferredBacklogPhase(); got != nil {
		t.Errorf("deferredBacklogPhase() = %q, want no lines: the old store has no reader", got)
	}
}

// TestSessionStart_DeferredBacklogLineFollowsSkewLine pins the append point:
// the backlog line sits directly below the binary-skew line, and the two are
// independent, so either can appear without the other.
func TestSessionStart_DeferredBacklogLineFollowsSkewLine(t *testing.T) {
	dir, head := selfHostFixture(t)
	mustMkdirAll(t, filepath.Join(dir, ".claude-plugin"))
	mustWriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"sdlc","version":"9.9.9"}`)
	mustMkdirAll(t, filepath.Join(dir, "skills", "plan"))
	mustWriteFile(t, filepath.Join(dir, "skills", "plan", "SKILL.md"), "---\nuser-invocable: true\n---\nbody\n")

	origVersion := PluginVersion
	PluginVersion = "9.9.9"
	t.Cleanup(func() { PluginVersion = origVersion })

	addItem(t, dir, items.KindDeferred, "d-1", "finding d-1")
	addItem(t, dir, items.KindDeferred, "d-2", "finding d-2")

	run := func(t *testing.T) []string {
		t.Helper()
		out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
		if err != nil {
			t.Fatalf("sessionStart returned error: %v", err)
		}
		return strings.Split(strings.TrimRight(out.PlainText, "\n"), "\n")
	}
	const planRouting = "Plan mode routing: always invoke plan via the Skill tool when plan mode is active."

	t.Run("skew and backlog", func(t *testing.T) {
		stale := otherCommit(head)
		setBuildCommit(t, stale)

		lines := run(t)
		want := []string{
			"sdlc: v9.9.9 (plugin v9.9.9, commit " + stale + ", built unknown) (1 skills loaded)",
			skewLine(stale, head),
			backlogLine("2", "items"),
			planRouting,
		}
		if len(lines) < len(want) {
			t.Fatalf("header has %d lines, want at least %d:\n%q", len(lines), len(want), lines)
		}
		assertLines(t, lines[:len(want)], want)
	})

	t.Run("backlog only", func(t *testing.T) {
		setBuildCommit(t, head[:7])

		lines := run(t)
		want := []string{
			"sdlc: v9.9.9 (plugin v9.9.9, commit " + head[:7] + ", built unknown) (1 skills loaded)",
			backlogLine("2", "items"),
			planRouting,
		}
		if len(lines) < len(want) {
			t.Fatalf("header has %d lines, want at least %d:\n%q", len(lines), len(want), lines)
		}
		assertLines(t, lines[:len(want)], want)
	})

	t.Run("no open items", func(t *testing.T) {
		setBuildCommit(t, head[:7])
		if err := os.RemoveAll(items.Dir(dir)); err != nil {
			t.Fatal(err)
		}
		for _, l := range run(t) {
			if strings.Contains(l, "deferred item") {
				t.Errorf("unexpected backlog line with no open items: %q", l)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Pipeline resume phase
// ---------------------------------------------------------------------------

func TestPipelineResumePhase_ShipInProgress(t *testing.T) {
	branch := "feat/ship-in-progress"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "in_progress"},
		map[string]any{"name": "pr", "status": "pending"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	assertLines(t, pipelineResumePhase("startup", ""), []string{
		"Active pipeline: ship on " + branch + " (paused at step 2: review)",
		"  Resume with: /ship --resume",
	})
}

func TestPipelineResumePhase_ShipLastCompleted(t *testing.T) {
	branch := "feat/ship-last-completed"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "completed"},
		map[string]any{"name": "pr", "status": "pending"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	assertLines(t, pipelineResumePhase("startup", ""), []string{
		"Active pipeline: ship on " + branch + " (last completed step 2: review)",
		"  Resume with: /ship --resume",
	})
}

func TestPipelineResumePhase_ExecuteSourceVariants(t *testing.T) {
	branch := "feat/exec-source-variants"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "completed"},
		map[string]any{"number": float64(2), "status": "completed"},
		map[string]any{"number": float64(3), "status": "in_progress"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	t.Run("startup", func(t *testing.T) {
		assertLines(t, pipelineResumePhase("startup", ""), []string{
			"Active execution: execute on " + branch + " (wave 2 of 3 complete)",
			"  Resume with: /execute --resume",
		})
	})

	t.Run("compact", func(t *testing.T) {
		assertLines(t, pipelineResumePhase("compact", ""), []string{
			"Active execution (post-compact): execute on " + branch + " (wave 2 of 3 complete)",
			"  Resume with: /execute --resume",
		})
	})
}

func TestPipelineResumePhase_WorktreeMismatchSuppressesBanner(t *testing.T) {
	branch := "feat/worktree-mismatch"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "in_progress"},
	}
	// A real, but different, existing directory: EvalSymlinks succeeds on
	// both sides so this exercises a genuine mismatch, not the "unresolvable
	// path fails open" branch.
	st.Data["worktree"] = realPath(t, t.TempDir())
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with mismatched worktree = %v, want nil", got)
	}
}

// ---------------------------------------------------------------------------
// Resume banner suppression for completed runs (Task 23)
// ---------------------------------------------------------------------------

func TestPipelineResumePhase_ExecuteRunStatusCompleted_SuppressesBanner(t *testing.T) {
	branch := "feat/exec-run-status-completed"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "completed"},
		map[string]any{"number": float64(2), "status": "completed"},
	}
	st.Data["runStatus"] = "completed"
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with runStatus=completed = %v, want nil", got)
	}
}

func TestPipelineResumePhase_ShipPipelineStatusCompleted_SuppressesBanner(t *testing.T) {
	branch := "feat/ship-pipeline-status-completed"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "completed"},
		map[string]any{"name": "pr", "status": "completed"},
	}
	st.Data["pipelineStatus"] = "completed"
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with pipelineStatus=completed = %v, want nil", got)
	}
}

func TestPipelineResumePhase_ExecuteBackwardCompat_AllWavesCompleted_SuppressesBanner(t *testing.T) {
	branch := "feat/exec-backcompat-all-completed"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// No runStatus key at all -- mirrors a state file written before Task 22.
	st.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "completed"},
		map[string]any{"number": float64(2), "status": "completed"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with no runStatus but all waves completed = %v, want nil", got)
	}
}

func TestPipelineResumePhase_ShipBackwardCompat_AllStepsTerminal_SuppressesBanner(t *testing.T) {
	branch := "feat/ship-backcompat-all-terminal"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// No pipelineStatus key at all -- mirrors a state file written before
	// Task 22.
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "completed"},
		map[string]any{"name": "pr", "status": "skipped"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with no pipelineStatus but all steps terminal = %v, want nil", got)
	}
}

func TestPipelineResumePhase_ShipBackwardCompat_ConditionalPendingStepTreatedAsTerminal(t *testing.T) {
	branch := "feat/ship-backcompat-conditional-pending"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// received-review/commit-fixes rest at pending forever when their
	// trigger condition never fires -- that carries a condition key and
	// must not block the all-terminal check, mirroring
	// shipValidatePipelineContract's own treatment of the same steps.
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "completed"},
		map[string]any{"name": "received-review", "status": "pending", "condition": "review.verdict == changes-requested"},
		map[string]any{"name": "pr", "status": "completed"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase with conditional pending step = %v, want nil", got)
	}
}

func TestPipelineResumePhase_ExecuteBackwardCompat_PartialWaves_BannerStillShown(t *testing.T) {
	branch := "feat/exec-backcompat-partial"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// No runStatus key, and not every wave is completed -- must not be
	// suppressed by the backward-compat fallback.
	st.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "completed"},
		map[string]any{"number": float64(2), "status": "failed"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	assertLines(t, pipelineResumePhase("startup", ""), []string{
		"Active execution: execute on " + branch + " (wave 1 of 2 complete)",
		"  Resume with: /execute --resume",
	})
}

func TestPipelineResumePhase_ShipBackwardCompat_PendingWithoutConditionBlocksSuppression(t *testing.T) {
	branch := "feat/ship-backcompat-pending-no-condition"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// No pipelineStatus key, and "pr" is pending with no condition key -- a
	// genuine stalled step, not a conditional resting state, so the banner
	// must still show.
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "completed"},
		map[string]any{"name": "pr", "status": "pending"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	assertLines(t, pipelineResumePhase("startup", ""), []string{
		"Active pipeline: ship on " + branch + " (last completed step 2: review)",
		"  Resume with: /ship --resume",
	})
}

func TestPipelineResumePhase_ShipBackwardCompat_FailedStepTreatedAsTerminal(t *testing.T) {
	branch := "feat/ship-backcompat-failed"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	// No pipelineStatus key. "review" is failed -- shipValidatePipelineContract
	// never flags failed steps as violations (cleanup only blocks on steps that
	// never reached ANY terminal state), so failed counts as terminal here too
	// and the banner must be suppressed, matching the mirrored contract.
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "completed"},
		map[string]any{"name": "review", "status": "failed"},
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Fatalf("pipelineResumePhase() = %v, want nil", got)
	}
}

// ---------------------------------------------------------------------------
// Plan resume banner (Task 7)
// ---------------------------------------------------------------------------

// activePlanState creates and writes an "active" plan state file (skillInvoked
// set, done absent) for branch, applying overrides to Data after the base
// fields are set. Returns the written *state.State so callers can read back
// its Path/RunID.
func activePlanState(t *testing.T, root, branch string, overrides map[string]any) *state.State {
	t.Helper()
	st, err := state.Init(root, "plan", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["planIntegrity"] = map[string]any{"skillInvoked": "2026-09-29T11:41:25Z"}
	for k, v := range overrides {
		st.Data[k] = v
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}
	return st
}

// TestPipelineResumePhase_PlanPostCompact pins the post-compact plan banner:
// it names the active run of this session, and nothing shows when the runs
// path cannot be read.
func TestPipelineResumePhase_PlanPostCompact(t *testing.T) {
	branch := "feat/plan-post-compact"
	root := gitFixture(t, branch)

	st := activePlanState(t, root, branch, map[string]any{
		"checkpoint":   map[string]any{"step": "3"},
		"planFilePath": "/abs/path/plans/x.md",
	})

	assertLines(t, pipelineResumePhase("compact", ""), []string{
		"Active plan (post-compact): step 3, branch " + branch + "; plan file: /abs/path/plans/x.md",
		"  If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first; its Session recovery rule selects the resume path.",
		"  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:\"" + state.RunID(st) + "\"}) then plan_support({action:\"evidence_digest\", runId:\"" + state.RunID(st) + "\"})",
		"  Custom plan instructions: none configured.",
	})

	t.Run("two active runs: the line names the run of this session", func(t *testing.T) {
		twoBranch := "feat/plan-two-runs"
		twoRoot := gitFixture(t, twoBranch)
		slug := state.SlugifyBranch(twoBranch)
		olderID := "plan-" + slug + "-20261026T100000Z"
		newerID := "plan-" + slug + "-20261026T110000Z"
		writePlanRun(t, twoRoot, olderID, map[string]any{
			"sessionId":     "s-1",
			"planFilePath":  "/abs/path/plans/older.md",
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-26T10:00:00Z"},
		})
		writePlanRun(t, twoRoot, newerID, map[string]any{
			"sessionId":     "s-2",
			"planFilePath":  "/abs/path/plans/newer.md",
			"planIntegrity": map[string]any{"skillInvoked": "2026-10-26T11:00:00Z"},
		})

		assertLines(t, pipelineResumePhase("compact", "s-1"), []string{
			"Active plan (post-compact): step 0, branch " + twoBranch + "; plan file: /abs/path/plans/older.md",
			"  If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first; its Session recovery rule selects the resume path.",
			"  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:\"" + olderID + "\"}) then plan_support({action:\"evidence_digest\", runId:\"" + olderID + "\"})",
			"  Custom plan instructions: none configured.",
		})
	})

	t.Run("runs path is a regular file: no line", func(t *testing.T) {
		fileRoot := gitFixture(t, "feat/plan-runs-is-file")
		mustMkdirAll(t, filepath.Join(fileRoot, paths.DataDir))
		mustWriteFile(t, filepath.Join(fileRoot, paths.DataDir, paths.RunsSubdir), "not a folder")

		if got := pipelineResumePhase("compact", "s-1"); got != nil {
			t.Errorf("pipelineResumePhase(compact) with a regular file as the runs path = %v, want nil", got)
		}
	})
}

// TestSessionStart_PlanBannerNamesRunOfSession proves the session-start hook
// passes the session_id of its stdin envelope to the post-compact plan
// banner: of two active runs, the banner names the run that the session
// stamped. It goes through Run with a real JSON envelope.
func TestSessionStart_PlanBannerNamesRunOfSession(t *testing.T) {
	branch := "feat/plan-banner-session"
	root := gitFixture(t, branch)
	t.Setenv("HOME", realPath(t, t.TempDir()))
	slug := state.SlugifyBranch(branch)
	olderID := "plan-" + slug + "-20261026T100000Z"
	newerID := "plan-" + slug + "-20261026T110000Z"
	active := map[string]any{"skillInvoked": "2026-10-26T10:00:00Z"}
	writePlanRun(t, root, olderID, map[string]any{"sessionId": "s-1", "planIntegrity": active})
	writePlanRun(t, root, newerID, map[string]any{"sessionId": "s-2", "planIntegrity": active})

	stdin := `{"hook_event_name":"SessionStart","source":"compact","session_id":"s-1"}`
	var out bytes.Buffer
	if code := Run("session-start", strings.NewReader(stdin), &out); code != 0 {
		t.Fatalf("Run(session-start) exit code = %d, want 0", code)
	}
	if want := `runId:"` + olderID + `"`; !strings.Contains(out.String(), want) {
		t.Errorf("session-start output lacks %q:\n%s", want, out.String())
	}
	if bad := newerID; strings.Contains(out.String(), bad) {
		t.Errorf("session-start output names the run of the other session %q:\n%s", bad, out.String())
	}
}

func TestPipelineResumePhase_PlanSuppressedOnStartup(t *testing.T) {
	branch := "feat/plan-startup"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, nil)

	if got := pipelineResumePhase("startup", ""); got != nil {
		t.Errorf("pipelineResumePhase(startup) = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanSuppressedOnClear(t *testing.T) {
	branch := "feat/plan-clear"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, nil)

	if got := pipelineResumePhase("clear", ""); got != nil {
		t.Errorf("pipelineResumePhase(clear) = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanSuppressedWhenDone(t *testing.T) {
	branch := "feat/plan-done"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "plan", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["planIntegrity"] = map[string]any{
		"skillInvoked": "2026-09-29T11:41:25Z",
		"done":         "2026-09-29T12:00:00Z",
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("compact", ""); got != nil {
		t.Errorf("pipelineResumePhase(compact) with done run = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanSuppressedWithoutSkillInvoked(t *testing.T) {
	branch := "feat/plan-no-skill-invoked"
	root := gitFixture(t, branch)

	st, err := state.Init(root, "plan", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Data["planIntegrity"] = map[string]any{}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("compact", ""); got != nil {
		t.Errorf("pipelineResumePhase(compact) without skillInvoked = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanSuppressedWhenStale(t *testing.T) {
	branch := "feat/plan-stale"
	root := gitFixture(t, branch)

	st := activePlanState(t, root, branch, nil)
	old := time.Now().Add(-(state.PlanRunLiveWindow + time.Hour))
	if err := os.Chtimes(st.Path, old, old); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("compact", ""); got != nil {
		t.Errorf("pipelineResumePhase(compact) with a stale plan state file = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanSuppressedBranchMismatch(t *testing.T) {
	branch := "feat"
	root := gitFixture(t, branch)
	// A run recorded for "feat/x" slugifies to "feat-x", which is a
	// different (longer) slug than plain "feat" — LatestPlanRun's exact-slug
	// match must not treat it as a superstring match.
	activePlanState(t, root, "feat/x", nil)

	if got := pipelineResumePhase("compact", ""); got != nil {
		t.Errorf("pipelineResumePhase(compact) with a plan-feat-x-* run on branch %q = %v, want nil", branch, got)
	}
}

func TestPipelineResumePhase_PlanCheckpointStepFixture(t *testing.T) {
	branch := "feat/plan-checkpoint-fixture"
	root := gitFixture(t, branch)

	activePlanState(t, root, branch, map[string]any{
		"checkpoint": map[string]any{
			"step":            "6.5",
			"iteration":       float64(1),
			"expectedWriters": []any{},
			"updatedAt":       "2026-09-29T12:05:00Z",
		},
	})

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.Contains(got[0], "step 6.5,") {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want it to contain %q", firstOrEmpty(got), "step 6.5,")
	}
}

func TestPipelineResumePhase_PlanMissingCheckpointPrintsStepZero(t *testing.T) {
	branch := "feat/plan-missing-checkpoint"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, nil)

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.Contains(got[0], "step 0,") {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want it to contain %q", firstOrEmpty(got), "step 0,")
	}
}

func TestPipelineResumePhase_PlanCheckpointNotObjectPrintsStepZero(t *testing.T) {
	branch := "feat/plan-checkpoint-not-object"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, map[string]any{"checkpoint": "not-an-object"})

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.Contains(got[0], "step 0,") {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want it to contain %q", firstOrEmpty(got), "step 0,")
	}
}

func TestPipelineResumePhase_PlanStepNotStringPrintsStepZero(t *testing.T) {
	branch := "feat/plan-step-not-string"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, map[string]any{
		"checkpoint": map[string]any{"step": float64(3)},
	})

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.Contains(got[0], "step 0,") {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want it to contain %q", firstOrEmpty(got), "step 0,")
	}
}

func TestPipelineResumePhase_PlanMissingPlanFilePathPrintsNone(t *testing.T) {
	branch := "feat/plan-missing-file-path"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, nil)

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.HasSuffix(got[0], "; plan file: none") {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want suffix %q", firstOrEmpty(got), "; plan file: none")
	}
}

func TestPipelineResumePhase_PlanFilePathWithSpecialCharsPrintedUnchanged(t *testing.T) {
	branch := "feat/plan-special-chars"
	root := gitFixture(t, branch)
	weird := "/abs/path/plans/x (draft).md"
	activePlanState(t, root, branch, map[string]any{"planFilePath": weird})

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || !strings.HasSuffix(got[0], "; plan file: "+weird) {
		t.Fatalf("pipelineResumePhase(compact)[0] = %q, want suffix %q", firstOrEmpty(got), "; plan file: "+weird)
	}
}

func TestPipelineResumePhase_PlanCorruptStateFileSilent(t *testing.T) {
	branch := "feat/plan-corrupt"
	root := gitFixture(t, branch)
	slug := state.SlugifyBranch(branch)

	runsDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(runsDir, "plan-"+slug+"-20260929T114125Z.json")
	if err := os.WriteFile(corrupt, []byte("{not valid json"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := pipelineResumePhase("compact", ""); got != nil {
		t.Errorf("pipelineResumePhase(compact) with a corrupt plan state file = %v, want nil", got)
	}
}

func TestPipelineResumePhase_PlanLinesFollowShipAndExecute(t *testing.T) {
	branch := "feat/plan-all-three"
	root := gitFixture(t, branch)

	shipSt, err := state.Init(root, "ship", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	shipSt.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": "in_progress"},
	}
	if err := state.Write(shipSt); err != nil {
		t.Fatal(err)
	}

	execSt, err := state.Init(root, "execute", branch, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	execSt.Data["waves"] = []any{
		map[string]any{"number": float64(1), "status": "in_progress"},
	}
	if err := state.Write(execSt); err != nil {
		t.Fatal(err)
	}

	planSt := activePlanState(t, root, branch, map[string]any{
		"checkpoint":   map[string]any{"step": "1"},
		"planFilePath": "/abs/path/plans/x.md",
	})

	assertLines(t, pipelineResumePhase("compact", ""), []string{
		"Active pipeline: ship on " + branch + " (paused at step 1: commit)",
		"  Resume with: /ship --resume",
		"Active execution (post-compact): execute on " + branch + " (wave 0 of 1 complete)",
		"  Resume with: /execute --resume",
		"Active plan (post-compact): step 1, branch " + branch + "; plan file: /abs/path/plans/x.md",
		"  If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first; its Session recovery rule selects the resume path.",
		"  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:\"" + state.RunID(planSt) + "\"}) then plan_support({action:\"evidence_digest\", runId:\"" + state.RunID(planSt) + "\"})",
		"  Custom plan instructions: none configured.",
	})
}

// ---------------------------------------------------------------------------
// Plan resume banner: custom instructions block (Task 13)
// ---------------------------------------------------------------------------

func TestPipelineResumePhase_PlanInstructionsConfigured(t *testing.T) {
	branch := "feat/plan-instructions-configured"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "[planStyle]\n"+
		"instructions = [\"always add before -> after for the changed flows\", \"Ask before adding a dependency.\"]\n")

	st := activePlanState(t, root, branch, map[string]any{
		"checkpoint":   map[string]any{"step": "5"},
		"planFilePath": "/abs/path/plans/x.md",
	})

	assertLines(t, pipelineResumePhase("compact", ""), []string{
		"Active plan (post-compact): step 5, branch " + branch + "; plan file: /abs/path/plans/x.md",
		"  If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first; its Session recovery rule selects the resume path.",
		"  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:\"" + state.RunID(st) + "\"}) then plan_support({action:\"evidence_digest\", runId:\"" + state.RunID(st) + "\"})",
		"  Custom plan instructions (follow them in every step):",
		"  1. always add before -> after for the changed flows",
		"  2. Ask before adding a dependency.",
	})
}

func TestPipelineResumePhase_PlanInstructionsNoneConfigured(t *testing.T) {
	branch := "feat/plan-instructions-none"
	root := gitFixture(t, branch)
	activePlanState(t, root, branch, nil)

	got := pipelineResumePhase("compact", "")
	if len(got) == 0 || got[len(got)-1] != "  Custom plan instructions: none configured." {
		t.Fatalf("pipelineResumePhase(compact) last line = %q, want %q", firstOrEmpty(got), "  Custom plan instructions: none configured.")
	}
}

// TestPipelineResumePhase_PlanInstructionsBrokenConfigSilent exercises a
// [style]/[planStyle] read failure: a local.toml that fails to parse as
// TOML. planStyleForHook must discard the error and fall back to
// commstyle's defaults (no instructions), not fail the hook.
func TestPipelineResumePhase_PlanInstructionsBrokenConfigSilent(t *testing.T) {
	branch := "feat/plan-instructions-broken-config"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "not valid toml {{{")

	st := activePlanState(t, root, branch, map[string]any{
		"checkpoint":   map[string]any{"step": "2"},
		"planFilePath": "/abs/path/plans/y.md",
	})

	assertLines(t, pipelineResumePhase("compact", ""), []string{
		"Active plan (post-compact): step 2, branch " + branch + "; plan file: /abs/path/plans/y.md",
		"  If the sdlc:plan skill instructions are not in context, invoke the sdlc:plan skill first; its Session recovery rule selects the resume path.",
		"  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:\"" + state.RunID(st) + "\"}) then plan_support({action:\"evidence_digest\", runId:\"" + state.RunID(st) + "\"})",
		"  Custom plan instructions: none configured.",
	})
}

// firstOrEmpty returns lines[0], or "" when lines is empty — a small helper
// to keep the Fatalf calls above single-expression.
func firstOrEmpty(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

// ---------------------------------------------------------------------------
// Compact recovery phase
// ---------------------------------------------------------------------------

func TestCompactRecoveryPhase_ConsumeSidecar(t *testing.T) {
	branch := "feat/recovery-consume"
	root := gitFixture(t, branch)
	slug := state.SlugifyBranch(branch)

	data := map[string]any{
		"pipeline":    "ship",
		"branch":      branch,
		"currentStep": "review",
	}
	if err := state.WriteRecoverySidecar(root, slug, data); err != nil {
		t.Fatal(err)
	}

	assertLines(t, compactRecoveryPhase(), []string{
		"Pipeline state recovered after compaction:",
		"  Pipeline: ship on " + branch,
		"  Current step: review",
	})

	sidecarPath := filepath.Join(root, paths.DataDir, paths.RunsSubdir, ".compact-recovery-"+slug+".json")
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Errorf("sidecar still exists after single-use consume: stat err=%v", err)
	}
}

func TestCompactRecoveryPhase_StaleSweep(t *testing.T) {
	branch := "feat/recovery-sweep"
	root := gitFixture(t, branch)
	execDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	mustMkdirAll(t, execDir)

	staleFiles := []string{".compact-recovery-otherslug.json", ".stop-block-count-otherslug.json"}
	freshFile := ".compact-recovery-freshslug.json"

	for _, name := range append(append([]string{}, staleFiles...), freshFile) {
		mustWriteFile(t, filepath.Join(execDir, name), "{}")
	}

	old := time.Now().Add(-(state.PlanRunLiveWindow + time.Hour))
	for _, name := range staleFiles {
		if err := os.Chtimes(filepath.Join(execDir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}

	compactRecoveryPhase()

	for _, name := range staleFiles {
		if _, err := os.Stat(filepath.Join(execDir, name)); !os.IsNotExist(err) {
			t.Errorf("stale sidecar %s still exists after 24h sweep", name)
		}
	}
	if _, err := os.Stat(filepath.Join(execDir, freshFile)); err != nil {
		t.Errorf("fresh sidecar %s was removed by 24h sweep: %v", freshFile, err)
	}
}

func TestCompactRecoveryPhase_LegacyCleanup(t *testing.T) {
	branch := "feat/recovery-legacy"
	root := gitFixture(t, branch)
	execDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	mustMkdirAll(t, execDir)
	legacyPath := filepath.Join(execDir, ".compact-recovery.json")
	mustWriteFile(t, legacyPath, "{}")

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(legacyPath, old, old); err != nil {
		t.Fatal(err)
	}

	compactRecoveryPhase()

	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Error("legacy sidecar older than 1h TTL still exists after cleanup")
	}
}

func TestCompactRecoveryPhase_LegacyCleanup_KeepsFresh(t *testing.T) {
	branch := "feat/recovery-legacy-fresh"
	root := gitFixture(t, branch)
	execDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	mustMkdirAll(t, execDir)
	legacyPath := filepath.Join(execDir, ".compact-recovery.json")
	mustWriteFile(t, legacyPath, "{}") // fresh mtime, well within TTL

	compactRecoveryPhase()

	if _, err := os.Stat(legacyPath); err != nil {
		t.Errorf("fresh legacy sidecar was removed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Worktree state links phase
//
// The sub-cases below fake mainRootFunc/activeRootFunc with two plain temp
// dirs (withMainRoot / withActiveRoot) — no real git involved — because the
// behavior under test (which entries get linked, dangling targets, existing
// entries, symlink failures) does not depend on git at all. The one
// exception, TestWorktreeLinksGitClean, builds a real repository and a real
// `git worktree add` linked worktree, mirroring binarySkewPhase's own
// real-git test convention, because "git status --porcelain stays empty" can
// only be verified against real git.
// ---------------------------------------------------------------------------

// withActiveRoot points activeRootFunc at root for the test's duration,
// mirroring withMainRoot above.
func withActiveRoot(t *testing.T, root string) {
	t.Helper()
	orig := activeRootFunc
	activeRootFunc = func() (string, error) { return root, nil }
	t.Cleanup(func() { activeRootFunc = orig })
}

func TestSessionStartWorktreeLinks(t *testing.T) {
	t.Run("main worktree produces no output and creates nothing", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		withMainRoot(t, root)
		withActiveRoot(t, root)

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil in the main worktree", got)
		}
		if _, err := os.Stat(filepath.Join(root, paths.DataDir)); !os.IsNotExist(err) {
			t.Errorf(".sdlc-v2/ should not be created when active root == main root")
		}
	})

	t.Run("linked worktree links every missing entry and creates each main-worktree folder", func(t *testing.T) {
		mainRoot := realPath(t, t.TempDir())
		activeRoot := realPath(t, t.TempDir())
		withMainRoot(t, mainRoot)
		withActiveRoot(t, activeRoot)

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil when every entry is freshly linked", got)
		}
		for _, entry := range paths.LinkedStateEntries {
			linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
			info, err := os.Lstat(linkPath)
			if err != nil {
				t.Fatalf("Lstat(%s): %v", entry, err)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("%s was not created as a symlink", entry)
			}
			target, err := os.Readlink(linkPath)
			if err != nil {
				t.Fatalf("Readlink(%s): %v", entry, err)
			}
			if want := filepath.Join(mainRoot, paths.DataDir, entry); target != want {
				t.Errorf("%s target = %q, want %q", entry, target, want)
			}
			mainTarget := filepath.Join(mainRoot, paths.DataDir, entry)
			info, err = os.Stat(mainTarget)
			if entry == paths.TimingsFile {
				if !os.IsNotExist(err) {
					t.Errorf("%s: main target must not be created for a file entry", entry)
				}
			} else if err != nil || !info.IsDir() {
				t.Errorf("%s: main-worktree folder not created: %v", entry, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(activeRoot, paths.DataDir, paths.ConfigFile)); !os.IsNotExist(err) {
			t.Error("config.toml must never be created by worktreeLinkPhase")
		}
	})

	t.Run("openspec-staging is linked in a linked worktree", func(t *testing.T) {
		mainRoot := realPath(t, t.TempDir())
		activeRoot := realPath(t, t.TempDir())
		withMainRoot(t, mainRoot)
		withActiveRoot(t, activeRoot)

		if got := worktreeLinkPhase(); got != nil {
			t.Fatalf("worktreeLinkPhase() = %q, want nil", got)
		}
		linkPath := filepath.Join(activeRoot, paths.DataDir, paths.OpenspecStagingSubdir)
		target, err := os.Readlink(linkPath)
		if err != nil {
			t.Fatalf("Readlink(openspec-staging): %v", err)
		}
		if want := filepath.Join(mainRoot, paths.DataDir, paths.OpenspecStagingSubdir); target != want {
			t.Errorf("openspec-staging target = %q, want %q", target, want)
		}
	})

	t.Run("existing real entry is kept, not replaced", func(t *testing.T) {
		mainRoot := realPath(t, t.TempDir())
		activeRoot := realPath(t, t.TempDir())
		withMainRoot(t, mainRoot)
		withActiveRoot(t, activeRoot)

		realDir := filepath.Join(activeRoot, paths.DataDir, paths.ReportsSubdir)
		mustMkdirAll(t, realDir)
		mustWriteFile(t, filepath.Join(realDir, "x.md"), "keep me")

		want := "sdlc: .sdlc-v2/" + paths.ReportsSubdir + " exists in this worktree — not linked to the main worktree"
		assertLines(t, worktreeLinkPhase(), []string{want})

		info, err := os.Lstat(realDir)
		if err != nil {
			t.Fatalf("Lstat: %v", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Error("existing real entry was replaced by a symlink")
		}
		if _, err := os.Stat(filepath.Join(realDir, "x.md")); err != nil {
			t.Errorf("file inside the existing real entry was lost: %v", err)
		}
	})

	t.Run("symlink error produces one line per entry and does not block the rest", func(t *testing.T) {
		mainRoot := realPath(t, t.TempDir())
		activeRoot := realPath(t, t.TempDir())
		withMainRoot(t, mainRoot)
		withActiveRoot(t, activeRoot)

		failing := paths.LinkedStateEntries[0]
		origSymlink := symlinkFunc
		symlinkFunc = func(oldname, newname string) error {
			if filepath.Base(newname) == failing {
				return errors.New("permission denied")
			}
			return origSymlink(oldname, newname)
		}
		t.Cleanup(func() { symlinkFunc = origSymlink })

		want := "sdlc: could not link .sdlc-v2/" + failing + ": permission denied"
		assertLines(t, worktreeLinkPhase(), []string{want})

		if _, err := os.Lstat(filepath.Join(activeRoot, paths.DataDir, failing)); !os.IsNotExist(err) {
			t.Error("an entry whose symlink creation failed must not exist on disk")
		}
		other := paths.LinkedStateEntries[1]
		info, err := os.Lstat(filepath.Join(activeRoot, paths.DataDir, other))
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("entry after the failing one was not linked (session must continue): err=%v info=%v", err, info)
		}
	})

	t.Run("second run creates nothing and prints nothing", func(t *testing.T) {
		mainRoot := realPath(t, t.TempDir())
		activeRoot := realPath(t, t.TempDir())
		withMainRoot(t, mainRoot)
		withActiveRoot(t, activeRoot)

		if got := worktreeLinkPhase(); got != nil {
			t.Fatalf("first run: got %q, want nil", got)
		}
		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("second run: got %q, want nil (idempotent)", got)
		}
	})

	t.Run("dangling wrong-target link is relinked and its main-worktree folder created", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		old := danglingTarget(t, entry)
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, old, linkPath)

		want := "sdlc: relinked .sdlc-v2/" + entry + " to the main worktree (old target " + old + " did not exist)"
		assertLines(t, worktreeLinkPhase(), []string{want})

		assertLinkTarget(t, linkPath, filepath.Join(mainRoot, paths.DataDir, entry))
		assertMainFolder(t, mainRoot, entry)
		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("second run: got %q, want nil (idempotent)", got)
		}
	})

	t.Run("correct dangling folder links get main-worktree folders, timings.json does not", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		for _, entry := range paths.LinkedStateEntries {
			mustSymlink(t, filepath.Join(mainRoot, paths.DataDir, entry), filepath.Join(activeRoot, paths.DataDir, entry))
		}

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil", got)
		}
		for _, entry := range paths.LinkedStateEntries {
			if entry == paths.TimingsFile {
				if _, err := os.Lstat(filepath.Join(mainRoot, paths.DataDir, entry)); !os.IsNotExist(err) {
					t.Errorf("%s: main target must not be created for a file entry", entry)
				}
				continue
			}
			assertMainFolder(t, mainRoot, entry)
		}
	})

	t.Run("live link to another path is kept with one advisory line", func(t *testing.T) {
		_, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		other := realPath(t, t.TempDir())
		mustWriteFile(t, filepath.Join(other, "x.md"), "user data")
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, other, linkPath)

		want := "sdlc: .sdlc-v2/" + entry + " links to " + other + ", not to the main worktree — kept"
		assertLines(t, worktreeLinkPhase(), []string{want})

		assertLinkTarget(t, linkPath, other)
		if _, err := os.Stat(filepath.Join(other, "x.md")); err != nil {
			t.Errorf("file behind the kept link was lost: %v", err)
		}
	})

	t.Run("wrong-target link that cannot be followed is kept with one advisory line", func(t *testing.T) {
		_, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		loopDir := realPath(t, t.TempDir())
		a, b := filepath.Join(loopDir, "a"), filepath.Join(loopDir, "b")
		mustSymlink(t, b, a)
		mustSymlink(t, a, b)
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, a, linkPath)

		want := "sdlc: .sdlc-v2/" + entry + " links to " + a + ", not to the main worktree — kept"
		assertLines(t, worktreeLinkPhase(), []string{want})
		assertLinkTarget(t, linkPath, a)
	})

	t.Run("remove failure during relink prints one line and keeps the old link", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		old := danglingTarget(t, entry)
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, old, linkPath)

		origRemove := removeFunc
		removeFunc = func(string) error { return errors.New("remove denied") }
		t.Cleanup(func() { removeFunc = origRemove })

		want := "sdlc: could not relink .sdlc-v2/" + entry + ": remove denied"
		assertLines(t, worktreeLinkPhase(), []string{want})

		assertLinkTarget(t, linkPath, old)
		if _, err := os.Lstat(filepath.Join(mainRoot, paths.DataDir, entry)); !os.IsNotExist(err) {
			t.Error("main-worktree folder must not be created after a failed remove")
		}
		assertMainFolder(t, mainRoot, paths.RunsSubdir)
		// The entries after the failing one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)
	})

	t.Run("symlink failure during relink prints one line and the next session links the entry", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, danglingTarget(t, entry), linkPath)

		origSymlink := symlinkFunc
		symlinkFunc = func(oldname, newname string) error {
			if filepath.Base(newname) == entry {
				return errors.New("symlink denied")
			}
			return origSymlink(oldname, newname)
		}
		t.Cleanup(func() { symlinkFunc = origSymlink })

		want := "sdlc: could not relink .sdlc-v2/" + entry + ": symlink denied"
		assertLines(t, worktreeLinkPhase(), []string{want})

		if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
			t.Error("after a failed symlink call the entry must be missing")
		}
		if _, err := os.Lstat(filepath.Join(mainRoot, paths.DataDir, entry)); !os.IsNotExist(err) {
			t.Error("main-worktree folder must not be created after a failed symlink call")
		}
		assertMainFolder(t, mainRoot, paths.RunsSubdir)
		// The entries after the failing one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)

		symlinkFunc = origSymlink
		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("next session: got %q, want nil", got)
		}
		assertLinkTarget(t, linkPath, filepath.Join(mainRoot, paths.DataDir, entry))
		assertMainFolder(t, mainRoot, entry)
	})

	t.Run("mkdir failure after relink prints the relinked line then the mkdir line", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		old := danglingTarget(t, entry)
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, old, linkPath)
		failMkdirFor(t, entry)

		assertLines(t, worktreeLinkPhase(), []string{
			"sdlc: relinked .sdlc-v2/" + entry + " to the main worktree (old target " + old + " did not exist)",
			"sdlc: could not create .sdlc-v2/" + entry + " in the main worktree: mkdir denied",
		})
		assertLinkTarget(t, linkPath, filepath.Join(mainRoot, paths.DataDir, entry))
		if _, err := os.Lstat(filepath.Join(mainRoot, paths.DataDir, entry)); !os.IsNotExist(err) {
			t.Error("main-worktree folder must not exist after a failed mkdir call")
		}
		// The entries after the failing one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)
	})

	t.Run("mkdir failure for a new link prints one line and keeps the link", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		failMkdirFor(t, entry)

		want := "sdlc: could not create .sdlc-v2/" + entry + " in the main worktree: mkdir denied"
		assertLines(t, worktreeLinkPhase(), []string{want})

		assertLinkTarget(t, filepath.Join(activeRoot, paths.DataDir, entry), filepath.Join(mainRoot, paths.DataDir, entry))
		assertMainFolder(t, mainRoot, paths.RunsSubdir)
		// The entries after the failing one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)
	})

	t.Run("mkdir failure for a correct dangling link prints one line", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		linkPath := filepath.Join(activeRoot, paths.DataDir, entry)
		mustSymlink(t, filepath.Join(mainRoot, paths.DataDir, entry), linkPath)
		failMkdirFor(t, entry)

		want := "sdlc: could not create .sdlc-v2/" + entry + " in the main worktree: mkdir denied"
		assertLines(t, worktreeLinkPhase(), []string{want})
		assertLinkTarget(t, linkPath, filepath.Join(mainRoot, paths.DataDir, entry))
		// The entries after the failing one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)
	})

	t.Run("main-worktree folder path that is a dangling link prints one line and is not created", func(t *testing.T) {
		mainRoot, activeRoot := linkedWorktreeFixture(t)
		entry := paths.ReportsSubdir
		mainTarget := filepath.Join(mainRoot, paths.DataDir, entry)
		mustSymlink(t, danglingTarget(t, entry), mainTarget)

		var mkdirCalls []string
		origMkdir := mkdirAllFunc
		mkdirAllFunc = func(path string, perm os.FileMode) error {
			mkdirCalls = append(mkdirCalls, path)
			return origMkdir(path, perm)
		}
		t.Cleanup(func() { mkdirAllFunc = origMkdir })

		want := "sdlc: .sdlc-v2/" + entry + " in the main worktree is a link that points nowhere. Start a session in the main worktree to remove it."
		assertLines(t, worktreeLinkPhase(), []string{want})

		for _, p := range mkdirCalls {
			if p == mainTarget {
				t.Errorf("mkdir must not be called for a main-worktree path that is a dangling link")
			}
		}
		info, err := os.Lstat(mainTarget)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("main-worktree dangling link must be left in place: err=%v", err)
		}
		assertLinkTarget(t, filepath.Join(activeRoot, paths.DataDir, entry), mainTarget)
		// The entries after this one are still linked and get their folders.
		assertMainFolder(t, mainRoot, paths.HistorySubdir)
	})

	// The usual case for every linked worktree after the first: the
	// main-worktree entry already exists, so ensureMainFolder does nothing.
	existingMain := []struct {
		name  string
		setup func(t *testing.T, mainTarget string)
	}{
		{"a real folder", func(t *testing.T, mainTarget string) {
			mustMkdirAll(t, mainTarget)
			mustWriteFile(t, filepath.Join(mainTarget, "x.md"), "keep me")
		}},
		{"a live link to a folder", func(t *testing.T, mainTarget string) {
			elsewhere := realPath(t, t.TempDir())
			mustWriteFile(t, filepath.Join(elsewhere, "x.md"), "keep me")
			mustSymlink(t, elsewhere, mainTarget)
		}},
	}
	for _, tc := range existingMain {
		t.Run("main-worktree entry that is "+tc.name+" gets no mkdir call and no line", func(t *testing.T) {
			mainRoot, activeRoot := linkedWorktreeFixture(t)
			entry := paths.ReportsSubdir
			mainTarget := filepath.Join(mainRoot, paths.DataDir, entry)
			tc.setup(t, mainTarget)

			var mkdirCalls []string
			origMkdir := mkdirAllFunc
			mkdirAllFunc = func(path string, perm os.FileMode) error {
				mkdirCalls = append(mkdirCalls, path)
				return origMkdir(path, perm)
			}
			t.Cleanup(func() { mkdirAllFunc = origMkdir })

			if got := worktreeLinkPhase(); got != nil {
				t.Errorf("worktreeLinkPhase() = %q, want nil", got)
			}
			for _, p := range mkdirCalls {
				if p == mainTarget {
					t.Errorf("mkdir was called for the existing main-worktree entry %s", mainTarget)
				}
			}
			if data, err := os.ReadFile(filepath.Join(mainTarget, "x.md")); err != nil || string(data) != "keep me" {
				t.Errorf("content of the existing main-worktree entry changed: %q, %v", data, err)
			}
			assertLinkTarget(t, filepath.Join(activeRoot, paths.DataDir, entry), mainTarget)
		})
	}
}

// linkedWorktreeFixture returns two temp dirs, a main root and an active
// root, and points both root seams at them, so worktreeLinkPhase runs its
// linked-worktree branch.
func linkedWorktreeFixture(t *testing.T) (mainRoot, activeRoot string) {
	t.Helper()
	mainRoot = realPath(t, t.TempDir())
	activeRoot = realPath(t, t.TempDir())
	withMainRoot(t, mainRoot)
	withActiveRoot(t, activeRoot)
	return mainRoot, activeRoot
}

// assertLinkTarget fails the test unless linkPath is a symlink whose target
// is want.
func assertLinkTarget(t *testing.T, linkPath, want string) {
	t.Helper()
	got, err := os.Readlink(linkPath)
	if err != nil {
		t.Fatalf("Readlink(%s): %v", linkPath, err)
	}
	if got != want {
		t.Errorf("%s target = %q, want %q", linkPath, got, want)
	}
}

// assertMainFolder fails the test unless <mainRoot>/.sdlc-v2/<entry> is a
// real folder.
func assertMainFolder(t *testing.T, mainRoot, entry string) {
	t.Helper()
	info, err := os.Lstat(filepath.Join(mainRoot, paths.DataDir, entry))
	if err != nil || !info.IsDir() {
		t.Errorf("%s: main-worktree folder not created: %v", entry, err)
	}
}

// failMkdirFor makes mkdirAllFunc fail with "mkdir denied" for a path whose
// last element is entry, for the test's duration. Other paths are created.
func failMkdirFor(t *testing.T, entry string) {
	t.Helper()
	orig := mkdirAllFunc
	mkdirAllFunc = func(path string, perm os.FileMode) error {
		if filepath.Base(path) == entry {
			return errors.New("mkdir denied")
		}
		return orig(path, perm)
	}
	t.Cleanup(func() { mkdirAllFunc = orig })
}

// mustSymlink creates a symlink at link that points to target. The target
// does not need to exist.
func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	mustMkdirAll(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}

// mainCheckoutFixture returns a temp dir that looks like a main checkout:
// its .git is a folder. It points both root seams at that dir.
func mainCheckoutFixture(t *testing.T) string {
	t.Helper()
	root := realPath(t, t.TempDir())
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	withMainRoot(t, root)
	withActiveRoot(t, root)
	return root
}

// danglingTarget returns a path that ends with /.sdlc-v2/<entry> and does
// not exist, like the target of a link that a deleted linked worktree left.
func danglingTarget(t *testing.T, entry string) string {
	t.Helper()
	return filepath.Join(realPath(t, t.TempDir()), "gone-worktree", paths.DataDir, entry)
}

func TestIsMainCheckout(t *testing.T) {
	t.Run("git folder", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if !isMainCheckout(root) {
			t.Error("isMainCheckout() = false, want true when .git is a folder")
		}
	})
	t.Run("git file", func(t *testing.T) {
		root := t.TempDir()
		mustWriteFile(t, filepath.Join(root, ".git"), "gitdir: /elsewhere/.git/worktrees/x\n")
		if isMainCheckout(root) {
			t.Error("isMainCheckout() = true, want false when .git is a file")
		}
	})
	t.Run("no git entry", func(t *testing.T) {
		if isMainCheckout(t.TempDir()) {
			t.Error("isMainCheckout() = true, want false when .git is missing")
		}
	})
}

func TestSessionStartMainWorktreeLinks(t *testing.T) {
	t.Run("main checkout creates no link and no data folder", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		// A main root that differs from the active root must not make the
		// phase link: the .git folder decides.
		withMainRoot(t, realPath(t, t.TempDir()))

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil", got)
		}
		if _, err := os.Lstat(filepath.Join(root, paths.DataDir)); !os.IsNotExist(err) {
			t.Errorf(".sdlc-v2/ must not be created in the main checkout: err=%v", err)
		}
	})

	t.Run("dangling link with a matching target is removed", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		var want []string
		for _, entry := range paths.LinkedStateEntries {
			mustSymlink(t, danglingTarget(t, entry), filepath.Join(root, paths.DataDir, entry))
			want = append(want, "sdlc: removed dangling link .sdlc-v2/"+entry)
		}

		assertLines(t, worktreeLinkPhase(), want)

		for _, entry := range paths.LinkedStateEntries {
			if _, err := os.Lstat(filepath.Join(root, paths.DataDir, entry)); !os.IsNotExist(err) {
				t.Errorf("%s still exists after cleanup: err=%v", entry, err)
			}
		}
	})

	t.Run("live link is kept with an advisory line", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		entry := paths.RunsSubdir
		target := filepath.Join(realPath(t, t.TempDir()), "other", paths.DataDir, entry)
		mustMkdirAll(t, target)
		linkPath := filepath.Join(root, paths.DataDir, entry)
		mustSymlink(t, target, linkPath)

		want := "sdlc: .sdlc-v2/" + entry + " in the main worktree is a link to " + target + " — kept; the main worktree must hold real state folders"
		assertLines(t, worktreeLinkPhase(), []string{want})

		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("live link must stay in place: err=%v info=%v", err, info)
		}
	})

	t.Run("dangling link with a foreign target is kept with an advisory line", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		entry := paths.ReportsSubdir
		target := filepath.Join(realPath(t, t.TempDir()), "unmounted-volume", entry)
		linkPath := filepath.Join(root, paths.DataDir, entry)
		mustSymlink(t, target, linkPath)

		want := "sdlc: .sdlc-v2/" + entry + " in the main worktree is a link to " + target + " — kept; the main worktree must hold real state folders"
		assertLines(t, worktreeLinkPhase(), []string{want})

		if _, err := os.Lstat(linkPath); err != nil {
			t.Errorf("dangling link with a foreign target must stay in place: %v", err)
		}
	})

	t.Run("link loop is kept with an advisory line", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		entry := paths.StateArtifactsSubdir
		dataDir := filepath.Join(root, paths.DataDir)
		linkPath := filepath.Join(dataDir, entry)
		loopPath := filepath.Join(dataDir, "loop-back")
		// entry -> loop-back -> entry: os.Stat fails with ELOOP, not ErrNotExist.
		mustSymlink(t, loopPath, linkPath)
		mustSymlink(t, linkPath, loopPath)

		want := "sdlc: .sdlc-v2/" + entry + " in the main worktree is a link to " + loopPath + " — kept; the main worktree must hold real state folders"
		assertLines(t, worktreeLinkPhase(), []string{want})

		if _, err := os.Lstat(linkPath); err != nil {
			t.Errorf("link loop must stay in place: %v", err)
		}
	})

	t.Run("remove failure prints one line and the phase continues", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		failing := paths.LinkedStateEntries[0]
		next := paths.LinkedStateEntries[1]
		mustSymlink(t, danglingTarget(t, failing), filepath.Join(root, paths.DataDir, failing))
		mustSymlink(t, danglingTarget(t, next), filepath.Join(root, paths.DataDir, next))

		origRemove := removeFunc
		removeFunc = func(name string) error {
			if filepath.Base(name) == failing {
				return errors.New("permission denied")
			}
			return origRemove(name)
		}
		t.Cleanup(func() { removeFunc = origRemove })

		assertLines(t, worktreeLinkPhase(), []string{
			"sdlc: could not remove dangling link .sdlc-v2/" + failing + ": permission denied",
			"sdlc: removed dangling link .sdlc-v2/" + next,
		})

		if _, err := os.Lstat(filepath.Join(root, paths.DataDir, failing)); err != nil {
			t.Errorf("link whose removal failed must still exist: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, paths.DataDir, next)); !os.IsNotExist(err) {
			t.Errorf("entry after the failing one was not removed: err=%v", err)
		}
	})

	t.Run("real file and real folder are left unchanged without a line", func(t *testing.T) {
		root := mainCheckoutFixture(t)
		realDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
		realFile := filepath.Join(root, paths.DataDir, paths.TimingsFile)
		mustMkdirAll(t, realDir)
		mustWriteFile(t, filepath.Join(realDir, "run.json"), "keep me")
		mustWriteFile(t, realFile, "{}")

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil for real entries", got)
		}
		if b, err := os.ReadFile(filepath.Join(realDir, "run.json")); err != nil || string(b) != "keep me" {
			t.Errorf("file inside the real folder changed: content=%q err=%v", b, err)
		}
		if b, err := os.ReadFile(realFile); err != nil || string(b) != "{}" {
			t.Errorf("real file changed: content=%q err=%v", b, err)
		}
	})

	t.Run("git file with equal roots does nothing", func(t *testing.T) {
		root := realPath(t, t.TempDir())
		mustWriteFile(t, filepath.Join(root, ".git"), "gitdir: /elsewhere/.git/worktrees/x\n")
		withMainRoot(t, root)
		withActiveRoot(t, root)
		entry := paths.RunsSubdir
		linkPath := filepath.Join(root, paths.DataDir, entry)
		mustSymlink(t, danglingTarget(t, entry), linkPath)

		if got := worktreeLinkPhase(); got != nil {
			t.Errorf("worktreeLinkPhase() = %q, want nil", got)
		}
		if _, err := os.Lstat(linkPath); err != nil {
			t.Errorf("link must stay when .git is a file and the roots are equal: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, paths.DataDir, paths.ReportsSubdir)); !os.IsNotExist(err) {
			t.Errorf("no entry may be created: err=%v", err)
		}
	})
}

// TestWorktreeLinksGitClean pins the worktree-state-links spec's "Git status
// stays clean" requirement against a real `git worktree add` linked
// worktree — mainRootFunc/activeRootFunc are left at their real
// worktree.MainRoot/worktree.ActiveRoot defaults, which resolve via actual
// git subprocess calls keyed off the process cwd, so only a real repository
// exercises this path.
func TestWorktreeLinksGitClean(t *testing.T) {
	branch := "feat/worktree-links-clean"
	mainDir := gitFixture(t, branch)

	// Track the same .sdlc-v2/.gitignore wildcard-ignore convention
	// internal/tools/setup.go writes for a real project (and
	// internal/openspec/stage_test.go already duplicates as a test
	// literal), so the symlinks worktreeLinkPhase creates are ignored the
	// same way a real checkout would ignore them.
	mustMkdirAll(t, filepath.Join(mainDir, paths.DataDir))
	mustWriteFile(t, filepath.Join(mainDir, paths.DataDir, paths.GitignoreFile),
		"# >>> sdlc-v2 managed (do not edit) — selective ignores\n*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n# <<< sdlc-v2 managed\n")
	mustWriteFile(t, filepath.Join(mainDir, paths.DataDir, paths.ConfigFile), "")
	runGit(t, mainDir, "add",
		filepath.Join(paths.DataDir, paths.GitignoreFile),
		filepath.Join(paths.DataDir, paths.ConfigFile))
	runGit(t, mainDir, "-c", "user.email=hooks-test@example.com", "-c", "user.name=hooks-test",
		"commit", "-q", "-m", "track sdlc-v2 gitignore and config")

	linkedDir := filepath.Join(t.TempDir(), "linked")
	runGit(t, mainDir, "worktree", "add", "-b", "feat/worktree-links-clean-linked", linkedDir)
	linkedDir = realPath(t, linkedDir)
	chdir(t, linkedDir)

	if got := worktreeLinkPhase(); got != nil {
		t.Fatalf("worktreeLinkPhase() = %q, want nil (every entry freshly linked)", got)
	}

	if status := runGit(t, linkedDir, "status", "--porcelain"); status != "" {
		t.Errorf("git status --porcelain not clean after linking:\n%s", status)
	}

	info, err := os.Lstat(filepath.Join(linkedDir, paths.DataDir, paths.ConfigFile))
	if err != nil {
		t.Fatalf("Lstat(config.toml): %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("config.toml must never become a symlink")
	}
}

// ---------------------------------------------------------------------------
// OpenSpec phase
// ---------------------------------------------------------------------------

func TestOpenSpecPhase_ZeroChanges(t *testing.T) {
	branch := "feat/openspec-zero"
	root := gitFixture(t, branch)
	mustMkdirAll(t, filepath.Join(root, "openspec"))
	mustWriteFile(t, filepath.Join(root, "openspec", "config.yaml"), "{}")

	assertLines(t, openSpecPhase(), []string{
		"OpenSpec: INITIALIZED — verified via openspec/config.yaml (0 specs, 0 active changes)",
	})
}

func TestOpenSpecPhase_OneChange_ReadyForPlan(t *testing.T) {
	branch := "feat/openspec-one"
	root := gitFixture(t, branch)
	changeDir := filepath.Join(root, "openspec", "changes", "add-widget")
	mustMkdirAll(t, changeDir)
	mustWriteFile(t, filepath.Join(root, "openspec", "config.yaml"), "{}")
	mustWriteFile(t, filepath.Join(changeDir, "proposal.md"), "# proposal\n")
	mustWriteFile(t, filepath.Join(changeDir, "tasks.md"), "- [ ] task one\n- [ ] task two\n")

	assertLines(t, openSpecPhase(), []string{
		`OpenSpec: INITIALIZED (openspec/config.yaml, 0 specs) · active: change "add-widget" (ready for implementation (2 tasks), 0 delta specs)`,
		"  Plan with: /plan --from-openspec add-widget",
		"  Or full pipeline: /ship (after planning)",
	})
}

// ---------------------------------------------------------------------------
// Git context phase
// ---------------------------------------------------------------------------

func TestGitContextPhase_CleanAndDirty(t *testing.T) {
	branch := "feat/git-context"
	root := gitFixture(t, branch)

	t.Run("clean", func(t *testing.T) {
		assertLines(t, gitContextPhase(), []string{"Git: branch " + branch + " (clean) [snapshot]"})
	})

	t.Run("dirty", func(t *testing.T) {
		mustWriteFile(t, filepath.Join(root, "new-file.txt"), "x")
		assertLines(t, gitContextPhase(), []string{"Git: branch " + branch + " (1 file modified) [snapshot]"})
	})
}

// ---------------------------------------------------------------------------
// Jira cache phase
// ---------------------------------------------------------------------------

func TestJiraCachePhase(t *testing.T) {
	fakeHome := realPath(t, t.TempDir())
	t.Setenv("HOME", fakeHome)

	siteDir := filepath.Join(fakeHome, ".sdlc-cache", "jira", "cleeng_atlassian_net")
	mustMkdirAll(t, siteDir)

	writeCacheFile := func(name string, ageHours float64, maxAgeHours float64) {
		cache := map[string]any{
			"lastUpdated": time.Now().Add(-time.Duration(ageHours * float64(time.Hour))).UTC().Format(time.RFC3339Nano),
			"maxAgeHours": maxAgeHours,
		}
		raw, err := json.Marshal(cache)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(siteDir, name), string(raw))
	}

	writeCacheFile("INT.json", 2, 24)   // fresh
	writeCacheFile("OPS.json", 48, 24)  // stale
	writeCacheFile("PERM.json", 240, 0) // permanent

	joined := strings.Join(jiraCachePhase(), "\n")
	for _, want := range []string{
		"Jira cache: INT@cleeng_atlassian_net (last updated 2h ago, TTL 24h)",
		"Jira cache: OPS@cleeng_atlassian_net (stale — 2 days ago, TTL 24h) — refresh with /jira --force-refresh",
		"Jira cache: PERM@cleeng_atlassian_net (last updated 10 days ago, permanent)",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("jiraCachePhase output missing %q\ngot:\n%s", want, joined)
		}
	}
}

// ---------------------------------------------------------------------------
// Ship config phase
// ---------------------------------------------------------------------------

// TestShipConfigPhase pins the summary of a [ship] section that holds a steps
// table, a preset, a skip list, a bump level and thresholds.
func TestShipConfigPhase(t *testing.T) {
	branch := "feat/ship-config"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	raw := "[ship]\n" +
		"steps = { review = true, commit = true, execute = false, archive-openspec = false, pr = false, learnings-commit = false }\n" +
		"preset = \"A\"\n" +
		"skip = [\"docs\"]\n" +
		"bump = \"minor\"\n" +
		"reviewThreshold = 80\n"
	mustWriteFile(t, localPath, raw)

	assertLines(t, shipConfigPhase(), []string{
		`Ship config: steps ["commit","review"], preset full, skip ["docs"], bump minor, threshold 80`,
	})
}

// TestShipConfigPhase_OldStepList pins that a ship.steps list (the old
// shape) renders a pointer to /setup instead of the list.
func TestShipConfigPhase_OldStepList(t *testing.T) {
	branch := "feat/ship-config-old-list"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "[ship]\nsteps = [\"review\", \"commit\"]\n")

	assertLines(t, shipConfigPhase(), []string{
		`Ship config: steps (old list shape — run /setup --only ship)`,
	})
}

// TestShipConfigPhase_StepTableDefaults pins that a step table starts from
// the built-in step set and applies only the listed flags on top.
func TestShipConfigPhase_StepTableDefaults(t *testing.T) {
	branch := "feat/ship-config-step-table"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "[ship]\nsteps = { harden = true }\n")

	wantSteps, err := json.Marshal(shipmeta.OrderSteps([]string{"learnings-commit", "pr", "harden", "archive-openspec", "review", "commit", "execute"}))
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, shipConfigPhase(), []string{
		"Ship config: steps " + string(wantSteps),
	})
}

// ---------------------------------------------------------------------------
// Communication style phase
// ---------------------------------------------------------------------------

func TestCommunicationStylePhase_Defaults(t *testing.T) {
	branch := "feat/commstyle-defaults"
	gitFixture(t, branch)

	want := commstyle.FromSections(nil, nil)
	assertLines(t, communicationStylePhase(), []string{
		"sdlc communication style: audience=functional  standard=plain-language  tone=direct  language=English  terms=none",
		commstyle.ChatGuide(want),
	})
}

// TestCommunicationStylePhase_SettingsAndLegacyWarning exercises the
// settings line, a legacy [planStyle] fallback warning, and a configured
// technicalTerms list together — the exact scenario in this task's
// Contract example.
func TestCommunicationStylePhase_SettingsAndLegacyWarning(t *testing.T) {
	branch := "feat/commstyle-settings"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "[style]\n"+
		"writingStandard = \"ste\"\n"+
		"tone = \"direct\"\n"+
		"technicalTerms = [\"logging\", \"routing\"]\n"+
		"\n[planStyle]\n"+
		"audience = \"functional\"\n")

	want := commstyle.FromSections(
		map[string]any{"writingStandard": "ste", "tone": "direct", "technicalTerms": []any{"logging", "routing"}},
		map[string]any{"audience": "functional"},
	)

	assertLines(t, communicationStylePhase(), []string{
		"sdlc communication style: audience=functional  standard=ste  tone=direct  language=English  terms=logging, routing",
		"  warning: planStyle.audience moved to [style]; move it there (the value still works)",
		commstyle.ChatGuide(want),
	})
}

// TestCommunicationStylePhase_BrokenConfigDegradesToDefaults exercises a
// [style]/[planStyle] read failure: a local.toml that fails to parse as
// TOML. planStyleForHook must discard the error and fall back to
// commstyle's defaults, not fail the hook.
func TestCommunicationStylePhase_BrokenConfigDegradesToDefaults(t *testing.T) {
	branch := "feat/commstyle-broken-config"
	root := gitFixture(t, branch)

	localPath := filepath.Join(root, paths.DataDir, "local.toml")
	mustMkdirAll(t, filepath.Dir(localPath))
	mustWriteFile(t, localPath, "not valid toml {{{")

	want := commstyle.FromSections(nil, nil)
	assertLines(t, communicationStylePhase(), []string{
		"sdlc communication style: audience=functional  standard=plain-language  tone=direct  language=English  terms=none",
		commstyle.ChatGuide(want),
	})
}

func TestCommunicationStylePhase_MainRootUnresolvedIsSilent(t *testing.T) {
	chdir(t, realPath(t, t.TempDir()))
	if got := communicationStylePhase(); got != nil {
		t.Errorf("communicationStylePhase() = %q, want no lines when the main root cannot be resolved", got)
	}
}

// TestSessionStart_CommunicationStyleLineFollowsPlanRouting pins the append
// point: the Contract places the communication-style block directly below
// the "Plan mode routing:" header line.
func TestSessionStart_CommunicationStyleLineFollowsPlanRouting(t *testing.T) {
	branch := "feat/commstyle-ordering"
	gitFixture(t, branch)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.PlainText, "\n"), "\n")

	const planRoutingLine = "Plan mode routing: always invoke plan via the Skill tool when plan mode is active."
	idx := -1
	for i, l := range lines {
		if l == planRoutingLine {
			idx = i
			break
		}
	}
	if idx == -1 {
		t.Fatalf("%q not found in header:\n%q", planRoutingLine, lines)
	}
	if idx+1 >= len(lines) || !strings.HasPrefix(lines[idx+1], "sdlc communication style: ") {
		t.Fatalf("line after %q = %q, want the communication-style settings line", planRoutingLine, lines[idx+1])
	}
}

// TestSessionStart_CommunicationStyleOnEveryHookSource pins the Acceptance
// Criteria: the block appears on every SessionStart source, not only
// startup.
func TestSessionStart_CommunicationStyleOnEveryHookSource(t *testing.T) {
	branch := "feat/commstyle-sources"
	gitFixture(t, branch)
	t.Setenv("HOME", realPath(t, t.TempDir()))

	for _, source := range []string{"startup", "clear", "compact"} {
		t.Run(source, func(t *testing.T) {
			out, err := sessionStart(HookCtx{}, Event{Source: source})
			if err != nil {
				t.Fatalf("sessionStart(%s) returned error: %v", source, err)
			}
			if !strings.Contains(out.PlainText, "sdlc communication style: ") {
				t.Errorf("sessionStart(%s) missing the communication-style settings line:\n%s", source, out.PlainText)
			}
			if !strings.Contains(out.PlainText, "<sdlc_communication_style>") {
				t.Errorf("sessionStart(%s) missing the <sdlc_communication_style> block:\n%s", source, out.PlainText)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Per-phase fail-open isolation (a defect in one phase must not blank the
// header or any other phase's output)
// ---------------------------------------------------------------------------

func TestSessionStart_PhaseIsolation(t *testing.T) {
	branch := "feat/phase-isolation"
	root := gitFixture(t, branch)
	t.Setenv("HOME", realPath(t, t.TempDir()))
	slug := state.SlugifyBranch(branch)

	// Break the pipeline-resume phase's input: a ship-state file matching
	// the state filename grammar, but containing invalid JSON, so
	// state.Find returns a parse error and pipelineResumePhase must
	// degrade to no lines rather than propagate the failure.
	execDir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)
	mustMkdirAll(t, execDir)
	mustWriteFile(t, filepath.Join(execDir, "ship-"+slug+"-20260101T000000Z.json"), "{not valid json")

	// A healthy OpenSpec fixture, so a working phase's output is verifiable
	// alongside the broken one.
	mustMkdirAll(t, filepath.Join(root, "openspec"))
	mustWriteFile(t, filepath.Join(root, "openspec", "config.yaml"), "{}")

	out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
	if err != nil {
		t.Fatalf("sessionStart returned error: %v", err)
	}
	if strings.Contains(out.PlainText, "Active pipeline:") {
		t.Errorf("corrupt ship-state should not surface a pipeline-resume line:\n%s", out.PlainText)
	}
	if !strings.Contains(out.PlainText, "OpenSpec: INITIALIZED") {
		t.Errorf("healthy openspec phase output missing despite unrelated phase failure:\n%s", out.PlainText)
	}
	if !strings.Contains(out.PlainText, "Plan mode routing:") {
		t.Errorf("header line missing despite unrelated phase failure:\n%s", out.PlainText)
	}
}

// ---------------------------------------------------------------------------
// Compact-only deferred-tool-schema resume line (session_start.go lines 62-69)
// ---------------------------------------------------------------------------

func TestSessionStart_CompactDeferredToolSchemaLine(t *testing.T) {
	// Isolate from any real repo/plugin/config so the only resume-section
	// output comes from the compact-only block under test.
	chdir(t, realPath(t, t.TempDir()))
	t.Setenv("HOME", realPath(t, t.TempDir()))

	wantSubstr := "After compaction, re-fetch deferred tool schemas via ToolSearch (plan_mark, plan_support, etc.)."

	t.Run("compact source includes deferred-tool-schema line", func(t *testing.T) {
		out, err := sessionStart(HookCtx{}, Event{Source: "compact"})
		if err != nil {
			t.Fatalf("sessionStart returned error: %v", err)
		}
		if !strings.Contains(out.PlainText, wantSubstr) {
			t.Errorf("sessionStart(source=compact) missing deferred-tool-schema line:\n%s", out.PlainText)
		}
	})

	t.Run("non-compact source omits deferred-tool-schema line", func(t *testing.T) {
		out, err := sessionStart(HookCtx{}, Event{Source: "startup"})
		if err != nil {
			t.Fatalf("sessionStart returned error: %v", err)
		}
		if strings.Contains(out.PlainText, wantSubstr) {
			t.Errorf("sessionStart(source=startup) unexpectedly contains deferred-tool-schema line:\n%s", out.PlainText)
		}
	})
}

// ---------------------------------------------------------------------------
// small fixture-writing helpers
// ---------------------------------------------------------------------------

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSessionStart_WaitLogSources: each row of the session start table, through
// the appendSessionWait seam and a real prune of both logs.
func TestSessionStart_WaitLogSources(t *testing.T) {
	old := time.Now().UTC().AddDate(-2, 0, 0).Format(time.RFC3339)
	cases := []struct {
		source     string
		wantLogged bool
		wantPruned bool
	}{
		{"startup", true, true},
		{"clear", true, false},
		{"compact", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			root := dataRoot(t)
			withAttentionSeams(t, root, "feat/x", nil)
			if err := history.AppendWait(root, history.WaitRecord{Timestamp: old, Kind: history.WaitKindSessionStart, Session: "old", Start: old}); err != nil {
				t.Fatal(err)
			}
			if err := history.AppendUsage(root, history.UsageRecord{Timestamp: old}); err != nil {
				t.Fatal(err)
			}
			got := stubSessionWait(t, nil)

			waitLogPhase(tc.source, "s1")
			if tc.wantLogged != (len(*got) == 1) {
				t.Fatalf("logged %d records, want logged=%v", len(*got), tc.wantLogged)
			}
			if tc.wantLogged {
				r := (*got)[0]
				if r.Kind != history.WaitKindSessionStart || r.Session != "s1" || r.Start == "" || r.End != "" {
					t.Errorf("record = %+v, want a session-start for s1", r)
				}
			}
			waits, _, _ := history.ReadWaits(root)
			usage, _, _ := history.ReadUsage(root)
			wantKept := 1
			if tc.wantPruned {
				wantKept = 0
			}
			if len(waits) != wantKept || len(usage) != wantKept {
				t.Errorf("after %s: %d waits, %d usage records, want %d each", tc.source, len(waits), len(usage), wantKept)
			}
		})
	}
}

// TestSessionStart_WaitLogEmptySession: no session ID, no record, no prune.
func TestSessionStart_WaitLogEmptySession(t *testing.T) {
	root := dataRoot(t)
	withAttentionSeams(t, root, "feat/x", nil)
	got := stubSessionWait(t, nil)
	waitLogPhase("startup", "")
	if len(*got) != 0 {
		t.Errorf("logged %+v, want nothing", *got)
	}
}

// TestSessionStart_WaitLogFailureKeepsOutput: a failing appendSessionWait or a
// panicking one leaves the session start output unchanged.
func TestSessionStart_WaitLogFailureKeepsOutput(t *testing.T) {
	root := dataRoot(t)
	withAttentionSeams(t, root, "feat/x", nil)
	chdir(t, root)

	stubSessionWait(t, nil)
	base, err := sessionStart(HookCtx{SessionID: "s1"}, Event{Source: "clear"})
	if err != nil {
		t.Fatal(err)
	}

	stubSessionWait(t, errors.New("disk full"))
	failed, err := sessionStart(HookCtx{SessionID: "s1"}, Event{Source: "clear"})
	if err != nil {
		t.Fatal(err)
	}
	if failed.PlainText != base.PlainText || failed.ExitCode != base.ExitCode {
		t.Errorf("output changed on a log failure:\n%q\nvs\n%q", failed.PlainText, base.PlainText)
	}

	appendSessionWait = func(string, history.WaitRecord) error { panic("boom") }
	panicked, err := sessionStart(HookCtx{SessionID: "s1"}, Event{Source: "clear"})
	if err != nil {
		t.Fatal(err)
	}
	if panicked.PlainText != base.PlainText {
		t.Errorf("output changed on a log panic:\n%q\nvs\n%q", panicked.PlainText, base.PlainText)
	}
}
