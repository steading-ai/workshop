package surfacev1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
)

// The package's descriptors, as the generated code registers them.
const pkg protoreflect.FullName = "steading.surface.v1"

// extensions lists every extension declared in pkg's files, at file level
// or nested in a message.
func extensions() []protoreflect.ExtensionDescriptor {
	var out []protoreflect.ExtensionDescriptor
	var inMessages func(protoreflect.MessageDescriptors)
	inMessages = func(ms protoreflect.MessageDescriptors) {
		for i := range ms.Len() {
			m := ms.Get(i)
			for j := range m.Extensions().Len() {
				out = append(out, m.Extensions().Get(j))
			}
			inMessages(m.Messages())
		}
	}
	protoregistry.GlobalFiles.RangeFilesByPackage(pkg, func(f protoreflect.FileDescriptor) bool {
		for i := range f.Extensions().Len() {
			out = append(out, f.Extensions().Get(i))
		}
		inMessages(f.Messages())
		return true
	})
	return out
}

var _ = Describe("steading.surface.v1", Label("unit"), func() {
	It("declares the options ADR 0002 fixes", func() {
		Expect(surfacev1.E_Method.TypeDescriptor().Number()).To(BeEquivalentTo(50801))
		Expect(surfacev1.E_Field.TypeDescriptor().Number()).To(BeEquivalentTo(50802))
	})

	It("keeps every extension number in 50800-50899 and unique (WR4)", func() {
		exts := extensions()
		Expect(exts).NotTo(BeEmpty())
		seen := map[protoreflect.FieldNumber]protoreflect.FullName{}
		for _, x := range exts {
			Expect(x.Number()).To(SatisfyAll(BeNumerically(">=", 50800), BeNumerically("<=", 50899)),
				"%s uses extension number %d", x.FullName(), x.Number())
			Expect(seen).NotTo(HaveKey(x.Number()), "%s reuses %d", x.FullName(), x.Number())
			seen[x.Number()] = x.FullName()
		}
	})

	It("gives every CommonReason a next step and a default code", func() {
		values := surfacev1.CommonReason(0).Descriptor().Values()
		for i := range values.Len() {
			v := values.Get(i)
			if v.Number() == 0 {
				continue
			}
			opts := proto.GetExtension(v.Options(), surfacev1.E_EnumValue).(*surfacev1.EnumValueSurface)
			Expect(opts.GetNextStep()).NotTo(BeEmpty(), "%s has no next_step", v.Name())
			Expect(opts.GetDefaultCode()).NotTo(Equal(surfacev1.Code_CODE_UNSPECIFIED), "%s has no default_code", v.Name())
		}
	})
})
