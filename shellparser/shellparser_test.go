package shellparser_test

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"goodkind.io/gksyntax/shellparser"
	"goodkind.io/gksyntax/shellparser/bash"
	"goodkind.io/gksyntax/shellparser/zsh"
)

type parseFunc func(text string) (*shellparser.Node, error)

const (
	nestingDepth   = 1000
	extremeDepth   = 100_000
	stateRounds    = 3000
	callerCount    = 8
	callsPerCaller = 200
)

// commonTrees returns text that Bash and Zsh read in the same way, and its tree.
func commonTrees() map[string]string {
	return map[string]string{
		"":                            "list",
		"\n":                          "list",
		"# note; not a command":       "list",
		"ls":                          "(list command)",
		"ls;":                         "(list command)",
		"ls\npwd\n":                   "(list command command)",
		"FOO=bar make test":           "(list command)",
		"x=1":                         "(list assignment)",
		"x=1; a":                      "(list assignment command)",
		"declare -a x=(1 2)":          "(list command)",
		"a && b || c":                 "(list (or (and command command) command))",
		"a || b && c":                 "(list (and (or command command) command))",
		"a | b |& c":                  "(list (pipe command command command))",
		"a & b":                       "(list (background command) command)",
		"a; b & c":                    "(list command (background command) command)",
		"a && b &":                    "(list (background (and command command)))",
		"! a | b":                     "(list (negated (pipe command command)))",
		"(a; b)":                      "(list (subshell command command))",
		"{ a; b; }":                   "(list (group command command))",
		"if a; then b; fi":            "(list (if (list command) (list command)))",
		"if a; then b; else c; d; fi": "(list (if (list command) (list command) (list command command)))",
		"if a; then b; elif c; then d; fi": "(list (if (list command) (list command) " +
			"(list (if (list command) (list command)))))",
		"while a; do b; c; done":          "(list (loop (list command) (list command command)))",
		"until a; do b; done":             "(list (loop (list command) (list command)))",
		"for i in x y; do a; done":        "(list (loop (list command)))",
		"for ((i=0;i<3;i++)); do a; done": "(list (loop (list command)))",
		"select i in x; do a; done":       "(list (loop (list command)))",
		"case x in a) b;; c|d) e; f;; esac": "(list (case (list command) " +
			"(list command command)))",
		"case x in esac":                   "(list case)",
		"f() { a; b; }":                    "(list (function (list command command)))",
		"function f { a; }":                "(list (function (list command)))",
		"[[ a && ( b || ! c ) ]]":          "(list test)",
		"((a + 1))":                        "(list arithmetic)",
		"a > b 2>&1 < c >> d":              "(list command)",
		"cat <<'E'\nx; y | z $(\nE\nls":    "(list command command)",
		"cat <<E | sort\nx; y\nE\n":        "(list (pipe command command))",
		"git commit -m 'a; b && c | d'":    "(list command)",
		"git commit -m \"a; b && c\n\nd\"": "(list command)",
		"echo $(a; b) `c; d` ${x:-$(e)}":   "(list command)",
		"diff <(a; b) <(c)":                "(list command)",
		"a\\\nb":                           "(list command)",
		"for f in *.c; do if [ -f $f ]; then echo $f; else break; fi; done | sort > out &": "(list (background (pipe " +
			"(loop (list (if (list command) (list command) (list command)))) command)))",
	}
}

// invalidTexts returns text that Bash and Zsh reject.
func invalidTexts() []string {
	return []string{
		"if a; then",
		"ls && {",
		"'open",
		"\"open",
		"$(open",
		"a )",
		"}",
		";;",
		"((",
		"[[ a",
		"case x in",
		"a | | b",
		"a;;b",
		"fi",
		"for i in x; do a",
		"(a",
		"a <",
	}
}

// TestParsers applies the same checks to each parser.
func TestParsers(t *testing.T) {
	parsers := map[string]parseFunc{"bash": bash.Parse, "zsh": zsh.Parse}
	checks := map[string]func(*testing.T, parseFunc){
		"trees":              checkTrees,
		"invalid text":       checkInvalid,
		"limits":             checkLimits,
		"runs no commands":   checkRunsNoCommands,
		"independent parses": checkStateIndependence,
		"concurrent callers": checkConcurrentCallers,
	}

	for shell, parse := range parsers {
		for name, check := range checks {
			t.Run(shell+"/"+name, func(t *testing.T) { check(t, parse) })
		}
	}
}

func FuzzBash(f *testing.F) { fuzz(f, bash.Parse) }

func FuzzZsh(f *testing.F) { fuzz(f, zsh.Parse) }

func describe(parse parseFunc, text string) string {
	tree, err := parse(text)
	if err != nil {
		return err.Error()
	}

	return tree.String()
}

func checkTrees(t *testing.T, parse parseFunc) {
	t.Helper()

	for text, want := range commonTrees() {
		if got := describe(parse, text); got != want {
			t.Errorf("Parse(%q)\n got %s\nwant %s", text, got, want)
		}
	}
}

func checkInvalid(t *testing.T, parse parseFunc) {
	t.Helper()

	for _, text := range append(invalidTexts(), "a\x00b") {
		if _, err := parse(text); !errors.Is(err, shellparser.ErrSyntax) {
			t.Errorf("Parse(%q) error = %v, want %v", text, err, shellparser.ErrSyntax)
		}
	}
}

