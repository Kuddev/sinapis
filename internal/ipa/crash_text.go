package ipa

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
)

var (
	ipsMigration = regexp.MustCompile(`(?i)\bdatamigrator plugin (?:SpringBoard|MobileMailMigrator)\.migrator hang\b`)
	ipsProcess   = regexp.MustCompile(`(?i)^(?:process|command|task):\s*([^\[]+?)(?:\s*\[(\d+)\])?$`)
	ipsThread    = regexp.MustCompile(`(?i)^thread\s+([a-f0-9x]+)\b(?:\s+(?:name:|dispatch queue:))?\s*(.*)$`)
	ipsTime      = regexp.MustCompile(`(?i)^cpu (?:time|usage):\s*([0-9.]+)\s*(ms|s|seconds?)\b`)
)

func (r *CrashDiagnosis) parseText(data []byte) {
	var proc, thread CPUEntry
	var evidence []string
	for raw := range bytes.Lines(data) {
		if len(raw) > 64<<10 {
			continue
		}
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		switch strings.ToLower(key) {
		case "exception type":
			r.Exception = ipsShort(value)
		case "identifier", "bundle identifier":
			if r.BundleID == "" {
				r.BundleID = ipsShort(value)
			}
		case "termination reason", "termination description", "exception codes", "reason", "library not loaded", "panic string", "panicstring", "userspace panic", "dyld error message", "exception reason":
			if len(evidence) < 12 {
				evidence = append(evidence, ipsShort(line))
			}
		case "thread":
			thread = CPUEntry{Process: proc.Process, PID: proc.PID, TID: ipsShort(value)}
		case "process", "command", "task":
			if m := ipsProcess.FindStringSubmatch(line); m != nil {
				proc = CPUEntry{Process: ipsShort(m[1]), PID: m[2]}
				thread = CPUEntry{}
				if r.Process == "" {
					r.Process = proc.Process
				}
			}
		default:
			if m := ipsThread.FindStringSubmatch(line); m != nil {
				thread = CPUEntry{Process: proc.Process, PID: proc.PID, TID: m[1], Thread: ipsShort(m[2])}
			} else if m := ipsTime.FindStringSubmatch(line); m != nil {
				n, _ := strconv.ParseFloat(m[1], 64)
				if strings.EqualFold(m[2], "ms") {
					n /= 1000
				}
				if thread.TID != "" {
					thread.Seconds = n
					r.TopThreads = topCPU(r.TopThreads, thread)
				} else if proc.Process != "" {
					proc.Seconds = n
					r.TopProcesses = topCPU(r.TopProcesses, proc)
				}
			} else if len(evidence) < 12 && ipsMigration.MatchString(line) {
				evidence = append(evidence, ipsShort(line))
			}
		}
	}
	r.Termination = ipsShort(strings.Join(evidence, " "))
}
