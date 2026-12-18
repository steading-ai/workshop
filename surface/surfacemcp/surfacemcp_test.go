package surfacemcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/internal/testdata/example/fake"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/mcpserver"
	"github.com/steading-ai/workshop/surface"
	"github.com/steading-ai/workshop/surface/surfacemcp"
)

const uuidV4 = `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`

func tools(table surface.Table, svc *fake.Service, opts ...surfacemcp.Option) map[string]mcpserver.Tool {
	GinkgoHelper()
	ts, err := surfacemcp.Tools(table, svc.Client(), opts...)
	Expect(err).NotTo(HaveOccurred())
	byName := map[string]mcpserver.Tool{}
	for _, t := range ts {
		byName[t.Def.Name] = t
	}
	return byName
}

// callTool calls a tool's handler with args and returns its text content,
// checking the structured content of a success is the same value.
func callTool(t mcpserver.Tool, args string) (string, bool) {
	GinkgoHelper()
	res, err := t.Handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: t.Def.Name, Arguments: json.RawMessage(args)}})
	Expect(err).NotTo(HaveOccurred())
	Expect(res.Content).To(HaveLen(1))
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError && res.StructuredContent != nil {
		Expect(res.StructuredContent).To(Equal(json.RawMessage(text)))
	}
	return text, res.IsError
}

func object(text string) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal([]byte(text), &m)).To(Succeed(), text)
	return m
}

