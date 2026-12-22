package devtool_test

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
)

// The repository devtool releases in these specs: a module whose root
// constants live in version.go, as Workshop's do.
const (
	modulePath  = "example.test/mod"
	versionFile = `package mod

const (
	major = 0
	minor = 0
	patch = 0
)
`
)

var _ = Describe("devtool against a git repository", Label("integration"), Ordered, func() {
	var bin string
	BeforeAll(func() {
		var err error
		bin, err = gexec.Build("github.com/steading-ai/workshop/cmd/devtool")
		Expect(err).NotTo(HaveOccurred())
	})

	var dir, proxyDir string

	// isolated keeps git and go away from the user's configuration, hooks
	// and module cache.
	isolated := func(extra ...string) []string {
		home := GinkgoT().TempDir()
		// With telemetry on, go leaves a process behind that writes to
		// home while the spec's cleanup deletes it.
		telemetry := filepath.Join(home, ".config", "go", "telemetry")
		Expect(os.MkdirAll(telemetry, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(telemetry, "mode"), []byte("off\n"), 0o644)).To(Succeed())
		var cache []string
		if c := os.Getenv("GOCACHE"); c != "" {
			cache = []string{"GOCACHE=" + c}
		}
		return append(append([]string{
			"HOME=" + home,
			"PATH=" + os.Getenv("PATH"),
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Spec", "GIT_AUTHOR_EMAIL=spec@example.test",
			"GIT_COMMITTER_NAME=Spec", "GIT_COMMITTER_EMAIL=spec@example.test",
			"GOTOOLCHAIN=local",
			"GOFLAGS=",
			"GOWORK=off",
			"GOMODCACHE=" + filepath.Join(home, "gomodcache"),
			"GOPATH=" + filepath.Join(home, "gopath"),
		}, cache...), extra...)
	}
	run := func(cwd string, env []string, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = cwd
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	gitIn := func(args ...string) string {
		out, err := run(dir, isolated(), "git", args...)
		Expect(err).NotTo(HaveOccurred(), out)
		return strings.TrimSpace(out)
	}
	devtool := func(args ...string) (string, error) {
		return run(dir, isolated("STEADING_GOPROXY_DIR="+proxyDir), bin, args...)
	}
	write := func(name, content string) {
		Expect(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)).To(Succeed())
	}
	// prepare lands the next version's constants on the current branch.
	prepare := func(args ...string) {
		out, err := devtool(append([]string{"prepare-release"}, args...)...)
		Expect(err).NotTo(HaveOccurred(), out)
		gitIn("commit", "--quiet", "-am", "chore(release): next version")
	}
	tags := func() []string { return strings.Fields(gitIn("tag", "--list")) }

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		proxyDir = GinkgoT().TempDir()
		gitIn("init", "--quiet", "--initial-branch=main")
		write("go.mod", "module "+modulePath+"\n\ngo 1.27\n")
		write("version.go", versionFile)
		write("devtool.toml", "")
		gitIn("add", ".")
		gitIn("commit", "--quiet", "-m", "initial")
	})

	// resolve asks a scratch module's go command for the module at v,
	// through the file proxy alone.
	resolve := func(v string) (string, error) {
		scratch := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(scratch, "go.mod"), []byte("module scratch\n\ngo 1.27\n"), 0o644)).To(Succeed())
		return run(scratch, isolated("GOPROXY=file://"+proxyDir, "GONOSUMDB=example.test"), "go", "list", "-m", "-json", modulePath+"@"+v)
	}

	It("releases the next minor version, publishes it from the tag, and a scratch module resolves it", func() {
		prepare()
		head := gitIn("rev-parse", "HEAD")
		out, err := devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("released v0.1.0"))

		Expect(tags()).To(Equal([]string{"v0.1.0"}))
		Expect(gitIn("cat-file", "-t", "v0.1.0")).To(Equal("tag"), "an annotated tag")
		Expect(gitIn("rev-parse", "HEAD")).To(Equal(head), "no commit of its own")
		Expect(gitIn("rev-parse", "v0.1.0^{commit}")).To(Equal(head))
		Expect(gitIn("show", "v0.1.0:version.go")).To(ContainSubstring("minor = 1"))

		at := filepath.Join(proxyDir, "example.test", "mod", "@v")
		for _, f := range []string{"v0.1.0.info", "v0.1.0.mod", "v0.1.0.zip"} {
			Expect(filepath.Join(at, f)).To(BeARegularFile())
		}
		Expect(os.ReadFile(filepath.Join(at, "list"))).To(Equal([]byte("v0.1.0\n")))

		resolved, err := resolve("v0.1.0")
		Expect(err).NotTo(HaveOccurred(), resolved)
		Expect(resolved).To(ContainSubstring(`"Version": "v0.1.0"`))
	})

	It("publishes what the tag names, not the working tree", func() {
		prepare()
		write("untracked.go", "package mod\n")
		out, err := devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		z, err := zip.OpenReader(filepath.Join(proxyDir, "example.test", "mod", "@v", "v0.1.0.zip"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(z.Close)
		var names []string
		for _, f := range z.File {
			names = append(names, f.Name)
		}
		Expect(names).To(ContainElement("example.test/mod@v0.1.0/version.go"))
		Expect(names).NotTo(ContainElement(ContainSubstring("untracked.go")))
	})

	It("releases twice with increasing versions, both listed", func() {
		prepare()
		out, err := devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		prepare("--patch")
		out, err = devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("released v0.1.1"))
		prepare()
		out, err = devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("released v0.2.0"))

		Expect(os.ReadFile(filepath.Join(proxyDir, "example.test", "mod", "@v", "list"))).To(Equal([]byte("v0.1.0\nv0.1.1\nv0.2.0\n")))
		resolved, err := resolve("latest")
		Expect(err).NotTo(HaveOccurred(), resolved)
		Expect(resolved).To(ContainSubstring(`"Version": "v0.2.0"`))
	})

	It("releases above the highest tag, as in the work order's scenario", func() {
		gitIn("tag", "-a", "v0.2.0", "-m", "v0.2.0")
		prepare()
		out, err := devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("released v0.3.0"))
		Expect(gitIn("show", "v0.3.0:version.go")).To(ContainSubstring("minor = 3"))
	})

	DescribeTable("refuses, naming the reason and creating no tag",
		func(setup func(), reason string) {
			setup()
			before := tags()
			head := gitIn("rev-parse", "HEAD")
			out, err := devtool("release-local")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring(reason))
			Expect(tags()).To(Equal(before))
			Expect(gitIn("rev-parse", "HEAD")).To(Equal(head))
		},
		Entry("a dirty tree", func() { write("version.go", versionFile+"// edited\n") }, "uncommitted changes"),
		Entry("staged changes", func() {
			write("new.go", "package mod\n")
			gitIn("add", "new.go")
		}, "uncommitted changes"),
		Entry("another branch", func() { gitIn("switch", "--quiet", "-c", "feature") }, "HEAD is feature, not main"),
		Entry("a detached HEAD", func() { gitIn("switch", "--quiet", "--detach") }, "HEAD is a detached HEAD, not main"),
		Entry("a tag that already exists off main", func() {
			// v0.1.0 was cut from a branch main never merged, so main
			// still takes it for the next version.
			prepare()
			gitIn("switch", "--quiet", "-c", "elsewhere")
			write("other.go", "package mod\n")
			gitIn("add", "other.go")
			gitIn("commit", "--quiet", "-m", "elsewhere")
			gitIn("tag", "-a", "v0.1.0", "-m", "v0.1.0")
			gitIn("switch", "--quiet", "main")
		}, "tag v0.1.0 already exists"),
		Entry("constants that say no next version", func() {}, "version.go says v0.0.0, but the next release is v0.1.0 or v0.0.1"),
		Entry("a version already released", func() {
			prepare()
			gitIn("tag", "-a", "v0.1.0", "-m", "v0.1.0")
		}, "version.go says v0.1.0, but the next release is v0.2.0 or v0.1.1"),
		Entry("a commit origin's main lacks", func() {
			gitIn("update-ref", "refs/remotes/origin/main", "HEAD")
			prepare()
		}, "main has 1 commits that origin/main does not"),
	)

	It("releases a main that is on origin", func() {
		prepare()
		gitIn("update-ref", "refs/remotes/origin/main", "HEAD")
		out, err := devtool("release-local")
		Expect(err).NotTo(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("released v0.1.0"))
	})

	Describe("prepare-release", func() {
		It("writes the constants on any branch, and commits and tags nothing", func() {
			gitIn("switch", "--quiet", "-c", "feature")
			head := gitIn("rev-parse", "HEAD")
			out, err := devtool("prepare-release")
			Expect(err).NotTo(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("version.go says v0.1.0"))
			Expect(gitIn("rev-parse", "HEAD")).To(Equal(head))
			Expect(tags()).To(BeEmpty())
			Expect(gitIn("diff", "--name-only")).To(Equal("version.go"))
		})

		It("refuses a dirty tree", func() {
			write("go.mod", "module "+modulePath+"\n\ngo 1.27\n\n// edited\n")
			out, err := devtool("prepare-release")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring("uncommitted changes"))
		})
	})

	It("refuses before tagging when the proxy already has the version", func() {
		at := filepath.Join(proxyDir, "example.test", "mod", "@v")
		Expect(os.MkdirAll(at, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(at, "v0.1.0.zip"), []byte("elsewhere"), 0o644)).To(Succeed())
		prepare()
		head := gitIn("rev-parse", "HEAD")
		out, err := devtool("release-local")
		Expect(err).To(HaveOccurred())
		Expect(out).To(ContainSubstring("v0.1.0 is already published"))
		Expect(tags()).To(BeEmpty())
		Expect(gitIn("rev-parse", "HEAD")).To(Equal(head))
		Expect(gitIn("status", "--porcelain")).To(BeEmpty())
	})

	It("leaves an existing tag where it was", func() {
		prepare()
		gitIn("switch", "--quiet", "-c", "elsewhere")
		write("other.go", "package mod\n")
		gitIn("add", "other.go")
		gitIn("commit", "--quiet", "-m", "elsewhere")
		gitIn("tag", "-a", "v0.1.0", "-m", "v0.1.0")
		target := gitIn("rev-parse", "v0.1.0^{commit}")
		gitIn("switch", "--quiet", "main")
		_, err := devtool("release-local")
		Expect(err).To(HaveOccurred())
		Expect(gitIn("rev-parse", "v0.1.0^{commit}")).To(Equal(target))
	})

	Describe("check-generated", func() {
		BeforeEach(func() {
			write("devtool.toml", "[[generator]]\nname = \"stamp\"\nrun = [\"sh\", \"-c\", \"printf 'package mod\\\\n' > gen.go\"]\n")
		})

		It("passes when the generated files are current", func() {
			write("gen.go", "package mod\n")
			out, err := devtool("check-generated")
			Expect(err).NotTo(HaveOccurred(), out)
		})

		It("fails naming a stale file, and leaves the tree alone", func() {
			write("gen.go", "package stale\n")
			out, err := devtool("check-generated")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring("generated code is stale: gen.go"))
			Expect(os.ReadFile(filepath.Join(dir, "gen.go"))).To(Equal([]byte("package stale\n")))
		})

		It("fails naming a file generate would add", func() {
			out, err := devtool("check-generated")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring("generated code is stale: gen.go"))
		})

		It("ignores output in paths git ignores", func() {
			write("gen.go", "package mod\n")
			write(".gitignore", "out/\n")
			write("devtool.toml", "[[generator]]\nname = \"stamp\"\nrun = [\"sh\", \"-c\", \"printf 'package mod\\\\n' > gen.go && mkdir -p out && date > out/a\"]\n")
			out, err := devtool("check-generated")
			Expect(err).NotTo(HaveOccurred(), out)
		})

		It("generate writes it", func() {
			out, err := devtool("generate")
			Expect(err).NotTo(HaveOccurred(), out)
			Expect(os.ReadFile(filepath.Join(dir, "gen.go"))).To(Equal([]byte("package mod\n")))
		})
	})

	It("rejects an unknown devtool.toml key, naming it", func() {
		write("devtool.toml", "generatr = 1\n")
		out, err := devtool("generate")
		Expect(err).To(HaveOccurred())
		Expect(out).To(ContainSubstring(`unknown key "generatr"`))
	})
})
