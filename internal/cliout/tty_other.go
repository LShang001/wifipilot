//go:build !windows

package cliout

import (
	"io"
	"os"
	"syscall"
)

// isTerminal reports whether w is a real terminal.
//
// A character device is a terminal; a pipe, a socket or a regular file is
// not.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return false
	}
	return st.Mode&syscall.S_IFMT == syscall.S_IFCHR
}
