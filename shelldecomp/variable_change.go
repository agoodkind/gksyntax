package shelldecomp

import (
	"slices"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// variableChanges records the statements that set a variable to a value that
// the parser does not know.
type variableChanges struct {
	// names contains the variables without one certain value in the source.
	names map[string]bool
	// scripts contains the offsets of eval and source, which can set any
	// variable.
	scripts []uint
}

// variableReaders are the builtins that set the variables in their arguments.
var variableReaders = []string{asKeywordRead, "mapfile", "readarray", "getopts", "vared", "unset"}

// scriptRunners are the builtins that run other text in the current shell.
var scriptRunners = []string{evalBuiltin, "source", "."}

// repeatedKinds are the statements with contents that can run again, or that
// run at a different position than the source shows.
var repeatedKinds = map[string]bool{
	nodeForStatement:        true,
	"while_statement":       true,
	"c_style_for_statement": true,
	"function_definition":   true,
}

// findVariableChanges reads every statement of a source.
func findVariableChanges(root *tree_sitter.Node, source []byte) *variableChanges {
	changes := &variableChanges{names: map[string]bool{}, scripts: nil}
	total := map[string]int{}
	repeated := map[string]bool{}

	changes.visit(root, source, false, total, repeated)

	// An assignment in a loop or function can run before an earlier use.
	for name, inRepeated := range repeated {
		if inRepeated && total[name] > 1 {
			changes.names[name] = true
		}
	}

	return changes
}

func (changes *variableChanges) visit(
	node *tree_sitter.Node,
	source []byte,
	inRepeated bool,
	total map[string]int,
	repeated map[string]bool,
) {
	kind := node.Kind()

	switch {
	case nodeKind(kind) == kindVariableAssignment:
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Utf8Text(source)
			total[name]++
			repeated[name] = repeated[name] || inRepeated
		}
	case nodeKind(kind) == kindCommand:
		changes.addCommand(node, source)
	case kind == "unset_command":
		changes.addNames(node, source)
	case kind == nodeForStatement:
		if variable := node.ChildByFieldName("variable"); variable != nil {
			changes.names[variable.Utf8Text(source)] = true
		}
	}

	for index := range node.NamedChildCount() {
		if child := node.NamedChild(index); child != nil {
			changes.visit(child, source, inRepeated || repeatedKinds[kind], total, repeated)
		}
	}
}

// addCommand records a builtin that sets variables. The names builtin and
// command can precede it.
func (changes *variableChanges) addCommand(node *tree_sitter.Node, source []byte) {
	words := make([]string, 0, node.NamedChildCount())

	for index := range node.NamedChildCount() {
		child := node.NamedChild(index)
		if child != nil && nodeKind(child.Kind()) != kindVariableAssignment {
			words = append(words, stripQuotes(child.Utf8Text(source)))
		}
	}

	for len(words) > 0 && evalPrefixes[words[0]] {
		words = words[1:]
	}

	if len(words) == 0 {
		return
	}

	if slices.Contains(scriptRunners, words[0]) {
		changes.scripts = append(changes.scripts, node.StartByte())
	}

	if slices.Contains(variableReaders, words[0]) ||
		words[0] == "printf" && slices.Contains(words, "-v") {
		for _, word := range words[1:] {
			changes.names[word] = true
		}
	}
}

func (changes *variableChanges) addNames(node *tree_sitter.Node, source []byte) {
	for index := range node.NamedChildCount() {
		if child := node.NamedChild(index); child != nil {
			changes.names[child.Utf8Text(source)] = true
		}
	}
}

// hides reports whether a value that starts at one offset can be different at a
// later offset.
func (changes *variableChanges) hides(name string, assignedAt uint, usedAt uint) bool {
	if changes == nil {
		return false
	}

	return changes.names[name] || slices.ContainsFunc(
		changes.scripts,
		func(offset uint) bool { return assignedAt <= offset && offset < usedAt },
	)
}
