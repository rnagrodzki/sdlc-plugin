// pr.go implements the pr skill's MCP tools: pr_prepare (gh-auth +
// config-check + branch-guard + JIRA-detection + template-load preflight)
// and pr_apply (KD14 executor: gh pr create/edit for the current branch).
// It also keeps prValidateBodyCore (PR body vs. template section-presence
// check), which used to back a standalone pr_validate_body tool here and
// is now reused by validate's "pr_body" action (internal/tools/validators.go).
//
// Scope fence (task 25): pr_prepare mirrors scripts/skill/pr.js's
// gh-auth-preflight + config-check + branch-guard + JIRA-detection +
// template-load slice (main()'s Steps up to and including Step 4), plus
// version diagnostics (bump options, tags, commits since tag) when a
// version config exists — see prVersionDiagnosticsWith. It does
// NOT port getCommitsStructured, getDiffStat/getDiffContent,
// getRemoteState/pushToRemote, fetchRepoLabels, or base-branch resolution
// (Step 5 onward) — none of those primitives exist elsewhere in this Go
// port, and building them was ruled out of scope for this task.
package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/branch"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/jirakeys"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/prtemplate"
	"github.com/rnagrodzki/sdlc-plugin/internal/version"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// pr_prepare
// ---------------------------------------------------------------------------

// PRPrepareIn is the input for pr_prepare.
//
// ExpectedBranch is a disclosed addition beyond the fact sheet's literal
// Contract example (PRPrepareIn{SkipConfigCheck bool}): the branch-guard
// hard gate is explicitly in-scope for this task, and
// branch.ValidateExpectedBranch is dead code without something to compare
// the current branch against — this mirrors pr.js's --expected-branch flag.
type PRPrepareIn struct {
	SkipConfigCheck bool   `json:"skipConfigCheck" jsonschema_description:"Skips the config-version auto-migration gate normally run before preflight checks, and the move of personal keys (such as pr.expectedAccount) from config.toml to local.toml that runs with it. Set only when the caller has already verified or migrated the config."`
	ExpectedBranch  string `json:"expectedBranch,omitempty" jsonschema_description:"Branch the caller expects to be on. When set, the current branch is validated against it and the branch-guard hard gate rejects a mismatch."`
}

// PRAccountRow is a JSON-friendly projection of ghx.Account (which carries
// no JSON tags of its own).
type PRAccountRow struct {
	Login  string `json:"login"`
	Active bool   `json:"active"`
}

// PRAuthDiagnostics carries the recovery-shaped diagnostic fields pr_prepare
// embeds whenever the gh-auth preflight fails (fact sheet Gap 2b, KD16
// "recover fold"). These field names are a direct synthesis — modeled on
// lib/git.js's recoverGhAccountForRepo output shape (candidate accounts, a
// matched account, switch/login hints) — not a literal port, because
// recoverGhAccountForRepo only runs post-failure against a live `gh pr
// create` permission-error string, which hasn't happened yet at prepare
// time. See buildAuthDiagnosticsWith.
type PRAuthDiagnostics struct {
	Owner          string         `json:"owner,omitempty"`
	Candidates     []PRAccountRow `json:"candidates,omitempty"`
	MatchedAccount string         `json:"matchedAccount,omitempty"`
	SwitchHint     string         `json:"switchHint,omitempty"`
	LoginHint      string         `json:"loginHint,omitempty"`
}

// PRTemplateOut is a JSON-friendly projection of prtemplate.Template.
type PRTemplateOut struct {
	Path     string   `json:"path,omitempty"`
	Legacy   bool     `json:"legacy,omitempty"`
	Headings []string `json:"headings,omitempty"`
	Content  string   `json:"content,omitempty"`
}

