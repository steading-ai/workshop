package rpclog_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestRpclog(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Rpclog Suite")
}
