package recipe

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vit/internal/types"
)

const addTask = `
-- a task asset of a shot
recipe "add_task" {
    vit_api = 1,
    doc = "A task asset of a shot, with its first sources.",

    input = {
        sequence = str  { pattern = "seq%d%d" },
        shot     = int  {},
        task     = enum { "anim", "lgt", "fx", "cmp" },
        name     = str  { default = "main" },
        src      = path { optional = true },
    },

    attr       = { seq = "$sequence", shot = "sh${shot:03}", task = "$task", name = "$name" },
    asset_path = ":/$seq/$shot/$task/$name",
}
`

// A recipe declares its name, doc and inputs, sorted by name.
func TestARecipeDescribesItself(t *testing.T) {
	r, err := Describe(context.Background(), "add_task.lua", []byte(addTask))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, in := range r.Inputs {
		names = append(names, in.Name+":"+string(in.Type))
	}
	want := []string{"name:str", "sequence:str", "shot:int", "src:path", "task:enum"}
	if r.Name != "add_task" || !strings.HasPrefix(r.Doc, "A task asset") || !slices.Equal(names, want) {
		t.Errorf("%s %q %v, want add_task and %v", r.Name, r.Doc, names, want)
	}
	task := r.Inputs[4]
	if !slices.Equal(task.Values, []string{"anim", "lgt", "fx", "cmp"}) || r.Inputs[0].Default != "main" || !r.Inputs[3].Optional {
		t.Errorf("inputs: %+v", r.Inputs)
	}
}

// A recipe that cannot be read is refused with what is wrong: no recipe, two, a field unknown, another
// API, a syntax error, an input that is not one, and what the sandbox does not allow (files, processes,
// endless loops).
func TestARecipeIsRefusedWhenItCannotBeRead(t *testing.T) {
	recipe := func(body string) string { return `recipe "r" { vit_api = 1, asset_path = ":/a", ` + body + ` }` }
	cases := map[string]string{
		"no recipe":        `local x = 1`,
		"two recipes":      recipe(``) + "\n" + recipe(``),
		"an unknown field": recipe(`asset_pth = ":/b"`),
		"another API":      `recipe "r" { vit_api = 2, asset_path = ":/a" }`,
		"no API":           `recipe "r" { asset_path = ":/a" }`,
		"a syntax error":   recipe(`src = `),
		"an input as text": recipe(`input = { x = "str" }`),
		"an empty enum":    recipe(`input = { x = enum {} }`),
		"a file read":      `local f = io.open("/etc/hosts")` + "\n" + recipe(``),
		"a process":        `os.execute("true")` + "\n" + recipe(``),
		"a file loaded":    `dofile("/etc/hosts")` + "\n" + recipe(``),
		"an endless loop":  `while true do end`,
	}
	for label, source := range cases {
		if _, err := Describe(context.Background(), "r.lua", []byte(source)); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrRecipe)
		}
	}
}
