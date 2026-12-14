package tools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// Item ids of the item git tests.
const (
	igCommittedID = "20260101T000001Z-aaaaaa"
	igChangedID   = "20260101T000002Z-bbbbbb"
	igNewID       = "20260101T000003Z-cccccc"
)

var igNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

// newItemGitRepo returns a repository whose last commit holds a committed and
// a changed item file. It then changes one and adds a new item file.
func newItemGitRepo(t *testing.T) string {
	t.Helper()
	dir := newCommitApplyRepo(t)
	writeItemFile(t, dir, igCommittedID, items.KindDeferred, "k-committed", "committed text")
	writeItemFile(t, dir, igChangedID, items.KindDeferred, "k-changed", "old text")
	runGit(t, dir, "add", itemsRelDir)
	runGit(t, dir, "commit", "-m", "add items")
	writeItemFile(t, dir, igChangedID, items.KindDeferred, "k-changed", "changed text")
	writeItemFile(t, dir, igNewID, items.KindDeferred, "k-new", "new text")
	return dir
}

func igGroup(root string, repeats ...string) items.Group {
	g := items.Group{Root: items.Item{ID: root}}
	for _, r := range repeats {
		g.Repeats = append(g.Repeats, items.Item{ID: r})
	}
	return g
}

func TestItemsInHead_ValueOfEachGroup(t *testing.T) {
	dir := newItemGitRepo(t)
	inHead, err := itemsInHead(dir, igNow)
	if err != nil {
		t.Fatalf("itemsInHead: %v", err)
	}
	tests := []struct {
		name string
		g    items.Group
		want bool
	}{
		{"committed file", igGroup(igCommittedID), true},
		{"changed file that git holds", igGroup(igChangedID), true},
		{"new file", igGroup(igNewID), false},
		{"committed root with a new repeat", igGroup(igCommittedID, igNewID), false},
		{"committed root with a committed repeat", igGroup(igCommittedID, igChangedID), true},
		{"new root with a committed repeat", igGroup(igNewID, igCommittedID), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := groupInGit(tt.g, inHead); got != tt.want {
				t.Fatalf("groupInGit = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestItemsInHead_OnlyNamesOfItemDirectory(t *testing.T) {
	dir := newItemGitRepo(t)
	inHead, err := itemsInHead(dir, igNow)
	if err != nil {
		t.Fatalf("itemsInHead: %v", err)
	}
	if len(inHead) != 2 || !inHead[igCommittedID+".md"] || !inHead[igChangedID+".md"] {
		t.Fatalf("itemsInHead = %v, want the two committed item files", inHead)
	}
}

func TestItemsInHead_NoCommit(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	writeItemFile(t, dir, igNewID, items.KindDeferred, "k-new", "new text")

	inHead, err := itemsInHead(dir, igNow)
	if err != nil {
		t.Fatalf("itemsInHead: %v, want no error for a repository with no commit", err)
	}
	if len(inHead) != 0 {
		t.Fatalf("itemsInHead = %v, want an empty list", inHead)
	}
	if groupInGit(igGroup(igNewID), inHead) {
		t.Fatal("groupInGit = true, want false")
	}
}

func TestItemsInHead_NotARepository(t *testing.T) {
	inHead, err := itemsInHead(t.TempDir(), igNow)
	if err == nil {
		t.Fatal("itemsInHead: want an error for a directory that is not a repository")
	}
	if len(inHead) != 0 || groupInGit(igGroup(igCommittedID), inHead) {
		t.Fatalf("itemsInHead = %v, want no file in git", inHead)
	}
}

func TestItemsInHead_OutputOverCap(t *testing.T) {
	dir := newItemGitRepo(t)
	gitQueryMaxBytes = 1
	t.Cleanup(func() { gitQueryMaxBytes = 0 })

	inHead, err := itemsInHead(dir, igNow)
	if !errors.Is(err, execx.ErrOutputCap) {
		t.Fatalf("itemsInHead error = %v, want a wrap of execx.ErrOutputCap", err)
	}
	if groupInGit(igGroup(igCommittedID), inHead) {
		t.Fatal("groupInGit = true, want false")
	}
}

func TestItemsInHead_Timeout(t *testing.T) {
	dir := newItemGitRepo(t)
	itemsInHeadTimeout = time.Nanosecond
	t.Cleanup(func() { itemsInHeadTimeout = 5 * time.Second })

	inHead, err := itemsInHead(dir, igNow)
	if !errors.Is(err, execx.ErrTimeout) {
		t.Fatalf("itemsInHead error = %v, want a wrap of execx.ErrTimeout", err)
	}
	if groupInGit(igGroup(igCommittedID), inHead) {
		t.Fatal("groupInGit = true, want false")
	}
}

func TestItemsInHead_SecondCallStartsNoGit(t *testing.T) {
	dir := newItemGitRepo(t)
	first, err := itemsInHead(dir, igNow)
	if err != nil || !first[igCommittedID+".md"] {
		t.Fatalf("first call = %v, %v", first, err)
	}
	// With no .git directory a git process fails, so a stored answer proves
	// that the second call started none.
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}

	second, err := itemsInHead(dir, igNow.Add(itemsInHeadTTL-time.Second))
	if err != nil {
		t.Fatalf("second call: %v, want the stored answer", err)
	}
	if !second[igCommittedID+".md"] {
		t.Fatalf("second call = %v, want the stored answer", second)
	}

	if _, err := itemsInHead(dir, igNow.Add(itemsInHeadTTL)); err == nil {
		t.Fatal("call after the TTL: want a new git query, which fails with no .git directory")
	}
}

func TestItemsInHead_StoredErrorIsReturned(t *testing.T) {
	dir := t.TempDir()
	_, first := itemsInHead(dir, igNow)
	if first == nil {
		t.Fatal("first call: want an error")
	}
	initGitFixture(t, dir)

	_, second := itemsInHead(dir, igNow.Add(time.Second))
	if second == nil || second.Error() != first.Error() {
		t.Fatalf("second call error = %v, want the stored error %v", second, first)
	}
}
