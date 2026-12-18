// Package storetest is the conformance suite every idempotency.Store
// passes. A store's own specs call Describe with a Subject: the store, and
// the transactions a caller would run with it. The suite checks the store
// directly, then drives idempotency.Interceptor in front of a handler whose
// side effect is a counter committed in the receipt's transaction.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"

	"github.com/steading-ai/workshop/idempotency"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

// Subject is a Store under test, with the transactions a caller runs.
type Subject struct {
	Store idempotency.Store
	// Commit runs one transaction holding receipt, when it isn't nil, and
	// an increment of the counter named effect. It fails, committing
	// nothing, when the store refuses the receipt.
	Commit func(ctx context.Context, receipt idempotency.Write, effect string) error
	// CommitFailing runs one transaction holding receipt and a write that
	// fails, so the store refuses the transaction for another reason.
	CommitFailing func(ctx context.Context, receipt idempotency.Write) error
	// Count returns how many committed transactions incremented effect.
	Count func(ctx context.Context, effect string) (int, error)
}

// principalHeader names the caller in the suite's requests.
const principalHeader = "Test-Principal"

// Describe registers the conformance specs for the Subject setup returns
// before each spec, carrying labels.
func Describe(name string, labels ginkgo.Labels, setup func(ctx context.Context) Subject) bool {
	return ginkgo.Describe(name, labels, func() {
		var s Subject

		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) { s = setup(ctx) })

		ginkgo.Describe("the store", func() {
			ginkgo.It("finds no receipt for a key never written", func(ctx ginkgo.SpecContext) {
				_, ok, err := s.Store.Lookup(ctx, key("never"))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(ok).To(gomega.BeFalse())
			})

			ginkgo.It("returns a committed receipt as written, to the second", func(ctx ginkgo.SpecContext) {
				k, hash, expires := key(unique()), [32]byte{1, 2, 3}, time.Now().Add(time.Hour).Truncate(time.Second)
				w, err := s.Store.ReceiptWrite(k, hash, []byte("response"), expires)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(s.Commit(ctx, w, unique())).To(gomega.Succeed())
				r, ok, err := s.Store.Lookup(ctx, k)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(ok).To(gomega.BeTrue())
				gomega.Expect(r.Hash).To(gomega.Equal(hash))
				gomega.Expect(r.Response).To(gomega.Equal([]byte("response")))
				gomega.Expect(r.ExpiresAt.Equal(expires)).To(gomega.BeTrue(), "expires %v, want %v", r.ExpiresAt, expires)
			})

			ginkgo.It("refuses a second receipt for a key, and the transaction holding it", func(ctx ginkgo.SpecContext) {
				k, effect := key(unique()), unique()
				first, err := s.Store.ReceiptWrite(k, [32]byte{1}, []byte("first"), time.Now().Add(time.Hour))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(s.Commit(ctx, first, effect)).To(gomega.Succeed())
				second, err := s.Store.ReceiptWrite(k, [32]byte{2}, []byte("second"), time.Now().Add(time.Hour))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(s.Commit(ctx, second, effect)).NotTo(gomega.Succeed())
				gomega.Expect(s.Count(ctx, effect)).To(gomega.Equal(1))
				r, _, err := s.Store.Lookup(ctx, k)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(r.Response).To(gomega.Equal([]byte("first")))
			})

			ginkgo.It("keeps keys apart that differ in any part, however the parts would join", func(ctx ginkgo.SpecContext) {
				id := unique()
				keys := []idempotency.Key{
					{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: id},
					{Principal: "q", Procedure: "/x.v1.S/Create", RequestID: id},
					{Principal: "p", Procedure: "/x.v1.S/Update", RequestID: id},
					{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: id + "x"},
					{Principal: "p|/x.v1.S/Create", Procedure: "", RequestID: id},
					{Principal: "p", Procedure: "/x.v1.S/Create|" + id, RequestID: ""},
				}
				for i, k := range keys {
					w, err := s.Store.ReceiptWrite(k, [32]byte{byte(i)}, []byte{byte(i)}, time.Now().Add(time.Hour))
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(s.Commit(ctx, w, unique())).To(gomega.Succeed(), "key %d", i)
				}
				for i, k := range keys {
					r, ok, err := s.Store.Lookup(ctx, k)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(ok).To(gomega.BeTrue())
					gomega.Expect(r.Response).To(gomega.Equal([]byte{byte(i)}), "key %d", i)
				}
			})

			ginkgo.It("leaves no receipt when the transaction holding it fails", func(ctx ginkgo.SpecContext) {
				k := key(unique())
				w, err := s.Store.ReceiptWrite(k, [32]byte{1}, []byte("r"), time.Now().Add(time.Hour))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(s.CommitFailing(ctx, w)).NotTo(gomega.Succeed())
				_, ok, err := s.Store.Lookup(ctx, k)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(ok).To(gomega.BeFalse())
			})
		})

		for _, mode := range modes {
			ginkgo.Describe("the interceptor in front of the store, "+mode.name, func() {
				var (
					svc    *service
					client *connect.Client
				)

				ginkgo.BeforeEach(func() {
					svc = &service{subject: s}
					client = svc.client(mode.opts...)
				})

				create := func(ctx context.Context, principal string, req *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
					return call(ctx, client, principal, req)
				}

				ginkgo.It("answers a repeat from the receipt without repeating the work", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					first, err := create(ctx, "p", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					again, err := create(ctx, "p", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(proto.Equal(first, again)).To(gomega.BeTrue())
					gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1))
				})

				ginkgo.It("refuses a changed request under a reused key as key_reused", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					_, err := create(ctx, "p", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					changed := proto.CloneOf(req)
					changed.Thing.Size = 7
					_, err = create(ctx, "p", changed)
					gomega.Expect(connect.CodeOf(err)).To(gomega.Equal(connect.CodeAlreadyExists))
					reason, _ := rpcerror.Reason(err)
					gomega.Expect(reason).To(gomega.Equal("key_reused"))
					gomega.Expect(rpcerror.Detail(err).GetNextStep()).To(gomega.ContainSubstring("send a new request_id"))
					gomega.Expect(err.Error()).NotTo(gomega.ContainSubstring(req.GetRequestId()))
				})

				ginkgo.It("does the work of 20 concurrent calls with one key once, and answers all 20 alike", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					const n = 20
					responses := make([][]byte, n)
					errs := make([]error, n)
					var wg sync.WaitGroup
					for i := range n {
						wg.Go(func() {
							res, err := create(ctx, "p", req)
							errs[i] = err
							responses[i], _ = proto.MarshalOptions{Deterministic: true}.Marshal(res)
						})
					}
					wg.Wait()
					for i := range n {
						gomega.Expect(errs[i]).NotTo(gomega.HaveOccurred(), "call %d", i)
						gomega.Expect(responses[i]).To(gomega.Equal(responses[0]), "call %d", i)
					}
					gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1))
				})

				ginkgo.It("runs the work again, under its own receipt, for the same key from another principal", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					fromP, err := create(ctx, "p", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					fromQ, err := create(ctx, "q", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(fromQ.GetThing().GetThingId()).NotTo(gomega.Equal(fromP.GetThing().GetThingId()))
					gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(2))
					again, err := create(ctx, "q", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(proto.Equal(again, fromQ)).To(gomega.BeTrue())
				})

				ginkgo.It("leaves no receipt when the handler's transaction fails, so a retry does the work", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					svc.failNext.Store(true)
					_, err := create(ctx, "p", req)
					gomega.Expect(err).To(gomega.HaveOccurred())
					_, ok, err := s.Store.Lookup(ctx, idempotency.Key{Principal: "p", Procedure: createSpec().Procedure, RequestID: req.GetRequestId()})
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(ok).To(gomega.BeFalse())
					_, err = create(ctx, "p", req)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1))
				})

				ginkgo.It("passes a request with no request_id through, doing the work each time", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					req.RequestId = ""
					for range 2 {
						_, err := create(ctx, "p", req)
						gomega.Expect(err).NotTo(gomega.HaveOccurred())
					}
					gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(2))
				})

				ginkgo.It("fails a handler that succeeds without committing a receipt", func(ctx ginkgo.SpecContext) {
					req := request(unique())
					svc.skipReceipt.Store(true)
					_, err := create(ctx, "p", req)
					gomega.Expect(connect.CodeOf(err)).To(gomega.Equal(connect.CodeInternal))
				})

				ginkgo.It("refuses a request_id from a call with no principal", func(ctx ginkgo.SpecContext) {
					_, err := create(ctx, "", request(unique()))
					gomega.Expect(connect.CodeOf(err)).To(gomega.Equal(connect.CodeUnauthenticated))
				})
			})
		}

		ginkgo.Describe("the interceptor as its hash key changes", func() {
			var svc *service
			ginkgo.BeforeEach(func() { svc = &service{subject: s} })

			// across sends a request through a server with before, then
			// the same request again through one with after.
			across := func(ctx context.Context, before, after []idempotency.Option) (*examplev1.CreateThingRequest, *examplev1.CreateThingResponse, *examplev1.CreateThingResponse, error) {
				req := request(unique())
				first, err := call(ctx, svc.client(before...), "p", req)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				again, err := call(ctx, svc.client(after...), "p", req)
				return req, first, again, err
			}
			keyed := func(key string, previous ...string) []idempotency.Option {
				var prev [][]byte
				for _, p := range previous {
					prev = append(prev, []byte(p))
				}
				return []idempotency.Option{idempotency.WithHashKey([]byte(key), prev...)}
			}

			ginkgo.It("writes the receipt with the request's hash under the key, never the unkeyed one", func(ctx ginkgo.SpecContext) {
				req := request(unique())
				_, err := call(ctx, svc.client(keyed("current", "old")...), "p", req)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				r, ok, err := s.Store.Lookup(ctx, idempotency.Key{Principal: "p", Procedure: createSpec().Procedure, RequestID: req.GetRequestId()})
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(ok).To(gomega.BeTrue())
				gomega.Expect(r.Hash).To(gomega.Equal(idempotency.KeyedHash([]byte("current"), createSpec().Procedure, req)))
				gomega.Expect(r.Hash).NotTo(gomega.Equal(idempotency.Hash(createSpec().Procedure, req)))
			})

			ginkgo.It("answers a repeat whose receipt was hashed before the key was set", func(ctx ginkgo.SpecContext) {
				req, first, again, err := across(ctx, nil, keyed("new"))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(proto.Equal(first, again)).To(gomega.BeTrue())
				gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1))
			})

			ginkgo.It("answers a repeat whose receipt was hashed under a previous key", func(ctx ginkgo.SpecContext) {
				req, first, again, err := across(ctx, keyed("old"), keyed("new", "old"))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(proto.Equal(first, again)).To(gomega.BeTrue())
				gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1))
			})

			ginkgo.It("refuses a changed request whose receipt was hashed under a previous key", func(ctx ginkgo.SpecContext) {
				req := request(unique())
				_, err := call(ctx, svc.client(keyed("old")...), "p", req)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				changed := proto.CloneOf(req)
				changed.Thing.Size = 7
				_, err = call(ctx, svc.client(keyed("new", "old")...), "p", changed)
				reason, _ := rpcerror.Reason(err)
				gomega.Expect(reason).To(gomega.Equal("key_reused"))
			})

			ginkgo.It("refuses a repeat whose receipt was hashed under a key no longer held, saying it may be one", func(ctx ginkgo.SpecContext) {
				req, _, _, err := across(ctx, keyed("old"), keyed("new"))
				reason, _ := rpcerror.Reason(err)
				gomega.Expect(reason).To(gomega.Equal("key_reused"))
				gomega.Expect(err.Error()).To(gomega.ContainSubstring("hashed under a key this server no longer holds"))
				gomega.Expect(s.Count(ctx, req.GetThing().GetTitle())).To(gomega.Equal(1), "the work isn't repeated")
			})
		})
	})
}

