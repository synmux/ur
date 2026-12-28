package atomicfile

// SetReplace changes how the file takes the place of the old one, so that a test
// can make that fail.
func (file *File) SetReplace(replace func(from, to string) error) { file.replace = replace }
