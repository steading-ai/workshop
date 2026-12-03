package mcpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxRequestBytes bounds the body of one HTTP request.
const MaxRequestBytes = 4 << 20

// served are the JSON-RPC methods Handler accepts: the tool methods, and the
// lifecycle messages a client sends to reach them.
var served = map[string]bool{
	"initialize":                true,
	"notifications/initialized": true,
	"notifications/cancelled":   true,
	"ping":                      true,
	"server/discover":           true,
	"tools/list":                true,
	"tools/call":                true,
}

// protocolVersionHeader is the header every request but initialize carries
// (https://modelcontextprotocol.io/specification/2025-11-25/basic/transports#protocol-version-header).
const protocolVersionHeader = "Mcp-Protocol-Version"

// Handler returns a stateless Streamable HTTP handler: each POST is served
// on its own, with no session between requests. It answers 405 to any other
// method, 413 to a body over MaxRequestBytes, and 400 to a message that
// isn't a JSON-RPC request or notification of a served method, or that
// lacks the protocol version header without being initialize.
//
// Each POST is its own session, so the log records the client's name only
// for an initialize request; a tool call over HTTP logs no client.
func (s *Server) Handler() http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		Logger:       s.log,
		// The mounting listener or Lambda checks Host and Origin.
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "only POST is served", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBytes))
		if err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				http.Error(w, fmt.Sprintf("request body exceeds %d bytes", MaxRequestBytes), http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "reading request body failed", http.StatusBadRequest)
			return
		}
		method, err := methodOf(body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if method != "initialize" && r.Header.Get(protocolVersionHeader) == "" {
			http.Error(w, protocolVersionHeader+" header is required", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
	})
}

// methodOf returns the method of the one JSON-RPC message body holds,
// refusing anything else and any method not served.
func methodOf(body []byte) (string, error) {
	var msg struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
	}
	if err := json.Unmarshal(body, &msg); err != nil || msg.JSONRPC != "2.0" {
		return "", errors.New("body isn't one JSON-RPC 2.0 message")
	}
	if msg.Method == "" {
		return "", errors.New("only requests and notifications are served")
	}
	if !served[msg.Method] {
		return "", fmt.Errorf("method %q isn't served; only tools are", msg.Method)
	}
	return msg.Method, nil
}
