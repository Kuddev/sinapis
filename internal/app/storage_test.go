package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Kuddev/sinapis/internal/compact"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type storageBackend struct{ immediateBackend }

func (storageBackend) Run(_ context.Context, r uiapi.Request, _ func(uiapi.Event)) (uiapi.Event, error) {
	saved := int64(4 << 20)
	result := compact.Result{BeforeBytes: 8 << 20, AfterBytes: 8 << 20, EstimatedSavingsBytes: &saved, SkipReason: "estimate_only"}
	var event uiapi.Event
	if r.Name == "zstd/compact/1" {
		result.AfterBytes, result.Replaced, result.SkipReason = saved, true, ""
		state := storageFixture()
		base := int64(1 << 30)
		state.Devices[0].SetDiskUsage(&base, &saved)
		event.Snapshot = &state
	}
	event.ResultJSON, _ = json.Marshal(result)
	return event, nil
}
func storageFixture() uiapi.Snapshot {
	state := fixture(1)
	base, own := int64(1<<30), int64(8<<20)
	state.Devices[0].SetDiskUsage(&base, &own)
	state.Devices[0].Capabilities["vm.compact"] = uiapi.Capability{Available: true}
	return state
}
func TestStorageEstimateThenConfirm(t *testing.T) {
	m := configured(1)
	m.state = storageFixture()
	m.page, m.selected, m.detailTab = "detail", "device-0", "storage"
	m.backend = storageBackend{}
	m.reindex()
	d := driver(t, m, 1280, 900)
	if _, ok := m.compactRequest(m.selected, false); ok {
		t.Fatal("conversion before estimate")
	}
	click(t, d, "预估瘦身空间")
	pumpDisplay(t, d, func() bool { return !m.busy })
	if m.lastRequest.Name != "zstd/estimate/1" || m.lastRequest.ID != m.selected || m.lastRequest.Directory != "" || !m.disk.canApply(m.currentDevice()) {
		t.Fatal(m.lastRequest, m.disk, m.detail)
	}
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
	click(t, d, "确认瘦身")
	pumpDisplay(t, d, func() bool { return !m.busy })
	if m.lastRequest.Name != "zstd/compact/1" || !m.disk.result.Replaced || m.privateBytes != 4<<20 || m.disk.canApply(m.currentDevice()) {
		t.Fatal(m.lastRequest, m.disk, m.detail)
	}
}
func TestStorageRequiresFreshEstimate(t *testing.T) {
	m := configured(1)
	defer m.Close()
	m.state = storageFixture()
	m.selected = "device-0"
	m.lastRequest, _ = m.compactRequest(m.selected, true)
	for _, bad := range []string{"{}", `{"before_bytes":8388608,"after_bytes":8388608,"estimated_savings_bytes":30}`} {
		e := uiapi.Event{ResultJSON: []byte(bad)}
		m.acceptCompact(&e)
		if e.Err == nil || m.disk.canApply(m.currentDevice()) {
			t.Fatal(e)
		}
	}
	e, _ := (storageBackend{}).Run(t.Context(), m.lastRequest, nil)
	m.acceptCompact(&e)
	d := m.currentDevice()
	if !m.disk.canApply(d) {
		t.Fatal(e)
	}
	if _, ok := m.compactRequest("other", false); ok {
		t.Fatal("wrong device")
	}
	d.State = "running"
	m.reindex()
	d.State = "stopped"
	if _, ok := m.compactRequest(m.selected, false); ok {
		t.Fatal("stale estimate")
	}
	m.acceptCompact(&e)
	zero := int64(0)
	d.SetDiskUsage(nil, &zero)
	if _, ok := m.compactRequest(m.selected, false); ok {
		t.Fatal("allocation changed")
	}
	if n, known := privateUsage(m.state.Devices); n != 0 || !known || allocationLabel(&zero) != "0 B" || allocationLabel(nil) != "—" {
		t.Fatal(n, known)
	}
}
func TestPrivateUsageExcludesSharedAndUnmeasuredDisks(t *testing.T) {
	state := fixture(3)
	if _, known := privateUsage(state.Devices); known {
		t.Fatal("virtual capacity reported as usage")
	}
	base, a, b := int64(32<<30), int64(42<<20), int64(17<<20)
	state.Devices[0].SetDiskUsage(&base, &a)
	state.Devices[1].SetDiskUsage(&base, &b)
	if n, known := privateUsage(state.Devices); !known || n != a+b {
		t.Fatal(n, known)
	}
}
