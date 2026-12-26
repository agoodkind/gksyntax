package shelldecomp

import (
	"path"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"mvdan.cc/sh/v3/syntax"
)

const findProgram = "find"

// ScriptRun is a program file that a command runs. Path is an absolute path
// when Resolvable is true, and Unresolvable otherwise.
type ScriptRun struct {
	Path       string
	Resolvable bool
	// Lang is LangUnknown when the file runs directly. Its first line then
	// selects the interpreter.
	Lang Lang
	// Interpreter is the program that reads the file, such as bash or python3.
	// It is empty for a direct run and for source.
	Interpreter string
	// Direct reports a file that runs by its path, such as ./build.sh. The file
	// can also be a compiled program.
	Direct bool
	// Module reports a Python module name. The file exists only when the module
	// is in the working directory.
	Module bool
	// Args are the arguments of the script, up to the first unknown one.
	Args []string
	// Remote reports a command that runs on another machine or in a container.
	Remote bool
	Cwd    string
	Raw    string
}

// same reports whether two runs start the same program in the same way.
func (run ScriptRun) same(other ScriptRun) bool {
	return run.Path == other.Path && run.Lang == other.Lang && run.Cwd == other.Cwd &&
		run.Raw == other.Raw && run.Remote == other.Remote && slices.Equal(run.Args, other.Args)
}

// programFacts are the programs that the source starts.
type programFacts struct {
	runs []ScriptRun
	// nestedRuns contains the runs that come from embedded code.
	nestedRuns []ScriptRun
	// children contains the command lines that a Python program starts.
	children []*Decomposition
	// unknownChild reports a Python child command that depends on a runtime
	// value.
	unknownChild bool
}

func (facts *programFacts) addRuns(runs []ScriptRun) {
	for _, run := range runs {
		if !slices.ContainsFunc(facts.runs, run.same) {
			facts.runs = append(facts.runs, run)
		}
	}
}

// addChild records a command line that a Python program starts.
func (decomposition *Decomposition) addChild(child *Decomposition) {
	if child == nil {
		decomposition.programs.unknownChild = true

		return
	}

	decomposition.programs.children = append(decomposition.programs.children, child)
	decomposition.programs.addRuns(child.programs.runs)
}

// ScriptRuns returns the program files that the commands run, including the
// commands in embedded code. It does not read the files.
//
// A program that the shell finds through PATH does not have an entry.
//
//   - "bash a.sh x" in /w returns /w/a.sh with the argument x.
//   - "cd /w && ./a" returns /w/a as a direct run.
//   - "python3 -c 'pass'" returns an empty result.
func (decomposition *Decomposition) ScriptRuns() []ScriptRun {
	return decomposition.programs.runs
}

// interpreterOptions is the option syntax of a program that runs a script file.
type interpreterOptions struct {
	lang Lang
	// inline lists the option letters that take program text.
	inline string
	// separate lists the option letters that take a value. The next word is the
	// value when the letter ends its group.
	separate string
	// attached lists the option letters with a value in the same word.
	attached string
	// module lists the option letters that take a module name.
	module     string
	inlineLong []string
	valueLong  []string
}

var javaScriptOptions = interpreterOptions{
	lang:       LangJavaScript,
	inline:     "ep",
	separate:   "rC",
	attached:   "",
	module:     "",
	inlineLong: []string{"--eval", "--print"},
	valueLong:  []string{"--require", "--import", "--loader", "--conditions", "--env-file"},
}

var pythonOptions = shortOptions(LangPython, "c", "WX", "", "m")

// scriptInterpreters contains each program that runs a script file, except the
// shells. A version number can follow the program, as in python3.12.
var scriptInterpreters = map[string]interpreterOptions{
	pythonArgv0: pythonOptions,
	"pypy":      pythonOptions,
	jsArgv0:     javaScriptOptions,
	"nodejs":    javaScriptOptions,
	rubyArgv0:   shortOptions(LangRuby, "e", "rICE", "iKWx0FT", ""),
	perlArgv0:   shortOptions(LangPerl, "eE", "I", "imM0lFCxVdD", ""),
	"php":       shortOptions(LangPHP, "rBRES", "cdzt", "", ""),
	"osascript": shortOptions(LangAppleScript, "e", "ls", "", ""),
	"lua":       shortOptions(LangOpaque, "e", "l", "", ""),
	"tclsh":     shortOptions(LangOpaque, "", "", "", ""),
	"Rscript":   shortOptions(LangOpaque, "e", "", "", ""),
}

