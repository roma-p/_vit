package transaction

import (
	"context"
	"log/slog"

	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// TODO: logger interface to change: sometimes i pass a logger, othertime an interface....

// Operation describe the process every vit operation (commit / tag etc...) go through
//
// operation needs to be split like this because of the specifity of versionning vfx data:
// it could be copying hundreds of gigs, and therefore taking a really long time.
//
// The steps can be sumed up like this:
//   - 1. ensure operation is valid by checking the database.
//     (any concurrent ongoing operation conflict is handled at Transaction level)
//   - 2. if good: do the heavy lifting: update the blob (usally copy data to it).
//   - 3. if blob sucessfully updated, update the DB accordingly
//   - 4. Modify the workspace to present the changes done by the operation
//
// Naively this could be done in a single function. But this could imply:
//   - 1. getting RW acess on some part of the DB.
//   - 2. doing the blob update phase (pottentially 10's of minutes)
//   - 3. modifying the DB and releasing the RW privilege.
//
// Keeping RW acess on the DB for the duration of the blob update is a no go in regard of
// the size of the vfx data.
//
// So the main puprose of the Operation is to unforce this flow:
//   - 1. Validate:
//     -- executed at 'validation' of Transaction.
//     This means the Transaction is not yet created and will be rejected if an error is returned.
//     We prefer reject a Transaction rather than building a faulty one that will fail.
//     -- Read only acess on DB: we can't afford to keep RW access for the duration of the blob update!
//   - 2. PlanBlobUpdate: pure compute, no I/O — describe the object-tier writes as a
//     BlobUpdatePlan. The transaction executes it (the heavy copying) via blob.UpdateBlob.
//   - 3. DbUpdate: Gain acess on the DB with RW privilege and update it.
//   - 4. Finish: Update workspace, rebuild cache etc...
//
// This way, Exclusive writing on DB only happen on phase 3, maximising the number of concurrent
// operation that can happen on the same asset.
//
// The problem that could emerge is that :
//   - on phase 3, DB is updated based on data gathered on 1.
//   - But between 1. and 3. several minutes could have happened and DB may have changed significitvaly.
//     Even in a way that data from 1. can be in conclict.
//
// This Problem is adressed by the Transaction layer:
//   - Transaction ensures that 2 conflicting operation can't happen concurrently.
//   - So the DB can change a lot between 1. and 3. but Transaction ensure that it can't change
//     in a way that would make data from 1. irrelevant in regard of the ongoing operation.
//
// Splitting an operaiton like this also allow to combine multiple operations in a single command
// (committing when taggin a branch for instnace)
type Operation interface {
	// Prepare runs before the transaction exists: no transaction file, no lock, read only access on db.
	// Its purpose is to gather what Effects needs to declare (the products a snapshot or a tag cascades
	// to, the consumers a source push moves, whether a product target must be created...). An operation
	// that needs nothing returns nil. Anything it reads may change before Validate: Validate checks
	// again. In a plan it sees, besides the db, what the operations before it announced (opctx's planned
	// objects): an object absent from both is refused here, one only announced is checked by Validate.
	Prepare(ctx context.Context, opctx *opcontext.OperationContext) error

	// Effects declares what the operation is about to change, before anything runs:
	//		- 1. the transaction derives from them one transaction file per object to lock, and refuses
	//           to start while a conflicting operation runs on one of them (no queue: the user retries).
	//      - 2. in a plan, the objects they create and the products they link are announced to the
	//           Prepare of the operations after it.
	//      - 3. it is called once, after Prepare: it reads only what the operation already holds
	//           (user input, data gathered by Prepare), no db access.
	//      - 4. it must be complete: an object changed without being declared is not protected
	//           against a concurrent operation, and nothing checks it.
	//      - an operation declaring no lock runs without a transaction (Run returns at once).
	Effects() []Effect

	// Validate shall gather data from db (using read only access)
	// Its puprose is:
	//		- 1. ensure the operation is valid (mainly validate user input)
	//          This function is to be executed in the "validate" function of transaction object.
	//          Rejecting invalid operation at that moment prevents creating invalid transaction.
	//      - 2. Gather all the necessary data to execute "PlanBlobUpdate" fonction.
	//           During PlanBlobUpdate, no access to Db so important information has to be gather here
	//			 and stored into the Operation struct.
	Validate(ctx context.Context, opctx *opcontext.OperationContext) error

	// PlanBlobUpdate computes the object-tier writes (blob copies, content nodes,
	// manifests) and returns them as a BlobUpdatePlan. Pure compute: no I/O and
	// no DB access — use only data saved into the Operation during Validate. The
	// transaction executes the plan (the heavy copying) via blob.UpdateBlob.
	PlanBlobUpdate(
		ctx context.Context,
		opctx *opcontext.OperationContext,
	) (*types.BlobUpdatePlan, error)

	// DBUpdate update a given asset
	// - receives an asset with RW privilege.
	// - Shan't write the file! just update the asset, writing on the Db is done at transaction level
	DBUpdate(
		ctx context.Context,
		opctx *opcontext.OperationContext,
	) error

	// Finish is executed after the database was successfully executed. from here: best effort only.
	// - Presenting new files to worksapce
	// - Rebuilding some cache.
	Finish(
		ctx context.Context,
		opctx *opcontext.OperationContext,
		logger *slog.Logger,
		p workspace.Presenter,
	)

	// Command is the command the operation runs for: its transaction file and its activity-log entry
	// name it.
	Command() types.VitCommand

	// History is what the operation's activity-log entry says of it, asked once DBUpdate ran: its
	// subject, message, a summary and the attributes it changed on a node.
	History() History
}

// History is what an operation's activity-log entry says of it:
//   - Ref is its subject; none takes the object of its first transaction id.
//   - Details is a command-specific summary.
//   - NodeID and Attrs are the attributes it changed on one node, none for most operations.
type History struct {
	Ref     *types.Ref
	Message string
	Details string
	NodeID  string
	Attrs   []types.AttrChange
}

// Effect is one change an operation declares (see Operation.Effects): a Kind on Ref, an asset (an empty
// ref) or an object of it; for a product, To is its target branch and Name its name.
type Effect struct {
	Kind EffectKind
	Ref  *types.Ref
	To   *types.Ref
	Name string
}

// EffectKind is what an effect changes, and what it locks:
//   - CreateAsset creates an asset and its folders: a TreeChanged on its path, conflicting with any
//     operation on that path, above it or under it, but an attr or meta edit above it.
//   - EditBranch and EditTag create objects from, or change, an object of an asset (a commit on a branch,
//     a source of it, a tag of it, a branch from it): they conflict with the same lock on the same
//     object, and with a tree change on the asset, above it or under it.
//   - EditAttr and EditMeta edit an existing node or object: they conflict with the same edit on the
//     same object, and with a tree change on the asset or above it.
//   - CreateBranch, CreateTag and AddProduct only announce, to the Prepare of the operations after it
//     in a plan, a branch or a tag family that will exist and a product the origin branch Ref will have
//     (To): they lock nothing, the operation's other effects do.
type EffectKind string

const (
	EffectCreateAsset  EffectKind = "create-asset"
	EffectEditBranch   EffectKind = "edit-branch"
	EffectEditTag      EffectKind = "edit-tag"
	EffectEditAttr     EffectKind = "edit-attr"
	EffectEditMeta     EffectKind = "edit-meta"
	EffectCreateBranch EffectKind = "create-branch"
	EffectCreateTag    EffectKind = "create-tag"
	EffectAddProduct   EffectKind = "add-product"
)
