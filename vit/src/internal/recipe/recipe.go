package recipe

import (
	"context"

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
