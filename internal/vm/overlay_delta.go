package vm

import (
	"encoding/binary"
	"errors"
	"io"
)

// Emit a bounded, disposable qcow2 v3 image. A 4 KiB cluster maps exactly
// one changed page; absent L2 entries inherit bytes from Disk.qcow2.
// Layout: header, refcount table, refcount blocks, L1, used L2s, pages.
func writeDelta(w io.Writer, size int64, pages []BlockPatch) error {
	const (
		cluster = 4096
		entries = cluster / 8
		refs    = cluster / 2
		copied  = uint64(1) << 63
	)
	if size <= 0 || size > 2048<<30 || size%cluster != 0 || len(pages) == 0 || len(pages) > 512 {
		return errors.New("invalid qcow2 delta size")
	}
	l1Count := (int(size/cluster) + entries - 1) / entries
	l1Clusters := (l1Count + entries - 1) / entries
	l2Count := 0
	prev := int64(-1)
	for _, p := range pages {
		if p.Offset <= prev || p.Offset > size-cluster || p.Offset%cluster != 0 || len(p.After) != cluster {
			return errors.New("invalid or unordered qcow2 delta block")
		}
		if prev < 0 || p.Offset/(cluster*entries) != prev/(cluster*entries) {
			l2Count++
		}
		prev = p.Offset
	}
	// Each refcount block also needs one reference to itself.
	refBlocks := (2 + l1Clusters + l2Count + len(pages) + refs - 2) / (refs - 1)
	l1 := 2 + refBlocks
	l2 := l1 + l1Clusters
	data := l2 + l2Count
	meta := make([]byte, data*cluster)
	be := binary.BigEndian
	copy(meta, "QFI\xfb")
	be.PutUint32(meta[4:], 3)
	be.PutUint64(meta[8:], 128)
	be.PutUint32(meta[16:], uint32(len(overlayName)))
	be.PutUint32(meta[20:], 12)
	be.PutUint64(meta[24:], uint64(size))
	be.PutUint32(meta[36:], uint32(l1Count))
	be.PutUint64(meta[40:], uint64(l1*cluster))
	be.PutUint64(meta[48:], cluster)
	be.PutUint32(meta[56:], 1)
	be.PutUint32(meta[96:], 4) // log2(16-bit refcount)
	be.PutUint32(meta[100:], 104)
	be.PutUint32(meta[104:], 0xe2792aca) // explicit backing format
	be.PutUint32(meta[108:], 5)
	copy(meta[112:], "qcow2")
	copy(meta[128:], overlayName)
	for i := range refBlocks {
		be.PutUint64(meta[cluster+i*8:], uint64((2+i)*cluster))
	}
	for i := range data + len(pages) {
		be.PutUint16(meta[2*cluster+i*2:], 1)
	}
	last := -1
	for i, p := range pages {
		page := int(p.Offset / cluster)
		if idx := page / entries; idx != last {
			be.PutUint64(meta[l1*cluster+idx*8:], copied|uint64(l2*cluster))
			last = idx
			l2++
		}
		be.PutUint64(meta[(l2-1)*cluster+(page%entries)*8:], copied|uint64((data+i)*cluster))
	}
	if _, err := w.Write(meta); err != nil {
		return err
	}
	for _, p := range pages {
		if _, err := w.Write(p.After); err != nil {
			return err
		}
	}
	return nil
}
