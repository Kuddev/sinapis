// Package provision persists recipe checkpoints independently of a GUI window.
package provision

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var ErrWaiting = errors.New("设备准备需要处理")

type Record struct {
	MacReceipt   []byte        `json:"mac_receipt,omitempty"`
	Recipe       *Definition   `json:"recipe,omitempty"`
	RecipeSHA256 string        `json:"recipe_sha256,omitempty"`
	Schema       int           `json:"schema"`
	Request      uiapi.Request `json:"request"`
	Task         uiapi.Task    `json:"task"`
}

type Store struct{ Root string }

// Keep the diagnostic tail below the 4 MiB checkpoint limit even when JSON
// expands each control byte into a six-byte escape.
func boundedTaskText(text string, limit int) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	if len(text) <= limit {
		return text
	}
	end := limit - 3
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "..."
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func (s Store) path(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("invalid task ID")
	}
	if !filepath.IsAbs(s.Root) {
		return "", errors.New("task root must be absolute")
	}
	return filepath.Join(s.Root, id+".json"), nil
}

func (s Store) lock(id string) (*filelock.Lock, error) {
	if _, err := s.path(id); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, 0700); err != nil {
		return nil, err
	}
	return filelock.Acquire(filepath.Join(s.Root, id+".lock"))
}

func recipe(system string) []uiapi.Step {
	var steps []uiapi.Step
	var entries [][2]string
	switch system {
	case "ios":
		entries = [][2]string{{"engine", "准备引擎"}, {"firmware", "下载 iOS 固件"}, {"components", "下载系统组件"}, {"verify", "校验文件"}, {"firmware.build", "生成虚拟固件"}, {"restore", "恢复系统"}, {"install", "安装组件"}, {"boot", "首次启动"}, {"setup", "完成设置"}}
	case "macos":
		entries = [][2]string{{"engine", "准备引擎"}, {"installer", "下载 macOS 安装器"}, {"verify", "校验文件"}, {"create", "创建虚拟机"}, {"install", "安装 macOS"}, {"tools", "安装增强工具"}, {"finish", "完成"}}
	case MacOSARM64:
		entries = [][2]string{{"macos.prepare", "核对 IPSW 和引擎，创建稀疏盘与私有 UEFI"}, {"macos.register", "登记空白设备（待安装 macOS）"}}
	}
	for _, entry := range entries {
		steps = append(steps, uiapi.Step{ID: entry[0], Name: entry[1], State: "waiting"})
	}
	return steps
}

const TemplateRecipe = "builtin-ios-template"
const MacOSARM64 = "macos-arm64"

func (s Store) Create(ctx context.Context, r uiapi.Request) (Record, error) {
	if r.Action == "provision.template" {
		if r.System != "ios" || r.Engine != uiapi.NativeIOSEngine || !filepath.IsAbs(r.Path) || !filepath.IsAbs(r.Runtime) ||
			strings.ContainsAny(r.Path+r.Runtime, ",\r\n\x00") || r.GuestCID < 3 || r.GuestCID == ^uint32(0) {
			return Record{}, errors.New("模板置备需要原生 iOS、模板和引擎绝对路径以及有效 CID")
		}
		d := builtinDefinition(r.System)
		d.ID = TemplateRecipe
		d.Steps = []RecipeStep{
			{ID: "template.clone", Type: "snapshot", Name: "校验模板并创建独立写层"},
			{ID: "boot", Type: "guest.wait", Name: "启动并等待客体", Needs: []string{"template.clone"}},
			{ID: "setup", Type: "user.action", Name: "完成设置", Needs: []string{"boot"}},
		}
		return s.CreateRecipe(ctx, r, d)
	}
	if MacBundle(r) {
		return s.CreateRecipe(ctx, r, MacBundleRecipe())
	}
	return s.CreateRecipe(ctx, r, builtinDefinition(r.System))
}

