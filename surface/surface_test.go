package surface_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/surface"
)

var _ = DescribeTable("ToolName", Label("unit"),
	func(method, want string) { Expect(surface.ToolName(method)).To(Equal(want)) },
	Entry("verb and noun", "GetBuild", "get_build"),
	Entry("a run of capitals before a word", "GetCIRun", "get_ci_run"),
	Entry("digits stay with the letters before them", "ListS3Objects", "list_s3_objects"),
	Entry("a trailing run of capitals", "GetAPI", "get_api"),
	Entry("one word", "Compact", "compact"),
	Entry("digits after an acronym", "GetV2API", "get_v2_api"),
	Entry("a digit before an acronym", "Get2FA", "get2_fa"),
	Entry("an acronym before a word", "GetHTTPServer", "get_http_server"),
	Entry("all capitals", "GET", "get"),
	Entry("a plural acronym, split by decision 1's rule", "ListIDs", "list_i_ds"),
)
