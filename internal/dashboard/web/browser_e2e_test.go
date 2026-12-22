//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	toml "github.com/pelletier/go-toml/v2"

	"github.com/rnagrodzki/sdlc-plugin/internal/attention"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/setupmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

// Every wait of the browser test is a poll with a limit. A wait checks its
// condition each browserStepEvery and fails the test after browserStepLimit.
const (
	browserStepLimit = 10 * time.Second
	browserStepEvery = 100 * time.Millisecond
	// browserSnapshotEvery is the snapshot poll interval of the server, so the
	// page sees a change of a file soon.
	browserSnapshotEvery = 200 * time.Millisecond
)

// What the test writes to the temp repos.
const (
	browserBranch      = "feat/browser" // the running ship run and its plan and ship History rows
	browserPlanSlug    = "browser-topic"
	browserBranchA     = "fix/a" // the History row that the failed delete names
	browserBranchB     = "fix/b" // the History row that the real delete removes
	browserShipSession = "s-ship"

	browserTitleLocal = "Local fix: lock the save path"
	browserTitlePR1   = "PR comment: check for nil"
	// browserPR1Place is the title of the detail viewer for the row of browserTitlePR1:
	// the severity, then the file and the line, as seeded in browserSeedShip.
	browserPR1Place = "medium: internal/api/handler.go:17"
	browserTitlePR2 = "PR comment: rename the helper"
	// browserPRPrefix starts the title of every PR comment row.
	browserPRPrefix = "PR comment:"
)

// What the Activity tab Preplans box steps (A1 to A3) seed and look for.
const (
	browserFullSlug = "full-topic" // the topic file that the collector reads whole
	browserBigSlug  = "big-topic"  // the topic file that is over the read cap
	// browserFullGoal is the one sentence of the ## Goal section of full-topic.md.
	browserFullGoal = "Show every preplan on the Activity tab with its proposal counts."
	// browserFullCounts starts the meta line of the full-topic row: the live,
	// kept and dropped rows of the ## Decisions table of full-topic.md.
	browserFullCounts = "live 3 · kept 1 · dropped 1"
	// browserFullCheck is the Guardrail check line of full-topic.md. Its counts
	// match the ## Decisions table: 3 live rows (2 pass, 1 kept) and 1 dropped row.
	browserFullCheck = "**Guardrail check:** 12 guardrails, 4 proposals: 2 pass, 1 kept, 1 dropped. Last check: 2026-10-29T07:58:25Z."
	// browserBigTopicSize is the size of big-topic.md in bytes: 1 MiB. It is
	// above the cap of the collector (dashboardPreplanSummaryMax in
	// internal/tools/dashboard_preplans.go: 256 KiB, the largest size in bytes
	// of one topic file that the collector reads whole for its summary). It is
	// below the 8 MiB read limit of preplan_check, so the file is a topic file
	// that the tools accept.
	browserBigTopicSize = 1 << 20
	// browserUnreadWord is in the label of every part of a Preplans box row that
	// the collector did not read.
	browserUnreadWord = "unreadable"
	// browserBigUnreadMeta is how many times browserUnreadWord is in the meta
	// line of the big-topic row: the proposals, check, open questions, gaps and
	// cut parts. The goal part is the sixth unread name, on the goal line.
	browserBigUnreadMeta = 5
)

// The CSS selectors of the Activity tab Preplans box.
const (
	browserSelActivityTab = "#tab-activity"
	// browserSelBoxTitle is the title h2 of the box. Only the Preplans box has
	// the class act-wide, and the title text is "Preplans (n)".
	browserSelBoxTitle = ".act-wide .list-title"
	browserSelRow      = ".act-preplan"
	browserSelRowTitle = ".pp-name"
	browserSelRowGoal  = ".act-text"
	browserSelRowMeta  = ".act-meta"
)

// browserWaitSeed names one open question wait that no pipeline owns.
type browserWaitSeed struct{ session, tool, branch string }

var (
	browserWaitA = browserWaitSeed{"s-wait-a", "toolu_wait_a", "feat/other-a"}
	browserWaitB = browserWaitSeed{"s-wait-b", "toolu_wait_b", "feat/other-b"}
)

// key is the value of data-wait-dismiss on the Dismiss button of the wait.
func (w browserWaitSeed) key() string { return w.session + "|" + w.tool }

// file is the record file of the wait in repo root. Both IDs hold only
// characters that attention.Write keeps.
func (w browserWaitSeed) file(root string) string {
	return filepath.Join(attention.Dir(root), w.session+"-"+w.tool+".json")
}

// browserTS formats t as the dashboard files do.
func browserTS(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// browserJSON returns v as JSON. The text is also a valid JavaScript literal
// and a valid quoted CSS string for the plain values that the test uses.
func browserJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// browserPath returns the path of a Chrome or Chromium binary. With none, the
// test fails when CI is set, so a CI runner without a browser cannot pass by
// skipping, and it skips on a developer machine.
func browserPath(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	const macApp = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(macApp); err == nil {
		return macApp
	}
	const hint = "no Chrome or Chromium found on PATH; install google-chrome or chromium (macOS: brew install --cask google-chrome)"
	if os.Getenv("CI") != "" {
		t.Fatal(hint)
	}
	t.Skip(hint)
	return ""
}

// browserPoll calls check each browserStepEvery until it returns true. It
// reports false when browserStepLimit passes first.
func browserPoll(check func() bool) bool {
	deadline := time.Now().Add(browserStepLimit)
	for {
		if check() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(browserStepEvery)
	}
}

// browserWaitFor fails the test when check does not turn true in time.
func browserWaitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	if !browserPoll(check) {
		t.Fatalf("waited %s for %s", browserStepLimit, what)
	}
}

// browserCollector wraps the snapshot collector. While frozen, it answers with
// the last snapshot and reads no file, so the test can change a file that the
// page has not seen yet.
type browserCollector struct {
	mu     sync.Mutex
	frozen bool
	last   tools.DashboardSnapshot
}

// collect returns the slim page snapshot, like the collector in
// dashboardOptions of cmd/sdlc/main.go: a finished run has no step detail
// and a session has no timeline, so the page loads them from the detail
// routes.
func (c *browserCollector) collect(roots []string, at time.Time) tools.DashboardSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.frozen {
		c.last = tools.SlimDashboardSnapshot(tools.CollectDashboardSnapshot(roots, at, testVersion))
	}
	return c.last
}

// setFrozen starts or ends the freeze. It waits for a collect in progress, so
// a freeze keeps the snapshot from before the call.
func (c *browserCollector) setFrozen(frozen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frozen = frozen
}

// browserOptions wires the server like dashboardOptions in cmd/sdlc/main.go,
// with a pre-bound listener, two fixed repos and the wrapped collector. The
// route functions come from WithToolRoutes, the same wiring as production.
func browserOptions(ln net.Listener, roots []string, c *browserCollector) Options {
	return WithToolRoutes(Options{
		Port:    ln.Addr().(*net.TCPAddr).Port,
		Version: testVersion,
		Token:   NewToken(),
		Roots: func(at time.Time) ([]dashboard.Root, error) {
			out := make([]dashboard.Root, 0, len(roots))
			for _, r := range roots {
				out = append(out, dashboard.Root{Root: r, LastSeen: at})
			}
			return out, nil
		},
		Collect: c.collect,
		Listen:  func(string, string) (net.Listener, error) { return ln, nil },
		Health: func(int, time.Duration) (dashboard.Health, error) {
			return dashboard.Health{}, errors.New("unexpected Health call")
		},
	}, tools.ClearCache)
}

// browserRunsPath is the runs.jsonl file of repo root.
func browserRunsPath(root string) string {
	return history.NewFileWriter(paths.HistoryDir(root)).RunsPath()
}

// browserWriteRuns writes rows to runs.jsonl of root, one JSON object each line.
func browserWriteRuns(t *testing.T, root string, rows []history.RunRecord) {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	e2eWriteFile(t, browserRunsPath(root), buf.String())
}

// browserRunRows reads the rows of runs.jsonl of root.
func browserRunRows(t *testing.T, root string) []history.RunRecord {
	t.Helper()
	data, err := os.ReadFile(browserRunsPath(root))
	if err != nil {
		t.Fatal(err)
	}
	var rows []history.RunRecord
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r history.RunRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("runs.jsonl line %q: %v", line, err)
		}
		rows = append(rows, r)
	}
	return rows
}

// browserRunBranches lists the branch of each row of runs.jsonl, in file order.
func browserRunBranches(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, r := range browserRunRows(t, root) {
		out = append(out, r.Branch)
	}
	return out
}

// browserDropRun removes the rows of branch from runs.jsonl of root, as a
// second session would.
func browserDropRun(t *testing.T, root, branch string) {
	t.Helper()
	var kept []history.RunRecord
	for _, r := range browserRunRows(t, root) {
		if r.Branch != branch {
			kept = append(kept, r)
		}
	}
	browserWriteRuns(t, root, kept)
}

// browserFix returns one data.healing.fixProgress record.
func browserFix(origin, severity, file string, line int, title, status string, at time.Time) map[string]any {
	return map[string]any{
		"origin": origin, "severity": severity, "file": file, "line": line,
		"title": title, "status": status, "firstAt": browserTS(at), "updatedAt": browserTS(at),
	}
}

// browserShip is the running ship state of the test. write stores Data with
// the current fix records, so the next snapshot differs.
type browserShip struct {
	st    *state.State
	fixes []any
}

// browserSeedShip writes a running ship state with one fixed local finding,
// one PR comment in work, one finding below the threshold, and the review
// total that the finding counts need. state.Write is the only writer, so the
// file is the one that the dashboard reads.
func browserSeedShip(t *testing.T, root string, now time.Time) *browserShip {
	t.Helper()
	st, err := state.Init(root, "ship", browserBranch, browserShipSession)
	if err != nil {
		t.Fatal(err)
	}
	st.Data["branch"] = browserBranch
	st.Data["startedAt"] = browserTS(now.Add(-30 * time.Minute))
	st.Data["steps"] = []any{
		map[string]any{"name": "execute", "status": tools.StepCompleted, "startedAt": browserTS(now.Add(-30 * time.Minute)), "completedAt": browserTS(now.Add(-20 * time.Minute))},
		map[string]any{"name": "commit", "status": tools.StepCompleted, "startedAt": browserTS(now.Add(-20 * time.Minute)), "completedAt": browserTS(now.Add(-19 * time.Minute))},
		map[string]any{"name": "review", "status": tools.StepInProgress, "startedAt": browserTS(now.Add(-18 * time.Minute))},
	}
	st.Data["deferredFindings"] = []any{
		map[string]any{
			"title": "Below threshold: spelling", "severity": "low", "file": "internal/util/names.go", "line": 3,
			"reason": history.ReasonBelowThreshold, "description": "A spelling nit.",
		},
	}
	s := &browserShip{st: st}
	s.fixes = []any{
		browserFix("local-review", "high", "internal/store/save.go", 42, browserTitleLocal, "fixed", now.Add(-12*time.Minute)),
		browserFix("pr-comment", "medium", "internal/api/handler.go", 17, browserTitlePR1, "fixing", now.Add(-6*time.Minute)),
	}
	s.write(t)
	return s
}

// write stores the ship state with the current fix records.
func (s *browserShip) write(t *testing.T) {
	t.Helper()
	s.st.Data["healing"] = map[string]any{
		// Two review findings: the fixed one and the one below the threshold.
		"reviewTotal": map[string]any{"total": 2, "dimensions": 1},
		"fixed":       []any{map[string]any{"origin": "local-review", "severity": "high", "file": "internal/store/save.go", "line": 42, "title": browserTitleLocal}},
		"fixProgress": s.fixes,
	}
	if err := state.Write(s.st); err != nil {
		t.Fatal(err)
	}
}

// addPR adds one PR comment fix and writes the state.
func (s *browserShip) addPR(t *testing.T, title string, at time.Time) {
	t.Helper()
	s.fixes = append(s.fixes, browserFix("pr-comment", "low", "internal/api/routes.go", 9, title, "queued", at))
	s.write(t)
}

// browserSeedRepoA writes everything that repo A shows: the preplan topic
// files (the two of browserSeedPreplanSummary too), runs.jsonl with a plan
// row, a ship row and the two rows that the History steps delete, the running
// ship state, and one lone wait. The times are near now, so the 24-hour
// windows of the snapshot hold them.
func browserSeedRepoA(t *testing.T, root string, now time.Time) *browserShip {
	t.Helper()
	topic := filepath.Join(root, paths.DataDir, paths.PreplanSubdir, browserPlanSlug+".md")
	// PreplanStatuses[1] is "ready for plan"; the test changes it to the last status.
	e2eWriteFile(t, topic, "# Preplan: Browser topic\n\n**Status:** "+tools.PreplanStatuses[1]+"\n")
	// browser-long started 2 hours before now and changes now, so it has a
	// duration. browser-none has no Started line, so its duration is a dash.
	started := map[string]string{
		"browser-long": "\n**Started:** " + now.Add(-2*time.Hour).Format(time.RFC3339) + "\n",
		"browser-none": "",
	}
	for slug, line := range started {
		p := filepath.Join(root, paths.DataDir, paths.PreplanSubdir, slug+".md")
		e2eWriteFile(t, p, "# Preplan: "+slug+"\n\n**Status:** "+tools.PreplanStatuses[1]+"\n"+line)
	}

	browserWriteRuns(t, root, []history.RunRecord{
		{Timestamp: browserTS(now.Add(-70 * time.Minute)), Skill: "plan", Branch: browserBranch, Outcome: "done", DurationMs: 600000, StartedAt: browserTS(now.Add(-80 * time.Minute))},
		{Timestamp: browserTS(now.Add(-60 * time.Minute)), Skill: "ship", Branch: browserBranch, Outcome: "success", DurationMs: 1200000},
		{Timestamp: browserTS(now.Add(-50 * time.Minute)), Skill: "commit", Branch: browserBranchA, Outcome: "success", DurationMs: 30000},
		{Timestamp: browserTS(now.Add(-40 * time.Minute)), Skill: "commit", Branch: browserBranchB, Outcome: "success", DurationMs: 30000},
	})

	browserSeedPreplanSummary(t, root)

	ship := browserSeedShip(t, root, now)
	browserSeedWait(t, root, browserWaitA, now)
	return ship
}

// browserFullTopic returns the text of full-topic.md. It is a topic file that
// passes the format checker of preplan_write (rules P1 to P12), so the
// collector reads every summary field: the goal sentence, 3 live rows (1 kept),
// 1 dropped row, the check time, 1 open question and no unread name. The file
// has no **Started:** line, so its duration is 0.
func browserFullTopic() string {
	const decisions = "| # | Decision | Reason |\n" +
		"|---|---|---|\n" +
		"| 1 | Show the box on the Activity tab | The user compares preplans there. |\n" +
		"| 2 | Read each topic file once | Kept with warning: the read costs time on a big file. |\n" +
		"| 3 | Show the counts of the proposals | The counts tell how far the preplan is. |\n" +
		"| 4 | Dropped: Add a bin button to the box | Dropped by: the Preplans tab keeps the controls. |\n"
	sections := []struct{ name, body string }{
		{"Goal", browserFullGoal + "\n"},
		{"Problem and benefit", "The Activity tab shows no preplan today.\n"},
		{"Users and effect", "The user sees each preplan next to the other work.\n"},
		{"Risk if wrong", "The box shows a wrong count.\n"},
		{"Non-goals", "None stated.\n"},
		{"Flows", "No flow change.\n"},
		{"Contracts", "No contract: #1, #2, #3.\n"},
		{"Decisions", decisions},
		{"Open questions", "- Which repos does the box list?\n"},
	}
	var b strings.Builder
	b.WriteString("# Preplan: " + browserFullSlug + "\n\n**Status:** " + tools.PreplanStatuses[1] + "\n" + browserFullCheck + "\n")
	for _, s := range sections {
		b.WriteString("\n## " + s.name + "\n\n" + s.body)
	}
	return b.String()
}

// browserSeedPreplanSummary writes the two topic files of the Activity tab
// Preplans box to root: full-topic.md (browserFullTopic) and big-topic.md. The
// head of big-topic.md is a valid topic head, so its row shows in the list.
// The whole file is browserBigTopicSize bytes, so the collector does not read
// it whole.
func browserSeedPreplanSummary(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, paths.DataDir, paths.PreplanSubdir)
	e2eWriteFile(t, filepath.Join(dir, browserFullSlug+".md"), browserFullTopic())
	head := "# Preplan: " + browserBigSlug + "\n\n**Status:** " + tools.PreplanStatuses[1] + "\n\n"
	e2eWriteFile(t, filepath.Join(dir, browserBigSlug+".md"), head+strings.Repeat("x", browserBigTopicSize-len(head)))
}

