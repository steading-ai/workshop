package rpcerror_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestRPCError(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "RPC Error Suite")
}
