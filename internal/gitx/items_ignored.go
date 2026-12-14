package gitx

import (
	"fmt"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ItemsIgnored reports whether git ignores the item directory of the worktree.
// It runs: git check-ignore -q -- .sdlc-v2/items/x.md (0 = ignored, 1 = not, other = error).
func ItemsIgnored(worktreeRoot string) (bool, error) {
	probe := paths.DataDir + "/" + paths.ItemsSubdir + "/x.md"
	_, stderrText, exitCode, err := execx.RunAllowExit("git", []string{"check-ignore", "-q", "--", probe}, execx.Options{Dir: worktreeRoot})
	if err != nil {
		return false, fmt.Errorf("gitx: check-ignore %s: %w", probe, err)
	}
	switch exitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		if stderrText != "" {
			return false, fmt.Errorf("gitx: check-ignore %s: exit %d: %s", probe, exitCode, stderrText)
		}
		return false, fmt.Errorf("gitx: check-ignore %s: exit %d", probe, exitCode)
	}
}
