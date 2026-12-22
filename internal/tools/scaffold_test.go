package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// --- scaffold_ci tests ---

// TestScaffoldCI_CreatesAllFiles verifies scaffold_ci writes all eight
// destination files into an empty project root.
func TestScaffoldCI_CreatesAllFiles(t *testing.T) {
	root := t.TempDir()

	out, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	if len(out.Files) != 8 {
		t.Fatalf("expected 8 file reports, got %d", len(out.Files))
	}

	for _, f := range out.Files {
		if f.Action != "created" {
			t.Errorf("file %s: expected action 'created', got %q", f.Path, f.Action)
		}
		destPath := filepath.Join(root, f.Path)
		if !scaffoldFileExists(destPath) {
			t.Errorf("file %s: not written to disk at %s", f.Path, destPath)
		}
	}

	if len(out.Warnings) != 0 {
		t.Errorf("expected 0 warnings, got %d: %v", len(out.Warnings), out.Warnings)
	}
}

// TestScaffoldCI_WrittenCJS_ReadsV2ConfigOnly verifies that written .cjs
// files read .sdlc-v2/config.toml exclusively — no legacy .sdlc/config.json,
// .claude/sdlc.json, or stale .sdlc-v2/config.json (the pre-TOML-migration
// current-path, now itself a legacy layout) fallback. Legacy config layouts
// are migration-only territory (the "migrate" tool), never a read path for
// CI scripts.
func TestScaffoldCI_WrittenCJS_ReadsV2ConfigOnly(t *testing.T) {
	root := t.TempDir()

	_, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	cjsNames := []string{
		"check-changelog.cjs",
		"release-on-main.cjs",
		"promote-release.cjs",
		"verify-release-intent.cjs",
	}

	for _, name := range cjsNames {
		p := filepath.Join(root, ".github", "scripts", name)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		content := string(data)

		if !strings.Contains(content, ".sdlc-v2/config.toml") {
			t.Errorf("%s: does not contain .sdlc-v2/config.toml", p)
		}
		if strings.Contains(content, ".sdlc-v2/config.json") {
			t.Errorf("%s: contains stale pre-migration reference .sdlc-v2/config.json", p)
		}
		if strings.Contains(content, ".sdlc/config.json") {
			t.Errorf("%s: contains stale legacy fallback reference .sdlc/config.json", p)
		}
		if strings.Contains(content, ".claude/sdlc.json") {
			t.Errorf("%s: contains stale legacy fallback reference .claude/sdlc.json", p)
		}
	}
}

// TestScaffoldCI_SkipWithoutForce verifies that existing files are skipped
// when force=false.
func TestScaffoldCI_SkipWithoutForce(t *testing.T) {
	root := t.TempDir()

	// First run: create all files.
	_, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI (first): %v", err)
	}

	// Second run without force: all should be skipped.
	out, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI (second): %v", err)
	}

	for _, f := range out.Files {
		if f.Action != "skipped" {
			t.Errorf("file %s: expected action 'skipped', got %q", f.Path, f.Action)
		}
	}
}

// TestScaffoldCI_OverwriteWithForce verifies that existing files are
// overwritten when force=true.
func TestScaffoldCI_OverwriteWithForce(t *testing.T) {
	root := t.TempDir()

	// First run: create.
	_, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI (first): %v", err)
	}

	// Second run with force: all should be overwritten.
	out, err := scaffoldCI(root, true)
	if err != nil {
		t.Fatalf("scaffoldCI (second): %v", err)
	}

	for _, f := range out.Files {
		if f.Action != "overwritten" {
			t.Errorf("file %s: expected action 'overwritten', got %q", f.Path, f.Action)
		}
	}
}

// TestScaffoldCI_LegacyMigration verifies that legacy .js files are migrated
// to .cjs when force=true.
func TestScaffoldCI_LegacyMigration(t *testing.T) {
	root := t.TempDir()

	// Create a legacy .js file for the one entry that has LegacyDest.
	legacyPaths := []string{
		filepath.Join(root, ".github", "scripts", "check-changelog.js"),
	}
	for _, p := range legacyPaths {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("// legacy\nconst CHECK_CHANGELOG_SCRIPT_VERSION = 1;\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Run without force: should report outdated.
	out, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI (no-force): %v", err)
	}
	for _, f := range out.Files {
		if f.Path == filepath.Join(".github", "scripts", "check-changelog.cjs") {
			if f.Action != "outdated" {
				t.Errorf("file %s: expected 'outdated' without force, got %q", f.Path, f.Action)
			}
		}
	}

	// Run with force: should migrate.
	out, err = scaffoldCI(root, true)
	if err != nil {
		t.Fatalf("scaffoldCI (force): %v", err)
	}
	for _, f := range out.Files {
		if f.Path == filepath.Join(".github", "scripts", "check-changelog.cjs") {
			if f.Action != "migrated" {
				t.Errorf("file %s: expected 'migrated' with force, got %q", f.Path, f.Action)
			}
		}
	}

	// Verify legacy files are gone and new files exist.
	for _, p := range legacyPaths {
		if scaffoldFileExists(p) {
			t.Errorf("legacy file %s should have been deleted", p)
		}
	}
	for _, dest := range []string{
		filepath.Join(root, ".github", "scripts", "check-changelog.cjs"),
	} {
		if !scaffoldFileExists(dest) {
			t.Errorf("new file %s should exist after migration", dest)
		}
	}
}

// TestScaffoldCI_LeavesRetagReleaseUntouched verifies that a project holding
// a retag-release.yml from before retag-release was dropped from the
// manifest keeps that file byte-for-byte unchanged across a forced
// scaffoldCI run: the manifest no longer owns the file, so scaffold_ci must
// neither rewrite nor delete it.
func TestScaffoldCI_LeavesRetagReleaseUntouched(t *testing.T) {
	root := t.TempDir()
	retagPath := filepath.Join(root, ".github", "workflows", "retag-release.yml")
	if err := os.MkdirAll(filepath.Dir(retagPath), 0755); err != nil {
		t.Fatal(err)
	}
	original := []byte("# retag-release-version: 1\nname: retag-release\n")
	if err := os.WriteFile(retagPath, original, 0644); err != nil {
		t.Fatal(err)
	}

	out, err := scaffoldCI(root, true)
	if err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}
	for _, f := range out.Files {
		if f.Path == filepath.Join(".github", "workflows", "retag-release.yml") {
			t.Errorf("expected no file report for retag-release.yml, got action %q", f.Action)
		}
	}

	got, err := os.ReadFile(retagPath)
	if err != nil {
		t.Fatalf("read %s: %v", retagPath, err)
	}
	if string(got) != string(original) {
		t.Errorf("retag-release.yml: expected unchanged content, got:\n%s", string(got))
	}
}

// --- ciScriptDrift tests ---

// TestCIScriptDrift_EmptyProjectAllMissing verifies ciScriptDrift reports
// every manifest entry as "missing" (installedVersion 0), not "outdated",
// when no CI scripts have ever been scaffolded.
func TestCIScriptDrift_EmptyProjectAllMissing(t *testing.T) {
	root := t.TempDir()

	entries, err := ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}
	if len(entries) != len(scaffoldManifest) {
		t.Fatalf("expected %d entries, got %d", len(scaffoldManifest), len(entries))
	}
	for _, e := range entries {
		if e.Action != "missing" {
			t.Errorf("script %s: expected action 'missing', got %q", e.Script, e.Action)
		}
		if e.InstalledVersion != 0 {
			t.Errorf("script %s: expected installedVersion 0, got %d", e.Script, e.InstalledVersion)
		}
		if e.CurrentVersion < 1 {
			t.Errorf("script %s: expected currentVersion >= 1, got %d", e.Script, e.CurrentVersion)
		}
	}
}

// TestCIScriptDrift_AfterScaffoldAllCurrent verifies a freshly scaffolded
// project reports every script as "current".
func TestCIScriptDrift_AfterScaffoldAllCurrent(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCI(root, false); err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	entries, err := ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}
	for _, e := range entries {
		if e.Action != "current" {
			t.Errorf("script %s: expected action 'current', got %q", e.Script, e.Action)
		}
		if e.InstalledVersion != e.CurrentVersion {
			t.Errorf("script %s: expected installedVersion == currentVersion, got %d != %d", e.Script, e.InstalledVersion, e.CurrentVersion)
		}
	}
}

