package vit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/types"
)

const recipeAddTask = `recipe "add_task" {
    vit_api = 1,
    doc = "A task asset of a shot.",
    input = { sequence = str { pattern = "seq%d%d" }, task = enum { "anim", "lgt" } },
    attr = { seq = "$sequence", task = "$task" },
    asset_path = ":/$seq/$task",
}`

const recipeAddProp = `recipe "add_prop" {
    vit_api = 1,
    input = { name = str {} },
    asset_path = ":/lib/prop/$name",
}`

// A recipe is read from any path a user gives: absolute, relative to the working directory, or from the
// repo root; a folder lists its .lua files, an unreadable one with why, sorted.
func TestRecipeLsReadsARecipeFromAPath(t *testing.T) {
	env := newLocksEnv(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "add_task.lua"), recipeAddTask)
	writeFile(t, filepath.Join(dir, "add_prop.lua"), recipeAddProp)
	writeFile(t, filepath.Join(dir, "broken.lua"), `recipe "broken" { }`)
	writeFile(t, filepath.Join(dir, "notes.txt"), "not a recipe")
	writeFile(t, filepath.Join(env.repoPath, "recipes", "add_task.lua"), recipeAddTask)

	isOneRecipe := func(label, path, wantFrom string, inRepo bool) {
		t.Helper()
		c := ctx()
		if inRepo {
			c = fsutil.WithWorkDir(c, env.repoPath)
		}
		r, err := env.client.RecipeLs(c, path)
		if err != nil || len(r.Recipes) != 1 || r.Recipes[0].Recipe.Name != "add_task" || r.Recipes[0].From != wantFrom {
			t.Errorf("%s: %+v (%v), want add_task from %s", label, r, err, wantFrom)
		}
	}
	isOneRecipe("an absolute path", filepath.Join(dir, "add_task.lua"), filepath.Join(dir, "add_task.lua"), false)
	isOneRecipe("a relative path", filepath.Join("recipes", "add_task.lua"), filepath.Join(env.repoPath, "recipes", "add_task.lua"), true)
	isOneRecipe("a path from the repo root", ":/recipes/add_task.lua", filepath.Join(env.repoPath, "recipes", "add_task.lua"), true)

	folder := must(env.client.RecipeLs(ctx(), dir))
	var listed []string
	for _, l := range folder.Recipes {
		listed = append(listed, filepath.Base(l.From))
	}
	if !slices.Equal(listed, []string{"add_prop.lua", "add_task.lua", "broken.lua"}) || folder.Recipes[2].Error == "" || folder.Recipes[2].Recipe != nil {
		t.Errorf("a folder: %+v", folder.Recipes)
	}
	if lines := folder.ToStringSlice(); !slices.Contains(lines, "  task       enum  anim | lgt") || !slices.Contains(lines, "  sequence   str   seq%d%d") {
		t.Errorf("ls reads %q", lines)
	}

	if _, err := env.client.RecipeLs(ctx(), filepath.Join(dir, "broken.lua")); !types.IsErrCode(err, types.ErrRecipe) {
		t.Errorf("a broken recipe: %v, want %s", err, types.ErrRecipe)
	}
	if _, err := env.client.RecipeLs(ctx(), filepath.Join(dir, "none.lua")); !types.IsErrCode(err, types.ErrPathNotFound) {
		t.Errorf("no recipe: %v, want %s", err, types.ErrPathNotFound)
	}
}

