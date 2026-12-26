package csupport_test

import (
	"testing"

	"goodkind.io/gksyntax/shellparser/internal/csupport"
)

func TestParseRejectsMalformedTrees(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":          {},
		"no end":         {1, 2, 0},
		"extra end":      {1, 0, 0},
		"second root":    {1, 0, 1, 0},
		"unknown kind":   {200, 0},
		"end at start":   {0},
		"nested unknown": {1, 100, 0, 0},
	} {
		result := csupport.Parse("ls", func(string) (int, []byte) { return 0, data })
		if result.Err == nil {
			t.Errorf("%s: Parse returned %s", name, result.Tree)
		}
	}
}
