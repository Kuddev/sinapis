package apiv1

import (
	"slices"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func memoryBudget(b vm.MemoryBudget) *pb.MemoryBudget {
	if b == (vm.MemoryBudget{}) {
		return nil
	}
	return &pb.MemoryBudget{
		GuestGib: b.GuestGiB, TcgTbSizeMib: b.TCGTBSizeMiB,
		Qcow2L2CacheMib: b.QCOW2L2CacheMiB, F7TextureSlots: b.F7TextureSlots,
	}
}

func memoryBudgetUI(b *pb.MemoryBudget) vm.MemoryBudget {
	return vm.MemoryBudget{
		GuestGiB: b.GetGuestGib(), TCGTBSizeMiB: b.GetTcgTbSizeMib(),
		QCOW2L2CacheMiB: b.GetQcow2L2CacheMib(), F7TextureSlots: b.GetF7TextureSlots(),
	}
}

func signingFallback(a *uiapi.IPASigningFallback) *pb.IPASigningFallback {
	if a == nil {
		return nil
	}
	r := &pb.IPASigningFallback{
		TimeUnixNs: nanos(a.Time), VmId: a.VMID, BundleId: a.BundleID, Reason: a.Reason,
		Outcome: a.Outcome, AdHocSigned: a.AdHocSigned, Installed: a.Installed,
		Launched: a.Launched, FrontmostVerified: a.FrontmostVerified,
		RemovedEntitlementCount: a.RemovedEntitlementCount, Truncated: a.Truncated,
	}
	for _, c := range a.EntitlementChanges {
		r.EntitlementChanges = append(r.EntitlementChanges, &pb.EntitlementChange{
			Executable: c.Executable, Arch: c.Arch, Removed: slices.Clone(c.Removed),
		})
	}
	return r
}

func signingFallbackUI(a *pb.IPASigningFallback) *uiapi.IPASigningFallback {
	if a == nil {
		return nil
	}
	r := &uiapi.IPASigningFallback{
		Time: instant(a.TimeUnixNs), VMID: a.VmId, BundleID: a.BundleId, Reason: a.Reason,
		Outcome: a.Outcome, AdHocSigned: a.AdHocSigned, Installed: a.Installed,
		Launched: a.Launched, FrontmostVerified: a.FrontmostVerified,
		RemovedEntitlementCount: a.RemovedEntitlementCount, Truncated: a.Truncated,
	}
	for _, c := range a.EntitlementChanges {
		r.EntitlementChanges = append(r.EntitlementChanges, uiapi.EntitlementChange{
			Executable: c.GetExecutable(), Arch: c.GetArch(), Removed: slices.Clone(c.GetRemoved()),
		})
	}
	return r
}
