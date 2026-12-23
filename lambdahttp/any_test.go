package lambdahttp_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/lambdahttp"
)

var _ = Describe("Any", Label("unit"), func() {
	// echo answers with its name, the method and the path, so a spec
	// sees which handler served the event.
	echo := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, name+" "+r.Method+" "+r.URL.Path)
		})
	}
	buffered, streamed := echo("buffered"), echo("streamed")

	It("serves a payload 2.0 event buffered, as HTTPAPI does", func() {
		got, err := lambdahttp.Any(buffered, streamed)(invocation(), fixture[json.RawMessage]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		want, err := lambdahttp.HTTPAPI(buffered)(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(want))
		Expect(got.(events.APIGatewayV2HTTPResponse).Body).To(HavePrefix("buffered "))
	})

	It("serves a REST proxy event streamed, as RESTStream does", func() {
		got, err := lambdahttp.Any(buffered, streamed)(invocation(), fixture[json.RawMessage]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		res, ok := got.(*events.APIGatewayProxyStreamingResponse)
		Expect(ok).To(BeTrue(), "a streaming response")
		DeferCleanup(res.Close)
		body, err := io.ReadAll(res)
		Expect(err).NotTo(HaveOccurred())

		Expect(string(body)).To(ContainSubstring("streamed "))
		want, err := lambdahttp.RESTStream(streamed)(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(want.Close)
		wantBody, err := io.ReadAll(want)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal(wantBody))
	})

	It("streams a REST proxy event's response through aws-lambda-go's handler: the metadata, eight NUL bytes, then the body", func() {
		out, err := lambda.NewHandler(lambdahttp.Any(buffered, streamed)).Invoke(invocation(), fixture[json.RawMessage]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		metadata, body, found := bytes.Cut(out, make([]byte, 8))
		Expect(found).To(BeTrue(), "the metadata ends at eight NUL bytes")
		Expect(json.Valid(metadata)).To(BeTrue())
		Expect(string(body)).To(HavePrefix("streamed "))
	})

	It("answers a payload 2.0 event through aws-lambda-go's handler as one JSON response", func() {
		out, err := lambda.NewHandler(lambdahttp.Any(buffered, streamed)).Invoke(invocation(), fixture[json.RawMessage]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		var res events.APIGatewayV2HTTPResponse
		Expect(json.Unmarshal(out, &res)).To(Succeed())
		Expect(res.Body).To(HavePrefix("buffered "))
	})

	It("fails an event that is neither shape", func() {
		_, err := lambdahttp.Any(buffered, streamed)(invocation(), json.RawMessage(`{"Records":[]}`))
		Expect(err).To(MatchError(ContainSubstring("neither")))
		_, err = lambdahttp.Any(buffered, streamed)(invocation(), json.RawMessage(`null`))
		Expect(err).To(MatchError(ContainSubstring("neither")))
		_, err = lambdahttp.Any(buffered, streamed)(invocation(), json.RawMessage(`{"version":"2.0","requestContext":"not an object"}`))
		Expect(err).To(MatchError(ContainSubstring("HTTP API event")))
		_, err = lambdahttp.Any(buffered, streamed)(invocation(), json.RawMessage(`[1]`))
		Expect(err).To(MatchError(ContainSubstring("not an API Gateway event")))
	})
})
