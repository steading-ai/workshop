// Package idempotency makes a mutating unary Connect RPC take effect at most
// once per idempotency key (WR10 in docs/requirements.md, decision 4 in
// docs/adr/0002-api-conventions.md).
//
// A receipt is keyed by the caller's principal, the procedure and the
// request's request_id, and holds the response's bytes and a hash of the
// request: its SHA-256, or its HMAC under WithHashKey's key. A repeat with
// the same hash gets the stored response; one with a different hash is
// refused as key_reused. Scoping by principal
// keeps one caller from replaying another's response.
//
// The receipt is written in the mutation's own transaction: Interceptor
// hands the handler a pending receipt, and the handler adds ReceiptFor's
// Write to the transaction that does the work. Work that fails leaves no
// receipt. Racing calls with one key all run the handler, but only one
// transaction commits, so only the work inside that transaction happens
// once; anything the handler does outside it, such as calling another
// service, happens once per call. The interceptor answers the losers from
// the winner's receipt, or, if the winner hasn't committed by the time it
// has looked a few times, with the loser's own error, which the caller
// retries.
//
// The request hash uses protobuf's deterministic encoding, which is stable
// within one build but not promised across protobuf releases: a retry
// served by a build with a different encoding may be refused as
// key_reused.
//
// The request_id value is never logged or put in an error (WR9).
package idempotency

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"hash"
	"time"

	"google.golang.org/protobuf/proto"
)

// Key identifies a receipt.
type Key struct {
	Principal string
	Procedure string
	RequestID string
}

// Receipt is what a Store holds for a Key.
type Receipt struct {
	// Hash is the request's Hash, or its KeyedHash under the
	// interceptor's hash key.
	Hash [32]byte
	// Response is the response's deterministic protobuf encoding.
	Response []byte
	// ExpiresAt is when the store may delete the receipt. It only bounds
	// storage: a receipt the store still holds is honoured.
	ExpiresAt time.Time
}

// Write is a receipt waiting to be committed. Its concrete type belongs to
// the Store that made it, such as a DynamoDB transaction item; the caller
// adds it to the transaction that does the work.
type Write any

// Store keeps receipts.
type Store interface {
	// Lookup returns the receipt for key, reading the latest committed
	// state, and false when there is none.
	Lookup(ctx context.Context, key Key) (Receipt, bool, error)
	// ReceiptWrite returns a write that creates key's receipt only if none
	// exists, so the transaction holding it fails when another committed
	// first. It refuses a response the store can't hold.
	ReceiptWrite(key Key, hash [32]byte, response []byte, expiresAt time.Time) (Write, error)
}

// Hash returns the SHA-256 of the procedure name and the request's
// deterministic protobuf encoding.
func Hash(procedure string, req proto.Message) [32]byte {
	return sum(sha256.New(), procedure, encode(req))
}

// KeyedHash returns the HMAC-SHA-256, under key, of what Hash hashes. A
// reader of a receipt who doesn't hold key can't confirm a guess at a
// field of the request, a secret among them, by hashing candidates, as an
// unkeyed Hash lets them (WithHashKey).
func KeyedHash(key []byte, procedure string, req proto.Message) [32]byte {
	return sum(hmac.New(sha256.New, key), procedure, encode(req))
}

// encode is req's deterministic protobuf encoding.
func encode(req proto.Message) []byte {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		// A message that decoded from the wire re-encodes; failing here
		// is a broken message type.
		panic("idempotency: marshal request: " + err.Error())
	}
	return data
}

// sum is h of the procedure name and a request's encoding data.
func sum(h hash.Hash, procedure string, data []byte) [32]byte {
	h.Write([]byte(procedure))
	h.Write([]byte{0})
	h.Write(data)
	var out [32]byte
	h.Sum(out[:0])
	return out
}
