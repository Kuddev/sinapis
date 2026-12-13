package uiapi

import (
	"slices"
	"time"
)

// IPASigningFallback is present only for an attempted private rebuild.
// The outcome concerns the full operation. Installation may have succeeded
// even if a requested launch subsequently failed.
type IPASigningFallback struct {
	Time                    time.Time           `json:"time"`
	VMID                    string              `json:"vm_id,omitempty"`
	BundleID                string              `json:"bundle_id"`
	Reason                  string              `json:"reason"`
	Outcome                 string              `json:"outcome"`
	AdHocSigned             bool                `json:"ad_hoc_signed"`
	Installed               bool                `json:"installed"`
	Launched                bool                `json:"launched"`
	FrontmostVerified       bool                `json:"frontmost_verified"`
	EntitlementChanges      []EntitlementChange `json:"entitlement_changes"`
	RemovedEntitlementCount uint32              `json:"removed_entitlement_count"`
	Truncated               bool                `json:"truncated"`
}

type EntitlementChange struct {
	Executable string   `json:"executable"`
	Arch       string   `json:"arch"`
	Removed    []string `json:"removed"`
}

func (a *IPASigningFallback) Clone() *IPASigningFallback {
	if a == nil {
		return nil
	}
	r := *a
	r.EntitlementChanges = slices.Clone(a.EntitlementChanges)
	for i, change := range r.EntitlementChanges {
		r.EntitlementChanges[i].Removed = slices.Clone(change.Removed)
	}
	return &r
}
