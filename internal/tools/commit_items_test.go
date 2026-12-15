package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// Item ids of the commit tests.
const (
	ciNewID     = "20260101T000001Z-aaaaaa"
	ciChangedID = "20260101T000002Z-bbbbbb"
	ciDeletedID = "20260101T000003Z-cccccc"

	// ciToken is a fake access token that each copied git text must mask.
	ciToken = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"

	ciItemRetry = "Correct the cause, then call commit_apply with itemsOnly: true."
)

// ciAllPaths are the paths of one new, one changed and one deleted item file.
var ciAllPaths = []string{itemRelPath(ciNewID), itemRelPath(ciChangedID), itemRelPath(ciDeletedID)}

// changeItems commits two item files, then adds one, changes one and deletes
// one. The three changes are not staged.
func changeItems(t *testing.T, dir string) {
	t.Helper()
	writeItemFile(t, dir, ciChangedID, items.KindDeferred, "k-changed", "old text")
	writeItemFile(t, dir, ciDeletedID, items.KindLearning, "k-deleted", "closed text")
	runGit(t, dir, "add", itemsRelDir)
	runGit(t, dir, "commit", "-m", "add items")

	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k-new", "new text")
	writeItemFile(t, dir, ciChangedID, items.KindDeferred, "k-changed", "changed text")
	if err := os.Remove(filepath.Join(dir, itemRelPath(ciDeletedID))); err != nil {
		t.Fatal(err)
	}
}

// newItemChangeRepo is newCommitApplyRepo with the changes of changeItems.
func newItemChangeRepo(t *testing.T) string {
	t.Helper()
	dir := newCommitApplyRepo(t)
	changeItems(t, dir)
	return dir
}

// installHook writes a git hook of dir. The local hooks path wins over a hooks
// path in the git config of the host.
func installHook(t *testing.T, dir, name, script string) {
	t.Helper()
	hooks := filepath.Join(dir, ".git", "hooks")
	runGit(t, dir, "config", "core.hooksPath", hooks)
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// commitPaths returns the sorted paths that commit rev holds.
func commitPaths(t *testing.T, dir, rev string) []string {
	t.Helper()
	list := nonEmptyLines(gitOutTrim(t, dir, "show", "--name-only", "--no-renames", "--format=", rev))
	slices.Sort(list)
	return list
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	return gitOutTrim(t, dir, "rev-parse", "HEAD")
}

func mustApply(t *testing.T, dir string, in CommitApplyIn) CommitApplyOut {
	t.Helper()
	in.SkipConfigCheck = true
	out, err := commitApply(dir, dir, in)
	if err != nil {
		t.Fatalf("commitApply: %v", err)
	}
	return out
}

func wantPaths(t *testing.T, what string, got, want []string) {
	t.Helper()
	got = slices.Clone(got)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func wantContains(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s should contain %q, got %q", what, want, got)
		}
	}
}

// ---------------------------------------------------------------------------
// States of the result
// ---------------------------------------------------------------------------

func TestCommitApplyItems_CodeAndItems(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code", ItemsMessage: "chore(sdlc): add 1 deferred item"})

	if out.ItemsSHA != gitHead(t, dir) || out.SHA != gitOutTrim(t, dir, "rev-parse", "HEAD~1") {
		t.Errorf("sha = %q, itemsSha = %q: want the code commit first, then the item commit", out.SHA, out.ItemsSHA)
	}
	wantPaths(t, "code commit", commitPaths(t, dir, "HEAD~1"), []string{"initial.txt"})
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), ciAllPaths)
	wantPaths(t, "ItemPaths", out.ItemPaths, ciAllPaths)
	if got := gitOutTrim(t, dir, "log", "-2", "--format=%s"); got != "chore(sdlc): add 1 deferred item\nfeat: code" {
		t.Errorf("messages = %q", got)
	}
	if got := gitOutTrim(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("the tree should be clean, got %q", got)
	}
	if out.Warnings != nil {
		t.Errorf("Warnings = %v, want none", out.Warnings)
	}
	wantContains(t, "Summary", out.Summary, "Committed "+shortSHA(out.SHA)+" with 1 file(s)", "Committed 3 item file(s) in a separate commit "+shortSHA(out.ItemsSHA))
	wantContains(t, "Next", out.Next, "Report the itemsSha above too.")
}

func TestCommitApplyItems_CodeOnly(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "unchanged")
	runGit(t, dir, "add", itemsRelDir)
	runGit(t, dir, "commit", "-m", "add item")
	before := gitHead(t, dir)
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	if out.SHA != gitHead(t, dir) || gitOutTrim(t, dir, "rev-parse", "HEAD~1") != before {
		t.Errorf("want exactly one new commit, sha = %q", out.SHA)
	}
	if out.ItemsSHA != "" || out.ItemPaths == nil || len(out.ItemPaths) != 0 {
		t.Errorf("itemsSha = %q, itemPaths = %#v, want no item commit and a non-nil empty list", out.ItemsSHA, out.ItemPaths)
	}
	if out.Next != commitApplyNext(commitScope{}) {
		t.Errorf("Next = %q, want the text of a commit with no item files", out.Next)
	}
}

func TestCommitApplyItems_ItemsOnlyState(t *testing.T) {
	// No code change: a message is sent, and the item commit still runs.
	dir := newItemChangeRepo(t)
	before := gitHead(t, dir)
	writeRepoFile(t, dir, "stray.txt", "stray")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: no code"})

	if out.SHA != "" || out.ItemsSHA != gitHead(t, dir) || gitOutTrim(t, dir, "rev-parse", "HEAD~1") != before {
		t.Errorf("sha = %q, itemsSha = %q, want one item commit only", out.SHA, out.ItemsSHA)
	}
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), ciAllPaths)
	if got := gitOutTrim(t, dir, "log", "-1", "--format=%s"); got != defaultItemsMessage {
		t.Errorf("message = %q, want %q", got, defaultItemsMessage)
	}
	wantContains(t, "Summary", out.Summary, "No code commit was made.", "Committed 3 item file(s)")
	// The untracked code file was probably the target of message.
	wantContains(t, "Next", out.Next, "message was not used", "stray.txt", "git add")
}

