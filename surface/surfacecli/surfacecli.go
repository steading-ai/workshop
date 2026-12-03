// Package surfacecli builds a cobra command tree from the tables
// protoc-gen-surface generates (WR6 in docs/requirements.md). Every
// generated command is an RPC: it builds the method's request from its
// arguments and calls the service through a Connect client. Run the tree
// with cli.Run, which gives it the output modes, exit statuses and error
// rendering of the cli package.
//
// A command builds its request as one JSON object in the codec's encoding,
// field by field, later sources overriding earlier ones:
//
//  1. --file, a JSON object read from a path or, for -, stdin;
//  2. the positional arguments, in the order the table names their fields;
//  3. the flags given;
//  4. Deps.RequestHook, which sets fixed values on the decoded request,
//     such as a project a root flag names.
//
// A request with an empty request_id gets a key from Deps.KeyMinter, which
// the command prints with its result and, when the call fails, adds to the
// JSON error, so the caller can retry with --request-id
// (docs/adr/0002-api-conventions.md). An update request with no
// update_mask gets one naming the fields the resource was given. --schema
// prints the request's JSON Schema and sends nothing.
//
// A server-streaming method prints each message as one JSON line, in
// either output mode, until the stream ends or the command is
// interrupted, which ends it with status 0. Client- and bidi-streaming
// methods get no command.
package surfacecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/steading-ai/workshop/cli"
	"github.com/steading-ai/workshop/codec"
	"github.com/steading-ai/workshop/surface"
	"github.com/steading-ai/workshop/surface/internal/request"
)

// Reserved names the root flags a generated command may not define, and
// the flags every generated command adds itself.
var Reserved = []string{"output", "quiet", "address", "token", "file", "schema", "help"}

// Deps is what the commands call services with.
type Deps struct {
	// Caller returns the client a command calls procedure through.
	Caller func(procedure string) *connect.Client
	// KeyMinter mints an idempotency key; request.Mint, a UUIDv4, when
	// nil.
	KeyMinter func() string
	// RequestHook, when set, runs before each send with the decoded
	// request, for values the root command supplies. Its error fails the
	// command.
	RequestHook func(cmd *cobra.Command, m surface.Method, req proto.Message) error
}

// Option adjusts Build.
type Option func(*builder)

// Replace puts cmd at path, a generated command's path such as
// "thing get", in place of the generated command. cmd's name must be
// path's last word.
func Replace(path string, cmd *cobra.Command) Option {
	return func(b *builder) { b.replace[path] = cmd }
}

type builder struct {
	deps    Deps
	replace map[string]*cobra.Command
}

