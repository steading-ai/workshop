package codec_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os/exec"
	"strings"

	"connectrpc.com/connect/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/steading-ai/workshop/codec"
	"github.com/steading-ai/workshop/codec/internal/testpb"
)

func decode(c *codec.Codec, data string) (*testpb.Task, error) {
	var m testpb.Task
	err := c.UnmarshalRead(context.Background(), strings.NewReader(data), &m)
	return &m, err
}

var _ = Describe("Enums", Label("unit"), func() {
	It("marshals a value in its short form", func() {
		out, err := codec.Marshal(&testpb.Task{Priority: testpb.Priority_PRIORITY_P2})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"priority":"p2"}`))
	})

	DescribeTable("reads the short, full and numeric spellings",
		func(data string) {
			var m testpb.Task
			Expect(codec.Unmarshal([]byte(data), &m)).To(Succeed())
			Expect(proto.Equal(&m, &testpb.Task{Priority: testpb.Priority_PRIORITY_P2})).To(BeTrue())
		},
		Entry("short", `{"priority":"p2"}`),
		Entry("full", `{"priority":"PRIORITY_P2"}`),
		Entry("number", `{"priority":3}`),
	)

	It("names the field and the legal short values for a bad value", func() {
		var m testpb.Task
		err := codec.Unmarshal([]byte(`{"priority":"urgent"}`), &m)
		var cerr *codec.Error
		Expect(errors.As(err, &cerr)).To(BeTrue())
		Expect(cerr.Path).To(Equal("priority"))
		Expect(cerr.Message).To(ContainSubstring("p0, p1, p2, p3, p4"))
		Expect(cerr.Message).NotTo(ContainSubstring("unspecified"))
	})

	It("names the path of a value nested in a list", func() {
		var m testpb.Task
		err := codec.Unmarshal([]byte(`{"child":{"priorities":["p1","nope"]}}`), &m)
		Expect(err).To(MatchError(HavePrefix("child.priorities[1]: ")))
	})

	It("writes enum short forms in lists and map values", func() {
		out, err := codec.Marshal(&testpb.Task{
			Priorities: []testpb.Priority{testpb.Priority_PRIORITY_P0, testpb.Priority_PRIORITY_P4},
			ByOwner:    map[string]testpb.Priority{"b": testpb.Priority_PRIORITY_P1, "a": testpb.Priority_PRIORITY_P3},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"priorities":["p0","p4"],"by_owner":{"a":"p3","b":"p1"}}`))
	})
})

var _ = Describe("Enum names", Label("unit"), func() {
	It("strip a multi-word prefix with an acronym", func() {
		out, err := codec.Marshal(&testpb.Task{Method: testpb.HTTPMethod_HTTP_METHOD_POST_FORM})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"method":"post_form"}`))
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"method":"get"}`), &m)).To(Succeed())
		Expect(m.GetMethod()).To(Equal(testpb.HTTPMethod_HTTP_METHOD_GET))
	})

	It("writes and reads back a number an open enum doesn't name", func() {
		in := &testpb.Task{Priority: 99}
		out, err := codec.Marshal(in)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"priority":99}`))
		var m testpb.Task
		Expect(codec.Unmarshal(out, &m)).To(Succeed())
		Expect(proto.Equal(&m, in)).To(BeTrue())
	})

	It("reads the unspecified value by name but doesn't offer it", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"fallback":"unspecified"}`), &m)).To(Succeed())
		Expect(m.Fallback).NotTo(BeNil())
		err := codec.Unmarshal([]byte(`{"priority":"nope"}`), &m)
		Expect(err).NotTo(MatchError(ContainSubstring("unspecified")))
	})
})

