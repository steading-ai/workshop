package devtool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Generate runs every generator in order from root, sending their output
// to out.
func Generate(ctx context.Context, root string, c Config, out io.Writer) error {
	for _, g := range c.Generators {
		cmd := exec.CommandContext(ctx, g.Run[0], g.Run[1:]...)
		cmd.Dir = root
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("generator %s: %w", g.Name, err)
		}
	}
	return nil
}

// ErrStale reports that generated code differs from what generate writes.
var ErrStale = errors.New("generated code is stale")

// CheckGenerated runs the generators in a temporary copy of root's files
// (tracked, and untracked but not ignored) and reports every path whose
// content the run changed, added or removed.
func CheckGenerated(ctx context.Context, root string, c Config, out io.Writer) error {
	files, err := repoFiles(ctx, root)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "devtool-check-generated-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, f := range files {
		if err := copyFile(filepath.Join(root, f), filepath.Join(tmp, f)); err != nil {
			return err
		}
	}
	if err := Generate(ctx, tmp, c, out); err != nil {
		return err
	}
	after, err := walkFiles(tmp)
	if err != nil {
		return err
	}
	var stale []string
	for _, f := range unionSorted(files, after) {
		before, errBefore := os.ReadFile(filepath.Join(root, f))
		now, errNow := os.ReadFile(filepath.Join(tmp, f))
		if errors.Is(errBefore, fs.ErrNotExist) != errors.Is(errNow, fs.ErrNotExist) || !bytes.Equal(before, now) {
			stale = append(stale, f)
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("%w: %s", ErrStale, strings.Join(stale, ", "))
	}
	return nil
}

// repoFiles lists root's tracked files and its untracked files that git
// doesn't ignore, relative to root, skipping files deleted from the tree.
func repoFiles(ctx context.Context, root string) ([]string, error) {
	out, err := git(ctx, root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for f := range strings.SplitSeq(strings.TrimRight(out, "\x00"), "\x00") {
		if f == "" {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, f)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		files = append(files, f)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func walkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}

func unionSorted(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func copyFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, info.Mode().Perm())
}
