package devtool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/steading-ai/workshop/version"
)

// VersionFile holds the root constants major, minor and patch that
// release-local rewrites.
const VersionFile = "version.go"

// ErrRefused reports a release that the repository's state forbids.
var ErrRefused = errors.New("release refused")

// NextVersion is the version after the highest of tags that parses as a
// release version: the next minor, or with patch the next patch. With no
// such tag it is v0.1.0, or v0.0.1 with patch.
func NextVersion(tags []string, patch bool) version.Version {
	var highest version.Version
	for _, t := range tags {
		v, err := version.Parse(t)
		if err != nil || !strings.HasPrefix(t, "v") || v.Build != "" {
			continue
		}
		if version.Compare(v, highest) > 0 {
			highest = v
		}
	}
	if patch {
		return version.Version{Major: highest.Major, Minor: highest.Minor, Patch: highest.Patch + 1}
	}
	return version.Version{Major: highest.Major, Minor: highest.Minor + 1}
}

// ReleaseOptions configure Release.
type ReleaseOptions struct {
	// Patch releases the next patch instead of the next minor version.
	Patch bool
	// ProxyDir is the file-system Go proxy to publish into.
	ProxyDir string
}

// Release cuts the next version of the module at root and publishes it:
// it refuses unless root is a clean main, computes the version from the
// tags HEAD contains, rewrites the root constants, commits, tags, and
// writes the module from the tag into the proxy.
func Release(ctx context.Context, root string, opts ReleaseOptions) (version.Version, error) {
	branch, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || strings.TrimSpace(branch) != "main" {
		name := strings.TrimSpace(branch)
		if name == "" {
			name = "a detached HEAD"
		}
		return version.Version{}, fmt.Errorf("%w: HEAD is %s, not main", ErrRefused, name)
	}
	status, err := git(ctx, root, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return version.Version{}, err
	}
	if strings.TrimSpace(status) != "" {
		return version.Version{}, fmt.Errorf("%w: the working tree has uncommitted changes:\n%s", ErrRefused, strings.TrimRight(status, "\n"))
	}

	merged, err := git(ctx, root, "tag", "--list", "v*", "--merged", "HEAD")
	if err != nil {
		return version.Version{}, err
	}
	next := NextVersion(strings.Fields(merged), opts.Patch)
	tag := next.String()
	if _, err := git(ctx, root, "rev-parse", "--quiet", "--verify", "refs/tags/"+tag); err == nil {
		return version.Version{}, fmt.Errorf("%w: tag %s already exists, and a release never moves a tag", ErrRefused, tag)
	}
	// Everything that can refuse the publish is checked before the commit
	// and tag, so a refusal leaves the repository as it was.
	if err := checkPublishable(ctx, root, "HEAD", tag, opts.ProxyDir); err != nil {
		return version.Version{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}

	if err := writeConstants(filepath.Join(root, VersionFile), next); err != nil {
		return version.Version{}, err
	}
	// --allow-empty keeps the release commit when the constants already
	// say this version, as after a hand edit.
	if _, err := git(ctx, root, "commit", "--quiet", "--allow-empty", "-m", "chore(release): "+tag, "--", VersionFile); err != nil {
		if _, restoreErr := git(ctx, root, "restore", "--source=HEAD", "--staged", "--worktree", "--", VersionFile); restoreErr != nil {
			return version.Version{}, fmt.Errorf("%w; %s is left rewritten (undo with git restore %s): %w", err, VersionFile, VersionFile, restoreErr)
		}
		return version.Version{}, err
	}
	if _, err := git(ctx, root, "tag", "-a", tag, "-m", tag); err != nil {
		return version.Version{}, fmt.Errorf("committed the release but did not tag it (undo with git reset --hard HEAD~1): %w", err)
	}
	if err := Publish(ctx, root, tag, opts.ProxyDir); err != nil {
		return version.Version{}, fmt.Errorf("tagged %s but did not publish it (undo with git tag -d %s && git reset --hard HEAD~1, then release again): %w", tag, tag, err)
	}
	return next, nil
}

var constantPattern = regexp.MustCompile(`(?m)^(\s*(major|minor|patch)\s*=\s*)\d+\s*$`)

// writeConstants rewrites the major, minor and patch constants in path.
func writeConstants(path string, v version.Version) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	values := map[string]int{"major": v.Major, "minor": v.Minor, "patch": v.Patch}
	seen := map[string]bool{}
	out := constantPattern.ReplaceAllStringFunc(string(data), func(line string) string {
		m := constantPattern.FindStringSubmatch(line)
		seen[m[2]] = true
		return m[1] + strconv.Itoa(values[m[2]])
	})
	for _, name := range []string{"major", "minor", "patch"} {
		if !seen[name] {
			return fmt.Errorf("%s: no %s constant to rewrite", path, name)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(out), info.Mode().Perm())
}
