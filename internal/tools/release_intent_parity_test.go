package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// releaseIntentClass is the outcome class of one reader for one config state.
type releaseIntentClass string

const (
	riAsk       releaseIntentClass = "ask"
	riOff       releaseIntentClass = "off"
	riListError releaseIntentClass = "errors entry" // pr_prepare, ship_prepare
	riDataError releaseIntentClass = "DataError"    // pr_apply
	riInfra     releaseIntentClass = "InfraError"   // pr_apply
)

// releaseIntentVersionOff is the [version] section that turns releases off.
const releaseIntentVersionOff = "[version.tag]\nenabled = false\n[version.versionFile]\nenabled = false\n"

// TestReleaseIntentReaders_Parity runs one set of .sdlc-v2/config.toml states
// through the three readers of the release intent: pr_prepare, pr_apply and
// ship_prepare. Each reads [pr] releaseIntent, and [version] when that key is
// absent. Each state must give the same class in all three tools.
// pr_prepare and ship_prepare report a failure in their errors list. pr_apply
// has no errors list, so it returns the error instead.
func TestReleaseIntentReaders_Parity(t *testing.T) {
	cases := []struct {
		state string
		// setup writes the state under root (a temp folder). Nil means no file.
		setup   func(t *testing.T, root string)
		prepare releaseIntentClass
		apply   releaseIntentClass
		ship    releaseIntentClass
		// errText is a text that each error message must hold. Empty for a
		// state with no error.
		errText string
	}{
		{
			state:   "no file",
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "file with no [pr]",
			setup:   writeReleaseIntentConfig("[ship]\nauto = false\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[pr] with no releaseIntent",
			setup:   writeReleaseIntentConfig("[pr]\nbase = \"main\"\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   `releaseIntent = "off"`,
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = \"off\"\n"),
			prepare: riOff, apply: riOff, ship: riOff,
		},
		{
			state:   "[version] both switches off, no releaseIntent",
			setup:   writeReleaseIntentConfig(releaseIntentVersionOff),
			prepare: riOff, apply: riOff, ship: riOff,
		},
		{
			state:   `[version] both switches off, releaseIntent = "off"`,
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = \"off\"\n" + releaseIntentVersionOff),
			prepare: riOff, apply: riOff, ship: riOff,
		},
		{
			state:   `[version] both switches off, releaseIntent = "ask"`,
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = \"ask\"\n" + releaseIntentVersionOff),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[version] tag on, versionFile off, no releaseIntent",
			setup:   writeReleaseIntentConfig("[version.tag]\nenabled = true\n[version.versionFile]\nenabled = false\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[version] only tag set off, no releaseIntent",
			setup:   writeReleaseIntentConfig("[version.tag]\nenabled = false\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[version] empty table, no releaseIntent",
			setup:   writeReleaseIntentConfig("[version]\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[version] both switches off, changelog on, no releaseIntent",
			setup:   writeReleaseIntentConfig(releaseIntentVersionOff + "[version.changelog]\nenabled = true\n"),
			prepare: riAsk, apply: riAsk, ship: riAsk,
		},
		{
			state:   "[version] both switches off, releaseIntent = 1",
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = 1\n" + releaseIntentVersionOff),
			prepare: riListError, apply: riDataError, ship: riListError,
			errText: "releaseIntent in .sdlc-v2/config.toml is 1;",
		},
		{
			state:   `releaseIntent = "OFF"`,
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = \"OFF\"\n"),
			prepare: riListError, apply: riDataError, ship: riListError,
			errText: `releaseIntent in .sdlc-v2/config.toml is "OFF"`,
		},
		{
			state:   "releaseIntent = 1",
			setup:   writeReleaseIntentConfig("[pr]\nreleaseIntent = 1\n"),
			prepare: riListError, apply: riDataError, ship: riListError,
			errText: "releaseIntent in .sdlc-v2/config.toml is 1;",
		},
		{
			state:   "TOML that does not parse",
			setup:   writeReleaseIntentConfig("[pr\nreleaseIntent = \n"),
			prepare: riListError, apply: riDataError, ship: riListError,
			errText: "[pr]",
		},
		{
			state:   "legacy config layout (schemaVersion field)",
			setup:   writeReleaseIntentConfig("schemaVersion = 4\n[pr]\nreleaseIntent = \"off\"\n"),
			prepare: riListError, apply: riDataError, ship: riListError,
			errText: "has schemaVersion field (pre-v5 format)",
		},
		{
			state: ".sdlc-v2/config.toml is a folder",
			setup: func(t *testing.T, root string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, ".sdlc-v2", "config.toml"), 0o755); err != nil {
					t.Fatalf("mkdir config.toml folder: %v", err)
				}
			},
			prepare: riListError, apply: riInfra, ship: riListError,
			errText: "[pr]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			root := t.TempDir()
			if tc.setup != nil {
				tc.setup(t, root)
			}

			// pr_prepare.
			prepClass, prepText := releaseIntentPrepareClass(t, root)
			assertReleaseIntentClass(t, "pr_prepare", tc.state, prepClass, prepText, tc.prepare, tc.errText)

			// pr_apply.
			applyClass, applyText := releaseIntentApplyClass(t, root)
			assertReleaseIntentClass(t, "pr_apply", tc.state, applyClass, applyText, tc.apply, tc.errText)

			// ship_prepare. Git fixture lives in its own folder: the state
			// file of the run goes next to the repo, not into root.
			shipClass, shipText := releaseIntentShipClass(t, root)
			assertReleaseIntentClass(t, "ship_prepare", tc.state, shipClass, shipText, tc.ship, tc.errText)
		})
	}
}

