package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
)

// cardShipID is the run id of the ship run that most card tests read.
const cardShipID = "ship-feat-x-20261116T175538Z"

// cardBadRunIDSuggestion is the Suggestion of the bad runId error.
const cardBadRunIDSuggestion = "Pass the state file name of a ship, execute or plan run without .json, for example plan-feat-x-20261212T091500Z."

// cardNotFoundSuggestion is the Suggestion of the run-not-found DomainError.
const cardNotFoundSuggestion = "Use the stateFile of ship_prepare or the filePath of execute_state init, without .json, or the runId of plan_prepare."

// cardRepo creates a git repo in a temp folder, makes it the current folder,
// and returns its path with symlinks resolved.
func cardRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	t.Chdir(dir)
	return dir
}

// cardRunsDir returns the runs folder of root.
func cardRunsDir(root string) string {
	return filepath.Join(root, ".sdlc-v2", "runs")
}

// cardMkRuns creates the runs folder of root.
func cardMkRuns(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(cardRunsDir(root), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
}

// writeCardRun writes data as the run file <root>/.sdlc-v2/runs/<runID>.json.
func writeCardRun(t *testing.T, root, runID string, data map[string]any) {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	cardMkRuns(t, root)
	if err := os.WriteFile(filepath.Join(cardRunsDir(root), runID+".json"), b, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

// writeCardBadRun writes a run file named name that is not valid JSON.
func writeCardBadRun(t *testing.T, root, name string) {
	t.Helper()
	cardMkRuns(t, root)
	if err := os.WriteFile(filepath.Join(cardRunsDir(root), name), []byte("{"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

// cardShipState returns a running ship state: one completed step and one
// step in progress, with no thread id, no issue and no end time.
func cardShipState() map[string]any {
	return map[string]any{
		"branch":    "feat/x",
		"startedAt": "2026-11-16T17:55:38Z",
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "commit", "status": "in_progress"},
		},
	}
}

// connectDashboardCard returns a client session of a server that has only
// the dashboard_card tool. The client announces no extension.
func connectDashboardCard(t *testing.T) *mcp.ClientSession {
	t.Helper()
	return connectDashboardCardWith(t, nil)
}

// connectDashboardCardWith is connectDashboardCard with client options opts,
// for example the capabilities that the client announces in initialize.
func connectDashboardCardWith(t *testing.T, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	// A test of the registered tool never reads a real server record.
	dashboardCardStubServer(t, "", false)
	s := mcpserver.New("test", "0.0.0-test")
	RegisterDashboardCardTools(s)
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, opts)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// mcpAppsClient returns client options that announce the MCP Apps extension
// as the spec 2026-01-26 shows it.
func mcpAppsClient() *mcp.ClientOptions {
	caps := &mcp.ClientCapabilities{}
	caps.AddExtension(mcpserver.MCPAppsExtension, map[string]any{"mimeTypes": []any{mcpserver.MCPAppMIMEType}})
	return &mcp.ClientOptions{Capabilities: caps}
}

// callRegisteredDashboardCard calls the registered dashboard_card tool over an
// in-memory MCP session and returns the result and its text. The client
// announces no extension.
func callRegisteredDashboardCard(t *testing.T, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	return callDashboardCardOn(t, connectDashboardCard(t), args)
}

// callDashboardCardOn calls dashboard_card on the client session c and
// returns the result and its text.
func callDashboardCardOn(t *testing.T, c *mcp.ClientSession, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: "dashboard_card", Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatal("result has no content")
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] is %T, want *mcp.TextContent", res.Content[0])
	}
	return res, text.Text
}

// cardErrText is the rendered text of a failed dashboard_card call.
func cardErrText(code, msg, suggestion string) string {
	return "# dashboard_card — error (" + code + ")\n\n## What happened\n" + msg + "\n\n## Do this\n" + suggestion + "\n"
}

// cardBadRunIDMsg is the Msg of the bad runId error for runID and n.
func cardBadRunIDMsg(runID string, n int) string {
	return fmt.Sprintf("runId %q is not a ship, execute or plan run name: ship-, execute- or plan-, then 1 to %d characters of A-Z a-z 0-9 . _ - (got %d characters after the prefix)", runID, t3.MaxRunSlugLen, n)
}

// cardShipText is the text block of the cardShipState run for a client with
// no card, with dashboardLine as its last line. An empty dashboardLine (no
// server runs) leaves the ISSUES line last.
func cardShipText(dashboardLine string) string {
	block := "SHIP  [running]\n" +
		cardShipID + "\n" +
		"Branch:    feat/x\n" +
		"Started:   2026-11-16T17:55:38Z\n" +
		"Completed: not recorded\n" +
		"\n" +
		"STEPS                                   1 of 2 done\n" +
		"[#>]\n" +
		"  [x] execute            completed\n" +
		"  [>] commit             in_progress\n" +
		"\n" +
		"ISSUES   none"
	if dashboardLine != "" {
		block += "\n" + dashboardLine
	}
	return block
}

// cardRunningText is the text of the cardShipState run with the Next text next,
// for a client that shows the card: it has no text field.
func cardRunningText(next string) string {
	return cardRunningTextWith(next, "", "")
}

// cardNoCardRunningText is the text of the cardShipState run for a client with
// no card and no dashboard server: the text block and the no-server next.
func cardNoCardRunningText() string {
	return cardRunningTextWith(cardNoViewNext(cardShipID), cardShipText(""), "")
}

// cardRunningTextWith is the text of the cardShipState run with the Next text
// next. A non-empty block adds the text field, and a non-empty url the
// dashboardUrl field.
func cardRunningTextWith(next, block, url string) string {
	extra := ""
	if block != "" {
		extra += "- text:\n```\n" + block + "\n```\n"
	}
	if url != "" {
		extra += "- dashboardUrl: " + url + "\n"
	}
	return "# dashboard_card — ok\n\n" +
		"**Next:** " + next + "\n\n" +
		"## Summary\nship run " + cardShipID + " on branch feat/x is running.\n\n" +
		"## Fields\n" +
		"- runId: " + cardShipID + "\n" +
		"- kind: ship\n" +
		"- branch: feat/x\n" +
		"- status: running\n" +
		"- final: false\n" +
		"- startedAt: 2026-11-16T17:55:38Z\n" +
		"- completedAt: (none)\n" + extra + "\n" +
		"## steps[0]\n- name: execute\n- status: completed\n\n" +
		"## steps[1]\n- name: commit\n- status: in_progress\n\n" +
		"## issues\n(none)\n"
}

// cardViewNext is the Next text of a client that shows the card view.
func cardViewNext(runID, status string) string {
	return fmt.Sprintf("Card shows run %s (%s). Continue the current step.", runID, status)
}

// cardNoViewNextServer is the Next text of a client that shows no card view,
// when the dashboard server runs.
const cardNoViewNextServer = "This client shows no card. Print the text field in the chat unchanged, in a code block. Call dashboard_card again at the next card point of this run."

// cardNoViewNext is the Next text of a client that shows no card view, when no
// dashboard server runs.
func cardNoViewNext(runID string) string {
	return "This client shows no card. Print the text field in the chat unchanged, in a code block. No dashboard runs: call dashboard({action:\"ensure\", runId:\"" + runID + "\"}), then print its url with #" + runID + ". Call dashboard_card again at the next card point of this run."
}

// cardNoViewNextUnknown is the Next text of a client that shows no card view,
// when the dashboard server record cannot be read.
const cardNoViewNextUnknown = "This client shows no card. Print the text field in the chat unchanged, in a code block. The dashboard server record could not be read: the text has no link. Call dashboard_card again at the next card point of this run."

// dashboardCardStubServer sets the dashboardCardServerStatus seam for the
// test: dashboard.Status returns a server at url, answering when running is
// true. Every test of the card for a client with no card calls it, so no test
// reads a real server record.
func dashboardCardStubServer(t *testing.T, url string, running bool) {
	t.Helper()
	dashboardCardStubStatus(t, dashboard.Result{URL: url, Running: running}, nil)
}

// dashboardCardStubStatus sets the dashboardCardServerStatus seam for the
// test to return res and err.
func dashboardCardStubStatus(t *testing.T, res dashboard.Result, err error) {
	t.Helper()
	old := dashboardCardServerStatus
	dashboardCardServerStatus = func() (dashboard.Result, error) { return res, err }
	t.Cleanup(func() { dashboardCardServerStatus = old })
}

// ---------------------------------------------------------------------------
// Error table: one row for each row of the contract error table
// ---------------------------------------------------------------------------

// TestDashboardCard_ErrorTable calls the registered tool once for each row of
// the error table and asserts the whole rendered text and isError.
func TestDashboardCard_ErrorTable(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, root string)
		thread  string
		runID   string
		isError bool
		want    func(root string) string
	}{
		{
			name:    "bad runId: plan- prefix, one character too many",
			runID:   "plan-" + strings.Repeat("a", t3.MaxRunSlugLen+1),
			isError: true,
			want: func(string) string {
				return cardErrText("domain", cardBadRunIDMsg("plan-"+strings.Repeat("a", t3.MaxRunSlugLen+1), t3.MaxRunSlugLen+1), cardBadRunIDSuggestion)
			},
		},
		{
			name:    "bad runId: no known prefix counts the whole value",
			runID:   "commit-x-20261116T175538Z",
			isError: true,
			want: func(string) string {
				return cardErrText("domain", cardBadRunIDMsg("commit-x-20261116T175538Z", 25), cardBadRunIDSuggestion)
			},
		},
		{
			name:    "bad runId: character of the wrong class",
			runID:   "ship-a b",
			isError: true,
			want: func(string) string {
				return cardErrText("domain", cardBadRunIDMsg("ship-a b", 3), cardBadRunIDSuggestion)
			},
		},
		{
			name: "runs folder cannot be listed",
			setup: func(t *testing.T, root string) {
				if err := os.MkdirAll(filepath.Dir(cardRunsDir(root)), 0o755); err != nil {
					t.Fatalf("MkdirAll: %v", err)
				}
				if err := os.WriteFile(cardRunsDir(root), []byte("x"), 0o644); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			},
			runID:   cardShipID,
			isError: true,
			want: func(root string) string {
				_, listErr := state.List(root)
				return cardErrText("infra", "cannot list runs: "+listErr.Error(),
					"Check that "+cardRunsDir(root)+" is a readable folder, then call again.")
			},
		},
		{
			name:    "run not found, no file skipped",
			setup:   func(t *testing.T, root string) { writeCardRun(t, root, "ship-other-20261116T175538Z", cardShipState()) },
			runID:   cardShipID,
			isError: true,
			want: func(string) string {
				return cardErrText("domain", "run "+cardShipID+" not found", cardNotFoundSuggestion)
			},
		},
		{
			name:    "run not found, files skipped",
			setup:   func(t *testing.T, root string) { writeCardBadRun(t, root, "ship-bad-20261116T175538Z.json") },
			runID:   cardShipID,
			isError: true,
			want: func(root string) string {
				return cardErrText("data", "run "+cardShipID+" not found — 1 run files could not be read",
					"Open the run files in "+cardRunsDir(root)+" and check their JSON. The dashboard skips the same files.")
			},
		},
		{
			name: "run of another T3 thread",
			setup: func(t *testing.T, root string) {
				st := cardShipState()
				st[t3.StateKey] = "thread-a"
				writeCardRun(t, root, cardShipID, st)
			},
			thread:  "thread-b",
			runID:   cardShipID,
			isError: true,
			want: func(string) string {
				return cardErrText("domain", "run "+cardShipID+" belongs to another T3 thread", "Pass the runId of a run of this thread: the stateFile of ship_prepare or the filePath of execute_state init, without .json, or the runId of plan_prepare. Continue the current step.")
			},
		},
		{
			name: "run thread id of the wrong type in a T3 thread",
			setup: func(t *testing.T, root string) {
				st := cardShipState()
				st[t3.StateKey] = 42
				writeCardRun(t, root, cardShipID, st)
			},
			thread:  "thread-b",
			runID:   cardShipID,
			isError: true,
			want: func(root string) string {
				return cardErrText("data", "run "+cardShipID+" has t3ThreadId of type float64, expected string",
					"Fix t3ThreadId in "+filepath.Join(cardRunsDir(root), cardShipID+".json")+": a thread id string, or remove the key. Continue the current step.")
			},
		},
		{
			name:  "plain client, no T3 thread: ok with the no-view next text",
			setup: func(t *testing.T, root string) { writeCardRun(t, root, cardShipID, cardShipState()) },
			runID: cardShipID,
			want:  func(string) string { return cardNoCardRunningText() },
		},
		{
			name:   "plain client in T3: card next text (T3 fallback)",
			setup:  func(t *testing.T, root string) { writeCardRun(t, root, cardShipID, cardShipState()) },
			thread: "thread-b",
			runID:  cardShipID,
			want:   func(string) string { return cardRunningText(cardViewNext(cardShipID, "running")) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := cardRepo(t)
			t.Setenv(t3.EnvThreadID, tt.thread)
			if tt.setup != nil {
				tt.setup(t, root)
			}
			res, text := callRegisteredDashboardCard(t, map[string]any{"runId": tt.runID})
			if res.IsError != tt.isError {
				t.Errorf("isError = %v, want %v", res.IsError, tt.isError)
			}
			if want := tt.want(root); text != want {
				t.Errorf("text =\n%s\nwant\n%s", text, want)
			}
			if tt.isError && res.StructuredContent != nil {
				t.Errorf("structuredContent = %v, want none on an error", res.StructuredContent)
			}
		})
	}
}

