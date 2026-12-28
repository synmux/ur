package cli

import (
	"errors"
	"io/fs"
	"os/signal"
	"slices"
	"syscall"
)

// surviveClosedPipes makes writing to a closed pipe an error like any other. It would end
// ur on the spot otherwise, such as in `ur fetch example.com | head`, and leave a device
// on the account.
func surviveClosedPipes() { signal.Ignore(syscall.SIGPIPE) }

// isClosedPipe reports whether something failed because nobody reads ur's output any
// more. A broken connection to a website has the same error number, but it isn't about a
// file.
func isClosedPipe(err error) bool {
	var pathError *fs.PathError
	return errors.As(err, &pathError) && slices.ContainsFunc(closedPipeErrors, func(number error) bool {
		return errors.Is(pathError.Err, number)
	})
}
