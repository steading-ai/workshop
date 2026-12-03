package rpcerror_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

// rendered decodes a rendering into its members.
func rendered(data []byte) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal(data, &m)).To(Succeed(), string(data))
	return m
}

// testReasons builds a reason enum, test.v1.TestReason, whose MISSING
// value has no next_step.
func testReasons() protoreflect.EnumDescriptor {
	GinkgoHelper()
	value := func(name string, n int32, s *surfacev1.EnumValueSurface) *descriptorpb.EnumValueDescriptorProto {
		v := &descriptorpb.EnumValueDescriptorProto{Name: proto.String(name), Number: proto.Int32(n)}
		if s != nil {
			v.Options = &descriptorpb.EnumValueOptions{}
			proto.SetExtension(v.Options, surfacev1.E_EnumValue, s)
		}
		return v
	}
	fd, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String("test/v1/reasons.proto"),
		Package:    proto.String("test.v1"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"steading/surface/v1/options.proto"},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("TestReason"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				value("TEST_REASON_UNSPECIFIED", 0, nil),
				value("TEST_REASON_COMPLETE", 1, &surfacev1.EnumValueSurface{NextStep: "do the thing", DefaultCode: surfacev1.Code_CODE_FAILED_PRECONDITION}),
				value("TEST_REASON_MISSING", 2, &surfacev1.EnumValueSurface{DefaultCode: surfacev1.Code_CODE_ABORTED}),
				value("TEST_REASON_NO_CODE", 3, &surfacev1.EnumValueSurface{NextStep: "wait"}),
				value("TEST_REASON_LATE_UNSPECIFIED", 4, nil),
			},
		}},
	}, protoregistry.GlobalFiles)
	Expect(err).NotTo(HaveOccurred())
	return fd.Enums().Get(0)
}

var _ = Describe("New", Label("unit"), func() {
	It("gives a reason its default code and next step, in both renderings", func() {
		err := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_KEY_REUSED, "request_id was used with another request",
			rpcerror.WithMetadata("request_id_field", "request_id"))
		Expect(err.Code()).To(Equal(connect.CodeAlreadyExists))
		Expect(err.Message()).To(Equal("request_id was used with another request"))
		reason, ok := rpcerror.Reason(err)
		Expect(ok).To(BeTrue())
		Expect(reason).To(Equal("key_reused"))
		d := rpcerror.Detail(err)
		Expect(d.GetReason()).To(Equal("KEY_REUSED"))
		Expect(d.GetDomain()).To(Equal("steading.surface.v1"))

		cli := rendered(rpcerror.RenderCLI(err, ""))
		mcp := rendered(rpcerror.RenderMCP("create_thing", err, "", ""))
		for _, m := range []map[string]any{cli, mcp} {
			Expect(m).To(HaveKeyWithValue("code", "already_exists"))
			Expect(m).To(HaveKeyWithValue("reason", "key_reused"))
			Expect(m).To(HaveKeyWithValue("next_step", "send a new request_id, or repeat the original request unchanged"))
			Expect(m).To(HaveKeyWithValue("details", map[string]any{"request_id_field": "request_id"}))
		}
		Expect(mcp).To(HaveKeyWithValue("tool", "create_thing"))
		Expect(cli).NotTo(HaveKey("request_id"))
	})

	It("lets the caller override the code", func() {
		err := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing", rpcerror.WithCode(connect.CodeFailedPrecondition))
		Expect(err.Code()).To(Equal(connect.CodeFailedPrecondition))
	})

	It("keeps the cause in the process and out of both renderings", func() {
		cause := errors.New("row 42: secret")
		err := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing", rpcerror.WithCause(cause))
		Expect(rpcerror.Cause(err)).To(MatchError(cause))
		Expect(string(rpcerror.RenderCLI(err, ""))).NotTo(ContainSubstring("secret"))
		Expect(string(rpcerror.RenderMCP("get_thing", err, "", ""))).NotTo(ContainSubstring("secret"))
	})

	It("renders a value the binary doesn't know as reason unknown, without panicking", func() {
		err := rpcerror.New(surfacev1.CommonReason(99), "from a newer server")
		Expect(err.Code()).To(Equal(connect.CodeUnknown))
		reason, _ := rpcerror.Reason(err)
		Expect(reason).To(Equal("unknown"))
		Expect(rendered(rpcerror.RenderCLI(err, ""))).To(HaveKeyWithValue("reason", "unknown"))
	})

	It("renders the zero value as reason unknown", func() {
		err := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_UNSPECIFIED, "no reason given")
		Expect(err.Code()).To(Equal(connect.CodeUnknown))
		Expect(rendered(rpcerror.RenderCLI(err, ""))).To(HaveKeyWithValue("reason", "unknown"))
	})

	It("maps every default_code onto the Connect code of the same number and name", func() {
		for n := range int32(16) {
			c := surfacev1.Code(n + 1)
			Expect(connect.Code(c).String()).To(Equal(strings.ToLower(strings.TrimPrefix(c.String(), "CODE_"))))
		}
	})

	It("takes a service's own reason enum", func() {
		reasons := testReasons()
		reason := dynamicpb.NewEnumType(reasons).New(1)
		err := rpcerror.New(reason, "precondition")
		Expect(err.Code()).To(Equal(connect.CodeFailedPrecondition))
		Expect(rpcerror.Detail(err).GetDomain()).To(Equal("test.v1"))
		name, _ := rpcerror.Reason(err)
		Expect(name).To(Equal("complete"))
	})
})

