package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/encoding/protojson"
)

func apiRun(ctx context.Context, root string, request uiapi.Request, out, errOut io.Writer) error {
	c := apiv1.NewClient(root)
	defer c.Close()
	return apiClientRun(ctx, c, request, out, errOut)
}
func apiClientRun(ctx context.Context, c *apiv1.Client, request uiapi.Request, out, errOut io.Writer) error {
	return runWithProgress(ctx, c, request, out, func(name, detail string, bytes, total int64) {
		writeProgress(errOut, name, detail, bytes, total)
	})
}

func runWithProgress(ctx context.Context, c *apiv1.Client, request uiapi.Request, out io.Writer, progress func(string, string, int64, int64)) error {
	if wantsJSON(ctx) {
		message, err := c.Execute(ctx, apiv1.Operation(request), func(update *pb.Update) {
			for _, step := range update.GetTask().GetSteps() {
				if step.GetState() == "running" {
					progress(step.GetName(), step.GetDetail(), step.GetBytes(), step.GetTotal())
					return
				}
			}
			progress(update.GetStage(), "", update.GetBytes(), update.GetTotal())
		})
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
				progress(step.Name, step.Detail, step.Bytes, step.Total)
				return
			}
		}
		progress(e.Stage, "", e.Bytes, e.Total)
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

func writeProgress(out io.Writer, name, detail string, bytes, total int64) {
	if name == "" {
		return
	}
	fmt.Fprint(out, name)
	if detail != "" {
		fmt.Fprint(out, ": ", detail)
	}
	if total > 0 {
		fmt.Fprintf(out, " %d/%d", bytes, total)
	}
	fmt.Fprintln(out)
}
