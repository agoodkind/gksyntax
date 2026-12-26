// Package shellparser defines the syntax tree that the Bash and Zsh parsers
// return. The packages shellparser/bash and shellparser/zsh compile the parsers
// from the shells' own source code.
package shellparser

import (
	"errors"
	"strings"
)

// MaximumLength is the longest text, in bytes, that the parsers accept. Zsh
// stores positions in 22 bits, and this limit stays below that range.
const MaximumLength = 512 * 1024

var (
	// ErrSyntax reports text that the shell does not accept.
	ErrSyntax = errors.New("shell syntax error")
	// ErrLimit reports text that is too long or too deeply nested to parse.
	ErrLimit = errors.New("shell text exceeds a parser limit")
	// ErrResource reports that the parser could not get memory or a thread.
	ErrResource = errors.New("shell parser could not get a system resource")
)

// Kind is the type of a syntax tree node.
type Kind uint8

// Node kinds. The values match enum gk_kind in internal/csupport/support.h.
const (
	// KindList is a sequence of statements.
	KindList Kind = iota + 1
	// KindCommand is a simple command. It does not have children.
	KindCommand
	// KindAssignment is one or more assignments without a command.
	KindAssignment
	// KindAnd joins two children with &&.
	KindAnd
	// KindOr joins two children with ||.
	KindOr
	// KindPipe has one child for each stage of a pipeline.
	KindPipe
	// KindBackground runs its child with &.
	KindBackground
	// KindNegated inverts the status of its child with !.
	KindNegated
	// KindTimed measures its child with the time keyword.
	KindTimed
	// KindCoprocess runs its child with coproc.
	KindCoprocess
	// KindSubshell runs its children in parentheses.
	KindSubshell
	// KindGroup runs its children in braces.
	KindGroup
	// KindIf has a condition list, a body list, and an optional list for else.
	// An elif is an if node inside the else list.
	KindIf
	// KindCase has one list for each clause.
	KindCase
	// KindLoop has one list for each part of a for, select, repeat, while, or
	// until loop. The body is last.
	KindLoop
	// KindFunction has one list for the function body.
	KindFunction
	// KindTest is a [[ ]] test. It does not have children.
	KindTest
	// KindArithmetic is a (( )) command. It does not have children.
	KindArithmetic
	// KindAlways has a try list and an always list. Only Zsh returns it.
	KindAlways
)

var kindNames = [...]string{
	KindList:       "list",
	KindCommand:    "command",
	KindAssignment: "assignment",
	KindAnd:        "and",
	KindOr:         "or",
	KindPipe:       "pipe",
	KindBackground: "background",
	KindNegated:    "negated",
	KindTimed:      "timed",
	KindCoprocess:  "coprocess",
	KindSubshell:   "subshell",
	KindGroup:      "group",
	KindIf:         "if",
	KindCase:       "case",
	KindLoop:       "loop",
	KindFunction:   "function",
	KindTest:       "test",
	KindArithmetic: "arithmetic",
	KindAlways:     "always",
}

// String returns the lowercase name of the kind.
//
// Node.String uses these names to print a syntax tree.
//
//   - KindPipe returns "pipe".
//   - A value that is not a node kind returns "unknown".
func (kind Kind) String() string {
	if int(kind) < len(kindNames) && kindNames[kind] != "" {
		return kindNames[kind]
	}

	return "unknown"
}

// Node is one element of a shell syntax tree.
//
// The tree does not describe the inside of words. Text such as "$(a; b)" is
// part of a command, and the parsers check its syntax without adding nodes.
type Node struct {
	Kind     Kind
	Children []*Node
}

// String returns the tree in prefix form.
//
// Parentheses contain a node and its children. A node without children is only
// its kind.
//
//   - "a | b" returns "(list (pipe command command))".
//   - "x=1; a &" returns "(list assignment (background command))".
func (node *Node) String() string {
	var builder strings.Builder

	node.write(&builder)

	return builder.String()
}

func (node *Node) write(builder *strings.Builder) {
	if len(node.Children) == 0 {
		builder.WriteString(node.Kind.String())

		return
	}

	builder.WriteString("(" + node.Kind.String())

	for _, child := range node.Children {
		builder.WriteByte(' ')
		child.write(builder)
	}

	builder.WriteByte(')')
}
