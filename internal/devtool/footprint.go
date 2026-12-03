package devtool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

// FootprintFile is the file footprint writes by default.
const FootprintFile = "interface-footprint.json"

// Footprint is what an MCP interface puts in a model's context, in bytes
// of compact JSON as the server sends it. It is interface-footprint.json.
type Footprint struct {
	Inventory Inventory   `json:"inventory"`
	Tools     []ToolBytes `json:"tools"`
}

// Inventory is the interface as a whole.
type Inventory struct {
	Tools int `json:"tools"`
	// ModelVisibleBytes is every tool's name, description and input
	// schema together.
	ModelVisibleBytes int `json:"model_visible_bytes"`
	InstructionBytes  int `json:"instruction_bytes"`
	// MaxSchemaDepth is the deepest nesting of schemas in an input schema,
	// the top-level schema being 1.
	MaxSchemaDepth int `json:"max_schema_depth"`
	// Defs counts the $defs and definitions entries of every schema.
	Defs int `json:"defs"`
	// DuplicatedSentenceBytes is the bytes of each sentence the
	// descriptions repeat, counted for every occurrence after the first.
	DuplicatedSentenceBytes int `json:"duplicated_sentence_bytes"`
}

// ToolBytes is one tool. A field the tool lacks is 0.
type ToolBytes struct {
	Name              string `json:"name"`
	NameBytes         int    `json:"name_bytes"`
	DescriptionBytes  int    `json:"description_bytes"`
	InputSchemaBytes  int    `json:"input_schema_bytes"`
	OutputSchemaBytes int    `json:"output_schema_bytes"`
	// ModelVisibleBytes is the name, description and input schema.
	ModelVisibleBytes int `json:"model_visible_bytes"`
}

// Measure measures a describe output: one JSON object
// {"tools":[...],"instructions":"..."}, each tool as tools/list gives it.
func Measure(describe []byte) (Footprint, error) {
	var d struct {
		Tools        []map[string]json.RawMessage `json:"tools"`
		Instructions json.RawMessage              `json:"instructions"`
	}
	if err := json.Unmarshal(describe, &d); err != nil {
		return Footprint{}, fmt.Errorf("the describe output isn't {\"tools\":[...],\"instructions\":...}: %w", err)
	}
	var fp Footprint
	var descriptions []string
	for i, t := range d.Tools {
		var name, description string
		if err := json.Unmarshal(t["name"], &name); err != nil || name == "" {
			return Footprint{}, fmt.Errorf("tool %d of the describe output has no name", i+1)
		}
		if raw, ok := t["description"]; ok {
			if err := json.Unmarshal(raw, &description); err != nil {
				return Footprint{}, fmt.Errorf("tool %s: description: %w", name, err)
			}
		}
		descriptions = append(descriptions, description)
		tb := ToolBytes{
			Name:              name,
			NameBytes:         compactLen(t["name"]),
			DescriptionBytes:  compactLen(t["description"]),
			InputSchemaBytes:  compactLen(t["inputSchema"]),
			OutputSchemaBytes: compactLen(t["outputSchema"]),
		}
		tb.ModelVisibleBytes = tb.NameBytes + tb.DescriptionBytes + tb.InputSchemaBytes
		fp.Tools = append(fp.Tools, tb)
		fp.Inventory.ModelVisibleBytes += tb.ModelVisibleBytes

		for _, key := range []string{"inputSchema", "outputSchema"} {
			var schema any
			if raw, ok := t[key]; ok {
				if err := json.Unmarshal(raw, &schema); err != nil {
					return Footprint{}, fmt.Errorf("tool %s: %s: %w", name, key, err)
				}
			}
			fp.Inventory.Defs += countDefs(schema)
			if key == "inputSchema" {
				fp.Inventory.MaxSchemaDepth = max(fp.Inventory.MaxSchemaDepth, depth(schema))
			}
		}
	}
	slices.SortFunc(fp.Tools, func(a, b ToolBytes) int { return strings.Compare(a.Name, b.Name) })
	for i := 1; i < len(fp.Tools); i++ {
		if fp.Tools[i].Name == fp.Tools[i-1].Name {
			return Footprint{}, fmt.Errorf("the describe output has two tools named %s", fp.Tools[i].Name)
		}
	}
	if fp.Tools == nil {
		fp.Tools = []ToolBytes{}
	}
	fp.Inventory.Tools = len(fp.Tools)
	if s := string(d.Instructions); s != "" && s != `""` && s != "null" {
		fp.Inventory.InstructionBytes = compactLen(d.Instructions)
	}
	fp.Inventory.DuplicatedSentenceBytes = duplicatedSentenceBytes(descriptions)
	return fp, nil
}

