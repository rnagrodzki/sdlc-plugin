package setupmeta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/commstyle"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
)

// TestVersionFields_PreReleasePolicyMatchesSchema keeps the setup wizard's
// preReleasePolicy field in step with the enum in sdlc-config.schema.json:
// same options in the same order, a default that is one of them, and a
// description that names every option.
func TestVersionFields_PreReleasePolicyMatchesSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-config.schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs struct {
			VersionSection struct {
				Properties struct {
					PreReleasePolicy struct {
						Enum []string `json:"enum"`
					} `json:"preReleasePolicy"`
				} `json:"properties"`
			} `json:"versionSection"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	wantOptions := schema.Defs.VersionSection.Properties.PreReleasePolicy.Enum
	if len(wantOptions) == 0 {
		t.Fatal("schema has no $defs.versionSection.properties.preReleasePolicy.enum")
	}

	var field *Field
	for i := range versionFields {
		if versionFields[i].Name == "preReleasePolicy" {
			field = &versionFields[i]
			break
		}
	}
	if field == nil {
		t.Fatal(`versionFields has no "preReleasePolicy" field`)
	}

	if !reflect.DeepEqual(field.Options, wantOptions) {
		t.Errorf("preReleasePolicy Options:\n  got:  %v\n  want: %v (schema enum)", field.Options, wantOptions)
	}
	def, _ := field.Default.(string)
	if !slices.Contains(field.Options, def) {
		t.Errorf("preReleasePolicy Default %v is not one of Options %v", field.Default, field.Options)
	}
	for _, opt := range field.Options {
		if !strings.Contains(field.Description, "`"+opt+"`") {
			t.Errorf("preReleasePolicy Description does not name option %q", opt)
		}
	}
}

// TestVersionFields_ReleaseCommit pins the releaseCommit field: a boolean
// with default false, placed right after versionFile.fileType, with a yes and
// a no effect text.
func TestVersionFields_ReleaseCommit(t *testing.T) {
	field := findField(t, "version", "versionFile.releaseCommit")
	if field.Type != "boolean" {
		t.Errorf("Type = %q, want boolean", field.Type)
	}
	if field.Default != false {
		t.Errorf("Default = %v, want false", field.Default)
	}
	if !slices.Equal(field.Options, []string{"yes", "no"}) {
		t.Errorf("Options = %v, want [yes no]", field.Options)
	}
	wantContains(t, "Description", field.Description, "tag.enabled")
	wantContains(t, "Description", field.Description, "versionFile.enabled")

	var names []string
	for _, s := range Sections() {
		if s.ID != "version" {
			continue
		}
		for _, f := range s.Fields {
			names = append(names, f.Name)
		}
	}
	fileType := slices.Index(names, "versionFile.fileType")
	if fileType < 0 || fileType+1 >= len(names) || names[fileType+1] != "versionFile.releaseCommit" {
		t.Errorf("versionFile.releaseCommit must follow versionFile.fileType, got order %v", names)
	}

	for _, opt := range []string{"yes", "no"} {
		if strings.TrimSpace(effectText(t, "version", "versionFile.releaseCommit", opt)) == "" {
			t.Errorf("effect text for %q is empty", opt)
		}
	}
}

// TestCanonicalSteps_Contents pins CanonicalSteps' exact contents and order
// (the fixed pipeline order: harden runs after archive-openspec). This slice is the ship
// package's step list. It seeds the ship.steps setup-wizard field's Options
// and Default (ShipFields, below), so a regression here silently changes what
// step values new projects are offered/defaulted to during /setup. In
// particular, "version" must stay absent — it was deliberately removed
// (folded into other steps) and must not resurface as a selectable step.
func TestCanonicalSteps_Contents(t *testing.T) {
	if !reflect.DeepEqual(CanonicalSteps, shipmeta.CanonicalSteps) {
		t.Errorf("CanonicalSteps differs from shipmeta.CanonicalSteps:\n  got:  %v\n  want: %v", CanonicalSteps, shipmeta.CanonicalSteps)
	}
}

// TestCanonicalSteps_VersionAbsent is a focused regression guard: "version"
// must never appear in CanonicalSteps.
func TestCanonicalSteps_VersionAbsent(t *testing.T) {
	for _, step := range CanonicalSteps {
		if step == "version" {
			t.Fatalf(`CanonicalSteps must not contain "version", got %v`, CanonicalSteps)
		}
	}
}

// TestShipFields_StepsOptionsMatchCanonicalSteps confirms the "steps" and
// "quick" fields in ShipFields are flag-set fields whose Options are
// CanonicalSteps (the fixed pipeline order), that "steps" also defaults to
// CanonicalSteps, and that their descriptions spell out that order and do not
// say "right after review".
func TestShipFields_StepsOptionsMatchCanonicalSteps(t *testing.T) {
	byName := map[string]*Field{}
	for i := range ShipFields {
		byName[ShipFields[i].Name] = &ShipFields[i]
	}
	wantOrder := shipmeta.CanonicalSteps
	for _, name := range []string{"steps", "quick"} {
		f := byName[name]
		if f == nil {
			t.Fatalf("ShipFields has no %q field", name)
		}
		if f.Type != "flag-set" {
			t.Errorf("ShipFields[%s].Type = %q, want %q", name, f.Type, "flag-set")
		}
		if !reflect.DeepEqual(f.Options, wantOrder) {
			t.Errorf("ShipFields[%s].Options:\n  got:  %v\n  want: %v", name, f.Options, wantOrder)
		}
		if strings.Contains(f.Description, "right after review") {
			t.Errorf("ShipFields[%s].Description still says %q: %s", name, "right after review", f.Description)
		}
	}
	steps := byName["steps"]
	if !reflect.DeepEqual(steps.Default, CanonicalSteps) {
		t.Errorf("ShipFields[steps].Default:\n  got:  %v\n  want: %v", steps.Default, CanonicalSteps)
	}
	if want := strings.Join(wantOrder, ", "); !strings.Contains(steps.Description, want) {
		t.Errorf("ShipFields[steps].Description does not spell out the step order %q: %s", want, steps.Description)
	}
}

// TestSections_Count pins the total number of setup sections (20, after the
// "pr-release" section was added).
func TestSections_Count(t *testing.T) {
	if got := len(Sections()); got != 20 {
		t.Errorf("Sections() returned %d sections, want 20", got)
	}
}

// TestSections_CanonicalOrder pins the exact section order the
// tool-setup-prepare spec's "Section manifest" requirement documents, so a
// reordering or an added/removed section is caught here instead of only by
// a stale spec count.
func TestSections_CanonicalOrder(t *testing.T) {
	want := []string{
		"version", "ship", "jira", "review", "received-review", "commit",
		"pr", "pr-release", "github", "pr-labels", "review-dimensions", "pr-template",
		"plan-template", "communication-style", "plan-style", "plan-tasks",
		"plan-guardrails", "execution-guardrails", "openspec-block", "automation",
	}
	var got []string
	for _, s := range Sections() {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("Sections() order = %v, want %v", got, want)
	}
}

// TestPRReleaseSection verifies the "pr-release" section: it sits right after
// "pr", shares the [pr] table, and holds one ask/off enum field with effects.
func TestPRReleaseSection(t *testing.T) {
	sections := Sections()
	idx := -1
	for i := range sections {
		if sections[i].ID == "pr-release" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal(`Sections() has no "pr-release" section`)
	}
	if idx == 0 || sections[idx-1].ID != "pr" {
		t.Errorf("pr-release is not right after pr (index %d)", idx)
	}
	s := sections[idx]
	if s.ConfigFile != ".sdlc-v2/config.toml" {
		t.Errorf("ConfigFile = %q, want .sdlc-v2/config.toml", s.ConfigFile)
	}
	if s.ConfigPath != "pr" {
		t.Errorf("ConfigPath = %q, want pr", s.ConfigPath)
	}
	if s.DelegatedTo != "" {
		t.Errorf("DelegatedTo = %q, want empty", s.DelegatedTo)
	}
	if want := []string{"pr", "ship"}; !reflect.DeepEqual(s.ConsumedBy, want) {
		t.Errorf("ConsumedBy = %v, want %v", s.ConsumedBy, want)
	}
	if !s.Optional {
		t.Error("Optional = false, want true")
	}
	if len(s.Fields) != 1 {
		t.Fatalf("Fields has %d entries, want 1", len(s.Fields))
	}
	f := s.Fields[0]
	if f.Name != "releaseIntent" || f.Type != "enum" || f.Default != "ask" {
		t.Errorf("field = %+v, want releaseIntent enum default ask", f)
	}
	if want := []string{"ask", "off"}; !slices.Equal(f.Options, want) {
		t.Errorf("Options = %v, want %v", f.Options, want)
	}
	for _, opt := range f.Options {
		if fieldEffects["pr-release/releaseIntent"][opt] == "" {
			t.Errorf("no effect text for option %q", opt)
		}
	}
}

// TestStepEffectsCoverCanonicalSteps checks that each canonical step has an
// effect text.
func TestStepEffectsCoverCanonicalSteps(t *testing.T) {
	for _, step := range CanonicalSteps {
		if stepEffects[step] == "" {
			t.Errorf("no effect text for canonical step %q", step)
		}
	}
}

// TestLogStepEffectDoesNotDenyCommit pins the effect text of the log step.
// The step commits the item files, so no text may say that it makes no commit.
func TestLogStepEffectDoesNotDenyCommit(t *testing.T) {
	text := stepEffects["learnings-commit"]
	if text == "" {
		t.Fatal("no effect text for step learnings-commit")
	}
	lower := strings.ToLower(text)
	for _, denial := range []string{"no git commit", "no commit", "not commit", "does not commit", "without a commit"} {
		if strings.Contains(lower, denial) {
			t.Errorf("effect text %q denies a git commit (matches %q)", text, denial)
		}
	}
	if !strings.Contains(lower, "commit") {
		t.Errorf("effect text %q does not say that the step commits", text)
	}
}

// TestAutomationSection verifies the "automation" section descriptor: its
// storage location, consuming skills, and the presence/shape of all 7
// automationFields entries (mode, report.enabled, report.format,
// drift.maxErrorRate, drift.maxWarningRate, drift.minErrorFloor,
// push.featureBranchAutoApprove).
func TestAutomationSection(t *testing.T) {
	var automation *Section
	sections := Sections()
	for i := range sections {
		if sections[i].ID == "automation" {
			automation = &sections[i]
			break
		}
	}
	if automation == nil {
		t.Fatal(`Sections() has no "automation" section`)
	}

	if automation.ConfigFile != ".sdlc-v2/local.toml" {
		t.Errorf("automation.ConfigFile = %q, want %q", automation.ConfigFile, ".sdlc-v2/local.toml")
	}
	if automation.ConfigPath != "automation" {
		t.Errorf("automation.ConfigPath = %q, want %q", automation.ConfigPath, "automation")
	}
	wantConsumedBy := []string{"execute", "ship"}
	if !reflect.DeepEqual(automation.ConsumedBy, wantConsumedBy) {
		t.Errorf("automation.ConsumedBy = %v, want %v", automation.ConsumedBy, wantConsumedBy)
	}
	if !automation.Optional {
		t.Error("automation.Optional = false, want true")
	}

	wantFieldNames := []string{
		"mode",
		"report.enabled",
		"report.format",
		"drift.maxErrorRate",
		"drift.maxWarningRate",
		"drift.minErrorFloor",
		"push.featureBranchAutoApprove",
	}
	if len(automation.Fields) != len(wantFieldNames) {
		t.Fatalf("automation.Fields has %d entries, want %d", len(automation.Fields), len(wantFieldNames))
	}
	for i, name := range wantFieldNames {
		if automation.Fields[i].Name != name {
			t.Errorf("automation.Fields[%d].Name = %q, want %q", i, automation.Fields[i].Name, name)
		}
	}

	var mode *Field
	for i := range automation.Fields {
		if automation.Fields[i].Name == "mode" {
			mode = &automation.Fields[i]
		}
	}
	if mode == nil {
		t.Fatal(`automation.Fields has no "mode" entry`)
	}
	wantModeOptions := []string{"supervised", "unattended"}
	if !reflect.DeepEqual(mode.Options, wantModeOptions) {
		t.Errorf("automation mode.Options = %v, want %v", mode.Options, wantModeOptions)
	}
	if mode.Default != "supervised" {
		t.Errorf("automation mode.Default = %v, want %q", mode.Default, "supervised")
	}
}

// TestPlanStyleFields_InstructionsMatchesSchema keeps the setup wizard's
// planStyleFields "instructions" entry in step with the "instructions"
// property on $defs.planStyleSection in sdlc-local.schema.json: the schema
// property must exist and be a JSON array, and the wizard field must be a
// "list" field with no default.
func TestPlanStyleFields_InstructionsMatchesSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-local.schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs struct {
			PlanStyleSection struct {
				Properties struct {
					Instructions struct {
						Type string `json:"type"`
					} `json:"instructions"`
				} `json:"properties"`
			} `json:"planStyleSection"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	wantType := schema.Defs.PlanStyleSection.Properties.Instructions.Type
	if wantType != "array" {
		t.Fatalf("schema $defs.planStyleSection.properties.instructions.type = %q, want %q", wantType, "array")
	}

	var field *Field
	for i := range planStyleFields {
		if planStyleFields[i].Name == "instructions" {
			field = &planStyleFields[i]
			break
		}
	}
	if field == nil {
		t.Fatal(`planStyleFields has no "instructions" field`)
	}
	if field.Type != "list" {
		t.Errorf("instructions Type = %q, want %q", field.Type, "list")
	}
	if field.Default != nil {
		t.Errorf("instructions Default = %v, want nil", field.Default)
	}
}

