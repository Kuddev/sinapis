package daemon

import (
	"github.com/Kuddev/sinapis/internal/vm"
	"testing"
)

func TestReadinessDoesNotReviveExitedOrReplacedProcess(t *testing.T) {
	m := NewManager(t.TempDir())
	p := &process{record: vm.Record{Spec: vm.Spec{ID: "phone"}, State: "starting"}}
	m.active["phone"] = p
	m.confirmNativeReady(p)
	if p.record.State != "running" || !p.record.GuestReady {
		t.Fatal(p.record)
	}
	for _, state := range []string{"stopping", "stopped", "failed"} {
		p.record.State = state
		p.record.GuestReady = false
		m.confirmNativeReady(p)
		if p.record.State != state || p.record.GuestReady {
			t.Fatal("late health revived process", p.record)
		}
	}
	p.record.State = "starting"
	m.active["phone"] = &process{}
	m.confirmNativeReady(p)
	if p.record.GuestReady {
		t.Fatal("late health accepted for replaced process")
	}
}
