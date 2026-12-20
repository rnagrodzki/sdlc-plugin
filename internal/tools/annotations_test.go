package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// annotationPolicy captures the expected annotation values for a tool.
// A tool is either read-only (in which destructive and idempotent are
// meaningless and left at zero) or a writer (all four bools explicit).
type annotationPolicy struct {
	title       string
	readOnly    bool
	destructive bool
	idempotent  bool
	openWorld   bool
	reason      string // write target / evidence; says "conservative default" for every cell
}

// toolAnnotations is the golden map: every registered MCP tool must have an
// entry. Values are checked against the live Annotations on each tool at
// runtime. The map guards both drift (tool annotation changed without
// updating this map) and zero-value hazards (a forgotten Destructive:true
// that defaults to false).
var toolAnnotations = map[string]annotationPolicy{
	// READ-ONLY (17 rows)
	"validate": {
		title:      "Validate SDLC artifacts",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "pure validation; no os.WriteFile/AtomicWrite/telemetry",
	},
	"plan_support": {
		title:      "Plan support and evidence store",
		readOnly:   true,
		idempotent: true,
		openWorld:  true,
		reason:     "os.ReadFile/os.Stat plus scratchMkdirTemp(mainRoot, \"sdlc-plan-snapshot-\") under gitignored .sdlc-v2/scratch/, with os.RemoveAll of its own sdlc-plan-snapshot-* dirs older than 24h, for material_snapshot's snapshotPath output, plus fsx.AtomicWrite* under gitignored .sdlc-v2/runs/<runId>.evidence/ for evidence_record, plus gitignored .sdlc-v2/openspec-staging/<changeName>/ (name and paths checked before any join; written through an O_EXCL lock .sdlc-v2/openspec-staging/<changeName>.lock, a temp dir .tmp-<changeName>-<n>/ and a rename, with the old dir moved aside to .old-<changeName>-<n>/ and deleted) and os.MkdirTemp(\"\", \"sdlc-openspec-*\") for openspec_instructions/openspec_stage, plus one read of at most 10001 names (Readdirnames) of gitignored .sdlc-v2/preplan/ and one O_EXCL create of .sdlc-v2/preplan/YYYY-MM-DD-<slug>.md (slug from branch.Slug, checked before the join) for preplan_context, plus one temp-and-rename rewrite of an existing regular .sdlc-v2/preplan/*.md file that keeps its mode: for preplan_check (each call writes a new Last check time, so two calls give two files), for preplan_context when the file lacks a section heading (additive: it inserts the absent headings and, when a code fence is still open at the end of the file, one closing fence line before them; a second call writes nothing), and for preplan_write (one section body or the Status line: it replaces the body or the first Status line, adds an absent Open questions section or Status line, or deletes the Open questions or Guardrail check section when content is empty; a temp-and-rename rewrite that keeps the mode; two equal calls give the same file). readOnly:true and idempotent:true stay because the plan-tools exception of docs/internal/mcp-tool-annotations.md keeps readOnly:true for the plan skill in plan mode, and idempotent has no meaning under readOnly:true, plus one gh issue view <n> --json title,body for verify_requirements_context with verifyKind issue (GitHub API, so openWorld:true)",
	},
	"research": {
		title:      "Research file store",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "the tool writes only git-ignored plugin state: research files and notes under gitignored .sdlc-v2/research/ of the main worktree (context: one O_EXCL create of YYYY-MM-DD-<slug>.md or .<n>.md, slug from branch.Slug checked before the join; write: one temp-and-rename rewrite of the newest research file of the topic that keeps its mode). The caller cannot choose the write path. readOnly:true and idempotent:true copy the decision of plan_support (the plan-tools exception of docs/internal/mcp-tool-annotations.md), whose preplan actions write the same kind of git-ignored topic file. openWorld:false: local files only, no network, git remote or GitHub API",
	},
	"verify_pipeline_classify": {
		title:      "Classify CI failure logs",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "ClassifyLogs(in.Logs) — pure string classification, zero I/O",
	},
	"verify_tag_ancestry": {
		title:      "Check release tag ancestry",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "git rev-parse --verify + merge-base --is-ancestor, local only",
	},
	"commit_prepare": {
		title:      "Prepare commit context",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "local git reads plus scratchMkdirTemp(cfgRoot, \"sdlc-commit-manifest-\") for the manifestPath output, and os.RemoveAll of sibling sdlc-commit-manifest-* dirs older than 24h under .sdlc-v2/scratch/",
	},
	"links_validate": {
		title:      "Check documentation links",
		readOnly:   true,
		idempotent: true,
		openWorld:  true,
		reason:     "links.Validate does HTTP(S) reachability",
	},
	"received_review_prepare": {
		title:      "Fetch PR review feedback",
		readOnly:   true,
		idempotent: true,
		openWorld:  true,
		reason:     "ghx.PRView + ghx.PRChecksWithExitCode",
	},
	"received_review_verify": {
		title:      "Verify review replies posted",
		readOnly:   true,
		idempotent: true,
		openWorld:  true,
		reason:     "ghx.PRReviewComments, ghx.PRReviews, ghx.PRReviewThreadStates; writeReplyBodies mode writes only to gitignored .sdlc-v2/state/artifacts/received-review-reply-bodies.md",
	},
	"plan_mark": {
		title:      "Record plan progress marker",
		readOnly:   true,
		idempotent: false,
		openWorld:  false,
		reason:     "state.Write → .sdlc-v2/runs/ (gitignored); done appends to gitignored .sdlc-v2/history/runs.jsonl with no dedup, so not idempotent",
	},
	"plan_explore_prepare": {
		title:      "Prepare plan exploration pack",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "scratchMkdirTemp(mainRoot, \"sdlc-explore-<slug>-\") for the manifest, and os.RemoveAll of sibling sdlc-explore-* dirs older than 24h under .sdlc-v2/scratch/",
	},
	"instructions_resolve": {
		title:      "Resolve skill instructions",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "reads .sdlc-v2/config.toml, .sdlc-v2/local.toml and the user-level config file; writes nothing",
	},
	"mcp_failure_record": {
		title:       "Record MCP tool failure",
		readOnly:    false,
		destructive: false,
		idempotent:  true,
		openWorld:   false,
		reason:      "writes one item file under .sdlc-v2/items (tracked by git); never deletes one; the same day, class and tool write no second file",
	},
	"ship_verify_side_effect": {
		title:      "Verify ship step side effect",
		readOnly:   true,
		idempotent: true,
		openWorld:  true,
		reason:     "only write is state.Write → gitignored .sdlc-v2/runs/; reads gh via shipPRForBranch",
	},
	"plan_prepare": {
		title:      "Prepare plan state and template",
		readOnly:   true,
		idempotent: false,
		openWorld:  false,
		reason:     "only writes are state.Write and guardrails.md under gitignored .sdlc-v2/runs/; a call without resume starts a new run and prunes the old one, so it is not idempotent",
	},
	"review_prepare": {
		title:       "Prepare code review payload",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "writes gitignored .sdlc-v2/runs/ledger/<run_id>/run.meta (the review run plan) when the manifest has at least one wave and dryRun is false; each call mints a new run_id, so it is not idempotent; destructive because run_id has one-second resolution (\"review-\" + RFC3339), so a second such call in the same second overwrites the earlier run.meta, stopReason included; on a failed run.meta write it os.RemoveAll's the ledger run folder, but only when this call created that folder; manifest and per-dimension .diff/.slice.json land in os.MkdirTemp(\"\", \"sdlc-review-\"); saveReview mode writes only to gitignored .sdlc-v2/reviews/; open-PR lookup calls ghx.PRForBranch (GitHub API)",
	},
	"setup_prepare": {
		title:      "Prepare SDLC setup context",
		readOnly:   true,
		idempotent: true,
		openWorld:  false,
		reason:     "no writes at all: configmigrate.Verify, setupmeta.Sections, gitx.DefaultBranch, git remote get-url, ciScriptDrift are read-only; the managed-section os.WriteFile belongs to setup_write_sections/setup_init, not setupPrepare",
	},

	// WRITER (19 rows)
	"commit_apply": {
		title:       "Create a git commit",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "git add -- <explicit tracked paths> (never -A; .sdlc-v2/ excluded) + git commit; openWorld:true because push:true runs git push to the origin remote (pushBestEffort)",
	},
	"pr_prepare": {
		title:       "Prepare pull request context",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   true,
		reason:      "git fetch --tags --force writes .git/refs/tags + hits remote; --force can move an existing local tag ref, but repeating the call is still idempotent",
	},
	"pr_apply": {
		title:       "Create or update pull request",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "ghPRCreate, ghPREdit, ensureReleaseLabels",
	},
	"execute_state": {
		title:       "Read or update execute run state",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "configmigrate.MigrateWithBackup → tracked .sdlc-v2/config.toml; init materializes openspec/changes/<c>/ and runs git add; base-sync runs git fetch origin <base>; issue-draft writes an item file under .sdlc-v2/items/",
	},
	"ship_state": {
		title:       "Read or update ship run state",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "configmigrate.MigrateWithBackup → tracked config.toml; commit-check runs git add -A -- ':!.sdlc-v2/' in the active worktree, which stages every change, untracked files that are not gitignored included; openWorld:true because commit-check runs git push to the origin remote (pushBestEffort) on both completing routes; defer and deferred_add write item files under .sdlc-v2/items/, and deferred_resolve and healing_record delete them",
	},
	"ship_prepare": {
		title:       "Prepare ship pipeline run",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "MigrateWithBackup, state.Init, state.Write, shipGC; openspec.Materialize (openspec/changes/<c>/, git add)",
	},
	"poll_await": {
		title:       "Await CI or PR completion",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "caller-redirectable state_file; ghx.PRReviews, ghx.PRChecksWithExitCode",
	},
	"openspec_enrich": {
		title:       "Write OpenSpec config block",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   false,
		reason:      "os.WriteFile → tracked openspec/config.yaml; managed block rewritten in place",
	},
	"openspec_save": {
		title:       "Save OpenSpec change to branch",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   false,
		reason:      "git switch -c openspec/<c>; openspec.Materialize (openspec/changes/<c>/); os.WriteFile ref comments into openspec/changes/<c>/tasks.md; git add; os.WriteFile plan header Staging → Saved; a Saved plan returns already",
	},
	"jira": {
		title:       "Manage local Jira cache",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "os.WriteFile, AtomicWriteJSON, os.Remove; write-critique/write-approval add critique-<hash>.json / approval-<hash>.token under .sdlc-v2/state/artifacts/. validate-body calls internal/links.Validate, which sends HTTP HEAD/GET to URLs in the body and runs gh issue view / gh pr view, unless SDLC_LINKS_OFFLINE=1. Atlassian calls still go through the Atlassian MCP server, not this tool",
	},
	"migrate": {
		title:       "Migrate SDLC config",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   false,
		reason:      "fsx.AtomicWriteTOML over tracked config.toml",
	},
	"scaffold_ci": {
		title:       "Scaffold CI workflow files",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   true,
		reason:      "os.Remove, os.WriteFile; checkBranchProtection runs gh api for the repo, its rulesets and branch protection (read-only GitHub calls, so repeating the call is still idempotent)",
	},
	"prepare_orchestrator": {
		title:       "Write orchestrator manifest",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   true,
		reason:      "os.WriteFile manifest into a new os.MkdirTemp dir on every call (sdlc-harden- / sdlc-error-report-), so not idempotent; harden mode with fromIssue runs gh issue view",
	},
	"dimensions_render_instructions": {
		title:       "Render review dimension files",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   false,
		reason:      "os.WriteFile over tracked .sdlc-v2/review-dimensions/*.md",
	},
	"setup_init": {
		title:       "Initialize SDLC config files",
		readOnly:    false,
		destructive: true,
		idempotent:  true,
		openWorld:   false,
		reason:      "os.WriteFile; .sdlc-v2/.gitignore; writePlanTemplate/writePRTemplate modes add .sdlc-v2/plan-template.md / .sdlc-v2/pr-template.md",
	},
	"setup_write_sections": {
		title:       "Write SDLC config sections",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   false,
		reason:      "config.WriteSection replaces a section wholesale; auto-triggers scaffoldCI on version",
	},
	"learnings_log": {
		title:       "Manage learnings log",
		readOnly:    false,
		destructive: true,
		idempotent:  false,
		openWorld:   false,
		reason:      ".sdlc-v2/items (tracked by git); append adds a file, remove deletes files",
	},
	"dashboard": {
		title:       "Start, check, or stop the local dashboard",
		readOnly:    false,
		destructive: false,
		idempotent:  true,
		openWorld:   false,
		reason:      "the call spawns a detached dashboard server process (dashboard.Ensure) and writes only the shared user cache dir (dashboard.Dir(): roots/*.json, server.json, server.log); it never touches a repo file. Its only deletes are its own bookkeeping in that dir: dashboard.Roots prunes stale roots/*.json records, and stop removes server.json. The server it starts serves run-archive (tools.ArchiveRun: moves and deletes files under each repo's .sdlc-v2/) and clear-cache (tools.ClearCache: deletes reports, evidence rotations, orphan reports and sdlc-* temp dirs, and truncates server.log); those run only when a person acts in the page, never from this call. Not destructive: the call itself loses no data, stop ends a process this plugin itself started, and ensure/status/stop all converge on the same recorded state when repeated",
	},
	"dashboard_card": {
		title:       "Show a run or topic card",
		readOnly:    true,
		destructive: false,
		idempotent:  true,
		openWorld:   false,
		reason:      "the handler calls only worktree.MainRoot, os.Getwd, state.List, dashboardStatePipeline (for a plan run it also reads the evidence folder), preplanReadTopicFile (one folder list, one Lstat and one file read), three parsers of the bytes in memory (dashboardPreplanSummarize, preplanSectionSpans, preplanEmptySectionsOf) and dashboard.Status; none of them writes (state.go, dashboard_snapshot.go, plan_support.go, dashboard_preplans.go, internal/dashboard/control.go). dashboard.Status reads the server record and makes one loopback HTTP health probe to the local dashboard server (control.go Status, Health): a local process of this plugin, not an external entity, the same as the dashboard tool",
	},
}