// TestFields_HaveDetailsAndExamples proves every field exposed by Sections()
// carries runtime help text for setup_prepare's "explain" input: a non-empty
// Details sentence and 1 to 3 Examples, each shaped "<TOML value> — <meaning>".
// For enum and multi-enum fields, every quoted value named in an example must
// be one of the field's Options, so the help text never recommends a value
// the field itself would reject.
func TestFields_HaveDetailsAndExamples(t *testing.T) {
	quoted := regexp.MustCompile(`"([^"]*)"`)

	for _, section := range Sections() {
		for _, f := range section.Fields {
			label := section.ID + "." + f.Name

			if strings.TrimSpace(f.Details) == "" {
				t.Errorf("%s: Details is empty", label)
			}

			if len(f.Examples) < 1 || len(f.Examples) > 3 {
				t.Errorf("%s: Examples has %d entries, want 1-3", label, len(f.Examples))
			}

			for _, ex := range f.Examples {
				parts := strings.SplitN(ex, " — ", 2)
				if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
					t.Errorf(`%s: example %q is not "<TOML value> — <meaning>"`, label, ex)
					continue
				}

				if f.Type != "enum" && f.Type != "multi-enum" {
					continue
				}
				for _, m := range quoted.FindAllStringSubmatch(parts[0], -1) {
					if !slices.Contains(f.Options, m[1]) {
						t.Errorf("%s: example %q names %q, not one of Options %v", label, ex, m[1], f.Options)
					}
				}
			}
		}
	}
}

