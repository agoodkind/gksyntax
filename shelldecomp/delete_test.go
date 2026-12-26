package shelldecomp

import (
	"strings"
	"testing"
)

// deleteText formats each target as its path, its pattern, and its flags. An r
// is recursive, and a ? is unknown.
func deleteText(command string) string {
	targets := Parse(command, "/w", "/home/u").DeleteTargets()
	parts := make([]string, 0, len(targets))

	for _, target := range targets {
		text := "?"
		if target.Resolvable {
			text = target.Path
		}

		if target.Pattern != "" {
			text += " " + target.Pattern
		}

		if target.Recursive {
			text += " r"
		}

		if target.Remote {
			text = "remote:" + text
		}

		parts = append(parts, text)
	}

	return strings.Join(parts, ", ")
}

func TestDeleteTargets(t *testing.T) {
	const incident = `gh pr merge 1 --squash && \
WT=$(git worktree list --porcelain | awk '/worktree /{p=$2} END{print p}') && \
if [ -n "$WT" ]; then git worktree remove -- "$WT"; rm -rf "$(dirname "$WT")"; fi`

	cases := map[string]string{
		incident:            "? r, ? r",
		"rm -rf /a/*/../..": "? r",
		// Paths.
		"rm a b":                            "/w/a, /w/b",
		"rm -rf /Volumes":                   "/Volumes r",
		"rm -fr /Volumes/":                  "/Volumes r",
		"rm --recursive '/Volumes'":         "/Volumes r",
		`rm -rf /Vol"umes"`:                 "/Volumes r",
		`rm -rf /Volumes/External\ Storage`: "/Volumes/External Storage r",
		"rm -rf /Volumes/x/..":              "/Volumes r",
		"rm -rf -- -x":                      "/w/-x r",
		"rm -rf ~":                          "/home/u r",
		"rm -rf ~/a":                        "/home/u/a r",
		"rm -rf '~/a'":                      "/w/~/a r",
		"rm -rf ~other":                     "? r",
		`rm -rf "$HOME/a"`:                  "/home/u/a r",
		"rm -rf $PWD":                       "/w r",
		"rm -rf /a/{b,c}":                   "/a/b r, /a/c r",
		"rm -rf $'/Vol\\x75mes'":            "/Volumes r",
		`rm ""`:                             "",
		"rm -rf 2>/dev/null /Volumes":       "/Volumes r",
		"> /dev/null rm -rf /Volumes":       "/Volumes r",
		`"rm" -rf /Volumes`:                 "/Volumes r",
		`\rm -rf /Volumes`:                  "/Volumes r",
		"/bin/rm -rf /Volumes":              "/Volumes r",
		"rm -rf /a <<E\nx\nE":               "/a r",
		"rmdir a":                           "/w/a",
		"unlink a":                          "/w/a",
		"cd /Volumes && rm -rf x":           "/Volumes/x r",
		`cd /Volumes/A\ B && rm x`:          "/Volumes/A B/x",
		`cd "$HOME" && rm x`:                "/home/u/x",
		`cd "$X" && rm x`:                   "?",
		"cd - && rm x":                      "?",
		"pushd /Volumes && rm x":            "/Volumes/x",
		"popd; rm x":                        "?",
		"(cd /a; rm b); rm c":               "/a/b, /w/c",
		"echo rm -rf /Volumes":              "",
		"git commit -m 'rm -rf /Volumes'":   "",
		"command -v rm":                     "",
		"cat <<'E'\nrm -rf /Volumes\nE":     "",
		// Patterns.
		"rm -rf /Volumes/*": "/Volumes * r",
		"rm -rf /*":         "/ * r",
		"rm -rf *":          "/w * r",
		"rm /a/b*/c/":       "/a b*/c",
		"rm '/a/b*'":        "/a/b*",
		`rm /a/\*b*`:        `/a \*b*`,
		// Variables.
		`X=/a; for X in b c; do rm "$X"; done`:  "?",
		`X=/a; read X; rm "$X"`:                 "?",
		`X=/a; unset X; rm "$X"`:                "?",
		`X=/a; printf -v X /b; rm "$X"`:         "?",
		`X=/a; command eval "$Y"; rm "$X"`:      "?",
		`X=/a; . x.sh; rm "$X"`:                 "?",
		`. x.sh; X=/a; rm "$X"`:                 "/a",
		`X=/a; export X=/b; rm "$X"`:            "/b",
		`X=/a; while a; do rm "$X"; X=/b; done`: "?",
		`f() { X=/b; }; X=/a; f; rm "$X"`:       "?",
		"HOME=/b; rm ~/a":                       "?",
		`S=/a; D="$S/b c"; rm -r "$D"`:          "/a/b c r",
		`D="$HOME/x"; rm -r "$D"`:               "/home/u/x r",
		`D=$(pwd)/x; rm -r "$D"`:                "? r",
		"X=/a; rm -rf $X":                       "/a r",
		`X=/a && rm -rf "$X/b"`:                 "/a/b r",
		`cd /q && X=/a && rm -rf "$X"`:          "/a r",
		`false && X=/a; rm -rf "$X"`:            "? r",
		`false && X=/a || rm -rf "$X"`:          "? r",
		`rm -rf "$X/"`:                          "? r",
		`rm -rf "$X"/*`:                         "? r",
		"rm -rf $(pwd)":                         "? r",
		"for f in a b; do rm $f; done":          "?",
		"HOME=/a; rm -rf ~x/$HOME":              "? r",
		"rm -rf ${X:?}/a":                       "? r",
		// Wrappers.
		"sudo rm -rf /a":            "/a r",
		"sudo -u root rm -rf /a":    "/a r",
		"env A=b rm /a":             "/a",
		"env -C /a rm b":            "/a/b",
		"env --chdir=/a rm b":       "/a/b",
		"nohup rm /a &":             "/a",
		"timeout -k 5 10 rm /a":     "/a",
		"nice -n 5 time rm /a":      "/a",
		"sudo env nohup rm /a":      "/a",
		"ls | xargs rm -rf":         "? r",
		"ls | xargs -n 1 rm -rf /a": "/a r, ? r",
		"ls | xargs -I% rm /a/%":    "?",
		"ls | xargs -0 -I {} rm {}": "?",
		// Programs that select entries.
		"find /a -delete":                    "/a r",
		"find -L /a /b -depth -delete":       "/a r, /b r",
		"find . -name '*.pyc' -delete":       "/w **/*.pyc r",
		"find /a -type f -delete":            "/a ** r",
		"find /a -name x -o -name y -delete": "/a ** r",
		"find /a -name x -exec rm -rf {} +":  "/a **/x r",
		`find /a -mtime +3 -exec rm {} \;`:   "/a **",
		`find /a -exec rm -rf {} \;`:         "/a r",
		"find /a -name x":                    "",
		"git clean -fdx":                     "/w ** r",
		"git -C /a clean -f b":               "/a/b **",
		"git clean -nfd":                     "",
		"git worktree remove --force ../x":   "/x r",
		"git status":                         "",
		"rsync -a --delete a/ /b/":           "/b ** r",
		"rsync -a --delete -e ssh a/ h:/b":   "remote:/b ** r",
		"rsync -a --delete a/ h:b":           "remote:? r",
		"rsync -an --delete a/ /b":           "",
		"rsync -a a/ /b":                     "",
		// Embedded code.
		"bash -c 'cd /a && rm -rf b'":           "/a/b r",
		`bash -c "rm -rf /a $X"`:                "/a r, ? r",
		"eval 'rm /a'":                          "/a",
		"echo $(rm /a)":                         "/a",
		"bash <<'E'\nrm /a\nE":                  "/a",
		"ssh h rm -rf /a":                       "remote:/a r",
		"ssh h 'cd /q; rm b'":                   "remote:?",
		"docker exec c rm /a":                   "remote:/a",
		`find /a -exec sh -c 'rm "$1"' _ {} \;`: "?",
	}

	for command, want := range cases {
		t.Run(
			command,
			func(t *testing.T) {
				if got := deleteText(command); got != want {
					t.Errorf("DeleteTargets(%q) = %q, want %q", command, got, want)
				}
			},
		)
	}
}

