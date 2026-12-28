package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/term"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/text"
)

const (
	standardOutput = "-"
	// How much of a page to look at to tell whether it is text, and in which encoding.
	// charset.DetermineEncoding uses no more.
	sniffedBytes = 1024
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
func (app *App) openPageOutput(ctx context.Context, path string) (*pageOutput, error) {
	if path == "" || path == standardOutput {
		return &pageOutput{
			destination: app.Stdout, isTerminal: app.StdoutIsTerminal,
			commit: func() error { return nil }, discard: func() {},
		}, nil
	}
	if number, isDescriptor := descriptorNumber(path); isDescriptor {
		return openDescriptor(path, number, app.Stdout, app.Stderr)
	}
	output, err := openPageFile(ctx, path, app.Stdout, app.Stderr)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("couldn't save to %s, because its folder doesn't exist", path)
	}
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		return nil, &outputError{what: "couldn't save to " + path, cause: err}
	}
	return output, err
}

// descriptorNumber reads a path such as /dev/fd/3. It stands for a file that is open
// already, such as after "3>> log.txt" in a shell.
func descriptorNumber(path string) (number int, isDescriptor bool) {
	if runtime.GOOS == "windows" {
		return 0, false
	}
	switch path {
	case "/dev/stdout":
		return 1, true
	case "/dev/stderr":
		return 2, true
	}
	for _, folder := range []string{"/dev/fd/", "/proc/self/fd/"} {
		if digits, isThere := strings.CutPrefix(path, folder); isThere {
			number, err := strconv.ParseUint(digits, 10, 31)
			return int(number), err == nil
		}
	}
	return 0, false
}

// openDescriptor prepares a file that is open already. Opening its path would open the
// file a second time, from its start, and lose what is in it.
func openDescriptor(path string, number int, streams ...io.Writer) (*pageOutput, error) {
	output := &pageOutput{path: path, commit: func() error { return nil }, discard: func() {}}
	for _, stream := range streams {
		if file, isFile := stream.(*os.File); isFile && int(file.Fd()) == number {
			output.destination = stream
		}
	}
	if output.destination == nil {
		file := os.NewFile(uintptr(number), path)
		output.destination, output.commit, output.discard = file, file.Close, func() { _ = file.Close() }
	}
	// Nothing is written yet, but this fails if nothing can be.
	if _, err := output.destination.Write(nil); err != nil {
		return nil, &outputError{what: "couldn't save to " + path, cause: err}
	}
	if term.IsTerminal(number) {
		output.path, output.isTerminal = "", true
	}
	return output, nil
}

// openForWriting opens a file that exists. A named pipe keeps it waiting until somebody
// reads from the other end, which may never happen.
func openForWriting(ctx context.Context, path string) (*os.File, error) {
	type outcome struct {
		file *os.File
		err  error
	}
	opened := make(chan outcome, 1)
	go func() {
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		opened <- outcome{file, err}
	}()
	select {
	case result := <-opened:
		return result.file, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// openPageFile prepares a file for a page. A file that one of the streams goes to
// already is only added to.
func openPageFile(ctx context.Context, path string, streams ...io.Writer) (*pageOutput, error) {
	// This also shows whether the file may be written to. Replacing it only needs
	// permission for the folder.
	existing, err := openForWriting(ctx, path)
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
	return &pageOutput{path: path, destination: file, commit: file.CommitOrCopy, discard: func() { _ = file.Discard() }}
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
		return size, &outputError{what: destination.what, cause: err}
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
	// This meets the error of Peek again.
	_, copyError := io.Copy(cleaned, transform.NewReader(buffered, decoderFor(start)))
	err = errors.Join(copyError, cleaned.Close())
	if ending.wasWritten && ending.value != '\n' {
		// Or the next prompt, or the error, would share the line.
		_, endingError := io.WriteString(terminal, "\n")
		err = cmp.Or(err, endingError)
	}
	return err
}

// decoderFor returns what turns a page into UTF-8, judging by how the page starts.
func decoderFor(start []byte) transform.Transformer {
	encoding, name, _ := charset.DetermineEncoding(start, "")
	// Windows-1252 is also the answer when the start says nothing.
	if name == "utf-8" || name == "windows-1252" {
		return unicode.BOMOverride(lenientDecoder{})
	}
	return unicode.BOMOverride(encoding.NewDecoder())
}

// lenientDecoder reads UTF-8, and takes what isn't for Windows-1252, which is what older
// pages in western languages use. Text in that hardly ever looks like UTF-8.
type lenientDecoder struct{ transform.NopResetter }

func (lenientDecoder) Transform(decoded, page []byte, atEnd bool) (written, read int, err error) {
	for read < len(page) {
		if !atEnd && !utf8.FullRune(page[read:]) {
			return written, read, transform.ErrShortSrc
		}
		character, size := utf8.DecodeRune(page[read:])
		if character == utf8.RuneError && size == 1 {
			character = charmap.Windows1252.DecodeByte(page[read])
		}
		if written+utf8.RuneLen(character) > len(decoded) {
			return written, read, transform.ErrShortDst
		}
		written += utf8.EncodeRune(decoded[written:], character)
		read += size
	}
	return written, read, nil
}

// describedWriter says what failed when it can't write.
type describedWriter struct {
	output io.Writer
	what   string
}

func (writer *describedWriter) Write(contents []byte) (int, error) {
	count, err := writer.output.Write(contents)
	if err != nil {
		err = &outputError{what: writer.what, cause: err}
	}
	return count, err
}

// outputError is a page that couldn't be written. Its message leaves out the path in the
// cause, which can be that of a temporary file.
type outputError struct {
	what  string
	cause error
}

func (failed *outputError) Error() string {
	reason := failed.cause
	var pathError *fs.PathError
	var linkError *os.LinkError
	switch {
	case errors.As(reason, &pathError):
		reason = pathError.Err
	case errors.As(reason, &linkError):
		reason = linkError.Err
	}
	return failed.what + ": " + reason.Error()
}

func (failed *outputError) Unwrap() error { return failed.cause }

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
