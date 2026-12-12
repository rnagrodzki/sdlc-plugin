package tools

import (
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestPayloads_MatchCheckedIn verifies every embedded payload (workflow
// .yml and CI script .cjs alike) is byte-identical to this repo's own
// checked-in copy under .github/. scaffold_ci's drift detection reads a
// version comment (e.g. "# check-changelog-version: N") or a version const
// (e.g. "const CHECK_CHANGELOG_SCRIPT_VERSION = N"), not a content hash — hardening a
// checked-in file (SHA-pinning an action, adding a permissions block,
// tightening a .cjs helper) without also bumping its payload's version
// number desyncs the two silently: already-scaffolded projects would see
// "skipped" instead of "outdated" and never get the fix. This test catches
// that class of drift directly, independent of the version mechanism.
func TestPayloads_MatchCheckedIn(t *testing.T) {
	payloads := Payloads()

	for _, entry := range scaffoldManifest {
		payload, ok := payloads[entry.PayloadKey]
		if !ok {
			t.Fatalf("expected payload %q not found in Payloads()", entry.PayloadKey)
		}

		checkedInPath := "../../" + entry.Dest
		checkedIn, err := os.ReadFile(checkedInPath)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", checkedInPath, err)
		}

		if string(checkedIn) != string(payload) {
			t.Errorf("%s: checked-in file differs from embedded payload %q — "+
				"sync internal/tools/payloads/%s with %s (and bump its version comment if the checked-in copy was hardened without updating the template)",
				checkedInPath, entry.PayloadKey, entry.PayloadKey, checkedInPath)
		}
	}
}

// TestPayloads_CJSReadsV2ConfigOnly verifies that each embedded .cjs payload
// reads .sdlc-v2/config.toml exclusively — no legacy .sdlc/config.json,
// .claude/sdlc.json, or stale .sdlc-v2/config.json (the pre-TOML-migration
// current-path, now itself a legacy layout) fallback. Legacy config layouts
// are migration-only territory (the "migrate" tool), never a read path for
// CI scripts.
func TestPayloads_CJSReadsV2ConfigOnly(t *testing.T) {
	payloads := Payloads()

	cjsFiles := []string{
		"check-changelog.cjs",
		"release-on-main.cjs",
		"promote-release.cjs",
		"verify-release-intent.cjs",
	}
	for _, name := range cjsFiles {
		data, ok := payloads[name]
		if !ok {
			t.Fatalf("expected payload %q not found in Payloads()", name)
		}
		content := string(data)

		if !strings.Contains(content, ".sdlc-v2/config.toml") {
			t.Errorf("%s: does not contain .sdlc-v2/config.toml", name)
		}
		if strings.Contains(content, ".sdlc-v2/config.json") {
			t.Errorf("%s: contains stale pre-migration reference .sdlc-v2/config.json", name)
		}
		if strings.Contains(content, ".sdlc/config.json") {
			t.Errorf("%s: contains stale legacy fallback reference .sdlc/config.json", name)
		}
		if strings.Contains(content, ".claude/sdlc.json") {
			t.Errorf("%s: contains stale legacy fallback reference .claude/sdlc.json", name)
		}
	}
}

// TestPayloads_SchemaChecksums verifies that the 5 ported schemas are
// byte-identical to their source by comparing SHA-256 digests.
func TestPayloads_SchemaChecksums(t *testing.T) {
	// Expected SHA-256 hex digests computed from the source schemas.
	expected := map[string]string{
		"sdlc-local.schema.json":       "06a5151552fbbbaed187418761ae0d73c9453e4d6a5d1a3dce8a583c117f5855",
		"execute-state.schema.json":    "77de34ca083231f0f621c1ba7bdedd5e5fc44e2cedc189a52914805c1b7ea9ca",
		"ship-state.schema.json":       "d8ea6e17b08495311be1c2af404327fca8e70a937a357be407809ff57d434160",
		"review-dimension.schema.json": "5b02617f32c1d1b21b16597e2799cfee795896ae4f1983812e19f65bbc1cec3b",
		"plugin.schema.json":           "c774282b3c8c54fc7418b767c5043353e11f65138b0be010cef8d57a6270fa67",
	}

	for name, wantHex := range expected {
		path := "../../plugins/sdlc/schemas/" + name
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", path, err)
		}
		gotHex := fmt.Sprintf("%x", sha256.Sum256(data))
		if gotHex != wantHex {
			t.Errorf("schema %s: checksum mismatch\n  got:  %s\n  want: %s", name, gotHex, wantHex)
		}
	}
}

// TestPayloads_ContainsExpectedFiles verifies the embedded payload set
// contains all expected files.
func TestPayloads_ContainsExpectedFiles(t *testing.T) {
	payloads := Payloads()

	expectedFiles := []string{
		"check-changelog.cjs",
		"check-changelog.yml",
		"release-on-main.cjs",
		"promote-release.cjs",
		"verify-release-intent.cjs",
		"release-on-main.yml",
		"promote-release.yml",
		"verify-release-intent.yml",
	}

	for _, name := range expectedFiles {
		if _, ok := payloads[name]; !ok {
			t.Errorf("expected payload %q not found in Payloads()", name)
		}
		if len(payloads[name]) == 0 {
			t.Errorf("payload %q is empty", name)
		}
	}

	if len(payloads) != len(expectedFiles) {
		t.Errorf("Payloads() returned %d entries, expected %d", len(payloads), len(expectedFiles))
	}
}