// PRPrepareOut is the output of pr_prepare. Every JS writeOutput(...,1)
// early-return in pr.js's main() becomes a (PRPrepareOut, nil) return here
// (KD5/KD3: domain-level preflight failures are payload, not a non-nil Go
// error) — a non-nil error is reserved for infra failures. Unlike pr.js,
// which writes a fresh, minimal JSON object literal at each early return,
// this port's PRPrepareOut keeps every field already computed before the
// failure point (e.g. an account-mismatch failure still carries
// GHAuthenticated/ActiveAccount) — a disclosed, additive difference from
// the source's per-branch payload shapes; omitempty keeps the wire size
// close to what each branch would emit.
type PRPrepareOut struct {
	OK             bool     `json:"ok"`
	Errors         []string `json:"errors,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	NeedsMigration bool     `json:"needsMigration,omitempty"`

	GHAuthenticated bool   `json:"ghAuthenticated"`
	ActiveAccount   string `json:"activeAccount,omitempty"`
	ExpectedAccount string `json:"expectedAccount,omitempty"`
	AccountMismatch bool   `json:"accountMismatch"`
	// TokenExpired is always false: distinguishing an expired token from
	// "never logged in" would require inspecting gh auth status's stderr
	// text, which ghx.AuthProbe cannot do (see its doc comment). Field is
	// kept for output-shape parity with pr.js.
	TokenExpired bool `json:"tokenExpired"`

	RepoAccessProbed bool  `json:"repoAccessProbed"`
	RepoAccessible   *bool `json:"repoAccessible,omitempty"`
	RepoAccessStatus *int  `json:"repoAccessStatus,omitempty"`

	Diagnostics *PRAuthDiagnostics `json:"diagnostics,omitempty"`

	CurrentBranch      string                    `json:"currentBranch,omitempty"`
	UncommittedChanges bool                      `json:"uncommittedChanges,omitempty"`
	DirtyFiles         []string                  `json:"dirtyFiles,omitempty"`
	BranchGuard        *branch.BranchGuardResult `json:"branchGuard,omitempty"`
	// NeedsPush reports whether pr_apply will need to push the current
	// branch before it can create/edit the PR: true when no upstream is
	// configured yet, or when HEAD is ahead of its upstream by one or more
	// commits. pr_prepare only reports this — the push itself happens in
	// pr_apply, since prepare is read-only.
	NeedsPush bool `json:"needsPush"`

	JiraTicket string         `json:"jiraTicket,omitempty"`
	Template   *PRTemplateOut `json:"template,omitempty"`

	// CommitsSinceBase lists this branch's own commit subjects, oldest first,
	// since it diverged from the repo's default branch — always computed
	// (unlike the version-config-gated fields below) so a freshly dispatched
	// drafting agent (no conversation memory of earlier commits, e.g. ship's
	// Agent-dispatched pr step) has ground truth for the PR body instead of
	// only whatever commit it happens to see last.
	CommitsSinceBase []string `json:"commitsSinceBase,omitempty"`

	// ReleaseIntentMode is the release intent: the [pr] releaseIntent setting,
	// or with the key absent the result of [version] (readReleaseIntent). It sits
	// outside the version block: repos with no release pipeline usually have no
	// [version].
	ReleaseIntentMode string `json:"releaseIntentMode,omitempty" jsonschema_description:"Release intent from .sdlc-v2/config.toml. A [pr] releaseIntent value always wins. With the key absent it is \"off\" when [version] turns releases off (tag.enabled and versionFile.enabled are false, and changelog.enabled is not true), else \"ask\". \"ask\": decide a release level. \"off\": send no release fields to pr_apply. Empty when the call stopped before the config read or the read failed (see errors)."`

	// Version diagnostics — populated only when the project has a version
	// config section (cfg.Version != nil) that does not turn releases off. All
	// pointer/slice fields use omitempty so they vanish from the wire when the
	// diagnostics do not run. The two bools stay false then.
	VersionSource       *VersionSourceInfo          `json:"versionSource,omitempty" jsonschema_description:"Where the current version comes from: path, type and version. This field and the version fields after it are absent (changelogExists and onDefaultBranch are false) when the config has no [version] section, when [version] turns releases off, or when the config cannot be read."`
	BumpOptions         []VersionBumpOption         `json:"bumpOptions,omitempty" jsonschema_description:"One entry for each release level, with the version that it gives. Absent when the version diagnostics do not run (see versionSource)."`
	Tags                *VersionTagInfo             `json:"tags,omitempty" jsonschema_description:"Release tags of the repo: all, atHead, latest and tagPrefix. Absent when the version diagnostics do not run (see versionSource)."`
	CommitsSinceTag     []string                    `json:"commitsSinceTag,omitempty" jsonschema_description:"git log --oneline lines since the last release tag. Absent when the version diagnostics do not run (see versionSource)."`
	ConventionalSummary *VersionConventionalSummary `json:"conventionalSummary,omitempty" jsonschema_description:"Count of breaking, feat, fix and other commits since the last release tag, and the suggested level. Absent when the version diagnostics do not run (see versionSource)."`
	ChangelogExists     bool                        `json:"changelogExists" jsonschema_description:"True when the changelog file exists. Always false when the version diagnostics do not run (see versionSource): then it does not tell if the file exists."`
	Idempotency         *VersionIdempotency         `json:"idempotency,omitempty" jsonschema_description:"alreadyBumped and tagAtHead: whether HEAD already has a release. Absent when the version diagnostics do not run (see versionSource)."`
	VersionDivergence   *DivergenceInfo             `json:"versionDivergence,omitempty" jsonschema_description:"The version in the file and the version of the latest tag, when they differ. Absent when they agree or when the version diagnostics do not run (see versionSource)."`
	ExistingRCs         map[string][]string         `json:"existingRCs,omitempty" jsonschema_description:"Map from a bump result version to its existing release candidate tags. Absent when the version diagnostics do not run (see versionSource)."`
	VersionConfig       *VersionConfigInfo          `json:"versionConfig,omitempty" jsonschema_description:"The resolved [version] section. Absent when the version diagnostics do not run (see versionSource)."`
	DefaultBranch       string                      `json:"defaultBranch,omitempty" jsonschema_description:"The detected default branch. Absent when the version diagnostics do not run (see versionSource)."`
	OnDefaultBranch     bool                        `json:"onDefaultBranch" jsonschema_description:"True when the current branch is the default branch. Always false when the version diagnostics do not run (see versionSource)."`

	// Style carries the plugin-wide communication style (via chatStyleFor)
	// so the pr skill renders preflight results and questions
	// in chat consistently. Filled on every successful call, including every
	// early-gate return (config migration failure, auth failure, account
	// mismatch, branch guard, protected branch) — none of those are Go
	// errors, so they count as successful calls per the contract.
	Style ChatStyle `json:"style"`

	Next string `json:"next"`
}

// prReleaseFields lists the pr_apply release fields, in input order, with a
// test for whether a call sets each one. skipReleaseCheck counts only when
// true. It is the one list of these names: prReleaseFieldNames, the pr_apply
// warning and the pr_apply tool description all come from it.
var prReleaseFields = []struct {
	name  string
	isSet func(PRApplyIn) bool
}{
	{"releaseLevel", func(in PRApplyIn) bool { return in.ReleaseLevel != "" }},
	{"releasePreRelease", func(in PRApplyIn) bool { return in.ReleasePreRelease != "" }},
	{"releaseSource", func(in PRApplyIn) bool { return in.ReleaseSource != "" }},
	{"releaseNotes", func(in PRApplyIn) bool { return in.ReleaseNotes != "" }},
	{"skipReleaseCheck", func(in PRApplyIn) bool { return in.SkipReleaseCheck }},
	{"skipReleaseReason", func(in PRApplyIn) bool { return in.SkipReleaseReason != "" }},
}

// prReleaseFieldNames lists the names of prReleaseFields, in input order.
var prReleaseFieldNames = func() []string {
	names := make([]string, len(prReleaseFields))
	for i, f := range prReleaseFields {
		names[i] = f.name
	}
	return names
}()

// prPrepareNext derives the next-step guidance for a PRPrepareOut, keyed off
// its outcome: AccountMismatch (switch account), any other error (fix and
// retry), or success (proceed to pr_apply, with version context folded in
// when version diagnostics are present). Mirrors the summary-assembly
// pattern formerly implemented by the standalone version tool's
// versionPrepareSummary, now inlined here.
func prPrepareNext(out PRPrepareOut) string {
	if out.AccountMismatch {
		return "Switch GitHub account, then call pr_prepare again."
	}
	if len(out.Errors) > 0 {
		return "Fix the errors above, then call pr_prepare again."
	}
	if out.ReleaseIntentMode == config.ReleaseIntentOff {
		return fmt.Sprintf("Call pr_apply with title and body. The release intent is %q: send no release fields (%s).",
			config.ReleaseIntentOff, strings.Join(prReleaseFieldNames, ", "))
	}
	base := "Call pr_apply with title, body, and release fields."
	if out.Idempotency != nil && out.Idempotency.AlreadyBumped {
		return fmt.Sprintf("%s Version already bumped at HEAD (tag %s); omit release fields.", base, out.Idempotency.TagAtHead)
	}
	if out.VersionConfig != nil && !out.OnDefaultBranch {
		return fmt.Sprintf("%s PR targets %s — release fields must be forwarded to ship for the release label to be applied on merge.", base, out.DefaultBranch)
	}
	if out.ConventionalSummary != nil && out.ConventionalSummary.Suggest != "" {
		return fmt.Sprintf("%s Suggested release level: %s.", base, out.ConventionalSummary.Suggest)
	}
	return base
}

// ---------------------------------------------------------------------------
// prRuntime — dependency-injection struct for prPrepareCore / prApplyCore
// ---------------------------------------------------------------------------

// prRuntime holds function fields wrapping every external dependency called by
// prPrepareCore, prApplyCore, and their helpers. Tests inject mocks through
// prRuntime; production code uses defaultPRRuntime.
type prRuntime struct {
	ghPRForBranch         func(dir string) ghx.PRMetadata
	ghPRCreate            func(dir, title, body string, opts prCreateOpts) (string, error)
	ghPREdit              func(dir string, num int, title, body string) (string, error)
	ghLabelList           func(dir string) ([]string, error)
	ghLabelCreate         func(dir, name, color, desc string) error
	ghAuthProbe           func(dir, host string) ghx.AuthProbeResult
	ghRepoAccessProbe     func(dir, owner, repo, host string) ghx.RepoAccessResult
	ghGetAccounts         func(dir, host string) ([]ghx.Account, error)
	gitCurrentBranch      func(dir string) (string, error)
	gitStatus             func(dir string) (string, error)
	gitFetchTags          func(dir string) error
	gitTagList            func(dir string) ([]string, error)
	gitAllSemverTags      func(dir string) ([]string, error)
	gitDefaultBranch      func(dir string) (string, error)
	gitBaseBranch         func(dir, configured string) (string, error)
	gitTagsAtHead         func(dir string) ([]string, error)
	execRun               func(name string, args []string, opts execx.Options) (string, error)
	configRead            func(root string) (*config.Config, error)
	configReadSection     func(root, section string) (map[string]any, error)
	versionDetect         func(root, path, fileType string) (*version.VersionFile, error)
	configMigrateVerify   func(root string) error
	configMoveKeys        func(root string) ([]string, error)
	branchValidate        func(current, expected string) branch.BranchGuardResult
	jiraExtract           func(branchName string) string
	templateResolve       func(root string) (*prtemplate.Template, error)
	gitPushSetUpstream    func(dir, remote string) error
	gitRemoteTrackingSHA  func(dir, remote, branchName string) (string, bool, error)
	gitPushForceWithLease func(dir, remote string, lease gitx.Lease) error
	gitHasUpstream        func(dir string) (bool, error)
	gitCommitsAhead       func(dir string) (int, error)
	gitLogSinceTag        func(dir string) ([]string, error)
}

// defaultPRRuntime wires prRuntime to the real package-level implementations.
var defaultPRRuntime = prRuntime{
	ghPRForBranch:       ghx.PRForBranch,
	ghPRCreate:          ghx.PRCreate,
	ghPREdit:            ghx.PREdit,
	ghLabelList:         ghx.LabelList,
	ghLabelCreate:       ghx.LabelCreate,
	ghAuthProbe:         ghx.AuthProbe,
	ghRepoAccessProbe:   ghx.RepoAccessProbe,
	ghGetAccounts:       ghx.GetAccounts,
	gitCurrentBranch:    gitx.CurrentBranch,
	gitStatus:           gitx.Status,
	gitFetchTags:        gitx.FetchTags,
	gitTagList:          gitx.TagList,
	gitAllSemverTags:    gitx.AllSemverTags,
	gitDefaultBranch:    gitx.DefaultBranch,
	gitBaseBranch:       gitx.BaseBranch,
	gitTagsAtHead:       gitx.TagsAtHead,
	execRun:             execx.Run,
	configRead:          config.Read,
	configReadSection:   config.ReadSection,
	versionDetect:       version.DetectAt,
	configMigrateVerify: configmigrate.Verify,
	configMoveKeys:      configmigrate.MigrateMovedKeys,
	branchValidate:      branch.ValidateExpectedBranch,
	jiraExtract: func(branchName string) string {
		return detectJiraTicket(branchName, nil)
	},
	templateResolve:       prtemplate.Resolve,
	gitPushSetUpstream:    gitx.Push,
	gitRemoteTrackingSHA:  gitx.RemoteTrackingSHA,
	gitPushForceWithLease: gitx.PushForceWithLease,
	gitHasUpstream:        gitx.HasUpstream,
	gitCommitsAhead:       gitx.CommitsAhead,
	gitLogSinceTag:        prGitLogSinceTag,
}

// buildAuthDiagnosticsWith synthesizes the PRAuthDiagnostics block for a
// gh-auth failure. wantLogin, when non-empty, is the login we'd like an
// already-authenticated local account to match (the configured
// expectedAccount for a mismatch, nothing for an access-denial); owner is
// the repo owner (access-denial case only); suggested is a fallback account
// list already gathered by a probe (e.g. RepoAccessResult.SuggestedAccounts)
// used only if GetAccounts itself comes back empty.
func buildAuthDiagnosticsWith(rt prRuntime, workDir, wantLogin, owner string, suggested []string) *PRAuthDiagnostics {
	// ghx.GetAccounts, unlike ghx.AuthProbe/ghx.RepoAccessProbe, does not
	// default an empty host to "github.com" itself (it looks up the raw
	// `gh auth status --json hosts` map by the exact key given) — default
	// it here so this call is consistent with the other two probes.
	accounts, _ := rt.ghGetAccounts(workDir, "github.com")
	rows := make([]PRAccountRow, 0, len(accounts))
	for _, a := range accounts {
		rows = append(rows, PRAccountRow{Login: a.Login, Active: a.Active})
	}
	if len(rows) == 0 {
		for _, login := range suggested {
			rows = append(rows, PRAccountRow{Login: login})
		}
	}

	diag := &PRAuthDiagnostics{Owner: owner, Candidates: rows}
	if wantLogin != "" {
		if match := ghx.SelectAccountForOwner(wantLogin, accounts); match != nil {
			diag.MatchedAccount = match.Login
		}
		diag.SwitchHint = fmt.Sprintf("gh auth switch --user %s", wantLogin)
	}
	if diag.MatchedAccount == "" {
		diag.LoginHint = "gh auth login --hostname github.com"
	}
	return diag
}

// prVersionDiagnostics holds the version-related fields gathered by
// prVersionDiagnosticsWith, ready to be merged into PRPrepareOut.
type prVersionDiagnostics struct {
	VersionSource       *VersionSourceInfo
	BumpOptions         []VersionBumpOption
	Tags                *VersionTagInfo
	CommitsSinceTag     []string
	ConventionalSummary *VersionConventionalSummary
	ChangelogExists     bool
	Idempotency         *VersionIdempotency
	VersionDivergence   *DivergenceInfo
	ExistingRCs         map[string][]string
	VersionConfig       *VersionConfigInfo
	DefaultBranch       string
	OnDefaultBranch     bool
}

// prVersionDiagnosticsWith gathers version diagnostic fields from the
// project's config, tags, and commits. Mirrors the version-diagnostics
// logic formerly implemented by the standalone version tool's
// versionPrepare, but routes all I/O through rt (mockable) and degrades
// failures to warnings instead of errors. Returns the diagnostic fields and
// any warnings accumulated during the process.
func prVersionDiagnosticsWith(rt prRuntime, mainRoot, workDir, currentBranch string, cfg *config.Config) (prVersionDiagnostics, []string) {
	var warnings []string
	diag := prVersionDiagnostics{
		BumpOptions:     []VersionBumpOption{},
		CommitsSinceTag: []string{},
		Tags: &VersionTagInfo{
			All:    []string{},
			AtHead: []string{},
		},
		Idempotency: &VersionIdempotency{},
	}

	vs := cfg.Version
	diag.VersionConfig = &VersionConfigInfo{
		PreRelease:       vs.PreRelease,
		PreReleasePolicy: vs.PreReleasePolicy,
		Method:           vs.Method,
		PushAuth:         vs.PushAuth,
		Tag:              vs.Tag,
		VersionFile:      vs.VersionFile,
		Changelog:        vs.Changelog,
	}

	isTagMode := !vs.VersionFile.Enabled
	tagEnabled := vs.Tag.Enabled
	tagPrefixFromConfig := vs.Tag.Prefix
	changelogFile := vs.Changelog.File

	// Default branch.
	defaultBranch, err := rt.gitDefaultBranch(workDir)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("defaultBranch: %s", err.Error()))
	}
	diag.DefaultBranch = defaultBranch
	diag.OnDefaultBranch = defaultBranch != "" && currentBranch == defaultBranch

	// Version source detection (file mode only — tag mode resolves below).
	var vf *version.VersionFile
	if !isTagMode {
		vf, err = rt.versionDetect(mainRoot, vs.VersionFile.Path, vs.VersionFile.FileType)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("version detection failed: %s", err.Error()))
			return diag, warnings
		}
		diag.VersionSource = &VersionSourceInfo{
			Path:    vf.Path,
			Type:    vf.Type,
			Version: vf.Version,
		}
	}

	// Fetch tags from remote (best effort).
	if fetchErr := rt.gitFetchTags(workDir); fetchErr != nil {
		warnings = append(warnings, fmt.Sprintf("fetchTags: %s", fetchErr.Error()))
	}

	// Tags (TagList for release tags, AllSemverTags for RC scanning).
	releaseTags, err := rt.gitTagList(workDir)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("tags: %s", err.Error()))
	}

	allTags, err := rt.gitAllSemverTags(workDir)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("allTags: %s", err.Error()))
	}
	if allTags != nil {
		diag.Tags.All = allTags
	}
	if len(allTags) > 0 {
		diag.Tags.Latest = allTags[0]
	}

	// Tag prefix: config > detect from tags > "v" default.
	tagPrefix := tagPrefixFromConfig
	if tagPrefix == "" && len(allTags) > 0 {
		tagPrefix = detectTagPrefix(allTags)
	}
	diag.Tags.TagPrefix = tagPrefix

	// Tag-mode version source: derive from highest semver git tag.
	if isTagMode {
		cur := prReleaseHighestTagVersion(releaseTags, tagPrefix)
		if cur == "" {
			cur = "0.0.0"
			warnings = append(warnings, "no semver tags found; defaulting to 0.0.0 for initial release")
		}
		vf = &version.VersionFile{Version: cur}
		diag.VersionSource = &VersionSourceInfo{
			Type:    "tag",
			Version: cur,
		}
	}

	// Tags at HEAD.
	atHead, err := rt.gitTagsAtHead(workDir)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("tagsAtHead: %s", err.Error()))
	} else if atHead != nil {
		diag.Tags.AtHead = atHead
	}
	if diag.Tags.All == nil {
		diag.Tags.All = []string{}
	}
	if diag.Tags.AtHead == nil {
		diag.Tags.AtHead = []string{}
	}

	// Idempotency: already bumped if semver tag at HEAD.
	if len(diag.Tags.AtHead) > 0 {
		diag.Idempotency.AlreadyBumped = true
		diag.Idempotency.TagAtHead = diag.Tags.AtHead[0]
	}

	// Bump base: max(fileVersion, highestRemoteTag).
	bumpBase := vf.Version
	highestTag := prReleaseHighestTagVersion(releaseTags, tagPrefix)
	if tagEnabled && highestTag != "" && prReleaseSemverGreater(highestTag, bumpBase) {
		diag.VersionDivergence = &DivergenceInfo{
			FileVersion: vf.Version,
			TagVersion:  highestTag,
			Message:     fmt.Sprintf("file version %s is behind remote tag %s; bump base uses tag version", vf.Version, highestTag),
		}
		warnings = append(warnings, diag.VersionDivergence.Message)
		bumpBase = highestTag
	}

	// Bump options.
	preReleasePolicy := "continue-rc"
	if vs.PreReleasePolicy != "" {
		preReleasePolicy = vs.PreReleasePolicy
	}
	bumpVF := &version.VersionFile{Version: bumpBase}
	existingRCs := make(map[string][]string)
	for _, level := range []string{"major", "minor", "patch"} {
		result, bErr := version.Bump(bumpVF, level)
		if bErr != nil {
			warnings = append(warnings, fmt.Sprintf("bump %s: %s", level, bErr.Error()))
			continue
		}
		rcNum := prReleaseFindNextRC(allTags, tagPrefix, result)
		rcNext := result + "-rc" + strconv.Itoa(rcNum)

		needle := tagPrefix + result + "-rc"
		var rcs []string
		for _, t := range allTags {
			if _, ok := prReleaseRCNumber(t, needle); ok {
				rcs = append(rcs, t)
			}
		}
		if len(rcs) > 0 {
			existingRCs[result] = rcs
		}

		suggestedPreRelease := versionSuggestedPreRelease(preReleasePolicy, len(rcs) > 0)
		diag.BumpOptions = append(diag.BumpOptions, VersionBumpOption{
			Level:               level,
			Result:              result,
			Current:             bumpBase,
			RCNext:              rcNext,
			SuggestedPreRelease: suggestedPreRelease,
		})
	}
	if len(existingRCs) > 0 {
		diag.ExistingRCs = existingRCs
	}

	// Commits since last tag.
	latestForLog := ""
	if len(releaseTags) > 0 {
		latestForLog = releaseTags[0]
	}
	if latestForLog != "" {
		logOut, logErr := rt.execRun("git", []string{
			"log", "--oneline", latestForLog + "..HEAD",
		}, execx.Options{Dir: workDir})
		if logErr != nil {
			warnings = append(warnings, fmt.Sprintf("commitsSinceTag: %s", logErr.Error()))
		} else if logOut != "" {
			diag.CommitsSinceTag = nonEmptyLines(logOut)
		}
	} else {
		logOut, logErr := rt.execRun("git", []string{
			"log", "--oneline",
		}, execx.Options{Dir: workDir})
		if logErr != nil {
			warnings = append(warnings, fmt.Sprintf("commitsSinceTag: %s", logErr.Error()))
		} else if logOut != "" {
			diag.CommitsSinceTag = nonEmptyLines(logOut)
		}
	}

	// Conventional commit summary.
	diag.ConventionalSummary = analyzeConventionalCommits(diag.CommitsSinceTag)

	// Changelog existence check.
	clFile := "CHANGELOG.md"
	if changelogFile != "" {
		clFile = changelogFile
	}
	diag.ChangelogExists = fileExists(filepath.Join(mainRoot, clFile))

	return diag, warnings
}

// prGitLogSinceTag is defaultPRRuntime's production implementation of
// prRuntime.gitLogSinceTag: commit subjects (git log --oneline) since the
// latest release tag, or full history when no release tag exists yet.
// Mirrors prVersionDiagnosticsWith's commits-since-tag block above, slimmed
// to a single error return instead of accumulating warnings — this backs
// both the skipReleaseCheck verification gate and the release-notes
// auto-generation path in prApplyCoreWith, neither of which has diagnostic
// warnings to accumulate into.
func prGitLogSinceTag(dir string) ([]string, error) {
	// Errors go back unwrapped: both callers add the "gitLogSinceTag: "
	// prefix, and gitx/execx already name the failing git command.
	tags, err := gitx.TagList(dir)
	if err != nil {
		return nil, err
	}
	args := []string{"log", "--oneline"}
	if len(tags) > 0 {
		args = append(args, tags[0]+"..HEAD")
	}
	out, err := execx.Run("git", args, execx.Options{Dir: dir})
	if err != nil {
		return nil, err
	}
	return nonEmptyLines(out), nil
}

// detectJiraTicket ports pr.js's detectJiraTicket(branchName, commits):
// the branch name wins if it contains a JIRA key; otherwise the first
// commit subject (in encounter order) that contains one wins.
//
// pr_prepare's in-scope slice (ruling 4) has no commit-gathering primitive
// (getCommitsStructured is out of scope), so its only caller always passes
// commitSubjects == nil and the commit-fallback arm below is exercised only
// by this function's own unit tests — a disclosed structurally-unreachable
// path in production, kept because it costs nothing to keep faithful and
// documents the composition pr.js actually performs.
func detectJiraTicket(branchName string, commitSubjects []string) string {
	if keys := jirakeys.Extract(branchName); len(keys) > 0 {
		return keys[0]
	}
	for _, subject := range commitSubjects {
		if keys := jirakeys.Extract(subject); len(keys) > 0 {
			return keys[0]
		}
	}
	return ""
}

// prPrepareCore is pr_prepare's core logic, separated from the MCP handler
// for testability: mainRoot anchors config/sdlc-v2 state (worktree.MainRoot),
// workDir anchors git/gh operations (worktree.ActiveRoot).
func prPrepareCore(mainRoot, workDir string, in PRPrepareIn) (PRPrepareOut, error) {
	return prPrepareCoreWith(mainRoot, workDir, in, defaultPRRuntime)
}

// prPrepareCoreWith is the parameterized form of prPrepareCore. All external
// calls go through rt, enabling mock injection in tests.
func prPrepareCoreWith(mainRoot, workDir string, in PRPrepareIn, rt prRuntime) (PRPrepareOut, error) {
	var errs, warnings []string

	// Resolved once up front: every successful return (err == nil) below
	// carries it, including every early-gate short-circuit — only the one
	// literal Go-error return (the release-marker template conflict,
	// further down) is an "error path" per the contract and skips it.
	style := chatStyleFor(mainRoot)

	// KD5 gate: hard-abort with a minimal errors-only payload on config
	// migration failure, mirroring pr.js's ensureConfigVersion short-circuit
	// (and plan.go/setup.go's own KD5 gate).
	if !in.SkipConfigCheck {
		if err := rt.configMigrateVerify(mainRoot); err != nil {
			errs = append(errs, fmt.Sprintf("config-version: %s", err.Error()))
			return PRPrepareOut{Errors: errs, NeedsMigration: true, Style: style, Next: "Fix the errors above, then call pr_prepare again."}, nil
		}
		moved, mkErr := rt.configMoveKeys(mainRoot)
		if mkErr != nil {
			errs = append(errs, mkErr.Error())
			var mk *configmigrate.MovedKeysErr
			if errors.As(mkErr, &mk) {
				errs = append(errs, mk.Suggestion())
			}
			return PRPrepareOut{Errors: errs, NeedsMigration: true, Style: style, Next: "Fix the errors above, then call pr_prepare again."}, nil
		}
		if len(moved) > 0 {
			warnings = append(warnings, configmigrate.MovedKeysWarning(moved))
		}
	}

	// gh-auth + active-account preflight (pr.js issues #234/#380).
	authProbe := rt.ghAuthProbe(workDir, "")
	out := PRPrepareOut{
		GHAuthenticated: authProbe.Authenticated,
		ActiveAccount:   authProbe.ActiveAccount,
		Style:           style,
	}

	// An absent local.toml or [github] section means "not configured"; any
	// other read failure (malformed TOML, permission error) is reported so it
	// is not mistaken for "not configured".
	githubSection, ghErr := rt.configReadSection(mainRoot, "github")
	if ghErr != nil && !errors.Is(ghErr, config.ErrNotFound) {
		warnings = append(warnings, fmt.Sprintf("%s [github] section unreadable: %s; skipping expected-account check", config.LocalFilesLabel, ghErr.Error()))
	}
	expectedAccount := ""
	if v, ok := githubSection["expectedAccount"].(string); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			expectedAccount = trimmed
		}
	}
	out.ExpectedAccount = expectedAccount

	if !authProbe.Authenticated {
		errs = append(errs, authProbe.ErrorMessage)
		out.Errors = errs
		out.Warnings = warnings
		// AC2 asks for the same account diagnostics the standalone recover
		// script produced; build them here too (not just on mismatch) so an
		// unauthenticated failure still surfaces any configured candidates.
		// wantLogin=="" means buildAuthDiagnosticsWith never finds a match,
		// so it falls through to its own default LoginHint.
		out.Diagnostics = buildAuthDiagnosticsWith(rt, workDir, "", "", nil)
		out.Next = prPrepareNext(out)
		return out, nil
	}

	accountMismatch := expectedAccount != "" && authProbe.ActiveAccount != "" &&
		!strings.EqualFold(authProbe.ActiveAccount, expectedAccount)
	out.AccountMismatch = accountMismatch
	if accountMismatch {
		errs = append(errs, ghx.FormatAccountMismatch(expectedAccount, authProbe.ActiveAccount))
		out.Errors = errs
		out.Warnings = warnings
		out.Diagnostics = buildAuthDiagnosticsWith(rt, workDir, expectedAccount, "", nil)
		out.Next = prPrepareNext(out)
		return out, nil
	}

	// Remote owner/repo, best-effort — a missing origin remote is not an
	// error, matching pr.js's parseRemoteOwner() returning null.
	owner, repo, hasRemote := "", "", false
	if originURL, err := rt.execRun("git", []string{"remote", "get-url", "origin"}, execx.Options{Dir: workDir}); err == nil && originURL != "" {
		if o, r, parseErr := ghx.ParseRemoteOwner(originURL); parseErr == nil {
			owner, repo, hasRemote = o, r, true
		}
	}

	switch {
	case expectedAccount == "" && hasRemote:
		probe := rt.ghRepoAccessProbe(workDir, owner, repo, "")
		out.RepoAccessProbed = true
		out.RepoAccessible = probe.Accessible
		out.RepoAccessStatus = probe.StatusCode
		if probe.Accessible != nil && !*probe.Accessible {
			errs = append(errs, ghx.FormatAccessDenied(authProbe.ActiveAccount, owner, repo, probe.SuggestedAccounts))
			out.Errors = errs
			out.Warnings = warnings
			out.Diagnostics = buildAuthDiagnosticsWith(rt, workDir, "", owner, probe.SuggestedAccounts)
			out.Next = prPrepareNext(out)
			return out, nil
		}
		if probe.Accessible == nil {
			msg := probe.ErrorMessage
			if msg == "" {
				msg = "network error"
			}
			warnings = append(warnings, fmt.Sprintf("Repo access probe failed (%s) — proceeding without access verification.", msg))
		}
	case expectedAccount == "" && !hasRemote:
		warnings = append(warnings, "Could not resolve expected gh account (no [github] expectedAccount in "+config.LocalFilesLabel+", no origin remote). Skipping active-account check.")
	}

	// Git state: current branch + uncommitted-changes, mirroring
	// checkGitState's currentBranch/uncommittedChanges/dirtyFiles.
	currentBranch, err := rt.gitCurrentBranch(workDir)
	if err != nil {
		errs = append(errs, err.Error())
		out.Errors = errs
		out.Warnings = warnings
		out.Next = prPrepareNext(out)
		return out, nil
	}
	out.CurrentBranch = currentBranch

	if statusRaw, statusErr := rt.gitStatus(workDir); statusErr == nil {
		var dirty []string
		for _, line := range strings.Split(statusRaw, "\n") {
			if line == "" {
				continue
			}
			if len(line) > 3 {
				dirty = append(dirty, line[3:])
			}
		}
		out.UncommittedChanges = len(dirty) > 0
		out.DirtyFiles = dirty
	}

	// Branch-guard HARD GATE (issues #347-349). Must run before the
	// protected-branch check, matching pr.js's exact ordering. JS reports
	// this as exit code 3; a rendered tool result has no analogous concept,
	// so it is represented here as a normal (non-error) payload carrying the
	// BranchGuard result — pr.js itself still emits a full JSON payload
	// (not a bare error) at this point.
	guard := rt.branchValidate(currentBranch, in.ExpectedBranch)
	out.BranchGuard = &guard
	if guard.Active && !guard.OK {
		errs = append(errs, guard.Message)
		out.Errors = errs
		out.Warnings = warnings
		out.Next = prPrepareNext(out)
		return out, nil
	}

	if currentBranch == "main" || currentBranch == "master" {
		errs = append(errs, fmt.Sprintf("You are on the %s branch. Switch to a feature branch before creating a PR.", currentBranch))
		out.Errors = errs
		out.Warnings = warnings
		out.Next = prPrepareNext(out)
		return out, nil
	}

	if out.UncommittedChanges {
		warnings = append(warnings, fmt.Sprintf("Uncommitted changes detected (%d file(s)). They will NOT be included in the PR.", len(out.DirtyFiles)))
	}

	// Upstream/push status — read-only here (prepare never pushes); informs
	// the caller whether pr_apply will need to push before it can
	// create/edit the PR. An upstream-check failure degrades to a warning
	// plus a fail-safe NeedsPush: true, matching every other diagnostic
	// failure in this function.
	if hasUpstream, upErr := rt.gitHasUpstream(workDir); upErr != nil {
		warnings = append(warnings, fmt.Sprintf("upstream check: %s", upErr.Error()))
		out.NeedsPush = true
	} else if !hasUpstream {
		out.NeedsPush = true
	} else if ahead, aheadErr := rt.gitCommitsAhead(workDir); aheadErr != nil {
		warnings = append(warnings, fmt.Sprintf("commits ahead: %s", aheadErr.Error()))
		out.NeedsPush = true
	} else {
		out.NeedsPush = ahead > 0
	}

	// JIRA ticket detection — branch-name-only in this port (see
	// detectJiraTicket's doc comment).
	out.JiraTicket = rt.jiraExtract(currentBranch)

	// Commits since base branch — always computed (no version-config gate),
	// so PR body drafting always has a ground-truth commit list to work
	// from instead of relying solely on the drafting agent's own memory.
	// Uses the configured base branch (falling back to the repo's default
	// branch when none is configured), not the plain default branch, since
	// the base branch is what the PR will actually target.
	if baseBranch, bbErr := rt.gitBaseBranch(workDir, config.GitBaseBranch(mainRoot)); bbErr != nil {
		warnings = append(warnings, fmt.Sprintf("commitsSinceBase: %s", bbErr.Error()))
	} else if baseBranch != "" && baseBranch != currentBranch {
		logOut, logErr := rt.execRun("git", []string{
			"log", "--oneline", "--reverse", baseBranch + "..HEAD",
		}, execx.Options{Dir: workDir})
		if logErr != nil {
			warnings = append(warnings, fmt.Sprintf("commitsSinceBase: %s", logErr.Error()))
		} else if logOut != "" {
			out.CommitsSinceBase = nonEmptyLines(logOut)
		}
	}

	// PR template resolution (shared with task 20's prtemplate package). A
	// resolution failure is non-fatal — it becomes a warning, not an error,
	// since it does not block the rest of the preflight's diagnostic value.
	if tmpl, tmplErr := rt.templateResolve(mainRoot); tmplErr != nil {
		warnings = append(warnings, fmt.Sprintf("PR template resolution failed: %s", tmplErr.Error()))
	} else if tmpl != nil {
		// Fail early, before any PR body is drafted, when the custom
		// template conflicts with the release markers pr_apply injects
		// automatically (prReleaseInjectMarkers below).
		if compatErr := prtemplate.ValidateReleaseCompat(tmpl.Content); compatErr != nil {
			return PRPrepareOut{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("PR template %s conflicts with the release markers pr_apply injects: %v", tmpl.Path, compatErr),
				Suggestion: "Edit the custom PR template file and delete the conflicting release-marker line; pr_apply injects release markers itself and refuses templates that already define them.",
				Cause:      compatErr,
			}
		}
		out.Template = &PRTemplateOut{
			Path:     tmpl.Path,
			Legacy:   tmpl.Legacy,
			Headings: tmpl.Headings,
			Content:  tmpl.Content,
		}
	}

	// [pr] releaseIntent: a read failure or a bad value is an error, never a guessed "ask".
	out.ReleaseIntentMode, errs = releaseIntentForList(rt.configReadSection, mainRoot, "pr_prepare", errs)

	// Version diagnostics — gated on version config presence and on releases:
	// a [version] that turns releases off has no version to report, so the
	// diagnostics are skipped with no warning. Failures degrade to warnings,
	// never errors, so they don't block the PR flow.
	// A missing config.toml means "no version config" and stays silent. Any
	// other read error (a malformed [version] section, unknown keys, bad
	// TOML) also skips diagnostics, but names the error in a warning so it
	// does not look like a project that tracks no version.
	cfg, cfgErr := rt.configRead(mainRoot)
	if cfgErr != nil && !errors.Is(cfgErr, config.ErrNotFound) {
		warnings = append(warnings, fmt.Sprintf("version config unreadable, version diagnostics skipped: %s", configErrorText(cfgErr)))
	}
	if cfgErr == nil && cfg != nil && cfg.Version != nil && !cfg.Version.ReleasesOff {
		vd, vdWarnings := prVersionDiagnosticsWith(rt, mainRoot, workDir, currentBranch, cfg)
		warnings = append(warnings, vdWarnings...)
		out.VersionSource = vd.VersionSource
		out.BumpOptions = vd.BumpOptions
		out.Tags = vd.Tags
		out.CommitsSinceTag = vd.CommitsSinceTag
		out.ConventionalSummary = vd.ConventionalSummary
		out.ChangelogExists = vd.ChangelogExists
		out.Idempotency = vd.Idempotency
		out.VersionDivergence = vd.VersionDivergence
		out.ExistingRCs = vd.ExistingRCs
		out.VersionConfig = vd.VersionConfig
		out.DefaultBranch = vd.DefaultBranch
		out.OnDefaultBranch = vd.OnDefaultBranch
	}

	out.Errors = errs
	out.Warnings = warnings
	out.OK = len(errs) == 0
	out.Next = prPrepareNext(out)
	return out, nil
}

// ---------------------------------------------------------------------------
// pr_body core (reused by validate's "pr_body" action; no longer a
// standalone MCP tool of its own — see internal/tools/validators.go)
// ---------------------------------------------------------------------------

// PRValidateBodyIn is the input for prValidateBodyCore.
type PRValidateBodyIn struct {
	Body string `json:"body"`
}

// PRValidateBodyOut is the output of prValidateBodyCore.
type PRValidateBodyOut struct {
	OK     bool     `json:"ok"`
	Errors []string `json:"errors,omitempty"`
}

// prValidateBodyCore resolves the project's PR template and checks Body
// against it via prtemplate.ValidateBody — the pr SKILL.md's
// section-presence contract, NOT pr.js's real --validate-body link
// validation (that lives in internal/links and is explicitly out of scope
// for this tool per the task's ruling). Called directly by validate's
// "pr_body" action (internal/tools/validators.go); no longer wired to its
// own MCP tool registration.
func prValidateBodyCore(root string, in PRValidateBodyIn) (PRValidateBodyOut, error) {
	tmpl, err := prtemplate.Resolve(root)
	if err != nil {
		return PRValidateBodyOut{}, &mcpserver.InfraError{
			Msg:        "resolve pr template: " + err.Error(),
			Suggestion: "Run pr_prepare, which surfaces the resolved template path or a resolution warning; fix that file, then retry validate's pr_body action.",
			Cause:      err,
		}
	}
	issues := prtemplate.ValidateBody(in.Body, tmpl)
	return PRValidateBodyOut{OK: len(issues) == 0, Errors: issues}, nil
}

// ---------------------------------------------------------------------------
// pr_apply (KD14 executor)
// ---------------------------------------------------------------------------

// PRApplyIn is the input for pr_apply.
type PRApplyIn struct {
	Title             string `json:"title" jsonschema_description:"PR title, used for gh pr create/edit."`
	Body              string `json:"body" jsonschema_description:"PR body text, used for gh pr create/edit."`
	ReleaseLevel      string `json:"releaseLevel,omitempty" jsonschema:"enum=major,enum=minor,enum=patch" jsonschema_description:"Release bump level for this PR (e.g. \"patch\"/\"minor\"/\"major\"). With the release intent \"ask\" (set in [pr] releaseIntent, or the default while [version] does not turn releases off): required unless skipReleaseCheck is true. An empty value without skipReleaseCheck is rejected so release intent is never skipped by omission; pass skipReleaseCheck: true to explicitly acknowledge no release. Whether that skip is allowed depends on the commits since the last tag — see skipReleaseCheck: release-worthy (feat/fix/breaking) commits make the skip fail in autoMode and require skipReleaseReason interactively. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings. No field is required then."`
	ReleasePreRelease string `json:"releasePreRelease,omitempty" jsonschema:"enum=rc" jsonschema_description:"Pre-release identifier to attach to the release, when releaseLevel is set and this is a pre-release. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings."`
	ReleaseNotes      string `json:"releaseNotes,omitempty" jsonschema_description:"Release notes text associated with releaseLevel. When releaseLevel is set and this is left empty, notes are auto-generated from commits since the last release tag — no longer rejected as missing. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings."`
	// ReleaseSource records who decided ReleaseLevel: "user" (explicit
	// interactive choice) or "config" (a project/ship-config default).
	// Required whenever ReleaseLevel is set — see the releaseSource
	// validation block in prApplyCoreWith.
	ReleaseSource string `json:"releaseSource,omitempty" jsonschema:"enum=user,enum=config" jsonschema_description:"Who decided releaseLevel: \"user\" (explicit interactive choice) or \"config\" (a project/ship-config default). Required whenever releaseLevel is set. In autoMode, \"user\" is always rejected — resolve to \"config\" instead of inventing a release level and labeling it \"user\" to bypass the gate. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings."`
	// AutoMode signals an unattended call (no human available to confirm
	// anything right now — e.g. /ship or /pr run with --auto). Disclosed
	// addition beyond the fact sheet's literal contract example: task 8
	// mentions "detectable via ctx or a new AutoMode bool field" and,
	// since mcpserver.Ctx carries no such signal (see register.go), this
	// mirrors the existing `Auto bool` field convention on CommitFlags
	// (commit.go) / ShipApplyIn (ship.go) rather than inventing a second
	// competing mechanism.
	AutoMode bool `json:"autoMode" jsonschema_description:"Signals an unattended call with no human available to confirm anything right now (e.g. /ship or /pr run with --auto). When true, releaseSource=\"user\" is rejected."`
	// SkipReleaseCheck acknowledges that this PR is being created/updated
	// with no release intent (ReleaseLevel empty). Without it, an empty
	// ReleaseLevel is rejected by the release-intent gate below — the
	// caller must either set ReleaseLevel or explicitly opt out via this
	// field, so a release decision is never silently skipped by omission.
	// Ignored when ReleaseLevel is set.
	//
	// It is NOT honored blindly: prApplyCoreWith verifies it against commits
	// since the last tag (via analyzeConventionalCommits). If any commit is
	// feat/fix/breaking, skipping is release-worthy and this flag alone
	// cannot authorize it — AutoMode rejects the skip outright, and
	// interactive mode additionally requires SkipReleaseReason. Only a
	// commit history classified purely as "other" passes silently.
	SkipReleaseCheck bool `json:"skipReleaseCheck,omitempty" jsonschema_description:"Explicitly acknowledges that this PR is being created/updated with no release intent (releaseLevel empty). Ignored when releaseLevel is set. Verified against commits since the last tag: if any are feat/fix/breaking, the skip is release-worthy and is hard-rejected in autoMode, or requires a non-empty skipReleaseReason interactively. Only a commit history classified purely as \"other\" passes silently. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings."`
	// SkipReleaseReason explains why this PR intentionally skips the
	// release check despite release-worthy (feat/fix/breaking) commits
	// since the last tag. Required (non-empty) only in that situation, and
	// only in interactive mode — AutoMode never allows the skip regardless
	// of any reason given. Ignored otherwise.
	SkipReleaseReason string `json:"skipReleaseReason,omitempty" jsonschema_description:"Explains why this PR intentionally skips the release check despite release-worthy (feat/fix/breaking) commits since the last tag. Required (non-empty) when skipReleaseCheck is true, releaseLevel is empty, autoMode is false, and such commits are present. Ignored otherwise. When the release intent is \"off\" this field is ignored: the call drops it and names it in warnings."`
	// Draft and Base apply only when pr_apply creates a new PR. gh pr edit
	// cannot change either one, so on the update path they are ignored and
	// named in Warnings instead.
	Draft bool   `json:"draft,omitempty" jsonschema_description:"Create the PR as a draft (gh pr create --draft). Applies only when a new PR is created; ignored with a warning when an open PR is updated."`
	Base  string `json:"base,omitempty" jsonschema_description:"Base branch for a new PR (gh pr create --base <branch>). Empty uses gh's default (the repository's default branch). Applies only when a new PR is created; ignored with a warning when an open PR is updated."`
}

// PRApplyOut is the output for pr_apply.
type PRApplyOut struct {
	URL           string             `json:"url"`
	Created       bool               `json:"created"`
	ReleaseIntent *ReleaseIntentInfo `json:"releaseIntent,omitempty" jsonschema_description:"The release intent that the call applied: level, pre-release, the label it added and the stale release labels it removed. Absent when the release intent is \"off\" (no release check ran and no release label was added) and when no release level was set."`
	Warnings      []string           `json:"warnings,omitempty" jsonschema_description:"Inputs that the call ignored, one line each: release fields sent while the release intent is \"off\" (one line that names them), and draft or base when an open PR was updated, not created. Absent when nothing was ignored."`
	Next          string             `json:"next"`
}

// prCreateOpts carries the gh pr create flags beyond title and body.
type prCreateOpts = ghx.PRCreateOpts

// ReleaseIntentInfo carries the release intent (level + pre-release) recorded
// when releaseLevel is set. It holds no version number: CI computes that at
// merge time.
type ReleaseIntentInfo struct {
	Level        string `json:"level"`
	PreRelease   string `json:"preRelease,omitempty"`
	LabelApplied string `json:"labelApplied"`
	// LabelsRemoved lists the stale release:* labels removed from the PR in
	// the same gh pr edit call that applied LabelApplied (existing-PR path
	// only; the create path always leaves this empty). Never nil —
	// prReleaseIntent sets it to an empty slice.
	LabelsRemoved []string `json:"labelsRemoved"`
	NotesInBody   bool     `json:"notesInBody"`
}

// pushWithLease pushes the current branch for pr_apply. With a remote-tracking
// ref the push uses --force-with-lease with that commit, so a rebased branch
// can replace the remote branch and a commit of another person is never lost.
// With no tracking ref it is a plain push -u. A rejected lease is a
// DomainError; any other push failure, a rejected plain push included, is an
// InfraError whose Suggestion follows the PushError kind.
func pushWithLease(rt prRuntime, workDir, remote string) error {
	branchName, err := rt.gitCurrentBranch(workDir)
	if err != nil {
		return &mcpserver.InfraError{
			Msg:        "git push: reading the current branch: " + err.Error(),
			Cause:      err,
			Suggestion: "Verify the repository is in a valid git state, then retry pr_apply.",
		}
	}
	sha, ok, err := rt.gitRemoteTrackingSHA(workDir, remote, branchName)
	if err != nil {
		return &mcpserver.InfraError{
			Msg:        fmt.Sprintf("cannot read the remote-tracking ref of %s: %s", branchName, err),
			Cause:      err,
			Suggestion: "Check the git repository, then run the pr step again.",
		}
	}
	if ok {
		err = rt.gitPushForceWithLease(workDir, remote, gitx.Lease{Branch: branchName, ExpectedSHA: sha})
	} else {
		err = rt.gitPushSetUpstream(workDir, remote)
	}
	if err == nil {
		return nil
	}
	var pe *gitx.PushError
	if ok && errors.As(err, &pe) && pe.Kind == gitx.PushKindRejected {
		return &mcpserver.DomainError{
			Msg:        fmt.Sprintf("remote branch %s changed since the last push. pr stopped.", branchName),
			Cause:      err,
			Suggestion: "Fetch the branch, review the other commits, integrate them, then run the pr step again.",
		}
	}
	return &mcpserver.InfraError{
		Msg:        "git push: " + err.Error(),
		Cause:      err,
		Suggestion: pushFailureSuggestion(err),
	}
}

// pushFailureSuggestion returns the recovery step for a failed pr_apply push.
// The step follows the PushError kind; an error that is not a PushError gets
// the manual-push step.
func pushFailureSuggestion(err error) string {
	var pe *gitx.PushError
	if !errors.As(err, &pe) {
		return "Push the current branch manually (git push -u origin HEAD), then retry pr_apply."
	}
	switch pe.Kind {
	case gitx.PushKindAuth:
		return "Check the git credentials for origin (gh auth status, or the SSH key), then retry pr_apply."
	case gitx.PushKindNetwork:
		return "Check the network connection to origin, then retry pr_apply."
	case gitx.PushKindNoRemote:
		return "Add the origin remote (git remote add origin <url>), then retry pr_apply."
	case gitx.PushKindRejected:
		return "Fetch the remote branch, integrate its commits, then retry pr_apply."
	default:
		return "Push the current branch manually (git push -u origin HEAD), then retry pr_apply."
	}
}

// prApplyCore creates a PR for the current branch, or edits the existing
// one, mirroring pr.js's detectPrMode collapsed to its two data-driven
// modes (exists → update, else → create). pr.js's --update-force flag has
// no analog here: PRApplyIn's contract carries only Title/Body, so the
// force-update-without-an-existing-PR and always-create modes are not
// reachable — a disclosed narrowing of detectPrMode's full mode matrix.
//
// When releaseLevel is set, release intent is built (no version number) and:
//   - release markers are injected into the PR body,
//   - a "release:<level>[-rc]" label is applied via gh pr edit --add-label;
//     on an existing PR every other release:* label is removed in the same call,
//   - ReleaseIntent is populated on the output.
//
// DECISIONS:
//   - Label-add failure after PR exists returns InfraError (URL is lost).
//     A missing release:* label would silently break downstream release, so
//     failing loud is correct.
//   - No version is computed here. CI (release-on-main) computes it at merge
//     time from the tags present then, so nothing in the PR goes stale.
func prApplyCore(mainRoot, workDir string, in PRApplyIn) (PRApplyOut, error) {
	return prApplyCoreWith(mainRoot, workDir, in, defaultPRRuntime)
}

// releaseIntentOffCause names the two causes of the release intent "off". The
// pr_apply and ship_prepare messages about an ignored release input add it,
// because the message cannot tell which cause applies.
const releaseIntentOffCause = "set in [pr] releaseIntent, or because [version] turns releases off"

// releaseIntentOffFix goes after the advice to set [pr] releaseIntent to "ask".
// That advice is the whole fix only for the first cause of
// releaseIntentOffCause.
const releaseIntentOffFix = " If [version] turns releases off, also set version.tag.enabled or version.versionFile.enabled to true. Without it CI makes no release."

// maxConfigErrorText is the most characters of a config error in a tool
// message. A parse error can quote the config file.
const maxConfigErrorText = 500

// configErrorText is the text of a config read error for a tool message:
// secret-shaped parts are masked, then the text is cut to maxConfigErrorText
// characters.
func configErrorText(err error) string {
	runes := []rune(items.MaskText(err.Error()))
	if len(runes) <= maxConfigErrorText {
		return string(runes)
	}
	return string(runes[:maxConfigErrorText-1]) + "…"
}

// readReleaseIntent reads [pr] releaseIntent through read, for the tool
// named tool. When the key is absent it reads [version] too: a [version]
// section that turns releases off (config.VersionReleasesOff) gives "off". An
// explicit releaseIntent always wins over [version]. pr_prepare, pr_apply and
// ship_prepare all read the setting here, so the three tools sort every
// failure the same way. An absent file gives "ask", and so does an absent
// [version] section with the key absent. A failed read of [version] is an error
// only when the key is absent. Each failure is a tool error whose Suggestion
// ends with "then call <tool> again":
//   - TOML that does not parse, a legacy config layout, or a value other than
//     "ask"/"off": *mcpserver.DataError;
//   - any other read error: *mcpserver.InfraError.
//
// pr_apply returns the error as is. pr_prepare and ship_prepare report it
// through releaseIntentForList.
func readReleaseIntent(read func(root, section string) (map[string]any, error), root, tool string) (string, error) {
	prSection, err := read(root, "pr")
	again := ", then call " + tool + " again."
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return "", configSectionReadError("pr", err, again)
	}
	mode, modeErr := config.PRReleaseIntent(prSection)
	if modeErr != nil {
		return "", &mcpserver.DataError{
			Msg:        configErrorText(modeErr),
			Suggestion: fmt.Sprintf("Set [pr] releaseIntent to %q or %q, or delete the key", config.ReleaseIntentAsk, config.ReleaseIntentOff) + again,
			Cause:      modeErr,
		}
	}
	if _, set := prSection["releaseIntent"]; !set {
		version, versionErr := read(root, "version")
		if versionErr != nil && !errors.Is(versionErr, config.ErrNotFound) {
			return "", configSectionReadError("version", versionErr, again)
		}
		if config.VersionReleasesOff(version) {
			return config.ReleaseIntentOff, nil
		}
	}
	return mode, nil
}

// configSectionReadError sorts a failed read of the config section named
// section ("pr" or "version") into a tool error. again ends the Suggestion. The
// message holds configErrorText, not the raw error text.
func configSectionReadError(section string, err error, again string) error {
	switch {
	case errors.Is(err, fsx.ErrParse):
		return &mcpserver.DataError{
			Msg:        "[" + section + "] of " + config.ConfigFileLabel + " is not valid TOML: " + configErrorText(err),
			Suggestion: "Fix " + config.ConfigFileLabel + " so that it parses" + again,
			Cause:      err,
		}
	case errors.Is(err, config.ErrLegacyLayout):
		return &mcpserver.DataError{
			Msg:        "read [" + section + "] of " + config.ConfigFileLabel + ": " + configErrorText(err),
			Suggestion: "Run the sdlc migrate tool to bring the project config up to date, or /setup if no config exists yet" + again,
			Cause:      err,
		}
	}
	return &mcpserver.InfraError{
		Msg:        "read [" + section + "] of " + config.ConfigFileLabel + ": " + configErrorText(err),
		Suggestion: "Check that " + config.ConfigFileLabel + " is a readable file" + again,
		Cause:      err,
	}
}

// releaseIntentForList is readReleaseIntent for a tool that reports problems
// in an errors list (pr_prepare, ship_prepare). On a failure it returns an
// empty mode and errs with one entry added: the message of the tool error,
// then its suggestion, so the entry carries the same advice as pr_apply.
func releaseIntentForList(read func(root, section string) (map[string]any, error), root, tool string, errs []string) (string, []string) {
	mode, err := readReleaseIntent(read, root, tool)
	var dataErr *mcpserver.DataError
	var infraErr *mcpserver.InfraError
	switch {
	case err == nil:
		return mode, errs
	case errors.As(err, &dataErr):
		return "", append(errs, dataErr.Msg+". "+dataErr.Suggestion)
	case errors.As(err, &infraErr):
		return "", append(errs, infraErr.Msg+". "+infraErr.Suggestion)
	}
	return "", append(errs, err.Error())
}

// prApplyReleaseIntent reads [pr] releaseIntent for pr_apply. Under "off" it
// clears every release field of in and returns one warning that names the
// fields the call sent. A read error is returned as is (see
// readReleaseIntent).
func prApplyReleaseIntent(rt prRuntime, mainRoot string, in *PRApplyIn) (mode string, warnings []string, err error) {
	mode, err = readReleaseIntent(rt.configReadSection, mainRoot, "pr_apply")
	if err != nil || mode != config.ReleaseIntentOff {
		return mode, nil, err
	}
	if ignored := prIgnoredReleaseFields(*in); len(ignored) > 0 {
		warnings = append(warnings, prIgnoredReleaseWarning(ignored))
	}
	in.ReleaseLevel, in.ReleasePreRelease, in.ReleaseSource, in.ReleaseNotes = "", "", "", ""
	in.SkipReleaseCheck, in.SkipReleaseReason = false, ""
	return mode, warnings, nil
}

// prIgnoredReleaseFields names each release field that in sets, in
// prReleaseFields order.
func prIgnoredReleaseFields(in PRApplyIn) []string {
	var ignored []string
	for _, f := range prReleaseFields {
		if f.isSet(in) {
			ignored = append(ignored, f.name)
		}
	}
	return ignored
}

// prIgnoredReleaseWarning is the pr_apply warning under releaseIntent "off"
// for the release fields that the call sent.
func prIgnoredReleaseWarning(ignored []string) string {
	return fmt.Sprintf("The release intent is %q (%s): ignored %s. Send no release fields while it is %q, or set [pr] releaseIntent to %q in %s to use them.%s",
		config.ReleaseIntentOff, releaseIntentOffCause, strings.Join(ignored, ", "), config.ReleaseIntentOff, config.ReleaseIntentAsk, config.ConfigFileLabel, releaseIntentOffFix)
}

// prApplyCoreWith is the parameterized form of prApplyCore. All external
// calls go through rt, enabling mock injection in tests.
func prApplyCoreWith(mainRoot, workDir string, in PRApplyIn, rt prRuntime) (PRApplyOut, error) {
	if strings.TrimSpace(in.Title) == "" {
		return PRApplyOut{}, &mcpserver.DomainError{
			Msg:        "title is required",
			Suggestion: "Pass a non-empty title: draft one from the branch's commits (commitsSinceBase in the pr_prepare output).",
		}
	}

	// [pr] releaseIntent: "off" means the repo has no release pipeline.
	mode, releaseWarnings, modeErr := prApplyReleaseIntent(rt, mainRoot, &in)
	if modeErr != nil {
		return PRApplyOut{}, modeErr
	}

	// Release-intent gate (task 2): a PR must not be created/updated with
	// no release intent by silent omission. The caller either sets
	// ReleaseLevel or explicitly acknowledges skipping it via
	// SkipReleaseCheck.
	if mode != config.ReleaseIntentOff && in.ReleaseLevel == "" && !in.SkipReleaseCheck {
		return PRApplyOut{}, &mcpserver.DomainError{
			Msg:        "releaseLevel is empty and skipReleaseCheck is false",
			Suggestion: "Set releaseLevel on this pr_apply call (Step 1b of the pr skill) to declare release intent, or pass skipReleaseCheck: true to acknowledge no release.",
		}
	}

	// skipReleaseCheck verification gate: the flag alone cannot authorize
	// skipping a release when commits since the last tag are release-worthy
	// (feat/fix/breaking) — it must be verified against actual history, not
	// honored on the caller's say-so. AutoMode hard-rejects the skip in that
	// case; interactive mode requires an explicit SkipReleaseReason. Only a
	// commit history classified purely as "other" passes silently.
	if in.ReleaseLevel == "" && in.SkipReleaseCheck {
		commits, logErr := rt.gitLogSinceTag(workDir)
		if logErr != nil {
			return PRApplyOut{}, &mcpserver.InfraError{
				Msg:        "gitLogSinceTag: " + logErr.Error(),
				Suggestion: "Check for a shallow clone (git fetch --unshallow) or a tag pointing at an unreachable commit, then retry pr_apply.",
				Cause:      logErr,
			}
		}
		summary := analyzeConventionalCommits(commits)
		if summary.Feat > 0 || summary.Fix > 0 || summary.Breaking > 0 {
			if in.AutoMode {
				return PRApplyOut{}, &mcpserver.DomainError{
					Msg:        "skipReleaseCheck is not allowed unattended: commits since the last tag include feat/fix/breaking changes",
					Suggestion: fmt.Sprintf("Set releaseLevel (suggested: %s) instead of skipping the release check in auto mode.", summary.Suggest),
				}
			}
			if strings.TrimSpace(in.SkipReleaseReason) == "" {
				return PRApplyOut{}, &mcpserver.DomainError{
					Msg:        "skipReleaseCheck requires skipReleaseReason: commits since the last tag include feat/fix/breaking changes",
					Suggestion: fmt.Sprintf("Set releaseLevel (suggested: %s), or explain via skipReleaseReason why this PR intentionally skips the release despite release-worthy commits.", summary.Suggest),
				}
			}
		}
	}

	// Validate releaseLevel and releasePreRelease when set.
	if in.ReleaseLevel != "" {
		switch in.ReleaseLevel {
		case "major", "minor", "patch":
			// valid
		default:
			return PRApplyOut{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("releaseLevel must be major, minor, or patch, got %q", in.ReleaseLevel),
				Suggestion: "Set releaseLevel to exactly one of major, minor or patch, or omit it and pass skipReleaseCheck: true instead (with skipReleaseReason when commits since the last tag are feat/fix/breaking).",
			}
		}
		if strings.TrimSpace(in.ReleaseNotes) == "" {
			// Auto-generate: tool-authoritative content derived
			// deterministically from git history, not something the
			// calling LLM needs to draft — see generateReleaseNotes.
			commits, logErr := rt.gitLogSinceTag(workDir)
			if logErr != nil {
				return PRApplyOut{}, &mcpserver.InfraError{
					Msg:        "gitLogSinceTag: " + logErr.Error(),
					Suggestion: "Pass releaseNotes explicitly to skip auto-generation, or fix a shallow clone (git fetch --unshallow) so tag history is reachable, then retry pr_apply.",
					Cause:      logErr,
				}
			}
			in.ReleaseNotes = generateReleaseNotes(commits, in.ReleaseLevel)
		}
	}
	if in.ReleasePreRelease != "" && in.ReleasePreRelease != "rc" {
		return PRApplyOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("releasePreRelease must be \"rc\" or empty, got %q", in.ReleasePreRelease),
			Suggestion: "Set releasePreRelease to \"rc\" for a release candidate, or omit the field for a normal release.",
		}
	}

	// releaseSource provenance gate (task 8). Deterministic, MCP-layer
	// enforcement: the calling LLM must never be able to invent a release
	// level and simply omit/misdeclare where it came from.
	if in.ReleaseLevel != "" {
		switch in.ReleaseSource {
		case "user", "config":
			// valid provenance
		case "":
			return PRApplyOut{}, &mcpserver.DomainError{Msg: "releaseSource is required when releaseLevel is set (must be \"user\" or \"config\")", Suggestion: "Supply releaseSource: \"user\" (explicit human choice) or \"config\" (project/ship config default)."}
		default:
			return PRApplyOut{}, &mcpserver.DomainError{Msg: fmt.Sprintf("releaseSource must be \"user\" or \"config\", got %q", in.ReleaseSource), Suggestion: "Set releaseSource to \"user\" or \"config\"."}
		}
		// Auto mode: nothing here can verify whether "user" truly traces
		// back to an explicit human decision made upstream (an
		// AskUserQuestion answer, an explicit --releaseLevel CLI arg) or
		// was simply asserted by the calling LLM to slip past this gate —
		// so auto mode refuses "user" unconditionally. Only "config" (a
		// project/ship-config default) is deterministic enough to trust
		// unattended.
		if in.AutoMode && in.ReleaseSource == "user" {
			return PRApplyOut{}, &mcpserver.DomainError{Msg: "releaseLevel in auto mode must come from config, not LLM", Suggestion: "Use releaseSource: \"config\" when autoMode is true. Only config-derived release levels are trusted in unattended mode."}
		}
	}

	// Build release intent before creating/editing the PR. Intent only —
	// the concrete version is computed at merge time by CI.
	var intent *ReleaseIntentInfo
	body := stripAttribution(in.Body)
	if in.ReleaseLevel != "" {
		intent = prReleaseIntent(in.ReleaseLevel, in.ReleasePreRelease)
		body = prReleaseInjectMarkers(body, intent.Level, intent.PreRelease, in.ReleaseNotes)
		intent.NotesInBody = in.ReleaseNotes != ""

		// Best-effort: make sure every release:* label exists before
		// prReleaseApplyLabelWith below applies one via --add-label. Its
		// return is intentionally discarded — see ensureReleaseLabels' doc
		// comment for why label-creation failure must never block the PR.
		_ = ensureReleaseLabels(rt, workDir)
	}

	// Push decision: pr_apply, not pr_prepare, is where the branch actually
	// gets pushed (prepare stays read-only). No upstream configured, or an
	// upstream that HEAD has moved ahead of, means gh pr create/edit would
	// otherwise create/edit against a stale or missing remote branch; an
	// upstream already caught up (0 commits ahead) skips the push entirely
	// so a heavy pre-push hook isn't fired for no reason. Placed after
	// release-intent building, so input errors surface before we touch the
	// remote.
	hasUpstream, upErr := rt.gitHasUpstream(workDir)
	if upErr != nil {
		return PRApplyOut{}, &mcpserver.InfraError{
			Msg:        "checking upstream: " + upErr.Error(),
			Cause:      upErr,
			Suggestion: "Verify the repository and current branch are in a valid git state, then retry.",
		}
	}
	needsPush := !hasUpstream
	if hasUpstream {
		ahead, aheadErr := rt.gitCommitsAhead(workDir)
		if aheadErr != nil {
			return PRApplyOut{}, &mcpserver.InfraError{
				Msg:        "checking commits ahead of upstream: " + aheadErr.Error(),
				Cause:      aheadErr,
				Suggestion: "Verify the branch's upstream is reachable, then retry.",
			}
		}
		needsPush = ahead > 0
	}
	if needsPush {
		if err := pushWithLease(rt, workDir, pushRemote); err != nil {
			return PRApplyOut{}, err
		}
	}

	// Only an open PR is edited. With no open PR, gh pr view falls back to
	// the branch's newest closed or merged PR, which an earlier run on a
	// reused branch may have left behind; that case opens a new PR.
	base := strings.TrimSpace(in.Base)
	meta := rt.ghPRForBranch(workDir)
	if meta.Exists && meta.State == "OPEN" {
		// gh pr edit cannot turn a PR into a draft or change its base, so
		// draft/base are create-only. Say so rather than drop them silently.
		warnings := slices.Clone(releaseWarnings)
		if in.Draft {
			warnings = append(warnings, fmt.Sprintf("draft ignored: PR #%d already exists and was updated, not created; gh pr edit cannot make it a draft (run gh pr ready --undo %d to do that by hand).", meta.Number, meta.Number))
		}
		if base != "" {
			warnings = append(warnings, fmt.Sprintf("base %q ignored: PR #%d already exists and was updated, not created; its base branch is unchanged.", base, meta.Number))
		}
		url, err := rt.ghPREdit(workDir, meta.Number, in.Title, body)
		if err != nil {
			if enriched := prEnrichPermissionError(rt, workDir, "gh pr edit", err); enriched != nil {
				return PRApplyOut{}, enriched
			}
			return PRApplyOut{}, &mcpserver.InfraError{
				Msg:        "gh pr edit: " + err.Error(),
				Cause:      err,
				Suggestion: prGHRetrySuggestion,
			}
		}
		if url == "" {
			url = meta.URL
		}
		if intent != nil {
			intent.LabelsRemoved = prReleaseStaleLabels(meta.Labels, intent.LabelApplied)
			if err := prReleaseApplyLabelWith(rt, workDir, intent.LabelApplied, intent.LabelsRemoved); err != nil {
				return PRApplyOut{}, err
			}
		}
		return PRApplyOut{URL: url, Created: false, ReleaseIntent: intent, Warnings: warnings, Next: prApplyNext(false, intent)}, nil
	}

	// A new PR always gets an explicit base: the caller's explicit input
	// wins, otherwise fall back to the configured base branch (which itself
	// falls back to the repo's default branch when nothing is configured).
	// This always passes --base explicitly to gh pr create, rather than
	// omitting it and letting GitHub choose.
	createWarnings := slices.Clone(releaseWarnings)
	if base == "" {
		resolvedBase, baseErr := rt.gitBaseBranch(workDir, config.GitBaseBranch(mainRoot))
		if baseErr != nil {
			createWarnings = append(createWarnings, fmt.Sprintf("base branch resolution failed: %s; letting gh choose the repository default", baseErr.Error()))
		} else {
			base = resolvedBase
		}
	}

	url, err := rt.ghPRCreate(workDir, in.Title, body, prCreateOpts{Draft: in.Draft, Base: base})
	if err != nil {
		if enriched := prEnrichPermissionError(rt, workDir, "gh pr create", err); enriched != nil {
			return PRApplyOut{}, enriched
		}
		return PRApplyOut{}, &mcpserver.InfraError{
			Msg:        "gh pr create: " + err.Error(),
			Cause:      err,
			Suggestion: prGHRetrySuggestion,
		}
	}
	if intent != nil {
		if err := prReleaseApplyLabelWith(rt, workDir, intent.LabelApplied, nil); err != nil {
			return PRApplyOut{}, err
		}
	}
	return PRApplyOut{URL: url, Created: true, ReleaseIntent: intent, Warnings: createWarnings, Next: prApplyNext(true, intent)}, nil
}

// prGHRetrySuggestion is the recovery hint for a gh pr create/edit failure
// that is not a permission error (network, expired auth, rate limit). A
// permission error gets account-switch guidance from prEnrichPermissionError
// instead.
const prGHRetrySuggestion = "Run gh auth status to confirm gh is logged in, check network access to GitHub, then call pr_apply again with the same arguments."

// prApplyNext builds pr_apply's next-step hint: which verb (created/updated)
// applies, plus — when releaseLevel was set — a reminder that the concrete
// version is resolved by CI at merge time, not by pr_apply, so the caller
// must not report a version number for this PR.
func prApplyNext(created bool, intent *ReleaseIntentInfo) string {
	verb := "PR updated."
	if created {
		verb = "PR created."
	}
	if intent == nil {
		return verb + " If verify-pipeline is configured, call verify_pipeline_classify next."
	}
	return fmt.Sprintf(
		"%s Release intent recorded as %s; CI computes the concrete version at merge time from the tags present then, so do not report a version number for this PR. If verify-pipeline is configured, call verify_pipeline_classify next.",
		verb, intent.LabelApplied,
	)
}

// prCommitGroups buckets one-line commit log entries ("<sha> <subject>")
// into breaking/feat/fix/other groups for generateReleaseNotes. Its
// classification predicates duplicate analyzeConventionalCommits'
// (release_diagnostics.go is out of scope for this task, so it cannot be
// refactored to share this instead) — a deliberate, disclosed, contained
// duplication, kept minimal because this only needs per-commit subjects
// grouped by bucket, not analyzeConventionalCommits' aggregate counts.
func prCommitGroups(commits []string) (breaking, feat, fix, other []string) {
	for _, line := range commits {
		subject := line
		if parts := strings.SplitN(line, " ", 2); len(parts) == 2 {
			subject = parts[1]
		}
		lower := strings.ToLower(subject)
		switch {
		case strings.Contains(lower, "breaking change") || strings.Contains(lower, "!:"):
			breaking = append(breaking, subject)
		case strings.HasPrefix(lower, "feat") && len(lower) > 4 && (lower[4] == '(' || lower[4] == ':' || lower[4] == '!'):
			feat = append(feat, subject)
		case strings.HasPrefix(lower, "fix") && len(lower) > 3 && (lower[3] == '(' || lower[3] == ':' || lower[3] == '!'):
			fix = append(fix, subject)
		default:
			other = append(other, subject)
		}
	}
	return breaking, feat, fix, other
}

// generateReleaseNotes formats commits (one-line git log entries since the
// last release tag) into release-notes text grouped by conventional-commit
// type, for pr_apply's ReleaseNotes auto-generation path. This is
// tool-authoritative content deterministically derived from git history —
// not something the calling LLM needs to draft. level appears in the
// heading for context only; it does not affect grouping.
func generateReleaseNotes(commits []string, level string) string {
	breaking, feat, fix, other := prCommitGroups(commits)

	var b strings.Builder
	fmt.Fprintf(&b, "Release notes (%s)\n", level)

	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s:\n", title)
		for _, l := range lines {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	}
	section("Breaking changes", breaking)
	section("Features", feat)
	section("Fixes", fix)
	section("Other changes", other)

	if len(breaking)+len(feat)+len(fix)+len(other) == 0 {
		return strings.TrimSpace(b.String()) + "\nNo commits found since the last release tag."
	}
	return strings.TrimSpace(b.String())
}

// isPermissionError reports whether err's message indicates gh CLI refused
// pr create/pr edit for a permission reason (not a collaborator, a 403
// response, or GitHub's "Resource not accessible" API message) rather than
// some other infra failure (network, rate limit, malformed input) that
// account-switch guidance wouldn't help with.
func isPermissionError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "must be a collaborator") ||
		strings.Contains(msg, "403") ||
		strings.Contains(msg, "Resource not accessible")
}

// prEnrichPermissionError inspects originalErr for a gh CLI permission
// failure from ghPRCreate/ghPREdit, or from prReleaseApplyLabelWith's
// gh pr edit --add-label call, and, when found, returns an
// *mcpserver.InfraError carrying account-switch guidance in its Suggestion
// field — the same diagnostics buildAuthDiagnosticsWith/ghx.FormatAccessDenied
// produce for pr_prepare's preflight, now surfaced at the point pr_apply
// actually hits the failure. Returns nil (never a typed-nil interface,
// callers check for that) when originalErr is not a permission error, or
// when enrichment itself cannot proceed (no origin remote, remote URL
// doesn't parse) — callers fall back to their own generic InfraError in
// that case, matching the "falls back to nil" contract used throughout this
// file's other best-effort helpers (e.g. ensureReleaseLabels).
//
// verb is a disclosed addition beyond the fact sheet's literal 3-arg
// contract example: the same helper backs both the ghPRCreate (line ~605)
// and ghPREdit (line ~590) call sites, whose existing generic-InfraError
// messages are "gh pr create: "/"gh pr edit: " respectively — hardcoding
// "gh pr create: " here would mislabel an edit failure.
func prEnrichPermissionError(rt prRuntime, workDir, verb string, originalErr error) error {
	if !isPermissionError(originalErr) {
		return nil
	}

	originURL, err := rt.execRun("git", []string{"remote", "get-url", "origin"}, execx.Options{Dir: workDir})
	if err != nil || strings.TrimSpace(originURL) == "" {
		return nil
	}
	owner, repo, err := ghx.ParseRemoteOwner(originURL)
	if err != nil {
		return nil
	}

	accounts, _ := rt.ghGetAccounts(workDir, "github.com")
	logins := make([]string, 0, len(accounts))
	for _, a := range accounts {
		logins = append(logins, a.Login)
	}

	activeAccount := ""
	if probe := rt.ghAuthProbe(workDir, ""); probe.Authenticated {
		activeAccount = probe.ActiveAccount
	}

	suggestion := ghx.FormatAccessDenied(activeAccount, owner, repo, logins) +
		"\nAfter switching, call pr_apply again with the same arguments."

	return &mcpserver.InfraError{
		Msg:        verb + ": " + originalErr.Error(),
		Suggestion: suggestion,
		Cause:      originalErr,
	}
}

// ---------------------------------------------------------------------------
// Release intent helpers
// ---------------------------------------------------------------------------

// releaseNotesHeading is the version-agnostic heading placed above release
// notes in the PR body. Bracketed so the CI strip regex
// /^##\s*\[[^\]]+\]\s*\n*/ (release-on-main.cjs, verify-release-intent.cjs)
// removes it before CI substitutes the concrete version it computes at
// merge time.
const releaseNotesHeading = "## [Unreleased]"

// prReleaseIntent builds release intent from already-validated input
// (prApplyCoreWith checks level and preRelease first). Pure: no git, gh, or
// config reads — the concrete version is computed at merge time by CI, not
// here.
func prReleaseIntent(level, preRelease string) *ReleaseIntentInfo {
	label := "release:" + level
	if preRelease == "rc" {
		label += "-rc"
	}
	return &ReleaseIntentInfo{
		Level:         level,
		PreRelease:    preRelease,
		LabelApplied:  label,
		LabelsRemoved: []string{},
	}
}

// prReleaseHighestTagVersion extracts the highest semver core from a sorted
// tag list (descending), stripping tagPrefix. Returns "" if no valid tag.
func prReleaseHighestTagVersion(tags []string, tagPrefix string) string {
	for _, t := range tags {
		v := t
		if tagPrefix != "" {
			v = strings.TrimPrefix(v, tagPrefix)
		}
		// Also strip bare "v" if prefix is something else.
		v = strings.TrimPrefix(v, "v")
		if _, _, _, ok := prReleaseParseSemverNums(v); ok {
			return v
		}
	}
	return ""
}

// prReleaseSemverGreater returns true when a > b (semver core only).
func prReleaseSemverGreater(a, b string) bool {
	aMaj, aMin, aPat, aOK := prReleaseParseSemverNums(a)
	bMaj, bMin, bPat, bOK := prReleaseParseSemverNums(b)
	if !aOK || !bOK {
		return false
	}
	if aMaj != bMaj {
		return aMaj > bMaj
	}
	if aMin != bMin {
		return aMin > bMin
	}
	return aPat > bPat
}

// prReleaseParseSemverNums parses "1.2.3" into (1,2,3,true). Leading "v"
// is stripped. Pre-release suffixes are ignored (only core is compared).
func prReleaseParseSemverNums(s string) (major, minor, patch int, ok bool) {
	s = strings.TrimPrefix(s, "v")
	// Strip pre-release suffix.
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	var err error
	major, err = strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, false
	}
	minor, err = strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, false
	}
	patch, err = strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, false
	}
	return major, minor, patch, true
}

// prReleaseRCNumber returns the RC number of tag, and false when tag is not an
// exact RC tag: needle (<prefix><base>-rc) followed by digits only (Atoi alone
// also accepts a sign). The release scripts apply the same rule;
// testdata/rc-next.json pins both sides.
func prReleaseRCNumber(tag, needle string) (int, bool) {
	suffix, ok := strings.CutPrefix(tag, needle)
	if !ok || strings.Trim(suffix, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(suffix)
	return n, err == nil
}

// prReleaseFindNextRC scans existing tags for the highest RC number matching
// the target base version, and returns the next number. Format: -rc<N> (no dot).
func prReleaseFindNextRC(tags []string, tagPrefix, targetBase string) int {
	maxRC := 0
	needle := tagPrefix + targetBase + "-rc"
	for _, t := range tags {
		if n, ok := prReleaseRCNumber(t, needle); ok && n > maxRC {
			maxRC = n
		}
	}
	return maxRC + 1
}

// attributionPatterns matches lines that credit an AI tool as the author of
// a PR body — left behind by an LLM that copied its own commit-message
// footer convention into PR body text. Stripped before the body ever
// reaches GitHub, since a human-facing PR description should read as
// authored by the person who opened it.
var attributionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^.*Generated with \[Claude Code\].*$`),
	regexp.MustCompile(`(?m)^.*🤖\s*Generated with.*$`),
	regexp.MustCompile(`(?m)^.*Created by Claude.*$`),
	regexp.MustCompile(`(?m)^.*Created with Claude.*$`),
	regexp.MustCompile(`(?m)^.*Co-Authored-By:.*Claude.*$`),
	regexp.MustCompile(`(?m)^.*Co-Authored-By:.*Anthropic.*$`),
	regexp.MustCompile(`(?m)^.*Generated by.*Claude.*$`),
	regexp.MustCompile(`(?m)^.*Powered by.*Claude.*$`),
}

