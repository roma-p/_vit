package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildMetaSetArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("meta set", []string{"ref"}, []string{})
	_ = ret.AddArgString("meta-file", "", "a JSON object file, each top-level key a meta")
	ret.AddVariadic("values", "meta to set, as key=value: the value is JSON when valid, else a string")
	return ret
}

func runMetaSet(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	values, err := parseMetaValues(argParser.GetVariadic("values"), *argParser.GetFlag("meta-file").(*string))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.MetaSet(ctx, argParser.GetArg("ref"), values)
}

func buildMetaRmArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("meta rm", []string{"ref"}, []string{})
	ret.AddVariadic("keys", "keys of the meta to remove")
	return ret
}

func runMetaRm(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	return client.MetaRm(ctx, argParser.GetArg("ref"), argParser.GetVariadic("keys"))
}

func buildMetaLsArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("meta ls", []string{"ref"}, []string{})
	ret.AddVariadic("keys", "keys to show, or JSON Pointers into a value (/key/sub/0)")
	return ret
}

func runMetaLs(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	return client.MetaLs(ctx, argParser.GetArg("ref"), argParser.GetVariadic("keys")...)
}

// -- FILE LOCAL -------------------------------------------------------------

func parseMetaValues(args []string, file string) (map[string]json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &values); err != nil {
			return nil, fmt.Errorf("%s is not a JSON object: %v", file, err)
		}
	}
	for _, kv := range args {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("expected key=value, got %q", kv)
		}
		if _, dup := values[k]; dup {
			return nil, fmt.Errorf("meta %q given twice", k)
		}
		values[k] = metaValue(v)
	}
	return values, nil
}

func metaValue(v string) json.RawMessage {
	if json.Valid([]byte(v)) {
		return json.RawMessage(v)
	}
	s, _ := json.Marshal(v)
	return s
}
