// Package rpcerror builds the errors a Workshop service returns and renders
// them for the CLI and MCP runtimes (WR8 in docs/requirements.md). Every
// typed error carries a steading.surface.v1.ErrorDetail: a reason an agent
// can branch on and a next step it can follow. An error that isn't a
// *connect.Error never shows its text to a caller; it becomes internal with
// a fixed message, and its cause stays in the process for the log. A
// *connect.Error's message reaches the caller as written, so a handler
// builds one only with New.
//
// A released error message is part of the API: callers match on it, so it
// is never reworded.
package rpcerror

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/steading-ai/workshop/codec"
	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
)

// InternalMessage is the whole message a caller sees for an untyped error.
const InternalMessage = "internal error"

// Unknown is the reason of an error that carries none, or one whose enum
// value the binary doesn't know.
const Unknown = "unknown"

// Option adjusts an error New builds.
type Option func(*options)

type options struct {
	code     *connect.Code
	metadata map[string]string
	cause    error
}

// WithCode overrides the reason's default code.
func WithCode(c connect.Code) Option { return func(o *options) { o.code = &c } }

// WithMetadata records a fact about this occurrence, such as the identifier
// that wasn't found. It is sent to the caller, so it must never be a secret
// or an idempotency key.
func WithMetadata(k, v string) Option {
	return func(o *options) {
		if o.metadata == nil {
			o.metadata = map[string]string{}
		}
		o.metadata[k] = v
	}
}

// WithCause keeps the error that caused this one for the log. It is never
// sent to the caller.
func WithCause(err error) Option { return func(o *options) { o.cause = err } }

// New returns an error with reason, whose code is the reason value's
// default_code unless WithCode overrides it, and whose next step is the
// value's next_step. A value the binary doesn't know, or the zero value,
// gives reason Unknown and code unknown.
func New(reason protoreflect.Enum, msg string, opts ...Option) *connect.Error {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	desc := reason.Descriptor()
	detail := &surfacev1.ErrorDetail{
		Reason:   strings.ToUpper(Unknown),
		Domain:   string(desc.ParentFile().Package()),
		Metadata: o.metadata,
	}
	code := connect.CodeUnknown
	if v := desc.Values().ByNumber(reason.Number()); v != nil && v.Number() != 0 {
		detail.Reason = strings.ToUpper(codec.EnumName(v))
		if s := valueSurface(v); s != nil {
			detail.NextStep = s.GetNextStep()
			if c := s.GetDefaultCode(); c != surfacev1.Code_CODE_UNSPECIFIED {
				code = connect.Code(c)
			}
		}
	}
	if o.code != nil {
		code = *o.code
	}
	err := connect.NewError(code, msg).WithCause(o.cause)
	d, derr := connectproto.NewErrorDetail(detail)
	if derr != nil {
		// Marshalling a generated message with only string fields can't
		// fail; a failure is a broken build.
		panic("rpcerror: marshal ErrorDetail: " + derr.Error())
	}
	return err.WithDetail(d)
}

// valueSurface returns an enum value's steading.surface.v1.enum_value
// option, or nil.
func valueSurface(v protoreflect.EnumValueDescriptor) *surfacev1.EnumValueSurface {
	s, _ := proto.GetExtension(v.Options(), surfacev1.E_EnumValue).(*surfacev1.EnumValueSurface)
	return s
}

// From returns err as a *connect.Error. One passes through, wherever it is
// in err's chain; context cancellation and deadline errors become canceled
// and deadline_exceeded; anything else becomes internal with the message
// InternalMessage. The original error is kept as the cause, for the log.
func From(err error) *connect.Error {
	if err == nil {
		return nil
	}
	if ce, ok := errors.AsType[*connect.Error](err); ok && ce != nil {
		return ce
	}
	switch {
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, "canceled").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, "deadline exceeded").WithCause(err)
	}
	return connect.NewError(connect.CodeInternal, InternalMessage).WithCause(err)
}

// Cause returns the error that caused err, which only the log may record,
// or nil.
func Cause(err error) error {
	if ce := From(err); ce != nil {
		return ce.Unwrap()
	}
	return nil
}

// Detail returns err's ErrorDetail, or nil when it carries none.
func Detail(err error) *surfacev1.ErrorDetail {
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok || ce == nil {
		return nil
	}
	for _, d := range ce.Details() {
		m, derr := connectproto.UnmarshalErrorDetail(d)
		if derr != nil {
			continue
		}
		if detail, ok := m.(*surfacev1.ErrorDetail); ok {
			return detail
		}
	}
	return nil
}

// Reason returns err's reason as a short lower-case name, the codec's
// spelling, such as key_reused. It reports false when err carries no
// reason.
func Reason(err error) (string, bool) {
	d := Detail(err)
	if d == nil || d.GetReason() == "" {
		return "", false
	}
	return strings.ToLower(d.GetReason()), true
}
