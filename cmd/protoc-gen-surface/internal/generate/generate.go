// Package generate is protoc-gen-surface: it turns the services of the
// files to generate into surface tables, their requests' and tools' JSON
// Schemas and a surface_index.json per package, or refuses an annotation
// the runtimes couldn't serve, naming the file, element and reason (WR5).
package generate

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/steading-ai/workshop/codec"
	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/surface"
)

// maxToolName is decision 1's bound on a derived tool name.
const maxToolName = 48

// schemaDir is the directory, beside a package's generated Go, that holds
// its JSON Schemas.
const schemaDir = "surface_schemas"

// Generate writes the surface of every file to generate that has services.
func Generate(p *protogen.Plugin) error {
	p.SupportedFeatures = uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL | pluginpb.CodeGeneratorResponse_FEATURE_SUPPORTS_EDITIONS)
	p.SupportedEditionsMinimum = descriptorpb.Edition_EDITION_PROTO2
	p.SupportedEditionsMaximum = descriptorpb.Edition_EDITION_2023
	g := &generator{plugin: p}
	var pkgs []*pkg
	byPath := map[protogen.GoImportPath]*pkg{}
	for _, f := range p.Files {
		if !f.Generate || len(f.Services) == 0 {
			continue
		}
		pk := byPath[f.GoImportPath]
		if pk == nil {
			pk = &pkg{dir: path.Dir(f.GeneratedFilenamePrefix), goPath: f.GoImportPath, goName: f.GoPackageName}
			byPath[f.GoImportPath] = pk
			pkgs = append(pkgs, pk)
		}
		if dir := path.Dir(f.GeneratedFilenamePrefix); dir != pk.dir {
			g.refuse(f, f.Desc.FullName(), "is generated into %s, but other files of Go package %s are generated into %s; one package's schemas must share a directory", dir, f.GoImportPath, pk.dir)
		}
		ff := &file{f: f}
		pk.files = append(pk.files, ff)
		if f.Desc.SourceLocations().Len() == 0 {
			g.refuse(f, f.Desc.FullName(), "has no source info, and help text comes from comments; generate from source, not a descriptor set without it")
			continue
		}
		for _, s := range f.Services {
			ff.services = append(ff.services, g.service(f, s))
		}
		g.strayAnnotations(f)
	}
	for _, pk := range pkgs {
		g.collisions(pk)
	}
	if len(g.refusals) > 0 {
		return g.err()
	}
	for _, pk := range pkgs {
		if err := g.emit(pk); err != nil {
			return err
		}
	}
	return nil
}

type pkg struct {
	dir    string
	goPath protogen.GoImportPath
	goName protogen.GoPackageName
	files  []*file
}

type file struct {
	f        *protogen.File
	services []*service
}

type service struct {
	s       *protogen.Service
	table   surface.Table
	methods []*method
}

type method struct {
	m       *protogen.Method
	surface surface.Method
}

type refusal struct {
	file, element, reason string
}

type generator struct {
	plugin   *protogen.Plugin
	refusals []refusal
	// requests are the messages some method in the request takes as its
	// request, filled on first use.
	requests map[protoreflect.FullName]bool
}

func (g *generator) refuse(f *protogen.File, element protoreflect.FullName, format string, args ...any) {
	g.refusals = append(g.refusals, refusal{file: f.Desc.Path(), element: string(element), reason: fmt.Sprintf(format, args...)})
}

func (g *generator) err() error {
	slices.SortStableFunc(g.refusals, func(a, b refusal) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.element, b.element))
	})
	errs := make([]error, len(g.refusals))
	for i, r := range g.refusals {
		errs[i] = fmt.Errorf("%s: %s: %s", r.file, r.element, r.reason)
	}
	return errors.Join(errs...)
}

func (g *generator) service(f *protogen.File, s *protogen.Service) *service {
	opts, _ := proto.GetExtension(s.Desc.Options(), surfacev1.E_Service).(*surfacev1.ServiceSurface)
	mode := surface.MCPModeAll
	if opts.GetMcpMode() == surfacev1.McpMode_MCP_MODE_OPT_IN {
		mode = surface.MCPModeOptIn
	}
	sv := &service{s: s, table: surface.Table{
		Service:         string(s.Desc.FullName()),
		MCPInstructions: opts.GetMcpInstructions(),
		MCPMode:         mode,
	}}
	for _, m := range s.Methods {
		sv.methods = append(sv.methods, g.method(f, s, mode, m))
	}
	return sv
}