// TestEveryToolMatchesItsAnnotationDecision verifies that every registered tool
// has an entry in toolAnnotations and that all five annotation values match.
// This guards both drift (tool annotation changed) and zero-value hazards.
func TestEveryToolMatchesItsAnnotationDecision(t *testing.T) {
	s := mcpserver.New("test", "0.0.0-test")

	// Mirrors cmd/sdlc/main.go's runMCP registration list exactly, so this
	// test covers the same tool surface the real server exposes.
	RegisterPlanTools(s)
	RegisterPlanExploreTools(s)
	RegisterLinksTools(s)
	RegisterMCPFailureTools(s)
	RegisterReviewTools(s)
	RegisterExecuteStateTools(s)
	RegisterReceivedReviewTools(s)
	RegisterCommitTools(s)
	RegisterScaffoldTools(s)
	RegisterSetupTools(s)
	RegisterSetupWriteTools(s)
	RegisterPRTools(s)
	RegisterPrepareOrchestratorTools(s)
	RegisterOpenspecTools(s)
	RegisterDimensionsRenderTools(s)
	RegisterValidateTools(s)
	RegisterShipStateTools(s)
	RegisterJiraTools(s)
	RegisterPollingTools(s)
	RegisterMigrateTools(s)
	RegisterShipTools(s)
	RegisterPlanSupportTools(s)
	RegisterLearningsTools(s)
	RegisterInstructionsTools(s)
	RegisterDashboardTools(s)
	RegisterDashboardCardTools(s)
	RegisterResearchTools(s)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(resp.Tools) == 0 {
		t.Fatal("ListTools: no tools registered")
	}

	// Verify the count matches exactly.
	if len(resp.Tools) != len(toolAnnotations) {
		t.Errorf("tool count mismatch: got %d tools, toolAnnotations has %d entries",
			len(resp.Tools), len(toolAnnotations))
	}

	// Check each tool.
	for _, tool := range resp.Tools {
		policy, ok := toolAnnotations[tool.Name]
		if !ok {
			t.Errorf("%s: no entry in toolAnnotations -- classify this tool against the boundary rule in docs/internal/mcp-tool-annotations.md and add a line. readOnly:false is the safe default; set readOnly:true only if the tool can write NOTHING that git tracks AND the caller cannot choose the write path.",
				tool.Name)
			continue
		}

		// Check tool has Annotations (the schema is optional in MCP, but
		// Register requires it per Task 2).
		if tool.Annotations == nil {
			t.Errorf("%s: tool.Annotations is nil", tool.Name)
			continue
		}

		// Check Title.
		if tool.Title != policy.title {
			t.Errorf("%s: Title mismatch: got %q, want %q",
				tool.Name, tool.Title, policy.title)
		}

		// Check all five annotation values.
		if tool.Annotations.Title != policy.title {
			t.Errorf("%s: Annotations.Title mismatch: got %q, want %q",
				tool.Name, tool.Annotations.Title, policy.title)
		}

		if tool.Annotations.ReadOnlyHint != policy.readOnly {
			t.Errorf("%s: ReadOnly mismatch: got %v, want %v",
				tool.Name, tool.Annotations.ReadOnlyHint, policy.readOnly)
		}

		if tool.Annotations.DestructiveHint == nil {
			t.Errorf("%s: DestructiveHint is nil (go-sdk trap) — mcpserver.Register must always set it", tool.Name)
		} else if *tool.Annotations.DestructiveHint != policy.destructive {
			t.Errorf("%s: Destructive mismatch: got %v, want %v",
				tool.Name, *tool.Annotations.DestructiveHint, policy.destructive)
		}

		if tool.Annotations.IdempotentHint != policy.idempotent {
			t.Errorf("%s: Idempotent mismatch: got %v, want %v",
				tool.Name, tool.Annotations.IdempotentHint, policy.idempotent)
		}

		if tool.Annotations.OpenWorldHint == nil {
			t.Errorf("%s: OpenWorldHint is nil (go-sdk trap) — mcpserver.Register must always set it", tool.Name)
		} else if *tool.Annotations.OpenWorldHint != policy.openWorld {
			t.Errorf("%s: OpenWorld mismatch: got %v, want %v",
				tool.Name, *tool.Annotations.OpenWorldHint, policy.openWorld)
		}
	}
}

