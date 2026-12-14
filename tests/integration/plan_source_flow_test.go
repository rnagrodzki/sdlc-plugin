//go:build integration

package integration

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

// planSourceFlowClient registers the three tools that take a plan file, plus
// validate, on a fresh in-process MCP server/client pair. The mirror client in
// openspec_flow_test.go does not register validate.
func planSourceFlowClient(t *testing.T) *mcp.ClientSession {
	t.Helper()
	srv := mcpserver.New("plan-source-flow-test", "0.0.0-test")
	tools.RegisterValidateTools(srv)
	tools.RegisterShipTools(srv)
	tools.RegisterShipStateTools(srv)
	tools.RegisterExecuteStateTools(srv)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := srv.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "plan-source-flow-test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// repoSnapshot is what a refused call must leave unchanged.
type repoSnapshot struct {
	branches string
	status   string
	runs     string
}

// snapshotRepo records the branch list, the porcelain status and the files
// under .sdlc-v2/runs/ of the main worktree and of the active worktree.
func snapshotRepo(t *testing.T, mainRoot, activeRoot string) repoSnapshot {
	t.Helper()
	var runs []string
	for _, root := range []string{mainRoot, activeRoot} {
		dir, err := filepath.EvalSymlinks(filepath.Join(root, paths.DataDir, paths.RunsSubdir))
		if err != nil {
			continue // no runs folder yet
		}
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				runs = append(runs, p)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	sort.Strings(runs)
	return repoSnapshot{
		branches: runGit(t, activeRoot, "branch", "--list"),
		status:   runGit(t, activeRoot, "status", "--porcelain"),
		runs:     strings.Join(runs, "\n"),
	}
}

// findingField reads one "- key: value" bullet under "## findings[0]".
func findingField(t *testing.T, body, key string) string {
	t.Helper()
	got := renderedSection(body, "findings[0]")
	if got == nil || got[key] == "" {
		t.Fatalf("no %q in findings[0] of:\n%s", key, body)
	}
	return got[key]
}

// TestPlanSourceFlow drives validate, ship_prepare and execute_state over an
// in-process MCP client, so the check and the three refusals agree.
func TestPlanSourceFlow(t *testing.T) {
	// --- main worktree plus one linked worktree, no remote ---
	mainRoot := realPath(t, t.TempDir())
	runGit(t, mainRoot, "init", "-q")
	runGit(t, mainRoot, "checkout", "-q", "-b", "main")
	runGit(t, mainRoot, "config", "user.email", "integration-test@example.com")
	runGit(t, mainRoot, "config", "user.name", "integration-test")
	// .sdlc-v2/ is ignored, so state files and the config never make the tree dirty.
	mustWriteFile(t, filepath.Join(mainRoot, ".gitignore"), ".sdlc-v2/\n")
	runGit(t, mainRoot, "add", ".gitignore")
	runGit(t, mainRoot, "commit", "-q", "-m", "init")
	runGit(t, mainRoot, "checkout", "-q", "-b", "feat/plan-source-main")
	// The config check runs first in ship_prepare and init. An empty file is
	// a project that already ran /setup (see gitFixture).
	mustWriteFile(t, filepath.Join(mainRoot, ".sdlc-v2", "config.toml"), ``)

	linkedRoot := filepath.Join(realPath(t, t.TempDir()), "linked")
	runGit(t, mainRoot, "worktree", "add", "-q", "-b", "feat/plan-source-linked", linkedRoot)
	linkedRoot = realPath(t, linkedRoot)

	// The topic file of the first row lives in the preplan folder of the main
	// worktree. It is shared by both locations.
	topicInPreplan := filepath.Join(mainRoot, paths.DataDir, paths.PreplanSubdir, "topic.md")
	mustWriteFile(t, topicInPreplan, "# Topic\n\nNo preplan marker here: the folder is what makes it a topic file.\n")

	const (
		topicCopyText = "# Preplan: demo\n\n### Task 1: first\n\n### Task 2: second\n"
		notesText     = "# Notes\n\nSome notes. No task heading.\n"
		planText      = "# Plan\n\n" +
			"### Task 1: first\n\n" +
			"**Complexity:** Standard\n**Risk:** Low\n**Depends on:** none\n\n" +
			"**Files:**\n- Create: `one.txt`\n\n" +
			"### Task 2: second\n\n" +
			"**Complexity:** Standard\n**Risk:** Low\n**Depends on:** Task 1\n\n" +
			"**Files:**\n- Create: `two.txt`\n"
	)

	rows := []struct {
		name string
		// file returns the path of the row's file for the active worktree.
		file func(t *testing.T, active string) string
		// finding is the expected finding id, empty for a plan.
		finding string
	}{
		{"topic file in the preplan folder",
			func(*testing.T, string) string { return topicInPreplan }, "PS1"},
		{"copy of a topic file with two task headings",
			func(t *testing.T, active string) string {
				p := filepath.Join(active, "copy-of-topic.md")
				mustWriteFile(t, p, topicCopyText)
				return p
			}, "PS1"},
		{"notes with no task heading",
			func(t *testing.T, active string) string {
				p := filepath.Join(active, "notes.md")
				mustWriteFile(t, p, notesText)
				return p
			}, "PS3"},
		{"plan with two tasks",
			func(t *testing.T, active string) string {
				p := filepath.Join(active, "plan.md")
				mustWriteFile(t, p, planText)
				return p
			}, ""},
	}

	locations := []struct {
		name   string
		active string
		branch string
	}{
		{"main worktree", mainRoot, "feat/plan-source-main"},
		{"linked worktree", linkedRoot, "feat/plan-source-linked"},
	}

	for _, loc := range locations {
		for _, row := range rows {
			t.Run(loc.name+"/"+row.name, func(t *testing.T) {
				chdir(t, loc.active)
				c := planSourceFlowClient(t)
				file := row.file(t, loc.active)
				sessionID := "plan-source-" + strings.NewReplacer(" ", "-", "/", "-").Replace(loc.name+"-"+row.name)

				// call runs one tool and, for a refusal row, checks that the
				// call changed nothing.
				call := func(name string, args map[string]any) renderedResult {
					t.Helper()
					before := snapshotRepo(t, mainRoot, loc.active)
					res := callTool(t, c, name, args)
					if row.finding != "" {
						if after := snapshotRepo(t, mainRoot, loc.active); after != before {
							t.Errorf("%s changed the repository:\nbefore %+v\nafter  %+v", name, before, after)
						}
					}
					return res
				}

				// validate plan_source: the one rule.
				check := call("validate", map[string]any{"action": "plan_source", "file": file})
				if !check.OK {
					t.Fatalf("validate plan_source: not ok: code=%s body=%s", check.Code, check.Body)
				}
				if row.finding == "" {
					if strings.Contains(check.Body, "findings[0]") {
						t.Fatalf("validate plan_source gave a finding for a plan:\n%s", check.Body)
					}
				} else if got := findingField(t, check.Body, "id"); got != row.finding {
					t.Fatalf("validate plan_source id = %s, want %s:\n%s", got, row.finding, check.Body)
				}

				var message, fix string
				if row.finding != "" {
					message = findingField(t, check.Body, "message")
					fix = findingField(t, check.Body, "fix")
				}

				// ship_prepare: errors carry the message and the fix of the finding.
				prep := call("ship_prepare", map[string]any{"sessionId": sessionID, "planFile": file})
				if !prep.OK {
					t.Fatalf("ship_prepare: not ok: code=%s body=%s", prep.Code, prep.Body)
				}
				if row.finding == "" {
					for _, text := range []string{"is a preplan topic file", "is not an implementation plan"} {
						if strings.Contains(prep.Body, text) {
							t.Errorf("ship_prepare for a plan holds %q:\n%s", text, prep.Body)
						}
					}
				} else {
					if !strings.Contains(prep.Body, "- errors:\n") ||
						!strings.Contains(prep.Body, "  - "+message+"\n") ||
						!strings.Contains(prep.Body, "  - "+fix+"\n") {
						t.Errorf("ship_prepare errors lack the message and the fix of %s:\n%s", row.finding, prep.Body)
					}
				}

				// wave-compute and init: a DomainError with the same text, or
				// a wave schedule and a state file for a plan.
				waves := call("execute_state", map[string]any{"action": "wave-compute", "planPath": file})
				initRes := call("execute_state", map[string]any{
					"action":   "init",
					"branch":   loc.branch,
					"quality":  "balanced",
					"planPath": file,
				})
				if row.finding != "" {
					for name, res := range map[string]renderedResult{"wave-compute": waves, "init": initRes} {
						if res.OK || res.Code != "domain" {
							t.Errorf("%s: want a domain error, got ok=%v code=%s:\n%s", name, res.OK, res.Code, res.Body)
							continue
						}
						if !strings.Contains(res.Body, message) || !strings.Contains(res.Body, fix) {
							t.Errorf("%s error lacks the message and the fix of %s:\n%s", name, row.finding, res.Body)
						}
					}
					return
				}
				if !waves.OK || !strings.Contains(waves.Body, "waves") {
					t.Errorf("wave-compute for a plan: want a wave schedule, got ok=%v code=%s:\n%s", waves.OK, waves.Code, waves.Body)
				}
				if !initRes.OK {
					t.Fatalf("init for a plan: not ok: code=%s body=%s", initRes.Code, initRes.Body)
				}
				statePath := renderedSection(initRes.Body, "Fields")["filePath"]
				if statePath == "" {
					t.Fatalf("init for a plan: no filePath in body:\n%s", initRes.Body)
				}
				if _, err := os.Stat(statePath); err != nil {
					t.Errorf("init state file %s not written: %v", statePath, err)
				}
			})
		}
	}
}
