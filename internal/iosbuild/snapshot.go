package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const snapshotBlockSize = 4096
const originalSnapshotPrefix = "com.apple.os.update-"
const installedSnapshotPrefix = "orig-fs.disabled.rn-"

type SnapshotFlip struct {
	Records int `json:"records"`
	Blocks  int `json:"blocks"`
}

type snapshotPatch struct {
	Offset int64
	Before []byte
	After  []byte
}

type snapshotJournal struct {
	Disk    string
	Size    int64
	Records int
	Patches []snapshotPatch
}

// FlipRootSnapshots selects the live System volume after CFW installation.
// The caller must hold the stopped VM's disk lock. A durable journal permits
// replay after cancellation without accepting unrelated metadata changes.
// See the pinned vphone-cli VPhoneAPFSSnapshot.swift implementation and NOTICE.
func FlipRootSnapshots(ctx context.Context, disk, journalPath string) (SnapshotFlip, error) {
	var result SnapshotFlip
	if !filepath.IsAbs(disk) || !filepath.IsAbs(journalPath) || disk == journalPath {
		return result, errors.New("snapshot flip requires separate absolute disk and journal paths")
	}
	stat, err := os.Lstat(disk)
	if err != nil {
		return result, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < snapshotBlockSize || stat.Size() > 2048<<30 {
		return result, errors.New("invalid raw disk")
	}
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		return result, err
	}
	defer f.Close()
	var journal snapshotJournal
	jf, err := os.Open(journalPath)
	if err == nil {
		data, readErr := io.ReadAll(io.LimitReader(jf, 8<<20+1))
		jf.Close()
		if readErr != nil {
			return result, readErr
		}
		if len(data) > 8<<20 {
			return result, errors.New("snapshot journal exceeds limit")
		}
		if err = json.Unmarshal(data, &journal); err != nil {
			return result, err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		journal = snapshotJournal{Disk: disk, Size: stat.Size()}
		buffer := make([]byte, 1<<20)
		already := 0
		for offset := int64(0); offset < stat.Size(); {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			next, err := nextStorageData(f, offset, stat.Size())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return result, err
			}
			if next > offset {
				offset = next / snapshotBlockSize * snapshotBlockSize
			}
			count := min(int64(len(buffer)), stat.Size()-offset)
			n, err := f.ReadAt(buffer[:count], offset)
			if err != nil && err != io.EOF {
				return result, err
			}
			for i := 0; i+snapshotBlockSize <= n; i += snapshotBlockSize {
				block := buffer[i : i+snapshotBlockSize]
				if !bytes.Contains(block, []byte(originalSnapshotPrefix)) && !bytes.Contains(block, []byte(installedSnapshotPrefix)) {
					continue
				}
				if binary.LittleEndian.Uint64(block) != apfsChecksum(block) {
					continue
				}
				after, records, flipped := rewriteSnapshotBlock(block)
				already += flipped
				if records == 0 {
					continue
				}
				journal.Records += records
				journal.Patches = append(journal.Patches, snapshotPatch{Offset: offset + int64(i), Before: bytes.Clone(block), After: after})
				if len(journal.Patches) > 512 {
					return result, errors.New("too many root snapshot metadata blocks")
				}
			}
			if n == 0 {
				return result, io.ErrUnexpectedEOF
			}
			offset += int64(n)
		}
		if journal.Records == 0 {
			if already == 0 {
				return result, errors.New("no verified original or installed root snapshot records")
			}
			return SnapshotFlip{Records: already}, nil
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err = saveSnapshotJournal(journalPath, journal); err != nil {
			return result, err
		}
	} else {
		return result, err
	}
	if journal.Disk != disk || journal.Size != stat.Size() || len(journal.Patches) == 0 || len(journal.Patches) > 512 {
		return result, errors.New("snapshot journal does not match the raw disk")
	}
	records := 0
	previous := int64(-1)
	for _, patch := range journal.Patches {
		if patch.Offset < 0 || patch.Offset%snapshotBlockSize != 0 || patch.Offset <= previous || patch.Offset+snapshotBlockSize > stat.Size() || len(patch.Before) != snapshotBlockSize || len(patch.After) != snapshotBlockSize {
			return result, errors.New("invalid snapshot journal block")
		}
		previous = patch.Offset
		if binary.LittleEndian.Uint64(patch.Before) != apfsChecksum(patch.Before) {
			return result, errors.New("invalid original snapshot checksum")
		}
		expected, count, _ := rewriteSnapshotBlock(patch.Before)
		if count == 0 || !bytes.Equal(expected, patch.After) {
			return result, errors.New("snapshot journal contains unrelated changes")
		}
		records += count
	}
	if records != journal.Records {
		return result, errors.New("snapshot journal count mismatch")
	}
	current := make([]byte, snapshotBlockSize)
	for _, patch := range journal.Patches {
		if _, err = f.ReadAt(current, patch.Offset); err != nil {
			return result, err
		}
		if !bytes.Equal(current, patch.Before) && !bytes.Equal(current, patch.After) {
			return result, fmt.Errorf("snapshot metadata changed at offset %d", patch.Offset)
		}
	}
	for _, patch := range journal.Patches {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if _, err = f.WriteAt(patch.After, patch.Offset); err != nil {
			return result, err
		}
	}
	if err = f.Sync(); err != nil {
		return result, err
	}
	return SnapshotFlip{Records: records, Blocks: len(journal.Patches)}, nil
}

func rewriteSnapshotBlock(block []byte) ([]byte, int, int) {
	after := bytes.Clone(block)
	count, already := 0, 0
	for offset := 8; offset+len(originalSnapshotPrefix)+64 <= len(block); {
		i := bytes.Index(block[offset:], []byte(originalSnapshotPrefix))
		j := bytes.Index(block[offset:], []byte(installedSnapshotPrefix))
		flipped := j >= 0 && (i < 0 || j < i)
		if flipped {
			i = j
		}
		if i < 0 {
			break
		}
		i += offset
		end := i + len(originalSnapshotPrefix) + 64
		if end <= len(block) {
			valid := true
			for _, b := range block[i+len(originalSnapshotPrefix) : end] {
				if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
					valid = false
					break
				}
			}
			if valid {
				if flipped {
					already++
				} else {
					copy(after[i:], installedSnapshotPrefix)
					count++
				}
			}
		}
		offset = i + 1
	}
	if count > 0 {
		binary.LittleEndian.PutUint64(after, apfsChecksum(after))
	}
	return after, count, already
}

func apfsChecksum(block []byte) uint64 {
	const modulus uint64 = 0xffffffff
	var a, b uint64
	for offset := 8; offset < snapshotBlockSize; offset += 4 {
		a = (a + uint64(binary.LittleEndian.Uint32(block[offset:]))) % modulus
		b = (b + a) % modulus
	}
	c := modulus - (a+b)%modulus
	d := modulus - (a+c)%modulus
	return c | d<<32
}

func saveSnapshotJournal(path string, journal snapshotJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".snapshot-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