// TestDashboardCard_ErrorClassAndCause pins the Go class, Msg, Suggestion and
// cause of each error of the handler.
func TestDashboardCard_ErrorClassAndCause(t *testing.T) {
	t.Run("bad runId is a DomainError with no cause", func(t *testing.T) {
		dashboardCardStubServer(t, "", false)
		_, err := dashboardCard(t.TempDir(), "", false, DashboardCardIn{RunID: "commit-x"})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *DomainError", err, err)
		}
		if de.Msg != cardBadRunIDMsg("commit-x", 8) || de.Suggestion != cardBadRunIDSuggestion || de.Cause != nil {
			t.Errorf("got %+v", de)
		}
	})
	t.Run("runs folder is a file is an InfraError that keeps the cause", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(cardRunsDir(root)), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(cardRunsDir(root), []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		dashboardCardStubServer(t, "", false)
		_, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("err = %T %v, want *InfraError", err, err)
		}
		if !errors.Is(ie.Cause, syscall.ENOTDIR) {
			t.Errorf("cause = %v, want ENOTDIR", ie.Cause)
		}
		if !strings.HasPrefix(ie.Msg, "cannot list runs: ") || !strings.HasSuffix(ie.Msg, ie.Cause.Error()) {
			t.Errorf("Msg = %q, want the cause after the prefix", ie.Msg)
		}
		if want := "Check that " + cardRunsDir(root) + " is a readable folder, then call again."; ie.Suggestion != want {
			t.Errorf("Suggestion = %q, want %q", ie.Suggestion, want)
		}
	})
	t.Run("missing run is a DomainError with no cause", func(t *testing.T) {
		dashboardCardStubServer(t, "", false)
		_, err := dashboardCard(t.TempDir(), "", false, DashboardCardIn{RunID: cardShipID})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *DomainError", err, err)
		}
		if de.Msg != "run "+cardShipID+" not found" || de.Suggestion != cardNotFoundSuggestion || de.Cause != nil {
			t.Errorf("got %+v", de)
		}
	})
	t.Run("missing run with skipped files is a DataError with no cause", func(t *testing.T) {
		root := t.TempDir()
		writeCardBadRun(t, root, "ship-bad-20261116T175538Z.json")
		dashboardCardStubServer(t, "", false)
		_, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *DataError", err, err)
		}
		wantSug := "Open the run files in " + cardRunsDir(root) + " and check their JSON. The dashboard skips the same files."
		if de.Msg != "run "+cardShipID+" not found — 1 run files could not be read" || de.Suggestion != wantSug || de.Cause != nil {
			t.Errorf("got %+v", de)
		}
	})
	t.Run("run of another thread is a DomainError with no cause", func(t *testing.T) {
		root := t.TempDir()
		st := cardShipState()
		st[t3.StateKey] = "thread-a"
		writeCardRun(t, root, cardShipID, st)
		_, err := dashboardCard(root, "thread-b", true, DashboardCardIn{RunID: cardShipID})
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("err = %T %v, want *DomainError", err, err)
		}
		if de.Msg != "run "+cardShipID+" belongs to another T3 thread" || de.Suggestion != "Pass the runId of a run of this thread: the stateFile of ship_prepare or the filePath of execute_state init, without .json, or the runId of plan_prepare. Continue the current step." || de.Cause != nil {
			t.Errorf("got %+v", de)
		}
	})
}

// TestDashboardCard_SkippedCount pins the count of the DataError for 1, 2 and
// 3 unreadable run files.
func TestDashboardCard_SkippedCount(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("%d skipped", n), func(t *testing.T) {
			root := cardRepo(t)
			for i := range n {
				writeCardBadRun(t, root, fmt.Sprintf("ship-bad%d-20261116T175538Z.json", i))
			}
			_, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID})
			want := cardErrText("data", fmt.Sprintf("run %s not found — %d run files could not be read", cardShipID, n),
				"Open the run files in "+cardRunsDir(root)+" and check their JSON. The dashboard skips the same files.")
			if text != want {
				t.Errorf("text =\n%s\nwant\n%s", text, want)
			}
		})
	}
}

// TestDashboardCard_ThreadRules pins the thread check: it runs only when both
// the process and the run have a thread id.
func TestDashboardCard_ThreadRules(t *testing.T) {
	tests := []struct {
		name      string
		process   string
		run       any // stored t3ThreadId; nil leaves the key out
		wantError bool
	}{
		{name: "same thread is ok", process: "thread-a", run: "thread-a"},
		{name: "run with no thread id is ok in T3", process: "thread-a"},
		{name: "run thread id that is not a string is refused in T3", process: "thread-a", run: 42, wantError: true},
		{name: "run thread id that is not a string is ok outside T3", run: 42},
		{name: "run of a thread outside T3 is ok", run: "thread-a"},
		{name: "other thread is refused", process: "thread-b", run: "thread-a", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			st := cardShipState()
			if tt.run != nil {
				st[t3.StateKey] = tt.run
			}
			writeCardRun(t, root, cardShipID, st)
			dashboardCardStubServer(t, "", false)
			out, err := dashboardCard(root, tt.process, tt.process != "", DashboardCardIn{RunID: cardShipID})
			if (err != nil) != tt.wantError {
				t.Fatalf("err = %v, wantError %v", err, tt.wantError)
			}
			if err != nil {
				return
			}
			wantThread, _ := tt.run.(string)
			if out.T3ThreadID != wantThread {
				t.Errorf("T3ThreadID = %q, want %q", out.T3ThreadID, wantThread)
			}
		})
	}
}

// TestDashboardCard_WrongTypeThreadID pins the DataError for a stored
// t3ThreadId that is not a string, in a T3 Code thread.
func TestDashboardCard_WrongTypeThreadID(t *testing.T) {
	root := t.TempDir()
	st := cardShipState()
	st[t3.StateKey] = 42
	writeCardRun(t, root, cardShipID, st)
	_, err := dashboardCard(root, "thread-a", true, DashboardCardIn{RunID: cardShipID})
	var de *mcpserver.DataError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v, want *mcpserver.DataError", err)
	}
	if want := "run " + cardShipID + " has t3ThreadId of type float64, expected string"; de.Msg != want {
		t.Errorf("Msg = %q, want %q", de.Msg, want)
	}
	if !strings.HasPrefix(de.Suggestion, "Fix t3ThreadId in ") || !strings.HasSuffix(de.Suggestion, ": a thread id string, or remove the key. Continue the current step.") {
		t.Errorf("Suggestion = %q", de.Suggestion)
	}
}

// TestDashboardCard_ClientSupport pins the Next text for each kind of client
// over a real MCP session: the client capabilities of initialize reach the
// handler. A client that announces the MCP Apps extension gets the card text,
// in or out of T3 Code. A client that announces nothing gets the no-view
// text, still with the run data and no error, unless the process runs in a
// T3 Code thread (the T3 fallback).
func TestDashboardCard_ClientSupport(t *testing.T) {
	emptySettings := &mcp.ClientCapabilities{}
	emptySettings.AddExtension(mcpserver.MCPAppsExtension, nil)
	otherExt := &mcp.ClientCapabilities{}
	otherExt.AddExtension("io.example/other", nil)

	tests := []struct {
		name   string
		opts   *mcp.ClientOptions
		thread string
		want   string
		noCard bool // the result has the text block of a client with no card
	}{
		{name: "MCP Apps client outside T3", opts: mcpAppsClient(), want: cardViewNext(cardShipID, "running")},
		{name: "MCP Apps client in T3", opts: mcpAppsClient(), thread: "thread-a", want: cardViewNext(cardShipID, "running")},
		{name: "extension with empty settings", opts: &mcp.ClientOptions{Capabilities: emptySettings}, want: cardViewNext(cardShipID, "running")},
		{name: "plain client outside T3", want: cardNoViewNext(cardShipID), noCard: true},
		{name: "other extension only", opts: &mcp.ClientOptions{Capabilities: otherExt}, want: cardNoViewNext(cardShipID), noCard: true},
		{name: "plain client in T3 (T3 fallback)", thread: "thread-a", want: cardViewNext(cardShipID, "running")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := cardRepo(t)
			t.Setenv(t3.EnvThreadID, tt.thread)
			writeCardRun(t, root, cardShipID, cardShipState())

			res, text := callDashboardCardOn(t, connectDashboardCardWith(t, tt.opts), map[string]any{"runId": cardShipID})
			if res.IsError {
				t.Fatalf("isError = true, want a result:\n%s", text)
			}
			want := cardRunningText(tt.want)
			if tt.noCard {
				want = cardNoCardRunningText()
			}
			if text != want {
				t.Errorf("text =\n%s\nwant\n%s", text, want)
			}
			got := cardStructured(t, res)
			if _, has := got["text"]; has != tt.noCard {
				t.Errorf("structuredContent has text = %v, want %v", has, tt.noCard)
			}
			if got["next"] != tt.want {
				t.Errorf("structuredContent next = %v, want %q", got["next"], tt.want)
			}
			if got["runId"] != cardShipID || got["status"] != "running" || len(got["steps"].([]any)) != 2 {
				t.Errorf("structuredContent = %#v, want the run data", got)
			}
		})
	}
}

// TestDashboardCard_SlugBoundary builds each runId from t3.MaxRunSlugLen: a
// 0-character and a 201-character slug are refused, a 1-character slug passes
// the check, and a 200-character slug reads a real run.
func TestDashboardCard_SlugBoundary(t *testing.T) {
	const ts = "-20261116T175538Z"
	slug200 := strings.Repeat("a", t3.MaxRunSlugLen-len(ts)) + ts
	slug201 := "a" + slug200

	t.Run("0 characters are refused", func(t *testing.T) {
		cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		_, text := callRegisteredDashboardCard(t, map[string]any{"runId": "ship-"})
		if want := cardErrText("domain", cardBadRunIDMsg("ship-", 0), cardBadRunIDSuggestion); text != want {
			t.Errorf("text =\n%s\nwant\n%s", text, want)
		}
	})
	t.Run("1 character passes the check", func(t *testing.T) {
		cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		_, text := callRegisteredDashboardCard(t, map[string]any{"runId": "ship-a"})
		if want := cardErrText("domain", "run ship-a not found", cardNotFoundSuggestion); text != want {
			t.Errorf("text =\n%s\nwant\n%s", text, want)
		}
	})
	t.Run("200 characters read the run", func(t *testing.T) {
		root := cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		runID := "execute-" + slug200
		writeCardRun(t, root, runID, map[string]any{"branch": "b", "startedAt": "2026-11-16T17:55:38Z"})
		res, _ := callRegisteredDashboardCard(t, map[string]any{"runId": runID})
		if res.IsError {
			t.Fatalf("isError = true, want a card for a %d-character slug", len(slug200))
		}
		got, _ := res.StructuredContent.(map[string]any)
		if got["runId"] != runID {
			t.Errorf("runId = %v, want %s", got["runId"], runID)
		}
	})
	t.Run("201 characters are refused", func(t *testing.T) {
		cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		runID := "ship-" + slug201
		_, text := callRegisteredDashboardCard(t, map[string]any{"runId": runID})
		if want := cardErrText("domain", cardBadRunIDMsg(runID, t3.MaxRunSlugLen+1), cardBadRunIDSuggestion); text != want {
			t.Errorf("text =\n%s\nwant\n%s", text, want)
		}
	})
}

// ---------------------------------------------------------------------------
// Data table: empty and absent values, and the filled form of each field
// ---------------------------------------------------------------------------

// cardStructured returns the structuredContent of res as JSON-decoded values.
func cardStructured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal structuredContent: %v", err)
	}
	return got
}

// TestDashboardCard_EmptyValues covers each row of the empty and absent value
// table: steps [] and (none), issues {} and (none), completedAt null and
// (none), and no t3ThreadId key and no line.
func TestDashboardCard_EmptyValues(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardShipID, map[string]any{"branch": "feat/x", "startedAt": "2026-11-16T17:55:38Z"})

	res, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID})
	emptyBlock := "SHIP  [running]\n" +
		cardShipID + "\n" +
		"Branch:    feat/x\n" +
		"Started:   2026-11-16T17:55:38Z\n" +
		"Completed: not recorded\n" +
		"\n" +
		"STEPS\n" +
		"No steps yet.\n" +
		"\n" +
		"ISSUES   none"
	wantText := "# dashboard_card — ok\n\n" +
		"**Next:** " + cardNoViewNext(cardShipID) + "\n\n" +
		"## Summary\nship run " + cardShipID + " on branch feat/x is running.\n\n" +
		"## Fields\n" +
		"- runId: " + cardShipID + "\n" +
		"- kind: ship\n" +
		"- branch: feat/x\n" +
		"- status: running\n" +
		"- final: false\n" +
		"- startedAt: 2026-11-16T17:55:38Z\n" +
		"- completedAt: (none)\n" +
		"- text:\n```\n" + emptyBlock + "\n```\n\n" +
		"## steps\n(none)\n\n" +
		"## issues\n(none)\n"
	if text != wantText {
		t.Errorf("text =\n%s\nwant\n%s", text, wantText)
	}
	if strings.Contains(text, "null") || strings.Contains(text, "t3ThreadId") {
		t.Errorf("text has null or a t3ThreadId line:\n%s", text)
	}

	want := map[string]any{
		"summary":     "ship run " + cardShipID + " on branch feat/x is running.",
		"runId":       cardShipID,
		"kind":        "ship",
		"branch":      "feat/x",
		"status":      "running",
		"final":       false,
		"startedAt":   "2026-11-16T17:55:38Z",
		"completedAt": nil,
		"steps":       []any{},
		"issues":      map[string]any{},
		"next":        cardNoViewNext(cardShipID),
		"text":        emptyBlock,
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %#v, want %#v", got, want)
	}
}

// TestDashboardCard_FilledValues covers the filled form of each field: a
// completed ship run with a thread id, steps, issues of two severities, an
// end time, and final true.
func TestDashboardCard_FilledValues(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "thread-a")
	writeCardRun(t, root, cardShipID, map[string]any{
		"branch":              "feat/x",
		"startedAt":           "2026-11-16T17:55:38Z",
		"pipelineStatus":      "completed",
		"pipelineCompletedAt": "2026-11-16T18:10:00Z",
		t3.StateKey:           "thread-a",
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "review", "status": "failed", "error": "boom"},
		},
		"issues": []any{
			map[string]any{"severity": "warning", "text": "w1"},
			map[string]any{"severity": "warning", "text": "w2"},
		},
	})

	res, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID, "final": true})
	next := cardViewNext(cardShipID, "completed")
	wantText := "# dashboard_card — ok\n\n" +
		"**Next:** " + next + "\n\n" +
		"## Summary\nship run " + cardShipID + " on branch feat/x is completed.\n\n" +
		"## Fields\n" +
		"- runId: " + cardShipID + "\n" +
		"- kind: ship\n" +
		"- branch: feat/x\n" +
		"- status: completed\n" +
		"- final: true\n" +
		"- t3ThreadId: thread-a\n" +
		"- startedAt: 2026-11-16T17:55:38Z\n" +
		"- completedAt: 2026-11-16T18:10:00Z\n\n" +
		"## steps[0]\n- name: execute\n- status: completed\n\n" +
		"## steps[1]\n- name: review\n- status: failed\n\n" +
		"## issues\n- high: 1\n- medium: 2\n"
	if text != wantText {
		t.Errorf("text =\n%s\nwant\n%s", text, wantText)
	}

	want := map[string]any{
		"summary":     "ship run " + cardShipID + " on branch feat/x is completed.",
		"runId":       cardShipID,
		"kind":        "ship",
		"branch":      "feat/x",
		"status":      "completed",
		"final":       true,
		"t3ThreadId":  "thread-a",
		"startedAt":   "2026-11-16T17:55:38Z",
		"completedAt": "2026-11-16T18:10:00Z",
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "review", "status": "failed"},
		},
		"issues": map[string]any{"high": float64(1), "medium": float64(2)},
		"next":   next,
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %#v, want %#v", got, want)
	}
}

