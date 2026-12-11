package ipa

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

var (
	ErrEncrypted       = errors.New("这是 App Store 加密的应用，芥子不支持（也不提供解密）")
	ErrUnsigned        = errors.New("该 IPA 主程序未包含代码签名（LC_CODE_SIGNATURE），iOS 客体内核无法运行；请先执行 ad-hoc 签名（codesign --force --sign - --timestamp=none）或重签后再安装")
	ErrSimulatorBinary = errors.New("这是 iOS Simulator 可执行文件，不能安装到完整 iOS 客体")
	ErrUnsupportedArch = errors.New("IPA 主程序缺少 arm64 架构，无法在 iOS 客体上运行")
)

const (
	maxExecutableBytes = 1 << 30
	maxLoadCommandBytes = 16 << 20
	cpuTypeARM64       = 0x0100000c
	lcCodeSignature    = 0x1d
	lcBuildVersion     = 0x32
	platformIOSSim     = 7
)

type executableMeta struct {
	arch       string
	codeSigned bool
}

func inspectExecutable(z *zip.Reader, prefix, name string) (executableMeta, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return executableMeta{}, errors.New("IPA 缺少有效的 CFBundleExecutable")
	}
	var executable *zip.File
	for _, entry := range z.File {
		if entry.Name == prefix+name {
			if executable != nil {
				return executableMeta{}, errors.New("IPA 包含重复的主程序")
			}
			executable = entry
		}
	}
	if executable == nil || !executable.Mode().IsRegular() || executable.UncompressedSize64 > maxExecutableBytes {
		return executableMeta{}, errors.New("IPA 主程序缺失、不是普通文件或超出 1 GiB 检查上限")
	}
	r, err := executable.Open()
	if err != nil {
		return executableMeta{}, err
	}
	defer r.Close()
	meta, err := inspectMachO(r, executable.UncompressedSize64)
	if err != nil {
		if errors.Is(err, ErrEncrypted) || errors.Is(err, ErrSimulatorBinary) || errors.Is(err, ErrUnsupportedArch) {
			return executableMeta{}, err
		}
		return executableMeta{}, fmt.Errorf("IPA 主程序无效：%w", err)
	}
	return meta, nil
}

func inspectMachO(r io.Reader, size uint64) (executableMeta, error) {
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return executableMeta{}, err
	}
	kind := binary.BigEndian.Uint32(magic[:])
	if kind != 0xcafebabe && kind != 0xcafebabf && kind != 0xbebafeca && kind != 0xbfbafeca {
		slice, err := inspectThin(io.MultiReader(strings.NewReader(string(magic[:])), r), size)
		if err != nil {
			return executableMeta{}, err
		}
		if slice.simulator {
			return executableMeta{}, ErrSimulatorBinary
		}
		if !slice.arm64 {
			return executableMeta{}, ErrUnsupportedArch
		}
		return executableMeta{arch: "arm64", codeSigned: slice.codeSigned}, nil
	}
	var order binary.ByteOrder = binary.BigEndian
	if kind == 0xbebafeca || kind == 0xbfbafeca {
		order = binary.LittleEndian
	}
	var count [4]byte
	if _, err := io.ReadFull(r, count[:]); err != nil {
		return executableMeta{}, err
	}
	n := order.Uint32(count[:])
	if n == 0 || n > 16 {
		return executableMeta{}, errors.New("Mach-O 架构数量无效")
	}
	entrySize := uint64(20)
	if kind == 0xcafebabf || kind == 0xbfbafeca {
		entrySize = 32
	}
	position := uint64(8) + uint64(n)*entrySize
	if position > size {
		return executableMeta{}, io.ErrUnexpectedEOF
	}
	table := make([]byte, uint64(n)*entrySize)
	if _, err := io.ReadFull(r, table); err != nil {
		return executableMeta{}, err
	}
	type slice struct{ offset, size uint64 }
	slices := make([]slice, n)
	for i := range slices {
		entry := table[uint64(i)*entrySize:]
		if entrySize == 32 {
			slices[i] = slice{order.Uint64(entry[8:]), order.Uint64(entry[16:])}
		} else {
			slices[i] = slice{uint64(order.Uint32(entry[8:])), uint64(order.Uint32(entry[12:]))}
		}
	}
	sort.Slice(slices, func(i, j int) bool { return slices[i].offset < slices[j].offset })
	previousEnd := position
	hasARM64 := false
	hasDeviceARM64 := false
	arm64Signed := false
	sawSimulator := false
	for _, s := range slices {
		if s.offset < previousEnd || s.offset > size || s.size < 28 || s.size > size-s.offset {
			return executableMeta{}, errors.New("Mach-O 架构区间重叠或越界")
		}
		if _, err := io.CopyN(io.Discard, r, int64(s.offset-position)); err != nil {
			return executableMeta{}, err
		}
		section := &io.LimitedReader{R: r, N: int64(s.size)}
		thin, err := inspectThin(section, s.size)
		if err != nil {
			return executableMeta{}, err
		}
		if thin.simulator {
			sawSimulator = true
		}
		if thin.arm64 {
			hasARM64 = true
			if !thin.simulator {
				if !hasDeviceARM64 {
					arm64Signed = thin.codeSigned
				} else {
					arm64Signed = arm64Signed && thin.codeSigned
				}
				hasDeviceARM64 = true
			}
		}
		position = s.offset + s.size - uint64(section.N)
		previousEnd = s.offset + s.size
	}
	if hasDeviceARM64 {
		return executableMeta{arch: "arm64", codeSigned: arm64Signed}, nil
	}
	if sawSimulator {
		return executableMeta{}, ErrSimulatorBinary
	}
	if !hasARM64 {
		return executableMeta{}, ErrUnsupportedArch
	}
	return executableMeta{}, ErrSimulatorBinary
}