// enumProp holds a JSON schema property's "enum" array, for decoding one
// property at a time out of sdlc-local.schema.json.
type enumProp struct {
	Enum []string `json:"enum"`
}

// TestPlanStyleEnums_MatchSchema proves the enum lists declared in
// $defs.styleSection and $defs.planStyleSection of sdlc-local.schema.json
// hold exactly the commstyle package's allowed values. A schema enum that
// drifts from commstyle would silently let an editor accept a value the
// runtime rejects, or reject a value the runtime accepts.
func TestPlanStyleEnums_MatchSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "sdlc", "schemas", "sdlc-local.schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs struct {
			StyleSection struct {
				Properties struct {
					Audience        enumProp `json:"audience"`
					WritingStandard enumProp `json:"writingStandard"`
					Tone            enumProp `json:"tone"`
				} `json:"properties"`
			} `json:"styleSection"`
			PlanStyleSection struct {
				Properties struct {
					Audience        enumProp `json:"audience"`
					WritingStandard enumProp `json:"writingStandard"`
					Tone            enumProp `json:"tone"`
					VisualDensity   enumProp `json:"visualDensity"`
				} `json:"properties"`
			} `json:"planStyleSection"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	cases := []struct {
		label string
		got   []string
		want  []string
	}{
		{"styleSection.audience", schema.Defs.StyleSection.Properties.Audience.Enum, commstyle.Audiences},
		{"styleSection.writingStandard", schema.Defs.StyleSection.Properties.WritingStandard.Enum, commstyle.WritingStandards},
		{"styleSection.tone", schema.Defs.StyleSection.Properties.Tone.Enum, commstyle.Tones},
		{"planStyleSection.audience (deprecated alias)", schema.Defs.PlanStyleSection.Properties.Audience.Enum, commstyle.Audiences},
		{"planStyleSection.writingStandard (deprecated alias)", schema.Defs.PlanStyleSection.Properties.WritingStandard.Enum, commstyle.WritingStandards},
		{"planStyleSection.tone (deprecated alias)", schema.Defs.PlanStyleSection.Properties.Tone.Enum, commstyle.Tones},
		{"planStyleSection.visualDensity", schema.Defs.PlanStyleSection.Properties.VisualDensity.Enum, commstyle.VisualDensities},
	}
	for _, c := range cases {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s enum:\n  got:  %v\n  want: %v (commstyle)", c.label, c.got, c.want)
		}
	}
}

// TestLocalTemplate_StyleValuesMatchEnums parses the commented [style] and
// [planStyle] example lines in plugins/sdlc/templates/local.toml and fails
// when an example value is not one of the commstyle package's allowed
// values for that key — catching drift between the template's example
// comments and the real enum lists (e.g. a leftover "mixed" or "detailed").
func TestLocalTemplate_StyleValuesMatchEnums(t *testing.T) {
	path := filepath.Join("..", "..", "plugins", "sdlc", "templates", "local.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	enumsByKey := map[string][]string{
		"audience":        commstyle.Audiences,
		"writingStandard": commstyle.WritingStandards,
		"tone":            commstyle.Tones,
		"visualDensity":   commstyle.VisualDensities,
	}

	lineRe := regexp.MustCompile(`^#?\s*(\w+)\s*=\s*"([^"]*)"`)
	found := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		m := lineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		key, value := m[1], m[2]
		allowed, ok := enumsByKey[key]
		if !ok {
			continue
		}
		found[key] = true
		if !slices.Contains(allowed, value) {
			t.Errorf("%s: example %s = %q is not in commstyle's allowed values %v", path, key, value, allowed)
		}
	}
	for key := range enumsByKey {
		if !found[key] {
			t.Errorf("%s: no commented example line found for %q", path, key)
		}
	}
}

