package workshop_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// modulePath is Workshop's own import path. It is the one place the word
// "steading" may appear inside groundskeeper/, because Go import paths
// name the module.
const modulePath = "github.com/steading-ai/workshop"

var steading = regexp.MustCompile(`(?i)steading`)

// steadingMentions returns "path:line" for every line of the files repo
// tracks under dir that names Steading once Workshop's module path is
// removed. Paths are relative to repo. Untracked files, such as the test
// binaries ginkgo -r builds into each package, aren't read.
func steadingMentions(repo, dir string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--", dir)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, path := range bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0}) {
		if len(path) == 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, string(path)))
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if steading.MatchString(strings.ReplaceAll(line, modulePath, "")) {
				found = append(found, string(path)+":"+strconv.Itoa(i+1))
			}
		}
	}
	return found, nil
}

// git runs git in dir, failing the spec if it fails.
func git(dir string, args ...string) {
	GinkgoHelper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(out))
}

var _ = Describe("groundskeeper isolation (WR12)", Label("unit"), func() {
	It("names nothing of Steading outside import paths", func() {
		found, err := steadingMentions(".", "groundskeeper")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeEmpty(), "groundskeeper/ must not name Steading")
	})

	It("reports a tracked mention, and ignores the module path and untracked files", func() {
		repo := GinkgoT().TempDir()
		dir := filepath.Join(repo, "groundskeeper")
		Expect(os.Mkdir(dir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "ok.go"), []byte(`import "`+modulePath+`/groundskeeper/foundation"`+"\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package x\n// the Steading foundation\n"), 0o600)).To(Succeed())
		git(repo, "init", "-q")
		git(repo, "add", "groundskeeper")
		Expect(os.WriteFile(filepath.Join(dir, "foundation.test"), []byte("built from the Steading foundation\n"), 0o600)).To(Succeed())

		found, err := steadingMentions(repo, "groundskeeper")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(ConsistOf("groundskeeper/bad.go:2"))
	})
})
