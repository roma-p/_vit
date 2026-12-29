package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func buildAttrSetArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("attr set", []string{"path"}, []string{})
	ret.AddVariadic("values", "attributes to set, as key=value")
	return ret
}

func runAttrSet(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	values, err := parseAttrValues(argParser.GetVariadic("values"))
	if err != nil {
		return nil, clicore.NewUsageError(argParser.Name, []string{}, clicore.ErrInvalidCommand, err)
	}
	return client.AttrSet(ctx, argParser.GetArg("path"), values)
}

func buildAttrRmArgParser() *clicore.CmdParser {
	ret := clicore.NewArgParser("attr rm", []string{"path"}, []string{})
	ret.AddVariadic("keys", "keys of the attributes to remove")
	return ret
}

func runAttrRm(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	return client.AttrRm(ctx, argParser.GetArg("path"), argParser.GetVariadic("keys"))
}

func buildAttrLsArgParser() *clicore.CmdParser {
	return clicore.NewArgParser("attr ls", []string{"path"}, []string{})
}

func runAttrLs(
	ctx context.Context,
	client *vit.Client,
	argParser *clicore.CmdParser,
) (types.Result, error) {
	return client.AttrLs(ctx, argParser.GetArg("path"))
}

// -- FILE LOCAL -------------------------------------------------------------

func parseAttrValues(args []string) (map[string]string, error) {
	pairs, err := parseKeyValues(args)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(pairs))
	for _, kv := range pairs {
		values[kv[0]] = kv[1]
	}
	return values, nil
}

// parseKeyValues reads key=value arguments, in their order; a key given twice is refused.
func parseKeyValues(args []string) ([][2]string, error) {
	pairs := make([][2]string, 0, len(args))
	seen := map[string]bool{}
	for _, kv := range args {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("expected key=value, got %q", kv)
		}
		if seen[k] {
			return nil, fmt.Errorf("%q given twice", k)
		}
		seen[k] = true
		pairs = append(pairs, [2]string{k, v})
	}
	return pairs, nil
}

// parseClassRules reads pattern=class arguments into class rules, in their order.
func parseClassRules(args []string) (types.ClassRules, error) {
	pairs, err := parseKeyValues(args)
	if err != nil {
		return nil, err
	}
	var rules types.ClassRules
	for _, kv := range pairs {
		rules = append(rules, types.ClassRule{Pattern: kv[0], Class: kv[1]})
	}
	return rules, nil
}

// parseSubassetRules reads subasset rules name[flag,...]=template, separated by commas outside brackets,
// in their order.
func parseSubassetRules(s string) (types.SubassetRules, error) {
	var rules types.SubassetRules
	for _, item := range splitOutsideBrackets(s) {
		left, template, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("expected name[flags]=template, got %q", item)
		}
		name, flags, hasFlags := strings.Cut(left, "[")
		rule := types.SubassetRule{Name: strings.TrimSpace(name), Template: strings.TrimSpace(template)}
		if hasFlags {
			if !strings.HasSuffix(flags, "]") {
				return nil, fmt.Errorf("a bracket is not closed in %q", item)
			}
			for _, flag := range strings.Split(strings.TrimSuffix(flags, "]"), ",") {
				rule.Flags = append(rule.Flags, types.SubassetFlag(strings.TrimSpace(flag)))
			}
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// splitOutsideBrackets splits s on the commas that are not between brackets, dropping empty items.
func splitOutsideBrackets(s string) []string {
	var items []string
	depth, start := 0, 0
	for i, c := range s {
		switch {
		case c == '[':
			depth++
		case c == ']' && depth > 0:
			depth--
		case c == ',' && depth == 0:
			items = append(items, s[start:i])
			start = i + 1
		}
	}
	items = append(items, s[start:])
	return slices.DeleteFunc(items, func(item string) bool { return strings.TrimSpace(item) == "" })
}
