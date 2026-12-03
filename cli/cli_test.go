package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/steading-ai/workshop/cli"
	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

var thing = &examplev1.Thing{
	ThingId:    "t1",
	Title:      "First",
	Priority:   examplev1.Priority_PRIORITY_P2,
	Labels:     []string{"a", "b"},
	Size:       42,
	CreateTime: timestamppb.New(mustTime("2026-12-03T09:12:12Z")),
	Attributes: map[string]string{"owner": "ivy", "tier": "gold"},
}

// tree is an in-memory command tree: "thing get <id>" prints a thing,
// "thing fail" returns err, and "thing exit" returns ExitError 3.
func tree(err error) *cobra.Command {
	root := &cobra.Command{Use: "example"}
	group := &cobra.Command{Use: "thing"}
	group.AddCommand(
		&cobra.Command{Use: "get <id>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, _ []string) error {
			return cli.PrinterFrom(c).Print(thing)
		}},
		&cobra.Command{Use: "fail", RunE: func(c *cobra.Command, _ []string) error {
			return err
		}},
		&cobra.Command{Use: "exit", RunE: func(*cobra.Command, []string) error {
			return &cli.ExitError{Code: 3}
		}},
	)
	root.AddCommand(group)
	return root
}

type result struct {
	status         int
	stdout, stderr string
}

func run(root *cobra.Command, terminal bool, args ...string) result {
	GinkgoHelper()
	var stdout, stderr bytes.Buffer
	status := cli.Run(root, args, strings.NewReader(""), &stdout, &stderr,
		cli.WithTerminal(func(io.Writer) bool { return terminal }))
	return result{status, stdout.String(), stderr.String()}
}

func failure(stderr string) map[string]any {
	GinkgoHelper()
	Expect(strings.Count(stderr, "\n")).To(Equal(1), stderr)
	var m map[string]any
	Expect(json.Unmarshal([]byte(stderr), &m)).To(Succeed(), stderr)
	return m
}

