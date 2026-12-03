package testkit

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
)

// Options adjusts Up.
type Options struct {
	// Project is the Compose project name; RunName("testkit") when empty.
	Project string
	// Env is added to the environment Compose interpolates the file with.
	Env []string
	// Timeout bounds bringing the project up and healthy; 2 minutes when
	// zero.
	Timeout time.Duration
}

// Compose is one running Compose project.
type Compose struct {
	Project string
	File    string
	env     []string
}

// Up starts the Compose file as a project of its own with `docker compose
// up -d --wait`, waiting for every service to be healthy, and registers
// Down with DeferCleanup first, so the project is taken down when the spec
// ends even if Up itself fails. It fails the spec if the project doesn't
// come up.
func Up(ctx context.Context, file string, opts Options) *Compose {
	ginkgo.GinkgoHelper()
	c := &Compose{Project: opts.Project, File: file, env: opts.Env}
	if c.Project == "" {
		c.Project = RunName("testkit")
	}
	ginkgo.DeferCleanup(func() {
		if err := c.Down(); err != nil {
			ginkgo.Fail(err.Error())
		}
	})
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := c.run(ctx, "up", "--detach", "--wait"); err != nil {
		ginkgo.Fail(err.Error())
	}
	return c
}

// Down removes the project's containers, networks, volumes and orphans.
// Up registers it, so specs needn't call it.
func (c *Compose) Down() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err := c.run(ctx, "down", "--volumes", "--remove-orphans", "--timeout", "5")
	return err
}

// Port returns the host port that publishes service's containerPort. It
// fails the spec if the port isn't published.
func (c *Compose) Port(service string, containerPort int) int {
	ginkgo.GinkgoHelper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := c.run(ctx, "port", service, strconv.Itoa(containerPort))
	if err != nil {
		ginkgo.Fail(err.Error())
	}
	// One line per published address, such as 127.0.0.1:49153 or
	// [::]:49153; every one names the same port.
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	_, port, err := net.SplitHostPort(strings.TrimSpace(line))
	n, convErr := strconv.Atoi(port)
	if err != nil || convErr != nil || n == 0 {
		ginkgo.Fail(fmt.Sprintf("testkit: %s publishes %s:%d at %q, not a host port", c.Project, service, containerPort, out))
	}
	return n
}

func (c *Compose) run(ctx context.Context, args ...string) (string, error) {
	full := append([]string{"compose", "--project-name", c.Project, "--file", c.File}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Env = append(os.Environ(), c.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("testkit: docker %s: %w\n%s", strings.Join(full, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// RequireRuntime makes sure the docker CLI reaches a container runtime.
// When it doesn't, a spec labelled Integration fails, since it exists to
// run against one, and any other spec is skipped; either way the reason
// names DOCKER_HOST and the CLI's error. A spec labelled Unit and not
// Integration fails without asking, since it may not reach a runtime
// (WR3).
func RequireRuntime() {
	ginkgo.GinkgoHelper()
	fail, reason := runtimeVerdict(ginkgo.CurrentSpecReport().Labels())
	switch {
	case reason == "":
	case fail:
		ginkgo.Fail(reason)
	default:
		ginkgo.Skip(reason)
	}
}

// runtimeVerdict asks the docker CLI for the server's version, and returns
// an empty reason when it answers, or why not and whether a spec with
// labels should fail rather than skip.
func runtimeVerdict(labels []string) (fail bool, reason string) {
	if slices.Contains(labels, Unit) && !slices.Contains(labels, Integration) {
		return true, "testkit: RequireRuntime is for integration specs; a unit spec can't reach a container runtime (WR3)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		host := "DOCKER_HOST is unset, so the docker CLI used its current context"
		if h := os.Getenv("DOCKER_HOST"); h != "" {
			host = "DOCKER_HOST is " + h
		}
		return slices.Contains(labels, Integration), fmt.Sprintf("testkit: no container runtime: %s: %v: %s", host, err, strings.TrimSpace(stderr.String()))
	}
	return false, ""
}
