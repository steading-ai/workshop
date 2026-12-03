// Package foundation describes a foundation: a named, versioned set of
// components, the files each component ships into a consuming repository,
// and who owns each of those files once it is there.
//
// The package only describes and validates. Reconciling a repository
// against a foundation is the engine's job; this package gives it a
// foundation it can trust, through Validate, and the rendered content of
// each file, through Component.Render.
package foundation

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
)

// Foundation is a versioned set of components.
type Foundation struct {
	Name       string
	Version    string
	Components []Component
}

// Component is one adoptable part of a foundation, such as editor settings
// or a lint configuration.
type Component struct {
	// Name identifies the component within its foundation.
	Name string
	// Summary is one line saying what adopting the component gives.
	Summary string
	// Files holds the templates Entries name as their Source.
	Files fs.FS
	// Entries are the repository paths the component claims.
	Entries []Entry
	// Vars are the values its templates may refer to.
	Vars []Var
	// Checks verify the files the component doesn't write itself.
	Checks []Check
	// Requires names the components this one needs adopted alongside it.
	Requires []string
}

// Entry is one repository path a component claims, and how it owns it.
type Entry struct {
	// Path is the slash-separated path in the repository, relative to its
	// root.
	Path string
	// Source is the template in the component's Files that renders the
	// content. Managed, managed-section and scaffolded entries need one;
	// the other classes may name one only if it exists.
	Source string
	// Class says what reconciliation may do to the file.
	Class Class
	// Section is the marker ID of a managed section, the text between
	// "gk:begin <id>" and "gk:end <id>". Required for ManagedSection and
	// forbidden for every other class.
	Section string
	// Mode is the file mode to write; zero means 0o644.
	Mode fs.FileMode
}

// FileMode returns the mode to write the entry with: Mode, or 0o644 when
// Mode is zero.
func (e Entry) FileMode() fs.FileMode {
	if e.Mode == 0 {
		return 0o644
	}
	return e.Mode
}

// Class is the ownership class of an entry.
type Class int

// The ownership classes.
const (
	// Managed: the foundation owns the whole file. Drift is an error, and
	// apply rewrites it.
	Managed Class = iota + 1
	// ManagedSection: the foundation owns the text between the section's
	// markers, and the rest of the file belongs to the repository.
	ManagedSection
	// Scaffolded: written once when absent, then owned by the repository.
	Scaffolded
	// Generated: produced by a command the foundation names, checked for
	// staleness by the component's Checks, never written by reconciliation.
	Generated
	// Constrained: owned by the repository, but must pass the component's
	// Checks.
	Constrained
	// Unmanaged: ignored.
	Unmanaged
)

var classNames = map[Class]string{
	Managed:        "managed",
	ManagedSection: "managed section",
	Scaffolded:     "scaffolded",
	Generated:      "generated",
	Constrained:    "constrained",
	Unmanaged:      "unmanaged",
}

func (c Class) String() string {
	if name, ok := classNames[c]; ok {
		return name
	}
	return fmt.Sprintf("Class(%d)", int(c))
}

// ParseClass returns the class String names, such as "managed section".
func ParseClass(name string) (Class, error) {
	for c, n := range classNames {
		if n == name {
			return c, nil
		}
	}
	return 0, fmt.Errorf("unknown class %q", name)
}

// Valid reports whether c is one of the ownership classes.
func (c Class) Valid() bool {
	_, ok := classNames[c]
	return ok
}

// MarshalText encodes the class as its String form. An invalid class
// encodes as "Class(n)", which UnmarshalText refuses, so it is reported
// when read back rather than lost when written.
func (c Class) MarshalText() ([]byte, error) {
	return []byte(c.String()), nil
}

// UnmarshalText decodes a class name.
func (c *Class) UnmarshalText(text []byte) error {
	parsed, err := ParseClass(string(text))
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// needsSource reports whether entries of the class render a template.
func (c Class) needsSource() bool {
	return c == Managed || c == ManagedSection || c == Scaffolded
}

// Var is a value a component's templates may refer to as {{.Name}}.
type Var struct {
	Name string
	// Default is used when the repository gives no value.
	Default string
	// Required means the repository must give a value; Default is ignored.
	Required bool
	// Pattern, when set, must match the whole value. Compile it with
	// regexp.Compile or regexp.MustCompile.
	Pattern *regexp.Regexp
	// Usage is one line saying what the value is for.
	Usage string
}

// Vars maps var names to values.
type Vars map[string]string

// RepoFS is a consuming repository's tree, rooted at its top directory.
type RepoFS = fs.FS

// Check verifies files a component doesn't write: generated files for
// staleness, constrained files for the rules they must satisfy.
type Check struct {
	Name    string
	Summary string
	Run     func(ctx context.Context, repo RepoFS, vars Vars) []Diagnostic
}

// Diagnostic is one finding from a Check.
type Diagnostic struct {
	// Rule names what was violated, usually the Check's name.
	Rule string
	// Path is the repository path the finding is about.
	Path string
	// Line is 1-based, or 0 when the finding is about the whole file.
	Line int
	// Message says what is wrong.
	Message string
	// NextStep says what to do about it.
	NextStep string
}
