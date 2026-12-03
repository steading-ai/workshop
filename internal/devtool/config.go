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

	"github.com/pelletier/go-toml/v2"
)

// ConfigFile is devtool's configuration, at the repository root.
const ConfigFile = "devtool.toml"

// Config is devtool.toml.
type Config struct {
	// Generators run in order by generate and check-generated.
	Generators []Generator `toml:"generator"`
}

// Generator is one code generator: a command run from the repository root.
type Generator struct {
	Name string   `toml:"name"`
	Run  []string `toml:"run"`
}

// LoadConfig reads root's devtool.toml. An unknown key is an error that
// names it.
func LoadConfig(root string) (Config, error) {
	data, err := os.ReadFile(filepath.Join(root, ConfigFile))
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
			return Config{}, fmt.Errorf("%s:%d: unknown key %q", ConfigFile, row, joinKey(e.Key()))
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
	return c, nil
}

func joinKey(key []string) string {
	out := ""
	for i, k := range key {
		if i > 0 {
			out += "."
		}
		out += k
	}
	return out
}
