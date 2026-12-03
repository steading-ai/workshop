package reconcile_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/foundation/foundationtest"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
	"github.com/steading-ai/workshop/groundskeeper/reconcile"
)

func rules(diags []foundation.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Rule+" "+d.Path)
	}
	return out
}

// lintConfig is a check on a constrained file: it must mention "strict".
var lintConfig = foundation.Check{
	Name:    "lint-config",
	Summary: "the lint configuration is strict",
	Run: func(_ context.Context, repo foundation.RepoFS, _ foundation.Vars) []foundation.Diagnostic {
		return []foundation.Diagnostic{{Rule: "lint-config", Path: ".lint.yml", Message: "not strict"}}
	},
}

var _ = Describe("Check", Label("unit"), func() {
	var r repo
	BeforeEach(func() { r = newRepo() })

	It("reports nothing for a freshly applied repository", func() {
		f := acme("1.0.0", "Lint.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		Expect(r.check(f, all)).To(BeEmpty())
	})

	It("reports drift, missing files and missing sections", func() {
		f := acme("1.0.0", "Lint.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		r.write(".editorconfig", "indent_size = 8\n")
		r.write("AGENTS.md", "<!-- gk:begin tests -->\nRun the tests.\n<!-- gk:end tests -->\n")
		Expect(rules(r.check(f, all))).To(ConsistOf(
			"gk/drift .editorconfig",
			"gk/missing AGENTS.md",
		))
	})

	It("reports a managed file the foundation changed as drift", func() {
		Expect(r.apply(acme("1.0.0", "Lint.\n"), all, reconcile.ApplyOptions{})).To(Succeed())
		diags := r.check(acme("1.0.0", "Lint harder.\n"), all)
		Expect(rules(diags)).To(ConsistOf("gk/drift AGENTS.md"))
		Expect(diags[0].Message).To(ContainSubstring(`section "lint"`))
		Expect(diags[0].NextStep).To(Equal("run gk apply"))
	})

	It("reports a generated file that is absent or stale", func() {
		f := foundationtest.New("acme", "1.0.0").Component("gen").
			File("gen/a.go", foundation.Generated, "package gen\n").
			File("gen/b.go", foundation.Generated, "package gen\n").
			Entry(foundation.Entry{Path: "gen/c.go", Class: foundation.Generated}).
			Build()
		r.write("gen/a.go", "package gen\n")
		r.write("gen/b.go", "package old\n")
		Expect(rules(r.check(f, adopt("gen")))).To(ConsistOf("gk/stale-generated gen/b.go", "gk/stale-generated gen/c.go"))
	})

	It("reports a lock that lags the foundation or names unselected components", func() {
		f := acme("1.0.0", "Lint.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		Expect(rules(r.check(acme("1.1.0", "Lint.\n"), all))).To(ConsistOf("gk/lock groundskeeper.lock"))
		Expect(rules(r.check(f, adopt("editor", "agents")))).To(ContainElement("gk/lock groundskeeper.lock"))
	})

	It("reports a lock that is missing after an apply", func() {
		f := acme("1.0.0", "Lint.\n")
		Expect(r.apply(f, all, reconcile.ApplyOptions{})).To(Succeed())
		Expect(os.Remove(filepath.Join(r.root, manifest.LockFileName))).To(Succeed())
		Expect(rules(r.check(f, all))).To(ConsistOf("gk/lock groundskeeper.lock"))
	})

	Describe("component checks and exceptions", func() {
		f := foundationtest.New("acme", "1.0.0").Component("lint").
			Entry(foundation.Entry{Path: ".lint.yml", Class: foundation.Constrained}).
			Check(lintConfig).
			Build()

		It("runs the selected components' checks", func() {
			Expect(rules(r.check(f, adopt("lint")))).To(ConsistOf("lint-config .lint.yml"))
		})

		DescribeTable("applies an exception",
			func(e manifest.Exception, expected []string) {
				m := adopt("lint")
				m.Exceptions = []manifest.Exception{e}
				Expect(rules(r.check(f, m))).To(ConsistOf(expected))
			},
			Entry("for the rule and path", manifest.Exception{Rule: "lint-config", Path: ".lint.yml", Reason: "legacy"}, []string(nil)),
			Entry("for the rule everywhere", manifest.Exception{Rule: "lint-config", Reason: "legacy"}, []string(nil)),
			Entry("not for another path", manifest.Exception{Rule: "lint-config", Path: "other.yml", Reason: "legacy"}, []string{"lint-config .lint.yml"}),
			Entry("naming no rule that exists, which is itself reported", manifest.Exception{Rule: "lint-confg", Reason: "typo"}, []string{"lint-config .lint.yml", "gk/exception groundskeeper.toml"}),
		)
	})
})

var _ = DescribeTable("Unbalanced section markers", Label("unit"),
	func(content, reason string) {
		r := newRepo()
		r.write("AGENTS.md", content)
		p := r.plan(acme("1.0.0", "Lint.\n"), all)
		var lint reconcile.Action
		for _, a := range p.Actions {
			if a.Section == "lint" {
				lint = a
			}
		}
		Expect(lint.Kind).To(Equal(reconcile.Conflict))
		Expect(lint.Reason).To(ContainSubstring(reason))
	},
	Entry("a begin without an end", "# gk:begin lint\nx\n", `line 1: section "lint" never ends`),
	Entry("an end without a begin", "x\n# gk:end lint\n", `line 2: section "lint" ends without beginning`),
	Entry("a section repeated", "# gk:begin lint\n# gk:end lint\n# gk:begin lint\n# gk:end lint\n", `line 3: section "lint" appears more than once`),
	Entry("a section opened inside another", "# gk:begin tests\n# gk:begin lint\n# gk:end lint\n# gk:end tests\n", `line 2: section "lint" begins inside section "tests"`),
	Entry("ends crossed", "# gk:begin lint\n# gk:end tests\n", `section "tests" ends without beginning`),
)
