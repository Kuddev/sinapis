package nativemacos

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"testing"
)

func testAEA(records ...string) []byte {
	data := []byte("AEA1\x01\x00\x00\x00\x00\x00\x00\x00")
	for _, s := range records {
		data = binary.LittleEndian.AppendUint32(data, uint32(4+len(s)))
		data = append(data, s...)
	}
	binary.LittleEndian.PutUint32(data[8:], uint32(len(data)-12))
	return append(data, make([]byte, 144)...)
}

func TestAEAHeader(t *testing.T) {
	data := testAEA("name\x00\xff\x00", "other\x00hidden")
	r := bytes.NewReader(data)
	h, err := ReadAEAHeader(r, int64(len(data)))
	if err != nil || h.Profile != 1 || h.ScryptStrength != 0 || r.Len() != 144 || !bytes.Equal(h.Metadata["name"], []byte{255, 0}) {
		t.Fatal("AEA prefix", err)
	}
	if out, _ := json.Marshal(h); bytes.Contains(out, []byte("hidden")) {
		t.Fatal("leaked metadata")
	}
	bad := testAEA("name\x00x")
	binary.LittleEndian.PutUint32(bad[12:], 0xffffffff)
	for i, b := range [][]byte{bad, data[:11], data[:len(data)-1], testAEA("missing"), testAEA("k\x00A", "k\x00B"), testAEA("\x00x"), []byte("AEA1\x01\x00\x00\x00\xff\xff\xff\xff")} {
		if _, err := ReadAEAHeader(bytes.NewReader(b), int64(len(b))); err == nil {
			t.Fatalf("accepted %d", i)
		}
	}
	srv := serveRestore(t, restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), true, data), nil)
	img, err := OpenRemoteIPSW(t.Context(), srv.Client(), srv.URL, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	if h, err = img.InspectAEA(t.Context(), SystemImage); err != nil || len(h.Metadata) != 2 {
		t.Fatal(err)
	}
	if _, err = img.InspectAEA(t.Context(), RestoreRamDisk); err == nil {
		t.Fatal("accepted dmg")
	}
}

func TestAEA25G83(t *testing.T) {
	url := os.Getenv("SINAPIS_TEST_MAC_INDEX_URL")
	if url == "" {
		t.Skip("requires UniversalMac 25G83")
	}
	r, err := OpenRemoteIPSW(t.Context(), nil, url, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Info.Build != "25G83" {
		t.Skip("different build")
	}
	osImage, _ := r.Image(SystemImage)
	ram, _ := r.Image(RestoreRamDisk)
	if osImage.Name != "094-96884-092.dmg.aea" || osImage.Bytes != 10334765056 || ram.Name != "094-96989-093.dmg" || ram.Bytes != 211812379 {
		t.Fatal("25G83 image identity mismatch")
	}
	h, err := r.InspectAEA(t.Context(), SystemImage)
	if err != nil || h.Profile != 1 || len(h.Metadata) == 0 {
		t.Fatal(err)
	}
	t.Logf("25G83 method=%d profile=%d auth=%d fields=%d requests=%d", osImage.Method, h.Profile, h.AuthBytes, len(h.Metadata), r.source.Requests())
}
