package runtimeui

import (
	"context"
	"errors"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type quickBootController struct {
	fakeController
	coldCalls []struct {
		id    string
		force bool
	}
	warmCalls []struct {
		id, slot string
	}
}

func (c *quickBootController) StartCold(_ context.Context, id string, force bool) (vm.Record, error) {
	c.coldCalls = append(c.coldCalls, struct {
		id    string
		force bool
	}{id, force})
	return vm.Record{Spec: vm.Spec{ID: id, Name: "iPhone"}, State: "starting", Detail: "cold"}, nil
}

func (c *quickBootController) StartWarm(_ context.Context, id, slot string) (vm.Record, error) {
	c.warmCalls = append(c.warmCalls, struct{ id, slot string }{id, slot})
	return vm.Record{Spec: vm.Spec{ID: id, Name: "iPhone"}, State: "starting", Detail: "warm"}, nil
}

func TestBackendStartColdAndStartWarmRouting(t *testing.T) {
	b := testBackend(t)
	ctrl := &quickBootController{}
	b.Controller = ctrl

	if _, err := b.Run(context.Background(), uiapi.Request{Action: "start.cold", ID: "vm-1", Force: true}, nil); err != nil {
		t.Fatalf("start.cold force=true failed: %v", err)
	}
	if len(ctrl.coldCalls) != 1 || ctrl.coldCalls[0].id != "vm-1" || !ctrl.coldCalls[0].force {
		t.Fatalf("unexpected cold calls: %+v", ctrl.coldCalls)
	}

	if _, err := b.Run(context.Background(), uiapi.Request{Action: "start.warm", ID: "vm-1", Name: "1", Force: true}, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("start.warm force=true = %v, want ErrUnsupported", err)
	}

	if _, err := b.Run(context.Background(), uiapi.Request{Action: "start.warm", ID: "vm-1", Name: "1"}, nil); err != nil {
		t.Fatalf("start.warm failed: %v", err)
	}
	if len(ctrl.warmCalls) != 1 || ctrl.warmCalls[0].id != "vm-1" || ctrl.warmCalls[0].slot != "1" {
		t.Fatalf("unexpected warm calls: %+v", ctrl.warmCalls)
	}
}
