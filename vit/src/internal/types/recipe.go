package types

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Recipe is what a recipe file declares about itself: its name, what it does, and the inputs it takes.
type Recipe struct {
	Name   string        `json:"name"`
	Doc    string        `json:"doc,omitempty"`
	Inputs []RecipeInput `json:"inputs"`
}

// RecipeInput is one input of a recipe: required unless Optional, its value checked by its type.
type RecipeInput struct {
	Name     string          `json:"name"`
	Type     RecipeInputType `json:"type"`
	Item     RecipeInputType `json:"item,omitempty"` // list: the type of its items, Pattern and Values checking each
	Optional bool            `json:"optional,omitempty"`
	Default  string          `json:"default,omitempty"`
	Pattern  string          `json:"pattern,omitempty"` // str: a Lua pattern the whole value matches
	Values   []string        `json:"values,omitempty"`  // enum: the values allowed
}

type RecipeInputType string

const (
	RecipeInputStr  RecipeInputType = "str"
	RecipeInputEnum RecipeInputType = "enum"
	RecipeInputInt  RecipeInputType = "int"
	RecipeInputPath RecipeInputType = "path"
	RecipeInputList RecipeInputType = "list" // items of the type Item, given comma-separated
)

// RecipePlan is what an add recipe makes of its inputs: the asset to add, at a path computed from its
// attributes, and what to set on it.
type RecipePlan struct {
	Recipe    string                     `json:"recipe"`
	AssetPath string                     `json:"asset_path"`
	Attrs     map[string]string          `json:"attrs,omitempty"`
	Src       string                     `json:"src,omitempty"`
	Message   string                     `json:"message,omitempty"`
	Branches  []string                   `json:"branches,omitempty"`
	Meta      map[string]json.RawMessage `json:"meta,omitempty"` // typed: a number, a string, a boolean, a list or an object
	Sources   []RecipePlanSource         `json:"sources,omitempty"`
	Products  []RecipePlanProduct        `json:"products,omitempty"`
	Storage   []string                   `json:"storage,omitempty"`   // class rules pattern=class, a deeper pattern after
	Subassets []string                   `json:"subassets,omitempty"` // subasset rules name[flags]=template
	Mount     string                     `json:"mount,omitempty"`
	OnExists  RecipeOnExists             `json:"on_exists"`
	Tags      []string                   `json:"tags,omitempty"`     // the tag families to tag the asset with, once done
	Children  []RecipePlanCall           `json:"children,omitempty"` // the recipes it calls, after its asset
}

// RecipePlanCall is a recipe a recipe calls: its name (a recipe next to the caller) or path, and the
// inputs it is given.
type RecipePlanCall struct {
	Recipe string            `json:"recipe"`
	Input  map[string]string `json:"input,omitempty"`
}

type RecipePlanSource struct {
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	Optional bool   `json:"optional,omitempty"` // skipped when its ref does not resolve
}

type RecipePlanProduct struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// RecipeOnExists is what running a recipe does when its asset already exists.
type RecipeOnExists string

const (
	RecipeOnExistsFail RecipeOnExists = "fail"
	RecipeOnExistsSkip RecipeOnExists = "skip"
)

// RecipeLsResult is the recipes of a recipe file, of a folder or of an object's folder (its .lua files).
type RecipeLsResult struct {
	Recipes []RecipeListed `json:"recipes"`
}

// RecipeListed is one recipe of a listing: where it was read (From: a pinned ref and its part, or a file
// path), and what it declares, or why it cannot be read.
type RecipeListed struct {
	From   string  `json:"from"`
	Recipe *Recipe `json:"recipe,omitempty"`
	Error  string  `json:"error,omitempty"`
}

func (r *RecipeLsResult) ToStringSlice() []string {
	var out []string
	for _, l := range r.Recipes {
		if l.Recipe == nil {
			out = append(out, l.From+"  (unreadable: "+l.Error+")")
			continue
		}
		out = append(out, fmt.Sprintf("%-12s %s", l.Recipe.Name, l.Recipe.Doc), "  from "+l.From)
		for _, in := range l.Recipe.Inputs {
			out = append(out, "  "+in.describe())
		}
	}
	return out
}

