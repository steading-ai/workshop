// Command foundationlock writes the foundation's .mise/mise.lock template
// from Workshop's own mise.lock, whose entries mise lock verified when
// Workshop pinned the tools. Each tool's entry renders only when the
// repository keeps the version the foundation pins, since an entry for
// another version would lock nothing.
//
// It runs as a devtool generator, from the repository root (devtool.toml).
package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const (
	source = "mise.lock"
	target = "foundation/files/tools/mise.lock"
)

// vars maps each tool the tools component pins, as mise.lock keys it, to
// the var that pins it.
var vars = map[string]string{
	`buf`:                  "buf",
	`"github:rvben/rumdl"`: "rumdl",
	`go`:                   "go",
	`golangci-lint`:        "golangci_lint",
	`hk`:                   "hk",
}

var (
	header  = regexp.MustCompile(`(?m)^\[\[tools\.(.+)\]\]$`)
	version = regexp.MustCompile(`(?m)^version = "([^"]+)"$`)
	format  = regexp.MustCompile(`(?m)^lockfile_version = [0-9]+$`)
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "foundationlock:", err)
		os.Exit(1)
	}
}

func run() error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	out, err := template(data)
	if err != nil {
		return err
	}
	return os.WriteFile(target, out, 0o644)
}

// template returns the .mise/mise.lock template for lock, Workshop's
// mise.lock.
func template(lock []byte) ([]byte, error) {
	if bytes.Contains(lock, []byte("{{")) {
		return nil, fmt.Errorf("%s holds {{, which the template would read as an action", source)
	}
	lv := format.Find(lock)
	if lv == nil {
		return nil, fmt.Errorf("%s has no lockfile_version", source)
	}
	var b strings.Builder
	b.WriteString("# Managed by the steading foundation's tools component: gk apply rewrites\n")
	b.WriteString("# this file. It locks the tools .mise/config.toml pins, with the entries\n")
	b.WriteString("# Workshop's mise.lock holds for them. A tool pinned at another version\n")
	b.WriteString("# has no entry here; pin and lock it in mise.toml.\n\n")
	b.Write(lv)
	b.WriteString("\n")
	starts := header.FindAllSubmatchIndex(lock, -1)
	seen := map[string]bool{}
	for i, m := range starts {
		end := len(lock)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		key := string(lock[m[2]:m[3]])
		name, ok := vars[key]
		if !ok {
			continue
		}
		block := bytes.TrimRight(lock[m[0]:end], "\n")
		v := version.FindSubmatch(block)
		if v == nil {
			return nil, fmt.Errorf("%s: %s has no version", source, key)
		}
		fmt.Fprintf(&b, "{{- if eq .%s %q}}\n\n%s\n{{- end}}\n", name, v[1], block)
		seen[key] = true
	}
	for key := range vars {
		if !seen[key] {
			return nil, fmt.Errorf("%s locks no %s", source, key)
		}
	}
	return []byte(b.String()), nil
}
