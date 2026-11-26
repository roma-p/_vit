//go:build !linux && !darwin

package fsutil

import "os"

func deviceOf(os.FileInfo) (uint64, bool) { return 0, false }

func isNetworkFS(string) bool { return false }
