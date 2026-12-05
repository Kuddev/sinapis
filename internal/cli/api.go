package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/encoding/protojson"
	"io"
)

func apiRun(ctx context.Context, root string, request uiapi.Request, out, errOut io.Writer) error {
	c := apiv1.NewClient(root)
	defer c.Close()
	return apiClientRun(ctx, c, request, out, errOut)
}
func apiClientRun(ctx context.Context, c *apiv1.Client, request uiapi.Request, out, errOut io.Writer) error {
	if wantsJSON(ctx) {
		message, err := c.Execute(ctx, apiv1.Operation(request), nil)
		if message != nil {
			data, writeErr := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}.Marshal(message)
			if writeErr != nil {
				return writeErr
			}
			if _, writeErr = fmt.Fprintln(out, string(data)); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	event, err := c.Run(ctx, request, func(e uiapi.Event) {
		if e.Task != nil {
			for _, step := range e.Task.Steps {
				if step.State != "running" {
					continue
				}
				fmt.Fprint(errOut, step.Name)
				if step.Detail != "" {
					fmt.Fprint(errOut, ": ", step.Detail)
				}
				if step.Total > 0 {
					fmt.Fprintf(errOut, " %d/%d", step.Bytes, step.Total)
				}
				fmt.Fprintln(errOut)
				return
			}
		}
		if e.Stage != "" {
			fmt.Fprintf(errOut, "%s %d/%d\n", e.Stage, e.Bytes, e.Total)
		}
	})
	if len(event.ResultJSON) > 0 {
		if writeErr := encode(out, json.RawMessage(event.ResultJSON)); writeErr != nil {
			return writeErr
		}
	} else if err == nil || event.Installed || event.Task != nil {
		if writeErr := encode(out, event); writeErr != nil {
			return writeErr
		}
	}
	return err
}
