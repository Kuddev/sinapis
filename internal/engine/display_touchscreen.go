package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type qomChild struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ReconnectTouchscreen retries the pinned board's failed boot-time HID driver.
// Keep port 2.1: a newly added root hub is removable to iOS, so backboardd
// rejects its digitizer even when USB enumeration and input acknowledgements work.
func (s *NativeDisplay) ReconnectTouchscreen(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.closing || s.ctx.Err() != nil || s.touch.active {
		return errors.New("touchscreen reconnect requires an idle, open display")
	}
	var touchscreen string
	hubFound := false
	for _, parent := range []string{"/machine/unattached", "/machine/peripheral"} {
		data, err := s.qmp.call(ctx, "qom-list", map[string]any{"path": parent})
		if err != nil {
			return err
		}
		var children []qomChild
		if err := json.Unmarshal(data, &children); err != nil {
			return err
		}
		for _, child := range children {
			if child.Type != "child<usb-touchscreen>" && child.Type != "child<usb-hub>" {
				continue
			}
			if child.Name == "" || strings.ContainsAny(child.Name, "/\x00") {
				return errors.New("invalid USB QOM path")
			}
			path := parent + "/" + child.Name
			data, err := s.qmp.call(ctx, "qom-get", map[string]any{"path": path, "property": "port"})
			if err != nil {
				return err
			}
			var port string
			if err := json.Unmarshal(data, &port); err != nil {
				return err
			}
			if child.Type == "child<usb-touchscreen>" && port == "2.1" {
				if touchscreen != "" {
					return errors.New("ambiguous native touchscreen")
				}
				touchscreen = path
			}
			if child.Type == "child<usb-hub>" && port == "2" {
				data, err := s.qmp.call(ctx, "qom-get", map[string]any{"path": path, "property": "nonremovable"})
				if err != nil {
					return err
				}
				var mask uint32
				if err := json.Unmarshal(data, &mask); err != nil {
					return err
				}
				hubFound = mask&1 != 0
			}
		}
	}
	if !hubFound {
		return errors.New("native touchscreen's non-removable hub is missing")
	}
	if touchscreen != "" {
		if _, err := s.qmp.call(ctx, "device_del", map[string]any{"id": touchscreen}); err != nil {
			return err
		}
		// USB unplug is asynchronous. Observe QOM removal before reusing its port.
		slash := strings.LastIndex(touchscreen, "/")
		parent, name := touchscreen[:slash], touchscreen[slash+1:]
		for {
			data, err := s.qmp.call(ctx, "qom-list", map[string]any{"path": parent})
			if err != nil {
				return err
			}
			var children []qomChild
			if err := json.Unmarshal(data, &children); err != nil {
				return err
			}
			found := false
			for _, child := range children {
				found = found || child.Name == name
			}
			if !found {
				break
			}
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	_, err := s.qmp.call(ctx, "device_add", map[string]any{"driver": "usb-touchscreen", "id": "sinapis-touchscreen", "bus": "usb-bus.0", "port": "2.1"})
	return err
}