// TestCIScriptDrift_OutdatedDistinctFromMissing verifies a stale installed
// script is reported "outdated" while a never-installed script is reported
// "missing" -- the two states the "action" enum must keep apart.
func TestCIScriptDrift_OutdatedDistinctFromMissing(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCI(root, false); err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	// Downgrade one installed script's version marker below current.
	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(filepath.Join(root, outdatedRel), []byte("# release-on-main-version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Delete another entry entirely so "missing" stays represented too.
	missingRel := filepath.Join(".github", "workflows", "check-changelog.yml")
	if err := os.Remove(filepath.Join(root, missingRel)); err != nil {
		t.Fatal(err)
	}

	entries, err := ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}

	byScript := map[string]CIScriptDriftEntry{}
	for _, e := range entries {
		byScript[e.Script] = e
	}

	outdated := byScript[outdatedRel]
	if outdated.Action != "outdated" {
		t.Errorf("%s: expected action 'outdated', got %q", outdatedRel, outdated.Action)
	}
	if outdated.InstalledVersion != 1 {
		t.Errorf("%s: expected installedVersion 1, got %d", outdatedRel, outdated.InstalledVersion)
	}

	missing := byScript[missingRel]
	if missing.Action != "missing" {
		t.Errorf("%s: expected action 'missing', got %q", missingRel, missing.Action)
	}
	if missing.InstalledVersion != 0 {
		t.Errorf("%s: expected installedVersion 0, got %d", missingRel, missing.InstalledVersion)
	}
}

// --- checkBranchProtection (RulesetCheck) tests ---

// TestRulesetCheck_NoRemote verifies that a missing git remote degrades
// gracefully to an explanatory note instead of an error.
func TestRulesetCheck_NoRemote(t *testing.T) {
	fake := func(name string, args []string, opts execx.Options) (string, error) {
		if name != "git" {
			t.Fatalf("unexpected exec after git failure: %s %v", name, args)
		}
		return "", errors.New("fatal: No such remote 'origin'")
	}

	out := checkBranchProtection("/does/not/matter", fake)

	if out.DefaultBranch != "" {
		t.Errorf("expected empty default branch, got %q", out.DefaultBranch)
	}
	if out.HasRulesets || out.HasClassicProt {
		t.Error("expected no protection reported when the remote can't be resolved")
	}
	if len(out.Notes) != 1 {
		t.Fatalf("expected exactly one note, got %v", out.Notes)
	}
}

// protectedGhExec is a scaffoldExecFunc for a repo whose default branch main
// has two rulesets and classic protection.
func protectedGhExec(t *testing.T) scaffoldExecFunc {
	t.Helper()
	return func(name string, args []string, opts execx.Options) (string, error) {
		switch name {
		case "git":
			return "https://github.com/acme/widgets.git", nil
		case "gh":
			if len(args) < 2 || args[0] != "api" {
				t.Fatalf("unexpected gh args: %v", args)
			}
			apiPath := args[1]
			switch {
			case strings.HasSuffix(apiPath, "/rulesets"):
				return `[{"name":"main-protection"},{"name":"release-guard"}]`, nil
			case strings.Contains(apiPath, "/branches/") && strings.HasSuffix(apiPath, "/protection"):
				return `{"required_status_checks":{}}`, nil
			default:
				// repos/{owner}/{repo} — default branch lookup.
				return "main", nil
			}
		default:
			t.Fatalf("unexpected exec: %s %v", name, args)
			return "", nil
		}
	}
}

// TestRulesetCheck_DetectsRulesetsAndClassicProtection verifies parsing of
// mocked `gh api` responses for rulesets and classic branch protection.
func TestRulesetCheck_DetectsRulesetsAndClassicProtection(t *testing.T) {
	out := checkBranchProtection("/repo", protectedGhExec(t))

	if out.DefaultBranch != "main" {
		t.Errorf("expected default branch 'main', got %q", out.DefaultBranch)
	}
	if !out.HasRulesets {
		t.Error("expected HasRulesets=true")
	}
	if len(out.RulesetNames) != 2 || out.RulesetNames[0] != "main-protection" || out.RulesetNames[1] != "release-guard" {
		t.Errorf("expected 2 ruleset names, got %v", out.RulesetNames)
	}
	if !out.HasClassicProt {
		t.Error("expected HasClassicProt=true")
	}
	foundBypassNote := false
	for _, n := range out.Notes {
		if strings.Contains(n, "bypass list") {
			foundBypassNote = true
		}
	}
	if !foundBypassNote {
		t.Errorf("expected a note mentioning the ruleset bypass list, got %v", out.Notes)
	}
	for _, n := range out.Notes {
		if strings.Contains(n, "unaffected") {
			t.Errorf("expected no note to claim releases are unaffected by branch protection, got %v", out.Notes)
		}
	}
}

// TestRulesetCheck_NoProtectionConfigured verifies the "nothing configured"
// path reports false/false with an explanatory note, not an error.
func TestRulesetCheck_NoProtectionConfigured(t *testing.T) {
	fake := func(name string, args []string, opts execx.Options) (string, error) {
		switch name {
		case "git":
			return "git@github.com:acme/widgets.git", nil
		case "gh":
			apiPath := args[1]
			switch {
			case strings.HasSuffix(apiPath, "/rulesets"):
				return `[]`, nil
			case strings.HasSuffix(apiPath, "/protection"):
				return "", errors.New("gh: HTTP 404: Branch not protected")
			default:
				return "main", nil
			}
		default:
			t.Fatalf("unexpected exec: %s %v", name, args)
			return "", nil
		}
	}

	out := checkBranchProtection("/repo", fake)

	if out.HasRulesets {
		t.Error("expected HasRulesets=false")
	}
	if out.HasClassicProt {
		t.Error("expected HasClassicProt=false")
	}
	if out.RulesetNames == nil || len(out.RulesetNames) != 0 {
		t.Errorf("expected empty (non-nil) ruleset names, got %v", out.RulesetNames)
	}
}

// TestRulesetCheck_GhUnavailable verifies that a failing `gh api` call for
// the default branch degrades gracefully (gh missing/unauthenticated).
func TestRulesetCheck_GhUnavailable(t *testing.T) {
	fake := func(name string, args []string, opts execx.Options) (string, error) {
		if name == "git" {
			return "https://github.com/acme/widgets.git", nil
		}
		return "", errors.New("exec: \"gh\": executable file not found in $PATH")
	}

	out := checkBranchProtection("/repo", fake)

	if out.DefaultBranch != "" {
		t.Errorf("expected empty default branch, got %q", out.DefaultBranch)
	}
	found := false
	for _, n := range out.Notes {
		if strings.Contains(n, "gh") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a note mentioning gh, got %v", out.Notes)
	}
}

// --- scaffoldNextGuidance (ScaffoldCIOut.Next) tests ---

// TestScaffoldNextGuidance_ProtectionDetected verifies that when branch
// protection is active, Next explains all three mitigation options (GitHub
// App, admin PAT, method = "pr") and links the protected-branches doc
// section, without any of the old inaccurate phrasing.
func TestScaffoldNextGuidance_ProtectionDetected(t *testing.T) {
	next := scaffoldNextGuidance(RulesetCheckResult{
		HasRulesets:   true,
		DefaultBranch: "main",
	}, "")

	required := []string{
		`Branch protection/rulesets detected on "main"`,
		"GH013",
		"Pick one:",
		"GitHub App",
		"Contents, Pull requests and Actions",
		"RELEASE_APP_CLIENT_ID",
		"RELEASE_APP_PRIVATE_KEY",
		"bypass list",
		"Admin PAT",
		"fine-grained PAT",
		"secret RELEASE_TOKEN",
		`method = "pr"`,
		"~ALL",
		"~DEFAULT_BRANCH",
		"docs/versioning.md#protected-branches-and-rulesets",
	}
	for _, want := range required {
		if !strings.Contains(next, want) {
			t.Errorf("expected Next to mention %q, got: %s", want, next)
		}
	}

	banned := []string{"installation access token", "deploy key", "GitHub Actions app", "unaffected"}
	for _, bad := range banned {
		if strings.Contains(next, bad) {
			t.Errorf("expected Next to NOT mention %q, got: %s", bad, next)
		}
	}

	// Also reachable via classic protection alone (no rulesets).
	next = scaffoldNextGuidance(RulesetCheckResult{
		HasClassicProt: true,
		DefaultBranch:  "main",
	}, "")
	if !strings.Contains(next, "Pick one:") {
		t.Errorf("expected Next to mention the mitigation options for classic protection, got: %s", next)
	}
}

// TestScaffoldNextGuidance_NoProtection verifies that when no branch
// protection is detected, Next confirms both push and pr methods will work.
func TestScaffoldNextGuidance_NoProtection(t *testing.T) {
	next := scaffoldNextGuidance(RulesetCheckResult{}, "")

	for _, want := range []string{`"push"`, `"pr"`} {
		if !strings.Contains(next, want) {
			t.Errorf("expected Next to mention %s, got: %s", want, next)
		}
	}
	if strings.Contains(next, "three options") {
		t.Errorf("expected no-protection Next to omit protection guidance, got: %s", next)
	}
	if strings.Contains(next, "read secret") {
		t.Errorf("expected no secret note when secretName is unset, got: %s", next)
	}
}

// TestScaffoldNextGuidance_NoProtection_CustomSecret pins the combination the
// method-keyed branch used to cover: a configured non-default secretName with
// no branch protection detected must still name that secret and its setup,
// not fall into the bare "no protection" text.
func TestScaffoldNextGuidance_NoProtection_CustomSecret(t *testing.T) {
	next := scaffoldNextGuidance(RulesetCheckResult{}, "RELEASE_APP_TOKEN")
	for _, want := range []string{"No branch protection detected", "read secret RELEASE_APP_TOKEN", "Contents, Pull requests, Actions", "bypass list"} {
		if !strings.Contains(next, want) {
			t.Errorf("expected Next to mention %q, got: %s", want, next)
		}
	}

	// The default secret needs no extra note.
	if def := scaffoldNextGuidance(RulesetCheckResult{}, defaultReleaseSecret); strings.Contains(def, "read secret") {
		t.Errorf("expected no secret note for the default secret, got: %s", def)
	}
}

// TestScaffoldNextGuidance_PushWithSecret verifies that, with protection
// detected, the guidance names whatever secretName is configured — falling
// back to defaultReleaseSecret, not a placeholder, when secretName is unset.
// (scaffoldNextGuidance takes no method argument: the text never depends on
// version.method.)
func TestScaffoldNextGuidance_PushWithSecret(t *testing.T) {
	protection := RulesetCheckResult{HasRulesets: true, DefaultBranch: "main"}

	withSecret := scaffoldNextGuidance(protection, "RELEASE_APP_TOKEN")
	if !strings.Contains(withSecret, "secret RELEASE_APP_TOKEN") {
		t.Errorf("expected Next to name the configured secret, got: %s", withSecret)
	}

	// Falls back to defaultReleaseSecret (not a placeholder) when secretName
	// is unset.
	next := scaffoldNextGuidance(RulesetCheckResult{DefaultBranch: "main", HasRulesets: true}, "")
	if !strings.Contains(next, "secret "+defaultReleaseSecret) {
		t.Errorf("expected Next to fall back to secret %s when secretName is unset, got: %s", defaultReleaseSecret, next)
	}
}

// TestScaffoldCI_PopulatesNext verifies scaffoldCI wires Protection into Next
// end-to-end (no git remote in the temp root, so no protection is detected).
func TestScaffoldCI_PopulatesNext(t *testing.T) {
	root := t.TempDir()

	out, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	if out.Next == "" {
		t.Fatal("expected Next to be populated")
	}
	if !strings.Contains(out.Next, `"push"`) || !strings.Contains(out.Next, `"pr"`) {
		t.Errorf("expected Next to confirm both delivery methods work, got: %s", out.Next)
	}
}

// TestScaffoldCI_PushWithSecret_UsesConfiguredSecret is the AC9 manual
// verification (R10): with version.method = "push-with-secret" and a
// version.pushAuth.secretName that differs from defaultReleaseSecret
// (RELEASE_TOKEN), the scaffolded release-on-main.yml and promote-release.yml
// must rewrite their secrets.RELEASE_TOKEN reference
// — both in the checkout step's token: input (which controls the credential
// actions/checkout persists for `git push`) and in the GH_TOKEN env var
// (which controls `gh` CLI calls) — to the configured secret, while the
// secrets.GITHUB_TOKEN fallback at the end of the chain survives untouched.
// Other scaffolded workflows (verify-release-intent.yml etc.), which never
// reference RELEASE_TOKEN, are unaffected.
func TestScaffoldCI_PushWithSecret_UsesConfiguredSecret(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), `
[version]
method = "push-with-secret"

[version.pushAuth]
secretName = "RELEASE_APP_TOKEN"
`)

	out, err := scaffoldCI(root, false)
	if err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}
	for _, f := range out.Files {
		if f.Action != "created" {
			t.Errorf("file %s: expected action 'created', got %q", f.Path, f.Action)
		}
	}

	for _, dest := range []string{
		filepath.Join(".github", "workflows", "release-on-main.yml"),
		filepath.Join(".github", "workflows", "promote-release.yml"),
	} {
		content, err := os.ReadFile(filepath.Join(root, dest))
		if err != nil {
			t.Fatalf("read %s: %v", dest, err)
		}
		s := string(content)
		if !strings.Contains(s, "secrets.RELEASE_APP_TOKEN") {
			t.Errorf("%s: expected to reference secrets.RELEASE_APP_TOKEN, got:\n%s", dest, s)
		}
		if strings.Contains(s, "secrets.RELEASE_TOKEN") {
			t.Errorf("%s: expected no remaining secrets.RELEASE_TOKEN reference, got:\n%s", dest, s)
		}
		if !strings.Contains(s, "secrets.GITHUB_TOKEN") {
			t.Errorf("%s: expected the secrets.GITHUB_TOKEN fallback to survive, got:\n%s", dest, s)
		}
	}

	// verify-release-intent.yml never references RELEASE_TOKEN — its
	// GITHUB_TOKEN reference is left untouched.
	viContent, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "verify-release-intent.yml"))
	if err != nil {
		t.Fatalf("read verify-release-intent.yml: %v", err)
	}
	if !strings.Contains(string(viContent), "secrets.GITHUB_TOKEN") {
		t.Errorf("expected verify-release-intent.yml to keep secrets.GITHUB_TOKEN, got:\n%s", string(viContent))
	}

	// No remote in the temp root, so no protection is detected: Next must
	// still name the configured secret and its setup.
	if !strings.Contains(out.Next, "read secret RELEASE_APP_TOKEN") {
		t.Errorf("expected Next to name the configured secret RELEASE_APP_TOKEN, got: %s", out.Next)
	}
}

