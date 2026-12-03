# Consuming Workshop

Workshop has no remote. A consumer, such as Thresh, requires tagged versions of `github.com/steading-ai/workshop` and resolves them through a file-system Go module proxy that `go tool devtool release-local` publishes into. Pinned versions in `go.mod` and `go.sum` make a consumer's build reproducible, which a `replace` directive or `go.work` would not.

## The proxy directory

`release-local` publishes into `$STEADING_GOPROXY_DIR`. When that is unset, it uses `$XDG_CACHE_HOME/steading/goproxy`, and when that is unset too, `~/.cache/steading/goproxy`. The directory follows the Go module proxy protocol (<https://go.dev/ref/mod#goproxy-protocol>): `github.com/steading-ai/workshop/@v/` holds `list` and each version's `.info`, `.mod` and `.zip`.

## The consumer's environment

For development, set:

```bash
export STEADING_GOPROXY_DIR="${STEADING_GOPROXY_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/steading/goproxy}"
export GOPROXY="file://$STEADING_GOPROXY_DIR,https://proxy.golang.org,direct"
export GONOSUMDB="github.com/steading-ai/*"
```

The go command tries the file proxy first, so Workshop resolves from it, and every other module comes from the public proxy. `GONOSUMDB` stops the go command asking the public checksum database about Workshop, which it has never seen; the consumer's `go.sum` still pins Workshop's hashes once it is required.

A consumer that must work offline replaces `direct` with `off` once its modules are cached, as Thresh's `mise.toml` does.

## Why not GOPRIVATE

`GOPRIVATE` implies both `GONOPROXY` and `GONOSUMDB` for its patterns (<https://go.dev/ref/mod#private-module-privacy>). `GONOPROXY` makes the go command skip every proxy, the file proxy included, and fetch Workshop directly from its version control origin, which doesn't exist. Set `GONOSUMDB` alone.

## Requiring a version

```bash
go get github.com/steading-ai/workshop@latest
```

`@latest` resolves the highest version in the proxy's `list`; `cat "$STEADING_GOPROXY_DIR/github.com/steading-ai/workshop/@v/list"` shows them all, and `@vX.Y.Z` pins one. Upgrade the same way; never point `go.mod` at a working tree. Requiring Workshop raises the consumer's `go` directive to Workshop's, so the consumer's toolchain must be at least that version.

## Generating an API with protoc-gen-surface

A consumer whose API is protobuf generates its Go code, Connect handlers and surfaces with the released plugins, wired by the foundation's `interfaces` component (`docs/foundation.md`). The component brings Workshop's surface protos into the repository, so nothing is copied out of the module cache. Every step runs from the repository root with the environment from [The consumer's environment](#the-consumers-environment) exported. That environment's `GOPROXY` serves Workshop from the file proxy and every other module from `proxy.golang.org`; each step below says which of the two it reaches. Once modules and the googleapis dependency are cached, generation needs no network.

A `go.work` in a parent directory makes the go command resolve against that workspace instead of the repository, and every `go tool` plugin then fails with `no such tool`. Export `GOWORK=off` in such a tree.

0. Start a repository with a module and the foundation's command-line tool. `gk` comes from the file proxy; mise reads `GOPROXY` from the environment. Requiring Workshop later raises the `go` directive to Workshop's, so pin at least that toolchain, which `go list -m -f '{{.GoVersion}}' github.com/steading-ai/workshop@vX.Y.Z` prints with any Go already on the `PATH`.

   ```bash
   git init
   mise use go@<Workshop's go version>
   go mod init <module>
   mise use go:github.com/steading-ai/workshop/foundation/cmd/gk@vX.Y.Z
   ```

1. Require the plugins as Go tools, at the release `gk` came from. Workshop's three come from the file proxy; `protoc-gen-go` and `protoc-gen-connect-go` aren't Workshop's and come from `proxy.golang.org`, which a file-only `GOPROXY` can't serve.

   ```bash
   go get -tool github.com/steading-ai/workshop/cmd/devtool@vX.Y.Z github.com/steading-ai/workshop/cmd/protoc-gen-surface@vX.Y.Z github.com/steading-ai/workshop/cmd/buf-plugin-conventions@vX.Y.Z google.golang.org/protobuf/cmd/protoc-gen-go connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
   ```

2. Adopt the foundation with the `interfaces` component, then install the `buf` it pins; `mise install` with no tool installs the rest of the pins too, which `hk check` needs. Neither step uses `GOPROXY`: `gk` writes files from its own release, and mise downloads `buf` from its own release. `describe_cmd` names the command that prints the product's MCP interface (see [Budgeting the MCP interface](#budgeting-the-mcp-interface)); the product provides it, and only step 5's `generate` runs it.

   ```bash
   gk init --var project=<slug> --var proto=true --var go_package_prefix=<module>/gen --var describe_cmd="go run ./cmd/<bin> mcp --describe"
   mise install buf
   ```

   It writes `buf.gen.yaml`, with `strategy: all` for `protoc-gen-surface`, the managed section of `buf.yaml`, and `third_party/steading/surface/v1/`, which the repository's protos import as `steading/surface/v1/options.proto`. A repository that adopted the foundation already adds `interfaces` to `groundskeeper.toml`, with the same vars, and runs `gk apply`.

3. Write the protos under `proto/`. `buf dep update` refuses a module with no `.proto` file, so at least one must exist before the next step.

4. Add googleapis after the managed section of `buf.yaml`, and lock it. `buf dep update` reaches the Buf Schema Registry, not a Go proxy, and writes `buf.lock`, which the repository commits.

   ```yaml
   # gk:end interfaces
   deps:
     - buf.build/googleapis/googleapis
   ```

   ```bash
   buf dep update
   ```

5. Generate, then tidy and build. `buf generate` runs the plugins as `go tool` from the module cache, with no network. `go mod tidy` adds `google.golang.org/genproto` for the googleapis imports, from `proxy.golang.org`.

   ```bash
   buf generate
   go mod tidy
   go build ./...
   ```

   Once the product's `describe_cmd` command exists, run `go tool devtool generate` instead of `buf generate`. It runs `buf generate` and then writes `interface-footprint.json` from the describe output, and `go tool devtool check-generated` compares both with what is committed. Until that command exists, `generate` fails at the footprint.

The managed `buf.gen.yaml` sets `go_package_prefix` on the repository's own protos and leaves Workshop's and googleapis' Go packages alone, which the generated code imports.

## Budgeting the MCP interface

Every byte of an MCP tool's name, description and input schema enters a model's context before it does anything (WR7). `go tool devtool footprint` measures an interface without serving it: it runs `--describe-cmd`, a shell command run from the repository root that prints `mcpserver.Server.Describe()`, such as the product's `<bin> mcp --describe`, and writes `interface-footprint.json`. The file holds each tool's bytes of name, description, input schema and output schema, and an inventory: the model-visible bytes of every tool together, the instructions' bytes, the deepest schema nesting, the count of `$defs`, and the bytes of sentences the descriptions repeat. It counts bytes of compact JSON as the server sends it, with no network and no model, and is the same byte for byte on the same input.

The budgets are a `[footprint]` table in `devtool.toml`. Each is a byte count, and 0 or absent is no limit:

```toml
[footprint]
total = 40000                          # the model-visible bytes of every tool together
per_tool = 4000                        # each tool's name, description and input schema
overrides = ["create_pipeline=6000"]   # tool=bytes, replacing per_tool for that tool
instructions = 2000                    # the server's instructions
```

A footprint over a budget still writes the file, then exits 1, naming the budget, the tool, its bytes and the limit. `--diff <path>` prints each tool's change against an earlier footprint file, and `--config <path>` reads the budgets from another file. An override that names no tool of the interface fails too, so a renamed tool's override doesn't linger. Every path is relative to the repository root.

Run it as a generator, so `check-generated` fails when the committed `interface-footprint.json` is stale and `generate` fails when the interface outgrows its budget. `generate` tells the commands it runs the repository root in `DEVTOOL_ROOT`, which devtool prefers to asking git, so the nested `go tool devtool` works in the copy `check-generated` runs the generators in. Every devtool command a generator runs works on that root, so a generator mustn't run devtool against another repository:

```toml
[[generator]]
name = "interface-footprint"
run = ["go", "tool", "devtool", "footprint", "--describe-cmd", "go run ./cmd/thresh mcp --describe"]
```

Before regenerating, `go tool devtool footprint --describe-cmd "…" --out /tmp/new.json --diff interface-footprint.json` shows what a change costs, tool by tool.