// TestDashboardCard_ExecuteRun pins the whole text and the structured content
// of the card of an execute run: one step for each wave, built by
// dashboardStatePipeline.
func TestDashboardCard_ExecuteRun(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	const runID = "execute-feat-y-20261116T175538Z"
	writeCardRun(t, root, runID, map[string]any{
		"branch":         "feat/y",
		"startedAt":      "2026-11-16T17:55:38Z",
		"runStatus":      "completed",
		"runCompletedAt": "2026-11-16T18:00:00Z",
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{map[string]any{"id": "1", "status": "completed"}}},
			map[string]any{"number": 2, "status": "partial"},
		},
	})
	res, text := callRegisteredDashboardCard(t, map[string]any{"runId": runID, "final": true})

	summary := "execute run " + runID + " on branch feat/y is completed."
	block := "EXECUTE  [completed]\n" +
		runID + "\n" +
		"Branch:    feat/y\n" +
		"Started:   2026-11-16T17:55:38Z\n" +
		"Completed: 2026-11-16T18:00:00Z\n" +
		"\n" +
		"STEPS                                   1 of 2 done\n" +
		"[#!]\n" +
		"  [x] wave 1             1/1 tasks  completed\n" +
		"  [!] wave 2             0/0 tasks  failed\n" +
		"\n" +
		"ISSUES   high 1"
	wantText := "# dashboard_card — ok\n\n" +
		"**Next:** " + cardNoViewNext(runID) + "\n\n" +
		"## Summary\n" + summary + "\n\n" +
		"## Fields\n" +
		"- runId: " + runID + "\n" +
		"- kind: execute\n" +
		"- branch: feat/y\n" +
		"- status: completed\n" +
		"- final: true\n" +
		"- startedAt: 2026-11-16T17:55:38Z\n" +
		"- completedAt: 2026-11-16T18:00:00Z\n" +
		"- text:\n```\n" + block + "\n```\n\n" +
		"## steps[0]\n- name: wave 1\n- status: completed\n- tasksDone: 1\n- tasksTotal: 1\n\n" +
		"## steps[1]\n- name: wave 2\n- status: failed\n- tasksDone: 0\n- tasksTotal: 0\n\n" +
		"## issues\n- high: 1\n"
	if text != wantText {
		t.Errorf("text =\n%s\nwant\n%s", text, wantText)
	}

	want := map[string]any{
		"summary":     summary,
		"runId":       runID,
		"kind":        "execute",
		"branch":      "feat/y",
		"status":      "completed",
		"final":       true,
		"startedAt":   "2026-11-16T17:55:38Z",
		"completedAt": "2026-11-16T18:00:00Z",
		"steps": []any{
			map[string]any{"name": "wave 1", "status": "completed", "tasksDone": float64(1), "tasksTotal": float64(1)},
			map[string]any{"name": "wave 2", "status": "failed", "tasksDone": float64(0), "tasksTotal": float64(0)},
		},
		"issues": map[string]any{"high": float64(1)},
		"next":   cardNoViewNext(runID),
		"text":   block,
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %#v, want %#v", got, want)
	}
}

// TestDashboardCard_Snapshot pins the snapshot rule: the output echoes the
// snapshot input, and final wins when both are true.
func TestDashboardCard_Snapshot(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardShipID, cardShipState())
	cases := []struct {
		final, snapshot         bool
		wantFinal, wantSnapshot bool
	}{
		{false, false, false, false},
		{false, true, false, true},
		{true, false, true, false},
		{true, true, true, false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("final=%v snapshot=%v", tc.final, tc.snapshot), func(t *testing.T) {
			dashboardCardStubServer(t, "", false)
			out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID, Final: tc.final, Snapshot: tc.snapshot})
			if err != nil {
				t.Fatalf("dashboardCard: %v", err)
			}
			if out.Final != tc.wantFinal || out.Snapshot != tc.wantSnapshot {
				t.Errorf("final, snapshot = %v, %v, want %v, %v", out.Final, out.Snapshot, tc.wantFinal, tc.wantSnapshot)
			}
			wantNote := tc.final && tc.snapshot
			if got := strings.HasSuffix(out.Next, " snapshot was ignored because final is true."); got != wantNote {
				t.Errorf("next has the snapshot note = %v, want %v: %q", got, wantNote, out.Next)
			}
		})
	}
}

// TestDashboardCard_SnapshotStructured checks that the registered tool puts
// snapshot true in structuredContent for a middle card.
func TestDashboardCard_SnapshotStructured(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardShipID, cardShipState())
	res, _ := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID, "snapshot": true})
	if got := cardStructured(t, res)["snapshot"]; got != true {
		t.Errorf("structuredContent snapshot = %v, want true", got)
	}
}

// TestDashboardCard_FinalWinsStructured calls the registered tool with final
// and snapshot both true and pins the whole structuredContent: no snapshot
// key, and a Next text that says that snapshot was ignored.
func TestDashboardCard_FinalWinsStructured(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardShipID, cardShipState())
	res, _ := callDashboardCardOn(t, connectDashboardCardWith(t, mcpAppsClient()), map[string]any{"runId": cardShipID, "final": true, "snapshot": true})
	next := cardViewNext(cardShipID, "running") + " snapshot was ignored because final is true."
	want := map[string]any{
		"summary":     "ship run " + cardShipID + " on branch feat/x is running.",
		"runId":       cardShipID,
		"kind":        "ship",
		"branch":      "feat/x",
		"status":      "running",
		"final":       true,
		"startedAt":   "2026-11-16T17:55:38Z",
		"completedAt": nil,
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "commit", "status": "in_progress"},
		},
		"issues": map[string]any{},
		"next":   next,
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %#v, want %#v", got, want)
	}
}

// TestDashboardCard_ServerRunsRegistered calls the registered tool for a
// client with no card while a dashboard server runs, and pins the whole
// rendered text and structuredContent: the dashboardUrl field, the Next text
// of a running server, and the Dashboard line that ends the text block.
func TestDashboardCard_ServerRunsRegistered(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardShipID, cardShipState())
	c := connectDashboardCard(t)
	// connectDashboardCard stubs no server; this stub replaces it.
	dashboardCardStubServer(t, "http://127.0.0.1:55551", true)
	res, text := callDashboardCardOn(t, c, map[string]any{"runId": cardShipID})
	url := "http://127.0.0.1:55551#" + cardShipID
	block := cardShipText("Dashboard: " + url)
	if want := cardRunningTextWith(cardNoViewNextServer, block, url); text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
	want := map[string]any{
		"summary":      "ship run " + cardShipID + " on branch feat/x is running.",
		"runId":        cardShipID,
		"kind":         "ship",
		"branch":       "feat/x",
		"status":       "running",
		"final":        false,
		"startedAt":    "2026-11-16T17:55:38Z",
		"completedAt":  nil,
		"steps":        []any{map[string]any{"name": "execute", "status": "completed"}, map[string]any{"name": "commit", "status": "in_progress"}},
		"issues":       map[string]any{},
		"next":         cardNoViewNextServer,
		"text":         block,
		"dashboardUrl": url,
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %#v, want %#v", got, want)
	}
}

// cardStepCounts returns "name status done/total" for each step of out. A
// step with no counters gives "name status -".
func cardStepCounts(out DashboardCardOut) []string {
	var got []string
	for _, s := range out.Steps {
		if s.TasksDone == nil || s.TasksTotal == nil {
			got = append(got, fmt.Sprintf("%s %s -", s.Name, s.Status))
			continue
		}
		got = append(got, fmt.Sprintf("%s %s %d/%d", s.Name, s.Status, *s.TasksDone, *s.TasksTotal))
	}
	return got
}

// cardExecState returns an execute state on branch that started at
// startedAt: wave 1 completed with 2 completed tasks, wave 2 partial with 5
// tasks (3 completed, 1 failed, 1 skipped-dependency), planned wave 3 with 4
// tasks that did not start, and planned task 9 in no wave (the queued step).
func cardExecState(branch, startedAt string) map[string]any {
	task := func(id, status string) map[string]any { return map[string]any{"id": id, "status": status} }
	return map[string]any{
		"branch":    branch,
		"startedAt": startedAt,
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{task("1", "completed"), task("2", "completed")}},
			map[string]any{"number": 2, "status": "partial", "tasks": []any{
				task("3", "completed"), task("4", "completed"), task("5", "completed"),
				task("6", "failed"), task("7", "skipped-dependency"),
			}},
		},
		"plannedWaves": []any{
			map[string]any{"number": 3, "taskIds": []any{"10", "11", "12", "13"}},
		},
		"plannedTasks": []any{
			map[string]any{"id": "9", "name": "queued task"},
		},
	}
}

// TestDashboardCard_WaveCounters covers the counter cases of an execute run:
// a failed or skipped-dependency task is not done, a planned wave that did not
// start has 0 of its planned count, and the queued step has no counters.
func TestDashboardCard_WaveCounters(t *testing.T) {
	root := t.TempDir()
	const runID = "execute-feat-y-20261116T175538Z"
	writeCardRun(t, root, runID, cardExecState("feat/y", "2026-11-16T17:55:38Z"))

	dashboardCardStubServer(t, "", false)
	out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: runID})
	if err != nil {
		t.Fatalf("dashboardCard: %v", err)
	}
	want := []string{
		"wave 1 completed 2/2",
		"wave 2 failed 3/5",
		"wave 3 pending 0/4",
		"queued pending -",
	}
	if got := cardStepCounts(out); !reflect.DeepEqual(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}
	for _, s := range out.Steps {
		if s.Waves != nil {
			t.Errorf("step %s has waves %v, want none on an execute run", s.Name, s.Waves)
		}
	}
}

// cardShipWaveRows returns "name status done/total" for each waves row of
// the ship execute step of out, or nil when the step has no waves.
func cardShipWaveRows(t *testing.T, out DashboardCardOut) []string {
	t.Helper()
	for _, s := range out.Steps {
		if s.Name != "execute" {
			continue
		}
		if s.TasksDone != nil || s.TasksTotal != nil {
			t.Errorf("ship execute step has counters %v/%v, want none", s.TasksDone, s.TasksTotal)
		}
		if s.Waves == nil {
			return nil
		}
		got := []string{}
		for _, w := range s.Waves {
			got = append(got, fmt.Sprintf("%s %s %d/%d", w.Name, w.Status, w.TasksDone, w.TasksTotal))
		}
		return got
	}
	t.Fatalf("no execute step in %+v", out.Steps)
	return nil
}

// TestDashboardCard_ShipWaves covers the join of a ship run to its execute
// run: the rule of the dashboard page decides which execute run, if any,
// gives the waves of the ship execute step.
func TestDashboardCard_ShipWaves(t *testing.T) {
	joinedRows := []string{"wave 1 completed 2/2", "wave 2 failed 3/5", "wave 3 pending 0/4"}
	completedShip := func() map[string]any {
		s := cardShipState()
		s["pipelineStatus"] = "completed"
		s["pipelineCompletedAt"] = "2026-11-16T18:30:00Z"
		return s
	}
	noBranch := func(s map[string]any) map[string]any {
		delete(s, "branch")
		return s
	}
	type execRun struct {
		id   string
		data map[string]any
	}
	cases := []struct {
		name  string
		ship  map[string]any
		execs []execRun
		want  []string
	}{
		{
			name:  "execute run in the ship window joins",
			ship:  cardShipState(),
			execs: []execRun{{"execute-feat-x-20261116T175600Z", cardExecState("feat/x", "2026-11-16T17:56:00Z")}},
			want:  joinedRows,
		},
		{
			name: "two execute runs in the window: the newer one joins",
			ship: cardShipState(),
			execs: []execRun{
				{"execute-feat-x-20261116T175600Z", map[string]any{"branch": "feat/x", "startedAt": "2026-11-16T17:56:00Z", "waves": []any{
					map[string]any{"number": 1, "status": "failed", "tasks": []any{map[string]any{"id": "1", "status": "failed"}}},
				}}},
				{"execute-feat-x-20261116T180000Z", cardExecState("feat/x", "2026-11-16T18:00:00Z")},
			},
			want: joinedRows,
		},
		{
			name:  "execute run on another branch does not join",
			ship:  cardShipState(),
			execs: []execRun{{"execute-feat-z-20261116T175600Z", cardExecState("feat/z", "2026-11-16T17:56:00Z")}},
			want:  nil,
		},
		{
			name:  "execute run before the ship start does not join",
			ship:  cardShipState(),
			execs: []execRun{{"execute-feat-x-20261116T170000Z", cardExecState("feat/x", "2026-11-16T17:00:00Z")}},
			want:  nil,
		},
		{
			name:  "execute run after the ship end does not join",
			ship:  completedShip(),
			execs: []execRun{{"execute-feat-x-20261116T190000Z", cardExecState("feat/x", "2026-11-16T19:00:00Z")}},
			want:  nil,
		},
		{
			name:  "no execute run",
			ship:  cardShipState(),
			execs: nil,
			want:  nil,
		},
		{
			name:  "execute run at exactly the ship start joins",
			ship:  cardShipState(),
			execs: []execRun{{"execute-feat-x-20261116T175538Z", cardExecState("feat/x", "2026-11-16T17:55:38Z")}},
			want:  joinedRows,
		},
		{
			name:  "execute run at exactly the ship end joins",
			ship:  completedShip(),
			execs: []execRun{{"execute-feat-x-20261116T183000Z", cardExecState("feat/x", "2026-11-16T18:30:00Z")}},
			want:  joinedRows,
		},
		{
			name:  "ship with no branch key joins by the branch slug of its file name",
			ship:  noBranch(cardShipState()),
			execs: []execRun{{"execute-feat-x-20261116T175600Z", cardExecState("feat/x", "2026-11-16T17:56:00Z")}},
			want:  joinedRows,
		},
		{
			name:  "execute run with no branch key joins by the branch slug of its file name",
			ship:  cardShipState(),
			execs: []execRun{{"execute-feat-x-20261116T175600Z", noBranch(cardExecState("feat/x", "2026-11-16T17:56:00Z"))}},
			want:  joinedRows,
		},
		{
			name: "joined execute run with no wave step gives an empty list",
			ship: cardShipState(),
			execs: []execRun{{"execute-feat-x-20261116T175600Z", map[string]any{
				"branch": "feat/x", "startedAt": "2026-11-16T17:56:00Z",
				"plannedTasks": []any{map[string]any{"id": "9", "name": "queued task"}},
			}}},
			want: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeCardRun(t, root, cardShipID, tc.ship)
			for _, e := range tc.execs {
				writeCardRun(t, root, e.id, e.data)
			}
			dashboardCardStubServer(t, "", false)
			out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
			if err != nil {
				t.Fatalf("dashboardCard: %v", err)
			}
			got := cardShipWaveRows(t, out)
			if !reflect.DeepEqual(got, tc.want) || (got == nil) != (tc.want == nil) {
				t.Errorf("execute waves = %#v, want %#v", got, tc.want)
			}
			// The join adds no issue of the execute run to the ship card.
			if len(out.Issues) != 0 {
				t.Errorf("issues = %v, want none: the ship run has no issue", out.Issues)
			}
		})
	}
}

