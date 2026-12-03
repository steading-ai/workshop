package foundation

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
)

// Funcs is the complete set of functions a template may call, beyond
// text/template's builtins:
//
//	lower s          strings.ToLower
//	upper s          strings.ToUpper
//	quote s          a double-quoted Go string literal, as strconv.Quote
//	join sep s...    the strings joined with sep
//
// Every function is pure, so rendering the same entry with the same vars
// always produces the same bytes.
func Funcs() template.FuncMap {
	return template.FuncMap{
		"lower": strings.ToLower,
		"upper": strings.ToUpper,
		"quote": strconv.Quote,
		"join": func(sep string, elems ...string) string {
			return strings.Join(elems, sep)
		},
	}
}

// ErrUndeclaredVar reports a template that refers to a var its component
// doesn't declare.
var ErrUndeclaredVar = errors.New("template refers to an undeclared var")

// ErrVar reports a var value that is missing or doesn't match its pattern.
var ErrVar = errors.New("invalid var")

// Resolve returns the value of every var the component declares: the given
// value, or the default when none is given. It fails, naming the var, when
// a required var has no value or a value doesn't match its pattern. Given
// values the component doesn't declare are ignored.
func (c Component) Resolve(given Vars) (Vars, error) {
	resolved := make(Vars, len(c.Vars))
	var errs []error
	for _, v := range c.Vars {
		value, ok := given[v.Name]
		switch {
		case !ok && v.Required:
			errs = append(errs, fmt.Errorf("%w: component %q: %s is required", ErrVar, c.Name, v.Name))
			continue
		case !ok:
			value = v.Default
		}
		if v.Pattern != nil && !fullMatch(v.Pattern, value) {
			errs = append(errs, fmt.Errorf("%w: component %q: %s=%q does not match %s", ErrVar, c.Name, v.Name, value, v.Pattern))
			continue
		}
		resolved[v.Name] = value
	}
	return resolved, errors.Join(errs...)
}

// Render renders the entry's source template with vars. A template that
// refers to a var the component doesn't declare fails with
// ErrUndeclaredVar, naming the var and the entry's path; one that refers
// to a declared var missing from vars fails too, so pass vars from Resolve.
func (c Component) Render(e Entry, vars Vars) ([]byte, error) {
	if e.Source == "" {
		return nil, fmt.Errorf("render %s: entry has no source", e.Path)
	}
	tmpl, err := c.parse(e)
	if err != nil {
		return nil, err
	}
	if undeclared := c.undeclared(tmpl); len(undeclared) > 0 {
		return nil, fmt.Errorf("render %s: %w: %s", e.Path, ErrUndeclaredVar, strings.Join(undeclared, ", "))
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, map[string]string(vars)); err != nil {
		return nil, fmt.Errorf("render %s: %w", e.Path, err)
	}
	return out.Bytes(), nil
}

// parse reads and parses the entry's source.
func (c Component) parse(e Entry) (*template.Template, error) {
	if c.Files == nil {
		return nil, fmt.Errorf("render %s: component %q has no files", e.Path, c.Name)
	}
	src, err := fs.ReadFile(c.Files, e.Source)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", e.Path, err)
	}
	tmpl, err := template.New(e.Source).Funcs(Funcs()).Option("missingkey=error").Parse(string(src))
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", e.Path, err)
	}
	return tmpl, nil
}

// undeclared returns, sorted, the vars the template refers to that the
// component doesn't declare.
func (c Component) undeclared(tmpl *template.Template) []string {
	declared := make(map[string]bool, len(c.Vars))
	for _, v := range c.Vars {
		declared[v.Name] = true
	}
	var missing []string
	for _, name := range referencedVars(tmpl) {
		if !declared[name] {
			missing = append(missing, name)
		}
	}
	return missing
}

// referencedVars returns, sorted and without repeats, the top-level fields
// of dot that any of the template's trees refers to: "x" for {{.x}} and
// {{.x.y}}.
func referencedVars(tmpl *template.Template) []string {
	seen := map[string]bool{}
	var walk func(parse.Node)
	walk = func(n parse.Node) {
		switch n := n.(type) {
		case *parse.ListNode:
			if n == nil {
				return
			}
			for _, child := range n.Nodes {
				walk(child)
			}
		case *parse.ActionNode:
			walk(n.Pipe)
		case *parse.IfNode:
			walkBranch(&n.BranchNode, walk)
		case *parse.RangeNode:
			walkBranch(&n.BranchNode, walk)
		case *parse.WithNode:
			walkBranch(&n.BranchNode, walk)
		case *parse.TemplateNode:
			walk(n.Pipe)
		case *parse.PipeNode:
			if n == nil {
				return
			}
			for _, cmd := range n.Cmds {
				walk(cmd)
			}
		case *parse.CommandNode:
			for _, arg := range n.Args {
				walk(arg)
			}
		case *parse.ChainNode:
			walk(n.Node)
		case *parse.FieldNode:
			if len(n.Ident) > 0 {
				seen[n.Ident[0]] = true
			}
		}
	}
	for _, t := range tmpl.Templates() {
		if t.Tree != nil {
			walk(t.Root)
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func walkBranch(b *parse.BranchNode, walk func(parse.Node)) {
	walk(b.Pipe)
	walk(b.List)
	walk(b.ElseList)
}

// fullMatch reports whether re matches all of s, not just part of it.
// Anchoring the pattern rather than checking the leftmost match's bounds
// matters for alternations: `a|ab` matches all of "ab".
func fullMatch(re *regexp.Regexp, s string) bool {
	anchored, err := regexp.Compile(`^(?:` + re.String() + `)$`)
	return err == nil && anchored.MatchString(s)
}