// browserSeedWait writes the question wait w to root. Its session is not the
// session of any pipeline, so the snapshot lists it as a lone wait.
func browserSeedWait(t *testing.T, root string, w browserWaitSeed, now time.Time) {
	t.Helper()
	err := attention.Write(root, attention.Record{
		Kind:      attention.KindQuestion,
		SessionID: w.session,
		ToolUseID: w.tool,
		Branch:    w.branch,
		Header:    "Pick a path",
		Text:      "Which option do you want?",
		AskedAt:   browserTS(now.Add(-2 * time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
}

// What browserSeedHardenShip writes and the harden tile test looks for.
const (
	browserHardenRationale = "Two reviews found the same gap."
	browserHardenPatch     = `id = "auth-check"`
	// browserHardenNoWhy is the text of an edit of an old record, which has no rationale.
	browserHardenNoWhy = "No rationale recorded."
	// browserHardenBad is the marker of the run record that is not an object.
	browserHardenBad = "1 harden record could not be read. The other records show below."
	// browserHardenBranch and browserHardenSession name the ship run of
	// browserSeedHardenShip and the session of browserSeedSessionEvidence.
	browserHardenBranch  = "feat/harden"
	browserHardenSession = "s-harden"
)

// browserSeedHardenShip writes a ship run whose harden step has two run
// records: one valid record with a new-form and an old-form edit, and one
// entry that is not an object.
func browserSeedHardenShip(t *testing.T, root string, now time.Time) {
	t.Helper()
	st, err := state.Init(root, "ship", browserHardenBranch, browserHardenSession)
	if err != nil {
		t.Fatal(err)
	}
	st.Data["branch"] = browserHardenBranch
	st.Data["startedAt"] = browserTS(now.Add(-30 * time.Minute))
	st.Data["steps"] = []any{
		map[string]any{"name": "review", "status": tools.StepCompleted, "startedAt": browserTS(now.Add(-30 * time.Minute)), "completedAt": browserTS(now.Add(-20 * time.Minute))},
		map[string]any{"name": "harden", "status": tools.StepCompleted, "startedAt": browserTS(now.Add(-20 * time.Minute)), "completedAt": browserTS(now.Add(-10 * time.Minute))},
	}
	st.Data["healing"] = map[string]any{"hardened": []any{
		map[string]any{"phase": "done", "trigger": "cluster:src/auth.ts", "classification": "user-code",
			"applied": []any{
				map[string]any{"surface": "plan-guardrails", "action": "add", "targetFile": ".sdlc-v2/config.toml",
					"rationale": browserHardenRationale, "patch": browserHardenPatch},
				map[string]any{"surface": "review-dimensions", "action": "strengthen", "targetFile": ".sdlc-v2/review-dimensions/auth-checks.md"},
			},
			"skipped": 0, "recordedAt": browserTS(now.Add(-11 * time.Minute))},
		"not an object",
	}}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}
}

// What the pause and detail-load test seeds and looks for. Each text differs
// from the others, so a step cannot pass by reading the wrong source.
const (
	// browserFailedBranch, browserFailedSession and browserFailedRationale are
	// the branch, the session and the harden rationale of browserSeedFailedShip.
	browserFailedBranch    = "feat/failed"
	browserFailedSession   = "s-failed"
	browserFailedRationale = "The failed run broke a rule that no guardrail covers."
	// browserSeedHistoryBranch is the branch of the History row that exists at
	// the start. browserLateBranch is the branch of the History row that the
	// select step writes.
	browserSeedHistoryBranch = "fix/seed-history"
	browserLateBranch        = "feat/late-history"
	// The texts of browserSeedSessionEvidence: the older command, the prompt
	// between the two commands, and the newer command.
	browserOldCommand = "go test ./internal/dashboard/..."
	browserPromptText = "continue with the harden step"
	browserNewCommand = "task lint"
)

// browserSeedFailedShip writes a failed ship run. No step has a start time
// and none is in progress, so the run is not in flight, and the failed harden
// step makes the run failed. The harden step has one valid run record with the
// rationale browserFailedRationale. It returns the path of the state file.
func browserSeedFailedShip(t *testing.T, root string, now time.Time) string {
	t.Helper()
	st, err := state.Init(root, "ship", browserFailedBranch, browserFailedSession)
	if err != nil {
		t.Fatal(err)
	}
	st.Data["branch"] = browserFailedBranch
	st.Data["startedAt"] = browserTS(now.Add(-25 * time.Minute))
	st.Data["steps"] = []any{
		map[string]any{"name": "review", "status": tools.StepCompleted},
		map[string]any{"name": "harden", "status": tools.StepFailed, "error": "harden stopped"},
	}
	st.Data["healing"] = map[string]any{"hardened": []any{
		map[string]any{"phase": "done", "trigger": "cluster:src/session.ts", "classification": "user-code",
			"applied": []any{
				map[string]any{"surface": "plan-guardrails", "action": "add", "targetFile": ".sdlc-v2/config.toml",
					"rationale": browserFailedRationale},
			},
			"skipped": 0, "recordedAt": browserTS(now.Add(-6 * time.Minute))},
	}}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}
	return st.Path
}

// browserFinishShip stamps the ship state of branch in root as completed at
// the given time, as the cleanup of the ship pipeline does.
func browserFinishShip(t *testing.T, root, branch string, at time.Time) {
	t.Helper()
	st, err := state.Find(root, "ship", branch)
	if err != nil {
		t.Fatal(err)
	}
	if st == nil {
		t.Fatalf("no ship state for branch %q in %s", branch, root)
	}
	st.Data["pipelineStatus"] = "completed"
	st.Data["pipelineCompletedAt"] = browserTS(at)
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}
}

// browserSeedSessionEvidence writes the evidence of session to root: two CLI
// executions and one prompt on the branch browserHardenBranch, all inside the
// last hour. The three times differ, so the timeline of the session has three
// rows, the newest first: browserNewCommand, browserPromptText, then
// browserOldCommand. It uses the exported writers of the hooks, so the files
// are the ones that the snapshot reads.
func browserSeedSessionEvidence(t *testing.T, root, session string, now time.Time) {
	t.Helper()
	for _, c := range []struct {
		at      time.Time
		command string
	}{
		{now.Add(-40 * time.Minute), browserOldCommand},
		{now.Add(-20 * time.Minute), browserNewCommand},
	} {
		err := tools.AppendCLIEvidence(root, tools.CLIEvidenceEntry{
			Timestamp: browserTS(c.at), Pipeline: "ship", Step: "harden", Branch: browserHardenBranch,
			Command: c.command, ExitCode: 0, OutputHead: "ok", SessionID: session,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	err := tools.AppendUserInput(root, tools.UserInputEntry{
		Timestamp: browserTS(now.Add(-30 * time.Minute)), Pipeline: "ship", Step: "harden", Branch: browserHardenBranch,
		Text: browserPromptText, Kind: tools.UserInputKindPrompt, SessionID: session,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// browserRepoOf returns the repo with the given root from GET /api/snapshot
// of the server at base. It reports false when the snapshot has no such repo.
func browserRepoOf(t *testing.T, base, root string) (tools.DashboardRepo, bool) {
	t.Helper()
	for _, repo := range browserSnapshotOf(t, base).Repos {
		if repo.Root == root {
			return repo, true
		}
	}
	return tools.DashboardRepo{}, false
}

// browserPipelineOn returns the pipeline of branch in repo. It reports false
// when the repo has none.
func browserPipelineOn(repo tools.DashboardRepo, branch string) (tools.DashboardPipeline, bool) {
	for _, p := range repo.Pipelines {
		if p.Branch == branch {
			return p, true
		}
	}
	return tools.DashboardPipeline{}, false
}

// browserCheckSlimHarden fails the test unless run has the given status and
// holds its harden step as a deferred detail: no detail, the detail kind
// harden, and detailDeferred set. The page steps that follow prove nothing
// when the snapshot already holds the detail.
func browserCheckSlimHarden(t *testing.T, run tools.DashboardPipeline, status string) {
	t.Helper()
	if run.Status != status || !run.DetailDeferred {
		t.Fatalf("run %q: status %q, detailDeferred %v; want status %q and detailDeferred true", run.Branch, run.Status, run.DetailDeferred, status)
	}
	for _, s := range run.Steps {
		if s.Name != "harden" {
			continue
		}
		if s.Detail != nil || s.DetailKind != "harden" {
			t.Fatalf("run %q: harden step detail %v, detailKind %q; want no detail and detailKind \"harden\"", run.Branch, s.Detail, s.DetailKind)
		}
		return
	}
	t.Fatalf("run %q has no harden step", run.Branch)
}

// browserBlock returns the CSS selector of the pipeline block of the run with
// the given id.
func browserBlock(id string) string {
	return `#feed > [data-id=` + browserJSON(id) + `]`
}

// browserLaunch serves the dashboard for roots on a local listener, with a
// browserCollector, and opens it in a new headless Chrome that runs at
// chrome. It returns the base URL of the server and the page. The server and
// the browser stop when the test ends, and the log of the server shows when
// the test fails. The caller calls isolateCacheDir before it writes the seeds.
func browserLaunch(t *testing.T, chrome string, roots []string) (string, *browserPage) {
	return browserLaunchSize(t, chrome, roots, 1400, 1000)
}

// browserLaunchSize is browserLaunch with a window size.
func browserLaunchSize(t *testing.T, chrome string, roots []string, width, height int) (string, *browserPage) {
	t.Helper()
	stderrBuf := captureStderr(t)
	shortTimings(t, browserSnapshotEvery, time.Second)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	o := browserOptions(ln, roots, &browserCollector{})
	base := "http://" + ln.Addr().String()

	// Cleanups run last in, first out: the server stops first, then the log is
	// read, and captureStderr puts the old writer back.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderrBuf.String())
		}
	})
	serveCtx, stopServe := context.WithCancel(context.Background())
	serveDone := make(chan int, 1)
	go func() { serveDone <- Serve(serveCtx, o) }()
	t.Cleanup(func() {
		stopServe()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return at cleanup")
		}
	})
	browserWaitFor(t, "GET /api/health", func() bool {
		resp, err := http.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome),
		chromedp.NoSandbox,
		chromedp.UserDataDir(t.TempDir()),
		chromedp.WindowSize(width, height),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(cancelCtx)
	// Run with no step starts the browser. Later steps use a context with a limit.
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("start Chrome: %v", err)
	}
	return base, &browserPage{t: t, ctx: ctx}
}

// browserPage drives one Chrome tab. Each method fails the test on an error.
type browserPage struct {
	t   *testing.T
	ctx context.Context
}

// browserEval runs the JavaScript expression js in the page and decodes its
// value into T. It limits the call to browserStepLimit.
func browserEval[T any](p *browserPage, js string) (T, error) {
	tctx, cancel := context.WithTimeout(p.ctx, browserStepLimit)
	defer cancel()
	return chromedp.Run(tctx, chromedp.Evaluate[T](js))
}

// browserMust evaluates js and fails the test on an error.
func browserMust[T any](p *browserPage, what, js string) T {
	p.t.Helper()
	v, err := browserEval[T](p, js)
	if err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
	return v
}

// do runs the chromedp steps, limited to browserStepLimit.
func (p *browserPage) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	tctx, cancel := context.WithTimeout(p.ctx, browserStepLimit)
	defer cancel()
	if err := chromedp.Do(tctx, steps...); err != nil {
		p.t.Fatalf("%s: %v", what, err)
	}
}

// click clicks the first element that matches the CSS selector sel. The click
// is a real mouse click, so the element must be visible. The page can redraw
// the feed between the lookup of the element and the click. The lookup is then
// stale and Chrome answers "Could not find node with given id". The click
// looks up the element again, until browserStepLimit passes.
func (p *browserPage) click(what, sel string) {
	p.t.Helper()
	deadline := time.Now().Add(browserStepLimit)
	for {
		tctx, cancel := context.WithTimeout(p.ctx, browserStepLimit)
		err := chromedp.Do(tctx, chromedp.Click(chromedp.CSS(sel)))
		cancel()
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), "Could not find node with given id") || time.Now().After(deadline) {
			p.t.Fatalf("click %s (%s): %v", what, sel, err)
		}
		time.Sleep(browserStepEvery)
	}
}

// fail stops the test with msg and the state of the page: the start of its
// text, the confirm dialog, and the API requests that it made.
func (p *browserPage) fail(format string, args ...any) {
	p.t.Helper()
	text, _ := browserEval[string](p, `document.body.innerText.slice(0, 600)`)
	state, _ := browserEval[string](p, `JSON.stringify({
		confirmOpen: document.getElementById('confirm-dialog').open,
		confirmText: document.getElementById('confirm-text').textContent,
		confirmBusy: typeof confirmFlow !== 'undefined' && !!confirmFlow && confirmFlow.busy,
		requests: performance.getEntriesByType('resource')
			.filter(function (r) { return r.name.indexOf('/api/') !== -1; })
			.map(function (r) { return [r.name.replace(location.origin, ''), Math.round(r.startTime), Math.round(r.responseEnd), r.responseStatus]; })
	})`)
	p.t.Fatalf("%s\npage state: %s\npage text: %q", fmt.Sprintf(format, args...), state, text)
}

// waitFor polls check until it is true. It fails the test with the state of
// the page when browserStepLimit passes first.
func (p *browserPage) waitFor(what string, check func() bool) {
	p.t.Helper()
	if !browserPoll(check) {
		p.fail("waited %s for %s", browserStepLimit, what)
	}
}

// wait polls the JavaScript expression js until it is true. It fails the test
// with the last error of the script and the state of the page when
// browserStepLimit passes first.
func (p *browserPage) wait(what, js string) {
	p.t.Helper()
	var last error
	ok := browserPoll(func() bool {
		v, err := browserEval[bool](p, js)
		last = err
		return err == nil && v
	})
	if !ok {
		p.fail("waited %s for %s (last error: %v)", browserStepLimit, what, last)
	}
}

// count returns the number of elements that match the CSS selector sel.
func (p *browserPage) count(sel string) int {
	p.t.Helper()
	return browserMust[int](p, "count "+sel, `document.querySelectorAll(`+browserJSON(sel)+`).length`)
}

// text returns the text of the first element that matches sel, or "".
func (p *browserPage) text(sel string) string {
	p.t.Helper()
	return browserMust[string](p, "text of "+sel, `(function () { var n = document.querySelector(`+browserJSON(sel)+`); return n ? n.textContent : ''; })()`)
}

// setVisibility makes the page report the visibility state "hidden" or
// "visible" and sends the visibilitychange event. The test sets the state and
// sends the event itself, so it does not depend on how the browser reports a
// tab.
func (p *browserPage) setVisibility(visibility string) {
	p.t.Helper()
	browserMust[bool](p, "set the visibility to "+visibility, `(function () {
		Object.defineProperty(document, 'visibilityState', {value: `+browserJSON(visibility)+`, configurable: true});
		Object.defineProperty(document, 'hidden', {value: `+strconv.FormatBool(visibility == "hidden")+`, configurable: true});
		document.dispatchEvent(new Event('visibilitychange'));
		return true;
	})()`)
}

// listenClose starts to watch the close event of the dialog with the given id.
// The close event fires after dialog.open turns false, and app.js clears its
// confirm flow in that event. A step that opens the next dialog must wait for
// the event with waitClosed, else the late event can end the next flow. The
// watcher is added after the listeners of app.js, so they have run when it
// fires.
func (p *browserPage) listenClose(id string) {
	p.t.Helper()
	browserMust[bool](p, "listen for close of "+id, `(function () {
		window.__closed = false;
		document.getElementById(`+browserJSON(id)+`).addEventListener('close', function () { window.__closed = true; }, { once: true });
		return true;
	})()`)
}

// waitClosed waits for the close event that listenClose watches.
func (p *browserPage) waitClosed(id string) {
	p.t.Helper()
	p.wait("the close event of "+id, `window.__closed === true && !document.getElementById(`+browserJSON(id)+`).open`)
}

// browserPreplanPartJS returns a JavaScript expression for the text of the
// part (a CSS selector inside the row) of the Activity tab Preplans box row
// whose title starts with slug. The expression is "" when no row has that
// title.
func browserPreplanPartJS(slug, part string) string {
	return `(function () {
		var rows = document.querySelectorAll(` + browserJSON(browserSelRow) + `);
		for (var i = 0; i < rows.length; i++) {
			var title = rows[i].querySelector(` + browserJSON(browserSelRowTitle) + `);
			if (title && title.textContent.indexOf(` + browserJSON(slug) + `) === 0) {
				var node = rows[i].querySelector(` + browserJSON(part) + `);
				return node ? node.textContent : '';
			}
		}
		return '';
	})()`
}

// browserCountTopicFiles returns the number of topic files in the preplan
// folder of root.
func browserCountTopicFiles(t *testing.T, root string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, paths.DataDir, paths.PreplanSubdir))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			n++
		}
	}
	return n
}

// browserCheckPreplanBox runs the steps A1 to A3: the Preplans box of the
// Activity tab. The collector read full-topic.md whole, so its row shows the
// goal sentence and the counts. big-topic.md is over the read cap of the
// collector, so every part of its row shows an unread label. A row that the
// collector read must show no unread label. root is repo A.
func browserCheckPreplanBox(page *browserPage, root string) {
	t := page.t

	// Step A1: the Activity tab shows the box with one row for each topic file.
	t.Log("step A1: Activity Preplans box title")
	files := browserCountTopicFiles(t, root)
	title := "Preplans (" + strconv.Itoa(files) + ")"
	page.click("the Activity tab", browserSelActivityTab)
	page.wait("the title of the Preplans box", `(function () {
		var n = document.querySelector(`+browserJSON(browserSelBoxTitle)+`);
		return !!n && n.textContent === `+browserJSON(title)+`;
	})()`)
	if got := page.count(browserSelRow); got != files {
		t.Fatalf("Preplans box rows = %d; want %d, one for each topic file", got, files)
	}

	// Step A2: the row of the file that the collector read whole.
	t.Log("step A2: full-topic row")
	goal := browserPreplanPartJS(browserFullSlug, browserSelRowGoal)
	meta := browserPreplanPartJS(browserFullSlug, browserSelRowMeta)
	page.wait("the goal sentence in the full-topic row", goal+` === `+browserJSON(browserFullGoal))
	page.wait("the counts in the full-topic row", meta+`.indexOf(`+browserJSON(browserFullCounts)+`) === 0`)
	if got := browserMust[string](page, "the full-topic row text", goal+` + ' ' + `+meta); strings.Contains(got, browserUnreadWord) {
		t.Fatalf("full-topic row = %q; want no %q label, the collector read the whole file", got, browserUnreadWord)
	}

	// Step A3: the row of the file that is over the read cap.
	t.Log("step A3: big-topic row")
	bigGoal := browserPreplanPartJS(browserBigSlug, browserSelRowGoal)
	page.wait("the unread label in the goal line of the big-topic row", bigGoal+`.indexOf(`+browserJSON(browserUnreadWord)+`) !== -1`)
	bigMeta := browserMust[string](page, "the big-topic meta line", browserPreplanPartJS(browserBigSlug, browserSelRowMeta))
	if got := strings.Count(bigMeta, browserUnreadWord); got != browserBigUnreadMeta {
		t.Fatalf("big-topic meta line = %q; want %d parts with %q, got %d", bigMeta, browserBigUnreadMeta, browserUnreadWord, got)
	}
}

// browserSnapshotOf reads GET /api/snapshot from the server at base.
func browserSnapshotOf(t *testing.T, base string) tools.DashboardSnapshot {
	t.Helper()
	resp, err := http.Get(base + "/api/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var snap tools.DashboardSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode /api/snapshot: %v", err)
	}
	return snap
}

