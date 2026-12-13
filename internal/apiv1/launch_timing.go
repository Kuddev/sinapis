package apiv1

import (
	"context"
	"encoding/json"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/metadata"
)

// An opt-in progress record keeps the final Update and the audit/event
// streams unchanged. Older daemons ignore the metadata and return totals only.
const launchTimingV1 = "sinapis-launch-timing-v1"

func launchTimingEligible(op *pb.Operation) bool {
	switch op.GetAction() {
	case "app.launch", "launch":
		return true
	case "ipa.install", "install":
		return op.GetLaunch()
	}
	return false
}

func requestLaunchTiming(ctx context.Context, op *pb.Operation) (context.Context, func(*pb.Update) bool) {
	report := guest.LaunchObserver(ctx)
	if report == nil || !launchTimingEligible(op) {
		return ctx, nil
	}
	return metadata.AppendToOutgoingContext(ctx, launchTimingV1, "1"), func(update *pb.Update) bool {
		if update.Stage != launchTimingV1 {
			return false
		}
		var timing *guest.LaunchTiming
		if json.Unmarshal(update.ResultJson, &timing) == nil && timing != nil {
			report(*timing)
		}
		return true
	}
}

func serveLaunchTiming(ctx context.Context, op *pb.Operation, publish func(uiapi.Event, bool)) context.Context {
	if !launchTimingEligible(op) {
		return ctx
	}
	values := metadata.ValueFromIncomingContext(ctx, launchTimingV1)
	if len(values) != 1 || values[0] != "1" {
		return ctx
	}
	return guest.WithLaunchTiming(ctx, func(t guest.LaunchTiming) {
		data, _ := json.Marshal(t)
		publish(uiapi.Event{Stage: launchTimingV1, ResultJSON: data}, false)
	})
}
