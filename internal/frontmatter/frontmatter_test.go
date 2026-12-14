package frontmatter

import (
	"errors"
	"reflect"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		wantHeader string
		wantBody   string
		wantErr    error
	}{
		{"header and body", "---\na: 1\n---\nbody\n", "a: 1", "body\n", nil},
		{"body keeps blank lines", "---\na: 1\n---\n\n\nbody\n\n", "a: 1", "\n\nbody\n\n", nil},
		{"body starts with ---", "---\na: 1\n---\n---\nx\n", "a: 1", "---\nx\n", nil},
		{"body with code fence", "---\na: 1\n---\n```\ncode\n```\n", "a: 1", "```\ncode\n```\n", nil},
		{"no line end after closing line", "---\na: 1\n---", "a: 1", "", nil},
		{"empty header", "---\n\n---\nx", "", "x", nil},
		{"no opening line", "a: 1\n---\nx", "", "", ErrNoFrontmatter},
		{"leading blank line", "\n---\na: 1\n---\nx", "", "", ErrNoFrontmatter},
		{"no closing line", "---\na: 1\nx\n", "", "", ErrNoFrontmatter},
		{"empty", "", "", "", ErrNoFrontmatter},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, b, err := Split([]byte(tc.src))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				return
			}
			if string(h) != tc.wantHeader {
				t.Errorf("header = %q, want %q", h, tc.wantHeader)
			}
			if string(b) != tc.wantBody {
				t.Errorf("body = %q, want %q", b, tc.wantBody)
			}
		})
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantMeta map[string]any
		wantBody string
		wantErr  bool
	}{
		{"header and body", "---\na: 1\nb: x\n---\n\n  body text  \n\n", map[string]any{"a": 1, "b": "x"}, "body text", false},
		{"empty header", "---\n\n---\nx\n", map[string]any{}, "x", false},
		{"header of comments only", "---\n# c\n---\nx\n", map[string]any{}, "x", false},
		{"nested mapping", "---\na:\n  b: 2\n---\n", map[string]any{"a": map[string]any{"b": 2}}, "", false},
		{"no frontmatter", "text\n", nil, "", true},
		{"bad yaml", "---\na: [1\n---\nx\n", nil, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			meta, body, err := Parse([]byte(tc.src))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if !reflect.DeepEqual(meta, tc.wantMeta) {
				t.Errorf("meta = %#v, want %#v", meta, tc.wantMeta)
			}
			if string(body) != tc.wantBody {
				t.Errorf("body = %q, want %q", body, tc.wantBody)
			}
		})
	}
}

func TestParse_NoFrontmatterSentinel(t *testing.T) {
	_, _, err := Parse([]byte("no header"))
	if !errors.Is(err, ErrNoFrontmatter) {
		t.Errorf("err = %v, want ErrNoFrontmatter", err)
	}
}
