//go:build cgo

package peer

/*
#include <libproc.h>
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// Exe is the file pid is running, as the kernel names it (proc_pidpath),
// with symbolic links resolved. The path in its arguments is the
// process's to rewrite, so it is never read.
func Exe(pid int) (string, error) {
	buf := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	n, err := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return "", fmt.Errorf("no executable for process %d: %v", pid, err)
	}
	return string(buf[:n]), nil
}