// TestScaffoldCI_SecretName_AnyMethod verifies that the RELEASE_TOKEN
// rewrite is keyed off a configured pushAuth.secretName alone, not gated on
// version.method == "push-with-secret": every method value with a
// non-default secretName rewrites all three token-chain workflows.
func TestScaffoldCI_SecretName_AnyMethod(t *testing.T) {
	for _, method := range []string{"push", "pr", "push-with-secret"} {
		t.Run(method, func(t *testing.T) {
			assertSecretRewritten(t, method)
		})
	}
}

func assertSecretRewritten(t *testing.T, method string) {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), fmt.Sprintf(`
[version]
method = %q

[version.pushAuth]
secretName = "MY_BOT"
`, method))

	if _, err := scaffoldCI(root, false); err != nil {
		t.Fatalf("scaffoldCI: %v", err)
	}

	for _, dest := range []string{
		filepath.Join(".github", "workflows", "release-on-main.yml"),
		filepath.Join(".github", "workflows", "promote-release.yml"),
	} {
		content, err := os.ReadFile(filepath.Join(root, dest))
		if err != nil {
			t.Fatalf("read %s: %v", dest, err)
		}
		s := string(content)
		if !strings.Contains(s, "secrets.MY_BOT") {
			t.Errorf("%s: expected to reference secrets.MY_BOT, got:\n%s", dest, s)
		}
		if strings.Contains(s, "secrets.RELEASE_TOKEN") {
			t.Errorf("%s: expected no remaining secrets.RELEASE_TOKEN reference, got:\n%s", dest, s)
		}
		if !strings.Contains(s, "secrets.GITHUB_TOKEN") {
			t.Errorf("%s: expected the secrets.GITHUB_TOKEN fallback to survive, got:\n%s", dest, s)
		}
	}
}

// TestScaffoldCI_InvalidSecretName verifies that a pushAuth.secretName that
// is not a legal GitHub Actions secret name fails scaffold_ci with a
// DomainError and writes no workflow file, instead of splicing it into YAML.
func TestScaffoldCI_InvalidSecretName(t *testing.T) {
	for _, bad := range []string{"1BAD", "MY-BOT", "MY BOT", "GITHUB_BOT", "a.b", "x'y"} {
		t.Run(bad, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), fmt.Sprintf(`
[version]
method = "push"

[version.pushAuth]
secretName = %q
`, bad))

			_, err := scaffoldCI(root, false)
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Fatalf("expected a DomainError for secretName %q, got: %v", bad, err)
			}
			if _, statErr := os.Stat(filepath.Join(root, ".github", "workflows", "release-on-main.yml")); !os.IsNotExist(statErr) {
				t.Errorf("expected no workflow written for invalid secretName %q", bad)
			}
		})
	}
}

// TestScaffoldCI_DefaultSecretName_NoRewrite verifies that an unset
// secretName, or one equal to defaultReleaseSecret (RELEASE_TOKEN), leaves
// the scaffolded token-chain workflows byte-identical to the embedded
// payloads — no rewrite is applied because the payload's own RELEASE_TOKEN
// fallback already does the right thing.
func TestScaffoldCI_DefaultSecretName_NoRewrite(t *testing.T) {
	payloadKeys := map[string]string{
		filepath.Join(".github", "workflows", "release-on-main.yml"): "release-on-main.yml",
		filepath.Join(".github", "workflows", "promote-release.yml"): "promote-release.yml",
	}
	payloads := Payloads()

	cases := []struct {
		name   string
		config string
	}{
		{name: "secretName unset"},
		{name: "secretName equals RELEASE_TOKEN", config: `
[version]
method = "push"

[version.pushAuth]
secretName = "RELEASE_TOKEN"
`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.config != "" {
				writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), tc.config)
			}

			if _, err := scaffoldCI(root, false); err != nil {
				t.Fatalf("scaffoldCI: %v", err)
			}

			for dest, payloadKey := range payloadKeys {
				want, ok := payloads[payloadKey]
				if !ok {
					t.Fatalf("payload %s not found", payloadKey)
				}
				got, err := os.ReadFile(filepath.Join(root, dest))
				if err != nil {
					t.Fatalf("read %s: %v", dest, err)
				}
				if string(got) != string(want) {
					t.Errorf("%s: expected byte-identical to embedded payload, got a diff", dest)
				}
			}
		})
	}
}

// --- verify_tag_ancestry tests ---

// initGitFixture creates a minimal git repo in dir with a commit, returning
// the commit hash.
func initGitFixture(t *testing.T, dir string) {
	t.Helper()
	cmds := [][]string{
		{"git", "init", "-b", "main"},
		{"git", "config", "user.name", "test"},
		{"git", "config", "user.email", "test@test.com"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init setup %v: %s: %v", args, out, err)
		}
	}
}

func gitCommit(t *testing.T, dir, msg string) {
	t.Helper()
	// Create a file to commit.
	f := filepath.Join(dir, msg+".txt")
	if err := os.WriteFile(f, []byte(msg), 0644); err != nil {
		t.Fatal(err)
	}
	cmds := [][]string{
		{"git", "add", "."},
		{"git", "commit", "-m", msg},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit %v: %s: %v", args, out, err)
		}
	}
}

func gitTag(t *testing.T, dir, tag string) {
	t.Helper()
	cmd := exec.Command("git", "tag", tag)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git tag %s: %s: %v", tag, out, err)
	}
}

// TestVerifyTagAncestry_PassOnAncestor verifies that a tag on an ancestor
// commit is reported as OK=true.
func TestVerifyTagAncestry_PassOnAncestor(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)

	// c1, tag v1.0.0, then c2 (HEAD).
	gitCommit(t, dir, "c1")
	gitTag(t, dir, "v1.0.0")
	gitCommit(t, dir, "c2")

	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if !out.OK {
		t.Errorf("expected OK=true, got false: %s", out.Details)
	}
}

// TestVerifyTagAncestry_FailOnNonAncestor verifies that a tag on a side branch
// commit is reported as OK=false.
func TestVerifyTagAncestry_FailOnNonAncestor(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)

	// c1 on main, branch off, tag on side branch, switch back to main.
	gitCommit(t, dir, "c1")

	cmd := exec.Command("git", "checkout", "-b", "side")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b side: %s: %v", out, err)
	}

	gitCommit(t, dir, "side-commit")
	gitTag(t, dir, "v2.0.0")

	cmd = exec.Command("git", "checkout", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout main: %s: %v", out, err)
	}

	gitCommit(t, dir, "c2-on-main")

	out, err := verifyTagAncestry(dir, "v2.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Errorf("expected OK=false for non-ancestor tag, got true")
	}
	if !strings.Contains(out.Details, "not an ancestor") {
		t.Errorf("expected 'not an ancestor' in details, got: %s", out.Details)
	}
}

// TestVerifyTagAncestry_UnknownTag verifies that a non-existent tag is
// reported as OK=false.
func TestVerifyTagAncestry_UnknownTag(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")

	out, err := verifyTagAncestry(dir, "v99.99.99")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Errorf("expected OK=false for unknown tag, got true")
	}
	if !strings.Contains(out.Details, "does not exist") {
		t.Errorf("expected 'does not exist' in details, got: %s", out.Details)
	}
	if !strings.Contains(out.Details, "Run `git fetch --tags`, then run this check again.") {
		t.Errorf("details must name the next step, got: %s", out.Details)
	}
}

// TestVerifyTagAncestry_EmptyTag verifies that an empty tag returns OK=false.
func TestVerifyTagAncestry_EmptyTag(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")

	out, err := verifyTagAncestry(dir, "")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Errorf("expected OK=false for empty tag, got true")
	}
	if want := "tag is required"; out.Details != want {
		t.Errorf("details = %q, want %q", out.Details, want)
	}
}

// gitReleaseCommit adds an empty commit that carries the release-source
// trailer and returns its SHA.
func gitReleaseCommit(t *testing.T, dir, source string) string {
	t.Helper()
	msg := "release: test\n\n" + releaseSourceTrailer + ": " + source
	gitOut(t, dir, "commit", "--allow-empty", "-m", msg)
	return gitOut(t, dir, "rev-parse", "HEAD")
}

