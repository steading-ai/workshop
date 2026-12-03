package log

import (
	"context"
	"log/slog"
)

// dynamic is a Logger's handler. Unless fixed, it resolves the handler
// Init installed when a record is logged, so a logger made before Init
// follows it. It adds the logger's name and the context's IDs.
type dynamic struct {
	fixed slog.Handler
	name  string
	// ops replays With and WithGroup onto the resolved handler.
	ops []func(slog.Handler) slog.Handler
}

func (d *dynamic) resolve() slog.Handler {
	h := d.fixed
	if h == nil {
		h = *base.Load()
	}
	if d.name != "" {
		h = h.WithAttrs([]slog.Attr{slog.String("logger", d.name)})
	}
	for _, op := range d.ops {
		h = op(h)
	}
	return h
}

func (d *dynamic) Enabled(ctx context.Context, l slog.Level) bool {
	return d.resolve().Enabled(ctx, l)
}

func (d *dynamic) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	if id := TraceID(ctx); id != "" {
		r.AddAttrs(slog.String("trace_id", id))
	}
	return d.resolve().Handle(ctx, r)
}

func (d *dynamic) WithAttrs(attrs []slog.Attr) slog.Handler {
	return d.push(func(h slog.Handler) slog.Handler { return h.WithAttrs(attrs) })
}

func (d *dynamic) WithGroup(name string) slog.Handler {
	return d.push(func(h slog.Handler) slog.Handler { return h.WithGroup(name) })
}

func (d *dynamic) push(op func(slog.Handler) slog.Handler) *dynamic {
	n := *d
	n.ops = append(append([]func(slog.Handler) slog.Handler(nil), d.ops...), op)
	return &n
}
