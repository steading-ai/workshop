# ADR 0001: The shape of the repository

Status: accepted

## Context

Workshop holds the engineering capabilities that Steading products share: libraries, generators, linters and test utilities. Its first consumer is Thresh, a serverless CI control plane on AWS Lambda and DynamoDB, which needs protobuf contract conventions, a `protoc` plugin that generates CLI commands and MCP tools, the CLI and MCP runtimes, logging and errors, idempotency receipts on DynamoDB, a Lambda adapter and test tooling. It also holds Groundskeeper, the engine that makes a versioned engineering foundation executable with `gk init` and `gk apply`, and Steading's own foundation.

The repository is public on GitHub, and changes land on `main` through pull requests that CI checks (`docs/ci.md`). Consumers resolve it through tags and a file-system Go proxy.

## Decision

1. **One Go module**, `github.com/steading-ai/workshop`. Every capability is a package in it, and one tag versions them all.
2. **Packages are not public API.** Any package may change in any release. A consumer pins a version and moves when it chooses.
3. **No product module is imported.** Workshop serves products; it never depends on one.
4. **Heavier dependencies live only in leaf packages.** A package that needs a dependency beyond the standard library is a leaf that nothing else in Workshop has to import to get unrelated capabilities. The allowlist below is the whole set of third-party modules; `.golangci.yml` enforces it with depguard, and adding a module means amending this ADR first.
5. **`groundskeeper/` is isolated.** The engine names nothing of Steading and imports no Workshop package outside `groundskeeper/`, so it could serve another organisation's foundation. Third-party modules from the allowlist are allowed. Depguard and a spec enforce this (WR12).
6. **Releases are local.** `go tool devtool release-local` tags the version that a pull request landed on `main` (`docs/releasing.md`) and publishes the module to a file-system Go proxy. A consumer sets `GOPROXY=file://…` and `GONOSUMDB=github.com/steading-ai/*`. There is no `replace` and no `go.work` in consumers.

### Dependency allowlist

| Module | Where |
|---|---|
| `connectrpc.com/connect/v2` | RPC runtime, error and logging interceptors |
| `google.golang.org/protobuf` | generated code, codec |
| `google.golang.org/genproto/googleapis/api` | `google.api.field_behavior` |
| `github.com/spf13/cobra` | `cli`, `surface` CLI runtime; `cmd/devtool` |
| `github.com/spf13/pflag` | `cli`, `surface` CLI runtime; `cmd/devtool`; `config`, for its flag layer |
| `github.com/modelcontextprotocol/go-sdk` | `mcpserver`, `surface/surfacemcp` only |
| `github.com/aws/aws-sdk-go-v2` | `idempotency/dynamostore` only |
| `github.com/aws/smithy-go` | `idempotency/dynamostore` only, for typed AWS errors |
| `github.com/aws/aws-lambda-go` | `lambdahttp` only |
| `github.com/onsi/ginkgo/v2` | specs; `foundation/specs`, the conformance specs a consumer runs |
| `github.com/onsi/gomega` | specs; `foundation/specs` |
| `github.com/santhosh-tekuri/jsonschema/v6` | specs only, to validate generated JSON Schemas against the 2020-12 metaschema |
| `golang.org/x/mod` | `devtool` release publishing |
| `github.com/pelletier/go-toml/v2` | Groundskeeper manifest; `devtool.toml` |
| `buf.build/go/bufplugin` | `cmd/buf-plugin-conventions` only: the API conventions lint is a buf check plugin, and this is buf's library for writing one |

A module is added to `go.mod` only when a package first needs it, at its latest stable release (`go get <module>@latest`), and tools in `mise.toml` are likewise pinned to their latest release.

## Alternatives rejected

- **A module per capability.** Each would need its own tags, release node and consumer bump. With one consumer that's coordination cost for no benefit.
- **Groundskeeper as a second module.** Isolation is enforced by depguard and a spec instead. A second module would mean coordinating releases with no second consumer to justify it.
- **Packages as public API with compatibility promises.** There is one consumer, pinned by version; a promise would only slow changes that consumer asks for.
- **Publishing to a remote module proxy.** Releases are local (decision 6).

## Consequences

- Every release tags the whole module, even when only one package changed.
- A consumer that needs a change waits for a release, rather than pointing at a working tree.
- Out of scope, and not to be added: systemd lifecycle, unix or tsnet listeners, a crash monitor, PostgreSQL packages, rpm or OCI packaging, GitHub workflows other than the checks in `docs/ci.md`, Renovate and OPA. Thresh runs on Lambda and DynamoDB.
