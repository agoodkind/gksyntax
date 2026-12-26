// Package bash parses shell text with the parser from the Bash source code. It
// does not run commands, read startup files, or expand words.
//
// scripts/vendor-shell-parsers.sh copies the C sources in src/ from the
// upstream commit that upstream.conf pins, and applies the changes in patches/.
// Each unit_*.c file compiles one vendored source with the symbol prefix from
// names.h. shell.c replaces the few functions of the running shell that parsing
// needs, and stubs.c defines the functions that parsing does not use.
package bash

// #cgo CFLAGS: -std=gnu17 -fPIC -w -Wno-implicit-function-declaration
// #cgo CFLAGS: -I${SRCDIR}/src -I${SRCDIR}/src/include -I${SRCDIR}/src/lib
// #cgo CFLAGS: -I${SRCDIR}/src/builtins -I${SRCDIR}/src/lib/sh
// #include <stdlib.h>
// #include "gk_bash.h"
import "C"

import (
	"sync"
	"unsafe"

	"goodkind.io/gksyntax/shellparser"
	"goodkind.io/gksyntax/shellparser/internal/csupport"
)

// parserLock serializes calls because the Bash parser keeps its state in global
// variables.
var parserLock sync.Mutex

// Parse returns the syntax tree of shell text as Bash reads it with its default
// options and without aliases.
//
// The result shows how commands are joined and nested. Bash also checks the
// syntax inside command substitutions, but the tree does not include them.
//
//   - "a && b" returns "(list (and command command))".
//   - "if a; then" returns shellparser.ErrSyntax.
//   - A command with more than 16 heredocs returns shellparser.ErrLimit.
//     Bash also refuses to run it.
func Parse(text string) (*shellparser.Node, error) {
	result := csupport.Parse(text, parse)

	return result.Tree, result.Err
}

func parse(text string) (int, []byte) {
	source := C.CString(text)
	defer C.free(unsafe.Pointer(source))

	parserLock.Lock()
	defer parserLock.Unlock()

	var output C.struct_gk_output

	defer C.gk_bash_clear(&output)

	status := int(C.gk_bash_parse(source, &output))

	return status, C.GoBytes(unsafe.Pointer(output.data), C.int(output.length))
}
