package reconcile_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/foundation/foundationtest"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
	"github.com/steading-ai/workshop/groundskeeper/reconcile"
)

// repo is a temporary consuming repository.
type repo struct{ root string }

func newRepo() repo { return repo{root: GinkgoT().TempDir()} }

func (r repo) write(name, content string) {
	full := filepath.Join(r.root, filepath.FromSlash(name))
	Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
	Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
}

func (r repo) read(name string) string {
	data, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(name)))
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

func (r repo) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(r.root, filepath.FromSlash(name)))
	return err == nil
}

func (r repo) lock() manifest.Lock {
	data, err := os.ReadFile(filepath.Join(r.root, manifest.LockFileName))
	if os.IsNotExist(err) {
		return manifest.Lock{}
	}
	Expect(err).NotTo(HaveOccurred())
	l, err := manifest.ParseLock(data)
	Expect(err).NotTo(HaveOccurred())
	return l
}

func (r repo) plan(f foundation.Foundation, m manifest.Manifest) reconcile.Changeset {
	p, err := reconcile.Plan(context.Background(), f, m, r.lock(), os.DirFS(r.root))
	Expect(err).NotTo(HaveOccurred())
	return p
}

func (r repo) apply(f foundation.Foundation, m manifest.Manifest, opts reconcile.ApplyOptions) error {
	return reconcile.Apply(context.Background(), r.plan(f, m), r.root, opts)
}

func (r repo) check(f foundation.Foundation, m manifest.Manifest) []foundation.Diagnostic {
	diags, err := reconcile.Check(context.Background(), f, m, r.lock(), os.DirFS(r.root))
	Expect(err).NotTo(HaveOccurred())
	return diags
}

func kinds(p reconcile.Changeset) map[string]reconcile.Kind {
	out := map[string]reconcile.Kind{}
	for _, a := range p.Actions {
		key := a.Path
		if a.Section != "" {
			key += "#" + a.Section
		}
		out[key] = a.Kind
	}
	return out
}

func adopt(components ...string) manifest.Manifest {
	return manifest.Manifest{Foundation: "acme", Components: components}
}

// acme builds the foundation the specs adopt, with the agents section's
// text given.
func acme(version, lintSection string) foundation.Foundation {
	return foundationtest.New("acme", version).
		Component("editor").
		Managed(".editorconfig", "indent_size = {{.indent}}\n").
		Var(foundation.Var{Name: "indent", Default: "2"}).
		Scaffolded("README.md", "# A project\n").
		Component("agents").
		Section("AGENTS.md", "lint", lintSection).
		Component("tests").
		Section("AGENTS.md", "tests", "Run the tests.\n").
		Build()
}

var all = adopt("editor", "agents", "tests")

