package cli

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type installInterval struct {
	Stage      string              `json:"stage"`
	DurationMS int64               `json:"duration_ms"`
	ElapsedMS  int64               `json:"elapsed_ms"`
	Bytes      int64               `json:"bytes,omitempty"`
	Total      int64               `json:"total,omitempty"`
	Finished   bool                `json:"finished"`
	Launch     *guest.LaunchTiming `json:"launch,omitempty"`
	Success    *bool               `json:"success,omitempty"`
}

// Durations are observed at the CLI, including bridge and daemon queues.
// A repeated progress sample updates byte counts without resetting the clock.
func timedDeployment(ctx context.Context, request uiapi.Request, out, errOut io.Writer) error {
	client := apiv1.NewClient("")
	defer client.Close()
	enc := json.NewEncoder(errOut)
	start := time.Now()
	var previousMS int64
	step := installInterval{Stage: "连接守护进程"}
	if request.Action == "app.launch" {
		step.Stage = "启动应用"
	}
	var launch *guest.LaunchTiming
	if request.Action == "app.launch" || request.Launch {
		ctx = guest.WithLaunchTiming(ctx, func(t guest.LaunchTiming) { launch = &t })
	}
	finish := func(now time.Time) {
		step.ElapsedMS = now.Sub(start).Milliseconds()
		step.DurationMS = step.ElapsedMS - previousMS
		// Losing the auxiliary progress sink must not replay or abort an install.
		_ = enc.Encode(step)
		previousMS = step.ElapsedMS
	}
	err := runWithProgress(ctx, client, request, out, func(name, _ string, n, total int64) {
		if name == "" {
			return
		}
		if step.Stage != name {
			finish(time.Now())
			step = installInterval{Stage: name}
		}
		step.Bytes, step.Total = n, total
	})
	success := err == nil
	step.Finished, step.Success, step.Launch = true, &success, launch
	finish(time.Now())
	return err
}
