# Fixtures

Recorded events and outputs the `lambdahttp` specs drive the adapters with, each shaped from the AWS documentation named here and, for the JSON events, in its `_source` field.

- `httpapi-get.json`: an HTTP API payload format 2.0 GET with cookies, a repeated query parameter and a forwarded-for header, from [Working with AWS Lambda proxy integrations for HTTP APIs](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-integrations-lambda.html#http-api-develop-integrations-lambda.proxy-format).
- `httpapi-post-gzip.json`: a payload format 2.0 POST whose body is `log-chunk.gz` base64-encoded with `Content-Encoding: gzip`, as an agent sends a log chunk, from the same page.
- `log-chunk.gz`: the gzip bytes the handler must receive unchanged.
- `rest-proxy.json`: a REST API proxy request with multi-value headers and query parameters, from [Lambda proxy integrations in API Gateway](https://docs.aws.amazon.com/apigateway/latest/developerguide/set-up-lambda-proxy-integrations.html#api-gateway-simple-proxy-for-lambda-input-format).
- `stream-expected.bin`: what `RESTStream` produces for three flushed writes: the JSON metadata, eight NUL bytes, then the body, from [Lambda proxy integration with response streaming](https://docs.aws.amazon.com/apigateway/latest/developerguide/response-transfer-mode-lambda.html).
