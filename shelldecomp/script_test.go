package shelldecomp

import (
	"slices"
	"strings"
	"testing"
)

// readTestScripts reads scripts from a map. No test runs a script.
func readTestScripts(files map[string]string, command string) []Script {
	return ReadScripts(
		command,
		"/w",
		ScriptOptions{
			Home: "/home/u",
			Read: func(path string) ([]byte, ScriptStatus) {
				content, found := files[path]
				if !found {
					return nil, ScriptMissing
				}

				return []byte(content), ScriptRead
			},
			MaxDepth: 3,
			MaxCount: 6,
		},
	)
}

func scriptText(scripts []Script) string {
	parts := make([]string, 0, len(scripts))
	for _, script := range scripts {
		path := script.Path
		if !script.Resolvable {
			path = "?" + script.Raw
		}

		parts = append(parts, path+" "+string(script.Status))
	}

	return strings.Join(parts, ", ")
}

func TestReadScriptsFindsFiles(t *testing.T) {
	files := map[string]string{
		"/w/a.sh":     "ls\n",
		"/w/p.py":     "print(1)\n",
		"/w/n.js":     "1\n",
		"/w/run":      "#!/usr/bin/env python3\nprint(1)\n",
		"/w/node-run": "#!/usr/bin/env node\n1\n",
		"/w/program":  "\x7fELF\x00\x01",
		"/w/self.py": "import subprocess, sys\n" +
			"subprocess.run([sys.executable, 'p.py'])\n",
		"/w/m/x.py":   "print(1)\n",
		"/w/outer.sh": "./a.sh\npython3 p.py\n",
		"/w/loop.sh":  "bash /w/loop.sh\n",
		"/w/one.sh":   "bash two.sh\n",
		"/w/two.sh":   "bash one.sh\n",
		"/w/d1.sh":    "bash d2.sh\n",
		"/w/d2.sh":    "bash d3.sh\n",
		"/w/d3.sh":    "bash a.sh\n",
	}

	cases := map[string]string{
		"git status":                          "",
		"bash -c 'ls'":                        "",
		"python3 -c 'print(1)'":               "",
		"perl -pe 's/a/b/' a.sh":              "",
		"cat a.sh":                            "",
		"bash a.sh x":                         "/w/a.sh read",
		"bash -eu -o pipefail a.sh":           "/w/a.sh read",
		"sh ./a.sh":                           "/w/a.sh read",
		"bash < a.sh":                         "/w/a.sh read",
		"source a.sh":                         "/w/a.sh read",
		". ./a.sh":                            "/w/a.sh read",
		"cd / && bash w/a.sh":                 "/w/a.sh read",
		"sudo -n timeout 5 bash a.sh":         "/w/a.sh read",
		"bash -c 'bash a.sh'":                 "/w/a.sh read",
		"find . -name x -exec bash a.sh {} ;": "/w/a.sh read",
		"ls | xargs bash a.sh":                "/w/a.sh read",
		"python3 p.py":                        "/w/p.py read",
		"python3.12 -u -W ignore p.py":        "/w/p.py read",
		"python3 -m m.x":                      "/w/m/x.py read",
		"cd \"$X\" && python3 -m json.tool":   "",
		"python3 -m pytest":                   "",
		"./run":                               "/w/run read",
		"./program":                           "/w/program binary",
		"./node-run":                          "/w/node-run unsupported_language",
		"node -r x n.js":                      "/w/n.js unsupported_language",
		"bash missing.sh":                     "/w/missing.sh missing",
		`bash "$X"`:                           `?"$X" unresolved`,
		`"$DIR/a.sh"`:                         `?"$DIR/a.sh" unresolved`,
		"ssh host bash /w/a.sh":               "/w/a.sh remote",
		"echo ls > a.sh; bash a.sh":           "/w/a.sh rewritten",
		"bash outer.sh":                       "/w/outer.sh read, /w/a.sh read, /w/p.py read",
		"python3 self.py":                     "/w/self.py read, /w/p.py read",
		"bash loop.sh":                        "/w/loop.sh read",
		"bash one.sh":                         "/w/one.sh read, /w/two.sh read",
		"bash d1.sh":                          "/w/d1.sh read, /w/d2.sh read, /w/d3.sh read, /w/a.sh too_deep",
		"python3 -c 'import os; os.system(\"bash a.sh\")'": "/w/a.sh read",
	}

	for command, want := range cases {
		t.Run(
			command,
			func(t *testing.T) {
				if got := scriptText(readTestScripts(files, command)); got != want {
					t.Errorf("ReadScripts(%q) = %q, want %q", command, got, want)
				}
			},
		)
	}
}

func TestReadScriptsLimitsTheCount(t *testing.T) {
	files := map[string]string{}
	command := make([]string, 0, 8)

	for _, name := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
		files["/w/"+name] = "ls\n"
		command = append(command, "bash "+name)
	}

	scripts := readTestScripts(files, strings.Join(command, "\n"))
	if len(scripts) != 8 || scripts[5].Status != ScriptRead || scripts[6].Status != ScriptSkipped {
		t.Errorf("scripts = %q", scriptText(scripts))
	}
}

func scriptDeleteText(targets []DeleteTarget) string {
	parts := make([]string, 0, len(targets))
	for _, target := range targets {
		if target.Resolvable {
			parts = append(parts, strings.TrimSuffix(target.Path+"/"+target.Pattern, "/"))
		} else {
			parts = append(parts, "?")
		}
	}

	return strings.Join(parts, " ")
}