var _ = Describe("Tools", Label("unit"), func() {
	var svc *fake.Service
	BeforeEach(func() { svc = &fake.Service{} })

	It("makes a tool of each method its table gives one, in order", func() {
		ts, err := surfacemcp.Tools(examplev1.ThingServiceSurface, svc.Client())
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, t := range ts {
			names = append(names, t.Def.Name)
		}
		Expect(names).To(Equal([]string{"get_thing", "list_things", "create_thing", "update_thing", "delete_thing", "create_thing_tag", "tag_thing", "update_thing_tag", "watch_thing"}))
	})

	It("takes a flattened field as the nested message the request holds", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["tag_thing"], `{"tag":{"thing_id":"t1","label":"urgent"}}`)
		Expect(failed).To(BeFalse(), text)
		Expect(svc.Last("TagThing").(*examplev1.TagThingRequest).GetTag().GetLabel()).To(Equal("urgent"))
	})

	It("makes only the methods that opt in tools under mcp_mode OPT_IN", func() {
		Expect(tools(examplev1.AdminServiceSurface, svc)).To(HaveKey("get_store_stats"))
		Expect(tools(examplev1.AdminServiceSurface, svc)).To(HaveLen(1))
	})

	It("takes the name, title, description and schemas from the table", func() {
		get := tools(examplev1.ThingServiceSurface, svc)["get_thing"].Def
		Expect(get.Title).To(Equal("GetThing returns one thing."))
		Expect(get.Description).To(Equal("GetThing returns one thing."))
		input, err := fs.ReadFile(examplev1.ThingServiceSurface.Schemas, "surface_schemas/ThingService/GetThing.request.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(get.InputSchema).To(Equal(json.RawMessage(input)))
		result, err := fs.ReadFile(examplev1.ThingServiceSurface.Schemas, "surface_schemas/ThingService/GetThing.result.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(get.OutputSchema).To(Equal(json.RawMessage(result)))
	})

	It("annotates reads, destruction and idempotency, never inferring idempotency from request_id", func() {
		ts := tools(examplev1.ThingServiceSurface, svc)
		get := ts["get_thing"].Def.Annotations
		Expect(get.ReadOnlyHint).To(BeTrue())
		Expect(get.DestructiveHint).To(BeNil())
		del := ts["delete_thing"].Def.Annotations
		Expect(del.ReadOnlyHint).To(BeFalse())
		Expect(*del.DestructiveHint).To(BeTrue())
		create := ts["create_thing"].Def.Annotations
		Expect(*create.DestructiveHint).To(BeFalse())
		Expect(create.IdempotentHint).To(BeFalse(), "a call without a request_id gets a new one")
		Expect(examplev1.ThingServiceSurface.Methods[3].Name).To(Equal("UpdateThing"))
		Expect(examplev1.ThingServiceSurface.Methods[3].Idempotent).To(BeTrue())
		Expect(ts["update_thing"].Def.Annotations.IdempotentHint).To(BeFalse(), "IDEMPOTENT, but it takes a request_id")
		Expect(ts["list_things"].Def.Annotations.ReadOnlyHint).To(BeTrue())
	})

	It("returns get_thing's result as one line of compact JSON in the codec's form", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["get_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeFalse())
		Expect(text).To(Equal(`{"thing":{"thing_id":"t1","title":"First","priority":"p2","labels":["a","b"],"size":42}}`))
		Expect(text).NotTo(ContainSubstring("\n"))
		Expect(text).NotTo(ContainSubstring("  "))
	})

	It("mints a UUIDv4 request_id when the caller omits it, sends it, and returns it", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["create_thing"], `{"thing":{"title":"New"}}`)
		Expect(failed).To(BeFalse())
		sent := svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId()
		Expect(sent).To(MatchRegexp(uuidV4))
		Expect(object(text)).To(HaveKeyWithValue("request_id", sent))
		Expect(text).To(HavePrefix(`{"thing":{"thing_id":"t9","title":"New"}`))
	})

	It("returns a minted request_id from a call whose response is empty", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["delete_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeFalse())
		Expect(text).To(MatchRegexp(`^\{"request_id":"[0-9a-f-]{36}"\}$`))
	})

	It("logs the cause of a failed call, and never its arguments", func() {
		var buf bytes.Buffer
		ts := tools(examplev1.ThingServiceSurface, svc, surfacemcp.WithLog(slog.New(slog.NewTextHandler(&buf, nil))))
		callTool(ts["get_thing"], `{"thing_id":"secret"}`)
		Expect(buf.String()).To(ContainSubstring("dial tcp 10.0.0.1: secret"))
		Expect(buf.String()).To(ContainSubstring("tool=get_thing"))
		Expect(buf.String()).NotTo(ContainSubstring(`thing_id`))
	})

	It("sends a caller's request_id unchanged and doesn't echo it", func() {
		text, _ := callTool(tools(examplev1.ThingServiceSurface, svc)["create_thing"], `{"thing":{"title":"New"},"request_id":"mine"}`)
		Expect(svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId()).To(Equal("mine"))
		Expect(object(text)).NotTo(HaveKey("request_id"))
	})

	It("renders a failure with rpcerror, carrying a minted key under the table's field name", func() {
		svc.DeleteErr = fake.NotFound()
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["delete_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeTrue())
		m := object(text)
		sent := svc.Last("DeleteThing").(*examplev1.DeleteThingRequest).GetRequestId()
		Expect(m).To(HaveKeyWithValue("tool", "delete_thing"))
		Expect(m).To(HaveKeyWithValue("code", "not_found"))
		Expect(m).To(HaveKeyWithValue("reason", "not_found"))
		Expect(m).To(HaveKeyWithValue("details", map[string]any{"thing_id": "t1"}))
		Expect(m).To(HaveKeyWithValue("request_id", sent))
		Expect(m["next_step"]).To(ContainSubstring("Retry with request_id " + sent))
	})

	It("hides an untyped server error behind internal error", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["get_thing"], `{"thing_id":"secret"}`)
		Expect(failed).To(BeTrue())
		Expect(text).NotTo(ContainSubstring("10.0.0.1"))
	})

	It("refuses an unknown argument as invalid_argument naming it, without calling", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["get_thing"], `{"thing_id":"t1","thing_idd":"t2"}`)
		Expect(failed).To(BeTrue())
		m := object(text)
		Expect(m).To(HaveKeyWithValue("code", "invalid_argument"))
		Expect(m).To(HaveKeyWithValue("reason", "invalid_argument"))
		Expect(m["message"]).To(ContainSubstring(`unknown field "thing_idd"`))
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("names a mistyped argument's field in details", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["get_thing"], `{"thing_id":5}`)
		Expect(failed).To(BeTrue())
		Expect(object(text)["details"]).To(HaveKeyWithValue("field", "thing_id"))
	})

	It("derives an omitted update_mask from the resource fields the caller gave", func() {
		update := tools(examplev1.ThingServiceSurface, svc)["update_thing"]
		_, failed := callTool(update, `{"thing_id":"t1","thing":{"title":"Renamed","labels":[]}}`)
		Expect(failed).To(BeFalse())
		Expect(svc.Last("UpdateThing").(*examplev1.UpdateThingRequest).GetUpdateMask().GetPaths()).To(Equal([]string{"labels", "title"}))

		callTool(update, `{"thing_id":"t1","thing":{"title":"Renamed"},"update_mask":["priority"]}`)
		Expect(svc.Last("UpdateThing").(*examplev1.UpdateThingRequest).GetUpdateMask().GetPaths()).To(Equal([]string{"priority"}))
	})

	It("puts a field given as null in the derived mask, so the update clears it", func() {
		callTool(tools(examplev1.ThingServiceSurface, svc)["update_thing"], `{"thing_id":"t1","thing":{"title":"x","priority":null}}`)
		Expect(svc.Last("UpdateThing").(*examplev1.UpdateThingRequest).GetUpdateMask().GetPaths()).To(Equal([]string{"priority", "title"}))
	})

	It("refuses to derive an empty mask", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["update_thing"], `{"thing_id":"t1","thing":{}}`)
		Expect(failed).To(BeTrue())
		Expect(object(text)).To(HaveKeyWithValue("code", "invalid_argument"))
		Expect(object(text)["details"]).To(HaveKeyWithValue("field", "thing"))
		Expect(svc.Last("UpdateThing")).To(BeNil())
	})

	It("refuses an update_mask given with no paths, which would change every field", func() {
		text, failed := callTool(tools(examplev1.ThingServiceSurface, svc)["update_thing"], `{"thing_id":"t1","thing":{"title":"x"},"update_mask":[]}`)
		Expect(failed).To(BeTrue())
		Expect(object(text)["details"]).To(HaveKeyWithValue("field", "update_mask"))
		Expect(svc.Last("UpdateThing")).To(BeNil())
	})

	It("leaves a mask alone on a method the table doesn't mark derivable", func() {
		callTool(tools(examplev1.ThingServiceSurface, svc)["delete_thing"], `{"thing_id":"t1"}`)
		Expect(svc.Last("DeleteThing").(*examplev1.DeleteThingRequest).GetUpdateMask()).To(BeNil())
	})
})

