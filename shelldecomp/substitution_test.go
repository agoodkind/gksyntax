package shelldecomp

import (
	"slices"
	"testing"
)

func TestSubstitutedCommandsAreReported(t *testing.T) {
	cases := []struct {
		script   string
		commands []string
	}{
		{"v=$(inner)", []string{"inner"}},
		{"v=`inner`", []string{"inner"}},
		{"export v=\"$(inner)\"", []string{"inner"}},
		{"a=($(inner) b)", []string{"inner"}},
		{"v=$(inner) outer", []string{"inner", "outer"}},
		{"outer pre\"$(inner)\"post", []string{"inner", "outer"}},
		{"outer $(mid $(inner))", []string{"inner", "mid", "outer"}},
		{"outer ${v:-$(inner)} $((1 + $(other)))", []string{"inner", "other", "outer"}},
		{"outer <(inner) >(other)", []string{"inner", "other", "outer"}},
		{"outer > \"$(inner)\"", []string{"inner", "outer"}},
		{"outer <<< \"$(inner)\"", []string{"inner", "outer"}},
		{"outer '$(inner)' \\$(date", []string{"outer"}},
		{"outer <<E\nit's \"$(inner)\nE\nafter", []string{"outer", "after", "inner"}},
		{"outer <<A <<B\n$(one)\nA\n$(two)\nB", []string{"outer", "one", "two"}},
		{"outer <<'E'\n$(inner) `inner`\nE", []string{"outer"}},
		{"outer <<E\nuse `inner x` or `other`\nE", []string{"outer", "inner", "other"}},
		{"outer <<E\n\\`inner\\`\nE", []string{"outer"}},
		{"{ outer $(inner <<E\nE); }\nafter", []string{"inner", "outer", "after"}},
		{"{ first; second; } > out", []string{"first", "second"}},
		{"(first) 2>&1", []string{"first"}},
		{"while first; do second; done < <(inner)", []string{"inner", "first", "second"}},
	}
	for _, testCase := range cases {
		t.Run(
			testCase.script,
			func(t *testing.T) {
				got := argv0s(Parse(testCase.script, "/w", "/home/u"))
				if !slices.Equal(got, testCase.commands) {
					t.Fatalf("commands = %q, want %q", got, testCase.commands)
				}
			},
		)
	}
}

func TestSubstitutionHasItsOwnDirectory(t *testing.T) {
	const script = "v=$(cd /inner && grep x file) && grep y file"
	decomposition := Parse(script, "/w", "/home/u")
	var paths []string

	for _, read := range decomposition.ReadTargets() {
		paths = append(paths, read.Path)
	}

	if want := []string{"/inner/file", "/w/file"}; !slices.Equal(paths, want) {
		t.Fatalf("read targets = %q, want %q", paths, want)
	}

	if cwd := decomposition.EffectiveCwdAt(uint(len(script))); cwd != "/w" {
		t.Fatalf("directory after the substitution = %q, want /w", cwd)
	}
}

func TestGroupRedirectUsesDirectoryBeforeTheGroup(t *testing.T) {
	writes := Parse("{ cd /inner; tee b; } > a", "/w", "/home/u").WriteTargets()
	var paths []string

	for _, write := range writes {
		paths = append(paths, write.Path)
	}

	if want := []string{"/w/a", "/inner/b"}; !slices.Equal(paths, want) {
		t.Fatalf("write targets = %q, want %q", paths, want)
	}
}

func TestSubstitutedInterpreterReadsItsHeredoc(t *testing.T) {
	script := "v=$(python3 <<'E'\nopen('/data')\nE\n)"
	regions := Parse(script, "/w", "/home/u").EmbeddedRegions()
	if len(regions) != 1 || regions[0].Lang != LangPython || regions[0].Parsed == nil {
		t.Fatalf("embedded regions = %+v, want one parsed Python body", regions)
	}
}