// compactLen is the length of raw as compact JSON, or 0 when it is absent
// or null.
func compactLen(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return len(raw)
	}
	return b.Len()
}

// subschemaKeys are the keywords whose values are schemas, or maps or
// lists of them.
var subschemaKeys = []string{"properties", "patternProperties", "$defs", "definitions", "items", "prefixItems", "additionalProperties", "anyOf", "oneOf", "allOf", "not"}

// subschemas returns the schemas directly inside schema.
func subschemas(schema map[string]any) []map[string]any {
	var out []map[string]any
	add := func(v any) {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	for _, k := range subschemaKeys {
		switch v := schema[k].(type) {
		case map[string]any:
			if k == "properties" || k == "patternProperties" || k == "$defs" || k == "definitions" {
				keys := make([]string, 0, len(v))
				for key := range v {
					keys = append(keys, key)
				}
				slices.Sort(keys)
				for _, key := range keys {
					add(v[key])
				}
			} else {
				add(v)
			}
		case []any:
			for _, e := range v {
				add(e)
			}
		}
	}
	return out
}

func depth(v any) int {
	schema, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	deepest := 0
	for _, sub := range subschemas(schema) {
		deepest = max(deepest, depth(sub))
	}
	return 1 + deepest
}

func countDefs(v any) int {
	schema, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	n := 0
	for _, k := range []string{"$defs", "definitions"} {
		if defs, ok := schema[k].(map[string]any); ok {
			n += len(defs)
		}
	}
	for _, sub := range subschemas(schema) {
		n += countDefs(sub)
	}
	return n
}

// duplicatedSentenceBytes splits the descriptions into sentences, each
// ending at ., ! or ? before whitespace or the end, with its whitespace
// collapsed, and sums the bytes of every occurrence of a sentence after
// its first.
func duplicatedSentenceBytes(descriptions []string) int {
	seen := map[string]bool{}
	n := 0
	for _, d := range descriptions {
		for _, s := range sentences(d) {
			if seen[s] {
				n += len(s)
			}
			seen[s] = true
		}
	}
	return n
}

func sentences(text string) []string {
	words := strings.Fields(text)
	var out []string
	var cur []string
	for _, w := range words {
		cur = append(cur, w)
		if strings.ContainsAny(w[len(w)-1:], ".!?") {
			out = append(out, strings.Join(cur, " "))
			cur = nil
		}
	}
	if len(cur) > 0 {
		out = append(out, strings.Join(cur, " "))
	}
	return out
}

// Encode returns the footprint as interface-footprint.json holds it:
// indented, tools in name order, ending in a newline.
func (fp Footprint) Encode() []byte {
	b, err := json.MarshalIndent(fp, "", "  ")
	if err != nil {
		// A struct of strings and ints always marshals.
		panic("devtool: encode footprint: " + err.Error())
	}
	return append(b, '\n')
}

// OverBudget returns one line for every budget fp exceeds, naming the
// budget, the tool where there is one, the value and the limit, and one
// for every override naming a tool fp lacks.
func (fp Footprint) OverBudget(b Budget) []string {
	var over []string
	if b.Total > 0 && fp.Inventory.ModelVisibleBytes > b.Total {
		over = append(over, fmt.Sprintf("the tools together are %d bytes, over the total budget of %d", fp.Inventory.ModelVisibleBytes, b.Total))
	}
	if b.Instructions > 0 && fp.Inventory.InstructionBytes > b.Instructions {
		over = append(over, fmt.Sprintf("the instructions are %d bytes, over the instructions budget of %d", fp.Inventory.InstructionBytes, b.Instructions))
	}
	tools := map[string]bool{}
	for _, t := range fp.Tools {
		tools[t.Name] = true
		limit, which := b.ToolLimit(t.Name)
		if limit > 0 && t.ModelVisibleBytes > limit {
			over = append(over, fmt.Sprintf("tool %s is %d bytes, over the %s budget of %d", t.Name, t.ModelVisibleBytes, which, limit))
		}
	}
	for _, o := range b.Overrides {
		if name, _, _ := strings.Cut(o, "="); !tools[name] {
			over = append(over, fmt.Sprintf("the override %s names no tool of the interface; remove it or rename it with its tool", o))
		}
	}
	return over
}

// WriteDiff prints each tool whose model-visible bytes differ between old
// and fp, a tool only one has included, then the totals.
func WriteDiff(w io.Writer, old, fp Footprint) error {
	before := map[string]int{}
	for _, t := range old.Tools {
		before[t.Name] = t.ModelVisibleBytes
	}
	after := map[string]int{}
	for _, t := range fp.Tools {
		after[t.Name] = t.ModelVisibleBytes
	}
	var names []string
	for n := range before {
		names = append(names, n)
	}
	for n := range after {
		if _, ok := before[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintln(tw, "TOOL\tBEFORE\tAFTER\tDELTA\t")
	row := func(name string, b, a int, bOK, aOK bool) {
		bs, as := fmt.Sprint(b), fmt.Sprint(a)
		if !bOK {
			bs = "new"
		}
		if !aOK {
			as = "gone"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%+d\t\n", name, bs, as, a-b)
	}
	for _, n := range names {
		b, bOK := before[n]
		a, aOK := after[n]
		if bOK && aOK && a == b {
			continue
		}
		row(n, b, a, bOK, aOK)
	}
	row("total", old.Inventory.ModelVisibleBytes, fp.Inventory.ModelVisibleBytes, true, true)
	row("instructions", old.Inventory.InstructionBytes, fp.Inventory.InstructionBytes, true, true)
	return tw.Flush()
}

// FootprintOptions are footprint's flags.
type FootprintOptions struct {
	// DescribeCmd is a shell command, run from the repository root, that
	// prints the describe output, such as "go run ./cmd/x mcp --describe".
	DescribeCmd string
	// Out is the file to write, relative to the root unless absolute.
	Out string
	// Diff, when set, is an earlier footprint file to compare against.
	Diff string
}

// RunFootprint measures the interface DescribeCmd prints, writes the
// footprint to Out, prints the diff against Diff when set, and fails when
// a budget is exceeded, after writing.
func RunFootprint(ctx context.Context, root string, b Budget, opts FootprintOptions, stdout, stderr io.Writer) error {
	if opts.DescribeCmd == "" {
		return errors.New("footprint needs --describe-cmd, the command that prints the MCP interface")
	}
	if opts.Out == "" {
		opts.Out = FootprintFile
	}
	var old *Footprint
	if opts.Diff != "" {
		data, err := os.ReadFile(inRoot(root, opts.Diff))
		if err != nil {
			return fmt.Errorf("--diff: %w", err)
		}
		var shape map[string]json.RawMessage
		var f Footprint
		if err := json.Unmarshal(data, &shape); err != nil {
			return fmt.Errorf("--diff %s isn't a footprint file: %w", opts.Diff, err)
		}
		if _, ok := shape["tools"]; !ok {
			return fmt.Errorf("--diff %s isn't a footprint file: it has no tools", opts.Diff)
		}
		if _, ok := shape["inventory"]; !ok {
			return fmt.Errorf("--diff %s isn't a footprint file: it has no inventory", opts.Diff)
		}
		if err := json.Unmarshal(data, &f); err != nil {
			return fmt.Errorf("--diff %s isn't a footprint file: %w", opts.Diff, err)
		}
		old = &f
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", opts.DescribeCmd)
	cmd.Dir = root
	cmd.Stderr = stderr
	describe, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("--describe-cmd %q: %w", opts.DescribeCmd, err)
	}
	fp, err := Measure(describe)
	if err != nil {
		return fmt.Errorf("--describe-cmd %q: %w", opts.DescribeCmd, err)
	}
	if err := writeAtomic(inRoot(root, opts.Out), fp.Encode()); err != nil {
		return err
	}
	if old != nil {
		if err := WriteDiff(stdout, *old, fp); err != nil {
			return err
		}
	}
	if over := fp.OverBudget(b); len(over) > 0 {
		return fmt.Errorf("the MCP interface is over budget:\n  %s", strings.Join(over, "\n  "))
	}
	return nil
}

func inRoot(root, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}