// writeReleaseIntentConfig returns a setup that writes content to
// .sdlc-v2/config.toml.
func writeReleaseIntentConfig(content string) func(t *testing.T, root string) {
	return func(t *testing.T, root string) {
		t.Helper()
		dir := filepath.Join(root, ".sdlc-v2")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o644); err != nil {
			t.Fatalf("write config.toml: %v", err)
		}
	}
}

// assertReleaseIntentClass fails with the tool and the state in the message.
// gotText is the error text of the tool. wantText must be part of it.
func assertReleaseIntentClass(t *testing.T, tool, state string, got releaseIntentClass, gotText string, want releaseIntentClass, wantText string) {
	t.Helper()
	if got != want {
		t.Errorf("%s, state %q: class = %q, want %q (error text: %q)", tool, state, got, want, gotText)
		return
	}
	if wantText != "" && !strings.Contains(gotText, wantText) {
		t.Errorf("%s, state %q: error text %q does not contain %q", tool, state, gotText, wantText)
	}
}

// releaseIntentPrepareClass reads the setting through pr_prepare.
func releaseIntentPrepareClass(t *testing.T, root string) (releaseIntentClass, string) {
	t.Helper()
	rt := releaseIntentPRRuntime()
	out, err := prPrepareCoreWith(root, root, PRPrepareIn{SkipConfigCheck: true}, rt)
	if err != nil {
		t.Fatalf("pr_prepare returned a Go error: %v", err)
	}
	if text := releaseIntentErrorsText(out.Errors); text != "" {
		return riListError, text
	}
	return releaseIntentModeClass(t, "pr_prepare", out.ReleaseIntentMode), ""
}

// releaseIntentApplyClass reads the setting through pr_apply. In the "ask"
// state the call must stop at the release gate. In the "off" state it must
// pass the gate and reach the stubbed PR edit.
func releaseIntentApplyClass(t *testing.T, root string) (releaseIntentClass, string) {
	t.Helper()
	rt := releaseIntentPRRuntime()
	rt.gitHasUpstream = func(dir string) (bool, error) { return true, nil }
	rt.gitCommitsAhead = func(dir string) (int, error) { return 0, nil }
	rt.ghPRForBranch = func(dir string) ghx.PRMetadata {
		return ghx.PRMetadata{Exists: true, State: "OPEN", Number: 1, URL: "https://example.test/pr/1"}
	}
	rt.ghPREdit = func(dir string, num int, title, body string) (string, error) {
		return "https://example.test/pr/1", nil
	}

	_, err := prApplyCoreWith(root, root, PRApplyIn{Title: "t", Body: "b"}, rt)
	var dataErr *mcpserver.DataError
	var infraErr *mcpserver.InfraError
	var domainErr *mcpserver.DomainError
	switch {
	case err == nil:
		return riOff, ""
	case errors.As(err, &dataErr):
		return riDataError, err.Error()
	case errors.As(err, &infraErr):
		return riInfra, err.Error()
	case errors.As(err, &domainErr) && strings.Contains(domainErr.Msg, "releaseLevel is empty"):
		// The release checks ran: the mode is "ask".
		return riAsk, ""
	default:
		t.Fatalf("pr_apply returned an unexpected error: %v", err)
		return "", ""
	}
}

