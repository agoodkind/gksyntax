package shelldecomp

import (
	"bytes"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Bash runs the commands of a substitution before the command that contains
// it. The walker records them first, and each substitution has its own child
// scope. For example,
//
//	version=$(git describe) make -C "$(pwd)"
//
// produces the commands git, pwd, and make, in that order.

// noSubstitution is the substitution ID of a command that is not part of one.
const noSubstitution uint = 0

// heredocCommandByte and heredocDelimiterByte build the text that finds
// substitutions in heredoc bodies. The delimiter is a control character that a
// line of a body does not contain.
const (
	heredocCommandByte   = 'x'
	heredocDelimiterByte = '\x01'
)

// walkSubstitutions walks each command and process substitution in a node. It
// does not walk any other command of that node.
func (walk *walker) walkSubstitutions(node *tree_sitter.Node, currentScope *scope) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil {
			continue
		}

		if isSubstitution(child) {
			walk.walkSubstitution(child, currentScope)
		} else {
			walk.walkSubstitutions(child, currentScope)
		}
	}
}

// walkSubstitution walks the commands of one substitution in a child scope.
func (walk *walker) walkSubstitution(node *tree_sitter.Node, currentScope *scope) {
	outer := walk.substitution
	walk.substitution = substitutionID(node)
	childScope := currentScope.child(walk.allocateScopeID())
	walk.walkSequence(node, &childScope)
	walk.substitution = outer
}

func isSubstitution(node *tree_sitter.Node) bool {
	kind := nodeKind(node.Kind())

	return kind == kindCommandSubstitution || kind == kindProcessSubstitution
}

// substitutionID identifies a substitution by its position. It differs from
// noSubstitution for a substitution at the start of the source.
func substitutionID(node *tree_sitter.Node) uint {
	return node.StartByte() + 1
}

// enclosingSubstitution returns the ID of the innermost substitution around the
// text at offset.
func enclosingSubstitution(root *tree_sitter.Node, offset uint) uint {
	for node := root.DescendantForByteRange(offset, offset+1); node != nil; node = node.Parent() {
		if isSubstitution(node) {
			return substitutionID(node)
		}
	}

	return noSubstitution
}

// walkHeredocSubstitutions walks the $(...) substitutions in unquoted heredoc
// bodies, which Bash expands. The heredocs of one line need separate parses.
// The grammar accepts one heredoc for each line.
func (walk *walker) walkHeredocSubstitutions(
	parser *tree_sitter.Parser,
	root *tree_sitter.Node,
	heredocs []heredoc,
) {
	for remaining := heredocs; len(remaining) > 0; {
		var later []heredoc
		var selected []heredoc
		text := bytes.Clone(walk.source)
		mask(text)

		for _, document := range remaining {
			if !walk.expandsCommands(document) {
				continue
			}

			if len(selected) > 0 &&
				document.operatorStart < selected[len(selected)-1].body.start {
				later = append(later, document)

				continue
			}

			selected = append(selected, document)
			walk.exposeHeredocBody(text, document)
		}

		if len(selected) == 0 {
			return
		}

		walk.walkExposedBodies(parser, root, text, selected)
		remaining = later
	}
}

// expandsCommands reports whether Bash runs a $(...) in a heredoc body.
func (walk *walker) expandsCommands(document heredoc) bool {
	body := walk.source[document.body.start:document.body.end]

	return !document.delimiter.quoted && bytes.Contains(body, []byte("$("))
}

// exposeHeredocBody copies one heredoc into the masked text, with a command
// name before the operator and a delimiter that cannot occur in the body.
func (walk *walker) exposeHeredocBody(text []byte, document heredoc) {
	if document.operatorStart > 0 {
		text[document.operatorStart-1] = heredocCommandByte
	}

	// The body must start on the line after the operator. The text between them
	// can contain the body of another heredoc.
	for index := document.operatorStart; index < document.body.start-1; index++ {
		text[index] = maskByte
	}

	wordStart := document.operatorStart + copy(text[document.operatorStart:], opRedirectHeredoc)
	text[wordStart] = heredocDelimiterByte
	copy(text[document.body.start:], walk.source[document.body.start:document.body.end])

	if document.body.end < len(text) {
		text[document.body.end] = heredocDelimiterByte
	}
}

