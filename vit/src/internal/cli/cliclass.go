package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildClassAddArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("class add", []string{"name", "policy"}, []string{})
	_ = ret.AddArgString("repo", ".", "a path in the repo")
	return ret
}

func runClassAdd(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	repo := *argParser.GetFlag("repo").(*string)
	policy := types.VersioningPolicy(argParser.GetArg("policy"))
	return client.ClassAdd(ctx, repo, argParser.GetArg("name"), policy)
}

func buildClassLsArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("class ls", []string{}, []string{})
	_ = ret.AddArgString("repo", ".", "a path in the repo")
	return ret
}

func runClassLs(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	return client.ClassLs(ctx, *argParser.GetFlag("repo").(*string))
}