func TestCommitApplyItems_CodeCommitFails(t *testing.T) {
	dir := newItemChangeRepo(t)
	runGit(t, dir, "add", "-A", itemsRelDir) // staged as new, changed and deleted
	// A file that the check refuses leaves the index before the code commit too.
	writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "not an item")
	runGit(t, dir, "add", itemsRelDir+"/notes.txt")
	writeRepoFile(t, dir, "initial.txt", "changed")
	runGit(t, dir, "add", "initial.txt")
	statusBefore, headBefore := gitOutTrim(t, dir, "status", "--porcelain"), gitHead(t, dir)
	installHook(t, dir, "pre-commit", "echo code hook says no >&2; exit 1")

	_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: code", SkipConfigCheck: true})

	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("error = %#v, want an InfraError", err)
	}
	wantContains(t, "Msg", ie.Msg, "git commit:", "code hook says no")
	if strings.Contains(ie.Msg, "not staged now") || strings.Contains(ie.Suggestion, "item files") {
		t.Errorf("the restore worked, so the error must not name item files: %q / %q", ie.Msg, ie.Suggestion)
	}
	if got := gitHead(t, dir); got != headBefore {
		t.Errorf("HEAD moved to %s", got)
	}
	if got := gitOutTrim(t, dir, "status", "--porcelain"); got != statusBefore {
		t.Errorf("status after the failure:\n%s\nwant:\n%s", got, statusBefore)
	}
}

func TestCommitApplyItems_ItemCommitFails(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")
	installHook(t, dir, "commit-msg", `if grep -q 'chore(sdlc)' "$1"; then echo "item hook says no `+ciToken+`" >&2; exit 1; fi`)
	calls := stubPushBestEffort(t, true, "")

	// A message at the limit must not push the cause out of the warning.
	long := defaultItemsMessage + " " + strings.Repeat("x", itemsMessageMax-len(defaultItemsMessage)-1)
	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code", ItemsMessage: long, Push: true})

	if out.SHA != gitHead(t, dir) || out.ItemsSHA != "" || len(out.ItemPaths) != 0 {
		t.Errorf("sha = %q, itemsSha = %q, itemPaths = %v: want the code commit only", out.SHA, out.ItemsSHA, out.ItemPaths)
	}
	wantPaths(t, "code commit", commitPaths(t, dir, "HEAD"), []string{"initial.txt"})
	if len(out.Warnings) != 1 {
		t.Fatalf("Warnings = %v, want one", out.Warnings)
	}
	wantContains(t, "warning", out.Warnings[0], "item hook says no", "The code commit stays. Correct the cause, then call commit_apply with itemsOnly: true and the same itemsMessage.")
	if strings.Contains(out.Warnings[0], ciToken) {
		t.Errorf("the warning holds the token: %q", out.Warnings[0])
	}
	if strings.Contains(out.Warnings[0], "xxx") {
		t.Errorf("the warning holds the item message: %q", out.Warnings[0])
	}
	wantContains(t, "Summary", out.Summary, "NOT committed: 3 item file(s).")
	wantContains(t, "Next", out.Next, "itemsOnly: true")
	if strings.Contains(out.Next, "nothing was left out") {
		t.Errorf("Next claims that nothing was left out: %q", out.Next)
	}
	if len(*calls) != 1 {
		t.Errorf("push ran %d times, want 1 for the code commit", len(*calls))
	}

	if err := os.Remove(filepath.Join(dir, ".git", "hooks", "commit-msg")); err != nil {
		t.Fatal(err)
	}
	out = mustApply(t, dir, CommitApplyIn{ItemsOnly: true})
	if out.ItemsSHA != gitHead(t, dir) {
		t.Errorf("itemsSha = %q, want HEAD", out.ItemsSHA)
	}
	wantPaths(t, "item commit of the next call", commitPaths(t, dir, "HEAD"), ciAllPaths)
}

// The commit command works and the id cannot be read: the result must not say
// that the item files are not committed.
func TestCommitApplyItems_ItemCommitIDUnknown(t *testing.T) {
	dir := newItemChangeRepo(t)
	before := gitHead(t, dir)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = rev-parse ] && [ \"$2\" = HEAD ]; then echo no head >&2; exit 1; fi\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+oldPath)

	out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true})

	t.Setenv("PATH", oldPath)
	if gitHead(t, dir) == before {
		t.Fatal("setup: the item commit did not land")
	}
	if out.ItemsSHA != "" || len(out.ItemPaths) != 0 || len(out.Warnings) != 1 {
		t.Fatalf("itemsSha = %q, itemPaths = %v, warnings = %v, want one warning only", out.ItemsSHA, out.ItemPaths, out.Warnings)
	}
	wantContains(t, "warning", out.Warnings[0], "may already have landed", "no head", "Run git log -1 to check, then call commit_apply with itemsOnly: true")
	if out.Next != itemsUnknownNext {
		t.Errorf("Next = %q, want %q", out.Next, itemsUnknownNext)
	}
}

