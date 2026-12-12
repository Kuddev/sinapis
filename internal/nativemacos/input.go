package nativemacos

import (
	"fmt"
	"os"
)

func openRegular(name string) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("需要普通文件 %s", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !os.SameFile(before, info) || info.Size() != before.Size() {
		f.Close()
		return nil, nil, fmt.Errorf("打开时文件发生变化 %s", name)
	}
	return f, info, nil
}
