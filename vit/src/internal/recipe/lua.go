package recipe

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"

	"vit/internal/types"
)

// evalTimeout bounds the evaluation of a recipe: loading its file and calling its fields.
const evalTimeout = 2 * time.Second

// fields are the fields a recipe may set; any other is refused, a typo found at once.
var fields = []string{
	"vit_api", "doc", "input", "attr", "asset_path", "src", "message", "branches", "meta", "sources",
	"products", "storage", "subassets", "mount", "on_exists", "children", "tags",
}

// callFields are the fields of a call of another recipe, in children.
var callFields = []string{"recipe", "input"}

// unsafeGlobals are the functions of Lua's base library a recipe does not get: loading code or files,
// printing, changing environments.
var unsafeGlobals = []string{
	"dofile", "loadfile", "load", "loadstring", "require", "module", "print", "_printregs", "getfenv",
	"setfenv", "collectgarbage", "newproxy",
}

// inputMarker tags the table an input constructor returns with its type.
const inputMarker = "__vit_input"

// loaded is a recipe file evaluated in its sandbox: its name, doc, inputs and the table of its fields.
type loaded struct {
	file   string
	state  *lua.LState
	cancel context.CancelFunc
	name   string
	doc    string
	inputs []types.RecipeInput
	lists  map[string]bool // the inputs that are lists: a Lua list in a function, comma-joined in a string
	table  *lua.LTable
}

// -- FILE LOCAL -------------------------------------------------------------

// load evaluates a recipe file in a sandbox (Lua's base, string, table and math libraries, no file, no
// process, a time limit): the file calls recipe "name" { ... } once.
func load(ctx context.Context, file string, source []byte) (*loaded, error) {
	ctx, cancel := context.WithTimeout(ctx, evalTimeout)
	r := &loaded{file: file, cancel: cancel, state: newSandbox()}
	r.state.SetContext(ctx)
	r.register()

	chunk, err := r.state.Load(bytes.NewReader(source), file)
	if err != nil {
		r.close()
		return nil, r.newErr(err.Error())
	}
	r.state.Push(chunk)
	if err := r.state.PCall(0, 0, nil); err != nil {
		r.close()
		return nil, r.newErr(err.Error())
	}
	if r.table == nil {
		r.close()
		return nil, r.newErr(`it declares no recipe: recipe "name" { ... }`)
	}
	if err := r.read(); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *loaded) close() {
	r.state.Close()
	r.cancel()
}

func newSandbox() *lua.LState {
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	for _, lib := range []struct {
		name string
		open lua.LGFunction
	}{
		{lua.BaseLibName, lua.OpenBase},
		{lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath},
	} {
		L.Push(L.NewFunction(lib.open))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	for _, name := range unsafeGlobals {
		L.SetGlobal(name, lua.LNil)
	}
	return L
}

// register gives the recipe its constructors: recipe "name" { ... }, and the inputs str, enum, int, path.
func (r *loaded) register() {
	L := r.state
	L.SetGlobal("recipe", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(1)
		L.Push(L.NewFunction(func(L *lua.LState) int {
			if r.table != nil {
				L.RaiseError("a file declares one recipe, %s is the second", name)
			}
			r.name = name
			r.table = L.CheckTable(1)
			return 0
		}))
		return 1
	}))
	for _, t := range []types.RecipeInputType{types.RecipeInputStr, types.RecipeInputEnum, types.RecipeInputInt, types.RecipeInputPath, types.RecipeInputList} {
		L.SetGlobal(string(t), L.NewFunction(func(L *lua.LState) int {
			spec := L.OptTable(1, L.NewTable())
			spec.RawSetString(inputMarker, lua.LString(t))
			L.Push(spec)
			return 1
		}))
	}
}

// read checks the recipe's table: its API version, its fields, and reads its doc and inputs.
func (r *loaded) read() error {
	var unknown []string
	r.table.ForEach(func(k, _ lua.LValue) {
		key, isString := k.(lua.LString)
		if !isString || !slices.Contains(fields, string(key)) {
			unknown = append(unknown, k.String())
		}
	})
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return r.newErr("no field " + strings.Join(unknown, ", ") + "; its fields: " + strings.Join(fields, ", "))
	}
	api, isNumber := r.table.RawGetString("vit_api").(lua.LNumber)
	if !isNumber || int(api) != APIVersion {
		return r.newErr("vit_api is " + strconv.Itoa(APIVersion) + ", the version of the recipe API it is written for")
	}
	hasAsset := r.table.RawGetString("asset_path") != lua.LNil
	hasChildren := r.table.RawGetString("children") != lua.LNil
	if !hasAsset && !hasChildren {
		return r.newErr("a recipe has an asset_path (where its asset goes, from its attributes), children (the recipes it calls), or both")
	}
	if doc, isString := scalar(r.table.RawGetString("doc")); isString {
		r.doc = doc
	}
	return r.readInputs()
}

