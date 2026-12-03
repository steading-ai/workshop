package devtool_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/internal/devtool"
	"github.com/steading-ai/workshop/internal/testdata/example/fake"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/mcpserver"
	"github.com/steading-ai/workshop/surface/surfacemcp"
)

// exampleDescribe is the example service's describe output, as
// `<bin> mcp --describe` prints it.
func exampleDescribe() []byte {
	GinkgoHelper()
	tools, err := surfacemcp.Tools(examplev1.ThingServiceSurface, (&fake.Service{}).Client())
	Expect(err).NotTo(HaveOccurred())
	s, err := mcpserver.New(mcpserver.Config{
		Name:         "example",
		Version:      "v0.0.0",
		Instructions: examplev1.ThingServiceSurface.MCPInstructions,
		Tools:        tools,
	})
	Expect(err).NotTo(HaveOccurred())
	return s.Describe()
}

// describeCmd writes describe to a file under dir and returns a command
// that prints it.
func describeCmd(dir string, describe []byte) string {
	GinkgoHelper()
	p := filepath.Join(dir, "describe.json")
	Expect(os.WriteFile(p, describe, 0o644)).To(Succeed())
	return "cat '" + p + "'"
}

func footprint(root string, b devtool.Budget, opts devtool.FootprintOptions) (string, error) {
	var stdout, stderr bytes.Buffer
	err := devtool.RunFootprint(context.Background(), root, b, opts, &stdout, &stderr)
	return stdout.String(), err
}