// TestCommitApplyOut_Texts pins the full Next and Summary of each state.
func TestCommitApplyOut_Texts(t *testing.T) {
	const (
		code     = "Commit created and nothing was left out. Report the sha above as the committed change."
		codeWarn = "Commit created. Report the sha above as the committed change."
		noCode   = "No code commit was made and message was not used: no code change was staged or tracked."
		item     = "Item commit created. Report the itemsSha above too."
		failed   = "The item files are NOT committed, and warnings names the cause. Correct the cause, then call commit_apply with itemsOnly: true."
		unknown  = "The item commit may already have landed. Run git log -1 to check, then call commit_apply with itemsOnly: true: it commits only the item files that are still not committed."
		read     = "Read warnings: they are about the item files."
		sha      = "1111111111111111111111111111111111111111"
		itemsSHA = "2222222222222222222222222222222222222222"

		sumCode   = "Committed 1111111 with 2 file(s). No untracked paths were left out."
		sumNoCode = "No code commit was made. No untracked paths were left out."
		sumItem   = " Committed 3 item file(s) in a separate commit 2222222."
		sumFailed = " NOT committed: 3 item file(s)."
	)
	landed := itemsResult{what: "3 item file(s)", sha: itemsSHA}
	landedWarn := itemsResult{what: "3 item file(s)", sha: itemsSHA, warnings: []string{"w"}}
	for _, tc := range []struct {
		name        string
		itemsOnly   bool
		sha         string
		r           itemsResult
		next, summa string
	}{
		{"code only", false, sha, itemsResult{}, code, sumCode},
		{"code, item warning", false, sha, itemsResult{warnings: []string{"w"}}, codeWarn + " " + read, sumCode},
		{"code, itemsMessage not used", false, sha, itemsResult{unused: "u"}, code, sumCode},
		{"code and items", false, sha, landed, code + " " + item, sumCode + sumItem},
		{"code and items, item warning", false, sha, landedWarn, codeWarn + " " + item + " " + read, sumCode + sumItem},
		{"code, item commit failed", false, sha, itemsResult{what: "3 item file(s)", failed: true, warnings: []string{"w"}}, codeWarn + " " + failed, sumCode + sumFailed},
		{"code, item commit id unknown", false, sha, itemsResult{what: "3 item file(s)", unknown: true, warnings: []string{"w"}}, codeWarn + " " + unknown,
			sumCode + " The commit of 3 item file(s) may already have landed: its id cannot be read."},
		{"items only state with a message", false, "", landed, noCode + " " + item, sumNoCode + sumItem},
		{"itemsOnly", true, "", landed, "Item commit created. Report the itemsSha above as the committed change. Code changes stay as they were.", sumNoCode + sumItem},
		{"itemsOnly, no change", true, "", itemsResult{}, "No item file changed. Continue.", sumNoCode},
		{"itemsOnly, failed", true, "", itemsResult{what: "3 item file(s)", failed: true, warnings: []string{"w"}}, failed, sumNoCode + sumFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := commitApplyOut(tc.itemsOnly, tc.sha, 2, tc.r, commitScope{})
			if out.Next != tc.next {
				t.Errorf("Next =\n%q, want\n%q", out.Next, tc.next)
			}
			if out.Summary != tc.summa {
				t.Errorf("Summary =\n%q, want\n%q", out.Summary, tc.summa)
			}
		})
	}
}

// The limits and the default message are literals in the field tags, because a
// struct tag cannot read a constant.
func TestCommitApplyIn_TagsNameTheConstants(t *testing.T) {
	field, ok := reflect.TypeOf(CommitApplyIn{}).FieldByName("ItemsMessage")
	if !ok {
		t.Fatal("CommitApplyIn has no field ItemsMessage")
	}
	wantContains(t, "description of itemsMessage", field.Tag.Get("jsonschema_description"),
		fmt.Sprintf("at most %d characters", itemsMessageMax), "Absent or blank: "+defaultItemsMessage+".")
}

// ---------------------------------------------------------------------------
// Staged files and itemsOnly
// ---------------------------------------------------------------------------

func TestCommitApplyItems_StagedItemGoesIntoItemCommit(t *testing.T) {
	dir := newItemChangeRepo(t)
	runGit(t, dir, "add", "-A", itemsRelDir)
	// Staged as new and then deleted: no commit holds it.
	gone := "20260101T000009Z-dddddd"
	writeItemFile(t, dir, gone, items.KindDeferred, "k-gone", "gone")
	runGit(t, dir, "add", itemRelPath(gone))
	if err := os.Remove(filepath.Join(dir, itemRelPath(gone))); err != nil {
		t.Fatal(err)
	}
	// Staged, but the check refuses it: in no commit.
	writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "not an item")
	runGit(t, dir, "add", itemsRelDir+"/notes.txt")
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: code"})

	wantPaths(t, "code commit", commitPaths(t, dir, "HEAD~1"), []string{"initial.txt"})
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), ciAllPaths)
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "notes.txt") {
		t.Errorf("Warnings = %v, want one that names notes.txt", out.Warnings)
	}
	wantContains(t, "Next", out.Next, "Read warnings")
}

func TestCommitApplyItems_ItemsOnlyLeavesCode(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, "initial.txt", "staged")
	runGit(t, dir, "add", "initial.txt")
	writeRepoFile(t, dir, "keep.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true, Message: " \n"}) // blanks count as absent

	if out.SHA != "" || out.ItemsSHA != gitHead(t, dir) {
		t.Errorf("sha = %q, itemsSha = %q, want the item commit only", out.SHA, out.ItemsSHA)
	}
	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), ciAllPaths)
	if got := gitOutTrim(t, dir, "diff", "--cached", "--name-only"); got != "initial.txt" {
		t.Errorf("staged = %q, want initial.txt", got)
	}
	if got := gitOutTrim(t, dir, "diff", "--name-only"); got != "keep.txt" {
		t.Errorf("changed = %q, want keep.txt", got)
	}
}