var commandWord = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func (g *generator) method(f *protogen.File, s *protogen.Service, mode surface.MCPMode, m *protogen.Method) *method {
	el := m.Desc.FullName()
	opts, _ := proto.GetExtension(m.Desc.Options(), surfacev1.E_Method).(*surfacev1.MethodSurface)
	level := m.Desc.Options().(*descriptorpb.MethodOptions).GetIdempotencyLevel()
	description := comment(m.Comments.Leading)
	sm := surface.Method{
		Name:        string(m.Desc.Name()),
		Procedure:   fmt.Sprintf("/%s/%s", s.Desc.FullName(), m.Desc.Name()),
		Request:     string(m.Input.Desc.FullName()),
		Response:    string(m.Output.Desc.FullName()),
		Stream:      streamKind(m.Desc),
		Summary:     summary(description),
		Description: description,
		ReadOnly:    level == descriptorpb.MethodOptions_NO_SIDE_EFFECTS,
		Idempotent:  level == descriptorpb.MethodOptions_NO_SIDE_EFFECTS || level == descriptorpb.MethodOptions_IDEMPOTENT,
		Destructive: opts.GetDestructive(),
		StreamBound: opts.GetStreamBound(),
	}
	if sm.ReadOnly && sm.Destructive {
		g.refuse(f, el, "is destructive and also idempotency_level NO_SIDE_EFFECTS; a read can't destroy state")
	}
	if sm.StreamBound > 0 && sm.Stream != surface.ServerStream {
		g.refuse(f, el, "sets stream_bound, which only a server-streaming method takes")
	}

	sm.Commands = opts.GetCli()
	if len(sm.Commands) == 0 {
		sm.Commands = []string{defaultCommand(sm.Name)}
	}
	seen := map[string]bool{}
	for _, c := range sm.Commands {
		words := strings.Split(c, " ")
		if !slices.ContainsFunc(words, func(w string) bool { return !commandWord.MatchString(w) }) && !seen[c] {
			seen[c] = true
			continue
		}
		if seen[c] {
			g.refuse(f, el, "claims command path %q twice", c)
		} else {
			g.refuse(f, el, "command path %q isn't lower-case words separated by single spaces, each letters and digits joined by single hyphens", c)
		}
	}

	sm.UpdateMask = updateMask(m)
	g.inputs(f, m, &sm)

	tool := false
	switch opts.GetMcp() {
	case surfacev1.McpExposure_MCP_EXPOSURE_INCLUDE:
		tool = true
	case surfacev1.McpExposure_MCP_EXPOSURE_EXCLUDE:
	default:
		tool = mode == surface.MCPModeAll && sm.Stream == surface.Unary
	}
	if !tool && sm.StreamBound > 0 && sm.Stream == surface.ServerStream {
		g.refuse(f, el, "sets stream_bound but isn't an MCP tool, the only reader of it")
	}
	if tool {
		if sm.Stream == surface.ServerStream && (!stringField(m.Output.Desc, "cursor") || !stringField(m.Input.Desc, "after")) {
			g.refuse(f, el, "is a server-streaming tool, so its request needs a string field after and its response a string field cursor to resume from")
		}
		switch {
		case sm.Stream == surface.ClientStream || sm.Stream == surface.BidiStream:
			g.refuse(f, el, "is exposed to MCP but streams its requests, which one tool call can't")
		case sm.Stream == surface.ServerStream && sm.StreamBound == 0:
			g.refuse(f, el, "is a server-streaming method exposed to MCP without stream_bound, so a tool call could never return")
		}
		name := surface.ToolName(sm.Name)
		if len(name) > maxToolName {
			g.refuse(f, el, "derives tool name %q, longer than %d characters", name, maxToolName)
		}
		sm.Tool = &surface.Tool{Name: name, Title: sm.Summary, Description: sm.Description}
	}
	return &method{m: m, surface: sm}
}