// collapseBlankLines collapses runs of 2+ blank lines left behind by
// attributionPatterns removals down to a single blank line.
var blankLineRun = regexp.MustCompile(`\n{3,}`)

func collapseBlankLines(body string) string {
	return blankLineRun.ReplaceAllString(body, "\n\n")
}

// stripAttribution removes AI-tool attribution lines from a PR body.
func stripAttribution(body string) string {
	for _, pat := range attributionPatterns {
		body = pat.ReplaceAllString(body, "")
	}
	return strings.TrimRight(collapseBlankLines(body), "\n") + "\n"
}

// prReleaseInjectMarkers injects release metadata markers into the PR body.
// The markers use HTML comments so they survive rendering and can be parsed
// by downstream CI tasks.
func prReleaseInjectMarkers(body, level, preRelease, notes string) string {
	// Strip any previous release markers.
	body = prReleaseStripMarkers(body)

	var sb strings.Builder
	sb.WriteString(body)
	if !strings.HasSuffix(body, "\n") && body != "" {
		sb.WriteString("\n")
	}
	sb.WriteString("\n---\n")
	sb.WriteString("<!-- release-level:" + level + " -->\n")
	if preRelease != "" {
		sb.WriteString("<!-- release-pre:" + preRelease + " -->\n")
	}
	sb.WriteString("<!-- release-notes-start -->\n")
	if notes != "" {
		sb.WriteString(releaseNotesHeading + "\n\n")
		sb.WriteString(notes + "\n")
	}
	sb.WriteString("<!-- release-notes-end -->\n")
	return sb.String()
}

