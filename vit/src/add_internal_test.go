package vit

import (
	"context"
	"path/filepath"
	"testing"

	"vit/internal/db"
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// An add's message is its first commit's and its history entry's; without one, the first commit's is
// Asset creation.
func TestAnAddKeepsItsMessage(t *testing.T) {
	env := newLocksEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "a.txt"), "a")
	must(env.client.Add(ctx(), env.abs("props/table"), types.AddRequest{Src: src, Message: "from the old pipeline"}))
	must(env.client.Add(ctx(), env.abs("props/chair"), types.AddRequest{Src: src}))

	firstMessage := func(assetPath string) string {
		var message string
		head := env.headCommitID(assetPath)
		withCommitContext(t, env.client, env.branch(assetPath), func(c context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
			asset, err := db.GetJSONAssetFromRef(c, opctx, ref, false)
			if err != nil {
				return err
			}
			message = asset.Data.Commits[head].Message
			return nil
		})
		return message
	}
	if got := firstMessage("props/table"); got != "from the old pipeline" {
		t.Errorf("the first commit's message: %q", got)
	}
	if got := firstMessage("props/chair"); got != "Asset creation" {
		t.Errorf("the first commit's message without one: %q", got)
	}
	var logged string
	for _, e := range must(history.ReadAllSites(env.repoPath)) {
		if e.Command == types.CommandAdd && e.AssetPath == "props/table" {
			logged = e.Message
		}
	}
	if logged != "from the old pipeline" {
		t.Errorf("the add's history entry: %q", logged)
	}
}
