package tools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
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

// TestReleaseIntentReaders_Parity runs one set of .sdlc-v2/config.toml states
// through the three readers of [pr] releaseIntent: pr_prepare, pr_apply and
// ship_prepare. Each state must give the same class in all three tools.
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
// pr_apply tools with releaseIntent = "off" and asserts the rendered text:
// the releaseIntentMode line of pr_prepare and the ignored-fields warning of
// pr_apply. defaultPRRuntime is swapped for the stubbed runtime of the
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

	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, "feat/reg-release-intent-off")
	writeReleaseIntentConfig("[pr]\nreleaseIntent = \"off\"\n")(t, dir)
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
	want := `[pr] releaseIntent is "off": ignored releaseLevel, releaseSource. Send no release fields while it is "off", or set [pr] releaseIntent to "ask" in .sdlc-v2/config.toml to use them.`
	if !strings.Contains(text, want) {
		t.Errorf("pr_apply: no warning %q in:\n%s", want, text)
	}
}
