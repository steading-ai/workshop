// Package mcpserver serves one set of MCP tools three ways: over stdio,
// from a product's CLI; as a stateless Streamable HTTP handler a service
// mounts; and as a description printed without a connection (WR6 in
// docs/requirements.md). Every transport lists the same tools.
//
// The handler holds no state between requests, so it can run in a Lambda
// behind API Gateway. Authentication and Host and Origin checks belong to
// the listener or Lambda that mounts it. A tool's annotations grant
// nothing: the service behind each tool still authorises every call.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/steading-ai/workshop/rpcerror"
)

// Tool is one MCP tool: its definition and the handler that serves it.
type Tool struct {
	Def     *mcp.Tool
	Handler mcp.ToolHandler
}

// Config describes a server.
type Config struct {
	// Name and Version identify the server to clients.
	Name, Version string
	// Instructions is what the server tells a client about its tools.
	Instructions string
	Tools        []Tool
	// Log records connections and tool calls, never their arguments or
	// results; nil discards.
	Log *slog.Logger
}

// Server serves a fixed set of tools.
type Server struct {
	cfg Config
	log *slog.Logger
	mcp *mcp.Server
}

// New returns a server for cfg's tools. It refuses a tool without a name or
// input schema, an input schema that isn't a JSON object of type object, and
// two tools of one name.
func New(cfg Config) (*Server, error) {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{cfg: cfg, log: log}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: cfg.Name, Version: cfg.Version}, &mcp.ServerOptions{
		Instructions:       cfg.Instructions,
		Logger:             log,
		InitializedHandler: s.initialized,
	})
	seen := map[string]bool{}
	var errs []error
	for _, t := range cfg.Tools {
		if err := check(t); err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[t.Def.Name] {
			errs = append(errs, fmt.Errorf("mcpserver: tool %q added twice", t.Def.Name))
			continue
		}
		seen[t.Def.Name] = true
		s.mcp.AddTool(t.Def, s.logged(t.Def.Name, t.Handler))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// check refuses what mcp.Server.AddTool would panic on.
func check(t Tool) error {
	if t.Def == nil || t.Def.Name == "" {
		return errors.New("mcpserver: a tool has no name")
	}
	if t.Handler == nil {
		return fmt.Errorf("mcpserver: tool %q has no handler", t.Def.Name)
	}
	if t.Def.InputSchema == nil {
		return fmt.Errorf("mcpserver: tool %q has no input schema", t.Def.Name)
	}
	raw, err := json.Marshal(t.Def.InputSchema)
	if err != nil {
		return fmt.Errorf("mcpserver: tool %q: input schema: %w", t.Def.Name, err)
	}
	var schema struct {
		Type any `json:"type"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || schema.Type != "object" {
		return fmt.Errorf("mcpserver: tool %q: input schema isn't a JSON object of type object", t.Def.Name)
	}
	if t.Def.OutputSchema != nil {
		if _, err := json.Marshal(t.Def.OutputSchema); err != nil {
			return fmt.Errorf("mcpserver: tool %q: output schema: %w", t.Def.Name, err)
		}
	}
	return nil
}

// ServeStdio serves the tools to the one client on in and out until the
// client closes in or ctx ends. A command run by cli.Run passes
// cmd.InOrStdin() and cli.Stdout(cmd); its cmd.OutOrStdout() is stderr.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	return s.mcp.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopCloser{out}})
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// Describe returns the tools and instructions as one line of JSON,
// {"tools":[...],"instructions":"..."}, each tool as tools/list gives it.
func (s *Server) Describe() []byte {
	defs := make([]*mcp.Tool, len(s.cfg.Tools))
	for i, t := range s.cfg.Tools {
		defs[i] = t.Def
	}
	data, err := json.Marshal(struct {
		Tools        []*mcp.Tool `json:"tools"`
		Instructions string      `json:"instructions"`
	}{defs, s.cfg.Instructions})
	if err != nil {
		// New checked every schema marshals; the rest are plain values.
		panic("mcpserver: describe: " + err.Error())
	}
	return data
}

func (s *Server) initialized(_ context.Context, req *mcp.InitializedRequest) {
	s.log.Info("mcp client initialized", "client", clientName(req.Session))
}

// logged records each call of a tool: its name, the client's, how long it
// took and whether it failed. A handler's returned error, which the SDK
// would send as text, becomes a failed result rendered by rpcerror, so an
// untyped error reaches the client only as internal error; its cause goes
// to the log.
func (s *Server) logged(name string, h mcp.ToolHandler) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		res, err := h(ctx, req)
		attrs := []any{"tool", name, "client", clientName(req.Session), "duration", time.Since(start)}
		if err != nil {
			if cause := rpcerror.Cause(err); cause != nil {
				attrs = append(attrs, "cause", cause.Error())
			}
			res = &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(rpcerror.RenderMCP(name, err, "", ""))}}}
		}
		attrs = append(attrs, "failed", res != nil && res.IsError)
		s.log.Info("mcp tool call", attrs...)
		return res, nil
	}
}

// maxClientName bounds a client's name in the log.
const maxClientName = 128

// clientName returns the name a session's client gave, without control
// characters, so a client can't forge log lines; empty when it gave none.
func clientName(ss *mcp.ServerSession) string {
	if ss == nil {
		return ""
	}
	p := ss.InitializeParams()
	if p == nil || p.ClientInfo == nil {
		return ""
	}
	return SanitizeClientName(p.ClientInfo.Name)
}

// SanitizeClientName returns name without control characters, cut to 128
// runes.
func SanitizeClientName(name string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if r := []rune(clean); len(r) > maxClientName {
		clean = string(r[:maxClientName])
	}
	return clean
}
