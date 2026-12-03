// Package reconcile brings a repository in line with the foundation
// components its manifest selects, and reports where it isn't.
//
// Plan compares the foundation, the manifest, the lock and the repository's
// files and says what must change. Apply makes those changes safely, and
// Check reports drift without changing anything. What each may do to a
// file is set by the entry's ownership class:
//
//   - managed: created when absent and updated when the foundation changes;
//     a file the repository edited since gk last wrote it is a conflict;
//   - managed section: the same, for the text between a section's markers
//     only; the rest of the file is the repository's;
//   - scaffolded: created when absent, then never touched;
//   - generated and constrained: never written, only checked;
//   - unmanaged: ignored.
//
// The lock records the SHA-256 of what gk last wrote to each managed file
// and section, which is how a repository's edit is told from a foundation
// change.
package reconcile

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

// Kind is what an action does.
type Kind int

// The action kinds.
const (
	// Create writes a file that is absent.
	Create Kind = iota + 1
	// Update rewrites a whole managed file.
	Update
	// UpdateSection replaces or appends one managed section.
	UpdateSection
	// Skip changes nothing; the reason says why.
	Skip
	// Conflict changes nothing until resolved; the reason says why.
	Conflict
)

var kindNames = map[Kind]string{
	Create:        "create",
	Update:        "update",
	UpdateSection: "update-section",
	Skip:          "skip",
	Conflict:      "conflict",
}

func (k Kind) String() string {
	if name, ok := kindNames[k]; ok {
		return name
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// Action is one step of a plan.
type Action struct {
	Kind      Kind
	Path      string
	Section   string
	Class     foundation.Class
	Component string
	Reason    string

	// content is what the action writes: the whole file for Create and
	// Update, the section's content for UpdateSection. A Conflict carries
	// the content an overwrite would write, if one can resolve it.
	content []byte
	// resolution is the kind an overwrite turns a Conflict into, or zero
	// when overwriting can't resolve it.
	resolution Kind
	// observed is the digest of the file when planned, or "" when absent.
	observed string
	// missing means the file, or the section, is absent.
	missing bool
	mode    fs.FileMode
	// record is the lock record the action leaves, if any.
	record *manifest.LockedFile
	// overwriteRecord is the record an overwrite leaves instead.
	overwriteRecord *manifest.LockedFile
}

// Resolution is the kind of change an overwrite makes of a Conflict, or
// zero when overwriting can't resolve it, as with unbalanced markers.
func (a Action) Resolution() Kind {
	return a.resolution
}

// Changeset is a plan: what reconciliation would change, in order.
type Changeset struct {
	Actions []Action
	// Lock is the lock Apply writes when it applies the plan without
	// overwriting; an overwrite records the content it wrote instead.
	Lock manifest.Lock

	given []byte
}

// Conflicts returns the plan's conflicts.
func (p Changeset) Conflicts() []Action {
	var out []Action
	for _, a := range p.Actions {
		if a.Kind == Conflict {
			out = append(out, a)
		}
	}
	return out
}

// Changes reports whether applying the plan would change anything,
// the lock included.
func (p Changeset) Changes() bool {
	for _, a := range p.Actions {
		if a.Kind != Skip {
			return true
		}
	}
	return !bytes.Equal(p.Lock.Marshal(), p.given)
}

// Plan works out what reconciling repo against the foundation requires.
// It fails when the foundation doesn't validate, the manifest names another
// foundation or an unknown component, a selected component requires one
// the manifest leaves out, a var is invalid, or a file can't be read.
// Plan reads repo and nothing else.
func Plan(ctx context.Context, f foundation.Foundation, m manifest.Manifest, lock manifest.Lock, repo foundation.RepoFS) (Changeset, error) {
	selected, vars, err := selection(f, m)
	if err != nil {
		return Changeset{}, err
	}
	p := planner{repo: repo, locked: map[lockKey]manifest.LockedFile{}}
	for _, l := range lock.Files {
		p.locked[lockKey{l.Path, l.Section}] = l
	}
	for _, c := range selected {
		for _, e := range c.Entries {
			if err := ctx.Err(); err != nil {
				return Changeset{}, err
			}
			a, err := p.action(c, e, vars[c.Name])
			if err != nil {
				return Changeset{}, err
			}
			p.actions = append(p.actions, a)
		}
	}
	slices.SortStableFunc(p.actions, func(a, b Action) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Section, b.Section))
	})

	out := Changeset{Actions: p.actions, Lock: manifest.Lock{Foundation: f.Name, Version: f.Version}}
	if len(lock.Files) > 0 || lock.Foundation != "" {
		out.given = lock.Marshal()
	}
	for _, a := range p.actions {
		if a.record != nil {
			out.Lock.Files = append(out.Lock.Files, *a.record)
		}
	}
	return out, nil
}

// selection returns the components the manifest selects, in foundation
// order, and each one's resolved vars.
func selection(f foundation.Foundation, m manifest.Manifest) ([]foundation.Component, map[string]foundation.Vars, error) {
	if problems := foundation.Validate(f); len(problems) > 0 {
		errs := make([]error, len(problems))
		for i, p := range problems {
			errs[i] = p
		}
		return nil, nil, fmt.Errorf("foundation %s is invalid: %w", f.Name, errors.Join(errs...))
	}
	if m.Foundation != f.Name {
		return nil, nil, fmt.Errorf("manifest adopts foundation %q, not %q", m.Foundation, f.Name)
	}
	byName := map[string]foundation.Component{}
	for _, c := range f.Components {
		byName[c.Name] = c
	}
	chosen := map[string]bool{}
	var errs []error
	for _, name := range m.Components {
		if _, ok := byName[name]; !ok {
			errs = append(errs, fmt.Errorf("manifest selects component %q, which foundation %s doesn't have", name, f.Name))
		}
		chosen[name] = true
	}
	var selected []foundation.Component
	vars := map[string]foundation.Vars{}
	for _, c := range f.Components {
		if !chosen[c.Name] {
			continue
		}
		for _, r := range c.Requires {
			if !chosen[r] {
				errs = append(errs, fmt.Errorf("component %q requires %q, which the manifest doesn't select", c.Name, r))
			}
		}
		resolved, err := c.Resolve(foundation.Vars(m.Vars))
		if err != nil {
			errs = append(errs, err)
		}
		vars[c.Name] = resolved
		selected = append(selected, c)
	}
	if len(errs) > 0 {
		return nil, nil, errors.Join(errs...)
	}
	return selected, vars, nil
}

