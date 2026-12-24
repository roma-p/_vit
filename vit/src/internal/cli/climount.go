package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildMountAddArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("mount add", []string{"name", "path"}, []string{})
	_ = ret.AddArgString("repo", ".", "a path in the repo")
	return ret
}

func runMountAdd(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	repo := *argParser.GetFlag("repo").(*string)
	return client.MountAdd(ctx, repo, argParser.GetArg("name"), argParser.GetArg("path"))
}
