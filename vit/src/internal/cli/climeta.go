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

// addMetaFlags gives a creating command --meta and --meta-file, of what it creates.
func addMetaFlags(p *clicore.CmdParser, of string) {
	_ = p.AddArgString("meta", "", "comma-separated meta "+of+", as key=value (JSON or string)")
	_ = p.AddArgString("meta-file", "", "a JSON object file, each top-level key a meta "+of)
}

func metaFlags(p *clicore.CmdParser) (map[string]json.RawMessage, error) {
	values, err := parseMetaValues(splitMetaList(*p.GetFlag("meta").(*string)), *p.GetFlag("meta-file").(*string))
	if err != nil {
		return nil, clicore.NewUsageError(p.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// splitMetaList splits k=v,k2=v2 on the commas outside a JSON value: range={"in":1,"out":2},fps=24.
func splitMetaList(s string) []string {
	var out []string
	depth := 0
	inString := false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ',':
			isTopLevelComma := depth == 0
			if isTopLevelComma {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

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
