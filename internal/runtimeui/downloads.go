package runtimeui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/recipes"
)

const maxTaskLogs = 500

func (b *Backend) download(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	list, err := b.catalog()
	if err != nil {
		return uiapi.Event{}, err
	}
	id := request.ID
	if id == "" {
		id = request.Runtime
	}
	var selected *recipes.Recipe
	if request.Path != "" {
		r, readErr := recipes.ReadFile(request.Path)
		if readErr != nil {
			return uiapi.Event{}, readErr
		}
		selected = &r
	}
	for i := range list {
		if selected == nil && list[i].ID == id {
			selected = &list[i]
			break
		}
	}
	if selected == nil {
		return uiapi.Event{}, fmt.Errorf("未找到运行时配方 %q", id)
	}
	recipe := *selected
	recipe.Artifacts = append([]store.Artifact(nil), recipe.Artifacts...)
	_, cacheDir, _, mirror := b.config()
	downloadOptions := b.downloadOptions()
	if downloadOptions.DownloadSource == "apple" {
		mirror = ""
	}
	if mirror == "" {
		mirror = downloadOptions.Mirror
	}
	if downloadOptions.DownloadSource != "" && downloadOptions.DownloadSource != "auto" && downloadOptions.DownloadSource != "apple" {
		return uiapi.Event{}, fmt.Errorf("不支持的下载源设置 %q", downloadOptions.DownloadSource)
	}
	if request.CacheDir != "" {
		cacheDir = request.CacheDir
	}
	if request.Mirror != "" {
		mirror = request.Mirror
	}
	if mirror != "" {
		if len(recipe.Artifacts) != 1 {
			return uiapi.Event{}, errors.New("自定义镜像源只适用于单文件配方")
		}
		recipe.Artifacts[0].URLs = append([]string{mirror}, recipe.Artifacts[0].URLs...)
	}
	cache, err := b.downloadCache(cacheDir, request.Proxy)
	if err != nil {
		return uiapi.Event{}, err
	}
	defer cache.Close()
	task := uiapi.Task{ID: "runtime:" + recipe.ID, Name: recipe.Name, State: "running", CanCancel: true}
	for _, artifact := range recipe.Artifacts {
		task.Steps = append(task.Steps, uiapi.Step{ID: artifact.ID + ":download", Name: "下载 " + artifact.Name, State: "waiting", Total: artifact.Size}, uiapi.Step{ID: artifact.ID + ":verify", Name: "校验 SHA-256", State: "waiting", Total: artifact.Size})
	}
	b.mu.Lock()
	if old, ok := b.tasks[task.ID]; ok && old.State == "running" {
		b.mu.Unlock()
		return uiapi.Event{}, filelock.ErrBusy
	}
	if b.tasks == nil {
		b.tasks = make(map[string]uiapi.Task)
	}
	b.tasks[task.ID] = cloneTask(task)
	b.mu.Unlock()
	appendLog(&task, "开始下载运行时文件")
	publish := func(stage string, bytes, total int64) {
		b.mu.Lock()
		b.tasks[task.ID] = cloneTask(task)
		b.mu.Unlock()
		if emit != nil {
			copy := cloneTask(task)
			emit(uiapi.Event{Task: &copy, Stage: stage, Bytes: bytes, Total: total})
		}
	}
	publish("准备下载运行时", 0, 0)
	var paths []string
	var results []store.Result
	for i, artifact := range recipe.Artifacts {
		current, previousStage := i*2, ""
		var previousBytes int64
		var previousAt time.Time
		result, fetchErr := cache.Fetch(ctx, artifact, func(progress store.Progress) {
			now := time.Now()
			stage := "下载运行时"
			switch progress.Stage {
			case "download":
				current = i * 2
			case "verify":
				current = i*2 + 1
				stage = "校验 SHA-256"
				if task.Steps[i*2].State == "waiting" {
					task.Steps[i*2].State = "skipped"
				} else {
					task.Steps[i*2].State = "completed"
				}
			case "complete":
				current = i*2 + 1
				stage = "文件校验通过"
				task.Steps[current].State = "completed"
			}
			step := &task.Steps[current]
			if progress.Stage != "complete" {
				step.State = "running"
			}
			step.Bytes, step.Total = progress.Bytes, progress.Total
			if previousStage != progress.Stage {
				appendLog(&task, stage+" · "+artifact.Name)
				previousAt, previousBytes = now, progress.Bytes
				step.Rate, step.ETA = 0, 0
			} else if seconds := now.Sub(previousAt).Seconds(); seconds > 0 && progress.Bytes >= previousBytes {
				step.Rate = float64(progress.Bytes-previousBytes) / seconds
				step.ETA = 0
				if step.Rate > 0 && step.Total > step.Bytes {
					seconds := float64(step.Total-step.Bytes) / step.Rate
					if seconds < float64(math.MaxInt64)/float64(time.Second) {
						step.ETA = time.Duration(seconds * float64(time.Second))
					}
				}
				previousAt, previousBytes = now, progress.Bytes
			}
			previousStage = progress.Stage
			publish(stage, progress.Bytes, progress.Total)
		})
		if fetchErr != nil {
			task.State = "failed"
			if errors.Is(fetchErr, context.Canceled) || errors.Is(fetchErr, context.DeadlineExceeded) {
				task.State = "cancelled"
			}
			task.CanCancel = false
			task.CanRetry = true
			task.CanResume = task.State == "cancelled"
			task.Error = fetchErr.Error()
			task.Steps[current].State = task.State
			task.Steps[current].Detail = "部分文件已保留，可重新选择下载以续传。"
			appendLog(&task, task.Error)
			publish("运行时下载未完成", task.Steps[current].Bytes, task.Steps[current].Total)
			copy := cloneTask(task)
			return uiapi.Event{Task: &copy, Stage: "运行时下载未完成", Detail: task.Steps[current].Detail}, fetchErr
		}
		paths = append(paths, result.Path)
		results = append(results, result)
	}
	task.State, task.CanCancel = "completed", false
	appendLog(&task, "运行时文件已下载并校验")
	publish("运行时文件已下载并校验", 0, 0)
	event, err := b.snapshotEvent(ctx, "运行时文件已下载并校验")
	event.ResultJSON, _ = json.Marshal(results)
	copy := cloneTask(task)
	event.Task = &copy
	event.Detail = strings.Join(paths, "\n")
	return event, err
}