// TestCommunicationStyleSection verifies the "communication-style" section
// descriptor: storage location, consuming skills, and that its Fields slice
// is exactly styleFields (the 5 keys shared by every sdlc skill).
func TestCommunicationStyleSection(t *testing.T) {
	var commStyle *Section
	sections := Sections()
	for i := range sections {
		if sections[i].ID == "communication-style" {
			commStyle = &sections[i]
			break
		}
	}
	if commStyle == nil {
		t.Fatal(`Sections() has no "communication-style" section`)
	}

	if commStyle.ConfigFile != ".sdlc-v2/local.toml" {
		t.Errorf("communication-style.ConfigFile = %q, want %q", commStyle.ConfigFile, ".sdlc-v2/local.toml")
	}
	if commStyle.ConfigPath != "style" {
		t.Errorf("communication-style.ConfigPath = %q, want %q", commStyle.ConfigPath, "style")
	}
	if !commStyle.Optional {
		t.Error("communication-style.Optional = false, want true")
	}
	if len(commStyle.Fields) != len(styleFields) {
		t.Fatalf("communication-style.Fields has %d entries, want %d (styleFields)", len(commStyle.Fields), len(styleFields))
	}
	for i := range styleFields {
		if commStyle.Fields[i].Name != styleFields[i].Name {
			t.Errorf("communication-style.Fields[%d].Name = %q, want %q", i, commStyle.Fields[i].Name, styleFields[i].Name)
		}
	}
}

