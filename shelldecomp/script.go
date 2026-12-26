package shelldecomp

import (
	"bytes"
	"path"
	"slices"
	"strings"
)

// ScriptStatus states whether the content of a script is known.
type ScriptStatus string

// Script statuses. Only ScriptRead has facts about the content.
const (
	ScriptRead       ScriptStatus = "read"
	ScriptMissing    ScriptStatus = "missing"
	ScriptUnreadable ScriptStatus = "unreadable"
	ScriptTooLarge   ScriptStatus = "too_large"
	// ScriptBinary reports a file that is not text, such as a compiled program.
	ScriptBinary ScriptStatus = "binary"
	// ScriptUnsupported reports a language without an analyzer for commands and
	// deletes.
	ScriptUnsupported ScriptStatus = "unsupported_language"
	// ScriptTooDeep reports a script below the nesting limit.
	ScriptTooDeep ScriptStatus = "too_deep"
	// ScriptSkipped reports a script after the count limit, or one that the
	// caller did not read in time.
	ScriptSkipped ScriptStatus = "skipped"
	// ScriptUnresolved reports a path that depends on a runtime value.
	ScriptUnresolved ScriptStatus = "unresolved"
	// ScriptRewritten reports a file that the same source also writes. The
	// content can change before the script runs.
	ScriptRewritten ScriptStatus = "rewritten"
	// ScriptRemote reports a file on another machine or in a container.
	ScriptRemote ScriptStatus = "remote"
)

// ScriptReader returns the content of a file, or a status that explains why the
// content is not available. The path is absolute.
type ScriptReader func(absPath string) ([]byte, ScriptStatus)

// Default limits of ReadScripts.
const (
	DefaultScriptDepth = 5
	DefaultScriptCount = 64
)

// ScriptOptions configures ReadScripts. A limit of zero selects the default.
type ScriptOptions struct {
	Home     string
	Read     ScriptReader
	MaxDepth int
	MaxCount int
}

// Script is one program file that a command runs, with the facts inside it.
type Script struct {
	ScriptRun

	Status ScriptStatus
	// Parent is the path of the script that runs this one. It is empty when the
	// submitted command runs it.
	Parent string
	// Depth is 1 for a script that the submitted command runs.
	Depth int
	// Content is the text that the facts come from. A later read of the file can
	// return different text.
	Content []byte
	// Parsed is nil unless Status is ScriptRead.
	Parsed *Decomposition
}

// ReadScripts reads the program files that a command runs, and the files that
// those scripts run. It does not run any command.
//
// The facts of each script stay separate from the command and from the other
// scripts. A script that runs itself, directly or through another script, has
// one entry. A nil reader returns an empty result.
//
//   - "bash a.sh" returns a.sh, and then each script that a.sh runs.
//   - "git status" returns an empty result.
func ReadScripts(command string, baseCwd string, options ScriptOptions) []Script {
	if options.Read == nil {
		return nil
	}

	if options.MaxDepth <= 0 {
		options.MaxDepth = DefaultScriptDepth
	}

	if options.MaxCount <= 0 {
		options.MaxCount = DefaultScriptCount
	}

	collector := scriptCollector{options: options, found: nil}
	collector.visit(Parse(command, baseCwd, options.Home), nil, "")

	return collector.found
}

type scriptCollector struct {
	options ScriptOptions
	found   []Script
}

// visit reads the scripts that one source runs. The ancestors are the paths of
// the scripts that led to this source.
func (collector *scriptCollector) visit(
	parsed *Decomposition,
	ancestors []string,
	interpreter string,
) {
	for _, run := range parsed.ScriptRuns() {
		if run.Interpreter == "" && !run.Direct {
			// The current shell runs a sourced file.
			run.Interpreter = interpreter
		}

		seen := slices.ContainsFunc(
			collector.found,
			func(script Script) bool { return script.same(run) },
		)
		if seen || run.Resolvable && slices.Contains(ancestors, run.Path) {
			continue
		}

		script := Script{
			ScriptRun: run,
			Status:    "",
			Parent:    "",
			Depth:     len(ancestors) + 1,
			Content:   nil,
			Parsed:    nil,
		}
		if len(ancestors) > 0 {
			script.Parent = ancestors[len(ancestors)-1]
		}

		script.Status = collector.status(script, parsed)
		if script.Status == "" {
			collector.read(&script)
		}

		if script.Module && !strings.Contains(script.Raw, "$") &&
			(script.Status == ScriptMissing || script.Status == ScriptUnresolved) {
			// The module is not a known file of the project.
			continue
		}

		collector.found = append(collector.found, script)
		if script.Parsed != nil {
			next := append(slices.Clone(ancestors), script.Path)
			collector.visit(script.Parsed, next, script.Interpreter)
		}
	}
}

// status returns the reason not to read a script, or an empty status.
func (collector *scriptCollector) status(script Script, parent *Decomposition) ScriptStatus {
	switch {
	case script.Remote:
		return ScriptRemote
	case !script.Resolvable:
		return ScriptUnresolved
	case parent.writesFile(script.Path):
		return ScriptRewritten
	case script.Depth > collector.options.MaxDepth:
		return ScriptTooDeep
	case len(collector.found) >= collector.options.MaxCount:
		return ScriptSkipped
	default:
		return ""
	}
}

