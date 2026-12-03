package lambdahttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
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
		rawPath:   (&url.URL{Path: e.Path}).EscapedPath(),
		rawQuery:  query.Encode(),
		header:    header,
		body:      e.Body,
		base64:    e.IsBase64Encoded,
		sourceIP:  e.RequestContext.Identity.SourceIP,
		gatewayID: e.RequestContext.RequestID,
	}.build(ctx)
}

// RESTProxy returns a Lambda handler serving h from a REST API's proxy
// events, with a buffered response whose headers are all multi-value.
func RESTProxy(h http.Handler) func(context.Context, events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	return func(ctx context.Context, e events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
		req, err := restRequest(ctx, e)
		if err != nil {
			return events.APIGatewayProxyResponse{}, err
		}
		rec := newRecorder()
		h.ServeHTTP(rec, req)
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
// read by the Lambda runtime as h produces it; a write after the runtime
// stops reading fails.
func RESTStream(h http.Handler) func(context.Context, events.APIGatewayProxyRequest) (*events.APIGatewayProxyStreamingResponse, error) {
	return func(ctx context.Context, e events.APIGatewayProxyRequest) (*events.APIGatewayProxyStreamingResponse, error) {
		req, err := restRequest(ctx, e)
		if err != nil {
			return nil, err
		}
		pr, pw := io.Pipe()
		w := &streamWriter{header: http.Header{}, pipe: pw, ready: make(chan struct{})}
		go func() {
			defer func() {
				if p := recover(); p != nil {
					w.fail(errors.New("lambdahttp: the handler panicked"))
					return
				}
				w.commit(http.StatusOK)
				w.flush()
				_ = pw.Close()
			}()
			h.ServeHTTP(w, req)
		}()
		<-w.ready
		if w.early != nil {
			return nil, w.early
		}
		return &events.APIGatewayProxyStreamingResponse{
			StatusCode:        w.status,
			MultiValueHeaders: map[string][]string(w.sent),
			Body:              pr,
		}, nil
	}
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

func (w *streamWriter) WriteHeader(status int) { w.commit(status) }

func (w *streamWriter) commit(status int) {
	w.once.Do(func() {
		w.status = status
		w.sent = w.header.Clone()
		close(w.ready)
	})
}

func (w *streamWriter) Write(p []byte) (int, error) {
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
