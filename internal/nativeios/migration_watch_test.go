package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

const panicLine = "userspace panic: datamigrator plugin SpringBoard.migrator hang"

type watchedBoot struct {
	bootControllerFixture
	stops   int
	stopErr error
}

func (c *watchedBoot) FirstBoot(ctx context.Context, id string, start bool) (daemon.BootWatch, error) {
	if start {
		if _, err := c.Action(ctx, "start", id); err != nil {
			return daemon.BootWatch{}, err
		}
	}
	info, err := os.Stat(c.record.Log)
	return daemon.BootWatch{Record: c.record, LogStart: info, Ready: func(ctx context.Context) (vm.Record, error) { return c.WaitReady(ctx, id) }, Stop: func(context.Context, string) error { c.stops++; return c.stopErr }}, err
}

func TestMigrationRetries(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		failures, starts, stops int
		cause                   string
	}{
		{"recovers", 2, 3, 2, ""}, {"exhausted", 3, 3, 3, "2 次自动重试"}, {"stop fails", 1, 1, 1, "shutdown refused"}, {"other panic", 0, 1, 0, "unrelated failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log, err := os.Create(filepath.Join(dir, "engine.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			log.WriteString("history " + panicLine + "\n")
			c := &watchedBoot{}
			c.record = vm.Record{Spec: vm.Spec{ID: "vm"}, State: "stopped", Log: log.Name()}
			c.ready = true
			if tc.name == "stop fails" {
				c.stopErr = errors.New("shutdown refused")
			}
			d := Driver{Controller: c}
			run := func() error {
				return d.watchFirstBoot(t.Context(), c.record, dir, func(string, int64, int64) {}, func(ctx context.Context, ready vm.Record, trace *migrationTrace) error {
					if tc.failures == 0 {
						log.WriteString(panicLine + "over\nuserspace panic: datamigrator plugin Other.migrator hang\n")
						return errors.New("unrelated failure")
					}
					if c.starts <= tc.failures {
						line := panicLine
						if c.starts > 1 {
							line = strings.Replace(line, "SpringBoard.migrator", "MobileMailMigrator.migrator", 1)
						}
						if _, err := log.WriteString(strings.Repeat(" ", (5<<15)-44) + line + "\n"); err != nil {
							return err
						}
						return errors.New("lost guest during setup.status")
					}
					return nil
				})
			}
			err = run()
			if (err == nil) != (tc.cause == "") || err != nil && !strings.Contains(err.Error(), tc.cause) || c.starts != tc.starts || c.stops != tc.stops {
				t.Fatalf("%v starts=%d stops=%d", err, c.starts, c.stops)
			}
			if tc.stops > 0 {
				path := filepath.Join(dir, "migration-panic-1.log")
				data, err := os.ReadFile(path)
				if err != nil || len(data) > panicContext || !migrationHang.Match(data) || strings.Contains(string(data), "history") {
					t.Fatal("bad archive", err)
				}
				if archivePanic(path, []byte("overwrite")) == nil {
					t.Fatal("overwrote panic")
				}
			}
			if tc.stops >= 2 {
				var report migrationReport
				if err := readJSON(migrationPath(dir, 2), &report); err != nil || report.WatchdogPlugin != "MobileMailMigrator.migrator" || report.Outcome != "watchdog_panic" {
					t.Fatal(report, err)
				}
			}
			if tc.name == "exhausted" && !strings.Contains(err.Error(), "MobileMailMigrator.migrator") {
				t.Fatal(err)
			}
			if tc.name == "exhausted" && (run() == nil || c.starts != 3) {
				t.Fatal("restart reset budget")
			}
		})
	}
}

func TestMigrationCancelsWait(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "engine")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	done := make(chan struct{})
	w := daemon.BootWatch{Record: vm.Record{Log: f.Name()}, LogStart: info, Done: done, Stop: func(context.Context, string) error { return nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trace := traceMigration(t.TempDir(), 1, w, func(string, int64, int64) {})
	_, err = monitorMigration(ctx, w, trace, func(ctx context.Context) error { cancel(); <-ctx.Done(); return ctx.Err() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, err := monitorMigration(t.Context(), w, trace, func(ctx context.Context) error {
		f.WriteString(panicLine + "\n")
		close(done)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil || !migrationHang.Match(data) {
		t.Fatal(err)
	}
}
