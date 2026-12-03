package foundation_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const demoProto = `syntax = "proto3";

package demo.v1;

import "google/api/field_behavior.proto";
import "steading/surface/v1/options.proto";

// GreetService greets.
service GreetService {
  // GetGreeting returns a greeting.
  rpc GetGreeting(GetGreetingRequest) returns (GetGreetingResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
    option (steading.surface.v1.method) = {cli: ["greeting get"]};
  }
}

// GetGreetingRequest names who to greet.
message GetGreetingRequest {
  // name is who to greet.
  string name = 1 [(google.api.field_behavior) = REQUIRED];
}

// GetGreetingResponse holds a greeting.
message GetGreetingResponse {
  // greeting is the greeting.
  string greeting = 1;
}
`

const demoMain = `// Command demo prints its MCP interface with --describe.
package main

import (
	"fmt"
	"os"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"

	demov1 "example.test/demo/gen/demo/v1"
	"github.com/steading-ai/workshop/mcpserver"
	"github.com/steading-ai/workshop/surface/surfacemcp"
)

func main() {
	if err := describe(); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func describe() error {
	client := connect.NewClient(connectinprocess.New(connect.NewServer()))
	tools, err := surfacemcp.Tools(demov1.GreetServiceSurface, client)
	if err != nil {
		return err
	}
	s, err := mcpserver.New(mcpserver.Config{Name: "demo", Version: "v0.0.0", Instructions: demov1.GreetServiceSurface.MCPInstructions, Tools: tools})
	if err != nil {
		return err
	}
	if len(os.Args) > 1 && os.Args[1] == "--describe" {
		_, err = os.Stdout.Write(s.Describe())
	}
	return err
}
`

