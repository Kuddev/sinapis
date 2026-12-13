package apiv1

import (
	"path/filepath"
	"testing"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestDisplayProtocolHasNoPixelPayload(t *testing.T) {
	for _, message := range []protoreflect.MessageDescriptor{(&pb.FrameDescriptor{}).ProtoReflect().Descriptor(), (&pb.DisplayFrame{}).ProtoReflect().Descriptor()} {
		fields := message.Fields()
		for i := 0; i < fields.Len(); i++ {
			if fields.Get(i).Kind() == protoreflect.BytesKind {
				t.Fatal("shared display protocol embeds a pixel payload")
			}
		}
	}
	service := pb.File_api_sinapis_v1_control_proto.Services().ByName("Devices")
	method := service.Methods().ByName("Display")
	if method == nil || !method.IsStreamingClient() || !method.IsStreamingServer() {
		t.Fatal("display has no bidirectional release path")
	}
}

func TestSharedFrameDescriptorRejectsMalformedMetadata(t *testing.T) {
	d := uiapi.FrameDescriptor{Path: filepath.Join(t.TempDir(), "pixels"), Generation: 1, Sequence: 1, Revision: 1, Width: 7, Height: 5, Stride: 64, ABIVersion: 1, Format: 1}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*uiapi.FrameDescriptor){func(d *uiapi.FrameDescriptor) { d.Path = "relative" }, func(d *uiapi.FrameDescriptor) { d.Generation = 0 }, func(d *uiapi.FrameDescriptor) { d.Sequence = 0 }, func(d *uiapi.FrameDescriptor) { d.Revision = 0 }, func(d *uiapi.FrameDescriptor) { d.Width = 8193 }, func(d *uiapi.FrameDescriptor) { d.Stride = 28 }, func(d *uiapi.FrameDescriptor) { d.Format = 2 }, func(d *uiapi.FrameDescriptor) { d.ABIVersion = 2 }} {
		bad := d
		mutate(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatalf("invalid descriptor accepted: %+v", bad)
		}
	}
}
