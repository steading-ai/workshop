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
	byteCount   = regexp.MustCompile(`[0-9]+`)
	// optionalImportPath is an import path or nothing.
	optionalImportPath = regexp.MustCompile(`([A-Za-z0-9.-]+(/[A-Za-z0-9._~-]+)*)?`)
	importPaths        = regexp.MustCompile(`[A-Za-z0-9.-]+(/[A-Za-z0-9._~-]+)*(,[A-Za-z0-9.-]+(/[A-Za-z0-9._~-]+)*)*`)
	relDir             = regexp.MustCompile(`[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*`)
	importPath         = regexp.MustCompile(`[A-Za-z0-9.-]+(/[A-Za-z0-9._~-]+)*`)
	// optionalPathGlobs is comma-separated path globs relative to a
	// directory, or nothing. No segment starts with a dot, so none climbs
	// out of the directory.
	optionalPathGlobs = regexp.MustCompile(`([A-Za-z0-9_*-][A-Za-z0-9_.*-]*(/[A-Za-z0-9_*-][A-Za-z0-9_.*-]*)*(,[A-Za-z0-9_*-][A-Za-z0-9_.*-]*(/[A-Za-z0-9_*-][A-Za-z0-9_.*-]*)*)*)?`)
	// shellCommand is a command placed in a TOML string as it is, so it
	// can't hold what TOML would need escaped.
	shellCommand = regexp.MustCompile(`[^"\\\n]+`)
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
				Summary: "mise pins for go, buf, golangci-lint, hk and rumdl, and their lock",
				Files:   sub("tools"),
				Entries: []gkf.Entry{
					{Path: ".mise/config.toml", Source: "mise.toml", Class: gkf.Managed},
					{Path: ".mise/mise.lock", Source: "mise.lock", Class: gkf.Managed},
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
					// A section, so interfaces can add its own sections to the
					// same file.
					{Path: "devtool.toml", Source: "devtool.toml", Class: gkf.ManagedSection, Section: "tasks"},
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
				Name:    "lint",
				Summary: "a managed golangci-lint base that the repository's own .golangci.yml adds to, with the spec and store-boundary depguard rules",
				Files:   sub("lint"),
				Entries: []gkf.Entry{
					{Path: ".golangci.base.yml", Source: "golangci.base.yml", Class: gkf.Managed},
					{Path: ".golangci.yml", Source: "golangci.yml", Class: gkf.Scaffolded},
				},
				Vars: []gkf.Var{
					{Name: "store_package", Pattern: optionalImportPath, Usage: "the import path of the only package that may use the database SDK, such as github.com/steading-ai/thresh/internal/store; empty turns the store-boundary rule off"},
					{Name: "store_dir", Default: "internal/store", Pattern: relDir, Usage: "store_package's directory, relative to go.mod's"},
					{Name: "store_sdk_imports", Default: "github.com/aws/aws-sdk-go-v2/service/dynamodb", Pattern: importPaths, Usage: "the comma-separated import paths, each with its subpackages, that only store_package may use"},
					{Name: "store_sdk_also", Pattern: optionalPathGlobs, Usage: "comma-separated file globs, relative to go.mod's directory, such as internal/adapters/**, where store_sdk_imports are allowed too; empty allows them only in store_dir"},
				},
				Requires: []string{"checks"},
			},
			{
				Name:    "specs",
				Summary: "a conformance suite running foundation/specs: spec texts are sentences, specs are parallel-safe, and documentation links resolve",
				Files:   sub("specs"),
				Entries: []gkf.Entry{
					{Path: "internal/conformance/conformance_suite_test.go", Source: "conformance_suite_test.go.tmpl", Class: gkf.Scaffolded},
					{Path: "internal/conformance/conformance_test.go", Source: "conformance_test.go.tmpl", Class: gkf.Scaffolded},
				},
				Vars: []gkf.Var{
					{Name: "docs_dir", Default: "docs", Pattern: relDir, Usage: "the directory, relative to go.mod's, whose Markdown links RequireDocLinks checks"},
				},
			},
			{
				Name:    "interfaces",
				Summary: "buf generation with protoc-gen-go, protoc-gen-connect-go and protoc-gen-surface, the API conventions lint, and MCP footprint budgets",
				// The buf templates are .tmpl, so buf never reads them as
				// Workshop's own configuration.
				Files: sub("interfaces"),
				Entries: []gkf.Entry{
					{Path: "buf.gen.yaml", Source: "buf.gen.yaml.tmpl", Class: gkf.Managed},
					{Path: "buf.yaml", Source: "buf.yaml.tmpl", Class: gkf.ManagedSection, Section: "interfaces"},
					// One section, so buf generate always runs before footprint.
					{Path: "devtool.toml", Source: "devtool.toml", Class: gkf.ManagedSection, Section: "interfaces"},
					// Copies of proto/steading/surface/v1, which a unit spec keeps
					// identical.
					{Path: "third_party/steading/surface/v1/options.proto", Source: "surface/options.proto", Class: gkf.Managed},
					{Path: "third_party/steading/surface/v1/error.proto", Source: "surface/error.proto", Class: gkf.Managed},
				},
				Vars: []gkf.Var{
					{Name: "proto_module_dir", Default: "proto", Pattern: relDir, Usage: "the directory of the repository's own protos, a buf module"},
					{Name: "go_package_prefix", Required: true, Pattern: importPath, Usage: "the Go import path of the gen directory, such as github.com/steading-ai/thresh/gen"},
					{Name: "describe_cmd", Required: true, Pattern: shellCommand, Usage: "the shell command printing the MCP describe output, such as go run ./cmd/thresh mcp --describe"},
					{Name: "footprint_total", Default: "40000", Pattern: byteCount, Usage: "the bytes every MCP tool may put in a model's context together"},
					{Name: "footprint_per_tool", Default: "4000", Pattern: byteCount, Usage: "the bytes one MCP tool may put in a model's context"},
					{Name: "footprint_instructions", Default: "2000", Pattern: byteCount, Usage: "the bytes of the MCP server's instructions"},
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
