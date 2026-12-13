package provision

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type Definition struct {
	Schema    string          `json:"schema"`
	ID        string          `json:"id"`
	HostOS    []string        `json:"host_os"`
	HostArch  []string        `json:"host_arch"`
	EngineMin string          `json:"engine_min,omitempty"`
	EngineMax string          `json:"engine_max,omitempty"`
	Minimum   uiapi.Resources `json:"minimum"`
	Steps     []RecipeStep    `json:"steps"`
}
type RecipeStep struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Name      string   `json:"name"`
	Needs     []string `json:"needs,omitempty"`
	Operation string   `json:"operation,omitempty"`
}

var stepName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

func (d Definition) Ordered() ([]RecipeStep, error) {
	if d.Schema != "recipe.v1" || !stepName.MatchString(d.ID) || len(d.Steps) == 0 || len(d.Steps) > 256 || len(d.HostOS) == 0 || len(d.HostArch) == 0 {
		return nil, errors.New("invalid recipe.v1 header")
	}
	byID := map[string]RecipeStep{}
	for _, step := range d.Steps {
		if !stepName.MatchString(step.ID) || step.Name == "" || len(step.Name) > 256 || len(step.Needs) > 256 {
			return nil, errors.New("invalid recipe step")
		}
		if _, ok := byID[step.ID]; ok {
			return nil, errors.New("duplicate recipe step")
		}
		switch step.Type {
		case "download", "verify", "extract", "guest.wait", "user.action", "snapshot":
		case "engine.run":
			if !stepName.MatchString(step.Operation) {
				return nil, errors.New("engine.run requires a named engine operation")
			}
		default:
			return nil, fmt.Errorf("unknown recipe step type %q", step.Type)
		}
		byID[step.ID] = step
	}
	state := map[string]uint8{}
	var order []RecipeStep
	var visit func(string) error
	visit = func(id string) error {
		if state[id] == 2 {
			return nil
		}
		if state[id] == 1 {
			return errors.New("recipe dependency cycle")
		}
		step, ok := byID[id]
		if !ok {
			return errors.New("recipe dependency missing")
		}
		state[id] = 1
		seen := map[string]bool{}
		for _, need := range step.Needs {
			if seen[need] {
				return errors.New("duplicate recipe dependency")
			}
			seen[need] = true
			if err := visit(need); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, step)
		return nil
	}
	for _, step := range d.Steps {
		if err := visit(step.ID); err != nil {
			return nil, err
		}
	}
	return order, nil
}
func (d Definition) Digest() (string, error) {
	if _, err := d.Ordered(); err != nil {
		return "", err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
func (d Definition) Compatible(os, arch string, resources uiapi.Resources) bool {
	includes := func(values []string, want string) bool {
		for _, v := range values {
			if v == want || v == "any" {
				return true
			}
		}
		return false
	}
	return includes(d.HostOS, os) && includes(d.HostArch, arch) && resources.CPUs >= d.Minimum.CPUs && resources.MemoryGiB >= d.Minimum.MemoryGiB && resources.DiskGiB >= d.Minimum.DiskGiB
}
func builtinDefinition(system string) Definition {
	steps := recipe(system)
	d := Definition{Schema: "recipe.v1", ID: "builtin-" + system, HostOS: []string{runtime.GOOS}, HostArch: []string{runtime.GOARCH}, Minimum: uiapi.Resources{CPUs: 1, MemoryGiB: 1, DiskGiB: 16}}
	if system == "ios" || system == MacOSARM64 {
		d.Minimum.DiskGiB = uiapi.MinDiskGiB
	}
	if system == MacOSARM64 {
		d.HostOS, d.HostArch = []string{"linux", "windows", "darwin"}, []string{"arm64", "amd64"}
	}
	for i, step := range steps {
		kind := "engine.run"
		switch step.ID {
		case "firmware", "components", "installer":
			kind = "download"
		case "verify":
			kind = "verify"
		case "setup", "finish":
			kind = "user.action"
		}
		r := RecipeStep{ID: step.ID, Type: kind, Name: step.Name}
		if kind == "engine.run" {
			r.Operation = step.ID
		}
		if i > 0 {
			r.Needs = []string{steps[i-1].ID}
		}
		d.Steps = append(d.Steps, r)
	}
	return d
}

func MacRecipe() Definition { return builtinDefinition(MacOSARM64) }

// A local JSON descriptor selects the offline bundle path. Direct IPSW
// requests retain their original recipe and preparation receipt.
func MacBundle(r uiapi.Request) bool {
	return r.System == MacOSARM64 && strings.EqualFold(filepath.Ext(r.Path), ".json")
}

func MacBundleRecipe() Definition {
	d := MacRecipe()
	d.ID = "builtin-macos-arm64-bundle"
	d.Steps[0].Name = "校验 IPSW 引导载荷与只读基盘"
	d.Steps[1].Name = "组装私有 UEFI 和薄写层，登记设备"
	return d
}

func ValidateMacRequest(r uiapi.Request) error {
	if r.System != MacOSARM64 || r.Engine != uiapi.NativeIOSEngine || r.Model == "" || r.Version == "" ||
		r.Endpoint != "" || r.Launch || r.Action != "provision" && r.Action != "provision.plan" {
		return errors.New("macos-arm64 需要原生引擎、机型和版本，置备后需单独启动")
	}
	if r.GuestCID < 3 || r.GuestCID == ^uint32(0) || !MacRecipe().Compatible(runtime.GOOS, runtime.GOARCH, r.Resources) {
		return errors.New("macos-arm64 需要支持的宿主、有效 CID 和有效的资源配置")
	}
	for _, path := range []string{r.Directory, r.Path, r.Runtime} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") {
			return errors.New("macos-arm64 需要设备目录、IPSW 或离线描述文件和运行时的规范绝对路径")
		}
	}
	return nil
}
