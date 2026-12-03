package foundation

import (
	"fmt"
	"io/fs"
	"strings"
)

// Problem is one defect Validate found.
type Problem struct {
	// Component names the component at fault, or is empty for a defect of
	// the foundation as a whole.
	Component string
	// Path is the repository path of the entry at fault, or empty.
	Path string
	// Message says what is wrong.
	Message string
}

func (p Problem) Error() string {
	var where []string
	if p.Component != "" {
		where = append(where, "component "+p.Component)
	}
	if p.Path != "" {
		where = append(where, p.Path)
	}
	if len(where) == 0 {
		return p.Message
	}
	return strings.Join(where, ": ") + ": " + p.Message
}

// Validate reports every defect in f, in component and entry order, rather
// than stopping at the first:
//
//   - a component with no name, or two with the same name;
//   - a Requires naming no component;
//   - an entry path or source that is empty, absolute, or climbs out with
//     "..";
//   - an entry with an unknown class, a Section on a class other than
//     ManagedSection, or none on a ManagedSection;
//   - an entry whose class needs a source and has none, or whose source is
//     missing from the component's Files;
//   - a template that doesn't parse or refers to an undeclared var;
//   - two entries claiming one path, unless both are managed sections with
//     different section IDs.
//
// A foundation with no problems returns nil.
func Validate(f Foundation) []Problem {
	var problems []Problem
	report := func(component, path, format string, args ...any) {
		problems = append(problems, Problem{Component: component, Path: path, Message: fmt.Sprintf(format, args...)})
	}

	names := map[string]bool{}
	for _, c := range f.Components {
		switch {
		case c.Name == "":
			report("", "", "a component has no name")
		case names[c.Name]:
			report(c.Name, "", "component name is used more than once")
		}
		names[c.Name] = true
	}

	type claim struct {
		component string
		entry     Entry
	}
	claims := map[string][]claim{}

	for _, c := range f.Components {
		for _, r := range c.Requires {
			if !names[r] {
				report(c.Name, "", "requires unknown component %q", r)
			}
		}
		for _, e := range c.Entries {
			if !validPath(e.Path) {
				report(c.Name, e.Path, "path must be relative, slash-separated and stay inside the repository")
				continue
			}
			if _, ok := classNames[e.Class]; !ok {
				report(c.Name, e.Path, "unknown class %v", e.Class)
			}
			switch {
			case e.Class == ManagedSection && e.Section == "":
				report(c.Name, e.Path, "a managed section needs a section ID")
			case e.Class != ManagedSection && e.Section != "":
				report(c.Name, e.Path, "only a managed section may name a section; this entry is %v", e.Class)
			}
			validateSource(c, e, report)
			for _, prior := range claims[e.Path] {
				if !distinctSections(prior.entry, e) {
					report(c.Name, e.Path, "path is already claimed by component %q", prior.component)
					break
				}
			}
			claims[e.Path] = append(claims[e.Path], claim{c.Name, e})
		}
	}
	return problems
}

// validateSource checks that an entry's source exists and its template
// refers only to declared vars.
func validateSource(c Component, e Entry, report func(component, path, format string, args ...any)) {
	if e.Source == "" {
		if e.Class.needsSource() {
			report(c.Name, e.Path, "a %v entry needs a source", e.Class)
		}
		return
	}
	if !validPath(e.Source) {
		report(c.Name, e.Path, "source %q must be relative, slash-separated and stay inside the component's files", e.Source)
		return
	}
	if c.Files == nil {
		report(c.Name, e.Path, "source %q is missing: the component has no files", e.Source)
		return
	}
	if _, err := fs.Stat(c.Files, e.Source); err != nil {
		report(c.Name, e.Path, "source %q is missing from the component's files", e.Source)
		return
	}
	tmpl, err := c.parse(e)
	if err != nil {
		report(c.Name, e.Path, "template does not parse: %v", err)
		return
	}
	for _, name := range c.undeclared(tmpl) {
		report(c.Name, e.Path, "template refers to undeclared var %q", name)
	}
}

// distinctSections reports whether a and b may share a path: both are
// managed sections, with different section IDs.
func distinctSections(a, b Entry) bool {
	return a.Class == ManagedSection && b.Class == ManagedSection && a.Section != b.Section
}

// validPath reports whether p is a non-empty, relative, slash-separated
// path with no "." or ".." elements.
func validPath(p string) bool {
	return p != "." && fs.ValidPath(p)
}
