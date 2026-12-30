package types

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
)

// RecipePlan is what an add recipe makes of its inputs: the asset to add, at a path computed from its
// attributes, and what to set on it.
type RecipePlan struct {
	Recipe    string              `json:"recipe"`
	AssetPath string              `json:"asset_path"`
	Attrs     map[string]string   `json:"attrs,omitempty"`
	Src       string              `json:"src,omitempty"`
	Message   string              `json:"message,omitempty"`
	Branches  []string            `json:"branches,omitempty"`
	Meta      map[string]string   `json:"meta,omitempty"`
	Sources   []RecipePlanSource  `json:"sources,omitempty"`
	Products  []RecipePlanProduct `json:"products,omitempty"`
	Storage   []string            `json:"storage,omitempty"`   // class rules pattern=class, a deeper pattern after
	Subassets []string            `json:"subassets,omitempty"` // subasset rules name[flags]=template
	Mount     string              `json:"mount,omitempty"`
	OnExists  RecipeOnExists      `json:"on_exists"`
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
