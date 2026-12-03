// Package testkit lets specs run in parallel, in many worktrees at once,
// against emulators in Compose projects of their own. Every project gets a
// name no other run shares, publishes its ports on free host ports, and is
// taken down with its volumes when the spec ends, failed or not.
//
// Compose runs through `docker compose` from the PATH, against whatever
// container runtime the docker CLI reaches: DOCKER_HOST when it is set,
// such as podman's API socket, or the CLI's current context otherwise.
// Nothing here names podman or Docker Engine.
//
// Specs labelled Unit never reach a container runtime; those that need one
// are labelled Integration and call RequireRuntime first.
package testkit

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/onsi/ginkgo/v2"
)

// The spec labels (WR3 in docs/requirements.md).
const (
	Unit        = "unit"
	Integration = "integration"
)

// maxName is the longest RunName returns.
const maxName = 48

// RunName returns a name no other call, process or run shares, safe as a
// Compose project and container name: prefix, reduced to [a-z0-9-], then a
// random part and the Ginkgo parallel process, at most 48 characters.
func RunName(prefix string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(prefix) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	random := make([]byte, 5)
	_, _ = rand.Read(random)
	suffix := fmt.Sprintf("-%s-p%d", hex.EncodeToString(random), ginkgo.GinkgoParallelProcess())
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "run"
	}
	if room := maxName - len(suffix); len(base) > room {
		base = strings.TrimRight(base[:room], "-")
	}
	return base + suffix
}

// FreePort returns a TCP port on 127.0.0.1 that was free when asked. It
// fails the spec if no port is free.
func FreePort() int {
	ginkgo.GinkgoHelper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		ginkgo.Fail("testkit: no free port: " + err.Error())
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		ginkgo.Fail("testkit: closing the probe listener: " + err.Error())
	}
	return port
}

// File returns the path of one of testkit's Compose files, such as
// "dynamodb.yaml".
func File(name string) string {
	_, here, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(here), "compose", name)
}
