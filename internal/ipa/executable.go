package ipa

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

var (
	ErrEncrypted       = errors.New("检测到 FairPlay 加密，需使用未加密的开发或自签 IPA")
	ErrUnsigned        = errors.New("可执行文件未包含代码签名（LC_CODE_SIGNATURE），请先签名后再安装")
	ErrSimulatorBinary = errors.New("Simulator 切片不能安装到 iPhoneOS 客体")
	ErrUnsupportedArch = errors.New("没有支持的设备架构")
	ErrPlatform        = errors.New("目标平台不兼容")
)

const (
	maxExecutableBytes  = 1 << 30
	maxLoadCommandBytes = 16 << 20
	cpuTypeARM64        = 0x0100000c
	mhExecute           = 2
	mhDylib             = 6
	lcLoadDylib         = 0xc
	lcReexportDylib     = 0x8000001f
	lcUpwardDylib       = 0x80000023
	lcLazyDylib         = 0x20
	lcLoadWeakDylib     = 0x80000018
	lcRpath             = 0x8000001c
	lcCodeSignature     = 0x1d
	lcBuildVersion      = 0x32
	platformIOS         = 2
	platformWatchOS     = 4
	platformIOSSim      = 7
)

type Slice struct {
	fatIndex                    int
	Arch                        string `json:"arch"`
	Platform                    uint32 `json:"platform,omitempty"`
	MinimumOS                   string `json:"minimum_os,omitempty"`
	CodeSigned                  bool   `json:"code_signed"`
	start, sigOffset, sigLength uint64
	loads                       []libraryLoad
	rpaths                      []string
	restrictedKeys              []string
	rightsErr                   error
}

type executableMeta struct {
	arch       string
	codeSigned bool
	slices     []Slice
}

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(buf []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}

func inspectExecutable(ctx context.Context, file *zip.File, kind uint32, watch bool) (executableMeta, error) {
	if file == nil || !file.Mode().IsRegular() || file.UncompressedSize64 > maxExecutableBytes {
		return executableMeta{}, errors.New("可执行文件缺失、不是普通文件或超出 1 GiB 检查上限")
	}
	r, err := file.Open()
	if err != nil {
		return executableMeta{}, err
	}
	defer r.Close()
	stream := contextReader{ctx, r}
	meta, err := parseMachO(stream, file.UncompressedSize64, kind, watch)
	if err == nil || removableIssue(err) {
		// Validate the CRC even if this component could be stripped.
		if _, readErr := io.Copy(io.Discard, stream); readErr != nil {
			return meta, readErr
		}
	}
	return meta, err
}

func inspectMachO(r io.Reader, size uint64) (executableMeta, error) {
	return parseMachO(r, size, mhExecute, false)
}

type fatEntry struct {
	index        int
	offset, size uint64
	cpu, subtype uint32
}

func parseMachO(r io.Reader, size uint64, kind uint32, watch bool) (executableMeta, error) {
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return executableMeta{}, err
	}
	m := binary.BigEndian.Uint32(magic[:])
	if m != 0xcafebabe && m != 0xcafebabf && m != 0xbebafeca && m != 0xbfbafeca {
		thin, err := inspectThin(io.MultiReader(bytes.NewReader(magic[:]), r), size, kind)
		if err != nil {
			return executableMeta{}, err
		}
		return deviceSlices([]Slice{thin.Slice}, watch)
	}
	var order binary.ByteOrder = binary.BigEndian
	if m == 0xbebafeca || m == 0xbfbafeca {
		order = binary.LittleEndian
	}
	var n uint32
	if err := binary.Read(r, order, &n); err != nil {
		return executableMeta{}, err
	}
	if n == 0 || n > 16 {
		return executableMeta{}, errors.New("Mach-O 架构数量无效")
	}
	width := uint64(20)
	if m == 0xcafebabf || m == 0xbfbafeca {
		width = 32
	}
	position := uint64(8) + uint64(n)*width
	if position > size || size > maxExecutableBytes {
		return executableMeta{}, errors.New("Mach-O 架构表或文件大小无效")
	}
	table := make([]byte, uint64(n)*width)
	if _, err := io.ReadFull(r, table); err != nil {
		return executableMeta{}, err
	}
	entries := make([]fatEntry, n)
	for i := range entries {
		b := table[uint64(i)*width:]
		e := &entries[i]
		e.index = i
		e.cpu, e.subtype = order.Uint32(b), order.Uint32(b[4:])
		if width == 32 {
			e.offset, e.size = order.Uint64(b[8:]), order.Uint64(b[16:])
		} else {
			e.offset, e.size = uint64(order.Uint32(b[8:])), uint64(order.Uint32(b[12:]))
		}
		align := order.Uint32(b[width-4:])
		if width == 32 {
			align = order.Uint32(b[24:])
		}
		if align > 31 || e.offset%(1<<align) != 0 {
			return executableMeta{}, errors.New("Fat Mach-O 切片未按声明对齐")
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].offset < entries[j].offset })
	previousEnd := position
	var slices []Slice
	for _, s := range entries {
		if s.offset < previousEnd || s.offset > size || s.size < 28 || s.size > size-s.offset {
			return executableMeta{}, errors.New("Mach-O 架构区间重叠或越界")
		}
		if _, err := io.CopyN(io.Discard, r, int64(s.offset-position)); err != nil {
			return executableMeta{}, err
		}
		section := &io.LimitedReader{R: r, N: int64(s.size)}
		thin, err := inspectThin(section, s.size, kind)
		if err != nil {
			return executableMeta{}, fmt.Errorf("Fat Mach-O offset %d: %w", s.offset, err)
		}
		if thin.cpu != s.cpu || thin.subtype != s.subtype {
			return executableMeta{}, errors.New("Fat Mach-O 架构表与切片 CPU 类型不一致")
		}
		thin.start = s.offset
		thin.fatIndex = s.index
		slices = append(slices, thin.Slice)
		position = s.offset + s.size - uint64(section.N)
		previousEnd = s.offset + s.size
	}
	return deviceSlices(slices, watch)
}

