package config

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/setupmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

// writeJSON writes v as indented JSON to path, creating parent directories.
func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

// writeTOML writes v as TOML to path, creating parent directories.
// Uses fsx.AtomicWriteTOML which requires the parent directory to exist.
func writeTOML(t *testing.T, path string, v any) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	if err := fsx.AtomicWriteTOML(path, v); err != nil {
		t.Fatalf("AtomicWriteTOML %s: %v", path, err)
	}
}

func setupProjectConfig(t *testing.T, root string, cfg map[string]any) {
	t.Helper()
	writeTOML(t, filepath.Join(root, paths.DataDir, "config.toml"), cfg)
}

func setupLocalConfig(t *testing.T, root string, cfg map[string]any) {
	t.Helper()
	writeTOML(t, filepath.Join(root, paths.DataDir, "local.toml"), cfg)
}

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

// ---------------------------------------------------------------------------
// Section routing (AC-3)
// ---------------------------------------------------------------------------

func TestSectionRouting(t *testing.T) {
	tests := []struct {
		section string
		project bool // true = project config, false = local config
	}{
		{"version", true},
		{"jira", true},
		{"commit", true},
		{"pr", true},
		{"plan", true},
		{"execute", true},
		{"ship", false},
		{"review", false},
		{"receivedReview", false},
		{"workspace", false},
		{"automation", false},
	}

	for _, tt := range tests {
		t.Run(tt.section, func(t *testing.T) {
			resetTrace()
			Quiet = true
			defer func() { Quiet = false }()
			root := t.TempDir()
			sectionData := map[string]any{"testKey": "testValue"}

			if tt.project {
				setupProjectConfig(t, root, map[string]any{tt.section: sectionData})
			} else {
				// Project config must exist for Read to work (AC requires it).
				setupProjectConfig(t, root, map[string]any{})
				setupLocalConfig(t, root, map[string]any{tt.section: sectionData})
			}

			got, err := ReadSection(root, tt.section)
			if err != nil {
				t.Fatalf("ReadSection(%q) error: %v", tt.section, err)
			}
			if got["testKey"] != "testValue" {
				t.Errorf("ReadSection(%q)[testKey] = %v, want %q", tt.section, got["testKey"], "testValue")
			}
		})
	}
}

// TestSectionRouting_ProjectHitsConfigJSON verifies that project sections
// read from .sdlc/config.json, not from .sdlc/local.json, even when both
// files contain the same section name.
func TestSectionRouting_ProjectHitsConfigJSON(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{
		"version": map[string]any{"mode": "file"},
	})
	setupLocalConfig(t, root, map[string]any{
		"version": map[string]any{"mode": "tag"},
	})

	got, err := ReadSection(root, "version")
	if err != nil {
		t.Fatalf("ReadSection(version) error: %v", err)
	}
	if got["mode"] != "file" {
		t.Errorf("version.mode = %q, want %q (should come from config.json)", got["mode"], "file")
	}
}

// TestSectionRouting_LocalDoesNotHitConfigJSON verifies that non-project
// sections are read from local.json, not config.json.
func TestSectionRouting_LocalDoesNotHitConfigJSON(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{
		"ship": map[string]any{"draft": true},
	})
	setupLocalConfig(t, root, map[string]any{
		"ship": map[string]any{"draft": false},
	})

	got, err := ReadSection(root, "ship")
	if err != nil {
		t.Fatalf("ReadSection(ship) error: %v", err)
	}
	if got["draft"] != false {
		t.Errorf("ship.draft = %v, want false (should come from local.json)", got["draft"])
	}
}

// ---------------------------------------------------------------------------
// Legacy refusal (AC-1)
// ---------------------------------------------------------------------------

func TestLegacyRefusal_MarkerFiles(t *testing.T) {
	markers := []string{
		filepath.Join(".claude", "sdlc.json"),
		filepath.Join(".claude", "version.json"),
		filepath.Join(paths.LegacyDataDir, "jira-config.json"),
		filepath.Join(paths.LegacyDataDir, "ship-config.json"),
		filepath.Join(paths.LegacyDataDir, "review.json"),
		filepath.Join(".claude", "review.json"),
		filepath.Join(paths.DataDir, "config.json"),
	}

	for _, marker := range markers {
		t.Run(marker, func(t *testing.T) {
			resetTrace()
			Quiet = true
			defer func() { Quiet = false }()
			root := t.TempDir()
			writeJSON(t, filepath.Join(root, marker), map[string]any{"legacy": true})

			_, err := Read(root)
			if err == nil {
				t.Fatalf("Read: expected error for legacy layout with %s, got nil", marker)
			}
			if !strings.Contains(err.Error(), "/setup") {
				t.Errorf("error should name /setup, got: %v", err)
			}
		})
	}
}

func TestLegacyRefusal_SchemaVersionField(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"schemaVersion": 4,
		"version":       map[string]any{"mode": "file"},
	})

	_, err := Read(root)
	if err == nil {
		t.Fatal("Read: expected error for v4 config with schemaVersion, got nil")
	}
	if !strings.Contains(err.Error(), "/setup") {
		t.Errorf("error should name /setup, got: %v", err)
	}
}

func TestLegacyRefusal_ReadSectionAlsoRefuses(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, ".claude", "sdlc.json"), map[string]any{})

	_, err := ReadSection(root, "version")
	if err == nil {
		t.Fatal("ReadSection: expected error for legacy layout, got nil")
	}
	if !strings.Contains(err.Error(), "/setup") {
		t.Errorf("error should name /setup, got: %v", err)
	}
}

// TestLegacyRefusal_IgnoredWhenV5Exists verifies that legacy marker files
// are ignored when a valid v5 .sdlc/config.json exists.
func TestLegacyRefusal_IgnoredWhenV5Exists(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	// Both v5 config and legacy marker.
	setupProjectConfig(t, root, map[string]any{
		"version": map[string]any{
			"versionFile": map[string]any{"enabled": true, "path": "package.json"},
		},
	})
	writeJSON(t, filepath.Join(root, ".claude", "version.json"), map[string]any{"legacy": true})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: expected success when v5 config exists alongside legacy, got: %v", err)
	}
	if cfg.Version.VersionFile.Path != "package.json" {
		t.Errorf("version.versionFile.path = %q, want %q", cfg.Version.VersionFile.Path, "package.json")
	}
}

// ---------------------------------------------------------------------------
// Automation section (AC-2)
// ---------------------------------------------------------------------------

func TestAutomationDefaults(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if cfg.Automation == nil {
		t.Fatal("Automation should not be nil")
	}
	if cfg.Automation.Mode != "supervised" {
		t.Errorf("Mode = %q, want %q", cfg.Automation.Mode, "supervised")
	}
	if cfg.Automation.ReviewFixIterations != 3 {
		t.Errorf("ReviewFixIterations = %d, want 3", cfg.Automation.ReviewFixIterations)
	}
	if cfg.Automation.ReviewFixSeverityThreshold != "high" {
		t.Errorf("ReviewFixSeverityThreshold = %q, want %q", cfg.Automation.ReviewFixSeverityThreshold, "high")
	}
}