// writesFile reports whether the source or its embedded code writes a file.
func (decomposition *Decomposition) writesFile(filePath string) bool {
	return slices.ContainsFunc(
		decomposition.writes,
		func(target WriteTarget) bool { return target.Resolvable && target.Path == filePath },
	) || slices.ContainsFunc(
		decomposition.embedded,
		func(region EmbeddedRegion) bool {
			return region.Parsed != nil && region.Parsed.writesFile(filePath)
		},
	)
}

// binaryPrefixLength is the length of the text that decides whether a file is
// binary.
const binaryPrefixLength = 8000

// read adds the content of a script and parses it.
func (collector *scriptCollector) read(script *Script) {
	content, status := collector.options.Read(script.Path)

	script.Status = status
	if status != ScriptRead {
		return
	}

	script.Content = content
	if bytes.IndexByte(content[:min(len(content), binaryPrefixLength)], 0) >= 0 {
		script.Status = ScriptBinary

		return
	}

	if script.Lang == LangUnknown {
		script.Lang, script.Interpreter = shebangLanguage(content)
	}

	home := collector.options.Home

	if script.Lang == LangShell {
		script.Parsed = parseShellScript(content, home, script.ScriptRun)

		return
	}

	if script.Lang != LangPython {
		script.Status = ScriptUnsupported

		return
	}

	script.Parsed = parseForeign(
		pythonArgv0,
		content,
		LangPython,
		DefaultMaxDepth,
		script.Args,
		script.Cwd,
		home,
		nil,
		newVisitedSet(),
		script.Path,
	)
}

// shebangLanguage reads the interpreter in the first line of a file. Without
// one, a shell runs the file.
//
//   - "#!/usr/bin/env python3" returns python3.
//   - "#!/bin/bash -e" returns bash.
//   - "#!/usr/bin/env -S uv run --script" returns Python.
func shebangLanguage(content []byte) (Lang, string) {
	line, _, _ := bytes.Cut(content, []byte("\n"))

	text, found := strings.CutPrefix(string(line), "#!")
	if !found {
		return LangShell, "sh"
	}

	fields := strings.Fields(text)
	if len(fields) > 0 && path.Base(fields[0]) == envProgram {
		fields = fields[1:]
		for len(fields) > 0 && (strings.HasPrefix(fields[0], "-") || isAssignment(fields[0])) {
			fields = fields[1:]
		}
	}

	if len(fields) == 0 {
		return LangOpaque, ""
	}

	name := path.Base(fields[0])
	if isShellInterpreter(name) {
		return LangShell, name
	}

	if name == "uv" && slices.Contains(fields, "run") {
		return LangPython, pythonArgv0
	}

	if options, known := lookupInterpreter(name); known {
		return options.lang, name
	}

	return LangOpaque, name
}

// Commands returns the commands that a script runs.
//
// The result includes the
// commands in embedded shell text and the child commands of a Python program.
// It does not include the commands of the scripts that it runs.
//
//   - A shell script with "bash -c 'ls'" returns bash and ls.
//   - A Python script with subprocess.run(["ls"]) returns ls.
func (script Script) Commands() []Command {
	return script.Parsed.allCommands()
}

func (decomposition *Decomposition) allCommands() []Command {
	if decomposition == nil {
		return nil
	}

	commands := slices.Clone(decomposition.commands)
	for _, region := range decomposition.embedded {
		commands = append(commands, region.Parsed.allCommands()...)
	}

	for _, child := range decomposition.programs.children {
		commands = append(commands, child.allCommands()...)
	}

	return commands
}

// Constructs returns the constructs in a shell script.
//
// It uses only the parser
// of the shell that runs the script, because a script for one shell can have
// syntax that another shell rejects. Other languages return an empty result.
//
//   - A script with a loop returns loop, and the constructs inside the loop.
//   - A script with a syntax error returns uncertain.
func (script Script) Constructs() []Construct {
	if script.Status != ScriptRead || script.Lang != LangShell {
		return nil
	}

	readers := shellReaders[:1]
	if script.Interpreter == zshInterpreter {
		readers = shellReaders[1:]
	}

	return constructsWith(string(script.Content), DefaultMaxDepth, readers)
}

// HasUnknownCommand reports a command that depends on a runtime value, or shell
// text that the parsers do not understand.
//
// Such a command can do more than the other facts of the script show.
//
//   - eval "$X" and subprocess.run(command) return true.
//   - A script that is not read returns false. Its Status gives the reason.
func (script Script) HasUnknownCommand() bool {
	if script.Parsed == nil {
		return false
	}

	return script.Parsed.hasUnknownChild() || slices.ContainsFunc(
		script.Constructs(),
		func(construct Construct) bool {
			return construct.Kind == ConstructUnresolved || construct.Kind == ConstructUncertain
		},
	)
}

func (decomposition *Decomposition) hasUnknownChild() bool {
	return decomposition != nil && (decomposition.programs.unknownChild || slices.ContainsFunc(
		decomposition.embedded,
		func(region EmbeddedRegion) bool { return region.Parsed.hasUnknownChild() },
	))
}
