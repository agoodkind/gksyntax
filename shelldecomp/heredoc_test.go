package shelldecomp

import (
	"slices"
	"testing"
)

// heredocCase lists the commands that Bash runs for a script. A body line that
// becomes a command appears as an unexpected leak, and a command that the
// parser loses after a heredoc appears as a missing after or filter.
type heredocCase struct {
	name     string
	script   string
	commands []string
}

func argv0s(decomposition *Decomposition) []string {
	var names []string

	for _, command := range decomposition.Commands() {
		names = append(names, command.Argv0)
	}

	return names
}

func TestHeredocCommandsMatchBash(t *testing.T) {
	cases := []heredocCase{
		{"line starts with delimiter", "cat <<'E'\nEach\nleak\nE\nafter", []string{"cat", "after"}},
		{
			"unquoted line starts with delimiter",
			"cat <<E\n$x\nEach $x\nleak\nE\nafter",
			[]string{"cat", "after"},
		},
		{"text after delimiter", "cat <<E\nE leak\nleak\nE\nafter", []string{"cat", "after"}},
		{"space after delimiter", "cat <<E\nE \nleak\nE\nafter", []string{"cat", "after"}},
		{"indented delimiter", "cat <<E\n  E\nleak\nE\nafter", []string{"cat", "after"}},
		{"dash operator strips tabs", "cat <<-E\n\tleak\n\tE\nafter", []string{"cat", "after"}},
		{"dash operator keeps spaces", "cat <<-E\n  E\nleak\nE\nafter", []string{"cat", "after"}},
		{
			"continued line in unquoted body",
			"cat <<E\nx\\\nE\nleak\nE\nafter",
			[]string{"cat", "after"},
		},
		{"backslash in quoted body", "cat <<'E'\nx\\\nE\nafter", []string{"cat", "after"}},
		{"unterminated body", "cat <<E\nleak\nafter", []string{"cat"}},
		{"quote in body", "cat <<'E'\nit's\nleak\nE\nafter", []string{"cat", "after"}},
		{"delimiter with a space", "cat <<'E F'\nE\nleak\nE F\nafter", []string{"cat", "after"}},
		{"partly quoted delimiter", "cat <<E\"F\"\nE\nleak\nEF\nafter", []string{"cat", "after"}},
		{
			"two heredocs on one line",
			"cat <<A <<B\nleak\nA\nleak\nB\nafter",
			[]string{"cat", "after"},
		},
		{
			"heredocs on both sides of a pipe",
			"cat <<A | filter <<B\nleak\nA\nleak\nB\nafter",
			[]string{"cat", "filter", "after"},
		},
		{
			"pipe after operator",
			"cat <<E | filter\nleak\nE\nafter",
			[]string{"cat", "filter", "after"},
		},
		{
			"list after operator",
			"cat <<E && filter\nleak\nE\nafter",
			[]string{"cat", "filter", "after"},
		},
		{
			"semicolon after operator",
			"cat <<E; filter\nleak\nE\nafter",
			[]string{"cat", "filter", "after"},
		},
		{
			"redirect joined to delimiter",
			"cat <<E>/tmp/x\nleak\nE\nafter",
			[]string{"cat", "after"},
		},
		{"comment after operator", "cat <<E # it's\nleak\nE\nafter", []string{"cat", "after"}},
		{"file descriptor", "cat 3<<E\nleak\nE\nafter", []string{"cat", "after"}},
		{"subshell", "(cat <<E)\nleak\nE\nafter", []string{"cat", "after"}},
		{
			"command substitution in a word",
			"git commit -m \"$(cat <<'E'\nit's Each\nE\n)\" && after",
			[]string{"cat", "git", "after"},
		},
		{
			"substitution closes after delimiter",
			"echo $(cat <<E\nE)\nafter",
			[]string{"cat", "echo", "after"},
		},
		{"arithmetic shift", "echo $((1 << 2))\nafter", []string{"echo", "after"}},
		{"here-string", "cat <<< E\nafter", []string{"cat", "after"}},
		{"operator in quotes", "echo '<<E'\nafter", []string{"echo", "after"}},
		{"operator in a comment", "# <<E\nafter", []string{"after"}},
	}

	for _, testCase := range cases {
		t.Run(
			testCase.name,
			func(t *testing.T) {
				got := argv0s(Parse(testCase.script, "/w", "/home/u"))
				if !slices.Equal(got, testCase.commands) {
					t.Fatalf("commands = %q, want %q", got, testCase.commands)
				}
			},
		)
	}
}

func TestHeredocBodyIsNotAWriteTarget(t *testing.T) {
	decomposition := Parse("cat > /out <<'E'\nEach\nx > /leak\nE", "/w", "/home/u")
	writes := decomposition.WriteTargets()
	if len(writes) != 1 || writes[0].Path != "/out" {
		t.Fatalf("write targets = %+v, want only /out", writes)
	}
}

func TestHeredocArgumentsAfterOperator(t *testing.T) {
	reads := Parse("cat <<E /etc/hosts\nx\nE", "/w", "/home/u").ReadTargets()
	if len(reads) != 1 || reads[0].Path != "/etc/hosts" {
		t.Fatalf("read targets = %+v, want only /etc/hosts", reads)
	}
}

func TestHeredocBodyBelongsToItsReader(t *testing.T) {
	script := "cat <<A | bash <<B\ndata\nA\ngrep x /secret\nB\n"
	decomposition := Parse(script, "/w", "/home/u")
	regions := decomposition.EmbeddedRegions()
	if len(regions) != 2 {
		t.Fatalf("embedded regions = %d, want 2", len(regions))
	}

	if regions[0].Lang != LangOpaque || regions[0].Text != "data\n" {
		t.Fatalf("cat region = %v %q, want opaque data", regions[0].Lang, regions[0].Text)
	}

	bash := regions[1]
	if bash.Lang != LangShell || bash.Parsed == nil || !hasCommand(bash.Parsed, "grep") {
		t.Fatalf("bash region = %v %q, want parsed grep", bash.Lang, bash.Text)
	}

	if got := script[bash.StartByte:bash.EndByte]; got != bash.Text {
		t.Fatalf("region span text = %q, want %q", got, bash.Text)
	}
}

func TestHeredocsReturnsBodyPositions(t *testing.T) {
	command := "echo '<<X' <<< y; x \"$(cat <<A <<'B'\nEach\nA\nit's <<C\nB\n)\"\ncat <<D\nopen\n"
	want := []string{"Each\n|A", "it's <<C\n|B", "open\n|"}
	var got []string

	for _, heredoc := range Heredocs(command) {
		if command[heredoc.OperatorStart:heredoc.OperatorStart+2] != "<<" {
			t.Fatalf("operator offset %d does not start a heredoc", heredoc.OperatorStart)
		}

		body := command[heredoc.BodyStart:heredoc.BodyEnd]
		got = append(got, body+"|"+command[heredoc.BodyEnd:heredoc.End])
	}

	if !slices.Equal(got, want) {
		t.Fatalf("heredocs = %q, want %q", got, want)
	}
}
