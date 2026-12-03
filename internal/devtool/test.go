package devtool

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Labels are the spec labels test accepts (AGENTS.md).
var Labels = []string{"unit", "integration"}

// UnreachableDocker is the DOCKER_HOST unit specs run with, so any spec
// that tries to reach a container runtime fails.
const UnreachableDocker = "unix:///nonexistent"

// Test runs the specs carrying label under root with Ginkgo.
func Test(ctx context.Context, root, label string, stdout, stderr io.Writer) error {
	known := false
	for _, l := range Labels {
		known = known || l == label
	}
	if !known {
		return fmt.Errorf("unknown label %q: want one of %v", label, Labels)
	}
	cmd := exec.CommandContext(ctx, "go", "tool", "ginkgo", "-r", "--label-filter="+label)
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = os.Environ()
	if label == "unit" {
		cmd.Env = append(cmd.Env, "DOCKER_HOST="+UnreachableDocker)
	}
	return cmd.Run()
}
