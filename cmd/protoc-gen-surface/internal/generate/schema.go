package generate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/steading-ai/workshop/codec"
)

// draft is the JSON Schema dialect every schema declares.
const draft = "https://json-schema.org/draft/2020-12/schema"

// object is a JSON object that keeps its keys in insertion order, so
// generated schemas read top-down and are byte-identical run to run.
type object struct {
	keys []string
	vals map[string]any
}

func obj(kvs ...any) *object {
	o := &object{vals: map[string]any{}}
	for i := 0; i < len(kvs); i += 2 {
		o.set(kvs[i].(string), kvs[i+1])
	}
	return o
}

func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

// MarshalJSON writes the keys in insertion order.
func (o *object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		val, err := json.Marshal(o.vals[k])
		if err != nil {
			return nil, err
		}
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// encode renders a schema as indented JSON ending in a newline.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// schemas builds the JSON Schema of a message in one of two forms. The
// input form is what a caller may send: no OUTPUT_ONLY fields, REQUIRED
// fields required, and no other properties, as the server codec refuses
// unknown fields. The output form is what a server returns: every field,
// none required.
type schemas struct {
	input bool
	defs  map[string]*object
}

func newSchemas(input bool) *schemas {
	return &schemas{input: input, defs: map[string]*object{}}
}

// document returns root as a complete schema document, titled title, with
// the definitions of every message it reaches.
func (s *schemas) document(title string, root *object) *object {
	doc := obj("$schema", draft, "title", title)
	for _, k := range root.keys {
		doc.set(k, root.vals[k])
	}
	if len(s.defs) > 0 {
		defs := obj()
		for _, name := range slices.Sorted(maps.Keys(s.defs)) {
			defs.set(name, s.defs[name])
		}
		doc.set("$defs", defs)
	}
	return doc
}

// message returns the object schema of md itself.
func (s *schemas) message(md protoreflect.MessageDescriptor) *object {
	o := obj("type", "object")
	if d := describe(md); d != "" {
		o.set("description", d)
	}
	props := obj()
	var req []string
	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if s.input && outputOnly(fd) {
			continue
		}
		props.set(string(fd.Name()), s.field(fd))
		if s.input && required(fd) {
			req = append(req, string(fd.Name()))
		}
	}
	o.set("properties", props)
	if len(req) > 0 {
		o.set("required", req)
	}
	if s.input {
		o.set("additionalProperties", false)
	}
	return o
}

// ref returns a reference to md's definition, defining it on first use.
func (s *schemas) ref(md protoreflect.MessageDescriptor) *object {
	name := string(md.FullName())
	if _, ok := s.defs[name]; !ok {
		s.defs[name] = obj()
		def := s.message(md)
		*s.defs[name] = *def
	}
	return obj("$ref", "#/$defs/"+name)
}

func (s *schemas) field(fd protoreflect.FieldDescriptor) *object {
	var o *object
	switch {
	case fd.IsMap():
		o = obj("type", "object")
		if p := keyPattern(fd.MapKey().Kind()); p != "" {
			o.set("propertyNames", obj("pattern", p))
		}
		o.set("additionalProperties", s.singular(fd.MapValue()))
	case fd.IsList():
		o = obj("type", "array", "items", s.singular(fd))
	default:
		o = s.singular(fd)
	}
	if d := describe(fd); d != "" {
		withDescription := obj("description", d)
		for _, k := range o.keys {
			withDescription.set(k, o.vals[k])
		}
		o = withDescription
	}
	return o
}

func keyPattern(k protoreflect.Kind) string {
	switch k {
	case protoreflect.BoolKind:
		return "^(true|false)$"
	case protoreflect.StringKind:
		return ""
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "^[0-9]+$"
	}
	return "^-?[0-9]+$"
}

