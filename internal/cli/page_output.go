package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/text"
)

const (
	standardOutput = "-"
	// How much of a page to look at to tell whether it is text.
	// http.DetectContentType uses no more.
	sniffedBytes = 512
	newFileMode  = 0o666 // which the umask then limits
)

// pageOutput is where a fetched page goes.
type pageOutput struct {
	// path is empty for standard output.
	path        string
	destination io.Writer
	// isTerminal says that a person looks at the page as it arrives.
	isTerminal bool
	// commit completes a file, and discard gives up on one. Discarding a file
	// that is complete does nothing.
	commit  func() error
	discard func()
}

func (output *pageOutput) isFile() bool { return output.path != "" }

// openPageOutput prepares the place for a page. An existing file stays as it is
// until the whole page has been written.
func (app *App) openPageOutput(path string) (*pageOutput, error) {
	if path == "" || path == standardOutput {
		return &pageOutput{
			destination: app.Stdout, isTerminal: app.StdoutIsTerminal,
			commit: func() error { return nil }, discard: func() {},
		}, nil
	}
	output, err := openPageFile(path)
	var pathError *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("couldn't save to %s, because its folder doesn't exist", path)
	case errors.As(err, &pathError): // which can name the temporary file
		return nil, fmt.Errorf("couldn't save to %s: %w", path, pathError.Err)
	}
	return output, err
}

func openPageFile(path string) (*pageOutput, error) {
	information, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		file, err := atomicfile.Create(path, newFileMode)
		if err != nil {
			return nil, err
		}
		return newFileOutput(path, file), nil
	}
	if err != nil {
		return nil, err
	}
	if information.IsDir() {
		return nil, fmt.Errorf("couldn't save to %s, because it's a folder. Add a file name to it", path)
	}
	// Opening the file shows whether it may be written to. Replacing it only
	// needs permission for the folder.
	existing, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	if !information.Mode().IsRegular() {
		// There is nothing to replace in a pipe or a device such as /dev/null.
		return &pageOutput{
			path: path, destination: existing, commit: existing.Close, discard: func() { _ = existing.Close() },
		}, nil
	}
	if err := existing.Close(); err != nil {
		return nil, err
	}
	target, err := filepath.EvalSymlinks(path) // or a link would be replaced instead of its file
	if err != nil {
		return nil, err
	}
	file, err := atomicfile.Create(target, information.Mode().Perm())
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(information.Mode().Perm()); err != nil {
		return nil, errors.Join(err, file.Discard())
	}
	return newFileOutput(path, file), nil
}

func newFileOutput(path string, file *atomicfile.File) *pageOutput {
	return &pageOutput{path: path, destination: file, commit: file.Commit, discard: func() { _ = file.Discard() }}
}

// write copies a whole page and completes the output. It returns how many bytes
// the page has. Errors from reading the page are passed on as they are.
func (output *pageOutput) write(page io.Reader) (int64, error) {
	destination := &describedWriter{output: output.destination, what: "couldn't print the page"}
	if output.isFile() {
		destination.what = "couldn't save to " + output.path
	}
	if output.isTerminal {
		return 0, writeToTerminal(destination, page)
	}
	size, err := io.Copy(destination, page)
	if err != nil {
		return size, err
	}
	if err := output.commit(); err != nil {
		return size, fmt.Errorf("%s: %w", destination.what, err)
	}
	return size, nil
}

// writeToTerminal shows a page without what could disturb the terminal. It
// refuses anything that isn't text.
func writeToTerminal(terminal io.Writer, page io.Reader) error {
	buffered := bufio.NewReaderSize(page, sniffedBytes)
	start, _ := buffered.Peek(sniffedBytes) // an error comes back when the page is copied
	if !strings.HasPrefix(http.DetectContentType(start), "text/") {
		return errors.New("the page isn't text, so ur doesn't show it here. Save it to a file with --out")
	}
	cleaned := text.NewTerminalWriter(terminal)
	ending := &lastByte{}
	_, copyError := io.Copy(io.MultiWriter(cleaned, ending), buffered)
	if err := errors.Join(copyError, cleaned.Close()); err != nil {
		return err
	}
	if ending.wasWritten && ending.value != '\n' {
		_, err := io.WriteString(terminal, "\n") // or the next prompt would share the line
		return err
	}
	return nil
}

// describedWriter says what failed when it can't write.
type describedWriter struct {
	output io.Writer
	what   string
}

func (writer *describedWriter) Write(contents []byte) (int, error) {
	count, err := writer.output.Write(contents)
	if err != nil {
		err = fmt.Errorf("%s: %w", writer.what, err)
	}
	return count, err
}

// lastByte remembers the end of what is written to it.
type lastByte struct {
	value      byte
	wasWritten bool
}

func (last *lastByte) Write(contents []byte) (int, error) {
	if len(contents) > 0 {
		last.value = contents[len(contents)-1]
		last.wasWritten = true
	}
	return len(contents), nil
}