// TestReadOnlyToolsWriteNothingTracked verifies that every read-only tool
// leaves the git working tree clean after execution. This is a backstop
// against refactors that inadvertently push a write into a read-only tool.
// Tools with external dependencies (links_validate, received_review_prepare)
// are skipped with a recorded reason. received_review_verify's write-mode
// path (writeReplyBodies) has no such dependency and is exercised directly.
func TestReadOnlyToolsWriteNothingTracked(t *testing.T) {
	readOnlyTools := make([]string, 0)
	for name, policy := range toolAnnotations {
		if policy.readOnly {
			readOnlyTools = append(readOnlyTools, name)
		}
	}

	if len(readOnlyTools) == 0 {
		t.Fatal("no read-only tools found")
	}

	for _, toolName := range readOnlyTools {
		t.Run(toolName, func(t *testing.T) {
			// Skip tools with external dependencies.
			switch toolName {
			case "links_validate":
				t.Skip("links_validate requires HTTP reachability; skipped in fixtures")
			case "received_review_prepare":
				t.Skip("received_review_prepare requires GitHub API access; skipped in fixtures")
			}

			// Create a minimal fixture repo, seed it via setup_init (creates
			// .sdlc-v2/config.toml, tracked, plus the managed .gitignore
			// blocks that keep .sdlc-v2/local.toml and other scratch state
			// out of git status), then commit that baseline. Only after this
			// baseline commit is `git status --porcelain` a meaningful signal
			// for "did the tool under test write anything tracked" — without
			// it, setup_init's own tracked file would show up as untracked
			// noise unrelated to the tool being exercised.
			root := t.TempDir()
			initGitFixture(t, root)

			if _, err := setupInit(root, SetupInitIn{}); err != nil {
				t.Fatalf("setupInit fixture seed: %v", err)
			}
			runGit(t, root, "add", "-A")
			runGit(t, root, "commit", "-m", "baseline")

			// Directly invoke the tool's core function against the fixture
			// root. The returned result/error is intentionally ignored except
			// where noted: a domain error from e.g. plan_mark (no prior plan
			// state) or verify_tag_ancestry (unknown tag) is a legitimate,
			// side-effect-free code path, not a test failure — what this test
			// checks is the git working tree, not the call's outcome.
			switch toolName {
			case "validate":
				_, _ = validate(root, ValidateIn{Action: "discovery"})
			case "plan_support":
				_, _ = planSupportCore(root, root, PlanSupportIn{
					Action:      "merge_results",
					LensResults: []LensResult{{Name: "lens-1", Status: "approved"}},
				})
				// evidence_record really writes: seed a plan run first so
				// the call succeeds, then check the write stays untracked.
				prep, err := runPlanPrepare(t, root, root, PlanPrepareIn{SkipConfigCheck: true})
				if err != nil || prep.RunID == "" {
					t.Fatalf("planPrepareCore seed: runId=%q err=%v", prep.RunID, err)
				}
				if _, err := planSupportCore(root, root, PlanSupportIn{
					Action:   "evidence_record",
					RunID:    prep.RunID,
					WriterID: "main",
					Items:    []EvidenceItem{{ID: "F-1", Summary: "seed item", Body: "body"}},
					Brief:    "# Brief\n",
				}); err != nil {
					t.Fatalf("evidence_record: %v", err)
				}
				// openspec_stage really writes the staging dir: stub the
				// CLI on PATH and check the write stays untracked.
				stubOpenspecForStage(t, 0)
				writeFile(t, filepath.Join(root, "openspec", "config.yaml"), "schema: spec-driven\n")
				runGit(t, root, "add", "-A")
				runGit(t, root, "commit", "-m", "openspec config")
				if _, err := planSupportCore(root, root, PlanSupportIn{
					Action:     "openspec_stage",
					ChangeName: "add-widget",
					Files:      psAllArtifacts("# Proposal\n"),
				}); err != nil {
					t.Fatalf("openspec_stage: %v", err)
				}
				if _, err := os.Stat(filepath.Join(root, ".sdlc-v2", "openspec-staging", "add-widget", "proposal.md")); err != nil {
					t.Fatalf("openspec_stage did not write the staging dir: %v", err)
				}
				// preplan_context really writes the topic file: check the
				// write stays untracked.
				setPreplanNow(t, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
				if _, err := planSupportCore(root, root, PlanSupportIn{Action: "preplan_context", Topic: "auth flow"}); err != nil {
					t.Fatalf("preplan_context: %v", err)
				}
				if _, err := os.Stat(filepath.Join(root, ".sdlc-v2", "preplan", "2026-10-12-auth-flow.md")); err != nil {
					t.Fatalf("preplan_context did not write the topic file: %v", err)
				}
				// preplan_context adds absent headings to an old topic file:
				// check the write stays untracked.
				legacy := filepath.Join(root, ".sdlc-v2", "preplan", "legacy-topic.md")
				old := "# Preplan: legacy topic\n\n**Status:** in progress\n\n## Goal\n\n## Users and effect\n\n## Flows\n\n## Decisions\n\n| # | Decision | Reason |\n|---|---|---|\n"
				if err := os.WriteFile(legacy, []byte(old), 0o644); err != nil {
					t.Fatalf("write the legacy topic file: %v", err)
				}
				if _, err := planSupportCore(root, root, PlanSupportIn{Action: "preplan_context", Topic: "legacy topic"}); err != nil {
					t.Fatalf("preplan_context on a legacy file: %v", err)
				}
				if got, err := os.ReadFile(legacy); err != nil || !strings.Contains(string(got), "\n## Problem and benefit\n") {
					t.Fatalf("preplan_context did not add the headings: %v\n%s", err, got)
				}
				// preplan_check rewrites the topic file: check the write
				// stays untracked.
				pass, kept, dropped := 1, 0, 0
				if _, err := planSupportCore(root, root, PlanSupportIn{Action: "preplan_check", Topic: "auth flow",
					PassCount: &pass, KeptCount: &kept, DroppedCount: &dropped}); err != nil {
					t.Fatalf("preplan_check: %v", err)
				}
				topic, err := os.ReadFile(filepath.Join(root, ".sdlc-v2", "preplan", "2026-10-12-auth-flow.md"))
				if err != nil {
					t.Fatalf("read the topic file after preplan_check: %v", err)
				}
				if !strings.Contains(string(topic), "\n**Guardrail check:** ") ||
					!strings.Contains(string(topic), " guardrails, 1 proposals: 1 pass, 0 kept, 0 dropped. ") {
					t.Fatalf("preplan_check did not write the check line:\n%s", topic)
				}
				// preplan_write rewrites one section: check the write stays untracked.
				if _, err := planSupportCore(root, root, PlanSupportIn{Action: "preplan_write", Topic: "auth flow",
					Section: "Goal", Content: preplanContentPtr("Users sign in once.")}); err != nil {
					t.Fatalf("preplan_write: %v", err)
				}
				topic, err = os.ReadFile(filepath.Join(root, ".sdlc-v2", "preplan", "2026-10-12-auth-flow.md"))
				if err != nil || !strings.Contains(string(topic), "Users sign in once.") {
					t.Fatalf("preplan_write did not write the Goal body (err %v):\n%s", err, topic)
				}
			case "research":
				stubResearchLayers(t, nil, nil, nil)
				// context creates the research file and write rewrites it, both
				// under the gitignored .sdlc-v2/research/: check the writes
				// stay untracked.
				out, err := researchCore(root, nil, ResearchIn{Action: "context", Topic: "auth flow"})
				if err != nil {
					t.Fatalf("research context: %v", err)
				}
				if _, err := researchCore(root, nil, ResearchIn{Action: "write", Topic: "auth flow",
					Section: "Answer", Content: preplanContentPtr("Users sign in once.")}); err != nil {
					t.Fatalf("research write: %v", err)
				}
				if got, err := os.ReadFile(out.ResearchFile); err != nil || !strings.Contains(string(got), "Users sign in once.") {
					t.Fatalf("research write did not write the Answer body (err %v):\n%s", err, got)
				}
			case "verify_pipeline_classify":
				_ = ClassifyLogs("error: build failed")
			case "verify_tag_ancestry":
				_, _ = verifyTagAncestry(root, "v0.0.0-does-not-exist")
			case "commit_prepare":
				// commitPrepare writes its manifest under the gitignored
				// .sdlc-v2/scratch/ of root; check the write stays untracked.
				_, _ = commitPrepare(root, root, CommitPrepareIn{SkipConfigCheck: true})
			case "plan_mark":
				_, _ = planMark(root, root, PlanMarkIn{Marker: "guardrailsEvaluated"})
			case "plan_explore_prepare":
				// The explore pack goes under the gitignored
				// .sdlc-v2/scratch/ of root, as commit_prepare's manifest.
				_ = buildExplorePack(root, root, "", "investigate the widget rendering pipeline")
			case "instructions_resolve":
				_, _ = instructionsResolve(root, InstructionsResolveIn{Key: "pr"})
			case "ship_verify_side_effect":
				_, _ = shipVerifySideEffect(root, root, ShipVerifySideEffectIn{Step: "review"}, time.Now)
			case "plan_prepare":
				_, _ = runPlanPrepare(t, root, root, PlanPrepareIn{SkipConfigCheck: true})
			case "setup_prepare":
				_, _ = setupPrepare(root, SetupPrepareIn{})
			case "dashboard_card":
				// Seed a real run file and a real topic file (gitignored), then
				// build the card of each: the calls must write no file.
				writeCardRun(t, root, cardShipID, cardShipState())
				dashboardCardStubServer(t, "", false)
				if _, err := dashboardCard(root, "", false, DashboardCardIn{RunID: cardShipID}); err != nil {
					t.Fatalf("dashboardCard: %v", err)
				}
				writePreplanTopic(t, root, "auth-flow.md", preplanSkeletonFor("auth flow"))
				if _, err := dashboardCardTopic(root, false, DashboardCardIn{Topic: "auth flow"}); err != nil {
					t.Fatalf("dashboardCardTopic: %v", err)
				}
			case "received_review_verify":
				// writeReplyBodies mode writes to gitignored
				// .sdlc-v2/state/artifacts/ — no GitHub API call involved.
				_, _ = receivedReviewVerify(root, root, ReceivedReviewVerifyIn{WriteReplyBodies: true, Content: "test reply body"})
			default:
				t.Fatalf("no direct-call wiring for read-only tool %q — add one to this switch", toolName)
			}

			// Check git status is clean.
			cmd := exec.Command("git", "status", "--porcelain")
			cmd.Dir = root
			output, err := cmd.Output()
			if err != nil {
				t.Fatalf("git status: %v", err)
			}

			if len(output) > 0 {
				t.Errorf("git working tree is not clean after %s:\n%s",
					toolName, string(output))
			}
		})
	}
}
