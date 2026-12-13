package nativeios

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

type readyAction func(context.Context, vm.Record, *migrationTrace) error

// Host observations only. Log mentions measure neither CPU time nor GPU hits.
// These reports never authorize a retry or stand in for a guest receipt.
type migrationReport struct {
	WatchdogPlugin    string            `json:"watchdog_plugin,omitempty"`
	VMID              string            `json:"vm_id"`
	Attempt           int               `json:"attempt"`
	StartedAt         time.Time         `json:"started_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	ElapsedMS         int64             `json:"elapsed_ms"`
	ReadyMS           *int64            `json:"ready_ms,omitempty"`
	WaitStartedMS     *int64            `json:"wait_started_ms,omitempty"`
	CompletedMS       *int64            `json:"completed_ms,omitempty"`
	MigrationWaitMS   int64             `json:"migration_wait_ms"`
	StatusChecks      int               `json:"status_checks"`
	StatusErrors      int               `json:"status_errors"`
	Outcome           string            `json:"outcome"`
	Caches            daemon.BootCaches `json:"cache_ids"`
	ShaderDirReused   bool              `json:"shader_dir_reused"`
	PipelineDirReused bool              `json:"pipeline_dir_reused"`
	LogMentions       map[string]int    `json:"log_mentions,omitempty"`
}

// The monitor owns reporting and log counters. The probe worker only
// updates readiness and RPC results, never holding the lock over I/O.
type migrationTrace struct {
	mu       sync.Mutex
	report   migrationReport
	start    time.Time
	path     string
	progress func(string, int64, int64)
	warned   bool
	waiting  chan struct{}
}

func migrationPath(work string, attempt int) string {
	return filepath.Join(work, fmt.Sprintf("migration-attempt-%d.json", attempt))
}

func traceMigration(work string, attempt int, w daemon.BootWatch, progress func(string, int64, int64)) *migrationTrace {
	start := w.Started
	if start.IsZero() {
		start = time.Now()
	}
	t := &migrationTrace{start: start, path: migrationPath(work, attempt), progress: progress, waiting: make(chan struct{}, 1)}
	r := &t.report
	*r = migrationReport{VMID: w.Record.ID, Attempt: attempt, StartedAt: start.UTC(), Caches: w.Caches, LogMentions: make(map[string]int)}
	prior := func(n int) (migrationReport, bool) {
		var p migrationReport
		err := readJSONLimit(migrationPath(work, n), &p, 8192)
		return p, err == nil && p.VMID == r.VMID && p.Attempt == n
	}
	if attempt > 1 {
		if p, ok := prior(attempt - 1); ok {
			r.ShaderDirReused = w.Caches.Shader != "" && p.Caches.Shader == w.Caches.Shader
			r.PipelineDirReused = w.Caches.Pipeline != "" && p.Caches.Pipeline == w.Caches.Pipeline
		}
	}
	// Boot and setup attach to the same engine. Re-scan its log from the
	// original offset, but preserve its first readiness and probe times.
	if p, ok := prior(attempt); ok && !w.Started.IsZero() && p.StartedAt.Equal(w.Started) {
		r.ReadyMS, r.WaitStartedMS = p.ReadyMS, p.WaitStartedMS
		r.StatusChecks, r.StatusErrors = p.StatusChecks, p.StatusErrors
		r.CompletedMS = p.CompletedMS
	}
	return t
}

func (t *migrationTrace) ready() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.report.ReadyMS == nil {
		ms := time.Since(t.start).Milliseconds()
		t.report.ReadyMS = &ms
	}
}

func (t *migrationTrace) beginWait() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.report.WaitStartedMS == nil {
		ms := time.Since(t.start).Milliseconds()
		t.report.WaitStartedMS = &ms
	}
	select {
	case t.waiting <- struct{}{}:
	default:
	}
}

func (t *migrationTrace) checked(err error, done bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.report.StatusChecks++
	if err != nil {
		t.report.StatusErrors++
	} else if done && t.report.CompletedMS == nil {
		ms := time.Since(t.start).Milliseconds()
		t.report.CompletedMS = &ms
	}
}

func (t *migrationTrace) checkpoint(now time.Time, final string) {
	t.mu.Lock()
	r := t.report
	t.mu.Unlock()
	r.UpdatedAt = now.UTC()
	r.ElapsedMS = max(0, now.Sub(t.start).Milliseconds())
	r.Outcome = "starting"
	if r.ReadyMS != nil {
		r.Outcome = "ready"
	}
	if r.WaitStartedMS != nil {
		r.Outcome = "migrating"
		end := r.ElapsedMS
		if r.CompletedMS != nil {
			end = *r.CompletedMS
			r.Outcome = "completed"
		}
		r.MigrationWaitMS = max(0, end-*r.WaitStartedMS)
	}
	if final != "" {
		r.Outcome = final
	}
	if err := writeJSON(t.path, r); err != nil && !t.warned {
		t.warned = true
		t.progress("无法保存首次迁移诊断", 0, 0)
	}
	if r.Outcome == "migrating" {
		detail := fmt.Sprintf("iOS 数据迁移已等待 %d 秒，状态查询 %d 次，失败 %d 次", r.MigrationWaitMS/1000, r.StatusChecks, r.StatusErrors)
		if r.MigrationWaitMS >= (9 * time.Minute).Milliseconds() {
			detail += "，可检查 MTLCompilerService 与 iconservicesagent 的首启负载"
		}
		t.progress(detail, 0, 0)
	}
}

func (t *migrationTrace) finish(panicSeen bool, err error) {
	outcome := "ready"
	switch {
	case panicSeen:
		outcome = "watchdog_panic"
	case errors.Is(err, context.Canceled):
		outcome = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		outcome = "timeout"
	case err != nil:
		outcome = "failed"
	case t.report.CompletedMS != nil:
		outcome = "completed"
	}
	t.checkpoint(time.Now(), outcome)
}
