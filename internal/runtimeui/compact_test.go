package runtimeui

import (
	"context"
	"errors"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type compactController struct {
	fakeController
	result vm.CompactResult
}

func (c *compactController) Snapshot(_ context.Context, r uiapi.Request) (any, error) {
	if r.Action == "snapshot.list" {
		return []vm.SnapshotRecord{}, nil
	}
	if r.ID != "phone" || r.Action != "vm.compact" || r.Path != "" || r.Directory != "" {
		return nil, errors.New("unexpected target")
	}
	return c.result, nil
}
func TestCompactFeedback(t *testing.T) {
	b := testBackend(t)
	c := &compactController{}
	b.Controller = c
	shared, private, estimate := int64(500), int64(70), int64(30)
	c.records = []vm.Record{{Spec: vm.Spec{ID: "phone", Engine: uiapi.NativeIOSEngine}, State: "stopped", DiskUsage: vm.DiskUsage{SharedBaseBytes: &shared, PrivateLayerBytes: &private}}}
	run := func(name string) (uiapi.Event, error) {
		return b.Run(t.Context(), uiapi.Request{Action: "vm.compact", ID: "phone", Name: name}, nil)
	}
	c.result = vm.CompactResult{BeforeBytes: 100, AfterBytes: 100, SkipReason: "estimate_only"}
	if _, err := run("zstd/estimate/0"); err == nil {
		t.Fatal("missing estimate")
	}
	c.result.EstimatedSavingsBytes = &estimate
	if e, err := run("zstd/estimate/0"); err != nil || e.Stage != "磁盘瘦身预估完成" || e.Snapshot != nil {
		t.Fatal(e, err)
	}
	c.result.SkipReason = "estimated_below_minimum"
	if e, err := run("zstd/compact/31"); err != nil || e.Stage != "已跳过磁盘瘦身" || len(c.calls) != 0 {
		t.Fatal(e, err)
	}
	c.result.Replaced, c.result.AfterBytes, c.result.SkipReason = true, 70, ""
	e, err := run("zstd/compact/1")
	if err != nil || e.Snapshot == nil || len(e.Snapshot.Devices) != 1 || e.Snapshot.Devices[0].DiskUsedBytes != 570 || e.Snapshot.Devices[0].Capabilities["vm.compact"].Available {
		t.Fatal(e, err)
	}
	c.err = errors.New("cannot refresh")
	if e, err := run("zstd/compact/1"); err != nil || e.Detail == "" || e.Snapshot != nil || len(e.ResultJSON) == 0 {
		t.Fatal(e, err)
	}
}
