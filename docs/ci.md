# CI

Two workflows check every pull request and every push to `main`. Neither has a path filter, so each reports on every pull request.

[check.yml](../.github/workflows/check.yml) has one job, `check`. It runs what a developer runs, with the tools `mise.toml` pins:

- `go mod tidy -diff`, which fails when `go.mod` or `go.sum` isn't tidy;
- `hk check --all`, every lint step in `hk.pkl`;
- `go tool devtool check-generated`, which fails when a file a generator in `devtool.toml` writes is stale;
- `go tool devtool test --label unit`, with no reachable container runtime;
- `go tool devtool test --label integration`, with emulators on the runner's Docker.

[actions-lock.yml](../.github/workflows/actions-lock.yml) has one job, `verify`. `gh actions-lock --verify` fails when [actions.lock](../.github/workflows/actions.lock), which pins the commit behind every action the workflows use, no longer matches them or pins a commit that no longer verifies upstream. `gh actions-lock` rewrites it.

## What the specs need

Some specs resolve modules offline, from the module cache alone. `go mod tidy -diff` downloads every module they need, so run it once on a new machine. CI starts from an empty module cache, so a spec that needs any other module fails there.

The foundation's acceptance spec adopts the foundation with the latest released devtool, which it takes from the file proxy (`docs/consuming.md`). CI downloads that release from its tag on GitHub into a proxy of its own. To run the spec on a machine that holds no release, do the same:

```bash
GOMODCACHE=/tmp/workshop-release GOPROXY=direct GONOSUMDB="github.com/steading-ai/*" go mod download github.com/steading-ai/workshop@latest
STEADING_GOPROXY_DIR=/tmp/workshop-release/cache/download go tool devtool test --label integration
```

An integration spec fails, rather than skips, when no container runtime answers. One spec skips in every run: the one in `testkit/internal/failing`, which fails on purpose and which testkit's own specs run in a subprocess.

## Runners

`check` runs on a [Blacksmith](https://docs.blacksmith.sh) runner with 8 vCPUs, with [sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks) for the mise tools and golangci-lint's cache. `verify` runs on GitHub's own.
