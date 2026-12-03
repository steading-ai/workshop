package foundation_test

import (
	"regexp"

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
			Entry(foundation.Entry{Path: "/etc/hosts", Class: foundation.Generated}).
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
			foundationtest.New("acme", "1").Component("editor").
				Entry(foundation.Entry{Path: "../outside", Class: foundation.Constrained}).Build(),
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
		Entry("a self-requirement",
			foundationtest.New("acme", "1").Component("a").Requires("a").Build(),
			"a", "", "requires itself"),
		Entry("a duplicate var",
			foundationtest.New("acme", "1").Component("a").
				Var(foundation.Var{Name: "x"}).Var(foundation.Var{Name: "x"}).Build(),
			"a", "", "var x is declared more than once"),
		Entry("a default that fails its pattern",
			foundationtest.New("acme", "1").Component("a").
				Var(foundation.Var{Name: "n", Default: "two", Pattern: regexp.MustCompile(`[0-9]+`)}).Build(),
			"a", "", `default "two" does not match`),
		Entry("a check with no Run",
			foundationtest.New("acme", "1").Component("a").
				Check(foundation.Check{Name: "fmt"}).Build(),
			"a", "", `check "fmt" has no Run`),
		Entry("a template invoking an undefined template",
			foundationtest.New("acme", "1").Component("a").Managed("x", `{{template "h"}}`).Build(),
			"a", "x", `undefined template "h"`),
		Entry("a template referring to an undeclared var through $",
			foundationtest.New("acme", "1").Component("a").Managed("x", `{{$.u}}`).Build(),
			"a", "x", `undeclared var "u"`),
		Entry("a path inside another claimed path",
			foundationtest.New("acme", "1").
				Component("a").Entry(foundation.Entry{Path: "gen", Class: foundation.Generated}).
				Component("b").Managed("gen/x.go", "x").Build(),
			"b", "gen/x.go", `inside gen, which is claimed by component "a"`),
		Entry("one component claiming a path twice",
			foundationtest.New("acme", "1").Component("a").Managed("x", "1").Scaffolded("x", "2").Build(),
			"a", "x", "another entry of the same component"),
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

	It("reports a bad path and a missing source on one entry as two problems", func() {
		f := foundationtest.New("acme", "1").Component("a").
			Entry(foundation.Entry{Path: "/abs", Class: foundation.Managed}).Build()

		Expect(foundation.Validate(f)).To(ConsistOf(
			problemAt("a", "/abs", "must be relative"),
			problemAt("a", "/abs", "needs a source"),
		))
	})

	It("reports a cycle in Requires once", func() {
		f := foundationtest.New("acme", "1").
			Component("a").Requires("b").
			Component("b").Requires("c").
			Component("c").Requires("a").Build()

		Expect(foundation.Validate(f)).To(ConsistOf(problemAt("a", "", "a → b → c → a")))
	})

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