// Build returns a root command, with no name of its own, holding a command
// for every command path in tables. It fails when two methods claim one
// path, when a generated flag takes a Reserved name, when a schema is
// missing, or when Replace names a path no method has or a command of the
// wrong name.
func Build(tables []surface.Table, deps Deps, opts ...Option) (*cobra.Command, error) {
	b := &builder{deps: deps, replace: map[string]*cobra.Command{}}
	for _, opt := range opts {
		opt(b)
	}
	if b.deps.KeyMinter == nil {
		b.deps.KeyMinter = request.Mint
	}
	root := &cobra.Command{}
	var errs []error
	claimed := map[string]string{}
	for _, t := range tables {
		for _, m := range t.Methods {
			if m.Stream == surface.ClientStream || m.Stream == surface.BidiStream {
				continue
			}
			for i, path := range m.Commands {
				if owner, ok := claimed[path]; ok {
					errs = append(errs, fmt.Errorf("surfacecli: %s and %s both claim the command %q", owner, m.Procedure, path))
					continue
				}
				claimed[path] = m.Procedure
				words := strings.Fields(path)
				parent := group(root, words[:len(words)-1])
				if r, ok := b.replace[path]; ok {
					if r.Name() != words[len(words)-1] {
						errs = append(errs, fmt.Errorf("surfacecli: Replace puts %q at %q, whose name is %q", r.Name(), path, words[len(words)-1]))
						continue
					}
					parent.AddCommand(r)
					continue
				}
				cmd, err := b.command(t, m, words[len(words)-1])
				if err != nil {
					errs = append(errs, err)
					continue
				}
				// The second and later paths of a method serve its
				// alternative names, such as "things ls"; help lists the
				// first.
				cmd.Hidden = i > 0
				parent.AddCommand(cmd)
			}
		}
	}
	for path := range b.replace {
		if _, ok := claimed[path]; !ok {
			errs = append(errs, fmt.Errorf("surfacecli: Replace names %q, which no method claims", path))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return root, nil
}

// group returns the command at words under root, making the groups that
// don't exist yet.
func group(root *cobra.Command, words []string) *cobra.Command {
	c := root
	for _, w := range words {
		var next *cobra.Command
		for _, sub := range c.Commands() {
			if sub.Name() == w {
				next = sub
				break
			}
		}
		if next == nil {
			next = &cobra.Command{Use: w, Short: "Commands on " + w}
			c.AddCommand(next)
		}
		c = next
	}
	return c
}

// invocation is one run of a generated command.
type invocation struct {
	file   string
	schema bool
	values map[string]*value

	req    proto.Message
	minted string
}

// value is a flag's value, kept as given.
type value struct {
	flag   surface.Flag
	single string
	list   []string
}

func (b *builder) command(t surface.Table, m surface.Method, name string) (*cobra.Command, error) {
	schema, err := fs.ReadFile(t.Schemas, m.RequestSchema)
	if err != nil {
		return nil, fmt.Errorf("surfacecli: %s: request schema: %w", m.Procedure, err)
	}
	if len(schema) == 0 || schema[len(schema)-1] != '\n' {
		schema = append(schema, '\n')
	}
	use := name
	for _, p := range m.Positionals {
		use += " <" + p + ">"
	}
	inv := &invocation{values: map[string]*value{}}
	cmd := &cobra.Command{Use: use, Short: m.Summary, Long: m.Description}
	fl := cmd.Flags()
	for _, f := range m.Flags {
		if slices.Contains(Reserved, f.Name) {
			return nil, fmt.Errorf("surfacecli: %s: the flag --%s for field %s takes a reserved name", m.Procedure, f.Name, f.Field)
		}
		v := &value{flag: f}
		inv.values[f.Name] = v
		usage := f.Help + hint(f)
		switch {
		case f.Type == surface.FlagBool && !f.Repeated:
			fl.Bool(f.Name, false, usage)
		case f.Repeated:
			fl.StringArrayVar(&v.list, f.Name, nil, usage+" (repeatable)")
		default:
			fl.StringVar(&v.single, f.Name, "", usage)
		}
	}
	fl.StringVar(&inv.file, "file", "", "read the whole request as a JSON object from this path, or - for stdin")
	fl.BoolVar(&inv.schema, "schema", false, "print the request's JSON Schema and send nothing")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if inv.schema {
			return nil
		}
		return b.build(cmd, m, inv, args)
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		p := cli.PrinterFrom(cmd)
		if inv.schema {
			return p.Write(schema)
		}
		if h := b.deps.RequestHook; h != nil {
			if err := h(cmd, m, inv.req); err != nil {
				return cli.Minted(err, inv.minted)
			}
		}
		client := b.deps.Caller(m.Procedure)
		if m.Stream == surface.ServerStream {
			return stream(cmd, p, client, m, inv)
		}
		res := m.NewResponse()
		if err := client.CallUnary(cmd.Context(), request.Spec(m), inv.req, res); err != nil {
			return cli.Minted(err, inv.minted)
		}
		if inv.minted != "" {
			return p.PrintMinted(res, m.RequestIDField, inv.minted)
		}
		return p.Print(res)
	}
	return cmd, nil
}

// hint describes the values a flag takes, for its usage.
func hint(f surface.Flag) string {
	var h string
	switch f.Type {
	case surface.FlagEnum:
		h = "one of " + strings.Join(f.Enum, ", ")
	case surface.FlagJSON:
		h = "a JSON object"
	case surface.FlagTimestamp:
		h = "an RFC 3339 time"
	case surface.FlagDuration:
		h = "a duration such as 1.5s"
	case surface.FlagFieldMask:
		h = "comma-separated field paths"
	case surface.FlagBytes:
		h = "base64"
	}
	if f.Required {
		if h != "" {
			h += "; "
		}
		h += "required"
	}
	if h == "" {
		return ""
	}
	return " (" + h + ")"
}

// build makes the request from the command line, as the package doc says.
// Its errors are usage errors.
func (b *builder) build(cmd *cobra.Command, m surface.Method, inv *invocation, args []string) error {
	if len(args) > len(m.Positionals) {
		return fmt.Errorf("%s takes at most %d arguments, %s; got %d", cmd.CommandPath(), len(m.Positionals), strings.Join(m.Positionals, ", "), len(args))
	}
	obj := map[string]json.RawMessage{}
	if inv.file != "" {
		data, err := read(cmd, inv.file)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
			return fmt.Errorf("--file %s isn't a JSON object", inv.file)
		}
	}
	fields := m.NewRequest().ProtoReflect().Descriptor().Fields()
	for i, arg := range args {
		raw, err := scalar(fields.ByName(protoreflect.Name(m.Positionals[i])), arg)
		if err != nil {
			return fmt.Errorf("argument %s: %w", m.Positionals[i], err)
		}
		obj[m.Positionals[i]] = raw
	}
	for _, p := range m.Positionals {
		if _, ok := obj[p]; !ok {
			return fmt.Errorf("%s needs the argument %s, or --file giving it", cmd.CommandPath(), p)
		}
	}
	for _, v := range inv.values {
		f := cmd.Flags().Lookup(v.flag.Name)
		if !f.Changed {
			continue
		}
		raw, err := flagJSON(v, f)
		if err != nil {
			return fmt.Errorf("--%s: %w", v.flag.Name, err)
		}
		obj[v.flag.Field] = raw
	}
	for _, f := range m.Flags {
		if _, ok := obj[f.Field]; f.Required && !ok {
			return fmt.Errorf("%s needs --%s, or --file giving %s", cmd.CommandPath(), f.Name, f.Field)
		}
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	req := m.NewRequest()
	if err := codec.Unmarshal(data, req); err != nil {
		return err
	}
	r := req.ProtoReflect()
	if m.RequestIDField != "" {
		inv.minted = request.SetKey(r, m.RequestIDField, b.deps.KeyMinter)
	}
	if um := m.UpdateMask; um != nil {
		if err := request.DeriveMask(r, data, um); err != nil {
			return err
		}
	}
	inv.req = req
	return nil
}

func read(cmd *cobra.Command, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(cmd.InOrStdin())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--file: %w", err)
	}
	return data, nil
}

