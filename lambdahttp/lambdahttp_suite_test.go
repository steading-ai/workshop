package lambdahttp_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestLambdahttp(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Lambdahttp Suite")
}
