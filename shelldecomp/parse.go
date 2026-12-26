package shelldecomp

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"goodkind.io/gksyntax/treesitter"
)

// DefaultMaxDepth is the default recursion limit for parsing embedded code
// found inside a command (a -c body, a remote shell, a nested heredoc). It
// bounds the recursion so a self-referential nest cannot loop forever.
const DefaultMaxDepth = 5

// Decomposition is the parsed result of one shell command: the commands it
// runs, their read and write targets, the embedded code regions, and the cwd
// model used to resolve paths. It owns no live tree-sitter state, so it stays
// valid after Parse returns.
type Decomposition struct {
	source   []byte
	lang     Lang
	commands []Command
	assigns  []Assignment
	reads    []ReadTarget
	writes   []WriteTarget
	deletes  []DeleteTarget
	// nestedDeletes contains the deletes that come from embedded code.
	nestedDeletes []DeleteTarget
	programs      programFacts
	embedded      []EmbeddedRegion
	cwdSpans      []cwdSpan
	opaque        bool
}

// cwdSpan records the cwd in effect from a byte offset onward within a scope.
// EffectiveCwdAt finds the last span whose start is at or before a query
// offset. Spans are appended in source order as cd commands change the cwd.
type cwdSpan struct {
	startByte uint
	cwd       string
}

// walker carries the parse state threaded through the recursive tree walk: the
// source bytes, the remaining depth budget, the accumulating result, the
// optional resolver that reads an interpreter script off disk, and the visited
// set that stops a self-referential script from looping.
type walker struct {
	source      []byte
	homeDir     string
	depth       int
	result      *Decomposition
	resolver    FileResolver
	visited     *visitedSet
	nextScopeID int
	// substitution identifies the substitution that the walk is in, and
	// commandSubstitutions stores that ID for each recorded command.
	substitution         uint
	commandSubstitutions []uint
}

// Parse decomposes a shell command starting in baseCwd, using homeDir to
// expand a leading tilde. baseCwd is an absolute directory or "" when the
// starting directory is unknown. Unparseable input becomes a single Opaque
// decomposition; Parse never panics. Parse reads no files off disk; use
// ParseWithOptions with a FileResolver to analyze an interpreter's script file.
func Parse(command string, baseCwd string, homeDir string) *Decomposition {
	return parseShellOpts([]byte(command), baseCwd, homeDir, DefaultMaxDepth, nil, newVisitedSet())
}

// parseShellOpts is the depth-aware shell parser shared by Parse,
// ParseWithOptions, and the recursive embedded-code paths. depth is the
// remaining recursion budget; at zero it returns an Opaque decomposition
// without descending further. resolver, when non-nil, lets an interpreter
// script be read off disk; visited stops a self-referential script from
// looping. Both are threaded onto the walker so nested parses keep the seam.
func parseShellOpts(
	source []byte,
	baseCwd string,
	homeDir string,
	depth int,
	resolver FileResolver,
	visited *visitedSet,
) *Decomposition {
	return parseShellIn(source, newScope(baseCwd, homeDir, 0), depth, resolver, visited)
}

// parseShellIn parses shell text that starts in a scope.
func parseShellIn(
	source []byte,
	currentScope scope,
	depth int,
	resolver FileResolver,
	visited *visitedSet,
) *Decomposition {
	result := &Decomposition{
		source:        source,
		lang:          LangShell,
		commands:      nil,
		assigns:       nil,
		reads:         nil,
		writes:        nil,
		deletes:       nil,
		nestedDeletes: nil,
		programs:      programFacts{runs: nil, nestedRuns: nil, children: nil, unknownChild: false},
		embedded:      nil,
		cwdSpans:      nil,
		opaque:        false,
	}
	if depth <= 0 {
		return opaqueDecomposition(source, LangShell)
	}

	if len(strings.TrimSpace(string(source))) == 0 {
		return opaqueDecomposition(source, LangShell)
	}

	parser, ok := newShellParser()
	if !ok {
		return opaqueDecomposition(source, LangShell)
	}

	defer parser.Close()

	tree, heredocs := parseWithoutHeredocs(parser, source)
	if tree == nil {
		return opaqueDecomposition(source, LangShell)
	}

	defer tree.Close()

	root := tree.RootNode()
	if root == nil || root.HasError() && root.NamedChildCount() == 0 {
		return opaqueDecomposition(source, LangShell)
	}

	currentScope.changes = findVariableChanges(root, source)
	currentScope.script.inspect(root, source)
	result.recordCwd(0, currentScope.cwd)
	walk := &walker{
		source:      source,
		homeDir:     currentScope.homeDir,
		depth:       depth,
		result:      result,
		resolver:    resolver,
		visited:     visited,
		nextScopeID: 1,

		substitution:         noSubstitution,
		commandSubstitutions: nil,
	}
	walk.walkSequence(root, &currentScope)
	walk.attachHeredocs(root, heredocs)
	walk.walkHeredocSubstitutions(parser, root, heredocs)
	walk.walkHeredocBackticks(parser, root, heredocs)

	return result
}

