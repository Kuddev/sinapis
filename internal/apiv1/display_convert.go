package apiv1

import (
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// All fields in each message travel together. Give gRPC a fresh allocation
// per send so a retained message never observes a later lease.
func displayFrameMessage(id uint64, d *uiapi.FrameDescriptor) *pb.DisplayServerMessage {
	var m struct {
		message    pb.DisplayServerMessage
		kind       pb.DisplayServerMessage_Frame
		frame      pb.DisplayFrame
		descriptor pb.FrameDescriptor
	}
	m.descriptor = pb.FrameDescriptor{
		Path: d.Path, Generation: d.Generation, Sequence: d.Sequence, Revision: d.Revision,
		Width: d.Width, Height: d.Height, Stride: d.Stride, TimestampNs: d.TimestampNS,
		AbiVersion: d.ABIVersion, Format: d.Format,
	}
	m.frame.LeaseId, m.frame.Descriptor_ = id, &m.descriptor
	m.kind.Frame = &m.frame
	m.message.Message = &m.kind
	return &m.message
}

func displayReleaseMessage(id uint64) *pb.DisplayClientMessage {
	var m struct {
		message pb.DisplayClientMessage
		kind    pb.DisplayClientMessage_Release
		release pb.DisplayRelease
	}
	m.release.LeaseId = id
	m.kind.Release = &m.release
	m.message.Message = &m.kind
	return &m.message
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
