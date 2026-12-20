package tools

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// DashboardResearch is one research file of the Research tab. The slug is the
// file name without ".md", so a suffix file (<date>-<topic>.2.md) stays its
// own row. Unread is true when the head of the file gives no status line or no
// started line: the row then keeps the file name as its topic and the page
// shows the label "summary unreadable".
type DashboardResearch struct {
	Slug      string `json:"slug"`
	Topic     string `json:"topic"`
	Status    string `json:"status"`
	StartedAt string `json:"startedAt"`
	Caller    string `json:"caller"`
	Unread    bool   `json:"unread"`
}

// dashboardResearchMax is the number of research files the list keeps, newest
// first.
const dashboardResearchMax = 100

// researchFolderNotReadPrefix starts the warning of a research folder that
// cannot be listed.
const researchFolderNotReadPrefix = "Research folder not read: "

// Seams of the research scan. Tests replace them.
var (
	dashboardResearchReadDir = os.ReadDir // list seam
	dashboardResearchOpen    = os.Open    // head read seam
)

// dashboardResearchFile is one research file that passed the type check.
type dashboardResearchFile struct {
	slug string
	path string // absolute path of the file
	mod  time.Time
}

// dashboardResearch lists the research files of root, newest first and ties by
// file name (newest date first), so the snapshot hash stays the same between
// two polls. The scan reads only the head (researchStatusHeadBytes) of each of
// the newest dashboardResearchMax files. A read problem never fails the list:
// a folder that cannot be listed gives an empty list and one warning, and a
// head that cannot be read gives an unread row. A missing research folder gives
// an empty list and no warning. A link, a folder and any other file that is
// not regular has no row.
//
// list is never nil. Each value copied from a file passes items.MaskLine.
func dashboardResearch(root string) (list []DashboardResearch, warnings []string) {
	list = []DashboardResearch{}
	dir := filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
	entries, err := dashboardResearchReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			warnings = append(warnings, researchFolderNotReadPrefix+items.MaskLine(err.Error()))
		}
		return list, warnings
	}

	var files []dashboardResearchFile
	for _, e := range entries {
		name := e.Name()
		// A notes folder (<stem>.notes) and every other name is skipped.
		if !strings.HasSuffix(name, ".md") || name == ".md" {
			continue
		}
		// The entry type does not follow a link, so a link and a pipe or a
		// device (opening one could block the snapshot) are skipped here.
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue // gone since the listing
		}
		files = append(files, dashboardResearchFile{
			slug: strings.TrimSuffix(name, ".md"),
			path: filepath.Join(dir, name),
			mod:  info.ModTime(),
		})
	}

	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].slug > files[j].slug
	})
	if len(files) > dashboardResearchMax {
		files = files[:dashboardResearchMax]
	}

	for _, f := range files {
		list = append(list, dashboardResearchRow(f))
	}
	return list, warnings
}

// dashboardResearchRow reads the head of one research file into a row. A head
// that cannot be read, or that lacks the status line or the started line, gives
// an unread row with the file name as its topic.
func dashboardResearchRow(f dashboardResearchFile) DashboardResearch {
	unread := DashboardResearch{Slug: f.slug, Topic: items.MaskLine(f.slug), Unread: true}
	head, err := dashboardResearchHead(f.path)
	if err != nil {
		return unread
	}
	// researchParse reads the head bytes, so a Status line inside a code fence
	// does not count. Its warnings and error are not needed: a head that stops
	// inside a fence or a table is normal.
	doc, _, _ := researchParse(head)
	title, started, caller := dashboardResearchHeader(head)
	if doc.Status == "" || started == "" {
		return unread
	}
	topic := title
	if topic == "" {
		topic = f.slug
	}
	return DashboardResearch{
		Slug:      f.slug,
		Topic:     items.MaskLine(topic),
		Status:    items.MaskLine(doc.Status),
		StartedAt: items.MaskLine(started),
		Caller:    items.MaskLine(caller),
	}
}

// dashboardResearchHeader returns the title text, the Started value and the
// Caller value of the head of a research file. A line inside a code fence does
// not count, and the first line of each kind wins.
func dashboardResearchHeader(head []byte) (title, started, caller string) {
	const (
		startedPrefix = "**Started:**"
		callerPrefix  = "**Caller:**"
	)
	var (
		fenceCh   byte
		fenceN    int
		haveTitle bool
	)
	for _, raw := range strings.Split(string(head), "\n") {
		line := strings.TrimRight(raw, "\r")
		ch, n, rest, isFence := researchIsFence(line)
		if fenceCh != 0 {
			if isFence && ch == fenceCh && n >= fenceN && strings.TrimSpace(rest) == "" {
				fenceCh = 0
			}
			continue
		}
		if isFence {
			fenceCh, fenceN = ch, n
			continue
		}
		switch {
		case !haveTitle && strings.HasPrefix(line, researchTitleMarker):
			haveTitle = true
			title = strings.TrimSpace(strings.TrimPrefix(line, researchTitleMarker))
		case started == "" && strings.HasPrefix(line, startedPrefix):
			started = strings.TrimSpace(strings.TrimPrefix(line, startedPrefix))
		case caller == "" && strings.HasPrefix(line, callerPrefix):
			caller = strings.TrimSpace(strings.TrimPrefix(line, callerPrefix))
		}
	}
	return title, started, caller
}

// dashboardResearchHead returns the first researchStatusHeadBytes bytes of the
// file at p, through the dashboardResearchOpen seam. A cut inside a multi-byte
// character drops the broken bytes.
func dashboardResearchHead(p string) ([]byte, error) {
	f, err := dashboardResearchOpen(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, researchStatusHeadBytes))
	if err != nil {
		return nil, err
	}
	return []byte(strings.ToValidUTF8(string(buf), "")), nil
}
