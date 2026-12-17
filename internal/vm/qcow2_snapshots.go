package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	qcow2HeaderMinBytes        = 72
	qcow2SnapshotHeaderBytes   = 40
	qcow2MaxSnapshots          = 1024
	qcow2MaxSnapshotExtraBytes = 64 << 10

	// Companion qcow2 overlay filenames for vresearch101 live snapshots
	// (aligned with internal/vm/ios_snapshot.go).
	iosAuxSnapshotImage = "aux-pci.qcow2"
	iosSEPSnapshotImage = "sep-storage.qcow2"
)

type parsedQCOW2Snapshot struct {
	rec     SnapshotRecord
	invalid bool
}

// ListQCOW2Snapshots parses the internal snapshot table of a qcow2 v2/v3 file
// directly without spawning qemu-img. Non-qcow2 files return an error.
func ListQCOW2Snapshots(path string) ([]SnapshotRecord, error) {
	entries, err := listQCOW2SnapshotEntries(path)
	if err != nil {
		return nil, err
	}
	records := make([]SnapshotRecord, 0, len(entries))
	for _, e := range entries {
		if !e.invalid {
			records = append(records, e.rec)
		}
	}
	return records, nil
}

func listQCOW2SnapshotEntries(path string) ([]parsedQCOW2Snapshot, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("qcow2 镜像必须是普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("打开 qcow2 镜像时目标发生变化")
	}
	fileSize := opened.Size()
	if fileSize < qcow2HeaderMinBytes {
		return nil, errors.New("qcow2 镜像文件头不完整")
	}

	var hdr [qcow2HeaderMinBytes]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return nil, err
	}
	if string(hdr[0:4]) != "QFI\xfb" {
		return nil, errors.New("文件不是有效的 qcow2 镜像")
	}
	be := binary.BigEndian
	version := be.Uint32(hdr[4:8])
	if version != 2 && version != 3 {
		return nil, fmt.Errorf("不支持的 qcow2 版本 %d", version)
	}
	nbSnapshots := be.Uint32(hdr[60:64])
	snapshotsOffset := be.Uint64(hdr[64:72])
	if nbSnapshots == 0 {
		return nil, nil
	}
	if nbSnapshots > qcow2MaxSnapshots {
		return nil, fmt.Errorf("qcow2 快照数量异常：%d", nbSnapshots)
	}
	uSize := uint64(fileSize)
	if snapshotsOffset < qcow2HeaderMinBytes || snapshotsOffset >= uSize {
		return nil, errors.New("qcow2 快照表偏移无效")
	}

	pos := snapshotsOffset
	entries := make([]parsedQCOW2Snapshot, 0, min(nbSnapshots, 16))
	var entry [qcow2SnapshotHeaderBytes]byte
	var extraLarge [8]byte

	for range nbSnapshots {
		if pos > uSize || uSize-pos < qcow2SnapshotHeaderBytes {
			return nil, errors.New("qcow2 快照表截断")
		}
		if _, err := f.ReadAt(entry[:], int64(pos)); err != nil {
			return nil, err
		}
		idSize := uint64(be.Uint16(entry[12:14]))
		nameSize := uint64(be.Uint16(entry[14:16]))
		dateSec := int64(be.Uint32(entry[16:20]))
		dateNsec := int64(be.Uint32(entry[20:24]))
		vmStateSize := uint64(be.Uint32(entry[32:36]))
		extraSize := uint64(be.Uint32(entry[36:40]))

		if extraSize > qcow2MaxSnapshotExtraBytes {
			return nil, errors.New("qcow2 快照扩展头过大")
		}
		payload := extraSize + idSize + nameSize
		remaining := uSize - pos - qcow2SnapshotHeaderBytes
		if payload > remaining {
			return nil, errors.New("qcow2 快照条目越界")
		}
		// QEMU QCowSnapshotExtraData starts with uint64_t vm_state_size_large.
		if extraSize >= 8 {
			if _, err := f.ReadAt(extraLarge[:], int64(pos+qcow2SnapshotHeaderBytes)); err != nil {
				return nil, err
			}
			vmStateSize = be.Uint64(extraLarge[:])
		}
		if vmStateSize > math.MaxInt64 {
			return nil, errors.New("qcow2 快照状态大小溢出")
		}

		nameBuf := make([]byte, nameSize)
		if nameSize > 0 {
			nameOff := pos + qcow2SnapshotHeaderBytes + extraSize + idSize
			if _, err := f.ReadAt(nameBuf, int64(nameOff)); err != nil {
				return nil, err
			}
		}

		entryLen := qcow2SnapshotHeaderBytes + payload
		padded := (entryLen + 7) &^ 7
		if padded < entryLen || padded > uSize-pos {
			return nil, errors.New("qcow2 快照条目对齐越界")
		}
		pos += padded

		name := string(nameBuf)
		if ValidateSnapshotName(name) != nil {
			continue
		}
		invalid := dateNsec < 0 || dateNsec >= 1e9
		rec := SnapshotRecord{
			Name:         name,
			Live:         true,
			VMStateBytes: int64(vmStateSize),
		}
		if !invalid {
			rec.CreatedAt = time.Unix(dateSec, dateNsec).UTC()
		}
		if slot, ok := strings.CutPrefix(name, "sinapis-warm-"); ok {
			if _, err := WarmTag(slot); err == nil {
				rec.WarmSlot = int(slot[0] - '0')
			}
		}
		entries = append(entries, parsedQCOW2Snapshot{rec: rec, invalid: invalid})
	}
	return entries, nil
}

