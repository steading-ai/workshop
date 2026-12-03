package codec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// decoder decodes one message, strictly unless lenient.
type decoder struct {
	lenient bool
}

// maxDepth bounds how deeply objects and arrays nest. Each level of a
// recursive message re-reads the levels below it, so the bound also caps
// the decoding cost of a body.
const maxDepth = 100

func unmarshal(data []byte, m proto.Message, lenient bool) error {
	proto.Reset(m)
	if err := checkDepth(data); err != nil {
		return err
	}
	return decoder{lenient: lenient}.message("", data, m.ProtoReflect())
}

// checkDepth refuses JSON nested deeper than maxDepth, in one pass that
// skips string contents.
func checkDepth(data []byte) error {
	depth := 0
	inString, escaped := false, false
	for _, c := range data {
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{' || c == '[':
			depth++
			if depth > maxDepth {
				return errorf("", "nested more than %d levels deep", maxDepth)
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return nil
}

// field returns the path of a field below path.
func field(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func errorf(path, format string, args ...any) error {
	return &Error{Path: path, Message: fmt.Sprintf(format, args...)}
}

// members splits a JSON object into its members, in order, refusing a
// repeated name and anything after the object.
func members(path string, data []byte) ([]string, []json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, errorf(path, "invalid JSON: %v", err)
	}
	if tok != json.Delim('{') {
		return nil, nil, errorf(path, "want an object, got %s", kind(data))
	}
	var names []string
	var values []json.RawMessage
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, errorf(path, "invalid JSON: %v", err)
		}
		name, _ := tok.(string)
		if seen[name] {
			return nil, nil, errorf(field(path, name), "appears more than once")
		}
		seen[name] = true
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, errorf(field(path, name), "invalid JSON: %v", err)
		}
		names = append(names, name)
		values = append(values, v)
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, errorf(path, "invalid JSON: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, errorf(path, "unexpected data after the object")
	}
	return names, values, nil
}

// elements splits a JSON array into its elements.
func elements(path string, data []byte) ([]json.RawMessage, error) {
	var out []json.RawMessage
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errorf(path, "want an array, got %s", kind(data))
	}
	return out, nil
}

// kind names the JSON type of data for an error message.
func kind(data []byte) string {
	t := bytes.TrimSpace(data)
	if len(t) == 0 {
		return "nothing"
	}
	switch t[0] {
	case '{':
		return "an object"
	case '[':
		return "an array"
	case '"':
		return "a string"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	default:
		return "a number"
	}
}

func isNull(data []byte) bool { return string(bytes.TrimSpace(data)) == "null" }

// holdsNull reports whether null is a value of the field rather than its
// absence: a google.protobuf.Value or a NullValue.
func holdsNull(fd protoreflect.FieldDescriptor) bool {
	switch fd.Kind() {
	case protoreflect.MessageKind:
		return fd.Message().FullName() == "google.protobuf.Value"
	case protoreflect.EnumKind:
		return fd.Enum().FullName() == nullValueName
	}
	return false
}

func (d decoder) message(path string, data []byte, m protoreflect.Message) error {
	desc := m.Descriptor()
	switch {
	case desc.FullName() == fieldMaskName:
		return d.fieldMask(path, data, m)
	case wrappers[desc.FullName()]:
		fd := desc.Fields().ByNumber(1)
		v, err := d.singular(path, fd, data)
		if err != nil {
			return err
		}
		m.Set(fd, v)
		return nil
	case isWellKnown(desc):
		opts := protojson.UnmarshalOptions{DiscardUnknown: d.lenient}
		if err := opts.Unmarshal(data, m.Interface()); err != nil {
			return errorf(path, "invalid %s: %v", desc.FullName(), err)
		}
		return nil
	}
	names, values, err := members(path, data)
	if err != nil {
		return err
	}
	fields := desc.Fields()
	oneofs := map[protoreflect.FullName]string{}
	for i, name := range names {
		fd := fields.ByName(protoreflect.Name(name))
		if fd == nil {
			if d.lenient {
				continue
			}
			return errorf(path, "unknown field %q", name)
		}
		p := field(path, name)
		if isNull(values[i]) && !holdsNull(fd) {
			continue
		}
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			if other, ok := oneofs[o.FullName()]; ok {
				return errorf(p, "is in oneof %s with %s, which is also set", o.Name(), other)
			}
			oneofs[o.FullName()] = name
		}
		switch {
		case fd.IsList():
			err = d.list(p, fd, values[i], m.Mutable(fd).List())
		case fd.IsMap():
			err = d.mapField(p, fd, values[i], m.Mutable(fd).Map())
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			err = d.message(p, values[i], m.Mutable(fd).Message())
		default:
			var v protoreflect.Value
			v, err = d.singular(p, fd, values[i])
			if err == nil {
				m.Set(fd, v)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (d decoder) fieldMask(path string, data []byte, m protoreflect.Message) error {
	items, err := elements(path, data)
	if err != nil {
		return err
	}
	paths := m.Mutable(m.Descriptor().Fields().ByNumber(1)).List()
	for i, item := range items {
		var s string
		if isNull(item) || json.Unmarshal(item, &s) != nil {
			return errorf(fmt.Sprintf("%s[%d]", path, i), "want a field path string, got %s", kind(item))
		}
		paths.Append(protoreflect.ValueOfString(s))
	}
	return nil
}

func (d decoder) list(path string, fd protoreflect.FieldDescriptor, data []byte, list protoreflect.List) error {
	items, err := elements(path, data)
	if err != nil {
		return err
	}
	for i, item := range items {
		p := fmt.Sprintf("%s[%d]", path, i)
		if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
			if err := d.message(p, item, list.AppendMutable().Message()); err != nil {
				return err
			}
			continue
		}
		v, err := d.singular(p, fd, item)
		if err != nil {
			return err
		}
		list.Append(v)
	}
	return nil
}

func (d decoder) mapField(path string, fd protoreflect.FieldDescriptor, data []byte, m protoreflect.Map) error {
	names, values, err := members(path, data)
	if err != nil {
		return err
	}
	kd, vd := fd.MapKey(), fd.MapValue()
	for i, name := range names {
		p := fmt.Sprintf("%s[%q]", path, name)
		key, err := mapKey(p, kd, name)
		if err != nil {
			return err
		}
		if m.Has(key) {
			return errorf(p, "is the same key as another, %s", key.String())
		}
		if vd.Kind() == protoreflect.MessageKind || vd.Kind() == protoreflect.GroupKind {
			if err := d.message(p, values[i], m.Mutable(key).Message()); err != nil {
				return err
			}
			continue
		}
		v, err := d.singular(p, vd, values[i])
		if err != nil {
			return err
		}
		m.Set(key, v)
	}
	return nil
}

func mapKey(path string, fd protoreflect.FieldDescriptor, s string) (protoreflect.MapKey, error) {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(s).MapKey(), nil
	case protoreflect.BoolKind:
		switch s {
		case "true":
			return protoreflect.ValueOfBool(true).MapKey(), nil
		case "false":
			return protoreflect.ValueOfBool(false).MapKey(), nil
		}
		return protoreflect.MapKey{}, errorf(path, "want a key of true or false")
	default:
		v, err := integer(path, fd, s)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return v.MapKey(), nil
	}
}

// singular decodes one value of a field that isn't a message.
func (d decoder) singular(path string, fd protoreflect.FieldDescriptor, data []byte) (protoreflect.Value, error) {
	if isNull(data) && !holdsNull(fd) {
		return protoreflect.Value{}, errorf(path, "want a value, got null")
	}
	if fd.Kind() == protoreflect.EnumKind {
		return enumValue(path, fd.Enum(), data)
	}
	return d.scalar(path, fd, data)
}

func enumValue(path string, e protoreflect.EnumDescriptor, data []byte) (protoreflect.Value, error) {
	if e.FullName() == nullValueName && isNull(data) {
		return protoreflect.ValueOfEnum(0), nil
	}
	values := e.Values()
	var s string
	if json.Unmarshal(data, &s) == nil {
		for i := range values.Len() {
			v := values.Get(i)
			if s == EnumName(v) || s == string(v.Name()) {
				return protoreflect.ValueOfEnum(v.Number()), nil
			}
		}
		return protoreflect.Value{}, errorf(path, "invalid value %q: want one of %s", s, strings.Join(LegalEnumNames(e), ", "))
	}
	var n json.Number
	if json.Unmarshal(data, &n) == nil {
		// An open enum holds numbers it doesn't name, such as a value a
		// newer schema added.
		i, err := strconv.ParseInt(n.String(), 10, 32)
		if err == nil && (!e.IsClosed() || values.ByNumber(protoreflect.EnumNumber(i)) != nil) {
			return protoreflect.ValueOfEnum(protoreflect.EnumNumber(i)), nil
		}
		return protoreflect.Value{}, errorf(path, "invalid value %s: want one of %s", n, strings.Join(LegalEnumNames(e), ", "))
	}
	return protoreflect.Value{}, errorf(path, "want one of %s, got %s", strings.Join(LegalEnumNames(e), ", "), kind(data))
}

func (d decoder) scalar(path string, fd protoreflect.FieldDescriptor, data []byte) (protoreflect.Value, error) {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		var b bool
		if err := json.Unmarshal(data, &b); err != nil {
			return protoreflect.Value{}, errorf(path, "want true or false, got %s", kind(data))
		}
		return protoreflect.ValueOfBool(b), nil
	case protoreflect.StringKind:
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return protoreflect.Value{}, errorf(path, "want a string, got %s", kind(data))
		}
		return protoreflect.ValueOfString(s), nil
	case protoreflect.BytesKind:
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return protoreflect.Value{}, errorf(path, "want a base64 string, got %s", kind(data))
		}
		b, err := decodeBase64(s)
		if err != nil {
			return protoreflect.Value{}, errorf(path, "invalid base64: %v", err)
		}
		return protoreflect.ValueOfBytes(b), nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return float(path, fd, data)
	default:
		s, err := numberText(path, data)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return integer(path, fd, s)
	}
}

