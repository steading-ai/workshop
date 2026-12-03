// Package surfacemcp builds MCP tools from the tables protoc-gen-surface
// generates (WR6 in docs/requirements.md), for mcpserver to serve. Each
// tool calls its method's procedure through a Connect client and returns
// the response as one line of compact JSON in the codec's form (WR7), with
// the same value as its structured content. A failed call returns
// rpcerror's MCP rendering.
//
// A method is a tool when its table gives it one; the generator has already
// applied the service's mcp_mode and each method's exposure.
package surfacemcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/steading-ai/workshop/codec"
	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/mcpserver"
	"github.com/steading-ai/workshop/rpcerror"
	"github.com/steading-ai/workshop/surface"
)

// DefaultStreamIdle is how long a streaming tool waits for the next
// message before returning what it has collected.
const DefaultStreamIdle = 2 * time.Second

// Option adjusts the tools Tools builds.
type Option func(*builder)

type builder struct {
	wrap       map[string][]func(mcp.ToolHandler) mcp.ToolHandler
	replace    map[string]mcpserver.Tool
	add        []mcpserver.Tool
	streamIdle time.Duration
	log        *slog.Logger
}

// Wrap wraps the handler of the generated tool named name.
func Wrap(name string, wrap func(next mcp.ToolHandler) mcp.ToolHandler) Option {
	return func(b *builder) { b.wrap[name] = append(b.wrap[name], wrap) }
}

// Replace puts t in place of the generated tool named name.
func Replace(name string, t mcpserver.Tool) Option {
	return func(b *builder) { b.replace[name] = t }
}

// Add adds t, a tool no procedure backs.
func Add(t mcpserver.Tool) Option {
	return func(b *builder) { b.add = append(b.add, t) }
}

// WithLog records the cause of each failed call, never its arguments,
// result or idempotency key; without it causes are discarded. A cause is
// the backend's or transport's own error text, so a backend that puts
// request values in its errors puts them in this log.
func WithLog(l *slog.Logger) Option {
	return func(b *builder) { b.log = l }
}

// WithStreamIdle sets how long a streaming tool waits for the next message
// before returning what it has; DefaultStreamIdle when unset.
func WithStreamIdle(d time.Duration) Option {
	return func(b *builder) { b.streamIdle = d }
}