type thinMeta struct {
	arm64      bool
	simulator  bool
	codeSigned bool
}

func inspectThin(r io.Reader, size uint64) (thinMeta, error) {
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
	cpuType := order.Uint32(header[4:8])
	commands, totalCmdLen := order.Uint32(header[16:]), order.Uint32(header[20:])
	if order.Uint32(header[12:]) != 2 || commands > 65536 || totalCmdLen > maxLoadCommandBytes || size < headerSize || uint64(totalCmdLen) > size-headerSize {
		return thinMeta{}, errors.New("Mach-O 头或加载命令长度无效")
	}
	data := make([]byte, totalCmdLen)
	if _, err := io.ReadFull(r, data); err != nil {
		return thinMeta{}, err
	}
	cmdEnd := headerSize + uint64(totalCmdLen)
	meta := thinMeta{arm64: wide && cpuType == cpuTypeARM64}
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
		case 0x21, 0x2c:
			minimum := uint32(20)
			if command == 0x2c {
				minimum = 24
			}
			if length < minimum {
				return thinMeta{}, errors.New("Mach-O 加密信息被截断")
			}
			if order.Uint32(data[16:]) != 0 {
				return thinMeta{}, ErrEncrypted
			}
		case lcCodeSignature:
			if length < 16 {
				return thinMeta{}, errors.New("Mach-O 代码签名命令被截断")
			}
			off := uint64(order.Uint32(data[8:12]))
			sz := uint64(order.Uint32(data[12:16]))
			if sz < 12 || off < cmdEnd || off > size || sz > size-off {
				return thinMeta{}, errors.New("Mach-O 代码签名区间越界")
			}
			hasSig, sigOff, sigSize = true, off, sz
		case lcBuildVersion:
			if length < 24 {
				return thinMeta{}, errors.New("Mach-O 构建版本信息被截断")
			}
			if order.Uint32(data[8:12]) == platformIOSSim {
				meta.simulator = true
			}
		}
		data = data[length:]
	}
	if len(data) != 0 {
		return thinMeta{}, errors.New("Mach-O 加载命令数量不符")
	}
	if hasSig {
		if _, err := io.CopyN(io.Discard, r, int64(sigOff-cmdEnd)); err != nil {
			return thinMeta{}, errors.New("Mach-O 代码签名数据被截断")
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
		meta.codeSigned = true
	}
	return meta, nil
}
