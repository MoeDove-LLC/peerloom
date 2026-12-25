package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

type key struct{}

func program(ran *string) *Command {
	var name string
	var loud, quiet bool
	greet := &Command{Use: "greet WHO", Short: "Say hello", Long: "Say hello to somebody.", Example: "  tool people greet ada", Args: ExactArgs(1),
		RunE: func(cmd *Command, args []string) error {
			*ran = strings.Join(append(args, name, cmd.Context().Value(key{}).(string)), "|")
			if loud {
				*ran += "!"
			}
			return nil
		}}
	greet.Flags().StringVar(&name, "from", "", "who greets")
	greet.Flags().BoolVar(&loud, "loud", false, "shout")
	greet.Flags().BoolVar(&quiet, "quiet", false, "whisper")
	greet.MarkFlagRequired("from")
	greet.MarkFlagsMutuallyExclusive("loud", "quiet")
	group := &Command{Use: "people", Short: "About people"}
	group.AddCommand(greet)
	root := &Command{Use: "tool", Short: "A tool", Version: "1.2"}
	root.AddCommand(group, &Command{Use: "check [file]", Short: "Check", Args: MaximumNArgs(1), RunE: func(_ *Command, args []string) error { *ran = "check" + strings.Join(args, ","); return nil }},
		&Command{Use: "all", Short: "Everything", RunE: func(*Command, []string) error { *ran = "all"; return nil }})
	return root
}

func TestCommands(t *testing.T) {
	for _, x := range []struct{ typed, ran, out, err string }{
		{"people greet ada --from bob", "ada|bob|c", "", ""},
		{"people greet --from=bob --loud ada", "ada|bob|c!", "", ""},
		{"people greet --from bob -- --loud", "--loud|bob|c", "", ""},
		{"all", "all", "", ""},
		{"check", "check", "", ""},
		{"check x", "checkx", "", ""},
		{"", "", "Commands:\n  all     Everything\n  check   Check\n  people  About people\n", ""},
		{"--help", "", "Usage:\n  tool COMMAND\n", ""},
		{"help people greet", "", "Say hello to somebody.\n\nUsage:\n  tool people greet WHO [options]\n\nExamples:\n  tool people greet ada\n", ""},
		{"people greet --help", "", "      --from string   who greets\n", ""},
		{"people greet ada --from bob -h", "", "Say hello to somebody.", ""},
		{"people", "", "tool people COMMAND", ""},
		{"--version", "", "tool version 1.2\n", ""},
		{"nosuch", "", "", `tool has no command "nosuch"`},
		{"people nosuch", "", "", `tool people has no command "nosuch"`},
		{"help nosuch", "", "", `tool has no command "nosuch"`},
		{"--nosuch", "", "", "does not know the option --nosuch"},
		{"people --version", "", "", "does not know the option --version"},
		{"people greet --from bob", "", "", "wrong number of arguments, 0. Usage: tool people greet WHO [options]"},
		{"all x", "", "", "wrong number of arguments, 1. Usage: tool all"},
		{"check x y", "", "", "wrong number of arguments, 2"},
		{"people greet ada", "", "", "tool people greet needs --from"},
		{"people greet ada --from bob --loud --quiet", "", "", "--loud and --quiet do not go together"},
		{"people greet ada --form bob", "", "", "unknown flag: --form. See: tool people greet --help"},
	} {
		var ran string
		var out bytes.Buffer
		c := program(&ran)
		c.SetOut(&out)
		c.SetArgs(strings.Fields(x.typed))
		err := c.ExecuteContext(context.WithValue(t.Context(), key{}, "c"))
		if ran != x.ran || !strings.Contains(out.String(), x.out) || (x.out == "") != (out.Len() == 0) {
			t.Errorf("%q ran %q and printed %q", x.typed, ran, out.String())
		}
		if (err == nil) != (x.err == "") || err != nil && !strings.Contains(err.Error(), x.err) {
			t.Errorf("%q: %v", x.typed, err)
		}
	}
}
