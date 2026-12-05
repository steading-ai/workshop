package version_test

import (
	"runtime/debug"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/steading-ai/workshop/version"
)

var _ = Describe("version", Label("unit"), func() {
	DescribeTable("Parse accepts a release version",
		func(in string, want version.Version) {
			Expect(version.Parse(in)).To(Equal(want))
		},
		Entry("with v", "v1.2.3", version.Version{Major: 1, Minor: 2, Patch: 3}),
		Entry("without v", "0.3.0", version.Version{Minor: 3}),
		Entry("with build metadata", "v0.3.0+20261202T100000Z.g0123456789ab.dirty", version.Version{Minor: 3, Build: "20261202T100000Z.g0123456789ab.dirty"}),
		Entry("large components", "v10.20.300", version.Version{Major: 10, Minor: 20, Patch: 300}),
	)

	DescribeTable("Parse rejects",
		func(in, message string) {
			_, err := version.Parse(in)
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("a pre-release suffix, naming it", "v1.2.3-rc.1", `pre-release suffix "-rc.1"`),
		Entry("a pre-release with build metadata", "v1.2.3-beta+abc", `pre-release suffix "-beta"`),
		Entry("too few components", "v1.2", "want vMAJOR.MINOR.PATCH"),
		Entry("too many components", "v1.2.3.4", "want vMAJOR.MINOR.PATCH"),
		Entry("a non-number", "v1.x.3", `component "x" is not a number`),
		Entry("a space", "v1. 2.3", "is not a number"),
		Entry("a leading zero", "v1.02.3", "leading zero"),
		Entry("an empty component", "v1..3", "is not a number"),
		Entry("an empty build identifier", "v1.2.3+a..b", "empty identifier"),
		Entry("a bad build character", "v1.2.3+a_b", `character '_'`),
		Entry("the empty string", "", "want vMAJOR.MINOR.PATCH"),
	)

	It("renders vX.Y.Z, with +build when set", func() {
		Expect(version.Version{Major: 1, Minor: 2, Patch: 3}.String()).To(Equal("v1.2.3"))
		Expect(version.Version{Major: 1, Minor: 2, Patch: 3, Build: "g0123"}.String()).To(Equal("v1.2.3+g0123"))
	})

	It("round-trips through String and Parse", func() {
		v := version.Version{Major: 4, Minor: 5, Patch: 6, Build: "unknown"}
		Expect(version.Parse(v.String())).To(Equal(v))
	})

	DescribeTable("Compare orders by number and ignores build metadata",
		func(a, b string, want int) {
			va, err := version.Parse(a)
			Expect(err).NotTo(HaveOccurred())
			vb, err := version.Parse(b)
			Expect(err).NotTo(HaveOccurred())
			Expect(version.Compare(va, vb)).To(Equal(want))
			Expect(version.AtLeast(va, vb)).To(Equal(want >= 0))
		},
		Entry("equal", "v1.2.3", "v1.2.3", 0),
		Entry("equal but for build", "v1.2.3+a", "v1.2.3+b", 0),
		Entry("major", "v2.0.0", "v1.9.9", 1),
		Entry("minor", "v1.2.0", "v1.10.0", -1),
		Entry("patch", "v1.2.4", "v1.2.3", 1),
	)

	Describe("WithBuildInfoFrom", func() {
		base := version.Version{Minor: 3}
		info := func(mainVersion string, settings map[string]string) func() (*debug.BuildInfo, bool) {
			return func() (*debug.BuildInfo, bool) {
				bi := &debug.BuildInfo{Main: debug.Module{Path: "github.com/steading-ai/workshop", Version: mainVersion}}
				for k, v := range settings {
					bi.Settings = append(bi.Settings, debug.BuildSetting{Key: k, Value: v})
				}
				return bi, true
			}
		}

		It("stamps a dirty build with its commit time, revision and the dirty mark", func() {
			v := version.WithBuildInfoFrom(base, info("(devel)", map[string]string{
				"vcs.revision": "0123456789abcdef0123", "vcs.time": "2026-12-02T10:00:00Z", "vcs.modified": "true",
			}))
			Expect(v.String()).To(Equal("v0.3.0+20261202T100000Z.g0123456789ab.dirty"))
		})

		It("leaves a release build without metadata", func() {
			v := version.WithBuildInfoFrom(base, info("v0.3.0", map[string]string{"vcs.modified": "false"}))
			Expect(v.String()).To(Equal("v0.3.0"))
		})

		It("stamps a dirty build of the release version, since the tree isn't the release", func() {
			v := version.WithBuildInfoFrom(base, info("v0.3.0", map[string]string{"vcs.revision": "abc", "vcs.modified": "true"}))
			Expect(v.String()).To(Equal("v0.3.0+gabc.dirty"))
		})

		It("stamps a clean development build with its commit, in UTC", func() {
			v := version.WithBuildInfoFrom(base, info("(devel)", map[string]string{
				"vcs.revision": "0123456789abcdef0123", "vcs.time": "2026-12-02T12:00:00+02:00", "vcs.modified": "false",
			}))
			Expect(v.String()).To(Equal("v0.3.0+20261202T100000Z.g0123456789ab"))
		})

		It("marks a build without VCS information unknown", func() {
			Expect(version.WithBuildInfoFrom(base, info("(devel)", nil)).String()).To(Equal("v0.3.0+unknown"))
			Expect(version.WithBuildInfoFrom(base, func() (*debug.BuildInfo, bool) { return nil, false }).String()).To(Equal("v0.3.0+unknown"))
		})

		It("replaces any metadata base already carried", func() {
			v := version.WithBuildInfoFrom(version.Version{Minor: 3, Build: "old"}, info("v0.3.0", nil))
			Expect(v.String()).To(Equal("v0.3.0"))
		})

		Context("when the module is a dependency of another main module", func() {
			consumer := func(deps ...*debug.Module) func() (*debug.BuildInfo, bool) {
				return func() (*debug.BuildInfo, bool) {
					return &debug.BuildInfo{
						Main: debug.Module{Path: "example.com/foundation", Version: "v0.3.0"},
						Deps: deps,
						Settings: []debug.BuildSetting{
							{Key: "vcs.revision", Value: "ffffffffffffffffffff"},
							{Key: "vcs.time", Value: "2026-12-02T10:00:00Z"},
							{Key: "vcs.modified", Value: "false"},
						},
					}, true
				}
			}

			It("is a release build when the dependency is exactly base", func() {
				v := version.WithBuildInfoFrom(base, consumer(&debug.Module{Path: "github.com/steading-ai/workshop", Version: "v0.3.0"}))
				Expect(v.String()).To(Equal("v0.3.0"))
			})

			It("is unknown, never the main module's commit, when the dependency is replaced", func() {
				v := version.WithBuildInfoFrom(base, consumer(&debug.Module{
					Path: "github.com/steading-ai/workshop", Version: "v0.3.0",
					Replace: &debug.Module{Path: "../workshop", Version: "(devel)"},
				}))
				Expect(v.String()).To(Equal("v0.3.0+unknown"))
			})

			It("is unknown when the dependency is another version", func() {
				v := version.WithBuildInfoFrom(base, consumer(&debug.Module{Path: "github.com/steading-ai/workshop", Version: "v0.2.0"}))
				Expect(v.String()).To(Equal("v0.3.0+unknown"))
			})

			It("is unknown when the module isn't listed, even if the main module's version matches", func() {
				Expect(version.WithBuildInfoFrom(base, consumer()).String()).To(Equal("v0.3.0+unknown"))
			})

			It("doesn't take a module whose path merely shares a prefix", func() {
				v := version.WithBuildInfoFrom(base, consumer(&debug.Module{Path: "github.com/steading-ai/work", Version: "v0.3.0"}))
				Expect(v.String()).To(Equal("v0.3.0+unknown"))
			})
		})

		Describe("a consumer's own module", func() {
			consumer := func(mainVersion string, settings map[string]string) func() (*debug.BuildInfo, bool) {
				return func() (*debug.BuildInfo, bool) {
					bi := &debug.BuildInfo{
						Main: debug.Module{Path: "example.com/consumer", Version: mainVersion},
						Deps: []*debug.Module{{Path: "github.com/steading-ai/workshop", Version: "v9.9.9"}},
					}
					for k, v := range settings {
						bi.Settings = append(bi.Settings, debug.BuildSetting{Key: k, Value: v})
					}
					return bi, true
				}
			}

			It("leaves the consumer's release build without metadata", func() {
				Expect(version.MainModuleFrom(base, consumer("v0.3.0", map[string]string{"vcs.modified": "false"})).String()).To(Equal("v0.3.0"))
				Expect(version.ForModule("example.com/consumer", base, consumer("v0.3.0", nil)).String()).To(Equal("v0.3.0"))
			})

			It("stamps the consumer's development build with its own commit", func() {
				v := version.MainModuleFrom(base, consumer("(devel)", map[string]string{
					"vcs.revision": "0123456789abcdef0123", "vcs.time": "2026-12-02T10:00:00Z", "vcs.modified": "false",
				}))
				Expect(v.String()).To(Equal("v0.3.0+20261202T100000Z.g0123456789ab"))
			})

			It("marks the consumer's modified tree dirty", func() {
				v := version.MainModuleFrom(base, consumer("v0.3.0", map[string]string{"vcs.revision": "abc", "vcs.modified": "true"}))
				Expect(v.String()).To(Equal("v0.3.0+gabc.dirty"))
			})

			It("marks a consumer's build without VCS information unknown", func() {
				Expect(version.MainModuleFrom(base, consumer("(devel)", nil)).String()).To(Equal("v0.3.0+unknown"))
				Expect(version.MainModuleFrom(base, func() (*debug.BuildInfo, bool) { return nil, false }).String()).To(Equal("v0.3.0+unknown"))
			})

			It("treats a named module that is only a dependency as WithBuildInfoFrom does", func() {
				Expect(version.ForModule("github.com/steading-ai/workshop", version.Version{Major: 9, Minor: 9, Patch: 9}, consumer("(devel)", nil)).String()).To(Equal("v9.9.9"))
				Expect(version.ForModule("github.com/steading-ai/workshop", base, consumer("(devel)", nil)).String()).To(Equal("v0.3.0+unknown"))
			})

			It("marks a consumer's build unknown when read fails or returns nothing, or the main module has no path", func() {
				calls := 0
				counted := func() (*debug.BuildInfo, bool) { calls++; return &debug.BuildInfo{}, false }
				Expect(version.MainModuleFrom(base, counted).String()).To(Equal("v0.3.0+unknown"))
				Expect(calls).To(Equal(1), "build information is read once")
				Expect(version.MainModuleFrom(base, func() (*debug.BuildInfo, bool) { return nil, true }).String()).To(Equal("v0.3.0+unknown"))
				noPath := func() (*debug.BuildInfo, bool) {
					return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}}}, true
				}
				Expect(version.MainModuleFrom(base, noPath).String()).To(Equal("v0.3.0+unknown"))
				Expect(version.ForModule("", base, noPath).String()).To(Equal("v0.3.0+unknown"))
			})

			It("marks a named dependency that is replaced, or at another version, unknown", func() {
				replaced := func() (*debug.BuildInfo, bool) {
					return &debug.BuildInfo{
						Main: debug.Module{Path: "example.com/consumer"},
						Deps: []*debug.Module{{Path: "example.com/lib", Version: "v0.3.0", Replace: &debug.Module{Path: "../lib"}}},
					}, true
				}
				Expect(version.ForModule("example.com/lib", base, replaced).String()).To(Equal("v0.3.0+unknown"))
				Expect(version.ForModule("github.com/steading-ai/workshop", version.Version{Major: 9}, consumer("(devel)", nil)).String()).To(Equal("v9.0.0+unknown"))
			})

			It("keeps WithBuildInfoFrom about Workshop, never the consumer's commit", func() {
				v := version.WithBuildInfoFrom(base, consumer("(devel)", map[string]string{"vcs.revision": "abc"}))
				Expect(v.String()).To(Equal("v0.3.0+unknown"))
			})
		})

		It("produces metadata that Parse accepts", func() {
			v := version.WithBuildInfoFrom(base, info("(devel)", map[string]string{
				"vcs.revision": "0123456789abcdef0123", "vcs.time": "2026-12-02T10:00:00Z", "vcs.modified": "true",
			}))
			Expect(version.Parse(v.String())).To(Equal(v))
		})
	})
})
