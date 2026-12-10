package config

import (
	"encoding/json"
	"fmt"
)

const (
	ReleaseIntentAsk = "ask" // default: the pr step decides a release level for each PR
	ReleaseIntentOff = "off" // no release pipeline: no release question, no release label
)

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
	if s, isString := raw.(string); isString {
		for _, mode := range ReleaseIntentModes {
			if s == mode {
				return s, nil
			}
		}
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
	return fmt.Sprintf("[pr] releaseIntent in .sdlc-v2/config.toml is %s; allowed values are %q and %q",
		shown, ReleaseIntentAsk, ReleaseIntentOff)
}