// An open conflict in an item file must reach git: a reset would drop it and
// the code commit would end the merge with one side of the file.
func TestCommitApplyItems_ConflictStaysOpen(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeItemFile(t, dir, ciChangedID, items.KindDeferred, "k", "base")
	runGit(t, dir, "add", itemsRelDir)
	runGit(t, dir, "commit", "-m", "base item")
	runGit(t, dir, "checkout", "-q", "-b", "other")
	writeItemFile(t, dir, ciChangedID, items.KindDeferred, "k", "theirs")
	runGit(t, dir, "commit", "-am", "theirs")
	runGit(t, dir, "checkout", "-q", "main")
	writeItemFile(t, dir, ciChangedID, items.KindDeferred, "k", "ours")
	runGit(t, dir, "commit", "-am", "ours")
	merge := exec.Command("git", "merge", "other")
	merge.Dir = dir
	if out, err := merge.CombinedOutput(); err == nil {
		t.Fatalf("the merge has no conflict: %s", out)
	}

	_, err := commitApply(dir, dir, CommitApplyIn{Message: "merge", SkipConfigCheck: true})

	if err == nil {
		t.Fatal("want an error while a conflict is open")
	}
	if got := gitOutTrim(t, dir, "diff", "--name-only", "--diff-filter=U"); got != itemRelPath(ciChangedID) {
		t.Errorf("unmerged files = %q, want the item file", got)
	}
	changed, warnings, err := itemChanges(dir)
	if err != nil || len(changed) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "open merge conflict") {
		t.Errorf("itemChanges = %v, %v, %v, want one conflict warning only", changed, warnings, err)
	}
}

// ---------------------------------------------------------------------------
// Error table
// ---------------------------------------------------------------------------

func TestCommitApplyItems_RefusedInput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		in         CommitApplyIn
		wantDomain bool
		wantSugg   string
	}{
		{"itemsOnly with message", CommitApplyIn{ItemsOnly: true, Message: "feat: x"}, true,
			"Send message for a code commit, or itemsOnly: true for item files only."},
		{"itemsMessage over the limit", CommitApplyIn{Message: "feat: x", ItemsMessage: strings.Repeat("é", itemsMessageMax+1)}, true,
			"itemsMessage has 2001 characters, the limit is 2000."},
		{"empty message", CommitApplyIn{}, false, "or send itemsOnly: true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newItemChangeRepo(t)
			runGit(t, dir, "add", "-A", itemsRelDir)
			statusBefore, headBefore := gitOutTrim(t, dir, "status", "--porcelain"), gitHead(t, dir)

			tc.in.SkipConfigCheck = true
			_, err := commitApply(dir, dir, tc.in)

			var domain *mcpserver.DomainError
			var data *mcpserver.DataError
			switch {
			case tc.wantDomain && errors.As(err, &domain):
				wantContains(t, "Suggestion", domain.Suggestion, tc.wantSugg)
			case !tc.wantDomain && errors.As(err, &data):
				wantContains(t, "Suggestion", data.Suggestion, tc.wantSugg)
			default:
				t.Fatalf("error = %#v, wantDomain %v", err, tc.wantDomain)
			}
			if gitHead(t, dir) != headBefore || gitOutTrim(t, dir, "status", "--porcelain") != statusBefore {
				t.Error("a refused input changed the repository")
			}
		})
	}
}

func TestCommitApplyItems_ItemsMessage(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"at the limit, characters and not bytes", strings.Repeat("é", itemsMessageMax), strings.Repeat("é", itemsMessageMax)},
		{"blanks only", " \n\t", defaultItemsMessage},
		{"blanks over the limit", strings.Repeat(" ", itemsMessageMax+1), defaultItemsMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newItemChangeRepo(t)
			mustApply(t, dir, CommitApplyIn{ItemsOnly: true, ItemsMessage: tc.in})
			if got := gitOutTrim(t, dir, "log", "-1", "--format=%B"); got != tc.want {
				t.Errorf("message has %d bytes, want %d", len(got), len(tc.want))
			}
		})
	}
}

func TestCommitApplyItems_NoItemChange(t *testing.T) {
	t.Run("no code change", func(t *testing.T) {
		dir := newCommitApplyRepo(t)
		_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: x", SkipConfigCheck: true})
		var de *mcpserver.DataError
		if !errors.As(err, &de) || !strings.Contains(de.Msg, "nothing to commit") {
			t.Errorf("error = %#v, want the DataError nothing to commit", err)
		}
	})
	t.Run("only a refused file", func(t *testing.T) {
		dir := newCommitApplyRepo(t)
		writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "not an item")
		_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: x", SkipConfigCheck: true})
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Fatalf("error = %#v, want a DataError", err)
		}
		wantContains(t, "Msg", de.Msg, "nothing to commit", "notes.txt")
	})
	t.Run("itemsOnly", func(t *testing.T) {
		dir := newCommitApplyRepo(t)
		calls := stubPushBestEffort(t, true, "")
		before := gitHead(t, dir)
		out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true, Push: true})
		if out.SHA != "" || out.ItemsSHA != "" || gitHead(t, dir) != before {
			t.Errorf("sha = %q, itemsSha = %q, want no commit", out.SHA, out.ItemsSHA)
		}
		if out.Next != "No item file changed. Continue." {
			t.Errorf("Next = %q", out.Next)
		}
		if len(*calls) != 0 || out.Pushed {
			t.Errorf("push ran %d times with no commit", len(*calls))
		}
	})
	t.Run("itemsMessage not used", func(t *testing.T) {
		dir := newCommitApplyRepo(t)
		writeRepoFile(t, dir, "initial.txt", "changed")
		out := mustApply(t, dir, CommitApplyIn{Message: "feat: x", ItemsMessage: "chore(sdlc): x"})
		if !slices.Equal(out.Warnings, []string{"itemsMessage was not used: no item file changed."}) {
			t.Errorf("Warnings = %v", out.Warnings)
		}
	})
}

