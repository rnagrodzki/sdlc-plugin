// Package items stores deferred items and failure log entries as one Markdown
// file each, so git can share them across a team.
//
// This file holds the mask and the size limits of item text. An item can reach
// a public commit and stays in the git history, so each caller masks private
// data first and truncates second. The shared mask in internal/telemetry stays
// unchanged: other callers need real paths in their texts.
package items

import (
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

const (
	// BodyMaxBytes is the size limit of the text of one item, after the mask.
	// The marker line is part of the limit.
	BodyMaxBytes = 32 << 10
	// LineMaxRunes is the length limit of one header value and of each text that
	// a warning or an error copies. The "…" at the end is part of the limit.
	LineMaxRunes = 500
	// truncateMarker is the last line of a truncated body. The number in it is
	// text: a test compares it with BodyMaxBytes.
	truncateMarker = "[The text was truncated at 32 KiB.]"
)

const (
	redacted  = "[REDACTED]"
	keyMarker = "[private-key:REDACTED]"
	// urlUserMark stands in for the user information of a URL while
	// telemetry.Redact runs. Without it, the email pattern of the shared mask
	// takes "pass@host.com" out of the URL and the host is lost.
	urlUserMark = ""
)

// Patterns of the mask that telemetry.Redact does not cover. Each marker that
// a pattern writes is either not matched by any pattern or matched and written
// again as the same text, so MaskText is idempotent.
var (
	privateKeyRe = regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)

	// User name and password in a URL, or the marker of an earlier pass.
	urlUserRe = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://)(?:\[REDACTED\]|[^\s/@:]*:[^\s/@]+)@`)

	// Telemetry.Redact matches only "Bearer" in this exact case.
	bearerRe = regexp.MustCompile(`(?i)\bbearer[ \t]+[A-Za-z0-9._~+/=\-]{16,}`)

	// Access tokens with a known prefix.
	prefixTokenRe = regexp.MustCompile(`(?i)\b(?:gh[pous]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abeoprs]-[A-Za-z0-9\-]{10,}|sk-[A-Za-z0-9_\-]{20,}|AKIA[A-Z0-9]{16})`)

	// Name, separator and value. The name may have a prefix, as in
	// "client_secret". The value is quoted, or runs up to a space or a
	// delimiter. The separator holds no line break.
	// A marker of this mask is a value too, so a second pass writes it again as
	// the same text, and a "}" after it stays.
	secretValueRe = regexp.MustCompile(`(?i)\b([A-Za-z0-9_\-]*(?:token|password|passwd|secret|api[_\-]?key)["']?[ \t]*(?::=|=|:)[ \t]*)("[^"\n]*"|'[^'\n]*'|\[(?:[a-z\-]+:)?REDACTED[^\]\s]*\]|[^\s,;&"']+)`)

	// Home folders of other users, on macOS, Linux and Windows. The group 1 text
	// before the folder is kept.
	unixHomeRe = regexp.MustCompile(`(?im)(^|[^\w.\-~/]|://)/(?:Users|home)/[^/\s"'<>:;,()\[\]]+`)
	winHomeRe  = regexp.MustCompile(`(?i)\b[A-Z]:[\\/]Users[\\/][^\\/\s"'<>:;,|*?]+`)

	lineBreakRe = regexp.MustCompile(`\r\n|[\r\n\x{2028}\x{2029}\x{0085}]`)
)

// MaskText masks private data in s: bearer tokens, JWTs, cookies, cloud ids and
// email addresses (telemetry.Redact), private key blocks, user names and
// passwords in URLs, access tokens with a known prefix, values after names
// such as token= or password:, and home folder paths. Text with no private data
// stays unchanged. MaskText(MaskText(s)) equals MaskText(s).
func MaskText(s string) string {
	if s == "" {
		return s
	}
	s = privateKeyRe.ReplaceAllString(s, keyMarker)
	s = urlUserRe.ReplaceAllString(s, "${1}"+urlUserMark+"@")
	s = telemetry.Redact(s)
	s = strings.ReplaceAll(s, urlUserMark, redacted)
	s = bearerRe.ReplaceAllString(s, "Bearer "+redacted)
	s = prefixTokenRe.ReplaceAllString(s, "[token:REDACTED]")
	s = maskSecretValues(s)
	s = maskHome(s)
	return s
}

// MaskLine masks s, joins its lines with a space and truncates it to
// LineMaxRunes runes. The "…" that marks a cut is part of the limit. Header
// values and each text that a message copies use it.
func MaskLine(s string) string {
	s = lineBreakRe.ReplaceAllString(MaskText(s), " ")
	if utf8.RuneCountInString(s) > LineMaxRunes {
		s = telemetry.TruncateRunes(s, LineMaxRunes-1)
	}
	return s
}

// TruncateBody cuts s so that the result, truncateMarker included, holds at
// most BodyMaxBytes. It cuts at a character boundary and puts the marker on a
// last line of its own. The caller masks s first: a mask after the cut can
// miss a token that the cut split.
func TruncateBody(s string) (out string, truncated bool) {
	if len(s) <= BodyMaxBytes {
		return s, false
	}
	const tail = "\n" + truncateMarker
	cut := BodyMaxBytes - len(tail)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], "\r\n") + tail, true
}

// maskHome replaces the home folders in s with "~".
func maskHome(s string) string {
	if home := processHome(); home != "" {
		s = replaceFolder(s, home)
	}
	s = winHomeRe.ReplaceAllString(s, "~")
	return unixHomeRe.ReplaceAllString(s, "${1}~")
}

// maskSecretValues replaces the value after a secret name with redacted. It
// skips a name that stands in a marker of this mask, as in "[token:REDACTED]".
func maskSecretValues(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range secretValueRe.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > 0 && s[m[0]-1] == '[' {
			continue
		}
		b.WriteString(s[last:m[3]])
		b.WriteString(redacted)
		last = m[1]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// processHome returns the home folder of the process, or "" when it has none
// or when masking it would mask each path (the root folder).
func processHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	home = strings.TrimRight(home, `/\`)
	if len(home) < 2 {
		return ""
	}
	return home
}

var (
	folderMu sync.Mutex
	folderRe = map[string]*regexp.Regexp{}
)

// replaceFolder replaces each whole path segment run that equals folder with
// "~". It leaves "/Users/jonathan" alone when folder is "/Users/jo", and it
// leaves "/opt/Users/jo" alone.
func replaceFolder(s, folder string) string {
	folderMu.Lock()
	re, ok := folderRe[folder]
	if !ok {
		if len(folderRe) > 8 {
			folderRe = map[string]*regexp.Regexp{}
		}
		re = regexp.MustCompile(`(?i)(^|[^\w.\-~/]|://)` + regexp.QuoteMeta(folder) + `([/\\]|[^\w.\-~]|$)`)
		folderRe[folder] = re
	}
	folderMu.Unlock()
	// The pattern takes the char after the folder, so two folders that touch
	// by one char (in "HOME HOME") need a second pass to mask both.
	for i := 0; i < 2; i++ {
		s = re.ReplaceAllString(s, "${1}~${2}")
	}
	return s
}
