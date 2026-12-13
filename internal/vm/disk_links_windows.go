package vm

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func CheckPrivateDisk(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.NumberOfLinks != 1 {
		return errors.New("拒绝将共享基线用作可写磁盘")
	}
	return nil
}

func onlyCloneLinks(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 2
}

// os.Remove retries a failed deletion by clearing FILE_ATTRIBUTE_READONLY
// on the inode. Delete only this name, leaving every other link read-only.
func removeBackingLink(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.DeleteFile(name); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, windows.DELETE, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	// FILE_DISPOSITION_INFO_EX 的 Flags 是对齐的 DWORD，未对齐会返回 ERROR_NOACCESS。
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	// Older filesystems may lack this operation. Keep the link and report
	// the error rather than changing permissions on a live template.
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
}
