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
