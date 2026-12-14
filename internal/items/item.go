// This file holds the file format: the Item type, its writer (Render) and its
// reader (ParseItem). Item.Body is the text after the header. A file that
// exists is an open item, so the header has no status field.

package items

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/rnagrodzki/sdlc-plugin/internal/frontmatter"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

// Accepted values for Item.Kind.
const (
	// KindDeferred — a deferred item or a pending harden proposal.
	KindDeferred = "deferred"
	// KindLearning — an entry of the failure log.
	KindLearning = "learning"
)

// Item is the content of one item file. ID is the file name without ".md";
// it is not part of the header. Body is the text after the header, with no
// line end added by the file format.
type Item struct {
	ID       string `yaml:"-"`
	Kind     string `yaml:"kind"`
	Key      string `yaml:"key"`
	Parent   string `yaml:"parent,omitempty"`
	Run      string `yaml:"run,omitempty"`
	Branch   string `yaml:"branch,omitempty"`
	Created  string `yaml:"created"`
	Source   string `yaml:"source,omitempty"`
	Priority string `yaml:"priority,omitempty"`
	Severity string `yaml:"severity,omitempty"`
	File     string `yaml:"file,omitempty"`
	Line     int    `yaml:"line,omitempty"`
	Reason   string `yaml:"reason,omitempty"`
	Body     string `yaml:"-"`
}

var idRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)

// fileExt ends the name of each item file. The text before it is the item id.
const fileExt = ".md"

// FileName returns the name of the item file of id.
func FileName(id string) string {
	return id + fileExt
}

// IDFromName returns the item id in the file name name. ok is false when name is
// not the name of an item file.
func IDFromName(name string) (id string, ok bool) {
	id, ok = strings.CutSuffix(name, fileExt)
	if !ok || !ValidID(id) {
		return "", false
	}
	return id, true
}

// Priorities returns the accepted values of Item.Priority, highest first. An
// item can also have no priority.
func Priorities() []string {
	return []string{history.PriorityHigh, history.PriorityMedium, history.PriorityLow}
}

// ValidPriority reports whether p is one of Priorities.
func ValidPriority(p string) bool {
	return slices.Contains(Priorities(), p)
}

// ValidID reports whether id has the form <YYYYMMDDThhmmssZ>-<6 lower-case
// hex characters>. The check also refuses each id that could leave the items
// directory when joined to it, such as "../x", an absolute path, or a name
// that ends in ".md".
func ValidID(id string) bool {
	return idRe.MatchString(id)
}

// Render returns the bytes of the item file: a YAML header between two "---"
// lines, then the body and one line end. The header holds only the fields
// that are set, and "created" is always quoted. Render returns an error for
// an item that ParseItem would refuse.
func (i Item) Render() ([]byte, error) {
	if err := i.validate(); err != nil {
		return nil, fmt.Errorf("items: %w", err)
	}
	header, err := yaml.Marshal(i)
	if err != nil {
		return nil, fmt.Errorf("items: render header: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(header)
	buf.WriteString("---\n")
	buf.WriteString(i.Body)
	buf.WriteString("\n")
	return buf.Bytes(), nil
}

// ParseItem decodes the item file raw and gives it the id id. A line end of
// CR LF reads as LF, one line end after the last line is optional, and an
// unknown header field is ignored. Each error names the file.
func ParseItem(id string, raw []byte) (Item, error) {
	name := FileName(id)
	if !ValidID(id) {
		return Item{}, fmt.Errorf("items: %s: the id is not valid", name)
	}

	text := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	header, body, err := frontmatter.Split(text)
	if err != nil {
		if errors.Is(err, frontmatter.ErrNoFrontmatter) {
			return Item{}, fmt.Errorf("items: %s: the file has no header between two --- lines", name)
		}
		return Item{}, fmt.Errorf("items: %s: %w", name, err)
	}

	var it Item
	if err := yaml.Unmarshal(header, &it); err != nil {
		return Item{}, fmt.Errorf("items: %s: the header is not valid: %w", name, err)
	}
	it.ID = id
	it.Body = strings.TrimSuffix(string(body), "\n")

	if err := it.validate(); err != nil {
		return Item{}, fmt.Errorf("items: %s: %w", name, err)
	}
	return it, nil
}

// validate checks the fields that the file format requires. It does not check
// ID: Render has no use for it, and ParseItem checks it first.
func (i Item) validate() error {
	switch i.Kind {
	case KindDeferred, KindLearning:
	default:
		return fmt.Errorf("unknown kind %q", i.Kind)
	}
	if strings.TrimSpace(i.Key) == "" {
		return errors.New("key is empty")
	}
	if i.Parent != "" && !ValidID(i.Parent) {
		return fmt.Errorf("parent %q is not a valid id", i.Parent)
	}
	if i.Priority != "" && !ValidPriority(i.Priority) {
		return fmt.Errorf("unknown priority %q", i.Priority)
	}
	if strings.TrimSpace(i.Body) == "" {
		return errors.New("the body is empty")
	}
	return nil
}
