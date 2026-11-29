package media

import "errors"

// FileStamp is metadata used to invalidate preview evidence. It does not
// establish content identity for review, apply, or undo.
type FileStamp struct {
	Size       int64
	ModTime    int64
	ChangeTime int64
	Volume     uint64
	FileID     [2]uint64
}

var errNoFileStamp = errors.New("reliable preview file stamp unavailable")
