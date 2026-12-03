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
	"strings"
	"text/template"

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

// ExitError ends a command with Code, a status from 3 to 255 that the
// command documents. Err, when set, is rendered on stderr like any failure.
// Any other Code is reserved or can't be an exit status, and Run exits 1
// instead.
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

// Minted returns err carrying the idempotency key a runtime minted for the
// failed call, which Run adds to the failure's JSON as request_id, so the
// caller can retry with it.
func Minted(err error, key string) error {
	if err == nil || key == "" {
		return err
	}
	return &mintedError{err: err, key: key}
}

type mintedError struct {
	err error
	key string
}

func (e *mintedError) Error() string { return e.err.Error() }
func (e *mintedError) Unwrap() error { return e.err }

// errDone ends a run that has already printed its answer, such as the
// version.
var errDone = errors.New("cli: done")

// usageError is a mistake in how the command was invoked.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }

// The reserved root flags and their shorthands.
var reserved = []struct{ name, short string }{{"output", "o"}, {"quiet", "q"}}

// ran marks a root Run has prepared, in its Annotations.
const ran = "steading.cli/run"

// Option adjusts Run.
type Option func(*Printer)

// WithContext runs the commands under ctx, so that ending it ends them.
// Run uses context.Background otherwise.
func WithContext(ctx context.Context) Option {
	return func(p *Printer) { p.ctx = ctx }
}

// WithTextHook renders messages of the full name name in text mode with
// hook in place of the reflection walker.
func WithTextHook(name string, hook TextHook) Option {
	return func(p *Printer) { p.hooks[name] = hook }
}

// WithTerminal overrides how Run decides whether stdout is a terminal.
func WithTerminal(isTerminal func(io.Writer) bool) Option {
	return func(p *Printer) { p.isTerminal = isTerminal }
}

// Run runs root with args and returns the exit status. root is a command
// tree Run hasn't been given before: Run adds the reserved root flags
// --output (-o) and --quiet (-q), refusing to start when a command already
// defines one of them or their shorthands, and gives every command a
// Printer, found with PrinterFrom.
//
// stdout carries only what commands print, help, the version and shell
// completion. cobra's own notices, such as a deprecation warning, go to
// stderr, ahead of any failure, so a command tree that marks a command or
// flag deprecated gives up the guarantee that a failure's stderr is one
// JSON object; the failure is still its last line.
func Run(root *cobra.Command, args []string, stdin io.Reader, stdout, stderr io.Writer, opts ...Option) int {
	p := &Printer{out: stdout, err: stderr, hooks: map[string]TextHook{}, isTerminal: isTerminal, ctx: context.Background()}
	for _, opt := range opts {
		opt(p)
	}
	if _, again := root.Annotations[ran]; again {
		writeFailure(stderr, connect.NewError(connect.CodeInternal, "cli: Run was given a command tree it has already run"))
		return ExitFailure
	}
	if err := Reserve(root); err != nil {
		writeFailure(stderr, connect.NewError(connect.CodeInternal, err.Error()))
		return ExitFailure
	}
	if root.Annotations == nil {
		root.Annotations = map[string]string{}
	}
	root.Annotations[ran] = ""
	pf := root.PersistentFlags()
	pf.StringVarP(&p.mode, "output", "o", "", "output format: json or text; json when stdout isn't a terminal")
	pf.BoolVarP(&p.quiet, "quiet", "q", false, "print nothing on success")
	check := p.resolve
	if version := root.Version; version != "" && root.Flags().Lookup("version") == nil {
		// cobra prints the version on the writer it gives its notices, so
		// Run declares the flag and prints the version itself.
		root.Version = ""
		var show bool
		short := "v"
		if root.Flags().ShorthandLookup(short) != nil || root.PersistentFlags().ShorthandLookup(short) != nil {
			short = ""
		}
		root.Flags().BoolVarP(&show, "version", short, false, "version for "+root.Name())
		check = func() error {
			if err := p.resolve(); err != nil || !show {
				return err
			}
			root.Version = version
			t, err := template.New("version").Parse(root.VersionTemplate())
			if err != nil {
				return err
			}
			if err := t.Execute(stdout, root); err != nil {
				return err
			}
			return errDone
		}
	}

	if args == nil {
		// cobra reads os.Args when given nil.
		args = []string{}
	}
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetErr(stderr)
	help := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		c.SetOut(stdout)
		help(c, args)
	})
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	root.InitDefaultHelpCmd()
	// The completion scripts are written to the writer root has when the
	// command is made.
	root.SetOut(stdout)
	root.InitDefaultCompletionCmd(args...)
	root.SetOut(stderr)
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		// The shell reads completions from stdout.
		root.SetOut(stdout)
	}
	for _, c := range root.Commands() {
		if c.Name() == "help" {
			c.Args = helpTopic
		}
	}
	wrapArgs(root, check)

	err := root.ExecuteContext(context.WithValue(p.ctx, printerKey{}, p))
	return exit(stderr, err)
}

// helpTopic refuses a help topic that names no command.
func helpTopic(c *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if found, rest, err := c.Root().Find(args); err != nil || len(rest) > 0 || found == nil {
		return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
	}
	return nil
}

// Reserve reports a command under root that defines a reserved flag, by
// name or shorthand.
func Reserve(root *cobra.Command) error {
	var errs []error
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		// LocalFlags holds the command's own flags, persistent ones
		// included, and none it inherits.
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			for _, r := range reserved {
				if f.Name == r.name || (f.Shorthand != "" && f.Shorthand == r.short) {
					errs = append(errs, fmt.Errorf("cli: %q defines --%s, which conflicts with the reserved flag --%s (-%s)", c.CommandPath(), f.Name, r.name, r.short))
				}
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return errors.Join(errs...)
}

// wrapArgs makes every command's argument validation report a usage error
// and settle the output mode, since cobra validates arguments after parsing
// flags and before any pre-run, for every command it runs. It gives a
// command that only groups others a run that prints its help, since cobra
// prints help and succeeds for a command with no run before it validates
// arguments.
func wrapArgs(c *cobra.Command, check func() error) {
	if !c.Runnable() && c.HasSubCommands() {
		c.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	}
	validate := c.Args
	c.Args = func(c *cobra.Command, args []string) error {
		if err := check(); err != nil {
			return err
		}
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
		wrapArgs(sub, check)
	}
}

func exit(stderr io.Writer, err error) int {
	if err == nil || errors.Is(err, errDone) {
		return ExitOK
	}
	if ue, ok := errors.AsType[usageError](err); ok {
		writeFailure(stderr, rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, ue.Error()))
		return ExitUsage
	}
	code := ExitFailure
	if ee, ok := errors.AsType[*ExitError](err); ok {
		if ee.Code > ExitUsage && ee.Code <= 255 {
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
	key := ""
	if me, ok := errors.AsType[*mintedError](err); ok {
		key = me.key
	}
	_, _ = stderr.Write(rpcerror.RenderCLI(err, key))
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
