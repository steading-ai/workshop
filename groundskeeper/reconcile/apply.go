package reconcile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

// Apply's refusals that come from the repository's state rather than
// from a failed read or write.
var (
	// ErrConflicts: the plan holds conflicts the options don't resolve.
	ErrConflicts = errors.New("unresolved conflicts")
	// ErrStale: a file changed between planning and applying.
	ErrStale = errors.New("plan is stale")
	// ErrOutside: a write would leave the repository.
	ErrOutside = errors.New("refusing to write outside the repository")
)

// ApplyOptions change how Apply resolves a plan.
type ApplyOptions struct {
	// Overwrite resolves conflicts by writing the foundation's content over
	// the repository's. Unbalanced section markers can't be resolved this
	// way, since there is no section to replace.
	Overwrite bool
}

// Apply carries out the plan in the repository rooted at the directory
// root, then writes the lock.
//
// Before writing anything it fails if the plan holds a conflict it may not
// resolve, if any path it would write resolves outside root (through a
// symlink, say), or if a file changed since it was planned. Each file is
// written atomically: to a temporary file in the same directory, synced,
// then renamed over the old one. A whole file is written with the mode its
// entry declares; a section update keeps the file's mode.
func Apply(ctx context.Context, p Changeset, root string, opts ApplyOptions) error {
	var unresolved []string
	for _, a := range p.Conflicts() {
		if !opts.Overwrite || a.resolution == 0 {
			unresolved = append(unresolved, a.String())
		}
	}
	if len(unresolved) > 0 {
		return fmt.Errorf("%w: %d; nothing written:\n%s", ErrConflicts, len(unresolved), strings.Join(unresolved, "\n"))
	}

	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()

	lock := manifest.Lock{Foundation: p.Lock.Foundation, Version: p.Lock.Version}
	var writes []Action
	for _, a := range p.Actions {
		if a.Kind == Conflict {
			a.Kind, a.record = a.resolution, a.overwriteRecord
		}
		if a.record != nil {
			lock.Files = append(lock.Files, *a.record)
		}
		if a.Kind != Skip {
			writes = append(writes, a)
		}
	}
	lockBytes := lock.Marshal()
	writeLock := len(writes) > 0 || !bytes.Equal(lockBytes, p.given)

	// Check everything before writing anything.
	current := map[string]string{}
	for _, a := range writes {
		if err := inside(r, a.Path); err != nil {
			return err
		}
		if _, seen := current[a.Path]; seen {
			continue
		}
		got, err := digestOf(r, a.Path)
		if err != nil {
			return err
		}
		if got != a.observed {
			return fmt.Errorf("%w: %s changed since it was planned; plan again", ErrStale, a.Path)
		}
		current[a.Path] = got
	}
	if writeLock {
		if err := inside(r, manifest.LockFileName); err != nil {
			return err
		}
	}

	for _, a := range writes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := apply(r, a); err != nil {
			return err
		}
	}
	if !writeLock {
		return nil
	}
	return writeAtomic(r, manifest.LockFileName, lockBytes, 0o644)
}

func apply(r *os.Root, a Action) error {
	if a.Kind != UpdateSection {
		return writeAtomic(r, a.Path, a.content, a.mode)
	}
	mode := a.mode
	data, err := r.ReadFile(a.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		info, err := r.Stat(a.Path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	}
	out, err := splice(data, a.Path, a.Section, a.content)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Path, err)
	}
	return writeAtomic(r, a.Path, out, mode)
}

// inside fails, naming the path, if writing name would leave the root:
// through a parent directory that is a symlink pointing out, or through
// the file itself being such a symlink.
func inside(r *os.Root, name string) error {
	if !fs.ValidPath(name) || name == "." {
		return fmt.Errorf("%w: %s is not a path inside it", ErrOutside, name)
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := r.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrOutside, name, err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if i == len(parts)-1 {
			// Renaming over a symlink replaces the link, not its target,
			// but reading it first must not leave the root either.
			if _, err := r.Stat(prefix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%w: %s is a symlink leading outside the repository: %w", ErrOutside, name, err)
			}
			return nil
		}
		if _, err := r.Stat(prefix); err != nil {
			// A dangling link would fail only at MkdirAll, after other
			// files were written.
			return fmt.Errorf("%w: %s: %s is a symlink leading outside the repository or nowhere: %w", ErrOutside, name, prefix, err)
		}
	}
	return nil
}

func digestOf(r *os.Root, name string) (string, error) {
	data, err := r.ReadFile(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	}
	return manifest.Digest(data), nil
}

// writeAtomic replaces name with data: it writes a temporary file beside
// it, syncs it, renames it into place and syncs the directory.
func writeAtomic(r *os.Root, name string, data []byte, mode fs.FileMode) (err error) {
	dir := path.Dir(name)
	if err := r.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := path.Join(dir, ".gk-"+path.Base(name)+"-"+hex.EncodeToString(suffix))
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = r.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// The umask may have narrowed the mode OpenFile was given.
	if err := r.Chmod(tmp, mode); err != nil {
		return err
	}
	if err := r.Rename(tmp, name); err != nil {
		return err
	}
	d, err := r.Open(dir)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}
