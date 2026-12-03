package log_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/log"
)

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

var _ = Describe("Open", Label("unit"), func() {
	It("writes one JSON line in Lambda, carrying the context's request and trace IDs", func(ctx SpecContext) {
		GinkgoT().Setenv("AWS_LAMBDA_FUNCTION_NAME", "x")
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf}).Named("edge")
		c := log.WithTraceID(log.WithRequestID(ctx, "req-1"), "1-abc")
		l.Info(c, "hello", slog.Int("n", 1))
		Expect(strings.Count(buf.String(), "\n")).To(Equal(1))
		r := records(&buf)[0]
		Expect(r).To(HaveKeyWithValue("msg", "hello"))
		Expect(r).To(HaveKeyWithValue("request_id", "req-1"))
		Expect(r).To(HaveKeyWithValue("trace_id", "1-abc"))
		Expect(r).To(HaveKeyWithValue("logger", "edge"))
	})

	It("writes JSON to a writer that isn't a terminal, and text when told to", func(ctx SpecContext) {
		var buf bytes.Buffer
		log.Open(log.Options{Writer: &buf}).Info(ctx, "x")
		Expect(buf.String()).To(HavePrefix("{"))
		buf.Reset()
		log.Open(log.Options{Writer: &buf, Format: log.Text}).Info(ctx, "x")
		Expect(buf.String()).To(HavePrefix("time="))
	})

	It("names loggers below each other, and keeps With's attributes", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf}).Named("a").With("k", "v").Named("b")
		l.Warn(ctx, "x")
		r := records(&buf)[0]
		Expect(r).To(HaveKeyWithValue("logger", "a.b"))
		Expect(r).To(HaveKeyWithValue("k", "v"))
	})

	It("puts the context's IDs at the top level, outside any group, in place of a record's own", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf})
		c := log.WithRequestID(ctx, "r1")
		l.Slog().WithGroup("g").With("a", 1).InfoContext(c, "grouped", "b", 2)
		l.Info(c, "dup", "request_id", "idem-key")
		rs := records(&buf)
		Expect(rs[0]).To(HaveKeyWithValue("request_id", "r1"))
		Expect(rs[0]).To(HaveKeyWithValue("g", map[string]any{"a": 1.0, "b": 2.0}))
		Expect(rs[1]).To(HaveKeyWithValue("request_id", "r1"))
		Expect(strings.Count(buf.String(), `"request_id"`)).To(Equal(2))
		Expect(buf.String()).NotTo(ContainSubstring("idem-key"))
	})

	It("filters below its level", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf, Level: slog.LevelWarn})
		l.Info(ctx, "dropped")
		l.Error(ctx, "kept")
		Expect(buf.String()).NotTo(ContainSubstring("dropped"))
		Expect(buf.String()).To(ContainSubstring("kept"))
	})
})

var _ = Describe("Init", Label("unit"), func() {
	AfterEach(func() { log.Init(log.Options{}) })

	It("redirects loggers made before it, and slog's default", func(ctx SpecContext) {
		early := log.New("early")
		var buf bytes.Buffer
		log.Init(log.Options{Writer: &buf, Format: log.JSON})
		early.Info(ctx, "one")
		slog.InfoContext(log.WithRequestID(ctx, "r"), "two")
		rs := records(&buf)
		Expect(rs).To(HaveLen(2))
		Expect(rs[0]).To(HaveKeyWithValue("logger", "early"))
		Expect(rs[1]).To(HaveKeyWithValue("request_id", "r"))
	})
})

var _ = Describe("Span", Label("unit"), func() {
	It("logs once with duration_ms, at error level with the error on failure", func(ctx SpecContext) {
		var buf bytes.Buffer
		l := log.Open(log.Options{Writer: &buf})
		l.Begin(ctx, "work", slog.String("id", "w1")).End(nil)
		l.Begin(ctx, "work").End(errors.New("boom"))
		rs := records(&buf)
		Expect(rs).To(HaveLen(2))
		Expect(rs[0]).To(HaveKeyWithValue("level", "INFO"))
		Expect(rs[0]).To(HaveKey("duration_ms"))
		Expect(rs[0]).To(HaveKeyWithValue("id", "w1"))
		Expect(rs[1]).To(HaveKeyWithValue("level", "ERROR"))
		Expect(rs[1]).To(HaveKeyWithValue("error", "boom"))
	})
})

var _ = Describe("IDs and levels", Label("unit"), func() {
	It("takes a Lambda invocation's request ID and its X-Ray root", func(ctx SpecContext) {
		GinkgoT().Setenv("_X_AMZN_TRACE_ID", "Root=1-5759e988-bd862e3fe1be46a994272793;Parent=53995c3f42cd8ad8;Sampled=1")
		c := log.Lambda(ctx, "aws-req-9")
		Expect(log.RequestID(c)).To(Equal("aws-req-9"))
		Expect(log.TraceID(c)).To(Equal("1-5759e988-bd862e3fe1be46a994272793"))
		Expect(log.AmznTraceID("Parent=x")).To(BeEmpty())
	})

	It("parses what slog.Level parses", func() {
		for in, want := range map[string]slog.Level{"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "warn": slog.LevelWarn, "error+2": slog.LevelError + 2} {
			Expect(log.ParseLevel(in)).To(Equal(want), in)
		}
		_, err := log.ParseLevel("loud")
		Expect(err).To(HaveOccurred())
	})

	It("discards", func(ctx SpecContext) {
		log.Discard().Error(ctx, "nothing")
	})
})
