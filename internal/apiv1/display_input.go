package apiv1

import (
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func validateDisplayInput(input *pb.DisplayInput, display uint32, last uint64, caps map[string]uiapi.Capability) (uint64, error) {
	if input == nil || input.RequestId == 0 || len(input.Events) > uiapi.DisplayMaxInputBatch || (len(input.Events) == 0) == (input.Button == "") || proto.Size(input) > 64<<10 {
		return last, status.Error(codes.InvalidArgument, "invalid display input batch")
	}
	if input.Button != "" {
		switch input.Button {
		case "home", "multitask", "lock", "volume_up", "volume_down", "rotate_left", "rotate_right":
		default:
			return last, status.Error(codes.InvalidArgument, "unknown device button")
		}
		if !caps["button."+input.Button].Available {
			return last, status.Error(codes.FailedPrecondition, "device button is not available")
		}
		return last, nil
	}
	for _, event := range input.Events {
		if err := agentproto.ValidateInput(event); err != nil || event.Display != display || event.Sequence <= last {
			return last, status.Error(codes.InvalidArgument, "invalid input event or sequence")
		}
		capability := ""
		switch value := event.Event.(type) {
		case *agentv1.InputEvent_Touch:
			capability = uiapi.InputTouch
			if value.Touch.Id > 0 && !caps[uiapi.InputMultitouch].Available {
				return last, status.Error(codes.FailedPrecondition, "multitouch is not available")
			}
		case *agentv1.InputEvent_Key:
			capability = uiapi.InputKeyboard
		case *agentv1.InputEvent_Text:
			capability = "input.text"
		case *agentv1.InputEvent_Pointer:
			capability = "input.pointer"
		case *agentv1.InputEvent_Scroll:
			capability = "input.scroll"
		case *agentv1.InputEvent_Gamepad:
			capability = "input.gamepad"
		case *agentv1.InputEvent_Sensor:
			capability = "input.sensor"
		}
		if !caps[capability].Available {
			return last, status.Error(codes.FailedPrecondition, "input capability is not available")
		}
		last = event.Sequence
	}
	return last, nil
}
