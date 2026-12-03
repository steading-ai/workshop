package generate_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/santhosh-tekuri/jsonschema/v6"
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

	It("compile, with every reference resolved", func() {
		for _, f := range schemaFiles() {
			abs, err := filepath.Abs(f)
			Expect(err).NotTo(HaveOccurred())
			_, err = jsonschema.NewCompiler().Compile(abs)
			Expect(err).NotTo(HaveOccurred(), f)
		}
	})
})
