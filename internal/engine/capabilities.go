package engine

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// Capabilities describes implemented backend operations independently of UI
// names. A lifecycle state may temporarily disable a supported operation.
func Capabilities(name, runtimePath string) map[string]uiapi.Capability {
	result := map[string]uiapi.Capability{}
	for _, key := range []string{"start", "stop", "pause", "resume", "snapshot.disk", "snapshot.full", "clone", "frames.shm", "frames.gpu", "console.embed", "input.touch", "input.keyboard", "input.text", "agent.vsock", "gpu.accel", "net.policy"} {
		result[key] = uiapi.Capability{Reason: "当前引擎尚未实现此能力"}
	}
	result["snapshot.full"] = uiapi.Capability{Reason: "此引擎产物尚未验证热快照，请关机后使用基线快照"}
	switch name {
	case "vphone-linux":
		for _, key := range []string{"start", "stop", "pause", "resume", "agent.vsock"} {
			result[key] = uiapi.Capability{Available: true}
		}
	case "vphone-cli":
		for _, key := range []string{"start", "stop"} {
			result[key] = uiapi.Capability{Available: true}
		}
	case "sinapis-ios":
		result["cpu.whpx"] = uiapi.Capability{Reason: "原生引擎清单不可用"}
		for _, key := range []string{"start", "stop", "pause", "resume", "agent.vsock"} {
			result[key] = uiapi.Capability{Available: true}
		}
		// The native core has a truthful feature manifest. A frame transport library
		// alone does not establish that the renderer publishes frames.
		if manifest, err := ReadManifest(runtimePath); err == nil {
			result["cpu.whpx"] = whpxCapability(runtimePath, manifest, host.ARM64WHPX)
			if manifest.Capabilities.MemorySnapshot {
				result["snapshot.full"] = uiapi.Capability{Available: true}
			}
			if manifest.Capabilities.Graphics && manifest.Capabilities.FrameBus {
				result["frames.shm"] = uiapi.Capability{Available: true}
				result["console.embed"] = uiapi.Capability{Available: true}
				result[uiapi.InputTouch] = uiapi.Capability{Available: manifest.Capabilities.InputTouch, Reason: "此引擎产物尚未验证触摸输入"}
				c := manifest.Capabilities
				if manifest.Schema == 1 && c.Board == "vresearch101" && c.CPU == string(ARM64AppleGXF) && c.Accelerator == "tcg" && c.InputTouch && c.InputKeyboard {
					result[uiapi.InputKeyboard] = uiapi.Capability{Available: true}
				}
				if manifest.Schema == 1 && c.Board == "virt" && c.CPU == string(ARM64Generic) && c.Accelerator == "tcg" {
					for _, key := range []string{uiapi.InputTouch, uiapi.InputKeyboard, "input.pointer", "input.scroll"} {
						result[key] = uiapi.Capability{Available: true}
					}
				}
			}
			if !manifest.Capabilities.Graphics {
				result["start"] = uiapi.Capability{Reason: "原生引擎显示组件尚未就绪"}
			}
		} else {
			result["start"] = uiapi.Capability{Reason: "原生引擎清单不可用"}
		}
	}
	return result
}

type Manifest struct {
	Schema       int    `json:"schema"`
	Platform     string `json:"platform"`
	Capabilities struct {
		Board           string `json:"board"`
		CPU             string `json:"cpu"`
		Accelerator     string `json:"accelerator"`
		Graphics        bool   `json:"graphics"`
		FrameBus        bool   `json:"frames_shm"`
		InputTouch      bool   `json:"input_touch"`
		InputKeyboard   bool   `json:"input_keyboard"`
		VirtIOSound     bool   `json:"virtio_sound"`
		IOSBootVerified bool   `json:"ios_boot_verified"`
		MemorySnapshot  bool   `json:"memory_snapshot"`
	} `json:"capabilities"`
}

func ReadManifest(directory string) (Manifest, error) {
	var result Manifest
	path := filepath.Join(directory, "manifest.json")
	stat, err := os.Lstat(path)
	if err != nil {
		return result, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 1<<20 {
		return result, errors.New("invalid engine manifest")
	}
	f, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	decoder := json.NewDecoder(io.LimitReader(f, 1<<20+1))
	if err = decoder.Decode(&result); err != nil {
		return result, err
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return result, errors.New("trailing engine manifest data")
	}
	return result, nil
}
