package cli

import (
	"maps"
	"testing"
)

func TestParseAttrValues(t *testing.T) {
	got, err := parseAttrValues([]string{"task=mod", "omit=", "expr=a=b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"task": "mod", "omit": "", "expr": "a=b"}; !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for _, args := range [][]string{{"task"}, {"task=a", "task=b"}} {
		if _, err := parseAttrValues(args); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestAddParsesItsAttributes(t *testing.T) {
	p := buildAddArgParser()
	if err := p.Parse([]string{"seq/sh010/anim", "--attr", "task=anim,seq=10"}); err != nil {
		t.Fatal(err)
	}
	got, err := parseAttrValues(p.GetCommaString("attr"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"task": "anim", "seq": "10"}; !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