type lockKey struct{ path, section string }

type planner struct {
	repo    foundation.RepoFS
	locked  map[lockKey]manifest.LockedFile
	actions []Action
}

// read returns the file at name, or nil and false when it is absent.
func (p *planner) read(name string) ([]byte, bool, error) {
	data, err := fs.ReadFile(p.repo, name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read %s: %w", name, err)
	}
	return data, true, nil
}

func (p *planner) action(c foundation.Component, e foundation.Entry, vars foundation.Vars) (Action, error) {
	a := Action{Path: e.Path, Section: e.Section, Class: e.Class, Component: c.Name, mode: e.FileMode()}
	switch e.Class {
	case foundation.Generated, foundation.Constrained:
		return skip(a, "never written; check reports on it"), nil
	case foundation.Unmanaged:
		return skip(a, "unmanaged"), nil
	}

	want, err := c.Render(e, vars)
	if err != nil {
		return Action{}, err
	}
	disk, exists, err := p.read(e.Path)
	if err != nil {
		return Action{}, err
	}
	if exists {
		a.observed = manifest.Digest(disk)
	}
	locked, wasLocked := p.locked[lockKey{e.Path, e.Section}]

	switch e.Class {
	case foundation.Scaffolded:
		if exists {
			if wasLocked {
				a.record = &locked
			}
			return skip(a, "scaffolded; the repository owns it once written"), nil
		}
		a.missing = true
		return p.write(a, Create, want, "absent"), nil
	case foundation.ManagedSection:
		return p.section(a, disk, exists, locked, wasLocked, withNewline(want)), nil
	default:
		return p.whole(a, disk, exists, locked, wasLocked, want), nil
	}
}

// whole plans a managed file.
func (p *planner) whole(a Action, disk []byte, exists bool, locked manifest.LockedFile, wasLocked bool, want []byte) Action {
	switch {
	case !exists:
		a.missing = true
		return p.write(a, Create, want, "absent")
	case bytes.Equal(disk, want):
		a.record = p.record(a, want)
		return skip(a, "up to date")
	case !wasLocked:
		return p.conflict(a, Update, want, "exists but gk has never written it; --overwrite replaces it")
	case manifest.Digest(disk) != locked.SHA256:
		return p.conflict(a, Update, want, "the repository edited it since gk last wrote it; --overwrite replaces the edit")
	default:
		return p.write(a, Update, want, "the foundation changed it")
	}
}

// section plans a managed section of a file.
func (p *planner) section(a Action, disk []byte, exists bool, locked manifest.LockedFile, wasLocked bool, want []byte) Action {
	if !exists {
		a.missing = true
		return p.write(a, UpdateSection, want, "file absent; creating it with the section")
	}
	current, found, err := sectionContent(disk, a.Section)
	switch {
	case err != nil:
		if wasLocked {
			a.record = &locked
		}
		a.Kind, a.Reason = Conflict, "unbalanced section markers: "+err.Error()
		return a
	case !found:
		a.missing = true
		return p.write(a, UpdateSection, want, "section absent; appending it")
	case bytes.Equal(current, want):
		a.record = p.record(a, want)
		return skip(a, "up to date")
	case !wasLocked:
		return p.conflict(a, UpdateSection, want, "section exists but gk has never written it; --overwrite replaces it")
	case manifest.Digest(current) != locked.SHA256:
		return p.conflict(a, UpdateSection, want, "the repository edited the section since gk last wrote it; --overwrite replaces the edit")
	default:
		return p.write(a, UpdateSection, want, "the foundation changed the section")
	}
}

func (p *planner) write(a Action, kind Kind, content []byte, reason string) Action {
	a.Kind, a.Reason, a.content = kind, reason, content
	a.record = p.record(a, content)
	return a
}

// conflict plans a conflict an overwrite resolves as kind. Until then the
// lock keeps the record it had, if any.
func (p *planner) conflict(a Action, kind Kind, content []byte, reason string) Action {
	a.Kind, a.Reason, a.content, a.resolution = Conflict, reason, content, kind
	if locked, ok := p.locked[lockKey{a.Path, a.Section}]; ok {
		a.record = &locked
	}
	a.overwriteRecord = p.record(a, content)
	return a
}

func (p *planner) record(a Action, content []byte) *manifest.LockedFile {
	return &manifest.LockedFile{Path: a.Path, Class: a.Class, Component: a.Component, Section: a.Section, SHA256: manifest.Digest(content)}
}

func skip(a Action, reason string) Action {
	a.Kind, a.Reason = Skip, reason
	return a
}

// String describes the action on one line.
func (a Action) String() string {
	where := a.Path
	if a.Section != "" {
		where += "#" + a.Section
	}
	return strings.Join([]string{a.Kind.String(), where, "(" + a.Class.String() + ", " + a.Component + "):", a.Reason}, " ")
}
