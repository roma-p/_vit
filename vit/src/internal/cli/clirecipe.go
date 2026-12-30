package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildRecipeLsArgParser() *clicore.CmdParser {
	return clicore.NewArgParser("recipe ls", []string{"path"}, []string{})
}

func runRecipeLs(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	return client.RecipeLs(ctx, argParser.GetArg("path"))
}
