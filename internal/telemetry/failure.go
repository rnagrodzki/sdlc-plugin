// Package telemetry provides MCP failure classification, telemetry recording,
// and session-ID resolution.  Ported from scripts/lib/mcp-failure.js.
//
// Key decisions:
//
//   - KD5 (resolution order): ResolveSessionID tries param first, then the
//     on-disk marker at .sdlc-v2/state/mcp-session.id, then the SDLC_SESSION_ID
//     env var.  This is a deliberate reshuffle from the JS source (which
//     checks env first) for the MCP-server context where the param carries
//     the caller's session.  The function is read-only; it never generates
//     the marker file.
//
//   - KD6 (dedup scope): internal/items.RecordFailure writes the failure as an
//     item file and gives one item for each day (UTC), class and tool. Two
//     different errors for the same tool and class on the same day collapse to
//     a single item.
//
//   - Classify and Signal are additive exports: the mcp_failure_record tool
//     consumes them.
//
//   - Legacy .claude/learnings/ fallback is dropped.
package telemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

// Classes is the closed set of failure classes (R26).
var Classes = []string{
	"transport", "auth", "schema", "workflow",
	"hook-block", "link-verification", "unknown",
}

// ---------------------------------------------------------------------------
// Signal / Classify
// ---------------------------------------------------------------------------

// Signal carries the raw inputs for failure classification.
type Signal struct {
	HTTPStatus     int
	ErrorMessage   string
	HookDenyReason string
	RPath          string
	ToolName       string
}

// Pre-compiled classification regexps.
var (
	hookBlockDenyRe = regexp.MustCompile(`R2[01]`)
	schemaDenyRe    = regexp.MustCompile(`(?:R19|C13|R18|R25|G15)`)
	authMsgRe       = regexp.MustCompile(`(?i)(?:cloudId|namespace|unauthorized)`)
	workflowMsgRe   = regexp.MustCompile(`(?i)(?:transition|workflow|invalid status)`)
	transportMsgRe  = regexp.MustCompile(`(?i)(?:ECONNREFUSED|ETIMEDOUT|fetch failed)`)
)

// Classify maps a Signal to one of the Classes.  The priority order matches
// the source classify() exactly: most-specific signal first.
func Classify(s Signal) string {
	msg := s.ErrorMessage
	deny := s.HookDenyReason

	// hook-block: deny reason contains R20 or R21.
	if deny != "" && hookBlockDenyRe.MatchString(deny) {
		return "hook-block"
	}
	// schema: deny reason matches content/placeholder/template violation codes.
	if deny != "" && schemaDenyRe.MatchString(deny) {
		return "schema"
	}
	// link-verification: exact rPath equality.
	if s.RPath == "R22" {
		return "link-verification"
	}

	// auth: 401 or message keywords.
	if s.HTTPStatus == 401 || authMsgRe.MatchString(msg) {
		return "auth"
	}
	if s.HTTPStatus == 403 {
		return "auth"
	}

	// workflow: 400 with workflow-specific message.
	if s.HTTPStatus == 400 && workflowMsgRe.MatchString(msg) {
		return "workflow"
	}
	// schema: 400 without workflow keywords.
	if s.HTTPStatus == 400 {
		return "schema"
	}

	// transport: 5xx or connection errors.
	if s.HTTPStatus >= 500 || transportMsgRe.MatchString(msg) {
		return "transport"
	}

	return "unknown"
}

// ---------------------------------------------------------------------------
// Failure / Record
// ---------------------------------------------------------------------------

// Failure is the structured record persisted by Record.
type Failure struct {
	Class     string
	Tool      string
	Site      string
	Project   string
	Error     string
	Recovered string
}

// Pre-compiled redactor regexps (order matches JS source).
var (
	bearerRe  = regexp.MustCompile(`Bearer [A-Za-z0-9._-]+`)
	jwtRe     = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	cookieRe  = regexp.MustCompile(`(?i)cookie:[^;\n]+`)
	cloudIdRe = regexp.MustCompile(`(?i)(?:cloudId|cloud_id)[=:\s"']+([0-9a-f-]{30,})`)
	emailRe   = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
)

// Redact applies the failure-log redactors (bearer, JWT, cookie, cloudId,
// email) to s. Exported for internal/tools' user-input evidence.
func Redact(s string) string { return redact(s) }

// TruncateRunes returns s unchanged when it holds at most n runes. Otherwise it
// keeps the first n runes and appends a trailing "…", so a cut result holds
// n+1 runes. A negative n counts as 0. It operates on runes (not bytes) so a
// multi-byte character is never split mid-sequence.
func TruncateRunes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// redact applies all redactor patterns to s in source order.
func redact(s string) string {
	if s == "" {
		return s
	}
	r := bearerRe.ReplaceAllString(s, "Bearer [REDACTED]")
	r = jwtRe.ReplaceAllString(r, "[jwt:REDACTED]")
	r = cookieRe.ReplaceAllString(r, "cookie:[REDACTED]")
	r = cloudIdRe.ReplaceAllStringFunc(r, func(match string) string {
		sub := cloudIdRe.FindStringSubmatch(match)
		if len(sub) > 1 && len(sub[1]) >= 6 {
			return fmt.Sprintf("cloudId=[REDACTED:%s…]", sub[1][:6])
		}
		return "cloudId=[REDACTED]"
	})
	r = emailRe.ReplaceAllString(r, "[email:REDACTED]")
	return r
}

// ---------------------------------------------------------------------------
// ResolveSessionID
// ---------------------------------------------------------------------------

// ResolveSessionID returns a stable session identifier following the KD5
// resolution chain:
//
//  1. param — explicit caller-supplied value (highest priority).
//  2. .sdlc-v2/state/mcp-session.id — on-disk marker file (trimmed).
//  3. SDLC_SESSION_ID env var.
//  4. Fallback to the parent process ID (best-effort, mirrors JS ppid).
//
// The function is read-only; it never creates the marker file.
func ResolveSessionID(param, root string) string {
	if param != "" {
		return param
	}

	markerPath := filepath.Join(root, paths.DataDir, paths.StateArtifactsSubdir, "mcp-session.id")
	if data, err := os.ReadFile(markerPath); err == nil {
		id := strings.TrimSpace(string(data))
		if id != "" {
			return id
		}
	}

	if env := os.Getenv("SDLC_SESSION_ID"); env != "" {
		return env
	}

	return strconv.Itoa(os.Getppid())
}
