package shelldecomp

import (
	"slices"
	"strings"
)

// inputPlaceholder is the default text that xargs, parallel, and find replace
// with a path.
const inputPlaceholder = "{}"

// commandWrapper is the argument syntax of a program that runs the command in
// its arguments.
type commandWrapper struct {
	valueOptions []string
	// directoryOptions set the working directory of the inner command.
	directoryOptions []string
	// replaceOptions set the placeholder for arguments from the input.
	replaceOptions []string
	// operandCount is the number of operands before the inner command.
	operandCount int
	// addsInput reports a program that adds arguments from its input.
	addsInput bool
}

// commandWrappers contains each program that runs another command. NAME=value
// settings can precede the inner command.
var commandWrappers = map[string]commandWrapper{
	sudoProgram: {
		valueOptions: []string{
			"-u",
			"-g",
			"-h",
			"-p",
			"-C",
			"-T",
			"-U",
			"-r",
			"-t",
			"-R",
			userOption,
			"--group",
		},
		directoryOptions: []string{"-D", "--chdir"},
		replaceOptions:   nil,
		operandCount:     0,
		addsInput:        false,
	},
	envProgram: {
		valueOptions:     []string{"-u", "--unset", "-P"},
		directoryOptions: []string{"-C", "--chdir"},
		replaceOptions:   nil,
		operandCount:     0,
		addsInput:        false,
	},
	"doas":       optionWrapper("-u", "-C"),
	"command":    optionWrapper(),
	"builtin":    optionWrapper(),
	"exec":       optionWrapper("-a"),
	"nohup":      optionWrapper(),
	"setsid":     optionWrapper(),
	"time":       optionWrapper("-o", "-f"),
	"nice":       optionWrapper("-n", "--adjustment"),
	"ionice":     optionWrapper("-c", "-n"),
	"stdbuf":     optionWrapper("-i", "-o", "-e"),
	"caffeinate": optionWrapper("-t", "-w"),
	"timeout":    timeoutWrapper,
	"gtimeout":   timeoutWrapper,
	"xargs": {
		valueOptions: []string{
			"-L",
			"-n",
			"-P",
			"-s",
			"-E",
			"-R",
			"-S",
			"-d",
			"-a",
			"--max-args",
			"--max-procs",
			"--max-lines",
			"--delimiter",
			"--arg-file",
		},
		directoryOptions: nil,
		replaceOptions:   []string{"-I", "-J"},
		operandCount:     0,
		addsInput:        true,
	},
	"parallel": {
		valueOptions:     []string{"-j", "--jobs", "-n", "-N", "-L", "--delay", "-S"},
		directoryOptions: nil,
		replaceOptions:   []string{"-I"},
		operandCount:     0,
		addsInput:        true,
	},
}

var timeoutWrapper = commandWrapper{
	valueOptions:     []string{"-s", "-k", "--signal", "--kill-after"},
	directoryOptions: nil,
	replaceOptions:   nil,
	operandCount:     1,
	addsInput:        false,
}

func optionWrapper(valueOptions ...string) commandWrapper {
	return commandWrapper{
		valueOptions:     valueOptions,
		directoryOptions: nil,
		replaceOptions:   nil,
		operandCount:     0,
		addsInput:        false,
	}
}

// unwrap returns the command that the wrapper runs.
func (wrapper commandWrapper) unwrap(call deleteCall) deleteCall {
	index := 0
	placeholder := inputPlaceholder

	for index < len(call.args) {
		word := call.args[index]
		if !strings.HasPrefix(word.value, "-") && !isAssignment(word.value) {
			break
		}

		index++

		if word.value == "--" {
			break
		}

		option, value, attached := wrapper.splitOption(word.value)
		if option == "" {
			continue
		}

		argument := literalWord(value)
		if !attached && index < len(call.args) {
			argument = call.args[index]
			index++
		}

		if slices.Contains(wrapper.directoryOptions, option) {
			call.scope = call.scope.enter(argument)
		}

		if slices.Contains(wrapper.replaceOptions, option) {
			placeholder = argument.value
		}
	}

	call.args = call.args[min(index+wrapper.operandCount, len(call.args)):]
	if !wrapper.addsInput {
		return call
	}

	return call.withInput(placeholder)
}

// splitOption returns an option that takes a value, and the value when the same
// word contains it. The option is empty when the word does not take a value.
//
//   - "--chdir=/a" returns "--chdir" and "/a".
//   - "-I%" returns "-I" and "%".
//   - "-0I" returns "-I", and the next word is the value.
func (wrapper commandWrapper) splitOption(word string) (string, string, bool) {
	options := slices.Concat(wrapper.valueOptions, wrapper.directoryOptions, wrapper.replaceOptions)

	name, value, attached := strings.Cut(word, "=")
	if slices.Contains(options, name) {
		return name, value, attached
	}

	if strings.HasPrefix(word, "--") {
		return "", "", false
	}

	for index := 1; index < len(word); index++ {
		option := "-" + word[index:index+1]
		if slices.Contains(options, option) {
			return option, word[index+1:], index+1 < len(word)
		}
	}

	return "", "", false
}

// withInput adds the arguments that xargs or parallel reads when it runs. They
// follow the command unless the command contains the placeholder.
func (call deleteCall) withInput(placeholder string) deleteCall {
	if placeholder == "" {
		placeholder = inputPlaceholder
	}

	input := literalWord(placeholder)
	input.unknown = true
	call.input = []DeleteTarget{call.target(input, false)}
	call.placeholder = placeholder

	used := slices.ContainsFunc(
		call.args,
		func(word shellWord) bool { return strings.Contains(word.value, placeholder) },
	)
	if !used {
		call.args = append(slices.Clone(call.args), literalWord(placeholder))
	}

	return call
}
