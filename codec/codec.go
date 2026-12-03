// Package codec is the JSON form of protobuf messages that Steading servers,
// generated CLIs and generated MCP tools all exchange, so a model reads and
// writes one spelling everywhere:
//
//   - fields keep their proto names, such as update_mask;
//   - an enum value is its short lowercase name, so PRIORITY_P2 of enum
//     Priority is "p2", and is read as that, as its full name or as its
//     number;
//   - an int64 or uint64 is a JSON number when a float64 holds it exactly,
//     and a string otherwise (MarshalNumeric);
//   - a google.protobuf.FieldMask is an array of proto field names;
//   - the other well-known types, such as Timestamp, Struct and Any, keep
//     their protobuf JSON form, camel-case names included
//     (https://protobuf.dev/programming-guides/json/).
//
// A server decodes strictly: an unknown field is an error naming it, since
// a patch applied by field mask would otherwise erase what a misspelt field
// meant to set (WR8 in docs/requirements.md). A client decodes leniently,
// ignoring fields a newer server added.
package codec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Marshal returns m's JSON form. Map entries are sorted by key, so equal
// messages produce equal bytes.
func Marshal(m proto.Message) ([]byte, error) {
	var b bytes.Buffer
	if err := encodeMessage(&b, m.ProtoReflect()); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Unmarshal decodes data into m strictly: an unknown field is an error.
// Every error is an *Error naming the field's path.
//
// Both Unmarshal and UnmarshalLenient refuse a field or map key given
// twice, null for an element, and JSON nested more than 100 levels deep.
func Unmarshal(data []byte, m proto.Message) error {
	return unmarshal(data, m, false)
}

// UnmarshalLenient decodes data into m, ignoring unknown fields.
func UnmarshalLenient(data []byte, m proto.Message) error {
	return unmarshal(data, m, true)
}

// Error is a decode error at one field.
type Error struct {
	// Path locates the field, such as child.priority or labels[2]; it is
	// empty for the message itself.
	Path string
	// Message says what is wrong with it.
	Message string
}

func (e *Error) Error() string {
	if e.Path == "" {
		return e.Message
	}
	return e.Path + ": " + e.Message
}

// MarshalNumeric returns v as a JSON number when a float64 holds it
// exactly, so a reader that parses every number as a float64 reads the
// same value, and as a JSON string otherwise.
func MarshalNumeric[T int64 | uint64](v T) []byte {
	var exact bool
	switch v := any(v).(type) {
	case int64:
		// float64(v) rounds; 2^63 itself doesn't fit an int64.
		f := float64(v)
		exact = f < 9223372036854775808.0 && int64(f) == v
	case uint64:
		f := float64(v)
		exact = f < 18446744073709551616.0 && uint64(f) == v
	}
	s := fmt.Sprint(v)
	if exact {
		return []byte(s)
	}
	return []byte(strconv.Quote(s))
}

// EnumName returns an enum value's short name: its name without the
// enum's upper-snake prefix, in lower case, so PRIORITY_P2 of enum
// Priority is "p2". A value whose name lacks the prefix is only lowered.
func EnumName(v protoreflect.EnumValueDescriptor) string {
	name := string(v.Name())
	return strings.ToLower(strings.TrimPrefix(name, enumPrefix(v.Parent().(protoreflect.EnumDescriptor))))
}

// enumPrefix is the upper-snake form of the enum's name plus an
// underscore: PRIORITY_ for Priority, JOB_STATE_ for JobState, HTTP_METHOD_
// for HTTPMethod. A word starts at an upper-case letter that follows a
// lower-case letter or digit, or that precedes a lower-case letter after
// another upper-case one.
func enumPrefix(e protoreflect.EnumDescriptor) string {
	name := []rune(string(e.Name()))
	var b strings.Builder
	for i, r := range name {
		if i > 0 && isUpper(r) {
			prev := name[i-1]
			nextLower := i+1 < len(name) && isLower(name[i+1])
			if isLower(prev) || isDigit(prev) || (isUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(r)
	}
	return strings.ToUpper(b.String()) + "_"
}

func isUpper(r rune) bool { return r >= 'A' && r <= 'Z' }
func isLower(r rune) bool { return r >= 'a' && r <= 'z' }
func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// legalEnumNames returns the short names a caller may send, leaving out a
// zero value named *_UNSPECIFIED, which only stands for "not set".
func legalEnumNames(e protoreflect.EnumDescriptor) []string {
	var names []string
	values := e.Values()
	for i := range values.Len() {
		v := values.Get(i)
		if v.Number() == 0 && strings.HasSuffix(string(v.Name()), "_UNSPECIFIED") {
			continue
		}
		names = append(names, EnumName(v))
	}
	return names
}

// Codec is a Connect codec for the JSON form. Its name is "json", so it
// replaces Connect's own JSON codec when registered with
// connecthttp.WithCodecs.
type Codec struct {
	lenient bool
}

var _ connect.StableCodec = (*Codec)(nil)

// Server returns the codec a server registers: it refuses an unknown field
// with invalid_argument, naming the field.
func Server() *Codec { return &Codec{} }

// Client returns the codec a client registers: it ignores unknown fields.
func Client() *Codec { return &Codec{lenient: true} }

// Name returns "json".
func (c *Codec) Name() string { return connect.CodecNameJSON }

// IsBinary reports false.
func (c *Codec) IsBinary() bool { return false }

// MarshalWrite writes msg's JSON form to dst.
func (c *Codec) MarshalWrite(_ context.Context, dst io.Writer, msg any) error {
	m, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("codec: %T is not a protobuf message", msg)
	}
	data, err := Marshal(m)
	if err != nil {
		return err
	}
	_, err = dst.Write(data)
	return err
}

// MarshalWriteStable writes msg's JSON form, which is already
// deterministic.
func (c *Codec) MarshalWriteStable(ctx context.Context, dst io.Writer, msg any) error {
	return c.MarshalWrite(ctx, dst, msg)
}

// UnmarshalRead decodes one message from src into msg. A decode error is
// invalid_argument, with a message naming the field.
func (c *Codec) UnmarshalRead(_ context.Context, src io.Reader, msg any) error {
	m, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("codec: %T is not a protobuf message", msg)
	}
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	if err := unmarshal(data, m, c.lenient); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	return nil
}