func TestAutomationParsesWithSteps(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"mode":                       "unattended",
			"reviewFixIterations":        float64(5),
			"reviewFixSeverityThreshold": "critical",
			"steps": map[string]any{
				"commit": "auto",
				"review": "confirm",
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Mode != "unattended" {
		t.Errorf("Mode = %q, want %q", a.Mode, "unattended")
	}
	if a.ReviewFixIterations != 5 {
		t.Errorf("ReviewFixIterations = %d, want 5", a.ReviewFixIterations)
	}
	if a.ReviewFixSeverityThreshold != "critical" {
		t.Errorf("ReviewFixSeverityThreshold = %q, want %q", a.ReviewFixSeverityThreshold, "critical")
	}
	if a.Steps["commit"] != "auto" {
		t.Errorf("Steps[commit] = %q, want %q", a.Steps["commit"], "auto")
	}
	if a.Steps["review"] != "confirm" {
		t.Errorf("Steps[review] = %q, want %q", a.Steps["review"], "confirm")
	}
}

func TestAutomation_PartialOverrideGetsDefaults(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	// Only set mode, leave iterations and threshold to defaults.
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"mode": "unattended",
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Mode != "unattended" {
		t.Errorf("Mode = %q, want %q", a.Mode, "unattended")
	}
	if a.ReviewFixIterations != 3 {
		t.Errorf("ReviewFixIterations = %d, want 3 (default)", a.ReviewFixIterations)
	}
	if a.ReviewFixSeverityThreshold != "high" {
		t.Errorf("ReviewFixSeverityThreshold = %q, want %q (default)", a.ReviewFixSeverityThreshold, "high")
	}
}

func TestAutomation_StepModeInheritance(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		steps    map[string]string
		step     string
		wantMode string
	}{
		{"supervised_default", "supervised", nil, "commit", "confirm"},
		{"unattended_default", "unattended", nil, "commit", "auto"},
		{"explicit_override_in_supervised", "supervised", map[string]string{"commit": "auto"}, "commit", "auto"},
		{"explicit_override_in_unattended", "unattended", map[string]string{"review": "confirm"}, "review", "confirm"},
		{"unlisted_step_in_supervised", "supervised", map[string]string{"commit": "auto"}, "version", "confirm"},
		{"unlisted_step_in_unattended", "unattended", map[string]string{"review": "confirm"}, "version", "auto"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &AutomationSection{
				Mode:  tt.mode,
				Steps: tt.steps,
			}
			got := a.StepMode(tt.step)
			if got != tt.wantMode {
				t.Errorf("StepMode(%q) = %q, want %q", tt.step, got, tt.wantMode)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Drift and report sub-sections (KD-3, KD-11)
// ---------------------------------------------------------------------------

func TestDriftReportDefaults(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Drift == nil {
		t.Fatal("Drift should not be nil")
	}
	if a.Drift.MaxErrorRate != 0.15 {
		t.Errorf("Drift.MaxErrorRate = %v, want 0.15", a.Drift.MaxErrorRate)
	}
	if a.Drift.MaxWarningRate != 0.40 {
		t.Errorf("Drift.MaxWarningRate = %v, want 0.40", a.Drift.MaxWarningRate)
	}
	if a.Drift.MinErrorFloor != 2 {
		t.Errorf("Drift.MinErrorFloor = %d, want 2", a.Drift.MinErrorFloor)
	}
	if a.Report == nil {
		t.Fatal("Report should not be nil")
	}
	if !a.Report.Enabled {
		t.Error("Report.Enabled = false, want true (default)")
	}
	if a.Report.Format != "md" {
		t.Errorf("Report.Format = %q, want %q", a.Report.Format, "md")
	}
}

// TestDriftReport_RoundTrip writes a local.json with explicit drift and
// report config and asserts every value survives Read unchanged (AC:
// "Round-trip test: write local.json with drift + report config, read via
// config.Load, assert values").
func TestDriftReport_RoundTrip(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"drift": map[string]any{
				"maxErrorRate":   0.25,
				"maxWarningRate": 0.5,
				"minErrorFloor":  float64(4),
			},
			"report": map[string]any{
				"enabled": false,
				"format":  "json",
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Drift.MaxErrorRate != 0.25 {
		t.Errorf("Drift.MaxErrorRate = %v, want 0.25", a.Drift.MaxErrorRate)
	}
	if a.Drift.MaxWarningRate != 0.5 {
		t.Errorf("Drift.MaxWarningRate = %v, want 0.5", a.Drift.MaxWarningRate)
	}
	if a.Drift.MinErrorFloor != 4 {
		t.Errorf("Drift.MinErrorFloor = %d, want 4", a.Drift.MinErrorFloor)
	}
	if a.Report.Enabled {
		t.Error("Report.Enabled = true, want false (explicit override)")
	}
	if a.Report.Format != "json" {
		t.Errorf("Report.Format = %q, want %q", a.Report.Format, "json")
	}
}

// TestReport_PartialOverrideKeepsEnabledDefault verifies that setting only
// report.format (without report.enabled) does not silently disable
// reporting — Enabled must still default true.
func TestReport_PartialOverrideKeepsEnabledDefault(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"report": map[string]any{
				"format": "json",
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if !a.Report.Enabled {
		t.Error("Report.Enabled = false, want true (default preserved under partial override)")
	}
	if a.Report.Format != "json" {
		t.Errorf("Report.Format = %q, want %q", a.Report.Format, "json")
	}
}

// TestReport_InvalidFormatClamped verifies an unrecognized format value is
// clamped to "md" rather than propagated or erroring.
func TestReport_InvalidFormatClamped(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"report": map[string]any{
				"format": "xml",
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if cfg.Automation.Report.Format != "md" {
		t.Errorf("Report.Format = %q, want %q (invalid value clamped)", cfg.Automation.Report.Format, "md")
	}
}

// TestDrift_PartialOverrideGetsDefaults verifies that setting only one
// drift field leaves the others at their documented defaults.
func TestDrift_PartialOverrideGetsDefaults(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"drift": map[string]any{
				"maxErrorRate": 0.3,
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Drift.MaxErrorRate != 0.3 {
		t.Errorf("Drift.MaxErrorRate = %v, want 0.3", a.Drift.MaxErrorRate)
	}
	if a.Drift.MaxWarningRate != 0.40 {
		t.Errorf("Drift.MaxWarningRate = %v, want 0.40 (default)", a.Drift.MaxWarningRate)
	}
	if a.Drift.MinErrorFloor != 2 {
		t.Errorf("Drift.MinErrorFloor = %d, want 2 (default)", a.Drift.MinErrorFloor)
	}
}

// TestPushDefaults verifies automation.push defaults to
// FeatureBranchAutoApprove: false under supervised mode (KD-1 baseline).
func TestPushDefaults(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	a := cfg.Automation
	if a.Push == nil {
		t.Fatal("Push should not be nil")
	}
	if a.Push.FeatureBranchAutoApprove {
		t.Error("Push.FeatureBranchAutoApprove = true, want false (default under supervised mode)")
	}
}

// TestPush_RoundTrip writes a local.json with an explicit push config and
// asserts the value survives Read unchanged.
func TestPush_RoundTrip(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"push": map[string]any{
				"featureBranchAutoApprove": true,
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !cfg.Automation.Push.FeatureBranchAutoApprove {
		t.Error("Push.FeatureBranchAutoApprove = false, want true (explicit override)")
	}
}

// TestPush_UnattendedModeForcesTrue verifies automation.mode: "unattended"
// forces FeatureBranchAutoApprove true when push config is absent entirely,
// per the literal contract in config.applyAutomationDefaults.
func TestPush_UnattendedModeForcesTrue(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"mode": "unattended",
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !cfg.Automation.Push.FeatureBranchAutoApprove {
		t.Error("Push.FeatureBranchAutoApprove = false, want true (unattended mode forces default true)")
	}
}

// TestPush_UnattendedModeForcesTrueOverExplicitFalse verifies the known,
// accepted zero-value-ambiguity limitation (mirrors the identical
// MaxWarningRate precedent from Task 6): a plain bool field cannot
// distinguish "explicitly false" from "absent" during JSON parsing, so
// "unattended" mode still forces FeatureBranchAutoApprove true even when
// config explicitly set it to false. This is given by the literal contract
// snippet, not a bug to fix.
func TestPush_UnattendedModeForcesTrueOverExplicitFalse(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"mode": "unattended",
			"push": map[string]any{
				"featureBranchAutoApprove": false,
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !cfg.Automation.Push.FeatureBranchAutoApprove {
		t.Error("Push.FeatureBranchAutoApprove = false, want true (unattended forces true despite explicit false — known limitation)")
	}
}

// TestPush_SupervisedModeExplicitFalseStaysFalse verifies the explicit-false
// case behaves normally under supervised mode (no forcing).
func TestPush_SupervisedModeExplicitFalseStaysFalse(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"automation": map[string]any{
			"push": map[string]any{
				"featureBranchAutoApprove": false,
			},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if cfg.Automation.Push.FeatureBranchAutoApprove {
		t.Error("Push.FeatureBranchAutoApprove = true, want false (explicit false under supervised mode)")
	}
}

// ---------------------------------------------------------------------------
// Version section (typed VersionSection)
// ---------------------------------------------------------------------------

func TestParseVersionSection_Full(t *testing.T) {
	raw := map[string]any{
		"preRelease":       "beta",
		"preReleasePolicy": "always-rc",
		"method":           "pr",
		"tag": map[string]any{
			"enabled": true,
			"prefix":  "v",
		},
		"versionFile": map[string]any{
			"enabled":  true,
			"path":     "package.json",
			"fileType": "package.json",
		},
		"changelog": map[string]any{
			"enabled": true,
			"file":    "HISTORY.md",
		},
		"pushAuth": map[string]any{
			"secretName": "RELEASE_TOKEN",
		},
	}

	v, err := parseVersionSection(raw)
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("parseVersionSection: expected non-nil result")
	}
	if v.PreRelease != "beta" {
		t.Errorf("PreRelease = %q, want %q", v.PreRelease, "beta")
	}
	if v.PreReleasePolicy != "always-rc" {
		t.Errorf("PreReleasePolicy = %q, want %q", v.PreReleasePolicy, "always-rc")
	}
	if v.Method != "pr" {
		t.Errorf("Method = %q, want %q", v.Method, "pr")
	}
	if !v.Tag.Enabled || v.Tag.Prefix != "v" {
		t.Errorf("Tag = %+v, want {Enabled:true Prefix:v}", v.Tag)
	}
	if !v.VersionFile.Enabled || v.VersionFile.Path != "package.json" || v.VersionFile.FileType != "package.json" {
		t.Errorf("VersionFile = %+v, want {Enabled:true Path:package.json FileType:package.json}", v.VersionFile)
	}
	if !v.Changelog.Enabled || v.Changelog.File != "HISTORY.md" {
		t.Errorf("Changelog = %+v, want {Enabled:true File:HISTORY.md} (explicit file preserved, not overridden by default)", v.Changelog)
	}
	if v.PushAuth.SecretName != "RELEASE_TOKEN" {
		t.Errorf("PushAuth.SecretName = %q, want %q", v.PushAuth.SecretName, "RELEASE_TOKEN")
	}
}

func TestParseVersionSection_PushWithSecret(t *testing.T) {
	v, err := parseVersionSection(map[string]any{
		"method":      "push-with-secret",
		"versionFile": map[string]any{"enabled": true, "path": "package.json"},
		"pushAuth": map[string]any{
			"secretName": "RELEASE_TOKEN",
		},
	})
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("parseVersionSection: expected non-nil result")
	}
	if v.Method != "push-with-secret" {
		t.Errorf("Method = %q, want %q", v.Method, "push-with-secret")
	}
	if v.PushAuth.SecretName != "RELEASE_TOKEN" {
		t.Errorf("PushAuth.SecretName = %q, want %q", v.PushAuth.SecretName, "RELEASE_TOKEN")
	}
}

func TestParseVersionSection_Defaults(t *testing.T) {
	v, err := parseVersionSection(map[string]any{
		"versionFile": map[string]any{"enabled": true, "path": "package.json"},
	})
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("parseVersionSection: expected non-nil result")
	}
	if v.Method != "push" {
		t.Errorf("Method = %q, want default %q", v.Method, "push")
	}
	if v.PreReleasePolicy != "continue-rc" {
		t.Errorf("PreReleasePolicy = %q, want default %q", v.PreReleasePolicy, "continue-rc")
	}
	if v.Changelog.File != "" {
		t.Errorf("Changelog.File = %q, want empty when changelog.enabled is false", v.Changelog.File)
	}

	v2, err := parseVersionSection(map[string]any{
		"versionFile": map[string]any{"enabled": true},
		"changelog":   map[string]any{"enabled": true},
	})
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v2.Changelog.File != "CHANGELOG.md" {
		t.Errorf("Changelog.File = %q, want default %q when changelog.enabled=true", v2.Changelog.File, "CHANGELOG.md")
	}

	v3, err := parseVersionSection(map[string]any{
		"tag":              map[string]any{"enabled": true},
		"preReleasePolicy": "never",
	})
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v3.PreReleasePolicy != "never" {
		t.Errorf("PreReleasePolicy = %q, want explicit value %q preserved", v3.PreReleasePolicy, "never")
	}
}

func TestParseVersionSection_Nil(t *testing.T) {
	v, err := parseVersionSection(nil)
	if err != nil {
		t.Fatalf("parseVersionSection(nil): unexpected error: %v", err)
	}
	if v != nil {
		t.Errorf("parseVersionSection(nil) = %v, want nil", v)
	}
}

// TestParseVersionSection_MissingSubObject verifies that an absent
// sub-object parses as a zero-value ({Enabled: false}), not an error or an
// ambiguous default — one of the two release paths must still be enabled
// for the section to parse successfully.
func TestParseVersionSection_MissingSubObject(t *testing.T) {
	v, err := parseVersionSection(map[string]any{
		"tag": map[string]any{"enabled": true, "prefix": "v"},
		// versionFile and changelog sub-objects absent entirely.
	})
	if err != nil {
		t.Fatalf("parseVersionSection: unexpected error: %v", err)
	}
	if v.VersionFile.Enabled {
		t.Errorf("VersionFile.Enabled = true, want false (zero value) when sub-object absent")
	}
	if v.VersionFile.Path != "" || v.VersionFile.FileType != "" {
		t.Errorf("VersionFile = %+v, want zero value", v.VersionFile)
	}
	if v.Changelog.Enabled {
		t.Errorf("Changelog.Enabled = true, want false (zero value) when sub-object absent")
	}
}

// TestParseVersionSection_RequiresTagOrVersionFile verifies the
// acceptance-criteria validation: at least one of tag.enabled or
// versionFile.enabled must be true.
func TestParseVersionSection_RequiresTagOrVersionFile(t *testing.T) {
	_, err := parseVersionSection(map[string]any{
		"changelog": map[string]any{"enabled": true},
	})
	if err == nil {
		t.Fatal("parseVersionSection: expected error when neither tag nor versionFile is enabled")
	}

	_, err = parseVersionSection(map[string]any{
		"tag": map[string]any{"enabled": false},
	})
	if err == nil {
		t.Fatal("parseVersionSection: expected error when tag.enabled is explicitly false and versionFile absent")
	}
}

// TestParseVersionSection_ReleaseCommit covers the releaseCommit key: it loads
// with both switches on, defaults to false when absent or non-bool, and is
// refused with any other pair of switches (releases off included).
func TestParseVersionSection_ReleaseCommit(t *testing.T) {
	build := func(tag, file bool, rc any) map[string]any {
		vf := map[string]any{"enabled": file, "path": "package.json", "fileType": "package.json"}
		if rc != nil {
			vf["releaseCommit"] = rc
		}
		return map[string]any{
			"tag":         map[string]any{"enabled": tag},
			"versionFile": vf,
		}
	}

	t.Run("true with both switches loads", func(t *testing.T) {
		v, err := parseVersionSection(build(true, true, true))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !v.VersionFile.ReleaseCommit {
			t.Error("ReleaseCommit = false, want true")
		}
	})

	t.Run("absent loads as false", func(t *testing.T) {
		v, err := parseVersionSection(build(true, true, nil))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if v.VersionFile.ReleaseCommit {
			t.Error("ReleaseCommit = true, want false")
		}
	})

	t.Run("non-bool loads as false", func(t *testing.T) {
		v, err := parseVersionSection(build(true, true, "true"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if v.VersionFile.ReleaseCommit {
			t.Error("ReleaseCommit = true for string value, want false")
		}
	})

	refused := []struct {
		name      string
		tag, file bool
	}{
		{"versionFile off", true, false},
		{"tag off", false, true},
		{"releases off", false, false},
	}
	for _, tc := range refused {
		t.Run("true refused with "+tc.name, func(t *testing.T) {
			_, err := parseVersionSection(build(tc.tag, tc.file, true))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), "version.versionFile.releaseCommit = true needs") {
				t.Errorf("error = %q, want releaseCommit message", err)
			}
		})
	}

	t.Run("false keeps any pair", func(t *testing.T) {
		if _, err := parseVersionSection(build(true, false, false)); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

// TestParseVersionSection_OldShapeRejection covers every documented
// old-shape marker: top-level "mode", string "versionFile", top-level
// "changelogMethod", boolean "changelog", and top-level "rcAutoContinue".
// Each must hard-error naming "/setup --only version" — there is no
// backward-compat reader for the pre-redesign flat shape.
func TestParseVersionSection_OldShapeRejection(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"mode present", map[string]any{"mode": "file"}},
		{"versionFile is string", map[string]any{"versionFile": "package.json"}},
		{"changelogMethod present", map[string]any{"changelogMethod": "push"}},
		{"changelog is bool true", map[string]any{"changelog": true}},
		{"changelog is bool false", map[string]any{"changelog": false}},
		{"rcAutoContinue present", map[string]any{"rcAutoContinue": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := parseVersionSection(tc.raw)
			if err == nil {
				t.Fatalf("parseVersionSection(%v): expected error, got nil (v=%v)", tc.raw, v)
			}
			if !strings.Contains(err.Error(), "/setup --only version") {
				t.Errorf("error should name /setup --only version, got: %v", err)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// ErrNotFound
// ---------------------------------------------------------------------------

func TestRead_NotFound(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	_, err := Read(root)
	if err == nil {
		t.Fatal("Read: expected error for missing config, got nil")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected errors.Is(err, ErrNotFound), got: %v", err)
	}
}

func TestReadSection_NotFound_MissingSection(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{})

	_, err := ReadSection(root, "version")
	if err == nil {
		t.Fatal("ReadSection: expected error for missing section, got nil")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected errors.Is(err, ErrNotFound), got: %v", err)
	}
}

func TestReadSection_NotFound_MissingLocalFile(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	_, err := ReadSection(root, "ship")
	if err == nil {
		t.Fatal("ReadSection: expected error for missing local.json, got nil")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected errors.Is(err, ErrNotFound), got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// GitBaseBranch
// ---------------------------------------------------------------------------

func TestGitBaseBranch(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()

	t.Run("configured value is returned trimmed", func(t *testing.T) {
		root := t.TempDir()
		setupProjectConfig(t, root, map[string]any{
			"git": map[string]any{"baseBranch": "  develop  "},
		})

		if got := GitBaseBranch(root); got != "develop" {
			t.Errorf("GitBaseBranch = %q, want %q", got, "develop")
		}
	})

	t.Run("absent section returns empty string", func(t *testing.T) {
		root := t.TempDir()
		setupProjectConfig(t, root, map[string]any{})

		if got := GitBaseBranch(root); got != "" {
			t.Errorf("GitBaseBranch = %q, want \"\"", got)
		}
	})

	t.Run("empty baseBranch returns empty string", func(t *testing.T) {
		root := t.TempDir()
		setupProjectConfig(t, root, map[string]any{
			"git": map[string]any{"baseBranch": ""},
		})

		if got := GitBaseBranch(root); got != "" {
			t.Errorf("GitBaseBranch = %q, want \"\"", got)
		}
	})

	t.Run("unreadable config returns empty string", func(t *testing.T) {
		root := t.TempDir()
		// No .sdlc-v2/config.toml at all: Read returns ErrNotFound.

		if got := GitBaseBranch(root); got != "" {
			t.Errorf("GitBaseBranch = %q, want \"\"", got)
		}
	})
}

// ---------------------------------------------------------------------------
// WriteSection
// ---------------------------------------------------------------------------

func TestWriteSection_ProjectCreatesConfigJSON(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	if err := WriteSection(root, "version", map[string]any{"mode": "file"}); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}

	got, err := ReadSection(root, "version")
	if err != nil {
		t.Fatalf("ReadSection: %v", err)
	}
	if got["mode"] != "file" {
		t.Errorf("version.mode = %q, want %q", got["mode"], "file")
	}
}

func TestWriteSection_LocalCreatesLocalJSON(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	if err := WriteSection(root, "ship", map[string]any{"draft": true}); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}

	got, err := ReadSection(root, "ship")
	if err != nil {
		t.Fatalf("ReadSection: %v", err)
	}
	if got["draft"] != true {
		t.Errorf("ship.draft = %v, want true", got["draft"])
	}
}

func TestWriteSection_MergesWithExisting(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	if err := WriteSection(root, "version", map[string]any{"mode": "file"}); err != nil {
		t.Fatalf("WriteSection(version): %v", err)
	}
	if err := WriteSection(root, "jira", map[string]any{"defaultProject": "TEST"}); err != nil {
		t.Fatalf("WriteSection(jira): %v", err)
	}

	v, err := ReadSection(root, "version")
	if err != nil {
		t.Fatalf("ReadSection(version): %v", err)
	}
	if v["mode"] != "file" {
		t.Errorf("version.mode = %q, want %q", v["mode"], "file")
	}

	j, err := ReadSection(root, "jira")
	if err != nil {
		t.Fatalf("ReadSection(jira): %v", err)
	}
	if j["defaultProject"] != "TEST" {
		t.Errorf("jira.defaultProject = %q, want %q", j["defaultProject"], "TEST")
	}
}

func TestWriteSection_RejectsUnknownProjectKeys(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	// Pre-seed config.json with an unknown key to trigger validation on write.
	setupProjectConfig(t, root, map[string]any{
		"unknown": map[string]any{"bad": true},
	})

	err := WriteSection(root, "version", map[string]any{"mode": "file"})
	if err == nil {
		t.Fatal("WriteSection: expected validation error for unknown key, got nil")
	}
	if !strings.Contains(err.Error(), "unknown") {
		t.Errorf("error should mention unknown key, got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Dotted section paths
// ---------------------------------------------------------------------------

// readRawTOML reads one of the two config files straight off disk, bypassing
// readProjectRaw (and therefore normalizeGuardrailTables), so assertions see
// the literal document WriteSection produced.
func readRawTOML(t *testing.T, root, file string) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := fsx.ReadTOML(filepath.Join(root, paths.DataDir, file), &raw); err != nil {
		t.Fatalf("ReadTOML %s: %v", file, err)
	}
	return raw
}

// digTable walks a chain of table keys and returns the table at the end.
// Returns nil when any segment is absent or is not a table.
func digTable(raw map[string]any, keys ...string) map[string]any {
	cur := raw
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// seedDottedFixture writes a project config with two nested tables under both
// "plan" and "pr", so every dotted-write row has a sibling to preserve.
func seedDottedFixture(t *testing.T, root string) {
	t.Helper()
	setupProjectConfig(t, root, map[string]any{
		"plan": map[string]any{
			"tasks":      map[string]any{"note": "tasks-original"},
			"guardrails": map[string]any{"g1": map[string]any{"severity": "error"}},
		},
		"pr": map[string]any{
			"titlePattern": "^feat",
			"labels":       map[string]any{"mapping": map[string]any{"feat": "enhancement"}},
		},
	})
}

// TestWriteSection_DottedPathsPreserveSiblings covers the data-loss chain this
// change exists to kill: a dotted name merges at the LEAF, so sibling tables
// under the same top-level key survive without the caller pre-reading them.
// A plain top-level name keeps its old wholesale-replace semantics.
func TestWriteSection_DottedPathsPreserveSiblings(t *testing.T) {
	tests := []struct {
		name    string
		section string
		value   map[string]any
		check   func(t *testing.T, raw map[string]any)
	}{
		{
			name:    "top-level name replaces the whole section",
			section: "plan",
			value:   map[string]any{"tasks": map[string]any{"note": "tasks-new"}},
			check: func(t *testing.T, raw map[string]any) {
				if tasks := digTable(raw, "plan", "tasks"); tasks == nil || tasks["note"] != "tasks-new" {
					t.Errorf("plan.tasks = %v, want note=tasks-new", raw["plan"])
				}
				if g := digTable(raw, "plan", "guardrails"); g != nil {
					t.Errorf("plan.guardrails = %v, want dropped by wholesale replace", g)
				}
				// A different top-level key is never touched.
				if pr := digTable(raw, "pr", "labels", "mapping"); pr == nil || pr["feat"] != "enhancement" {
					t.Errorf("pr.labels.mapping = %v, want preserved", raw["pr"])
				}
			},
		},
		{
			name:    "plan.guardrails preserves plan.tasks",
			section: "plan.guardrails",
			value:   map[string]any{"g2": map[string]any{"severity": "warning"}},
			check: func(t *testing.T, raw map[string]any) {
				if tasks := digTable(raw, "plan", "tasks"); tasks == nil || tasks["note"] != "tasks-original" {
					t.Errorf("plan.tasks = %v, want preserved", raw["plan"])
				}
				g := digTable(raw, "plan", "guardrails")
				if g == nil {
					t.Fatalf("plan.guardrails missing: %v", raw["plan"])
				}
				if _, stale := g["g1"]; stale {
					t.Errorf("plan.guardrails still has g1: leaf write must be wholesale")
				}
				if digTable(g, "g2") == nil {
					t.Errorf("plan.guardrails.g2 = %v, want written", g)
				}
			},
		},
		{
			name:    "plan.tasks preserves plan.guardrails",
			section: "plan.tasks",
			value:   map[string]any{"note": "tasks-new"},
			check: func(t *testing.T, raw map[string]any) {
				if g := digTable(raw, "plan", "guardrails", "g1"); g == nil || g["severity"] != "error" {
					t.Errorf("plan.guardrails.g1 = %v, want preserved", raw["plan"])
				}
				if tasks := digTable(raw, "plan", "tasks"); tasks == nil || tasks["note"] != "tasks-new" {
					t.Errorf("plan.tasks = %v, want note=tasks-new", raw["plan"])
				}
			},
		},
		{
			name:    "pr.labels preserves pr.titlePattern",
			section: "pr.labels",
			value:   map[string]any{"mapping": map[string]any{"fix": "bug"}},
			check: func(t *testing.T, raw map[string]any) {
				pr, ok := raw["pr"].(map[string]any)
				if !ok {
					t.Fatalf("pr = %T, want table", raw["pr"])
				}
				if pr["titlePattern"] != "^feat" {
					t.Errorf("pr.titlePattern = %v, want preserved", pr["titlePattern"])
				}
				mapping := digTable(raw, "pr", "labels", "mapping")
				if mapping == nil || mapping["fix"] != "bug" {
					t.Errorf("pr.labels.mapping = %v, want fix=bug", pr["labels"])
				}
				if _, stale := mapping["feat"]; stale {
					t.Errorf("pr.labels.mapping still has feat: leaf write must be wholesale")
				}
				// Sections other than "pr" are untouched.
				if tasks := digTable(raw, "plan", "tasks"); tasks == nil || tasks["note"] != "tasks-original" {
					t.Errorf("plan.tasks = %v, want preserved", raw["plan"])
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resetTrace()
			Quiet = true
			defer func() { Quiet = false }()
			root := t.TempDir()
			seedDottedFixture(t, root)

			if err := WriteSection(root, tc.section, tc.value); err != nil {
				t.Fatalf("WriteSection(%q): %v", tc.section, err)
			}
			tc.check(t, readRawTOML(t, root, "config.toml"))
		})
	}
}

// TestWriteSection_DottedLeafClearIsWholesale pins the "writing {} at a leaf
// clears that leaf and nothing else" rule.
func TestWriteSection_DottedLeafClearIsWholesale(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	seedDottedFixture(t, root)

	if err := WriteSection(root, "plan.tasks", map[string]any{}); err != nil {
		t.Fatalf("WriteSection(plan.tasks): %v", err)
	}

	raw := readRawTOML(t, root, "config.toml")
	tasks := digTable(raw, "plan", "tasks")
	if tasks == nil {
		t.Fatalf("plan.tasks missing entirely; want an empty table: %v", raw["plan"])
	}
	if len(tasks) != 0 {
		t.Errorf("plan.tasks = %v, want empty", tasks)
	}
	if g := digTable(raw, "plan", "guardrails", "g1"); g == nil || g["severity"] != "error" {
		t.Errorf("plan.guardrails.g1 = %v, want preserved by a leaf clear", raw["plan"])
	}
}

// TestWriteSection_DottedRoutingUsesFirstSegment is the regression guard for
// the routing bug this change could easily have introduced: looking up the
// FULL dotted name in ProjectSections would miss, sending "pr.labels" to
// local.toml.
func TestWriteSection_DottedRoutingUsesFirstSegment(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	if err := WriteSection(root, "pr.labels", map[string]any{"mapping": map[string]any{"fix": "bug"}}); err != nil {
		t.Fatalf("WriteSection(pr.labels): %v", err)
	}
	if mapping := digTable(readRawTOML(t, root, "config.toml"), "pr", "labels", "mapping"); mapping == nil || mapping["fix"] != "bug" {
		t.Errorf("pr.labels.mapping missing from config.toml, want the project file")
	}
	if _, err := os.Stat(filepath.Join(root, paths.DataDir, "local.toml")); err == nil {
		t.Errorf("local.toml was created; a dotted project section must never route local")
	}

	// The mirror case: a dotted NON-project section still routes local.
	if err := WriteSection(root, "review.thresholds", map[string]any{"blocking": "high"}); err != nil {
		t.Fatalf("WriteSection(review.thresholds): %v", err)
	}
	if th := digTable(readRawTOML(t, root, "local.toml"), "review", "thresholds"); th == nil || th["blocking"] != "high" {
		t.Errorf("review.thresholds missing from local.toml, want the local file")
	}
	if _, present := readRawTOML(t, root, "config.toml")["review"]; present {
		t.Errorf("review leaked into config.toml")
	}
}

// TestWriteSection_DottedValidatesMergedDocument verifies validateProjectKeys
// still runs against the whole merged document, not just the written leaf.
func TestWriteSection_DottedValidatesMergedDocument(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"plan":    map[string]any{"tasks": map[string]any{"note": "keep"}},
		"unknown": map[string]any{"bad": true},
	})

	err := WriteSection(root, "plan.tasks", map[string]any{"note": "new"})
	if err == nil {
		t.Fatal("WriteSection(plan.tasks): expected validation error for pre-existing unknown key, got nil")
	}
	if !strings.Contains(err.Error(), "unknown") {
		t.Errorf("error should name the unknown top-level key, got: %v", err)
	}
}

// TestWriteSection_RejectsMalformedDottedName guards against an empty segment
// silently creating a table keyed by the empty string.
func TestWriteSection_RejectsMalformedDottedName(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	for _, name := range []string{"", "plan.", ".guardrails", "plan..tasks"} {
		if err := WriteSection(root, name, map[string]any{"a": "b"}); err == nil {
			t.Errorf("WriteSection(%q): expected an error, got nil", name)
		}
		if _, err := ReadSection(root, name); err == nil {
			t.Errorf("ReadSection(%q): expected an error, got nil", name)
		}
	}
}

// TestReadSection_DottedPath mirrors the dotted write: a dotted name returns
// the table at the leaf, from whichever file the FIRST segment routes to.
func TestReadSection_DottedPath(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	seedDottedFixture(t, root)
	setupLocalConfig(t, root, map[string]any{
		"review": map[string]any{"thresholds": map[string]any{"blocking": "high"}},
	})

	tasks, err := ReadSection(root, "plan.tasks")
	if err != nil {
		t.Fatalf("ReadSection(plan.tasks): %v", err)
	}
	if tasks["note"] != "tasks-original" {
		t.Errorf("plan.tasks.note = %v, want tasks-original", tasks["note"])
	}

	labels, err := ReadSection(root, "pr.labels")
	if err != nil {
		t.Fatalf("ReadSection(pr.labels): %v", err)
	}
	if mapping := digTable(labels, "mapping"); mapping == nil || mapping["feat"] != "enhancement" {
		t.Errorf("pr.labels.mapping = %v, want feat=enhancement", labels["mapping"])
	}

	th, err := ReadSection(root, "review.thresholds")
	if err != nil {
		t.Fatalf("ReadSection(review.thresholds): %v", err)
	}
	if th["blocking"] != "high" {
		t.Errorf("review.thresholds.blocking = %v, want high", th["blocking"])
	}

	// A missing leaf, and a leaf that exists but is not a table, are both
	// ErrNotFound rather than a panic or a zero-value map.
	for _, name := range []string{"plan.missing", "pr.titlePattern", "missing.leaf"} {
		if _, err := ReadSection(root, name); !errors.Is(err, ErrNotFound) {
			t.Errorf("ReadSection(%q) error = %v, want ErrNotFound", name, err)
		}
	}
}

// TestReadSection_DottedGuardrailsAreNormalizedToAList documents a deliberate
// exception. readProjectRaw runs normalizeGuardrailTables, which rewrites
// plan.guardrails / execute.guardrails into a []any list before the dotted
// walk sees them, so those two leaves are not tables on the read path and a
// dotted read of exactly those names returns ErrNotFound. Callers read the
// parent section and index ["guardrails"] — the shape every existing consumer
// (internal/tools/guardrails.go, plan.go, validators.go) already expects.
// WriteSection is unaffected: it merges through fsx.ReadTOML directly.
func TestReadSection_DottedGuardrailsAreNormalizedToAList(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	seedDottedFixture(t, root)

	if _, err := ReadSection(root, "plan.guardrails"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ReadSection(plan.guardrails) error = %v, want ErrNotFound (normalizeGuardrailTables)", err)
	}

	plan, err := ReadSection(root, "plan")
	if err != nil {
		t.Fatalf("ReadSection(plan): %v", err)
	}
	guardrails, ok := plan["guardrails"].([]any)
	if !ok {
		t.Fatalf("plan[guardrails] type = %T, want []any", plan["guardrails"])
	}
	if len(guardrails) != 1 {
		t.Errorf("plan.guardrails len = %d, want 1", len(guardrails))
	}
}

// ---------------------------------------------------------------------------
// Schema sync
// ---------------------------------------------------------------------------

// TestSchemaSync verifies that AllowedProjectKeys matches the top-level
// properties declared in plugins/sdlc/schemas/sdlc-config.schema.json. This
// is the mechanical sync check the task fact sheet requires.
//
// jsonOnlySchemaKeys lists keys present in the JSON schema but not in
// AllowedProjectKeys because they have no TOML equivalent (e.g. $schema).
// Task 9 will remove $schema from the schema file; until then, this
// exclusion keeps the sync check passing.
func TestSchemaSync(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json")
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("could not read schema file: %v", err)
	}

	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("could not parse schema: %v", err)
	}

	// Keys in the JSON schema that have no TOML config equivalent.
	jsonOnlySchemaKeys := map[string]bool{
		"$schema": true,
	}

	for key := range schema.Properties {
		if jsonOnlySchemaKeys[key] {
			continue
		}
		if !AllowedProjectKeys[key] {
			t.Errorf("schema property %q missing from AllowedProjectKeys", key)
		}
	}
	for key := range AllowedProjectKeys {
		if _, ok := schema.Properties[key]; !ok {
			t.Errorf("AllowedProjectKey %q missing from schema properties", key)
		}
	}
}

// TestHardenSectionRegistered pins the harden section in both project maps.
// harden is a project section: it routes to config.toml, not local.toml.
func TestHardenSectionRegistered(t *testing.T) {
	if !ProjectSections["harden"] {
		t.Error(`ProjectSections is missing "harden"`)
	}
	if !AllowedProjectKeys["harden"] {
		t.Error(`AllowedProjectKeys is missing "harden"`)
	}
	if LocalSections["harden"] {
		t.Error(`LocalSections must not contain "harden"`)
	}
}

// TestInstructionsSectionRegistered pins the instructions section in both
// key sets and keeps it out of ProjectSections: ReadInstructions reads it
// from the team file and from both local files.
func TestInstructionsSectionRegistered(t *testing.T) {
	if !AllowedProjectKeys["instructions"] {
		t.Error(`AllowedProjectKeys is missing "instructions"`)
	}
	if !LocalSections["instructions"] {
		t.Error(`LocalSections is missing "instructions"`)
	}
	if ProjectSections["instructions"] {
		t.Error(`ProjectSections must not contain "instructions"`)
	}
}

// TestRead_AcceptsInstructions verifies a team config with an
// [instructions] section loads without an unknown-key error.
func TestRead_AcceptsInstructions(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"instructions": map[string]any{
			"pr": []any{map[string]any{"text": "Move the ticket."}},
		},
	})

	if _, err := Read(root); err != nil {
		t.Fatalf("Read with [instructions]: %v", err)
	}
}

// TestRead_AcceptsHardenInstructions verifies a config with a
// [harden.instructions] table loads without an unknown-key error.
func TestRead_AcceptsHardenInstructions(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"harden": map[string]any{
			"instructions": map[string]any{
				"plan-guardrails":      []any{"Prefer error severity for CI rules."},
				"execute-guardrails":   []any{},
				"review-dimensions":    []any{},
				"copilot-instructions": []any{},
			},
		},
	})

	if _, err := Read(root); err != nil {
		t.Fatalf("Read with [harden.instructions]: %v", err)
	}
}

// TestSchema_HardenInstructions validates the harden property of the config
// schema: four independent string lists, at most 10 items, each item 1-1024
// characters, and no other surface key.
func TestSchema_HardenInstructions(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json"))
	if err != nil {
		t.Fatalf("abs schema path: %v", err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	instructions := func(surface string, items []any) map[string]any {
		return map[string]any{
			"harden": map[string]any{
				"instructions": map[string]any{surface: items},
			},
		}
	}
	repeat := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "rule"
		}
		return out
	}

	cases := []struct {
		name    string
		doc     map[string]any
		wantErr bool
	}{
		{"empty section", map[string]any{"harden": map[string]any{}}, false},
		{"empty instructions", map[string]any{"harden": map[string]any{"instructions": map[string]any{}}}, false},
		{"plan-guardrails empty list", instructions("plan-guardrails", []any{}), false},
		{"execute-guardrails one item", instructions("execute-guardrails", []any{"Re-run tests after every wave."}), false},
		{"review-dimensions ten items", instructions("review-dimensions", repeat(10)), false},
		{"copilot-instructions 1024 characters", instructions("copilot-instructions", []any{strings.Repeat("a", 1024)}), false},
		{"unknown surface key", instructions("unknown-surface", []any{"x"}), true},
		{"eleven items", instructions("plan-guardrails", repeat(11)), true},
		{"item of 1025 characters", instructions("plan-guardrails", []any{strings.Repeat("a", 1025)}), true},
		{"empty string item", instructions("plan-guardrails", []any{""}), true},
		{"non-string item", instructions("plan-guardrails", []any{1}), true},
		{"unknown harden key", map[string]any{"harden": map[string]any{"other": true}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sch.Validate(tc.doc)
			if tc.wantErr && err == nil {
				t.Error("schema accepted a document it must reject")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("schema rejected a valid document: %v", err)
			}
		})
	}
}

// TestSchema_PRReleaseIntent validates the pr.releaseIntent property of the
// config schema: absent, "ask" or "off" pass; any other value fails.
func TestSchema_PRReleaseIntent(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json"))
	if err != nil {
		t.Fatalf("abs schema path: %v", err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	cases := []struct {
		name    string
		doc     map[string]any
		wantErr bool
	}{
		{"empty pr section", map[string]any{"pr": map[string]any{}}, false},
		{"ask", map[string]any{"pr": map[string]any{"releaseIntent": "ask"}}, false},
		{"off", map[string]any{"pr": map[string]any{"releaseIntent": "off"}}, false},
		{"unknown string", map[string]any{"pr": map[string]any{"releaseIntent": "maybe"}}, true},
		{"bool", map[string]any{"pr": map[string]any{"releaseIntent": true}}, true},
		{"empty string", map[string]any{"pr": map[string]any{"releaseIntent": ""}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sch.Validate(tc.doc)
			if tc.wantErr && err == nil {
				t.Error("schema accepted a document it must reject")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("schema rejected a valid document: %v", err)
			}
		})
	}
}

// TestSchema_ReleaseCommitPair validates the pair rule of
// version.versionFile.releaseCommit in the config schema. Each row also goes
// through the config loader, so the schema and the loader cannot disagree.
func TestSchema_ReleaseCommitPair(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json"))
	if err != nil {
		t.Fatalf("abs schema path: %v", err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	on, off := map[string]any{"enabled": true}, map[string]any{"enabled": false}
	file := func(enabled, releaseCommit any) map[string]any {
		return map[string]any{"enabled": enabled, "path": "package.json", "fileType": "package.json", "releaseCommit": releaseCommit}
	}
	cases := []struct {
		name    string
		version map[string]any
		wantErr bool
	}{
		{"on with both switches on", map[string]any{"tag": on, "versionFile": file(true, true)}, false},
		{"on with the tag switch off", map[string]any{"tag": off, "versionFile": file(true, true)}, true},
		{"on with the file switch off", map[string]any{"tag": on, "versionFile": file(false, true)}, true},
		{"on with both switches off", map[string]any{"tag": off, "versionFile": file(false, true)}, true},
		{"on with no tag table", map[string]any{"versionFile": file(true, true)}, true},
		{"on with no enabled key", map[string]any{"tag": on, "versionFile": map[string]any{"releaseCommit": true}}, true},
		{"off with the tag switch off", map[string]any{"tag": off, "versionFile": file(true, false)}, false},
		{"off with both switches off", map[string]any{"tag": off, "versionFile": file(false, false)}, false},
		{"no releaseCommit key", map[string]any{"tag": on, "versionFile": off}, false},
		{"no versionFile table", map[string]any{"tag": on}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := sch.Validate(map[string]any{"version": tc.version}); (err != nil) != tc.wantErr {
				t.Errorf("schema error = %v, want an error: %v", err, tc.wantErr)
			}
			if _, err := parseVersionSection(tc.version); (err != nil) != tc.wantErr {
				t.Errorf("loader error = %v, want an error: %v", err, tc.wantErr)
			}
		})
	}
}

// TestSchema_ResearchMaxParallelWorkers validates the research.maxParallelWorkers
// property of the local schema: absent, 1, 4 and 8 pass; 0, 9, a fraction, a
// string and an unknown key fail.
func TestSchema_ResearchMaxParallelWorkers(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-local.schema.json"))
	if err != nil {
		t.Fatalf("abs schema path: %v", err)
	}
	sch, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	research := func(v map[string]any) map[string]any {
		return map[string]any{"research": v}
	}
	cases := []struct {
		name    string
		doc     map[string]any
		wantErr bool
	}{
		{"absent key", research(map[string]any{}), false},
		{"1", research(map[string]any{"maxParallelWorkers": 1}), false},
		{"4", research(map[string]any{"maxParallelWorkers": 4}), false},
		{"8", research(map[string]any{"maxParallelWorkers": 8}), false},
		{"0", research(map[string]any{"maxParallelWorkers": 0}), true},
		{"9", research(map[string]any{"maxParallelWorkers": 9}), true},
		{"fraction", research(map[string]any{"maxParallelWorkers": 2.5}), true},
		{"string", research(map[string]any{"maxParallelWorkers": "4"}), true},
		{"unknown key", research(map[string]any{"other": 1}), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sch.Validate(tc.doc)
			if tc.wantErr && err == nil {
				t.Error("schema accepted a document it must reject")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("schema rejected a valid document: %v", err)
			}
		})
	}
}

// TestLocalSchemaSync verifies that LocalSections matches the top-level
// properties declared in plugins/sdlc/schemas/sdlc-local.schema.json, apart
// from the integer "version" schema-version property, which is not a
// section.
func TestLocalSchemaSync(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-local.schema.json")
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("could not read schema file: %v", err)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("could not parse schema: %v", err)
	}

	notSections := map[string]bool{"$schema": true, "version": true}
	for key := range schema.Properties {
		if notSections[key] {
			continue
		}
		if !LocalSections[key] {
			t.Errorf("local schema property %q missing from LocalSections", key)
		}
	}
	for key := range LocalSections {
		if _, ok := schema.Properties[key]; !ok {
			t.Errorf("LocalSections key %q missing from local schema properties", key)
		}
		if ProjectSections[key] {
			t.Errorf("LocalSections key %q is also a project section", key)
		}
	}
}

// ---------------------------------------------------------------------------
// Named-table guardrail conversion
// ---------------------------------------------------------------------------

// TestNamedTableGuardrails verifies that TOML named tables under
// plan.guardrails and execute.guardrails are converted to []any slices
// with the table key injected as the "id" field.
func TestNamedTableGuardrails(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	// Write raw TOML with named guardrail tables.
	tomlContent := `
[plan]
style = "verbose"

[plan.guardrails.no-console]
description = "No console.log"
severity = "error"

[plan.guardrails.max-lines]
description = "Max 500 lines"
severity = "warning"

[execute]
parallel = true

[execute.guardrails.lint-check]
description = "Run linter"
severity = "error"
`
	sdlcDir := filepath.Join(root, paths.DataDir)
	if err := os.MkdirAll(sdlcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sdlcDir, "config.toml"), []byte(tomlContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Read plan section and verify guardrails converted.
	planData, err := ReadSection(root, "plan")
	if err != nil {
		t.Fatalf("ReadSection(plan): %v", err)
	}
	if planData["style"] != "verbose" {
		t.Errorf("plan.style = %v, want %q", planData["style"], "verbose")
	}
	guardrails, ok := planData["guardrails"].([]any)
	if !ok {
		t.Fatalf("plan.guardrails type = %T, want []any", planData["guardrails"])
	}
	if len(guardrails) != 2 {
		t.Fatalf("plan.guardrails len = %d, want 2", len(guardrails))
	}
	// Sorted by key: max-lines before no-console.
	g0 := guardrails[0].(map[string]any)
	g1 := guardrails[1].(map[string]any)
	if g0["id"] != "max-lines" {
		t.Errorf("guardrails[0].id = %v, want %q", g0["id"], "max-lines")
	}
	if g0["severity"] != "warning" {
		t.Errorf("guardrails[0].severity = %v, want %q", g0["severity"], "warning")
	}
	if g1["id"] != "no-console" {
		t.Errorf("guardrails[1].id = %v, want %q", g1["id"], "no-console")
	}

	// Read execute section and verify guardrails converted.
	execData, err := ReadSection(root, "execute")
	if err != nil {
		t.Fatalf("ReadSection(execute): %v", err)
	}
	execGuardrails, ok := execData["guardrails"].([]any)
	if !ok {
		t.Fatalf("execute.guardrails type = %T, want []any", execData["guardrails"])
	}
	if len(execGuardrails) != 1 {
		t.Fatalf("execute.guardrails len = %d, want 1", len(execGuardrails))
	}
	eg0 := execGuardrails[0].(map[string]any)
	if eg0["id"] != "lint-check" {
		t.Errorf("execute.guardrails[0].id = %v, want %q", eg0["id"], "lint-check")
	}
}

// TestNoGuardrailsKeyUntouched verifies that a section without a
// guardrails key is not modified by normalizeGuardrailTables.
func TestNoGuardrailsKeyUntouched(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{
		"plan": map[string]any{
			"style": "concise",
		},
	})

	planData, err := ReadSection(root, "plan")
	if err != nil {
		t.Fatalf("ReadSection(plan): %v", err)
	}
	if planData["style"] != "concise" {
		t.Errorf("plan.style = %v, want %q", planData["style"], "concise")
	}
	if _, exists := planData["guardrails"]; exists {
		t.Error("plan.guardrails should not exist when not in config")
	}
}

// ---------------------------------------------------------------------------
// Unknown top-level keys validation
// ---------------------------------------------------------------------------

func TestRead_RejectsUnknownProjectKeys(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"version":       map[string]any{"mode": "file"},
		"schemaVersion": 5, // This is a pre-v5 marker AND an unknown key
	})

	_, err := Read(root)
	if err == nil {
		t.Fatal("Read: expected error for config with schemaVersion, got nil")
	}
	// Should fail on the schemaVersion v4 marker check before even reaching
	// key validation.
	if !strings.Contains(err.Error(), "/setup") {
		t.Errorf("error should name /setup, got: %v", err)
	}
}

func TestRead_RejectsUnknownKeysWithoutSchemaVersion(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"version":  map[string]any{"mode": "file"},
		"badField": "should not be here",
	})

	_, err := Read(root)
	if err == nil {
		t.Fatal("Read: expected error for unknown key, got nil")
	}
	if !strings.Contains(err.Error(), "badField") {
		t.Errorf("error should mention badField, got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Worktree anchoring (AC-4)
// ---------------------------------------------------------------------------

func TestReadAnchorsAtMainWorktreeRoot(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()

	mainDir := t.TempDir()
	runGit(t, mainDir, "init", "-q")
	runGit(t, mainDir, "-c", "user.email=test@example.com", "-c", "user.name=test",
		"commit", "--allow-empty", "-q", "-m", "init")

	setupProjectConfig(t, mainDir, map[string]any{
		"version": map[string]any{
			"versionFile": map[string]any{"enabled": true, "path": "package.json"},
		},
	})

	linkedDir := filepath.Join(t.TempDir(), "linked")
	runGit(t, mainDir, "worktree", "add", "-q", linkedDir, "-b", "test-branch")

	// Linked worktree should not have .sdlc/config.toml.
	if _, err := os.Stat(filepath.Join(linkedDir, paths.DataDir, "config.toml")); err == nil {
		t.Fatal(".sdlc/config.toml should not exist in linked worktree")
	}

	// Change cwd to the linked worktree and resolve main root.
	t.Chdir(linkedDir)

	root, err := worktree.MainRoot()
	if err != nil {
		t.Fatalf("MainRoot from linked worktree: %v", err)
	}

	// Read anchored at main worktree should find the config.
	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read(MainRoot): %v", err)
	}
	if cfg.Version == nil || !cfg.Version.VersionFile.Enabled {
		t.Errorf("expected version.versionFile.enabled=true from main worktree, got %v", cfg.Version)
	}

	// Read from linked worktree path should NOT find config.
	resetTrace()
	_, err = Read(linkedDir)
	if err == nil {
		t.Fatal("Read(linkedDir): expected error, config should not be in linked worktree")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Read(linkedDir): expected ErrNotFound, got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Read with full local config
// ---------------------------------------------------------------------------

func TestRead_MergesProjectAndLocal(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{
		"version": map[string]any{
			"tag": map[string]any{"enabled": true, "prefix": "v"},
		},
		"jira": map[string]any{"defaultProject": "PROJ"},
	})
	setupLocalConfig(t, root, map[string]any{
		"ship":   map[string]any{"draft": true},
		"review": map[string]any{"scope": "all"},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	// Project sections.
	if cfg.Version == nil || !cfg.Version.Tag.Enabled || cfg.Version.Tag.Prefix != "v" {
		t.Errorf("Version = %v, want tag={enabled:true prefix:v}", cfg.Version)
	}
	if cfg.Jira == nil || cfg.Jira["defaultProject"] != "PROJ" {
		t.Errorf("Jira = %v, want defaultProject=PROJ", cfg.Jira)
	}

	// Local sections.
	if cfg.Ship == nil || cfg.Ship["draft"] != true {
		t.Errorf("Ship = %v, want draft=true", cfg.Ship)
	}
	if cfg.Review == nil || cfg.Review["scope"] != "all" {
		t.Errorf("Review = %v, want scope=all", cfg.Review)
	}

	// Automation defaults applied.
	if cfg.Automation == nil {
		t.Fatal("Automation should not be nil")
	}
	if cfg.Automation.Mode != "supervised" {
		t.Errorf("Automation.Mode = %q, want supervised", cfg.Automation.Mode)
	}
}

// ---------------------------------------------------------------------------
// User-level local config (Task 10)
// ---------------------------------------------------------------------------

func TestUserConfigPath_EnvOverride(t *testing.T) {
	t.Setenv(UserConfigPathEnv, "/custom/user-config.toml")

	path, ok := UserConfigPath()
	if !ok {
		t.Fatal("UserConfigPath: ok = false, want true")
	}
	if path != "/custom/user-config.toml" {
		t.Errorf("UserConfigPath = %q, want /custom/user-config.toml", path)
	}
}

func TestUserConfigPath_DefaultsToHomeDotSdlc(t *testing.T) {
	t.Setenv(UserConfigPathEnv, "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	path, ok := UserConfigPath()
	if !ok {
		t.Fatal("UserConfigPath: ok = false, want true")
	}
	want := filepath.Join(home, ".sdlc", "local.toml")
	if path != want {
		t.Errorf("UserConfigPath = %q, want %q", path, want)
	}
}

func TestUserConfigPath_NoHomeDir(t *testing.T) {
	t.Setenv(UserConfigPathEnv, "")
	t.Setenv("HOME", "")

	path, ok := UserConfigPath()
	if ok {
		t.Errorf("UserConfigPath: ok = true (path %q), want false", path)
	}
	if path != "" {
		t.Errorf("UserConfigPath = %q, want empty when ok=false", path)
	}
}

func TestReadLocalLayers_NoHomeDir_NoErrorEmptyUserLayer(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupLocalConfig(t, root, map[string]any{"ship": map[string]any{"draft": true}})

	t.Setenv(UserConfigPathEnv, "")
	t.Setenv("HOME", "")

	user, project, err := ReadLocalLayers(root)
	if err != nil {
		t.Fatalf("ReadLocalLayers: %v", err)
	}
	if len(user) != 0 {
		t.Errorf("user = %v, want empty map (no home dir -> no user layer)", user)
	}
	if project["ship"] == nil {
		t.Errorf("project = %v, want ship section present", project)
	}
}

func TestReadLocalLayers_UserFileUsed(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	writeTOML(t, userPath, map[string]any{"ship": map[string]any{"draft": true}})
	t.Setenv(UserConfigPathEnv, userPath)

	user, project, err := ReadLocalLayers(root)
	if err != nil {
		t.Fatalf("ReadLocalLayers: %v", err)
	}
	if digTable(user, "ship")["draft"] != true {
		t.Errorf("user = %v, want ship.draft=true", user)
	}
	if len(project) != 0 {
		t.Errorf("project = %v, want empty map (no project local.toml)", project)
	}
}

func TestReadLocalLayers_MissingUserFile_EmptyMapNoError(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	t.Setenv(UserConfigPathEnv, filepath.Join(t.TempDir(), "does-not-exist.toml"))

	user, _, err := ReadLocalLayers(root)
	if err != nil {
		t.Fatalf("ReadLocalLayers: %v", err)
	}
	if user == nil || len(user) != 0 {
		t.Errorf("user = %v, want empty non-nil map", user)
	}
}

func TestReadLocalLayers_MalformedUserFile(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	if err := os.WriteFile(userPath, []byte("not = [valid toml"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv(UserConfigPathEnv, userPath)

	_, _, err := ReadLocalLayers(root)
	if err == nil {
		t.Fatal("ReadLocalLayers: expected error for malformed user file, got nil")
	}
	if !strings.Contains(err.Error(), userPath) {
		t.Errorf("error %q does not mention the user path %q", err.Error(), userPath)
	}
	if !strings.Contains(err.Error(), "Fix the TOML syntax") || !strings.Contains(err.Error(), UserConfigPathEnv) {
		t.Errorf("error %q missing the fix-it suggestion", err.Error())
	}
}

func TestReadLocalLayers_UserPathIsDirectory(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	userDir := t.TempDir()
	t.Setenv(UserConfigPathEnv, userDir)

	_, _, err := ReadLocalLayers(root)
	if err == nil {
		t.Fatal("ReadLocalLayers: expected error for directory user path, got nil")
	}
	if !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("error %q does not say 'is a directory'", err.Error())
	}
	if !strings.Contains(err.Error(), UserConfigPathEnv) {
		t.Errorf("error %q missing a pointer to %s", err.Error(), UserConfigPathEnv)
	}
}

func TestReadLocalLayers_MalformedProjectFile_UnchangedBehavior(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	projectLocalPath := filepath.Join(root, paths.DataDir, "local.toml")
	if err := os.MkdirAll(filepath.Dir(projectLocalPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(projectLocalPath, []byte("not = [valid toml"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, _, err := ReadLocalLayers(root)
	if err == nil {
		t.Fatal("ReadLocalLayers: expected error for malformed project file, got nil")
	}
	if !strings.Contains(err.Error(), projectLocalPath) {
		t.Errorf("error %q does not mention the project path %q", err.Error(), projectLocalPath)
	}
}

func TestMergeLocal(t *testing.T) {
	tests := []struct {
		name string
		base map[string]any
		over map[string]any
		want map[string]any
	}{
		{
			name: "user only (base empty)",
			base: map[string]any{},
			over: map[string]any{"ship": map[string]any{"draft": true}},
			want: map[string]any{"ship": map[string]any{"draft": true}},
		},
		{
			name: "project only (over empty)",
			base: map[string]any{"ship": map[string]any{"draft": true}},
			over: map[string]any{},
			want: map[string]any{"ship": map[string]any{"draft": true}},
		},
		{
			name: "key in both: over wins",
			base: map[string]any{"ship": map[string]any{"draft": true}},
			over: map[string]any{"ship": map[string]any{"draft": false}},
			want: map[string]any{"ship": map[string]any{"draft": false}},
		},
		{
			name: "nested table merges key by key",
			base: map[string]any{
				"review": map[string]any{
					"thresholds": map[string]any{"blocking": "high", "warn": "medium"},
				},
			},
			over: map[string]any{
				"review": map[string]any{
					"thresholds": map[string]any{"blocking": "critical"},
				},
			},
			want: map[string]any{
				"review": map[string]any{
					"thresholds": map[string]any{"blocking": "critical", "warn": "medium"},
				},
			},
		},
		{
			name: "list in over replaces base whole, not element-wise",
			base: map[string]any{"ship": map[string]any{"tags": []any{"a", "b", "c"}}},
			over: map[string]any{"ship": map[string]any{"tags": []any{"x"}}},
			want: map[string]any{"ship": map[string]any{"tags": []any{"x"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeLocal(tt.base, tt.over)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(tt.want)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("mergeLocal() = %s, want %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestRead_UserAndProjectLocalMerge(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{})
	setupLocalConfig(t, root, map[string]any{
		"ship": map[string]any{"draft": false, "reviewThreshold": "info"},
	})

	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	writeTOML(t, userPath, map[string]any{
		"ship":      map[string]any{"draft": true},
		"workspace": map[string]any{"root": "/elsewhere"},
	})
	t.Setenv(UserConfigPathEnv, userPath)

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	// Project's local.toml wins over the user file on the shared key...
	if cfg.Ship["draft"] != false {
		t.Errorf("Ship.draft = %v, want false (project file wins over user file)", cfg.Ship["draft"])
	}
	// ...but a key the project file never set still comes from the project
	// file's sibling key...
	if cfg.Ship["reviewThreshold"] != "info" {
		t.Errorf("Ship.reviewThreshold = %v, want info", cfg.Ship["reviewThreshold"])
	}
	// ...and a section the project file never sets at all comes from the
	// user file.
	if cfg.Workspace["root"] != "/elsewhere" {
		t.Errorf("Workspace.root = %v, want /elsewhere (from user file)", cfg.Workspace["root"])
	}
}

func TestReadSection_Local_ErrNotFoundOnlyWhenNeitherFileHasIt(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	writeTOML(t, userPath, map[string]any{"ship": map[string]any{"draft": true}})
	t.Setenv(UserConfigPathEnv, userPath)

	// Project file has no [ship] at all; the user file does -> found.
	setupLocalConfig(t, root, map[string]any{"review": map[string]any{"scope": "all"}})

	section, err := ReadSection(root, "ship")
	if err != nil {
		t.Fatalf("ReadSection(ship): %v, want section from the user file", err)
	}
	if section["draft"] != true {
		t.Errorf("ship.draft = %v, want true", section["draft"])
	}

	// Neither file has [automation] -> ErrNotFound.
	_, err = ReadSection(root, "automation")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("ReadSection(automation): expected ErrNotFound, got: %v", err)
	}
}

func TestReadSection_ProjectSections_UnaffectedByUserFile(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()

	setupProjectConfig(t, root, map[string]any{"jira": map[string]any{"defaultProject": "PROJ"}})

	userPath := filepath.Join(t.TempDir(), "user-local.toml")
	writeTOML(t, userPath, map[string]any{"jira": map[string]any{"defaultProject": "SHOULD-NOT-WIN"}})
	t.Setenv(UserConfigPathEnv, userPath)

	section, err := ReadSection(root, "jira")
	if err != nil {
		t.Fatalf("ReadSection(jira): %v", err)
	}
	if section["defaultProject"] != "PROJ" {
		t.Errorf("jira.defaultProject = %v, want PROJ (project sections never read the user file)", section["defaultProject"])
	}
}

// ---------------------------------------------------------------------------
// Tracing
// ---------------------------------------------------------------------------

func TestTracing_DeduplicatesPerPath(t *testing.T) {
	resetTrace()
	Quiet = false
	defer func() { Quiet = false }()

	// Trace the same path twice; the second call should be a no-op.
	traceRead("/test/path", "read")
	if !traced["/test/path"] {
		t.Error("path should be marked as traced")
	}
	// The function itself is a no-op on second call (dedupe).
	traceRead("/test/path", "read")
	// No crash means success — the dedupe set prevented double-trace.
}

func TestTracing_SuppressedWhenQuiet(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()

	traceRead("/test/quiet", "read")
	if traced["/test/quiet"] {
		t.Error("path should not be traced when Quiet is true")
	}
}

// ---------------------------------------------------------------------------
// Shipped defaults
// ---------------------------------------------------------------------------

// extractFencedJSON returns the content of the first ```json fenced block
// that appears after the given heading in doc. It fails the test if either
// the heading or the fence is missing, rather than silently returning "".
func extractFencedJSON(t *testing.T, doc, heading string) string {
	t.Helper()
	idx := strings.Index(doc, heading)
	if idx < 0 {
		t.Fatalf("no %q heading found", heading)
	}
	rest := doc[idx:]
	const fenceOpen = "```json"
	start := strings.Index(rest, fenceOpen)
	if start < 0 {
		t.Fatalf("no fenced json block after %q heading", heading)
	}
	rest = rest[start+len(fenceOpen):]
	end := strings.Index(rest, "```")
	if end < 0 {
		t.Fatalf("unterminated fenced json block after %q heading", heading)
	}
	return rest[:end]
}

// TestShippedReviewThresholdDefaultsAgree pins every shipped default for
// ship.reviewThreshold to one value (KD-15). Four places are the source of
// truth: the template that setup copies, the setup wizard, the built-in
// fallback that ship_prepare uses when a project sets no ship.reviewThreshold,
// and the default column of ship/config-format.md's Field Reference table.
// Six more restate the same value and are pinned here too:
// config-format.md's "Full Example" JSON block and its "(the default)"
// prose sentence, entry-modes.md's dry-run text (two spots),
// docs/skills/ship/tips-and-gotchas.md's Review threshold bullet, and the "default" keyword of
// ship.reviewThreshold in sdlc-local.schema.json. When one moves without the
// others, a project gets a different fix-loop depth depending on how it was
// set up, or a doc describes a default that no longer exists.
func TestShippedReviewThresholdDefaultsAgree(t *testing.T) {
	const want = "info"
	repo := filepath.Join("..", "..")

	// Template: [ship].reviewThreshold in plugins/sdlc/templates/local.toml.
	// The key ships as a commented example (the built-in default, not a live
	// key: see "Template ships [ship] keys as commented examples"), so its
	// value is read as text, not decoded as live TOML.
	tmplPath := filepath.Join(repo, "plugins", "sdlc", "templates", "local.toml")
	tmplRaw, err := os.ReadFile(tmplPath)
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	tmplMatch := regexp.MustCompile(`(?m)^# reviewThreshold = "(\w+)"`).FindSubmatch(tmplRaw)
	if tmplMatch == nil {
		t.Fatal(`plugins/sdlc/templates/local.toml has no commented "# reviewThreshold = \"X\"" example line`)
	}
	tmplReviewThreshold := string(tmplMatch[1])

	// Setup wizard: the default of the ship section's reviewThreshold field.
	wizard, found := "", false
	for _, f := range setupmeta.ShipFields {
		if f.Name == "reviewThreshold" {
			wizard, _ = f.Default.(string)
			found = true
			break
		}
	}
	if !found {
		t.Fatal(`setupmeta.ShipFields has no "reviewThreshold" field`)
	}

	// Docs: the Default cell of the reviewThreshold row in the field reference.
	docPath := filepath.Join(repo, "plugins", "sdlc", "skills", "ship", "config-format.md")
	doc, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read config-format.md: %v", err)
	}
	row := ""
	for _, line := range strings.Split(string(doc), "\n") {
		if strings.HasPrefix(line, "| `reviewThreshold` |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("config-format.md has no reviewThreshold row in the Field Reference table")
	}
	// Cells: "", field, type, default, description, "". The type cell holds
	// escaped pipes (\|) that are not column separators.
	cells := strings.Split(strings.ReplaceAll(row, `\|`, "\x00"), "|")
	if len(cells) < 5 {
		t.Fatalf("config-format.md reviewThreshold row has %d cells, want at least 5: %s", len(cells), row)
	}
	docDefault := strings.Trim(strings.TrimSpace(cells[3]), "`\"")

	// config-format.md: the "Full Example" fenced JSON block restates the
	// default inline. Parse it as JSON rather than regexp so a reformat
	// cannot silently defeat the check.
	fullExampleJSON := extractFencedJSON(t, string(doc), "## Full Example")
	var example struct {
		Ship struct {
			ReviewThreshold string `json:"reviewThreshold"`
		} `json:"ship"`
	}
	if err := json.Unmarshal([]byte(fullExampleJSON), &example); err != nil {
		t.Fatalf("parse config-format.md Full Example JSON: %v", err)
	}

	// config-format.md: the "(the default)" prose sentence.
	proseMatch := regexp.MustCompile("At `\"(\\w+)\"` \\(the default\\)").FindStringSubmatch(string(doc))
	if proseMatch == nil {
		t.Fatal(`config-format.md has no "At "X" (the default)" sentence`)
	}

	// entry-modes.md: the dry-run text restates the default twice.
	entryPath := filepath.Join(repo, "plugins", "sdlc", "skills", "ship", "entry-modes.md")
	entryDoc, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("read entry-modes.md: %v", err)
	}
	dryRunMatch := regexp.MustCompile(`threshold (\w+),`).FindStringSubmatch(string(entryDoc))
	if dryRunMatch == nil {
		t.Fatal(`entry-modes.md has no "threshold X," dry-run text`)
	}
	aboveMatch := regexp.MustCompile(`every finding \((\w+) and above\)`).FindStringSubmatch(string(entryDoc))
	if aboveMatch == nil {
		t.Fatal(`entry-modes.md has no "every finding (X and above)" text`)
	}

	// docs/skills/ship/tips-and-gotchas.md: the Review threshold bullet.
	shipDocPath := filepath.Join(repo, "docs", "skills", "ship", "tips-and-gotchas.md")
	shipDoc, err := os.ReadFile(shipDocPath)
	if err != nil {
		t.Fatalf("read docs/skills/ship/tips-and-gotchas.md: %v", err)
	}
	bulletMatch := regexp.MustCompile("Review threshold\\.\\*\\* Default: `(\\w+)`").FindStringSubmatch(string(shipDoc))
	if bulletMatch == nil {
		t.Fatal(`docs/skills/ship/tips-and-gotchas.md has no "Review threshold." Default bullet`)
	}

	// 10th pin: the "default" keyword of ship.reviewThreshold in
	// sdlc-local.schema.json. properties.ship is a $ref to
	// $defs.shipSection, so the value lives there; the $ref is checked so a
	// rename cannot leave this pin reading a section nothing uses.
	schemaPath := filepath.Join(repo, "plugins", "sdlc", "schemas", "sdlc-local.schema.json")
	schemaRaw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read sdlc-local.schema.json: %v", err)
	}
	var schema struct {
		Properties struct {
			Ship struct {
				Ref string `json:"$ref"`
			} `json:"ship"`
		} `json:"properties"`
		Defs struct {
			ShipSection struct {
				Properties struct {
					ReviewThreshold struct {
						Default string `json:"default"`
					} `json:"reviewThreshold"`
				} `json:"properties"`
			} `json:"shipSection"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatalf("parse sdlc-local.schema.json: %v", err)
	}
	if schema.Properties.Ship.Ref != "#/$defs/shipSection" {
		t.Fatalf("sdlc-local.schema.json properties.ship.$ref = %q, want %q", schema.Properties.Ship.Ref, "#/$defs/shipSection")
	}

	got := map[string]string{
		"plugins/sdlc/templates/local.toml [ship].reviewThreshold":                 tmplReviewThreshold,
		"setupmeta.ShipFields reviewThreshold Default":                             wizard,
		"shipmeta.ShipBuiltInDefaults.ReviewThreshold":                             shipmeta.ShipBuiltInDefaults.ReviewThreshold,
		"plugins/sdlc/skills/ship/config-format.md reviewThreshold default":        docDefault,
		"plugins/sdlc/skills/ship/config-format.md Full Example JSON":              example.Ship.ReviewThreshold,
		`plugins/sdlc/skills/ship/config-format.md "(the default)" prose`:          proseMatch[1],
		`plugins/sdlc/skills/ship/entry-modes.md dry-run "threshold X," text`:      dryRunMatch[1],
		`plugins/sdlc/skills/ship/entry-modes.md "every finding (X and above)"`:    aboveMatch[1],
		"docs/skills/ship/tips-and-gotchas.md Review threshold bullet":             bulletMatch[1],
		"plugins/sdlc/schemas/sdlc-local.schema.json ship.reviewThreshold.default": schema.Defs.ShipSection.Properties.ReviewThreshold.Default,
	}
	for source, value := range got {
		if value != want {
			t.Errorf("%s = %q, want %q; all shipped reviewThreshold defaults must name one value", source, value, want)
		}
	}
}

// ---------------------------------------------------------------------------
// DeleteSectionReport / deleteTable
// ---------------------------------------------------------------------------

// seedDeleteFile writes content as the data-dir file `file` under a fresh
// root and returns the root and the file path.
func seedDeleteFile(t *testing.T, file, content string) (root, path string) {
	t.Helper()
	root = t.TempDir()
	path = filepath.Join(root, paths.DataDir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

// TestDeleteSectionReport_Layouts verifies the file text after a delete for each
// layout of tables around the deleted one: only the lines of the table, and a
// blank line next to it, go, and every other byte stays.
func TestDeleteSectionReport_Layouts(t *testing.T) {
	const dry = "[plan.guardrails.dry]\ndescription = \"No duplicate logic.\"\nseverity = \"warning\"\n"
	const old = "[plan.guardrails.dry-old]\ndescription = \"Do not repeat code.\"\nseverity = \"warning\"\n"
	const jira = "[jira]\ndefaultProject = \"P\"\n"
	tests := []struct {
		name    string
		file    string
		content string
		section string
		want    string // file content after the delete
		deleted bool
	}{
		{
			name:    "last table: the blank line before it goes too",
			file:    paths.ConfigFile,
			content: dry + "\n" + old,
			section: "plan.guardrails.dry-old",
			want:    dry,
			deleted: true,
		},
		{
			name:    "middle table: siblings stay byte-identical",
			file:    paths.ConfigFile,
			content: jira + "\n" + old + "\n" + dry,
			section: "plan.guardrails.dry-old",
			want:    jira + "\n" + dry,
			deleted: true,
		},
		{
			name:    "first table",
			file:    paths.ConfigFile,
			content: old + "\n" + dry,
			section: "plan.guardrails.dry-old",
			want:    dry,
			deleted: true,
		},
		{
			name:    "only table in the file",
			file:    paths.ConfigFile,
			content: old,
			section: "plan.guardrails.dry-old",
			want:    "",
			deleted: true,
		},
		{
			name:    "execute guardrail",
			file:    paths.ConfigFile,
			content: "[execute.guardrails.a]\nseverity = \"error\"\n\n[execute.guardrails.b]\nseverity = \"warning\"\n",
			section: "execute.guardrails.a",
			want:    "[execute.guardrails.b]\nseverity = \"warning\"\n",
			deleted: true,
		},
		{
			name:    "sub-table goes with its parent",
			file:    paths.ConfigFile,
			content: old + "\n[plan.guardrails.dry-old.extra]\nk = 1\n\n" + dry,
			section: "plan.guardrails.dry-old",
			want:    dry,
			deleted: true,
		},
		{
			name:    "empty table",
			file:    paths.ConfigFile,
			content: dry + "\n[plan.guardrails.empty]\n",
			section: "plan.guardrails.empty",
			want:    dry,
			deleted: true,
		},
		{
			name:    "prefix id is not matched",
			file:    paths.ConfigFile,
			content: dry,
			section: "plan.guardrails.dr",
			want:    dry,
		},
		{
			name:    "table not in the file",
			file:    paths.ConfigFile,
			content: dry,
			section: "plan.guardrails.nope",
			want:    dry,
		},
		{
			name:    "comment outside the table stays",
			file:    paths.ConfigFile,
			content: "# top\n" + dry + "\n" + old + "# tail\n",
			section: "plan.guardrails.dry-old",
			want:    "# top\n" + dry + "\n# tail\n",
			deleted: true,
		},
		{
			name:    "hash inside a string is not a comment",
			file:    paths.ConfigFile,
			content: dry + "\n[plan.guardrails.h]\ndescription = \"a # b\"\n",
			section: "plan.guardrails.h",
			want:    dry,
			deleted: true,
		},
		{
			name:    "CRLF file",
			file:    paths.ConfigFile,
			content: "[plan.guardrails.a]\r\nseverity = \"error\"\r\n\r\n[plan.guardrails.b]\r\nseverity = \"warning\"\r\n",
			section: "plan.guardrails.a",
			want:    "[plan.guardrails.b]\r\nseverity = \"warning\"\r\n",
			deleted: true,
		},
		{
			name:    "no final newline",
			file:    paths.ConfigFile,
			content: "[plan.guardrails.a]\nseverity = \"error\"\n\n[plan.guardrails.b]\nseverity = \"warning\"",
			section: "plan.guardrails.b",
			want:    "[plan.guardrails.a]\nseverity = \"error\"\n",
			deleted: true,
		},
		{
			name:    "local section routes to local.toml",
			file:    paths.LocalConfigFile,
			content: "[ship.steps]\nexecute = true\n\n[style]\nfoo = \"bar\"\n",
			section: "ship.steps",
			want:    "[style]\nfoo = \"bar\"\n",
			deleted: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, path := seedDeleteFile(t, tt.file, tt.content)
			rep, err := DeleteSectionReport(root, tt.section)
			deleted := rep.Deleted
			if err != nil {
				t.Fatalf("DeleteSectionReport: %v", err)
			}
			if deleted != tt.deleted {
				t.Errorf("deleted = %v, want %v", deleted, tt.deleted)
			}
			if rep.Rewrote {
				t.Errorf("Rewrote = true, want false: the in-place delete works for this layout")
			}
			if tt.deleted != (rep.Table != nil) {
				t.Errorf("Table = %v, want the removed table only when deleted", rep.Table)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("file after delete.\n--- got ---\n%q\n--- want ---\n%q", got, tt.want)
			}
		})
	}
}

// TestDeleteSectionReport_MissingFile verifies that a delete on a root with no
// data directory returns (false, nil) and does not create the directory.
func TestDeleteSectionReport_MissingFile(t *testing.T) {
	root := t.TempDir()
	rep, err := DeleteSectionReport(root, "plan.guardrails.x")
	deleted := rep.Deleted
	if err != nil || deleted {
		t.Fatalf("DeleteSectionReport = (%v, %v), want (false, nil)", deleted, err)
	}
	if _, err := os.Stat(filepath.Join(root, paths.DataDir)); !os.IsNotExist(err) {
		t.Errorf("a delete on a missing file created the data dir (stat err: %v)", err)
	}
}

// TestDeleteSectionReport_InvalidName verifies that a delete rejects section
// names with an empty part.
func TestDeleteSectionReport_InvalidName(t *testing.T) {
	for _, name := range []string{"", "plan..x", ".plan", "plan."} {
		if _, err := DeleteSectionReport(t.TempDir(), name); err == nil {
			t.Errorf("name %q: want an invalid section name error, got nil", name)
		}
	}
}

// TestDeleteSectionReport_ReadAndParseErrors verifies that a file that is not
// valid TOML, and a file that cannot be read, return an error that names the
// cause, and that the invalid file is not changed.
func TestDeleteSectionReport_ReadAndParseErrors(t *testing.T) {
	t.Run("file not valid TOML", func(t *testing.T) {
		const bad = "[plan.guardrails.x\nseverity = \n"
		root, path := seedDeleteFile(t, paths.ConfigFile, bad)
		rep, err := DeleteSectionReport(root, "plan.guardrails.x")
		deleted := rep.Deleted
		if err == nil || deleted {
			t.Fatalf("DeleteSectionReport = (%v, %v), want (false, error)", deleted, err)
		}
		if !strings.Contains(err.Error(), "config: "+path) {
			t.Errorf("error %q does not name the file", err)
		}
		if got, _ := os.ReadFile(path); string(got) != bad {
			t.Errorf("file changed: %q", got)
		}
	})
	t.Run("file not readable", func(t *testing.T) {
		root, path := seedDeleteFile(t, paths.ConfigFile, "[plan.guardrails.x]\nseverity = \"error\"\n")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		// A directory at the file path: ReadFile fails with a non-NotExist error.
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		rep, err := DeleteSectionReport(root, "plan.guardrails.x")
		deleted := rep.Deleted
		if err == nil || deleted {
			t.Fatalf("DeleteSectionReport = (%v, %v), want (false, error)", deleted, err)
		}
		if !strings.Contains(err.Error(), "config: read ") {
			t.Errorf("error %q does not start with config: read", err)
		}
	})
}

// TestDeleteSectionReport_CommentRefusal verifies that a comment in the deleted
// table, in any position, refuses the delete with ErrWouldDropComments and
// leaves the file unchanged.
func TestDeleteSectionReport_CommentRefusal(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"comment line in the table", "[plan.guardrails.x]\n# why\nseverity = \"error\"\n"},
		{"trailing comment on a key", "[plan.guardrails.x]\nseverity = \"error\" # why\n"},
		{"trailing comment on the header", "[plan.guardrails.x] # why\nseverity = \"error\"\n"},
		{"comment in a sub-table", "[plan.guardrails.x]\nseverity = \"error\"\n\n[plan.guardrails.x.sub]\n# why\nk = 1\n"},
		{"comment inside a multi-line array", "[plan.guardrails.x]\nlist = [\n  # why\n  1,\n]\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := tt.content + "\n[plan.guardrails.y]\nseverity = \"warning\"\n"
			root, path := seedDeleteFile(t, paths.ConfigFile, content)
			rep, err := DeleteSectionReport(root, "plan.guardrails.x")
			deleted := rep.Deleted
			if !errors.Is(err, ErrWouldDropComments) || deleted {
				t.Fatalf("DeleteSectionReport = (%v, %v), want (false, ErrWouldDropComments)", deleted, err)
			}
			if !strings.Contains(err.Error(), `section "plan.guardrails.x"`) || !strings.Contains(err.Error(), "Edit that section by hand") {
				t.Errorf("refusal %q does not name the section and the hand-edit step", err)
			}
			if got, _ := os.ReadFile(path); string(got) != content {
				t.Errorf("file changed despite the refusal:\n%s", got)
			}
		})
	}
}

// A layout the splicer cannot edit: with a comment line in the file the delete
// is refused; with none, the file is rewritten whole from parsed data.
func TestDeleteSectionReport_UnspliceableLayout(t *testing.T) {
	const inline = "[plan.guardrails]\nx = { severity = \"error\" }\ny = { severity = \"warning\" }\n"
	t.Run("file with a comment is refused", func(t *testing.T) {
		content := "# kept\n" + inline
		root, path := seedDeleteFile(t, paths.ConfigFile, content)
		rep, err := DeleteSectionReport(root, "plan.guardrails.x")
		deleted := rep.Deleted
		if !errors.Is(err, ErrWouldDropComments) || deleted {
			t.Fatalf("DeleteSectionReport = (%v, %v), want (false, ErrWouldDropComments)", deleted, err)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("file changed despite the refusal:\n%s", got)
		}
	})
	t.Run("file without a comment is rewritten", func(t *testing.T) {
		root, path := seedDeleteFile(t, paths.ConfigFile, inline+"\n[jira]\nretries = 3\n")
		rep, err := DeleteSectionReport(root, "plan.guardrails.x")
		if err != nil || !rep.Deleted || !rep.Rewrote {
			t.Fatalf("DeleteSectionReport = (%+v, %v), want Deleted and Rewrote true, nil", rep, err)
		}
		if rep.Table["severity"] != "error" {
			t.Errorf("Table = %v, want the removed table {severity = error}", rep.Table)
		}
		raw := map[string]any{}
		data, _ := os.ReadFile(path)
		if err := fsx.DecodeTOML(data, &raw); err != nil {
			t.Fatalf("rewritten file does not parse: %v\n%s", err, data)
		}
		if g := digTable(raw, "plan", "guardrails"); g == nil || g["x"] != nil || g["y"] == nil {
			t.Errorf("plan.guardrails = %v, want only y", g)
		}
		if !strings.Contains(string(data), "retries = 3") {
			t.Errorf("whole number turned into a float:\n%s", data)
		}
	})
	t.Run("array of tables at the path", func(t *testing.T) {
		content := "# kept\n[[plan.guardrails.x]]\nseverity = \"error\"\n"
		root, path := seedDeleteFile(t, paths.ConfigFile, content)
		_, err := DeleteSectionReport(root, "plan.guardrails.x")
		if !errors.Is(err, ErrWouldDropComments) {
			t.Fatalf("err = %v, want ErrWouldDropComments", err)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("file changed despite the refusal:\n%s", got)
		}
	})
	// The table is not in the file and the layout cannot be spliced: the
	// parsed data has no such key, so the call changes nothing, also in a
	// file with a comment line.
	t.Run("missing table under an array of tables in a file with a comment", func(t *testing.T) {
		content := "# c\n[[plan.guardrails]]\nk = 1\n"
		root, path := seedDeleteFile(t, paths.ConfigFile, content)
		// The key is not in the parsed data, so nothing changes and no
		// comment is at risk: no refusal.
		rep, err := DeleteSectionReport(root, "plan.guardrails.zzz")
		if err != nil || rep.Deleted || rep.Rewrote || rep.Table != nil {
			t.Fatalf("DeleteSectionReport = (%+v, %v), want (zero, nil)", rep, err)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("file changed for a missing key:\n%s", got)
		}
	})
}

// TestDeleteSectionReport_UnspliceableLayoutAbsentID covers the rewrite path
// of a file that has no comment line and a layout deleteTable cannot edit, when
// the id to delete is not in the parsed data: the call returns (false, nil)
// and does not rewrite the file. The array of tables is read as a list, so no
// table is found at the path below it.
func TestDeleteSectionReport_UnspliceableLayoutAbsentID(t *testing.T) {
	tests := []struct {
		name    string
		content string
		id      string
	}{
		{"array of tables above the id", "[[plan.guardrails]]\nseverity = \"error\"\n\n[[plan.guardrails]]\nseverity = \"warning\"\n", "plan.guardrails.x"},
		{"inline table defines the parent", "[plan]\nguardrails = { x = { severity = \"error\" } }\n", "plan.guardrails.z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, path := seedDeleteFile(t, paths.ConfigFile, tt.content)
			if _, _, err := deleteTable([]byte(tt.content), strings.Split(tt.id, ".")); !errors.Is(err, errNoSplice) {
				t.Fatalf("deleteTable err = %v, want errNoSplice: the case must reach the rewrite path", err)
			}

			rep, err := DeleteSectionReport(root, tt.id)
			deleted := rep.Deleted
			if err != nil || deleted {
				t.Fatalf("DeleteSectionReport = (%v, %v), want (false, nil)", deleted, err)
			}
			if got, _ := os.ReadFile(path); string(got) != tt.content {
				t.Errorf("file rewritten although nothing was deleted:\n%s", got)
			}
		})
	}
}

// TestDeleteTable_Errors verifies the layouts for which deleteTable returns an
// error and no output, and that a file without the table comes back as it was.
func TestDeleteTable_Errors(t *testing.T) {
	path := []string{"plan", "guardrails", "x"}
	for name, tc := range map[string]struct {
		in   string
		want error
	}{
		"inline table defines a parent": {"[plan]\nguardrails = { x = { severity = \"error\" } }\n", errNoSplice},
		"dotted key defines the table":  {"[plan.guardrails]\nx.severity = \"error\"\n", errNoSplice},
		"array of tables above":         {"[[plan.guardrails]]\nk = 1\n", errNoSplice},
		"comment in the table":          {"[plan.guardrails.x]\n# c\nk = 1\n", errBlockHasComment},
	} {
		t.Run(name, func(t *testing.T) {
			out, found, err := deleteTable([]byte(tc.in), path)
			if !errors.Is(err, tc.want) || found || out != nil {
				t.Errorf("deleteTable = (%q, %v, %v), want (nil, false, %v)", out, found, err, tc.want)
			}
		})
	}
	t.Run("no table returns the input", func(t *testing.T) {
		in := []byte("[jira]\nk = 1\n")
		out, found, err := deleteTable(in, path)
		if err != nil || found || string(out) != string(in) {
			t.Errorf("deleteTable = (%q, %v, %v), want (input, false, nil)", out, found, err)
		}
	})
	// The scan and the decode of the old text are the only error exits a
	// caller can reach without going through DeleteSectionReport, which
	// decodes the file first. The other exits are not reachable by
	// construction: commentLines runs the same parser as scanTOML on the same
	// bytes (comments are checked in both), removing whole tables from valid
	// TOML leaves valid TOML, and the removed lines hold every line of each
	// table at or below path, so the result always decodes to the old data
	// without that table (errSpliceMismatch is a safety net for a splicer bug).
	t.Run("text the scanner rejects", func(t *testing.T) {
		out, found, err := deleteTable([]byte("[plan.guardrails.x\n"), path)
		if err == nil || found || out != nil {
			t.Errorf("deleteTable = (%q, %v, %v), want (nil, false, error)", out, found, err)
		}
	})
	t.Run("old text the decoder rejects", func(t *testing.T) {
		// The scanner does not check for a duplicate key; the decoder does.
		in := []byte("[plan.guardrails.x]\nk = 1\n\n[jira]\na = 1\na = 2\n")
		out, found, err := deleteTable(in, path)
		if err == nil || !strings.Contains(err.Error(), "already defined") || found || out != nil {
			t.Errorf("deleteTable = (%q, %v, %v), want (nil, false, duplicate key error)", out, found, err)
		}
	})
}

// ---------------------------------------------------------------------------
// Releases off
// ---------------------------------------------------------------------------

// releasesOffCase is one row of testdata/releases-off-cases.json. The same file
// is read by the tests of release-on-main.cjs, promote-release.cjs and the
// Setup page, so every copy of the rule gives the same result for each row.
type releasesOffCase struct {
	Name    string         `json:"name"`
	Version map[string]any `json:"version"`
	Off     bool           `json:"off"`
	Valid   bool           `json:"valid"`
}

func loadReleasesOffCases(t *testing.T) []releasesOffCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "releases-off-cases.json"))
	if err != nil {
		t.Fatalf("read case file: %v", err)
	}
	var cases []releasesOffCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("parse case file: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("case file holds no case")
	}
	return cases
}

// TestVersionReleasesOff_Cases runs the shared case file through
// VersionReleasesOff and the config check (parseVersionSection).
func TestVersionReleasesOff_Cases(t *testing.T) {
	const wantErr = "config: version section requires at least one of tag.enabled or versionFile.enabled to be true. To make no releases, write both as false and do not set changelog.enabled to true"
	for _, tc := range loadReleasesOffCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			raw := tc.Version

			if got := VersionReleasesOff(raw); got != tc.Off {
				t.Errorf("VersionReleasesOff = %v, want %v", got, tc.Off)
			}

			v, err := parseVersionSection(raw)
			if tc.Valid {
				if err != nil {
					t.Fatalf("parseVersionSection: unexpected error: %v", err)
				}
				if v.ReleasesOff != tc.Off {
					t.Errorf("VersionSection.ReleasesOff = %v, want %v", v.ReleasesOff, tc.Off)
				}
				return
			}
			if err == nil || err.Error() != wantErr {
				t.Errorf("parseVersionSection error = %v, want %q", err, wantErr)
			}
		})
	}
}

// TestVersionReleasesOff_TOMLForms reads TOML text: the dotted, inline and
// nested forms of the same keys give the same result.
func TestVersionReleasesOff_TOMLForms(t *testing.T) {
	tests := []struct {
		name string
		toml string
		off  bool
	}{
		{"dotted keys", "[version]\ntag.enabled = false\nversionFile.enabled = false\n", true},
		{"inline tables", "[version]\ntag = { enabled = false }\nversionFile = { enabled = false }\n", true},
		{"nested tables", "[version.tag]\nenabled = false\n[version.versionFile]\nenabled = false\n", true},
		{"nested tables with other keys", "[version]\npreRelease = \"rc\"\n\n[version.tag]\nprefix = \"v\"\nenabled = false\n\n[version.versionFile]\npath = \"\"\nenabled = false\n", true},
		{"dotted keys, changelog true", "[version]\ntag.enabled = false\nversionFile.enabled = false\nchangelog.enabled = true\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := toml.Unmarshal([]byte(tc.toml), &doc); err != nil {
				t.Fatalf("parse TOML: %v", err)
			}
			raw, _ := doc["version"].(map[string]any)
			if got := VersionReleasesOff(raw); got != tc.off {
				t.Errorf("VersionReleasesOff = %v, want %v", got, tc.off)
			}
		})
	}
}

func TestVersionReleasesOff_Nil(t *testing.T) {
	if VersionReleasesOff(nil) {
		t.Error("VersionReleasesOff(nil) = true, want false")
	}
}

// TestRead_ReleasesOffConfig reads a real config.toml with both switches false
// through Read: the config check gives no error and ReleasesOff is set.
func TestRead_ReleasesOffConfig(t *testing.T) {
	resetTrace()
	Quiet = true
	defer func() { Quiet = false }()
	root := t.TempDir()
	setupProjectConfig(t, root, map[string]any{
		"version": map[string]any{
			"tag":         map[string]any{"enabled": false},
			"versionFile": map[string]any{"enabled": false},
		},
	})

	cfg, err := Read(root)
	if err != nil {
		t.Fatalf("Read: unexpected error: %v", err)
	}
	if cfg.Version == nil || !cfg.Version.ReleasesOff {
		t.Fatalf("Version = %+v, want ReleasesOff true", cfg.Version)
	}
}
