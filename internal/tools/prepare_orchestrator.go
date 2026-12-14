package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// prepare_orchestrator: merges harden_prepare and error_report_prepare
// behind a single Mode discriminator. Both source tools already followed
// the same shape (resolve worktree.MainRoot(), delegate to a pure core
// function, write a manifest to a temp file, return its path, so the orchestrator
// agent reads the manifest by file); this tool keeps hardenPrepare/errorReportPrepare exactly as
// they are (harden.go / error_report.go) and only unifies the MCP-facing
// registration.
// ---------------------------------------------------------------------------

// PrepareOrchestratorIn is the union of HardenPrepareIn and
// ErrorReportPrepareIn, discriminated by Mode ("harden" | "error_report").
//
// Field-by-field origin:
//   - Mode is new: selects which branch runs.
//   - Skill/Step/Operation/ErrorType/UserIntent/ArgsString are shared by
//     name across both source structs (identical JSON tags in both).
//   - FailureText/FromIssue/SkipConfigCheck are harden-only (HardenPrepareIn)
//     and are ignored when Mode=="error_report".
//   - Error (wire tag errorText)/ExitOrHTTPCode/SuggestedInvestigation are
//     error_report-only (ErrorReportPrepareIn) and are ignored when
//     Mode=="harden".
//   - ExitCode (harden) and ExitOrHTTPCode (error_report) are deliberately
//     kept as two separate fields with two separate tags — they are NOT
//     the same field under two names, despite both meaning "exit/HTTP
//     code": harden mode reads ExitCode, error_report mode reads
//     ExitOrHTTPCode, and the other is simply unused for that mode.
//
// FailureText and Error(errorText) are each marked omitempty here even
// though their respective source structs did not tag them that way: in the
// source structs each was the sole required "content" field of a
// single-purpose tool, but in the merged schema neither can be
// unconditionally required without wrongly forcing the *other* mode's
// caller to also supply it. Requiredness is still enforced at runtime,
// per mode, by hardenPrepare/errorReportPrepare themselves — unchanged.
//
// Step and Operation carry a genuine tag conflict between the two source
// structs: HardenPrepareIn tags them omitempty (optional — harden mode
// never required them), ErrorReportPrepareIn does not (required — checked
// by errorReportPrepare). Since this is one merged field per name, one tag
// wins; omitempty was chosen so the schema doesn't overconstrain harden
// mode. As with FailureText/Error above, error_report mode's actual
// requiredness check is unaffected: errorReportPrepare still rejects a
// missing step/operation at runtime.
type PrepareOrchestratorIn struct {
	// Mode selects which prepare pipeline runs: "harden" or "error_report".
	Mode string `json:"mode" jsonschema:"enum=harden,enum=error_report" jsonschema_description:"Which prepare pipeline runs: \"harden\" or \"error_report\"."`

	// --- shared across both modes ---
	Skill      string `json:"skill" jsonschema_description:"Name of the skill that was executing when the failure occurred."`
	Step       string `json:"step,omitempty" jsonschema_description:"Pipeline step that was executing when the failure occurred, if applicable."`
	Operation  string `json:"operation,omitempty" jsonschema_description:"Operation being attempted when the failure occurred."`
	ErrorType  string `json:"errorType,omitempty" jsonschema_description:"Classification of the error, if known."`
	UserIntent string `json:"userIntent,omitempty" jsonschema_description:"What the user was trying to accomplish."`
	ArgsString string `json:"argsString,omitempty" jsonschema_description:"Raw argument string the skill/command was invoked with."`

	// --- harden mode only (HardenPrepareIn) ---
	FailureText     string `json:"failureText,omitempty" jsonschema_description:"Harden mode only. Raw failure text/output to analyze."`
	ExitCode        string `json:"exitCode,omitempty" jsonschema_description:"Harden mode only. Process exit code observed at failure."`
	FromIssue       string `json:"fromIssue,omitempty" jsonschema_description:"Harden mode only. Source issue number/reference this hardening pass is derived from, if any."`
	SkipConfigCheck bool   `json:"skipConfigCheck,omitempty" jsonschema_description:"Harden mode only. Skips the config-version auto-migration gate normally run before preflight checks."`

	// --- error_report mode only (ErrorReportPrepareIn) ---
	Error                  string `json:"errorText,omitempty" jsonschema_description:"Error_report mode only. Raw error text to report."`
	ExitOrHTTPCode         string `json:"exitOrHttpCode,omitempty" jsonschema_description:"Error_report mode only. Process exit code or HTTP status observed at failure."`
	SuggestedInvestigation string `json:"suggestedInvestigation,omitempty" jsonschema_description:"Error_report mode only. Suggested next steps for investigating the failure, included in the drafted issue."`

	// --- harden mode optional: history context ---
	// HistoryPath, when set, points to .sdlc-v2/history/. The manifest
	// includes recent run records as additional evidence for hardening
	// proposals. The open deferred items come from the item directory of the
	// active worktree, with or without this input.
	HistoryPath string `json:"historyPath,omitempty" jsonschema_description:"Harden mode only. Path to .sdlc-v2/history/. When set, the manifest includes recent run records. The open deferred items come from .sdlc-v2/items/ of the active worktree, with or without this input. An item file or a directory that cannot be read is no error: readErrors names it, and the manifest has its other sections."`

	// catalog lists the registered MCP tools. It is unexported, so it is not
	// in the input schema; the handler sets it to the server at call time, and
	// toHardenPrepareIn copies it for the dead-reference scan.
	catalog toolCatalog
}

