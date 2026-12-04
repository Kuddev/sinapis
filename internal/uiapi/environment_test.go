package uiapi

import "testing"

func TestEnvironmentCloneOwnsRepairMetadata(t *testing.T) {
	source := Environment{Engines: []string{NativeIOSEngine}, Checks: []Check{{ID: "disk", Engines: []string{NativeIOSEngine}, Blocking: true, Repair: &CheckRepair{Steps: []string{"Free disk space"}, Commands: []string{"example"}, Action: &CheckAction{ID: "windows.storage", Available: true}}}}}
	copy := source.Clone()
	copy.Engines[0] = "changed"
	copy.Checks[0].Engines[0] = "changed"
	copy.Checks[0].Repair.Steps[0] = "changed"
	copy.Checks[0].Repair.Commands[0] = "changed"
	copy.Checks[0].Repair.Action.Available = false
	if source.Engines[0] != NativeIOSEngine || source.Checks[0].Engines[0] != NativeIOSEngine || source.Checks[0].Repair.Steps[0] != "Free disk space" || source.Checks[0].Repair.Commands[0] != "example" || !source.Checks[0].Repair.Action.Available {
		t.Fatal("cloned report shares mutable repair metadata")
	}
}
