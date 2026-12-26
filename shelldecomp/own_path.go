package shelldecomp

import (
	"path"
	"slices"
	"strconv"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"mvdan.cc/sh/v3/syntax"
)

const setBuiltin = "set"

// scriptContext contains the values that a shell script knows about itself. It
// is nil for a submitted command.
type scriptContext struct {
	path string
	args []string
	// functions contains the source range of each function. Its arguments
	// replace those of the script.
	functions [][2]uint
	// changesArgs reports a shift or set command that replaces the arguments.
	changesArgs bool
}

// parseShellScript parses the content of a script file. $0, $1, and
// BASH_SOURCE have the values of the run.
func parseShellScript(content []byte, home string, run ScriptRun) *Decomposition {
	start := newScope(run.Cwd, home, 0)
	start.script = &scriptContext{
		path:        run.Path,
		args:        run.Args,
		functions:   nil,
		changesArgs: false,
	}

	return parseShellIn(content, start, DefaultMaxDepth, nil, newVisitedSet())
}

// inspect records the functions and the commands that replace the arguments.
func (context *scriptContext) inspect(node *tree_sitter.Node, source []byte) {
	if context == nil {
		return
	}

	kind := nodeKind(node.Kind())
	if kind == kindFunctionDefinition {
		context.functions = append(context.functions, [2]uint{node.StartByte(), node.EndByte()})
	}

	if kind == kindCommand && replacesArguments(strings.Fields(node.Utf8Text(source))) {
		context.changesArgs = true
	}

	for index := range node.NamedChildCount() {
		if child := node.NamedChild(index); child != nil {
			context.inspect(child, source)
		}
	}
}

// replacesArguments reports shift, and set with an operand. For example,
// "set -e" returns false, and "set -- a" returns true.
func replacesArguments(fields []string) bool {
	if len(fields) == 0 || fields[0] != setBuiltin {
		return len(fields) > 0 && fields[0] == "shift"
	}

	for index := 1; index < len(fields); index++ {
		field := fields[index]
		if field == "--" || field == "-" || field[0] != '-' && field[0] != '+' {
			return true
		}

		if strings.HasSuffix(field, "o") {
			index++
		}
	}

	return false
}

// parameter returns the value of $0 or a numbered argument.
func (context *scriptContext) parameter(name string, offset uint) (string, bool) {
	number, err := strconv.Atoi(name)
	if context == nil || err != nil || number < 0 {
		return "", false
	}

	if number == 0 {
		return context.path, true
	}

	inFunction := slices.ContainsFunc(
		context.functions,
		func(span [2]uint) bool { return span[0] <= offset && offset < span[1] },
	)
	if context.changesArgs || inFunction || number > len(context.args) {
		return "", false
	}

	return context.args[number-1], true
}

// ownPath reads the expansions that scripts use to find their own folder, such
// as ${BASH_SOURCE[0]} and ${0%/*}.
func (builder *wordBuilder) ownPath(part *syntax.ParamExp) (string, bool) {
	context := builder.scope.script
	if context == nil || part.Param == nil || part.Excl || part.Length || part.Width ||
		part.IsSet || part.Flags != nil || part.Slice != nil || part.Repl != nil {
		return "", false
	}

	isSource := part.Param.Value == "BASH_SOURCE" && firstElement(part.Index)
	if !isSource && (part.Param.Value != "0" || part.Index != nil) {
		return "", false
	}

	if part.Exp == nil {
		return context.path, true
	}

	removesName := part.Exp.Op == syntax.RemSmallSuffix && part.Exp.Word != nil &&
		part.Exp.Word.Lit() == "/*"

	return path.Dir(context.path), removesName
}

func firstElement(index syntax.ArithmExpr) bool {
	if index == nil {
		return true
	}

	word, ok := index.(*syntax.Word)

	return ok && word.Lit() == "0"
}

// commandPath reads a substitution that prints a known folder.
//
//   - $(dirname "$0") returns the folder of the script.
//   - $(cd "$(dirname "$0")/.." && pwd) returns the folder above it.
func (builder *wordBuilder) commandPath(statements []*syntax.Stmt) (string, bool) {
	if builder.scope.script == nil || len(statements) != 1 {
		return "", false
	}

	statement := statements[0]
	if list, ok := statement.Cmd.(*syntax.BinaryCmd); ok {
		return builder.enteredPath(list)
	}

	redirectsOutput := slices.ContainsFunc(
		statement.Redirs,
		func(redirect *syntax.Redirect) bool { return redirect.N == nil || redirect.N.Value != "2" },
	)
	words := withoutSeparator(builder.commandWords(statement))

	if redirectsOutput || len(words) == 0 {
		return "", false
	}

	if words[0].value == "pwd" {
		return builder.scope.cwd, path.IsAbs(builder.scope.cwd)
	}

	if words[0].value != "dirname" || len(words) != 2 {
		return "", false
	}

	operand := words[1]

	return path.Dir(operand.value), !operand.unknown && !operand.globbed &&
		path.IsAbs(operand.value)
}

// enteredPath reads a cd command, and then the command after &&.
func (builder *wordBuilder) enteredPath(list *syntax.BinaryCmd) (string, bool) {
	words := withoutSeparator(builder.commandWords(list.X))
	if list.Op != syntax.AndStmt || len(words) != 2 || words[0].value != "cd" {
		return "", false
	}

	inner := wordBuilder{
		scope:   builder.scope.enter(words[1]),
		offset:  builder.offset,
		value:   strings.Builder{},
		pattern: strings.Builder{},
		globbed: false,
		unknown: false,
	}

	return inner.commandPath([]*syntax.Stmt{list.Y})
}