func (s *schemas) singular(fd protoreflect.FieldDescriptor) *object {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return s.messageValue(fd.Message())
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == "google.protobuf.NullValue" {
			return obj("type", "null")
		}
		if s.input {
			return obj("type", "string", "enum", codec.LegalEnumNames(fd.Enum()))
		}
		// The codec writes a number an open enum doesn't name as a number.
		return obj("anyOf", []any{
			obj("type", "string", "enum", enumNames(fd.Enum())),
			obj("type", "integer"),
		})
	}
	return s.scalar(fd.Kind())
}

// scalar is the schema of a scalar value. The output form also admits the
// strings the codec writes for a 64-bit integer a float64 can't hold
// exactly (codec.MarshalNumeric) and for a float that isn't finite.
func (s *schemas) scalar(k protoreflect.Kind) *object {
	if !s.input {
		switch k {
		case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
			return obj("type", []string{"integer", "string"}, "pattern", "^-?[0-9]+$")
		case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
			return obj("type", []string{"integer", "string"}, "minimum", 0, "pattern", "^[0-9]+$")
		case protoreflect.FloatKind, protoreflect.DoubleKind:
			return obj("anyOf", []any{obj("type", "number"), obj("enum", []string{"NaN", "Infinity", "-Infinity"})})
		}
	}
	return scalarType(k)
}

func scalarType(k protoreflect.Kind) *object {
	switch k {
	case protoreflect.BoolKind:
		return obj("type", "boolean")
	case protoreflect.StringKind:
		return obj("type", "string")
	case protoreflect.BytesKind:
		return obj("type", "string", "contentEncoding", "base64")
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return obj("type", "number")
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return obj("type", "integer", "minimum", 0)
	}
	return obj("type", "integer")
}

// wrappers are the well-known wrapper messages and the kind each wraps;
// the codec writes them as the value they hold.
var wrappers = map[protoreflect.FullName]protoreflect.Kind{
	"google.protobuf.DoubleValue": protoreflect.DoubleKind,
	"google.protobuf.FloatValue":  protoreflect.FloatKind,
	"google.protobuf.Int64Value":  protoreflect.Int64Kind,
	"google.protobuf.UInt64Value": protoreflect.Uint64Kind,
	"google.protobuf.Int32Value":  protoreflect.Int32Kind,
	"google.protobuf.UInt32Value": protoreflect.Uint32Kind,
	"google.protobuf.BoolValue":   protoreflect.BoolKind,
	"google.protobuf.StringValue": protoreflect.StringKind,
	"google.protobuf.BytesValue":  protoreflect.BytesKind,
}

// messageValue is the schema of a message-typed value: the codec's form
// of a well-known type, or a reference to the message's definition.
func (s *schemas) messageValue(md protoreflect.MessageDescriptor) *object {
	if k, ok := wrappers[md.FullName()]; ok {
		return s.scalar(k)
	}
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return obj("type", "string", "format", "date-time")
	case "google.protobuf.Duration":
		return obj("type", "string", "pattern", `^-?[0-9]+(\.[0-9]+)?s$`)
	case "google.protobuf.FieldMask":
		return obj("type", "array", "items", obj("type", "string"))
	case "google.protobuf.Struct":
		return obj("type", "object")
	case "google.protobuf.ListValue":
		return obj("type", "array")
	case "google.protobuf.Value":
		return obj()
	case "google.protobuf.Empty":
		return obj("type", "object", "additionalProperties", false)
	case "google.protobuf.Any":
		return obj("type", "object", "properties", obj("@type", obj("type", "string")), "required", []string{"@type"})
	}
	return s.ref(md)
}

// describe returns a descriptor's leading comment as prose.
func describe(d protoreflect.Descriptor) string {
	return prose(d.ParentFile().SourceLocations().ByDescriptor(d).LeadingComments)
}

// enumNames returns the short names of every value of e.
func enumNames(e protoreflect.EnumDescriptor) []string {
	values := e.Values()
	names := make([]string, values.Len())
	for i := range values.Len() {
		names[i] = codec.EnumName(values.Get(i))
	}
	return names
}
