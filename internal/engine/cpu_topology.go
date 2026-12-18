package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"runtime"
	"strings"
)

const (
	winRelationProcessorCore uint32 = 0

	// SYSTEM_LOGICAL_PROCESSOR_INFORMATION_EX header (8 bytes) +
	// PROCESSOR_RELATIONSHIP fixed fields before GroupMask (24 bytes).
	winProcCoreHeaderSize = 32
	winGroupAffinitySize  = 16
)

// ProcessorGroupMask is one Win32 GROUP_AFFINITY entry decoded from
// SYSTEM_LOGICAL_PROCESSOR_INFORMATION_EX.
type ProcessorGroupMask struct {
	Group uint16
	Mask  uint64
}

// ProcessorCoreEntry represents one physical processor core reported by
// GetLogicalProcessorInformationEx(RelationProcessorCore).
type ProcessorCoreEntry struct {
	Flags           byte
	EfficiencyClass byte
	Groups          []ProcessorGroupMask
}

// HostCPUTopology captures host physical core and hybrid P-core counts parsed
// from GetLogicalProcessorInformationEx(RelationProcessorCore).
type HostCPUTopology struct {
	Valid            bool
	PhysicalCores    int
	LogicalCPUs      int
	IsHybrid         bool
	MinEfficiency    byte
	MaxEfficiency    byte
	PCores           int
	PLogicalCPUs     int
	ECores           int
	ELogicalCPUs     int
	GroupCount       int
	MultiGroup       bool
	Group0AllMask    uint64
	Group0PCoreMask  uint64
	Group0CoreMasks  []uint64
	Group0PCoreMasks []uint64
	Cores            []ProcessorCoreEntry
}

// EncodeWindowsProcessorCoreInfoEx serializes ProcessorCoreEntry slices into
// the exact Win64 SYSTEM_LOGICAL_PROCESSOR_INFORMATION_EX byte format so tests
// can exercise the binary parser deterministically on any host.
func EncodeWindowsProcessorCoreInfoEx(entries []ProcessorCoreEntry) []byte {
	var out []byte
	for _, entry := range entries {
		recSize := winProcCoreHeaderSize + len(entry.Groups)*winGroupAffinitySize
		rec := make([]byte, recSize)
		binary.LittleEndian.PutUint32(rec[0:4], winRelationProcessorCore)
		binary.LittleEndian.PutUint32(rec[4:8], uint32(recSize))
		rec[8] = entry.Flags
		rec[9] = entry.EfficiencyClass
		binary.LittleEndian.PutUint16(rec[30:32], uint16(len(entry.Groups)))
		for i, g := range entry.Groups {
			base := winProcCoreHeaderSize + i*winGroupAffinitySize
			binary.LittleEndian.PutUint64(rec[base:base+8], g.Mask)
			binary.LittleEndian.PutUint16(rec[base+8:base+10], g.Group)
		}
		out = append(out, rec...)
	}
	return out
}

