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
