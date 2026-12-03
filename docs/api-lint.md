# API lint

`cmd/buf-plugin-conventions` is a buf check plugin that enforces `docs/api-conventions.md` inside `buf lint`. Each rule below says what it checks, why, and gives a passing and a failing example. A rule's section is the heading that is its ID; a spec fails if a rule has no section here or an upper-case heading names no rule.

## Enabling it

Register the plugin once in `buf.yaml`, run through `go tool`, and add the category `API` to each module's `lint.use`. `API_FIELD_COMMENT` replaces buf's `COMMENT_FIELD`, so a module that uses `COMMENTS` drops that rule:

```yaml
version: v2
modules:
  - path: proto
    lint:
      use: [STANDARD, COMMENTS, API]
      except: [COMMENT_FIELD]
plugins:
  - plugin: ["go", "tool", "buf-plugin-conventions"]
```

`go tool` finds the plugin through the module in the current directory, so run `buf lint` from the repository root, as `hk` does.

Rule IDs are stable, because an exception names them, as `except: [API_NAMING]` or under `ignore_only`. buf requires rule IDs in upper snake case, so the rules are `API_NAMING` and so on rather than `api/naming`.

Every rule but `API_FIELD_COMMENT` skips a method marked `deprecated`, and every method of a service marked `deprecated`.

## API_NAMING

**What it checks.**
- A method's name is a verb and then a noun: at least two words by ADR 0002 decision 1's word rules, starting with an upper-case letter.
- A method named `Get…` or `List…` is unary, and one named `Watch…` streams its responses and only its responses. All three are marked `idempotency_level = NO_SIDE_EFFECTS`.
- A unary method marked `NO_SIDE_EFFECTS` is named `Get…` or `List…`, and a server-streaming one `Watch…`.
- A method the generator makes an MCP tool derives a tool name, the method name in snake case, of at most 48 characters.

**Why.** The generator and the runtimes infer read-only, paged and streaming behaviour from the verb (decision 2), and a tool's name is derived from the method's (decision 1). A read named with a synonym, or a read not marked as one, gets the wrong MCP annotations and a CLI that treats it as a mutation.

Passing:

```proto
// GetThing returns one thing.
rpc GetThing(GetThingRequest) returns (GetThingResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}
// WatchThing follows a thing's changes.
rpc WatchThing(WatchThingRequest) returns (stream WatchThingResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}
```

Failing:

```proto
// DescribeThing returns one thing, with a read verb that isn't Get.
rpc DescribeThing(DescribeThingRequest) returns (DescribeThingResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}
```

## API_PAGINATION_FIELDS

**What it checks.** A method named `List…` has a request with a singular `int32 page_size` and a singular `string page_token`, and a response with a singular `string next_page_token`.

**Why.** The CLI and MCP runtimes page through any list by these names (decision 3), and clamp `page_size` to the `max_page_size` declared on it. A list that names them otherwise can't be paged by a generic caller, and a model that has seen AIP-158 guesses these names.

Passing:

```proto
// ListThingsRequest selects a page.
message ListThingsRequest {
  int32 page_size = 1 [(steading.surface.v1.field).max_page_size = 100];
  string page_token = 2;
}
// ListThingsResponse holds a page.
message ListThingsResponse {
  // names are this page's things.
  repeated string names = 1;
  string next_page_token = 2;
}
```

Failing:

```proto
// ListThingsRequest selects a page, but takes no page_token.
message ListThingsRequest {
  int32 page_size = 1;
}
```

## API_IDEMPOTENCY_KEY

**What it checks.** A method not marked `idempotency_level = NO_SIDE_EFFECTS` has a request with a singular `string request_id`. A method marked `IDEMPOTENT` may instead have a line in its leading comment that starts with `Idempotent by construction:` and says why repeating it can't take effect twice.

**Why.** The runtimes mint a `request_id` when a caller omits one, retry with it, and return it, so a timed-out call can be retried safely (decision 4). A mutation without the field can't be retried safely at all. Some methods are safe to repeat by what they do, such as setting a value, and the comment line records the author's reason where a reviewer reads it.

Passing:

```proto
// CancelThing cancels a thing.
rpc CancelThing(CancelThingRequest) returns (CancelThingResponse);
// SetThingName sets a thing's name.
//
// Idempotent by construction: setting a name twice leaves it set once.
rpc SetThingName(SetThingNameRequest) returns (SetThingNameResponse) {
  option idempotency_level = IDEMPOTENT;
}
// CancelThingRequest names a thing.
message CancelThingRequest {
  // thing_id identifies the thing.
  string thing_id = 1;
  string request_id = 2;
}
```

Failing:

```proto
// CancelThing cancels a thing, but takes no request_id.
rpc CancelThing(CancelThingRequest) returns (CancelThingResponse);
// CancelThingRequest names a thing.
message CancelThingRequest {
  // thing_id identifies the thing.
  string thing_id = 1;
}
```

## API_ANNOTATIONS

**What it checks.**
- A method marked `NO_SIDE_EFFECTS` doesn't set `(steading.surface.v1.method).destructive`.
- A server-streaming method the generator makes an MCP tool sets `stream_bound`. Such a method is one marked `mcp: MCP_EXPOSURE_INCLUDE`; a streaming method is never a tool otherwise.

**Why.** A read can't destroy state, so a read marked destructive is one of the two markings wrong, and the generator refuses it (decision 5). A tool call returns once, so a streaming tool must stop after `stream_bound` messages; without one it could never return (decision 2). The lint reports both in review rather than at generation.

Passing:

```proto
// WatchThing follows a thing, as a bounded MCP tool.
rpc WatchThing(WatchThingRequest) returns (stream WatchThingResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
  option (steading.surface.v1.method) = {mcp: MCP_EXPOSURE_INCLUDE, stream_bound: 100};
}
```

Failing:

```proto
// GetThing is a read marked destructive.
rpc GetThing(GetThingRequest) returns (GetThingResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
  option (steading.surface.v1.method).destructive = true;
}
```

## API_FIELD_COMMENT

**What it checks.** Every field, extension fields included, has a non-empty leading comment, except fields named `request_id`, `page_size`, `page_token` and `next_page_token`, and a map's own key and value. It applies to deprecated fields too.

**Why.** A field's comment becomes the CLI flag's help and the MCP schema's description, which is all a model knows about the field. The four exempt fields mean the same everywhere (decisions 3 and 4), and the runtimes describe them. An extension's comment is what an author reads when setting the option. It replaces buf's `COMMENT_FIELD`, which has no exemptions.

Passing:

```proto
// Thing is a thing.
message Thing {
  // name is the thing's name.
  string name = 1;
  string request_id = 2;
}
```

Failing:

```proto
// Thing is a thing.
message Thing {
  // name is the thing's name.
  string name = 1;
  string colour = 2;
}
```
