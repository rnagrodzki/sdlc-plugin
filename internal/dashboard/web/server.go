// Package web serves the local sdlc dashboard page and its JSON/SSE API on
// 127.0.0.1. It is started by "sdlc dashboard serve" (see cmd/sdlc) and is
// stopped by POST /api/stop, SIGTERM, or SIGINT — it has no idle timer.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

const (
	// DefaultPort is the --port value when the flag is not given.
	DefaultPort = 7385
	minPort     = 1024
	maxPort     = 65535

	// PortError is the exact stderr line for a bad --port value.
	PortError = "sdlc dashboard: --port must be 1024-65535"
	// UsageError is the stderr line for a bad "sdlc dashboard" command line.
	UsageError = "usage: sdlc dashboard serve [--port N]"

	// tokenPlaceholder is the text in static/index.html that GET / replaces
	// with this server start's token.
	tokenPlaceholder = "{{SDLC_TOKEN}}"
	// tokenHeader carries the token on every state-changing request.
	tokenHeader = "X-Sdlc-Token"
	// maxMutationBody is the largest body guardMutation accepts.
	maxMutationBody = 8 << 10
	// maxSetupSaveBody is the largest body the Setup save route accepts. A save
	// can carry guardrail text, so it needs more room than other routes.
	maxSetupSaveBody = 64 << 10
	// maxDetailID is the longest id, in bytes, that a detail route accepts. A
	// run or session id is far shorter; the limit stops a large query value
	// before the collect.
	maxDetailID = 256
	// maxDetailRepo is the longest repo, in bytes, that a detail route accepts:
	// the Linux PATH_MAX.
	maxDetailRepo = 4096
	// sseRetryMillis is the reconnect delay the page's EventSource uses.
	sseRetryMillis = 3000
)

// Timings are package variables so tests can shorten them.
var (
	// snapshotPollInterval is how often the shared collect loop of the
	// /api/events streams collects a snapshot and compares its hash with the
	// last one sent. A loop reads it once, when it starts.
	snapshotPollInterval = 2 * time.Second
	// pingInterval is how often /api/events sends an SSE comment line, so
	// proxies and the browser keep the stream open.
	pingInterval = 15 * time.Second
	// shutdownTimeout bounds the graceful shutdown; after it the server
	// closes every connection.
	shutdownTimeout = 1 * time.Second
	// healthProbeTimeout bounds the health call on a busy port.
	healthProbeTimeout = 1 * time.Second
	// now is the clock of the server (startedAt, snapshot time).
	now = time.Now
	// stderr receives the server's error lines.
	stderr io.Writer = os.Stderr
)

