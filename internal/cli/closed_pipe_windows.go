package cli

import "syscall"

// errorNoData is what Windows says about a pipe that is being closed.
const errorNoData = syscall.Errno(232)

// closedPipeErrors are what writing to a closed pipe can end with.
var closedPipeErrors = []error{syscall.EPIPE, syscall.ERROR_BROKEN_PIPE, errorNoData}
