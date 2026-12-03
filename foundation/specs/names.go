package specs

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// containers and leaves are Ginkgo's nodes that take a text first, with
// their focused, pending and excluded forms.
var (
	containers = ginkgoNames("Describe", "Context", "When", "DescribeTable", "DescribeTableSubtree")
	leaves     = ginkgoNames("It", "Specify", "Entry")
	entries    = ginkgoNames("Entry")
)

func ginkgoNames(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n], out["F"+n], out["P"+n], out["X"+n] = true, true, true, true
	}
	return out
}

// testFuncName is a go test function's name, which a spec text isn't.
var testFuncName = regexp.MustCompile(`^(Test|Benchmark|Fuzz|Example)[A-Z_0-9]`)

// CheckSpecNames reports, in the module's spec files, each literal text of
// an It or Specify that isn't a sentence of more than one word; each of an
// It, Specify or Entry that names a go test function, such as TestFoo; and
// each spec whose full text, its containers' texts and its own, another
// spec in the same file already has. An Entry's text labels a row of its
// table, so a single word is enough.
func CheckSpecNames(root string) error {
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
		seen := map[string]bool{}
		report := func(pos token.Pos, format string, args ...any) {
			p := fset.Position(pos)
			found = append(found, fmt.Sprintf("%s:%d: ", rel(root, path), p.Line)+fmt.Sprintf(format, args...))
		}
		var visit func(n ast.Node, within []string)
		visit = func(n ast.Node, within []string) {
			ast.Inspect(n, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := calleeName(call)
				text, literal := firstText(call)
				switch {
				case containers[name] && literal:
					for _, arg := range call.Args[1:] {
						visit(arg, append(within[:len(within):len(within)], text))
					}
					return false
				case leaves[name] && literal:
					switch {
					case testFuncName.MatchString(text):
						report(call.Pos(), "%s(%q) names a go test function; write what the spec shows as a sentence", name, text)
					case !entries[name] && !strings.Contains(strings.TrimSpace(text), " "):
						report(call.Pos(), "%s(%q) isn't a sentence; write what the spec shows", name, text)
					}
					full := strings.Join(append(within[:len(within):len(within)], text), " ")
					if seen[full] {
						report(call.Pos(), "%s(%q) repeats the full text %q of a spec earlier in the file", name, text, full)
					}
					seen[full] = true
				}
				return true
			})
		}
		visit(f, nil)
	}
	return problems(RuleSpecNames, found)
}

func calleeName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

// firstText returns a call's first argument when it is a string literal.
func firstText(call *ast.CallExpr) (string, bool) {
	if len(call.Args) == 0 {
		return "", false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
