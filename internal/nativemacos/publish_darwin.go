package nativemacos

import "golang.org/x/sys/unix"

func publishBundle(stage, dir string) error {
	return unix.RenamexNp(stage, dir, unix.RENAME_EXCL)
}
