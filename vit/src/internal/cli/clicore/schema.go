package clicore

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// Schema describes every command of the tree and the types of their results, for programs driving
// vit. Type names: string, bool, int, float, time, json (any JSON value), list<T>, map<string,T>,
// T? (null allowed) or the name of an entry of Types.
type Schema struct {
	GlobalFlags []SchemaFlag                 `json:"global_flags"`
	Commands    []SchemaCommand              `json:"commands"`
	Types       map[string]map[string]string `json:"types"`
}

type SchemaCommand struct {
	Command     string       `json:"command"`
	Description string       `json:"description"`
	Args        []SchemaArg  `json:"args"`
	Flags       []SchemaFlag `json:"flags"`
	Result      string       `json:"result,omitempty"`
}

type SchemaArg struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Variadic bool   `json:"variadic,omitempty"`
	Usage    string `json:"usage,omitempty"`
}

type SchemaFlag struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Default any    `json:"default"`
	Usage   string `json:"usage"`
}

func (s *Schema) ToStringSlice() []string {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return []string{err.Error()}
	}
	return strings.Split(string(b), "\n")
}

func (c *CmdTree) BuildSchema() (*Schema, error) {
	s := &Schema{
		GlobalFlags: []SchemaFlag{
			{Name: "json", Type: "bool", Default: false, Usage: "Enable JSON output format"},
			{Name: "debug", Type: "bool", Default: false, Usage: "Enable debug logging"},
			{Name: "v", Type: "bool", Default: false, Usage: "Enable verbose logging"},
		},
		Types: map[string]map[string]string{},
	}
	for _, cmd := range c.walkAPICommands("", nil) {
		p := cmd.Tree.ArgParser
		sc := SchemaCommand{
			Command:     strings.Join(cmd.CmdParts, " "),
			Description: cmd.Tree.Description,
			Args:        []SchemaArg{},
			Flags:       []SchemaFlag{},
		}
		for _, a := range p.PosArgs {
			sc.Args = append(sc.Args, SchemaArg{Name: a, Required: true})
		}
		for _, a := range p.OptionalPosArgs {
			sc.Args = append(sc.Args, SchemaArg{Name: a})
		}
		if p.variadicDefined {
			sc.Args = append(sc.Args, SchemaArg{Name: p.variadicDef.name, Variadic: true, Usage: p.variadicDef.usage})
		}
		for _, name := range p.apiFlagNames() {
			d := p.flagDefs[name]
			sc.Flags = append(sc.Flags, SchemaFlag{Name: name, Type: d.flagType, Default: d.defaultVal, Usage: d.usage})
		}
		if cmd.Tree.ResultType != nil {
			name, err := schemaType(reflect.TypeOf(cmd.Tree.ResultType), s.Types)
			if err != nil {
				return nil, fmt.Errorf("command %s: %w", sc.Command, err)
			}
			sc.Result = name
		}
		s.Commands = append(s.Commands, sc)
	}
	return s, nil
}

func schemaType(t reflect.Type, types map[string]map[string]string) (string, error) {
	switch {
	case t == reflect.TypeOf(time.Time{}):
		return "time", nil
	case t == reflect.TypeOf(json.RawMessage{}):
		return "json", nil
	}
	switch t.Kind() {
	case reflect.String:
		return "string", nil
	case reflect.Bool:
		return "bool", nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "int", nil
	case reflect.Float32, reflect.Float64:
		return "float", nil
	case reflect.Interface:
		return "json", nil
	case reflect.Pointer:
		inner, err := schemaType(t.Elem(), types)
		return inner + "?", err
	case reflect.Slice, reflect.Array:
		inner, err := schemaType(t.Elem(), types)
		return "list<" + inner + ">", err
	case reflect.Map:
		inner, err := schemaType(t.Elem(), types)
		return "map<string," + inner + ">", err
	case reflect.Struct:
		if _, seen := types[t.Name()]; !seen {
			types[t.Name()] = map[string]string{}
			if err := schemaFields(t, types[t.Name()], types); err != nil {
				return "", err
			}
		}
		return t.Name(), nil
	}
	return "", fmt.Errorf("type %s: unsupported kind %s", t, t.Kind())
}

func schemaFields(t reflect.Type, fields map[string]string, types map[string]map[string]string) error {
	for i := range t.NumField() {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		isSkippedByJSON := tag == "-"
		isPrivate := !field.IsExported() && !field.Anonymous
		if isSkippedByJSON || isPrivate {
			continue
		}
		isEmbeddedStruct := field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct
		if isEmbeddedStruct {
			if err := schemaFields(field.Type, fields, types); err != nil {
				return err
			}
			continue
		}
		if name == "" {
			name = field.Name
		}
		ft, err := schemaType(field.Type, types)
		if err != nil {
			return fmt.Errorf("field %s.%s: %w", t, field.Name, err)
		}
		fields[name] = ft
	}
	return nil
}