// TestSections_PreplanConsumesPlanGuardrailsAndStyle verifies that the
// preplan skill is listed in ConsumedBy of the "plan-guardrails" and
// "communication-style" sections, so the setup wizard names preplan as a
// consumer of both.
func TestSections_PreplanConsumesPlanGuardrailsAndStyle(t *testing.T) {
	sections := Sections()
	for _, id := range []string{"plan-guardrails", "communication-style"} {
		var found *Section
		for i := range sections {
			if sections[i].ID == id {
				found = &sections[i]
				break
			}
		}
		if found == nil {
			t.Errorf("Sections() has no %q section", id)
			continue
		}
		if !slices.Contains(found.ConsumedBy, "preplan") {
			t.Errorf("%s.ConsumedBy = %v, want it to contain %q", id, found.ConsumedBy, "preplan")
		}
	}
}

// TestStyleFields_NamesAndOptions pins the DRY split of plan Task 4: the 5
// keys shared by every sdlc skill live in styleFields (backing [style]),
// and the 3 plan-only keys live in planStyleFields (backing [planStyle]).
// It also proves each enum field's Options/Default is the matching
// commstyle value, not a hand-typed copy that can drift from it.
func TestStyleFields_NamesAndOptions(t *testing.T) {
	wantStyleNames := []string{"audience", "writingStandard", "tone", "language", "technicalTerms"}
	gotStyleNames := make([]string, len(styleFields))
	for i, f := range styleFields {
		gotStyleNames[i] = f.Name
	}
	if !reflect.DeepEqual(gotStyleNames, wantStyleNames) {
		t.Errorf("styleFields names:\n  got:  %v\n  want: %v", gotStyleNames, wantStyleNames)
	}

	wantPlanStyleNames := []string{"visualDensity", "narrativeRules", "instructions"}
	gotPlanStyleNames := make([]string, len(planStyleFields))
	for i, f := range planStyleFields {
		gotPlanStyleNames[i] = f.Name
	}
	if !reflect.DeepEqual(gotPlanStyleNames, wantPlanStyleNames) {
		t.Errorf("planStyleFields names:\n  got:  %v\n  want: %v", gotPlanStyleNames, wantPlanStyleNames)
	}
	if len(styleFields) < 4 || len(planStyleFields) < 1 {
		t.Fatal("styleFields or planStyleFields has fewer entries than expected; index-based checks below would be invalid")
	}

	optionChecks := []struct {
		label string
		got   []string
		want  []string
	}{
		{"styleFields[audience].Options", styleFields[0].Options, commstyle.Audiences},
		{"styleFields[writingStandard].Options", styleFields[1].Options, commstyle.WritingStandards},
		{"styleFields[tone].Options", styleFields[2].Options, commstyle.Tones},
		{"planStyleFields[visualDensity].Options", planStyleFields[0].Options, commstyle.VisualDensities},
	}
	for _, c := range optionChecks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s:\n  got:  %v\n  want: %v (commstyle)", c.label, c.got, c.want)
		}
	}

	defaultChecks := []struct {
		label string
		got   any
		want  any
	}{
		{"styleFields[audience].Default", styleFields[0].Default, commstyle.DefaultAudience},
		{"styleFields[writingStandard].Default", styleFields[1].Default, commstyle.DefaultWritingStandard},
		{"styleFields[tone].Default", styleFields[2].Default, commstyle.DefaultTone},
		{"styleFields[language].Default", styleFields[3].Default, commstyle.DefaultLanguage},
		{"planStyleFields[visualDensity].Default", planStyleFields[0].Default, commstyle.DefaultVisualDensity},
	}
	for _, c := range defaultChecks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v (commstyle)", c.label, c.got, c.want)
		}
	}
}

