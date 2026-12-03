package log

import (
	"context"
	"log/slog"
)

// dynamic is a Logger's handler. Unless fixed, it resolves the handler
// Init installed when a record is logged, so a logger made before Init
// follows it. It adds the context's IDs and the logger's name at the top
// level, outside any group, where an ID the record also carries loses.
type dynamic struct {
	fixed slog.Handler
	name  string
	// ops replays With and WithGroup onto the resolved handler.
	ops []func(slog.Handler) slog.Handler
}

func (d *dynamic) root() slog.Handler {
	if d.fixed != nil {
		return d.fixed
	}
	return *base.Load()
}

func (d *dynamic) resolve(ctx context.Context) slog.Handler {
	h := d.root()
	var ids []slog.Attr
	if id := RequestID(ctx); id != "" {
		ids = append(ids, slog.String("request_id", id))
	}
	if id := TraceID(ctx); id != "" {
		ids = append(ids, slog.String("trace_id", id))
	}
	if len(ids) > 0 {
		h = h.WithAttrs(ids)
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
	return d.root().Enabled(ctx, l)
}

func (d *dynamic) Handle(ctx context.Context, r slog.Record) error {
	if RequestID(ctx) != "" || TraceID(ctx) != "" {
		r = withoutIDs(r)
	}
	return d.resolve(ctx).Handle(ctx, r)
}

// withoutIDs returns r without the attributes named request_id or
// trace_id, which the context's IDs replace.
func withoutIDs(r slog.Record) slog.Record {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a.Key != "request_id" && a.Key != "trace_id" {
			out.AddAttrs(a)
		}
		return true
	})
	return out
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
