package bash_test

import (
	"errors"
	"strings"
	"testing"

	"goodkind.io/gksyntax/shellparser"
	"goodkind.io/gksyntax/shellparser/bash"
)

// TestBashSyntax checks text that Zsh reads in a different way.
func TestBashSyntax(t *testing.T) {
	for text, want := range map[string]string{
		"coproc a":                     "(list (coprocess command))",
		"time -p a | b":                "(list (timed (pipe command command)))",
		"!":                            "(list (negated command))",
		"cat <<E\nno end":              "(list command)",
		"case x in a) b;& *) c;; esac": "(list (case (list command) (list command)))",
		"echo $(a @(b|c))":             "",
		"a @(b|c)":                     "",
		"ls &&":                        "",
		"echo ${":                      "",
		"echo $(if a)":                 "",
	} {
		tree, err := bash.Parse(text)

		switch {
		case want == "" && !errors.Is(err, shellparser.ErrSyntax):
			t.Errorf("Parse(%q) error = %v, want %v", text, err, shellparser.ErrSyntax)
		case want != "" && err != nil:
			t.Errorf("Parse(%q): %v", text, err)
		case want != "" && tree.String() != want:
			t.Errorf("Parse(%q) = %s, want %s", text, tree, want)
		}
	}
}

// TestHeredocLimit checks the limit at which Bash ends the process.
func TestHeredocLimit(t *testing.T) {
	const bashLimit = 16

	command := func(count int) string {
		return "cat" + strings.Repeat(" <<E", count) + strings.Repeat("\nE", count)
	}

	if _, err := bash.Parse(command(bashLimit)); err != nil {
		t.Errorf("Parse of %d heredocs: %v", bashLimit, err)
	}

	if _, err := bash.Parse(command(bashLimit + 1)); !errors.Is(err, shellparser.ErrLimit) {
		t.Errorf("Parse of %d heredocs error = %v, want %v", bashLimit+1, err, shellparser.ErrLimit)
	}
}
