package shelldecomp

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Bash removes heredoc bodies from its input before it parses the remaining
// text as commands. This file applies the same order. A text scan proposes
// heredocs and finds each body by Bash's own rules, the bash grammar confirms
// that each proposed operator is a redirect, and spaces replace the operators
// and bodies before the final parse. Newlines stay, and every replacement keeps
// its length. Byte offsets in the final tree are therefore valid in the source.
//
// For example, the final parse of
//
//	cat <<E | sort
//	Each line is data
//	E
//
// reads `cat | sort` followed by blank lines, and the body becomes an embedded
// region of cat.

const (
	// maskByte replaces heredoc text in the source that the grammar parses.
	maskByte = ' '
	// placeholderByte fills the file name of the redirect that stands in for a
	// proposed heredoc: <<'E' becomes <xxxx.
	placeholderByte = 'x'
	// heredocParseBudget limits the bytes that confirmation rounds parse. Each
	// round after the first follows one rejected proposal, such as a quoted
	// "<<E". Proposals that are unconfirmed at the limit stay unmasked, and the
	// grammar's own heredoc rules then apply to them.
	heredocParseBudget = 1 << 17
	// heredocMinimumRounds applies to a source larger than the budget.
	heredocMinimumRounds = 4
)

// Heredoc is the position of one heredoc in a shell command, as byte offsets.
// The body is command[BodyStart:BodyEnd], and End is the offset after the
// delimiter that closes it. BodyEnd equals End in an unterminated heredoc.
type Heredoc struct {
	OperatorStart uint
	BodyStart     uint
	BodyEnd       uint
	End           uint
}

// Heredocs returns the position of each heredoc in a shell command, in source
// order.
//
// The result includes heredocs inside command substitutions, but not text that
// looks like a heredoc inside a body. It is empty when the command does not
// contain a heredoc or cannot be parsed.
//
// Example command:
//
//	"cat <<E\nhi\nE\n"
//
// Result:
//
//	[]Heredoc{{OperatorStart: 4, BodyStart: 8, BodyEnd: 11, End: 12}}
func Heredocs(command string) []Heredoc {
	parser, ok := newShellParser()
	if !ok {
		return nil
	}

	defer parser.Close()

	confirmed := confirmedHeredocs(parser, []byte(command))
	positions := make([]Heredoc, 0, len(confirmed))

	for _, document := range confirmed {
		positions = append(
			positions,
			Heredoc{
				OperatorStart: uint(document.operatorStart),
				BodyStart:     uint(document.body.start),
				BodyEnd:       uint(document.body.end),
				End:           uint(document.body.delimiterEnd),
			},
		)
	}

	return positions
}

// heredoc is one heredoc redirect of a command.
type heredoc struct {
	operatorStart int
	delimiter     heredocDelimiter
	stripTabs     bool
	body          heredocBody
	// substituted reports that the operator is inside a command or process
	// substitution, where the closing character can follow the delimiter.
	substituted bool
}

// heredocDelimiter is the word that follows a << operator.
type heredocDelimiter struct {
	word string
	// quoted reports that some part of the word was quoted, which makes Bash
	// read the body literally, without joining lines that end in a backslash.
	quoted bool
	end    int
}

// parseWithoutHeredocs parses source with every heredoc masked. It returns the
// tree and the heredocs in source order, or a nil tree when the parser fails.
// The caller closes the tree.
func parseWithoutHeredocs(
	parser *tree_sitter.Parser,
	source []byte,
) (*tree_sitter.Tree, []heredoc) {
	heredocs := confirmedHeredocs(parser, source)
	masked := bytes.Clone(source)

	for _, document := range heredocs {
		mask(masked[descriptorStart(source, document.operatorStart):document.delimiter.end])
		mask(masked[document.body.start:document.body.delimiterEnd])
	}

	return parser.Parse(masked, nil), heredocs
}

// heredocFacts records what earlier confirmation rounds established about the
// operators at each source offset.
type heredocFacts struct {
	rejected    map[int]bool
	substituted map[int]bool
}

// confirmedHeredocs returns the heredocs of source in order. A wrong proposal
// masks text that is not a body, so only the proposals before the first wrong
// one count. The next round then proposes again with the corrected fact.
func confirmedHeredocs(parser *tree_sitter.Parser, source []byte) []heredoc {
	facts := heredocFacts{rejected: make(map[int]bool), substituted: make(map[int]bool)}
	rounds := max(heredocParseBudget/max(len(source), 1), heredocMinimumRounds)
	var confirmed []heredoc

	for range rounds {
		proposed, placeholder := proposeHeredocs(source, facts)
		if len(proposed) == 0 {
			return nil
		}

		tree := parser.Parse(placeholder, nil)
		if tree == nil {
			return nil
		}

		confirmed = confirmHeredocs(tree, source, proposed, facts)
		tree.Close()

		if len(confirmed) == len(proposed) {
			return confirmed
		}
	}

	return confirmed
}

// proposeHeredocs scans source for << operators that facts does not reject. It
// returns their heredocs and a copy of source with each operator replaced by an
// input redirect and each body masked. An operator inside an earlier body is
// masked before the scan arrives there.
func proposeHeredocs(source []byte, facts heredocFacts) ([]heredoc, []byte) {
	placeholder := bytes.Clone(source)
	bodies := heredocBodies{source: source, nextByLine: make(map[int]int)}
	var proposed []heredoc

	for position := 0; ; {
		offset := bytes.Index(placeholder[position:], []byte(opRedirectHeredoc))
		if offset < 0 {
			return proposed, placeholder
		}

		start := position + offset
		position = start + len(opRedirectHeredoc)
		if position < len(source) && source[position] == '<' {
			position++

			continue
		}

		stripTabs := position < len(source) && source[position] == '-'
		if stripTabs {
			position++
		}

		delimiter, found := scanHeredocDelimiter(source, position)
		if !found || facts.rejected[start] {
			continue
		}

		// The shorter body of a substitution comes first. The longer one could
		// mask the end of the substitution, which the tree must contain.
		substituted, decided := facts.substituted[start]
		if !decided {
			substituted = true
		}

		body := bodies.locate(delimiter, stripTabs, substituted)
		proposed = append(
			proposed,
			heredoc{
				operatorStart: start,
				delimiter:     delimiter,
				stripTabs:     stripTabs,
				body:          body,
				substituted:   substituted,
			},
		)
		position = delimiter.end

		fill(placeholder[start+1:delimiter.end], placeholderByte)
		mask(placeholder[body.start:body.delimiterEnd])
	}
}

// confirmHeredocs returns the leading proposals that the placeholder tree
// confirms and records in facts why the next one is wrong. A proposal is wrong
// when its placeholder is not a redirect. It is also wrong when the tree
// disagrees with its substituted field and the body then ends elsewhere.
func confirmHeredocs(
	tree *tree_sitter.Tree,
	source []byte,
	proposed []heredoc,
	facts heredocFacts,
) []heredoc {
	root := tree.RootNode()

	for index, document := range proposed {
		start := uint(document.operatorStart)
		token := root.DescendantForByteRange(start, start+1)
		if !isInputRedirect(token, start) {
			facts.rejected[document.operatorStart] = true

			return proposed[:index]
		}

		substituted := insideSubstitution(token)
		_, decided := facts.substituted[document.operatorStart]
		if decided || substituted == document.substituted {
			continue
		}

		facts.substituted[document.operatorStart] = substituted
		proposed[index].substituted = substituted
		body := scanHeredocBody(
			source,
			document.body.start,
			document.delimiter,
			document.stripTabs,
			substituted,
		)
		if body != document.body {
			return proposed[:index]
		}
	}

	return proposed
}

// isInputRedirect reports whether a node is the < token of a redirect at start.
// The grammar uses the same token for a comparison, which always has a
// binary_expression parent. Quoted text and comments have other node kinds.
func isInputRedirect(token *tree_sitter.Node, start uint) bool {
	if token == nil || token.StartByte() != start ||
		redirectOp(token.Kind()) != opRedirectIn {
		return false
	}

	parent := token.Parent()

	return parent == nil || nodeKind(parent.Kind()) != kindBinaryExpression
}

// insideSubstitution reports whether a node is part of a command or process
// substitution.
func insideSubstitution(node *tree_sitter.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		kind := nodeKind(parent.Kind())
		if kind == kindCommandSubstitution || kind == kindProcessSubstitution {
			return true
		}
	}

	return false
}

// scanHeredocDelimiter reads the delimiter word that starts at or after start
// and removes its quotes. It reports false when no word follows the operator.
func scanHeredocDelimiter(source []byte, start int) (heredocDelimiter, bool) {
	position := start
	for position < len(source) && (source[position] == ' ' || source[position] == '\t') {
		position++
	}

	var word strings.Builder
	wordStart := position
	quoted := false
	var quote byte

	for position < len(source) {
		character := source[position]
		switch {
		case quote != 0 && character == quote:
			quote = 0
		case quote != 0:
			word.WriteByte(character)
		case character == '\'' || character == '"':
			quote = character
			quoted = true
		case character == '\\' && position+1 < len(source):
			position++
			word.WriteByte(source[position])
			quoted = true
		case strings.IndexByte(" \t\r\n|&;()<>`", character) >= 0:
			return heredocDelimiter{word: word.String(), quoted: quoted, end: position},
				position > wordStart
		default:
			word.WriteByte(character)
		}

		position++
	}

	return heredocDelimiter{word: word.String(), quoted: quoted, end: position},
		position > wordStart && quote == 0
}

// descriptorStart returns the start of the file descriptor number joined to an
// operator, as in 3<<E, or the operator start when no number is present.
func descriptorStart(source []byte, operatorStart int) int {
	start := operatorStart
	for start > 0 && source[start-1] >= '0' && source[start-1] <= '9' {
		start--
	}

	if start == 0 || strings.IndexByte(" \t\n|&;()", source[start-1]) >= 0 {
		return start
	}

	return operatorStart
}

// heredocBodies locates bodies in source. nextByLine maps the end of a line
// with heredoc operators to the start of the next unread body, because the
// bodies of several operators on one line follow each other in operator order.
type heredocBodies struct {
	source     []byte
	nextByLine map[int]int
}

// heredocBody is the span of a body and the end of its delimiter line. An
// unterminated body ends at the end of the source, as it does in Bash.
type heredocBody struct {
	start        int
	end          int
	delimiterEnd int
}

// locate finds the body of the heredoc with the given delimiter.
func (bodies *heredocBodies) locate(
	delimiter heredocDelimiter,
	stripTabs bool,
	substituted bool,
) heredocBody {
	lineEnd := logicalLineEnd(bodies.source, delimiter.end)
	start, found := bodies.nextByLine[lineEnd]
	if !found {
		start = min(lineEnd+1, len(bodies.source))
	}

	body := scanHeredocBody(bodies.source, start, delimiter, stripTabs, substituted)
	bodies.nextByLine[lineEnd] = min(body.delimiterEnd+1, len(bodies.source))

	return body
}

// scanHeredocBody reads lines from start until one line equals the delimiter.
// A <<- operator ignores leading tabs. In an unquoted heredoc, a line that
// follows a backslash and a newline continues the previous line and cannot be
// the delimiter. Inside a substitution, the closing character can follow the
// delimiter directly, as in $(cat <<E ... E).
func scanHeredocBody(
	source []byte,
	start int,
	delimiter heredocDelimiter,
	stripTabs bool,
	substituted bool,
) heredocBody {
	continued := false

	for lineStart := start; lineStart < len(source); {
		lineEnd := len(source)
		if length := bytes.IndexByte(source[lineStart:], '\n'); length >= 0 {
			lineEnd = lineStart + length
		}

		text := source[lineStart:lineEnd]
		if stripTabs {
			text = bytes.TrimLeft(text, "\t")
		}

		rest, matched := bytes.CutPrefix(text, []byte(delimiter.word))
		closed := len(rest) == 0 ||
			substituted && (rest[0] == ')' || rest[0] == '`')
		if matched && closed && !continued {
			return heredocBody{start: start, end: lineStart, delimiterEnd: lineEnd - len(rest)}
		}

		continued = !delimiter.quoted && endsWithOddBackslashes(text)
		lineStart = lineEnd + 1
	}

	return heredocBody{start: start, end: len(source), delimiterEnd: len(source)}
}

// endsWithOddBackslashes reports whether the last backslash of a line escapes
// the newline that follows it.
func endsWithOddBackslashes(line []byte) bool {
	trimmed := bytes.TrimRight(line, `\`)

	return (len(line)-len(trimmed))%2 == 1
}

// logicalLineEnd returns the offset of the first newline after start that is
// not quoted, escaped, or part of a comment's text, or the end of the source.
func logicalLineEnd(source []byte, start int) int {
	var quote byte

	for position := start; position < len(source); position++ {
		character := source[position]
		switch {
		case character == '\\' && quote != '\'':
			position++
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '\'' || character == '"':
			quote = character
		case character == '\n':
			return position
		case character == '#' && strings.IndexByte(" \t;|&()", source[position-1]) >= 0:
			if length := bytes.IndexByte(source[position:], '\n'); length >= 0 {
				return position + length
			}

			return len(source)
		}
	}

	return len(source)
}

// mask replaces every byte except a newline with a space.
func mask(text []byte) {
	fill(text, maskByte)
}

// fill replaces every byte except a newline.
func fill(text []byte, replacement byte) {
	for index := range text {
		if text[index] != '\n' {
			text[index] = replacement
		}
	}
}

// attachHeredocs exposes each heredoc body as an embedded region. The language
// comes from the command that reads the body: an interpreter (python, bash)
// parses the body as that language, and any other reader (cat) keeps the body
// opaque. The outer shell never runs the body text.
func (walk *walker) attachHeredocs(root *tree_sitter.Node, heredocs []heredoc) {
	for _, document := range heredocs {
		reader := walk.heredocReader(root, document)
		readerScope := newScope(reader.Cwd, walk.homeDir, reader.ScopeID)
		region := walk.buildEmbeddedRegion(
			Embedding{
				StartByte:  uint(document.body.start),
				EndByte:    uint(document.body.end),
				Text:       string(walk.source[document.body.start:document.body.end]),
				Lang:       heredocLang(reader.Argv0),
				NewScope:   true,
				AsCommand:  false,
				Argv:       nil,
				Unresolved: false,
				Remote:     false,
			},
			&readerScope,
		)
		walk.result.embedded = append(walk.result.embedded, region)
	}
}

// heredocReader returns the command that reads a heredoc: the one that starts
// last before the operator, in the same substitution. It returns a zero Command
// when none does.
func (walk *walker) heredocReader(root *tree_sitter.Node, document heredoc) Command {
	var nearest Command
	operator := uint(document.operatorStart)
	substitution := enclosingSubstitution(root, operator)

	for index, command := range walk.result.commands {
		if command.Node == nil || command.Node.StartByte > operator ||
			walk.commandSubstitutions[index] != substitution {
			continue
		}

		if nearest.Node == nil || command.Node.StartByte >= nearest.Node.StartByte {
			nearest = command
		}
	}

	return nearest
}
