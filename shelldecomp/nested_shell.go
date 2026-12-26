package shelldecomp

import (
	"slices"
	"strings"
)

// shellInterpreters are the programs that read POSIX, Bash, or Zsh text.
// Dispatch, heredoc bodies, and command kinds all use this list.
var shellInterpreters = []string{"bash", "sh", "zsh", "dash", "ksh", "mksh", "ash"}

const (
	zshInterpreter = "zsh"
	evalBuiltin    = "eval"
	// sshValueOptions are the ssh option letters that take a value.
	sshValueOptions = "BbcDEeFIiJLlmOoPpQRSWw"
)

// evalPrefixes are the shell builtins that can run eval as their operand.
var evalPrefixes = map[string]bool{"builtin": true, "command": true}

func isShellInterpreter(argv0 string) bool {
	return slices.Contains(shellInterpreters, argv0)
}

// shellEmbedding builds a region for words that a shell joins and then parses.
// The region is unresolved when a word depends on a runtime value.
func shellEmbedding(words []Word, newScope bool) []Embedding {
	if len(words) == 0 {
		return nil
	}

	parts := make([]string, 0, len(words))
	unresolved := false

	for _, word := range words {
		parts = append(parts, expandedText(word))
		unresolved = unresolved || !word.Resolvable
	}

	return []Embedding{
		{
			StartByte:  0,
			EndByte:    0,
			Text:       strings.Join(parts, " "),
			Lang:       LangShell,
			NewScope:   newScope,
			AsCommand:  false,
			Argv:       nil,
			Unresolved: unresolved,
			Remote:     false,
		},
	}
}

// remoteEmbedding marks code that does not run on the local filesystem.
func remoteEmbedding(embeddings []Embedding) []Embedding {
	for index := range embeddings {
		embeddings[index].Remote = true
	}

	return embeddings
}