// TestDashboardCard_ShipWavesStructured pins the structured content and the
// text of a ship card with a joined execute run, and that a ship run with no
// joined execute run gives the same structured content as before the join.
func TestDashboardCard_ShipWavesStructured(t *testing.T) {
	base := func(steps []any, text string) map[string]any {
		return map[string]any{
			"summary":     "ship run " + cardShipID + " on branch feat/x is running.",
			"runId":       cardShipID,
			"kind":        "ship",
			"branch":      "feat/x",
			"status":      "running",
			"final":       false,
			"startedAt":   "2026-11-16T17:55:38Z",
			"completedAt": nil,
			"steps":       steps,
			"issues":      map[string]any{},
			"next":        cardNoViewNext(cardShipID),
			"text":        text,
		}
	}

	t.Run("no joined execute run", func(t *testing.T) {
		root := cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		writeCardRun(t, root, cardShipID, cardShipState())
		writeCardRun(t, root, "execute-feat-z-20261116T175600Z", cardExecState("feat/z", "2026-11-16T17:56:00Z"))
		res, _ := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID})
		want := base([]any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "commit", "status": "in_progress"},
		}, cardShipText(""))
		if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
			t.Errorf("structuredContent = %#v, want %#v", got, want)
		}
	})

	t.Run("joined execute run", func(t *testing.T) {
		root := cardRepo(t)
		t.Setenv(t3.EnvThreadID, "")
		writeCardRun(t, root, cardShipID, cardShipState())
		writeCardRun(t, root, "execute-feat-x-20261116T175600Z", cardExecState("feat/x", "2026-11-16T17:56:00Z"))
		res, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID})
		joinedText := "SHIP  [running]\n" +
			cardShipID + "\n" +
			"Branch:    feat/x\n" +
			"Started:   2026-11-16T17:55:38Z\n" +
			"Completed: not recorded\n" +
			"\n" +
			"STEPS                                   1 of 2 done\n" +
			"[#>]\n" +
			"  [x] execute            completed\n" +
			"        wave 1  2/2 tasks  completed\n" +
			"        wave 2  3/5 tasks  failed\n" +
			"        wave 3  0/4 tasks  pending\n" +
			"  [>] commit             in_progress\n" +
			"\n" +
			"ISSUES   none"
		wave := func(name, status string, done, total int) map[string]any {
			return map[string]any{"name": name, "status": status, "tasksDone": float64(done), "tasksTotal": float64(total)}
		}
		want := base([]any{
			map[string]any{"name": "execute", "status": "completed", "waves": []any{
				wave("wave 1", "completed", 2, 2),
				wave("wave 2", "failed", 3, 5),
				wave("wave 3", "pending", 0, 4),
			}},
			map[string]any{"name": "commit", "status": "in_progress"},
		}, joinedText)
		if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
			t.Errorf("structuredContent = %#v, want %#v", got, want)
		}
		// The whole rendered text pins the nested waves rows of the
		// markdown, not only the text block that also names each wave.
		wantText := "# dashboard_card — ok\n\n" +
			"**Next:** " + cardNoViewNext(cardShipID) + "\n\n" +
			"## Summary\nship run " + cardShipID + " on branch feat/x is running.\n\n" +
			"## Fields\n" +
			"- runId: " + cardShipID + "\n" +
			"- kind: ship\n" +
			"- branch: feat/x\n" +
			"- status: running\n" +
			"- final: false\n" +
			"- startedAt: 2026-11-16T17:55:38Z\n" +
			"- completedAt: (none)\n" +
			"- text:\n```\n" + joinedText + "\n```\n\n" +
			"## steps[0]\n- name: execute\n- status: completed\n\n" +
			"### steps[0].waves[0]\n- name: wave 1\n- status: completed\n- tasksDone: 2\n- tasksTotal: 2\n\n" +
			"### steps[0].waves[1]\n- name: wave 2\n- status: failed\n- tasksDone: 3\n- tasksTotal: 5\n\n" +
			"### steps[0].waves[2]\n- name: wave 3\n- status: pending\n- tasksDone: 0\n- tasksTotal: 4\n\n" +
			"## steps[1]\n- name: commit\n- status: in_progress\n\n" +
			"## issues\n(none)\n"
		if text != wantText {
			t.Errorf("text =\n%s\nwant\n%s", text, wantText)
		}
	})
}

// TestDashboardCard_FindReturnsList checks that dashboardCardFind returns the
// run and every state of its one state.List call, and nil states on error.
func TestDashboardCard_FindReturnsList(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardShipID, cardShipState())
	writeCardRun(t, root, "execute-feat-x-20261116T175600Z", cardExecState("feat/x", "2026-11-16T17:56:00Z"))
	writeCardBadRun(t, root, "execute-feat-x-20261116T175700Z.json")

	st, all, err := dashboardCardFind(root, cardShipID)
	if err != nil {
		t.Fatalf("dashboardCardFind: %v", err)
	}
	if state.RunID(st) != cardShipID {
		t.Errorf("run = %s, want %s", state.RunID(st), cardShipID)
	}
	list, err := state.List(root)
	if err != nil {
		t.Fatalf("state.List: %v", err)
	}
	if len(all) != len(list.States) || len(all) != 2 {
		t.Errorf("states = %d, want %d (the readable run files)", len(all), len(list.States))
	}

	if _, all, err := dashboardCardFind(root, "ship-absent-20261116T175538Z"); err == nil || all != nil {
		t.Errorf("missing run: states = %v, err = %v, want nil states and an error", all, err)
	}
}

// TestDashboardCard_ShipWavesUnreadableFile checks the read failure rule: a
// found ship run joins its execute run, and an unreadable run file next to
// them is ignored.
func TestDashboardCard_ShipWavesUnreadableFile(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardShipID, cardShipState())
	writeCardRun(t, root, "execute-feat-x-20261116T175600Z", cardExecState("feat/x", "2026-11-16T17:56:00Z"))
	writeCardBadRun(t, root, "execute-feat-x-20261116T175700Z.json")

	dashboardCardStubServer(t, "", false)
	out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
	if err != nil {
		t.Fatalf("dashboardCard: %v", err)
	}
	want := []string{"wave 1 completed 2/2", "wave 2 failed 3/5", "wave 3 pending 0/4"}
	if got := cardShipWaveRows(t, out); !reflect.DeepEqual(got, want) {
		t.Errorf("execute waves = %v, want %v", got, want)
	}
}

// TestDashboardCard_ReadsMainWorktree runs the registered tool in a linked
// worktree that holds a different run with the same id: the card shows the
// run of the main worktree.
func TestDashboardCard_ReadsMainWorktree(t *testing.T) {
	mainRoot := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeFile(t, filepath.Join(mainRoot, "README.md"), "x\n")
	runGit(t, mainRoot, "add", "README.md")
	runGit(t, mainRoot, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "init")
	mainState := cardShipState()
	mainState["branch"] = "main-branch"
	writeCardRun(t, mainRoot, cardShipID, mainState)

	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, mainRoot, "worktree", "add", "-q", "-b", "feat/x", linked)
	other := cardShipState()
	other["branch"] = "linked-branch"
	writeCardRun(t, linked, cardShipID, other)
	t.Chdir(linked)

	res, _ := callRegisteredDashboardCard(t, map[string]any{"runId": cardShipID})
	if got := cardStructured(t, res)["branch"]; got != "main-branch" {
		t.Errorf("branch = %v, want main-branch (the run of the main worktree)", got)
	}
}

// cardTree returns the path, size and modification time of each entry under
// root.
func cardTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		tree[path] = fmt.Sprintf("%d %s", info.Size(), info.ModTime().Format(time.RFC3339Nano))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	return tree
}

// TestDashboardCard_WritesNoFile calls the registered tool for a ship run, for
// an execute run whose wave names a progress folder, and for a plan run with an
// evidence folder, and asserts that no file under the repo was added, removed
// or changed.
func TestDashboardCard_WritesNoFile(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "thread-a")
	writeCardRun(t, root, cardShipID, cardShipState())
	const execID = "execute-feat-x-20261116T175538Z"
	writeCardRun(t, root, execID, map[string]any{
		"branch":    "feat/x",
		"startedAt": "2026-11-16T17:55:38Z",
		"waves":     []any{map[string]any{"number": 1, "status": "in_progress", "runId": "20261116T175538"}},
	})
	progress := filepath.Join(cardRunsDir(root), "20261116T175538", "progress")
	if err := os.MkdirAll(progress, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	writeFile(t, filepath.Join(progress, "1.json"), "{}")
	writeCardRun(t, root, cardPlanID, cardPlanState())
	evidence := state.EvidenceDir(root, cardPlanID)
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	writeFile(t, filepath.Join(evidence, "explorer-a.json"), "{}")

	before := cardTree(t, root)
	for _, runID := range []string{cardShipID, execID, cardPlanID} {
		res, _ := callRegisteredDashboardCard(t, map[string]any{"runId": runID})
		if res.IsError {
			t.Fatalf("%s: isError = true, want a card", runID)
		}
	}
	if after := cardTree(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed:\nbefore %v\nafter  %v", before, after)
	}
}

// ---------------------------------------------------------------------------
// Parity with the snapshot
// ---------------------------------------------------------------------------

// cardOutcome is the outcome of the card for one run id: "ok" or the error
// code of the failed call.
func cardOutcome(root, runID string) string {
	if _, err := dashboardCard(root, "", false, DashboardCardIn{RunID: runID}); err != nil {
		code, _, _ := mcpserver.ErrorParts(err)
		return code
	}
	return "ok"
}

// snapshotOutcome is the outcome of the snapshot for one run id: "listed",
// "not listed", or "repo error".
func snapshotOutcome(root, runID string) string {
	repo := collectDashboardRepo(root, time.Now())
	if repo.Error != "" {
		return "repo error"
	}
	for _, p := range repo.Pipelines {
		if p.ID == runID {
			return "listed"
		}
	}
	return "not listed"
}

