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
go get github.com/steading-ai/workshop@v0.3.0
```

`@latest` resolves the highest version in the proxy's `list`. Upgrade the same way; never point `go.mod` at a working tree.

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
