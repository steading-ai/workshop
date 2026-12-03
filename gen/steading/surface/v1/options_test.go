package surfacev1_test

import (
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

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

	It("registers this package's extensions", func() {
		Expect(extensions()).To(HaveLen(4))
	})

	It("keeps every extension number in the proto module in 50800-50899 and unique (WR4)", func() {
		// WR4 covers the whole module under proto/, not only the packages
		// linked into this binary, so the spec reads buf's own build of it.
		root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "proto"))
		Expect(err).NotTo(HaveOccurred())
		out, err := exec.Command("buf", "build", root, "--exclude-imports", "--output", "-#format=binpb").Output()
		Expect(err).NotTo(HaveOccurred(), "buf build %s", root)
		var image descriptorpb.FileDescriptorSet
		Expect(proto.Unmarshal(out, &image)).To(Succeed())

		type ext struct {
			name   string
			number int32
		}
		var exts []ext
		var inMessages func(prefix string, ms []*descriptorpb.DescriptorProto)
		inMessages = func(prefix string, ms []*descriptorpb.DescriptorProto) {
			for _, m := range ms {
				for _, x := range m.GetExtension() {
					exts = append(exts, ext{prefix + m.GetName() + "." + x.GetName(), x.GetNumber()})
				}
				inMessages(prefix+m.GetName()+".", m.GetNestedType())
			}
		}
		for _, f := range image.GetFile() {
			for _, x := range f.GetExtension() {
				exts = append(exts, ext{f.GetPackage() + "." + x.GetName(), x.GetNumber()})
			}
			inMessages(f.GetPackage()+".", f.GetMessageType())
		}
		Expect(exts).NotTo(BeEmpty())
		seen := map[int32]string{}
		for _, x := range exts {
			Expect(x.number).To(SatisfyAll(BeNumerically(">=", 50800), BeNumerically("<=", 50899)),
				"%s uses extension number %d", x.name, x.number)
			Expect(seen).NotTo(HaveKey(x.number), "%s reuses %d", x.name, x.number)
			seen[x.number] = x.name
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