// TestBrowserE2E drives the real page in headless Chrome against web.Serve on
// a temp repo, with the real write functions. Every step changes a file and
// reads the result from disk, or reads it from the page.
//
// Steps:
//  1. Preplans: the status menu writes the new **Status:** line, and the
//     repo header sorts the table A to Z and keeps the focus. A duration
//     cell shows a time or a dash, and the duration header sorts.
//  2. History: a delete of a row that is already gone shows the server
//     message and changes no file; a delete of a row removes it.
//  3. Pipelines: lone waits come before the ship block, a repo scope that has
//     only a lone wait shows the card and no empty text, the card has Dismiss
//     in its banner bar and the repo name near the branch, and Dismiss
//     removes the record file.
//  4. Review queue: the ship run has a review tile and no received-review tile
//     or section button, a row opens in the detail viewer, and the source
//     filter stays after a new snapshot.
//  5. Dismiss of the wait of repo A: a bad request shows the server message and
//     removes nothing; a good request removes the record file.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E(t *testing.T) {
	isolateCacheDir(t)
	chrome := browserPath(t)
	stderrBuf := captureStderr(t)
	shortTimings(t, browserSnapshotEvery, time.Second)

	now := time.Now().UTC()
	repoA, repoB := t.TempDir(), t.TempDir()
	ship := browserSeedRepoA(t, repoA, now)
	browserSeedWait(t, repoB, browserWaitB, now)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	collector := &browserCollector{}
	o := browserOptions(ln, []string{repoA, repoB}, collector)
	base := "http://" + ln.Addr().String()

	// Cleanups run last in, first out: the server stops first, then the log is
	// read, and captureStderr puts the old writer back.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderrBuf.String())
		}
	})
	serveCtx, stopServe := context.WithCancel(context.Background())
	serveDone := make(chan int, 1)
	go func() { serveDone <- Serve(serveCtx, o) }()
	t.Cleanup(func() {
		stopServe()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return at cleanup")
		}
	})
	browserWaitFor(t, "GET /api/health", func() bool {
		resp, err := http.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome),
		chromedp.NoSandbox,
		chromedp.UserDataDir(t.TempDir()),
		chromedp.WindowSize(1400, 1000),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(cancelCtx)
	// Run with no step starts the browser. Later steps use a context with a limit.
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("start Chrome: %v", err)
	}
	page := &browserPage{t: t, ctx: ctx}

	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)

	// Step 1: the status menu of a preplan writes the topic file.
	t.Log("step 1: preplan status")
	page.click("the Preplans tab", "#tab-preplans")
	menu := `select[data-pp-set=` + browserJSON(browserPlanSlug) + `]`
	page.wait("the status menu of the preplan", `!!document.querySelector(`+browserJSON(menu)+`)`)
	paused := tools.PreplanStatuses[2]
	// SetValue fires no change event, so the script sets the value and sends one.
	got := browserMust[string](page, "set the status", `(function () {
		var menu = document.querySelector(`+browserJSON(menu)+`);
		menu.value = `+browserJSON(paused)+`;
		menu.dispatchEvent(new Event('change', { bubbles: true }));
		return menu.value;
	})()`)
	if got != paused {
		t.Fatalf("menu value = %q; want %q", got, paused)
	}
	topic := filepath.Join(repoA, paths.DataDir, paths.PreplanSubdir, browserPlanSlug+".md")
	page.waitFor("the topic file to hold the new status", func() bool {
		b, err := os.ReadFile(topic)
		return err == nil && strings.Contains(string(b), "**Status:** "+paused)
	})

	// Step 1b: a status that the server refuses. The dialog shows the error,
	// the file keeps its status, and the menu goes back to that status.
	t.Log("step 1b: refused preplan status")
	page.listenClose("confirm-dialog")
	browserMust[bool](page, "set a status that the server refuses", `(function () {
		var menu = document.querySelector(`+browserJSON(menu)+`);
		var option = document.createElement('option');
		option.value = 'bogus';
		option.textContent = 'bogus';
		menu.appendChild(option);
		menu.value = 'bogus';
		menu.dispatchEvent(new Event('change', { bubbles: true }));
		return menu.value === 'bogus';
	})()`)
	page.wait("the status error in the dialog", `document.getElementById('confirm-dialog').open && document.getElementById('confirm-text').textContent.indexOf('is not a preplan status') !== -1`)
	page.click("Close", "#confirm-cancel")
	page.waitClosed("confirm-dialog")
	page.wait("the menu to show the status of the file again", `document.querySelector(`+browserJSON(menu)+`).value === `+browserJSON(paused))
	if b, err := os.ReadFile(topic); err != nil || !strings.Contains(string(b), "**Status:** "+paused) || strings.Contains(string(b), "bogus") {
		t.Errorf("topic file after the refused status = %q (err %v); want the status %q", b, err, paused)
	}

	// Step 1c: a click on the repo header sorts the Preplans table A to Z,
	// and the focus stays on the header after the redraw.
	t.Log("step 1c: preplan repo sort")
	page.click("the repo sort header", `button[data-pp-sort="repo"]`)
	page.wait("the repo sort", `document.querySelector('button[data-pp-sort="repo"]').closest('th').getAttribute('aria-sort') === 'ascending'`)
	page.wait("the focus on the repo header", `document.activeElement && document.activeElement.getAttribute('data-pp-sort') === 'repo'`)

	// Step 1d: the duration cells and the duration sort.
	t.Log("step 1d: preplan duration")
	row := func(slug string) string {
		return `document.querySelector('select[data-pp-set="` + slug + `"]').closest('tr')`
	}
	if got := browserMust[string](page, "the long duration", row("browser-long")+`.querySelector('td.h-dur').textContent`); !regexp.MustCompile(`^\d+h \d{2}m$`).MatchString(got) {
		t.Fatalf("long duration = %q; want <h>h <mm>m from the Started line", got)
	}
	if got := browserMust[string](page, "the empty duration", row("browser-none")+`.querySelector('td.h-dur').textContent`); got != "—" {
		t.Fatalf("empty duration = %q; want —", got)
	}
	page.click("the duration sort header", `button[data-pp-sort="duration"]`)
	page.wait("the longest row first", `document.querySelector('.pp tbody tr select[data-pp-set]').getAttribute('data-pp-set') === 'browser-long'`)
	page.wait("the duration sort", `document.querySelector('button[data-pp-sort="duration"]').closest('th').getAttribute('aria-sort') === 'descending'`)

	// Steps A1 to A3: the Preplans box of the Activity tab.
	browserCheckPreplanBox(page, repoA)

	// Step 2: History.
	t.Log("step 2: history delete")
	page.click("the History tab", "#tab-history")
	const picks = `input[data-hist-pick]`
	page.wait("four History rows", `document.querySelectorAll('`+picks+`').length === 4`)
	pick := func(branch string) string { return `input[data-hist-pick*=` + browserJSON(branch) + `]` }
	deleteEnabled := `!!document.querySelector('[data-hist-delete]') && !document.querySelector('[data-hist-delete]').disabled`

	// 2a: a row that another session already deleted. The collector is frozen,
	// so the page still shows the row when the click happens.
	collector.setFrozen(true)
	page.click("the row "+browserBranchA, pick(browserBranchA))
	browserDropRun(t, repoA, browserBranchA)
	afterDrop, err := os.ReadFile(browserRunsPath(repoA))
	if err != nil {
		t.Fatal(err)
	}
	page.wait("Delete selected to turn on", deleteEnabled)
	page.click("Delete selected", "[data-hist-delete]")
	page.wait("the confirm dialog", `document.getElementById('confirm-dialog').open`)
	page.click("Confirm", "#confirm-ok")
	page.wait("the server message in the dialog", `document.getElementById('confirm-text').textContent.indexOf('No History row matches') !== -1`)
	if msg := page.text("#confirm-text"); !strings.Contains(msg, `branch "`+browserBranchA+`"`) {
		t.Errorf("dialog text = %q; want the key of the row with branch %q", msg, browserBranchA)
	}
	if onDisk, err := os.ReadFile(browserRunsPath(repoA)); err != nil || !bytes.Equal(onDisk, afterDrop) {
		t.Errorf("runs.jsonl after the failed delete = %q (err %v); want it unchanged: %q", onDisk, err, afterDrop)
	}
	page.listenClose("confirm-dialog")
	page.click("Close", "#confirm-cancel")
	page.waitClosed("confirm-dialog")
	collector.setFrozen(false)
	page.wait("three History rows", `document.querySelectorAll('`+picks+`').length === 3`)

	// 2b: a row that exists. The file loses exactly that row.
	before := browserRunBranches(t, repoA)
	page.click("the row "+browserBranchB, pick(browserBranchB))
	page.wait("Delete selected to turn on", deleteEnabled)
	page.click("Delete selected", "[data-hist-delete]")
	page.wait("the confirm dialog", `document.getElementById('confirm-dialog').open`)
	page.listenClose("confirm-dialog")
	page.click("Confirm", "#confirm-ok")
	page.waitFor("runs.jsonl to lose one row", func() bool {
		return len(browserRunBranches(t, repoA)) == len(before)-1
	})
	for _, b := range browserRunBranches(t, repoA) {
		if b != browserBranch {
			t.Errorf("runs.jsonl branches after the delete = %v; want only %q", browserRunBranches(t, repoA), browserBranch)
			break
		}
	}
	page.waitClosed("confirm-dialog")
	page.wait("two History rows", `document.querySelectorAll('`+picks+`').length === 2`)

	// Step 3: Pipelines. The two lone waits come before the ship block.
	t.Log("step 3: lone waits and Dismiss")
	page.click("the Pipelines tab", "#tab-pipelines")
	page.wait("two lone waits before the ship block", `(function () {
		var kids = Array.prototype.slice.call(document.getElementById('feed').children);
		var block = kids.findIndex(function (k) { return k.hasAttribute('data-key'); });
		var waits = kids.map(function (k, i) { return k.hasAttribute('data-lone-wait') ? i : -1; }).filter(function (i) { return i >= 0; });
		return block >= 0 && waits.length === 2 && waits[waits.length - 1] < block;
	})()`)

	// Scope to repo B, which has a lone wait and no pipeline: the card shows and
	// the empty text does not.
	chipB := `#filter-chips [data-root=` + browserJSON(repoB) + `]`
	page.click("the chip of repo B", chipB)
	page.wait("only the wait of repo B, with no empty text", `(function () {
		var feed = document.getElementById('feed');
		var waits = feed.querySelectorAll('[data-lone-wait]');
		return waits.length === 1 &&
			waits[0].querySelector('[data-wait-dismiss]').getAttribute('data-repo') === `+browserJSON(repoB)+` &&
			feed.querySelectorAll('[data-key]').length === 0 &&
			feed.querySelectorAll('[data-empty]').length === 0;
	})()`)
	page.wait("Dismiss in the banner bar and the repo name near the branch", `(function () {
		var card = document.querySelector('#feed [data-lone-wait]');
		var button = card.querySelector('[data-wait-dismiss]');
		var branch = card.querySelector('.pipe-branch').getBoundingClientRect();
		var repo = card.querySelector('.pipe-head .pipe-repo').getBoundingClientRect();
		return !!button.closest('.attn-bar') && repo.left - branch.right < 40;
	})()`)
	page.click("Dismiss of the wait of repo B", `#feed [data-wait-dismiss=`+browserJSON(browserWaitB.key())+`]`)
	page.waitFor("the record file of repo B to go", func() bool {
		_, err := os.Stat(browserWaitB.file(repoB))
		return os.IsNotExist(err)
	})
	page.wait("the empty text of the scope", `document.getElementById('feed').querySelectorAll('[data-empty]').length === 1 && document.querySelectorAll('#feed [data-lone-wait]').length === 0`)
	if _, err := os.Stat(browserWaitA.file(repoA)); err != nil {
		t.Errorf("the record file of repo A after the dismiss in repo B: %v; want it to stay", err)
	}
	page.click("the chip of repo B", chipB)
	page.wait("the ship block and the wait of repo A", `document.querySelectorAll('#feed > [data-key]').length === 1 && document.querySelectorAll('#feed [data-lone-wait]').length === 1`)

	// Step 4: the review tile of the ship run.
	t.Log("step 4: review queue")
	shipSnap := browserSnapshotOf(t, base)
	var rrDetail bool
	for _, repo := range shipSnap.Repos {
		for _, p := range repo.Pipelines {
			for _, s := range p.Steps {
				if s.Name == "received-review" && s.Detail != nil {
					rrDetail = true
				}
			}
		}
	}
	if !rrDetail {
		t.Fatal("the snapshot has no received-review step with a detail; the page check below would prove nothing")
	}
	const reviewTile = `#feed [data-key] details[data-section="review"]`
	page.wait("the review tile with the queue", `!!document.querySelector('`+reviewTile+` .review-queue')`)
	if n := page.count(`#feed [data-section="received-review"]`); n != 0 {
		t.Errorf("elements with data-section received-review = %d; want 0 (no tile, no section button)", n)
	}
	if n := page.count(`#feed [data-key] button.station[data-section="review"]`); n != 1 {
		t.Errorf("review station buttons = %d; want 1", n)
	}
	page.wait("the received-review step as a plain station", `(function () {
		var found = Array.prototype.filter.call(document.querySelectorAll('#feed [data-key] .station'), function (s) {
			return (s.getAttribute('title') || '').indexOf('received-review') === 0;
		});
		return found.length === 1 && found[0].tagName === 'DIV' && !found[0].hasAttribute('data-station');
	})()`)

	// A queue row opens in the detail viewer.
	if !browserMust[bool](page, "tile open", `document.querySelector('`+reviewTile+`').open`) {
		page.click("the review tile", reviewTile+` > summary`)
	}
	const firstRow = `#feed button.q-row[data-detail^="queue-row:"]`
	rowTitle := page.text(firstRow + ` .fix-title`)
	if rowTitle == "" {
		t.Fatal("the first queue row has no title")
	}
	page.click("the first queue row", firstRow)
	// The viewer title is the severity and the place of the finding. The title of the row is in its text.
	page.wait("the row in the detail viewer", `document.getElementById('detail-dialog').open &&
		document.getElementById('detail-title').textContent === `+browserJSON(browserPR1Place)+` &&
		document.getElementById('detail-content').textContent.indexOf(`+browserJSON(rowTitle)+`) !== -1`)
	page.listenClose("detail-dialog")
	page.click("Close of the detail viewer", "#detail-close")
	page.waitClosed("detail-dialog")

	// The source filter stays after a new snapshot.
	prChip := `#feed button[data-q-src="pr"]`
	allChip := `#feed button[data-q-src="all"]`
	onlyPR := func(n int) string {
		return `(function () {
			var rows = document.querySelectorAll('#feed .q-row .fix-title');
			return document.querySelector('` + prChip + `').getAttribute('aria-pressed') === 'true' &&
				document.querySelector('` + allChip + `').getAttribute('aria-pressed') === 'false' &&
				document.querySelector('` + prChip + ` .chip-n').textContent === '` + fmt.Sprint(n) + `' &&
				rows.length === ` + fmt.Sprint(n) + ` &&
				Array.prototype.every.call(rows, function (r) { return r.textContent.indexOf(` + browserJSON(browserPRPrefix) + `) === 0; });
		})()`
	}
	page.click("the PR comments chip", prChip)
	page.wait("one PR comment row under the filter", onlyPR(1))
	ship.addPR(t, browserTitlePR2, time.Now())
	page.wait("two PR comment rows after the new snapshot, still under the filter", onlyPR(2))

	// Dismiss with a bad request shows the server message and removes nothing.
	t.Log("step 5: Dismiss with a bad request, then a good one")
	dismissA := `#feed [data-wait-dismiss=` + browserJSON(browserWaitA.key()) + `]`
	page.wait("the Dismiss button of repo A", `!!document.querySelector(`+browserJSON(dismissA)+`)`)
	// The kind comes from the data-wait-kind attribute, so a changed attribute is a bad request.
	browserMust[bool](page, "set a bad kind", `(function () { document.querySelector(`+browserJSON(dismissA)+`).setAttribute('data-wait-kind', 'bogus'); return true; })()`)
	page.click("Dismiss with a bad kind", dismissA)
	page.wait("the server message in the dialog", `document.getElementById('confirm-dialog').open && document.getElementById('confirm-text').textContent.indexOf('bogus') !== -1`)
	if _, err := os.Stat(browserWaitA.file(repoA)); err != nil {
		t.Errorf("the record file after the bad Dismiss: %v; want it to stay", err)
	}
	page.listenClose("confirm-dialog")
	page.click("Close", "#confirm-cancel")
	page.waitClosed("confirm-dialog")

	// A good Dismiss removes the record file and the card.
	browserMust[bool](page, "set the kind back", `(function () { document.querySelector(`+browserJSON(dismissA)+`).setAttribute('data-wait-kind', `+browserJSON(attention.KindQuestion)+`); return true; })()`)
	page.click("Dismiss", dismissA)
	page.waitFor("the record file of repo A to go", func() bool {
		_, err := os.Stat(browserWaitA.file(repoA))
		return os.IsNotExist(err)
	})
	page.wait("the card to go", `document.querySelectorAll('#feed [data-lone-wait]').length === 0`)
}

// TestBrowserE2E_HardenTile drives the real page against a snapshot that holds
// a harden step, and reads the harden tile. It has its own temp repos: repo
// repoH holds the ship run of browserSeedHardenShip, and repo repoA holds the
// seed of TestBrowserE2E, so the test also shows that a ship pipeline without
// a harden step is not changed by the tile.
//
// The tile of repoH must show the rationale of the new-form edit, the text
// for the old-form edit, the toggle of the patch, and the marker for the run
// record that cannot be read. The patch opens on a click.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_HardenTile(t *testing.T) {
	isolateCacheDir(t)
	chrome := browserPath(t)
	stderrBuf := captureStderr(t)
	shortTimings(t, browserSnapshotEvery, time.Second)

	now := time.Now().UTC()
	repoH, repoA := t.TempDir(), t.TempDir()
	browserSeedHardenShip(t, repoH, now)
	browserSeedRepoA(t, repoA, now)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	o := browserOptions(ln, []string{repoA, repoH}, &browserCollector{})
	base := "http://" + ln.Addr().String()

	// Cleanups run last in, first out: the server stops first, then the log is
	// read, and captureStderr puts the old writer back.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderrBuf.String())
		}
	})
	serveCtx, stopServe := context.WithCancel(context.Background())
	serveDone := make(chan int, 1)
	go func() { serveDone <- Serve(serveCtx, o) }()
	t.Cleanup(func() {
		stopServe()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return at cleanup")
		}
	})
	browserWaitFor(t, "GET /api/health", func() bool {
		resp, err := http.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	// The snapshot must hold the harden detail, else the page checks below prove nothing.
	var harden *tools.DashboardHarden
	for _, repo := range browserSnapshotOf(t, base).Repos {
		if repo.Root != repoH {
			continue
		}
		for _, p := range repo.Pipelines {
			for _, s := range p.Steps {
				if s.Name == "harden" && s.Detail != nil {
					harden = s.Detail.Harden
				}
			}
		}
	}
	if harden == nil {
		t.Fatal("the snapshot has no harden step with a detail for the harden repo; the page checks below would prove nothing")
	}
	if len(harden.Edits) != 2 || len(harden.Clusters) != 1 || harden.Malformed != 1 {
		t.Fatalf("snapshot harden: %d edits, %d run records, %d malformed; want 2, 1 and 1", len(harden.Edits), len(harden.Clusters), harden.Malformed)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome),
		chromedp.NoSandbox,
		chromedp.UserDataDir(t.TempDir()),
		chromedp.WindowSize(1400, 1000),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(cancelCtx)
	// Run with no step starts the browser. Later steps use a context with a limit.
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("start Chrome: %v", err)
	}
	page := &browserPage{t: t, ctx: ctx}

	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
	page.click("the Pipelines tab", "#tab-pipelines")

	// inBlock wraps body in a function that finds the pipeline block of the repo
	// with the given root. The body returns false when the block is not there yet.
	inBlock := func(root, body string) string {
		return `(function () {
			var block = Array.prototype.filter.call(document.querySelectorAll('#feed > [data-key]'), function (b) {
				return b.getAttribute('data-key').indexOf(` + browserJSON(root+"\n") + `) === 0;
			})[0];
			if (!block) return false;
			` + body + `
		})()`
	}
	const hardenTile = `details[data-section="harden"]`
	page.wait("the harden tile in the pipeline of the harden repo", inBlock(repoH, `
		var tile = block.querySelector('`+hardenTile+`');
		return !!tile && tile.open && !!tile.querySelector('.hd-edit');`))

	var tile struct {
		Whys    []string `json:"whys"`    // the .hd-why text of each edit, in page order
		Patches []string `json:"patches"` // the summary text of each patch toggle
		Bad     []string `json:"bad"`     // the text of each marker for a record that cannot be read
		Edits   int      `json:"edits"`
	}
	raw := browserMust[string](page, "read the harden tile", inBlock(repoH, `
		var tile = block.querySelector('`+hardenTile+`');
		var texts = function (sel) {
			return Array.prototype.map.call(tile.querySelectorAll(sel), function (n) { return n.textContent; });
		};
		return JSON.stringify({
			whys: texts('.hd-why'),
			patches: texts('details.hd-patch > summary'),
			bad: texts('.hd-bad'),
			edits: tile.querySelectorAll('.hd-edits .hd-edit').length
		});`))
	if err := json.Unmarshal([]byte(raw), &tile); err != nil {
		t.Fatalf("decode the harden tile %q: %v", raw, err)
	}
	if tile.Edits != 2 {
		t.Errorf("edits in the harden tile = %d; want 2 (the new-form and the old-form edit)", tile.Edits)
	}
	if !slices.Equal(tile.Whys, []string{browserHardenRationale, browserHardenNoWhy}) {
		t.Errorf("rationale texts = %q; want the rationale %q, then %q", tile.Whys, browserHardenRationale, browserHardenNoWhy)
	}
	if len(tile.Patches) != 1 || !strings.HasPrefix(tile.Patches[0], "patch") {
		t.Errorf("patch toggles = %q; want one toggle that starts with \"patch\" (the old-form edit has none)", tile.Patches)
	}
	if !slices.Equal(tile.Bad, []string{browserHardenBad}) {
		t.Errorf("malformed markers = %q; want %q", tile.Bad, browserHardenBad)
	}

	// The patch is behind the toggle. A click opens it and shows the diff.
	const patchToggle = `#feed [data-key] ` + hardenTile + ` details.hd-patch > summary`
	page.click("the patch toggle", patchToggle)
	page.wait("the patch to open", inBlock(repoH, `
		var patch = block.querySelector('`+hardenTile+` details.hd-patch');
		return !!patch && patch.open && patch.querySelector('.hd-diff').textContent === `+browserJSON(browserHardenPatch)+`;`))

	// The pipeline of the other repo still shows its steps and has no harden tile.
	page.wait("the steps of the ship pipeline of repo A", inBlock(repoA, `
		var names = Array.prototype.map.call(block.querySelectorAll('.station'), function (s) {
			return (s.getAttribute('title') || '').split(',')[0];
		});
		return ['execute', 'commit', 'review'].every(function (n) { return names.indexOf(n) !== -1; }) &&
			!!block.querySelector('details[data-section="review"]') &&
			block.querySelectorAll('`+hardenTile+`').length === 0;`))
}

// What TestBrowserE2E_Instructions seeds and looks for.
const (
	browserInstrBranch  = "feat/instructions"
	browserInstrSession = "s-instructions"
	// browserInstrMarkup is the text of one record. The page must show it as
	// text and run no script.
	browserInstrMarkup  = "<img src=x onerror=alert(1)>"
	browserInstrOutcome = "Jira transition not found"
	browserInstrEndText = "Post the PR link in the release channel"
)

// browserSeedInstructionShip writes a running ship run with instruction
// records: two for the commit step, one failed and one running for the pr step,
// and one ship record that belongs to the end of the run.
func browserSeedInstructionShip(t *testing.T, root string, now time.Time) {
	t.Helper()
	st, err := state.Init(root, "ship", browserInstrBranch, browserInstrSession)
	if err != nil {
		t.Fatal(err)
	}
	rec := func(key string, number int, source, text, status, outcome string) map[string]any {
		return map[string]any{"key": key, "number": number, "source": source, "text": text, "status": status, "outcome": outcome}
	}
	st.Data["branch"] = browserInstrBranch
	st.Data["startedAt"] = browserTS(now.Add(-30 * time.Minute))
	st.Data["steps"] = []any{
		map[string]any{"name": "commit", "status": tools.StepCompleted, "startedAt": browserTS(now.Add(-30 * time.Minute)), "completedAt": browserTS(now.Add(-20 * time.Minute))},
		map[string]any{"name": "pr", "status": tools.StepInProgress, "startedAt": browserTS(now.Add(-2 * time.Minute))},
	}
	st.Data["instructions"] = []any{
		rec("commit", 1, "team", "Run the formatter on the staged files", "done", "Formatted 4 files"),
		rec("pr", 1, "team", "Move the Jira ticket to In Review", "failed", browserInstrOutcome),
		rec("pr", 2, "project local", browserInstrMarkup, "running", ""),
		rec("ship", 1, "team", browserInstrEndText, "pending", ""),
	}
	if err := state.Write(st); err != nil {
		t.Fatal(err)
	}
}

