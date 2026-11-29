//go:build darwin || linux

package media

import (
	"os"
	"syscall"
)

// PreviewFileStamp returns the identity and timestamps of a local regular file
// without reading file content.
func PreviewFileStamp(path string) (FileStamp, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return FileStamp{}, err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 {
		return FileStamp{}, ErrWaiting
	}
	if err = checkPlatformLocal(path, st); err != nil {
		return FileStamp{}, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Ino == 0 {
		return FileStamp{}, errNoFileStamp
	}
	change := previewChangeTime(sys)
	if change == 0 {
		return FileStamp{}, errNoFileStamp
	}
	return FileStamp{
		Size:       st.Size(),
		ModTime:    st.ModTime().UnixNano(),
		ChangeTime: change,
		Volume:     uint64(sys.Dev),
		FileID:     [2]uint64{sys.Ino},
	}, nil
}