// Options configures Serve. Every function field is required except Stop,
// Archive, ClearCache, LearningBody, DeletePreplan, DeleteDeferred,
// DeleteLearning, SetPreplanStatus, DeleteRuns, DismissWait, RunDetail,
// SessionDetail, ItemGet, ItemSave and ItemDelete. A route whose function field is nil answers 500 with a
// suggestion instead of failing at start.
type Options struct {
	Port    int
	Version string
	// Token is 64 hex chars (see NewToken); tests pass a fixed value. An empty
	// Token makes Serve create one, so a stop request can never match "".
	Token string
	// Stop is called after POST /api/stop is accepted (production: cancels
	// the Serve context). Serve stops itself either way; tests record the call.
	Stop func()
	// Roots lists the registered repo roots (production: dashboard.Roots).
	Roots func(now time.Time) ([]dashboard.Root, error)
	// Collect builds the snapshot of roots (production: a closure over
	// tools.CollectDashboardSnapshot with the binary's version).
	Collect func(roots []string, now time.Time) tools.DashboardSnapshot
	// Listen opens the listener (production: net.Listen).
	Listen func(network, addr string) (net.Listener, error)
	// Health calls GET /api/health on 127.0.0.1:port (production:
	// dashboard.DefaultDeps().Health).
	Health func(port int, timeout time.Duration) (dashboard.Health, error)
	// Archive moves the files of one run into run-archive/ (production:
	// tools.ArchiveRun). POST /api/run-archive calls it.
	Archive func(in tools.ArchiveRunIn, now time.Time) (tools.ArchiveRunOut, error)
	// ClearCache deletes the regenerable cache files of one repo (production:
	// a closure over tools.ClearCache with the server log path).
	// POST /api/cache-clear calls it.
	ClearCache func(root string, now time.Time) (tools.ClearCacheOut, error)
	// LearningBody returns the text of one learning entry (production:
	// tools.DashboardLearningBody). GET /api/learning calls it.
	LearningBody func(root, date, heading string) (tools.DashboardLearningBodyOut, error)
	// DeletePreplan deletes one preplan topic file (production:
	// tools.DashboardDeletePreplan). POST /api/preplan-delete calls it.
	DeletePreplan func(root, slug string) (tools.DashboardDeleteOut, error)
	// DeleteDeferred deletes one deferred item (production:
	// tools.DashboardDeleteDeferred). POST /api/deferred-delete calls it.
	DeleteDeferred func(root, id string) (tools.DashboardDeleteOut, error)
	// DeleteLearning deletes one learning entry (production:
	// tools.DashboardDeleteLearning). POST /api/learning-delete calls it.
	DeleteLearning func(root, date, heading string) (tools.DashboardDeleteOut, error)
	// SetPreplanStatus sets the Status line of one preplan topic file
	// (production: tools.DashboardSetPreplanStatus). POST /api/preplan-status
	// calls it.
	SetPreplanStatus func(root, slug, status string) (tools.DashboardPreplanStatusOut, error)
	// DeleteRuns deletes History rows of runs.jsonl (production:
	// tools.DashboardDeleteRuns). POST /api/history-delete calls it.
	DeleteRuns func(root string, rows []tools.DashboardRunKey) (tools.DashboardDeleteOut, error)
	// DismissWait deletes one wait record (production:
	// tools.DashboardDismissWait). POST /api/wait-dismiss calls it.
	DismissWait func(root, kind, sessionID, toolUseID string) (tools.DashboardDeleteOut, error)
	// RunDetail returns the full steps and issues of one run (production:
	// tools.DashboardRunDetail). GET /api/run-detail calls it.
	RunDetail func(root, id string, now time.Time) (tools.DashboardRunDetailOut, error)
	// SessionDetail returns the timeline and command groups of one session
	// (production: tools.DashboardSessionDetail). GET /api/session-detail calls it.
	SessionDetail func(root, id string, now time.Time) (tools.DashboardSessionDetailOut, error)
	// SetupFields returns the setup sections and the fields of each one
	// (production: tools.DashboardSetupFields). GET /api/setup-fields calls it.
	SetupFields func() tools.DashboardSetupFieldsOut
	// SetupState returns the config state and values of one repo
	// (production: tools.DashboardSetupState). GET /api/setup-state calls it.
	SetupState func(root string) (tools.DashboardSetupStateOut, error)
	// SetupSave saves changed fields of the Setup form (production:
	// tools.DashboardSetupSave). POST /api/setup-save calls it.
	SetupSave func(root string, in tools.DashboardSetupSaveIn) (tools.DashboardSetupSaveOut, error)
	// SetupCreate creates the first config files of one repo (production:
	// tools.DashboardSetupCreate). POST /api/setup-create calls it.
	SetupCreate func(root string) (tools.DashboardSetupCreateOut, error)
	// ItemGet returns one item with the version of its file (production:
	// tools.DashboardItemGet). GET /api/item calls it.
	ItemGet func(root, id string) (tools.DashboardItemOut, error)
	// ItemSave replaces the body, and optionally the priority, of one item
	// (production: tools.DashboardItemSave). POST /api/item-save calls it.
	ItemSave func(root, id, version string, body, priority *string) (tools.DashboardItemSaveOut, error)
	// ItemDelete deletes the items of a list of ids (production:
	// tools.DashboardItemDelete). POST /api/item-delete calls it.
	ItemDelete func(root string, ids []string) (tools.DashboardItemDeleteOut, error)
}

// WithToolRoutes returns o with every route function set to the tools
// function that production uses: Archive, ClearCache, LearningBody, the
// delete, status and dismiss functions, the two detail functions, the four
// Setup functions, and the three item functions.
// ClearCache calls clearCache (production: tools.ClearCache) with
// dashboard.LogPath(), the file that receives the output of the server when it
// runs in the background. "sdlc dashboard serve" and the browser e2e test both
// use it, so a new route is wired in one place.
func WithToolRoutes(o Options, clearCache func(root, serverLog string, now time.Time) (tools.ClearCacheOut, error)) Options {
	logPath := dashboard.LogPath()
	o.Archive = tools.ArchiveRun
	o.ClearCache = func(root string, now time.Time) (tools.ClearCacheOut, error) {
		return clearCache(root, logPath, now)
	}
	o.LearningBody = tools.DashboardLearningBody
	o.DeletePreplan = tools.DashboardDeletePreplan
	o.DeleteDeferred = tools.DashboardDeleteDeferred
	o.DeleteLearning = tools.DashboardDeleteLearning
	o.SetPreplanStatus = tools.DashboardSetPreplanStatus
	o.DeleteRuns = tools.DashboardDeleteRuns
	o.DismissWait = tools.DashboardDismissWait
	o.RunDetail = tools.DashboardRunDetail
	o.SessionDetail = tools.DashboardSessionDetail
	o.SetupFields = tools.DashboardSetupFields
	o.SetupState = tools.DashboardSetupState
	o.SetupSave = tools.DashboardSetupSave
	o.SetupCreate = tools.DashboardSetupCreate
	o.ItemGet = tools.DashboardItemGet
	o.ItemSave = tools.DashboardItemSave
	o.ItemDelete = tools.DashboardItemDelete
	return o
}

