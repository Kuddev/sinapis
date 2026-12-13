package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/workflow"
)

func TestReadOnlyStatusAndSigningHistory(t *testing.T) {
	t.Setenv("SINAPIS_AUTO_COMPACT", "1")
	t.Setenv("SINAPIS_IPA_FALLBACK_SIGNER", "/private-signer")
	s := New(t.TempDir())
	const endpoint = "http://127.0.0.1:5001"
	s.Runtime = &fakeRuntime{snapshot: uiapi.Snapshot{Devices: []uiapi.Device{
		{ID: "one", Engine: uiapi.NativeIOSEngine, Endpoint: endpoint},
		{ID: "two", Engine: "vphone-linux", Endpoint: endpoint},
	}}}
	load := func() uiapi.Snapshot {
		t.Helper()
		snap, err := s.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	start := load()
	if !start.AutoCompact || !start.IPASigningFallbackConfigured || !start.Devices[0].AutoCompact || start.Devices[1].AutoCompact {
		t.Fatal(start)
	}
	if s.installVMID("one", endpoint) != "one" || s.installVMID("one", "other") != "" || s.installVMID("private.ipa", endpoint) != "" {
		t.Fatal("ambiguous or mismatched endpoint")
	}
	result := workflow.Result{
		App: ipa.Info{BundleID: "org.example.app", File: "/private.ipa"}, Installed: true,
		Prepared: &ipa.Prepared{Output: "/private-output", AdHocSigned: true, Entitlements: []ipa.EntitlementChange{
			{Executable: "Payload/Test.app/Test", Arch: "arm64", Removed: []string{"get-task-allow"}},
			{Executable: "Payload/Test.app/Test", Arch: "arm64e", Removed: []string{"com.apple.private.example"}},
		}},
	}
	if a := s.recordSigningFallback("one", result, nil); a != nil {
		t.Fatal("ordinary install reported a fallback", a)
	}
	result.FallbackReason = "InvalidEntitlements"
	a := s.recordSigningFallback("one", result, errors.New("private guest launch error"))
	if a.Outcome != "failed" || !a.AdHocSigned || !a.Installed || a.Launched || a.FrontmostVerified || a.RemovedEntitlementCount != 2 || a.Truncated {
		t.Fatal(a)
	}
	a.EntitlementChanges[0].Removed[0] = "mutated"
	result.Prepared.Entitlements[1].Removed[0] = "mutated"
	snap := load()
	if len(snap.RecentIPASigningFallbacks) != 1 || snap.Devices[1].LastIPASigningFallback != nil {
		t.Fatal(snap)
	}
	snap.Devices[0].LastIPASigningFallback.EntitlementChanges[0].Removed[0] = "mutated"
	snap.RecentIPASigningFallbacks[0].EntitlementChanges[1].Removed[0] = "mutated"
	start.Settings.Trim = true
	t.Setenv("SINAPIS_AUTO_COMPACT", "true")
	t.Setenv("SINAPIS_IPA_FALLBACK_SIGNER", "")
	saved, err := s.Run(t.Context(), uiapi.Request{Action: "settings", Settings: &start.Settings}, nil)
	if err != nil || saved.Snapshot.AutoCompact || saved.Snapshot.Devices[0].AutoCompact || saved.Snapshot.IPASigningFallbackConfigured {
		t.Fatal(saved, err)
	}
	for _, got := range []*uiapi.IPASigningFallback{saved.Snapshot.Devices[0].LastIPASigningFallback, load().RecentIPASigningFallbacks[0]} {
		data, err := json.Marshal(got)
		if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), "private.ipa") || strings.Contains(string(data), "guest launch") {
			t.Fatal(string(data), err)
		}
		changes := got.EntitlementChanges
		if len(changes) != 2 || changes[0].Removed[0] != "get-task-allow" || changes[1].Arch != "arm64e" || changes[1].Removed[0] != "com.apple.private.example" {
			t.Fatal(changes)
		}
	}
}

func TestSigningHistoryLimits(t *testing.T) {
	s := New(t.TempDir())
	for i := 0; i <= maxSigningFallbacks; i++ {
		s.recordSigningFallback("", workflow.Result{App: ipa.Info{BundleID: fmt.Sprint(i)}, FallbackReason: "unsigned"}, context.Canceled)
	}
	r := workflow.Result{FallbackReason: "InvalidSignature", Prepared: &ipa.Prepared{Entitlements: []ipa.EntitlementChange{
		{Executable: "first", Arch: "arm64", Removed: []string{"get-task-allow", strings.Repeat("x", maxEntitlementBytes)}},
		{Executable: "last", Arch: "arm64e", Removed: []string{"task_for_pid-allow"}},
	}}}
	a := s.recordSigningFallback("", r, nil)
	if !a.Truncated || a.RemovedEntitlementCount != 3 || len(a.EntitlementChanges) != 1 || len(a.EntitlementChanges[0].Removed) != 1 {
		t.Fatal(a)
	}
	snap, err := s.Load(t.Context())
	h := snap.RecentIPASigningFallbacks
	if err != nil || len(h) != maxSigningFallbacks || !h[0].Truncated || h[1].BundleID != fmt.Sprint(maxSigningFallbacks) || h[1].Outcome != "cancelled" {
		t.Fatal(h, err)
	}
}
