package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func TestDaemonColdProbeSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var at []int64
		start := time.Now()
		err := waitForDaemon(t.Context(), func(context.Context) error {
			at = append(at, time.Since(start).Milliseconds())
			if len(at) == 5 {
				return nil
			}
			return errors.New("not listening")
		})
		if err != nil || !slices.Equal(at, []int64{10, 30, 70, 120, 170}) {
			t.Fatalf("probes at %v ms, err %v", at, err)
		}
	})
}

func TestDaemonStartupBoundsInFlightProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := waitForDaemon(t.Context(), func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if err == nil || time.Since(start) != 5*time.Second {
			t.Fatalf("timeout at %v, err %v", time.Since(start), err)
		}
	})
}

func TestEnsureContendingClientHonorsDeadline(t *testing.T) {
	root := shortRoot(t)
	owner, err := filelock.Acquire(filepath.Join(root, "startup.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	c, err := NewClient(root)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if err := c.Ensure(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup follower: %v", err)
	}
}
