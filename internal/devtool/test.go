package devtool

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
)

// Labels are the spec labels test always accepts (AGENTS.md). A
// repository adds its own in devtool.toml's [test] table.
var Labels = []string{"unit", "integration"}

// UnreachableDocker is the DOCKER_HOST unit specs run with, so any spec
// that tries to reach a container runtime fails.
const UnreachableDocker = "unix:///nonexistent"

// Test runs the specs carrying label under root with Ginkgo. label is one
// of Labels or of extra, the labels devtool.toml's [test] table adds.
func Test(ctx context.Context, root, label string, extra []string, stdout, stderr io.Writer) error {
	cmd, err := TestCommand(ctx, root, label, extra)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}

// TestCommand is the command Test runs.
func TestCommand(ctx context.Context, root, label string, extra []string) (*exec.Cmd, error) {
	known := append(slices.Clone(Labels), extra...)
	if !slices.Contains(known, label) {
		return nil, fmt.Errorf("unknown label %q: want one of %v, or add it to %s's [test] labels", label, known, ConfigFile)
	}
	cmd := exec.CommandContext(ctx, "go", "tool", "ginkgo", "-r", "--label-filter="+label)
	cmd.Dir = root
	cmd.Env = os.Environ()
	if label == "unit" {
		cmd.Env = append(cmd.Env, "DOCKER_HOST="+UnreachableDocker)
	}
	return cmd, nil
}
