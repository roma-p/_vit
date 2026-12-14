package db

import (
	"vit/internal/types"
)

// -- FILE LOCAL -------------------------------------------------------------

func newErrHistoryRead(nestedErr error) error {
	return types.NewInternalVitError(types.ErrHistoryInternal, nestedErr, []string{"failed to read the activity log"}, nil)
}

func newErrDBInternal(nestedErr error, message string) error {
	return types.NewInternalVitError(types.ErrDBInternal, nestedErr, []string{message}, nil)
}