// numberText returns the text of a JSON number, or of a string holding
// one, as protobuf JSON accepts both for integers.
func numberText(path string, data []byte) (string, error) {
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", errorf(path, "invalid JSON: %v", err)
	}
	switch v := v.(type) {
	case json.Number:
		n = v
	case string:
		if !isNumber(v) {
			return "", errorf(path, "invalid number %q", v)
		}
		n = json.Number(v)
	default:
		return "", errorf(path, "want a number, got %s", kind(data))
	}
	return n.String(), nil
}

// isNumber reports whether s is a number in JSON's syntax, which leaves
// out Go's hex, underscore, sign and named forms.
func isNumber(s string) bool {
	if s == "" || (s[0] != '-' && (s[0] < '0' || s[0] > '9')) {
		return false
	}
	var n json.Number
	return json.Unmarshal([]byte(s), &n) == nil
}

// integer parses s for an integer field: a decimal integer, or a number
// in exponent or fractional form whose value is a whole number in range.
func integer(path string, fd protoreflect.FieldDescriptor, s string) (protoreflect.Value, error) {
	bits := 64
	switch fd.Kind() {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		bits = 32
	}
	signed := true
	switch fd.Kind() {
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		signed = false
	}
	if signed {
		i, err := strconv.ParseInt(s, 10, bits)
		if err != nil {
			f, ferr := strconv.ParseFloat(s, 64)
			if ferr != nil || f != math.Trunc(f) || f < -math.Pow(2, float64(bits-1)) || f >= math.Pow(2, float64(bits-1)) {
				return protoreflect.Value{}, errorf(path, "invalid integer %s for a %s", s, fd.Kind())
			}
			i = int64(f)
		}
		if bits == 32 {
			return protoreflect.ValueOfInt32(int32(i)), nil
		}
		return protoreflect.ValueOfInt64(i), nil
	}
	u, err := strconv.ParseUint(s, 10, bits)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil || f != math.Trunc(f) || f < 0 || f >= math.Pow(2, float64(bits)) {
			return protoreflect.Value{}, errorf(path, "invalid integer %s for a %s", s, fd.Kind())
		}
		u = uint64(f)
	}
	if bits == 32 {
		return protoreflect.ValueOfUint32(uint32(u)), nil
	}
	return protoreflect.ValueOfUint64(u), nil
}