// prReleaseStripMarkers removes previous release markers from the body.
func prReleaseStripMarkers(body string) string {
	// Find the last "---" separator that precedes a release marker.
	idx := strings.LastIndex(body, "\n---\n")
	if idx < 0 {
		return body
	}
	after := body[idx:]
	if strings.Contains(after, "<!-- release-level:") || strings.Contains(after, "<!-- release-notes-start") {
		return strings.TrimRight(body[:idx], "\n")
	}
	return body
}

// releaseLabels enumerates every release:* label pr_apply may need to apply,
// with GitHub label colors (6-hex digits, no leading '#') and descriptions.
// ensureReleaseLabels creates all six up front — not just the one the
// current call needs — for forward-compatibility (a later PR may need a
// different level without re-probing gh). Names must keep matching
// /^release:(major|minor|patch)(-rc)?$/, the regex
// .github/scripts/verify-release-intent.cjs and release-on-main.cjs use to
// recognize a release label.
var releaseLabels = []struct {
	Name  string
	Color string
	Desc  string
}{
	{"release:patch", "0E8A16", "Patch release"},
	{"release:minor", "1D76DB", "Minor release"},
	{"release:major", "D93F0B", "Major release"},
	{"release:patch-rc", "BFD4F2", "Patch release candidate"},
	{"release:minor-rc", "C5DEF5", "Minor release candidate"},
	{"release:major-rc", "FCD8D4", "Major release candidate"},
}