func TestCommitApplyItems_ItemQueryFails(t *testing.T) {
	apply := func(t *testing.T, dir, wantMsg, wantSugg string) {
		t.Helper()
		runGit(t, dir, "add", "-A", itemsRelDir)
		writeRepoFile(t, dir, "initial.txt", "changed")
		statusBefore, headBefore := gitOutTrim(t, dir, "status", "--porcelain"), gitHead(t, dir)
		lock := filepath.Join(dir, ".git", "index.lock")
		if wantMsg == "git reset" {
			writeFile(t, lock, "")
		}

		_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: x", SkipConfigCheck: true})

		_ = os.Remove(lock)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("error = %#v, want an InfraError", err)
		}
		wantContains(t, "Msg", ie.Msg, wantMsg)
		if ie.Suggestion != wantSugg {
			t.Errorf("Suggestion = %q, want %q", ie.Suggestion, wantSugg)
		}
		if strings.Contains(ie.Msg, ciToken) {
			t.Errorf("the error holds the token: %q", ie.Msg)
		}
		if gitHead(t, dir) != headBefore || gitOutTrim(t, dir, "status", "--porcelain") != statusBefore {
			t.Error("the failed call changed the repository")
		}
	}

	t.Run("step 2, output over the limit", func(t *testing.T) {
		dir := newItemChangeRepo(t)
		gitQueryMaxBytes = 1
		t.Cleanup(func() { gitQueryMaxBytes = 0 })
		apply(t, dir, "git status", gitCapCause+"Remove each file that is not an item file from .sdlc-v2/items, then call commit_apply again.")
	})
	t.Run("step 3, locked index", func(t *testing.T) {
		// git names the path of the lock, so a token in the folder name reaches the text.
		dir := filepath.Join(t.TempDir(), ciToken)
		if err := os.Rename(newItemChangeRepo(t), dir); err != nil {
			t.Fatal(err)
		}
		apply(t, dir, "git reset", "Run git status, correct the named cause, then call commit_apply again.")
	})
}

// The item query runs after the reset of step 3, so its error must put the
// staged item files back.
func TestCommitApplyItems_ItemQueryFailsAfterReset(t *testing.T) {
	dir := newItemChangeRepo(t)
	runGit(t, dir, "add", "-A", itemsRelDir)
	statusBefore, headBefore := gitOutTrim(t, dir, "status", "--porcelain"), gitHead(t, dir)
	stagedAtQuery := "not called"
	itemChangesFunc = func(root string) ([]string, []string, error) {
		stagedAtQuery = gitOutTrim(t, root, "diff", "--cached", "--name-only")
		return nil, nil, errors.New("git status: broken " + ciToken)
	}
	t.Cleanup(func() { itemChangesFunc = itemChanges })

	_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: x", SkipConfigCheck: true})

	if stagedAtQuery != "" {
		t.Errorf("staged at the query = %q, want nothing", stagedAtQuery)
	}
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("error = %#v, want an InfraError", err)
	}
	if want := "item files in .sdlc-v2/items: git status: broken [token:REDACTED]"; ie.Msg != want {
		t.Errorf("Msg = %q, want %q", ie.Msg, want)
	}
	if want := "Run git status, correct the named cause, then call commit_apply again."; ie.Suggestion != want {
		t.Errorf("Suggestion = %q, want %q", ie.Suggestion, want)
	}
	if gitHead(t, dir) != headBefore || gitOutTrim(t, dir, "status", "--porcelain") != statusBefore {
		t.Error("the failed call changed the repository")
	}
}

func TestRestoreItems(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	restore := []string{itemRelPath(ciNewID)}
	const recovery = "Run git add on these item files: " + itemsRelDir + "/" + ciNewID + ".md."

	t.Run("nothing to restore", func(t *testing.T) {
		applyErr := errors.New("cause")
		if got := restoreItems(missing, nil, applyErr); got != applyErr {
			t.Errorf("error = %v, want the error of the caller", got)
		}
	})
	t.Run("DataError", func(t *testing.T) {
		err := restoreItems(missing, restore, &mcpserver.DataError{Msg: "nothing to commit", Suggestion: "Add files."})
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Fatalf("error = %#v, want a DataError", err)
		}
		wantContains(t, "Msg", de.Msg, "nothing to commit", "are not staged now: "+restore[0])
		if want := "Add files. " + recovery; de.Suggestion != want {
			t.Errorf("Suggestion = %q, want %q", de.Suggestion, want)
		}
	})
	t.Run("other error", func(t *testing.T) {
		applyErr := errors.New("cause")
		err := restoreItems(missing, restore, applyErr)
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) || !errors.Is(err, applyErr) {
			t.Fatalf("error = %#v, want an InfraError with the cause", err)
		}
		wantContains(t, "Msg", ie.Msg, "cause", "are not staged now: "+restore[0])
		wantContains(t, "Suggestion", ie.Suggestion, "Run git status", recovery, "call commit_apply again")
	})
}

func TestCommitApplyItems_RestoreFails(t *testing.T) {
	dir := newItemChangeRepo(t)
	runGit(t, dir, "add", "-A", itemsRelDir)
	writeRepoFile(t, dir, "initial.txt", "changed")
	installHook(t, dir, "pre-commit", "touch .git/index.lock; echo code hook says no >&2; exit 1")

	_, err := commitApply(dir, dir, CommitApplyIn{Message: "feat: x", SkipConfigCheck: true})

	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("error = %#v, want an InfraError", err)
	}
	wantContains(t, "Msg", ie.Msg, append([]string{"code hook says no", "are not staged now", "git add"}, ciAllPaths...)...)
	wantContains(t, "Suggestion", ie.Suggestion, append([]string{"a failing commit hook", "Run git add on these item files: "}, ciAllPaths...)...)
}

