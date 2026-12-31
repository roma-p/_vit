package recipe

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"

	"vit/internal/types"
)

// APIVersion is the version of the recipe API this vit reads: a recipe declares the one it is written for
// (vit_api), and a recipe of another is refused.
const APIVersion = 1

// Describe reads a recipe file for what it declares about itself: its name, doc and inputs.
func Describe(ctx context.Context, file string, source []byte) (*types.Recipe, error) {
	r, err := load(ctx, file, source)
	if err != nil {
		return nil, err
	}
	defer r.close()
	return &types.Recipe{Name: r.name, Doc: r.doc, Inputs: r.inputs}, nil
}

// Plan evaluates an add recipe with its inputs: the inputs are checked, the attributes computed from
// them, then every other field from the inputs and the attributes. A field may be a function of them;
// $name and ${name:03} in a string are replaced by their values, $$ is a $.
func Plan(ctx context.Context, file string, source []byte, given map[string]string) (*types.RecipePlan, error) {
	r, err := load(ctx, file, source)
	if err != nil {
		return nil, err
	}
	defer r.close()

	vars, err := r.inputValues(given)
	if err != nil {
		return nil, err
	}
	attrs, err := r.stringMap("attr", vars)
	if err != nil {
		return nil, err
	}
	all := make(map[string]string, len(vars)+len(attrs))
	for k, v := range vars {
		all[k] = v
	}
	for k, v := range attrs {
		all[k] = v
	}

	plan := &types.RecipePlan{Recipe: r.name, Attrs: attrs}
	if plan.AssetPath, err = r.string("asset_path", all); err != nil {
		return nil, err
	}
	if plan.Children, err = r.calls(all); err != nil {
		return nil, err
	}
	hasAsset := r.table.RawGetString("asset_path") != lua.LNil
	if !hasAsset {
		return plan, nil
	}
	if plan.AssetPath == "" {
		return nil, r.newErr("asset_path is required")
	}
	if hasEmptyPart(plan.AssetPath) {
		return nil, r.newErr("asset_path " + plan.AssetPath + " has an empty part: an optional input it uses was not given?")
	}
	if plan.Src, err = r.string("src", all); err != nil {
		return nil, err
	}
	if plan.Message, err = r.string("message", all); err != nil {
		return nil, err
	}
	if plan.Mount, err = r.string("mount", all); err != nil {
		return nil, err
	}
	if plan.Branches, err = r.stringList("branches", all); err != nil {
		return nil, err
	}
	if plan.Subassets, err = r.stringList("subassets", all); err != nil {
		return nil, err
	}
	if plan.Tags, err = r.stringList("tags", all); err != nil {
		return nil, err
	}
	if plan.Meta, err = r.jsonMap("meta", all); err != nil {
		return nil, err
	}
	if plan.Storage, err = r.storage(all); err != nil {
		return nil, err
	}
	if plan.Sources, err = r.sources(all); err != nil {
		return nil, err
	}
	if plan.Products, err = r.products(all); err != nil {
		return nil, err
	}
	if plan.OnExists, err = r.onExists(all); err != nil {
		return nil, err
	}
	return plan, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// inputValues checks the given inputs against the recipe's: none unknown, every required one given (or
// defaulted), each value of its type.
func (r *loaded) inputValues(given map[string]string) (map[string]string, error) {
	for name := range given {
		isDeclared := slices.ContainsFunc(r.inputs, func(in types.RecipeInput) bool { return in.Name == name })
		if !isDeclared {
			return nil, r.newErr("no input " + name + ", its inputs: " + r.inputNames())
		}
	}
	values := make(map[string]string, len(r.inputs))
	r.lists = map[string]bool{}
	for _, in := range r.inputs {
		value, isGiven := given[in.Name]
		if !isGiven {
			value = in.Default
		}
		if in.Type == types.RecipeInputList {
			items, err := r.listValue(in, value)
			if err != nil {
				return nil, err
			}
			r.lists[in.Name] = true
			values[in.Name] = strings.Join(items, ",")
			continue
		}
		isMissing := value == "" && !in.Optional
		if isMissing {
			return nil, r.newErr("input " + in.Name + " is required")
		}
		if value != "" {
			if err := r.checkInput(in, value); err != nil {
				return nil, err
			}
		}
		values[in.Name] = value
	}
	return values, nil
}

// listValue is the items of a list input, comma-separated in value, each checked by the list's item type;
// none for a required list is refused.
func (r *loaded) listValue(in types.RecipeInput, value string) ([]string, error) {
	items := splitList(value)
	if len(items) == 0 && !in.Optional {
		return nil, r.newErr("input " + in.Name + " is required: a list, comma-separated")
	}
	item := types.RecipeInput{Name: in.Name, Type: in.Item, Pattern: in.Pattern, Values: in.Values}
	for _, v := range items {
		if err := r.checkInput(item, v); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// splitList is the items of a comma-separated list, trimmed, the empty ones dropped.
func splitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func (r *loaded) checkInput(in types.RecipeInput, value string) error {
	switch in.Type {
	case types.RecipeInputEnum:
		if !slices.Contains(in.Values, value) {
			return r.newErr("input " + in.Name + " is one of " + strings.Join(in.Values, ", ") + ", not " + value)
		}
	case types.RecipeInputInt:
		if _, err := strconv.Atoi(value); err != nil {
			return r.newErr("input " + in.Name + " is a whole number, not " + value)
		}
	case types.RecipeInputStr:
		if in.Pattern == "" {
			return nil
		}
		isMatched, err := r.matches(value, in.Pattern)
		if err != nil {
			return err
		}
		if !isMatched {
			return r.newErr("input " + in.Name + " " + value + " does not match " + in.Pattern)
		}
	}
	return nil
}

func (r *loaded) inputNames() string {
	names := make([]string, len(r.inputs))
	for i, in := range r.inputs {
		names[i] = in.Name
	}
	return strings.Join(names, ", ")
}

// string is a field that is a string (a number is written as one); empty when the recipe has none.
func (r *loaded) string(field string, vars map[string]string) (string, error) {
	value, err := r.field(field, vars)
	if err != nil || value == lua.LNil {
		return "", err
	}
	s, isString := scalar(value)
	if !isString {
		return "", r.newErr(field + " is a string, not a " + value.Type().String())
	}
	return r.interpolate(field, s, vars)
}

func (r *loaded) stringList(field string, vars map[string]string) ([]string, error) {
	value, err := r.field(field, vars)
	if err != nil || value == lua.LNil {
		return nil, err
	}
	items, err := r.list(field, value)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		s, isString := scalar(item)
		if !isString {
			return nil, r.newErr(field + "[" + strconv.Itoa(i+1) + "] is a string, not a " + item.Type().String())
		}
		if s, err = r.interpolate(field, s, vars); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (r *loaded) stringMap(field string, vars map[string]string) (map[string]string, error) {
	value, err := r.field(field, vars)
	if err != nil || value == lua.LNil {
		return nil, err
	}
	return r.tableStrings(field, value, vars)
}

// jsonMap is a table of named values kept typed as JSON: a number, a string (interpolated), a boolean, a
// list (1..n) or an object, nested as deep as they are.
func (r *loaded) jsonMap(field string, vars map[string]string) (map[string]json.RawMessage, error) {
	value, err := r.field(field, vars)
	if err != nil || value == lua.LNil {
		return nil, err
	}
	t, isTable := value.(*lua.LTable)
	if !isTable {
		return nil, r.newErr(field + " is a table { name = value }, not a " + value.Type().String())
	}
	out := map[string]json.RawMessage{}
	t.ForEach(func(k, v lua.LValue) {
		if err != nil {
			return
		}
		key, isName := k.(lua.LString)
		if !isName {
			err = r.newErr(field + ": " + k.String() + " is not a name")
			return
		}
		var typed any
		if typed, err = r.toJSON(field+"."+string(key), v, vars); err != nil {
			return
		}
		out[string(key)], err = json.Marshal(typed)
	})
	return out, err
}

// toJSON is a Lua value as the Go value of its JSON: a string interpolated, a table a list when it has
// only 1..n keys, an object else.
func (r *loaded) toJSON(field string, value lua.LValue, vars map[string]string) (any, error) {
	switch v := value.(type) {
	case lua.LString:
		return r.interpolate(field, string(v), vars)
	case lua.LNumber:
		return float64(v), nil
	case lua.LBool:
		return bool(v), nil
	case *lua.LTable:
		isList := v.MaxN() > 0 && v.Len() == countKeys(v)
		if isList {
			list := make([]any, 0, v.MaxN())
			for i := 1; i <= v.MaxN(); i++ {
				item, err := r.toJSON(field, v.RawGetInt(i), vars)
				if err != nil {
					return nil, err
				}
				list = append(list, item)
			}
			return list, nil
		}
		object := map[string]any{}
		var err error
		v.ForEach(func(k, item lua.LValue) {
			if err != nil {
				return
			}
			key, isName := k.(lua.LString)
			if !isName {
				err = r.newErr(field + ": " + k.String() + " is not a name")
				return
			}
			object[string(key)], err = r.toJSON(field+"."+string(key), item, vars)
		})
		return object, err
	}
	return nil, r.newErr(field + " is a number, a string, a boolean or a table, not a " + value.Type().String())
}

func countKeys(t *lua.LTable) int {
	n := 0
	t.ForEach(func(_, _ lua.LValue) { n++ })
	return n
}

// storage is the class rules of the storage field, a sub-path -> class table: sorted by sub-path, so a
// deeper one comes after (and wins over) the one above it.
func (r *loaded) storage(vars map[string]string) ([]string, error) {
	classes, err := r.stringMap("storage", vars)
	if err != nil || len(classes) == 0 {
		return nil, err
	}
	paths := make([]string, 0, len(classes))
	for path := range classes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	rules := make([]string, len(paths))
	for i, path := range paths {
		rules[i] = path + "=" + classes[path]
	}
	return rules, nil
}

func (r *loaded) sources(vars map[string]string) ([]types.RecipePlanSource, error) {
	entries, err := r.tableList("sources", vars)
	if err != nil {
		return nil, err
	}
	out := make([]types.RecipePlanSource, 0, len(entries))
	for _, e := range entries {
		source := types.RecipePlanSource{Ref: e["ref"], Name: e["name"], Optional: e["optional"] == "true"}
		if source.Ref == "" || source.Name == "" {
			return nil, r.newErr("a source has a ref and a name")
		}
		out = append(out, source)
	}
	return out, nil
}

func (r *loaded) products(vars map[string]string) ([]types.RecipePlanProduct, error) {
	entries, err := r.tableList("products", vars)
	if err != nil {
		return nil, err
	}
	out := make([]types.RecipePlanProduct, 0, len(entries))
	for _, e := range entries {
		product := types.RecipePlanProduct{Name: e["name"], Target: e["target"]}
		if product.Name == "" || product.Target == "" {
			return nil, r.newErr("a product has a name and a target")
		}
		out = append(out, product)
	}
	return out, nil
}

func (r *loaded) onExists(vars map[string]string) (types.RecipeOnExists, error) {
	value, err := r.string("on_exists", vars)
	if err != nil {
		return "", err
	}
	switch types.RecipeOnExists(value) {
	case "", types.RecipeOnExistsFail:
		return types.RecipeOnExistsFail, nil
	case types.RecipeOnExistsSkip:
		return types.RecipeOnExistsSkip, nil
	}
	return "", r.newErr("on_exists is fail or skip, not " + value)
}

// calls are the recipes children calls: each a table { recipe = "name", input = { ... } }, its name and
// its inputs interpolated with this recipe's variables; a child sees only the inputs it is given.
func (r *loaded) calls(vars map[string]string) ([]types.RecipePlanCall, error) {
	value, err := r.field("children", vars)
	if err != nil || value == lua.LNil {
		return nil, err
	}
	items, err := r.list("children", value)
	if err != nil {
		return nil, err
	}
	out := make([]types.RecipePlanCall, 0, len(items))
	for i, item := range items {
		field := "children[" + strconv.Itoa(i+1) + "]"
		t, isTable := item.(*lua.LTable)
		if !isTable {
			return nil, r.newErr(field + " is { recipe = \"name\", input = { ... } }, not a " + item.Type().String())
		}
		var unknown []string
		t.ForEach(func(k, _ lua.LValue) {
			key, isString := k.(lua.LString)
			if !isString || !slices.Contains(callFields, string(key)) {
				unknown = append(unknown, k.String())
			}
		})
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, r.newErr(field + ": no field " + strings.Join(unknown, ", ") + "; its fields: " + strings.Join(callFields, ", "))
		}
		name, isString := scalar(t.RawGetString("recipe"))
		if !isString || name == "" {
			return nil, r.newErr(field + " names the recipe it calls: recipe = \"name\"")
		}
		call := types.RecipePlanCall{}
		if call.Recipe, err = r.interpolate(field, name, vars); err != nil {
			return nil, err
		}
		if input := t.RawGetString("input"); input != lua.LNil {
			if call.Input, err = r.callInput(field+".input", input, vars); err != nil {
				return nil, err
			}
		}
		out = append(out, call)
	}
	return out, nil
}

// callInput is the inputs a call gives: strings, numbers or booleans, or a Lua list for a list input of
// the called recipe (comma-joined), each interpolated.
func (r *loaded) callInput(field string, value lua.LValue, vars map[string]string) (map[string]string, error) {
	t, isTable := value.(*lua.LTable)
	if !isTable {
		return nil, r.newErr(field + " is a table { name = value }, not a " + value.Type().String())
	}
	out := map[string]string{}
	var err error
	t.ForEach(func(k, v lua.LValue) {
		if err != nil {
			return
		}
		key, isName := k.(lua.LString)
		if !isName {
			err = r.newErr(field + ": " + k.String() + " is not a name")
			return
		}
		s, isScalar := scalar(v)
		if list, isList := v.(*lua.LTable); isList {
			items, listErr := r.list(field+"."+string(key), list)
			if listErr != nil {
				err = listErr
				return
			}
			parts := make([]string, 0, len(items))
			for _, item := range items {
				p, isItem := scalar(item)
				if !isItem {
					err = r.newErr(field + "." + string(key) + ": a list of strings or numbers")
					return
				}
				parts = append(parts, p)
			}
			s, isScalar = strings.Join(parts, ","), true
		}
		if !isScalar {
			err = r.newErr(field + ": " + string(key) + " = " + v.String() + " is not a string, a number, a boolean or a list")
			return
		}
		out[string(key)], err = r.interpolate(field, s, vars)
	})
	return out, err
}

// tableList is a field that is a list of tables of strings, each interpolated.
func (r *loaded) tableList(field string, vars map[string]string) ([]map[string]string, error) {
	value, err := r.field(field, vars)
	if err != nil || value == lua.LNil {
		return nil, err
	}
	items, err := r.list(field, value)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]string, 0, len(items))
	for _, item := range items {
		entry, err := r.tableStrings(field, item, vars)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, nil
}

// interpolate replaces $name and ${name} (${name:03}: a number padded with zeros to 3 digits) by their
// values, and $$ by a $; a name with no value is refused.
func (r *loaded) interpolate(field, s string, vars map[string]string) (string, error) {
	if !strings.Contains(s, "$") {
		return s, nil
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			out.WriteByte(s[i])
			continue
		}
		rest := s[i+1:]
		switch {
		case strings.HasPrefix(rest, "$"):
			out.WriteByte('$')
			i++
		case strings.HasPrefix(rest, "{"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				return "", r.newErr(field + ": ${ with no }: " + s)
			}
			name, format, _ := strings.Cut(rest[1:end], ":")
			value, err := r.variable(field, name, vars)
			if err != nil {
				return "", err
			}
			if value, err = r.format(field, name, value, format); err != nil {
				return "", err
			}
			out.WriteString(value)
			i += end + 1
		default:
			n := 0
			for n < len(rest) && isNameByte(rest[n], n == 0) {
				n++
			}
			if n == 0 {
				return "", r.newErr(field + ": a $ is followed by a name, ${name} or $$: " + s)
			}
			value, err := r.variable(field, rest[:n], vars)
			if err != nil {
				return "", err
			}
			out.WriteString(value)
			i += n
		}
	}
	return out.String(), nil
}

func (r *loaded) variable(field, name string, vars map[string]string) (string, error) {
	value, isKnown := vars[name]
	if !isKnown {
		return "", r.newErr(field + ": no variable " + name + " (the inputs and the attributes are)")
	}
	return value, nil
}

// format pads a whole number with zeros to the width of a format 0N; no format leaves the value.
func (r *loaded) format(field, name, value, format string) (string, error) {
	if format == "" {
		return value, nil
	}
	width, err := strconv.Atoi(format)
	isPadding := err == nil && strings.HasPrefix(format, "0") && width > 0
	if !isPadding {
		return "", r.newErr(field + ": the format of ${" + name + ":" + format + "} is 0 and a width, e.g. 03")
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return "", r.newErr(field + ": ${" + name + ":" + format + "} pads a whole number, not " + value)
	}
	digits := strconv.Itoa(n)
	if n < 0 {
		return "-" + strings.Repeat("0", max(0, width-len(digits))) + digits[1:], nil
	}
	return strings.Repeat("0", max(0, width-len(digits))) + digits, nil
}

// hasEmptyPart tells whether a path, after its :/ or /, has an empty part between two /, or at its end.
func hasEmptyPart(path string) bool {
	rest := strings.TrimPrefix(strings.TrimPrefix(path, ":"), "/")
	return slices.Contains(strings.Split(rest, "/"), "")
}

func isNameByte(b byte, isFirst bool) bool {
	isLetter := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
	isDigit := b >= '0' && b <= '9'
	return isLetter || (isDigit && !isFirst)
}