func deviceSlices(slices []Slice, watch bool) (executableMeta, error) {
	var meta executableMeta
	meta.slices = slices
	var found []string
	var simulator, other bool
	for _, s := range slices {
		found = append(found, s.Arch)
		switch s.Platform {
		case platformIOSSim, 8, 9, 12:
			simulator = true
			continue
		}
		if s.Platform != 0 && ((!watch && s.Platform != platformIOS) || (watch && s.Platform != platformWatchOS)) {
			other = true
			continue
		}
		if s.Arch != "arm64" && s.Arch != "arm64e" && !(watch && (s.Arch == "arm64_32" || s.Arch == "armv7k")) {
			continue
		}
		meta.codeSigned = (meta.arch == "" || meta.codeSigned) && s.CodeSigned
		if meta.arch == "" || s.Arch == "arm64" {
			meta.arch = s.Arch
		}
	}
	if meta.arch != "" {
		return meta, nil
	}
	if simulator {
		return meta, fmt.Errorf("%w (%s)", ErrSimulatorBinary, strings.Join(found, ", "))
	}
	if other {
		return meta, ErrPlatform
	}
	if watch {
		return meta, fmt.Errorf("%w (WatchOS: %s)", ErrUnsupportedArch, strings.Join(found, ", "))
	}
	return meta, fmt.Errorf("%w，要求 arm64 或 arm64e，实际为 %s", ErrUnsupportedArch, strings.Join(found, ", "))
}

type thinMeta struct {
	Slice
	cpu, subtype uint32
}

func architecture(cpu, subtype uint32, wide bool) string {
	switch {
	case cpu == cpuTypeARM64 && wide:
		switch subtype & 0xffffff {
		case 0, 1:
			return "arm64"
		case 2:
			return "arm64e"
		}
	case cpu == 0x01000007:
		return "x86_64"
	case cpu == 7:
		return "i386"
	case cpu == 0x0200000c:
		return "arm64_32"
	case cpu == 12 && subtype&0xffffff == 12:
		return "armv7k"
	}
	return fmt.Sprintf("cpu=%#x/subtype=%#x", cpu, subtype)
}

