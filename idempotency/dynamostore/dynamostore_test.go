package dynamostore_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/idempotency"
	"github.com/steading-ai/workshop/idempotency/dynamostore"
	"github.com/steading-ai/workshop/idempotency/storetest"
	"github.com/steading-ai/workshop/testkit"
)

var _ = Describe("Key", Label(testkit.Unit), func() {
	It("is receipt# and a base64 SHA-256, and never shares one key's parts with another's", func() {
		a := dynamostore.Key(idempotency.Key{Principal: "p|/x.v1.S/Create", Procedure: "", RequestID: "k"})
		b := dynamostore.Key(idempotency.Key{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: "k"})
		Expect(a).To(MatchRegexp(`^receipt#[A-Za-z0-9+/]{43}=$`))
		Expect(a).NotTo(Equal(b))
		Expect(a).NotTo(ContainSubstring("k"))
	})
})

var _ = Describe("ReceiptWrite", Label(testkit.Unit), func() {
	store := dynamostore.New(nil, "receipts")
	key := idempotency.Key{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: "k"}

	It("is a Put conditioned on no receipt, expiring at the given second", func() {
		w, err := store.ReceiptWrite(key, [32]byte{1}, []byte("r"), time.Unix(1700000000, 0))
		Expect(err).NotTo(HaveOccurred())
		item, err := dynamostore.TransactItem(w)
		Expect(err).NotTo(HaveOccurred())
		Expect(aws.ToString(item.Put.TableName)).To(Equal("receipts"))
		Expect(aws.ToString(item.Put.ConditionExpression)).To(Equal("attribute_not_exists(#pk)"))
		Expect(item.Put.Item).To(HaveKeyWithValue(dynamostore.Expiry, &types.AttributeValueMemberN{Value: "1700000000"}))
	})

	It("refuses a response over MaxResponse rather than truncating it", func() {
		_, err := store.ReceiptWrite(key, [32]byte{}, make([]byte, dynamostore.MaxResponse+1), time.Now())
		Expect(err).To(MatchError(dynamostore.ErrTooLarge))
		_, err = store.ReceiptWrite(key, [32]byte{}, make([]byte, dynamostore.MaxResponse), time.Now())
		Expect(err).NotTo(HaveOccurred())
	})

	It("refuses to unwrap a write another store made", func() {
		_, err := dynamostore.TransactItem("not a receipt")
		Expect(err).To(HaveOccurred())
	})
})

// DynamoDB Local serialises transactions and never answers
// TransactionConflict, so this run shows the store's conditions and the
// interceptor's replay against the real API, not how DynamoDB itself
// refuses a transaction while another holds the receipt; idempotency's
// unit specs simulate that with a store whose commits take a while.
var _ = Describe("against DynamoDB Local", Ordered, Label(testkit.Integration), func() {
	var client *dynamodb.Client
	table := "receipts"

	BeforeAll(func(ctx SpecContext) {
		testkit.RequireRuntime()
		c := testkit.Up(ctx, testkit.File("dynamodb.yaml"), testkit.Options{Project: testkit.RunName("dynamostore")})
		client = dynamodb.New(dynamodb.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String(fmt.Sprintf("http://127.0.0.1:%d", c.Port("dynamodb", 8000))),
			Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "local", SecretAccessKey: "local"}, nil
			}),
		})
		_, err := client.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName:            aws.String(table),
			BillingMode:          types.BillingModePayPerRequest,
			AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String(dynamostore.PartitionKey), AttributeType: types.ScalarAttributeTypeS}},
			KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String(dynamostore.PartitionKey), KeyType: types.KeyTypeHash}},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	storetest.Describe("the DynamoDB store", Label(testkit.Integration), func(context.Context) storetest.Subject {
		store := dynamostore.New(client, table)
		effect := func(name string) map[string]types.AttributeValue {
			return map[string]types.AttributeValue{dynamostore.PartitionKey: &types.AttributeValueMemberS{Value: "effect#" + name}}
		}
		transact := func(ctx context.Context, receipt idempotency.Write, other types.TransactWriteItem) error {
			items := []types.TransactWriteItem{other}
			if receipt != nil {
				item, err := dynamostore.TransactItem(receipt)
				if err != nil {
					return err
				}
				items = append(items, item)
			}
			_, err := client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
			return err
		}
		return storetest.Subject{
			Store: store,
			Commit: func(ctx context.Context, receipt idempotency.Write, name string) error {
				return transact(ctx, receipt, types.TransactWriteItem{Update: &types.Update{
					TableName:                 aws.String(table),
					Key:                       effect(name),
					UpdateExpression:          aws.String("ADD n :one"),
					ExpressionAttributeValues: map[string]types.AttributeValue{":one": &types.AttributeValueMemberN{Value: "1"}},
				}})
			},
			CommitFailing: func(ctx context.Context, receipt idempotency.Write) error {
				return transact(ctx, receipt, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
					TableName:                aws.String(table),
					Key:                      effect("never-written"),
					ConditionExpression:      aws.String("attribute_exists(#pk)"),
					ExpressionAttributeNames: map[string]string{"#pk": dynamostore.PartitionKey},
				}})
			},
			Count: func(ctx context.Context, name string) (int, error) {
				out, err := client.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(table), Key: effect(name), ConsistentRead: aws.Bool(true)})
				if err != nil || out.Item == nil {
					return 0, err
				}
				n, ok := out.Item["n"].(*types.AttributeValueMemberN)
				if !ok {
					return 0, errors.New("the effect counter isn't a number")
				}
				var count int
				_, err = fmt.Sscan(n.Value, &count)
				return count, err
			},
		}
	})

	It("refuses a transaction whose receipt exists, naming the condition", func(ctx SpecContext) {
		store := dynamostore.New(client, table)
		key := idempotency.Key{Principal: "p", Procedure: "/x.v1.S/Create", RequestID: "twice"}
		for i := range 2 {
			w, err := store.ReceiptWrite(key, [32]byte{}, []byte("r"), time.Now().Add(time.Hour))
			Expect(err).NotTo(HaveOccurred())
			item, _ := dynamostore.TransactItem(w)
			_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{item}})
			if i == 0 {
				Expect(err).NotTo(HaveOccurred())
				continue
			}
			var cancelled *types.TransactionCanceledException
			Expect(errors.As(err, &cancelled)).To(BeTrue(), "%v", err)
			Expect(strings.Join(reasons(cancelled), ",")).To(Equal("ConditionalCheckFailed"))
		}
	})
})

func reasons(e *types.TransactionCanceledException) []string {
	var out []string
	for _, r := range e.CancellationReasons {
		out = append(out, aws.ToString(r.Code))
	}
	return out
}
