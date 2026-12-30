package vit

import (
	"context"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/recipe"
	"vit/internal/types"
)

// RecipeLs reads the recipes at path: a recipe file, or every .lua file of a folder or of an object's
// folder. path is a file or folder path (absolute, relative, or from the repo root, :/), or the ref of an
// object or of a part of one (ref#name, ref::path), read where ls --path finds it.
func (c *Client) RecipeLs(ctx context.Context, path string) (*types.RecipeLsResult, error) {
	c.logger.Info("RecipeLs", "path", path)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	abs, from, err := c.userPathOf(ctx, path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, newErrNoRecipe(path)
	}
	if !info.IsDir() {
		read, err := readRecipe(ctx, abs, from)
		if err != nil {
			return nil, err
		}
		return &types.RecipeLsResult{Recipes: []types.RecipeListed{*read}}, nil
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, newErrNoRecipe(path)
	}
	result := &types.RecipeLsResult{}
	for _, e := range entries {
		isRecipeFile := !e.IsDir() && strings.HasSuffix(e.Name(), ".lua")
		if !isRecipeFile {
			continue
		}
		fileFrom := fsutil.PathOS(abs, e.Name())
		isNamedByRef := from != abs
		if isNamedByRef {
			fileFrom = from + "::" + e.Name()
		}
		read, err := readRecipe(ctx, fsutil.PathOS(abs, e.Name()), fileFrom)
		if err != nil {
			read = &types.RecipeListed{From: fileFrom, Error: errorMessage(err)}
		}
		result.Recipes = append(result.Recipes, *read)
	}
	slices.SortFunc(result.Recipes, func(a, b types.RecipeListed) int { return strings.Compare(a.From, b.From) })
	return result, nil
}

// RecipeRun runs the recipe at path (named as for RecipeLs) with its inputs: the recipe plans the asset
// to add. DryRun gives the plan and does nothing; running it is not there yet.
func (c *Client) RecipeRun(ctx context.Context, path string, req types.RecipeRunRequest) (*types.RecipeRunResult, error) {
	c.logger.Info("RecipeRun", "path", path, "dryRun", req.DryRun)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	if !req.DryRun {
		return nil, types.NewVitError(
			types.ErrInvalidInut,
			[]string{"recipe run only plans for now: give --dry-run"},
			[]any{"recipe", path},
		)
	}
	abs, from, err := c.userPathOf(ctx, path)
	if err != nil {
		return nil, err
	}
	source, err := os.ReadFile(abs)
	if err != nil {
		return nil, newErrNoRecipe(path)
	}
	plan, err := recipe.Plan(ctx, from, source, req.Inputs)
	if err != nil {
		return nil, err
	}
	return &types.RecipeRunResult{From: from, Plan: plan, DryRun: req.DryRun}, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// userPathOf is the absolute path of a file or folder a user names, and how to name it back (from): a
// path, absolute, relative or from the repo root, is itself; the ref of an object or of a part of one is
// where ls --path finds it, named by its ref pinned to its version.
func (c *Client) userPathOf(ctx context.Context, path string) (string, string, error) {
	isRef := strings.Contains(path, "@") || types.HasInner(path)
	if !isRef {
		abs, err := resolveUserPath(ctx, path)
		return abs, abs, err
	}
	var found *types.LsResult
	err := c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, p string) error {
		r, err := lsObject(ctx, opctx, p, types.LsRequest{Path: true})
		if err != nil {
			return err
		}
		found, err = onlyPath(r)
		return err
	})
	if err != nil {
		return "", "", err
	}
	return found.AbsPath, found.Path, nil
}

// readRecipe reads the recipe file at abs for what it declares.
func readRecipe(ctx context.Context, abs, from string) (*types.RecipeListed, error) {
	source, err := os.ReadFile(abs)
	if err != nil {
		return nil, newErrNoRecipe(from)
	}
	r, err := recipe.Describe(ctx, from, source)
	if err != nil {
		return nil, err
	}
	return &types.RecipeListed{From: from, Recipe: r}, nil
}

// errorMessage is what an error says, without its code and details.
func errorMessage(err error) string {
	if vitErr, isVitErr := err.(*types.VitError); isVitErr && len(vitErr.Message) > 0 {
		return strings.Join(vitErr.Message, " ")
	}
	return err.Error()
}

func newErrNoRecipe(path string) error {
	return types.NewVitError(types.ErrPathNotFound, []string{"no recipe or folder of recipes at " + path}, []any{"path", path})
}