// ensureReleaseLabels creates any releaseLabels entries missing from the
// repo (idempotent — labels gh already lists are skipped, not recreated).
//
// It is best-effort end to end: a failure listing labels (no gh, no auth,
// network) is swallowed and reported as nil — a missing or uncreatable
// label must never block a PR. A failure creating an individual label does
// not stop the rest of the loop from being attempted, but is returned to
// the caller for test observability — production callers
// (prApplyCoreWith) discard it unconditionally: a missing label here is
// not fatal because prReleaseApplyLabelWith's own --add-label call fails
// loud (InfraError) if the label genuinely doesn't exist, which is the
// actual point where a missing label must block the PR.
func ensureReleaseLabels(rt prRuntime, workDir string) error {
	existing, err := rt.ghLabelList(workDir)
	if err != nil {
		return nil
	}

	have := make(map[string]bool, len(existing))
	for _, name := range existing {
		have[name] = true
	}

	var firstErr error
	for _, l := range releaseLabels {
		if have[l.Name] {
			continue
		}
		if createErr := rt.ghLabelCreate(workDir, l.Name, l.Color, l.Desc); createErr != nil && firstErr == nil {
			firstErr = createErr
		}
	}
	return firstErr
}

// isReleaseLabel reports whether name is one of the releaseLabels names
// (e.g. "release:minor-rc").
func isReleaseLabel(name string) bool {
	for _, l := range releaseLabels {
		if l.Name == name {
			return true
		}
	}
	return false
}

