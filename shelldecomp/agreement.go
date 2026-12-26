package shelldecomp

import (
	"maps"

	"goodkind.io/gksyntax/shellparser"
	"goodkind.io/gksyntax/shellparser/bash"
	"goodkind.io/gksyntax/shellparser/zsh"
	"mvdan.cc/sh/v3/syntax"
)

// shellReader pairs the Go parser's dialect with the parser from the shell's
// own source code. Constructs requires both to agree.
type shellReader struct {
	dialect syntax.LangVariant
	parse   func(string) (*shellparser.Node, error)
}

var shellReaders = []shellReader{
	{dialect: syntax.LangBash, parse: bash.Parse},
	{dialect: syntax.LangZsh, parse: zsh.Parse},
}

// structureCounts is the number of each construct outside words. The shells'
// parsers do not describe the inside of a word, such as "$(a; b)".
type structureCounts map[shellparser.Kind]int

// agrees reports whether the shell's own parser accepts the command and finds
// the same structure as the Go parser.
func (reader shellReader) agrees(command string, file *syntax.File) bool {
	tree, err := reader.parse(command)
	if err != nil {
		return false
	}

	fromShell := structureCounts{}
	fromShell.addNode(tree)

	fromLibrary := structureCounts{}
	fromLibrary.addFile(file)

	return maps.Equal(fromShell, fromLibrary)
}

func (counts structureCounts) addNode(node *shellparser.Node) {
	if node == nil {
		return
	}

	switch node.Kind {
	case shellparser.KindList:
		counts.addSequence(node.Children)
	case shellparser.KindGroup, shellparser.KindSubshell:
		counts[node.Kind]++
		counts.addSequence(node.Children)
	case shellparser.KindPipe:
		counts[shellparser.KindPipe] += len(node.Children) - 1
	case shellparser.KindCommand, shellparser.KindAssignment, shellparser.KindNegated,
		shellparser.KindTimed, shellparser.KindTest, shellparser.KindArithmetic:
		// These nodes are single statements or modify one statement.
	case shellparser.KindAnd, shellparser.KindOr, shellparser.KindBackground,
		shellparser.KindCoprocess, shellparser.KindIf, shellparser.KindCase,
		shellparser.KindLoop, shellparser.KindFunction, shellparser.KindAlways:
		counts[node.Kind]++
	}

	for _, child := range node.Children {
		counts.addNode(child)
	}
}

// addSequence counts each statement that follows another one. A background
// statement does not add an entry, because KindBackground already reports it.
func (counts structureCounts) addSequence(statements []*shellparser.Node) {
	for index, statement := range statements {
		if index+1 < len(statements) && statement.Kind != shellparser.KindBackground {
			counts[shellparser.KindList]++
		}
	}
}

func (counts structureCounts) addFile(file *syntax.File) {
	// The shells' parsers do not report the braces of a function body or an
	// always block as a group.
	ownBraces := map[*syntax.Block]bool{}

	syntax.Walk(
		file,
		func(node syntax.Node) bool {
			switch typed := node.(type) {
			case *syntax.Word, *syntax.Assign, *syntax.Redirect:
				return false
			case *syntax.File:
				counts.addStatements(typed.Stmts)
			case *syntax.Block:
				if !ownBraces[typed] {
					counts[shellparser.KindGroup]++
				}

				counts.addStatements(typed.Stmts)
			case *syntax.TryClause:
				counts[shellparser.KindAlways]++
				ownBraces[typed.Try] = true
				ownBraces[typed.Always] = true
			case *syntax.Subshell:
				counts[shellparser.KindSubshell]++
				counts.addStatements(typed.Stmts)
			case *syntax.BinaryCmd:
				counts.addOperator(typed.Op)
			case *syntax.CoprocClause:
				counts[shellparser.KindCoprocess]++
			case *syntax.FuncDecl:
				counts[shellparser.KindFunction]++

				if body, ok := typed.Body.Cmd.(*syntax.Block); ok {
					ownBraces[body] = true
				}
			default:
				counts.addControlFlow(node)
			}

			return true
		},
	)
}

func (counts structureCounts) addOperator(operator syntax.BinCmdOperator) {
	switch operator {
	case syntax.AndStmt:
		counts[shellparser.KindAnd]++
	case syntax.OrStmt:
		counts[shellparser.KindOr]++
	case syntax.Pipe, syntax.PipeAll:
		counts[shellparser.KindPipe]++
	}
}

func (counts structureCounts) addControlFlow(node syntax.Node) {
	switch typed := node.(type) {
	case *syntax.IfClause:
		// The library represents a final else as an if without a condition.
		if len(typed.Cond) > 0 {
			counts[shellparser.KindIf]++
		}

		counts.addStatements(typed.Cond)
		counts.addStatements(typed.Then)
	case *syntax.CaseClause:
		counts[shellparser.KindCase]++
	case *syntax.CaseItem:
		counts.addStatements(typed.Stmts)
	case *syntax.WhileClause:
		counts[shellparser.KindLoop]++
		counts.addStatements(typed.Cond)
		counts.addStatements(typed.Do)
	case *syntax.ForClause:
		counts[shellparser.KindLoop]++
		counts.addStatements(typed.Do)
	case *syntax.RepeatClause:
		counts[shellparser.KindLoop]++
		counts.addStatements(typed.Do)
	}
}

func (counts structureCounts) addStatements(statements []*syntax.Stmt) {
	for index, statement := range statements {
		background := statement.Background || statement.Disown
		if background {
			counts[shellparser.KindBackground]++
		} else if index+1 < len(statements) {
			counts[shellparser.KindList]++
		}
	}
}
