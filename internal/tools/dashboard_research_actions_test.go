package tools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

const researchActSlug = "2026-12-20-x"

// researchActDir returns the research folder of root and creates it.
func researchActDir(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// researchActFile writes the research file <slug>.md and returns its path.
func researchActFile(t *testing.T, root, slug, content string) string {
	t.Helper()
	path := filepath.Join(researchActDir(t, root), slug+".md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// researchActNotes writes one file into the notes folder of slug and returns
// the folder.
func researchActNotes(t *testing.T, root, slug string) string {
	t.Helper()
	notes := filepath.Join(researchActDir(t, root), slug+".notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "w1.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return notes
}

// researchActBody is a research file with header lines around the Status line.
func researchActBody(status string) string {
	return "# Research: x\n\n**Created:** 2026-12-20\n**Status:** " + status + "\n**Caller:** research\n\n## Question\n\nWhy?\n"
}

func researchActExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestDashboardResearchStatus_SetsMenuStatuses(t *testing.T) {
	for _, from := range ResearchStatuses {
		for _, to := range ResearchMenuStatuses {
			if from == to {
				continue
			}
			t.Run(from+" to "+to, func(t *testing.T) {
				root := t.TempDir()
				path := researchActFile(t, root, researchActSlug, researchActBody(from))
				out, err := DashboardSetResearchStatus(root, researchActSlug, to)
				if err != nil {
					t.Fatal(err)
				}
				want := DashboardPreplanStatusOut{Changed: true, Status: to, Message: "Set the research file " + researchActSlug + " to " + to + "."}
				if out != want {
					t.Errorf("out = %+v, want %+v", out, want)
				}
				if got := string(dashDelReadFile(t, path)); got != researchActBody(to) {
					t.Errorf("file = %q, want only the Status line changed to %q", got, to)
				}
			})
		}
	}
}

func TestDashboardResearchStatus_SameStatusWritesNothing(t *testing.T) {
	root := t.TempDir()
	path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
	dashDelSeam(t, &researchRename, func(string, string) error {
		t.Error("unexpected rename")
		return nil
	})
	out, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
	if err != nil {
		t.Fatal(err)
	}
	want := DashboardPreplanStatusOut{Status: "paused", Message: "The research file " + researchActSlug + " already has the status paused."}
	if out != want {
		t.Errorf("out = %+v, want %+v", out, want)
	}
	if got := string(dashDelReadFile(t, path)); got != researchActBody("paused") {
		t.Errorf("file = %q, want it unchanged", got)
	}
}

func TestDashboardResearchStatus_KeepsHeaderLinesAndLineEnds(t *testing.T) {
	root := t.TempDir()
	before := "# Research: x\r\n\r\n**Created:** 2026-12-20\r\n**Status:** in progress\r\n**Caller:** plan\r\n\r\n**Status:** later line stays\r\n"
	path := researchActFile(t, root, researchActSlug, before)
	if _, err := DashboardSetResearchStatus(root, researchActSlug, "paused"); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, "**Status:** in progress", "**Status:** paused", 1)
	if got := string(dashDelReadFile(t, path)); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestDashboardResearchStatus_SuggestionNamesMenuStatuses(t *testing.T) {
	want := "Pick " + strings.Join(ResearchMenuStatuses, " or ") + "."
	if researchActionStatusSuggestion != want || want != "Pick in progress or paused." {
		t.Errorf("suggestion = %q, want %q", researchActionStatusSuggestion, want)
	}
}

func TestDashboardResearchStatus_RejectsOtherStatuses(t *testing.T) {
	cases := []struct{ status, msg string }{
		{"complete", "Status complete is set only by the research check action"},
		{"polishing", `Status "polishing" is not a status that the dashboard sets`},
		{"partial", `Status "partial" is not a status that the dashboard sets`},
		{"", `Status "" is not a status that the dashboard sets`},
		{" paused", `Status " paused" is not a status that the dashboard sets`},
		{"done", `Status "done" is not a status that the dashboard sets`},
	}
	for _, tc := range cases {
		t.Run("status "+tc.status, func(t *testing.T) {
			root := t.TempDir()
			path := researchActFile(t, root, researchActSlug, researchActBody("in progress"))
			out, err := DashboardSetResearchStatus(root, researchActSlug, tc.status)
			dashDelWantErr(t, err, "domain", "Pick in progress or paused.")
			if err.Error() != tc.msg {
				t.Errorf("message = %q, want %q", err.Error(), tc.msg)
			}
			if out != (DashboardPreplanStatusOut{}) {
				t.Errorf("out = %+v, want zero value", out)
			}
			if got := string(dashDelReadFile(t, path)); got != researchActBody("in progress") {
				t.Errorf("file changed: %q", got)
			}
		})
	}
}

func TestDashboardResearchStatus_Slugs(t *testing.T) {
	for _, slug := range []string{"", ".", "..", "a/b", `a\b`, "x.md"} {
		t.Run("bad slug "+slug, func(t *testing.T) {
			_, err := DashboardSetResearchStatus(t.TempDir(), slug, "paused")
			dashDelWantErr(t, err, "domain", dashboardDeleteReloadSuggestion)
		})
	}
	t.Run("slug of 241 bytes", func(t *testing.T) {
		_, err := DashboardSetResearchStatus(t.TempDir(), strings.Repeat("a", researchSlugMaxBytes+1), "paused")
		dashDelWantErr(t, err, "domain", "Send the slug of a research file of the list.")
		if err.Error() != "The slug field is longer than 240 bytes" {
			t.Errorf("message = %q", err.Error())
		}
	})
	t.Run("slug of 240 bytes passes the slug check", func(t *testing.T) {
		slug := strings.Repeat("a", researchSlugMaxBytes)
		root := t.TempDir()
		researchActFile(t, root, slug, researchActBody("in progress"))
		out, err := DashboardSetResearchStatus(root, slug, "paused")
		if err != nil || !out.Changed {
			t.Errorf("out = %+v, err = %v; want a change", out, err)
		}
	})
}

func TestDashboardResearchStatus_FileKinds(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		root := t.TempDir()
		researchActDir(t, root)
		_, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
		dashDelWantErr(t, err, "domain", researchActionGoneSuggestion)
	})
	t.Run("folder", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(researchActDir(t, root), researchActSlug+".md"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
		dashDelWantErr(t, err, "domain", researchActionLinkSuggestion)
		if !strings.Contains(err.Error(), "a folder") {
			t.Errorf("message = %q, want it to name a folder", err.Error())
		}
	})
	t.Run("link keeps the link and its target", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "target.md")
		if err := os.WriteFile(target, []byte(researchActBody("in progress")), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(researchActDir(t, root), researchActSlug+".md")
		if err := os.Symlink(target, link); err != nil {
			t.Skip("symlinks not available: ", err)
		}
		_, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
		dashDelWantErr(t, err, "domain", researchActionLinkSuggestion)
		if got := string(dashDelReadFile(t, target)); got != researchActBody("in progress") {
			t.Errorf("target changed: %q", got)
		}
		if info, lerr := os.Lstat(link); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("link = %v, %v; want the link kept", info, lerr)
		}
	})
	t.Run("no Status line is a data error", func(t *testing.T) {
		root := t.TempDir()
		researchActFile(t, root, researchActSlug, "# Research: x\n\nBody only.\n")
		_, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v, want a DataError", err)
		}
	})
	t.Run("write failure is an infra error", func(t *testing.T) {
		root := t.TempDir()
		path := researchActFile(t, root, researchActSlug, researchActBody("in progress"))
		dashDelSeam(t, &researchRename, func(string, string) error { return errors.New("rename failed") })
		_, err := DashboardSetResearchStatus(root, researchActSlug, "paused")
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %v, want an InfraError", err)
		}
		if got := string(dashDelReadFile(t, path)); got != researchActBody("in progress") {
			t.Errorf("file changed: %q", got)
		}
	})
}

