package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/commstyle"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/discovery"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/frontmatter"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// BuildCommit and BuildTime are the sdlc binary's build metadata, surfaced
// in the session-start header alongside PluginVersion. cmd/sdlc's main()
// wires these from version.GetBuildInfo() before dispatching to Run; they
// default to "unknown" for the same reason PluginVersion does.
var (
	BuildCommit = "unknown"
	BuildTime   = "unknown"
)

// sessionStart is the "session-start" hook handler. It outputs the plugin
// version, skill count, and project context (pipeline resume, OpenSpec, git
// status, Jira cache, ship config) as plain text for Claude Code's
// SessionStart system-reminder.
// ctx.SessionID selects the plan run that the post-compact plan banner names.
//
// Every phase below degrades independently and silently on error — a
// problem in one phase (missing repo, unreadable cache, corrupt state file)
// never suppresses another phase's output, mirroring the JS source's
// per-phase try/catch structure. Phases that can panic on unexpected input
// are wrapped with recover() for the same reason; safePhase's fail-open
// convention is documented on its own doc comment below.
func sessionStart(ctx HookCtx, event Event) (Output, error) {
	var header []string

	pluginRoot, rootOK := safeResolvePluginRoot()
	if rootOK {
		count := safeCountSkills(pluginRoot)
		pluginJSONVersion := safeReadPluginJSONVersion(pluginRoot)
		header = append(header, fmt.Sprintf("sdlc: v%s (plugin v%s, commit %s, built %s) (%d skills loaded)", PluginVersion, pluginJSONVersion, BuildCommit, BuildTime, count))
		// unknownPluginVersion means plugin.json could not be read, so nothing
		// is known to differ. The line sits directly after the header, before the
		// commit warning of binarySkewPhase.
		if pluginJSONVersion != unknownPluginVersion && pluginJSONVersion != PluginVersion {
			header = append(header, fmt.Sprintf("sdlc: binary v%s does not match plugin v%s — run /plugin marketplace update, then claude plugin update sdlc, then re-open the session", PluginVersion, pluginJSONVersion))
		}
	}

	// Header lines that sit beside the version line each get their own
	// safeStringsPhase call, directly below this comment: independent of
	// rootOK, and a failure in one never blanks another.
	header = append(header, safeStringsPhase("binary-skew", binarySkewPhase)...)
	// The ignore file comes before the backlog: the backlog asks git whether it
	// ignores the item directory.
	header = append(header, safeStringsPhase("ignore-rules", ignoreRulesPhase)...)
	header = append(header, safeStringsPhase("deferred-backlog", deferredBacklogPhase)...)
	header = append(header, safeStringsPhase("dashboard", dashboardPhase)...)

	header = append(header, "Plan mode routing: always invoke plan via the Skill tool when plan mode is active.")
	header = append(header, safeStringsPhase("communication-style", communicationStylePhase)...)

	// Judgment call (Task 37, Ruling B leaves this open): the ruling only
	// says to skip "the skill-count line" when resolvePluginRoot fails.
	// Printing this line with an empty root string would be equally
	// dishonest, so it is omitted together with the skill-count line rather
	// than shown with a blank value.
	if rootOK {
		header = append(header, fmt.Sprintf("sdlc plugin root: %s", pluginRoot))
	}

	var resume []string
	resume = append(resume, safeStringsPhase("pipeline-resume", func() []string { return pipelineResumePhase(event.Source, ctx.SessionID) })...)
	resume = append(resume, safeStringsPhase("compact-recovery", compactRecoveryPhase)...)
	resume = append(resume, safeStringsPhase("worktree-links", worktreeLinkPhase)...)
	resume = append(resume, safeStringsPhase("openspec", openSpecPhase)...)
	resume = append(resume, safeStringsPhase("git", gitContextPhase)...)
	resume = append(resume, safeStringsPhase("jira-cache", jiraCachePhase)...)
	resume = append(resume, safeStringsPhase("ship-config", shipConfigPhase)...)
	// waitLogPhase returns no lines. safeRunPhase recovers a panic, so a log or
	// prune failure never changes this output.
	safeRunPhase("wait-log", func() { waitLogPhase(event.Source, ctx.SessionID) })

	// Fires on every compaction, independent of pipeline/sidecar state: a
	// compacted SKILL.md body loses its deferred-tool references, so any
	// skill relying on ToolSearch (plan, execute, ...) needs a reliably
	// injected reminder to re-fetch them, not one gated on ship/execute
	// pipeline recovery data existing.
	if event.Source == sourceCompact {
		resume = append(resume, "After compaction, re-fetch deferred tool schemas via ToolSearch (plan_mark, plan_support, etc.).")
	}

	lines := make([]string, 0, len(header)+len(resume))
	lines = append(lines, header...)
	lines = append(lines, resume...)

	return Output{PlainText: strings.Join(lines, "\n") + "\n", ExitCode: 0}, nil
}

// waitLogPhase logs the session start and prunes the history logs by source:
// startup logs and prunes, clear logs only, compact does nothing. Every error
// is ignored.
func waitLogPhase(source, sid string) {
	if source == sourceCompact || sid == "" {
		return
	}
	mainRoot, err := mainRootFunc()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	ts := now.Format(time.RFC3339)
	_ = appendSessionWait(mainRoot, history.WaitRecord{Timestamp: ts, Kind: history.WaitKindSessionStart, Session: sid, Start: ts})
	if source != sourceStartup {
		return
	}
	cutoff := now.AddDate(0, -history.RetentionMonths, 0)
	_, _ = history.PruneOlderThan(history.UsagePath(mainRoot), cutoff)
	_, _ = history.PruneOlderThan(history.WaitsPath(mainRoot), cutoff)
}

// safeStringsPhase runs fn and recovers any panic, logging it to stderr and
// returning nil (i.e. the phase contributes no lines) instead of letting the
// panic escape. This is the per-phase equivalent of the JS source's
// try { ... } catch { /* degrade */ } blocks: a defect in one phase must
// never blank out the header or any other phase's output.
func safeStringsPhase(name string, fn func() []string) (lines []string) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "[sdlc/session-start] %s: panic: %v\n", name, r)
		}
	}()
	return fn()
}

// safeRunPhase is safeStringsPhase for a phase that returns no lines.
func safeRunPhase(name string, fn func()) {
	_ = safeStringsPhase(name, func() []string { fn(); return nil })
}

func safeResolvePluginRoot() (root string, ok bool) {
	defer func() { recover() }()
	return resolvePluginRoot()
}

// safeReadPluginJSONVersion is readPluginJSONVersion with a recover. It fails
// open: a panic gives unknownPluginVersion, the same value as a plugin.json that
// cannot be read, so the banner still prints and shows no mismatch warning.
func safeReadPluginJSONVersion(pluginRoot string) (version string) {
	defer func() {
		if recover() != nil {
			version = unknownPluginVersion
		}
	}()
	return readPluginJSONVersionFunc(pluginRoot)
}

func safeCountSkills(pluginRoot string) (count int) {
	defer func() { recover() }()
	return countUserInvocableSkills(pluginRoot)
}