// describe is an input on one line: its name, type and what it takes.
func (in RecipeInput) describe() string {
	typ := string(in.Type)
	if in.Type == RecipeInputList {
		typ = "list of " + string(in.Item)
	}
	line := fmt.Sprintf("%-10s %-5s", in.Name, typ)
	switch {
	case in.Type == RecipeInputEnum:
		line += " " + strings.Join(in.Values, " | ")
	case in.Pattern != "":
		line += " " + in.Pattern
	}
	if in.Default != "" {
		line += " = " + in.Default
	}
	if in.Optional {
		line += " (optional)"
	}
	return strings.TrimRight(line, " ")
}

// RecipeRunRequest is the inputs of a recipe run; DryRun gives its plan and does nothing.
type RecipeRunRequest struct {
	Inputs map[string]string `json:"inputs,omitempty"`
	DryRun bool              `json:"dry_run,omitempty"`
}

// RecipeRunResult is what a recipe run planned, and where the recipe was read.
type RecipeRunResult struct {
	From   string          `json:"from"`
	Plans  []RecipeRunPlan `json:"plans"` // the recipes of the run that have an asset, in order
	DryRun bool            `json:"dry_run,omitempty"`
	Steps  []RecipeStep    `json:"steps,omitempty"` // a run: what it did, in order
}

// RecipeRunPlan is a recipe of a run: the chain of recipes that called it, where it was read, and its
// plan.
type RecipeRunPlan struct {
	Chain []string    `json:"chain"`
	From  string      `json:"from"`
	Plan  *RecipePlan `json:"plan"`
}

func (r *RecipeRunResult) ToStringSlice() []string {
	if !r.DryRun {
		out := []string{"recipe " + r.From}
		for _, s := range r.Steps {
			line := fmt.Sprintf("  %-8s %-12s %-12s %s", s.Status, s.Recipe, s.Op, s.Target)
			if s.Note != "" {
				line += " (" + s.Note + ")"
			}
			out = append(out, line)
		}
		return out
	}
	out := []string{"recipe " + r.From + " (dry run: nothing done)"}
	for _, rp := range r.Plans {
		out = append(out, "  "+strings.Join(rp.Chain, " > ")+"  (from "+rp.From+")")
		out = append(out, planLines(rp.Plan)...)
	}
	return out
}

// planLines are the lines of a recipe's plan, under its recipe.
func planLines(p *RecipePlan) []string {
	out := []string{"    add        " + p.AssetPath}
	line := func(label, value string) {
		if value != "" {
			out = append(out, fmt.Sprintf("    %-10s %s", label, value))
		}
	}
	line("attr", joinPairs(p.Attrs))
	line("src", p.Src)
	line("message", p.Message)
	line("branches", strings.Join(p.Branches, ", "))
	line("meta", joinRawPairs(p.Meta))
	for _, s := range p.Sources {
		optional := ""
		if s.Optional {
			optional = " (optional)"
		}
		line("source", s.Name+" <- "+s.Ref+optional)
	}
	for _, pr := range p.Products {
		line("product", pr.Name+" -> "+pr.Target)
	}
	line("classes", strings.Join(p.Storage, ", "))
	line("subassets", strings.Join(p.Subassets, ", "))
	line("mount", p.Mount)
	line("tags", strings.Join(p.Tags, ", "))
	line("on exists", string(p.OnExists))
	return out
}

// joinRawPairs writes a table of JSON values as key=value, sorted by key.
func joinRawPairs(m map[string]json.RawMessage) string {
	values := make(map[string]string, len(m))
	for k, v := range m {
		values[k] = string(v)
	}
	return joinPairs(values)
}

// joinPairs writes a table as key=value, sorted by key.
func joinPairs(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, len(keys))
	for i, k := range keys {
		pairs[i] = k + "=" + m[k]
	}
	return strings.Join(pairs, ", ")
}

// RecipeStep is one operation a recipe run did, or skipped (an asset or a dependency that exists, an
// optional source that does not resolve), with why.
type RecipeStep struct {
	Recipe string           `json:"recipe"`
	Op     string           `json:"op"` // add, source add, product add
	Target string           `json:"target"`
	Status RecipeStepStatus `json:"status"`
	Note   string           `json:"note,omitempty"`
}

type RecipeStepStatus string

const (
	RecipeStepDone    RecipeStepStatus = "done"
	RecipeStepSkipped RecipeStepStatus = "skipped"
)