var _ = Describe("footprint", Label("unit"), func() {
	var root string
	BeforeEach(func() { root = GinkgoT().TempDir() })

	It("measures each tool's name, description and schemas as the server sends them", func() {
		describe := exampleDescribe()
		fp, err := devtool.Measure(describe)
		Expect(err).NotTo(HaveOccurred())

		var d struct {
			Tools []map[string]json.RawMessage `json:"tools"`
		}
		Expect(json.Unmarshal(describe, &d)).To(Succeed())
		Expect(fp.Tools).To(HaveLen(len(d.Tools)))
		Expect(fp.Inventory.Tools).To(Equal(len(d.Tools)))
		sum := 0
		for _, raw := range d.Tools {
			var name string
			Expect(json.Unmarshal(raw["name"], &name)).To(Succeed())
			var t devtool.ToolBytes
			for _, x := range fp.Tools {
				if x.Name == name {
					t = x
				}
			}
			Expect(t.NameBytes).To(Equal(len(raw["name"])), name)
			Expect(t.DescriptionBytes).To(Equal(len(raw["description"])), name)
			Expect(t.InputSchemaBytes).To(Equal(len(raw["inputSchema"])), name)
			Expect(t.ModelVisibleBytes).To(Equal(t.NameBytes + t.DescriptionBytes + t.InputSchemaBytes))
			sum += t.ModelVisibleBytes
		}
		Expect(fp.Inventory.ModelVisibleBytes).To(Equal(sum))
		Expect(fp.Inventory.InstructionBytes).To(BeNumerically(">", 0))
		Expect(fp.Inventory.MaxSchemaDepth).To(BeNumerically(">=", 2))
	})

	It("measures compact bytes, not characters, and counts depth, $defs and repeated sentences", func() {
		fp, err := devtool.Measure([]byte(`{
		  "tools": [
		    {"name": "b_tool", "description": "Gets a thing.  Café costs bytes.",
		     "inputSchema": {"type": "object", "properties": {"x": {"type": "object", "properties": {"y": {"type": "string"}}}}},
		     "outputSchema": {"$defs": {"A": {}, "B": {}}}},
		    {"name": "a_tool", "description": "Café costs bytes. Another.",
		     "inputSchema": {"type": "object", "$defs": {"C": {"type": "string"}}}}
		  ],
		  "instructions": ""
		}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(fp.Tools[0].Name).To(Equal("a_tool"))
		b := fp.Tools[1]
		Expect(b.DescriptionBytes).To(Equal(len(`"Gets a thing.  Café costs bytes."`)))
		Expect(b.DescriptionBytes).To(Equal(35), "34 characters, é being two bytes")
		Expect(b.InputSchemaBytes).To(Equal(len(`{"type":"object","properties":{"x":{"type":"object","properties":{"y":{"type":"string"}}}}}`)))
		Expect(fp.Inventory.MaxSchemaDepth).To(Equal(3))
		Expect(fp.Inventory.Defs).To(Equal(3))
		Expect(fp.Inventory.DuplicatedSentenceBytes).To(Equal(len("Café costs bytes.")))
		Expect(fp.Inventory.InstructionBytes).To(Equal(0))
	})

	It("writes the same file byte for byte on the same input", func() {
		cmd := describeCmd(root, exampleDescribe())
		_, err := footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: cmd, Out: "one.json"})
		Expect(err).NotTo(HaveOccurred())
		_, err = footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: cmd, Out: "two.json"})
		Expect(err).NotTo(HaveOccurred())
		one, err := os.ReadFile(filepath.Join(root, "one.json"))
		Expect(err).NotTo(HaveOccurred())
		two, err := os.ReadFile(filepath.Join(root, "two.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(one).To(Equal(two))
		Expect(strings.HasSuffix(string(one), "}\n")).To(BeTrue())
	})

	It("fails over the per-tool budget after writing, naming the tool, its bytes and the limit", func() {
		cmd := describeCmd(root, exampleDescribe())
		_, err := footprint(root, devtool.Budget{PerTool: 10}, devtool.FootprintOptions{DescribeCmd: cmd})
		Expect(err).To(HaveOccurred())
		fp, merr := devtool.Measure(exampleDescribe())
		Expect(merr).NotTo(HaveOccurred())
		t := fp.Tools[0]
		Expect(err.Error()).To(ContainSubstring("tool " + t.Name + " is " + itoa(t.ModelVisibleBytes) + " bytes, over the per_tool budget of 10"))
		Expect(filepath.Join(root, devtool.FootprintFile)).To(BeAnExistingFile())
	})

	It("lets an override lift one tool's limit, and checks the total and the instructions", func() {
		fp, err := devtool.Measure(exampleDescribe())
		Expect(err).NotTo(HaveOccurred())
		var overrides []string
		for _, t := range fp.Tools {
			overrides = append(overrides, t.Name+"=100000")
		}
		Expect(fp.OverBudget(devtool.Budget{PerTool: 10, Overrides: overrides})).To(BeEmpty())
		over := fp.OverBudget(devtool.Budget{PerTool: 10, Overrides: overrides[:1]})
		Expect(over).To(HaveLen(len(fp.Tools) - 1))
		Expect(fp.OverBudget(devtool.Budget{Total: 10, Instructions: 1})).To(ConsistOf(
			"the tools together are "+itoa(fp.Inventory.ModelVisibleBytes)+" bytes, over the total budget of 10",
			"the instructions are "+itoa(fp.Inventory.InstructionBytes)+" bytes, over the instructions budget of 1",
		))
		Expect(fp.OverBudget(devtool.Budget{PerTool: 1, Overrides: []string{fp.Tools[0].Name + "=5"}})[0]).
			To(ContainSubstring("over the override " + fp.Tools[0].Name + "=5 budget of 5"))
	})

	It("prints per-tool deltas against an earlier footprint", func() {
		describe := exampleDescribe()
		cmd := describeCmd(root, describe)
		_, err := footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: cmd, Out: "before.json"})
		Expect(err).NotTo(HaveOccurred())

		var d map[string]any
		Expect(json.Unmarshal(describe, &d)).To(Succeed())
		tools := d["tools"].([]any)
		first := tools[0].(map[string]any)
		gone := tools[1].(map[string]any)["name"].(string)
		first["description"] = first["description"].(string) + " More."
		d["tools"] = append([]any{first}, tools[2:]...)
		changed, err := json.Marshal(d)
		Expect(err).NotTo(HaveOccurred())

		out, err := footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: describeCmd(root, changed), Diff: "before.json"})
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchRegexp(`(?m)^\s*` + first["name"].(string) + `\s+\d+\s+\d+\s+\+6\s*$`))
		Expect(out).To(MatchRegexp(`(?m)^\s*` + gone + `\s+\d+\s+gone\s+-\d+\s*$`))
		Expect(out).To(MatchRegexp(`(?m)^\s*total\s+\d+\s+\d+\s+-\d+\s*$`))
	})

	It("refuses a --diff file that isn't a footprint", func() {
		Expect(os.WriteFile(filepath.Join(root, "empty.json"), []byte("{}"), 0o644)).To(Succeed())
		_, err := footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: describeCmd(root, exampleDescribe()), Diff: "empty.json"})
		Expect(err).To(MatchError("--diff empty.json isn't a footprint file: it has no tools"))
	})

	It("reports an override naming no tool, so a renamed tool's override doesn't linger", func() {
		fp, err := devtool.Measure(exampleDescribe())
		Expect(err).NotTo(HaveOccurred())
		Expect(fp.OverBudget(devtool.Budget{Overrides: []string{"renamed_thing=100"}})).To(ConsistOf(
			"the override renamed_thing=100 names no tool of the interface; remove it or rename it with its tool"))
	})

	It("runs as a generator, so check-generated catches a stale footprint file", func() {
		bin := filepath.Join(GinkgoT().TempDir(), "devtool")
		out, err := exec.Command("go", "build", "-o", bin, "github.com/steading-ai/workshop/cmd/devtool").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		Expect(exec.Command("git", "init", "-q", root).Run()).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, "describe.json"), exampleDescribe(), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, devtool.ConfigFile), []byte(
			"[[generator]]\nname = \"interface-footprint\"\nrun = [\""+bin+"\", \"footprint\", \"--describe-cmd\", \"cat describe.json\"]\n"), 0o644)).To(Succeed())
		c, err := devtool.LoadConfig(root)
		Expect(err).NotTo(HaveOccurred())

		var log bytes.Buffer
		Expect(devtool.Generate(context.Background(), root, c, &log)).To(Succeed(), log.String())
		Expect(devtool.CheckGenerated(context.Background(), root, c, &log)).To(Succeed(), log.String())

		Expect(os.WriteFile(filepath.Join(root, "describe.json"), []byte(`{"tools":[],"instructions":""}`), 0o644)).To(Succeed())
		err = devtool.CheckGenerated(context.Background(), root, c, &log)
		Expect(err).To(MatchError(devtool.ErrStale), log.String())
		Expect(err).To(MatchError(ContainSubstring(devtool.FootprintFile)))
	})

	It("refuses a describe output that isn't one", func() {
		_, err := footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: "echo nope"})
		Expect(err).To(MatchError(ContainSubstring(`--describe-cmd "echo nope": the describe output isn't`)))
		_, err = footprint(root, devtool.Budget{}, devtool.FootprintOptions{DescribeCmd: "exit 3"})
		Expect(err).To(MatchError(ContainSubstring("exit status 3")))
	})

	Describe("the [footprint] table", func() {
		It("reads the budgets", func() {
			c, err := devtool.ParseConfig([]byte("[footprint]\ntotal = 40000\nper_tool = 4000\noverrides = [\"create_thing=6000\"]\ninstructions = 2000\n"))
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Footprint).To(Equal(devtool.Budget{Total: 40000, PerTool: 4000, Overrides: []string{"create_thing=6000"}, Instructions: 2000}))
			limit, which := c.Footprint.ToolLimit("create_thing")
			Expect(limit).To(Equal(6000))
			Expect(which).To(Equal("override create_thing=6000"))
		})

		DescribeTable("refuses a bad budget",
			func(toml, want string) {
				_, err := devtool.ParseConfig([]byte("[footprint]\n" + toml + "\n"))
				Expect(err).To(MatchError(ContainSubstring(want)))
			},
			Entry("negative", "per_tool = -1", "footprint.per_tool is -1"),
			Entry("an override without bytes", `overrides = ["create_thing"]`, `override "create_thing" isn't tool=bytes`),
			Entry("an override twice", `overrides = ["a=1", "a=2"]`, "overrides a twice"),
			Entry("an unknown key", "per_tol = 1", `unknown key "footprint.per_tol"`),
		)
	})
})

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
