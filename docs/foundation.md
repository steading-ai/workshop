# The Steading foundation

The Steading foundation is the set of files every Steading repository shares: tool pins, mise tasks, the hk checks and the landing convention in `AGENTS.md`. It lives in `foundation/` and is written in Groundskeeper's model (`groundskeeper/foundation`), so a repository adopts it with `gk init` and keeps it in line with `gk apply` and `gk check`. It ships only the components Thresh selects (WR14 in `docs/requirements.md`), at Workshop's version.

## Components

| Component | Files | Ownership | Requires |
|---|---|---|---|
| `editor` | `.editorconfig` | scaffolded | |
| `tools` | `.mise/config.toml` | managed | |
| `tasks` | `.mise/tasks/generate`, `check-generated` and `test`; the `tasks` section of `devtool.toml` | managed (tasks), managed section (`devtool.toml`) | `tools` |
| `checks` | `hk.pkl`; `hk.steps.pkl`, `.rumdl.toml` | managed (`hk.pkl`), scaffolded (the others) | `tools`, `tasks` |
| `interfaces` | `buf.gen.yaml`; the `interfaces` sections of `buf.yaml` and `devtool.toml`; `third_party/steading/surface/v1/` | managed (`buf.gen.yaml`, the protos), managed sections | `tools`, `tasks` |
| `agents` | the `agents` section of `AGENTS.md` | managed section | |

- **editor** writes an `.editorconfig` once; after that it belongs to the repository.
- **tools** pins go, buf, golangci-lint, hk and rumdl in `.mise/config.toml`, a file mise reads beside `mise.toml`. `mise.toml` belongs to the repository, for `[env]`, extra tools and anything else; a tool it pins too takes the repository's version, because mise prefers `mise.toml` (<https://mise.jdx.dev/configuration.html>).
- **tasks** adds mise file tasks, each a one-line `go tool devtool <verb>`, and a `devtool.toml` whose `tasks` section only explains the file; the repository adds its own generators outside the sections. The repository requires devtool as a Go tool (see [Installing](#installing)).
- **checks** runs golangci-lint, go vet, rumdl and `go tool devtool check-generated` under `hk check`, adds buf lint when `proto` is `true`, and gates `pre-commit` on the unit specs. It suits a Go module that requires devtool: without devtool, `check-generated` and `test-unit` fail. The repository adds its own steps in `hk.steps.pkl`, under `steps` for `hk check` and `pre_commit` for the hook; a name the foundation's `hk.pkl` already uses is an error. `.rumdl.toml` enforces one paragraph per line, and the repository adds its own excludes there.
- **interfaces** wires a proto-first API, as `docs/api-conventions.md` describes:
  - `buf.gen.yaml` runs `protoc-gen-go`, `protoc-gen-connect-go` and `protoc-gen-surface` through `go tool`, from the buf module in `proto_module_dir` into `gen/`, with buf's managed mode setting `go_package_prefix` on every file but Workshop's own. `go_package_prefix` is therefore the import path of `gen/`.
  - The `interfaces` section of `buf.yaml` is the whole workspace configuration but `deps` and `breaking`, which the repository adds after it: the proto module, linted with `STANDARD`, `COMMENTS` and the conventions plugin's `API` rules (`docs/api-lint.md`), and the `third_party` module holding Workshop's surface options.
  - `third_party/steading/surface/v1/` holds copies of `options.proto` and `error.proto` at Workshop's version, so the repository's protos import `steading/surface/v1/options.proto` and the generated code uses Workshop's Go package for them.
  - The `interfaces` section of `devtool.toml` runs `buf generate` and then `go tool devtool footprint --describe-cmd <describe_cmd>` (`docs/consuming.md`), with a `[footprint]` table of the budget vars, so `check-generated` fails on stale generated code or a stale `interface-footprint.json`, and `generate` and `check-generated` fail once the interface is over budget. Keep the section after any generator of the repository's that shapes the MCP interface. Per-tool `overrides` have no var, because a var holds one string; a repository that needs one raises `footprint_per_tool` instead.
  - The `buf.gen.yaml` and `buf.yaml` live at the repository root, not in `proto_module_dir`: Groundskeeper's paths don't take vars, and buf, hk's buf lint and `go tool` all resolve from the root.
  - The repository requires the five plugins as Go tools, set `proto` to `true` so `checks` lints with buf, and adds a command that prints `mcpserver.Server.Describe()` (see [Installing](#installing)).
- **agents** writes the landing convention (a branch per node named `<project>-<node number>`, small conventional commits, `hk check --all` and the test labels, rebase and fast-forward `main`, never push or add a remote), the `unit` and `integration` label rule and the Markdown rule. Every other section of `AGENTS.md` belongs to the repository, and reconciliation never changes it.

## Vars

| Var | Component | Default | Meaning |
|---|---|---|---|
| `project` | `agents` | required | the skift project slug that names branches, such as `thresh` |
| `go` | `tools` | Workshop's pin | the Go toolchain version |
| `buf` | `tools` | Workshop's pin | the buf version |
| `golangci_lint` | `tools` | Workshop's pin | the golangci-lint version |
| `hk` | `tools` | Workshop's pin | the hk version |
| `rumdl` | `tools` | Workshop's pin | the rumdl version |
| `proto` | `checks` | `false` | `true` when the repository has protobuf under `proto/`, to lint it with buf |
| `proto_module_dir` | `interfaces` | `proto` | the directory of the repository's own protos, a buf module |
| `go_package_prefix` | `interfaces` | required | the Go import path of `gen/`, such as `github.com/steading-ai/thresh/gen` |
| `describe_cmd` | `interfaces` | required | the shell command printing the MCP describe output, such as `go run ./cmd/thresh mcp --describe`; it can't contain `"` or `\` |
| `footprint_total` | `interfaces` | `40000` | the bytes every MCP tool may put in a model's context together |
| `footprint_per_tool` | `interfaces` | `4000` | the bytes one MCP tool may put in a model's context |
| `footprint_instructions` | `interfaces` | `2000` | the bytes of the MCP server's instructions |

The footprint defaults keep an interface near 10k tokens: Steading services measured at 9,891 B and 31,017 B fit, and one at 132,663 B, about 50k tokens, does not (WR7).

The tool defaults are the versions Workshop's own `mise.toml` pins, and a unit spec keeps them in step, so taking a new Workshop release moves a repository to Workshop's tools unless it sets its own.

## Installing

`gk` is `foundation/cmd/gk`. With the file proxy environment from [`docs/consuming.md`](consuming.md) set, a repository pins it through mise:

```bash
mise use go:github.com/steading-ai/workshop/foundation/cmd/gk@vX.Y.Z
gk init --var project=<slug>
go get -tool github.com/steading-ai/workshop/cmd/devtool@vX.Y.Z
```

A repository adopting `interfaces` also requires its plugins as tools, and names the vars it must give:

```bash
gk init --var project=<slug> --var proto=true --var go_package_prefix=<module>/gen --var describe_cmd="go run ./cmd/<bin> mcp --describe"
go get -tool github.com/steading-ai/workshop/cmd/protoc-gen-surface@vX.Y.Z github.com/steading-ai/workshop/cmd/buf-plugin-conventions@vX.Y.Z google.golang.org/protobuf/cmd/protoc-gen-go connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
```

`gk init` writes `groundskeeper.toml` with every component unless `--component` names some, then applies. `interfaces` has required vars, so a repository without protos names the other components with `--component`. `gk version` prints `steading` and the foundation's version. After taking a new Workshop release, run `gk apply`. `gk check` reports drift; a repository that wants it in every `hk check` adds it to `hk.steps.pkl`.
