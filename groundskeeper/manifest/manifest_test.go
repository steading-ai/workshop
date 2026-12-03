package manifest_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

const validManifest = `foundation = "acme"
components = ["editor", "lint"]

[vars]
indent = "2"

[[exceptions]]
rule = "lint-config"
path = "legacy/.golangci.yml"
reason = "migrating in a later change"
`

const digestA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const digestB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

const validLock = `foundation = 'acme'
version = '1.2.0'

[[files]]
path = '.editorconfig'
class = 'managed'
component = 'editor'
sha256 = '` + digestA + `'
`

var _ = Describe("Parse", Label("unit"), func() {
	It("decodes a manifest", func() {
		m, err := manifest.Parse([]byte(validManifest))
		Expect(err).NotTo(HaveOccurred())
		Expect(m).To(Equal(manifest.Manifest{
			Foundation: "acme",
			Components: []string{"editor", "lint"},
			Vars:       map[string]string{"indent": "2"},
			Exceptions: []manifest.Exception{{Rule: "lint-config", Path: "legacy/.golangci.yml", Reason: "migrating in a later change"}},
		}))
	})

	It("round-trips through Marshal", func() {
		m, err := manifest.Parse([]byte(validManifest))
		Expect(err).NotTo(HaveOccurred())
		back, err := manifest.Parse(m.Marshal())
		Expect(err).NotTo(HaveOccurred())
		Expect(back).To(Equal(m))
		Expect(manifest.Manifest{Foundation: "acme", Components: []string{"a"}}.Marshal()).NotTo(ContainSubstring("vars"))

		awkward := manifest.Manifest{
			Foundation: "acme",
			Components: []string{},
			Vars:       map[string]string{"quote": `it's "quoted"`, "lines": "a\nb\r\n", "dotted.key": "x", "with space": "\u2028"},
			Exceptions: []manifest.Exception{{Rule: "r", Reason: "multi\nline 'reason'"}},
		}
		back, err = manifest.Parse(awkward.Marshal())
		Expect(err).NotTo(HaveOccurred())
		Expect(back).To(Equal(awkward))
	})

	It("names an unknown key and its line", func() {
		_, err := manifest.Parse([]byte("foundation = \"acme\"\ncompnents = [\"editor\"]\n"))
		Expect(err).To(MatchError(ContainSubstring("groundskeeper.toml:2: unknown key compnents")))
	})

	It("names every unknown key, including nested ones", func() {
		_, err := manifest.Parse([]byte("foundation = \"acme\"\nextra = 1\n\n[[exceptions]]\nrule = \"r\"\nreason = \"why\"\nwhy = \"x\"\n"))
		Expect(err).To(MatchError(SatisfyAll(
			ContainSubstring(":2: unknown key extra"),
			ContainSubstring(":7: unknown key exceptions.why"),
		)))
	})

	DescribeTable("refuses a manifest",
		func(doc, message string) {
			_, err := manifest.Parse([]byte(doc))
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("with a duplicate key", "foundation = \"a\"\nfoundation = \"b\"\n", "groundskeeper.toml:2:"),
		Entry("without a foundation", "components = []\n", "foundation is required"),
		Entry("listing a component twice", "foundation = \"a\"\ncomponents = [\"x\", \"x\"]\n", `component "x" is listed more than once`),
		Entry("with an exception without a reason", "foundation = \"a\"\n[[exceptions]]\nrule = \"r\"\n", `exceptions[0] (rule "r") needs a reason`),
		Entry("with an exception whose reason is blank", "foundation = \"a\"\n[[exceptions]]\nrule = \"r\"\nreason = \"  \"\n", "needs a reason"),
		Entry("with an exception without a rule", "foundation = \"a\"\n[[exceptions]]\nreason = \"why\"\n", "exceptions[0] needs a rule"),
		Entry("with a var that isn't a string", "foundation = \"a\"\n[vars]\nindent = 2\n", "groundskeeper.toml:3:"),
		Entry("that isn't TOML", "foundation = \n", "groundskeeper.toml:1:"),
	)
})

var _ = Describe("Lock", Label("unit"), func() {
	lock := manifest.Lock{
		Foundation: "acme",
		Version:    "1.2.0",
		Files: []manifest.LockedFile{
			{Path: "b.txt", Class: foundation.Scaffolded, Component: "editor", SHA256: digestB},
			{Path: "AGENTS.md", Class: foundation.ManagedSection, Component: "tests", Section: "tests", SHA256: digestA},
			{Path: "AGENTS.md", Class: foundation.ManagedSection, Component: "lint", Section: "lint", SHA256: digestB},
			{Path: ".editorconfig", Class: foundation.Managed, Component: "editor", SHA256: digestA},
		},
	}

	It("sorts files by path, then section", func() {
		parsed, err := manifest.ParseLock(lock.Marshal())
		Expect(err).NotTo(HaveOccurred())
		var order []string
		for _, f := range parsed.Files {
			order = append(order, f.Path+"#"+f.Section)
		}
		Expect(order).To(Equal([]string{".editorconfig#", "AGENTS.md#lint", "AGENTS.md#tests", "b.txt#"}))
	})

	It("round-trips byte for byte", func() {
		first := lock.Marshal()
		parsed, err := manifest.ParseLock(first)
		Expect(err).NotTo(HaveOccurred())
		Expect(parsed.Marshal()).To(Equal(first))
	})

	It("doesn't reorder the caller's files", func() {
		files := append([]manifest.LockedFile(nil), lock.Files...)
		lock.Marshal()
		Expect(lock.Files).To(Equal(files))
	})

	It("records a class by name and omits an empty section", func() {
		out := string(lock.Marshal())
		Expect(out).To(ContainSubstring("class = 'managed section'"))
		Expect(strings.Count(out, "section = ")).To(Equal(2))
	})

	It("digests content in the form the lock records", func() {
		Expect(manifest.Digest([]byte("abc"))).To(Equal("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"))
	})

	It("parses a hand-written lock", func() {
		l, err := manifest.ParseLock([]byte(validLock))
		Expect(err).NotTo(HaveOccurred())
		Expect(l.Files).To(ConsistOf(manifest.LockedFile{Path: ".editorconfig", Class: foundation.Managed, Component: "editor", SHA256: digestA}))
	})

	DescribeTable("refuses a lock",
		func(doc, message string) {
			_, err := manifest.ParseLock([]byte(doc))
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("with an unknown key", strings.Replace(validLock, "component =", "owner = 'x'\ncomponent =", 1), "groundskeeper.lock:7: unknown key files.owner"),
		Entry("with a numeric class", strings.Replace(validLock, "'managed'", "1", 1), "groundskeeper.lock:6:"),
		Entry("with an empty class", strings.Replace(validLock, "'managed'", "''", 1), `unknown class ""`),
		Entry("with a path that isn't UTF-8", strings.Replace(validLock, ".editorconfig", "\xff", 1), "groundskeeper.lock"),
		Entry("with an unknown class", strings.Replace(validLock, "'managed'", "'owned'", 1), `unknown class "owned"`),
		Entry("without a version", strings.Replace(validLock, "version = '1.2.0'\n", "", 1), "version is required"),
		Entry("with a short digest", strings.Replace(validLock, digestA, "abc", 1), "64 lowercase hex digits"),
		Entry("with an uppercase digest", strings.Replace(validLock, digestA, strings.ToUpper(digestA), 1), "64 lowercase hex digits"),
		Entry("with a path outside the repository", strings.Replace(validLock, "'.editorconfig'", "'../x'", 1), "inside the repository"),
		Entry("recording a path twice", validLock+strings.SplitAfter(validLock, "\n\n")[1], "recorded more than once"),
	)
})