// resolveActiveWorktreeSafe returns a best-effort "current worktree"
// directory for git operations, never failing. worktree.ActiveRoot returns
// (\"\", err) by design (see internal/worktree's doc comment) so that most
// callers can decide how to react; the JS source's own "Safe"-suffixed
// helpers never throw, always falling back to the raw cwd. This is that
// fallback for the hook package, where every phase must degrade rather than
// abort.
//
// Resolution goes through activeRootFunc (gitseam.go) rather than calling
// worktree.ActiveRoot directly, so tests can fake it without shelling out
// to real git.
func resolveActiveWorktreeSafe() string {
	if root, err := activeRootFunc(); err == nil && root != "" {
		return root
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return ""
}

// ---------------------------------------------------------------------------
// Phase: plugin root + skill count (Ruling B)
// ---------------------------------------------------------------------------

// pluginWalkSkipDirs prunes directories that can never contain a plugin
// manifest but can be very large (vendored checkouts, node_modules), mirroring
// plan.go's skillWalkSkipDirs convention for the same ~/.claude/plugins walk.
var pluginWalkSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".cache":       true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
}

// resolvePluginRoot locates the installed sdlc plugin's root directory (the
// one containing .claude-plugin/plugin.json and, typically, a skills/
// subdirectory). Unlike the JS hook, which derives this trivially from
// __dirname, a compiled Go binary has no notion of "the directory containing
// this script" that also doubles as the plugin root — so this is a genuine
// port gap (Task 37, Ruling B), resolved via five strategies, in this order:
//
//  1. CLAUDE_PLUGIN_ROOT, when <root>/.claude-plugin/plugin.json exists. Claude
//     Code sets it for hooks, and it names the exact plugin that is running.
//  2. Walk up from the running binary's own directory, looking for
//     .claude-plugin/plugin.json. This covers the case where the compiled
//     binary lives inside the plugin's own repo, which doubles as the
//     installed plugin root when marketplace.json declares source: ".".
//  3. Walk up from the current working directory, looking for
//     .claude-plugin/plugin.json.
//  4. Walk up from the current working directory looking for
//     .claude-plugin/marketplace.json instead, and resolve its declared
//     "sdlc" plugin source path relative to that directory. This covers this
//     very repo's own layout: the repo root's .claude-plugin/ holds only
//     marketplace.json (source: "./plugins/sdlc"), so the actual
//     plugin.json lives one level down and strategies 2 and 3 never find it
//     from the repo root. An object source (for example git-subdir) names a
//     remote checkout, not a folder here, so it is skipped.
//  5. Fall back to walking ~/.claude/plugins for a directory whose own
//     .claude-plugin/plugin.json declares name "sdlc" (this binary's own
//     plugin name), mirroring plan.go's resolveSkillTemplate convention for
//     locating installed plugin content.
//
// Returns ("", false) if none resolve — callers must fail open (skip the
// output that depends on it) rather than print a fake or empty root.
func resolvePluginRoot() (string, bool) {
	if envRoot := os.Getenv("CLAUDE_PLUGIN_ROOT"); envRoot != "" {
		if fi, err := os.Stat(filepath.Join(envRoot, ".claude-plugin", "plugin.json")); err == nil && !fi.IsDir() {
			return envRoot, true
		}
	}
	if exe, err := os.Executable(); err == nil {
		if root, ok := walkUpForPluginManifest(filepath.Dir(exe)); ok {
			return root, true
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		if root, ok := walkUpForPluginManifest(cwd); ok {
			return root, true
		}
		if root, ok := walkUpForMarketplacePluginRoot(cwd, "sdlc"); ok {
			return root, true
		}
	}
	return findPluginByNameUnderHome("sdlc")
}

// walkUpForMarketplacePluginRoot walks upward from start looking for a
// .claude-plugin/marketplace.json that declares a plugin named pluginName,
// and resolves that plugin's relative "source" path to a directory
// containing its own .claude-plugin/plugin.json.
func walkUpForMarketplacePluginRoot(start, pluginName string) (string, bool) {
	dir := start
	for {
		if root, ok := marketplacePluginSource(dir, pluginName); ok {
			return root, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// marketplacePluginSource reads dir/.claude-plugin/marketplace.json (if any)
// and returns the resolved, existing plugin root for pluginName's declared
// source path.
func marketplacePluginSource(dir, pluginName string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "marketplace.json"))
	if err != nil {
		return "", false
	}
	var manifest struct {
		Plugins []struct {
			Name   string          `json:"name"`
			Source json.RawMessage `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return "", false
	}
	for _, p := range manifest.Plugins {
		if p.Name != pluginName {
			continue
		}
		// A string source is a folder path. An object source (git-subdir and
		// the like) is a remote checkout, so it has no folder to walk to. A null
		// source decodes to an empty string, which names no folder either.
		var source string
		if err := json.Unmarshal(p.Source, &source); err != nil || source == "" {
			continue
		}
		candidate := filepath.Join(dir, filepath.FromSlash(source))
		if fi, err := os.Stat(filepath.Join(candidate, ".claude-plugin", "plugin.json")); err == nil && !fi.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// walkUpForPluginManifest walks upward from start looking for a directory
// containing .claude-plugin/plugin.json, returning that directory.
func walkUpForPluginManifest(start string) (string, bool) {
	dir := start
	for {
		manifest := filepath.Join(dir, ".claude-plugin", "plugin.json")
		if fi, err := os.Stat(manifest); err == nil && !fi.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// findPluginByNameUnderHome walks ~/.claude/plugins looking for a directory
// whose .claude-plugin/plugin.json declares the given plugin name.
func findPluginByNameUnderHome(name string) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	pluginsRoot := filepath.Join(home, ".claude", "plugins")

	var found string
	_ = filepath.WalkDir(pluginsRoot, func(p string, d os.DirEntry, err error) error {
		if found != "" {
			return filepath.SkipAll
		}
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			if pluginWalkSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "plugin.json" || filepath.Base(filepath.Dir(p)) != ".claude-plugin" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var manifest struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &manifest); err != nil {
			return nil
		}
		if manifest.Name == name {
			found = filepath.Dir(filepath.Dir(p)) // parent of .claude-plugin
		}
		return nil
	})

	if found == "" {
		return "", false
	}
	return found, true
}

// countUserInvocableSkills counts skills/*/SKILL.md files under pluginRoot
// whose YAML frontmatter declares "user-invocable: true".
func countUserInvocableSkills(pluginRoot string) int {
	skillsDir := filepath.Join(pluginRoot, "skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return 0
	}

	count := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(skillsDir, e.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		meta, _, err := frontmatter.Parse(raw)
		if err != nil {
			continue
		}
		if v, ok := meta["user-invocable"].(bool); ok && v {
			count++
		}
	}
	return count
}

// unknownPluginVersion is the version text of the banner when plugin.json gives
// no usable version. It turns the mismatch warning off.
const unknownPluginVersion = "?"

// pluginJSONMaxBytes caps how much of plugin.json readPluginJSONVersion reads.
// The file is a small manifest that this hook reads on each session start, so
// the cap belongs to this file and is not tied to the read caps of the tools.
const pluginJSONMaxBytes = 1 << 20

// versionTextMax is the longest version text, in bytes, that the banner shows.
const versionTextMax = 64

// readPluginJSONVersionFunc is the test seam of safeReadPluginJSONVersion.
var readPluginJSONVersionFunc = readPluginJSONVersion

// readPluginJSONVersion returns the version of <root>/.claude-plugin/plugin.json,
// or unknownPluginVersion on any read, size, parse, type or shape failure. The
// accepted shape is the one of the PD7 check. A hook never blocks a session, so no
// failure returns an error.
func readPluginJSONVersion(root string) string {
	f, err := os.Open(filepath.Join(root, ".claude-plugin", "plugin.json"))
	if err != nil {
		return unknownPluginVersion
	}
	defer f.Close()
	// Read one byte past the cap so a file over the cap is told apart from a
	// file of exactly the cap.
	raw, err := io.ReadAll(io.LimitReader(f, pluginJSONMaxBytes+1))
	if err != nil || len(raw) > pluginJSONMaxBytes {
		return unknownPluginVersion
	}
	var manifest struct {
		Version any `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return unknownPluginVersion
	}
	v, ok := manifest.Version.(string)
	if !ok || len(v) > versionTextMax || !discovery.IsSemver(v) {
		return unknownPluginVersion
	}
	return v
}

// ---------------------------------------------------------------------------
// Phase: binary skew (self-host only)
// ---------------------------------------------------------------------------

// selfHostLauncherRel is the path, relative to a worktree root, of this
// plugin's launcher script. It exists only in the plugin's own source
// repository, so its presence marks the working project as the self-host
// case. In a downstream repository "the repo is ahead of the deployed binary"
// means nothing, so binarySkewPhase must stay silent there.
var selfHostLauncherRel = filepath.Join("plugins", "sdlc", "bin", "sdlc-launcher.sh")

// binarySkewPhase warns when the deployed binary was built from a different
// commit than the checkout this session runs in. After a source change, the
// running MCP server keeps the old behavior until `task deploy` is re-run and
// the plugin is reloaded (issues #22 and #48).
//
// Every failure path returns nil (no line, no error): missing git, not a
// repository, unborn or detached HEAD, or a BuildCommit that is not a real
// commit. Hooks must never block a session (sdlc-launcher.sh), so silence is
// the only failure mode. The cost is one local git process (no network, no
// gh), and it is spawned only after the launcher check passes, so downstream
// repositories never pay for it.
func binarySkewPhase() []string {
	// "unknown" is the un-wired default (always the value under go test) and
	// "dev" is version.GetBuildInfo's no-VCS fallback. Neither is a commit, so
	// a "mismatch" against them says nothing about the deployed binary.
	switch BuildCommit {
	case "", "unknown", "dev":
		return nil
	}

	dir := resolveActiveWorktreeSafe()
	if dir == "" {
		return nil
	}
	if fi, err := os.Stat(filepath.Join(dir, selfHostLauncherRel)); err != nil || fi.IsDir() {
		return nil
	}

	// One process answers both questions. "--short" cannot be used here: it
	// puts rev-parse in single-revision mode, so the ref name cannot be asked
	// in the same call. The full sha is shortened below to 7 characters, the
	// length version.GetBuildInfo truncates BuildCommit to.
	out, err := execx.Run("git", []string{"rev-parse", "HEAD", "--abbrev-ref", "HEAD"}, execx.Options{Dir: dir})
	if err != nil {
		return nil
	}
	parts := strings.Split(out, "\n")
	if len(parts) != 2 {
		return nil
	}
	head, ref := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if head == "" || ref == "HEAD" { // "HEAD" means detached
		return nil
	}

	// Prefix match, not equality: BuildCommit is at most 7 characters, while
	// head is the full sha.
	if strings.HasPrefix(head, BuildCommit) {
		return nil
	}
	if len(head) > 7 {
		head = head[:7]
	}
	return []string{fmt.Sprintf("sdlc: deployed binary is behind this repo (binary %s, HEAD %s) — run `task deploy`", BuildCommit, head)}
}

// ---------------------------------------------------------------------------
// Phase: ignore rules
// ---------------------------------------------------------------------------

// ignoreRulesPhase adds each missing rule of this version to .sdlc-v2/.gitignore
// of the ACTIVE worktree, so no person runs /sdlc:setup after a plugin update. It
// prints one line when it wrote the file, because the worktree now has a change
// that the person did not make, and one line when it could not. It is silent when
// the file is current, and it starts no process.
func ignoreRulesPhase() []string {
	root := resolveActiveWorktreeSafe()
	if root == "" {
		return nil
	}
	changed, err := tools.SyncDataGitignore(root)
	switch {
	case err != nil:
		return []string{fmt.Sprintf("sdlc: .sdlc-v2/.gitignore was not updated (%s) — correct the cause, then start a new session", items.MaskLine(err.Error()))}
	case changed:
		return []string{"sdlc: added the missing rules to .sdlc-v2/.gitignore — commit this file, or let the next /sdlc:commit do it"}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Phase: deferred backlog
// ---------------------------------------------------------------------------

// itemsIgnoredFunc asks git whether it ignores the item directory of a
// worktree. Tests replace it so no git process runs.
var itemsIgnoredFunc = gitx.ItemsIgnored

// itemsDirRel is the item directory as the lines of the session start name it.
const itemsDirRel = paths.ItemsRelDir

// deferredBacklogPhase points at the triage skill when the item directory holds
// open deferred items. Each item is one file under .sdlc-v2/items/, written at
// creation time, so the directory — not any pipeline state file — is the source
// of truth for what is still open. The line names the skill, not a tool:
// /sdlc:deferred is what a person runs next.
//
// It reads the ACTIVE worktree. The item files are committed, so a linked
// worktree holds the files of its own branch and shows the count of that branch.
//
// Lines, in order:
//   - the count of open deferred items; nothing when the count is 0 (there is
//     no "0 deferred" line)
//   - one line when item files cannot be read, with the name of the file
//   - one line when git cannot answer the ignore check, or one line when git
//     ignores the directory; both only when at least one item file exists
//
// A directory that cannot be read gives one warning line and no other line.
// The phase never returns an error: a failed read or check gives a line, so it
// is never silent. The cost is one local git process (only when an item file
// exists) and one directory read; no network, no gh.
func deferredBacklogPhase() []string {
	root := resolveActiveWorktreeSafe()
	if root == "" {
		return nil
	}
	list, err := items.Scan(root, "")
	if err != nil {
		return []string{fmt.Sprintf("sdlc: deferred items cannot be read (%s) — check the access rights of %s", items.MaskLine(err.Error()), itemsDirRel)}
	}

	var lines []string
	n := 0
	for _, g := range list.Groups {
		if g.Root.Kind == items.KindDeferred {
			n++
		}
	}
	if n > 0 {
		lines = append(lines, fmt.Sprintf("sdlc: %d deferred item%s open — run /sdlc:deferred to triage", n, pluralS(n)))
	}

	if line := unreadableItemsLine(list.Skipped); line != "" {
		lines = append(lines, line)
	}

	if len(list.Groups) > 0 {
		if line := itemsIgnoredLine(root); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// unreadableItemsLine returns the line for the files that items.Scan skipped, or
// "" when it skipped none.
func unreadableItemsLine(skipped []items.Skipped) string {
	switch len(skipped) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("sdlc: 1 item file cannot be read — open %s/%s", itemsDirRel, items.MaskLine(skipped[0].Name))
	default:
		return fmt.Sprintf("sdlc: %d item files cannot be read — the first is %s/%s", len(skipped), itemsDirRel, items.MaskLine(skipped[0].Name))
	}
}

// itemsIgnoredLine returns the line about the ignore rule of the item
// directory, or "" when git does not ignore it. ignoreRulesPhase ran before, so
// the cause is a rule that sdlc does not manage, such as one in the .gitignore of
// the project. A failed check gives a line, so a failed check is never silent.
func itemsIgnoredLine(root string) string {
	ignored, err := itemsIgnoredFunc(root)
	if err != nil {
		return fmt.Sprintf("sdlc: git cannot check the ignore rule of %s (%s) — run git status", itemsDirRel, items.MaskLine(err.Error()))
	}
	if ignored {
		return fmt.Sprintf("sdlc: git ignores %s/, so other contributors do not see your items — %s", itemsDirRel, tools.IgnoredItemsAdvice(root))
	}
	return ""
}

// ---------------------------------------------------------------------------
// Phase: dashboard registration + auto-start
// ---------------------------------------------------------------------------

// dashboardDepsFunc resolves the Deps dashboardPhase passes to
// dashboard.Ensure. Defaults to dashboard.DefaultDeps; tests substitute a
// fake so the phase's health probes and process spawn never touch the real
// network or OS, keeping the phase fast and deterministic.
var dashboardDepsFunc = dashboard.DefaultDeps

// dashboardPhase registers the main worktree root with the local dashboard
// on every session start (startup, clear, and compact alike — Roots() is
// what drives the dashboard page's repo list, so a repo must stay registered
// independent of whether this particular session auto-starts the server),
// and — only when the user's [dashboard] autoStart is true — starts the
// shared dashboard server and prints its address.
//
// RegisterRoot anchors to the MAIN worktree, unlike deferredBacklogPhase
// above, which reads the active worktree: a session started inside a linked worktree must still register the
// one repo root the dashboard page shows, not the linked path. A
// RegisterRoot failure (unwritable cache dir, ...) is silent, matching this
// file's fail-open convention — it has no banner of its own to report on.
//
// Ensure is called with Wait:false: a session start must never block on the
// dashboard server coming up, only on it being asked to start. Ensure's own
// health probe makes a second call (another session, a clear, a compaction)
// a no-op rather than a second spawn, as long as a matching server already
// answers on the configured port.
func dashboardPhase() []string {
	root, err := mainRootFunc()
	if err != nil || root == "" {
		return nil
	}
	_ = dashboard.RegisterRoot(root, time.Now())

	settings, err := dashboard.ReadSettings(root)
	if err != nil {
		return []string{fmt.Sprintf("sdlc dashboard: not started — %v", err)}
	}
	if !settings.AutoStart {
		return nil
	}

	res, err := dashboard.Ensure(dashboardDepsFunc(), dashboard.EnsureOpts{
		Root:    root,
		Port:    settings.Port,
		Version: PluginVersion,
		Wait:    false,
	})
	if err != nil {
		return []string{fmt.Sprintf("sdlc dashboard: not started — %v", err)}
	}
	return []string{fmt.Sprintf("sdlc dashboard: %s", res.URL)}
}

// ---------------------------------------------------------------------------
// Phase: pipeline resume detection (ship/execute state)
// ---------------------------------------------------------------------------

// pipelineResumePhase returns the resume banner lines of the ship, execute
// and plan runs of the current branch. sessionID selects the plan run of
// this session (see planResumeLines); an empty sessionID selects the newest
// active plan run.
func pipelineResumePhase(source, sessionID string) []string {
	root, err := worktree.MainRoot()
	if err != nil {
		return nil
	}
	branch, err := gitx.CurrentBranch(resolveActiveWorktreeSafe())
	if err != nil || branch == "" || branch == "HEAD" {
		return nil
	}

	var lines []string
	lines = append(lines, shipResumeLines(root, branch)...)
	lines = append(lines, executeResumeLines(root, branch, source)...)
	lines = append(lines, planResumeLines(root, branch, source, sessionID)...)
	return lines
}

// sameWorktree reports whether stateData's recorded worktree (if any)
// resolves to the same real path as the active worktree. It fails open
// (returns true — keep showing the banner) when the field is absent (state
// files written before Task 9 added it) or on any resolution error, mirroring
// session-start.js's own sameWorktree helper exactly.
func sameWorktree(data map[string]any) bool {
	wt, _ := data["worktree"].(string)
	if wt == "" {
		return true
	}
	a, err := filepath.EvalSymlinks(wt)
	if err != nil {
		return true
	}
	b, err := filepath.EvalSymlinks(resolveActiveWorktreeSafe())
	if err != nil {
		return true
	}
	return a == b
}

func shipResumeLines(root, branch string) []string {
	st, err := state.Find(root, "ship", branch)
	if err != nil || st == nil {
		return nil
	}
	// Primary check: shipStateCleanup/shipStateCleanupPipeline (Task 22,
	// internal/tools/ship_state.go) stamp pipelineStatus:"completed" on a
	// terminal run instead of deleting the state file, so a completed run's
	// state now survives for later reads (e.g. /harden) without also
	// resurrecting this resume banner.
	if status, _ := st.Data["pipelineStatus"].(string); status == "completed" {
		return nil
	}
	steps, ok := st.Data["steps"].([]any)
	if !ok {
		return nil
	}
	// Backward compat: state files written before Task 22 never carry
	// pipelineStatus. Fall back to the same terminal-state predicate as
	// shipValidatePipelineContract (internal/tools/ship_state.go): every step
	// must be out of in_progress, and out of pending unless it carries a
	// condition key (received-review/commit-fixes rest at pending forever
	// when their trigger never fires — that is their normal resting state,
	// not a stall).
	if _, hasPipelineStatus := st.Data["pipelineStatus"]; !hasPipelineStatus && shipStepsAllTerminal(steps) {
		return nil
	}

	inProgressIdx, lastCompletedIdx := -1, -1
	for i, s := range steps {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		status, _ := sm["status"].(string)
		if status == "in_progress" && inProgressIdx == -1 {
			inProgressIdx = i
		}
		if status == "completed" {
			lastCompletedIdx = i
		}
	}

	idx := lastCompletedIdx
	inProgress := false
	if inProgressIdx != -1 {
		idx = inProgressIdx
		inProgress = true
	}
	if idx == -1 {
		return nil
	}

	if !sameWorktree(st.Data) {
		return nil
	}

	sm, _ := steps[idx].(map[string]any)
	name, _ := sm["name"].(string)
	if name == "" {
		if id, ok := sm["id"].(string); ok && id != "" {
			name = id
		} else {
			name = "unknown"
		}
	}

	stepIndex := idx + 1
	var label string
	if inProgress {
		label = fmt.Sprintf("paused at step %d: %s", stepIndex, name)
	} else {
		label = fmt.Sprintf("last completed step %d: %s", stepIndex, name)
	}

	return []string{
		fmt.Sprintf("Active pipeline: ship on %s (%s)", branch, label),
		"  Resume with: /ship --resume",
	}
}

// shipStepsAllTerminal mirrors shipValidatePipelineContract's terminal-state
// predicate (internal/tools/ship_state.go) for pre-Task-22 state files: a
// step is non-terminal (and so blocks treating the run as done) when it is
// in_progress, or pending without a condition key. A pending step that does
// carry a condition key (a conditional-by-design step whose trigger never
// fired) counts as terminal, same as completed/skipped/failed.
func shipStepsAllTerminal(steps []any) bool {
	if len(steps) == 0 {
		return false
	}
	for _, s := range steps {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		status, _ := sm["status"].(string)
		_, hasCondition := sm["condition"]
		if status == "in_progress" || (status == "pending" && !hasCondition) {
			return false
		}
	}
	return true
}

func executeResumeLines(root, branch, source string) []string {
	st, err := state.Find(root, "execute", branch)
	if err != nil || st == nil {
		return nil
	}
	// Primary check: execute_state.go's cleanup action (Task 22) stamps
	// runStatus:"completed" on a terminal run instead of deleting the state
	// file, so a completed run's state now survives for later reads without
	// also resurrecting this resume banner.
	if status, _ := st.Data["runStatus"].(string); status == "completed" {
		return nil
	}
	waves, ok := st.Data["waves"].([]any)
	if !ok {
		return nil
	}
	if !sameWorktree(st.Data) {
		return nil
	}

	completed := 0
	for _, w := range waves {
		wm, ok := w.(map[string]any)
		if !ok {
			continue
		}
		if status, _ := wm["status"].(string); status == "completed" {
			completed++
		}
	}
	total := len(waves)

	// Backward compat: state files written before Task 22 never carry
	// runStatus. Fall back to inferring completion from the waves array
	// itself: every recorded wave completed, and at least one wave exists.
	if _, hasRunStatus := st.Data["runStatus"]; !hasRunStatus && total > 0 && completed == total {
		return nil
	}

	var line string
	if source == sourceCompact {
		line = fmt.Sprintf("Active execution (post-compact): execute on %s (wave %d of %d complete)", branch, completed, total)
	} else {
		line = fmt.Sprintf("Active execution: execute on %s (wave %d of %d complete)", branch, completed, total)
	}
	return []string{line, "  Resume with: /execute --resume"}
}

// planResumeLines returns the post-compact banner for an active plan run, or
// nil. Unlike shipResumeLines/executeResumeLines, this banner only ever
// fires on source == "compact": a plan run in progress at ordinary session
// startup is the normal, expected state (the developer is mid-conversation
// with the plan skill already in context), so only compaction — which drops
// that in-context skill knowledge — needs a printed reminder.
//
// state.PlanRunForSession (activeOnly) restricts the match to the exact
// branch slug, to the run of sessionID (else the newest unstamped run), and
// to a run that has skillInvoked, no done, and a write inside
// PlanRunLiveWindow, so a stale, completed, wrong-branch or other-session
// run never reaches here. Any PlanRunForSession error is treated the
// same as "no active run" — this phase must degrade silently, not fail the
// hook.
func planResumeLines(root, branch, source, sessionID string) []string {
	if source != sourceCompact {
		return nil
	}
	st, err := state.PlanRunForSession(root, branch, sessionID, true)
	if err != nil || st == nil {
		return nil
	}

	step := "0"
	if checkpoint, ok := st.Data["checkpoint"].(map[string]any); ok {
		if s, ok := checkpoint["step"].(string); ok {
			step = s
		}
	}

	planFile := "none"
	if p, ok := st.Data["planFilePath"].(string); ok {
		planFile = p
	}

	style := planStyleForHook(root)
	lines := []string{
		fmt.Sprintf("Active plan (post-compact): step %s, branch %s; plan file: %s", step, branch, planFile),
		"  " + tools.PlanSkillReinvoke,
		fmt.Sprintf("  Resume with: %s then plan_support({action:\"evidence_digest\", runId:\"%s\"})", tools.PlanResumeCall(state.RunID(st)), state.RunID(st)),
	}
	return append(lines, instructionLines(style.Instructions)...)
}

// planStyleForHook resolves this session's communication style for the
// post-compact plan banner below. A missing or unreadable [style]/
// [planStyle] section (no config yet, corrupt local.toml) degrades to
// commstyle's defaults via FromSections(nil, nil) — the read error is
// discarded, not propagated — matching every other phase in this file's
// fail-open convention: a config problem must never fail the hook.
func planStyleForHook(root string) commstyle.Style {
	shared, _ := config.ReadSection(root, "style")
	plan, _ := config.ReadSection(root, "planStyle")
	return commstyle.FromSections(shared, plan)
}

// instructionLines renders the post-compact banner's custom-instructions
// block from a resolved Style's Instructions list, each line carrying the
// same "  " resume-detail indent as the two lines above it in
// planResumeLines. An empty list (none configured, or a style read that
// degraded to defaults) prints one line; a non-empty list prints a header
// followed by one numbered line per instruction.
func instructionLines(instructions []string) []string {
	if len(instructions) == 0 {
		return []string{"  Custom plan instructions: none configured."}
	}
	lines := make([]string, 0, len(instructions)+1)
	lines = append(lines, "  Custom plan instructions (follow them in every step):")
	for i, instr := range instructions {
		lines = append(lines, fmt.Sprintf("  %d. %s", i+1, instr))
	}
	return lines
}

// ---------------------------------------------------------------------------
// Phase: compact-recovery sidecar consume + stale sweeps
// ---------------------------------------------------------------------------

// compactRecoveryTTL mirrors state's own unexported recoverySidecarTTL
// (internal/state/sidecar.go). Duplicated here because that constant isn't
// exported; used only for the legacy no-suffix sidecar's age gate below —
// the per-branch sidecar's own freshness gate is enforced inside
// state.ConsumeRecoverySidecar.
const compactRecoveryTTL = time.Hour

// staleSidecarThreshold is the age past which an orphaned per-branch sidecar
// (never consumed — JSON parse error, permission failure, killed session) is
// swept regardless of its own TTL semantics.
const staleSidecarThreshold = 24 * time.Hour

var staleSidecarNameRe = regexp.MustCompile(`^\.(?:compact-recovery|stop-block-count)-.+\.json$`)

func compactRecoveryPhase() []string {
	root, err := worktree.MainRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[sdlc/session-start] compact-recovery consumption failed: %v\n", err)
		return nil
	}
	dir := filepath.Join(root, paths.DataDir, paths.RunsSubdir)

	var lines []string
	if branch, err := gitx.CurrentBranch(resolveActiveWorktreeSafe()); err == nil && branch != "" && branch != "HEAD" {
		slug := state.SlugifyBranch(branch)
		// ConsumeRecoverySidecar deletes the sidecar (single-use) whether it
		// was fresh or expired, or is a no-op if none exists — matching the
		// JS source's always-unlink-after-read behavior. Both an expired
		// sidecar and a corrupt/unreadable one surface as a non-nil error
		// here; state doesn't export a way to distinguish the two, so
		// (unlike the JS source's console.error for the corrupt case only)
		// this deviation stays silent for both — a disclosed simplification,
		// not a behavior gap in what gets shown or cleaned up.
		if data, err := state.ConsumeRecoverySidecar(root, slug); err == nil && data != nil {
			if rm, ok := data.(map[string]any); ok {
				lines = append(lines, "Pipeline state recovered after compaction:")
				lines = append(lines, recoveryPipelineLines(rm)...)
			}
		}
	}

	sweepStaleSidecars(dir)
	cleanupLegacySidecar(dir)

	return lines
}

func recoveryPipelineLines(rm map[string]any) []string {
	pipeline, _ := rm["pipeline"].(string)
	branch, _ := rm["branch"].(string)

	switch pipeline {
	case "ship":
		var lines []string
		lines = append(lines, fmt.Sprintf("  Pipeline: ship on %s", branch))
		if step, ok := rm["currentStep"].(string); ok && step != "" {
			lines = append(lines, fmt.Sprintf("  Current step: %s", step))
		}
		if verdict, ok := rm["reviewVerdict"].(string); ok && verdict != "" {
			findings := ""
			if n, ok := rm["deferredFindings"].(float64); ok && n != 0 {
				findings = fmt.Sprintf(" (%s deferred)", formatNumber(n))
			}
			lines = append(lines, fmt.Sprintf("  Review verdict: %s%s", verdict, findings))
		}
		return lines
	case "execute":
		completed, _ := rm["completedWaves"].(float64)
		total, _ := rm["totalWaves"].(float64)
		return []string{
			fmt.Sprintf("  Pipeline: execute on %s", branch),
			fmt.Sprintf("  Progress: wave %s of %s complete", formatNumber(completed), formatNumber(total)),
		}
	default:
		return nil
	}
}

// sweepStaleSidecars removes per-branch compact-recovery/stop-block-count
// sidecars older than 24h — files orphaned by a session that died before its
// own single-use unlink fired. Each entry's stat/remove failure is logged
// and skipped independently (matching the JS source's per-entry try/catch);
// a directory-read failure is logged once and the sweep is skipped entirely.
func sweepStaleSidecars(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[sdlc/session-start] stale compact-recovery sweep error: %v\n", err)
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !staleSidecarNameRe.MatchString(name) {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[sdlc/session-start] stale compact-recovery sweep error: %v\n", err)
			continue
		}
		if time.Since(info.ModTime()) > staleSidecarThreshold {
			if err := os.Remove(full); err != nil {
				fmt.Fprintf(os.Stderr, "[sdlc/session-start] stale compact-recovery sweep error: %v\n", err)
			}
		}
	}
}

// cleanupLegacySidecar removes the pre-#256, no-branch-suffix
// .compact-recovery.json file once it is older than the normal TTL. It is
// never re-injected — only ever cleaned up.
func cleanupLegacySidecar(dir string) {
	legacyPath := filepath.Join(dir, ".compact-recovery.json")
	info, err := os.Stat(legacyPath)
	if err != nil {
		return
	}
	if time.Since(info.ModTime()) > compactRecoveryTTL {
		if err := os.Remove(legacyPath); err != nil {
			fmt.Fprintf(os.Stderr, "[sdlc/session-start] legacy compact-recovery cleanup error: %v\n", err)
		}
	}
}

// formatNumber renders a float64 the way a JS template literal would render
// a JSON number: no trailing ".0" for whole numbers, no exponent notation.
func formatNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// ---------------------------------------------------------------------------
// Phase: worktree state links
// ---------------------------------------------------------------------------

// symlinkFunc creates a symlink; test seam so a creation failure (e.g. the
// spec's "Permission denied" scenario) can be simulated deterministically
// instead of relying on real OS permission behavior, which varies across CI
// platforms (notably Windows without developer mode).
var symlinkFunc = os.Symlink

// removeFunc and mkdirAllFunc are test seams, like symlinkFunc, so remove
// and create failures can be simulated deterministically.
var (
	removeFunc   = os.Remove
	mkdirAllFunc = os.MkdirAll
)

// worktreeLinkPhase makes the main worktree's run-generated .sdlc-v2/ state
// (paths.LinkedStateEntries) visible, live, from a linked worktree, per the
// worktree-state-links spec. In the main worktree (its .git is a folder) it
// links nothing and creates nothing: it only removes dangling links that
// point to a .sdlc-v2/<entry> path, through cleanMainLinks. When the active
// root equals the main root and .git is not a folder, it does nothing and
// prints nothing. In a linked worktree, each missing linked entry becomes a
// symlink to <main-worktree>/.sdlc-v2/<entry>, and right after the link is
// created the main-worktree folder for a folder entry is created through
// ensureMainFolder, so the new link does not point nowhere (timings.json is
// a file and gets no folder; it may stay a dangling link until a run writes
// it). An existing link is checked by repairLink: a dangling link to the
// wrong path is replaced, a correct dangling link gets its main-worktree
// folder, and a live link to another path is kept with one advisory line.
// An entry that already exists as a real file or directory is left
// untouched, with one advisory line; every failed remove, symlink or mkdir
// call is reported the same way, one line per failure, and never aborts the
// hook. Every failure path (root resolution, .sdlc-v2/ creation) degrades
// silently to no output, matching this file's other phases.
func worktreeLinkPhase() []string {
	activeRoot := resolveActiveWorktreeSafe()
	if activeRoot != "" && isMainCheckout(activeRoot) {
		return cleanMainLinks(activeRoot)
	}
	mainRoot, err := mainRootFunc()
	if err != nil || mainRoot == "" {
		return nil
	}
	if activeRoot == "" || sameRootPath(mainRoot, activeRoot) {
		return nil
	}

	activeDataDir := filepath.Join(activeRoot, paths.DataDir)
	if err := os.MkdirAll(activeDataDir, 0o755); err != nil {
		return nil
	}

	var lines []string
	for _, entry := range paths.LinkedStateEntries {
		linkPath := filepath.Join(activeDataDir, entry)
		target := filepath.Join(mainRoot, paths.DataDir, entry)
		info, statErr := os.Lstat(linkPath)
		switch {
		case statErr == nil && info.Mode()&os.ModeSymlink != 0:
			lines = append(lines, repairLink(mainRoot, activeRoot, entry, linkPath, target)...)
		case statErr == nil:
			lines = append(lines, fmt.Sprintf("sdlc: .sdlc-v2/%s exists in this worktree — not linked to the main worktree", entry))
		case os.IsNotExist(statErr):
			if err := symlinkFunc(target, linkPath); err != nil {
				lines = append(lines, fmt.Sprintf("sdlc: could not link .sdlc-v2/%s: %v", entry, err))
			} else if line := ensureMainFolder(entry, target); line != "" {
				lines = append(lines, line)
			}
		default:
			// Any other Lstat error (e.g. a permission failure reading the
			// parent directory) is skipped silently — same fail-open
			// convention as every other branch in this phase.
		}
	}
	return lines
}

// repairLink checks one existing symlink at linkPath in a linked worktree
// and returns one line for each action or failure. A link is correct when
// tools.IsCorrectStateLink reports that it points to target, and dangling
// when os.Stat on it fails with fs.ErrNotExist.
//
//   - correct and live: no action, no line.
//   - correct and dangling: ensureMainFolder creates the main-worktree
//     folder; only a failure prints a line.
//   - wrong and dangling: the link is removed and created again to point to
//     target, then ensureMainFolder runs. A failed remove or symlink call
//     prints one line and stops. Remove then symlink is not atomic: after a
//     failed symlink call the entry is missing, and the next session links
//     it through the missing-entry branch of worktreeLinkPhase.
//   - wrong and live, or wrong and not followable for another reason (for
//     example a loop): the link is kept with one advisory line, because it
//     may be a user link.
//
// A link that cannot be read produces no line.
func repairLink(mainRoot, activeRoot, entry, linkPath, target string) []string {
	_, statErr := os.Stat(linkPath)
	dangling := errors.Is(statErr, fs.ErrNotExist)

	if tools.IsCorrectStateLink(mainRoot, activeRoot, entry) {
		if !dangling {
			return nil
		}
		if line := ensureMainFolder(entry, target); line != "" {
			return []string{line}
		}
		return nil
	}

	old, err := os.Readlink(linkPath)
	if err != nil {
		return nil
	}
	if !dangling {
		return []string{fmt.Sprintf("sdlc: %s/%s links to %s, not to the main worktree — kept", paths.DataDir, entry, old)}
	}
	err = removeFunc(linkPath)
	if err == nil {
		err = symlinkFunc(target, linkPath)
	}
	if err != nil {
		return []string{fmt.Sprintf("sdlc: could not relink %s/%s: %v", paths.DataDir, entry, err)}
	}
	lines := []string{fmt.Sprintf("sdlc: relinked %s/%s to the main worktree (old target %s did not exist)", paths.DataDir, entry, old)}
	if line := ensureMainFolder(entry, target); line != "" {
		lines = append(lines, line)
	}
	return lines
}

// ensureMainFolder creates target, the main-worktree path of a linked
// folder entry, with mkdirAllFunc. It returns "" on success, for
// paths.TimingsFile (a file, not a folder), and when target already exists.
// When target is a link that points nowhere, it makes no mkdir call and
// returns a line that tells the user to start a session in the main
// worktree, where cleanMainLinks removes that link. A failed mkdir call
// returns one line with the error.
func ensureMainFolder(entry, target string) string {
	if entry == paths.TimingsFile {
		return ""
	}
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if _, statErr := os.Stat(target); errors.Is(statErr, fs.ErrNotExist) {
				return fmt.Sprintf("sdlc: %s/%s in the main worktree is a link that points nowhere. Start a session in the main worktree to remove it.", paths.DataDir, entry)
			}
		}
		return ""
	}
	if err := mkdirAllFunc(target, 0o755); err != nil {
		return fmt.Sprintf("sdlc: could not create %s/%s in the main worktree: %v", paths.DataDir, entry, err)
	}
	return ""
}

// isMainCheckout reports whether <root>/.git is a folder. A main checkout
// has a .git folder; a linked worktree has a .git file that points to the
// main checkout.
func isMainCheckout(root string) bool {
	info, err := os.Stat(filepath.Join(root, ".git"))
	return err == nil && info.IsDir()
}

// cleanMainLinks examines each paths.LinkedStateEntries entry under
// <root>/.sdlc-v2/ and returns one line for each action or failure. An
// entry is dangling when os.Lstat reports a link and os.Stat fails with
// fs.ErrNotExist. A dangling link whose target ends with
// /.sdlc-v2/<entry> is removed. Any other link is kept with one advisory
// line, because the main worktree must hold real state folders and the link
// may be a user link (for example to an unmounted volume). A real file or
// folder is never removed. A link that cannot be followed for a reason other
// than a missing target (for example a loop) is kept with the advisory line.
// A missing entry, or a link that cannot be read, produces no line.
func cleanMainLinks(root string) []string {
	var lines []string
	dataDir := filepath.Join(root, paths.DataDir)
	for _, entry := range paths.LinkedStateEntries {
		linkPath := filepath.Join(dataDir, entry)
		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(linkPath)
		if err != nil {
			continue
		}
		advisory := fmt.Sprintf("sdlc: %s/%s in the main worktree is a link to %s — kept; the main worktree must hold real state folders", paths.DataDir, entry, target)

		_, statErr := os.Stat(linkPath)
		switch {
		case !errors.Is(statErr, fs.ErrNotExist):
			// A live link, or a link that cannot be followed for a reason
			// other than a missing target (for example a loop or a
			// permission failure). The hook cannot confirm that the link is
			// dangling, so it keeps the link and prints the advisory line.
			lines = append(lines, advisory)
		case !strings.HasSuffix(filepath.ToSlash(target), "/"+paths.DataDir+"/"+entry):
			lines = append(lines, advisory)
		default:
			if err := removeFunc(linkPath); err != nil {
				lines = append(lines, fmt.Sprintf("sdlc: could not remove dangling link %s/%s: %v", paths.DataDir, entry, err))
			} else {
				lines = append(lines, fmt.Sprintf("sdlc: removed dangling link %s/%s", paths.DataDir, entry))
			}
		}
	}
	return lines
}

// sameRootPath reports whether a and b resolve to the same real directory,
// falling back to a plain string comparison if either fails to resolve
// (e.g. a path that no longer exists). Mirrors internal/tools's own
// sameWorktreePath convention for the same main-vs-active root comparison.
func sameRootPath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return ra == rb
}

// ---------------------------------------------------------------------------
// Phase: OpenSpec context
// ---------------------------------------------------------------------------

func openSpecPhase() []string {
	contentRoot, err := worktree.ActiveRoot()
	if err != nil {
		return nil
	}
	info := openspec.DetectActiveChanges(contentRoot)
	if !info.Present {
		return nil
	}

	specPlural := pluralS(info.SpecsCount)

	switch len(info.ActiveChanges) {
	case 0:
		return []string{fmt.Sprintf("OpenSpec: INITIALIZED — verified via openspec/config.yaml (%d spec%s, 0 active changes)", info.SpecsCount, specPlural)}

	case 1:
		change := info.ActiveChanges[0]
		lines := []string{fmt.Sprintf(
			"OpenSpec: INITIALIZED (openspec/config.yaml, %d spec%s) · active: change \"%s\" (%s, %d delta spec%s)",
			info.SpecsCount, specPlural, change.Name, stageLabel(change), change.DeltaSpecCount, pluralS(change.DeltaSpecCount),
		)}

		if info.BranchMatch != nil && *info.BranchMatch == change.Name {
			if branch, err := gitx.CurrentBranch(resolveActiveWorktreeSafe()); err == nil && branch != "" && branch != "HEAD" {
				lines = append(lines, fmt.Sprintf("  Branch match: %s -> auto-linked", branch))
			}
		}

		stage := ""
		if change.Stage != nil {
			stage = *change.Stage
		}
		switch stage {
		case "spec-in-progress":
			// No suggestion — matches the JS source's empty case.
		case "ready-for-plan":
			lines = append(lines, fmt.Sprintf("  Plan with: /plan --from-openspec %s", change.Name))
			lines = append(lines, "  Or full pipeline: /ship (after planning)")
		case "implementation-in-progress":
			lines = append(lines, "  Or commit progress: /commit")
		case "tasks-complete":
			lines = append(lines, "  Ship: /ship (commit -> review -> PR)")
			lines = append(lines, fmt.Sprintf("  Verify first: openspec validate --strict %s", change.Name))
		}
		return lines

	default:
		names := make([]string, len(info.ActiveChanges))
		for i, c := range info.ActiveChanges {
			names[i] = c.Name
		}
		return []string{
			fmt.Sprintf("OpenSpec: INITIALIZED (openspec/config.yaml, %d spec%s) · active: %d changes (%s)", info.SpecsCount, specPlural, len(info.ActiveChanges), strings.Join(names, ", ")),
			"  Pass --spec or --from-openspec <name> to select",
		}
	}
}

// stageLabel mirrors lib/openspec.js's STAGE_LABELS map.
func stageLabel(change openspec.OpenspecChangeInfo) string {
	stage := ""
	if change.Stage != nil {
		stage = *change.Stage
	}
	switch stage {
	case "spec-in-progress":
		return "spec in progress"
	case "ready-for-plan":
		return fmt.Sprintf("ready for implementation (%d tasks)", change.TasksTotal)
	case "implementation-in-progress":
		return fmt.Sprintf("implementing (%d/%d tasks done)", change.TasksDone, change.TasksTotal)
	case "tasks-complete":
		return "tasks complete"
	default:
		return stage
	}
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ---------------------------------------------------------------------------
// Phase: git context
// ---------------------------------------------------------------------------

func gitContextPhase() []string {
	dir := resolveActiveWorktreeSafe()

	branch, err := gitx.CurrentBranch(dir)
	if err != nil {
		return nil
	}
	status, err := gitx.Status(dir)
	if err != nil {
		return nil
	}

	dirtyCount := countNonEmptyLines(status)
	var dirtyLabel string
	if dirtyCount > 0 {
		dirtyLabel = fmt.Sprintf("%d file%s modified", dirtyCount, pluralS(dirtyCount))
	} else {
		dirtyLabel = "clean"
	}

	aheadLabel := ""
	if base, err := gitx.DefaultBranch(dir); err == nil {
		if out, err := execx.Run("git", []string{"rev-list", "--count", "origin/" + base + "..HEAD"}, execx.Options{Dir: dir}); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(out)); err == nil && n > 0 {
				aheadLabel = fmt.Sprintf("ahead of %s by %d", base, n)
			}
		}
	}

	parts := []string{dirtyLabel}
	if aheadLabel != "" {
		parts = append(parts, aheadLabel)
	}
	return []string{fmt.Sprintf("Git: branch %s (%s) [snapshot]", branch, strings.Join(parts, ", "))}
}

