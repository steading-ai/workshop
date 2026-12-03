package foundation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/foundation/foundationtest"
)

// problemAt matches a problem by component and path, and by a substring of
// its message.
func problemAt(component, path, message string) OmegaMatcher {
	return And(
		HaveField("Component", component),
		HaveField("Path", path),
		HaveField("Message", ContainSubstring(message)),
	)
}

var _ = Describe("Validate", Label("unit"), func() {
	It("accepts a sound foundation", func() {
		f := foundationtest.New("acme", "1.0.0").
			Component("editor").
			Managed(".editorconfig", "indent_size = {{.indent}}\n").
			Var(foundation.Var{Name: "indent", Default: "2"}).
			Scaffolded("README.md", "# {{.indent}}\n").
			Component("agents").
			Requires("editor").
			Section("AGENTS.md", "lint", "Run the linter.\n").
			Entry(foundation.Entry{Path: "gen/api.go", Class: foundation.Generated}).
			Component("tests").
			Section("AGENTS.md", "tests", "Run the specs.\n").
			Build()

		Expect(foundation.Validate(f)).To(BeEmpty())
	})

	It("reports every defect, each naming its component and path", func() {
		f := foundationtest.New("acme", "1.0.0").
			Component("editor").
			Managed(".editorconfig", "indent_size = {{.indent}}\n").
			Entry(foundation.Entry{Path: "/etc/hosts", Source: "files/hosts", Class: foundation.Managed}).
			Component("lint").
			Managed(".editorconfig", "root = true\n").
			Build()

		Expect(foundation.Validate(f)).To(ConsistOf(
			problemAt("editor", ".editorconfig", `undeclared var "indent"`),
			problemAt("editor", "/etc/hosts", "must be relative"),
			problemAt("lint", ".editorconfig", `already claimed by component "editor"`),
		))
	})

	DescribeTable("reports one defect",
		func(f foundation.Foundation, component, path, message string) {
			Expect(foundation.Validate(f)).To(ConsistOf(problemAt(component, path, message)))
		},
		Entry("a duplicate component name",
			foundationtest.New("acme", "1").Component("editor").Component("editor").Build(),
			"editor", "", "more than once"),
		Entry("an unnamed component",
			foundationtest.New("acme", "1").Component("").Build(),
			"", "", "no name"),
		Entry("an unknown requirement",
			foundationtest.New("acme", "1").Component("agents").Requires("lint").Build(),
			"agents", "", `unknown component "lint"`),
		Entry("a path that climbs out",
			foundationtest.New("acme", "1").Component("editor").Managed("../outside", "x").Build(),
			"editor", "../outside", "stay inside"),
		Entry("a source missing from the files",
			foundationtest.New("acme", "1").Component("editor").
				Entry(foundation.Entry{Path: "a.txt", Source: "files/absent", Class: foundation.Managed}).Build(),
			"editor", "a.txt", `"files/absent" is missing`),
		Entry("a managed entry without a source",
			foundationtest.New("acme", "1").Component("editor").
				Entry(foundation.Entry{Path: "a.txt", Class: foundation.Managed}).Build(),
			"editor", "a.txt", "needs a source"),
		Entry("a managed section without a section ID",
			foundationtest.New("acme", "1").Component("editor").
				File("AGENTS.md", foundation.ManagedSection, "x").Build(),
			"editor", "AGENTS.md", "needs a section ID"),
		Entry("a section on another class",
			foundationtest.New("acme", "1").Component("editor").
				Entry(foundation.Entry{Path: "AGENTS.md", Class: foundation.Constrained, Section: "x"}).Build(),
			"editor", "AGENTS.md", "only a managed section"),
		Entry("an unknown class",
			foundationtest.New("acme", "1").Component("editor").
				Entry(foundation.Entry{Path: "a.txt"}).Build(),
			"editor", "a.txt", "unknown class"),
		Entry("a template that doesn't parse",
			foundationtest.New("acme", "1").Component("editor").Managed("a.txt", "{{.x").Build(),
			"editor", "a.txt", "does not parse"),
		Entry("two components claiming the same section",
			foundationtest.New("acme", "1").
				Component("a").Section("AGENTS.md", "lint", "x").
				Component("b").Section("AGENTS.md", "lint", "y").Build(),
			"b", "AGENTS.md", `already claimed by component "a"`),
		Entry("a section and a whole-file claim on one path",
			foundationtest.New("acme", "1").
				Component("a").Section("AGENTS.md", "lint", "x").
				Component("b").Managed("AGENTS.md", "y").Build(),
			"b", "AGENTS.md", `already claimed by component "a"`),
	)

	It("needs a source only for the classes that write files", func() {
		f := foundationtest.New("acme", "1").Component("editor").
			Entry(foundation.Entry{Path: "gen/a.go", Class: foundation.Generated}).
			Entry(foundation.Entry{Path: "go.mod", Class: foundation.Constrained}).
			Entry(foundation.Entry{Path: "scratch", Class: foundation.Unmanaged}).
			Build()
		Expect(foundation.Validate(f)).To(BeEmpty())
	})

	It("names each problem in its error text", func() {
		p := foundation.Problem{Component: "editor", Path: "a.txt", Message: "needs a source"}
		Expect(p.Error()).To(Equal("component editor: a.txt: needs a source"))
	})
})