// Tools returns the tools of table's methods, in the table's order, each
// calling its procedure through client, followed by the tools Add adds. It
// fails when Wrap or Replace names a tool the table doesn't have, when Add
// adds a name already taken, or when a tool's schema isn't in
// table.Schemas.
func Tools(table surface.Table, client *connect.Client, opts ...Option) ([]mcpserver.Tool, error) {
	b := &builder{
		wrap:       map[string][]func(mcp.ToolHandler) mcp.ToolHandler{},
		replace:    map[string]mcpserver.Tool{},
		streamIdle: DefaultStreamIdle,
		log:        slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		opt(b)
	}
	var tools []mcpserver.Tool
	var errs []error
	names := map[string]bool{}
	for _, m := range table.Methods {
		if m.Tool == nil {
			continue
		}
		names[m.Tool.Name] = true
		if t, ok := b.replace[m.Tool.Name]; ok {
			tools = append(tools, t)
			continue
		}
		t, err := b.tool(table, m, client)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, w := range b.wrap[m.Tool.Name] {
			t.Handler = w(t.Handler)
		}
		tools = append(tools, t)
	}
	for _, name := range sortedKeys(b.wrap) {
		if !names[name] {
			errs = append(errs, fmt.Errorf("surfacemcp: Wrap names %q, which isn't a tool of %s", name, table.Service))
		}
	}
	for _, name := range sortedKeys(b.replace) {
		if !names[name] {
			errs = append(errs, fmt.Errorf("surfacemcp: Replace names %q, which isn't a tool of %s", name, table.Service))
		}
	}
	for _, t := range b.add {
		if t.Def == nil {
			errs = append(errs, errors.New("surfacemcp: Add adds a tool with no definition"))
			continue
		}
		if names[t.Def.Name] {
			errs = append(errs, fmt.Errorf("surfacemcp: Add adds %q, which is already a tool of %s", t.Def.Name, table.Service))
			continue
		}
		names[t.Def.Name] = true
		tools = append(tools, t)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return tools, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (b *builder) tool(table surface.Table, m surface.Method, client *connect.Client) (mcpserver.Tool, error) {
	input, err := fs.ReadFile(table.Schemas, m.Tool.InputSchema)
	if err != nil {
		return mcpserver.Tool{}, fmt.Errorf("surfacemcp: tool %q: input schema: %w", m.Tool.Name, err)
	}
	result, err := fs.ReadFile(table.Schemas, m.Tool.ResultSchema)
	if err != nil {
		return mcpserver.Tool{}, fmt.Errorf("surfacemcp: tool %q: result schema: %w", m.Tool.Name, err)
	}
	def := &mcp.Tool{
		Name:         m.Tool.Name,
		Title:        m.Tool.Title,
		Description:  m.Tool.Description,
		InputSchema:  json.RawMessage(input),
		OutputSchema: json.RawMessage(result),
		Annotations:  annotations(m),
	}
	c := &call{method: m, client: client, spec: spec(m), streamIdle: b.streamIdle, log: b.log}
	h := c.unary
	if m.Stream == surface.ServerStream {
		h = c.stream
	}
	return mcpserver.Tool{Def: def, Handler: h}, nil
}

// annotations marks a tool read-only when its method has no side effects,
// and otherwise destructive and idempotent as its table says, except that a
// method taking a request_id is never hinted idempotent: a caller who
// repeats a call without the key gets a newly minted one each time, so the
// repeat takes effect again (docs/api-conventions.md, Mutations).
func annotations(m surface.Method) *mcp.ToolAnnotations {
	a := &mcp.ToolAnnotations{ReadOnlyHint: m.ReadOnly}
	if !m.ReadOnly {
		destructive := m.Destructive
		a.DestructiveHint = &destructive
		a.IdempotentHint = m.Idempotent && m.RequestIDField == ""
	}
	return a
}

func spec(m surface.Method) connect.Spec {
	s := connect.Spec{Procedure: m.Procedure, StreamType: connect.StreamTypeUnary}
	if m.Stream == surface.ServerStream {
		s.StreamType = connect.StreamTypeServer
	}
	switch {
	case m.ReadOnly:
		s.IdempotencyLevel = connect.IdempotencyNoSideEffects
	case m.Idempotent:
		s.IdempotencyLevel = connect.IdempotencyIdempotent
	}
	return s
}

// call serves one tool.
type call struct {
	method     surface.Method
	client     *connect.Client
	spec       connect.Spec
	streamIdle time.Duration
	log        *slog.Logger
}

// request decodes a call's arguments into the method's request, minting
// its request_id and deriving its update_mask when the caller omitted
// them. It returns the minted key, or "".
func (c *call) request(req *mcp.CallToolRequest) (proto.Message, string, error) {
	args := []byte(req.Params.Arguments)
	if len(args) == 0 || string(args) == "null" {
		args = []byte("{}")
	}
	msg := c.method.NewRequest()
	if err := codec.Unmarshal(args, msg); err != nil {
		var opts []rpcerror.Option
		if ce, ok := errors.AsType[*codec.Error](err); ok && ce.Path != "" {
			opts = append(opts, rpcerror.WithMetadata("field", ce.Path))
		}
		return nil, "", rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, err.Error(), opts...)
	}
	r := msg.ProtoReflect()
	minted := ""
	if f := c.method.RequestIDField; f != "" {
		fd := r.Descriptor().Fields().ByName(protoreflect.Name(f))
		if r.Get(fd).String() == "" {
			minted = mintUUID()
			r.Set(fd, protoreflect.ValueOfString(minted))
		}
	}
	if um := c.method.UpdateMask; um != nil {
		if err := deriveMask(r, args, um); err != nil {
			return nil, minted, err
		}
	}
	return msg, minted, nil
}

// deriveMask sets an omitted update_mask to the top-level fields the
// caller gave in the resource, by their proto names, so the update changes
// only those. A field given as null is in the mask, so the update clears
// it. A resource with no fields is refused rather than sent with an empty
// mask, which an AIP-134 server reads as every field.
func deriveMask(r protoreflect.Message, args []byte, um *surface.UpdateMask) error {
	fd := r.Descriptor().Fields().ByName(protoreflect.Name(um.Field))
	if r.Has(fd) {
		return nil
	}
	var top map[string]json.RawMessage
	var resource map[string]json.RawMessage
	if err := json.Unmarshal(args, &top); err != nil {
		return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, "arguments aren't a JSON object")
	}
	if raw, ok := top[um.Resource]; ok {
		if err := json.Unmarshal(raw, &resource); err != nil {
			return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, um.Resource+" isn't a JSON object", rpcerror.WithMetadata("field", um.Resource))
		}
	}
	if len(resource) == 0 {
		return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT,
			um.Resource+" names no field to change; give the fields to change, or "+um.Field,
			rpcerror.WithMetadata("field", um.Resource))
	}
	mask := &fieldmaskpb.FieldMask{Paths: sortedKeys(resource)}
	r.Set(fd, protoreflect.ValueOfMessage(mask.ProtoReflect()))
	return nil
}

func (c *call) unary(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	msg, minted, err := c.request(req)
	if err != nil {
		return c.failed(err, minted), nil
	}
	res := c.method.NewResponse()
	if err := c.client.CallUnary(ctx, c.spec, msg, res); err != nil {
		return c.failed(err, minted), nil
	}
	out, err := codec.Marshal(res)
	if err != nil {
		return c.failed(err, minted), nil
	}
	if minted != "" && res.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(c.method.RequestIDField)) == nil {
		out = withMember(out, c.method.RequestIDField, minted)
	}
	return succeeded(out), nil
}

// withMember returns the JSON object obj with the string member k: v added
// at its end.
func withMember(obj []byte, k, v string) []byte {
	member, _ := json.Marshal(map[string]string{k: v})
	if string(obj) == "{}" {
		return member
	}
	out := append([]byte{}, obj[:len(obj)-1]...)
	out = append(out, ',')
	return append(out, member[1:]...)
}

func succeeded(out []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(out)}},
		StructuredContent: json.RawMessage(out),
	}
}

func (c *call) failed(err error, minted string) *mcp.CallToolResult {
	if cause := rpcerror.Cause(err); cause != nil {
		c.log.Warn("mcp tool call failed", "tool", c.method.Tool.Name, "cause", cause.Error())
	}
	text := rpcerror.RenderMCP(c.method.Tool.Name, err, c.method.RequestIDField, minted)
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(text)}}}
}

// mintUUID returns a random UUIDv4, the key docs/adr/0002-api-conventions.md
// decision 4 has the runtimes mint.
func mintUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
