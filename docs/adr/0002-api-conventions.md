# ADR 0002: API conventions

Status: accepted

## Context

Workshop will provide the shared protobuf options, the error model, the `protoc-gen-surface` generator (which turns proto services into CLI commands and MCP tools) and an API lint plugin. Each of them depends on a set of conventions: what tools are called, which verbs read, how lists page, how mutations are made idempotent, what counts as destructive, which Google API types to adopt, and where the shared options live.

The first consumer is Thresh's native API, a Connect-RPC API in `proto/thresh/v1` that agents use through generated MCP tools. A tool name or a field name is what a model sees and what an agent's saved prompts and scripts refer to, so a rename after release breaks callers the API owner cannot see.

Each decision below is reasoned from what a later rename would break. `docs/api-conventions.md` is the reference form for authors of proto files. Where a decision depends on a shared option, this ADR fixes the option's name; the options package defines the rest of the options.

## Decisions

### 1. MCP tool names are `verb_noun` in snake case, derived from the method

A tool's name is the method name converted to snake case: `GetBuild` becomes `get_build`, and `ListJobs` becomes `list_jobs`. The generator derives it; nobody writes tool names by hand. The conversion is fixed, because the name is the frozen public surface:

- a word boundary falls before an upper-case letter that follows a lower-case letter or a digit (`GetBuild` → `get_build`);
- in a run of upper-case letters, the boundary falls before the last one when a lower-case letter follows it (`GetCIRun` → `get_ci_run`);
- digits stay with the letters before them (`ListS3Objects` → `list_s3_objects`);
- the result is lower case.

Derived names are at most 48 characters from `[a-z0-9_]`. The MCP specification allows names of 1–128 characters from `[A-Za-z0-9_.-]`, but clients impose tighter limits and prefix tool names with the server's (Claude Code, for one, uses `mcp__<server>__<tool>` within 64 characters), so 48 leaves room for the prefix. Two methods on one server that derive the same name, or a name over 48 characters, are refused at generation time.

**Reason.** The method name is already reviewed, linted and versioned with the API. Deriving from it means one name to choose, not two that drift. Snake case matches what model providers use in their own tool examples, and the verb first makes a tool list scan as actions.

**Rejected.**

- Hand-written tool names in an option: a second naming surface that lint can't keep consistent with the method.
- `noun_verb` (`build_get`): it groups tools by resource, but reads against every MCP and function-calling example models have seen.
- Prefixing the service (`build_service_get_build`): clients already namespace tools by server, and the prefix spends the name budget and model-visible bytes on every call.

**What a rename breaks.** Agent prompts, skills and saved tool allowlists name tools verbatim. Renaming a tool silently drops it from every allowlist that names it.

### 2. Reads are `Get` and `List`; following changes is `Watch`

`Get<Noun>` returns one resource by identifier (AIP-131). `List<Nouns>` returns a page of a collection (AIP-132). `Watch` is Workshop's own verb, not an AIP one: a server-streaming read that follows changes, `Watch<Noun>` for one resource (`WatchBuild`) and `Watch<Nouns>` for a collection (`WatchBuilds`). It is the only streaming verb for reads, and it covers following a log as well as following events.

A `Watch` method is not an MCP tool by default, because an MCP tool call returns one result. A method may opt in, and the generator then exposes a bounded collection: the tool collects messages until a count or time limit and returns them with the last `cursor`, so the agent calls again with `after` to continue. The CLI streams `Watch` methods as they arrive.

**Reason.** AIP verbs are what tooling and models already know, and one verb per shape lets the generator and the lint infer behaviour (read-only, paged, streaming) from the name alone. Bounded collection gives an agent a stream in the only shape a tool call has.

**Rejected.**

- `Describe`, `Show` or `Fetch` as alternatives to `Get`: synonyms split the tool list for no gain.
- `Stream`, `Tail` or `Follow`: `Watch` already covers them, and a second verb would need a second rule.
- Exposing every stream as a tool that waits for the stream to end: a live build's stream may not end for hours, and the call would time out.

