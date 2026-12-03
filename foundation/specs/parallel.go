package specs

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
)

// fixedPort matches an address with a nonzero port on the local host, or
// on any host when only the port is written, such as ":8080",
// "localhost:8080" or "http://127.0.0.1:8080/x".
var fixedPort = regexp.MustCompile(`(?:^|//|@)(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\])?:([1-9][0-9]{0,4})(?:$|/)`)

// binders are the calls whose address arguments CheckFixedPorts reads: a
// callee named for listening, dialling or serving.
var binders = regexp.MustCompile(`Listen|Dial|Serve`)

// CheckFixedPorts reports each fixed local TCP port in the module's spec
// files that two specs running at once would contend for: a string literal
// passed straight to a call named for listening, dialling or serving, such
// as net.Listen, or given as a composite literal's Addr. A literal only
// compared or printed isn't one. A spec listens on port 0 and reads the
// port it got.
func CheckFixedPorts(root string) error {
	paths, err := files(root, "_test.go")
	if err != nil {
		return err
	}
	var found []string
	for _, path := range paths {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%s: %w", rel(root, path), err)
		}
		check := func(e ast.Expr) {
			lit, ok := e.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return
			}
			if m := fixedPort.FindStringSubmatch(s); m != nil {
				found = append(found, fmt.Sprintf("%s:%d: %q fixes port %s; listen on port 0 and read the port the listener got",
					rel(root, path), fset.Position(lit.Pos()).Line, s, m[1]))
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if binders.MatchString(calleeName(n)) {
					for _, arg := range n.Args {
						check(arg)
					}
				}
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Addr" {
					check(n.Value)
				}
			}
			return true
		})
	}
	return problems(RuleFixedPort, found)
}

type fileState struct {
	size int64
	mod  time.Time
	mode fs.FileMode
}

// GuardTree records the working directory and the files under it, and
// returns a function that fails the running spec, naming RuleTreeWrite,
// when either has changed: a spec that writes outside GinkgoT().TempDir()
// into its package's directory, or changes directory, breaks the specs
// running beside it. Specs running in parallel processes share the
// directory, so a change one makes can fail another's guard.
func GuardTree() func() {
	dir, err := os.Getwd()
	if err != nil {
		ginkgo.Fail(fmt.Sprintf("%s: %v", RuleTreeWrite, err))
	}
	before := snapshot(dir)
	return func() {
		ginkgo.GinkgoHelper()
		if now, err := os.Getwd(); err != nil || now != dir {
			ginkgo.Fail(fmt.Sprintf("%s: the spec changed the working directory from %s to %s; it never changes", RuleTreeWrite, dir, now))
		}
		after := snapshot(dir)
		var changed []string
		for p, s := range after {
			if b, ok := before[p]; !ok || b != s {
				changed = append(changed, p)
			}
		}
		for p := range before {
			if _, ok := after[p]; !ok {
				changed = append(changed, p)
			}
		}
		if len(changed) > 0 {
			slices.Sort(changed)
			ginkgo.Fail(fmt.Sprintf("%s: the spec changed %v under %s; write only under GinkgoT().TempDir()", RuleTreeWrite, changed, dir))
		}
	}
}

// snapshot records the files under dir, outside hidden directories and
// node_modules, which no spec writes and which can be large.
func snapshot(dir string) map[string]fileState {
	out := map[string]fileState{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && path != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		state := fileState{mode: info.Mode()}
		if !d.IsDir() {
			state.size, state.mod = info.Size(), info.ModTime()
		}
		out[rel(dir, path)] = state
		return nil
	})
	return out
}
