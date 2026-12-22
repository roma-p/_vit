package fsutil

import (
	"os"
	"syscall"
	"testing"
)

// A read of a file another client replaced since it was opened answers EBADF on NFSv4: it is retried.
func TestAReadAnsweringEBADFIsRetried(t *testing.T) {
	ebadf := &os.PathError{Op: "read", Path: "/prod/.vit/store/tree/34/treenode_x.json", Err: syscall.EBADF}
	calls := 0
	err := RetryRead(3, func() error {
		calls++
		if calls < 2 {
			return ebadf
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err %v after %d calls, want a retry that succeeds", err, calls)
	}
}
