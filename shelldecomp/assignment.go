package shelldecomp

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// walkAssignment records a persistent shell variable assignment and updates
// the current scope's literal assignment state.
func (walk *walker) walkAssignment(node *tree_sitter.Node, currentScope *scope) {
	walk.walkSubstitutions(node, currentScope)
	assignment := extractAssignment(node, walk.source, currentScope.id)
	walk.result.assigns = append(walk.result.assigns, assignment)
	conditional, until := conditionalUntil(node, walk.source)
	expanded := expandedAssignment(node, walk.source, currentScope)
	currentScope.applyAssignment(assignment, expanded, conditional, until)
}

// expandedAssignment returns the value of an assignment after the expansion of
// earlier variables, or nil when the value is not certain.
func expandedAssignment(node *tree_sitter.Node, source []byte, currentScope *scope) *string {
	valueNode := node.ChildByFieldName("value")
	if valueNode == nil || assignmentUsesAppend(node.ChildByFieldName("name"), valueNode, source) {
		return nil
	}

	words := shellWords("x "+valueNode.Utf8Text(source), currentScope, node.StartByte())
	if len(words) != 2 || words[1].unknown || words[1].globbed {
		return nil
	}

	value := expandTilde(words[1].value, currentScope.homeDir)

	return &value
}

// conditionalKinds are the statements that can skip or repeat their contents.
var conditionalKinds = map[string]bool{
	"if_statement":          true,
	"while_statement":       true,
	nodeForStatement:        true,
	"c_style_for_statement": true,
	"case_statement":        true,
	"function_definition":   true,
	string(kindPipeline):    true,
}

// conditionalUntil reports whether the shell can skip an assignment, and the
// offset where its value stops being certain.
//
//   - In "a && X=1 && b; c", the value is certain in b and uncertain in c.
//   - In "a || X=1", the value is uncertain everywhere.
func conditionalUntil(node *tree_sitter.Node, source []byte) (bool, uint) {
	conditional := false
	until := uint(len(source))

	for child, parent := node, node.Parent(); parent != nil; child, parent = parent, parent.Parent() {
		if conditionalKinds[parent.Kind()] {
			conditional = true
			until = min(until, parent.EndByte())
		}

		if nodeKind(parent.Kind()) != kindList {
			continue
		}

		if strings.Contains(listOperators(parent), "||") {
			return true, 0
		}

		if first := parent.Child(0); first != nil && first.StartByte() != child.StartByte() {
			conditional = true
			until = min(until, listEnd(parent))
		}
	}

	return conditional, until
}

// listOperators returns the operators of a list and the lists that contain it.
func listOperators(node *tree_sitter.Node) string {
	var operators strings.Builder

	for list := node; list != nil && nodeKind(list.Kind()) == kindList; list = list.Parent() {
		for index := range list.ChildCount() {
			if child := list.Child(index); child != nil && !child.IsNamed() {
				operators.WriteString(child.Kind())
			}
		}
	}

	return operators.String()
}

// listEnd returns the end of the outermost list around a list.
func listEnd(node *tree_sitter.Node) uint {
	end := node.EndByte()
	for list := node; list != nil && nodeKind(list.Kind()) == kindList; list = list.Parent() {
		end = list.EndByte()
	}

	return end
}

// extractAssignment turns a variable_assignment node into a public Assignment.
func extractAssignment(node *tree_sitter.Node, source []byte, scopeID int) Assignment {
	assignment := Assignment{
		Name:       "",
		Value:      "",
		Resolvable: false,
		ScopeID:    scopeID,
		StartByte:  node.StartByte(),
		EndByte:    node.EndByte(),
		Text:       node.Utf8Text(source),
	}

	nameNode := node.ChildByFieldName("name")
	if nameNode != nil && nodeKind(nameNode.Kind()) == kindVariableName {
		name := nameNode.Utf8Text(source)
		if isShellName(name) {
			assignment.Name = name
		}
	}

	if assignment.Name == "" {
		return assignment
	}

	valueNode := node.ChildByFieldName("value")
	value := ""
	valueResolvable := true
	if valueNode != nil {
		value, valueResolvable = literalValue(valueNode, source)
	}

	if !valueResolvable || assignmentUsesAppend(nameNode, valueNode, source) {
		return assignment
	}

	assignment.Value = value
	assignment.Resolvable = true

	return assignment
}

// assignmentUsesAppend reports whether a variable_assignment uses += rather
// than =. Appends depend on previous runtime state, so they are not literal.
func assignmentUsesAppend(
	nameNode *tree_sitter.Node,
	valueNode *tree_sitter.Node,
	source []byte,
) bool {
	if nameNode == nil || valueNode == nil {
		return false
	}

	start := nameNode.EndByte()
	end := valueNode.StartByte()
	if start > end || end > uint(len(source)) {
		return false
	}

	operator := string(source[start:end])

	return strings.Contains(operator, "+=")
}
