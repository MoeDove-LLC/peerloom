// Package cli runs the commands of a program: it finds the one that was asked
// for, reads its flags and explains how it is used.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"
)

// Command does something, or groups other commands when it has any.
type Command struct {
	Use     string // the name, followed by what its arguments are called
	Short   string // one line for the list of commands
	Long    string // explains the command in its own help
	Example string
	Version string // answers --version; for the program itself
	// Args checks the number of arguments. Without it there may be none.
	Args func(n int) bool
	RunE func(cmd *Command, args []string) error

	parent    *Command
	children  []*Command
	flags     *pflag.FlagSet
	required  []string
	exclusive [][]string
	ctx       context.Context
	args      []string
	argsSet   bool
	out, err  io.Writer
}

func NoArgs(n int) bool { return n == 0 }

func ExactArgs(want int) func(int) bool { return func(n int) bool { return n == want } }

func MaximumNArgs(most int) func(int) bool { return func(n int) bool { return n <= most } }

func (c *Command) AddCommand(children ...*Command) {
	for _, x := range children {
		x.parent = c
	}
	c.children = append(c.children, children...)
}

// Flags are those of this command alone. No command passes its own on.
func (c *Command) Flags() *pflag.FlagSet {
	if c.flags == nil {
		c.flags = pflag.NewFlagSet(c.name(), pflag.ContinueOnError)
		c.flags.Usage = func() {}
	}
	return c.flags
}

func (c *Command) MarkFlagRequired(name string) { c.required = append(c.required, name) }

func (c *Command) MarkFlagsMutuallyExclusive(names ...string) {
	c.exclusive = append(c.exclusive, names)
}

// SetArgs replaces what was typed behind the program's name, for tests.
func (c *Command) SetArgs(args []string) { c.args, c.argsSet = args, true }

// SetOut sends what this command and those below it print to w.
func (c *Command) SetOut(w io.Writer) { c.out = w }

// SetErr does the same for warnings and progress.
func (c *Command) SetErr(w io.Writer) { c.err = w }

func (c *Command) OutOrStdout() io.Writer {
	for x := c; x != nil; x = x.parent {
		if x.out != nil {
			return x.out
		}
	}
	return os.Stdout
}

func (c *Command) ErrOrStderr() io.Writer {
	for x := c; x != nil; x = x.parent {
		if x.err != nil {
			return x.err
		}
	}
	return os.Stderr
}

func (c *Command) InOrStdin() io.Reader { return os.Stdin }
func (c *Command) Context() context.Context {
	return cmp.Or(c.ctx, context.Background())
}

// Execute runs the command that was typed. It prints no error, that is left to
// the caller.
func (c *Command) Execute() error { return c.ExecuteContext(context.Background()) }

func (c *Command) ExecuteContext(ctx context.Context) error {
	args := os.Args[1:]
	if c.argsSet {
		args = c.args
	}
	return c.run(ctx, args)
}

func (c *Command) run(ctx context.Context, args []string) error {
	if len(c.children) == 0 {
		return c.runLeaf(ctx, args)
	}
	if len(args) == 0 {
		return c.help()
	}
	switch first := args[0]; {
	case first == "--help" || first == "-h":
		return c.help()
	case first == "help":
		return c.helpAbout(args[1:])
	case c.Version != "" && (first == "--version" || first == "-v"):
		_, err := fmt.Fprintf(c.OutOrStdout(), "%s version %s\n", c.name(), c.Version)
		return err
	case strings.HasPrefix(first, "-"):
		return fmt.Errorf("%s does not know the option %s. See: %s --help", c.path(), first, c.path())
	}
	next, err := c.child(args[0])
	if err != nil {
		return err
	}
	return next.run(ctx, args[1:])
}

func (c *Command) runLeaf(ctx context.Context, args []string) error {
	f := c.Flags()
	if f.Lookup("help") == nil {
		f.BoolP("help", "h", false, "show this text")
	}
	if err := f.Parse(args); err != nil {
		return fmt.Errorf("%w. See: %s --help", err, c.path())
	}
	if wanted, _ := f.GetBool("help"); wanted {
		return c.help()
	}
	if check := c.Args; check == nil && f.NArg() > 0 || check != nil && !check(f.NArg()) {
		return fmt.Errorf("wrong number of arguments, %d. Usage: %s", f.NArg(), c.usage())
	}
	var missing []string
	for _, name := range c.required {
		if !f.Changed(name) {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s needs %s", c.path(), strings.Join(missing, ", "))
	}
	for _, names := range c.exclusive {
		var used []string
		for _, name := range names {
			if f.Changed(name) {
				used = append(used, "--"+name)
			}
		}
		if len(used) > 1 {
			return fmt.Errorf("%s do not go together", strings.Join(used, " and "))
		}
	}
	if c.RunE == nil {
		return errors.New(c.path() + " does nothing")
	}
	c.ctx = ctx
	return c.RunE(c, f.Args())
}

func (c *Command) helpAbout(names []string) error {
	for _, name := range names {
		next, err := c.child(name)
		if err != nil {
			return err
		}
		c = next
	}
	return c.help()
}

func (c *Command) child(name string) (*Command, error) {
	if i := slices.IndexFunc(c.children, func(x *Command) bool { return x.name() == name }); i >= 0 {
		return c.children[i], nil
	}
	return nil, fmt.Errorf("%s has no command %q. See: %s --help", c.path(), name, c.path())
}

func (c *Command) name() string {
	name, _, _ := strings.Cut(c.Use, " ")
	return name
}

func (c *Command) path() string {
	if c.parent == nil {
		return c.name()
	}
	return c.parent.path() + " " + c.name()
}

func (c *Command) usage() string {
	use := c.path() + strings.TrimPrefix(c.Use, c.name())
	switch {
	case len(c.children) > 0:
		return use + " COMMAND"
	case c.Flags().HasFlags():
		return use + " [options]"
	}
	return use
}

func (c *Command) help() error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nUsage:\n  %s\n", cmp.Or(c.Long, c.Short), c.usage())
	if c.Example != "" {
		fmt.Fprintf(&b, "\nExamples:\n%s\n", c.Example)
	}
	if len(c.children) > 0 {
		list := slices.SortedFunc(slices.Values(c.children), func(x, y *Command) int { return cmp.Compare(x.name(), y.name()) })
		width := 0
		for _, x := range list {
			width = max(width, len(x.name()))
		}
		b.WriteString("\nCommands:\n")
		for _, x := range list {
			fmt.Fprintf(&b, "  %-*s  %s\n", width, x.name(), x.Short)
		}
		fmt.Fprintf(&b, "\nMore about one of them: %s COMMAND --help\n", c.path())
	}
	if text := c.Flags().FlagUsages(); text != "" {
		fmt.Fprintf(&b, "\nOptions:\n%s", text)
	}
	_, err := io.WriteString(c.OutOrStdout(), b.String())
	return err
}
