package idempotency_test

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/idempotency"
	"github.com/steading-ai/workshop/idempotency/storetest"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

var _ = Describe("Hash", Label("unit"), func() {
	req := &examplev1.CreateThingRequest{
		Thing:     &examplev1.Thing{Title: "t", Attributes: map[string]string{"a": "1", "b": "2", "c": "3"}},
		RequestId: "k",
	}

	It("is the same for equal requests, whatever their map order", func() {
		for range 20 {
			Expect(idempotency.Hash("/x.v1.S/Create", req)).To(Equal(idempotency.Hash("/x.v1.S/Create", req)))
		}
	})

	It("differs between procedures and between requests", func() {
		other := &examplev1.CreateThingRequest{Thing: &examplev1.Thing{Title: "u"}, RequestId: "k"}
		Expect(idempotency.Hash("/x.v1.S/Create", req)).NotTo(Equal(idempotency.Hash("/x.v1.S/Update", req)))
		Expect(idempotency.Hash("/x.v1.S/Create", req)).NotTo(Equal(idempotency.Hash("/x.v1.S/Create", other)))
	})
})

var _ = Describe("KeyedHash", Label("unit"), func() {
	const procedure = "/x.v1.S/CreateSecret"
	// secret is a CreateSecretRequest with value in its INPUT_ONLY field.
	desc := secretRequest()
	secret := func(value string) proto.Message {
		m := dynamicpb.NewMessage(desc)
		m.Set(desc.Fields().ByName("request_id"), protoreflect.ValueOfString("k"))
		m.Set(desc.Fields().ByName("value"), protoreflect.ValueOfString(value))
		return m
	}

	It("is the same for equal requests under one key", func() {
		Expect(idempotency.KeyedHash([]byte("key"), procedure, secret("hunter2"))).To(Equal(idempotency.KeyedHash([]byte("key"), procedure, secret("hunter2"))))
	})

	It("differs between requests that differ only in an INPUT_ONLY field", func() {
		Expect(idempotency.KeyedHash([]byte("key"), procedure, secret("hunter2"))).NotTo(Equal(idempotency.KeyedHash([]byte("key"), procedure, secret("hunter3"))))
	})

	It("differs from the unkeyed hash, and between keys, so a reader without the key can't confirm a guess", func() {
		keyed := idempotency.KeyedHash([]byte("key"), procedure, secret("hunter2"))
		Expect(keyed).NotTo(Equal(idempotency.Hash(procedure, secret("hunter2"))))
		Expect(keyed).NotTo(Equal(idempotency.KeyedHash([]byte("other"), procedure, secret("hunter2"))))
	})

	It("differs between procedures", func() {
		Expect(idempotency.KeyedHash([]byte("key"), procedure, secret("v"))).NotTo(Equal(idempotency.KeyedHash([]byte("key"), "/x.v1.S/UpdateSecret", secret("v"))))
	})
})

var _ = Describe("WithHashKey", Label("unit"), func() {
	It("refuses an empty key, current or previous, when the interceptor is built", func() {
		principal := func(context.Context) string { return "p" }
		Expect(func() { idempotency.Interceptor(nil, principal, idempotency.WithHashKey(nil)) }).To(PanicWith(ContainSubstring("non-empty keys")))
		Expect(func() { idempotency.Interceptor(nil, principal, idempotency.WithHashKey([]byte("k"), []byte{})) }).To(PanicWith(ContainSubstring("non-empty keys")))
	})
})

// secretRequest is a message with a request_id and a value marked
// INPUT_ONLY, as a request carrying a secret has.
func secretRequest() protoreflect.MessageDescriptor {
	GinkgoHelper()
	inputOnly := &descriptorpb.FieldOptions{}
	proto.SetExtension(inputOnly, annotations.E_FieldBehavior, []annotations.FieldBehavior{annotations.FieldBehavior_INPUT_ONLY})
	f, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String("idempotency_secret_test.proto"),
		Package:    proto.String("idempotencytest.v1"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/api/field_behavior.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("CreateSecretRequest"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("request_id"), Number: proto.Int32(1), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: proto.String("requestId")},
				{Name: proto.String("value"), Number: proto.Int32(2), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: proto.String("value"), Options: inputOnly},
			},
		}},
	}, protoregistry.GlobalFiles)
	Expect(err).NotTo(HaveOccurred())
	md := f.Messages().ByName("CreateSecretRequest")
	behavior := proto.GetExtension(md.Fields().ByName("value").Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	Expect(behavior).To(ConsistOf(annotations.FieldBehavior_INPUT_ONLY))
	return md
}

var _ = Describe("ReceiptFor", Label("unit"), func() {
	It("reports no receipt outside the interceptor", func() {
		w, ok, err := idempotency.ReceiptFor(context.Background(), &examplev1.CreateThingResponse{})
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
		Expect(w).To(BeNil())
	})
})

var _ = storetest.Describe("an in-memory store", Label("unit"), func(context.Context) storetest.Subject {
	return newMemory(0).subject()
})

// Like DynamoDB, which refuses a transaction on an item another
// transaction holds, this store refuses a receipt while another commit of
// it is in flight, so racing calls fail before the winner's receipt exists.
var _ = storetest.Describe("an in-memory store whose commits take a while", Label("unit"), func(context.Context) storetest.Subject {
	return newMemory(30 * time.Millisecond).subject()
})

// memory is a Store whose transactions are a mutex, each commit taking
// delay with its receipt held in flight.
type memory struct {
	mu       sync.Mutex
	delay    time.Duration
	receipts map[idempotency.Key]idempotency.Receipt
	inFlight map[idempotency.Key]bool
	counts   map[string]int
}

func newMemory(delay time.Duration) *memory {
	return &memory{delay: delay, receipts: map[idempotency.Key]idempotency.Receipt{}, inFlight: map[idempotency.Key]bool{}, counts: map[string]int{}}
}

func (m *memory) subject() storetest.Subject {
	return storetest.Subject{Store: m, Commit: m.commit, CommitFailing: m.commitFailing, Count: m.count}
}

type memoryWrite struct {
	key     idempotency.Key
	receipt idempotency.Receipt
}

var (
	errExists   = errors.New("memory: a receipt exists for the key")
	errConflict = errors.New("memory: another commit holds the key")
)

func (m *memory) Lookup(_ context.Context, key idempotency.Key) (idempotency.Receipt, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.receipts[key]
	return r, ok, nil
}

func (m *memory) ReceiptWrite(key idempotency.Key, hash [32]byte, response []byte, expiresAt time.Time) (idempotency.Write, error) {
	return memoryWrite{key: key, receipt: idempotency.Receipt{Hash: hash, Response: response, ExpiresAt: expiresAt}}, nil
}

func (m *memory) commit(_ context.Context, w idempotency.Write, effect string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w == nil {
		m.counts[effect]++
		return nil
	}
	mw := w.(memoryWrite)
	if _, ok := m.receipts[mw.key]; ok {
		return errExists
	}
	if m.inFlight[mw.key] {
		return errConflict
	}
	if m.delay > 0 {
		m.inFlight[mw.key] = true
		m.mu.Unlock()
		time.Sleep(m.delay)
		m.mu.Lock()
		delete(m.inFlight, mw.key)
	}
	m.receipts[mw.key] = mw.receipt
	m.counts[effect]++
	return nil
}

func (m *memory) commitFailing(context.Context, idempotency.Write) error {
	return errors.New("memory: the transaction failed")
}

func (m *memory) count(_ context.Context, effect string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counts[effect], nil
}