// TestBrowserE2E_Instructions drives the real page against a ship run with
// instruction records. The commit and pr tiles must show their rows, the end
// group must show after the last tile with its label, and markup in the text
// of a record must show as text and add no element to the page.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_Instructions(t *testing.T) {
	isolateCacheDir(t)
	chrome := browserPath(t)
	stderrBuf := captureStderr(t)
	shortTimings(t, browserSnapshotEvery, time.Second)

	now := time.Now().UTC()
	repoI := t.TempDir()
	browserSeedInstructionShip(t, repoI, now)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	o := browserOptions(ln, []string{repoI}, &browserCollector{})
	base := "http://" + ln.Addr().String()

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderrBuf.String())
		}
	})
	serveCtx, stopServe := context.WithCancel(context.Background())
	serveDone := make(chan int, 1)
	go func() { serveDone <- Serve(serveCtx, o) }()
	t.Cleanup(func() {
		stopServe()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return at cleanup")
		}
	})
	browserWaitFor(t, "GET /api/health", func() bool {
		resp, err := http.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	// The snapshot must hold the records, else the page checks below prove nothing.
	var pr *tools.DashboardStep
	var end int
	for _, repo := range browserSnapshotOf(t, base).Repos {
		if repo.Root != repoI {
			continue
		}
		for _, p := range repo.Pipelines {
			end = len(p.EndInstructions)
			for i := range p.Steps {
				if p.Steps[i].Name == "pr" {
					pr = &p.Steps[i]
				}
			}
		}
	}
	if pr == nil || len(pr.Instructions) != 2 || end != 1 {
		t.Fatalf("snapshot: pr step %+v, %d end records; want 2 pr records and 1 end record", pr, end)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome),
		chromedp.NoSandbox,
		chromedp.UserDataDir(t.TempDir()),
		chromedp.WindowSize(1400, 1000),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(cancelCtx)
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("start Chrome: %v", err)
	}
	page := &browserPage{t: t, ctx: ctx}

	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
	page.click("the Pipelines tab", "#tab-pipelines")

	inBlock := func(body string) string {
		return `(function () {
			var block = Array.prototype.filter.call(document.querySelectorAll('#feed > [data-key]'), function (b) {
				return b.getAttribute('data-key').indexOf(` + browserJSON(repoI+"\n") + `) === 0;
			})[0];
			if (!block) return false;
			` + body + `
		})()`
	}
	page.wait("the pr tile with its rows", inBlock(`
		var tile = block.querySelector('details[data-section="pr"]');
		return !!tile && tile.querySelectorAll('.instr-row').length === 2;`))

	var got struct {
		CommitRows int      `json:"commitRows"`
		PrLamps    []string `json:"prLamps"`    // the lamp class of each pr row
		PrTexts    []string `json:"prTexts"`    // the shown text of each pr row
		PrOutcomes []string `json:"prOutcomes"` // the outcome of each pr row that has one
		Imgs       int      `json:"imgs"`       // img elements anywhere in the block
		EndLabel   string   `json:"endLabel"`
		EndRows    []string `json:"endRows"`
		EndAfter   bool     `json:"endAfter"` // the end group follows the last step tile
	}
	raw := browserMust[string](page, "read the rows", inBlock(`
		var all = function (root, sel) { return Array.prototype.slice.call(root.querySelectorAll(sel)); };
		var pr = block.querySelector('details[data-section="pr"]');
		var end = block.querySelector('.end-group');
		var tiles = all(block, '.step-detail > details.step-sec');
		var steps = all(block, '.step-detail > *');
		var lastStep = block.querySelector('details[data-section="pr"]');
		return JSON.stringify({
			commitRows: all(block, 'details[data-section="commit"] .instr-row').length,
			prLamps: all(pr, '.instr-row .lamp').map(function (l) { return l.className; }),
			prTexts: all(pr, '.instr-text').map(function (n) { return n.textContent; }),
			prOutcomes: all(pr, '.instr-outcome').map(function (n) { return n.textContent; }),
			imgs: all(block, 'img').length,
			endLabel: end ? end.querySelector('.end-label').textContent : '',
			endRows: end ? all(end, '.instr-text').map(function (n) { return n.textContent; }) : [],
			endAfter: !!end && steps.indexOf(end) > steps.indexOf(lastStep) && tiles.length > 0
		});`))
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode the rows %q: %v", raw, err)
	}
	if got.CommitRows != 1 {
		t.Errorf("commit rows = %d; want 1", got.CommitRows)
	}
	if len(got.PrLamps) != 2 || !strings.Contains(got.PrLamps[0], "lamp-failed") || !strings.Contains(got.PrLamps[1], "lamp-running") {
		t.Errorf("pr lamp classes = %q; want lamp-failed, then lamp-running", got.PrLamps)
	}
	if !slices.Equal(got.PrTexts, []string{"Move the Jira ticket to In Review", browserInstrMarkup}) {
		t.Errorf("pr texts = %q; want the Jira text, then the markup as text", got.PrTexts)
	}
	if !slices.Equal(got.PrOutcomes, []string{browserInstrOutcome}) {
		t.Errorf("pr outcomes = %q; want %q", got.PrOutcomes, browserInstrOutcome)
	}
	if got.Imgs != 0 {
		t.Errorf("img elements in the block = %d; want 0, the markup must stay text", got.Imgs)
	}
	if got.EndLabel != "end of run (ship)" || !slices.Equal(got.EndRows, []string{browserInstrEndText}) || !got.EndAfter {
		t.Errorf("end group = label %q, rows %q, after the last tile %v; want %q, [%q], true", got.EndLabel, got.EndRows, got.EndAfter, "end of run (ship)", browserInstrEndText)
	}
}

// browserSetupStepsLine turns the verify-pipeline step on in the seeded
// local.toml, so the form shows the verifyPipelineMaxIterations field.
const browserSetupStepsLine = "steps = { execute = true, commit = true, review = true, archive-openspec = true, pr = true, learnings-commit = true, verify-pipeline = true }"

// browserSetupSeedA makes the files of repo A with the real create function,
// then turns on the verify-pipeline step. The shipped templates hold the
// comment lines that the save must keep.
func browserSetupSeedA(t *testing.T, root string) (configPath, localPath string) {
	t.Helper()
	out, err := tools.DashboardSetupCreate(root)
	if err != nil || !out.OK {
		t.Fatalf("seed repo A: create = %+v, %v", out, err)
	}
	configPath = filepath.Join(root, ".sdlc-v2", "config.toml")
	localPath = filepath.Join(root, ".sdlc-v2", "local.toml")
	data, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	const anchor = "# steps = {"
	text := string(data)
	at := strings.Index(text, anchor)
	if at < 0 {
		t.Fatalf("the local.toml template has no %q line", anchor)
	}
	end := at + strings.Index(text[at:], "\n") + 1
	e2eWriteFile(t, localPath, text[:end]+browserSetupStepsLine+"\n"+text[end:])
	return configPath, localPath
}

// browserCommentLines returns the comment lines of a TOML text, in order.
func browserCommentLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return out
}

// Selectors and note text of the Setup tab, shared by the Setup test and its
// helpers.
const (
	browserSetupForm       = ".setup-sec:not(.setup-deleg):not(.setup-gr):not(.setup-ins)"
	browserSetupGr         = ".setup-sec.setup-gr"
	browserSetupIns        = ".setup-sec.setup-ins"
	browserSetupDeleg      = ".setup-sec.setup-deleg"
	browserSetupNote       = ".setup-save-note"
	browserSetupField      = "#setup-f-ship-verifyPipelineMaxIterations"
	browserSetupError      = browserSetupField + "-error"
	browserSetupSave       = "#setup-save"
	browserSetupBump       = `#setup-sec-ship [data-key="ship/bump"] [data-opt="minor"]`
	browserSetupReleaseOff = `#setup-sec-pr-release [data-key="pr-release/releaseIntent"] [data-opt="off"]`
	browserSetupNoteSaved  = "Saved 2 changes."
)

// browserReadFile returns the text of the file at path. It fails the test on an
// error.
func browserReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// browserSetupSaveAndCheck corrects the iterations field, picks bump = minor,
// saves through the review dialog, and checks the files. local.toml must hold
// both new values and keep every comment line of commentsBefore, except the
// two placeholders that the writer turns into live lines. config.toml must
// equal configBefore.
func browserSetupSaveAndCheck(t *testing.T, page *browserPage, localPath, configPath, configBefore string, commentsBefore []string) {
	t.Helper()
	page.do("clear the iterations field again", chromedp.Clear(chromedp.CSS(browserSetupField)))
	page.do("type 5", chromedp.SendKeys(chromedp.CSS(browserSetupField), "5"))
	page.click("the minor option of bump", browserSetupBump)
	page.wait("two unsaved changes", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && !b.disabled && document.getElementById('n-setup').textContent === '2';
	})()`)
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	page.click("Save in the review dialog", "#setup-review-ok")
	page.wait("the save note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent === `+browserJSON(browserSetupNoteSaved)+`;
	})()`)
	page.wait("the focus on the save note", `document.activeElement === document.querySelector(`+browserJSON(browserSetupNote)+`)`)

	after := browserReadFile(t, localPath)
	if !regexp.MustCompile(`(?m)^verifyPipelineMaxIterations\s*=\s*5\s*$`).MatchString(after) {
		t.Errorf("local.toml has no verifyPipelineMaxIterations = 5:\n%s", after)
	}
	if !regexp.MustCompile(`(?m)^bump\s*=\s*['"]minor['"]\s*$`).MatchString(after) {
		t.Errorf("local.toml has no bump = \"minor\":\n%s", after)
	}
	commentsAfter := browserCommentLines(after)
	// The writer turns the commented placeholder of a key that it sets into the
	// live line (internal/config/splice.go). Every other comment line stays.
	replaced := []string{`# bump = "patch"`, "# verifyPipelineMaxIterations = 3"}
	for _, line := range commentsBefore {
		if slices.Contains(replaced, line) {
			continue
		}
		if !slices.Contains(commentsAfter, line) {
			t.Errorf("local.toml lost the comment line %q", line)
		}
	}
	if got := browserReadFile(t, configPath); got != configBefore {
		t.Errorf("config.toml changed by a save to local.toml:\n%s", got)
	}
}

// TestBrowserE2E_Setup drives the Setup tab in a real browser: field
// error, save with review, comments kept, and Create config.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_Setup(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	repoA, repoB := t.TempDir(), t.TempDir()
	configPath, localPath := browserSetupSeedA(t, repoA)
	configBefore, localBefore := browserReadFile(t, configPath), browserReadFile(t, localPath)
	commentsBefore := browserCommentLines(localBefore)
	if len(commentsBefore) < 10 {
		t.Fatalf("seeded local.toml has %d comment lines; want a template with many", len(commentsBefore))
	}
	base, page := browserLaunch(t, chrome, []string{repoA, repoB})

	// Step 1: open #setup. The form shows one form section for each section
	// of setupmeta.Sections() with a config path and fields, one guardrail
	// section for each of the two guardrail lists, and one card for each other
	// delegated section.
	wantForm, wantGr, wantDeleg := 0, 0, 0
	for _, sec := range setupmeta.Sections() {
		if sec.ConfigPath != "" && len(sec.Fields) > 0 {
			wantForm++
		}
		switch {
		case sec.ID == "plan-guardrails" || sec.ID == "execution-guardrails":
			wantGr++
		case sec.DelegatedTo != "":
			wantDeleg++
		}
	}
	if wantGr != 2 {
		t.Fatalf("setupmeta guardrail sections = %d; want 2", wantGr)
	}
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	page.wait("the form sections", `document.querySelectorAll(`+browserJSON(browserSetupForm)+`).length === `+strconv.Itoa(wantForm))
	if n := page.count(browserSetupForm); n != wantForm {
		t.Errorf("form sections = %d; want %d", n, wantForm)
	}
	if n := page.count(browserSetupGr); n != wantGr {
		t.Errorf("guardrail sections = %d; want %d", n, wantGr)
	}
	if n := page.count(browserSetupDeleg); n != wantDeleg {
		t.Errorf("delegated cards = %d; want %d", n, wantDeleg)
	}

	// Step 2: a number below the minimum shows the error and blocks the save.
	page.do("clear the iterations field", chromedp.Clear(chromedp.CSS(browserSetupField)))
	page.do("type 0", chromedp.SendKeys(chromedp.CSS(browserSetupField), "0"))
	page.wait("the minimum error", `(function () {
		var e = document.querySelector(`+browserJSON(browserSetupError)+`);
		return !!e && !e.hidden && e.textContent === 'The minimum is 1.';
	})()`)
	page.wait("the save button to be disabled", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && b.disabled;
	})()`)
	if got := browserReadFile(t, localPath); got != localBefore {
		t.Errorf("local.toml changed after an invalid value:\n%s", got)
	}
	if got := browserReadFile(t, configPath); got != configBefore {
		t.Errorf("config.toml changed after an invalid value:\n%s", got)
	}

	// Step 3: correct the number, pick bump = minor, review, and save.
	browserSetupSaveAndCheck(t, page, localPath, configPath, configBefore, commentsBefore)

	// Step 4: the repo with no config shows Create config.
	page.click("the chip of repo B", `.setup-bar .chip[title=`+browserJSON(repoB)+`]`)
	page.wait("the Create config button", `!!document.getElementById('setup-create')`)
	page.click("Create config", "#setup-create")
	page.wait("the create note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent === 'Config created with the default values.';
	})()`)
	page.wait("the form of repo B", `document.querySelectorAll(`+browserJSON(browserSetupForm)+`).length === 11`)
	if _, err := os.Stat(filepath.Join(repoB, ".sdlc-v2", "config.toml")); err != nil {
		t.Errorf("config.toml of repo B after Create config: %v", err)
	}

	// Step 5: pick releaseIntent = off in the pr-release form section, review,
	// and save. The key goes to the [pr] table of config.toml of repo B.
	page.click("the off option of releaseIntent", browserSetupReleaseOff)
	page.wait("one unsaved change", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && !b.disabled && document.getElementById('n-setup').textContent === '1';
	})()`)
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	page.click("Save in the review dialog", "#setup-review-ok")
	page.wait("the save note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent === 'Saved 1 change.';
	})()`)
	configB := browserReadFile(t, filepath.Join(repoB, ".sdlc-v2", "config.toml"))
	if !regexp.MustCompile(`(?m)^releaseIntent\s*=\s*['"]off['"]`).MatchString(configB) {
		t.Errorf("config.toml of repo B has no releaseIntent = \"off\":\n%s", configB)
	}
}

// Selectors of the release guidance on the Setup tab.
const (
	browserReleaseRow    = "#setup-sec-version .setup-release-status"
	browserReleaseBtn    = browserReleaseRow + " .setup-release-btn"
	browserReleaseNote   = "#setup-sec-pr-release .setup-release-note"
	browserReleaseIntent = `#setup-sec-pr-release [data-key="pr-release/releaseIntent"]`
)

// browserReleaseWait waits until the status row has the state and the button
// text, and the status text equals text.
func browserReleaseWait(page *browserPage, state, text, button string) {
	page.t.Helper()
	page.wait("the release status "+state, `(function () {
		var r = document.querySelector(`+browserJSON(browserReleaseRow)+`);
		var b = document.querySelector(`+browserJSON(browserReleaseBtn)+`);
		return !!r && !!b && r.getAttribute('data-state') === `+browserJSON(state)+` &&
			r.querySelector('.setup-release-text').textContent === `+browserJSON(text)+` &&
			b.textContent === `+browserJSON(button)+`;
	})()`)
}

// browserReleaseNoteWait waits until the note of the intent card is hidden (text
// is "") or shows text.
func browserReleaseNoteWait(page *browserPage, text string) {
	page.t.Helper()
	page.wait("the release note "+text, `(function () {
		var n = document.querySelector(`+browserJSON(browserReleaseNote)+`);
		if (!n) return false;
		if (`+browserJSON(text)+` === '') return n.hidden;
		return !n.hidden && n.querySelector('.setup-release-note-text').textContent === `+browserJSON(text)+`;
	})()`)
}

