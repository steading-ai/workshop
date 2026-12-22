# Requirements

Workshop's requirements, numbered for traceability. A retired requirement keeps its number and is marked retired.

## Repository

- **WR1** Workshop is one Go module, `github.com/steading-ai/workshop`. No package imports a product module, and a dependency heavier than the standard library lives only in the leaf package that needs it.
- **WR2** `go tool devtool prepare-release` writes the next version for a pull request, and `go tool devtool release-local` tags the merged commit and publishes the module to a file-system Go proxy (`docs/releasing.md`). A consumer resolves it with `GOPROXY=file://…` and `GONOSUMDB=github.com/steading-ai/*`.
- **WR3** `hk check --all` runs every check, and Ginkgo and Gomega specs carry the labels `unit` and `integration`. Unit specs cannot reach a container runtime.

## Contract and generation

- **WR4** The shared proto options module uses extension numbers 50800–50899 only. A spec enforces the range.
- **WR5** `protoc-gen-surface` is deterministic and refuses invalid annotations, naming the file, element and reason.
- **WR6** One generated table drives both the CLI and the MCP tools. A handwritten command or tool at a generated path overrides it.
- **WR7** MCP results are compact single-line JSON with bounded output. A footprint check fails when model-visible bytes exceed the configured budgets.
- **WR8** Errors carry a reason with a `next_step`. Untyped errors become `internal` with a fixed message, and the cause goes only to the log. The server codec refuses unknown fields.
- **WR9** Logging never records request or response bodies, idempotency keys or secrets.
- **WR10** Idempotency receipts are scoped to the principal. A replay with the same request hash returns the stored response. A different hash is refused as key-reused.
- **WR11** The Lambda adapter serves an `http.Handler` for API Gateway HTTP API payload v2 and for REST API proxy events, both buffered and STREAM. It is tested against recorded event fixtures.

## Groundskeeper

- **WR12** The engine lives under `groundskeeper/`. It names nothing of Steading and imports no Workshop package outside `groundskeeper/`, enforced by depguard and a spec.
- **WR13** Reconciliation follows the ownership classes managed, managed section, scaffolded, generated, constrained and unmanaged. It never overwrites a file it doesn't own without `--overwrite`, refuses writes that escape the repository, and a second `apply` reports no changes.
- **WR14** The Steading foundation lives under `foundation/` and ships only components Thresh selects. An acceptance spec scaffolds a disposable repository with `gk init`, then passes `gk check` and `hk check --all`.
