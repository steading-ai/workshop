# API conventions

Rules for authors of proto files whose services Workshop turns into CLI commands and MCP tools. `docs/adr/0002-api-conventions.md` records why each rule was chosen and what renaming would break, and `docs/api-lint.md` describes the `buf lint` rules that enforce them. The shared options named here live in package `steading.surface.v1`, in `proto/steading/surface/v1/options.proto`, whose comments describe each option.

## Naming

- **Methods** are `Get<Noun>` for one resource, `List<Nouns>` for a page of a collection, `Watch<Noun>` or `Watch<Nouns>` for a server-streaming read that follows changes, and an imperative verb for mutations (`CancelBuild`, `RetryJob`).
- **MCP tools** are named by the generator: the method name in snake case, so `GetBuild` is the tool `get_build`, `GetCIRun` is `get_ci_run` and `ListS3Objects` is `list_s3_objects`. Don't name tools by hand. A derived name over 48 characters, or two methods on one server that derive the same name, are refused.
- **Identifiers** are plain strings named for what they identify, such as `build_id`. Don't use hierarchical resource names.
- **Responses** wrap the resource (`GetBuildResponse { Build build = 1; }`) rather than returning it bare.
- **The shared options** are in package `steading.surface.v1` (`proto/steading/surface/v1/`), with extension numbers 50800–50899: `(steading.surface.v1.method)` on methods, `(steading.surface.v1.field)` on fields, `(steading.surface.v1.service)` on services and `(steading.surface.v1.enum_value)` on enum values. Import `steading/surface/v1/options.proto`, and use the generated Go package `github.com/steading-ai/workshop/gen/steading/surface/v1`; never regenerate it.

## Fields

- Mark fields with `google.api.field_behavior`: `REQUIRED` for inputs a call can't do without, `OUTPUT_ONLY` for values only the server sets, `IMMUTABLE` for values fixed at creation. Import `google/api/field_behavior.proto` from `buf.build/googleapis/googleapis`.
- Comment every field. The comment becomes the CLI flag's help text and the MCP schema's description.
- A request that holds its resource as a message, such as `CreateSecretRequest { Secret secret = 1; }`, can give the CLI that message's fields as flags of their own with `(steading.surface.v1.field).flatten = true`, so `--pipeline-slug` and `--key` name a secret as they do on a request that has those fields at top level. Each input field of the message becomes a flag named for the field alone, required when both the message field and it are `REQUIRED`, except on an update whose mask the runtimes derive from that message, which changes only the fields it is given. A subfield `OUTPUT_ONLY` marks, or one marked deprecated, gets no flag, and neither does an `IDENTIFIER` subfield on a `Create` method, since the server sets it then (<https://google.aip.dev/203#identifier>), and a subfield of a message type stays one JSON flag: flattening goes one level deep. `--file` and the MCP tool still take the message nested, and a flag given with `--file` sets its subfield over what the file gave, keeping the message's other fields. Flatten only a singular message field that isn't a well-known type, and only where no other field of the request has a subfield's name: the generator refuses a flag two fields would share, and a flattened subfield whose flag takes a name the CLI keeps for itself, such as `--file` or `--token`. A top-level field with such a name is refused only when the CLI is built, so a product can give its method a command of its own with `surfacecli.Replace`.

## Pagination

- A `List` request has `int32 page_size` and `string page_token`; the response has `string next_page_token`, empty on the last page.
- `page_size` 0 means the server's default. A larger value than the maximum is clamped to the maximum, never refused.
- Declare the maximum on `page_size` with `(steading.surface.v1.field).max_page_size`. The server clamps through Workshop's helper, which reads the same declaration, and the CLI and MCP runtimes use it to tell the caller a page was clamped.
- Page tokens are opaque and valid only with the same filter.

## Streams and resume cursors

- A `Watch` request takes `string after`, a cursor from an earlier stream, and resumes just after it. Empty starts from the beginning.
- Every streamed message carries `string cursor`, its position.
- A cursor is not a page token: never accept one where the other is expected.
- The CLI streams `Watch` methods. They are not MCP tools unless the method opts in; an opted-in tool collects messages up to its `stream_bound`, or until no message arrives for a while, and returns them with the last `cursor`, to pass as `after` on the next call, and with `truncated: true` when more were waiting past the bound.

## Mutations

