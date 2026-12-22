package foundation_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/mod/modfile"

	gkf "github.com/steading-ai/workshop/groundskeeper/foundation"

	"github.com/steading-ai/workshop/foundation/specs"
)

// probe copies the probe module for rule from testdata/probes into a
// temporary directory, dropping each file's .txt suffix, which keeps Go
// and hk from reading the probes where they are, and returns its path.
func probe(rule string) string {
	GinkgoHelper()
	src := filepath.Join("testdata", "probes", rule)
	dst := GinkgoT().TempDir()
	Expect(filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, strings.TrimSuffix(strings.TrimPrefix(path, src), ".txt"))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})).To(Succeed())
	return dst
}

// inProbe runs a command in dir, with modules only from the module cache,
// and returns its combined output.
func inProbe(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod", "GOWORK=off")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// requireLike adds to the go.mod in dir each module Workshop requires that
// one of the paths given is in, at Workshop's version.
func requireLike(dir string, paths ...string) {
	GinkgoHelper()
	data, err := os.ReadFile("../go.mod")
	Expect(err).NotTo(HaveOccurred())
	workshop, err := modfile.Parse("go.mod", data, nil)
	Expect(err).NotTo(HaveOccurred())
	p := filepath.Join(dir, "go.mod")
	data, err = os.ReadFile(p)
	Expect(err).NotTo(HaveOccurred())
	mod, err := modfile.Parse(p, data, nil)
	Expect(err).NotTo(HaveOccurred())
	for _, path := range paths {
		found := false
		for _, r := range workshop.Require {
			if r.Mod.Path == path {
				Expect(mod.AddRequire(path, r.Mod.Version)).To(Succeed())
				found = true
			}
		}
		Expect(found).To(BeTrue(), "Workshop requires no %s", path)
	}
	out, err := mod.Format()
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(p, out, 0o644)).To(Succeed())
}

// lintProbe writes the lint component's base, rendered with vars, into the
// probe for rule, and returns golangci-lint's output with it.
func lintProbe(ctx context.Context, rule string, vars gkf.Vars, requires ...string) string {
	GinkgoHelper()
	if _, err := exec.LookPath("golangci-lint"); err != nil {
		Fail("golangci-lint isn't on PATH; run the specs through mise")
	}
	dir := probe(rule)
	if len(requires) > 0 {
		requireLike(dir, requires...)
		out, err := inProbe(ctx, dir, "go", "mod", "tidy")
		Expect(err).NotTo(HaveOccurred(), out)
	}
	base := render(component("lint"), ".golangci.base.yml", vars)
	Expect(os.WriteFile(filepath.Join(dir, ".golangci.base.yml"), []byte(base), 0o644)).To(Succeed())
	out, err := inProbe(ctx, dir, "golangci-lint", "run", "--config", ".golangci.base.yml", "./...")
	Expect(err).To(HaveOccurred(), "golangci-lint passed the %s probe:\n%s", rule, out)
	return out
}

// storeSDK is what the store-boundary probe requires: the SDK, and
// smithy-go at Workshop's version. The SDK alone would select the older
// smithy-go it asks for, which the module cache need not hold.
var storeSDK = []string{"github.com/aws/aws-sdk-go-v2/service/dynamodb", "github.com/aws/smithy-go"}

