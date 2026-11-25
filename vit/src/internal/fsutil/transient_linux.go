package fsutil

import "syscall"

// the Linux NFS client answers EREMOTEIO for a server error it cannot map, seen when a file is opened
// while another client replaces it.
var transientErrors = []error{syscall.EREMOTEIO}
