package rpclog_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/log"
	"github.com/steading-ai/workshop/log/rpclog"
	"github.com/steading-ai/workshop/rpcerror"
)

const sentinel = "sentinel-secret-7f3a"

func createSpec() connect.Spec {
	md := examplev1.File_example_v1_example_proto.Services().ByName("ThingService").Methods().ByName("CreateThing")
	return connect.Spec{StreamType: connect.StreamTypeUnary, Schema: md, Procedure: fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())}
}

func records(buf *bytes.Buffer) []map[string]any {
	GinkgoHelper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		Expect(json.Unmarshal([]byte(line), &m)).To(Succeed(), line)
		out = append(out, m)
	}
	return out
}

// serve calls CreateThing through Access and Recover, in that order, on a
// handler, with an Authorization header, and returns the response, the
// log and the error.
func serve(ctx context.Context, handler func(context.Context, *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error)) (*examplev1.CreateThingResponse, *bytes.Buffer, error) {
	var buf bytes.Buffer
	l := log.Open(log.Options{Writer: &buf, Format: log.JSON})
	server := connect.NewServer(rpclog.Access(rpclog.WithLogger(l)), rpclog.Recover(rpclog.WithLogger(l)))
	server.Register(connect.Method{Spec: createSpec(), Handler: func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		var req examplev1.CreateThingRequest
		if err := stream.Receive(&req); err != nil {
			return err
		}
		res, err := handler(ctx, &req)
		if err != nil {
			return err
		}
		return stream.Send(res)
	}})
	client := connect.NewClient(connectinprocess.New(server))
	cctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Token "+sentinel)
	res := &examplev1.CreateThingResponse{}
	err := client.CallUnary(cctx, createSpec(), &examplev1.CreateThingRequest{
		Thing:     &examplev1.Thing{Title: "title " + sentinel},
		RequestId: "idem-key-4b1d",
	}, res)
	return res, &buf, err
}

