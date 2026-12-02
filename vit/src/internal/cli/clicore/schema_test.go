package clicore

import (
	"encoding/json"
	"testing"
)

type schemaTestResult struct {
	Name  string                     `json:"name"`
	Meta  map[string]json.RawMessage `json:"meta,omitempty"`
	Items []*schemaTestItem          `json:"items"`
	Skip  string                     `json:"-"`
}

type schemaTestItem struct {
	Size int64 `json:"size"`
}

func TestBuildSchemaDescribesCommandsAndTheirResults(t *testing.T) {
	p := NewArgParser("set", []string{"ref"}, nil)
	_ = p.AddArgString("meta-file", "", "a JSON file")
	_ = p.AddVariadic("values", "key=value")
	tree := &CmdTree{SubCommands: map[string]*CmdTree{
		"meta": {SubCommands: map[string]*CmdTree{
			"set": {Description: "Set meta", Run: rustTestRun, ArgParser: p, ResultType: schemaTestResult{}},
		}},
	}}

	s, err := tree.BuildSchema()
	if err != nil {
		t.Fatal(err)
	}

	c := s.Commands[0]
	if c.Command != "meta set" || c.Result != "schemaTestResult" || len(c.Args) != 2 || !c.Args[0].Required ||
		c.Args[1].Required || !c.Args[1].Variadic || len(c.Flags) != 1 || c.Flags[0].Name != "meta-file" {
		t.Fatalf("command = %+v", c)
	}
	want := map[string]string{"name": "string", "meta": "map<string,json>", "items": "list<schemaTestItem?>"}
	got := s.Types["schemaTestResult"]
	if len(got) != len(want) {
		t.Fatalf("fields = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
	if s.Types["schemaTestItem"]["size"] != "int" {
		t.Errorf("nested type = %v", s.Types["schemaTestItem"])
	}
}
