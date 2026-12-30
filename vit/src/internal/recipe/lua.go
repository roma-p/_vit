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
	"products", "storage", "subassets", "mount", "on_exists",
}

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
	for _, t := range []types.RecipeInputType{types.RecipeInputStr, types.RecipeInputEnum, types.RecipeInputInt, types.RecipeInputPath} {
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
			err = r.newErr("input " + k.String() + " is str { ... }, enum { ... }, int { ... } or path { ... }")
			return
		}
		in := types.RecipeInput{Name: string(name), Type: types.RecipeInputType(inputType)}
		in.Optional = lua.LVAsBool(spec.RawGetString("optional"))
		in.Default, _ = scalar(spec.RawGetString("default"))
		in.Pattern, _ = scalar(spec.RawGetString("pattern"))
		for i := 1; i <= spec.MaxN(); i++ {
			if s, isString := scalar(spec.RawGetInt(i)); isString {
				in.Values = append(in.Values, s)
			}
		}
		isEnumWithoutValues := in.Type == types.RecipeInputEnum && len(in.Values) == 0
		if isEnumWithoutValues {
			err = r.newErr("input " + in.Name + " is an enum of no value: enum { \"a\", \"b\" }")
			return
		}
		r.inputs = append(r.inputs, in)
	})
	slices.SortFunc(r.inputs, func(a, b types.RecipeInput) int { return strings.Compare(a.Name, b.Name) })
	return err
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
