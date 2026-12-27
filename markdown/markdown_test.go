package markdown_test

import (
	"reflect"
	"strings"
	"testing"

	"goodkind.io/gksyntax/markdown"
)

func TestStripFrontmatter(t *testing.T) {
	tests := []struct {
		name            string
		input           string
		wantBody        string
		wantFrontmatter string
		wantOK          bool
	}{
		{
			name:            "yaml frontmatter",
			input:           "---\nname: pr\ndescription: test\n---\n# Title\nBody\n",
			wantBody:        "# Title\nBody\n",
			wantFrontmatter: "name: pr\ndescription: test\n",
			wantOK:          true,
		},
		{
			name:            "toml frontmatter with crlf",
			input:           "+++\r\ntitle = \"demo\"\r\n+++\r\nBody",
			wantBody:        "Body",
			wantFrontmatter: "title = \"demo\"\r\n",
			wantOK:          true,
		},
		{
			name:            "no frontmatter",
			input:           "# Title\n\n---\n\nParagraph\n",
			wantBody:        "# Title\n\n---\n\nParagraph\n",
			wantFrontmatter: "",
			wantOK:          false,
		},
		{
			name:            "unclosed frontmatter",
			input:           "---\nname: pr\n# Title\n",
			wantBody:        "---\nname: pr\n# Title\n",
			wantFrontmatter: "",
			wantOK:          false,
		},
	}

	for _, tc := range tests {
		t.Run(
			tc.name,
			func(t *testing.T) {
				gotBody, gotFM, gotOK := markdown.StripFrontmatter(tc.input)
				if gotOK != tc.wantOK {
					t.Fatalf("ok = %v, want %v", gotOK, tc.wantOK)
				}

				if gotFM != tc.wantFrontmatter {
					t.Fatalf("frontmatter = %q, want %q", gotFM, tc.wantFrontmatter)
				}

				if gotBody != tc.wantBody {
					t.Fatalf("body = %q, want %q", gotBody, tc.wantBody)
				}
			},
		)
	}
}

func TestStripCodeBlocks(t *testing.T) {
	input := strings.Join(
		[]string{
			"### Problem",
			"",
			"Normal prose line.",
			"",
			"```go",
			"// — em dash inside fenced code",
			"### Not a heading",
			"```",
			"",
			"~~~sh",
			"echo '— tilde block'",
			"~~~",
			"",
			"    indented — code block",
			"",
			"Trailing prose.",
		},
		"\n",
	)

	got := markdown.StripCodeBlocks(input)
	if strings.Contains(got, "em dash") {
		t.Fatalf("fenced backtick block remained: %q", got)
	}

	if strings.Contains(got, "tilde block") {
		t.Fatalf("fenced tilde block remained: %q", got)
	}

	if strings.Contains(got, "indented") {
		t.Fatalf("indented code block remained: %q", got)
	}

	if !strings.Contains(got, "Normal prose line.") || !strings.Contains(got, "Trailing prose.") {
		t.Fatalf("prose was stripped unexpectedly: %q", got)
	}
}

func TestHeadings(t *testing.T) {
	input := strings.Join(
		[]string{
			"---",
			"title: ignored",
			"---",
			"### Problem",
			"",
			"```markdown",
			"### Fake Heading Inside Code",
			"```",
			"",
			"### Changes",
			"",
			"#### Details",
		},
		"\n",
	)

	got := markdown.Headings(input)
	want := []markdown.Heading{
		{Level: 3, Text: "Problem"},
		{Level: 3, Text: "Changes"},
		{Level: 4, Text: "Details"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Headings = %#v, want %#v", got, want)
	}
}

func TestLinks(t *testing.T) {
	input := strings.Join(
		[]string{
			"See [plain link](https://example.com/a) and [`code link`](https://example.com/b).",
			"",
			"```markdown",
			"[`ignored`](https://example.com/c)",
			"```",
		},
		"\n",
	)

	got := markdown.Links(input)
	want := []markdown.Link{
		{Text: "plain link", Destination: "https://example.com/a", HasInlineCode: false},
		{Text: "code link", Destination: "https://example.com/b", HasInlineCode: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Links = %#v, want %#v", got, want)
	}
}
