package atomicfile

import (
	"errors"
	"syscall"
)

const errorSharingViolation syscall.Errno = 32

// isInUse reports whether a file can't be replaced only because another program
// has it open. Windows answers that with one error or the other, and access denied
// has other reasons too.
func isInUse(err error) bool {
	return errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
