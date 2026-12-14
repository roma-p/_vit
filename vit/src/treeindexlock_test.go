package vit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
)

func TestAddSeesAnAssetAddedAfterTheTreeIndexWasLoaded(t *testing.T) {
	ctx := context.Background()
	client, repoPath, _ := newPreparedRepo(t)
	src := filepath.Join(t.TempDir(), "leg.txt")
	if err := os.WriteFile(src, []byte("LEG"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := client.withOperation(ctx, filepath.Join(repoPath, "props", "chair", "leg"), func(opctx *opcontext.OperationContext, assetPath string) error {
		assetPath = fsutil.PathInternal(assetPath)

		if _, err := client.Add(ctx, filepath.Join(repoPath, "props", "chair"), types.AddRequest{Src: src}); err != nil {
			t.Fatal(err)
		}

		return transaction.Run(ctx, transaction.Request{
			Opctx:     opctx,
			Operation: newOperationAdd(opctx.Repo(), assetPath, src, nil, nil),
			Logger:    client.logger,
			Command:   types.CommandAdd,
			User:      opctx.User,
			RepoPath:  opctx.RepoPath(),
			Timestamp: opctx.TimeStamp,
		})
	})
	if !types.IsErrCode(err, types.ErrPathTaken) {
		t.Fatalf("want %s, got %v", types.ErrPathTaken, err)
	}
}