// TestDashboardResearchStatus_MenuListIsSeparate pins that the menu list is a
// subset of the research statuses and shares no slice with the other lists.
func TestDashboardResearchStatus_MenuListIsSeparate(t *testing.T) {
	for _, s := range ResearchMenuStatuses {
		found := false
		for _, r := range ResearchStatuses {
			found = found || r == s
		}
		if !found {
			t.Errorf("menu status %q is not a research status", s)
		}
	}
	if want := []string{"in progress", "paused"}; !reflect.DeepEqual(ResearchMenuStatuses, want) {
		t.Errorf("ResearchMenuStatuses = %v, want %v", ResearchMenuStatuses, want)
	}
	if len(ResearchMenuStatuses) > 0 && len(PreplanStatuses) > 0 && &ResearchMenuStatuses[0] == &PreplanStatuses[0] {
		t.Error("ResearchMenuStatuses shares its array with PreplanStatuses")
	}
}

func TestDashboardResearchDelete_FileAndNotes(t *testing.T) {
	root := t.TempDir()
	path := researchActFile(t, root, researchActSlug, researchActBody("complete"))
	notes := researchActNotes(t, root, researchActSlug)
	other := researchActFile(t, root, "2026-12-20-y", researchActBody("complete"))
	otherNotes := researchActNotes(t, root, "2026-12-20-y")

	out, err := DashboardDeleteResearch(root, researchActSlug)
	if err != nil {
		t.Fatal(err)
	}
	want := DashboardDeleteOut{Deleted: true, Message: "Deleted the research file " + researchActSlug + " and its notes folder."}
	if out != want {
		t.Errorf("out = %+v, want %+v", out, want)
	}
	if researchActExists(path) || researchActExists(notes) {
		t.Error("the research file or its notes folder is still there")
	}
	if !researchActExists(other) || !researchActExists(otherNotes) {
		t.Error("another research file or its notes folder was removed")
	}
}