func shortOptions(lang Lang, inline, separate, attached, module string) interpreterOptions {
	return interpreterOptions{
		lang:       lang,
		inline:     inline,
		separate:   separate,
		attached:   attached,
		module:     module,
		inlineLong: nil,
		valueLong:  nil,
	}
}

func lookupInterpreter(name string) (interpreterOptions, bool) {
	options, found := scriptInterpreters[name]
	if !found {
		options, found = scriptInterpreters[strings.TrimRight(name, "0123456789.")]
	}

	return options, found
}

// scriptOperand is the position of the script in the arguments of an
// interpreter.
type scriptOperand struct {
	index  int
	module bool
	// stdin reports that the interpreter reads the program from its input.
	stdin bool
}

var noScriptOperand = scriptOperand{index: -1, module: false, stdin: false}

// find returns the script operand. An option with program text means that the
// command does not run a file.
func (options interpreterOptions) find(args []shellWord) scriptOperand {
	for index := 0; index < len(args); index++ {
		word := args[index].value

		switch {
		case args[index].unknown || !strings.HasPrefix(word, "-"):
			return scriptOperand{index: index, module: false, stdin: false}
		case word == "-":
			return scriptOperand{index: -1, module: false, stdin: true}
		case word == "--":
			return scriptOperand{index: index + 1, module: false, stdin: false}
		case strings.HasPrefix(word, "--"):
			name, _, attached := strings.Cut(word, "=")
			if slices.Contains(options.inlineLong, name) {
				return noScriptOperand
			}

			if slices.Contains(options.valueLong, name) && !attached {
				index++
			}
		default:
			kind, last := options.groupEnd(word[1:])

			switch {
			case kind == optionInline:
				return noScriptOperand
			case kind == optionModule && last:
				return scriptOperand{index: index + 1, module: true, stdin: false}
			case kind == optionModule:
				return noScriptOperand
			case kind == optionSeparate && last:
				index++
			}
		}
	}

	return scriptOperand{index: -1, module: false, stdin: true}
}

type optionKind int

const (
	optionFlag optionKind = iota
	optionInline
	optionModule
	optionSeparate
)

// groupEnd returns the kind of the first letter in an option group that takes a
// value, and whether that letter ends the group.
func (options interpreterOptions) groupEnd(letters string) (optionKind, bool) {
	for index := range len(letters) {
		letter := letters[index]
		last := index == len(letters)-1

		switch {
		case strings.IndexByte(options.inline, letter) >= 0:
			return optionInline, last
		case strings.IndexByte(options.module, letter) >= 0:
			return optionModule, last
		case strings.IndexByte(options.separate, letter) >= 0:
			return optionSeparate, last
		case strings.IndexByte(options.attached, letter) >= 0:
			return optionFlag, last
		}
	}

	return optionFlag, true
}

// shellOperand returns the script operand of a shell.
func shellOperand(argv0 string, args []shellWord) scriptOperand {
	words := make([]Word, 0, len(args))
	for _, arg := range args {
		words = append(
			words,
			Word{Text: arg.raw, Resolvable: !arg.unknown, Value: arg.value, Kind: ""},
		)
	}

	script, readsString := shellCommandString(argv0, words)
	if readsString {
		return noScriptOperand
	}

	for index := range words {
		if script == &words[index] {
			return scriptOperand{index: index, module: false, stdin: false}
		}
	}

	return scriptOperand{index: -1, module: false, stdin: true}
}

// collectScripts records the program files that one command runs. The node is a
// command, or a command with redirections.
func (walk *walker) collectScripts(
	node *tree_sitter.Node,
	words []shellWord,
	currentScope *scope,
) {
	runs := scriptRuns(
		deleteCall{
			program:     literalWord(""),
			argv0:       "",
			args:        words,
			scope:       currentScope,
			input:       nil,
			placeholder: "",
		},
		func() (shellWord, bool) {
			return inputFile(node.Utf8Text(walk.source), currentScope, node.StartByte())
		},
	)
	walk.result.programs.addRuns(runs)
}

