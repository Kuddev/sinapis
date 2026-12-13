package service

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/internal/workflow"
)

const (
	maxSigningFallbacks = 16
	maxEntitlementBytes = 16 << 10
)

// Called under s.mu for every published snapshot, including settings saves.
// Always use daemon policy and history, independent of client preferences.
func (s *Service) applyStatus(snapshot *uiapi.Snapshot) {
	snapshot.AutoCompact = os.Getenv("SINAPIS_AUTO_COMPACT") == "1"
	snapshot.IPASigningFallbackConfigured = os.Getenv("SINAPIS_IPA_FALLBACK_SIGNER") != ""
	snapshot.RecentIPASigningFallbacks = cloneFallbacks(s.last.RecentIPASigningFallbacks)
	snapshot.Devices = slices.Clone(snapshot.Devices)
	for i := range snapshot.Devices {
		d := &snapshot.Devices[i]
		spec := vm.Spec{Engine: d.Engine, System: d.System}
		d.AutoCompact = snapshot.AutoCompact && spec.NativeGuestID() != ""
		d.LastIPASigningFallback = nil
		for _, a := range snapshot.RecentIPASigningFallbacks {
			if a.VMID != "" && a.VMID == d.ID {
				d.LastIPASigningFallback = a.Clone()
				break
			}
		}
	}
}

func cloneFallbacks(history []*uiapi.IPASigningFallback) []*uiapi.IPASigningFallback {
	r := slices.Clone(history)
	for i, a := range r {
		r[i] = a.Clone()
	}
	return r
}

// A CLI install may pass a file name as ID. Attribute an attempt only to a
// known device on the selected endpoint. Shared endpoints need an explicit ID.
func (s *Service) installVMID(id, endpoint string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var match string
	count := 0
	for _, d := range s.last.Devices {
		if d.Endpoint != endpoint || endpoint == "" {
			continue
		}
		if d.ID == id {
			return id
		}
		match = d.ID
		count++
	}
	if count == 1 {
		return match
	}
	return ""
}

func (s *Service) recordSigningFallback(vmID string, result workflow.Result, err error) *uiapi.IPASigningFallback {
	if result.FallbackReason == "" {
		return nil
	}
	a := &uiapi.IPASigningFallback{
		VMID: vmID, BundleID: result.App.BundleID, Reason: result.FallbackReason,
		Installed: result.Installed, Launched: result.Launched, FrontmostVerified: result.FrontmostVerified,
		Outcome: "completed",
	}
	if errors.Is(err, context.Canceled) {
		a.Outcome = "cancelled"
	} else if err != nil {
		a.Outcome = "failed"
	}
	if prepared := result.Prepared; prepared != nil {
		a.AdHocSigned = prepared.AdHocSigned
		// Bound the retained names across all slices of an untrusted archive.
		remaining := maxEntitlementBytes
		for _, change := range prepared.Entitlements {
			a.RemovedEntitlementCount += uint32(len(change.Removed))
			if a.Truncated {
				continue
			}
			remaining -= len(change.Executable) + len(change.Arch)
			n := 0
			for _, key := range change.Removed {
				remaining -= len(key)
				if remaining < 0 {
					a.Truncated = true
					break
				}
				n++
			}
			if n > 0 {
				a.EntitlementChanges = append(a.EntitlementChanges, uiapi.EntitlementChange{
					Executable: change.Executable, Arch: change.Arch, Removed: slices.Clone(change.Removed[:n]),
				})
			}
		}
	}
	s.mu.Lock()
	a.Time = time.Now().UTC()
	history := s.last.RecentIPASigningFallbacks
	s.last.RecentIPASigningFallbacks = append([]*uiapi.IPASigningFallback{a}, history[:min(len(history), maxSigningFallbacks-1)]...)
	s.mu.Unlock()
	return a.Clone()
}
