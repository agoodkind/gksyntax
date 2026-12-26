// Package csupport connects the C parsers to Go. The parser packages also
// compile the C files in this directory.
package csupport

import (
	"errors"
	"strings"

	"goodkind.io/gksyntax/shellparser"
)

// Result codes of the C parsers. The values match enum gk_status in support.h.
const (
	statusOK = iota
	statusSyntax
	statusLimit
)

var errMalformedTree = errors.New("shell parser returned a malformed tree")

// Result is the outcome of one parse. Either Tree or Err is nil.
type Result struct {
	Tree *shellparser.Node
	Err  error
}

// Parse checks shell text, sends it to a C parser, and reads the result.
//
// The C parser returns a gk_status code and the bytes of a syntax tree. Parse
// rejects text that is too long or that contains a zero byte before it uses the
// C parser.
//
//   - Status 0 and the bytes 1 2 0 0 return a list that has one command.
//   - Status 1 returns shellparser.ErrSyntax.
func Parse(text string, parser func(text string) (int, []byte)) Result {
	if len(text) > shellparser.MaximumLength {
		return Result{Tree: nil, Err: shellparser.ErrLimit}
	}

	if strings.IndexByte(text, 0) >= 0 {
		return Result{Tree: nil, Err: shellparser.ErrSyntax}
	}

	status, data := parser(text)
	switch status {
	case statusOK:
		return decode(data)
	case statusSyntax:
		return Result{Tree: nil, Err: shellparser.ErrSyntax}
	case statusLimit:
		return Result{Tree: nil, Err: shellparser.ErrLimit}
	default:
		return Result{Tree: nil, Err: shellparser.ErrResource}
	}
}

// decode reads a syntax tree. Each node is one byte for its kind, then its
// children, then a zero byte.
func decode(data []byte) Result {
	malformed := Result{Tree: nil, Err: errMalformedTree}

	var open []*shellparser.Node

	for index, value := range data {
		if value != 0 {
			if shellparser.Kind(value) > shellparser.KindAlways || index > 0 && len(open) == 0 {
				return malformed
			}

			node := &shellparser.Node{Kind: shellparser.Kind(value), Children: nil}
			if len(open) > 0 {
				parent := open[len(open)-1]
				parent.Children = append(parent.Children, node)
			}

			open = append(open, node)

			continue
		}

		if len(open) == 0 {
			return malformed
		}

		if len(open) == 1 {
			if index != len(data)-1 {
				return malformed
			}

			return Result{Tree: open[0], Err: nil}
		}

		open = open[:len(open)-1]
	}

	return malformed
}