var (
	// childProcessUse finds each line that names the child_process module.
	childProcessUse = regexp.MustCompile(`(?m)^.*child_process.*$`)
	// shellOption finds the shell option of execFileSync as a key, a shorthand
	// or an assignment. The word "shell" in a comment does not match.
	shellOption = regexp.MustCompile(`[{,]\s*['"]?shell\b|\.shell\b|\[['"]shell`)
	// execCall finds each call of exec, execSync or execOrThrow, with the start
	// of its first argument.
	execCall = regexp.MustCompile(`\bexec(?:Sync|OrThrow)?\(\s*('[^'\n]*'\s*[,)]|[^\n]*)`)
	// fixedText is a first argument that is one plain string literal.
	fixedText = regexp.MustCompile(`^'[^'\n]*'\s*[,)]$`)
)

// cjsShellProblem returns why a payload script can pass untrusted text to a
// shell, or "" when it cannot. Two rules apply:
//   - The release scripts start no shell: execFileSync is the only
//     child_process function they import, and no call sets the shell option.
//   - check-changelog.cjs uses a shell through execSync, but each command is one
//     plain string literal. A template, a concatenation or a variable fails.
func cjsShellProblem(name, content string) string {
	allowedImport := "const { execFileSync } = require('node:child_process');"
	if name == "check-changelog.cjs" {
		allowedImport = "const { execSync } = require('node:child_process');"
	}
	switch name {
	case "release-on-main.cjs", "promote-release.cjs", "verify-release-intent.cjs", "check-changelog.cjs":
	default:
		return "not classified; add it to cjsShellProblem"
	}
	for _, line := range childProcessUse.FindAllString(content, -1) {
		if strings.TrimSpace(line) != allowedImport {
			return fmt.Sprintf("child_process import %q is not allowed; use %q", strings.TrimSpace(line), allowedImport)
		}
	}
	if m := shellOption.FindString(content); m != "" {
		return fmt.Sprintf("sets the shell option (%q); use execFileSync with an argument array", m)
	}
	if name != "check-changelog.cjs" {
		return ""
	}
	// Leave out the exec helper itself: its definition and its one execSync call.
	content = strings.Replace(content, "function exec(cmd, opts = {})", "", 1)
	content = strings.Replace(content, "execSync(cmd, { encoding: 'utf8', ...opts })", "", 1)
	for _, m := range execCall.FindAllStringSubmatch(content, -1) {
		if !fixedText.MatchString(m[1]) {
			return fmt.Sprintf("command %q is not fixed text; use execFileSync with an argument array", m[0])
		}
	}
	return ""
}

func TestPayloads_CJSNoShell(t *testing.T) {
	checked := 0
	for name, data := range Payloads() {
		if !strings.HasSuffix(name, ".cjs") {
			continue
		}
		checked++
		if !strings.Contains(string(data), "child_process") {
			t.Errorf("%s: has no child_process import, so the check proves nothing", name)
		}
		if p := cjsShellProblem(name, string(data)); p != "" {
			t.Errorf("%s: %s", name, p)
		}
	}
	if checked == 0 {
		t.Fatal("no .cjs payload was checked")
	}
}

func TestCJSShellProblem(t *testing.T) {
	const (
		release = "release-on-main.cjs"
		promote = "promote-release.cjs"
		verify  = "verify-release-intent.cjs"
		check   = "check-changelog.cjs"
	)
	tests := []struct{ name, script, content, want string }{
		{"release: argument list", release, "const { execFileSync } = require('node:child_process');\nexecFileSync('git', ['tag', t])", ""},
		{"promote: argument list", promote, "execFileSync('git', ['tag', t])", ""},
		{"verify: argument list", verify, "execFileSync('git', ['tag', t])", ""},
		{"word shell in a comment", release, "// a program and no shell, so a tag stays text", ""},
		{"execSync import", release, "const { execSync } = require('node:child_process');", "child_process import"},
		{"spawn import", promote, "const { execFileSync, spawn } = require('node:child_process');", "child_process import"},
		{"exec import", verify, "const { exec } = require('child_process');", "child_process import"},
		{"whole module import", release, "const cp = require('node:child_process');", "child_process import"},
		{"shell key", release, "execFileSync('git', [], { shell: true })", "shell option"},
		{"shell key with a space", promote, "execFileSync('git', [], { cwd, shell : true })", "shell option"},
		{"shell shorthand", verify, "execFileSync('git', [], { shell })", "shell option"},
		{"quoted shell key", release, "execFileSync('git', [], { 'shell': true })", "shell option"},
		{"shell assignment", promote, "opts.shell = true", "shell option"},
		{"check: helper", check, "function exec(cmd, opts = {}) {\n  return execSync(cmd, { encoding: 'utf8', ...opts }).trim();\n}", ""},
		{"check: fixed text", check, "exec('git tag --list', { cwd })", ""},
		{"check: template in exec", check, "exec(`git show ${tag}`)", "not fixed text"},
		{"check: template in execSync", check, "execSync(`git show ${tag}`)", "not fixed text"},
		{"check: template in execOrThrow", check, "execOrThrow(\n  `git show ${tag}`)", "not fixed text"},
		{"check: concatenation", check, "exec('git show ' + tag)", "not fixed text"},
		{"check: variable", check, "exec(command)", "not fixed text"},
		{"check: variable named cmd", check, "exec(cmd, { cwd })", "not fixed text"},
		{"new script", "other.cjs", "", "not classified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cjsShellProblem(tt.script, tt.content)
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("cjsShellProblem() = %q, want text %q", got, tt.want)
			}
		})
	}
}