func (s Store) CreateRecipe(ctx context.Context, r uiapi.Request, definition Definition) (Record, error) {
	if r.Resources.DisplayScale != 0 && (r.System != "ios" || r.Resources.DisplayScale < 1 || r.Resources.DisplayScale > 3) {
		return Record{}, errors.New("iOS 显示倍率须为 1、2 或 3")
	}
	if r.System == "ios" && (r.Resources.DiskGiB < uiapi.MinDiskGiB || r.Resources.DiskGiB > uiapi.MaxDiskGiB) {
		return Record{}, fmt.Errorf("iOS 磁盘容量须为 %d–%d GiB", uiapi.MinDiskGiB, uiapi.MaxDiskGiB)
	}
	ordered, err := definition.Ordered()
	if err != nil {
		return Record{}, err
	}
	if !definition.Compatible(runtime.GOOS, runtime.GOARCH, r.Resources) {
		return Record{}, errors.New("recipe does not match host or resources")
	}
	digest, err := definition.Digest()
	if err != nil {
		return Record{}, err
	}

	if r.System == MacOSARM64 {
		if r.Action != "provision" {
			return Record{}, errors.New("预检不能创建任务")
		}
		if err := ValidateMacRequest(r); err != nil {
			return Record{}, err
		}
	} else if r.System != "ios" && r.System != "macos" {
		return Record{}, errors.New("此系统还没有准备配方")
	}
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > 128 || strings.ContainsAny(r.Name, "\r\n\x00") {
		return Record{}, errors.New("设备名称无效")
	}
	if r.Directory != "" && (!filepath.IsAbs(r.Directory) || strings.ContainsAny(r.Directory, "\r\n\x00,")) {
		return Record{}, errors.New("设备位置必须是有效的绝对路径")
	}
	if r.Resources.CPUs < 1 || r.Resources.CPUs > 64 || r.Resources.MemoryGiB < 1 || r.Resources.MemoryGiB > 128 || r.Resources.DiskGiB < uiapi.MinDiskGiB || r.Resources.DiskGiB > uiapi.MaxDiskGiB {
		return Record{}, errors.New("设备资源配置无效")
	}
	if r.Version == "" {
		return Record{}, errors.New("请选择系统版本")
	}
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Record{}, err
	}
	id := hex.EncodeToString(random[:])
	if r.Directory == "" {
		// 空位置由任务分配独立目录，不能把数据根目录当作 VM 覆盖。
		r.Directory = filepath.Join(filepath.Dir(s.Root), "vms", id)
	}
	lock, err := s.lock(id)
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	now := time.Now().UTC()
	r.Action = "provision"
	r.Settings = nil
	record := Record{Recipe: &definition, RecipeSHA256: digest, Schema: 1, Request: r, Task: uiapi.Task{ID: id, Name: r.Name + " · 首次准备", DeviceID: id, System: r.System, Version: r.Version, Model: r.Model, State: "waiting", Started: now, Updated: now, CanResume: true, CanCancel: true, Steps: recipe(r.System)}}
	record.Task.Steps = nil
	for _, step := range ordered {
		record.Task.Steps = append(record.Task.Steps, uiapi.Step{ID: step.ID, Name: step.Name, State: "waiting"})
	}
	return record, s.save(ctx, record)
}

