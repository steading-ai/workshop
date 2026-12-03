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