func TestCommitApplyItems_StageFails(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")
	installHook(t, dir, "post-commit", "touch .git/index.lock")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: x"})

	if out.SHA != gitHead(t, dir) || out.ItemsSHA != "" {
		t.Errorf("sha = %q, itemsSha = %q, want the code commit only", out.SHA, out.ItemsSHA)
	}
	if len(out.Warnings) != 1 {
		t.Fatalf("Warnings = %v, want one", out.Warnings)
	}
	wantContains(t, "warning", out.Warnings[0], "git add", "index.lock", "The code commit stays. "+ciItemRetry)
}

func TestCommitApplyItems_IgnoreCheckFails(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")
	orig := itemsIgnoredFunc
	itemsIgnoredFunc = func(string) (bool, error) { return false, errors.New("exit 128: token " + ciToken) }
	t.Cleanup(func() { itemsIgnoredFunc = orig })

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: x"})

	if out.SHA == "" || out.ItemsSHA == "" {
		t.Errorf("sha = %q, itemsSha = %q, want both commits", out.SHA, out.ItemsSHA)
	}
	if len(out.Warnings) != 1 {
		t.Fatalf("Warnings = %v, want one", out.Warnings)
	}
	wantContains(t, "warning", out.Warnings[0],
		"The ignore check of .sdlc-v2/items failed: exit 128", "Run git status, then correct the cause.")
	if strings.Contains(out.Warnings[0], ciToken) {
		t.Errorf("the warning holds the token: %q", out.Warnings[0])
	}
}

func TestItemsIgnoredWarning_DirectoryNotReadable(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, items.Dir(dir), "a file, not a directory")

	got := itemsIgnoredWarning(dir)

	wantContains(t, "warning", got, "The item directory .sdlc-v2/items cannot be read: ", itemsAccessRecovery)
}

func TestCommitApplyItems_DirectoryIgnored(t *testing.T) {
	dir := newCommitApplyRepo(t)
	// No sdlc block: the file belongs to the user, and the tool does not edit it.
	writeRepoFile(t, dir, paths.DataDir+"/.gitignore", "*\n")
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
	writeRepoFile(t, dir, "initial.txt", "changed")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: x"})

	if out.SHA != gitHead(t, dir) || out.ItemsSHA != "" {
		t.Errorf("sha = %q, itemsSha = %q, want the code commit only", out.SHA, out.ItemsSHA)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "To correct this, run /sdlc:setup: .sdlc-v2/.gitignore has no sdlc block.") {
		t.Errorf("Warnings = %v, want the setup advice", out.Warnings)
	}
	if got := gsRead(t, dir); got != "*\n" {
		t.Errorf("the ignore file of the user changed: %q", got)
	}
}

// ---------------------------------------------------------------------------
// Push, skipped lists, rendered output
// ---------------------------------------------------------------------------

func TestCommitApplyItems_OnePush(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   CommitApplyIn
	}{
		{"both commits", CommitApplyIn{Message: "feat: x", Push: true}},
		{"itemsOnly", CommitApplyIn{ItemsOnly: true, Push: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newItemChangeRepo(t)
			writeRepoFile(t, dir, "initial.txt", "changed")
			var heads []string
			orig := pushBestEffort
			pushBestEffort = func(string) (bool, string) {
				heads = append(heads, gitHead(t, dir))
				return true, ""
			}
			t.Cleanup(func() { pushBestEffort = orig })

			out := mustApply(t, dir, tc.in)

			if !slices.Equal(heads, []string{out.ItemsSHA}) || !out.Pushed {
				t.Errorf("pushed heads = %v, pushed = %v, want one push of the item commit %s", heads, out.Pushed, out.ItemsSHA)
			}
		})
	}
}

func TestCommitApplyItems_SkippedListsHoldNoItemFile(t *testing.T) {
	dir := newItemChangeRepo(t)
	writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "not an item")
	writeRepoFile(t, dir, "initial.txt", "changed")
	writeRepoFile(t, dir, "stray.txt", "stray")

	out := mustApply(t, dir, CommitApplyIn{Message: "feat: x"})

	wantPaths(t, "SkippedUntrackedPaths", out.SkippedUntrackedPaths, []string{"stray.txt"})
	wantPaths(t, "SkippedTrackedPaths", out.SkippedTrackedPaths, nil)

	// A wholly untracked data folder that holds item files only is not listed.
	dir = newCommitApplyRepo(t)
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
	writeRepoFile(t, dir, "initial.txt", "changed")
	out = mustApply(t, dir, CommitApplyIn{Message: "feat: x"})
	wantPaths(t, "SkippedUntrackedPaths", out.SkippedUntrackedPaths, nil)
}

func TestCommitApplyItems_RenderedNone(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")
	t.Chdir(dir)
	wantContains(t, "output of a code commit", callRegisteredCommitApply(t, "feat: x"), "- itemsSha: (none)", "- itemPaths: (none)")

	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
	wantContains(t, "output of an item commit", callRegisteredCommitApply(t, "feat: x"), "- sha: (none)", "- "+itemRelPath(ciNewID))
}

// ---------------------------------------------------------------------------
// Parity with items.List
// ---------------------------------------------------------------------------

