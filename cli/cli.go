// Package cli is the input and output contract of a Steading command line,
// for the people and the agents who run it:
//
//   - exit status 0 on success, 1 on failure and 2 on a usage error, or a
//     status above 2 that a command chooses with ExitError;
//   - -o json or -o text, JSON by default when stdout isn't a terminal;
//   - a failure is one JSON object on stderr, rpcerror's CLI rendering,
//     with nothing written to stdout by the failure.
//
// JSON output is the codec's form: proto field names and short enum names.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

// The exit statuses Run returns.
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// ExitError ends a command with Code, a status above 2 that the command
// documents. Err, when set, is rendered on stderr like any failure. A Code
// of 2 or less is reserved, and Run exits 1 instead.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// usageError is a mistake in how the command was invoked.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }

// The reserved root flags, and their shorthands.
var reserved = map[string]string{"output": "o", "quiet": "q"}

// Option adjusts Run.
type Option func(*Printer)

// WithTextHook renders messages of the full name name in text mode with
// hook in place of the reflection walker.
func WithTextHook(name string, hook TextHook) Option {
	return func(p *Printer) { p.hooks[name] = hook }
}

// WithTerminal overrides how Run decides whether stdout is a terminal.
func WithTerminal(isTerminal func(io.Writer) bool) Option {
	return func(p *Printer) { p.isTerminal = isTerminal }
}

// Run runs root, a command tree not run before, with args and returns the
// exit status. It adds the reserved
// root flags --output (-o) and --quiet (-q), refusing to start when a
// command already defines one of them or their shorthands, and gives every
// command a Printer, found with PrinterFrom.
func Run(root *cobra.Command, args []string, stdin io.Reader, stdout, stderr io.Writer, opts ...Option) int {
	p := &Printer{out: stdout, hooks: map[string]TextHook{}, isTerminal: isTerminal}
	for _, opt := range opts {
		opt(p)
	}
	if err := Reserve(root); err != nil {
		writeFailure(stderr, connect.NewError(connect.CodeInternal, err.Error()))
		return ExitFailure
	}
	pf := root.PersistentFlags()
	pf.StringVarP(&p.mode, "output", "o", "", "output format: json or text; json when stdout isn't a terminal")
	pf.BoolVarP(&p.quiet, "quiet", "q", false, "print nothing on success")
	root.PersistentPreRunE = chainPreRun(root.PersistentPreRunE, func(*cobra.Command, []string) error {
		return p.resolve()
	})

	if args == nil {
		// cobra reads os.Args when given nil.
		args = []string{}
	}
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	wrapArgs(root)

	err := root.ExecuteContext(context.WithValue(context.Background(), printerKey{}, p))
	return exit(stderr, err)
}

// Reserve reports a command under root that defines a reserved flag, by
// name or shorthand.
func Reserve(root *cobra.Command) error {
	var errs []error
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, fs := range []*pflag.FlagSet{c.LocalFlags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				for name, short := range reserved {
					if f.Name == name || (f.Shorthand != "" && f.Shorthand == short) {
						errs = append(errs, fmt.Errorf("cli: %q defines --%s, which conflicts with the reserved flag --%s (-%s)", c.CommandPath(), f.Name, name, short))
					}
				}
			})
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return errors.Join(errs...)
}

func chainPreRun(next func(*cobra.Command, []string) error, first func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, args []string) error {
		if err := first(c, args); err != nil {
			return err
		}
		if next != nil {
			return next(c, args)
		}
		return nil
	}
}

// wrapArgs makes every command's argument validation report a usage error,
// and gives a command that only groups others a run that refuses arguments
// and prints its help otherwise, since cobra prints help and succeeds for a
// command with no run before it validates arguments.
func wrapArgs(c *cobra.Command) {
	if !c.Runnable() && c.HasSubCommands() {
		c.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	}
	validate := c.Args
	c.Args = func(c *cobra.Command, args []string) error {
		var err error
		switch {
		case validate != nil:
			err = validate(c, args)
		case c.HasSubCommands() && len(args) > 0:
			err = fmt.Errorf("unknown command %q for %q", args[0], c.CommandPath())
		}
		if err != nil {
			return usageError{err}
		}
		return nil
	}
	for _, sub := range c.Commands() {
		wrapArgs(sub)
	}
}

func exit(stderr io.Writer, err error) int {
	if err == nil {
		return ExitOK
	}
	if ue, ok := errors.AsType[usageError](err); ok {
		writeFailure(stderr, rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, ue.Error()))
		return ExitUsage
	}
	code := ExitFailure
	if ee, ok := errors.AsType[*ExitError](err); ok {
		if ee.Code > ExitUsage {
			code = ee.Code
		}
		if ee.Err == nil {
			return code
		}
		err = ee.Err
	}
	writeFailure(stderr, err)
	return code
}

func writeFailure(stderr io.Writer, err error) {
	_, _ = stderr.Write(rpcerror.RenderCLI(err, ""))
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
