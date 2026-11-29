package media

import "syscall"

func previewChangeTime(st *syscall.Stat_t) int64 {
	return st.Ctimespec.Nano()
}
