package tools

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// itemsInHeadTTL is the time that itemsInHead keeps its answer, or its error,
// for one repository root.
const itemsInHeadTTL = 10 * time.Second

// itemsInHeadTimeout is the time limit of one git process of itemsInHead.
// Seam for tests: a test that changes it calls no t.Parallel.
var itemsInHeadTimeout = 5 * time.Second

// itemsInHeadEntry is the stored answer of itemsInHead for one root.
type itemsInHeadEntry struct {
	at    time.Time
	names map[string]bool
	err   error
}

// itemsInHeadCache holds the answer of itemsInHead for each root. The mutex
// guards entries and is held while git runs, so parallel callers start one git
// process.
var itemsInHeadCache = struct {
	sync.Mutex
	entries map[string]itemsInHeadEntry
}{entries: map[string]itemsInHeadEntry{}}

// itemsInHead returns the item file names in the last commit of root. The map
// is shared between calls: a caller does not change it.
//
// A repository with no commit gives an empty map and no error. A failed git
// command, a root that is not a repository, a too large output and a timeout
// give an error. The answer, or the error, is stored for itemsInHeadTTL.
func itemsInHead(root string, now time.Time) (map[string]bool, error) {
	itemsInHeadCache.Lock()
	defer itemsInHeadCache.Unlock()

	if e, ok := itemsInHeadCache.entries[root]; ok && now.Sub(e.at) < itemsInHeadTTL {
		return e.names, e.err
	}
	names, err := queryItemsInHead(root)
	itemsInHeadCache.entries[root] = itemsInHeadEntry{at: now, names: names, err: err}
	return names, err
}

// queryItemsInHead runs git to list the item files of the last commit.
func queryItemsInHead(root string) (map[string]bool, error) {
	out, err := execx.Run("git", []string{
		"ls-tree", "-r", "-z", "--name-only", "HEAD", "--", itemsRelDir,
	}, execx.Options{Dir: root, MaxBytes: gitQueryMaxBytes, Timeout: itemsInHeadTimeout})
	if err != nil {
		if !hasNoCommit(root) {
			return nil, fmt.Errorf("git ls-tree: %w", err)
		}
		return map[string]bool{}, nil
	}
	names := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		name, ok := strings.CutPrefix(p, itemsRelDir+"/")
		if !ok || name == "" || strings.Contains(name, "/") {
			continue
		}
		names[name] = true
	}
	return names, nil
}

// hasNoCommit reports whether root is a repository whose HEAD names no
// commit. git rev-parse exits with 1 and prints nothing for that case. Any
// other result, such as exit code 128 for a root that is not a repository, is
// false.
func hasNoCommit(root string) bool {
	_, _, code, err := execx.RunAllowExit("git", []string{
		"rev-parse", "--verify", "--quiet", "HEAD",
	}, execx.Options{Dir: root, Timeout: itemsInHeadTimeout})
	return err == nil && code == 1
}

// groupInGit is true when the last commit holds every file of g. inHead is the
// answer of itemsInHead. A nil inHead holds no file.
func groupInGit(g items.Group, inHead map[string]bool) bool {
	if !inHead[items.FileName(g.Root.ID)] {
		return false
	}
	for _, r := range g.Repeats {
		if !inHead[items.FileName(r.ID)] {
			return false
		}
	}
	return true
}
