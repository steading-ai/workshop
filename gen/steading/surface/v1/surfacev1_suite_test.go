package surfacev1_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSurfacev1(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Surfacev1 Suite")
}
