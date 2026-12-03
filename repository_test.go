package workshop_test

import (
	"errors"
	"io/fs"
	"os"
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

// steadingMentions returns "path:line" for every line under root that names
// Steading once Workshop's module path is removed. A missing root has none.
func steadingMentions(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if steading.MatchString(strings.ReplaceAll(line, modulePath, "")) {
				found = append(found, filepath.ToSlash(path)+":"+strconv.Itoa(i+1))
			}
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return found, err
}

var _ = Describe("groundskeeper isolation (WR12)", Label("unit"), func() {
	It("names nothing of Steading outside import paths", func() {
		found, err := steadingMentions("groundskeeper")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeEmpty(), "groundskeeper/ must not name Steading")
	})

	It("reports a mention and ignores the module path", func() {
		root := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(root, "ok.go"), []byte(`import "`+modulePath+`/groundskeeper/foundation"`+"\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, "bad.go"), []byte("package x\n// the Steading foundation\n"), 0o600)).To(Succeed())

		found, err := steadingMentions(root)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(ConsistOf(filepath.ToSlash(filepath.Join(root, "bad.go")) + ":2"))
	})
})