// modes are the ways the interceptor specs run: hashing each request
// with Hash, and under a key.
var modes = []struct {
	name string
	opts []idempotency.Option
}{
	{"hashing each request", nil},
	{"hashing each request under a key", []idempotency.Option{idempotency.WithHashKey([]byte("storetest key"))}},
}

// client calls a server running s's handler behind the interceptor, with
// opts, in front of its subject's store.
func (s *service) client(opts ...idempotency.Option) *connect.Client {
	principal := func(ctx context.Context) string {
		info, _ := connect.CallInfoForServerContext(ctx)
		return info.RequestHeader().Get(principalHeader)
	}
	server := connect.NewServer(idempotency.Interceptor(s.subject.Store, principal, opts...))
	server.Register(connect.Method{Spec: createSpec(), Handler: s.create})
	return connect.NewClient(connectinprocess.New(server))
}

// call sends req through client as principal, or as no one when it is
// empty.
func call(ctx context.Context, client *connect.Client, principal string, req *examplev1.CreateThingRequest) (*examplev1.CreateThingResponse, error) {
	ctx, info := connect.NewClientContext(ctx)
	if principal != "" {
		info.RequestHeader().Set(principalHeader, principal)
	}
	res := &examplev1.CreateThingResponse{}
	err := client.CallUnary(ctx, createSpec(), req, res)
	return res, err
}

