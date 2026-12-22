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

// VersionFile holds the root constants major, minor and patch, which
// prepare-release rewrites and release-local tags.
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

// PrepareRelease rewrites the root constants of the module at root to the
// next version after the tags HEAD contains: the next minor, or with patch
// the next patch. It refuses a tree with uncommitted changes, and commits
// nothing: the change lands on main as any other does, and Release tags it
// there.
func PrepareRelease(ctx context.Context, root string, patch bool) (version.Version, error) {
	if err := requireClean(ctx, root); err != nil {
		return version.Version{}, err
	}
	merged, err := mergedTags(ctx, root)
	if err != nil {
		return version.Version{}, err
	}
	next := NextVersion(merged, patch)
	if err := requireNoTag(ctx, root, next.String()); err != nil {
		return version.Version{}, err
	}
	if err := writeConstants(filepath.Join(root, VersionFile), next); err != nil {
		return version.Version{}, err
	}
	return next, nil
}

// Release tags HEAD with the version its root constants say, and writes the
// module from the tag into the file-system Go proxy at proxyDir. It makes no
// commit. It refuses unless root is a clean main that origin's main, when
// there is one, already contains, and the constants say the next minor or
// patch version after the tags HEAD contains.
func Release(ctx context.Context, root, proxyDir string) (version.Version, error) {
	branch, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || strings.TrimSpace(branch) != "main" {
		name := strings.TrimSpace(branch)
		if name == "" {
			name = "a detached HEAD"
		}
		return version.Version{}, fmt.Errorf("%w: HEAD is %s, not main", ErrRefused, name)
	}
	if err := requireClean(ctx, root); err != nil {
		return version.Version{}, err
	}
	// A pull request is squashed into a new commit, so a tag on a commit
	// that origin's main lacks may never be on main.
	const upstream = "refs/remotes/origin/main"
	if _, err := git(ctx, root, "rev-parse", "--quiet", "--verify", upstream); err == nil {
		ahead, err := git(ctx, root, "rev-list", "--count", upstream+"..HEAD")
		if err != nil {
			return version.Version{}, err
		}
		if n := strings.TrimSpace(ahead); n != "0" {
			return version.Version{}, fmt.Errorf("%w: main has %s commits that origin/main does not: land them through a pull request, then pull", ErrRefused, n)
		}
	}

	v, err := readConstants(filepath.Join(root, VersionFile))
	if err != nil {
		return version.Version{}, err
	}
	merged, err := mergedTags(ctx, root)
	if err != nil {
		return version.Version{}, err
	}
	tag := v.String()
	if minor, patch := NextVersion(merged, false), NextVersion(merged, true); v != minor && v != patch {
		return version.Version{}, fmt.Errorf("%w: %s says %s, but the next release is %s or %s: run devtool prepare-release and land its change on main first", ErrRefused, VersionFile, tag, minor, patch)
	}
	if err := requireNoTag(ctx, root, tag); err != nil {
		return version.Version{}, err
	}
	// Everything that can refuse the publish is checked before the tag, so
	// a refusal leaves the repository as it was.
	if err := checkPublishable(ctx, root, "HEAD", tag, proxyDir); err != nil {
		return version.Version{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}

	if _, err := git(ctx, root, "tag", "-a", tag, "-m", tag); err != nil {
		return version.Version{}, err
	}
	if err := Publish(ctx, root, tag, proxyDir); err != nil {
		return version.Version{}, fmt.Errorf("tagged %s but did not publish it (undo with git tag -d %s, then release again): %w", tag, tag, err)
	}
	return v, nil
}

// requireClean refuses a tree with uncommitted changes to tracked files.
func requireClean(ctx context.Context, root string) error {
	status, err := git(ctx, root, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("%w: the working tree has uncommitted changes:\n%s", ErrRefused, strings.TrimRight(status, "\n"))
	}
	return nil
}

// requireNoTag refuses a version that is already tagged anywhere.
func requireNoTag(ctx context.Context, root, tag string) error {
	if _, err := git(ctx, root, "rev-parse", "--quiet", "--verify", "refs/tags/"+tag); err == nil {
		return fmt.Errorf("%w: tag %s already exists, and a release never moves a tag", ErrRefused, tag)
	}
	return nil
}

// mergedTags lists the v* tags that HEAD contains.
func mergedTags(ctx context.Context, root string) ([]string, error) {
	out, err := git(ctx, root, "tag", "--list", "v*", "--merged", "HEAD")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

var constantPattern = regexp.MustCompile(`(?m)^(\s*(major|minor|patch)\s*=\s*)(\d+)\s*$`)

// readConstants reads the major, minor and patch constants in path.
func readConstants(path string) (version.Version, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return version.Version{}, err
	}
	values := map[string]int{}
	for _, m := range constantPattern.FindAllStringSubmatch(string(data), -1) {
		n, err := strconv.Atoi(m[3])
		if err != nil {
			return version.Version{}, fmt.Errorf("%s: %s: %w", path, m[2], err)
		}
		values[m[2]] = n
	}
	for _, name := range []string{"major", "minor", "patch"} {
		if _, ok := values[name]; !ok {
			return version.Version{}, fmt.Errorf("%s: no %s constant to read", path, name)
		}
	}
	return version.Version{Major: values["major"], Minor: values["minor"], Patch: values["patch"]}, nil
}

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
