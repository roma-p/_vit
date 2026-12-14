package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vit"
	testutils "vit/internal/testhelpers"
)

// Commands run in one process at once, each with its own directory and output, sharing one client: what
// a session does.
func TestCommandsRunAtOnceWithTheirOwnDirectoryAndOutput(t *testing.T) {
	base, cleanup := testutils.TempDir(t, "vit-run-*")
	t.Cleanup(cleanup)
	repo := filepath.Join(base, "repo")
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "anim.ma"), []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	client, err := vit.NewClient(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) (string, int) {
		var out bytes.Buffer
		code := Run(context.Background(), Request{Args: args, Dir: dir, Stdout: &out, Stderr: &out, Client: client})
		return out.String(), code
	}
	if out, code := run(base, "init", "repo"); code != 0 {
		t.Fatalf("init: %d %s", code, out)
	}
	for _, shot := range []string{"sh010", "sh020"} {
		if out, code := run(repo, "add", "shot/"+shot+"/anim", src); code != 0 {
			t.Fatalf("add %s: %d %s", shot, code, out)
		}
	}

	var wg sync.WaitGroup
	outs := make([]string, 2)
	codes := make([]int, 2)
	for i, shot := range []string{"sh010", "sh020"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], codes[i] = run(filepath.Join(repo, "shot", shot), "--json", "ls", "anim")
		}()
	}
	wg.Wait()

	for i, shot := range []string{"sh010", "sh020"} {
		other := []string{"sh020", "sh010"}[i]
		if codes[i] != 0 || !strings.Contains(outs[i], shot+"/anim") || strings.Contains(outs[i], other) {
			t.Errorf("ls from %s: exit %d, output %s", shot, codes[i], outs[i])
		}
	}
	if out, code := run(filepath.Join(repo, "shot", "sh010"), "ls", ":/shot/sh020/anim"); code != 0 || !strings.Contains(out, "base") {
		t.Errorf("ls :/ from a sub dir: exit %d, output %s", code, out)
	}
}