func TestDashboardResearchDelete_NotesFolderAbsent(t *testing.T) {
	root := t.TempDir()
	path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
	out, err := DashboardDeleteResearch(root, researchActSlug)
	if err != nil {
		t.Fatal(err)
	}
	want := DashboardDeleteOut{Deleted: true, Message: "Deleted the research file " + researchActSlug + "."}
	if out != want {
		t.Errorf("out = %+v, want %+v", out, want)
	}
	if researchActExists(path) {
		t.Error("the research file is still there")
	}
}

func TestDashboardResearchDelete_AlreadyGone(t *testing.T) {
	t.Run("no folder at all", func(t *testing.T) {
		out, err := DashboardDeleteResearch(t.TempDir(), researchActSlug)
		if err != nil {
			t.Fatal(err)
		}
		want := DashboardDeleteOut{AlreadyGone: true, Message: "The research file " + researchActSlug + " is already gone."}
		if out != want {
			t.Errorf("out = %+v, want %+v", out, want)
		}
	})
	t.Run("a notes folder that is left is removed first", func(t *testing.T) {
		root := t.TempDir()
		notes := researchActNotes(t, root, researchActSlug)
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil {
			t.Fatal(err)
		}
		want := DashboardDeleteOut{AlreadyGone: true, Message: "The research file " + researchActSlug +
			" is already gone. Removed its notes folder " + researchActSlug + ".notes."}
		if out != want {
			t.Errorf("out = %+v, want %+v", out, want)
		}
		if researchActExists(notes) {
			t.Error("the left notes folder is still there")
		}
	})
	t.Run("file removed by another process after the notes folder", func(t *testing.T) {
		root := t.TempDir()
		researchActFile(t, root, researchActSlug, researchActBody("paused"))
		researchActNotes(t, root, researchActSlug)
		dashDelSeam(t, &researchDeleteRemove, func(string) error { return fs.ErrNotExist })
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil {
			t.Fatal(err)
		}
		want := DashboardDeleteOut{AlreadyGone: true, Message: "The research file " + researchActSlug +
			" is already gone. Removed its notes folder " + researchActSlug + ".notes."}
		if out != want {
			t.Errorf("out = %+v, want %+v", out, want)
		}
	})
}

