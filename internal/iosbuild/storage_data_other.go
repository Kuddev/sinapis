//go:build !windows && !linux && !darwin

package iosbuild

import "os"

func nextStorageData(f *os.File, offset, size int64) (int64, error) { return offset, nil }
