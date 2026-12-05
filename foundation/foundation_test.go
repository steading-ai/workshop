package foundation_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pelletier/go-toml/v2"

	"github.com/steading-ai/workshop"
	"github.com/steading-ai/workshop/foundation"
	gkf "github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/gk"
	"github.com/steading-ai/workshop/internal/devtool"
)

func component(name string) gkf.Component {
	GinkgoHelper()
	for _, c := range foundation.Steading().Components {
		if c.Name == name {
			return c
		}
	}
	Fail("no component " + name)
	return gkf.Component{}
}

func render(c gkf.Component, path string, given gkf.Vars) string {
	GinkgoHelper()
	vars, err := c.Resolve(given)
	Expect(err).NotTo(HaveOccurred())
	for _, e := range c.Entries {
		if e.Path == path {
			out, err := c.Render(e, vars)
			Expect(err).NotTo(HaveOccurred())
			return string(out)
		}
	}
	Fail("no entry " + path)
	return ""
}

var _ = Describe("the steading foundation", Label("unit"), func() {
	It("is valid", func() {
		Expect(gkf.Validate(foundation.Steading())).To(BeEmpty())
	})

	It("is named steading, at Workshop's version", func() {
		f := foundation.Steading()
		Expect(f.Name).To(Equal("steading"))
		Expect(f.Version).To(Equal(workshop.Version().String()))
	})

	It("pins by default the tool versions Workshop's own mise.toml pins", func() {
		data, err := os.ReadFile("../mise.toml")
		Expect(err).NotTo(HaveOccurred())
		tools := component("tools")
		keys := map[string]string{
			"go":            `go`,
			"buf":           `buf`,
			"golangci_lint": `golangci-lint`,
			"hk":            `hk`,
			"rumdl":         `"github:rvben/rumdl"`,
		}
		Expect(tools.Vars).To(HaveLen(len(keys)))
		for _, v := range tools.Vars {
			key, ok := keys[v.Name]
			Expect(ok).To(BeTrue(), "unexpected var %s", v.Name)
			line := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + ` = "([^"]+)"$`)
			m := line.FindSubmatch(data)
			Expect(m).NotTo(BeNil(), "mise.toml pins no %s", key)
			Expect(v.Default).To(Equal(string(m[1])), v.Name)
			Expect(render(tools, ".mise/config.toml", nil)).To(ContainSubstring(key + ` = "` + v.Default + `"`))
		}
	})

	It("locks each tool it pins, unless the repository pins another version", func() {
		tools := component("tools")
		locked := func(vars gkf.Vars) map[string]any {
			var lock struct {
				Tools map[string]any `toml:"tools"`
			}
			Expect(toml.Unmarshal([]byte(render(tools, ".mise/mise.lock", vars)), &lock)).To(Succeed())
			return lock.Tools
		}
		Expect(locked(nil)).To(HaveKey("go"))
		Expect(locked(nil)).To(HaveLen(5))
		for _, key := range []string{"buf", "github:rvben/rumdl", "golangci-lint", "hk"} {
			Expect(locked(nil)).To(HaveKey(key))
		}
		other := locked(gkf.Vars{"go": "1.99.0"})
		Expect(other).NotTo(HaveKey("go"))
		Expect(other).To(HaveLen(4))
	})

	It("lints protobuf with buf only when the repository says it has some", func() {
		checks := component("checks")
		Expect(render(checks, "hk.pkl", nil)).NotTo(ContainSubstring("buf"))
		withProto := render(checks, "hk.pkl", gkf.Vars{"proto": "true"})
		Expect(withProto).To(ContainSubstring(`["buf-lint"] = Builtins.buf_lint`))
		Expect(withProto).To(ContainSubstring(`"go-vet", "buf-lint", "rumdl"`))
		Expect(withProto).To(ContainSubstring("...repo.steps"))
		Expect(withProto).To(ContainSubstring(`"check-generated") + repo.steps.keys.toList()`))
	})

	It("names branches after the required project var", func() {
		agents := component("agents")
		_, err := agents.Resolve(nil)
		Expect(err).To(MatchError(ContainSubstring("project is required")))
		_, err = agents.Resolve(gkf.Vars{"project": "Not A Slug"})
		Expect(err).To(HaveOccurred())
		Expect(render(agents, "AGENTS.md", gkf.Vars{"project": "thresh"})).To(ContainSubstring("Branch `thresh-<node number>`"))
	})

	It("leaves a repository room to define test labels of its own", func() {
		text := render(component("agents"), "AGENTS.md", gkf.Vars{"project": "thresh"})
		Expect(text).To(ContainSubstring("a repository may define more in its own sections"))
		Expect(text).NotTo(ContainSubstring("Every spec carries one of these labels"))
	})

	Describe("the interfaces component", func() {
		vars := gkf.Vars{"go_package_prefix": "example.test/demo/gen", "describe_cmd": "go run ./cmd/demo mcp --describe"}

		It("adds buf generation and the footprint check to devtool.toml, after tasks' section, with its budgets", func() {
			interfaces := component("interfaces")
			var doc string
			doc += render(component("tasks"), "devtool.toml", nil)
			for _, e := range interfaces.Entries {
				if e.Path == "devtool.toml" {
					resolved, err := interfaces.Resolve(vars)
					Expect(err).NotTo(HaveOccurred())
					out, err := interfaces.Render(e, resolved)
					Expect(err).NotTo(HaveOccurred())
					doc += string(out)
				}
			}
			c, err := devtool.ParseConfig([]byte(doc))
			Expect(err).NotTo(HaveOccurred(), doc)
			Expect(c.Generators).To(Equal([]devtool.Generator{
				{Name: "protobuf", Run: []string{"buf", "generate"}},
				{Name: "interface-footprint", Run: []string{"go", "tool", "devtool", "footprint", "--describe-cmd", "go run ./cmd/demo mcp --describe"}},
			}))
			Expect(c.Footprint).To(Equal(devtool.Budget{Total: 40000, PerTool: 4000, Instructions: 2000}))
		})

		It("generates into gen under the Go package prefix, from the proto module", func() {
			out := render(component("interfaces"), "buf.gen.yaml", gkf.Vars{"go_package_prefix": "example.test/demo/gen", "describe_cmd": "x", "proto_module_dir": "api/proto"})
			Expect(out).To(ContainSubstring("value: example.test/demo/gen\n"))
			Expect(out).To(ContainSubstring("- directory: api/proto\n"))
			for _, plugin := range []string{"protoc-gen-go", "protoc-gen-connect-go", "protoc-gen-surface"} {
				Expect(out).To(ContainSubstring(`["go", "tool", "` + plugin + `"]`))
			}
		})

		It("ships Workshop's surface protos unchanged", func() {
			for _, name := range []string{"options.proto", "error.proto"} {
				want, err := os.ReadFile(filepath.Join("..", "proto", "steading", "surface", "v1", name))
				Expect(err).NotTo(HaveOccurred())
				Expect(render(component("interfaces"), "third_party/steading/surface/v1/"+name, vars)).To(Equal(string(want)), name)
			}
		})

		It("refuses a describe command TOML would need escaped", func() {
			_, err := component("interfaces").Resolve(gkf.Vars{"go_package_prefix": "example.test/demo/gen", "describe_cmd": `sh -c "x"`})
			Expect(err).To(MatchError(ContainSubstring("describe_cmd")))
		})
	})

	It("makes the mise tasks executable one-line delegations to devtool", func() {
		tasks := component("tasks")
		for _, e := range tasks.Entries {
			if filepath.Dir(e.Path) != ".mise/tasks" {
				continue
			}
			Expect(e.FileMode()).To(Equal(os.FileMode(0o755)), e.Path)
			Expect(render(tasks, e.Path, nil)).To(ContainSubstring("exec go tool devtool " + filepath.Base(e.Path) + ` "$@"`))
		}
	})

	It("adopts into a repository without touching what the repository owns, and settles", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		own := []byte("# Demo\n\n## Project notes\n\nOur own notes.\n")
		Expect(os.WriteFile(filepath.Join(dir, "AGENTS.md"), own, 0o644)).To(Succeed())
		miseToml := []byte("[tools]\njq = \"1.7.1\"\n")
		Expect(os.WriteFile(filepath.Join(dir, "mise.toml"), miseToml, 0o644)).To(Succeed())

		var stdout, stderr bytes.Buffer
		run := func(args ...string) int {
			stdout.Reset()
			stderr.Reset()
			return gk.Run(context.Context(ctx), foundation.Steading(), append(args, "-C", dir, "-o", "json"), nil, &stdout, &stderr)
		}
		Expect(run("init", "--var", "project=demo", "--var", "go_package_prefix=example.test/demo/gen", "--var", "describe_cmd=go run ./cmd/demo --describe")).To(Equal(gk.ExitOK), stderr.String())

		after := []byte("\n## More notes\n\nAfter the section.\n")
		agents := filepath.Join(dir, "AGENTS.md")
		data, err := os.ReadFile(agents)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(agents, append(data, after...), 0o644)).To(Succeed())

		Expect(run("apply")).To(Equal(gk.ExitOK), stderr.String())
		Expect(stdout.String()).To(Equal(`{"changes":0}`+"\n"), "a second apply changes nothing")
		Expect(run("check")).To(Equal(gk.ExitOK), stdout.String())

		data, err = os.ReadFile(agents)
		Expect(err).NotTo(HaveOccurred())
		before, rest, found := bytes.Cut(data, []byte("<!-- gk:begin agents -->\n"))
		Expect(found).To(BeTrue())
		Expect(before).To(Equal(own))
		_, tail, found := bytes.Cut(rest, []byte("<!-- gk:end agents -->\n"))
		Expect(found).To(BeTrue())
		Expect(tail).To(Equal(after))

		Expect(os.ReadFile(filepath.Join(dir, "mise.toml"))).To(Equal(miseToml), "the tool pins go in .mise/config.toml")
	})
})
