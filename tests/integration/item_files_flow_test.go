//go:build integration

// item_files_flow_test.go checks the item files of .sdlc-v2/items/ end to end.
// It starts the built server over stdio, in temporary clones of a local bare
// repository, so the test uses no network. Two branches write deferred items
// and one log entry each, commit_apply commits them, and both branches merge
// with no conflict. A second clone reads the 6 items, closes one, and the
// first clone sees the close after a pull.
package integration

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// itemsDir is the item directory from the root of a worktree.
	itemsDir = ".sdlc-v2/items"

	// newIgnoreFile and oldIgnoreFile are the content of .sdlc-v2/.gitignore
	// with and without the allow rule of the item directory.
	oldIgnoreFile = "*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n"
	newIgnoreFile = oldIgnoreFile + "!items/\n!items/**\n"

	// The fake private data that the test sends in the item text. No file in a
	// commit may hold any of the three.
	fakeToken = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	fakeEmail = "jane.doe@example.org"
	fakeHome  = "/Users/janedoe/projects/app"
)

// privateText is the text sent in each item. It holds the three fake values.
var privateText = "The call failed for " + fakeEmail + " with " + fakeToken + " in " + fakeHome + "/main.go"

// itemClone makes a clone of a bare remote for the test: a user for commits and
// no signing.
func itemClone(t *testing.T, remote, name string) string {
	t.Helper()
	dir := filepath.Join(realPath(t, t.TempDir()), name)
	runGit(t, filepath.Dir(dir), "clone", "-q", remote, dir)
	itemConfigGit(t, dir)
	return dir
}

func itemConfigGit(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "config", "user.email", "dev@clone.invalid")
	runGit(t, dir, "config", "user.name", "clone-dev")
	runGit(t, dir, "config", "commit.gpgsign", "false")
}

