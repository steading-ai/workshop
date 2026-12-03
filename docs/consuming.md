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

A consumer whose API is protobuf generates its Go code, Connect handlers and surfaces with the released plugins, wired by the foundation's `interfaces` component (`docs/foundation.md`). The component brings Workshop's surface protos into the repository, so nothing is copied out of the module cache. Run each step from the repository root with the environment above; the steps that reach `proxy.golang.org` or the Buf Schema Registry need the network once, and generation afterwards needs none.

1. Require the plugins as Go tools, at the release the repository takes. `protoc-gen-go` and `protoc-gen-connect-go` aren't Workshop's, so they come from `proxy.golang.org` through the `GOPROXY` chain above; a file-only proxy can't serve them.

   ```bash
   go get -tool github.com/steading-ai/workshop/cmd/devtool@vX.Y.Z github.com/steading-ai/workshop/cmd/protoc-gen-surface@vX.Y.Z github.com/steading-ai/workshop/cmd/buf-plugin-conventions@vX.Y.Z google.golang.org/protobuf/cmd/protoc-gen-go connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
   ```

2. Adopt the `interfaces` component with `gk init` or, in a repository that has adopted the foundation already, by adding it to `groundskeeper.toml` and running `gk apply` (`docs/foundation.md` "Installing"). It writes `buf.gen.yaml`, with `strategy: all` for `protoc-gen-surface`, the managed section of `buf.yaml`, and `third_party/steading/surface/v1/`, which the repository's protos import as `steading/surface/v1/options.proto`.

   ```bash
   gk init --var project=<slug> --var proto=true --var go_package_prefix=<module>/gen --var describe_cmd="go run ./cmd/<bin> mcp --describe"
   ```

3. Write the protos under `proto/`. `buf dep update` refuses a module with no `.proto` file, so at least one must exist before the next step.

4. Add googleapis after the managed section of `buf.yaml`, and lock it. `buf dep update` writes `buf.lock`, which the repository commits.

   ```yaml
   # gk:end interfaces
   deps:
     - buf.build/googleapis/googleapis
   ```

   ```bash
   buf dep update
   ```

5. Generate, then tidy, which adds `google.golang.org/genproto` for the googleapis imports, and build. `go tool devtool generate` runs `buf generate` and then measures the MCP footprint (see below); `buf generate` alone does only the first.

   ```bash
   go tool devtool generate
   go mod tidy
   go build ./...
   ```

The managed `buf.gen.yaml` sets `go_package_prefix` on the repository's own protos and leaves Workshop's and googleapis' Go packages alone, which the generated code imports. A `go.work` in a parent directory makes `go tool` resolve against the workspace rather than the repository, and every plugin then fails with `no such tool`; run with `GOWORK=off` there.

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
