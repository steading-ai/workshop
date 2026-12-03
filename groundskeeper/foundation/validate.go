package foundation

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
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

// Validate reports every defect in f rather than stopping at the first.
// Component-name defects come first, then each component's own defects in
// component and entry order, then cycles in Requires.
//
// Component names: a component with no name, or two with the same name.
//
// Each component:
//   - a Requires naming no component, or the component itself;
//   - a var with no name, a name used twice, or a default that doesn't match
//     its pattern;
//   - a check with no name, a name used twice, or no Run;
//   - an entry path or source that is empty, absolute, or climbs out with
//     "..";
//   - an entry with an unknown class, a Section on a class other than
//     ManagedSection, or none on a ManagedSection;
//   - an entry whose class needs a source and has none, or whose source is
//     missing from the component's Files;
//   - a template that doesn't parse, refers to an undeclared var, or invokes
//     a template it never defines;
//   - an entry claiming a path another entry already claims, unless both are
//     managed sections with different section IDs, or claiming a path inside
//     another claimed path, or one that contains it.
//
// A foundation with no problems returns nil.
func Validate(f Foundation) []Problem {
	v := validator{claims: map[string][]claim{}}

	names := map[string]bool{}
	for _, c := range f.Components {
		switch {
		case c.Name == "":
			v.report("", "", "a component has no name")
		case names[c.Name]:
			v.report(c.Name, "", "component name is used more than once")
		}
		names[c.Name] = true
	}

	for _, c := range f.Components {
		for _, r := range c.Requires {
			switch {
			case r == c.Name:
				v.report(c.Name, "", "requires itself")
			case !names[r]:
				v.report(c.Name, "", "requires unknown component %q", r)
			}
		}
		v.vars(c)
		v.checks(c)
		for _, e := range c.Entries {
			v.entry(c, e)
		}
	}

	for _, cycle := range requireCycles(f) {
		v.report(cycle[0], "", "requires form a cycle: %s", strings.Join(cycle, " → "))
	}
	return v.problems
}

type claim struct {
	component string
	entry     Entry
}

type validator struct {
	problems []Problem
	claims   map[string][]claim
}

func (v *validator) report(component, path, format string, args ...any) {
	v.problems = append(v.problems, Problem{Component: component, Path: path, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) vars(c Component) {
	seen := map[string]bool{}
	for _, va := range c.Vars {
		switch {
		case va.Name == "":
			v.report(c.Name, "", "a var has no name")
		case seen[va.Name]:
			v.report(c.Name, "", "var %s is declared more than once", va.Name)
		}
		seen[va.Name] = true
		if va.Pattern != nil && !va.Required && !fullMatch(va.Pattern, va.Default) {
			v.report(c.Name, "", "var %s: default %q does not match %s", va.Name, va.Default, va.Pattern)
		}
	}
}

func (v *validator) checks(c Component) {
	seen := map[string]bool{}
	for _, ch := range c.Checks {
		switch {
		case ch.Name == "":
			v.report(c.Name, "", "a check has no name")
		case seen[ch.Name]:
			v.report(c.Name, "", "check %s is declared more than once", ch.Name)
		}
		seen[ch.Name] = true
		if ch.Run == nil {
			v.report(c.Name, "", "check %q has no Run", ch.Name)
		}
	}
}

func (v *validator) entry(c Component, e Entry) {
	pathOK := validPath(e.Path)
	if !pathOK {
		v.report(c.Name, e.Path, "path must be relative, slash-separated and stay inside the repository")
	}
	if _, ok := classNames[e.Class]; !ok {
		v.report(c.Name, e.Path, "unknown class %v", e.Class)
	}
	switch {
	case e.Class == ManagedSection && e.Section == "":
		v.report(c.Name, e.Path, "a managed section needs a section ID")
	case e.Class != ManagedSection && e.Section != "":
		v.report(c.Name, e.Path, "only a managed section may name a section; this entry is %v", e.Class)
	}
	v.source(c, e)
	if pathOK {
		v.claim(c, e)
	}
}

// claim records the entry's path, reporting a clash with any earlier claim
// of the same path, a path inside it, or a path containing it.
func (v *validator) claim(c Component, e Entry) {
	for _, prior := range v.claims[e.Path] {
		if !distinctSections(prior.entry, e) {
			v.report(c.Name, e.Path, "path is already claimed by %s", claimant(prior.component, c.Name))
			break
		}
	}
	for _, path := range slices.Sorted(maps.Keys(v.claims)) {
		prior := v.claims[path]
		switch {
		case strings.HasPrefix(e.Path, path+"/"):
			v.report(c.Name, e.Path, "path is inside %s, which is claimed by %s", path, claimant(prior[0].component, c.Name))
		case strings.HasPrefix(path, e.Path+"/"):
			v.report(c.Name, e.Path, "path contains %s, which is claimed by %s", path, claimant(prior[0].component, c.Name))
		}
	}
	v.claims[e.Path] = append(v.claims[e.Path], claim{c.Name, e})
}

// claimant names the component holding an earlier claim, from the point of
// view of component current.
func claimant(prior, current string) string {
	if prior == current {
		return "another entry of the same component"
	}
	return fmt.Sprintf("component %q", prior)
}

// source checks that an entry's source exists and its template refers only
// to declared vars and defined templates.
func (v *validator) source(c Component, e Entry) {
	if e.Source == "" {
		if e.Class.needsSource() {
			v.report(c.Name, e.Path, "a %v entry needs a source", e.Class)
		}
		return
	}
	if !validPath(e.Source) {
		v.report(c.Name, e.Path, "source %q must be relative, slash-separated and stay inside the component's files", e.Source)
		return
	}
	if c.Files == nil {
		v.report(c.Name, e.Path, "source %q is missing: the component has no files", e.Source)
		return
	}
	if _, err := fs.Stat(c.Files, e.Source); err != nil {
		v.report(c.Name, e.Path, "source %q is missing from the component's files", e.Source)
		return
	}
	tmpl, err := c.parse(e)
	if err != nil {
		v.report(c.Name, e.Path, "template does not parse: %v", err)
		return
	}
	for _, name := range c.undeclared(tmpl) {
		v.report(c.Name, e.Path, "template refers to undeclared var %q", name)
	}
	for _, name := range undefinedTemplates(tmpl) {
		v.report(c.Name, e.Path, "template invokes undefined template %q", name)
	}
}

// requireCycles returns each cycle in the components' Requires once, as the
// component names around it with the first repeated at the end. Self-requires
// and unknown names are reported elsewhere and skipped here.
func requireCycles(f Foundation) [][]string {
	requires := map[string][]string{}
	for _, c := range f.Components {
		for _, r := range c.Requires {
			if r != c.Name {
				requires[c.Name] = append(requires[c.Name], r)
			}
		}
	}
	const (
		unvisited = iota
		onStack
		done
	)
	state := map[string]int{}
	var stack []string
	var cycles [][]string
	var visit func(string)
	visit = func(name string) {
		state[name] = onStack
		stack = append(stack, name)
		for _, next := range requires[name] {
			switch state[next] {
			case unvisited:
				visit(next)
			case onStack:
				start := len(stack) - 1
				for stack[start] != next {
					start--
				}
				cycle := append([]string{}, stack[start:]...)
				cycles = append(cycles, append(cycle, next))
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = done
	}
	for _, c := range f.Components {
		if state[c.Name] == unvisited {
			visit(c.Name)
		}
	}
	return cycles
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