var _ = Describe("Strictness", Label("unit"), func() {
	DescribeTable("refuses, in both modes,",
		func(data, want string) {
			for _, unmarshal := range []func([]byte, proto.Message) error{codec.Unmarshal, codec.UnmarshalLenient} {
				var m testpb.Task
				Expect(unmarshal([]byte(data), &m)).To(MatchError(ContainSubstring(want)))
			}
		},
		Entry("null in a list", `{"labels":[null]}`, "labels[0]: want a value, got null"),
		Entry("null in a field mask", `{"update_mask":[null]}`, "update_mask[0]"),
		Entry("null as a map value", `{"by_id":{"1":null}}`, "got null"),
		Entry("null for an enum element", `{"priorities":[null]}`, "priorities[0]"),
		Entry("null in a nested message's list", `{"children":[{"labels":[null]}]}`, "children[0].labels[0]"),
		Entry("two keys for one map entry", `{"by_id":{"1":"a","01":"b"}}`, "same key"),
		Entry("a hex integer", `{"size":"0x1p4"}`, "invalid number"),
		Entry("a signed integer string", `{"size":"+5"}`, "invalid number"),
		Entry("Go's spelling of infinity", `{"ratio":"inf"}`, "invalid number"),
		Entry("Go's spelling of NaN", `{"ratio":"nan"}`, "invalid number"),
		Entry("deep nesting", strings.Repeat(`{"child":`, 101)+`{}`+strings.Repeat(`}`, 101), "nested more than 100"),
	)

	It("skips a null field as unset", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"name":null,"child":null}`), &m)).To(Succeed())
		Expect(proto.Equal(&m, &testpb.Task{})).To(BeTrue())
	})

	It("reads base64 in standard and URL-safe forms, padded or not", func() {
		for _, s := range []string{`"-_8="`, `"-_8"`, `"+/8="`, `"+/8"`} {
			var m testpb.Task
			Expect(codec.Unmarshal([]byte(`{"blob":`+s+`}`), &m)).To(Succeed())
			Expect(m.GetBlob()).To(Equal([]byte{0xfb, 0xff}))
		}
	})

	It("reads integers in exponent form only when whole", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"size":1.5e3}`), &m)).To(Succeed())
		Expect(m.GetSize()).To(Equal(int64(1500)))
		Expect(codec.Unmarshal([]byte(`{"size":1.5}`), &m)).To(MatchError(ContainSubstring("invalid integer")))
	})

	It("refuses an unknown field inside a well-known type only when strict", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"created_at":"not a time"}`), &m)).To(MatchError(HavePrefix("created_at: ")))
		Expect(codec.Unmarshal([]byte(`{"meta":{"anything":{"goes":1}}}`), &m)).To(Succeed())
	})

	It("writes well-known types compactly", func() {
		out, err := codec.Marshal(&testpb.Task{Meta: &structpb.Struct{Fields: map[string]*structpb.Value{"a": structpb.NewNumberValue(1)}}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"meta":{"a":1}}`))
	})
})

