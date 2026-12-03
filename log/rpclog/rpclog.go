// Package rpclog logs one access record per call, for Connect services
// and plain HTTP handlers, and turns a handler's panic into an internal
// error (WR9 in docs/requirements.md).
//
// Mount the interceptors in this order, before the service's own:
//
//	connect.NewServer(rpclog.Access(), rpclog.Recover(), ...)
//
// Access is outermost, so it times the whole call and logs the internal
// error Recover makes of a panic; Recover is next, so it catches a panic
// in any interceptor after it.
//
// An access record carries the procedure, the code, the duration, the
// request ID and the principal. It never carries a request or response
// body, a header value or a query value. It does carry the text of an
// internal or unauthenticated error's cause, as Recover's record carries
// a panic's value, so a handler never puts a secret in an error. An HTTP
// record carries the path, so a route never puts a secret in one.
package rpclog

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/steading-ai/workshop/log"
	"github.com/steading-ai/workshop/rpcerror"
)

// Option adjusts an interceptor or handler.
type Option func(*config)

type config struct{ logger *log.Logger }

// WithLogger logs to l instead of the logger named rpc.
func WithLogger(l *log.Logger) Option { return func(c *config) { c.logger = l } }

func configure(opts []Option) config {
	c := config{logger: log.New("rpc")}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// notes collects what a call's handlers add to its access record.
type notes struct {
	mu        sync.Mutex
	principal string
	attrs     []any
}

type notesKey struct{}

// reserved are the access record's own keys, which Note can't set.
var reserved = map[string]bool{
	"procedure": true, "code": true, "cause": true, "duration_ms": true, "request_id": true, "trace_id": true, "principal": true,
	"method": true, "path": true, "status": true,
}

// Note adds attrs to the access record of ctx's call, leaving out any
// that would set one of the record's own keys. Outside a call it does
// nothing.
func Note(ctx context.Context, attrs ...slog.Attr) {
	if n, ok := ctx.Value(notesKey{}).(*notes); ok {
		n.mu.Lock()
		defer n.mu.Unlock()
		for _, a := range attrs {
			if !reserved[a.Key] {
				n.attrs = append(n.attrs, a)
			}
		}
	}
}

// SetPrincipal names the authenticated caller of ctx's call in its access
// record.
func SetPrincipal(ctx context.Context, principal string) {
	if n, ok := ctx.Value(notesKey{}).(*notes); ok {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.principal = principal
	}
}

// begin gives a call a request ID, minting one when ctx has none, and a
// place for notes.
func begin(ctx context.Context) (context.Context, *notes) {
	if log.RequestID(ctx) == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		ctx = log.WithRequestID(ctx, hex.EncodeToString(b[:]))
	}
	n := &notes{}
	return context.WithValue(ctx, notesKey{}, n), n
}

func (n *notes) record(args []any) []any {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.principal != "" {
		args = append(args, slog.String("principal", n.principal))
	}
	return append(args, n.attrs...)
}

// Access logs one info record per call, when it ends: for a server
// stream, when the stream does. Only an internal or unauthenticated call
// adds its cause, which the caller never sees. An error that isn't a
// *connect.Error reaches the caller as rpcerror.From makes it: canceled,
// deadline_exceeded, or internal with a fixed message. A call that panics
// past Recover, as http.ErrAbortHandler does, is logged with code aborted
// and panic=true, and panics on.
func Access(opts ...Option) connect.ServerInterceptor {
	c := configure(opts)
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			start := time.Now()
			ctx, n := begin(ctx)
			done := false
			defer func() {
				if done {
					return
				}
				p := recover()
				args := []any{
					slog.String("procedure", spec.Procedure),
					slog.String("code", connect.CodeAborted.String()),
					slog.Int64("duration_ms", time.Since(start).Milliseconds()),
					slog.Bool("panic", true),
				}
				c.logger.Info(ctx, "rpc", n.record(args)...)
				panic(p)
			}()
			err := next(ctx, spec, stream)
			done = true
			code := "ok"
			args := []any{slog.String("procedure", spec.Procedure)}
			var ce *connect.Error
			if err != nil {
				ce = rpcerror.From(err)
				code = ce.Code().String()
				if cc := ce.Code(); cc == connect.CodeInternal || cc == connect.CodeUnauthenticated {
					if cause := rpcerror.Cause(err); cause != nil {
						args = append(args, slog.String("cause", cause.Error()))
					}
				}
			}
			args = append(args, slog.String("code", code), slog.Int64("duration_ms", time.Since(start).Milliseconds()))
			c.logger.Info(ctx, "rpc", n.record(args)...)
			if ce == nil {
				return nil
			}
			return ce
		}
	}
}

// Recover turns a panic in the handler, or in an interceptor mounted after
// it, into code internal with the message rpcerror.InternalMessage, and
// logs the panic's value and stack. http.ErrAbortHandler panics on, as
// net/http expects.
func Recover(opts ...Option) connect.ServerInterceptor {
	c := configure(opts)
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) (err error) {
			defer func() {
				p := recover()
				if p == nil {
					return
				}
				if p == http.ErrAbortHandler { //nolint:errorlint // net/http panics with this exact value
					panic(p)
				}
				c.logger.Error(ctx, "panic", slog.String("procedure", spec.Procedure), slog.String("panic", fmt.Sprint(p)), slog.String("stack", string(debug.Stack())))
				err = connect.NewError(connect.CodeInternal, rpcerror.InternalMessage).WithCause(fmt.Errorf("panic: %v", p))
			}()
			return next(ctx, spec, stream)
		}
	}
}

// HTTPAccess logs one access record per request to next, with its method,
// path, status, duration and request ID, and the principal SetPrincipal
// names. It never logs the query, a header or a body.
//
// A handler that panics is logged with panic=true and status 500, and the
// panic goes on to net/http, which logs its value and stack; a panic with
// http.ErrAbortHandler is logged as the status sent so far.
func HTTPAccess(next http.Handler, opts ...Option) http.Handler {
	c := configure(opts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx, n := begin(r.Context())
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			p := recover()
			abort := p == http.ErrAbortHandler //nolint:errorlint // net/http compares this exact value
			if p != nil && !abort {
				status = http.StatusInternalServerError
			}
			args := []any{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			}
			if p != nil && !abort {
				args = append(args, slog.Bool("panic", true))
			}
			c.logger.Info(ctx, "http", n.record(args)...)
			if p != nil {
				panic(p)
			}
		}()
		next.ServeHTTP(sw, r.WithContext(ctx))
	})
}

// statusWriter records the status a handler sends: the first final one,
// or 101, which ends the response.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

// Flush sends what the handler has written, as http.Flusher.
func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack hands the connection to the handler, as http.Hijacker. The
// access record logs status 101 for it, as the handler then owns the
// response.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return c, rw, err
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