// NewToken returns a new stop token: 32 bytes from crypto/rand, hex encoded.
func NewToken() string {
	b := make([]byte, 32)
	// crypto/rand.Read never returns an error since Go 1.24.
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ParseServeArgs parses the flags of "sdlc dashboard serve" and returns the
// port. A bad --port value (not a number, or outside 1024-65535) returns an
// error whose text is PortError; any other bad flag returns UsageError.
func ParseServeArgs(args []string) (int, error) {
	fset := flag.NewFlagSet("serve", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	raw := fset.String("port", strconv.Itoa(DefaultPort), "")
	if err := fset.Parse(args); err != nil || fset.NArg() > 0 {
		return 0, errors.New(UsageError)
	}
	port, err := strconv.Atoi(*raw)
	if err != nil || !validPort(port) {
		return 0, errors.New(PortError)
	}
	return port, nil
}

func validPort(port int) bool {
	return port >= minPort && port <= maxPort
}

// Serve runs the dashboard server on 127.0.0.1:o.Port until ctx is
// cancelled, POST /api/stop is accepted, or the process gets SIGTERM or
// SIGINT. It writes the server record after the listener binds and removes
// it (only when it still names this process) at every stop.
//
// Exit codes: 0 stopped normally, or the port already answers sdlc health
// (another sdlc server runs there); 1 the HTTP server failed; 2 bad port;
// 3 the port is held by another program.
func Serve(ctx context.Context, o Options) int {
	if !validPort(o.Port) {
		fmt.Fprintln(stderr, PortError)
		return 2
	}
	token := o.Token
	if token == "" {
		token = NewToken()
	}

	ctx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stopSignals()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(o.Port))
	ln, err := o.Listen("tcp", addr)
	if err != nil {
		// The usual cause is a busy port. When an sdlc server answers there,
		// the job is done: that server serves the dashboard.
		if _, herr := o.Health(o.Port, healthProbeTimeout); herr == nil {
			return 0
		}
		fmt.Fprintf(stderr, "sdlc dashboard: port %d is in use by another program: %v\n", o.Port, err)
		return 3
	}

	pid := os.Getpid()
	startedAt := now().UTC()
	rec := dashboard.ServerRecord{
		PID:       pid,
		Port:      o.Port,
		Version:   o.Version,
		StartedAt: startedAt,
		URL:       "http://" + addr,
	}
	if err := dashboard.WriteServerRecord(rec); err != nil {
		// The server still works; callers fall back to probing the port.
		fmt.Fprintf(stderr, "sdlc dashboard: %v\n", err)
	}
	defer func() { _ = dashboard.RemoveServerRecord(pid) }()

	stop := func() {
		if o.Stop != nil {
			o.Stop()
		}
		cancel()
	}
	srv := &http.Server{
		Handler:           newHandler(ctx, o, token, pid, startedAt, stop),
		ReadHeaderTimeout: 10 * time.Second,
		// Request contexts derive from ctx, so open event streams end at stop.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	code := 0
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		fmt.Fprintf(stderr, "sdlc dashboard: %v\n", err)
		code = 1
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	return code
}

// handler serves every dashboard request. ServeHTTP checks the Host header
// first, then hands the request to mux.
type handler struct {
	ctx       context.Context
	o         Options
	token     string
	pid       int
	startedAt time.Time
	stop      func()
	index     string
	hosts     [2]string
	origins   [2]string
	mux       *http.ServeMux
	broadcast *broadcaster
}

func newHandler(ctx context.Context, o Options, token string, pid int, startedAt time.Time, stop func()) *handler {
	index, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		// static/index.html is embedded at build time; a miss is a build defect.
		panic(fmt.Sprintf("dashboard web: embedded index.html: %v", err))
	}
	port := strconv.Itoa(o.Port)
	h := &handler{
		ctx:       ctx,
		o:         o,
		token:     token,
		pid:       pid,
		startedAt: startedAt,
		stop:      stop,
		index:     string(index),
		hosts:     [2]string{"127.0.0.1:" + port, "localhost:" + port},
		origins:   [2]string{"http://127.0.0.1:" + port, "http://localhost:" + port},
		mux:       http.NewServeMux(),
	}
	h.broadcast = newBroadcaster(ctx, h.snapshot)
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(fmt.Sprintf("dashboard web: embedded static dir: %v", err))
	}
	files := http.StripPrefix("/static", http.FileServerFS(static))

	h.mux.HandleFunc("GET /{$}", h.serveIndex)
	h.mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		// No directory listings.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
	h.mux.HandleFunc("GET /api/snapshot", h.serveSnapshot)
	h.mux.HandleFunc("GET /api/events", h.serveEvents)
	h.mux.HandleFunc("GET /api/health", h.serveHealth)
	h.mux.HandleFunc("GET /api/learning", h.serveLearning)
	h.mux.HandleFunc("GET /api/run-detail", h.serveRunDetail)
	h.mux.HandleFunc("GET /api/session-detail", h.serveSessionDetail)
	h.mux.HandleFunc("GET /api/setup-fields", h.serveSetupFields)
	h.mux.HandleFunc("GET /api/setup-state", h.serveSetupState)
	h.mux.HandleFunc("GET /api/item", h.serveItem)
	h.mux.HandleFunc("POST /api/stop", h.serveStop)
	h.mux.HandleFunc("POST /api/run-archive", h.serveRunArchive)
	h.mux.HandleFunc("POST /api/cache-clear", h.serveCacheClear)
	h.mux.HandleFunc("POST /api/preplan-delete", h.servePreplanDelete)
	h.mux.HandleFunc("POST /api/deferred-delete", h.serveDeferredDelete)
	h.mux.HandleFunc("POST /api/learning-delete", h.serveLearningDelete)
	h.mux.HandleFunc("POST /api/preplan-status", h.servePreplanStatus)
	h.mux.HandleFunc("POST /api/history-delete", h.serveHistoryDelete)
	h.mux.HandleFunc("POST /api/wait-dismiss", h.serveWaitDismiss)
	h.mux.HandleFunc("POST /api/setup-save", h.serveSetupSave)
	h.mux.HandleFunc("POST /api/setup-create", h.serveSetupCreate)
	h.mux.HandleFunc("POST /api/item-save", h.serveItemSave)
	h.mux.HandleFunc("POST /api/item-delete", h.serveItemDelete)
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A page on another site can reach 127.0.0.1 through DNS rebinding; its
	// requests carry that site's host name, so only loopback names pass.
	if r.Host != h.hosts[0] && r.Host != h.hosts[1] {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *handler) serveIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, strings.Replace(h.index, tokenPlaceholder, h.token, 1))
}