// newShellParser returns a parser for the bash grammar, or false when the
// grammar is not available. The caller closes the parser.
func newShellParser() (*tree_sitter.Parser, bool) {
	grammar, ok := treesitter.GrammarForLanguage("bash")
	if !ok {
		return nil, false
	}

	parser := tree_sitter.NewParser()
	if err := parser.SetLanguage(grammar); err != nil {
		parser.Close()
		return nil, false
	}

	return parser, true
}

// opaqueDecomposition builds a decomposition that holds nothing but a single
// opaque marker for the whole input, used when the source cannot be parsed or
// the depth budget is exhausted.
func opaqueDecomposition(source []byte, lang Lang) *Decomposition {
	return &Decomposition{
		source:        source,
		lang:          lang,
		commands:      nil,
		assigns:       nil,
		reads:         nil,
		writes:        nil,
		deletes:       nil,
		nestedDeletes: nil,
		programs:      programFacts{runs: nil, nestedRuns: nil, children: nil, unknownChild: false},
		embedded:      nil,
		cwdSpans:      nil,
		opaque:        true,
	}
}

// recordCwd appends a cwd span at a byte offset, collapsing a repeat of the
// current cwd so EffectiveCwdAt sees one entry per real change.
func (decomposition *Decomposition) recordCwd(startByte uint, cwd string) {
	count := len(decomposition.cwdSpans)
	if count > 0 && decomposition.cwdSpans[count-1].cwd == cwd {
		return
	}

	decomposition.cwdSpans = append(decomposition.cwdSpans, cwdSpan{startByte: startByte, cwd: cwd})
}

// walkSequence walks a node that holds a run of commands sharing a scope:
// program, list, and subshell bodies. It descends into the structural wrappers
// and dispatches each command in source order. Each command outside a pipeline
// is its own first stage, so it reads from its path operands rather than stdin.
func (walk *walker) walkSequence(node *tree_sitter.Node, currentScope *scope) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil {
			continue
		}

		walk.walkNode(child, currentScope, true)
	}
}

// walkNode dispatches one node by kind. Structural sequence nodes recurse in
// the same scope; a subshell starts a child scope; a redirected_statement is
// handled as its body command plus its redirects; a command is classified.
func (walk *walker) walkNode(node *tree_sitter.Node, currentScope *scope, firstStage bool) {
	kind := nodeKind(node.Kind())
	if kind == kindPipeline {
		walk.walkPipeline(node, currentScope)
		return
	}

	if kind == kindSubshell {
		childScope := currentScope.child(walk.allocateScopeID())
		walk.walkSequence(node, &childScope)

		return
	}

	if isSubstitution(node) {
		walk.walkSubstitution(node, currentScope)
		return
	}

	if kind == kindRedirectedStatement {
		walk.walkRedirected(node, currentScope, firstStage)
		return
	}

	if kind == kindCommand {
		walk.walkCommand(node, currentScope, firstStage)
		return
	}

	if kind == kindVariableAssignment {
		walk.walkAssignment(node, currentScope)
		return
	}

	walk.walkSequence(node, currentScope)
}

// allocateScopeID returns a parse-local identifier for a child shell scope.
func (walk *walker) allocateScopeID() int {
	id := walk.nextScopeID
	walk.nextScopeID++

	return id
}

// walkPipeline walks the stages of a pipeline in the shared scope, marking
// every stage after the first as a non-first stage so a stdin-reading grep is
// recognized as having no path target.
func (walk *walker) walkPipeline(node *tree_sitter.Node, currentScope *scope) {
	stageIndex := 0

	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil || !child.IsNamed() {
			continue
		}

		firstStage := stageIndex == 0
		walk.walkNode(child, currentScope, firstStage)
		stageIndex++
	}
}

