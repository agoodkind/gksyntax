package zsh_test

import (
	"testing"

	"goodkind.io/gksyntax/shellparser/zsh"
)

// TestZshSyntax checks text that Bash rejects or reads in a different way.
func TestZshSyntax(t *testing.T) {
	for text, want := range map[string]string{
		"{ a; } always { b; c; }":  "(list (always (list command) (list command command)))",
		"repeat 3 a":               "(list (loop (list command)))",
		"for i in x; { a; b }":     "(list (loop (list command command)))",
		"foreach x (a b) c; end":   "(list (loop (list command)))",
		"if [[ a ]] { b; }\n":      "(list (if (list test) (list command)))",
		"() { a; } x y; b":         "(list (function (list command)) command)",
		"a &| b":                   "(list (background command) command)",
		"typeset x=1 y=(a b); c":   "(list command command)",
		"time a | b":               "(list (timed (pipe command command)))",
		"coproc a; b":              "(list (coprocess command) command)",
		"coproc;":                  "(list (coprocess command))",
		"[[ a -pcre-match b ]]; c": "(list test command)",
		"echo =(a) **/*(.)":        "(list command)",
		"a 2>&1 | b":               "(list (pipe command command))",
		// Zsh checks these expansions when the command runs.
		"echo ${":      "(list command)",
		"echo $(if a)": "(list command)",
	} {
		tree, err := zsh.Parse(text)
		if err != nil {
			t.Errorf("Parse(%q): %v", text, err)
		} else if tree.String() != want {
			t.Errorf("Parse(%q) = %s, want %s", text, tree, want)
		}
	}
}
