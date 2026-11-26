//go:build !windows

package fsutil

import (
	"os"
	"syscall"
)

func rename(src, dst string) error {
	if err := syscall.Rename(src, dst); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