func TestScriptDeletes(t *testing.T) {
	const incident = `WT=$(git worktree list | awk '{p=$2} END{print p}')
if [ -n "$WT" ]; then rm -rf "$(dirname "$WT")"; fi
`

	cases := []struct {
		name    string
		path    string
		content string
		run     string
		want    string
	}{
		{"incident", "/w/a.sh", incident, "bash a.sh", "?"},
		{"argument", "/w/a.sh", `rm -rf "$1"`, "bash a.sh /Volumes", "/Volumes"},
		{"missing argument", "/w/a.sh", `rm -rf "$1"`, "bash a.sh", "?"},
		{"unknown argument", "/w/a.sh", `rm -rf "$2"`, `bash a.sh "$X" /b`, "?"},
		{"set options", "/w/a.sh", "set -euo pipefail\nrm \"$1\"", "bash a.sh /x", "/x"},
		{"shifted argument", "/w/a.sh", "shift\nrm \"$1\"", "bash a.sh /x /y", "?"},
		{"function argument", "/w/a.sh", "f() { rm \"$1\"; }\nf y", "bash a.sh /x", "?"},
		{
			"own folder",
			"/w/s/a.sh",
			`cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit` + "\nrm -rf build",
			"bash s/a.sh",
			"/w/build",
		},
		{
			"own folder variable",
			"/w/s/a.sh",
			`D="$(cd "$(dirname "$0")" >/dev/null 2>&1 && pwd)"` + "\nrm -rf \"$D/out\"",
			"s/a.sh",
			"/w/s/out",
		},
		{"own folder suffix", "/w/s/a.sh", `rm -rf "${0%/*}/out"`, "bash s/a.sh", "/w/s/out"},
		{"runtime folder", "/w/a.sh", `rm -rf "$(mktemp -d)/x"`, "bash a.sh", "?"},
		{
			"library",
			"/w/p.py",
			"import shutil\nshutil.rmtree('/Volumes')",
			"python3 p.py",
			"/Volumes",
		},
		{
			"python child",
			"/w/p.py",
			"import subprocess\nsubprocess.run(['rm', '-rf', '/Volumes'])",
			"python3 p.py",
			"/Volumes",
		},
		{
			"imported child",
			"/w/p.py",
			"from subprocess import run\nrun(['rm', '/x'])",
			"python3 p.py",
			"/x",
		},
		{
			"renamed child",
			"/w/p.py",
			"import subprocess as sp\nsp.check_call('rm /x', shell=True)",
			"python3 p.py",
			"/x",
		},
		{
			"python argument",
			"/w/p.py",
			"import shutil, sys\nshutil.rmtree(sys.argv[2])",
			"python3 p.py --force /Volumes",
			"/Volumes",
		},
		{
			"python own folder",
			"/w/s/p.py",
			"import shutil\nfrom pathlib import Path\n" +
				"ROOT = Path(__file__).resolve().parent.parent\nshutil.rmtree(ROOT / 'build')",
			"python3 s/p.py",
			"/w/build",
		},
		{
			"python own ancestors",
			"/w/s/p.py",
			"import os\nfrom pathlib import Path\nos.remove(Path(__file__).parents[1] / 'x')",
			"python3 s/p.py",
			"/w/x",
		},
		{
			"python own folder function",
			"/w/s/p.py",
			"import os\nHERE = os.path.dirname(os.path.abspath(__file__))\n" +
				"os.remove(os.path.join(HERE, 'x'))",
			"python3 s/p.py",
			"/w/s/x",
		},
	}

	for _, test := range cases {
		t.Run(
			test.name,
			func(t *testing.T) {
				scripts := readTestScripts(map[string]string{test.path: test.content}, test.run)
				if len(scripts) != 1 || scripts[0].Parsed == nil {
					t.Fatalf("scripts = %q", scriptText(scripts))
				}

				if got := scriptDeleteText(scripts[0].Parsed.DeleteTargets()); got != test.want {
					t.Errorf("deletes = %q, want %q", got, test.want)
				}
			},
		)
	}
}

func TestScriptFactsStaySeparate(t *testing.T) {
	files := map[string]string{
		"/w/a.sh": "for f in a b; do rm \"$f\"; done\nbash b.sh\n",
		"/w/b.sh": "eval \"$X\"\n",
		"/w/p.py": "import subprocess\nsubprocess.run(['git', 'push'])\n",
		"/w/q.py": "import subprocess\nsubprocess.run(command)\n",
		"/w/z.sh": "#!/bin/zsh\nfor f (a b) ls $f\n",
	}
	parsed := Parse("bash a.sh", "/w", "")

	if len(parsed.DeleteTargets()) != 0 || len(Constructs("bash a.sh")) != 0 {
		t.Error("the submitted command has facts of the script")
	}

	scripts := readTestScripts(files, "bash a.sh\npython3 p.py\npython3 q.py\nzsh z.sh")
	unknown := map[string]bool{}

	for _, script := range scripts {
		unknown[script.Path] = script.HasUnknownCommand()
	}

	want := map[string]bool{
		"/w/a.sh": false,
		"/w/b.sh": true,
		"/w/p.py": false,
		"/w/q.py": true,
		"/w/z.sh": false,
	}
	for path, expected := range want {
		if got, found := unknown[path]; !found || got != expected {
			t.Errorf("%s: unknown command = %v, found %v, want %v", path, got, found, expected)
		}
	}

	if scripts[1].Parent != "/w/a.sh" || scripts[1].Depth != 2 {
		t.Errorf("parent = %q, depth = %d", scripts[1].Parent, scripts[1].Depth)
	}

	if !slices.Contains(scripts[0].Constructs(), Construct{Kind: ConstructLoop, Name: ""}) {
		t.Error("the script constructs do not contain the loop")
	}

	commands := scripts[2].Commands()
	if len(commands) != 1 || commands[0].Argv0 != "git" {
		t.Errorf("commands of p.py = %+v", commands)
	}
}
