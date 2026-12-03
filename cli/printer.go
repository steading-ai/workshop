package cli

import (
	"encoding/base64"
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
	out        io.Writer
	mode       string
	quiet      bool
	hooks      map[string]TextHook
	isTerminal func(io.Writer) bool
}

type printerKey struct{}

// PrinterFrom returns the Printer Run gave cmd.
func PrinterFrom(cmd *cobra.Command) *Printer {
	if p, ok := cmd.Context().Value(printerKey{}).(*Printer); ok {
		return p
	}
	panic("cli: PrinterFrom called on a command Run didn't start")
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
	if err := p.text(&b, msg.ProtoReflect(), 0); err != nil {
		return err
	}
	_, err := io.WriteString(p.out, b.String())
	return err
}

const indent = "  "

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
				if err := p.text(&elem, list.Get(i).Message(), 0); err != nil {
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
			fmt.Fprintf(b, "%s%s:\n", pad, name)
			if err := p.text(b, v.Message(), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Printer) mapEntries(b *strings.Builder, fd protoreflect.FieldDescriptor, m protoreflect.Map, depth int) error {
	pad := strings.Repeat(indent, depth)
	type entry struct {
		key string
		val protoreflect.Value
	}
	var entries []entry
	width := 0
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		entries = append(entries, entry{k.String(), v})
		width = max(width, len(k.String()))
		return true
	})
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.key, b.key) })
	val := fd.MapValue()
	for _, e := range entries {
		if val.Message() != nil && !wellKnown(val.Message()) {
			fmt.Fprintf(b, "%s%s:\n", pad, e.key)
			if err := p.text(b, e.val.Message(), depth+1); err != nil {
				return err
			}
			continue
		}
		s, err := single(val, e.val)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "%s%-*s %s\n", pad, width+1, e.key+":", s)
	}
	return nil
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
		return v.String(), nil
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
