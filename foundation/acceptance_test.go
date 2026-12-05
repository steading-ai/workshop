package foundation_test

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
)

// proxyDir is the file proxy Workshop releases publish to
// (docs/consuming.md).
func proxyDir() string {
	if d := os.Getenv("STEADING_GOPROXY_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "steading", "goproxy")
	}
	home, err := os.UserHomeDir()
	Expect(err).NotTo(HaveOccurred())
	return filepath.Join(home, ".cache", "steading", "goproxy")
}

// The acceptance spec of WR14: a disposable repository with its own
// mise.toml and AGENTS.md adopts the foundation with the built gk, gains a
// trivial Go module and an hk step of its own, and then passes gk check and
// hk check --all, with the tools mise installs. The module takes devtool
// from the latest Workshop release in the file proxy, so the rendered files
// are checked against released devtool, not this working tree's.
var _ = Describe("adopting the steading foundation", Ordered, Label("integration"), func() {
	var repo, gkBin string
	own := []byte("# Demo\n\n## Project notes\n\nOur own notes, which gk never touches.\n")
	after := []byte("\n## More notes\n\nText after the managed section.\n")
	miseToml := []byte("[env]\nDEMO = \"1\"\n\n[tools]\n")

	run := func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			// mise refuses an untrusted config; this one is the spec's own.
			"MISE_TRUSTED_CONFIG_PATHS="+repo,
			"GOPROXY=file://"+filepath.ToSlash(proxyDir())+",off",
			"GONOSUMDB=github.com/steading-ai/*",
			"GOFLAGS=",
			"GOWORK=off",
		)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		return out.String(), err
	}

	BeforeAll(func(ctx SpecContext) {
		list := filepath.Join(proxyDir(), "github.com", "steading-ai", "workshop", "@v", "list")
		_, err := os.Stat(list)
		Expect(err).NotTo(HaveOccurred(), "the spec needs a Workshop release in the file proxy: run go tool devtool release-local (docs/consuming.md)")

		gkBin = filepath.Join(GinkgoT().TempDir(), "gk")
		build := exec.CommandContext(ctx, "go", "build", "-o", gkBin, "./cmd/gk")
		out, err := build.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))

		repo = GinkgoT().TempDir()
		out2, err := run(ctx, "git", "init", "--quiet")
		Expect(err).NotTo(HaveOccurred(), out2)
		Expect(os.WriteFile(filepath.Join(repo, "AGENTS.md"), own, 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(repo, "mise.toml"), miseToml, 0o644)).To(Succeed())

		// Every component but interfaces and specs, whose devtool features
		// and Go package this release may predate; the interfaces spec
		// adopts every component from the working tree.
		out2, err = run(ctx, gkBin, "init", "--var", "project=demo", "-o", "text",
			"--component", "editor", "--component", "tools", "--component", "tasks", "--component", "checks", "--component", "lint", "--component", "agents")
		Expect(err).NotTo(HaveOccurred(), out2)

		agents := filepath.Join(repo, "AGENTS.md")
		data, err := os.ReadFile(agents)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(agents, append(data, after...), 0o644)).To(Succeed())
		steps := filepath.Join(repo, "hk.steps.pkl")
		data, err = os.ReadFile(steps)
		Expect(err).NotTo(HaveOccurred())
		data = bytes.Replace(data, []byte("steps: Mapping<String, Config.Step | Config.Group> = new {}"),
			[]byte("steps: Mapping<String, Config.Step | Config.Group> = new {\n    [\"repo-step\"] { check = \"echo repo-step\" }\n}"), 1)
		Expect(os.WriteFile(steps, data, 0o644)).To(Succeed())

		Expect(os.WriteFile(filepath.Join(repo, "main.go"), []byte("// Command demo does nothing.\npackage main\n\nfunc main() {}\n"), 0o644)).To(Succeed())
		for _, args := range [][]string{
			{"x", "--", "go", "mod", "init", "example.test/demo"},
			{"x", "--", "go", "get", "-tool", "github.com/steading-ai/workshop/cmd/devtool@latest"},
		} {
			out2, err = run(ctx, "mise", args...)
			Expect(err).NotTo(HaveOccurred(), out2)
		}
	}, NodeTimeout(10*60e9))

	It("passes gk check", func(ctx SpecContext) {
		out, err := run(ctx, gkBin, "check", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), out)
	})

	It("passes hk check --all", func(ctx SpecContext) {
		out, err := run(ctx, "mise", "x", "--", "hk", "check", "--all")
		Expect(err).NotTo(HaveOccurred(), out)
		for _, step := range []string{"golangci-lint", "go-vet", "rumdl", "check-generated", "repo-step"} {
			Expect(out).To(ContainSubstring("✔ "+step), "hk ran %s", step)
		}
	}, NodeTimeout(10*60e9))

	It("installs the foundation's tools from its lock, with none pinned in mise.toml", func(ctx SpecContext) {
		out, err := run(ctx, "env", "MISE_LOCKED=1", "mise", "install", "--dry-run")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).NotTo(ContainSubstring("is not in the lockfile"))
	}, NodeTimeout(5*60e9))

	It("runs the pre-commit unit specs after the repository's own steps", func(ctx SpecContext) {
		out, err := run(ctx, "mise", "x", "--", "hk", "run", "pre-commit", "--plan", "--json", "--all")
		Expect(err).NotTo(HaveOccurred(), out)
		// hk prints progress before the plan's JSON.
		var plan struct {
			Steps []struct {
				Name      string   `json:"name"`
				DependsOn []string `json:"dependsOn"`
			} `json:"steps"`
		}
		start := strings.Index(out, "{")
		Expect(start).NotTo(BeNumerically("<", 0), out)
		Expect(json.Unmarshal([]byte(out[start:]), &plan)).To(Succeed(), out)
		var depends []string
		for _, step := range plan.Steps {
			if step.Name == "test-unit" {
				depends = step.DependsOn
			}
		}
		Expect(depends).To(ContainElements("golangci-lint", "check-generated", "repo-step"))
	}, NodeTimeout(5*60e9))

	It("reports no changes on a second gk apply, in either output", func(ctx SpecContext) {
		out, err := run(ctx, gkBin, "apply", "-o", "json")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(strings.TrimSpace(out)).To(Equal(`{"changes":0}`))
		out, err = run(ctx, gkBin, "apply", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(strings.TrimSpace(out)).To(Equal("no changes"))
	})

	It("leaves the repository's own text byte-identical", func() {
		data, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
		Expect(err).NotTo(HaveOccurred())
		before, rest, found := bytes.Cut(data, []byte("<!-- gk:begin agents -->\n"))
		Expect(found).To(BeTrue())
		Expect(before).To(Equal(own))
		_, tail, found := bytes.Cut(rest, []byte("<!-- gk:end agents -->\n"))
		Expect(found).To(BeTrue())
		Expect(tail).To(Equal(after))

		Expect(os.ReadFile(filepath.Join(repo, "mise.toml"))).To(Equal(miseToml))
	})
})
