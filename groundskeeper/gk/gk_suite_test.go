package gk_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestGk(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Gk Suite")
}