// TestBrowserE2E_SetupRelease drives the release guidance of the Setup tab: the
// status row of the version card, its button, the note of the intent card, the
// line of the review dialog, and the save with releases off.
//
// With no Chrome the test fails when CI is set, else it skips.
// TestBrowserE2E_SetupReleaseNotSet covers the "notset" state of the version
// card: no release setting is saved.
func TestBrowserE2E_SetupReleaseNotSet(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	const (
		textNotSet = "No release setting is saved. /pr asks for a release level on each PR."
		textOff    = "The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label."
	)

	repoA := t.TempDir()
	e2eWriteFile(t, filepath.Join(repoA, ".sdlc-v2", "config.toml"), "[pr]\nreleaseIntent = \"ask\"\n")
	base, page := browserLaunch(t, chrome, []string{repoA})
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	browserReleaseWait(page, "notset", textNotSet, "Turn releases off")
	page.click("Turn releases off", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")
}

// TestBrowserE2E_SetupReleaseInvalid covers the "invalid" state of the version
// card: a combination that the config check refuses.
func TestBrowserE2E_SetupReleaseInvalid(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	const (
		textInvalid = "This combination is not valid. Turn on the git tag or the version file, or turn releases off."
		textOff     = "The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label."
	)

	repo := t.TempDir()
	e2eWriteFile(t, filepath.Join(repo, ".sdlc-v2", "config.toml"),
		"[version.tag]\nenabled = false\n[version.versionFile]\nenabled = false\n[version.changelog]\nenabled = true\n")
	base, page := browserLaunch(t, chrome, []string{repo})
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	browserReleaseWait(page, "invalid", textInvalid, "Turn releases off")

	// One unrelated change makes the save possible. The review names the
	// invalid state and still allows the save.
	page.click("the ask option of releaseIntent", browserReleaseIntent+` [data-opt="ask"]`)
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	if got := page.text("#setup-review-body .setup-release-line"); got != textInvalid {
		t.Errorf("review line = %q; want %q", got, textInvalid)
	}
	page.click("Cancel in the review dialog", "#setup-review-cancel")
	page.wait("the review dialog to close", `!document.getElementById('setup-review').open`)

	page.click("Turn releases off", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")
}

func TestBrowserE2E_SetupRelease(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	configPath := filepath.Join(repo, ".sdlc-v2", "config.toml")
	e2eWriteFile(t, configPath, "[version.tag]\nenabled = true\n")
	base, page := browserLaunch(t, chrome, []string{repo})

	const (
		textOn   = "Releases are on: git tag."
		textOff  = "The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label."
		noteNone = `Releases are off in the version card, so this counts as "off".`
		noteAsk  = "Releases are off in the version card. /pr still asks for a release level, but CI makes no release."
	)

	// Step 1: the version card shows the state "on" and the status row is a live region.
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	browserReleaseWait(page, "on", textOn, "Turn releases off")
	if got := browserMust[string](page, "role of the status row", `document.querySelector(`+browserJSON(browserReleaseRow)+`).getAttribute('role')`); got != "status" {
		t.Errorf("role of the status row = %q; want status", got)
	}
	browserReleaseNoteWait(page, "")

	// Step 2: the button writes three form values. The note of the intent card
	// follows the state and the intent in the form.
	page.click("Turn releases off", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")
	page.wait("three unsaved changes", `document.getElementById('n-setup').textContent === '3'`)
	browserReleaseNoteWait(page, noteNone)
	page.click("the ask option of releaseIntent", browserReleaseIntent+` [data-opt="ask"]`)
	browserReleaseNoteWait(page, noteAsk)
	page.click("Undo of releaseIntent", browserReleaseIntent+` .setup-f-meta .setup-link`)
	browserReleaseNoteWait(page, noteNone)

	// Step 3: the button works from the keyboard. Turn releases on sets the tag only.
	page.do("press Enter on the button", chromedp.SendKeys(chromedp.CSS(browserReleaseBtn), "\r"))
	browserReleaseWait(page, "on", textOn, "Turn releases off")
	browserReleaseNoteWait(page, "")
	if !browserMust[bool](page, "focus on the button", `document.activeElement === document.querySelector(`+browserJSON(browserReleaseBtn)+`)`) {
		t.Error("the button lost the focus after the key press")
	}

	// Step 4: the user undoes one value in the form. The state follows the form.
	page.click("Undo of versionFile.enabled", `#setup-sec-version [data-key="version/versionFile.enabled"] .setup-f-meta .setup-link`)
	browserReleaseWait(page, "on", textOn, "Turn releases off")
	page.click("Turn releases off", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")

	// Step 5: the review dialog names the result. The save stores the three values.
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	if got := page.text("#setup-review-body .setup-release-line"); got != "After this save, the repo makes no releases." {
		t.Errorf("review line = %q", got)
	}
	page.click("Save in the review dialog", "#setup-review-ok")
	page.wait("the save note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent.indexOf('Saved 3 changes.') === 0;
	})()`)
	page.wait("no config problem", `!Array.from(document.querySelectorAll('.setup-warn')).some(function (n) {
		return !n.hidden && n.textContent.indexOf('CONFIG PROBLEM') !== -1;
	})`)
	if _, err := config.Read(repo); err != nil {
		t.Errorf("config.Read after the save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".github")); !os.IsNotExist(err) {
		t.Errorf(".github after the save: %v; want it absent", err)
	}
	var saved struct {
		Version map[string]map[string]any `toml:"version"`
	}
	if err := toml.Unmarshal([]byte(browserReadFile(t, configPath)), &saved); err != nil {
		t.Fatalf("parse config.toml: %v", err)
	}
	for _, key := range []string{"tag", "versionFile", "changelog"} {
		if got := saved.Version[key]["enabled"]; got != false {
			t.Errorf("version.%s.enabled = %v; want false", key, got)
		}
	}

	// Step 6: after a reload the state is still "off".
	page.do("reload the page", chromedp.Reload())
	browserReleaseWait(page, "off", textOff, "Turn releases on")
	page.wait("no config problem after the reload", `!Array.from(document.querySelectorAll('.setup-warn')).some(function (n) {
		return !n.hidden && n.textContent.indexOf('CONFIG PROBLEM') !== -1;
	})`)
}

// TestBrowserE2E_SetupReleaseOffClearsReleaseCommit turns releases off in a repo
// that has releaseCommit on. The button clears releaseCommit too, so the save is
// not refused by the pair rule. "Turn releases on" does not set it again.
func TestBrowserE2E_SetupReleaseOffClearsReleaseCommit(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	const (
		textOn    = "Releases are on: git tag, version file."
		textOnTag = "Releases are on: git tag."
		textOff   = "The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label."
	)

	repo := t.TempDir()
	configPath := filepath.Join(repo, ".sdlc-v2", "config.toml")
	e2eWriteFile(t, configPath, "[version.tag]\nenabled = true\n"+
		"[version.versionFile]\nenabled = true\npath = \"package.json\"\nfileType = \"package.json\"\nreleaseCommit = true\n"+
		"[version.changelog]\nenabled = false\n")
	base, page := browserLaunch(t, chrome, []string{repo})
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	browserReleaseWait(page, "on", textOn, "Turn releases off")

	page.click("Turn releases off", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")
	page.wait("three unsaved changes", `document.getElementById('n-setup').textContent === '3'`)

	page.click("Turn releases on", browserReleaseBtn)
	browserReleaseWait(page, "on", textOnTag, "Turn releases off")
	page.wait("versionFile.enabled and releaseCommit still changed", `document.getElementById('n-setup').textContent === '2'`)
	page.click("Turn releases off again", browserReleaseBtn)
	browserReleaseWait(page, "off", textOff, "Turn releases on")

	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	page.click("Save in the review dialog", "#setup-review-ok")
	page.wait("the save note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent.indexOf('Saved 3 changes.') === 0;
	})()`)
	cfg, err := config.Read(repo)
	if err != nil {
		t.Fatalf("config.Read after the save: %v", err)
	}
	if v := cfg.Version; v == nil || !v.ReleasesOff || v.VersionFile.ReleaseCommit {
		t.Errorf("version after the save = %+v; want releases off and releaseCommit false", v)
	}
}

// browserSetupFileCounts is the count of each file chip of the Setup bar.
type browserSetupFileCounts struct {
	Any     int `json:"any"`
	Config  int `json:"config"`
	Project int `json:"project"`
	User    int `json:"user"`
	Default int `json:"default"`
	Other   int `json:"other"`
}

// sum is the total of the chips other than Any file.
func (c browserSetupFileCounts) sum() int {
	return c.Config + c.Project + c.User + c.Default + c.Other
}

// browserSetupFileCountsJS reads the count of each file chip.
const browserSetupFileCountsJS = `(function () {
	var out = {};
	['any', 'config', 'project', 'user', 'default', 'other'].forEach(function (id) {
		var n = document.querySelector('.setup-file-chips .chip[data-file="' + id + '"] .chip-n');
		out[id] = n ? Number(n.textContent) : -1;
	});
	return out;
})()`

// browserSetupOverJS returns the override line of the user file for the field
// with the data-key key: its text, its is-merged class and the computed text
// decoration of its value. It returns null when the field has no such line.
func browserSetupOverJS(key string) string {
	return `(function () {
		var line = document.querySelector('.setup-field[data-key=` + browserJSON(key) + `] .setup-over-line[data-file="user"]');
		if (!line) return null;
		return {
			why: line.querySelector('.setup-over-why').textContent,
			merged: line.classList.contains('is-merged'),
			decoration: getComputedStyle(line.querySelector('.setup-over-val')).textDecorationLine
		};
	})()`
}

// browserSetupOver is the answer of browserSetupOverJS.
type browserSetupOver struct {
	Why        string `json:"why"`
	Merged     bool   `json:"merged"`
	Decoration string `json:"decoration"`
}

// TestBrowserE2E_SetupFileFilter drives the file filter of the Setup tab in a
// real browser: the chip counts, the override lines of a field that the
// project file and the user file both set, the user chip filter, the
// guardrail lists of the state, and a click on a guardrail section in the
// left index.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupFileFilter(t *testing.T) {
	userPath := filepath.Join(t.TempDir(), "local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	_, localPath := browserSetupSeedA(t, repo)
	// The project file also sets bump, so the user file below overrides it.
	local := browserReadFile(t, localPath)
	if !strings.Contains(local, browserSetupStepsLine+"\n") {
		t.Fatalf("seeded local.toml has no steps line:\n%s", local)
	}
	e2eWriteFile(t, localPath, strings.Replace(local, browserSetupStepsLine+"\n", browserSetupStepsLine+"\nbump = \"minor\"\n", 1))

	wantForm := 0
	grLabel := ""
	for _, sec := range setupmeta.Sections() {
		if sec.ConfigPath != "" && len(sec.Fields) > 0 {
			wantForm++
		}
		if sec.ID == "plan-guardrails" {
			grLabel = sec.Label
		}
	}
	if grLabel == "" {
		t.Fatal("setupmeta has no plan-guardrails section")
	}
	base, page := browserLaunch(t, chrome, []string{repo})

	// Step 1: with no user file, no value is overridden. The counts of the
	// file chips add up to Any file.
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	page.wait("the form sections", `document.querySelectorAll(`+browserJSON(browserSetupForm)+`).length === `+strconv.Itoa(wantForm))
	before := browserMust[browserSetupFileCounts](page, "the chip counts", browserSetupFileCountsJS)
	if before.Any == 0 || before.sum() != before.Any {
		t.Errorf("chip counts with no override = %+v; want the sum %d to equal Any file %d", before, before.sum(), before.Any)
	}
	if before.User != 0 {
		t.Errorf("user chip count with no user file = %d; want 0", before.User)
	}
	if n := page.count(`.setup-over-line`); n != 0 {
		t.Errorf("override lines with no user file = %d; want 0", n)
	}

	// Step 2: the user file sets bump and steps, which the project file also
	// sets. Each field adds one to the user chip and shows an override line.
	e2eWriteFile(t, userPath, "[ship]\nbump = \"patch\"\nsteps = { pr = false }\n")
	page.do("reload the page", chromedp.Reload())
	page.wait("the user chip count of 2", `(function () {
		var n = document.querySelector('.setup-file-chips .chip[data-file="user"] .chip-n');
		return !!n && n.textContent === '2';
	})()`)
	after := browserMust[browserSetupFileCounts](page, "the chip counts", browserSetupFileCountsJS)
	want := before
	want.User = 2
	if after != want {
		t.Errorf("chip counts with the user file = %+v; want %+v", after, want)
	}

	bump := browserMust[*browserSetupOver](page, "the override line of bump", browserSetupOverJS("ship/bump"))
	if bump == nil {
		t.Fatal("bump has no override line of the user file")
	}
	if want := "overridden by .sdlc-v2/local.toml"; bump.Why != want || bump.Merged || bump.Decoration != "line-through" {
		t.Errorf("bump override line = %+v; want why %q, not merged, line-through", *bump, want)
	}
	steps := browserMust[*browserSetupOver](page, "the override line of steps", browserSetupOverJS("ship/steps"))
	if steps == nil {
		t.Fatal("steps has no override line of the user file")
	}
	if want := "merged with .sdlc-v2/local.toml"; steps.Why != want || !steps.Merged || steps.Decoration != "none" {
		t.Errorf("steps override line = %+v; want why %q, merged, no strike", *steps, want)
	}

	// Step 3: the user chip shows only the fields with a value in the user file.
	page.click("the user file chip", `.setup-file-chips .chip[data-file="user"]`)
	shownJS := `Array.prototype.filter.call(document.querySelectorAll('.setup-field'), function (n) {
		return !n.closest('[hidden]');
	}).map(function (n) { return n.getAttribute('data-key'); }).sort().join(',')`
	page.wait("only the fields of the user file", shownJS+` === 'ship/bump,ship/steps'`)
	if n := page.count(`.setup-gr:not([hidden])`); n != 0 {
		t.Errorf("guardrail sections shown for the user file = %d; want 0", n)
	}
	page.click("the Any file chip", `.setup-file-chips .chip[data-file="any"]`)

	// Step 4: the plan guardrail list comes from the state, sorted by id.
	page.wait("the closed plan guardrail list", `(function () {
		var t = document.querySelector('#setup-sec-plan-guardrails .setup-gr-toggle');
		return !!t && t.textContent === 'Show 2 guardrails';
	})()`)
	ids := browserMust[string](page, "the plan guardrail ids", `Array.prototype.map.call(
		document.querySelectorAll('#setup-gr-list-plan-guardrails .setup-gr-id'),
		function (n) { return n.textContent; }).join(',')`)
	if want := "no-ci-bypass,test-coverage-required"; ids != want {
		t.Errorf("plan guardrail ids = %q; want %q", ids, want)
	}

	// Step 5: a click on the guardrail section in the left index highlights
	// that section. Its list stays closed.
	clicked := browserMust[bool](page, "click the plan guardrails in the index", `(function () {
		var item = Array.prototype.find.call(document.querySelectorAll('.setup-rail-item'), function (n) {
			return n.querySelector('.setup-rail-name').textContent === `+browserJSON(grLabel)+`;
		});
		if (!item) return false;
		item.click();
		return true;
	})()`)
	if !clicked {
		t.Fatalf("the left index has no item %q", grLabel)
	}
	page.wait("the highlight of the plan guardrails", `(function () {
		var item = Array.prototype.find.call(document.querySelectorAll('.setup-rail-item'), function (n) {
			return n.querySelector('.setup-rail-name').textContent === `+browserJSON(grLabel)+`;
		});
		var current = document.querySelectorAll('.setup-rail-item[aria-current="true"]');
		return !!item && current.length === 1 && current[0] === item;
	})()`)
	if got := page.text(`#setup-sec-plan-guardrails .setup-gr-toggle`); got != "Show 2 guardrails" {
		t.Errorf("plan guardrail toggle after the index click = %q; want the closed list", got)
	}
	closed := browserMust[bool](page, "the plan guardrail list state", `(function () {
		var sec = document.getElementById('setup-sec-plan-guardrails');
		var list = document.getElementById('setup-gr-list-plan-guardrails');
		return sec.getAttribute('data-open') === 'false' && list.hidden;
	})()`)
	if !closed {
		t.Error("the plan guardrail list opened after the index click; want it closed")
	}
}

// browserSetupGrJS runs body with the variable row set to the row of the plan
// guardrail id. It returns null when the list has no such row. The page draws
// the row again after a click, so each call looks the row up again.
func browserSetupGrJS(id, body string) string {
	return `(function () {
		var row = Array.prototype.find.call(document.querySelectorAll('#setup-gr-list-plan-guardrails .setup-gr-row'), function (r) {
			return r.querySelector('.setup-gr-id').textContent === ` + browserJSON(id) + `;
		});
		if (!row) return null;
		` + body + `
	})()`
}

// browserSetupGrSet sets the value of the input or textarea that matches sel
// and sends the input event that the page listens to.
func browserSetupGrSet(page *browserPage, sel, value string) {
	page.t.Helper()
	browserMust[bool](page, "set "+sel, `(function () {
		var n = document.querySelector(`+browserJSON(sel)+`);
		if (!n) return false;
		n.value = `+browserJSON(value)+`;
		n.dispatchEvent(new Event('input', { bubbles: true }));
		return true;
	})()`)
}

// browserSetupGrSeverity opens the row of the plan guardrail id and picks the
// severity sev.
func browserSetupGrSeverity(page *browserPage, id, sev string) {
	page.t.Helper()
	if !browserMust[bool](page, "open "+id, browserSetupGrJS(id, `row.querySelector('.setup-gr-desc').click(); return true;`)) {
		page.t.Fatalf("the plan guardrail list has no row %q", id)
	}
	if !browserMust[bool](page, "pick "+sev+" for "+id, browserSetupGrJS(id, `
		var b = row.querySelector('.setup-gr-sevseg [data-sev="`+sev+`"]');
		if (!b) return false;
		b.click();
		return true;`)) {
		page.t.Fatalf("the row %q has no severity choice %q", id, sev)
	}
}

// browserSetupGrReview clicks Review and save, then Save in the dialog.
func browserSetupGrReview(page *browserPage) {
	page.t.Helper()
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	page.click("Save in the review dialog", "#setup-review-ok")
}

// browserSetupGrTable returns the plan guardrail tables of the config file.
func browserSetupGrTable(t *testing.T, path string) map[string]map[string]any {
	t.Helper()
	var doc struct {
		Plan struct {
			Guardrails map[string]map[string]any `toml:"guardrails"`
		} `toml:"plan"`
	}
	if err := toml.Unmarshal([]byte(browserReadFile(t, path)), &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return doc.Plan.Guardrails
}

// TestBrowserE2E_SetupGuardrails drives the guardrail save of the Setup tab in
// a real browser: an id that is not kebab-case blocks the save, one save adds,
// changes and removes a guardrail, the page reloads the lists with no change
// mark, and a guardrail table that left the disk shows the server error on its
// row.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupGuardrails(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	configPath, _ := browserSetupSeedA(t, repo)
	seeded := browserSetupGrTable(t, configPath)
	for _, id := range []string{"no-ci-bypass", "test-coverage-required"} {
		if seeded[id]["severity"] != "error" {
			t.Fatalf("seeded config.toml: plan guardrail %q = %v; want severity error", id, seeded[id])
		}
	}
	wantForm := 0
	for _, sec := range setupmeta.Sections() {
		if sec.ConfigPath != "" && len(sec.Fields) > 0 {
			wantForm++
		}
	}
	base, page := browserLaunch(t, chrome, []string{repo})
	const (
		grList  = "#setup-gr-list-plan-guardrails"
		grAdd   = "#setup-sec-plan-guardrails .setup-gr-tools .setup-btn:not(.setup-gr-toggle)"
		grIDIn  = grList + " .setup-gr-idin"
		grText  = grList + " .setup-gr-text"
		kebabEr = "Use lowercase words joined by single hyphens, e.g. no-ci-bypass."
	)
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	page.wait("the form sections", `document.querySelectorAll(`+browserJSON(browserSetupForm)+`).length === `+strconv.Itoa(wantForm))

	// Step 1: a new guardrail with an id that is not kebab-case shows the row
	// error and blocks the save.
	page.click("Add guardrail", grAdd)
	page.wait("the id input of the new guardrail", `!!document.querySelector(`+browserJSON(grIDIn)+`)`)
	browserSetupGrSet(page, grIDIn, "Bad_Id")
	page.wait("the kebab-case error on the new row", `(function () {
		var e = document.querySelector(`+browserJSON(grList+` .setup-gr-row[data-state="new"] .setup-f-error`)+`);
		return !!e && !e.hidden && e.textContent === `+browserJSON(kebabEr)+`;
	})()`)
	page.wait("the save button to be disabled", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && b.disabled;
	})()`)
	if got := browserSetupGrTable(t, configPath); len(got) != len(seeded) {
		t.Errorf("config.toml has %d plan guardrails after an invalid id; want %d", len(got), len(seeded))
	}

	// Step 2: fix the id, add a description, change no-ci-bypass to warning,
	// and remove test-coverage-required. The save button takes only guardrail
	// edits.
	browserSetupGrSet(page, grIDIn, "new-rule")
	browserSetupGrSet(page, grText, "New rule.")
	browserSetupGrSeverity(page, "no-ci-bypass", "warning")
	if !browserMust[bool](page, "remove test-coverage-required", browserSetupGrJS("test-coverage-required", `row.querySelector('.setup-gr-icon-trash').click(); return true;`)) {
		t.Fatal("the plan guardrail list has no row test-coverage-required")
	}
	page.wait("the save button to be active", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && !b.disabled;
	})()`)
	browserSetupGrReview(page)
	page.wait("the save note", `(function () {
		var n = document.querySelector(`+browserJSON(browserSetupNote)+`);
		return !!n && n.textContent === 'Saved 3 changes.';
	})()`)
	got := browserSetupGrTable(t, configPath)
	if _, ok := got["test-coverage-required"]; ok {
		t.Error("config.toml still has test-coverage-required after the remove")
	}
	if got["no-ci-bypass"]["severity"] != "warning" {
		t.Errorf("no-ci-bypass in config.toml = %v; want severity warning", got["no-ci-bypass"])
	}
	if got["new-rule"]["severity"] != "error" || got["new-rule"]["description"] != "New rule." {
		t.Errorf("new-rule in config.toml = %v; want severity error and description \"New rule.\"", got["new-rule"])
	}

	// Step 3: after ok: true the page loads the state again. No row shows NEW,
	// CHANGED or REMOVED.
	page.wait("the reloaded guardrail list", `Array.prototype.map.call(
		document.querySelectorAll(`+browserJSON(grList+" .setup-gr-id")+`),
		function (n) { return n.textContent; }).join(',') === 'new-rule,no-ci-bypass'`)
	if n := page.count(grList + ` .setup-gr-row:not([data-state="set"])`); n != 0 {
		t.Errorf("rows with a NEW, CHANGED or REMOVED state after the save = %d; want 0", n)
	}
	if n := page.count(grList + " .setup-gr-tag:not([hidden])"); n != 0 {
		t.Errorf("visible state tags after the save = %d; want 0", n)
	}

	// Step 4: a guardrail table leaves the disk after the page load. The save
	// of that id shows the server message on its row.
	browserSetupGrSeverity(page, "no-ci-bypass", "error")
	page.wait("the save button to be active", `(function () {
		var b = document.querySelector(`+browserJSON(browserSetupSave)+`);
		return !!b && !b.hidden && !b.disabled;
	})()`)
	var doc map[string]any
	if err := toml.Unmarshal([]byte(browserReadFile(t, configPath)), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc["plan"].(map[string]any)["guardrails"].(map[string]any), "no-ci-bypass")
	out, err := toml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	e2eWriteFile(t, configPath, string(out))
	diskBefore := browserReadFile(t, configPath)
	browserSetupGrReview(page)
	page.wait("the server message on the row", `(function () {
		var row = Array.prototype.find.call(document.querySelectorAll(`+browserJSON(grList+" .setup-gr-row")+`), function (r) {
			return r.querySelector('.setup-gr-id').textContent === 'no-ci-bypass';
		});
		var e = row && row.querySelector('.setup-f-error');
		return !!e && !e.hidden && e.textContent.indexOf('guardrail "no-ci-bypass" is not in config.toml') === 0;
	})()`)
	if got := page.text(browserSetupNote); got != "Not saved. The config check refused 1 field. No file changed." {
		t.Errorf("save note after the refused save = %q", got)
	}
	if got := browserReadFile(t, configPath); got != diskBefore {
		t.Errorf("config.toml changed by a refused save:\n%s", got)
	}
}

// Selectors of the instruction lists on the Setup tab.
const (
	browserInsPr         = `.setup-ins-row[data-ins-key="pr"]`
	browserInsPrHead     = browserInsPr + " > .setup-ins-head"
	browserInsPrOrder    = browserInsPr + " .setup-ins-order"
	browserInsPrTeam     = browserInsPr + ` [data-file="team"]`
	browserInsPrProject  = browserInsPr + ` [data-file="project"]`
	browserInsPrUser     = browserInsPr + ` [data-file="user"]`
	browserInsRefused    = "Not saved. The config check refused 1 field. No file changed."
	browserInsChanged    = "The list changed on disk. Reload the page."
	browserInsBlank      = "Add a text that states what to do."
	browserInsMarkupText = "Post <b>the PR</b> link."
)

// browserInsEntry is the selector of entry n of the list.
func browserInsEntry(list string, n int) string {
	return list + ` .setup-ins-entry[data-n="` + strconv.Itoa(n) + `"]`
}

// browserInsClick sends a click to the element that matches sel. The click does
// not move the mouse, so the sticky save bar cannot take it. A disabled or hidden
// button fails the test.
func browserInsClick(page *browserPage, sel string) {
	page.t.Helper()
	if !browserMust[bool](page, "click "+sel, `(function () {
		var n = document.querySelector(`+browserJSON(sel)+`);
		if (!n || n.disabled || n.closest('[hidden]')) return false;
		n.click();
		return true;
	})()`) {
		page.t.Fatalf("no active element %s", sel)
	}
}

// browserInsWaitText waits until the text of sel equals text and sel is not hidden.
func browserInsWaitText(page *browserPage, sel, text string) {
	page.t.Helper()
	page.wait(sel+" to read "+text, `(function () {
		var n = document.querySelector(`+browserJSON(sel)+`);
		return !!n && !n.closest('[hidden]') && n.textContent === `+browserJSON(text)+`;
	})()`)
}

// browserInsTexts returns the texts of the text boxes of a list, in order.
func browserInsTexts(page *browserPage, list string) []string {
	page.t.Helper()
	return browserMust[[]string](page, "the texts of "+list, `Array.prototype.map.call(
		document.querySelectorAll(`+browserJSON(list+" .setup-ins-text")+`), function (n) { return n.value; })`)
}

// browserInsUnsaved waits until the tab count is n. "" is no unsaved change.
func browserInsUnsaved(page *browserPage, n string) {
	page.t.Helper()
	page.wait(n+" unsaved changes", `document.getElementById('n-setup').textContent === `+browserJSON(n))
}

// browserInsSave saves through the review dialog and waits for the note.
func browserInsSave(page *browserPage, note string) {
	page.t.Helper()
	browserSetupGrReview(page)
	browserInsWaitText(page, browserSetupNote, note)
}

// browserInsOpen loads the Setup tab and opens the /pr row.
func browserInsOpen(page *browserPage, base string) {
	page.t.Helper()
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	page.wait("the instruction cards", `document.querySelectorAll(`+browserJSON(browserSetupIns)+`).length === 2`)
	browserInsClick(page, browserInsPrHead)
	page.wait("the open /pr row", `!!document.querySelector(`+browserJSON(browserInsPrOrder)+`)`)
}

