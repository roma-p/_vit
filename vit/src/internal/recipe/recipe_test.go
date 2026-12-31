package recipe

import (
	"context"
	"encoding/json"
	"reflect"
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
    src        = "$src",
    message    = "created by add_task, 100$$ $task",
    branches   = { "base", "wip" },
    meta       = { fps = 23.976, colorspace = "acescg", approved = false, range = { start = 1001, stop = 1100 }, aovs = { "beauty", "$task" } },

    sources = function(i)
        if i.task == "lgt" or i.task == "cmp" then
            return { { ref = ":/$seq/$shot/anim/main@tag=approved", name = "anim" } }
        end
    end,
    products = { { name = "render", target = ":/products/$seq/$shot/$task/render" } },

    storage   = { out = "render_data", hip_cache = "volatile", ["out/tmp"] = "volatile" },
    subassets = { "aov_{aov}[preview]=out/$shot/{aov}/{aov}.####.exr" },
    on_exists = "skip",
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

// A recipe's plan: the attributes from the inputs, the path from the attributes, every string with its
// variables replaced, a field computed by its function, the storage sorted so a deeper path wins.
func TestARecipePlansTheAssetFromItsInputs(t *testing.T) {
	plan, err := Plan(context.Background(), "add_task.lua", []byte(addTask), map[string]string{
		"sequence": "seq10", "shot": "20", "task": "lgt",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &types.RecipePlan{
		Recipe:    "add_task",
		AssetPath: ":/seq10/sh020/lgt/main",
		Attrs:     map[string]string{"seq": "seq10", "shot": "sh020", "task": "lgt", "name": "main"},
		Message:   "created by add_task, 100$ lgt",
		Branches:  []string{"base", "wip"},
		Meta: map[string]json.RawMessage{
			"fps": json.RawMessage(`23.976`), "colorspace": json.RawMessage(`"acescg"`), "approved": json.RawMessage(`false`),
			"range": json.RawMessage(`{"start":1001,"stop":1100}`), "aovs": json.RawMessage(`["beauty","lgt"]`),
		},
		Sources:   []types.RecipePlanSource{{Ref: ":/seq10/sh020/anim/main@tag=approved", Name: "anim"}},
		Products:  []types.RecipePlanProduct{{Name: "render", Target: ":/products/seq10/sh020/lgt/render"}},
		Storage:   []string{"hip_cache=volatile", "out=render_data", "out/tmp=volatile"},
		Subassets: []string{"aov_{aov}[preview]=out/sh020/{aov}/{aov}.####.exr"},
		OnExists:  types.RecipeOnExistsSkip,
	}
	if !reflect.DeepEqual(plan, want) {
		t.Errorf("plan\n%+v\nwant\n%+v", plan, want)
	}

	anim, err := Plan(context.Background(), "add_task.lua", []byte(addTask), map[string]string{"sequence": "seq10", "shot": "20", "task": "anim"})
	if err != nil || len(anim.Sources) != 0 {
		t.Errorf("an anim task's sources: %+v (%v), want none", anim, err)
	}
}

// Inputs are checked: none unknown, the required given, each of its type.
func TestARecipeRefusesBadInputs(t *testing.T) {
	good := map[string]string{"sequence": "seq10", "shot": "20", "task": "lgt"}
	cases := map[string]map[string]string{
		"an unknown input":      {"shto": "20"},
		"a required one absent": {"sequence": ""},
		"an enum out of it":     {"task": "paint"},
		"a pattern unmatched":   {"sequence": "sq10"},
		"a pattern half":        {"sequence": "seq10b"},
		"an int not one":        {"shot": "sh20"},
	}
	for label, change := range cases {
		inputs := map[string]string{}
		for k, v := range good {
			inputs[k] = v
		}
		for k, v := range change {
			if v == "" {
				delete(inputs, k)
				continue
			}
			inputs[k] = v
		}
		if _, err := Plan(context.Background(), "add_task.lua", []byte(addTask), inputs); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrRecipe)
		}
	}
}

// A recipe that cannot be read is refused with what is wrong: no recipe, two, a field unknown, another
// API, a syntax error, a variable unknown, and what the sandbox does not allow (files, processes, endless
// loops).
func TestARecipeIsRefusedWhenItCannotBeRead(t *testing.T) {
	recipe := func(body string) string { return `recipe "r" { vit_api = 1, asset_path = ":/a", ` + body + ` }` }
	cases := map[string]string{
		"no recipe":           `local x = 1`,
		"two recipes":         recipe(``) + "\n" + recipe(``),
		"an unknown field":    recipe(`asset_pth = ":/b"`),
		"another API":         `recipe "r" { vit_api = 2, asset_path = ":/a" }`,
		"no API":              `recipe "r" { asset_path = ":/a" }`,
		"a syntax error":      recipe(`src = `),
		"an unknown var":      recipe(`src = "$nothing"`),
		"a $ alone":           recipe(`src = "a $ b"`),
		"a bad format":        recipe(`attr = { a = "${x:3}" }, input = { x = int {} }`),
		"an input as text":    recipe(`input = { x = "str" }`),
		"an empty enum":       recipe(`input = { x = enum {} }`),
		"a file read":         `local f = io.open("/etc/hosts")` + "\n" + recipe(``),
		"a process":           `os.execute("true")` + "\n" + recipe(``),
		"a file loaded":       `dofile("/etc/hosts")` + "\n" + recipe(``),
		"an endless loop":     `while true do end`,
		"a field's error":     recipe(`src = function(i) error("boom") end`),
		"a source with none":  recipe(`sources = { { ref = ":/x@tag=a" } }`),
		"an on_exists":        recipe(`on_exists = "replace"`),
		"a product with none": recipe(`products = { { name = "render" } }`),
		"no asset_path":       `recipe "r" { vit_api = 1 }`,
		"an empty part":       `recipe "r" { vit_api = 1, input = { v = str { optional = true } }, asset_path = ":/seq10/$v/lgt" }`,
		"a meta not JSON":     recipe(`meta = { f = function() end }`),
		"an empty end":        `recipe "r" { vit_api = 1, input = { v = str { optional = true } }, asset_path = ":/seq10/lgt/$v" }`,
	}
	for label, source := range cases {
		inputs := map[string]string{}
		if label == "a bad format" {
			inputs["x"] = "3"
		}
		if _, err := Plan(context.Background(), "r.lua", []byte(source), inputs); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrRecipe)
		}
	}
}

