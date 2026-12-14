package fsutil

import (
	"os"
)

func MakeDirectoryReadOnly(dirPath string) error {
	return os.Chmod(dirPath, 0o555)
}

func MakeDirectoryWritable(dirPath string) error {
	return os.Chmod(dirPath, 0o755)
}

func MakeFileReadOnly(filePath string) error {
	return os.Chmod(filePath, 0o444)
}