func (h *handler) serveHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, dashboard.Health{PID: h.pid, Version: h.o.Version, StartedAt: h.startedAt})
}

func (h *handler) serveSnapshot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.snapshot())
}

// snapshot collects the current snapshot of every registered root. A
// failure to list roots gives a snapshot with no repos.
func (h *handler) snapshot() tools.DashboardSnapshot {
	t := now()
	return h.o.Collect(h.rootPaths(t), t)
}

// rootPaths returns the registered repo roots at time t. A failure to list
// them is logged and gives no roots.
func (h *handler) rootPaths(t time.Time) []string {
	roots, err := h.o.Roots(t)
	if err != nil {
		fmt.Fprintf(stderr, "sdlc dashboard: %v\n", err)
	}
	paths := make([]string, 0, len(roots))
	for _, r := range roots {
		paths = append(paths, r.Root)
	}
	return paths
}

// serveEvents streams snapshots as server-sent events: a retry line, then
// the current snapshot at connect, a new snapshot only when its hash
// changes, and a ping comment every pingInterval. The snapshots come from
// the shared collect loop of h.broadcast, which runs while a stream is open.
func (h *handler) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := fmt.Fprintf(w, "retry: %d\n\n", sseRetryMillis); err != nil {
		return
	}
	flusher.Flush()

	ch, latest := h.broadcast.subscribe()
	defer h.broadcast.unsubscribe(ch)
	lastHash := ""
	send := func(f *frame) error {
		if f == nil || f.hash == lastHash {
			return nil
		}
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", f.data); err != nil {
			return err
		}
		lastHash = f.hash
		flusher.Flush()
		return nil
	}
	if send(latest) != nil {
		return
	}

	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.ctx.Done():
			return
		case f := <-ch:
			if send(&f) != nil {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// guardMutation lets a state-changing request pass only when it comes from
// this server's own page: the Origin must be the server's loopback origin and
// X-Sdlc-Token must equal this start's token. With needsBody it also needs a
// JSON Content-Type (415) and a body of at most maxMutationBody bytes (413);
// it reads the body once and puts it back, so the route can decode it. It
// writes the JSON error and returns false when the request must stop.
func (h *handler) guardMutation(w http.ResponseWriter, r *http.Request, needsBody bool) bool {
	return h.guardMutationLimit(w, r, needsBody, maxMutationBody)
}

// guardMutationLimit is guardMutation with a body limit of maxBody bytes in
// place of maxMutationBody.
func (h *handler) guardMutationLimit(w http.ResponseWriter, r *http.Request, needsBody bool, maxBody int64) bool {
	origin := r.Header.Get("Origin")
	if origin != h.origins[0] && origin != h.origins[1] {
		writeAPIError(w, http.StatusForbidden, "FORBIDDEN_ORIGIN", "Forbidden origin", "Open the dashboard from its own URL.")
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(h.token)) != 1 {
		writeAPIError(w, http.StatusForbidden, "FORBIDDEN_TOKEN", "Forbidden token", "Reload the page to get a new token.")
		return false
	}
	if !needsBody {
		return true
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "BAD_CONTENT_TYPE", "Content type must be application/json", "Send the body as application/json.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "Request body is too large",
				fmt.Sprintf("Send a body of at most %d KiB.", maxBody>>10))
		} else {
			writeAPIError(w, http.StatusBadRequest, "BAD_BODY", "Request body could not be read", "Send the body again.")
		}
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return true
}

