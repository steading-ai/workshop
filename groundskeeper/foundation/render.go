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
//	split sep s      s split at each sep, with each part trimmed of
//	                 spaces and empty parts dropped, so ranging over an
//	                 empty value does nothing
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
		"split": func(sep, s string) []string {
			var out []string
			for part := range strings.SplitSeq(s, sep) {
				if part = strings.TrimSpace(part); part != "" {
					out = append(out, part)
				}
			}
			return out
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
	if undefined := undefinedTemplates(tmpl); len(undefined) > 0 {
		return nil, fmt.Errorf("render %s: template invokes undefined template %s", e.Path, strings.Join(undefined, ", "))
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

// undefinedTemplates returns, sorted, the templates the parsed source
// invokes with {{template}} but never defines.
func undefinedTemplates(tmpl *template.Template) []string {
	defined := map[string]bool{}
	for _, t := range tmpl.Templates() {
		defined[t.Name()] = true
	}
	missing := map[string]bool{}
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
		case *parse.IfNode:
			walk(n.List)
			walk(n.ElseList)
		case *parse.RangeNode:
			walk(n.List)
			walk(n.ElseList)
		case *parse.WithNode:
			walk(n.List)
			walk(n.ElseList)
		case *parse.TemplateNode:
			if !defined[n.Name] {
				missing[n.Name] = true
			}
		}
	}
	for _, t := range tmpl.Templates() {
		if t.Tree != nil {
			walk(t.Root)
		}
	}
	names := make([]string, 0, len(missing))
	for name := range missing {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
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

// referencedVars returns, sorted and without repeats, the vars any of the
// template's trees refers to: "x" for {{.x}}, {{.x.y}} and {{$.x}}. A field
// inside {{with}} or {{range}}, or in a template invoked with a value other
// than dot, is relative to that value but is still counted; since every var
// is a string, such a field would fail to render anyway.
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
		case *parse.VariableNode:
			// $ is the data passed to the template, so $.x is the var x.
			if len(n.Ident) > 1 && n.Ident[0] == "$" {
				seen[n.Ident[1]] = true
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

// fullMatch reports whether re matches all of s, not just part of it. It
// recompiles re's source with regexp.Compile, so Var.Pattern must come from
// regexp.Compile or regexp.MustCompile, not their POSIX forms.
// Anchoring the pattern rather than checking the leftmost match's bounds
// matters for alternations: `a|ab` matches all of "ab".
func fullMatch(re *regexp.Regexp, s string) bool {
	anchored, err := regexp.Compile(`^(?:` + re.String() + `)$`)
	return err == nil && anchored.MatchString(s)
}
