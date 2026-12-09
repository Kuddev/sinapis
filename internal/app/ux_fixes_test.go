package app

import (
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestPreparingStateLabelsAndActiveFiltering(t *testing.T) {
	if got := stateLabel("preparing"); got != "准备中" {
		t.Fatalf("preparing label = %q, want 准备中", got)
	}
	if !isPreparingState("preparing") || !isPreparingState("provisioning") {
		t.Fatal("preparing/provisioning must be recognized as preparing states")
	}
	if !isActiveDeviceState("starting") || !isActiveDeviceState("running") || !isActiveDeviceState("paused") {
		t.Fatal("starting/running/paused must be active device states")
	}
	if isActiveDeviceState("stopped") || isActiveDeviceState("preparing") {
		t.Fatal("stopped/preparing must not be active device states")
	}
}

func TestMemoryAdmissionErrorOffersForceStartAndFriendlyCopy(t *testing.T) {
	m := New(nil)
	m.failed = true
	m.lastRequest = uiapi.Request{Action: "start", ID: "vm-1"}
	m.detail = "insufficient available memory: need 6144 MiB including 2048 MiB headroom, have 3291 MiB"
	if !m.canForceStartLastRequest() {
		t.Fatal("expected memory admission failure on start to offer force start")
	}
	formatted := m.formatFeedbackDetail(m.detail)
	if formatted == m.detail {
		t.Fatal("expected friendly localized guidance for memory admission failure")
	}
	m.lastRequest.Force = true
	if m.canForceStartLastRequest() {
		t.Fatal("should not offer force start again when request already had Force=true")
	}
}

func TestDeviceSortOrderReindex(t *testing.T) {
	m := New(nil)
	m.state.Devices = []uiapi.Device{
		{ID: "b", Name: "Beta", System: "ios", State: "stopped"},
		{ID: "a", Name: "Alpha", System: "ios", State: "starting"},
	}
	m.sortOrder = "name"
	m.reindex()
	if len(m.visibleDevices) != 2 || m.state.Devices[m.visibleDevices[0]].ID != "a" {
		t.Fatalf("sort by name failed: %v", m.visibleDevices)
	}
	m.sortOrder = "state"
	m.reindex()
	if m.state.Devices[m.visibleDevices[0]].ID != "a" {
		t.Fatalf("sort by state failed: %v", m.visibleDevices)
	}
	m.filter = "running"
	m.reindex()
	if len(m.visibleDevices) != 1 || m.state.Devices[m.visibleDevices[0]].ID != "a" {
		t.Fatalf("active filter should include starting devices: %v", m.visibleDevices)
	}
}