// serveStop accepts a stop request only when guardMutation passes it.
func (h *handler) serveStop(w http.ResponseWriter, r *http.Request) {
	if !h.guardMutation(w, r, false) {
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"stopping": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	h.stop()
}

// Codes of the errors that the archive, clear, learning, delete, status,
// dismiss and detail routes raise themselves. The archive codes of the tools
// package keep their own constants.
const (
	// codeBadRequest is the code of a body or query that lacks a field.
	codeBadRequest = "BAD_REQUEST"
	// codeRepoNotFound is the code of a repo that the dashboard does not show.
	codeRepoNotFound = "REPO_NOT_FOUND"
	// codeClearFailed is the code of a failed cache clear.
	codeClearFailed = "CLEAR_FAILED"
	// codeLearningReadFailed is the code of a failed read of a learning body.
	codeLearningReadFailed = "LEARNING_READ_FAILED"
	// codeDetailReadFailed is the code of a failed read of a run or session
	// detail.
	codeDetailReadFailed = "DETAIL_READ_FAILED"
	// codeDeleteFailed is the code of a failed write of a preplan, deferred,
	// learning, History, wait or status route that is not a bad request. These
	// routes share it through writeDeleteError. The archive route has its own
	// codes (writeArchiveError), and the clear route uses codeClearFailed.
	codeDeleteFailed = "DELETE_FAILED"
	// codeNotConfigured is the code of a route whose Options function is nil.
	codeNotConfigured = "NOT_CONFIGURED"
)

// Suggestions of the errors that the archive, clear, learning, delete, status,
// dismiss and detail routes raise themselves.
const (
	// suggestBadRequest is the suggestion for codeBadRequest.
	suggestBadRequest = "Send the fields shown in the route example."
	// suggestReloadPage is the suggestion for codeRepoNotFound.
	suggestReloadPage = "Reload the page."
	// suggestReadLog is the suggestion for an error that the server writes to
	// server.log.
	suggestReadLog = "Read server.log, fix the named path, then try again."
	// suggestRestart is the suggestion for codeNotConfigured.
	suggestRestart = "Restart the dashboard with the current sdlc plugin."
)

// archiveRequest is the JSON body of POST /api/run-archive.
type archiveRequest struct {
	Repo           string `json:"repo"`
	RunID          string `json:"runId"`
	ConfirmStalled bool   `json:"confirmStalled"`
}

// clearRequest is the JSON body of POST /api/cache-clear.
type clearRequest struct {
	Repo string `json:"repo"`
}

// preplanDeleteRequest is the JSON body of POST /api/preplan-delete.
type preplanDeleteRequest struct {
	Repo string `json:"repo"`
	Slug string `json:"slug"`
}

// deferredDeleteRequest is the JSON body of POST /api/deferred-delete.
type deferredDeleteRequest struct {
	Repo string `json:"repo"`
	ID   string `json:"id"`
}

// learningDeleteRequest is the JSON body of POST /api/learning-delete.
type learningDeleteRequest struct {
	Repo    string `json:"repo"`
	Date    string `json:"date"`
	Heading string `json:"heading"`
}

// preplanStatusRequest is the JSON body of POST /api/preplan-status.
type preplanStatusRequest struct {
	Repo   string `json:"repo"`
	Slug   string `json:"slug"`
	Status string `json:"status"`
}

// historyDeleteRequest is the JSON body of POST /api/history-delete. Rows
// names the History rows to delete.
type historyDeleteRequest struct {
	Repo string                  `json:"repo"`
	Rows []tools.DashboardRunKey `json:"rows"`
}

// waitDismissRequest is the JSON body of POST /api/wait-dismiss.
type waitDismissRequest struct {
	Repo      string `json:"repo"`
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
	ToolUseID string `json:"toolUseId"`
}

// serveRunArchive archives one run of a registered repo. The request must
// pass guardMutation; the repo must be a display root.
func (h *handler) serveRunArchive(w http.ResponseWriter, r *http.Request) {
	if !h.guardMutation(w, r, true) {
		return
	}
	if h.o.Archive == nil {
		writeNotConfigured(w, "Run archive")
		return
	}
	var req archiveRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.RunID == "" {
		writeBadRequest(w, "The runId field is required")
		return
	}
	t := now()
	root, ok := h.displayRoot(w, t, req.Repo)
	if !ok {
		return
	}
	out, err := h.o.Archive(tools.ArchiveRunIn{Root: root, RunID: req.RunID, ConfirmStalled: req.ConfirmStalled}, t)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// serveCacheClear clears the cache of one registered repo. The request must
// pass guardMutation; the repo must be a display root.
func (h *handler) serveCacheClear(w http.ResponseWriter, r *http.Request) {
	if !h.guardMutation(w, r, true) {
		return
	}
	if h.o.ClearCache == nil {
		writeNotConfigured(w, "Cache clear")
		return
	}
	var req clearRequest
	if !decodeBody(w, r, &req) {
		return
	}
	t := now()
	root, ok := h.displayRoot(w, t, req.Repo)
	if !ok {
		return
	}
	out, err := h.o.ClearCache(root, t)
	if err != nil {
		fmt.Fprintf(stderr, "sdlc dashboard: cache clear: %v\n", err)
		writeAPIError(w, http.StatusInternalServerError, codeClearFailed, err.Error(), suggestReadLog)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// serveWrite runs the steps that every delete, status and dismiss route
// shares (serveWriteWith). Its errors go through writeDeleteError. The
// function is the one check of the other fields of the body: its DomainError
// is a 400.
func serveWrite[Req any](h *handler, w http.ResponseWriter, r *http.Request, name string, configured bool,
	repo func(Req) string, call func(root string, req Req) (any, error)) {
	serveWriteWith(h, w, r, name, configured, repo, call, func(w http.ResponseWriter, err error) {
		writeDeleteError(w, strings.ToLower(name), err)
	})
}

// serveWriteWith is serveWriteLimit with the body limit maxMutationBody.
func serveWriteWith[Req any](h *handler, w http.ResponseWriter, r *http.Request, name string, configured bool,
	repo func(Req) string, call func(root string, req Req) (any, error), writeErr func(http.ResponseWriter, error)) {
	serveWriteLimit(h, w, r, maxMutationBody, name, configured, repo, call, writeErr)
}

// serveWriteLimit runs the steps of a route that changes repo files. The
// request must pass guardMutationLimit with maxBody. A false configured (the Options function
// is nil) writes the NOT_CONFIGURED error with name. The body must decode into
// Req, repo(req) must be at most maxDetailRepo bytes, and it must name a
// display root. Then call runs the Options function with that root and the
// request. Its error goes to writeErr; its result is the 200 body.
func serveWriteLimit[Req any](h *handler, w http.ResponseWriter, r *http.Request, maxBody int64, name string, configured bool,
	repo func(Req) string, call func(root string, req Req) (any, error), writeErr func(http.ResponseWriter, error)) {
	if !h.guardMutationLimit(w, r, true, maxBody) {
		return
	}
	if !configured {
		writeNotConfigured(w, name)
		return
	}
	var req Req
	if !decodeBody(w, r, &req) {
		return
	}
	if repoTooLong(w, repo(req)) {
		return
	}
	root, ok := h.displayRoot(w, now(), repo(req))
	if !ok {
		return
	}
	out, err := call(root, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// repoTooLong writes the 400 error and returns true when repo is longer than
// maxDetailRepo bytes, so a large value never reaches displayRoot.
func repoTooLong(w http.ResponseWriter, repo string) bool {
	if len(repo) <= maxDetailRepo {
		return false
	}
	writeBadRequest(w, fmt.Sprintf("The repo field is longer than %d bytes", maxDetailRepo))
	return true
}

// servePreplanDelete deletes one preplan topic file of a registered repo
// (serveWrite). A topic file that is already gone is a 200 with alreadyGone.
func (h *handler) servePreplanDelete(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "Preplan delete", h.o.DeletePreplan != nil,
		func(req preplanDeleteRequest) string { return req.Repo },
		func(root string, req preplanDeleteRequest) (any, error) { return h.o.DeletePreplan(root, req.Slug) })
}

// serveDeferredDelete deletes one deferred item of a registered repo
// (serveWrite). An item that is already gone is a 200 with alreadyGone.
func (h *handler) serveDeferredDelete(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "Deferred delete", h.o.DeleteDeferred != nil,
		func(req deferredDeleteRequest) string { return req.Repo },
		func(root string, req deferredDeleteRequest) (any, error) { return h.o.DeleteDeferred(root, req.ID) })
}

// serveLearningDelete deletes one learning entry of a registered repo
// (serveWrite). An entry that is already gone is a 200 with alreadyGone.
func (h *handler) serveLearningDelete(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "Learning delete", h.o.DeleteLearning != nil,
		func(req learningDeleteRequest) string { return req.Repo },
		func(root string, req learningDeleteRequest) (any, error) {
			return h.o.DeleteLearning(root, req.Date, req.Heading)
		})
}

// servePreplanStatus sets the Status line of one preplan topic file of a
// registered repo (serveWrite).
func (h *handler) servePreplanStatus(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "Preplan status", h.o.SetPreplanStatus != nil,
		func(req preplanStatusRequest) string { return req.Repo },
		func(root string, req preplanStatusRequest) (any, error) {
			return h.o.SetPreplanStatus(root, req.Slug, req.Status)
		})
}

// serveHistoryDelete deletes History rows of a registered repo (serveWrite).
// A missing and an empty rows field both reach the delete function, which
// refuses them.
func (h *handler) serveHistoryDelete(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "History delete", h.o.DeleteRuns != nil,
		func(req historyDeleteRequest) string { return req.Repo },
		func(root string, req historyDeleteRequest) (any, error) { return h.o.DeleteRuns(root, req.Rows) })
}

// serveWaitDismiss deletes one wait record of a registered repo (serveWrite).
// A wait that is already gone is a 200 with alreadyGone.
func (h *handler) serveWaitDismiss(w http.ResponseWriter, r *http.Request) {
	serveWrite(h, w, r, "Wait dismiss", h.o.DismissWait != nil,
		func(req waitDismissRequest) string { return req.Repo },
		func(root string, req waitDismissRequest) (any, error) {
			return h.o.DismissWait(root, req.Kind, req.SessionID, req.ToolUseID)
		})
}

// serveLearning returns the body of one learning entry of a registered repo.
// It only reads, so it needs no token, like the snapshot route.
func (h *handler) serveLearning(w http.ResponseWriter, r *http.Request) {
	if h.o.LearningBody == nil {
		writeNotConfigured(w, "Learning body")
		return
	}
	q := r.URL.Query()
	date, heading := q.Get("date"), q.Get("heading")
	if date == "" || heading == "" {
		writeBadRequest(w, "Date and heading are required")
		return
	}
	root, ok := h.displayRoot(w, now(), q.Get("repo"))
	if !ok {
		return
	}
	out, err := h.o.LearningBody(root, date, heading)
	if err != nil {
		fmt.Fprintf(stderr, "sdlc dashboard: learning body: %v\n", err)
		writeAPIError(w, http.StatusInternalServerError, codeLearningReadFailed, err.Error(), suggestReadLog)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// serveRunDetail returns the full steps and issues of one run of a registered
// repo (serveDetail).
func (h *handler) serveRunDetail(w http.ResponseWriter, r *http.Request) {
	serveDetail(h, w, r, "Run detail", h.o.RunDetail)
}

// serveSessionDetail returns the timeline and the command groups of one
// session of a registered repo (serveDetail).
func (h *handler) serveSessionDetail(w http.ResponseWriter, r *http.Request) {
	serveDetail(h, w, r, "Session detail", h.o.SessionDetail)
}

// serveDetail is the body of a detail route. It only reads, so it needs no
// token, like the learning route. name names the route in the not-configured
// error and, in lower case, in the server log. A nil call writes the
// not-configured error. The query fields pass detailQuery, then call gets the
// root, the id and the time of the request. An error of call writes the 500
// error with the message and suggestion of a typed error (apiErrorText).
func serveDetail[T any](h *handler, w http.ResponseWriter, r *http.Request, name string,
	call func(root, id string, at time.Time) (T, error)) {
	if call == nil {
		writeNotConfigured(w, name)
		return
	}
	at := now()
	root, id, ok := h.detailQuery(w, r, at)
	if !ok {
		return
	}
	out, err := call(root, id, at)
	if err != nil {
		fmt.Fprintf(stderr, "sdlc dashboard: %s: %v\n", strings.ToLower(name), err)
		message, suggestion := apiErrorText(err)
		writeAPIError(w, http.StatusInternalServerError, codeDetailReadFailed, message, suggestion)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// detailQuery checks the id and repo fields of a detail route. It writes the
// error and returns false on a bad field. It checks the id first, then the
// repo. An id longer than maxDetailID bytes and a repo longer than
// maxDetailRepo bytes are refused before the repo is resolved, so a large
// query value never reaches the collect. displayRoot resolves the repo at
// time t: it refuses an empty repo with the 400 error and a repo that is not a
// display root with the 404 error. The two length messages are built with
// fmt.Sprintf from the constants. The id and the repo are not trimmed, so the
// value that passes the check is the value that the route passes on.
func (h *handler) detailQuery(w http.ResponseWriter, r *http.Request, t time.Time) (root, id string, ok bool) {
	q := r.URL.Query()
	id, repo := q.Get("id"), q.Get("repo")
	switch {
	case id == "":
		writeBadRequest(w, "The id field is required")
	case len(id) > maxDetailID:
		writeBadRequest(w, fmt.Sprintf("The id field is longer than %d bytes", maxDetailID))
	case len(repo) > maxDetailRepo:
		writeBadRequest(w, fmt.Sprintf("The repo field is longer than %d bytes", maxDetailRepo))
	default:
		root, ok = h.displayRoot(w, t, repo)
		return root, id, ok
	}
	return "", "", false
}

// displayRoot resolves repo, the path that the page sent, to the display root
// it names. It is the one empty check and the one display root check of the
// repo field of every route that takes a repo: an empty repo writes the 400
// error, and a repo that is not a display root writes the 404 error.
// Both return false, so a mutating route never acts on a path from the page
// that the dashboard does not show.
func (h *handler) displayRoot(w http.ResponseWriter, t time.Time, repo string) (string, bool) {
	if repo == "" {
		writeBadRequest(w, "The repo field is required")
		return "", false
	}
	root, ok := tools.ResolveDisplayRoot(h.rootPaths(t), repo)
	if !ok {
		writeAPIError(w, http.StatusNotFound, codeRepoNotFound, fmt.Sprintf("Repo %q is not a repo that the dashboard shows", repo), suggestReloadPage)
		return "", false
	}
	return root, true
}

// decodeBody decodes the JSON body that guardMutation put back into dst. A
// body that is not valid JSON of the shape of dst writes the 400 error and
// returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	body, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(body, dst)
	}
	if err != nil {
		writeBadRequest(w, "Request body is not a JSON object with the fields of the route")
		return false
	}
	return true
}

// writeBadRequest writes the 400 error for a request that lacks a field or
// holds a wrong one.
func writeBadRequest(w http.ResponseWriter, message string) {
	writeAPIError(w, http.StatusBadRequest, codeBadRequest, message, suggestBadRequest)
}

// writeNotConfigured writes the 500 error for a route whose Options function
// is nil. Production always sets the function; a nil field is a wiring
// defect.
func writeNotConfigured(w http.ResponseWriter, what string) {
	writeAPIError(w, http.StatusInternalServerError, codeNotConfigured, what+" is not available on this server", suggestRestart)
}

// writeArchiveError maps an error of Options.Archive to a status and a code.
// An ArchiveError with a code of the tools package keeps that code; every
// other error, and an ArchiveError with another code, is a 500 with code
// tools.ArchiveFailed. Every 500 is also written to the server log.
func writeArchiveError(w http.ResponseWriter, err error) {
	code, status := tools.ArchiveFailed, http.StatusInternalServerError
	message, suggestion := err.Error(), suggestReadLog
	var ae *tools.ArchiveError
	if errors.As(err, &ae) {
		message = ae.Message
		if ae.Suggestion != "" {
			suggestion = ae.Suggestion
		}
		switch ae.Code {
		case tools.ArchiveBadRunID:
			code, status = ae.Code, http.StatusBadRequest
		case tools.ArchiveRunNotFound:
			code, status = ae.Code, http.StatusNotFound
		case tools.ArchiveRunActive, tools.ArchiveConfirmStalled:
			code, status = ae.Code, http.StatusConflict
		case tools.ArchiveFailed:
			// The defaults above hold: 500 with this code.
		}
	}
	if status == http.StatusInternalServerError {
		fmt.Fprintf(stderr, "sdlc dashboard: run archive: %v\n", err)
	}
	writeAPIError(w, status, code, message, suggestion)
}

// writeDeleteError maps an error of Options.DeletePreplan, DeleteDeferred,
// DeleteLearning, SetPreplanStatus, DeleteRuns or DismissWait to a status and
// a code. A DomainError is a 400 with code BAD_REQUEST. A DataError, an
// InfraError and any other error is a 500 with code DELETE_FAILED; it is also
// written to the server log, and a missing Suggestion becomes suggestReadLog.
// An item that is already gone is not an error: the delete function returns it
// as a result, and the route answers 200.
func writeDeleteError(w http.ResponseWriter, what string, err error) {
	var de *mcpserver.DomainError
	if errors.As(err, &de) {
		suggestion := de.Suggestion
		if suggestion == "" {
			suggestion = suggestBadRequest
		}
		writeAPIError(w, http.StatusBadRequest, codeBadRequest, de.Msg, suggestion)
		return
	}
	message, suggestion := apiErrorText(err)
	fmt.Fprintf(stderr, "sdlc dashboard: %s: %v\n", what, err)
	writeAPIError(w, http.StatusInternalServerError, codeDeleteFailed, message, suggestion)
}

// apiErrorText returns the message and the suggestion of the error body for
// err. A DomainError, DataError or InfraError in the chain of err gives its
// Msg and Suggestion. Any other error gives err.Error(). An empty suggestion
// becomes suggestReadLog.
func apiErrorText(err error) (message, suggestion string) {
	message = err.Error()
	var de *mcpserver.DomainError
	var da *mcpserver.DataError
	var ie *mcpserver.InfraError
	switch {
	case errors.As(err, &de):
		message, suggestion = de.Msg, de.Suggestion
	case errors.As(err, &da):
		message, suggestion = da.Msg, da.Suggestion
	case errors.As(err, &ie):
		message, suggestion = ie.Msg, ie.Suggestion
	}
	if suggestion == "" {
		suggestion = suggestReadLog
	}
	return message, suggestion
}

// writeAPIError writes {"error":{"code","message","suggestion"}} with status.
func writeAPIError(w http.ResponseWriter, status int, code, message, suggestion string) {
	type apiError struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		Suggestion string `json:"suggestion"`
	}
	writeJSON(w, status, map[string]apiError{"error": {Code: code, Message: message, Suggestion: suggestion}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}
