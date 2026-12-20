package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

const (
	testPort    = 7385
	testToken   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testHost    = "127.0.0.1:7385"
	testOrigin  = "http://127.0.0.1:7385"
	testVersion = "v-test"
)

// isolateCacheDir points dashboard.Dir() at a temp directory, so no test
// touches the developer's real ~/.sdlc-cache/dashboard/server.json.
func isolateCacheDir(t *testing.T) {
	t.Helper()
	t.Setenv("SDLC_CACHE_DIR", t.TempDir())
}

// shortTimings shortens the poll and ping intervals for the test and puts
// the old values back after it.
func shortTimings(t *testing.T, poll, ping time.Duration) {
	t.Helper()
	oldPoll, oldPing := snapshotPollInterval, pingInterval
	snapshotPollInterval, pingInterval = poll, ping
	t.Cleanup(func() { snapshotPollInterval, pingInterval = oldPoll, oldPing })
}

// captureStderr sends the package's stderr lines to a buffer for the test.
func captureStderr(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := stderr
	stderr = &buf
	t.Cleanup(func() { stderr = old })
	return &buf
}

// fakeCollector returns a snapshot of one repo whose name the test can
// change. GeneratedAt changes at every call, like the real collector.
type fakeCollector struct {
	mu    sync.Mutex
	repo  string
	calls int
}

func (f *fakeCollector) collect(roots []string, at time.Time) tools.DashboardSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return tools.DashboardSnapshot{
		GeneratedAt: time.Now().Format(time.RFC3339Nano),
		Version:     testVersion,
		Repos:       []tools.DashboardRepo{{Root: strings.Join(roots, ","), Name: f.repo}},
	}
}

func (f *fakeCollector) setRepo(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repo = name
}

func (f *fakeCollector) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// testOptions returns Options with fakes for every dependency. Listen and
// Health fail the test unless the test replaces them.
func testOptions(t *testing.T, c *fakeCollector) Options {
	t.Helper()
	return Options{
		Port:    testPort,
		Version: testVersion,
		Token:   testToken,
		Roots: func(time.Time) ([]dashboard.Root, error) {
			return []dashboard.Root{{Root: "/repo/a"}}, nil
		},
		Collect: c.collect,
		Listen: func(string, string) (net.Listener, error) {
			t.Error("Listen called")
			return nil, errors.New("unexpected Listen")
		},
		Health: func(int, time.Duration) (dashboard.Health, error) {
			t.Error("Health called")
			return dashboard.Health{}, errors.New("unexpected Health")
		},
	}
}

// newTestHandler builds the request handler without a listener.
func newTestHandler(t *testing.T, stop func()) (*handler, *fakeCollector) {
	t.Helper()
	c := &fakeCollector{repo: "a"}
	if stop == nil {
		stop = func() {}
	}
	return newHandler(context.Background(), testOptions(t, c), testToken, 4242, time.Unix(1000, 0).UTC(), stop), c
}

// do sends one request with the given Host to h and returns the recorded
// answer.
func do(h http.Handler, method, path, host string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// fakeActions records the calls of the Archive, ClearCache and
// delete functions and returns the results that the test sets. The
// handler calls them in the goroutine of the test, so the fields need no lock.
type fakeActions struct {
	archiveIn  []tools.ArchiveRunIn
	archiveAt  []time.Time
	archiveOut tools.ArchiveRunOut
	archiveErr error

	clearRoots []string
	clearAt    []time.Time
	clearOut   tools.ClearCacheOut
	clearErr   error

	delPreplan [][2]string // root, slug
	delOut     tools.DashboardDeleteOut
	delErr     error

	// The status, History delete and wait dismiss functions share delErr and
	// delOut (statusOut for the status function) with the delete functions.
	statusArgs [][3]string // root, slug, status
	statusOut  tools.DashboardPreplanStatusOut
	// The research delete and research status functions share delErr, delOut and
	// statusOut with the preplan functions.
	delResearch    [][2]string // root, slug
	researchStatus [][3]string // root, slug, status
	runsArgs       []fakeRunsCall
	waitArgs       [][4]string // root, kind, sessionID, toolUseID

	// The run and session detail functions share detailErr.
	runDetailCalls     []fakeDetailCall
	runDetailOut       tools.DashboardRunDetailOut
	sessionDetailCalls []fakeDetailCall
	sessionDetailOut   tools.DashboardSessionDetailOut
	detailErr          error
}

// fakeDetailCall is one call of the RunDetail or SessionDetail function of the
// fake.
type fakeDetailCall struct {
	root, id string
	at       time.Time
}

// fakeRunsCall is one call of the DeleteRuns function of the fake.
type fakeRunsCall struct {
	root string
	rows []tools.DashboardRunKey
}

// archive is the Archive function of the fake: it records the call.
func (f *fakeActions) archive(in tools.ArchiveRunIn, at time.Time) (tools.ArchiveRunOut, error) {
	f.archiveIn = append(f.archiveIn, in)
	f.archiveAt = append(f.archiveAt, at)
	return f.archiveOut, f.archiveErr
}

// clear is the ClearCache function of the fake: it records the call.
func (f *fakeActions) clear(root string, at time.Time) (tools.ClearCacheOut, error) {
	f.clearRoots = append(f.clearRoots, root)
	f.clearAt = append(f.clearAt, at)
	return f.clearOut, f.clearErr
}

// deletePreplan is the DeletePreplan function of the fake: it records the call.
func (f *fakeActions) deletePreplan(root, slug string) (tools.DashboardDeleteOut, error) {
	f.delPreplan = append(f.delPreplan, [2]string{root, slug})
	return f.delOut, f.delErr
}

// setPreplanStatus is the SetPreplanStatus function of the fake: it records
// the call.
func (f *fakeActions) setPreplanStatus(root, slug, status string) (tools.DashboardPreplanStatusOut, error) {
	f.statusArgs = append(f.statusArgs, [3]string{root, slug, status})
	return f.statusOut, f.delErr
}

// deleteResearch is the DeleteResearch function of the fake: it records the
// call.
func (f *fakeActions) deleteResearch(root, slug string) (tools.DashboardDeleteOut, error) {
	f.delResearch = append(f.delResearch, [2]string{root, slug})
	return f.delOut, f.delErr
}

// setResearchStatus is the SetResearchStatus function of the fake: it records
// the call.
func (f *fakeActions) setResearchStatus(root, slug, status string) (tools.DashboardPreplanStatusOut, error) {
	f.researchStatus = append(f.researchStatus, [3]string{root, slug, status})
	return f.statusOut, f.delErr
}

// deleteRuns is the DeleteRuns function of the fake: it records the call.
func (f *fakeActions) deleteRuns(root string, rows []tools.DashboardRunKey) (tools.DashboardDeleteOut, error) {
	f.runsArgs = append(f.runsArgs, fakeRunsCall{root: root, rows: rows})
	return f.delOut, f.delErr
}

// dismissWait is the DismissWait function of the fake: it records the call.
func (f *fakeActions) dismissWait(root, kind, sessionID, toolUseID string) (tools.DashboardDeleteOut, error) {
	f.waitArgs = append(f.waitArgs, [4]string{root, kind, sessionID, toolUseID})
	return f.delOut, f.delErr
}

// runDetail is the RunDetail function of the fake: it records the call.
func (f *fakeActions) runDetail(root, id string, at time.Time) (tools.DashboardRunDetailOut, error) {
	f.runDetailCalls = append(f.runDetailCalls, fakeDetailCall{root: root, id: id, at: at})
	return f.runDetailOut, f.detailErr
}

// sessionDetail is the SessionDetail function of the fake: it records the call.
func (f *fakeActions) sessionDetail(root, id string, at time.Time) (tools.DashboardSessionDetailOut, error) {
	f.sessionDetailCalls = append(f.sessionDetailCalls, fakeDetailCall{root: root, id: id, at: at})
	return f.sessionDetailOut, f.detailErr
}

// calls returns the number of calls to all ten functions.
func (f *fakeActions) calls() int {
	return len(f.archiveIn) + len(f.clearRoots) +
		len(f.delPreplan) + len(f.delResearch) + len(f.researchStatus) +
		len(f.statusArgs) + len(f.runsArgs) + len(f.waitArgs) +
		len(f.runDetailCalls) + len(f.sessionDetailCalls)
}

// newActionHandler builds a request handler whose archive, clear,
// delete, status and dismiss functions are the ones of f. The only registered repo is /repo/a.
func newActionHandler(t *testing.T, f *fakeActions) *handler {
	t.Helper()
	o := testOptions(t, &fakeCollector{repo: "a"})
	o.Archive, o.ClearCache = f.archive, f.clear
	o.DeletePreplan = f.deletePreplan
	o.DeleteResearch, o.SetResearchStatus = f.deleteResearch, f.setResearchStatus
	o.SetPreplanStatus, o.DeleteRuns, o.DismissWait = f.setPreplanStatus, f.deleteRuns, f.dismissWait
	return newHandler(context.Background(), o, testToken, 4242, time.Unix(1000, 0).UTC(), func() {})
}

// mutationHeader returns the headers that the page sends with a request that
// changes files: the Origin of the server, its token and a JSON body type.
func mutationHeader() map[string]string {
	return map[string]string{"Origin": testOrigin, tokenHeader: testToken, "Content-Type": "application/json"}
}

// postJSON sends one POST with a body and the given headers to h and returns
// the recorded answer.
func postJSON(h http.Handler, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = testHost
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// guardErrorText is the message and the suggestion of each error code that
// guardMutation writes. wantAPIError checks them for these codes.
var guardErrorText = map[string]struct{ message, suggestion string }{
	"FORBIDDEN_ORIGIN": {"Forbidden origin", "Open the dashboard from its own URL."},
	"FORBIDDEN_TOKEN":  {"Forbidden token", "Reload the page to get a new token."},
	"BAD_CONTENT_TYPE": {"Content type must be application/json", "Send the body as application/json."},
	"BODY_TOO_LARGE":   {"Request body is too large", "Send a body of at most 8 KiB."},
	"BAD_BODY":         {"Request body could not be read", "Send the body again."},
}

// wantAPIError fails the test unless rec holds the JSON error body of
// writeAPIError with the given status and code, a message and a suggestion.
// For a code of guardErrorText it also checks the message and the suggestion
// text. It returns the decoded error for further checks.
func wantAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) apiErrorBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d; want %d (body %q)", rec.Code, status, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q; want application/json", got)
	}
	var body apiErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	if body.Error.Code != code || body.Error.Message == "" || body.Error.Suggestion == "" {
		t.Errorf("error = %+v; want code %s with message and suggestion", body.Error, code)
	}
	if want, ok := guardErrorText[code]; ok {
		if body.Error.Message != want.message || body.Error.Suggestion != want.suggestion {
			t.Errorf("error = %+v; want message %q and suggestion %q", body.Error, want.message, want.suggestion)
		}
	}
	return body
}

// repoNotFoundMessage is the message of the REPO_NOT_FOUND error for repo.
func repoNotFoundMessage(repo string) string {
	return fmt.Sprintf("Repo %q is not a repo that the dashboard shows", repo)
}

// archiveError returns an ArchiveError of the given code whose message and
// suggestion name the code.
func archiveError(code string) *tools.ArchiveError {
	return &tools.ArchiveError{Code: code, Message: "message of " + code, Suggestion: "suggestion of " + code}
}

func TestParseServeArgs(t *testing.T) {
	good := []struct {
		args []string
		want int
	}{
		{nil, DefaultPort},
		{[]string{"--port", "8080"}, 8080},
		{[]string{"--port=1024"}, 1024},
		{[]string{"-port", "65535"}, 65535},
	}
	for _, tc := range good {
		got, err := ParseServeArgs(tc.args)
		if err != nil || got != tc.want {
			t.Errorf("ParseServeArgs(%q) = %d, %v; want %d, nil", tc.args, got, err, tc.want)
		}
	}

	bad := [][]string{
		{"--port", "1023"},
		{"--port", "65536"},
		{"--port", "0"},
		{"--port", "-1"},
		{"--port", "abc"},
		{"--port", "80.5"},
		{"--port="},
	}
	for _, args := range bad {
		_, err := ParseServeArgs(args)
		if err == nil || err.Error() != "sdlc dashboard: --port must be 1024-65535" {
			t.Errorf("ParseServeArgs(%q) error = %v; want the exact port error", args, err)
		}
	}

	for _, args := range [][]string{{"--nope"}, {"extra"}} {
		_, err := ParseServeArgs(args)
		if err == nil || err.Error() != UsageError {
			t.Errorf("ParseServeArgs(%q) error = %v; want %q", args, err, UsageError)
		}
	}
}

func TestServe_BadPortExits2WithoutListen(t *testing.T) {
	isolateCacheDir(t)
	for _, port := range []int{0, 80, 1023, 65536} {
		errOut := captureStderr(t)
		o := testOptions(t, &fakeCollector{})
		o.Port = port
		if got := Serve(context.Background(), o); got != 2 {
			t.Errorf("Serve(port %d) = %d; want 2", port, got)
		}
		if got := errOut.String(); got != "sdlc dashboard: --port must be 1024-65535\n" {
			t.Errorf("stderr = %q; want the exact port error line", got)
		}
	}
	if _, err := dashboard.ReadServerRecord(); !errors.Is(err, dashboard.ErrNoServer) {
		t.Errorf("server.json written after a bad port: %v", err)
	}
}

func TestServe_BusyPort(t *testing.T) {
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	cases := []struct {
		name      string
		healthErr error
		want      int
	}{
		{"sdlc server answers", nil, 0},
		{"another program holds the port", errors.New("connection refused"), 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateCacheDir(t)
			errOut := captureStderr(t)
			o := testOptions(t, &fakeCollector{})
			var healthPort int
			o.Listen = func(network, addr string) (net.Listener, error) {
				if network != "tcp" || addr != testHost {
					t.Errorf("Listen(%q, %q); want tcp, %s", network, addr, testHost)
				}
				return nil, inUse
			}
			o.Health = func(port int, _ time.Duration) (dashboard.Health, error) {
				healthPort = port
				if tc.healthErr != nil {
					return dashboard.Health{}, tc.healthErr
				}
				return dashboard.Health{PID: 99, Version: "v-other"}, nil
			}
			if got := Serve(context.Background(), o); got != tc.want {
				t.Fatalf("Serve = %d; want %d", got, tc.want)
			}
			if healthPort != testPort {
				t.Errorf("Health port = %d; want %d", healthPort, testPort)
			}
			if tc.want == 3 && !strings.Contains(errOut.String(), "in use by another program") {
				t.Errorf("stderr = %q; want an in-use line", errOut.String())
			}
			if _, err := dashboard.ReadServerRecord(); !errors.Is(err, dashboard.ErrNoServer) {
				t.Errorf("server.json written on a busy port: %v", err)
			}
		})
	}
}

func TestHandler_HostCheck(t *testing.T) {
	h, _ := newTestHandler(t, nil)
	paths := []struct{ method, path string }{
		{"GET", "/"},
		{"GET", "/static/app.css"},
		{"GET", "/api/snapshot"},
		{"GET", "/api/health"},
		{"POST", "/api/stop"},
		{"POST", "/api/run-archive"},
		{"POST", "/api/cache-clear"},
		{"POST", "/api/preplan-delete"},
		{"POST", "/api/preplan-status"},
		{"POST", "/api/research-delete"},
		{"POST", "/api/research-status"},
		{"POST", "/api/history-delete"},
		{"POST", "/api/wait-dismiss"},
		{"GET", "/api/setup-fields"},
		{"GET", "/api/setup-state?repo=%2Frepo%2Fa"},
		{"POST", "/api/setup-save"},
		{"POST", "/api/setup-create"},
		{"GET", "/api/item?repo=%2Frepo%2Fa&id=20261213T101500Z-3f9a1c"},
		{"POST", "/api/item-save"},
		{"POST", "/api/item-delete"},
		{"GET", "/nope"},
	}
	for _, host := range []string{"evil.example:7385", "127.0.0.1:9999", "localhost", "127.0.0.1", ""} {
		for _, p := range paths {
			rec := do(h, p.method, p.path, host, map[string]string{"Origin": testOrigin, tokenHeader: testToken})
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s Host %q = %d; want 403", p.method, p.path, host, rec.Code)
			}
		}
	}
	for _, host := range []string{"127.0.0.1:7385", "localhost:7385"} {
		if rec := do(h, "GET", "/api/health", host, nil); rec.Code != http.StatusOK {
			t.Errorf("GET /api/health Host %q = %d; want 200", host, rec.Code)
		}
	}
}

func TestHandler_Routes(t *testing.T) {
	h, _ := newTestHandler(t, nil)
	cases := []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200},
		{"GET", "/static/app.css", 200},
		{"GET", "/static/app.js", 200},
		{"GET", "/static/view.js", 200},
		{"GET", "/static/render.js", 200},
		{"GET", "/static/fonts/BarlowSemiCondensed-SemiBold.woff2", 200},
		{"GET", "/api/snapshot", 200},
		{"GET", "/api/health", 200},
		// testOptions leaves Stats nil: the route answers 500 NOT_CONFIGURED.
		{"GET", "/api/stats", 500},
		{"GET", "/static/missing.js", 404},
		{"GET", "/static/", 404},
		{"GET", "/static/fonts/", 404},
		{"GET", "/nope", 404},
		{"GET", "/api/nope", 404},
		// The three routes of the old item lists are gone: no redirect, no 405.
		{"POST", "/api/deferred-delete", 404},
		{"POST", "/api/learning-delete", 404},
		{"GET", "/api/learning?repo=%2Frepo%2Fa&date=2026-10-08&heading=x", 404},
		{"POST", "/", 405},
		{"POST", "/api/snapshot", 405},
		{"POST", "/api/stats", 405},
		{"DELETE", "/api/stats", 405},
		{"POST", "/api/events", 405},
		{"DELETE", "/api/health", 405},
		{"GET", "/api/stop", 405},
		{"PUT", "/api/stop", 405},
		{"GET", "/api/run-archive", 405},
		{"PUT", "/api/run-archive", 405},
		{"DELETE", "/api/run-archive", 405},
		{"GET", "/api/cache-clear", 405},
		{"PUT", "/api/cache-clear", 405},
		{"DELETE", "/api/cache-clear", 405},
		{"GET", "/api/preplan-delete", 405},
		{"PUT", "/api/preplan-delete", 405},
		{"DELETE", "/api/preplan-delete", 405},
		{"GET", "/api/preplan-status", 405},
		{"PUT", "/api/preplan-status", 405},
		{"DELETE", "/api/preplan-status", 405},
		{"GET", "/api/research-delete", 405},
		{"PUT", "/api/research-delete", 405},
		{"DELETE", "/api/research-delete", 405},
		{"GET", "/api/research-status", 405},
		{"PUT", "/api/research-status", 405},
		{"DELETE", "/api/research-status", 405},
		{"GET", "/api/history-delete", 405},
		{"PUT", "/api/history-delete", 405},
		{"DELETE", "/api/history-delete", 405},
		{"GET", "/api/wait-dismiss", 405},
		{"PUT", "/api/wait-dismiss", 405},
		{"DELETE", "/api/wait-dismiss", 405},
		{"POST", "/api/setup-fields", 405},
		{"POST", "/api/setup-state", 405},
		{"GET", "/api/setup-save", 405},
		{"PUT", "/api/setup-save", 405},
		{"GET", "/api/setup-create", 405},
		{"PUT", "/api/setup-create", 405},
		{"POST", "/api/item", 405},
		{"PUT", "/api/item", 405},
		{"DELETE", "/api/item", 405},
		{"GET", "/api/item-save", 405},
		{"PUT", "/api/item-save", 405},
		{"GET", "/api/item-delete", 405},
		{"PUT", "/api/item-delete", 405},
	}
	for _, tc := range cases {
		if rec := do(h, tc.method, tc.path, testHost, nil); rec.Code != tc.want {
			t.Errorf("%s %s = %d; want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

// TestHandler_RoutesStats pins GET /api/stats: with Options.Stats set it answers 200
// with the stats of the registered roots at the server time; with Stats nil it
// answers 500 NOT_CONFIGURED.
func TestHandler_RoutesStats(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		at := time.Date(2026, 12, 14, 8, 12, 28, 0, time.UTC)
		prev := now
		now = func() time.Time { return at }
		t.Cleanup(func() { now = prev })
		o := testOptions(t, &fakeCollector{repo: "a"})
		var gotRoots []string
		var gotAt time.Time
		o.Stats = func(roots []string, t time.Time) tools.DashboardStatsOut {
			gotRoots, gotAt = roots, t
			return tools.DashboardStatsOut{GeneratedAt: t.Format(time.RFC3339), Repos: []tools.DashboardStatsRepo{}}
		}
		h := newHandler(context.Background(), o, testToken, 4242, time.Unix(1000, 0).UTC(), func() {})
		rec := do(h, "GET", "/api/stats", testHost, nil)
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var out tools.DashboardStatsOut
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
		if out.GeneratedAt != "2026-12-14T08:12:28Z" {
			t.Errorf("generatedAt = %q; want the server time", out.GeneratedAt)
		}
		if !reflect.DeepEqual(gotRoots, []string{"/repo/a"}) || !gotAt.Equal(at) {
			t.Errorf("Stats got roots %v at %v; want [/repo/a] at %v", gotRoots, gotAt, at)
		}
	})
	t.Run("nil", func(t *testing.T) {
		h, _ := newTestHandler(t, nil)
		wantAPIError(t, do(h, "GET", "/api/stats", testHost, nil), 500, codeNotConfigured)
	})
}

func TestHandler_HealthAndSnapshot(t *testing.T) {
	h, _ := newTestHandler(t, nil)

	rec := do(h, "GET", "/api/health", testHost, nil)
	var health dashboard.Health
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("health body %q: %v", rec.Body.String(), err)
	}
	want := dashboard.Health{PID: 4242, Version: testVersion, StartedAt: time.Unix(1000, 0).UTC()}
	if !health.StartedAt.Equal(want.StartedAt) || health.PID != want.PID || health.Version != want.Version {
		t.Errorf("health = %+v; want %+v", health, want)
	}

	rec = do(h, "GET", "/api/snapshot", testHost, nil)
	var snap tools.DashboardSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("snapshot body %q: %v", rec.Body.String(), err)
	}
	if len(snap.Repos) != 1 || snap.Repos[0].Root != "/repo/a" || snap.Version != testVersion {
		t.Errorf("snapshot = %+v; want one repo /repo/a of %s", snap, testVersion)
	}
}

