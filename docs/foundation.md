# The Steading foundation

The Steading foundation is the set of files every Steading repository shares: tool pins, mise tasks, the hk checks and the landing convention in `AGENTS.md`. It lives in `foundation/` and is written in Groundskeeper's model (`groundskeeper/foundation`), so a repository adopts it with `gk init` and keeps it in line with `gk apply` and `gk check`. It ships only the components Thresh selects (WR14 in `docs/requirements.md`), at Workshop's version.

## Components

| Component | Files | Ownership | Requires |
|---|---|---|---|
| `editor` | `.editorconfig` | scaffolded | |
| `tools` | `.mise/config.toml` | managed | |
| `tasks` | `.mise/tasks/generate`, `check-generated` and `test`; `devtool.toml` | managed (tasks), scaffolded (`devtool.toml`) | `tools` |
| `checks` | `hk.pkl`; `hk.steps.pkl`, `.rumdl.toml` | managed (`hk.pkl`), scaffolded (the others) | `tools`, `tasks` |
| `agents` | the `agents` section of `AGENTS.md` | managed section | |

- **editor** writes an `.editorconfig` once; after that it belongs to the repository.
- **tools** pins go, buf, golangci-lint, hk and rumdl in `.mise/config.toml`, a file mise reads beside `mise.toml`. `mise.toml` belongs to the repository, for `[env]`, extra tools and anything else; a tool it pins too takes the repository's version, because mise prefers `mise.toml` (<https://mise.jdx.dev/configuration.html>).
- **tasks** adds mise file tasks, each a one-line `go tool devtool <verb>`, and an empty `devtool.toml` for the repository's generators. The repository requires devtool as a Go tool (see [Installing](#installing)).
- **checks** runs golangci-lint, go vet, rumdl and `go tool devtool check-generated` under `hk check`, adds buf lint when `proto` is `true`, and gates `pre-commit` on the unit specs. It suits a Go module that requires devtool: without devtool, `check-generated` and `test-unit` fail. The repository adds its own steps in `hk.steps.pkl`, under `steps` for `hk check` and `pre_commit` for the hook; a name the foundation's `hk.pkl` already uses is an error. `.rumdl.toml` enforces one paragraph per line, and the repository adds its own excludes there.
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

The tool defaults are the versions Workshop's own `mise.toml` pins, and a unit spec keeps them in step, so taking a new Workshop release moves a repository to Workshop's tools unless it sets its own.

## Installing

`gk` is `foundation/cmd/gk`. With the file proxy environment from [`docs/consuming.md`](consuming.md) set, a repository pins it through mise:

```bash
mise use go:github.com/steading-ai/workshop/foundation/cmd/gk@vX.Y.Z
gk init --var project=<slug>
go get -tool github.com/steading-ai/workshop/cmd/devtool@vX.Y.Z
```

`gk init` writes `groundskeeper.toml` with every component unless `--component` names some, then applies. `gk version` prints `steading` and the foundation's version. After taking a new Workshop release, run `gk apply`. `gk check` reports drift; a repository that wants it in every `hk check` adds it to `hk.steps.pkl`.
