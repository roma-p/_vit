package cache

import "vit/internal/types"

func newErrInternal(nestedErr error, message string) error {
	return types.NewInternalVitError(types.ErrDBInternal, nestedErr, []string{message}, nil)
}

func newErrHistoryRead(nestedErr error) error {
	return types.NewInternalVitError(types.ErrHistoryInternal, nestedErr, []string{"failed to read the activity log"}, nil)
}

func newErrRepoNotMounted(repoPath string) error {
	return types.NewVitError(
		types.ErrNoRepo,
		[]string{"no vit repo at " + repoPath + ": not mounted, or moved"},
		[]any{"path", repoPath},
	)
}
