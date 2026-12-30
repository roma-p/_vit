package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildProductAddArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("product add", []string{"origin", "target", "name"}, []string{})
	_ = ret.AddFlag("create", false, "create the target asset if it does not exist")
	_ = ret.AddArgString("mount", "", "with --create, the mount to create the target on (vit mount ls of its repo)")
	_ = ret.AddArgCommaString("classes", "with --create, comma-separated class rules of the target, as pattern=class")
	_ = ret.AddArgString("subassets", "", "with --create, comma-separated subasset rules of the target, as name[flags]=template")
	return ret
}

func runProductAdd(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	classes, err := types.ParseClassRules(argParser.GetCommaString("classes"))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	subassets, err := types.ParseSubassetRules(*argParser.GetFlag("subassets").(*string))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.ProductAdd(
		ctx,
		argParser.GetArg("origin"),
		argParser.GetArg("target"),
		argParser.GetArg("name"),
		types.ProductAddRequest{
			Create:    *argParser.GetFlag("create").(*bool),
			Mount:     *argParser.GetFlag("mount").(*string),
			Classes:   classes,
			Subassets: subassets,
		},
	)
}