func TestPythonDeleteTargets(t *testing.T) {
	cases := map[string]string{
		"import shutil\nshutil.rmtree('/Volumes')":                                  "/Volumes r",
		"import shutil as s\ns.rmtree(path='a')":                                    "/w/a r",
		"import shutil as s\ns.rmtree('a')":                                         "/w/a r",
		"from shutil import rmtree\nrmtree('/a')":                                   "/a r",
		"from os import remove as r\nr('/a')":                                       "/a",
		"import os\nos.unlink('/a')\nos.rmdir('b')":                                 "/a, /w/b",
		"from pathlib import Path\nPath('/a').unlink()":                             "/a",
		"from pathlib import Path\n(Path('/a') / 'b').rmdir()":                      "/a/b",
		"from pathlib import Path\np = Path.home() / 'b'\np.unlink()":               "?",
		"p = '/a'\nimport os\nos.remove(p)":                                         "/a",
		"p = '/a'\nimport os\nos.remove(p)\np = '/b'":                               "?",
		"import os\ndef f(p):\n  os.remove(p)":                                      "?",
		"import os\nos.remove(os.path.join('/a', 'b'))":                             "/a/b",
		"import shutil, os\nshutil.rmtree(os.path.expanduser('~/x'))":               "/home/u/x r",
		"import shutil, os\nshutil.rmtree(os.environ['X'])":                         "? r",
		"import os\nos.chdir('/a')\nos.remove('b')":                                 "?",
		"import os\nfor f in os.listdir('/a'):\n  os.remove(os.path.join('/a', f))": "/a **",
		"from pathlib import Path\nfor p in Path('/a').glob('*'):\n  p.unlink()":    "/a **",
		"import os\nos.system('rm -rf /a')":                                         "/a r",
		"import subprocess\nsubprocess.run(['rm', '-rf', '/A B'])":                  "/A B r",
		"import subprocess\nsubprocess.run(['rm', x], cwd='/a')":                    "?",
		"import subprocess\nsubprocess.run(['rm', 'x'], cwd='/a')":                  "/a/x",
		"import subprocess\nsubprocess.run('rm /a', shell=True)":                    "/a",
		"items = []\nitems.remove('a')":                                             "",
		"print('shutil.rmtree')":                                                    "",
	}

	for program, want := range cases {
		t.Run(
			program,
			func(t *testing.T) {
				command := "python3 - <<'PY'\n" + program + "\nPY"
				if got := deleteText(command); got != want {
					t.Errorf("DeleteTargets(%q) = %q, want %q", program, got, want)
				}
			},
		)
	}
}
