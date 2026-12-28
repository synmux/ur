package cli

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"testing"
)

// A website that hangs up has the same error number as a closed pipe.
func TestOnlyFilesHaveClosedPipes(test *testing.T) {
	for _, number := range closedPipeErrors {
		output := fmt.Errorf("couldn't print the page: %w", &fs.PathError{Op: "write", Path: "/dev/stdout", Err: number})
		if !isClosedPipe(output) {
			test.Errorf("isClosedPipe(%q) = false for a file", output)
		}
		website := fmt.Errorf("couldn't get the page: %w", &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", number)})
		if isClosedPipe(website) {
			test.Errorf("isClosedPipe(%q) = true for a website", website)
		}
	}
}