**What a rename breaks.** The tool names from decision 1, and every lint rule and generator default keyed on the verb.

### 3. Pagination uses `page_size`, `page_token` and `next_page_token`

A `List` request has `int32 page_size` and `string page_token`. The response has `string next_page_token`, empty on the last page (AIP-158). A `page_size` of zero means the server's default. Page tokens are opaque and valid only with the same filter.

A `page_size` over the maximum is clamped, never refused. The maximum is declared on the `page_size` field with the field option `(steading.surface.v1.field).max_page_size` (`int32`). The server clamps using the declared maximum through a Workshop helper rather than its own constant, so the declaration and the enforcement can't differ. The CLI and MCP runtimes compare the request's `page_size` with the same declaration and tell the caller when a page was clamped. A client calling Connect directly gets no indication beyond the shorter page, and that is accepted.

Stream positions are not page tokens. A `Watch` request resumes with `string after`, holding a cursor the stream returned; empty starts from the beginning. Each streamed message carries `string cursor`.

**Overturned in part.** The draft asked for an indication of clamping. The indication is the declared maximum the runtimes read, not a response field: the runtimes are the only readers that would act on it, and a response field would be one more field every list method has to set correctly.

**Reason.** AIP-158 names are what models and client libraries expect. Separating cursors from page tokens keeps "fetch the next page" and "resume a live stream" from being confused: a page token is valid only with the same filter, and a cursor is a position in an ordered log.

**Rejected.**

- `limit` and `offset`: offset paging is unstable under concurrent writes and can't resume a stream.
- `cursor` for both pages and streams: it invites passing a page token to a stream, which means something different.
- Rejecting an oversized `page_size`: it fails agents that guess a large number, for no safety benefit.

**What a rename breaks.** Every list request a client has written, and the runtimes' generic paging loop, which finds these fields by name.

### 4. The idempotency key is `request_id`

Every mutating request has `string request_id` (AIP-155). A repeat by the same principal with the same `request_id` and the same request, judged by a hash of the request, returns the original response. The same `request_id` with a different request is refused as key-reused (WR10). The key is never logged (WR9).

When a caller omits it, the CLI and MCP runtimes mint a UUIDv4 and send it. The runtime reuses the same value for its own transport retries within that one invocation, and returns it to the caller: the MCP result carries it as `request_id` in its structured content, and the CLI prints it in its JSON output and on stderr in text mode. Minting protects only retries inside the invocation. An agent that calls the tool again after a timeout must pass the returned `request_id` back; without it the second call is a new request and the mutation may run twice.

**Reason.** AIP-155 names it `request_id`, so models fill it correctly unprompted. Minting makes the runtime's own retries safe without the caller's help, and returning the value is what makes a caller-level retry possible at all.

**Rejected.**

- `idempotency_key`: clearer in isolation, but not what AIP clients and models expect.
- An HTTP header: invisible to MCP tools and to anyone reading the proto.
- Requiring callers to supply it: agents often omit it, and refusing the call costs a round trip; minting and returning the key gives the same protection to any caller that passes it back, and the runtime's own retries are protected either way.

**What a rename breaks.** Every client that sets the field, and the runtimes' minting, which finds it by name.

### 5. "Destructive" means the prior state can't be recovered

A mutation is destructive when it destroys state that can't be recovered afterwards: terminating an execution environment, cancelling running work (the work in progress is lost; a rerun starts over), deleting data. A mutation is not destructive when it only adds (retrying a job starts a new attempt and keeps the old one) or when its effect can be reversed to the same state (unblocking a step, pausing a queue). Keeping a record that something was deleted doesn't make the deletion non-destructive.

A method is marked with the method option `(steading.surface.v1.method).destructive` (`bool`). The generator sets the MCP annotations explicitly on every tool, because `destructiveHint` defaults to true when absent:

