package atomicfile

// SetReplace changes how the file takes the place of the old one, so that a test
// can make that fail.
func (file *File) SetReplace(replace func(from, to string) error) { file.replace = replace }

// Abandon leaves the file behind, as a program that crashes does. The system closes it
// then, and Windows only removes a file that nobody has open.
func (file *File) Abandon() error { return file.temporaryFile.Close() }
