// Package uiapi defines the serializable boundary between the native UI and daemon.
// Values are snapshots: a publisher must not mutate them after delivery.
package uiapi

import (
	"context"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

// GuestReady is confirmed by a successful probe of this running process.
const GuestReady = "guest.ready"

type Capability struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type Resources struct {
	CPUs      int `json:"cpus"`
	MemoryGiB int `json:"memory_gib"`
	DiskGiB   int `json:"disk_gib"`
	// 0 保留准备清单的倍率，避免旧客户端覆盖已有配置。
	DisplayScale int `json:"display_scale,omitempty"`
}

type SnapshotInfo struct {
	Live      bool      `json:"live,omitempty"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	SizeBytes int64     `json:"size_bytes"`
	SHA256    string    `json:"sha256,omitempty"`
}

// 稀疏磁盘容量由用户指定；默认值和宿主准备空间不能作为客体容量下限。
const MinDiskGiB = 1
const MaxDiskGiB = 2048

type Device struct {
	AutoCompact                                           bool
	MemoryBudget                                          vm.MemoryBudget
	LastIPASigningFallback                                *IPASigningFallback
	RuntimePath                                           string
	GuestCID                                              uint32
	ID, Name, System, Version, Model, State               string
	Engine, Accelerator, Directory, Endpoint, IP, LogPath string
	Resources                                             Resources
	Started                                               time.Time
	Detail                                                string
	Capabilities                                          map[string]Capability
	Metrics                                               []Metric
	Progress                                              float32
	LastUsed                                              time.Time
	Display, Network                                      string
	DisplayScale, DisplayHz                               int
	Snapshots                                             []SnapshotInfo
	DiskUsedBytes                                         int64
	Apps                                                  []App
	Thumbnail                                             *Frame
}

// Frame is decoded off the window thread. Pixels are immutable after publication.
type Frame struct {
	Revision              uint64
	Width, Height, Stride int
	BGRA                  []byte
	Captured              time.Time
}

type App struct {
	BundleID, Name, Version, State string
	Icon                           *Frame
	Progress                       float32
}

type Metric struct {
	Name, Unit string
	Value      float64
	Known      bool
	Samples    []float64
}

type Version struct {
	ID, Name, Model, URL, SHA256 string
	Bytes                        int64
	Recommended                  bool
}

type System struct {
	ID, Name, Engine, Method, Detail string
	Available                        bool
	Resources                        Resources
}

type Step struct {
	ID, Name, State, Detail string
	Bytes, Total            int64
	Rate                    float64
	ETA                     time.Duration
}

type Log struct {
	Sequence uint64
	At       time.Time
	Text     string
}

type Task struct {
	ID, Name, DeviceID, State                string
	System, Version, Model                   string
	Started, Updated                         time.Time
	Progress                                 float32
	ETA                                      time.Duration
	ActionRequired                           *Guide
	Steps                                    []Step
	Logs                                     []Log
	CanPause, CanResume, CanRetry, CanCancel bool
	Error                                    string
}

type Guide struct {
	Title  string
	Steps  []string
	Action string
}

// Clone gives a consumer ownership of the task's mutable collections.
func (t Task) Clone() Task {
	t.Steps = append([]Step(nil), t.Steps...)
	t.Logs = append([]Log(nil), t.Logs...)
	if t.ActionRequired != nil {
		guide := *t.ActionRequired
		guide.Steps = append([]string(nil), guide.Steps...)
		t.ActionRequired = &guide
	}
	return t
}

func (f *Frame) Clone() *Frame {
	if f == nil {
		return nil
	}
	copy := *f
	copy.BGRA = append([]byte(nil), f.BGRA...)
	return &copy
}

type Runtime struct {
	ID, Name, Version, Platform, State, Detail, Path string
	Bytes                                            int64
	CanInstall, CanUpdate, CanDownload               bool
}

type Check struct {
	ID, Name, State, Detail, Fix string
	// Engines is empty for host-wide checks. Otherwise the row applies only to
	// those engine IDs; native iOS reports must not require a legacy WSL check.
	Engines []string
	// Blocking marks a failed precondition that prevents device creation.
	Blocking bool
	Repair   *CheckRepair
}

type CheckRepair struct {
	Steps []string
	// Commands are display/copy text, never instructions for automatic execution.
	Commands []string
	Action   *CheckAction
}

// CheckAction names a backend-implemented native settings page. The UI sends
// Request{Action:"doctor.action", ID:ID, Engine:<native engine>} only on a click.
// Available must remain false until the backend implements and validates ID.
type CheckAction struct {
	ID        string
	Available bool
}

type Environment struct {
	OS, Arch               string
	CPUs                   int
	MemoryGiB, FreeDiskGiB uint64
	Checks                 []Check
	Checked                bool
	// These are the daemon report's measurements, not window-open timestamps.
	CheckedAt time.Time
	Elapsed   time.Duration
	// Engines lists the installed or selected native engines covered by this report.
	// An empty list is interpreted by the iOS UI as sinapis-ios.
	Engines                         []string
	CPUPercent                      float64
	MemoryUsedBytes, DiskTotalBytes uint64
	Acceleration                    string
}

// TranslationThreadPresets is shared by the settings editor and persistence layer.
// Zero delegates CPU selection to the guest profile.
func TranslationThreadPresets() []int { return []int{0, 2, 4, 6, 8, 12, 16} }

type Settings struct {
	Appearance                                                     string `json:"appearance"`
	Language                                                       string `json:"language"`
	ReduceMotion                                                   bool   `json:"reduce_motion"`
	DataDir, Proxy, Mirror, WSLDistro, WSLHelper                   string
	Onboarded                                                      bool `json:"onboarded"`
	StartAtLogin, CheckUpdates, AutoUpdateEngines, CrashReports    bool
	CloseBehavior, ProxyMode, ProxyHost, ProxyPort, DownloadSource string
	DownloadConcurrency, LimitMBps, TranslationThreads             int
	Trim                                                           bool
	WindowBounds                                                   [4]int
}

type Snapshot struct {
	AutoCompact                  bool
	IPASigningFallbackConfigured bool
	RecentIPASigningFallbacks    []*IPASigningFallback
	Revision                     uint64
	Settings                     Settings
	Systems                      []System
	Devices                      []Device
	Tasks                        []Task
	Runtimes                     []Runtime
	Environment                  Environment
	CacheBytes                   int64
}

type Request struct {
	SnapshotLive, SnapshotCold                                           bool
	Force                                                                bool
	CacheDir, Proxy, Mirror                                              string
	Engine                                                               string
	GuestCID                                                             uint32
	Action                                                               string
	ID, System, Name, Version, Model, Directory, Runtime, Endpoint, Path string
	Text                                                                 string
	MaxDimension                                                         int
	Resources                                                            Resources
	DisplayScale, DisplayHz                                              int
	Launch                                                               bool
	Settings                                                             *Settings
}

type Event struct {
	IPASigningFallback             *IPASigningFallback
	ResultJSON                     []byte
	Snapshot                       *Snapshot
	Versions                       []Version
	Task                           *Task
	Stage, Detail                  string
	Bytes, Total                   int64
	Installed, Launched, Frontmost bool
	BundleID                       string
	Finished                       bool
	Err                            error
}

// Backend owns all I/O, processes and persistence. A GUI close cancels observation;
// VM lifetime belongs to the daemon. Emit may be called only during Run.
type Backend interface {
	Load(context.Context) (Snapshot, error)
	Run(context.Context, Request, func(Event)) (Event, error)
}
