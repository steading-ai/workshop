// Command buf-plugin-conventions is a buf check plugin that enforces the API
// conventions of docs/adr/0002-api-conventions.md and
// docs/api-conventions.md inside buf lint. docs/api-lint.md describes each
// rule. A module enables the rules by listing the category API, or a rule's
// ID, under lint.use.
package main

import "buf.build/go/bufplugin/check"

func main() { check.Main(Spec) }
