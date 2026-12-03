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
// to out. Each sees root in RootEnv, so a devtool command it runs works on
// root even where root isn't a git working tree, as in check-generated's
// copy.
func Generate(ctx context.Context, root string, c Config, out io.Writer) error {
	for _, g := range c.Generators {
		cmd := exec.CommandContext(ctx, g.Run[0], g.Run[1:]...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), RootEnv+"="+root)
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
	if after, err = dropIgnored(ctx, root, files, after); err != nil {
		return err
	}
	var stale []string
	for _, f := range unionSorted(files, after) {
		same, err := sameFile(filepath.Join(root, f), filepath.Join(tmp, f))
		if err != nil {
			return err
		}
		if !same {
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

// dropIgnored removes from after the paths that are new to the copy and
// that root's git ignores, so output a repository deliberately doesn't
// track never counts as stale.
func dropIgnored(ctx context.Context, root string, before, after []string) ([]string, error) {
	var added []string
	for _, f := range after {
		if _, found := slices.BinarySearch(before, f); !found {
			added = append(added, f)
		}
	}
	if len(added) == 0 {
		return after, nil
	}
	// check-ignore exits 1 when it ignores nothing.
	out, err := gitInput(ctx, root, strings.Join(added, "\x00")+"\x00", "check-ignore", "--stdin", "-z")
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, err
	}
	ignored := map[string]bool{}
	for f := range strings.SplitSeq(out, "\x00") {
		ignored[f] = f != ""
	}
	return slices.DeleteFunc(after, func(f string) bool { return ignored[f] }), nil
}

// sameFile reports whether a and b are both absent, or both present with
// the same kind, executable bit and content (a symlink's content is its
// target). Other permission bits are left out, since git records none.
func sameFile(a, b string) (bool, error) {
	ia, errA := os.Lstat(a)
	ib, errB := os.Lstat(b)
	switch {
	case errors.Is(errA, fs.ErrNotExist) && errors.Is(errB, fs.ErrNotExist):
		return true, nil
	case errors.Is(errA, fs.ErrNotExist) || errors.Is(errB, fs.ErrNotExist):
		return false, nil
	case errA != nil:
		return false, errA
	case errB != nil:
		return false, errB
	case ia.Mode().Type() != ib.Mode().Type(), ia.Mode()&0o100 != ib.Mode()&0o100:
		return false, nil
	}
	read := os.ReadFile
	if ia.Mode()&fs.ModeSymlink != 0 {
		read = func(p string) ([]byte, error) { t, err := os.Readlink(p); return []byte(t), err }
	}
	ca, err := read(a)
	if err != nil {
		return false, err
	}
	cb, err := read(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ca, cb), nil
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
