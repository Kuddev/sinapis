package ipa

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxIPSBytes bounds local reports. Guest RPC applies its own envelope limit.
const MaxIPSBytes = 16 << 20

type CrashDiagnosis struct {
	Format         string     `json:"format"`
	BugType        string     `json:"bug_type,omitempty"`
	Process        string     `json:"process,omitempty"`
	BundleID       string     `json:"bundle_id,omitempty"`
	Exception      string     `json:"exception,omitempty"`
	Termination    string     `json:"termination,omitempty"`
	Cause          string     `json:"cause"`
	MissingLibrary string     `json:"missing_library,omitempty"`
	TopProcesses   []CPUEntry `json:"top_processes,omitempty"`
	TopThreads     []CPUEntry `json:"top_threads,omitempty"`
	Advice         string     `json:"advice"`
	Truncated      bool       `json:"truncated,omitempty"`
}

type CPUEntry struct {
	Process string  `json:"process,omitempty"`
	PID     string  `json:"pid,omitempty"`
	Thread  string  `json:"thread,omitempty"`
	TID     string  `json:"tid,omitempty"`
	Seconds float64 `json:"cpu_seconds"`
}

func topCPU(list []CPUEntry, v CPUEntry) []CPUEntry {
	if !(v.Seconds > 0) || math.IsInf(v.Seconds, 0) {
		return list
	}
	i := 0
	for i < len(list) && list[i].Seconds >= v.Seconds {
		i++
	}
	if i >= 5 {
		return list
	}
	if len(list) < 5 {
		list = append(list, CPUEntry{})
	}
	copy(list[i+1:], list[i:])
	list[i] = v
	return list
}