var _ = Describe("Access", Label("unit"), func() {
	It("logs one record per call with procedure, code, duration, request ID and principal, and never the bodies, the Authorization header or the request_id field", func(ctx SpecContext) {
		res, buf, err := serve(ctx, func(ctx context.Context, req *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
			rpclog.SetPrincipal(ctx, "alice")
			rpclog.Note(ctx, slog.Int("things", 1), slog.String("request_id", "idem-key-4b1d"), slog.String("code", "forged"))
			return &examplev1.CreateThingResponse{Thing: &examplev1.Thing{Title: req.GetThing().GetTitle(), ThingId: sentinel}}, nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetThing().GetThingId()).To(Equal(sentinel))
		Expect(buf.String()).NotTo(ContainSubstring(sentinel))
		Expect(buf.String()).NotTo(ContainSubstring("idem-key-4b1d"))
		Expect(buf.String()).NotTo(ContainSubstring("Token"))
		rs := records(buf)
		Expect(rs).To(HaveLen(1))
		Expect(rs[0]).To(HaveKeyWithValue("procedure", "/example.v1.ThingService/CreateThing"))
		Expect(rs[0]).To(HaveKeyWithValue("code", "ok"))
		Expect(rs[0]).To(HaveKeyWithValue("principal", "alice"))
		Expect(rs[0]).To(HaveKeyWithValue("things", BeNumerically("==", 1)))
		Expect(rs[0]).To(HaveKey("duration_ms"))
		Expect(rs[0]["request_id"]).To(MatchRegexp(`^[0-9a-f]{32}$`))
	})

	It("keeps a request ID the context already has", func(ctx SpecContext) {
		_, buf, _ := serve(log.WithRequestID(ctx, "given"), func(context.Context, *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
			return &examplev1.CreateThingResponse{}, nil
		})
		Expect(records(buf)[0]).To(HaveKeyWithValue("request_id", "given"))
	})

	It("logs the cause of an internal error, which the caller never sees, and no cause for other codes", func(ctx SpecContext) {
		_, buf, err := serve(ctx, func(context.Context, *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
			return nil, errors.New("dial 10.0.0.1: refused")
		})
		Expect(connect.CodeOf(err)).To(Equal(connect.CodeInternal))
		Expect(err.Error()).NotTo(ContainSubstring("10.0.0.1"))
		Expect(records(buf)[0]).To(HaveKeyWithValue("cause", "dial 10.0.0.1: refused"))

		_, buf, err = serve(ctx, func(context.Context, *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
			return nil, connect.NewError(connect.CodeNotFound, "no such thing").WithCause(errors.New("row 42"))
		})
		Expect(connect.CodeOf(err)).To(Equal(connect.CodeNotFound))
		r := records(buf)[0]
		Expect(r).To(HaveKeyWithValue("code", "not_found"))
		Expect(r).NotTo(HaveKey("cause"))
	})
	It("logs a server stream once, when it ends, after every message", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf, Format: log.JSON})
		md := examplev1.File_example_v1_example_proto.Services().ByName("ThingService").Methods().ByName("WatchThing")
		spec := connect.Spec{StreamType: connect.StreamTypeServer, Schema: md, Procedure: "/example.v1.ThingService/WatchThing"}
		server := connect.NewServer(rpclog.Access(rpclog.WithLogger(l)), rpclog.Recover(rpclog.WithLogger(l)))
		var logged []int
		server.Register(connect.Method{Spec: spec, Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
			var req examplev1.WatchThingRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			for i := range 3 {
				if err := stream.Send(&examplev1.WatchThingResponse{Cursor: fmt.Sprint(i)}); err != nil {
					return err
				}
				logged = append(logged, buf.Len())
			}
			return nil
		}})
		client := connect.NewClient(connectinprocess.New(server))
		stream, err := client.CallServerStream(ctx, spec, &examplev1.WatchThingRequest{ThingId: "t"})
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = stream.Close() }()
		n := 0
		for {
			var res examplev1.WatchThingResponse
			if err := stream.Receive(&res); err != nil {
				Expect(err).To(MatchError(io.EOF))
				break
			}
			n++
		}
		Expect(n).To(Equal(3))
		Expect(logged).To(Equal([]int{0, 0, 0}), "logged before the stream ended")
		Eventually(func() int { return strings.Count(buf.String(), "\n") }).Should(Equal(1))
		r := records(&buf)[0]
		Expect(r).To(HaveKeyWithValue("procedure", "/example.v1.ThingService/WatchThing"))
		Expect(r).To(HaveKeyWithValue("code", "ok"))
	})
})

var _ = Describe("Recover", Label("unit"), func() {
	It("answers a panic with internal and exactly the message internal error, and logs the panic's value and stack", func(ctx SpecContext) {
		_, buf, err := serve(ctx, func(context.Context, *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
			panic("nil map write in handler")
		})
		var ce *connect.Error
		Expect(errors.As(err, &ce)).To(BeTrue())
		Expect(ce.Code()).To(Equal(connect.CodeInternal))
		Expect(ce.Message()).To(Equal(rpcerror.InternalMessage))
		Expect(ce.Message()).To(Equal("internal error"))
		rs := records(buf)
		Expect(rs).To(HaveLen(2))
		Expect(rs[0]).To(HaveKeyWithValue("panic", "nil map write in handler"))
		Expect(rs[0]["stack"]).To(ContainSubstring("rpclog_test"))
		Expect(rs[1]).To(HaveKeyWithValue("code", "internal"))
		Expect(rs[1]).To(HaveKeyWithValue("cause", "panic: nil map write in handler"))
	})

	It("logs a call that panics past Recover with code aborted, and panics on", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := rpclog.WithLogger(log.Open(log.Options{Writer: &buf, Format: log.JSON}))
		next := rpclog.Access(l)(rpclog.Recover(l)(func(context.Context, connect.Spec, connect.ServerStream) error {
			panic(http.ErrAbortHandler)
		}))
		Expect(func() { _ = next(ctx, createSpec(), nil) }).To(PanicWith(http.ErrAbortHandler))
		r := records(&buf)[0]
		Expect(r).To(HaveKeyWithValue("code", "aborted"))
		Expect(r).To(HaveKeyWithValue("panic", true))
	})

	It("lets http.ErrAbortHandler panic on", func(ctx SpecContext) {
		l := log.Discard()
		next := rpclog.Recover(rpclog.WithLogger(l))(func(context.Context, connect.Spec, connect.ServerStream) error {
			panic(http.ErrAbortHandler)
		})
		Expect(func() { _ = next(ctx, createSpec(), nil) }).To(PanicWith(http.ErrAbortHandler))
	})
})

