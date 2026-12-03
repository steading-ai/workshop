// Package manifest reads and writes the two files a consuming repository
// keeps at its root:
//
//   - groundskeeper.toml, the manifest, written by people: the foundation,
//     the selected components, var values and exceptions;
//   - groundskeeper.lock, the lock, written only by the engine: the
//     foundation version applied and, for every path it owns, the class,
//     the component and the SHA-256 of the content it last wrote.
//
// A manifest looks like:
//
//	foundation = "acme"
//	components = ["editor", "lint"]
//
//	[vars]
//	indent = "2"
//
//	[[exceptions]]
//	rule = "lint-config"
//	path = "legacy/.golangci.yml"
//	reason = "migrating in a later change"
package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// FileName is the manifest's name at the repository root.
const FileName = "groundskeeper.toml"

// Manifest is what a repository chose from a foundation.
type Manifest struct {
	// Foundation names the foundation the repository adopts.
	Foundation string `toml:"foundation"`
	// Components lists the adopted components by name.
	Components []string `toml:"components"`
	// Vars gives values for the components' vars.
	Vars map[string]string `toml:"vars,omitempty"`
	// Exceptions excuse paths from a rule.
	Exceptions []Exception `toml:"exceptions,omitempty"`
}

// Exception excuses a path, or the whole repository when Path is empty, from
// one rule. A reason is required, so every exception explains itself.
type Exception struct {
	Rule   string `toml:"rule"`
	Path   string `toml:"path,omitempty"`
	Reason string `toml:"reason"`
}

// Parse decodes and checks a manifest. An unknown key, a duplicate key, a
// missing foundation, a component listed twice, and an exception without a
// rule or a reason are all errors. Each error names its line where the
// decoder knows it, and all of them are reported together.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	if err := decode(FileName, data, &m); err != nil {
		return Manifest{}, err
	}
	var errs []error
	if m.Foundation == "" {
		errs = append(errs, fmt.Errorf("%s: foundation is required", FileName))
	}
	seen := map[string]bool{}
	for _, c := range m.Components {
		if seen[c] {
			errs = append(errs, fmt.Errorf("%s: component %q is listed more than once", FileName, c))
		}
		seen[c] = true
	}
	for i, e := range m.Exceptions {
		if e.Rule == "" {
			errs = append(errs, fmt.Errorf("%s: exceptions[%d] needs a rule", FileName, i))
		}
		if strings.TrimSpace(e.Reason) == "" {
			errs = append(errs, fmt.Errorf("%s: exceptions[%d] (rule %q) needs a reason", FileName, i, e.Rule))
		}
	}
	if len(errs) > 0 {
		return Manifest{}, errors.Join(errs...)
	}
	return m, nil
}

// Marshal encodes the manifest as TOML that Parse reads back to an equal
// manifest, except that a nil slice or map may come back empty.
// Map keys are written in sorted order, so the output is stable.
func (m Manifest) Marshal() []byte {
	out, err := toml.Marshal(m)
	if err != nil {
		// Every field is a string, a slice of strings, a map of strings
		// or a slice of structs of strings, which always encode.
		panic(fmt.Sprintf("manifest: encode manifest: %v", err))
	}
	return out
}

// decode strictly decodes data into v, turning go-toml's errors into ones
// that name the file, the line and, for unknown keys, the key.
func decode(file string, data []byte, v any) error {
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		return nil
	}

	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		errs := make([]error, 0, len(strict.Errors))
		for i := range strict.Errors {
			de := &strict.Errors[i]
			line, _ := de.Position()
			errs = append(errs, fmt.Errorf("%s:%d: unknown key %s", file, line, strings.Join(de.Key(), ".")))
		}
		return errors.Join(errs...)
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		line, _ := de.Position()
		return fmt.Errorf("%s:%d: %s", file, line, strings.TrimPrefix(de.Error(), "toml: "))
	}
	return fmt.Errorf("%s: %w", file, err)
}