// TestVerifyTagAncestry_ReleaseCommitSourceOnHead verifies that a tag on a
// release commit passes when its source commit is on HEAD history.
func TestVerifyTagAncestry_ReleaseCommitSourceOnHead(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	src := gitOut(t, dir, "rev-parse", "HEAD")
	gitReleaseCommit(t, dir, src)
	gitTag(t, dir, "v1.0.0")
	gitCommit(t, dir, "c2")

	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if !out.OK {
		t.Fatalf("expected OK=true, got false: %s", out.Details)
	}
	want := "Tag 'v1.0.0' sits on a release commit. Its source commit " + src + " is an ancestor of HEAD."
	if out.Details != want {
		t.Errorf("details = %q, want %q", out.Details, want)
	}
}

// TestVerifyTagAncestry_ReleaseCommitSourceOffHead verifies that a tag on a
// release commit fails when its source is on another branch, and that the
// text no longer tells the user to delete the tag.
func TestVerifyTagAncestry_ReleaseCommitSourceOffHead(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	gitOut(t, dir, "checkout", "-b", "side")
	gitCommit(t, dir, "side-commit")
	src := gitOut(t, dir, "rev-parse", "HEAD")
	gitReleaseCommit(t, dir, src)
	gitTag(t, dir, "v2.0.0")
	gitOut(t, dir, "checkout", "main")
	gitCommit(t, dir, "c2-on-main")

	out, err := verifyTagAncestry(dir, "v2.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Fatalf("expected OK=false, got true: %s", out.Details)
	}
	want := "Tag 'v2.0.0' (source commit " + src + ") is not an ancestor of HEAD. The release was made from another branch. Switch to the branch that holds commit " + src + ", then run this check again."
	if out.Details != want {
		t.Errorf("details = %q, want %q", out.Details, want)
	}
	for _, bad := range []string{"Delete", "git tag -d", ":refs/tags"} {
		if strings.Contains(out.Details, bad) {
			t.Errorf("details must not hold %q: %s", bad, out.Details)
		}
	}
}

// TestVerifyTagAncestry_NonAncestorNoTrailerKeepsNoDeleteAdvice verifies the
// plain non-ancestor text for a tag with no trailer.
func TestVerifyTagAncestry_NonAncestorNoTrailerKeepsNoDeleteAdvice(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	gitOut(t, dir, "checkout", "-b", "side")
	gitCommit(t, dir, "side-commit")
	gitTag(t, dir, "v3.0.0")
	gitOut(t, dir, "checkout", "main")
	gitCommit(t, dir, "c2-on-main")

	out, err := verifyTagAncestry(dir, "v3.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK || !strings.Contains(out.Details, "is not an ancestor of HEAD") {
		t.Errorf("expected non-ancestor failure, got OK=%v: %s", out.OK, out.Details)
	}
	if strings.Contains(out.Details, "Delete") {
		t.Errorf("details must not tell the user to delete the tag: %s", out.Details)
	}
}

// releaseChain builds a plain commit and n release commits, each pointing at
// the one before. It returns the plain commit and the last release commit.
func releaseChain(t *testing.T, dir string, n int) (base, last string) {
	t.Helper()
	initGitFixture(t, dir)
	gitCommit(t, dir, "base")
	base = gitOut(t, dir, "rev-parse", "HEAD")
	last = base
	for i := 0; i < n; i++ {
		last = gitReleaseCommit(t, dir, last)
	}
	return base, last
}

// TestVerifyTagAncestry_ChainAtHopLimit verifies that a chain of
// releaseChainMaxHops hops resolves to the plain commit.
func TestVerifyTagAncestry_ChainAtHopLimit(t *testing.T) {
	dir := t.TempDir()
	base, _ := releaseChain(t, dir, releaseChainMaxHops)
	gitTag(t, dir, "v1.0.0")

	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if !out.OK {
		t.Fatalf("expected OK=true at the hop limit, got false: %s", out.Details)
	}
	if !strings.Contains(out.Details, base) {
		t.Errorf("details should name source commit %s: %s", base, out.Details)
	}
}

// TestVerifyTagAncestry_ChainOverHopLimit verifies that one more hop fails
// with the hop-limit text.
func TestVerifyTagAncestry_ChainOverHopLimit(t *testing.T) {
	dir := t.TempDir()
	releaseChain(t, dir, releaseChainMaxHops+1)
	gitTag(t, dir, "v1.0.0")

	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Fatalf("expected OK=false over the hop limit, got true: %s", out.Details)
	}
	for _, want := range []string{"Tag 'v1.0.0': the release chain has more than 5 hops (stopped at ", "Check the Sdlc-Release-Source trailer of each commit from the tag down."} {
		if !strings.Contains(out.Details, want) {
			t.Errorf("details missing %q: %s", want, out.Details)
		}
	}
}

// TestVerifyTagAncestry_BadTrailerIsRefused verifies that a trailer that is not
// a full SHA fails with OK=false and is never passed to git.
func TestVerifyTagAncestry_BadTrailerIsRefused(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	bad := gitReleaseCommit(t, dir, "--not-a-sha")
	gitTag(t, dir, "v1.0.0")

	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK || !strings.Contains(out.Details, "bad "+releaseSourceTrailer+" trailer") {
		t.Errorf("expected bad-trailer failure, got OK=%v: %s", out.OK, out.Details)
	}
	if !strings.Contains(out.Details, bad) {
		t.Errorf("details must keep the commit %s unmasked: %s", bad, out.Details)
	}
	if want := "check the " + releaseSourceTrailer + " trailer of each commit from the tag down."; !strings.Contains(out.Details, want) {
		t.Errorf("details missing %q: %s", want, out.Details)
	}
}

// TestVerifyTagAncestry_MissingSourceCommitIsGitError verifies the git failure
// branch: the trailer is a full SHA of a commit that this repository does not
// hold.
func TestVerifyTagAncestry_MissingSourceCommitIsGitError(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")
	missing := strings.Repeat("ab", 20)
	gitReleaseCommit(t, dir, missing)
	gitTag(t, dir, "v1.0.0")

	if _, err := resolveReleaseSource(dir, gitOut(t, dir, "rev-parse", "HEAD")); err == nil {
		t.Fatal("resolveReleaseSource: want the git error, got nil")
	}
	out, err := verifyTagAncestry(dir, "v1.0.0")
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Fatalf("expected OK=false, got true: %s", out.Details)
	}
	for _, want := range []string{
		"Cannot follow the " + releaseSourceTrailer + " trailers of tag 'v1.0.0': ",
		missing,
		"Run `git fetch --all --tags`, then run this check again.",
	} {
		if !strings.Contains(out.Details, want) {
			t.Errorf("details missing %q: %s", want, out.Details)
		}
	}
}

// TestTagDetailText verifies the mask and the exact cut of the text that comes
// from the caller or from git.
func TestTagDetailText(t *testing.T) {
	atCap := strings.Repeat("é", tagDetailMaxRunes)
	if got := tagDetailText(atCap); got != atCap {
		t.Errorf("a text of exactly %d runes was changed: %q", tagDetailMaxRunes, got)
	}
	if got := tagDetailText(atCap + "é"); got != atCap+"…" {
		t.Errorf("a text one rune over the cap = %q, want the first %d runes and …", got, tagDetailMaxRunes)
	}
	if got := tagDetailText("fatal: https://user:hunter2secret@example.com/x.git a@b.com"); strings.Contains(got, "hunter2secret") || strings.Contains(got, "a@b.com") {
		t.Errorf("secret not masked: %q", got)
	}
}

// longTag is a valid git tag name one byte over the cap of the shown tag, and
// shownLongTag is its cut form. git limits a ref file name to 255 bytes.
var (
	longTag      = "v" + strings.Repeat("1", tagDetailMaxRunes)
	shownLongTag = "v" + strings.Repeat("1", tagDetailMaxRunes-1) + "…"
)

// TestVerifyTagAncestry_LongTagIsCutInEachDetails verifies the cut tag name in
// each Details text that is not the unknown-tag text.
func TestVerifyTagAncestry_LongTagIsCutInEachDetails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"plain ancestor", func(t *testing.T, dir string) {
			initGitFixture(t, dir)
			gitCommit(t, dir, "c1")
			gitTag(t, dir, longTag)
		}, "Tag '" + shownLongTag + "' is an ancestor of HEAD."},
		{"release commit", func(t *testing.T, dir string) {
			releaseChain(t, dir, 1)
			gitTag(t, dir, longTag)
		}, "Tag '" + shownLongTag + "' sits on a release commit."},
		{"chain too long", func(t *testing.T, dir string) {
			releaseChain(t, dir, releaseChainMaxHops+1)
			gitTag(t, dir, longTag)
		}, "Tag '" + shownLongTag + "': the release chain has more than 5 hops"},
		{"bad trailer", func(t *testing.T, dir string) {
			initGitFixture(t, dir)
			gitCommit(t, dir, "c1")
			gitReleaseCommit(t, dir, "--not-a-sha")
			gitTag(t, dir, longTag)
		}, "trailers of tag '" + shownLongTag + "': "},
		{"not an ancestor", func(t *testing.T, dir string) {
			initGitFixture(t, dir)
			gitCommit(t, dir, "c1")
			gitOut(t, dir, "checkout", "-b", "side")
			gitCommit(t, dir, "side-commit")
			gitTag(t, dir, longTag)
			gitOut(t, dir, "checkout", "main")
		}, "Tag '" + shownLongTag + "' (source commit "},
		{"no HEAD commit", func(t *testing.T, dir string) {
			initGitFixture(t, dir)
			gitCommit(t, dir, "c1")
			gitTag(t, dir, longTag)
			gitOut(t, dir, "checkout", "--orphan", "empty")
		}, "git merge-base error for tag '" + shownLongTag + "': "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			out, err := verifyTagAncestry(dir, longTag)
			if err != nil {
				t.Fatalf("verifyTagAncestry: %v", err)
			}
			if !strings.Contains(out.Details, tc.want) || strings.Contains(out.Details, longTag) {
				t.Errorf("details = %q, want the cut tag in %q", out.Details, tc.want)
			}
			if tc.name == "no HEAD commit" && !strings.Contains(out.Details, "Run `git log -1` to check that HEAD names a commit") {
				t.Errorf("details must name the next step: %s", out.Details)
			}
		})
	}
}

