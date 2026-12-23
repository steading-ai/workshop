# The Steading foundation

The Steading foundation is the set of files every Steading repository shares: tool pins, mise tasks, the hk checks and the landing convention in `AGENTS.md`. It lives in `foundation/` and is written in Groundskeeper's model (`groundskeeper/foundation`), so a repository adopts it with `gk init` and keeps it in line with `gk apply` and `gk check`. It ships only the components Thresh selects (WR14 in `docs/requirements.md`), at Workshop's version.

## Components

| Component | Files | Ownership | Requires |
|---|---|---|---|
| `editor` | `.editorconfig` | scaffolded | |
| `tools` | `.mise/config.toml`, `.mise/mise.lock` | managed | |
| `tasks` | `.mise/tasks/generate`, `check-generated` and `test`; the `tasks` section of `devtool.toml` | managed (tasks), managed section (`devtool.toml`) | `tools` |
| `checks` | `hk.pkl`; `hk.steps.pkl`, `.rumdl.toml` | managed (`hk.pkl`), scaffolded (the others) | `tools`, `tasks` |
| `lint` | `.golangci.base.yml`; `.golangci.yml` | managed (`.golangci.base.yml`), scaffolded (`.golangci.yml`) | `checks` |
| `specs` | `internal/conformance/conformance_suite_test.go` and `conformance_test.go` | scaffolded | |
| `interfaces` | `buf.gen.yaml`; the `interfaces` sections of `buf.yaml` and `devtool.toml`; `third_party/steading/surface/v1/` | managed (`buf.gen.yaml`, the protos), managed sections | `tools`, `tasks` |
| `agents` | the `agents` section of `AGENTS.md` | managed section | |

