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

func buildRecipeRunArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("recipe run", []string{"recipe"}, []string{})
	_ = ret.AddVariadic("inputs", "the recipe's inputs, as key=value")
	_ = ret.AddFlag("dry-run", false, "give the plan, do nothing")
	return ret
}

func runRecipeRun(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	inputs, err := parseAttrValues(argParser.GetVariadic("inputs"))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.RecipeRun(ctx, argParser.GetArg("recipe"), types.RecipeRunRequest{
		Inputs: inputs,
		DryRun: *argParser.GetFlag("dry-run").(*bool),
	})
}

func runRecipeLs(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	return client.RecipeLs(ctx, argParser.GetArg("path"))
}