func ipsShort(s string) string {
	if len(s) > 512 {
		s = s[:512]
		for !utf8.ValidString(s) && len(s) > 0 {
			s = s[:len(s)-1]
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

func ipsFirst(values ...string) string {
	for _, s := range values {
		if s = ipsShort(s); s != "" {
			return s
		}
	}
	return ""
}

func ipsScalar(v json.RawMessage) string {
	if len(v) == 0 || bytes.Equal(v, []byte("null")) {
		return ""
	}
	if v[0] == '"' {
		var s string
		_ = json.Unmarshal(v, &s)
		return ipsShort(s)
	}
	if v[0] >= '0' && v[0] <= '9' {
		return ipsShort(string(v))
	}
	return ""
}

func ipsSeconds(v json.RawMessage) float64 {
	n, err := strconv.ParseFloat(ipsScalar(v), 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return n
}

type ipsTask struct {
	Name, ProcName, TaskName, Queue                                                                   string
	PID, ID, Reason, CPUTime, UserTime, SystemTime, UserTimeTask, SystemTimeTask, Threads, ThreadByID json.RawMessage
}

func (p ipsTask) cpu() float64 {
	if n := ipsSeconds(p.CPUTime); n > 0 {
		return n
	}
	if n := ipsSeconds(p.UserTimeTask) + ipsSeconds(p.SystemTimeTask); n > 0 {
		return n
	}
	return ipsSeconds(p.UserTime) + ipsSeconds(p.SystemTime)
}

// Process and thread tables occur as arrays or dictionaries keyed by IDs.
// Decode one record at a time, skipping frames, registers and loaded images.
func eachTask(data json.RawMessage, visit func(string, ipsTask) error) error {
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	if data[0] != '{' && data[0] != '[' {
		return errors.New("invalid IPS task table")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if _, err := d.Token(); err != nil {
		return err
	}
	for i := 0; d.More(); i++ {
		if i >= 65536 {
			return errors.New("IPS task table too large")
		}
		var key string
		if data[0] == '{' {
			t, err := d.Token()
			if err != nil {
				return err
			}
			key, _ = t.(string)
		}
		var task ipsTask
		if err := d.Decode(&task); err != nil {
			return err
		}
		if err := visit(key, task); err != nil {
			return err
		}
	}
	return nil
}

func (r *CrashDiagnosis) threads(data json.RawMessage, p CPUEntry) error {
	return eachTask(data, func(key string, t ipsTask) error {
		v := CPUEntry{Process: p.Process, PID: p.PID, TID: ipsFirst(ipsScalar(t.ID), key), Thread: ipsFirst(t.Name, t.Queue), Seconds: t.cpu()}
		r.TopThreads = topCPU(r.TopThreads, v)
		return nil
	})
}

func (r *CrashDiagnosis) tasks(data json.RawMessage) error {
	return eachTask(data, func(key string, t ipsTask) error {
		p := CPUEntry{Process: ipsFirst(t.ProcName, t.Name, t.TaskName), PID: ipsFirst(ipsScalar(t.PID), key), Seconds: t.cpu()}
		r.TopProcesses = topCPU(r.TopProcesses, p)
		if reason := ipsScalar(t.Reason); reason != "" && (r.BugType == "298" || memoryReason(strings.ToLower(reason))) {
			if r.Process == "" || strings.HasPrefix(r.Process, "JetsamEvent") {
				r.Process = p.Process
			}
			if r.Termination == "" {
				r.Termination = reason
			}
		}
		if len(t.ThreadByID) > 0 {
			return r.threads(t.ThreadByID, p)
		}
		return r.threads(t.Threads, p)
	})
}

type ipsDocument struct {
	BugType                                                           json.RawMessage `json:"bug_type"`
	AppName                                                           string          `json:"app_name"`
	Name, ProcName, BundleID                                          string
	BundleInfo                                                        struct{ CFBundleIdentifier string }
	ASI                                                               json.RawMessage
	PID, Exception, Termination, Reason, PanicString, ExceptionReason json.RawMessage
	Processes, ProcessByPid, Threads, ThreadByID                      json.RawMessage
}

func ipsReason(v json.RawMessage) string {
	if len(v) == 0 || v[0] != '{' {
		return ipsScalar(v)
	}
	var fields struct {
		Type, Subtype, Signal, Namespace, Indicator, Message, Reason, Description, Exception string
		Code                                                                                 json.RawMessage
		Details, Reasons                                                                     [8]string
	}
	_ = json.Unmarshal(v, &fields)
	values := []string{fields.Type, fields.Subtype, fields.Signal, fields.Namespace, ipsScalar(fields.Code), fields.Indicator, fields.Message, fields.Reason, fields.Description, fields.Exception}
	values = append(values, fields.Details[:]...)
	values = append(values, fields.Reasons[:]...)
	return ipsShort(strings.Join(values, " "))
}

func (r *CrashDiagnosis) document(v ipsDocument) error {
	r.BugType = ipsFirst(ipsScalar(v.BugType), r.BugType)
	r.Process = ipsFirst(v.ProcName, v.AppName, r.Process, v.Name)
	r.BundleID = ipsFirst(v.BundleID, v.BundleInfo.CFBundleIdentifier, r.BundleID)
	r.Exception = ipsFirst(ipsReason(v.Exception), r.Exception)
	r.Termination = ipsShort(strings.Join([]string{ipsReason(v.Termination), ipsReason(v.Reason), ipsReason(v.PanicString), ipsReason(v.ExceptionReason)}, " "))
	if len(v.ASI) > 0 {
		// Select only loader and runtime abort diagnostics, never arbitrary images.
		var asi struct{ Dyld, LibsystemKernel [4]string }
		_ = json.Unmarshal(v.ASI, &asi)
		r.Termination = ipsShort(r.Termination + " " + strings.Join(asi.Dyld[:], " ") + " " + strings.Join(asi.LibsystemKernel[:], " "))
	}
	if err := r.tasks(v.ProcessByPid); err != nil {
		return err
	}
	if err := r.tasks(v.Processes); err != nil {
		return err
	}
	p := CPUEntry{Process: r.Process, PID: ipsScalar(v.PID)}
	if len(v.ThreadByID) > 0 {
		return r.threads(v.ThreadByID, p)
	}
	return r.threads(v.Threads, p)
}

var missingDylib = regexp.MustCompile(`(?i)(?:library not loaded|missing (?:dylib|library)):\s*([^\s,;]+)`)

func memoryReason(s string) bool {
	return strings.Contains(s, "jetsam") || strings.Contains(s, "per-process-limit") || strings.Contains(s, "highwater") ||
		strings.Contains(s, "vm-pageshortage") || strings.Contains(s, "out of memory") || strings.Contains(s, "memory pressure") || strings.Contains(s, "resource_type_memory")
}

func (r *CrashDiagnosis) classify() {
	s := strings.ToLower(r.Exception + " " + r.Termination)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(s, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("mobilemailmigrator.migrator") && has("hang", "watchdog", "timed out"):
		r.Cause = "migration_watchdog"
		r.Advice = "MobileMailMigrator 首次迁移超时。检查 datamigrator 的线程栈、磁盘余量和 I/O 等待，保留现有写层，待数据迁移完成后再部署应用。"
	case has("springboard.migrator") && has("hang", "watchdog", "timed out"):
		r.Cause = "migration_watchdog"
		r.Advice = "检查 backboardd、MTLCompilerService 和 iconservicesagent 的 CPU 时间，保留着色器缓存并核对首启线程预算。"
	case r.BugType == "298" || memoryReason(s) || has("exc_resource") && has("memory"):
		r.Cause = "jetsam_oom"
		r.Advice = "核对被回收进程和内存峰值，降低纹理与缓存占用，必要时提高客体内存档位。"
	case has("entitlement", "0xe8008016") && has("denied", "rejected", "does not have", "missing", "not permitted", "invalid", "not allowed", "required", "0xe8008016", "unauthorized"):
		r.Cause = "entitlement_denied"
		r.Advice = "对照描述文件、主程序与扩展的签名权限，检查重签审计中移除的必要权限。"
	case has("codesigning", "code signature", "codesignature", "invalid signature", "0xe8008015", "0xe8008017"):
		r.Cause = "code_signature"
		r.Advice = "核验安装包完整性、签名身份与描述文件，按依赖顺序重新签署嵌套组件和主程序。"
	case has("library not loaded", "missing dylib", "missing library", "library missing", "no lc_rpath", "no suitable image found") || has("dyld") && has("@rpath", "image not found"):
		r.Cause = "dyld_missing_library"
		if match := missingDylib.FindStringSubmatch(r.Termination); len(match) > 1 {
			r.MissingLibrary = match[1]
		}
		r.Advice = "核对 Frameworks 内的目标库、arm64 切片和引用方 LC_RPATH，确认扩展裁剪未移除依赖。"
	case has("watchdog", "0x8badf00d", "2343432205"):
		r.Cause = "watchdog"
		r.Advice = "检查超时阶段和主线程堆栈，移出同步 I/O 或过长的启动初始化。"
	default:
		r.Cause = "unknown"
		r.Advice = "结合异常线程和同一时段的客体日志继续定位。"
	}
}

// DiagnoseIPS accepts classic text, a single JSON report, or an Apple
// one-line JSON header followed by a JSON or text body.
func DiagnoseIPS(data []byte) (CrashDiagnosis, error) {
	var r CrashDiagnosis
	if len(data) > MaxIPSBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return r, errors.New("invalid or oversized IPS report")
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(data) == 0 {
		return r, io.ErrUnexpectedEOF
	}
	if head, tail, ok := bytes.Cut(data, []byte("\n")); ok && data[0] == '{' && json.Valid(head) && len(bytes.TrimSpace(tail)) != 0 {
		var h ipsDocument
		if err := json.Unmarshal(head, &h); err != nil {
			return r, err
		}
		r.BugType = ipsScalar(h.BugType)
		r.Process = ipsFirst(h.AppName, h.Name)
		r.BundleID = ipsShort(h.BundleID)
		data = bytes.TrimSpace(tail)
	}
	if data[0] == '{' {
		r.Format = "json"
		var v ipsDocument
		if err := json.Unmarshal(data, &v); err != nil {
			return CrashDiagnosis{}, fmt.Errorf("invalid IPS JSON: %w", err)
		}
		if err := r.document(v); err != nil {
			return CrashDiagnosis{}, err
		}
	} else {
		r.Format = "text"
		r.parseText(data)
	}
	r.classify()
	if r.Exception == "" && r.Termination == "" && len(r.TopProcesses) == 0 && len(r.TopThreads) == 0 && r.Cause == "unknown" {
		return CrashDiagnosis{}, errors.New("no recognizable IPS evidence")
	}
	return r, nil
}