// A recipe is read from an asset of recipes by a ref: a subasset (#), a file (::) or the whole object, a
// floating tag pinned to its version in where it was read.
func TestRecipeLsReadsARecipeFromARef(t *testing.T) {
	env := newLocksEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "add_task.lua"), recipeAddTask)
	writeFile(t, filepath.Join(src, "add_prop.lua"), recipeAddProp)
	must(env.client.Add(ctx(), env.abs("lib/recipes"), types.AddRequest{
		Src:       src,
		Subassets: types.SubassetRules{{Name: "{recipe}", Template: "{recipe}.lua"}},
	}))
	must(env.client.Tag(ctx(), env.branch("lib/recipes"), types.TagRequest{Family: "approved"}))
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)

	for ref, wantFrom := range map[string]string{
		":/lib/recipes@tag=approved#add_task":      "lib/recipes@tag=approved@name=001#add_task",
		":/lib/recipes@tag=approved::add_task.lua": "lib/recipes@tag=approved@name=001::add_task.lua",
	} {
		r, err := env.client.RecipeLs(inRepo, ref)
		if err != nil || len(r.Recipes) != 1 || r.Recipes[0].Recipe.Name != "add_task" || r.Recipes[0].From != wantFrom {
			t.Errorf("%s: %+v (%v), want add_task from %s", ref, r, err, wantFrom)
		}
	}
	object := must(env.client.RecipeLs(inRepo, ":/lib/recipes@tag=approved"))
	var from []string
	for _, l := range object.Recipes {
		from = append(from, l.From)
	}
	want := []string{"lib/recipes@tag=approved@name=001::add_prop.lua", "lib/recipes@tag=approved@name=001::add_task.lua"}
	if !slices.Equal(from, want) {
		t.Errorf("the object's recipes: %v, want %v", from, want)
	}
	if _, err := env.client.RecipeLs(inRepo, ":/lib/recipes@tag=approved#add_shot"); !types.IsErrCode(err, types.ErrPathNotFound) {
		t.Errorf("an unknown subasset: %v, want %s", err, types.ErrPathNotFound)
	}
}

// recipe run --dry-run gives the asset a recipe plans from its inputs and where the recipe was read, and
// bad inputs are refused.
func TestRecipeRunPlansTheAssetOfARecipe(t *testing.T) {
	env := newLocksEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "add_task.lua"), recipeAddTask)
	must(env.client.Add(ctx(), env.abs("lib/recipes"), types.AddRequest{Src: src}))
	must(env.client.Tag(ctx(), env.branch("lib/recipes"), types.TagRequest{Family: "approved"}))
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	inputs := map[string]string{"sequence": "seq10", "task": "lgt"}

	run := must(env.client.RecipeRun(inRepo, ":/lib/recipes@tag=approved::add_task.lua", types.RecipeRunRequest{Inputs: inputs, DryRun: true}))
	isPlanned := len(run.Plans) == 1 && run.Plans[0].Plan.AssetPath == ":/seq10/lgt" && run.Plans[0].Plan.Attrs["task"] == "lgt" &&
		run.Plans[0].From == "lib/recipes@tag=approved@name=001::add_task.lua"
	if !isPlanned || !slices.Contains(run.ToStringSlice(), "    add        :/seq10/lgt") {
		t.Errorf("the plans: %+v, reads %q", run.Plans, run.ToStringSlice())
	}

	file := filepath.Join(src, "add_task.lua")
	bad := map[string]string{"sequence": "seq10", "task": "paint"}
	if _, err := env.client.RecipeRun(ctx(), file, types.RecipeRunRequest{Inputs: bad, DryRun: true}); !types.IsErrCode(err, types.ErrRecipe) {
		t.Errorf("a bad input: %v, want %s", err, types.ErrRecipe)
	}
}