// TestDashboardCard_ParityWithSnapshot runs each row of the parity table. One
// runs folder holds one entry for each file row. Rows that need a readable
// folder run first; then the folder gets the unreadable entries, which make
// every missing run a DataError. The folder rows need their own roots.
func TestDashboardCard_ParityWithSnapshot(t *testing.T) {
	type row struct {
		name, runID, snapshot, card string
	}
	check := func(t *testing.T, root string, rows []row) {
		t.Helper()
		for _, r := range rows {
			t.Run(r.name, func(t *testing.T) {
				if got := snapshotOutcome(root, r.runID); got != r.snapshot {
					t.Errorf("snapshot = %s, want %s", got, r.snapshot)
				}
				dashboardCardStubServer(t, "", false)
				if got := cardOutcome(root, r.runID); got != r.card {
					t.Errorf("card = %s, want %s", got, r.card)
				}
			})
		}
	}

	t.Run("runs folder missing", func(t *testing.T) {
		check(t, t.TempDir(), []row{{"missing folder", cardShipID, "not listed", "domain"}})
	})
	t.Run("runs folder is a file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(cardRunsDir(root)), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(cardRunsDir(root), []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		check(t, root, []row{{"folder is a file", cardShipID, "repo error", "infra"}})
	})

	root := t.TempDir()
	dir := cardRunsDir(root)
	writeCardRun(t, root, "ship-valid-20261116T175538Z", cardShipState())
	if err := os.Mkdir(filepath.Join(dir, "ship-dir-20261116T175538Z.json"), 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ship-stray.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target.json")
	b, err := json.Marshal(cardShipState())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(target, b, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "ship-link-20261116T175538Z.json")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	shape := cardShipState()
	shape[t3.StateKey] = 42
	writeCardRun(t, root, "ship-shape-20261116T175538Z", shape)
	// File size: neither reader has a bound, so a 1 MiB run file reads.
	large := cardShipState()
	large["pad"] = strings.Repeat("x", 1<<20)
	writeCardRun(t, root, "ship-large-20261116T175538Z", large)

	t.Run("readable folder", func(t *testing.T) {
		check(t, root, []row{
			{"file absent", "ship-absent-20261116T175538Z", "not listed", "domain"},
			{"directory", "ship-dir-20261116T175538Z", "not listed", "domain"},
			{"stray name", "ship-stray", "not listed", "domain"},
			{"symlink to a valid run file", "ship-link-20261116T175538Z", "listed", "ok"},
			{"t3ThreadId not a string", "ship-shape-20261116T175538Z", "listed", "ok"},
			{"large file", "ship-large-20261116T175538Z", "listed", "ok"},
			{"valid run", "ship-valid-20261116T175538Z", "listed", "ok"},
		})
	})

	writeCardBadRun(t, root, "ship-badjson-20261116T175538Z.json")
	if err := os.Symlink(filepath.Join(root, "gone.json"), filepath.Join(dir, "ship-dangling-20261116T175538Z.json")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	t.Run("folder with unreadable files", func(t *testing.T) {
		check(t, root, []row{
			{"bad JSON", "ship-badjson-20261116T175538Z", "not listed", "data"},
			{"dangling symlink", "ship-dangling-20261116T175538Z", "not listed", "data"},
			{"file absent next to unreadable files", "ship-absent-20261116T175538Z", "not listed", "data"},
			{"symlink to a valid run file", "ship-link-20261116T175538Z", "listed", "ok"},
		})
	})
}

// ---------------------------------------------------------------------------
// View and registration
// ---------------------------------------------------------------------------

// TestDashboardCardCheckView pins the size limit and the network rule of the
// view, and that the embedded view passes both.
func TestDashboardCardCheckView(t *testing.T) {
	if err := dashboardCardCheckView(dashboardCardHTML); err != nil {
		t.Fatalf("embedded view: %v", err)
	}
	if len(dashboardCardHTML) > dashboardCardMaxHTML {
		t.Fatalf("embedded view is %d bytes, above %d", len(dashboardCardHTML), dashboardCardMaxHTML)
	}

	t.Run("size at the limit passes", func(t *testing.T) {
		if err := dashboardCardCheckView(strings.Repeat("a", dashboardCardMaxHTML)); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})
	t.Run("size one byte over the limit fails", func(t *testing.T) {
		err := dashboardCardCheckView(strings.Repeat("a", dashboardCardMaxHTML+1))
		want := fmt.Sprintf("dashboard_card view is %d bytes, above the limit of %d", dashboardCardMaxHTML+1, dashboardCardMaxHTML)
		if err == nil || err.Error() != want {
			t.Errorf("err = %v, want %q", err, want)
		}
	})
	for _, tt := range []struct{ text, match string }{
		{`<img src="x.png">`, `src=`},
		{`<script SRC = "a.js"></script>`, `SRC =`},
		{`<a href="https://example.com">`, `href="https:`},
		{`<a href='http://example.com'>`, `href='http:`},
		{`<link href=//cdn.example.com/a.css>`, `href=//`},
		{`fetch ('/api')`, `fetch (`},
		{`new XMLHttpRequest()`, `XMLHttpRequest`},
	} {
		t.Run("refuses "+tt.text, func(t *testing.T) {
			err := dashboardCardCheckView("<html>" + tt.text + "</html>")
			want := fmt.Sprintf("dashboard_card view loads an asset or calls the network: %q", tt.match)
			if err == nil || err.Error() != want {
				t.Errorf("err = %v, want %q", err, want)
			}
		})
	}
	t.Run("a local href passes", func(t *testing.T) {
		if err := dashboardCardCheckView(`<a href="#steps">steps</a>`); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})
}

// TestDashboardCard_Registration pins the description, annotations, view
// _meta and view resource of the registered tool.
func TestDashboardCard_Registration(t *testing.T) {
	c := connectDashboardCard(t)
	ctx := context.Background()
	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(resp.Tools) != 1 || resp.Tools[0].Name != "dashboard_card" {
		t.Fatalf("tools = %v, want only dashboard_card", resp.Tools)
	}
	tool := resp.Tools[0]
	wantDesc := "Show one ship, execute or plan run, one preplan topic, or one research file, as an MCP App card (view ui://sdlc/dashboard-card) in a client that supports MCP Apps. A process in a T3 Code thread (T3CODE_THREAD_ID set) also counts as such a client, whatever capabilities the client announces. Other clients get the card as a text block. Requires: exactly one of runId, topic, research; a blank value counts as not sent. Optional: final (end card), snapshot (middle card, no refresh). Call it at the start and at the end of a preplan dialogue, a plan run or a standalone execute run, and of a top-level ship run also after the execute, review and pr steps. Writes nothing. A bearer token, JWT, cookie, cloud id or email address in a branch, a plan file name, a summary, a text card or an error is masked." +
		"\n\nFor a run: reads the run state files in <main-worktree>/.sdlc-v2/runs, the evidence folder of a plan run and the dashboard server record, and probes that server over loopback HTTP. Returns summary, runId, kind, branch, status, startedAt, completedAt, steps and issues. A plan run also gives planFile (the file name only, without its folder), guardrails and findings, durationMs on each finished step, and rounds on the review step. A client with no card also gets the dashboard link of the run when the dashboard runs. Errors for a run: DomainError for a bad runId, a missing run, or a run of another T3 thread. DataError when the run is not found and some run files could not be read, or, in a T3 Code thread, when the run stores a t3ThreadId that is not a string. InfraError when the runs folder cannot be listed. A dashboard server record that cannot be read is not an error: the text card says that the link is unavailable." +
		"\n\nFor a topic: reads the one topic file in <main-worktree>/.sdlc-v2/preplan, at most " + dashboardDeleteReadMaxText + ", and never creates one. Reads no server record and gives no dashboard link. Returns summary, kind (preplan), topic, topicFile, status (in progress, ready for plan, paused, planned or unknown), planFile (the absolute path from the Plan line, masked, then cut at 4096 bytes with a cut marker: not the file name that a run card gives), workingNotes (at most 20 notes; each text masked, then cut at 500 bytes with a cut marker) and workingNotesLeft, startedAt, sections (the name and the status of each one), proposals (pass, kept and dropped counts) and openQuestions. A file that plan_support preplan_check refuses for a missing Status and Started line still gives a card, with status unknown. Errors for a topic: DomainError for a bad name, no file, or a file that is not regular. DataError for two matching files or a file over " + dashboardDeleteReadMaxText + ". InfraError when the folder or the file cannot be read, or the folder holds too many names. A code fence that is open at the end of the topic file is not an error: the last sentence of summary is the warning, and the sections after the fence have the status not read." +
		"\n\nFor a research file: reads the newest research file of the topic in <main-worktree>/.sdlc-v2/research, at most 8 MiB, and never creates one. A topic with more than one file gives the newest: a fresh run of the research skill adds a suffix on purpose. Reads no server record and gives no dashboard link. Returns summary, kind (research), topic, researchFile, status, startedAt, subQuestions (answered, gap and open counts), sources, validation and, for a paused file, resume. Errors for a research file: DomainError for a bad name, no file, or a file that is not regular. DataError for a file over 8 MiB. InfraError when the folder or the file cannot be read. A code fence that is open at the end of the file is not an error: the last sentence of summary is the warning."
	if tool.Description != wantDesc {
		t.Errorf("Description = %q, want %q", tool.Description, wantDesc)
	}
	// The runId description states the slug limit as a literal; it must
	// follow t3.MaxRunSlugLen.
	schema, _ := tool.InputSchema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	runIDProp, _ := props["runId"].(map[string]any)
	wantRunID := fmt.Sprintf("Plain text: the state file name of a ship, execute or plan run, without .json: ship-, execute- or plan-, then 1 to %d characters of A-Z a-z 0-9 . _ -. Send exactly one of runId, topic, research: a blank value counts as not sent. Example: ship-feat-x-20261116T175538Z", t3.MaxRunSlugLen)
	if got := runIDProp["description"]; got != wantRunID {
		t.Errorf("runId description = %v, want %q", got, wantRunID)
	}
	// The topic description states the length limit as a literal; it must
	// follow preplanTopicMaxChars.
	topicProp, _ := props["topic"].(map[string]any)
	wantTopic := fmt.Sprintf("Plain text: the name of a preplan topic, one line, 1 to %d characters, with at least one ASCII letter or digit. The topic file must exist. Send exactly one of runId, topic, research: a blank value counts as not sent. Example: login code", preplanTopicMaxChars)
	if got := topicProp["description"]; got != wantTopic {
		t.Errorf("topic description = %v, want %q", got, wantTopic)
	}
	// The research description states the length limit as a literal; it must
	// follow preplanTopicMaxChars.
	researchProp, _ := props["research"].(map[string]any)
	wantResearch := fmt.Sprintf("Plain text, the topic of a research file, one line, 1 to %d characters, with at least one ASCII letter or digit. Send exactly one of runId, topic, research. A blank value counts as not sent. Example: vector databases", preplanTopicMaxChars)
	if got := researchProp["description"]; got != wantResearch {
		t.Errorf("research description = %v, want %q", got, wantResearch)
	}
	// The tool takes one of three subjects, so the schema requires none.
	if got, ok := schema["required"]; ok {
		t.Errorf("required = %v, want no required property", got)
	}
	a := tool.Annotations
	if a == nil || a.Title != "Show a run or topic card" || !a.ReadOnlyHint || !a.IdempotentHint ||
		a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("annotations = %+v, want read-only, idempotent, not destructive, not open-world", a)
	}
	if got := tool.Meta["ui"]; !reflect.DeepEqual(got, map[string]any{"resourceUri": "ui://sdlc/dashboard-card"}) {
		t.Errorf("_meta.ui = %#v", got)
	}

	res, err := c.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ui://sdlc/dashboard-card"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if len(res.Contents) != 1 || res.Contents[0].Text != dashboardCardHTML || res.Contents[0].MIMEType != mcpserver.MCPAppMIMEType {
		t.Errorf("resource contents do not hold the embedded view")
	}
	// The view calls the tool again by name to refresh.
	if !strings.Contains(dashboardCardHTML, "var TOOL = '"+dashboardCardToolName+"';") {
		t.Errorf("view does not call the tool %s", dashboardCardToolName)
	}
}

// TestRegisterDashboardCardTools_BadViewPanics swaps in a view that fails
// dashboardCardCheckView: registration panics with the check error and
// leaves no tool and no resource.
func TestRegisterDashboardCardTools_BadViewPanics(t *testing.T) {
	orig := dashboardCardHTML
	t.Cleanup(func() { dashboardCardHTML = orig })
	dashboardCardHTML = strings.Repeat("a", dashboardCardMaxHTML+1)

	s := mcpserver.New("test", "0.0.0-test")
	var got any
	func() {
		defer func() { got = recover() }()
		RegisterDashboardCardTools(s)
	}()
	want := fmt.Sprintf("tools: register dashboard_card: dashboard_card view is %d bytes, above the limit of %d", dashboardCardMaxHTML+1, dashboardCardMaxHTML)
	if got != want {
		t.Fatalf("panic = %v, want %q", got, want)
	}

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 0 {
		t.Errorf("tools = %d, want 0", len(tools.Tools))
	}
	if _, err := c.ReadResource(ctx, &mcp.ReadResourceParams{URI: dashboardCardViewURI}); err == nil {
		t.Error("ReadResource of the view: err = nil, want no such resource")
	}
}

// ---------------------------------------------------------------------------
// Text block and dashboard link for a client with no card
// ---------------------------------------------------------------------------

// TestDashboardCard_TextGolden pins the text block of the example ship run of
// the plan: a running ship run with 4 steps, a high issue and a joined execute
// run with 2 waves, and a dashboard server that runs. The golden file holds the
// block with one trailing newline.
func TestDashboardCard_TextGolden(t *testing.T) {
	root := t.TempDir()
	const (
		runID = "ship-feat-x-20261116T175538Z"
		url   = "http://127.0.0.1:55551"
	)
	writeCardRun(t, root, runID, map[string]any{
		"branch":    "feat/x",
		"startedAt": "2026-11-16T17:55:38Z",
		"steps": []any{
			map[string]any{"name": "execute", "status": "completed"},
			map[string]any{"name": "commit", "status": "in_progress"},
			map[string]any{"name": "review", "status": "pending"},
			map[string]any{"name": "pr", "status": "pending"},
		},
		"issues": []any{map[string]any{"severity": "error", "text": "e1"}},
	})
	task := func(id, status string) map[string]any { return map[string]any{"id": id, "status": status} }
	writeCardRun(t, root, "execute-feat-x-20261116T175600Z", map[string]any{
		"branch":    "feat/x",
		"startedAt": "2026-11-16T17:56:00Z",
		"waves": []any{
			map[string]any{"number": 1, "status": "completed", "tasks": []any{task("1", "completed"), task("2", "completed")}},
			map[string]any{"number": 2, "status": "completed", "tasks": []any{task("3", "completed"), task("4", "completed"), task("5", "completed")}},
		},
	})
	dashboardCardStubServer(t, url, true)

	out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: runID})
	if err != nil {
		t.Fatalf("dashboardCard: %v", err)
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "dashboard_card_text_ship.golden"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got := out.Text + "\n"; got != string(golden) {
		t.Errorf("text =\n%s\nwant golden\n%s", got, golden)
	}
	if out.DashboardURL != url+"#"+runID {
		t.Errorf("DashboardURL = %q, want %q", out.DashboardURL, url+"#"+runID)
	}
	if out.Next != cardNoViewNextServer {
		t.Errorf("Next = %q, want the server-runs text", out.Next)
	}
}

// TestDashboardCard_TextMarkers pins the marker and the bar character of each
// step status, and the done count: completed and skipped steps are done.
func TestDashboardCard_TextMarkers(t *testing.T) {
	statuses := []string{"completed", "in_progress", "pending", "skipped", "failed", "weird"}
	steps := make([]DashboardCardStep, 0, len(statuses))
	for i, s := range statuses {
		steps = append(steps, DashboardCardStep{Name: fmt.Sprintf("s%d", i), Status: s})
	}
	text := dashboardCardText(DashboardCardOut{Kind: "ship", RunID: "r", Status: "running", Steps: steps, Issues: map[string]int{}}, dashboardCardServerNone)
	for _, want := range []string{
		"STEPS                                   2 of 6 done\n",
		"[#>.#!.]\n",
		"  [x] s0                 completed\n",
		"  [>] s1                 in_progress\n",
		"  [ ] s2                 pending\n",
		"  [-] s3                 skipped\n",
		"  [!] s4                 failed\n",
		"  [ ] s5                 weird\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
}

// TestDashboardCard_TextHeader pins the header state: [stopped] only for an
// end card whose run still says running, else the run status.
func TestDashboardCard_TextHeader(t *testing.T) {
	cases := []struct {
		name          string
		status        string
		final         bool
		kind, wantTop string
	}{
		{"running live", "running", false, "ship", "SHIP  [running]\n"},
		{"running end card", "running", true, "ship", "SHIP  [stopped]\n"},
		{"completed end card", "completed", true, "execute", "EXECUTE  [completed]\n"},
		{"failed", "failed", false, "execute", "EXECUTE  [failed]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := dashboardCardText(DashboardCardOut{Kind: tc.kind, RunID: "r", Status: tc.status, Final: tc.final}, dashboardCardServerNone)
			if !strings.HasPrefix(text, tc.wantTop) {
				t.Errorf("text = %q, want prefix %q", text, tc.wantTop)
			}
		})
	}
}