// ParseWindowsProcessorCoreInfoEx parses the raw buffer returned by Win64
// GetLogicalProcessorInformationEx(RelationProcessorCore).
//
// Hybrid topologies (e.g. Intel 8P+16E, 6P+8E, 4P+8E+4LPE) report at least two
// distinct EfficiencyClass values; the highest EfficiencyClass identifies P-cores.
func ParseWindowsProcessorCoreInfoEx(buf []byte) (HostCPUTopology, error) {
	if len(buf) == 0 {
		return HostCPUTopology{}, errors.New("empty processor core information buffer")
	}

	var (
		entries       []ProcessorCoreEntry
		groupSeenMask = map[uint16]uint64{}
		minEff        byte
		maxEff        byte
		haveCore      bool
	)

	for offset := 0; offset < len(buf); {
		if offset+8 > len(buf) {
			return HostCPUTopology{}, fmt.Errorf("truncated processor info header at offset %d", offset)
		}
		rel := binary.LittleEndian.Uint32(buf[offset : offset+4])
		size := binary.LittleEndian.Uint32(buf[offset+4 : offset+8])
		if size < 8 || uint64(size) > uint64(len(buf)-offset) {
			return HostCPUTopology{}, fmt.Errorf("invalid processor info record size %d at offset %d", size, offset)
		}
		rec := buf[offset : offset+int(size)]
		offset += int(size)

		if rel != winRelationProcessorCore {
			continue
		}
		if len(rec) < winProcCoreHeaderSize {
			return HostCPUTopology{}, fmt.Errorf("truncated RelationProcessorCore record size %d", len(rec))
		}
		flags := rec[8]
		eff := rec[9]
		groupCount := int(binary.LittleEndian.Uint16(rec[30:32]))
		if groupCount == 0 || winProcCoreHeaderSize+groupCount*winGroupAffinitySize > len(rec) {
			return HostCPUTopology{}, fmt.Errorf("invalid processor core GroupCount %d for record size %d", groupCount, len(rec))
		}

		groups := make([]ProcessorGroupMask, 0, groupCount)
		coreLPs := 0
		for i := 0; i < groupCount; i++ {
			base := winProcCoreHeaderSize + i*winGroupAffinitySize
			mask := binary.LittleEndian.Uint64(rec[base : base+8])
			group := binary.LittleEndian.Uint16(rec[base+8 : base+10])
			if mask == 0 {
				continue
			}
			if groupSeenMask[group]&mask != 0 {
				return HostCPUTopology{}, fmt.Errorf("overlapping logical processor mask 0x%x in group %d", mask, group)
			}
			groupSeenMask[group] |= mask
			coreLPs += bits.OnesCount64(mask)
			groups = append(groups, ProcessorGroupMask{Group: group, Mask: mask})
		}
		if coreLPs == 0 {
			return HostCPUTopology{}, errors.New("processor core entry has empty affinity mask")
		}

		if !haveCore {
			minEff, maxEff = eff, eff
			haveCore = true
		} else {
			if eff < minEff {
				minEff = eff
			}
			if eff > maxEff {
				maxEff = eff
			}
		}
		entries = append(entries, ProcessorCoreEntry{
			Flags:           flags,
			EfficiencyClass: eff,
			Groups:          groups,
		})
	}

	if !haveCore {
		return HostCPUTopology{}, errors.New("no RelationProcessorCore entries found")
	}

	topo := HostCPUTopology{
		Valid:         true,
		PhysicalCores: len(entries),
		IsHybrid:      minEff < maxEff,
		MinEfficiency: minEff,
		MaxEfficiency: maxEff,
		GroupCount:    len(groupSeenMask),
		Cores:         entries,
	}
	for g := range groupSeenMask {
		if g != 0 {
			topo.MultiGroup = true
			break
		}
	}
	if topo.GroupCount > 1 {
		topo.MultiGroup = true
	}

	for _, entry := range entries {
		var (
			coreLPs    int
			group0Mask uint64
		)
		for _, g := range entry.Groups {
			coreLPs += bits.OnesCount64(g.Mask)
			if g.Group == 0 {
				group0Mask |= g.Mask
			}
		}
		topo.LogicalCPUs += coreLPs
		if group0Mask != 0 {
			topo.Group0AllMask |= group0Mask
			topo.Group0CoreMasks = append(topo.Group0CoreMasks, group0Mask)
		}
		if !topo.IsHybrid || entry.EfficiencyClass == maxEff {
			topo.PCores++
			topo.PLogicalCPUs += coreLPs
			if group0Mask != 0 {
				topo.Group0PCoreMask |= group0Mask
				topo.Group0PCoreMasks = append(topo.Group0PCoreMasks, group0Mask)
			}
		} else {
			topo.ECores++
			topo.ELogicalCPUs += coreLPs
		}
	}
	return topo, nil
}

// HostCPUTopologySnapshot probes the current host CPU core topology.
// On non-Windows hosts or if probing fails, Valid is false.
func HostCPUTopologySnapshot() HostCPUTopology {
	return probeHostCPUTopology()
}

func isTruthyEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func defaultCPUsAllowSMT(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	if raw := strings.TrimSpace(getenv("SINAPIS_SMP_ALLOW_SMT")); raw != "" {
		return isTruthyEnv(raw)
	}
	return strings.TrimSpace(getenv("VPHONE_SMP_CORES")) == "0"
}

// recommendedTranslationThreadsForTopology caps automatic vCPU selection to
// physical P-cores on hybrid hosts or physical cores on symmetric hosts
// (clamped within [2, 8]) so TCG vCPU threads do not contend on SMT siblings
// and stall iOS spinlocks. Explicit overrides (VPHONE_SMP_CORES=0 or
// SINAPIS_SMP_ALLOW_SMT=1) disable the physical-core clamp.
func recommendedTranslationThreadsForTopology(hostLogical int, topo HostCPUTopology, getenv func(string) string) int {
	base := RecommendedTranslationThreads(hostLogical)
	if !topo.Valid || defaultCPUsAllowSMT(getenv) {
		return base
	}
	capCores := topo.PhysicalCores
	if topo.IsHybrid {
		capCores = topo.PCores
	}
	if capCores <= 0 {
		return base
	}
	capCores = min(8, max(2, capCores))
	return min(base, capCores)
}

// RecommendedHostTranslationThreads returns the automatic translation thread
// count for the current host after applying physical/P-core clamping.
func RecommendedHostTranslationThreads() int {
	return recommendedTranslationThreadsForTopology(runtime.NumCPU(), probeHostCPUTopology(), os.Getenv)
}