// recipe run does a recipe's plan in one transaction: the asset with its attributes, branches, typed meta
// and where the recipe was read, its source, its product; an optional source that does not resolve is
// skipped. Run again with on_exists skip, it adds nothing twice; with fail, it is refused; a plan with a
// missing source creates nothing.
func TestRecipeRunDoesItsPlanInOneTransaction(t *testing.T) {
	env := newLocksEnv(t)
	env.add("lib/anim")
	scene := t.TempDir()
	writeFile(t, filepath.Join(scene, "scene.ma"), "scene")
	recipeFile := func(onExists, sources string) string {
		path := filepath.Join(t.TempDir(), "add_task.lua")
		writeFile(t, path, `recipe "add_task" {
    vit_api = 1,
    input = { sequence = str {}, task = enum { "anim", "lgt" } },
    attr = { seq = "$sequence", task = "$task" },
    asset_path = ":/$seq/$task",
    src = "`+filepath.ToSlash(scene)+`",
    message = "created by add_task",
    branches = { "base", "wip" },
    meta = { fps = 24 },
    subassets = { "scene[primary]=scene.ma" },
    sources = { `+sources+` },
    products = { { name = "render", target = ":/products/$seq/$task/render" } },
    on_exists = "`+onExists+`",
}`)
		return path
	}
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	run := func(file string) (*types.RecipeRunResult, error) {
		return env.client.RecipeRun(inRepo, file, types.RecipeRunRequest{Inputs: map[string]string{"sequence": "seq10", "task": "lgt"}})
	}
	statuses := func(r *types.RecipeRunResult) []string {
		var out []string
		for _, s := range r.Steps {
			out = append(out, s.Op+" "+string(s.Status))
		}
		return out
	}
	sources := `{ ref = ":/lib/anim@branch=base", name = "anim" }, { ref = ":/lib/missing@tag=approved", name = "rig", optional = true }`
	skip := recipeFile("skip", sources)

	first := must(run(skip))
	want := []string{"add done", "source add done", "source add skipped", "product add done"}
	if !slices.Equal(statuses(first), want) {
		t.Errorf("the first run: %v, want %v", statuses(first), want)
	}
	lgt := must(env.client.Ls(ctx(), env.abs("seq10/lgt"), types.LsRequest{}))
	if !slices.Contains(lgt.Branches, "wip") || len(lgt.Subassets) != 1 {
		t.Errorf("the asset: branches %v, subasset rules %v", lgt.Branches, lgt.Subassets)
	}
	branch := must(env.client.Ls(ctx(), env.branch("seq10/lgt"), types.LsRequest{}))
	if len(branch.Object.Dependencies.Edges) != 2 {
		t.Errorf("the branch's source and product: %+v", branch.Object.Dependencies.Edges)
	}
	ws := must(env.client.Ls(ctx(), env.branch("seq10/lgt"), types.LsRequest{Path: true})).AbsPath
	for _, presented := range []string{"scene.ma", "anim", "render"} {
		if _, err := os.Lstat(filepath.Join(ws, presented)); err != nil {
			t.Errorf("not presented in the workspace: %s (%v)", presented, err)
		}
	}
	meta := must(env.client.MetaLs(ctx(), env.branch("seq10/lgt"))).Meta
	if string(meta["fps"]) != "24" || !strings.Contains(string(meta["recipe"]), `"name":"add_task"`) {
		t.Errorf("the meta: %s", meta)
	}

	again := must(run(skip))
	want = []string{"add skipped", "source add skipped", "source add skipped", "product add skipped"}
	if !slices.Equal(statuses(again), want) {
		t.Errorf("run again: %v, want %v", statuses(again), want)
	}
	if _, err := run(recipeFile("fail", sources)); !types.IsErrCode(err, types.ErrRecipe) {
		t.Errorf("run again with on_exists fail: %v, want %s", err, types.ErrRecipe)
	}

	missing := recipeFile("skip", `{ ref = ":/lib/missing@tag=approved", name = "rig" }`)
	_, err := env.client.RecipeRun(inRepo, missing, types.RecipeRunRequest{Inputs: map[string]string{"sequence": "seq20", "task": "lgt"}})
	if err == nil {
		t.Error("a missing source was taken")
	}
	if _, err := env.client.Ls(ctx(), env.abs("seq20/lgt"), types.LsRequest{}); err == nil {
		t.Error("a refused recipe created its asset")
	}
}