var _ = Describe("Run", Label("unit"), func() {
	It("exits 1 on failure, writes nothing to stdout, and one JSON object to stderr", func() {
		r := run(tree(rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing")), false, "thing", "fail")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(r.stdout).To(BeEmpty())
		m := failure(r.stderr)
		Expect(m).To(HaveKeyWithValue("code", "not_found"))
		Expect(m).To(HaveKeyWithValue("message", "no such thing"))
	})

	It("hides an untyped error's text", func() {
		r := run(tree(errors.New("dial tcp 10.0.0.1")), false, "thing", "fail")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(failure(r.stderr)).To(HaveKeyWithValue("message", "internal error"))
	})

	DescribeTable("exits 2 on a usage error, with a JSON object on stderr",
		func(args ...string) {
			r := run(tree(nil), false, args...)
			Expect(r.status).To(Equal(cli.ExitUsage))
			Expect(r.stdout).To(BeEmpty())
			Expect(failure(r.stderr)).To(HaveKeyWithValue("code", "invalid_argument"))
		},
		Entry("an unknown flag", "thing", "get", "t1", "--colour"),
		Entry("a wrong argument count", "thing", "get"),
		Entry("an unknown command", "things"),
		Entry("an unknown subcommand", "thing", "gte"),
		Entry("an unknown output mode", "thing", "get", "t1", "-o", "yaml"),
	)

	It("exits with a command's own status above 2", func() {
		r := run(tree(nil), false, "thing", "exit")
		Expect(r.status).To(Equal(3))
		Expect(r.stderr).To(BeEmpty())
	})

	It("exits 1 for an ExitError whose code can't be a command's own status, rendering its error", func() {
		for _, code := range []int{-1, 0, 2, 256} {
			root := &cobra.Command{Use: "example", RunE: func(*cobra.Command, []string) error {
				return &cli.ExitError{Code: code, Err: rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "gone")}
			}}
			r := run(root, false)
			Expect(r.status).To(Equal(cli.ExitFailure), "code %d", code)
			Expect(failure(r.stderr)).To(HaveKeyWithValue("message", "gone"))
		}
	})

	It("still reports a failure with --quiet", func() {
		r := run(tree(rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing")), false, "thing", "fail", "-q")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(failure(r.stderr)).To(HaveKeyWithValue("message", "no such thing"))
	})

	It("settles the output mode for a command under its own PersistentPreRunE", func() {
		root := tree(nil)
		shadow := &cobra.Command{Use: "shadow", PersistentPreRunE: func(*cobra.Command, []string) error { return nil }}
		shadow.AddCommand(&cobra.Command{Use: "get", RunE: func(c *cobra.Command, _ []string) error {
			return cli.PrinterFrom(c).Print(&examplev1.Thing{ThingId: "x"})
		}})
		root.AddCommand(shadow)
		Expect(run(root, false, "shadow", "get").stdout).To(Equal(`{"thing_id":"x"}` + "\n"))
		root = tree(nil)
		shadow = &cobra.Command{Use: "shadow", PersistentPreRunE: func(*cobra.Command, []string) error { return nil }}
		shadow.AddCommand(&cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { return nil }})
		root.AddCommand(shadow)
		Expect(run(root, false, "shadow", "get", "-o", "yaml").status).To(Equal(cli.ExitUsage))
	})

	It("keeps cobra's deprecation notices off stdout", func() {
		root := tree(nil)
		root.AddCommand(&cobra.Command{Use: "dep", Deprecated: "use thing get", RunE: func(c *cobra.Command, _ []string) error {
			return cli.PrinterFrom(c).Print(&examplev1.Thing{ThingId: "x"})
		}})
		old := &cobra.Command{Use: "old", RunE: func(*cobra.Command, []string) error {
			return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "gone")
		}}
		old.Flags().Bool("legacy", false, "")
		Expect(old.Flags().MarkDeprecated("legacy", "use nothing")).To(Succeed())
		root.AddCommand(old)

		r := run(root, false, "dep")
		Expect(r.stdout).To(Equal(`{"thing_id":"x"}` + "\n"))
		Expect(r.stderr).To(ContainSubstring("deprecated"))

		r = run(root, false, "old", "--legacy")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(r.stdout).To(BeEmpty())
	})

	It("prints help on stdout and exits 0", func() {
		for _, args := range [][]string{{"--help"}, {"help", "thing"}, {"thing"}, {"completion", "bash"}} {
			r := run(tree(nil), false, args...)
			Expect(r.status).To(Equal(cli.ExitOK), "%v", args)
			Expect(r.stdout).NotTo(BeEmpty(), "%v", args)
			Expect(r.stderr).To(BeEmpty(), "%v", args)
		}
	})

	It("prints the version on stdout", func() {
		root := tree(nil)
		root.Version = "1.2.3"
		r := run(root, false, "--version")
		Expect(r.status).To(Equal(cli.ExitOK))
		Expect(r.stdout).To(Equal("example version 1.2.3\n"))
		Expect(r.stderr).To(BeEmpty())
		root = tree(nil)
		root.Version = "1.2.3"
		Expect(run(root, false, "-v").stdout).To(Equal("example version 1.2.3\n"))
	})

	It("answers shell completion requests on stdout", func() {
		r := run(tree(nil), false, "__complete", "thi")
		Expect(r.status).To(Equal(cli.ExitOK))
		Expect(r.stdout).To(HavePrefix("thing\n"))
	})

	DescribeTable("exits 2 for an unknown topic of cobra's own commands",
		func(args ...string) {
			r := run(tree(nil), false, args...)
			Expect(r.status).To(Equal(cli.ExitUsage))
			Expect(r.stdout).To(BeEmpty())
			Expect(failure(r.stderr)).To(HaveKeyWithValue("code", "invalid_argument"))
		},
		Entry("help", "help", "nosuch"),
		Entry("completion", "completion", "nosuch"),
	)

	It("refuses a command tree it has already run", func() {
		root := tree(nil)
		run(root, false, "thing", "get", "t1")
		r := run(root, false, "thing", "get", "t1")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(failure(r.stderr)["message"]).To(ContainSubstring("already run"))
	})

	It("refuses to start when a command defines a reserved flag, naming it", func() {
		root := tree(nil)
		clash := &cobra.Command{Use: "clash", RunE: func(*cobra.Command, []string) error { return nil }}
		clash.Flags().StringP("format", "o", "", "")
		root.AddCommand(clash)
		r := run(root, false, "thing", "get", "t1")
		Expect(r.status).To(Equal(cli.ExitFailure))
		Expect(failure(r.stderr)["message"]).To(ContainSubstring(`"example clash" defines --format, which conflicts with the reserved flag --output (-o)`))
	})
})

var _ = Describe("Reserve", Label("unit"), func() {
	It("names each conflict once, by name or shorthand, at any depth", func() {
		root := tree(nil)
		root.PersistentFlags().BoolP("quick", "q", false, "")
		nested := &cobra.Command{Use: "nested"}
		nested.PersistentFlags().String("output", "", "")
		root.Commands()[0].AddCommand(nested)
		err := cli.Reserve(root)
		Expect(err).To(MatchError(`cli: "example" defines --quick, which conflicts with the reserved flag --quiet (-q)` + "\n" +
			`cli: "example thing nested" defines --output, which conflicts with the reserved flag --output (-o)`))
		Expect(cli.Reserve(tree(nil))).To(Succeed())
	})
})

var _ = Describe("Printer", Label("unit"), func() {
	It("prints one compact JSON line with short enum names when stdout isn't a terminal", func() {
		r := run(tree(nil), false, "thing", "get", "t1")
		Expect(r.status).To(Equal(cli.ExitOK))
		Expect(r.stdout).To(Equal(`{"thing_id":"t1","title":"First","priority":"p2","labels":["a","b"],"size":42,"create_time":"2026-12-03T09:12:12Z","attributes":{"owner":"ivy","tier":"gold"}}` + "\n"))
	})

	It("prints aligned text by default on a terminal, and JSON when asked", func() {
		r := run(tree(nil), true, "thing", "get", "t1")
		Expect(r.stdout).To(Equal(`thing_id:    t1
title:       First
priority:    p2
labels:      a, b
size:        42
create_time: 2026-12-03T09:12:12Z
attributes:
  owner: ivy
  tier:  gold
`))
		Expect(run(tree(nil), true, "thing", "get", "t1", "-o", "json").stdout).To(HavePrefix(`{"thing_id":"t1"`))
		Expect(run(tree(nil), false, "-o", "text", "thing", "get", "t1").stdout).To(HavePrefix("thing_id:"))
	})

	It("indents nested messages and lists repeated ones", func() {
		root := &cobra.Command{Use: "example", RunE: func(c *cobra.Command, _ []string) error {
			return cli.PrinterFrom(c).Print(&examplev1.ListThingsResponse{
				Things:        []*examplev1.Thing{{ThingId: "t1", Title: "One"}, {ThingId: "t2"}},
				NextPageToken: "n",
			})
		}}
		Expect(run(root, true).stdout).To(Equal(`things:
  - thing_id: t1
    title:    One
  - thing_id: t2
next_page_token: n
`))
	})

	It("shows empty messages, quotes ambiguous strings and writes unknown enum numbers", func() {
		print := func(m proto.Message) string {
			root := &cobra.Command{Use: "example", RunE: func(c *cobra.Command, _ []string) error {
				return cli.PrinterFrom(c).Print(m)
			}}
			return run(root, true).stdout
		}
		Expect(print(&examplev1.ListThingsResponse{Things: []*examplev1.Thing{{}, {ThingId: "a"}}})).To(Equal("things:\n  - {}\n  - thing_id: a\n"))
		Expect(print(&examplev1.GetThingResponse{Thing: &examplev1.Thing{}})).To(Equal("thing: {}\n"))
		Expect(print(&examplev1.DeleteThingResponse{})).To(Equal("{}\n"))
		Expect(print(&examplev1.Thing{Title: "a\nb: c", Labels: []string{"a, b", "c"}})).To(Equal(`title:  "a\nb: c"` + "\n" + `labels: "a, b", c` + "\n"))
		Expect(print(&examplev1.Thing{Title: "see https://example.com"})).To(Equal("title: see https://example.com\n"))
		Expect(print(&examplev1.Thing{Priority: examplev1.Priority(9)})).To(Equal("priority: 9\n"))
	})

	It("renders a message with its hook in text mode", func() {
		root := &cobra.Command{Use: "example", RunE: func(c *cobra.Command, _ []string) error {
			return cli.PrinterFrom(c).Print(&examplev1.GetThingResponse{Thing: thing})
		}}
		var stdout bytes.Buffer
		cli.Run(root, nil, strings.NewReader(""), &stdout, io.Discard,
			cli.WithTerminal(func(io.Writer) bool { return true }),
			cli.WithTextHook("example.v1.Thing", func(m proto.Message) (string, error) {
				return "thing " + m.(*examplev1.Thing).GetThingId() + "\n", nil
			}))
		Expect(stdout.String()).To(Equal("thing:\n  thing t1\n"))
	})

	It("prints nothing with --quiet", func() {
		r := run(tree(nil), false, "thing", "get", "t1", "--quiet")
		Expect(r.status).To(Equal(cli.ExitOK))
		Expect(r.stdout).To(BeEmpty())
	})
})

var _ = Describe("Printing what a runtime adds", Label("unit"), func() {
	// one runs a single command that does print with the Printer.
	one := func(print func(*cli.Printer) error, args ...string) result {
		GinkgoHelper()
		root := &cobra.Command{Use: "example", RunE: func(c *cobra.Command, _ []string) error { return print(cli.PrinterFrom(c)) }}
		return run(root, false, args...)
	}

	It("adds a minted key to the JSON object, or writes it to stderr in text mode", func() {
		r := one(func(p *cli.Printer) error { return p.PrintMinted(thing, "request_id", "k1") })
		var m map[string]any
		Expect(json.Unmarshal([]byte(r.stdout), &m)).To(Succeed())
		Expect(m).To(HaveKeyWithValue("request_id", "k1"))
		Expect(m).To(HaveKeyWithValue("thing_id", "t1"))
		Expect(r.stdout).To(HaveSuffix("}\n"))

		r = one(func(p *cli.Printer) error { return p.PrintMinted(&examplev1.DeleteThingResponse{}, "request_id", "k1") })
		Expect(r.stdout).To(Equal(`{"request_id":"k1"}` + "\n"))

		// A response with a request_id field that leaves it empty still
		// carries the key; one that sets it isn't given a second.
		r = one(func(p *cli.Printer) error { return p.PrintMinted(&examplev1.CreateThingRequest{}, "request_id", "k1") })
		Expect(r.stdout).To(Equal(`{"request_id":"k1"}` + "\n"))
		r = one(func(p *cli.Printer) error {
			return p.PrintMinted(&examplev1.CreateThingRequest{RequestId: "echoed"}, "request_id", "k1")
		})
		Expect(r.stdout).To(Equal(`{"request_id":"echoed"}` + "\n"))

		r = one(func(p *cli.Printer) error { return p.PrintMinted(thing, "request_id", "k1") }, "-o", "text")
		Expect(r.stdout).To(ContainSubstring("thing_id"))
		Expect(r.stdout).NotTo(ContainSubstring("k1"))
		Expect(r.stderr).To(Equal("request_id: k1\n"))
	})

	It("writes a stream's message as one JSON line in text mode too", func() {
		r := one(func(p *cli.Printer) error { return p.PrintLine(thing) }, "-o", "text")
		Expect(strings.Count(r.stdout, "\n")).To(Equal(1))
		Expect(r.stdout).To(HavePrefix(`{"thing_id":"t1"`))
	})

	It("renders a failure carrying a minted key with it as request_id, keeping the error's code", func() {
		failure := cli.Minted(rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing"), "k2")
		r := run(tree(failure), false, "thing", "fail")
		Expect(r.status).To(Equal(cli.ExitFailure))
		var m map[string]any
		Expect(json.Unmarshal([]byte(r.stderr), &m)).To(Succeed())
		Expect(m).To(HaveKeyWithValue("request_id", "k2"))
		Expect(m).To(HaveKeyWithValue("code", "not_found"))
		Expect(cli.Minted(nil, "k")).To(BeNil())
	})
})
