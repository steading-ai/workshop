package generate_test

import (
	"bytes"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/steading-ai/workshop/codec"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
)

// offline is the base URL the testdata copy of the 2020-12 metaschema is
// loaded under; the validator reserves the official URLs for its own copy.
const offline = "https://metaschema.invalid/2020-12/"

// metaschema compiles the offline copy of the 2020-12 metaschema in
// testdata/metaschema, with each document's $id moved to the offline base.
func metaschema() *jsonschema.Schema {
	GinkgoHelper()
	c := jsonschema.NewCompiler()
	root := filepath.Join(testdata, "metaschema", "2020-12")
	Expect(filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		Expect(err).NotTo(HaveOccurred())
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		Expect(err).NotTo(HaveOccurred())
		m := doc.(map[string]any)
		m["$id"] = strings.Replace(m["$id"].(string), "https://json-schema.org/draft/2020-12/", offline, 1)
		return c.AddResource(m["$id"].(string), m)
	})).To(Succeed())
	sch, err := c.Compile(offline + "schema")
	Expect(err).NotTo(HaveOccurred())
	return sch
}

// validate checks a JSON document against one of the example's schemas.
func validate(schema string, data []byte) error {
	GinkgoHelper()
	abs, err := filepath.Abs(filepath.Join(golden, "example/v1/surface_schemas", schema))
	Expect(err).NotTo(HaveOccurred())
	sch, err := jsonschema.NewCompiler().Compile(abs)
	Expect(err).NotTo(HaveOccurred())
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	Expect(err).NotTo(HaveOccurred())
	return sch.Validate(doc)
}

var _ = Describe("Generated JSON Schemas", Label("unit"), func() {
	It("validate against the offline 2020-12 metaschema", func() {
		meta := metaschema()
		for _, f := range schemaFiles() {
			data, err := os.ReadFile(f)
			Expect(err).NotTo(HaveOccurred())
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			Expect(err).NotTo(HaveOccurred())
			Expect(meta.Validate(doc)).To(Succeed(), f)
		}
	})

	It("catch a schema the metaschema forbids", func() {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"type":"thing","required":"name"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(metaschema().Validate(doc)).NotTo(Succeed())
	})

	It("accept what the codec writes for each tool result", func() {
		huge := int64(1)<<53 + 1
		thing := &examplev1.Thing{
			ThingId: "t1", Title: "x", Priority: examplev1.Priority(99), Size: huge,
			Labels: []string{"a"}, Attributes: map[string]string{"k": "v"},
			CreateTime: timestamppb.New(time.Unix(0, 0)),
		}
		results := map[string]proto.Message{
			"AdminService/GetStoreStats": &examplev1.GetStoreStatsResponse{TotalBytes: 1<<63 + 1, Ratio: math.NaN()},
			"ThingService/GetThing":      &examplev1.GetThingResponse{Thing: thing},
			"ThingService/ListThings":    &examplev1.ListThingsResponse{Things: []*examplev1.Thing{thing}, NextPageToken: "n"},
			"ThingService/DeleteThing":   &examplev1.DeleteThingResponse{},
		}
		for name, msg := range results {
			data, err := codec.Marshal(msg)
			Expect(err).NotTo(HaveOccurred())
			Expect(validate(name+".result.json", data)).To(Succeed(), "%s: %s", name, data)
		}

		By("including the request_id a mutation's result carries")
		data, err := codec.Marshal(&examplev1.CreateThingResponse{Thing: thing})
		Expect(err).NotTo(HaveOccurred())
		withID := strings.TrimSuffix(string(data), "}") + `,"request_id":"r1"}`
		Expect(validate("ThingService/CreateThing.result.json", []byte(withID))).To(Succeed())

		By("wrapping a stream tool's messages with the last cursor")
		change, err := codec.Marshal(&examplev1.WatchThingResponse{Cursor: "c1", Thing: thing})
		Expect(err).NotTo(HaveOccurred())
		batch := `{"messages":[` + string(change) + `],"cursor":"c1"}`
		Expect(validate("ThingService/WatchThing.result.json", []byte(batch))).To(Succeed())
	})

	It("accept a request the codec writes, and refuse an unknown field", func() {
		data, err := codec.Marshal(&examplev1.CreateThingRequest{
			Thing:     &examplev1.Thing{Title: "x", Priority: examplev1.Priority_PRIORITY_P2, Size: 12},
			RequestId: "r1",
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(validate("ThingService/CreateThing.request.json", data)).To(Succeed())
		Expect(validate("ThingService/CreateThing.request.json", []byte(`{"thing":{"title":"x"},"priorty":"p1"}`))).NotTo(Succeed())
	})

	It("compile, with every reference resolved", func() {
		for _, f := range schemaFiles() {
			abs, err := filepath.Abs(f)
			Expect(err).NotTo(HaveOccurred())
			_, err = jsonschema.NewCompiler().Compile(abs)
			Expect(err).NotTo(HaveOccurred(), f)
		}
	})
})