const addSeq = `recipe "add_seq" {
    vit_api = 1,
    input = {
        seq   = str {},
        shots = list { int {} },
        tasks = list { enum { "layout", "anim", "lgt" }, default = "layout,lgt" },
        notes = list { str { pattern = "%a+" }, optional = true },
    },
    attr = { shots = "$shots" },
    children = function(i)
        local out = {}
        for _, shot in ipairs(i.shots) do
            out[#out + 1] = { recipe = "add_shot", input = { seq = i.seq, shot = shot, tasks = i.tasks } }
        end
        return out
    end,
}`

// A list input takes comma-separated items, each of its item type: a Lua list in a function, joined in
// a string, given to a child as a list.
func TestARecipeTakesListInputs(t *testing.T) {
	described, err := Describe(context.Background(), "add_seq.lua", []byte(addSeq))
	if err != nil {
		t.Fatal(err)
	}
	if shots := described.Inputs[2]; shots.Name != "shots" || shots.Type != types.RecipeInputList || shots.Item != types.RecipeInputInt {
		t.Errorf("the shots input: %+v", shots)
	}

	plan, err := Plan(context.Background(), "add_seq.lua", []byte(addSeq), map[string]string{"seq": "seq10", "shots": "10, 20,30"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Children) != 3 || plan.Children[1].Input["shot"] != "20" || plan.Children[0].Input["tasks"] != "layout,lgt" {
		t.Errorf("the children: %+v", plan.Children)
	}
	if plan.Attrs["shots"] != "10,20,30" {
		t.Errorf("$shots: %q, want the list joined", plan.Attrs["shots"])
	}

	for label, inputs := range map[string]map[string]string{
		"an item not of its type": {"seq": "seq10", "shots": "10,sh20"},
		"an item out of its enum": {"seq": "seq10", "shots": "10", "tasks": "layout,paint"},
		"a required list empty":   {"seq": "seq10", "shots": " , "},
		"an item not its pattern": {"seq": "seq10", "shots": "10", "notes": "ok,n0t"},
	} {
		if _, err := Plan(context.Background(), "add_seq.lua", []byte(addSeq), inputs); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrRecipe)
		}
	}
	for label, source := range map[string]string{
		"a list of lists": `recipe "r" { vit_api = 1, asset_path = ":/a", input = { x = list { list { int {} } } } }`,
		"a list of none":  `recipe "r" { vit_api = 1, asset_path = ":/a", input = { x = list {} } }`,
	} {
		if _, err := Describe(context.Background(), "r.lua", []byte(source)); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrRecipe)
		}
	}
}
