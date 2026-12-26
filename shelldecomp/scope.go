package shelldecomp

import (
	"maps"
	"path"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// scope holds the current working directory for a run of commands that share
// it. A list or pipeline mutates the enclosing scope; a subshell, a -c body, a
// remote shell, a container exec, and a heredoc-fed interpreter each get a
// fresh child scope so a cd inside does not leak to the parent. cwd is an
// absolute path, "" when unknown (no baseCwd and no cd yet), or Unresolvable
// once an unpinnable cd poisons it.
type scope struct {
	id          int
	cwd         string
	homeDir     string
	assignments map[string]assignmentValue
	// changes contains the statements that set a variable to an unknown value.
	changes *variableChanges
	// script contains the path and arguments of a script file.
	script *scriptContext
}

// newScope returns a scope rooted at baseCwd with the given home directory for
// tilde expansion. An empty baseCwd means the starting directory is unknown.
func newScope(baseCwd string, homeDir string, id int) scope {
	return scope{
		id:          id,
		cwd:         baseCwd,
		homeDir:     homeDir,
		assignments: make(map[string]assignmentValue),
		changes:     nil,
		script:      nil,
	}
}

// child returns a fresh scope that inherits this scope's cwd and home but whose
// later cd changes do not affect the parent.
func (currentScope *scope) child(id int) scope {
	return scope{
		id:          id,
		cwd:         currentScope.cwd,
		homeDir:     currentScope.homeDir,
		assignments: cloneAssignments(currentScope.assignments),
		changes:     currentScope.changes,
		script:      currentScope.script,
	}
}

// applyNavigation updates the scope cwd for cd, pushd, and popd. The folder
// stack is not modeled, and popd or a rotation makes the cwd unknown.
func (currentScope *scope) applyNavigation(command Command) {
	if command.Argv0 == "cd" {
		currentScope.applyCd(command.Args, command.Node.StartByte)

		return
	}

	target, found := firstNonFlag(command.Args)
	if command.Argv0 == "popd" || !found || strings.HasPrefix(target.Text, "+") {
		currentScope.cwd = Unresolvable

		return
	}

	currentScope.applyCd(command.Args, command.Node.StartByte)
}

// applyCd updates the scope cwd for a cd command. An unresolvable argument, or
// a relative argument against an unknown or already-unresolvable cwd, sets the
// cwd to Unresolvable for the rest of the scope. A cd with no path argument
// targets the home directory, matching the shell.
func (currentScope *scope) applyCd(args []Word, offset uint) {
	// cd - returns to an earlier directory.
	if slices.ContainsFunc(args, func(word Word) bool { return word.Text == "-" }) {
		currentScope.cwd = Unresolvable

		return
	}

	target, found := firstNonFlag(args)
	if !found {
		currentScope.cwd = currentScope.homeDir
		return
	}

	// Read the operand again when it contains escapes, HOME, or joined quotes.
	if !target.Resolvable || strings.Contains(target.Text, `\`) {
		words := shellWords("cd "+target.Text, currentScope, offset)
		if len(words) == 2 {
			currentScope.cwd = currentScope.enter(words[1]).cwd

			return
		}
	}

	if !target.Resolvable {
		currentScope.cwd = Unresolvable
		return
	}

	currentScope.cwd = currentScope.resolvePath(target.Value)
}

// resolvePath resolves a literal path token against the scope cwd. An absolute
// path replaces the cwd, a tilde path expands against the home directory, and a
// relative path joins onto the cwd. A relative path against an unknown or
// unresolvable cwd yields Unresolvable, since no real directory can be named.
func (currentScope *scope) resolvePath(token string) string {
	expanded := expandTilde(token, currentScope.homeDir)
	if path.IsAbs(expanded) {
		return path.Clean(expanded)
	}

	if currentScope.cwd == "" || currentScope.cwd == Unresolvable {
		return Unresolvable
	}

	return path.Clean(path.Join(currentScope.cwd, expanded))
}

// expandTilde expands a leading ~ or ~/ to the home directory. A bare ~
// becomes the home directory and ~/rest joins rest onto it. A ~user form is
// left untouched, since the target user's home is unknown here.
func expandTilde(token string, homeDir string) string {
	if token == "~" {
		if homeDir == "" {
			return token
		}

		return homeDir
	}

	if strings.HasPrefix(token, "~/") {
		if homeDir == "" {
			return token
		}

		return path.Join(homeDir, token[2:])
	}

	return token
}

// firstNonFlag returns the first operand that is not an option token, used to
// find cd's target. It reports false when every operand is a flag.
func firstNonFlag(args []Word) (Word, bool) {
	for _, word := range args {
		if !strings.HasPrefix(word.Text, "-") {
			return word, true
		}
	}

	var zero Word

	return zero, false
}

// resolveArgNode classifies a command argument node into a rawArg, deciding
// whether its value is a pinned literal. A plain word or a single-quoted
// raw_string is literal; a double-quoted string is literal only when it has no
// expansion children; any node carrying $, backtick, or a substitution is
// unresolvable.
func resolveArgNode(node *tree_sitter.Node, source []byte, currentScope *scope) rawArg {
	text := node.Utf8Text(source)
	startByte := node.StartByte()
	endByte := node.EndByte()
	value, resolvable := literalValue(node, source)
	if !resolvable && currentScope != nil {
		value, resolvable = currentScope.resolveExpansion(text)
	}

	return rawArg{
		text:       text,
		value:      value,
		resolvable: resolvable,
		startByte:  startByte,
		endByte:    endByte,
	}
}

// literalValue returns the resolved literal text of an argument node and
// whether it is fully literal. It returns ("", false) for any node that
// contains an expansion or command substitution.
func literalValue(node *tree_sitter.Node, source []byte) (string, bool) {
	text := node.Utf8Text(source)
	kind := nodeKind(node.Kind())
	if kind == kindRawString {
		return stripQuotes(text), true
	}

	if kind == kindString {
		return literalStringValue(node, source)
	}

	if isNonLiteralKind(kind) {
		return "", false
	}

	if containsExpansion(text) {
		return "", false
	}

	return text, true
}

// nonLiteralKinds are the node kinds that always carry an unresolved expansion
// or substitution, so an argument of one of these kinds is never a literal.
var nonLiteralKinds = map[nodeKind]bool{
	kindConcatenation:       true,
	kindSimpleExpansion:     true,
	kindExpansion:           true,
	kindCommandSubstitution: true,
	kindProcessSubstitution: true,
}

// isNonLiteralKind reports whether a node kind is inherently non-literal.
func isNonLiteralKind(kind nodeKind) bool {
	return nonLiteralKinds[kind]
}

// literalStringValue resolves a double-quoted string node. It is literal only
// when every child is the surrounding quote token or string_content, with no
// expansion or substitution sibling.
//
// The literal value is read directly from the source bytes between the
// opening and closing quote, rather than reassembled by concatenating each
// string_content child's own text. tree-sitter-bash does not carry a
// multi-line double-quoted string's embedded newline inside any child node:
// when the string content spans a real newline, the grammar splits it into
// two string_content siblings and the newline byte falls in the gap between
// them, carried by neither. Concatenating the children's text alone silently
// drops that byte, fusing the two lines together. Reading the raw span
// between the quotes preserves the newline (and anything else the grammar
// omits from a named child) exactly as it appears in the source.
func literalStringValue(node *tree_sitter.Node, source []byte) (string, bool) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil {
			continue
		}

		kind := nodeKind(child.Kind())
		if kind == kindDoubleQuote || kind == kindStringContent {
			continue
		}

		return "", false
	}

	// The opening and closing quote are each exactly one byte (the ASCII '"'
	// the grammar requires to delimit a string node), so the literal content
	// is the span strictly between them.
	const quoteWidth = 1
	start := node.StartByte() + quoteWidth
	end := node.EndByte() - quoteWidth
	if end < start || end > uint(len(source)) {
		return "", false
	}

	return string(source[start:end]), true
}

// stripQuotes removes a single pair of surrounding single or double quotes from
// a raw_string token, leaving the inner literal text.
func stripQuotes(text string) string {
	if len(text) >= 2 {
		first := text[0]
		last := text[len(text)-1]
		if first == last && (first == '\'' || first == '"') {
			return text[1 : len(text)-1]
		}
	}

	return text
}

// containsExpansion reports whether a token text carries an unresolved shell
// expansion: a dollar sign or a backtick command substitution. An unquoted
// word such as $dir/x or `cmd` is not a pinnable literal even though the
// grammar may represent it as a single word.
func containsExpansion(text string) bool {
	return strings.ContainsRune(text, '$') || strings.ContainsRune(text, '`')
}

// assignmentValue is the currently known value of one shell variable in a
// scope. A present but unresolvable value deliberately shadows any earlier
// literal value for the same name.
type assignmentValue struct {
	value      string
	resolvable bool
	// expanded is the value after the expansion of earlier variables. It is nil
	// when the value depends on a runtime value.
	expanded *string
	// conditional reports an assignment that the shell can skip. The value is
	// certain only before the offset until.
	conditional bool
	until       uint
	// assignedAt is the offset of the assignment.
	assignedAt uint
}

// appliesAt reports whether the value is certain at an offset in the source.
func (assignment assignmentValue) appliesAt(offset uint) bool {
	return !assignment.conditional || offset < assignment.until
}

// cloneAssignments copies scope-local assignment state for a child shell scope.
func cloneAssignments(in map[string]assignmentValue) map[string]assignmentValue {
	out := make(map[string]assignmentValue, len(in))
	maps.Copy(out, in)

	return out
}

// applyAssignment records assignment in the current scope.
func (currentScope *scope) applyAssignment(
	assignment Assignment,
	expanded *string,
	conditional bool,
	until uint,
) {
	if currentScope.assignments == nil {
		currentScope.assignments = make(map[string]assignmentValue)
	}

	if assignment.Name == "" {
		return
	}

	currentScope.assignments[assignment.Name] = assignmentValue{
		value:       assignment.Value,
		resolvable:  assignment.Resolvable,
		expanded:    expanded,
		conditional: conditional,
		until:       until,
		assignedAt:  assignment.StartByte,
	}
}

// resolveExpansion resolves a word whose whole content is one variable
// expansion backed by a same-scope literal assignment.
func (currentScope *scope) resolveExpansion(text string) (string, bool) {
	return resolveExpansionText(text, currentScope.assignments)
}

// resolveExpansionText resolves exact $NAME and ${NAME} words from assignments.
func resolveExpansionText(text string, assignments map[string]assignmentValue) (string, bool) {
	inner := text
	quoted := false
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		quoted = true
		inner = text[1 : len(text)-1]
	}

	name, ok := expansionName(inner)
	if !ok {
		return "", false
	}

	value, found := assignments[name]
	if !found || !value.resolvable {
		return "", false
	}

	if !quoted && !safeUnquotedExpansionValue(value.value) {
		return "", false
	}

	return value.value, true
}

// expansionName returns the variable name for an exact simple expansion.
func expansionName(text string) (string, bool) {
	if strings.HasPrefix(text, "${") && strings.HasSuffix(text, "}") {
		name := text[2 : len(text)-1]
		return name, isShellName(name)
	}

	if strings.HasPrefix(text, "$") {
		name := text[1:]
		return name, isShellName(name)
	}

	return "", false
}

// isShellName reports whether name is a simple shell variable name.
func isShellName(name string) bool {
	if name == "" {
		return false
	}

	for index, char := range name {
		isLetter := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
		isDigit := char >= '0' && char <= '9'
		if index == 0 && !isLetter && char != '_' {
			return false
		}

		if !isLetter && !isDigit && char != '_' {
			return false
		}
	}

	return true
}

// safeUnquotedExpansionValue reports whether an unquoted exact expansion still
// names one shell word without globbing or word splitting.
func safeUnquotedExpansionValue(value string) bool {
	return !strings.ContainsAny(value, " \t\n*?[")
}
