// Package config loads a binary's configuration from a declared table of
// keys, each read from a command-line flag, then an environment variable,
// then its default. It reports where each value came from without showing
// a secret, and renders the table as a Markdown reference.
package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// Redacted stands in for a secret value wherever one would be shown.
const Redacted = "REDACTED"

// Key declares one configuration value.
type Key struct {
	// Name names the key and the field of the struct Load fills, through
	// the field's `config:"<name>"` tag. It is lower case, with words
	// joined by _.
	Name string
	// Env is the environment variable, by default the table's prefix, _,
	// and Name in upper case.
	Env string
	// Flag is the command-line flag, without dashes, or empty for a key no
	// flag sets.
	Flag string
	// Default is the value when neither the flag nor the environment
	// variable gives one, written as either would write it.
	Default string
	// Usage says what the key is, for the flag's help and the reference.
	Usage string
	// Secret keeps the value out of Sources and the reference.
	Secret bool
	// Former lists names the key had before: their environment variables
	// and flags still set it, with a warning naming the key.
	Former []string
}

// Table is a binary's keys, and the prefix of their environment variables.
type Table struct {
	Prefix string
	Keys   []Key
}

func (t Table) env(name string) string {
	return strings.ToUpper(t.Prefix + "_" + name)
}

// envOf returns k's environment variable.
func (t Table) envOf(k Key) string {
	if k.Env != "" {
		return k.Env
	}
	return t.env(k.Name)
}

func formerFlag(k Key, former string) string {
	if k.Flag == "" {
		return ""
	}
	return strings.ReplaceAll(former, "_", "-")
}

// ErrFlag reports a flag Bind can't define, because flags already has it.
var ErrFlag = errors.New("config: flag already defined")

// Bind defines a flag on flags for each key with one, and a hidden flag
// for each of its former names; Load reads only flags Bind defined. Every
// flag takes a value, so a boolean is set as --name=true, and Load parses
// it as the key's type, so a bad value is reported with the key. Bind
// defines nothing when one of the flags is already defined, by another key
// or an earlier Bind.
func Bind(t Table, flags *pflag.FlagSet) error {
	var names []string
	for _, k := range t.Keys {
		if k.Flag == "" {
			continue
		}
		names = append(names, k.Flag)
		for _, f := range k.Former {
			names = append(names, formerFlag(k, f))
		}
	}
	for i, name := range names {
		if flags.Lookup(name) != nil || slices.Contains(names[:i], name) {
			return fmt.Errorf("%w: --%s", ErrFlag, name)
		}
	}
	for _, k := range t.Keys {
		if k.Flag == "" {
			continue
		}
		def := k.Default
		if k.Secret {
			def = ""
		}
		flags.String(k.Flag, def, k.Usage)
		for _, f := range k.Former {
			name := formerFlag(k, f)
			flags.String(name, "", "")
			_ = flags.MarkHidden(name)
		}
	}
	return nil
}

// Source is where one key's value came from: "flag", "env:<NAME>" or
// "default", and the value, Redacted for a secret.
type Source struct {
	Key    string
	Source string
	Value  string
}

// Sources is every key's Source, in the table's order, and the warnings
// loading produced.
type Sources struct {
	Keys     []Source
	Warnings []string
}

// String renders the sources one key a line, as key=value (source).
func (s Sources) String() string {
	var b strings.Builder
	for _, src := range s.Keys {
		fmt.Fprintf(&b, "%s=%s (%s)\n", src.Key, src.Value, src.Source)
	}
	for _, w := range s.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	return b.String()
}

// ErrTable reports a table and struct that don't match.
var ErrTable = errors.New("config: table and struct disagree")

// Load fills a T from t: for each key, the flag if it was set non-empty on
// flags, else the environment variable if env gives a non-empty value,
// else the key's former names in the same order, else the default. flags
// and env may be nil. T's fields are matched to keys by their `config`
// tags, are exported, and may be a string, bool, int, int64, float64,
// time.Duration or []string, written comma-separated. A bool is true or
// false, and a duration needs a unit; an error names the key, the source
// and the bad value, or Redacted for a secret's.
func Load[T any](t Table, flags *pflag.FlagSet, env func(string) string) (T, Sources, error) {
	var out T
	var sources Sources
	if env == nil {
		env = func(string) string { return "" }
	}
	v := reflect.ValueOf(&out).Elem()
	if v.Kind() != reflect.Struct {
		return out, sources, fmt.Errorf("%w: %T isn't a struct", ErrTable, out)
	}
	fields, err := fieldsByTag(v)
	if err != nil {
		return out, sources, err
	}
	var errs []error
	declared := map[string]bool{}
	for _, k := range t.Keys {
		if declared[k.Name] {
			errs = append(errs, fmt.Errorf("%w: key %s is declared twice", ErrTable, k.Name))
			continue
		}
		declared[k.Name] = true
		field, ok := fields[k.Name]
		if !ok {
			errs = append(errs, fmt.Errorf("%w: key %s has no field tagged config:%q", ErrTable, k.Name, k.Name))
			continue
		}
		delete(fields, k.Name)
		raw, from, warning := t.lookup(k, flags, env)
		if warning != "" {
			sources.Warnings = append(sources.Warnings, warning)
		}
		shown := raw
		if k.Secret {
			shown = Redacted
		}
		if err := set(field, raw); err != nil {
			errs = append(errs, fmt.Errorf("config: key %s from %s: %q %w", k.Name, from, shown, err))
		}
		sources.Keys = append(sources.Keys, Source{Key: k.Name, Source: from, Value: shown})
	}
	for _, name := range sortedKeys(fields) {
		errs = append(errs, fmt.Errorf("%w: field tagged config:%q has no key", ErrTable, name))
	}
	return out, sources, errors.Join(errs...)
}

