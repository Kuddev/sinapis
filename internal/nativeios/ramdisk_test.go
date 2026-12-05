package nativeios

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRamdiskBootFailureInterruptsSSHWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	failed := errors.New("ramdisk helper exited with status 23")
	waiting := make(chan struct{})
	err := withRamdiskBoot(ctx, func(context.Context) error {
		<-waiting
		return failed
	}, func(ctx context.Context, _ context.CancelFunc) error {
		close(waiting)
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, failed) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SSH wait lost the helper failure: %v", err)
	}
}

func TestRamdiskAuthenticationStopsOnlyBootHelper(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan struct{})
	err := withRamdiskBoot(ctx, func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}, func(ctx context.Context, stopBoot context.CancelFunc) error {
		stopBoot()
		<-stopped
		if err := ctx.Err(); err != nil {
			t.Fatalf("stopping authenticated helper canceled installation: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRamdiskInstallCancellationReapsBootHelper(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	err := withRamdiskBoot(ctx, func(ctx context.Context) error {
		<-ctx.Done()
		defer close(stopped)
		return ctx.Err()
	}, func(ctx context.Context, _ context.CancelFunc) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("boot helper survived canceled installation")
	}
}

func TestRamdiskSuccessfulBootStillWaitsForAuthentication(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	returned := make(chan struct{})
	unauthenticated := errors.New("SSH authentication failed")
	err := withRamdiskBoot(ctx, func(context.Context) error {
		close(returned)
		return nil
	}, func(ctx context.Context, _ context.CancelFunc) error {
		<-returned
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		return unauthenticated
	})
	if !errors.Is(err, unauthenticated) {
		t.Fatalf("helper completion replaced SSH outcome: %v", err)
	}
}
