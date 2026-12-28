//go:build !windows

package atomicfile

// isInUse reports whether a file can't be replaced only because another program
// has it open. That stops nobody here.
func isInUse(error) bool { return false }