// prReleaseStaleLabels returns the release:* labels in existing other than
// keep, sorted. Always returns an empty, non-nil slice when there are none
// (including when existing is nil) — callers (ReleaseIntentInfo.LabelsRemoved)
// depend on it never being nil.
func prReleaseStaleLabels(existing []string, keep string) []string {
	stale := make([]string, 0, len(existing))
	for _, name := range existing {
		if name == keep {
			continue
		}
		if isReleaseLabel(name) {
			stale = append(stale, name)
		}
	}
	slices.Sort(stale)
	return stale
}

// prReleaseApplyLabelWith adds label to the current branch's PR via
// gh pr edit --add-label and, in the same call, removes every label in
// stale via --remove-label (comma-joined). When stale is empty, no
// --remove-label flag is sent: the call is just
// gh pr edit --add-label <label> (the create path, and a re-apply of the
// same label). Uses rt.execRun for the gh CLI call. A gh permission error
// is enriched with account-switch guidance via prEnrichPermissionError.
func prReleaseApplyLabelWith(rt prRuntime, workDir, label string, stale []string) error {
	args := []string{"pr", "edit", "--add-label", label}
	cmdName := "gh pr edit --add-label"
	if len(stale) > 0 {
		args = append(args, "--remove-label", strings.Join(stale, ","))
		cmdName += " --remove-label"
	}
	_, err := rt.execRun("gh", args, execx.Options{Dir: workDir})
	if err != nil {
		if enriched := prEnrichPermissionError(rt, workDir, cmdName, err); enriched != nil {
			return enriched
		}
		suggestion := fmt.Sprintf("Create the %s label (gh label create %s) if it is missing, or confirm the PR is still open; the PR itself was already created/updated — gh pr view shows it. To fix labels by hand: gh pr edit --add-label %s", label, label, label)
		if len(stale) > 0 {
			suggestion += fmt.Sprintf(" --remove-label %s", strings.Join(stale, ","))
		}
		suggestion += ". Then retry pr_apply."
		return &mcpserver.InfraError{
			Msg:        cmdName + ": " + err.Error(),
			Suggestion: suggestion,
			Cause:      err,
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterPRTools registers pr_prepare and pr_apply on the server.
// pr_validate_body's logic lives on in prValidateBodyCore below, reused by
// validate's "pr_body" action instead of its own tool registration.
// Registration only — wiring into runMCP's dispatch is Task 40's
// responsibility.
func RegisterPRTools(s *mcpserver.Server) {
	mcpserver.Register(s, "pr_prepare",
		"Preflight checks for pr: config-version gate (also moves personal keys such as pr.expectedAccount from config.toml to local.toml, with a warning; fails with manual steps when the move is not safe), gh-auth + active-account probe (expected account from local.toml [github] expectedAccount; recovery-shaped diagnostics on failure), branch-guard hard gate, protected-branch rejection, JIRA ticket detection from the branch name, PR template resolution, upstream/push status (needsPush), and version diagnostics (bump options, tags, commits since tag, conventional commit summary, existing RCs) when a version config exists and does not turn releases off. [version] turns releases off when tag.enabled and versionFile.enabled are false and changelog.enabled is not true: the diagnostics are then absent, with no warning. A config.toml that fails to read skips those diagnostics with a warning naming the error. Also reads [pr] releaseIntent, and [version] when that key is absent. Returns releaseIntentMode: \"ask\" (decide a release level) or \"off\" (send no release fields to pr_apply). The value of the key wins; with the key absent it is \"off\" when [version] turns releases off, else \"ask\". A [pr] read error, a [version] read error with the key absent, or a value other than \"ask\"/\"off\" adds one errors entry. Also returns style: the plugin-wide communication style; follow style.guide in chat and questions.",
		mcpserver.Annotations{
			Title:       "Prepare pull request context",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  true,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in PRPrepareIn) (PRPrepareOut, error) {
			mainRoot, err := worktree.MainRoot()
			if err != nil {
				mainRoot, err = os.Getwd()
				if err != nil {
					return PRPrepareOut{}, &mcpserver.InfraError{
						Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
						Suggestion: "Check that the process's working directory still exists and is accessible, then retry pr_prepare.",
						Cause:      err,
					}
				}
			}
			workDir, err := worktree.ActiveRoot()
			if err != nil {
				workDir = mainRoot
			}
			return prPrepareCore(mainRoot, workDir, in)
		},
	)

	mcpserver.Register(s, "pr_apply",
		"Creates a PR for the current branch, or edits the existing one, via gh pr create/gh pr edit (KD14 executor tool). Pushes the branch "+
			"first when needed (no upstream, or upstream behind HEAD); skips the push when upstream is already caught up, to avoid firing "+
			"heavy pre-push hooks unnecessarily. "+
			"When the branch has a remote-tracking ref, the push uses --force-with-lease with that commit. A rejected lease returns a DomainError and creates no PR. With no tracking ref, the push is a plain push. "+
			"draft and base apply only when a new PR is created (gh pr create --draft / --base <branch>); when an open PR is "+
			"updated instead, gh pr edit cannot change either one, so they are ignored and named in warnings. "+
			"Reads [pr] releaseIntent of .sdlc-v2/config.toml first, and [version] when that key is absent (\"off\" when tag.enabled and versionFile.enabled are false and changelog.enabled is not true, else \"ask\"). With \"off\" the call skips every release check, adds no release label "+
			"or markers (an existing release:* label stays), returns no releaseIntent, and names each sent release field ("+strings.Join(prReleaseFieldNames, ", ")+
			") in warnings as ignored. A config that does not parse, a legacy config layout, or a value other than \"ask\"/\"off\" returns DataError; "+
			"another read error returns InfraError; each before any push or gh call. With \"ask\": "+
			"releaseLevel is required unless skipReleaseCheck is true — an empty releaseLevel without skipReleaseCheck is rejected so release "+
			"intent is never skipped by omission; pass skipReleaseCheck: true to explicitly acknowledge no release. skipReleaseCheck is verified "+
			"against commits since the last tag: if any are feat/fix/breaking, the skip is release-worthy and is hard-rejected in autoMode, or "+
			"requires a non-empty skipReleaseReason interactively. "+
			"When releaseLevel is set, releaseNotes is auto-generated from commits since the last tag if left empty, and releaseSource is "+
			"required: \"user\" (explicit interactive choice) or \"config\" (project/ship-config default). In autoMode, releaseSource=\"user\" is "+
			"always rejected — an unattended caller must resolve to \"config\"; never invent a release level yourself and label it \"user\" to "+
			"bypass this. "+
			"When releaseLevel is set, the PR records release intent only: a release:<level>[-rc] label, <!-- release-level --> / "+
			"<!-- release-pre --> markers, and notes under a version-agnostic \"Unreleased\" heading. No version number is written to the PR or "+
			"returned; CI (release-on-main) computes it at merge time from the tags present then. "+
			"On an existing PR, any other release:* label is removed in the same gh pr edit call and listed in releaseIntent.labelsRemoved, "+
			"so a PR never carries two release labels. "+
			"A gh CLI permission error (not a collaborator, 403, Resource not accessible) is enriched with account-switch guidance "+
			"(active account, target owner/repo, candidate accounts to switch to) in the error's suggestion field.",
		mcpserver.Annotations{
			Title:       "Create or update pull request",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in PRApplyIn) (PRApplyOut, error) {
			mainRoot, err := worktree.MainRoot()
			if err != nil {
				mainRoot, err = os.Getwd()
				if err != nil {
					return PRApplyOut{}, &mcpserver.InfraError{
						Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
						Suggestion: "Check that the process's working directory still exists and is accessible, then retry pr_apply.",
						Cause:      err,
					}
				}
			}
			workDir, err := worktree.ActiveRoot()
			if err != nil {
				workDir = mainRoot
			}
			return prApplyCore(mainRoot, workDir, in)
		},
	)
}
