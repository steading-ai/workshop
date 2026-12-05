package cli

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/steading-ai/workshop/codec"
)

// The output modes.
const (
	JSON = "json"
	Text = "text"
)

// TextHook renders one message in text mode. Its lines are indented to the
// message's depth.
type TextHook func(m proto.Message) (string, error)

// Printer writes a command's results to stdout in the mode -o chose.
type Printer struct {
	out, err   io.Writer
	mode       string
	quiet      bool
	hooks      map[string]TextHook
	isTerminal func(io.Writer) bool
	ctx        context.Context
}

type printerKey struct{}

// PrinterFrom returns the Printer Run gave cmd.
func PrinterFrom(cmd *cobra.Command) *Printer {
	if p, ok := cmd.Context().Value(printerKey{}).(*Printer); ok {
		return p
	}
	panic("cli: PrinterFrom called on a command Run didn't start")
}

// Stdout returns the stdout Run gave cmd, for a command that writes a
// protocol rather than results, such as an MCP server on stdio. Inside Run,
// cmd.OutOrStdout() is stderr: cobra's own messages go there, and stdout
// carries only what the command writes. Like PrinterFrom, it panics on a
// command Run didn't start.
func Stdout(cmd *cobra.Command) io.Writer {
	return PrinterFrom(cmd).out
}

// Mode returns the output mode, JSON or Text.
func (p *Printer) Mode() string { return p.mode }

// Quiet reports whether --quiet was given.
func (p *Printer) Quiet() bool { return p.quiet }

// resolve settles the mode once flags are parsed.
func (p *Printer) resolve() error {
	switch p.mode {
	case JSON, Text:
		return nil
	case "":
		p.mode = JSON
		if p.isTerminal(p.out) {
			p.mode = Text
		}
		return nil
	}
	return usageError{fmt.Errorf("--output %q isn't json or text", p.mode)}
}

// Print writes msg: one compact JSON line in JSON mode, or aligned
// field: value lines in text mode. With --quiet it writes nothing.
func (p *Printer) Print(msg proto.Message) error {
	if p.quiet {
		return nil
	}
	if p.mode == JSON {
		data, err := codec.Marshal(msg)
		if err != nil {
			return err
		}
		_, err = p.out.Write(append(data, '\n'))
		return err
	}
	var b strings.Builder
	if err := p.message(&b, msg.ProtoReflect(), 0); err != nil {
		return err
	}
	_, err := io.WriteString(p.out, b.String())
	return err
}

// PrintLine writes msg as one compact JSON line in either mode, for a
// stream of messages, one per line. With --quiet it writes nothing.
func (p *Printer) PrintLine(msg proto.Message) error {
	if p.quiet {
		return nil
	}
	data, err := codec.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = p.out.Write(append(data, '\n'))
	return err
}

// Write writes data to stdout as it is, such as a schema, whatever the
// mode and --quiet.
func (p *Printer) Write(data []byte) error {
	_, err := p.out.Write(data)
	return err
}

// PrintMinted prints msg as Print does, and returns the idempotency key a
// runtime minted for the call under field: in JSON mode as a member of the
// object, unless msg sets a field of that name itself, and in text mode as
// a field: key line on stderr. With --quiet it writes only the stderr line.
func (p *Printer) PrintMinted(msg proto.Message, field, key string) error {
	if p.mode == Text || p.quiet {
		if err := p.Print(msg); err != nil {
			return err
		}
		_, err := fmt.Fprintf(p.err, "%s: %s\n", field, key)
		return err
	}
	data, err := codec.Marshal(msg)
	if err != nil {
		return err
	}
	r := msg.ProtoReflect()
	if fd := r.Descriptor().Fields().ByName(protoreflect.Name(field)); fd == nil || !r.Has(fd) {
		member, err := json.Marshal(map[string]string{field: key})
		if err != nil {
			return err
		}
		if string(data) == "{}" {
			data = member
		} else {
			data = append(append(data[:len(data)-1:len(data)-1], ','), member[1:]...)
		}
	}
	_, err = p.out.Write(append(data, '\n'))
	return err
}

const (
	indent     = "  "
	valuePunct = `,"`
	keyPunct   = `,":`
)

// message renders m at depth on lines of its own: its hook's text, {} when
// it has no populated field, or its fields.
func (p *Printer) message(b *strings.Builder, m protoreflect.Message, depth int) error {
	if _, ok := p.hooks[string(m.Descriptor().FullName())]; !ok && empty(m) {
		b.WriteString(strings.Repeat(indent, depth) + "{}\n")
		return nil
	}
	return p.text(b, m, depth)
}

// nested renders m as the value of name at depth: name: {} when it is
// empty and has no hook, otherwise name: and m one level deeper.
func (p *Printer) nested(b *strings.Builder, name string, m protoreflect.Message, depth int) error {
	pad := strings.Repeat(indent, depth)
	if _, ok := p.hooks[string(m.Descriptor().FullName())]; !ok && empty(m) {
		fmt.Fprintf(b, "%s%s: {}\n", pad, name)
		return nil
	}
	fmt.Fprintf(b, "%s%s:\n", pad, name)
	return p.text(b, m, depth+1)
}

func empty(m protoreflect.Message) bool {
	none := true
	m.Range(func(protoreflect.FieldDescriptor, protoreflect.Value) bool {
		none = false
		return false
	})
	return none
}

