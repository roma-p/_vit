package cli

import (
	"context"
	"fmt"
	"strconv"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildLsArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("ls", []string{}, []string{"path"})
	_ = ret.AddFlag("f", false, "fuzzy-pick the target with fzf")
	_ = ret.AddArgString("lineage", "", "an object's provenance: generations of producers to walk up, a number or all")
	_ = ret.AddFlag("subassets", false, "a branch's subassets, detected in its workspace now")
	_ = ret.AddFlag("path", false, "only the absolute path of an object or a part of one (#name, ::path)")
	return ret
}

func runLs(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	path := argParser.GetArg("path")
	if fuzzy, ok := argParser.GetFlag("f").(*bool); ok && *fuzzy {
		sel, err := fuzzyFind(ctx, client)
		if err != nil {
			return nil, err
		}
		path = sel
	}
	if path == "" {
		path = "."
	}
	lineage, err := parseLineage(*argParser.GetFlag("lineage").(*string))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.Ls(ctx, path, types.LsRequest{
		Lineage:   lineage,
		Subassets: *argParser.GetFlag("subassets").(*bool),
		Path:      *argParser.GetFlag("path").(*bool),
	})
}

func parseLineage(v string) (int, error) {
	switch v {
	case "":
		return 0, nil
	case "all":
		return -1, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("--lineage takes a number of generations (1 or more) or all, got %q", v)
	}
	return n, nil
}