// TestVerifyTagAncestry_RegisteredTool calls the tool over an in-memory MCP
// session, so the root lookup, the input decode and the Markdown output run too.
func TestVerifyTagAncestry_RegisteredTool(t *testing.T) {
	dir := t.TempDir()
	base, _ := releaseChain(t, dir, 1)
	gitTag(t, dir, "v1.0.0")
	t.Chdir(dir)

	s := mcpserver.New("test", "0.0.0-test")
	RegisterScaffoldTools(s)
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

	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "verify_tag_ancestry" && !strings.Contains(tool.Description, fmt.Sprintf("at most %d hops", releaseChainMaxHops)) {
			t.Errorf("description does not name the hop limit: %s", tool.Description)
		}
	}

	for _, tc := range []struct{ tag, ok, details string }{
		{"v1.0.0", "true", "Its source commit " + base + " is an ancestor of HEAD."},
		{"v9.9.9", "false", "unknown tag: 'v9.9.9' does not exist in this repository"},
	} {
		res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "verify_tag_ancestry", Arguments: map[string]any{"tag": tc.tag}})
		if err != nil {
			t.Fatalf("CallTool(%s): %v", tc.tag, err)
		}
		if res.IsError || len(res.Content) == 0 {
			t.Fatalf("CallTool(%s) = %+v, want a normal result", tc.tag, res)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, "ok: "+tc.ok) || !strings.Contains(text, tc.details) {
			t.Errorf("CallTool(%s) text =\n%s\nwant ok %s and %q", tc.tag, text, tc.ok, tc.details)
		}
	}
}

// TestVerifyTagAncestry_LongTagIsMaskedAndCut verifies that a 300-rune tag is
// masked and cut to 200 runes inside Details.
func TestVerifyTagAncestry_LongTagIsMaskedAndCut(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "c1")

	tag := "a@b.com" + strings.Repeat("é", 293) // 300 runes
	if n := len([]rune(tag)); n != 300 {
		t.Fatalf("test setup: tag has %d runes, want 300", n)
	}
	out, err := verifyTagAncestry(dir, tag)
	if err != nil {
		t.Fatalf("verifyTagAncestry: %v", err)
	}
	if out.OK {
		t.Fatalf("expected OK=false for an unknown tag, got true")
	}
	if strings.Contains(out.Details, "a@b.com") {
		t.Errorf("details must not hold the unmasked email: %s", out.Details)
	}
	if strings.Contains(out.Details, strings.Repeat("é", 201)) {
		t.Errorf("details must hold at most 200 runes of the tag: %s", out.Details)
	}
	if !strings.Contains(out.Details, "…") {
		t.Errorf("details must show the cut marker: %s", out.Details)
	}
}

// --- openspec_enrich (enrichConfig) tests ---

// TestEnrichConfig_AppendNewBlock verifies that enrichConfig appends the
// managed block to a file without one.
func TestEnrichConfig_AppendNewBlock(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "openspec")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("name: test-project\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig: %v", err)
	}
	if out.Action != "append" {
		t.Errorf("expected action 'append', got %q", out.Action)
	}
	if !out.Changed {
		t.Error("expected Changed=true")
	}

	data, _ := os.ReadFile(configPath)
	content := string(data)
	if !strings.Contains(content, "BEGIN MANAGED BY sdlc-v2") {
		t.Error("written file does not contain managed block")
	}
}

// TestEnrichConfig_Unchanged verifies that enrichConfig is idempotent.
func TestEnrichConfig_Unchanged(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "openspec")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("name: test-project\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// First call: append.
	_, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig (first): %v", err)
	}

	// Second call: unchanged.
	out, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig (second): %v", err)
	}
	if out.Action != "unchanged" {
		t.Errorf("expected action 'unchanged', got %q", out.Action)
	}
	if out.Changed {
		t.Error("expected Changed=false")
	}
}

// TestEnrichConfig_SkipExistingContext verifies that enrichConfig refuses to
// inject when a top-level context: key already exists outside the managed block.
func TestEnrichConfig_SkipExistingContext(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "openspec")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("name: test-project\ncontext: existing stuff\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig: %v", err)
	}
	if out.Action != "skipped-existing-context" {
		t.Errorf("expected action 'skipped-existing-context', got %q", out.Action)
	}
	if out.Warning == "" {
		t.Error("expected non-empty warning")
	}
}

// TestEnrichConfig_Remove verifies that enrichConfig removes the managed block.
func TestEnrichConfig_Remove(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "openspec")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("name: test-project\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Append first.
	_, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig (append): %v", err)
	}

	// Remove.
	out, err := enrichConfig(root, OpenspecEnrichIn{Remove: true})
	if err != nil {
		t.Fatalf("enrichConfig (remove): %v", err)
	}
	if out.Action != "removed" {
		t.Errorf("expected action 'removed', got %q", out.Action)
	}
	if !out.Changed {
		t.Error("expected Changed=true")
	}

	data, _ := os.ReadFile(configPath)
	if strings.Contains(string(data), "BEGIN MANAGED BY sdlc-v2") {
		t.Error("managed block should have been removed")
	}
}

// TestEnrichConfig_MissingFile verifies error on missing config.yaml.
func TestEnrichConfig_MissingFile(t *testing.T) {
	root := t.TempDir()

	out, err := enrichConfig(root, OpenspecEnrichIn{})
	if err != nil {
		t.Fatalf("enrichConfig: %v", err)
	}
	if out.OK {
		t.Error("expected OK=false for missing file")
	}
	if out.Action != "missing" {
		t.Errorf("expected action 'missing', got %q", out.Action)
	}
}

// --- updateOutdated, atomic write and read limit tests ---

// noGhExec is a scaffoldExecFunc that fails every call, so the branch
// protection check degrades to a note and no real git or gh binary runs.
func noGhExec(name string, args []string, opts execx.Options) (string, error) {
	return "", errors.New("exec disabled in test")
}

// scaffoldActions maps each file path of out to its action.
func scaffoldActions(out ScaffoldCIOut) map[string]string {
	m := map[string]string{}
	for _, f := range out.Files {
		m[f.Path] = f.Action
	}
	return m
}

// TestScaffoldCI_UpdateOutdated_UpdatesOutdatedKeepsCurrent verifies the
// updateOutdated mode rewrites only the file below the bundled version and
// leaves a current file with a local edit alone.
func TestScaffoldCI_UpdateOutdated_UpdatesOutdatedKeepsCurrent(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith (create): %v", err)
	}

	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(filepath.Join(root, outdatedRel), []byte("# release-on-main-version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	currentRel := filepath.Join(".github", "workflows", "check-changelog.yml")
	edited := string(Payloads()["check-changelog.yml"]) + "# local edit\n"
	if err := os.WriteFile(filepath.Join(root, currentRel), []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith (updateOutdated): %v", err)
	}
	actions := scaffoldActions(out)
	if actions[outdatedRel] != "overwritten" {
		t.Errorf("%s: expected 'overwritten', got %q", outdatedRel, actions[outdatedRel])
	}
	for _, entry := range scaffoldManifest {
		if entry.Dest != outdatedRel && actions[entry.Dest] != "skipped" {
			t.Errorf("%s: expected 'skipped', got %q", entry.Dest, actions[entry.Dest])
		}
	}
	if len(out.Warnings) != 0 {
		t.Errorf("expected no warnings, got %v", out.Warnings)
	}

	got, err := os.ReadFile(filepath.Join(root, currentRel))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != edited {
		t.Errorf("%s: local edit must stay in a current file", currentRel)
	}
	got, err = os.ReadFile(filepath.Join(root, outdatedRel))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(Payloads()["release-on-main.yml"]) {
		t.Errorf("%s: expected the bundled content after the update", outdatedRel)
	}
}

// TestScaffoldCI_UpdateOutdated_SecondRunSkips verifies the mode is
// idempotent: a fresh project is created, then every file is skipped.
func TestScaffoldCI_UpdateOutdated_SecondRunSkips(t *testing.T) {
	root := t.TempDir()

	out, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith (first): %v", err)
	}
	for _, f := range out.Files {
		if f.Action != "created" {
			t.Errorf("first run %s: expected 'created', got %q", f.Path, f.Action)
		}
	}
	if out.Mode != "updateOutdated" {
		t.Errorf("first run: expected mode 'updateOutdated', got %q", out.Mode)
	}
	if out.Warnings == nil || len(out.Warnings) != 0 {
		t.Errorf("first run: expected an empty non-nil warnings list, got %#v", out.Warnings)
	}

	out, err = scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith (second): %v", err)
	}
	for _, f := range out.Files {
		if f.Action != "skipped" {
			t.Errorf("second run %s: expected 'skipped', got %q", f.Path, f.Action)
		}
	}
	if out.Warnings == nil || len(out.Warnings) != 0 {
		t.Errorf("second run: expected an empty non-nil warnings list, got %#v", out.Warnings)
	}
}

// TestScaffoldCI_ModeEcho verifies the output names the overwrite mode of
// the call.
func TestScaffoldCI_ModeEcho(t *testing.T) {
	for _, tc := range []struct {
		opts scaffoldOptions
		want string
	}{
		{scaffoldOptions{}, "default"},
		{scaffoldOptions{Force: true}, "force"},
		{scaffoldOptions{UpdateOutdated: true}, "updateOutdated"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			out, err := scaffoldCIWith(t.TempDir(), tc.opts, noGhExec)
			if err != nil {
				t.Fatalf("scaffoldCIWith: %v", err)
			}
			if out.Mode != tc.want {
				t.Errorf("expected mode %q, got %q", tc.want, out.Mode)
			}
		})
	}
}

// TestScaffoldCI_UpdateOutdated_MigratesLegacy verifies updateOutdated
// migrates a legacy .js file like force does.
func TestScaffoldCI_UpdateOutdated_MigratesLegacy(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, ".github", "scripts", "check-changelog.js")
	if err := os.MkdirAll(filepath.Dir(legacy), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("const CHECK_CHANGELOG_SCRIPT_VERSION = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith: %v", err)
	}
	rel := filepath.Join(".github", "scripts", "check-changelog.cjs")
	if got := scaffoldActions(out)[rel]; got != "migrated" {
		t.Errorf("%s: expected 'migrated', got %q", rel, got)
	}
	if out.Warnings == nil || len(out.Warnings) != 0 {
		t.Errorf("expected an empty non-nil warnings list, got %#v", out.Warnings)
	}
	if scaffoldFileExists(legacy) {
		t.Error("legacy file should have been deleted")
	}
	got, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("new file should exist after migration: %v", err)
	}
	if string(got) != string(Payloads()["check-changelog.cjs"]) {
		t.Errorf("%s: expected the bundled content after the migration", rel)
	}
}

