// Package gk is the groundskeeper command line, as a library. A foundation
// ships its own binary by handing its Foundation to Main:
//
//	func main() { gk.Main(acme.Foundation) }
//
// The commands are init, plan, apply, check and version, each taking
// -C <dir> for the repository (default the current directory) and
// -o json|text for the output (default json unless stdout is a terminal).
//
// Exit statuses: 0 success or a clean check; 1 diagnostics, conflicts, or
// a repository or manifest that refuses the command; 2 a usage error;
// 3 an internal error, such as a failed write.
package gk

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/steading-ai/workshop/groundskeeper/foundation"
)

// The exit statuses.
const (
	ExitOK       = 0
	ExitFindings = 1
	ExitUsage    = 2
	ExitInternal = 3
)

// Main runs the command line for f and exits with its status.
func Main(f foundation.Foundation) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := Run(ctx, f, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// Run runs one command for f and returns its exit status. stdin is unused
// today and kept so commands can read input without an API change.
func Run(ctx context.Context, f foundation.Foundation, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printf(stderr, "%s", usage)
		return ExitUsage
	}
	cmd, ok := commands[args[0]]
	if !ok {
		if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
			printf(stdout, "%s", usage)
			return ExitOK
		}
		printf(stderr, "gk: unknown command %q\n\n%s", args[0], usage)
		return ExitUsage
	}

	o := &outputs{stdout: stdout, stderr: stderr}
	fs := flag.NewFlagSet("gk "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the repository's root `directory`")
	format := fs.String("o", "", "output `format`: json or text (default json unless stdout is a terminal)")
	run := cmd.flags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if fs.NArg() > 0 {
		printf(stderr, "gk %s: unexpected argument %q\n", args[0], fs.Arg(0))
		return ExitUsage
	}
	switch *format {
	case "":
		o.json = !isTerminal(stdout)
	case "json":
		o.json = true
	case "text":
	default:
		printf(stderr, "gk %s: -o must be json or text, not %q\n", args[0], *format)
		return ExitUsage
	}
	return run(ctx, f, *dir, o)
}

const usage = `usage: gk <command> [-C dir] [-o json|text] [flags]

commands:
  init     write groundskeeper.toml and apply it
  plan     show what apply would change
  apply    make the repository match the foundation
  check    report drift and run the components' checks
  version  print the foundation's and the engine's versions
`

type command struct {
	// flags registers the command's own flags and returns its body.
	flags func(fs *flag.FlagSet) func(ctx context.Context, f foundation.Foundation, dir string, o *outputs) int
}

var commands = map[string]command{
	"init":  {flags: initFlags},
	"plan":  {flags: func(*flag.FlagSet) func(context.Context, foundation.Foundation, string, *outputs) int { return runPlan }},
	"apply": {flags: applyFlags},
	"check": {flags: func(*flag.FlagSet) func(context.Context, foundation.Foundation, string, *outputs) int {
		return runCheck
	}},
	"version": {flags: func(*flag.FlagSet) func(context.Context, foundation.Foundation, string, *outputs) int {
		return runVersion
	}},
}

// outputs writes records to stdout and failures to stderr, as JSON lines
// or as text.
type outputs struct {
	stdout, stderr io.Writer
	json           bool
}

// record writes one record: v as a JSON line, or text as a line.
func (o *outputs) record(v any, text string) {
	if o.json {
		writeJSON(o.stdout, v)
		return
	}
	printf(o.stdout, "%s\n", text)
}

// note writes a line in text mode only; JSON output stays records alone.
func (o *outputs) note(text string) {
	if !o.json {
		printf(o.stdout, "%s\n", text)
	}
}

// fail reports err on stderr and returns code.
func (o *outputs) fail(code int, err error, nextStep string) int {
	if o.json {
		writeJSON(o.stderr, errorRecord{Error: err.Error(), NextStep: nextStep})
		return code
	}
	printf(o.stderr, "gk: %s\n", err)
	if nextStep != "" {
		printf(o.stderr, "next: %s\n", nextStep)
	}
	return code
}

type errorRecord struct {
	Error    string `json:"error"`
	NextStep string `json:"next_step,omitempty"`
}

func writeJSON(w io.Writer, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		// Every record is a struct of strings and ints.
		panic(fmt.Sprintf("gk: encode %T: %v", v, err))
	}
	_, _ = w.Write(append(data, '\n'))
}

// isTerminal reports whether w is a character device, such as a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// listFlag collects a repeated flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// printf writes to a terminal or pipe. A failed write has nowhere to be
// reported, so it is dropped.
func printf(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
