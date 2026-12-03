package devtool_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/internal/devtool"
)

var _ = Describe("devtool", Label("unit"), func() {
	DescribeTable("NextVersion",
		func(tags []string, patch bool, want string) {
			Expect(devtool.NextVersion(tags, patch).String()).To(Equal(want))
		},
		Entry("no tags: the first minor", nil, false, "v0.1.0"),
		Entry("no tags: the first patch", nil, true, "v0.0.1"),
		Entry("the next minor above the highest", []string{"v0.1.0", "v0.2.0", "v0.1.5"}, false, "v0.3.0"),
		Entry("the next patch above the highest", []string{"v0.2.0", "v0.1.9"}, true, "v0.2.1"),
		Entry("compares numerically", []string{"v0.9.0", "v0.10.0"}, false, "v0.11.0"),
		Entry("a minor resets the patch", []string{"v1.4.7"}, false, "v1.5.0"),
		Entry("ignores tags that aren't release versions",
			[]string{"v0.2.0", "v9.0.0-rc.1", "v5.0.0+meta", "5.0.0", "vnext", "v0.2.x"}, false, "v0.3.0"),
	)

	Describe("ParseConfig", func() {
		It("reads the ordered generator list", func() {
			c, err := devtool.ParseConfig([]byte(`
[[generator]]
name = "protobuf"
run = ["buf", "generate"]

[[generator]]
name = "surface"
run = ["go", "run", "./cmd/surface"]
`))
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Generators).To(Equal([]devtool.Generator{
				{Name: "protobuf", Run: []string{"buf", "generate"}},
				{Name: "surface", Run: []string{"go", "run", "./cmd/surface"}},
			}))
		})

		It("accepts a file with no generators", func() {
			c, err := devtool.ParseConfig([]byte("# nothing yet\n"))
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Generators).To(BeEmpty())
		})

		DescribeTable("rejects",
			func(doc, message string) {
				_, err := devtool.ParseConfig([]byte(doc))
				Expect(err).To(MatchError(ContainSubstring(message)))
			},
			Entry("an unknown top-level key, naming it", "generators = []\n", `unknown key "generators"`),
			Entry("an unknown generator key, naming it and its line",
				"[[generator]]\nname = \"a\"\nrun = [\"x\"]\ncmd = \"y\"\n", `devtool.toml:4: unknown key "generator.cmd"`),
			Entry("a generator without a name", "[[generator]]\nrun = [\"x\"]\n", "generator 1 has no name"),
			Entry("a generator without a command", "[[generator]]\nname = \"a\"\n", `generator "a" has no run command`),
			Entry("malformed TOML", "[[generator]\n", "devtool.toml:1"),
		)
	})

	It("refuses an unknown test label", func() {
		err := devtool.Test(context.Background(), ".", "e2e", nil, nil)
		Expect(err).To(MatchError(ContainSubstring(`unknown label "e2e"`)))
	})
})
