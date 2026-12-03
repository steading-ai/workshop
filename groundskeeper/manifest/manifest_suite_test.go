package manifest_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/groundskeeper/manifest"
)

func TestManifest(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Manifest Suite")
}

// FuzzParse checks that no input makes Parse or ParseLock panic. It lives
// in the suite file because only suite files may import testing.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		validManifest,
		"foundation = \"acme\"\ncompnents = []\n",
		"foundation = \"a\"\nfoundation = \"b\"\n",
		"[[exceptions]]\nrule = \"x\"\n",
		"[vars]\nx = 1\n",
		validLock,
		"",
		"=",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = manifest.Parse(data)
		_, _ = manifest.ParseLock(data)
	})
}