func checkLimits(t *testing.T, parse parseFunc) {
	t.Helper()

	nested := strings.Repeat("{ ", nestingDepth) + "a; " + strings.Repeat("}; ", nestingDepth)

	tree, err := parse(nested)
	if err != nil {
		t.Fatalf("Parse of %d nested groups: %v", nestingDepth, err)
	}

	depth := 0

	for node := tree; len(node.Children) > 0; node = node.Children[0] {
		depth++
	}

	if depth != nestingDepth+1 {
		t.Errorf("nesting depth = %d, want %d", depth, nestingDepth+1)
	}

	if _, err := parse(strings.Repeat("a", shellparser.MaximumLength+1)); !errors.Is(
		err,
		shellparser.ErrLimit,
	) {
		t.Errorf("Parse of long text error = %v, want %v", err, shellparser.ErrLimit)
	}

	// Each opener nests in a different part of a parser. The parser must return
	// an error and not exhaust the stack.
	for _, opener := range []string{"{ ", "(", "$(", "echo $(", "if ", "case x in a) ", "[[ ("} {
		if _, err := parse(strings.Repeat(opener, extremeDepth/len(opener))); err == nil {
			t.Errorf("Parse accepted unfinished %q", opener)
		}
	}

	if got := describe(parse, "ls"); got != "(list command)" {
		t.Errorf("Parse after limit errors = %s", got)
	}
}

func checkRunsNoCommands(t *testing.T, parse parseFunc) {
	t.Helper()

	marker := filepath.Join(t.TempDir(), "marker")
	for _, text := range []string{
		"mkdir " + marker,
		"echo $(mkdir " + marker + ")",
		"echo `mkdir " + marker + "`",
		"cat <(mkdir " + marker + ")",
		"x=$(mkdir " + marker + ")",
		"> " + marker,
		"cat <<E\n$(mkdir " + marker + ")\nE\n",
		"echo ${x:=$(mkdir " + marker + ")}",
		"trap 'mkdir " + marker + "' EXIT",
		"eval 'mkdir " + marker + "'",
	} {
		if _, err := parse(text); err != nil {
			t.Errorf("Parse(%q): %v", text, err)
		}

		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Parse(%q) created a file: %v", text, err)
		}
	}
}

// samples returns every shared text. It includes text that changes parser
// options, such as extended globs, inside an incomplete command.
func samples() []string {
	texts := append(
		invalidTexts(),
		"echo $(if a)",
		"echo $(a @(b|c)",
		"a @(b|c)",
		"x+=(a) $(",
		"f() { cat <<E",
	)

	for text := range commonTrees() {
		texts = append(texts, text)
	}

	return texts
}

func checkStateIndependence(t *testing.T, parse parseFunc) {
	t.Helper()

	texts := samples()
	want := make([]string, len(texts))

	for index, text := range texts {
		want[index] = describe(parse, text)
	}

	generator := rand.New(rand.NewPCG(1, 2))

	for range stateRounds {
		index := generator.IntN(len(texts))
		if got := describe(parse, texts[index]); got != want[index] {
			t.Fatalf("Parse(%q) changed from %s to %s", texts[index], want[index], got)
		}
	}
}

func checkConcurrentCallers(t *testing.T, parse parseFunc) {
	t.Helper()

	texts := samples()
	want := make([]string, len(texts))

	for index, text := range texts {
		want[index] = describe(parse, text)
	}

	var group sync.WaitGroup

	for caller := range callerCount {
		group.Go(func() {
			for call := range callsPerCaller {
				index := (caller*callsPerCaller + call) % len(texts)
				if got := describe(parse, texts[index]); got != want[index] {
					t.Errorf("concurrent Parse(%q) = %s, want %s", texts[index], got, want[index])
				}
			}
		})
	}

	group.Wait()
}

// fuzz sends changed shell text to a parser. A crash in the C code ends the
// test process, and a malformed tree returns an unknown error.
func fuzz(f *testing.F, parse parseFunc) {
	f.Helper()

	for _, text := range samples() {
		f.Add(text)
	}

	f.Fuzz(func(t *testing.T, text string) {
		first := describe(parse, text)

		_, err := parse(text)
		if err != nil && !errors.Is(err, shellparser.ErrSyntax) &&
			!errors.Is(err, shellparser.ErrLimit) {
			t.Fatalf("Parse(%q): %v", text, err)
		}

		if second := describe(parse, text); second != first {
			t.Fatalf("Parse(%q) changed from %s to %s", text, first, second)
		}
	})
}

// TestBothParsers uses both C parsers in one program and compares their trees.
func TestBothParsers(t *testing.T) {
	for text := range commonTrees() {
		fromBash, err := bash.Parse(text)
		if err != nil {
			t.Fatalf("bash.Parse(%q): %v", text, err)
		}

		fromZsh, err := zsh.Parse(text)
		if err != nil {
			t.Fatalf("zsh.Parse(%q): %v", text, err)
		}

		if fromBash.String() != fromZsh.String() {
			t.Errorf("Parse(%q)\nbash %s\n zsh %s", text, fromBash, fromZsh)
		}
	}
}