// TestReceivedReviewFieldOptions pins the alwaysFixSeverities options to the
// one severity list in dimensions.ValidSeverities. The field uses that slice
// itself, so a change to the list reaches the setup wizard with no second edit.
func TestReceivedReviewFieldOptions(t *testing.T) {
	var field *Field
	for i := range receivedReviewFields {
		if receivedReviewFields[i].Name == "alwaysFixSeverities" {
			field = &receivedReviewFields[i]
			break
		}
	}
	if field == nil {
		t.Fatal(`receivedReviewFields has no "alwaysFixSeverities" field`)
	}
	if !slices.Equal(field.Options, dimensions.ValidSeverities) {
		t.Errorf("alwaysFixSeverities.Options = %v, want dimensions.ValidSeverities %v", field.Options, dimensions.ValidSeverities)
	}
	if len(field.Options) == 0 || &field.Options[0] != &dimensions.ValidSeverities[0] {
		t.Error("alwaysFixSeverities.Options is a copy, want dimensions.ValidSeverities itself")
	}
}

// TestKeysOwnedElsewhere checks the [pr] keys that the delegated pr section
// does not own: releaseIntent (pr-release, same config path) and labels
// (pr-labels, nested path). The dashboard pr card leaves these out of its count.
func TestKeysOwnedElsewhere(t *testing.T) {
	if got, want := KeysOwnedElsewhere("pr", "pr"), []string{"releaseIntent", "labels"}; !slices.Equal(got, want) {
		t.Errorf(`KeysOwnedElsewhere("pr", "pr") = %v, want %v`, got, want)
	}
	if got := KeysOwnedElsewhere("pr-release", "pr"); len(got) != 1 || got[0] != "labels" {
		t.Errorf(`KeysOwnedElsewhere("pr-release", "pr") = %v, want [labels]`, got)
	}
}
