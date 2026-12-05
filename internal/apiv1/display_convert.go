package apiv1

import (
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func frameDescriptor(d *uiapi.FrameDescriptor) *pb.FrameDescriptor {
	if d == nil {
		return nil
	}
	return &pb.FrameDescriptor{Path: d.Path, Generation: d.Generation, Sequence: d.Sequence, Revision: d.Revision, Width: d.Width, Height: d.Height, Stride: d.Stride, TimestampNs: d.TimestampNS, AbiVersion: d.ABIVersion, Format: d.Format}
}
func frameDescriptorUI(d *pb.FrameDescriptor) *uiapi.FrameDescriptor {
	if d == nil {
		return nil
	}
	return &uiapi.FrameDescriptor{Path: d.Path, Generation: d.Generation, Sequence: d.Sequence, Revision: d.Revision, Width: d.Width, Height: d.Height, Stride: d.Stride, TimestampNS: d.TimestampNs, ABIVersion: d.AbiVersion, Format: d.Format}
}

func releaseFrame(f *uiapi.DisplayFrame) {
	if f != nil && f.Release != nil {
		f.Release()
	}
}