// The interfaces component's acceptance spec: a disposable repository
// adopts every component, writes a one-RPC proto and a cmd/demo that
// describes its tools, and passes generate, check-generated, buf lint and
// hk check --all. It resolves Workshop from this working tree, so the
// devtool, plugins and runtimes it uses are this tree's.
var _ = Describe("adopting the interfaces component", Ordered, Label("integration"), func() {
	var repo, gkBin string

	run := func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"MISE_TRUSTED_CONFIG_PATHS="+repo,
			// Every module is already in the module cache: Workshop's own
			// requirements, through the replace below.
			"GOPROXY=off",
			"GOFLAGS=-mod=mod",
			"GOWORK=off",
		)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		return out.String(), err
	}
	write := func(name, content string) {
		GinkgoHelper()
		p := filepath.Join(repo, name)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
	}

	BeforeAll(func(ctx SpecContext) {
		workshopRoot, err := filepath.Abs("..")
		Expect(err).NotTo(HaveOccurred())
		gkBin = filepath.Join(GinkgoT().TempDir(), "gk")
		out, err := exec.CommandContext(ctx, "go", "build", "-o", gkBin, "./cmd/gk").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))

		repo = GinkgoT().TempDir()
		o, err := run(ctx, "git", "init", "--quiet")
		Expect(err).NotTo(HaveOccurred(), o)
		write("AGENTS.md", "# Demo\n")
		write("docs/index.md", "# Demo\n\nSee [the agents' guide](../AGENTS.md).\n")
		write("mise.toml", "[tools]\n")
		o, err = run(ctx, gkBin, "init", "-o", "text",
			"--var", "project=demo", "--var", "proto=true",
			"--var", "go_package_prefix=example.test/demo/gen",
			"--var", "describe_cmd=go run ./cmd/demo --describe")
		Expect(err).NotTo(HaveOccurred(), o)

		write("proto/demo/v1/demo.proto", demoProto)
		// A consumer adds googleapis after the managed section of buf.yaml
		// (docs/consuming.md); Workshop's own buf.lock pins it, so the
		// spec resolves nothing new.
		bufYAML, err := os.ReadFile(filepath.Join(repo, "buf.yaml"))
		Expect(err).NotTo(HaveOccurred())
		write("buf.yaml", string(bufYAML)+"deps:\n  - buf.build/googleapis/googleapis\n")
		lock, err := os.ReadFile(filepath.Join(workshopRoot, "buf.lock"))
		Expect(err).NotTo(HaveOccurred())
		write("buf.lock", string(lock))
		write("cmd/demo/main.go", demoMain)
		write("go.mod", "module example.test/demo\n\ngo 1.27.4\n\nrequire github.com/steading-ai/workshop v0.0.0\n\n"+
			"replace github.com/steading-ai/workshop => "+workshopRoot+"\n\ntool (\n"+
			"\tconnectrpc.com/connect/v2/cmd/protoc-gen-connect-go\n"+
			"\tgithub.com/steading-ai/workshop/cmd/buf-plugin-conventions\n"+
			"\tgithub.com/steading-ai/workshop/cmd/devtool\n"+
			"\tgithub.com/steading-ai/workshop/cmd/protoc-gen-surface\n"+
			"\tgithub.com/onsi/ginkgo/v2/ginkgo\n"+
			"\tgoogle.golang.org/protobuf/cmd/protoc-gen-go\n)\n")
		// gen/ doesn't exist until generate runs, so tidy tolerates its
		// missing package, then runs again once it does.
		for _, args := range [][]string{
			{"mise", "x", "--", "go", "mod", "tidy", "-e"},
			{"mise", "x", "--", "go", "tool", "devtool", "generate"},
			{"mise", "x", "--", "go", "mod", "tidy"},
		} {
			o, err := run(ctx, args[0], args[1:]...)
			Expect(err).NotTo(HaveOccurred(), strings.Join(args, " ")+"\n"+o)
		}
	}, NodeTimeout(10*60e9))

	It("generates the protos' Go code, surfaces and footprint, and check-generated finds nothing stale", func(ctx SpecContext) {
		for _, f := range []string{"gen/demo/v1/demo.pb.go", "gen/demo/v1/demov1connect/demo.connect.go", "gen/demo/v1/demo_surface.go", "interface-footprint.json"} {
			Expect(filepath.Join(repo, f)).To(BeAnExistingFile())
		}
		o, err := run(ctx, "mise", "x", "--", "go", "tool", "devtool", "check-generated")
		Expect(err).NotTo(HaveOccurred(), o)
	}, NodeTimeout(5*60e9))

	It("passes buf lint with the conventions plugin, and gk check, and a second apply changes nothing", func(ctx SpecContext) {
		o, err := run(ctx, "mise", "x", "--", "buf", "lint")
		Expect(err).NotTo(HaveOccurred(), o)
		o, err = run(ctx, gkBin, "check", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), o)
		o, err = run(ctx, gkBin, "apply", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), o)
		Expect(o).To(ContainSubstring("no changes"))
	}, NodeTimeout(5*60e9))

	It("passes the scaffolded conformance specs", func(ctx SpecContext) {
		o, err := run(ctx, "mise", "x", "--", "go", "tool", "devtool", "test", "--label", "unit")
		Expect(err).NotTo(HaveOccurred(), o)
		Expect(o).To(ContainSubstring("Conformance Suite"))
	}, NodeTimeout(5*60e9))

	It("passes hk check --all", func(ctx SpecContext) {
		o, err := run(ctx, "mise", "x", "--", "hk", "check", "--all")
		Expect(err).NotTo(HaveOccurred(), o)
		for _, step := range []string{"buf-lint", "check-generated", "golangci-lint"} {
			Expect(o).To(ContainSubstring("✔ "+step), "hk ran %s", step)
		}
	}, NodeTimeout(10*60e9))

	It("fails generate and hk check --all, naming the budget, once a tool is over footprint_per_tool", func(ctx SpecContext) {
		manifest := filepath.Join(repo, "groundskeeper.toml")
		data, err := os.ReadFile(manifest)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring("[vars]\n"))
		data = bytes.Replace(data, []byte("[vars]\n"), []byte("[vars]\nfootprint_per_tool = \"10\"\n"), 1)
		Expect(os.WriteFile(manifest, data, 0o644)).To(Succeed())
		o, err := run(ctx, gkBin, "apply", "-o", "text")
		Expect(err).NotTo(HaveOccurred(), o)
		Expect(os.ReadFile(filepath.Join(repo, "devtool.toml"))).To(ContainSubstring("per_tool = 10\n"))
		o, err = run(ctx, "mise", "x", "--", "go", "tool", "devtool", "generate")
		Expect(err).To(HaveOccurred(), o)
		Expect(o).To(MatchRegexp(`tool get_greeting is \d+ bytes, over the per_tool budget of 10`))
		o, err = run(ctx, "mise", "x", "--", "hk", "check", "--all")
		Expect(err).To(HaveOccurred(), o)
		Expect(o).To(MatchRegexp(`tool get_greeting is \d+ bytes, over the per_tool budget of 10`))
	}, NodeTimeout(10*60e9))
})
