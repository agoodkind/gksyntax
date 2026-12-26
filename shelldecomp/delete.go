package shelldecomp

import (
	"path"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// allDescendants is the pattern of a command that selects entries at any depth.
const allDescendants = "**"

// DeleteTarget is a filesystem entry that a command deletes. Path is an
// absolute path when Resolvable is true, and Unresolvable otherwise.
//
// Pattern is empty when the command deletes Path itself. Otherwise the command
// deletes the entries inside Path that match Pattern, which uses [path.Match]
// syntax. A leading "**/" matches at any depth.
type DeleteTarget struct {
	Path       string
	Pattern    string
	Resolvable bool
	// Recursive reports that the command also deletes the contents of a folder.
	Recursive bool
	// FollowsLink reports a trailing slash. If Path is a symbolic link, the
	// command deletes from the folder that the link points to.
	FollowsLink bool
	// Remote reports a command that runs on another machine or in a container.
	// Path is not a path of the local filesystem.
	Remote bool
	Argv0  string
	Cwd    string
	Raw    string
}

// DeleteTargets returns the entries that the commands delete, including the
// commands in embedded shell and Python code.
//
// A path that depends on a runtime value has Resolvable false. The result does
// not say whether an entry exists.
//
//   - "cd /a && rm -rf b" returns the path /a/b.
//   - "rm -rf /a/*" returns the path /a and the pattern "*".
//   - "find /a -name '*.o' -delete" returns /a and the pattern "**/*.o".
//   - "rm -rf \"$X/\"" returns a target that is not resolvable.
func (decomposition *Decomposition) DeleteTargets() []DeleteTarget {
	return decomposition.deletes
}

// addDeletes records each target once.
func (decomposition *Decomposition) addDeletes(targets []DeleteTarget) {
	for _, target := range targets {
		if !slices.Contains(decomposition.deletes, target) {
			decomposition.deletes = append(decomposition.deletes, target)
		}
	}
}

// deleteCall is one command after its wrappers, with the facts that decide how
// its operands become targets.
type deleteCall struct {
	// program is the first word of the command.
	program shellWord
	argv0   string
	args    []shellWord
	scope   *scope
	// input contains the paths that find or xargs adds to the command. The
	// placeholder marks where the command uses them.
	input       []DeleteTarget
	placeholder string
}

// deleteExtractors maps each program that deletes files to a function that
// reads its arguments. init fills the map, because find runs other commands and
// its function reads this map.
var deleteExtractors map[string]func(deleteCall) []DeleteTarget

func init() {
	deleteExtractors = map[string]func(deleteCall) []DeleteTarget{
		"rm":       removeTargets,
		"rmdir":    removeTargets,
		"unlink":   removeTargets,
		"find":     findTargets,
		gitProgram: gitTargets,
		"rsync":    rsyncTargets,
	}
}

// collectDeletes records the entries that one command deletes. The node is a
// command, or a command with redirections.
func (walk *walker) collectDeletes(node *tree_sitter.Node, currentScope *scope) {
	words := shellWords(node.Utf8Text(walk.source), currentScope, node.StartByte())
	if body := node.ChildByFieldName("body"); words == nil && body != nil {
		// The node does not contain the body of a heredoc, and the text can be
		// incomplete without it.
		words = shellWords(body.Utf8Text(walk.source), currentScope, body.StartByte())
	}

	walk.collectScripts(node, words, currentScope)
	walk.result.addDeletes(
		deleteTargets(deleteCall{
			program:     literalWord(""),
			argv0:       "",
			args:        words,
			scope:       currentScope,
			input:       nil,
			placeholder: "",
		}),
	)
}

// collectNestedDeletes records the entries that embedded code deletes. Shell
// text with an unknown variable is parsed here, because its other words can
// still show a delete. The region itself stays unresolved.
func (walk *walker) collectNestedDeletes(
	embedding Embedding,
	parsed *Decomposition,
	currentScope *scope,
) {
	if parsed == nil && embedding.Unresolved && embedding.Lang == LangShell && walk.depth > 1 {
		embedding.Text = strings.TrimSuffix(strings.TrimPrefix(embedding.Text, `"`), `"`)
		parsed = walk.parseShellEmbedding(embedding, currentScope)
	}

	if parsed == nil {
		return
	}

	walk.collectNestedScripts(embedding, parsed)

	targets := slices.Clone(parsed.deletes)
	if embedding.AsCommand && !embedding.Remote {
		// deleteTargets already read the command that a wrapper or find runs.
		targets = slices.Clone(parsed.nestedDeletes)
	}

	if embedding.Remote {
		for index := range targets {
			targets[index] = remoteTarget(targets[index])
		}
	}

	walk.result.addDeletes(targets)
	walk.result.nestedDeletes = append(walk.result.nestedDeletes, targets...)
}

// remoteTarget marks a target on another machine. A relative or tilde path
// depends on a directory of that machine, which is unknown here.
func remoteTarget(target DeleteTarget) DeleteTarget {
	target.Remote = true
	if !strings.HasPrefix(strings.TrimLeft(target.Raw, `"'`), "/") {
		target.Path = Unresolvable
		target.Pattern = ""
		target.Resolvable = false
	}

	return target
}

// deleteTargets removes the wrappers from a command and reads the targets of
// the program that remains.
func deleteTargets(call deleteCall) []DeleteTarget {
	call, known := call.unwrapped()

	extract, found := deleteExtractors[call.argv0]
	if !known || !found {
		return nil
	}

	return extract(call)
}

// unwrapped returns the command that remains after its wrappers. It reports
// false when the program depends on a runtime value.
func (call deleteCall) unwrapped() (deleteCall, bool) {
	for len(call.args) > 0 {
		call.program = call.args[0]
		if call.program.unknown {
			return call, false
		}

		call.argv0 = baseName(call.program.value)
		call.args = call.args[1:]

		wrapper, wrapped := commandWrappers[call.argv0]
		if !wrapped {
			break
		}

		call = wrapper.unwrap(call)
	}

	return call, true
}

// target resolves one word into a delete target.
func (call deleteCall) target(word shellWord, recursive bool) DeleteTarget {
	target := DeleteTarget{
		Path:        Unresolvable,
		Pattern:     "",
		Resolvable:  false,
		Recursive:   recursive,
		FollowsLink: false,
		Remote:      false,
		Argv0:       call.argv0,
		Cwd:         call.scope.cwd,
		Raw:         word.raw,
	}
	if word.unknown {
		return target
	}

	base, pattern := word.splitPattern()

	resolved := call.scope.resolvePath(base)
	// A glob such as a*/.. selects the parent of each match.
	climbs := slices.Contains(strings.Split(pattern, "/"), "..")
	if resolved == Unresolvable || !path.IsAbs(resolved) || climbs {
		return target
	}

	target.Path = resolved
	target.Pattern = pattern
	target.Resolvable = true
	target.FollowsLink = strings.HasSuffix(word.value, "/") || pattern != ""

	return target
}

// contents changes a target from an entry to the entries inside it.
func (target DeleteTarget) contents(pattern string) DeleteTarget {
	if target.Resolvable && target.Pattern == "" {
		target.Pattern = pattern
		target.FollowsLink = true
	}

	return target
}

// operandTargets resolves operands, and replaces the placeholder of find or
// xargs with the paths that those programs supply.
func (call deleteCall) operandTargets(operands []shellWord, recursive bool) []DeleteTarget {
	targets := make([]DeleteTarget, 0, len(operands))

	for _, word := range operands {
		switch {
		case word.value == "" && !word.unknown:
			continue
		case call.placeholder != "" && word.value == call.placeholder:
			for _, input := range call.input {
				input.Recursive = recursive
				input.Argv0 = call.argv0
				targets = append(targets, input)
			}
		case call.placeholder != "" && strings.Contains(word.value, call.placeholder):
			word.unknown = true
			targets = append(targets, call.target(word, recursive))
		default:
			targets = append(targets, call.target(word, recursive))
		}
	}

	return targets
}

// removeTargets reads rm, rmdir, and unlink. Every operand is a target.
func removeTargets(call deleteCall) []DeleteTarget {
	parsed := parseOptions(call.args, nil)
	recursive := parsed.has("-r", "-R", "--recursive")

	return call.operandTargets(parsed.operands, recursive)
}

// startsFindExpression reports the first word after the starting folders.
func startsFindExpression(word shellWord) bool {
	return strings.HasPrefix(word.value, "-") || word.value == "(" || word.value == "!"
}

// findLeadingOptions are the find options that precede the starting folders.
var findLeadingOptions = []string{"-H", "-L", "-P", "-E", "-X", "-d", "-s", "-x"}

// findTargets reads -delete and each command that find runs.
func findTargets(call deleteCall) []DeleteTarget {
	args := call.args
	for len(args) > 0 && slices.Contains(findLeadingOptions, args[0].value) {
		args = args[1:]
	}

	split := slices.IndexFunc(args, startsFindExpression)
	if split < 0 {
		return nil
	}

	folders, expression := args[:split], args[split:]
	if len(folders) == 0 {
		folders = []shellWord{literalWord(".")}
	}

	pattern := findPattern(expression)

	matches := make([]DeleteTarget, 0, len(folders))
	for _, folder := range folders {
		match := call.target(folder, true)
		if pattern != "" {
			match = match.contents(pattern)
		}

		matches = append(matches, match)
	}

	var targets []DeleteTarget

	for index := 0; index < len(expression); index++ {
		word := expression[index].value
		if word == "-delete" {
			targets = append(targets, matches...)
		}

		if !findExecActions[word] {
			continue
		}

		end := findActionEnd(expression, index)
		targets = append(
			targets,
			deleteTargets(deleteCall{
				program:     literalWord(""),
				argv0:       "",
				args:        expression[index+1 : end],
				scope:       call.scope,
				input:       matches,
				placeholder: "{}",
			})...,
		)
		index = end
	}

	return targets
}

// findActionEnd returns the position of the terminator of a find action.
func findActionEnd(expression []shellWord, action int) int {
	end := action + 1
	for end < len(expression) && expression[end].value != ";" && expression[end].value != "+" {
		end++
	}

	return end
}

// findPassiveTokens are the parts of a find expression that do not select
// entries. The value is the number of arguments that follow the token.
var findPassiveTokens = map[string]int{
	"-delete":   0,
	"-depth":    0,
	"-print":    0,
	"-print0":   0,
	"-ls":       0,
	"-xdev":     0,
	"-mount":    0,
	"-maxdepth": 1,
}

// findAlternativeTokens can select entries that a name test excludes.
var findAlternativeTokens = []string{"-o", "-or", "!", "-not", ","}

// findPattern returns the entries that a find expression selects. It is empty
// when the expression selects everything, including the starting folder. A
// single name test returns that name. Other tests return allDescendants, which
// can include more entries than find deletes.
func findPattern(expression []shellWord) string {
	names := make([]string, 0, 1)
	selects := false

	for index := 0; index < len(expression); index++ {
		word := expression[index].value

		count, passive := findPassiveTokens[word]
		switch {
		case passive:
			index += count
		case findExecActions[word]:
			index = findActionEnd(expression, index)
		case slices.Contains(findAlternativeTokens, word):
			return allDescendants
		case word == "-name" && index+1 < len(expression) && !expression[index+1].unknown:
			index++
			names = append(names, expression[index].value)
		default:
			selects = true
		}
	}

	if len(names) == 1 {
		return allDescendants + "/" + names[0]
	}

	if selects || len(names) > 1 {
		return allDescendants
	}

	return ""
}

// gitValueOptions are the git options before the subcommand that take a value.
var gitValueOptions = []string{
	"-C",
	"-c",
	"--git-dir",
	"--work-tree",
	"--namespace",
	"--exec-path",
	"--config-env",
}

// gitTargets reads git clean and git worktree remove.
func gitTargets(call deleteCall) []DeleteTarget {
	index := 0
	for index < len(call.args) && strings.HasPrefix(call.args[index].value, "-") {
		option := call.args[index].value
		index++

		if !slices.Contains(gitValueOptions, option) || index >= len(call.args) {
			continue
		}

		if option == "-C" {
			call.scope = call.scope.enter(call.args[index])
		}

		index++
	}

	rest := call.args[index:]

	if len(rest) > 0 && rest[0].value == "clean" {
		call.argv0 = "git clean"

		return gitCleanTargets(call, rest[1:])
	}

	if len(rest) > 1 && rest[0].value == "worktree" && rest[1].value == "remove" {
		call.argv0 = "git worktree remove"

		return call.operandTargets(parseOptions(rest[2:], nil).operands, true)
	}

	return nil
}

// gitCleanTargets reads git clean, which deletes untracked entries inside the
// working directory or the listed folders.
func gitCleanTargets(call deleteCall, args []shellWord) []DeleteTarget {
	parsed := parseOptions(args, []string{"-e", excludeOption})
	if parsed.has("-n", "--dry-run") || !parsed.has("-f", "--force", "-i", "--interactive") {
		return nil
	}

	folders := parsed.operands
	if len(folders) == 0 {
		folders = []shellWord{literalWord(".")}
	}

	targets := call.operandTargets(folders, parsed.has("-d"))
	for index := range targets {
		targets[index] = targets[index].contents(allDescendants)
	}

	return targets
}

// rsyncValueOptions are the rsync options that take a separate value.
var rsyncValueOptions = []string{
	"-e",
	"--rsh",
	"-f",
	"--filter",
	excludeOption,
	"--include",
	"--exclude-from",
	"--include-from",
	"--files-from",
	"--rsync-path",
	"--log-file",
	"--backup-dir",
	"-T",
	"--temp-dir",
	"-B",
	"--block-size",
	"--bwlimit",
	"--timeout",
	"--port",
	"--password-file",
	"--out-format",
	"--chmod",
	"--chown",
	"--compare-dest",
	"--copy-dest",
	"--link-dest",
	"--max-size",
	"--min-size",
	"--max-delete",
	"-M",
	"--remote-option",
	"--suffix",
	"--partial-dir",
}

// rsyncTargets reads the destination of rsync --delete, which deletes entries
// that the source does not contain.
func rsyncTargets(call deleteCall) []DeleteTarget {
	parsed := parseOptions(call.args, rsyncValueOptions)

	deletes := parsed.has("--del") || slices.ContainsFunc(
		parsed.options,
		func(option string) bool {
			return strings.HasPrefix(option, "--delete") && option != "--delete-missing-args"
		},
	)
	if !deletes || parsed.has("-n", "--dry-run") || len(parsed.operands) < 2 {
		return nil
	}

	destination := parsed.operands[len(parsed.operands)-1]
	host, remotePath, remote := strings.Cut(destination.value, ":")
	remote = remote && !strings.Contains(host, "/")

	if remote {
		remotePath = strings.TrimPrefix(remotePath, ":")
		unknown := destination.unknown
		destination = literalWord(remotePath)
		destination.unknown = unknown
	}

	target := call.target(destination, true).contents(allDescendants)
	if remote {
		target = remoteTarget(target)
	}

	return []DeleteTarget{target}
}

// parsedOptions separates the options of a command from its operands.
type parsedOptions struct {
	options  []string
	operands []shellWord
}

// parseOptions reads options before and between operands. An unknown word stays
// an operand, because it can expand to a path.
func parseOptions(args []shellWord, valueOptions []string) parsedOptions {
	var parsed parsedOptions

	for index := 0; index < len(args); index++ {
		word := args[index]
		if word.value == "--" && !word.unknown {
			parsed.operands = append(parsed.operands, args[index+1:]...)

			break
		}

		if word.unknown || len(word.value) < 2 || word.value[0] != '-' {
			parsed.operands = append(parsed.operands, word)

			continue
		}

		name, _, _ := strings.Cut(word.value, "=")
		parsed.options = append(parsed.options, name)

		if slices.Contains(valueOptions, word.value) {
			index++
		}
	}

	return parsed
}

// has reports whether an option occurs, alone or in a group such as -rf.
func (parsed parsedOptions) has(names ...string) bool {
	for _, option := range parsed.options {
		for _, name := range names {
			grouped := !strings.HasPrefix(name, "--") && !strings.HasPrefix(option, "--") &&
				strings.Contains(option, name[1:])
			if option == name || grouped {
				return true
			}
		}
	}

	return false
}