// PrepareOrchestratorOut is prepare_orchestrator's output: the path to the
// written manifest (the orchestrator agent reads it by file, as both source
// tools already did), plus the Mode that was actually run.
//
// CustomInstructions is set in harden mode only. It is the same map that the
// manifest file carries under customInstructions. PreflightFindingCount is the
// number of pre-flight findings in the harden manifest (0 in error_report
// mode). Next is the step after the call, in both modes.
//
// SimilarIssues is set in error_report mode only. It holds the open issues
// whose title starts with "[<skill>]": a pointer to an empty slice when no
// issue matches or the search was skipped, and nil (so the key is absent) in
// harden mode. SimilarIssuesNote says why the search was skipped.
type PrepareOrchestratorOut struct {
	ManifestPath          string              `json:"manifestPath"`
	Mode                  string              `json:"mode"`
	CustomInstructions    map[string][]string `json:"customInstructions,omitempty"` // harden mode only
	PreflightFindingCount int                 `json:"preflightFindingCount"`        // harden mode only; 0 in error_report mode
	SimilarIssues         *[]ghx.Issue        `json:"similarIssues,omitempty"`      // error_report mode only; [] when no match
	SimilarIssuesNote     string              `json:"similarIssuesNote,omitempty"`  // error_report mode only; set when the search was skipped
	Next                  string              `json:"next"`                         // no omitempty: guardrail mcp-output-drives-behavior
}

// prepareNextHarden is the Next text that prepare_orchestrator returns in
// harden mode.
const prepareNextHarden = "Print customInstructions as the harden instruction block, then dispatch sdlc:harden-orchestrator with manifestPath."

// prepareNextErrorReport is the Next text that prepare_orchestrator returns in
// error_report mode.
const prepareNextErrorReport = "Dispatch sdlc:error-report-orchestrator with manifestPath."

// hardenOutToPrepareOut copies every HardenPrepareOut field that a skill reads
// into the prepare_orchestrator output. When the manifest holds pre-flight
// findings, Next also says that the harden orchestrator drafts their repair
// proposals first.
func hardenOutToPrepareOut(out HardenPrepareOut, mode string) PrepareOrchestratorOut {
	next := prepareNextHarden
	if out.PreflightFindingCount > 0 {
		next += fmt.Sprintf(" %d pre-flight findings: the harden orchestrator drafts repair proposals for them first.", out.PreflightFindingCount)
	}
	if len(out.DeadReferenceSkips) > 0 {
		next += " Dead-reference check skipped: " + strings.Join(out.DeadReferenceSkips, "; ") + "."
	}
	return PrepareOrchestratorOut{
		ManifestPath:          out.ManifestPath,
		Mode:                  mode,
		CustomInstructions:    out.CustomInstructions,
		PreflightFindingCount: out.PreflightFindingCount,
		Next:                  next,
	}
}

// errorReportOutToPrepareOut copies every ErrorReportPrepareOut field that a
// skill reads into the prepare_orchestrator output. SimilarIssues is always
// set (to [] when nothing matches or when the search was skipped). Next keeps
// the base text for a search that ran and found nothing. When SimilarIssues
// holds issues, Next also says that the error-report skill offers them before
// a new issue. When the search was skipped, Next ends with the skip note, so a
// skipped search does not read as "no match".
func errorReportOutToPrepareOut(out ErrorReportPrepareOut, mode string) PrepareOrchestratorOut {
	similar := out.SimilarIssues
	if similar == nil {
		similar = []ghx.Issue{}
	}
	next := prepareNextErrorReport
	if len(similar) > 0 {
		next += fmt.Sprintf(" After Step 6, Step 6b offers the %d similar open issue(s) before a new issue.", len(similar))
	}
	if note := out.SimilarIssuesNote; note != "" {
		// The note starts with a lowercase word; the sentence in Next starts
		// with a capital letter.
		next += " " + strings.ToUpper(note[:1]) + note[1:]
	}
	return PrepareOrchestratorOut{
		ManifestPath:      out.ManifestPath,
		Mode:              mode,
		SimilarIssues:     &similar,
		SimilarIssuesNote: out.SimilarIssuesNote,
		Next:              next,
	}
}

