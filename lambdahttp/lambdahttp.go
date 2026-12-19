// Package lambdahttp serves an http.Handler from AWS Lambda invocations by
// API Gateway (WR11 in docs/requirements.md). It is the only package that
// knows Lambda's event shapes:
//
//   - HTTPAPI serves an HTTP API's payload format 2.0 events, buffered;
//   - RESTProxy serves a REST API's proxy events, buffered;
//   - RESTStream serves a REST API's proxy events in STREAM response
//     transfer mode, sending the body as the handler flushes it;
//   - Any serves either an HTTP API's or a REST API's event, whichever
//     it is invoked with, each from its own handler, the first as HTTPAPI
//     and the second as RESTStream.
//
// Request bodies reach the handler exactly as API Gateway delivered them,
// base64-decoded when flagged and never decompressed, so a gzip body
// arrives as gzip bytes with its Content-Encoding. Each request's context
// carries the Lambda and API Gateway request IDs; see RequestIDs. An event
// that can't be turned into a request, such as a body flagged base64 that
// isn't, is answered 400 without calling the handler.
//
// Responses follow net/http's server: a 1xx status other than 101 is
// informational and dropped, and a response with no Content-Type gets one
// sniffed from its first bytes. API Gateway refuses a streamed response
// whose metadata, the status and headers, exceeds 16 KB; RESTStream doesn't
// check. A REST API's request is served at its path relative to the API,
// the event's resource with its path parameters filled in: the event's
// path also holds a custom domain's base path, when the request came
// through a base path mapping.
//
// Streaming is unverified end to end. The Lambda custom runtime
// documentation lists a Lambda-Runtime-Function-Response-Mode: streaming
// header as required for a streamed response
// (https://docs.aws.amazon.com/lambda/latest/dg/runtimes-custom.html#runtimes-custom-response-streaming),
// and aws-lambda-go's runtime client doesn't send it, so a Go function on
// provided.al2023 behind a REST API in STREAM mode may not stream. The
// deployment that first runs one settles it, and may need a
// streaming-aware Runtime API client here.
package lambdahttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/lambdacontext"
)

type requestIDsKey struct{}

type requestIDs struct{ lambda, gateway string }

// RequestIDs returns the Lambda request ID and the API Gateway request ID
// of the invocation serving ctx's request, empty outside one.
func RequestIDs(ctx context.Context) (lambda, gateway string) {
	ids, _ := ctx.Value(requestIDsKey{}).(requestIDs)
	return ids.lambda, ids.gateway
}

func withRequestIDs(ctx context.Context, gateway string) context.Context {
	ids := requestIDs{gateway: gateway}
	if lc, ok := lambdacontext.FromContext(ctx); ok {
		ids.lambda = lc.AwsRequestID
	}
	return context.WithValue(ctx, requestIDsKey{}, ids)
}

// request is what every event shape is turned into.
type request struct {
	method, rawPath, rawQuery string
	header                    http.Header
	body                      string
	base64                    bool
	sourceIP, gatewayID       string
}

func (r request) build(ctx context.Context) (*http.Request, error) {
	body := []byte(r.body)
	if r.base64 {
		var err error
		if body, err = base64.StdEncoding.DecodeString(r.body); err != nil {
			return nil, errors.New("the body is flagged base64 but isn't")
		}
	}
	target := r.rawPath
	if target == "" {
		target = "/"
	}
	if r.rawQuery != "" {
		target += "?" + r.rawQuery
	}
	req, err := http.NewRequestWithContext(withRequestIDs(ctx, r.gatewayID), r.method, "/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// As net/http's server does: a request target is a path, so a leading
	// // starts the path, not a host.
	if req.URL, err = url.ParseRequestURI(target); err != nil {
		return nil, errors.New("the path isn't a request target")
	}
	req.Header = r.header
	req.Host = r.header.Get("Host")
	r.header.Del("Host")

	req.ContentLength = int64(len(body))
	req.RequestURI = target
	if r.sourceIP != "" {
		// RemoteAddr is host:port; API Gateway gives no client port.
		req.RemoteAddr = net.JoinHostPort(r.sourceIP, "0")
	}
	return req, nil
}

// recorder buffers a handler's response.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newRecorder() *recorder { return &recorder{header: http.Header{}} }

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 && !informational(status) {
		r.status = status
	}
}

// informational reports a 1xx status that doesn't end a response, which
// net/http's server sends ahead of it and these adapters drop.
func informational(status int) bool {
	return status >= 100 && status < 200 && status != http.StatusSwitchingProtocols
}

// sniff sets a missing Content-Type from the body's first bytes, as
// net/http's server does.
func sniff(header http.Header, body []byte) {
	if _, ok := header["Content-Type"]; !ok && len(body) > 0 && header.Get("Content-Encoding") == "" {
		header.Set("Content-Type", http.DetectContentType(body))
	}
}

// badRequest is the response to an event that isn't a valid request.
const badRequest = "lambdahttp: bad request: "

func (r *recorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(p)
}

func (r *recorder) code() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

// encodeBody returns a response body as API Gateway takes it: as is when
// it is text, base64 otherwise.
func encodeBody(header http.Header, body []byte) (string, bool) {
	if isText(header, body) {
		return string(body), false
	}
	return base64.StdEncoding.EncodeToString(body), true
}

// isText reports whether a body is UTF-8 text of a textual content type,
// sent without a content coding.
func isText(header http.Header, body []byte) bool {
	if header.Get("Content-Encoding") != "" || !utf8.Valid(body) {
		return false
	}
	ct := strings.ToLower(header.Get("Content-Type"))
	if ct == "" {
		return len(body) == 0
	}
	mt, _, _ := strings.Cut(ct, ";")
	mt = strings.TrimSpace(mt)
	switch {
	case strings.HasPrefix(mt, "text/"),
		mt == "application/json", strings.HasSuffix(mt, "+json"),
		mt == "application/xml", strings.HasSuffix(mt, "+xml"),
		mt == "application/javascript", mt == "application/x-www-form-urlencoded":
		return true
	}
	return false
}
