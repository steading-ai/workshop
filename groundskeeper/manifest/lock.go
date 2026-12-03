package manifest

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
)

// LockFileName is the lock's name at the repository root.
const LockFileName = "groundskeeper.lock"

// Lock records what the engine last applied.
type Lock struct {
	// Foundation and Version identify the foundation applied.
	Foundation string `toml:"foundation"`
	Version    string `toml:"version"`
	// Files lists every path, or managed section of a path, the engine
	// owns.
	Files []LockedFile `toml:"files"`
}

// LockedFile is one owned path, or one managed section of it.
type LockedFile struct {
	Path      string           `toml:"path"`
	Class     foundation.Class `toml:"class"`
	Component string           `toml:"component"`
	// Section is the managed section's ID; empty for whole files.
	Section string `toml:"section,omitempty"`
	// SHA256 is the hex digest of the content last written: the whole
	// file, or the section's text between its markers.
	SHA256 string `toml:"sha256"`
}

// ParseLock decodes and checks a lock. An unknown key, a missing
// foundation or version, an invalid path, an unknown class, a digest that
// isn't 64 lowercase hex digits, and a path and section recorded twice are
// errors, all reported together.
func ParseLock(data []byte) (Lock, error) {
	var l Lock
	if err := decode(LockFileName, data, &l); err != nil {
		return Lock{}, err
	}
	var errs []error
	if l.Foundation == "" {
		errs = append(errs, fmt.Errorf("%s: foundation is required", LockFileName))
	}
	if l.Version == "" {
		errs = append(errs, fmt.Errorf("%s: version is required", LockFileName))
	}
	type key struct{ path, section string }
	seen := map[key]bool{}
	for i, f := range l.Files {
		where := fmt.Sprintf("%s: files[%d] (%s)", LockFileName, i, f.Path)
		if f.Path == "" || f.Path == "." || !fs.ValidPath(f.Path) {
			errs = append(errs, fmt.Errorf("%s: path must be relative, slash-separated and inside the repository", where))
		}
		if !f.Class.Valid() {
			errs = append(errs, fmt.Errorf("%s: class is required", where))
		}
		if f.Component == "" {
			errs = append(errs, fmt.Errorf("%s: component is required", where))
		}
		if !validDigest(f.SHA256) {
			errs = append(errs, fmt.Errorf("%s: sha256 must be 64 lowercase hex digits", where))
		}
		k := key{f.Path, f.Section}
		if seen[k] {
			errs = append(errs, fmt.Errorf("%s: recorded more than once", where))
		}
		seen[k] = true
	}
	if len(errs) > 0 {
		return Lock{}, errors.Join(errs...)
	}
	return l, nil
}

// Marshal encodes the lock with its files sorted by path, then section.
// The same lock always encodes to the same bytes, so the file changes only
// when what it records does. It doesn't validate; ParseLock does.
func (l Lock) Marshal() []byte {
	sorted := l
	sorted.Files = slices.Clone(l.Files)
	slices.SortFunc(sorted.Files, func(a, b LockedFile) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Section, b.Section))
	})
	out, err := toml.Marshal(sorted)
	if err != nil {
		// Every field is a string, a slice of structs of strings, or a
		// Class, whose MarshalText never fails.
		panic(fmt.Sprintf("manifest: encode lock: %v", err))
	}
	return out
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validDigest(s string) bool {
	return digest.MatchString(s)
}