func TestNewToken(t *testing.T) {
	a, b := NewToken(), NewToken()
	for _, tok := range []string{a, b} {
		raw, err := hex.DecodeString(tok)
		if err != nil || len(raw) != 32 || len(tok) != 64 {
			t.Errorf("NewToken() = %q; want 64 hex chars (32 bytes)", tok)
		}
	}
	if a == b {
		t.Error("two NewToken calls returned the same token")
	}
}

func TestHandler_TokenOnlyInIndex(t *testing.T) {
	h, _ := newTestHandler(t, nil)

	rec := do(h, "GET", "/", testHost, nil)
	body := rec.Body.String()
	if !strings.Contains(body, `<meta name="sdlc-token" content="`+testToken+`">`) {
		t.Errorf("GET / has no token meta tag:\n%s", body)
	}
	if strings.Contains(body, tokenPlaceholder) {
		t.Error("GET / still holds the token placeholder")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET / Cache-Control = %q; want no-store", got)
	}

	others := []struct{ method, path, host string }{
		{"GET", "/static/app.js", testHost},
		{"GET", "/static/view.js", testHost},
		{"GET", "/static/render.js", testHost},
		{"GET", "/static/index.html", testHost},
		{"GET", "/api/snapshot", testHost},
		{"GET", "/api/health", testHost},
		{"GET", "/nope", testHost},
		{"GET", "/api/stop", testHost},
		{"POST", "/api/stop", testHost},
		{"GET", "/api/run-archive", testHost},
		{"POST", "/api/run-archive", testHost},
		{"GET", "/api/cache-clear", testHost},
		{"POST", "/api/cache-clear", testHost},
		{"GET", "/api/preplan-delete", testHost},
		{"POST", "/api/preplan-delete", testHost},
		{"GET", "/api/preplan-status", testHost},
		{"POST", "/api/preplan-status", testHost},
		{"GET", "/api/research-delete", testHost},
		{"POST", "/api/research-delete", testHost},
		{"GET", "/api/research-status", testHost},
		{"POST", "/api/research-status", testHost},
		{"GET", "/api/history-delete", testHost},
		{"POST", "/api/history-delete", testHost},
		{"GET", "/api/wait-dismiss", testHost},
		{"POST", "/api/wait-dismiss", testHost},
		{"GET", "/", "evil.example:7385"},
	}
	for _, o := range others {
		rec := do(h, o.method, o.path, o.host, nil)
		if strings.Contains(rec.Body.String(), testToken) {
			t.Errorf("%s %s (Host %s) body holds the token", o.method, o.path, o.host)
		}
		for k, vs := range rec.Header() {
			for _, v := range vs {
				if strings.Contains(v, testToken) {
					t.Errorf("%s %s header %s holds the token", o.method, o.path, k)
				}
			}
		}
	}

	// The routes that call a function also hold back the token when they work
	// and when their functions fail.
	for _, failing := range []bool{false, true} {
		f := &fakeActions{}
		if failing {
			f.archiveErr, f.clearErr = errors.New("boom"), errors.New("boom")
			f.delErr = errors.New("boom")
		}
		ah := newActionHandler(t, f)
		captureStderr(t)
		recs := map[string]*httptest.ResponseRecorder{
			"POST /api/run-archive":     postJSON(ah, "/api/run-archive", `{"repo":"/repo/a","runId":"r1"}`, mutationHeader()),
			"POST /api/cache-clear":     postJSON(ah, "/api/cache-clear", `{"repo":"/repo/a"}`, mutationHeader()),
			"POST /api/preplan-delete":  postJSON(ah, "/api/preplan-delete", `{"repo":"/repo/a","slug":"auth-flow"}`, mutationHeader()),
			"POST /api/preplan-status":  postJSON(ah, "/api/preplan-status", `{"repo":"/repo/a","slug":"auth-flow","status":"paused"}`, mutationHeader()),
			"POST /api/research-delete": postJSON(ah, "/api/research-delete", `{"repo":"/repo/a","slug":"2026-12-20-x"}`, mutationHeader()),
			"POST /api/research-status": postJSON(ah, "/api/research-status", `{"repo":"/repo/a","slug":"2026-12-20-x","status":"paused"}`, mutationHeader()),
			"POST /api/history-delete":  postJSON(ah, "/api/history-delete", `{"repo":"/repo/a","rows":[{"kind":"plan","branch":"feat/x","endedAt":"2026-10-01T10:00:00Z"}]}`, mutationHeader()),
			"POST /api/wait-dismiss":    postJSON(ah, "/api/wait-dismiss", `{"repo":"/repo/a","kind":"question","sessionId":"s1","toolUseId":"t1"}`, mutationHeader()),
		}
		for name, rec := range recs {
			if strings.Contains(rec.Body.String(), testToken) {
				t.Errorf("%s (failing=%v) body holds the token", name, failing)
			}
			for k, vs := range rec.Header() {
				for _, v := range vs {
					if strings.Contains(v, testToken) {
						t.Errorf("%s (failing=%v) header %s holds the token", name, failing, k)
					}
				}
			}
		}
	}
}

func TestHandler_StopChecks(t *testing.T) {
	cases := []struct {
		name   string
		header map[string]string
		want   int
	}{
		{"good origin and token", map[string]string{"Origin": testOrigin, tokenHeader: testToken}, 202},
		{"localhost origin", map[string]string{"Origin": "http://localhost:7385", tokenHeader: testToken}, 202},
		{"missing origin", map[string]string{tokenHeader: testToken}, 403},
		{"foreign origin", map[string]string{"Origin": "http://evil.example", tokenHeader: testToken}, 403},
		{"origin of another port", map[string]string{"Origin": "http://127.0.0.1:9999", tokenHeader: testToken}, 403},
		{"https origin", map[string]string{"Origin": "https://127.0.0.1:7385", tokenHeader: testToken}, 403},
		{"missing token", map[string]string{"Origin": testOrigin}, 403},
		{"wrong token", map[string]string{"Origin": testOrigin, tokenHeader: strings.Repeat("f", 64)}, 403},
		{"token prefix", map[string]string{"Origin": testOrigin, tokenHeader: testToken[:63]}, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stops int
			h, _ := newTestHandler(t, func() { stops++ })
			rec := do(h, "POST", "/api/stop", testHost, tc.header)
			if rec.Code != tc.want {
				t.Fatalf("POST /api/stop = %d; want %d", rec.Code, tc.want)
			}
			wantStops := 0
			if tc.want == 202 {
				wantStops = 1
				if got := strings.TrimSpace(rec.Body.String()); got != `{"stopping":true}` {
					t.Errorf("body = %q; want {\"stopping\":true}", got)
				}
			}
			if stops != wantStops {
				t.Errorf("stop calls = %d; want %d", stops, wantStops)
			}
		})
	}
}

// TestStopUsesConstantTimeCompare is a tripwire: the guardMutation token compare must
// stay constant-time, so its timing tells nothing about the token.
func TestStopUsesConstantTimeCompare(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(h.token))") {
		t.Error("guardMutation no longer compares the token with crypto/subtle.ConstantTimeCompare")
	}
}

// apiErrorBody is the JSON error body of writeAPIError.
type apiErrorBody struct {
	Error struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		Suggestion string `json:"suggestion"`
	} `json:"error"`
}

// TestHandler_StopErrorBodyIsJSON pins the stop route's error body: same
// status codes as before, JSON code, message and suggestion instead of text.
func TestHandler_StopErrorBodyIsJSON(t *testing.T) {
	cases := []struct {
		name   string
		header map[string]string
		code   string
	}{
		{"foreign origin", map[string]string{"Origin": "http://evil.example", tokenHeader: testToken}, "FORBIDDEN_ORIGIN"},
		{"wrong token", map[string]string{"Origin": testOrigin, tokenHeader: strings.Repeat("f", 64)}, "FORBIDDEN_TOKEN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHandler(t, nil)
			rec := do(h, "POST", "/api/stop", testHost, tc.header)
			wantAPIError(t, rec, http.StatusForbidden, tc.code)
		})
	}
}

// TestHandler_GuardMutation runs guardMutation with needsBody on a probe
// route that echoes the body it reads after the guard passes.
func TestHandler_GuardMutation(t *testing.T) {
	good := map[string]string{"Origin": testOrigin, tokenHeader: testToken, "Content-Type": "application/json"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for hk, hv := range good {
			m[hk] = hv
		}
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name      string
		header    map[string]string
		body      string
		needsBody bool
		wantCode  int
		wantErr   string
	}{
		{"json body passes", good, `{"repo":"/r"}`, true, 200, ""},
		{"json with charset passes", with("Content-Type", "application/json; charset=utf-8"), `{}`, true, 200, ""},
		{"body of exactly 8 KiB passes", good, strings.Repeat("a", maxMutationBody), true, 200, ""},
		{"empty body passes", good, "", true, 200, ""},
		{"missing content type", with("Content-Type", ""), `{}`, true, 415, "BAD_CONTENT_TYPE"},
		{"text content type", with("Content-Type", "text/plain"), `{}`, true, 415, "BAD_CONTENT_TYPE"},
		{"json lookalike content type", with("Content-Type", "application/jsonx"), `{}`, true, 415, "BAD_CONTENT_TYPE"},
		{"unparsable content type", with("Content-Type", "application/json;;="), `{}`, true, 415, "BAD_CONTENT_TYPE"},
		{"body over 8 KiB", good, strings.Repeat("a", maxMutationBody+1), true, 413, "BODY_TOO_LARGE"},
		{"no body check without needsBody", with("Content-Type", ""), strings.Repeat("a", maxMutationBody+1), false, 200, ""},
		{"foreign origin wins over body checks", with("Origin", "http://evil.example"), `{}`, true, 403, "FORBIDDEN_ORIGIN"},
		{"wrong token wins over body checks", with(tokenHeader, strings.Repeat("f", 64)), `{}`, true, 403, "FORBIDDEN_TOKEN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHandler(t, nil)
			var echoed string
			probe := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !h.guardMutation(w, r, tc.needsBody) {
					return
				}
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body after guard: %v", err)
				}
				echoed = string(b)
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequest("POST", "/probe", strings.NewReader(tc.body))
			req.Host = testHost
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			probe.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d; want %d (body %q)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantErr == "" {
				if echoed != tc.body {
					t.Errorf("body after guard has %d bytes; want %d", len(echoed), len(tc.body))
				}
				return
			}
			wantAPIError(t, rec, tc.wantCode, tc.wantErr)
		})
	}

	// A body read that fails with an error other than *http.MaxBytesError is
	// a 400 BAD_BODY, and the route never runs.
	t.Run("body read error", func(t *testing.T) {
		h, _ := newTestHandler(t, nil)
		passed := false
		probe := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			passed = h.guardMutation(w, r, true)
		})
		req := httptest.NewRequest("POST", "/probe", iotest.ErrReader(errors.New("connection reset")))
		req.Host = testHost
		for k, v := range good {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		probe.ServeHTTP(rec, req)
		if passed {
			t.Error("guardMutation passed a body that could not be read")
		}
		wantAPIError(t, rec, http.StatusBadRequest, "BAD_BODY")
	})
}

// TestHandler_ArchiveClearGuards pins the checks of the eight routes that
// change files: a request without the Origin or the token of the server, or
// with a wrong body type or size, is refused and calls nothing.
func TestHandler_ArchiveClearGuards(t *testing.T) {
	routes := []struct{ path, body string }{
		{"/api/run-archive", `{"repo":"/repo/a","runId":"run-1"}`},
		{"/api/cache-clear", `{"repo":"/repo/a"}`},
		{"/api/preplan-delete", `{"repo":"/repo/a","slug":"auth-flow"}`},
		{"/api/preplan-status", `{"repo":"/repo/a","slug":"auth-flow","status":"paused"}`},
		{"/api/research-delete", `{"repo":"/repo/a","slug":"2026-12-20-x"}`},
		{"/api/research-status", `{"repo":"/repo/a","slug":"2026-12-20-x","status":"paused"}`},
		{"/api/history-delete", `{"repo":"/repo/a","rows":[{"kind":"plan","branch":"feat/x","endedAt":"2026-10-01T10:00:00Z"}]}`},
		{"/api/wait-dismiss", `{"repo":"/repo/a","kind":"question","sessionId":"s1","toolUseId":"t1"}`},
	}
	with := func(k, v string) map[string]string {
		m := mutationHeader()
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name   string
		header map[string]string
		pad    int
		status int
		code   string
	}{
		{"good request passes", mutationHeader(), 0, 200, ""},
		{"localhost origin passes", with("Origin", "http://localhost:7385"), 0, 200, ""},
		{"missing origin", with("Origin", ""), 0, 403, "FORBIDDEN_ORIGIN"},
		{"foreign origin", with("Origin", "http://evil.example"), 0, 403, "FORBIDDEN_ORIGIN"},
		{"origin of another port", with("Origin", "http://127.0.0.1:9999"), 0, 403, "FORBIDDEN_ORIGIN"},
		{"missing token", with(tokenHeader, ""), 0, 403, "FORBIDDEN_TOKEN"},
		{"wrong token", with(tokenHeader, strings.Repeat("f", 64)), 0, 403, "FORBIDDEN_TOKEN"},
		{"token prefix", with(tokenHeader, testToken[:63]), 0, 403, "FORBIDDEN_TOKEN"},
		{"missing content type", with("Content-Type", ""), 0, 415, "BAD_CONTENT_TYPE"},
		{"text content type", with("Content-Type", "text/plain"), 0, 415, "BAD_CONTENT_TYPE"},
		{"body over 8 KiB", mutationHeader(), maxMutationBody + 1, 413, "BODY_TOO_LARGE"},
	}
	for _, rt := range routes {
		for _, tc := range cases {
			t.Run(strings.TrimPrefix(rt.path, "/api/")+" "+tc.name, func(t *testing.T) {
				f := &fakeActions{}
				h := newActionHandler(t, f)
				body := rt.body + strings.Repeat(" ", tc.pad)
				rec := postJSON(h, rt.path, body, tc.header)
				if tc.code == "" {
					if rec.Code != tc.status {
						t.Fatalf("POST %s = %d; want %d (body %q)", rt.path, rec.Code, tc.status, rec.Body.String())
					}
					if f.calls() != 1 {
						t.Errorf("calls = %d; want 1", f.calls())
					}
					return
				}
				wantAPIError(t, rec, tc.status, tc.code)
				if f.calls() != 0 {
					t.Errorf("a refused request made %d calls; want 0", f.calls())
				}
			})
		}
	}
}

// archiveBadRequestMessage is the BAD_REQUEST message of each 400 case of
// TestHandler_RunArchive that the server raises itself.
var archiveBadRequestMessage = map[string]string{
	"body is not JSON":           "Request body is not a JSON object with the fields of the route",
	"body is empty":              "Request body is not a JSON object with the fields of the route",
	"body is a JSON array":       "Request body is not a JSON object with the fields of the route",
	"body is JSON null":          "The runId field is required",
	"repo missing":               "The repo field is required",
	"repo empty":                 "The repo field is required",
	"repo is a number":           "Request body is not a JSON object with the fields of the route",
	"runId missing":              "The runId field is required",
	"runId empty":                "The runId field is required",
	"confirmStalled is a string": "Request body is not a JSON object with the fields of the route",
	"confirmStalled is a number": "Request body is not a JSON object with the fields of the route",
}

