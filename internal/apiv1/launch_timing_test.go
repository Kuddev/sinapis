package apiv1

import (
	"context"
	"testing"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/metadata"
)

func TestLaunchTimingOptIn(t *testing.T) {
	op := &pb.Operation{Action: "app.launch"}
	if _, consume := requestLaunchTiming(t.Context(), op); consume != nil {
		t.Fatal("unsolicited timing")
	}
	if guest.LaunchObserver(serveLaunchTiming(t.Context(), op, nil)) != nil {
		t.Fatal("unsolicited observer")
	}
	ctx := guest.WithLaunchTiming(t.Context(), func(guest.LaunchTiming) { t.Fatal("unexpected sample") })
	_, consume := requestLaunchTiming(ctx, op)
	if consume == nil || consume(&pb.Update{Stage: "启动应用"}) || !consume(&pb.Update{Stage: launchTimingV1, ResultJson: []byte("bad")}) {
		t.Fatal("timing record filtering")
	}
	for _, other := range []*pb.Operation{{Action: "ipa.install"}, {Action: "guest.health"}, {Action: "vm.start"}} {
		if _, cb := requestLaunchTiming(ctx, other); cb != nil {
			t.Fatal(other)
		}
		in := metadata.NewIncomingContext(context.Background(), metadata.Pairs(launchTimingV1, "1"))
		if guest.LaunchObserver(serveLaunchTiming(in, other, func(uiapi.Event, bool) {})) != nil {
			t.Fatal(other)
		}
	}
}
