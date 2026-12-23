package lambdahttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/aws/aws-lambda-go/events"
)

// restRequest turns a REST API proxy event into a request, preferring the
// multi-value headers and query parameters, which hold every value.
func restRequest(ctx context.Context, e events.APIGatewayProxyRequest) (*http.Request, error) {
	header := http.Header{}
	for k, v := range e.Headers {
		header.Set(k, v)
	}
	for k, vs := range e.MultiValueHeaders {
		header[http.CanonicalHeaderKey(k)] = append([]string(nil), vs...)
	}
	query := url.Values{}
	for k, v := range e.QueryStringParameters {
		query.Set(k, v)
	}
	for k, vs := range e.MultiValueQueryStringParameters {
		query[k] = append([]string(nil), vs...)
	}
	return request{
		method:    e.HTTPMethod,
		rawPath:   (&url.URL{Path: apiPath(e)}).EscapedPath(),
		rawQuery:  query.Encode(),
		header:    header,
		body:      e.Body,
		base64:    e.IsBase64Encoded,
		sourceIP:  e.RequestContext.Identity.SourceIP,
		gatewayID: e.RequestContext.RequestID,
	}.build(ctx)
}

// apiPath is the request's path relative to the API: the event's resource
// with each {name} and {name+} replaced by its path parameter. It leaves
// out the base path of a custom domain's API mapping
// (https://docs.aws.amazon.com/apigateway/latest/developerguide/rest-api-mappings.html),
// which the event's path keeps. An event with no resource is served at its
// path.
func apiPath(e events.APIGatewayProxyRequest) string {
	if e.Resource == "" {
		return e.Path
	}
	var b strings.Builder
	rest := e.Resource
	for {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			b.WriteString(rest)
			return b.String()
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:open])
		name := strings.TrimSuffix(rest[open+1:open+end], "+")
		b.WriteString(e.PathParameters[name])
		rest = rest[open+end+1:]
	}
}

// RESTProxy returns a Lambda handler serving h from a REST API's proxy
// events, with a buffered response whose headers are all multi-value.
func RESTProxy(h http.Handler) func(context.Context, events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	return func(ctx context.Context, e events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
		req, err := restRequest(ctx, e)
		if err != nil {
			return events.APIGatewayProxyResponse{StatusCode: http.StatusBadRequest, MultiValueHeaders: map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}}, Body: badRequest + err.Error()}, nil
		}
		rec := newRecorder()
		h.ServeHTTP(rec, req)
		sniff(rec.header, rec.body.Bytes())
		res := events.APIGatewayProxyResponse{StatusCode: rec.code(), MultiValueHeaders: map[string][]string(rec.header.Clone())}
		res.Body, res.IsBase64Encoded = encodeBody(rec.header, rec.body.Bytes())
		return res, nil
	}
}

// RESTStream returns a Lambda handler serving h from a REST API's proxy
// events in STREAM response transfer mode. It returns once h has fixed its
// status and headers, by calling WriteHeader, Write or Flush, or by
// returning; they become the response's metadata. h's writes are buffered
// and sent when it calls Flush, through http.Flusher or
// http.ResponseController, and when it returns. The response's body is
// read by the Lambda runtime as h produces it. When the runtime closes the
// body, the request's context is cancelled and later writes fail. A
// handler that panics or exits its goroutine without returning ends the
// body with an error, or fails the invocation if nothing was sent.
func RESTStream(h http.Handler) func(context.Context, events.APIGatewayProxyRequest) (*events.APIGatewayProxyStreamingResponse, error) {
	return func(ctx context.Context, e events.APIGatewayProxyRequest) (*events.APIGatewayProxyStreamingResponse, error) {
		ctx, cancel := context.WithCancel(ctx)
		req, err := restRequest(ctx, e)
		if err != nil {
			cancel()
			return &events.APIGatewayProxyStreamingResponse{
				StatusCode:        http.StatusBadRequest,
				MultiValueHeaders: map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
				Body:              strings.NewReader(badRequest + err.Error()),
			}, nil
		}
		pr, pw := io.Pipe()
		w := &streamWriter{header: http.Header{}, pipe: pw, ready: make(chan struct{})}
		go func() {
			returned := false
			defer func() {
				switch p := recover(); {
				case p == http.ErrAbortHandler:
					w.fail(errors.New("lambdahttp: the handler aborted the response"))
				case p != nil:
					w.fail(fmt.Errorf("lambdahttp: the handler panicked: %v", p))
				case !returned:
					w.fail(errors.New("lambdahttp: the handler exited without returning"))
				default:
					w.commit(http.StatusOK)
					w.flush()
					_ = pw.Close()
				}
			}()
			h.ServeHTTP(w, req)
			returned = true
		}()
		<-w.ready
		if w.early != nil {
			cancel()
			return nil, w.early
		}
		return &events.APIGatewayProxyStreamingResponse{
			StatusCode:        w.status,
			MultiValueHeaders: map[string][]string(w.sent),
			Body:              &body{PipeReader: pr, cancel: cancel},
		}, nil
	}
}

// body is a streamed response's body; closing it cancels the request.
type body struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (b *body) Close() error {
	b.cancel()
	return b.PipeReader.Close()
}

// streamWriter is RESTStream's http.ResponseWriter.
type streamWriter struct {
	header http.Header
	sent   http.Header
	pipe   *io.PipeWriter
	buf    []byte
	status int
	err    error
	// early is the error that ended the response before its metadata;
	// like status and sent, it is set only before ready closes.
	early error
	once  sync.Once
	ready chan struct{}
}

func (w *streamWriter) Header() http.Header { return w.header }

func (w *streamWriter) WriteHeader(status int) {
	if !informational(status) {
		w.commit(status)
	}
}

func (w *streamWriter) commit(status int) {
	w.once.Do(func() {
		w.status = status
		w.sent = w.header.Clone()
		close(w.ready)
	})
}

func (w *streamWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		sniff(w.header, p)
	}
	w.commit(http.StatusOK)
	if w.err != nil {
		return 0, w.err
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}

// Flush sends the buffered writes, waiting for the runtime to read them.
func (w *streamWriter) Flush() {
	w.commit(http.StatusOK)
	w.flush()
}

func (w *streamWriter) flush() {
	if len(w.buf) == 0 || w.err != nil {
		return
	}
	_, w.err = w.pipe.Write(w.buf)
	w.buf = w.buf[:0]
}

// fail ends the response with err: before the metadata is sent, RESTStream
// returns it; after, the body ends with it.
func (w *streamWriter) fail(err error) {
	w.err = err
	w.once.Do(func() {
		w.early = err
		close(w.ready)
	})
	_ = w.pipe.CloseWithError(err)
}