// expandedText returns the text of a word after the outer shell processes it.
// Word.Value keeps the backslashes of an unquoted word, and the outer shell
// removes them. For example, ssh host a \; b sends "a ; b".
func expandedText(word Word) string {
	if !word.Resolvable || word.Value != word.Text || !strings.Contains(word.Value, `\`) {
		return word.Value
	}

	var text strings.Builder

	escaped := false

	for _, character := range word.Value {
		if character == '\\' && !escaped {
			escaped = true

			continue
		}

		escaped = false

		text.WriteRune(character)
	}

	return text.String()
}

// commandEmbedding builds a region for an argument list that runs without a
// shell. Each word keeps its source quotes and stays a single argument.
func commandEmbedding(words []Word, newScope bool) []Embedding {
	if len(words) == 0 {
		return nil
	}

	parts := make([]string, 0, len(words))
	for _, word := range words {
		parts = append(parts, sourceText(word))
	}

	return []Embedding{
		{
			StartByte:  0,
			EndByte:    0,
			Text:       strings.Join(parts, " "),
			Lang:       LangShell,
			NewScope:   newScope,
			AsCommand:  true,
			Argv:       nil,
			Unresolved: false,
			Remote:     false,
		},
	}
}

// sourceText returns the source of a word. The child parse does not know the
// outer assignments, and a known variable becomes its quoted value here.
func sourceText(word Word) string {
	variable := strings.HasPrefix(strings.TrimPrefix(word.Text, `"`), "$")
	if !word.Resolvable || !variable {
		return word.Text
	}

	return "'" + strings.ReplaceAll(word.Value, "'", `'\''`) + "'"
}

// dispatchShell extracts the command string of a shell interpreter.
//
//   - bash -c 'ls', bash -lc 'ls', and bash -c -l 'ls' return ls.
//   - bash -o pipefail -c 'ls' returns ls.
//   - bash script.sh returns an empty result.
//   - bash "$ARGS" returns an unresolved region, because ARGS can contain -c.
func dispatchShell(cmd Command, source []byte) []Embedding {
	_ = source

	script, readsString := shellCommandString(cmd.Argv0, cmd.Args)
	if script == nil || !readsString && script.Resolvable {
		return nil
	}

	return shellEmbedding([]Word{*script}, true)
}

// shellCommandString returns the first operand after a shell's options, and
// whether the c option makes that operand a command string. It also returns a
// word that depends on a runtime value, because that word can be an option. The
// word is nil when the shell does not have an operand.
func shellCommandString(argv0 string, args []Word) (*Word, bool) {
	readsString := false

	for index := 0; index < len(args); index++ {
		option := args[index].Value
		if !args[index].Resolvable || len(option) < 2 && option != "-" ||
			option[0] != '-' && option[0] != '+' {
			return &args[index], readsString
		}

		if option == "-" || option == "--" {
			if index+1 < len(args) {
				return &args[index+1], readsString
			}

			return nil, readsString
		}

		if strings.HasPrefix(option, "--") {
			if option == "--rcfile" || option == "--init-file" {
				index++
			}

			continue
		}

		letters, valueCount := shellOptionLetters(argv0, option[1:])
		readsString = readsString || option[0] == '-' && strings.Contains(letters, "c")
		index += valueCount
	}

	return nil, readsString
}

// shellOptionLetters returns the letters of one short option group and the
// number of following arguments that the group reads. Zsh also accepts an
// option name directly after the letter o, as in -opipefail.
func shellOptionLetters(argv0 string, group string) (string, int) {
	if argv0 != zshInterpreter {
		return group, strings.Count(group, "o") + strings.Count(group, "O")
	}

	letters, name, found := strings.Cut(group, "o")
	if found && name == "" {
		return letters, 1
	}

	return letters, 0
}

// dispatchEval extracts the text that eval runs in the current shell.
func dispatchEval(cmd Command, source []byte) []Embedding {
	_ = source

	words := cmd.Args
	if len(words) > 0 && words[0].Value == "--" {
		words = words[1:]
	}

	return shellEmbedding(words, false)
}

// dispatchSSH extracts the text that ssh sends to the remote shell. ssh joins
// every operand after the host with spaces. Options can precede or follow the
// host.
func dispatchSSH(cmd Command, source []byte) []Embedding {
	_ = source
	hostSeen := false

	for index := 0; index < len(cmd.Args); index++ {
		value := cmd.Args[index].Value
		isOption := cmd.Args[index].Resolvable && len(value) > 1 && value[0] == '-'

		switch {
		case isOption && value == "--":
			remote := index + 1
			if !hostSeen {
				remote++
			}

			return remoteEmbedding(shellEmbedding(cmd.Args[min(remote, len(cmd.Args)):], true))
		case isOption:
			// The rest of the group is the value unless the letter ends the group.
			if strings.IndexAny(value, sshValueOptions) == len(value)-1 {
				index++
			}
		case hostSeen:
			return remoteEmbedding(shellEmbedding(cmd.Args[index:], true))
		default:
			hostSeen = true
		}
	}

	return nil
}

// dispatchWrappedShell extracts a shell that another program starts. It covers
// each program that does not have an embedding of its own, without a list of
// wrapper programs.
//
//   - timeout 5 bash -c 'ls; pwd' returns the bash command.
//   - kubectl exec pod -- sh -c 'ls; pwd' returns the sh command.
//   - command eval 'ls; pwd' returns the eval command.
//   - ls bash returns an empty result.
func dispatchWrappedShell(cmd Command) []Embedding {
	for index, word := range cmd.Args {
		if !word.Resolvable {
			continue
		}

		if word.Value == evalBuiltin && evalPrefixes[cmd.Argv0] {
			return commandEmbedding(cmd.Args[index:], false)
		}

		name := baseName(word.Value)
		if !isShellInterpreter(name) {
			continue
		}

		script, readsString := shellCommandString(name, cmd.Args[index+1:])
		if script != nil && readsString {
			return commandEmbedding(cmd.Args[index:], true)
		}
	}

	return nil
}