// TestDashboardCard_TextIssuesAndEmptyValues covers ISSUES none, issues sorted
// by key, an empty branch and start time, a completed time, a step name over
// 18 characters, and a run with 0 steps.
func TestDashboardCard_TextIssuesAndEmptyValues(t *testing.T) {
	done := "2026-11-16T18:10:00Z"
	t.Run("empty branch and start, no steps, no issue", func(t *testing.T) {
		got := dashboardCardText(DashboardCardOut{Kind: "ship", RunID: "r", Status: "running"}, dashboardCardServerNone)
		want := "SHIP  [running]\n" +
			"r\n" +
			"Branch:    not recorded\n" +
			"Started:   not recorded\n" +
			"Completed: not recorded\n" +
			"\n" +
			"STEPS\n" +
			"No steps yet.\n" +
			"\n" +
			"ISSUES   none"
		if got != want {
			t.Errorf("text =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("issues sorted, completed time, long step name", func(t *testing.T) {
		long := "a-step-name-over-18-chars"
		got := dashboardCardText(DashboardCardOut{
			Kind: "ship", RunID: "r", Status: "completed", Branch: "b", StartedAt: "s", CompletedAt: &done,
			Steps:        []DashboardCardStep{{Name: long, Status: "completed"}},
			Issues:       map[string]int{"medium": 2, "high": 1},
			DashboardURL: "http://127.0.0.1:1#r",
		}, dashboardCardServerRunning)
		want := "SHIP  [completed]\n" +
			"r\n" +
			"Branch:    b\n" +
			"Started:   s\n" +
			"Completed: " + done + "\n" +
			"\n" +
			"STEPS                                   1 of 1 done\n" +
			"[#]\n" +
			"  [x] " + long + " completed\n" +
			"\n" +
			"ISSUES   high 1, medium 2\n" +
			"Dashboard: http://127.0.0.1:1#r"
		if got != want {
			t.Errorf("text =\n%s\nwant\n%s", got, want)
		}
	})
}

// TestDashboardCard_ServerCases covers the dashboard link of a client with no
// card, and that a client with a card gets neither text nor dashboardUrl.
func TestDashboardCard_ServerCases(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardShipID, cardShipState())

	t.Run("server runs", func(t *testing.T) {
		dashboardCardStubServer(t, "http://127.0.0.1:55551", true)
		out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
		if err != nil {
			t.Fatalf("dashboardCard: %v", err)
		}
		link := "http://127.0.0.1:55551#" + cardShipID
		if out.DashboardURL != link || out.Next != cardNoViewNextServer {
			t.Errorf("DashboardURL, Next = %q, %q", out.DashboardURL, out.Next)
		}
		if !strings.HasSuffix(out.Text, "\nDashboard: "+link) {
			t.Errorf("text does not end with the link:\n%s", out.Text)
		}
	})
	t.Run("no server", func(t *testing.T) {
		dashboardCardStubServer(t, "http://127.0.0.1:55551", false)
		out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
		if err != nil {
			t.Fatalf("card call failed: %v", err)
		}
		if out.DashboardURL != "" || out.Next != cardNoViewNext(cardShipID) {
			t.Errorf("DashboardURL, Next = %q, %q", out.DashboardURL, out.Next)
		}
		// The caller starts the server and prints the link, so the block
		// has no Dashboard line.
		if out.Text != cardShipText("") {
			t.Errorf("text =\n%s\nwant\n%s", out.Text, cardShipText(""))
		}
	})
	t.Run("server record cannot be read", func(t *testing.T) {
		dashboardCardStubStatus(t, dashboard.Result{}, errors.New("dashboard: read server.json: permission denied"))
		out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID})
		if err != nil {
			t.Fatalf("card call failed: %v", err)
		}
		if out.DashboardURL != "" || out.Next != cardNoViewNextUnknown {
			t.Errorf("DashboardURL, Next = %q, %q", out.DashboardURL, out.Next)
		}
		if want := cardShipText("Dashboard: link unavailable"); out.Text != want {
			t.Errorf("text =\n%s\nwant\n%s", out.Text, want)
		}
	})
	t.Run("client with a card gets no text and no link", func(t *testing.T) {
		dashboardCardStubServer(t, "http://127.0.0.1:55551", true)
		out, err := dashboardCard(root, "", true, DashboardCardIn{RunID: cardShipID})
		if err != nil {
			t.Fatalf("dashboardCard: %v", err)
		}
		if out.Text != "" || out.DashboardURL != "" || out.Next != cardViewNext(cardShipID, "running") {
			t.Errorf("Text, DashboardURL, Next = %q, %q, %q", out.Text, out.DashboardURL, out.Next)
		}
	})
}

// TestDashboardCardServerURL has one row for each outcome of the
// dashboard.Status call, through the dashboardCardServerStatus seam: a missing
// record (Status returns no error), a server that does not answer, a server
// that answers, a running result with no URL, and a record that cannot be read
// (any error from Status, which the card cannot tell from a running server).
func TestDashboardCardServerURL(t *testing.T) {
	rows := []struct {
		name       string
		res        dashboard.Result
		err        error
		wantURL    string
		wantServer dashboardCardServer
	}{
		{name: "no record file", res: dashboard.Result{}, wantServer: dashboardCardServerNone},
		{name: "probe fails or times out", res: dashboard.Result{URL: "http://127.0.0.1:1", Port: 1}, wantServer: dashboardCardServerNone},
		{name: "server answers", res: dashboard.Result{URL: "http://127.0.0.1:55551", Port: 55551, Running: true}, wantURL: "http://127.0.0.1:55551", wantServer: dashboardCardServerRunning},
		{name: "running with no URL", res: dashboard.Result{Running: true}, wantServer: dashboardCardServerNone},
		{name: "record cannot be read", err: errors.New("dashboard: read server.json: bad json"), wantServer: dashboardCardServerUnknown},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			dashboardCardStubStatus(t, r.res, r.err)
			url, server := dashboardCardServerURL()
			if url != r.wantURL || server != r.wantServer {
				t.Errorf("got %q, %v, want %q, %v", url, server, r.wantURL, r.wantServer)
			}
		})
	}
}

// TestDashboardCardServerStatus_Default runs the default seam, the real
// dashboard.Status, against a server record in a temp cache folder
// (SDLC_CACHE_DIR). A running server is not reachable here: the rows cover the
// record cases, where Status makes no HTTP call.
func TestDashboardCardServerStatus_Default(t *testing.T) {
	rows := []struct {
		name       string
		record     func(t *testing.T, path string)
		wantServer dashboardCardServer
	}{
		{name: "no record file", record: func(*testing.T, string) {}, wantServer: dashboardCardServerNone},
		{name: "bad record JSON", record: func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, wantServer: dashboardCardServerUnknown},
		{name: "folder at the record path", record: func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, wantServer: dashboardCardServerUnknown},
		// os.ReadFile of a broken link gives os.ErrNotExist, which
		// ReadServerRecord maps to ErrNoServer: the same case as no record.
		{name: "broken link at the record path", record: func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(filepath.Dir(path), "no-such-record"), path); err != nil {
				t.Fatal(err)
			}
		}, wantServer: dashboardCardServerNone},
		{name: "record with no read permission", record: func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a file with mode 000")
			}
			if err := os.WriteFile(path, []byte(`{"port":1}`), 0o000); err != nil {
				t.Fatal(err)
			}
		}, wantServer: dashboardCardServerUnknown},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Setenv("SDLC_CACHE_DIR", t.TempDir())
			if err := os.MkdirAll(dashboard.Dir(), 0o700); err != nil {
				t.Fatal(err)
			}
			r.record(t, filepath.Join(dashboard.Dir(), "server.json"))
			url, server := dashboardCardServerURL()
			if url != "" || server != r.wantServer {
				t.Errorf("got %q, %v, want \"\", %v", url, server, r.wantServer)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Plan run
// ---------------------------------------------------------------------------

// cardPlanID is the run id of the plan run that the plan card tests read.
const cardPlanID = "plan-feat-x-20261212T091500Z"

// cardStepTime returns one stepTimes entry of a plan state.
func cardStepTime(step string, iteration int, at string) map[string]any {
	return map[string]any{"step": step, "iteration": iteration, "at": at}
}

// cardReviewRound returns one stored review round of a plan state.
func cardReviewRound(n int, status string, found, fixed int) map[string]any {
	return map[string]any{"round": n, "mergedStatus": status, "found": found, "fixed": fixed, "lenses": []any{}}
}

// cardPlanState returns a finished plan state: 5 stations with times, 2 review
// rounds, 66 guardrails and a plan file path.
func cardPlanState() map[string]any {
	return map[string]any{
		"branch":       "feat/x",
		"planFilePath": "/home/u/.claude/plans/2026-12-12-feat-x.md",
		"planIntegrity": map[string]any{
			"skillInvoked": "2026-12-12T09:15:00Z",
			"done":         "2026-12-12T09:32:32Z",
		},
		"checkpoint":      map[string]any{"step": "7", "iteration": 2},
		"guardrailCounts": map[string]any{"total": 66, "error": 45, "warning": 21},
		"reviewRounds": []any{
			cardReviewRound(1, planStatusIssuesFound, 5, 5),
			cardReviewRound(2, planStatusApproved, 0, 0),
		},
		"stepTimes": []any{
			cardStepTime("0", 0, "2026-12-12T09:16:10Z"),
			cardStepTime("1", 0, "2026-12-12T09:16:10Z"),
			cardStepTime("2", 0, "2026-12-12T09:20:42Z"),
			cardStepTime("3", 0, "2026-12-12T09:23:47Z"),
			cardStepTime("5", 1, "2026-12-12T09:27:00Z"),
			cardStepTime("6", 1, "2026-12-12T09:29:00Z"),
			cardStepTime("5", 2, "2026-12-12T09:30:00Z"),
			cardStepTime("6.5", 2, "2026-12-12T09:32:12Z"),
			cardStepTime("7", 2, "2026-12-12T09:32:20Z"),
		},
	}
}

// cardPlanRunning returns cardPlanState as a run in review: no done marker, the
// checkpoint at step 5, and rounds as its stored review rounds.
func cardPlanRunning(rounds ...any) map[string]any {
	st := cardPlanState()
	delete(st["planIntegrity"].(map[string]any), "done")
	st["checkpoint"] = map[string]any{"step": "5", "iteration": len(rounds) + 1}
	st["reviewRounds"] = rounds
	return st
}

// cardPlanOut writes data as the run cardPlanID and returns its card for a
// client with no card, with no dashboard server.
func cardPlanOut(t *testing.T, data map[string]any, in DashboardCardIn) DashboardCardOut {
	t.Helper()
	root := t.TempDir()
	writeCardRun(t, root, cardPlanID, data)
	dashboardCardStubServer(t, "", false)
	in.RunID = cardPlanID
	out, err := dashboardCard(root, "", false, in)
	if err != nil {
		t.Fatalf("dashboardCard: %v", err)
	}
	return out
}

// cardJSON returns out as JSON-decoded values, so a test can assert that a key
// is absent.
func cardJSON(t *testing.T, out DashboardCardOut) map[string]any {
	t.Helper()
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return got
}

// cardStepJSON returns the step named name of the JSON card got.
func cardStepJSON(t *testing.T, got map[string]any, name string) map[string]any {
	t.Helper()
	for _, s := range got["steps"].([]any) {
		if step := s.(map[string]any); step["name"] == name {
			return step
		}
	}
	t.Fatalf("card has no step %s: %v", name, got["steps"])
	return nil
}

// TestDashboardCard_PlanRun pins the whole structuredContent of the end card
// of a finished plan run, over the registered tool.
func TestDashboardCard_PlanRun(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardPlanID, cardPlanState())
	res, text := callDashboardCardOn(t, connectDashboardCardWith(t, mcpAppsClient()), map[string]any{"runId": cardPlanID, "final": true})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	step := func(name string, ms int) map[string]any {
		return map[string]any{"name": name, "status": "completed", "durationMs": float64(ms)}
	}
	review := step("review", 505000)
	review["rounds"] = []any{
		map[string]any{"round": float64(1), "status": "Issues Found", "found": float64(5), "fixed": float64(5)},
		map[string]any{"round": float64(2), "status": "Approved", "found": float64(0), "fixed": float64(0)},
	}
	want := map[string]any{
		"summary":     "plan run " + cardPlanID + " on branch feat/x is completed.",
		"runId":       cardPlanID,
		"kind":        "plan",
		"branch":      "feat/x",
		"status":      "completed",
		"final":       true,
		"startedAt":   "2026-12-12T09:15:00Z",
		"completedAt": "2026-12-12T09:32:32Z",
		"planFile":    "2026-12-12-feat-x.md",
		"steps":       []any{step("setup", 70000), step("explore", 272000), step("draft", 185000), review, step("finalize", 20000)},
		"guardrails":  map[string]any{"total": float64(66), "error": float64(45), "warning": float64(21)},
		"findings":    map[string]any{"found": float64(5), "fixed": float64(5)},
		"issues":      map[string]any{},
		"next":        cardViewNext(cardPlanID, "completed"),
	}
	if got := cardStructured(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent =\n%#v\nwant\n%#v", got, want)
	}
}

