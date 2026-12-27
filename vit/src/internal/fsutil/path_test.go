package fsutil

import (
	"path/filepath"
	"testing"
)

func TestIsWithinOSTellsAPathUnderADirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	cases := map[string]bool{
		dir:                                    true,
		filepath.Join(dir, "a", "b"):           true,
		filepath.Dir(dir):                      false,
		dir + "2":                              false,
		filepath.Join(dir, "..", "repo2", "x"): false,
	}
	for p, want := range cases {
		if got := IsWithinOS(dir, p); got != want {
			t.Errorf("IsWithinOS(%s, %s) = %v, want %v", dir, p, got, want)
		}
	}
}

// A glob matches a path or one of the folders holding it: * and ? within a segment, ** over segments.
func TestMatchGlobMatchesAPathOrAFolderHoldingIt(t *testing.T) {
	cases := []struct {
		pattern, path string
		isMatch       bool
	}{
		{"*", "scene.hip", true},
		{"*", "cache/sim/f.bgeo", true},
		{"cache", "cache/sim/f.bgeo", true},
		{"cache/", "cache/sim/f.bgeo", true},
		{"cache", "scene.hip", false},
		{"cache", "cachex/f.bgeo", false},
		{"cache/junk", "cache/sim/f.bgeo", false},
		{"cache/junk", "cache/junk/tmp.bgeo", true},
		{"*.exr", "a.exr", true},
		{"*.exr", "img/a.exr", false},
		{"**/*.exr", "a.exr", true},
		{"**/*.exr", "img/a.exr", true},
		{"**/*.exr", "img/beauty/a.exr", true},
		{"**/*.exr", "img/a.jpg", false},
		{"img/**/*.exr", "img/a.exr", true},
		{"img/**/*.exr", "img/x/y/a.exr", true},
		{"img/**/*.exr", "a.exr", false},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/b", true},
		{"a/**/b", "a/x/y/b/c.txt", true},
		{"a/**/b", "a/x/c", false},
		{"**", "anything/at/all", true},
		{"frame.????.exr", "frame.0001.exr", true},
		{"Cache", "cache/f", false},
	}
	for _, c := range cases {
		if got := MatchGlob(c.pattern, c.path); got != c.isMatch {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", c.pattern, c.path, got, c.isMatch)
		}
	}
}

// A pattern empty, absolute, with an empty, . or .. segment, or of bad syntax is refused.
func TestCheckGlobRefusesAPatternItCannotTake(t *testing.T) {
	for _, valid := range []string{"*", "cache", "cache/", "**/*.exr", "img/**/frame.????.exr"} {
		if err := CheckGlob(valid); err != nil {
			t.Errorf("CheckGlob(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "/cache", "a//b", "./a", "a/../b", "[a"} {
		if CheckGlob(invalid) == nil {
			t.Errorf("CheckGlob(%q) took it", invalid)
		}
	}
}

// A glob may match under a folder when the folder's segments lead into the pattern, or ** takes them.
func TestMayMatchUnderTellsAPatternThatCanReachUnderAFolder(t *testing.T) {
	cases := []struct {
		pattern, dir string
		may          bool
	}{
		{"cache/keep", "cache", true},
		{"cache/keep", "cache/keep/x", false},
		{"cache/keep", "img", false},
		{"**/*.exr", "cache", true},
		{"img/**/*.exr", "cache", false},
		{"img/**/*.exr", "img/a", true},
		{"*/keep", "cache", true},
		{"cache", "cache", false},
		{"cache", "cache/sim", false},
	}
	for _, c := range cases {
		if got := MayMatchUnder(c.pattern, c.dir); got != c.may {
			t.Errorf("MayMatchUnder(%q, %q) = %v, want %v", c.pattern, c.dir, got, c.may)
		}
	}
}
