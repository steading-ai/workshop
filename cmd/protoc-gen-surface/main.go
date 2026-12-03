// Command protoc-gen-surface is a protoc plugin that generates the CLI and
// MCP surface of a Connect-RPC API: a surface.Table per service, JSON
// Schemas for its requests and tools, and a surface_index.json per package.
// Run it as a buf local plugin with go tool protoc-gen-surface.
package main

import (
	"fmt"
	"os"

	"google.golang.org/protobuf/compiler/protogen"

	"github.com/steading-ai/workshop"
	"github.com/steading-ai/workshop/cmd/protoc-gen-surface/internal/generate"
	"github.com/steading-ai/workshop/version"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.WithBuildInfo(workshop.Version()))
		return
	}
	protogen.Options{}.Run(generate.Generate)
}
