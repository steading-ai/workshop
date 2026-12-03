// Package log is Workshop's structured logging, over log/slog (WR9 in
// docs/requirements.md). A process logs JSON lines when it runs in Lambda
// or its output isn't a terminal, and text otherwise. Every record carries
// the request and trace IDs its context holds.
//
// Nothing logs a request or response body, an idempotency key, a token or
// a secret: callers pass identifiers and outcomes, never payloads.
package log

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Format is how records are written.
type Format string

// The formats.
const (
	// Auto writes JSON when the writer isn't a terminal or the process
	// runs in Lambda, and text otherwise.
	Auto Format = "auto"
	JSON Format = "json"
	Text Format = "text"
)

// Options configures a logger's output.
type Options struct {
	Level  slog.Leveler
	Format Format
	// Writer defaults to os.Stderr. It must not write to slog's default
	// logger or the log package's, which Init sends back here.
	Writer io.Writer
}

// base is the handler Init installed, which every logger made by New
// writes through, whenever it was made.
var base atomic.Pointer[slog.Handler]

func init() {
	h := handler(Options{})
	base.Store(&h)
}

// Init makes opts the process's logging: the loggers New returns, those it
// returned before, and slog's default. It may be called again.
func Init(opts Options) {
	h := handler(opts)
	base.Store(&h)
	slog.SetDefault(slog.New(&dynamic{}))
}

// Open returns a logger writing with opts, leaving the process's logging
// as it is.
func Open(opts Options) *Logger {
	return &Logger{h: &dynamic{fixed: handler(opts)}}
}

func handler(opts Options) slog.Handler {
	w := opts.Writer
	if w == nil {
		w = os.Stderr
	}
	ho := &slog.HandlerOptions{Level: opts.Level}
	switch opts.Format {
	case JSON:
		return slog.NewJSONHandler(w, ho)
	case Text:
		return slog.NewTextHandler(w, ho)
	}
	if os.Getenv("AWS_LAMBDA_FUNCTION_NAME") != "" || !terminal(w) {
		return slog.NewJSONHandler(w, ho)
	}
	return slog.NewTextHandler(w, ho)
}

func terminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// ParseLevel parses a level as slog.Level's UnmarshalText does: debug,
// info, warn or error, any case, with an optional offset such as info+2.
func ParseLevel(s string) (slog.Level, error) {
	var l slog.Level
	err := l.UnmarshalText([]byte(strings.TrimSpace(s)))
	return l, err
}

// Logger is a named slog.Logger.
type Logger struct {
	h *dynamic
}

// New returns a logger whose records carry logger=name.
func New(name string) *Logger { return &Logger{h: &dynamic{name: name}} }

// Discard returns a logger that writes nothing.
func Discard() *Logger {
	return &Logger{h: &dynamic{fixed: slog.DiscardHandler}}
}

// Slog returns l as a *slog.Logger.
func (l *Logger) Slog() *slog.Logger { return slog.New(l.h) }

// With returns a logger whose records also carry args, as slog.Logger.With
// takes them.
func (l *Logger) With(args ...any) *Logger {
	return &Logger{h: l.h.push(func(h slog.Handler) slog.Handler { return slog.New(h).With(args...).Handler() })}
}

// Named returns a logger named name below l, as l's name and name joined
// with a dot.
func (l *Logger) Named(name string) *Logger {
	h := *l.h
	if h.name != "" {
		name = h.name + "." + name
	}
	h.name = name
	return &Logger{h: &h}
}

// Debug, Info, Warn and Error log at their level, with ctx's IDs.
func (l *Logger) Debug(ctx context.Context, msg string, args ...any) {
	l.Slog().DebugContext(ctx, msg, args...)
}

func (l *Logger) Info(ctx context.Context, msg string, args ...any) {
	l.Slog().InfoContext(ctx, msg, args...)
}

func (l *Logger) Warn(ctx context.Context, msg string, args ...any) {
	l.Slog().WarnContext(ctx, msg, args...)
}

func (l *Logger) Error(ctx context.Context, msg string, args ...any) {
	l.Slog().ErrorContext(ctx, msg, args...)
}

// Span is one timed operation.
type Span struct {
	l     *Logger
	ctx   context.Context
	msg   string
	attrs []any
	start time.Time
}

// Begin starts timing an operation that End logs.
func (l *Logger) Begin(ctx context.Context, msg string, attrs ...any) *Span {
	return &Span{l: l, ctx: ctx, msg: msg, attrs: attrs, start: time.Now()}
}

// Begin starts timing an operation on the default logger.
func Begin(ctx context.Context, msg string, attrs ...any) *Span {
	return New("").Begin(ctx, msg, attrs...)
}

// End logs the operation once, with its duration_ms: at info level, or at
// error level with the error's text when err isn't nil, so that text never
// holds a secret.
func (s *Span) End(err error) {
	args := append([]any{slog.Int64("duration_ms", time.Since(s.start).Milliseconds())}, s.attrs...)
	if err != nil {
		s.l.Error(s.ctx, s.msg, append(args, slog.String("error", err.Error()))...)
		return
	}
	s.l.Info(s.ctx, s.msg, args...)
}