// TestScaffoldCI_Migration_WriteFailureKeepsLegacy verifies a migration
// writes the new file before it deletes the legacy file: when the write
// fails, the legacy file stays with its content. A folder at the new path
// makes the rename fail, so the test needs no chmod.
func TestScaffoldCI_Migration_WriteFailureKeepsLegacy(t *testing.T) {
	for name, opts := range map[string]scaffoldOptions{
		"force":          {Force: true},
		"updateOutdated": {UpdateOutdated: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			scripts := filepath.Join(root, ".github", "scripts")
			legacy := filepath.Join(scripts, "check-changelog.js")
			dest := filepath.Join(scripts, "check-changelog.cjs")
			if err := os.MkdirAll(dest, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dest, "block"), []byte("x"), 0644); err != nil {
				t.Fatal(err)
			}
			old := []byte("const CHECK_CHANGELOG_SCRIPT_VERSION = 1;\n")
			if err := os.WriteFile(legacy, old, 0644); err != nil {
				t.Fatal(err)
			}

			_, err := scaffoldCIWith(root, opts, noGhExec)
			var ie *mcpserver.InfraError
			if !errors.As(err, &ie) {
				t.Fatalf("expected *mcpserver.InfraError, got %T: %v", err, err)
			}
			if !strings.HasPrefix(ie.Msg, "write "+dest+": ") {
				t.Errorf("message must start with %q, got %q", "write "+dest+": ", ie.Msg)
			}
			got, readErr := os.ReadFile(legacy)
			if readErr != nil {
				t.Fatalf("legacy file must stay after a failed migration write: %v", readErr)
			}
			if string(got) != string(old) {
				t.Errorf("legacy file content changed, got %q", got)
			}
		})
	}
}

// TestScaffoldCI_NoMode_WarningsNameUpdateOutdated verifies the default mode
// reports an outdated file and a legacy file with the updateOutdated fix text.
func TestScaffoldCI_NoMode_WarningsNameUpdateOutdated(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith (create): %v", err)
	}
	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(filepath.Join(root, outdatedRel), []byte("# release-on-main-version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, ".github", "scripts", "check-changelog.js")
	if err := os.Remove(filepath.Join(root, ".github", "scripts", "check-changelog.cjs")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("const CHECK_CHANGELOG_SCRIPT_VERSION = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith: %v", err)
	}
	current := scaffoldPayloadVersion(t, "release-on-main.yml")
	want := []string{
		"Legacy file found: " + filepath.Join(".github", "scripts", "check-changelog.js") + " → run scaffold_ci with updateOutdated true to migrate to " + filepath.Join(".github", "scripts", "check-changelog.cjs"),
		fmt.Sprintf("%s is outdated (installed: v1, current: v%d). Run scaffold_ci with updateOutdated true to update.", outdatedRel, current),
	}
	got := append([]string(nil), out.Warnings...)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("warnings mismatch:\n got: %q\nwant: %q", got, want)
	}
}

// TestScaffoldCI_ForceAndUpdateOutdated_DomainError verifies both inputs
// together give a DomainError before any file is read or written.
func TestScaffoldCI_ForceAndUpdateOutdated_DomainError(t *testing.T) {
	root := t.TempDir()

	_, err := scaffoldCIWith(root, scaffoldOptions{Force: true, UpdateOutdated: true}, noGhExec)
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("expected *mcpserver.DomainError, got %T: %v", err, err)
	}
	if de.Msg != "force and updateOutdated cannot both be true" {
		t.Errorf("unexpected message %q", de.Msg)
	}
	const wantSuggestion = "Pass only one of the two inputs. Use updateOutdated true to update outdated files and keep current ones. Use force true to rewrite every file. Then run scaffold_ci again."
	if de.Suggestion != wantSuggestion {
		t.Errorf("unexpected suggestion %q", de.Suggestion)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".github")); !os.IsNotExist(statErr) {
		t.Errorf(".github must not exist after the conflict error, stat err: %v", statErr)
	}
}

// TestScaffoldCI_AtomicWrite_FailureKeepsOldContent verifies a failed write
// in a read-only folder gives an InfraError and keeps the old file content.
func TestScaffoldCI_AtomicWrite_FailureKeepsOldContent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith (create): %v", err)
	}
	workflows := filepath.Join(root, ".github", "workflows")
	target := filepath.Join(workflows, "release-on-main.yml")
	old := []byte("# release-on-main-version: 1\n")
	if err := os.WriteFile(target, old, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(workflows, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(workflows, 0755) })

	_, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("expected *mcpserver.InfraError, got %T: %v", err, err)
	}
	if !strings.HasPrefix(ie.Msg, "write "+target+": ") {
		t.Errorf("message must start with %q, got %q", "write "+target+": ", ie.Msg)
	}
	wantSuggestion := fmt.Sprintf("Check write permission on %s and its folder, and free disk space on the project root. Then run scaffold_ci again.", target)
	if ie.Suggestion != wantSuggestion {
		t.Errorf("unexpected suggestion %q", ie.Suggestion)
	}
	if ie.Cause == nil {
		t.Error("the InfraError must carry the write error as Cause")
	}
	if left, _ := filepath.Glob(target + ".tmp-*"); len(left) != 0 {
		t.Errorf("a failed write must leave no temp file, found %v", left)
	}
	got, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(old) {
		t.Errorf("old content must stay after a failed write, got %q", got)
	}
}

// TestScaffoldCI_AtomicWrite_SuccessKeepsModeAndLeavesNoTemp verifies a
// successful write leaves no temp file, creates a new file with mode 0644,
// and keeps the mode of an existing file on an overwrite.
func TestScaffoldCI_AtomicWrite_SuccessKeepsModeAndLeavesNoTemp(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith (create): %v", err)
	}
	created := filepath.Join(root, ".github", "workflows", "check-changelog.yml")
	info, err := os.Stat(created)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0644 {
		t.Errorf("created file: expected mode 0644, got %o", got)
	}

	target := filepath.Join(root, ".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(target, []byte("# release-on-main-version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0755); err != nil {
		t.Fatal(err)
	}
	for name, opts := range map[string]scaffoldOptions{
		"updateOutdated": {UpdateOutdated: true},
		"force":          {Force: true},
	} {
		out, err := scaffoldCIWith(root, opts, noGhExec)
		if err != nil {
			t.Fatalf("%s: scaffoldCIWith: %v", name, err)
		}
		rel := filepath.Join(".github", "workflows", "release-on-main.yml")
		if got := scaffoldActions(out)[rel]; got != "overwritten" {
			t.Errorf("%s: expected 'overwritten', got %q", name, got)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0755 {
			t.Errorf("%s: an overwrite must keep mode 0755, got %o", name, got)
		}
		if err := os.WriteFile(target, []byte("# release-on-main-version: 1\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{filepath.Join(root, ".github", "workflows"), filepath.Join(root, ".github", "scripts")} {
		if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp-*")); len(left) != 0 {
			t.Errorf("a successful write must leave no temp file, found %v", left)
		}
	}
}

// ciFileOfSize returns CI file content of exactly size bytes that starts with
// a version 1 marker for release-on-main.yml.
func ciFileOfSize(size int) []byte {
	head := "# release-on-main-version: 1\n"
	return []byte(head + strings.Repeat("x", size-len(head)))
}

// TestScaffoldCI_ReadLimit_AtLimitIsRead verifies a file of exactly the read
// limit is read and gets an action in every mode.
func TestScaffoldCI_ReadLimit_AtLimitIsRead(t *testing.T) {
	rel := filepath.Join(".github", "workflows", "release-on-main.yml")
	for _, tc := range []struct {
		name string
		opts scaffoldOptions
		want string
	}{
		{"default", scaffoldOptions{}, "outdated"},
		{"force", scaffoldOptions{Force: true}, "overwritten"},
		{"updateOutdated", scaffoldOptions{UpdateOutdated: true}, "overwritten"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, rel), ciFileOfSize(maxCheckedFileBytes), 0644); err != nil {
				t.Fatal(err)
			}

			out, err := scaffoldCIWith(root, tc.opts, noGhExec)
			if err != nil {
				t.Fatalf("scaffoldCIWith: %v", err)
			}
			if got := scaffoldActions(out)[rel]; got != tc.want {
				t.Errorf("%s: expected %q, got %q", rel, tc.want, got)
			}
		})
	}
}

// TestScaffoldCI_ReadLimit_AboveLimitIsDataError verifies a file one byte
// above the read limit gives a DataError in force, updateOutdated and
// default mode, in ciScriptDrift too, and stays unchanged.
func TestScaffoldCI_ReadLimit_AboveLimitIsDataError(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join(".github", "workflows", "release-on-main.yml")
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	content := ciFileOfSize(maxCheckedFileBytes + 1)
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}

	const suggestion = "The installed file is larger than 1 MiB, so it is not a plugin CI file. Restore the file with git or delete it. Then run the same call again."
	wantMsg := fmt.Sprintf("check installed version of CI script %s: read %s: installed CI file is too large: %d bytes, over the %d byte limit",
		rel, path, maxCheckedFileBytes+1, maxCheckedFileBytes)
	check := func(t *testing.T, err error) {
		t.Helper()
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Fatalf("expected *mcpserver.DataError, got %T: %v", err, err)
		}
		if !errors.Is(err, errCIFileTooLarge) {
			t.Error("the DataError must wrap errCIFileTooLarge")
		}
		if de.Suggestion != suggestion {
			t.Errorf("unexpected suggestion %q", de.Suggestion)
		}
		if de.Msg != wantMsg {
			t.Errorf("unexpected message:\n got: %q\nwant: %q", de.Msg, wantMsg)
		}
	}
	for name, opts := range map[string]scaffoldOptions{
		"default":        {},
		"force":          {Force: true},
		"updateOutdated": {UpdateOutdated: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := scaffoldCIWith(root, opts, noGhExec)
			check(t, err)
		})
	}
	t.Run("ciScriptDrift", func(t *testing.T) {
		_, err := ciScriptDrift(root)
		check(t, err)
	})

	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(content) {
		t.Error("the oversize file must stay unchanged")
	}
}