// watchTable is the example's ThingService with watch_thing's stream_bound
// set to bound.
func watchTable(bound uint32) surface.Table {
	t := examplev1.ThingServiceSurface
	t.Methods = append([]surface.Method(nil), t.Methods...)
	for i := range t.Methods {
		if t.Methods[i].Name == "WatchThing" {
			t.Methods[i].StreamBound = bound
		}
	}
	return t
}

var _ = Describe("A streaming tool", Label("unit"), func() {
	type result struct {
		Messages  []map[string]any `json:"messages"`
		Cursor    string           `json:"cursor"`
		Truncated *bool            `json:"truncated"`
	}
	watch := func(svc *fake.Service, bound uint32, opts ...surfacemcp.Option) result {
		GinkgoHelper()
		text, failed := callTool(tools(watchTable(bound), svc, opts...)["watch_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeFalse(), text)
		Expect(text).NotTo(ContainSubstring("\n"))
		var r result
		Expect(json.Unmarshal([]byte(text), &r)).To(Succeed())
		return r
	}

	It("returns stream_bound messages and truncated: true when more were available", func() {
		r := watch(&fake.Service{Watch: 10}, 5)
		Expect(r.Messages).To(HaveLen(5))
		Expect(r.Cursor).To(Equal("c5"))
		Expect(r.Truncated).To(HaveValue(BeTrue()))
	})

	It("returns every message of a stream that ends within the bound, without truncated", func() {
		r := watch(&fake.Service{Watch: 10}, 50)
		Expect(r.Messages).To(HaveLen(10))
		Expect(r.Cursor).To(Equal("c10"))
		Expect(r.Truncated).To(BeNil())
	})

	It("isn't truncated when the stream ends at exactly the bound", func() {
		r := watch(&fake.Service{Watch: 5}, 5)
		Expect(r.Messages).To(HaveLen(5))
		Expect(r.Truncated).To(BeNil())
	})

	It("fails when the stream fails, without leaking an untyped error", func() {
		text, failed := callTool(tools(watchTable(50), &fake.Service{Watch: 3, WatchErr: errors.New("disk 10.0.0.1 gone")})["watch_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeTrue())
		Expect(object(text)).To(HaveKeyWithValue("tool", "watch_thing"))
		Expect(text).NotTo(ContainSubstring("10.0.0.1"))
	})

	It("returns what it has when the stream goes quiet", func() {
		start := time.Now()
		r := watch(&fake.Service{Watch: 2, WatchHold: true}, 50, surfacemcp.WithStreamIdle(50*time.Millisecond))
		Expect(r.Messages).To(HaveLen(2))
		Expect(r.Cursor).To(Equal("c2"))
		Expect(r.Truncated).To(BeNil())
		Expect(time.Since(start)).To(BeNumerically("<", 2*time.Second))
	})
})

var _ = Describe("The override hook", Label("unit"), func() {
	var svc *fake.Service
	BeforeEach(func() { svc = &fake.Service{} })

	stub := func(text string) mcp.ToolHandler {
		return func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		}
	}

	It("wraps a generated handler", func() {
		var saw string
		ts := tools(examplev1.ThingServiceSurface, svc, surfacemcp.Wrap("get_thing", func(next mcp.ToolHandler) mcp.ToolHandler {
			return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				saw = req.Params.Name
				return next(ctx, req)
			}
		}))
		_, failed := callTool(ts["get_thing"], `{"thing_id":"t1"}`)
		Expect(failed).To(BeFalse())
		Expect(saw).To(Equal("get_thing"))
	})

	It("replaces a tool, and adds one no procedure backs", func() {
		replaced := mcpserver.Tool{Def: &mcp.Tool{Name: "get_thing", InputSchema: json.RawMessage(`{"type":"object"}`)}, Handler: stub(`{"replaced":true}`)}
		added := mcpserver.Tool{Def: &mcp.Tool{Name: "explain_things", InputSchema: json.RawMessage(`{"type":"object"}`)}, Handler: stub(`{"added":true}`)}
		ts := tools(examplev1.ThingServiceSurface, svc, surfacemcp.Replace("get_thing", replaced), surfacemcp.Add(added))
		Expect(ts).To(HaveLen(10))
		text, _ := callTool(ts["get_thing"], `{}`)
		Expect(text).To(Equal(`{"replaced":true}`))
		Expect(ts["explain_things"].Def.Name).To(Equal("explain_things"))
	})

	It("fails at registration when an override names a tool that doesn't exist", func() {
		_, err := surfacemcp.Tools(examplev1.ThingServiceSurface, svc.Client(),
			surfacemcp.Wrap("get_thingz", func(next mcp.ToolHandler) mcp.ToolHandler { return next }),
			surfacemcp.Replace("compact_store", mcpserver.Tool{}))
		Expect(err).To(MatchError(ContainSubstring(`Wrap names "get_thingz", which isn't a tool of example.v1.ThingService`)))
		Expect(err).To(MatchError(ContainSubstring(`Replace names "compact_store"`)))
	})

	It("refuses to add a tool under a taken name", func() {
		_, err := surfacemcp.Tools(examplev1.ThingServiceSurface, svc.Client(),
			surfacemcp.Add(mcpserver.Tool{Def: &mcp.Tool{Name: "get_thing"}}))
		Expect(errors.Unwrap(err)).To(BeNil())
		Expect(err).To(MatchError(ContainSubstring(`Add adds "get_thing", which is already a tool`)))
	})
})
