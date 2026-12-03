// Package dynamostore keeps idempotency receipts in a DynamoDB table.
//
// The table is the caller's: its partition key is the string attribute
// "pk", with no sort key, and its time-to-live attribute should be
// "expires_at" so DynamoDB deletes receipts once they expire. Expiry only
// bounds storage: a receipt still in the table is honoured.
//
// A receipt's ReceiptWrite is a TransactWriteItem, a Put conditioned on no
// receipt existing, that the caller adds to the TransactWriteItems doing
// its work; TransactItem unwraps it. DynamoDB limits a transaction to 100
// items and 4 MB and an item to 400 KB
// (https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/Constraints.html),
// so a response over MaxResponse is refused rather than stored.
package dynamostore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/steading-ai/workshop/idempotency"
)

// The table's attributes.
const (
	PartitionKey = "pk"
	Expiry       = "expires_at"
	hashAttr     = "hash"
	responseAttr = "response"
)

// MaxResponse is the largest response, in bytes, a receipt holds.
const MaxResponse = 350 * 1024

// ErrTooLarge is returned by ReceiptWrite for a response over MaxResponse.
var ErrTooLarge = errors.New("dynamostore: the response is over MaxResponse, too large for a receipt")

// Client is the part of *dynamodb.Client the store uses.
type Client interface {
	GetItem(ctx context.Context, in *dynamodb.GetItemInput, opts ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
}

// Store keeps receipts in one table.
type Store struct {
	client Client
	table  string
}

var _ idempotency.Store = (*Store)(nil)

// New returns a Store on table.
func New(client Client, table string) *Store { return &Store{client: client, table: table} }

// Key returns the partition key of key's receipt: "receipt#" and the
// base64 SHA-256 of the key's parts, each prefixed with its length so no
// two keys share one.
func Key(key idempotency.Key) string {
	h := sha256.New()
	for _, part := range []string{key.Principal, key.Procedure, key.RequestID} {
		h.Write([]byte(strconv.Itoa(len(part)) + ":" + part))
	}
	return "receipt#" + base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// Lookup reads key's receipt with a strongly consistent read.
func (s *Store) Lookup(ctx context.Context, key idempotency.Key) (idempotency.Receipt, bool, error) {
	out, err := s.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		Key:            map[string]types.AttributeValue{PartitionKey: &types.AttributeValueMemberS{Value: Key(key)}},
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return idempotency.Receipt{}, false, fmt.Errorf("dynamostore: get receipt: %w", err)
	}
	if out.Item == nil {
		return idempotency.Receipt{}, false, nil
	}
	return decode(out.Item)
}

// ReceiptWrite returns the Put creating key's receipt, conditioned on none
// existing, as a types.TransactWriteItem.
func (s *Store) ReceiptWrite(key idempotency.Key, hash [32]byte, response []byte, expiresAt time.Time) (idempotency.Write, error) {
	if len(response) > MaxResponse {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(response))
	}
	return types.TransactWriteItem{Put: &types.Put{
		TableName: aws.String(s.table),
		Item: map[string]types.AttributeValue{
			PartitionKey: &types.AttributeValueMemberS{Value: Key(key)},
			hashAttr:     &types.AttributeValueMemberB{Value: hash[:]},
			responseAttr: &types.AttributeValueMemberB{Value: response},
			Expiry:       &types.AttributeValueMemberN{Value: strconv.FormatInt(expiresAt.Unix(), 10)},
		},
		ConditionExpression:      aws.String("attribute_not_exists(#pk)"),
		ExpressionAttributeNames: map[string]string{"#pk": PartitionKey},
	}}, nil
}

// TransactItem returns the transaction item a Store's ReceiptWrite made.
func TransactItem(w idempotency.Write) (types.TransactWriteItem, error) {
	item, ok := w.(types.TransactWriteItem)
	if !ok {
		return types.TransactWriteItem{}, fmt.Errorf("dynamostore: %T is not a receipt this package made", w)
	}
	return item, nil
}

func decode(item map[string]types.AttributeValue) (idempotency.Receipt, bool, error) {
	hash, okH := item[hashAttr].(*types.AttributeValueMemberB)
	response, okR := item[responseAttr].(*types.AttributeValueMemberB)
	expiry, okE := item[Expiry].(*types.AttributeValueMemberN)
	if !okH || !okR || !okE || len(hash.Value) != sha256.Size {
		return idempotency.Receipt{}, false, errors.New("dynamostore: a receipt item is missing an attribute or has the wrong type")
	}
	secs, err := strconv.ParseInt(expiry.Value, 10, 64)
	if err != nil {
		return idempotency.Receipt{}, false, fmt.Errorf("dynamostore: a receipt's %s: %w", Expiry, err)
	}
	r := idempotency.Receipt{Response: response.Value, ExpiresAt: time.Unix(secs, 0)}
	copy(r.Hash[:], hash.Value)
	return r, true, nil
}
