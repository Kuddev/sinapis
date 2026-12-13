package apiv1

import (
	"context"
	"errors"
	"io"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Watch resumes the daemon cursor. It blocks on the stream while idle; retries
// use a timer only after a broken connection, never a periodic refresh loop.
func (c *Client) Watch(ctx context.Context, emit func(uiapi.Event)) error {
	c.mu.Lock()
	cursor := c.cursor
	c.mu.Unlock()
	for ctx.Err() == nil {
		conn, token, err := c.connect(ctx)
		if err == nil {
			var stream interface{ Recv() (*pb.Event, error) }
			stream, err = pb.NewEventsClient(conn).Subscribe(bearer(ctx, token), &pb.Subscription{Since: cursor, Types: []string{"vm.state", "engine.state", "task.progress", "task.step", "task.log"}})
			for err == nil {
				var e *pb.Event
				e, err = stream.Recv()
				if err != nil {
					break
				}
				if e.Seq <= cursor {
					continue
				}
				if e.Type == "engine.state" {
					event, loadErr := c.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
					if loadErr != nil {
						return loadErr
					}
					event.Finished = false
					emit(event)
				} else {
					var update pb.Update
					if decodeErr := proto.Unmarshal(e.Payload, &update); decodeErr != nil {
						return decodeErr
					}
					event := updateUI(&update)
					event.Finished = false
					event.Err = nil
					emit(event)
				}
				cursor = e.Seq
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if status.Code(err) == codes.OutOfRange {
			snap, loadErr := c.Load(ctx)
			if loadErr != nil {
				return loadErr
			}
			emit(uiapi.Event{Snapshot: &snap})
			c.mu.Lock()
			cursor = c.cursor
			c.mu.Unlock()
		} else if status.Code(err) != codes.Unavailable && status.Code(err) != codes.Unauthenticated && !errors.Is(err, io.EOF) {
			return err
		}
		c.mu.Lock()
		if conn != nil && c.conn == conn {
			c.conn, c.token = nil, ""
			c.mu.Unlock()
			conn.Close()
		} else {
			c.mu.Unlock()
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}
