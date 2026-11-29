package media

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const previewUnavailableAttributes = windows.FILE_ATTRIBUTE_OFFLINE |
	windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS |
	windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_DEVICE

type previewFileBasicInfo struct {
	// Windows uses LARGE_INTEGER fields with 8-byte alignment.
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	Attributes     uint32
	_              uint32
}

type previewFileIDInfo struct {
	Volume uint64
	FileID [2]uint64
}

// PreviewFileStamp reads identity and timestamps without opening the data stream.
func PreviewFileStamp(path string) (FileStamp, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return FileStamp{}, err
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		return FileStamp{}, err
	}
	if attrs&previewUnavailableAttributes != 0 {
		return FileStamp{}, ErrWaiting
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return FileStamp{}, err
	}
	defer windows.CloseHandle(handle)

	var attrTag struct {
		Attributes uint32
		Tag        uint32
	}
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&attrTag)), uint32(unsafe.Sizeof(attrTag))); err != nil {
		return FileStamp{}, fmt.Errorf("read Windows file attributes: %w", err)
	}
	const nameSurrogate = 0x20000000
	if attrTag.Attributes&previewUnavailableAttributes != 0 ||
		attrTag.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && attrTag.Tag&nameSurrogate != 0 {
		return FileStamp{}, ErrWaiting
	}
	var basic previewFileBasicInfo
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return FileStamp{}, fmt.Errorf("read Windows file timestamps: %w", err)
	}
	var id previewFileIDInfo
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return FileStamp{}, fmt.Errorf("read Windows file identity: %w", err)
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &info); err != nil {
		return FileStamp{}, fmt.Errorf("read Windows file size: %w", err)
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	if size <= 0 || basic.Attributes&previewUnavailableAttributes != 0 {
		return FileStamp{}, ErrWaiting
	}
	if basic.ChangeTime == 0 || id.FileID == ([2]uint64{}) {
		return FileStamp{}, errNoFileStamp
	}
	// Windows timestamps count 100-nanosecond ticks since 1601-01-01.
	const unixEpoch = 116444736000000000
	return FileStamp{
		Size:       size,
		ModTime:    (basic.LastWriteTime - unixEpoch) * 100,
		ChangeTime: (basic.ChangeTime - unixEpoch) * 100,
		Volume:     id.Volume,
		FileID:     id.FileID,
	}, nil
}
