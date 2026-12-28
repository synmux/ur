// Package atomicfile replaces a file in one step, so that a failure part of the
// way through leaves the old one as it was.
package atomicfile

import (
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maximumNameAttempts = 100
	// Every temporary name is a random number between these two.
	namePrefix = "ur-"
	nameSuffix = ".tmp"
	nameBase   = 36

	replaceRetryDelay  = 20 * time.Millisecond
	longestReplaceWait = time.Second
)

// File is the next version of a file. It is written under another name in the
// same folder until Commit puts it in place.
type File struct {
	temporaryFile *os.File
	path          string
	// replace puts one file in the place of another.
	replace  func(from, to string) error
	finished bool
}

// Create starts the next version of the file at path. The system's umask
// applies to the mode, as for any new file.
func Create(path string, mode fs.FileMode) (*File, error) {
	folder, _ := filepath.Split(path)
	for attempt := 1; ; attempt++ {
		// The file's own name can be too long to add anything to it.
		temporaryPath := folder + namePrefix + strconv.FormatUint(rand.Uint64(), nameBase) + nameSuffix
		temporaryFile, err := os.OpenFile(temporaryPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) && attempt < maximumNameAttempts {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &File{temporaryFile: temporaryFile, path: path, replace: rename}, nil
	}
}

// Write adds to the file.
func (file *File) Write(contents []byte) (int, error) { return file.temporaryFile.Write(contents) }

// Chmod changes the file's mode, whatever the umask.
func (file *File) Chmod(mode fs.FileMode) error { return file.temporaryFile.Chmod(mode) }

// Commit puts the file in place of the old one. A file that can't be put in
// place is discarded.
func (file *File) Commit() error { return file.commit(file.replace) }

// CommitOrCopy is Commit for a place where a file can be written to but not
// replaced. One that is mounted by itself into a container is such a file, and so
// is somebody else's in a folder where people may only remove their own. The new
// contents are then copied into the file that is there, so a failure part of the
// way through can damage it. It never follows a link, which somebody else can have
// put there in the meantime.
func (file *File) CommitOrCopy() error {
	return file.commit(func(from, to string) error {
		err := file.replace(from, to)
		if err == nil {
			return nil
		}
		expected, statError := os.Lstat(to)
		if statError != nil || !expected.Mode().IsRegular() {
			return err
		}
		if err := overwrite(from, to, expected); err != nil {
			return err
		}
		// The new contents are in place, so what can't be removed is no failure.
		_ = os.Remove(from)
		return nil
	})
}

// commit completes the file and hands its path and the wanted one to a function
// that puts it in place.
func (file *File) commit(putInPlace func(from, to string) error) error {
	if file.finished {
		return fs.ErrClosed
	}
	// After a power cut, a new name could otherwise lead to an empty file.
	err := file.temporaryFile.Sync()
	if err == nil {
		// Some systems only report that the disk is full when a file is closed.
		err = file.temporaryFile.Close()
	}
	if err == nil {
		err = putInPlace(file.temporaryFile.Name(), file.path)
	}
	if err != nil {
		return errors.Join(err, file.Discard())
	}
	file.finished = true
	return nil
}

// overwrite copies the contents of one file into another that exists, which has to be
// the expected one.
func overwrite(from, to string, expected fs.FileInfo) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	existing, err := os.OpenFile(to, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	opened, err := existing.Stat()
	if err == nil && !os.SameFile(opened, expected) {
		err = &fs.PathError{Op: "write", Path: to, Err: errors.New("another file has taken its place")}
	}
	if err == nil {
		err = existing.Truncate(0)
	}
	if err == nil {
		_, err = io.Copy(existing, source)
	}
	if err == nil {
		err = existing.Sync()
	}
	return errors.Join(err, existing.Close())
}

// rename puts a file in the place of another. On Windows that fails for as long as
// another program reads the old file, which is over in a moment when it is ur.
func rename(from, to string) error {
	for deadline := time.Now().Add(longestReplaceWait); ; time.Sleep(replaceRetryDelay) {
		err := os.Rename(from, to)
		if err == nil || !isInUse(err) || time.Now().After(deadline) {
			return err
		}
	}
}

// RemoveAbandoned deletes the files that Create made in a folder and that nobody
// finished, because the program ended first. A younger file than the age can
// belong to a program that is still running.
func RemoveAbandoned(folder string, age time.Duration) error {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var problems []error
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !isTemporaryName(entry.Name()) {
			continue
		}
		information, err := entry.Info()
		if err == nil && time.Since(information.ModTime()) > age {
			// filepath.Join would work out a ".." that follows a link as if that were an
			// ordinary folder, and so lead to another one than ReadDir.
			err = os.Remove(folder + string(filepath.Separator) + entry.Name())
		}
		if !errors.Is(err, fs.ErrNotExist) { // because another program finished it
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// isTemporaryName reports whether Create can have chosen a name.
func isTemporaryName(name string) bool {
	middle, hasPrefix := strings.CutPrefix(name, namePrefix)
	middle, hasSuffix := strings.CutSuffix(middle, nameSuffix)
	number, err := strconv.ParseUint(middle, nameBase, 64)
	return hasPrefix && hasSuffix && err == nil && strconv.FormatUint(number, nameBase) == middle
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