- **editor** writes an `.editorconfig` once; after that it belongs to the repository.
- **tools** pins go, buf, golangci-lint, hk and rumdl in `.mise/config.toml`, a file mise reads beside `mise.toml`, and locks them in `.mise/mise.lock`, since mise locks a tool in the lockfile beside the file that pins it (<https://mise.jdx.dev/dev-tools/mise-lock.html>). The lock's entries are the ones Workshop's own `mise.lock` holds, which `mise lock` verified (checksums and, where a tool publishes them, attestations), and a devtool generator keeps the two in step. A tool whose var names another version has no entry, so `MISE_LOCKED=1 mise install` refuses it until the repository pins and locks it in `mise.toml`. The lock starts with the header mise writes, so a `mise use` that re-saves it changes nothing; `mise lock --upgrade` or another mise lock format would, and `gk check` reports that drift. `.mise/config.toml` sets `min_version` to the mise Workshop locked with, since an older mise can't read the lock. `mise.toml` belongs to the repository, for `[env]`, extra tools and anything else; a tool it pins too takes the repository's version, because mise prefers `mise.toml` (<https://mise.jdx.dev/configuration.html>).
- **tasks** adds mise file tasks, each a one-line `go tool devtool <verb>`, and a `devtool.toml` whose `tasks` section only explains the file; the repository adds its own generators outside the sections. `go tool devtool test --label <label>` takes `unit` and `integration`, and any label a `[test]` table outside the sections adds, such as `labels = ["e2e", "load"]`; only `unit` specs run with an unreachable `DOCKER_HOST`. The repository requires devtool as a Go tool (see [Installing](#installing)).
- **checks** runs golangci-lint, go vet, rumdl and `go tool devtool check-generated` under `hk check`, adds buf lint when `proto` is `true`, and gates `pre-commit` on the unit specs, which wait for every check, the steps the repository adds under `steps` among them. hk waits for a step by name, so a `Config.Group` under `steps` doesn't gate them: add its members as plain steps to have them do so. Steps under `pre_commit` run beside the unit specs. It suits a Go module that requires devtool: without devtool, `check-generated` and `test-unit` fail. The repository adds its own steps in `hk.steps.pkl`, under `steps` for `hk check` and `pre_commit` for the hook; a name the foundation's `hk.pkl` already uses is an error. `.rumdl.toml` enforces one paragraph per line, and the repository adds its own excludes there.
- **lint** gives golangci-lint a managed base, `.golangci.base.yml`, holding the standard linters with gocritic, misspell, revive, unconvert and unparam, gofmt and goimports, and two depguard rules:
  - `no-testing-package` refuses `testing` in a spec file, except a `*_suite_test.go` bootstrap and a `fuzz_test.go`, since a fuzz target can only be written with `testing`.
  - `store-boundary`, when `store_package` is set, refuses each of `store_sdk_imports` and its subpackages everywhere but `store_dir` and the globs in `store_sdk_also`, such as the adapters or local stand-ins an architecture also lets call the database.

  golangci-lint 2.15 has no way for one configuration to extend another: its reference configuration (`.golangci.reference.yml` at v2.15.0) has no such key, and a run reads one file. So `checks`' golangci-lint step runs twice, with `.golangci.base.yml` and then with the repository's own `.golangci.yml`, which `lint` scaffolds with no linters and gofmt alone, since golangci-lint refuses a configuration enabling nothing. The repository adds there only what the base lacks, such as its own depguard rules; a rule it repeats runs twice. Without `.golangci.base.yml`, the step runs once, as the repository's configuration says. hk runs the step in the directory of `go.mod`, so the base belongs there: a repository whose module isn't at its root gets only the second pass. An editor running golangci-lint reads `.golangci.yml` alone, so it shows only the repository's own rules. Keep `store_dir` the directory of `store_package`: the rule matches files by `store_dir` and names `store_package` in its message.
- **specs** scaffolds a conformance suite under `internal/conformance` that runs Workshop's `foundation/specs` as the repository's own `unit` specs:
  - `RequireSpecNames` refuses an `It` or `Specify` text that isn't a sentence of more than one word, any spec text named like a go test function, such as `TestFoo`, and two specs in one file with the same full text. An `Entry` labels a row of its table, so one word is enough there.
  - `RequireParallelSafe` refuses a fixed local TCP port passed straight to a listen, dial or serve call, or given as an `Addr`, and fails any spec of the suite that calls it that writes into the suite's directory or changes the working directory. The write guard covers only that suite, so each suite whose specs write files calls it too.
  - `RequireDocLinks` refuses a relative link, inline or by reference and outside code, under `docs_dir` whose file doesn't exist; it checks files, not fragments.

  Each takes the decorators of the spec it registers, such as `Label("unit")`, and `foundation/specs` has `Check` functions for the checks alone. The repository requires Ginkgo as a Go tool, since `go tool devtool test` runs it.
- **interfaces** wires a proto-first API, as `docs/api-conventions.md` describes:
  - `buf.gen.yaml` runs `protoc-gen-go`, `protoc-gen-connect-go` and `protoc-gen-surface` through `go tool`, from the buf module in `proto_module_dir` into `gen/`, with buf's managed mode setting `go_package_prefix` on every file but Workshop's and googleapis', whose Go packages the generated code imports. `go_package_prefix` is therefore the import path of `gen/`.
  - The `interfaces` section of `buf.yaml` is the whole workspace configuration but `deps` and `breaking`, which the repository adds after it: the proto module, linted with `STANDARD`, `COMMENTS` and the conventions plugin's `API` rules (`docs/api-lint.md`), and the `third_party` module holding Workshop's surface options.
  - `third_party/steading/surface/v1/` holds copies of `options.proto` and `error.proto` at Workshop's version, so the repository's protos import `steading/surface/v1/options.proto` and the generated code uses Workshop's Go package for them.
  - The `interfaces` section of `devtool.toml` runs `buf generate` and then `go tool devtool footprint --describe-cmd <describe_cmd>` (`docs/consuming.md`), with a `[footprint]` table of the budget vars, so `check-generated` fails on stale generated code or a stale `interface-footprint.json`, and `generate` and `check-generated` fail once the interface is over budget. Keep the section after any generator of the repository's that shapes the MCP interface. Per-tool `overrides` have no var, because a var holds one string; a repository that needs one raises `footprint_per_tool` instead.
  - The `buf.gen.yaml` and `buf.yaml` live at the repository root, not in `proto_module_dir`: Groundskeeper's paths don't take vars, and buf, hk's buf lint and `go tool` all resolve from the root.
  - The repository requires the five plugins as Go tools, set `proto` to `true` so `checks` lints with buf, and adds a command that prints `mcpserver.Server.Describe()` (see [Installing](#installing)).
- **agents** writes the landing convention (a branch per node named `<project>-<node number>`, small conventional commits, `hk check --all` and the test labels, rebase and fast-forward `main`, then push `main` to `origin`), the Markdown rule, and the `unit` and `integration` labels, which a repository may add to in its own sections. Every other section of `AGENTS.md` belongs to the repository, and reconciliation never changes it.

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
| `store_package` | `lint` | empty | the import path of the only package that may use the database SDK, such as `github.com/steading-ai/thresh/internal/store`; empty turns `store-boundary` off |
| `store_dir` | `lint` | `internal/store` | `store_package`'s directory, relative to `go.mod`'s, which depguard matches files by |
| `store_sdk_imports` | `lint` | `github.com/aws/aws-sdk-go-v2/service/dynamodb` | the comma-separated import paths, each with its subpackages, that only `store_package` may use |
| `store_sdk_also` | `lint` | empty | comma-separated file globs, relative to `go.mod`'s directory, such as `internal/adapters/**` or `internal/store/integration/*_test.go`, where `store_sdk_imports` are allowed too; no segment may start with `.` |
| `docs_dir` | `specs` | `docs` | the directory whose Markdown links `RequireDocLinks` checks |
| `proto_module_dir` | `interfaces` | `proto` | the directory of the repository's own protos, a buf module |
| `go_package_prefix` | `interfaces` | required | the Go import path of `gen/`, such as `github.com/steading-ai/thresh/gen` |
| `describe_cmd` | `interfaces` | required | the shell command printing the MCP describe output, such as `go run ./cmd/thresh mcp --describe`; it can't contain `"` or `\` |
| `footprint_total` | `interfaces` | `40000` | the bytes every MCP tool may put in a model's context together |
| `footprint_per_tool` | `interfaces` | `4000` | the bytes one MCP tool may put in a model's context |
| `footprint_instructions` | `interfaces` | `2000` | the bytes of the MCP server's instructions |

The footprint defaults keep an interface near 10k tokens: Steading services measured at 9,891 B and 31,017 B fit, and one at 132,663 B, about 50k tokens, does not (WR7).

The tool defaults are the versions Workshop's own `mise.toml` pins, and a unit spec keeps them in step, so taking a new Workshop release moves a repository to Workshop's tools unless it sets its own.

## Installing

`gk` is `foundation/cmd/gk`. With the file proxy environment from [`docs/consuming.md`](consuming.md) set, a repository pins it through mise. A repository without protos adopts every component but `interfaces`:

```bash
mise use go:github.com/steading-ai/workshop/foundation/cmd/gk@vX.Y.Z
gk init --var project=<slug> --component editor --component tools --component tasks --component checks --component lint --component specs --component agents
go get -tool github.com/steading-ai/workshop/cmd/devtool@vX.Y.Z
```

A bare `gk init --var project=<slug>` refuses with status 2, because `interfaces` requires vars: its error names each missing var, and its `next_step` gives the vars to add or the `gk init` command that adopts only the components needing none. It refuses rather than adopting fewer components, so a repository that meant to adopt `interfaces` doesn't silently go without it.

A repository adopting `interfaces` also requires its plugins as tools, and names the vars it must give:

```bash
gk init --var project=<slug> --var proto=true --var go_package_prefix=<module>/gen --var describe_cmd="go run ./cmd/<bin> mcp --describe"
go get -tool github.com/steading-ai/workshop/cmd/protoc-gen-surface@vX.Y.Z github.com/steading-ai/workshop/cmd/buf-plugin-conventions@vX.Y.Z google.golang.org/protobuf/cmd/protoc-gen-go connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
```

`gk init` writes `groundskeeper.toml` with every component unless `--component` names some, then applies. `gk plan` and `gk apply` print one JSON line per change, or `{"changes":0}` when nothing changes; `-o text` prints the changes, or `no changes`. `gk version` prints `steading` and the foundation's version. After taking a new Workshop release, run `gk apply`. `gk check` reports drift; a repository that wants it in every `hk check` adds it to `hk.steps.pkl`.
