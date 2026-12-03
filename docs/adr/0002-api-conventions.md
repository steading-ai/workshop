# ADR 0002: API conventions

Status: accepted

## Context

Workshop provides the shared protobuf options, the error model, the `protoc-gen-surface` generator (which turns proto services into CLI commands and MCP tools) and an API lint plugin. Each of them depends on a set of conventions: what tools are called, which verbs read, how lists page, how mutations are made idempotent, what counts as destructive, which Google API types to adopt, and where the shared options live.

The first consumer is Thresh's native API, a Connect-RPC API in `proto/thresh/v1` that agents use through generated MCP tools. A tool name or a field name is what a model sees and what an agent's saved prompts and scripts refer to, so a rename after release breaks callers the API owner cannot see.

Each decision below is reasoned from what a later rename would break. `docs/api-conventions.md` is the reference form for authors of proto files.

## Decisions

### 1. MCP tool names are `verb_noun` in snake case, derived from the procedure

A tool's name is the snake-case form of its RPC method name: `GetBuild` becomes `get_build`, and `ListJobs` becomes `list_jobs`. The generator derives it; nobody writes tool names by hand. Two RPCs exposed by the same server that would derive the same tool name are refused at generation time. Names stay within the MCP limit of 64 characters from `[a-z0-9_]`.

**Reason.** The RPC name is already reviewed, linted and versioned with the API. Deriving from it means one name to choose, not two that drift. Snake case matches what model providers use in their own tool examples, and the verb first makes a tool list scan as actions.

**Rejected.**

- Hand-written tool names in an option: a second naming surface that lint can't keep consistent with the RPC.
- `noun_verb` (`build_get`): it groups tools by resource, but reads against every MCP and function-calling example models have seen.
- Prefixing the service (`build_service_get_build`): MCP clients already namespace tools by server, and the prefix costs model-visible bytes on every call.

**What a rename breaks.** Agent prompts, skills and saved tool allowlists name tools verbatim. Renaming a tool silently drops it from every allowlist that names it.

### 2. Reads are `Get` for one resource and `List` for collections; streams are `Watch`

`Get<Noun>` returns one resource by identifier. `List<Nouns>` returns a page of a collection. A server-streaming read that follows changes is `Watch<Noun>`, and it is the only streaming verb for reads.

**Reason.** These are the AIP-131, AIP-132 verbs, so tooling and models already know them, and one verb per shape lets the generator and the lint infer behaviour (read-only, paged, streaming) from the name alone.

**Rejected.**

- `Describe`, `Show` or `Fetch` as alternatives to `Get`: synonyms split the tool list for no gain.
- `Stream`, `Tail` or `Follow` for streams: `Watch` already covers following a log as well as following events, and a second verb would need a second rule.

**What a rename breaks.** The tool names from decision 1, and every lint rule and generator default keyed on the verb.

### 3. Pagination uses `page_size`, `page_token` and `next_page_token`

A `List` request has `int32 page_size` and `string page_token`. The response has `string next_page_token`, empty on the last page (AIP-158). A `page_size` of zero means the server's default. A `page_size` over the maximum is clamped to the maximum, and the maximum is declared on the field with a Workshop option, so the CLI and MCP runtimes can tell the caller the page was clamped. Page tokens are opaque.

Stream positions are not page tokens. A `Watch` request resumes with a field named `after`, holding a cursor the stream returned, and each streamed message carries its own `cursor`.

**Overturned in part.** The draft asked for an indication of clamping. The indication is a declared maximum the runtimes read, not a response field: a field on every list response would cost every caller bytes to report a condition only the runtimes need to explain.

**Reason.** AIP-158 names are what models and client libraries expect. Separating cursors from page tokens keeps "fetch the next page" and "resume a live stream" from being confused: a page token is valid only with the same filter, and a cursor is a position in an ordered log.

**Rejected.**

- `limit` and `offset`: offset paging is unstable under concurrent writes and can't resume a stream.
- `cursor` for both pages and streams: it invites passing a page token to a stream, which has a different meaning.
- Rejecting an oversized `page_size` with an error: it fails agents that guess a large number, for no safety benefit.

**What a rename breaks.** Every list request a client has written, and the runtimes' generic paging loop, which finds these fields by name.