func TestCommitApplyItems_ParityWithList(t *testing.T) {
	const rel = itemsRelDir + "/" + ciNewID + ".md"
	for _, tc := range []struct {
		name        string
		setup       func(t *testing.T, dir string)
		wantListed  int
		wantCommit  []string
		wantWarning string // "" = no warning in both tools
	}{
		{"good file", func(t *testing.T, dir string) {
			writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
		}, 1, []string{rel}, ""},
		{"deleted file", func(t *testing.T, dir string) {
			writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "text")
			runGit(t, dir, "add", itemsRelDir)
			runGit(t, dir, "commit", "-m", "add item")
			if err := os.Remove(filepath.Join(dir, rel)); err != nil {
				t.Fatal(err)
			}
		}, 0, []string{rel}, ""},
		{"deleted file with a name that is not valid", func(t *testing.T, dir string) {
			writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "x")
			runGit(t, dir, "add", itemsRelDir)
			runGit(t, dir, "commit", "-m", "add notes")
			if err := os.Remove(filepath.Join(dir, itemsRelDir, "notes.txt")); err != nil {
				t.Fatal(err)
			}
		}, 0, []string{itemsRelDir + "/notes.txt"}, ""},
		{"symlink", func(t *testing.T, dir string) {
			if err := os.MkdirAll(items.Dir(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(dir, "keep.txt"), filepath.Join(dir, rel)); err != nil {
				t.Fatal(err)
			}
		}, 0, nil, "symlink"},
		{"directory", func(t *testing.T, dir string) {
			writeRepoFile(t, dir, rel+"/a.md", "x")
			writeRepoFile(t, dir, rel+"/b.md", "x")
		}, 0, nil, "directory"},
		{"directory with another name", func(t *testing.T, dir string) {
			writeRepoFile(t, dir, itemsRelDir+"/sub/a.md", "x")
		}, 0, nil, "items: sub: the file name is not"},
		{"other file name", func(t *testing.T, dir string) {
			writeRepoFile(t, dir, itemsRelDir+"/notes-"+ciToken+".txt", "x")
		}, 0, nil, "the file name is not"},
		{"file over the size limit", func(t *testing.T, dir string) {
			writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", strings.Repeat("x", items.FileMaxBytes))
		}, 0, nil, "larger than the limit"},
		{"bad header", func(t *testing.T, dir string) {
			writeRepoFile(t, dir, rel, "no header")
		}, 0, nil, "has no header"},
		{"unknown kind", func(t *testing.T, dir string) {
			writeItemFile(t, dir, ciNewID, "other", "k", "text")
		}, 0, nil, "unknown kind"},
		{"missing directory", func(*testing.T, string) {}, 0, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newCommitApplyRepo(t)
			tc.setup(t, dir)
			before := gitHead(t, dir)
			groups, listWarnings, err := items.List(dir, "")
			if err != nil {
				t.Fatalf("items.List: %v", err)
			}

			out := mustApply(t, dir, CommitApplyIn{ItemsOnly: true})

			if len(groups) != tc.wantListed {
				t.Errorf("items.List returned %d groups, want %d", len(groups), tc.wantListed)
			}
			if !slices.Equal(out.Warnings, listWarnings) {
				t.Errorf("commit_apply warnings = %q, items.List warnings = %q, want the same", out.Warnings, listWarnings)
			}
			if tc.wantWarning == "" {
				if len(out.Warnings) != 0 {
					t.Errorf("Warnings = %q, want none", out.Warnings)
				}
			} else if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], tc.wantWarning) || strings.Contains(out.Warnings[0], ciToken) {
				t.Errorf("Warnings = %q, want one with %q and no token", out.Warnings, tc.wantWarning)
			}
			wantPaths(t, "ItemPaths", out.ItemPaths, tc.wantCommit)
			if tc.wantCommit == nil {
				if gitHead(t, dir) != before {
					t.Error("a commit was made")
				}
				return
			}
			wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), tc.wantCommit)
		})
	}
}

func TestCommitApplyItems_BodyThatNamesOtherPaths(t *testing.T) {
	dir := newCommitApplyRepo(t)
	writeRepoFile(t, dir, "initial.txt", "changed")
	writeItemFile(t, dir, ciNewID, items.KindDeferred, "k", "initial.txt\nkeep.txt\n:/\n*")

	mustApply(t, dir, CommitApplyIn{ItemsOnly: true})

	wantPaths(t, "item commit", commitPaths(t, dir, "HEAD"), []string{itemRelPath(ciNewID)})
}

// ---------------------------------------------------------------------------
// Helpers of commit_items.go
// ---------------------------------------------------------------------------

// commit_prepare reads the list with no reset before it, so staged states count.
func TestItemChanges_StagedStates(t *testing.T) {
	dir := newItemChangeRepo(t)
	gone := "20260101T000009Z-dddddd"
	writeItemFile(t, dir, gone, items.KindDeferred, "k-gone", "gone")
	writeRepoFile(t, dir, itemsRelDir+"/notes.txt", "not an item")
	runGit(t, dir, "add", "-A", itemsRelDir)
	if err := os.Remove(filepath.Join(dir, itemRelPath(gone))); err != nil {
		t.Fatal(err)
	}
	before := gitOutTrim(t, dir, "status", "--porcelain")

	changed, warnings, err := itemChanges(dir)

	if err != nil {
		t.Fatalf("itemChanges: %v", err)
	}
	wantPaths(t, "changed", changed, ciAllPaths)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "notes.txt") {
		t.Errorf("warnings = %v, want one that names notes.txt", warnings)
	}
	if got := gitOutTrim(t, dir, "status", "--porcelain"); got != before {
		t.Errorf("itemChanges changed the index:\n%s\nwant:\n%s", got, before)
	}
}