// TestDashboardCard_PlanTextGolden pins the text block of a finished plan run
// while a dashboard server runs. The golden file holds the block with one
// trailing newline.
func TestDashboardCard_PlanTextGolden(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardPlanID, cardPlanState())
	dashboardCardStubServer(t, "http://127.0.0.1:55551", true)
	out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardPlanID, Final: true})
	if err != nil {
		t.Fatalf("dashboardCard: %v", err)
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "dashboard_card_text_plan.golden"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got := out.Text + "\n"; got != string(golden) {
		t.Errorf("text =\n%s\nwant golden\n%s", got, golden)
	}
}

// TestDashboardCard_PlanStatus has one case for each stored state of a plan
// run, with final true and false.
func TestDashboardCard_PlanStatus(t *testing.T) {
	stopped := cardPlanRunning()
	stopped["planIntegrity"].(map[string]any)["stopped"] = "2026-12-12T09:31:00Z"
	for _, tc := range []struct {
		name              string
		data              map[string]any
		status            string
		label, finalLabel string
	}{
		{"no done, no stopped", cardPlanRunning(), "running", "running", "not finished"},
		{"stopped", stopped, "stopped", "stopped", "stopped"},
		{"done", cardPlanState(), "completed", "completed", "completed"},
	} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, final=%v", tc.name, final), func(t *testing.T) {
				out := cardPlanOut(t, tc.data, DashboardCardIn{Final: final})
				label := tc.label
				if final {
					label = tc.finalLabel
				}
				if out.Status != tc.status || !strings.HasPrefix(out.Text, "PLAN  ["+label+"]\n") {
					t.Errorf("status = %q, want %q; want label %q in\n%s", out.Status, tc.status, label, out.Text)
				}
				if want := "plan run " + cardPlanID + " on branch feat/x is " + tc.status + "."; out.Summary != want {
					t.Errorf("Summary = %q, want %q", out.Summary, want)
				}
				if issues := cardJSON(t, out)["issues"]; !reflect.DeepEqual(issues, map[string]any{}) {
					t.Errorf("issues = %v, want {}", issues)
				}
			})
		}
	}
	t.Run("card client, stopped", func(t *testing.T) {
		root := t.TempDir()
		writeCardRun(t, root, cardPlanID, stopped)
		out, err := dashboardCard(root, "", true, DashboardCardIn{RunID: cardPlanID, Final: true})
		if err != nil {
			t.Fatalf("dashboardCard: %v", err)
		}
		if want := cardViewNext(cardPlanID, "stopped"); out.Next != want {
			t.Errorf("Next = %q, want %q", out.Next, want)
		}
		if out.CompletedAt == nil || *out.CompletedAt != "2026-12-12T09:31:00Z" {
			t.Errorf("CompletedAt = %v, want the stop time", out.CompletedAt)
		}
	})
}

// TestDashboardCard_PlanAbsentValues covers each row of the absent value table
// for guardrails, rounds, the plan file and the end time: the JSON key is
// absent (or null), and the text says so.
func TestDashboardCard_PlanAbsentValues(t *testing.T) {
	for _, tc := range []struct {
		name, key, text string
		set             func(st map[string]any)
	}{
		{"no round stored", "findings", "\nFINDINGS    none yet", func(st map[string]any) { delete(st, "reviewRounds") }},
		{"rounds of the wrong type", "findings", "\nFINDINGS    none yet", func(st map[string]any) { st["reviewRounds"] = "x" }},
		{"no guardrail counts", "guardrails", "\nGUARDRAILS  not recorded\n", func(st map[string]any) { delete(st, "guardrailCounts") }},
		{"guardrail count not whole", "guardrails", "\nGUARDRAILS  not recorded\n", func(st map[string]any) {
			st["guardrailCounts"] = map[string]any{"total": 66, "error": 45.5, "warning": 21}
		}},
		{"no plan file path", "planFile", "\nPlan:      not recorded\n", func(st map[string]any) { delete(st, "planFilePath") }},
		{"empty plan file path", "planFile", "\nPlan:      not recorded\n", func(st map[string]any) { st["planFilePath"] = "" }},
		{"plan file path of the wrong type", "planFile", "\nPlan:      not recorded\n", func(st map[string]any) { st["planFilePath"] = 4 }},
		{"stop time is not a string", "completedAt", "\nCompleted: not recorded\n", func(st map[string]any) {
			st["planIntegrity"] = map[string]any{"skillInvoked": "2026-12-12T09:15:00Z", "stopped": true}
		}},
		{"stop time is not a timestamp", "completedAt", "\nCompleted: not recorded\n", func(st map[string]any) {
			st["planIntegrity"] = map[string]any{"skillInvoked": "2026-12-12T09:15:00Z", "stopped": "yesterday"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := cardPlanState()
			tc.set(st)
			out := cardPlanOut(t, st, DashboardCardIn{})
			got := cardJSON(t, out)
			value, has := got[tc.key]
			if tc.key == "completedAt" {
				if !has || value != nil {
					t.Errorf("completedAt = %v (present %v), want null", value, has)
				}
			} else if has {
				t.Errorf("%s = %v, want no key", tc.key, value)
			}
			if tc.key == "findings" {
				if rounds, has := cardStepJSON(t, got, "review")["rounds"]; has {
					t.Errorf("rounds = %v, want no key", rounds)
				}
			}
			if !strings.Contains(out.Text, tc.text) {
				t.Errorf("text has no %q:\n%s", tc.text, out.Text)
			}
			// Only the null completedAt of an ended run is in the summary: the
			// same null means "still runs" for a running run.
			if warns := strings.HasSuffix(out.Summary, cardNoEndTimeNote); warns != (tc.key == "completedAt") {
				t.Errorf("Summary = %q, want the end time warning = %v", out.Summary, tc.key == "completedAt")
			}
		})
	}
	t.Run("a running run has no end time and no warning", func(t *testing.T) {
		out := cardPlanOut(t, cardPlanRunning(), DashboardCardIn{})
		if out.CompletedAt != nil || strings.Contains(out.Summary, "end time") {
			t.Errorf("CompletedAt = %v, Summary = %q, want null and no warning", out.CompletedAt, out.Summary)
		}
	})
	t.Run("done time is not a timestamp", func(t *testing.T) {
		st := cardPlanState()
		st["planIntegrity"].(map[string]any)["done"] = "yesterday"
		out := cardPlanOut(t, st, DashboardCardIn{})
		if want := "plan run " + cardPlanID + " on branch feat/x is completed." + cardNoEndTimeNote; out.CompletedAt != nil || out.Summary != want {
			t.Errorf("CompletedAt = %v, Summary = %q, want null and %q", out.CompletedAt, out.Summary, want)
		}
	})
}

// cardNoEndTimeNote ends the summary of an ended plan run with no valid end
// time.
const cardNoEndTimeNote = " The run ended, but its stored end time is not valid RFC 3339, so completedAt is null."

// TestDashboardCard_PlanRenderedText pins the whole Markdown result of a plan
// run over the registered tool for a client with no card, with each plan field
// set and with each one absent. The client reads only this text.
func TestDashboardCard_PlanRenderedText(t *testing.T) {
	empty := cardPlanRunning()
	for _, key := range []string{"planFilePath", "guardrailCounts", "stepTimes"} {
		delete(empty, key)
	}
	empty["checkpoint"] = map[string]any{"step": "0", "iteration": 0}

	// head is the result up to the text field, tail is the result after it.
	head := func(status, completed, fields string) string {
		return "# dashboard_card — ok\n\n**Next:** " + cardNoViewNextServer + "\n\n" +
			"## Summary\nplan run " + cardPlanID + " on branch feat/x is " + status + ".\n\n" +
			"## Fields\n- runId: " + cardPlanID + "\n- kind: plan\n- branch: feat/x\n- status: " + status + "\n- final: false\n" +
			"- startedAt: 2026-12-12T09:15:00Z\n- completedAt: " + completed + "\n" + fields + "- text:\n```\n"
	}
	for _, tc := range []struct {
		name       string
		data       map[string]any
		head, text string
		tail       []string // parts after the text block, in order
	}{
		{"each field set", cardPlanState(), head("completed", "2026-12-12T09:32:32Z", "- planFile: 2026-12-12-feat-x.md\n"),
			"PLAN  [completed]\n" + cardPlanID + "\nBranch:    feat/x\nPlan:      2026-12-12-feat-x.md\n" +
				"Started:   2026-12-12T09:15:00Z\nCompleted: 2026-12-12T09:32:32Z\n\n" +
				"STEPS                                   5 of 5 done\n[#####]\n" +
				"  [x] setup              1m 10s  completed\n  [x] explore            4m 32s  completed\n" +
				"  [x] draft              3m 05s  completed\n  [x] review             8m 25s  completed\n" +
				"        round 1  5 found, 5 fixed  Issues Found\n        round 2  0 found, 0 fixed  Approved\n" +
				"  [x] finalize           20s  completed\n\n" +
				"GUARDRAILS  45 error, 21 warning\nFINDINGS    5 found, 5 fixed",
			[]string{"- durationMs: 70000", "- round: 1", "- status: Approved", "\n## issues\n(none)\n",
				"\n## guardrails\n- total: 66\n- error: 45\n- warning: 21\n", "\n## findings\n- found: 5\n- fixed: 5\n"}},
		{"each field absent", empty, head("running", "(none)", ""),
			"PLAN  [running]\n" + cardPlanID + "\nBranch:    feat/x\nPlan:      not recorded\n" +
				"Started:   2026-12-12T09:15:00Z\nCompleted: not recorded\n\n" +
				"STEPS                                   0 of 5 done\n[>....]\n" +
				"  [>] setup              in_progress\n  [ ] explore            pending\n" +
				"  [ ] draft              pending\n  [ ] review             pending\n" +
				"  [ ] finalize           pending\n\n" +
				"GUARDRAILS  not recorded\nFINDINGS    none yet",
			[]string{"\n## issues\n(none)\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := cardRepo(t)
			t.Setenv(t3.EnvThreadID, "")
			writeCardRun(t, root, cardPlanID, tc.data)
			res, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardPlanID})
			if res.IsError {
				t.Fatalf("isError = true:\n%s", text)
			}
			rest, ok := strings.CutPrefix(text, tc.head+tc.text+"\n```\n")
			if !ok {
				t.Fatalf("text =\n%s\nwant the start\n%s", text, tc.head+tc.text)
			}
			for _, part := range tc.tail {
				_, after, found := strings.Cut(rest, part)
				if !found {
					t.Fatalf("result has no %q at its place after the text block:\n%s", part, text)
				}
				rest = after
			}
			if rest != "" {
				t.Errorf("result ends with %q, want nothing after the last part", rest)
			}
		})
	}
}

// cardSecretEmail and cardSecretToken are texts that telemetry.Redact masks.
const (
	cardSecretEmail = "jo.doe@example.com"
	cardSecretToken = "Bearer abc.def-123"
)

// TestDashboardCard_MasksSecrets calls the registered tool for a run and a
// topic whose stored or sent texts hold a secret: no text that the skills print
// holds it.
func TestDashboardCard_MasksSecrets(t *testing.T) {
	root := cardRepo(t)
	t.Setenv(t3.EnvThreadID, "")
	st := cardPlanState()
	st["branch"] = "feat/" + cardSecretEmail
	st["planFilePath"] = "/plans/" + cardSecretEmail + ".md"
	writeCardRun(t, root, cardPlanID, st)
	const topic = "mail " + cardSecretEmail
	writePreplanTopic(t, root, "mail-jo-doe-example-com.md", cardTopicBody(preplanStatusPaused, nil))

	t.Run("run", func(t *testing.T) {
		for name, opts := range map[string]*mcp.ClientOptions{"no card": nil, "card": mcpAppsClient()} {
			res, text := callDashboardCardOn(t, connectDashboardCardWith(t, opts), map[string]any{"runId": cardPlanID})
			if res.IsError || strings.Contains(text, cardSecretEmail) || !strings.Contains(text, "- branch: feat/[email:REDACTED]\n") {
				t.Errorf("%s: isError %v, want the branch and the plan file masked:\n%s", name, res.IsError, text)
			}
		}
	})
	t.Run("topic", func(t *testing.T) {
		out, err := dashboardCardTopic(root, false, DashboardCardIn{Topic: topic})
		if err != nil {
			t.Fatalf("dashboardCardTopic: %v", err)
		}
		if strings.Contains(out.Summary+out.Next+out.Text, cardSecretEmail) || !strings.Contains(out.Text, "\nmail [email:REDACTED]\n") {
			t.Errorf("Summary, Next, Text = %q, %q, %q, want the address masked", out.Summary, out.Next, out.Text)
		}
		// The view calls the tool again with this value.
		if out.Topic != topic {
			t.Errorf("Topic = %q, want the input %q", out.Topic, topic)
		}
	})
	t.Run("errors", func(t *testing.T) {
		for name, args := range map[string]map[string]any{
			"bad runId":      {"runId": cardSecretToken},
			"no topic file":  {"topic": cardSecretToken},
			"both are set":   {"runId": cardSecretToken, "topic": cardSecretEmail},
			"topic too long": {"topic": cardSecretEmail + strings.Repeat("a", preplanTopicMaxChars)},
		} {
			res, text := callRegisteredDashboardCard(t, args)
			if !res.IsError || strings.Contains(text, "abc.def-123") || strings.Contains(text, cardSecretEmail) {
				t.Errorf("%s: isError %v, want an error with the secret masked:\n%s", name, res.IsError, text)
			}
		}
	})
	t.Run("error classes keep their cause", func(t *testing.T) {
		cause := errors.New("cause")
		for _, in := range []error{
			&mcpserver.DomainError{Msg: cardSecretToken, Suggestion: cardSecretEmail, Cause: cause},
			&mcpserver.DataError{Msg: cardSecretToken, Suggestion: cardSecretEmail, Cause: cause},
			&mcpserver.InfraError{Msg: cardSecretToken, Suggestion: cardSecretEmail, Cause: cause},
		} {
			got := dashboardCardMaskError(in)
			if reflect.TypeOf(got) != reflect.TypeOf(in) || got.Error() != "Bearer [REDACTED]" || suggestionOf(got) != "[email:REDACTED]" || !errors.Is(got, cause) {
				t.Errorf("mask of %T = %#v, want the same class and cause with masked texts", in, got)
			}
		}
		if got := dashboardCardMaskError(cause); got != cause {
			t.Errorf("mask of another error = %v, want it unchanged", got)
		}
	})
}

