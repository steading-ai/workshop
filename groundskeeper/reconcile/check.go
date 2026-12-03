package reconcile

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

// The rules Check reports under, besides the components' own checks.
const (
	// RuleDrift: a managed file or section differs from the foundation.
	RuleDrift = "gk/drift"
	// RuleMissing: a managed or scaffolded file, or a managed section, is
	// absent.
	RuleMissing = "gk/missing"
	// RuleStaleGenerated: a generated file is absent, or differs from the
	// template its entry names.
	RuleStaleGenerated = "gk/stale-generated"
	// RuleLock: the lock disagrees with the manifest or the foundation.
	RuleLock = "gk/lock"
	// RuleException: a manifest exception names a rule that doesn't exist.
	RuleException = "gk/exception"
)

// Check reports how repo differs from what the manifest selects, without
// changing anything. It runs the selected components' checks too, then
// drops every diagnostic a manifest exception excuses. It fails, rather
// than reporting, for the reasons Plan does.
func Check(ctx context.Context, f foundation.Foundation, m manifest.Manifest, lock manifest.Lock, repo foundation.RepoFS) ([]foundation.Diagnostic, error) {
	p, err := Plan(ctx, f, m, lock, repo)
	if err != nil {
		return nil, err
	}
	selected, vars, err := selection(f, m)
	if err != nil {
		return nil, err
	}

	var diags []foundation.Diagnostic
	for _, a := range p.Actions {
		if d, ok := actionDiagnostic(a); ok {
			diags = append(diags, d)
		}
	}
	diags = append(diags, lockDiagnostics(f, m, lock, p)...)

	rules := map[string]bool{RuleDrift: true, RuleMissing: true, RuleStaleGenerated: true, RuleLock: true, RuleException: true}
	pl := planner{repo: repo}
	for _, c := range selected {
		for _, e := range c.Entries {
			if e.Class != foundation.Generated {
				continue
			}
			d, ok, err := pl.generated(c, e, vars[c.Name])
			if err != nil {
				return nil, err
			}
			if ok {
				diags = append(diags, d)
			}
		}
		for _, check := range c.Checks {
			rules[check.Name] = true
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			diags = append(diags, check.Run(ctx, repo, vars[c.Name])...)
		}
	}

	diags = excuse(diags, m.Exceptions)
	for i, e := range m.Exceptions {
		if !rules[e.Rule] {
			diags = append(diags, foundation.Diagnostic{
				Rule:     RuleException,
				Path:     manifest.FileName,
				Message:  fmt.Sprintf("exceptions[%d] names rule %q, which no selected component or gk defines", i, e.Rule),
				NextStep: "correct the rule name or remove the exception",
			})
		}
	}
	slices.SortStableFunc(diags, func(a, b foundation.Diagnostic) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Rule, b.Rule))
	})
	return diags, nil
}

// actionDiagnostic turns a planned change into the drift it reveals.
func actionDiagnostic(a Action) (foundation.Diagnostic, bool) {
	where := a.Path
	if a.Section != "" {
		where = fmt.Sprintf("section %q of %s", a.Section, a.Path)
	}
	d := foundation.Diagnostic{Path: a.Path, NextStep: "run gk apply"}
	switch {
	case a.Kind == Skip:
		return d, false
	case a.missing:
		d.Rule, d.Message = RuleMissing, fmt.Sprintf("%s (%s, component %s) is absent", where, a.Class, a.Component)
	case a.Kind == Conflict:
		d.Rule, d.Message = RuleDrift, fmt.Sprintf("%s (%s, component %s): %s", where, a.Class, a.Component, a.Reason)
		d.NextStep = "restore the foundation's content, or run gk apply --overwrite to replace the repository's"
		if a.resolution == 0 {
			d.NextStep = "fix the section markers by hand"
		}
	default:
		d.Rule, d.Message = RuleDrift, fmt.Sprintf("%s (%s, component %s) is out of date: %s", where, a.Class, a.Component, a.Reason)
	}
	return d, true
}

// lockDiagnostics reports where the lock disagrees with the manifest, or
// lags the foundation in ways a file comparison doesn't show.
func lockDiagnostics(f foundation.Foundation, m manifest.Manifest, lock manifest.Lock, p Changeset) []foundation.Diagnostic {
	var diags []foundation.Diagnostic
	add := func(format string, args ...any) {
		diags = append(diags, foundation.Diagnostic{Rule: RuleLock, Path: manifest.LockFileName, Message: fmt.Sprintf(format, args...), NextStep: "run gk apply"})
	}
	if lock.Foundation == "" && len(lock.Files) == 0 {
		// No lock. Before a first apply the missing files say enough;
		// after one, the lock itself is what is missing.
		if len(p.Lock.Files) > 0 && !p.hasWrites() {
			add("no lock records what gk wrote")
		}
		return diags
	}
	if lock.Foundation != m.Foundation {
		add("lock records foundation %q, but the manifest adopts %q", lock.Foundation, m.Foundation)
	}
	if lock.Version != f.Version {
		add("lock records foundation version %s, but the foundation is at %s", lock.Version, f.Version)
	}
	selected := map[string]bool{}
	for _, c := range m.Components {
		selected[c] = true
	}
	for _, l := range lock.Files {
		if !selected[l.Component] {
			add("lock records %s for component %q, which the manifest doesn't select", l.Path, l.Component)
		}
	}
	if !bytes.Equal(p.Lock.Marshal(), lock.Marshal()) && len(diags) == 0 && !p.hasWrites() {
		add("lock doesn't record what the repository already holds")
	}
	return diags
}

func (p Changeset) hasWrites() bool {
	for _, a := range p.Actions {
		if a.Kind != Skip {
			return true
		}
	}
	return false
}

// generated reports a generated file that is absent, or that differs from
// its template when its entry names one.
func (p *planner) generated(c foundation.Component, e foundation.Entry, vars foundation.Vars) (foundation.Diagnostic, bool, error) {
	disk, exists, err := p.read(e.Path)
	if err != nil {
		return foundation.Diagnostic{}, false, err
	}
	d := foundation.Diagnostic{Rule: RuleStaleGenerated, Path: e.Path, NextStep: "regenerate it"}
	if !exists {
		d.Message = fmt.Sprintf("generated file %s (component %s) is absent", e.Path, c.Name)
		return d, true, nil
	}
	if e.Source == "" {
		return d, false, nil
	}
	want, err := c.Render(e, vars)
	if err != nil {
		return foundation.Diagnostic{}, false, err
	}
	if bytes.Equal(disk, want) {
		return d, false, nil
	}
	d.Message = fmt.Sprintf("generated file %s (component %s) differs from what its template produces", e.Path, c.Name)
	return d, true, nil
}

// excuse drops the diagnostics an exception covers: same rule, and the
// same path or an exception with no path.
func excuse(diags []foundation.Diagnostic, exceptions []manifest.Exception) []foundation.Diagnostic {
	return slices.DeleteFunc(diags, func(d foundation.Diagnostic) bool {
		for _, e := range exceptions {
			if e.Rule == d.Rule && (e.Path == "" || e.Path == d.Path) {
				return true
			}
		}
		return false
	})
}
