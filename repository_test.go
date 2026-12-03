package workshop_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
// removed. Paths are relative to repo. Untracked files, such as build
// outputs, aren't read, and neither is a tracked file deleted from the
// working tree.
func steadingMentions(repo, dir string) ([]string, error) {
	out, err := gitIn(repo, "ls-files", "-z", "--", dir).Output()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, path := range bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0}) {
		if len(path) == 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, string(path)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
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

// repoLocal are the variables that point git at a repository other than
// the one its working directory is in. A hook sets them for the commit in
// progress, and these specs run from the pre-commit hook.
var repoLocal = []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX"}

// gitIn returns a git command that works on the repository at dir alone.
func gitIn(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(repoLocal, name) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd
}

// git runs git on the repository at dir, failing the spec if it fails.
func git(dir string, args ...string) {
	GinkgoHelper()
	out, err := gitIn(dir, args...).CombinedOutput()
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
		// A hook's index, which the temporary repository must not touch.
		outer := filepath.Join(GinkgoT().TempDir(), "index")
		GinkgoT().Setenv("GIT_INDEX_FILE", outer)
		git(repo, "init", "-q")
		git(repo, "add", "groundskeeper")
		Expect(outer).NotTo(BeAnExistingFile())
		Expect(os.WriteFile(filepath.Join(dir, "foundation.test"), []byte("built from the Steading foundation\n"), 0o600)).To(Succeed())

		found, err := steadingMentions(repo, "groundskeeper")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(ConsistOf("groundskeeper/bad.go:2"))
	})
})