// itemRemote makes a bare remote with one commit on main. ignoreFile is the
// content of .sdlc-v2/.gitignore in that commit.
func itemRemote(t *testing.T, ignoreFile string) string {
	t.Helper()
	base := realPath(t, t.TempDir())
	remote := filepath.Join(base, "remote.git")
	runGit(t, base, "init", "-q", "--bare", "-b", "main", remote)

	seed := filepath.Join(base, "seed")
	runGit(t, base, "init", "-q", "-b", "main", seed)
	itemConfigGit(t, seed)
	mustWriteFile(t, filepath.Join(seed, ".sdlc-v2", ".gitignore"), ignoreFile)
	mustWriteFile(t, filepath.Join(seed, ".sdlc-v2", "config.toml"), ``)
	mustWriteFile(t, filepath.Join(seed, "README.md"), "seed\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "-q", "-m", "chore: seed")
	runGit(t, seed, "remote", "add", "origin", remote)
	runGit(t, seed, "push", "-q", "origin", "main")
	return remote
}

// callOK calls a tool and fails the test when the result is an error.
func callOK(t *testing.T, c *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	env := callTool(t, c, name, args)
	if !env.OK {
		t.Fatalf("%s %v: not ok: code=%s body=%s", name, args, env.Code, env.Body)
	}
	return env.Body
}

// bulletInt reads the number of the bullet "- <name>: <n>" in a rendered body.
func bulletInt(t *testing.T, body, name string) int {
	t.Helper()
	m := regexp.MustCompile(`(?m)^- ` + regexp.QuoteMeta(name) + `: (\d+)$`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no bullet %q in body:\n%s", name, body)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("bullet %q: %v", name, err)
	}
	return n
}

// addItems writes two deferred items and one log entry through the tools, then
// commits them. A code file goes in the code commit, so the item commit is the
// second one. prefix keeps the keys of the two branches apart.
func addItems(t *testing.T, c *mcp.ClientSession, dir, prefix string) {
	t.Helper()
	for _, n := range []string{"1", "2"} {
		callOK(t, c, "ship_state", map[string]any{
			"action": "deferred_add",
			"detail": map[string]any{
				"id":          prefix + "-item-" + n,
				"source":      "integration-test",
				"description": privateText + " (" + prefix + " " + n + ")",
			},
		})
	}
	callOK(t, c, "learnings_log", map[string]any{
		"action": "append",
		"entry":  "## 2026-12-14 — integration: " + prefix + " failure\n" + privateText,
	})

	mustWriteFile(t, filepath.Join(dir, prefix+".txt"), prefix+"\n")
	runGit(t, dir, "add", prefix+".txt")
	body := callOK(t, c, "commit_apply", map[string]any{"message": "feat: add " + prefix})
	if !strings.Contains(body, "- itemsSha: ") || strings.Contains(body, "- itemsSha: (none)") {
		t.Fatalf("commit_apply made no item commit:\n%s", body)
	}

	// The last commit holds the item files only: 3 files, each in the item directory.
	files := strings.Fields(runGit(t, dir, "show", "--name-only", "--format=", "HEAD"))
	if len(files) != 3 {
		t.Fatalf("item commit of %s holds %d files, want 3: %v", prefix, len(files), files)
	}
	for _, f := range files {
		if !strings.HasPrefix(f, itemsDir+"/") {
			t.Fatalf("item commit of %s holds %q, which is not an item file", prefix, f)
		}
	}
}

// assertNoPrivateText fails when a commit of any branch of dir holds one of the
// three fake values.
func assertNoPrivateText(t *testing.T, dir string) {
	t.Helper()
	history := runGit(t, dir, "log", "--all", "-p", "--format=%H%n%B")
	if !strings.Contains(history, itemsDir+"/") {
		t.Fatalf("the history of %s holds no item file, so the check proves nothing", dir)
	}
	for _, secret := range []string{fakeToken, fakeEmail, fakeHome, "janedoe"} {
		if strings.Contains(history, secret) {
			t.Fatalf("the history of %s holds %q", dir, secret)
		}
	}
}

func TestItemFiles_TwoBranches(t *testing.T) {
	remote := itemRemote(t, newIgnoreFile)

	first := itemClone(t, remote, "first")
	c1 := connectStdioClient(t, first)

	// Branch A and branch B each start from main.
	runGit(t, first, "checkout", "-q", "-b", "branch-a")
	addItems(t, c1, first, "a")
	runGit(t, first, "checkout", "-q", "main")
	runGit(t, first, "checkout", "-q", "-b", "branch-b")
	addItems(t, c1, first, "b")

	// Both merges give exit code 0: runGit fails the test on a conflict.
	runGit(t, first, "checkout", "-q", "main")
	runGit(t, first, "merge", "-q", "--no-ff", "-m", "merge a", "branch-a")
	runGit(t, first, "merge", "-q", "--no-ff", "-m", "merge b", "branch-b")
	if got := len(itemFiles(t, first)); got != 6 {
		t.Fatalf("first clone holds %d item files after the merges, want 6", got)
	}
	runGit(t, first, "push", "-q", "origin", "main")

	// The second clone lists all 6 items after the pull.
	second := itemClone(t, remote, "second")
	c2 := connectStdioClient(t, second)
	list := callOK(t, c2, "ship_state", map[string]any{"action": "deferred_list"})
	if got := bulletInt(t, list, "openCount"); got != 4 {
		t.Fatalf("second clone: openCount = %d, want 4\n%s", got, list)
	}
	read := callOK(t, c2, "learnings_log", map[string]any{"action": "read"})
	if got := bulletInt(t, read, "total"); got != 2 {
		t.Fatalf("second clone: total log entries = %d, want 2\n%s", got, read)
	}
	if got := len(itemFiles(t, second)); got != 6 {
		t.Fatalf("second clone holds %d item files, want 6", got)
	}

	// A close in the second clone deletes the files. The commit and the push carry it.
	resolve := callOK(t, c2, "ship_state", map[string]any{
		"action": "deferred_resolve",
		"detail": map[string]any{"id": "a-item-1"},
	})
	if !strings.Contains(resolve, "Item files deleted") {
		t.Fatalf("deferred_resolve did not delete the files:\n%s", resolve)
	}
	if got := len(itemFiles(t, second)); got != 5 {
		t.Fatalf("second clone holds %d item files after the close, want 5", got)
	}
	callOK(t, c2, "commit_apply", map[string]any{"itemsOnly": true, "itemsMessage": "chore(sdlc): close a-item-1"})
	runGit(t, second, "push", "-q", "origin", "main")

	// The first clone no longer lists the item after a pull.
	runGit(t, first, "pull", "-q", "--ff-only", "origin", "main")
	list = callOK(t, c1, "ship_state", map[string]any{"action": "deferred_list"})
	if got := bulletInt(t, list, "openCount"); got != 3 {
		t.Fatalf("first clone: openCount = %d after the pull, want 3\n%s", got, list)
	}
	if strings.Contains(list, "a-item-1") {
		t.Fatalf("first clone still lists the closed item:\n%s", list)
	}

	assertNoPrivateText(t, first)
	assertNoPrivateText(t, second)
	assertNoPrivateText(t, remote)
}

// itemFiles lists the item files of the working tree of dir.
func itemFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(itemsDir)))
	if err != nil {
		t.Fatalf("read item directory of %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestItemFiles_OldIgnoreFile(t *testing.T) {
	remote := itemRemote(t, oldIgnoreFile)
	dir := itemClone(t, remote, "old")
	c := connectStdioClient(t, dir)

	callOK(t, c, "ship_state", map[string]any{
		"action": "deferred_add",
		"detail": map[string]any{"id": "old-ignore", "description": "An item that git ignores"},
	})
	mustWriteFile(t, filepath.Join(dir, "README.md"), "changed\n")

	body := callOK(t, c, "commit_apply", map[string]any{"message": "docs: change readme"})

	// The code commit stays. The item commit does not exist.
	if got := runGit(t, dir, "log", "-1", "--format=%s"); got != "docs: change readme" {
		t.Fatalf("last commit = %q, want the code commit", got)
	}
	if !strings.Contains(body, "- itemsSha: (none)") {
		t.Fatalf("commit_apply made an item commit:\n%s", body)
	}
	if got := runGit(t, dir, "ls-files", itemsDir); got != "" {
		t.Fatalf("git tracks item files, want none: %q", got)
	}
	// The warning is the setup advice.
	if !strings.Contains(body, "Git ignores "+itemsDir) || !strings.Contains(body, "/sdlc:setup") {
		t.Fatalf("commit_apply gave no setup warning:\n%s", body)
	}
}
