package devtool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
	"golang.org/x/mod/zip"
)

// ProxyDir is the file-system Go proxy releases publish into:
// $STEADING_GOPROXY_DIR, else $XDG_CACHE_HOME/steading/goproxy, else
// ~/.cache/steading/goproxy.
func ProxyDir() (string, error) {
	if dir := os.Getenv("STEADING_GOPROXY_DIR"); dir != "" {
		return dir, nil
	}
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		cache = filepath.Join(home, ".cache")
	}
	return filepath.Join(cache, "steading", "goproxy"), nil
}

// Publish writes the module at tag in root's repository into the proxy at
// proxyDir: its .info, .mod and .zip, all taken from the tag, never from
// the working tree, and its version added to the sorted list.
func Publish(ctx context.Context, root, tag, proxyDir string) error {
	if !semver.IsValid(tag) || semver.Canonical(tag) != tag {
		return fmt.Errorf("publish: %q is not a canonical version", tag)
	}
	gomod, err := git(ctx, root, "show", tag+":go.mod")
	if err != nil {
		return err
	}
	path := modfile.ModulePath([]byte(gomod))
	if path == "" {
		return fmt.Errorf("publish: go.mod at %s names no module", tag)
	}
	escaped, err := module.EscapePath(path)
	if err != nil {
		return err
	}
	commitTime, err := git(ctx, root, "log", "-1", "--format=%cI", tag)
	if err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(commitTime))
	if err != nil {
		return fmt.Errorf("publish: commit time of %s: %w", tag, err)
	}

	dir := filepath.Join(proxyDir, escaped, "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, tag+".zip")); err == nil {
		return fmt.Errorf("publish: %s is already in %s, and a published version never changes", tag, dir)
	}

	var zipped bytes.Buffer
	if err := zip.CreateFromVCS(&zipped, module.Version{Path: path, Version: tag}, root, tag, ""); err != nil {
		return err
	}
	info, err := json.Marshal(struct {
		Version string
		Time    time.Time
	}{tag, t.UTC()})
	if err != nil {
		return err
	}
	for name, data := range map[string][]byte{
		tag + ".mod":  []byte(gomod),
		tag + ".info": info,
	} {
		if err := writeAtomic(filepath.Join(dir, name), data); err != nil {
			return err
		}
	}
	// The zip goes last: the go command treats a version as present once
	// its .zip exists.
	if err := writeAtomic(filepath.Join(dir, tag+".zip"), zipped.Bytes()); err != nil {
		return err
	}
	return addToList(filepath.Join(dir, "list"), tag)
}

// addToList adds v to the list file, sorted by semver and without
// duplicates.
func addToList(path, v string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	versions := []string{v}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && line != v {
			versions = append(versions, line)
		}
	}
	semver.Sort(versions)
	return writeAtomic(path, []byte(strings.Join(versions, "\n")+"\n"))
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
