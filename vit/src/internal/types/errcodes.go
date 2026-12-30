package types

// TODO: le derbol, a reorganiser à un moment

const (
	ErrInternalRepoCorrupted = "RepoCorrupted"

	ErrLockAcquireTimeout = "LockAcquireTimeout"

	ErrRepoInitFailed = "RepoInitFailed"
	ErrNoRepo         = "NoRepo"     // no vit repo holds the given path
	ErrNestedRepo     = "NestedRepo" // a repo cannot be made inside another one

	ErrOperationContextInternal = "OperationContextInternal" // unexpected error setting an operation up
	ErrInvalidRef               = "InvalidRef"
	ErrFileNotFound             = "FileNotFound"

	ErrPathNotFound = "PathNotFound" // no asset or directory at the path
	ErrPathTaken    = "PathTaken"    // an asset or a directory is already at the path, or an asset above it
	ErrNotAnAsset   = "NotAnAsset"   // the path is a directory, a ref or nothing where an asset is expected
	ErrDBInternal   = "DBInternal"   // unexpected error at db level: a tree node pointing to a non
	// existing asset, a missing parent tree node etc...

	ErrBlobInternal = "BlobInternal" // unexpected error at blob level: failed copy, failed
	// content-node write etc...

	ErrWorkspaceInternal = "WorkspaceInternal" // unexpected error presenting to the workspace:
	// failed hardlink/mkdir, hardlinks unsupported (cross-device, Windows no dev mode) etc...

	ErrHistoryInternal = "HistoryInternal" // unexpected error reading or writing the activity log

	ErrPointerNotFound = "PointerNotFound" // no ref/pointer resolves the given workspace path

	ErrAssetObjectNotFound      = "AssetObjectNotFound"
	ErrAssetObjectAlreadyExists = "AssetObjectAlreadyExists"

	ErrDependencyNotFound      = "DependencyNotFound"
	ErrDependencyAlreadyExists = "DependencyAlreadyExists"
	ErrCircularDependency      = "CircularDependency"
	ErrProductTargetNotFound   = "ProductTargetNotFound" // `product add` (attach) onto a missing target
	ErrSourcePushPartial       = "SourcePushPartial"     // `source push` re-pinned some consumers, not all

	ErrTransactionConflict = "TransactionConflict"
	ErrTransactionFailed   = "TransactionFailed"
	ErrTransactionLost     = "TransactionLost"
	ErrConcurrentWrite     = "ConcurrentWrite"

	ErrInvalidInut = "InvalidInput"

	ErrNoChangeToCommit = "NoChangeToCommit"

	ErrBranchDirty = "BranchDirty" // branching from a branch with uncommitted changes

	ErrHardlinkNotSupported = "HardlinkNotSupported"

	ErrAttr   = "Attr"
	ErrMeta   = "Meta"
	ErrRecipe = "Recipe" // a recipe that cannot be read, or inputs it refuses

	ErrQuery = "Query"
)
