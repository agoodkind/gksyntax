// Package zsh parses shell text with the lexer and parser from the Zsh source
// code. It does not run commands, read startup files, or expand words.
//
// scripts/vendor-shell-parsers.sh copies the C sources in src/ from the
// upstream commit that upstream.conf pins. Each unit_*.c file compiles one
// vendored source with the symbol prefix from names.h. stubs.c defines the
// shell functions that parsing does not use.
package zsh

// #cgo CFLAGS: -std=gnu17 -fPIC -w -I${SRCDIR}/src/Src
// #include <stdlib.h>
// #include "gk_zsh.h"
import "C"

import (
	"sync"
	"unsafe"

	"goodkind.io/gksyntax/shellparser"
	"goodkind.io/gksyntax/shellparser/internal/csupport"
)

// parserLock serializes calls because the Zsh parser keeps its state in global
// variables.
var parserLock sync.Mutex

// Parse returns the syntax tree of shell text as Zsh reads it with its default
// options and without aliases.
//
// Zsh checks the inside of an expansion when it runs a command. Parse therefore
// accepts some text, such as "echo ${", that fails later in the shell.
//
//   - "a && b" returns "(list (and command command))".
//   - "if a; then" returns shellparser.ErrSyntax.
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

	defer C.gk_zsh_clear(&output)

	status := int(C.gk_zsh_parse(source, &output))

	return status, C.GoBytes(unsafe.Pointer(output.data), C.int(output.length))
}
