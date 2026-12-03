package lambdahttp

import (
	"context"
	"net/http"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// HTTPAPI returns a Lambda handler serving h from an HTTP API's payload
// format 2.0 events. API Gateway has already joined a repeated request
// header's values with commas; cookies arrive apart and are joined into
// one Cookie header. A response's Set-Cookie headers become its cookies,
// and its other repeated headers are joined with commas.
func HTTPAPI(h http.Handler) func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	return func(ctx context.Context, e events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
		header := http.Header{}
		for k, v := range e.Headers {
			header.Set(k, v)
		}
		if len(e.Cookies) > 0 {
			header.Set("Cookie", strings.Join(e.Cookies, "; "))
		}
		req, err := request{
			method:    e.RequestContext.HTTP.Method,
			rawPath:   e.RawPath,
			rawQuery:  e.RawQueryString,
			header:    header,
			body:      e.Body,
			base64:    e.IsBase64Encoded,
			sourceIP:  e.RequestContext.HTTP.SourceIP,
			gatewayID: e.RequestContext.RequestID,
		}.build(ctx)
		if err != nil {
			return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusBadRequest, Headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, Body: badRequest + err.Error()}, nil
		}
		rec := newRecorder()
		h.ServeHTTP(rec, req)
		sniff(rec.header, rec.body.Bytes())
		res := events.APIGatewayV2HTTPResponse{StatusCode: rec.code(), Headers: map[string]string{}}
		for k, vs := range rec.header {
			if k == "Set-Cookie" {
				res.Cookies = append(res.Cookies, vs...)
				continue
			}
			res.Headers[k] = strings.Join(vs, ",")
		}
		res.Body, res.IsBase64Encoded = encodeBody(rec.header, rec.body.Bytes())
		return res, nil
	}
}
