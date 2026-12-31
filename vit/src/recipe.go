package vit

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/recipe"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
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

// RecipeRun runs the recipe at path (named as for RecipeLs) with its inputs: the recipe plans its asset,
// its sources and its products, then the recipes it calls (children), depth first, each with the inputs
// it is given; all of it is done in one transaction, all or nothing. DryRun gives the plans and does
// nothing.
func (c *Client) RecipeRun(ctx context.Context, path string, req types.RecipeRunRequest) (*types.RecipeRunResult, error) {
	c.logger.Info("RecipeRun", "path", path, "dryRun", req.DryRun)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	top, err := c.recipeFileAt(ctx, path)
	if err != nil {
		return nil, err
	}
	calls, err := c.expandRecipe(ctx, top, req.Inputs, nil, nil)
	if err != nil {
		return nil, err
	}
	result := &types.RecipeRunResult{From: top.from, DryRun: req.DryRun}
	for _, call := range calls {
		result.Plans = append(result.Plans, types.RecipeRunPlan{Chain: call.chain, From: call.file.from, Plan: call.plan})
	}
	if req.DryRun {
		return result, nil
	}
	if result.Steps, err = c.runRecipeCalls(ctx, calls); err != nil {
		return nil, err
	}
	return result, nil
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

// maxRecipeDepth bounds how deep recipes call recipes.
const maxRecipeDepth = 16

// recipeFile is a recipe file: where it is, how it is named back (from), and, read in an object (an asset
// of recipes at a version), that object's ref and folder, where the recipes it calls by name are.
type recipeFile struct {
	abs        string
	from       string
	objectRef  string
	objectRoot string
}

// recipeCall is a recipe of a run that has an asset: the chain of recipes that called it, where it was
// read, and its plan.
type recipeCall struct {
	chain []string
	file  recipeFile
	plan  *types.RecipePlan
}

// recipeFileAt finds the recipe file at path, as RecipeLs does.
func (c *Client) recipeFileAt(ctx context.Context, path string) (recipeFile, error) {
	abs, from, err := c.userPathOf(ctx, path)
	if err != nil {
		return recipeFile{}, err
	}
	file := recipeFile{abs: abs, from: from}
	isInObject := from != abs
	if !isInObject {
		return file, nil
	}
	objectPath := path
	if i := strings.IndexAny(objectPath, "#"); i >= 0 {
		objectPath = objectPath[:i]
	}
	objectPath, _, _ = strings.Cut(objectPath, "::")
	root, objectRef, err := c.userPathOf(ctx, objectPath)
	if err != nil {
		return recipeFile{}, err
	}
	file.objectRef, file.objectRoot = objectRef, root
	return file, nil
}

// child finds a recipe this one calls: a name is a recipe next to it (name.lua in its folder, of the same
// object version); a ref or a path from the repo root is found as any recipe.
func (c *Client) child(ctx context.Context, f recipeFile, name string) (recipeFile, error) {
	isElsewhere := strings.HasPrefix(name, ":/") || fsutil.IsAbsOS(name) || strings.Contains(name, "@") || types.HasInner(name)
	if isElsewhere {
		return c.recipeFileAt(ctx, name)
	}
	if !strings.HasSuffix(name, ".lua") {
		name += ".lua"
	}
	abs := fsutil.PathOS(fsutil.DirOS(f.abs), name)
	if f.objectRef == "" {
		return recipeFile{abs: abs, from: abs}, nil
	}
	rel, err := fsutil.RelInternal(fsutil.PathInternal(f.objectRoot), fsutil.PathInternal(abs))
	if err != nil {
		return recipeFile{}, newErrRecipe(f.from, "the recipe "+name+" is not in "+f.objectRef)
	}
	return recipeFile{abs: abs, from: f.objectRef + "::" + rel, objectRef: f.objectRef, objectRoot: f.objectRoot}, nil
}

// expandRecipe plans the recipe of a file with its inputs, then the recipes it calls, depth first: the
// recipes of the run that have an asset, in order. A recipe calling itself, or too deep, is refused.
func (c *Client) expandRecipe(ctx context.Context, f recipeFile, inputs map[string]string, chain, callers []string) ([]recipeCall, error) {
	if slices.Contains(callers, f.abs) {
		return nil, newErrRecipe(f.from, "it calls itself: "+strings.Join(append(chain, "..."), " > "))
	}
	if len(chain) >= maxRecipeDepth {
		return nil, newErrRecipe(f.from, "recipes call recipes deeper than "+strconv.Itoa(maxRecipeDepth)+": "+strings.Join(chain, " > "))
	}
	source, err := os.ReadFile(f.abs)
	if err != nil {
		return nil, newErrNoRecipe(f.from)
	}
	plan, err := recipe.Plan(ctx, f.from, source, inputs)
	if err != nil {
		return nil, err
	}
	chain = append(slices.Clone(chain), plan.Recipe)
	var calls []recipeCall
	if plan.AssetPath != "" {
		calls = append(calls, recipeCall{chain: chain, file: f, plan: plan})
	}
	for _, call := range plan.Children {
		childFile, err := c.child(ctx, f, call.Recipe)
		if err != nil {
			return nil, err
		}
		children, err := c.expandRecipe(ctx, childFile, call.Input, chain, append(slices.Clone(callers), f.abs))
		if err != nil {
			return nil, err
		}
		calls = append(calls, children...)
	}
	return calls, nil
}

// runRecipeCalls does the recipes of a run in one transaction: for each, the add of its asset, then its
// sources, then its products, then its tags (a new asset only). An asset that exists, or that a recipe before it in the run adds, fails the
// run (on_exists fail) or is kept (skip), its sources and products added but those it has; an optional
// source that does not resolve is skipped. Every asset is in the repo of the first.
func (c *Client) runRecipeCalls(ctx context.Context, calls []recipeCall) ([]types.RecipeStep, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	first, err := resolveUserPath(ctx, calls[0].plan.AssetPath)
	if err != nil {
		return nil, err
	}
	var steps []types.RecipeStep
	err = c.withOperation(ctx, first, func(opctx *opcontext.OperationContext, _ string) error {
		var ops []transaction.Operation
		var sources []*operationSourceAdd
		planned := map[string]bool{}
		for _, call := range calls {
			callOps, callSources, callSteps, err := c.recipeOperations(ctx, opctx, call, planned)
			if err != nil {
				return err
			}
			ops = append(ops, callOps...)
			sources = append(sources, callSources...)
			steps = append(steps, callSteps...)
		}
		if len(ops) == 0 {
			return nil
		}
		if err := c.runTransaction(ctx, transaction.Request{Opctx: opctx, Operations: ops}); err != nil {
			return err
		}
		for _, s := range sources {
			c.registerCrossRepo(ctx, s.RefWithNewDep, s.RefDepSpec)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return steps, nil
}

// recipeOperations are the operations of one recipe of a run, and its steps; planned holds the assets the
// recipes before it add.
func (c *Client) recipeOperations(ctx context.Context, opctx *opcontext.OperationContext, call recipeCall, planned map[string]bool) ([]transaction.Operation, []*operationSourceAdd, []types.RecipeStep, error) {
	plan, from, name := call.plan, call.file.from, call.chain[len(call.chain)-1]
	abs, err := resolveUserPath(ctx, plan.AssetPath)
	if err != nil {
		return nil, nil, nil, err
	}
	repoPath, p, err := opctx.RepoRoot(fsutil.PathInternal(abs))
	if err != nil || fsutil.PathOS(repoPath) != fsutil.PathOS(opctx.RepoPath()) {
		return nil, nil, nil, newErrRecipe(from, "asset "+plan.AssetPath+" is not in the repo of the run's first asset")
	}
	p = fsutil.PathInternal(p)
	origin := types.NewRefBranch(opctx.Repo(), p, types.DefaultBranchName)
	inDB, _, err := assetAndBranchExist(ctx, opctx, origin)
	if err != nil {
		return nil, nil, nil, err
	}
	step := func(op, target string, status types.RecipeStepStatus, note string) types.RecipeStep {
		return types.RecipeStep{Recipe: name, Op: op, Target: target, Status: status, Note: note}
	}
	var ops []transaction.Operation
	var sources []*operationSourceAdd
	var steps []types.RecipeStep
	var has types.AssetDependencies
	exists := inDB || planned[p]
	switch {
	case exists && plan.OnExists == types.RecipeOnExistsFail:
		return nil, nil, nil, newErrRecipe(from, "asset "+p+" exists: on_exists is fail")
	case exists:
		steps = append(steps, step("add", p, types.RecipeStepSkipped, "exists"))
		if inDB {
			if has, err = branchDependencies(ctx, opctx, origin); err != nil {
				return nil, nil, nil, err
			}
		}
	default:
		add, err := recipeAdd(ctx, opctx, from, call.chain, p, plan)
		if err != nil {
			return nil, nil, nil, err
		}
		ops = append(ops, add)
		planned[p] = true
		steps = append(steps, step("add", p, types.RecipeStepDone, ""))
	}
	for _, s := range plan.Sources {
		op, skipped, err := recipeSource(ctx, opctx, origin, s, has, planned)
		if err != nil {
			return nil, nil, nil, err
		}
		target := s.Name + " <- " + s.Ref
		if skipped != "" {
			steps = append(steps, step("source add", target, types.RecipeStepSkipped, skipped))
			continue
		}
		ops = append(ops, op)
		sources = append(sources, op)
		steps = append(steps, step("source add", target, types.RecipeStepDone, ""))
	}
	for _, pr := range plan.Products {
		op, skipped, err := recipeProduct(ctx, opctx, origin, pr, has)
		if err != nil {
			return nil, nil, nil, err
		}
		target := pr.Name + " -> " + pr.Target
		if skipped != "" {
			steps = append(steps, step("product add", target, types.RecipeStepSkipped, skipped))
			continue
		}
		ops = append(ops, op)
		steps = append(steps, step("product add", target, types.RecipeStepDone, ""))
	}
	for _, family := range plan.Tags {
		if exists {
			steps = append(steps, step("tag", family, types.RecipeStepSkipped, "the asset exists"))
			continue
		}
		message := plan.Message
		if message == "" {
			message = "created by " + name
		}
		ops = append(ops, &operationTag{InputRef: origin, TagFamily: family, Message: message})
		steps = append(steps, step("tag", family, types.RecipeStepDone, ""))
	}
	return ops, sources, steps, nil
}

// recipeAdd is the add of a recipe's asset: its src, message, branches, attributes, meta (with the recipe,
// where it was read and the chain of recipes that called it, under recipe), class and subasset rules,
// and mount.
func recipeAdd(ctx context.Context, opctx *opcontext.OperationContext, from string, chain []string, assetPath string, plan *types.RecipePlan) (*operationAdd, error) {
	src := plan.Src
	if src != "" {
		var err error
		if src, err = resolveUserPath(ctx, src); err != nil {
			return nil, err
		}
		if _, err := os.Stat(src); err != nil {
			return nil, newSourceNotFoundErr(assetPath, src)
		}
	}
	classes, err := types.ParseClassRules(plan.Storage)
	if err != nil {
		return nil, newErrRecipe(from, "storage: "+err.Error())
	}
	var subassets types.SubassetRules
	for _, item := range plan.Subassets {
		rule, err := types.ParseSubassetRule(item)
		if err != nil {
			return nil, newErrRecipe(from, "subassets: "+err.Error())
		}
		subassets = append(subassets, rule)
	}
	meta := maps.Clone(plan.Meta)
	if meta == nil {
		meta = map[string]json.RawMessage{}
	}
	provenance, err := json.Marshal(map[string]string{"name": plan.Recipe, "from": from, "chain": strings.Join(chain, " > ")})
	if err != nil {
		return nil, newErrRecipe(from, err.Error())
	}
	meta["recipe"] = provenance
	if err := checkMetaValues(meta); err != nil {
		return nil, err
	}
	branches := slices.DeleteFunc(slices.Clone(plan.Branches), func(b string) bool { return b == types.DefaultBranchName })

	op := newOperationAdd(opctx.Repo(), assetPath, src, plan.Attrs, branches)
	op.Message = plan.Message
	op.Meta = meta
	op.Mount = plan.Mount
	op.Classes = classes
	op.Subassets = subassets
	return op, nil
}

// recipeSource is the source add of a recipe's source on the origin branch, or why it is skipped: a
// source of that name the asset has, an optional one that does not resolve.
func recipeSource(ctx context.Context, opctx *opcontext.OperationContext, origin *types.Ref, s types.RecipePlanSource, has types.AssetDependencies, planned map[string]bool) (*operationSourceAdd, string, error) {
	name := fsutil.PathInternal(s.Name)
	if err := validateDependencyName(name); err != nil {
		return nil, "", err
	}
	if _, isThere := has[name]; isThere {
		return nil, "exists", nil
	}
	providerPath, err := resolveUserPath(ctx, s.Ref)
	if err != nil {
		return nil, "", err
	}
	provider, err := workspace.ResolveRefFromPath(ctx, opctx, providerPath)
	isPlanned := err == nil && planned[provider.AssetPath]
	if err == nil && s.Optional && !isPlanned && !resolves(ctx, opctx, provider) {
		return nil, "optional: not found", nil
	}
	if err != nil && s.Optional {
		return nil, "optional: not found", nil
	}
	if err != nil {
		return nil, "", err
	}
	return &operationSourceAdd{RefWithNewDep: origin, RefDepSpec: provider, NewDepedencyName: name}, "", nil
}

// recipeProduct is the product add of a recipe's product on the origin branch, creating its target, or
// why it is skipped: a product of that name the asset has.
func recipeProduct(ctx context.Context, opctx *opcontext.OperationContext, origin *types.Ref, pr types.RecipePlanProduct, has types.AssetDependencies) (*operationProductAdd, string, error) {
	name := fsutil.PathInternal(pr.Name)
	if err := validateDependencyName(name); err != nil {
		return nil, "", err
	}
	if _, isThere := has[name]; isThere {
		return nil, "exists", nil
	}
	targetPath, err := resolveUserPath(ctx, pr.Target)
	if err != nil {
		return nil, "", err
	}
	target, err := workspace.ResolveCreateTarget(ctx, opctx, targetPath)
	if err != nil {
		return nil, "", err
	}
	if err := target.CheckTypeOfRef(types.RefTypeBranch); err != nil {
		return nil, "", err
	}
	return &operationProductAdd{RefOrigin: origin, RefTarget: target, ProductName: name, Create: true}, "", nil
}

// resolves tells whether the object of ref exists: an asset with that branch, commit or tag.
func resolves(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) bool {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return false
	}
	_, _, err = db.ResolveCommitForDependency(asset.Data, ref)
	return err == nil
}

// branchDependencies are the sources and products the branch of ref has.
func branchDependencies(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) (types.AssetDependencies, error) {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}
	commit, err := db.GetBranchCommit(asset.Data, ref.BranchName)
	if err != nil {
		return nil, err
	}
	return commit.Dependencies, nil
}

func newErrRecipe(from, message string) error {
	return types.NewVitError(types.ErrRecipe, []string{"recipe " + from + ": " + message}, []any{"recipe", from})
}
