package fsutil

import "syscall"

// the Linux NFS client answers EREMOTEIO for a server error it cannot map, seen when a file is opened
// while another client replaces it; and EBADF to a read of a file another client replaced since it was
// opened (NFSv4: its open state is gone). Opening it again reads the new one.
var transientErrors = []error{syscall.EREMOTEIO, syscall.EBADF}
