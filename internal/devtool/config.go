// Package devtool implements Workshop's development commands: code
// generation and its staleness check, running specs by label, and cutting a
// local release into a file-system Go proxy. cmd/devtool wires them to a
// command line run as `go tool devtool`.
package devtool

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// ConfigFile is devtool's configuration, at the repository root.
const ConfigFile = "devtool.toml"

// Config is devtool.toml.
type Config struct {
	// Generators run in order by generate and check-generated.
	Generators []Generator `toml:"generator"`
	// Footprint is the MCP interface's byte budgets, which footprint
	// enforces.
	Footprint Budget `toml:"footprint"`
	// Test is the [test] table, which test reads.
	Test TestConfig `toml:"test"`
}

// TestConfig is the [test] table.
type TestConfig struct {
	// Labels are the spec labels test accepts besides unit and
	// integration, such as e2e.
	Labels []string `toml:"labels"`
}

// label is a spec label as Ginkgo's label filter takes one.
var label = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func (t TestConfig) check() error {
	for _, l := range t.Labels {
		if !label.MatchString(l) {
			return fmt.Errorf("%s: test label %q isn't lowercase letters, digits and hyphens, starting with a letter", ConfigFile, l)
		}
	}
	return nil
}

// Budget is the [footprint] table: limits, in bytes of compact JSON, on
// what an MCP interface puts in a model's context. Zero is no limit.
type Budget struct {
	// Total limits the model-visible bytes of every tool together.
	Total int `toml:"total"`
	// PerTool limits each tool's model-visible bytes.
	PerTool int `toml:"per_tool"`
	// Overrides replace PerTool for one tool each, as "tool=bytes".
	Overrides []string `toml:"overrides"`
	// Instructions limits the server's instructions.
	Instructions int `toml:"instructions"`
}

// ToolLimit returns the per-tool limit for the tool named, which an
// override sets and PerTool otherwise.
func (b Budget) ToolLimit(name string) (int, string) {
	for _, o := range b.Overrides {
		tool, n, _ := strings.Cut(o, "=")
		if tool == name {
			limit, _ := strconv.Atoi(n)
			return limit, "override " + o
		}
	}
	return b.PerTool, "per_tool"
}

func (b Budget) check() error {
	for _, k := range []struct {
		key string
		n   int
	}{{"total", b.Total}, {"per_tool", b.PerTool}, {"instructions", b.Instructions}} {
		if k.n < 0 {
			return fmt.Errorf("%s: footprint.%s is %d; a budget is a byte count, or 0 for none", ConfigFile, k.key, k.n)
		}
	}
	seen := map[string]bool{}
	for _, o := range b.Overrides {
		tool, n, ok := strings.Cut(o, "=")
		limit, err := strconv.Atoi(n)
		if !ok || tool == "" || err != nil || limit < 0 {
			return fmt.Errorf("%s: footprint override %q isn't tool=bytes", ConfigFile, o)
		}
		if seen[tool] {
			return fmt.Errorf("%s: footprint overrides %s twice", ConfigFile, tool)
		}
		seen[tool] = true
	}
	return nil
}

// Generator is one code generator: a command run from the repository root.
type Generator struct {
	Name string   `toml:"name"`
	Run  []string `toml:"run"`
}

// LoadConfig reads root's devtool.toml. An unknown key is an error that
// names it.
func LoadConfig(root string) (Config, error) {
	return LoadConfigFile(filepath.Join(root, ConfigFile))
}

// LoadConfigFile reads the devtool configuration at path.
func LoadConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(data)
}

// ParseConfig decodes devtool.toml.
func ParseConfig(data []byte) (Config, error) {
	var c Config
	dec := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) && len(strict.Errors) > 0 {
			e := strict.Errors[0]
			row, _ := e.Position()
			return Config{}, fmt.Errorf("%s:%d: unknown key %q", ConfigFile, row, strings.Join(e.Key(), "."))
		}
		var decodeErr *toml.DecodeError
		if errors.As(err, &decodeErr) {
			row, _ := decodeErr.Position()
			return Config{}, fmt.Errorf("%s:%d: %s", ConfigFile, row, decodeErr.Error())
		}
		return Config{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	for i, g := range c.Generators {
		if g.Name == "" {
			return Config{}, fmt.Errorf("%s: generator %d has no name", ConfigFile, i+1)
		}
		if len(g.Run) == 0 {
			return Config{}, fmt.Errorf("%s: generator %q has no run command", ConfigFile, g.Name)
		}
	}
	if err := c.Footprint.check(); err != nil {
		return Config{}, err
	}
	if err := c.Test.check(); err != nil {
		return Config{}, err
	}
	return c, nil
}