// releaseIntentShipClass reads the setting through ship_prepare.
func releaseIntentShipClass(t *testing.T, root string) (releaseIntentClass, string) {
	t.Helper()
	initGitFixture(t, root)
	gitCommit(t, root, "initial")
	checkoutBranch(t, root, "feat/release-intent-parity")

	out, err := shipPrepare(root, root, ShipPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatalf("ship_prepare returned a Go error: %v", err)
	}
	var related []string
	for _, e := range out.Errors {
		if strings.Contains(e, "[pr]") {
			related = append(related, e)
		}
	}
	if text := releaseIntentErrorsText(related); text != "" {
		return riListError, text
	}
	return releaseIntentModeClass(t, "ship_prepare", out.ReleaseIntentMode), ""
}

// releaseIntentPRRuntime is the clean-tree, authenticated runtime of the two
// PR tools. Its section reader is the real config.ReadSection.
func releaseIntentPRRuntime() prRuntime {
	rt := expectedAccountRuntime(config.ReadSection, "")
	rt.configMigrateVerify = func(root string) error { return nil }
	rt.configMoveKeys = func(root string) ([]string, error) { return nil, nil }
	return rt
}

func releaseIntentErrorsText(errs []string) string {
	return strings.Join(errs, "\n")
}

func releaseIntentModeClass(t *testing.T, tool, mode string) releaseIntentClass {
	t.Helper()
	switch mode {
	case config.ReleaseIntentAsk:
		return riAsk
	case config.ReleaseIntentOff:
		return riOff
	}
	t.Fatalf("%s: ReleaseIntentMode = %q, want %q or %q", tool, mode, config.ReleaseIntentAsk, config.ReleaseIntentOff)
	return ""
}

// TestRegisteredPRTools_ReleaseIntentOff calls the registered pr_prepare and
// pr_apply tools with the release intent "off", from each of its two causes,
// and asserts the rendered text: the releaseIntentMode line of pr_prepare and
// the ignored-fields warning of pr_apply. defaultPRRuntime is swapped for the stubbed runtime of the
// parity test, so no gh or git push runs.
func TestRegisteredPRTools_ReleaseIntentOff(t *testing.T) {
	rt := releaseIntentPRRuntime()
	rt.gitHasUpstream = func(dir string) (bool, error) { return true, nil }
	rt.gitCommitsAhead = func(dir string) (int, error) { return 0, nil }
	rt.ghPRForBranch = func(dir string) ghx.PRMetadata {
		return ghx.PRMetadata{Exists: true, State: "OPEN", Number: 1, URL: "https://example.test/pr/1"}
	}
	rt.ghPREdit = func(dir string, num int, title, body string) (string, error) {
		return "https://example.test/pr/1", nil
	}
	orig := defaultPRRuntime
	defaultPRRuntime = rt
	t.Cleanup(func() { defaultPRRuntime = orig })

	for name, cfg := range map[string]string{
		"releaseIntent off":  "[pr]\nreleaseIntent = \"off\"\n",
		"only [version] off": releaseIntentVersionOff,
	} {
		t.Run(name, func(t *testing.T) { checkRegisteredPRToolsOff(t, cfg) })
	}
}

