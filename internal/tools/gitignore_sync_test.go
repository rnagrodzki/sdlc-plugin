package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// gsBlock builds an sdlc block with the given lines in it.
func gsBlock(lines ...string) string {
	all := slices.Concat([]string{sdlcGitignoreBegin}, lines, []string{sdlcGitignoreEnd})
	return strings.Join(all, "\n") + "\n"
}

// gsOld is the block of the versions before the item files: no rule for items/.
var gsOld = gsBlock("*", "!.gitignore", "!config.toml", "!review-dimensions/", "!review-dimensions/**")

// gsNew is the block of this version.
var gsNew = gsBlock(sdlcGitignorePatterns...)

func gsRead(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, dataGitignoreRel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAddSdlcIgnoreRules(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"blank", "", ""},
		{"empty block", gsBlock(), gsNew},
		{"current", gsNew, gsNew},
		{"old block", gsOld, gsNew},
		{"lines of the user stay in place", "# mine\n\n\n" + gsOld + "\nnotes/\n", "# mine\n\n\n" + gsNew + "\nnotes/\n"},
		{"no last line end", strings.TrimSuffix(gsOld, "\n"), strings.TrimSuffix(gsNew, "\n")},
		{"CRLF", strings.ReplaceAll(gsOld, "\n", "\r\n"), strings.ReplaceAll(gsNew, "\n", "\r\n")},
		{"no block belongs to the user", "*\n!config.toml\n", "*\n!config.toml\n"},
		{
			"rules of a newer version stay",
			gsBlock("*", "!.gitignore", "!config.toml", "!reports/"),
			gsBlock(append(slices.Clone(sdlcGitignorePatterns), "!reports/")...),
		},
		{
			"a newer block with no missing rule does not change",
			gsBlock(append(slices.Clone(sdlcGitignorePatterns), "!reports/")...),
			gsBlock(append(slices.Clone(sdlcGitignorePatterns), "!reports/")...),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := addSdlcIgnoreRules(tc.in)
			if err != nil || got != tc.want {
				t.Fatalf("got %v\n%q\nwant\n%q", err, got, tc.want)
			}
			if again, err := addSdlcIgnoreRules(got); err != nil || again != got {
				t.Errorf("the second run changed the text: %v\n%q", err, again)
			}
		})
	}
}

func TestAddSdlcIgnoreRules_Refused(t *testing.T) {
	for name, in := range map[string]string{
		"no end line":    sdlcGitignoreBegin + "\n*\n",
		"no begin line":  "*\n" + sdlcGitignoreEnd + "\n",
		"two blocks":     gsOld + gsOld,
		"merge conflict": "<<<<<<< HEAD\n" + gsOld + "=======\n" + gsNew + ">>>>>>> main\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := addSdlcIgnoreRules(in); err == nil || got != in {
				t.Errorf("got %v, %q, want an error and the same text", err, got)
			}
		})
	}
}

// setup_init and SyncDataGitignore write the same file, so neither changes the
// result of the other.
func TestSyncDataGitignore_AgreesWithSetup(t *testing.T) {
	dir := t.TempDir()
	writeRepoFile(t, dir, dataGitignoreRel, gsOld)
	setup := func() string {
		action, err := ensureManagedBlock(filepath.Join(dir, dataGitignoreRel), sdlcGitignoreBegin, sdlcGitignoreEnd, sdlcGitignorePatterns, nil)
		if err != nil {
			t.Fatal(err)
		}
		return action
	}

	if changed, err := SyncDataGitignore(dir); err != nil || !changed {
		t.Fatalf("SyncDataGitignore = %v, %v, want a change", changed, err)
	}
	if got := setup(); got != "unchanged" {
		t.Errorf("setup after the update = %q, want unchanged", got)
	}
	if changed, err := SyncDataGitignore(dir); err != nil || changed {
		t.Errorf("SyncDataGitignore after setup = %v, %v, want no change", changed, err)
	}
}

