package apiv1

import (
	"reflect"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestReadOnlyStatusRoundTrip(t *testing.T) {
	a := &uiapi.IPASigningFallback{
		Time: time.Now().UTC(), VMID: "machine", BundleID: "org.example", Reason: "InvalidEntitlements",
		Outcome: "completed", AdHocSigned: true, Installed: true, Launched: true, FrontmostVerified: true,
		EntitlementChanges:      []uiapi.EntitlementChange{{Executable: "Payload/App.app/App", Arch: "arm64e", Removed: []string{"get-task-allow"}}},
		RemovedEntitlementCount: 2, Truncated: true,
	}
	b := vm.MemoryBudget{GuestGiB: 2, TCGTBSizeMiB: 256, QCOW2L2CacheMiB: 8, F7TextureSlots: 2}
	ev := uiapi.Event{IPASigningFallback: a, Snapshot: &uiapi.Snapshot{
		AutoCompact: true, IPASigningFallbackConfigured: true, RecentIPASigningFallbacks: []*uiapi.IPASigningFallback{a},
		Devices: []uiapi.Device{{ID: a.VMID, AutoCompact: true, MemoryBudget: b, LastIPASigningFallback: a}, {}},
	}}
	data, err := proto.Marshal(update(ev))
	if err != nil {
		t.Fatal(err)
	}
	var wire pb.Update
	if err := proto.Unmarshal(data, &wire); err != nil || wire.Snapshot.Vms[1].MemoryBudget != nil {
		t.Fatal(&wire, err)
	}
	got := updateUI(&wire)
	s := got.Snapshot
	d := s.Devices[0]
	if !s.AutoCompact || !s.IPASigningFallbackConfigured || !d.AutoCompact || d.MemoryBudget != b || len(s.RecentIPASigningFallbacks) != 1 {
		t.Fatal(s)
	}
	for _, v := range []*uiapi.IPASigningFallback{got.IPASigningFallback, d.LastIPASigningFallback, s.RecentIPASigningFallbacks[0]} {
		if !reflect.DeepEqual(a, v) {
			t.Fatal(a, v)
		}
	}
	for _, field := range []string{"auto_compact", "ipa_signing_fallback_configured", "memory_budget", "ipa_signing_fallback", "recent_ipa_signing_fallbacks"} {
		for _, msg := range []proto.Message{&pb.Operation{}, &pb.Preferences{}, &pb.Resources{}} {
			if protojson.Unmarshal([]byte(`{"`+field+`":null}`), msg) == nil {
				t.Fatalf("%T accepts read-only field %s", msg, field)
			}
		}
	}
}
