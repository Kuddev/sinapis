package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// UnlockScreen waits for the guest to confirm that its Lock Screen is gone.
// Cold boot can accept the gesture before SpringBoard finishes dismissing it.
func (c *Client) UnlockScreen(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for {
		response, err := c.RPC(ctx, "screen.unlock", map[string]any{})
		if err == nil {
			var status struct {
				Locked *bool `json:"locked"`
			}
			if err := json.Unmarshal(response, &status); err != nil {
				return fmt.Errorf("invalid guest unlock response: %w", err)
			}
			if status.Locked == nil {
				return errors.New("guest unlock response omitted the lock state")
			}
			if !*status.Locked {
				return nil
			}
			err = errors.New("guest screen remains locked")
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("guest did not confirm screen unlock: %w", errors.Join(ctx.Err(), err))
		case <-timer.C:
		}
	}
}
