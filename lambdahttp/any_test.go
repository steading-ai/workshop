package lambdahttp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/aws/aws-lambda-go/events"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/lambdahttp"
)

func raw(name string) json.RawMessage {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	Expect(err).NotTo(HaveOccurred())
	return data
}

var _ = Describe("Any", Label("unit"), func() {
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, r.Method+" "+r.URL.Path)
	})

	It("serves a payload 2.0 event buffered, as HTTPAPI does", func() {
		got, err := lambdahttp.Any(echo)(invocation(), raw("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		want, err := lambdahttp.HTTPAPI(echo)(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(want))
	})

	It("serves a REST proxy event streamed, as RESTStream does", func() {
		got, err := lambdahttp.Any(echo)(invocation(), raw("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		res, ok := got.(*events.APIGatewayProxyStreamingResponse)
		Expect(ok).To(BeTrue(), "a streaming response, which aws-lambda-go sends as it reads it")
		body, err := io.ReadAll(res)
		Expect(err).NotTo(HaveOccurred())

		want, err := lambdahttp.RESTStream(echo)(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		wantBody, err := io.ReadAll(want)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal(wantBody))
	})

	It("fails an event that is neither shape", func() {
		_, err := lambdahttp.Any(echo)(invocation(), json.RawMessage(`{"Records":[]}`))
		Expect(err).To(MatchError(ContainSubstring("neither")))
		_, err = lambdahttp.Any(echo)(invocation(), json.RawMessage(`[1]`))
		Expect(err).To(MatchError(ContainSubstring("not an API Gateway event")))
	})
})