var _ = Describe("Field names and masks", Label("unit"), func() {
	It("keeps proto field names", func() {
		out, err := codec.Marshal(&testpb.Task{UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name", "child.by_owner"}}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"update_mask":["name","child.by_owner"]}`))
	})

	It("refuses the JSON camel-case name", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"updateMask":["name"]}`), &m)).To(MatchError(ContainSubstring(`unknown field "updateMask"`)))
	})

	It("reads a field mask from an array", func() {
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(`{"update_mask":["name","priority"]}`), &m)).To(Succeed())
		Expect(m.GetUpdateMask().GetPaths()).To(Equal([]string{"name", "priority"}))
	})
})

var _ = Describe("MarshalNumeric", Label("unit"), func() {
	DescribeTable("int64",
		func(v int64, want string) { Expect(string(codec.MarshalNumeric(v))).To(Equal(want)) },
		Entry("small", int64(42), `42`),
		Entry("2^53", int64(1)<<53, `9007199254740992`),
		Entry("2^53+1", int64(1)<<53+1, `"9007199254740993"`),
		Entry("min", int64(math.MinInt64), `-9223372036854775808`),
		Entry("max", int64(math.MaxInt64), `"9223372036854775807"`),
	)
	DescribeTable("uint64",
		func(v uint64, want string) { Expect(string(codec.MarshalNumeric(v))).To(Equal(want)) },
		Entry("zero", uint64(0), `0`),
		Entry("2^63", uint64(1)<<63, `9223372036854775808`),
		Entry("max", uint64(math.MaxUint64), `"18446744073709551615"`),
	)

	It("is used for int64 fields and wrappers, and read back either way", func() {
		in := &testpb.Task{Size: 1<<53 + 1, Count: 7, Big: wrapperspb.Int64(-5)}
		out, err := codec.Marshal(in)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(`{"size":"9007199254740993","count":7,"big":-5}`))
		var m testpb.Task
		Expect(codec.Unmarshal(out, &m)).To(Succeed())
		Expect(proto.Equal(&m, in)).To(BeTrue())
	})
})

var _ = Describe("Connect codecs", Label("unit"), func() {
	It("are named json", func() {
		Expect(codec.Server().Name()).To(Equal(connect.CodecNameJSON))
		Expect(codec.Client().Name()).To(Equal(connect.CodecNameJSON))
	})

	It("Server refuses an unknown field with invalid_argument naming it", func() {
		_, err := decode(codec.Server(), `{"priorty":"p1"}`)
		var cerr *connect.Error
		Expect(errors.As(err, &cerr)).To(BeTrue())
		Expect(cerr.Code()).To(Equal(connect.CodeInvalidArgument))
		Expect(cerr.Message()).To(ContainSubstring("priorty"))
	})

	It("Client ignores an unknown field", func() {
		m, err := decode(codec.Client(), `{"priorty":"p1","name":"x"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.GetName()).To(Equal("x"))
	})

	It("Server keeps the codec's error as the cause", func() {
		_, err := decode(codec.Server(), `{"priority":"urgent"}`)
		var cerr *codec.Error
		Expect(errors.As(err, &cerr)).To(BeTrue())
		Expect(cerr.Path).To(Equal("priority"))
	})

	It("Client still refuses a bad value for a known field", func() {
		_, err := decode(codec.Client(), `{"priority":"urgent"}`)
		Expect(connect.CodeOf(err)).To(Equal(connect.CodeInvalidArgument))
	})

	It("Server refuses a field given twice", func() {
		_, err := decode(codec.Server(), `{"name":"a","name":"b"}`)
		Expect(err).To(MatchError(ContainSubstring("more than once")))
	})

	It("Server refuses two members of one oneof", func() {
		_, err := decode(codec.Server(), `{"queue":"q","slot":1}`)
		Expect(err).To(MatchError(ContainSubstring("oneof target")))
	})

	It("writes deterministic output whatever the map order", func() {
		m := &testpb.Task{ById: map[int64]string{10: "a", -2: "b", 3: "c"}, Flags: map[bool]int32{true: 1, false: 0}}
		var a, b bytes.Buffer
		Expect(codec.Server().MarshalWriteStable(context.Background(), &a, m)).To(Succeed())
		Expect(codec.Server().MarshalWriteStable(context.Background(), &b, proto.Clone(m))).To(Succeed())
		Expect(a.String()).To(Equal(b.String()))
		Expect(a.String()).To(Equal(`{"by_id":{"-2":"b","3":"c","10":"a"},"flags":{"false":0,"true":1}}`))
	})
})

var _ = Describe("Round trip", Label("unit"), func() {
	It("preserves every field kind", func() {
		data := `{"name":"n","priority":"p1","size":-3,"count":"18446744073709551615",` +
			`"update_mask":["a"],"priorities":["p0"],"by_owner":{"x":"p4"},"child":{"name":"c"},` +
			`"labels":["l"],"slot":4,"blob":"aGk=","done":true,"ratio":"NaN","weight":1.5,"offset":-9,` +
			`"note":"","created_at":"2026-12-03T00:00:00Z","timeout":"1.500s","big":"12",` +
			`"meta":{"k":[1,null]},"value":null,"by_id":{"1":"one"},"children":[{"done":true}],` +
			`"checksum":5,"sizes":[1,"2",3e2],"flags":{"true":2},"fallback":"PRIORITY_UNSPECIFIED"}`
		var m testpb.Task
		Expect(codec.Unmarshal([]byte(data), &m)).To(Succeed())
		Expect(m.GetSizes()).To(Equal([]int64{1, 2, 300}))
		Expect(m.Note).NotTo(BeNil())
		Expect(m.Fallback).NotTo(BeNil())
		out, err := codec.Marshal(&m)
		Expect(err).NotTo(HaveOccurred())
		var again testpb.Task
		Expect(codec.Unmarshal(out, &again)).To(Succeed())
		Expect(proto.Equal(&m, &again)).To(BeTrue())
	})
})

var _ = Describe("Dependencies", Label("unit"), func() {
	It("include no MCP or AWS SDK package", func() {
		out, err := exec.Command("go", "list", "-deps", ".").Output()
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.Fields(string(out))).To(ContainElement("connectrpc.com/connect/v2"))
		for dep := range strings.FieldsSeq(string(out)) {
			Expect(dep).NotTo(ContainSubstring("modelcontextprotocol"))
			Expect(dep).NotTo(ContainSubstring("mark3labs/mcp-go"))
			Expect(dep).NotTo(HavePrefix("github.com/aws/"))
		}
	})
})