// TestHandler_RunArchive pins the request parse and the status table of
// POST /api/run-archive.
func TestHandler_RunArchive(t *testing.T) {
	okIn := tools.ArchiveRunIn{Root: "/repo/a", RunID: "run-1"}
	okBody := `{"repo":"/repo/a","runId":"run-1"}`
	cases := []struct {
		name   string
		body   string
		err    error
		status int
		code   string
		wantIn *tools.ArchiveRunIn // nil: Archive must not be called
	}{
		{"ok", okBody, nil, 200, "", &okIn},
		{"ok with confirmStalled", `{"repo":"/repo/a","runId":"run-1","confirmStalled":true}`, nil, 200, "",
			&tools.ArchiveRunIn{Root: "/repo/a", RunID: "run-1", ConfirmStalled: true}},
		{"ok with confirmStalled false", `{"repo":"/repo/a","runId":"run-1","confirmStalled":false}`, nil, 200, "", &okIn},
		{"repo is cleaned to the display root", `{"repo":"/repo/a/","runId":"run-1"}`, nil, 200, "", &okIn},

		{"body is not JSON", `{"repo":`, nil, 400, codeBadRequest, nil},
		{"body is empty", ``, nil, 400, codeBadRequest, nil},
		{"body is a JSON array", `[]`, nil, 400, codeBadRequest, nil},
		{"body is JSON null", `null`, nil, 400, codeBadRequest, nil},
		{"repo missing", `{"runId":"run-1"}`, nil, 400, codeBadRequest, nil},
		{"repo empty", `{"repo":"","runId":"run-1"}`, nil, 400, codeBadRequest, nil},
		{"repo is a number", `{"repo":7,"runId":"run-1"}`, nil, 400, codeBadRequest, nil},
		{"runId missing", `{"repo":"/repo/a"}`, nil, 400, codeBadRequest, nil},
		{"runId empty", `{"repo":"/repo/a","runId":""}`, nil, 400, codeBadRequest, nil},
		{"confirmStalled is a string", `{"repo":"/repo/a","runId":"run-1","confirmStalled":"true"}`, nil, 400, codeBadRequest, nil},
		{"confirmStalled is a number", `{"repo":"/repo/a","runId":"run-1","confirmStalled":1}`, nil, 400, codeBadRequest, nil},

		{"repo is not a display root", `{"repo":"/repo/other","runId":"run-1"}`, nil, 404, codeRepoNotFound, nil},
		{"repo is a parent of a display root", `{"repo":"/repo","runId":"run-1"}`, nil, 404, codeRepoNotFound, nil},

		{"bad run id", okBody, archiveError(tools.ArchiveBadRunID), 400, tools.ArchiveBadRunID, &okIn},
		{"run not found", okBody, archiveError(tools.ArchiveRunNotFound), 404, tools.ArchiveRunNotFound, &okIn},
		{"run active", okBody, archiveError(tools.ArchiveRunActive), 409, tools.ArchiveRunActive, &okIn},
		{"confirm stalled", okBody, archiveError(tools.ArchiveConfirmStalled), 409, tools.ArchiveConfirmStalled, &okIn},
		{"archive failed", okBody, archiveError(tools.ArchiveFailed), 500, tools.ArchiveFailed, &okIn},
		{"wrapped archive error", okBody, fmt.Errorf("wrap: %w", archiveError(tools.ArchiveRunActive)), 409, tools.ArchiveRunActive, &okIn},
		{"archive error of an unknown code", okBody, archiveError("OTHER"), 500, tools.ArchiveFailed, &okIn},
		{"error that is not an archive error", okBody, errors.New("disk on fire"), 500, tools.ArchiveFailed, &okIn},
		{"archive error without suggestion", okBody, &tools.ArchiveError{Code: tools.ArchiveFailed, Message: "m"}, 500, tools.ArchiveFailed, &okIn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureStderr(t)
			f := &fakeActions{
				archiveErr: tc.err,
				archiveOut: tools.ArchiveRunOut{RunID: "run-1", Dir: "/repo/a/.sdlc-v2/run-archive/run-1", Moved: []string{"runs/x"}, Deleted: []string{}},
			}
			h := newActionHandler(t, f)
			rec := postJSON(h, "/api/run-archive", tc.body, mutationHeader())

			if tc.wantIn == nil {
				if f.calls() != 0 {
					t.Errorf("Archive made %d calls; want 0", f.calls())
				}
			} else {
				if len(f.archiveIn) != 1 || f.archiveIn[0] != *tc.wantIn {
					t.Errorf("Archive calls = %+v; want one call with %+v", f.archiveIn, *tc.wantIn)
				}
				if len(f.archiveAt) == 1 && f.archiveAt[0].IsZero() {
					t.Error("Archive got a zero time")
				}
			}

			if tc.code == "" {
				if rec.Code != 200 {
					t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
				}
				var got tools.ArchiveRunOut
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("body %q: %v", rec.Body.String(), err)
				}
				if !reflect.DeepEqual(got, f.archiveOut) {
					t.Errorf("body = %+v; want %+v", got, f.archiveOut)
				}
				return
			}

			body := wantAPIError(t, rec, tc.status, tc.code)
			var ae *tools.ArchiveError
			switch tc.code {
			case codeBadRequest:
				if body.Error.Suggestion != "Send the fields shown in the route example." {
					t.Errorf("suggestion = %q", body.Error.Suggestion)
				}
				if want := archiveBadRequestMessage[tc.name]; body.Error.Message != want {
					t.Errorf("message = %q; want %q", body.Error.Message, want)
				}
			case codeRepoNotFound:
				if body.Error.Suggestion != "Reload the page." {
					t.Errorf("suggestion = %q", body.Error.Suggestion)
				}
				var req archiveRequest
				_ = json.Unmarshal([]byte(tc.body), &req)
				if want := repoNotFoundMessage(req.Repo); body.Error.Message != want {
					t.Errorf("message = %q; want %q", body.Error.Message, want)
				}
			case tools.ArchiveFailed:
				// A 500 without a suggestion of its own points at the log.
				if (!errors.As(tc.err, &ae) || ae.Suggestion == "") && body.Error.Suggestion != "Read server.log, fix the named path, then try again." {
					t.Errorf("suggestion = %q; want the read-log suggestion", body.Error.Suggestion)
				}
			}
			switch {
			case errors.As(tc.err, &ae):
				if body.Error.Message != ae.Message {
					t.Errorf("message = %q; want %q", body.Error.Message, ae.Message)
				}
				if ae.Suggestion != "" && body.Error.Suggestion != ae.Suggestion {
					t.Errorf("suggestion = %q; want %q", body.Error.Suggestion, ae.Suggestion)
				}
			case tc.err != nil:
				if body.Error.Message != tc.err.Error() {
					t.Errorf("message = %q; want %q", body.Error.Message, tc.err.Error())
				}
			}
			// A 500 is written to the server log, so its suggestion points at a
			// log that holds the cause.
			if tc.status == 500 && !strings.Contains(logged.String(), "run archive") {
				t.Errorf("a 500 was not logged; log = %q", logged.String())
			}
			if tc.status != 500 && tc.err != nil && logged.Len() != 0 {
				t.Errorf("a %d was logged: %q", tc.status, logged.String())
			}
		})
	}
}

// TestHandler_CacheClear pins the request parse and the status table of
// POST /api/cache-clear.
func TestHandler_CacheClear(t *testing.T) {
	okBody := `{"repo":"/repo/a"}`
	cases := []struct {
		name     string
		body     string
		err      error
		status   int
		code     string
		wantRoot string // "": ClearCache must not be called
	}{
		{"ok", okBody, nil, 200, "", "/repo/a"},
		{"repo is cleaned to the display root", `{"repo":"/repo/a/"}`, nil, 200, "", "/repo/a"},
		{"unknown fields are ignored", `{"repo":"/repo/a","runId":"x"}`, nil, 200, "", "/repo/a"},
		{"body is not JSON", `{"repo"`, nil, 400, codeBadRequest, ""},
		{"body is empty", ``, nil, 400, codeBadRequest, ""},
		{"body is a JSON array", `["/repo/a"]`, nil, 400, codeBadRequest, ""},
		{"repo missing", `{}`, nil, 400, codeBadRequest, ""},
		{"repo empty", `{"repo":""}`, nil, 400, codeBadRequest, ""},
		{"repo is a number", `{"repo":7}`, nil, 400, codeBadRequest, ""},
		{"repo is not a display root", `{"repo":"/repo/other"}`, nil, 404, codeRepoNotFound, ""},
		{"ClearCache fails", okBody, errors.New("clear cache: read repo root"), 500, codeClearFailed, "/repo/a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureStderr(t)
			f := &fakeActions{
				clearErr: tc.err,
				clearOut: tools.ClearCacheOut{
					FreedBytes: 5452595,
					Classes:    []tools.ClearCacheClass{{Name: "evidence-rotations", Files: 1, Bytes: 5452595}},
					Skipped:    []tools.ClearCacheSkip{},
				},
			}
			h := newActionHandler(t, f)
			rec := postJSON(h, "/api/cache-clear", tc.body, mutationHeader())

			if tc.wantRoot == "" {
				if f.calls() != 0 {
					t.Errorf("ClearCache made %d calls; want 0", f.calls())
				}
			} else if len(f.clearRoots) != 1 || f.clearRoots[0] != tc.wantRoot || f.clearAt[0].IsZero() {
				t.Errorf("ClearCache calls = %v at %v; want one call with %q and a time", f.clearRoots, f.clearAt, tc.wantRoot)
			}

			if tc.code == "" {
				if rec.Code != 200 {
					t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
				}
				var got tools.ClearCacheOut
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("body %q: %v", rec.Body.String(), err)
				}
				if !reflect.DeepEqual(got, f.clearOut) {
					t.Errorf("body = %+v; want %+v", got, f.clearOut)
				}
				if !strings.Contains(rec.Body.String(), `"skipped":[]`) {
					t.Errorf("body %q does not encode skipped as []", rec.Body.String())
				}
				return
			}

			body := wantAPIError(t, rec, tc.status, tc.code)
			wantSuggestion := map[string]string{
				codeBadRequest:   "Send the fields shown in the route example.",
				codeRepoNotFound: "Reload the page.",
				codeClearFailed:  "Read server.log, fix the named path, then try again.",
			}[tc.code]
			if body.Error.Suggestion != wantSuggestion {
				t.Errorf("suggestion = %q; want %q", body.Error.Suggestion, wantSuggestion)
			}
			wantMessage := ""
			switch tc.code {
			case codeBadRequest:
				wantMessage = "Request body is not a JSON object with the fields of the route"
				if strings.HasPrefix(tc.name, "repo missing") || strings.HasPrefix(tc.name, "repo empty") {
					wantMessage = "The repo field is required"
				}
			case codeRepoNotFound:
				var req clearRequest
				_ = json.Unmarshal([]byte(tc.body), &req)
				wantMessage = repoNotFoundMessage(req.Repo)
			default:
				wantMessage = tc.err.Error()
			}
			if body.Error.Message != wantMessage {
				t.Errorf("message = %q; want %q", body.Error.Message, wantMessage)
			}
			if tc.err != nil && !strings.Contains(logged.String(), tc.err.Error()) {
				t.Errorf("the cause was not logged; log = %q", logged.String())
			}
		})
	}
}

// deleteRoute describes one of the three delete routes for runDeleteRouteTests.
type deleteRoute struct {
	path     string
	okBody   string   // a body the route accepts
	wantArgs []string // the arguments the delete function must get for okBody
	// emptyKey maps the name of a body with an empty key field to that body.
	// The route does not check the key: it passes the body to the delete
	// function, which is the one check (TestE2E_DeleteRefusesEmptyKey).
	emptyKey map[string]string
	// recorded returns the calls that the fake recorded for this route.
	recorded func(f *fakeActions) [][]string
	// bodyWithRepo returns okBody with the repo field set to repo.
	bodyWithRepo func(repo string) string
	logLabel     string // the label of the server log line of a 500
	// ownOutput is true for a route whose 200 body is not a
	// tools.DashboardDeleteOut: the test of the route pins that body itself.
	ownOutput bool
}

// runDeleteRouteTests pins the request parse and the status table that the
// write routes share: the three delete routes, the History delete route, the
// wait dismiss route and the preplan status route.
func runDeleteRouteTests(t *testing.T, rt deleteRoute) {
	t.Helper()
	const readLog = "Read server.log, fix the named path, then try again."
	okOut := tools.DashboardDeleteOut{Deleted: true, Message: "Deleted."}
	goneOut := tools.DashboardDeleteOut{AlreadyGone: true, Message: "Already gone."}
	wantCalls := [][]string{append([]string{"/repo/a"}, rt.wantArgs...)}

	// post runs one request and returns the recorder, the fake and the log.
	post := func(t *testing.T, f *fakeActions, body string) (*httptest.ResponseRecorder, *bytes.Buffer) {
		t.Helper()
		logged := captureStderr(t)
		return postJSON(newActionHandler(t, f), rt.path, body, mutationHeader()), logged
	}

	t.Run("success", func(t *testing.T) {
		if rt.ownOutput {
			t.Skip("the test of the route pins its own 200 body")
		}
		f := &fakeActions{delOut: okOut}
		rec, logged := post(t, f, rt.okBody)
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var got tools.DashboardDeleteOut
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
		if got != okOut || !got.Deleted || got.AlreadyGone {
			t.Errorf("body = %+v; want %+v with deleted true", got, okOut)
		}
		if !strings.Contains(rec.Body.String(), `"deleted":true`) || !strings.Contains(rec.Body.String(), `"alreadyGone":false`) {
			t.Errorf("body %q does not hold deleted:true and alreadyGone:false", rec.Body.String())
		}
		if !reflect.DeepEqual(rt.recorded(f), wantCalls) {
			t.Errorf("calls = %v; want %v", rt.recorded(f), wantCalls)
		}
		if logged.Len() != 0 {
			t.Errorf("a 200 was logged: %q", logged.String())
		}
	})

	t.Run("already gone is a 200", func(t *testing.T) {
		if rt.ownOutput {
			t.Skip("the test of the route pins its own 200 body")
		}
		f := &fakeActions{delOut: goneOut}
		rec, logged := post(t, f, rt.okBody)
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var got tools.DashboardDeleteOut
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
		if got != goneOut || got.Deleted || !got.AlreadyGone {
			t.Errorf("body = %+v; want %+v with alreadyGone true", got, goneOut)
		}
		if !strings.Contains(rec.Body.String(), `"deleted":false`) || !strings.Contains(rec.Body.String(), `"alreadyGone":true`) {
			t.Errorf("body %q does not hold deleted:false and alreadyGone:true", rec.Body.String())
		}
		if len(rt.recorded(f)) != 1 {
			t.Errorf("calls = %v; want one call", rt.recorded(f))
		}
		if logged.Len() != 0 {
			t.Errorf("a 200 was logged: %q", logged.String())
		}
	})

	t.Run("repo is cleaned to the display root", func(t *testing.T) {
		f := &fakeActions{delOut: okOut}
		rec, _ := post(t, f, rt.bodyWithRepo("/repo/a/"))
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if !reflect.DeepEqual(rt.recorded(f), wantCalls) {
			t.Errorf("calls = %v; want %v", rt.recorded(f), wantCalls)
		}
	})

	t.Run("bad token", func(t *testing.T) {
		f := &fakeActions{delOut: okOut}
		logged := captureStderr(t)
		header := mutationHeader()
		header[tokenHeader] = strings.Repeat("f", 64)
		rec := postJSON(newActionHandler(t, f), rt.path, rt.okBody, header)
		wantAPIError(t, rec, http.StatusForbidden, "FORBIDDEN_TOKEN")
		if f.calls() != 0 {
			t.Errorf("a refused request made %d calls; want 0", f.calls())
		}
		if logged.Len() != 0 {
			t.Errorf("a 403 was logged: %q", logged.String())
		}
	})

	badBodies := map[string]string{
		"body is not JSON":      `{"repo":`,
		"body is empty":         ``,
		"body is a JSON array":  `[]`,
		"body is a JSON string": `"x"`,
		"repo is a number":      `{"repo":7}`,
	}
	for name, body := range badBodies {
		t.Run(name, func(t *testing.T) {
			f := &fakeActions{delOut: okOut}
			rec, _ := post(t, f, body)
			got := wantAPIError(t, rec, 400, codeBadRequest)
			if want := "Request body is not a JSON object with the fields of the route"; got.Error.Message != want {
				t.Errorf("message = %q; want %q", got.Error.Message, want)
			}
			if got.Error.Suggestion != "Send the fields shown in the route example." {
				t.Errorf("suggestion = %q", got.Error.Suggestion)
			}
			if f.calls() != 0 {
				t.Errorf("a refused body made %d calls; want 0", f.calls())
			}
		})
	}

	t.Run("body is JSON null", func(t *testing.T) {
		f := &fakeActions{delOut: okOut}
		rec, _ := post(t, f, `null`)
		wantAPIError(t, rec, 400, codeBadRequest)
		if f.calls() != 0 {
			t.Errorf("a refused body made %d calls; want 0", f.calls())
		}
	})

	for name, body := range rt.emptyKey {
		t.Run(name+" is passed to the delete function", func(t *testing.T) {
			f := &fakeActions{delErr: &mcpserver.DomainError{Msg: "key message", Suggestion: "key suggestion"}}
			rec, _ := post(t, f, body)
			got := wantAPIError(t, rec, 400, codeBadRequest)
			if got.Error.Message != "key message" {
				t.Errorf("message = %q; want the message of the delete function", got.Error.Message)
			}
			if len(rt.recorded(f)) != 1 {
				t.Errorf("calls = %v; want one call", rt.recorded(f))
			}
		})
	}

	t.Run("repo empty", func(t *testing.T) {
		f := &fakeActions{delOut: okOut}
		rec, _ := post(t, f, rt.bodyWithRepo(""))
		got := wantAPIError(t, rec, 400, codeBadRequest)
		if want := "The repo field is required"; got.Error.Message != want {
			t.Errorf("message = %q; want %q", got.Error.Message, want)
		}
		if f.calls() != 0 {
			t.Errorf("a refused body made %d calls; want 0", f.calls())
		}
	})

	for _, repo := range []string{"/repo/other", "/repo"} {
		t.Run("repo "+repo+" is not a display root", func(t *testing.T) {
			f := &fakeActions{delOut: okOut}
			rec, _ := post(t, f, rt.bodyWithRepo(repo))
			got := wantAPIError(t, rec, 404, codeRepoNotFound)
			if want := repoNotFoundMessage(repo); got.Error.Message != want {
				t.Errorf("message = %q; want %q", got.Error.Message, want)
			}
			if got.Error.Suggestion != "Reload the page." {
				t.Errorf("suggestion = %q", got.Error.Suggestion)
			}
			if f.calls() != 0 {
				t.Errorf("an unknown repo made %d calls; want 0", f.calls())
			}
		})
	}

	errCases := []struct {
		name           string
		err            error
		status         int
		code           string
		wantMessage    string
		wantSuggestion string
		logged         bool
	}{
		{"DomainError is a 400", &mcpserver.DomainError{Msg: "domain message", Suggestion: "domain suggestion"},
			400, codeBadRequest, "domain message", "domain suggestion", false},
		{"wrapped DomainError is a 400", fmt.Errorf("wrap: %w", &mcpserver.DomainError{Msg: "domain message", Suggestion: "domain suggestion"}),
			400, codeBadRequest, "domain message", "domain suggestion", false},
		{"DomainError without suggestion", &mcpserver.DomainError{Msg: "domain message"},
			400, codeBadRequest, "domain message", "Send the fields shown in the route example.", false},
		{"InfraError is a 500", &mcpserver.InfraError{Msg: "infra message", Suggestion: "infra suggestion"},
			500, codeDeleteFailed, "infra message", "infra suggestion", true},
		{"InfraError without suggestion", &mcpserver.InfraError{Msg: "infra message"},
			500, codeDeleteFailed, "infra message", readLog, true},
		{"DataError is a 500", &mcpserver.DataError{Msg: "data message", Suggestion: "data suggestion"},
			500, codeDeleteFailed, "data message", "data suggestion", true},
		{"DataError without suggestion", &mcpserver.DataError{Msg: "data message"},
			500, codeDeleteFailed, "data message", readLog, true},
		{"plain error is a 500", errors.New("disk on fire"),
			500, codeDeleteFailed, "disk on fire", readLog, true},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeActions{delErr: tc.err}
			rec, logged := post(t, f, rt.okBody)
			got := wantAPIError(t, rec, tc.status, tc.code)
			if got.Error.Message != tc.wantMessage {
				t.Errorf("message = %q; want %q", got.Error.Message, tc.wantMessage)
			}
			if got.Error.Suggestion != tc.wantSuggestion {
				t.Errorf("suggestion = %q; want %q", got.Error.Suggestion, tc.wantSuggestion)
			}
			if !reflect.DeepEqual(rt.recorded(f), wantCalls) {
				t.Errorf("calls = %v; want %v", rt.recorded(f), wantCalls)
			}
			if tc.logged && !strings.Contains(logged.String(), rt.logLabel) {
				t.Errorf("a 500 was not logged with %q; log = %q", rt.logLabel, logged.String())
			}
			if !tc.logged && logged.Len() != 0 {
				t.Errorf("a %d was logged: %q", tc.status, logged.String())
			}
		})
	}
}

// pairCalls turns the recorded [root, field] pairs into [][]string.
func pairCalls(in [][2]string) [][]string {
	var out [][]string
	for _, c := range in {
		out = append(out, c[:])
	}
	return out
}

