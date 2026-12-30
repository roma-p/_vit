package vit

import (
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