// browserInsLists returns the raw [instructions] table of a config file.
func browserInsLists(t *testing.T, path string) map[string][]map[string]any {
	t.Helper()
	var doc struct {
		Instructions map[string][]map[string]any `toml:"instructions"`
	}
	if err := toml.Unmarshal([]byte(browserReadFile(t, path)), &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return doc.Instructions
}

// browserInsWant fails when the pr list of the file at path does not hold
// exactly the texts. nil texts is an absent key.
func browserInsWant(t *testing.T, path string, texts []string) {
	t.Helper()
	list, ok := browserInsLists(t, path)["pr"]
	if ok != (texts != nil) {
		t.Errorf("%s sets instructions.pr = %v; want %v", path, ok, texts != nil)
		return
	}
	got := []string{}
	for _, e := range list {
		got = append(got, fmt.Sprint(e["text"]))
	}
	if !slices.Equal(got, texts) {
		t.Errorf("instructions.pr of %s = %q; want %q", path, got, texts)
	}
}

// TestBrowserE2E_SetupInstructions drives the instruction lists of the Setup tab
// in a repo with the shipped template files: the two cards and their 13 rows, the
// link to the plan field, markup in a text, add, change, move, remove and undo in
// each file, the settings of an entry, the review dialog, and the files on disk.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupInstructions(t *testing.T) {
	userPath := filepath.Join(t.TempDir(), "local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	configPath, localPath := browserSetupSeedA(t, repo)
	e2eWriteFile(t, configPath, strings.Replace(browserReadFile(t, configPath), "\n[instructions]\n",
		"\n[instructions]\n[[instructions.pr]]\ntext = \""+browserInsMarkupText+"\"\ncriticalQuestions = true\n\n[[instructions.ship]]\ntext = \"Tell the team.\"\n\n", 1))
	browserInsWant(t, configPath, []string{browserInsMarkupText})
	e2eWriteFile(t, userPath, "[[instructions.pr]]\ntext = [\"User one.\", \"User two.\"]\n")
	comments := append(browserCommentLines(browserReadFile(t, configPath)), browserCommentLines(browserReadFile(t, localPath))...)
	base, page := browserLaunch(t, chrome, []string{repo})

	// Step 1: the index has the group with two cards. The cards show each key one
	// time. The link row opens the plan instructions field.
	page.do("open the Setup tab", chromedp.Navigate(base+"/#setup"))
	page.wait("the instruction cards", `document.querySelectorAll(`+browserJSON(browserSetupIns)+`).length === 2`)
	if !browserMust[bool](page, "the index group", `Array.prototype.some.call(document.querySelectorAll('.setup-rail-title'), function (n) {
		return n.textContent === 'CUSTOM INSTRUCTIONS' && !n.hidden &&
			Array.prototype.map.call(n.nextElementSibling.querySelectorAll('.setup-rail-name'), function (i) { return i.textContent; }).join(',') === 'Skills,Ship steps';
	})`) {
		t.Error("the index has no group CUSTOM INSTRUCTIONS with the items Skills and Ship steps")
	}
	keys := browserMust[[]string](page, "the instruction keys", `Array.prototype.map.call(document.querySelectorAll('[data-ins-key]'), function (n) { return n.getAttribute('data-ins-key'); })`)
	wantKeys := slices.Clone(config.InstructionKeys)
	slices.Sort(keys)
	slices.Sort(wantKeys)
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("instruction rows = %q; want %q", keys, wantKeys)
	}
	browserInsWaitText(page, browserInsPr+" .setup-ins-counts", "Team 1 · Project 0 · User 2")
	browserInsClick(page, "#setup-sec-ins-skills .setup-ins-link .setup-link")
	page.wait("the focus in the plan instructions field", `!!document.activeElement.closest('.setup-field[data-key="plan-style/instructions"]')`)

	// Step 2: an open row shows three lists and the order of work. Markup in a
	// text stays text.
	browserInsClick(page, browserInsPrHead)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · 2 User · 3 User")
	if n := page.count(browserInsPr + " .setup-ins-list"); n != 3 {
		t.Errorf("lists in the open row = %d; want 3", n)
	}
	if got := browserInsTexts(page, browserInsPrTeam); !slices.Equal(got, []string{browserInsMarkupText}) {
		t.Errorf("team texts = %q; want the markup as characters", got)
	}
	if n := page.count(browserInsPr + " b"); n != 0 {
		t.Errorf("b elements in the row = %d; want 0", n)
	}
	if !browserMust[bool](page, "the critical check box", `document.querySelector(`+browserJSON(browserInsPrTeam+` [data-field="criticalQuestions"]`)+`).checked`) {
		t.Error("the critical questions box is clear; want it set")
	}

	// Step 3: a new project entry starts blank. The blank text blocks the save.
	browserInsClick(page, browserInsPrProject+" .setup-ins-add")
	first := browserInsEntry(browserInsPrProject, 1)
	browserInsWaitText(page, first+" .setup-f-error", browserInsBlank)
	page.wait("the focus in the new text box", `document.activeElement === document.querySelector(`+browserJSON(first+" .setup-ins-text")+`)`)
	page.wait("the save button to be disabled", `document.querySelector(`+browserJSON(browserSetupSave)+`).disabled`)
	page.do("type the text", chromedp.SendKeys(chromedp.CSS(first+" .setup-ins-text"), "Project one."))
	page.wait("the save button to be active", `!document.querySelector(`+browserJSON(browserSetupSave)+`).disabled`)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · 2 Project · User (hidden) · User (hidden)")
	browserInsClick(page, first+` [data-field="normalQuestions"]`)
	browserInsClick(page, first+` [data-value="decide"]`)

	// Step 4: undo puts back the list of one file only. Then move, change and
	// remove in the user and team lists.
	browserInsClick(page, browserInsEntry(browserInsPrUser, 2)+" .setup-gr-icon-trash")
	browserInsUnsaved(page, "2")
	browserInsClick(page, browserInsPrUser+" .setup-ins-undo")
	browserInsUnsaved(page, "1")
	if got := browserInsTexts(page, browserInsPrUser); !slices.Equal(got, []string{"User one.", "User two."}) {
		t.Errorf("user texts after the undo = %q", got)
	}
	browserInsClick(page, browserInsEntry(browserInsPrUser, 1)+" .setup-gr-icon-down")
	if got := browserInsTexts(page, browserInsPrUser); !slices.Equal(got, []string{"User two.", "User one."}) {
		t.Errorf("user texts after the move = %q", got)
	}
	browserInsClick(page, browserInsEntry(browserInsPrUser, 2)+" .setup-gr-icon-up")
	browserInsUnsaved(page, "1")
	browserInsClick(page, browserInsEntry(browserInsPrUser, 1)+" .setup-gr-icon-down")
	browserSetupGrSet(page, browserInsEntry(browserInsPrTeam, 1)+" .setup-ins-text", "Post the link.")
	browserInsUnsaved(page, "3")

	// Step 5: the review names each list. The save writes the three files.
	page.click("Review and save", browserSetupSave)
	page.wait("the review dialog", `document.getElementById('setup-review').open`)
	rows := browserMust[[]string](page, "the review rows", `Array.prototype.map.call(document.querySelectorAll('#setup-review-body tr'), function (r) { return r.textContent; })`)
	wantRows := []string{
		"instructions.pr1 instruction→1 instruction · text changed",
		"instructions.prnot set→1 instruction",
		"instructions.pr2 instructions→2 instructions · order changed",
	}
	if !slices.Equal(rows, wantRows) {
		t.Errorf("review rows = %q; want %q", rows, wantRows)
	}
	page.click("Save in the review dialog", "#setup-review-ok")
	browserInsWaitText(page, browserSetupNote, "Saved 3 changes.")
	browserInsUnsaved(page, "")
	browserInsWant(t, configPath, []string{"Post the link."})
	browserInsWant(t, localPath, []string{"Project one."})
	browserInsWant(t, userPath, []string{"User two.", "User one."})
	if got := browserInsLists(t, localPath)["pr"][0]; got["normalQuestions"] != true || got["onQuestionNotAllowed"] != "decide" {
		t.Errorf("project entry = %v; want normalQuestions true and onQuestionNotAllowed decide", got)
	}
	if got := browserInsLists(t, configPath); len(got["ship"]) != 1 || got["pr"][0]["criticalQuestions"] != true {
		t.Errorf("config.toml lists = %v; want the ship list and the critical setting kept", got)
	}
	after := append(browserCommentLines(browserReadFile(t, configPath)), browserCommentLines(browserReadFile(t, localPath))...)
	for _, line := range comments {
		// The writer turns this placeholder of local.toml into the live header.
		if line != "# [instructions]" && !slices.Contains(after, line) {
			t.Errorf("the save lost the comment line %q", line)
		}
	}

	// Step 6: the last entry of a list goes. The key leaves the file, and the user
	// list shows again in the order of work.
	browserInsClick(page, browserInsEntry(browserInsPrProject, 1)+" .setup-gr-icon-trash")
	browserInsClick(page, browserInsEntry(browserInsPrTeam, 1)+" .setup-gr-icon-trash")
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 User · 2 User")
	browserInsSave(page, "Saved 2 changes.")
	browserInsWant(t, configPath, nil)
	browserInsWant(t, localPath, nil)
	browserInsWant(t, userPath, []string{"User two.", "User one."})
}

// TestBrowserE2E_SetupInstructionsTemplate adds the first entry of a list in the
// files that Create config writes. These files hold commented examples of the same
// lists, and the save must keep them.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupInstructionsTemplate(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	configPath, localPath := browserSetupSeedA(t, repo)
	comments := map[string][]string{
		configPath: browserCommentLines(browserReadFile(t, configPath)),
		localPath:  browserCommentLines(browserReadFile(t, localPath)),
	}
	base, page := browserLaunch(t, chrome, []string{repo})
	browserInsOpen(page, base)
	for _, add := range []struct{ key, file string }{{"pr", "team"}, {"ship", "project"}, {"harden", "project"}} {
		row := `.setup-ins-row[data-ins-key="` + add.key + `"]`
		if add.key != "pr" {
			browserInsClick(page, row+" > .setup-ins-head")
		}
		list := row + ` [data-file="` + add.file + `"]`
		browserInsClick(page, list+" .setup-ins-add")
		browserSetupGrSet(page, browserInsEntry(list, 1)+" .setup-ins-text", "First "+add.key+".")
	}
	browserInsSave(page, "Saved 3 changes.")

	lists, err := config.ReadInstructions(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"pr", "ship", "harden"} {
		if len(lists[key]) != 1 || lists[key][0].Text != "First "+key+"." {
			t.Errorf("merged %s list = %+v; want the added entry", key, lists[key])
		}
	}
	for path, before := range comments {
		after := browserCommentLines(browserReadFile(t, path))
		for _, line := range before {
			// The writer turns this placeholder of local.toml into the live header.
			if line != "# [instructions]" && !slices.Contains(after, line) {
				t.Errorf("%s lost the comment line %q", path, line)
			}
		}
	}
}

// TestBrowserE2E_SetupInstructionsHide covers the control that hides the user
// list, the file chips of the lists, and a repo switch with an unsaved list.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupInstructionsHide(t *testing.T) {
	userPath := filepath.Join(t.TempDir(), "local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)
	isolateCacheDir(t)
	chrome := browserPath(t)

	repoA, repoB := t.TempDir(), t.TempDir()
	for _, repo := range []string{repoA, repoB} {
		e2eWriteFile(t, filepath.Join(repo, ".sdlc-v2", "config.toml"), "[[instructions.pr]]\ntext = \"Team one.\"\n")
	}
	localPath := filepath.Join(repoA, ".sdlc-v2", "local.toml")
	e2eWriteFile(t, userPath, "[[instructions.pr]]\ntext = \"User one.\"\n")
	base, page := browserLaunch(t, chrome, []string{repoA, repoB})
	hide := browserInsPrProject + " .setup-ins-hide"

	// counts returns the chip counts and checks that they add up.
	counts := func(when string) browserSetupFileCounts {
		t.Helper()
		c := browserMust[browserSetupFileCounts](page, "the chip counts", browserSetupFileCountsJS)
		if c.Any == 0 || c.sum() != c.Any {
			t.Errorf("chip counts %s = %+v; want the sum %d to equal Any file %d", when, c, c.sum(), c.Any)
		}
		return c
	}

	// Step 1: hide the user list, show it, and hide it again. The empty project
	// list counts as one value of local.toml.
	browserInsOpen(page, base)
	page.click("the chip of repo A", `.setup-bar .chip[title=`+browserJSON(repoA)+`]`)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · 2 User")
	before := counts("before the change")
	browserInsWaitText(page, hide, "Hide my user list here")
	browserInsClick(page, hide)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · User (hidden)")
	browserInsWaitText(page, browserInsPr+" .setup-ins-counts", "Team 1 · Project 0 · User 1 (hidden)")
	browserInsUnsaved(page, "1")
	want := before
	want.Any++
	want.Project++
	if got := counts("with the empty project list"); got != want {
		t.Errorf("chip counts = %+v; want %+v", got, want)
	}
	browserInsWaitText(page, hide, "Show my user list here")
	browserInsClick(page, hide)
	browserInsUnsaved(page, "")
	browserInsClick(page, hide)

	// Step 2: a switch to repo B and back keeps the unsaved list.
	page.click("the chip of repo B", `.setup-bar .chip[title=`+browserJSON(repoB)+`]`)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · 2 User")
	browserInsUnsaved(page, "")
	page.click("the chip of repo A", `.setup-bar .chip[title=`+browserJSON(repoA)+`]`)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · User (hidden)")
	browserInsUnsaved(page, "1")

	// Step 3: the save writes pr = []. A run in this repo then has no user entry.
	browserInsSave(page, "Saved 1 change.")
	browserInsWant(t, localPath, []string{})
	lists, err := config.ReadInstructions(repoA)
	if err != nil || len(lists["pr"]) != 1 || lists["pr"][0].Text != "Team one." {
		t.Errorf("merged pr list = %+v, %v; want the team entry only", lists["pr"], err)
	}

	// Step 4: each file chip shows the rows with a list in its file. Default shows
	// the keys with no list.
	shown := `Array.prototype.filter.call(document.querySelectorAll('[data-ins-key]'), function (n) {
		return !n.closest('[hidden]');
	}).map(function (n) { return n.getAttribute('data-ins-key'); }).join(',')`
	for _, id := range []string{"config", "project", "user"} {
		page.click("the chip "+id, `.setup-file-chips .chip[data-file="`+id+`"]`)
		page.wait("only the /pr row for "+id, shown+` === 'pr'`)
	}
	page.click("the Default chip", `.setup-file-chips .chip[data-file="default"]`)
	page.wait("the rows with no list", shown+`.split(',').length === `+strconv.Itoa(len(config.InstructionKeys)-1))
	page.click("the Other files chip", `.setup-file-chips .chip[data-file="other"]`)
	page.wait("no instruction card", `!document.querySelector(`+browserJSON(browserSetupIns+":not([hidden])")+`)`)
	page.click("the Any file chip", `.setup-file-chips .chip[data-file="any"]`)

	// Step 5: Show my user list here removes the key.
	browserInsWaitText(page, hide, "Show my user list here")
	browserInsClick(page, hide)
	browserInsWaitText(page, browserInsPrOrder, "Order of work: 1 Team · 2 User")
	browserInsSave(page, "Saved 1 change.")
	browserInsWant(t, localPath, nil)
}

// TestBrowserE2E_SetupInstructionsErrors covers each row of the error table: the
// local checks, a list that changed on disk, a list that the writer cannot save,
// and a file with an error in the state.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_SetupInstructionsErrors(t *testing.T) {
	userPath := filepath.Join(t.TempDir(), "local.toml")
	t.Setenv(config.UserConfigPathEnv, userPath)
	isolateCacheDir(t)
	chrome := browserPath(t)

	repo := t.TempDir()
	configPath := filepath.Join(repo, ".sdlc-v2", "config.toml")
	localPath := filepath.Join(repo, ".sdlc-v2", "local.toml")
	// The write of this inline list would delete the comment in it.
	e2eWriteFile(t, configPath, "[instructions]\npr = [\n  # keep this comment\n  { text = \"Team one.\" },\n]\n")
	e2eWriteFile(t, localPath, "[[instructions.pr]]\ntext = \"Project one.\"\n")
	many := make([]string, config.MaxInstructionsPerKey)
	for i := range many {
		many[i] = strconv.Quote("User " + strconv.Itoa(i+1) + ".")
	}
	e2eWriteFile(t, userPath, "[[instructions.pr]]\ntext = ["+strings.Join(many, ", ")+"]\n")
	base, page := browserLaunch(t, chrome, []string{repo})
	browserInsOpen(page, base)
	disabled := `document.querySelector(` + browserJSON(browserSetupSave) + `).disabled`
	text := browserInsEntry(browserInsPrProject, 1) + " .setup-ins-text"
	listError := func(list string) string { return list + " .setup-ins-error" }

	// Step 1: a text at the limit is valid. The limit counts characters, so an
	// emoji is one. One character more blocks the save.
	browserSetupGrSet(page, text, strings.Repeat("\U0001F600", config.MaxInstructionText))
	browserInsUnsaved(page, "1")
	page.wait("an active save button at the limit", `!`+disabled)
	browserSetupGrSet(page, text, strings.Repeat("a", config.MaxInstructionText+1))
	browserInsWaitText(page, browserInsEntry(browserInsPrProject, 1)+" .setup-f-error",
		"The text has 4001 characters. The maximum is 4000. Shorten it, or split it into two instructions.")
	page.wait("a disabled save button over the limit", disabled)
	browserInsClick(page, browserInsPrProject+" .setup-ins-undo")
	browserInsUnsaved(page, "")

	// Step 2: entry 51 of a list shows the error at the list.
	browserInsClick(page, browserInsPrUser+" .setup-ins-add")
	browserSetupGrSet(page, browserInsEntry(browserInsPrUser, config.MaxInstructionsPerKey+1)+" .setup-ins-text", "One more.")
	browserInsWaitText(page, listError(browserInsPrUser), "The list has 51 instructions. The maximum is 50. Remove some.")
	page.wait("a disabled save button for a long list", disabled)
	browserInsClick(page, browserInsPrHead)
	page.wait("the error mark on the closed row", `document.querySelector(`+browserJSON(browserInsPr+`[data-open="false"]`)+`).classList.contains('has-error')`)
	browserInsClick(page, browserInsPrHead)
	browserInsClick(page, browserInsPrUser+" .setup-ins-undo")

	// Step 3: the project list changes on disk after the page read it. The refused
	// save opens the closed row, shows the message at the list, and keeps the edit.
	browserSetupGrSet(page, text, "My edit.")
	browserInsClick(page, browserInsPrHead)
	page.wait("the closed /pr row", `!document.querySelector(`+browserJSON(browserInsPrOrder)+`)`)
	hand := "[[instructions.pr]]\ntext = \"Hand edit.\"\n"
	e2eWriteFile(t, localPath, hand)
	browserInsSave(page, browserInsRefused)
	browserInsWaitText(page, listError(browserInsPrProject), browserInsChanged)
	if got := browserInsTexts(page, browserInsPrProject); !slices.Equal(got, []string{"My edit."}) {
		t.Errorf("project texts after the refused save = %q; want the edit kept", got)
	}
	browserInsUnsaved(page, "1")
	if got := browserReadFile(t, localPath); got != hand {
		t.Errorf("local.toml changed by a refused save:\n%s", got)
	}

	// Step 4: the writer refuses the team list. The save note names the list, and
	// the page loads the state again.
	page.click("Discard changes", ".setup-savebar .setup-btn")
	browserInsUnsaved(page, "")
	browserInsClick(page, browserInsPrHead)
	browserSetupGrSet(page, browserInsEntry(browserInsPrTeam, 1)+" .setup-ins-text", "Team edit.")
	teamBefore := browserReadFile(t, configPath)
	browserSetupGrReview(page)
	page.wait("the note of the failed list", `document.querySelector(`+browserJSON(browserSetupNote)+`).textContent.indexOf('Not saved: instructions team/pr (') !== -1`)
	browserInsUnsaved(page, "")
	if got := browserInsTexts(page, browserInsPrProject); !slices.Equal(got, []string{"Hand edit."}) {
		t.Errorf("project texts after the reload = %q; want the text on disk", got)
	}
	if got := browserReadFile(t, configPath); got != teamBefore {
		t.Errorf("config.toml changed by a failed write:\n%s", got)
	}

	// Step 5: a user file with an error shows the error in place of its lists.
	e2eWriteFile(t, userPath, "[[instructions.pr]]\ntext = \" \"\n")
	browserInsOpenAfterReload(page)
	browserInsWaitText(page, browserInsPrUser+" .setup-f-error",
		"instructions.pr[1].text: the text is blank. set a non-blank string or a non-empty array of strings.")
	if n := page.count(browserInsPrUser + " button, " + browserInsPrUser + " textarea, " + browserInsPrUser + " input"); n != 0 {
		t.Errorf("controls in the user list with an error = %d; want 0", n)
	}
	if n := page.count(browserInsPrTeam + " .setup-ins-add"); n != 1 {
		t.Errorf("Add buttons of the team list = %d; want 1", n)
	}
}

// browserInsOpenAfterReload reloads the page and opens the /pr row.
func browserInsOpenAfterReload(page *browserPage) {
	page.t.Helper()
	page.do("reload the page", chromedp.Reload())
	page.wait("the closed /pr row after the reload", `(function () {
		var n = document.querySelector(`+browserJSON(browserInsPrHead)+`);
		return !!n && n.getAttribute('aria-expanded') === 'false';
	})()`)
	browserInsClick(page, browserInsPrHead)
}