func TestSyncDataGitignore_Files(t *testing.T) {
	t.Run("a missing file stays missing", func(t *testing.T) {
		dir := t.TempDir()
		if changed, err := SyncDataGitignore(dir); err != nil || changed {
			t.Errorf("= %v, %v, want no change", changed, err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("entries = %v, want none", entries)
		}
	})
	t.Run("the mode stays", func(t *testing.T) {
		dir := t.TempDir()
		writeRepoFile(t, dir, dataGitignoreRel, gsOld)
		file := filepath.Join(dir, dataGitignoreRel)
		if err := os.Chmod(file, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := SyncDataGitignore(dir); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
			t.Errorf("mode = %v, %v, want 0640", info.Mode(), err)
		}
	})
	t.Run("a symlink stays", func(t *testing.T) {
		dir := t.TempDir()
		writeRepoFile(t, dir, ".sdlc-v2/target", gsOld)
		if err := os.Symlink("target", filepath.Join(dir, dataGitignoreRel)); err != nil {
			t.Fatal(err)
		}
		if changed, err := SyncDataGitignore(dir); err == nil || changed {
			t.Errorf("= %v, %v, want an error", changed, err)
		}
		if got := gsRead(t, dir); got != gsOld {
			t.Errorf("the target changed: %q", got)
		}
	})
}

// ---------------------------------------------------------------------------
// commit_prepare and commit_apply with real git
// ---------------------------------------------------------------------------

// gsRepo is a repository of an older version: a committed ignore file with no rule
// for items/, and one new item file that git ignores.
func gsRepo(t *testing.T) string {
	t.Helper()
	dir := newCommitApplyRepo(t)
	writeRepoFile(t, dir, dataGitignoreRel, gsOld)
	runGit(t, dir, "add", dataGitignoreRel)
	runGit(t, dir, "commit", "-m", "old setup")
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
	return dir
}

func gsPrepare(t *testing.T, dir string) CommitPrepareOut {
	t.Helper()
	out, err := commitPrepare(dir, dir, CommitPrepareIn{SkipConfigCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCommitApplyIgnoreRule_OldRepository(t *testing.T) {
	dir := gsRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	want := []string{dataGitignoreRel, itemRelPath(ciNewID)}
	wantPaths(t, "code commit", commitPaths(t, dir, "HEAD~1"), []string{"initial.txt"})
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), want)
	wantPaths(t, "ItemPaths", out.ItemPaths, want)
	wantPaths(t, "SkippedTrackedPaths", out.SkippedTrackedPaths, nil)
	wantContains(t, "Summary", out.Summary, "Committed 1 item file(s) and .sdlc-v2/.gitignore in a separate commit")
	if out.Warnings != nil {
		t.Errorf("Warnings = %v, want none", out.Warnings)
	}
	if got := gitOutTrim(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("the tree should be clean, got %q", got)
	}

	// The next commit has nothing to update.
	writeRepoFile(t, dir, "initial.txt", "changed again")
	if out := mustApply(t, dir, CommitApplyIn{Message: "feat: more"}); out.ItemsSHA != "" {
		t.Errorf("itemsSha = %q, want no second item commit", out.ItemsSHA)
	}
}

// The session start updates the file before the commit. commit_prepare gives the
// route of commit_apply in both cases.
func TestCommitIgnoreRule_PrepareAndApplyAgree(t *testing.T) {
	for _, tc := range []struct {
		name   string
		synced bool
		tested []string // itemPaths of commit_prepare
	}{
		{"before the update", false, []string{dataGitignoreRel}},
		{"after the session start", true, []string{dataGitignoreRel, itemRelPath(ciNewID)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gsRepo(t)
			if tc.synced {
				if _, err := SyncDataGitignore(dir); err != nil {
					t.Fatal(err)
				}
			}
			before := gsRead(t, dir)

			prep := gsPrepare(t, dir)

			if len(prep.Errors) != 0 || !strings.Contains(prep.Next, "itemsOnly: true") {
				t.Errorf("errors = %v, next = %q, want the items only route", prep.Errors, prep.Next)
			}
			wantPaths(t, "ItemPaths of commit_prepare", prep.ItemPaths, tc.tested)
			wantPaths(t, "Unstaged.Files", prep.Unstaged.Files, nil)
			if got := gsRead(t, dir); got != before {
				t.Errorf("commit_prepare changed the ignore file: %q", got)
			}
			if !tc.synced {
				wantContains(t, "Warnings", strings.Join(prep.Warnings, "\n"), "commit_apply adds the missing rule to .sdlc-v2/.gitignore")
			}

			out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true})
			wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{dataGitignoreRel, itemRelPath(ciNewID)})
			if out.SHA != "" || out.Warnings != nil {
				t.Errorf("sha = %q, warnings = %v", out.SHA, out.Warnings)
			}
		})
	}
}

func TestCommitApplyIgnoreRule_OnlyTheIgnoreFile(t *testing.T) {
	dir := gsRepo(t)
	if err := os.RemoveAll(items.Dir(dir)); err != nil {
		t.Fatal(err)
	}

	out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true})

	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{dataGitignoreRel})
	wantContains(t, "Summary", out.Summary, "Committed .sdlc-v2/.gitignore in a separate commit")
	if got := gitOutTrim(t, dir, "log", "-1", "--format=%s"); got != ignoreRuleMessage {
		t.Errorf("message = %q, want %q", got, ignoreRuleMessage)
	}
}

