package generate_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/steading-ai/workshop/cmd/protoc-gen-surface/internal/generate"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/surface"
)

const (
	testdata = "../../testdata"
	golden   = "../../../../internal/testdata"
)

// image reads a descriptor set that buf build wrote (devtool.toml's
// surface-images generator).
func image(name string) *descriptorpb.FileDescriptorSet {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join(testdata, name))
	Expect(err).NotTo(HaveOccurred())
	var set descriptorpb.FileDescriptorSet
	Expect(proto.Unmarshal(data, &set)).To(Succeed())
	return &set
}

// run drives the generator as buf would for the files to generate.
func run(set *descriptorpb.FileDescriptorSet, files ...string) (*pluginpb.CodeGeneratorResponse, error) {
	GinkgoHelper()
	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: files,
		Parameter:      proto.String("paths=source_relative"),
		ProtoFile:      set.GetFile(),
	})
	Expect(err).NotTo(HaveOccurred())
	err = generate.Generate(p)
	return p.Response(), err
}

var _ = Describe("Generation", Label("unit"), func() {
	It("is byte-identical from run to run, and to the committed golden files", func() {
		set := image("example.binpb")
		first, err := run(set, "example/v1/example.proto")
		Expect(err).NotTo(HaveOccurred())
		second, err := run(set, "example/v1/example.proto")
		Expect(err).NotTo(HaveOccurred())
		Expect(proto.Equal(first, second)).To(BeTrue())

		Expect(first.GetFile()).NotTo(BeEmpty())
		for _, f := range first.GetFile() {
			data, err := os.ReadFile(filepath.Join(golden, f.GetName()))
			Expect(err).NotTo(HaveOccurred(), "golden file %s", f.GetName())
			Expect(f.GetContent()).To(Equal(string(data)), f.GetName())
		}
	})

	It("refuses a file with no source info, naming it", func() {
		set := proto.Clone(image("example.binpb")).(*descriptorpb.FileDescriptorSet)
		for _, f := range set.GetFile() {
			if f.GetName() == "example/v1/example.proto" {
				f.SourceCodeInfo = nil
			}
		}
		_, err := run(set, "example/v1/example.proto")
		Expect(err).To(MatchError(And(
			ContainSubstring("example/v1/example.proto: example.v1: "),
			ContainSubstring("has no source info"),
		)))
	})
})

