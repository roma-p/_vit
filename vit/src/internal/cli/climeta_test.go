package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMetaValuesReadsJSONElseAString(t *testing.T) {
	got, err := parseMetaValues([]string{"fps=24", `range={"in":1001}`, "dcc=maya", `note="v2"`, "empty=", "expr=a=b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"fps": `24`, "range": `{"in":1001}`, "dcc": `"maya"`, "note": `"v2"`, "empty": `""`, "expr": `"a=b"`}
	for k, v := range want {
		if string(got[k]) != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
	for _, args := range [][]string{{"fps"}, {"fps=24", "fps=25"}} {
		if _, err := parseMetaValues(args, ""); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestParseMetaValuesTakesAFileOfMeta(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "scene.json")
	if err := os.WriteFile(file, []byte(`{"fileDescription":{"aov":["beauty"]},"fps":24}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := parseMetaValues([]string{"dcc=maya"}, file)
	if err != nil || len(got) != 3 || string(got["fileDescription"]) != `{"aov":["beauty"]}` || string(got["dcc"]) != `"maya"` {
		t.Fatalf("got %v (%v)", got, err)
	}
	if _, err := parseMetaValues([]string{"fps=25"}, file); err == nil {
		t.Error("a key both in the file and the arguments: want an error")
	}
	bad := filepath.Join(dir, "list.json")
	_ = os.WriteFile(bad, []byte(`[1,2]`), 0o644)
	if _, err := parseMetaValues(nil, bad); err == nil {
		t.Error("a file that is not a JSON object: want an error")
	}
}

func TestMetaSetParsesItsFileAndValues(t *testing.T) {
	p := buildMetaSetArgParser()
	if err := p.Parse([]string{"seq/sh010/anim@branch=base", "fps=24", "--meta-file", "scene.json"}); err != nil {
		t.Fatal(err)
	}
	if p.GetArg("ref") != "seq/sh010/anim@branch=base" || *p.GetFlag("meta-file").(*string) != "scene.json" || len(p.GetVariadic("values")) != 1 {
		t.Fatalf("ref %q, file %q, values %v", p.GetArg("ref"), *p.GetFlag("meta-file").(*string), p.GetVariadic("values"))
	}
}

func TestSplitMetaListKeepsTheCommasOfAJSONValue(t *testing.T) {
	got := splitMetaList(`range={"in":1,"out":2},fps=24,aovs=["a","b"],note="x,y",quote="a\",b",z=1`)
	want := []string{`range={"in":1,"out":2}`, `fps=24`, `aovs=["a","b"]`, `note="x,y"`, `quote="a\",b"`, `z=1`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

func TestSnapshotParsesItsMeta(t *testing.T) {
	p := buildSnapshotArgParser()
	if err := p.Parse([]string{"seq/sh010/anim@branch=base", "v2", "--meta", `fps=25,range={"in":1,"out":2}`}); err != nil {
		t.Fatal(err)
	}
	got, err := metaFlags(p)
	if err != nil || len(got) != 2 || string(got["range"]) != `{"in":1,"out":2}` {
		t.Fatalf("got %v (%v)", got, err)
	}
	p = buildSnapshotArgParser()
	if err := p.Parse([]string{"seq/sh010/anim@branch=base", "v2"}); err != nil {
		t.Fatal(err)
	}
	if got, err := metaFlags(p); err != nil || got != nil {
		t.Fatalf("no meta given: got %v (%v)", got, err)
	}
}

func TestTagParsesItsMeta(t *testing.T) {
	p := buildTagArgParser()
	if err := p.Parse([]string{"seq/sh010/anim@branch=base", "review", "r1", "--meta", `note="ok",fps=25`}); err != nil {
		t.Fatal(err)
	}
	got, err := metaFlags(p)
	if err != nil || len(got) != 2 || string(got["note"]) != `"ok"` {
		t.Fatalf("got %v (%v)", got, err)
	}
}

func TestBranchAddParsesItsMeta(t *testing.T) {
	p := buildBranchAddArgParser()
	if err := p.Parse([]string{"seq/sh010/anim@branch=base", "wip", "lookdev", "--meta", "fps=25"}); err != nil {
		t.Fatal(err)
	}
	got, err := metaFlags(p)
	if err != nil || len(got) != 1 || string(got["fps"]) != `25` || len(p.GetVariadic("names")) != 2 {
		t.Fatalf("got %v (%v), names %v", got, err, p.GetVariadic("names"))
	}
}

func TestAddParsesItsMeta(t *testing.T) {
	p := buildAddArgParser()
	if err := p.Parse([]string{"seq/sh010/anim", "--meta", `range={"in":1,"out":2}`}); err != nil {
		t.Fatal(err)
	}
	got, err := metaFlags(p)
	if err != nil || len(got) != 1 || string(got["range"]) != `{"in":1,"out":2}` {
		t.Fatalf("got %v (%v)", got, err)
	}
}

func TestParseLineageTakesANumberOrAll(t *testing.T) {
	for in, want := range map[string]int{"": 0, "1": 1, "3": 3, "all": -1} {
		if got, err := parseLineage(in); err != nil || got != want {
			t.Errorf("%q: got %d (%v), want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "-1", "two"} {
		if _, err := parseLineage(in); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}
