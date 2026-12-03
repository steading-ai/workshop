package dynamostore_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDynamostore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Dynamostore Suite")
}
