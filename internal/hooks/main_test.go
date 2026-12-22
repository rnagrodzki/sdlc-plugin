package hooks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

// TestMain isolates every test in this package from whatever user-level
// config file (~/.sdlc/local.toml) happens to exist on the machine running
// the tests. Without this, a developer's or CI machine's real local config
// would be silently merged into every config.Read/ReadSection call this
// package's production code makes, making test results depend on who runs
// them. Pointing SDLC_USER_CONFIG at a path inside a fresh, empty temp
// directory makes config.UserConfigPath resolve to a file that does not
// exist, which ReadLocalLayers treats as an empty user layer — the same
// "no user config" case every test in this package expects by default.
func TestMain(m *testing.M) {
	// Tests can run inside a T3 Code thread; keep the run-state stamp off.
	os.Unsetenv(t3.EnvThreadID)

	dir, err := os.MkdirTemp("", "sdlc-user-config-")
	if err != nil {
		panic(err)
	}

	os.Setenv(config.UserConfigPathEnv, filepath.Join(dir, "local.toml"))

	// Claude Code sets CLAUDE_PLUGIN_ROOT for hooks. A developer running the
	// tests inside a session would otherwise steer plugin root resolution.
	os.Unsetenv("CLAUDE_PLUGIN_ROOT")

	code := m.Run()

	os.RemoveAll(dir)
	os.Exit(code)
}