// text renders m's populated fields at depth, in declaration order: a
// scalar as name: value, with the values of one message aligned; a message
// or map as name: and its contents one level deeper; a repeated message as
// name: and each element after "- ".
func (p *Printer) text(b *strings.Builder, m protoreflect.Message, depth int) error {
	pad := strings.Repeat(indent, depth)
	if hook, ok := p.hooks[string(m.Descriptor().FullName())]; ok {
		s, err := hook(m.Interface())
		if err != nil {
			return err
		}
		for line := range strings.Lines(s) {
			b.WriteString(pad + line)
		}
		if s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
		return nil
	}
	fields := m.Descriptor().Fields()
	var set []protoreflect.FieldDescriptor
	width := 0
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !m.Has(fd) {
			continue
		}
		set = append(set, fd)
		if inline(fd) {
			width = max(width, len(fd.Name()))
		}
	}
	for _, fd := range set {
		name := string(fd.Name())
		v := m.Get(fd)
		switch {
		case inline(fd):
			s, err := scalar(fd, v)
			if err != nil {
				return err
			}
			fmt.Fprintf(b, "%s%-*s %s\n", pad, width+1, name+":", s)
		case fd.IsMap():
			fmt.Fprintf(b, "%s%s:\n", pad, name)
			if err := p.mapEntries(b, fd, v.Map(), depth+1); err != nil {
				return err
			}
		case fd.IsList():
			fmt.Fprintf(b, "%s%s:\n", pad, name)
			list := v.List()
			for i := range list.Len() {
				var elem strings.Builder
				if err := p.message(&elem, list.Get(i).Message(), 0); err != nil {
					return err
				}
				first := true
				for line := range strings.Lines(elem.String()) {
					prefix := indent
					if first {
						prefix, first = "- ", false
					}
					b.WriteString(pad + indent + prefix + line)
				}
			}
		default:
			if err := p.nested(b, name, v.Message(), depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Printer) mapEntries(b *strings.Builder, fd protoreflect.FieldDescriptor, m protoreflect.Map, depth int) error {
	pad := strings.Repeat(indent, depth)
	type entry struct {
		key protoreflect.MapKey
		val protoreflect.Value
	}
	var entries []entry
	width := 0
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		entries = append(entries, entry{k, v})
		width = max(width, len(plain(k.String(), keyPunct)))
		return true
	})
	slices.SortFunc(entries, func(a, b entry) int { return compareKeys(fd.MapKey().Kind(), a.key, b.key) })
	val := fd.MapValue()
	for _, e := range entries {
		key := plain(e.key.String(), keyPunct)
		if val.Message() != nil && !wellKnown(val.Message()) {
			if err := p.nested(b, key, e.val.Message(), depth); err != nil {
				return err
			}
			continue
		}
		s, err := single(val, e.val)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "%s%-*s %s\n", pad, width+1, key+":", s)
	}
	return nil
}

// compareKeys orders map keys by value: numbers numerically, false before
// true, and strings bytewise.
func compareKeys(kind protoreflect.Kind, a, b protoreflect.MapKey) int {
	switch kind {
	case protoreflect.BoolKind:
		return cmp.Compare(boolInt(a.Bool()), boolInt(b.Bool()))
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return cmp.Compare(a.Int(), b.Int())
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return cmp.Compare(a.Uint(), b.Uint())
	}
	return strings.Compare(a.String(), b.String())
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// plain returns s as written when it is non-empty, every rune is printable,
// and it has no leading or trailing space and none of punct, which could be
// mistaken for the rendering's own punctuation; otherwise it returns s
// quoted, as Go writes a string literal. A value's punct is a comma and a
// quote, which a list joins with; a map key's adds the colon after it.
func plain(s, punct string) string {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, punct) {
		return strconv.Quote(s)
	}
	for _, r := range s {
		if !strconv.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

// inline reports whether a field renders on its own line: a scalar, a
// well-known type, or a repeated one of those.
func inline(fd protoreflect.FieldDescriptor) bool {
	if fd.IsMap() {
		return false
	}
	return fd.Message() == nil || wellKnown(fd.Message())
}

func wellKnown(md protoreflect.MessageDescriptor) bool {
	return md.ParentFile().Package() == "google.protobuf"
}

// scalar renders a field's value, joining a repeated field's with ", ".
func scalar(fd protoreflect.FieldDescriptor, v protoreflect.Value) (string, error) {
	if !fd.IsList() {
		return single(fd, v)
	}
	list := v.List()
	parts := make([]string, list.Len())
	for i := range list.Len() {
		s, err := single(fd, list.Get(i))
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	return strings.Join(parts, ", "), nil
}

// single renders one value of fd's kind as the codec writes it, without
// JSON quoting.
func single(fd protoreflect.FieldDescriptor, v protoreflect.Value) (string, error) {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		if ev := fd.Enum().Values().ByNumber(v.Enum()); ev != nil {
			return codec.EnumName(ev), nil
		}
		return strconv.Itoa(int(v.Enum())), nil
	case protoreflect.BytesKind:
		return base64.StdEncoding.EncodeToString(v.Bytes()), nil
	case protoreflect.StringKind:
		return plain(v.String(), valuePunct), nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		data, err := codec.Marshal(v.Message().Interface())
		if err != nil {
			return "", err
		}
		if s, err := strconv.Unquote(string(data)); err == nil {
			return s, nil
		}
		return string(data), nil
	}
	return v.String(), nil
}