// TestHandler_PreplanDelete pins POST /api/preplan-delete.
func TestHandler_PreplanDelete(t *testing.T) {
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/preplan-delete",
		okBody:   `{"repo":"/repo/a","slug":"auth-flow"}`,
		wantArgs: []string{"auth-flow"},
		emptyKey: map[string]string{
			"slug missing": `{"repo":"/repo/a"}`,
			"slug empty":   `{"repo":"/repo/a","slug":""}`,
		},
		recorded: func(f *fakeActions) [][]string { return pairCalls(f.delPreplan) },
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"slug":"auth-flow"}`, repo)
		},
		logLabel: "preplan delete",
	})
}

// TestHandler_ResearchDelete pins POST /api/research-delete.
func TestHandler_ResearchDelete(t *testing.T) {
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/research-delete",
		okBody:   `{"repo":"/repo/a","slug":"2026-12-20-x"}`,
		wantArgs: []string{"2026-12-20-x"},
		emptyKey: map[string]string{
			"slug missing": `{"repo":"/repo/a"}`,
			"slug empty":   `{"repo":"/repo/a","slug":""}`,
		},
		recorded: func(f *fakeActions) [][]string { return pairCalls(f.delResearch) },
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"slug":"2026-12-20-x"}`, repo)
		},
		logLabel: "research delete",
	})
}

// TestHandler_ResearchStatus pins POST /api/research-status: the shared
// request parse and status table, then the 200 bodies of the status function.
func TestHandler_ResearchStatus(t *testing.T) {
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/research-status",
		okBody:   `{"repo":"/repo/a","slug":"2026-12-20-x","status":"paused"}`,
		wantArgs: []string{"2026-12-20-x", "paused"},
		emptyKey: map[string]string{
			"slug missing":   `{"repo":"/repo/a","status":"paused"}`,
			"slug empty":     `{"repo":"/repo/a","slug":"","status":"paused"}`,
			"status missing": `{"repo":"/repo/a","slug":"2026-12-20-x"}`,
			"status empty":   `{"repo":"/repo/a","slug":"2026-12-20-x","status":""}`,
		},
		recorded: func(f *fakeActions) [][]string {
			var out [][]string
			for _, c := range f.researchStatus {
				out = append(out, c[:])
			}
			return out
		},
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"slug":"2026-12-20-x","status":"paused"}`, repo)
		},
		logLabel:  "research status",
		ownOutput: true,
	})

	body := `{"repo":"/repo/a","slug":"2026-12-20-x","status":"paused"}`
	for _, tc := range []struct {
		name string
		out  tools.DashboardPreplanStatusOut
		want string
	}{
		{"changed", tools.DashboardPreplanStatusOut{Changed: true, Status: "paused", Message: "Set the research file 2026-12-20-x to paused."},
			`{"changed":true,"status":"paused","message":"Set the research file 2026-12-20-x to paused."}`},
		{"unchanged is a 200", tools.DashboardPreplanStatusOut{Changed: false, Status: "paused", Message: "The research file 2026-12-20-x already has the status paused."},
			`{"changed":false,"status":"paused","message":"The research file 2026-12-20-x already has the status paused."}`},
	} {
		t.Run("success "+tc.name, func(t *testing.T) {
			f := &fakeActions{statusOut: tc.out}
			logged := captureStderr(t)
			rec := postJSON(newActionHandler(t, f), "/api/research-status", body, mutationHeader())
			if rec.Code != 200 {
				t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.want {
				t.Errorf("body = %q; want %q", got, tc.want)
			}
			if want := [][3]string{{"/repo/a", "2026-12-20-x", "paused"}}; !reflect.DeepEqual(f.researchStatus, want) {
				t.Errorf("calls = %v; want %v", f.researchStatus, want)
			}
			if logged.Len() != 0 {
				t.Errorf("a 200 was logged: %q", logged.String())
			}
		})
	}
}

// researchParityHandler builds a handler with the real preplan and research
// functions and one registered repo, root.
func researchParityHandler(t *testing.T, root string) *handler {
	t.Helper()
	o := testOptions(t, &fakeCollector{})
	o.Roots = func(time.Time) ([]dashboard.Root, error) {
		return []dashboard.Root{{Root: root, LastSeen: e2eFixedNow}}, nil
	}
	o.DeletePreplan, o.SetPreplanStatus = tools.DashboardDeletePreplan, tools.DashboardSetPreplanStatus
	o.DeleteResearch, o.SetResearchStatus = tools.DashboardDeleteResearch, tools.DashboardSetResearchStatus
	return newHandler(context.Background(), o, testToken, 4242, e2eFixedNow, func() {})
}

// TestDashboardResearchRoutesPreplanParity sends each state that the preplan
// routes and the research routes share to both routes and asserts the same HTTP
// status and error code.
func TestDashboardResearchRoutesPreplanParity(t *testing.T) {
	const slug = "2026-12-20-x"
	// seed writes the state in dir, the preplan or the research folder. It
	// returns the repo field and the slug that the request sends.
	type state struct {
		name   string
		slug   string
		status string
		long   bool // a repo of more than maxDetailRepo bytes
		repo   string
		big    bool // a body over maxMutationBody
		seed   func(t *testing.T, dir string)
	}
	write := func(content string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			t.Helper()
			e2eWriteFile(t, filepath.Join(dir, slug+".md"), content)
		}
	}
	states := []state{
		{name: "body over 8 KiB", slug: slug, status: "paused", big: true, seed: write("# T\n\n**Status:** in progress\n")},
		{name: "long repo", slug: slug, status: "paused", long: true, seed: write("# T\n\n**Status:** in progress\n")},
		{name: "repo not registered", slug: slug, status: "paused", repo: "/not/registered", seed: write("# T\n\n**Status:** in progress\n")},
		{name: "empty slug", slug: "", status: "paused"},
		{name: "dot slug", slug: ".", status: "paused"},
		{name: "dot dot slug", slug: "..", status: "paused"},
		{name: "slug with a separator", slug: "a/b", status: "paused"},
		{name: "slug ending in .md", slug: slug + ".md", status: "paused"},
		{name: "no file", slug: slug, status: "paused"},
		{name: "path is a folder", slug: slug, status: "paused", seed: func(t *testing.T, dir string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(dir, slug+".md"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "file is a link", slug: slug, status: "paused", seed: func(t *testing.T, dir string) {
			t.Helper()
			target := filepath.Join(t.TempDir(), "target.md")
			e2eWriteFile(t, target, "# T\n\n**Status:** in progress\n")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, slug+".md")); err != nil {
				t.Skip("symlinks not available: ", err)
			}
		}},
		{name: "status not in the list", slug: slug, status: "complete", seed: write("# T\n\n**Status:** in progress\n")},
		{name: "no Status line", slug: slug, status: "paused", seed: write("# T\n\nBody only.\n")},
		{name: "good file", slug: slug, status: "paused", seed: write("# T\n\n**Status:** in progress\n")},
	}

	type result struct {
		status int
		code   string
		out    map[string]any
	}
	send := func(t *testing.T, h http.Handler, path string, st state, root string) result {
		t.Helper()
		repo := root
		switch {
		case st.long:
			repo = strings.Repeat("r", maxDetailRepo+1)
		case st.repo != "":
			repo = st.repo
		}
		body := map[string]any{"repo": repo, "slug": st.slug}
		if strings.HasSuffix(path, "-status") {
			body["status"] = st.status
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if st.big {
			text += strings.Repeat(" ", maxMutationBody+1)
		}
		rec := postJSON(h, path, text, mutationHeader())
		res := result{status: rec.Code}
		var decoded map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("POST %s: body %q is not JSON: %v", path, rec.Body.String(), err)
		}
		if rec.Code == http.StatusOK {
			delete(decoded, "message") // the text names the topic or the file
			res.out = decoded
			return res
		}
		errObj, _ := decoded["error"].(map[string]any)
		res.code, _ = errObj["code"].(string)
		return res
	}

	for _, kind := range []string{"status", "delete"} {
		for _, st := range states {
			t.Run(kind+" "+st.name, func(t *testing.T) {
				captureStderr(t)
				root := t.TempDir()
				if st.seed != nil {
					st.seed(t, filepath.Join(root, paths.DataDir, paths.PreplanSubdir))
					st.seed(t, filepath.Join(root, paths.DataDir, paths.ResearchSubdir))
				}
				h := researchParityHandler(t, root)
				preplan := send(t, h, "/api/preplan-"+kind, st, root)
				research := send(t, h, "/api/research-"+kind, st, root)
				if preplan.status != research.status || preplan.code != research.code {
					t.Errorf("preplan route = %d %q; research route = %d %q; want the same", preplan.status, preplan.code, research.status, research.code)
				}
				if !reflect.DeepEqual(preplan.out, research.out) {
					t.Errorf("preplan 200 body = %v; research 200 body = %v; want the same", preplan.out, research.out)
				}
			})
		}
	}
}

// TestDashboardResearchRoutesResearchOnly pins the states that only the research
// routes know: a slug over 240 bytes, a notes folder, and a status of the
// research list that the menu does not set.
func TestDashboardResearchRoutesResearchOnly(t *testing.T) {
	const slug = "2026-12-20-x"
	root := t.TempDir()
	dir := filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
	e2eWriteFile(t, filepath.Join(dir, slug+".md"), "# Research: x\n\n**Status:** in progress\n")
	e2eWriteFile(t, filepath.Join(dir, slug+".notes", "w1.jsonl"), "{}\n")
	h := researchParityHandler(t, root)
	captureStderr(t)

	t.Run("slug over 240 bytes", func(t *testing.T) {
		got := e2ePost(t, h, "/api/research-status", map[string]string{"repo": root, "slug": strings.Repeat("a", 241), "status": "paused"}, http.StatusBadRequest, nil)
		if got.Error.Message != "The slug field is longer than 240 bytes" || got.Error.Suggestion != "Send the slug of a research file of the list." {
			t.Errorf("error = %+v", got.Error)
		}
	})
	t.Run("status complete", func(t *testing.T) {
		got := e2ePost(t, h, "/api/research-status", map[string]string{"repo": root, "slug": slug, "status": "complete"}, http.StatusBadRequest, nil)
		if got.Error.Message != "Status complete is set only by the research check action" || got.Error.Suggestion != "Pick in progress or paused." {
			t.Errorf("error = %+v", got.Error)
		}
	})
	t.Run("status change", func(t *testing.T) {
		var out tools.DashboardPreplanStatusOut
		e2ePost(t, h, "/api/research-status", map[string]string{"repo": root, "slug": slug, "status": "paused"}, http.StatusOK, &out)
		want := tools.DashboardPreplanStatusOut{Changed: true, Status: "paused", Message: "Set the research file " + slug + " to paused."}
		if out != want {
			t.Errorf("out = %+v; want %+v", out, want)
		}
	})
	t.Run("delete removes the file and the notes folder", func(t *testing.T) {
		var out tools.DashboardDeleteOut
		e2ePost(t, h, "/api/research-delete", map[string]string{"repo": root, "slug": slug}, http.StatusOK, &out)
		want := tools.DashboardDeleteOut{Deleted: true, Message: "Deleted the research file " + slug + " and its notes folder."}
		if out != want {
			t.Errorf("out = %+v; want %+v", out, want)
		}
		for _, p := range []string{slug + ".md", slug + ".notes"} {
			if _, err := os.Lstat(filepath.Join(dir, p)); err == nil {
				t.Errorf("%s is still there", p)
			}
		}
	})
	t.Run("delete again is already gone", func(t *testing.T) {
		var out tools.DashboardDeleteOut
		e2ePost(t, h, "/api/research-delete", map[string]string{"repo": root, "slug": slug}, http.StatusOK, &out)
		want := tools.DashboardDeleteOut{AlreadyGone: true, Message: "The research file " + slug + " is already gone."}
		if out != want {
			t.Errorf("out = %+v; want %+v", out, want)
		}
	})
}

// runKeyText turns one History row key into the text that the tests of the
// History delete route compare.
func runKeyText(k tools.DashboardRunKey) string {
	return k.Kind + "|" + k.Branch + "|" + k.EndedAt
}

// TestHandler_PreplanStatus pins POST /api/preplan-status: the shared request
// parse and status table, then the 200 bodies of the status function.
func TestHandler_PreplanStatus(t *testing.T) {
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/preplan-status",
		okBody:   `{"repo":"/repo/a","slug":"auth-flow","status":"paused"}`,
		wantArgs: []string{"auth-flow", "paused"},
		emptyKey: map[string]string{
			"slug missing":   `{"repo":"/repo/a","status":"paused"}`,
			"slug empty":     `{"repo":"/repo/a","slug":"","status":"paused"}`,
			"status missing": `{"repo":"/repo/a","slug":"auth-flow"}`,
			"status empty":   `{"repo":"/repo/a","slug":"auth-flow","status":""}`,
		},
		recorded: func(f *fakeActions) [][]string {
			var out [][]string
			for _, c := range f.statusArgs {
				out = append(out, c[:])
			}
			return out
		},
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"slug":"auth-flow","status":"paused"}`, repo)
		},
		logLabel:  "preplan status",
		ownOutput: true,
	})

	body := `{"repo":"/repo/a","slug":"auth-flow","status":"paused"}`
	for _, tc := range []struct {
		name string
		out  tools.DashboardPreplanStatusOut
		want string
	}{
		{"changed", tools.DashboardPreplanStatusOut{Changed: true, Status: "paused", Message: "Status of auth-flow is now paused."},
			`{"changed":true,"status":"paused","message":"Status of auth-flow is now paused."}`},
		{"unchanged is a 200", tools.DashboardPreplanStatusOut{Changed: false, Status: "paused", Message: "Status of auth-flow is already paused."},
			`{"changed":false,"status":"paused","message":"Status of auth-flow is already paused."}`},
	} {
		t.Run("success "+tc.name, func(t *testing.T) {
			f := &fakeActions{statusOut: tc.out}
			logged := captureStderr(t)
			rec := postJSON(newActionHandler(t, f), "/api/preplan-status", body, mutationHeader())
			if rec.Code != 200 {
				t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.want {
				t.Errorf("body = %q; want %q", got, tc.want)
			}
			if want := [][3]string{{"/repo/a", "auth-flow", "paused"}}; !reflect.DeepEqual(f.statusArgs, want) {
				t.Errorf("calls = %v; want %v", f.statusArgs, want)
			}
			if logged.Len() != 0 {
				t.Errorf("a 200 was logged: %q", logged.String())
			}
		})
	}
}

// TestHandler_HistoryDelete pins POST /api/history-delete.
func TestHandler_HistoryDelete(t *testing.T) {
	const okRow = `{"kind":"plan","branch":"feat/x","endedAt":"2026-10-01T10:00:00Z"}`
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/history-delete",
		okBody:   `{"repo":"/repo/a","rows":[` + okRow + `]}`,
		wantArgs: []string{"plan|feat/x|2026-10-01T10:00:00Z"},
		// The route passes an absent, an empty and a null rows field to the
		// delete function, which is the one check of the list.
		emptyKey: map[string]string{
			"rows missing": `{"repo":"/repo/a"}`,
			"rows empty":   `{"repo":"/repo/a","rows":[]}`,
			"rows null":    `{"repo":"/repo/a","rows":null}`,
		},
		recorded: func(f *fakeActions) [][]string {
			var out [][]string
			for _, c := range f.runsArgs {
				call := []string{c.root}
				for _, k := range c.rows {
					call = append(call, runKeyText(k))
				}
				out = append(out, call)
			}
			return out
		},
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"rows":[`+okRow+`]}`, repo)
		},
		logLabel: "history delete",
	})

	t.Run("rows keep their order and fields", func(t *testing.T) {
		f := &fakeActions{delOut: tools.DashboardDeleteOut{Deleted: true, Message: "Deleted 2 History rows."}}
		body := `{"repo":"/repo/a","rows":[` +
			`{"kind":"ship","branch":"","endedAt":"2026-10-03T10:00:00Z"},` + okRow + `]}`
		rec := postJSON(newActionHandler(t, f), "/api/history-delete", body, mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		want := []fakeRunsCall{{root: "/repo/a", rows: []tools.DashboardRunKey{
			{Kind: "ship", Branch: "", EndedAt: "2026-10-03T10:00:00Z"},
			{Kind: "plan", Branch: "feat/x", EndedAt: "2026-10-01T10:00:00Z"},
		}}}
		if !reflect.DeepEqual(f.runsArgs, want) {
			t.Errorf("calls = %+v; want %+v", f.runsArgs, want)
		}
	})

	for name, body := range map[string]string{
		"rows is a string":    `{"repo":"/repo/a","rows":"plan"}`,
		"rows holds a string": `{"repo":"/repo/a","rows":["plan"]}`,
		"endedAt is a number": `{"repo":"/repo/a","rows":[{"kind":"plan","endedAt":7}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeActions{}
			rec := postJSON(newActionHandler(t, f), "/api/history-delete", body, mutationHeader())
			wantAPIError(t, rec, 400, codeBadRequest)
			if f.calls() != 0 {
				t.Errorf("a refused body made %d calls; want 0", f.calls())
			}
		})
	}

	// A null entry decodes to an empty key; the delete function refuses it.
	t.Run("rows holds a null entry", func(t *testing.T) {
		f := &fakeActions{delErr: &mcpserver.DomainError{Msg: "key message"}}
		rec := postJSON(newActionHandler(t, f), "/api/history-delete", `{"repo":"/repo/a","rows":[null]}`, mutationHeader())
		wantAPIError(t, rec, 400, codeBadRequest)
		if want := []fakeRunsCall{{root: "/repo/a", rows: []tools.DashboardRunKey{{}}}}; !reflect.DeepEqual(f.runsArgs, want) {
			t.Errorf("calls = %+v; want %+v", f.runsArgs, want)
		}
	})
}

