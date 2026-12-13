package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestMigrationTiming(t *testing.T) {
	work := t.TempDir()
	w := daemon.BootWatch{Started: time.Now().Add(-time.Minute), Record: vm.Record{Spec: vm.Spec{ID: "vm"}}}
	var detail string
	progress := func(s string, _, _ int64) { detail = s }
	boot := traceMigration(work, 1, w, progress)
	boot.ready()
	boot.finish(false, nil)

	setup := traceMigration(work, 1, w, progress)
	setup.ready()
	setup.beginWait()
	setup.checked(errors.New("busy"), false)
	setup.checked(nil, false)
	setup.checkpoint(time.Now().Add(11*time.Minute), "")
	var r migrationReport
	if err := readJSON(setup.path, &r); err != nil || r.ReadyMS == nil || *r.ReadyMS != *boot.report.ReadyMS ||
		r.MigrationWaitMS < 660_000 || r.Outcome != "migrating" || r.StatusChecks != 2 || r.StatusErrors != 1 ||
		!strings.Contains(detail, "MTLCompilerService") || !strings.Contains(detail, "iconservicesagent") {
		t.Fatal(r, detail, err)
	}
	resume := traceMigration(work, 1, w, progress)
	if resume.report.WaitStartedMS == nil || *resume.report.WaitStartedMS != *setup.report.WaitStartedMS || resume.report.StatusErrors != 1 {
		t.Fatal(resume.report)
	}
	resume.finish(false, context.Canceled)
	if err := readJSON(resume.path, &r); err != nil || r.Outcome != "cancelled" {
		t.Fatal(r, err)
	}
	w.Started = time.Now()
	if fresh := traceMigration(work, 1, w, progress); fresh.report.ReadyMS != nil || fresh.report.StatusChecks != 0 {
		t.Fatal("inherited observations from old engine")
	}
}

func TestMigrationLogMentions(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "engine")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var scan migrationScan
	for _, chunk := range []string{strings.Repeat(" ", 32<<10-8) + "MTLCompilerService MTLComp", "ilerService iconservices", "agent backboardd", " backboardd"} {
		if _, err := f.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if data, err := scan.read(t.Context(), f, st.Size()); err != nil || data != nil {
			t.Fatal(err)
		}
	}
	if scan.mentions["MTLCompilerService"] != 2 || scan.mentions["iconservicesagent"] != 1 || scan.mentions["backboardd"] != 2 {
		t.Fatal(scan.mentions)
	}
}

func TestMigrationReportingDoesNotGateReadiness(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(migrationPath(work, 1), 0700); err != nil {
		t.Fatal(err)
	}
	c := &bootControllerFixture{record: vm.Record{Spec: vm.Spec{ID: "vm"}, State: "stopped"}, ready: true}
	warnings := 0
	progress := func(s string, _, _ int64) {
		if strings.Contains(s, "无法保存") {
			warnings++
		}
	}
	err := (Driver{Controller: c}).watchFirstBoot(t.Context(), c.record, work, progress, func(context.Context, vm.Record, *migrationTrace) error { return nil })
	if err != nil || c.starts != 1 || warnings != 1 {
		t.Fatal(err, c.starts, warnings)
	}
	if files, err := filepath.Glob(filepath.Join(work, ".preparation-*")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
