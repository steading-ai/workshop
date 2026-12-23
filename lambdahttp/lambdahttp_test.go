package lambdahttp_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/lambdahttp"
)

func fixture[T any](name string) T {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	Expect(err).NotTo(HaveOccurred())
	var e T
	Expect(json.Unmarshal(data, &e)).To(Succeed())
	return e
}

// seen is what a handler saw of its request.
type seen struct {
	method, uri, host, remote string
	header                    http.Header
	body                      []byte
	lambdaID, gatewayID       string
}

func recording(s *seen, respond http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.method, s.uri, s.host, s.remote, s.header = r.Method, r.URL.RequestURI(), r.Host, r.RemoteAddr, r.Header.Clone()
		s.body, _ = io.ReadAll(r.Body)
		s.lambdaID, s.gatewayID = lambdahttp.RequestIDs(r.Context())
		respond(w, r)
	})
}

func invocation() context.Context {
	return lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{AwsRequestID: "lambda-req-1"})
}

var _ = Describe("HTTPAPI", Label("unit"), func() {
	It("serves a payload v2 GET with its path, query, cookies, source IP and request IDs", func() {
		var s seen
		h := lambdahttp.HTTPAPI(recording(&s, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.Header().Add("Vary", "Accept")
			w.Header().Add("Vary", "Cookie")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		res, err := h(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.method).To(Equal("GET"))
		Expect(s.uri).To(Equal("/v3/builds/01HV/jobs?state=running&state=scheduled&q=a%20b"))
		Expect(s.host).To(Equal("edge.example.com"))
		Expect(s.remote).To(Equal("198.51.100.7:0"))
		Expect(s.header.Get("Cookie")).To(Equal("session=abc; theme=dark"))
		Expect(s.header.Get("X-Forwarded-For")).To(Equal("198.51.100.7, 203.0.113.9"))
		Expect(s.lambdaID).To(Equal("lambda-req-1"))
		Expect(s.gatewayID).To(Equal("JKJaXmPLvHcESHA="))
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(res.Body).To(Equal(`{"ok":true}`))
		Expect(res.IsBase64Encoded).To(BeFalse())
		Expect(res.Cookies).To(Equal([]string{"a=1", "b=2"}))
		Expect(res.Headers).To(HaveKeyWithValue("Vary", "Accept,Cookie"))
	})

	It("gives the handler a base64 gzip body as the exact gzip bytes, with Content-Encoding: gzip", func() {
		want, err := os.ReadFile(filepath.Join("testdata", "log-chunk.gz"))
		Expect(err).NotTo(HaveOccurred())
		var s seen
		h := lambdahttp.HTTPAPI(recording(&s, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) }))
		res, err := h(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-post-gzip.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.body).To(Equal(want))
		Expect(s.header.Get("Content-Encoding")).To(Equal("gzip"))
		Expect(s.remote).To(Equal("[2001:db8::7]:0"))
		Expect(res.StatusCode).To(Equal(http.StatusCreated))
	})

	It("passes a handler's error status and JSON through unchanged", func() {
		body := `{"message":"Job is not eligible for job acquisition registration"}`
		h := lambdahttp.HTTPAPI(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(body))
		}))
		res, err := h(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.StatusCode).To(Equal(422))
		Expect(res.Body).To(Equal(body))
		Expect(res.IsBase64Encoded).To(BeFalse())
	})

	It("base64-encodes a binary or content-coded response", func() {
		for _, ct := range []struct{ typ, encoding string }{{"application/octet-stream", ""}, {"text/plain", "gzip"}, {"application/proto", ""}} {
			payload := []byte{0x1f, 0x8b, 0, 1, 2}
			h := lambdahttp.HTTPAPI(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", ct.typ)
				if ct.encoding != "" {
					w.Header().Set("Content-Encoding", ct.encoding)
				}
				_, _ = w.Write(payload)
			}))
			res, err := h(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
			Expect(err).NotTo(HaveOccurred())
			Expect(res.IsBase64Encoded).To(BeTrue(), ct.typ)
			Expect(base64.StdEncoding.DecodeString(res.Body)).To(Equal(payload))
		}
	})

	It("answers 400 without calling the handler for a body flagged base64 that isn't", func() {
		e := fixture[events.APIGatewayV2HTTPRequest]("httpapi-post-gzip.json")
		e.Body = "not base64!"
		called := false
		res, err := lambdahttp.HTTPAPI(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))(invocation(), e)
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeFalse())
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(res.Body).To(ContainSubstring("flagged base64"))
	})

	It("reads a path starting with // as a path, not a host", func() {
		var s seen
		var path, host string
		h := lambdahttp.HTTPAPI(recording(&s, func(_ http.ResponseWriter, r *http.Request) { path, host = r.URL.Path, r.URL.Host }))
		e := fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json")
		e.RawPath = "//evil.example/v3/jobs"
		_, err := h(invocation(), e)
		Expect(err).NotTo(HaveOccurred())
		Expect(path).To(Equal("//evil.example/v3/jobs"))
		Expect(host).To(BeEmpty())
		Expect(s.host).To(Equal("edge.example.com"))
		Expect(s.header).NotTo(HaveKey("Host"))
	})

	It("drops a 1xx status other than 101, and sniffs a missing Content-Type", func() {
		h := lambdahttp.HTTPAPI(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("<html><body>hi</body></html>"))
		}))
		res, err := h(invocation(), fixture[events.APIGatewayV2HTTPRequest]("httpapi-get.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.StatusCode).To(Equal(http.StatusAccepted))
		Expect(res.Headers).To(HaveKeyWithValue("Content-Type", "text/html; charset=utf-8"))
		Expect(res.IsBase64Encoded).To(BeFalse())
	})
})