func (r *loaded) readInputs() error {
	value := r.table.RawGetString("input")
	if value == lua.LNil {
		return nil
	}
	specs, isTable := value.(*lua.LTable)
	if !isTable {
		return r.newErr("input is a table of inputs: name = str { ... }")
	}
	var err error
	specs.ForEach(func(k, v lua.LValue) {
		if err != nil {
			return
		}
		name, isName := k.(lua.LString)
		spec, isSpec := v.(*lua.LTable)
		var inputType lua.LString
		isMarked := false
		if isSpec {
			inputType, isMarked = spec.RawGetString(inputMarker).(lua.LString)
		}
		if !isName || !isMarked {
			err = r.newErr("input " + k.String() + " is str { ... }, enum { ... }, int { ... }, path { ... } or list { <one of them> }")
			return
		}
		in := types.RecipeInput{Name: string(name), Type: types.RecipeInputType(inputType)}
		in.Optional = lua.LVAsBool(spec.RawGetString("optional"))
		in.Default, _ = scalar(spec.RawGetString("default"))
		itemSpec := spec
		if in.Type == types.RecipeInputList {
			item, isItem := spec.RawGetInt(1).(*lua.LTable)
			var itemType lua.LString
			isItemMarked := false
			if isItem {
				itemType, isItemMarked = item.RawGetString(inputMarker).(lua.LString)
			}
			isNested := isItemMarked && types.RecipeInputType(itemType) == types.RecipeInputList
			if !isItemMarked || isNested {
				err = r.newErr("input " + in.Name + " is a list of str { ... }, enum { ... }, int { ... } or path { ... }")
				return
			}
			in.Item = types.RecipeInputType(itemType)
			itemSpec = item
		}
		in.Pattern, _ = scalar(itemSpec.RawGetString("pattern"))
		for i := 1; i <= itemSpec.MaxN(); i++ {
			if s, isString := scalar(itemSpec.RawGetInt(i)); isString {
				in.Values = append(in.Values, s)
			}
		}
		isEnumWithoutValues := (in.Type == types.RecipeInputEnum || in.Item == types.RecipeInputEnum) && len(in.Values) == 0
		if isEnumWithoutValues {
			err = r.newErr("input " + in.Name + " is an enum of no value: enum { \"a\", \"b\" }")
			return
		}
		r.inputs = append(r.inputs, in)
	})
	slices.SortFunc(r.inputs, func(a, b types.RecipeInput) int { return strings.Compare(a.Name, b.Name) })
	return err
}

// field is a field of the recipe, a function of the variables called with them.
func (r *loaded) field(field string, vars map[string]string) (lua.LValue, error) {
	value := r.table.RawGetString(field)
	fn, isFunction := value.(*lua.LFunction)
	if !isFunction {
		return value, nil
	}
	arg := r.state.NewTable()
	for k, v := range vars {
		if !r.lists[k] {
			arg.RawSetString(k, lua.LString(v))
			continue
		}
		list := r.state.NewTable()
		for _, item := range splitList(v) {
			list.Append(lua.LString(item))
		}
		arg.RawSetString(k, list)
	}
	if err := r.state.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}, arg); err != nil {
		return nil, r.newErr(field + ": " + err.Error())
	}
	result := r.state.Get(-1)
	r.state.Pop(1)
	return result, nil
}

// matches tells whether the whole value matches a Lua pattern.
func (r *loaded) matches(value, pattern string) (bool, error) {
	anchored := pattern
	if !strings.HasPrefix(anchored, "^") {
		anchored = "^" + anchored
	}
	if !strings.HasSuffix(anchored, "$") {
		anchored += "$"
	}
	find := r.state.GetField(r.state.GetGlobal("string"), "find")
	if err := r.state.CallByParam(lua.P{Fn: find, NRet: 1, Protect: true}, lua.LString(value), lua.LString(anchored)); err != nil {
		return false, r.newErr("pattern " + pattern + ": " + err.Error())
	}
	found := r.state.Get(-1)
	r.state.Pop(1)
	return found != lua.LNil, nil
}

// list is the items of a Lua list (1..n).
func (r *loaded) list(field string, value lua.LValue) ([]lua.LValue, error) {
	t, isTable := value.(*lua.LTable)
	if !isTable {
		return nil, r.newErr(field + " is a list { ... }, not a " + value.Type().String())
	}
	items := make([]lua.LValue, 0, t.MaxN())
	for i := 1; i <= t.MaxN(); i++ {
		items = append(items, t.RawGetInt(i))
	}
	return items, nil
}

// tableStrings is a table of named strings (numbers and booleans written as strings), each interpolated.
func (r *loaded) tableStrings(field string, value lua.LValue, vars map[string]string) (map[string]string, error) {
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
		s, isString := scalar(v)
		if !isName || !isString {
			err = r.newErr(field + ": " + k.String() + " = " + v.String() + " is not a name = string")
			return
		}
		out[string(key)], err = r.interpolate(field, s, vars)
	})
	return out, err
}

// scalar is a string, a number or a boolean as a string.
func scalar(value lua.LValue) (string, bool) {
	switch v := value.(type) {
	case lua.LString:
		return string(v), true
	case lua.LNumber:
		return v.String(), true
	case lua.LBool:
		return strconv.FormatBool(bool(v)), true
	}
	return "", false
}

func (r *loaded) newErr(message string) error {
	return types.NewVitError(types.ErrRecipe, []string{"recipe " + r.file + ": " + message}, []any{"recipe", r.file})
}