// walkExposedBodies parses the exposed text and walks the substitutions of each
// body in the working directory of the command that reads the body.
func (walk *walker) walkExposedBodies(
	parser *tree_sitter.Parser,
	root *tree_sitter.Node,
	text []byte,
	heredocs []heredoc,
) {
	tree := parser.Parse(text, nil)
	if tree == nil {
		return
	}

	defer tree.Close()

	for _, document := range heredocs {
		reader := walk.heredocReader(root, document)
		readerScope := newScope(reader.Cwd, walk.homeDir, reader.ScopeID)
		walk.walkSubstitutionsBetween(
			tree.RootNode(),
			uint(document.body.start),
			uint(document.body.end),
			&readerScope,
		)
	}
}

// walkSubstitutionsBetween walks the substitutions of a node that start in the
// span from start to end.
func (walk *walker) walkSubstitutionsBetween(
	node *tree_sitter.Node,
	start uint,
	end uint,
	currentScope *scope,
) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil || child.EndByte() <= start || child.StartByte() >= end {
			continue
		}

		if isSubstitution(child) {
			walk.walkSubstitution(child, currentScope)
		} else {
			walk.walkSubstitutionsBetween(child, start, end, currentScope)
		}
	}
}

// byteSpan is a half-open range of source offsets.
type byteSpan struct {
	start int
	end   int
}

// walkHeredocBackticks walks the `...` substitutions in unquoted heredoc
// bodies. The grammar does not find these in a heredoc. The parsed text
// contains only the commands between each pair of backticks.
func (walk *walker) walkHeredocBackticks(
	parser *tree_sitter.Parser,
	root *tree_sitter.Node,
	heredocs []heredoc,
) {
	text := bytes.Clone(walk.source)
	mask(text)
	var spans []byteSpan
	var readers []Command

	for _, document := range heredocs {
		if document.delimiter.quoted {
			continue
		}

		for _, span := range backtickSpans(walk.source, document.body) {
			copy(text[span.start:span.end], walk.source[span.start:span.end])
			text[span.end] = ';'
			spans = append(spans, span)
			readers = append(readers, walk.heredocReader(root, document))
		}
	}

	if len(spans) == 0 {
		return
	}

	tree := parser.Parse(text, nil)
	if tree == nil {
		return
	}

	defer tree.Close()

	walk.walkBacktickSpans(tree.RootNode(), spans, readers)
}

// walkBacktickSpans walks the statements of each span in its own scope, which
// starts in the directory of the command that reads the heredoc.
func (walk *walker) walkBacktickSpans(
	program *tree_sitter.Node,
	spans []byteSpan,
	readers []Command,
) {
	outer := walk.substitution
	defer func() { walk.substitution = outer }()

	current := -1
	var spanScope scope

	for index := range program.ChildCount() {
		child := program.Child(index)
		if child == nil {
			continue
		}

		for current+1 < len(spans) && uint(spans[current+1].start) <= child.StartByte() {
			current++
			readerScope := newScope(readers[current].Cwd, walk.homeDir, readers[current].ScopeID)
			spanScope = readerScope.child(walk.allocateScopeID())
			walk.substitution = uint(spans[current].start) + 1
		}

		if current >= 0 {
			walk.walkNode(child, &spanScope, true)
		}
	}
}

// backtickSpans returns the text between each pair of unescaped backticks in a
// heredoc body.
func backtickSpans(source []byte, body heredocBody) []byteSpan {
	var spans []byteSpan
	open := -1

	for index := body.start; index < body.end; index++ {
		switch {
		case source[index] == '\\':
			index++
		case source[index] != '`':
			continue
		case open < 0:
			open = index + 1
		default:
			spans = append(spans, byteSpan{start: open, end: index})
			open = -1
		}
	}

	return spans
}
