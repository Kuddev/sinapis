package nativemacos

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 通用包的产品和身份顺序可不同，旧身份没有 Ap,ProductType。
const universal = `<plist version="1.0"><dict>
<key>ProductVersion</key><string>26.6.2</string>
<key>ProductBuildVersion</key><string>25G83</string>
<key>SupportedProductTypes</key><array><string>Mac14,2</string><string>VirtualMac2,1</string><string>iMac21,2</string></array>
<key>BuildIdentities</key><array>
<dict><key>Ap,ProductType</key><string>VirtualMac2,1</string>
<key>Ap,SDKPlatform</key><string>macosx</string>
<key>Info</key><dict><key>DeviceClass</key><string>vma2macosap</string></dict></dict>
<dict><key>Info</key><dict><key>DeviceClass</key><string>j457ap</string></dict></dict>
<dict><key>Info</key><dict><key>DeviceClass</key><string>j413ap</string></dict>
<key>Manifest</key><dict><key>DeviceClass</key><string>d47ap</string></dict></dict>
<dict><key>Info</key><dict><key>DeviceClass</key><string>j413ap</string></dict></dict>
</array></dict></plist>`

func fixtureIPSW(t *testing.T, body string, manifests ...string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	link := &zip.FileHeader{Name: "BootabilityBrain.framework/Versions/Current"}
	link.SetMode(os.ModeSymlink | 0777)
	if _, err := w.CreateHeader(link); err != nil {
		t.Fatal(err)
	}
	for _, name := range manifests {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "UniversalMac_Restore.ipsw")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInspectUniversalMac(t *testing.T) {
	file := fixtureIPSW(t, universal, manifestName)
	got, err := InspectIPSW(file, "VirtualMac2,1", "vma2macosap")
	if err != nil || got.Version != "26.6.2" || got.Build != "25G83" || got.ExpandedBytes != int64(len(universal)) ||
		!slices.Equal(got.Products, []string{"Mac14,2", "VirtualMac2,1", "iMac21,2"}) ||
		!slices.Equal(got.Boards, []string{"j413ap", "vma2macosap", "j457ap"}) {
		t.Fatalf("清单信息 %+v %v", got, err)
	}
	for _, pair := range [][2]string{{"Mac14,2", "j457ap"}, {"Mac14,3", ""}, {"", "d47ap"}} {
		if _, err := InspectIPSW(file, pair[0], pair[1]); err == nil {
			t.Errorf("接受了不匹配的身份 %v", pair)
		}
	}
}

func TestRejectInvalidManifest(t *testing.T) {
	for _, change := range [][2]string{
		{"Mac14,2", "iPhone17,3"}, {"Mac14,2", "MacBookPro16,1"}, {"Mac14,2", "Mac14,2Beta"},
		{"macosx", "iphoneos"}, {"vma2macosap", "d47ap"}, {"j457ap", "j413ap"},
		{"<key>Ap,ProductType</key><string>VirtualMac2,1", "<key>Ap,ProductType</key><string>Mac14,2"},
		{"ProductVersion", "Other"}, {"ProductBuildVersion", "ProductVersion"},
		{"</plist>", ""}, {"</plist>", "</plist><plist/>"},
		{"<string>d47ap</string>", strings.Repeat("<dict>", 65) + strings.Repeat("</dict>", 65)},
	} {
		body := strings.Replace(universal, change[0], change[1], 1)
		if _, err := InspectIPSW(fixtureIPSW(t, body, manifestName), "", ""); err == nil {
			t.Errorf("接受了无效字段 %q", change[0])
		}
	}
}

func TestManifestArchiveBounds(t *testing.T) {
	for _, names := range [][]string{{"dir/" + manifestName}, {manifestName, strings.ToLower(manifestName)}, {manifestName, "../escape"}} {
		if _, err := InspectIPSW(fixtureIPSW(t, universal, names...), "", ""); err == nil {
			t.Errorf("接受了无效目录 %v", names)
		}
	}
	file := fixtureIPSW(t, universal, manifestName)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	header := data[bytes.LastIndex(data, []byte("PK\x01\x02")):]
	for _, size := range []uint32{maxManifestBytes + 1, uint32(len(universal) - 1)} {
		binary.LittleEndian.PutUint32(header[24:], size)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectIPSW(file, "", ""); err == nil {
			t.Errorf("接受了错误的清单大小 %d", size)
		}
	}
	binary.LittleEndian.PutUint32(header[24:], uint32(len(universal)))
	header[16] ^= 1
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectIPSW(file, "", ""); !errors.Is(err, zip.ErrChecksum) {
		t.Errorf("未检查 CRC %v", err)
	}
}