### 4. The idempotency key is `request_id`

Every mutating request has `string request_id` (AIP-155). A repeat with the same `request_id` and the same request returns the original response; the same `request_id` with a different request is refused as key-reused. When a caller omits it, the CLI and MCP runtimes mint a UUIDv4, send it, and return it to the caller with the result, so a retry can reuse it.

**Reason.** AIP-155 names it `request_id`, so models fill it correctly unprompted. Minting in the runtimes means every call through them is retry-safe even when the caller didn't think about retries, and returning the minted value makes the retry possible.

**Rejected.**

- `idempotency_key`: clearer in isolation, but not what AIP clients and models expect.
- An HTTP header: invisible to MCP tools and to anyone reading the proto.
- Requiring callers to supply it: agents omit it, and a failed mutation then can't be retried safely.

**What a rename breaks.** Stored retry logic and the idempotency receipts already recorded under the old field, which a renamed field would never match.

### 5. "Destructive" means irreversible loss of data or of running work

A mutation is destructive when its effect can't be undone or replayed: terminating an execution environment, cancelling a running build, deleting data. A mutation whose effect can be reversed (unblocking a step, pausing a queue) or replayed (retrying a job, which starts a new attempt and keeps the old one) is not destructive, even if it changes state. Keeping history of a deleted thing doesn't make the deletion non-destructive if the thing itself can't be restored.

The generator maps this to the MCP `destructiveHint` annotation, and MCP clients use it to ask a person before calling.

**Reason.** The definition has to separate the calls worth interrupting a person for from the ones that aren't. "Changes state" would mark nearly every mutation and train people to approve without reading; "loses something that can't be recovered" marks exactly the calls where a confirmation prevents harm.

**Rejected.**

- Every mutation is destructive: confirmation fatigue.
- Only deletes are destructive: cancelling a two-hour build loses the work as surely as a delete.

**What a rename breaks.** Not a rename but a reclassification: marking a tool non-destructive later removes a confirmation people relied on.

### 6. Adopt `google.api.field_behavior` and `ErrorInfo`-style reasons; keep string IDs

Fields carry `google.api.field_behavior` with `REQUIRED`, `OUTPUT_ONLY` or `IMMUTABLE` where they apply, from the `buf.build/googleapis/googleapis` module. Errors carry a machine-readable reason in upper snake case, a domain and metadata, in the shape of `google.rpc.ErrorInfo`, through Workshop's shared error detail. Resources are named by plain string identifiers such as `build_id`; AIP resource names (`projects/p/builds/b`) and `google.api.resource` patterns are not adopted.

**Reason.** Field behaviour tells the generator which fields are flags, which are output-only and which to refuse in requests, with an annotation models and linters already understand. Reasons give agents something to branch on instead of parsing messages. Hierarchical resource names would add parsing to every call and assume a resource hierarchy Thresh doesn't have: its tenant is the deployment.

**Rejected.**

- Workshop's own field-behaviour option: a reinvention with no reader outside Workshop.
- Full AIP resource names: a large surface for a flat model.
- Free-text errors only: agents can't act on them reliably.

**What a rename breaks.** Clients branching on reason strings, and generated flags whose requiredness comes from field behaviour.

### 7. The shared package is `steading.surface.v1`

Workshop's shared options and error detail live in proto package `steading.surface.v1`, in `proto/steading/surface/v1/`, with Go code generated into `gen/steading/surface/v1`. Extension numbers come from 50800–50899 only (WR4).

**Reason.** The options describe the generated surface (CLI and MCP), not a product, and the organisation prefix keeps them from colliding with any other options a consumer imports. The `v1` suffix lets a breaking change ship as `v2` beside it.

**Rejected.**

- `workshop.v1`: names the repository rather than the concept, and the repository may outlive the name.
- No version suffix: a breaking change would have nowhere to go.

**What a rename breaks.** Every proto file that imports the options, the extension field paths the generator reads, and generated code in every consumer.

## Consequences

- The shared options, the error model, the conventions lint plugin, `protoc-gen-surface` and its CLI and MCP runtimes implement these names exactly, and the conventions lint enforces decisions 1 to 4.
- Consumers' buf modules depend on `buf.build/googleapis/googleapis`, fetched once and pinned in `buf.lock`.
