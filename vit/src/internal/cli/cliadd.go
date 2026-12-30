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
	_ = ret.AddArgString("message", "", "the message of the first commit (Asset creation by default)")
	ret.AddArgCommaString("attr", "comma-separated attributes to set at init, as key=value")
	addMetaFlags(ret, "of every new branch")
	_ = ret.AddArgCommaString("classes", "comma-separated class rules, as pattern=class, the last matching one winning")
	_ = ret.AddArgString("subassets", "", "comma-separated subasset rules, as name[flags]=template")
	_ = ret.AddArgString("mount", "", "the mount to create the asset on (vit mount ls), master by default")
	return ret
}

func runAdd(ctx context.Context, client *vit.Client, argParser *clicore.CmdParser) (types.Result, error) {
	attrs, err := parseAttrValues(argParser.GetCommaString("attr"))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	meta, err := metaFlags(argParser)
	if err != nil {
		return nil, err
	}
	classes, err := types.ParseClassRules(argParser.GetCommaString("classes"))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	subassets, err := types.ParseSubassetRules(*argParser.GetFlag("subassets").(*string))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.Add(ctx, argParser.GetArg("assetPath"), types.AddRequest{
		Src:       argParser.GetArg("src"),
		Message:   *argParser.GetFlag("message").(*string),
		Branches:  argParser.GetCommaString("branches"),
		Attrs:     attrs,
		Meta:      meta,
		Mount:     *argParser.GetFlag("mount").(*string),
		Classes:   classes,
		Subassets: subassets,
	})
}
