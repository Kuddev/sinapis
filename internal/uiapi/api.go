// Package uiapi defines the serializable boundary between the native UI and daemon.
// Values are snapshots: a publisher must not mutate them after delivery.
package uiapi

import (
	"context"
	"time"
)

type Capability struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type Resources struct {
	CPUs      int `json:"cpus"`
	MemoryGiB int `json:"memory_gib"`
	DiskGiB   int `json:"disk_gib"`
}

type Device struct {
	ID, Name, System, Version, Model, State               string
	Engine, Accelerator, Directory, Endpoint, IP, LogPath string
	Resources                                             Resources
	Started                                               time.Time
	Detail                                                string
	Capabilities                                          map[string]Capability
	Metrics                                               []Metric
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
	Steps                                    []Step
	Logs                                     []Log
	CanPause, CanResume, CanRetry, CanCancel bool
	Error                                    string
}

type Runtime struct {
	ID, Name, Version, Platform, State, Detail, Path string
	Bytes                                            int64
	CanInstall, CanUpdate, CanDownload               bool
}

type Check struct {
	ID, Name, State, Detail, Fix string
}

type Environment struct {
	OS, Arch               string
	CPUs                   int
	MemoryGiB, FreeDiskGiB uint64
	Checks                 []Check
	Checked                bool
}

type Settings struct {
	Appearance                                   string `json:"appearance"`
	Language                                     string `json:"language"`
	ReduceMotion                                 bool   `json:"reduce_motion"`
	DataDir, Proxy, Mirror, WSLDistro, WSLHelper string
	Onboarded                                    bool `json:"onboarded"`
}

type Snapshot struct {
	Revision    uint64
	Settings    Settings
	Systems     []System
	Devices     []Device
	Tasks       []Task
	Runtimes    []Runtime
	Environment Environment
	CacheBytes  int64
}

type Request struct {
	GuestCID                                                             uint32
	Action                                                               string
	ID, System, Name, Version, Model, Directory, Runtime, Endpoint, Path string
	Resources                                                            Resources
	Launch                                                               bool
	Settings                                                             *Settings
}

type Event struct {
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
