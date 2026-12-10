package config

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/rnagrodzki/sdlc-plugin/internal/setupmeta"
)

// TestPRReleaseFieldMatchesConfig pins the setup form field of the
// pr-release section to this package: setupmeta cannot import config, so it
// restates the accepted values and the default.
func TestPRReleaseFieldMatchesConfig(t *testing.T) {
	for _, sec := range setupmeta.Sections() {
		if sec.ID != "pr-release" {
			continue
		}
		if len(sec.Fields) != 1 || sec.Fields[0].Name != "releaseIntent" {
			t.Fatalf("pr-release fields = %+v, want one releaseIntent field", sec.Fields)
		}
		f := sec.Fields[0]
		if !reflect.DeepEqual(f.Options, ReleaseIntentModes) {
			t.Errorf("pr-release Options = %v, want ReleaseIntentModes %v", f.Options, ReleaseIntentModes)
		}
		if f.Default != ReleaseIntentAsk {
			t.Errorf("pr-release Default = %v, want ReleaseIntentAsk %q", f.Default, ReleaseIntentAsk)
		}
		return
	}
	t.Fatal(`setupmeta.Sections() has no "pr-release" section`)
}

// TestReadSection_LegacyLayoutIsErrLegacyLayout checks that both legacy
// refusals of a project read match ErrLegacyLayout and keep their /setup
// advice.
func TestReadSection_LegacyLayoutIsErrLegacyLayout(t *testing.T) {
	t.Run("schemaVersion field", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, ".sdlc-v2")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("schemaVersion = 4\n[pr]\nreleaseIntent = \"off\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := ReadSection(root, "pr")
		if !errors.Is(err, ErrLegacyLayout) {
			t.Fatalf("err = %v, want ErrLegacyLayout", err)
		}
		if !strings.Contains(err.Error(), "run /setup") {
			t.Errorf("err = %q, want the /setup advice", err)
		}
	})
	t.Run("legacy marker", func(t *testing.T) {
		root := t.TempDir()
		marker := filepath.Join(root, legacyMarkers[0])
		if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := ReadSection(root, "pr")
		if !errors.Is(err, ErrLegacyLayout) {
			t.Fatalf("err = %v, want ErrLegacyLayout", err)
		}
	})
}

func TestPRReleaseIntent(t *testing.T) {
	okCases := []struct {
		name string
		pr   map[string]any
		want string
	}{
		{"nil table", nil, ReleaseIntentAsk},
		{"table without key", map[string]any{"titlePattern": "x"}, ReleaseIntentAsk},
		{"ask", map[string]any{"releaseIntent": "ask"}, ReleaseIntentAsk},
		{"off", map[string]any{"releaseIntent": "off"}, ReleaseIntentOff},
	}
	for _, tc := range okCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PRReleaseIntent(tc.pr)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("mode = %q, want %q", got, tc.want)
			}
		})
	}

	errCases := []struct {
		name    string
		value   any
		wantMsg string
	}{
		{"upper case", "OFF", `[pr] releaseIntent in .sdlc-v2/config.toml is "OFF"; allowed values are "ask" and "off"`},
		{"empty string", "", `[pr] releaseIntent in .sdlc-v2/config.toml is ""; allowed values are "ask" and "off"`},
		{"unknown string", "maybe", `[pr] releaseIntent in .sdlc-v2/config.toml is "maybe"; allowed values are "ask" and "off"`},
		{"bool", true, `[pr] releaseIntent in .sdlc-v2/config.toml is true; allowed values are "ask" and "off"`},
		{"int", int64(1), `[pr] releaseIntent in .sdlc-v2/config.toml is 1; allowed values are "ask" and "off"`},
		{"array", []any{"off"}, `[pr] releaseIntent in .sdlc-v2/config.toml is ["off"]; allowed values are "ask" and "off"`},
		{"table", map[string]any{"mode": "off"}, `[pr] releaseIntent in .sdlc-v2/config.toml is {"mode":"off"}; allowed values are "ask" and "off"`},
		{"nan marshal fallback", math.NaN(), `[pr] releaseIntent in .sdlc-v2/config.toml is NaN; allowed values are "ask" and "off"`},
		{"inf marshal fallback", math.Inf(1), `[pr] releaseIntent in .sdlc-v2/config.toml is +Inf; allowed values are "ask" and "off"`},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PRReleaseIntent(map[string]any{"releaseIntent": tc.value})
			var verr *ReleaseIntentValueError
			if !errors.As(err, &verr) {
				t.Fatalf("error = %v (%T), want *ReleaseIntentValueError", err, err)
			}
			if got != "" {
				t.Errorf("mode = %q, want empty on error", got)
			}
			if err.Error() != tc.wantMsg {
				t.Errorf("error text = %q, want %q", err.Error(), tc.wantMsg)
			}
		})
	}

	t.Run("decoded TOML nan", func(t *testing.T) {
		var doc struct {
			PR map[string]any `toml:"pr"`
		}
		if err := toml.Unmarshal([]byte("[pr]\nreleaseIntent = nan\n"), &doc); err != nil {
			t.Fatalf("decode: %v", err)
		}
		_, err := PRReleaseIntent(doc.PR)
		var verr *ReleaseIntentValueError
		if !errors.As(err, &verr) {
			t.Fatalf("error = %v (%T), want *ReleaseIntentValueError", err, err)
		}
		want := `[pr] releaseIntent in .sdlc-v2/config.toml is NaN; allowed values are "ask" and "off"`
		if err.Error() != want {
			t.Errorf("error text = %q, want %q", err.Error(), want)
		}
	})
}

// TestPRReleaseIntent_ModesMatchSchema pins ReleaseIntentModes to the enum of
// $defs/prSection.properties.releaseIntent in the config schema.
func TestPRReleaseIntent_ModesMatchSchema(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json")
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs struct {
			PRSection struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"prSection"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	prop, ok := schema.Defs.PRSection.Properties["releaseIntent"]
	if !ok {
		t.Fatal("schema $defs/prSection has no releaseIntent property")
	}
	if !reflect.DeepEqual(prop.Enum, ReleaseIntentModes) {
		t.Errorf("schema enum = %v, ReleaseIntentModes = %v", prop.Enum, ReleaseIntentModes)
	}
}
