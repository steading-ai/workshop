package lambdahttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
)

// Any returns a Lambda handler serving whichever event it is invoked
// with: an HTTP API's payload format 2.0 event, whose version is "2.0",
// from buffered as HTTPAPI serves it, and any other as a REST API's proxy
// event, from streamed as RESTStream serves it. One function can then sit
// behind an HTTP API and a REST API's STREAM route at once, with a handler
// for each, since what a buffered response can serve may differ from what
// a streamed one can. The streamed response is an io.Reader, which
// aws-lambda-go sends as the body as it is read.
func Any(buffered, streamed http.Handler) func(context.Context, json.RawMessage) (any, error) {
	httpAPI, stream := HTTPAPI(buffered), RESTStream(streamed)
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var shape struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(raw, &shape); err != nil {
			return nil, fmt.Errorf("lambdahttp: not an API Gateway event: %w", err)
		}
		if shape.Version == "2.0" {
			var e events.APIGatewayV2HTTPRequest
			if err := json.Unmarshal(raw, &e); err != nil {
				return nil, fmt.Errorf("lambdahttp: HTTP API event: %w", err)
			}
			return httpAPI(ctx, e)
		}
		var e events.APIGatewayProxyRequest
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("lambdahttp: REST proxy event: %w", err)
		}
		if e.HTTPMethod == "" {
			return nil, errors.New("lambdahttp: neither an HTTP API event nor a REST proxy event")
		}
		return stream(ctx, e)
	}
}
