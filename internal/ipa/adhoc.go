package ipa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
)

// Ad-hoc signatures have no CMS identity. Validate the CodeDirectory page
// hashes and the two external bundle slots, using offsets from ZIP readback.
func (t *signedTree) verify(ctx context.Context, info Info, output *archive, buf []byte) error {
	if !info.CodeSigned || len(info.Binaries) != len(t.binaries) {
		return errors.New("重签名后主应用未签名或组件数量变化")
	}
	for _, b := range info.Binaries {
		original, ok := t.binaries[b.Path]
		if !ok || original.BundleID != b.BundleID || len(original.Slices) != len(b.Slices) {
			return fmt.Errorf("重签名后组件或切片变化：%s", b.Path)
		}
		for i, after := range b.Slices {
			before := original.Slices[i]
			if before.Arch != after.Arch || before.Platform != after.Platform || before.MinimumOS != after.MinimumOS {
				return fmt.Errorf("重签名后目标架构或系统版本变化：%s", b.Path)
			}
			if !slices.Equal(before.loads, after.loads) || !slices.Equal(before.rpaths, after.rpaths) {
				return fmt.Errorf("重签名后动态库依赖或搜索路径变化：%s", b.Path)
			}
		}
		if err := t.verifyBinary(ctx, b, output, buf); err != nil {
			return fmt.Errorf("校验 ad-hoc 签名 %s: %w", b.Path, err)
		}
	}
	return nil
}

func (t *signedTree) verifyBinary(ctx context.Context, b Binary, output *archive, buf []byte) error {
	f, err := t.open(b.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	var slots map[int][]byte
	if b.BundleID != "" {
		slots = make(map[int][]byte)
		for slot, name := range map[int]string{1: "Info.plist", 3: resourceSeal} {
			member := output.files[path.Dir(b.Path)+"/"+name]
			if member == nil || !member.Mode().IsRegular() {
				return fmt.Errorf("缺少资源 %s", name)
			}
			resource, err := member.Open()
			if err != nil {
				return err
			}
			h := sha256.New()
			_, err = io.CopyBuffer(h, contextReader{ctx, resource}, buf)
			if err = errors.Join(err, resource.Close()); err != nil {
				return err
			}
			slots[slot] = h.Sum(nil)
		}
	}
	for i, s := range b.Slices {
		if !s.CodeSigned || s.sigLength < 12 || s.sigLength > 16<<20 {
			return fmt.Errorf("%s: 缺少有效签名数据", s.Arch)
		}
		blob := make([]byte, s.sigLength)
		if _, err := f.ReadAt(blob, int64(s.start+s.sigOffset)); err != nil {
			return err
		}
		cd, err := adHocDirectory(blob)
		if err != nil {
			return err
		}
		bound, err := t.verifyRights(b.Path, i, blob, slots)
		if err != nil {
			return err
		}
		code := io.NewSectionReader(f, int64(s.start), int64(s.sigOffset))
		if err := checkCodeHashes(ctx, code, cd, bound, buf); err != nil {
			return fmt.Errorf("%s: %w", s.Arch, err)
		}
	}
	return nil
}

func adHocDirectory(blob []byte) ([]byte, error) {
	invalid := errors.New("缺少有效的 SHA-256 ad-hoc CodeDirectory")
	be := binary.BigEndian
	if len(blob) < 12 || be.Uint32(blob) != 0xfade0cc0 || int(be.Uint32(blob[4:])) != len(blob) {
		return nil, invalid
	}
	n := int(be.Uint32(blob[8:]))
	if n < 1 || n > (len(blob)-12)/8 {
		return nil, invalid
	}
	for i := range n {
		entry := blob[12+8*i:]
		slot := be.Uint32(entry)
		if slot != 0 && (slot < 0x1000 || slot > 0x1005) {
			continue
		}
		offset := int(be.Uint32(entry[4:]))
		if offset < 12+n*8 || offset > len(blob)-44 {
			return nil, invalid
		}
		cd := blob[offset:]
		length := int(be.Uint32(cd[4:]))
		if be.Uint32(cd) != 0xfade0c02 || length < 44 || length > len(cd) || be.Uint32(cd[12:])&2 == 0 {
			return nil, invalid
		}
		if cd[36] == sha256.Size && cd[37] == 2 {
			return cd[:length], nil
		}
	}
	return nil, invalid
}

func checkCodeHashes(ctx context.Context, code *io.SectionReader, cd []byte, slots map[int][]byte, buf []byte) error {
	be := binary.BigEndian
	hashes := int(be.Uint32(cd[16:]))
	special, pages := int(be.Uint32(cd[24:])), int(be.Uint32(cd[28:]))
	shift := cd[39]
	if shift < 12 || shift > 16 || int64(be.Uint32(cd[32:])) != code.Size() ||
		hashes < 44 || hashes > len(cd) || special < 0 || special > (hashes-44)/sha256.Size ||
		pages != (int(code.Size())+(1<<shift)-1)>>shift || pages > (len(cd)-hashes)/sha256.Size {
		return errors.New("CodeDirectory 页范围无效")
	}
	for slot, digest := range slots {
		start := hashes - slot*sha256.Size
		if special < slot || !bytes.Equal(cd[start:start+sha256.Size], digest) {
			return fmt.Errorf("资源签名槽 %d 哈希不匹配", slot)
		}
	}
	// Fetch contiguous pages together. Each digest still covers exactly
	// one CodeDirectory page, including the short final page.
	pageSize := 1 << shift
	perRead := len(buf) / pageSize
	if perRead == 0 {
		return io.ErrShortBuffer
	}
	for i := 0; i < pages; {
		if err := ctx.Err(); err != nil {
			return err
		}
		block := buf[:min(perRead*pageSize, int(code.Size())-i*pageSize)]
		if _, err := io.ReadFull(code, block); err != nil {
			return err
		}
		for len(block) > 0 {
			n := min(pageSize, len(block))
			got := sha256.Sum256(block[:n])
			if !bytes.Equal(cd[hashes:hashes+sha256.Size], got[:]) {
				return fmt.Errorf("代码页 %d 哈希不匹配", i)
			}
			block = block[n:]
			hashes += sha256.Size
			i++
		}
	}
	return nil
}