func (s Store) Read(id string) (Record, error) {
	path, err := s.path(id)
	if err != nil {
		return Record{}, err
	}
	f, err := openCheckpoint(path)
	if err != nil {
		return Record{}, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return Record{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 4<<20 {
		return Record{}, errors.New("invalid task checkpoint")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 4<<20))
	decoder.DisallowUnknownFields()
	var record Record
	if err := decoder.Decode(&record); err != nil {
		return record, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return record, errors.New("extra task checkpoint content")
	}
	if record.Schema != 1 || record.Task.ID != id {
		return record, errors.New("task checkpoint schema mismatch")
	}
	if record.Recipe == nil {
		d := builtinDefinition(record.Request.System)
		record.Recipe = &d
		record.RecipeSHA256, _ = d.Digest()
	}
	digest, err := record.Recipe.Digest()
	if err != nil || digest != record.RecipeSHA256 {
		return record, errors.New("task recipe digest mismatch")
	}
	ordered, err := record.Recipe.Ordered()
	if err != nil {
		return record, err
	}
	if len(record.Task.Steps) != len(ordered) {
		return record, errors.New("task recipe changed")
	}
	states := map[string]string{}
	for i, step := range ordered {
		actual := record.Task.Steps[i]
		if actual.ID != step.ID {
			return record, errors.New("task recipe changed")
		}
		switch actual.State {
		case "waiting", "running", "completed", "skipped", "failed":
		default:
			return record, errors.New("unknown task step state")
		}
		if actual.State == "completed" || actual.State == "skipped" {
			for _, need := range step.Needs {
				if states[need] != "completed" && states[need] != "skipped" {
					return record, errors.New("checkpoint violates recipe dependencies")
				}
			}
		}
		states[step.ID] = actual.State
	}

	return record, nil
}

func (s Store) List() ([]Record, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []Record
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !validID(id) {
			continue
		}
		r, err := s.Read(id)
		if err != nil {
			return nil, fmt.Errorf("读取准备任务 %s: %w", id, err)
		}
		// A released execution lock proves that a previous process stopped; merely
		// opening a second window must not relabel a still-running task.
		if r.Task.State == "running" {
			if lock, err := s.lock(id); err == nil {
				r.Task.State = "paused"
				r.Task.CanResume = true
				r.Task.CanPause = false
				r.Task.CanCancel = true
				lock.Close()
			}
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Task.Started.Before(records[j].Task.Started) })
	return records, nil
}

