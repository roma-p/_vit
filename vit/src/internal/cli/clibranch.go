package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildBranchAddArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("branch add", []string{"path"}, []string{})
	ret.AddVariadic("names", "names of the branches to create")
	addMetaFlags(ret, "of every new branch, over the source's")
	return ret
}

func runBranchAdd(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	meta, err := metaFlags(argParser)
	if err != nil {
		return nil, err
	}
	return client.Branch(
		ctx,
		argParser.GetArg("path"),
		types.BranchRequest{Names: argParser.GetVariadic("names"), Meta: meta},
	)
}
