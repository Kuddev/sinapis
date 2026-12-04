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

var ErrEncrypted = errors.New("这是 App Store 加密的应用，芥子不支持（也不提供解密）")

const maxExecutableBytes = 1 << 30
const maxLoadCommandBytes = 16 << 20

func inspectExecutable(z *zip.Reader, prefix, name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return errors.New("IPA 缺少有效的 CFBundleExecutable")
	}
	var executable *zip.File
	for _, entry := range z.File {
		if entry.Name == prefix+name {
			if executable != nil {
				return errors.New("IPA 包含重复的主程序")
			}
			executable = entry
		}
	}
	if executable == nil || !executable.Mode().IsRegular() || executable.UncompressedSize64 > maxExecutableBytes {
		return errors.New("IPA 主程序缺失、不是普通文件或超出 1 GiB 检查上限")
	}
	r, err := executable.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := inspectMachO(r, executable.UncompressedSize64); err != nil {
		if errors.Is(err, ErrEncrypted) {
			return err
		}
		return fmt.Errorf("IPA 主程序无效：%w", err)
	}
	return nil
}

func inspectMachO(r io.Reader, size uint64) error {
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return err
	}
	kind := binary.BigEndian.Uint32(magic[:])
	if kind != 0xcafebabe && kind != 0xcafebabf && kind != 0xbebafeca && kind != 0xbfbafeca {
		return inspectThin(io.MultiReader(strings.NewReader(string(magic[:])), r), size)
	}
	var order binary.ByteOrder = binary.BigEndian
	if kind == 0xbebafeca || kind == 0xbfbafeca {
		order = binary.LittleEndian
	}
	var count [4]byte
	if _, err := io.ReadFull(r, count[:]); err != nil {
		return err
	}
	n := order.Uint32(count[:])
	if n == 0 || n > 16 {
		return errors.New("Mach-O 架构数量无效")
	}
	entrySize := uint64(20)
	if kind == 0xcafebabf || kind == 0xbfbafeca {
		entrySize = 32
	}
	position := uint64(8) + uint64(n)*entrySize
	if position > size {
		return io.ErrUnexpectedEOF
	}
	table := make([]byte, uint64(n)*entrySize)
	if _, err := io.ReadFull(r, table); err != nil {
		return err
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
	for _, s := range slices {
		if s.offset < previousEnd || s.offset > size || s.size < 28 || s.size > size-s.offset {
			return errors.New("Mach-O 架构区间重叠或越界")
		}
		if _, err := io.CopyN(io.Discard, r, int64(s.offset-position)); err != nil {
			return err
		}
		section := &io.LimitedReader{R: r, N: int64(s.size)}
		if err := inspectThin(section, s.size); err != nil {
			return err
		}
		position = s.offset + s.size - uint64(section.N)
		previousEnd = s.offset + s.size
	}
	return nil
}

func inspectThin(r io.Reader, size uint64) error {
	var header [32]byte
	if size < 28 {
		return io.ErrUnexpectedEOF
	}
	if _, err := io.ReadFull(r, header[:28]); err != nil {
		return err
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
		return errors.New("不是 Mach-O 可执行文件")
	}
	headerSize := uint64(28)
	if wide {
		headerSize = 32
		if _, err := io.ReadFull(r, header[28:]); err != nil {
			return err
		}
	}
	commands, length := order.Uint32(header[16:]), order.Uint32(header[20:])
	if order.Uint32(header[12:]) != 2 || commands > 65536 || length > maxLoadCommandBytes || size < headerSize || uint64(length) > size-headerSize {
		return errors.New("Mach-O 头或加载命令长度无效")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	for range commands {
		if len(data) < 8 {
			return errors.New("Mach-O 加载命令被截断")
		}
		command, length := order.Uint32(data), order.Uint32(data[4:])
		if length < 8 || length%4 != 0 || uint64(length) > uint64(len(data)) {
			return errors.New("Mach-O 加载命令越界")
		}
		if command == 0x21 || command == 0x2c {
			minimum := uint32(20)
			if command == 0x2c {
				minimum = 24
			}
			if length < minimum {
				return errors.New("Mach-O 加密信息被截断")
			}
			if order.Uint32(data[16:]) != 0 {
				return ErrEncrypted
			}
		}
		data = data[length:]
	}
	if len(data) != 0 {
		return errors.New("Mach-O 加载命令数量不符")
	}
	return nil
}
