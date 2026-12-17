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
	return acquire(path, false)
}

// AcquireForEngine keeps write exclusion tied to an inheritable file object
// even when the supervising daemon exits before it binds the engine to a job.
func AcquireForEngine(path string) (*Lock, error) {
	return acquire(path, true)
}

func acquire(path string, forEngine bool) (*Lock, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("锁文件不是普通文件：%s", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := openLock(path, forEngine)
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
