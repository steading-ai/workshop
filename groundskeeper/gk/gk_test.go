package gk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
	"github.com/steading-ai/workshop/groundskeeper/foundation/foundationtest"
	"github.com/steading-ai/workshop/groundskeeper/gk"
	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

var acme = foundationtest.New("acme", "1.2.0").
	Component("editor").
	Managed(".editorconfig", "indent_size = {{.indent}}\n").
	Var(foundation.Var{Name: "indent", Default: "2"}).
	Component("agents").
	Requires("editor").
	Section("AGENTS.md", "lint", "Run the linter.\n").
	Component("extra").
	Scaffolded("EXTRA.md", "extra\n").
	Build()

type result struct {
	code           int
	stdout, stderr string
}

// lines returns stdout's JSON lines, decoded.
func (r result) lines() []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		Expect(json.Unmarshal([]byte(line), &m)).To(Succeed(), line)
		out = append(out, m)
	}
	return out
}

var _ = Describe("gk", Label("unit"), func() {
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })

	run := func(args ...string) result {
		var stdout, stderr bytes.Buffer
		full := append([]string{args[0], "-C", dir}, args[1:]...)
		code := gk.Run(context.Background(), acme, full, strings.NewReader(""), &stdout, &stderr)
		return result{code, stdout.String(), stderr.String()}
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		Expect(err).NotTo(HaveOccurred())
		return string(data)
	}

	Describe("init", func() {
		It("writes a manifest with every component and applies it", func() {
			r := run("init")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(r.lines()).To(HaveLen(3))
			m, err := manifest.Parse([]byte(read(manifest.FileName)))
			Expect(err).NotTo(HaveOccurred())
			Expect(m).To(Equal(manifest.Manifest{Foundation: "acme", Components: []string{"editor", "agents", "extra"}}))
			Expect(read(".editorconfig")).To(Equal("indent_size = 2\n"))
			Expect(read(manifest.LockFileName)).To(ContainSubstring("version = '1.2.0'"))
		})

		It("adopts the named components, the ones they require, and the vars given", func() {
			r := run("init", "--component", "agents", "--var", "indent=4")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			m, err := manifest.Parse([]byte(read(manifest.FileName)))
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Components).To(Equal([]string{"editor", "agents"}))
			Expect(m.Vars).To(Equal(map[string]string{"indent": "4"}))
			Expect(read(".editorconfig")).To(Equal("indent_size = 4\n"))
		})

		It("refuses when a manifest exists, naming it", func() {
			Expect(os.WriteFile(filepath.Join(dir, manifest.FileName), []byte("foundation = 'acme'\n"), 0o644)).To(Succeed())
			r := run("init")
			Expect(r.code).To(Equal(gk.ExitFindings))
			Expect(r.stderr).To(ContainSubstring(filepath.Join(dir, manifest.FileName)))
			Expect(read(manifest.FileName)).To(Equal("foundation = 'acme'\n"))
		})

		DescribeTable("refuses a bad selection without writing anything",
			func(args []string, message string) {
				r := run(append([]string{"init"}, args...)...)
				Expect(r.code).To(Equal(gk.ExitUsage))
				Expect(r.stderr).To(ContainSubstring(message))
				_, err := os.Stat(filepath.Join(dir, manifest.FileName))
				Expect(os.IsNotExist(err)).To(BeTrue())
			},
			Entry("an unknown component", []string{"--component", "nope"}, "has no component"),
			Entry("a malformed var", []string{"--var", "indent"}, "want name=value"),
		)

		It("refuses a missing required var with status 2, writing nothing", func() {
			strict := foundationtest.New("acme", "1.0.0").Component("strict").
				Managed(".level", "{{.level}}\n").Var(foundation.Var{Name: "level", Required: true}).Build()
			var stdout, stderr bytes.Buffer
			code := gk.Run(context.Background(), strict, []string{"init", "-C", dir}, nil, &stdout, &stderr)
			Expect(code).To(Equal(gk.ExitUsage))
			Expect(stderr.String()).To(ContainSubstring("level is required"))
			_, err := os.Stat(filepath.Join(dir, manifest.FileName))
			Expect(os.IsNotExist(err)).To(BeTrue())
		})

		Describe("missing a var only some components need", func() {
			var mixed foundation.Foundation
			BeforeEach(func() {
				mixed = foundationtest.New("acme", "1.0.0").
					Component("editor").
					Scaffolded(".editorconfig", "root = true\n").
					Component("api").
					Managed("api.txt", "{{.prefix}}\n").
					Var(foundation.Var{Name: "prefix", Required: true}).
					Component("docs").
					Requires("api").
					Scaffolded("DOCS.md", "docs\n").
					Component("agents").
					Section("AGENTS.md", "rules", "{{.project}}\n").
					Var(foundation.Var{Name: "project", Required: true}).
					Build()
			})
			initMixed := func(args ...string) (int, map[string]string) {
				var stdout, stderr bytes.Buffer
				code := gk.Run(context.Background(), mixed, append([]string{"init", "-C", dir}, args...), nil, &stdout, &stderr)
				var failure map[string]string
				Expect(json.Unmarshal(stderr.Bytes(), &failure)).To(Succeed(), stderr.String())
				return code, failure
			}

			It("refuses with a next step naming the vars and the components that need none", func() {
				code, failure := initMixed("--var", "project=it's mine")
				Expect(code).To(Equal(gk.ExitUsage))
				Expect(failure["error"]).To(ContainSubstring(`component "api": prefix is required`))
				Expect(failure["next_step"]).To(Equal(
					`give --var prefix=<value>, or adopt only the components that need none: gk init --component editor --component agents --var 'project=it'\''s mine'`))
				_, err := os.Stat(filepath.Join(dir, manifest.FileName))
				Expect(os.IsNotExist(err)).To(BeTrue())
			})

			It("succeeds with the command its next step suggests", func() {
				_, failure := initMixed("--var", "project=demo")
				args := strings.Fields(strings.SplitN(failure["next_step"], ": ", 2)[1])
				Expect(args[:2]).To(Equal([]string{"gk", "init"}))
				var stdout, stderr bytes.Buffer
				code := gk.Run(context.Background(), mixed, append([]string{"init", "-C", dir}, args[2:]...), nil, &stdout, &stderr)
				Expect(code).To(Equal(gk.ExitOK), stderr.String())
				m, err := manifest.Parse([]byte(read(manifest.FileName)))
				Expect(err).NotTo(HaveOccurred())
				Expect(m.Components).To(Equal([]string{"editor", "agents"}))
			})

			It("names only the vars when components were chosen", func() {
				code, failure := initMixed("--component", "docs", "--var", "project=demo")
				Expect(code).To(Equal(gk.ExitUsage))
				Expect(failure["next_step"]).To(Equal("give --var prefix=<value>"))
			})
		})
	})

	Describe("apply", func() {
		It("reports no changes after init, as text and as one JSON record", func() {
			Expect(run("init").code).To(Equal(gk.ExitOK))

			r := run("apply", "-o", "text")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(r.stdout).To(Equal("no changes\n"))

			r = run("apply", "-o", "json")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(r.stdout).To(Equal(`{"changes":0}` + "\n"))
		})

		It("refuses a conflict without --overwrite, and resolves it with", func() {
			Expect(run("init").code).To(Equal(gk.ExitOK))
			Expect(os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("indent_size = 8\n"), 0o644)).To(Succeed())

			r := run("apply")
			Expect(r.code).To(Equal(gk.ExitFindings))
			Expect(r.lines()).To(ConsistOf(HaveKeyWithValue("kind", "conflict")))
			var failure map[string]any
			Expect(json.Unmarshal([]byte(r.stderr), &failure)).To(Succeed())
			Expect(failure).To(HaveKeyWithValue("error", "1 conflicts; nothing written"))
			Expect(read(".editorconfig")).To(Equal("indent_size = 8\n"))

			r = run("apply", "--overwrite")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(read(".editorconfig")).To(Equal("indent_size = 2\n"))
		})

		It("refuses an unresolvable conflict even with --overwrite, with status 1", func() {
			Expect(os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("<!-- gk:begin lint -->\nhalf\n"), 0o644)).To(Succeed())
			r := run("init")
			Expect(r.code).To(Equal(gk.ExitFindings))
			Expect(r.stderr).To(ContainSubstring("fix the section markers by hand"))
			Expect(r.stderr).To(ContainSubstring("groundskeeper.toml was written"))

			r = run("apply", "--overwrite")
			Expect(r.code).To(Equal(gk.ExitFindings), r.stderr)
			Expect(r.lines()).To(ConsistOf(SatisfyAll(HaveKeyWithValue("kind", "conflict"), HaveKeyWithValue("path", "AGENTS.md"))))
			Expect(r.stderr).To(ContainSubstring("fix the section markers by hand"))
		})

		It("prints an overwritten conflict as the update it made", func() {
			Expect(run("init").code).To(Equal(gk.ExitOK))
			Expect(os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("indent_size = 8\n"), 0o644)).To(Succeed())
			r := run("apply", "--overwrite")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(r.lines()).To(ConsistOf(SatisfyAll(HaveKeyWithValue("kind", "update"), HaveKeyWithValue("path", ".editorconfig"))))
		})

		It("lists only the conflicts when it refuses, since nothing else was written", func() {
			Expect(os.WriteFile(filepath.Join(dir, manifest.FileName), manifest.Manifest{Foundation: "acme", Components: []string{"editor", "extra"}}.Marshal(), 0o644)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("mine\n"), 0o644)).To(Succeed())
			r := run("apply")
			Expect(r.code).To(Equal(gk.ExitFindings))
			Expect(r.lines()).To(ConsistOf(HaveKeyWithValue("kind", "conflict")))
			_, err := os.Stat(filepath.Join(dir, "EXTRA.md"))
			Expect(os.IsNotExist(err)).To(BeTrue())
		})

		It("refuses a symlink that leads outside the repository with status 1", func() {
			outside := filepath.Join(GinkgoT().TempDir(), "theirs")
			Expect(os.WriteFile(outside, []byte("theirs\n"), 0o644)).To(Succeed())
			Expect(os.Symlink(outside, filepath.Join(dir, ".editorconfig"))).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, manifest.FileName), manifest.Manifest{Foundation: "acme", Components: []string{"editor"}}.Marshal(), 0o644)).To(Succeed())
			r := run("apply", "--overwrite")
			Expect(r.code).To(Equal(gk.ExitFindings), r.stderr)
			Expect(r.stderr).To(ContainSubstring("remove the symlink"))
			Expect(os.ReadFile(outside)).To(Equal([]byte("theirs\n")))
		})

		It("writes nothing when init can't even plan, and says nothing was written", func() {
			Expect(os.Mkdir(filepath.Join(dir, ".editorconfig"), 0o755)).To(Succeed())
			r := run("init", "--component", "editor")
			Expect(r.code).To(Equal(gk.ExitInternal), r.stderr)
			Expect(r.stderr).NotTo(ContainSubstring("was written"))
			_, err := os.Stat(filepath.Join(dir, manifest.FileName))
			Expect(os.IsNotExist(err)).To(BeTrue())
		})

		It("says the manifest was written when init's apply fails on I/O", func() {
			// A directory where the lock goes fails the last write.
			Expect(os.Mkdir(filepath.Join(dir, manifest.LockFileName), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, manifest.LockFileName, "x"), nil, 0o644)).To(Succeed())
			r := run("init", "--component", "editor")
			Expect(r.code).To(Equal(gk.ExitInternal), r.stderr)
			Expect(r.stderr).To(ContainSubstring("groundskeeper.toml was written"))
		})

		It("reports a failed write as an internal error", func() {
			Expect(os.WriteFile(filepath.Join(dir, manifest.FileName), manifest.Manifest{Foundation: "acme", Components: []string{"editor"}}.Marshal(), 0o644)).To(Succeed())
			Expect(os.Chmod(dir, 0o555)).To(Succeed())
			DeferCleanup(os.Chmod, dir, os.FileMode(0o755))
			r := run("apply")
			Expect(r.code).To(Equal(gk.ExitInternal), r.stderr)
		})

		It("asks for init when there is no manifest", func() {
			r := run("apply")
			Expect(r.code).To(Equal(gk.ExitFindings))
			Expect(r.stderr).To(ContainSubstring(`"next_step":"run gk init"`))
		})
	})

	Describe("plan", func() {
		It("prints the actions apply would take, without taking them", func() {
			Expect(os.WriteFile(filepath.Join(dir, manifest.FileName), manifest.Manifest{Foundation: "acme", Components: []string{"editor"}}.Marshal(), 0o644)).To(Succeed())
			r := run("plan", "-o", "text")
			Expect(r.code).To(Equal(gk.ExitOK), r.stderr)
			Expect(r.stdout).To(Equal("create .editorconfig (managed, editor): absent\n"))
			_, err := os.Stat(filepath.Join(dir, ".editorconfig"))
			Expect(os.IsNotExist(err)).To(BeTrue())
		})
	})

	It("exits 1 from plan when the plan holds a conflict", func() {
		Expect(run("init").code).To(Equal(gk.ExitOK))
		Expect(os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("indent_size = 8\n"), 0o644)).To(Succeed())
		r := run("plan")
		Expect(r.code).To(Equal(gk.ExitFindings))
		Expect(r.lines()).To(ConsistOf(HaveKeyWithValue("kind", "conflict")))
	})

	Describe("check", func() {
		It("is clean after init", func() {
			Expect(run("init").code).To(Equal(gk.ExitOK))
			r := run("check")
			Expect(r.code).To(Equal(gk.ExitOK), r.stdout+r.stderr)
			Expect(r.stdout).To(BeEmpty())
		})

		It("reports an edited managed file as one gk/drift line and exits 1", func() {
			Expect(run("init").code).To(Equal(gk.ExitOK))
			Expect(os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("indent_size = 8\n"), 0o644)).To(Succeed())
			r := run("check")
			Expect(r.code).To(Equal(gk.ExitFindings))
			lines := r.lines()
			Expect(lines).To(HaveLen(1))
			Expect(lines[0]).To(HaveKeyWithValue("rule", "gk/drift"))
			Expect(lines[0]).To(HaveKeyWithValue("path", ".editorconfig"))
			Expect(lines[0]).To(HaveKey("line"))
			Expect(lines[0]).To(HaveKey("message"))
			Expect(lines[0]).To(HaveKey("next_step"))
		})
	})

	It("prints the foundation's and the engine's versions", func() {
		r := run("version")
		Expect(r.code).To(Equal(gk.ExitOK))
		Expect(r.lines()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("foundation", "acme"),
			HaveKeyWithValue("version", "1.2.0"),
			HaveKey("engine"),
		)))
	})

	DescribeTable("rejects bad usage with status 2 and one JSON object on stderr",
		func(args []string) {
			var stdout, stderr bytes.Buffer
			Expect(gk.Run(context.Background(), acme, args, nil, &stdout, &stderr)).To(Equal(gk.ExitUsage))
			Expect(stdout.String()).To(BeEmpty())
			Expect(strings.Count(stderr.String(), "\n")).To(Equal(1), stderr.String())
			var failure map[string]any
			Expect(json.Unmarshal(stderr.Bytes(), &failure)).To(Succeed(), stderr.String())
			Expect(failure).To(HaveKey("error"))
		},
		Entry("no command", []string{}),
		Entry("an unknown command", []string{"frobnicate"}),
		Entry("an unknown flag", []string{"plan", "--frob"}),
		Entry("a bad output format", []string{"plan", "-o", "yaml"}),
		Entry("a stray argument", []string{"plan", "extra"}),
		Entry("a directory that doesn't exist", []string{"plan", "-C", "/nonexistent/gk"}),
	)

	It("reports usage errors in the format of the last -o, as flag parsing does", func() {
		var stdout, stderr bytes.Buffer
		Expect(gk.Run(context.Background(), acme, []string{"plan", "-o", "json", "-o", "text", "--frob"}, nil, &stdout, &stderr)).To(Equal(gk.ExitUsage))
		Expect(stderr.String()).To(HavePrefix("gk: "))
	})

	It("reports usage errors as text when asked", func() {
		var stdout, stderr bytes.Buffer
		Expect(gk.Run(context.Background(), acme, []string{"plan", "-o", "text", "--frob"}, nil, &stdout, &stderr)).To(Equal(gk.ExitUsage))
		Expect(stderr.String()).To(HavePrefix("gk: gk plan: flag provided but not defined: -frob\n"))
	})

	It("prints help on stdout and exits 0", func() {
		var stdout, stderr bytes.Buffer
		Expect(gk.Run(context.Background(), acme, []string{"apply", "-h"}, nil, &stdout, &stderr)).To(Equal(gk.ExitOK))
		Expect(stdout.String()).To(ContainSubstring("-overwrite"))
		Expect(stderr.String()).To(BeEmpty())
	})
})
