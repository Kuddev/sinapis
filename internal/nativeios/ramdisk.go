package nativeios

import (
	"context"
	"errors"
	"fmt"
)

// withRamdiskBoot owns the boot helper while SSH authenticates and installs the
// guest. Authentication lets install stop a helper still waiting for RestoreOS.
func withRamdiskBoot(ctx context.Context, boot func(context.Context) error, install func(context.Context, context.CancelFunc) error) (result error) {
	operation, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	bootCtx, stopBoot := context.WithCancel(operation)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := boot(bootCtx); err != nil && bootCtx.Err() == nil {
			fail(fmt.Errorf("boot SSH ramdisk: %w", err))
		}
	}()
	defer func() {
		stopBoot()
		<-done
		result = errors.Join(result, context.Cause(operation))
	}()
	return install(operation, stopBoot)
}
