package idempotency

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"slices"
	"sync/atomic"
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
	ttl      time.Duration
	keyed    bool
	key      []byte
	previous [][]byte
}

// WithTTL sets how long the store keeps a receipt, and so how long a
// repeat is answered from it.
func WithTTL(d time.Duration) Option { return func(c *config) { c.ttl = d } }

// WithHashKey hashes each request under key (KeyedHash) in place of Hash,
// for requests that carry a secret, such as a field marked INPUT_ONLY: an
// unkeyed hash in a receipt lets anyone who can read the store confirm a
// guess at the secret offline. Keep key from the store's readers. A
// repeat with the same request still matches its receipt, and one with
// any field changed is still refused as key_reused.
//
// A receipt doesn't record the key it was hashed under, so a repeat also
// matches a receipt hashed under any of previous, or by Hash, as receipts
// written before a key was set are: rotate by setting the new key with
// the old one in previous, and drop the old one once the receipts it
// hashed have expired (WithTTL). A repeat whose receipt was hashed under a
// key the server no longer holds is refused as key_reused, with a message
// that says it may be such a repeat, and the caller's only recourse is a
// new request_id, which does the work again. The hash keeps a secret from
// the store's readers; it doesn't guard receipts against its writers.
// Interceptor panics given an empty key.
func WithHashKey(key []byte, previous ...[]byte) Option {
	key = bytes.Clone(key)
	previous = slices.Clone(previous)
	for i, k := range previous {
		previous[i] = bytes.Clone(k)
	}
	return func(c *config) { c.keyed, c.key, c.previous = true, key, previous }
}

// hash is the hash a receipt for a request to procedure, encoded as data,
// is written with.
func (c config) hash(procedure string, data []byte) [32]byte {
	if !c.keyed {
		return sum(sha256.New(), procedure, data)
	}
	return sum(hmac.New(sha256.New, c.key), procedure, data)
}

// earlier reports whether h is the hash of a request to procedure,
// encoded as data, under a key a receipt for it may have been written
// with before the current one: by Hash, or under a previous key.
func (c config) earlier(h [32]byte, procedure string, data []byte) bool {
	if !c.keyed {
		return false
	}
	if h == sum(sha256.New(), procedure, data) {
		return true
	}
	return slices.ContainsFunc(c.previous, func(k []byte) bool { return h == sum(hmac.New(sha256.New, k), procedure, data) })
}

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
// A handler that succeeds without asking ReceiptFor for its receipt fails
// with code internal, since its work had no receipt and a retry would
// repeat it.
//
// Streaming calls, requests without a request_id field and requests that
// leave it empty pass through. The request and response types must be
// registered in protoregistry.GlobalTypes, as generated types are.
func Interceptor(store Store, principalFrom func(context.Context) string, opts ...Option) connect.ServerInterceptor {
	c := config{ttl: DefaultTTL}
	for _, opt := range opts {
		opt(&c)
	}
	if c.keyed && (len(c.key) == 0 || slices.ContainsFunc(c.previous, func(k []byte) bool { return len(k) == 0 })) {
		panic("idempotency: WithHashKey needs non-empty keys")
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
			data := encode(req)
			hash := c.hash(spec.Procedure, data)
			call := call{store: store, key: key, hash: hash, earlier: func(h [32]byte) bool { return c.earlier(h, spec.Procedure, data) }, output: md.Output(), stream: stream}
			if done, err := call.answer(ctx); done || err != nil {
				return err
			}
			p := &Pending{store: store, key: key, hash: hash, expiresAt: time.Now().Add(c.ttl)}
			herr := next(context.WithValue(ctx, pendingKey{}, p), spec, replay)
			if herr == nil {
				if !p.asked.Load() {
					return rpcerror.From(errors.New("idempotency: " + spec.Procedure + " succeeded without committing a receipt from ReceiptFor"))
				}
				return nil
			}
			// Another call with the key may have committed first, or may
			// still be committing: a store can refuse this call's
			// transaction while the winner's is in flight.
			for _, wait := range retryWaits {
				if done, err := call.answer(ctx); done {
					return err
				}
				select {
				case <-ctx.Done():
					return herr
				case <-time.After(wait):
				}
			}
			if done, err := call.answer(ctx); done {
				return err
			}
			return herr
		}
	}
}

// retryWaits are the pauses between looks for the winner's receipt after
// the handler fails.
var retryWaits = []time.Duration{20 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond}

// call is one intercepted call with a request_id.
type call struct {
	store Store
	key   Key
	hash  [32]byte
	// earlier reports a hash of the request under a key it may have been
	// hashed with before (config.earlier).
	earlier func([32]byte) bool
	output  protoreflect.MessageDescriptor
	stream  connect.ServerStream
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
	if r.Hash != c.hash && !c.earlier(r.Hash) {
		return true, rpcerror.New(surfacev1.CommonReason_COMMON_REASON_KEY_REUSED, "request_id was used with another request, or with this one hashed under a key this server no longer holds",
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
	asked     atomic.Bool
	store     Store
	key       Key
	hash      [32]byte
	expiresAt time.Time
}

type pendingKey struct{}

// ReceiptFor returns the write that commits the call's receipt with
// response. The handler adds it to the same transaction that does its
// work, then sends response: a receipt committed apart from the work
// doesn't make the work happen once. It reports false when the call needs no
// receipt: Interceptor isn't installed, or the request left request_id
// empty.
func ReceiptFor(ctx context.Context, response proto.Message) (Write, bool, error) {
	p, ok := ctx.Value(pendingKey{}).(*Pending)
	if !ok {
		return nil, false, nil
	}
	p.asked.Store(true)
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