// TestScaffoldUpdateOutdatedMarkerEdges verifies the two version-marker edges
// of the updateOutdated mode: a file with no marker counts as version 1 and is
// overwritten, and an installed version above the bundled one is skipped.
func TestScaffoldUpdateOutdatedMarkerEdges(t *testing.T) {
	root := t.TempDir()
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith (create): %v", err)
	}
	noMarkerRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(filepath.Join(root, noMarkerRel), []byte("name: no marker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	aboveRel := filepath.Join(".github", "workflows", "check-changelog.yml")
	above := "# check-changelog-version: 999\n"
	if err := os.WriteFile(filepath.Join(root, aboveRel), []byte(above), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
	if err != nil {
		t.Fatalf("scaffoldCIWith: %v", err)
	}
	actions := scaffoldActions(out)
	if actions[noMarkerRel] != "overwritten" {
		t.Errorf("%s: expected 'overwritten', got %q", noMarkerRel, actions[noMarkerRel])
	}
	if actions[aboveRel] != "skipped" {
		t.Errorf("%s: expected 'skipped', got %q", aboveRel, actions[aboveRel])
	}
	wantWarnings := []string{fmt.Sprintf("%s had no version marker, so it counted as v1 and was overwritten with v%d. Git keeps the old content of a committed file.",
		noMarkerRel, scaffoldPayloadVersion(t, "release-on-main.yml"))}
	if !reflect.DeepEqual(out.Warnings, wantWarnings) {
		t.Errorf("warnings mismatch:\n got: %q\nwant: %q", out.Warnings, wantWarnings)
	}
	got, err := os.ReadFile(filepath.Join(root, aboveRel))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != above {
		t.Errorf("%s: a file above the bundled version must stay unchanged", aboveRel)
	}
}

// TestScaffoldCIScriptDriftActionValues verifies each ciScriptDrift action is
// one of current, outdated or missing for every file state.
func TestScaffoldCIScriptDriftActionValues(t *testing.T) {
	root := t.TempDir()
	valid := map[string]bool{"current": true, "outdated": true, "missing": true}
	check := func(label string) map[string]string {
		t.Helper()
		entries, err := ciScriptDrift(root)
		if err != nil {
			t.Fatalf("%s: ciScriptDrift: %v", label, err)
		}
		m := map[string]string{}
		for _, e := range entries {
			if !valid[e.Action] {
				t.Errorf("%s: %s has action %q", label, e.Script, e.Action)
			}
			m[e.Script] = e.Action
		}
		return m
	}

	if m := check("empty project"); m[filepath.Join(".github", "workflows", "release-on-main.yml")] != "missing" {
		t.Errorf("empty project: expected 'missing', got %v", m)
	}
	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith: %v", err)
	}
	for script, action := range check("fresh project") {
		if action != "current" {
			t.Errorf("fresh project: %s expected 'current', got %q", script, action)
		}
	}
	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	if err := os.WriteFile(filepath.Join(root, outdatedRel), []byte("# release-on-main-version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if m := check("outdated"); m[outdatedRel] != "outdated" {
		t.Errorf("outdated: expected 'outdated', got %q", m[outdatedRel])
	}
}

// TestScaffoldReadLimitLegacyPath verifies the read limit applies to the
// legacy .js path: a file of exactly the limit is read, a larger one gives a
// DataError.
func TestScaffoldReadLimitLegacyPath(t *testing.T) {
	legacyRel := filepath.Join(".github", "scripts", "check-changelog.js")
	for _, tc := range []struct {
		name    string
		size    int
		wantErr bool
	}{
		{"at limit", maxCheckedFileBytes, false},
		{"above limit", maxCheckedFileBytes + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, legacyRel)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			content := append([]byte("const CHECK_CHANGELOG_SCRIPT_VERSION = 1;\n"), make([]byte, tc.size)...)[:tc.size]
			if err := os.WriteFile(path, content, 0644); err != nil {
				t.Fatal(err)
			}
			_, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec)
			var de *mcpserver.DataError
			if tc.wantErr {
				if !errors.As(err, &de) {
					t.Fatalf("expected *mcpserver.DataError, got %T: %v", err, err)
				}
				if !errors.Is(err, errCIFileTooLarge) {
					t.Error("the DataError must wrap errCIFileTooLarge")
				}
				if de.Suggestion != ciFileTooLargeSuggestion {
					t.Errorf("unexpected suggestion %q", de.Suggestion)
				}
				wantMsg := fmt.Sprintf("check installed version of CI script %s: read %s: installed CI file is too large: %d bytes, over the %d byte limit",
					filepath.Join(".github", "scripts", "check-changelog.cjs"), path, tc.size, maxCheckedFileBytes)
				if de.Msg != wantMsg {
					t.Errorf("unexpected message:\n got: %q\nwant: %q", de.Msg, wantMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("scaffoldCIWith: %v", err)
			}
		})
	}
}

// TestScaffoldVersionRead_InfraError verifies a stat or read failure of an
// installed CI file, other than the size limit, gives an InfraError in
// scaffold_ci and in ciScriptDrift. A symlink loop at the destination makes
// the stat fail with no chmod; an unreadable file makes the open fail.
func TestScaffoldVersionRead_InfraError(t *testing.T) {
	rel := filepath.Join(".github", "workflows", "release-on-main.yml")
	setups := map[string]func(t *testing.T, path string){
		"symlink loop": func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Base(path), path); err != nil {
				t.Skipf("symlink not supported: %v", err)
			}
		},
		"unreadable file": func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores file permissions")
			}
			if err := os.WriteFile(path, []byte("# release-on-main-version: 1\n"), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			setup(t, path)

			check := func(label string, err error, wantSuggestion string) {
				t.Helper()
				var ie *mcpserver.InfraError
				if !errors.As(err, &ie) {
					t.Fatalf("%s: expected *mcpserver.InfraError, got %T: %v", label, err, err)
				}
				if !strings.HasPrefix(ie.Msg, "check installed version of CI script "+rel+": ") {
					t.Errorf("%s: unexpected message %q", label, ie.Msg)
				}
				if ie.Suggestion != wantSuggestion {
					t.Errorf("%s: unexpected suggestion %q", label, ie.Suggestion)
				}
				if ie.Cause == nil {
					t.Errorf("%s: the InfraError must carry the read error as Cause", label)
				}
			}
			_, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
			check("scaffoldCIWith", err, "Check read permission on the CI script file named in the message above, then retry scaffold_ci.")
			_, err = ciScriptDrift(root)
			check("ciScriptDrift", err, "Check read permission on the CI script file named in the message above, then re-run the same setup_prepare or validate call.")
		})
	}
}

// TestScaffoldReadersAgreeOnLargeFile verifies scaffold_ci, the drift read of
// setup_prepare and validate give the same DataError for a file above the limit.
func TestScaffoldReadersAgreeOnLargeFile(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join(".github", "workflows", "release-on-main.yml")
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, ciFileOfSize(maxCheckedFileBytes+1), 0644); err != nil {
		t.Fatal(err)
	}

	_, scaffoldErr := scaffoldCIWith(root, scaffoldOptions{}, noGhExec)
	_, driftErr := ciScriptDrift(root)
	_, validateErr := validateCIScriptDrift(root)
	for name, err := range map[string]error{"scaffoldCIWith": scaffoldErr, "ciScriptDrift": driftErr, "validateCIScriptDrift": validateErr} {
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Errorf("%s: expected *mcpserver.DataError, got %T: %v", name, err, err)
			continue
		}
		if de.Suggestion != ciFileTooLargeSuggestion {
			t.Errorf("%s: unexpected suggestion %q", name, de.Suggestion)
		}
		if !errors.Is(err, errCIFileTooLarge) {
			t.Errorf("%s: the DataError must wrap errCIFileTooLarge", name)
		}
	}
}

// scaffoldFileExists reports whether path exists and is not a directory. Any
// stat error counts as absent: tests use it only on paths they created.
func scaffoldFileExists(path string) bool {
	ok, err := scaffoldRegularFileExists(path)
	return err == nil && ok
}

// scaffoldPayloadVersion returns the bundled version of the manifest entry
// with the given payload key.
func scaffoldPayloadVersion(t *testing.T, key string) int {
	t.Helper()
	for _, e := range scaffoldManifest {
		if e.PayloadKey == key {
			return scaffoldExtractVersion(string(Payloads()[key]), e.VersionRegex)
		}
	}
	t.Fatalf("no manifest entry for payload %q", key)
	return 0
}

// --- releases off ---

const releasesOffTOML = "[version.tag]\nenabled = false\n\n[version.versionFile]\nenabled = false\n"

// writeReleasesConfig writes TOML to the config file of root.
func writeReleasesConfig(t *testing.T, root, toml string) {
	t.Helper()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), toml)
}

// TestScaffoldCI_ReleasesOff_CreatesNothing verifies that with both switches
// off and no CI file installed, each mode writes no file and gives one warning.
func TestScaffoldCI_ReleasesOff_CreatesNothing(t *testing.T) {
	modes := map[string]scaffoldOptions{
		scaffoldModeDefault:        {},
		scaffoldModeForce:          {Force: true},
		scaffoldModeUpdateOutdated: {UpdateOutdated: true},
	}
	for name, opts := range modes {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeReleasesConfig(t, root, releasesOffTOML)

			out, err := scaffoldCIWith(root, opts, noGhExec)
			if err != nil {
				t.Fatalf("scaffoldCIWith: %v", err)
			}
			if len(out.Files) != len(scaffoldManifest) {
				t.Fatalf("expected %d file reports, got %d", len(scaffoldManifest), len(out.Files))
			}
			for _, f := range out.Files {
				if f.Action != "skipped" {
					t.Errorf("%s: expected 'skipped', got %q", f.Path, f.Action)
				}
				// nil tells this skip apart from the skip of a current file.
				if f.InstalledVersion != nil {
					t.Errorf("%s: installedVersion = %d, want null", f.Path, *f.InstalledVersion)
				}
				if scaffoldFileExists(filepath.Join(root, f.Path)) {
					t.Errorf("%s: a file was written", f.Path)
				}
			}
			if !reflect.DeepEqual(out.Warnings, []string{releasesOffWarning}) {
				t.Errorf("warnings = %v, want only %q", out.Warnings, releasesOffWarning)
			}
			if want := "Releases are off in .sdlc-v2/config.toml: no new CI file was created."; releasesOffWarning != want {
				t.Errorf("warning text = %q, want %q", releasesOffWarning, want)
			}
			if want := "Releases are off. To make releases again, set version.tag.enabled or version.versionFile.enabled to true, then run scaffold_ci. That run gives the branch protection and push auth steps."; out.Next != want {
				t.Errorf("next = %q, want %q", out.Next, want)
			}
			if _, err := os.Stat(filepath.Join(root, ".github")); err == nil {
				t.Error(".github folder was created")
			}
		})
	}
}

