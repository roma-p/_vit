package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildSnapshotArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("snapshot", []string{"branchPath", "message"}, []string{})
	addMetaFlags(ret, "of the new commit")
	return ret
}

func runSnapshot(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	meta, err := metaFlags(argParser)
	if err != nil {
		return nil, err
	}
	return client.Snapshot(
		ctx,
		argParser.GetArg("branchPath"),
		types.SnapshotRequest{Message: argParser.GetArg("message"), Meta: meta},
	)
}
