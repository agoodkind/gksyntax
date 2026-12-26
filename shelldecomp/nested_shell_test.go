package shelldecomp

import (
	"slices"
	"testing"
)

// innermostShells returns the text of each shell region that does not contain
// another shell region. An unresolved region has an "unresolved:" prefix.
func innermostShells(decomposition *Decomposition) []string {
	var found []string

	for _, region := range decomposition.EmbeddedRegions() {
		if region.Lang != LangShell {
			continue
		}

		if region.Unresolved {
			found = append(found, "unresolved:"+region.Text)

			continue
		}

		var nested []string
		if region.Parsed != nil {
			nested = innermostShells(region.Parsed)
		}

		if len(nested) == 0 {
			nested = []string{region.Text}
		}

		found = append(found, nested...)
	}

	return found
}

func TestNestedShellText(t *testing.T) {
	cases := map[string][]string{
		// Each interpreter and option form.
		"bash -c 'a; b'":                 {"a; b"},
		"bash -lc 'a; b'":                {"a; b"},
		"bash -c -l 'a; b'":              {"a; b"},
		"bash -o pipefail -c 'a; b'":     {"a; b"},
		"bash -eo pipefail -c 'a; b'":    {"a; b"},
		"bash --norc -c 'a; b' name arg": {"a; b"},
		"bash --rcfile file -c 'a; b'":   {"a; b"},
		"bash -c -- 'a; b'":              {"a; b"},
		"bash '-c' 'a; b'":               {"a; b"},
		"zsh -opipefail -c 'a; b'":       {"a; b"},
		"/bin/dash -c 'a; b'":            {"a; b"},
		"ksh -c 'a; b'":                  {"a; b"},
		"dash <<'E'\na\nb\nE":            {"a\nb\n"},

		// Text in the current shell or on another host.
		"eval 'a; b'":                  {"a; b"},
		"eval a \\; b":                 {"a ; b"},
		"command eval 'a; b'":          {"a; b"},
		"ssh host a \\; b":             {"a ; b"},
		"ssh -p 22 host 'a; b' c":      {"a; b c"},
		"ssh host -p 22 'a; b'":        {"a; b"},
		"ssh -oBatchMode=yes host 'a'": {"a"},
		"ssh -- host 'a; b'":           {"a; b"},

		// Programs that run another command.
		"find . -exec a \\; -exec sh -c 'b; c' \\;": {"a", "b; c"},
		"find . -ok sh -c 'a; b' ';'":               {"a; b"},
		"xargs -n 1 sh -c 'a; b'":                   {"a; b"},
		"docker exec box sh -c 'a; b'":              {"a; b"},
		"docker compose exec box sh -c 'a; b'":      {"a; b"},
		"timeout 5 bash -c 'a; b'":                  {"a; b"},
		"nohup nice -n 5 /bin/sh -lc 'a; b'":        {"a; b"},
		"kubectl exec pod -- sh -c 'a; b'":          {"a; b"},

		// Text that depends on a runtime value.
		"eval \"$CMD\"":                 {"unresolved:\"$CMD\""},
		"bash -c \"$CMD\"":              {"unresolved:\"$CMD\""},
		"bash $FLAGS 'a; b'":            {"unresolved:$FLAGS"},
		"ssh host \"$CMD\"":             {"unresolved:\"$CMD\""},
		"find . -exec sh -c \"$X\" ';'": {"unresolved:\"$X\""},
		"CMD=ls; eval \"$CMD\"":         {"ls"},

		// Arguments that no shell runs.
		"git commit -m 'a; b'":  nil,
		"ls bash":               nil,
		"grep bash $FILE":       nil,
		"echo eval 'a; b'":      nil,
		"bash script.sh -c 'a'": nil,
		"bash --version":        nil,
		"ssh host":              nil,
		"ssh -p 22 host":        nil,
	}

	for command, want := range cases {
		t.Run(
			command,
			func(t *testing.T) {
				got := innermostShells(Parse(command, "/w", "/home/u"))
				if !slices.Equal(got, want) {
					t.Errorf("shell text = %q, want %q", got, want)
				}
			},
		)
	}
}

func TestShellInterpreterKind(t *testing.T) {
	for _, interpreter := range shellInterpreters {
		commands := Parse(interpreter+" file", "/w", "/home/u").Commands()
		if len(commands) != 1 || commands[0].Kind != CommandKindInterpreter {
			t.Errorf("%s: commands = %+v, want one interpreter", interpreter, commands)
		}
	}
}