- Every mutating request has `string request_id`. A repeat by the same principal with the same `request_id` and the same request returns the original response. The same `request_id` with a different request is refused as key-reused. Never log it.
- A method marked `idempotency_level = IDEMPOTENT` may go without `request_id` when repeating it can't take effect twice, such as setting a value. Its comment then carries a line starting `Idempotent by construction:` that says why.
- Callers may omit `request_id`: the CLI and MCP runtimes mint a UUIDv4, reuse it for their own retries within the call, and return it (in the MCP result's structured content, and in the CLI's JSON output or on stderr). An agent retrying after a timeout must pass the returned `request_id` back, or the mutation may run twice.
- An `Update<Resource>` method whose request has a `google.protobuf.FieldMask update_mask` and a `<Resource>` field follows AIP-134. When a caller omits `update_mask`, the CLI and MCP runtimes fill it with the top-level fields of the resource the caller gave, so the update changes only those. A caller who sets a nested message replaces it whole. A deprecated `update_mask` is never filled, since the API no longer reads it.
- A tool whose method takes `request_id` is never annotated `idempotentHint`, even when its `idempotency_level` is `IDEMPOTENT`: a caller repeating a call without the key gets a newly minted one, so the repeat takes effect again.
- Mark a method destructive with `(steading.surface.v1.method).destructive = true` when it destroys state that can't be recovered: terminating an execution environment, cancelling running work, deleting data. A method that only adds (retrying a job keeps the old attempt) or whose effect can be reversed is not destructive.
- The generator sets MCP annotations on every tool: `readOnlyHint: true` for `Get`, `List` and `Watch`; otherwise `readOnlyHint: false` and `destructiveHint` from the option, false unless set.

## Errors

Errors carry an upper-snake-case reason (`BUILD_NOT_FOUND`), the domain of the API that raised it, metadata, and a `next_step` telling the caller what to do, in the shape of `google.rpc.ErrorInfo`, through Workshop's shared error detail. Clients branch on the reason, never on the message.

A service declares its reasons as an enum whose values each set `(steading.surface.v1.enum_value)` with a `next_step` and a `default_code`, as `steading.surface.v1.CommonReason` does, and its specs check that with `rpcerror.RequireComplete`. Handlers return `rpcerror.New(reason, message, ...)`. Any error that isn't a `*connect.Error` reaches the caller only as `internal` with the message `internal error`; a `*connect.Error`'s message reaches the caller as written, so handlers build one only with `rpcerror.New`. A released message is never reworded.

## Example

One service showing a `Get`, a paged `List`, a mutation with `request_id` and a `Watch` with a resume cursor. It uses only `google.api.field_behavior`, so it lints without importing `steading.surface.v1`; the comments say where the shared options go.

```proto
syntax = "proto3";

package example.v1;

import "google/api/field_behavior.proto";

// BuildService runs and inspects builds.
service BuildService {
  // GetBuild returns one build. Tool: get_build.
  rpc GetBuild(GetBuildRequest) returns (GetBuildResponse);
  // ListBuilds returns builds, newest first, one page at a time. Tool: list_builds.
  rpc ListBuilds(ListBuildsRequest) returns (ListBuildsResponse);
  // CancelBuild cancels a build and its running jobs. Tool: cancel_build.
  // Destructive, because running work is lost: set (steading.surface.v1.method).destructive = true.
  rpc CancelBuild(CancelBuildRequest) returns (CancelBuildResponse);
  // WatchBuild streams a build's events as they happen. Not an MCP tool unless it opts in.
  rpc WatchBuild(WatchBuildRequest) returns (stream WatchBuildResponse);
}

// Build is one run of a pipeline.
message Build {
  // build_id identifies the build.
  string build_id = 1 [(google.api.field_behavior) = OUTPUT_ONLY];
  // pipeline_slug names the pipeline the build runs.
  string pipeline_slug = 2 [(google.api.field_behavior) = IMMUTABLE];
  // state is the build's current state, such as "running".
  string state = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
}

// GetBuildRequest names the build to return.
message GetBuildRequest {
  // build_id identifies the build.
  string build_id = 1 [(google.api.field_behavior) = REQUIRED];
}

// GetBuildResponse holds the build.
message GetBuildResponse {
  // build is the requested build.
  Build build = 1;
}

// ListBuildsRequest selects a page of builds.
message ListBuildsRequest {
  // pipeline_slug, when set, keeps only that pipeline's builds.
  string pipeline_slug = 1;
  // page_size is the most builds to return; 0 means the default, and larger than the maximum is clamped.
  // Declare the maximum with (steading.surface.v1.field).max_page_size.
  int32 page_size = 2;
  // page_token is a next_page_token from an earlier call with the same filter.
  string page_token = 3;
}

// ListBuildsResponse holds one page of builds.
message ListBuildsResponse {
  // builds is this page, newest first.
  repeated Build builds = 1;
  // next_page_token fetches the next page; empty on the last page.
  string next_page_token = 2;
}

// CancelBuildRequest names the build to cancel.
message CancelBuildRequest {
  // build_id identifies the build.
  string build_id = 1 [(google.api.field_behavior) = REQUIRED];
  // request_id makes the call idempotent; the runtimes mint one when omitted.
  string request_id = 2;
}

// CancelBuildResponse holds the build as cancellation left it.
message CancelBuildResponse {
  // build is the build, in state "canceling" or "canceled".
  Build build = 1;
}

// WatchBuildRequest names the build to follow and where to resume.
message WatchBuildRequest {
  // build_id identifies the build.
  string build_id = 1 [(google.api.field_behavior) = REQUIRED];
  // after resumes just after this cursor; empty starts from the build's first event.
  string after = 2;
}

// WatchBuildResponse is one event in a build's history.
message WatchBuildResponse {
  // cursor is this event's position; pass it as after to resume.
  string cursor = 1;
  // build is the build as of this event.
  Build build = 2;
}
```
