package foundation_test

import (
	"bytes"
	"context"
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

// The acceptance spec of WR14: a disposable repository adopts the
// foundation with the built gk, gains a trivial Go module that takes
// devtool from Workshop's latest release in the file proxy, and then
// passes gk check and hk check --all, with the tools mise installs.
var _ = Describe("adopting the steading foundation", Ordered, Label("integration"), func() {
	var repo, gkBin string
	own := []byte("# Demo\n\n## Project notes\n\nOur own notes, which gk never touches.\n")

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
		gkBin = filepath.Join(GinkgoT().TempDir(), "gk")
		build := exec.CommandContext(ctx, "go", "build", "-o", gkBin, "./cmd/gk")
		out, err := build.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))

		repo = GinkgoT().TempDir()
		out2, err := run(ctx, "git", "init", "--quiet")
		Expect(err).NotTo(HaveOccurred(), out2)
		Expect(os.WriteFile(filepath.Join(repo, "AGENTS.md"), own, 0o644)).To(Succeed())

		out2, err = run(ctx, gkBin, "init", "--var", "project=demo", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), out2)

		Expect(os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)).To(Succeed())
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
		for _, step := range []string{"golangci-lint", "go-vet", "rumdl", "check-generated"} {
			Expect(out).To(ContainSubstring("✔ "+step), "hk ran %s", step)
		}
	}, NodeTimeout(10*60e9))

	It("reports no changes on a second gk apply, in either output", func(ctx SpecContext) {
		out, err := run(ctx, gkBin, "apply", "-o", "json")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(strings.TrimSpace(out)).To(BeEmpty())
		out, err = run(ctx, gkBin, "apply", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(strings.TrimSpace(out)).To(Equal("no changes"))
	})

	It("leaves the repository's own AGENTS.md section byte-identical", func() {
		data, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
		Expect(err).NotTo(HaveOccurred())
		before, _, found := bytes.Cut(data, []byte("<!-- gk:begin agents -->"))
		Expect(found).To(BeTrue())
		Expect(before).To(Equal(own))
	})
})
