package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"buf.build/go/bufplugin/check"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The fixtures are testdata/<rule ID in lower case>/{pass,fail}/*.proto.
// Each is linted as its own module with only the API category enabled,
// beside a copy of the repository's proto/ for the surface options.

var plugin string

// ruleHeading is a section of docs/api-lint.md that documents a rule: a
// heading that is a rule ID.
var ruleHeading = regexp.MustCompile(`(?m)^## ([A-Z][A-Z0-9_]+)$`)

var _ = BeforeSuite(func() {
	plugin = filepath.Join(GinkgoT().TempDir(), "buf-plugin-conventions")
	out, err := exec.Command("go", "build", "-o", plugin, ".").CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(out))
	_, err = exec.LookPath("buf")
	Expect(err).NotTo(HaveOccurred(), "buf runs the plugin; run the specs under mise, which installs it")
})

// lint runs buf lint on a fixture directory and returns each annotation's
// rule ID.
func lint(fixture string) []string {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	Expect(os.CopyFS(filepath.Join(dir, "fixture"), os.DirFS(fixture))).To(Succeed())
	Expect(os.CopyFS(filepath.Join(dir, "proto"), os.DirFS(filepath.Join("..", "..", "proto")))).To(Succeed())
	config := "version: v2\nmodules:\n  - path: fixture\n    lint:\n      use: [" + Category + "]\n  - path: proto\nplugins:\n  - plugin: " + plugin + "\n"
	Expect(os.WriteFile(filepath.Join(dir, "buf.yaml"), []byte(config), 0o644)).To(Succeed())
	cmd := exec.Command("buf", "lint", "fixture", "--error-format", "json")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		Expect(ok && exit.ExitCode() == 100).To(BeTrue(), "buf lint failed to run: %v\n%s", err, stderr.String())
	}
	var rules []string
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		var a struct{ Type, Message string }
		Expect(json.Unmarshal(sc.Bytes(), &a)).To(Succeed(), sc.Text())
		GinkgoWriter.Printf("%s: %s\n", a.Type, a.Message)
		rules = append(rules, a.Type)
	}
	return rules
}

func ruleIDs() []string {
	var ids []string
	for _, r := range Spec.Rules {
		ids = append(ids, r.ID)
	}
	return ids
}

var _ = Describe("The plugin", Label("unit"), func() {
	It("is a valid check spec, with every rule in the API category", func() {
		Expect(check.ValidateSpec(Spec)).To(Succeed())
		for _, r := range Spec.Rules {
			Expect(r.CategoryIDs).To(Equal([]string{Category}), r.ID)
		}
	})

	It("has a passing and a failing fixture for every rule, and none for a rule it lacks", func() {
		entries, err := os.ReadDir("testdata")
		Expect(err).NotTo(HaveOccurred())
		var dirs []string
		for _, e := range entries {
			dirs = append(dirs, strings.ToUpper(e.Name()))
		}
		Expect(dirs).To(ConsistOf(ruleIDs()))
	})

	for _, r := range Spec.Rules {
		dir := filepath.Join("testdata", strings.ToLower(r.ID))
		It("passes "+r.ID+"'s passing fixture", func() {
			Expect(lint(filepath.Join(dir, "pass"))).To(BeEmpty())
		})
		It("reports only "+r.ID+" on its failing fixture", func() {
			got := lint(filepath.Join(dir, "fail"))
			Expect(got).NotTo(BeEmpty())
			slices.Sort(got)
			Expect(slices.Compact(got)).To(Equal([]string{r.ID}))
		})
	}
})

var _ = Describe("docs/api-lint.md", Label("unit"), func() {
	var doc string
	BeforeEach(func() {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", "api-lint.md"))
		Expect(err).NotTo(HaveOccurred())
		doc = string(b)
	})

	It("has a section for every rule, and none for a rule the plugin lacks", func() {
		var documented []string
		for _, m := range ruleHeading.FindAllStringSubmatch(doc, -1) {
			documented = append(documented, m[1])
		}
		Expect(documented).To(ConsistOf(ruleIDs()))
	})

	It("gives every rule a passing and a failing example", func() {
		for _, id := range ruleIDs() {
			start := strings.Index(doc, "\n## "+id+"\n")
			Expect(start).To(BeNumerically(">=", 0), id)
			section := doc[start+1:]
			if end := strings.Index(section[1:], "\n## "); end >= 0 {
				section = section[:end+1]
			}
			Expect(section).To(ContainSubstring("Passing:\n\n```proto"), id)
			Expect(section).To(ContainSubstring("Failing:\n\n```proto"), id)
		}
	})
})