// updateMask describes m's update_mask when m has AIP-134's Update shape,
// or returns nil. A deprecated update_mask is one the API no longer
// reads, so no runtime derives it.
func updateMask(m *protogen.Method) *surface.UpdateMask {
	resource, ok := strings.CutPrefix(string(m.Desc.Name()), "Update")
	if !ok || resource == "" {
		return nil
	}
	mask := m.Input.Desc.Fields().ByName("update_mask")
	if mask == nil || mask.IsList() || mask.Message() == nil || mask.Message().FullName() != "google.protobuf.FieldMask" {
		return nil
	}
	if opts, ok := mask.Options().(*descriptorpb.FieldOptions); ok && opts.GetDeprecated() {
		return nil
	}
	pkg := m.Input.Desc.ParentFile().Package()
	var found *surface.UpdateMask
	for _, fd := range m.Input.Fields {
		d := fd.Desc
		if d.IsList() || d.IsMap() || d.Message() == nil || d.Message().FullName() != pkg.Append(protoreflect.Name(resource)) {
			continue
		}
		if found != nil {
			// Two fields could hold the resource, so neither is derived.
			return nil
		}
		found = &surface.UpdateMask{Field: "update_mask", Resource: string(d.Name())}
	}
	return found
}

// inputs derives the method's positionals, flags, request_id and
// page_size from its request's fields.
func (g *generator) inputs(f *protogen.File, m *protogen.Method, sm *surface.Method) {
	positional := map[uint32][]*protogen.Field{}
	for _, fd := range m.Input.Fields {
		el := fd.Desc.FullName()
		fopts, _ := proto.GetExtension(fd.Desc.Options(), surfacev1.E_Field).(*surfacev1.FieldSurface)
		name := string(fd.Desc.Name())
		if fopts.GetMaxPageSize() != 0 && name != "page_size" {
			g.refuse(f, el, "sets max_page_size, which only a page_size field takes")
		}
		if fopts.GetMaxPageSize() < 0 {
			g.refuse(f, el, "sets max_page_size %d; it must be positive, or 0 for no maximum", fopts.GetMaxPageSize())
		}
		if name == "page_size" {
			if fd.Desc.Kind() != protoreflect.Int32Kind || fd.Desc.IsList() {
				if fopts.GetMaxPageSize() != 0 {
					g.refuse(f, el, "sets max_page_size, but page_size must be a singular int32 to take it")
				}
			} else {
				sm.PageSize = &surface.PageSize{Field: name, Max: fopts.GetMaxPageSize()}
			}
		}
		if name == "request_id" && fd.Desc.Kind() == protoreflect.StringKind && !fd.Desc.IsList() {
			sm.RequestIDField = name
		}
		if outputOnly(fd.Desc) {
			if fopts != nil && fopts.Positional != nil {
				g.refuse(f, el, "is OUTPUT_ONLY, so it can't be positional %d", fopts.GetPositional())
			}
			if fopts.GetFlatten() {
				g.refuse(f, el, "is OUTPUT_ONLY, so it can't be flattened")
			}
			continue
		}
		if fopts != nil && fopts.Positional != nil {
			if fd.Desc.IsMap() || fd.Desc.Kind() == protoreflect.MessageKind || fd.Desc.Kind() == protoreflect.GroupKind {
				g.refuse(f, el, "is a message or map, so it can't be positional %d", fopts.GetPositional())
				continue
			}
			positional[fopts.GetPositional()] = append(positional[fopts.GetPositional()], fd)
			continue
		}
		if fopts.GetFlatten() {
			if fd.Desc.IsList() || fd.Desc.IsMap() || fd.Desc.Kind() != protoreflect.MessageKind || messageFlagType(fd.Desc.Message()) != surface.FlagJSON {
				g.refuse(f, el, "sets flatten, which only a singular message field that isn't a well-known type takes")
				continue
			}
			creates := strings.HasPrefix(string(m.Desc.Name()), "Create")
			for _, sub := range fd.Message.Fields {
				if outputOnly(sub.Desc) || deprecated(sub.Desc) || (creates && identifier(sub.Desc)) {
					continue
				}
				fl := flag(sub)
				if slices.Contains(surface.ReservedFlags, fl.Name) {
					g.refuse(f, el, "flattens field %s into the flag --%s, which the CLI keeps for itself", sub.Desc.Name(), fl.Name)
					continue
				}
				fl.Field = name + "." + fl.Field
				// An update changes only the fields it is given (AIP-134), so
				// the resource's own REQUIRED fields aren't the update's.
				partial := sm.UpdateMask != nil && sm.UpdateMask.Resource == name
				fl.Required = fl.Required && required(fd.Desc) && !partial
				sm.Flags = append(sm.Flags, fl)
			}
			continue
		}
		sm.Flags = append(sm.Flags, flag(fd))
	}
	seen := map[string]string{}
	for _, fl := range sm.Flags {
		if other, ok := seen[fl.Name]; ok {
			g.refuse(f, m.Input.Desc.FullName(), "gives two fields the flag --%s: %s and %s", fl.Name, other, fl.Field)
		}
		seen[fl.Name] = fl.Field
	}
	positions := slices.Sorted(maps.Keys(positional))
	for i, pos := range positions {
		fields := positional[pos]
		if len(fields) > 1 {
			names := make([]string, len(fields))
			for j, fd := range fields {
				names[j] = string(fd.Desc.Name())
			}
			g.refuse(f, m.Input.Desc.FullName(), "positional %d is claimed twice, by fields %s", pos, strings.Join(names, " and "))
		}
		if uint32(i) != pos {
			g.refuse(f, m.Input.Desc.FullName(), "positional %d names no field (fields claim positionals %s)", i, joinUints(positions))
			break
		}
		fd := fields[0]
		if fd.Desc.IsList() && i != len(positions)-1 {
			g.refuse(f, fd.Desc.FullName(), "is repeated, so it can only be the last positional, not %d", pos)
		}
		sm.Positionals = append(sm.Positionals, string(fd.Desc.Name()))
	}
}

