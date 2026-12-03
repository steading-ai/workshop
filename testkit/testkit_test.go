package testkit_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/testkit"
)

// unreachable is a DOCKER_HOST no runtime listens on.
const unreachable = "unix:///nonexistent/testkit/docker.sock"

var _ = Describe("RunName", Label(testkit.Unit), func() {
	It("is a valid Compose project name of at most 48 characters", func() {
		valid := regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
		for _, prefix := range []string{"dynamo", "Thresh Integration/Store_specs", "", "---", strings.Repeat("x", 100)} {
			name := testkit.RunName(prefix)
			Expect(name).To(MatchRegexp(valid.String()), prefix)
			Expect(len(name)).To(BeNumerically("<=", 48), prefix)
		}
		Expect(testkit.RunName("Thresh Integration")).To(HavePrefix("thresh-integration-"))
		Expect(testkit.RunName("x")).To(HaveSuffix(fmt.Sprintf("-p%d", GinkgoParallelProcess())))
	})

	It("never repeats", func() {
		seen := map[string]bool{}
		for range 1000 {
			name := testkit.RunName("same")
			Expect(seen).NotTo(HaveKey(name))
			seen[name] = true
		}
	})
})

var _ = Describe("File", Label(testkit.Unit), func() {
	It("writes an embedded Compose file into the spec's temporary directory", func() {
		path := testkit.File("dynamodb.yaml")
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring("amazon/dynamodb-local:3.3.2@sha256:"))
	})
})

var _ = Describe("FreePort", Label(testkit.Unit), func() {
	It("returns a port that can be listened on", func() {
		port := testkit.FreePort()
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		Expect(err).NotTo(HaveOccurred())
		Expect(l.Close()).To(Succeed())
	})
})

var _ = Describe("RequireRuntime", Label(testkit.Unit), func() {
	BeforeEach(func() { GinkgoT().Setenv("DOCKER_HOST", unreachable) })

	It("skips an unlabelled spec and fails an integration one, naming DOCKER_HOST", func() {
		fail, reason := testkit.RuntimeVerdict(nil)
		Expect(fail).To(BeFalse())
		Expect(reason).To(ContainSubstring("DOCKER_HOST is " + unreachable))
		fail, reason = testkit.RuntimeVerdict([]string{testkit.Integration})
		Expect(fail).To(BeTrue())
		Expect(reason).To(ContainSubstring("DOCKER_HOST is " + unreachable))
	})

	It("fails a unit spec without asking the runtime", func() {
		GinkgoT().Setenv("PATH", "")
		fail, reason := testkit.RuntimeVerdict([]string{testkit.Unit})
		Expect(fail).To(BeTrue())
		Expect(reason).To(ContainSubstring("a unit spec can't reach a container runtime"))
	})
})

var _ = Describe("Compose", Label(testkit.Integration), func() {
	BeforeEach(func() { testkit.RequireRuntime() })

	It("brings DynamoDB Local up on a free port, and takes it down with nothing left", func(ctx SpecContext) {
		c := testkit.Up(ctx, testkit.File("dynamodb.yaml"), testkit.Options{})
		port := c.Port("dynamodb", 8000)
		Expect(port).To(BeNumerically(">", 0))

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/", port), strings.NewReader("{}"))
		Expect(err).NotTo(HaveOccurred())
		req.Header.Set("X-Amz-Target", "DynamoDB_20120810.ListTables")
		req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=local/20260101/us-east-1/dynamodb/aws4_request, SignedHeaders=host, Signature=0")
		resp, err := http.DefaultClient.Do(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())
		Expect(resp.StatusCode).To(Equal(http.StatusOK))

		Expect(c.Down()).To(Succeed())
		Expect(containers(ctx, "label=com.docker.compose.project="+c.Project)).To(BeEmpty())
	}, SpecTimeout(5*time.Minute))

	It("takes the project down after a spec that fails once it is up", func(ctx SpecContext) {
		project := testkit.RunName("failing")
		cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "./internal/failing/")
		cmd.Env = append(os.Environ(), "TESTKIT_FAILING_PROJECT="+project)
		out, err := cmd.CombinedOutput()
		Expect(err).To(HaveOccurred(), "the failing spec passed:\n%s", out)
		Expect(string(out)).To(ContainSubstring("forced failure after Up"))
		Expect(containers(ctx, "name="+project)).To(BeEmpty())
		Expect(containers(ctx, "label=com.docker.compose.project="+project)).To(BeEmpty())
	}, SpecTimeout(5*time.Minute))
})

// containers lists the IDs of every container, running or not, matching
// filter.
func containers(ctx context.Context, filter string) []string {
	GinkgoHelper()
	out, err := exec.CommandContext(ctx, "docker", "ps", "--all", "--quiet", "--filter", filter).Output()
	Expect(err).NotTo(HaveOccurred())
	return strings.Fields(string(out))
}
