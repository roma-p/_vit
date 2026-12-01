package cli

import (
	"context"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildTagArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("tag", []string{"path", "family", "message"}, []string{})
	addMetaFlags(ret, "of the tag version")
	return ret
}

func runTag(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	meta, err := metaFlags(argParser)
	if err != nil {
		return nil, err
	}
	return client.Tag(
		ctx,
		argParser.GetArg("path"),
		types.TagRequest{Family: argParser.GetArg("family"), Message: argParser.GetArg("message"), Meta: meta},
	)
}
