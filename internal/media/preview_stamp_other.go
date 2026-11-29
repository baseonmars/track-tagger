//go:build !darwin && !linux && !windows

package media

// PreviewFileStamp is unavailable on this platform.
func PreviewFileStamp(string) (FileStamp, error) {
	return FileStamp{}, errNoFileStamp
}
