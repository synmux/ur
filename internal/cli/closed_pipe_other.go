//go:build !windows

package cli

import "syscall"

// closedPipeErrors are what writing to a closed pipe can end with.
var closedPipeErrors = []error{syscall.EPIPE}
