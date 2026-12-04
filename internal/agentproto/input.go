package agentproto

import (
	"errors"
	"math"
	"unicode/utf8"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func unit(v float64) bool   { return finite(v) && v >= 0 && v <= 1 }
func ValidateInput(e *pb.InputEvent) error {
	if e == nil || e.Sequence == 0 || e.Display > 15 {
		return errors.New("invalid input sequence or display")
	}
	valid := false
	switch v := e.Event.(type) {
	case *pb.InputEvent_Touch:
		t := v.Touch
		valid = t != nil && t.Id <= 9 && t.Phase >= pb.Touch_BEGIN && t.Phase <= pb.Touch_CANCEL && unit(t.X) && unit(t.Y) && unit(t.Pressure)
	case *pb.InputEvent_Key:
		k := v.Key
		valid = k != nil && k.UsagePage > 0 && k.UsagePage <= 65535 && k.Code <= 65535 && k.Modifiers <= 255
	case *pb.InputEvent_Text:
		t := v.Text
		valid = t != nil && utf8.ValidString(t.Utf8) && len(t.Utf8) <= 64<<10
	case *pb.InputEvent_Pointer:
		p := v.Pointer
		valid = p != nil && unit(p.X) && unit(p.Y) && p.Buttons <= 31
	case *pb.InputEvent_Scroll:
		s := v.Scroll
		valid = s != nil && finite(s.Dx) && finite(s.Dy) && math.Abs(s.Dx) <= 1e6 && math.Abs(s.Dy) <= 1e6
	case *pb.InputEvent_Gamepad:
		g := v.Gamepad
		valid = g != nil && g.Id <= 15 && len(g.Axes) <= 16
		if valid {
			for _, a := range g.Axes {
				valid = valid && finite(a) && a >= -1 && a <= 1
			}
		}
	case *pb.InputEvent_Sensor:
		s := v.Sensor
		valid = s != nil && s.Type != "" && len(s.Type) <= 64 && len(s.Values) > 0 && len(s.Values) <= 16
		if valid {
			for _, v := range s.Values {
				valid = valid && finite(v)
			}
		}
	}
	if !valid {
		return errors.New("malformed normalized input event")
	}
	return nil
}