// Recipes call recipes: a sequence calls its shots, a shot its departments, a department the generic add
// of an asset, whose source depends on its DCC; the department after another sources it, created earlier
// in the same run. The whole tree runs in one transaction; called by name, a recipe is found next to its
// caller, in the same version of an asset of recipes; a recipe calling itself is refused.
func TestRecipesCallRecipes(t *testing.T) {
	env := newLocksEnv(t)
	env.add("lib/templates/maya")
	env.add("lib/templates/houdini")
	scene := t.TempDir()
	writeFile(t, filepath.Join(scene, "scene"), "scene")
	recipes := t.TempDir()
	writeFile(t, filepath.Join(recipes, "add_asset.lua"), `recipe "add_asset" {
    vit_api = 1,
    input = { path = str {}, dcc = enum { "maya", "houdini" }, task = str {}, after = str { optional = true } },
    attr = { task = "$task", dcc = "$dcc" },
    asset_path = ":/$path",
    src = "`+filepath.ToSlash(scene)+`",
    sources = function(i)
        local out = { { ref = ":/lib/templates/" .. i.dcc .. "@branch=base", name = "template" } }
        if i.after ~= "" then out[#out + 1] = { ref = ":/" .. i.after .. "@branch=base", name = "upstream" } end
        return out
    end,
    on_exists = "skip",
}`)
	writeFile(t, filepath.Join(recipes, "add_anim.lua"), `recipe "add_anim" {
    vit_api = 1,
    input = { seq = str {}, shot = int {} },
    children = { { recipe = "add_asset", input = { path = "$seq/sh${shot:03}/anim", dcc = "maya", task = "anim" } } },
}`)
	writeFile(t, filepath.Join(recipes, "add_lgt.lua"), `recipe "add_lgt" {
    vit_api = 1,
    input = { seq = str {}, shot = int {} },
    children = { { recipe = "add_asset", input = { path = "$seq/sh${shot:03}/lgt", dcc = "houdini", task = "lgt", after = "$seq/sh${shot:03}/anim" } } },
}`)
	writeFile(t, filepath.Join(recipes, "add_shot.lua"), `recipe "add_shot" {
    vit_api = 1,
    input = { seq = str {}, shot = int {} },
    children = {
        { recipe = "add_anim", input = { seq = "$seq", shot = "$shot" } },
        { recipe = "add_lgt",  input = { seq = "$seq", shot = "$shot" } },
    },
}`)
	writeFile(t, filepath.Join(recipes, "add_seq.lua"), `recipe "add_seq" {
    vit_api = 1,
    input = { seq = str {}, shots = int {} },
    children = function(i)
        local out = {}
        for s = 1, tonumber(i.shots) do out[#out + 1] = { recipe = "add_shot", input = { seq = i.seq, shot = tostring(s * 10) } } end
        return out
    end,
}`)
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	inputs := map[string]string{"seq": "seq10", "shots": "3"}

	dry := must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_seq.lua"), types.RecipeRunRequest{Inputs: inputs, DryRun: true}))
	if len(dry.Plans) != 6 || strings.Join(dry.Plans[1].Chain, " > ") != "add_seq > add_shot > add_lgt > add_asset" {
		t.Errorf("the plans of a sequence of 3 shots: %d, the second's chain %v", len(dry.Plans), dry.Plans[1].Chain)
	}

	run := must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_seq.lua"), types.RecipeRunRequest{Inputs: inputs}))
	done := 0
	for _, s := range run.Steps {
		if s.Status == types.RecipeStepDone {
			done++
		}
	}
	if done != 6+6+3 {
		t.Errorf("%d steps done, want 6 adds, 6 templates, 3 upstreams: %+v", done, run.Steps)
	}
	lgt := must(env.client.Ls(ctx(), env.branch("seq10/sh020/lgt"), types.LsRequest{}))
	var names []string
	for _, e := range lgt.Object.Dependencies.Edges {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"template", "upstream"}) {
		t.Errorf("the lgt's sources: %v, want its houdini template and the anim before it", names)
	}
	var provenance map[string]string
	_ = json.Unmarshal(must(env.client.MetaLs(ctx(), env.branch("seq10/sh030/anim"))).Meta["recipe"], &provenance)
	if provenance["chain"] != "add_seq > add_shot > add_anim > add_asset" || provenance["name"] != "add_asset" {
		t.Errorf("the anim's recipe meta: %v", provenance)
	}

	again := must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_seq.lua"), types.RecipeRunRequest{Inputs: inputs}))
	for _, s := range again.Steps {
		if s.Status != types.RecipeStepSkipped {
			t.Errorf("a replay did %+v", s)
		}
	}

	writeFile(t, filepath.Join(recipes, "loop.lua"), `recipe "loop" { vit_api = 1, children = { { recipe = "loop" } } }`)
	writeFile(t, filepath.Join(recipes, "lost.lua"), `recipe "lost" { vit_api = 1, children = { { recipe = "nothing" } } }`)
	writeFile(t, filepath.Join(recipes, "typo.lua"), `recipe "typo" { vit_api = 1, children = { { recipie = "add_shot" } } }`)
	for _, bad := range []string{"loop.lua", "typo.lua"} {
		if _, err := env.client.RecipeRun(inRepo, filepath.Join(recipes, bad), types.RecipeRunRequest{DryRun: true}); !types.IsErrCode(err, types.ErrRecipe) {
			t.Errorf("%s: %v, want %s", bad, err, types.ErrRecipe)
		}
	}
	if _, err := env.client.RecipeRun(inRepo, filepath.Join(recipes, "lost.lua"), types.RecipeRunRequest{DryRun: true}); !types.IsErrCode(err, types.ErrPathNotFound) {
		t.Errorf("an unknown child: %v, want %s", err, types.ErrPathNotFound)
	}
}

