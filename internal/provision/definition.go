package provision

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"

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
	if system == "ios" {
		d.Minimum.DiskGiB = uiapi.MinIOSDiskGiB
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
