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

// Validated descriptors start at generation and revision one. Only a newer
// generation can change the mapping, resize or restart its sequence.
func advancesDisplayFrame(prev, next *uiapi.FrameDescriptor) bool {
	return next.Revision > prev.Revision && (next.Generation > prev.Generation ||
		next.Generation == prev.Generation && next.Sequence > prev.Sequence &&
			next.Path == prev.Path && next.Width == prev.Width && next.Height == prev.Height && next.Stride == prev.Stride)
}

func releaseFrame(f *uiapi.DisplayFrame) {
	if f != nil && f.Release != nil {
		f.Release()
	}
}