var _ = DescribeTable("Refusals", Label("unit"),
	func(name string, wants ...string) {
		file := name + "/" + name + ".proto"
		_, err := run(image("refusals.binpb"), file)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(HavePrefix(file+": "), "the message names the file")
		for _, want := range wants {
			Expect(err.Error()).To(ContainSubstring(want))
		}
	},
	Entry("a flattened field whose flag clashes with another field's", "flatten_clash",
		"refusals.flatten_clash.TagThingRequest: gives two fields the flag --label: tag.label and label"),
	Entry("a flattened field whose flag takes a name the CLI keeps", "flatten_reserved",
		"refusals.flatten_reserved.PutBlobRequest.blob: flattens field file into the flag --file, which the CLI keeps for itself"),
	Entry("flatten on a field that isn't a plain message", "flatten_scalar",
		"refusals.flatten_scalar.GetThingRequest.name: sets flatten, which only a singular message field",
		"refusals.flatten_scalar.GetThingRequest.at: sets flatten"),
	Entry("a positional that names no field", "positional_gap",
		"refusals.positional_gap.GetGapRequest: positional 1 names no field"),
	Entry("a positional claimed twice", "positional_twice",
		"refusals.positional_twice.GetTwiceRequest: positional 0 is claimed twice, by fields a and b"),
	Entry("two methods claiming one command path", "command_path_twice",
		`command path "thing get" is claimed by 2 methods`,
		"refusals.command_path_twice.ThingService.GetThing", "refusals.command_path_twice.ThingService.FetchThing"),
	Entry("a stream exposed to MCP without stream_bound", "stream_unbounded",
		"refusals.stream_unbounded.WatchService.WatchThing: is a server-streaming method exposed to MCP without stream_bound"),
	Entry("two methods of one service deriving one tool name", "tool_name_collision",
		`tool name "get_http_server" is claimed by 2 methods`,
		"refusals.tool_name_collision.ServerService.GetHTTPServer", "refusals.tool_name_collision.ServerService.GetHttpServer"),
	Entry("an OUTPUT_ONLY positional", "positional_output_only",
		"refusals.positional_output_only.GetThingRequest.id: is OUTPUT_ONLY"),
	Entry("a negative max_page_size", "max_page_size_negative",
		"refusals.max_page_size_negative.ListThingsRequest.page_size: sets max_page_size -1"),
	Entry("max_page_size on a page_size that isn't int32", "page_size_wrong_type",
		"refusals.page_size_wrong_type.ListThingsRequest.page_size: sets max_page_size, but page_size must be a singular int32"),
	Entry("a bidirectional stream exposed to MCP", "bidi_stream_tool",
		"refusals.bidi_stream_tool.ChatService.ChatThing: is exposed to MCP but streams its requests"),
	Entry("an empty command path", "empty_command_path",
		`refusals.empty_command_path.BlankService.GetThing: command path "" isn't lower-case words`),
	Entry("positional on a message no method takes", "stray_positional",
		"refusals.stray_positional.Filter.name: sets positional, max_page_size or flatten, but its message is no method's request"),
	Entry("a stream tool with nothing to resume from", "stream_tool_no_cursor",
		"refusals.stream_tool_no_cursor.FollowService.WatchThing: is a server-streaming tool, so its request needs a string field after"),
	Entry("a command path that also leads to another", "command_leaf_and_group",
		`refusals.command_leaf_and_group.TreeService.Compact: command path "compact" runs a method and also leads to command "compact run"`),
	Entry("stream_bound on a stream that is no tool", "stream_bound_not_tool",
		"refusals.stream_bound_not_tool.QuietService.WatchThing: sets stream_bound but isn't an MCP tool"),
	Entry("a tool name over 48 characters", "tool_name_too_long",
		"GetTheVeryLongAndWindingNameOfAThingThatGoesOnAndOn: derives tool name", "longer than 48 characters"),
	Entry("a client stream exposed to MCP", "client_stream_tool",
		"refusals.client_stream_tool.UploadService.UploadThing: is exposed to MCP but streams its requests"),
	Entry("a destructive read", "destructive_read",
		"refusals.destructive_read.ReadService.GetThing: is destructive and also idempotency_level NO_SIDE_EFFECTS"),
	Entry("stream_bound on a unary method", "stream_bound_unary",
		"refusals.stream_bound_unary.BoundService.GetThing: sets stream_bound"),
	Entry("a malformed command path", "bad_command_path",
		`refusals.bad_command_path.PathService.GetThing: command path "Thing  get" isn't lower-case words`),
	Entry("a message made positional", "positional_message",
		"refusals.positional_message.GetThingRequest.inner: is a message or map"),
	Entry("a repeated positional before another", "positional_repeated_first",
		"refusals.positional_repeated_first.GetThingsRequest.ids: is repeated, so it can only be the last positional"),
	Entry("max_page_size on a field not named page_size", "max_page_size_misplaced",
		"refusals.max_page_size_misplaced.ListThingsRequest.limit: sets max_page_size"),
)

var _ = Describe("The plugin's response", Label("unit"), func() {
	It("advertises proto3 optional and editions, so protoc and buf accept it for such files", func() {
		resp, err := run(image("example.binpb"), "example/v1/example.proto")
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.GetSupportedFeatures() & uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL)).NotTo(BeZero())
		Expect(resp.GetSupportedFeatures() & uint64(pluginpb.CodeGeneratorResponse_FEATURE_SUPPORTS_EDITIONS)).NotTo(BeZero())
		Expect(resp.GetMaximumEdition()).To(BeEquivalentTo(descriptorpb.Edition_EDITION_2023))
	})
})