- `Get`, `List` and `Watch` tools: `readOnlyHint: true`;
- other tools: `readOnlyHint: false` and `destructiveHint` from the option, false unless set.

**Reason.** The definition has to separate the calls worth interrupting a person for from the ones that aren't. "Changes state" would mark nearly every mutation and train people to approve without reading; "destroys what can't be recovered" marks exactly the calls where a confirmation prevents harm.

**Rejected.**

- Every mutation is destructive: confirmation fatigue.
- Only deletes are destructive: cancelling a two-hour build loses the work as surely as a delete.
- Inferring it from the verb: `Cancel` is destructive for a running build and harmless for one that already finished; the author knows which, the name doesn't.

**What a rename breaks.** Not a rename but a reclassification: marking a tool non-destructive later removes a confirmation people relied on.

### 6. Adopt `google.api.field_behavior` and `ErrorInfo`-style errors; keep string IDs and response wrappers

Fields carry `google.api.field_behavior` with `REQUIRED`, `OUTPUT_ONLY` or `IMMUTABLE` where they apply, from the `buf.build/googleapis/googleapis` module.

Errors carry an upper-snake-case reason, a domain and metadata in the shape of `google.rpc.ErrorInfo`, plus a `next_step` telling the caller what to do about it (WR8), in Workshop's shared error detail message.

Resources are named by plain string identifiers such as `build_id`. AIP resource names (`projects/p/builds/b`) and `google.api.resource` patterns are not adopted. `Get` and every other method return a response message that wraps the resource (`GetBuildResponse{build}`) rather than the resource itself, unlike AIP-131.

**Reason.** Field behaviour tells the generator which fields are flags, which are output-only and which to refuse in requests, with an annotation models and linters already understand. Reasons give agents something to branch on instead of parsing messages, and `next_step` tells them what to try. Hierarchical resource names would add parsing to every call and assume a hierarchy Thresh doesn't have: its tenant is the deployment. Response wrappers satisfy buf's `STANDARD` lint, which requires a unique response per method, and leave room to add fields beside the resource without a breaking change.

**Rejected.**

- Workshop's own field-behaviour option: a reinvention with no reader outside Workshop.
- Full AIP resource names: a large surface for a flat model.
- Returning the bare resource from `Get`: fails `STANDARD` lint and can't grow.
- Free-text errors only: agents can't act on them reliably.

**What a rename breaks.** Clients branching on reason strings, and generated flags whose requiredness comes from field behaviour.

### 7. The shared package is `steading.surface.v1`

Workshop's shared options and error detail will live in proto package `steading.surface.v1`, in `proto/steading/surface/v1/`. Its extensions use numbers 50800–50899 only (WR4). The two options this ADR names are:

| Extension | Extends | Number | Message field |
|---|---|---|---|
| `steading.surface.v1.method` | `google.protobuf.MethodOptions` | 50801 | `bool destructive` |
| `steading.surface.v1.field` | `google.protobuf.FieldOptions` | 50802 | `int32 max_page_size` |

**Reason.** The options describe the generated surface (CLI and MCP), not a product, and the organisation prefix keeps them from colliding with other options a consumer imports. The `v1` suffix lets a breaking change ship as `v2` beside it. One extension per descriptor kind, holding a message, lets later options be added as message fields without spending extension numbers.

**Rejected.**

- `workshop.v1`: names the repository rather than the concept, and the repository may outlive the name.
- No version suffix: a breaking change would have nowhere to go.
- One extension per option: each new option would spend an extension number and change every importer's field path.

**What a rename breaks.** Every proto file that imports the options, the extension paths the generator reads, and generated code in every consumer.

## Consequences

- The shared options, the error model, the conventions lint plugin, `protoc-gen-surface` and its CLI and MCP runtimes will implement these names exactly, and the conventions lint will enforce decisions 1 to 4.
- Consumers' buf modules depend on `buf.build/googleapis/googleapis`, fetched once and pinned in `buf.lock`.