// scalar returns a positional argument as the JSON value its field takes.
func scalar(fd protoreflect.FieldDescriptor, arg string) (json.RawMessage, error) {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(arg)
		if err != nil {
			return nil, fmt.Errorf("%q isn't true or false", arg)
		}
		return json.Marshal(b)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if _, err := strconv.ParseInt(arg, 10, 64); err != nil {
			return nil, fmt.Errorf("%q isn't an integer", arg)
		}
		return json.RawMessage(arg), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if _, err := strconv.ParseUint(arg, 10, 64); err != nil {
			return nil, fmt.Errorf("%q isn't a non-negative integer", arg)
		}
		return json.RawMessage(arg), nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if _, err := strconv.ParseFloat(arg, 64); err != nil {
			return nil, fmt.Errorf("%q isn't a number", arg)
		}
		return json.RawMessage(arg), nil
	}
	return json.Marshal(arg)
}

// flagJSON returns a flag's value as the JSON value its field takes.
func flagJSON(v *value, f *pflag.Flag) (json.RawMessage, error) {
	if v.flag.Type == surface.FlagBool && !v.flag.Repeated {
		return json.RawMessage(f.Value.String()), nil
	}
	if !v.flag.Repeated {
		return one(v.flag, v.single)
	}
	items := make([]json.RawMessage, 0, len(v.list))
	for _, s := range v.list {
		raw, err := one(v.flag, s)
		if err != nil {
			return nil, err
		}
		items = append(items, raw)
	}
	return json.Marshal(items)
}

func one(f surface.Flag, s string) (json.RawMessage, error) {
	switch f.Type {
	case surface.FlagBool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return nil, fmt.Errorf("%q isn't true or false", s)
		}
		return json.Marshal(b)
	case surface.FlagInt:
		if _, err := strconv.ParseInt(s, 10, 64); err != nil {
			return nil, fmt.Errorf("%q isn't an integer", s)
		}
		return json.RawMessage(s), nil
	case surface.FlagUint:
		if _, err := strconv.ParseUint(s, 10, 64); err != nil {
			return nil, fmt.Errorf("%q isn't a non-negative integer", s)
		}
		return json.RawMessage(s), nil
	case surface.FlagFloat:
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return nil, fmt.Errorf("%q isn't a number", s)
		}
		return json.RawMessage(s), nil
	case surface.FlagEnum:
		if !slices.Contains(f.Enum, s) {
			return nil, fmt.Errorf("%q isn't one of %s", s, strings.Join(f.Enum, ", "))
		}
	case surface.FlagJSON:
		if !json.Valid([]byte(s)) {
			return nil, fmt.Errorf("%q isn't JSON", s)
		}
		return json.RawMessage(s), nil
	}
	return json.Marshal(s)
}

// stream prints each message of a server stream as a JSON line until the
// stream ends, or until the command is interrupted, which ends it with
// status 0.
func stream(cmd *cobra.Command, p *cli.Printer, client *connect.Client, m surface.Method, inv *invocation) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()
	s, err := client.CallServerStream(ctx, request.Spec(m), inv.req)
	if err != nil {
		return interrupted(ctx, cli.Minted(err, inv.minted))
	}
	defer func() { _ = s.Close() }()
	for {
		res := m.NewResponse()
		err := s.Receive(res)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return interrupted(ctx, cli.Minted(err, inv.minted))
		}
		if err := p.PrintLine(res); err != nil {
			return err
		}
	}
}

// interrupted returns nil when ctx ended, since an interrupt is how a
// caller stops a stream, and err otherwise.
func interrupted(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}
