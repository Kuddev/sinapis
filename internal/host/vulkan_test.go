package host

import "testing"

func TestVulkanDetectionStates(t *testing.T) {
	for _, test := range []struct {
		name      string
		check     Check
		available bool
		blocking  bool
		state     string
	}{
		{"Linux missing ICD", vulkanICDCheck(0), false, true, "missing"},
		{"Linux installed ICD", vulkanICDCheck(2), true, false, "available"},
		{"Windows missing loader", vulkanLoaderCheck(false), false, true, "missing"},
		{"Windows loaded loader", vulkanLoaderCheck(true), true, false, "available"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.check.Available != test.available || test.check.Blocking != test.blocking || test.check.State != test.state {
				t.Fatalf("check=%+v", test.check)
			}
		})
	}
}
