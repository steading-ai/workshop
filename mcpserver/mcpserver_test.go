package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/steading-ai/workshop/cli"
	"github.com/steading-ai/workshop/internal/testdata/example/fake"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/mcpserver"
	"github.com/steading-ai/workshop/surface/surfacemcp"
)

// syncBuffer is a log destination the server's goroutines share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func exampleServer(log *slog.Logger) *mcpserver.Server {
	GinkgoHelper()
	tools, err := surfacemcp.Tools(examplev1.ThingServiceSurface, (&fake.Service{}).Client())
	Expect(err).NotTo(HaveOccurred())
	s, err := mcpserver.New(mcpserver.Config{
		Name:         "example",
		Version:      "v0.0.0",
		Instructions: examplev1.ThingServiceSurface.MCPInstructions,
		Tools:        tools,
		Log:          log,
	})
	Expect(err).NotTo(HaveOccurred())
	return s
}

// stdioSession connects a client named name to s over a pair of pipes.
func stdioSession(ctx context.Context, s *mcpserver.Server, name string) *mcp.ClientSession {
	GinkgoHelper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		defer GinkgoRecover()
		_ = s.ServeStdio(ctx, inR, outW)
		_ = outW.Close()
	}()
	DeferCleanup(func() { _ = inW.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: name, Version: "v1"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cs.Close)
	return cs
}

func httpSession(ctx context.Context, url string) *mcp.ClientSession {
	GinkgoHelper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "spec", Version: "v1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url, DisableStandaloneSSE: true}, nil)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cs.Close)
	return cs
}

func listed(ctx context.Context, cs *mcp.ClientSession) []byte {
	GinkgoHelper()
	res, err := cs.ListTools(ctx, nil)
	Expect(err).NotTo(HaveOccurred())
	data, err := json.Marshal(res.Tools)
	Expect(err).NotTo(HaveOccurred())
	return data
}

// post sends one JSON-RPC message to url as a stateless client would, with
// no session header.
func post(url, body string, version bool) (*http.Response, string) {
	GinkgoHelper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	Expect(err).NotTo(HaveOccurred())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if version {
		req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	}
	res, err := http.DefaultClient.Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	Expect(err).NotTo(HaveOccurred())
	return res, string(data)
}