var _ = Describe("HTTPAccess", Label("unit"), func() {
	It("logs method, path, status, duration and principal, and never the query, a header or a body", func() {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf, Format: log.JSON})
		h := rpclog.HTTPAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			Expect(string(body)).To(ContainSubstring(sentinel))
			rpclog.SetPrincipal(r.Context(), "agent-1")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"` + sentinel + `"}`))
		}), rpclog.WithLogger(l))
		req := httptest.NewRequest(http.MethodPost, "/v3/jobs/j1/finish?token="+sentinel, strings.NewReader(`{"secret":"`+sentinel+`"}`))
		req.Header.Set("Authorization", "Token "+sentinel)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnprocessableEntity))
		Expect(buf.String()).NotTo(ContainSubstring(sentinel))
		Expect(buf.String()).NotTo(ContainSubstring("Token"))
		r := records(&buf)[0]
		Expect(r).To(HaveKeyWithValue("method", "POST"))
		Expect(r).To(HaveKeyWithValue("path", "/v3/jobs/j1/finish"))
		Expect(r).To(HaveKeyWithValue("status", BeNumerically("==", 422)))
		Expect(r).To(HaveKeyWithValue("principal", "agent-1"))
		Expect(r).To(HaveKey("request_id"))
	})

	It("logs a panicking handler as 500 with panic=true and panics on, and an abort as the status sent", func() {
		var buf bytes.Buffer
		l := rpclog.WithLogger(log.Open(log.Options{Writer: &buf, Format: log.JSON}))
		wrapped := fmt.Errorf("wrapped: %w", http.ErrAbortHandler)
		for _, p := range []any{"boom", wrapped} {
			h := rpclog.HTTPAccess(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(p) }), l)
			Expect(func() { h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)) }).To(PanicWith(p))
		}
		h := rpclog.HTTPAccess(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			panic(http.ErrAbortHandler)
		}), l)
		Expect(func() { h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)) }).To(PanicWith(http.ErrAbortHandler))
		rs := records(&buf)
		for _, r := range rs[:2] {
			Expect(r).To(HaveKeyWithValue("status", BeNumerically("==", 500)))
			Expect(r).To(HaveKeyWithValue("panic", true))
		}
		Expect(rs[2]).To(HaveKeyWithValue("status", BeNumerically("==", 202)))
		Expect(rs[2]).NotTo(HaveKey("panic"))
	})

	It("lets a handler flush, and logs 101 for a protocol switch", func() {
		var buf bytes.Buffer
		l := rpclog.WithLogger(log.Open(log.Options{Writer: &buf, Format: log.JSON}))
		h := rpclog.HTTPAccess(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			f, ok := w.(http.Flusher)
			Expect(ok).To(BeTrue())
			_, ok = w.(http.Hijacker)
			Expect(ok).To(BeTrue())
			f.Flush()
		}), l)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		Expect(rec.Flushed).To(BeTrue())
		h = rpclog.HTTPAccess(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
		}), l)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		rs := records(&buf)
		Expect(rs[0]).To(HaveKeyWithValue("status", BeNumerically("==", 200)))
		Expect(rs[1]).To(HaveKeyWithValue("status", BeNumerically("==", 101)))
	})
})
