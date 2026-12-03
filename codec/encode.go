package codec

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strconv"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Well-known types the codec encodes itself rather than through protojson.
const (
	fieldMaskName = "google.protobuf.FieldMask"
	nullValueName = "google.protobuf.NullValue"
)

// wrappers are the well-known wrapper messages, encoded as their value.
var wrappers = map[protoreflect.FullName]bool{
	"google.protobuf.DoubleValue": true, "google.protobuf.FloatValue": true,
	"google.protobuf.Int64Value": true, "google.protobuf.UInt64Value": true,
	"google.protobuf.Int32Value": true, "google.protobuf.UInt32Value": true,
	"google.protobuf.BoolValue": true, "google.protobuf.StringValue": true,
	"google.protobuf.BytesValue": true,
}

// isWellKnown reports whether protojson encodes the message rather than
// the codec: the well-known types other than FieldMask and the wrappers,
// whose JSON form protobuf fixes.
func isWellKnown(m protoreflect.MessageDescriptor) bool {
	name := m.FullName()
	return name.Parent() == "google.protobuf" && name != fieldMaskName && !wrappers[name]
}

func encodeMessage(b *bytes.Buffer, m protoreflect.Message) error {
	d := m.Descriptor()
	switch {
	case d.FullName() == fieldMaskName:
		paths := m.Get(d.Fields().ByNumber(1)).List()
		b.WriteByte('[')
		for i := range paths.Len() {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, paths.Get(i).String())
		}
		b.WriteByte(']')
		return nil
	case wrappers[d.FullName()]:
		fd := d.Fields().ByNumber(1)
		return encodeScalar(b, fd, m.Get(fd))
	case isWellKnown(d):
		data, err := protojson.Marshal(m.Interface())
		if err != nil {
			return err
		}
		// protojson varies its whitespace from one binary to another.
		return json.Compact(b, data)
	}
	b.WriteByte('{')
	first := true
	fields := d.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		v := m.Get(fd)
		switch {
		case fd.IsList():
			if v.List().Len() == 0 {
				continue
			}
		case fd.IsMap():
			if v.Map().Len() == 0 {
				continue
			}
		case !m.Has(fd):
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		writeString(b, string(fd.Name()))
		b.WriteByte(':')
		if err := encodeField(b, fd, v); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

func encodeField(b *bytes.Buffer, fd protoreflect.FieldDescriptor, v protoreflect.Value) error {
	switch {
	case fd.IsList():
		list := v.List()
		b.WriteByte('[')
		for i := range list.Len() {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeSingular(b, fd, list.Get(i)); err != nil {
				return err
			}
		}
		b.WriteByte(']')
		return nil
	case fd.IsMap():
		return encodeMap(b, fd, v.Map())
	default:
		return encodeSingular(b, fd, v)
	}
}

func encodeMap(b *bytes.Buffer, fd protoreflect.FieldDescriptor, m protoreflect.Map) error {
	keys := make([]protoreflect.MapKey, 0, m.Len())
	m.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool {
		keys = append(keys, k)
		return true
	})
	slices.SortFunc(keys, compareKeys)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		writeString(b, k.String())
		b.WriteByte(':')
		if err := encodeSingular(b, fd.MapValue(), m.Get(k)); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

// compareKeys orders map keys by value: numerically, false before true, or
// by string.
func compareKeys(a, b protoreflect.MapKey) int {
	switch av := a.Interface().(type) {
	case bool:
		bv := b.Bool()
		switch {
		case av == bv:
			return 0
		case !av:
			return -1
		default:
			return 1
		}
	case int32, int64:
		return cmp.Compare(a.Int(), b.Int())
	case uint32, uint64:
		return cmp.Compare(a.Uint(), b.Uint())
	default:
		return cmp.Compare(a.String(), b.String())
	}
}

func encodeSingular(b *bytes.Buffer, fd protoreflect.FieldDescriptor, v protoreflect.Value) error {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return encodeMessage(b, v.Message())
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == nullValueName {
			b.WriteString("null")
			return nil
		}
		if ev := fd.Enum().Values().ByNumber(v.Enum()); ev != nil {
			writeString(b, EnumName(ev))
			return nil
		}
		b.WriteString(strconv.FormatInt(int64(v.Enum()), 10))
		return nil
	default:
		return encodeScalar(b, fd, v)
	}
}

func encodeScalar(b *bytes.Buffer, fd protoreflect.FieldDescriptor, v protoreflect.Value) error {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		b.WriteString(strconv.FormatBool(v.Bool()))
	case protoreflect.StringKind:
		writeString(b, v.String())
	case protoreflect.BytesKind:
		writeString(b, base64.StdEncoding.EncodeToString(v.Bytes()))
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		b.WriteString(strconv.FormatInt(v.Int(), 10))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		b.WriteString(strconv.FormatUint(v.Uint(), 10))
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		b.Write(MarshalNumeric(v.Int()))
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		b.Write(MarshalNumeric(v.Uint()))
	case protoreflect.FloatKind:
		writeFloat(b, v.Float(), 32)
	case protoreflect.DoubleKind:
		writeFloat(b, v.Float(), 64)
	default:
		return &Error{Path: string(fd.Name()), Message: "cannot encode a " + fd.Kind().String()}
	}
	return nil
}

// writeFloat writes f as protobuf JSON does: NaN and the infinities as
// strings, which JSON numbers can't hold.
func writeFloat(b *bytes.Buffer, f float64, bits int) {
	switch {
	case math.IsNaN(f):
		b.WriteString(`"NaN"`)
	case math.IsInf(f, 1):
		b.WriteString(`"Infinity"`)
	case math.IsInf(f, -1):
		b.WriteString(`"-Infinity"`)
	default:
		b.WriteString(strconv.FormatFloat(f, 'g', -1, bits))
	}
}

// writeString writes s as a JSON string, leaving <, > and & as they are.
func writeString(b *bytes.Buffer, s string) {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	// Encode ends the value with a newline.
	b.Truncate(b.Len() - 1)
}
