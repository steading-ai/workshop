package reconcile

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// span locates one managed section in a file: the marker lines and the
// content between them.
type span struct {
	// contentStart and contentEnd bound the bytes between the line holding
	// "gk:begin <id>" and the line holding "gk:end <id>".
	contentStart, contentEnd int
}

// sections finds every managed section in data. A marker is a line that
// is only "gk:begin <id>" or "gk:end <id>", optionally inside a line or
// block comment (see markerLine). Bytes are compared exactly, so a section
// whose line endings the repository converted to CRLF reads as edited. Markers must pair up: a begin without its
// end, an end without its begin, a section repeated, or one section opened
// inside another is an error naming the section and line.
func sections(data []byte) (map[string]span, error) {
	found := map[string]span{}
	var open string
	var openLine int
	var start int
	offset := 0
	for lineNo := 1; offset < len(data); lineNo++ {
		end := bytes.IndexByte(data[offset:], '\n')
		next := len(data)
		if end >= 0 {
			next = offset + end + 1
		}
		kind, id := marker(data[offset:next])
		switch kind {
		case "gk:begin":
			if open != "" {
				return nil, fmt.Errorf("line %d: section %q begins inside section %q, opened on line %d", lineNo, id, open, openLine)
			}
			if _, dup := found[id]; dup {
				return nil, fmt.Errorf("line %d: section %q appears more than once", lineNo, id)
			}
			open, openLine, start = id, lineNo, next
		case "gk:end":
			if open != id {
				return nil, fmt.Errorf("line %d: section %q ends without beginning", lineNo, id)
			}
			found[id] = span{contentStart: start, contentEnd: offset}
			open = ""
		}
		offset = next
	}
	if open != "" {
		return nil, fmt.Errorf("line %d: section %q never ends", openLine, open)
	}
	return found, nil
}

// markerLine matches a whole marker line: optional indentation, an
// optional comment opener, "gk:begin <id>" or "gk:end <id>", and an
// optional comment closer. Anchoring to the whole line keeps prose that
// mentions the syntax from being taken for a marker.
var markerLine = regexp.MustCompile(`^\s*(?:#|//|--|/\*|<!--)?\s*gk:(begin|end)\s+([A-Za-z0-9_.-]+?)\s*(?:-->|\*/)?\s*$`)

// marker reports whether line is a section marker, and which.
func marker(line []byte) (kind, id string) {
	m := markerLine.FindSubmatch(line)
	if m == nil {
		return "", ""
	}
	return "gk:" + string(m[1]), string(m[2])
}

// sectionContent returns the section's content in data, and whether the
// section is there.
func sectionContent(data []byte, id string) ([]byte, bool, error) {
	spans, err := sections(data)
	if err != nil {
		return nil, false, err
	}
	s, ok := spans[id]
	if !ok {
		return nil, false, nil
	}
	return data[s.contentStart:s.contentEnd], true, nil
}

// splice returns data with section id's content replaced by content, or
// with the section appended, markers included, when data lacks it. Every
// byte outside the section's markers is kept.
func splice(data []byte, filePath, id string, content []byte) ([]byte, error) {
	spans, err := sections(data)
	if err != nil {
		return nil, err
	}
	if s, ok := spans[id]; ok {
		out := make([]byte, 0, len(data)-(s.contentEnd-s.contentStart)+len(content))
		out = append(out, data[:s.contentStart]...)
		out = append(out, content...)
		return append(out, data[s.contentEnd:]...), nil
	}
	begin, end := markerLines(filePath, id)
	out := bytes.Clone(data)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, begin...)
	out = append(out, content...)
	return append(out, end...), nil
}

// markerLines returns the marker lines appended for a section, in the
// comment syntax the file's extension suggests.
func markerLines(filePath, id string) (begin, end string) {
	open, closing := "# ", ""
	switch strings.ToLower(path.Ext(filePath)) {
	case ".md", ".markdown", ".html", ".htm", ".xml", ".svg":
		open, closing = "<!-- ", " -->"
	case ".go", ".js", ".mjs", ".ts", ".tsx", ".jsx", ".c", ".h", ".cc", ".cpp", ".java", ".kt", ".rs", ".swift", ".proto", ".jsonc":
		open = "// "
	case ".css", ".scss":
		open, closing = "/* ", " */"
	case ".lua", ".sql":
		open = "-- "
	}
	return open + "gk:begin " + id + closing + "\n", open + "gk:end " + id + closing + "\n"
}

// withNewline returns content ending in a newline, so the end marker that
// follows it starts its own line.
func withNewline(content []byte) []byte {
	if len(content) == 0 || content[len(content)-1] == '\n' {
		return content
	}
	return append(bytes.Clone(content), '\n')
}
