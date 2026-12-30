package vit

import (
	"path/filepath"
	"slices"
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

// recipe run --dry-run gives the asset a recipe plans from its inputs and where the recipe was read; a
// run that is not a dry run is not there yet, and bad inputs are refused.
func TestRecipeRunPlansTheAssetOfARecipe(t *testing.T) {
	env := newLocksEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "add_task.lua"), recipeAddTask)
	must(env.client.Add(ctx(), env.abs("lib/recipes"), types.AddRequest{Src: src}))
	must(env.client.Tag(ctx(), env.branch("lib/recipes"), types.TagRequest{Family: "approved"}))
	inRepo := fsutil.WithWorkDir(ctx(), env.repoPath)
	inputs := map[string]string{"sequence": "seq10", "task": "lgt"}

	run := must(env.client.RecipeRun(inRepo, ":/lib/recipes@tag=approved::add_task.lua", types.RecipeRunRequest{Inputs: inputs, DryRun: true}))
	isPlanned := run.Plan.AssetPath == ":/seq10/lgt" && run.Plan.Attrs["task"] == "lgt" && run.From == "lib/recipes@tag=approved@name=001::add_task.lua"
	if !isPlanned || !slices.Contains(run.ToStringSlice(), "  add        :/seq10/lgt") {
		t.Errorf("the plan: %+v from %s, reads %q", run.Plan, run.From, run.ToStringSlice())
	}

	file := filepath.Join(src, "add_task.lua")
	if _, err := env.client.RecipeRun(ctx(), file, types.RecipeRunRequest{Inputs: inputs}); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("a run that is not a dry run: %v, want %s", err, types.ErrInvalidInut)
	}
	bad := map[string]string{"sequence": "seq10", "task": "paint"}
	if _, err := env.client.RecipeRun(ctx(), file, types.RecipeRunRequest{Inputs: bad, DryRun: true}); !types.IsErrCode(err, types.ErrRecipe) {
		t.Errorf("a bad input: %v, want %s", err, types.ErrRecipe)
	}
}
