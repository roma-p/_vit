package db

import (
	"vit/internal/types"
)

// -- FILE LOCAL -------------------------------------------------------------

func newErrDBInternal(nestedErr error, message string) error {
	return types.NewInternalVitError(types.ErrDBInternal, nestedErr, []string{message}, nil)
}