func TestDashboardResearchDelete_Slugs(t *testing.T) {
	for _, slug := range []string{"", ".", "..", "a/b", "x.md", strings.Repeat("a", researchSlugMaxBytes+1)} {
		t.Run("bad slug", func(t *testing.T) {
			_, err := DashboardDeleteResearch(t.TempDir(), slug)
			var de *mcpserver.DomainError
			if !errors.As(err, &de) {
				t.Errorf("err = %v, want a DomainError", err)
			}
		})
	}
}

func TestDashboardResearchDelete_Links(t *testing.T) {
	t.Run("file link loses only the link", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "target.md")
		if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(researchActDir(t, root), researchActSlug+".md")
		if err := os.Symlink(target, link); err != nil {
			t.Skip("symlinks not available: ", err)
		}
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil || !out.Deleted {
			t.Fatalf("out = %+v, err = %v; want deleted", out, err)
		}
		if researchActExists(link) {
			t.Error("the link is still there")
		}
		if got := string(dashDelReadFile(t, target)); got != "keep" {
			t.Errorf("target = %q, want it kept", got)
		}
	})
	t.Run("notes folder link loses only the link", func(t *testing.T) {
		root := t.TempDir()
		path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
		targetDir := t.TempDir()
		keep := filepath.Join(targetDir, "keep.txt")
		if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(researchActDir(t, root), researchActSlug+".notes")
		if err := os.Symlink(targetDir, link); err != nil {
			t.Skip("symlinks not available: ", err)
		}
		var removed []string
		dashDelSeam(t, &researchDeleteRemove, func(p string) error {
			removed = append(removed, p)
			return os.Remove(p)
		})
		dashDelSeam(t, &researchDeleteRemoveAll, func(p string) error {
			t.Errorf("RemoveAll called on %s", p)
			return nil
		})
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil || !out.Deleted {
			t.Fatalf("out = %+v, err = %v; want deleted", out, err)
		}
		if want := []string{link, path}; !reflect.DeepEqual(removed, want) {
			t.Errorf("removed = %v, want %v", removed, want)
		}
		if researchActExists(link) || researchActExists(path) {
			t.Error("the link or the file is still there")
		}
		if got := string(dashDelReadFile(t, keep)); got != "keep" {
			t.Errorf("target file = %q, want it kept", got)
		}
	})
}

func TestDashboardResearchDelete_FolderInPlaceOfFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(researchActDir(t, root), researchActSlug+".md")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	notes := researchActNotes(t, root, researchActSlug)
	_, err := DashboardDeleteResearch(root, researchActSlug)
	dashDelWantErr(t, err, "domain", researchActionFolderSuggestion)
	if !researchActExists(dir) || !researchActExists(notes) {
		t.Error("a refused delete removed something")
	}
}

func TestDashboardResearchDelete_NotesOutsideResearchFolder(t *testing.T) {
	root := t.TempDir()
	path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
	notes := researchActNotes(t, root, researchActSlug)
	dashDelSeam(t, &researchEvalSymlinks, func(p string) (string, error) {
		if strings.HasSuffix(p, ".notes") {
			return "/somewhere/else/" + filepath.Base(p), nil
		}
		return p, nil
	})
	dashDelSeam(t, &researchDeleteRemoveAll, func(p string) error {
		t.Errorf("RemoveAll called on %s", p)
		return nil
	})
	_, err := DashboardDeleteResearch(root, researchActSlug)
	dashDelWantErr(t, err, "domain", "Remove the notes folder by hand.")
	if want := "Notes folder " + researchActSlug + ".notes resolves outside .sdlc-v2/research/"; err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
	if !researchActExists(path) || !researchActExists(notes) {
		t.Error("a refused delete removed something")
	}
}

