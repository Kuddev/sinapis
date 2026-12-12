package vm

import (
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

// qemu-img convert writes 64 KiB clusters by default. One standard L2
// table covers 8192 such clusters.
const compactCluster = 64 << 10

type compactExtent struct {
	offset, length int64
}

// Sample up to 2 MiB of private data, evenly spaced by data volume. Holes,
// explicit zeroes and inherited ranges must never dilute the sample.
func estimateCompact(ctx context.Context, dir, tool, codec string, parent DiskBase, original os.FileInfo, before int64) (int64, error) {
	size := parent.VirtualBytes
	if size <= 0 || size > 2048<<30 {
		return 0, errors.New("磁盘容量超出瘦身预估范围")
	}
	depth := 1
	if parent.Name == CloneBase {
		depth++
	}
	var data, compressed, tables int64
	var extents []compactExtent
	lastTable := int64(-1)
	err := visitOverlayMap(ctx, dir, tool, size, depth, func(e imageExtent) error {
		if e.Depth != 0 {
			return nil
		}
		const coverage = compactCluster * (compactCluster / 8)
		first, last := e.Start/coverage, (e.Start+e.Length-1)/coverage
		tables += last - max(first, lastTable+1) + 1
		lastTable = last
		switch {
		case e.Zero:
		case !e.Data:
			return errors.New("无法识别写层数据区间")
		case e.Compressed:
			compressed += e.Length
		case e.Offset == nil || *e.Offset < 0 || *e.Offset > original.Size()-e.Length:
			return errors.New("写层区间超出文件范围")
		default:
			data += e.Length
			extents = append(extents, compactExtent{*e.Offset, e.Length})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	// Header, refcount table and block, first L1 page and touched L2s.
	metadata := (3+tables)*compactCluster + 4096
	if codec != "sparse" && compressed > 0 {
		// Already compressed extents have no linear offsets. Budget their
		// existing footprint, without counting them as fresh savings.
		compressed = max(0, before-metadata-data)
	}
	if data == 0 {
		return max(0, before-metadata-compressed), nil
	}
	f, err := os.Open(filepath.Join(dir, overlayName))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !os.SameFile(original, info) {
		return 0, errors.New("预估期间源写层发生变化")
	}
	projected, err := sampleCompact(ctx, f, codec, extents, data)
	if err != nil {
		return 0, err
	}
	return max(0, before-metadata-compressed-projected), nil
}

func sampleCompact(ctx context.Context, f *os.File, codec string, extents []compactExtent, data int64) (int64, error) {
	var zs *zstd.Encoder
	var dst []byte
	var zlib *flate.Writer
	var buf bytes.Buffer
	var err error
	switch codec {
	case "zstd":
		zs, err = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(compactCluster), zstd.WithEncoderCRC(false))
		if err != nil {
			return 0, err
		}
		defer zs.Close()
	case "zlib":
		zlib, err = flate.NewWriter(&buf, flate.DefaultCompression)
		if err != nil {
			return 0, err
		}
	}
	block := make([]byte, compactCluster)
	zero := make([]byte, compactCluster)
	var start, sampled, encoded int64
	count := min(32, (data+compactCluster-1)/compactCluster)
	for i := range count {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		pos := (2*i + 1) * data / (2 * count)
		for pos >= start+extents[0].length {
			start += extents[0].length
			extents = extents[1:]
		}
		e := extents[0]
		off := (pos - start) / compactCluster * compactCluster
		p := block[:min(compactCluster, e.length-off)]
		if _, err := f.ReadAt(p, e.offset+off); err != nil {
			return 0, err
		}
		sampled += int64(len(p))
		if bytes.Equal(p, zero[:len(p)]) {
			continue
		}
		n := len(p)
		switch codec {
		case "zstd":
			dst = zs.EncodeAll(p, dst[:0])
			n = min(n, len(dst))
		case "zlib":
			buf.Reset()
			zlib.Reset(&buf)
			if _, err := zlib.Write(p); err != nil {
				return 0, err
			}
			if err := zlib.Close(); err != nil {
				return 0, err
			}
			n = min(n, buf.Len())
		}
		encoded += int64(n)
	}
	// 2 TiB times 2 MiB fits in int64. Round up to a host page.
	return (data*encoded/sampled + 4095) &^ 4095, nil
}