// TestScaffoldCI_ReleasesOff_KeepsInstalledFiles verifies that with both
// switches off, an installed old file still gets its outdated, overwritten or
// migrated action.
func TestScaffoldCI_ReleasesOff_KeepsInstalledFiles(t *testing.T) {
	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	legacyRel := filepath.Join(".github", "scripts", "check-changelog.js")
	newChangelogRel := filepath.Join(".github", "scripts", "check-changelog.cjs")

	setup := func(t *testing.T) string {
		root := t.TempDir()
		writeReleasesConfig(t, root, releasesOffTOML)
		writeFile(t, filepath.Join(root, outdatedRel), "# release-on-main-version: 1\n")
		writeFile(t, filepath.Join(root, legacyRel), "// legacy\n")
		return root
	}

	t.Run("default", func(t *testing.T) {
		root := setup(t)
		out, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec)
		if err != nil {
			t.Fatal(err)
		}
		actions := scaffoldActions(out)
		if actions[outdatedRel] != "outdated" || actions[newChangelogRel] != "outdated" {
			t.Errorf("actions = %v, want outdated for the old files", actions)
		}
		joined := strings.Join(out.Warnings, "\n")
		if !strings.Contains(joined, outdatedRel+" is outdated") || !strings.Contains(joined, "Legacy file found") {
			t.Errorf("outdated warnings missing: %v", out.Warnings)
		}
		if !strings.Contains(joined, releasesOffWarning) {
			t.Errorf("releases off warning missing: %v", out.Warnings)
		}
	})

	t.Run("updateOutdated", func(t *testing.T) {
		root := setup(t)
		out, err := scaffoldCIWith(root, scaffoldOptions{UpdateOutdated: true}, noGhExec)
		if err != nil {
			t.Fatal(err)
		}
		actions := scaffoldActions(out)
		if actions[outdatedRel] != "overwritten" || actions[newChangelogRel] != "migrated" {
			t.Errorf("actions = %v, want overwritten and migrated", actions)
		}
		if scaffoldFileExists(filepath.Join(root, legacyRel)) {
			t.Error("legacy file stays after the migration")
		}
	})

	t.Run("force", func(t *testing.T) {
		root := setup(t)
		out, err := scaffoldCIWith(root, scaffoldOptions{Force: true}, noGhExec)
		if err != nil {
			t.Fatal(err)
		}
		actions := scaffoldActions(out)
		if actions[outdatedRel] != "overwritten" || actions[newChangelogRel] != "migrated" {
			t.Errorf("actions = %v, want overwritten and migrated", actions)
		}
	})
}

// TestScaffoldCI_ReleasesOnOrUnreadable_CreatesFiles verifies that with
// releases on, with changelog on, or with a [version] table that cannot be
// read, scaffold_ci creates every file as before.
func TestScaffoldCI_ReleasesOnOrUnreadable_CreatesFiles(t *testing.T) {
	cases := map[string]string{
		"tag on":       "[version.tag]\nenabled = true\n\n[version.versionFile]\nenabled = false\n",
		"changelog on": releasesOffTOML + "\n[version.changelog]\nenabled = true\n",
		"no version":   "[jira]\ndefaultProject = \"A\"\n",
		"unreadable":   "[version\n",
	}
	for name, toml := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeReleasesConfig(t, root, toml)
			out, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec)
			if err != nil {
				t.Fatalf("scaffoldCIWith: %v", err)
			}
			for _, f := range out.Files {
				if f.Action != "created" {
					t.Errorf("%s: expected 'created', got %q", f.Path, f.Action)
				}
			}
			for _, w := range out.Warnings {
				if w == releasesOffWarning {
					t.Errorf("unexpected releases off warning")
				}
			}
			readWarnings := 0
			for _, w := range out.Warnings {
				if strings.HasPrefix(w, "reading version config: ") {
					readWarnings++
				}
			}
			if want := map[bool]int{true: 1, false: 0}[name == "unreadable"]; readWarnings != want {
				t.Errorf("%d read warnings, want %d: %v", readWarnings, want, out.Warnings)
			}
			if strings.HasPrefix(out.Next, "Releases are off") {
				t.Errorf("unexpected releases off next text: %s", out.Next)
			}
		})
	}
}

// TestCIScriptDrift_ReleasesOff verifies that with both switches off a file
// that is not installed has no drift entry, and an installed file keeps its
// entry.
func TestCIScriptDrift_ReleasesOff(t *testing.T) {
	root := t.TempDir()
	writeReleasesConfig(t, root, releasesOffTOML)

	entries, err := ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no entry, got %v", entries)
	}

	outdatedRel := filepath.Join(".github", "workflows", "release-on-main.yml")
	writeFile(t, filepath.Join(root, outdatedRel), "# release-on-main-version: 1\n")
	legacyRel := filepath.Join(".github", "scripts", "check-changelog.js")
	writeFile(t, filepath.Join(root, legacyRel), "// legacy\n")

	entries, err = ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %v", entries)
	}
	for _, e := range entries {
		if e.Action != "outdated" {
			t.Errorf("%s: expected 'outdated', got %q", e.Script, e.Action)
		}
	}

	// With releases on, the same project has a missing entry again.
	writeReleasesConfig(t, root, "[version.tag]\nenabled = true\n")
	entries, err = ciScriptDrift(root)
	if err != nil {
		t.Fatalf("ciScriptDrift: %v", err)
	}
	if len(entries) != len(scaffoldManifest) {
		t.Errorf("releases on: expected %d entries, got %d", len(scaffoldManifest), len(entries))
	}
}

// TestCIScriptDrift_VersionUnreadable verifies that a [version] section that
// cannot be read is an error while a CI file is not installed: the tool cannot
// tell if the file is missing. With each file installed the section is not
// necessary. setup_prepare and validate report the same error.
func TestCIScriptDrift_VersionUnreadable(t *testing.T) {
	const bad = "[version\n"
	const wantMsg = "[version] of .sdlc-v2/config.toml is not valid TOML: "
	const wantSuggestion = "Fix .sdlc-v2/config.toml so that it parses, then re-run the same setup_prepare or validate call."
	root := t.TempDir()
	writeReleasesConfig(t, root, bad)

	check := func(err error) {
		t.Helper()
		var de *mcpserver.DataError
		if !errors.As(err, &de) || !strings.HasPrefix(de.Msg, wantMsg) || de.Suggestion != wantSuggestion {
			t.Errorf("err = %#v, want a DataError %q with suggestion %q", err, wantMsg, wantSuggestion)
		}
	}
	entries, err := ciScriptDrift(root)
	check(err)
	if entries != nil {
		t.Errorf("entries = %v, want nil", entries)
	}
	_, err = validateCIScriptDrift(root)
	check(err)

	if _, err := scaffoldCIWith(root, scaffoldOptions{}, noGhExec); err != nil {
		t.Fatalf("scaffoldCIWith: %v", err)
	}
	entries, err = ciScriptDrift(root)
	if err != nil || len(entries) != len(scaffoldManifest) {
		t.Errorf("installed files: %d entries, err %v; want %d and no error", len(entries), err, len(scaffoldManifest))
	}
}

// TestScaffoldCI_ReleasesOff_ProtectionAndPushAuth verifies that with releases
// off the answer still holds the branch protection result, and that next has
// the releases-off text and not the protection or secret steps.
func TestScaffoldCI_ReleasesOff_ProtectionAndPushAuth(t *testing.T) {
	for name, extra := range map[string]string{
		"default secret": "",
		"own secret":     "\n[version.pushAuth]\nsecretName = \"MY_TOKEN\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			run := func(toml string) ScaffoldCIOut {
				t.Helper()
				root := t.TempDir()
				writeReleasesConfig(t, root, toml)
				out, err := scaffoldCIWith(root, scaffoldOptions{}, protectedGhExec(t))
				if err != nil {
					t.Fatalf("scaffoldCIWith: %v", err)
				}
				return out
			}
			on := run("[version.tag]\nenabled = true\n" + extra)
			off := run(releasesOffTOML + extra)
			if !on.Protection.HasRulesets && !on.Protection.HasClassicProt {
				t.Fatalf("protection = %+v, want a protected branch: the case tests nothing", on.Protection)
			}
			if !reflect.DeepEqual(off.Protection, on.Protection) {
				t.Errorf("protection = %+v, want %+v", off.Protection, on.Protection)
			}
			if on.Next == releasesOffNext || off.Next != releasesOffNext {
				t.Errorf("next: releases on %q, releases off %q", on.Next, off.Next)
			}
		})
	}
}

// TestRegisteredScaffoldCI_ReleasesOff calls the registered scaffold_ci tool
// in a repo whose [version] section turns releases off, then on.
func TestRegisteredScaffoldCI_ReleasesOff(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	writeReleasesConfig(t, dir, releasesOffTOML)
	t.Chdir(dir)

	res, text := callRegisteredTool(t, RegisterScaffoldTools, "scaffold_ci", map[string]any{"force": true})
	if res.IsError {
		t.Fatalf("scaffold_ci returned a tool error:\n%s", text)
	}
	for _, want := range []string{releasesOffWarning, releasesOffNext, "skipped"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	if scaffoldFileExists(filepath.Join(dir, ".github")) {
		t.Error(".github was created")
	}

	writeReleasesConfig(t, dir, "[version.tag]\nenabled = true\n")
	res, text = callRegisteredTool(t, RegisterScaffoldTools, "scaffold_ci", map[string]any{})
	if res.IsError || strings.Contains(text, "Releases are off") || !scaffoldFileExists(filepath.Join(dir, ".github", "scripts", "release-on-main.cjs")) {
		t.Errorf("releases on: error %v, want the CI files in:\n%s", res.IsError, text)
	}
}

// TestSetupPrepareAndValidate_ReleasesOff_NoMissingCIFile verifies that
// setup_prepare and validate report no missing CI file with both switches off.
func TestSetupPrepareAndValidate_ReleasesOff_NoMissingCIFile(t *testing.T) {
	root := t.TempDir()
	writeReleasesConfig(t, root, releasesOffTOML)

	out, err := setupPrepare(root, SetupPrepareIn{})
	if err != nil {
		t.Fatalf("setupPrepare: %v", err)
	}
	if out.CIScriptDriftError != "" {
		t.Fatalf("ciScriptDriftError = %q", out.CIScriptDriftError)
	}
	if out.CIScriptDrift == nil || len(out.CIScriptDrift) != 0 {
		t.Errorf("ciScriptDrift = %v, want an empty list", out.CIScriptDrift)
	}

	findings, err := validateCIScriptDrift(root)
	if err != nil {
		t.Fatalf("validateCIScriptDrift: %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("findings = %v, want none", findings)
	}
}
