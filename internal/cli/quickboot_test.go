package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestVMStartColdFlagValidation(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runVM(t.Context(), []string{"start", "--cold", "--warm-slot", "1", "vm-1"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "不能同时使用") {
		t.Fatalf("--cold + --warm-slot error = %v", err)
	}

	err = runVM(t.Context(), []string{"stop", "--cold", "vm-1"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "仅适用于 start") {
		t.Fatalf("stop --cold error = %v", err)
	}
}