var _ = Describe("each rule, against a probe that breaks it", Label("unit"), func() {
	It("no-testing-package: refuses testing in a spec, not in a suite bootstrap or a fuzz target", func(ctx SpecContext) {
		out := lintProbe(ctx, "no-testing-package", nil)
		Expect(out).To(ContainSubstring("probe_test.go:3:8: import 'testing' is not allowed"))
		Expect(out).To(ContainSubstring("no-testing-package"))
		Expect(out).NotTo(ContainSubstring("probe_suite_test.go:"))
		Expect(out).NotTo(ContainSubstring("fuzz_test.go:"))
	}, NodeTimeout(5*60e9))

	It("store-boundary: refuses the SDK and its subpackages outside store_package", func(ctx SpecContext) {
		out := lintProbe(ctx, "store-boundary", gkf.Vars{"store_package": "example.test/probe/internal/store"}, storeSDK...)
		Expect(out).To(ContainSubstring("internal/other/other.go"))
		Expect(out).To(ContainSubstring("internal/types/types.go"))
		Expect(out).To(ContainSubstring("store-boundary"))
		Expect(out).NotTo(ContainSubstring("internal/store/store.go"))
	}, NodeTimeout(5*60e9))

	It("store-boundary: allows the SDK in the paths store_sdk_also names", func(ctx SpecContext) {
		out := lintProbe(ctx, "store-boundary", gkf.Vars{"store_package": "example.test/probe/internal/store", "store_sdk_also": "internal/other/**"}, storeSDK...)
		Expect(out).NotTo(ContainSubstring("internal/other/other.go"))
		Expect(out).To(ContainSubstring("internal/types/types.go"))
		Expect(out).To(ContainSubstring("only example.test/probe/internal/store and internal/other/** may use"))
	}, NodeTimeout(5*60e9))

	It("store-boundary: excludes each store_sdk_also glob, and nothing more without one", func() {
		store := gkf.Vars{"store_package": "example.test/probe/internal/store"}
		plain := render(component("lint"), ".golangci.base.yml", store)
		Expect(strings.Count(plain, `"!${base-path}/`)).To(Equal(1))
		Expect(plain).To(ContainSubstring("        # Only the store package calls the database.\n        store-boundary:\n"))
		Expect(plain).To(ContainSubstring("desc: only example.test/probe/internal/store may use github.com/aws/aws-sdk-go-v2/service/dynamodb\n"))
		store["store_sdk_also"] = "internal/adapters/**,internal/shim/**"
		base := render(component("lint"), ".golangci.base.yml", store)
		Expect(base).To(ContainSubstring(`- "!${base-path}/internal/store/**"`))
		Expect(base).To(ContainSubstring(`- "!${base-path}/internal/adapters/**"`))
		Expect(base).To(ContainSubstring(`- "!${base-path}/internal/shim/**"`))
	})

	DescribeTable("store-boundary: store_sdk_also takes only globs inside the module",
		func(globs string, ok bool) {
			_, err := component("lint").Resolve(gkf.Vars{"store_sdk_also": globs})
			if ok {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring("store_sdk_also")))
			}
		},
		Entry("a directory tree", "internal/adapters/**", true),
		Entry("a wildcard segment", "cmd/shim-*/**", true),
		Entry("spec files", "internal/reactor/integration/*_test.go", true),
		Entry("several", "internal/adapters/**,internal/shim/**", true),
		Entry("a parent", "../elsewhere/**", false),
		Entry("an absolute path", "/abs/**", false),
		Entry("a hidden directory", ".hidden/**", false),
		Entry("an empty segment", "a//b", false),
		Entry("a trailing comma", "a/**,", false),
		Entry("a space after a comma", "a/**, b/**", false),
		Entry("a quote", `a"/**`, false),
	)

	It("store-boundary: is off when store_package is empty", func() {
		Expect(render(component("lint"), ".golangci.base.yml", nil)).NotTo(ContainSubstring("store-boundary"))
	})

	It("spec-names: refuses a go test name, a single-word It and a repeated full text", func() {
		err := specs.CheckSpecNames(probe("spec-names"))
		Expect(err).To(MatchError(HavePrefix(specs.RuleSpecNames + ": 4 problems")))
		Expect(err.Error()).To(ContainSubstring(`It("TestProbeWorks") names a go test function`))
		Expect(err.Error()).To(ContainSubstring(`It("works") isn't a sentence`))
		Expect(err.Error()).To(ContainSubstring(`repeats the full text "Probe shows a thing"`))
		Expect(err.Error()).To(ContainSubstring(`Entry("TestTwo") names a go test function`))
		Expect(err.Error()).NotTo(ContainSubstring(`Entry("one")`))
	})

	It("fixed-port: refuses a fixed port given to a listen call or as Addr, not port 0 or one only compared", func() {
		err := specs.CheckFixedPorts(probe("fixed-port"))
		Expect(err).To(MatchError(HavePrefix(specs.RuleFixedPort + ": 2 problems")))
		Expect(err.Error()).To(ContainSubstring(`"localhost:8080" fixes port 8080`))
		Expect(err.Error()).To(ContainSubstring(`":9000" fixes port 9000`))
	})

	It("tree-write: fails the spec that writes into its package's directory, and only it", func(ctx SpecContext) {
		dir := probe("tree-write")
		root, err := filepath.Abs("..")
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/probe\n\ngo 1.27.4\n\nrequire github.com/steading-ai/workshop v0.0.0\n\nreplace github.com/steading-ai/workshop => "+root+"\n"), 0o644)).To(Succeed())
		// -e, since tidy also looks for modules that only the tests of
		// dependencies import, which the module cache need not hold.
		out, err := inProbe(ctx, dir, "go", "mod", "tidy", "-e")
		Expect(err).NotTo(HaveOccurred(), out)
		out, err = inProbe(ctx, dir, "go", "test", "./...")
		Expect(err).To(HaveOccurred(), out)
		Expect(out).To(ContainSubstring(specs.RuleTreeWrite + ": the spec changed [out.txt]"))
		Expect(out).To(ContainSubstring("writes into the package's directory"))
		Expect(out).To(ContainSubstring("1 Failed"))
	}, NodeTimeout(5*60e9))

	It("doc-links: refuses a relative link to a missing file, inline or by reference, outside code", func() {
		err := specs.CheckDocLinks(probe("doc-links"), "docs")
		Expect(err).To(MatchError(HavePrefix(specs.RuleDocLinks + ": 3 problems")))
		Expect(err.Error()).To(ContainSubstring("docs/index.md:3: links to missing.md, which doesn't exist"))
		Expect(err.Error()).To(ContainSubstring("docs/index.md:3: links to no page.md, which doesn't exist"))
		Expect(err.Error()).To(ContainSubstring("docs/index.md:13: links to gone.md, which doesn't exist"))
	})
})
