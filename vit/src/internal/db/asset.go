package db

import (
	"context"
	"fmt"
	"time"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

type JSONAsset = fsutil.JSONHandler[types.Asset]

// TagObject tags a commit of the asset, with the product versions the tag captured.
func TagObject(r TagObjectRequest) (string, error) {
	tagName, err := addTag(
		r.Asset,
		&types.AssetTag{
			Message:      r.Message,
			Author:       r.Author,
			Commit:       r.TargetCommit,
			Timestamp:    r.TimeStamp,
			Dependencies: r.Dependencies,
		},
		r.TagFamily, r.SiteUID,
	)
	if err != nil {
		return "", err
	}
	return tagName, nil
}

type TagObjectRequest struct {
	Asset        *types.Asset
	Author       string
	Message      string
	TimeStamp    time.Time
	TagFamily    string
	TargetCommit string
	SiteUID      string
	// Dependencies: the tag's product overrides (resolved to product tags). Nil
	// for a product/leaf tag with nothing of its own produced.
	Dependencies types.AssetDependencies
}

// CommitBranch commits a branch of the asset, with the product versions it captured.
func CommitBranch(r CommitBranchRequest) (string, error) {
	branchCommit, err := GetBranchCommit(r.Asset, r.BranchName)
	if err != nil {
		return "", err
	}

	ret := &types.AssetCommit{
		Content:      r.RootcontentNodeUID,
		Author:       r.Author,
		Site:         r.Site,
		Message:      r.Message,
		Parent:       branchCommit.Parent,
		Timestamp:    r.TimeStamp,
		Dependencies: *deepCopyDependencies(&branchCommit.Dependencies),
		IsSnapshot:   r.IsSnapshot,
		Subassets:    r.Subassets,
	}

	// commits products if they were actually produced (otherwise skip it)
	// TODO: do we want this beahvior? To test...
	for name, produced := range r.ProducedProducts {
		dep, ok := ret.Dependencies[name]
		if !ok || produced == nil {
			continue
		}
		dep.RefResolved = produced
		dep.Commit = produced.CommitID
	}

	newCommitID, err := addCommit(r.Asset, ret)
	if err != nil {
		return "", err
	}
	branchCommit.Parent = newCommitID
	branchCommit.Timestamp = r.TimeStamp

	return newCommitID, nil
}

type CommitBranchRequest struct {
	Asset              *types.Asset
	BranchName         string
	RootcontentNodeUID string
	Author             string
	Site               string
	Message            string
	TimeStamp          time.Time
	IsSnapshot         bool
	ProducedProducts   map[string]*types.Ref // *types.Ref -> resolved ref
	Subassets          []types.DetectedSubasset
	// TODO dependancies
}

func GetCommit(a *types.Asset, commitID string) (*types.AssetCommit, error) {
	if a.Commits == nil {
		return nil, newErrObjectNotFound(types.NewRefCommit(a.RepoRef(), a.AssetPath, commitID))
	}

	commitObj, ok := a.Commits[commitID]
	if !ok {
		return nil, newErrObjectNotFound(types.NewRefCommit(a.RepoRef(), a.AssetPath, commitID))
	}

	return commitObj, nil
}

func GetBranchCommit(a *types.Asset, branchName string) (*types.AssetCommit, error) {
	if a.Branches == nil {
		return nil, newErrObjectNotFound(types.NewRefBranch(a.RepoRef(), a.AssetPath, branchName))
	}
	commitObj, ok := a.Branches[branchName]
	if !ok {
		return nil, newErrObjectNotFound(types.NewRefBranch(a.RepoRef(), a.AssetPath, branchName))
	}
	return commitObj, nil
}

func GetTag(a *types.Asset, ref *types.Ref) (*types.AssetTag, string, error) {
	ref.AssertTypeOfRef(types.RefTypeTag)

	versions, err := getTagFamilyPerSite(a, ref.TagFamily, ref.Site)
	if err != nil {
		return nil, "", newErrObjectNotFound(ref)
	}

	tagName := ref.TagName
	if tagName == "" { // floating ref → the latest version
		tagName, _ = highestVersion(*versions)
		if tagName == "" {
			return nil, "", newErrObjectNotFound(ref)
		}
	}

	tag, ok := (*versions)[tagName]
	if !ok {
		return nil, "", newErrObjectNotFound(ref)
	}
	return tag, tagName, nil
}

// CheckCommitNotAlreadyOnTagFamily errors if commitID is already tagged within
// (tagFamily, siteUID) — a commit may hold at most one version per family/site.
// A not-yet-existing (family, site) stack means nothing is tagged → OK.
func CheckCommitNotAlreadyOnTagFamily(a *types.Asset, commitID, tagFamily, siteUID string) error {
	versions, err := getTagFamilyPerSite(a, tagFamily, siteUID)
	if err != nil {
		return nil // no such (family, site) yet → nothing tagged
	}
	for version, tag := range *versions {
		if tag.Commit == commitID {
			return newErrObjectAlreadyExists(
				types.NewRefTag(a.RepoRef(), a.AssetPath, tagFamily, version, siteUID),
			)
		}
	}
	return nil
}

func CheckDependencyNameAvailable(
	ref *types.Ref,
	c *types.AssetCommit,
	dependencyName string,
) error {
	if _, ok := c.Dependencies[dependencyName]; ok {
		return newErrDependencyAlreadyExists(ref, dependencyName)
	}
	return nil
}

func ResolveCommitForDependency(a *types.Asset, ref *types.Ref) (*types.Ref, string, error) {
	var commitID string
	var outRef *types.Ref

	switch ref.RefType {
	// if ref is commit: just check commit exists and returns its input.
	case types.RefTypeCommit:
		if ref.CommitID == "" && ref.SnapshotKey != "" {
			id, err := resolveSnapshotKey(a, ref.SnapshotKey)
			if err != nil {
				return nil, "", err
			}
			commitID = id
		} else {
			commitID = ref.CommitID
		}
		outRef = types.NewRefCommit(ref.RepoRef(), ref.AssetPath, commitID)

	// if ref is tag: outRef is the non floating tag ref, commitID is the underlying commit.
	case types.RefTypeTag:
		tag, tagName, err := GetTag(a, ref)
		if err != nil {
			return nil, "", err
		}
		commitID = tag.Commit
		outRef = types.NewRefTag(ref.RepoRef(), ref.AssetPath, ref.TagFamily, tagName, ref.Site)

	// if ref is branch: outRef is the last commit on branch, commitId is its commit id.
	case types.RefTypeBranch:
		branchCommit, err := GetBranchCommit(a, ref.BranchName)
		if err != nil {
			return nil, "", err
		}

		commitID = branchCommit.Parent
		outRef = types.NewRefCommit(ref.RepoRef(), ref.AssetPath, commitID)
	}

	if _, err := GetCommit(a, commitID); err != nil {
		// TODO, maybre wrap this in a better error...
		return nil, "", err
	}

	return outRef, commitID, nil
}

// AddSource adds a source to a branch of the asset, or pins it again, and records the asset as a reader
// of the asset it reads.
func AddSource(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	r AddSourceRequest,
) error {
	branchCommit, err := GetBranchCommit(r.Asset, r.BranchName)
	if err != nil {
		return err
	}

	if branchCommit.Dependencies == nil {
		branchCommit.Dependencies = make(types.AssetDependencies)
	}
	branchCommit.Dependencies[r.SourceName] = &types.AssetDependency{
		Type:        types.AssetDependencySource,
		RefSpec:     r.RefSpec,
		RefResolved: r.RefResolved,
		Commit:      r.CommitID,
	}
	return addReader(ctx, opctx, r.RefResolved, readerOf(r.Asset, types.AssetDependencySource))
}

type AddSourceRequest = struct {
	Asset       *types.Asset
	BranchName  string
	SourceName  string
	RefSpec     *types.Ref
	RefResolved *types.Ref
	CommitID    string
}

// AddProduct adds a product to a branch of the asset, and records the asset as a reader of the product.
func AddProduct(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	r AddProductRequest,
) error {
	branchCommit, err := GetBranchCommit(r.Asset, r.BranchName)
	if err != nil {
		return err
	}

	if branchCommit.Dependencies == nil {
		branchCommit.Dependencies = make(types.AssetDependencies)
	}
	branchCommit.Dependencies[r.ProductName] = &types.AssetDependency{
		Type:    types.AssetDependencyProduct,
		RefSpec: r.RefSpec,
	}
	return addReader(ctx, opctx, r.RefSpec, readerOf(r.Asset, types.AssetDependencyProduct))
}

// MirrorProductsOnBranch points each product of a new branch of the asset at the product's branch of
// the same name (its mirror, created with it), and forgets the product versions the source branch had
// captured.
func MirrorProductsOnBranch(r MirrorProductsOnBranchRequest) error {
	branch, err := GetBranchCommit(r.Asset, r.BranchName)
	if err != nil {
		return err
	}
	for name, product := range r.Products {
		dep, ok := branch.Dependencies[name]
		isProduct := ok && dep.Type == types.AssetDependencyProduct
		if !isProduct {
			continue
		}
		productBranch := types.NewRefBranch(product.RepoRef(), product.AssetPath, r.BranchName)
		dep.RefSpec = productBranch
		dep.RefResolved = nil
		dep.Commit = ""
	}
	return nil
}

type MirrorProductsOnBranchRequest struct {
	Asset      *types.Asset
	BranchName string
	Products   map[string]*types.Ref // product name -> the product asset
}

type AddProductRequest = struct {
	Asset       *types.Asset
	BranchName  string
	ProductName string
	RefSpec     *types.Ref
}

// -- USED ACROSS vit.internal.DB --------------------------------------------

func createNewJSONAsset(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoRef *types.RepoRef,
	assetPath string, // TODO: change repo Path with refREPO
) (*JSONAsset, error) {
	uid := fsutil.GenerateUID(16)
	return fsutil.ResolveHandler(
		ctx,
		opctx.JSONPool,
		pathJSONAsset(repoRef.Path, uid),
		true,
		&types.Asset{
			AssetUID: uid,

			// comodity, not exported written in the json, and not source of truth
			// just to avoid having to carry multiple data object.
			AssetPath: assetPath,
			RepoPath:  repoRef.Path,
			RepoUID:   repoRef.UID,
			Site:      repoRef.Site,
		},
	)
}

func resolveJSONAsset(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoRef *types.RepoRef,
	assetPath, uid string, // asset path just used for formatting
	forWrite bool,
) (*JSONAsset, bool, error) {
	jsonPath := pathJSONAsset(repoRef.Path, uid)
	isFromCache := !forWrite && !opctx.InTransaction() && !opctx.JSONPool.Holds(jsonPath)
	if isFromCache {
		asset, err := readAsset(opctx, repoRef, assetPath, uid)
		if fsutil.IsNotExist(err) {
			return nil, false, newErrObjectIndexNotFound(repoRef.Path, assetPath, uid)
		}
		if err != nil {
			return nil, false, err
		}
		return fsutil.NewJSONHandlerFromPath(jsonPath, asset), true, nil
	}

	var ret *JSONAsset
	err := fsutil.RetryRead(3, func() error {
		var rerr error
		ret, rerr = fsutil.ResolveHandler[types.Asset](ctx, opctx.JSONPool, jsonPath, forWrite, nil)
		return rerr
	})
	if fsutil.IsNotExist(err) {
		return nil, false, newErrObjectIndexNotFound(repoRef.Path, assetPath, uid)
	}
	if err != nil {
		return nil, false, err
	}

	fillReadFields(opctx, repoRef, assetPath, ret.Data)
	return ret, true, nil
}

// readAsset reads the asset uid at assetPath of repo, to read only: from the client's cache, or from its
// file once the operation is in its transaction.
func readAsset(opctx *opcontext.OperationContext, repo *types.RepoRef, assetPath, uid string) (*types.Asset, error) {
	jsonPath := pathJSONAsset(repo.Path, uid)
	load := func() (*types.Asset, int64, error) {
		return loadAsset(opctx, repo, assetPath, jsonPath)
	}
	if opctx.InTransaction() {
		asset, _, err := load()
		return asset, err
	}
	return opctx.Caches().Assets.Get(repo.Path, uid, load)
}

// loadAsset reads an asset for the client's cache, its read fields filled: the version kept is shared.
func loadAsset(
	opctx *opcontext.OperationContext,
	repoRef *types.RepoRef,
	assetPath, jsonPath string,
) (*types.Asset, int64, error) {
	var asset *types.Asset
	var size int64
	err := fsutil.RetryRead(3, func() error {
		var rerr error
		asset, size, rerr = fsutil.ReadJSON[types.Asset](jsonPath)
		return rerr
	})
	if err != nil {
		return nil, 0, err
	}
	fillReadFields(opctx, repoRef, assetPath, asset)
	return asset, size, nil
}

// fillReadFields fills what a reader of an asset needs and its file does not hold: where it is, and the
// repo path of every ref of its dependencies.
func fillReadFields(opctx *opcontext.OperationContext, repoRef *types.RepoRef, assetPath string, asset *types.Asset) {
	asset.AssetPath = assetPath
	asset.RepoPath = repoRef.Path
	asset.RepoUID = repoRef.UID
	asset.Site = repoRef.Site
	fillDependencyRepoPaths(opctx, asset)
}

// fillDependencyRepoPaths gives every dependency ref of the asset the path of its repo.
func fillDependencyRepoPaths(opctx *opcontext.OperationContext, asset *types.Asset) {
	fillDeps := func(deps types.AssetDependencies) {
		for _, dep := range deps {
			opctx.FillRepoPath(dep.RefSpec)
			opctx.FillRepoPath(dep.RefResolved)
		}
	}
	for _, commits := range []map[string]*types.AssetCommit{asset.Commits, asset.Branches} {
		for _, c := range commits {
			fillDeps(c.Dependencies)
		}
	}
	for _, fam := range asset.Tags {
		for _, site := range fam {
			for _, tag := range site {
				fillDeps(tag.Dependencies)
			}
		}
	}
}

func initAsset(
	opctx *opcontext.OperationContext,
	asset *types.Asset,
	blobBranch, contentRootHash string,
	baselineTimeStamp time.Time,
	subassets []types.DetectedSubasset,
	message string,
) error {
	if message == "" {
		message = "Asset creation"
	}
	commitFirst := types.AssetCommit{
		Subassets:  subassets,
		Site:       opctx.RepoRefFor(asset.RepoUID).Site,
		Author:     opctx.User,
		Message:    message,
		Timestamp:  opctx.TimeStamp,
		Parent:     "",
		Content:    contentRootHash,
		IsSnapshot: true, // the add baseline is the asset's first snapshot
	}

	commitID, err := addCommit(asset, &commitFirst)
	if err != nil {
		return err
	}

	err = AddBranch(
		asset,
		commitID,
		types.DefaultBranchName,
		opctx.User,
		blobBranch,
		baselineTimeStamp,
	)
	if err != nil {
		return err
	}

	return nil
}

func resolveSnapshotKey(a *types.Asset, key string) (string, error) {
	var matches []string
	for id, c := range a.Commits {
		if c.IsSnapshot && c.SnapshotKey(id) == key {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", types.NewVitError(
			types.ErrInvalidRef,
			[]string{"no snapshot matches: " + key},
			[]any{"snapshot", key},
		)
	default:
		return "", types.NewVitError(
			types.ErrInvalidRef,
			[]string{"ambiguous snapshot (more than one at that timestamp): " + key},
			[]any{"snapshot", key, "count", len(matches)},
		)
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func addCommit(a *types.Asset, commit *types.AssetCommit) (string, error) {
	commitID := fsutil.GenerateUID(8)
	if a.Commits == nil {
		a.Commits = make(map[string]*types.AssetCommit)
	}
	a.Commits[commitID] = commit
	return commitID, nil
}

// AddBranch creates a new branch entry on an existing asset, rooted at commitID
// Errors if branchName already exists.
func AddBranch(
	a *types.Asset,
	commitID, branchName, author, payloadfile string,
	baselineTimeStamp time.Time,
) error {
	if a.Branches == nil {
		a.Branches = make(map[string]*types.AssetCommit)
	}

	if _, ok := a.Branches[branchName]; ok {
		return newErrObjectAlreadyExists(types.NewRefBranch(a.RepoRef(), a.AssetPath, branchName))
	}

	commitFrom, err := GetCommit(a, commitID)
	if err != nil {
		return err
	}

	commitBranch := types.AssetCommit{
		Content:      payloadfile,
		Author:       author,
		Message:      "",
		Parent:       commitID,
		Timestamp:    baselineTimeStamp,
		Dependencies: *deepCopyDependencies(&commitFrom.Dependencies),
	}

	a.Branches[branchName] = &commitBranch
	return nil
}

// CopyBranchDependencies gives a new branch of the asset the dependencies of the branch it comes from.
func CopyBranchDependencies(r CopyBranchDependenciesRequest) error {
	src, err := GetBranchCommit(r.Asset, r.From)
	if err != nil {
		return err
	}
	dst, err := GetBranchCommit(r.Asset, r.To)
	if err != nil {
		return err
	}
	dst.Dependencies = *deepCopyDependencies(&src.Dependencies)
	return nil
}

type CopyBranchDependenciesRequest struct {
	Asset *types.Asset
	From  string // the branch the new one comes from
	To    string // the new branch
}

func addTag(a *types.Asset, tag *types.AssetTag, tagFamily, siteUID string) (string, error) {
	version := 1
	if highest, _, err := findHighestVersionnedTag(a, tagFamily, siteUID); err == nil {
		version = highest + 1
	}
	tagName := fmt.Sprintf("%03d", version)

	a.SetTag(tagFamily, siteUID, tagName, tag)
	return tagName, nil
}

func findHighestVersionnedTag(a *types.Asset, tagFamily, siteUID string) (int, string, error) {
	r, err := getTagFamilyPerSite(a, tagFamily, siteUID)
	if err != nil {
		return 0, "", err
	}
	highestStr, highestInt := highestVersion(*r)
	return highestInt, highestStr, nil
}

func highestVersion(versions map[string]*types.AssetTag) (string, int) {
	highestInt := 0
	highestStr := ""
	for key := range versions {
		var version int
		if _, err := fmt.Sscanf(key, "%d", &version); err == nil && version > highestInt {
			highestInt = version
			highestStr = key
		}
	}
	return highestStr, highestInt
}

func getTagFamilyPerSite(
	a *types.Asset,
	tagFamily, siteUID string,
) (*map[string]*types.AssetTag, error) {
	leaf, ok := a.TagVersions(tagFamily, siteUID)
	if !ok {
		return nil, newErrFloatingTagObjectNotFound(a, tagFamily, siteUID)
	}
	return &leaf, nil
}

func pathJSONAsset(repoPath, assetUID string) string {
	return fsutil.StorePath(repoPath, types.StoreKindAsset, assetUID, ".json")
}

func deepCopyDependencies(src *types.AssetDependencies) *types.AssetDependencies {
	var ret types.AssetDependencies
	if len(*src) > 0 {
		ret = make(types.AssetDependencies, len(*src))
		for k, v := range *src {
			cp := *v
			if v.RefSpec != nil {
				refCp := *v.RefSpec
				cp.RefSpec = &refCp
			}
			if v.RefResolved != nil {
				refCp := *v.RefResolved
				cp.RefResolved = &refCp
			}
			ret[k] = &cp
		}
	}
	return &ret
}

func newErrObjectIndexNotFound(repoPath, assetPath, uid string) error {
	fullPath := fsutil.PathOS(repoPath, assetPath)
	return types.NewInternalVitError(
		types.ErrDBInternal,
		nil,
		[]string{fmt.Sprintf("asset object index not found for %s at: %s", fullPath, uid)},
		[]any{"repoPath", repoPath, "assetPath", assetPath, "assetUID", uid},
	)
}

func newErrFloatingTagObjectNotFound(a *types.Asset, tagFamily, site string) error {
	return newErrObjectNotFound(types.NewRefTagFloating(a.RepoRef(), a.AssetPath, tagFamily, site))
}

func newErrObjectNotFound(ref *types.Ref) error {
	return types.NewVitError(
		types.ErrAssetObjectNotFound,
		[]string{fmt.Sprintf("object not found on asset %s", ref.AbsolutePath())},
		[]any{"ref", ref},
	)
}

func newErrObjectAlreadyExists(ref *types.Ref) error {
	return types.NewVitError(
		types.ErrAssetObjectAlreadyExists,
		[]string{fmt.Sprintf("object already exists on asset %s", ref.AbsolutePath())},
		[]any{"ref", ref},
	)
}

func newErrDependencyAlreadyExists(ref *types.Ref, dependencyName string) error {
	return types.NewVitError(
		types.ErrDependencyAlreadyExists,
		[]string{fmt.Sprintf(
			"a dependency named '%s' already exists at %s",
			dependencyName,
			ref.AbsolutePath(),
		)},
		[]any{"ref", ref, "name", dependencyName},
	)
}
