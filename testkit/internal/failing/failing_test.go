// Package failing_test holds a spec that fails on purpose after bringing a
// Compose project up, for testkit's own specs to run in a subprocess and
// check that nothing is left behind. It runs only when
// TESTKIT_FAILING_PROJECT names the project, and skips otherwise.
package failing_test

import (
	"os"

	. "github.com/onsi/ginkgo/v2"

	"github.com/steading-ai/workshop/testkit"
)

var _ = Describe("a spec that fails after Up", Label(testkit.Integration), func() {
	It("fails", func(ctx SpecContext) {
		project := os.Getenv("TESTKIT_FAILING_PROJECT")
		if project == "" {
			Skip("run by testkit's own specs, with TESTKIT_FAILING_PROJECT set")
		}
		testkit.RequireRuntime()
		testkit.Up(ctx, testkit.File("dynamodb.yaml"), testkit.Options{Project: project})
		Fail("forced failure after Up")
	})
})