// A recipe read in an asset of recipes calls, by name, the recipes of the same version of it.
func TestARecipeCallsTheRecipesOfItsVersion(t *testing.T) {
	env := newLocksEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "add_task.lua"), recipeAddTask)
	writeFile(t, filepath.Join(src, "add_two.lua"), `recipe "add_two" {
    vit_api = 1,
    children = {
        { recipe = "add_task", input = { sequence = "seq10", task = "anim" } },
        { recipe = "add_task", input = { sequence = "seq10", task = "lgt" } },
    },
}`)
	must(env.client.Add(ctx(), env.abs("lib/recipes"), types.AddRequest{Src: src}))
	must(env.client.Tag(ctx(), env.branch("lib/recipes"), types.TagRequest{Family: "approved"}))
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)

	dry := must(env.client.RecipeRun(inRepo, ":/lib/recipes@tag=approved::add_two.lua", types.RecipeRunRequest{DryRun: true}))
	if len(dry.Plans) != 2 || dry.Plans[0].From != "lib/recipes@tag=approved@name=001::add_task.lua" {
		t.Errorf("the plans: %+v", dry.Plans)
	}
}

// A recipe tags its asset once created, after its sources: a library character is created approved, its
// rig and surfacing sourcing the model's approved tag posed earlier in the same transaction, and a shot
// sources the approved rig. A replay tags nothing again.
func TestARecipeTagsItsAsset(t *testing.T) {
	env := newLocksEnv(t)
	seed := t.TempDir()
	writeFile(t, filepath.Join(seed, "scene"), "scene")
	recipes := t.TempDir()
	writeFile(t, filepath.Join(recipes, "add_asset.lua"), `recipe "add_asset" {
    vit_api = 1,
    input = { path = str {}, task = str {}, source = str { optional = true } },
    attr = { task = "$task" },
    asset_path = ":/$path",
    src = "`+filepath.ToSlash(seed)+`",
    sources = function(i)
        if i.source ~= "" then return { { ref = ":/" .. i.source .. "@tag=approved", name = ".src/upstream" } } end
    end,
    tags = { "approved" },
    on_exists = "skip",
}`)
	writeFile(t, filepath.Join(recipes, "add_lib.lua"), `recipe "add_lib" {
    vit_api = 1,
    input = { name = str {} },
    children = {
        { recipe = "add_asset", input = { path = "lib/char/$name/mod", task = "mod" } },
        { recipe = "add_asset", input = { path = "lib/char/$name/rig", task = "rig", source = "lib/char/$name/mod" } },
        { recipe = "add_asset", input = { path = "lib/char/$name/surf", task = "surf", source = "lib/char/$name/mod" } },
    },
}`)
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	approved := func(path string) *types.LsResult {
		t.Helper()
		r, err := env.client.Ls(ctx(), env.abs(path)+"@tag=approved", types.LsRequest{})
		if err != nil {
			t.Errorf("%s@tag=approved: %v", path, err)
			return nil
		}
		return r
	}

	must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_lib.lua"), types.RecipeRunRequest{Inputs: map[string]string{"name": "c01"}}))
	approved("lib/char/c01/mod")
	if rig := approved("lib/char/c01/rig"); rig != nil {
		edges := rig.Object.Dependencies.Edges
		if len(edges) != 1 || edges[0].Name != ".src/upstream" {
			t.Errorf("the approved rig's sources: %+v, want the model", edges)
		}
	}
	approved("lib/char/c01/surf")

	must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_asset.lua"), types.RecipeRunRequest{Inputs: map[string]string{"path": "seq10/sh010/layout", "task": "layout", "source": "lib/char/c01/rig"}}))
	approved("seq10/sh010/layout")

	again := must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_lib.lua"), types.RecipeRunRequest{Inputs: map[string]string{"name": "c01"}}))
	for _, s := range again.Steps {
		if s.Status != types.RecipeStepSkipped {
			t.Errorf("a replay did %+v", s)
		}
	}
}

