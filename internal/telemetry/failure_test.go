package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ---------------------------------------------------------------------------
// Classify — fixture set matching JS classify() outcomes
// ---------------------------------------------------------------------------

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		sig  Signal
		want string
	}{
		// hook-block: deny reason with R20/R21 codes
		{"deny R20", Signal{HookDenyReason: "R20: blocked by hook"}, "hook-block"},
		{"deny R21", Signal{HookDenyReason: "R21: denied"}, "hook-block"},
		// hook-block beats transport (priority order)
		{"deny R20 + 500", Signal{HookDenyReason: "R20: blocked", HTTPStatus: 500}, "hook-block"},

		// schema via deny reason
		{"deny R19", Signal{HookDenyReason: "R19: content violation"}, "schema"},
		{"deny C13", Signal{HookDenyReason: "C13: placeholder"}, "schema"},
		{"deny R18", Signal{HookDenyReason: "R18: template"}, "schema"},
		{"deny R25", Signal{HookDenyReason: "R25"}, "schema"},
		{"deny G15", Signal{HookDenyReason: "G15"}, "schema"},

		// link-verification: exact rPath equality
		{"rPath R22", Signal{RPath: "R22"}, "link-verification"},
		// rPath R22x falls through (not a prefix match)
		{"rPath R22x fallthrough", Signal{RPath: "R22x"}, "unknown"},

		// auth: 401 or message keywords
		{"http 401", Signal{HTTPStatus: 401}, "auth"},
		{"msg unauthorized", Signal{ErrorMessage: "unauthorized access"}, "auth"},
		{"msg cloudId", Signal{ErrorMessage: "cloudId not found"}, "auth"},
		{"msg namespace", Signal{ErrorMessage: "namespace error"}, "auth"},
		{"http 403", Signal{HTTPStatus: 403}, "auth"},
		// auth beats workflow when msg contains "unauthorized"
		{"400 + unauthorized transition", Signal{HTTPStatus: 400, ErrorMessage: "unauthorized transition"}, "auth"},

		// workflow: 400 with workflow keywords
		{"400 transition", Signal{HTTPStatus: 400, ErrorMessage: "bad transition"}, "workflow"},
		{"400 workflow", Signal{HTTPStatus: 400, ErrorMessage: "workflow error"}, "workflow"},
		{"400 invalid status", Signal{HTTPStatus: 400, ErrorMessage: "invalid status"}, "workflow"},
		// case insensitive
		{"400 Invalid Status", Signal{HTTPStatus: 400, ErrorMessage: "Invalid Status change"}, "workflow"},

		// schema: 400 without workflow keywords
		{"400 generic", Signal{HTTPStatus: 400, ErrorMessage: "bad request"}, "schema"},
		{"400 no msg", Signal{HTTPStatus: 400}, "schema"},

		// transport: 5xx or connection errors
		{"http 500", Signal{HTTPStatus: 500}, "transport"},
		{"http 503", Signal{HTTPStatus: 503}, "transport"},
		{"msg ECONNREFUSED", Signal{ErrorMessage: "ECONNREFUSED"}, "transport"},
		{"msg ETIMEDOUT", Signal{ErrorMessage: "ETIMEDOUT"}, "transport"},
		{"msg fetch failed", Signal{ErrorMessage: "fetch failed"}, "transport"},
		// case insensitive
		{"msg Fetch Failed", Signal{ErrorMessage: "Fetch Failed"}, "transport"},

		// unknown: no signal
		{"empty signal", Signal{}, "unknown"},
		// msg "workflow" alone (no 400) → unknown
		{"msg workflow no 400", Signal{ErrorMessage: "workflow"}, "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.sig)
			if got != tt.want {
				t.Fatalf("Classify(%+v) = %q, want %q", tt.sig, got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// ResolveSessionID
// ---------------------------------------------------------------------------

func TestResolveSessionID_ParamFirst(t *testing.T) {
	root := t.TempDir()
	got := ResolveSessionID("explicit-id", root)
	if got != "explicit-id" {
		t.Fatalf("expected explicit-id, got %q", got)
	}
}

func TestResolveSessionID_FileSecond(t *testing.T) {
	root := t.TempDir()
	markerDir := filepath.Join(root, paths.DataDir, "state")
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(markerDir, "mcp-session.id"), []byte("  file-id  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ResolveSessionID("", root)
	if got != "file-id" {
		t.Fatalf("expected file-id, got %q", got)
	}
}

func TestResolveSessionID_EnvThird(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SDLC_SESSION_ID", "env-id")
	got := ResolveSessionID("", root)
	if got != "env-id" {
		t.Fatalf("expected env-id, got %q", got)
	}
}

func TestResolveSessionID_FallbackPpid(t *testing.T) {
	root := t.TempDir()
	// Ensure env var is unset.
	t.Setenv("SDLC_SESSION_ID", "")
	got := ResolveSessionID("", root)
	if got == "" {
		t.Fatal("expected non-empty fallback")
	}
	// Should be a numeric string (ppid).
	for _, c := range got {
		if c < '0' || c > '9' {
			t.Fatalf("expected numeric fallback, got %q", got)
		}
	}
}

// ---------------------------------------------------------------------------
// redact (unexported, tested indirectly via Record + direct)
// ---------------------------------------------------------------------------

func TestRedact(t *testing.T) {
	tests := []struct {
		name  string
		input string
		check func(string) bool // returns true if OK
	}{
		{
			"bearer token",
			"Authorization: Bearer eyJhbGciOi.stuff",
			func(s string) bool { return strings.Contains(s, "Bearer [REDACTED]") && !strings.Contains(s, "eyJ") },
		},
		{
			"jwt standalone",
			"token eyJhbGciOiJSUzI1.payload.signature",
			func(s string) bool { return strings.Contains(s, "[jwt:REDACTED]") },
		},
		{
			"cookie",
			"Cookie:session=abc123;path=/",
			func(s string) bool { return strings.Contains(s, "cookie:[REDACTED]") },
		},
		{
			"email",
			"contact dev@example.org for help",
			func(s string) bool {
				return strings.Contains(s, "[email:REDACTED]") && !strings.Contains(s, "dev@")
			},
		},
		{
			"empty",
			"",
			func(s string) bool { return s == "" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redact(tt.input)
			if !tt.check(got) {
				t.Fatalf("redact(%q) = %q", tt.input, got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// TruncateRunes
// ---------------------------------------------------------------------------

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name string
		s    string
		n    int
		want string
	}{
		{"under limit", "abc", 5, "abc"},
		{"at limit", "abcde", 5, "abcde"},
		{"over limit keeps n runes plus ellipsis", "abcdef", 5, "abcde…"},
		{"multi-byte runes are not split", "zażółć", 3, "zaż…"},
		{"multi-byte at limit", "żółć", 4, "żółć"},
		{"empty input", "", 3, ""},
		{"zero n on non-empty input", "abc", 0, "…"},
		{"zero n on empty input", "", 0, ""},
		{"negative n counts as zero", "abc", -1, "…"},
		{"negative n on empty input", "", -5, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateRunes(tt.s, tt.n)
			if got != tt.want {
				t.Fatalf("TruncateRunes(%q, %d) = %q, want %q", tt.s, tt.n, got, tt.want)
			}
		})
	}
}
