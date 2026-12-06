package app

import (
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestDeviceMultitouchRequiresVerifiedCapability(t *testing.T) {
	m, b := displayModel()
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	r := m.deviceView.geometry.screen
	e := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: r.X + r.Width/3, Y: r.Y + r.Height/3, Modifiers: gfx.ModifierAlt}
	v := &m.deviceView
	var events []*agentv1.InputEvent
	v.input.send = func(batch []*agentv1.InputEvent) { events = append(events, batch...) }
	v.pointer(e)
	if len(events) != 0 || v.input.touch || v.focused {
		t.Fatal("Alt press enabled an unverified multi-finger path")
	}
	m.state.Devices[0].Capabilities[uiapi.InputMultitouch] = uiapi.Capability{Available: true}
	v.pointer(e)
	if len(events) != 2 || events[1].GetTouch().Id != 1 {
		t.Fatal("verified multi-finger path did not start two fingers")
	}
	delete(m.state.Devices[0].Capabilities, uiapi.InputMultitouch)
	m.syncDisplay()
	if v.input.touch || len(events) != 4 || events[2].GetTouch().Phase != agentv1.Touch_CANCEL || events[3].GetTouch().Phase != agentv1.Touch_CANCEL {
		t.Fatal("capability withdrawal stranded multi-finger contact")
	}
}

func TestTouchOnlyDeviceDoesNotCaptureOrSendKeyboard(t *testing.T) {
	m, b := displayModel()
	delete(m.state.Devices[0].Capabilities, uiapi.InputKeyboard)
	d := driver(t, m, 1280, 800)
	b.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	pumpDisplay(t, d, func() bool { return m.deviceView.frame != nil })
	r := m.deviceView.geometry.screen
	d.Click(r.X+r.Width/2, r.Y+r.Height/2)
	if m.deviceView.focused || d.HoldsKeys() || m.deviceView.focusHintShown {
		t.Fatal("touch-only device captured keyboard")
	}
	for _, label := range d.Snapshot().Labels {
		if label.Value == "键盘已进入设备" {
			t.Fatal("touch-only device claims keyboard support")
		}
	}
	var sent int
	m.deviceView.input.send = func(batch []*agentv1.InputEvent) { sent += len(batch) }
	if result := m.deviceView.key(gfx.KeyEvent{Text: "a"}); result.Handled || sent != 0 {
		t.Fatal("unavailable keyboard forwarded HID")
	}
	if err := d.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if m.nextPage != "library" {
		t.Fatal("touch-only screen swallowed Escape")
	}
}

func TestProductTypeDisplayKeepsFirmwareIdentifier(t *testing.T) {
	m := configured(0)
	defer m.Close()
	m.form.Open, m.form.System = true, "ios"
	m.lastRequest = uiapi.Request{Action: "catalog", System: "ios"}
	m.accept(message{event: uiapi.Event{Versions: []uiapi.Version{{ID: "26.6.2", Name: "iOS 26.6.2", Model: "iPhone17,3"}}}})
	if m.form.Name != "iPhone 16" || m.form.Model != "iPhone17,3" {
		t.Fatalf("display and firmware identity confused: %+v", m.form)
	}
	m.form.Step = 1
	d := driver(t, m, 1280, 800)
	d.Advance(time.Second)
	hit, ok := a11yHighestHit(d.Snapshot(), "机型")
	if !ok || hit.Value != "iPhone 16" || hit.Role != gfx.RoleCombobox {
		t.Fatalf("model picker: %+v", hit)
	}
}