func regularFileExists(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func isRegularQCOW2(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 4 {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() < 4 {
		return false, nil
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, err
	}
	return string(magic[:]) == "QFI\xfb", nil
}

func warmSnapshotDrives(dir string, profile GuestProfileID) ([]string, bool) {
	rootPath := filepath.Join(dir, overlayName)
	if ok, err := isRegularQCOW2(rootPath); err != nil || !ok {
		return nil, false
	}
	drives := []string{rootPath}
	switch profile {
	case MacOSARM64:
		varsPath := filepath.Join(dir, ARM64EFIVars)
		_, format, err := openFlash(varsPath, os.O_RDONLY)
		if err != nil || format != "qcow2" {
			return nil, false
		}
		drives = append(drives, varsPath)
	case IOSARM64:
		// vresearch101 live snapshots use companion qcow2 drives (aux-pci.qcow2 and,
		// when SEPStorage is present, sep-storage.qcow2) while leaving raw nvram.bin
		// and SEPStorage untouched.
		auxPath := filepath.Join(dir, iosAuxSnapshotImage)
		if ok, err := isRegularQCOW2(auxPath); err != nil || !ok {
			return nil, false
		}
		drives = append(drives, auxPath)
		sepRaw := filepath.Join(dir, "SEPStorage")
		sepPath := filepath.Join(dir, iosSEPSnapshotImage)
		if regularFileExists(sepRaw) || regularFileExists(sepPath) {
			if ok, err := isRegularQCOW2(sepPath); err != nil || !ok {
				return nil, false
			}
			drives = append(drives, sepPath)
		}
	default:
		return nil, false
	}
	return drives, true
}

// FindWarmSlots inspects a stopped VM bundle's writable qcow2 drives for
// complete, restorable sinapis-warm-1..8 snapshots matching the exact multi-drive
// invariant enforced by live_snapshot.go (every writable drive carries the same
// tag and timestamp once, and exactly one drive carries VMStateBytes > 0).
func FindWarmSlots(dir string, profile GuestProfileID) ([]SnapshotRecord, error) {
	drives, ok := warmSnapshotDrives(dir, profile)
	if !ok {
		return nil, nil
	}

	type group struct {
		rec       SnapshotRecord
		drives    int
		states    int
		lastDrive int
		invalid   bool
	}
	groups := make(map[string]*group)

	for driveIdx, drivePath := range drives {
		entries, err := listQCOW2SnapshotEntries(drivePath)
		if err != nil {
			return nil, err
		}
		driveNum := driveIdx + 1
		for _, entry := range entries {
			s := entry.rec
			if s.WarmSlot == 0 {
				continue
			}
			g := groups[s.Name]
			if g == nil {
				s.Profile = profile
				s.VMStateBytes = 0
				g = &group{rec: s}
				groups[s.Name] = g
			}
			if entry.invalid || g.lastDrive == driveNum || !g.rec.CreatedAt.Equal(s.CreatedAt) {
				g.invalid = true
			}
			g.lastDrive = driveNum
			g.drives++
			if entry.rec.VMStateBytes > 0 {
				g.states++
				g.rec.VMStateBytes = entry.rec.VMStateBytes
			}
		}
	}

	var result []SnapshotRecord
	for _, g := range groups {
		if !g.invalid && g.drives == len(drives) && g.states == 1 && g.rec.VMStateBytes > 0 {
			result = append(result, g.rec)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].WarmSlot < result[j].WarmSlot })
	return result, nil
}

// Compare snapshot times with one another, independent of the host clock.
// A crash must never make a previously excluded generation eligible again.
const quickBootCutoff = ".sinapis-quickboot-after"

func readQuickBootCutoff(dir string) (time.Time, error) {
	data, err := regularRead(filepath.Join(dir, quickBootCutoff), 64)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, string(data))
}

func excludeInterruptedSlots(dir string, profile GuestProfileID) error {
	slots, err := FindWarmSlots(dir, profile)
	if err != nil || len(slots) == 0 {
		return err
	}
	cutoff, err := readQuickBootCutoff(dir)
	if err != nil {
		return err
	}
	for _, slot := range slots {
		if slot.CreatedAt.After(cutoff) {
			cutoff = slot.CreatedAt
		}
	}
	return atomicWrite(filepath.Join(dir, quickBootCutoff), []byte(cutoff.UTC().Format(time.RFC3339Nano)))
}

// DefaultWarmSlot returns the lowest-numbered eligible warm slot ("1".."8")
// for Quick Boot, or ("", false) when the bundle must perform a cold boot.
func DefaultWarmSlot(dir string, profile GuestProfileID) (string, bool) {
	slots, err := FindWarmSlots(dir, profile)
	if err != nil || len(slots) == 0 {
		return "", false
	}
	cutoff, err := readQuickBootCutoff(dir)
	if err != nil {
		return "", false
	}
	for _, slot := range slots {
		if slot.CreatedAt.After(cutoff) {
			return strconv.Itoa(slot.WarmSlot), true
		}
	}
	return "", false
}
