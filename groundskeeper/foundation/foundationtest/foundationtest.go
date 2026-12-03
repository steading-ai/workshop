// Package foundationtest builds in-memory foundations for specs.
//
//	f := foundationtest.New("acme", "1.0.0").
//		Component("editor").
//		Managed(".editorconfig", "indent_size = {{.indent}}\n").
//		Var(foundation.Var{Name: "indent", Default: "2"}).
//		Component("agents").
//		Section("AGENTS.md", "lint", "Run the linter.\n").
//		Build()
//
// Each file's template is stored in its component's fstest.MapFS under
// "files/" plus the entry's path, and the entry's Source points there.
package foundationtest

import (
	"testing/fstest"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
)

// Builder accumulates a foundation.
type Builder struct {
	f foundation.Foundation
}

// New starts a foundation with no components.
func New(name, version string) *Builder {
	return &Builder{f: foundation.Foundation{Name: name, Version: version}}
}

// Component starts a component; the calls that follow add to it until the
// next Component or Build.
func (b *Builder) Component(name string) *ComponentBuilder {
	b.f.Components = append(b.f.Components, foundation.Component{Name: name, Files: fstest.MapFS{}})
	return &ComponentBuilder{b: b, i: len(b.f.Components) - 1}
}

// Build returns the foundation. It doesn't validate it, so specs can build
// defective foundations on purpose.
func (b *Builder) Build() foundation.Foundation {
	return b.f
}

// ComponentBuilder adds to one component of a Builder.
type ComponentBuilder struct {
	b *Builder
	i int
}

func (cb *ComponentBuilder) c() *foundation.Component {
	return &cb.b.f.Components[cb.i]
}

// Source returns where the builder stores the template for path.
func Source(path string) string {
	return "files/" + path
}

// Entry adds e as it is, without storing a template.
func (cb *ComponentBuilder) Entry(e foundation.Entry) *ComponentBuilder {
	cb.c().Entries = append(cb.c().Entries, e)
	return cb
}

// File stores template as the source for path and adds an entry of class.
func (cb *ComponentBuilder) File(path string, class foundation.Class, template string) *ComponentBuilder {
	cb.c().Files.(fstest.MapFS)[Source(path)] = &fstest.MapFile{Data: []byte(template), Mode: 0o644}
	return cb.Entry(foundation.Entry{Path: path, Source: Source(path), Class: class})
}

// Managed adds a managed file.
func (cb *ComponentBuilder) Managed(path, template string) *ComponentBuilder {
	return cb.File(path, foundation.Managed, template)
}

// Scaffolded adds a scaffolded file.
func (cb *ComponentBuilder) Scaffolded(path, template string) *ComponentBuilder {
	return cb.File(path, foundation.Scaffolded, template)
}

// Section adds a managed section of path. Its template is stored under the
// section's own name, so several components can own sections of one path.
func (cb *ComponentBuilder) Section(path, id, template string) *ComponentBuilder {
	source := Source(path) + "#" + id
	cb.c().Files.(fstest.MapFS)[source] = &fstest.MapFile{Data: []byte(template), Mode: 0o644}
	return cb.Entry(foundation.Entry{Path: path, Source: source, Class: foundation.ManagedSection, Section: id})
}

// Var declares a var.
func (cb *ComponentBuilder) Var(v foundation.Var) *ComponentBuilder {
	cb.c().Vars = append(cb.c().Vars, v)
	return cb
}

// Requires adds the names of components this one requires.
func (cb *ComponentBuilder) Requires(names ...string) *ComponentBuilder {
	cb.c().Requires = append(cb.c().Requires, names...)
	return cb
}

// Check adds a check.
func (cb *ComponentBuilder) Check(check foundation.Check) *ComponentBuilder {
	cb.c().Checks = append(cb.c().Checks, check)
	return cb
}

// Component starts the next component.
func (cb *ComponentBuilder) Component(name string) *ComponentBuilder {
	return cb.b.Component(name)
}

// Build returns the foundation.
func (cb *ComponentBuilder) Build() foundation.Foundation {
	return cb.b.Build()
}
