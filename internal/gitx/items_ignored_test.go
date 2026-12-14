package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	itemsBlockOld = "# >>> sdlc-v2 managed (do not edit) — selective ignores\n" +
		"*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n" +
		"# <<< sdlc-v2 managed\n"
	itemsBlockNew = "# >>> sdlc-v2 managed (do not edit) — selective ignores\n" +
		"*\n!.gitignore\n!config.toml\n!review-dimensions/\n!review-dimensions/**\n!items/\n!items/**\n" +
		"# <<< sdlc-v2 managed\n"
)

// newItemsRepo creates a git repo whose .sdlc-v2/.gitignore holds block.
func newItemsRepo(t *testing.T, block string) string {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	dataDir := filepath.Join(dir, ".sdlc-v2")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, ".gitignore"), []byte(block), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// checkIgnore runs git check-ignore for rel and reports whether git ignores it.
func checkIgnore(t *testing.T, dir, rel string) bool {
	t.Helper()
	cmd := exec.Command("git", "check-ignore", "-q", "--", rel)
	cmd.Dir = dir
	err := cmd.Run()
	if err == nil {
		return true
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false
	}
	t.Fatalf("git check-ignore %s: %v", rel, err)
	return false
}

func TestItemsIgnored_NewBlockIsNotIgnored(t *testing.T) {
	dir := newItemsRepo(t, itemsBlockNew)

	got, err := ItemsIgnored(dir)
	if err != nil {
		t.Fatalf("ItemsIgnored: %v", err)
	}
	if got {
		t.Error("ItemsIgnored = true with the new block, want false")
	}
	if checkIgnore(t, dir, ".sdlc-v2/items/x.md") {
		t.Error("git ignores .sdlc-v2/items/x.md with the new block")
	}
	if !checkIgnore(t, dir, ".sdlc-v2/runs/x.json") {
		t.Error("git does not ignore .sdlc-v2/runs/x.json with the new block")
	}
}

func TestItemsIgnored_OldBlockIsIgnored(t *testing.T) {
	dir := newItemsRepo(t, itemsBlockOld)

	got, err := ItemsIgnored(dir)
	if err != nil {
		t.Fatalf("ItemsIgnored: %v", err)
	}
	if !got {
		t.Error("ItemsIgnored = false with the old block, want true")
	}
}

func TestItemsIgnored_RootIgnoreFileHidesDirectory(t *testing.T) {
	dir := newItemsRepo(t, itemsBlockNew)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".sdlc-v2/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ItemsIgnored(dir)
	if err != nil {
		t.Fatalf("ItemsIgnored: %v", err)
	}
	if !got {
		t.Error("ItemsIgnored = false with a root ignore file that hides the directory, want true")
	}
}

func TestItemsIgnored_LongGitOutputIsCut(t *testing.T) {
	// git names the path of the broken .git file.
	long := strings.Repeat("long-name-", 15)
	dir := filepath.Join(t.TempDir(), long, long, long)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: missing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := ItemsIgnored(dir)
	if err == nil {
		t.Fatal("ItemsIgnored with a broken .git file returned no error")
	}
	_, cause, found := strings.Cut(err.Error(), "exit 128: ")
	if !found || len([]rune(cause)) != itemsIgnoredStderrMax {
		t.Errorf("the cause has %d characters, want %d: %q", len([]rune(cause)), itemsIgnoredStderrMax, err)
	}
}

func TestItemsIgnored_NoRepositoryIsError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))

	got, err := ItemsIgnored(dir)
	if err == nil {
		t.Fatal("ItemsIgnored outside a git repository returned no error")
	}
	if got {
		t.Error("ItemsIgnored = true together with an error, want false")
	}
	if !strings.Contains(err.Error(), "check-ignore") {
		t.Errorf("error = %q, want mention of check-ignore", err)
	}
}
