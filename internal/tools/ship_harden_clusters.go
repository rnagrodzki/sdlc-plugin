package tools

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// ---------------------------------------------------------------------------
// Action: harden_clusters
// ---------------------------------------------------------------------------

// HardenClusterFinding is one review finding fed into harden_clusters via
// detail.findings. Verdict is the reviewing agent's own judgment on the
// finding (received-review's vocabulary); Reason, when present, is one of
// history.DeferredReasons() — the same field shipStateDefer records. Line,
// DeferredID and FixedInRun are optional: DeferredID names the row the
// finding has as a deferred item file, and FixedInRun is true when
// a fix pass of the current ship run already fixed it.
type HardenClusterFinding struct {
	File       string `json:"file"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Verdict    string `json:"verdict"`          // agree-will-fix | agree-won't-fix | disagree | needs-direction | not-evaluated
	Reason     string `json:"reason,omitempty"` // history.DeferredReasons()
	Line       int    `json:"line,omitempty"`
	DeferredID string `json:"deferredId,omitempty"`
	FixedInRun bool   `json:"fixedInRun,omitempty"`
}

// HardenCluster groups every surviving finding for one file. FailureText is
// the rendered prompt handed to harden's fix step; AlreadyHardened is true
// when a prior harden run already recorded this exact failure as its
// trigger.
type HardenCluster struct {
	Key             string                 `json:"key"`
	Findings        []HardenClusterFinding `json:"findings"`
	FailureText     string                 `json:"failureText"`
	AlreadyHardened bool                   `json:"alreadyHardened"`
}

// HardenClustersOut is the output of ship_state's harden_clusters action.
// FixNow, StaysDeferred and EvidenceOnly split the input findings by what
// happens to each one next; they never change which findings sit in a
// cluster.
type HardenClustersOut struct {
	Clusters      []HardenCluster        `json:"clusters"`      // never null
	Suppressed    []string               `json:"suppressed"`    // file paths, never null
	LoneDisagree  []string               `json:"loneDisagree"`  // file paths, never null
	DirtySurfaces []string               `json:"dirtySurfaces"` // never null
	FixNow        []HardenClusterFinding `json:"fixNow"`        // never null
	StaysDeferred []HardenClusterFinding `json:"staysDeferred"` // never null
	EvidenceOnly  []HardenClusterFinding `json:"evidenceOnly"`  // never null
	Narration     string                 `json:"narration"`
	Next          string                 `json:"next"` // e.g. "dispatch 2 cluster(s) with alreadyHardened:false, one at a time" | "no clusters — skip"
}

// The verdicts of a harden_clusters finding (received-review's vocabulary).
// hardenVerdictDisagree and hardenVerdictNeedsDirection have the same text as
// history.ReasonDisagree and history.ReasonNeedsDirection, but a verdict and a
// deferral reason are two fields, so each has its own constant.
const (
	hardenVerdictAgreeWillFix   = "agree-will-fix"
	hardenVerdictAgreeWontFix   = "agree-won't-fix"
	hardenVerdictDisagree       = "disagree"
	hardenVerdictNeedsDirection = "needs-direction"
	// hardenVerdictNotEvaluated is the verdict for a finding that
	// received-review never evaluated. It is valid only together with
	// history.ReasonBelowThreshold.
	hardenVerdictNotEvaluated = "not-evaluated"
)

// hardenVerdicts are the accepted values for a finding's verdict field.
var hardenVerdicts = []string{
	hardenVerdictAgreeWillFix, hardenVerdictAgreeWontFix, hardenVerdictDisagree,
	hardenVerdictNeedsDirection, hardenVerdictNotEvaluated,
}

// hardenMaxClusters caps how many clusters one harden_clusters call reports
// — the harden pipeline dispatches clusters one at a time, and a run with
// dozens of findings needs a bound on how many it will chase in one pass.
const hardenMaxClusters = 5

// hardenFailureTextCap is the character cap on a cluster's rendered
// FailureText — the budget harden's own fix-step prompt allows this text.
const hardenFailureTextCap = 4096

// hardenTriggerPrefixLen is how much of FailureText is compared against a
// recorded healing.hardened[].trigger to decide AlreadyHardened. Harden
// itself only ever wrote a trigger from a FailureText this function
// produced, so comparing a stable-length prefix is enough to recognize a
// repeat without storing (and comparing) the full text.
const hardenTriggerPrefixLen = 200

// hardenTriggerMinPrefixLen is the shortest recorded trigger key that may
// match a longer failure key as a prefix. A key shorter than this matches
// only an equal key, so a short trigger cannot claim an unrelated failure.
const hardenTriggerMinPrefixLen = 100

// shipStateHardenClusters groups review findings into harden clusters (see
// ship_state's harden_clusters tool-description line for the full
// contract). It is read-only: no ship state field is written. With no
// live ship run for the branch, AlreadyHardened is false for every
// cluster — harden_clusters works standalone, outside /ship, exactly like
// healing_record's read side.
func shipStateHardenClusters(root, workDir string, in ShipStateIn) (any, error) {
	findings, err := hardenParseFindings(in.Detail)
	if err != nil {
		return nil, err
	}

	clusters, suppressed, loneDisagree := hardenBuildClusters(findings)
	fixNow, staysDeferred, evidenceOnly := hardenSplitFindings(findings)

	triggers, err := hardenLiveTriggers(root, workDir, detailStr(in.Detail, "branch"))
	if err != nil {
		return nil, err
	}
	for i := range clusters {
		clusters[i].AlreadyHardened = hardenAnyTriggerMatches(triggers, clusters[i].FailureText)
	}

	dirty, err := hardenDirtySurfaces(activeWorktreeRootSafe())
	if err != nil {
		return nil, err
	}

	return HardenClustersOut{
		Clusters:      clusters,
		Suppressed:    suppressed,
		LoneDisagree:  loneDisagree,
		DirtySurfaces: dirty,
		FixNow:        fixNow,
		StaysDeferred: staysDeferred,
		EvidenceOnly:  evidenceOnly,
		Narration: fmt.Sprintf(
			"harden_clusters: %d cluster(s), %d suppressed, %d lone-disagree file(s), %d dirty surface(s), %d fix-now, %d stays-deferred, %d evidence-only finding(s).",
			len(clusters), len(suppressed), len(loneDisagree), len(dirty), len(fixNow), len(staysDeferred), len(evidenceOnly)),
		Next: hardenClustersNext(clusters, len(fixNow)),
	}, nil
}

// hardenParseFindings validates and extracts detail.findings. Every
// finding needs a non-empty file, a severity from dimensions.ValidSeverities
// (case-insensitive, stored lowercase — mirrors shipStateDefer), and a
// verdict from hardenVerdicts; an optional reason must be one of
// history.DeferredReasons() when present. The verdict not-evaluated needs
// the reason below-threshold. The optional line, deferredId and fixedInRun
// are read by hardenOptionalFields.
func hardenParseFindings(d map[string]any) ([]HardenClusterFinding, error) {
	const usage = "Pass detail.findings as a JSON array of {file, severity, title, body, verdict, reason?, line?, deferredId?, fixedInRun?} objects, then retry ship_state harden_clusters."

	raw, ok := d["findings"]
	if !ok || raw == nil {
		return nil, &mcpserver.DomainError{
			Msg:        "harden_clusters: detail.findings is required",
			Suggestion: usage,
		}
	}
	items, isList := raw.([]any)
	if !isList {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("harden_clusters: detail.findings must be an array, got %T", raw),
			Suggestion: usage,
		}
	}

	severities := strings.Join(dimensions.ValidSeverities, " | ")
	verdicts := strings.Join(hardenVerdicts, " | ")
	reasons := strings.Join(history.DeferredReasons(), " | ")

	findings := make([]HardenClusterFinding, 0, len(items))
	for i, item := range items {
		m, isObj := item.(map[string]any)
		if !isObj {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("harden_clusters: detail.findings[%d] must be an object, got %T", i, item),
				Suggestion: fmt.Sprintf("Pass detail.findings[%d] as a {file, severity, title, body, verdict, reason?} object, then retry ship_state harden_clusters.", i),
			}
		}

		file, _ := m["file"].(string)
		if strings.TrimSpace(file) == "" {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("harden_clusters: detail.findings[%d].file is required and must be a non-empty string", i),
				Suggestion: fmt.Sprintf("Set detail.findings[%d].file to the finding's file path, then retry ship_state harden_clusters.", i),
			}
		}

		rawSeverity, _ := m["severity"].(string)
		severity := strings.ToLower(strings.TrimSpace(rawSeverity))
		if !slices.Contains(dimensions.ValidSeverities, severity) {
			return nil, &mcpserver.DomainError{
				Msg: fmt.Sprintf("harden_clusters: detail.findings[%d].severity %q is not a recognised review severity — accepted values are %s",
					i, rawSeverity, severities),
				Suggestion: fmt.Sprintf("Set detail.findings[%d].severity to one of %s (case-insensitive), then retry ship_state harden_clusters.", i, severities),
			}
		}

		verdict, _ := m["verdict"].(string)
		if !slices.Contains(hardenVerdicts, verdict) {
			return nil, &mcpserver.DomainError{
				Msg: fmt.Sprintf("harden_clusters: detail.findings[%d].verdict %q is not a recognised verdict — accepted values are %s",
					i, verdict, verdicts),
				Suggestion: fmt.Sprintf("Set detail.findings[%d].verdict to one of %s, then retry ship_state harden_clusters.", i, verdicts),
			}
		}

		var reason string
		if v, ok := m["reason"]; ok && v != nil {
			s, isStr := v.(string)
			if !isStr {
				return nil, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("harden_clusters: detail.findings[%d].reason must be a string, got %T", i, v),
					Suggestion: fmt.Sprintf("Set detail.findings[%d].reason to one of %s, or omit it entirely, then retry ship_state harden_clusters.", i, reasons),
				}
			}
			reason = s
		}
		if reason != "" && !history.ValidDeferredReason(reason) {
			return nil, &mcpserver.DomainError{
				Msg: fmt.Sprintf("harden_clusters: detail.findings[%d].reason %q is not a recognised deferral reason — accepted values are %s",
					i, reason, reasons),
				Suggestion: fmt.Sprintf("Set detail.findings[%d].reason to one of %s, or omit it entirely, then retry ship_state harden_clusters.", i, reasons),
			}
		}

		if verdict == hardenVerdictNotEvaluated && reason != history.ReasonBelowThreshold {
			return nil, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("harden_clusters: detail.findings[%d].verdict not-evaluated needs reason below-threshold, got %q", i, reason),
				Suggestion: "use not-evaluated only for a below-threshold finding, then retry ship_state harden_clusters",
			}
		}

		line, deferredID, fixedInRun, err := hardenOptionalFields(m, i)
		if err != nil {
			return nil, err
		}

		title, _ := m["title"].(string)
		body, _ := m["body"].(string)
		findings = append(findings, HardenClusterFinding{
			File: file, Severity: severity, Title: title, Body: body, Verdict: verdict, Reason: reason,
			Line: line, DeferredID: deferredID, FixedInRun: fixedInRun,
		})
	}
	return findings, nil
}

// hardenOptionalFields reads the optional line (a whole number), deferredId
// (a string, trimmed: a blank value is no id) and fixedInRun (a bool) of
// detail.findings[i]. A key that is absent or null gives the zero value. A
// value of another type is a
// DomainError that names the field and the type it needs.
//
// The string and bool checks repeat the type checks of shipDetailString and
// shipDetailBool on purpose. Those helpers read a key of the top-level detail
// map, so their messages say detail.<key>. A wrong value here sits inside one
// finding of the array, and the message must say detail.findings[i].<key> so
// the caller can see which finding to fix (hardenFieldTypeError).
func hardenOptionalFields(m map[string]any, i int) (line int, deferredID string, fixedInRun bool, err error) {
	if v, ok := m["line"]; ok && v != nil {
		n, isInt := healingInt(v)
		if !isInt {
			return 0, "", false, hardenFieldTypeError(i, "line", "whole number", v)
		}
		line = n
	}
	if v, ok := m["deferredId"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr {
			return 0, "", false, hardenFieldTypeError(i, "deferredId", "string", v)
		}
		// A blank or whitespace id means no id, as in healingDeferredID.
		deferredID = strings.TrimSpace(s)
	}
	if v, ok := m["fixedInRun"]; ok && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return 0, "", false, hardenFieldTypeError(i, "fixedInRun", "boolean", v)
		}
		fixedInRun = b
	}
	return line, deferredID, fixedInRun, nil
}

// hardenFieldTypeError builds the DomainError for an optional field of
// detail.findings[i] whose value has the wrong type. typeName is the type
// the field needs, in plain words; got is the value that was passed.
func hardenFieldTypeError(i int, field, typeName string, got any) error {
	return &mcpserver.DomainError{
		Msg:        fmt.Sprintf("harden_clusters: detail.findings[%d].%s must be a %s, got %T", i, field, typeName, got),
		Suggestion: fmt.Sprintf("Set detail.findings[%d].%s to a %s, or omit it, then retry ship_state harden_clusters.", i, field, typeName),
	}
}

// hardenIsDisagree reports whether a finding counts as "disagree" for the
// lone-disagree rule — by its own verdict, or by a reason the reviewer
// recorded as disagree instead (received-review lets a human record either).
func hardenIsDisagree(f HardenClusterFinding) bool {
	return f.Verdict == hardenVerdictDisagree || f.Reason == history.ReasonDisagree
}

// hardenBuildClusters groups findings by file. A below-threshold finding
// joins the cluster of its file when the file has another finding that is
// not below-threshold; a file with only below-threshold findings forms no
// cluster, and those findings are reported through hardenSplitFindings
// instead. A below-threshold finding stays in its cluster even after a fix
// pass fixed it, so the cluster text is the same on a resumed run. A file
// whose lone finding is a disagree is set aside in loneDisagree instead of
// becoming a single-finding cluster nobody asked to fix; a file with two or
// more disagree findings still clusters normally. When more than
// hardenMaxClusters files remain, the ones with the fewest findings (ties
// broken alphabetically) are moved to suppressed instead of dropped
// silently.
func hardenBuildClusters(findings []HardenClusterFinding) (clusters []HardenCluster, suppressed, loneDisagree []string) {
	suppressed = []string{}
	loneDisagree = []string{}

	hasMain := map[string]bool{}
	for _, f := range findings {
		if f.Reason != history.ReasonBelowThreshold {
			hasMain[f.File] = true
		}
	}

	order := make([]string, 0, len(findings))
	byFile := map[string][]HardenClusterFinding{}
	for _, f := range findings {
		if f.Reason == history.ReasonBelowThreshold && !hasMain[f.File] {
			continue // reported in fixNow or staysDeferred only
		}
		if _, seen := byFile[f.File]; !seen {
			order = append(order, f.File)
		}
		byFile[f.File] = append(byFile[f.File], f)
	}

	type candidate struct {
		file     string
		findings []HardenClusterFinding
	}
	candidates := make([]candidate, 0, len(order))
	for _, file := range order {
		fs := byFile[file]
		if len(fs) == 1 && hardenIsDisagree(fs[0]) {
			loneDisagree = append(loneDisagree, file)
			continue
		}
		candidates = append(candidates, candidate{file: file, findings: fs})
	}

	// Most findings first; ties alphabetical by file path — the order the
	// cap below keeps, and the order clusters are returned in.
	sort.SliceStable(candidates, func(i, j int) bool {
		if len(candidates[i].findings) != len(candidates[j].findings) {
			return len(candidates[i].findings) > len(candidates[j].findings)
		}
		return candidates[i].file < candidates[j].file
	})
	if len(candidates) > hardenMaxClusters {
		for _, c := range candidates[hardenMaxClusters:] {
			suppressed = append(suppressed, c.file)
		}
		sort.Strings(suppressed)
		candidates = candidates[:hardenMaxClusters]
	}

	clusters = make([]HardenCluster, 0, len(candidates))
	for _, c := range candidates {
		clusters = append(clusters, HardenCluster{
			Key:         c.file,
			Findings:    c.findings,
			FailureText: hardenFailureText(c.findings),
		})
	}
	return clusters, suppressed, loneDisagree
}

// hardenFailureText renders a cluster's findings into the text handed to
// harden's fix step: "[<severity>] <title> — <verdict>\n<body>" per
// finding, findings separated by a blank line, the whole text capped at
// hardenFailureTextCap characters.
//
// Titles and bodies can come from untrusted PR review comments, and callers
// pass this text inside a double-quoted --failure-text "..." argument. A
// double quote in it could close that argument early and smuggle in a flag
// such as --auto, which would switch off harden's approval gate. So every
// double quote becomes a single quote, and every backslash (which could
// escape the closing quote) becomes a slash — the text can then never leave
// the quoted argument.
func hardenFailureText(findings []HardenClusterFinding) string {
	parts := make([]string, 0, len(findings))
	for _, f := range findings {
		parts = append(parts, fmt.Sprintf("[%s] %s — %s\n%s", f.Severity, f.Title, f.Verdict, f.Body))
	}
	return hardenCapRunes(hardenQuoteSafe.Replace(strings.Join(parts, "\n\n")), hardenFailureTextCap)
}

// hardenQuoteSafe neutralizes the two characters that can end a
// double-quoted argument: " and \.
var hardenQuoteSafe = strings.NewReplacer(`"`, `'`, `\`, `/`)

// hardenCapRunes returns the first n runes of s unchanged when s already
// has n or fewer — a plain byte slice could cut a multi-byte rune in half.
func hardenCapRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// hardenTriggerKey normalizes a FailureText or a recorded trigger for the
// AlreadyHardened comparison: surrounding white space is trimmed before and
// after the hardenTriggerPrefixLen cap. FailureText ends with a newline, and
// rendered tool output drops it, so a trigger copied from that output would
// not match an exact comparison.
func hardenTriggerKey(s string) string {
	return strings.TrimSpace(hardenCapRunes(strings.TrimSpace(s), hardenTriggerPrefixLen))
}

// hardenTriggerMatches reports whether a recorded trigger covers a failure
// text. Both sides are normalized by hardenTriggerKey. They match when the
// keys are equal, or when the recorded key is a prefix of the failure key
// and has at least hardenTriggerMinPrefixLen runes. A trigger that was cut
// short when it was copied still matches its failure.
func hardenTriggerMatches(recorded, failure string) bool {
	rk := hardenTriggerKey(recorded)
	fk := hardenTriggerKey(failure)
	if rk == "" {
		return false
	}
	if rk == fk {
		return true
	}
	return utf8.RuneCountInString(rk) >= hardenTriggerMinPrefixLen && strings.HasPrefix(fk, rk)
}

// hardenAnyTriggerMatches reports whether any recorded trigger matches the
// failure text by hardenTriggerMatches.
func hardenAnyTriggerMatches(triggers []string, failure string) bool {
	for _, t := range triggers {
		if hardenTriggerMatches(t, failure) {
			return true
		}
	}
	return false
}

// hardenLiveTriggers returns the healing.hardened[].trigger values
// recorded in the live ship run for
// branchIn, across both phases (started and done) — either one means
// harden already targeted that exact failure.
// No ship state for the branch is not an error: it returns an empty list, so
// AlreadyHardened comes back false for every cluster. A healing or
// healing.hardened value of the wrong JSON type is a DataError: the ship state
// is damaged, as healingObject and healingList also refuse it.
func hardenLiveTriggers(root, workDir, branchIn string) ([]string, error) {
	st, err := shipResolveAndFind(branchIn, workDir, root)
	if errors.Is(err, errNoShipState) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	healing, err := shipDataHealing(st.Data)
	var hardened []any
	if err == nil {
		hardened, err = shipDataList(healing, "hardened", "healing.hardened")
	}
	if err != nil {
		return nil, &mcpserver.DataError{
			Msg:        fmt.Sprintf("harden_clusters: %s in %s — the ship state is damaged", err.Error(), st.Path),
			Suggestion: fmt.Sprintf("Do not retry. Tell the user to repair the ship state file %s: set data.healing to {} or data.healing.hardened to [], or remove the key.", st.Path),
		}
	}
	triggers := make([]string, 0, len(hardened))
	for _, h := range hardened {
		m, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["trigger"].(string); t != "" {
			triggers = append(triggers, t)
		}
	}
	return triggers, nil
}

// hardenSplitFindings sorts every finding into fixNow, staysDeferred or
// evidenceOnly, in input order. All three results are non-nil. The reason
// of a finding decides its list; when the reason is empty, the verdict
// decides:
//
//	below-threshold with a deferredId, fixedInRun false  -> fixNow
//	below-threshold with a deferredId, fixedInRun true   -> none (a fix pass fixed it)
//	below-threshold without a deferredId                 -> staysDeferred
//	needs-direction                                      -> staysDeferred
//	disagree, wont-fix, agree-won't-fix                  -> evidenceOnly
//	agree-will-fix                                       -> none (already fixed)
//
// The split does not change which findings sit in a cluster.
func hardenSplitFindings(findings []HardenClusterFinding) (fixNow, staysDeferred, evidenceOnly []HardenClusterFinding) {
	fixNow = []HardenClusterFinding{}
	staysDeferred = []HardenClusterFinding{}
	evidenceOnly = []HardenClusterFinding{}
	for _, f := range findings {
		key := f.Reason
		if key == "" {
			key = f.Verdict
		}
		switch key {
		case history.ReasonBelowThreshold:
			switch {
			case f.DeferredID == "":
				staysDeferred = append(staysDeferred, f)
			case !f.FixedInRun:
				fixNow = append(fixNow, f)
			}
		case history.ReasonNeedsDirection:
			staysDeferred = append(staysDeferred, f)
		case history.ReasonDisagree, history.ReasonWontFix, hardenVerdictAgreeWontFix:
			evidenceOnly = append(evidenceOnly, f)
		}
	}
	return fixNow, staysDeferred, evidenceOnly
}

// hardenClustersNext renders the dispatch instruction for HardenClustersOut.
// fixNow is the number of findings in the fixNow list: when it is above
// zero, the instruction also asks for one fix pass for them, whether or not
// there are clusters to run.
func hardenClustersNext(clusters []HardenCluster, fixNow int) string {
	if len(clusters) == 0 {
		if fixNow > 0 {
			return fmt.Sprintf("no clusters to harden. Run one fix pass for %d fix-now finding(s)", fixNow)
		}
		return "no clusters — skip"
	}
	pending := 0
	for _, c := range clusters {
		if !c.AlreadyHardened {
			pending++
		}
	}
	if pending == 0 {
		if fixNow > 0 {
			return fmt.Sprintf("all clusters already hardened — commit leftover edits, then run one fix pass for %d fix-now finding(s)", fixNow)
		}
		return "all clusters already hardened — commit leftover edits"
	}
	if fixNow > 0 {
		return fmt.Sprintf("dispatch %d cluster(s), then run one fix pass for %d fix-now finding(s)", pending, fixNow)
	}
	return fmt.Sprintf("dispatch %d cluster(s) with alreadyHardened:false, one at a time", pending)
}

// ---------------------------------------------------------------------------
// Ship state -> cluster findings
// ---------------------------------------------------------------------------

// hardenShipVerdicts is the Go form of the Ship mapping table in
// plugins/sdlc/skills/harden/review-clusters.md: deferral reason -> verdict.
var hardenShipVerdicts = map[string]string{
	history.ReasonWontFix:        hardenVerdictAgreeWontFix,
	history.ReasonDisagree:       hardenVerdictDisagree,
	history.ReasonNeedsDirection: hardenVerdictNeedsDirection,
	history.ReasonBelowThreshold: hardenVerdictNotEvaluated,
}

// hardenFindingsMax is the most findings hardenFindingsFromShip returns.
const hardenFindingsMax = 500

// hardenShipFindings is the result of hardenFindingsFromShip.
type hardenShipFindings struct {
	// Findings holds the mapped findings, in stored order. Never nil.
	Findings []HardenClusterFinding
	// Cut is true when the input held more than hardenFindingsMax findings.
	Cut bool
	// Skipped counts the entries that cannot be read: an entry that is not an
	// object, and a deferredFindings entry with an unknown reason. A
	// healing.fixed record with a deferredId is not counted: it is left out
	// on purpose. When Cut is true, only the entries read before the cut are
	// counted.
	Skipped int
}

// hardenFindingsFromShip builds the harden_clusters input from the Data map
// of a ship state: healing.fixed records with no deferredId (verdict
// agree-will-fix), then deferredFindings entries. FixedInRun is false on
// every finding, so the result is what harden saw before its fix pass. The
// reason of a deferredFindings entry is read by deferredReason, so an empty
// reason counts as below-threshold, as in shipBuildReviewLedger.
//
// data.healing must be an object, or absent or null (an empty object).
// data.healing.fixed and data.deferredFindings must be lists, or absent. A
// value of another shape, null included for a list, returns a
// *shipDataShapeError for the first bad field (healing, then healing.fixed,
// then deferredFindings) and no finding. An entry that is not an object, a
// healing.fixed record with a deferredId (its run entry already stands for
// it) and a deferredFindings entry with an unknown reason give no finding;
// the first and the last are counted in Skipped. A field of the wrong type
// reads as its empty value. The walk is its own, not shared with
// shipBuildReviewLedger: that one counts entries and skips fixedInRun
// entries, and this one builds finding objects from all entries.
//
// The caller is the harden step detail of the dashboard snapshot. It feeds
// the findings to hardenBuildClusters and hardenSplitFindings.
func hardenFindingsFromShip(data map[string]any) (hardenShipFindings, error) {
	healing, err := shipDataHealing(data)
	if err != nil {
		return hardenShipFindings{}, err
	}
	fixed, err := shipDataList(healing, "fixed", "healing.fixed")
	if err != nil {
		return hardenShipFindings{}, err
	}
	deferred, err := shipDataList(data, "deferredFindings", "deferredFindings")
	if err != nil {
		return hardenShipFindings{}, err
	}

	out := hardenShipFindings{Findings: []HardenClusterFinding{}}
	// add appends f, or sets Cut when the input holds more than
	// hardenFindingsMax findings.
	add := func(f HardenClusterFinding) (full bool) {
		if len(out.Findings) >= hardenFindingsMax {
			out.Cut = true
			return true
		}
		out.Findings = append(out.Findings, f)
		return false
	}

	for _, entry := range fixed {
		m, isObj := entry.(map[string]any)
		if !isObj {
			out.Skipped++
			continue
		}
		if strings.TrimSpace(dashboardStr(m["deferredId"])) != "" {
			continue // its run entry already stands for it
		}
		if add(HardenClusterFinding{
			File:     dashboardStr(m["file"]),
			Severity: dashboardStr(m["severity"]),
			Title:    dashboardStr(m["title"]),
			Verdict:  hardenVerdictAgreeWillFix,
		}) {
			return out, nil
		}
	}

	for _, entry := range deferred {
		m, isObj := entry.(map[string]any)
		if !isObj {
			out.Skipped++
			continue
		}
		reason := deferredReason(m)
		verdict, known := hardenShipVerdicts[reason]
		if !known {
			out.Skipped++
			continue
		}
		if add(HardenClusterFinding{
			File:       dashboardStr(m["file"]),
			Severity:   dashboardStr(m["severity"]),
			Title:      dashboardStr(m["title"]),
			Body:       dashboardStr(m["description"]),
			Verdict:    verdict,
			Reason:     reason,
			Line:       dashboardInt(m["line"]),
			DeferredID: strings.TrimSpace(dashboardStr(m["deferredId"])),
		}) {
			return out, nil
		}
	}
	return out, nil
}

// deferredReason returns the reason of a data.deferredFindings entry. An
// empty or absent reason, or one that is not a string, is
// history.ReasonBelowThreshold: an entry from before the reason field was a
// below-threshold deferral. A nil m gives history.ReasonBelowThreshold.
// Callers: shipBuildReviewLedger, renderShipReportDeferred,
// hardenFindingsFromShip and dashboardHardenFixPass.
func deferredReason(m map[string]any) string {
	if reason, _ := m["reason"].(string); reason != "" {
		return reason
	}
	return history.ReasonBelowThreshold
}

// shipDataShapeError reports a ship state value that has the wrong JSON
// shape. Its text starts with "<Field> of the ship state is not <Want>".
type shipDataShapeError struct {
	Field string // the key path, for example healing.fixed
	Want  string // the shape the readers need: "a list" or "an object"
	Found any    // the stored value
}

// Error returns "<Field> of the ship state is not <Want> (found <type>)".
func (e *shipDataShapeError) Error() string {
	return fmt.Sprintf("%s of the ship state is not %s (found %s)", e.Field, e.Want, jsonTypeName(e.Found))
}

// shipDataList returns the list m[key] of a ship state. field is the key path
// that an error names. An absent key gives no list and no error. A present
// value that is not a list, null included, gives a *shipDataShapeError: the
// same rule as healingList, which the writer applies. Callers:
// hardenFindingsFromShip, the harden step detail of the dashboard and
// dashboardQueueDeferredList.
func shipDataList(m map[string]any, key, field string) ([]any, error) {
	raw, present := m[key]
	if !present {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, &shipDataShapeError{Field: field, Want: "a list", Found: raw}
	}
	return list, nil
}

// shipDataHealing returns data.healing of a ship state. An absent or null
// value is an empty object, as in healingObject. A value that is not an
// object gives a *shipDataShapeError and a nil map. Callers:
// hardenFindingsFromShip and dashboardHardenDetail.
func shipDataHealing(data map[string]any) (map[string]any, error) {
	raw := data["healing"]
	if raw == nil {
		return map[string]any{}, nil
	}
	healing, ok := raw.(map[string]any)
	if !ok {
		return nil, &shipDataShapeError{Field: "healing", Want: "an object", Found: raw}
	}
	return healing, nil
}

// ---------------------------------------------------------------------------
// dirtySurfaces: harden-surface paths with uncommitted edits
// ---------------------------------------------------------------------------

// hardenSurfaceRoots are the harden-surface paths dirtySurfaces checks for
// uncommitted edits, relative to the active worktree root: guardrails (and
// the reviewThreshold default) live in config.toml, review dimensions and
// Copilot instructions are each a directory of their own files.
var hardenSurfaceRoots = []string{
	".sdlc-v2/config.toml",
	".sdlc-v2/review-dimensions",
	".github/instructions",
}

// hardenSurfaceStatus is a seam over `git status --porcelain -- <surfaces>`
// — the same execx.Run call gitx.Status makes, plus a pathspec limiting it
// to hardenSurfaceRoots so unrelated dirty files elsewhere in the worktree
// never make a surface look dirty. KeepLeadingSpace keeps the first line's
// status column (" M path"), which hardenSurfacePath reads by position.
// Most tests swap this var out instead of exercising real git; one test
// runs the real command to pin the status-column behavior.
var hardenSurfaceStatus = func(dir string) (string, error) {
	args := append([]string{"status", "--porcelain", "--"}, hardenSurfaceRoots...)
	out, err := execx.Run("git", args, execx.Options{Dir: dir, KeepLeadingSpace: true})
	if err != nil {
		return "", fmt.Errorf("gitx: status: %w", err)
	}
	return out, nil
}

// hardenSurfacePath extracts the path from one `git status --porcelain`
// line: two status letters, a space, then the path — or "old -> new" for a
// rename, whose destination is what matters here.
func hardenSurfacePath(line string) string {
	line = strings.TrimRight(line, "\r")
	if len(line) < 4 {
		return strings.TrimSpace(line)
	}
	path := strings.TrimSpace(line[3:])
	if idx := strings.Index(path, " -> "); idx >= 0 {
		path = path[idx+4:]
	}
	return strings.Trim(path, `"`)
}

// hardenDirtySurfaces reports which of hardenSurfaceRoots has a pending
// edit in dir's working tree, in hardenSurfaceRoots order. A git status
// failure is a DomainError, never silently an empty list — harden must
// never skip committing a surface it failed to check.
func hardenDirtySurfaces(dir string) ([]string, error) {
	out, err := hardenSurfaceStatus(dir)
	if err != nil {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("harden_clusters: git status failed: %s", err.Error()),
			Suggestion: "Check that " + dir + " is a readable git working tree, then retry ship_state harden_clusters.",
			Cause:      err,
		}
	}
	lines := strings.Split(out, "\n")
	dirty := []string{}
	for _, root := range hardenSurfaceRoots {
		for _, line := range lines {
			if line == "" {
				continue
			}
			path := hardenSurfacePath(line)
			if path == root || strings.HasPrefix(path, root+"/") {
				dirty = append(dirty, root)
				break
			}
		}
	}
	return dirty, nil
}
