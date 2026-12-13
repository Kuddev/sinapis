package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type preparationClient interface {
	uiapi.Backend
	Watch(context.Context, func(uiapi.Event)) error
}

type preparationTiming struct {
	ID      string   `json:"id"`
	State   string   `json:"state"`
	Bytes   int64    `json:"bytes"`
	Seconds *float64 `json:"seconds,omitempty"`
}

type preparationResult struct {
	DeviceID string              `json:"device_id,omitempty"`
	ID       string              `json:"id"`
	State    string              `json:"state"`
	Error    string              `json:"error,omitempty"`
	Steps    []preparationTiming `json:"steps"`
}

func waitPreparation(ctx context.Context, client preparationClient, request uiapi.Request, timeout time.Duration, out, errOut io.Writer) error {
	if timeout <= 0 {
		return errors.New("--wait 需要正时长")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Capture the cursor before submitting. A fast worker may publish its
	// final result before the initiating RPC returns its acknowledgement.
	if _, err := client.Load(ctx); err != nil {
		return err
	}
	start := time.Now()
	accepted, err := client.Run(ctx, request, nil)
	if err != nil {
		return err
	}
	if accepted.Task == nil || accepted.Task.ID == "" || (request.ID != "" && accepted.Task.ID != request.ID) {
		return errors.New("未取得所选准备任务")
	}
	id := accepted.Task.ID
	started := make(map[string]time.Time)
	durations := make(map[string]float64)
	var final *uiapi.Task
	observe := func(t *uiapi.Task) {
		if final != nil || t == nil || t.ID != id {
			return
		}
		for _, step := range t.Steps {
			since, seen := started[step.ID]
			if step.State == "running" && !seen {
				started[step.ID] = t.Updated
				writeProgress(errOut, step.Name, step.Detail, step.Bytes, step.Total)
			} else if step.State != "running" && seen && !since.IsZero() && !t.Updated.Before(since) {
				durations[step.ID] = t.Updated.Sub(since).Seconds()
				delete(started, step.ID)
			}
		}
		switch t.State {
		case "completed", "failed", "cancelled", "paused", "waiting":
			final = t
			cancel()
		}
	}
	// Resuming an already completed task does not start a worker.
	if accepted.Task.State == "completed" && request.ID != "" {
		observe(accepted.Task)
	} else {
		err = client.Watch(ctx, func(e uiapi.Event) {
			// Command replies also appear on the bus. They can still contain
			// the pre-run waiting/failed state; only follow worker progress.
			if e.Stage != "" {
				return
			}
			if e.Task != nil {
				observe(e.Task)
			} else if e.Snapshot != nil {
				for i := range e.Snapshot.Tasks {
					observe(&e.Snapshot.Tasks[i])
				}
			}
		})
	}
	if final == nil {
		if err == nil {
			err = errors.New("任务事件流提前结束")
		}
		return fmt.Errorf("等待任务 %s 中断，后台任务未取消：%w", id, err)
	}
	result := preparationResult{ID: id, State: final.State, Error: final.Error}
	if final.State == "completed" && final.DeviceID != id {
		result.DeviceID = final.DeviceID
	}
	for _, step := range final.Steps {
		row := preparationTiming{ID: step.ID, State: step.State, Bytes: step.Bytes}
		if elapsed, ok := durations[step.ID]; ok {
			row.Seconds = &elapsed
		}
		result.Steps = append(result.Steps, row)
	}
	if err := encode(out, struct {
		Task    preparationResult `json:"task"`
		Seconds float64           `json:"seconds"`
	}{result, time.Since(start).Seconds()}); err != nil {
		return err
	}
	if final.State != "completed" {
		return fmt.Errorf("准备任务 %s 状态为 %s：%s", id, final.State, final.Error)
	}
	return nil
}