func (b *Backend) cleanCache(ctx context.Context, hash string) (uiapi.Event, error) {
	_, root, proxy, _ := b.config()
	cache, err := store.New(root, proxy)
	if err != nil {
		return uiapi.Event{}, err
	}
	defer cache.Close()
	entries, err := cache.List()
	if err != nil {
		return uiapi.Event{}, err
	}
	if hash != "" {
		if _, err := cache.Path(hash); err != nil {
			return uiapi.Event{}, err
		}
	}
	removed, skipped := 0, 0
	seen := map[string]bool{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return uiapi.Event{}, err
		}
		if seen[entry.SHA256] || (hash != "" && entry.SHA256 != hash) {
			continue
		}
		seen[entry.SHA256] = true
		if err := cache.Remove(entry.SHA256); err != nil {
			if errors.Is(err, filelock.ErrBusy) || errors.Is(err, store.ErrReferenced) {
				skipped++
				continue
			}
			return uiapi.Event{}, err
		}
		removed++
	}
	event, err := b.snapshotEvent(ctx, "缓存清理完成")
	event.Detail = fmt.Sprintf("已清理 %d 个条目；%d 个正在使用的条目已保留。", removed, skipped)
	return event, err
}

func cloneTask(task uiapi.Task) uiapi.Task {
	return task.Clone()
}

func appendLog(task *uiapi.Task, text string) {
	sequence := uint64(1)
	if len(task.Logs) > 0 {
		sequence = task.Logs[len(task.Logs)-1].Sequence + 1
	}
	if len(task.Logs) >= maxTaskLogs {
		copy(task.Logs, task.Logs[len(task.Logs)-maxTaskLogs+1:])
		task.Logs = task.Logs[:maxTaskLogs-1]
	}
	task.Logs = append(task.Logs, uiapi.Log{Sequence: sequence, At: time.Now().UTC(), Text: boundedText(text)})
}

func boundedLogs(content string) []uiapi.Log {
	return boundedLogsAt(content, time.Now().UTC())
}

var logTimestamp = regexp.MustCompile(`^(?:\[)?(\d{4}-\d{2}-\d{2}[T ][0-9:.+Z-]+|\d{2}:\d{2}:\d{2})(?:\])?`)

func boundedLogsAt(content string, collectedAt time.Time) []uiapi.Log {
	if len(content) > 128<<10 {
		content = content[len(content)-(128<<10):]
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	first := max(len(lines)-maxTaskLogs, 0)
	logs := make([]uiapi.Log, 0, len(lines)-first)
	for i := first; i < len(lines); i++ {
		at := collectedAt
		if match := logTimestamp.FindStringSubmatch(lines[i]); len(match) == 2 {
			for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "15:04:05"} {
				parsed, err := time.Parse(layout, match[1])
				if err == nil {
					if layout == "15:04:05" {
						parsed = time.Date(collectedAt.Year(), collectedAt.Month(), collectedAt.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, collectedAt.Location())
					}
					at = parsed.UTC()
					break
				}
			}
		}
		logs = append(logs, uiapi.Log{Sequence: uint64(i + 1), At: at, Text: boundedText(lines[i])})
	}
	return logs
}

func boundedText(text string) string {
	if len(text) > 2048 {
		text = text[:2048]
	}
	for !utf8.ValidString(text) && len(text) > 0 {
		text = text[:len(text)-1]
	}
	return text
}
