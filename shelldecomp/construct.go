package shelldecomp

import (
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// ConstructKind classifies shell syntax that joins, nests, repeats, or hides
// commands and values.
type ConstructKind string

// Construct kinds report syntax. A consumer decides which ones it accepts.
const (
	ConstructAnd                 ConstructKind = "and"
	ConstructOr                  ConstructKind = "or"
	ConstructPipe                ConstructKind = "pipe"
	ConstructSequence            ConstructKind = "sequence"
	ConstructBackground          ConstructKind = "background"
	ConstructSubstitution        ConstructKind = "substitution"
	ConstructProcessSubstitution ConstructKind = "process_substitution"
	ConstructSubshell            ConstructKind = "subshell"
	ConstructGroup               ConstructKind = "group"
	ConstructConditional         ConstructKind = "conditional"
	ConstructLoop                ConstructKind = "loop"
	ConstructFunction            ConstructKind = "function"
	// ConstructAssigns reports a shell variable that the command sets. A
	// setting before one program, such as FOO=bar make, does not report it.
	ConstructAssigns ConstructKind = "assigns"
	// ConstructUses reports a variable that the shell expands.
	ConstructUses ConstructKind = "uses"
	// ConstructEmbeddedShell reports text that another shell runs. The
	// constructs inside that text follow this entry.
	ConstructEmbeddedShell ConstructKind = "embedded_shell"
	// ConstructUnresolved reports a command that depends on a runtime value.
	ConstructUnresolved ConstructKind = "unresolved"
	// ConstructUncertain reports text that a parser rejects, or that two of the
	// parsers read differently.
	ConstructUncertain ConstructKind = "uncertain"
)

// Construct is one occurrence of a construct. Name is the variable name for
// ConstructAssigns and ConstructUses, and is empty for other kinds.
type Construct struct {
	Kind ConstructKind
	Name string
}

// Constructs returns the constructs in a shell command, with one entry for each
// occurrence. A single command without variables returns an empty result.
//
// Quoted text, comments, redirections, and quoted heredoc data are data and do
// not add entries. Each embedded shell script adds its own entries.
//
//   - "git log | head" returns pipe.
//   - "ssh host 'ls; pwd'" returns embedded_shell and sequence.
//   - "rm -rf \"$WT\"" returns uses with the name WT.
//   - "eval \"$CMD\"" returns uses, embedded_shell, and unresolved.
func Constructs(command string) []Construct {
	return constructsWith(command, DefaultMaxDepth, shellReaders)
}

// constructsWith parses the command with each reader. When two readers disagree
// about it, the result is uncertain.
func constructsWith(command string, depth int, readers []shellReader) []Construct {
	if strings.TrimSpace(command) == "" {
		return nil
	}

	uncertain := []Construct{{Kind: ConstructUncertain, Name: ""}}
	if depth <= 0 {
		return uncertain
	}

	var result []Construct

	for index, reader := range readers {
		found, ok := readerConstructs(command, reader)
		if !ok || index > 0 && !slices.Equal(found, result) {
			return uncertain
		}

		result = found
	}

	decomposition := Parse(command, "", "")

	for _, parsed := range decomposition.Commands() {
		if readsPipelineCommands(parsed) {
			result = append(
				result,
				Construct{Kind: ConstructEmbeddedShell, Name: ""},
				Construct{Kind: ConstructUnresolved, Name: ""},
			)
		}
	}

	for _, region := range decomposition.EmbeddedRegions() {
		if region.Lang != LangShell {
			continue
		}

		result = append(result, Construct{Kind: ConstructEmbeddedShell, Name: ""})
		if region.Unresolved {
			result = append(result, Construct{Kind: ConstructUnresolved, Name: ""})

			continue
		}

		result = append(result, constructsWith(region.Text, depth-1, readers)...)
	}

	return result
}

// readsPipelineCommands reports a shell in a pipeline that runs the text from
// its standard input. That text is known only when the pipeline runs.
//
//   - curl URL | sh and curl URL | sudo bash -s value return true.
//   - cat names | bash script.sh returns false.
func readsPipelineCommands(command Command) bool {
	if command.PipelineEndByte == 0 || !isShellInterpreter(command.Argv0) {
		return false
	}

	for _, arg := range command.Args {
		if arg.Value == "-s" {
			return true
		}
	}

	script, _ := shellCommandString(command.Argv0, command.Args)

	return script == nil
}

// readerConstructs reports false when either parser of a shell rejects the
// command, or when the two parsers find a different structure.
func readerConstructs(command string, reader shellReader) ([]Construct, bool) {
	file, err := syntax.NewParser(syntax.Variant(reader.dialect)).Parse(
		strings.NewReader(command),
		"",
	)
	if err != nil || !reader.agrees(command, file) {
		return nil, false
	}

	collector := constructCollector{found: nil, elseBranches: map[*syntax.IfClause]bool{}}
	syntax.Walk(file, collector.visit)

	return collector.found, true
}

// constructCollector gathers constructs during one walk of a syntax tree.
type constructCollector struct {
	found []Construct
	// elseBranches lists the elif and else parts of an if statement. The parser
	// represents each part as another if statement.
	elseBranches map[*syntax.IfClause]bool
}

func (collector *constructCollector) add(kind ConstructKind) {
	collector.found = append(collector.found, Construct{Kind: kind, Name: ""})
}

func (collector *constructCollector) assigns(name string) {
	if syntax.ValidName(name) {
		collector.found = append(collector.found, Construct{Kind: ConstructAssigns, Name: name})
	}
}

func (collector *constructCollector) uses(name string) {
	collector.found = append(collector.found, Construct{Kind: ConstructUses, Name: name})
}

func (collector *constructCollector) visit(node syntax.Node) bool {
	switch typed := node.(type) {
	case *syntax.File:
		collector.statements(typed.Stmts)
	case *syntax.Block:
		collector.add(ConstructGroup)
		collector.statements(typed.Stmts)
	case *syntax.Subshell:
		collector.add(ConstructSubshell)
		collector.statements(typed.Stmts)
	case *syntax.CmdSubst:
		collector.add(ConstructSubstitution)
		collector.statements(typed.Stmts)
	case *syntax.ProcSubst:
		collector.add(ConstructProcessSubstitution)
		collector.statements(typed.Stmts)
	case *syntax.BinaryCmd:
		collector.binary(typed.Op)
	case *syntax.FuncDecl:
		collector.add(ConstructFunction)
	case *syntax.CoprocClause:
		collector.add(ConstructBackground)
	default:
		collector.controlFlow(node)
		collector.variables(node)
		collector.arithmetic(node)
	}

	return true
}

func (collector *constructCollector) controlFlow(node syntax.Node) {
	switch typed := node.(type) {
	case *syntax.IfClause:
		if !collector.elseBranches[typed] {
			collector.add(ConstructConditional)
		}

		if typed.Else != nil {
			collector.elseBranches[typed.Else] = true
		}

		collector.statements(typed.Cond)
		collector.statements(typed.Then)
	case *syntax.CaseClause:
		collector.add(ConstructConditional)
	case *syntax.CaseItem:
		collector.statements(typed.Stmts)
	case *syntax.WhileClause:
		collector.add(ConstructLoop)
		collector.statements(typed.Cond)
		collector.statements(typed.Do)
	case *syntax.ForClause:
		collector.add(ConstructLoop)
		collector.statements(typed.Do)
	case *syntax.RepeatClause:
		collector.add(ConstructLoop)
		collector.statements(typed.Do)
	case *syntax.TryClause:
		collector.add(ConstructGroup)
	}
}

func (collector *constructCollector) binary(operator syntax.BinCmdOperator) {
	switch operator {
	case syntax.AndStmt:
		collector.add(ConstructAnd)
	case syntax.OrStmt:
		collector.add(ConstructOr)
	case syntax.Pipe, syntax.PipeAll:
		collector.add(ConstructPipe)
	}
}

// statements reports each statement that follows another one. A background
// statement reports background instead of a sequence with the next statement.
func (collector *constructCollector) statements(statements []*syntax.Stmt) {
	for index, statement := range statements {
		if statement.Background || statement.Coprocess || statement.Disown {
			collector.add(ConstructBackground)

			continue
		}

		if index+1 < len(statements) {
			collector.add(ConstructSequence)
		}
	}
}

func (collector *constructCollector) variables(node syntax.Node) {
	switch typed := node.(type) {
	case *syntax.CallExpr:
		if len(typed.Args) == 0 {
			collector.assignments(typed.Assigns)

			return
		}

		collector.programName(typed.Args[0])
		collector.builtinAssignments(typed.Args)
	case *syntax.DeclClause:
		collector.assignments(typed.Args)
	case *syntax.WordIter:
		if typed.Name != nil {
			collector.assigns(typed.Name.Value)
		}

		for _, name := range typed.Names {
			collector.assigns(name.Value)
		}
	case *syntax.ParamExp:
		collector.expansion(typed)
	case *syntax.Redirect:
		// A redirection such as {fd}>file stores the descriptor in a variable.
		if typed.N != nil {
			collector.assigns(strings.Trim(typed.N.Value, "{}"))
		}
	}
}

func (collector *constructCollector) assignments(assignments []*syntax.Assign) {
	for _, assignment := range assignments {
		if assignment.Name != nil {
			collector.assigns(assignment.Name.Value)
		}
	}
}

func (collector *constructCollector) expansion(expansion *syntax.ParamExp) {
	if expansion.Param == nil {
		return
	}

	collector.uses(expansion.Param.Value)

	if expansion.Exp != nil && (expansion.Exp.Op == syntax.AssignUnset ||
		expansion.Exp.Op == syntax.AssignUnsetOrNull) {
		collector.assigns(expansion.Param.Value)
	}
}

// programName reports a program that depends on a runtime value. A name with a
// literal final path element, such as "$HOME/bin/tool", is known.
func (collector *constructCollector) programName(word *syntax.Word) {
	parts := word.Parts
	if len(parts) == 1 {
		if quoted, ok := parts[0].(*syntax.DblQuoted); ok {
			parts = quoted.Parts
		}
	}

	dynamic := false

	for _, part := range parts {
		literal, ok := part.(*syntax.Lit)

		switch {
		case ok:
			dynamic = dynamic && !strings.Contains(literal.Value, "/")
		default:
			_, quoted := part.(*syntax.SglQuoted)
			dynamic = dynamic || !quoted
		}
	}

	if dynamic {
		collector.add(ConstructUnresolved)
	}
}

// assigningBuiltins maps each builtin that sets variables by name to a function
// that selects the operands with those names.
var assigningBuiltins = map[string]func([]*syntax.Word) []*syntax.Word{
	asKeywordRead: allOperands,
	"mapfile":     allOperands,
	"readarray":   allOperands,
	"vared":       allOperands,
	"getopts":     secondOperand,
	"printf": func(operands []*syntax.Word) []*syntax.Word {
		if len(operands) == 0 || operands[0].Lit() != "-v" {
			return nil
		}

		return secondOperand(operands)
	},
}

func allOperands(operands []*syntax.Word) []*syntax.Word {
	return operands
}

func secondOperand(operands []*syntax.Word) []*syntax.Word {
	if len(operands) <= 1 {
		return nil
	}

	return operands[1:2]
}

// builtinAssignments reports the variables that a builtin sets by name.
func (collector *constructCollector) builtinAssignments(args []*syntax.Word) {
	selectNames, found := assigningBuiltins[args[0].Lit()]
	if !found {
		return
	}

	for _, operand := range selectNames(args[1:]) {
		collector.assigns(operand.Lit())
	}
}

// arithmetic reports the bare names in an arithmetic expression. The shell
// reads x in $((x + 1)) as a variable, and x++ also sets it.
func (collector *constructCollector) arithmetic(node syntax.Node) {
	switch typed := node.(type) {
	case *syntax.ArithmExp:
		collector.arithmeticName(typed.X, false)
	case *syntax.ArithmCmd:
		collector.arithmeticName(typed.X, false)
	case *syntax.ParenArithm:
		collector.arithmeticName(typed.X, false)
	case *syntax.LetClause:
		for _, expression := range typed.Exprs {
			collector.arithmeticName(expression, false)
		}
	case *syntax.CStyleLoop:
		for _, expression := range []syntax.ArithmExpr{typed.Init, typed.Cond, typed.Post} {
			collector.arithmeticName(expression, false)
		}
	case *syntax.UnaryArithm:
		collector.arithmeticName(typed.X, typed.Op == syntax.Inc || typed.Op == syntax.Dec)
	case *syntax.BinaryArithm:
		// Every assignment operator ends with an equal sign.
		operator := typed.Op.String()
		comparison := typed.Op == syntax.Eql || typed.Op == syntax.Neq ||
			typed.Op == syntax.Leq || typed.Op == syntax.Geq
		collector.arithmeticName(typed.X, strings.HasSuffix(operator, "=") && !comparison)
		collector.arithmeticName(typed.Y, false)
	}
}

func (collector *constructCollector) arithmeticName(expression syntax.ArithmExpr, sets bool) {
	word, ok := expression.(*syntax.Word)
	if !ok || word == nil || !syntax.ValidName(word.Lit()) {
		return
	}

	if sets {
		collector.assigns(word.Lit())
	} else {
		collector.uses(word.Lit())
	}
}