// TestDashboardResearchDelete_NotesResolveFailure pins that a failed resolve
// of the notes folder or of the research folder is an InfraError with its
// cause, not the outside-the-folder refusal, and that nothing is removed.
func TestDashboardResearchDelete_NotesResolveFailure(t *testing.T) {
	for _, target := range []string{".notes", "research"} {
		t.Run("resolve of "+target+" fails", func(t *testing.T) {
			root := t.TempDir()
			path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
			notes := researchActNotes(t, root, researchActSlug)
			cause := errors.New("permission denied")
			dashDelSeam(t, &researchEvalSymlinks, func(p string) (string, error) {
				if strings.HasSuffix(p, target) {
					return "", cause
				}
				return p, nil
			})
			dashDelSeam(t, &researchDeleteRemoveAll, func(p string) error {
				t.Errorf("RemoveAll called on %s", p)
				return nil
			})
			_, err := DashboardDeleteResearch(root, researchActSlug)
			dashDelWantErr(t, err, "infra", "Check the permissions of .sdlc-v2/research/, then delete again.")
			if want := "Notes folder " + researchActSlug + ".notes not removed: permission denied"; err.Error() != want {
				t.Errorf("message = %q, want %q", err.Error(), want)
			}
			if !errors.Is(err, cause) {
				t.Errorf("err = %v, want it to carry the cause", err)
			}
			if !researchActExists(path) || !researchActExists(notes) {
				t.Error("a failed delete removed something")
			}
		})
	}
}

// TestDashboardResearchDeleteFailures pins the failure table of the delete
// route: the status, the kept files, and that a second delete finishes.
func TestDashboardResearchDeleteFailures(t *testing.T) {
	const suggestion = "Check the permissions of .sdlc-v2/research/, then delete again."
	t.Run("step 1: notes folder not removed, file kept", func(t *testing.T) {
		root := t.TempDir()
		path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
		notes := researchActNotes(t, root, researchActSlug)
		fail := true
		dashDelSeam(t, &researchDeleteRemoveAll, func(p string) error {
			if fail {
				return errors.New("permission denied")
			}
			return os.RemoveAll(p)
		})
		_, err := DashboardDeleteResearch(root, researchActSlug)
		dashDelWantErr(t, err, "infra", suggestion)
		if want := "Notes folder " + researchActSlug + ".notes not removed: permission denied"; err.Error() != want {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
		if !researchActExists(path) || !researchActExists(notes) {
			t.Error("step 1 failure must keep the file and the notes folder")
		}

		fail = false
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil || !out.Deleted {
			t.Fatalf("second delete: out = %+v, err = %v", out, err)
		}
		if researchActExists(path) || researchActExists(notes) {
			t.Error("the second delete left something")
		}
	})
	t.Run("step 2: file not removed, notes folder gone", func(t *testing.T) {
		root := t.TempDir()
		path := researchActFile(t, root, researchActSlug, researchActBody("paused"))
		notes := researchActNotes(t, root, researchActSlug)
		fail := true
		dashDelSeam(t, &researchDeleteRemove, func(p string) error {
			if fail {
				return errors.New("permission denied")
			}
			return os.Remove(p)
		})
		_, err := DashboardDeleteResearch(root, researchActSlug)
		dashDelWantErr(t, err, "infra", suggestion)
		if want := "Removed " + researchActSlug + ".notes. Research file " + researchActSlug + ".md not removed: permission denied"; err.Error() != want {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
		if !researchActExists(path) || researchActExists(notes) {
			t.Error("step 2 failure must keep the file and have removed the notes folder")
		}

		fail = false
		out, err := DashboardDeleteResearch(root, researchActSlug)
		if err != nil || !out.Deleted {
			t.Fatalf("second delete: out = %+v, err = %v", out, err)
		}
		if researchActExists(path) {
			t.Error("the second delete left the file")
		}
		if out.Message != "Deleted the research file "+researchActSlug+"." {
			t.Errorf("message = %q, want the file only", out.Message)
		}
	})
	t.Run("the cause is masked", func(t *testing.T) {
		root := t.TempDir()
		researchActFile(t, root, researchActSlug, researchActBody("paused"))
		dashDelSeam(t, &researchDeleteRemove, func(string) error {
			return errors.New("denied, token ghp_abcdefghijklmnopqrstuvwxyz0123456789")
		})
		_, err := DashboardDeleteResearch(root, researchActSlug)
		if err == nil || strings.Contains(err.Error(), "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
			t.Errorf("err = %v, want the secret masked", err)
		}
	})
}
