// Package version parses, compares and renders release versions, and
// stamps a build's version with the commit it was built from.
//
// A version is vX.Y.Z with optional build metadata after "+". There are no
// pre-release versions, so a pre-release suffix is an error.
package version

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// Version is a release version and the build metadata that identifies one
// build of it.
type Version struct {
	Major, Minor, Patch int
	// Build is the metadata after "+", without the "+"; empty for a
	// release build.
	Build string
}

// Parse reads vX.Y.Z or X.Y.Z, with optional +build metadata.
func Parse(s string) (Version, error) {
	core, build, hasBuild := strings.Cut(strings.TrimPrefix(s, "v"), "+")
	if hasBuild {
		if err := checkBuild(build); err != nil {
			return Version{}, fmt.Errorf("version %q: %w", s, err)
		}
	}
	if i := strings.IndexByte(core, '-'); i >= 0 {
		return Version{}, fmt.Errorf("version %q: pre-release suffix %q is not supported", s, core[i:])
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("version %q: want vMAJOR.MINOR.PATCH", s)
	}
	var nums [3]int
	for i, p := range parts {
		n, err := number(p)
		if err != nil {
			return Version{}, fmt.Errorf("version %q: %w", s, err)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Build: build}, nil
}

// number reads one numeric component: decimal digits, no sign, and no
// leading zero unless it is zero.
func number(p string) (int, error) {
	if p == "" || strings.Trim(p, "0123456789") != "" {
		return 0, fmt.Errorf("component %q is not a number", p)
	}
	if len(p) > 1 && p[0] == '0' {
		return 0, fmt.Errorf("component %q has a leading zero", p)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return 0, fmt.Errorf("component %q: %w", p, err)
	}
	return n, nil
}

// checkBuild accepts dot-separated, non-empty identifiers of ASCII
// letters, digits and hyphens.
func checkBuild(build string) error {
	for id := range strings.SplitSeq(build, ".") {
		if id == "" {
			return errors.New("build metadata has an empty identifier")
		}
		for _, r := range id {
			if !isIdentChar(r) {
				return fmt.Errorf("build metadata %q has character %q", build, r)
			}
		}
	}
	return nil
}

// String renders vX.Y.Z, then +build when Build is set.
func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Build != "" {
		s += "+" + v.Build
	}
	return s
}

// Compare orders a and b by major, minor and patch, ignoring build
// metadata: -1, 0 or +1.
func Compare(a, b Version) int {
	return cmp.Or(cmp.Compare(a.Major, b.Major), cmp.Compare(a.Minor, b.Minor), cmp.Compare(a.Patch, b.Patch))
}

// AtLeast reports whether v is minimum or later, ignoring build metadata.
func AtLeast(v, minimum Version) bool {
	return Compare(v, minimum) >= 0
}

// WithBuildInfo stamps base with the running binary's build information.
// See WithBuildInfoFrom.
func WithBuildInfo(base Version) Version {
	return WithBuildInfoFrom(base, debug.ReadBuildInfo)
}

// WithBuildInfoFrom stamps base with the build information read returns,
// about the module that contains this package: ForModule, with the module
// matched as a prefix of this package's import path.
func WithBuildInfoFrom(base Version, read func() (*debug.BuildInfo, bool)) Version {
	return stamp(base, read, owns)
}

// MainModule stamps base with the running binary's build information about
// its main module: a consumer's binary reports its own version and commit
// with it. See ForModule.
func MainModule(base Version) Version {
	return MainModuleFrom(base, debug.ReadBuildInfo)
}

// MainModuleFrom stamps base with the build information read returns,
// about the binary's main module, whatever it is. A binary without build
// information, or whose main module has no path, gets "unknown". See
// ForModule.
func MainModuleFrom(base Version, read func() (*debug.BuildInfo, bool)) Version {
	info, ok := read()
	if !ok || info == nil {
		return unknown(base)
	}
	return ForModule(info.Main.Path, base, func() (*debug.BuildInfo, bool) { return info, true })
}

// ForModule stamps base with the build information read returns, about
// the module at modulePath.
//
// When that module is the binary's main module:
//
//   - a release build, whose main module version is base and whose tree
//     was clean, gets no metadata;
//   - any other build gets <commit time>.g<12-character revision>, with
//     .dirty for a modified tree;
//   - a build without VCS information gets "unknown".
//
// When it is a dependency, the binary's VCS information describes another
// module, so it is never used: a dependency at exactly base, not replaced,
// is a release build; anything else, a replacement or another version,
// gets "unknown". An empty modulePath matches no module.
func ForModule(modulePath string, base Version, read func() (*debug.BuildInfo, bool)) Version {
	return stamp(base, read, func(p string) bool { return p != "" && p == modulePath })
}

// unknown is base with the build metadata "unknown".
func unknown(base Version) Version {
	base.Build = "unknown"
	return base
}

// stamp applies ForModule's rules to the module that is reports true for.
func stamp(base Version, read func() (*debug.BuildInfo, bool), is func(modulePath string) bool) Version {
	base.Build = ""
	info, ok := read()
	if !ok || info == nil {
		base.Build = "unknown"
		return base
	}
	if !is(info.Main.Path) {
		for _, dep := range info.Deps {
			if dep != nil && is(dep.Path) && dep.Replace == nil && dep.Version == base.String() {
				return base
			}
		}
		base.Build = "unknown"
		return base
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	dirty := settings["vcs.modified"] == "true"
	if info.Main.Version == base.String() && !dirty {
		return base
	}
	rev := settings["vcs.revision"]
	if rev == "" {
		base.Build = "unknown"
		return base
	}
	var ids []string
	if t, err := time.Parse(time.RFC3339, settings["vcs.time"]); err == nil {
		ids = append(ids, t.UTC().Format("20060102T150405Z"))
	}
	ids = append(ids, "g"+rev[:min(12, len(rev))])
	if dirty {
		ids = append(ids, "dirty")
	}
	base.Build = strings.Join(ids, ".")
	return base
}

// pkgPath is this package's import path, which lies inside the module
// whose version Version describes.
var pkgPath = reflect.TypeFor[Version]().PkgPath()

// owns reports whether the module at modulePath contains this package.
func owns(modulePath string) bool {
	return modulePath != "" && (pkgPath == modulePath || strings.HasPrefix(pkgPath, modulePath+"/"))
}

func isIdentChar(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-'
}
