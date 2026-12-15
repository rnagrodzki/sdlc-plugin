// This file keeps .sdlc-v2/.gitignore on the rules of the installed version. The
// session start and commit_apply call it, so no person runs /sdlc:setup for a new
// rule. It only adds rules: two plugin versions that work on the same repository
// must not undo the change of each other.

package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// dataGitignoreRel is the ignore file of the data directory, from the root of the
// worktree, as git names it.
const dataGitignoreRel = paths.DataDir + "/" + paths.GitignoreFile

// SyncDataGitignore adds each missing rule of this version to the sdlc block of
// .sdlc-v2/.gitignore under root, and reports whether it wrote the file. It never
// creates the file: without it git ignores nothing, and only setup_init makes the
// block. An error means that the file on disk did not change.
func SyncDataGitignore(root string) (changed bool, err error) {
	current, want, perm, err := planDataGitignore(root)
	if err != nil || want == current {
		return false, err
	}
	if err := fsx.AtomicWriteBytesPerm(filepath.Join(root, paths.DataDir, paths.GitignoreFile), []byte(want), perm); err != nil {
		return false, err
	}
	return true, nil
}

// planDataGitignore reads the ignore file and returns its text and the text that
// SyncDataGitignore wants. Both are equal when there is nothing to do. A missing
// file has the text "". It writes nothing.
func planDataGitignore(root string) (current, want string, perm fs.FileMode, err error) {
	path := filepath.Join(root, paths.DataDir, paths.GitignoreFile)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", 0, nil
	}
	if err != nil {
		return "", "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", "", 0, fmt.Errorf("%s is not a regular file", dataGitignoreRel)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", 0, err
	}
	current = string(data)
	want, err = addSdlcIgnoreRules(current)
	return current, want, info.Mode().Perm(), err
}

// addSdlcIgnoreRules returns text with every rule of sdlcGitignorePatterns in its
// sdlc block. With no missing rule it returns text unchanged, byte for byte.
// Otherwise it writes the rules in their order, because "*" must come before each
// exception, and then the other lines of the old block. The lines outside the block
// and the position of the block do not change.
//
// A text with no block belongs to the user, and is returned unchanged.
func addSdlcIgnoreRules(text string) (string, error) {
	lines := strings.Split(text, "\n")
	var begins, ends []int
	for i, line := range lines {
		switch trimmed := strings.TrimSpace(line); {
		case trimmed == sdlcGitignoreBegin:
			begins = append(begins, i)
		case trimmed == sdlcGitignoreEnd:
			ends = append(ends, i)
		case strings.HasPrefix(line, "<<<<<<< ") || strings.HasPrefix(line, ">>>>>>> "):
			return text, fmt.Errorf("%s has an open merge conflict", dataGitignoreRel)
		}
	}
	if len(begins) == 0 && len(ends) == 0 {
		return text, nil
	}
	if len(begins) != 1 || len(ends) != 1 || ends[0] < begins[0] {
		return text, fmt.Errorf("%s must hold one sdlc block, with one begin line and one end line", dataGitignoreRel)
	}

	present := map[string]bool{}
	var extra []string
	for _, line := range lines[begins[0]+1 : ends[0]] {
		rule := strings.TrimSpace(line)
		present[rule] = true
		if !slices.Contains(sdlcGitignorePatterns, rule) {
			extra = append(extra, line)
		}
	}
	if !slices.ContainsFunc(sdlcGitignorePatterns, func(p string) bool { return !present[p] }) {
		return text, nil
	}

	eol := ""
	if strings.HasSuffix(lines[begins[0]], "\r") {
		eol = "\r"
	}
	out := slices.Clone(lines[:begins[0]+1])
	for _, p := range sdlcGitignorePatterns {
		out = append(out, p+eol)
	}
	out = append(out, extra...)
	out = append(out, lines[ends[0]:]...)
	return strings.Join(out, "\n"), nil
}

// dataGitignoreDue reports whether the item commit must hold .sdlc-v2/.gitignore: the
// change from the last commit to the text of SyncDataGitignore is exactly the rules
// that this version adds. An edit of the user in the file, a staged change and a file
// that the last commit does not hold give false, so the tool never commits a change
// that it did not make, and never adds a file to git.
//
// It writes nothing, and gives the same answer before and after SyncDataGitignore.
func dataGitignoreDue(gitRoot string) (bool, error) {
	_, want, _, err := planDataGitignore(gitRoot)
	if err != nil || want == "" {
		return false, err
	}
	run := func(args ...string) (string, int, error) {
		out, _, code, err := execx.RunAllowExit("git", args, execx.Options{Dir: gitRoot})
		return out, code, err
	}

	// A path that is not in the last commit, and a repository with no commit, exit
	// with a code above 0.
	committed, code, err := run("show", "HEAD:"+dataGitignoreRel)
	if err != nil || code != 0 {
		return false, err
	}
	// git output has no last line end here, so the compare leaves it out.
	same := func(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) }
	if same(committed, want) {
		return false, nil
	}
	if next, err := addSdlcIgnoreRules(committed); err != nil || !same(next, want) {
		return false, nil // the file holds an edit of the user too
	}

	// Exit 1 is a staged change or an open conflict.
	_, code, err = run("diff", "--cached", "--quiet", "--", dataGitignoreRel)
	return err == nil && code == 0, err
}

// IgnoredItemsAdvice is the step that makes git see the item directory again, for a
// worktree where git still ignores it after SyncDataGitignore. The cause is then
// outside the sdlc block, and only a person can decide on it.
func IgnoredItemsAdvice(root string) string {
	current, _, _, err := planDataGitignore(root)
	if err != nil {
		return "correct " + dataGitignoreRel
	}
	if current != "" && !strings.Contains(current, sdlcGitignoreBegin) {
		return "run /sdlc:setup: " + dataGitignoreRel + " has no sdlc block"
	}
	// Output: <file>:<line>:<rule><TAB><path>
	probe := itemsRelDir + "/x.md"
	out, _, code, err := execx.RunAllowExit("git", []string{"check-ignore", "-v", "--", probe}, execx.Options{Dir: root})
	if rule, _, ok := strings.Cut(out, "\t"); ok && err == nil && code == 0 {
		return "remove this ignore rule: " + items.MaskLine(rule)
	}
	return "run git check-ignore -v " + probe + ", then remove the rule that it names"
}
