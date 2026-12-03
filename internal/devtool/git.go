package devtool

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// git runs git in dir and returns its standard output.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitInput(ctx, dir, "", args...)
}

// gitInput runs git in dir with input on its standard input. A failure
// carries git's standard error, or its standard output when that is all
// git said.
func gitInput(ctx context.Context, dir, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		said := strings.TrimSpace(stderr.String())
		if said == "" {
			said = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, said)
	}
	return stdout.String(), nil
}

// RootEnv names the environment variable through which generate tells the
// commands it runs where the repository root is.
const RootEnv = "DEVTOOL_ROOT"

// Root is the repository root devtool works on from dir: RootEnv when it
// is set, and otherwise the top of the git working tree containing dir.
func Root(ctx context.Context, dir string) (string, error) {
	if root := os.Getenv(RootEnv); root != "" {
		return root, nil
	}
	return RepoRoot(ctx, dir)
}

// RepoRoot is the top of the git working tree containing dir.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	return strings.TrimSpace(out), err
}
