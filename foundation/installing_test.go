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

	"github.com/steading-ai/workshop/foundation"
	"github.com/steading-ai/workshop/groundskeeper/gk"
)

// firstInit returns the arguments of the first gk init command in
// docs/foundation.md's Installing section, with <slug> filled in.
func firstInit() []string {
	GinkgoHelper()
	doc, err := os.ReadFile(filepath.Join("..", "docs", "foundation.md"))
	Expect(err).NotTo(HaveOccurred())
	_, installing, found := strings.Cut(string(doc), "\n## Installing\n")
	Expect(found).To(BeTrue(), "docs/foundation.md has no Installing section")
	for line := range strings.SplitSeq(installing, "\n") {
		if args, ok := strings.CutPrefix(line, "gk init "); ok {
			return strings.Fields(strings.ReplaceAll(args, "<slug>", "demo"))
		}
	}
	Fail("docs/foundation.md's Installing section has no gk init line")
	return nil
}

var _ = Describe("docs/foundation.md's Installing section", Label("unit"), func() {
	It("starts with a gk init that succeeds in an empty git repository", func() {
		dir := GinkgoT().TempDir()
		out, err := exec.Command("git", "init", "--quiet", dir).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))

		var stdout, stderr bytes.Buffer
		args := append([]string{"init", "-C", dir}, firstInit()...)
		code := gk.Run(context.Background(), foundation.Steading(), args, nil, &stdout, &stderr)
		Expect(code).To(Equal(gk.ExitOK), stderr.String())

		stdout.Reset()
		code = gk.Run(context.Background(), foundation.Steading(), []string{"apply", "-C", dir, "-o", "json"}, nil, &stdout, &stderr)
		Expect(code).To(Equal(gk.ExitOK), stderr.String())
		Expect(stdout.String()).To(Equal(`{"changes":0}` + "\n"))
	})

	It("names every component but interfaces in that gk init", func() {
		var named, want []string
		args := firstInit()
		for i, arg := range args {
			if arg == "--component" && i+1 < len(args) {
				named = append(named, args[i+1])
			}
		}
		for _, c := range foundation.Steading().Components {
			if c.Name != "interfaces" {
				want = append(want, c.Name)
			}
		}
		Expect(named).To(ConsistOf(want))
	})
})
