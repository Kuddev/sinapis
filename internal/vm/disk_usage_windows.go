package vm

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func diskAllocation(path string, _ os.FileInfo) (int64, bool, bool) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false, false
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, false, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil || info.NumberOfLinks == 0 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return 0, false, false
	}
	// FILE_STANDARD_INFO starts with AllocationSize. Sparse and compressed
	// streams expose their physical allocation in FILE_COMPRESSION_INFO.
	class := uint32(windows.FileStandardInfo)
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_SPARSE_FILE|windows.FILE_ATTRIBUTE_COMPRESSED) != 0 {
		class = windows.FileCompressionInfo
	}
	// 两种结构都以 LARGE_INTEGER 开头，字节数组无法保证 Win64 要求的 8 字节对齐。
	var data [3]int64
	if err := windows.GetFileInformationByHandleEx(h, class, (*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data))); err != nil {
		return 0, false, false
	}
	return data[0], info.NumberOfLinks > 1, data[0] >= 0
}