var _ = Describe("From", Label("unit"), func() {
	It("hides an untyped error's text behind internal error", func() {
		err := rpcerror.From(errors.New("dial tcp 10.0.0.1: secret"))
		Expect(err.Code()).To(Equal(connect.CodeInternal))
		Expect(err.Message()).To(Equal("internal error"))
		Expect(rpcerror.Cause(err)).To(MatchError("dial tcp 10.0.0.1: secret"))
		for _, out := range [][]byte{rpcerror.RenderCLI(err, ""), rpcerror.RenderMCP("get_thing", err, "", "")} {
			Expect(string(out)).NotTo(ContainSubstring("secret"))
			Expect(rendered(out)).To(HaveKeyWithValue("message", "internal error"))
			Expect(rendered(out)).To(HaveKeyWithValue("reason", "unknown"))
		}
	})

	It("passes a Connect error through, even wrapped", func() {
		typed := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing")
		Expect(rpcerror.From(fmt.Errorf("handler: %w", typed))).To(BeIdenticalTo(typed))
	})

	It("maps cancellation and deadlines to their codes", func() {
		Expect(rpcerror.From(fmt.Errorf("query: %w", context.Canceled)).Code()).To(Equal(connect.CodeCanceled))
		Expect(rpcerror.From(context.DeadlineExceeded).Code()).To(Equal(connect.CodeDeadlineExceeded))
	})

	It("renders an untyped error the renderers are given directly the same way", func() {
		Expect(string(rpcerror.RenderCLI(errors.New("secret"), ""))).NotTo(ContainSubstring("secret"))
		Expect(rendered(rpcerror.RenderCLI(nil, ""))).To(HaveKeyWithValue("code", "internal"))
	})
})

var _ = Describe("The renderings", Label("unit"), func() {
	err := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_RESOURCE_EXHAUSTED, "rate limited")

	It("keep their members in a fixed order, and end the CLI object with a newline", func() {
		Expect(string(rpcerror.RenderCLI(err, "01J0REQUEST"))).To(Equal(
			`{"code":"resource_exhausted","message":"rate limited","reason":"resource_exhausted","details":{},"next_step":"wait and retry with backoff","request_id":"01J0REQUEST"}` + "\n"))
	})

	It("render metadata as details, and an MCP result without a minted key as the CLI's", func() {
		withMeta := rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, "bad field", rpcerror.WithMetadata("field", "title"), rpcerror.WithMetadata("a", "b"))
		Expect(string(rpcerror.RenderCLI(withMeta, ""))).To(ContainSubstring(`"details":{"a":"b","field":"title"}`))
		m := rendered(rpcerror.RenderMCP("update_thing", withMeta, "request_id", ""))
		Expect(m).NotTo(HaveKey("request_id"))
		Expect(m).To(HaveKeyWithValue("next_step", "correct the field named in metadata and retry"))
	})

	It("leave out a minted key whose field has no name", func() {
		m := rendered(rpcerror.RenderMCP("create_thing", err, "", "01J0KEY"))
		Expect(m).NotTo(HaveKey(""))
		Expect(m).To(HaveKeyWithValue("next_step", "wait and retry with backoff"))
	})

	It("tell an MCP caller to reuse a minted key", func() {
		m := rendered(rpcerror.RenderMCP("create_thing", err, "request_id", "01J0KEY"))
		Expect(m).To(HaveKeyWithValue("request_id", "01J0KEY"))
		Expect(m["next_step"]).To(Equal("wait and retry with backoff. Retry with request_id 01J0KEY, so the call takes effect at most once."))
	})
})

var _ = Describe("RequireComplete", Label("unit"), func() {
	It("passes for CommonReason", func() {
		Expect(rpcerror.RequireComplete(surfacev1.CommonReason(0).Descriptor())).To(Succeed())
	})

	It("names each value missing its next_step or default_code, exempting only the zero value", func() {
		err := rpcerror.RequireComplete(testReasons())
		Expect(err).To(MatchError(ContainSubstring("test.v1.TestReason.TEST_REASON_MISSING has no next_step")))
		Expect(err).To(MatchError(ContainSubstring("test.v1.TestReason.TEST_REASON_NO_CODE has no default_code")))
		Expect(err).To(MatchError(ContainSubstring("test.v1.TestReason.TEST_REASON_LATE_UNSPECIFIED has no next_step")))
		Expect(err.Error()).NotTo(ContainSubstring("TEST_REASON_UNSPECIFIED "))
		Expect(err.Error()).NotTo(ContainSubstring("TEST_REASON_COMPLETE"))
	})
})