func TestParseStatusZ(t *testing.T) {
	got := parseStatusZ(" D a b.md\x00?? [x] é.md\x00R  new.md\x00old.md\x00UU c.md\x00")
	want := []statusEntry{
		{' ', 'D', "a b.md"}, {'?', '?', "[x] é.md"}, {'R', ' ', "new.md"}, {'U', 'U', "c.md"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("parseStatusZ = %+v, want %+v", got, want)
	}
	if got := parseStatusZ(""); len(got) != 0 {
		t.Errorf("parseStatusZ of no output = %+v", got)
	}
}

// TestStatusEntry_States covers each pair of status characters of git status
// --porcelain. The unmerged pairs are the list of the git-status manual.
func TestStatusEntry_States(t *testing.T) {
	unmerged := []string{"DD", "AU", "UD", "UA", "DU", "AA", "UU"}
	for _, x := range " MTADRCU?" {
		for _, y := range " MTADRCU?" {
			pair := string(x) + string(y)
			if pair == "  " || (x == '?') != (y == '?') {
				continue // git never prints this pair
			}
			e := statusEntry{Index: byte(x), Worktree: byte(y)}
			wantUnmerged := slices.Contains(unmerged, pair)
			if !wantUnmerged && (x == 'U' || y == 'U') {
				continue // git prints U in the unmerged pairs only
			}
			if got := e.unmerged(); got != wantUnmerged {
				t.Errorf("%q: unmerged = %v, want %v", pair, got, wantUnmerged)
			}
			wantStaged := strings.ContainsRune("MTADRC", x) && !wantUnmerged
			if got := e.staged(); got != wantStaged {
				t.Errorf("%q: staged = %v, want %v", pair, got, wantStaged)
			}
		}
	}
}

// The error names the subcommand and the cause, and never the commit message.
func TestGitWithPaths_ErrorLeavesOutTheMessage(t *testing.T) {
	repo := newCommitApplyRepo(t)
	installHook(t, repo, "pre-commit", "printf 'x%.0s' $(seq 1 2000) >&2; exit 1")
	writeRepoFile(t, repo, "initial.txt", "changed")
	for name, dir := range map[string]string{
		"git does not start": filepath.Join(t.TempDir(), "missing"),
		"git fails":          repo,
	} {
		t.Run(name, func(t *testing.T) {
			err := gitWithPaths(dir, []string{"initial.txt"}, "commit", "-m", "the private text")
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), "the private text") || !strings.HasPrefix(err.Error(), "git commit: ") {
				t.Errorf("error = %q, want the subcommand and no message", err)
			}
			if n := len(err.Error()); n > gitCauseMax+100 {
				t.Errorf("the error has %d bytes, want the cause cut at %d characters", n, gitCauseMax)
			}
		})
	}
}

func TestStagePaths(t *testing.T) {
	t.Run("an empty list runs no git command", func(t *testing.T) {
		if err := stagePaths(filepath.Join(t.TempDir(), "missing"), nil); err != nil {
			t.Errorf("stagePaths: %v", err)
		}
	})
	t.Run("names are not patterns", func(t *testing.T) {
		dir := newCommitApplyRepo(t)
		writeRepoFile(t, dir, "[x].txt", "x")
		writeRepoFile(t, dir, "x.txt", "x")
		if err := os.Remove(filepath.Join(dir, "keep.txt")); err != nil {
			t.Fatal(err)
		}
		if err := stagePaths(dir, []string{"[x].txt", "keep.txt"}); err != nil {
			t.Fatalf("stagePaths: %v", err)
		}
		if got := gitOutTrim(t, dir, "diff", "--cached", "--name-only"); got != "[x].txt\nkeep.txt" {
			t.Errorf("staged = %q", got)
		}
	})
}

// TestChangedPaths pins the list of changed paths: new, changed, deleted and
// unmerged files, item files left out except an unmerged one, and nothing for a
// path that the index holds already.
func TestChangedPaths(t *testing.T) {
	dir := t.TempDir()
	initGitFixture(t, dir)
	writeFile(t, filepath.Join(dir, "tracked.txt"), "v1\n")
	writeFile(t, filepath.Join(dir, "gone[1].txt"), "x\n")
	writeFile(t, filepath.Join(dir, "conf.txt"), "base\n")
	conflictItem := filepath.Join(itemsRelDir, "20260101-conf.md")
	writeFile(t, filepath.Join(dir, conflictItem), "base\n")
	runGit(t, dir, "add", "-f", ".")
	gitCommit(t, dir, "initial")
	base := gitOutTrim(t, dir, "rev-parse", "--abbrev-ref", "HEAD")

	runGit(t, dir, "checkout", "-b", "other")
	writeFile(t, filepath.Join(dir, conflictItem), "other\n")
	runGit(t, dir, "commit", "-am", "other")
	runGit(t, dir, "checkout", base)
	writeFile(t, filepath.Join(dir, conflictItem), "mine\n")
	runGit(t, dir, "commit", "-am", "mine")
	if _, err := execRun(dir, "git", "merge", "other"); err == nil {
		t.Fatal("setup: the merge did not conflict")
	}

	writeFile(t, filepath.Join(dir, "tracked.txt"), "v2\n")
	writeFile(t, filepath.Join(dir, "new.txt"), "n\n")
	writeFile(t, filepath.Join(dir, "staged.txt"), "s\n")
	runGit(t, dir, "add", "staged.txt")
	if err := os.Remove(filepath.Join(dir, "gone[1].txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, itemsRelDir, "20260101-new.md"), "item\n")

	got, err := changedPaths(dir)
	if err != nil {
		t.Fatalf("changedPaths: %v", err)
	}
	sort.Strings(got)
	want := []string{filepath.ToSlash(conflictItem), "gone[1].txt", "new.txt", "tracked.txt"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("changedPaths = %q, want %q", got, want)
	}

	gitQueryMaxBytes = 1
	t.Cleanup(func() { gitQueryMaxBytes = 0 })
	if _, err := changedPaths(dir); err == nil {
		t.Error("changedPaths with an output over the limit returned no error")
	}
}
