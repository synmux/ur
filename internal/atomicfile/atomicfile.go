// Package atomicfile replaces a file in one step, so that a failure part of the
// way through leaves the old one as it was.
package atomicfile

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
)

const maximumNameAttempts = 100

// File is the next version of a file. It is written under another name in the
// same folder until Commit puts it in place.
type File struct {
	temporaryFile *os.File
	path          string
	finished      bool
}

// Create starts the next version of the file at path. The system's umask
// applies to the mode, as for any new file.
func Create(path string, mode fs.FileMode) (*File, error) {
	folder, _ := filepath.Split(path)
	for attempt := 1; ; attempt++ {
		// The file's own name can be too long to add anything to it.
		temporaryPath := folder + "ur-" + strconv.FormatUint(rand.Uint64(), 36) + ".tmp"
		temporaryFile, err := os.OpenFile(temporaryPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) && attempt < maximumNameAttempts {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &File{temporaryFile: temporaryFile, path: path}, nil
	}
}

// Write adds to the file.
func (file *File) Write(contents []byte) (int, error) { return file.temporaryFile.Write(contents) }

// Chmod changes the file's mode, whatever the umask.
func (file *File) Chmod(mode fs.FileMode) error { return file.temporaryFile.Chmod(mode) }

// Commit puts the file in place of the old one. A file that can't be put in
// place is discarded.
func (file *File) Commit() error {
	if file.finished {
		return fs.ErrClosed
	}
	// Some systems only report that the disk is full when a file is closed.
	err := file.temporaryFile.Close()
	if err == nil {
		err = os.Rename(file.temporaryFile.Name(), file.path)
	}
	if err != nil {
		return errors.Join(err, file.Discard())
	}
	file.finished = true
	return nil
}

// Discard deletes the file and leaves the old one. It does nothing after
// Commit, so it can always be deferred.
func (file *File) Discard() error {
	if file.finished {
		return nil
	}
	file.finished = true
	err := file.temporaryFile.Close()
	if errors.Is(err, fs.ErrClosed) { // by Commit
		err = nil
	}
	return errors.Join(err, os.Remove(file.temporaryFile.Name()))
}
