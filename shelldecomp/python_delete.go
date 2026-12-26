package shelldecomp

import (
	"path"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// pythonDeleteFunctions maps each library function that deletes a path to
// whether it also deletes the contents of a folder.
var pythonDeleteFunctions = map[string]bool{
	"shutil.rmtree": true,
	"os.remove":     false,
	"os.unlink":     false,
	"os.rmdir":      false,
	"os.removedirs": false,
}

// pythonDeleteMethods are the pathlib.Path methods that delete the path.
var pythonDeleteMethods = map[string]bool{"unlink": true, "rmdir": true}

const (
	pythonChdir       = "os.chdir"
	pythonPathJoin    = "os.path.join"
	pythonExpandUser  = "os.path.expanduser"
	pythonHomeSuffix  = "Path.home"
	unknownShellValue = `"$unknown"`
)

// buildDeleteFacts records the facts that decide whether a delete path is
// certain: the import names, the variables with several values, and a change of
// the working directory.
func (collector *pythonCollector) buildDeleteFacts(root *tree_sitter.Node) {
	collector.addImports(root)

	var binders []*tree_sitter.Node
	collectKinds(
		root,
		map[string]bool{
			nodeAssignment:         true,
			"augmented_assignment": true,
			nodeForStatement:       true,
			"for_in_clause":        true,
		},
		&binders,
	)

	for _, binder := range binders {
		collector.countAssigned(binder.ChildByFieldName("left"))
	}

	var parameters []*tree_sitter.Node
	collectKinds(root, map[string]bool{"parameters": true, "lambda_parameters": true}, &parameters)

	for _, parameter := range parameters {
		collector.countAssigned(parameter)
	}

	var calls []*tree_sitter.Node
	collectKinds(root, map[string]bool{nodeCall: true}, &calls)

	for _, call := range calls {
		if collector.qualifiedName(call.ChildByFieldName("function")) == pythonChdir {
			collector.changesDirectory = true
		}
	}
}

// countAssigned counts each name that a binder sets.
func (collector *pythonCollector) countAssigned(node *tree_sitter.Node) {
	if node == nil {
		return
	}

	if node.Kind() == nodeIdentifier {
		collector.assigned[node.Utf8Text(collector.in.Source)]++
	}

	for index := range node.NamedChildCount() {
		collector.countAssigned(node.NamedChild(index))
	}
}

// addImports records the full name behind each imported name.
//
//   - "import shutil as s" records s as shutil.
//   - "from os import remove" records remove as os.remove.
func (collector *pythonCollector) addImports(root *tree_sitter.Node) {
	var statements []*tree_sitter.Node
	collectKinds(
		root,
		map[string]bool{"import_statement": true, "import_from_statement": true},
		&statements,
	)

	for _, statement := range statements {
		prefix := ""

		module := statement.ChildByFieldName("module_name")
		if module != nil {
			prefix = module.Utf8Text(collector.in.Source) + "."
		}

		for index := range statement.NamedChildCount() {
			imported := statement.NamedChild(index)
			if imported == nil || module != nil && imported.StartByte() == module.StartByte() {
				continue
			}

			collector.addImport(prefix, imported)
		}
	}
}

func (collector *pythonCollector) addImport(prefix string, imported *tree_sitter.Node) {
	name := imported.Utf8Text(collector.in.Source)
	alias := name

	if imported.Kind() == "aliased_import" {
		nameNode := imported.ChildByFieldName("name")
		aliasNode := imported.ChildByFieldName("alias")

		if nameNode == nil || aliasNode == nil {
			return
		}

		name = nameNode.Utf8Text(collector.in.Source)
		alias = aliasNode.Utf8Text(collector.in.Source)
	}

	collector.imports[alias] = prefix + name
}

// qualifiedName returns the full name of a function, such as shutil.rmtree. It
// returns an empty string for any other expression.
func (collector *pythonCollector) qualifiedName(function *tree_sitter.Node) string {
	if function == nil || function.Kind() != nodeIdentifier && function.Kind() != nodeAttribute {
		return ""
	}

	name := function.Utf8Text(collector.in.Source)

	first, rest, dotted := strings.Cut(name, ".")
	if full, found := collector.imports[first]; found {
		first = full
	}

	if !dotted {
		return first
	}

	return first + "." + rest
}

// classifyDelete records the path that a call deletes.
func (collector *pythonCollector) classifyDelete(call *tree_sitter.Node) {
	function := call.ChildByFieldName("function")
	arguments := call.ChildByFieldName("arguments")

	if function == nil || arguments == nil || collector.in.ReportDelete == nil {
		return
	}

	if recursive, found := pythonDeleteFunctions[collector.qualifiedName(function)]; found {
		pathNode := positionalArg(arguments, 0)
		if pathNode == nil {
			pathNode = keywordValue(arguments, "path", collector.in.Source)
		}

		if pathNode != nil {
			collector.reportDelete(pathNode, recursive)
		}

		return
	}

	attribute := function.ChildByFieldName("attribute")
	if attribute != nil && pythonDeleteMethods[attribute.Utf8Text(collector.in.Source)] {
		collector.reportDelete(function.ChildByFieldName("object"), false)
	}
}

func (collector *pythonCollector) reportDelete(node *tree_sitter.Node, recursive bool) {
	if node == nil {
		return
	}

	target := DeleteTarget{
		Path:        Unresolvable,
		Pattern:     "",
		Resolvable:  false,
		Recursive:   recursive,
		FollowsLink: false,
		Remote:      false,
		Argv0:       pythonArgv0,
		Cwd:         collector.in.Cwd,
		Raw:         node.Utf8Text(collector.in.Source),
	}

	if resolved, found := collector.deletePath(node); found {
		target.Path = resolved
		target.Resolvable = true
		collector.in.ReportDelete(target)

		return
	}

	folders := collector.enumeratedFolders(node)
	for _, folder := range folders {
		target.Path = folder
		target.Pattern = allDescendants
		target.Resolvable = true
		target.FollowsLink = true
		collector.in.ReportDelete(target)
	}

	if len(folders) == 0 {
		collector.in.ReportDelete(target)
	}
}

// deletePath resolves an expression with one certain value. It covers literals,
// sys.argv entries, variables with one value, Path objects, path joins, and the
// home folder.
func (collector *pythonCollector) deletePath(node *tree_sitter.Node) (string, bool) {
	text, found := collector.pathText(node, 0)
	if !found || text == "" {
		return "", false
	}

	directory := collector.in.Cwd
	if collector.changesDirectory {
		directory = Unresolvable
	}

	start := newScope(directory, collector.in.Home, 0)
	resolved := start.resolvePath(text)

	return resolved, resolved != Unresolvable && path.IsAbs(resolved)
}

// maximumPathNesting limits the nested expressions that pathText reads.
const maximumPathNesting = 16

func (collector *pythonCollector) pathText(node *tree_sitter.Node, nesting int) (string, bool) {
	if node == nil || nesting > maximumPathNesting {
		return "", false
	}

	if value, ok := stringLiteralValue(node, collector.in.Source); ok {
		return value, !strings.Contains(value, `\`)
	}

	read, found := pythonPathReaders[node.Kind()]
	if !found {
		return "", false
	}

	return read(collector, node, nesting+1)
}

// pythonPathReaders maps each expression kind that can have a certain path to
// the function that reads it. init fills the map, because the functions read
// nested expressions through this map.
var pythonPathReaders map[string]pythonPathReader

type pythonPathReader func(*pythonCollector, *tree_sitter.Node, int) (string, bool)

func init() {
	pythonPathReaders = map[string]pythonPathReader{
		nodeIdentifier:             (*pythonCollector).variableText,
		nodeSubscript:              (*pythonCollector).argumentText,
		nodeCall:                   (*pythonCollector).callText,
		nodeAttribute:              (*pythonCollector).parentText,
		"binary_operator":          (*pythonCollector).dividedText,
		"parenthesized_expression": (*pythonCollector).parenthesizedText,
	}
}

// variableText reads a variable that the program sets once.
func (collector *pythonCollector) variableText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	name := node.Utf8Text(collector.in.Source)
	if name == pythonOwnPath && collector.in.ScriptPath != "" {
		return collector.in.ScriptPath, true
	}

	bound, found := collector.pathVars[name]
	if collector.in.ScriptPath != "" {
		bound, found = collector.bindings[name]
	}

	if !found || collector.assigned[name] != 1 {
		return "", false
	}

	return collector.pathText(bound, nesting)
}

// argumentText reads one entry of sys.argv.
func (collector *pythonCollector) argumentText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	if text, found := collector.ancestorText(node, nesting); found {
		return text, true
	}

	paths := collector.resolvePathArg(node)
	if len(paths) != 1 {
		return "", false
	}

	return paths[0], true
}

// dividedText reads a path that the / operator joins.
func (collector *pythonCollector) dividedText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	operator := node.ChildByFieldName("operator")
	if operator == nil || operator.Kind() != "/" {
		return "", false
	}

	return collector.joinedText(
		[]*tree_sitter.Node{node.ChildByFieldName("left"), node.ChildByFieldName("right")},
		nesting,
	)
}

func (collector *pythonCollector) parenthesizedText(
	node *tree_sitter.Node,
	nesting int,
) (string, bool) {
	return collector.pathText(node.NamedChild(0), nesting)
}

func (collector *pythonCollector) callText(call *tree_sitter.Node, nesting int) (string, bool) {
	function := call.ChildByFieldName("function")
	arguments := positionalArgs(call.ChildByFieldName("arguments"))

	name := collector.qualifiedName(function)
	if strings.HasSuffix(name, pythonHomeSuffix) {
		return collector.in.Home, collector.in.Home != ""
	}

	joins := name == pythonPathJoin || name == "str" || name == pythonExpandUser ||
		function != nil && isPathConstructor(function, collector.in.Source)
	if !joins {
		return collector.samePathText(call, nesting)
	}

	return collector.joinedText(arguments, nesting)
}

// joinedText joins path parts. An absolute part replaces the parts before it.
func (collector *pythonCollector) joinedText(
	parts []*tree_sitter.Node,
	nesting int,
) (string, bool) {
	joined := ""

	for _, part := range parts {
		text, found := collector.pathText(part, nesting+1)
		if !found {
			return "", false
		}

		if path.IsAbs(text) {
			joined = text
		} else {
			joined = path.Join(joined, text)
		}
	}

	return joined, joined != ""
}

// enumeratedFolders returns the folder of a loop variable that lists its
// entries, such as p in "for p in Path('/a').glob('*')". A joined path with an
// unknown first part does not have a known folder.
func (collector *pythonCollector) enumeratedFolders(node *tree_sitter.Node) []string {
	if collector.changesDirectory {
		return nil
	}

	if node.Kind() == nodeIdentifier &&
		collector.assigned[node.Utf8Text(collector.in.Source)] == 1 {
		return absolutePaths(collector.taintDirs(node))
	}

	if node.Kind() != nodeCall ||
		collector.qualifiedName(node.ChildByFieldName("function")) != pythonPathJoin {
		return nil
	}

	arguments := positionalArgs(node.ChildByFieldName("arguments"))
	if len(arguments) != 2 || len(collector.taintDirs(arguments[1])) == 0 {
		return nil
	}

	if folder, found := collector.deletePath(arguments[0]); found {
		return []string{folder}
	}

	return absolutePaths(collector.taintDirs(arguments[0]))
}

func absolutePaths(paths []string) []string {
	absolute := make([]string, 0, len(paths))
	for _, candidate := range paths {
		if path.IsAbs(candidate) {
			absolute = append(absolute, candidate)
		}
	}

	return absolute
}

// commandDeletes parses a child command that contains a value the reads and
// writes analysis does not accept, and records only its deletes.
func (collector *pythonCollector) commandDeletes(commandLine string, arguments *tree_sitter.Node) {
	if collector.in.Depth <= 1 || collector.in.ReportDelete == nil {
		return
	}

	if commandLine == "" {
		collector.in.ReportChild(nil)

		return
	}

	directory := collector.in.Cwd
	if collector.changesDirectory {
		directory = Unresolvable
	}

	if node := keywordValue(arguments, "cwd", collector.in.Source); node != nil {
		resolved, found := collector.deletePath(node)
		if !found {
			resolved = Unresolvable
		}

		directory = resolved
	}

	child := parseShellOpts(
		[]byte(commandLine),
		directory,
		collector.in.Home,
		collector.in.Depth-1,
		collector.in.Resolver,
		collector.in.Visited,
	)
	collector.in.ReportChild(child)

	for _, target := range child.deletes {
		collector.in.ReportDelete(target)
	}
}

// subprocessLine returns the command line of a subprocess call. A quoted
// variable replaces each argument without a certain value.
func (collector *pythonCollector) subprocessLine(arguments *tree_sitter.Node) string {
	if commandLine := firstStringArg(arguments, collector.in.Source); commandLine != "" {
		return commandLine
	}

	list := firstPositionalList(arguments)
	if list == nil {
		return ""
	}

	words := make([]string, 0, list.NamedChildCount())

	for index := range list.NamedChildCount() {
		text, found := collector.pathText(list.NamedChild(index), 0)

		switch {
		case index == 0 && collector.runsItself(list.NamedChild(index)):
			words = append(words, pythonArgv0)
		case found && index == 0 && plainProgram(text):
			words = append(words, text)
		case found:
			words = append(words, "'"+strings.ReplaceAll(text, "'", `'\''`)+"'")
		default:
			words = append(words, unknownShellValue)
		}
	}

	return strings.Join(words, " ")
}

// plainProgram reports a program name that the shell reads without quotes.
func plainProgram(text string) bool {
	return text != "" && strings.Trim(
		text,
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-",
	) == ""
}

func positionalArgs(arguments *tree_sitter.Node) []*tree_sitter.Node {
	if arguments == nil {
		return nil
	}

	var nodes []*tree_sitter.Node

	for index := 0; ; index++ {
		node := positionalArg(arguments, index)
		if node == nil {
			return nodes
		}

		nodes = append(nodes, node)
	}
}

// keywordValue returns the value of a keyword argument, or nil.
func keywordValue(arguments *tree_sitter.Node, name string, source []byte) *tree_sitter.Node {
	if arguments == nil {
		return nil
	}

	for index := range arguments.NamedChildCount() {
		child := arguments.NamedChild(index)
		if child == nil || child.Kind() != nodeKeywordArgument {
			continue
		}

		nameNode := child.ChildByFieldName("name")
		if nameNode != nil && nameNode.Utf8Text(source) == name {
			return child.ChildByFieldName("value")
		}
	}

	return nil
}