func inspectThin(r io.Reader, size uint64, kind uint32) (thinMeta, error) {
	var header [32]byte
	if size < 28 {
		return thinMeta{}, io.ErrUnexpectedEOF
	}
	if _, err := io.ReadFull(r, header[:28]); err != nil {
		return thinMeta{}, err
	}
	magic := binary.BigEndian.Uint32(header[:4])
	var order binary.ByteOrder = binary.BigEndian
	wide := false
	switch magic {
	case 0xcefaedfe:
		order = binary.LittleEndian
	case 0xcffaedfe:
		order, wide = binary.LittleEndian, true
	case 0xfeedfacf:
		wide = true
	case 0xfeedface:
	default:
		return thinMeta{}, errors.New("不是 Mach-O 可执行文件")
	}
	headerSize := uint64(28)
	if wide {
		headerSize = 32
		if _, err := io.ReadFull(r, header[28:]); err != nil {
			return thinMeta{}, err
		}
	}
	meta := thinMeta{cpu: order.Uint32(header[4:]), subtype: order.Uint32(header[8:])}
	meta.Arch = architecture(meta.cpu, meta.subtype, wide)
	commands, totalCmdLen := order.Uint32(header[16:]), order.Uint32(header[20:])
	if order.Uint32(header[12:]) != kind || commands > 65536 || totalCmdLen > maxLoadCommandBytes || size < headerSize || uint64(totalCmdLen) > size-headerSize {
		return thinMeta{}, errors.New("Mach-O 头或加载命令长度无效")
	}
	data := make([]byte, totalCmdLen)
	if _, err := io.ReadFull(r, data); err != nil {
		return thinMeta{}, err
	}
	cmdEnd := headerSize + uint64(totalCmdLen)
	var hasSig bool
	var sigOff, sigSize uint64
	for range commands {
		if len(data) < 8 {
			return thinMeta{}, errors.New("Mach-O 加载命令被截断")
		}
		command, length := order.Uint32(data), order.Uint32(data[4:])
		if length < 8 || length%4 != 0 || uint64(length) > uint64(len(data)) {
			return thinMeta{}, errors.New("Mach-O 加载命令越界")
		}
		switch command {
		case lcLoadDylib, lcLoadWeakDylib, lcReexportDylib, lcUpwardDylib, lcLazyDylib, lcRpath:
			name, err := commandPath(command, data[:length], order)
			if err != nil {
				return thinMeta{}, err
			}
			if command == lcRpath {
				meta.rpaths = append(meta.rpaths, name)
			} else if strings.HasPrefix(name, "@") {
				// Absolute system install names are supplied by the guest.
				meta.loads = append(meta.loads, libraryLoad{name, command == lcLoadWeakDylib})
			}
		case 0x21, 0x2c:
			minimum := uint32(20)
			if command == 0x2c {
				minimum = 24
			}
			if length < minimum {
				return thinMeta{}, errors.New("Mach-O 加密信息被截断")
			}
			if id := order.Uint32(data[16:]); id != 0 {
				return thinMeta{}, fmt.Errorf("%s cryptid=%d: %w", meta.Arch, id, ErrEncrypted)
			}
		case lcCodeSignature:
			if length < 16 || hasSig {
				return thinMeta{}, errors.New("Mach-O 代码签名命令被截断")
			}
			off := uint64(order.Uint32(data[8:12]))
			sz := uint64(order.Uint32(data[12:16]))
			if sz < 12 || off < cmdEnd || off > size || sz > size-off {
				return thinMeta{}, errors.New("Mach-O 代码签名区间越界")
			}
			hasSig, sigOff, sigSize = true, off, sz
		case lcBuildVersion, 0x24, 0x25, 0x2f, 0x30:
			if length < 16 || meta.Platform != 0 {
				return thinMeta{}, errors.New("Mach-O 构建平台命令重复或被截断")
			}
			minOS := order.Uint32(data[8:])
			switch command {
			case lcBuildVersion:
				if length < 24 || minOS == 0 || order.Uint32(data[20:]) > (length-24)/8 {
					return thinMeta{}, errors.New("Mach-O 构建版本信息无效")
				}
				meta.Platform, minOS = minOS, order.Uint32(data[12:])
			case 0x25:
				meta.Platform = platformIOS
			case 0x30:
				meta.Platform = platformWatchOS
			case 0x24:
				meta.Platform = 1
			case 0x2f:
				meta.Platform = 3
			}
			if minOS > 0 {
				meta.MinimumOS = fmt.Sprintf("%d.%d.%d", minOS>>16, (minOS>>8)&255, minOS&255)
			}
		}
		data = data[length:]
	}
	if len(data) != 0 {
		return thinMeta{}, errors.New("Mach-O 加载命令数量不符")
	}
	if hasSig {
		if _, err := io.CopyN(io.Discard, r, int64(sigOff-cmdEnd)); err != nil {
			return thinMeta{}, fmt.Errorf("Mach-O 代码签名数据被截断: %w", err)
		}
		var superBlob [12]byte
		if _, err := io.ReadFull(r, superBlob[:]); err != nil {
			return thinMeta{}, errors.New("Mach-O 代码签名头被截断")
		}
		sbMagic := binary.BigEndian.Uint32(superBlob[0:4])
		sbLen := uint64(binary.BigEndian.Uint32(superBlob[4:8]))
		if sbMagic != 0xfade0cc0 || sbLen < 12 || sbLen > sigSize {
			return thinMeta{}, errors.New("Mach-O 代码签名 SuperBlob 无效")
		}
		meta.CodeSigned = true
		meta.sigOffset, meta.sigLength = sigOff, sbLen
		// Inspect the signature while streaming the ZIP member. A DER-only
		// entitlement blocks a rebuild, not installation of the original.
		if sbLen > 16<<20 {
			meta.rightsErr = errRights
		} else if binary.BigEndian.Uint32(superBlob[8:]) != 0 {
			blob := make([]byte, sbLen)
			copy(blob, superBlob[:])
			if _, err := io.ReadFull(r, blob[12:]); err != nil {
				return thinMeta{}, err
			}
			values, _, err := rights(blob)
			meta.rightsErr = err
			meta.restrictedKeys = restrictedKeys(values)
		}
	}
	return meta, nil
}