// checkRegisteredPRToolsOff runs both registered PR tools in a repo with the
// config cfg.
func checkRegisteredPRToolsOff(t *testing.T, cfg string) {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/reg-release-intent-off")
	writeReleaseIntentConfig(cfg)(t, dir)
	t.Chdir(dir)

	res, text := callRegisteredTool(t, RegisterPRTools, "pr_prepare", map[string]any{"skipConfigCheck": true})
	if res.IsError {
		t.Fatalf("pr_prepare returned a tool error:\n%s", text)
	}
	if !slices.Contains(strings.Split(text, "\n"), "- releaseIntentMode: off") {
		t.Errorf("pr_prepare: no line %q in:\n%s", "- releaseIntentMode: off", text)
	}

	res, text = callRegisteredTool(t, RegisterPRTools, "pr_apply",
		map[string]any{"title": "T", "body": "B", "releaseLevel": "minor", "releaseSource": "user"})
	if res.IsError {
		t.Fatalf("pr_apply returned a tool error:\n%s", text)
	}
	want := `The release intent is "off" (set in [pr] releaseIntent, or because [version] turns releases off): ignored releaseLevel, releaseSource. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them. If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release.`
	if !strings.Contains(text, want) {
		t.Errorf("pr_apply: no warning %q in:\n%s", want, text)
	}
}

// TestReleaseIntent_VersionReadErrors replaces the section reader: a failed
// read of [version] gives the class and the text of the table of the plan. The
// [pr] read works, so the failure must come from the second read. A real
// file that fails to read fails at [pr] first.
func TestReleaseIntent_VersionReadErrors(t *testing.T) {
	const again = ", then call pr_apply again."
	cases := []struct {
		name      string
		err       error
		wantData  bool
		wantInfra bool
		msgPrefix string
		suggest   string
	}{
		{
			name: "TOML that does not parse", err: fmt.Errorf("line 3: %w", fsx.ErrParse),
			wantData: true, msgPrefix: "[version] of ",
			suggest: "Fix " + config.ConfigFileLabel + " so that it parses" + again,
		},
		{
			name: "legacy layout", err: fmt.Errorf("x: %w", config.ErrLegacyLayout),
			wantData: true, msgPrefix: "read [version] of ",
			suggest: "Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet" + again,
		},
		{
			name: "other read error", err: errors.New("permission denied"),
			wantInfra: true, msgPrefix: "read [version] of ",
			suggest: "Check that " + config.ConfigFileLabel + " is a readable file" + again,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			read := func(root, section string) (map[string]any, error) {
				if section == "version" {
					return nil, tc.err
				}
				return nil, config.ErrNotFound
			}
			mode, err := readReleaseIntent(read, t.TempDir(), "pr_apply")
			if mode != "" {
				t.Errorf("mode = %q, want empty", mode)
			}
			var dataErr *mcpserver.DataError
			var infraErr *mcpserver.InfraError
			var msg, suggestion string
			switch {
			case errors.As(err, &dataErr):
				if !tc.wantData {
					t.Fatalf("got DataError, want InfraError: %v", err)
				}
				msg, suggestion = dataErr.Msg, dataErr.Suggestion
			case errors.As(err, &infraErr):
				if !tc.wantInfra {
					t.Fatalf("got InfraError, want DataError: %v", err)
				}
				msg, suggestion = infraErr.Msg, infraErr.Suggestion
			default:
				t.Fatalf("err = %v, want a DataError or an InfraError", err)
			}
			if !strings.HasPrefix(msg, tc.msgPrefix) {
				t.Errorf("Msg = %q, want prefix %q", msg, tc.msgPrefix)
			}
			if suggestion != tc.suggest {
				t.Errorf("Suggestion = %q, want %q", suggestion, tc.suggest)
			}
		})
	}
}

// TestReleaseIntent_VersionNotReadWhenKeySet: an explicit releaseIntent wins,
// so the reader never reads [version].
func TestReleaseIntent_VersionNotReadWhenKeySet(t *testing.T) {
	read := func(root, section string) (map[string]any, error) {
		if section == "version" {
			t.Errorf("[version] was read although releaseIntent is set")
		}
		return map[string]any{"releaseIntent": "ask"}, nil
	}
	mode, err := readReleaseIntent(read, t.TempDir(), "pr_prepare")
	if err != nil || mode != config.ReleaseIntentAsk {
		t.Errorf("mode, err = %q, %v; want %q, nil", mode, err, config.ReleaseIntentAsk)
	}
}
