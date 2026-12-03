package gk

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
	"github.com/steading-ai/workshop/groundskeeper/reconcile"
)

// actionRecord is one plan or apply action as a JSON line.
type actionRecord struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Section   string `json:"section,omitempty"`
	Class     string `json:"class"`
	Component string `json:"component"`
	Reason    string `json:"reason"`
}

// diagnosticRecord is one check finding as a JSON line.
type diagnosticRecord struct {
	Rule     string `json:"rule"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
	NextStep string `json:"next_step"`
}

// repository is what a command reads from the repository at dir.
type repository struct {
	dir      string
	manifest manifest.Manifest
	lock     manifest.Lock
}

// errNoManifest means the repository hasn't adopted a foundation.
var errNoManifest = errors.New("no " + manifest.FileName)

// load reads the manifest and lock. A missing lock is an empty one.
func load(dir string) (repository, error) {
	r := repository{dir: dir}
	data, err := os.ReadFile(filepath.Join(dir, manifest.FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return r, fmt.Errorf("%w in %s", errNoManifest, dir)
	}
	if err != nil {
		return r, err
	}
	if r.manifest, err = manifest.Parse(data); err != nil {
		return r, err
	}
	data, err = os.ReadFile(filepath.Join(dir, manifest.LockFileName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return r, nil
	case err != nil:
		return r, err
	}
	r.lock, err = manifest.ParseLock(data)
	return r, err
}

// loadFailure reports a load error with the right status.
func loadFailure(o *outputs, err error) int {
	if errors.Is(err, errNoManifest) {
		return o.fail(ExitFindings, err, "run gk init")
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return o.fail(ExitInternal, err, "")
	}
	return o.fail(ExitFindings, err, "fix "+manifest.FileName+" or "+manifest.LockFileName)
}

func (r repository) plan(ctx context.Context, f foundation.Foundation) (reconcile.Changeset, error) {
	return reconcile.Plan(ctx, f, r.manifest, r.lock, os.DirFS(r.dir))
}

// failure reports err with the status its cause deserves: a refusal that
// comes from the repository's state is a finding; a cancellation, or a
// failed read or write, is internal; anything else, an invalid manifest or
// selection, gets userCode with nextStep. Refusals are tested first because
// they may wrap the file error that revealed them. note is added to the
// next step in every case.
func failure(o *outputs, err error, userCode int, nextStep, note string) int {
	var pathErr *fs.PathError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return o.fail(ExitInternal, err, note)
	case errors.Is(err, reconcile.ErrConflicts):
		return o.fail(ExitFindings, err, "fix the section markers by hand"+note)
	case errors.Is(err, reconcile.ErrStale):
		return o.fail(ExitFindings, err, "run gk apply again"+note)
	case errors.Is(err, reconcile.ErrOutside):
		return o.fail(ExitFindings, err, "remove the symlink that leads outside the repository"+note)
	case errors.As(err, &pathErr):
		return o.fail(ExitInternal, err, note)
	}
	return o.fail(userCode, err, nextStep+note)
}

func runPlan(ctx context.Context, f foundation.Foundation, dir string, o *outputs) int {
	r, err := load(dir)
	if err != nil {
		return loadFailure(o, err)
	}
	p, err := r.plan(ctx, f)
	if err != nil {
		return failure(o, err, ExitFindings, "fix "+manifest.FileName, "")
	}
	printActions(o, p.Actions, false)
	if len(p.Conflicts()) > 0 {
		return ExitFindings
	}
	return ExitOK
}

func applyFlags(flags *flag.FlagSet) func(context.Context, foundation.Foundation, string, *outputs) int {
	overwrite := flags.Bool("overwrite", false, "resolve conflicts by replacing the repository's edits")
	return func(ctx context.Context, f foundation.Foundation, dir string, o *outputs) int {
		r, err := load(dir)
		if err != nil {
			return loadFailure(o, err)
		}
		return apply(ctx, f, r, *overwrite, "", o)
	}
}

// apply plans and applies, printing what it changed. note, when set, is
// added to the next step of any failure.
func apply(ctx context.Context, f foundation.Foundation, r repository, overwrite bool, note string, o *outputs) int {
	p, err := r.plan(ctx, f)
	if err != nil {
		return failure(o, err, ExitFindings, "fix "+manifest.FileName, note)
	}
	var blocking []reconcile.Action
	for _, a := range p.Conflicts() {
		if !overwrite || a.Resolution() == 0 {
			blocking = append(blocking, a)
		}
	}
	if len(blocking) > 0 {
		printActions(o, blocking, false)
		next := "resolve them, or run gk apply --overwrite to replace the repository's edits"
		for _, a := range blocking {
			if a.Resolution() == 0 {
				next = "fix the section markers by hand"
			}
		}
		return o.fail(ExitFindings, fmt.Errorf("%d conflicts; nothing written", len(blocking)), next+note)
	}
	if err := reconcile.Apply(ctx, p, r.dir, reconcile.ApplyOptions{Overwrite: overwrite}); err != nil {
		return failure(o, err, ExitInternal, "", note)
	}
	printActions(o, p.Actions, overwrite)
	return ExitOK
}

// printActions prints every action that changes something. When none
// does, it prints "no changes" as text and {"changes":0} as JSON, so a
// script can tell an up-to-date repository from no output. With overwritten set, a conflict
// is printed as the change the overwrite made.
func printActions(o *outputs, actions []reconcile.Action, overwritten bool) {
	printed := false
	for _, a := range actions {
		kind := a.Kind
		if kind == reconcile.Conflict && overwritten {
			kind = a.Resolution()
		}
		if kind == reconcile.Skip {
			continue
		}
		printed = true
		where := a.Path
		if a.Section != "" {
			where += "#" + a.Section
		}
		o.record(actionRecord{
			Kind: kind.String(), Path: a.Path, Section: a.Section,
			Class: a.Class.String(), Component: a.Component, Reason: a.Reason,
		}, fmt.Sprintf("%s %s (%s, %s): %s", kind, where, a.Class, a.Component, a.Reason))
	}
	if !printed {
		o.record(noChangesRecord{}, "no changes")
	}
}

// noChangesRecord is the one JSON record of a plan or apply that changes
// nothing.
type noChangesRecord struct {
	Changes int `json:"changes"`
}

func runCheck(ctx context.Context, f foundation.Foundation, dir string, o *outputs) int {
	r, err := load(dir)
	if err != nil {
		return loadFailure(o, err)
	}
	diags, err := reconcile.Check(ctx, f, r.manifest, r.lock, os.DirFS(dir))
	if err != nil {
		return failure(o, err, ExitFindings, "fix "+manifest.FileName, "")
	}
	for _, d := range diags {
		where := d.Path
		if d.Line > 0 {
			where = fmt.Sprintf("%s:%d", d.Path, d.Line)
		}
		text := fmt.Sprintf("%s: %s: %s", where, d.Rule, d.Message)
		if d.NextStep != "" {
			text += " (" + d.NextStep + ")"
		}
		o.record(diagnosticRecord(d), text)
	}
	if len(diags) > 0 {
		return ExitFindings
	}
	o.note("no findings")
	return ExitOK
}

func initFlags(flags *flag.FlagSet) func(context.Context, foundation.Foundation, string, *outputs) int {
	var components, vars listFlag
	flags.Var(&components, "component", "adopt this `component` (repeatable; default every component)")
	flags.Var(&vars, "var", "set a var, as `name=value` (repeatable)")
	return func(ctx context.Context, f foundation.Foundation, dir string, o *outputs) int {
		m, err := newManifest(f, components, vars)
		if err != nil {
			return o.fail(ExitUsage, err, "")
		}
		path := filepath.Join(dir, manifest.FileName)
		if _, err := os.Stat(path); err == nil {
			return o.fail(ExitFindings, fmt.Errorf("%s already exists", path), "edit it and run gk apply")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return o.fail(ExitInternal, err, "")
		}
		if missing := missingVars(f, m); len(missing) > 0 {
			return o.fail(ExitUsage, missingError(f, missing), missingNextStep(f, m, components, vars, missing))
		}
		r := repository{dir: dir, manifest: m}
		// Plan before writing anything, so a bad selection or var leaves
		// the repository untouched.
		if _, err := r.plan(ctx, f); err != nil {
			return failure(o, err, ExitUsage, "", "")
		}
		if err := os.WriteFile(path, m.Marshal(), 0o644); err != nil {
			return o.fail(ExitInternal, err, "")
		}
		return apply(ctx, f, r, false, "; "+manifest.FileName+" was written, so finish with gk apply", o)
	}
}

// missingVars returns, by component, the required vars m's components
// declare and m doesn't give, in the foundation's order.
func missingVars(f foundation.Foundation, m manifest.Manifest) map[string][]string {
	missing := map[string][]string{}
	for _, c := range f.Components {
		if !slices.Contains(m.Components, c.Name) {
			continue
		}
		for _, v := range c.Vars {
			if _, ok := m.Vars[v.Name]; v.Required && !ok {
				missing[c.Name] = append(missing[c.Name], v.Name)
			}
		}
	}
	return missing
}

// missingError names every missing var with its component, in the
// foundation's order, as Component.Resolve does.
func missingError(f foundation.Foundation, missing map[string][]string) error {
	var errs []error
	for _, c := range f.Components {
		for _, v := range missing[c.Name] {
			component := c.Name
			errs = append(errs, fmt.Errorf("%w: component %q: %s is required", foundation.ErrVar, component, v))
		}
	}
	return errors.Join(errs...)
}

// missingNextStep names the ways forward: give the missing vars, or, when
// init chose every component, adopt only those that neither need a missing
// var nor require a component that does.
func missingNextStep(f foundation.Foundation, m manifest.Manifest, named, vars []string, missing map[string][]string) string {
	var give []string
	for _, c := range f.Components {
		for _, v := range missing[c.Name] {
			give = append(give, "--var "+v+"=<value>")
		}
	}
	next := "give " + strings.Join(give, " ")
	if len(named) > 0 {
		return next
	}
	excluded := map[string]bool{}
	for name := range missing {
		excluded[name] = true
	}
	// Requires names earlier components only in a valid foundation, but
	// repeat until nothing changes so the order doesn't matter.
	for changed := true; changed; {
		changed = false
		for _, c := range f.Components {
			if excluded[c.Name] {
				continue
			}
			for _, req := range c.Requires {
				if excluded[req] {
					excluded[c.Name], changed = true, true
					break
				}
			}
		}
	}
	args := []string{"gk", "init"}
	kept := 0
	for _, name := range m.Components {
		if !excluded[name] {
			args = append(args, "--component", name)
			kept++
		}
	}
	if kept == 0 {
		return next
	}
	for _, v := range vars {
		if !shellSafe.MatchString(v) {
			v = "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
		}
		args = append(args, "--var", v)
	}
	return next + ", or adopt only the components that need none: " + strings.Join(args, " ")
}

// shellSafe matches a word the shell passes through unchanged.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// newManifest selects the named components and the ones they require, or
// every component when none is named.
func newManifest(f foundation.Foundation, names, vars []string) (manifest.Manifest, error) {
	m := manifest.Manifest{Foundation: f.Name}
	byName := map[string]foundation.Component{}
	for _, c := range f.Components {
		byName[c.Name] = c
	}
	chosen := map[string]bool{}
	var add func(name string) error
	add = func(name string) error {
		c, ok := byName[name]
		if !ok {
			return fmt.Errorf("foundation %s has no component %q", f.Name, name)
		}
		if chosen[name] {
			return nil
		}
		chosen[name] = true
		for _, r := range c.Requires {
			if err := add(r); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range names {
		if err := add(name); err != nil {
			return m, err
		}
	}
	for _, c := range f.Components {
		if len(names) == 0 || chosen[c.Name] {
			m.Components = append(m.Components, c.Name)
		}
	}
	for _, v := range vars {
		name, value, ok := strings.Cut(v, "=")
		if !ok || name == "" {
			return m, fmt.Errorf("--var %q: want name=value", v)
		}
		if m.Vars == nil {
			m.Vars = map[string]string{}
		}
		m.Vars[name] = value
	}
	return m, nil
}

type versionRecord struct {
	Foundation string `json:"foundation"`
	Version    string `json:"version"`
	Engine     string `json:"engine"`
}

func runVersion(_ context.Context, f foundation.Foundation, _ string, o *outputs) int {
	engine := engineVersion()
	o.record(versionRecord{Foundation: f.Name, Version: f.Version, Engine: engine},
		fmt.Sprintf("%s %s (groundskeeper %s)", f.Name, f.Version, engine))
	return ExitOK
}

// engineVersion is the version of the module this package was built from,
// as the binary's build information records it, or "(devel)".
func engineVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	pkg := reflect.TypeFor[actionRecord]().PkgPath()
	for _, m := range append([]*debug.Module{&bi.Main}, bi.Deps...) {
		if m.Path != "" && strings.HasPrefix(pkg, m.Path+"/") {
			if m.Replace != nil {
				m = m.Replace
			}
			if m.Version == "" {
				return "(devel)"
			}
			return m.Version
		}
	}
	return "(devel)"
}
