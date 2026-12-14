package gitx

import (
	"fmt"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// itemsIgnoredStderrMax is the number of characters of the git output that an
// error of ItemsIgnored copies.
const itemsIgnoredStderrMax = 300

// ItemsIgnored reports whether git ignores the item directory of the worktree.
// It runs git check-ignore -q on a file name in paths.ItemsRelDir: exit code 0
// is ignored, 1 is not ignored, and any other code is an error. The error text
// holds at most itemsIgnoredStderrMax characters of the git output.
func ItemsIgnored(worktreeRoot string) (bool, error) {
	probe := paths.ItemsRelDir + "/x.md"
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
		if cause := []rune(strings.TrimSpace(stderrText)); len(cause) > 0 {
			return false, fmt.Errorf("gitx: check-ignore %s: exit %d: %s", probe, exitCode, string(cause[:min(len(cause), itemsIgnoredStderrMax)]))
		}
		return false, fmt.Errorf("gitx: check-ignore %s: exit %d", probe, exitCode)
	}
}
