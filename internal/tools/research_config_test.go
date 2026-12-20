package tools

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
)

// stubResearchLayers swaps the seam for one test.
func stubResearchLayers(t *testing.T, user, project map[string]any, err error) {
	t.Helper()
	orig := researchReadLocalLayers
	researchReadLocalLayers = func(string) (map[string]any, map[string]any, error) {
		return user, project, err
	}
	t.Cleanup(func() { researchReadLocalLayers = orig })
}

func researchLayer(v any) map[string]any {
	return map[string]any{"research": map[string]any{"maxParallelWorkers": v}}
}

func TestResolveResearchMaxParallelWorkers(t *testing.T) {
	tests := []struct {
		name    string
		user    map[string]any
		project map[string]any
		want    int
		refused bool
	}{
		{"no file", map[string]any{}, map[string]any{}, 4, false},
		{"no research section", map[string]any{"review": map[string]any{}}, map[string]any{}, 4, false},
		{"research without key", map[string]any{}, map[string]any{"research": map[string]any{}}, 4, false},
		{"one", map[string]any{}, researchLayer(float64(1)), 1, false},
		{"eight", map[string]any{}, researchLayer(float64(8)), 8, false},
		{"user layer only", researchLayer(float64(6)), map[string]any{}, 6, false},
		{"project wins over user", researchLayer(float64(6)), researchLayer(float64(2)), 2, false},
		{"zero", map[string]any{}, researchLayer(float64(0)), 0, true},
		{"nine", map[string]any{}, researchLayer(float64(9)), 0, true},
		{"fraction", map[string]any{}, researchLayer(2.5), 0, true},
		{"string", map[string]any{}, researchLayer("4"), 0, true},
		{"section not a table", map[string]any{}, map[string]any{"research": "x"}, 0, true},
		{"bad project value hides good user value", researchLayer(float64(3)), researchLayer(float64(0)), 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubResearchLayers(t, tt.user, tt.project, nil)
			got, err := resolveResearchMaxParallelWorkers("/repo")
			if tt.refused {
				var de *mcpserver.DomainError
				if !errors.As(err, &de) {
					t.Fatalf("want DomainError, got %v", err)
				}
				if !strings.HasPrefix(de.Msg, "research.maxParallelWorkers must be 1 to 8 (got ") {
					t.Errorf("Msg = %q", de.Msg)
				}
				wantSug := "Set [research] maxParallelWorkers in " + config.LocalFilesLabel + " to a whole number from 1 to 8."
				if de.Suggestion != wantSug {
					t.Errorf("Suggestion = %q", de.Suggestion)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestResolveResearchWorkersRefusedValue(t *testing.T) {
	t.Run("41 runes cut to 40 plus mark", func(t *testing.T) {
		stubResearchLayers(t, map[string]any{}, researchLayer(strings.Repeat("a", 41)), nil)
		_, err := resolveResearchMaxParallelWorkers("/repo")
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("want DomainError, got %v", err)
		}
		want := "(got " + strings.Repeat("a", 40) + "…)"
		if !strings.Contains(de.Msg, want) {
			t.Errorf("Msg = %q, want it to contain %q", de.Msg, want)
		}
	})

	t.Run("exactly 40 runes is not cut", func(t *testing.T) {
		stubResearchLayers(t, map[string]any{}, researchLayer(strings.Repeat("a", 40)), nil)
		_, err := resolveResearchMaxParallelWorkers("/repo")
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("want DomainError, got %v", err)
		}
		if strings.Contains(de.Msg, "…") {
			t.Errorf("Msg = %q, want no cut mark", de.Msg)
		}
	})

	t.Run("multi-byte rune at rune 40 stays whole", func(t *testing.T) {
		val := strings.Repeat("a", 39) + "é" + "tail"
		stubResearchLayers(t, map[string]any{}, researchLayer(val), nil)
		_, err := resolveResearchMaxParallelWorkers("/repo")
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("want DomainError, got %v", err)
		}
		if !utf8.ValidString(de.Msg) {
			t.Errorf("Msg is not valid UTF-8: %q", de.Msg)
		}
		want := "(got " + strings.Repeat("a", 39) + "é…)"
		if !strings.Contains(de.Msg, want) {
			t.Errorf("Msg = %q, want it to contain %q", de.Msg, want)
		}
	})

	t.Run("token-shaped value is masked", func(t *testing.T) {
		token := "ghp_" + strings.Repeat("A1b2C3d4", 4)
		stubResearchLayers(t, map[string]any{}, researchLayer(token), nil)
		_, err := resolveResearchMaxParallelWorkers("/repo")
		var de *mcpserver.DomainError
		if !errors.As(err, &de) {
			t.Fatalf("want DomainError, got %v", err)
		}
		if strings.Contains(de.Msg, "ghp_") || strings.Contains(de.Msg, "A1b2C3d4") {
			t.Errorf("Msg leaks the token: %q", de.Msg)
		}
		if !strings.Contains(de.Msg, "REDACTED") {
			t.Errorf("Msg = %q, want a redaction marker", de.Msg)
		}
	})

	t.Run("line breaks become spaces", func(t *testing.T) {
		stubResearchLayers(t, map[string]any{}, researchLayer("a\nb"), nil)
		_, err := resolveResearchMaxParallelWorkers("/repo")
		if err == nil || strings.ContainsAny(err.Error(), "\r\n") {
			t.Errorf("err = %q, want one line", err)
		}
	})
}

func TestResolveResearchWorkersParseErrorMasked(t *testing.T) {
	token := "ghp_" + strings.Repeat("A1b2C3d4", 4)

	t.Run("parse error with token", func(t *testing.T) {
		stubResearchLayers(t, nil, nil, errors.New("config: local.toml: bad value near token="+token+" here"))
		got, err := resolveResearchMaxParallelWorkers("/repo")
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("want InfraError, got %v", err)
		}
		if got != 0 {
			t.Errorf("got %d, want 0 (never the default)", got)
		}
		if strings.Contains(ie.Msg, token) || strings.Contains(ie.Msg, "A1b2C3d4") {
			t.Errorf("Msg leaks the token: %q", ie.Msg)
		}
		wantSug := "Fix " + config.LocalFilesLabel + ", then run the research skill again."
		if ie.Suggestion != wantSug {
			t.Errorf("Suggestion = %q", ie.Suggestion)
		}
	})

	t.Run("501-rune error is cut", func(t *testing.T) {
		stubResearchLayers(t, nil, nil, errors.New(strings.Repeat("x", 501)))
		_, err := resolveResearchMaxParallelWorkers("/repo")
		var ie *mcpserver.InfraError
		if !errors.As(err, &ie) {
			t.Fatalf("want InfraError, got %v", err)
		}
		cause := strings.TrimPrefix(ie.Msg, "Could not read the local config: ")
		if n := utf8.RuneCountInString(cause); n != 500 {
			t.Errorf("cause holds %d runes, want 500", n)
		}
		if !strings.HasSuffix(cause, "…") {
			t.Errorf("cause = %q, want a cut mark at the end", cause)
		}
	})
}

func TestResolveResearchWorkersPermissionError(t *testing.T) {
	stubResearchLayers(t, nil, nil, fs.ErrPermission)
	got, err := resolveResearchMaxParallelWorkers("/repo")
	var ie *mcpserver.InfraError
	if !errors.As(err, &ie) {
		t.Fatalf("want InfraError, got %v", err)
	}
	if got != 0 {
		t.Errorf("got %d, want 0 (never the default)", got)
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err does not wrap fs.ErrPermission")
	}
	if !strings.Contains(ie.Msg, "permission denied") {
		t.Errorf("Msg = %q, want the cause text", ie.Msg)
	}
}
