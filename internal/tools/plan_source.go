package tools

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/discovery"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// This file holds the one rule that tells whether a file is an implementation
// plan. Every place that takes a plan file uses classifyPlanSource, so they
// cannot give different answers for the same file.

// planSourceMaxPathBytes is the longest absolute path that plan_source accepts.
const planSourceMaxPathBytes = 4096

// errPlanNotRegular and errPlanTooLarge are the causes of an unreadable plan
// file that do not come from the operating system.
var (
	errPlanNotRegular = errors.New("not a regular file")
	errPlanTooLarge   = errors.New("over the " + maxPlanFileText + " limit")
)

// planSourceKind is the type that classifyPlanSource gives a file.
type planSourceKind int

const (
	planSourcePlan planSourceKind = iota
	planSourceTopicFile
	planSourceNotAPlan
	planSourceUnreadable
)

// planSource is the result of one classification. Content is empty for an
// unreadable file and for a file that test T1 matched. ReadErr is set only for
// planSourceUnreadable.
type planSource struct {
	Path    string // absolute
	Kind    planSourceKind
	Content string
	ReadErr error
}

// classifyPlanSource tells whether file is an implementation plan. A relative
// file resolves against activeRoot. The tests T1 to T5 run in order and the
// first match wins. It writes nothing and reads no config.
func classifyPlanSource(mainRoot, activeRoot, file string) planSource {
	path := resolvePath(activeRoot, file)
	if insidePreplanDir(mainRoot, path) { // T1
		return planSource{Path: path, Kind: planSourceTopicFile}
	}
	content, err := readPlanSource(path)
	if err != nil { // T2
		return planSource{Path: path, Kind: planSourceUnreadable, ReadErr: err}
	}
	if strings.HasPrefix(strings.TrimPrefix(content, "\ufeff"), preplanTopicMarker) { // T3
		return planSource{Path: path, Kind: planSourceTopicFile, Content: content}
	}
	if len(extractTasks(content)) > 0 { // T4
		return planSource{Path: path, Kind: planSourcePlan, Content: content}
	}
	return planSource{Path: path, Kind: planSourceNotAPlan, Content: content} // T5
}

// insidePreplanDir reports whether path is inside the preplan folder of
// mainRoot, at any depth. It resolves the links of both paths, then compares
// whole path parts. The folder itself is not inside.
func insidePreplanDir(mainRoot, path string) bool {
	dir := filepath.Join(mainRoot, paths.DataDir, paths.PreplanSubdir)
	rel, err := filepath.Rel(resolveBestEffort(dir), resolveBestEffort(path))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readPlanSource reads a regular file of at most maxPlanFileBytes. The type and
// size checks run before the open, because an open of a pipe can block forever.
// The read has its own bound: the file can grow after the size check.
func readPlanSource(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", errPlanNotRegular
	}
	if fi.Size() > maxPlanFileBytes {
		return "", planTooLarge(fi.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readPlanBounded(f)
}

// readPlanBounded reads r to its end, and at most one byte over
// maxPlanFileBytes.
func readPlanBounded(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPlanFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPlanFileBytes {
		return "", planTooLarge(int64(len(data)))
	}
	return string(data), nil
}

func planTooLarge(size int64) error {
	return fmt.Errorf("file is %d bytes, %w (%d bytes)", size, errPlanTooLarge, maxPlanFileBytes)
}

// unreadableText returns the path, the cause and the next step for the warning
// of a caller that continues without the plan text. The path and the cause are
// masked and cut.
func (s planSource) unreadableText() string {
	return fmt.Sprintf("cannot read %s: %s. Check the path, or give a readable regular file of at most %s.",
		maskedText(s.Path), maskedText(verifyCause(s.ReadErr)), maxPlanFileText)
}

// finding returns the PS1, PS2 or PS3 finding, and nil for a plan. Message
// holds a masked and cut path. Path and Fix keep the full path, because a
// changed path makes the printed command fail. The command quotes the path with
// %q, so a quote or a newline in the path stays inside the quotes.
func (s planSource) finding() *discovery.Finding {
	shown := maskedText(s.Path)
	runPlan := fmt.Sprintf(`Run /sdlc:plan %q first. Then give the plan file that plan writes to /sdlc:ship --plan or /sdlc:execute.`, s.Path)
	switch s.Kind {
	case planSourceTopicFile:
		return &discovery.Finding{
			ID:       "PS1",
			Severity: "error",
			Message:  shown + " is a preplan topic file, not a plan. It does not lock all technical decisions.",
			Path:     s.Path,
			Fix:      runPlan,
		}
	case planSourceUnreadable:
		return &discovery.Finding{
			ID:       "PS2",
			Severity: "warning",
			Message:  fmt.Sprintf("Cannot read %s: %s. The plan check did not run on its content.", shown, maskedText(verifyCause(s.ReadErr))),
			Path:     s.Path,
			Fix:      "Check the path of the plan file.",
		}
	case planSourceNotAPlan:
		return &discovery.Finding{
			ID:       "PS3",
			Severity: "error",
			Message:  shown + ` is not an implementation plan: it has no "### Task N: <title>" heading outside a code fence.`,
			Path:     s.Path,
			Fix:      runPlan + " Do not add task headings by hand.",
		}
	}
	return nil
}

// refusal returns the PS1 or PS3 finding as a DomainError, and nil for a plan
// and for an unreadable file.
func (s planSource) refusal() error {
	if s.Kind != planSourceTopicFile && s.Kind != planSourceNotAPlan {
		return nil
	}
	f := s.finding()
	return &mcpserver.DomainError{Msg: f.Message, Suggestion: f.Fix}
}

// anchorPlanSourceFile makes a relative plan_source file absolute from the
// active worktree. Every other action, an empty file and an absolute file pass
// unchanged. An active worktree that cannot be resolved is an InfraError.
func anchorPlanSourceFile(in ValidateIn, activeRoot func() (string, error)) (ValidateIn, error) {
	if in.Action != "plan_source" || in.File == "" || filepath.IsAbs(in.File) {
		return in, nil
	}
	root, err := activeRootOrInfraErr(activeRoot, "plan_source",
		"Run validate from inside the active git working tree (not its .git directory), or pass an absolute file path, then retry plan_source.")
	if err != nil {
		return in, err
	}
	in.File = resolvePath(root, in.File)
	return in, nil
}

// validatePlanSource checks file, then returns the finding of classifyPlanSource.
// Precondition: file is empty or absolute. The registered handler calls
// anchorPlanSourceFile first, so mainRoot goes to classifyPlanSource as both
// roots. A relative file would resolve against the main worktree.
func validatePlanSource(mainRoot, file string) ([]discovery.Finding, error) {
	if file == "" {
		return nil, &mcpserver.DomainError{
			Msg:        "plan_source: file is required",
			Suggestion: "Pass file: the path of the plan file, absolute or relative to the active worktree.",
		}
	}
	if n := len(resolvePath(mainRoot, file)); n > planSourceMaxPathBytes {
		return nil, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("plan_source: the absolute path of file is %d bytes, over the %d byte limit", n, planSourceMaxPathBytes),
			Suggestion: "Pass the path of one plan file.",
		}
	}
	if f := classifyPlanSource(mainRoot, mainRoot, file).finding(); f != nil {
		return []discovery.Finding{*f}, nil
	}
	return nil, nil
}
