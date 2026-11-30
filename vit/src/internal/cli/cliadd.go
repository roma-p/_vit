package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildAddArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("add", []string{"assetPath"}, []string{"src"})
	ret.AddArgCommaString("branches", "comma-separated extra branches to create at init, besides base")
	return ret
}

func runAdd(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	return client.Add(ctx, argParser.GetArg("assetPath"), types.AddRequest{
		Src:      argParser.GetArg("src"),
		Branches: argParser.GetCommaString("branches"),
	})
}
