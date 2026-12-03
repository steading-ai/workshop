package foundation_test

import (
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/foundation/foundationtest"
)

// component returns the only component of a one-component foundation.
func component(b *foundationtest.ComponentBuilder) foundation.Component {
	return b.Build().Components[0]
}

var _ = Describe("Component.Render", Label("unit"), func() {
	It("renders vars through the documented functions", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", `{{.name | upper}} {{lower .name}} {{quote .name}} {{join "," .name "b"}}`).
			Var(foundation.Var{Name: "name", Default: "Acme"}))

		out, err := c.Render(c.Entries[0], foundation.Vars{"name": "Acme"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`ACME acme "Acme" Acme,b`))
	})

	It("splits a list var into trimmed parts, an empty value into none", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", `{{range split "," .list}}[{{.}}]{{end}};{{range split "," .none}}x{{end}}`).
			Var(foundation.Var{Name: "list"}).Var(foundation.Var{Name: "none"}))

		out, err := c.Render(c.Entries[0], foundation.Vars{"list": " a, b,,c ", "none": ""})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`[a][b][c];`))
	})

	It("renders the same bytes every time", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", "{{range $i, $v := .}}{{$i}}={{$v}};{{end}}"))

		vars := foundation.Vars{}
		first, err := c.Render(c.Entries[0], vars)
		Expect(err).NotTo(HaveOccurred())
		for range 20 {
			Expect(c.Render(c.Entries[0], vars)).To(Equal(first))
		}
	})

	It("refuses a template that refers to an undeclared var, naming it and the path", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed(".editorconfig", "indent_size = {{if .tabs}}{{.width}}{{end}}\n").
			Var(foundation.Var{Name: "tabs"}))

		_, err := c.Render(c.Entries[0], foundation.Vars{"tabs": "yes", "width": "4"})
		Expect(err).To(MatchError(foundation.ErrUndeclaredVar))
		Expect(err.Error()).To(ContainSubstring(".editorconfig"))
		Expect(err.Error()).To(ContainSubstring("width"))
	})

	It("sees a var referred to through $, even in a branch that doesn't run", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", "{{if true}}ok{{else}}{{$.secret}}{{end}}"))

		_, err := c.Render(c.Entries[0], foundation.Vars{})
		Expect(err).To(MatchError(foundation.ErrUndeclaredVar))
		Expect(err.Error()).To(ContainSubstring("secret"))
	})

	It("refuses a template that invokes an undefined template", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", `{{if false}}{{template "header"}}{{end}}`))

		_, err := c.Render(c.Entries[0], foundation.Vars{})
		Expect(err).To(MatchError(ContainSubstring(`undefined template header`)))
	})

	It("follows invoked templates the source defines", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", `{{define "h"}}# {{.title}}{{end}}{{template "h" .}}`).
			Var(foundation.Var{Name: "title"}))

		Expect(c.Render(c.Entries[0], foundation.Vars{"title": "Acme"})).To(Equal([]byte("# Acme")))
	})

	It("refuses a declared var missing from vars", func() {
		c := component(foundationtest.New("acme", "1").Component("editor").
			Managed("cfg", "{{.indent}}").
			Var(foundation.Var{Name: "indent"}))

		_, err := c.Render(c.Entries[0], foundation.Vars{})
		Expect(err).To(MatchError(ContainSubstring("indent")))
	})
})

var _ = Describe("Entry.FileMode", Label("unit"), func() {
	It("defaults to 0o644 and keeps an explicit mode", func() {
		Expect(foundation.Entry{}.FileMode()).To(BeEquivalentTo(0o644))
		Expect(foundation.Entry{Mode: 0o755}.FileMode()).To(BeEquivalentTo(0o755))
	})
})

var _ = Describe("Component.Resolve", Label("unit"), func() {
	c := foundation.Component{Name: "editor", Vars: []foundation.Var{
		{Name: "indent", Default: "2", Pattern: regexp.MustCompile(`[0-9]+`)},
		{Name: "owner", Required: true},
		{Name: "style", Pattern: regexp.MustCompile(`a|ab`)},
	}}

	It("applies defaults and keeps given values", func() {
		vars, err := c.Resolve(foundation.Vars{"owner": "acme", "style": "ab", "extra": "ignored"})
		Expect(err).NotTo(HaveOccurred())
		Expect(vars).To(Equal(foundation.Vars{"indent": "2", "owner": "acme", "style": "ab"}))
	})

	It("reports every missing required var and pattern mismatch", func() {
		_, err := c.Resolve(foundation.Vars{"indent": "2x", "style": "b"})
		Expect(err).To(MatchError(foundation.ErrVar))
		Expect(err.Error()).To(SatisfyAll(
			ContainSubstring("owner is required"),
			ContainSubstring(`indent="2x"`),
			ContainSubstring(`style="b"`),
		))
	})
})

var _ = Describe("Class text form", Label("unit"), func() {
	It("round-trips every class by name", func() {
		for _, c := range []foundation.Class{foundation.Managed, foundation.ManagedSection, foundation.Scaffolded, foundation.Generated, foundation.Constrained, foundation.Unmanaged} {
			text, err := c.MarshalText()
			Expect(err).NotTo(HaveOccurred())
			var back foundation.Class
			Expect(back.UnmarshalText(text)).To(Succeed())
			Expect(back).To(Equal(c))
			Expect(c.Valid()).To(BeTrue())
		}
	})

	It("encodes an invalid class in a form that reads back as an error", func() {
		text, err := foundation.Class(0).MarshalText()
		Expect(err).NotTo(HaveOccurred())
		Expect(string(text)).To(Equal("Class(0)"))
		var back foundation.Class
		Expect(back.UnmarshalText(text)).To(MatchError(ContainSubstring(`unknown class "Class(0)"`)))
	})
})