// Setup wrote the file, and no commit holds it yet. The tools never add a file to
// git for the person, so the result names it.
func TestCommitApplyIgnoreRule_NewFile(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeRepoFile(t, dir, dataGitignoreRel, gsNew)
	writeRepoFile(t, dir, "initial.txt", "changed")
	wantPaths(t, "ItemPaths of commit_prepare", gsPrepare(t, dir).ItemPaths, nil)

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	if out.ItemsSHA != "" {
		t.Errorf("itemsSha = %q, want no item commit", out.ItemsSHA)
	}
	wantPaths(t, "SkippedUntrackedPaths", out.SkippedUntrackedPaths, []string{".sdlc-v2/"})
}

// An edit of the user in the same file is not a change of this tool.
func TestCommitApplyIgnoreRule_EditOfTheUser(t *testing.T) {
	dir := gsRepo(t)
	writeRepoFile(t, dir, dataGitignoreRel, gsOld+"!notes.md\n")
	writeRepoFile(t, dir, "initial.txt", "changed")

	if got := gsPrepare(t, dir); !slices.Contains(got.Unstaged.Files, dataGitignoreRel) || slices.Contains(got.ItemPaths, dataGitignoreRel) {
		t.Errorf("unstaged = %v, itemPaths = %v, want the file in unstaged only", got.Unstaged.Files, got.ItemPaths)
	}
	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{itemRelPath(ciNewID)})
	wantPaths(t, "SkippedTrackedPaths", out.SkippedTrackedPaths, []string{dataGitignoreRel})
	if got := gsRead(t, dir); got != gsNew+"!notes.md\n" {
		t.Errorf("file = %q, want the new rules and the line of the user", got)
	}
}

// The person decided on a staged file, so it goes into the code commit.
func TestCommitApplyIgnoreRule_StagedFile(t *testing.T) {
	dir := gsRepo(t)
	if _, err := SyncDataGitignore(dir); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", dataGitignoreRel)

	mustApply(t, dir, CommitApplyIn{Message: "chore: rules"})

	wantPaths(t, "code commit", commitPaths(t, dir, "HEAD~1"), []string{dataGitignoreRel})
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{itemRelPath(ciNewID)})
}

// The project ignores the whole data directory. git refuses to add the file, and
// that must not stop the commits.
func TestCommitApplyIgnoreRule_RootRuleIgnoresAll(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeRepoFile(t, dir, ".gitignore", ".sdlc-v2/\n")
	runGit(t, dir, "add", ".gitignore")
	runGit(t, dir, "commit", "-m", "ignore all")
	writeRepoFile(t, dir, dataGitignoreRel, gsOld)
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	if out.SHA == "" || out.ItemsSHA != "" {
		t.Errorf("sha = %q, itemsSha = %q, want the code commit only", out.SHA, out.ItemsSHA)
	}
	if len(out.Warnings) != 1 {
		t.Fatalf("Warnings = %v, want one", out.Warnings)
	}
	wantContains(t, "warning", out.Warnings[0], "To correct this, remove this ignore rule: .gitignore:1:.sdlc-v2/.")
}

func TestCommitApplyIgnoreRule_UpdateFails(t *testing.T) {
	dir := gsRepo(t)
	broken := sdlcGitignoreBegin + "\n*\n"
	writeRepoFile(t, dir, dataGitignoreRel, broken)
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	if out.SHA == "" || gsRead(t, dir) != broken {
		t.Errorf("sha = %q, file = %q, want the code commit and the same file", out.SHA, gsRead(t, dir))
	}
	wantContains(t, "Warnings", strings.Join(out.Warnings, "\n"), ".sdlc-v2/.gitignore was not updated: ", "one begin line and one end line")
}

// A rejected item commit leaves the file as it was before: changed and not staged,
// so the next call commits it.
func TestCommitApplyIgnoreRule_ItemCommitFails(t *testing.T) {
	dir := gsRepo(t)
	installHook(t, dir, "pre-commit", "exit 1")

	out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true})
	if out.ItemsSHA != "" || len(out.Warnings) != 1 {
		t.Fatalf("itemsSha = %q, warnings = %v, want a failed item commit", out.ItemsSHA, out.Warnings)
	}

	installHook(t, dir, "pre-commit", "exit 0")
	mustApply(t, dir, CommitApplyIn{ItemsOnly: true})
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{dataGitignoreRel, itemRelPath(ciNewID)})
}
