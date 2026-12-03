package devtool_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
)

func TestDevtool(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Devtool Suite")
}

var _ = AfterSuite(gexec.CleanupBuildArtifacts)