// service is ThingService.CreateThing, whose side effect is the counter
// named by the thing's title.
type service struct {
	subject     Subject
	failNext    atomic.Bool
	skipReceipt atomic.Bool
}

func (s *service) create(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
	var req examplev1.CreateThingRequest
	if err := stream.Receive(&req); err != nil {
		return err
	}
	thing := proto.CloneOf(req.GetThing())
	thing.ThingId = unique()
	res := &examplev1.CreateThingResponse{Thing: thing}
	var receipt idempotency.Write
	if !s.skipReceipt.Swap(false) {
		var err error
		if receipt, _, err = idempotency.ReceiptFor(ctx, res); err != nil {
			return err
		}
	}
	if s.failNext.Swap(false) {
		return s.subject.CommitFailing(ctx, receipt)
	}
	if err := s.subject.Commit(ctx, receipt, thing.GetTitle()); err != nil {
		return err
	}
	return stream.Send(res)
}

func createSpec() connect.Spec {
	md := examplev1.File_example_v1_example_proto.Services().ByName("ThingService").Methods().ByName("CreateThing")
	return connect.Spec{
		StreamType: connect.StreamTypeUnary,
		Schema:     md,
		Procedure:  fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name()),
	}
}

func request(title string) *examplev1.CreateThingRequest {
	return &examplev1.CreateThingRequest{Thing: &examplev1.Thing{Title: title}, RequestId: unique()}
}

func key(id string) idempotency.Key {
	return idempotency.Key{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: id}
}

// unique returns a value no other call returns, so specs sharing a store
// never meet.
func unique() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