func countNonEmptyLines(s string) int {
	if s == "" {
		return 0
	}
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if l != "" {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// Phase: Jira cache freshness
// ---------------------------------------------------------------------------

// jiraCachePhase walks <paths.CacheDir()>/jira/<site>/<PROJECT_KEY>.json
// directly. Unlike links.go's discoverJiraSiteFromCache, the site label here
// is the RAW sanitized directory name, not de-sanitized back to dots —
// matching session-start.js's own `site: siteEntry.name` exactly.
func jiraCachePhase() []string {
	root := filepath.Join(paths.CacheDir(), "jira")
	siteDirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}

	var lines []string
	for _, siteEntry := range siteDirs {
		if !siteEntry.IsDir() {
			continue
		}
		site := siteEntry.Name()
		siteDir := filepath.Join(root, site)

		files, err := os.ReadDir(siteDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			if line, ok := jiraCacheLine(site, siteDir, f.Name()); ok {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

func jiraCacheLine(site, siteDir, fileName string) (string, bool) {
	projectKey := strings.TrimSuffix(fileName, ".json")

	raw, err := os.ReadFile(filepath.Join(siteDir, fileName))
	if err != nil {
		return "", false
	}
	var cache map[string]any
	if err := json.Unmarshal(raw, &cache); err != nil {
		return "", false
	}

	lastUpdated, _ := cache["lastUpdated"].(string)
	if lastUpdated == "" {
		return "", false
	}
	t, err := time.Parse(time.RFC3339Nano, lastUpdated)
	if err != nil {
		return "", false
	}

	ageHours := time.Since(t).Hours()
	maxAgeHours := 0.0
	if v, ok := cache["maxAgeHours"].(float64); ok {
		maxAgeHours = v
	}

	label := fmt.Sprintf("%s@%s", projectKey, site)
	ageDisplay := jiraAgeDisplay(ageHours)

	switch {
	case maxAgeHours == 0:
		return fmt.Sprintf("Jira cache: %s (last updated %s, permanent)", label, ageDisplay), true
	case ageHours > maxAgeHours:
		return fmt.Sprintf("Jira cache: %s (stale — %s, TTL %sh) — refresh with /jira --force-refresh", label, ageDisplay, formatNumber(maxAgeHours)), true
	default:
		return fmt.Sprintf("Jira cache: %s (last updated %s, TTL %sh)", label, ageDisplay, formatNumber(maxAgeHours)), true
	}
}

func jiraAgeDisplay(ageHours float64) string {
	switch {
	case ageHours < 1:
		return "less than 1h ago"
	case ageHours < 24:
		return fmt.Sprintf("%dh ago", int(round(ageHours)))
	default:
		d := int(round(ageHours / 24))
		return fmt.Sprintf("%d day%s ago", d, pluralS(d))
	}
}

func round(f float64) float64 {
	if f < 0 {
		return -round(-f)
	}
	return float64(int64(f + 0.5))
}

// ---------------------------------------------------------------------------
// Phase: ship config
// ---------------------------------------------------------------------------

// legacyPresetMap mirrors lib/config.js's normalizePreset: legacy single-
// letter presets (from before named presets existed) map to their current
// name; anything else passes through unchanged.
var legacyPresetMap = map[string]string{
	"A": "full",
	"B": "balanced",
	"C": "minimal",
}

func normalizePresetValue(v any) string {
	s, ok := v.(string)
	if !ok {
		return jsStringify(v)
	}
	if mapped, ok := legacyPresetMap[strings.ToUpper(s)]; ok {
		return mapped
	}
	return s
}

func jsStringify(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if f, ok := v.(float64); ok {
		return formatNumber(f)
	}
	return fmt.Sprintf("%v", v)
}

// shipConfigPhase renders the one-line summary of the [ship] section of the
// project local config. A steps table is resolved over the built-in default
// steps. A steps list (the old shape) renders a pointer to /setup --only
// ship. The preset, skip, bump and threshold values render as they are. It
// returns nil when there is nothing to show.
func shipConfigPhase() []string {
	root, err := worktree.MainRoot()
	if err != nil {
		return nil
	}
	section, err := config.ReadSection(root, "ship")
	if err != nil || section == nil {
		return nil
	}

	var parts []string

	if raw, ok := section["steps"]; ok {
		switch v := raw.(type) {
		case map[string]any:
			// The problem list is dropped on purpose: ship_prepare reports
			// a bad table, and this summary must never fail the hook.
			steps, _ := shipmeta.ResolveStepTable(v, shipmeta.ShipBuiltInDefaults.Steps, "ship.steps")
			if b, err := json.Marshal(steps); err == nil {
				parts = append(parts, "steps "+string(b))
			}
		case []any:
			parts = append(parts, "steps (old list shape — run /setup --only ship)")
		}
	}
	if raw, ok := section["preset"]; ok {
		parts = append(parts, "preset "+normalizePresetValue(raw))
	}
	if raw, ok := section["skip"]; ok {
		if b, err := json.Marshal(raw); err == nil {
			parts = append(parts, "skip "+string(b))
		}
	}
	if raw, ok := section["bump"]; ok {
		parts = append(parts, "bump "+jsStringify(raw))
	}
	if raw, ok := section["reviewThreshold"]; ok {
		parts = append(parts, "threshold "+jsStringify(raw))
	}

	if len(parts) == 0 {
		return nil
	}
	return []string{"Ship config: " + strings.Join(parts, ", ")}
}

// ---------------------------------------------------------------------------
// Phase: communication style
// ---------------------------------------------------------------------------

// communicationStylePhase prints this session's chat communication style —
// the plugin-wide [style] section (plus legacy [planStyle] keys), resolved
// into a commstyle.Style the same way planResumeLines resolves one for the
// post-compact plan banner (planStyleForHook) — so every sdlc skill in this
// session follows the same audience, tone, writing standard, and language
// without each one re-reading config itself. It runs on every
// SessionStart source (startup, clear, compact): a plain resume instead
// restores the earlier transcript, which already holds this block, so
// hooks.json stays unchanged.
//
// Mirrors shipConfigPhase's read-and-degrade convention: an unresolvable
// main root produces no lines; a missing or broken [style]/[planStyle]
// section degrades to commstyle's defaults via planStyleForHook, never
// failing the hook.
func communicationStylePhase() []string {
	root, err := worktree.MainRoot()
	if err != nil {
		return nil
	}
	return communicationStyleLines(planStyleForHook(root))
}

// communicationStyleLines renders a resolved Style as the session-start
// header block: one settings line, one "  warning: <text>" line per
// s.Warnings entry, then the <sdlc_communication_style> chat guide (not
// Guide's plan writing guide — chat has no plan limits).
func communicationStyleLines(s commstyle.Style) []string {
	terms := "none"
	if len(s.TechnicalTerms) > 0 {
		terms = strings.Join(s.TechnicalTerms, ", ")
	}
	lines := []string{fmt.Sprintf(
		"sdlc communication style: audience=%s  standard=%s  tone=%s  language=%s  terms=%s",
		s.Audience, s.WritingStandard, s.Tone, s.Language, terms,
	)}
	for _, w := range s.Warnings {
		lines = append(lines, "  warning: "+w)
	}
	lines = append(lines, commstyle.ChatGuide(s))
	return lines
}