func float(path string, fd protoreflect.FieldDescriptor, data []byte) (protoreflect.Value, error) {
	var s string
	if json.Unmarshal(data, &s) == nil {
		switch s {
		case "NaN":
			return floatValue(fd, math.NaN()), nil
		case "Infinity":
			return floatValue(fd, math.Inf(1)), nil
		case "-Infinity":
			return floatValue(fd, math.Inf(-1)), nil
		}
		if !isNumber(s) {
			return protoreflect.Value{}, errorf(path, "invalid number %q", s)
		}
	} else {
		var n json.Number
		if err := json.Unmarshal(data, &n); err != nil {
			return protoreflect.Value{}, errorf(path, "want a number, got %s", kind(data))
		}
		s = n.String()
	}
	bits := 64
	if fd.Kind() == protoreflect.FloatKind {
		bits = 32
	}
	f, err := strconv.ParseFloat(s, bits)
	if err != nil {
		return protoreflect.Value{}, errorf(path, "invalid number %q for a %s", s, fd.Kind())
	}
	return floatValue(fd, f), nil
}

func floatValue(fd protoreflect.FieldDescriptor, f float64) protoreflect.Value {
	if fd.Kind() == protoreflect.FloatKind {
		return protoreflect.ValueOfFloat32(float32(f))
	}
	return protoreflect.ValueOfFloat64(f)
}

// decodeBase64 accepts standard or URL-safe base64, padded or not, as
// protobuf JSON does.
func decodeBase64(s string) ([]byte, error) {
	enc := base64.StdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.URLEncoding
	}
	if len(s)%4 != 0 {
		enc = enc.WithPadding(base64.NoPadding)
	}
	return enc.DecodeString(s)
}
