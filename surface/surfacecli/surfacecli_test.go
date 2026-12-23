package surfacecli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	"github.com/steading-ai/workshop/cli"
	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/internal/testdata/example/fake"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/rpcerror"
	"github.com/steading-ai/workshop/surface"
	"github.com/steading-ai/workshop/surface/surfacecli"
)

// syncBuffer is a buffer a running command writes while a spec reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type result struct {
	code           int
	stdout, stderr string
}

// object decodes one JSON object.
func object(s string) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal([]byte(strings.TrimSpace(s)), &m)).To(Succeed(), s)
	return m
}

var _ = Describe("Build", Label("unit"), func() {
	var (
		svc   *fake.Service
		deps  surfacecli.Deps
		opts  []surfacecli.Option
		stdin string
	)

	BeforeEach(func() {
		svc = &fake.Service{}
		client := svc.Client()
		deps = surfacecli.Deps{Caller: func(string) *connect.Client { return client }}
		opts = nil
		stdin = ""
	})

	tree := func() *cobra.Command {
		GinkgoHelper()
		root, err := surfacecli.Build([]surface.Table{examplev1.ThingServiceSurface}, deps, opts...)
		Expect(err).NotTo(HaveOccurred())
		root.Use = "example"
		return root
	}

	run := func(ctx context.Context, args ...string) result {
		GinkgoHelper()
		var out, errb bytes.Buffer
		code := cli.Run(tree(), args, strings.NewReader(stdin), &out, &errb, cli.WithContext(ctx))
		return result{code, out.String(), errb.String()}
	}

	It("returns a minted request_id in a failure's JSON, and a retry with it sends the same key", func(ctx SpecContext) {
		svc.CreateErr = connect.NewError(connect.CodeUnavailable, "try again")
		r := run(ctx, "thing", "create", "--thing", `{"title":"x"}`)
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(r.stdout).To(BeEmpty())
		failure := object(r.stderr)
		Expect(failure).To(HaveKeyWithValue("code", "unavailable"))
		key, _ := failure["request_id"].(string)
		Expect(key).To(MatchRegexp(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`))
		Expect(svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId()).To(Equal(key))

		svc.CreateErr = nil
		r = run(ctx, "thing", "create", "--thing", `{"title":"x"}`, "--request-id", key)
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId()).To(Equal(key))
		Expect(object(r.stdout)).NotTo(HaveKey("request_id"), "a key the caller gave isn't echoed")
	})

	It("prints a minted key with a success: in the JSON object, or on stderr in text mode", func(ctx SpecContext) {
		r := run(ctx, "thing", "create", "--thing", `{"title":"x"}`)
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		out := object(r.stdout)
		Expect(out).To(HaveKeyWithValue("request_id", svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId()))
		Expect(out).To(HaveKeyWithValue("thing", HaveKeyWithValue("thing_id", "t9")))

		r = run(ctx, "-o", "text", "thing", "create", "--thing", `{"title":"x"}`)
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(r.stdout).To(ContainSubstring("t9"))
		Expect(r.stderr).To(Equal("request_id: " + svc.Last("CreateThing").(*examplev1.CreateThingRequest).GetRequestId() + "\n"))
	})

	It("prints each message of a stream as a JSON line, in text mode too, and ends with status 0 when interrupted", func(ctx SpecContext) {
		svc.Watch, svc.WatchHold = 3, true
		for _, mode := range []string{"json", "text"} {
			runCtx, cancel := context.WithCancel(ctx)
			var out, errb syncBuffer
			done := make(chan int, 1)
			go func() {
				defer GinkgoRecover()
				done <- cli.Run(tree(), []string{"-o", mode, "thing", "watch", "t1"}, strings.NewReader(""), &out, &errb, cli.WithContext(runCtx))
			}()
			Eventually(func() int { return strings.Count(out.String(), "\n") }).Should(Equal(3))
			Consistently(done).WithTimeout(100*1e6).ShouldNot(Receive(), "the stream stays open")
			cancel()
			Eventually(done).Should(Receive(Equal(cli.ExitOK)))
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			for i, line := range lines {
				Expect(object(line)).To(HaveKeyWithValue("cursor", "c"+string(rune('1'+i))))
			}
			Expect(errb.String()).To(BeEmpty())
		}
	})

	It("ends a stream with status 0 on the interrupt signal", func(ctx SpecContext) {
		// Ginkgo handles SIGINT itself, and SIGUSR1 for progress reports, so the spec stands SIGUSR2 in for it.
		DeferCleanup(surfacecli.SetInterrupts(syscall.SIGUSR2))
		svc.Watch, svc.WatchHold = 3, true
		var out, errb syncBuffer
		done := make(chan int, 1)
		go func() {
			done <- cli.Run(tree(), []string{"thing", "watch", "t1"}, strings.NewReader(""), &out, &errb, cli.WithContext(ctx))
		}()
		Eventually(func() int { return strings.Count(out.String(), "\n") }).Should(Equal(3))
		Expect(syscall.Kill(os.Getpid(), syscall.SIGUSR2)).To(Succeed())
		Eventually(done).Should(Receive(Equal(cli.ExitOK)))
		Expect(errb.String()).To(BeEmpty())
	})

	It("fails a stream whose context reaches its deadline", func(ctx SpecContext) {
		svc.Watch, svc.WatchHold = 1, true
		deadline, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		r := run(deadline, "thing", "watch", "t1")
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(object(r.stderr)).To(HaveKeyWithValue("code", "deadline_exceeded"))
	})

	It("fails a stream that ends with an error", func(ctx SpecContext) {
		svc.Watch, svc.WatchErr = 1, fake.NotFound()
		r := run(ctx, "thing", "watch", "t1")
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(strings.Count(r.stdout, "\n")).To(Equal(1))
		Expect(object(r.stderr)).To(HaveKeyWithValue("reason", "not_found"))
	})

	It("prints the request's schema for --schema and sends nothing", func(ctx SpecContext) {
		r := run(ctx, "thing", "get", "--schema")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(object(r.stdout)).To(HaveKey("properties"))
		Expect(r.stdout).To(ContainSubstring("thing_id"))
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("runs a handwritten command Replace puts at a generated path", func(ctx SpecContext) {
		ran := false
		opts = append(opts, surfacecli.Replace("thing get", &cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { ran = true; return nil }}))
		r := run(ctx, "thing", "get", "t1")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(ran).To(BeTrue())
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("refuses Replace at a path no method claims, or with a command of another name", func() {
		_, err := surfacecli.Build([]surface.Table{examplev1.ThingServiceSurface}, deps,
			surfacecli.Replace("thing frob", &cobra.Command{Use: "frob"}),
			surfacecli.Replace("thing get", &cobra.Command{Use: "fetch"}))
		Expect(err).To(MatchError(ContainSubstring(`"thing frob", which no method claims`)))
		Expect(err).To(MatchError(ContainSubstring(`"fetch" at "thing get"`)))
	})

	It("fails to build when a generated flag takes a reserved name, naming it", func() {
		t := examplev1.ThingServiceSurface
		t.Methods = append([]surface.Method(nil), t.Methods...)
		for i, m := range t.Methods {
			if m.Name == "ListThings" {
				m.Flags = append([]surface.Flag{{Name: "token", Field: "token", Type: surface.FlagString}}, m.Flags...)
				t.Methods[i] = m
			}
		}
		_, err := surfacecli.Build([]surface.Table{t}, deps)
		Expect(err).To(MatchError(ContainSubstring("--token")))
		Expect(err).To(MatchError(ContainSubstring("ListThings")))
	})

	It("assembles a flattened field from its flags", func(ctx SpecContext) {
		r := run(ctx, "thing", "tag", "--thing-id", "t1", "--label", "urgent", "--note", "n")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got := svc.Last("TagThing").(*examplev1.TagThingRequest)
		Expect(got.GetTag().GetThingId()).To(Equal("t1"))
		Expect(got.GetTag().GetLabel()).To(Equal("urgent"))
		Expect(got.GetNote()).To(Equal("n"))
	})

	It("takes a flattened field nested in --file, and a flag sets one subfield, keeping the rest", func(ctx SpecContext) {
		file := filepath.Join(GinkgoT().TempDir(), "req.json")
		Expect(os.WriteFile(file, []byte(`{"tag":{"thing_id":"t1","label":"file","color":"red"}}`), 0o600)).To(Succeed())
		r := run(ctx, "thing", "tag", "--file", file)
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got := svc.Last("TagThing").(*examplev1.TagThingRequest)
		Expect(got.GetTag().GetLabel()).To(Equal("file"))

		r = run(ctx, "thing", "tag", "--file", file, "--label", "flag")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got = svc.Last("TagThing").(*examplev1.TagThingRequest)
		Expect(got.GetTag().GetThingId()).To(Equal("t1"))
		Expect(got.GetTag().GetLabel()).To(Equal("flag"))
		Expect(got.GetTag().GetColor()).To(Equal("red"))
	})

	It("derives an update's mask from a flattened resource's flags, and refuses an update that names no field", func(ctx SpecContext) {
		r := run(ctx, "thing-tag", "update", "g1", "--color", "blue")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got := svc.Last("UpdateThingTag").(*examplev1.UpdateThingTagRequest)
		Expect(got.GetTag().GetColor()).To(Equal("blue"))
		Expect(got.GetUpdateMask().GetPaths()).To(Equal([]string{"color"}))

		r = run(ctx, "thing-tag", "update", "g2")
		Expect(r.code).To(Equal(cli.ExitUsage))
		Expect(r.stderr).To(ContainSubstring("names no field to change"))
		Expect(svc.Last("UpdateThingTag").(*examplev1.UpdateThingTagRequest).GetTagId()).To(Equal("g1"), "nothing was sent")
	})

	It("names a flattened field's flag when a required subfield is missing", func(ctx SpecContext) {
		r := run(ctx, "thing", "tag", "--thing-id", "t1")
		Expect(r.code).To(Equal(cli.ExitUsage))
		Expect(r.stderr).To(ContainSubstring("needs --label, or --file giving tag.label"))
		Expect(svc.Last("TagThing")).To(BeNil())
	})

	It("builds the request from --file, then positionals, then flags, then the request hook", func(ctx SpecContext) {
		file := filepath.Join(GinkgoT().TempDir(), "req.json")
		Expect(os.WriteFile(file, []byte(`{"thing_id":"from-file","thing":{"title":"file","size":3},"request_id":"k-file"}`), 0o600)).To(Succeed())
		deps.RequestHook = func(_ *cobra.Command, m surface.Method, req proto.Message) error {
			Expect(m.Name).To(Equal("UpdateThing"))
			req.(*examplev1.UpdateThingRequest).RequestId = "k-hook"
			return nil
		}
		r := run(ctx, "thing", "update", "from-arg", "--file", file, "--thing", `{"title":"flag"}`)
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got := svc.Last("UpdateThing").(*examplev1.UpdateThingRequest)
		Expect(got.GetThingId()).To(Equal("from-arg"))
		Expect(got.GetThing().GetTitle()).To(Equal("flag"))
		Expect(got.GetThing().GetSize()).To(BeZero(), "a flag replaces the field --file gave")
		Expect(got.GetRequestId()).To(Equal("k-hook"))
		Expect(got.GetUpdateMask().GetPaths()).To(Equal([]string{"title"}))
	})

	It("sends --update-mask as its list of paths, comma-separated or repeated", func(ctx SpecContext) {
		for _, args := range [][]string{
			{"--update-mask", "title, size"},
			{"--update-mask", "title", "--update-mask", "size"},
		} {
			r := run(ctx, append([]string{"thing", "update", "t1", "--thing", `{"title":"a","size":2,"labels":["x"]}`}, args...)...)
			Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
			Expect(svc.Last("UpdateThing").(*examplev1.UpdateThingRequest).GetUpdateMask().GetPaths()).To(Equal([]string{"title", "size"}))
		}
	})

	It("adds the resource fields the request hook sets to the derived mask, and mints no key when the hook set one", func(ctx SpecContext) {
		deps.RequestHook = func(_ *cobra.Command, _ surface.Method, req proto.Message) error {
			u := req.(*examplev1.UpdateThingRequest)
			u.Thing.Labels = []string{"team"}
			u.RequestId = "k-hook"
			return nil
		}
		svc.UpdateErr = connect.NewError(connect.CodeUnavailable, "try again")
		r := run(ctx, "thing", "update", "t1", "--thing", `{"title":"a"}`)
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(object(r.stderr)).NotTo(HaveKey("request_id"), "the hook's key is the caller's, not a minted one")
		got := svc.Last("UpdateThing").(*examplev1.UpdateThingRequest)
		Expect(got.GetUpdateMask().GetPaths()).To(Equal([]string{"labels", "title"}))
		Expect(got.GetRequestId()).To(Equal("k-hook"))
	})

	It("reads numbers as they parse, sending a 64-bit value JSON can't hold exactly as a string", func(ctx SpecContext) {
		r := run(ctx, "things", "list", "--page-size", "+05")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(svc.Last("ListThings").(*examplev1.ListThingsRequest).GetPageSize()).To(BeEquivalentTo(5))
		r = run(ctx, "things", "list", "--page-size", "9007199254740993")
		Expect(r.code).To(Equal(cli.ExitUsage), "out of range for an int32")
	})

	It("fails with status 1 when --file can't be read from stdin", func(ctx SpecContext) {
		var out, errb bytes.Buffer
		code := cli.Run(tree(), []string{"thing", "get", "--file", "-"}, iotest(errors.New("disk on fire")), &out, &errb, cli.WithContext(ctx))
		Expect(code).To(Equal(cli.ExitFailure))
		Expect(object(errb.String())).To(HaveKeyWithValue("message", "--file - can't be read: disk on fire"))
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("says which --file is missing", func(ctx SpecContext) {
		missing := filepath.Join(GinkgoT().TempDir(), "nope.json")
		r := run(ctx, "thing", "get", "--file", missing)
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(object(r.stderr)).To(HaveKeyWithValue("message", "--file "+missing+" can't be read: no such file"))
	})

	DescribeTable("refuses an update mask given with no paths, which would change every field",
		func(ctx SpecContext, args ...string) {
			stdin = `{"update_mask":[]}`
			r := run(ctx, append([]string{"thing", "update", "t1", "--thing", `{"title":"a"}`}, args...)...)
			Expect(r.code).To(Equal(cli.ExitUsage), r.stderr)
			Expect(r.stderr).To(ContainSubstring("update_mask names no field"))
			Expect(svc.Last("UpdateThing")).To(BeNil())
		},
		Entry("an empty flag", "--update-mask", ""),
		Entry("a flag of only commas", "--update-mask", ","),
		Entry("an empty list in --file", "--file", "-"),
	)

	It("says why a derived mask is refused once, without repeating its code", func(ctx SpecContext) {
		r := run(ctx, "thing", "update", "t1", "--thing", "{}")
		Expect(r.code).To(Equal(cli.ExitUsage))
		Expect(object(r.stderr)["message"]).To(HavePrefix("thing names no field to change"))
	})

	It("takes the whole request from stdin, with positionals --file supplies", func(ctx SpecContext) {
		stdin = `{"thing_id":"t7"}`
		r := run(ctx, "thing", "get", "--file", "-")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		Expect(svc.Last("GetThing").(*examplev1.GetThingRequest).GetThingId()).To(Equal("t7"))
	})

	DescribeTable("refuses a malformed command line with status 2, sending nothing",
		func(ctx SpecContext, args ...string) {
			r := run(ctx, args...)
			Expect(r.code).To(Equal(cli.ExitUsage), r.stderr)
			Expect(object(r.stderr)).To(HaveKeyWithValue("reason", "invalid_argument"))
			Expect(r.stdout).To(BeEmpty())
			Expect(svc.Last("GetThing")).To(BeNil())
			Expect(svc.Last("ListThings")).To(BeNil())
			Expect(svc.Last("CreateThing")).To(BeNil())
		},
		Entry("too many positionals", "thing", "get", "t1", "t2"),
		Entry("too few positionals and no --file", "thing", "get"),
		Entry("a missing required flag", "thing", "create"),
		Entry("an enum value it doesn't take", "things", "list", "--priority", "p9"),
		Entry("an integer flag that isn't one", "things", "list", "--page-size", "ten"),
		Entry("a JSON flag that isn't JSON", "thing", "create", "--thing", "{"),
		Entry("a field the request doesn't have", "thing", "create", "--thing", `{"colour":"red"}`),
		Entry("a --file that isn't an object", "thing", "get", "--file", "-", "t1"),
	)

	It("counts a null in --file as not given, and reports a key the request doesn't have by name", func(ctx SpecContext) {
		stdin = `{"thing_id":null}`
		r := run(ctx, "thing", "get", "--file", "-")
		Expect(r.code).To(Equal(cli.ExitUsage))
		Expect(r.stderr).To(ContainSubstring("needs the argument thing_id"))
		stdin = `{"thingId":"t1"}`
		r = run(ctx, "thing", "get", "--file", "-")
		Expect(r.code).To(Equal(cli.ExitUsage))
		Expect(r.stderr).To(ContainSubstring("thingId"))
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("refuses a path that is both a command and a group, and hides a group holding only alternative paths", func() {
		t := examplev1.ThingServiceSurface
		t.Methods = append([]surface.Method(nil), t.Methods...)
		for i, m := range t.Methods {
			if m.Name == "ListThings" {
				m.Commands = []string{"things list", "stuff ls"}
				t.Methods[i] = m
			}
		}
		root, err := surfacecli.Build([]surface.Table{t}, deps)
		Expect(err).NotTo(HaveOccurred())
		stuff, _, err := root.Find([]string{"stuff"})
		Expect(err).NotTo(HaveOccurred())
		Expect(stuff.Hidden).To(BeTrue())

		for i, m := range t.Methods {
			if m.Name == "GetThing" {
				m.Commands = []string{"thing"}
				t.Methods[i] = m
			}
		}
		_, err = surfacecli.Build([]surface.Table{t}, deps)
		Expect(err).To(MatchError(ContainSubstring(`"thing" is a command of /example.v1.ThingService/GetThing and a group`)))
	})

	It("runs a method under each of its paths, listing only the first in help", func(ctx SpecContext) {
		r := run(ctx, "things", "ls", "--labels", "a", "--labels", "b,c", "--priority", "p1", "--page-size", "5")
		Expect(r.code).To(Equal(cli.ExitOK), r.stderr)
		got := svc.Last("ListThings").(*examplev1.ListThingsRequest)
		Expect(got.GetLabels()).To(Equal([]string{"a", "b,c"}))
		Expect(got.GetPriority()).To(Equal(examplev1.Priority_PRIORITY_P1))
		Expect(got.GetPageSize()).To(BeEquivalentTo(5))
		r = run(ctx, "things", "--help")
		Expect(r.stdout).To(ContainSubstring("list"))
		Expect(r.stdout).NotTo(ContainSubstring("ls "))
	})

	It("takes help from the proto comments", func(ctx SpecContext) {
		r := run(ctx, "thing", "delete", "--help")
		Expect(r.code).To(Equal(cli.ExitOK))
		Expect(r.stdout).To(ContainSubstring("DeleteThing deletes a thing. Its history can't be recovered."))
		Expect(r.stdout).To(ContainSubstring("delete <thing_id>"))
		Expect(r.stdout).To(ContainSubstring("request_id makes the call idempotent"))
		r = run(ctx, "thing", "--help")
		Expect(r.stdout).To(ContainSubstring("GetThing returns one thing."))
	})

	It("keeps backticks in a comment out of the flag's value name, and explains an uncommented idempotency key", func(ctx SpecContext) {
		t := examplev1.ThingServiceSurface
		t.Methods = slices.Clone(t.Methods)
		var quoted string
		for i, m := range t.Methods {
			m.Flags = slices.Clone(m.Flags)
			for j, f := range m.Flags {
				switch {
				case m.RequestIDField != "" && f.Field == m.RequestIDField:
					m.Flags[j].Help = ""
				case slices.Contains(m.Commands, "things list") && f.Type == surface.FlagString && !f.Repeated:
					m.Flags[j].Help = "the value `buildkite-agent meta-data get` reads"
					quoted = f.Name
				}
			}
			t.Methods[i] = m
		}
		help := func(path ...string) string {
			GinkgoHelper()
			root, err := surfacecli.Build([]surface.Table{t}, deps)
			Expect(err).NotTo(HaveOccurred())
			root.Use = "example"
			var out, errb bytes.Buffer
			code := cli.Run(root, append(path, "--help"), strings.NewReader(""), &out, &errb, cli.WithContext(ctx))
			Expect(code).To(Equal(cli.ExitOK), errb.String())
			return out.String()
		}
		Expect(quoted).NotTo(BeEmpty(), "things list has a single string flag to quote in")
		list := help("things", "list")
		Expect(list).To(MatchRegexp(`--`+quoted+` string\s+the value`), "the flag's value name is its type")
		Expect(list).To(ContainSubstring("the value 'buildkite-agent meta-data get' reads"))
		Expect(list).NotTo(MatchRegexp(`--\S+ buildkite-agent`), "the backticked text isn't a value name")
		Expect(help("thing", "create")).To(MatchRegexp(`--request-id string\s+the idempotency key; when none is given, one is minted and printed`))
	})

	It("fails the command with the request hook's error, before sending", func(ctx SpecContext) {
		deps.RequestHook = func(*cobra.Command, surface.Method, proto.Message) error {
			return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no project")
		}
		r := run(ctx, "thing", "get", "t1")
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(object(r.stderr)).To(HaveKeyWithValue("message", "no project"))
		Expect(svc.Last("GetThing")).To(BeNil())
	})

	It("hides an untyped server error's text", func(ctx SpecContext) {
		r := run(ctx, "thing", "get", "secret")
		Expect(r.code).To(Equal(cli.ExitFailure))
		Expect(r.stderr).NotTo(ContainSubstring("10.0.0.1"))
	})
})

// iotest returns a reader that fails with err.
func iotest(err error) io.Reader { return failing{err} }

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }
