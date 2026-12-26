package shelldecomp

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// maximumBraceWords limits the words that one brace expansion can produce.
const maximumBraceWords = 256

// globCharacters are the characters that [path.Match] treats as syntax.
const globCharacters = `*?[]\`

// shellWord is one argument after quote removal, brace expansion, tilde
// expansion, and the expansion of known variables.
type shellWord struct {
	// raw is the source text.
	raw string
	// value is the argument that the program receives before glob expansion.
	value string
	// pattern is value with a backslash before each quoted glob character.
	pattern string
	// globbed reports an unquoted glob character.
	globbed bool
	// unknown reports a part that depends on a runtime value.
	unknown bool
}

func literalWord(value string) shellWord {
	return shellWord{raw: value, value: value, pattern: value, globbed: false, unknown: false}
}

// splitPattern separates the folder of a word from the glob inside it. For
// example, /a/b*/c returns /a and b*/c. Without a glob, it returns the value.
func (word shellWord) splitPattern() (string, string) {
	if !word.globbed {
		return word.value, ""
	}

	parts := strings.Split(word.pattern, "/")
	first := 0

	for first < len(parts) && !hasActiveGlob(parts[first]) {
		first++
	}

	folder := strings.Join(parts[:first], "/")

	switch {
	case first == 0:
		folder = "."
	case folder == "":
		folder = "/"
	}

	return removeEscapes(folder), strings.TrimSuffix(strings.Join(parts[first:], "/"), "/")
}

func hasActiveGlob(part string) bool {
	for index := 0; index < len(part); index++ {
		switch part[index] {
		case '\\':
			index++
		case '*', '?', '[':
			return true
		}
	}

	return false
}

func removeEscapes(text string) string {
	var plain strings.Builder

	for index := 0; index < len(text); index++ {
		if text[index] == '\\' && index+1 < len(text) {
			index++
		}

		plain.WriteByte(text[index])
	}

	return plain.String()
}

// shellWords returns the arguments of one simple command, starting with the
// program name. It returns an empty result for any other syntax. The offset is
// the position of the text in the source, which decides whether an earlier
// assignment still applies.
func shellWords(text string, currentScope *scope, offset uint) []shellWord {
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil || len(file.Stmts) == 0 {
		return nil
	}

	command := file.Stmts[0].Cmd
	if timed, ok := command.(*syntax.TimeClause); ok && timed.Stmt != nil {
		command = timed.Stmt.Cmd
	}

	call, ok := command.(*syntax.CallExpr)
	if !ok {
		return nil
	}

	words := make([]shellWord, 0, len(call.Args))

	for _, argument := range call.Args {
		raw := text[argument.Pos().Offset():argument.End().Offset()]
		words = append(words, expandWord(argument, raw, currentScope, offset)...)
	}

	return words
}

// expandWord returns one word for each brace alternative.
func expandWord(
	word *syntax.Word,
	raw string,
	currentScope *scope,
	offset uint,
) []shellWord {
	syntax.SplitBraces(word)

	var words []shellWord

	for alternative, err := range expand.BracesSeq(nil, word) {
		if err != nil || len(words) == maximumBraceWords {
			unknown := literalWord(raw)
			unknown.unknown = true

			return append(words, unknown)
		}

		builder := wordBuilder{
			scope:   currentScope,
			offset:  offset,
			value:   strings.Builder{},
			pattern: strings.Builder{},
			globbed: false,
			unknown: false,
		}
		builder.parts(alternative.Parts, false)
		words = append(words, builder.word(raw))
	}

	return words
}

// wordBuilder joins the parts of a word.
type wordBuilder struct {
	scope   *scope
	offset  uint
	value   strings.Builder
	pattern strings.Builder
	globbed bool
	unknown bool
}

func (builder *wordBuilder) word(raw string) shellWord {
	word := shellWord{
		raw:     raw,
		value:   builder.value.String(),
		pattern: builder.pattern.String(),
		globbed: builder.globbed,
		unknown: builder.unknown,
	}

	// resolvePath expands ~ and ~/ to the home folder that the parse started
	// with. The home folder of another user is unknown.
	if strings.HasPrefix(raw, "~") {
		home, known := builder.scope.variableAt("HOME", builder.offset)
		own := word.value == "~" || strings.HasPrefix(word.value, "~/")
		word.unknown = word.unknown || !own || !known || home != builder.scope.homeDir
	}

	// A quoted tilde is an ordinary character.
	if strings.HasPrefix(word.value, "~") && !strings.HasPrefix(raw, "~") &&
		!strings.HasPrefix(raw, "$") && !strings.HasPrefix(raw, `"$`) {
		word.value = "./" + word.value
		word.pattern = "./" + word.pattern
	}

	return word
}

func (builder *wordBuilder) parts(parts []syntax.WordPart, quoted bool) {
	for _, part := range parts {
		switch typed := part.(type) {
		case *syntax.Lit:
			builder.literal(typed.Value, quoted)
		case *syntax.SglQuoted:
			builder.singleQuoted(typed)
		case *syntax.DblQuoted:
			builder.parts(typed.Parts, true)
		case *syntax.ParamExp:
			builder.variable(typed, quoted)
		case *syntax.CmdSubst:
			value, known := builder.commandPath(typed.Stmts)
			builder.expansion(value, known, quoted)
		case *syntax.ExtGlob:
			// The exact matches do not matter. An extended glob can match any name.
			builder.value.WriteString("*")
			builder.pattern.WriteString("*")
			builder.globbed = true
		default:
			builder.unknown = true
		}
	}
}

// literal adds source text. A backslash quotes the next character. Inside
// double quotes, it quotes only the characters that are special there.
func (builder *wordBuilder) literal(text string, quoted bool) {
	for index := 0; index < len(text); index++ {
		character := text[index]
		escaped := character == '\\' && index+1 < len(text) &&
			(!quoted || strings.IndexByte("$`\"\\\n", text[index+1]) >= 0)

		if escaped {
			index++
			if text[index] != '\n' {
				builder.character(text[index], true)
			}

			continue
		}

		builder.character(character, quoted)
	}
}

func (builder *wordBuilder) character(character byte, quoted bool) {
	builder.value.WriteByte(character)

	special := strings.IndexByte(globCharacters, character) >= 0
	if special && quoted {
		builder.pattern.WriteByte('\\')
	}

	builder.pattern.WriteByte(character)
	builder.globbed = builder.globbed || special && !quoted && character != ']' && character != '\\'
}

func (builder *wordBuilder) singleQuoted(part *syntax.SglQuoted) {
	text := part.Value
	if part.Dollar {
		decoded, err := expand.Literal(nil, &syntax.Word{Parts: []syntax.WordPart{part}})
		if err != nil {
			builder.unknown = true

			return
		}

		text = decoded
	}

	for index := range len(text) {
		builder.character(text[index], true)
	}
}

// variable adds the value of a variable with one known value. An unquoted value
// with spaces or glob characters can become several words and is unknown.
func (builder *wordBuilder) variable(part *syntax.ParamExp, quoted bool) {
	value, known := "", false
	if own, found := builder.ownPath(part); found {
		value, known = own, true
	} else if simpleExpansion(part) {
		value, known = builder.scope.variableAt(part.Param.Value, builder.offset)
	}

	builder.expansion(value, known, quoted)
}

// expansion adds the result of a variable or a command substitution.
func (builder *wordBuilder) expansion(value string, known bool, quoted bool) {
	if !known || value == "" || !quoted && !safeUnquotedExpansionValue(value) {
		builder.unknown = true

		return
	}

	for index := range len(value) {
		builder.character(value[index], true)
	}
}

// simpleExpansion reports $NAME, ${NAME}, and ${NAME:?message}. They all return
// the value of the variable without a change.
func simpleExpansion(part *syntax.ParamExp) bool {
	if part.Param == nil || part.Excl || part.Length || part.Width || part.IsSet ||
		part.Flags != nil || part.Index != nil || part.Slice != nil || part.Repl != nil {
		return false
	}

	return part.Exp == nil || part.Exp.Op == syntax.ErrorUnset ||
		part.Exp.Op == syntax.ErrorUnsetOrNull
}

// variableAt returns the value of a variable at an offset in the source. HOME
// and PWD have the values that the parse started with, unless the text sets
// them.
func (currentScope *scope) variableAt(name string, offset uint) (string, bool) {
	if assignment, found := currentScope.assignments[name]; found {
		if assignment.expanded == nil || !assignment.appliesAt(offset) ||
			currentScope.changes.hides(name, assignment.assignedAt, offset) {
			return "", false
		}

		return *assignment.expanded, true
	}

	if value, found := currentScope.script.parameter(name, offset); found {
		return value, true
	}

	if currentScope.changes.hides(name, 0, offset) {
		return "", false
	}

	if name == "HOME" {
		return currentScope.homeDir, currentScope.homeDir != ""
	}

	if name == "PWD" {
		return currentScope.cwd, path.IsAbs(currentScope.cwd)
	}

	return "", false
}

// enter returns a scope in the folder that a word selects.
func (currentScope *scope) enter(word shellWord) *scope {
	inner := currentScope.child(currentScope.id)

	inner.cwd = Unresolvable
	if !word.unknown && !word.globbed {
		inner.cwd = currentScope.resolvePath(word.value)
	}

	return &inner
}
