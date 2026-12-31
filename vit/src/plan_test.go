package vit

import (
	"path/filepath"
	"testing"

	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Two source adds in one plan: each sees the one before it (a name taken by the first refuses the
// second), and the plan is all or nothing; two that fit are both written, one history entry each.
func TestAPlanOfSourceAddsIsAllOrNothing(t *testing.T) {
	env := newLocksEnv(t)
	for _, asset := range []string{"seq10/anim", "seq10/fx", "seq10/lgt"} {
		env.add(asset)
	}
	runPlan := func(names ...string) error {
		return env.client.withOperation(ctx(), env.branch("seq10/lgt"), func(opctx *opcontext.OperationContext, p string) error {
			consumer, err := workspace.ResolveRefFromPath(ctx(), opctx, p)
			if err != nil {
				return err
			}
			var ops []transaction.Operation
			for i, name := range names {
				provider, err := workspace.ResolveRefFromPath(ctx(), opctx, env.branch([]string{"seq10/anim", "seq10/fx"}[i]))
				if err != nil {
					return err
				}
				ops = append(ops, &operationSourceAdd{RefWithNewDep: consumer, RefDepSpec: provider, NewDepedencyName: name})
			}
			return env.client.runTransaction(ctx(), transaction.Request{Opctx: opctx, Operations: ops})
		})
	}
	sources := func() []string {
		var names []string
		for _, d := range must(env.client.Ls(ctx(), env.branch("seq10/lgt"), types.LsRequest{})).Object.Dependencies.Edges {
			names = append(names, d.Name)
		}
		return names
	}

	if err := runPlan("anim", "anim"); !types.IsErrCode(err, types.ErrDependencyAlreadyExists) {
		t.Fatalf("a name taken by the plan's first source add: %v, want %s", err, types.ErrDependencyAlreadyExists)
	}
	if got := sources(); len(got) != 0 {
		t.Errorf("a refused plan wrote sources: %v", got)
	}

	if err := runPlan("anim", "fx"); err != nil {
		t.Fatal(err)
	}
	if got := sources(); len(got) != 2 {
		t.Errorf("the plan's sources: %v, want anim and fx", got)
	}
	adds := 0
	for _, e := range must(history.ReadAllSites(env.repoPath)) {
		if e.Command == types.CommandSourceAdd && !e.IsOutcome() {
			adds++
		}
	}
	if adds != 2 {
		t.Errorf("%d source add entries, want 2", adds)
	}
}

// A plan creates an asset and works on it at once: a source added to it, a product of it, a second
// asset in the folder the first created; a plan refused creates nothing.
func TestAPlanWorksOnTheAssetItCreates(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/anim")
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.ma"), "scene")
	runPlan := func(build func(opctx *opcontext.OperationContext) ([]transaction.Operation, error)) error {
		return env.client.withOperation(ctx(), env.repoPath, func(opctx *opcontext.OperationContext, _ string) error {
			ops, err := build(opctx)
			if err != nil {
				return err
			}
			return env.client.runTransaction(ctx(), transaction.Request{Opctx: opctx, Operations: ops})
		})
	}
	branchOf := func(opctx *opcontext.OperationContext, path string) *types.Ref {
		return types.NewRefBranch(opctx.Repo(), path, types.DefaultBranchName)
	}
	sourceAdd := func(opctx *opcontext.OperationContext, consumer, provider, name string) (transaction.Operation, error) {
		ref, err := workspace.ResolveRefFromPath(ctx(), opctx, env.branch(provider))
		if err != nil {
			return nil, err
		}
		return &operationSourceAdd{RefWithNewDep: branchOf(opctx, consumer), RefDepSpec: ref, NewDepedencyName: name}, nil
	}
	sources := func(path string) int {
		return len(must(env.client.Ls(ctx(), env.branch(path), types.LsRequest{})).Object.Dependencies.Edges)
	}

	err := runPlan(func(opctx *opcontext.OperationContext) ([]transaction.Operation, error) {
		source, err := sourceAdd(opctx, "seq20/lgt", "seq10/anim", "anim")
		return []transaction.Operation{newOperationAdd(opctx.Repo(), "seq20/lgt", src, nil, nil), source}, err
	})
	if err != nil || sources("seq20/lgt") != 1 {
		t.Errorf("an add then a source on it: %v, %d sources", err, sources("seq20/lgt"))
	}

	err = runPlan(func(opctx *opcontext.OperationContext) ([]transaction.Operation, error) {
		product := &operationProductAdd{RefOrigin: branchOf(opctx, "seq20/fx"), RefTarget: branchOf(opctx, "seq20/fx_render"), ProductName: "render", Create: true}
		return []transaction.Operation{newOperationAdd(opctx.Repo(), "seq20/fx", src, nil, nil), product}, nil
	})
	if err != nil || sources("seq20/fx") != 1 {
		t.Errorf("an add then a product of it: %v, %d products", err, sources("seq20/fx"))
	}

	err = runPlan(func(opctx *opcontext.OperationContext) ([]transaction.Operation, error) {
		return []transaction.Operation{newOperationAdd(opctx.Repo(), "seq30/sh010/a", src, nil, nil), newOperationAdd(opctx.Repo(), "seq30/sh010/b", src, nil, nil)}, nil
	})
	if err != nil {
		t.Errorf("two adds in a folder the first creates: %v", err)
	}
	for _, path := range []string{"seq30/sh010/a", "seq30/sh010/b"} {
		if _, err := env.client.Ls(ctx(), env.abs(path), types.LsRequest{}); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}

	err = runPlan(func(opctx *opcontext.OperationContext) ([]transaction.Operation, error) {
		source, err := sourceAdd(opctx, "seq40/lgt", "seq10/nothing", "nothing")
		return []transaction.Operation{newOperationAdd(opctx.Repo(), "seq40/lgt", src, nil, nil), source}, err
	})
	if !types.IsErrCode(err, types.ErrPathNotFound) {
		t.Errorf("a source of nothing: %v, want %s", err, types.ErrPathNotFound)
	}
	if _, err := env.client.Ls(ctx(), env.abs("seq40/lgt"), types.LsRequest{}); !types.IsErrCode(err, types.ErrPointerNotFound) {
		t.Errorf("the refused plan created its asset: %v", err)
	}
}