func (s Store) save(ctx context.Context, r Record) error {
	path, err := s.path(r.Task.ID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > 4<<20 {
		return errors.New("task checkpoint exceeds limit")
	}
	f, err := os.CreateTemp(s.Root, ".task-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return replace(ctx, f.Name(), path)
}

func (s Store) Cancel(ctx context.Context, id string) (Record, error) {
	lock, err := s.lock(id)
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	r, err := s.Read(id)
	if err != nil {
		return r, err
	}
	if r.Task.State == "completed" {
		return r, errors.New("已完成任务不能取消")
	}
	r.Task.State = "cancelled"
	r.Task.CanCancel = false
	r.Task.CanResume = true
	r.Task.CanPause = false
	r.Task.Updated = time.Now().UTC()
	return r, s.save(ctx, r)
}

// Pause records a resumable checkpoint without discarding completed steps.
// Active executions should cancel their worker first so Store.Run can persist
// the exact step boundary; this method covers a task discovered after restart.
func (s Store) Pause(ctx context.Context, id string) (Record, error) {
	lock, err := s.lock(id)
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	r, err := s.Read(id)
	if err != nil {
		return Record{}, err
	}
	if r.Task.State == "completed" || r.Task.State == "cancelled" {
		return r, nil
	}
	r.Task.State = "paused"
	r.Task.CanCancel = true
	r.Task.CanPause = false
	r.Task.CanResume = true
	r.Task.Updated = time.Now().UTC()
	return r, s.save(ctx, r)
}

// Driver completes one checkpoint. It must verify persisted output when retried.
type Driver interface {
	RunStep(context.Context, Record, string, func(uiapi.Step)) error
}

// MacPreparer returns a private, bounded checkpoint after caching and
// verifying all boot payloads. Registration can proceed offline.
type MacPreparer interface {
	PrepareMac(context.Context, Record, func(uiapi.Step)) ([]byte, error)
}

// Registrar returns the persistent VM identity, which differs from the task ID.
type Registrar interface {
	Register(context.Context, Record) (string, error)
}

func (s Store) Run(ctx context.Context, id string, driver Driver, emit func(uiapi.Task)) (Record, error) {
	lock, err := s.lock(id)
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	r, err := s.Read(id)
	if err != nil {
		return r, err
	}
	if r.Task.State == "completed" {
		return r, nil
	}
	publish := func() {
		if emit != nil {
			emit(r.Task.Clone())
		}
	}
	for i := range r.Task.Steps {
		step := &r.Task.Steps[i]
		if step.State == "completed" || step.State == "skipped" {
			continue
		}
		r.Task.State = "running"
		r.Task.Error = ""
		r.Task.CanResume = false
		r.Task.CanRetry = false
		r.Task.CanPause = true
		r.Task.CanCancel = true
		step.State = "running"
		r.Task.Updated = time.Now().UTC()
		if err := s.save(ctx, r); err != nil {
			return r, err
		}
		publish()
		var last time.Time
		if driver == nil {
			err = ErrWaiting
		} else if r.Request.System == MacOSARM64 && step.ID == "macos.register" {
			if registrar, ok := driver.(Registrar); ok {
				var registered string
				registered, err = registrar.Register(ctx, r)
				if err == nil && registered == "" {
					err = errors.New("设备登记未返回 ID")
				}
				if err == nil {
					r.Task.DeviceID = registered
				}
			} else {
				err = ErrWaiting
			}
		} else {
			updateStep := func(update uiapi.Step) {
				if update.ID != "" && update.ID != step.ID {
					return
				}
				update.Detail = boundedTaskText(update.Detail, 4<<10)
				if update.Detail != "" && update.Detail != step.Detail {
					sequence := uint64(1)
					if n := len(r.Task.Logs); n > 0 {
						sequence = r.Task.Logs[n-1].Sequence + 1
					}
					r.Task.Logs = append(r.Task.Logs, uiapi.Log{Sequence: sequence, At: time.Now().UTC(), Text: boundedTaskText(update.Detail, 1<<10)})
					if len(r.Task.Logs) > 500 {
						copy(r.Task.Logs, r.Task.Logs[len(r.Task.Logs)-500:])
						r.Task.Logs = r.Task.Logs[:500]
					}
				}
				step.Bytes, step.Total, step.Rate, step.ETA, step.Detail = update.Bytes, update.Total, update.Rate, update.ETA, update.Detail
				if update.Total > 0 && update.Bytes >= 0 {
					fraction := min(float32(update.Bytes)/float32(update.Total), 1)
					r.Task.Progress = (float32(i) + fraction) / float32(len(r.Task.Steps))
				}
				if time.Since(last) >= 100*time.Millisecond {
					last = time.Now()
					publish()
				}
			}
			if MacBundle(r.Request) && step.ID == "macos.prepare" {
				if prep, ok := driver.(MacPreparer); ok {
					var data []byte
					data, err = prep.PrepareMac(ctx, r, updateStep)
					if err == nil {
						if len(data) == 0 || len(data) > 128<<10 || !json.Valid(data) {
							err = errors.New("macOS 引导回执无效")
						} else {
							r.MacReceipt = data
						}
					}
				} else {
					err = ErrWaiting
				}
			} else {
				err = driver.RunStep(ctx, r, step.ID, updateStep)
			}
		}
		if err != nil {
			r.Task.State = "failed"
			step.State = "failed"
			r.Task.CanRetry = true
			r.Task.CanPause = false
			r.Task.CanCancel = true
			r.Task.Error = err.Error()
			if errors.Is(err, ErrWaiting) {
				r.Task.State = "waiting"
				step.State = "waiting"
				r.Task.CanResume = true
				r.Task.CanRetry = false
				step.Detail = err.Error()
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				r.Task.State = "paused"
				step.State = "waiting"
				r.Task.CanResume = true
			}
			r.Task.Updated = time.Now().UTC()
			saveErr := s.save(context.Background(), r)
			publish()
			return r, errors.Join(err, saveErr)
		}
		step.State = "completed"
		r.Task.Progress = float32(i+1) / float32(len(r.Task.Steps))
		r.Task.Updated = time.Now().UTC()
		if err = s.save(ctx, r); err != nil {
			return r, err
		}
		publish()
	}
	r.Task.State = "completed"
	r.Task.CanCancel = false
	r.Task.CanPause = false
	r.Task.CanResume = false
	r.Task.CanRetry = false
	r.Task.Error = ""
	err = s.save(ctx, r)
	publish()
	return r, err
}