var _ = Describe("A server", Label("unit"), func() {
	var (
		s   *mcpserver.Server
		ts  *httptest.Server
		log *syncBuffer
	)
	BeforeEach(func() {
		log = &syncBuffer{}
		s = exampleServer(slog.New(slog.NewJSONHandler(log, nil)))
		ts = httptest.NewServer(s.Handler())
		DeferCleanup(ts.Close)
	})

	It("lists byte-identical tools over stdio, over Handler and in Describe", func(ctx SpecContext) {
		overStdio := listed(ctx, stdioSession(ctx, s, "spec"))
		overHTTP := listed(ctx, httpSession(ctx, ts.URL))
		Expect(overHTTP).To(Equal(overStdio))

		var described struct {
			Tools        json.RawMessage `json:"tools"`
			Instructions string          `json:"instructions"`
		}
		Expect(json.Unmarshal(s.Describe(), &described)).To(Succeed())
		Expect(described.Instructions).To(Equal(examplev1.ThingServiceSurface.MCPInstructions))
		var fromDescribe, fromList []map[string]any
		Expect(json.Unmarshal(described.Tools, &fromDescribe)).To(Succeed())
		Expect(json.Unmarshal(overStdio, &fromList)).To(Succeed())
		Expect(fromDescribe).To(ConsistOf(fromList))
		Expect(s.Describe()).NotTo(ContainSubstring("\n"))
	})

	It("calls get_thing over HTTP and returns one unindented line", func(ctx SpecContext) {
		res, err := httpSession(ctx, ts.URL).CallTool(ctx, &mcp.CallToolParams{Name: "get_thing", Arguments: map[string]any{"thing_id": "t1"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.IsError).To(BeFalse())
		text := res.Content[0].(*mcp.TextContent).Text
		Expect(text).To(HavePrefix(`{"thing":{"thing_id":"t1"`))
		Expect(text).NotTo(ContainSubstring("\n"))
		Expect(text).NotTo(ContainSubstring("  "))
	})

	It("answers GET with 405", func() {
		res, err := http.Get(ts.URL)
		Expect(err).NotTo(HaveOccurred())
		_ = res.Body.Close()
		Expect(res.StatusCode).To(Equal(http.StatusMethodNotAllowed))
		Expect(res.Header.Get("Allow")).To(Equal("POST"))
	})

	It("serves two sequential POSTs with no session header", func() {
		for _, id := range []int{1, 2} {
			res, body := post(ts.URL, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"tools/list"}`, true)
			Expect(res.StatusCode).To(Equal(http.StatusOK), body)
			Expect(res.Header.Get("Mcp-Session-Id")).To(BeEmpty())
			Expect(body).To(ContainSubstring(`"get_thing"`))
		}
	})

	It("refuses a method that isn't a tool method with 400", func() {
		res, body := post(ts.URL, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, true)
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(body).To(ContainSubstring(`method "resources/list" isn't served`))
	})

	It("refuses a request without the protocol version header with 400, except initialize", func() {
		res, body := post(ts.URL, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, false)
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(body).To(ContainSubstring("Mcp-Protocol-Version header is required"))

		res, body = post(ts.URL, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`, false)
		Expect(res.StatusCode).To(Equal(http.StatusOK), body)
	})

	It("refuses a body that isn't one JSON-RPC message with 400", func() {
		for _, body := range []string{`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`, `{"jsonrpc":"2.0","id":1,"result":{}}`, `not json`} {
			res, _ := post(ts.URL, body, true)
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest), body)
		}
	})

	It("logs a client's name without its control characters", func(ctx SpecContext) {
		cs := stdioSession(ctx, s, "evil\n{\"level\":\"ERROR\"}\x1b[31m")
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_thing", Arguments: map[string]any{"thing_id": "t1"}})
		Expect(err).NotTo(HaveOccurred())
		Eventually(log.String).Should(ContainSubstring(`"msg":"mcp tool call","tool":"get_thing","client":"evil{\"level\":\"ERROR\"}[31m"`))
		Expect(log.String()).NotTo(ContainSubstring(`\n`))
		Expect(log.String()).NotTo(ContainSubstring(`\u001b`))
	})
})

var _ = Describe("A handler's returned error", Label("unit"), func() {
	It("reaches the client as a failed result saying internal error, with the cause only in the log", func(ctx SpecContext) {
		log := &syncBuffer{}
		tools, err := surfacemcp.Tools(examplev1.ThingServiceSurface, (&fake.Service{}).Client(),
			surfacemcp.Wrap("get_thing", func(mcp.ToolHandler) mcp.ToolHandler {
				return func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return nil, errors.New("dial tcp 10.0.0.1")
				}
			}))
		Expect(err).NotTo(HaveOccurred())
		s, err := mcpserver.New(mcpserver.Config{Name: "example", Version: "v0.0.0", Tools: tools, Log: slog.New(slog.NewJSONHandler(log, nil))})
		Expect(err).NotTo(HaveOccurred())
		ts := httptest.NewServer(s.Handler())
		DeferCleanup(ts.Close)
		res, err := httpSession(ctx, ts.URL).CallTool(ctx, &mcp.CallToolParams{Name: "get_thing", Arguments: map[string]any{"thing_id": "t1"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.IsError).To(BeTrue())
		text := res.Content[0].(*mcp.TextContent).Text
		Expect(text).To(ContainSubstring(`"message":"internal error"`))
		Expect(text).NotTo(ContainSubstring("10.0.0.1"))
		Eventually(log.String).Should(ContainSubstring(`"cause":"dial tcp 10.0.0.1"`))
	})
})

var _ = Describe("SanitizeClientName", Label("unit"), func() {
	It("drops control characters and bounds the length", func() {
		Expect(mcpserver.SanitizeClientName("a\tb\r\nc\x00d\u0085e")).To(Equal("abcde"))
		Expect([]rune(mcpserver.SanitizeClientName(strings.Repeat("é", 500)))).To(HaveLen(128))
	})
})

var _ = Describe("New", Label("unit"), func() {
	handler := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	}

	It("refuses two tools of one name and a tool whose input schema isn't an object", func() {
		object := json.RawMessage(`{"type":"object"}`)
		_, err := mcpserver.New(mcpserver.Config{Tools: []mcpserver.Tool{
			{Def: &mcp.Tool{Name: "a", InputSchema: object}, Handler: handler},
			{Def: &mcp.Tool{Name: "a", InputSchema: object}, Handler: handler},
			{Def: &mcp.Tool{Name: "b", InputSchema: json.RawMessage(`{"type":"string"}`)}, Handler: handler},
			{Def: &mcp.Tool{Name: "c"}, Handler: handler},
			{Def: &mcp.Tool{Name: "d", InputSchema: object}},
		}})
		Expect(err).To(MatchError(ContainSubstring(`tool "a" added twice`)))
		Expect(err).To(MatchError(ContainSubstring(`tool "b": input schema isn't a JSON object of type object`)))
		Expect(err).To(MatchError(ContainSubstring(`tool "c" has no input schema`)))
		Expect(err).To(MatchError(ContainSubstring(`tool "d" has no handler`)))
	})
})

var _ = Describe("ServeStdio under cli.Run", Label("unit"), func() {
	It("serves a client on the stdout cli.Stdout gives, while cobra's own output goes to stderr", func(ctx SpecContext) {
		s := exampleServer(slog.New(slog.DiscardHandler))
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var stderr syncBuffer
		cmd := &cobra.Command{Use: "serve", RunE: func(cmd *cobra.Command, _ []string) error {
			Expect(cmd.OutOrStdout()).NotTo(BeIdenticalTo(cli.Stdout(cmd)), "cobra's output isn't stdout")
			return s.ServeStdio(cmd.Context(), cmd.InOrStdin(), cli.Stdout(cmd))
		}}
		done := make(chan int, 1)
		go func() {
			defer GinkgoRecover()
			done <- cli.Run(cmd, nil, inR, outW, &stderr, cli.WithContext(ctx))
			_ = outW.Close()
		}()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "spec", Version: "v1"}, nil).
			Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
		Expect(err).NotTo(HaveOccurred())
		res, err := cs.ListTools(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Tools).NotTo(BeEmpty())
		Expect(cs.Close()).To(Succeed())
		Eventually(ctx, done).Should(Receive(Equal(cli.ExitOK)))
		Expect(stderr.String()).NotTo(ContainSubstring("jsonrpc"))
	}, SpecTimeout(30*time.Second))
})
