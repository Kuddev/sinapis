package vm

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Capture identity on the same shared handle as allocation and link count.
// os.SameFile on Lstat results would reopen both paths with no sharing,
// which can fail while QEMU is reading a backing file.
type diskIdentity struct{ volume, high, low uint32 }

func sameDisk(a, b diskFile) bool { return a.identity == b.identity }

// Only clone and compact callers need the additional os.FileInfo checks.
func inventoryDisk(path string) diskFile { return diskAllocation(path, nil) }

func diskAllocation(path string, stat os.FileInfo) diskFile {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return diskFile{}
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return diskFile{missing: err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_PATH_NOT_FOUND}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil || info.NumberOfLinks == 0 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return diskFile{}
	}
	// FILE_STANDARD_INFO starts with AllocationSize. Sparse and compressed
	// streams expose their physical allocation in FILE_COMPRESSION_INFO.
	class := uint32(windows.FileStandardInfo)
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_SPARSE_FILE|windows.FILE_ATTRIBUTE_COMPRESSED) != 0 {
		class = windows.FileCompressionInfo
	}
	// Both FILE_STANDARD_INFO and FILE_COMPRESSION_INFO begin with LARGE_INTEGER;
	// a byte array does not guarantee the 8-byte alignment required on Win64.
	var data [3]int64
	if err := windows.GetFileInformationByHandleEx(h, class, (*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data))); err != nil {
		return diskFile{}
	}
	n := data[0]
	if n < 0 {
		return diskFile{}
	}
	return diskFile{info: stat, bytes: &n, linked: info.NumberOfLinks > 1,
		identity: diskIdentity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}}
}
