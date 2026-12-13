package nativemacos

import (
	"encoding/binary"
	"unicode/utf16"
)

const (
	plistASCII = 5
	plistUTF16 = 6
	plistArray = 0xa
	plistDict  = 0xd
)

// bplist00 用对象编号引用字典值。只访问身份字段，避免将整个固件组件树
// 展开到内存。按固定层级查表，循环引用也不会触发递归。
type binaryPlist struct {
	objects, offsets []byte
	width, ref       int
	remaining        int
}

func binaryManifest(data []byte) (manifest, error) {
	if len(data) < 42 || len(data) > maxManifestBytes || string(data[:8]) != "bplist00" {
		return manifest{}, errManifest
	}
	t := data[len(data)-32:]
	w, r := int(t[6]), int(t[7])
	n, root, off := binary.BigEndian.Uint64(t[8:]), binary.BigEndian.Uint64(t[16:]), binary.BigEndian.Uint64(t[24:])
	if w < 1 || w > 8 || r < 1 || r > 8 || off < 9 || off >= uint64(len(data)-32) || root >= n ||
		n > uint64(len(data)) || n*uint64(w) != uint64(len(data)-32)-off ||
		(n-1)>>(8*r) != 0 || (off-1)>>(8*w) != 0 {
		return manifest{}, errManifest
	}
	p := binaryPlist{objects: data[:off], offsets: data[off : len(data)-32], width: w, ref: r, remaining: 1 << 20}
	fields := p.dict(p.object(root))
	m := manifest{version: fields["ProductVersion"].text(), build: fields["ProductBuildVersion"].text()}
	for _, obj := range p.refs(fields["SupportedProductTypes"], plistArray) {
		m.products = append(m.products, obj.text())
	}
	for _, obj := range p.refs(fields["BuildIdentities"], plistArray) {
		id := p.dict(obj)
		info := p.dict(id["Info"])
		entry := identity{board: info["DeviceClass"].text(), product: id["Ap,ProductType"].text(), platform: id["Ap,SDKPlatform"].text()}
		if entry.board == "" || id["Ap,ProductType"] != nil && entry.product == "" || id["Ap,SDKPlatform"] != nil && entry.platform == "" {
			return manifest{}, errManifest
		}
		entry.behavior = info["RestoreBehavior"].text()
		if id["Manifest"] != nil {
			components := p.dict(id["Manifest"])
			if components == nil {
				return manifest{}, errManifest
			}
			for key, obj := range components {
				kind := componentKey(key)
				if kind == "" {
					continue
				}
				fields := p.dict(obj)
				if fields == nil {
					return manifest{}, errManifest
				}
				var ref componentRef
				if fields["Info"] != nil {
					info := p.dict(fields["Info"])
					ref.path = info["Path"].text()
					ref.payloadType = info["Img4PayloadType"].text()
					if info["Img4PayloadType"] != nil && len(ref.payloadType) != 4 {
						return manifest{}, errManifest
					}
					if info == nil || info["Path"] != nil && ref.path == "" {
						return manifest{}, errManifest
					}
				}
				if digest := fields["Digest"]; digest != nil {
					raw := digest.payload(4, 1, 64)
					if len(raw) == 0 {
						return manifest{}, errManifest
					}
					ref.digest = string(raw)
				}
				if err := entry.add(kind, ref); err != nil {
					return manifest{}, err
				}
			}
		}
		m.identities = append(m.identities, entry)
	}
	if m.version == "" || m.build == "" || len(m.products) == 0 || len(m.identities) == 0 {
		return manifest{}, errManifest
	}
	return m, nil
}

type plistObject []byte

func bigNumber(b []byte) (v uint64) {
	for _, n := range b {
		v = v<<8 | uint64(n)
	}
	return v
}

func (p *binaryPlist) object(id uint64) plistObject {
	if id >= uint64(len(p.offsets)/p.width) {
		return nil
	}
	pos := int(id) * p.width
	off := bigNumber(p.offsets[pos : pos+p.width])
	if off < 8 || off >= uint64(len(p.objects)) {
		return nil
	}
	return p.objects[off:]
}

// 长度 15 表示后跟独立的整数对象。乘法和切片前先核对元素数上限。
func (o plistObject) payload(tag byte, stride, limit int) []byte {
	if len(o) == 0 || o[0]>>4 != tag {
		return nil
	}
	n := uint64(o[0] & 15)
	o = o[1:]
	if n == 15 {
		if len(o) == 0 || o[0] < 0x10 || o[0] > 0x13 {
			return nil
		}
		width := 1 << (o[0] & 15)
		if len(o) <= width {
			return nil
		}
		n = bigNumber(o[1 : 1+width])
		o = o[1+width:]
	}
	if n > uint64(limit) || n > uint64(len(o)/stride) {
		return nil
	}
	return o[:int(n)*stride]
}

func (o plistObject) text() string {
	if raw := o.payload(plistASCII, 1, 256); raw != nil {
		return string(raw)
	}
	raw := o.payload(plistUTF16, 2, 256)
	buf := make([]uint16, len(raw)/2)
	for i := range buf {
		buf[i] = binary.BigEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(buf))
}

func (p *binaryPlist) refs(o plistObject, tag byte) []plistObject {
	stride := p.ref
	if tag == plistDict {
		stride *= 2
	}
	raw := o.payload(tag, stride, 1024)
	count := len(raw) / p.ref
	if count == 0 || count > p.remaining {
		return nil
	}
	p.remaining -= count
	out := make([]plistObject, count)
	for i := range out {
		out[i] = p.object(bigNumber(raw[i*p.ref : (i+1)*p.ref]))
		if out[i] == nil {
			return nil
		}
	}
	return out
}

// 字典先连续存放所有键的引用，再按相同顺序存放值的引用。
func (p *binaryPlist) dict(o plistObject) map[string]plistObject {
	items := p.refs(o, plistDict)
	if items == nil {
		// Distinguish a valid empty dictionary from a malformed object or exhausted budget.
		if raw := o.payload(plistDict, p.ref*2, 1024); raw == nil || len(raw) != 0 {
			return nil
		}
	}
	n := len(items) / 2
	out := make(map[string]plistObject, n)
	for j, obj := range items[:n] {
		key := obj.text()
		if key == "" || out[key] != nil {
			return nil
		}
		out[key] = items[n+j]
	}
	return out
}
