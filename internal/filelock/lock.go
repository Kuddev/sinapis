// Package filelock provides process-scoped ownership that is released on a crash.
package filelock

import (
	"errors"
	"fmt"
	"os"
)

var ErrBusy = errors.New("资源正在被另一个 Sinapis 进程使用")

type Lock struct{ file *os.File }

// File is only for inheritance into an engine subprocess, which keeps the lock
// alive if its supervising daemon exits unexpectedly. Do not close it directly.
func (l *Lock) File() *os.File { return l.file }

func Acquire(path string) (*Lock, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("锁文件不是普通文件：%s", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := tryLock(f); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{file: f}, nil
}

func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return f.Close()
}
