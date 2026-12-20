package tools

import (
	"fmt"
	"math"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

const (
	// defaultResearchMaxParallelWorkers is the worker limit when no local file
	// sets [research] maxParallelWorkers.
	defaultResearchMaxParallelWorkers = 4
	// maxResearchMaxParallelWorkers is the highest accepted worker limit.
	maxResearchMaxParallelWorkers = 8
	// researchConfigValueMaxRunes caps the refused value that an error shows.
	researchConfigValueMaxRunes = 40
)

// researchReadLocalLayers is a test seam: it reads both local layers (user,
// then project). The project layer wins over the user layer.
var researchReadLocalLayers = config.ReadLocalLayers

// resolveResearchMaxParallelWorkers returns the most research workers that
// run at the same time: [research] maxParallelWorkers from the project's
// local file, else from the user's local file, else the default of 4.
//
// A value that is not a whole number from 1 to 8 returns a
// *mcpserver.DomainError. A read or parse error of either file returns a
// *mcpserver.InfraError and never the default: a run must not start with a
// limit that the user did not set.
func resolveResearchMaxParallelWorkers(mainRoot string) (int, error) {
	user, project, err := researchReadLocalLayers(mainRoot)
	if err != nil {
		return 0, &mcpserver.InfraError{
			Msg:        "Could not read the local config: " + items.MaskLine(err.Error()),
			Suggestion: fmt.Sprintf("Fix %s, then run the research skill again.", config.LocalFilesLabel),
			Cause:      err,
		}
	}

	raw, present := researchWorkersValue(project)
	if !present {
		raw, present = researchWorkersValue(user)
	}
	if !present {
		return defaultResearchMaxParallelWorkers, nil
	}

	if v, ok := raw.(float64); ok &&
		!math.IsNaN(v) && !math.IsInf(v, 0) &&
		v == math.Trunc(v) && v >= 1 && v <= maxResearchMaxParallelWorkers {
		return int(v), nil
	}
	return 0, &mcpserver.DomainError{
		Msg: fmt.Sprintf("research.maxParallelWorkers must be 1 to %d (got %s)",
			maxResearchMaxParallelWorkers, researchMaskedValue(raw)),
		Suggestion: fmt.Sprintf("Set [research] maxParallelWorkers in %s to a whole number from 1 to %d.",
			config.LocalFilesLabel, maxResearchMaxParallelWorkers),
	}
}

// researchWorkersValue returns research.maxParallelWorkers from one local
// layer. A [research] value that is not a table counts as the bad value
// itself, so the resolver refuses it and shows it.
func researchWorkersValue(layer map[string]any) (any, bool) {
	section, ok := layer["research"]
	if !ok {
		return nil, false
	}
	table, isTable := section.(map[string]any)
	if !isTable {
		return section, true
	}
	v, ok := table["maxParallelWorkers"]
	return v, ok
}

// researchMaskedValue renders a refused value for an error text: it masks
// first, joins lines, then cuts to researchConfigValueMaxRunes runes. A "…"
// marks the cut.
func researchMaskedValue(v any) string {
	s := items.MaskText(fmt.Sprintf("%v", v))
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
	return telemetry.TruncateRunes(s, researchConfigValueMaxRunes)
}
