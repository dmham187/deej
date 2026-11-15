// +build windows

package deej

import (
	"os"

	"golang.org/x/sys/windows"
)

// redirectCrashOutput makes everything written to standard error (which is where the Go runtime prints a
// panic's stack trace or a fatal error) go to the given file. A GUI build has no console, so without this such
// a crash leaves nothing behind
func redirectCrashOutput(file *os.File) {
	if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(file.Fd())); err != nil {
		return
	}

	os.Stderr = file
}