// TestHandler_WaitDismiss pins POST /api/wait-dismiss.
func TestHandler_WaitDismiss(t *testing.T) {
	runDeleteRouteTests(t, deleteRoute{
		path:     "/api/wait-dismiss",
		okBody:   `{"repo":"/repo/a","kind":"question","sessionId":"s1","toolUseId":"t1"}`,
		wantArgs: []string{"question", "s1", "t1"},
		emptyKey: map[string]string{
			"kind missing":      `{"repo":"/repo/a","sessionId":"s1","toolUseId":"t1"}`,
			"kind empty":        `{"repo":"/repo/a","kind":"","sessionId":"s1","toolUseId":"t1"}`,
			"sessionId missing": `{"repo":"/repo/a","kind":"question","toolUseId":"t1"}`,
			"toolUseId missing": `{"repo":"/repo/a","kind":"question","sessionId":"s1"}`,
		},
		recorded: func(f *fakeActions) [][]string {
			var out [][]string
			for _, c := range f.waitArgs {
				out = append(out, c[:])
			}
			return out
		},
		bodyWithRepo: func(repo string) string {
			return fmt.Sprintf(`{"repo":%q,"kind":"question","sessionId":"s1","toolUseId":"t1"}`, repo)
		},
		logLabel: "wait dismiss",
	})

	t.Run("permission wait has no toolUseId", func(t *testing.T) {
		f := &fakeActions{delOut: tools.DashboardDeleteOut{Deleted: true, Message: "The wait is dismissed."}}
		rec := postJSON(newActionHandler(t, f), "/api/wait-dismiss", `{"repo":"/repo/a","kind":"permission","sessionId":"s1"}`, mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if want := [][4]string{{"/repo/a", "permission", "s1", ""}}; !reflect.DeepEqual(f.waitArgs, want) {
			t.Errorf("calls = %v; want %v", f.waitArgs, want)
		}
	})
}

// TestHandler_DeleteDecodesWireShape pins that the delete routes decode the
// JSON field names of the contract: slug, status, rows,
// kind, sessionId and toolUseId.
func TestHandler_DeleteDecodesWireShape(t *testing.T) {
	f := &fakeActions{delOut: tools.DashboardDeleteOut{Deleted: true, Message: "ok"}}
	h := newActionHandler(t, f)
	for _, c := range []struct{ path, body string }{
		{"/api/preplan-delete", `{"repo":"/repo/a","slug":"auth-flow","extra":1}`},
		{"/api/preplan-status", `{"repo":"/repo/a","slug":"auth-flow","status":"paused","extra":1}`},
		{"/api/research-delete", `{"repo":"/repo/a","slug":"2026-12-20-x","extra":1}`},
		{"/api/research-status", `{"repo":"/repo/a","slug":"2026-12-20-x","status":"paused","extra":1}`},
		{"/api/history-delete", `{"repo":"/repo/a","rows":[{"kind":"plan","branch":"b","endedAt":"t","extra":1}],"extra":1}`},
		{"/api/wait-dismiss", `{"repo":"/repo/a","kind":"question","sessionId":"s1","toolUseId":"t1","extra":1}`},
	} {
		if rec := postJSON(h, c.path, c.body, mutationHeader()); rec.Code != 200 {
			t.Errorf("POST %s = %d; want 200 (body %q)", c.path, rec.Code, rec.Body.String())
		}
	}
	if f.calls() != 6 {
		t.Errorf("calls = %d; want 6", f.calls())
	}
}

// detailRoute describes one of the two detail routes for the tests that run
// both of them with the same input.
type detailRoute struct {
	name string // name of the subtest
	path string // path of the route
	id   string // an id that the fake finds
	// label is the route name in the line that the server logs on an error.
	label string
	// what is the name of the route in the NOT_CONFIGURED message.
	what string
	// unset sets the Options function of the route to nil.
	unset func(o *Options)
	// found sets the result that the fake returns for id, and returns the exact
	// text of the 200 body for that result.
	found func(f *fakeActions) string
	// calls returns the calls that the fake recorded for the route.
	calls func(f *fakeActions) []fakeDetailCall
}

// detailRoutes lists the two detail routes.
var detailRoutes = []detailRoute{
	{
		name: "run detail", path: "/api/run-detail", id: "ship-main-1", label: "run detail", what: "Run detail",
		unset: func(o *Options) { o.RunDetail = nil },
		found: func(f *fakeActions) string {
			f.runDetailOut = tools.DashboardRunDetailOut{
				Found: true, ID: "ship-main-1",
				Steps:  []tools.DashboardStep{{Name: "review", Status: "completed", Detail: &tools.DashboardStepDetail{Kind: "dimensions"}}},
				Issues: []tools.DashboardIssue{},
			}
			return `{"found":true,"id":"ship-main-1","steps":[{"name":"review","status":"completed","detail":{"kind":"dimensions"}}],"issues":[]}`
		},
		calls: func(f *fakeActions) []fakeDetailCall { return f.runDetailCalls },
	},
	{
		name: "session detail", path: "/api/session-detail", id: "s1", label: "session detail", what: "Session detail",
		unset: func(o *Options) { o.SessionDetail = nil },
		found: func(f *fakeActions) string {
			f.sessionDetailOut = tools.DashboardSessionDetailOut{
				Found: true, ID: "s1",
				Timeline:      []tools.DashboardEvent{{At: "2026-10-10T11:59:00Z", Kind: "command", Text: "go test"}},
				CommandGroups: []tools.DashboardCommandGroup{},
			}
			return `{"found":true,"id":"s1","timeline":[{"at":"2026-10-10T11:59:00Z","kind":"command","text":"go test"}],"commandGroups":[]}`
		},
		calls: func(f *fakeActions) []fakeDetailCall { return f.sessionDetailCalls },
	},
}

// detailURL returns the path of a detail route with the repo and id fields in
// the query, percent-encoded.
func detailURL(path, repo, id string) string {
	return path + "?" + url.Values{"repo": {repo}, "id": {id}}.Encode()
}

// detailLongRepo returns a repo path of exactly n bytes: n/4 folders named dir.
func detailLongRepo(n int) string {
	return strings.Repeat("/dir", n/4)
}

// newDetailHandler builds a request handler whose RunDetail and SessionDetail
// are the ones of f, and whose shown repos are roots. edit, when set, changes
// the Options before the handler is built.
func newDetailHandler(t *testing.T, f *fakeActions, roots []string, edit func(o *Options)) *handler {
	t.Helper()
	o := testOptions(t, &fakeCollector{repo: "a"})
	o.Roots = func(time.Time) ([]dashboard.Root, error) {
		shown := make([]dashboard.Root, 0, len(roots))
		for _, r := range roots {
			shown = append(shown, dashboard.Root{Root: r})
		}
		return shown, nil
	}
	o.RunDetail, o.SessionDetail = f.runDetail, f.sessionDetail
	if edit != nil {
		edit(&o)
	}
	return newHandler(context.Background(), o, testToken, 4242, time.Unix(1000, 0).UTC(), func() {})
}

// detailFixNow sets the clock of the server to at for the test.
func detailFixNow(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
}

// TestHandler_RunDetail pins GET /api/run-detail: the 200 body, the roots and
// ids the Options function gets, and the limits of the two query fields.
func TestHandler_RunDetail(t *testing.T) {
	checkDetailRoute(t, detailRoutes[0])
}

// TestHandler_SessionDetail pins GET /api/session-detail: the 200 body, the
// roots and ids the Options function gets, and the limits of the two query
// fields.
func TestHandler_SessionDetail(t *testing.T) {
	checkDetailRoute(t, detailRoutes[1])
}

// checkDetailRoute runs the tests of the 200 answer and of the query fields
// against one detail route. The routes only read, so no request here carries
// an Origin or a token.
func checkDetailRoute(t *testing.T, route detailRoute) {
	t.Run("found passes root, id and time and answers the body", func(t *testing.T) {
		at := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
		detailFixNow(t, at)
		f := &fakeActions{}
		wantBody := route.found(f)
		rec := do(newDetailHandler(t, f, []string{"/repo/a"}, nil), "GET", detailURL(route.path, "/repo/a", route.id), testHost, nil)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if got := rec.Body.String(); got != wantBody+"\n" {
			t.Errorf("body = %q; want %q", got, wantBody+"\n")
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q; want no-store", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q; want application/json", got)
		}
		if want := []fakeDetailCall{{root: "/repo/a", id: route.id, at: at}}; !reflect.DeepEqual(route.calls(f), want) {
			t.Errorf("calls = %+v; want %+v", route.calls(f), want)
		}
	})

	t.Run("one request reads the clock once", func(t *testing.T) {
		start := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
		var reads []time.Time
		old := now
		now = func() time.Time {
			at := start.Add(time.Duration(len(reads)) * time.Second)
			reads = append(reads, at)
			return at
		}
		t.Cleanup(func() { now = old })
		f := &fakeActions{}
		route.found(f)
		var rootsAt []time.Time
		edit := func(o *Options) {
			roots := o.Roots
			o.Roots = func(at time.Time) ([]dashboard.Root, error) {
				rootsAt = append(rootsAt, at)
				return roots(at)
			}
		}
		h := newDetailHandler(t, f, []string{"/repo/a"}, edit)
		reads = nil
		rec := do(h, "GET", detailURL(route.path, "/repo/a", route.id), testHost, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if len(reads) != 1 {
			t.Fatalf("clock reads = %v; want one", reads)
		}
		calls := route.calls(f)
		if len(calls) != 1 || !calls[0].at.Equal(reads[0]) {
			t.Errorf("calls = %+v; want one call at %v", calls, reads[0])
		}
		for _, at := range rootsAt {
			if !at.Equal(reads[0]) {
				t.Errorf("roots time = %v; want %v", at, reads[0])
			}
		}
	})

	t.Run("the function gets the display root that the repo names", func(t *testing.T) {
		cases := []struct{ name, repo, want string }{
			{"first repo", "/repo/a", "/repo/a"},
			{"second repo", "/repo/b", "/repo/b"},
			{"second repo with a trailing slash is cleaned", "/repo/b/", "/repo/b"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := &fakeActions{}
				route.found(f)
				rec := do(newDetailHandler(t, f, []string{"/repo/a", "/repo/b"}, nil), "GET", detailURL(route.path, tc.repo, route.id), testHost, nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
				}
				calls := route.calls(f)
				if len(calls) != 1 || calls[0].root != tc.want {
					t.Errorf("calls = %+v; want one call with root %q", calls, tc.want)
				}
			})
		}
	})

	t.Run("the id reaches the function unchanged", func(t *testing.T) {
		for _, id := range []string{" padded id ", "a/b&c=d é", "../x", "%41"} {
			f := &fakeActions{}
			route.found(f)
			rec := do(newDetailHandler(t, f, []string{"/repo/a"}, nil), "GET", detailURL(route.path, "/repo/a", id), testHost, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("id %q: status = %d; want 200 (body %q)", id, rec.Code, rec.Body.String())
			}
			if calls := route.calls(f); len(calls) != 1 || calls[0].id != id {
				t.Errorf("id %q: calls = %+v; want one call with that id", id, calls)
			}
		}
	})

	t.Run("fields at their limit pass", func(t *testing.T) {
		longRepo := detailLongRepo(maxDetailRepo)
		if len(longRepo) != maxDetailRepo {
			t.Fatalf("test repo has %d bytes; want %d", len(longRepo), maxDetailRepo)
		}
		cases := []struct{ name, repo, id string }{
			{"id of maxDetailID bytes", "/repo/a", strings.Repeat("i", maxDetailID)},
			{"id of maxDetailID bytes with two-byte runes", "/repo/a", strings.Repeat("é", maxDetailID/2)},
			{"repo of maxDetailRepo bytes", longRepo, route.id},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := &fakeActions{}
				route.found(f)
				rec := do(newDetailHandler(t, f, []string{tc.repo}, nil), "GET", detailURL(route.path, tc.repo, tc.id), testHost, nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d; want 200 (body %q)", rec.Code, rec.Body.String())
				}
				calls := route.calls(f)
				if len(calls) != 1 || calls[0].root != tc.repo || calls[0].id != tc.id {
					t.Errorf("function got %d call(s); want one call with the root and id of the request", len(calls))
				}
			})
		}
	})

	t.Run("fields one byte over their limit give 400", func(t *testing.T) {
		cases := []struct{ name, repo, id, message string }{
			{"id of maxDetailID+1 bytes", "/repo/a", strings.Repeat("i", maxDetailID+1), "The id field is longer than 256 bytes"},
			{"id of maxDetailID+2 bytes with two-byte runes", "/repo/a", strings.Repeat("é", maxDetailID/2+1), "The id field is longer than 256 bytes"},
			{"repo of maxDetailRepo+1 bytes", detailLongRepo(maxDetailRepo) + "x", route.id, "The repo field is longer than 4096 bytes"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := &fakeActions{}
				rec := do(newDetailHandler(t, f, []string{tc.repo}, nil), "GET", detailURL(route.path, tc.repo, tc.id), testHost, nil)
				got := wantAPIError(t, rec, http.StatusBadRequest, codeBadRequest)
				if got.Error.Message != tc.message {
					t.Errorf("message = %q; want %q", got.Error.Message, tc.message)
				}
				if n := len(route.calls(f)); n != 0 {
					t.Errorf("function made %d calls; want 0", n)
				}
			})
		}
	})
}

// TestHandler_DetailErrorTable runs each row of the error table of the two
// detail routes through both routes and checks the status, the code, the
// message and the suggestion, that the function is not called when the request
// fails before it, and the server log.
func TestHandler_DetailErrorTable(t *testing.T) {
	const (
		suggestBadRequestText = "Send the fields shown in the route example."
		suggestReloadText     = "Reload the page."
		suggestReadLogText    = "Read server.log, fix the named path, then try again."
		suggestRestartText    = "Restart the dashboard with the current sdlc plugin."
		toolsErrorText        = "read repo /repo/a: repo folder not readable"
		typedSuggestionText   = "Check the path that the error names."
	)
	longID := strings.Repeat("i", maxDetailID+1)
	longRepo := detailLongRepo(maxDetailRepo) + "x"
	rows := []struct {
		name       string
		method     string // "" is GET
		query      func(r detailRoute) string
		unset      bool  // the Options function of the route is nil
		fail       error // the error that the function returns
		status     int
		code       string // "" for the 405 row: the mux writes a plain text body
		message    string // for the unset row: empty, the message names the route
		suggestion string
		wantCalls  int
	}{
		{name: "id is empty", query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", "") },
			status: 400, code: "BAD_REQUEST", message: "The id field is required", suggestion: suggestBadRequestText},
		{name: "id is missing", query: func(r detailRoute) string { return r.path + "?repo=%2Frepo%2Fa" },
			status: 400, code: "BAD_REQUEST", message: "The id field is required", suggestion: suggestBadRequestText},
		{name: "id is longer than maxDetailID", query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", longID) },
			status: 400, code: "BAD_REQUEST", message: "The id field is longer than 256 bytes", suggestion: suggestBadRequestText},
		{name: "repo is empty", query: func(r detailRoute) string { return detailURL(r.path, "", r.id) },
			status: 400, code: "BAD_REQUEST", message: "The repo field is required", suggestion: suggestBadRequestText},
		{name: "repo is missing", query: func(r detailRoute) string { return r.path + "?id=" + url.QueryEscape(r.id) },
			status: 400, code: "BAD_REQUEST", message: "The repo field is required", suggestion: suggestBadRequestText},
		{name: "repo is longer than maxDetailRepo", query: func(r detailRoute) string { return detailURL(r.path, longRepo, r.id) },
			status: 400, code: "BAD_REQUEST", message: "The repo field is longer than 4096 bytes", suggestion: suggestBadRequestText},
		{name: "no query: the id is checked first", query: func(r detailRoute) string { return r.path },
			status: 400, code: "BAD_REQUEST", message: "The id field is required", suggestion: suggestBadRequestText},
		{name: "id too long and repo empty: the id is checked first", query: func(r detailRoute) string { return detailURL(r.path, "", longID) },
			status: 400, code: "BAD_REQUEST", message: "The id field is longer than 256 bytes", suggestion: suggestBadRequestText},
		{name: "repo is not a shown repo", query: func(r detailRoute) string { return detailURL(r.path, "/repo/other", r.id) },
			status: 404, code: "REPO_NOT_FOUND", message: repoNotFoundMessage("/repo/other"), suggestion: suggestReloadText},
		{name: "Options function is nil", unset: true, query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) },
			status: 500, code: "NOT_CONFIGURED", suggestion: suggestRestartText},
		{name: "function returns an error", fail: errors.New(toolsErrorText), query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) },
			status: 500, code: "DETAIL_READ_FAILED", message: toolsErrorText, suggestion: suggestReadLogText, wantCalls: 1},
		{name: "function returns an InfraError", fail: &mcpserver.InfraError{Msg: toolsErrorText, Suggestion: typedSuggestionText},
			query:  func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) },
			status: 500, code: "DETAIL_READ_FAILED", message: toolsErrorText, suggestion: typedSuggestionText, wantCalls: 1},
		{name: "function returns a DomainError", fail: &mcpserver.DomainError{Msg: toolsErrorText, Suggestion: typedSuggestionText},
			query:  func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) },
			status: 500, code: "DETAIL_READ_FAILED", message: toolsErrorText, suggestion: typedSuggestionText, wantCalls: 1},
		{name: "function returns an InfraError with no suggestion", fail: &mcpserver.InfraError{Msg: toolsErrorText},
			query:  func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) },
			status: 500, code: "DETAIL_READ_FAILED", message: toolsErrorText, suggestion: suggestReadLogText, wantCalls: 1},
		{name: "method POST", method: "POST", query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) }, status: 405},
		{name: "method PUT", method: "PUT", query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) }, status: 405},
		{name: "method DELETE", method: "DELETE", query: func(r detailRoute) string { return detailURL(r.path, "/repo/a", r.id) }, status: 405},
	}
	for _, route := range detailRoutes {
		for _, row := range rows {
			t.Run(route.name+"/"+row.name, func(t *testing.T) {
				logged := captureStderr(t)
				f := &fakeActions{detailErr: row.fail}
				route.found(f)
				var edit func(o *Options)
				if row.unset {
					edit = route.unset
				}
				method := row.method
				if method == "" {
					method = "GET"
				}
				rec := do(newDetailHandler(t, f, []string{"/repo/a"}, edit), method, row.query(route), testHost, nil)

				if row.status == http.StatusMethodNotAllowed {
					if rec.Code != row.status {
						t.Fatalf("status = %d; want %d (body %q)", rec.Code, row.status, rec.Body.String())
					}
					if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
						t.Errorf("Allow = %q; want it to name GET", allow)
					}
				} else {
					body := wantAPIError(t, rec, row.status, row.code)
					wantMessage := row.message
					if row.unset {
						wantMessage = route.what + " is not available on this server"
					}
					if body.Error.Message != wantMessage {
						t.Errorf("message = %q; want %q", body.Error.Message, wantMessage)
					}
					if body.Error.Suggestion != row.suggestion {
						t.Errorf("suggestion = %q; want %q", body.Error.Suggestion, row.suggestion)
					}
				}
				if n := len(route.calls(f)); n != row.wantCalls {
					t.Errorf("function made %d calls; want %d", n, row.wantCalls)
				}
				wantLog := ""
				if row.fail != nil {
					wantLog = "sdlc dashboard: " + route.label + ": " + toolsErrorText + "\n"
				}
				if logged.String() != wantLog {
					t.Errorf("server log = %q; want %q", logged.String(), wantLog)
				}
			})
		}
	}
}

// TestWithToolRoutes_SetsEveryRouteFunction pins that WithToolRoutes sets
// every function field of Options that is not part of the server base, so a
// new route cannot stay nil in production or in the browser e2e test. It also
// checks that ClearCache passes dashboard.LogPath() to the clear function, and
// that the base fields stay.
func TestWithToolRoutes_SetsEveryRouteFunction(t *testing.T) {
	t.Setenv("SDLC_CACHE_DIR", t.TempDir())
	base := map[string]bool{"Stop": true, "Roots": true, "Collect": true, "Listen": true, "Health": true}
	var gotLog string
	o := WithToolRoutes(Options{Port: 7385}, func(_, serverLog string, _ time.Time) (tools.ClearCacheOut, error) {
		gotLog = serverLog
		return tools.ClearCacheOut{}, nil
	})

	v := reflect.ValueOf(o)
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		if f.Type.Kind() != reflect.Func {
			continue
		}
		if base[f.Name] {
			if !v.Field(i).IsNil() {
				t.Errorf("%s is set; want WithToolRoutes to leave the base fields alone", f.Name)
			}
			continue
		}
		if v.Field(i).IsNil() {
			t.Errorf("%s is nil; want WithToolRoutes to set it", f.Name)
		}
	}
	if o.Port != 7385 {
		t.Errorf("Port = %d; want 7385 kept", o.Port)
	}
	if _, err := o.ClearCache("/repo/a", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if gotLog != dashboard.LogPath() {
		t.Errorf("server log = %q; want %q", gotLog, dashboard.LogPath())
	}
}