// walkRedirected handles a redirected_statement: it classifies the body command
// exactly as a bare command (its cwd effect, read targets, inline writes, and
// embedded code), then records the file redirects. attachHeredocs records
// heredoc bodies after the walk. The body collection must run here too,
// because a redirected reader (grep x f > out) or writer (tee f < in) carries
// its targets on the body command, not on the redirect.
func (walk *walker) walkRedirected(node *tree_sitter.Node, currentScope *scope, firstStage bool) {
	body := node.ChildByFieldName("body")
	if body == nil {
		walk.walkSequence(node, currentScope)
		return
	}

	// tree-sitter-bash attaches a trailing redirect to the whole preceding
	// chain, so `cd X && git Y 2>&1` parses as a redirected_statement whose body
	// is the && list (or a pipeline), not a bare command. Extracting a command
	// from that compound body yields an empty argv0 and drops the inner cd and
	// git, which erases the cwd model. Recurse into a list or pipeline body so its
	// inner commands, cd effects, and targets are classified, then bind the
	// redirects to the last command, which is what the redirect attaches to.
	//
	// Bash opens the redirects of a group ({ ...; }), a subshell, or a loop
	// before it runs the first command of the body. Those redirects resolve
	// against the scope that exists before the body changes it.
	var command Command
	kind := nodeKind(body.Kind())
	if kind != kindCommand && kind != kindList && kind != kindPipeline {
		command.Node = nodeFromTreeSitter(body, walk.source, LangShell)
		walk.walkRedirectSubstitutions(node, currentScope)
		walk.walkRedirects(node, command, currentScope)
		walk.walkNode(body, currentScope, firstStage)

		return
	}

	if kind == kindCommand {
		walk.walkSubstitutions(node, currentScope)
		argv0, args := extractCommand(body, walk.source, currentScope)
		command = walk.buildCommand(body, argv0, args, currentScope)

		if command.Kind == CommandKindNav {
			currentScope.applyNavigation(command)
			walk.recordCwd(body, currentScope)
		}

		walk.collectDeletes(node, currentScope)

		walk.collectReadTargets(command, args, currentScope, firstStage)
		walk.collectInlineWrites(command, args, currentScope)
		walk.dispatchEmbedded(body, command, args, currentScope)
	} else {
		before := len(walk.result.commands)
		walk.walkNode(body, currentScope, firstStage)
		// Bind the redirect to the last command this body actually added, not to
		// an unrelated earlier command from the outer walk. A body that adds no
		// command (only assignments, say) leaves command zero so the redirect
		// binds to nothing rather than mis-binding.
		if len(walk.result.commands) > before {
			command = walk.result.commands[len(walk.result.commands)-1]
		}

		walk.walkRedirectSubstitutions(node, currentScope)
	}

	walk.walkRedirects(node, command, currentScope)
}

// walkRedirectSubstitutions walks the substitutions in the redirects of a
// redirected_statement, without those in its body.
func (walk *walker) walkRedirectSubstitutions(node *tree_sitter.Node, currentScope *scope) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child != nil && node.FieldNameForChild(uint32(index)) == "redirect" {
			walk.walkSubstitutions(child, currentScope)
		}
	}
}

// walkRedirects records the file of each redirect of a redirected_statement.
func (walk *walker) walkRedirects(node *tree_sitter.Node, command Command, currentScope *scope) {
	for index := range node.ChildCount() {
		child := node.Child(index)
		if child == nil || node.FieldNameForChild(uint32(index)) != "redirect" {
			continue
		}

		walk.handleRedirect(child, command, currentScope)
	}
}

// handleRedirect records the file that one file_redirect child of a
// redirected_statement reads or writes.
func (walk *walker) handleRedirect(node *tree_sitter.Node, command Command, currentScope *scope) {
	if nodeKind(node.Kind()) != kindFileRedirect {
		return
	}

	walk.handleFileReadRedirect(node, command, currentScope)
	walk.handleFileRedirect(node, command, currentScope)
}

// heredocLangByArgv0 maps a heredoc-consuming command to the language of its
// body. A consumer absent from the map keeps the body opaque.
var heredocLangByArgv0 = map[string]Lang{
	"python":  LangPython,
	"python3": LangPython,
	"node":    LangJavaScript,
	"ruby":    LangRuby,
	"perl":    LangPerl,
}

// heredocLang returns the language of a heredoc body for its consuming command,
// or LangOpaque when the consumer does not interpret the body as code.
func heredocLang(argv0 string) Lang {
	if isShellInterpreter(argv0) {
		return LangShell
	}

	lang, found := heredocLangByArgv0[argv0]
	if !found {
		return LangOpaque
	}

	return lang
}
