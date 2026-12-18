// Package surface holds the tables protoc-gen-surface generates: for each
// service, the CLI commands and MCP tools its methods become (WR6 in
// docs/requirements.md). The CLI and MCP runtimes read a Table; nothing in
// this package depends on either.
//
// docs/adr/0002-api-conventions.md decides the names and markings a table
// carries, and docs/api-conventions.md is the reference for proto authors.
package surface

import (
	"io/fs"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
)

// Table is one service's surface.
type Table struct {
	// Service is the service's full proto name, such as
	// example.v1.ThingService.
	Service string
	// MCPInstructions is what the MCP server tells a client on connecting.
	MCPInstructions string
	// MCPMode says which methods are tools; Method.Tool records the result.
	MCPMode MCPMode
	// Methods are the service's methods in declaration order.
	Methods []Method
	// Schemas holds the JSON Schemas Method and Tool name by path.
	Schemas fs.FS
}

// MCPMode says which of a service's methods become MCP tools.
type MCPMode string

// The modes of steading.surface.v1.McpMode.
const (
	// MCPModeAll makes every unary method a tool unless it opts out.
	MCPModeAll MCPMode = "all"
	// MCPModeOptIn makes only the methods that opt in tools.
	MCPModeOptIn MCPMode = "opt_in"
)

// StreamKind is how a method streams.
type StreamKind string

// The kinds of method.
const (
	Unary        StreamKind = "unary"
	ServerStream StreamKind = "server_stream"
	ClientStream StreamKind = "client_stream"
	BidiStream   StreamKind = "bidi_stream"
)

// Method is one method's CLI command and, when it has one, MCP tool.
type Method struct {
	// Name is the method's name, such as GetThing.
	Name string
	// Procedure is the Connect procedure, such as
	// /example.v1.ThingService/GetThing.
	Procedure string
	// Request and Response are the full names of the method's messages.
	Request, Response string
	// NewRequest and NewResponse return empty messages of those types.
	NewRequest, NewResponse func() proto.Message
	Stream                  StreamKind
	// Summary is the first sentence of the method's comment, and
	// Description the whole comment.
	Summary, Description string

	// Commands are the CLI command paths that run the method, such as
	// "things list", each words separated by single spaces.
	Commands []string
	// Positionals name the request fields given as positional arguments,
	// in order.
	Positionals []string
	// Flags are the request's other input fields.
	Flags []Flag

	// ReadOnly is idempotency_level NO_SIDE_EFFECTS.
	ReadOnly bool
	// Idempotent is idempotency_level IDEMPOTENT or NO_SIDE_EFFECTS.
	Idempotent bool
	// Destructive is the method option destructive: the call destroys
	// state that can't be recovered.
	Destructive bool
	// StreamBound is the most messages one tool call of a server-streaming
	// method collects; 0 for other methods.
	StreamBound uint32
	// RequestIDField names the request's idempotency key field,
	// request_id, or is empty when the request has none.
	RequestIDField string
	// PageSize describes the request's page_size field, or is nil.
	PageSize *PageSize
	// UpdateMask describes the request's update_mask when a runtime may
	// derive it from the fields a caller supplies, or is nil.
	UpdateMask *UpdateMask

	// RequestSchema is the path in Table.Schemas of the request's JSON
	// Schema.
	RequestSchema string
	// Tool is the method's MCP tool, or nil when it isn't one.
	Tool *Tool
}

// PageSize describes a List request's page_size field.
type PageSize struct {
	Field string
	// Max is the declared max_page_size; 0 declares no maximum.
	Max int32
}

// UpdateMask describes an Update method's field mask, in the shape of
// AIP-134 (https://google.aip.dev/134): an Update<Resource> method whose
// request has a google.protobuf.FieldMask update_mask that isn't deprecated
// and exactly one field of message type <Resource> from the request's own
// package.
type UpdateMask struct {
	// Field is the mask's field, update_mask.
	Field string
	// Resource is the field holding the resource the mask applies to.
	Resource string
}

// Tool is a method's MCP tool.
type Tool struct {
	// Name is the tool's name, ToolName of the method's.
	Name string
	// Title is the method comment's first sentence, and Description the
	// whole comment.
	Title, Description string
	// InputSchema and ResultSchema are paths in Table.Schemas.
	InputSchema, ResultSchema string
}

// FlagType is the kind of value a flag takes.
type FlagType string

// The kinds of flag value.
const (
	FlagString FlagType = "string"
	FlagBool   FlagType = "bool"
	// FlagInt and FlagUint are 32- or 64-bit integers.
	FlagInt   FlagType = "int"
	FlagUint  FlagType = "uint"
	FlagFloat FlagType = "float"
	// FlagBytes is base64.
	FlagBytes FlagType = "bytes"
	// FlagEnum takes one of Flag.Enum.
	FlagEnum FlagType = "enum"
	// FlagTimestamp is RFC 3339, and FlagDuration a protobuf JSON
	// duration such as 1.5s.
	FlagTimestamp FlagType = "timestamp"
	FlagDuration  FlagType = "duration"
	// FlagFieldMask is a comma-separated list of field paths.
	FlagFieldMask FlagType = "field_mask"
	// FlagJSON takes a message or map in the codec's JSON form.
	FlagJSON FlagType = "json"
)

// ReservedFlags names the flags the CLI runtime defines itself, at its root
// or on every command, which no request field's flag may take.
var ReservedFlags = []string{"output", "quiet", "address", "token", "file", "schema", "help"}

// Flag is one request field given as a CLI flag.
type Flag struct {
	// Name is the flag's name without dashes: the field's name with
	// underscores as hyphens.
	Name string
	// Field is the request field's proto name.
	Field string
	Type  FlagType
	// Enum lists the short values an enum flag takes.
	Enum     []string
	Repeated bool
	// Required is google.api.field_behavior REQUIRED.
	Required bool
	// Help is the field's comment.
	Help string
}

// ToolName returns the MCP tool name of a method:
// docs/adr/0002-api-conventions.md decision 1's snake case, so GetBuild is
// get_build, GetCIRun is get_ci_run and ListS3Objects is list_s3_objects.
func ToolName(method string) string {
	return strings.Join(Words(method), "_")
}

// Words splits a method name into lower-case words by decision 1's rules: a
// word starts at an upper-case letter that follows a lower-case letter or a
// digit, or that ends a run of upper-case letters and precedes a lower-case
// one; digits stay with the letters before them.
func Words(name string) []string {
	rs := []rune(name)
	var words []string
	start := 0
	for i := 1; i < len(rs); i++ {
		r, prev := rs[i], rs[i-1]
		if !unicode.IsUpper(r) {
			continue
		}
		nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
		if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
			words = append(words, strings.ToLower(string(rs[start:i])))
			start = i
		}
	}
	if start < len(rs) {
		words = append(words, strings.ToLower(string(rs[start:])))
	}
	return words
}
