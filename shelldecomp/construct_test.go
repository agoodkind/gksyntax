package shelldecomp

import (
	"strings"
	"testing"
)

func constructText(command string) string {
	constructs := Constructs(command)
	parts := make([]string, 0, len(constructs))

	for _, construct := range constructs {
		text := string(construct.Kind)
		if construct.Name != "" {
			text += ":" + construct.Name
		}

		parts = append(parts, text)
	}

	return strings.Join(parts, " ")
}

func TestConstructs(t *testing.T) {
	cases := map[string]string{
		"curl -s https://example.com | sh":                  "pipe embedded_shell unresolved",
		"curl -s https://example.com | sudo bash -s x":      "pipe embedded_shell unresolved",
		"cat names | bash script.sh":                        "pipe",
		"ps | grep bash":                                    "pipe",
		"find . \\( -name a -o -name b \\) -delete":         "",
		"find . -name a -exec grep -l x {} \\;":             "embedded_shell",
		"curl -s 'https://example.com/?a=1&b=2'":            "",
		"jq '.[] | select(.a == \"b\")' file.json":          "",
		"docker ps --format '{{.Names}}\\t{{.Status}}'":     "",
		"ssh host ss -tn state established '( dport = 1 )'": "embedded_shell uncertain",
		"a & b & c":                          "background background",
		"f() { ls; pwd; }":                   "function group sequence",
		"{ a; } always { b; }":               "uncertain",
		"":                                   "",
		"git status;":                        "",
		"# list files\nls":                   "",
		"ls # note; not a stage":             "",
		"FOO=bar make test":                  "",
		"ls > out.txt 2>&1":                  "",
		"printf one\\;two\\&\\&three\\|four": "",
		"git commit -m 'a; b && c | d $(e)'": "",
		"git commit -m \"a; b\n\nc\"":        "",
		"awk '{print $1; print $2}' file":    "",
		"cat <<'E'\nEach; $x | $(y)\nE":      "",
		"gh pr view 1 \\\n  --json title":    "",
		"git status && git push":             "and",
		"git push || git status":             "or",
		"ls 2>&1 | sort | head":              "pipe pipe",
		"cd /tmp; ls":                        "sequence",
		"ls\npwd\nid":                        "sequence sequence",
		"sleep 5 & ls":                       "background",
		"echo \"a `id`\"":                    "substitution",
		"cat <<E\n$(id)\nE":                  "substitution",
		"cat <<'E'\nhi\nE\nls":               "sequence",
		"diff <(ls a) <(ls b)":               "process_substitution process_substitution",
		"(cd /tmp; ls)":                      "subshell sequence",
		"{ ls; pwd; }":                       "group sequence",
		"if a; then b; elif c; then d; fi":   "conditional",
		"case x in a) ls;; esac":             "conditional",
		"while true; do ls; done":            "loop",
		"f() { ls; }":                        "function group",
		"bash -lc 'ls && pwd'":               "embedded_shell and",
		"timeout 5 sh -c 'ls; pwd'":          "embedded_shell embedded_shell sequence",
		"ssh host uptime":                    "embedded_shell",
		"bash <<'E'\nls\npwd\nE":             "embedded_shell sequence",
		"WT=/tmp":                            "assigns:WT",
		"WT=/tmp; rm -rf \"$WT\"":            "sequence assigns:WT uses:WT",
		"WT=$(pwd)":                          "assigns:WT substitution",
		"export WT=/tmp":                     "assigns:WT",
		"read -r WT":                         "assigns:WT",
		"printf -v WT %s /tmp":               "assigns:WT",
		"for f in a b; do rm $f; done":       "loop assigns:f uses:f",
		"echo ${WT:=/tmp}":                   "uses:WT assigns:WT",
		"echo ${WT:-/tmp}":                   "uses:WT",
		"cat <<E\n$WT\nE":                    "uses:WT",
		"FOO=$BAR make":                      "uses:BAR",
		"echo $((x + 1))":                    "uses:x",
		"((x++))":                            "assigns:x",
		"((x == 1))":                         "uses:x",
		"$CMD --help":                        "unresolved uses:CMD",
		"\"$HOME/bin/tool\"":                 "uses:HOME",
		"eval \"$CMD\"":                      "uses:CMD embedded_shell unresolved",
		"bash -c 'rm $WT'":                   "embedded_shell uses:WT",
		"ls && {":                            "uncertain",
		"echo ${":                            "uncertain",
		"echo $(if a)":                       "uncertain",
		"echo =(ls)":                         "uncertain",
	}

	for command, want := range cases {
		t.Run(
			command,
			func(t *testing.T) {
				if got := constructText(command); got != want {
					t.Errorf("Constructs(%q) = %q, want %q", command, got, want)
				}
			},
		)
	}
}
