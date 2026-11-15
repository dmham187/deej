// +build !windows

package deej

import "os"

// redirectCrashOutput does nothing here: on Linux deej runs from a terminal or a service that keeps the
// standard error output
func redirectCrashOutput(file *os.File) {}