// TestHandler_WriteRoutesLogTheirName pins the shared skeleton of the
// delete, status and dismiss routes (serveWrite): a plain error of the route
// function is a 500 DELETE_FAILED, and the server log line names the route.
func TestHandler_WriteRoutesLogTheirName(t *testing.T) {
	cases := []struct {
		name, path, body string
	}{
		{"preplan delete", "/api/preplan-delete", `{"repo":"/repo/a","slug":"x"}`},
		{"preplan status", "/api/preplan-status", `{"repo":"/repo/a","slug":"x","status":"paused"}`},
		{"research delete", "/api/research-delete", `{"repo":"/repo/a","slug":"x"}`},
		{"research status", "/api/research-status", `{"repo":"/repo/a","slug":"x","status":"paused"}`},
		{"history delete", "/api/history-delete", `{"repo":"/repo/a","rows":[{"kind":"plan","endedAt":"t"}]}`},
		{"wait dismiss", "/api/wait-dismiss", `{"repo":"/repo/a","kind":"permission","sessionId":"s1"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureStderr(t)
			f := &fakeActions{delErr: errors.New("disk on fire")}
			h := newActionHandler(t, f)

			body := wantAPIError(t, postJSON(h, tc.path, tc.body, mutationHeader()), 500, codeDeleteFailed)
			if body.Error.Message != "disk on fire" {
				t.Errorf("message = %q; want the error text", body.Error.Message)
			}
			if want := "sdlc dashboard: " + tc.name + ": disk on fire\n"; logged.String() != want {
				t.Errorf("log = %q; want %q", logged.String(), want)
			}
		})
	}
}

// TestHandler_NilActionFields pins that a route whose Options function is nil
// answers 500 with a suggestion, after the guard of the route has passed.
func TestHandler_NilActionFields(t *testing.T) {
	h, _ := newTestHandler(t, nil)
	cases := []struct {
		name    string
		rec     *httptest.ResponseRecorder
		message string
	}{
		{"run archive", postJSON(h, "/api/run-archive", `{"repo":"/repo/a","runId":"run-1"}`, mutationHeader()), "Run archive is not available on this server"},
		{"cache clear", postJSON(h, "/api/cache-clear", `{"repo":"/repo/a"}`, mutationHeader()), "Cache clear is not available on this server"},
		{"preplan delete", postJSON(h, "/api/preplan-delete", `{"repo":"/repo/a","slug":"x"}`, mutationHeader()), "Preplan delete is not available on this server"},
		{"preplan status", postJSON(h, "/api/preplan-status", `{"repo":"/repo/a","slug":"x","status":"paused"}`, mutationHeader()), "Preplan status is not available on this server"},
		{"research delete", postJSON(h, "/api/research-delete", `{"repo":"/repo/a","slug":"x"}`, mutationHeader()), "Research delete is not available on this server"},
		{"research status", postJSON(h, "/api/research-status", `{"repo":"/repo/a","slug":"x","status":"paused"}`, mutationHeader()), "Research status is not available on this server"},
		{"history delete", postJSON(h, "/api/history-delete", `{"repo":"/repo/a","rows":[]}`, mutationHeader()), "History delete is not available on this server"},
		{"wait dismiss", postJSON(h, "/api/wait-dismiss", `{"repo":"/repo/a","kind":"permission","sessionId":"s1"}`, mutationHeader()), "Wait dismiss is not available on this server"},
		{"setup fields", do(h, "GET", "/api/setup-fields", testHost, nil), "Setup fields is not available on this server"},
		{"setup state", do(h, "GET", "/api/setup-state?repo=%2Frepo%2Fa", testHost, nil), "Setup state is not available on this server"},
		{"setup save", postJSON(h, "/api/setup-save", `{"repo":"/repo/a","changes":[]}`, mutationHeader()), "Setup save is not available on this server"},
		{"setup create", postJSON(h, "/api/setup-create", `{"repo":"/repo/a"}`, mutationHeader()), "Setup create is not available on this server"},
		{"item", do(h, "GET", "/api/item?repo=%2Frepo%2Fa&id=20261213T101500Z-3f9a1c", testHost, nil), "Item is not available on this server"},
		{"item save", postJSON(h, "/api/item-save", `{"repo":"/repo/a","id":"x","version":"v","body":"b"}`, mutationHeader()), "Item save is not available on this server"},
		{"item delete", postJSON(h, "/api/item-delete", `{"repo":"/repo/a","ids":["x"]}`, mutationHeader()), "Item delete is not available on this server"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := wantAPIError(t, tc.rec, 500, codeNotConfigured)
			if body.Error.Message != tc.message {
				t.Errorf("message = %q; want %q", body.Error.Message, tc.message)
			}
			if want := "Restart the dashboard with the current sdlc plugin."; body.Error.Suggestion != want {
				t.Errorf("suggestion = %q; want %q", body.Error.Suggestion, want)
			}
		})
	}

	// The guard runs first: a request without the token never learns that the
	// function is missing.
	for _, path := range []string{"/api/run-archive", "/api/cache-clear",
		"/api/preplan-delete",
		"/api/preplan-status", "/api/history-delete", "/api/wait-dismiss",
		"/api/setup-save", "/api/setup-create", "/api/item-save", "/api/item-delete"} {
		header := mutationHeader()
		delete(header, tokenHeader)
		wantAPIError(t, postJSON(h, path, `{"repo":"/repo/a","runId":"run-1"}`, header), 403, "FORBIDDEN_TOKEN")
	}

	// The nil check runs before the body decode: a body that is not JSON still
	// gets the NOT_CONFIGURED answer from a route without its function.
	for _, path := range []string{"/api/preplan-status", "/api/history-delete", "/api/wait-dismiss"} {
		wantAPIError(t, postJSON(h, path, `{"repo":`, mutationHeader()), 500, codeNotConfigured)
	}
}

// runEvents runs GET /api/events on h until stopWhen returns, then cancels
// the request and returns the stream body.
func runEvents(t *testing.T, h http.Handler, stopWhen func()) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
	req.Host = testHost
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rec, req)
	}()
	stopWhen()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("events handler did not return after the request ended")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/events = %d; want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type = %q; want text/event-stream", got)
	}
	return rec.Body.String()
}

// waitFor polls cond every 2ms for up to 2s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// snapshotEvents returns the data of every "snapshot" event in an SSE body.
func snapshotEvents(t *testing.T, body string) []tools.DashboardSnapshot {
	t.Helper()
	var out []tools.DashboardSnapshot
	for _, block := range strings.Split(body, "\n\n") {
		if !strings.HasPrefix(block, "event: snapshot\ndata: ") {
			continue
		}
		var s tools.DashboardSnapshot
		if err := json.Unmarshal([]byte(strings.TrimPrefix(block, "event: snapshot\ndata: ")), &s); err != nil {
			t.Fatalf("snapshot event data: %v", err)
		}
		out = append(out, s)
	}
	return out
}

func TestEvents_SnapshotOnlyOnHashChange(t *testing.T) {
	if pingInterval != 15*time.Second {
		t.Errorf("pingInterval = %v; want 15s", pingInterval)
	}
	shortTimings(t, 2*time.Millisecond, time.Hour)
	h, c := newTestHandler(t, nil)

	body := runEvents(t, h, func() {
		// Many polls with the same data (GeneratedAt still changes).
		waitFor(t, "10 collects", func() bool { return c.callCount() >= 10 })
		c.setRepo("b")
		n := c.callCount()
		waitFor(t, "collects after the change", func() bool { return c.callCount() >= n+5 })
	})

	if !strings.HasPrefix(body, "retry: 3000\n\nevent: snapshot\ndata: ") {
		t.Errorf("stream does not start with retry then a snapshot event:\n%.200s", body)
	}
	events := snapshotEvents(t, body)
	if len(events) != 2 {
		t.Fatalf("got %d snapshot events; want 2 (connect, one change)", len(events))
	}
	if events[0].Repos[0].Name != "a" || events[1].Repos[0].Name != "b" {
		t.Errorf("event repos = %q, %q; want a, b", events[0].Repos[0].Name, events[1].Repos[0].Name)
	}
	if strings.Contains(body, testToken) {
		t.Error("event stream holds the token")
	}
}

func TestEvents_Ping(t *testing.T) {
	shortTimings(t, time.Hour, 5*time.Millisecond)
	h, _ := newTestHandler(t, nil)
	body := runEvents(t, h, func() { time.Sleep(40 * time.Millisecond) })
	if !strings.Contains(body, "\n\n: ping\n\n") {
		t.Errorf("no ping comment in stream:\n%s", body)
	}
	if n := len(snapshotEvents(t, body)); n != 1 {
		t.Errorf("got %d snapshot events; want 1", n)
	}
}

// pipeListener is an in-memory net.Listener: client connections are
// net.Pipe pairs, so Serve tests bind no real port.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return testHost }

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

// client returns an HTTP client whose every connection goes to l.
func (l *pipeListener) client() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				server, client := net.Pipe()
				select {
				case l.conns <- server:
					return client, nil
				case <-l.closed:
				case <-ctx.Done():
				}
				server.Close()
				client.Close()
				return nil, net.ErrClosed
			},
		},
	}
}

// running is a Serve call under test.
type running struct {
	client *http.Client
	done   chan int
	stops  *atomic.Int32
}

// startServe runs Serve with o in the background on an in-memory listener
// and waits until it answers health.
func startServe(t *testing.T, o Options) *running {
	t.Helper()
	l := newPipeListener()
	o.Listen = func(network, addr string) (net.Listener, error) {
		if network != "tcp" || addr != testHost {
			t.Errorf("Listen(%q, %q); want tcp, %s", network, addr, testHost)
		}
		return l, nil
	}
	stops := &atomic.Int32{}
	o.Stop = func() { stops.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{client: l.client(), done: make(chan int, 1), stops: stops}
	go func() { r.done <- Serve(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.done:
		case <-time.After(3 * time.Second):
			t.Error("Serve did not return at cleanup")
		}
	})
	if code := r.get(t, "/api/health"); code != 200 {
		t.Fatalf("GET /api/health = %d; want 200", code)
	}
	return r
}

func (r *running) get(t *testing.T, path string) int {
	t.Helper()
	resp, err := r.client.Get("http://" + testHost + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

func (r *running) postStop(t *testing.T, header map[string]string) int {
	t.Helper()
	req, err := http.NewRequest("POST", "http://"+testHost+"/api/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/stop: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// waitExit waits up to 2s for Serve to return and returns its code.
func (r *running) waitExit(t *testing.T) int {
	t.Helper()
	select {
	case code := <-r.done:
		r.done <- code // keep it for the cleanup
		return code
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not stop within 2s")
		return -1
	}
}

func (r *running) exited() bool {
	select {
	case code := <-r.done:
		r.done <- code
		return true
	default:
		return false
	}
}

func readRecordPID(t *testing.T) int {
	t.Helper()
	rec, err := dashboard.ReadServerRecord()
	if err != nil {
		t.Fatalf("ReadServerRecord: %v", err)
	}
	return rec.PID
}

func TestServe_WritesServerRecord(t *testing.T) {
	isolateCacheDir(t)
	startServe(t, testOptions(t, &fakeCollector{}))
	rec, err := dashboard.ReadServerRecord()
	if err != nil {
		t.Fatalf("ReadServerRecord: %v", err)
	}
	if rec.PID != os.Getpid() || rec.Port != testPort || rec.Version != testVersion || rec.URL != "http://127.0.0.1:7385" {
		t.Errorf("server record = %+v", rec)
	}
}

func TestServe_StopRequest(t *testing.T) {
	isolateCacheDir(t)
	r := startServe(t, testOptions(t, &fakeCollector{}))
	if pid := readRecordPID(t); pid != os.Getpid() {
		t.Fatalf("server.json pid = %d; want %d", pid, os.Getpid())
	}

	if code := r.postStop(t, map[string]string{"Origin": testOrigin, tokenHeader: testToken}); code != 202 {
		t.Fatalf("POST /api/stop = %d; want 202", code)
	}
	if code := r.waitExit(t); code != 0 {
		t.Errorf("Serve = %d; want 0", code)
	}
	if n := r.stops.Load(); n != 1 {
		t.Errorf("Stop calls = %d; want 1", n)
	}
	if _, err := dashboard.ReadServerRecord(); !errors.Is(err, dashboard.ErrNoServer) {
		t.Errorf("server.json still present after stop: %v", err)
	}
}

func TestServe_StopRejectedKeepsRunning(t *testing.T) {
	isolateCacheDir(t)
	r := startServe(t, testOptions(t, &fakeCollector{}))
	rejected := []map[string]string{
		{tokenHeader: testToken},
		{"Origin": "http://evil.example", tokenHeader: testToken},
		{"Origin": testOrigin},
		{"Origin": testOrigin, tokenHeader: "wrong"},
	}
	for _, header := range rejected {
		if code := r.postStop(t, header); code != 403 {
			t.Errorf("POST /api/stop %v = %d; want 403", header, code)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if r.exited() {
		t.Fatal("Serve stopped after rejected stop requests")
	}
	if n := r.stops.Load(); n != 0 {
		t.Errorf("Stop calls = %d; want 0", n)
	}
	if code := r.get(t, "/api/health"); code != 200 {
		t.Errorf("GET /api/health = %d; want 200", code)
	}
	if pid := readRecordPID(t); pid != os.Getpid() {
		t.Errorf("server.json pid = %d; want %d", pid, os.Getpid())
	}
}

func TestServe_StopEndsOpenEventStream(t *testing.T) {
	isolateCacheDir(t)
	shortTimings(t, time.Hour, time.Hour)
	r := startServe(t, testOptions(t, &fakeCollector{repo: "a"}))

	resp, err := r.client.Get("http://" + testHost + "/api/events")
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()
	stream := bufio.NewReader(resp.Body)
	line, err := stream.ReadString('\n')
	if err != nil || line != "retry: 3000\n" {
		t.Fatalf("first stream line = %q, %v; want retry: 3000", line, err)
	}
	// Keep reading like a browser does: net.Pipe has no buffer, so an unread
	// stream would block the server's last write.
	streamEnded := make(chan struct{})
	go func() {
		defer close(streamEnded)
		_, _ = io.Copy(io.Discard, stream)
	}()

	if code := r.postStop(t, map[string]string{"Origin": testOrigin, tokenHeader: testToken}); code != 202 {
		t.Fatalf("POST /api/stop = %d; want 202", code)
	}
	if code := r.waitExit(t); code != 0 {
		t.Errorf("Serve = %d; want 0", code)
	}
	select {
	case <-streamEnded:
	case <-time.After(2 * time.Second):
		t.Error("event stream still open after stop")
	}
}

// TestServe_NoIdleExit: with no client, no pipeline, and no session, a fake
// 24 h pass and the server still answers health — there is no idle timer.
func TestServe_NoIdleExit(t *testing.T) {
	isolateCacheDir(t)
	shortTimings(t, time.Millisecond, time.Millisecond)
	start := time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	var offset atomic.Int64
	oldNow := now
	now = func() time.Time { return start.Add(time.Duration(offset.Load())) }
	t.Cleanup(func() { now = oldNow })

	o := testOptions(t, &fakeCollector{})
	o.Roots = func(time.Time) ([]dashboard.Root, error) { return nil, nil }
	r := startServe(t, o)

	offset.Store(int64(24 * time.Hour))
	time.Sleep(50 * time.Millisecond)
	if r.exited() {
		t.Fatal("Serve exited with no client")
	}
	resp, err := r.client.Get("http://" + testHost + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	defer resp.Body.Close()
	var h dashboard.Health
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/health = %d, %v; want 200", resp.StatusCode, err)
	}
	if !h.StartedAt.Equal(start) {
		t.Errorf("startedAt = %v; want %v", h.StartedAt, start)
	}
}

func TestServe_Signals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals to self are not supported on windows")
	}
	cases := []struct {
		name      string
		sig       syscall.Signal
		otherPID  bool
		wantGone  bool
		wantStops int32
	}{
		{"SIGTERM removes own record", syscall.SIGTERM, false, true, 0},
		{"SIGINT removes own record", syscall.SIGINT, false, true, 0},
		{"SIGTERM keeps a newer server's record", syscall.SIGTERM, true, false, 0},
		{"SIGINT keeps a newer server's record", syscall.SIGINT, true, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateCacheDir(t)
			r := startServe(t, testOptions(t, &fakeCollector{}))
			otherPID := os.Getpid() + 100000
			if tc.otherPID {
				if err := dashboard.WriteServerRecord(dashboard.ServerRecord{PID: otherPID, Port: testPort}); err != nil {
					t.Fatal(err)
				}
			}
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if err := self.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			if code := r.waitExit(t); code != 0 {
				t.Errorf("Serve = %d; want 0", code)
			}
			_, err = dashboard.ReadServerRecord()
			gone := errors.Is(err, dashboard.ErrNoServer)
			if gone != tc.wantGone {
				t.Errorf("server.json gone = %v (%v); want %v", gone, err, tc.wantGone)
			}
			if !tc.wantGone && readRecordPID(t) != otherPID {
				t.Errorf("server.json pid changed; want %d", otherPID)
			}
			if n := r.stops.Load(); n != tc.wantStops {
				t.Errorf("Stop calls = %d; want %d", n, tc.wantStops)
			}
		})
	}
}

// githubURL is the one external link the page may hold.
const githubURL = "https://github.com/rnagrodzki/sdlc-plugin"

var (
	// htmlCommentRe matches an HTML comment.
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	// htmlScriptRe matches a script element: group 1 holds its attributes, group 2 its body.
	htmlScriptRe = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	// htmlTagRe matches an opening tag: group 1 holds the tag name, group 2 its attributes.
	htmlTagRe = regexp.MustCompile(`(?s)<([a-zA-Z][a-zA-Z0-9]*)\b([^>]*)>`)
	// htmlURLAttrRe matches a src or href attribute. Its value is in group 1, 2, or 3.
	htmlURLAttrRe = regexp.MustCompile(`(?is)\b(?:src|href)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	// htmlQuotedRe matches a quoted attribute value.
	htmlQuotedRe = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	// htmlStyleAttrRe matches an attribute named style.
	htmlStyleAttrRe = regexp.MustCompile(`(?i)(?:^|\s)style\s*=`)
	// htmlEventAttrRe matches an inline event handler attribute such as onclick.
	htmlEventAttrRe = regexp.MustCompile(`(?i)(?:^|\s)on[a-z]+\s*=`)
	// htmlIDRe matches an id attribute: group 1 holds the id.
	htmlIDRe = regexp.MustCompile(`\sid="([^"]+)"`)
	// htmlScriptSrcRe matches the src of a script element: group 1 holds the path.
	htmlScriptSrcRe = regexp.MustCompile(`<script\s+src="([^"]+)"`)
	// htmlExternalRe matches a URL with a scheme, or a protocol-relative URL.
	htmlExternalRe = regexp.MustCompile(`(?i)^(?:[a-z][a-z0-9+.-]*:|//)`)
)

// staticFile returns the text of one embedded page file, for example "app.css".
func staticFile(t *testing.T, name string) string {
	t.Helper()
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		t.Fatalf("read embedded static/%s: %v", name, err)
	}
	return string(b)
}

// htmlOpenTag returns the opening tag that holds id="<id>", or "" when the page has none.
func htmlOpenTag(page, id string) string {
	re := regexp.MustCompile(`<[^>]*\sid="` + regexp.QuoteMeta(id) + `"[^>]*>`)
	return re.FindString(page)
}

// TestStaticIndex_TitleAndSingleToken pins the page title and the single token placeholder.
func TestStaticIndex_TitleAndSingleToken(t *testing.T) {
	page := staticFile(t, "index.html")

	title := ""
	if m := regexp.MustCompile(`(?is)<title>(.*?)</title>`).FindStringSubmatch(page); m != nil {
		title = strings.TrimSpace(m[1])
	}
	if title != "sdlc signal room" {
		t.Errorf("index.html title = %q; want %q", title, "sdlc signal room")
	}
	if n := strings.Count(page, tokenPlaceholder); n != 1 {
		t.Errorf("index.html holds %q %d times; want 1", tokenPlaceholder, n)
	}
}

// TestStaticIndex_NoInlineCodeOrExternalURLs pins the rules that keep the page safe to serve:
// no inline script, style, or event handler, and no URL that leaves the server except the GitHub link.
func TestStaticIndex_NoInlineCodeOrExternalURLs(t *testing.T) {
	page := htmlCommentRe.ReplaceAllString(staticFile(t, "index.html"), "")

	for _, m := range htmlScriptRe.FindAllStringSubmatch(page, -1) {
		if !strings.Contains(m[1], "src=") {
			t.Errorf("index.html has a <script> with no src: %q", m[0])
		}
		if strings.TrimSpace(m[2]) != "" {
			t.Errorf("index.html has an inline <script> body: %q", m[2])
		}
	}
	if regexp.MustCompile(`(?i)<style\b`).MatchString(page) {
		t.Error("index.html has a <style> element")
	}
	for _, m := range htmlTagRe.FindAllStringSubmatch(page, -1) {
		attrs := htmlQuotedRe.ReplaceAllString(m[2], `""`)
		if htmlStyleAttrRe.MatchString(attrs) {
			t.Errorf("<%s> has a style attribute: %q", m[1], m[2])
		}
		if htmlEventAttrRe.MatchString(attrs) {
			t.Errorf("<%s> has an inline event handler: %q", m[1], m[2])
		}
	}

	github := 0
	for _, m := range htmlURLAttrRe.FindAllStringSubmatch(page, -1) {
		url := m[1] + m[2] + m[3]
		switch {
		case url == githubURL:
			github++
		case htmlExternalRe.MatchString(url):
			t.Errorf("index.html has the external URL %q", url)
		}
	}
	if github != 1 {
		t.Errorf("index.html links %s %d times; want 1", githubURL, github)
	}

	link := regexp.MustCompile(`(?is)<a\b([^>]*href="` + regexp.QuoteMeta(githubURL) + `"[^>]*)>(.*?)</a>`).FindStringSubmatch(page)
	if link == nil {
		t.Fatal("index.html has no <a> for the GitHub link")
	}
	for _, want := range []string{`rel="noopener noreferrer"`, `target="_blank"`} {
		if !strings.Contains(link[1], want) {
			t.Errorf("GitHub link attributes %q lack %s", link[1], want)
		}
	}
	if !strings.Contains(link[2], "GitHub") {
		t.Errorf("GitHub link text = %q; want it to name GitHub", link[2])
	}
}

// TestStaticIndex_IdsAndScripts pins the ids the page script builds into, including the detail
// viewer, the confirm dialog, and the Clear button, the tab wiring, the removed rail, and the
// script order.
func TestStaticIndex_IdsAndScripts(t *testing.T) {
	page := htmlCommentRe.ReplaceAllString(staticFile(t, "index.html"), "")

	counts := map[string]int{}
	for _, m := range htmlIDRe.FindAllStringSubmatch(page, -1) {
		counts[m[1]]++
	}
	for _, id := range []string{
		"conn", "conn-text", "totals", "stop-btn", "stop-dialog", "stop-dialog-text", "stop-confirm", "stop-cancel",
		"tab-pipelines", "tab-activity", "tab-history", "tab-preplans", "tab-setup",
		"n-pipelines", "n-activity", "n-history", "n-preplans", "n-setup",
		"filter-chips", "toggle-all", "panel-pipelines", "panel-activity", "panel-history", "panel-preplans", "feed",
		"panel-setup",
		"detail-dialog", "detail-title", "detail-content", "detail-close",
		"confirm-dialog", "confirm-text", "confirm-ok", "confirm-cancel", "clear-btn",
		"setup-review", "setup-review-title", "setup-review-body", "setup-review-ok", "setup-review-cancel",
	} {
		if counts[id] != 1 {
			t.Errorf("index.html has id %q %d times; want 1", id, counts[id])
		}
	}
	for _, id := range []string{"groups", "detail", "detail-body", "detail-hint", "empty", "learnings", "deferred"} {
		if counts[id] != 0 {
			t.Errorf("index.html still has the old id %q", id)
		}
	}
	if strings.Contains(page, "<aside") {
		t.Error("index.html still has an <aside> rail")
	}

	if n := strings.Count(page, `role="tablist"`); n != 1 {
		t.Errorf("index.html has %d tablists; want 1", n)
	}
	for _, name := range []string{"pipelines", "activity", "history", "preplans", "setup"} {
		tab, panel := htmlOpenTag(page, "tab-"+name), htmlOpenTag(page, "panel-"+name)
		if !strings.Contains(tab, `role="tab"`) || !strings.Contains(tab, `aria-controls="panel-`+name+`"`) {
			t.Errorf("tab %q = %s; want role=tab and aria-controls panel-%s", name, tab, name)
		}
		if !strings.Contains(panel, `role="tabpanel"`) || !strings.Contains(panel, `aria-labelledby="tab-`+name+`"`) {
			t.Errorf("panel %q = %s; want role=tabpanel and aria-labelledby tab-%s", name, panel, name)
		}
		if name != "pipelines" && !regexp.MustCompile(`\shidden[\s>]`).MatchString(panel) {
			t.Errorf("panel %q = %s; want it hidden at load", name, panel)
		}
	}

	var scripts []string
	for _, m := range htmlScriptSrcRe.FindAllStringSubmatch(page, -1) {
		scripts = append(scripts, m[1])
	}
	want := []string{"static/view.js", "static/render.js", "static/setup-view.js", "static/setup.js", "static/stats-view.js", "static/app.js"}
	if strings.Join(scripts, ",") != strings.Join(want, ",") {
		t.Errorf("script order = %v; want %v", scripts, want)
	}
}

// preplanStatusesJSRe finds the PREPLAN_STATUSES list in view.js,
// deferredPrioritiesJSRe finds the DEFERRED_PRIORITIES list, and jsQuotedRe
// finds each quoted value inside a list.
var (
	preplanStatusesJSRe    = regexp.MustCompile(`var PREPLAN_STATUSES = \[([^\]]*)\];`)
	deferredPrioritiesJSRe = regexp.MustCompile(`var DEFERRED_PRIORITIES = \[([^\]]*)\];`)
	jsQuotedRe             = regexp.MustCompile(`'([^']*)'`)
)

// jsListFromJS returns the quoted values of the list that re finds in the
// text of view.js, in source order. name is the list name for the failure.
func jsListFromJS(t *testing.T, js string, re *regexp.Regexp, name string) []string {
	t.Helper()
	m := re.FindStringSubmatch(js)
	if m == nil {
		t.Fatalf("view.js has no `var %s = [...];` line", name)
	}
	out := []string{}
	for _, q := range jsQuotedRe.FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	return out
}

// preplanStatusesFromJS returns the values of the PREPLAN_STATUSES list in
// the text of view.js, in source order.
func preplanStatusesFromJS(t *testing.T, js string) []string {
	t.Helper()
	return jsListFromJS(t, js, preplanStatusesJSRe, "PREPLAN_STATUSES")
}

// TestDeferredPriorityParity checks that DEFERRED_PRIORITIES in view.js
// equals the deferred priorities of the history package in value and order,
// and that the check sees a priority that is changed, removed or added. The
// chip counter of the page counts only the priorities in the list.
func TestDeferredPriorityParity(t *testing.T) {
	js := staticFile(t, "view.js")
	want := []string{history.PriorityHigh, history.PriorityMedium, history.PriorityLow}
	if got := jsListFromJS(t, js, deferredPrioritiesJSRe, "DEFERRED_PRIORITIES"); !reflect.DeepEqual(got, want) {
		t.Errorf("view.js DEFERRED_PRIORITIES = %q, history priorities = %q", got, want)
	}

	line := deferredPrioritiesJSRe.FindString(js)
	for name, drifted := range map[string]string{
		"priority renamed": strings.Replace(js, line, strings.Replace(line, "'low'", "'minor'", 1), 1),
		"priority removed": strings.Replace(js, line, strings.Replace(line, ", 'low'", "", 1), 1),
		"priority added":   strings.Replace(js, line, strings.Replace(line, "'low'", "'low', 'urgent'", 1), 1),
		"order changed":    strings.Replace(js, line, strings.Replace(line, "'high', 'medium'", "'medium', 'high'", 1), 1),
	} {
		if drifted == js {
			t.Fatalf("%s: the drift edit changed nothing; update the test to the view.js line", name)
		}
		if got := jsListFromJS(t, drifted, deferredPrioritiesJSRe, "DEFERRED_PRIORITIES"); reflect.DeepEqual(got, want) {
			t.Errorf("%s: the parity check did not see the change", name)
		}
	}
}

// TestPreplanStatusParity checks that PREPLAN_STATUSES in view.js equals
// tools.PreplanStatuses in value and order, and that the check sees a status
// that is changed, removed or added in the view.js text.
func TestPreplanStatusParity(t *testing.T) {
	js := staticFile(t, "view.js")
	want := tools.PreplanStatuses
	if got := preplanStatusesFromJS(t, js); !reflect.DeepEqual(got, want) {
		t.Errorf("view.js PREPLAN_STATUSES = %q, tools.PreplanStatuses = %q", got, want)
	}

	line := preplanStatusesJSRe.FindString(js)
	for name, drifted := range map[string]string{
		"status renamed": strings.Replace(js, line, strings.Replace(line, "'paused'", "'stopped'", 1), 1),
		"status removed": strings.Replace(js, line, strings.Replace(line, ", 'paused'", "", 1), 1),
		"status added":   strings.Replace(js, line, strings.Replace(line, "'paused'", "'paused', 'archived'", 1), 1),
		"order changed":  strings.Replace(js, line, strings.Replace(line, "'in progress', 'ready for plan'", "'ready for plan', 'in progress'", 1), 1),
	} {
		if drifted == js {
			t.Fatalf("%s: the drift edit changed nothing; update the test to the view.js line", name)
		}
		if got := preplanStatusesFromJS(t, drifted); reflect.DeepEqual(got, want) {
			t.Errorf("%s: the parity check did not see the change", name)
		}
	}
}

// cssRule is one top-level block of a stylesheet: a style rule, or an at-rule such as @media.
type cssRule struct {
	Prelude string // the selector list or the at-rule header, with whitespace collapsed
	Body    string // the text between the braces; empty for a statement such as @import
}

// cssFlat is a style rule with the header of the at-rule around it ("" at the top level).
type cssFlat struct {
	At        string
	Selectors []string
	Decls     map[string]string
}

// cssWant is one expected declaration: the value of prop in the rule for sel must contain has.
type cssWant struct{ at, sel, prop, has string }

var (
	// cssCommentRe matches a CSS comment.
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// hexColorRe matches a #RRGGBB color.
	hexColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	// cssVarRe matches a value that is one var() reference: group 1 holds the name.
	cssVarRe = regexp.MustCompile(`^var\((--[a-z0-9-]+)\)$`)
)

// parseCSS removes the comments from src and returns its top-level rules in order.
// It fails the test when the braces do not balance.
func parseCSS(t *testing.T, src string) []cssRule {
	t.Helper()
	src = cssCommentRe.ReplaceAllString(src, "")
	var rules []cssRule
	depth, start, bodyStart := 0, 0, 0
	prelude := ""
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '{':
			if depth == 0 {
				prelude = strings.Join(strings.Fields(src[start:i]), " ")
				bodyStart = i + 1
			}
			depth++
		case '}':
			depth--
			if depth < 0 {
				t.Fatalf("css: unmatched } at byte %d", i)
			}
			if depth == 0 {
				rules = append(rules, cssRule{Prelude: prelude, Body: src[bodyStart:i]})
				start = i + 1
			}
		case ';':
			if depth == 0 {
				rules = append(rules, cssRule{Prelude: strings.Join(strings.Fields(src[start:i]), " ")})
				start = i + 1
			}
		}
	}
	if depth != 0 {
		t.Fatalf("css: %d unclosed {", depth)
	}
	return rules
}

