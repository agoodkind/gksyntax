// Package markdown parses CommonMark documents with goldmark to extract
// structural facts and strip non-prose regions.
package markdown

import (
	"bytes"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Heading represents a Markdown heading outside code blocks.
type Heading struct {
	Level int
	Text  string
}

// Link represents a Markdown link outside code blocks.
type Link struct {
	Text          string
	Destination   string
	HasInlineCode bool
}

type byteRange struct {
	start int
	end   int
}

const (
	yamlFence          = "---"
	tomlFence          = "+++"
	minClosingFenceLen = 3
)

// StripFrontmatter removes a leading YAML or TOML frontmatter block.
//
// It requires a matching closing delimiter on its own line. When no valid
// frontmatter block starts at offset zero, it returns the input unchanged
// with ok set to false.
//
// Example input:
//
//	---
//	name: pr
//	---
//	Body text
func StripFrontmatter(src string) (string, string, bool) {
	firstLineEnd := strings.IndexByte(src, '\n')
	if firstLineEnd < 0 {
		return src, "", false
	}

	firstLine := strings.TrimSuffix(src[:firstLineEnd], "\r")
	if firstLine != yamlFence && firstLine != tomlFence {
		return src, "", false
	}

	delimiter := firstLine
	offset := firstLineEnd + 1

	for offset <= len(src) {
		relEnd := strings.IndexByte(src[offset:], '\n')

		var lineEnd int
		var nextOffset int

		if relEnd < 0 {
			lineEnd = len(src)
			nextOffset = len(src) + 1
		} else {
			lineEnd = offset + relEnd
			nextOffset = lineEnd + 1
		}

		line := strings.TrimSuffix(src[offset:lineEnd], "\r")
		if line == delimiter {
			frontmatter := src[firstLineEnd+1 : offset]
			body := ""
			if nextOffset <= len(src) {
				body = src[nextOffset:]
			}

			return body, frontmatter, true
		}

		offset = nextOffset
	}

	return src, "", false
}

// StripCodeBlocks removes fenced and indented code blocks from Markdown text.
//
// It parses the document with goldmark and excises every fenced and indented
// code block byte span while keeping surrounding prose intact.
//
// Example output for a fenced block between two lines:
//
//	First paragraph.
//
//	Second paragraph.
func StripCodeBlocks(src string) string {
	source := []byte(src)
	root := goldmark.DefaultParser().Parse(text.NewReader(source))

	var spans []byteRange

	_ = ast.Walk(
		root,
		func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}

			switch block := node.(type) {
			case *ast.FencedCodeBlock:
				if span, ok := fencedBlockSpan(source, block); ok {
					spans = append(spans, span)
				}

				return ast.WalkSkipChildren, nil
			case *ast.CodeBlock:
				if span, ok := lineBlockSpan(block); ok {
					spans = append(spans, span)
				}

				return ast.WalkSkipChildren, nil
			default:
				return ast.WalkContinue, nil
			}
		},
	)

	if len(spans) == 0 {
		return src
	}

	merged := mergeRanges(spans)

	var out bytes.Buffer
	out.Grow(len(source))

	cursor := 0

	for _, span := range merged {
		if span.start > cursor {
			out.Write(source[cursor:span.start])
		}

		if span.end > cursor {
			cursor = span.end
		}
	}

	if cursor < len(source) {
		out.Write(source[cursor:])
	}

	return out.String()
}

// Headings returns every Markdown heading outside code blocks.
//
// It strips leading frontmatter, parses the remaining CommonMark document
// with goldmark, and collects each heading level and plain text in order.
//
// Example output:
//
//	[{Level: 3, Text: "Problem"}, {Level: 3, Text: "Changes"}]
func Headings(src string) []Heading {
	body, _, _ := StripFrontmatter(src)
	source := []byte(body)
	root := goldmark.DefaultParser().Parse(text.NewReader(source))

	var headings []Heading

	_ = ast.Walk(
		root,
		func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}

			heading, ok := node.(*ast.Heading)
			if !ok {
				return ast.WalkContinue, nil
			}

			headings = append(
				headings,
				Heading{
					Level: heading.Level,
					Text:  strings.TrimSpace(extractNodeText(heading, source)),
				},
			)

			return ast.WalkSkipChildren, nil
		},
	)

	return headings
}