// TestBrowserE2E_DetailLoad drives the real page against the slim snapshot of
// browserCollector and the two detail routes, in a temp repo with a completed
// harden ship run, the evidence of its session, and one History row.
//
// Steps:
//  1. hidden-pause: a hidden page closes its event stream (ui.source is null).
//  2. visible-reopen: a visible page opens a new stream and reaches the
//     snapshot light.
//  3. run-detail-load: the completed run starts collapsed and loads nothing;
//     a click on its head loads the run detail and the harden tile shows the
//     rationale.
//  4. failed-run-load: a failed run with a harden step starts expanded; the
//     reloaded page shows its harden tile with no click, and does not load the
//     collapsed run.
//  5. hash-link: a page that opens at the hash of a run, with the History tab
//     saved, shows the Pipelines tab and the block of the run.
//  6. session-detail-load: the session tile of the run loads the timeline
//     when it opens.
//  7. select-draws-hidden-panel: a History row written while the Pipelines tab
//     is active is not in the History panel tab until the tab is selected.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_DetailLoad(t *testing.T) {
	isolateCacheDir(t)
	chrome := browserPath(t)

	now := time.Now().UTC()
	repo := t.TempDir()
	browserSeedHardenShip(t, repo, now)
	browserFinishShip(t, repo, browserHardenBranch, now.Add(-9*time.Minute))
	browserSeedSessionEvidence(t, repo, browserHardenSession, now)
	browserWriteRuns(t, repo, []history.RunRecord{
		{Timestamp: browserTS(now.Add(-50 * time.Minute)), Skill: "commit", Branch: browserSeedHistoryBranch, Outcome: "success", DurationMs: 30000},
	})
	base, page := browserLaunch(t, chrome, []string{repo})

	// The slim snapshot must hold the run without its harden detail and the
	// session without its timeline, else the page steps below prove nothing.
	snapRepo, ok := browserRepoOf(t, base, repo)
	if !ok {
		t.Fatalf("the snapshot has no repo %s", repo)
	}
	hardenRun, ok := browserPipelineOn(snapRepo, browserHardenBranch)
	if !ok {
		t.Fatalf("the snapshot has no run for branch %q", browserHardenBranch)
	}
	browserCheckSlimHarden(t, hardenRun, tools.PipelineCompleted)
	var session *tools.DashboardSession
	for i := range snapRepo.Sessions {
		if snapRepo.Sessions[i].ID == browserHardenSession {
			session = &snapRepo.Sessions[i]
		}
	}
	if session == nil || session.Counts.Commands != 2 || session.Counts.Prompts != 1 || len(session.Timeline) != 0 {
		t.Fatalf("snapshot session %q = %+v; want 2 commands, 1 prompt and no timeline", browserHardenSession, session)
	}

	const snapshotLight = `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`
	hardenBlock := browserBlock(hardenRun.ID)
	// blockCollapsed is a script that is true when the block exists and its
	// collapsed class equals collapsed.
	blockCollapsed := func(block string, collapsed bool) string {
		return `(function () {
			var b = document.querySelector(` + browserJSON(block) + `);
			return !!b && b.classList.contains('collapsed') === ` + strconv.FormatBool(collapsed) + `;
		})()`
	}
	// hardenWhys is a script for the rationale texts in the harden tile of the block.
	hardenWhys := func(block string) string {
		return `(function () {
			var tile = document.querySelector(` + browserJSON(block+` details[data-section="harden"]`) + `);
			return tile ? Array.prototype.map.call(tile.querySelectorAll('.hd-why'), function (n) { return n.textContent; }) : [];
		})()`
	}
	// runDetailIDs returns the run ids in the run detail cache of the page, as JSON.
	runDetailIDs := func() string {
		return browserMust[string](page, "the ids in the run detail cache", `JSON.stringify(Array.from(ui.runDetail.keys()).map(function (k) { return k.split('|')[1]; }))`)
	}

	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", snapshotLight)
	page.click("the Pipelines tab", "#tab-pipelines")
	page.wait("the harden run to start collapsed", blockCollapsed(hardenBlock, true))

	// Step 1: a hidden page closes its stream.
	t.Log("step hidden-pause")
	page.setVisibility("hidden")
	page.wait("the page to close its event stream", `ui.source === null && document.getElementById('conn').getAttribute('data-state') === 'paused'`)

	// Step 2: a visible page opens a new stream. The light is paused until the
	// new stream sends its first snapshot.
	t.Log("step visible-reopen")
	page.setVisibility("visible")
	page.wait("the light to reach snapshot on a new stream", `ui.source !== null && `+snapshotLight)

	// Step 3: the detail of a completed run loads when its block opens.
	t.Log("step run-detail-load")
	if n := browserMust[int](page, "the size of the run detail cache", `ui.runDetail.size`); n != 0 {
		t.Fatalf("run detail loads before the click = %d; want 0, the run is collapsed", n)
	}
	if browserMust[bool](page, "the harden tile before the click", hardenWhys(hardenBlock)+`.indexOf(`+browserJSON(browserHardenRationale)+`) !== -1`) {
		t.Fatalf("the harden tile holds %q before the click; want it only after the detail load", browserHardenRationale)
	}
	page.click("the head of the harden run", hardenBlock+" .fold-btn")
	page.wait("the harden tile body to hold the rationale", hardenWhys(hardenBlock)+`.indexOf(`+browserJSON(browserHardenRationale)+`) !== -1`)
	if got, want := runDetailIDs(), browserJSON([]string{hardenRun.ID}); got != want {
		t.Errorf("run detail loads = %s; want %s, one load of the opened run", got, want)
	}

	// Step 4: a failed run starts expanded and loads its detail with no click.
	// The completed run is collapsed after the reload, so it loads nothing.
	t.Log("step failed-run-load")
	failedState := browserSeedFailedShip(t, repo, now)
	var failedRun tools.DashboardPipeline
	browserWaitFor(t, "the failed run in the snapshot", func() bool {
		r, ok := browserRepoOf(t, base, repo)
		if !ok {
			return false
		}
		failedRun, ok = browserPipelineOn(r, browserFailedBranch)
		return ok
	})
	browserCheckSlimHarden(t, failedRun, tools.PipelineFailed)
	failedBlock := browserBlock(failedRun.ID)
	page.do("reload the dashboard", chromedp.Reload())
	page.wait("the first snapshot", snapshotLight)
	page.wait("the failed run to start expanded", blockCollapsed(failedBlock, false))
	page.wait("the harden tile body to hold the rationale of the failed run", hardenWhys(failedBlock)+`.indexOf(`+browserJSON(browserFailedRationale)+`) !== -1`)
	if browserMust[bool](page, "the harden tile of the failed run", hardenWhys(failedBlock)+`.indexOf(`+browserJSON(browserHardenRationale)+`) !== -1`) {
		t.Errorf("the harden tile of the failed run holds %q; want only its own rationale", browserHardenRationale)
	}
	if got, want := runDetailIDs(), browserJSON([]string{failedRun.ID}); got != want {
		t.Errorf("run detail loads after the reload = %s; want %s, the failed run only", got, want)
	}

	// Step 5: the hash of a run wins over the saved tab. A failed run always
	// sorts above a completed run, and its detail loads after the first draw,
	// so it would push the block of the hash target down after the page
	// scrolled to it. The test removes the failed run first, so the block of the
	// harden run is the only block when the page scrolls to it.
	t.Log("step hash-link")
	if err := os.Remove(failedState); err != nil {
		t.Fatal(err)
	}
	browserWaitFor(t, "the failed run to leave the snapshot", func() bool {
		r, ok := browserRepoOf(t, base, repo)
		if !ok {
			return false
		}
		_, found := browserPipelineOn(r, browserFailedBranch)
		return !found
	})
	page.click("the History tab", "#tab-history")
	page.wait("the History tab to be saved", `window.sdlcView.loadTab(window.localStorage) === 'history'`)
	// A change of the hash alone is not a new page load, so the page leaves first.
	page.do("leave the dashboard", chromedp.Navigate("about:blank"))
	page.do("open the dashboard at the hash of the harden run", chromedp.Navigate(base+"/#"+hardenRun.ID))
	page.wait("the Pipelines tab and the block of the harden run in view", `(function () {
		var block = document.querySelector(`+browserJSON(hardenBlock)+`);
		if (!block || document.getElementById('tab-pipelines').getAttribute('aria-selected') !== 'true') return false;
		var stage = document.querySelector('.stage').getBoundingClientRect();
		var box = block.getBoundingClientRect();
		return box.height > 0 && box.top < stage.bottom && box.bottom > stage.top;
	})()`)

	// Step 6: the timeline of a session loads when its tile opens.
	t.Log("step session-detail-load")
	sessionTile := hardenBlock + ` details[data-section="session"]`
	const sessionLoaded = `ui.sessionDetail.size`
	page.click("the head of the harden run", hardenBlock+" .fold-btn")
	page.wait("the session tile of the harden run, closed", `(function () {
		var tile = document.querySelector(`+browserJSON(sessionTile)+`);
		return !!tile && !tile.open;
	})()`)
	if n := browserMust[int](page, "the size of the session detail cache", sessionLoaded); n != 0 {
		t.Fatalf("session detail loads before the tile opens = %d; want 0", n)
	}
	if n := page.count(sessionTile + " .timeline-row"); n != 0 {
		t.Fatalf("timeline rows before the tile opens = %d; want 0", n)
	}
	page.click("the session tile", sessionTile+" > summary")
	page.wait("the first timeline row", `document.querySelectorAll(`+browserJSON(sessionTile+" .timeline-row")+`).length >= 1`)
	var rows []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	raw := browserMust[string](page, "read the timeline rows", `JSON.stringify(Array.prototype.map.call(document.querySelectorAll(`+browserJSON(sessionTile+" .timeline-row")+`), function (r) {
		return { kind: r.querySelector('.t-kind').textContent, text: r.querySelector('.t-text').textContent };
	}))`)
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("decode the timeline rows %q: %v", raw, err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.Kind+": "+r.Text)
	}
	if want := []string{"command: " + browserNewCommand, "prompt: " + browserPromptText, "command: " + browserOldCommand}; !slices.Equal(got, want) {
		t.Errorf("timeline rows = %q; want %q, the newest first", got, want)
	}

	// Step 7: the History panel tab is drawn when it is selected. The first
	// part draws it once, so it holds a stale list while the Pipelines tab is
	// active.
	t.Log("step select-draws-hidden-panel")
	histRow := func(branch string) string {
		return `#panel-history input[data-hist-pick*=` + browserJSON(branch) + `]`
	}
	page.click("the History tab", "#tab-history")
	page.wait("the seed row in the History panel tab", `document.querySelectorAll(`+browserJSON(histRow(browserSeedHistoryBranch))+`).length === 1`)
	page.click("the Pipelines tab", "#tab-pipelines")
	page.wait("the Pipelines tab to be selected", `document.getElementById('tab-pipelines').getAttribute('aria-selected') === 'true'`)
	browserWriteRuns(t, repo, append(browserRunRows(t, repo), history.RunRecord{
		Timestamp: browserTS(time.Now()), Skill: "ship", Branch: browserLateBranch, Outcome: "success", DurationMs: 60000,
	}))
	page.wait("the new row in the last snapshot of the page", `ui.lastSnapshot.repos.some(function (r) {
		return (r.history || []).some(function (h) { return h.branch === `+browserJSON(browserLateBranch)+`; });
	})`)
	// Two poll intervals: more snapshots arrive while the History panel tab is hidden.
	time.Sleep(2 * browserSnapshotEvery)
	if n := page.count(histRow(browserLateBranch)); n != 0 {
		t.Fatalf("rows of %q in the hidden History panel tab = %d; want 0, a snapshot draws only the active panel tab", browserLateBranch, n)
	}
	page.click("the History tab", "#tab-history")
	page.wait("the new row in the History panel tab", `document.querySelectorAll(`+browserJSON(histRow(browserLateBranch))+`).length === 1`)
}

// browserNarrowThread is the T3 thread id of run A of TestBrowserE2E_Narrow.
const browserNarrowThread = "t3-narrow-a"

// browserNarrowWidth is the window width of TestBrowserE2E_Narrow.
const browserNarrowWidth = 600

// browserWideWidth is the second window of TestBrowserE2E_Narrow: the first width
// above the 1240 px breakpoint of the tab row, where the tabs share the header row.
const browserWideWidth = 1250

// browserHeaderSelectors are the header controls that must stay inside the window.
var browserHeaderSelectors = []string{"#tab-pipelines", "#tab-activity", "#tab-history", "#tab-preplans", "#tab-research", "#tab-stats", "#tab-setup", ".conn", "#clear-btn", "#stop-btn"}

// browserCheckHeaderBoxes fails the test for each header control that is missing, has
// no height, or ends right of the window of the page.
func browserCheckHeaderBoxes(t *testing.T, page *browserPage, width int) {
	t.Helper()
	for _, sel := range browserHeaderSelectors {
		bad := browserMust[string](page, "the box of "+sel, `(function () {
			var n = document.querySelector(`+browserJSON(sel)+`);
			if (!n) return 'missing';
			var r = n.getBoundingClientRect();
			if (r.height <= 0) return 'height ' + r.height;
			return r.right <= window.innerWidth ? '' : 'right ' + r.right + ' > innerWidth ' + window.innerWidth;
		})()`)
		if bad != "" {
			t.Errorf("%s at %d px: %s", sel, width, bad)
		}
	}
}

// TestBrowserE2E_Narrow opens the dashboard in a 600 px window. Each of the seven
// tabs must not scroll sideways, and the header controls must stay inside the
// window. A thread filter in the hash must show run A only. A second window of
// 1250 px, above the breakpoint of the tab row, checks the header controls again.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_Narrow(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	root := t.TempDir()
	browserSetupSeedA(t, root)
	now := time.Now().UTC()
	// Long branch names and many columns make the History table as wide as it gets.
	browserWriteRuns(t, root, []history.RunRecord{
		{Timestamp: browserTS(now.Add(-60 * time.Minute)), Skill: "ship", Branch: browserBranch, Outcome: "success", DurationMs: 1200000},
		{Timestamp: browserTS(now.Add(-50 * time.Minute)), Skill: "commit", Branch: "fix/a-very-long-branch-name-for-the-narrow-window", Outcome: "failure", DurationMs: 30000},
	})
	// Run A has the thread, run B has none.
	t.Setenv(t3.EnvThreadID, browserNarrowThread)
	shipA := browserSeedShip(t, root, now)
	t.Setenv(t3.EnvThreadID, "")
	pathB := browserSeedFailedShip(t, root, now)
	idA := strings.TrimSuffix(filepath.Base(shipA.st.Path), ".json")
	idB := strings.TrimSuffix(filepath.Base(pathB), ".json")

	base, page := browserLaunchSize(t, chrome, []string{root}, browserNarrowWidth, 900)
	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
	if w := browserMust[int](page, "the window width", `window.innerWidth`); w > 700 {
		t.Fatalf("window.innerWidth = %d; want a narrow window of about %d", w, browserNarrowWidth)
	}

	// Each tab: the page does not scroll sideways.
	panelContent := map[string]string{
		"pipelines": `#feed > [data-id]`,
		"activity":  `#panel-activity .list-panel`,
		"history":   `#panel-history .hist tbody tr`,
		"preplans":  `#panel-preplans > *`,
		"research":  `#panel-research > *`,
		"stats":     `#panel-stats > *`,
		"setup":     browserSetupForm,
	}
	for _, tab := range []string{"pipelines", "activity", "history", "preplans", "research", "stats", "setup"} {
		page.click("the "+tab+" tab", "#tab-"+tab)
		page.wait("the "+tab+" tab to be selected", `document.getElementById('tab-`+tab+`').getAttribute('aria-selected') === 'true'`)
		page.wait("content in the "+tab+" tab", `document.querySelectorAll(`+browserJSON(panelContent[tab])+`).length > 0`)
		over := browserMust[string](page, "the width of the "+tab+" tab", `(function () {
			var de = document.documentElement;
			return de.scrollWidth <= window.innerWidth ? '' : 'scrollWidth ' + de.scrollWidth + ' > innerWidth ' + window.innerWidth;
		})()`)
		if over != "" {
			t.Errorf("the %s tab scrolls sideways at %d px: %s", tab, browserNarrowWidth, over)
		}
	}

	// The header controls stay inside the window and have a size.
	browserCheckHeaderBoxes(t, page, browserNarrowWidth)

	// The thread filter shows run A only.
	page.do("open the thread filter", chromedp.Navigate(base+"/#pipelines?thread="+browserNarrowThread))
	page.wait("run A", `document.querySelectorAll(`+browserJSON(browserBlock(idA))+`).length === 1`)
	page.wait("the thread filter to hide run B", `document.querySelectorAll(`+browserJSON(browserBlock(idB))+`).length === 0`)

	// Above the breakpoint the tabs share the header row with the other controls.
	t.Run("wide", func(t *testing.T) {
		base, page := browserLaunchSize(t, chrome, []string{root}, browserWideWidth, 900)
		page.do("open the dashboard", chromedp.Navigate(base+"/"))
		page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
		if w := browserMust[int](page, "the window width", `window.innerWidth`); w < browserWideWidth-50 {
			t.Fatalf("window.innerWidth = %d; want a window of about %d", w, browserWideWidth)
		}
		browserCheckHeaderBoxes(t, page, browserWideWidth)
	})
}

// browserStateThread returns the t3ThreadId of a state file, or "" when it has none.
func browserStateThread(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the state file %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse the state file %s: %v", path, err)
	}
	id, _ := doc["t3ThreadId"].(string)
	return id
}

// browserVerticalWidth is the window width of TestBrowserE2E_Vertical: the width of
// the T3 Code right panel.
const browserVerticalWidth = 400

// browserOverflowJS returns an empty string when no visible element of the active tab ends right
// of the window. The tab bar sits outside .stage and scrolls by design. An element
// inside a box that clips or scrolls sideways is skipped, because the box shows it.
const browserOverflowJS = `(function () {
	var stage = document.querySelector('.stage');
	var nodes = stage.querySelectorAll('*');
	for (var i = 0; i < nodes.length; i++) {
		var n = nodes[i];
		var r = n.getBoundingClientRect();
		if (r.width <= 0 || r.height <= 0 || r.right <= window.innerWidth + 0.5) continue;
		var clipped = false;
		for (var p = n.parentElement; p && p !== stage; p = p.parentElement) {
			var ox = getComputedStyle(p).overflowX;
			if (ox === 'auto' || ox === 'scroll' || ox === 'hidden') { clipped = true; break; }
		}
		if (clipped) continue;
		return n.tagName.toLowerCase() + '.' + n.className + ' right ' + r.right + ' > innerWidth ' + window.innerWidth;
	}
	return '';
})()`

// browserCardsJS returns an empty string when each row of the table in sel is a card: each cell is
// a block, each cell with a data-label shows that text before it, and each cell is on
// its own line. It returns 'no rows' when the table has no row.
const browserCardsJS = `(function (sel) {
	var rows = document.querySelectorAll(sel + ' tbody tr');
	if (rows.length === 0) return 'no rows';
	for (var i = 0; i < rows.length; i++) {
		var cells = rows[i].children;
		var bottom = -Infinity;
		for (var j = 0; j < cells.length; j++) {
			var td = cells[j];
			var cs = getComputedStyle(td);
			if (cs.display !== 'block') return 'row ' + i + ' cell ' + j + ' display ' + cs.display;
			var label = td.getAttribute('data-label');
			var text = td.className === 'h-pick' || td.className === 'pp-act' ? null : label;
			if (text !== null && !label) return 'row ' + i + ' cell ' + j + ' has no data-label';
			if (label && getComputedStyle(td, '::before').content !== '"' + label + '"') {
				return 'row ' + i + ' cell ' + j + ' before text ' + getComputedStyle(td, '::before').content + ' want ' + label;
			}
			var box = td.getBoundingClientRect();
			if (box.top < bottom - 1) return 'row ' + i + ' cell ' + j + ' starts at ' + box.top + ' above the cell before, which ends at ' + bottom;
			bottom = box.bottom;
		}
	}
	return '';
})`