func joinUints(us []uint32) string {
	s := make([]string, len(us))
	for i, u := range us {
		s[i] = fmt.Sprint(u)
	}
	return strings.Join(s, ", ")
}

// collisions refuses two methods in a package that claim one command path
// or derive one tool name, since a package's services may share a CLI and
// an MCP server.
func (g *generator) collisions(pk *pkg) {
	type claim struct {
		f  *protogen.File
		el protoreflect.FullName
	}
	commands := map[string][]claim{}
	var commandOrder []string
	report := func(what, key string, claims []claim) {
		names := make([]string, len(claims))
		for i, c := range claims {
			names[i] = string(c.el)
			if c.f != claims[0].f {
				names[i] += " (" + c.f.Desc.Path() + ")"
			}
		}
		g.refuse(claims[0].f, claims[0].el, "%s %q is claimed by %d methods: %s", what, key, len(claims), strings.Join(names, ", "))
	}
	for _, ff := range pk.files {
		for _, sv := range ff.services {
			tools := map[string][]claim{}
			var toolOrder []string
			for _, m := range sv.methods {
				c := claim{ff.f, m.m.Desc.FullName()}
				for _, path := range m.surface.Commands {
					if commands[path] == nil {
						commandOrder = append(commandOrder, path)
					}
					if !slices.ContainsFunc(commands[path], func(o claim) bool { return o.el == c.el }) {
						commands[path] = append(commands[path], c)
					}
				}
				if m.surface.Tool != nil {
					name := m.surface.Tool.Name
					if tools[name] == nil {
						toolOrder = append(toolOrder, name)
					}
					tools[name] = append(tools[name], c)
				}
			}
			// A service is one MCP server, so its tool names must differ.
			for _, name := range toolOrder {
				if len(tools[name]) > 1 {
					report("tool name", name, tools[name])
				}
			}
		}
	}
	for _, path := range commandOrder {
		if len(commands[path]) > 1 {
			report("command path", path, commands[path])
		}
	}
	// A path that runs a method can't also lead to other commands.
	for _, path := range commandOrder {
		for _, other := range commandOrder {
			if strings.HasPrefix(other, path+" ") {
				c := commands[path][0]
				g.refuse(c.f, c.el, "command path %q runs a method and also leads to command %q", path, other)
				break
			}
		}
	}
}

// strayAnnotations refuses positional and max_page_size on a field of a
// message no method of any file in the request takes as its request,
// where nothing would read them.
func (g *generator) strayAnnotations(f *protogen.File) {
	if g.requests == nil {
		g.requests = map[protoreflect.FullName]bool{}
		for _, file := range g.plugin.Files {
			for _, s := range file.Services {
				for _, m := range s.Methods {
					g.requests[m.Input.Desc.FullName()] = true
				}
			}
		}
	}
	requests := g.requests
	var visit func(ms []*protogen.Message)
	visit = func(ms []*protogen.Message) {
		for _, m := range ms {
			if !requests[m.Desc.FullName()] {
				for _, fd := range m.Fields {
					fopts, _ := proto.GetExtension(fd.Desc.Options(), surfacev1.E_Field).(*surfacev1.FieldSurface)
					if fopts != nil && (fopts.Positional != nil || fopts.GetMaxPageSize() != 0 || fopts.GetFlatten()) {
						g.refuse(f, fd.Desc.FullName(), "sets positional, max_page_size or flatten, but its message is no method's request, so nothing reads them")
					}
				}
			}
			visit(m.Messages)
		}
	}
	visit(f.Messages)
}