// lookup returns k's raw value and its source, with a warning when a former
// name supplied it.
func (t Table) lookup(k Key, flags *pflag.FlagSet, env func(string) string) (raw, from, warning string) {
	changed := func(name string) (string, bool) {
		if flags == nil || name == "" {
			return "", false
		}
		f := flags.Lookup(name)
		if f == nil || !f.Changed || f.Value.String() == "" {
			return "", false
		}
		return f.Value.String(), true
	}
	if val, ok := changed(k.Flag); ok {
		return val, "flag", ""
	}
	for _, f := range k.Former {
		if val, ok := changed(formerFlag(k, f)); ok {
			return val, "flag", fmt.Sprintf("flag --%s is now --%s (key %s)", formerFlag(k, f), k.Flag, k.Name)
		}
	}
	name := t.envOf(k)
	if val := env(name); val != "" {
		return val, "env:" + name, ""
	}
	for _, f := range k.Former {
		former := t.env(f)
		if val := env(former); val != "" {
			return val, "env:" + former, fmt.Sprintf("%s is now %s (key %s)", former, name, k.Name)
		}
	}
	return k.Default, "default", ""
}

func fieldsByTag(v reflect.Value) (map[string]reflect.Value, error) {
	fields := map[string]reflect.Value{}
	for i := range v.NumField() {
		tag, ok := v.Type().Field(i).Tag.Lookup("config")
		if !ok {
			continue
		}
		if _, dup := fields[tag]; dup {
			return nil, fmt.Errorf("%w: two fields tagged config:%q", ErrTable, tag)
		}
		if !v.Field(i).CanSet() {
			return nil, fmt.Errorf("%w: field %s tagged config:%q isn't exported", ErrTable, v.Type().Field(i).Name, tag)
		}
		fields[tag] = v.Field(i)
	}
	return fields, nil
}

var durationType = reflect.TypeFor[time.Duration]()

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// set parses raw into field by the field's type. An empty raw leaves the
// zero value. Its errors never hold raw, which may be a secret; they
// complete a sentence whose subject is the value.
func set(field reflect.Value, raw string) error {
	if raw == "" {
		return nil
	}
	if field.Type() == durationType {
		if _, err := strconv.ParseFloat(raw, 64); err == nil && raw != "0" {
			return errors.New("has no unit, such as s or ms")
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			return errors.New("isn't a duration, such as 30s")
		}
		field.SetInt(int64(d))
		return nil
	}
	switch field.Kind() {
	case reflect.String:
		field.SetString(raw)
	case reflect.Bool:
		switch raw {
		case "true":
			field.SetBool(true)
		case "false":
			field.SetBool(false)
		default:
			return errors.New("isn't true or false")
		}
	case reflect.Int, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		switch {
		case errors.Is(err, strconv.ErrRange) || err == nil && field.OverflowInt(n):
			return fmt.Errorf("is out of range for %s", field.Type())
		case err != nil:
			return errors.New("isn't an integer")
		}
		field.SetInt(n)
	case reflect.Float64:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return errors.New("isn't a number")
		}
		field.SetFloat(f)
	case reflect.Slice:
		if field.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("is for a field of type %s, which can't be configured", field.Type())
		}
		var parts []string
		for p := range strings.SplitSeq(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		field.Set(reflect.ValueOf(parts))
	default:
		return fmt.Errorf("is for a field of type %s, which can't be configured", field.Type())
	}
	return nil
}

// Reference renders t as a Markdown table, a row a key in the table's
// order: the key, its environment variable, its flag, its default, a
// secret's shown as Redacted, and its usage with any former names.
func Reference(t Table) string {
	var b strings.Builder
	b.WriteString("| Key | Environment | Flag | Default | Usage |\n|---|---|---|---|---|\n")
	code := func(s string) string {
		switch {
		case s == "":
			return ""
		case strings.Contains(s, "`"):
			return "`` " + s + " ``"
		}
		return "`" + s + "`"
	}
	cell := func(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
	for _, k := range t.Keys {
		flag, def := "", code(k.Default)
		if k.Flag != "" {
			flag = code("--" + k.Flag)
		}
		if k.Secret && k.Default != "" {
			def = Redacted
		}
		usage := k.Usage
		if len(k.Former) > 0 {
			usage += " Formerly " + strings.Join(k.Former, ", ") + "."
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", code(k.Name), code(t.envOf(k)), flag, cell(def), cell(usage))
	}
	return b.String()
}
