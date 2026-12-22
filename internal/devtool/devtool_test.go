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
			Entry("a test label Ginkgo can't filter on", "[test]\nlabels = [\"E2E\"]\n", `test label "E2E"`),
		)
	})

	It("refuses an unknown test label", func() {
		err := devtool.Test(context.Background(), ".", "e2e", nil, nil, nil)
		Expect(err).To(MatchError(ContainSubstring(`unknown label "e2e"`)))
		Expect(err).To(MatchError(ContainSubstring("[test] labels")))
	})

	It("runs a label devtool.toml's [test] table adds, with a container runtime", func() {
		// devtool test --label unit runs this spec with UnreachableDocker.
		GinkgoT().Setenv("DOCKER_HOST", "unix:///run/spec/docker.sock")
		c, err := devtool.ParseConfig([]byte("[test]\nlabels = [\"e2e\", \"load\"]\n"))
		Expect(err).NotTo(HaveOccurred())
		cmd, err := devtool.TestCommand(context.Background(), "root", "e2e", c.Test.Labels)
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Args).To(Equal([]string{"go", "tool", "ginkgo", "-r", "--label-filter=e2e"}))
		Expect(cmd.Dir).To(Equal("root"))
		Expect(cmd.Env).To(ContainElement("DOCKER_HOST=unix:///run/spec/docker.sock"))
		Expect(cmd.Env).NotTo(ContainElement("DOCKER_HOST=" + devtool.UnreachableDocker))
		_, err = devtool.TestCommand(context.Background(), "root", "acceptance", c.Test.Labels)
		Expect(err).To(MatchError(ContainSubstring(`unknown label "acceptance"`)))
	})

	It("runs unit specs with no reachable container runtime", func() {
		cmd, err := devtool.TestCommand(context.Background(), "root", "unit", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Env).To(ContainElement("DOCKER_HOST=" + devtool.UnreachableDocker))
	})
})
