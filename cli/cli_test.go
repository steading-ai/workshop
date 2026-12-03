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
