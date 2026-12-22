# Workshop

Workshop is the Go module of engineering capabilities that Steading products share: libraries, generators, linters and test utilities. Groundskeeper, the engine that makes a versioned engineering foundation executable with `gk init` and `gk apply`, belongs under `groundskeeper/`, and Steading's own foundation under `foundation/`. Read `docs/requirements.md` for the numbered requirements and `docs/adr/` for the decisions, starting with `docs/adr/0001-repository.md`.

Changes land on `main` through pull requests, which CI checks (`docs/ci.md`). Releases are local: consumers resolve them through tags and a file-system Go proxy (`docs/consuming.md`), and `docs/releasing.md` says how to cut one.

## Landing work

Each unit of work is a skift node, and its number names the branch. Follow these steps exactly:

1. Branch `workshop-<node number>` from a current `main`.
2. Commit small, coherent changes with conventional-commit messages.
3. Run `hk check --all` and the test labels the node names until they pass.
4. Push the branch and open a pull request against `main`. Never push to `main` itself.
5. Merge only once every check on the pull request passes.

Acceptance criteria are commands. A node is done when each of its criteria runs and passes, not when the code looks finished.

## Rules

- **Packages are not public API.** Any package may change in any release (`docs/adr/0001-repository.md`).
- **Dependencies.** Only the standard library, Workshop itself and the allowlist in `docs/adr/0001-repository.md`, and heavier ones only in the leaf package that needs them. `.golangci.yml` enforces this.
- **Groundskeeper isolation.** Nothing under `groundskeeper/` names Steading or imports a Workshop package outside `groundskeeper/` (WR12).
- **Markdown** has one paragraph per line. Don't wrap prose at any column.
- **Tools** come only through mise (`mise.toml`).

## Tests

Specs are Ginkgo and Gomega, and only the generated `*_suite_test.go` files import `testing`. Every spec carries one of these labels:

- `unit`: never reaches a container runtime;
- `integration`: uses emulators started through `testkit`.

Run them with `go run github.com/onsi/ginkgo/v2/ginkgo -r --label-filter=unit` (or `integration`).
