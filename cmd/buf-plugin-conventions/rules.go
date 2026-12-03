package main

import (
	"context"
	"strings"

	"buf.build/go/bufplugin/check"
	"buf.build/go/bufplugin/check/checkutil"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/surface"
)

// Rule IDs. They are stable: a consumer's lint exception names them.
const (
	Naming           = "API_NAMING"
	PaginationFields = "API_PAGINATION_FIELDS"
	IdempotencyKey   = "API_IDEMPOTENCY_KEY"
	Annotations      = "API_ANNOTATIONS"
	FieldComment     = "API_FIELD_COMMENT"
)

// Category is the category every rule is in.
const Category = "API"

// byConstruction opens the line of an IDEMPOTENT method's comment that
// says why it needs no request_id.
const byConstruction = "Idempotent by construction:"

// maxToolName is decision 1's longest derived tool name.
const maxToolName = 48

// Spec is the plugin's rules.
var Spec = &check.Spec{
	Categories: []*check.CategorySpec{{
		ID:      Category,
		Purpose: "Checks the API conventions of Workshop's docs/api-conventions.md.",
	}},
	Rules: []*check.RuleSpec{
		{
			ID:          Naming,
			CategoryIDs: []string{Category},
			Purpose:     "Checks that methods are VerbNoun, that reads are Get, List or Watch and marked NO_SIDE_EFFECTS, and that a tool's derived name fits.",
			Type:        check.RuleTypeLint,
			Handler:     methodRule(checkNaming),
		},
		{
			ID:          PaginationFields,
			CategoryIDs: []string{Category},
			Purpose:     "Checks that a List request has page_size and page_token and its response next_page_token.",
			Type:        check.RuleTypeLint,
			Handler:     methodRule(checkPagination),
		},
		{
			ID:          IdempotencyKey,
			CategoryIDs: []string{Category},
			Purpose:     "Checks that every method with side effects takes a string request_id.",
			Type:        check.RuleTypeLint,
			Handler:     methodRule(checkIdempotencyKey),
		},
		{
			ID:          Annotations,
			CategoryIDs: []string{Category},
			Purpose:     "Checks that reads aren't destructive and that a streaming tool sets stream_bound.",
			Type:        check.RuleTypeLint,
			Handler:     methodRule(checkAnnotations),
		},
		{
			ID:          FieldComment,
			CategoryIDs: []string{Category},
			Purpose:     "Checks that every field has a leading comment, except request_id and the page fields.",
			Type:        check.RuleTypeLint,
			Handler:     checkutil.NewFieldRuleHandler(checkFieldComment, checkutil.WithoutImports()),
		},
	},
}

type methodCheck func(w check.ResponseWriter, m protoreflect.MethodDescriptor)

// methodRule runs c on every method of the files being linted, except
// deprecated ones and those of a deprecated service.
func methodRule(c methodCheck) check.RuleHandler {
	return checkutil.NewMethodRuleHandler(func(_ context.Context, w check.ResponseWriter, _ check.Request, m protoreflect.MethodDescriptor) error {
		if deprecated(m) || deprecated(m.Parent()) {
			return nil
		}
		c(w, m)
		return nil
	}, checkutil.WithoutImports())
}

func deprecated(d protoreflect.Descriptor) bool {
	type deprecatable interface{ GetDeprecated() bool }
	o, ok := d.Options().(deprecatable)
	return ok && o.GetDeprecated()
}

func annotate(w check.ResponseWriter, d protoreflect.Descriptor, format string, args ...any) {
	w.AddAnnotation(check.WithDescriptor(d), check.WithMessagef(format, args...))
}

func level(m protoreflect.MethodDescriptor) descriptorpb.MethodOptions_IdempotencyLevel {
	o, _ := m.Options().(*descriptorpb.MethodOptions)
	return o.GetIdempotencyLevel()
}

func surfaceOf(m protoreflect.MethodDescriptor) *surfacev1.MethodSurface {
	o, _ := proto.GetExtension(m.Options(), surfacev1.E_Method).(*surfacev1.MethodSurface)
	return o
}

func serverStreaming(m protoreflect.MethodDescriptor) bool {
	return m.IsStreamingServer() && !m.IsStreamingClient()
}

// tool reports whether the generator makes m an MCP tool: a method marked
// INCLUDE always, one marked EXCLUDE never, and otherwise a unary method of
// a service whose mode isn't OPT_IN.
func tool(m protoreflect.MethodDescriptor) bool {
	switch surfaceOf(m).GetMcp() {
	case surfacev1.McpExposure_MCP_EXPOSURE_INCLUDE:
		return true
	case surfacev1.McpExposure_MCP_EXPOSURE_EXCLUDE:
		return false
	}
	s, _ := proto.GetExtension(m.Parent().Options(), surfacev1.E_Service).(*surfacev1.ServiceSurface)
	return s.GetMcpMode() != surfacev1.McpMode_MCP_MODE_OPT_IN && !m.IsStreamingClient() && !m.IsStreamingServer()
}

// verb is the first word of m's name, as written.
func verb(m protoreflect.MethodDescriptor) string {
	words := surface.Words(string(m.Name()))
	if len(words) == 0 {
		return ""
	}
	return string(m.Name())[:len(words[0])]
}