// cssDecls parses the declarations of a rule body into property -> value.
// A later declaration of the same property wins, as in the cascade.
func cssDecls(body string) map[string]string {
	decls := map[string]string{}
	for _, part := range strings.Split(body, ";") {
		prop, val, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		decls[strings.ToLower(strings.TrimSpace(prop))] = strings.Join(strings.Fields(val), " ")
	}
	return decls
}

// flattenCSS returns the style rules of rules, including the ones inside @media, @supports, and
// @container. Other at-rules, such as @font-face and @keyframes, are left out.
func flattenCSS(t *testing.T, rules []cssRule, at string) []cssFlat {
	t.Helper()
	var flat []cssFlat
	for _, r := range rules {
		switch {
		case strings.HasPrefix(r.Prelude, "@media"), strings.HasPrefix(r.Prelude, "@supports"), strings.HasPrefix(r.Prelude, "@container"):
			flat = append(flat, flattenCSS(t, parseCSS(t, r.Body), r.Prelude)...)
		case strings.HasPrefix(r.Prelude, "@"):
		default:
			var sels []string
			for _, s := range strings.Split(r.Prelude, ",") {
				sels = append(sels, strings.TrimSpace(s))
			}
			flat = append(flat, cssFlat{At: at, Selectors: sels, Decls: cssDecls(r.Body)})
		}
	}
	return flat
}

// cssLookup merges the declarations of every style rule that lists sel, inside the at-rule with
// the header at ("" is the top level). It fails the test when no rule matches.
func cssLookup(t *testing.T, rules []cssRule, at, sel string) map[string]string {
	t.Helper()
	merged := map[string]string{}
	found := false
	for _, r := range flattenCSS(t, rules, "") {
		if r.At != at {
			continue
		}
		for _, s := range r.Selectors {
			if s == sel {
				found = true
				for k, v := range r.Decls {
					merged[k] = v
				}
			}
		}
	}
	if !found {
		t.Errorf("app.css has no rule for %q in %q", sel, at)
	}
	return merged
}

// luminance returns the WCAG relative luminance of a #RRGGBB color.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	if !hexColorRe.MatchString(hex) {
		t.Fatalf("color %q is not #RRGGBB", hex)
	}
	channel := func(s string) float64 {
		v, err := strconv.ParseUint(s, 16, 8)
		if err != nil {
			t.Fatalf("color %q: %v", hex, err)
		}
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(hex[1:3]) + 0.7152*channel(hex[3:5]) + 0.0722*channel(hex[5:7])
}

// contrast returns the WCAG contrast ratio of two #RRGGBB colors.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// TestStaticCSS_TextContrast pins the contrast of every text color against --void, and pins that
// no color declaration uses a color outside that checked set (for example --rail-dim).
func TestStaticCSS_TextContrast(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))
	root := cssLookup(t, rules, "", ":root")
	void := root["--void"]

	checked := map[string]bool{}
	for _, name := range []string{"--ivory", "--rail", "--signal-green", "--signal-amber", "--signal-red", "--scan-cyan"} {
		checked[name] = true
		val := root[name]
		if val == "" {
			t.Errorf("app.css has no %s on :root", name)
			continue
		}
		if got := contrast(t, val, void); got < 4.5 {
			t.Errorf("%s %s on --void %s = %.2f:1; want 4.5:1 or more", name, val, void, got)
		}
	}

	for _, r := range flattenCSS(t, rules, "") {
		val, ok := r.Decls["color"]
		if !ok {
			continue
		}
		who := strings.Join(r.Selectors, ", ")
		switch {
		case val == "inherit" || val == "currentColor":
		case cssVarRe.MatchString(val):
			if name := cssVarRe.FindStringSubmatch(val)[1]; !checked[name] {
				t.Errorf("%s: color %s is not a checked text color", who, name)
			}
		case hexColorRe.MatchString(val):
			if got := contrast(t, val, void); got < 4.5 {
				t.Errorf("%s: color %s on --void = %.2f:1; want 4.5:1 or more", who, val, got)
			}
		default:
			t.Errorf("%s: color %q is not a checked text color", who, val)
		}
	}
}

// TestStaticCSS_FontAndPalette pins that the enamel palette is gone and that the font loads from
// the bundled file, not from a font installed on the machine.
func TestStaticCSS_FontAndPalette(t *testing.T) {
	css := staticFile(t, "app.css")
	if strings.Contains(css, "--enamel") {
		t.Error("app.css still uses --enamel")
	}
	if regexp.MustCompile(`(?i)@import|https?://`).MatchString(cssCommentRe.ReplaceAllString(css, "")) {
		t.Error("app.css loads something from outside the server")
	}

	var face map[string]string
	for _, r := range parseCSS(t, css) {
		if r.Prelude == "@font-face" {
			face = cssDecls(r.Body)
		}
	}
	if face == nil {
		t.Fatal("app.css has no @font-face")
	}
	if !strings.Contains(face["src"], `url("fonts/BarlowSemiCondensed-SemiBold.woff2")`) || strings.Contains(face["src"], "local(") {
		t.Errorf("@font-face src = %q; want the bundled url(...) file and no local()", face["src"])
	}
	if _, err := staticFS.ReadFile("static/fonts/BarlowSemiCondensed-SemiBold.woff2"); err != nil {
		t.Errorf("the bundled font file is not embedded: %v", err)
	}
}

// TestStaticCSS_LayoutRules pins the layout rules: a 56 px header, one scroll box (the stage), the
// block grid and tiles, the track of stations (no width cap, 112 px for each station, wrap to a
// new row), the right-anchored detail panel (full height without vh, no overflow rule), the
// cursor of stations, and the rules for a narrow page.
func TestStaticCSS_LayoutRules(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))

	for _, w := range []cssWant{
		{"", "[hidden]", "display", "none"},
		{"", ".shell", "grid-template-rows", "56px"},
		{"", ".stage", "overflow-y", "auto"},
		{"", ".filter-bar", "position", "sticky"},
		{"", ".step-detail", "grid-template-columns", "repeat(auto-fill, minmax(min(100%, 400px), 1fr))"},
		{"", ".step-detail", "gap", "14px"},
		{"", ".step-sec.wide", "grid-column", "1 / -1"},
		{"@container (min-width: 830px)", ".step-sec.span2", "grid-column", "span 2"},
		{"", ".step-sec", "padding", "12px 16px"},
		{"", ".step-sec", "border-radius", "8px"},
		{"", ".step-sec:not([open])", "align-self", "start"},
		{"", ".step-sec.selected", "border-color", "var(--scan-cyan-dim)"},
		{"", ".waves", "grid-template-columns", "minmax(min(100%, 320px), 1fr)"},
		{"", ".dim-cols", "grid-template-columns", "minmax(100px, 170px)"},
		{"", ".track", "grid-template-columns", "repeat(auto-fill, 112px)"},
		{"", ".track", "justify-content", "start"},
		{"", ".track", "overflow-x", "clip"},
		{"", ".detail-dialog", "margin", "0 0 0 auto"},
		{"", ".detail-dialog", "inset-block", "0"},
		{"", ".detail-dialog", "max-height", "none"},
		{"", ".detail-dialog", "height", "100%"},
		{"", ".detail-dialog", "width", "min(36rem, 100%)"},
		{"", ".detail-text", "white-space", "pre-wrap"},
		{"", ".act-grid", "grid-template-columns", "minmax(min(100%, 560px), 1fr)"},
		{"", ".hist-panel", "max-width", "1180px"},
		{"", ".station", "cursor", "default"},
		{"", ".station.has-section", "cursor", "pointer"},
		{"@media (max-width: 1000px)", ".counts", "display", "none"},
	} {
		got := cssLookup(t, rules, w.at, w.sel)[w.prop]
		if !strings.Contains(got, w.has) {
			t.Errorf("%s { %s } = %q; want it to contain %q", w.sel, w.prop, got, w.has)
		}
	}

	for _, r := range flattenCSS(t, rules, "") {
		who := strings.Join(r.Selectors, ", ")
		for _, s := range r.Selectors {
			if s == ".rail" || s == ".layout" {
				t.Errorf("app.css still styles the old layout selector %s", s)
			}
			if s == ".track" {
				for _, prop := range []string{"max-width", "width"} {
					if v, ok := r.Decls[prop]; ok {
						t.Errorf(".track { %s: %s }: the track must use the full panel width", prop, v)
					}
				}
			}
			if s == ".detail-dialog" || strings.HasPrefix(s, ".detail-dialog ") {
				for prop, v := range r.Decls {
					if strings.HasPrefix(prop, "overflow") {
						t.Errorf(".detail-dialog { %s: %s }: the browser scrolls the dialog; the rule must not set overflow", prop, v)
					}
					if strings.Contains(v, "vh") {
						t.Errorf(".detail-dialog { %s: %s }: the panel is full height through height: 100%%, not vh", prop, v)
					}
				}
			}
		}
		for _, prop := range []string{"overflow", "overflow-y"} {
			for _, v := range strings.Fields(r.Decls[prop]) {
				if (v == "auto" || v == "scroll") && who != ".stage" {
					t.Errorf("%s { %s: %s }: only .stage may be a scroll box", who, prop, v)
				}
			}
		}
		if v := r.Decls["max-height"]; strings.Contains(v, "vh") {
			t.Errorf("%s { max-height: %s }: a list must not have a viewport-high box", who, v)
		}
	}
}

