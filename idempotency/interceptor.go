package idempotency

import (
	"bytes"
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

// RequestIDField is the request field that carries the idempotency key.
const RequestIDField = "request_id"

// DefaultTTL is how long a receipt is kept unless WithTTL says otherwise.
const DefaultTTL = 24 * time.Hour

// Option adjusts Interceptor.
type Option func(*config)

type config struct {
	ttl time.Duration
	now func() time.Time
}

// WithTTL sets how long the store keeps a receipt, and so how long a
// repeat is answered from it.
func WithTTL(d time.Duration) Option { return func(c *config) { c.ttl = d } }

// Interceptor serves unary calls whose request has a non-empty request_id
// from receipts in store. principalFrom names the authenticated caller; a
// call it returns no principal for is refused as unauthenticated.
//
// For such a call the interceptor reads the request, then:
//   - with a receipt of the same hash, sends the stored response without
//     calling the handler;
//   - with a receipt of a different hash, fails with reason key_reused;
//   - with none, calls the handler with a pending receipt in its context
//     (see ReceiptFor). When the handler fails and a receipt has since
//     appeared, another call with the key committed first, and the
//     interceptor answers from that receipt instead.
//
// Streaming calls, requests without a request_id field and requests that
// leave it empty pass through.
func Interceptor(store Store, principalFrom func(context.Context) string, opts ...Option) connect.ServerInterceptor {
	c := config{ttl: DefaultTTL, now: time.Now}
	for _, opt := range opts {
		opt(&c)
	}
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			md, ok := spec.Schema.(protoreflect.MethodDescriptor)
			if !ok || spec.StreamType != connect.StreamTypeUnary {
				return next(ctx, spec, stream)
			}
			field := md.Input().Fields().ByName(RequestIDField)
			if field == nil || field.Kind() != protoreflect.StringKind || field.Cardinality() == protoreflect.Repeated {
				return next(ctx, spec, stream)
			}
			req, err := newMessage(md.Input())
			if err != nil {
				return err
			}
			if err := stream.Receive(req); err != nil {
				return err
			}
			replay := &replayStream{ServerStream: stream, req: req}
			id := req.ProtoReflect().Get(field).String()
			if id == "" {
				return next(ctx, spec, replay)
			}
			principal := principalFrom(ctx)
			if principal == "" {
				return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_UNAUTHENTICATED, "the call names no principal to scope its request_id to")
			}
			key := Key{Principal: principal, Procedure: spec.Procedure, RequestID: id}
			hash := Hash(spec.Procedure, req)
			call := call{store: store, key: key, hash: hash, output: md.Output(), stream: stream}
			if done, err := call.answer(ctx); done || err != nil {
				return err
			}
			p := &Pending{store: store, key: key, hash: hash, expiresAt: c.now().Add(c.ttl)}
			herr := next(context.WithValue(ctx, pendingKey{}, p), spec, replay)
			if herr == nil {
				return nil
			}
			if done, err := call.answer(ctx); done {
				return err
			}
			return herr
		}
	}
}

// call is one intercepted call with a request_id.
type call struct {
	store  Store
	key    Key
	hash   [32]byte
	output protoreflect.MessageDescriptor
	stream connect.ServerStream
}

// answer answers the call from its receipt, reporting false when there is
// none. A lookup error is returned with done false, so a caller retrying
// the lookup after a handler error keeps the handler's error.
func (c call) answer(ctx context.Context) (done bool, err error) {
	r, ok, err := c.store.Lookup(ctx, c.key)
	if err != nil {
		return false, rpcerror.From(err)
	}
	if !ok {
		return false, nil
	}
	if !bytes.Equal(r.Hash[:], c.hash[:]) {
		return true, rpcerror.New(surfacev1.CommonReason_COMMON_REASON_KEY_REUSED, "request_id was used with another request",
			rpcerror.WithMetadata("request_id_field", RequestIDField))
	}
	res, err := newMessage(c.output)
	if err != nil {
		return true, err
	}
	if err := proto.Unmarshal(r.Response, res); err != nil {
		return true, rpcerror.From(err)
	}
	return true, c.stream.Send(res)
}

// newMessage returns an empty message of the generated type for desc.
func newMessage(desc protoreflect.MessageDescriptor) (proto.Message, error) {
	mt, err := protoregistry.GlobalTypes.FindMessageByName(desc.FullName())
	if err != nil {
		return nil, rpcerror.From(err)
	}
	return mt.New().Interface(), nil
}

// replayStream gives the handler the request the interceptor already read,
// then reads on from the stream.
type replayStream struct {
	connect.ServerStream
	req proto.Message
}

func (s *replayStream) Receive(msg any) error {
	if s.req == nil {
		return s.ServerStream.Receive(msg)
	}
	dst, ok := msg.(proto.Message)
	if !ok {
		return rpcerror.From(errors.New("idempotency: the handler received into a non-protobuf message"))
	}
	proto.Reset(dst)
	proto.Merge(dst, s.req)
	s.req = nil
	return nil
}

// Pending is the receipt a handler commits with its work.
type Pending struct {
	store     Store
	key       Key
	hash      [32]byte
	expiresAt time.Time
}

type pendingKey struct{}

// ReceiptFor returns the write that commits the call's receipt with
// response, which the handler adds to the transaction that does its work
// and then sends as its response. It reports false when the call needs no
// receipt: Interceptor isn't installed, or the request left request_id
// empty.
func ReceiptFor(ctx context.Context, response proto.Message) (Write, bool, error) {
	p, ok := ctx.Value(pendingKey{}).(*Pending)
	if !ok {
		return nil, false, nil
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(response)
	if err != nil {
		return nil, false, err
	}
	w, err := p.store.ReceiptWrite(p.key, p.hash, data, p.expiresAt)
	if err != nil {
		return nil, false, err
	}
	return w, true, nil
}
