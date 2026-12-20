package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// dashResearchDir returns the research folder of root.
func dashResearchDir(root string) string {
	return filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
}

// dashResearchWrite writes <name> with content to the research folder of root
// and sets its modification time to mtime. It returns the file path.
func dashResearchWrite(t *testing.T, root, name, content string, mtime time.Time) string {
	t.Helper()
	p := filepath.Join(dashResearchDir(root), name)
	writeFile(t, p, content)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", p, err)
	}
	return p
}

// dashResearchHeadText returns a research file head with the given values.
func dashResearchHeadText(topic, status, started, caller string) string {
	return "# Research: " + topic + "\n\n**Status:** " + status + "\n\n**Started:** " + started +
		"\n\n**Caller:** " + caller + "\n\n**Validation:** not checked\n\n## Question\n"
}

// dashResearchSlugs returns the slugs of list in order.
func dashResearchSlugs(list []DashboardResearch) []string {
	out := make([]string, 0, len(list))
	for _, r := range list {
		out = append(out, r.Slug)
	}
	return out
}

func TestDashboardResearchFolderAbsent(t *testing.T) {
	list, warnings := dashboardResearch(t.TempDir())
	if list == nil || len(list) != 0 {
		t.Errorf("list = %#v, want empty and not nil", list)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
}

func TestDashboardResearchReadsHeadFields(t *testing.T) {
	root := t.TempDir()
	dashResearchWrite(t, root, "2026-10-08-queue-backoff.md",
		dashResearchHeadText("queue backoff", "in progress", "2026-10-08T13:20:00Z", "preplan"), dashNow)
	list, warnings := dashboardResearch(root)
	want := []DashboardResearch{{
		Slug: "2026-10-08-queue-backoff", Topic: "queue backoff", Status: "in progress",
		StartedAt: "2026-10-08T13:20:00Z", Caller: "preplan",
	}}
	if !reflect.DeepEqual(list, want) || len(warnings) != 0 {
		t.Errorf("list = %+v, warnings = %v, want %+v and none", list, warnings, want)
	}
}

// TestDashboardResearchCapsAtMaxNewestFirst checks that 100 files list 100 and
// 101 or 120 files list the newest 100.
func TestDashboardResearchCapsAtMaxNewestFirst(t *testing.T) {
	for _, n := range []int{100, 101, 120} {
		t.Run(fmt.Sprintf("%d files", n), func(t *testing.T) {
			root := t.TempDir()
			for i := 0; i < n; i++ {
				name := fmt.Sprintf("2026-01-01-topic-%03d.md", i)
				dashResearchWrite(t, root, name, dashResearchHeadText("t", "complete", "2026-01-01T00:00:00Z", "user"),
					dashNow.Add(time.Duration(i)*time.Minute))
			}
			list, warnings := dashboardResearch(root)
			wantLen := min(n, dashboardResearchMax)
			if len(list) != wantLen {
				t.Fatalf("len(list) = %d, want %d", len(list), wantLen)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %v, want none", warnings)
			}
			if got, want := list[0].Slug, fmt.Sprintf("2026-01-01-topic-%03d", n-1); got != want {
				t.Errorf("first slug = %q, want the newest %q", got, want)
			}
			if got, want := list[len(list)-1].Slug, fmt.Sprintf("2026-01-01-topic-%03d", n-wantLen); got != want {
				t.Errorf("last slug = %q, want %q (the oldest kept)", got, want)
			}
		})
	}
}

// TestDashboardResearchStatusAtHeadEdge checks the 4096-byte head: a Status
// line that ends at byte 4096 is read, one that starts at byte 4097 is unread.
func TestDashboardResearchStatusAtHeadEdge(t *testing.T) {
	const prefix = "**Status:** "
	started := "**Started:** 2026-10-08T13:20:00Z\n"
	title := "# Research: edge\n"
	// pad is a run of filler lines that brings the Status line to a byte offset.
	build := func(statusStart int, status string) string {
		head := title + started
		fill := statusStart - len(head)
		if fill < 0 {
			t.Fatalf("head is %d bytes, longer than offset %d", len(head), statusStart)
		}
		// One filler line of fill-1 bytes plus its line feed.
		return head + strings.Repeat("x", fill-1) + "\n" + prefix + status + "\n"
	}

	t.Run("status line ends at byte 4096", func(t *testing.T) {
		const status = "complete"
		start := researchStatusHeadBytes - len(prefix+status) // 0-based offset
		root := t.TempDir()
		content := build(start, status)
		if idx := strings.Index(content, prefix); idx+len(prefix+status) != researchStatusHeadBytes {
			t.Fatalf("test setup: status line ends at byte %d, want %d", idx+len(prefix+status), researchStatusHeadBytes)
		}
		dashResearchWrite(t, root, "a.md", content, dashNow)
		list, _ := dashboardResearch(root)
		if len(list) != 1 || list[0].Unread || list[0].Status != "complete" {
			t.Errorf("list = %+v, want one read row with status complete", list)
		}
	})
	t.Run("status line starts at byte 4097", func(t *testing.T) {
		root := t.TempDir()
		content := build(researchStatusHeadBytes, "complete") // 0-based offset 4096 = byte 4097
		if idx := strings.Index(content, prefix); idx != researchStatusHeadBytes {
			t.Fatalf("test setup: status line starts at offset %d, want %d", idx, researchStatusHeadBytes)
		}
		dashResearchWrite(t, root, "a.md", content, dashNow)
		list, _ := dashboardResearch(root)
		if len(list) != 1 || !list[0].Unread || list[0].Status != "" || list[0].Topic != "a" {
			t.Errorf("list = %+v, want one unread row with the topic from the file name", list)
		}
	})
}

func TestDashboardResearchUnreadRules(t *testing.T) {
	root := t.TempDir()
	dashResearchWrite(t, root, "no-started.md", "# Research: x\n\n**Status:** complete\n\n## Question\n", dashNow)
	dashResearchWrite(t, root, "fenced-status.md",
		"# Research: x\n\n```\n**Status:** complete\n```\n\n**Started:** 2026-10-08T13:20:00Z\n", dashNow)
	dashResearchWrite(t, root, "empty.md", "", dashNow)
	list, warnings := dashboardResearch(root)
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
	if len(list) != 3 {
		t.Fatalf("list = %+v, want 3 rows", list)
	}
	for _, r := range list {
		if !r.Unread || r.Topic != r.Slug || r.Status != "" {
			t.Errorf("row %+v, want unread with the file name as topic", r)
		}
	}
}

func TestDashboardResearchSkipsOtherEntries(t *testing.T) {
	root := t.TempDir()
	dashResearchWrite(t, root, "keep.md", dashResearchHeadText("keep", "complete", "2026-10-08T13:20:00Z", "user"), dashNow)
	dashResearchWrite(t, root, "notes.txt", "text", dashNow)
	dashResearchWrite(t, root, ".md", dashResearchHeadText("none", "complete", "2026-10-08T13:20:00Z", "user"), dashNow)
	dashResearchWrite(t, root, "keep.notes/n1.md", "# note\n", dashNow)
	if err := os.MkdirAll(filepath.Join(dashResearchDir(root), "folder.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dashResearchDir(root), "keep.md"), filepath.Join(dashResearchDir(root), "link.md")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	list, warnings := dashboardResearch(root)
	if got, want := dashResearchSlugs(list), []string{"keep"}; !reflect.DeepEqual(got, want) {
		t.Errorf("slugs = %v, want %v", got, want)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
}

func TestDashboardResearchSuffixFilesStayDistinct(t *testing.T) {
	root := t.TempDir()
	head := dashResearchHeadText("t", "complete", "2026-10-08T13:20:00Z", "user")
	dashResearchWrite(t, root, "2026-10-08-t.md", head, dashNow)
	dashResearchWrite(t, root, "2026-10-08-t.2.md", head, dashNow.Add(time.Minute))
	list, _ := dashboardResearch(root)
	if got, want := dashResearchSlugs(list), []string{"2026-10-08-t.2", "2026-10-08-t"}; !reflect.DeepEqual(got, want) {
		t.Errorf("slugs = %v, want %v", got, want)
	}
}

// TestDashboardResearchReadFailures covers each row of the read failure table
// through the dashboardResearchReadDir and dashboardResearchOpen seams, so the
// test also runs for the root user.
func TestDashboardResearchReadFailures(t *testing.T) {
	errInjected := errors.New("injected research failure")

	t.Run("folder absent", func(t *testing.T) {
		list, warnings := dashboardResearch(t.TempDir())
		if len(list) != 0 || len(warnings) != 0 {
			t.Errorf("list = %v, warnings = %v, want both empty", list, warnings)
		}
	})
	t.Run("folder list fails", func(t *testing.T) {
		root := t.TempDir()
		swapPreplanSeam(t, &dashboardResearchReadDir, func(string) ([]os.DirEntry, error) { return nil, errInjected })
		list, warnings := dashboardResearch(root)
		if list == nil || len(list) != 0 {
			t.Errorf("list = %#v, want empty and not nil", list)
		}
		if want := []string{researchFolderNotReadPrefix + "injected research failure"}; !reflect.DeepEqual(warnings, want) {
			t.Errorf("warnings = %q, want %q", warnings, want)
		}
	})
	t.Run("folder list error is masked", func(t *testing.T) {
		root := t.TempDir()
		secret := "ghp_" + strings.Repeat("a", 36)
		swapPreplanSeam(t, &dashboardResearchReadDir, func(string) ([]os.DirEntry, error) {
			return nil, errors.New("read failed for " + secret)
		})
		_, warnings := dashboardResearch(root)
		if len(warnings) != 1 || strings.Contains(warnings[0], secret) || !strings.HasPrefix(warnings[0], researchFolderNotReadPrefix) {
			t.Errorf("warnings = %q, want one masked warning", warnings)
		}
	})
	t.Run("head read of one file fails", func(t *testing.T) {
		root := t.TempDir()
		head := dashResearchHeadText("t", "complete", "2026-10-08T13:20:00Z", "user")
		good := dashResearchWrite(t, root, "good.md", head, dashNow.Add(time.Minute))
		locked := dashResearchWrite(t, root, "locked.md", head, dashNow)
		realOpen := dashboardResearchOpen
		swapPreplanSeam(t, &dashboardResearchOpen, func(p string) (*os.File, error) {
			if p == locked {
				return nil, errInjected
			}
			return realOpen(p)
		})
		list, warnings := dashboardResearch(root)
		if len(warnings) != 0 {
			t.Errorf("warnings = %q, want none", warnings)
		}
		if len(list) != 2 {
			t.Fatalf("list = %+v, want 2 rows (good %s)", list, good)
		}
		if list[0].Slug != "good" || list[0].Unread || list[0].Status != "complete" {
			t.Errorf("good row = %+v, want read", list[0])
		}
		if list[1].Slug != "locked" || !list[1].Unread || list[1].Topic != "locked" {
			t.Errorf("locked row = %+v, want unread with the file name as topic", list[1])
		}
	})
	t.Run("link and non-regular file skipped", func(t *testing.T) {
		root := t.TempDir()
		dashResearchWrite(t, root, "real.md", dashResearchHeadText("t", "complete", "2026-10-08T13:20:00Z", "user"), dashNow)
		if err := os.MkdirAll(filepath.Join(dashResearchDir(root), "dir.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dashResearchDir(root), "real.md"), filepath.Join(dashResearchDir(root), "ln.md")); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(dashResearchDir(root), "dangling.md")); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		opened := []string{}
		realOpen := dashboardResearchOpen
		swapPreplanSeam(t, &dashboardResearchOpen, func(p string) (*os.File, error) {
			opened = append(opened, filepath.Base(p))
			return realOpen(p)
		})
		list, warnings := dashboardResearch(root)
		if got, want := dashResearchSlugs(list), []string{"real"}; !reflect.DeepEqual(got, want) || len(warnings) != 0 {
			t.Errorf("slugs = %v, warnings = %q, want %v and none", got, warnings, want)
		}
		if !reflect.DeepEqual(opened, []string{"real.md"}) {
			t.Errorf("opened = %v, want only real.md", opened)
		}
	})
}

// TestDashboardResearchPreplanParity sends the states of the read failure
// table that both scans treat alike to dashboardPreplans and dashboardResearch
// and checks the same result and the same warning text after the prefix. The
// two folder names differ in the path of the cause, so the test maps the
// preplan name to the research name before it compares. A head read that fails
// and a link differ on purpose: the preplan list drops the row or follows the
// link, the research list keeps an unread row or skips the link.
func TestDashboardResearchPreplanParity(t *testing.T) {
	fix := func(s string) string { return strings.ReplaceAll(s, paths.PreplanSubdir, paths.ResearchSubdir) }
	states := []struct {
		name  string
		setup func(t *testing.T, root string, folder string)
	}{
		{"folder absent", func(*testing.T, string, string) {}},
		{"folder is a file (list fails)", func(t *testing.T, _ string, folder string) {
			writeFile(t, folder, "not a folder")
		}},
		{"folder is a dangling link", func(t *testing.T, root string, folder string) {
			if err := os.MkdirAll(filepath.Dir(folder), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, "missing-target"), folder); err != nil {
				t.Skipf("symlink not supported: %v", err)
			}
		}},
		{"entry that is a folder named like a file", func(t *testing.T, _ string, folder string) {
			if err := os.MkdirAll(filepath.Join(folder, "x.md"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"non-md file and .md only", func(t *testing.T, _ string, folder string) {
			writeFile(t, filepath.Join(folder, "notes.txt"), "text")
			writeFile(t, filepath.Join(folder, ".md"), "text")
		}},
	}
	for _, s := range states {
		t.Run(s.name, func(t *testing.T) {
			preRoot, resRoot := t.TempDir(), t.TempDir()
			s.setup(t, preRoot, preplanDir(preRoot))
			s.setup(t, resRoot, dashResearchDir(resRoot))

			preList, preWarn := dashboardPreplans(preRoot)
			resList, resWarn := dashboardResearch(resRoot)
			if len(preList) != len(resList) {
				t.Errorf("rows: preplan %d, research %d, want equal", len(preList), len(resList))
			}
			if len(preWarn) != len(resWarn) {
				t.Fatalf("warnings: preplan %q, research %q, want the same count", preWarn, resWarn)
			}
			for i := range preWarn {
				pre := strings.TrimPrefix(preWarn[i], preplanFolderNotReadPrefix)
				res := strings.TrimPrefix(resWarn[i], researchFolderNotReadPrefix)
				if pre == preWarn[i] || res == resWarn[i] {
					t.Errorf("warning %d: preplan %q, research %q, want the folder prefix on both", i, preWarn[i], resWarn[i])
					continue
				}
				// The paths hold the two temp roots, so compare the cause after
				// the last path separator of the folder: the error kind.
				if got, want := causeKind(res), causeKind(fix(pre)); got != want {
					t.Errorf("warning %d: research cause %q, preplan cause %q", i, got, want)
				}
			}
		})
	}
}

// causeKind returns the text after the last ": " of an error text, the part
// that holds the error kind and no path.
func causeKind(s string) string {
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}

// TestDashboardResearchHeadMask checks the copy rule: topic, status, startedAt
// and caller pass items.MaskLine.
func TestDashboardResearchHeadMask(t *testing.T) {
	cases := []struct {
		name  string
		value string
		check func(t *testing.T, got string)
	}{
		{"600 runes cut to 500 with the marker", strings.Repeat("a", 600), func(t *testing.T, got string) {
			if utf8.RuneCountInString(got) != 500 || !strings.HasSuffix(got, "…") {
				t.Errorf("got %d runes, suffix %q, want 500 runes that end in …", utf8.RuneCountInString(got), got[len(got)-3:])
			}
		}},
		{"multi-byte character at rune 499", strings.Repeat("a", 498) + "ä" + strings.Repeat("b", 100), func(t *testing.T, got string) {
			if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 500 {
				t.Errorf("got valid=%v, %d runes, want valid UTF-8 of 500 runes", utf8.ValidString(got), utf8.RuneCountInString(got))
			}
		}},
		{"token is masked", "ghp_" + strings.Repeat("a", 36), func(t *testing.T, got string) {
			if strings.Contains(got, "ghp_"+strings.Repeat("a", 36)) {
				t.Errorf("got %q, want the token masked", got)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dashResearchWrite(t, root, "m.md", dashResearchHeadText(c.value, c.value, c.value, c.value), dashNow)
			list, _ := dashboardResearch(root)
			if len(list) != 1 || list[0].Unread {
				t.Fatalf("list = %+v, want one read row", list)
			}
			r := list[0]
			for field, got := range map[string]string{"topic": r.Topic, "status": r.Status, "startedAt": r.StartedAt, "caller": r.Caller} {
				t.Run(field, func(t *testing.T) { c.check(t, got) })
			}
		})
	}
}

// TestDashboardResearchInSnapshot checks that collectDashboardRepo fills
// repo.Research and appends the folder warning to repo.Warnings.
func TestDashboardResearchInSnapshot(t *testing.T) {
	root := dashRoot(t)
	dashResearchWrite(t, root, "a.md", dashResearchHeadText("a", "complete", "2026-10-08T13:20:00Z", "user"), dashNow)
	repo := collectDashboardRepo(root, dashNow)
	if got, want := dashResearchSlugs(repo.Research), []string{"a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("research slugs = %v, want %v", got, want)
	}

	empty := collectDashboardRepo(dashRoot(t), dashNow)
	if empty.Research == nil || len(empty.Research) != 0 {
		t.Errorf("research = %#v, want empty and not nil", empty.Research)
	}

	bad := dashRoot(t)
	writeFile(t, dashResearchDir(bad), "not a folder")
	repo = collectDashboardRepo(bad, dashNow)
	var found bool
	for _, w := range repo.Warnings {
		found = found || strings.HasPrefix(w, researchFolderNotReadPrefix)
	}
	if !found {
		t.Errorf("warnings = %q, want one %q...", repo.Warnings, researchFolderNotReadPrefix)
	}
}
