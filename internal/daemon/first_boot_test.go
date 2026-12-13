package daemon

import (
	"context"
	"os"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

type migrationProbe struct {
	guestProbe
	done chan struct{}
}

func (p migrationProbe) Shutdown(context.Context) error { close(p.done); return nil }

func TestFirstBootProcessOwnership(t *testing.T) {
	m := NewManager(t.TempDir())
	p := &process{record: vm.Record{Spec: vm.Spec{ID: "vm", Engine: "sinapis-ios"}, State: "starting"}, done: make(chan struct{}), channels: &nativeChannels{}}
	p.channels.probe = migrationProbe{done: p.done}
	m.active["vm"] = p
	manual, err := m.FirstBoot(t.Context(), "vm", false)
	if err != nil || manual.Stop != nil {
		t.Fatal("manual launch", err)
	}
	p.bootLog, err = os.Stat("first_boot_test.go")
	if err != nil {
		t.Fatal(err)
	}
	w, err := m.FirstBoot(t.Context(), "vm", false)
	if err != nil || w.Stop == nil {
		t.Fatal(err)
	}
	m.active["vm"] = &process{}
	if w.Stop(t.Context(), "MobileMailMigrator.migrator") == nil {
		t.Fatal("stopped replacement")
	}
	m.active["vm"] = p
	p.control.Lock()
	if w.Stop(t.Context(), "MobileMailMigrator.migrator") == nil {
		t.Fatal("overlapping control")
	}
	p.control.Unlock()
	if err := w.Stop(t.Context(), "Other.migrator"); err == nil {
		t.Fatal("unexpected plugin authorized shutdown")
	}
	p.record.GuestReady = true
	if err := w.Stop(t.Context(), "MobileMailMigrator.migrator"); err != nil || p.recovering {
		t.Fatal(err)
	}
	m.confirmNativeReady(p)
	if p.record.GuestReady || m.canProbe(p) {
		t.Fatal("stale health revived a panicked guest")
	}
	if err := w.Stop(t.Context(), "MobileMailMigrator.migrator"); err != nil {
		t.Fatal(err)
	}
}

func TestFirstBootCaches(t *testing.T) {
	shader, pipeline := t.TempDir(), t.TempDir()
	env := []string{"MESA_SHADER_CACHE_DIR=" + shader, "SINAPIS_PIPELINE_CACHE_DIR=" + pipeline}
	a := firstBootCaches(env)
	if a.Shader == "" || a.Pipeline == "" || a.Shader == a.Pipeline || a.Shader == shader || a.Pipeline == pipeline || firstBootCaches(env) != a {
		t.Fatal(a)
	}
	if got := firstBootCaches(append(env, "MESA_SHADER_CACHE_DISABLE=true", "SINAPIS_PIPELINE_CACHE_DIR=off")); got != (BootCaches{}) {
		t.Fatal(got)
	}
}
