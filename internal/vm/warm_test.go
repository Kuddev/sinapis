package vm

import "testing"

func TestWarmSlotTags(t *testing.T) {
	for _, slot := range []string{"1", "4", "8"} {
		tag, err := WarmTag(slot)
		if err != nil || tag != "sinapis-warm-"+slot || ValidateSnapshotName(tag) != nil {
			t.Fatal(tag, err)
		}
	}
	for _, slot := range []string{"", "0", "9", "01", "..", "1,foo", "1\n"} {
		if _, err := WarmTag(slot); err == nil {
			t.Error("invalid slot accepted", slot)
		}
	}
}
