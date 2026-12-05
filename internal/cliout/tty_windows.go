//go:build windows

package cliout

import (
	"io"
	"os"
	"syscall"
)

// isTerminal reports whether w is a real console.
//
// GetConsoleMode is the direct check, but it wants read access on the handle
// and a standard output handle only carries write access. The type of the
// handle is the fallback: only a console is a character device, a pipe stays
// a pipe and a redirected file stays a disk file.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	handle := syscall.Handle(f.Fd())

	var mode uint32
	if err := syscall.GetConsoleMode(handle, &mode); err == nil {
		return true
	}

	kind, err := syscall.GetFileType(handle)
	if err != nil {
		return false
	}
	return kind == syscall.FILE_TYPE_CHAR
}
