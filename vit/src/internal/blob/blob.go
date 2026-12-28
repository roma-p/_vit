package blob

import (
	"context"
	"os"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

func PlanCommitBranch(
	ctx context.Context,
	r PlanCommitBranchRequest,
) (*types.BlobUpdatePlan, error) {
	topCopy := filterFilesToCopyToBlob(r.WorkspaceDirStat, r.ChangeRecord)
	linked := types.NewDirStat(topCopy.RootAbsPath)
	if r.IsMoved != nil {
		for path, stat := range topCopy.Data {
			if r.IsMoved(path) {
				linked.Data[path] = stat
				delete(topCopy.Data, path)
			}
		}
	}
	commitPath := commitBlobPath(r.BlobRoot, r.AssetPath, r.BranchName, r.User, r.Timestamp)

	if err := applyChangeRecord(
		r.ContentNode,
		r.ChangeRecord,
		r.Timestamp,
		commitPath,
		r.BlobRoot,
	); err != nil {
		return nil, err
	}

	return &types.BlobUpdatePlan{
		CopyRequests: []types.CopyFilesRequest{
			{
				Src:     []*types.DirStat{topCopy},
				Link:    []*types.DirStat{linked},
				DstRoot: commitPath,
			},
		},
		ContentRoots: []types.ContentRootWrite{
			{
				RepoPath: r.RepoRef.Path,
				Root:     r.ContentNode,
			},
		},
		Manifests: []types.ManifestWrite{
			{
				CommitBlobPath: commitPath,
				Manifest: types.Manifest{
					Timestamp: r.Timestamp,
					Ref:       types.NewRefBranch(r.RepoRef, r.AssetPath, r.BranchName),
					User:      r.User,
					Message:   r.Message,
				},
			},
		},
	}, nil
}

type PlanCommitBranchRequest struct {
	IsMoved          func(path string) bool // the files a class moves: hard linked into the commit, not copied; nil for none
	RepoRef          *types.RepoRef
	BlobRoot         string // of the asset's mount
	AssetPath        string
	BranchName       string
	User             string
	Message          string
	Timestamp        time.Time
	ContentNode      *types.ContentNode
	WorkspaceDirStat *types.DirStat
	ChangeRecord     *types.ChangeRecord
}

func filterFilesToCopyToBlob(d *types.DirStat, c *types.ChangeRecord) *types.DirStat {
	ret := types.NewDirStat(d.RootAbsPath)
	for _, f := range c.Files {
		if f.Type == types.FileChangeRemoved {
			continue
		}
		origF, ok := d.Data[f.Path]
		if !ok {
			panic("passed a change record and a dir stat that are not matching !")
		}
		ret.Data[f.Path] = origF
	}
	return ret
}

// PlanInitAsset builds the BlobUpdatePlan for a new asset.
// - plan the first commit (a copy of the src if any)
// - plan the default branch wokring area
// It returns the source's files a class ignores too, for the other branches the add creates.
func PlanInitAsset(
	ctx context.Context,
	request PlanInitAssetRequest,
) (*types.BlobUpdatePlan, *types.DirStat, error) {
	commitPath := commitBlobPath(
		request.BlobRoot,
		request.AssetPath,
		types.DefaultBranchName,
		request.User,
		request.Timestamp,
	)
	branchPath := branchBlobPath(request.BlobRoot, request.AssetPath, types.DefaultBranchName)

	srcDirStat, err := sourceToDirStat(ctx, request.Src)
	if err != nil {
		return nil, nil, err
	}
	ignored := types.NewDirStat(srcDirStat.RootAbsPath)
	if request.IsIgnored != nil {
		for path, stat := range srcDirStat.Data {
			if request.IsIgnored(path) {
				ignored.Data[path] = stat
				delete(srcDirStat.Data, path)
			}
		}
	}
	onTheBranch := srcDirStat.WithRoot(commitPath)
	if request.IsMoved != nil {
		for path := range onTheBranch.Data {
			if request.IsMoved(path) {
				delete(onTheBranch.Data, path)
			}
		}
	}

	// Copy source → commit blob (immutable), then commit → branch blob; the ignored files of the source go
	// to the branch only, the moved ones to the commit only.
	branchSrc := []*types.DirStat{onTheBranch}
	if len(ignored.Data) > 0 {
		branchSrc = append(branchSrc, ignored)
	}
	copyRequests := []types.CopyFilesRequest{
		{DstRoot: commitPath, Src: []*types.DirStat{srcDirStat}},
		{DstRoot: branchPath, Src: branchSrc},
	}

	// Build the content tree in memory
	rootContentNode, err := buildContentTreeFromDirStat(srcDirStat, commitPath, request.BlobRoot)
	if err != nil {
		return nil, nil, err
	}

	ref := types.NewRefBranch(request.RepoRef, request.AssetPath, types.DefaultBranchName)

	plan := &types.BlobUpdatePlan{
		CopyRequests: copyRequests,
		ContentRoots: []types.ContentRootWrite{
			{
				RepoPath: request.RepoRef.Path,
				Root:     rootContentNode,
			},
		},
		Manifests: []types.ManifestWrite{
			{
				CommitBlobPath: commitPath,
				Manifest: types.Manifest{
					Timestamp: request.Timestamp,
					Ref:       ref,
					User:      request.User,
					Message:   "Asset created",
					// TODO: missing: all files.
				},
			},
		},
	}
	return plan, ignored, nil
}

type PlanInitAssetRequest struct {
	IsIgnored func(path string) bool // the source's files a class ignores: on the branch, not in the commit; nil for none
	IsMoved   func(path string) bool // the source's files a class moves: in the commit, not on the branch; nil for none
	RepoRef   *types.RepoRef
	BlobRoot  string // of the asset's mount
	AssetPath string
	Src       string
	User      string
	Timestamp time.Time
}

func BranchContentPath(blobRoot, assetPath, branchName string) (string, error) {
	return fsutil.RelInternal(blobRoot, branchBlobPath(blobRoot, assetPath, branchName))
}

// UpdateBlob executes a plan:
// blob copies, then write content-node trees to disk, then manifests, finally manifest
// Everything it writes is content-addressed or write-once so orphan-safe.
func UpdateBlob(ctx context.Context, progress types.ProgressWriter, plan *types.BlobUpdatePlan) error {
	if plan == nil {
		return nil
	}
	if err := fsutil.CopyFiles(ctx, fsutil.NewCopyProgress(progress), plan.CopyRequests); err != nil {
		return err
	}

	for _, cr := range plan.ContentRoots {
		if err := writeContentNodesRecc(cr.RepoPath, cr.Root); err != nil {
			return err
		}
	}

	for _, m := range plan.Manifests {
		if err := writeManifest(m.CommitBlobPath, m.Manifest); err != nil {
			return err
		}
	}

	return nil
}

func sourceToDirStat(ctx context.Context, src string) (*types.DirStat, error) {
	if src == "" {
		return types.NewDirStat(""), nil
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	if srcInfo.IsDir() {
		return fsutil.NewDirStatFromDir(ctx, src, nil)
	}
	ds := types.NewDirStat(fsutil.DirOS(src))
	ds.Data[fsutil.BaseOS(src)] = types.FileStat{Size: srcInfo.Size(), MTime: srcInfo.ModTime()}
	return ds, nil
}