// TestStaticCSS_AttentionRules pins the look of a run that waits for a person: the cyan edge of the
// block, the cyan banner and header count, the pulse of the lamp with its reduced-motion override,
// and the rule order of the lamp (.lamp.waiting and .lamp.running have the same specificity).
func TestStaticCSS_AttentionRules(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))
	const reduce = "@media (prefers-reduced-motion: reduce)"

	for _, w := range []cssWant{
		{"", ".pipe-block.attn", "border-left", "3px solid var(--scan-cyan)"},
		{"", ".attn-bar", "color", "var(--scan-cyan)"},
		{"", ".attn-text", "color", "var(--ivory)"},
		{"", ".counts .c-wait strong", "color", "var(--scan-cyan)"},
		{"", ".lamp.waiting", "animation", "waitpulse 1.6s ease-in-out infinite"},
		{reduce, ".lamp.waiting", "box-shadow", "0 0 0 2px var(--scan-cyan)"},
	} {
		got := cssLookup(t, rules, w.at, w.sel)[w.prop]
		if !strings.Contains(got, w.has) {
			t.Errorf("%s { %s } = %q; want it to contain %q", w.sel, w.prop, got, w.has)
		}
	}
	if got := cssLookup(t, rules, reduce, ".lamp.waiting")["animation"]; got != "none" {
		t.Errorf("%s .lamp.waiting { animation } = %q; want none", reduce, got)
	}

	var keyframes string
	for _, r := range rules {
		if r.Prelude == "@keyframes waitpulse" {
			keyframes = r.Body
		}
	}
	if !strings.Contains(keyframes, "box-shadow: 0 0 0 4px transparent") {
		t.Errorf("@keyframes waitpulse = %q; want a box-shadow ring that grows to 4px, so the 8px lamp does not grow", keyframes)
	}

	order := map[string]int{}
	for i, r := range flattenCSS(t, rules, "") {
		for _, sel := range r.Selectors {
			if _, seen := order[sel]; !seen && r.At == "" {
				order[sel] = i
			}
		}
	}
	running, okRunning := order[".lamp.running"]
	waiting, okWaiting := order[".lamp.waiting"]
	if !okRunning || !okWaiting || waiting < running {
		t.Errorf("rule index of .lamp.running = %d (found %v), .lamp.waiting = %d (found %v); .lamp.waiting must come after .lamp.running to win", running, okRunning, waiting, okWaiting)
	}
}

// TestStaticCSS_MotionAndFallbacks pins that every animated rule has a reduced-motion override,
// and that the panels turn opaque when backdrop-filter is missing.
func TestStaticCSS_MotionAndFallbacks(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))
	const reduce = "@media (prefers-reduced-motion: reduce)"

	stopped := map[string]string{}
	var animated []string
	for _, r := range flattenCSS(t, rules, "") {
		anim, has := r.Decls["animation"]
		for _, sel := range r.Selectors {
			switch {
			case r.At == reduce:
				stopped[sel] = anim
			case has && anim != "none":
				animated = append(animated, sel)
			}
		}
	}
	if len(animated) == 0 {
		t.Fatal("app.css has no animated rule; this check would pass for nothing")
	}
	for _, sel := range animated {
		if stopped[sel] != "none" {
			t.Errorf("%s is animated and has no animation: none inside %s", sel, reduce)
		}
	}

	const noBackdrop = "@supports not (backdrop-filter: blur(1px))"
	for _, sel := range []string{".topbar", ".filter-bar", ".track-panel", ".list-panel"} {
		bg := cssLookup(t, rules, noBackdrop, sel)["background"]
		if bg == "" || strings.Contains(bg, "rgba(") {
			t.Errorf("%s background inside %s = %q; want an opaque color", sel, noBackdrop, bg)
		}
	}
}

// TestStaticCSS_GlassFill pins the black glass of the popups and the right panel: the neutral
// fill token and the 5px blur, on both dialog classes.
func TestStaticCSS_GlassFill(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))

	if got := cssLookup(t, rules, "", ":root")["--glass-fill-dialog"]; got != "rgba(0,0,0,0.38)" {
		t.Errorf(":root --glass-fill-dialog = %q; want rgba(0,0,0,0.38)", got)
	}
	for _, sel := range []string{".stop-dialog", ".detail-dialog"} {
		decls := cssLookup(t, rules, "", sel)
		if !strings.Contains(decls["background"], "var(--glass-fill-dialog)") {
			t.Errorf("%s background = %q; want it to use var(--glass-fill-dialog)", sel, decls["background"])
		}
		for _, prop := range []string{"backdrop-filter", "-webkit-backdrop-filter"} {
			if !strings.HasPrefix(decls[prop], "blur(5px)") {
				t.Errorf("%s %s = %q; want it to start with blur(5px)", sel, prop, decls[prop])
			}
		}
	}
}

// TestStaticCSS_BackdropSharp pins that the scrim behind the dialogs has no blur, so only the
// area behind the dialog box is soft.
func TestStaticCSS_BackdropSharp(t *testing.T) {
	rules := parseCSS(t, staticFile(t, "app.css"))
	for _, sel := range []string{".stop-dialog::backdrop", ".detail-dialog::backdrop"} {
		decls := cssLookup(t, rules, "", sel)
		if decls["background"] == "" {
			t.Errorf("%s has no background; want a scrim fill", sel)
		}
		for _, prop := range []string{"backdrop-filter", "-webkit-backdrop-filter"} {
			if v, has := decls[prop]; has {
				t.Errorf("%s has %s: %s; want no blur on the scrim", sel, prop, v)
			}
		}
	}
}

// TestStaticHTML_CloseIconFirst pins that the detail viewer closes with an icon button that is
// the first child of the panel, is named Close for assistive tech, and holds no visible text.
func TestStaticHTML_CloseIconFirst(t *testing.T) {
	page := htmlCommentRe.ReplaceAllString(staticFile(t, "index.html"), "")

	panel := regexp.MustCompile(`(?s)<dialog\b[^>]*\bid="detail-dialog"[^>]*>(.*?)</dialog>`).FindStringSubmatch(page)
	if panel == nil {
		t.Fatal("index.html has no <dialog id=\"detail-dialog\">")
	}
	first := regexp.MustCompile(`(?s)^<button\b([^>]*)>(.*?)</button>`).FindStringSubmatch(strings.TrimSpace(panel[1]))
	if first == nil {
		t.Fatalf("the first child of #detail-dialog is not a <button>: %.60q", strings.TrimSpace(panel[1]))
	}
	if !regexp.MustCompile(`\bid="detail-close"`).MatchString(first[1]) {
		t.Errorf("the first <button> of #detail-dialog has attributes %q; want id=\"detail-close\"", first[1])
	}
	if !regexp.MustCompile(`\baria-label="Close"`).MatchString(first[1]) {
		t.Errorf("#detail-close has attributes %q; want aria-label=\"Close\"", first[1])
	}
	if text := strings.TrimSpace(regexp.MustCompile(`(?s)<svg\b.*?</svg>`).ReplaceAllString(first[2], "")); text != "" {
		t.Errorf("#detail-close holds the text %q; want an icon only", text)
	}
	if n := strings.Count(page, `id="detail-close"`); n != 1 {
		t.Errorf("index.html has %d elements with id=\"detail-close\"; want 1", n)
	}
}

// htmlSinkNames are the DOM properties and methods that turn a string into markup.
var htmlSinkNames = []string{"innerHTML", "outerHTML", "insertAdjacentHTML"}

// stripJSComments removes the // and /* */ comments from src and keeps everything else, including
// the text of strings. It is a small lexer for the page scripts. It does not read regular
// expression literals, so a regex that holds a quote can hide code. It returns an error when src
// ends inside a string or a block comment, which is the sign of such a misread.
func stripJSComments(src string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				} else if src[j] == '\n' && c != '`' {
					return "", fmt.Errorf("unterminated string at byte %d", i)
				}
				j++
			}
			if j >= len(src) {
				return "", fmt.Errorf("unterminated string at byte %d", i)
			}
			out.WriteString(src[i : j+1])
			i = j + 1
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return "", fmt.Errorf("unterminated block comment at byte %d", i)
			}
			i += end + 4
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), nil
}

// findHTMLSinks returns the HTML string sinks that the code of src uses. Comments do not count.
func findHTMLSinks(src string) ([]string, error) {
	code, err := stripJSComments(src)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, name := range htmlSinkNames {
		if strings.Contains(code, name) {
			found = append(found, name)
		}
	}
	return found, nil
}

// TestFindHTMLSinks pins how the sink check reads comments, strings, and code.
func TestFindHTMLSinks(t *testing.T) {
	cases := []struct {
		name, src string
		want      string
		wantErr   bool
	}{
		{"code", "el.innerHTML = x;", "innerHTML", false},
		{"outer", "el.outerHTML = x;", "outerHTML", false},
		{"insert", "el.insertAdjacentHTML('beforeend', x);", "insertAdjacentHTML", false},
		{"line comment", "// never innerHTML\nel.textContent = x;", "", false},
		{"block comment", "/* outerHTML */ el.textContent = x;", "", false},
		{"code after comment", "// ok\nel.innerHTML = x;", "innerHTML", false},
		{"comment marker in string", "var u = 'http://a'; el.innerHTML = x;", "innerHTML", false},
		{"sink in string", "var s = \"innerHTML\";", "innerHTML", false},
		{"escaped quote", `var s = 'it\'s // x'; el.innerHTML = x;`, "innerHTML", false},
		{"template", "var s = `a // b`; el.insertAdjacentHTML(x);", "insertAdjacentHTML", false},
		{"unterminated string", "var s = 'abc\nel.innerHTML = x;", "", true},
		{"unterminated block", "/* innerHTML", "", true},
	}
	for _, tc := range cases {
		got, err := findHTMLSinks(tc.src)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: error = %v; want error %v", tc.name, err, tc.wantErr)
			continue
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: sinks = %v; want %q", tc.name, got, tc.want)
		}
	}
}

// TestStaticJS_NoHTMLStringSinks pins that no page script turns a string into markup. Snapshot
// text must enter the page through textContent only.
func TestStaticJS_NoHTMLStringSinks(t *testing.T) {
	for _, name := range []string{"app.js", "view.js", "render.js", "setup-view.js", "setup.js", "stats-view.js"} {
		sinks, err := findHTMLSinks(staticFile(t, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(sinks) > 0 {
			t.Errorf("%s uses %v; use textContent", name, sinks)
		}
	}
}

var (
	// jsPageGlobalRe matches the page globals document and window as whole words.
	jsPageGlobalRe = regexp.MustCompile(`\b(document|window)\b`)
	// jsByIDCallRe matches any call of byId.
	jsByIDCallRe = regexp.MustCompile(`\bbyId\s*\(`)
	// jsByIDDefRe matches the definition of byId.
	jsByIDDefRe = regexp.MustCompile(`\bfunction\s+byId\s*\(`)
	// jsByIDLiteralRe matches a byId call with one quoted id: group 1 or 2 holds the id.
	jsByIDLiteralRe = regexp.MustCompile(`\bbyId\(\s*(?:'([^']*)'|"([^"]*)")\s*\)`)
)

// findPageGlobals returns each use of document or window in the code of src. Comments do not count.
func findPageGlobals(src string) ([]string, error) {
	code, err := stripJSComments(src)
	if err != nil {
		return nil, err
	}
	return jsPageGlobalRe.FindAllString(code, -1), nil
}

// byIDCalls returns the ids of the byId calls in the code of src, and the number of calls whose
// argument is not one quoted string. Comments and the definition of byId do not count.
func byIDCalls(src string) (ids []string, dynamic int, err error) {
	code, err := stripJSComments(src)
	if err != nil {
		return nil, 0, err
	}
	for _, m := range jsByIDLiteralRe.FindAllStringSubmatch(code, -1) {
		ids = append(ids, m[1]+m[2])
	}
	calls := len(jsByIDCallRe.FindAllString(code, -1)) - len(jsByIDDefRe.FindAllString(code, -1))
	return ids, calls - len(ids), nil
}

// TestFindPageGlobals pins how the render.js global check reads comments, strings, and names.
func TestFindPageGlobals(t *testing.T) {
	cases := []struct {
		name, src string
		want      string
	}{
		{"document", "var a = document.title;", "document"},
		{"window", "window.x = 1;", "window"},
		{"both", "document.body; window.x;", "document,window"},
		{"line comment", "// document and window\nvar a = doc;", ""},
		{"block comment", "/* window */ doc.createElement('p');", ""},
		{"longer name", "doc.documentElement; windowSize;", ""},
		{"in a string", "var s = 'window';", "window"},
	}
	for _, tc := range cases {
		got, err := findPageGlobals(tc.src)
		if err != nil {
			t.Errorf("%s: error = %v", tc.name, err)
			continue
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: globals = %v; want %q", tc.name, got, tc.want)
		}
	}
}

// TestStaticRenderJS_NoPageGlobals pins that render.js reaches the page only through the doc
// argument of each builder, so the Node tests can pass a fake document.
func TestStaticRenderJS_NoPageGlobals(t *testing.T) {
	src := staticFile(t, "render.js")
	if !strings.Contains(src, "function el(doc,") {
		t.Fatal("render.js has no el(doc, ...) builder; the check reads the wrong file")
	}
	found, err := findPageGlobals(src)
	if err != nil {
		t.Fatalf("render.js: %v", err)
	}
	if len(found) > 0 {
		t.Errorf("render.js uses the page globals %v outside comments; take the document as the doc argument", found)
	}
}

// TestStaticSetupJS_NoPageGlobals pins that the Setup adapter reaches the page only
// through its inputs. The Node test loads the file. setup.js is a copy of the
// approved draft and keeps its page globals.
func TestStaticSetupJS_NoPageGlobals(t *testing.T) {
	for _, name := range []string{"setup-view.js"} {
		found, err := findPageGlobals(staticFile(t, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(found) > 0 {
			t.Errorf("%s uses the page globals %v outside comments", name, found)
		}
	}
}

// TestByIDCalls pins how the id check reads byId calls.
func TestByIDCalls(t *testing.T) {
	cases := []struct {
		name, src   string
		wantIDs     string
		wantDynamic int
	}{
		{"definition only", "function byId(id) { return document.getElementById(id); }", "", 0},
		{"literal", "byId('feed'); byId(\"conn\");", "feed,conn", 0},
		{"dynamic", "byId('tab-' + name);", "", 1},
		{"comment", "// byId('gone')\nbyId('feed');", "feed", 0},
	}
	for _, tc := range cases {
		ids, dynamic, err := byIDCalls(tc.src)
		if err != nil {
			t.Errorf("%s: error = %v", tc.name, err)
			continue
		}
		if strings.Join(ids, ",") != tc.wantIDs || dynamic != tc.wantDynamic {
			t.Errorf("%s: ids = %v, dynamic = %d; want %q, %d", tc.name, ids, dynamic, tc.wantIDs, tc.wantDynamic)
		}
	}
}

// TestStaticAppJS_ByIDsExistInIndex pins that every byId call in app.js names an id of index.html.
// Each call takes one quoted id, so the check sees every id the script reads.
func TestStaticAppJS_ByIDsExistInIndex(t *testing.T) {
	page := htmlCommentRe.ReplaceAllString(staticFile(t, "index.html"), "")
	pageIDs := map[string]bool{}
	for _, m := range htmlIDRe.FindAllStringSubmatch(page, -1) {
		pageIDs[m[1]] = true
	}

	ids, dynamic, err := byIDCalls(staticFile(t, "app.js"))
	if err != nil {
		t.Fatalf("app.js: %v", err)
	}
	if len(ids) == 0 {
		t.Fatal("app.js has no byId('<id>') call; the check reads the wrong file")
	}
	if dynamic > 0 {
		t.Errorf("app.js has %d byId call(s) without one quoted id; write each id as a literal", dynamic)
	}
	for _, id := range ids {
		if !pageIDs[id] {
			t.Errorf("app.js calls byId(%q), but index.html has no element with that id", id)
		}
	}
}

// TestStaticAppJS_TitleAndElapsedTimer pins that app.js sets the tab title through draw.scopedTitle in
// render (a filter change renders too), and that it runs one 1 s timer that calls draw.tickElapsed.
// The title and elapsed logic is in render.js, where the Node tests run it; the two app.js wrappers
// hold no branch.
func TestStaticAppJS_TitleAndElapsedTimer(t *testing.T) {
	code, err := stripJSComments(staticFile(t, "app.js"))
	if err != nil {
		t.Fatalf("app.js: %v", err)
	}
	// body returns the text of the top-level function that starts with sig, up to its closing brace.
	body := func(sig string) string {
		start := strings.Index(code, sig)
		if start < 0 {
			t.Fatalf("app.js has no %q", sig)
		}
		end := strings.Index(code[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("app.js: %q has no closing brace at column 0", sig)
		}
		return code[start : start+end]
	}

	sync := body("function syncTitle(")
	if !strings.Contains(sync, "document.title = draw.scopedTitle(view, BASE_TITLE, repos, scope);") {
		t.Errorf("syncTitle = %q; want it to set document.title = draw.scopedTitle(view, BASE_TITLE, repos, scope)", sync)
	}
	if render := body("function render("); !strings.Contains(render, "syncTitle(repos, scope);") {
		t.Errorf("render = %q; want it to call syncTitle(repos, scope)", render)
	}
	if scope := body("function applyScope("); !strings.Contains(scope, "render(ui.lastSnapshot);") {
		t.Errorf("applyScope = %q; want it to call render, so a filter change updates the title", scope)
	}

	if n := strings.Count(code, "setInterval("); n != 1 {
		t.Errorf("app.js calls setInterval %d times; want exactly 1 timer", n)
	}
	if !strings.Contains(code, "window.setInterval(tickElapsed, ELAPSED_TICK_MS);") {
		t.Error("app.js does not start the timer with window.setInterval(tickElapsed, ELAPSED_TICK_MS)")
	}
	if !strings.Contains(code, "var ELAPSED_TICK_MS = 1000;") {
		t.Error("app.js does not set ELAPSED_TICK_MS to 1000 (1 s)")
	}
	tick := body("function tickElapsed(")
	if !strings.Contains(tick, "draw.tickElapsed(document, view, Date.now());") {
		t.Errorf("tickElapsed = %q; want it to call draw.tickElapsed(document, view, Date.now())", tick)
	}
	// The wrappers hold no branch and no loop: that logic is in render.js, where Node runs it.
	for name, fn := range map[string]string{"syncTitle": sync, "tickElapsed": tick} {
		for _, banned := range []string{"if (", "for (", "while (", "?", ".filter(", "querySelectorAll"} {
			if strings.Contains(fn, banned) {
				t.Errorf("%s = %q; want no %q, move the logic to render.js", name, fn, banned)
			}
		}
	}
}

// TestStaticAppJS_DimensionGridObserver pins the wiring that packs the review
// dimension cards: every feed render observes each .dim-grid, and a size change
// of a grid packs it again through render.js.
func TestStaticAppJS_DimensionGridObserver(t *testing.T) {
	code, err := stripJSComments(staticFile(t, "app.js"))
	if err != nil {
		t.Fatalf("app.js: %v", err)
	}
	// body returns the text of the top-level function that starts with sig, up to its closing brace.
	body := func(sig string) string {
		start := strings.Index(code, sig)
		if start < 0 {
			t.Fatalf("app.js has no %q", sig)
		}
		end := strings.Index(code[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("app.js: %q has no closing brace at column 0", sig)
		}
		return code[start : start+end]
	}

	if watch := body("function watchDimensionGrids("); !strings.Contains(watch, "dimObserver.observe(grid);") {
		t.Errorf("watchDimensionGrids = %q; want it to call dimObserver.observe(grid)", watch)
	}
	// dimObserver is a var that holds the ResizeObserver, not a function, so the check reads the whole file.
	if !strings.Contains(code, "draw.packDimensionGrid(entry.target, view);") {
		t.Error("app.js does not pack a resized grid with draw.packDimensionGrid(entry.target, view)")
	}
	if feed := body("function renderFeed("); !strings.Contains(feed, "watchDimensionGrids();") {
		t.Errorf("renderFeed = %q; want it to call watchDimensionGrids()", feed)
	} else if !strings.Contains(feed, "repo-warning") {
		t.Errorf("renderFeed = %q; want it to draw the repo warning lines", feed)
	}
}