// TestDashboardCard_PlanDurations covers the time of a step when one of its
// entries is absent or bad: the step has no durationMs and its row shows the
// status only. The other rows keep their times.
func TestDashboardCard_PlanDurations(t *testing.T) {
	times := func(st map[string]any) []any { return st["stepTimes"].([]any) }
	for _, tc := range []struct {
		name  string
		steps []string // steps with no time
		set   func(st map[string]any)
	}{
		{"no list", []string{"setup", "explore", "draft", "review", "finalize"}, func(st map[string]any) { delete(st, "stepTimes") }},
		{"list of the wrong type", []string{"setup", "explore", "draft", "review", "finalize"}, func(st map[string]any) { st["stepTimes"] = "x" }},
		{"entry absent", []string{"draft"}, func(st map[string]any) {
			st["stepTimes"] = append(times(st)[:2:2], times(st)[3:]...)
		}},
		{"entry in the wrong order", []string{"draft"}, func(st map[string]any) {
			times(st)[2] = cardStepTime("2", 0, "2026-12-12T09:16:00Z")
		}},
		{"one of several entries not valid", []string{"review"}, func(st map[string]any) {
			times(st)[4] = cardStepTime("5", 1, "soon")
		}},
		{"negative time: setup ends before the run starts", []string{"setup"}, func(st map[string]any) {
			st["planIntegrity"].(map[string]any)["skillInvoked"] = "2026-12-12T10:00:00Z"
		}},
		{"done is not a timestamp", []string{"finalize"}, func(st map[string]any) {
			st["planIntegrity"].(map[string]any)["done"] = "x"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := cardPlanState()
			tc.set(st)
			out := cardPlanOut(t, st, DashboardCardIn{})
			got := cardJSON(t, out)
			var none []string
			for _, s := range out.Steps {
				if _, has := cardStepJSON(t, got, s.Name)["durationMs"]; !has {
					none = append(none, s.Name)
				}
			}
			if !reflect.DeepEqual(none, tc.steps) {
				t.Errorf("steps with no time = %v, want %v", none, tc.steps)
			}
			for _, name := range tc.steps {
				if row := fmt.Sprintf("\n  [x] %-18s completed\n", name); !strings.Contains(out.Text, row) {
					t.Errorf("text has no row %q:\n%s", row, out.Text)
				}
			}
		})
	}
	t.Run("a step that is not completed has no time", func(t *testing.T) {
		out := cardPlanOut(t, cardPlanRunning(), DashboardCardIn{})
		for _, s := range out.Steps {
			if has := s.DurationMs != nil; has != (s.Status == StepCompleted) {
				t.Errorf("step %s (%s) has a time = %v", s.Name, s.Status, has)
			}
		}
	})
}

// TestDashboardCard_PlanStepTimesLimit fills the stepTimes list to one entry
// below its limit and to its limit: at the limit, later checkpoints were not
// stored, so the step of the last entry has no time.
func TestDashboardCard_PlanStepTimesLimit(t *testing.T) {
	for _, tc := range []struct {
		n        int
		wantTime bool
	}{{maxStepTimesStored - 1, true}, {maxStepTimesStored, false}} {
		t.Run(fmt.Sprintf("%d entries", tc.n), func(t *testing.T) {
			st := cardPlanState()
			at := time.Date(2026, 12, 12, 9, 16, 0, 0, time.UTC)
			var list []any
			for i := range tc.n - 1 {
				list = append(list, cardStepTime("5", i, at.Add(time.Duration(i)*time.Second).Format(time.RFC3339)))
			}
			st["stepTimes"] = append(list, cardStepTime("7", 0, "2026-12-12T09:32:00Z"))
			got := cardJSON(t, cardPlanOut(t, st, DashboardCardIn{}))
			if _, has := cardStepJSON(t, got, "finalize")["durationMs"]; has != tc.wantTime {
				t.Errorf("finalize has a time = %v, want %v", has, tc.wantTime)
			}
			if _, has := cardStepJSON(t, got, "review")["durationMs"]; !has {
				t.Error("review has no time, want one: only the last entry is unknown")
			}
		})
	}
}

// TestDashboardCard_PlanRunningRound covers the round that runs now: one case
// with each condition true, and one case for each condition false.
func TestDashboardCard_PlanRunningRound(t *testing.T) {
	runningRow := regexp.MustCompile(`round \d+  in_progress`)
	stopped := cardPlanRunning(cardReviewRound(1, planStatusIssuesFound, 5, 4))
	stopped["planIntegrity"].(map[string]any)["stopped"] = "2026-12-12T09:31:00Z"
	notReview := cardPlanRunning(cardReviewRound(1, planStatusIssuesFound, 5, 4))
	notReview["checkpoint"] = map[string]any{"step": "6.5", "iteration": 1}
	for _, tc := range []struct {
		name string
		data map[string]any
		want int // number of the round that runs now, 0 for none
	}{
		{"each condition true", cardPlanRunning(cardReviewRound(1, planStatusIssuesFound, 5, 4)), 2},
		{"the run does not run", stopped, 0},
		{"review is not in progress", notReview, 0},
		{"no stored round", cardPlanRunning(), 0},
		{"the last round is approved", cardPlanRunning(cardReviewRound(1, planStatusApproved, 0, 0)), 0},
		{"one round below the limit", cardPlanRunning(cardReviewRound(maxReviewRounds-1, planStatusIssuesFound, 1, 1)), maxReviewRounds},
		{"the last round is the limit", cardPlanRunning(cardReviewRound(maxReviewRounds, planStatusIssuesFound, 1, 1)), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := cardPlanOut(t, tc.data, DashboardCardIn{})
			rounds, _ := cardStepJSON(t, cardJSON(t, out), "review")["rounds"].([]any)
			stored := len(tc.data["reviewRounds"].([]any))
			if tc.want == 0 {
				if len(rounds) != stored || runningRow.MatchString(out.Text) {
					t.Errorf("rounds = %v, want only the %d stored", rounds, stored)
				}
				return
			}
			if len(rounds) != stored+1 {
				t.Fatalf("rounds = %v, want the %d stored and one more", rounds, stored)
			}
			// DeepEqual also pins that found and fixed are absent.
			if want := map[string]any{"round": float64(tc.want), "status": "in_progress"}; !reflect.DeepEqual(rounds[stored], want) {
				t.Errorf("running round = %v, want %v", rounds[stored], want)
			}
			if row := fmt.Sprintf("\n        round %d  in_progress\n", tc.want); !strings.Contains(out.Text, row) {
				t.Errorf("text has no %q:\n%s", row, out.Text)
			}
		})
	}
}

// TestDashboardCard_PlanStepsMatchPipeline compares each step of the card with
// dashboardStatePipeline for one state file, for each stored state.
func TestDashboardCard_PlanStepsMatchPipeline(t *testing.T) {
	stopped := cardPlanRunning(cardReviewRound(1, planStatusIssuesFound, 5, 4))
	stopped["planIntegrity"].(map[string]any)["stopped"] = "2026-12-12T09:31:00Z"
	for name, data := range map[string]map[string]any{"done": cardPlanState(), "running": cardPlanRunning(), "stopped": stopped} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeCardRun(t, root, cardPlanID, data)
			dashboardCardStubServer(t, "", false)
			out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardPlanID})
			if err != nil {
				t.Fatalf("dashboardCard: %v", err)
			}
			st, _, err := dashboardCardFind(root, cardPlanID)
			if err != nil {
				t.Fatalf("dashboardCardFind: %v", err)
			}
			p, _, ok := dashboardStatePipeline(st, nil)
			if !ok || len(p.Steps) != len(dashboardPlanStations) || len(out.Steps) != len(p.Steps) {
				t.Fatalf("card has %d steps, pipeline %d (ok %v), want %d", len(out.Steps), len(p.Steps), ok, len(dashboardPlanStations))
			}
			for i, s := range p.Steps {
				if out.Steps[i].Name != s.Name || out.Steps[i].Status != s.Status {
					t.Errorf("step %d = %s %s, want %s %s", i, out.Steps[i].Name, out.Steps[i].Status, s.Name, s.Status)
				}
			}
		})
	}
}

// TestDashboardCard_PlanEvidenceUnreadable replaces the evidence folder of the
// run with a file: the card is the same as with no evidence folder.
func TestDashboardCard_PlanEvidenceUnreadable(t *testing.T) {
	root := t.TempDir()
	writeCardRun(t, root, cardPlanID, cardPlanState())
	dashboardCardStubServer(t, "", false)
	card := func() DashboardCardOut {
		out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardPlanID})
		if err != nil {
			t.Fatalf("dashboardCard: %v", err)
		}
		return out
	}
	want := card()
	writeFile(t, state.EvidenceDir(root, cardPlanID), "x")
	if got := card(); !reflect.DeepEqual(got, want) {
		t.Errorf("card = %+v, want %+v", got, want)
	}
}

// TestDashboardCard_PlanRunID covers the length limit of a plan run id.
func TestDashboardCard_PlanRunID(t *testing.T) {
	longest := "plan-" + strings.Repeat("a", t3.MaxRunSlugLen)
	for _, tc := range []struct{ name, runID, msg, suggestion string }{
		{"at the limit", longest, "run " + longest + " not found", cardNotFoundSuggestion},
		{"over the limit", longest + "a", cardBadRunIDMsg(longest+"a", t3.MaxRunSlugLen+1), cardBadRunIDSuggestion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dashboardCard(t.TempDir(), "", true, DashboardCardIn{RunID: tc.runID})
			var de *mcpserver.DomainError
			if !errors.As(err, &de) || de.Msg != tc.msg || de.Suggestion != tc.suggestion {
				t.Errorf("err = %#v, want DomainError %q", err, tc.msg)
			}
		})
	}
}

// TestDashboardCard_PlanReadErrors covers the runs folder that is a file and
// the run file that is not JSON.
func TestDashboardCard_PlanReadErrors(t *testing.T) {
	t.Run("runs folder is a file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(cardRunsDir(root)), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		writeFile(t, cardRunsDir(root), "x")
		_, err := dashboardCard(root, "", true, DashboardCardIn{RunID: cardPlanID})
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Errorf("err = %T %v, want *InfraError", err, err)
		}
	})
	t.Run("run file is not JSON", func(t *testing.T) {
		root := t.TempDir()
		writeCardBadRun(t, root, cardPlanID+".json")
		_, err := dashboardCard(root, "", true, DashboardCardIn{RunID: cardPlanID})
		var de *mcpserver.DataError
		if !errors.As(err, &de) {
			t.Errorf("err = %T %v, want *DataError", err, err)
		}
	})
}

// TestDashboardCard_PlanFinalWins sends final and snapshot for a plan run.
func TestDashboardCard_PlanFinalWins(t *testing.T) {
	out := cardPlanOut(t, cardPlanState(), DashboardCardIn{Final: true, Snapshot: true})
	got := cardJSON(t, out)
	if _, has := got["snapshot"]; has || got["final"] != true {
		t.Errorf("final, snapshot = %v, %v, want true and no key", got["final"], got["snapshot"])
	}
	if !strings.HasSuffix(out.Next, " snapshot was ignored because final is true.") {
		t.Errorf("Next = %q, want the snapshot note", out.Next)
	}
}

// TestDashboardCard_PlanOtherBranch calls the card in a repo on branch main
// for a plan run of branch feat/x.
func TestDashboardCard_PlanOtherBranch(t *testing.T) {
	root := cardRepo(t) // the repo is on branch main
	t.Setenv(t3.EnvThreadID, "")
	writeCardRun(t, root, cardPlanID, cardPlanState())
	res, text := callRegisteredDashboardCard(t, map[string]any{"runId": cardPlanID})
	if res.IsError {
		t.Fatalf("isError = true:\n%s", text)
	}
	if got := cardStructured(t, res)["branch"]; got != "feat/x" {
		t.Errorf("branch = %v, want feat/x", got)
	}
}

// TestDashboardCard_PlanOtherThread pins that the thread guard also holds for
// a plan run that stores a thread id.
func TestDashboardCard_PlanOtherThread(t *testing.T) {
	root := t.TempDir()
	st := cardPlanState()
	st[t3.StateKey] = "thread-a"
	writeCardRun(t, root, cardPlanID, st)
	_, err := dashboardCard(root, "thread-b", true, DashboardCardIn{RunID: cardPlanID})
	var de *mcpserver.DomainError
	if !errors.As(err, &de) || de.Msg != "run "+cardPlanID+" belongs to another T3 thread" {
		t.Errorf("err = %v, want the other-thread DomainError", err)
	}
}

// TestDashboardCard_PlanServerCases covers the last line of the text block and
// the Next text for each state of the dashboard server. A plan card never
// orders a server start.
func TestDashboardCard_PlanServerCases(t *testing.T) {
	const url = "http://127.0.0.1:55551"
	for _, tc := range []struct {
		name                string
		res                 dashboard.Result
		err                 error
		last, next, dashURL string
	}{
		{"runs", dashboard.Result{URL: url, Running: true}, nil, "Dashboard: " + url + "#" + cardPlanID, cardNoViewNextServer, url + "#" + cardPlanID},
		{"does not run", dashboard.Result{}, nil, "FINDINGS    5 found, 5 fixed", cardNoViewNextServer, ""},
		{"record cannot be read", dashboard.Result{}, errors.New("bad json"), "Dashboard: link unavailable", cardNoViewNextUnknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeCardRun(t, root, cardPlanID, cardPlanState())
			dashboardCardStubStatus(t, tc.res, tc.err)
			out, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardPlanID})
			if err != nil {
				t.Fatalf("dashboardCard: %v", err)
			}
			if !strings.HasSuffix(out.Text, "\n"+tc.last) || strings.Contains(out.Text, "ISSUES") {
				t.Errorf("text does not end with %q, or has an ISSUES line:\n%s", tc.last, out.Text)
			}
			if out.Next != tc.next || out.DashboardURL != tc.dashURL {
				t.Errorf("Next, DashboardURL = %q, %q, want %q, %q", out.Next, out.DashboardURL, tc.next, tc.dashURL)
			}
		})
	}
}
