// Package foundation is Steading's engineering foundation: the components
// a Steading repository adopts with gk init and keeps in line with gk
// apply and gk check. It ships only what Thresh, its first consumer,
// selects (WR14 in docs/requirements.md); docs/foundation.md lists the
// components and their vars.
package foundation

import (
	"embed"
	"io/fs"
	"regexp"

	"github.com/steading-ai/workshop"
	gkf "github.com/steading-ai/workshop/groundskeeper/foundation"
)

// files holds every component's templates, one directory per component.
// A template for a dotfile is stored without the dot.
//
//go:embed files
var files embed.FS

// Name is the foundation's name, as gk version and groundskeeper.toml give
// it.
const Name = "steading"

var (
	toolVersion = regexp.MustCompile(`[0-9]+(\.[0-9]+)*`)
	projectSlug = regexp.MustCompile(`[a-z][a-z0-9-]*`)
	boolean     = regexp.MustCompile(`true|false`)
)

// Steading returns the foundation, at Workshop's version.
func Steading() gkf.Foundation {
	return gkf.Foundation{
		Name:    Name,
		Version: workshop.Version().String(),
		Components: []gkf.Component{
			{
				Name:    "editor",
				Summary: "an .editorconfig with the indentation every Steading repository uses",
				Files:   sub("editor"),
				Entries: []gkf.Entry{
					{Path: ".editorconfig", Source: "editorconfig", Class: gkf.Scaffolded},
				},
			},
			{
				Name:    "tools",
				Summary: "mise pins for go, buf, golangci-lint, hk and rumdl",
				Files:   sub("tools"),
				Entries: []gkf.Entry{
					{Path: ".mise/config.toml", Source: "mise.toml", Class: gkf.Managed},
				},
				// The defaults are Workshop's own pins in its mise.toml, which a
				// unit spec keeps in step.
				Vars: []gkf.Var{
					{Name: "go", Default: "1.27.4", Pattern: toolVersion, Usage: "the Go toolchain version"},
					{Name: "buf", Default: "1.75.0", Pattern: toolVersion, Usage: "the buf version"},
					{Name: "golangci_lint", Default: "2.15.0", Pattern: toolVersion, Usage: "the golangci-lint version"},
					{Name: "hk", Default: "2.15.0", Pattern: toolVersion, Usage: "the hk version"},
					{Name: "rumdl", Default: "0.3.10", Pattern: toolVersion, Usage: "the rumdl version"},
				},
			},
			{
				Name:    "tasks",
				Summary: "mise tasks generate, check-generated and test, each delegating to go tool devtool",
				Files:   sub("tasks"),
				Entries: []gkf.Entry{
					{Path: ".mise/tasks/generate", Source: "generate", Class: gkf.Managed, Mode: 0o755},
					{Path: ".mise/tasks/check-generated", Source: "check-generated", Class: gkf.Managed, Mode: 0o755},
					{Path: ".mise/tasks/test", Source: "test", Class: gkf.Managed, Mode: 0o755},
					{Path: "devtool.toml", Source: "devtool.toml", Class: gkf.Scaffolded},
				},
				Requires: []string{"tools"},
			},
			{
				Name:    "checks",
				Summary: "an hk.pkl running every check and the repository's own steps, and the Markdown rule it enforces",
				Files:   sub("checks"),
				Entries: []gkf.Entry{
					{Path: "hk.pkl", Source: "hk.pkl", Class: gkf.Managed},
					{Path: "hk.steps.pkl", Source: "hk.steps.pkl", Class: gkf.Scaffolded},
					{Path: ".rumdl.toml", Source: "rumdl.toml", Class: gkf.Scaffolded},
				},
				Vars: []gkf.Var{
					{Name: "proto", Default: "false", Pattern: boolean, Usage: "true when the repository has protobuf under proto/, to lint it with buf"},
				},
				Requires: []string{"tools", "tasks"},
			},
			{
				Name:    "agents",
				Summary: "the landing convention, test labels and Markdown rule, as a section of AGENTS.md",
				Files:   sub("agents"),
				Entries: []gkf.Entry{
					{Path: "AGENTS.md", Source: "AGENTS.md", Class: gkf.ManagedSection, Section: "agents"},
				},
				Vars: []gkf.Var{
					{Name: "project", Required: true, Pattern: projectSlug, Usage: "the skift project slug that names branches, such as thresh"},
				},
			},
		},
	}
}

// sub returns one component's directory of templates.
func sub(component string) fs.FS {
	f, err := fs.Sub(files, "files/"+component)
	if err != nil {
		// The directory is embedded at build time, so this can't happen.
		panic(err)
	}
	return f
}
