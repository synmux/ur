package cli

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/text"
)

const (
	standardOutput = "-"
	// How much of a page to look at to tell whether it is text.
	// http.DetectContentType uses no more.
	sniffedBytes = 512
	newFileMode  = 0o666 // which the umask then limits
	mostLinks    = 40    // as on Linux
)

// pageOutput is where a fetched page goes.
type pageOutput struct {
	// path is empty for standard output, and for a terminal.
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
	output, err := openPageFile(path, app.Stdout, app.Stderr)
	var pathError *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("couldn't save to %s, because its folder doesn't exist", path)
	case errors.As(err, &pathError): // which can name the temporary file
		return nil, fmt.Errorf("couldn't save to %s: %w", path, pathError.Err)
	}
	return output, err
}

// openPageFile prepares a file for a page. A file that one of the streams goes to
// already is only added to.
func openPageFile(path string, streams ...io.Writer) (*pageOutput, error) {
	// This also shows whether the file may be written to. Replacing it only needs
	// permission for the folder.
	existing, err := os.OpenFile(path, os.O_WRONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		target, err := missingFile(path)
		if err != nil {
			return nil, err
		}
		file, err := atomicfile.Create(target, newFileMode)
		if err != nil {
			return nil, err
		}
		return newFileOutput(path, file), nil
	}
	if err != nil {
		if information, statError := os.Stat(path); statError == nil && information.IsDir() {
			return nil, fmt.Errorf("couldn't save to %s, because it's a folder. Add a file name to it", path)
		}
		return nil, err
	}
	// macOS gives other details for the path /dev/stdout than for the file that it
	// leads to, so this asks the open file.
	information, err := existing.Stat()
	if err != nil {
		return nil, errors.Join(err, existing.Close())
	}
	if term.IsTerminal(int(existing.Fd())) { // such as /dev/tty
		return &pageOutput{
			destination: existing, isTerminal: true, commit: existing.Close, discard: func() { _ = existing.Close() },
		}, nil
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
	for _, stream := range streams {
		// Such as /dev/stdout after ">> log.txt". Replacing the file would lose what
		// is in it.
		if isOpenAs(stream, information) {
			return &pageOutput{
				path: path, destination: stream, commit: func() error { return nil }, discard: func() {},
			}, nil
		}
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

// isOpenAs reports whether what is written to the stream ends up in the file.
func isOpenAs(stream io.Writer, file fs.FileInfo) bool {
	opened, isFile := stream.(*os.File)
	if !isFile {
		return false
	}
	information, err := opened.Stat()
	return err == nil && os.SameFile(information, file)
}

// missingFile returns the file to create for a path that leads to none. The path
// can be a link to it, which would otherwise be replaced.
func missingFile(path string) (string, error) {
	next := path
	for range mostLinks + 1 { // the last one looks at what the last link leads to
		// Split and "+" keep a ".." that follows a link, which filepath.Dir and
		// filepath.Join would work out as if it were an ordinary folder.
		folder, name := filepath.Split(next)
		folder, err := filepath.EvalSymlinks(folder)
		if err != nil {
			return "", err
		}
		missing := filepath.Join(folder, name)
		next, err = os.Readlink(missing)
		if errors.Is(err, fs.ErrNotExist) {
			return missing, nil
		}
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(next) {
			next = folder + string(filepath.Separator) + next
		}
	}
	return "", fmt.Errorf("couldn't save to %s, because it leads through too many links", path)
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
	start, err := buffered.Peek(sniffedBytes)
	if !strings.HasPrefix(http.DetectContentType(start), "text/") {
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		return errors.New("the page isn't text, so ur doesn't show it in a terminal. To save it, give --out the name of a file")
	}
	ending := &lastByte{}
	cleaned := text.NewTerminalWriter(io.MultiWriter(terminal, ending))
	_, copyError := io.Copy(cleaned, buffered) // which meets the error of Peek again
	err = errors.Join(copyError, cleaned.Close())
	if ending.wasWritten && ending.value != '\n' {
		// Or the next prompt, or the error, would share the line.
		_, endingError := io.WriteString(terminal, "\n")
		err = cmp.Or(err, endingError)
	}
	return err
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
