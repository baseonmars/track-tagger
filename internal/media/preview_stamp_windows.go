package media

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const previewUnavailableAttributes = windows.FILE_ATTRIBUTE_OFFLINE |
	windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS |
	windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_DEVICE

type previewFileBasicInfo struct {
	CreationTime   windows.Filetime
	LastAccessTime windows.Filetime
	LastWriteTime  windows.Filetime
	ChangeTime     windows.Filetime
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
		return FileStamp{}, err
	}
	const nameSurrogate = 0x20000000
	if attrTag.Attributes&previewUnavailableAttributes != 0 ||
		attrTag.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && attrTag.Tag&nameSurrogate != 0 {
		return FileStamp{}, ErrWaiting
	}
	var basic previewFileBasicInfo
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return FileStamp{}, err
	}
	var id previewFileIDInfo
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return FileStamp{}, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &info); err != nil {
		return FileStamp{}, err
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	if size <= 0 || basic.Attributes&previewUnavailableAttributes != 0 {
		return FileStamp{}, ErrWaiting
	}
	if basic.ChangeTime == (windows.Filetime{}) || id.FileID == ([2]uint64{}) {
		return FileStamp{}, errNoFileStamp
	}
	return FileStamp{
		Size:       size,
		ModTime:    basic.LastWriteTime.Nanoseconds(),
		ChangeTime: basic.ChangeTime.Nanoseconds(),
		Volume:     id.Volume,
		FileID:     id.FileID,
	}, nil
}