var _ = Describe("Reconciliation", Label("unit"), func() {
	var r repo
	BeforeEach(func() { r = newRepo() })

	Describe("a first apply", func() {
		It("creates every file and section, and records them in the lock", func() {
			f := acme("1.0.0", "Run the linter.\n")
			p := r.plan(f, all)
			Expect(kinds(p)).To(Equal(map[string]reconcile.Kind{
				".editorconfig":   reconcile.Create,
				"README.md":       reconcile.Create,
				"AGENTS.md#lint":  reconcile.UpdateSection,
				"AGENTS.md#tests": reconcile.UpdateSection,
			}))
			Expect(reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{})).To(Succeed())

			Expect(r.read(".editorconfig")).To(Equal("indent_size = 2\n"))
			Expect(r.read("README.md")).To(Equal("# A project\n"))
			Expect(r.read("AGENTS.md")).To(Equal("<!-- gk:begin lint -->\nRun the linter.\n<!-- gk:end lint -->\n<!-- gk:begin tests -->\nRun the tests.\n<!-- gk:end tests -->\n"))
			l := r.lock()
			Expect(l.Foundation).To(Equal("acme"))
			Expect(l.Version).To(Equal("1.0.0"))
			Expect(l.Files).To(HaveLen(4))
			Expect(l.Files[0]).To(Equal(manifest.LockedFile{Path: ".editorconfig", Class: foundation.Managed, Component: "editor", SHA256: manifest.Digest([]byte("indent_size = 2\n"))}))
		})

		It("leaves no temporary files behind", func() {
			Expect(r.apply(acme("1.0.0", "Lint.\n"), all, reconcile.ApplyOptions{})).To(Succeed())
			entries, err := os.ReadDir(r.root)
			Expect(err).NotTo(HaveOccurred())
			for _, e := range entries {
				Expect(e.Name()).NotTo(HavePrefix(".gk-"))
			}
		})
	})

	It("plans only skips after applying once", func() {
		f := acme("1.0.0", "Run the linter.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		lockBefore := r.read(manifest.LockFileName)

		p := r.plan(f, all)
		for _, a := range p.Actions {
			Expect(a.Kind).To(Equal(reconcile.Skip), a.String())
		}
		Expect(p.Changes()).To(BeFalse())
		Expect(reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{})).To(Succeed())
		Expect(r.read(manifest.LockFileName)).To(Equal(lockBefore))
	})

	It("updates a managed section and keeps every byte outside its markers", func() {
		r.write("AGENTS.md", "# Agents\n")
		Expect(r.apply(acme("1.0.0", "Run the linter.\n"), all, reconcile.ApplyOptions{})).To(Succeed())

		applied := r.read("AGENTS.md")
		edited := "Intro the repository wrote.\r\n" + applied + "\nOutro, no trailing newline"
		r.write("AGENTS.md", edited)

		f := acme("1.1.0", "Run the linter twice.\n")
		Expect(kinds(r.plan(f, all))["AGENTS.md#lint"]).To(Equal(reconcile.UpdateSection))
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())

		Expect(r.read("AGENTS.md")).To(Equal(strings.Replace(edited, "Run the linter.\n", "Run the linter twice.\n", 1)))
		Expect(r.read("AGENTS.md")).To(HavePrefix("Intro the repository wrote.\r\n# Agents\n"))
		Expect(r.read("AGENTS.md")).To(HaveSuffix("\nOutro, no trailing newline"))
	})

	It("appends a missing section to an existing file in the file's comment syntax", func() {
		f := foundationtest.New("acme", "1.0.0").Component("ci").Section("ci.yml", "env", "FOO: bar\n").Build()
		r.write("ci.yml", "jobs: {}")
		Expect(r.apply(f, adopt("ci"), reconcile.ApplyOptions{})).To(Succeed())
		Expect(r.read("ci.yml")).To(Equal("jobs: {}\n# gk:begin env\nFOO: bar\n# gk:end env\n"))
	})

	Describe("a write that escapes the repository", func() {
		It("is refused, naming the path, with nothing written", func() {
			outside := GinkgoT().TempDir()
			Expect(os.Symlink(outside, filepath.Join(r.root, "out"))).To(Succeed())
			f := foundationtest.New("acme", "1.0.0").
				Component("editor").
				Managed(".editorconfig", "root = true\n").
				Managed("out/escape.txt", "gotcha\n").
				Build()

			err := r.apply(f, adopt("editor"), reconcile.ApplyOptions{})
			Expect(err).To(MatchError(ContainSubstring("out/escape.txt")))
			Expect(err).To(MatchError(reconcile.ErrOutside))

			Expect(r.exists(".editorconfig")).To(BeFalse())
			Expect(r.exists(manifest.LockFileName)).To(BeFalse())
			entries, err := os.ReadDir(outside)
			Expect(err).NotTo(HaveOccurred())
			Expect(entries).To(BeEmpty())
		})

		It("is refused when the file itself is a symlink pointing out", func() {
			outside := GinkgoT().TempDir()
			target := filepath.Join(outside, "target")
			Expect(os.WriteFile(target, []byte("theirs\n"), 0o644)).To(Succeed())
			Expect(os.Symlink(target, filepath.Join(r.root, ".editorconfig"))).To(Succeed())
			f := foundationtest.New("acme", "1.0.0").Component("editor").Managed(".editorconfig", "root = true\n").Build()

			err := r.apply(f, adopt("editor"), reconcile.ApplyOptions{Overwrite: true})
			Expect(err).To(MatchError(ContainSubstring(".editorconfig")))
			Expect(os.ReadFile(target)).To(Equal([]byte("theirs\n")))
		})
	})

	Describe("a managed file the repository edited", func() {
		var f foundation.Foundation
		BeforeEach(func() {
			f = acme("1.0.0", "Lint.\n")
			Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
			r.write(".editorconfig", "indent_size = 8\n")
		})

		It("is a conflict, and apply writes nothing", func() {
			p := r.plan(f, all)
			Expect(kinds(p)[".editorconfig"]).To(Equal(reconcile.Conflict))
			Expect(p.Conflicts()).To(HaveLen(1))
			lockBefore := r.read(manifest.LockFileName)

			err := reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{})
			Expect(err).To(MatchError(reconcile.ErrConflicts))
			Expect(err).To(MatchError(ContainSubstring(".editorconfig")))
			Expect(r.read(".editorconfig")).To(Equal("indent_size = 8\n"))
			Expect(r.read(manifest.LockFileName)).To(Equal(lockBefore))
		})

		It("is updated with --overwrite, and the lock records the new content", func() {
			Expect(r.apply(f, all, reconcile.ApplyOptions{Overwrite: true})).To(Succeed())
			Expect(r.read(".editorconfig")).To(Equal("indent_size = 2\n"))
			for _, a := range r.plan(f, all).Actions {
				Expect(a.Kind).To(Equal(reconcile.Skip), a.String())
			}
		})
	})

	It("treats an existing file gk never wrote as a conflict unless it already matches", func() {
		f := foundationtest.New("acme", "1.0.0").Component("editor").
			Managed(".editorconfig", "root = true\n").
			Managed(".gitattributes", "* text=auto\n").
			Build()
		r.write(".editorconfig", "root = false\n")
		r.write(".gitattributes", "* text=auto\n")

		p := r.plan(f, adopt("editor"))
		Expect(kinds(p)).To(Equal(map[string]reconcile.Kind{".editorconfig": reconcile.Conflict, ".gitattributes": reconcile.Skip}))
		Expect(p.Lock.Files).To(ConsistOf(HaveField("Path", ".gitattributes")))

		Expect(reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{Overwrite: true})).To(Succeed())
		Expect(r.read(".editorconfig")).To(Equal("root = true\n"))
		Expect(r.lock().Files).To(HaveLen(2))
	})

	It("never touches a scaffolded file once written", func() {
		f := acme("1.0.0", "Lint.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		r.write("README.md", "# Our project\n")

		changed := foundationtest.New("acme", "2.0.0").
			Component("editor").
			Managed(".editorconfig", "indent_size = {{.indent}}\n").
			Var(foundation.Var{Name: "indent", Default: "2"}).
			Scaffolded("README.md", "# A different project\n").
			Component("agents").Section("AGENTS.md", "lint", "Lint.\n").
			Component("tests").Section("AGENTS.md", "tests", "Run the tests.\n").
			Build()
		Expect(kinds(r.plan(changed, all))["README.md"]).To(Equal(reconcile.Skip))
		Expect(r.apply(changed, all, reconcile.ApplyOptions{})).To(Succeed())
		Expect(r.read("README.md")).To(Equal("# Our project\n"))
	})

	It("refuses to resolve unbalanced section markers, even with --overwrite", func() {
		r.write("AGENTS.md", "<!-- gk:begin lint -->\nhalf a section\n")
		p := r.plan(acme("1.0.0", "Lint.\n"), all)
		Expect(kinds(p)["AGENTS.md#lint"]).To(Equal(reconcile.Conflict))

		err := reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{Overwrite: true})
		Expect(err).To(MatchError(ContainSubstring("never ends")))
		Expect(r.exists(".editorconfig")).To(BeFalse())
	})

	It("writes a whole file with its entry's mode", func() {
		f := foundationtest.New("acme", "1.0.0").Component("hooks").Managed("bin/hook", "#!/bin/sh\n").Build()
		f.Components[0].Entries[0].Mode = 0o755
		Expect(r.apply(f, adopt("hooks"), reconcile.ApplyOptions{})).To(Succeed())
		info, err := os.Stat(filepath.Join(r.root, "bin", "hook"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o755)))
	})

	It("keeps a file's own mode when updating a section of it", func() {
		r.write("AGENTS.md", "# Agents\n")
		Expect(os.Chmod(filepath.Join(r.root, "AGENTS.md"), 0o600)).To(Succeed())
		Expect(r.apply(acme("1.0.0", "Lint.\n"), all, reconcile.ApplyOptions{})).To(Succeed())
		info, err := os.Stat(filepath.Join(r.root, "AGENTS.md"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	It("refuses, before writing anything, a path under a dangling symlink", func() {
		Expect(os.Symlink("nowhere", filepath.Join(r.root, "link"))).To(Succeed())
		f := foundationtest.New("acme", "1.0.0").Component("editor").
			Managed("a.txt", "a\n").
			Managed("link/z.txt", "z\n").
			Build()
		Expect(r.apply(f, adopt("editor"), reconcile.ApplyOptions{})).To(MatchError(ContainSubstring("link/z.txt")))
		Expect(r.exists("a.txt")).To(BeFalse())
	})

	It("ignores prose that mentions the marker syntax", func() {
		r.write("AGENTS.md", "Sections look like: see gk:begin lint for details.\n")
		Expect(r.apply(acme("1.0.0", "Lint.\n"), all, reconcile.ApplyOptions{})).To(Succeed())
		Expect(r.read("AGENTS.md")).To(HavePrefix("Sections look like: see gk:begin lint for details.\n<!-- gk:begin lint -->\nLint.\n"))
	})

	It("finds markers in block comments and with CRLF line endings", func() {
		f := foundationtest.New("acme", "1.0.0").Component("style").Section("site.css", "base", "a{}\n").Build()
		r.write("site.css", "/* gk:begin base */\r\na{}\n/* gk:end base */\r\nb{}\n")
		// Found and already matching: a skip, not an append.
		Expect(kinds(r.plan(f, adopt("style")))).To(Equal(map[string]reconcile.Kind{"site.css#base": reconcile.Skip}))
		r.write("site.css", "  /*gk:begin base*/\na{}\n/* gk:end base */\r\n")
		Expect(kinds(r.plan(f, adopt("style")))).To(Equal(map[string]reconcile.Kind{"site.css#base": reconcile.Skip}))
	})

	It("refuses a plan made stale by a later edit", func() {
		f := acme("1.0.0", "Lint.\n")
		p := r.plan(f, all)
		r.write(".editorconfig", "sneaked in\n")
		err := reconcile.Apply(context.Background(), p, r.root, reconcile.ApplyOptions{})
		Expect(err).To(MatchError(reconcile.ErrStale))
		Expect(err).To(MatchError(ContainSubstring(".editorconfig changed since it was planned")))
		Expect(r.exists("README.md")).To(BeFalse())
	})

	DescribeTable("refuses to plan",
		func(m manifest.Manifest, message string) {
			_, err := reconcile.Plan(context.Background(), foundationtest.New("acme", "1.0.0").
				Component("editor").Managed(".editorconfig", "x\n").
				Component("lint").Requires("editor").Managed(".lint", "y\n").
				Component("strict").Managed(".strict", "{{.level}}\n").Var(foundation.Var{Name: "level", Required: true}).
				Build(), m, manifest.Lock{}, os.DirFS(r.root))
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("another foundation", manifest.Manifest{Foundation: "other"}, `adopts foundation "other"`),
		Entry("an unknown component", adopt("editor", "nope"), `component "nope"`),
		Entry("a component without what it requires", adopt("lint"), `"lint" requires "editor"`),
		Entry("a missing required var", adopt("strict"), "level is required"),
	)
})