// ---------------------------------------------------------------------------
// Field mapping (pure, unit-testable in isolation from worktree/filesystem
// state — see prepare_orchestrator_test.go's field-fidelity tests)
// ---------------------------------------------------------------------------

// toHardenPrepareIn maps the harden-relevant subset of PrepareOrchestratorIn
// onto HardenPrepareIn. Every HardenPrepareIn field must be assigned here.
func toHardenPrepareIn(in PrepareOrchestratorIn) HardenPrepareIn {
	return HardenPrepareIn{
		FailureText:     in.FailureText,
		Skill:           in.Skill,
		Step:            in.Step,
		Operation:       in.Operation,
		ExitCode:        in.ExitCode,
		ErrorType:       in.ErrorType,
		UserIntent:      in.UserIntent,
		ArgsString:      in.ArgsString,
		FromIssue:       in.FromIssue,
		SkipConfigCheck: in.SkipConfigCheck,
		catalog:         in.catalog,
	}
}

// toErrorReportPrepareIn maps the error_report-relevant subset of
// PrepareOrchestratorIn onto ErrorReportPrepareIn. Every ErrorReportPrepareIn
// field must be assigned here.
func toErrorReportPrepareIn(in PrepareOrchestratorIn) ErrorReportPrepareIn {
	return ErrorReportPrepareIn{
		Skill:                  in.Skill,
		Step:                   in.Step,
		Operation:              in.Operation,
		Error:                  in.Error,
		ExitOrHTTPCode:         in.ExitOrHTTPCode,
		ErrorType:              in.ErrorType,
		UserIntent:             in.UserIntent,
		ArgsString:             in.ArgsString,
		SuggestedInvestigation: in.SuggestedInvestigation,
	}
}

// ---------------------------------------------------------------------------
// Dispatch
// ---------------------------------------------------------------------------

// prepareOrchestrator is prepare_orchestrator's dispatcher: it switches on
// Mode and delegates to the existing, unchanged hardenPrepare/
// errorReportPrepare core functions. Split out from RegisterPrepareOrchestratorTools
// so the mode-validation and field-mapping logic can be unit tested without
// standing up an MCP server/client.
func prepareOrchestrator(in PrepareOrchestratorIn) (PrepareOrchestratorOut, error) {
	switch in.Mode {
	case "harden":
		root, err := worktree.MainRoot()
		if err != nil {
			return PrepareOrchestratorOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
				Suggestion: "Verify the sdlc MCP server's working directory is inside a git repository (git worktree list must succeed there), then retry prepare_orchestrator with mode harden.",
				Cause:      err,
			}
		}
		// root is used for pipeline state and skill recommendations;
		// guardrails come from contentRoot (the active worktree).
		contentRoot := activeWorktreeRootSafe()
		if contentRoot == "" {
			contentRoot = root
		}
		out, err := hardenPrepare(root, contentRoot, toHardenPrepareIn(in))
		if err != nil {
			return PrepareOrchestratorOut{}, err
		}

		// Inject history context into the manifest when historyPath is
		// provided (or auto-resolved from root).
		histPath := in.HistoryPath
		if histPath == "" {
			histPath = paths.HistoryDir(root)
		}
		// Non-fatal: history is extra evidence, so a failure does not block
		// the harden run. It is never silent: Next says what went wrong.
		po := hardenOutToPrepareOut(out, in.Mode)
		readErrs, err := injectHardenHistory(out.ManifestPath, histPath, contentRoot)
		po.Next += hardenHistoryNote(readErrs, err)
		return po, nil

	case "error_report":
		root, err := worktree.MainRoot()
		if err != nil {
			return PrepareOrchestratorOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
				Suggestion: "Verify the sdlc MCP server's working directory is inside a git repository (git worktree list must succeed there), then retry prepare_orchestrator with mode error_report.",
				Cause:      err,
			}
		}
		out, err := errorReportPrepare(root, toErrorReportPrepareIn(in))
		if err != nil {
			return PrepareOrchestratorOut{}, err
		}
		return errorReportOutToPrepareOut(out, in.Mode), nil

	default:
		return PrepareOrchestratorOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("mode: invalid value %q — must be \"harden\" or \"error_report\"", in.Mode),
			Suggestion: "Set mode to \"harden\" to draft hardening proposals after an SDLC pipeline failure, or to \"error_report\" to draft a tooling-error issue, then retry.",
		}
	}
}

