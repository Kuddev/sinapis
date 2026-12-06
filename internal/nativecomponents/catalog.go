package nativecomponents

import (
	"strings"

	"github.com/Kuddev/sinapis/internal/store"
)

const romSource = "https://raw.githubusercontent.com/Lakr233/vphone-cli/1316940501398ea279f960ee7d838f93885730d4/VPhoneExecutable/VPhoneVirtualization/Resources/"

// WindowsPackages contains independently downloadable components with verified
// native builds. Firmware preparation and guest payload packages are added when
// their complete Windows implementations have passed the corresponding gates.
// Each call returns independent values so callers cannot mutate the built-ins.
func WindowsPackages() []Package {
	engine := Package{ID: "ios-engine", Platform: "windows-amd64", Required: []string{"manifest.json", "qemu-system-aarch64.exe", "qemu-img.exe", "reims_vgpu_c.dll", "vulkan-1.dll", "licenses/QEMU-COPYING"}, Sources: []Source{{
		Artifact: store.Artifact{ID: "ios-engine", Name: "原生 iOS 引擎", Version: "30e0966", Size: 380071282, SHA256: "f245ca872545f7dd5d4349d54050a5dba278a935b79802849c66d19f4fd58a9a", URLs: []string{"https://nightly.link/Kuddev/sinapis/actions/runs/47599714780/sinapis-engine-ios-windows-amd64-graphics.zip"}},
		ZIPEntry: "sinapis-engine-ios-windows-amd64-graphics.zip",
	}}}
	restore := Package{ID: "ios-restore", Platform: "windows-amd64", Required: []string{"manifest.json", "sinapis-restore-core.exe", "NOTICE"}, Sources: []Source{{
		Artifact: store.Artifact{ID: "ios-restore", Name: "iOS 恢复工具", Version: "0e58eff", Size: 8210722, SHA256: "0927992885ece5f6801a5b421ae4250f57a7e3476991425d1eaaf78930ebf0b5", URLs: []string{"https://nightly.link/Kuddev/sinapis/actions/runs/47636156853/sinapis-native-restore-windows-amd64.zip"}},
		ZIPEntry: "sinapis-native-restore-windows-amd64.zip",
	}}}
	roms := Package{ID: "ios-boot-roms", Platform: "windows-amd64"}
	for _, file := range []struct {
		name string
		size int64
		hash string
	}{
		{"OpenAVB/OpenAVB.bin", 460057, "bbcabe73fd39fb92b96fbb4c661c1a15b0f9e5d9411468f7954c4f433911cb9c"},
		{"OpenAVB/LICENSE", 4206, "3163d15f6fd1fff99a7a2f77b178239d6846538ab9092a2686d726e80f64a5a8"},
		{"OpenAVB/APSL-2.0.txt", 19829, "e5881019d8766c1e88a5fe1dbca4ba40c78011d41fcb18f6e9f50df60182685b"},
		{"OpenAVB/README.md", 3006, "0b6a7b0fddaa6b0688044100f008d9aa1746e6f76a05a628cca5cc0fd39a90e2"},
		{"OpenSEP/OpenSEP.bin", 147512, "92690b9c7e900ec0054271dbbc0444ee2d8567c8d41d3a2e491ba011e2b08b12"},
		{"OpenSEP/LICENSE", 1068, "cb68cb38b0ae1dd31af99ee0e239335ec22026ca8837e29d3edb12627c1bfbc6"},
		{"OpenSEP/README.md", 2613, "396007d365c5921bece9acfa98e648bf7633cfebeda6a4386868d74ce4cd1b50"},
	} {
		roms.Sources = append(roms.Sources, Source{File: file.name, Artifact: store.Artifact{ID: "ios-rom-" + strings.ReplaceAll(file.name, "/", "-"), Name: file.name, Version: "1316940", URLs: []string{romSource + file.name}, SHA256: file.hash, Size: file.size}})
		roms.Required = append(roms.Required, file.name)
	}
	return []Package{engine, restore, roms}
}