var _ = Describe("RESTProxy", Label("unit"), func() {
	It("serves a REST proxy request with every header and query value", func() {
		var s seen
		h := lambdahttp.RESTProxy(recording(&s, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add("X-Out", "1")
			w.Header().Add("X-Out", "2")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{}`))
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.method).To(Equal("POST"))
		Expect(s.uri).To(Equal("/connect/thresh.v1.BuildService/WatchBuild?tag=x&tag=y"))
		Expect(s.header.Values("X-Trace")).To(Equal([]string{"a", "b"}))
		Expect(s.body).To(Equal([]byte(`{"build_id":"01HV"}`)))
		Expect(s.remote).To(Equal("203.0.113.4:0"))
		Expect(s.gatewayID).To(Equal("c6af9ac6-7b61-11e6-9a41-93e8deadbeef"))
		Expect(s.lambdaID).To(Equal("lambda-req-1"))
		Expect(res.StatusCode).To(Equal(http.StatusAccepted))
		Expect(res.MultiValueHeaders).To(HaveKeyWithValue("X-Out", []string{"1", "2"}))
		Expect(res.Body).To(Equal(`{}`))
	})

	DescribeTable("serves a request at its path relative to the API, the resource with its path parameters filled in",
		func(path, resource string, params map[string]string, want string) {
			var s seen
			h := lambdahttp.RESTProxy(recording(&s, func(http.ResponseWriter, *http.Request) {}))
			e := fixture[events.APIGatewayProxyRequest]("rest-proxy.json")
			e.Path, e.Resource, e.PathParameters = path, resource, params
			e.MultiValueQueryStringParameters, e.QueryStringParameters = nil, nil
			_, err := h(invocation(), e)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.uri).To(Equal(want))
		},
		Entry("through a custom domain's base path mapping, which the event's path keeps",
			"/stream/thresh.v1.EventService/WatchEvents", "/{proxy+}", map[string]string{"proxy": "thresh.v1.EventService/WatchEvents"}, "/thresh.v1.EventService/WatchEvents"),
		Entry("a literal resource", "/stream/health", "/health", nil, "/health"),
		Entry("the mapping's root", "/stream", "/", nil, "/"),
		Entry("several parameters", "/v1/orgs/o1/files/a/b.txt", "/orgs/{org}/files/{path+}", map[string]string{"org": "o1", "path": "a/b.txt"}, "/orgs/o1/files/a/b.txt"),
		Entry("a parameter that needs escaping, which the event holds decoded", "/x/a%20b", "/{proxy+}", map[string]string{"proxy": "a b"}, "/a%20b"),
		Entry("no resource, at the event's path", "/plain/path", "", nil, "/plain/path"),
	)
})

var _ = Describe("RESTStream", Label("unit"), func() {
	It("streams three flushed writes after the metadata and eight NUL bytes, each before the next is written", func() {
		next := make(chan struct{})
		var s seen
		h := lambdahttp.RESTStream(recording(&s, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			for i, chunk := range []string{"one\n", "two\n", "three\n"} {
				if i > 0 {
					<-next
				}
				_, _ = w.Write([]byte(chunk))
				w.(http.Flusher).Flush()
			}
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.gatewayID).To(Equal("c6af9ac6-7b61-11e6-9a41-93e8deadbeef"))

		want, err := os.ReadFile(filepath.Join("testdata", "stream-expected.bin"))
		Expect(err).NotTo(HaveOccurred())
		delimiter := bytes.Index(want, make([]byte, 8))
		Expect(delimiter).To(BeNumerically(">", 0))
		Expect(delimiter + 8).To(BeNumerically("<=", 16*1024))

		var got []byte
		readUntil := func(n int) {
			GinkgoHelper()
			buf := make([]byte, 64)
			for len(got) < n {
				k, err := res.Read(buf)
				Expect(err).NotTo(HaveOccurred())
				got = append(got, buf[:k]...)
			}
		}
		readUntil(delimiter + 8 + len("one\n"))
		Expect(got).To(Equal(want[:len(got)]))
		close(next)
		rest, err := io.ReadAll(res)
		Expect(err).NotTo(HaveOccurred())
		got = append(got, rest...)
		Expect(got).To(Equal(want))
		Expect(res.Close()).To(Succeed())
	})

	It("sends the handler's status and headers as the metadata when it writes nothing", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Grpc-Status", "5")
			w.WriteHeader(http.StatusNotFound)
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		out, err := io.ReadAll(res)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"statusCode":404,"multiValueHeaders":{"Grpc-Status":["5"]}}` + "\x00\x00\x00\x00\x00\x00\x00\x00"))
	})

	It("works through http.ResponseController", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("x"))
			Expect(http.NewResponseController(w).Flush()).To(Succeed())
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		out, err := io.ReadAll(res)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(HaveSuffix("x"))
	})

	It("fails the invocation when the handler panics before sending anything, naming the panic", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
		_, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).To(MatchError(ContainSubstring("panicked: boom")))
	})

	It("ends the body with an error when the handler exits its goroutine without returning", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
			runtime.Goexit()
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		_, err = io.ReadAll(res)
		Expect(err).To(MatchError(ContainSubstring("without returning")))
	})

	It("cancels the request when the runtime closes the body", func() {
		cancelled := make(chan struct{})
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			<-r.Context().Done()
			close(cancelled)
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Close()).To(Succeed())
		Eventually(cancelled).Should(BeClosed())
	})

	It("answers 400 for a body flagged base64 that isn't", func() {
		e := fixture[events.APIGatewayProxyRequest]("rest-proxy.json")
		e.IsBase64Encoded, e.Body = true, "%%%"
		res, err := lambdahttp.RESTStream(http.NotFoundHandler())(invocation(), e)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
	})

	It("sends repeated headers and Set-Cookie in the metadata, and ignores headers changed after it is sent", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			w.Header().Set("X-Late", "1")
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.MultiValueHeaders).To(HaveKeyWithValue("Set-Cookie", []string{"a=1", "b=2"}))
		Expect(res.MultiValueHeaders).NotTo(HaveKey("X-Late"))
	})

	It("ends the body with an error when the handler panics after sending the metadata", func() {
		h := lambdahttp.RESTStream(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			panic("boom")
		}))
		res, err := h(invocation(), fixture[events.APIGatewayProxyRequest]("rest-proxy.json"))
		Expect(err).NotTo(HaveOccurred())
		_, err = io.ReadAll(res)
		Expect(err).To(MatchError(ContainSubstring("panicked")))
	})
})