// ---------------------------------------------------------------------------
// History injection for harden manifests
// ---------------------------------------------------------------------------

// hardenHistoryNote is the text that prepare_orchestrator adds to Next for
// the result of injectHardenHistory. It is "" when the history was added
// with no read error.
func hardenHistoryNote(readErrs []string, err error) string {
	if err != nil {
		return fmt.Sprintf(" History was not added to the manifest: %s.", err.Error())
	}
	if len(readErrs) > 0 {
		return fmt.Sprintf(" The history store could not be read, so the manifest's history section may miss runs or open deferred items (history.readErrors): %s.", strings.Join(readErrs, "; "))
	}
	return ""
}

// injectHardenHistory reads the recent run records of the history store at
// histPath and the open deferred items of the item store of the worktree at
// worktreeRoot. It patches the manifest JSON at manifestPath with a "history"
// section that holds both.
//
// The items are read also when histPath has no files. A read error of
// runs.jsonl, of one item file or of the item directory does not stop the
// patch: its text goes into history.readErrors and is returned in readErrs, so
// a store that cannot be read never looks like an empty one. err is set only
// when the manifest itself cannot be read, parsed or written. The write is
// atomic, so on error the manifest is unchanged.
func injectHardenHistory(manifestPath, histPath, worktreeRoot string) (readErrs []string, err error) {
	w := history.NewFileWriter(histPath)

	runs, runsErr := w.ReadRecentRuns(10)
	if runsErr != nil {
		readErrs = append(readErrs, runsErr.Error())
	}
	openDeferred, skipped, deferredErr := deferredRows(worktreeRoot)
	for _, s := range skipped {
		readErrs = append(readErrs, items.MaskLine(s))
	}
	if deferredErr != nil {
		readErrs = append(readErrs, items.MaskLine(deferredErr.Error())+". "+itemsRecovery(deferredErr))
		openDeferred = []history.DeferredIssue{}
	}

	if len(runs) == 0 && len(openDeferred) == 0 && len(readErrs) == 0 {
		return nil, nil // nothing to inject
	}

	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return readErrs, err
	}

	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return readErrs, err
	}

	histSection := map[string]any{}
	if len(runs) > 0 {
		histSection["recentRuns"] = runs
	}
	// The list is never nil, so the manifest shows [] and not null.
	histSection["openDeferred"] = openDeferred
	if len(readErrs) > 0 {
		histSection["readErrors"] = readErrs
	}
	manifest["history"] = histSection

	return readErrs, fsx.AtomicWriteJSON(manifestPath, manifest)
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterPrepareOrchestratorTools registers prepare_orchestrator, replacing
// the former standalone harden_prepare and error_report_prepare tools.
func RegisterPrepareOrchestratorTools(s *mcpserver.Server) {
	mcpserver.Register(s, "prepare_orchestrator",
		"INTERNAL — called by sdlc skills only. Pre-compute either the harden-orchestrator or error-report-orchestrator manifest, selected via mode (\"harden\" or \"error_report\"). harden mode covers failure details, guardrail/dimension/copilot surfaces, pipeline state, and repository context after an SDLC pipeline failure. error_report mode covers calling-skill error context plus repository/branch environment fields for a tooling-error report. Writes the manifest to a temp file and returns its path. harden mode also returns customInstructions: the [harden.instructions] lists from config.toml, one list for each proposal surface. An invalid list fails with a DomainError that names the key. harden mode also returns preflightFindingCount. A pre-flight finding does not stop the call: the findings are written to the manifest. Only a config read or parse error, or a review-dimensions directory that cannot be read, stops the call. mode harden also runs `git ls-files` and reads skill SKILL.md files to list dead references in rules. The manifest lists them in surfaces.deadReferences. error_report mode also runs gh issue list once (labels tooling-error and the skill, open issues, limit 10) and returns similarIssues: the issues whose title starts with [<skill>]. A gh failure does not fail the call: similarIssues is [] and similarIssuesNote says why. When the search was skipped, next ends with that note. Both modes return next: the step after the call.",
		mcpserver.Annotations{
			Title:       "Write orchestrator manifest",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in PrepareOrchestratorIn) (PrepareOrchestratorOut, error) {
			in.catalog = s
			return prepareOrchestrator(in)
		},
	)
}