func checkNaming(w check.ResponseWriter, m protoreflect.MethodDescriptor) {
	name := string(m.Name())
	words := surface.Words(name)
	if len(words) < 2 || name[0] < 'A' || name[0] > 'Z' {
		annotate(w, m, "%s isn't VerbNoun: name a method with a verb and the noun it acts on, such as GetBuild or CancelJob.", name)
		return
	}
	read := level(m) == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
	switch v := verb(m); {
	case v == "Get" || v == "List":
		if m.IsStreamingClient() || m.IsStreamingServer() {
			annotate(w, m, "%s streams, but a %s is unary; a streaming read is Watch.", name, v)
		}
		if !read {
			annotate(w, m, "%s is a read, so mark it idempotency_level = NO_SIDE_EFFECTS.", name)
		}
	case v == "Watch":
		if !serverStreaming(m) {
			annotate(w, m, "%s must stream its responses and only its responses, as every Watch does.", name)
		}
		if !read {
			annotate(w, m, "%s is a read, so mark it idempotency_level = NO_SIDE_EFFECTS.", name)
		}
	case read && serverStreaming(m):
		annotate(w, m, "%s is a streaming read, so its verb is Watch.", name)
	case read:
		annotate(w, m, "%s is marked NO_SIDE_EFFECTS, so its verb is Get for one resource or List for a collection.", name)
	}
	if tool(m) {
		if t := surface.ToolName(name); len(t) > maxToolName {
			annotate(w, m, "%s derives the MCP tool name %q, longer than %d characters; shorten the method name.", name, t, maxToolName)
		}
	}
}

// field returns message md's singular field name of kind k, or nil.
func field(md protoreflect.MessageDescriptor, name string, k protoreflect.Kind) protoreflect.FieldDescriptor {
	fd := md.Fields().ByName(protoreflect.Name(name))
	if fd == nil || fd.Kind() != k || fd.Cardinality() == protoreflect.Repeated {
		return nil
	}
	return fd
}

func checkPagination(w check.ResponseWriter, m protoreflect.MethodDescriptor) {
	if verb(m) != "List" {
		return
	}
	for _, f := range []struct {
		md   protoreflect.MessageDescriptor
		name string
		kind protoreflect.Kind
	}{
		{m.Input(), "page_size", protoreflect.Int32Kind},
		{m.Input(), "page_token", protoreflect.StringKind},
		{m.Output(), "next_page_token", protoreflect.StringKind},
	} {
		if field(f.md, f.name, f.kind) == nil {
			annotate(w, m, "%s is a List, so %s needs a singular %s %s.", m.Name(), f.md.Name(), f.kind, f.name)
		}
	}
}

func checkIdempotencyKey(w check.ResponseWriter, m protoreflect.MethodDescriptor) {
	switch level(m) {
	case descriptorpb.MethodOptions_NO_SIDE_EFFECTS:
		return
	case descriptorpb.MethodOptions_IDEMPOTENT:
		if comment := m.ParentFile().SourceLocations().ByDescriptor(m).LeadingComments; hasLine(comment, byConstruction) {
			return
		}
	}
	if field(m.Input(), "request_id", protoreflect.StringKind) == nil {
		annotate(w, m, "%s has side effects, so %s needs a singular string request_id; a method marked IDEMPOTENT may instead say why in a comment line starting %q.",
			m.Name(), m.Input().Name(), byConstruction)
	}
}

// hasLine reports whether a line of comment, trimmed, starts with prefix
// and says more after it.
func hasLine(comment, prefix string) bool {
	for line := range strings.SplitSeq(comment, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
		if ok && strings.TrimSpace(rest) != "" {
			return true
		}
	}
	return false
}

func checkAnnotations(w check.ResponseWriter, m protoreflect.MethodDescriptor) {
	s := surfaceOf(m)
	if s.GetDestructive() && level(m) == descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
		annotate(w, m, "%s is marked NO_SIDE_EFFECTS and destructive; a read can't destroy state.", m.Name())
	}
	if serverStreaming(m) && tool(m) && s.GetStreamBound() == 0 {
		annotate(w, m, "%s streams to an MCP tool without stream_bound, so a tool call could never return.", m.Name())
	}
}

// uncommented are the fields API_FIELD_COMMENT exempts: decisions 3 and 4
// fix what they mean.
var uncommented = map[protoreflect.Name]bool{
	"request_id": true, "page_size": true, "page_token": true, "next_page_token": true,
}

func checkFieldComment(_ context.Context, w check.ResponseWriter, _ check.Request, fd protoreflect.FieldDescriptor) error {
	if uncommented[fd.Name()] {
		return nil
	}
	if md, ok := fd.Parent().(protoreflect.MessageDescriptor); ok && md.IsMapEntry() {
		return nil
	}
	if strings.TrimSpace(fd.ParentFile().SourceLocations().ByDescriptor(fd).LeadingComments) == "" {
		annotate(w, fd, "%s has no leading comment; it becomes the CLI flag's help and the MCP schema's description.", fd.Name())
	}
	return nil
}
