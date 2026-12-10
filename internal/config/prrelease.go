package config

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"

	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ConfigFileLabel is the project config path as messages show it, relative to
// the repo root, with forward slashes on every OS.
var ConfigFileLabel = path.Join(paths.DataDir, paths.ConfigFile)

// ReleaseIntentAsk is the default mode of [pr] releaseIntent: the pr step
// asks for a release level for each PR, or for an acknowledged skip, which
// leaves the PR with no release label.
const ReleaseIntentAsk = "ask"

// ReleaseIntentOff is the mode of [pr] releaseIntent for a repo with no
// release pipeline: no release question, no release checks, and no new
// release label.
const ReleaseIntentOff = "off"

// ReleaseIntentModes lists the accepted values, in schema enum order.
var ReleaseIntentModes = []string{ReleaseIntentAsk, ReleaseIntentOff}

// PRReleaseIntent returns the mode of [pr] releaseIntent from the [pr] table.
// A nil table or an absent key gives ReleaseIntentAsk. Any stored value other
// than "ask" or "off" returns a *ReleaseIntentValueError. Values are
// case-sensitive.
func PRReleaseIntent(pr map[string]any) (string, error) {
	raw, ok := pr["releaseIntent"]
	if !ok {
		return ReleaseIntentAsk, nil
	}
	if s, isString := raw.(string); isString && slices.Contains(ReleaseIntentModes, s) {
		return s, nil
	}
	return "", &ReleaseIntentValueError{Value: raw}
}

// ReleaseIntentValueError reports a stored value that is not "ask" or "off".
type ReleaseIntentValueError struct{ Value any }

// Error shows the stored value as JSON text. When the value cannot be
// marshaled (TOML nan or inf), it falls back to fmt.Sprint.
func (e *ReleaseIntentValueError) Error() string {
	var shown string
	if b, err := json.Marshal(e.Value); err == nil {
		shown = string(b)
	} else {
		shown = fmt.Sprint(e.Value)
	}
	return fmt.Sprintf("[pr] releaseIntent in %s is %s; allowed values are %q and %q",
		ConfigFileLabel, shown, ReleaseIntentAsk, ReleaseIntentOff)
}
