package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

// // rootCmd will be set after cmdDefinition is initialized to avoid circular dependency
var rootCmd *clicore.CmdTree

func runGenPy(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	outputPath := argParser.GetArg("output")

	err := rootCmd.GenPythonAPI(outputPath)
	if err != nil {
		return nil, err
	}
	return &types.EmptyResult{}, nil
}

func runDevSchema(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	return rootCmd.BuildSchema()
}

func runGenSkill(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	written, err := writeSkill(argParser.GetArg("output"))
	if err != nil {
		return nil, err
	}
	return &types.StringListResult{StringList: written}, nil
}
