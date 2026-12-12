package nativemacos

import (
	"encoding/binary"
	"testing"

	"howett.net/plist"
)

func TestBinaryUniversalMac(t *testing.T) {
	var fields map[string]any
	if _, err := plist.Unmarshal([]byte(universal), &fields); err != nil {
		t.Fatal(err)
	}
	encode := func() []byte {
		data, err := plist.Marshal(fields, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := encode()
	inspect := func(data []byte) (FirmwareInfo, error) {
		return InspectIPSW(fixtureIPSW(t, string(data), manifestName), "VirtualMac2,1", "vma2macosap")
	}
	if got, err := inspect(data); err != nil || got.Build != "25G83" || len(got.Products) != 3 {
		t.Fatal(got, err)
	}
	id := fields["BuildIdentities"].([]any)[0].(map[string]any)
	for _, bad := range []any{"iPhone17,3", uint64(42)} {
		id["Ap,ProductType"] = bad
		if _, err := inspect(encode()); err == nil {
			t.Fatal("accepted mismatched product type")
		}
	}
	trailer := data[len(data)-32:]
	for _, i := range []int{6, 7, 8, 16, 24} {
		save := trailer[i]
		trailer[i] = 255
		if _, err := inspect(data); err == nil {
			t.Fatal("invalid trailer", i)
		}
		trailer[i] = save
	}
	off := binary.BigEndian.Uint64(trailer[24:])
	clear(data[off : len(data)-32])
	if _, err := inspect(data); err == nil {
		t.Fatal("accepted offset into header")
	}
}

func FuzzBinaryManifest(f *testing.F) {
	var fields map[string]any
	if _, err := plist.Unmarshal([]byte(universal), &fields); err != nil {
		f.Fatal(err)
	}
	data, err := plist.Marshal(fields, plist.BinaryFormat)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Fuzz(func(t *testing.T, input []byte) {
		m, err := binaryManifest(input)
		if err == nil && (len(m.products) > 1024 || len(m.identities) > 1024) {
			t.Fatal("oversized identity table")
		}
	})
}