// scriptRuns returns the files that a command runs after its wrappers. The
// stdin function returns the file that a redirection supplies as input.
func scriptRuns(call deleteCall, stdin func() (shellWord, bool)) []ScriptRun {
	call, known := call.unwrapped()
	if !known {
		// A program such as "$DIR/run.sh" is a file with an unknown path.
		if strings.Contains(call.program.raw, "/") {
			return []ScriptRun{call.scriptRun(call.program, LangUnknown, "", nil)}
		}

		return nil
	}

	if call.argv0 == findProgram {
		return call.findRuns()
	}

	if call.argv0 == "source" || call.argv0 == "." {
		args := call.args
		if len(args) > 0 && args[0].value == "--" {
			args = args[1:]
		}

		if len(args) == 0 {
			return nil
		}

		return []ScriptRun{call.scriptRun(args[0], LangShell, "", args[1:])}
	}

	lang := LangShell
	operand := noScriptOperand

	if isShellInterpreter(call.argv0) {
		operand = shellOperand(call.argv0, call.args)
	} else if options, found := lookupInterpreter(call.argv0); found {
		lang = options.lang
		operand = options.find(call.args)
	} else if strings.Contains(call.program.value, "/") {
		return []ScriptRun{call.scriptRun(call.program, LangUnknown, "", call.args)}
	}

	if operand.stdin {
		if file, found := stdin(); found {
			return []ScriptRun{call.scriptRun(file, lang, call.argv0, nil)}
		}
	}

	if operand.index < 0 || operand.index >= len(call.args) {
		return nil
	}

	script := call.args[operand.index]
	if operand.module {
		script.value = strings.ReplaceAll(script.value, ".", "/") + ".py"
	}

	run := call.scriptRun(script, lang, call.argv0, call.args[operand.index+1:])
	run.Module = operand.module

	return []ScriptRun{run}
}

// findRuns returns the files that the commands of find run.
func (call deleteCall) findRuns() []ScriptRun {
	var runs []ScriptRun

	for index := 0; index < len(call.args); index++ {
		if !findExecActions[call.args[index].value] {
			continue
		}

		end := findActionEnd(call.args, index)
		inner := call
		inner.args = call.args[index+1 : end]
		inner.placeholder = inputPlaceholder
		runs = append(
			runs,
			scriptRuns(inner, func() (shellWord, bool) { return literalWord(""), false })...,
		)
		index = end
	}

	return runs
}

func (call deleteCall) scriptRun(
	script shellWord,
	lang Lang,
	interpreter string,
	args []shellWord,
) ScriptRun {
	run := ScriptRun{
		Path:        Unresolvable,
		Resolvable:  false,
		Lang:        lang,
		Interpreter: interpreter,
		Direct:      lang == LangUnknown,
		Module:      false,
		Args:        nil,
		Remote:      false,
		Cwd:         call.scope.cwd,
		Raw:         script.raw,
	}

	for _, arg := range args {
		if arg.unknown || arg.globbed || call.usesInput(arg) {
			break
		}

		run.Args = append(run.Args, arg.value)
	}

	if script.unknown || script.globbed || script.value == "" || call.usesInput(script) {
		return run
	}

	resolved := call.scope.resolvePath(script.value)
	if resolved != Unresolvable && path.IsAbs(resolved) {
		run.Path = resolved
		run.Resolvable = true
	}

	return run
}

// usesInput reports a word that contains the placeholder of find or xargs.
func (call deleteCall) usesInput(word shellWord) bool {
	return call.placeholder != "" && strings.Contains(word.value, call.placeholder)
}

// inputFile returns the file of an input redirection, as in "bash < a.sh".
func inputFile(text string, currentScope *scope, offset uint) (shellWord, bool) {
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil || len(file.Stmts) == 0 {
		return literalWord(""), false
	}

	for _, redirect := range file.Stmts[0].Redirs {
		if redirect.Op != syntax.RdrIn || redirect.N != nil || redirect.Word == nil {
			continue
		}

		raw := text[redirect.Word.Pos().Offset():redirect.Word.End().Offset()]
		if words := expandWord(redirect.Word, raw, currentScope, offset); len(words) == 1 {
			return words[0], true
		}
	}

	return literalWord(""), false
}

// collectNestedScripts records the files that embedded code runs.
func (walk *walker) collectNestedScripts(embedding Embedding, parsed *Decomposition) {
	runs := slices.Clone(parsed.programs.runs)
	if embedding.AsCommand && !embedding.Remote {
		// scriptRuns already read the command that a wrapper or find runs.
		runs = slices.Clone(parsed.programs.nestedRuns)
	}

	if embedding.Remote {
		for index := range runs {
			runs[index].Remote = true
		}
	}

	walk.result.programs.addRuns(runs)
	walk.result.programs.nestedRuns = append(walk.result.programs.nestedRuns, runs...)
}