// Links returns every Markdown link outside code blocks.
//
// It strips leading frontmatter, parses the remaining CommonMark document
// with goldmark, and reports each link's text, target URL, and whether its
// link text contains inline code spans.
//
// Example output:
//
//	[{Text: "docs", Destination: "https://example.com", HasInlineCode: false}]
func Links(src string) []Link {
	body, _, _ := StripFrontmatter(src)
	source := []byte(body)
	root := goldmark.DefaultParser().Parse(text.NewReader(source))

	var links []Link

	_ = ast.Walk(
		root,
		func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}

			link, ok := node.(*ast.Link)
			if !ok {
				return ast.WalkContinue, nil
			}

			hasCode := false

			_ = ast.Walk(
				link,
				func(child ast.Node, childEntering bool) (ast.WalkStatus, error) {
					if childEntering {
						if _, isCode := child.(*ast.CodeSpan); isCode {
							hasCode = true
						}
					}

					return ast.WalkContinue, nil
				},
			)

			links = append(
				links,
				Link{
					Text:          strings.TrimSpace(extractNodeText(link, source)),
					Destination:   string(link.Destination),
					HasInlineCode: hasCode,
				},
			)

			return ast.WalkSkipChildren, nil
		},
	)

	return links
}

func extractNodeText(root ast.Node, source []byte) string {
	var buf bytes.Buffer

	_ = ast.Walk(
		root,
		func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}

			if textNode, ok := node.(*ast.Text); ok {
				buf.Write(textNode.Segment.Value(source))

				if textNode.SoftLineBreak() {
					buf.WriteByte(' ')
				}
			}

			return ast.WalkContinue, nil
		},
	)

	return buf.String()
}

func lineBlockSpan(block ast.Node) (byteRange, bool) {
	lines := block.Lines()
	if lines.Len() == 0 {
		return byteRange{start: 0, end: 0}, false
	}

	first := lines.At(0)
	last := lines.At(lines.Len() - 1)

	return byteRange{start: first.Start, end: last.Stop}, true
}

func fencedBlockSpan(source []byte, block *ast.FencedCodeBlock) (byteRange, bool) {
	lines := block.Lines()

	var openLineStart int
	var closeSearchFrom int

	switch {
	case lines.Len() > 0:
		first := lines.At(0)
		last := lines.At(lines.Len() - 1)
		openLineStart = previousLineStart(source, first.Start)
		closeSearchFrom = last.Stop
	case block.Info != nil:
		openLineStart = lineStart(source, block.Info.Segment.Start)
		closeSearchFrom = nextLineStart(source, block.Info.Segment.Stop)
	default:
		return byteRange{start: 0, end: 0}, false
	}

	end := closeSearchFrom
	if closeSearchFrom < len(source) {
		nextEnd := lineEndWithNewline(source, closeSearchFrom)
		closingLine := strings.TrimSpace(string(source[closeSearchFrom:nextEnd]))
		if isClosingFence(closingLine) {
			end = nextEnd
		}
	}

	if openLineStart < 0 || openLineStart >= end {
		return byteRange{start: 0, end: 0}, false
	}

	return byteRange{start: openLineStart, end: end}, true
}

func lineStart(source []byte, pos int) int {
	if pos > len(source) {
		pos = len(source)
	}

	idx := bytes.LastIndexByte(source[:pos], '\n')
	if idx < 0 {
		return 0
	}

	return idx + 1
}

func previousLineStart(source []byte, currentLineStart int) int {
	if currentLineStart <= 0 {
		return 0
	}

	prevEnd := currentLineStart - 1
	if prevEnd > 0 && source[prevEnd] == '\n' {
		return lineStart(source, prevEnd)
	}

	return lineStart(source, currentLineStart)
}

func nextLineStart(source []byte, pos int) int {
	if pos >= len(source) {
		return len(source)
	}

	rel := bytes.IndexByte(source[pos:], '\n')
	if rel < 0 {
		return len(source)
	}

	return pos + rel + 1
}

func lineEndWithNewline(source []byte, pos int) int {
	return nextLineStart(source, pos)
}

func isClosingFence(trimmed string) bool {
	if len(trimmed) < minClosingFenceLen {
		return false
	}

	fenceChar := trimmed[0]
	if fenceChar != '`' && fenceChar != '~' {
		return false
	}

	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != fenceChar {
			return false
		}
	}

	return true
}

func mergeRanges(spans []byteRange) []byteRange {
	sort.Slice(
		spans,
		func(i, j int) bool {
			if spans[i].start != spans[j].start {
				return spans[i].start < spans[j].start
			}

			return spans[i].end < spans[j].end
		},
	)

	merged := make([]byteRange, 0, len(spans))

	for _, span := range spans {
		if len(merged) == 0 || span.start > merged[len(merged)-1].end {
			merged = append(merged, span)

			continue
		}

		if span.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = span.end
		}
	}

	return merged
}