// TestBrowserE2E_Vertical opens the dashboard in a 400 px window, the width of the
// T3 Code right panel. Each tab and each station of run A must not reach right of
// the window. The History rows must be cards. The Setup labels must sit above their
// inputs. The hash of run A with its thread must show run A only.
//
// With no Chrome the test fails when CI is set, else it skips.
func TestBrowserE2E_Vertical(t *testing.T) {
	t.Setenv(config.UserConfigPathEnv, filepath.Join(t.TempDir(), "local.toml"))
	isolateCacheDir(t)
	chrome := browserPath(t)

	root := t.TempDir()
	browserSetupSeedA(t, root)
	now := time.Now().UTC()
	browserWriteRuns(t, root, []history.RunRecord{
		{Timestamp: browserTS(now.Add(-60 * time.Minute)), Skill: "ship", Branch: browserBranch, Outcome: "success", DurationMs: 1200000},
		{Timestamp: browserTS(now.Add(-50 * time.Minute)), Skill: "commit", Branch: "fix/a-very-long-branch-name-for-the-narrow-window", Outcome: "failure", DurationMs: 30000},
	})

	// Call 1: run A has the thread.
	t.Setenv(t3.EnvThreadID, browserNarrowThread)
	shipA := browserSeedShip(t, root, now)
	if got := browserStateThread(t, shipA.st.Path); got != browserNarrowThread {
		t.Fatalf("t3ThreadId in the state file of run A = %q; want %q", got, browserNarrowThread)
	}
	// Call 2: run B has none.
	t.Setenv(t3.EnvThreadID, "")
	pathB := browserSeedFailedShip(t, root, now)
	if got := browserStateThread(t, pathB); got != "" {
		t.Fatalf("t3ThreadId in the state file of run B = %q; want none", got)
	}
	idA := strings.TrimSuffix(filepath.Base(shipA.st.Path), ".json")
	idB := strings.TrimSuffix(filepath.Base(pathB), ".json")

	// Call 3.
	base, page := browserLaunchSize(t, chrome, []string{root}, browserVerticalWidth, 900)
	// Chrome does not open a window narrower than 500 px, so the viewport is set.
	page.do("set the viewport to the panel size", chromedp.EmulateViewport(browserVerticalWidth, 900))
	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
	if w := browserMust[int](page, "the window width", `window.innerWidth`); w != browserVerticalWidth {
		t.Fatalf("window.innerWidth = %d; want %d", w, browserVerticalWidth)
	}

	// Call 4: the hash of run A with its thread shows run A and hides run B.
	page.do("leave the dashboard", chromedp.Navigate("about:blank"))
	page.do("open the hash of run A with its thread", chromedp.Navigate(base+"/#"+idA+"?thread="+browserNarrowThread))
	page.wait("run A", `document.querySelectorAll(`+browserJSON(browserBlock(idA))+`).length === 1`)
	page.wait("the thread filter to hide run B", `document.querySelectorAll(`+browserJSON(browserBlock(idB))+`).length === 0`)
	page.wait("the block of run A in view", `(function () {
		var block = document.querySelector(`+browserJSON(browserBlock(idA))+`);
		var stage = document.querySelector('.stage').getBoundingClientRect();
		var box = block.getBoundingClientRect();
		return box.height > 0 && box.top < stage.bottom && box.bottom > stage.top;
	})()`)

	// Call 5: each station of run A stays inside the window.
	stations := page.count(browserBlock(idA) + " .station")
	if stations == 0 {
		t.Fatalf("stations in the block of run A = 0; want at least 1")
	}
	for n := range stations {
		t.Run(fmt.Sprintf("station %d", n), func(t *testing.T) {
			page.do("open the hash of the station", chromedp.Navigate("about:blank"))
			page.do("open the station", chromedp.Navigate(base+"/#"+idA+"/"+strconv.Itoa(n)))
			page.wait("the station to be selected", `document.querySelectorAll(`+browserJSON(browserBlock(idA)+` .station.selected`)+`).length === 1`)
			if over := browserMust[string](page, "the right edge of the station", browserOverflowJS); over != "" {
				t.Errorf("station %d at %d px: %s", n, browserVerticalWidth, over)
			}
		})
	}

	// Call 6: each tab does not scroll sideways, and the History rows are cards.
	panelContent := map[string]string{
		"pipelines": `#feed > [data-id]`,
		"activity":  `#panel-activity .list-panel`,
		"history":   `#panel-history .hist tbody tr`,
		"preplans":  `#panel-preplans > *`,
		"research":  `#panel-research > *`,
		"stats":     `#panel-stats > *`,
		"setup":     browserSetupForm,
	}
	for _, tab := range []string{"pipelines", "activity", "history", "preplans", "research", "stats", "setup"} {
		t.Run("tab "+tab, func(t *testing.T) {
			page.click("the "+tab+" tab", "#tab-"+tab)
			page.wait("the "+tab+" tab to be selected", `document.getElementById('tab-`+tab+`').getAttribute('aria-selected') === 'true'`)
			page.wait("content in the "+tab+" tab", `document.querySelectorAll(`+browserJSON(panelContent[tab])+`).length > 0`)
			over := browserMust[string](page, "the width of the "+tab+" tab", `(function () {
				var de = document.documentElement;
				return de.scrollWidth <= window.innerWidth ? '' : 'scrollWidth ' + de.scrollWidth + ' > innerWidth ' + window.innerWidth;
			})()`)
			if over != "" {
				t.Errorf("the %s tab scrolls sideways at %d px: %s", tab, browserVerticalWidth, over)
			}
			if over := browserMust[string](page, "the right edges of the "+tab+" tab", browserOverflowJS); over != "" {
				t.Errorf("the %s tab at %d px: %s", tab, browserVerticalWidth, over)
			}
			switch tab {
			case "history":
				if bad := browserMust[string](page, "the History cards", browserCardsJS+`('#panel-history .hist')`); bad != "" {
					t.Errorf("History rows at %d px are not cards: %s", browserVerticalWidth, bad)
				}
			case "preplans":
				// The seed may have no Preplans row. A row, if any, is a card too.
				if bad := browserMust[string](page, "the Preplans cards", browserCardsJS+`('#panel-preplans .hist.pp')`); bad != "" && bad != "no rows" {
					t.Errorf("Preplans rows at %d px are not cards: %s", browserVerticalWidth, bad)
				}
			case "setup":
				// Each field label is above its input.
				bad := browserMust[string](page, "the Setup label and input", `(function () {
					var label = document.querySelector('`+browserSetupField+`-label');
					var input = document.querySelector('`+browserSetupField+`');
					if (!label || !input) return 'missing label or input';
					var l = label.getBoundingClientRect();
					var i = input.getBoundingClientRect();
					return l.bottom <= i.top + 1 ? '' : 'label bottom ' + l.bottom + ' > input top ' + i.top;
				})()`)
				if bad != "" {
					t.Errorf("Setup field at %d px: %s", browserVerticalWidth, bad)
				}
			}
		})
	}
}

// TestBrowserE2E_VerticalRules reads the CSS files and checks that the 640 px block
// holds each rule of the vertical layout. The seed of the browser test does not draw
// every row kind, so this check covers the rows that the browser does not reach.
// Each row of the table is a subtest.
func TestBrowserE2E_VerticalRules(t *testing.T) {
	block := func(t *testing.T, file string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("static", file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		css := string(raw)
		const open = "@media (max-width: 640px) {"
		start := strings.Index(css, open)
		if start < 0 {
			t.Fatalf("%s has no %q block", file, open)
		}
		depth := 0
		for i := start + len(open) - 1; i < len(css); i++ {
			switch css[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return strings.Join(strings.Fields(css[start+len(open):i]), " ")
				}
			}
		}
		t.Fatalf("%s: the %q block has no closing brace", file, open)
		return ""
	}

	tests := []struct {
		name string
		file string
		rule string
	}{
		{"dim-cols columns", "app.css", ".dim-cols { grid-template-columns: 8px minmax(0, 1fr); }"},
		{"dim-cols third cell on a new row", "app.css", ".dim-cols > :nth-child(n+3) { grid-column: 2; }"},
		{"round-row", "app.css", ".round-row { grid-template-columns: minmax(0, 1fr); }"},
		{"fix-row", "app.css", ".fix-row { grid-template-columns: 8px minmax(0, 1fr); }"},
		{"timeline-row", "app.css", ".timeline-row { grid-template-columns: minmax(0, 1fr); }"},
		{"hd-edit", "app.css", ".hd-edit { grid-template-columns: minmax(0, 1fr); }"},
		{"hd-funnel-row", "app.css", ".hd-funnel-row { grid-template-columns: minmax(0, 1fr) 28px; }"},
		{"hist blocks (History and Preplans, the same class)", "app.css", ".hist, .hist tbody, .hist tr, .hist td { display: block; }"},
		{"hist head hidden", "app.css", ".hist thead { display: none; }"},
		{"hist card row", "app.css", ".hist tr { padding: 10px 0; border-bottom: 1px solid rgba(148,178,196,0.08); }"},
		{"hist card cell", "app.css", ".hist td { padding: 2px 0; }"},
		{"hist data-label", "app.css", ".hist td::before { content: attr(data-label); display: inline-block; min-width: 72px; color: var(--rail); }"},
		{"pipe-head wraps", "app.css", ".pipe-head { flex-wrap: wrap; row-gap: 6px; }"},
		{"pipe-side on its own row", "app.css", ".pipe-side { flex: 1 0 100%; margin-left: 0; flex-wrap: wrap; row-gap: 6px; }"},
		{"setup-bar pulls out by the stage padding", "setup.css", ".setup-bar { margin-left: -12px; margin-right: -12px; padding-left: 12px; padding-right: 12px; }"},
		{"setup-search and number input", "setup.css", `.setup-search, input.setup-input[type="number"] { width: 100%; }`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := block(t, tc.file)
			if !strings.Contains(got, tc.rule) {
				t.Errorf("the 640 px block of %s lacks the rule\n  %s\nblock: %s", tc.file, tc.rule, got)
			}
		})
	}
}

// The Activity tab item tests (Tasks 25 and 26). Each one seeds item files in a
// temp repo, drives the page, and reads the item files from disk.

// browserSeedItem stores one item file with items.Create and returns the item
// with its id. The file name holds a random part, so two items of one second
// have two names.
func browserSeedItem(t *testing.T, root string, in items.Item) items.Item {
	t.Helper()
	got, err := items.Create(root, in, time.Now().UTC())
	if err != nil {
		t.Fatalf("seed item %q: %v", in.Key, err)
	}
	if !got.New {
		t.Fatalf("seed item %q: Create stored no new file", in.Key)
	}
	return got.Item
}

// browserItemFiles returns the content of each file of the item directory of
// root, by file name.
func browserItemFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	dir := items.Dir(root)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// browserItemFile returns the path of the file of item id in root.
func browserItemFile(root, id string) string {
	return filepath.Join(items.Dir(root), id+".md")
}

// browserItemsPage serves root, opens the dashboard and shows the Activity tab
// with at least rows item rows (deferred and learning rows together).
func browserItemsPage(t *testing.T, root string, rows int) (string, *browserPage) {
	t.Helper()
	isolateCacheDir(t)
	chrome := browserPath(t)
	base, page := browserLaunch(t, chrome, []string{root})
	page.do("open the dashboard", chromedp.Navigate(base+"/"))
	page.wait("the first snapshot", `document.getElementById('conn').getAttribute('data-state') === 'snapshot'`)
	page.click("the Activity tab", browserSelActivityTab)
	page.wait("the item rows", `document.querySelectorAll('[data-item-pick]').length >= `+strconv.Itoa(rows))
	return base, page
}

// browserSetValue sets the value of the field sel and sends the event, as a
// user input does. SetValue of chromedp fires no input or change event.
func browserSetValue(page *browserPage, what, sel, value, event string) {
	page.t.Helper()
	got := browserMust[string](page, what, `(function () {
		var node = document.querySelector(`+browserJSON(sel)+`);
		node.value = `+browserJSON(value)+`;
		node.dispatchEvent(new Event(`+browserJSON(event)+`, { bubbles: true }));
		return node.value;
	})()`)
	if got != value {
		page.t.Fatalf("%s: the field holds %q; want %q", what, got, value)
	}
}

// browserOpenItem opens the detail viewer of the deferred item id and waits
// until the editor shows its text.
func browserOpenItem(page *browserPage, id, body string) {
	page.t.Helper()
	page.click("the row of item "+id, `[data-detail=`+browserJSON("deferred:"+id)+`]`)
	page.wait("the editor to show the text of the file", `(function () {
		var field = document.querySelector('#detail-dialog .edit-field');
		return !!field && !field.hidden && field.value === `+browserJSON(body)+`;
	})()`)
}

const (
	browserSelEditField    = "#detail-dialog .edit-field"
	browserSelEditPriority = "#detail-dialog .edit-priority"
	browserSelEditSave     = "#detail-dialog .edit-save"
	browserSelEditMessage  = "#detail-dialog .edit-message"
	browserSelEditTheirs   = "#detail-dialog .edit-theirs-text"
)

// TestBrowser_ActivityDeleteSelected filters the deferred items by severity,
// selects all shown rows, and deletes them. The files of the shown items are
// gone. The files of the other items stay with their bytes.
func TestBrowser_ActivityDeleteSelected(t *testing.T) {
	root := t.TempDir()
	seed := func(key, priority, severity string) items.Item {
		return browserSeedItem(t, root, items.Item{
			Kind: items.KindDeferred, Key: key, Priority: priority, Severity: severity,
			Source: "review", Body: "Text of " + key,
		})
	}
	shownA := seed("sev-high-a", history.PriorityHigh, "high")
	shownB := seed("sev-high-b", history.PriorityMedium, "high")
	keptC := seed("sev-low-c", history.PriorityLow, "low")
	keptD := seed("sev-low-d", history.PriorityHigh, "low")
	learning := browserSeedItem(t, root, items.Item{Kind: items.KindLearning, Key: "kept-learning", Body: "A learning stays."})
	before := browserItemFiles(t, root)

	_, page := browserItemsPage(t, root, 5)
	page.click("the severity chip high", `button[data-act-severity="high"]`)
	page.wait("two deferred rows", `document.querySelectorAll('[data-detail^="deferred:"]').length === 2`)
	page.click("select all shown", `input[data-item-pick-all="deferred"]`)
	page.wait("two rows selected", `(function () {
		var del = document.querySelector('button[data-item-delete="deferred"]');
		return !del.disabled && del.closest('.list-panel').querySelector('.act-picked').textContent === '2 selected';
	})()`)
	page.listenClose("confirm-dialog")
	page.click("Delete selected", `button[data-item-delete="deferred"]`)
	page.wait("the confirm question", `document.getElementById('confirm-dialog').open`)
	page.click("Confirm", "#confirm-ok")
	page.waitClosed("confirm-dialog")

	page.waitFor("the two shown items to be gone", func() bool {
		_, errA := os.Stat(browserItemFile(root, shownA.ID))
		_, errB := os.Stat(browserItemFile(root, shownB.ID))
		return errors.Is(errA, os.ErrNotExist) && errors.Is(errB, os.ErrNotExist)
	})
	after := browserItemFiles(t, root)
	for _, kept := range []items.Item{keptC, keptD, learning} {
		name := kept.ID + ".md"
		if after[name] == "" || after[name] != before[name] {
			t.Errorf("file %s changed or is gone; it must stay as it was", name)
		}
	}
	if len(after) != 3 {
		t.Errorf("item files after the delete = %d; want 3 (the two low items and the learning)", len(after))
	}
}

// TestBrowser_ActivityEditItem opens a deferred item, changes its text and
// priority, and saves. The file holds both new values and every other field as
// it was.
func TestBrowser_ActivityEditItem(t *testing.T) {
	root := t.TempDir()
	orig := browserSeedItem(t, root, items.Item{
		Kind: items.KindDeferred, Key: "edit-me", Priority: history.PriorityHigh, Severity: "medium",
		Source: "review", File: "internal/api/handler.go", Line: 17, Reason: history.ReasonBelowThreshold,
		Branch: "feat/edit", Body: "The first text.",
	})

	_, page := browserItemsPage(t, root, 1)
	browserOpenItem(page, orig.ID, orig.Body)
	if got := page.text(browserSelEditPriority + " option:checked"); got != history.PriorityHigh {
		t.Fatalf("the priority menu shows %q; want %q", got, history.PriorityHigh)
	}
	const newBody = "The text after the edit.\nA second line."
	browserSetValue(page, "type the text", browserSelEditField, newBody, "input")
	browserSetValue(page, "pick the priority", browserSelEditPriority, history.PriorityLow, "change")
	page.wait("Save to be active", `!document.querySelector(`+browserJSON(browserSelEditSave)+`).disabled`)
	page.click("Save", browserSelEditSave)
	page.wait("the saved message", `document.querySelector(`+browserJSON(browserSelEditMessage)+`).textContent.indexOf('Saved.') === 0`)

	raw, err := os.ReadFile(browserItemFile(root, orig.ID))
	if err != nil {
		t.Fatal(err)
	}
	got, err := items.ParseItem(orig.ID, raw)
	if err != nil {
		t.Fatalf("the saved file does not parse: %v", err)
	}
	want := orig
	want.Body = newBody
	want.Priority = history.PriorityLow
	if got != want {
		t.Errorf("saved item = %+v\nwant       %+v", got, want)
	}
}

// TestBrowser_ActivityStaleEdit changes the file on disk while the editor holds
// a text of the user. A save is refused. The editor then shows the new text of
// the file, and the text of the user below it. The file keeps the other change.
func TestBrowser_ActivityStaleEdit(t *testing.T) {
	root := t.TempDir()
	orig := browserSeedItem(t, root, items.Item{
		Kind: items.KindDeferred, Key: "stale-me", Priority: history.PriorityHigh, Severity: "medium",
		Source: "review", Body: "The first text.",
	})

	_, page := browserItemsPage(t, root, 1)
	browserOpenItem(page, orig.ID, orig.Body)
	const mine = "My text, typed in the editor."
	browserSetValue(page, "type the text", browserSelEditField, mine, "input")
	browserSetValue(page, "pick the priority", browserSelEditPriority, history.PriorityMedium, "change")

	// A second writer saves the item with the version that it read.
	read, err := items.Get(root, orig.ID)
	if err != nil {
		t.Fatal(err)
	}
	const theirs = "The text of the other writer."
	low := history.PriorityLow
	if _, err := items.Save(root, orig.ID, read.Version, theirs, &low); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(browserItemFile(root, orig.ID))
	if err != nil {
		t.Fatal(err)
	}
	// The page sees the file in a new snapshot, and the editor keeps the text of the user.
	page.wait("the new snapshot", `document.querySelector('[data-detail='+JSON.stringify('deferred:'+`+browserJSON(orig.ID)+`)+']').textContent.indexOf(`+browserJSON(theirs)+`) !== -1`)
	if got := browserMust[string](page, "the field", `document.querySelector(`+browserJSON(browserSelEditField)+`).value`); got != mine {
		t.Fatalf("the field after the snapshot = %q; want the text of the user %q", got, mine)
	}

	page.click("Save", browserSelEditSave)
	page.wait("the new text of the file in the field", `document.querySelector(`+browserJSON(browserSelEditField)+`).value === `+browserJSON(theirs))
	if got := page.text(browserSelEditTheirs); got != mine {
		t.Errorf("the text of the user below the field = %q; want %q", got, mine)
	}
	if got := page.text(browserSelEditMessage); !strings.Contains(got, "The file changed after you opened the item") {
		t.Errorf("the message = %q; want the conflict text", got)
	}
	after, err := os.ReadFile(browserItemFile(root, orig.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, onDisk) {
		t.Errorf("the file changed after the refused save:\n%s\nwant\n%s", after, onDisk)
	}
}

// TestBrowser_ActivityFocus focuses each new control of the Activity tab, then
// waits for a new snapshot that draws the tab again. The control is a new node
// and holds the focus. The test changes no item file that it seeded.
func TestBrowser_ActivityFocus(t *testing.T) {
	root := t.TempDir()
	for i, sev := range []string{"high", "low"} {
		browserSeedItem(t, root, items.Item{
			Kind: items.KindDeferred, Key: "focus-" + strconv.Itoa(i), Priority: history.PriorityHigh, Severity: sev,
			Source: "review", Body: "Focus text " + strconv.Itoa(i),
		})
	}
	before := browserItemFiles(t, root)

	_, page := browserItemsPage(t, root, 2)
	// The delete button is active only with a selected row.
	page.click("a select box", `input[data-item-pick]`)
	page.wait("one row selected", `!document.querySelector('button[data-item-delete="deferred"]').disabled`)

	controls := []struct{ name, js string }{
		{"select box of a row", `document.querySelector('input[data-item-pick]')`},
		{"select all shown", `document.querySelector('input[data-item-pick-all="deferred"]')`},
		{"Delete selected", `document.querySelector('button[data-item-delete="deferred"]')`},
		{"bin of a row", `document.querySelector('button.act-del')`},
		{"priority chip", `document.querySelector('button[data-act-priority="high"]')`},
		{"severity chip", `document.querySelector('button[data-act-severity="low"]')`},
	}
	for i, c := range controls {
		browserMust[bool](page, "focus the "+c.name, `(function () {
			var node = `+c.js+`;
			node.focus();
			window.__old = node;
			return document.activeElement === node;
		})()`)
		// A learning is a change of the Activity input, so the next snapshot draws the tab again.
		browserSeedItem(t, root, items.Item{
			Kind: items.KindLearning, Key: "trigger-" + strconv.Itoa(i), Body: "A new learning " + strconv.Itoa(i) + ".",
		})
		page.wait("a new "+c.name+" that holds the focus", `(function () {
			var node = `+c.js+`;
			return !!node && node !== window.__old && !document.contains(window.__old) && document.activeElement === node;
		})()`)
	}

	after := browserItemFiles(t, root)
	for name, content := range before {
		if after[name] != content {
			t.Errorf("file %s changed; the focus must change no file", name)
		}
	}
	if want := len(before) + len(controls); len(after) != want {
		t.Errorf("item files = %d; want %d (the seeds and one learning for each control)", len(after), want)
	}
	if got := page.text(".act-picked"); got != "1 selected" {
		t.Errorf("the selection after the snapshots = %q; want %q", got, "1 selected")
	}
}

// TestViewJS_DeleteBatchMax reads view.js and compares DELETE_BATCH_MAX with
// items.MaxIDs, the most ids that the server takes in one delete. It needs no
// browser.
func TestViewJS_DeleteBatchMax(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "view.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`var DELETE_BATCH_MAX = (\d+);`).FindSubmatch(src)
	if m == nil {
		t.Fatal("view.js has no line `var DELETE_BATCH_MAX = <number>;`")
	}
	got, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if got != items.MaxIDs {
		t.Errorf("DELETE_BATCH_MAX = %d in view.js; want items.MaxIDs = %d", got, items.MaxIDs)
	}
}