// Lists go from the command line to the recipes they call: a sequence of the shots given, each with the
// tasks given.
func TestRecipesTakeLists(t *testing.T) {
	env := newLocksEnv(t)
	seed := t.TempDir()
	writeFile(t, filepath.Join(seed, "scene"), "scene")
	recipes := t.TempDir()
	writeFile(t, filepath.Join(recipes, "add_task.lua"), `recipe "add_task" {
    vit_api = 1,
    input = { path = str {} },
    asset_path = ":/$path",
    src = "`+filepath.ToSlash(seed)+`",
}`)
	writeFile(t, filepath.Join(recipes, "add_shot.lua"), `recipe "add_shot" {
    vit_api = 1,
    input = { seq = str {}, shot = int {}, tasks = list { enum { "layout", "anim", "lgt" } } },
    children = function(i)
        local out = {}
        for _, task in ipairs(i.tasks) do
            out[#out + 1] = { recipe = "add_task", input = { path = i.seq .. "/sh" .. string.format("%03d", tonumber(i.shot)) .. "/" .. task } }
        end
        return out
    end,
}`)
	writeFile(t, filepath.Join(recipes, "add_seq.lua"), `recipe "add_seq" {
    vit_api = 1,
    input = { seq = str {}, shots = list { int {} }, tasks = list { enum { "layout", "anim", "lgt" } } },
    children = function(i)
        local out = {}
        for _, shot in ipairs(i.shots) do
            out[#out + 1] = { recipe = "add_shot", input = { seq = i.seq, shot = shot, tasks = i.tasks } }
        end
        return out
    end,
}`)
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	run := must(env.client.RecipeRun(inRepo, filepath.Join(recipes, "add_seq.lua"), types.RecipeRunRequest{Inputs: map[string]string{"seq": "seq10", "shots": "10,20", "tasks": "anim,lgt"}}))
	var added []string
	for _, s := range run.Steps {
		added = append(added, s.Target)
	}
	want := []string{"seq10/sh010/anim", "seq10/sh010/lgt", "seq10/sh020/anim", "seq10/sh020/lgt"}
	if !slices.Equal(added, want) {
		t.Errorf("added %v, want %v", added, want)
	}
}
