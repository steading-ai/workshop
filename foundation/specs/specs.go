// Package specs holds conformance checks a Steading repository runs as
// specs of its own: spec texts are sentences, specs are safe to run in
// parallel, and the documentation's links resolve. Each Require function
// registers a Ginkgo spec, taking the decorators it is given, such as a
// Label; each Check function is the check alone, returning an error that
// names its rule.
//
//	var (
//		_ = specs.RequireSpecNames(Label("unit"))
//		_ = specs.RequireParallelSafe(Label("unit"))
//		_ = specs.RequireDocLinks("docs", Label("unit"))
//	)
//
// The checks read the Go module that holds the working directory.
package specs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The rules, which every error a check returns begins with.
const (
	RuleSpecNames = "spec-names"
	RuleFixedPort = "fixed-port"
	RuleTreeWrite = "tree-write"
	RuleDocLinks  = "doc-links"
)

// RequireSpecNames registers a spec that fails with CheckSpecNames' error.
func RequireSpecNames(args ...any) bool {
	ginkgo.It("names every spec with a sentence, once per file", append(args, func() {
		gomega.Expect(CheckSpecNames(moduleRoot())).To(gomega.Succeed())
	})...)
	return true
}

// RequireParallelSafe registers a spec that fails with CheckFixedPorts'
// error, and guards every spec of the calling suite with GuardTree, so a
// suite that calls it fails any spec writing into its package's directory.
func RequireParallelSafe(args ...any) bool {
	ginkgo.It("binds no fixed TCP port", append(args, func() {
		gomega.Expect(CheckFixedPorts(moduleRoot())).To(gomega.Succeed())
	})...)
	ginkgo.BeforeEach(func() { ginkgo.DeferCleanup(GuardTree()) })
	return true
}

// RequireDocLinks registers a spec that fails with CheckDocLinks' error for
// dir, relative to the module's root.
func RequireDocLinks(dir string, args ...any) bool {
	ginkgo.It("resolves every relative link in "+dir, append(args, func() {
		gomega.Expect(CheckDocLinks(moduleRoot(), dir)).To(gomega.Succeed())
	})...)
	return true
}

func moduleRoot() string {
	ginkgo.GinkgoHelper()
	root, err := ModuleRoot()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return root
}

// ModuleRoot returns the directory of the go.mod nearest the working
// directory, it or one of its parents.
func ModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("specs: no go.mod in the working directory or a parent")
		}
		dir = parent
	}
}

// files returns the paths, sorted, of root's files whose names end with
// suffix, outside testdata, vendor, hidden directories and nested modules.
func files(root, suffix string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			name := d.Name()
			if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), suffix) {
			out = append(out, path)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

// problems joins what a check found into one error naming its rule.
func problems(rule string, found []string) error {
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("%s: %d problems:\n  %s", rule, len(found), strings.Join(found, "\n  "))
}

func rel(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return r
	}
	return path
}
