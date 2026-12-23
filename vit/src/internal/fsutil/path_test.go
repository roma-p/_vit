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