// stringField reports whether md has a singular string field called name.
func stringField(md protoreflect.MessageDescriptor, name protoreflect.Name) bool {
	fd := md.Fields().ByName(name)
	return fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList()
}

func streamKind(m protoreflect.MethodDescriptor) surface.StreamKind {
	switch {
	case m.IsStreamingClient() && m.IsStreamingServer():
		return surface.BidiStream
	case m.IsStreamingClient():
		return surface.ClientStream
	case m.IsStreamingServer():
		return surface.ServerStream
	}
	return surface.Unary
}

// defaultCommand is the command path of a method that declares none: its
// noun, then its verb, so GetStoreStats is "store-stats get".
func defaultCommand(method string) string {
	words := surface.Words(method)
	if len(words) == 1 {
		return words[0]
	}
	return strings.Join(words[1:], "-") + " " + words[0]
}

func behaviors(fd protoreflect.FieldDescriptor) []annotations.FieldBehavior {
	b, _ := proto.GetExtension(fd.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return b
}

func outputOnly(fd protoreflect.FieldDescriptor) bool {
	return slices.Contains(behaviors(fd), annotations.FieldBehavior_OUTPUT_ONLY)
}

func required(fd protoreflect.FieldDescriptor) bool {
	return slices.Contains(behaviors(fd), annotations.FieldBehavior_REQUIRED)
}

func flag(fd *protogen.Field) surface.Flag {
	d := fd.Desc
	fl := surface.Flag{
		Name:     strings.ReplaceAll(string(d.Name()), "_", "-"),
		Field:    string(d.Name()),
		Repeated: d.IsList(),
		Required: required(d),
		Help:     comment(fd.Comments.Leading),
	}
	switch {
	case d.IsMap():
		fl.Type = surface.FlagJSON
	case d.Kind() == protoreflect.EnumKind:
		fl.Type = surface.FlagEnum
		fl.Enum = codec.LegalEnumNames(d.Enum())
	case d.Kind() == protoreflect.MessageKind || d.Kind() == protoreflect.GroupKind:
		fl.Type = messageFlagType(d.Message())
	default:
		fl.Type = scalarFlagType(d.Kind())
	}
	return fl
}

func messageFlagType(md protoreflect.MessageDescriptor) surface.FlagType {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return surface.FlagTimestamp
	case "google.protobuf.Duration":
		return surface.FlagDuration
	case "google.protobuf.FieldMask":
		return surface.FlagFieldMask
	}
	if wrapperKind, ok := wrappers[md.FullName()]; ok {
		return scalarFlagType(wrapperKind)
	}
	return surface.FlagJSON
}

func scalarFlagType(k protoreflect.Kind) surface.FlagType {
	switch k {
	case protoreflect.BoolKind:
		return surface.FlagBool
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return surface.FlagInt
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return surface.FlagUint
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return surface.FlagFloat
	case protoreflect.BytesKind:
		return surface.FlagBytes
	}
	return surface.FlagString
}

// comment returns a proto comment as prose: each paragraph's lines joined
// by spaces, paragraphs separated by a blank line.
func comment(c protogen.Comments) string {
	return prose(string(c))
}

func prose(s string) string {
	var paras []string
	var cur []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, " "))
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, " "))
	}
	return strings.Join(paras, "\n\n")
}

// summary is the first sentence of a description: up to a full stop
// followed by a space and a capital letter, so "e.g. a thing" doesn't end
// it.
func summary(description string) string {
	first, _, _ := strings.Cut(description, "\n\n")
	for i := 0; i+2 < len(first); i++ {
		if first[i] == '.' && first[i+1] == ' ' && first[i+2] >= 'A' && first[i+2] <= 'Z' {
			return first[:i+1]
		}
	}
	return first
}

// deprecated reports whether fd is marked deprecated, which a flattened
// message's subfield then gets no flag for.
func deprecated(fd protoreflect.FieldDescriptor) bool {
	opts, ok := fd.Options().(*descriptorpb.FieldOptions)
	return ok && opts.GetDeprecated()
}

// identifier reports whether fd is google.api.field_behavior IDENTIFIER,
// which the server sets on create (https://google.aip.dev/203#identifier),
// so a Create method's flattened message gets no flag for it.
func identifier(fd protoreflect.FieldDescriptor) bool {
	return slices.Contains(behaviors(fd), annotations.FieldBehavior_IDENTIFIER)
}
