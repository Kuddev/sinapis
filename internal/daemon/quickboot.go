package daemon

import (
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

// resolveQuickBootTag picks the default verified warm snapshot slot for a
// native engine when the runtime declares memory_snapshot support and the
// bundle contains a complete sinapis-warm-1..8 generation. Returning empty
// strings falls back cleanly to a normal cold boot.
func resolveQuickBootTag(spec vm.Spec) (tag, slot string) {
	if spec.Engine != "sinapis-ios" {
		return "", ""
	}
	manifest, err := engine.ReadManifest(spec.Runtime)
	if err != nil || !manifest.Capabilities.MemorySnapshot {
		return "", ""
	}
	slot, ok := vm.DefaultWarmSlot(spec.Directory, spec.NativeGuestID())
	if !ok {
		return "", ""
	}
	tag, err = vm.WarmTag(slot)
	if err != nil {
		return "", ""
	}
	return tag, slot
}
