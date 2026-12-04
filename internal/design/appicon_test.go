package design

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestAppIconNativeAndPortableSizes(t *testing.T) {
	icon := WindowIcon()
	if icon.Size != AppIconWindowSize || len(icon.RGBA) != icon.Size*icon.Size*4 {
		t.Fatal("native window icon malformed")
	}
	data, err := os.ReadFile("../../assets/icons/icon.ico")
	if err != nil {
		t.Fatal(err)
	}
	count := int(binary.LittleEndian.Uint16(data[4:]))
	if count != len(AppIconSizes) {
		t.Fatal("ICO does not contain required size set")
	}
	for i, size := range AppIconSizes {
		value := int(data[6+i*16])
		if value == 0 {
			value = 256
		}
		if value != size {
			t.Fatalf("ICO entry %d is %d, want %d", i, value, size)
		}
	}
}
