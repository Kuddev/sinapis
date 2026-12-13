package service

import (
	"context"
	"reflect"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestEnvironmentReportSurvivesLibraryReloadAndRefresh(t *testing.T) {
	s := New(t.TempDir())
	r := &fakeRuntime{snapshot: uiapi.Snapshot{Devices: []uiapi.Device{{ID: "first"}}}}
	s.Runtime = r
	report, err := s.Run(context.Background(), uiapi.Request{Action: "doctor"}, nil)
	if err != nil || report.Snapshot == nil || !report.Snapshot.Environment.Checked {
		t.Fatalf("doctor: %v, %+v", err, report)
	}
	want := report.Snapshot.Environment
	if want.CheckedAt.IsZero() || want.Elapsed <= 0 || len(want.Engines) != 1 || want.Engines[0] != uiapi.NativeIOSEngine {
		t.Fatal("missing measured native report metadata", want)
	}
	for range 3 {
		r.snapshot.Devices[0].ID = "updated"
		snapshot, err := s.Load(context.Background())
		if err != nil || !reflect.DeepEqual(snapshot.Environment, want) || snapshot.Devices[0].ID != "updated" {
			t.Fatalf("reload discarded report or device update: %+v, %v", snapshot, err)
		}
		var updates []uiapi.Event
		_, err = s.Run(context.Background(), uiapi.Request{Action: "refresh"}, func(e uiapi.Event) { updates = append(updates, e) })
		if err != nil || len(updates) != 1 || !reflect.DeepEqual(updates[0].Snapshot.Environment, want) {
			t.Fatalf("refresh discarded report: %+v, %v", updates, err)
		}
		updates[0].Snapshot.Environment.Checks[0].Detail = "consumer mutation"
		updates[0].Snapshot.Environment.Engines[0] = "consumer mutation"
		for i := range updates[0].Snapshot.Environment.Checks {
			check := &updates[0].Snapshot.Environment.Checks[i]
			if check.Repair != nil && len(check.Repair.Steps) > 0 {
				check.Repair.Steps[0] = "consumer mutation"
			}
		}
	}
}

func TestNewEnvironmentReportReplacesPriorChecks(t *testing.T) {
	s := New(t.TempDir())
	s.remember(uiapi.Snapshot{Environment: uiapi.Environment{OS: "windows", Arch: "amd64", Checked: true, Checks: []uiapi.Check{{ID: "old"}}}})
	newReport := uiapi.Environment{OS: "windows", Arch: "amd64", Checked: true, Checks: []uiapi.Check{{ID: "new"}}}
	updated := s.remember(uiapi.Snapshot{Environment: newReport})
	if !reflect.DeepEqual(updated.Environment, newReport) {
		t.Fatal("new detection did not replace previous report")
	}
	otherHost := s.remember(uiapi.Snapshot{Environment: uiapi.Environment{OS: "linux", Arch: "amd64"}})
	if otherHost.Environment.Checked || len(otherHost.Environment.Checks) != 0 {
		t.Fatal("report from a different host was reused")
	}
}

type doctorInventory struct {
	fakeRuntime
	loads int
}

func (r *doctorInventory) Load(ctx context.Context) (uiapi.Snapshot, error) {
	r.loads++
	return r.fakeRuntime.Load(ctx)
}

func TestStartupDoctorSkipsInventoryAndKeepsRevision(t *testing.T) {
	s := New(t.TempDir())
	r := &doctorInventory{}
	r.snapshot.Devices = []uiapi.Device{{ID: "existing"}}
	s.Runtime = r
	first, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Run(t.Context(), uiapi.Request{Action: "doctor", Name: uiapi.DoctorEnvironmentOnly}, nil)
	if err != nil || e.Snapshot == nil || !e.Snapshot.Environment.Checked || e.Snapshot.Settings.DataDir != first.Settings.DataDir {
		t.Fatal(err, e)
	}
	if r.loads != 1 || len(e.Snapshot.Devices) != 0 || s.last.Revision != first.Revision || s.last.Devices[0].ID != "existing" {
		t.Fatal("startup report replaced or reloaded the inventory")
	}
	full, err := s.Run(t.Context(), uiapi.Request{Action: "doctor"}, nil)
	if err != nil || r.loads != 2 || len(full.Snapshot.Devices) != 1 || len(full.ResultJSON) == 0 {
		t.Fatal("manual doctor lost full inventory", err, full)
	}
}