// withoutSeparator removes a -- after the program.
func withoutSeparator(words []shellWord) []shellWord {
	if len(words) > 1 && words[1].value == "--" {
		return slices.Concat(words[:1], words[1:][1:])
	}

	return words
}

// commandWords returns the words of a simple command.
func (builder *wordBuilder) commandWords(statement *syntax.Stmt) []shellWord {
	call, ok := statement.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 || statement.Background || statement.Negated {
		return nil
	}

	words := make([]shellWord, 0, len(call.Args))

	for _, argument := range call.Args {
		word := wordBuilder{
			scope:   builder.scope,
			offset:  builder.offset,
			value:   strings.Builder{},
			pattern: strings.Builder{},
			globbed: false,
			unknown: false,
		}
		word.parts(argument.Parts, false)
		words = append(words, word.word(word.value.String()))
	}

	return words
}

// Python identifiers and functions for the folder of the running script.
const (
	pythonOwnPath     = "__file__"
	pythonParentName  = "parent"
	pythonParentsName = "parents"
	pythonDirectory   = "os.path.dirname"
)

// pythonSamePathMethods return the same path in another form.
var pythonSamePathMethods = []string{"resolve", "absolute", "expanduser"}

// pythonSamePathFunctions return their argument in another form.
var pythonSamePathFunctions = []string{"os.path.abspath", "os.path.realpath", "os.path.normpath"}

// buildBindings records the expression of each assignment to one variable. A
// submitted command does not use it.
func (collector *pythonCollector) buildBindings(root *tree_sitter.Node) {
	if collector.in.ScriptPath == "" {
		return
	}

	var assignments []*tree_sitter.Node
	collectKinds(root, map[string]bool{nodeAssignment: true}, &assignments)

	for _, assignment := range assignments {
		left := assignment.ChildByFieldName("left")

		right := assignment.ChildByFieldName("right")
		if left != nil && right != nil && left.Kind() == nodeIdentifier {
			collector.bindings[left.Utf8Text(collector.in.Source)] = right
		}
	}
}

// classifyImportedChild reads a child command of a script file that uses an
// imported or renamed function, such as run from subprocess. classifyCall reads
// the full forms.
func (collector *pythonCollector) classifyImportedChild(call *tree_sitter.Node) {
	function := call.ChildByFieldName("function")
	if collector.in.ScriptPath == "" || function == nil {
		return
	}

	name := collector.qualifiedName(function)
	module, method, _ := strings.Cut(name, ".")
	arguments := call.ChildByFieldName("arguments")

	switch {
	case name == "os.popen", name == "os.system" && function.Utf8Text(collector.in.Source) != name:
		collector.commandDeletes(firstStringArg(arguments, collector.in.Source), arguments)
	case module == "subprocess" && pythonSubprocessFuncs[method] &&
		function.Utf8Text(collector.in.Source) != name:
		collector.commandDeletes(collector.subprocessLine(arguments), arguments)
	}
}

// runsItself reports sys.executable, the interpreter that runs the script.
func (collector *pythonCollector) runsItself(node *tree_sitter.Node) bool {
	return collector.in.ScriptPath != "" &&
		collector.qualifiedName(node) == "sys.executable"
}

// parentText reads the parent attribute of a path.
func (collector *pythonCollector) parentText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	attribute := node.ChildByFieldName("attribute")
	if collector.in.ScriptPath == "" || attribute == nil ||
		attribute.Utf8Text(collector.in.Source) != pythonParentName {
		return "", false
	}

	text, found := collector.pathText(node.ChildByFieldName("object"), nesting)

	return path.Dir(text), found && path.IsAbs(text)
}

// ancestorText reads an entry of the parents attribute, such as p.parents[1].
func (collector *pythonCollector) ancestorText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	value := node.ChildByFieldName("value")
	subscript := node.ChildByFieldName("subscript")

	if collector.in.ScriptPath == "" || value == nil || subscript == nil ||
		value.Kind() != nodeAttribute {
		return "", false
	}

	attribute := value.ChildByFieldName("attribute")
	level, err := strconv.Atoi(subscript.Utf8Text(collector.in.Source))

	if attribute == nil || attribute.Utf8Text(collector.in.Source) != pythonParentsName ||
		err != nil || level < 0 || level > maximumPathNesting {
		return "", false
	}

	text, found := collector.pathText(value.ChildByFieldName("object"), nesting)
	if !found || !path.IsAbs(text) {
		return "", false
	}

	for range level + 1 {
		text = path.Dir(text)
	}

	return text, true
}

// samePathText reads a function call with a result that is the same path in
// another form, or the folder of the path.
func (collector *pythonCollector) samePathText(
	call *tree_sitter.Node,
	nesting int,
) (string, bool) {
	function := call.ChildByFieldName("function")
	if collector.in.ScriptPath == "" || function == nil {
		return "", false
	}

	name := collector.qualifiedName(function)
	arguments := positionalArgs(call.ChildByFieldName("arguments"))

	if name == pythonDirectory || slices.Contains(pythonSamePathFunctions, name) {
		if len(arguments) != 1 {
			return "", false
		}

		text, found := collector.pathText(arguments[0], nesting)
		if name == pythonDirectory {
			return path.Dir(text), found && path.IsAbs(text)
		}

		return text, found
	}

	attribute := function.ChildByFieldName("attribute")
	if attribute == nil ||
		!slices.Contains(pythonSamePathMethods, attribute.Utf8Text(collector.in.Source)) {
		return "", false
	}

	return collector.pathText(function.ChildByFieldName("object"), nesting)
}