var _ = Describe("The example's table", Label("unit"), func() {
	methods := func(t surface.Table) map[string]surface.Method {
		out := map[string]surface.Method{}
		for _, m := range t.Methods {
			out[m.Name] = m
		}
		return out
	}
	things := methods(examplev1.ThingServiceSurface)
	admin := methods(examplev1.AdminServiceSurface)

	It("offers an enum flag's short values", func() {
		var priority surface.Flag
		for _, fl := range things["ListThings"].Flags {
			if fl.Name == "priority" {
				priority = fl
			}
		}
		Expect(priority.Type).To(Equal(surface.FlagEnum))
		Expect(priority.Enum).To(Equal([]string{"p0", "p1", "p2", "p3", "p4"}))
	})

	It("offers a flattened field's input fields as flags of their own, required where the field and the subfield both are", func() {
		type flat struct {
			Name, Field string
			Required    bool
		}
		var got []flat
		for _, fl := range things["TagThing"].Flags {
			got = append(got, flat{fl.Name, fl.Field, fl.Required})
		}
		Expect(got).To(Equal([]flat{
			{"thing-id", "tag.thing_id", true},
			{"label", "tag.label", true},
			{"color", "tag.color", false},
			{"slug", "tag.slug", false},
			{"note", "note", false},
		}), "tag_id is OUTPUT_ONLY and colour deprecated, so neither has a flag")
	})

	It("offers a flattened resource's IDENTIFIER as a flag except on a Create method, where the server sets it", func() {
		names := func(m surface.Method) []string {
			var out []string
			for _, fl := range m.Flags {
				out = append(out, fl.Name)
			}
			return out
		}
		Expect(names(things["CreateThingTag"])).To(Equal([]string{"thing-id", "label", "color", "request-id"}))
		Expect(names(things["UpdateThingTag"])).To(ContainElement("slug"))
	})

	It("requires none of a flattened resource's flags on an update, which changes only what it is given", func() {
		for _, fl := range things["UpdateThingTag"].Flags {
			Expect(fl.Required).To(BeFalse(), fl.Name)
		}
		var required []string
		for _, fl := range things["CreateThingTag"].Flags {
			if fl.Required {
				required = append(required, fl.Name)
			}
		}
		Expect(required).To(Equal([]string{"thing-id", "label"}))
	})

	It("marks reads, mutations and destruction", func() {
		Expect(things["GetThing"].ReadOnly).To(BeTrue())
		Expect(things["CreateThing"].ReadOnly).To(BeFalse())
		Expect(things["CreateThing"].Idempotent).To(BeTrue())
		Expect(things["CreateThing"].RequestIDField).To(Equal("request_id"))
		Expect(things["DeleteThing"].Destructive).To(BeTrue())
		Expect(things["ListThings"].PageSize).To(Equal(&surface.PageSize{Field: "page_size", Max: 100}))
	})

	It("marks an Update method's mask derivable, and no other method's", func() {
		Expect(things["UpdateThing"].UpdateMask).To(Equal(&surface.UpdateMask{Field: "update_mask", Resource: "thing"}))
		Expect(things["DeleteThing"].UpdateMask).To(BeNil(), "DeleteThing has an update_mask but isn't an Update method")
	})

	It("derives no mask whose field is deprecated, since the API no longer reads it", func() {
		const derived = `UpdateMask:     &surface.UpdateMask{Field: "update_mask", Resource: "thing"}`
		surfaceOf := func(set *descriptorpb.FileDescriptorSet) string {
			GinkgoHelper()
			res, err := run(set, "example/v1/example.proto")
			Expect(err).NotTo(HaveOccurred())
			for _, f := range res.GetFile() {
				if strings.HasSuffix(f.GetName(), "_surface.go") {
					return f.GetContent()
				}
			}
			Fail("no surface file generated")
			return ""
		}
		set := image("example.binpb")
		Expect(surfaceOf(set)).To(ContainSubstring(derived))

		var mask *descriptorpb.FieldDescriptorProto
		for _, f := range set.GetFile() {
			for _, m := range f.GetMessageType() {
				if f.GetName() == "example/v1/example.proto" && m.GetName() == "UpdateThingRequest" {
					for _, fd := range m.GetField() {
						if fd.GetName() == "update_mask" {
							mask = fd
						}
					}
				}
			}
		}
		Expect(mask).NotTo(BeNil())
		if mask.Options == nil {
			mask.Options = &descriptorpb.FieldOptions{}
		}
		mask.Options.Deprecated = proto.Bool(true)
		Expect(surfaceOf(set)).NotTo(ContainSubstring(derived))
	})

	It("keeps CLI paths and positionals, and derives a path where none is declared", func() {
		Expect(things["ListThings"].Commands).To(Equal([]string{"things list", "things ls"}))
		Expect(things["GetThing"].Commands).To(Equal([]string{"thing get"}))
		Expect(admin["GetStoreStats"].Commands).To(Equal([]string{"store-stats get"}))
		Expect(things["GetThing"].Positionals).To(Equal([]string{"thing_id"}))
	})

	It("makes tools by the service's mode and each method's exposure", func() {
		Expect(things["GetThing"].Tool.Name).To(Equal("get_thing"))
		Expect(things["WatchThing"].Tool.Name).To(Equal("watch_thing"))
		Expect(things["WatchThing"].StreamBound).To(BeEquivalentTo(50))
		Expect(examplev1.AdminServiceSurface.MCPMode).To(Equal(surface.MCPModeOptIn))
		Expect(admin["CompactStore"].Tool).To(BeNil())
		Expect(admin["GetStoreStats"].Tool.Name).To(Equal("get_store_stats"))
		Expect(examplev1.ThingServiceSurface.MCPInstructions).To(ContainSubstring("list_things"))
	})

	It("names schemas its embedded files hold, and builds requests of the right type", func() {
		for _, t := range []surface.Table{examplev1.ThingServiceSurface, examplev1.AdminServiceSurface} {
			for _, m := range t.Methods {
				_, err := fs.Stat(t.Schemas, m.RequestSchema)
				Expect(err).NotTo(HaveOccurred())
				if m.Tool != nil {
					_, err = fs.Stat(t.Schemas, m.Tool.ResultSchema)
					Expect(err).NotTo(HaveOccurred())
				}
				Expect(string(m.NewRequest().ProtoReflect().Descriptor().FullName())).To(Equal(m.Request))
				Expect(string(m.NewResponse().ProtoReflect().Descriptor().FullName())).To(Equal(m.Response))
			}
		}
	})
})

var _ = Describe("The command", Label("unit"), func() {
	It("prints its module version", func() {
		out, err := exec.Command("go", "run", "../..", "--version").Output()
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(string(out))).To(MatchRegexp(`^v\d+\.\d+\.\d+(\+\S+)?$`))
	})

	It("depends on no CLI, MCP or AWS package", func() {
		out, err := exec.Command("go", "list", "-deps", "../..", "../../../../surface").Output()
		Expect(err).NotTo(HaveOccurred())
		deps := strings.Fields(string(out))
		Expect(deps).To(ContainElement("google.golang.org/protobuf/compiler/protogen"))
		for _, dep := range deps {
			Expect(dep).NotTo(Or(
				ContainSubstring("spf13/cobra"),
				ContainSubstring("modelcontextprotocol"),
				ContainSubstring("mark3labs/mcp-go"),
				HavePrefix("github.com/aws/"),
			))
		}
	})
})

// schemaFiles lists the example's generated JSON Schemas.
func schemaFiles() []string {
	GinkgoHelper()
	var files []string
	root := path.Join(golden, "example/v1/surface_schemas")
	Expect(filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})).To(Succeed())
	Expect(files).NotTo(BeEmpty())
	return files
}
